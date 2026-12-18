package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestPassiveAttemptRollups(t *testing.T) {
	e := stateTestEngine(t)
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Minute).Add(-3 * time.Minute)
	makeFact := func(id, access, top string, requested, sent, probe bool) Fact {
		b, _ := json.Marshal(map[string]any{"max_transport_gap_ms": 2, "max_output_gap_ms": 4, "probe": probe, "passive": map[string]any{"access": access, "top_p": top, "requested_098": requested, "sent_098": sent}})
		return Fact{Schema: 1, Kind: "attempt", SourceID: "primary", RequestID: "one", EventID: id, AttemptID: id, AtMS: at.UnixMilli(), Provider: "channel", Model: "alias", UpstreamModel: "gpt-6.3-astra", Endpoint: "/v1/responses", Stream: true, Outcome: "success", TransportTiming: b}
	}
	both := makeFact("both", "null", "0.98", false, false, false)
	guard := makeFact("guard", "null", "missing", false, false, false)
	guard.Outcome, guard.FailureReason = "failed", "empty_access_programs"
	other := makeFact("other", "missing", "0.98", false, false, false)
	other.UpstreamModel = "another"
	legacy := makeFact("legacy", "standard", "1", false, false, false)
	legacy.TransportTiming = nil
	if err := e.Import(ctx, "passive1", "one", []Fact{both, guard, legacy, other,
		makeFact("missing", "missing", "missing", false, false, false),
		makeFact("empty", "empty", "other", false, false, false),
		makeFact("probe", "null", "0.98", false, false, true),
		makeFact("caller", "standard", "0.98", true, true, false),
		makeFact("gateway", "standard", "0.98", false, true, false),
		makeFact("bad", "unexpected", "1", false, false, false)}); err != nil {
		t.Fatal(err)
	}
	if err := e.Import(ctx, "passive2", "two", []Fact{both, makeFact("ok", "standard", "1", false, false, false)}); err != nil {
		t.Fatal(err)
	}
	check := func() {
		result, err := e.Query(ctx, QueryFilter{Range: "all", Provider: "channel", UpstreamModel: "gpt-6.3-astra", Timeseries: true})
		if err != nil || len(result.Data) != 1 {
			t.Fatal(err, len(result.Data))
		}
		c := result.Data[0]
		p := c.Stats["passive"].(map[string]any)
		for k, want := range map[string]float64{"samples": 7, "standard": 3, "empty": 1, "access_missing": 1, "explicit_null": 2, "top_098": 3, "requested_098": 1, "wire_098": 1, "unexpected_098": 1, "top_checked": 2, "checked": 5, "suspect": 2, "successful": 1, "blocked": 1} {
			if p[k] != want {
				t.Fatalf("%s wanted %v, got %v", k, want, p)
			}
		}
		if c.Stats["stream_gaps"].(map[string]any)["samples"] != float64(8) || len(c.Points) != 1 || c.Points[0]["passive_rate"] != 0.4 {
			t.Fatal(c.Points, c.Stats["stream_gaps"])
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
	result, err := e.Query(ctx, QueryFilter{Range: "all", Provider: "channel", UpstreamModel: "another"})
	if err != nil || len(result.Data) != 1 || result.Data[0].Stats["passive"].(map[string]any)["suspect"] != float64(0) {
		t.Fatal(err, result.Data)
	}
}
func TestTracePassiveAllowlist(t *testing.T) {
	d := traceTransport(`{"passive":{"id":"secret","access":"null","top_p":"0.98","requested_098":false,"sent_098":true}}`)
	if d["access_programs"] != "null" || d["specified_098"] != true || d["id"] != nil {
		t.Fatal(d)
	}
	d = traceTransport(`{"passive":{"access":"secret","top_p":"private","requested_098":false,"sent_098":false}}`)
	if d["access_programs"] != nil || d["top_p"] != nil {
		t.Fatal(d)
	}
}
