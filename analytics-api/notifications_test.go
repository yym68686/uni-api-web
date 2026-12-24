package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type noticeTransport func(*http.Request) (*http.Response, error)

func (f noticeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func mockReply(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
}
func TestNoticePrices(t *testing.T) {
	a, b, d := 45., 90., 14.
	data := []forecastWallet{}
	for i, name := range []string{"A", "B", "C"} {
		data = append(data, forecastWallet{noticeWallet: noticeWallet{ID: name, Name: name, Balance: []*float64{&a, &b, &d}[i], Fresh: true, site: name}, Rate: []float64{10, 6, 0}[i], Rule: walletRule{Yuan: 1}})
	}
	x, y := planLoad{wallet: "A", cost: 10}, planLoad{wallet: "B", cost: 6}
	move := map[planLoad]alternative{x: {"B", 1}, y: {"C", 1}}
	p := sleepPlan{Hours: 8}
	pricePlan(defaultRules(), &p, data, []planLoad{x, y}, move)
	if p.Normal != 55 || p.Total != 171 || !strings.Contains((&Service{}).planMessage(&p).pages()[0].plain, "A 最早耗尽，约剩 4.5 小时") {
		t.Fatal(p)
	}
	data[0].Rate = 5
	p = sleepPlan{Hours: 8}
	pricePlan(defaultRules(), &p, data, []planLoad{x, y}, move)
	if p.Rows[0].Rate != 10 || p.Rows[0].Until != "约 4.5 小时" {
		t.Fatal("depletion must reflect the same spend as the estimate", p.Rows[0])
	}
	data[1].site = "A"
	data[2].Fresh = false
	p = sleepPlan{Hours: 8}
	pricePlan(defaultRules(), &p, data, []planLoad{x, y}, move)
	if !p.Partial || p.Rows[1].Reserve != 0 || p.Rows[2].Balance != nil {
		t.Fatal(p)
	}
}
func TestNoticeMetrics(t *testing.T) {
	c := noticeConfig{Rules: defaultRules()}
	now := time.Now().Unix() / 900 * 900
	h := map[int64]float64{}
	for i := int64(1); i <= 12; i++ {
		h[now-i*900] = 2
	}
	if rate, _ := walletForecast(h, now, c); rate != 8 {
		t.Fatal(rate)
	}
	delete(h, now-1800)
	if rate, _ := walletForecast(h, now, c); rate != 0 {
		t.Fatal(rate)
	}
	var f finalStats
	for range 3 {
		f.add(503, "failed", "no_successful_channel")
	}
	if f.signal(c, "x", true).level != 2 {
		t.Fatal(f)
	}
	f = finalStats{}
	for range 100 {
		f.add(200, "success", "")
	}
	f.add(503, "failed", "")
	if f.signal(c, "x", true).level != 0 {
		t.Fatal(f)
	}
	w := forecastWallet{noticeWallet: noticeWallet{Name: "stale"}, Failed: 2}
	if sig := w.signals(c.Rules); sig[0].level != 0 || !sig[0].dismiss || sig[1].level != 0 || !sig[1].dismiss {
		t.Fatal(sig)
	}
}
func TestNoticeTelegramErrors(t *testing.T) {
	const token = "1234567:fake_fake_fake_fake_fake_fake"
	s := Service{telegramTransport: noticeTransport(func(r *http.Request) (*http.Response, error) { return nil, errors.New(r.URL.String()) })}
	if e := s.callTG(context.Background(), token, "getMe", nil, nil); e == nil || strings.Contains(e.Error(), token) {
		t.Fatal("transport errors must not expose token")
	}
	s.telegramTransport = noticeTransport(func(*http.Request) (*http.Response, error) {
		return mockReply(429, `{"ok":false,"parameters":{"retry_after":49}}`)
	})
	var retry *tgError
	if e := s.callTG(context.Background(), token, "sendMessage", nil, nil); !errors.As(e, &retry) || retry.retry != 49 {
		t.Fatal(e)
	}
}
func TestNoticeLifecycle(t *testing.T) {
	s, a, src := bindingFixture(t, "https://wallet.example")
	s.engine = stateTestEngine(t)
	ctx := context.Background()
	db := s.control.db
	now := time.Now()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := db.Exec(q, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec("INSERT INTO console_users(username,password_hash) VALUES($1,'fixture')", a.Owner)
	t.Cleanup(func() {
		for _, v := range []string{"jobs", "incidents", "plans", "usage", "checks", "outbox", "replies"} {
			db.Exec("DELETE FROM console_notify_"+v+" WHERE owner=$1", a.Owner)
		}
		db.Exec("DELETE FROM console_users WHERE username=$1", a.Owner)
	})
	const token = "1234567:fake_fake_fake_fake_fake_fake"
	replies := 0
	var lastMessage string
	updates := "[]"
	s.telegramTransport = noticeTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.telegram.org" || r.Method != "POST" {
			t.Fatal("unexpected destination")
		}
		var result string
		switch {
		case strings.HasSuffix(r.URL.Path, "getMe"):
			result = `{"id":1234567,"username":"fixture_bot","is_bot":true}`
		case strings.HasSuffix(r.URL.Path, "getWebhookInfo"):
			result = "{}"
		case strings.HasSuffix(r.URL.Path, "getUpdates"):
			result = updates
		case strings.HasSuffix(r.URL.Path, "sendMessage"):
			var sent struct{ Text string }
			if e := json.NewDecoder(r.Body).Decode(&sent); e != nil {
				t.Error(e)
			}
			lastMessage = sent.Text
			replies++
			result = `{"message_id":42}`
		default:
			t.Fatal("unexpected method")
		}
		return mockReply(200, `{"ok":true,"result":`+result+"}")
	})
	path := "/v1/notifications/"
	if w := detectionRequest(t, s, "", "GET", path+"telegram", nil); w.Code != 401 {
		t.Fatal(w.Code)
	}
	request := func(method, url string, body any) map[string]any {
		t.Helper()
		w := detectionRequest(t, s, a.Owner, method, path+url, body)
		if w.Code >= 300 || strings.Contains(w.Body.String(), token) {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	cfg := func() noticeConfig {
		c, e := s.noticeConfig(ctx, a.Owner)
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	res := request("POST", "telegram/bind", map[string]any{"token": token})
	_, code, _ := strings.Cut(res["link"].(string), "?start=")
	updates = fmt.Sprintf(`[{"update_id":99,"message":{"chat":{"type":"private","id":7654321},"from":{"id":7654321},"text":"/start %s"}}]`, code)
	if err := s.pollTG(ctx, cfg()); err != nil {
		t.Fatal(err)
	}
	v := request("GET", "telegram", nil)
	if v["candidate"] != "••••4321" || strings.Contains(mustJSON(v), code) {
		t.Fatal("unconfirmed binding")
	}
	request("POST", "telegram/confirm", map[string]any{"ref": v["ref"]})
	c := cfg()
	if c.Live.Chat != 7654321 || c.Live.Secret == token || replies != 1 {
		t.Fatal("unsafe binding")
	}
	// Reproduce a newly confirmed bot with zero wallets and automatic alerts off.
	command := func(id int, chat int64, text string) string {
		return fmt.Sprintf(`{"update_id":%d,"message":{"date":%d,"chat":{"type":"private","id":%d},"from":{"id":%d},"text":%q}}`, id, time.Now().Unix(), chat, chat, text)
	}
	updates = "[" + command(100, 54321, "/balance") + "," + command(101, c.Live.Chat, "/balance") + "]"
	pollCtx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	s.notificationLoop(pollCtx)
	cancel()
	if s.deliverTGFrom(ctx, false) {
		t.Fatal("old alert consumer could take a command reply with automatic notifications off")
	}
	if cfg().Live.Offset != 102 || !s.deliverTG(ctx) || !strings.Contains(lastMessage, "勾选监控钱包") || s.deliverTG(ctx) {
		t.Fatal("bound private bot must handle /balance once even with alerts off", lastMessage)
	}
	if cfg().Delivery != "已送达" || replies != 2 {
		t.Fatal("missing private reply receipt")
	}
	r := c.Rules
	r.Source = src.ID
	r.Wallets = map[string]walletRule{a.ID: {Yuan: 1}}
	request("PUT", "rules", map[string]any{"rev": c.Rev, "rules": r})
	c = cfg()
	exec("UPDATE console_sub_accounts SET balance=$1 WHERE id=$2", mustJSON(subAccountBalance{Status: "ok", Amount: new(float64), CheckedAt: now.Unix()}), a.ID)
	updates = "[" + command(102, c.Live.Chat, "/balance") + "]"
	if err := s.pollTG(ctx, c); err != nil || !s.deliverTG(ctx) || !strings.Contains(lastMessage, "0.00") {
		t.Fatal("missing saved wallet balance with automatic alerts disabled", err, lastMessage)
	}
	if err := s.signalsTG(ctx, c, []signalTG{{subject: "low", level: 2, summary: "off"}}, now); err != nil || s.deliverTG(ctx) {
		t.Fatal("unexpected automatic alert")
	}
	exec("DELETE FROM console_sub_account_spend_cache WHERE account_id=$1", a.ID)
	r.Enabled = true
	request("PUT", "rules", map[string]any{"rev": c.Rev, "rules": r})
	c = cfg()
	replies = 1
	end := now.Unix() / 900 * 900
	exec("INSERT INTO console_sub_account_spend_cache(account_id,wanted_from,wanted_to,covered_from,covered_to) VALUES($1,$2,$3,$2,$3)", a.ID, (end-14400)*1000, end*1000)
	exec("INSERT INTO console_sub_spend_logs(account_id,key_id,log_id,at_ms,actual_cost,request_id,model) VALUES($1,42,100,$2,8,'client:sample','model')", a.ID, (end-500)*1000)
	data, err := s.forecastWallets(ctx, c, true)
	if err != nil || len(data) != 1 || data[0].Rate != 8 {
		t.Fatal(data, err)
	}
	if err := s.recentDebits(ctx, c, data, now.Unix()); err != nil || !data[0].recent {
		t.Fatal("missing activity", err)
	}
	for range 2 {
		if err := s.signalsTG(ctx, c, data[0].signals(r), now); err != nil {
			t.Fatal(err)
		}
	}
	if !s.deliverTG(ctx) || replies != 2 || s.deliverTG(ctx) {
		t.Fatal("wrong delivery count", replies)
	}
	if err := s.signalsTG(ctx, c, []signalTG{{subject: "low/" + a.ID, summary: "ok"}}, now); err != nil || !s.deliverTG(ctx) || replies != 3 {
		t.Fatal("recovery", err)
	}
	updates = "[" + command(103, c.Live.Chat, "/sleep 6") + "]"
	for range 2 {
		if err := s.pollTG(ctx, cfg()); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if db.QueryRow("SELECT count(*) FROM console_notify_plans WHERE owner=$1", a.Owner).Scan(&n) != nil || n != 1 {
		t.Fatal(n)
	}
	c.Rules.Backup = false
	s.runPlan(ctx, c)
	if !s.deliverTG(ctx) || replies != 4 {
		t.Fatal(replies)
	}
	// Attempt and billing failures from successful fallback must never page.
	c.Since = time.Now().Unix() - 200
	tm := time.Now().Add(-time.Second).UnixMilli()
	if _, err = s.engine.DB.ExecContext(ctx, "INSERT INTO ingest_sources(source_id,last_received_ms,first_received_ms,last_event_ms) VALUES(?,?,?,?)", src.ID, tm, tm-400000, tm); err != nil {
		t.Fatal(err)
	}
	fact := Fact{Schema: 1, EventID: "a1", Model: "model", KeyID: "key-example", SourceID: src.ID, RequestID: "r1", Kind: "attempt", Status: 503, Outcome: "failed", AtMS: tm, Endpoint: "/v1/responses"}
	finals := []Fact{fact}
	fact.Kind = "request"
	fact.EventID = "r1"
	fact.Status = 200
	fact.Outcome = "success"
	finals = append(finals, fact)
	if err = s.engine.Import(ctx, "fallback", "a", finals); err != nil {
		t.Fatal(err)
	}
	s.monitorTG(ctx, c)
	if lines, e := s.openIncidents(ctx, c.Owner); e != nil || len(lines) != 0 {
		t.Fatal(lines, e)
	}
	finals = nil
	for i := range 3 {
		fact.EventID = fmt.Sprintf("f%d", i)
		fact.Status = 503
		fact.Outcome = "failed"
		fact.AtMS++
		finals = append(finals, fact)
	}
	if err = s.engine.Import(ctx, "outage", "b", finals); err != nil {
		t.Fatal(err)
	}
	s.monitorTG(ctx, c)
	if lines, e := s.openIncidents(ctx, c.Owner); e != nil || len(lines) != 1 || !strings.Contains(lines[0], "3/4") {
		t.Fatal(lines, e)
	}
	if !s.deliverTG(ctx) || replies != 5 {
		t.Fatal("missing 503 delivery")
	}
	if err = s.signalsTG(ctx, c, []signalTG{{subject: "503/" + src.ID + " · model · /v1/responses · example", hold: true}}, now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if lines, e := s.openIncidents(ctx, c.Owner); e != nil || len(lines) != 1 {
		t.Fatal("idle route incorrectly recovered")
	}
	request("POST", "telegram/unlink", map[string]any{"rev": c.Rev})
	if cfg().Live.Secret != "" || cfg().Rules.Enabled {
		t.Fatal("unlink retained secrets")
	}
	c = cfg()
	c.Rules.Backup = false
	request("PUT", "rules", map[string]any{"rev": c.Rev, "rules": c.Rules})
	job := request("POST", "sleep-plans", map[string]any{"rev": cfg().Rev, "hours": 8})
	id := job["id"].(string)
	if w := detectionRequest(t, s, "another-owner", "GET", path+"sleep-plans/"+id, nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if v := request("GET", "sleep-plans/"+id, nil); v["result"] != nil {
		t.Fatal("pending read")
	}
	run, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	s.notificationLoop(run)
	if v := request("GET", "sleep-plans/"+id, nil); v["result"] == nil {
		t.Fatal("job not processed")
	}

}

func TestNoticeActiveAndLow(t *testing.T) {
	rules := defaultRules()
	rules.Threshold = 10
	for _, test := range []struct {
		name          string
		amount, rate  float64
		recent, fresh bool
		want          int
	}{
		{"idle", 2, 0, false, true, 0},
		{"idle with manual rate", 2, 50, false, true, 0},
		{"idle overdrawn", -10, 2, false, true, 0},
		{"slow active", 8.48, .02154, true, true, 0},
		{"no reliable rate", 2, 0, true, true, 0},
		{"unverified", 2, 2, true, false, 0},
		{"above money threshold", 10.01, 200, true, true, 0},
		{"within both", 10, 5, true, true, 1},
		{"at critical threshold", 5, 10, true, true, 2},
		{"active and depleted", 0, 5, true, true, 2},
	} {
		w := forecastWallet{recent: test.recent, noticeWallet: noticeWallet{ID: "a", Name: "test", Balance: &test.amount, Fresh: test.fresh}, Rate: test.rate, Failed: 3}
		sig := w.signals(rules)
		if sig[0].level != test.want || sig[1].level != 0 {
			t.Errorf("%s %+v", test.name, sig)
		}
	}
	amount, custom := 6., 5.
	w := forecastWallet{recent: true, noticeWallet: noticeWallet{ID: "b", Balance: &amount, Fresh: true}, Rule: walletRule{Threshold: &custom}, Rate: 4}
	if w.signals(rules)[0].level != 0 {
		t.Fatal("custom threshold ignored")
	}
}
