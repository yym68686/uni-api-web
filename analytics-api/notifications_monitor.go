package main

import (
	"context"
	"database/sql"
	"fmt"
	"golang.org/x/sync/errgroup"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

type signalTG struct {
	subject, summary                string
	level                           int
	hold                            bool
	needsRate, missingRate, dismiss bool
}

// Producer restarts set a conservative coverage boundary, even when both
// exporters overlap and no records were dropped. Keep the 503 data uncertain
// without paging on this alone. Actual gaps and missed heartbeats are urgent.
type ingestHealth struct {
	received, boundary            int64
	pending, newEpoch, readFailed bool
}

func (h ingestHealth) signal(src string, now, start int64) signalTG {
	s := signalTG{subject: "health", summary: src + " · 请求采集"}
	switch {
	case h.received > 0 && now-h.received >= 90000:
		s.level = 2
		s.summary += "心跳中断超过 90 秒"
	case h.boundary > start && !h.newEpoch:
		s.level = 2
		s.summary += "窗口有缺口"
	case h.readFailed || h.received == 0:
		s.level = 1
		s.summary += "持续读取失败"
	case h.pending:
		s.level = 1
		s.summary += "持续积压"
	case h.boundary > start:
		s.hold = true
	}
	if s.level > 0 {
		s.summary += "，503 状态待核实"
	}
	return s
}

// Persist consecutive observations under the settings row lock. Polling
// leases can move across workers. A sampling interruption breaks the streak.
func stableHealth(ctx context.Context, tx *sql.Tx, c noticeConfig, sig signalTG, at int64) (bool, error) {
	state := sig.level
	if sig.hold {
		state = -1
	}
	var since int64
	err := tx.QueryRowContext(ctx, `INSERT INTO console_notify_health AS h(owner,revision,state,since,sampled)
 VALUES($1,$2,$3,$4,$4) ON CONFLICT(owner) DO UPDATE SET revision=excluded.revision,state=excluded.state,
 since=CASE WHEN h.revision=excluded.revision AND h.state=excluded.state AND excluded.sampled-h.sampled BETWEEN 0 AND 50
 THEN h.since ELSE excluded.sampled END,sampled=excluded.sampled RETURNING since`, c.Owner, c.Rev, state, at).Scan(&since)
	return state == 2 || state == 1 && at-since >= 90 || state == 0 && at-since >= 60, err
}

func (c noticeConfig) quiet(now time.Time) bool {
	if !c.Rules.Quiet {
		return false
	}
	t := c.local(now)
	start, _ := time.Parse("15:04", c.Rules.At)
	return (t.Hour()*60+t.Minute()-start.Hour()*60-start.Minute()+1440)%1440 < c.Rules.Hours*60
}

// Serialize transitions with rules edits. A missing observation never clears an incident.
func (s *Service) signalsTG(ctx context.Context, c noticeConfig, signals []signalTG, now time.Time) error {
	if !c.Rules.Enabled {
		return nil
	}
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var rev int64
	if err = tx.QueryRowContext(ctx, `SELECT revision FROM console_notify WHERE owner=$1 FOR UPDATE`, c.Owner).Scan(&rev); err != nil || rev != c.Rev {
		return err
	}
	at := now.Unix()
	urgent := false
	var lines []signalTG
	for _, sig := range signals {
		if sig.subject == "health" {
			stable, e := stableHealth(ctx, tx, c, sig, at)
			if e != nil {
				return e
			}
			if !stable {
				continue
			}
		}
		var last, bad int64
		var previous int
		var needsRate bool

		err = tx.QueryRowContext(ctx, `SELECT severity,last_sent,last_bad,needs_rate FROM console_notify_incidents WHERE owner=$1 AND subject=$2`, c.Owner, sig.subject).Scan(&previous, &last, &bad, &needsRate)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if sig.level == 0 {
			legacy := strings.HasPrefix(sig.subject, "low/") && !needsRate
			// During a rolling deploy an old worker can still reevaluate its
			// price-only rules every minute. Let those rows expire once old
			// observations have stopped, so it cannot reopen them each time.
			if (legacy || strings.HasPrefix(sig.subject, "stale/")) && at-bad < 300 {
				continue
			}
			if previous == 0 || !legacy && (sig.hold || needsRate && sig.missingRate) || strings.HasPrefix(sig.subject, "503/") && at-bad < 300 {
				continue
			}
			if _, err = tx.ExecContext(ctx, "DELETE FROM console_notify_incidents WHERE owner=$1 AND subject=$2", c.Owner, sig.subject); err != nil {
				return err
			}
			if last > 0 && !sig.dismiss && !legacy {
				lines = append(lines, sig)
			}
			continue
		}
		if previous < sig.level || sig.needsRate && !needsRate || at-last >= int64(c.Rules.Cooldown*60) {
			urgent = urgent || sig.level >= 2
			lines = append(lines, sig)
			last = at
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO console_notify_incidents(owner,subject,severity,summary,opened,last_sent,last_bad,needs_rate) VALUES($1,$2,$3,$4,$5,$6,$5,$7) ON CONFLICT(owner,subject) DO UPDATE SET severity=excluded.severity,summary=excluded.summary,last_sent=excluded.last_sent,last_bad=excluded.last_bad,needs_rate=excluded.needs_rate`, c.Owner, sig.subject, sig.level, sig.summary, at, last, sig.needsRate || needsRate && sig.missingRate)
		if err != nil {
			return err
		}
	}
	if len(lines) > 0 {
		if err = queueTG(ctx, tx, c, s.alertMessage(lines, false), !urgent && c.quiet(now)); err != nil {
			return err
		}
	}
	if c.scheduled(now) {
		day := c.local(now).Format("2006-01-02")
		res, e := tx.ExecContext(ctx, "UPDATE console_notify SET report_day=$1 WHERE owner=$2 AND report_day<>$1", day, c.Owner)
		if e != nil {
			return e
		}
		if n, _ := res.RowsAffected(); n == 1 {
			_, err = tx.ExecContext(ctx, "INSERT INTO console_notify_plans(id,owner,revision,hours,send) VALUES($1,$2,$3,$4,true)", randomID(), c.Owner, c.Rev, c.Rules.Hours)
			if err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

type finalStats struct{ n, fail, run, peak, ok, exhausted int }

func (f *finalStats) add(status int, outcome, reason string) {
	if status == 499 || strings.Contains(outcome, "cancel") || outcome == "skipped" {
		return
	}
	f.n++
	if status == 503 {
		f.run++
		f.peak = max(f.peak, f.run)
		f.fail++
		switch reason {
		case "no_successful_channel", "persistent_unverified", "tier_unverified", "channels_disabled",
			"no_matching_channel", "capability_unavailable", "channels_cooling", "keys_unavailable", "keys_rate_limited":
			f.exhausted++
		}
	} else {
		f.run = 0
	}
	if status >= 200 && status < 300 && (outcome == "success" || outcome == "completed") {
		f.ok++
	}
}
func (f finalStats) signal(c noticeConfig, name string, healthy bool) signalTG {
	sig := signalTG{subject: "503/" + name, summary: name, hold: !healthy || f.ok == 0 || f.fail > 0}
	r := c.Rules
	if f.fail > 0 && (r.First || f.peak >= r.Count || f.fail >= r.Count && 100*float64(f.fail) >= r.Percent*float64(f.n)) {
		sig.level = 2
		sig.summary = fmt.Sprintf("%s · 近 2 分钟最终 503 %d/%d，渠道耗尽 %d", name, f.fail, f.n, f.exhausted)
		if !healthy {
			sig.summary += "（采集不完整）"
		}
	}
	return sig
}
func (s *Service) monitorTG(parent context.Context, c noticeConfig) {
	if !c.Rules.Enabled {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	now := time.Now()
	signals := []signalTG{}
	if c.Rules.Outages {
		var health ingestHealth
		src := c.Rules.Source
		start := max(c.Since*1000, now.Add(-2*time.Minute).UnixMilli())
		err := s.engine.DB.QueryRowContext(ctx, `SELECT s.last_received_ms,greatest(s.first_received_ms,s.gap_after_ms,evicted_before_ms),
 EXISTS(SELECT 1 FROM ingest_producers p WHERE p.source_id=s.source_id AND p.last_received_ms>? AND p.pending>0),
 evicted_before_ms<=? AND EXISTS(SELECT 1 FROM ingest_producers p WHERE p.source_id=s.source_id AND p.first_received_ms=s.gap_after_ms AND p.dropped=0)
 FROM ingest_sources s CROSS JOIN storage_state WHERE s.source_id=? AND singleton`, now.UnixMilli()-60000, start, src).Scan(&health.received, &health.boundary, &health.pending, &health.newEpoch)
		health.readFailed = err != nil
		stats := map[string]*finalStats{}
		rows, e := s.engine.DB.QueryContext(ctx, `SELECT coalesce(key_id,''),coalesce(model,''),coalesce(endpoint,''),coalesce(stream,false),coalesce(status,0),coalesce(outcome,''),coalesce(failure_reason,'') FROM facts WHERE source_id=? AND kind='request' AND at_ms>=? AND at_ms<? ORDER BY at_ms,event_id`, src, start, now.UnixMilli())
		if e == nil {
			for rows.Next() {
				var key, model, ep, result, reason string
				var status int
				var stream bool
				if e = rows.Scan(&key, &model, &ep, &stream, &status, &result, &reason); e != nil {
					break
				}
				if !c.Rules.includes(key, model, ep, stream) {
					continue
				}
				name := src + " · " + model + " · " + ep + " · " + shortID(strings.TrimPrefix(key, "key-"))
				if stream {
					name += " 流式"
				}
				if stats[name] == nil {
					stats[name] = &finalStats{}
				}
				stats[name].add(status, result, reason)
			}
			if rows.Err() != nil {
				health.readFailed = true
			}
			rows.Close()
		}
		if e != nil {
			health.readFailed = true
		}
		h := health.signal(src, now.UnixMilli(), start)
		healthy := h.level == 0 && !h.hold
		signals = append(signals, h)
		for name, f := range stats {
			signals = append(signals, f.signal(c, name, healthy))
		}
	}
	_ = s.signalsTG(parent, c, signals, now)
}
func (r noticeRules) includes(key, model, ep string, stream bool) bool {
	return (r.Key == "" || r.Key == key) && (len(r.Models) == 0 || slices.Contains(r.Models, model)) && (r.Endpoint == "all" || ep == r.Endpoint) && (r.Stream == "all" || stream == (r.Stream == "true"))
}

type forecastWallet struct {
	recent  bool
	samples map[int64]float64
	model   estimate
	noticeWallet
	Rule    walletRule
	Rate    float64
	History string
	Failed  int
	Reason  string
}

func (w forecastWallet) remaining() string {
	if w.Balance == nil || !w.Fresh || w.Rate <= 0 {
		return "剩余时间待核实"
	}
	return fmt.Sprintf("约 %.1f 小时", math.Max(0, *w.Balance/w.Rate))
}
func (w forecastWallet) balanceLine() string {
	if !w.Fresh || w.Balance == nil {
		return w.Name + " · 余额待核实 " + w.Reason
	}
	return fmt.Sprintf("%s · 余额 %.2f · %s", w.Name, *w.Balance, w.remaining())
}
func (w forecastWallet) signals(r noticeRules) []signalTG {
	// Older workers opened a separate per-wallet "balance unreadable" incident.
	// Close it silently. /balance remains the place to inspect unknown balances.
	stale := signalTG{subject: "stale/" + w.ID, dismiss: true}
	low := signalTG{subject: "low/" + w.ID, summary: w.balanceLine()}
	if !w.recent {
		low.dismiss = true
	} else if !w.Fresh || w.Balance == nil || w.Rate <= 0 {
		// Lost evidence is not recovery. Also discard pre-upgrade balance-only
		// incidents that never had an estimated time to depletion.
		low.missingRate = true
	} else {
		line := r.Threshold
		if w.Rule.Threshold != nil {
			line = *w.Rule.Threshold
		}
		amount := *w.Balance
		if amount <= line && amount <= r.Warning*w.Rate {
			low.level = 1
			if amount <= r.Critical*w.Rate {
				low.level = 2
			}
			low.needsRate = true
		} else {
			// Hysteresis applies to both gates. A real top-up can clear a warning
			// even when the remaining time is still short, and vice versa.
			low.hold = amount <= line*1.1 && amount <= r.Warning*w.Rate*1.1
		}
	}
	return []signalTG{low, stale}
}

// Require evidence of actual wallet debits. A manual rate, an old peak,
// a forecast or an unused backup allocation cannot activate an alert.
func (s *Service) recentDebits(ctx context.Context, c noticeConfig, data []forecastWallet, now int64) error {
	rows, err := s.control.db.QueryContext(ctx, `SELECT a.id FROM console_sub_accounts a
 WHERE a.owner=$1 AND a.id=ANY($2::text[]) AND EXISTS(SELECT 1 FROM console_sub_spend_logs l
 WHERE l.account_id=a.id AND l.at_ms>=$3 AND l.at_ms<$4 AND l.actual_cost>0)`, c.Owner, walletKeys(c.Rules), (now-3600)*1000, now*1000)
	if err != nil {
		return err
	}
	defer rows.Close()
	active := map[string]bool{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return err
		}
		active[id] = true
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for i := range data {
		data[i].recent = active[data[i].ID]
	}
	return nil
}
func (s *Service) noticeBalances(ctx context.Context, c noticeConfig) {
	if !c.Rules.Enabled {
		return
	}
	data, err := s.forecastWallets(ctx, c, true)
	if err == nil && c.Rules.Low {
		err = s.recentDebits(ctx, c, data, time.Now().Unix())
	}
	if err != nil {
		_ = s.signalsTG(ctx, c, []signalTG{{subject: "collect-wallet", level: 1, summary: "钱包数据同步异常，请检查余额管理。"}}, time.Now())
		return
	}
	if !c.Rules.Low {
		return
	}
	signals := []signalTG{{subject: "collect-wallet", summary: "钱包数据同步"}}
	for _, w := range data {
		signals = append(signals, w.signals(c.Rules)...)
	}
	_ = s.signalsTG(ctx, c, signals, time.Now())
}
func (s *Service) walletSetupTG() tgReport {
	return tgReport{tgBold("还没有可查询的钱包"), tgJoin(tgText("请在"), s.tgLink("设置 → Telegram 通知", "view=sources&section=telegram"), tgText("中勾选监控钱包，保存后再发 /balance。")), tgText("私聊查询无需开启自动通知。")}
}
func (s *Service) walletDigest(ctx context.Context, c noticeConfig, cost bool) tgReport {
	if len(c.Rules.Wallets) == 0 {
		return s.walletSetupTG()
	}
	data, e := s.forecastWallets(ctx, c, false)
	if e != nil {
		return tgReport{tgBold("钱包数据暂不可用"), s.tgFooter()}
	}
	if len(data) == 0 {
		return s.walletSetupTG()
	}
	return s.walletTable(data, cost)
}

// Only complete ledger scans can create a sample. Recompute recent buckets for delayed receipts.
func (s *Service) forecastWallets(ctx context.Context, c noticeConfig, refresh bool) ([]forecastWallet, error) {
	wallets, e := s.noticeWallets(ctx, c.Owner)
	if e != nil {
		return nil, e
	}
	db := s.control.db
	now := time.Now().Unix()
	end := now / 900 * 900
	windows := map[string][2]int64{}
	data := []forecastWallet{}
	for _, w := range wallets {
		rule, ok := c.Rules.Wallets[w.ID]
		if !ok {
			continue
		}
		data = append(data, forecastWallet{noticeWallet: w, Rule: rule})
		windows[w.ID] = [2]int64{(end - 4*3600) * 1000, now * 1000}
	}
	if refresh && len(data) > 0 {
		// A delayed receipt sync must not disable the independent balance alarm.
		_ = s.queueAccountSpendWindows(ctx, windows)
		var g errgroup.Group
		g.SetLimit(4)
		for i := range data {
			w := &data[i]
			if w.Fresh {
				continue
			}
			g.Go(func() error {
				var failed int
				err := db.QueryRowContext(ctx, `INSERT INTO console_notify_checks(owner,wallet,next_check) VALUES($1,$2,$3) ON CONFLICT(owner,wallet) DO UPDATE SET next_check=excluded.next_check WHERE console_notify_checks.next_check<=$4 RETURNING failed`, c.Owner, w.ID, now+30, now).Scan(&failed)
				if err != nil {
					return nil
				}
				bal, err := s.loadSiteBalance(ctx, c.Owner, w.ID)
				delay := int64(0)
				reason := ""
				if err != nil || bal.Status != "ok" || bal.Amount == nil || !bal.fresh() {
					failed++
					delay = min(int64(900), int64(60)<<min(4, failed-1))
					reason = bal.ErrorReason
				} else {
					w.Checked, w.Balance, w.Fresh = bal.CheckedAt, bal.Amount, true
					failed = 0
				}
				_, _ = db.ExecContext(ctx, `UPDATE console_notify_checks SET failed=$3,reason=$4,next_check=$5 WHERE owner=$1 AND wallet=$2`, c.Owner, w.ID, failed, reason, now+delay)
				return nil
			})
		}
		_ = g.Wait()
		_, e = db.ExecContext(ctx, `WITH windows AS (
 SELECT c.account_id,g.bucket FROM console_sub_account_spend_cache c
 CROSS JOIN LATERAL generate_series($3::bigint-14400,$3::bigint-900,900) g(bucket)
 WHERE account_id=ANY($2::text[]) AND c.error='' AND covered_from<=g.bucket*1000 AND covered_to>=(g.bucket+900)*1000
 ) INSERT INTO console_notify_usage(owner,wallet,bucket,amount)
 SELECT $1,w.account_id,w.bucket,coalesce(sum(l.actual_cost),0) FROM windows w LEFT JOIN console_sub_spend_logs l ON l.account_id=w.account_id AND l.at_ms>=w.bucket*1000 AND l.at_ms<(w.bucket+900)*1000 GROUP BY w.account_id,w.bucket
 ON CONFLICT(owner,wallet,bucket) DO UPDATE SET amount=excluded.amount WHERE console_notify_usage.amount<>excluded.amount`, c.Owner, walletKeys(c.Rules), end)
		if e != nil {
			return nil, e
		}
	}
	for i := range data {
		w := &data[i]
		_ = db.QueryRowContext(ctx, "SELECT failed,reason FROM console_notify_checks WHERE owner=$1 AND wallet=$2", c.Owner, w.ID).Scan(&w.Failed, &w.Reason)
		rows, err := db.QueryContext(ctx, "SELECT bucket,amount FROM console_notify_usage WHERE owner=$1 AND wallet=$2 AND bucket>=$3 ORDER BY bucket DESC", c.Owner, w.ID, end-28*86400)
		if err != nil {
			return nil, err
		}
		samples := map[int64]float64{}
		for rows.Next() {
			var k int64
			var v float64
			if err = rows.Scan(&k, &v); err != nil {
				rows.Close()
				return nil, err
			}
			samples[k] = v
		}
		rows.Close()
		if rows.Err() != nil {
			return nil, rows.Err()
		}
		w.samples = samples
		w.Rate, w.History = walletForecast(samples, end, c)
		if w.Rule.Hourly > 0 {
			w.Rate = w.Rule.Hourly
			w.History = "手动假设"
		}
	}
	sort.SliceStable(data, func(i, j int) bool { return data[i].Name < data[j].Name })
	return data, nil
}
func walletKeys(r noticeRules) []string {
	var out []string
	for k := range r.Wallets {
		out = append(out, k)
	}
	return out
}
func walletForecast(samples map[int64]float64, end int64, c noticeConfig) (float64, string) {
	sum := func(to int64, n int) (float64, bool) {
		var total float64
		for i := 1; i <= n; i++ {
			v, ok := samples[to-int64(i)*900]
			if !ok {
				return 0, false
			}
			total += v
		}
		return total, true
	}
	if _, ok := samples[end-900]; !ok {
		end -= 900
	}
	hour, ok := sum(end, 4)
	if !ok {
		return 0, "近期账单不足 1 小时"
	}
	rate, label := hour, "近 1 小时，样本有限"
	if v, ok := sum(end, 12); ok {
		rate = max(rate, v/3)
		label = "近 1 / 3 小时较高值"
	}
	var historical []float64
	weekend := func(t time.Time) bool { return t.Weekday() == time.Saturday || t.Weekday() == time.Sunday }
	t := c.local(time.Unix(end, 0))
	for day := 1; day < 28; day++ {
		ref := t.AddDate(0, 0, -day)
		if weekend(t) != weekend(ref) {
			continue
		}
		if v, ok := sum(ref.Unix()+int64(c.Rules.Hours)*3600, c.Rules.Hours*4); ok {
			historical = append(historical, v/float64(c.Rules.Hours))
		}
	}
	if len(historical) >= 4 {
		sort.Float64s(historical)
		rate = max(rate, historical[len(historical)*3/4])
		label += fmt.Sprintf("及 %d 个历史同时段", len(historical))
	}
	if rate <= 0 {
		return 0, "无正扣费样本"
	}
	return rate, label
}
