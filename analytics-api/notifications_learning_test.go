package main

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"
)

func TestNoticeAdaptiveForecast(t *testing.T) {
	now := time.Now().Unix() / 900 * 900
	c := noticeConfig{Rules: defaultRules()}
	b := map[int64]float64{}
	for i := int64(1); i <= 28*96; i++ {
		b[now-i*900] = 1
	}
	for i := int64(1); i <= 4; i++ {
		b[now-i*900] = 5
	}
	w := forecastWallet{samples: b}
	v := estimateSpend(w, c, 8, now, nil)
	if v.Learned || v.Calibrated || v.Expected != 160 || v.Upper != 200 || v.Inputs[4] != 32 {
		t.Fatal(v)
	}
	var hist []forecastScore
	for i := 1; i <= 40; i++ {
		hist = append(hist, forecastScore{Start: now - int64(i)*8*3600, Inputs: v.Inputs, Baseline: 160, Challenger: 36, Actual: 32, Expected: 32})
	}
	v = estimateSpend(w, c, 8, now, hist)
	if !v.Learned || v.Expected >= 160 || !v.Calibrated || v.Upper >= 1.25*v.Expected || len(v.Curve) != 32 {
		t.Fatal(v)
	}
	sum := 0.
	for _, n := range v.Curve {
		sum += n
	}
	if math.Abs(sum-v.Expected) > .0001 {
		t.Fatal("curve", sum, v)
	}
	c.Rules.Quantile = 99
	if estimateSpend(w, c, 8, now, hist).Calibrated {
		t.Fatal("premature P99")
	}
	for i := range hist {
		hist[i].Challenger = 1
		hist[i].Baseline = 32
	}
	if estimateSpend(w, c, 8, now, hist).Learned {
		t.Fatal("inferior candidate promoted")
	}
	w.Rule.Hourly = 7
	w.Rate = 7
	if v = estimateSpend(w, c, 8, now, hist); v.Expected != 56 || v.Calibrated || v.Learned {
		t.Fatal("manual forecast", v)
	}
}
func TestNoticeFundingLimits(t *testing.T) {
	a, b := 6., 1.
	data := []forecastWallet{
		{noticeWallet: noticeWallet{ID: "A", Name: "A", Balance: &a, Fresh: true, site: "one", Coefficient: .5}, Rate: 10, Rule: walletRule{Cap: 12, Step: 2}},
		{noticeWallet: noticeWallet{ID: "B", Name: "B", Balance: &b, Fresh: true, site: "one", Coefficient: 10}, Rate: 10, Rule: walletRule{Yuan: 1, Step: 2}},
	}
	c := defaultRules()
	c.Budget = 11
	p := sleepPlan{Hours: 1, Created: 1000}
	pricePlan(c, &p, data, nil, nil)
	if p.Total != 11 || p.Rows[0].Planned != 2 || p.Rows[1].Planned != 10 || !p.Constrained || !p.Partial || p.Rows[0].DepletedAt != 3160 || p.EstimatedPrices != 1 {
		t.Fatal(p)
	}
	if p.Rows[1].UnitPrice != 1 || p.Rows[0].UnitPrice != .5 || p.Rows[0].EndBalance == nil || *p.Rows[0].EndBalance != -4 {
		t.Fatal(p.Rows)
	}
	msg := (&Service{}).planMessage(&p).pages()[0].plain
	if !strings.Contains(msg, "仍有缺口") || !strings.Contains(msg, "预计时段内耗尽") {
		t.Fatal(msg)
	}
	c.Budget = 0
	p = sleepPlan{Hours: 1}
	pricePlan(c, &p, data, nil, nil)
	if p.Rows[0].Planned+p.Rows[1].Planned > 12 || !p.Constrained {
		t.Fatal(p)
	}
}
func TestNoticeAlternativeIsAdvisory(t *testing.T) {
	a, b, z := 10., 1., 0.
	var data []forecastWallet
	for i, w := range []*float64{&a, &b, &z} {
		name := []string{"A", "B", "C"}[i]
		data = append(data, forecastWallet{noticeWallet: noticeWallet{ID: name, Name: name, site: name, Balance: w, Fresh: true}, Rate: []float64{10, 1, 1}[i], Rule: walletRule{Yuan: []float64{1, 2, .5}[i]}})
	}
	d := planLoad{wallet: "A", cost: 10}
	p := sleepPlan{Hours: 1, candidates: map[planLoad][]alternative{d: {{"B", 1}, {"C", 1}}}}
	pricePlan(defaultRules(), &p, data, []planLoad{d}, map[planLoad]alternative{d: {"B", 1}})
	if len(p.Suggestions) != 1 || p.Rows[1].Reserve != 12.5 || p.Rows[2].Reserve != 0 {
		t.Fatal(p)
	}
}
func TestNoticeCensoredReview(t *testing.T) {
	start, end := int64(1000), int64(4600)
	a, b, z := 20., 10., 0.
	w := planRow{ID: "w", Balance: &a, Checked: start, Rate: 10}
	var points []checkpoint
	for at := start + 300; at <= end; at += 300 {
		points = append(points, checkpoint{at: at, route: "a", wallets: map[string]balancePoint{"w": {at, &b, false}}})
	}
	review := func() reviewRow { return reconcilePoints(w, points, start, end, "a") }
	if x := review(); x.Reason != "" || x.Depleted || *x.EndBalance != 10 {
		t.Fatal(x)
	}
	points[1].route = "b"
	if review().Reason == "" {
		t.Fatal("route change")
	}
	points[1].route = "a"
	points[3].issue = "出现最终 503"
	if review().Reason == "" {
		t.Fatal("outage")
	}
	points[3].issue = ""
	points[2].wallets["w"] = balancePoint{start + 900, &z, false}
	if !review().Depleted || review().Reason == "" {
		t.Fatal("balance censored")
	}
}
func TestNoticeForecastLedger(t *testing.T) {
	s, a, src := bindingFixture(t, "https://wallet.example")
	ctx := context.Background()
	db := s.control.db
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, e := db.Exec(q, args...); must(e) }
	c := noticeConfig{Owner: a.Owner, Rev: 1, Rules: defaultRules(), Live: tgBinding{ID: 1, Chat: 42, Poll: true}}
	c.Rules.Enabled = true
	c.Rules.Source = src.ID
	c.Rules.Wallets[a.ID] = walletRule{}
	c.Rules.Review = true
	start := time.Now().Unix()/900*900 - 7200 + 127
	end := start + 3600
	exec("insert into console_users(username,password_hash) values($1,'x')", a.Owner)
	t.Cleanup(func() {
		db.Exec("delete from console_recharge_jobs where owner=$1", a.Owner)
		db.Exec("delete from console_notify_usage where owner=$1", a.Owner)
		db.Exec("delete from console_notify_outbox where owner=$1", a.Owner)
		db.Exec("delete from console_users where username=$1", a.Owner)
	})
	exec("insert into console_notify(owner,revision,rules) values($1,1,$2)", a.Owner, mustJSON(c.Rules))
	exec("insert into console_sub_account_spend_cache(account_id,wanted_from,wanted_to,covered_from,covered_to) values($1,$2,$3,$2,$3)", a.ID, (start-12*3600)*1000, (end+1800)*1000)
	for i, at := range []int64{start - 20, start + 50, start + 1000, end - 20, end + 20} {
		exec("insert into console_sub_spend_logs(account_id,key_id,log_id,at_ms,actual_cost) values($1,42,$2,$3,2)", a.ID, i+1, at*1000)
	}
	must(s.backfillUsage(ctx, c, end+1800))
	before, after, credit := 20., 15., 5.
	v := estimate{Expected: 7, Upper: 9, Baseline: 7, Challenger: 6, Inputs: predictors{6, 7, 8, 9, 10}}
	p := sleepPlan{Created: start, Hours: 1, route: "route", Rows: []planRow{{ID: a.ID, Name: "A", Model: v, Rate: 7, Balance: &before, Checked: start - 30}}}
	raw, e := (rechargeContext{Credit: &credit}).marshal()
	must(e)
	enc, e := s.control.encrypt(string(raw))
	must(e)
	exec("insert into console_recharge_jobs(id,owner,account_id,quote_id,idempotency_key,state,public,encrypted_context,updated_at) values($1,$2,$3,$1,$1,'done','{}',$4,to_timestamp($5))", randomID(), a.Owner, a.ID, enc, start+50)
	for at := start + 300; at <= end; at += 300 {
		exec("insert into console_notify_points(owner,slot,sampled,route,issue,balances) values($1,$2,$3,'route','',$4)", a.Owner, at/300*300, at+30, mustJSON(map[string]balancePoint{a.ID: {at + 30, &after, false}}))
	}
	tx, e := db.Begin()
	must(e)
	must(saveTrial(ctx, tx, c, "live", &p, false, true))
	must(tx.Commit())
	more, e := s.reviewNext(ctx, c, end+1200)
	must(e)
	if !more {
		t.Fatal("missing trial")
	}
	review, e := s.lastReview(ctx, c)
	must(e)
	if review == nil || review.Verified != 1 || review.Actual != 6 || review.AbsError != 1 || review.Rows[0].Credits != 5 {
		t.Fatalf("%+v", review)
	}
	if again, e := s.reviewNext(ctx, c, end+1500); again || e != nil {
		t.Fatal("duplicate review", again, e)
	}
	var sent int
	must(db.QueryRow("select count(*) from console_notify_outbox where owner=$1", a.Owner).Scan(&sent))
	if sent != 1 {
		t.Fatal(sent)
	}
	exec("insert into console_notify_scores(owner,wallet,hours,started,route,score) select owner,wallet,hours,started-1200,route,score from console_notify_scores where owner=$1", a.Owner)
	records, e := s.trainingSet(ctx, c, 1, "route", end+1300)
	must(e)
	if len(records[a.ID]) != 1 || records[a.ID][0].Actual != 6 {
		t.Fatal(records)
	}
	records, e = s.trainingSet(ctx, c, 1, "changed", end+1300)
	must(e)
	if len(records[a.ID]) != 0 {
		t.Fatal(records)
	}
	c.Rev++
	other, e := s.lastReview(ctx, c)
	must(e)
	if other != nil {
		t.Fatal("old report disclosed")
	}
	c.Rev--
	exec("delete from console_recharge_jobs where owner=$1", a.Owner)
	review.Rows[0].Credits = 0
	must(s.reviewSpend(ctx, a.Owner, review))
	if review.Rows[0].Reason == "" || review.Rows[0].Unexplained != 5 {
		t.Fatal("unconfirmed recharge")
	}
	must(s.shadows(ctx, c, end+1200, "route"))
	must(s.shadows(ctx, c, end+1200, "route"))
	var count int
	must(db.QueryRow("select count(*) from console_notify_forecasts where owner=$1 and shadow", c.Owner).Scan(&count))
	s.engine = stateTestEngine(t)
	now := time.Now().Unix()
	_, e = s.engine.DB.ExecContext(ctx, "INSERT INTO ingest_sources(source_id,last_received_ms,first_received_ms,last_event_ms) VALUES(?,?,?,0)", src.ID, now*1000, (now-1000)*1000)
	must(e)
	must(s.capturePoint(ctx, c, now, "route"))
	var issue string
	must(db.QueryRow("select issue from console_notify_points where owner=$1 order by sampled desc limit 1", a.Owner).Scan(&issue))
	if issue != "" {
		t.Fatal(issue)
	}
	if count != 6 {
		t.Fatal(count)
	}
}
