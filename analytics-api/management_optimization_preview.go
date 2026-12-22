package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"time"
)

type managementOptimizationResponse struct {
	managementSelectionResponse
	Owner                string                 `json:"owner"`
	Filters              managementQueryFilters `json:"filters"`
	FingerprintReference string                 `json:"fingerprint_reference"`
}

const managementOptimizationViewHeader = "X-Console-Optimization-View"
const managementOptimizationCompactView = "compact-v2"

// The planner uses list rows only to select the bindings in scope. It reads
// evidence from Input, so copying model checks into each row (and again into
// an eligible list for a different action) only increases the response size.
type managementOptimizationRow struct {
	Custom  *customChannel `json:"custom_channel,omitempty"`
	ID      string         `json:"id"`
	Account struct {
		ID string `json:"id"`
	} `json:"account"`
	Target struct {
		GroupID int64 `json:"group_id"`
	} `json:"target"`
	Configured  *managementQueryChannel `json:"configured,omitempty"`
	FirstImport bool                    `json:"first_import,omitempty"`
}

type managementOptimizationDestination struct {
	SourceID   string `json:"source_id"`
	SourceName string `json:"source_name"`
	KeyID      string `json:"api_key_id"`
	KeyPrefix  string `json:"key_prefix"`
	Position   int    `json:"key_position"`
}

type managementOptimizationCompactResponse struct {
	Format               string                              `json:"format"`
	Owner                string                              `json:"owner"`
	Filters              managementQueryFilters              `json:"filters"`
	Revision             string                              `json:"revision"`
	ReadAtMS             int64                               `json:"read_at_ms"`
	Total                int                                 `json:"total"`
	Rows                 []managementOptimizationRow         `json:"rows"`
	Input                managementQueryInput                `json:"input"`
	Prices               []Price                             `json:"prices"`
	FingerprintReference string                              `json:"fingerprint_reference"`
	ImportDestinations   []managementOptimizationDestination `json:"import_destinations"`
}

type managementOptimizationImportsKey struct{}

func managementIncludesOptimizationImports(ctx context.Context) bool {
	include, _ := ctx.Value(managementOptimizationImportsKey{}).(bool)
	return include
}

func optimizationImportSupported(controls map[string]any) bool {
	return controls["temporary_channel_import"] == true &&
		controls["temporary_channel_restore"] == true &&
		controls["temporary_channel_management"] == true &&
		controls["channel_settings"] == true && controls["automatic_engine"] == true
}

// Generated IDs also reserve a group when its site's address was changed.
// The binding index can identify that group without borrowing its evidence.
func optimizationJoinedGroups(in managementQueryInput, refs []subChannelRef, facts []managementGatewayFacts) (map[string]bool, error) {
	joined := managementOptimizationBoundGroups(in, nil)
	index := newSubProviderRefIndex(refs)
	for _, source := range facts {
		var controls subGatewayControls
		if err := decodeMap(source.Controls, &controls); err != nil {
			return nil, errManagementSourceContract
		}
		for _, channel := range controls.Temporary {
			for _, candidate := range index.candidates(channel.Provider, channel.KeyID) {
				ref := refs[candidate]
				joined[qualityGroupID(ref.Account, ref.Group)] = true
			}
		}
	}
	return joined, nil
}

func managementOptimizationBoundGroups(in managementQueryInput, rows []managementQueryRow) map[string]bool {
	bound := make(map[string]bool)
	include := func(channel managementChannel) {
		for _, g := range managementBoundGroups(channel) {
			if g.AccountID != "" && g.GroupID > 0 {
				bound[qualityGroupID(g.AccountID, g.GroupID)] = true
			}
		}
	}
	// Keep all bound groups, including off-filter siblings of a multi-key
	// provider. Missing one could change a recommendation about the binding.
	for _, channel := range in.Channels {
		include(channel)
	}
	for _, channel := range in.Imports {
		include(managementChannel{subInstalledChannel: channel})
	}
	for _, row := range rows {
		if row.Configured != nil {
			include(row.Configured.managementChannel)
			for _, channel := range row.Configured.Members {
				include(channel)
			}
		}
	}
	return bound
}

// The planner reads receipts only for availability unit-price comparisons.
// Without a price filter, only a verified reference can produce a price fault.
// The comparison subfilters also use unpublished but configured prices.
func managementOptimizationPriceProbes(accounts []subAccount, prices []Price, priceFilter string) map[string][]*subProbe {
	compareUnverified := priceFilter == "unconfirmed_match" || priceFilter == "unconfirmed_mismatch"
	comparable := map[string]bool{}
	probes := map[string][]*subProbe{}
	include := func(model string, result *subResult) {
		if result == nil || result.Availability.ID == "" {
			return
		}
		match, known := comparable[model]
		if !known {
			price := managementConfiguredPrice(model, canonicalPriceModel(model), prices)
			match = price != nil && (price.Verified || compareUnverified)
			comparable[model] = match
		}
		if match {
			probe := &result.Availability
			probes[probe.ID] = append(probes[probe.ID], probe)
		}
	}
	for _, account := range accounts {
		for _, target := range account.Targets {
			hasAstra := false
			for _, check := range target.Models {
				hasAstra = hasAstra || check.Model == checkModel
				include(check.Model, check.Result)
			}
			if !hasAstra {
				include(checkModel, target.Result)
			}
		}
	}
	return probes
}

func compactManagementOptimization(preview managementOptimizationResponse) managementOptimizationCompactResponse {
	return compactManagementOptimizationForImport(preview, nil, []managementOptimizationDestination{})
}

func compactManagementOptimizationForImport(preview managementOptimizationResponse, importable map[string]bool, destinations []managementOptimizationDestination) managementOptimizationCompactResponse {
	in := preview.Input
	bound := managementOptimizationBoundGroups(in, preview.Rows)
	var models map[string]bool
	if model := preview.Filters.Model; model != "" {
		// The planner only evaluates the selected model and its upstream aliases.
		// It also uses Astra's quality verdict independently of the model filter.
		models = map[string]bool{model: true, checkModel: true}
		for _, channel := range in.Channels {
			models[channel.ModelMappings[model]] = true
		}
		for _, row := range preview.Rows {
			if row.Configured != nil {
				for _, member := range row.Configured.Members {
					models[member.ModelMappings[model]] = true
				}
			}
		}
		for _, source := range in.Routes {
			for _, route := range source.Data {
				if route.Model == model {
					models[route.Upstream] = true
				}
			}
		}
	}
	rows := make([]managementOptimizationRow, 0, len(preview.Rows))
	for _, row := range preview.Rows {
		if row.Custom != nil && row.Configured == nil {
			continue
		}
		out := managementOptimizationRow{Custom: row.Custom}
		out.ID, out.Account.ID, out.Target.GroupID, out.Configured = row.ID, row.Account.ID, row.Target.GroupID, row.Configured
		out.FirstImport = row.Configured == nil && importable[qualityGroupID(row.Account.ID, row.Target.GroupID)]
		rows = append(rows, out)
	}
	// A site fingerprint can be displayed by a configured provider. Preserve
	// its display names even if no active binding reads that group's models.
	labels := make(map[string]bool, len(in.Fingerprints))
	for _, record := range in.Fingerprints {
		labels[qualityGroupID(record.Account, record.Group)] = true
	}
	in.CustomChannels = nil
	in.Accounts = append([]subAccount{}, in.Accounts...)
	for i := range in.Accounts {
		account := &in.Accounts[i]
		targets := account.Targets
		account.Targets = []subTarget{}
		for _, target := range targets {
			id := qualityGroupID(account.ID, target.GroupID)
			if bound[id] || importable[id] {
				if models != nil {
					selected := make([]subModelResult, 0, len(models))
					for _, check := range target.Models {
						if models[check.Model] {
							selected = append(selected, check)
						}
					}
					target.Models = selected
				}
				account.Targets = append(account.Targets, target)
			} else if labels[id] {
				account.Targets = append(account.Targets, subTarget{GroupID: target.GroupID, Name: target.Name})
			}
		}
	}
	return managementOptimizationCompactResponse{
		Format: "management-optimization-preview-v2", Owner: preview.Owner, Filters: preview.Filters,
		Revision: preview.Revision, ReadAtMS: preview.ReadAtMS, Total: len(rows), Rows: rows,
		Input: in, Prices: preview.Prices, FingerprintReference: preview.FingerprintReference, ImportDestinations: destinations,
	}
}

type managementOptimizationPreviewKey struct{}
type managementOptimizationTierFiltersKey struct{}
type managementCompactOptimizationKey struct{}

const managementOptimizationTimeoutMessage = "优化预览读取超时，请重新读取"

// This endpoint can only read a new preview. It issues no selection token and
// cannot submit a check or change a route. Applying the user's chosen changes
// still uses channel-batch's original configuration revision and validation.
func (s *Service) managementOptimizationPreview(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(managementTraceContext(r.Context()))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Add("Vary", managementOptimizationViewHeader)
	w.Header().Add("Vary", "X-Console-Optimization-Imports")
	owner, err := s.controlUser(r)
	if err != nil {
		http.Error(w, "请重新登录", http.StatusUnauthorized)
		return
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(r.URL.RawQuery) > 16384 || len(values) != 1 || !values.Has("filters") {
		http.Error(w, "筛选参数无效", http.StatusBadRequest)
		return
	}
	filters, err := parseManagementQuery(values)
	if err != nil {
		http.Error(w, "筛选参数无效", http.StatusBadRequest)
		return
	}
	compact := r.Header.Get(managementOptimizationViewHeader) == managementOptimizationCompactView
	rulesOnly := compact && r.Header.Get("X-Console-Optimization-Rules") == "only" && r.Header.Get("X-Console-Optimization-Imports") != "include"
	allModels := compact && filters.Model == ""
	timeout := 20 * time.Second
	if allModels {
		// The all-model scope still needs complete evidence for every bound
		// group. Leave headroom for a cold read while keeping the same deadline
		// for the much smaller single-model scope.
		timeout = 35 * time.Second
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout + 5*time.Second))
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	if rulesOnly {
		ctx = context.WithValue(ctx, managementRulesOnlyKey{}, true)
	}
	if compact {
		ctx = context.WithValue(ctx, managementCompactOptimizationKey{}, true)
		if r.Header.Get("X-Console-Optimization-Imports") == "include" {
			ctx = context.WithValue(ctx, managementOptimizationImportsKey{}, true)
		}
	}
	if filters.Model != "" {
		ctx = context.WithValue(ctx, managementOptimizationPreviewKey{}, true)
		ctx = context.WithValue(ctx, managementSelectedReceiptsKey{}, true)
		ctx = context.WithValue(ctx, managementSelectedModelsKey{}, true)
		if filters.hasServiceTiers() {
			ctx = context.WithValue(ctx, managementOptimizationTierFiltersKey{}, true)
		}
	}
	start := time.Now()
	snapshot, err := s.readManagementQuerySnapshotWithPreview(ctx, owner, filters, "", false, false, true)
	if err == nil {
		err = ctx.Err()
	}
	class := "none"
	if err != nil {
		status, message := http.StatusServiceUnavailable, "优化预览读取失败，请重新读取"
		class = databaseErrorClass(err)
		if errors.Is(err, errManagementSourceRevision) || errors.Is(err, errManagementRevision) {
			status, message, class = http.StatusConflict, "读取期间渠道配置已变化，请重新打开优化预览", "management_source_changed"
		} else if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			message = managementOptimizationTimeoutMessage
		}
		http.Error(w, message, status)
	} else {
		page, view, rows := snapshot.Page, snapshot.View, snapshot.Rows
		response := r.WithContext(ctx)
		// Let the wide preview negotiate Brotli to limit transfer time on
		// slower links. The smaller or legacy preview favors faster encoding.
		if !allModels && managementAcceptsGzip(r.Header.Get("Accept-Encoding")) {
			response.Header = r.Header.Clone()
			response.Header.Set("Accept-Encoding", "gzip")
		}
		preview := managementOptimizationResponse{
			managementSelectionResponse: managementSelectionResponse{
				Format: "management-optimization-preview-v1", Revision: page.Revision, ReadAtMS: page.ReadAtMS,
				Total: len(rows), Rows: rows, Input: view.Input, Prices: view.Prices,
			}, Owner: owner, Filters: filters, FingerprintReference: currentFingerprintCatalog().commit,
		}
		var payload any
		if compact {
			destinations := []managementOptimizationDestination{}
			for _, source := range snapshot.Proof.Facts {
				if !optimizationImportSupported(source.Controls) {
					continue
				}
				for _, key := range source.Keys {
					destinations = append(destinations, managementOptimizationDestination{source.Source.ID, source.Source.Name, key.ID, key.Prefix, key.Position})
				}
			}
			if rulesOnly {
				preview = optimizationRuleProjection(preview)
			}
			payload = compactManagementOptimizationForImport(preview, view.optimizationImportable, destinations)
		} else {
			preview.Eligible = managementEligibleRows(rows)
			preview.EligibleCount = len(preview.Eligible)
			payload = preview
		}
		err = writeManagementJSON(w, response, payload)
		if err != nil {
			class = "management_response_write_failed"
			if errors.Is(err, context.DeadlineExceeded) && w.Header().Get("Content-Length") == "" {
				http.Error(w, managementOptimizationTimeoutMessage, http.StatusServiceUnavailable)
			}
		}
	}
	log.Printf("management_optimization_preview elapsed_ms=%d rows=%d class=%s canceled=%t request_id=%s", time.Since(start).Milliseconds(), len(snapshot.Rows), class, ctx.Err() != nil, consoleRequestID(r.Context()))
}

// A rules-only review can disable existing request capabilities, but cannot
// add models, import channels or change protocols. Retain all membership,
// route and tier evidence. Model-level evidence is only consulted for active
// capabilities (including caller-key copies and their origin providers).
type managementRulesOnlyKey struct{}
type ruleProvider struct{ source, provider string }

func optimizationRuleScope(in managementQueryInput, rows []managementQueryRow) (map[ruleProvider]bool, map[string]bool) {
	providers := map[ruleProvider]bool{}
	for source, routes := range in.Routes {
		for _, route := range routes.Data {
			enabled := routes.RequestCapabilities[route.Provider]
			if enabled["tool"] || enabled["compaction"] || enabled["persistent"] {
				providers[ruleProvider{source, route.Provider}] = true
				if route.OriginProvider != "" {
					providers[ruleProvider{source, route.OriginProvider}] = true
				}
			}
		}
	}
	groups := map[string]bool{}
	include := func(c managementChannel) {
		if providers[ruleProvider{c.SourceID, c.Provider}] {
			for _, key := range managementBoundGroups(c) {
				groups[qualityGroupID(key.AccountID, key.GroupID)] = true
			}
		}
	}
	for _, channel := range in.Channels {
		include(channel)
	}
	for _, channel := range in.Imports {
		include(managementChannel{subInstalledChannel: channel})
	}
	for _, row := range rows {
		if row.Configured != nil {
			include(row.Configured.managementChannel)
			for _, member := range row.Configured.Members {
				include(member)
			}
		}
	}
	return providers, groups
}

func optimizationRuleProjection(preview managementOptimizationResponse) managementOptimizationResponse {
	providers, groups := optimizationRuleScope(preview.Input, preview.Rows)
	in := &preview.Input
	if preview.Filters.MinFingerprint == "" {
		in.Fingerprints = []managementFingerprintRecord{}
		in.FingerprintReady = false
	}
	if preview.Filters.PriceStatus == "" {
		preview.Prices = []Price{}
	}
	checks := make([]configuredCheck, 0)
	for _, check := range in.Checks {
		if check.Source == directSource || providers[ruleProvider{check.Source, check.Provider}] || check.Kind == "fast" || check.Kind == "ultrafast" || check.Kind == "persistent" {
			checks = append(checks, check)
		}
	}
	in.Checks = checks
	accounts := []subAccount{}
	for _, a := range in.Accounts {
		targets := []subTarget{}
		for _, t := range a.Targets {
			if groups[qualityGroupID(a.ID, t.GroupID)] {
				targets = append(targets, t)
			}
		}
		if len(targets) > 0 {
			a.Targets = targets
			accounts = append(accounts, a)
		}
	}
	in.Accounts = accounts
	return preview
}
