package main

import "math"

// Independent complete scan, before the exact upstream lookup optimization.
func previousManagementBillingRate(row managementQueryRow, model string) managementRate {
	groups := map[string]bool{}
	if row.Configured != nil {
		members := row.Configured.Members
		if len(members) == 0 {
			members = []managementChannel{row.Configured.managementChannel}
		}
		for _, member := range members {
			for _, binding := range managementBoundGroups(member) {
				if binding.AccountID != "" && binding.GroupID > 0 {
					groups[qualityGroupID(binding.AccountID, binding.GroupID)] = true
				}
			}
		}
	}
	if len(groups) > 1 {
		return managementRate{}
	}
	var advertised *float64
	if row.Target.Billing != nil {
		advertised = subValidCost(row.Target.Billing.Rate)
	}
	upstream := model
	allowed := map[string]bool{}
	if row.Configured != nil {
		if model != "" {
			upstream = managementUpstream(row.Configured.managementChannel, model)
		}
		for _, name := range row.Configured.Models {
			allowed[managementUpstream(row.Configured.managementChannel, name)] = true
		}
	}
	var out managementRate
	all := map[string]bool{}
	for name := range row.Target.ObservedRates {
		all[name] = true
	}
	if row.Target.Billing != nil {
		for name := range row.Target.Billing.Published {
			all[name] = true
		}
	}
	for name := range all {
		if upstream != "" && name != upstream || upstream == "" && row.Configured != nil && !allowed[name] {
			continue
		}
		sample, ok := row.Target.ObservedRates[name]
		if ok && subValidCost(&sample.Rate) != nil && advertised != nil && math.Abs(sample.Rate-*advertised) > math.Max(1e-9, math.Abs(*advertised)*1e-9) {
			out.Mismatch = true
		}
		var value *float64
		if advertised != nil {
			p := row.Target.Billing.Published[name]
			if p.valid() {
				n := p.highest() * *advertised
				value = &n
			}
		}
		if sample.ObservedAt > 0 && sample.ObservedAt <= 100000 && subValidCost(&sample.Rate) != nil && sample.Units.valid() && (value == nil || 100000-sample.ObservedAt <= 86400) {
			n := sample.Units.highest() * sample.Rate
			value = &n
		}
		if value != nil {
			n := rateNumber(*value * siteRateCoefficient(row.Target.RateCoefficient))
			if out.Rate == nil || n > *out.Rate {
				out.Rate = &n
			}
		}
	}
	return out
}
