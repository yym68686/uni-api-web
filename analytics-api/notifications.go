package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

type walletRule struct {
	Threshold                      *float64
	Floor, Yuan, Step, Cap, Hourly float64
	Group                          string
}
type noticeRules struct {
	Quantile                                              int
	Review                                                bool
	Enabled, Low, Outages, First, Daily, Backup, Quiet    bool
	Threshold, Warning, Critical, Margin, Budget, Percent float64
	Hours, Cooldown, Count                                int
	Zone, At, Source, Key, Endpoint, Stream               string
	Models                                                []string
	Wallets                                               map[string]walletRule
}

func defaultRules() noticeRules {
	return noticeRules{Quantile: 95, Low: true, Outages: true, Backup: true, Threshold: 50, Warning: 2, Critical: .5, Hours: 8, Margin: 25, Percent: 5, Count: 3, Cooldown: 30, Zone: "Asia/Shanghai", At: "23:00", Source: "primary", Endpoint: "all", Stream: "all", Models: []string{}, Wallets: map[string]walletRule{}}
}

type tgBinding struct {
	Name              string
	ID, Chat, Offset  int64
	Poll              bool
	Secret, Code, Ref string
}
type noticeConfig struct {
	Owner                    string
	Rev, Since               int64
	Rules                    noticeRules
	Live, Pending            tgBinding
	LastSent                 int64
	Delivery, PollError, Day string
}

func (s *Service) noticeConfig(ctx context.Context, owner string) (noticeConfig, error) {
	c := noticeConfig{Owner: owner, Rules: defaultRules()}
	var rules, pending []byte
	b := &c.Live
	err := s.control.db.QueryRowContext(ctx, `SELECT revision,rules,coalesce(bot_id,0),bot_name,secret,chat,polling,cursor_id,
 CASE WHEN pending_until>now() THEN pending END,last_sent,delivery,poll_error,report_day,enabled_since FROM console_notify WHERE owner=$1`, owner).Scan(&c.Rev, &rules, &b.ID, &b.Name, &b.Secret, &b.Chat, &b.Poll, &b.Offset, &pending, &c.LastSent, &c.Delivery, &c.PollError, &c.Day, &c.Since)
	if err == sql.ErrNoRows {
		return c, nil
	}
	if err == nil && len(rules) > 0 {
		err = json.Unmarshal(rules, &c.Rules)
	}
	if err == nil && len(pending) > 0 {
		err = json.Unmarshal(pending, &c.Pending)
	}
	return c, err
}

type noticeWallet struct {
	ID, Name    string
	Coefficient float64
	Balance     *float64
	Checked     int64
	Fresh       bool
	site        string
}

func (s *Service) noticeWallets(ctx context.Context, owner string) ([]noticeWallet, error) {
	rows, err := s.control.db.QueryContext(ctx, `SELECT id,name,base,balance,rate_coefficient FROM console_sub_accounts WHERE owner=$1 ORDER BY name,id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	wallets := []noticeWallet{}
	for rows.Next() {
		var w noticeWallet
		var raw []byte
		var bal subAccountBalance
		if err = rows.Scan(&w.ID, &w.Name, &w.site, &raw, &w.Coefficient); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &bal)
		w.site = subBindingSite(w.site)
		if w.Name == "" || strings.Contains(w.Name, "@") {
			w.Name = "钱包 " + shortID(w.ID)
		}
		w.Checked, w.Balance, w.Fresh = bal.CheckedAt, bal.Amount, bal.fresh() && bal.Status == "ok" && bal.Amount != nil
		wallets = append(wallets, w)
	}
	return wallets, rows.Err()
}
func shortID(v string) string { return v[:min(len(v), 8)] }
func (r noticeRules) valid(wallets []noticeWallet) bool {
	if r.Quantile != 0 && r.Quantile != 90 && r.Quantile != 95 && r.Quantile != 99 {
		return false
	}
	_, tz := time.LoadLocation(r.Zone)
	_, at := time.Parse("15:04", r.At)
	if r.Zone == "" || tz != nil || at != nil || len(r.At) != 5 || r.Hours < 1 || r.Hours > 24 || r.Margin < 0 || r.Margin > 200 || r.Budget < 0 || r.Cooldown < 1 || r.Cooldown > 1440 || r.Percent <= 0 || r.Percent > 100 || r.Count < 1 || r.Count > 1000 || r.Threshold < 0 || r.Critical < 0 || r.Critical > r.Warning || r.Warning > 720 || len(r.Models) > 32 || len(r.Wallets) > 200 || len(r.Source) > 200 || len(r.Key) > 150 || len(r.Endpoint) > 160 || r.Stream != "all" && r.Stream != "true" && r.Stream != "false" {
		return false
	}
	if r.Wallets == nil || r.Models == nil || r.Enabled && (r.Low || r.Daily) && len(r.Wallets) == 0 {
		return false
	}
	ids := map[string]bool{}
	for _, w := range wallets {
		ids[w.ID] = true
	}
	for id, w := range r.Wallets {
		if !ids[id] || w.Threshold != nil && *w.Threshold < 0 || w.Floor < 0 || w.Cap < 0 || w.Yuan < 0 || w.Step < 0 || w.Hourly < 0 || len(w.Group) > 96 {
			return false
		}
	}
	for _, v := range r.Models {
		if v == "" || len(v) > 200 || strings.ContainsAny(v, "\r\n") {
			return false
		}
	}
	return true
}
func (s *Service) notificationRoutes(mux *http.ServeMux) {
	for _, path := range []string{"GET /v1/notifications/learning", "GET /v1/notifications/review", "GET /v1/notifications/keys", "GET /v1/notifications/telegram", "PUT /v1/notifications/rules", "POST /v1/notifications/telegram/{action}", "GET /v1/notifications/incidents", "POST /v1/notifications/sleep-plans", "GET /v1/notifications/sleep-plans/{plan}"} {
		mux.HandleFunc(path, s.notifications)
	}
}
func (s *Service) notifications(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, err := s.controlUser(r)
	if err != nil {
		http.Error(w, "请重新登录", 401)
		return
	}
	ctx := r.Context()
	db := s.control.db
	fail := func() { http.Error(w, "未能确认操作结果，请刷新核对状态，勿重复提交。", 503) }
	c, err := s.noticeConfig(ctx, owner)
	if err != nil {
		fail()
		return
	}
	if strings.HasSuffix(r.URL.Path, "/learning") {
		h := c.Rules.Hours
		if r.URL.Query().Has("hours") {
			h, err = strconv.Atoi(r.URL.Query().Get("hours"))
		}
		if err != nil || h < 1 || h > 24 {
			http.Error(w, "请选择 1 至 24 小时", 400)
			return
		}
		report, e := s.learningReport(ctx, c, h, time.Now().Unix())
		if e != nil {
			http.Error(w, "暂时无法读取学习效果，请稍后重试。", 503)
			return
		}
		writeJSON(w, 200, report)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/review") {
		last, e := s.lastReview(ctx, c)
		if e != nil {
			fail()
			return
		}
		writeJSON(w, 200, map[string]any{"review": last})
		return
	}
	if strings.HasSuffix(r.URL.Path, "/keys") {
		src, e := s.control.source(ctx, r.URL.Query().Get("source"))
		if e != nil {
			http.Error(w, "来源不可用", 404)
			return
		}
		keys, _, e := s.channelImportKeys(ctx, src)
		if e != nil {
			fail()
			return
		}
		writeJSON(w, 200, keys)
		return
	}
	if id := r.PathValue("plan"); id != "" {
		var raw []byte
		err = db.QueryRowContext(ctx, "SELECT result FROM console_notify_plans WHERE owner=$1 AND id=$2", owner, id).Scan(&raw)
		if err != nil {
			http.Error(w, "计划不存在或已过期", 404)
			return
		}
		writeJSON(w, 200, map[string]any{"result": json.RawMessage(raw)})
		return
	}
	if strings.HasSuffix(r.URL.Path, "/incidents") {
		lines, err := s.openIncidents(ctx, owner)
		if err != nil {
			fail()
			return
		}
		writeJSON(w, 200, lines)
		return
	}
	wallets, err := s.noticeWallets(ctx, owner)
	if err != nil {
		fail()
		return
	}
	if r.Method == "GET" {
		sources, err := s.control.listSources(ctx)
		if err != nil {
			fail()
			return
		}
		names := map[string]string{}
		for _, src := range sources {
			names[src.ID] = src.Name
		}
		if c.Rev == 0 && names[c.Rules.Source] == "" && len(sources) > 0 {
			c.Rules.Source = sources[0].ID
		}
		writeJSON(w, 200, map[string]any{"rev": c.Rev, "rules": c.Rules, "wallets": wallets, "sources": names, "bot": c.Live.Name, "recipient": maskedChat(c.Live.Chat), "poll": c.Live.Poll, "last": c.LastSent, "delivery": c.Delivery, "pollError": c.PollError, "pending": c.Pending.Name, "ref": c.Pending.Ref, "candidate": maskedChat(c.Pending.Chat)})
		return
	}
	var in struct {
		Rev              int64
		Rules            noticeRules
		Token, Chat, Ref string
		Hours            int
	}
	if !decodeControlLimit(w, r, &in, 128<<10) {
		return
	}
	conflict := func() { http.Error(w, "设置已变化或该 Bot 已绑定，请刷新后核对。", 409) }
	if in.Rev != c.Rev {
		conflict()
		return
	}
	action := r.PathValue("action")
	if strings.HasSuffix(r.URL.Path, "/sleep-plans") {
		if in.Hours < 1 || in.Hours > 24 || len(c.Rules.Wallets) == 0 {
			http.Error(w, "请先在设置 → Telegram 通知选择钱包并保存，保障时长为 1–24 小时。", 400)
			return
		}
		id := randomID()
		res, e := db.ExecContext(ctx, `INSERT INTO console_notify_plans(id,owner,revision,hours,send) SELECT $1,owner,revision,$3,false FROM console_notify WHERE owner=$2 AND revision=$4 AND NOT EXISTS(SELECT 1 FROM console_notify_plans WHERE owner=$2 AND result IS NULL AND created>now()-interval '3 minutes')`, id, owner, in.Hours, c.Rev)
		if e != nil {
			fail()
			return
		}
		if n, _ := res.RowsAffected(); n != 1 {
			http.Error(w, "已有试算进行中或设置已变化，请稍后刷新。", 409)
			return
		}
		writeJSON(w, 202, map[string]string{"id": id})
		return
	}
	if action == "test" {
		if c.Live.Chat == 0 {
			http.Error(w, "请先绑定 Telegram", 400)
			return
		}
		if err := s.sendTG(ctx, c.Live, tgBold("uni-api-web · 测试通知，接收正常。"), false); err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		_, err = db.ExecContext(ctx, `UPDATE console_notify SET last_sent=$3,delivery='测试成功' WHERE owner=$1 AND revision=$2`, owner, c.Rev, time.Now().Unix())
		if err != nil {
			fail()
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	var link string
	switch action {
	case "bind":
		b, url, e := s.prepareTG(ctx, c, in.Token, in.Chat)
		if e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		c.Pending = b
		link = url
	case "confirm":
		if c.Pending.Chat == 0 || c.Pending.Ref == "" || in.Ref != c.Pending.Ref {
			http.Error(w, "未找到匹配的接收人，绑定可能已过期。", 409)
			return
		}
		if e := s.sendTG(ctx, c.Pending, tgBold("uni-api-web · 已收到绑定测试消息。"), false); e != nil {
			http.Error(w, e.Error(), 502)
			return
		}
		c.Live = c.Pending
		c.Pending = tgBinding{}
	case "unlink":
		c.Live = tgBinding{}
		c.Pending = tgBinding{}
		c.Rules.Enabled = false
	case "cancel":
		c.Pending = tgBinding{}
	case "":
		if !in.Rules.valid(wallets) {
			http.Error(w, "请检查时长、提醒阈值、时区与监控钱包。开启余额提醒需选择钱包。", 400)
			return
		}
		if in.Rules.Enabled && c.Live.Chat == 0 {
			http.Error(w, "请先绑定接收人，再开启通知。", 400)
			return
		}
		if _, e := s.control.source(ctx, in.Rules.Source); e != nil && (in.Rules.Enabled || in.Rules.Source != "") {
			http.Error(w, "请重新选择可用来源。", 400)
			return
		}
		c.Rules = in.Rules
	default:
		http.NotFound(w, r)
		return
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		fail()
		return
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO console_notify(owner) VALUES($1) ON CONFLICT DO NOTHING`, owner)
	if err != nil {
		fail()
		return
	}
	var rev int64
	var currentRef string
	if err = tx.QueryRowContext(ctx, "SELECT revision,coalesce(CASE WHEN pending_until>now() THEN pending->>'Ref' END,'') FROM console_notify WHERE owner=$1 FOR UPDATE", owner).Scan(&rev, &currentRef); err != nil {
		fail()
		return
	}
	if rev != c.Rev || (action == "confirm" || action == "cancel") && currentRef != in.Ref {
		conflict()
		return
	}
	switch action {
	case "bind":
		_, err = tx.ExecContext(ctx, `UPDATE console_notify SET pending=$2,pending_until=now()+interval '5 minutes' WHERE owner=$1`, owner, mustJSON(c.Pending))
	case "cancel":
		_, err = tx.ExecContext(ctx, `UPDATE console_notify SET pending=NULL,pending_until=NULL WHERE owner=$1`, owner)
	default:
		if action == "confirm" || action == "unlink" {
			b := c.Live
			_, err = tx.ExecContext(ctx, `UPDATE console_notify SET pending=NULL,pending_until=NULL,bot_id=nullif($2::bigint,0),bot_name=$3,secret=$4,chat=$5,polling=$6,cursor_id=$7,last_sent=$8,delivery='',poll_error='' WHERE owner=$1`, owner, b.ID, b.Name, b.Secret, b.Chat, b.Poll, b.Offset, func() int64 {
				if b.Chat != 0 {
					return time.Now().Unix()
				}
				return 0
			}())
			if err != nil {
				conflict()
				return
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE console_notify SET revision=revision+1,rules=$2,enabled_since=$3 WHERE owner=$1`, owner, mustJSON(c.Rules), time.Now().Unix())
		if err == nil {
			_, err = tx.ExecContext(ctx, `DELETE FROM console_notify_incidents WHERE owner=$1`, owner)
		}
	}
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO console_notify_jobs(owner,kind) SELECT $1,unnest(ARRAY['poll','monitor','wallet','plan']) ON CONFLICT DO NOTHING`, owner)
	}
	if err != nil || tx.Commit() != nil {
		fail()
		return
	}
	writeJSON(w, 200, map[string]string{"link": link})
}
func maskedChat(id int64) string {
	if id == 0 {
		return ""
	}
	v := strconv.FormatInt(id, 10)
	return "••••" + v[max(0, len(v)-4):]
}

var tgTokenPattern = regexp.MustCompile(`^[0-9]{4,20}:[A-Za-z0-9_-]{20,128}$`)

func (s *Service) prepareTG(ctx context.Context, c noticeConfig, token, chat string) (tgBinding, string, error) {
	var b tgBinding
	token = strings.TrimSpace(token)
	if !tgTokenPattern.MatchString(token) {
		return b, "", errors.New("请填写有效的 Bot Token")
	}
	var me struct {
		ID       int64
		Username string
		Bot      bool `json:"is_bot"`
	}
	if e := s.callTG(ctx, token, "getMe", nil, &me); e != nil {
		return b, "", e
	}
	if !me.Bot || me.ID <= 0 || me.Username == "" {
		return b, "", errors.New("无法核实机器人")
	}
	var used bool
	if err := s.control.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_notify WHERE owner<>$1 AND (bot_id=$2 OR pending_until>now() AND pending->>'ID'=$3))`, c.Owner, me.ID, fmt.Sprint(me.ID)).Scan(&used); err != nil || used {
		return b, "", errors.New("无法使用此 Bot，请核对绑定")
	}
	b = tgBinding{ID: me.ID, Name: me.Username, Ref: randomID()}
	secret, err := s.control.encrypt(token)
	if err != nil {
		return b, "", errors.New("无法保存 Bot")
	}
	b.Secret = secret
	if chat != "" {
		id, e := strconv.ParseInt(chat, 10, 64)
		if e != nil || id == 0 {
			return b, "", errors.New("请输入数字 Chat ID")
		}
		b.Chat = id
		return b, "", nil
	}
	var webhook struct{ URL string }
	if e := s.callTG(ctx, token, "getWebhookInfo", nil, &webhook); e != nil {
		return b, "", e
	}
	if webhook.URL != "" {
		return b, "", errors.New("该 Bot 已使用 Webhook，请改用专用 Bot 或填写 Chat ID 仅推送。")
	}
	code := randomID()
	b.Code = tokenHash(code)
	b.Poll = true
	return b, "https://t.me/" + me.Username + "?start=" + code, nil
}
