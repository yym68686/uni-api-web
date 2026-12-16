package main

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"testing"
	"time"
)

const opusExample = "claude-opus-5-5"
const opusPriceExpr = `tier("base", p * 5.6 + c * 29 + cr * 0.28 + cc * 7.25 + cc1h * 11.2)`

func TestNormalizedOfficialRequestBasis(t *testing.T) {
	e := stateTestEngine(t)
	ctx := context.Background()
	if err := e.SavePrice(ctx, Price{Model: opusExample, Verified: true, Input: 3, Output: 8, CacheRead: .4, CacheWrite: 99, CacheWrite1h: 88}); err != nil {
		t.Fatal(err)
	}
	input, read, hour, output := int64(19640881), int64(19316454), int64(321395), int64(48589)
	f := Fact{Schema: 1, Kind: "request", EventID: "request", AtMS: time.Now().Add(-3 * time.Minute).UnixMilli(), Model: "alias", UpstreamModel: opusExample, Provider: "ccode", Outcome: "success", InputTokens: &input, OutputTokens: &output, CacheReadTokens: &read, CacheWriteTokens: &hour, CacheWrite1hTokens: &hour}
	attempt := f
	attempt.Kind, attempt.EventID = "attempt", "bill"
	failed := attempt
	failed.Outcome, failed.Provider, failed.EventID = "failed", "only-attempts", "retry"
	missing := f
	missing.UpstreamModel, missing.EventID = "not-cataloged", "missing"
	if err := e.Import(ctx, "normalized-price", "v1", []Fact{f, attempt, failed, missing}); err != nil {
		t.Fatal(err)
	}
	out, err := e.Query(ctx, QueryFilter{Range: "24h"})
	if err != nil || len(out.Data) != 3 {
		t.Fatalf("rows %d, err %v", len(out.Data), err)
	}
	for _, row := range out.Data {
		value, ok := row.Stats["official_cost_usd"].(float64)
		if row.Provider == "ccode" && row.UpstreamModel == opusExample {
			if !ok || math.Abs(value-7.4183588) > 1e-10 || row.Stats["estimated_cost_usd"] == value {
				t.Fatalf("wrong official denominator %+v", row.Stats)
			}
		} else if ok {
			t.Fatalf("invented reference for %s / %s", row.Provider, row.UpstreamModel)
		}
	}
}

func TestNormalizedPublishedRules(t *testing.T) {
	zero := 0
	m := newAPIPrice{Model: opusExample, Mode: "tiered_expr", Expr: opusPriceExpr, Groups: []string{"max", "auto"}, QuotaType: &zero, Input: 3.5, CacheRead: .1}
	prices := publicGroupPrices([]newAPIPrice{m}, 500000)
	p := prices["max"][opusExample]
	if p != (subUnitPrices{5.6, 29, .28, 7.25, 11.2}) || prices["auto"] != nil {
		t.Fatal(prices)
	}
	if got := p.relative(opusExample); got != (subUnitPrices{1.4, 1.45, 1.4, 1.45, 1.4}) {
		t.Fatal(got)
	}
	if p.relative("no-official-price").valid() {
		t.Fatal("guessed unknown model")
	}
	bad := m
	bad.Expr = `len <= 100 ? tier("s",p * 1 + c * 1) : tier("l",p * 2 + c * 4)`
	if bad.unitPrices(500000).valid() || publicGroupPrices([]newAPIPrice{m, bad}, 0)["max"][opusExample].valid() {
		t.Fatal("unsupported or conflicting price")
	}
	r := newAPIPrice{Model: opusExample, QuotaType: &zero, Mode: "ratio", Input: 2, Output: 5, CacheRead: .05}
	if r.unitPrices(500000) != (subUnitPrices{Input: 4, Output: 20, Read: .2}) || r.unitPrices(0).valid() {
		t.Fatal("quota conversion")
	}
}

func TestNormalizedRatePublicRefreshNoCredentials(t *testing.T) {
	s, account, owner, _ := spendTestService(t)
	db := s.control.db
	ctx := context.Background()
	var base string
	if err := db.QueryRow(`UPDATE console_sub_accounts SET provider_kind='newapi',rate_coefficient=0.5 WHERE id=$1 RETURNING base`, account).Scan(&base); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO console_site_groups(id,account_id,remote_key) VALUES (7,$1,'max')`, account); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE console_sub_targets SET active=true,billing='{"rate":0.75,"source":"panel","checked_at":17}' WHERE account_id=$1`, account); err != nil {
		t.Fatal(err)
	}
	withSpendUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/pricing" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("expected public pricing only", r.Method, r.URL.Path)
		}
		zero := 0
		writeJSON(w, 200, map[string]any{"success": true, "data": []newAPIPrice{{Model: opusExample, Mode: "tiered_expr", Expr: opusPriceExpr, Groups: []string{"max"}, QuotaType: &zero}}})
	}))
	if err := s.refreshNewAPIPrices(ctx, base); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := db.QueryRow(`select billing from console_sub_targets where account_id=$1`, account).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var billing subBilling
	if err := json.Unmarshal(raw, &billing); err != nil || billing.CheckedAt != 17 || billing.Source != "panel" || *billing.Rate != .75 || billing.Prices[opusExample].Input != 5.6 {
		t.Fatal(string(raw), err)
	}
	if _, err := db.Exec(`UPDATE console_sub_accounts SET state='running',job_id='price-sync' WHERE id=$1`, account); err != nil {
		t.Fatal(err)
	}
	if err := s.subSaveSyncKey(ctx, account, "price-sync", 7, subRemoteKey{ID: 99, Key: "test"}, subBilling{Rate: usageFloat(.75), Source: "key", CheckedAt: 18}, false); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT billing FROM console_sub_targets WHERE account_id=$1`, account).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	billing = subBilling{}
	if err := json.Unmarshal(raw, &billing); err != nil || billing.Source != "key" || billing.CheckedAt != 18 || billing.Prices[opusExample].Output != 29 {
		t.Fatalf("fresh public prices lost on key sync: %s", raw)
	}
	expired := billing
	expired.PublishedAt = time.Now().Add(-25 * time.Hour).Unix()
	expired.normalizePublished()
	if expired.Published != nil || expired.Prices != nil || expired.PublishedAt != 0 {
		t.Fatal("stale public price")
	}
	billing.normalizePublished()
	refs, err := s.control.subChannelRefs(ctx, owner)
	if err != nil || len(refs) != 1 {
		t.Fatal(err)
	}
	ch := subInstalledChannel{SourceID: "site", Provider: "name", AccountID: account, GroupID: 7, Models: []string{"alias"}, ModelMappings: map[string]string{"alias": opusExample}}
	got := subChannelModelRates([]subInstalledChannel{ch}, refs, nil, time.Now())["site"]["name"][opusExample]
	if got.Quote == nil || got.Quote.highest() != .54375 || got.Coefficient != .5 || *got.Rate != .375 {
		t.Fatalf("rate %+v", got)
	}
	row := managementQueryRow{Target: subTarget{Billing: &billing, RateCoefficient: .5}}
	if r := managementCostRate(row, opusExample, time.Now().Unix()); r.Rate == nil || *r.Rate != .54375 {
		t.Fatal(r)
	}
}

func TestNormalizedRateEvidenceAndFilter(t *testing.T) {
	now := time.Now().Unix()
	u := subUsage{InputPrice: usageFloat(5.6), OutputPrice: usageFloat(29), CacheReadPrice: usageFloat(.28)}
	d := subObservedRate{ObservedAt: now - 5, Rate: .75, Units: detectedUnits(opusExample, u)}
	pub := subUnitPrices{Input: 1, Output: 1}
	if q := fallbackQuote(d, pub, usageFloat(.7), 1, now); q == nil || q.Source != "observed" || q.highest() != 1.0875 {
		t.Fatal(q)
	}
	if q := fallbackQuote(d, pub, usageFloat(.7), 1, now+86400); q == nil || q.Source != "advertised" || q.highest() != .7 {
		t.Fatal(q)
	}
	if q := fallbackQuote(d, subUnitPrices{}, usageFloat(.7), 1, now+86400); q == nil || q.Source != "historical" || q.highest() != 1.0875 {
		t.Fatal(q)
	}
	if q := fallbackQuote(subObservedRate{}, subUnitPrices{}, usageFloat(.7), 1, now); q != nil {
		t.Fatal(q)
	}
	rows := []managementQueryRow{
		{ID: "max", Target: subTarget{Billing: &subBilling{Rate: usageFloat(.75)}, ObservedRates: map[string]subObservedRate{opusExample: d}}},
		{ID: "no-base", Target: subTarget{Billing: &subBilling{Rate: usageFloat(.1)}}},
		{ID: "plain", Target: subTarget{Billing: &subBilling{Rate: usageFloat(.95), Published: map[string]subUnitPrices{opusExample: pub}}}},
	}
	f := managementQueryFilters{GroupStatus: "all", Model: opusExample, Sort: "asc"}
	out := filterManagementQueryRows(rows, f, managementFilterEvidence{})
	if len(out.Rows) != 3 || out.Rows[0].ID != "plain" || out.Rows[2].ID != "no-base" || len(out.Rates) != 2 || out.Rates[1] != 1.0875 {
		t.Fatal(out.Rates)
	}
	f.MaxRate = "1"
	out = filterManagementQueryRows(rows, f, managementFilterEvidence{})
	if len(out.Rows) != 1 || out.Rows[0].ID != "plain" {
		t.Fatal(out.Rates)
	}
}
