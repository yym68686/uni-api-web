package main

import (
	"context"
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestTokenVerificationRollupsPreserveChannelSuccessAndUsage(t *testing.T) {
	e := stateTestEngine(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)
	input := int64(1000)
	attempt := Fact{
		Schema: 1, SourceID: "primary", KeyID: "caller", Provider: "channel",
		Model: "alias", UpstreamModel: "actual", Endpoint: "/v1/responses", Stream: true,
		Kind: "attempt", EventID: "attempt", Outcome: "success", InputTokens: &input,
		AtMS: now.Add(-2 * time.Minute).UnixMilli(),
	}
	sample := func(id, outcome string, at time.Time, tokens string) Fact {
		f := attempt
		f.Kind, f.EventID, f.Outcome, f.AtMS = "token_verification", id, outcome, at.UnixMilli()
		f.InputTokens = nil
		f.TraceDetail = json.RawMessage(tokens)
		return f
	}
	older := sample("older", "abnormal", now.Add(-72*time.Hour),
		`{"reported_input_tokens":1500,"official_input_tokens":1000}`)
	recent := sample("recent", "abnormal", now.Add(-2*time.Minute),
		`{"reported_input_tokens":4000,"official_input_tokens":2000}`)
	normal := sample("normal", "normal", now.Add(-2*time.Minute),
		`{"reported_input_tokens":1000,"official_input_tokens":1000}`)
	unrelated := recent
	unrelated.EventID, unrelated.KeyID = "unrelated", "other"
	if err := e.Import(ctx, "batch-a", "one", []Fact{attempt, older, recent, normal, unrelated}); err != nil {
		t.Fatal(err)
	}
	if err := e.Import(ctx, "batch-b", "two", []Fact{recent}); err != nil {
		t.Fatal(err)
	}
	filter := QueryFilter{Range: "all", To: now.Unix(), SourceID: "primary",
		KeyID: "caller", Model: "alias", Provider: "channel", Endpoint: "/v1/responses", Stream: "true"}
	check := func(verified, abnormal, ratio float64) {
		t.Helper()
		result, err := e.Query(ctx, filter)
		if err != nil || len(result.Data) != 1 {
			t.Fatal(err, result.Data)
		}
		stats := result.Data[0].Stats
		if stats["token_verified_count"] != verified || stats["token_abnormal_count"] != abnormal ||
			math.Abs(stats["token_abnormal_mean_ratio"].(float64)-ratio) > 1e-9 ||
			stats["success_rate_denominator"] != int64(1) || stats["input_tokens"] != float64(input) {
			t.Fatalf("unexpected channel stats: %#v", stats)
		}
	}
	check(3, 2, 1.75)
	filter.Range = "15m"
	check(2, 1, 2)
}
