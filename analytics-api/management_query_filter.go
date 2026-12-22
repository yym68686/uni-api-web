package main

import (
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

type managementQueryFilters struct {
	Search         string `json:"search"`
	ExcludeName    string `json:"excludeName,omitempty"`
	AccountID      string `json:"accountId"`
	Model          string `json:"model"`
	MaxRate        string `json:"maxRate"`
	Sort           string `json:"sort"`
	Availability   string `json:"availability"`
	GroupStatus    string `json:"groupStatus"`
	PriceStatus    string `json:"priceStatus"`
	Compaction     string `json:"compaction"`
	ToolUse        string `json:"toolUse"`
	Fast           string `json:"fast,omitempty"`
	Ultrafast      string `json:"ultrafast,omitempty"`
	Quality        string `json:"quality"`
	MinQuality     string `json:"minQuality"`
	Platform       string `json:"platform"`
	Joined         string `json:"joined"`
	ModelMatch     string `json:"modelMatch"`
	Fingerprint    string `json:"fingerprint"`
	MinFingerprint string `json:"minFingerprint,omitempty"`
}

type managementFilterEvidence struct {
	Prices                 []Price                         `json:"prices"`
	FingerprintReady       bool                            `json:"fingerprint_ready"`
	Fingerprints           map[string][]string             `json:"fingerprints"`
	FingerprintProbability map[string]float64              `json:"fingerprint_probability,omitempty"`
	Joined                 map[string]string               `json:"joined"`
	ServiceTiers           map[string][]managementTierPair `json:"service_tiers,omitempty"`
	// Request-local, derived from the already fenced model evidence. Do not
	// include the optimization in the shared page/complete-selection revision.
	siteAvailability map[string]bool
}

type managementFilteredRows struct {
	Rows      []managementQueryRow `json:"rows"`
	Rates     []float64            `json:"rates"`
	Platforms []string             `json:"platforms"`
}

type managementRate struct {
	Rate     *float64
	Mismatch bool
}

func managementBoundGroups(channel managementChannel) []subBoundKey {
	if channel.Kind != "configured" {
		if channel.AccountID != "" && channel.GroupID > 0 {
			return []subBoundKey{{AccountID: channel.AccountID, GroupID: channel.GroupID}}
		}
		return nil
	}
	if channel.BindingStatus != "matched" {
		return nil
	}
	return channel.BoundKeys
}

func mixedRateBindings(row managementQueryRow) bool {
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
	return len(groups) > 1
}

// Preserve the raw advertised-vs-receipt discrepancy filter. Numeric
// thresholds and ordering use only comparable official-price multiples.
func managementCostRate(row managementQueryRow, model string, now int64) managementRate {
	if billing := row.Target.Billing; billing != nil && billing.Source == "manual" {
		return managementRate{Rate: subValidCost(billing.Rate)}
	}
	if mixedRateBindings(row) {
		return managementRate{}
	}
	var res managementRate
	var group *float64
	var published map[string]subUnitPrices
	if row.Target.Billing != nil {
		group, published = row.Target.Billing.Rate, row.Target.Billing.Published
	}
	consider := func(name string) {
		sample, matched := row.Target.ObservedRates[name]
		if matched && subValidCost(group) != nil && subValidCost(&sample.Rate) != nil && math.Abs(sample.Rate-*group) > math.Max(1e-9, math.Abs(*group)*1e-9) {
			res.Mismatch = true
		}
		q := fallbackQuote(sample, published[name], group, row.Target.RateCoefficient, now)
		if q == nil {
			return
		}
		n := q.highest()
		if res.Rate == nil || n > *res.Rate {
			res.Rate = &n
		}
	}
	if row.Configured != nil {
		if model != "" {
			consider(managementUpstream(row.Configured.managementChannel, model))
		} else {
			for _, name := range row.Configured.Models {
				consider(managementUpstream(row.Configured.managementChannel, name))
			}
		}
	} else if model != "" {
		consider(model)
	} else {
		for name := range row.Target.ObservedRates {
			consider(name)
		}
		for name := range published {
			if _, ok := row.Target.ObservedRates[name]; !ok {
				consider(name)
			}
		}
	}
	return res
}

func managementModelMatch(check managementQueryCheck) string {
	if check.Result == nil {
		return "untested"
	}
	probe := check.Result.Availability
	if probe.ModelMatch == "" {
		return "legacy"
	}
	if probe.Status != "success" {
		return "unavailable"
	}
	return probe.ModelMatch
}

func managementQuality(target *subTarget) string {
	// Astra is a built-in, so the complete check list falls back to Result
	// only when no explicit Astra row exists. Scan backwards to keep the last
	// duplicate (including a nil Result) without constructing every check.
	saved := target.Result
	for i := len(target.Models) - 1; i >= 0; i-- {
		if target.Models[i].Model == "gpt-6-astra" {
			saved = target.Models[i].Result
			break
		}
	}
	check := target.QualityCheck
	if check != nil && !(check.QualityProbe != nil && saved != nil && saved.CheckedAt == check.CheckedAt && saved.Quality.ID == check.QualityProbe.ID) {
		return check.Verdict
	}
	if saved != nil {
		return saved.Verdict
	}
	return ""
}

func managementCompaction(target subTarget, model string) string {
	if model != "" && !subCapabilityModel(model) {
		return "not_applicable"
	}
	if target.Compaction == nil || target.Compaction.Model != "" && !subCapabilityModel(target.Compaction.Model) || target.Compaction.Status == "" {
		return "untested"
	}
	if model != "" && len(target.Compaction.Models) > 0 {
		for _, entry := range target.Compaction.Models {
			if entry.Model == model && entry.Result != nil {
				return entry.Result.Status
			}
		}
		return "untested"
	}
	return target.Compaction.Status
}

func managementToolCandidates(target subTarget) []string {
	models := []string{}
	for _, check := range target.Models {
		if check.Result != nil && check.Result.Availability.Status == "success" {
			models = append(models, check.Model)
		}
	}
	if target.Result != nil && target.Result.Availability.Status == "success" {
		models = append(models, target.Result.Model)
	}
	for _, entry := range managementToolModels(target.ToolUse) {
		models = append(models, entry.Model)
	}
	out := []string{}
	for _, model := range managementUnique(models) {
		if subToolUseSupportedModel(model) {
			out = append(out, model)
		}
	}
	return out
}

func managementToolStatus(target subTarget, model string) string {
	if model != "" {
		if !subToolUseSupportedModel(model) {
			return "not_applicable"
		}
		for _, entry := range managementToolModels(target.ToolUse) {
			if entry.Model == model {
				if entry.Result != nil && entry.Result.Status != "" {
					if entry.Result.Status == "not_applicable" {
						return "untested"
					}
					return entry.Result.Status
				}
				break
			}
		}
		return "untested"
	}
	statuses := []string{}
	for _, candidate := range managementToolCandidates(target) {
		statuses = append(statuses, managementToolStatus(target, candidate))
	}
	for _, status := range []string{"unsupported", "error", "untested"} {
		if slices.Contains(statuses, status) {
			return status
		}
	}
	if len(statuses) == 0 {
		return "untested"
	}
	return "supported"
}

func managementToolMatches(target subTarget, filter, model string) bool {
	if filter == "" {
		return true
	}
	candidates := managementToolCandidates(target)
	if model != "" || filter == "supported" || len(candidates) == 0 {
		return managementToolStatus(target, model) == filter
	}
	for _, candidate := range candidates {
		if managementToolStatus(target, candidate) == filter {
			return true
		}
	}
	return false
}

func managementConfiguredPrice(model, canonical string, prices []Price) *Price {
	find := func(name string) *Price {
		for _, price := range prices {
			if price.Model == name && subValidCost(&price.Input) != nil && subValidCost(&price.Output) != nil &&
				(price.Verified || price.Source == "manual" || price.Input > 0 || price.Output > 0) {
				return &price
			}
		}
		return nil
	}
	if isGeminiHeliumGooglePriceID(model) {
		if price := find(model); price != nil {
			return price
		}
	}
	return find(canonical)
}

func managementPriceAssessment(check managementQueryCheck, prices []Price) (status, comparison string) {
	comparison = "unknown"
	var usage *subUsage
	if check.Result != nil {
		usage = check.Result.Availability.Usage
	}
	canonical := canonicalPriceModel(check.Model)
	expected := managementConfiguredPrice(check.Model, canonical, prices)
	var tier *PromptPriceTier
	for _, price := range modelCatalog {
		if price.Model == canonical {
			tier = price.PromptPriceTier
			break
		}
	}
	input := int64(0)
	if usage != nil {
		for _, count := range []*int64{usage.InputTokens, usage.CacheReadTokens, usage.CacheWriteTokens} {
			if subValidCount(count) != nil {
				input += *count
			}
		}
	}
	incomplete := tier != nil && input <= tier.ThresholdTokens && (usage == nil || subValidCount(usage.InputTokens) == nil || subValidCount(usage.CacheReadTokens) == nil || subValidCount(usage.CacheWriteTokens) == nil)
	if expected != nil && tier != nil && input > tier.ThresholdTokens {
		expected.Input *= tier.InputMultiplier
		expected.Output *= tier.OutputMultiplier
	}
	if !incomplete && usage != nil && usage.Status == "matched" && expected != nil {
		different := func(actual *float64, value float64, tokens *int64) bool {
			n := int64(1)
			if tokens != nil {
				n = max(n, *tokens)
			}
			return subValidCost(actual) != nil && math.Abs(*actual-value) > math.Max(1e-6, .00005/float64(n))+math.Abs(value)*1e-9
		}
		if different(usage.InputPrice, expected.Input, usage.InputTokens) || different(usage.OutputPrice, expected.Output, usage.OutputTokens) {
			comparison = "mismatch"
		} else if subValidCost(usage.InputPrice) != nil && subValidCost(usage.OutputPrice) != nil {
			comparison = "match"
		}
	}
	switch {
	case check.Result == nil:
		return "untested", comparison
	case usage != nil && usage.Status == "pending":
		return "pending", comparison
	case usage == nil || usage.Status != "matched":
		return "unknown", comparison
	case expected == nil || !expected.Verified:
		return "unpriced", comparison
	case comparison == "mismatch":
		return "abnormal", comparison
	case comparison == "unknown":
		return "unknown", comparison
	default:
		return "normal", comparison
	}
}

func managementPriceMatches(checks []managementQueryCheck, filter string, prices []Price) bool {
	if filter == "" {
		return true
	}
	allNormal, abnormal := len(checks) > 0, false
	for _, check := range checks {
		status, comparison := managementPriceAssessment(check, prices)
		if (filter == "unconfirmed_match" || filter == "unconfirmed_mismatch") && status != "normal" && status != "abnormal" && comparison == strings.TrimPrefix(filter, "unconfirmed_") {
			return true
		}
		allNormal, abnormal = allNormal && status == "normal", abnormal || status == "abnormal"
	}
	status := "unconfirmed"
	if abnormal {
		status = "abnormal"
	} else if allNormal {
		status = "normal"
	}
	return status == filter
}

// Facets intentionally use the same pre-rate/platform candidate set as the UI;
// changing one facet must not erase options selected in another facet.
func filterManagementQueryRows(rows []managementQueryRow, f managementQueryFilters, evidence managementFilterEvidence) managementFilteredRows {
	minFingerprint, _ := strconv.ParseFloat(f.MinFingerprint, 64)
	out := managementFilteredRows{Rows: []managementQueryRow{}, Rates: []float64{}, Platforms: []string{}}
	candidates := []managementQueryRow{}
	lower := cases.Lower(language.Und)
	search := lower.String(f.Search)
	var excludedNames []string
	for part := range strings.SplitSeq(strings.ReplaceAll(f.ExcludeName, "，", ","), ",") {
		if term := strings.TrimSpace(part); term != "" {
			excludedNames = append(excludedNames, lower.String(term))
		}
	}
	for _, row := range rows {
		if len(excludedNames) > 0 {
			name := lower.String(row.Target.Name)
			if slices.ContainsFunc(excludedNames, func(term string) bool { return strings.Contains(name, term) }) {
				continue
			}
		}
		if f.AccountID != "" && (f.AccountID == "__unassigned__" && len(row.AccountIDs) != 0 || f.AccountID != "__unassigned__" && !slices.Contains(row.AccountIDs, f.AccountID)) {
			continue
		}
		if (row.Configured != nil && row.Account.ID != "") && f.Model != "" && !slices.ContainsFunc(row.Checks, func(c managementQueryCheck) bool { return c.Model == f.Model }) {
			continue
		}
		available := row.Configured != nil || row.Target.Active
		if f.GroupStatus != "all" && (f.GroupStatus == "unavailable" && available || f.GroupStatus != "unavailable" && !available) {
			continue
		}
		source, bases := "", ""
		if row.Configured != nil {
			source = row.Configured.SourceName
			addresses := []string{}
			for _, member := range row.Configured.Members {
				addresses = append(addresses, member.Base)
			}
			bases = strings.Join(addresses, " ")
			if bases == "" {
				bases = row.Configured.Base
			}
		}
		text := strings.Join([]string{row.Account.Name, row.Account.Email, row.Target.Name, row.Target.Channel, row.Target.Platform, source, bases}, " ")
		if row.Custom != nil {
			text += " " + strings.Join(row.Custom.Models, " ")
		}
		if !strings.Contains(lower.String(text), search) {
			continue
		}
		checks := row.Checks
		if row.Selected != nil {
			checks = []managementQueryCheck{*row.Selected}
		}
		if f.Availability != "" {
			matches := false
			if row.Configured == nil && row.Custom == nil && evidence.siteAvailability != nil {
				matches = evidence.siteAvailability[row.ID]
			} else {
				matches = slices.ContainsFunc(checks, func(c managementQueryCheck) bool {
					return f.Availability == "untested" && c.Result == nil || f.Availability != "untested" && c.Result != nil && c.Result.Availability.Status == f.Availability
				})
			}
			if !matches {
				continue
			}
		}
		if !managementPriceMatches(checks, f.PriceStatus, evidence.Prices) ||
			f.ModelMatch != "" && !slices.ContainsFunc(checks, func(c managementQueryCheck) bool { return managementModelMatch(c) == f.ModelMatch }) ||
			f.Compaction != "" && managementCompaction(row.Target, f.Model) != f.Compaction ||
			!managementToolMatches(row.Target, f.ToolUse, f.Model) || f.Quality != "" && managementQuality(&row.Target) != f.Quality {
			continue
		}
		if !managementTierMatches(evidence.ServiceTiers[row.ID], f) {
			continue
		}
		if f.MinQuality != "" {
			minimum, _ := strconv.ParseFloat(f.MinQuality, 64)
			if row.Target.History.Successful == 0 || float64(row.Target.History.Passed)*100 < minimum*float64(row.Target.History.Successful) {
				continue
			}
		}
		candidates = append(candidates, row)
	}
	rates, platforms := map[float64]bool{}, map[string]bool{}
	withinRate := func(billing managementRate) bool {
		if f.MaxRate == "" {
			return true
		}
		if f.MaxRate == "mismatch" {
			return billing.Mismatch
		}
		limit, err := strconv.ParseFloat(f.MaxRate, 64)
		return err == nil && billing.Rate != nil && *billing.Rate <= limit
	}
	now := time.Now().Unix()
	var sortRates []*float64
	for _, row := range candidates {
		billing := managementCostRate(row, f.Model, now)
		matchesRate := withinRate(billing)
		if (f.Platform == "" || row.Target.Platform == f.Platform) && billing.Rate != nil {
			rates[*billing.Rate] = true
		}
		if matchesRate && row.Target.Platform != "" {
			platforms[row.Target.Platform] = true
		}
		if f.Fingerprint != "" && evidence.FingerprintReady {
			statuses := evidence.Fingerprints[row.ID]
			if f.Fingerprint == "not_applicable" && len(statuses) > 0 || f.Fingerprint != "not_applicable" && !slices.Contains(statuses, f.Fingerprint) {
				continue
			}
		}
		if f.MinFingerprint != "" {
			probability, ok := evidence.FingerprintProbability[row.ID]
			if !evidence.FingerprintReady || !ok || probability < minFingerprint/100 {
				continue
			}
		}
		if !matchesRate || f.Platform != "" && row.Target.Platform != f.Platform || f.Joined != "" && evidence.Joined[row.ID] != f.Joined {
			continue
		}
		out.Rows = append(out.Rows, row)
		if f.Sort != "" {
			// Rates follow accepted row slots, never possibly duplicate IDs.
			sortRates = append(sortRates, billing.Rate)
		}
	}
	if f.MaxRate != "" {
		if value, err := strconv.ParseFloat(f.MaxRate, 64); err == nil && !math.IsInf(value, 0) && !math.IsNaN(value) {
			rates[value] = true
		}
	}
	for rate := range rates {
		out.Rates = append(out.Rates, rate)
	}
	for platform := range platforms {
		out.Platforms = append(out.Platforms, platform)
	}
	sort.Float64s(out.Rates)
	sort.Slice(out.Platforms, func(i, j int) bool {
		return slices.Compare(utf16.Encode([]rune(out.Platforms[i])), utf16.Encode([]rune(out.Platforms[j]))) < 0
	})
	if f.Sort != "" {
		sortManagementRowsByKnownRates(out.Rows, sortRates, f.Sort)
	}
	return out
}
