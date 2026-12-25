package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
)

type learningReport struct {
	Hours          int
	Sampled        int64
	Enabled, Stale bool
	Rows           []learningRow
}
type legacyMetrics struct {
	Samples, Under int
	Error, MAE     *float64
}
type learningRow struct {
	Legacy                                          *legacyMetrics `json:",omitempty"`
	ID, Name                                        string
	Samples, Discounted, Under, OverBuffer, Settled int
	Effective                                       float64
	Latest                                          int64
	MAE, Error, BaselineError, Factor, Saved        *float64
	Manual, Learned, Calibrated                     bool
}

func learningMetrics(w forecastWallet, model estimate, samples []forecastScore) learningRow {
	row := learningRow{ID: w.ID, Name: w.Name, Manual: w.Rule.Hourly > 0, Learned: model.Learned, Calibrated: model.Calibrated}
	if !row.Manual && model.Baseline > 0 && model.Inputs[1] >= 0 {
		factor := model.Expected / model.Baseline
		row.Factor = &factor
	}
	// Compare both predictions on exactly the same independent windows.
	// Report empirical errors without hiding misses behind training weights.
	var actual, absolute, baseline float64
	for _, sample := range samples {
		row.Latest = max(row.Latest, sample.Start)
		row.Samples++
		row.Effective += sample.weight()
		if sample.Discounted {
			row.Discounted++
		}
		actual += sample.Actual
		absolute += math.Abs(sample.Actual - sample.Expected)
		baseline += math.Abs(sample.Actual - sample.Baseline)
		if sample.Actual > sample.Expected+1e-7 {
			row.Under++
		}
		if sample.Actual > max(sample.Expected, sample.Upper)+1e-7 {
			row.OverBuffer++
		}
	}
	if row.Samples > 0 {
		mae := absolute / float64(row.Samples)
		row.MAE = &mae
	}
	if actual > 0 {
		current, original := 100*absolute/actual, 100*baseline/actual
		row.Error = &current
		row.BaselineError = &original
	}
	return row
}

// Compare real plans independently. An overlapping hourly shadow must not
// hide an executed recommendation or cause a deposit to be counted twice.
func (s *Service) settledSavings(ctx context.Context, c noticeConfig, h int, now int64, report *learningReport) error {
	rows, err := s.control.db.QueryContext(ctx, `SELECT wallet,started,(score->>'Saved')::double precision FROM console_notify_scores
 WHERE owner=$1 AND hours=$2 AND wallet=ANY($3::text[]) AND started BETWEEN $4 AND $5
 AND score->>'Profile'=$6 AND score ? 'Saved' ORDER BY wallet,started DESC`, c.Owner, h, walletKeys(c.Rules), now-56*86400, now-int64(h)*3600, c.spendProfile())
	if err != nil {
		return err
	}
	defer rows.Close()
	index := map[string]*learningRow{}
	for i := range report.Rows {
		index[report.Rows[i].ID] = &report.Rows[i]
	}
	last := map[string]int64{}
	for rows.Next() {
		var id string
		var at int64
		var saved float64
		if err = rows.Scan(&id, &at, &saved); err != nil {
			return err
		}
		w := index[id]
		if w == nil || last[id] != 0 && at+int64(h)*3600 > last[id] {
			continue
		}
		if w.Saved == nil {
			w.Saved = new(float64)
		}
		*w.Saved += saved
		w.Settled++
		last[id] = at
	}
	return rows.Err()
}

// Read-only: use the most recent checkpoint and the same learning path as
// /sleep. Opening this view must never trigger a gateway scan or a refresh.
func (s *Service) learningReport(ctx context.Context, c noticeConfig, h int, now int64) (learningReport, error) {
	report := learningReport{Hours: h, Enabled: c.Rules.Enabled, Rows: []learningRow{}}
	if len(c.Rules.Wallets) == 0 {
		return report, nil
	}
	var routes forecastRoutes
	var raw []byte
	err := s.control.db.QueryRowContext(ctx, `SELECT sampled,route,balances FROM console_notify_points WHERE owner=$1 AND route<>'' ORDER BY slot DESC LIMIT 1`, c.Owner).Scan(&report.Sampled, &routes.Global, &raw)
	if err != nil && err != sql.ErrNoRows {
		return report, err
	}
	if err == nil {
		var points map[string]balancePoint
		if err = json.Unmarshal(raw, &points); err != nil {
			return report, err
		}
		routes.Wallet = map[string]string{}
		for id, b := range points {
			routes.Wallet[id] = b.Route
		}
	}
	report.Stale = report.Sampled == 0 || now-report.Sampled > 900
	c.Rules.Hours = h
	data, err := s.forecastWallets(ctx, c, false)
	if err != nil {
		return report, err
	}
	history, err := s.trainingSet(ctx, c, h, routes, now)
	if err != nil {
		return report, err
	}
	legacy, err := s.readScores(ctx, c, h, routes, now, true)
	if err != nil {
		return report, err
	}
	for _, w := range data {
		samples := history[w.ID]
		var model estimate
		if !report.Stale {
			model = estimateSpend(w, c, h, now, samples)
		}
		row := learningMetrics(w, model, samples)
		if len(legacy[w.ID]) > 0 {
			prior := learningMetrics(w, estimate{}, legacy[w.ID])
			row.Legacy = &legacyMetrics{Samples: prior.Samples, Under: prior.Under, Error: prior.Error, MAE: prior.MAE}
		}
		report.Rows = append(report.Rows, row)
	}
	err = s.settledSavings(ctx, c, h, now, &report)
	return report, err
}
