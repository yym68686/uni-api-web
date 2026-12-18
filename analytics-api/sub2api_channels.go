package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type subChannelRef struct {
	RawRate         *float64
	Published       map[string]subUnitPrices
	PublishedAt     int64
	RateCoefficient float64
	AccountName     string
	ObservedRates   map[string]subObservedRate
	Account         string
	Group           int64
	RoutingKey      int64
	Name            string
	Base            string
	Rate            *float64
}
type subInstalledChannel struct {
	ServiceTierScope   string            `json:"service_tier_scope,omitempty"`
	ServiceTierRouting map[string]string `json:"service_tier_routing,omitempty"`
	Protocol           string            `json:"protocol,omitempty"`
	Engine             string            `json:"engine,omitempty"`
	EngineMode         string            `json:"engine_mode,omitempty"`
	ModelMappings      map[string]string `json:"model_mappings,omitempty"`
	Fingerprint        string            `json:"-"`
	Kind               string            `json:"kind,omitempty"`
	BindingStatus      string            `json:"binding_status,omitempty"`
	BindingCheckedAt   int64             `json:"binding_checked_at,omitempty"`
	BoundKeys          []subBoundKey     `json:"bound_keys,omitempty"`
	Base               string            `json:"base"`
	AccountID          string            `json:"account_id"`
	GroupID            int64             `json:"group_id"`
	SourceID           string            `json:"source_id"`
	SourceName         string            `json:"source_name"`
	KeyID              string            `json:"api_key_id"`
	KeyPosition        int               `json:"key_position"`
	KeyPrefix          string            `json:"key_prefix"`
	Provider           string            `json:"provider"`
	Name               string            `json:"name"`
	Models             []string          `json:"models"`
	Positions          map[string]int    `json:"positions"`
	Revision           string            `json:"revision"`
	Manageable         bool              `json:"manageable"`

	SiteAddressMismatch bool `json:"site_address_mismatch,omitempty"`
}
type subGatewayControls struct {
	Revision   string `json:"revision"`
	Manageable bool   `json:"temporary_channel_management"`
	Temporary  []struct {
		Provider        string   `json:"provider"`
		IdentityChanged bool     `json:"identity_changed"`
		KeyID           string   `json:"api_key_id"`
		Models          []string `json:"models"`
	} `json:"temporary_channels"`
	Rules []struct {
		KeyID string   `json:"api_key_id"`
		Model string   `json:"model"`
		Order []string `json:"order"`
	} `json:"rules"`
}

func decodeMap(value any, out any) error {
	raw, e := json.Marshal(value)
	if e != nil {
		return e
	}
	return json.Unmarshal(raw, out)
}

func subChannelDisplayName(account string, billing []byte, coefficients ...float64) string {
	var b subBilling
	rate := "未知倍率"
	if json.Unmarshal(billing, &b) == nil && b.Rate != nil {
		coefficient := float64(1)
		if len(coefficients) > 0 {
			coefficient = siteRateCoefficient(coefficients[0])
		}
		rate = strconv.FormatFloat(adjustedSiteAmount(*b.Rate, coefficient), 'f', -1, 64)
	}
	return account + "-" + rate
}

func (s *controlStore) subChannelRefs(ctx context.Context, owner string) ([]subChannelRef, error) {
	return s.subChannelRefsForAccount(ctx, owner, "")
}

func (s *controlStore) subChannelRefsForAccount(ctx context.Context, owner, accountID string) ([]subChannelRef, error) {
	return s.subChannelRefsForAccountFrom(ctx, s.db, owner, accountID)
}

func (s *controlStore) subChannelRefsForAccountFrom(ctx context.Context, db controlQueryDB, owner, accountID string) ([]subChannelRef, error) {
	rows, e := db.QueryContext(ctx, `SELECT a.id,t.group_id,a.name,t.billing,a.base,a.rate_coefficient,t.routing_key_id FROM console_sub_accounts a JOIN console_sub_targets t ON t.account_id=a.id WHERE a.owner=$1 AND ($2='' OR a.id=$2) ORDER BY a.created_at,t.group_id`, owner, accountID)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	refs := []subChannelRef{}
	for rows.Next() {
		var ref subChannelRef
		var billing []byte
		if e = rows.Scan(&ref.Account, &ref.Group, &ref.Name, &billing, &ref.Base, &ref.RateCoefficient, &ref.RoutingKey); e != nil {
			return nil, e
		}
		ref.AccountName = ref.Name
		ref.Name = subChannelDisplayName(ref.Name, billing, ref.RateCoefficient)
		var b subBilling
		if json.Unmarshal(billing, &b) == nil && b.Rate != nil && *b.Rate >= 0 && !math.IsNaN(*b.Rate) && !math.IsInf(*b.Rate, 0) {
			rate := adjustedSiteAmount(*b.Rate, ref.RateCoefficient)
			ref.Rate = &rate
			b.normalizePublished()
			ref.Published, ref.PublishedAt, ref.RawRate = b.Published, b.PublishedAt, b.Rate
		}
		refs = append(refs, ref)
	}
	return refs, rows.Err()
}
func (s *Service) subInstalledChannels(w http.ResponseWriter, r *http.Request) {
	owner, _ := s.controlUser(r)
	bindingsOnly := summaryView(r) == "bindings"
	accountScope, groupScope := "", int64(0)
	if bindingsOnly {
		accountScope = r.URL.Query().Get("account_id")
		groupText := r.URL.Query().Get("group_id")
		if accountScope != "" || groupText != "" {
			var err error
			groupScope, err = strconv.ParseInt(groupText, 10, 64)
			if accountScope == "" || err != nil || groupScope <= 0 {
				http.Error(w, "请选择有效账号和分组", http.StatusBadRequest)
				return
			}
		}
	}
	if bindingsOnly {
		r = r.WithContext(managementTraceContext(r.Context()))
	}
	stages := newManagementReadTimeline(r.Context(), "bindings_refs")
	defer stages.finish()
	refs, e := s.control.subChannelRefs(r.Context(), owner)
	if e != nil {
		http.Error(w, "渠道关联读取失败", 503)
		return
	}
	rateTime := time.Now()
	var observed map[string]map[string]subObservedRate
	var business map[subBusinessRateKey]map[string]subObservedRate
	var observedErr, businessErr error
	var rateRead sync.WaitGroup
	if !bindingsOnly {
		// Rate evidence is optional. Budget it separately from the live
		// channel bindings so slow billing cannot hide names and wallets.
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		rateRead.Add(2)
		go func() {
			defer rateRead.Done()
			observed, observedErr = s.control.subObservedRates(ctx, owner)
		}()
		go func() {
			defer rateRead.Done()
			business, businessErr = s.control.subBusinessRates(ctx, owner, rateTime)
		}()
		defer func() {
			cancel()
			rateRead.Wait()
		}()
	}
	stages.next("bindings_sources")
	sources, e := s.control.listSources(r.Context())
	if e != nil {
		http.Error(w, "来源列表读取失败", 503)
		return
	}
	if sourceID := r.URL.Query().Get("source_id"); sourceID != "" {
		selected := sources[:0]
		for _, source := range sources {
			if source.ID == sourceID {
				selected = append(selected, source)
			}
		}
		sources = selected
		if len(sources) == 0 {
			http.Error(w, "来源不存在", http.StatusNotFound)
			return
		}
	}
	type sourceResult struct {
		Data        []subInstalledChannel
		Labels      map[string]string
		Engines     map[string]string
		EngineModes map[string]string
		Error       string
	}
	results := make([]sourceResult, len(sources))
	stages.next("bindings_gateways")
	var configured []subInstalledChannel
	var bindingErr error
	var bindingRead sync.WaitGroup
	if bindingsOnly {
		// This read uses only the owner and the pool, not gateway results. Both
		// branches start after source validation and finish before merging. Do
		// not fail fast: preserve gateway observations and the existing 503 on
		// a configured-binding error, even when its read completes first.
		bindingRead.Add(1)
		go func() {
			defer bindingRead.Done()
			defer managementReadSpan(r.Context(), "bindings_configured_read")()
			configured, bindingErr = s.configuredBindings(r.Context(), owner)
		}()
	}
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, source := range sources {
		wg.Add(1)
		go func(i int, source sourceView) {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-r.Context().Done():
				return
			}
			defer func() { <-slots }()
			src, err := s.control.source(r.Context(), source.ID)
			if err != nil {
				results[i].Error = source.Name
				return
			}
			if s.skipUnavailableObservation(src) {
				results[i].Error = source.Name
				return
			}
			var stateMap, keysMap, catalogMap map[string]any
			var stateErr, keysErr error
			var readers sync.WaitGroup
			readers.Add(3)
			go func() {
				defer readers.Done()
				defer managementReadSpan(r.Context(), "bindings_gateway_controls")()
				stateMap, _, stateErr = subGateway(r.Context(), src, "GET", "/v1/channel-controls", nil)
			}()
			go func() {
				defer readers.Done()
				defer managementReadSpan(r.Context(), "bindings_gateway_keys")()
				keysMap, _, keysErr = fetchSource(r.Context(), src, "/v1/api-keys", url.Values{"scope": {"internal"}})
			}()
			go func() {
				defer readers.Done()
				defer managementReadSpan(r.Context(), "bindings_gateway_catalog")()
				catalogMap, _, _ = fetchSource(r.Context(), src, "/v1/model-channels", url.Values{"endpoint": {"all"}, "stream": {"all"}})
			}()
			readers.Wait()
			s.observeSourceFailure(r.Context(), src, stateErr)
			s.observeSourceFailure(r.Context(), src, keysErr)
			if stateErr != nil || keysErr != nil {
				results[i].Error = source.Name
				return
			}
			var state subGatewayControls
			var keys []struct {
				ID       string `json:"key_id"`
				Prefix   string `json:"prefix"`
				Position int    `json:"position"`
			}
			if decodeMap(stateMap, &state) != nil || decodeMap(keysMap["data"], &keys) != nil {
				results[i].Error = source.Name
				return
			}
			var modelRows []struct {
				Provider   string `json:"provider"`
				Model      string `json:"model"`
				Upstream   string `json:"upstream_model"`
				Engine     string `json:"engine"`
				EngineMode string `json:"engine_mode"`
			}
			_ = decodeMap(catalogMap["data"], &modelRows)
			mappings := map[string]map[string]string{}
			engines := map[string]string{}
			engineModes := map[string]string{}
			catalogCopies := map[string]bool{}
			catalogImports := map[string]bool{}
			for _, row := range modelRows {
				engines[row.Provider] = row.Engine
				engineModes[row.Provider] = row.EngineMode
				if !bindingsOnly && isConfiguredCopyID(row.Provider) {
					catalogCopies[row.Provider] = true
				} else if !bindingsOnly && generatedSubProvider(row.Provider) {
					catalogImports[row.Provider] = true
				}
				if row.Upstream != "" && row.Upstream != row.Model {
					if mappings[row.Provider] == nil {
						mappings[row.Provider] = map[string]string{}
					}
					mappings[row.Provider][row.Model] = row.Upstream
				}
			}
			results[i].Engines = engines
			results[i].EngineModes = engineModes
			labels := map[string]string{}
			keyIDs := make([]string, 0, len(keys))
			keyLabels := map[string]struct {
				Prefix   string
				Position int
			}{}
			for _, key := range keys {
				keyIDs = append(keyIDs, key.ID)
				keyLabels[key.ID] = struct {
					Prefix   string
					Position int
				}{key.Prefix, key.Position}
			}
			if !bindingsOnly {
				maps.Copy(labels, subImportDisplayLabels(maps.Keys(catalogImports), keyIDs, refs))
				for provider, name := range s.observationCopyLabels(r.Context(), src, state, keyIDs, catalogCopies) {
					labels[provider] = name
				}
			}
			endLookup := managementReadSpan(r.Context(), "bindings_owned_lookup")
			lookup := subInstalledChannelRefs(state, refs, keyIDs)
			endLookup()
			if managementTraceEnabled(r.Context()) {
				log.Printf("management_bindings_lookup refs=%d keys=%d temporary=%d retained=%d request_id=%s", len(refs), len(keyIDs), len(state.Temporary), len(lookup), consoleRequestID(r.Context()))
			}
			results[i].Labels = labels
			channelPositions := subChannelPositionsForOwned(state, lookup)
			for channelIndex, p := range state.Temporary {
				if p.IdentityChanged {
					continue
				}
				ref, ok := lookup[p.Provider]
				if !ok {
					continue
				}
				labels[p.Provider] = ref.Name
				positions := channelPositions[channelIndex]
				kl := keyLabels[p.KeyID]
				protocol := providerProtocol(p.Provider)
				if protocol == "" {
					for _, spec := range channelProtocols {
						if spec.Engine == engines[p.Provider] {
							protocol = spec.Protocol
						}
					}
				}
				results[i].Data = append(results[i].Data, subInstalledChannel{Protocol: protocol, Engine: engines[p.Provider], EngineMode: engineModes[p.Provider], ModelMappings: mappings[p.Provider], Base: ref.Base, AccountID: ref.Account, GroupID: ref.Group, SourceID: src.ID, SourceName: src.Name, KeyID: p.KeyID, KeyPosition: kl.Position, KeyPrefix: kl.Prefix, Provider: p.Provider, Name: ref.Name, Models: p.Models, Positions: positions, Revision: state.Revision, Manageable: state.Manageable})
			}
		}(i, source)
	}
	wg.Wait()
	stages.next("bindings_configured")
	data := []subInstalledChannel{}
	labels := map[string]map[string]string{}
	unavailable := []string{}
	for i, result := range results {
		if result.Error != "" {
			unavailable = append(unavailable, result.Error)
		}
		data = append(data, result.Data...)
		if result.Labels != nil {
			labels[sources[i].ID] = result.Labels
		}
	}
	if bindingsOnly {
		bindingRead.Wait()
	} else {
		// Keep the complete billing view's original read order.
		configured, bindingErr = s.configuredBindings(r.Context(), owner)
	}
	if bindingErr != nil {
		http.Error(w, "配置渠道关联读取失败", 503)
		return
	}
	seen := map[string]bool{}
	for _, c := range data {
		seen[c.SourceID+"\n"+c.Provider] = true
	}
	for _, c := range configured {
		if sourceID := r.URL.Query().Get("source_id"); sourceID != "" && c.SourceID != sourceID {
			continue
		}
		if !seen[c.SourceID+"\n"+c.Provider] {
			for i, source := range sources {
				if source.ID == c.SourceID {
					c.Engine = results[i].Engines[c.Provider]
					c.EngineMode = results[i].EngineModes[c.Provider]
					break
				}
			}
			data = append(data, c)
			if c.Name != c.Provider {
				if labels[c.SourceID] == nil {
					labels[c.SourceID] = map[string]string{}
				}
				labels[c.SourceID][c.Provider] = c.Name
			}
		}
	}
	sort.Slice(data, func(i, j int) bool {
		if data[i].SourceID != data[j].SourceID {
			return data[i].SourceID < data[j].SourceID
		}
		return data[i].KeyID+data[i].Provider < data[j].KeyID+data[j].Provider
	})
	stages.next("bindings_encode")
	if bindingsOnly {
		if accountScope != "" {
			// Apply the dialog's existing filter AFTER the complete owned read
			// and merge. Never narrow binding discovery: that could turn an
			// ambiguous credential match into a false unique match. Source
			// failures and all retained binding/revision fields stay unchanged.
			before := len(data)
			data, labels = subGroupImportBindings(data, labels, accountScope, groupScope)
			log.Printf("management_bindings_scope total=%d retained=%d request_id=%s", before, len(data), consoleRequestID(r.Context()))
		}
		writeJSON(w, 200, map[string]any{"data": data, "labels": labels, "unavailable_sources": unavailable, "scope_source_id": r.URL.Query().Get("source_id")})
		return
	}
	rateRead.Wait()
	if observedErr != nil {
		observed = nil
	}
	if businessErr != nil {
		business = nil
	}
	for i := range refs {
		ref := &refs[i]
		rates := observed[qualityGroupID(ref.Account, ref.Group)]
		if len(rates) == 0 || siteRateCoefficient(ref.RateCoefficient) == 1 {
			ref.ObservedRates = rates
			continue
		}
		ref.ObservedRates = make(map[string]subObservedRate, len(rates))
		for model, rate := range rates {
			rate.Rate = adjustedSiteAmount(rate.Rate, ref.RateCoefficient)
			ref.ObservedRates[model] = rate
		}
	}
	response := map[string]any{"data": data, "labels": labels, "multipliers": subChannelMultipliers(data, refs, false), "group_multipliers": subChannelMultipliers(data, refs, true), "model_billing": subChannelModelRates(data, refs, business, rateTime), "unavailable_sources": unavailable}
	if observedErr != nil || businessErr != nil {
		response["billing_rates_unavailable"] = true
		log.Printf("event=channel_billing_rates_unavailable observed_class=%s business_class=%s request_id=%s", databaseErrorClass(observedErr), databaseErrorClass(businessErr), consoleRequestID(r.Context()))
	}
	writeJSON(w, 200, response)
}

// Match Sub2apiImport's installed/configured selection exactly. The new scope
// only reduces its response; billing readers and unscoped clients keep the full
// listing. A matched configured provider retains ALL its members for edits.
func subGroupImportBindings(data []subInstalledChannel, labels map[string]map[string]string, account string, group int64) ([]subInstalledChannel, map[string]map[string]string) {
	out := []subInstalledChannel{}
	selectedLabels := map[string]map[string]string{}
	for _, item := range data {
		matches := item.AccountID == account && item.GroupID == group
		if item.Kind == "configured" {
			matches = false
			if item.BindingStatus == "matched" {
				for _, bound := range item.BoundKeys {
					if bound.AccountID == account && bound.GroupID == group {
						matches = true
						break
					}
				}
			}
		}
		if !matches {
			continue
		}
		out = append(out, item)
		if label, found := labels[item.SourceID][item.Provider]; found {
			if selectedLabels[item.SourceID] == nil {
				selectedLabels[item.SourceID] = map[string]string{}
			}
			selectedLabels[item.SourceID][item.Provider] = label
		}
	}
	return out, selectedLabels
}

// Reuse saved billing metadata; sorting must not query upstreams or infer a
// multiplier from a user-editable channel name. Mixed or unbound keys are unknown.
func subChannelMultipliers(channels []subInstalledChannel, refs []subChannelRef, raw bool) map[string]map[string]*float64 {
	type group struct {
		account string
		id      int64
	}
	rates := map[group]*float64{}
	for _, ref := range refs {
		rate := ref.Rate
		if raw {
			rate = ref.RawRate
		}
		rates[group{ref.Account, ref.Group}] = subValidCost(rate)
	}
	out := map[string]map[string]*float64{}
	for _, channel := range channels {
		var rate *float64
		if channel.Kind != "configured" {
			rate = rates[group{channel.AccountID, channel.GroupID}]
		} else if channel.BindingStatus == "matched" {
			for i, key := range channel.BoundKeys {
				value := rates[group{key.AccountID, key.GroupID}]
				if value == nil || (i > 0 && rate != nil && *value != *rate) {
					rate = nil
					break
				}
				rate = value
			}
		}
		if out[channel.SourceID] == nil {
			out[channel.SourceID] = map[string]*float64{}
		}
		if previous, ok := out[channel.SourceID][channel.Provider]; ok && (previous == nil || rate == nil || *previous != *rate) {
			rate = nil
		}
		out[channel.SourceID][channel.Provider] = rate
	}
	return out
}
func (s *Service) subManageChannel(w http.ResponseWriter, r *http.Request) {
	var in subImportInput
	if !decodeConfiguration(w, r, &in) {
		return
	}
	owner, _ := s.controlUser(r)
	if in.Action != "delete" && in.Action != "replace" {
		http.Error(w, "无效操作", 400)
		return
	}
	var owned bool
	if s.control.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM console_sub_accounts a JOIN console_sub_targets t ON t.account_id=a.id WHERE a.id=$1 AND t.group_id=$2 AND a.owner=$3)`, in.AccountID, in.GroupID, owner).Scan(&owned) != nil || !owned {
		http.Error(w, "分组不存在", 404)
		return
	}
	key, e := subRawKey(in.SourceID, in.KeyID)
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	src, e := s.control.source(r.Context(), in.SourceID)
	if e != nil {
		http.Error(w, "来源不存在", 404)
		return
	}
	ctx, cancel := controlWriteContext(w, r, 45*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	unlock := s.waitControlHTTP(w, ctx, src.ID, "修改")
	if unlock == nil {
		return
	}
	defer unlock()
	stateMap, e := s.reconcileControls(r.Context(), src)
	status := 409
	if e != nil {
		http.Error(w, e.Error(), status)
		return
	}
	var state subGatewayControls
	if decodeMap(stateMap, &state) != nil {
		http.Error(w, "来源状态无效", 502)
		return
	}
	if !state.Manageable {
		http.Error(w, "来源尚未支持编辑和删除，请更新 uni-api", 400)
		return
	}
	if state.Revision != in.Revision {
		http.Error(w, "临时渠道状态已变化，请刷新后重试", 409)
		return
	}
	provider := subProviderName(in.AccountID, in.GroupID, key)
	if in.Provider != "" {
		if !matchesSubProvider(in.Provider, in.AccountID, in.GroupID, key) {
			http.Error(w, "接入不属于所选分组", 400)
			return
		}
		provider = in.Provider
	}
	found := false
	for _, p := range state.Temporary {
		if p.KeyID != key {
			continue
		}
		// An older client only sends the group and key. Never let that
		// accidentally delete a sibling of the selected protocol channel.
		if in.Action == "delete" && in.Provider == "" && strings.HasPrefix(p.Provider, provider+"--") {
			http.Error(w, "该分组包含独立的协议渠道，请刷新页面后重试", 409)
			return
		}
		if p.Provider == provider && !p.IdentityChanged {
			found = true
		}
	}
	if !found {
		http.Error(w, "找不到此临时渠道，或渠道身份已变化，请刷新后核对", 404)
		return
	}
	if in.Action == "replace" {
		if _, err := importPublicModels(in.Models, in.ModelMappings); err != nil || in.Position < 1 || in.Position > 1025 {
			http.Error(w, "请选择模型和有效位置", 400)
			return
		}
		var actual []batchCatalogRow
		catalog, _, readErr := fetchInternalModelChannels(r.Context(), src, key)
		if readErr != nil || decodeMap(catalog["data"], &actual) != nil {
			http.Error(w, "当前路由读取失败", 503)
			return
		}
		current := map[string]string{}
		retainedProtocols := map[string]string{}
		for _, row := range actual {
			if row.Provider == provider {
				up := row.Upstream
				if up == "" {
					up = row.Model
				}
				current[row.Model] = up
				for _, spec := range channelProtocols {
					if spec.Engine == row.Engine {
						retainedProtocols[up] = spec.Protocol
					}
				}
			}
		}
		if e = s.validateSiteModelChanges(r.Context(), in.AccountID, in.GroupID, current, publicChannelModels(in.Models, in.ModelMappings)); e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		if in.Protocols == nil {
			in.Protocols = map[string]string{}
		}
		for model, protocol := range retainedProtocols {
			if in.Protocols[model] == "" {
				in.Protocols[model] = protocol
			}
		}
		protocols, err := s.importProtocols(r.Context(), in.AccountID, in.GroupID, importUpstreamModels(in.Models, in.ModelMappings), in.Protocols)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		in.Protocols = protocols
	}
	mutation := map[string]any{"action": in.Action, "revision": in.Revision, "api_key_id": key, "provider": provider}
	// Delete has no model/position payload. A nil Go slice becomes JSON null,
	// which the gateway rejects when decoding its Vec<String> before dispatch.
	if in.Action == "replace" {
		mutation["models"] = in.Models
		mutation["position"] = in.Position
	}
	var applied map[string]any
	var snapshot retainedSnapshot
	if in.Action == "replace" {
		if stateMap["automatic_engine"] != true {
			http.Error(w, "来源尚不支持按地址自动识别引擎，请更新 uni-api", 400)
			return
		}
		snapshot, status, e = s.readImportSnapshot(r.Context(), src, stateMap, in.Revision, true)
		if e == nil {
			var document map[string]any
			document, status, e = s.importProviderDocument(r.Context(), src, snapshot, provider, in.Revision)
			if e == nil {
				e = errors.New("渠道定义已变化，请刷新重试")
				status = 409
				for _, old := range snapshot.Channels {
					if old.Provider == provider {
						before := old.Models
						var parts []protocolPartition
						parts, e = partitionChannelModels(publicChannelModels(in.Models, in.ModelMappings), in.Protocols)
						if e != nil {
							status = 400
							break
						}
						var channels []retainedChannel
						channels, e = splitProtocolChannel(&snapshot, old, document, parts)
						if e != nil {
							break
						}
						for _, channel := range channels {
							snapshot, status, e = s.prepareImportSnapshot(r.Context(), src, snapshot, channel, in.Position, protocolPositions(channel.Models, in.Positions), provider)
							if e != nil {
								break
							}
							if e = publishManagedImports(&snapshot, channel.KeyID, addedModels(channel.Models, before)); e != nil {
								status = 409
								break
							}
						}
						if e == nil {
							admin := src
							if src.ConfigKey != "" {
								admin.Key = src.ConfigKey
							}
							applied, status, e = subGateway(r.Context(), admin, "POST", "/v1/channel-controls/restore", map[string]any{"revision": in.Revision, "snapshot": snapshot})
						}
						break
					}
				}
			}
		}
	} else {
		applied, status, e = subGateway(r.Context(), src, "POST", "/v1/temporary-channels", mutation)
	}
	if e != nil {
		http.Error(w, e.Error(), status)
		return
	}
	var saveErr error
	if in.Action == "replace" {
		saveErr = s.saveLiveControlsSnapshot(r.Context(), src, applied, snapshot)
	} else {
		saveErr = s.saveLiveControls(r.Context(), src, applied)
	}
	if saveErr != nil {
		err := saveErr
		retentionFailure(w, err)
		return
	}
	message := "临时渠道已删除"
	if in.Action == "replace" {
		message = "临时渠道已更新"
	}
	writeJSON(w, 200, map[string]any{"message": message, "revision": applied["revision"]})
}
