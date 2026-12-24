package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

type QueryFilter struct {
	GroupBindings                                                            string
	SourceIDs                                                                []string
	Range, Model, UpstreamModel, Provider, Endpoint, Stream, KeyID, SourceID string
	Timeseries                                                               bool
	To                                                                       int64
}

// Keep usage together so request and attempt rollups can never be added
// together when combining their independent counters and timings.
type usageSummary struct {
	Input             int64   `json:"input_tokens"`
	Output            int64   `json:"output_tokens"`
	CacheRead         int64   `json:"cache_read_tokens"`
	CacheWrite        int64   `json:"cache_write_tokens"`
	CacheWrite1h      int64   `json:"cache_write_1h_tokens"`
	UsageSamples      int64   `json:"usage_samples"`
	CacheSamples      int64   `json:"cache_samples"`
	KnownRevenueUSD   float64 `json:"known_revenue_usd"`
	KnownEstimatedUSD float64 `json:"known_estimated_usd"`
	PricedSamples     int64   `json:"priced_samples"`
	ActualUSD         float64 `json:"actual_cost_usd"`
	ActualSamples     int64   `json:"actual_cost_samples"`
}

func (s *usageSummary) merge(x usageSummary) {
	s.Input += x.Input
	s.Output += x.Output
	s.CacheRead += x.CacheRead
	s.CacheWrite += x.CacheWrite
	s.CacheWrite1h += x.CacheWrite1h
	s.UsageSamples += x.UsageSamples
	s.CacheSamples += x.CacheSamples
	s.KnownEstimatedUSD += x.KnownEstimatedUSD
	s.KnownRevenueUSD += x.KnownRevenueUSD
	s.PricedSamples += x.PricedSamples
	s.ActualUSD += x.ActualUSD
	s.ActualSamples += x.ActualSamples
}

type Summary struct {
	Passive        passiveStats     `json:"passive,omitempty"`
	StreamGaps     streamGapStats   `json:"stream_gaps"`
	TokenVerified  int64            `json:"token_verified_count"`
	TokenAbnormal  int64            `json:"token_abnormal_count"`
	TokenRatioSum  float64          `json:"-"`
	FailureReasons map[string]int64 `json:"failure_reasons"`
	Attempts       int64            `json:"attempts"`
	Requests       int64            `json:"requests"`
	Success        int64            `json:"success"`
	Failed         int64            `json:"failed"`
	Cancelled      int64            `json:"cancelled"`
	Skipped        int64            `json:"skipped"`
	usageSummary
	FirstBins                 []int64  `json:"-"`
	DispatchBins              []int64  `json:"-"`
	FirstCount, DispatchCount int64    `json:"-"`
	FirstSum, DispatchSum     float64  `json:"-"`
	LastMS                    int64    `json:"-"`
	LastFirst, LastDispatch   *float64 `json:"-"`
	CreatedBins, TextBins     []int64  `json:"-"`
	CreatedCount, TextCount   int64    `json:"-"`
	CreatedSum, TextSum       float64  `json:"-"`
	LastCreated, LastText     *float64 `json:"-"`
	LastCreatedMS, LastTextMS int64    `json:"-"`

	SuccessCreated, FailedCreated, SuccessText, SuccessDuration timingSamples `json:"-"`
}

// The rollup rows already retain kind and normalized outcome. Partition the
// existing histograms at read time, without a fact scan, migration or backfill.
type timingSamples struct {
	bins   []int64
	n      int64
	sum    float64
	last   *float64
	lastAt int64
}

func (s *timingSamples) merge(other timingSamples) {
	if other.n == 0 {
		return
	}
	if s.bins == nil {
		s.bins = make([]int64, len(histogramBounds))
	}
	for i, n := range other.bins {
		s.bins[i] += n
	}
	s.n += other.n
	s.sum += other.sum
	if other.last != nil && (s.last == nil || other.lastAt > s.lastAt || (other.lastAt == s.lastAt && *other.last > *s.last)) {
		s.last, s.lastAt = other.last, other.lastAt
	}
}

func (s timingSamples) distribution() map[string]any {
	return distribution(s.bins, s.n, s.sum, s.last)
}

const successfulAttemptSQL = "kind='attempt' AND outcome IN ('success','completed')"

func (s *Summary) merge(x Summary) {
	s.TokenVerified += x.TokenVerified
	s.TokenAbnormal += x.TokenAbnormal
	s.TokenRatioSum += x.TokenRatioSum
	s.StreamGaps.merge(x.StreamGaps)
	s.Passive.merge(x.Passive)
	if len(x.FailureReasons) > 0 && s.FailureReasons == nil {
		s.FailureReasons = map[string]int64{}
	}
	for reason, n := range x.FailureReasons {
		s.FailureReasons[reason] += n
	}
	s.Attempts += x.Attempts
	s.Requests += x.Requests
	s.Success += x.Success
	s.Failed += x.Failed
	s.Cancelled += x.Cancelled
	s.Skipped += x.Skipped
	s.usageSummary.merge(x.usageSummary)
	s.FirstCount += x.FirstCount
	s.DispatchCount += x.DispatchCount
	s.FirstSum += x.FirstSum
	s.DispatchSum += x.DispatchSum
	s.CreatedCount += x.CreatedCount
	s.TextCount += x.TextCount
	s.CreatedSum += x.CreatedSum
	s.TextSum += x.TextSum
	mergeBins := func(dst *[]int64, src []int64) {
		if len(*dst) == 0 {
			*dst = make([]int64, len(histogramBounds))
		}
		for i, v := range src {
			if i < len(*dst) {
				(*dst)[i] += v
			}
		}
	}
	mergeBins(&s.FirstBins, x.FirstBins)
	mergeBins(&s.DispatchBins, x.DispatchBins)
	mergeBins(&s.CreatedBins, x.CreatedBins)
	mergeBins(&s.TextBins, x.TextBins)
	s.SuccessCreated.merge(x.SuccessCreated)
	s.FailedCreated.merge(x.FailedCreated)
	s.SuccessText.merge(x.SuccessText)
	s.SuccessDuration.merge(x.SuccessDuration)
	if x.LastCreated != nil && x.LastCreatedMS > s.LastCreatedMS {
		s.LastCreated = x.LastCreated
		s.LastCreatedMS = x.LastCreatedMS
	}
	if x.LastText != nil && x.LastTextMS > s.LastTextMS {
		s.LastText = x.LastText
		s.LastTextMS = x.LastTextMS
	}
	if x.LastMS > s.LastMS {
		s.LastMS = x.LastMS
		s.LastFirst = x.LastFirst
		s.LastDispatch = x.LastDispatch
	}
}
func quantile(bins []int64, n int64, q float64) any {
	if n == 0 {
		return nil
	}
	target := int64(math.Ceil(float64(n) * q))
	var sum int64
	for i, v := range bins {
		sum += v
		if sum >= target {
			if i >= len(histogramBounds) || math.IsInf(histogramBounds[i], 1) {
				return nil
			}
			return histogramBounds[i]
		}
	}
	return nil
}
func distribution(bins []int64, n int64, sum float64, last *float64) map[string]any {
	var mean any
	if n > 0 {
		mean = sum / float64(n)
	}
	return map[string]any{"sample_count": n, "mean_ms": mean, "p50_ms": quantile(bins, n, .5), "p95_ms": quantile(bins, n, .95), "last_ms": last}
}
func (s Summary) JSON() map[string]any {
	raw, _ := json.Marshal(s)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	den := s.Success + s.Failed
	var rate, cache, estimate any
	if den > 0 {
		rate = float64(s.Success) / float64(den)
	}
	if s.CacheSamples > 0 && s.Input > 0 {
		cache = float64(s.CacheRead) / float64(s.Input)
	}
	if s.PricedSamples > 0 {
		estimate = s.KnownEstimatedUSD
	}
	out["started"] = s.Attempts
	var tokenRatio any
	if s.TokenAbnormal > 0 {
		tokenRatio = s.TokenRatioSum / float64(s.TokenAbnormal)
	}
	out["token_abnormal_mean_ratio"] = tokenRatio
	out["success_rate_denominator"] = den
	out["success_rate"] = rate
	out["cache_rate"] = cache
	out["estimated_cost_usd"] = estimate
	out["estimated_revenue_usd"] = nil
	if s.Requests > 0 && s.PricedSamples > 0 && s.PricedSamples == s.UsageSamples && s.UsageSamples <= s.Requests {
		out["estimated_revenue_usd"] = s.KnownRevenueUSD
	}
	out["cost_basis"] = "current_model_prices"
	out["first_output"] = distribution(s.FirstBins, s.FirstCount, s.FirstSum, s.LastFirst)
	out["response_created"] = distribution(s.CreatedBins, s.CreatedCount, s.CreatedSum, s.LastCreated)
	out["successful_response_created"] = s.SuccessCreated.distribution()
	out["failed_response_created"] = s.FailedCreated.distribution()
	out["first_text"] = distribution(s.TextBins, s.TextCount, s.TextSum, s.LastText)
	out["successful_first_text"] = s.SuccessText.distribution()
	out["request_to_dispatch"] = distribution(s.DispatchBins, s.DispatchCount, s.DispatchSum, s.LastDispatch)
	out["duration"] = s.SuccessDuration.distribution()
	out["last_success_at"] = nil
	out["inflight"] = nil
	out["client_cancelled"] = s.Cancelled
	out["hedge_cancelled"] = 0
	return out
}

type AnalyticChannel struct {
	SourceID      string           `json:"source_id,omitempty"`
	Provider      string           `json:"provider"`
	Model         string           `json:"model"`
	UpstreamModel string           `json:"upstream_model"`
	Endpoint      string           `json:"endpoint"`
	Stream        *bool            `json:"stream"`
	Stats         map[string]any   `json:"stats"`
	Points        []map[string]any `json:"points,omitempty"`
}
type SourceFreshness struct {
	SourceID     string `json:"source_id"`
	LatestFactAt int64  `json:"latest_fact_at"`
}

type QueryResult struct {
	SourceFreshness   []SourceFreshness  `json:"source_freshness"`
	Import            map[string]any     `json:"import"`
	Coverage          string             `json:"coverage"`
	Dropped           int64              `json:"dropped"`
	From              int64              `json:"from"`
	To                int64              `json:"to"`
	Range             string             `json:"range"`
	Timezone          string             `json:"timezone"`
	Data              []AnalyticChannel  `json:"data"`
	Total             map[string]any     `json:"total"`
	Models            []map[string]any   `json:"models"`
	CollectedFrom     *int64             `json:"collection_started_at"`
	GeneratedAt       int64              `json:"generated_at"`
	Revision          uint64             `json:"revision"`
	DurationMS        float64            `json:"query_ms"`
	BucketSeconds     int64              `json:"bucket_seconds,omitempty"`
	ChannelSpend      *[]attributedSpend `json:"channel_spend,omitempty"`
	ChannelSpendError string             `json:"channel_spend_error,omitempty"`
}

// Each disjoint level/window branch is a separate Append input. A single OR
// makes PostgreSQL plan and visit irrelevant level partitions for every hour.
// Boundaries are server-derived int64 literals; all client filters stay bound.
func rollupReadSQL(where []string) string {
	if len(where) > 0 && strings.HasPrefix(where[0], "((") && strings.HasSuffix(where[0], "))") {
		parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(where[0], "(("), "))"), ") OR (")
		for i, p := range parts {
			parts[i] = "SELECT * FROM rollups WHERE " + p
		}
		filters := "true"
		if len(where) > 1 {
			filters = strings.Join(where[1:], " AND ")
		}
		return "(" + strings.Join(parts, " UNION ALL ") + ") AS rollups WHERE " + filters
	}
	return "rollups WHERE " + strings.Join(where, " AND ")
}

// Use non-overlapping day/hour/minute buckets for sliding historical windows.
func (e *Engine) rollupWindow(f QueryFilter) (time.Time, int64, []string, []any, error) {
	now := time.Now().UTC()
	if f.To > 0 {
		now = time.Unix(f.To, 0).UTC()
	}
	start, err := rangeStart(f.Range, now, e.Location)
	if err != nil {
		return time.Time{}, 0, nil, nil, err
	}
	startMS := start.UnixMilli() / 60000 * 60000
	lo := (startMS + 3599999) / 3600000 * 3600000
	hi := now.UnixMilli() / 3600000 * 3600000
	parts := []string{}
	add := func(level string, from, to int64) {
		if from < to {
			parts = append(parts, fmt.Sprintf("level='%s' AND period_ms>=%d AND period_ms<%d", level, from, to))
		}
	}
	localStart, localEnd := start.In(e.Location), now.In(e.Location)
	first := time.Date(localStart.Year(), localStart.Month(), localStart.Day(), 0, 0, 0, 0, e.Location)
	if first.UnixMilli() < startMS {
		first = first.AddDate(0, 0, 1)
	}
	last := time.Date(localEnd.Year(), localEnd.Month(), localEnd.Day(), 0, 0, 0, 0, e.Location)
	if first.Before(last) && first.UnixMilli()%3600000 == 0 && last.UnixMilli()%3600000 == 0 {
		add("minute", startMS, lo)
		add("hour", lo, first.UnixMilli())
		add("day", first.UnixMilli(), last.UnixMilli())
		add("hour", last.UnixMilli(), hi)
		add("minute", hi, now.UnixMilli()+1)
	} else if hi >= lo {
		add("minute", startMS, lo)
		add("hour", lo, hi)
		add("minute", hi, now.UnixMilli()+1)
	} else {
		add("minute", startMS, now.UnixMilli()+1)
	}
	if len(parts) == 0 {
		return now, startMS, []string{"false"}, nil, nil
	}
	return now, startMS, []string{"((" + strings.Join(parts, ") OR (") + "))"}, nil, nil
}

// Rollups store public model names. Match each alias only for its bound Key
// and merge the original histograms before computing group percentiles.
func (f QueryFilter) modelScope(where []string, args []any) ([]string, []any) {
	if f.GroupBindings != "" {
		var pairs [][2]string
		if f.SourceID == "" || f.SourceID == "all" || f.Model == "" || json.Unmarshal([]byte(f.GroupBindings), &pairs) != nil || len(pairs) == 0 {
			return append(where, "false"), args
		}
		return append(where, "(key_id,model) IN (SELECT pair->>0,pair->>1 FROM jsonb_array_elements(?::jsonb) AS pair)"), append(args, mustJSON(pairs))
	}
	if f.Model != "" && f.Model != "all" {
		return append(where, "model=?"), append(args, f.Model)
	}
	return where, args
}

func (e *Engine) Query(ctx context.Context, f QueryFilter) (queryResult QueryResult, queryErr error) {
	if err := e.usageProjectionReady(ctx); err != nil {
		return QueryResult{}, err
	}
	release, err := e.acquireAnalytical(ctx, "analytics_query")
	if err != nil {
		return QueryResult{}, err
	}
	defer release()
	operation := e.observeRequestOperation(ctx, "analytics_query")
	defer func() { operation.finish(queryErr) }()
	view, closeSnapshot, err := e.readSnapshot(ctx)
	if err != nil {
		return QueryResult{}, err
	}
	defer closeSnapshot()
	e = view
	began := time.Now()
	now, startMS, where, args, err := e.rollupWindow(f)
	if err != nil {
		return QueryResult{}, err
	}
	where, args = f.modelScope(where, args)
	for _, entry := range [][2]string{{"provider", f.Provider}, {"upstream_model", f.UpstreamModel}, {"endpoint", f.Endpoint}, {"key_id", f.KeyID}} {
		if entry[1] != "" && entry[1] != "all" {
			where = append(where, entry[0]+"=?")
			args = append(args, entry[1])
		}
	}
	if f.Stream == "true" || f.Stream == "false" {
		where = append(where, "stream=?")
		args = append(args, f.Stream == "true")
	}
	where, args = sourceWhere(where, args, f)
	operation.stage("price_read")
	book, err := e.priceBook(ctx, f)
	if err != nil {
		return QueryResult{}, err
	}
	// Keep the original aggregate cardinality for installations without overrides.
	keyColumn, keyGroup := "''::text", ""
	splitKeys := len(book.byKey) > 0
	if splitKeys {
		keyColumn, keyGroup = "key_id", ",key_id"
	}
	q := `SELECT ` + keyColumn + ` AS price_key,source_id,kind,provider,model,upstream_model,endpoint,stream,outcome,sum(n)::BIGINT,sum(input_tokens)::BIGINT,sum(output_tokens)::BIGINT,sum(cache_read_tokens)::BIGINT,sum(cache_write_tokens)::BIGINT,sum(cache_write_1h_tokens)::BIGINT,sum(usage_samples)::BIGINT,sum(cache_samples)::BIGINT,sum(actual_cost_usd),sum(actual_cost_samples)::BIGINT,to_json(` + mergeHistogramSQL("first_bins") + `),to_json(` + mergeHistogramSQL("dispatch_bins") + `),sum(first_count)::BIGINT,sum(dispatch_count)::BIGINT,sum(first_sum),sum(dispatch_sum),max(last_ms),(max(ARRAY[last_first_ms::DOUBLE PRECISION,last_first]) FILTER(WHERE last_first IS NOT NULL AND last_first_ms IS NOT NULL))[2],(max(ARRAY[last_dispatch_ms::DOUBLE PRECISION,last_dispatch]) FILTER(WHERE last_dispatch IS NOT NULL AND last_dispatch_ms IS NOT NULL))[2],to_json(` + mergeHistogramSQL("created_bins") + `),coalesce(sum(created_count),0)::BIGINT,coalesce(sum(created_sum),0),(max(ARRAY[last_created_ms::DOUBLE PRECISION,last_created]) FILTER(WHERE last_created IS NOT NULL AND last_created_ms IS NOT NULL))[2],to_json(` + mergeHistogramSQL("text_bins") + `),coalesce(sum(text_count),0)::BIGINT,coalesce(sum(text_sum),0),(max(ARRAY[last_text_ms::DOUBLE PRECISION,last_text]) FILTER(WHERE last_text IS NOT NULL AND last_text_ms IS NOT NULL))[2],coalesce(max(last_created_ms),0),coalesce(max(last_text_ms),0),coalesce(sum(duration_count),0)::BIGINT,coalesce(sum(duration_sum),0),to_json(` + mergeHistogramSQL("duration_bins") + `),(max(ARRAY[last_duration_ms::DOUBLE PRECISION,last_duration]) FILTER(WHERE last_duration IS NOT NULL AND last_duration_ms IS NOT NULL))[2],coalesce(max(last_duration_ms),0),coalesce(sum(token_ratio_sum),0),` + gapRollupAggregate + `,to_json(ARRAY[` + passiveRollupAggregate + `]) FROM ` + rollupReadSQL(where) + ` GROUP BY source_id,kind,provider,model,upstream_model,endpoint,stream,outcome` + keyGroup
	q, args, err = e.withLongContextUsage(ctx, q, args, where, startMS, now.UnixMilli(), book.tiers, splitKeys)
	if err != nil {
		return QueryResult{}, err
	}
	operation.stage("rollup_aggregate")
	rows, err := e.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return QueryResult{}, err
	}
	defer rows.Close()
	type channelSummary struct {
		sale         *float64
		mixed        bool
		pricingModel string
		Summary
		attemptUsage    usageSummary
		officialUSD     float64
		officialSamples int64
	}
	channels := map[string]*channelSummary{}
	identities := map[string][4]string{}
	models := map[string]*Summary{}
	var total Summary
	for rows.Next() {
		var priceKey, sourceID, kind, provider, model, upstream, endpoint, outcome string
		var stream bool
		var firstValue, dispatchValue, createdValue, textValue, durationValue any
		var n int64
		var tokenRatioSum float64
		var longInput, longOutput, longCacheRead, longCacheWrite, longCacheWrite1h int64
		var s Summary
		var duration timingSamples
		var receiptCounts []byte
		g := &s.StreamGaps
		if err = rows.Scan(&priceKey, &sourceID, &kind, &provider, &model, &upstream, &endpoint, &stream, &outcome, &n, &s.Input, &s.Output, &s.CacheRead, &s.CacheWrite, &s.CacheWrite1h, &s.UsageSamples, &s.CacheSamples, &s.ActualUSD, &s.ActualSamples, &firstValue, &dispatchValue, &s.FirstCount, &s.DispatchCount, &s.FirstSum, &s.DispatchSum, &s.LastMS, &s.LastFirst, &s.LastDispatch, &createdValue, &s.CreatedCount, &s.CreatedSum, &s.LastCreated, &textValue, &s.TextCount, &s.TextSum, &s.LastText, &s.LastCreatedMS, &s.LastTextMS, &duration.n, &duration.sum, &durationValue, &duration.last, &duration.lastAt, &tokenRatioSum, &g.Samples, &g.Transport30, &g.Transport60, &g.Transport120, &g.Output30, &g.Output60, &g.Output120, &g.MaxTransportMS, &g.MaxOutputMS, &receiptCounts, &longInput, &longOutput, &longCacheRead, &longCacheWrite, &longCacheWrite1h); err != nil {
			return QueryResult{}, err
		}
		displayModel := model
		if f.GroupBindings != "" {
			displayModel = f.Model
		}
		key := sourceID + "\x00" + provider + "\x00" + displayModel + "\x00" + upstream
		if channels[key] == nil {
			channels[key] = &channelSummary{}
			identities[key] = [4]string{sourceID, provider, displayModel, upstream}
		}
		channel := channels[key]
		if kind == "token_verification" {
			channel.TokenVerified += n
			if outcome == "abnormal" {
				channel.TokenAbnormal += n
				channel.TokenRatioSum += tokenRatioSum
			}
			continue
		}
		s.FirstBins = histogramValues(firstValue)
		s.DispatchBins = histogramValues(dispatchValue)
		s.CreatedBins = histogramValues(createdValue)
		s.TextBins = histogramValues(textValue)
		// Keep sale/profit estimates on the operator's price list. The cost
		// multiple always compares the same tokens with the verified catalog.
		amountAt := func(p Price) float64 {
			ordinary := max(0, s.Input-s.CacheRead-s.CacheWrite)
			write5 := max(0, s.CacheWrite-s.CacheWrite1h)
			writeCost := 0.0
			if p.chargesCacheWrite() {
				writeCost = float64(write5)*p.CacheWrite + float64(s.CacheWrite1h)*p.CacheWrite1h
			}
			// Disabled writes contribute no cost and are not charged again as
			// ordinary input. Token counts and cache-read charges are unchanged.
			amount := (float64(ordinary)*p.Input + float64(s.Output)*p.Output + float64(s.CacheRead)*p.CacheRead + writeCost) / 1e6
			if tier := p.promptPriceTier(); tier != nil {
				// Add only the premium: all base costs are already counted.
				longWriteCost := 0.0
				if p.chargesCacheWrite() {
					longWriteCost = float64(max(0, longCacheWrite-longCacheWrite1h))*p.CacheWrite + float64(longCacheWrite1h)*p.CacheWrite1h
				}
				amount += (float64(longInput)*p.Input*(tier.InputMultiplier-1) + float64(longOutput)*p.Output*(tier.OutputMultiplier-1) + (float64(longCacheRead)*p.CacheRead+longWriteCost)*(tier.CacheMultiplier-1)) / 1e6
			}
			return amount
		}
		pricingModel, p := lookupUsagePrice(book.prices(priceScope{sourceID, priceKey}), model, upstream)
		if p.Verified && s.UsageSamples > 0 {
			s.KnownEstimatedUSD = amountAt(p)
			s.PricedSamples = s.UsageSamples
		}
		if kind == "request" {
			s.Requests = n
			sale := p.salePercent()
			s.KnownRevenueUSD = s.KnownEstimatedUSD * sale / 100
			if channel.sale == nil {
				channel.sale = &sale
				channel.pricingModel = pricingModel
			} else {
				if *channel.sale != sale {
					channel.mixed = true
				}
				if channel.pricingModel != pricingModel {
					channel.pricingModel = "mixed"
				}
			}
			s.Success = 0
			s.Failed = 0
			switch outcome {
			case "success", "completed":
				s.Success = n
			default:
				s.Failed = n
			}
			// Attribute client usage to the winning channel, just as for model and grand totals.
			if _, p := lookupUsagePrice(officialPriceMap, model, upstream); p.Verified && s.UsageSamples > 0 {
				channel.officialUSD += amountAt(p)
				channel.officialSamples += s.UsageSamples
			}
			channel.Requests += n
			channel.usageSummary.merge(s.usageSummary)
			total.merge(s)
			if models[model] == nil {
				models[model] = &Summary{}
			}
			models[model].merge(s)
			continue
		}
		if kind == "attempt" {
			s.Passive = passiveValues(histogramValues(receiptCounts), outcome == "success" || outcome == "completed")
			channel.attemptUsage.merge(s.usageSummary)
			created := timingSamples{bins: s.CreatedBins, n: s.CreatedCount, sum: s.CreatedSum, last: s.LastCreated, lastAt: s.LastCreatedMS}
			switch outcome {
			case "success", "completed":
				s.Attempts = n
				s.Success = n
				s.SuccessCreated = created
				g.TransportSuccess120, g.OutputSuccess120 = g.Transport120, g.Output120
				s.SuccessText = timingSamples{bins: s.TextBins, n: s.TextCount, sum: s.TextSum, last: s.LastText, lastAt: s.LastTextMS}
				duration.bins = histogramValues(durationValue)
				s.SuccessDuration = duration
			case "skipped":
				s.Skipped = n
			case "cancelled", "client_cancelled", "hedge_cancelled":
				s.Attempts = n
				s.Cancelled = n
			default:
				s.Attempts = n
				s.Failed = n
				s.FailedCreated = created
				s.FailureReasons = map[string]int64{failureReasonKey(outcome): n}
			}
		}
		// Only the operational metrics of attempts and dispatches belong here.
		s.usageSummary = usageSummary{}
		channel.merge(s)
	}
	if err = rows.Err(); err != nil {
		return QueryResult{}, err
	}
	out := QueryResult{From: startMS / 1000, To: now.Unix(), Range: f.Range, Timezone: e.cfg.Timezone, Data: []AnalyticChannel{}, Models: []map[string]any{}, GeneratedAt: now.Unix(), Revision: e.Revision.Load()}
	keys := make([]string, 0, len(channels))
	for k := range channels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var attempts Summary
	for _, k := range keys {
		id := identities[k]
		var channelStream *bool
		if f.Stream == "true" || f.Stream == "false" {
			value := f.Stream == "true"
			channelStream = &value
		}
		endpoint := f.Endpoint
		if endpoint == "" {
			endpoint = "all"
		}
		channel := channels[k]
		// Keep attempt-only usage visible for diagnostics, never as a substitute
		// for missing usage on a request. Rollup order is immaterial.
		if channel.Requests == 0 {
			channel.usageSummary = channel.attemptUsage
		} else if channel.ActualSamples == 0 {
			// Some exporters only report upstream cost on the attempts.
			channel.ActualUSD, channel.ActualSamples = channel.attemptUsage.ActualUSD, channel.attemptUsage.ActualSamples
		}
		stats := channel.JSON()
		pricingModel, price := lookupUsagePrice(book.prices(priceScope{id[0], f.KeyID}), id[2], id[3])
		if channel.Requests > 0 && channel.officialSamples > 0 && channel.officialSamples == channel.UsageSamples && channel.UsageSamples <= channel.Requests {
			stats["official_cost_usd"] = channel.officialUSD
		}
		stats["pricing_model"] = pricingModel
		stats["sale_percent"] = price.salePercent()
		if channel.sale != nil {
			stats["pricing_model"] = channel.pricingModel
			stats["sale_percent"] = *channel.sale
			if channel.mixed {
				stats["mixed_sale_percent"] = true
				// A weighted equivalent keeps older consoles correct during rollout.
				if channel.KnownEstimatedUSD > 0 {
					stats["sale_percent"] = channel.KnownRevenueUSD / channel.KnownEstimatedUSD * 100
				} else {
					stats["sale_percent"] = float64(0)
				}
			}
		}
		out.Data = append(out.Data, AnalyticChannel{SourceID: id[0], Provider: id[1], Model: id[2], UpstreamModel: id[3], Endpoint: endpoint, Stream: channelStream, Stats: stats})
		attempts.merge(channel.Summary)
	}
	// Usage totals represent client requests; channel attempt totals separately
	// include failed/hedged upstream work. Never add the two usage populations.
	out.Total = total.JSON()
	out.Total["attempts"] = attempts.Attempts
	out.Total["attempt_success"] = attempts.Success
	out.Total["attempt_failed"] = attempts.Failed
	names := []string{}
	for m := range models {
		names = append(names, m)
	}
	sort.Strings(names)
	for _, m := range names {
		s := models[m].JSON()
		s["model"] = m
		out.Models = append(out.Models, s)
	}
	// Report actual retained event coverage independently of exporter health.
	// Expose actual event freshness separately, including when this window is empty.
	out.SourceFreshness = []SourceFreshness{}
	coverageWhere, coverageArgs := sourceWhere([]string{"true"}, nil, f)
	operation.stage("source_coverage")
	coverageRows, err := e.DB.QueryContext(ctx, "SELECT source_id,min(first_ms),max(last_ms) FROM fact_source_ranges WHERE "+strings.Join(coverageWhere, " AND ")+" GROUP BY source_id", coverageArgs...)
	if err != nil {
		return QueryResult{}, fmt.Errorf("read source coverage: %w", err)
	}
	for coverageRows.Next() {
		var source string
		var first, last int64
		if err = coverageRows.Scan(&source, &first, &last); err != nil {
			coverageRows.Close()
			return QueryResult{}, err
		}
		seconds := first / 1000
		if out.CollectedFrom == nil || seconds < *out.CollectedFrom {
			out.CollectedFrom = &seconds
		}
		out.SourceFreshness = append(out.SourceFreshness, SourceFreshness{SourceID: source, LatestFactAt: last / 1000})
	}
	err = coverageRows.Err()
	coverageRows.Close()
	if err != nil {
		return QueryResult{}, err
	}
	out.Coverage = "partial"
	if out.CollectedFrom != nil && *out.CollectedFrom <= out.From {
		out.Coverage = "available_history"
	}
	// A gap or FIFO boundary is part of the data contract, not a zero count.
	var gap, evicted int64
	if err = e.DB.QueryRowContext(ctx, "SELECT coalesce(max(gap_after_ms),0),coalesce(sum(dropped_events),0)::BIGINT FROM ingest_sources WHERE "+strings.Join(coverageWhere, " AND "), coverageArgs...).Scan(&gap, &out.Dropped); err != nil {
		return QueryResult{}, err
	}
	if err = e.DB.QueryRowContext(ctx, "SELECT evicted_before_ms FROM storage_state WHERE singleton").Scan(&evicted); err != nil {
		return QueryResult{}, err
	}
	if gap > startMS && gap <= now.UnixMilli() || evicted > startMS {
		out.Coverage = "partial"
	}
	if f.Timeseries {
		operation.stage("timeseries")
		if err := e.attachTimeseries(ctx, &out, f, startMS, now.UnixMilli()); err != nil {
			return QueryResult{}, err
		}
	}
	out.DurationMS = float64(time.Since(began).Microseconds()) / 1000
	return out, nil
}

// attachTimeseries uses daily rollups for complete days and minute rollups
// on the boundaries. Usage belongs to request facts, never retried attempts.
func (e *Engine) attachTimeseries(ctx context.Context, result *QueryResult, f QueryFilter, startMS, endMS int64) error {
	// Use observed coverage for an all-history window rather than empty years.
	chartStart := startMS
	if result.CollectedFrom != nil {
		chartStart = max(chartStart, *result.CollectedFrom*1000/60000*60000)
	}
	bucket := int64(60000)
	span := max(int64(1), endMS-chartStart)
	for _, size := range []int64{60000, 300000, 900000, 3600000, 21600000, 86400000, 604800000, 2592000000} {
		bucket = size
		if span/size <= 180 {
			break
		}
	}
	if span/bucket > 180 {
		bucket = ((span/180 + 86399999) / 86400000) * 86400000
	}
	result.BucketSeconds = bucket / 1000
	where := []string{"level='minute'", "period_ms>=?", "period_ms<=?"}
	args := []any{startMS, endMS}
	if f.Range == "all" {
		localEnd := time.UnixMilli(endMS).In(e.Location)
		day := time.Date(localEnd.Year(), localEnd.Month(), localEnd.Day(), 0, 0, 0, 0, e.Location).UnixMilli()
		where = []string{`((level='day' AND period_ms<?) OR (level='minute' AND period_ms>=? AND period_ms<=?))`}
		args = []any{day, day, endMS}
		bucket = max(bucket, 86400000)
		result.BucketSeconds = bucket / 1000
	} else if endMS-startMS > 48*60*60*1000 {
		localStart := time.UnixMilli(startMS).In(e.Location)
		firstDay := time.Date(localStart.Year(), localStart.Month(), localStart.Day(), 0, 0, 0, 0, e.Location)
		if firstDay.UnixMilli() < startMS {
			firstDay = firstDay.AddDate(0, 0, 1)
		}
		localEnd := time.UnixMilli(endMS).In(e.Location)
		lastDay := time.Date(localEnd.Year(), localEnd.Month(), localEnd.Day(), 0, 0, 0, 0, e.Location)
		lo, hi := firstDay.UnixMilli(), lastDay.UnixMilli()
		if hi < lo {
			hi = lo
		}
		where = []string{`((level='day' AND period_ms>=? AND period_ms<?) OR (level='minute' AND period_ms>=? AND period_ms<=? AND NOT(period_ms>=? AND period_ms<?)))`}
		args = []any{lo, hi, startMS, endMS, lo, hi}
		// Daily rollups cannot be split into sub-day chart buckets.
		bucket = max(bucket, 86400000)
		result.BucketSeconds = bucket / 1000
	}
	where, args = f.modelScope(where, args)
	for _, entry := range [][2]string{{"provider", f.Provider}, {"upstream_model", f.UpstreamModel}, {"endpoint", f.Endpoint}, {"key_id", f.KeyID}} {
		if entry[1] != "" && entry[1] != "all" {
			where = append(where, entry[0]+"=?")
			args = append(args, entry[1])
		}
	}
	if f.Stream == "true" || f.Stream == "false" {
		where = append(where, "stream=?")
		args = append(args, f.Stream == "true")
	}
	where, args = sourceWhere(where, args, f)
	// Offset the buckets to local midnight, matching the stored daily rollups.
	_, offset := time.UnixMilli(endMS).In(e.Location).Zone()
	bucketSQL := fmt.Sprintf("(floor((period_ms+%d)::DOUBLE PRECISION/%d)*%d-%d)::BIGINT", int64(offset)*1000, bucket, bucket, int64(offset)*1000)
	rows, err := e.DB.QueryContext(ctx, `SELECT `+bucketSQL+` AS bucket,
      coalesce(sum(n) FILTER (WHERE `+successfulAttemptSQL+`),0)::BIGINT,
      coalesce(sum(CASE WHEN kind='attempt' AND outcome NOT IN ('success','completed','cancelled','client_cancelled','hedge_cancelled','skipped') THEN n ELSE 0 END),0)::BIGINT,
      coalesce(sum(CASE WHEN kind='request' THEN input_tokens ELSE 0 END),0)::BIGINT,
      coalesce(sum(CASE WHEN kind='request' THEN cache_read_tokens ELSE 0 END),0)::BIGINT,
      coalesce(sum(CASE WHEN kind='request' THEN cache_samples ELSE 0 END),0)::BIGINT,
      to_json(`+mergeHistogramSQL("(CASE WHEN kind='attempt' THEN created_bins ELSE ARRAY[]::BIGINT[] END)")+`),
      coalesce(sum(created_count) FILTER (WHERE kind='attempt'),0)::BIGINT,
      coalesce(sum(created_sum) FILTER (WHERE kind='attempt'),0),
      (max(ARRAY[last_created_ms::DOUBLE PRECISION,last_created]) FILTER(WHERE last_created IS NOT NULL AND last_created_ms IS NOT NULL AND kind='attempt'))[2],
      to_json(`+mergeHistogramSQL("(CASE WHEN kind='attempt' THEN text_bins ELSE ARRAY[]::BIGINT[] END)")+`),
      coalesce(sum(text_count) FILTER (WHERE kind='attempt'),0)::BIGINT,
      coalesce(sum(text_sum) FILTER (WHERE kind='attempt'),0),
      (max(ARRAY[last_text_ms::DOUBLE PRECISION,last_text]) FILTER(WHERE last_text IS NOT NULL AND last_text_ms IS NOT NULL AND kind='attempt'))[2],
      to_json(`+mergeHistogramSQL("(CASE WHEN "+successfulAttemptSQL+" THEN created_bins ELSE ARRAY[]::BIGINT[] END)")+`),
      coalesce(sum(created_count) FILTER (WHERE `+successfulAttemptSQL+`),0)::BIGINT,
      coalesce(sum(created_sum) FILTER (WHERE `+successfulAttemptSQL+`),0),
      (max(ARRAY[last_created_ms::DOUBLE PRECISION,last_created]) FILTER(WHERE last_created IS NOT NULL AND last_created_ms IS NOT NULL AND `+successfulAttemptSQL+`))[2],
      to_json(`+mergeHistogramSQL("(CASE WHEN "+successfulAttemptSQL+" THEN text_bins ELSE ARRAY[]::BIGINT[] END)")+`),
      coalesce(sum(text_count) FILTER (WHERE `+successfulAttemptSQL+`),0)::BIGINT,
      coalesce(sum(text_sum) FILTER (WHERE `+successfulAttemptSQL+`),0),
      (max(ARRAY[last_text_ms::DOUBLE PRECISION,last_text]) FILTER(WHERE last_text IS NOT NULL AND last_text_ms IS NOT NULL AND `+successfulAttemptSQL+`))[2]
      ,sum(passive_checked),sum(passive_suspect),sum(passive_explicit_null),sum(passive_unexpected_098)
      FROM `+rollupReadSQL(where)+` GROUP BY bucket ORDER BY bucket`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var period, success, failed, input, cached, samples, checked, suspect, accessNull, unexpected int64
		var latency Summary
		var createdBins, textBins, successCreatedBins, successTextBins any
		if err = rows.Scan(&period, &success, &failed, &input, &cached, &samples,
			&createdBins, &latency.CreatedCount, &latency.CreatedSum, &latency.LastCreated,
			&textBins, &latency.TextCount, &latency.TextSum, &latency.LastText,
			&successCreatedBins, &latency.SuccessCreated.n, &latency.SuccessCreated.sum, &latency.SuccessCreated.last,
			&successTextBins, &latency.SuccessText.n, &latency.SuccessText.sum, &latency.SuccessText.last, &checked, &suspect, &accessNull, &unexpected); err != nil {
			return err
		}
		var rate any
		if samples > 0 && input > 0 {
			rate = float64(cached) / float64(input)
		}
		point := map[string]any{"timestamp": max(period, startMS) / 1000, "bucket_start": period / 1000, "bucket_end": min(period+bucket, endMS) / 1000, "success": success, "failed": failed, "input_tokens": input, "cache_read_tokens": cached, "cache_samples": samples, "cache_rate": rate, "covered": true}
		// Merge the stored histograms before computing percentiles; never average
		// p50/p95 or count the winning request's copy of an attempt a second time.
		point["response_created"] = distribution(histogramValues(createdBins), latency.CreatedCount, latency.CreatedSum, latency.LastCreated)
		latency.SuccessCreated.bins = histogramValues(successCreatedBins)
		point["successful_response_created"] = latency.SuccessCreated.distribution()
		point["first_text"] = distribution(histogramValues(textBins), latency.TextCount, latency.TextSum, latency.LastText)
		latency.SuccessText.bins = histogramValues(successTextBins)
		point["successful_first_text"] = latency.SuccessText.distribution()
		point["passive_checked"], point["passive_suspect"] = checked, suspect
		point["passive_null"], point["passive_098"] = accessNull, unexpected
		if checked > 0 {
			point["passive_rate"] = float64(suspect) / float64(checked)
		}
		point["success_rate_denominator"] = success + failed
		point["success_rate"] = nil
		if success+failed > 0 {
			point["success_rate"] = float64(success) / float64(success+failed)
		}
		// The existing overview chart consumes one aggregate series. Drawer
		// queries explicitly scope this same series to the clicked channel.
		if len(result.Data) > 0 {
			result.Data[0].Points = append(result.Data[0].Points, point)
		}
	}
	return rows.Err()
}

func histogramValues(value any) []int64 {
	var out []int64
	switch values := value.(type) {
	case []int64:
		return values
	case []interface{}:
		for _, item := range values {
			switch n := item.(type) {
			case int64:
				out = append(out, n)
			case int32:
				out = append(out, int64(n))
			case float64:
				out = append(out, int64(n))
			}
		}
	case string:
		_ = json.Unmarshal([]byte(values), &out)
	case []byte:
		_ = json.Unmarshal(values, &out)
	}
	return out
}

func sourceWhere(where []string, args []any, f QueryFilter) ([]string, []any) {
	if f.SourceID != "" && f.SourceID != "all" {
		where = append(where, "source_id=?")
		args = append(args, f.SourceID)
	}
	if f.SourceIDs != nil {
		if len(f.SourceIDs) == 0 {
			where = append(where, "false")
		} else {
			marks := make([]string, len(f.SourceIDs))
			for i, id := range f.SourceIDs {
				marks[i] = "?"
				args = append(args, id)
			}
			where = append(where, "source_id IN ("+strings.Join(marks, ",")+")")
		}
	}
	return where, args
}
