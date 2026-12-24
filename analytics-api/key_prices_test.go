package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testRates(input float64) *overrideRates {
	zero, yes := 0.0, true
	return &overrideRates{Input: &input, Output: &zero, Read: &zero, Write: &zero, Hour: &zero, Verified: &yes}
}

func TestKeyPricesAcrossKeysSourcesAndTiers(t *testing.T) {
	e := stateTestEngine(t)
	ctx := context.Background()
	sale, globalSale := 5.0, 2.5
	on, off := true, false
	base := Price{Model: "gpt-5.5", Verified: true, Input: 5, SalePercent: &globalSale, LongContextPremium: &off}
	if err := e.SavePrice(ctx, base); err != nil {
		t.Fatal(err)
	}
	scope := priceScope{"primary", "b"}
	v, err := e.keyPriceView(ctx, scope, true)
	if err != nil {
		t.Fatal(err)
	}
	m := priceMutation{scope, base.Model, "operation-1", v.Versions[base.Model], &priceOverride{Rates: testRates(4), Sale: &sale, Long: &on}}
	saved, err := e.saveKeyPrice(ctx, "operator", m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.saveKeyPrice(ctx, "operator", m); err != nil {
		t.Fatal("retry", err)
	}
	m.Operation = "operation-2"
	if _, err = e.saveKeyPrice(ctx, "operator", m); !errors.Is(err, errPriceConflict) {
		t.Fatal("expected conflict", err)
	}
	now := time.Now().UTC().Truncate(time.Minute)
	var facts []Fact
	for _, key := range []string{"a", "b"} {
		for j := 0; j < 5; j++ {
			input := int64(200000)
			facts = append(facts, Fact{Schema: 1, Kind: "request", SourceID: "primary", KeyID: key, EventID: fmt.Sprint(key, j), Model: "public", UpstreamModel: "gpt-5.5-v1", Provider: "p", InputTokens: &input, Outcome: "success", AtMS: now.Add(-time.Minute).UnixMilli()})
		}
		for j, hrs := range []int{2, 4} {
			input := int64(300000)
			facts = append(facts, Fact{Schema: 1, Kind: "request", SourceID: "primary", KeyID: key, EventID: fmt.Sprint("tier", key, j), Model: "public", UpstreamModel: "gpt-5.5-v1", Provider: "p", InputTokens: &input, Outcome: "success", AtMS: now.Add(-time.Duration(hrs) * time.Hour).UnixMilli()})
		}
	}
	other := facts[7]
	other.SourceID = "other"
	other.EventID = "other"
	facts = append(facts, other)
	if err = e.Import(ctx, "test", "key-prices", facts); err != nil {
		t.Fatal(err)
	}
	check := func(source, key, window string, cost, revenue float64, mixed bool) {
		t.Helper()
		r, err := e.Query(ctx, QueryFilter{Range: window, KeyID: key, SourceID: source})
		if err != nil || len(r.Data) != 1 {
			t.Fatalf("query: %v rows %d", err, len(r.Data))
		}
		if (r.Data[0].Stats["mixed_sale_percent"] == true) != mixed {
			t.Fatalf("wrong mixed flag: %v", r.Data[0].Stats)
		}
		for _, s := range []map[string]any{r.Total, r.Data[0].Stats, r.Models[0]} {
			for field, want := range map[string]float64{"estimated_cost_usd": cost, "estimated_revenue_usd": revenue} {
				got, ok := s[field].(float64)
				if !ok || math.Abs(got-want) > 1e-8 {
					t.Fatalf("%s %s %s %s got %v want %v", source, key, window, field, s[field], want)
				}
			}
		}
	}
	check("primary", "", "1h", 9, .325, true)
	check("primary", "b", "1h", 4, .2, false)
	check("other", "b", "1h", 1, .025, false)
	check("primary", "", "24h", 16.8, .64, true)
	for i := 0; i < 6; i++ {
		seeded, err := e.seedPriceTierHour(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !seeded {
			break
		}
	}
	check("primary", "", "24h", 16.8, .64, true)
	current, err := e.keyPriceView(ctx, scope, true)
	if err != nil || len(current.Aliases[base.Model]) != 1 || current.Aliases[base.Model][0] != "public" {
		t.Fatalf("aliases %v %v", current.Aliases, err)
	}
	m.Version = saved.Versions[base.Model]
	zero := 0.0
	m.Override = &priceOverride{Sale: &zero}
	v, err = e.saveKeyPrice(ctx, "operator", m)
	if err != nil {
		t.Fatal(err)
	}
	base.Input = 7
	if err = e.SavePrice(ctx, base); err != nil {
		t.Fatal(err)
	}
	check("primary", "b", "1h", 7, 0, false)
	m.Operation = "operation-3"
	m.Version = v.Versions[base.Model]
	m.Override = &priceOverride{}
	if _, err = e.saveKeyPrice(ctx, "operator", m); !errors.Is(err, errPriceConflict) {
		t.Fatal("stale global", err)
	}
	v, err = e.keyPriceView(ctx, scope, false)
	if err != nil {
		t.Fatal(err)
	}
	m.Version = v.Versions[base.Model]
	if _, err = e.saveKeyPrice(ctx, "operator", m); err != nil {
		t.Fatal(err)
	}
	check("primary", "", "1h", 14, .35, false)
}

func TestKeyPriceHTTPMembershipAndValidation(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/api-keys" {
			t.Errorf("unexpected gateway request %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"can_inspect_all":true,"data":[{"key_id":"known","position":1}]}`)
	}))
	defer gateway.Close()
	s, err := NewService(stateTestEngine(t), Config{Upstream: gateway.URL, SourceID: "primary"})
	if err != nil {
		t.Fatal(err)
	}
	request := func(m priceMutation, expected int) keyPriceView {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("PUT", "/v1/key-prices", strings.NewReader(mustJSON(m)))
		req.Header.Set("Authorization", "Bearer test-admin")
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != expected {
			t.Fatalf("response %d %s", rec.Code, rec.Body.String())
		}
		var v keyPriceView
		if expected == 200 {
			if err = json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
				t.Fatal(err)
			}
		}
		return v
	}
	m := priceMutation{priceScope{"primary", "wrong"}, "vendor/extra", "operation-one", "", &priceOverride{Rates: testRates(0)}}
	request(m, 403)
	m.Key = "known"
	m.Source = "other"
	request(m, 403)
	m.Source = "primary"
	m.Override.Rates.Read = nil
	request(m, 400)
	m.Override.Rates = testRates(0)
	v := request(m, 200)
	if v.Operations[m.Model] != m.Operation || v.Overrides[m.Model].Rates == nil {
		t.Fatal("missing receipt")
	}
	m.Operation = "operation-two"
	request(m, 409)
}

func TestLiteLLMPriceLookupAndOutage(t *testing.T) {
	input, zero, hour := 0.0000025, 0.0, 0.000006
	models := map[string]liteLLMModelPrice{
		"gpt-demo":    {Provider: "openai", Input: &input, ReadHit: &zero, Write1h: &hour, Source: "javascript:invalid"},
		"gpt-wrong":   {Provider: "azure", Input: &input},
		"gpt-retired": {Provider: "openai", Input: &input, Retired: "2020-01-01"},
	}
	q := quoteFromLiteLLM(models, "openai/gpt-demo", time.Now())
	if q.Input != "2.5" || q.Read != "0" || q.Output != "" || q.Write1h != "6" || q.Source != liteLLMSourceURL {
		t.Fatal(q)
	}
	for _, m := range []string{"gpt-wrong", "gpt-retired", "wrong/gpt-demo", "gpt-dem"} {
		if quoteFromLiteLLM(models, m, time.Now()).Model != "" {
			t.Fatal("unexpected match", m)
		}
	}
	c := quoteCache{models: models, updated: time.Now().Add(-time.Hour)}
	got, _, stale := c.load(context.Background(), func(context.Context) (map[string]liteLLMModelPrice, error) { return nil, errors.New("unavailable") })
	if !stale || got["gpt-demo"].Input == nil {
		t.Fatal("lost cached rates")
	}
}
