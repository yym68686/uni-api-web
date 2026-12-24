package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type tgError struct {
	reason string
	retry  int
}

var errTGFormat = errors.New("Telegram 无法解析消息格式")

func (e *tgError) Error() string { return e.reason }

// Never propagate net/http errors (the URL contains the Bot token) or Telegram descriptions.
func (s *Service) callTG(ctx context.Context, token, method string, params, result any) error {
	unknown := &tgError{"Telegram 回执未确认，请核对聊天记录后再操作。", 0}
	if !tgTokenPattern.MatchString(token) {
		return errors.New("机器人凭据无效")
	}
	if params == nil {
		params = struct{}{}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.telegram.org/bot"+token+"/"+method, bytes.NewBufferString(mustJSON(params)))
	if err != nil {
		return unknown
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Transport: s.telegramTransport, Timeout: 16 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return unknown
	}
	defer resp.Body.Close()
	var body struct {
		OK          bool
		Result      json.RawMessage
		Code        int `json:"error_code"`
		Description string
		Parameters  struct {
			Retry int `json:"retry_after"`
		}
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&body) != nil {
		return unknown
	}
	if !body.OK || resp.StatusCode != 200 {
		switch max(body.Code, resp.StatusCode) {
		case 429:
			return &tgError{"Telegram 限流，请稍后查看投递状态。", max(5, body.Parameters.Retry)}
		case 401, 404:
			return errors.New("Bot Token 无效或已撤销。")
		case 409:
			return errors.New("已有其他程序接收此 Bot 的更新，请使用专用 Bot。")
		case 400, 403:
			if resp.StatusCode == 400 && body.Code == 400 && strings.Contains(strings.ToLower(body.Description), "can't parse entities") {
				return errTGFormat
			}
			return errors.New("Telegram 拒绝请求，请核对接收人已启动 Bot 且允许发送。")
		}
		if body.Code >= 500 {
			return &tgError{"Telegram 暂时不可用。", 15}
		}
		return unknown
	}
	if result != nil && json.Unmarshal(body.Result, result) != nil {
		return unknown
	}
	return nil
}
func (s *Service) sendTG(ctx context.Context, b tgBinding, message tgLine, silent bool) error {
	token, err := s.control.decrypt(b.Secret)
	if err != nil || b.Chat == 0 {
		return errors.New("请重新绑定 Telegram")
	}
	params := map[string]any{"chat_id": b.Chat, "text": message.plain, "disable_notification": silent, "link_preview_options": map[string]bool{"is_disabled": true}}
	if message.markdown != "" {
		params["parse_mode"] = "MarkdownV2"
		params["text"] = message.markdown
		err = s.callTG(ctx, token, "sendMessage", params, nil)
		// Only an explicit rejection is safe to retry. A timeout might have delivered.
		if !errors.Is(err, errTGFormat) {
			return err
		}
		log.Print("event=telegram_format_fallback")
		delete(params, "parse_mode")
		params["text"] = message.plain
	}
	return s.callTG(ctx, token, "sendMessage", params, nil)
}

// The switch controls unsolicited alerts and daily reports. A confirmed
// private bot can still answer its owner. Push-only chats never receive commands.
func (c noticeConfig) acceptsCommands() bool {
	return c.Live.Poll && c.Live.ID > 0 && c.Live.Chat > 0
}
func (c noticeConfig) canDeliver() bool {
	return c.Live.Chat != 0 && (c.Rules.Enabled || c.acceptsCommands())
}
func queueTG(ctx context.Context, tx *sql.Tx, c noticeConfig, text tgReport, silent bool) error {
	if !c.Rules.Enabled {
		return nil
	}
	return enqueueTG(ctx, tx, c, text, silent, false)
}
func enqueueTG(ctx context.Context, tx *sql.Tx, c noticeConfig, text tgReport, silent, private bool) error {
	if !c.canDeliver() || len(text) == 0 || private && !c.acceptsCommands() {
		return nil
	}
	table := "console_notify_outbox"
	if private {
		table = "console_notify_replies"
	}
	for _, page := range text.pages() {
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+table+`(owner,revision,message,silent,markdown) VALUES($1,$2,$3,$4,$5)`, c.Owner, c.Rev, page.plain, silent, page.markdown); err != nil {
			return err
		}
	}
	return nil
}
func (s *Service) deliverTG(ctx context.Context) bool {
	private := s.deliverTGFrom(ctx, true)
	return s.deliverTGFrom(ctx, false) || private
}
func (s *Service) deliverTGFrom(ctx context.Context, private bool) bool {
	table := "console_notify_outbox"
	if private {
		table = "console_notify_replies"
	}
	var id, rev int64
	var owner string
	var msg tgLine
	var silent, uncertain bool
	var attempts int
	db := s.control.db
	err := db.QueryRowContext(ctx, `WITH job AS (SELECT id,sending FROM `+table+` WHERE due<=now() ORDER BY due,id FOR UPDATE SKIP LOCKED LIMIT 1)
 UPDATE `+table+` o SET sending=true,due=now()+interval '50 seconds',attempts=attempts+1 FROM job WHERE o.id=job.id RETURNING o.id,o.owner,o.revision,o.message,o.markdown,o.silent,o.attempts,job.sending`).Scan(&id, &owner, &rev, &msg.plain, &msg.markdown, &silent, &attempts, &uncertain)
	if err != nil {
		if err != sql.ErrNoRows && ctx.Err() == nil {
			log.Printf("event=telegram_claim_failed class=%s", databaseErrorClass(err))
		}
		return false
	}
	c, err := s.noticeConfig(ctx, owner)
	if err != nil {
		return false
	}
	// Changing the notification switch or recipient increments the revision,
	// invalidating any queued alerts from the previous configuration.
	if c.Rev == rev && c.canDeliver() && (!private || c.acceptsCommands()) {
		err = errors.New("上一次投递结果未知，请核对聊天记录。")
		if !uncertain {
			err = s.sendTG(ctx, c.Live, msg, silent)
		}
		status := "已送达"
		var retry *tgError
		if err != nil {
			status = err.Error()
		}
		again := errors.As(err, &retry) && retry.retry > 0 && attempts < 4
		if again {
			status += " 将重试。"
		}
		if _, e := db.ExecContext(ctx, `UPDATE console_notify SET delivery=$3,last_sent=CASE WHEN $4 THEN extract(epoch FROM now())::bigint ELSE last_sent END WHERE owner=$1 AND revision=$2`, owner, rev, status, err == nil); e != nil {
			log.Printf("event=telegram_receipt_failed class=%s", databaseErrorClass(e))
		}
		log.Printf("event=telegram_delivery success=%t retry=%t uncertain=%t", err == nil, again, uncertain)
		if again {
			_, _ = db.ExecContext(ctx, `UPDATE `+table+` SET sending=false,due=now()+$2*interval '1 second' WHERE id=$1`, id, max(retry.retry, 5<<attempts))
			return true
		}
	}
	_, _ = db.ExecContext(ctx, "DELETE FROM "+table+" WHERE id=$1", id)
	return true
}

type tgUpdate struct {
	ID      int64 `json:"update_id"`
	Message struct {
		Chat struct {
			ID   int64
			Type string
		}
		From struct{ ID int64 }
		Text string
		Date int64
	}
}

func (s *Service) pollTG(ctx context.Context, c noticeConfig) error {
	b := c.Live
	pending := c.Pending.Code != "" && c.Pending.Chat == 0
	if pending {
		b = c.Pending
		if b.ID == c.Live.ID {
			b.Offset = max(b.Offset, c.Live.Offset)
		}
	}
	if !b.Poll || !pending && !c.acceptsCommands() {
		return nil
	}
	token, e := s.control.decrypt(b.Secret)
	if e != nil {
		return errors.New("凭据失效，请重新绑定")
	}
	timeout := 8
	if pending {
		timeout = 1
	}
	var updates []tgUpdate
	if err := s.callTG(ctx, token, "getUpdates", map[string]any{"offset": b.Offset, "timeout": timeout, "allowed_updates": []string{"message"}, "limit": 25}, &updates); err != nil {
		return err
	}
	if len(updates) == 0 {
		return nil
	}
	// With automatic alerts off there is no background wallet refresh. Do
	// one bounded refresh per authorized batch before taking a database lock.
	if !c.Rules.Enabled && c.acceptsCommands() && b.ID == c.Live.ID && len(c.Rules.Wallets) > 0 {
		for _, u := range updates {
			m := u.Message
			if u.ID < b.Offset || m.Chat.Type != "private" || m.Chat.ID != c.Live.Chat || m.From.ID != m.Chat.ID || m.Date < max(c.Since, time.Now().Unix()-600) {
				continue
			}
			parts := strings.Fields(m.Text)
			if len(parts) == 0 {
				continue
			}
			cmd, _, _ := strings.Cut(parts[0], "@")
			if cmd == "/balance" || cmd == "/cost" {
				work, cancel := context.WithTimeout(ctx, 8*time.Second)
				_, _ = s.forecastWallets(work, c, true)
				cancel()
				break
			}
		}
	}
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var cursor int64
	var ref string
	err = tx.QueryRowContext(ctx, `SELECT cursor_id,coalesce(pending->>'Ref','') FROM console_notify WHERE owner=$1 AND revision=$2 FOR UPDATE`, c.Owner, c.Rev).Scan(&cursor, &ref)
	if err != nil || pending && ref != b.Ref {
		return err
	}
	if c.Live.ID == b.ID {
		b.Offset = max(cursor, b.Offset)
	}
	for _, u := range updates {
		if u.ID < b.Offset {
			continue
		}
		b.Offset = u.ID + 1
		m := u.Message
		if m.Chat.Type != "private" || m.Chat.ID <= 0 || m.From.ID != m.Chat.ID {
			continue
		}
		parts := strings.Fields(m.Text)
		if len(parts) == 0 {
			continue
		}
		if pending && b.Chat == 0 && len(parts) == 2 && parts[0] == "/start" && tokenHash(parts[1]) == b.Code {
			b.Chat = m.Chat.ID
			b.Code = ""
			continue
		}
		if !c.acceptsCommands() || c.Live.ID != b.ID || m.Chat.ID != c.Live.Chat || m.Date < c.Since {
			continue
		}
		command, _, _ := strings.Cut(parts[0], "@")
		// A previously paused bot can have older messages. Only return setup
		// guidance for a pending /balance, never replay stale queries or jobs.
		if m.Date < time.Now().Unix()-600 && !(command == "/balance" && len(c.Rules.Wallets) == 0) {
			continue
		}
		var reply tgReport
		switch command {
		case "/review":
			review, e := s.lastReview(ctx, c)
			if e != nil {
				reply = tgReport{tgBold("复盘暂不可用，请稍后再试。")}
			} else {
				reply = s.reviewMessage(review, true)
			}
		case "/sleep", "/risk":
			if len(c.Rules.Wallets) == 0 {
				reply = s.walletSetupTG()
				break
			}
			hours := c.Rules.Hours
			if len(parts) > 1 {
				hours, _ = strconv.Atoi(parts[1])
			}
			if hours < 1 || hours > 24 {
				reply = tgReport{tgBold("保障时长支持 1–24 小时"), tgJoin(tgText("例如 "), tgCode("/sleep 8"))}
				break
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO console_notify_plans(id,owner,revision,hours,send) VALUES($1,$2,$3,$4,true)`, randomID(), c.Owner, c.Rev, hours)
		case "/balance", "/cost":
			reply = s.walletDigest(ctx, c, command == "/cost")
		case "/status":
			if !c.Rules.Enabled {
				reply = tgReport{tgBold("私聊指令可用"), tgText("自动告警和定时报告已关闭。")}
				break
			}
			lines, e := s.incidentSignals(ctx, c.Owner)
			reply = tgReport{tgBold("当前没有已触发的告警。")}
			if e != nil {
				reply = tgReport{tgBold("暂时无法核对通知状态。")}
			} else if len(lines) > 0 {
				reply = s.alertMessage(lines, true)
			}
		default:
			reply = tgReport{tgBold("uni-api · 私聊指令"), tgText("/balance  余额与剩余时间"), tgText("/cost  每小时消耗"), tgText("/sleep 8  试算未来 8 小时"), tgText("/risk  备用风险"), tgText("/review  最近到期复盘"), tgText("/status  当前告警"), s.tgFooter()}
		}
		if err != nil {
			return err
		}
		if err = enqueueTG(ctx, tx, c, reply, false, true); err != nil {
			return err
		}
	}
	if pending {
		_, err = tx.ExecContext(ctx, `UPDATE console_notify SET pending=$2 WHERE owner=$1 AND pending_until>now()`, c.Owner, mustJSON(b))
		if err != nil {
			return err
		}
	}
	if b.ID == c.Live.ID {
		_, err = tx.ExecContext(ctx, "UPDATE console_notify SET cursor_id=$2 WHERE owner=$1", c.Owner, b.Offset)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Service) openIncidents(ctx context.Context, owner string) ([]string, error) {
	signals, err := s.incidentSignals(ctx, owner)
	lines := make([]string, 0, len(signals))
	for _, sig := range signals {
		lines = append(lines, sig.summary)
	}
	return lines, err
}
func (s *Service) incidentSignals(ctx context.Context, owner string) ([]signalTG, error) {
	rows, err := s.control.db.QueryContext(ctx, "SELECT subject,summary,severity FROM console_notify_incidents WHERE owner=$1 AND subject NOT LIKE 'stale/%' AND (subject NOT LIKE 'low/%' OR needs_rate) ORDER BY severity DESC,last_bad DESC LIMIT 60", owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lines := []signalTG{}
	for rows.Next() {
		var line signalTG
		if err = rows.Scan(&line.subject, &line.summary, &line.level); err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	return lines, rows.Err()
}
func (s *Service) notificationLoop(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	slots := make(chan struct{}, 8)
	defer func() {
		for range cap(slots) {
			slots <- struct{}{}
		}
	}()
	lastClean := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if time.Since(lastClean) > time.Hour {
			for _, query := range []string{
				"DELETE FROM console_notify_points WHERE slot<extract(epoch FROM now())-3*86400",
				"DELETE FROM console_notify_forecasts WHERE ends<extract(epoch FROM now())-CASE WHEN shadow THEN 3 ELSE 90 END*86400",
				"DELETE FROM console_notify_scores WHERE started<extract(epoch FROM now())-56*86400",
				"DELETE FROM console_notify_usage WHERE bucket<extract(epoch FROM now())-2419200",
				"DELETE FROM console_notify_plans WHERE created<now()-interval '24 hours'",
				"UPDATE console_notify SET pending=NULL,pending_until=NULL WHERE pending_until<now()",
			} {
				_, _ = s.control.db.ExecContext(ctx, query)
			}
			lastClean = time.Now()
		}
		if len(slots) == cap(slots) {
			continue
		}
		slots <- struct{}{}
		go func() { defer func() { <-slots }(); s.deliverTG(ctx) }()
		for len(slots) < cap(slots) {
			owner, kind, lease := "", "", randomID()
			err := s.control.db.QueryRowContext(ctx, `WITH picked AS (
 SELECT j.owner,j.kind FROM console_notify_jobs j JOIN console_notify n USING(owner)
 WHERE j.due<=now() AND CASE j.kind
 WHEN 'poll' THEN (n.polling AND n.bot_id IS NOT NULL AND n.chat>0) OR (n.pending_until>now() AND n.pending->>'Code'<>'')
 WHEN 'plan' THEN EXISTS(SELECT 1 FROM console_notify_plans p WHERE p.owner=j.owner AND result IS NULL)
 ELSE n.rules->>'Enabled'='true' END
 ORDER BY j.due FOR UPDATE OF j SKIP LOCKED LIMIT 1)
 UPDATE console_notify_jobs j SET lease=$1,due=now()+interval '150 seconds' FROM picked p WHERE j.owner=p.owner AND j.kind=p.kind RETURNING j.owner,j.kind`, lease).Scan(&owner, &kind)
			if err != nil {
				break
			}
			slots <- struct{}{}
			go func() { defer func() { <-slots }(); s.noticeWork(ctx, owner, kind, lease) }()
		}
	}
}
func (s *Service) noticeWork(parent context.Context, owner, kind, lease string) {
	ctx, cancel := context.WithTimeout(parent, 110*time.Second)
	defer cancel()
	c, err := s.noticeConfig(ctx, owner)
	delay := 15
	if err == nil {
		switch kind {
		case "poll":
			delay = 1
			msg := ""
			if e := s.pollTG(ctx, c); e != nil {
				delay = 30
				msg = "收取指令失败，请检查网络或 Bot 绑定。"
				if strings.HasPrefix(e.Error(), "Telegram") || strings.HasPrefix(e.Error(), "已有其他") {
					msg = e.Error()
				}
				var rate *tgError
				if errors.As(e, &rate) {
					delay = max(delay, rate.retry)
				}
			}
			if msg != c.PollError {
				_, _ = s.control.db.ExecContext(ctx, `UPDATE console_notify SET poll_error=$2 WHERE owner=$1 AND revision=$3`, owner, msg, c.Rev)
			}
		case "plan":
			s.runPlan(ctx, c)
			delay = 1
		case "wallet":
			s.noticeBalances(ctx, c)
			delay = 60
		case "monitor":
			s.monitorTG(ctx, c)
			delay = 20
		}
	}
	_, _ = s.control.db.ExecContext(parent, `UPDATE console_notify_jobs SET due=now()+$3*interval '1 second',lease='' WHERE owner=$1 AND kind=$2 AND lease=$4`, owner, kind, delay, lease)
}
func (c noticeConfig) local(now time.Time) time.Time {
	loc, err := time.LoadLocation(c.Rules.Zone)
	if err != nil {
		return now.UTC()
	}
	return now.In(loc)
}
func (c noticeConfig) scheduled(now time.Time) bool {
	t := c.local(now)
	if !c.Rules.Daily || t.Format("2006-01-02") == c.Day {
		return false
	}
	start, err := time.ParseInLocation("2006-01-02 15:04", fmt.Sprintf("%s %s", t.Format("2006-01-02"), c.Rules.At), t.Location())
	return err == nil && !t.Before(start) && t.Sub(start) < 10*time.Minute
}
