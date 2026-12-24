package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestNoticeMarkdown(t *testing.T) {
	s := &Service{cfg: Config{PublicOrigin: "https://console.example/"}}
	value := 25.4
	var wallets []forecastWallet
	for i := range 200 {
		wallets = append(wallets, forecastWallet{noticeWallet: noticeWallet{ID: fmt.Sprintf("sub_%03d", i), Name: "站点_[a](b)`*\\." + strings.Repeat("💰", 10), Balance: &value, Fresh: true}, Rate: 2.5, History: "1 小时"})
	}
	wallets[0].Fresh = false
	for _, cost := range []bool{true, false} {
		pages := s.walletTable(wallets, cost).pages()
		var all string
		for _, page := range pages {
			if strings.Contains(page.markdown, "&recharge=") && !strings.Contains(page.plain, "钱包 · 依据") && !strings.Contains(page.plain, "剩余(h)") {
				t.Fatal("missing column heading", page.plain)
			}
			if len(utf16.Encode([]rune(page.plain))) > 4096 || strings.Count(page.markdown, "https://console.example/#view=balances&recharge=") > 40 {
				t.Fatal("message too large")
			}
			all += page.markdown
		}
		for _, w := range wallets {
			if strings.Count(all, "&recharge="+w.ID+")") != 1 {
				t.Fatal("missing or duplicate wallet link", w.ID)
			}
		}
		if !strings.Contains(all, "站点\\_\\[a\\]\\(b\\)\\`\\*\\\\\\.") {
			t.Fatal("name not escaped")
		}
	}
	sig := signalTG{subject: "low/sub_abc", summary: "钱包 A · 余额 1.23 · 约 0.2 小时", level: 2}
	alert := s.alertMessage([]signalTG{sig}, true).pages()[0]
	if !strings.Contains(alert.markdown, "[钱包 A](https://console.example/#view=balances&recharge=sub_abc)") || !strings.Contains(alert.markdown, "1\\.23") || !strings.Contains(alert.plain, "余额 1.23") {
		t.Fatal(alert)
	}
	p := sleepPlan{Rows: []planRow{{Name: "钱包 A", ID: "sub_a", Topup: 2.3, Balance: &value}}, Partial: true, Hours: 8}
	page := s.planMessage(&p).pages()[0]
	if !strings.Contains(page.markdown, "&recharge=sub_a)") || !strings.Contains(page.plain, "金额待核实") {
		t.Fatal(page)
	}
	p.warnWallet(wallets[0], "缺少新鲜余额。")
	if !strings.Contains(s.planMessage(&p).pages()[0].markdown, "&recharge=sub_000) · 缺少新鲜余额。") {
		t.Fatal("missing risk link")
	}
	p.warnWallet(wallets[1], "缺少新鲜余额。")
	if strings.Contains(s.planMessage(&p).pages()[0].markdown, "&recharge=sub_000)") {
		t.Fatal("ambiguous wallet link")
	}
	s.cfg.PublicOrigin = ""
	if strings.Contains(s.walletTable(wallets[:1], false).pages()[0].markdown, "recharge=") {
		t.Fatal("unsafe origin fallback")
	}
}

func TestNoticeTelegramFallback(t *testing.T) {
	s := &Service{control: &controlStore{key: make([]byte, 32)}}
	secret, err := s.control.encrypt("1234567:fake_fake_fake_fake_fake_fake")
	if err != nil {
		t.Fatal(err)
	}
	b := tgBinding{Chat: 99, Secret: secret}
	var calls int
	s.telegramTransport = noticeTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		var data map[string]any
		if err := json.NewDecoder(req.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		if calls == 1 {
			if data["parse_mode"] != "MarkdownV2" || data["text"] != "*测试\\_1*" {
				t.Fatal(data)
			}
			return mockReply(400, `{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities"}`)
		}
		if data["parse_mode"] != nil || data["text"] != "测试_1" || data["disable_notification"] != true {
			t.Fatal(data)
		}
		return mockReply(200, `{"ok":true,"result":{}}`)
	})
	if err := s.sendTG(context.Background(), b, tgBold("测试_1"), true); err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
	calls = 0
	s.telegramTransport = noticeTransport(func(req *http.Request) (*http.Response, error) { calls++; return nil, context.DeadlineExceeded })
	if err := s.sendTG(context.Background(), b, tgBold("测试"), false); err == nil || calls != 1 {
		t.Fatal("uncertain delivery retried")
	}
}

func TestNoticeHealthStability(t *testing.T) {
	s, a, _ := bindingFixture(t, "https://wallet.example")
	ctx := context.Background()
	db := s.control.db
	now := time.Now()
	c := noticeConfig{Owner: a.Owner, Rules: defaultRules(), Rev: 1, Live: tgBinding{ID: 1, Chat: 42, Poll: true}}
	c.Rules.Enabled = true
	if _, err := db.Exec("INSERT INTO console_users(username,password_hash) VALUES($1,'test')", a.Owner); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM console_notify_outbox WHERE owner=$1", a.Owner)
		db.Exec("DELETE FROM console_notify_incidents WHERE owner=$1", a.Owner)
		db.Exec("DELETE FROM console_users WHERE username=$1", a.Owner)
	})
	if _, err := db.Exec("INSERT INTO console_notify(owner,revision) VALUES($1,1)", a.Owner); err != nil {
		t.Fatal(err)
	}
	sampled := now.UnixMilli()
	check := func(seconds int, sig signalTG, want int) {
		t.Helper()
		if err := s.signalsTG(ctx, c, []signalTG{sig}, now.Add(time.Duration(seconds)*time.Second)); err != nil {
			t.Fatal(err)
		}
		var count int
		if err := db.QueryRow("SELECT count(*) FROM console_notify_outbox WHERE owner=$1", a.Owner).Scan(&count); err != nil || count != want {
			t.Fatalf("at %ds want %d alerts got %d (%v)", seconds, want, count, err)
		}
	}
	health := func(h ingestHealth) signalTG { return h.signal("primary", sampled, sampled-120000) }
	ok := health(ingestHealth{received: sampled})
	lag := health(ingestHealth{received: sampled - 700, pending: true})
	restart := health(ingestHealth{received: sampled, boundary: sampled - 2000, newEpoch: true})
	if !restart.hold || restart.level != 0 {
		t.Fatal("restart lost uncertainty")
	}
	check(0, lag, 0)
	check(20, ok, 0)
	check(40, lag, 0)
	check(60, restart, 0)
	for _, sec := range []int{80, 100, 120, 140, 160} {
		check(sec, lag, 0)
	}
	check(180, lag, 1)
	check(200, ok, 1)
	check(220, lag, 1)
	check(240, ok, 1)
	check(260, ok, 1)
	check(280, ok, 1)
	check(300, ok, 2)
	check(320, ok, 2)
	check(340, health(ingestHealth{received: sampled - 91000}), 3)
	check(360, health(ingestHealth{received: sampled, boundary: sampled - 1000}), 3)
	c.Rules.Threshold = 1000
	amount := 920.96
	w := forecastWallet{recent: true, noticeWallet: noticeWallet{ID: "a", Name: "A", Fresh: true, Balance: &amount}, Rate: 540}
	check(380, w.signals(c.Rules)[0], 4)
	w.Rate = 0
	check(400, w.signals(c.Rules)[0], 4)
	w.Rate = 540
	check(420, w.signals(c.Rules)[0], 4)
	w.Rate = 120
	check(440, w.signals(c.Rules)[0], 5)
	// Old balance-only and stale incidents disappear without a recovery
	// message. Concurrent old workers must not be able to repage them.
	for _, subject := range []string{"low/a", "stale/a"} {
		_, err := db.Exec("INSERT INTO console_notify_incidents(owner,subject,severity,summary,opened,last_sent,last_bad) VALUES($1,$2,1,'old',$3,$3,$3)", a.Owner, subject, now.Unix()+450)
		if err != nil {
			t.Fatal(err)
		}
	}
	w.recent = false
	for _, sig := range w.signals(c.Rules) {
		check(470, sig, 5)
	}
	if lines, e := s.openIncidents(ctx, c.Owner); e != nil || len(lines) != 1 {
		t.Fatal("suppressed incidents visible", lines, e)
	}
	for _, sig := range w.signals(c.Rules) {
		check(760, sig, 5)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM console_notify_incidents WHERE owner=$1 AND subject IN ('low/a','stale/a')", a.Owner).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
