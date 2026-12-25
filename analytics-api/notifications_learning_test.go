package main

import (
	"context"
	"encoding/json"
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
		points = append(points, checkpoint{at: at, route: "a", wallets: map[string]balancePoint{"w": {Checked: at, Balance: &b}}})
	}
	review := func() reviewRow { return reconcilePoints(w, points, start, end, "a") }
	if x := review(); x.Reason != "" || x.Depleted || *x.EndBalance != 10 {
		t.Fatal(x)
	}
	points[1].route = "b"
	if review().Reason == "" {
		t.Fatal("route change")
	}
	w.Route = "same"
	for _, p := range points {
		v := p.wallets["w"]
		v.Route = "same"
		p.wallets["w"] = v
	}
	if x := review(); x.Reason != "" {
		t.Fatal("unrelated revision", x)
	}
	item := points[1].wallets["w"]
	item.Route = "changed"
	points[1].wallets["w"] = item
	points[1].route = "a"
	if review().Reason == "" {
		t.Fatal("wallet binding changed without global revision")
	}
	w.Route = ""
	points[3].issue = "出现最终 503"
	if review().Reason == "" {
		t.Fatal("outage")
	}
	points[3].issue = ""
	points[2].wallets["w"] = balancePoint{Checked: start + 900, Balance: &z}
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
	routes := forecastRoutes{Global: "route", Wallet: map[string]string{a.ID: "a"}}
	original := 8.
	p := sleepPlan{Created: start, Hours: 1, routes: routes, Rows: []planRow{{BaselineTopup: &original, Planned: credit, ID: a.ID, Name: "A", Model: v, Rate: 7, Balance: &before, Checked: start - 30}}}
	raw, e := (rechargeContext{Credit: &credit}).marshal()
	must(e)
	enc, e := s.control.encrypt(string(raw))
	must(e)
	exec("insert into console_recharge_jobs(id,owner,account_id,quote_id,idempotency_key,state,public,encrypted_context,created_at,updated_at) values($1,$2,$3,$1,$1,'done','{}',$4,to_timestamp($5)-interval '10 seconds',to_timestamp($5))", randomID(), a.Owner, a.ID, enc, start+50)
	for at := start + 300; at <= end; at += 300 {
		exec("insert into console_notify_points(owner,slot,sampled,route,issue,balances) values($1,$2,$3,'route','',$4)", a.Owner, at/300*300, at+30, mustJSON(map[string]balancePoint{a.ID: {Checked: at + 30, Balance: &after, Route: "a"}}))
	}
	tx, e := db.Begin()
	must(e)
	must(saveTrial(ctx, tx, c, "live", &p, false, true))
	must(tx.Commit())
	// Notification-only edits must not discard a mature wallet forecast.
	c.Rules.Threshold++
	c.Rules.At = "21:30"
	c.Rules.Quiet = true
	c.Rev++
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
	if sent != 0 {
		t.Fatal(sent)
	}
	// A new report on the current revision still queues exactly once.
	tx, e = db.Begin()
	must(e)
	must(saveTrial(ctx, tx, c, "new", &p, false, true))
	must(tx.Commit())
	more, e = s.reviewNext(ctx, c, end+1500)
	must(e)
	must(db.QueryRow("select count(*) from console_notify_outbox where owner=$1", a.Owner).Scan(&sent))
	if !more || sent != 1 {
		t.Fatal("missing current report", sent)
	}
	exec("insert into console_notify_scores(owner,wallet,hours,started,route,score) select owner,wallet,hours,started-1200,route,score from console_notify_scores where owner=$1", a.Owner)
	records, e := s.trainingSet(ctx, c, 1, routes, end+1300)
	must(e)
	if len(records[a.ID]) != 1 || records[a.ID][0].Actual != 6 {
		t.Fatal(records)
	}
	exec("insert into console_notify_scores(owner,wallet,hours,started,route,score) select owner,wallet,hours,started-10800,'older',score-'Profile'-'Route'-'Saved' from console_notify_scores where owner=$1", a.Owner)
	path := "/v1/notifications/learning?hours=1"
	if w := detectionRequest(t, s, "", "GET", path, nil); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := detectionRequest(t, s, a.Owner, "GET", path+"00", nil); w.Code != 400 {
		t.Fatal(w.Code)
	}
	reply := detectionRequest(t, s, a.Owner, "GET", path, nil)
	var report learningReport
	if reply.Code != 200 || reply.Header().Get("Cache-Control") != "no-store" || strings.Contains(reply.Body.String(), "Profile") || json.Unmarshal(reply.Body.Bytes(), &report) != nil || len(report.Rows) != 1 {
		t.Fatal(reply.Code, reply.Body.String())
	}
	row := report.Rows[0]
	if row.Legacy == nil || row.Legacy.Samples != 1 || *row.Legacy.MAE != 1 || row.Samples != 1 || row.Settled != 1 || row.Saved == nil || *row.Saved != 3 || row.MAE == nil || *row.MAE != 1 {
		t.Fatalf("%+v", row)
	}
	routes.Global = "changed"
	records, e = s.trainingSet(ctx, c, 1, routes, end+1300)
	must(e)
	if len(records[a.ID]) != 1 || records[a.ID][0].Discounted {
		t.Fatal(records)
	}
	routes.Wallet[a.ID] = "b"
	records, e = s.trainingSet(ctx, c, 1, routes, end+1300)
	must(e)
	if len(records[a.ID]) != 1 || !records[a.ID][0].Discounted {
		t.Fatal(records)
	}
	c.Rules.Zone = "UTC"
	records, e = s.trainingSet(ctx, c, 1, routes, end+1300)
	must(e)
	if len(records[a.ID]) != 0 {
		t.Fatal(records)
	}
	c.Rules.Zone = defaultRules().Zone
	c.Rev++
	c.Live.Chat++
	other, e := s.lastReview(ctx, c)
	must(e)
	if other != nil {
		t.Fatal("old report disclosed")
	}
	c.Live.Chat--
	c.Rev--
	exec("delete from console_recharge_jobs where owner=$1", a.Owner)
	review.Rows[0].Credits = 0
	must(s.reviewSpend(ctx, a.Owner, review))
	if review.Rows[0].Reason == "" || review.Rows[0].Unexplained != 5 {
		t.Fatal("unconfirmed recharge")
	}
	must(s.shadows(ctx, c, end+1200, routes))
	must(s.shadows(ctx, c, end+1200, routes))
	var count int
	must(db.QueryRow("select count(*) from console_notify_forecasts where owner=$1 and shadow", c.Owner).Scan(&count))
	s.engine = stateTestEngine(t)
	now := time.Now().Unix()
	_, e = s.engine.DB.ExecContext(ctx, "INSERT INTO ingest_sources(source_id,last_received_ms,first_received_ms,last_event_ms) VALUES(?,?,?,0)", src.ID, now*1000, (now-1000)*1000)
	must(e)
	must(s.capturePoint(ctx, c, now, routes))
	var issue string
	must(db.QueryRow("select issue from console_notify_points where owner=$1 order by sampled desc limit 1", a.Owner).Scan(&issue))
	if issue != "" {
		t.Fatal(issue)
	}
	if count != 6 {
		t.Fatal(count)
	}
}

func TestNoticeWalletRouteIsolation(t *testing.T) {
	g := managementGatewayFacts{Keys: []managementGatewayKey{{ID: "k"}}, Routes: map[string][]managementModel{"k": {{Provider: "a", Model: "m"}, {Provider: "c", Model: "other"}, {Provider: "b", Model: "m"}}}, Controls: map[string]any{}}
	selected := map[string]walletRule{"1": {}, "2": {}, "3": {}}
	bound := []qualityBinding{{Provider: "a", Account: "1"}, {Provider: "b", Account: "2"}, {Provider: "c", Account: "3"}}
	read := func(orders map[string]map[string][]string) map[string]string {
		return walletRouteDigests(g, bound, nil, orders, selected)
	}
	before := read(nil)
	g.Revision = "updated"
	g.Controls["rules"] = []retainedRule{{KeyID: "k", Model: "m", Order: []string{"b", "a"}}}
	after := read(nil)
	if before["1"] == after["1"] || before["2"] == after["2"] || before["3"] != after["3"] {
		t.Fatal(before, after)
	}
	active := map[string]map[string][]string{"k": {"m": {"a", "b"}, "other": {"c"}}}
	if mustJSON(read(active)) != mustJSON(before) {
		t.Fatal("inactive legacy rule affected active groups")
	}
	active["k"]["m"] = []string{"a"}
	disabled := read(active)
	if disabled["1"] != before["1"] || disabled["2"] == before["2"] || disabled["3"] != before["3"] {
		t.Fatal("disabled tail")
	}
	g.Routes["k"][0].Upstream = "replacement"
	if read(active)["1"] == disabled["1"] || read(active)["3"] != before["3"] {
		t.Fatal("provider changed")
	}
}

func TestNoticeDiscountLearning(t *testing.T) {
	now := time.Now().Unix() / 900 * 900
	w := forecastWallet{samples: map[int64]float64{}}
	for i := int64(1); i <= 12; i++ {
		w.samples[now-i*900] = 5
	}
	c := noticeConfig{Rules: defaultRules()}
	history := make([]forecastScore, 40)
	for i := range history {
		history[i] = forecastScore{Start: now - int64(i+1)*3600, Baseline: 20, Expected: 20, Actual: 12, Challenger: 12, Inputs: predictors{20, 20, 20, -1, -1}, Discounted: true}
	}
	estimate := func(n int) estimate { return estimateSpend(w, c, 1, now, history[:n]) }
	if v := estimate(40); v.Learned || v.Calibrated {
		t.Fatal("old routes alone", v)
	}
	history[0].Discounted = false
	if v := estimate(28); v.Learned {
		t.Fatal("7.75 effective samples", v)
	}
	if v := estimate(29); !v.Learned || v.Calibrated {
		t.Fatal("8 effective samples", v)
	}
	if v := errorQuantile([]weightedError{{0, 39}, {1, .25}, {10, .75}}, 40, 95); v != 0 {
		t.Fatal("tail", v)
	}
	row := learningMetrics(w, estimate(29), history[:29])
	if row.Effective != 8 || row.Samples != 29 || row.Discounted != 28 || row.Factor == nil || *row.Factor >= 1 || *row.MAE != 8 {
		t.Fatal(row)
	}
	row = learningMetrics(w, estimate(0), []forecastScore{{Expected: 2, Baseline: 6, Upper: 3, Actual: 4}, {Expected: 2, Baseline: 6, Upper: 3, Actual: 2}})
	if row.Under != 1 || row.OverBuffer != 1 || *row.Error != 100.*2/6 || *row.BaselineError != 100 {
		t.Fatal(row)
	}
	row = learningMetrics(w, estimate(0), []forecastScore{{Expected: 2}})
	if row.Error != nil || row.BaselineError != nil || *row.MAE != 2 {
		t.Fatal("zero consumption", row)
	}
}
func TestNoticeSavingsRequireExecutedPlan(t *testing.T) {
	balance := 2.
	p := sleepPlan{Hours: 1}
	r := defaultRules()
	data := []forecastWallet{{noticeWallet: noticeWallet{ID: "a", Balance: &balance, Fresh: true}, Rate: 6, Rule: walletRule{Step: 2, Floor: 1, Yuan: 1}, model: estimate{Learned: true, Expected: 6, Baseline: 10}}}
	pricePlan(r, &p, data, nil, nil)
	freezeBaseline(r, &p, data, nil, nil)
	row := p.Rows[0]
	if row.BaselineTopup == nil || *row.BaselineTopup != 12 || row.Planned != 8 {
		t.Fatal(row)
	}
	review := reviewRow{Valid: true, Credits: 8, EndBalance: &balance}
	if v := verifiedSavings(row, review); v == nil || *v != 4 {
		t.Fatal(v)
	}
	for _, x := range []reviewRow{{Valid: true, EndBalance: &balance}, {Valid: true, EndBalance: &balance, Credits: 7}, {Valid: true, EndBalance: &balance, Credits: 8, Depleted: true}, {Valid: true, EndBalance: &balance, Credits: 8, unrelatedCredit: true}, {Valid: true, EndBalance: new(float64), Credits: 8}} {
		if verifiedSavings(row, x) != nil {
			t.Fatal("unverified", x)
		}
	}
}

func TestNoticeOverlappingExporterEpoch(t *testing.T) {
	s := Service{engine: stateTestEngine(t)}
	ctx := context.Background()
	now := time.Now().Unix()
	exec := func(q string, a ...any) {
		t.Helper()
		if _, err := s.engine.DB.ExecContext(ctx, q, a...); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		if got := s.forecastTrafficIssue(ctx, "primary", now); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	check("采集待核实")
	gap := (now - 180) * 1000
	exec("INSERT INTO ingest_sources(source_id,last_received_ms,first_received_ms,last_event_ms,gap_after_ms) VALUES('primary',?,?,0,?)", now*1000, (now-1000)*1000, gap)
	exec("INSERT INTO ingest_producers(source_id,epoch,instance_id,first_received_ms,last_received_ms,pending,dropped) VALUES('primary','new','n',?,?,0,0),('primary','old','o',?,?,0,0)", gap, now*1000, (now-900)*1000, gap-500)
	check("采集待核实")
	exec("UPDATE ingest_producers SET last_received_ms=? WHERE epoch='old'", gap+30000)
	check("")
	exec("UPDATE ingest_producers SET pending=1 WHERE epoch='new'")
	check("采集待核实")
	exec("UPDATE ingest_producers SET pending=0,dropped=1 WHERE epoch='new'")
	check("采集待核实")
	exec("UPDATE ingest_producers SET dropped=0")
	exec("UPDATE ingest_sources SET gap_after_ms=?", gap+1)
	check("采集待核实")
	exec("UPDATE ingest_sources SET gap_after_ms=?,last_received_ms=?", gap, (now-110)*1000)
	check("采集待核实")
	exec("UPDATE ingest_sources SET last_received_ms=?", now*1000)
	check("")
	f := Fact{Schema: 1, EventID: "503", SourceID: "primary", Kind: "request", AtMS: (now - 20) * 1000, Model: "m", Status: 503, Outcome: "failed"}
	if err := s.engine.Import(ctx, "batch", "hash", []Fact{f}); err != nil {
		t.Fatal(err)
	}
	check("出现最终 503")
}
