package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"time"
)

type channelBatchTarget struct {
	MigrateLegacyEngine bool              `json:"migrate_legacy_engine,omitempty"`
	SplitProtocols      map[string]string `json:"split_protocols,omitempty"`
	Key                 string            `json:"api_key_id"`
	Provider            string            `json:"provider"`
	Origin              string            `json:"origin_provider"`
	Account             string            `json:"account_id"`
	Group               int64             `json:"group_id"`
	Current             map[string]string `json:"current"`
	Models              map[string]string `json:"models"`
	Positions           map[string]int    `json:"positions"`
}
type channelBatchInput struct {
	Revision           string                          `json:"revision"`
	Part               string                          `json:"part"`
	AllowUnverified    bool                            `json:"allow_unverified_models"`
	EvidenceSource     string                          `json:"evidence_source_id"`
	Targets            []channelBatchTarget            `json:"targets"`
	CapabilityDisables []optimizationCapabilityDisable `json:"capability_disables,omitempty"`
	TierChoices        []optimizationTierChoice        `json:"tier_choices,omitempty"`
	ProtocolMoves      []optimizationProtocolMove      `json:"protocol_moves,omitempty"`
	FirstImportKey     string                          `json:"first_import_key,omitempty"`
	FirstImports       []optimizationFirstImport       `json:"first_imports,omitempty"`
}

func (in channelBatchInput) removes(t channelBatchTarget) bool {
	return in.Part == "delete" || (in.Part == "optimize" && len(t.Models) == 0)
}

type batchCatalogRow struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Upstream string `json:"upstream_model"`
	Engine   string `json:"engine"`
}

// Independent sources commit in parallel. All keys of one source share one
// lock, one revision, and one atomic restore; never race full-snapshot writes.
func (s *Service) applyChannelBatch(w http.ResponseWriter, r *http.Request) {
	// Override the server's short default only for this bounded batch operation.
	// A dropped response after restore is ambiguous, so allow time for retention.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(115 * time.Second))
	var in channelBatchInput
	if !decodeConfiguration(w, r, &in) {
		return
	}
	if in.Revision == "" || (len(in.Targets) == 0 && len(in.TierChoices) == 0 && len(in.CapabilityDisables) == 0 && len(in.FirstImports) == 0) {
		http.Error(w, "请选择接入和有效配置版本", 400)
		return
	}
	firstImport := in.Part == "optimize_import"
	if !firstImport && (len(in.FirstImports) > 0 || in.FirstImportKey != "") {
		http.Error(w, "首次接入必须通过首次接入的批量操作提交", http.StatusBadRequest)
		return
	}
	switch in.Part {
	case "optimize_import":
		if len(in.FirstImports) == 0 || in.FirstImportKey == "" {
			http.Error(w, "请选择首次接入分组和目标 Key", http.StatusBadRequest)
			return
		}
		in.Part = "optimize"
	case "optimize_protocol":
		if len(in.ProtocolMoves) == 0 {
			http.Error(w, "请选择要切换协议的模型", http.StatusBadRequest)
			return
		}
		in.Part = "optimize"
	case "all", "models", "aliases", "positions", "delete", "optimize":
		if len(in.ProtocolMoves) != 0 {
			http.Error(w, "无效的协议切换操作", http.StatusBadRequest)
			return
		}
	default:
		http.Error(w, "无效的批量操作", 400)
		return
	}
	if (len(in.TierChoices) > 0 && in.Part != "optimize") || !validOptimizationTierChoices(in.TierChoices) {
		http.Error(w, "无效档位优化选项", 400)
		return
	}
	if len(in.CapabilityDisables) > 0 && (in.Part != "optimize" || !validOptimizationCapabilityDisables(in.CapabilityDisables)) {
		http.Error(w, "无效的渠道请求规则", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 110*time.Second)
	defer cancel()
	src, err := s.control.source(ctx, r.PathValue("id"))
	if err != nil {
		http.Error(w, "来源不存在", 404)
		return
	}
	owner, ownerErr := s.controlUser(r)
	seen := map[string]bool{}
	keys := map[string]bool{}
	if firstImport {
		if ownerErr != nil {
			http.Error(w, "请重新登录", http.StatusUnauthorized)
			return
		}
		if err := in.validateFirstImports(src.ID); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		keys[in.FirstImportKey] = true
	}
	for i := range in.Targets {
		t := &in.Targets[i]
		t.Key, err = subRawKey(src.ID, t.Key)
		if err != nil || t.Provider == "" || seen[t.Key+"\n"+t.Provider] {
			http.Error(w, "接入无效或重复", 400)
			return
		}
		seen[t.Key+"\n"+t.Provider] = true
		keys[t.Key] = true
		if len(t.SplitProtocols) > 0 {
			if in.Part != "optimize" || t.Account == "" || t.MigrateLegacyEngine {
				http.Error(w, "无效的协议变更", 400)
				return
			}
		}
		if t.Account != "" {
			var owned bool
			err = s.control.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_sub_accounts a JOIN console_sub_targets t ON t.account_id=a.id WHERE a.id=$1 AND t.group_id=$2 AND a.owner=$3)`, t.Account, t.Group, owner).Scan(&owned)
			if err != nil || !owned || !matchesSubProvider(t.Provider, t.Account, t.Group, t.Key) {
				http.Error(w, "分组不存在或接入不匹配", 404)
				return
			}
		} else if t.Origin == "" || (t.Provider != t.Origin && t.Provider != configuredImportName(t.Origin, t.Key)) {
			http.Error(w, "接入不属于所选渠道", 400)
			return
		}
		if !in.removes(*t) {
			public, e := importPublicModels(nil, t.Models)
			if e != nil || validateModelPositions(public, t.Positions) != nil ||
				len(t.Positions) == 0 || (in.Part != "positions" && len(t.Positions) != len(public)) {
				http.Error(w, "模型或位置无效", 400)
				return
			}
		}
	}
	moveSources, err := validateOptimizationProtocolMoveTargets(src.ID, &in)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	unlock := s.waitControlHTTP(w, ctx, src.ID, "修改")
	if unlock == nil {
		return
	}
	defer unlock()
	state, err := s.reconcileControls(ctx, src)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	if state["revision"] != in.Revision {
		http.Error(w, "配置已变化，请核对后继续", 409)
		return
	}
	if len(in.FirstImports) > 0 && !optimizationImportSupported(state) {
		http.Error(w, "该来源不支持首次接入，请更新 uni-api", http.StatusConflict)
		return
	}
	snapshot, code, err := s.readImportSnapshot(ctx, src, state, in.Revision, true)
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}

	// Read one effective catalog per key, with bounded parallel I/O.
	catalogs := map[string][]batchCatalogRow{}
	var mu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for key := range keys {
		wg.Add(1)
		go func(key string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				mu.Lock()
				firstErr = ctx.Err()
				mu.Unlock()
				return
			}
			defer func() { <-sem }()
			raw, _, e := fetchInternalModelChannels(ctx, src, key)
			var rows []batchCatalogRow
			if e == nil {
				e = decodeMap(raw["data"], &rows)
			}
			excluded := configuredExcluded(state, key)
			visible := []batchCatalogRow{}
			for _, row := range rows {
				if !excluded[row.Provider] {
					visible = append(visible, row)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if e != nil {
				firstErr = e
			} else {
				catalogs[key] = visible
			}
		}(key)
	}
	wg.Wait()
	if firstErr != nil {
		http.Error(w, "来源路由读取失败，未提交修改", 503)
		return
	}

	// Read shared definitions only once. Existing copies come from the exported
	// snapshot, retaining every header, request policy, credential and setting.
	baseDocuments := map[string]map[string]any{}
	needBase := false
	for _, t := range in.Targets {
		if in.Part != "positions" && !in.removes(t) && t.Account == "" {
			needBase = true
		}
	}
	if needBase {
		admin := src
		if src.ConfigKey != "" {
			admin.Key = src.ConfigKey
		}
		raw, status, e := subGateway(ctx, admin, "GET", "/v1/api_config", nil)
		if e != nil {
			http.Error(w, e.Error(), status)
			return
		}
		var cfg struct {
			Providers []map[string]any `json:"providers"`
		}
		if decodeMap(raw["api_config"], &cfg) != nil {
			http.Error(w, "来源配置无效", 502)
			return
		}
		for _, doc := range cfg.Providers {
			if p, ok := doc["provider"].(string); ok {
				baseDocuments[p] = doc
			}
		}
	}
	documents := map[string]map[string]any{}
	type validationScope struct {
		account  string
		group    int64
		provider string
	}
	neededByScope := map[validationScope]map[string]string{}
	for _, t := range in.Targets {
		id := t.Key + "\n" + t.Provider
		if in.Part == "positions" || (in.removes(t) && !moveSources[id]) {
			continue
		}
		doc, status, e := s.importProviderDocument(ctx, src, snapshot, t.Provider, in.Revision, baseDocuments)
		if e != nil {
			http.Error(w, e.Error(), status)
			return
		}
		documents[id] = doc
		scope := validationScope{t.Account, t.Group, t.Origin}
		for model := range newChannelModels(t.Current, t.Models) {
			if neededByScope[scope] == nil {
				neededByScope[scope] = map[string]string{}
			}
			neededByScope[scope][model] = model
		}
	}
	if err := s.prepareLegacyEngineMigrations(ctx, src, snapshot, state, owner, in, catalogs, documents); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.validateBatchProtocolSplits(ctx, src, snapshot, state, owner, in, catalogs, documents); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	disabledMoves, err := s.prepareOptimizationProtocolMoves(ctx, src, snapshot, state, owner, in, catalogs, documents)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err := s.validateBatchProtocols(ctx, in, catalogs, documents); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Validate each provider/group once, not once per caller key. This retains
	// the batched write path's bounded I/O when a channel has many bindings.
	for scope, models := range neededByScope {
		if scope.account != "" {
			err = s.validateSiteModelChanges(ctx, scope.account, scope.group, nil, models)
		} else {
			err = s.validateConfiguredModelChanges(ctx, src, scope.provider, owner, nil, models, in.EvidenceSource)
		}
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}
	tierSettings, err := s.prepareOptimizationTierSettings(ctx, src, in)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if len(in.CapabilityDisables) > 0 {
		tierSettings, err = addOptimizationCapabilitySettings(ctx, src, state, in, tierSettings)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
	}
	var firstChannels []retainedChannel
	var skipped []skippedOptimizationImport
	if len(in.FirstImports) > 0 {
		var release func()
		firstChannels, skipped, release, err = s.prepareOptimizationFirstImports(ctx, src, owner, in, snapshot)
		defer release()
		if err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"code": "optimization_first_import_not_submitted", "message": err.Error()})
			return
		}
	}
	changed, err := buildBatchSnapshot(&snapshot, in, catalogs, documents, firstChannels...)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	retainProtocolMoveDisables(&snapshot, disabledMoves)
	if err = applyOptimizationTierSettings(&snapshot, tierSettings); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	changed = changed || len(tierSettings) > 0
	applied := state
	if changed {
		admin := src
		if src.ConfigKey != "" {
			admin.Key = src.ConfigKey
		}
		applied, code, err = subGateway(ctx, admin, "POST", "/v1/channel-controls/restore", map[string]any{"revision": in.Revision, "snapshot": snapshot})
		if err != nil {
			http.Error(w, err.Error(), code)
			return
		}
		if len(tierSettings) > 0 {
			_, _ = s.control.db.ExecContext(ctx, `DELETE FROM console_channel_management_snapshots WHERE source_id=$1`, src.ID)
		}
	}
	if changed {
		err = s.saveLiveControlsSnapshot(ctx, src, applied, snapshot)
	} else {
		err = s.saveLiveControls(ctx, src, applied)
	}
	if err != nil {
		retentionFailure(w, err)
		return
	}
	receipt := map[string]any{"revision": applied["revision"], "changed": changed, "tier_changes": len(in.TierChoices), "capability_changes": len(in.CapabilityDisables), "protocol_moves": len(in.ProtocolMoves), "first_imports": len(in.FirstImports) - len(skipped)}
	if len(skipped) > 0 {
		receipt["skipped_first_imports"] = skipped
	}
	writeJSON(w, 200, receipt)
}

// Models are canonical upstream names, not names to resolve through another
// source's alias table. Validate all bindings before changing the snapshot.
func buildBatchSnapshot(snapshot *retainedSnapshot, in channelBatchInput, catalogs map[string][]batchCatalogRow, documents map[string]map[string]any, firstChannels ...retainedChannel) (bool, error) {
	originalGroups, err := readAssignedRouteOrders(*snapshot)
	if err != nil {
		return false, err
	}
	callerChannels := make(map[string]string, len(snapshot.Channels))
	for _, channel := range snapshot.Channels {
		callerChannels[channel.Provider] = channel.KeyID
	}
	noop := map[string]bool{}
	for _, t := range in.Targets {
		if key, temporary := callerChannels[t.Provider]; temporary && key != t.Key {
			return false, errors.New("渠道不属于当前 API key")
		}
		actual := map[string]string{}
		positions := map[string]int{}
		counts := map[string]int{}
		seen := map[string]bool{}
		for _, row := range catalogs[t.Key] {
			id := row.Provider + "\n" + row.Model
			if seen[id] {
				continue
			}
			seen[id] = true
			counts[row.Model]++
			if row.Provider != t.Provider {
				continue
			}
			up := row.Upstream
			if up == "" {
				up = row.Model
			}
			actual[row.Model] = up
			positions[row.Model] = counts[row.Model]
		}
		if len(actual) == 0 || !reflect.DeepEqual(actual, t.Current) {
			return false, errors.New("渠道模型已变化，请重新核对")
		}
		if in.Part == "positions" && !reflect.DeepEqual(actual, t.Models) {
			return false, errors.New("调整位置不能修改模型")
		}
		same := !t.MigrateLegacyEngine && len(t.SplitProtocols) == 0 && !in.removes(t) && reflect.DeepEqual(actual, t.Models)
		for m, pos := range t.Positions {
			id, group, err := originalGroups.group(t.Key, m)
			if err != nil {
				return false, err
			}
			if id != "" {
				// A match in the internal inventory does not confirm the
				// position in the assigned group.
				rank := slices.Index(group.Channels, t.Provider) + 1
				same = same && (rank == 0 || rank == min(pos, len(group.Channels)))
				continue
			}
			same = same && positions[m] == pos
		}
		noop[t.Key+"\n"+t.Provider] = same
	}
	moves := map[string][]routeMove{}
	publish := map[string][]string{}
	additions := map[string]map[string]string{}
	add := func(key, provider, origin string) {
		if additions[key] == nil {
			additions[key] = map[string]string{}
		}
		additions[key][provider] = origin
	}
	changedKeys := map[string]bool{}
	changed := false
	for _, move := range in.ProtocolMoves {
		// Preserve assignments and their disabled flags when optimization
		// moves a model between existing protocol siblings.
		if err := replaceRoutingGroupMembers(snapshot, move.From, func(names []string, model string) []string {
			if model != move.Model {
				return names
			}
			if slices.Contains(names, move.To) {
				return withoutProvider(names, move.From)
			}
			members := slices.Clone(names)
			for i := range members {
				if members[i] == move.From {
					members[i] = move.To
				}
			}
			return members
		}); err != nil {
			return false, err
		}
	}
	for _, t := range in.Targets {
		id := t.Key + "\n" + t.Provider
		if noop[id] {
			// Matching positions are anchors when another provider of the same
			// model moves around them. Preserve them without replacing definitions.
			for model, pos := range t.Positions {
				moves[t.Key] = append(moves[t.Key], routeMove{Provider: t.Provider, Model: model, Position: pos})
			}
			continue
		}
		changed = true
		changedKeys[t.Key] = true
		provider := t.Provider
		if len(t.SplitProtocols) > 0 {
			var err error
			t, err = addBatchProtocolSiblings(snapshot, t, documents[id], catalogs, moves)
			if err != nil {
				return false, err
			}
			if err = replaceRoutingGroupMembers(snapshot, provider, func(names []string, model string) []string {
				if protocol := t.SplitProtocols[model]; protocol != "" {
					sibling := protocolProvider(subProviderName(t.Account, t.Group, t.Key), protocol)
					members := slices.Clone(names)
					for i := range members {
						if members[i] == provider {
							members[i] = sibling
						}
					}
					return members
				}
				return names
			}); err != nil {
				return false, err
			}
			if reflect.DeepEqual(t.Models, t.Current) {
				// A protocol sibling is an addition, not a rewrite of the old
				// channel. Keep its definition, settings and rules intact.
				continue
			}
		}
		if in.removes(t) {
			if err := removeConfiguredFromSnapshot(snapshot, t.Key, provider, t.Account == ""); err != nil {
				return false, err
			}
			if callerChannels[provider] == t.Key {
				if err := replaceRoutingGroupMembers(snapshot, provider, func(names []string, _ string) []string {
					return withoutProvider(names, provider)
				}); err != nil {
					return false, err
				}
			}
		} else if in.Part != "positions" {
			doc := documents[id]
			if doc == nil {
				return false, errors.New("渠道定义不完整")
			}
			// An orphaned copy appears as its own origin in the catalog, but
			// the snapshot still records that it belongs to this caller.
			// Keep its ID so edits don't create another level of copies.
			if _, temporary := callerChannels[t.Provider]; !temporary && t.Account == "" && t.Provider == t.Origin {
				provider = configuredImportName(t.Origin, t.Key)
				for _, c := range snapshot.Channels {
					if c.Provider == provider {
						return false, errors.New("渠道独立配置已存在，请刷新")
					}
				}
				if err := removeConfiguredFromSnapshot(snapshot, t.Key, t.Provider, true); err != nil {
					return false, err
				}
			}
			origin := ""
			if provider != t.Provider {
				origin = t.Provider
			} else if err := replaceRoutingGroupMembers(snapshot, provider, func(names []string, model string) []string {
				if _, kept := t.Models[model]; !kept {
					return withoutProvider(names, provider)
				}
				return names
			}); err != nil {
				return false, err
			}
			add(t.Key, provider, origin)
			public, err := importPublicModels(nil, t.Models)
			if err != nil {
				return false, err
			}
			doc["provider"] = provider
			doc["model"] = importModelDefinition(nil, t.Models)
			raw, _ := json.Marshal(doc)
			base, _ := doc["base_url"].(string)
			secret := "__full_definition__"
			if ks := providerKeys(doc["api"]); len(ks) > 0 {
				secret = ks[0]
			}
			for i := range snapshot.Rules {
				r := &snapshot.Rules[i]
				if r.Model != "" && (r.KeyID == "" || r.KeyID == t.Key) {
					if _, kept := t.Models[r.Model]; !kept {
						r.Order = withoutProvider(r.Order, provider)
						r.Disabled = withoutProvider(r.Disabled, provider)
					}
				}
			}
			next := []retainedChannel{}
			for _, old := range snapshot.Channels {
				if old.Provider == provider && old.KeyID != t.Key {
					return false, errors.New("渠道不属于当前 API key")
				}
				if old.Provider != provider {
					next = append(next, old)
				}
			}
			snapshot.Channels = append(next, retainedChannel{Provider: provider, KeyID: t.Key, Base: base, Key: secret, Models: public, Definition: raw})
			delete(snapshot.Settings, provider)
		}
		if in.Part != "positions" {
			rows := []batchCatalogRow{}
			for _, row := range catalogs[t.Key] {
				if row.Provider != t.Provider {
					rows = append(rows, row)
				}
			}
			if !in.removes(t) {
				for model, up := range t.Models {
					rows = append(rows, batchCatalogRow{Provider: provider, Model: model, Upstream: up})
				}
			}
			catalogs[t.Key] = rows
		}
		if !in.removes(t) {
			for model := range t.Models {
				if _, existed := t.Current[model]; !existed {
					publish[t.Key] = append(publish[t.Key], model)
				}
			}
			for model, pos := range t.Positions {
				moves[t.Key] = append(moves[t.Key], routeMove{Provider: provider, Model: model, Position: pos})
			}
		}
	}
	if len(firstChannels) > 0 {
		if err := appendFirstImportRoutes(snapshot, in.FirstImportKey, catalogs, moves, firstChannels); err != nil {
			return false, err
		}
		for _, channel := range firstChannels {
			add(in.FirstImportKey, channel.Provider, "")
			publish[in.FirstImportKey] = append(publish[in.FirstImportKey], channel.Models...)
		}
		changedKeys[in.FirstImportKey], changed = true, true
	}
	groups, err := readAssignedRouteOrders(*snapshot)
	if err != nil {
		return false, err
	}
	keys := slices.Sorted(maps.Keys(moves))
	for _, key := range keys {
		if !changedKeys[key] {
			delete(moves, key)
			continue
		}
		ms := moves[key]
		rows := []routeMove{}
		for _, row := range catalogs[key] {
			rows = append(rows, routeMove{Provider: row.Provider, Model: row.Model})
		}
		if err := applyAssignedRouteMoves(snapshot, groups, key, rows, ms, additions[key]); err != nil {
			return false, err
		}
	}
	groups.save(snapshot)
	for key, models := range publish {
		if err := publishManagedImports(snapshot, key, models); err != nil {
			return false, err
		}
	}
	if len(snapshot.Rules) > 128 {
		compactBatchRouteRules(snapshot, catalogs, moves)
	}
	return changed, nil
}
