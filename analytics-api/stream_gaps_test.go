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
