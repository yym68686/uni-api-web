package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestStreamGapRollups(t *testing.T) {
	e := stateTestEngine(t)
	ctx := context.Background()
	if err := e.initializeStreamGapRollups(ctx); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Minute).Add(-2 * time.Minute)
	sample := func(id, outcome, timing string) Fact {
		return Fact{Schema: 1, SourceID: "primary", Kind: "attempt", RequestID: "retry", EventID: id, AttemptID: id, Provider: "channel", Model: "alias", UpstreamModel: "up", KeyID: "caller", Stream: true, AtMS: at.UnixMilli(), Outcome: outcome, TransportTiming: json.RawMessage(timing)}
	}
	long := sample("stall", "success", `{"max_transport_gap_ms":120000,"max_output_gap_ms":125000}`)
	heartbeat := sample("heartbeat", "failed", `{"max_transport_gap_ms":30000,"max_output_gap_ms":120000}`)
	legacy := sample("legacy", "success", `{"headers_received_ms":10}`)
	short := sample("ok", "success", `{"max_transport_gap_ms":0,"max_output_gap_ms":0}`)
	bad := sample("bad", "failed", `{"max_transport_gap_ms":90000,"max_output_gap_ms":"unknown"}`)
	nonstream := long
	nonstream.EventID, nonstream.Stream = "nonstream", false
	other := long
	other.EventID, other.Provider = "other", "unrelated"
	cancelled := sample("cancel", "client_cancelled", `{"max_transport_gap_ms":60000,"max_output_gap_ms":119999}`)
	if err := e.Import(ctx, "gap1", "one", []Fact{long, heartbeat, legacy, bad, nonstream, other, cancelled}); err != nil {
		t.Fatal(err)
	}
	if err := e.Import(ctx, "gap2", "two", []Fact{short, long}); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		result, err := e.Query(ctx, QueryFilter{Range: "all", SourceID: "primary", Provider: "channel"})
		if err != nil || len(result.Data) != 1 {
			t.Fatal(err, result.Data)
		}
		stats := result.Data[0].Stats
		if stats["success_rate_denominator"] != int64(6) {
			t.Fatal(stats)
		}
		gaps := stats["stream_gaps"].(map[string]any)
		for key, want := range map[string]float64{"samples": 4, "transport_30": 3, "transport_60": 2, "transport_120": 1, "output_30": 3, "output_60": 3, "output_120": 2, "transport_120_success": 1, "output_120_success": 1, "max_transport_ms": 120000, "max_output_ms": 125000} {
			if gaps[key] != want {
				t.Fatalf("%s want %v, got %#v", key, want, gaps)
			}
		}
	}
	check()
	for _, x := range []struct {
		level string
		width time.Duration
	}{{"minute", time.Minute}, {"hour", time.Hour}, {"day", 24 * time.Hour}} {
		tx, err := e.DB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		start := at.Truncate(x.width)
		if err = e.rebuildRollup(ctx, tx, x.level, start.UnixMilli(), start.Add(x.width).UnixMilli()); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	check()
}

func TestStreamGapTrace(t *testing.T) {
	got := traceTransport(`{"max_transport_gap_ms":30000,"max_output_gap_ms":120000,"extra":"secret"}`)
	if len(got) != 2 || got["max_transport_gap_ms"] != 30000.0 || got["max_output_gap_ms"] != 120000.0 {
		t.Fatal(got)
	}
}

func TestGapRolloutRepairsPartialBucketsOnce(t *testing.T) {
	ctx := context.Background()
	e := stateTestEngine(t)
	at := time.Now().UTC().Truncate(time.Minute).Add(-3 * time.Minute)
	f := Fact{Schema: 1, SourceID: "primary", Kind: "attempt", EventID: "early", Provider: "channel", Model: "alias", Stream: true, AtMS: at.UnixMilli(), Outcome: "success", TransportTiming: json.RawMessage(`{"max_transport_gap_ms":30000,"max_output_gap_ms":120000}`)}
	if err := e.Import(ctx, "early", "early", []Fact{f}); err != nil {
		t.Fatal(err)
	}
	// Simulate an old replica storing the raw timing but only writing the
	// pre-migration rollup fields. A new writer then updates that same row.
	if _, err := e.DB.ExecContext(ctx, "UPDATE rollups SET stream_gap_samples=0,transport_gap_30=0,output_gap_30=0,output_gap_60=0,output_gap_120=0,max_transport_gap_ms=0,max_output_gap_ms=0"); err != nil {
		t.Fatal(err)
	}
	f.EventID = "late"
	f.TransportTiming = json.RawMessage(`{"max_transport_gap_ms":50,"max_output_gap_ms":50}`)
	if err := e.Import(ctx, "late", "late", []Fact{f}); err != nil {
		t.Fatal(err)
	}
	var previous int64
	for i := 0; i < 2; i++ {
		if err := e.repairStreamGaps(ctx, at, at.Add(time.Minute), 0); err != nil {
			t.Fatal(err)
		}
		var n, revision int64
		if err := e.DB.QueryRowContext(ctx, "SELECT count(*) FROM rollups WHERE n=2 AND stream_gap_samples=2 AND transport_gap_30=1 AND output_gap_120=1 AND max_output_gap_ms=120000").Scan(&n); err != nil || n != 3 {
			t.Fatal(n, err)
		}
		if err := e.DB.QueryRowContext(ctx, "SELECT revision FROM storage_state WHERE singleton").Scan(&revision); err != nil {
			t.Fatal(err)
		}
		if i > 0 && revision != previous {
			t.Fatal("repeated repair rewrote rollups")
		}
		previous = revision
	}
}
