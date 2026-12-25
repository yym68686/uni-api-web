package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"sort"
	"time"
)

func routeIdentity(source, config, revision string) string {
	if config == "" || revision == "" {
		return ""
	}
	return tokenHash(mustJSON([]string{source, config, revision}))
}

// Consumption is measured across the whole account. Horizon is already a
// score key. Budget, risk buffer and alert settings don't change that series.
func (c noticeConfig) spendProfile() string {
	return tokenHash(mustJSON([]string{c.Rules.Source, c.Rules.Zone}))
}
func (c noticeConfig) reviewScope() string {
	ids := walletKeys(c.Rules)
	sort.Strings(ids)
	return tokenHash(mustJSON([]any{c.Owner, c.Live.ID, c.Live.Chat, c.spendProfile(), ids}))
}

func saveTrial(ctx context.Context, tx *sql.Tx, c noticeConfig, id string, p *sleepPlan, shadow, report bool) error {
	p.Profile = c.spendProfile()
	if !shadow {
		p.Scope = c.reviewScope()
	}
	for i := range p.Rows {
		row := &p.Rows[i]
		row.Route = p.routes.Wallet[row.ID]
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO console_notify_forecasts(owner,id,revision,started,ends,route,shadow,report,snapshot)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT(owner,id) DO NOTHING`, c.Owner, id, c.Rev, p.Created, p.Created+int64(p.Hours)*3600, p.routes.Global, shadow, report, mustJSON(p))
	return err
}

// Populate *only* older quarters that the local reconciled ledger covers.
// This neither requests historical traffic from providers nor rewrites a
// forecast after it has been issued.
func (s *Service) backfillUsage(ctx context.Context, c noticeConfig, now int64) error {
	floor, e := s.receiptHistoryFloor(ctx)
	if e != nil {
		return e
	}
	start := max(now/900*900-28*86400, (floor+899999)/900000*900)
	_, e = s.control.db.ExecContext(ctx, `WITH missing AS MATERIALIZED (
 SELECT a.id,g.bucket FROM console_sub_account_spend_cache b JOIN console_sub_accounts a ON a.id=b.account_id
 CROSS JOIN LATERAL generate_series(greatest($3::bigint,((b.covered_from+899999)/900000)*900),
 least($4::bigint,b.covered_to/900000*900)-900,900) g(bucket)
 WHERE a.owner=$1 AND a.id=ANY($2::text[]) AND b.error='' AND b.covered_from IS NOT NULL AND b.covered_to IS NOT NULL
 AND NOT EXISTS(SELECT 1 FROM console_notify_usage u WHERE u.owner=$1 AND u.wallet=a.id AND u.bucket=g.bucket))
 INSERT INTO console_notify_usage(owner,wallet,bucket,amount)
 SELECT $1,m.id,m.bucket,coalesce(t.spend,0) FROM missing m CROSS JOIN LATERAL (
 SELECT sum(actual_cost) spend FROM console_sub_spend_logs WHERE account_id=m.id AND at_ms>=m.bucket*1000 AND at_ms<(m.bucket+900)*1000) t
 ON CONFLICT DO NOTHING`, c.Owner, walletKeys(c.Rules), start, now/900*900)
	return e
}

type balancePoint struct {
	Route   string `json:",omitempty"`
	Checked int64
	Balance *float64
	Offline bool `json:",omitempty"`
}

// Identify a site that failed repeated attempts even when the gateway
// successfully retried elsewhere. A quiet provider alone is not an outage.
func (s *Service) offlineSites(ctx context.Context, source string, now int64) (map[string]bool, error) {
	rows, e := s.engine.DB.QueryContext(ctx, `SELECT provider FROM facts WHERE source_id=? AND at_ms>=? AND at_ms<? AND kind='attempt' AND provider IS NOT NULL
 GROUP BY provider HAVING count(*) FILTER(WHERE status>=500 OR outcome='failed')>=3 AND count(*) FILTER(WHERE outcome IN ('success','completed'))=0`, source, (now-480)*1000, now*1000)
	if e != nil {
		return nil, e
	}
	var providers []string
	for rows.Next() {
		var v string
		if e = rows.Scan(&v); e != nil {
			rows.Close()
			return nil, e
		}
		providers = append(providers, v)
	}
	rows.Close()
	if rows.Err() != nil || len(providers) == 0 {
		return nil, rows.Err()
	}
	sites := map[string]bool{}
	mapped, e := s.control.db.QueryContext(ctx, "SELECT DISTINCT site FROM console_configured_channels WHERE source_id=$1 AND active AND provider=ANY($2::text[])", source, providers)
	if e != nil {
		return nil, e
	}
	defer mapped.Close()
	for mapped.Next() {
		var site string
		if e = mapped.Scan(&site); e != nil {
			return nil, e
		}
		sites[site] = true
	}
	return sites, mapped.Err()
}

// recordExporterState advances gap_after_ms on every new exporter epoch,
// even during an overlapping rollout. Accept that boundary only if an older
// producer covers the lookback, both were receiving during the handoff and
// no relevant producer reports dropped or pending events. This exception
// applies only to the forecast checkpoint, never to 503 alerts.
func (s *Service) forecastTrafficIssue(ctx context.Context, source string, now int64) string {
	if s.engine == nil || s.engine.DB == nil {
		return "采集待核实"
	}
	start := (now - 480) * 1000
	heartbeat := (now - 90) * 1000
	var covered, failed bool
	err := s.engine.DB.QueryRowContext(ctx, `SELECT
 s.last_received_ms>=? AND greatest(s.first_received_ms,evicted_before_ms)<=? AND
 (s.gap_after_ms<=? OR (
  EXISTS (SELECT 1 FROM ingest_producers p WHERE p.source_id=s.source_id
   AND p.first_received_ms=s.gap_after_ms AND p.last_received_ms>=?)
  AND EXISTS (SELECT 1 FROM ingest_producers p WHERE p.source_id=s.source_id
   AND p.first_received_ms<=? AND p.last_received_ms>s.gap_after_ms)
  AND NOT EXISTS (SELECT 1 FROM ingest_producers p WHERE p.source_id=s.source_id
   AND p.last_received_ms>=? AND (p.dropped>0 OR p.pending>0))
 )),
 EXISTS(SELECT 1 FROM facts WHERE source_id=s.source_id AND at_ms>=? AND at_ms<? AND kind='request' AND status=503)
 FROM ingest_sources s CROSS JOIN storage_state WHERE s.source_id=? AND singleton`,
		heartbeat, start, start, heartbeat, start, start, start, now*1000, source).Scan(&covered, &failed)
	if err != nil {
		return "采集待核实"
	}
	if failed {
		return "出现最终 503"
	}
	if !covered {
		return "采集待核实"
	}
	return ""
}

func (s *Service) capturePoint(ctx context.Context, c noticeConfig, now int64, routes forecastRoutes) error {
	wallets, e := s.noticeWallets(ctx, c.Owner)
	if e != nil {
		return e
	}
	balances := map[string]balancePoint{}
	for _, w := range wallets {
		if _, ok := c.Rules.Wallets[w.ID]; ok {
			b := balancePoint{Route: routes.Wallet[w.ID]}
			if w.Fresh {
				b.Checked = w.Checked
				b.Balance = w.Balance
			}
			balances[w.ID] = b
		}
	}
	issue := s.forecastTrafficIssue(ctx, c.Rules.Source, now)
	if routes.Global == "" {
		issue = "路由待核实"
	}
	if issue == "" {
		offline, err := s.offlineSites(ctx, c.Rules.Source, now)
		if err != nil {
			return err
		}
		for _, w := range wallets {
			if _, ok := c.Rules.Wallets[w.ID]; ok && offline[w.site] {
				// Mark unavailable even if a cached balance is still fresh.
				v := balances[w.ID]
				v.Offline = true
				balances[w.ID] = v
			}
		}
	}
	_, e = s.control.db.ExecContext(ctx, `INSERT INTO console_notify_points(owner,slot,sampled,route,issue,balances)
 VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, c.Owner, now/300*300, now, routes.Global, issue, mustJSON(balances))
	return e
}

func (s *Service) shadows(ctx context.Context, c noticeConfig, now int64, routes forecastRoutes) error {
	if err := s.backfillUsage(ctx, c, now); err != nil {
		return err
	}
	data, err := s.forecastWallets(ctx, c, false)
	if err != nil || len(data) == 0 {
		return err
	}
	var plans []sleepPlan
	for _, h := range []int{1, 3, 6, 8, 12, 24} {
		history, err := s.trainingSet(ctx, c, h, routes, now)
		if err != nil {
			return err
		}
		p := sleepPlan{Hours: h, Created: now, routes: routes, Quantile: c.Rules.percentile()}
		for _, w := range data {
			if w.Rule.Hourly > 0 {
				continue
			}
			model := estimateSpend(w, c, h, now, history[w.ID])
			if model.Inputs[1] < 0 {
				continue
			}
			row := planRow{ID: w.ID, Checked: w.Checked, Model: model, Rate: model.Expected / float64(h)}
			if w.Fresh {
				row.Balance = w.Balance
			}
			p.Rows = append(p.Rows, row)
		}
		plans = append(plans, p)
	}
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, p := range plans {
		if err = saveTrial(ctx, tx, c, fmt.Sprintf("hour/%d/%d", now/3600, p.Hours), &plans[i], true, false); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Service) learnOwner(ctx context.Context, c noticeConfig, now int64) error {
	if c.Rules.Enabled && len(c.Rules.Wallets) > 0 {
		var seen, hour bool
		err := s.control.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_notify_points WHERE owner=$1 AND slot=$2),
   EXISTS(SELECT 1 FROM console_notify_forecasts WHERE owner=$1 AND id=$3)`, c.Owner, now/300*300, fmt.Sprintf("hour/%d/1", now/3600)).Scan(&seen, &hour)
		if err != nil {
			return err
		}
		if !seen || !hour {
			route := s.forecastRoute(ctx, c)
			if !seen {
				if err = s.capturePoint(ctx, c, now, route); err != nil {
					return err
				}
			}
			if !hour {
				if err = s.shadows(ctx, c, now, route); err != nil {
					return err
				}
			}
		}
	}
	for range 8 {
		more, err := s.reviewNext(ctx, c, now)
		if err != nil || !more {
			return err
		}
	}
	return nil
}

// Do not share job kinds with legacy notification workers during rollout.
// No Telegram polls, gateway mutations, payment calls or balance refreshes.
func (s *Service) learningLoop(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		work, cancel := context.WithTimeout(ctx, 50*time.Second)
		err := s.learningTick(work, time.Now().Unix())
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Printf("event=forecast_tick_failed class=%s", databaseErrorClass(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
func (s *Service) learningTick(ctx context.Context, now int64) error {
	rows, err := s.control.db.QueryContext(ctx, `SELECT owner FROM console_notify n WHERE rules->>'Enabled'='true'
 OR EXISTS(SELECT 1 FROM console_notify_forecasts f WHERE f.owner=n.owner AND f.review IS NULL AND f.ends<=$1) ORDER BY owner`, now)
	if err != nil {
		return err
	}
	var owners []string
	for rows.Next() {
		var owner string
		if err = rows.Scan(&owner); err != nil {
			rows.Close()
			return err
		}
		owners = append(owners, owner)
	}
	rows.Close()
	if rows.Err() != nil {
		return rows.Err()
	}
	for _, owner := range owners {
		c, e := s.noticeConfig(ctx, owner)
		if e == nil {
			e = s.learnOwner(ctx, c, now)
		}
		if e != nil {
			err = e
		}
	}
	return err
}
