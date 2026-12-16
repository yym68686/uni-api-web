package main

import (
	"math"
	"strconv"
	"time"
)

// Before the group discount and site coefficient. Store published prices in
// their original units and compare to the current catalog on each read.
type subUnitPrices struct {
	Input   float64 `json:"input"`
	Output  float64 `json:"output"`
	Read    float64 `json:"cache_read,omitempty"`
	Write   float64 `json:"cache_write,omitempty"`
	Write1h float64 `json:"cache_write_1h,omitempty"`
}

func (p subUnitPrices) valid() bool {
	return p.Input > 0 && p.Output > 0 && subValidCost(&p.Input) != nil && subValidCost(&p.Output) != nil &&
		subValidCost(&p.Read) != nil && subValidCost(&p.Write) != nil && subValidCost(&p.Write1h) != nil
}

func (p subUnitPrices) highest() float64 {
	return max(p.Input, p.Output, p.Read, p.Write, p.Write1h)
}

// Avoid introducing binary noise at a numeric filter boundary. This precision
// is higher than the quota/receipt precision or the displayed digits.
func rateNumber(n float64) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(n, 'g', 12, 64), 64)
	return v
}

func (p subUnitPrices) relative(model string) subUnitPrices {
	_, ref := lookupUsagePrice(officialPriceMap, model, "")
	if !ref.Verified || !p.valid() || ref.Input <= 0 || ref.Output <= 0 {
		return subUnitPrices{}
	}
	divide := func(n, d float64) float64 {
		if d <= 0 || n <= 0 {
			return 0
		}
		return rateNumber(n / d)
	}
	r := subUnitPrices{divide(p.Input, ref.Input), divide(p.Output, ref.Output), divide(p.Read, ref.CacheRead), divide(p.Write, ref.CacheWrite), divide(p.Write1h, ref.CacheWrite1h)}
	if !r.valid() {
		return subUnitPrices{}
	}
	return r
}

// A detected unit comparison requires both prices. A group multiplier alone
// never establishes the model's base prices. A detector has no reliable split
// of cache-write TTLs, so don't infer a write rate from a mixed total.
func detectedUnits(model string, u subUsage) subUnitPrices {
	if subValidCost(u.InputPrice) == nil || subValidCost(u.OutputPrice) == nil {
		return subUnitPrices{}
	}
	p := subUnitPrices{Input: *u.InputPrice, Output: *u.OutputPrice}
	if subValidCost(u.CacheReadPrice) != nil {
		p.Read = *u.CacheReadPrice
	}
	_, ref := lookupUsagePrice(officialPriceMap, model, "")
	if tier := ref.promptPriceTier(); tier != nil {
		if subValidCount(u.InputTokens) == nil {
			return subUnitPrices{}
		}
		n := *u.InputTokens
		for _, count := range []*int64{u.CacheReadTokens, u.CacheWriteTokens} {
			if subValidCount(count) == nil {
				if n <= tier.ThresholdTokens {
					return subUnitPrices{}
				}
			} else if *count > math.MaxInt64-n {
				return subUnitPrices{}
			} else {
				n += *count
			}
		}
		if n > tier.ThresholdTokens {
			p.Input /= tier.InputMultiplier
			p.Output /= tier.OutputMultiplier
			p.Read /= tier.CacheMultiplier
		}
	}
	return p.relative(model)
}

// Ratios are relative to the official unit prices, before the raw group
// discount. A quotation ranks by its highest known component when there is
// no common request mix. Weighted business spend is computed separately.
type subRateQuote struct {
	Units       subUnitPrices `json:"units"`
	GroupRate   float64       `json:"group_rate"`
	Coefficient float64       `json:"coefficient"`
	Source      string        `json:"source"`
	At          int64         `json:"at,omitempty"`
}

func unitQuote(units subUnitPrices, group *float64, coefficient float64, source string, at int64) *subRateQuote {
	if subValidCost(group) == nil || !units.valid() {
		return nil
	}
	q := &subRateQuote{units, *group, siteRateCoefficient(coefficient), source, at}
	if v := q.highest(); subValidCost(&v) == nil {
		return nil
	}
	return q
}

func (q subRateQuote) highest() float64 {
	return rateNumber(q.Units.highest() * q.GroupRate * q.Coefficient)
}

func (b *subBilling) normalizePublished() {
	if b == nil {
		return
	}
	prices := b.Prices
	b.Prices = nil
	b.Published = nil
	if age := time.Since(time.Unix(b.PublishedAt, 0)); b.PublishedAt <= 0 || age < 0 || age > 24*time.Hour {
		b.PublishedAt = 0
		return
	}
	for model, p := range prices {
		r := p.relative(model)
		if r.valid() {
			if b.Published == nil {
				b.Published = make(map[string]subUnitPrices)
			}
			b.Published[model] = r
		}
	}
}

func fallbackQuote(d subObservedRate, published subUnitPrices, group *float64, coefficient float64, now int64) *subRateQuote {
	var old *subRateQuote
	if d.ObservedAt > 0 && d.ObservedAt <= now {
		old = unitQuote(d.Units, &d.Rate, coefficient, "historical", d.ObservedAt)
		if old != nil && now-d.ObservedAt <= int64(businessRateFreshness/time.Second) {
			old.Source = "observed"
			return old
		}
	}
	if q := unitQuote(published, group, coefficient, "advertised", 0); q != nil {
		return q
	}
	return old
}
