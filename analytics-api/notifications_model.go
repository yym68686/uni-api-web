package main

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"time"
)

// Feature values are total native credits over the requested horizon.
// A negative value denotes an unavailable complete window. Zero is a sample.
type predictors [5]float64
type estimate struct {
	Inputs                                predictors
	Baseline, Challenger, Expected, Upper float64
	Count                                 int
	Learned, Calibrated, Extreme          bool
	Curve                                 []float64 `json:"-"`
}
type forecastScore struct {
	Route, Profile                                string
	Saved                                         *float64 `json:",omitempty"`
	Discounted                                    bool     `json:"-"`
	Inputs                                        predictors
	Baseline, Challenger, Expected, Upper, Actual float64
	Start                                         int64
}

// One changed-route window supplies a quarter of a comparable observation.
// The discount also applies to promotion thresholds and tail calibration.
func (s forecastScore) weight() float64 {
	if s.Discounted {
		return .25
	}
	return 1
}

type weightedError struct{ value, weight float64 }

func errorQuantile(errors []weightedError, n float64, q int) float64 {
	sort.Slice(errors, func(i, j int) bool { return errors[i].value < errors[j].value })
	target := min(n, math.Ceil(float64(q)*(n+1)/100))
	for _, e := range errors {
		target -= e.weight
		if target <= 0 {
			return e.value
		}
	}
	return errors[len(errors)-1].value
}

func (r noticeRules) percentile() int {
	if r.Quantile == 90 || r.Quantile == 99 {
		return r.Quantile
	}
	return 95
}

// A full prior hour is required, as in walletForecast. Never turn missing
// quarters into zero consumption. All lookbacks end before the prediction.
func features(b map[int64]float64, end int64, hours int, loc *time.Location) (predictors, []float64) {
	out := predictors{-1, -1, -1, -1, -1}
	if _, ok := b[end-900]; !ok {
		end -= 900
	}
	n := hours * 4
	for i, k := range []int{1, 4, 12, 96} {
		sum := 0.
		for j := 1; j <= k; j++ {
			v, ok := b[end-int64(j)*900]
			if !ok {
				sum = -1
				break
			}
			sum += v
		}
		if sum >= 0 {
			out[i] = sum * float64(n) / float64(k)
		}
	}
	t := time.Unix(end, 0).In(loc)
	weekend := func(d time.Time) bool { return d.Weekday() == time.Saturday || d.Weekday() == time.Sunday }
	profile := make([]float64, n)
	days := 0
	for d := 1; d < 28; d++ {
		ref := t.AddDate(0, 0, -d)
		if weekend(ref) != weekend(t) || ref.Unix()+int64(n)*900 > end {
			continue
		}
		row := make([]float64, n)
		complete := true
		for i := range n {
			v, ok := b[ref.Unix()+int64(i)*900]
			if !ok {
				complete = false
				break
			}
			row[i] = v
		}
		if complete {
			days++
			for i, v := range row {
				profile[i] += v
			}
		}
	}
	if days >= 4 {
		out[4] = 0
		for i := range profile {
			profile[i] /= float64(days)
			out[4] += profile[i]
		}
	}
	return out, profile
}

// Learn on rolling, out-of-sample forecasts. Select non-overlapping windows
// backwards so repeated /sleep commands cannot overwhelm the recent history.
func (s *Service) trainingSet(ctx context.Context, c noticeConfig, h int, routes forecastRoutes, now int64) (map[string][]forecastScore, error) {
	return s.readScores(ctx, c, h, routes, now, false)
}

// The panel can also show verified pre-upgrade windows that cannot be
// attributed to the current wallet route. Deduplicate them separately, so
// no reference window can replace a training observation or fund a plan.
func (s *Service) readScores(ctx context.Context, c noticeConfig, h int, routes forecastRoutes, now int64, legacy bool) (map[string][]forecastScore, error) {
	history := map[string][]forecastScore{}
	if (!legacy && routes.Global == "") || len(c.Rules.Wallets) == 0 {
		return history, nil
	}
	rows, err := s.control.db.QueryContext(ctx, `SELECT wallet,started,route,score FROM console_notify_scores
 WHERE owner=$1 AND hours=$2 AND wallet=ANY($3::text[]) AND started BETWEEN $4 AND $5
 AND CASE WHEN $8::boolean THEN
   route<>$7 AND coalesce(score->>'Route','')='' AND coalesce(score->>'Profile',$6)=$6
 ELSE (score->>'Profile'=$6 OR (NOT (score ? 'Profile') AND route=$7)) END
 ORDER BY wallet,started DESC`, c.Owner, h, walletKeys(c.Rules), now-56*86400, now-int64(h)*3600, c.spendProfile(), routes.Global, legacy)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var wallet, global string
		var raw []byte
		var at int64
		if err := rows.Scan(&wallet, &at, &global, &raw); err != nil {
			return nil, err
		}
		prev := history[wallet]
		if len(prev) >= 160 || len(prev) > 0 && at+int64(h)*3600 > prev[len(prev)-1].Start {
			continue
		}
		var v forecastScore
		if err = json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		if current := routes.Wallet[wallet]; current != "" && v.Route != "" {
			v.Discounted = current != v.Route
		} else if !legacy && global != routes.Global {
			// Legacy rows cannot prove which wallet was affected.
			continue
		}
		v.Start = at
		history[wallet] = append(prev, v)
	}
	return history, rows.Err()
}

func estimateSpend(w forecastWallet, c noticeConfig, h int, now int64, prior []forecastScore) estimate {
	if w.Rule.Hourly > 0 || w.samples == nil {
		v := w.Rate * float64(h)
		return estimate{Baseline: v, Expected: v, Upper: v * (1 + c.Rules.Margin/100)}
	}
	c.Rules.Hours = h
	end := now / 900 * 900
	rate, _ := walletForecast(w.samples, end, c)
	loc := c.local(time.Unix(now, 0)).Location()
	inputs, profile := features(w.samples, end, h, loc)
	v := estimate{Inputs: inputs, Baseline: rate * float64(h), Count: len(prior)}
	if inputs[1] < 0 {
		return v
	}
	// Recent windows and similar times of day receive more weight. Use a
	// bounded symmetric error so a single surge cannot silence a predictor.
	weights := predictors{.05, .25, .20, .15, .35}
	var losses, seen predictors
	var biasDen, biasNum, baselineLoss, trialLoss float64
	var effective, tailCount float64
	current, currentTail := false, false
	var errors []weightedError
	for _, sample := range prior {
		effective += sample.weight()
		current = current || !sample.Discounted
		weight := sample.weight() * math.Exp2(-float64(now-sample.Start)/(14*86400))
		diff := absHour(time.Unix(now, 0).In(loc).Hour() - time.Unix(sample.Start, 0).In(loc).Hour())
		if diff <= 2 {
			weight *= 2
		}
		for i, x := range sample.Inputs {
			if x < 0 {
				continue
			}
			seen[i] += weight
			losses[i] += weight * math.Abs(x-sample.Actual) / max(.01, x+sample.Actual)
		}
		loss := func(x float64) float64 { return math.Abs(sample.Actual-x) + max(0, sample.Actual-x) }
		baselineLoss += weight * loss(sample.Baseline)
		trialLoss += weight * loss(sample.Challenger)
		biasNum += weight * sample.Actual
		biasDen += weight * sample.Expected
		if sample.Expected > 0 {
			currentTail = currentTail || !sample.Discounted
			tailCount += sample.weight()
			errors = append(errors, weightedError{(sample.Actual - sample.Expected) / sample.Expected, sample.weight()})
		}
	}
	total, average := 0., 0.
	for i, x := range inputs {
		if x < 0 {
			continue
		}
		weights[i] *= math.Exp(-4 * (losses[i] + .5) / (seen[i] + 2))
		average += weights[i] * x
		total += weights[i]
	}
	average /= total
	if biasDen > 0 {
		average *= 1 + min(1., effective/12)*max(-.25, min(.50, biasNum/biasDen-1))
	}
	v.Challenger = average
	v.Expected = v.Baseline
	// Until the challenger beats the existing rule on mature windows it
	// runs only in shadow. Restrict how quickly normal funding can decrease.
	if current && effective >= 8 && trialLoss < baselineLoss && v.Baseline > 0 {
		v.Learned = true
		v.Expected = max(.55*v.Baseline, average)
	}
	buffer := c.Rules.Margin / 100
	q := c.Rules.percentile()
	if currentTail && tailCount >= float64(max(20, 100/(100-q))) {
		tail := errorQuantile(errors, tailCount, q)
		// Shrink toward the configured buffer when observations are scarce.
		mix := min(1., tailCount/float64(max(40, 200/(100-q))))
		buffer = max(.03, buffer*(1-mix)+max(0., tail)*mix)
		if buffer > 2 {
			v.Extreme = true
		}
		buffer = min(buffer, 2.)
		v.Calibrated = true
	}
	v.Upper = v.Expected * (1 + buffer)
	if v.Learned && inputs[4] > 0 {
		fraction := weights[4] / total
		for i, x := range profile {
			profile[i] = v.Expected * ((1-fraction)/float64(len(profile)) + fraction*x/inputs[4])
		}
		v.Curve = profile
	}
	return v
}

func absHour(d int) int {
	if d < 0 {
		d = -d
	}
	return min(d, 24-d)
}

func (v estimate) remaining(balance, rate float64) float64 {
	if balance <= 0 {
		return 0
	}
	if rate <= 0 {
		return math.Inf(1)
	}
	if len(v.Curve) > 0 && v.Expected > 0 && balance <= v.Expected {
		left := balance
		for i, x := range v.Curve {
			if x > 0 && left <= x {
				return (float64(i) + left/x) / 4
			}
			left -= x
		}
	}
	return balance / rate
}
