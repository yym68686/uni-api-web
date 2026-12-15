package main

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestChannelUsageCountsRequestsOnceAcrossAttempts(t *testing.T) {
	ctx := context.Background()
	e := stateTestEngine(t)
	yes := true
	sale := 10.0
	if err := e.SavePrice(ctx, Price{
		Model: "test-upstream", Input: 4, Output: 10, CacheRead: .5, CacheWrite: 6, CacheWrite1h: 12,
		Verified: true, LongContextPremium: &yes, ChargeCacheWrite: &yes, SalePercent: &sale,
	}); err != nil {
		t.Fatal(err)
	}
	input, read, write, hour, output := int64(300000), int64(200000), int64(50000), int64(20000), int64(2000)
	actual, latency := .30, 42.0
	at := time.Now().Add(-10 * time.Minute).UnixMilli()
	request := Fact{
		Schema: 1, EventID: "request", Kind: "request", RequestID: "req", SourceID: "s", KeyID: "k",
		Provider: "winner", Model: "alias", UpstreamModel: "test-upstream", Endpoint: "/v1/responses",
		Stream: true, AtMS: at, Outcome: "success", InputTokens: &input, OutputTokens: &output,
		CacheReadTokens: &read, CacheWriteTokens: &write, CacheWrite1hTokens: &hour, ActualCostUSD: &actual,
	}
	dispatch := request
	dispatch.EventID, dispatch.Kind, dispatch.DispatchMS = "dispatch", "dispatch", &latency
	attempt := request
	attempt.Kind, attempt.EventID, attempt.ResponseCreatedMS, attempt.DurationMS = "attempt", "winner-attempt", &latency, &latency
	retry := attempt
	retry.EventID, retry.Outcome, retry.ActualCostUSD = "retry", "failed", nil
	hedge := attempt
	hedge.EventID, hedge.Provider, hedge.Outcome = "hedge", "loser", "hedge_cancelled"
	other := request
	other.EventID, other.KeyID = "other", "other-key"
	if err := e.Import(ctx, "channel-attempts", "v1", []Fact{retry, attempt, hedge, other, dispatch}); err != nil {
		t.Fatal(err)
	}
	filter := QueryFilter{Range: "24h", SourceID: "s", KeyID: "k", Model: "alias", Stream: "true", Endpoint: "/v1/responses"}
	query := func() QueryResult {
		t.Helper()
		r, err := e.Query(ctx, filter)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	before := query()
	if len(before.Data) != 2 || before.Total["estimated_cost_usd"] != nil || before.Total["requests"] != float64(0) {
		t.Fatal("attempts created a client request", before.Total)
	}
	if err := e.Import(ctx, "channel-requests", "v1", []Fact{request}); err != nil {
		t.Fatal(err)
	}
	for _, window := range []string{"24h", "all"} {
		filter.Range = window
		r := query()
		if len(r.Data) != 2 || len(r.Models) != 1 || r.Total["attempts"] != int64(3) || r.Total["attempt_success"] != int64(1) || r.Total["attempt_failed"] != int64(1) {
			t.Fatal("unexpected channel or attempt totals", r.Total)
		}
		for _, row := range r.Data {
			stats := row.Stats
			if row.Provider == "loser" {
				if stats["requests"] != float64(0) || stats["cancelled"] != float64(1) || stats["usage_samples"] != float64(1) || stats["estimated_cost_usd"] == nil {
					t.Fatal("lost attempt diagnostics", stats)
				}
				continue
			}
			if row.Provider != "winner" || stats["started"] != int64(2) || stats["success"] != float64(1) || stats["failed"] != float64(1) ||
				stats["sale_percent"] != sale || stats["duration"].(map[string]any)["sample_count"] != int64(1) ||
				stats["request_to_dispatch"].(map[string]any)["sample_count"] != int64(1) {
				t.Fatal("attempt metrics or pricing changed", stats)
			}
			for _, field := range []string{
				"requests", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens",
				"cache_write_1h_tokens", "usage_samples", "priced_samples", "cache_samples", "known_estimated_usd",
				"estimated_cost_usd", "actual_cost_usd", "actual_cost_samples", "cache_rate",
			} {
				if stats[field] != r.Total[field] || stats[field] != r.Models[0][field] {
					t.Errorf("%s %s = %v, want request total %v", window, field, stats[field], r.Total[field])
				}
			}
			if got, ok := stats["estimated_cost_usd"].(float64); !ok || math.Abs(got-1.47) > 1e-9 {
				t.Errorf("got %v, want a single tiered request", stats["estimated_cost_usd"])
			}
		}
	}
	// An attempt with usage cannot fill in an unmeasured client request.
	missing := request
	missing.EventID, missing.Provider = "missing-request", "missing"
	missing.InputTokens, missing.OutputTokens, missing.CacheReadTokens, missing.CacheWriteTokens, missing.CacheWrite1hTokens, missing.ActualCostUSD = nil, nil, nil, nil, nil, nil
	attempt.EventID, attempt.Provider = "measured-attempt", "missing"
	if err := e.Import(ctx, "missing", "v1", []Fact{missing, attempt}); err != nil {
		t.Fatal(err)
	}
	filter.Provider = "missing"
	result := query()
	if len(result.Data) != 1 || result.Data[0].Stats["estimated_cost_usd"] != nil || result.Data[0].Stats["usage_samples"] != float64(0) {
		t.Fatal("attempt usage replaced missing request usage")
	}
	if stats := result.Data[0].Stats; stats["actual_cost_usd"] != actual || stats["actual_cost_samples"] != float64(1) {
		t.Error("lost cost reported only by upstream attempt", stats)
	}
}
