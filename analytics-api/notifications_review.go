package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"time"
)

type reviewRow struct {
	unrelatedCredit                  bool
	ExpectedEnd                      *float64
	Unexplained                      float64
	ID, Name, Reason                 string
	StartBalance, EndBalance, Actual *float64
	Checked, EndChecked              int64
	Forecast, Recommended, Credits   float64
	Depleted, Valid                  bool
}
type forecastReview struct {
	Zone                       string
	Started, Ends              int64
	Verified, Depleted, Within int
	Forecast, Actual, AbsError float64
	Rows                       []reviewRow
}
type checkpoint struct {
	at           int64
	route, issue string
	wallets      map[string]balancePoint
}

func (s *Service) checkpoints(ctx context.Context, owner string, start, end int64) ([]checkpoint, error) {
	rows, e := s.control.db.QueryContext(ctx, `SELECT sampled,route,issue,balances FROM console_notify_points
 WHERE owner=$1 AND slot BETWEEN $2 AND $3 AND sampled>=$4 ORDER BY sampled`, owner, start/300*300, end+900, start)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var points []checkpoint
	for rows.Next() {
		var p checkpoint
		var raw []byte
		if e = rows.Scan(&p.at, &p.route, &p.issue, &raw); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(raw, &p.wallets); e != nil {
			return nil, e
		}
		points = append(points, p)
	}
	return points, rows.Err()
}
func reconcilePoints(w planRow, points []checkpoint, start, end int64, route string) reviewRow {
	row := reviewRow{ID: w.ID, Name: w.Name, StartBalance: w.Balance, Checked: w.Checked, Forecast: w.Rate * float64(end-start) / 3600, Recommended: w.Planned}
	last := start
	lastBalance := w.Checked
	if route == "" {
		row.Reason = "路由待核实"
	}
	if w.Balance == nil || w.Checked < start-300 || w.Checked > start+180 {
		row.Reason = "期初余额待核实"
	}
	if w.Balance != nil && *w.Balance <= 0 {
		row.Depleted = true
	}
	for _, point := range points {
		if point.at > end+900 {
			break
		}
		if point.at-last > 720 {
			row.Reason = "监控中断"
		}
		b := point.wallets[w.ID]
		changed := point.route != route
		if w.Route != "" && b.Route != "" {
			changed = w.Route != b.Route
		}
		if changed {
			row.Reason = "路由发生变化"
		}
		if point.issue != "" {
			row.Reason = point.issue
		}
		last = point.at
		if b.Offline {
			row.Reason = "站点连续失败，流量可能已转移"
		}
		if b.Balance == nil || b.Checked <= 0 {
			continue
		}
		if b.Checked-lastBalance > 900 {
			row.Reason = "余额采样中断"
		}
		lastBalance = b.Checked
		if *b.Balance <= 0 {
			row.Depleted = true
		}
		if b.Checked >= end && b.Checked <= end+600 {
			row.EndChecked = b.Checked
			row.EndBalance = b.Balance
			break
		}
	}
	if row.EndBalance == nil {
		row.Reason = "缺少到期余额"
	}
	if row.Depleted {
		row.Reason = "曾耗尽，实际需求可能更高"
	}
	return row
}

// Sum interior reconciled quarter-hours once, and read only the two partial
// edges from receipts. Also align debits with the actual balance timestamps.
// A missing bucket, evicted history or an incomplete ledger is NOT zero.
func (s *Service) reviewSpend(ctx context.Context, owner string, r *forecastReview) error {
	floor, e := s.receiptHistoryFloor(ctx)
	if e != nil {
		return e
	}
	byID := map[string]*reviewRow{}
	var windows []map[string]any
	for i := range r.Rows {
		w := &r.Rows[i]
		if w.EndBalance == nil || w.StartBalance == nil {
			continue
		}
		byID[w.ID] = w
		windows = append(windows, map[string]any{"wallet": w.ID, "first_at": w.Checked, "last_at": w.EndChecked})
	}
	if len(windows) == 0 {
		return nil
	}
	start, end := r.Started, r.Ends
	lo, hi := (start+899)/900*900, end/900*900
	rows, e := s.control.db.QueryContext(ctx, `WITH windows AS (
 SELECT v.* FROM jsonb_to_recordset($2::jsonb) v(wallet text,first_at bigint,last_at bigint)
 JOIN console_sub_accounts a ON a.id=v.wallet AND a.owner=$1
 JOIN console_sub_account_spend_cache c ON c.account_id=v.wallet
 WHERE c.error='' AND greatest(c.covered_from,$7::bigint)<=least(v.first_at,$3::bigint)*1000 AND c.covered_from IS NOT NULL AND c.covered_to>=v.last_at*1000)
 SELECT wallet,whole.total+edges.actual,whole.total+edges.reconciled-coalesce((SELECT sum(actual_cost) FROM console_sub_spend_logs WHERE account_id=w.wallet AND at_ms>=$5::bigint*1000 AND at_ms<w.first_at*1000),0)
 FROM windows w
 CROSS JOIN LATERAL (SELECT coalesce(sum(amount),0) total,count(*) n FROM console_notify_usage u
 WHERE u.owner=$1 AND u.wallet=w.wallet AND u.bucket>=$5 AND u.bucket<$6) whole
 CROSS JOIN LATERAL (
 SELECT coalesce(sum(actual_cost) FILTER(WHERE at_ms>=$3::bigint*1000 AND at_ms<$4::bigint*1000),0) actual,
 coalesce(sum(actual_cost) FILTER(WHERE at_ms>=w.first_at*1000 AND at_ms<w.last_at*1000),0) reconciled FROM (
 SELECT at_ms,actual_cost FROM console_sub_spend_logs WHERE account_id=w.wallet AND at_ms>=least($3::bigint,w.first_at)*1000 AND at_ms<$5::bigint*1000
 UNION ALL SELECT at_ms,actual_cost FROM console_sub_spend_logs WHERE account_id=w.wallet AND at_ms>=$6::bigint*1000 AND at_ms<w.last_at*1000) t) edges
 WHERE whole.n=($6::bigint-$5::bigint)/900`, owner, mustJSON(windows), start, end, lo, hi, floor)
	if e != nil {
		return e
	}
	totals := map[string]float64{}
	for rows.Next() {
		var id string
		var debit, total float64
		if e = rows.Scan(&id, &debit, &total); e != nil {
			rows.Close()
			return e
		}
		byID[id].Actual = &debit
		totals[id] = total
	}
	rows.Close()
	if rows.Err() != nil {
		return rows.Err()
	}
	// Read only confirmed credits. Unconfirmed purchases and external changes
	// are left as reconciliation differences, never counted as negative usage.
	credits, e := s.control.db.QueryContext(ctx, `SELECT account_id,encrypted_context,extract(epoch from updated_at)::bigint,created_at>=to_timestamp($4) AND updated_at<to_timestamp($5) FROM console_recharge_jobs
 WHERE owner=$1 AND state='done' AND updated_at BETWEEN to_timestamp($2) AND to_timestamp($3)`, owner, start-300, end+600, start, end)
	if e != nil {
		return e
	}
	defer credits.Close()
	for credits.Next() {
		var id, enc string
		var at int64
		var during bool
		if e = credits.Scan(&id, &enc, &at, &during); e != nil {
			return e
		}
		w := byID[id]
		if w == nil || at < w.Checked || at >= w.EndChecked {
			continue
		}
		raw, err := s.control.decrypt(enc)
		if err != nil {
			w.Reason = "充值到账待核实"
			continue
		}
		data, err := decodeRechargeContext(raw)
		if err != nil || data.Credit == nil {
			w.Reason = "充值到账待核实"
			continue
		}
		w.unrelatedCredit = w.unrelatedCredit || !during
		w.Credits += *data.Credit
	}
	if credits.Err() != nil {
		return credits.Err()
	}
	for id, v := range totals {
		w := byID[id]
		if w.Reason != "" {
			continue
		}
		projected := *w.StartBalance + w.Credits - w.Forecast
		w.ExpectedEnd = &projected
		delta := *w.EndBalance + v - (*w.StartBalance + w.Credits)
		if math.Abs(delta) > max(.02, .02*v) {
			w.Unexplained = delta
			w.Reason = "余额变动未对平，可能存在站外充值或调整"
		}
	}
	return nil
}
func (r *forecastReview) finish(p *sleepPlan) {
	for i := range r.Rows {
		w, model := &r.Rows[i], p.Rows[i].Model
		if w.Depleted {
			r.Depleted++
		}
		if w.Reason != "" {
			continue
		}
		if w.Actual == nil {
			w.Reason = "账单覆盖不完整"
			continue
		}
		if p.Rows[i].Manual {
			w.Reason = "手动假设，不参与学习"
			continue
		}
		if model.Inputs[1] < 0 {
			w.Reason = "预测时缺少完整账单"
			continue
		}
		w.Valid = true
		r.Verified++
		r.Forecast += w.Forecast
		r.Actual += *w.Actual
		r.AbsError += math.Abs(w.Forecast - *w.Actual)
		if *w.Actual <= max(model.Upper, w.Forecast) {
			r.Within++
		}
	}
}
func (s *Service) reviewNext(ctx context.Context, c noticeConfig, now int64) (bool, error) {
	db := s.control.db
	var id, route string
	var rev int64
	var shadow, send bool
	var raw []byte
	// Lease after allowing time for delayed receipts and a fresh balance.
	err := db.QueryRowContext(ctx, `WITH work AS (SELECT owner,id FROM console_notify_forecasts
 WHERE owner=$1 AND review IS NULL AND ends<=$2::bigint-900 AND retry_at<=$2 ORDER BY shadow,ends FOR UPDATE SKIP LOCKED LIMIT 1)
 UPDATE console_notify_forecasts f SET retry_at=$2::bigint+300 FROM work WHERE f.owner=work.owner AND f.id=work.id
 RETURNING f.id,f.revision,f.route,f.shadow,f.report,f.snapshot`, c.Owner, now).Scan(&id, &rev, &route, &shadow, &send, &raw)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var p sleepPlan
	if err = json.Unmarshal(raw, &p); err != nil {
		return false, err
	}
	r := forecastReview{Zone: c.Rules.Zone, Started: p.Created, Ends: p.Created + int64(p.Hours)*3600, Rows: []reviewRow{}}
	points, err := s.checkpoints(ctx, c.Owner, r.Started, r.Ends)
	if err != nil {
		return false, err
	}
	profile := c.spendProfile()
	compatible := p.Profile == profile || p.Profile == "" && rev == c.Rev
	for _, w := range p.Rows {
		row := reconcilePoints(w, points, r.Started, r.Ends, route)
		if rule, ok := c.Rules.Wallets[w.ID]; !ok || !compatible || rule.Hourly > 0 && !w.Manual {
			row.Reason = "预测参数或订阅已变更"
		}
		r.Rows = append(r.Rows, row)
	}
	if err = s.reviewSpend(ctx, c.Owner, &r); err != nil {
		return false, err
	}
	if now < r.Ends+3600 {
		for _, w := range r.Rows {
			if w.Reason == "" && w.Actual == nil {
				return true, nil
			}
		}
	}
	r.finish(&p)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE console_notify_forecasts SET review=$3 WHERE owner=$1 AND id=$2 AND review IS NULL`, c.Owner, id, mustJSON(r))
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return true, nil
	}
	var scores []map[string]any
	for i, w := range r.Rows {
		if !w.Valid {
			continue
		}
		row := p.Rows[i]
		m := row.Model
		score := forecastScore{Profile: profile, Route: row.Route, Inputs: m.Inputs, Baseline: m.Baseline, Challenger: m.Challenger, Expected: w.Forecast, Upper: m.Upper, Actual: *w.Actual}
		if !shadow && !p.Constrained {
			score.Saved = verifiedSavings(row, w)
		}
		scores = append(scores, map[string]any{"wallet": w.ID, "score": score})
	}
	if len(scores) > 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO console_notify_scores(owner,wallet,hours,started,route,score)
  SELECT $1,v.wallet,$2,$3,$4,v.score FROM jsonb_to_recordset($5::jsonb) v(wallet text,score jsonb) ON CONFLICT DO NOTHING`, c.Owner, p.Hours, p.Created, route, mustJSON(scores))
		if err != nil {
			return false, err
		}
	}
	if send && !shadow && rev == c.Rev && c.Rules.Enabled && c.Rules.Review && now-r.Ends < 3*3600 {
		if err = queueTG(ctx, tx, c, s.reviewMessage(&r, false), c.quiet(time.Unix(now, 0))); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}
func (s *Service) lastReview(ctx context.Context, c noticeConfig) (*forecastReview, error) {
	var raw []byte
	err := s.control.db.QueryRowContext(ctx, `SELECT review FROM console_notify_forecasts
 WHERE owner=$1 AND (revision=$2 OR snapshot->>'Scope'=$3) AND NOT shadow AND review IS NOT NULL ORDER BY ends DESC,started DESC LIMIT 1`, c.Owner, c.Rev, c.reviewScope()).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r forecastReview
	if err = json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	return &r, nil
}
