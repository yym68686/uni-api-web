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

func TestExactRequestPricesAreIndependentAcrossAliasesAndSuffixes(t *testing.T) {
	e := stateTestEngine(t)
	ctx := context.Background()
	scope := priceScope{"primary", "one"}
	const base = "deepseek-v4.1-flash-1214"
	const normal = base + "-abliterated"
	const fast = normal + "-fast"
	oldSale, newSale, zero := 75.0, 28.0, 0.0
	on := true
	if err := e.SavePrice(ctx, Price{Model: base, Input: 1, Verified: true}); err != nil {
		t.Fatal(err)
	}
	v, err := e.keyPriceView(ctx, scope, false)
	if err != nil {
		t.Fatal(err)
	}
	legacy := priceMutation{scope, base, "legacy-rule", v.Versions[base], &priceOverride{Sale: &oldSale}}
	v, err = e.saveKeyPrice(ctx, "operator", legacy)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Minute)
	var facts []Fact
	for i, item := range [][3]string{{normal, base, "one"}, {fast, base, "one"}, {fast, fast, "one"}, {base, base, "one"}, {fast, base, "two"}, {"public-alias", base, "one"}} {
		input := int64(300000)
		facts = append(facts, Fact{Schema: 1, Kind: "request", SourceID: "primary", KeyID: item[2], EventID: fmt.Sprint("request", i), Model: item[0], UpstreamModel: item[1], Provider: "relay", InputTokens: &input, Outcome: "success", AtMS: now.Add(-2 * time.Hour).UnixMilli()})
	}
	if err = e.Import(ctx, "test", "request-price", facts); err != nil {
		t.Fatal(err)
	}
	v, err = e.keyPriceView(ctx, scope, true)
	if err != nil || len(v.Upstreams[fast]) != 2 || len(v.Upstreams[normal]) != 1 {
		t.Fatalf("lost requested IDs %v %v", v.Upstreams, err)
	}
	save := func(name, op string, o priceOverride) {
		t.Helper()
		m := modelPriceMutation{priceMutation: priceMutation{scope, name, op, v.Versions[name], &o}, Exact: true, Reference: base, ReferenceVersion: v.Versions[base]}
		v, err = e.saveModelPrice(ctx, "operator", m)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = e.saveModelPrice(ctx, "operator", m); err != nil {
			t.Fatal("replayed", err)
		}
	}
	check := func(model, key string, cost, revenue float64) {
		t.Helper()
		r, err := e.Query(ctx, QueryFilter{SourceID: "primary", KeyID: key, Model: model, Range: "24h"})
		if err != nil {
			t.Fatal(err)
		}
		for field, want := range map[string]float64{"estimated_cost_usd": cost, "estimated_revenue_usd": revenue} {
			got, ok := r.Total[field].(float64)
			if !ok || math.Abs(got-want) > 1e-8 {
				t.Fatalf("%s %s %s got %v want %v", model, key, field, got, want)
			}
		}
	}
	check(fast, "one", .6, .45)
	save(fast, "save-fast", priceOverride{Rates: testRates(3), Sale: &newSale, Long: &on})
	save(base, "save-base", priceOverride{Sale: &zero})
	save("public-alias", "save-other", priceOverride{Sale: &newSale})
	check(fast, "one", 3.6, 1.008)
	check(fast, "two", .6/2, .0075)
	check(normal, "one", .3, .225)
	check(base, "one", .3, 0)
	check("public-alias", "one", .3, .084)
	for i := 0; i < 5; i++ {
		seeded, err := e.seedPriceTierHour(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !seeded {
			break
		}
	}
	check(fast, "one", 3.6, 1.008)
	save(fast, "reset-fast", priceOverride{})
	check(fast, "one", .6, .015)
	check(normal, "one", .3, .225)
	if err = e.SavePrice(ctx, Price{Model: fast, Source: "manual-exact", Input: 2, Verified: true}); err != nil {
		t.Fatal(err)
	}
	check(fast, "one", 1.2, .03)
	check(normal, "one", .3, .225)
	stale := modelPriceMutation{priceMutation: priceMutation{scope, fast, "stale-fast", v.Versions[fast], &priceOverride{Sale: &zero}}, Exact: true, Reference: base, ReferenceVersion: v.Versions[base]}
	if _, err = e.saveModelPrice(ctx, "operator", stale); !errors.Is(err, errPriceConflict) {
		t.Fatalf("expected stale rejection, got %v", err)
	}
}
