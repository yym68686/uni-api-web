package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"sync"
	"time"
)

type managementChannel struct {
	subInstalledChannel
	GroupTierResults map[string]map[string]subTierProbe `json:"group_tier_results,omitempty"`
	Engine           string                             `json:"engine"`
	ProtocolOptions  *[]string                          `json:"upstream_protocol_options,omitempty"`
	AccountIDs       []string                           `json:"account_ids"`
	ProbeFingerprint string                             `json:"probe_fingerprint"`
	CredentialCount  int                                `json:"credential_count,omitempty"`
}

type managementModel struct {
	Provider        string    `json:"provider"`
	Model           string    `json:"model"`
	Upstream        string    `json:"upstream_model"`
	Engine          string    `json:"engine"`
	EngineMode      string    `json:"engine_mode"`
	Protocol        string    `json:"upstream_protocol,omitempty"`
	ProtocolOptions *[]string `json:"upstream_protocol_options,omitempty"`
}
type managementProvider struct {
	ServiceTierScope   string            `json:"service_tier_scope,omitempty"`
	ServiceTierRouting map[string]string `json:"service_tier_routing,omitempty"`
	Base               string            `json:"base"`
	Fingerprint        string            `json:"fingerprint"`
	ProbeFingerprint   string            `json:"probe_fingerprint"`
	CredentialCount    int               `json:"credential_count,omitempty"`
}
type managementSnapshot struct {
	Rows           []managementModel             `json:"rows"`
	Providers      map[string]managementProvider `json:"providers"`
	Copies         map[string]bool               `json:"copies"`
	CopyKeys       map[string]string             `json:"copy_keys,omitempty"`
	TierImportKeys map[string]string             `json:"tier_import_keys"`
	CheckedAt      int64                         `json:"checked_at"`
	Identity       string                        `json:"identity"`
}

func managementProviderEvidence(src controlSource, p configuredProvider) managementProvider {
	keys := configuredKeyHashes(p)
	hashes, _ := json.Marshal(keys)
	base := subBindingSite(p.Base)
	return managementProvider{
		ServiceTierScope:   serviceTierScope(src, p.ServiceTierScope),
		ServiceTierRouting: p.ServiceTierRouting,
		Base:               base,
		Fingerprint:        tokenHash(controlTarget(src) + "\n" + p.Provider + "\n" + base + "\n" + string(hashes)),
		ProbeFingerprint:   configuredProbeFingerprint(src, p),
		CredentialCount:    len(keys),
	}
}

func loadManagementSnapshot(ctx context.Context, src controlSource) (managementSnapshot, error) {
	var catalog map[string]any
	var providers []configuredProvider
	var controls map[string]any
	var catalogErr error
	var readers sync.WaitGroup
	readers.Add(3)
	go func() {
		defer readers.Done()
		catalog, _, catalogErr = fetchSource(ctx, src, "/v1/model-channels", url.Values{"endpoint": {"all"}, "stream": {"all"}})
	}()
	// Result sharing needs the current credential identity of imported channels
	// too. Binding discovery still uses configuredProviders and its own filter.
	go func() { defer readers.Done(); providers, _ = effectiveProviders(ctx, src, true) }()
	go func() {
		defer readers.Done()
		controls, _, _ = subGateway(ctx, src, "GET", "/v1/channel-controls", nil)
	}()
	readers.Wait()
	result := managementSnapshot{Rows: []managementModel{}, Providers: map[string]managementProvider{}, Copies: map[string]bool{}, CheckedAt: time.Now().Unix(), Identity: controlTarget(src)}
	if catalogErr != nil {
		return result, catalogErr
	}
	if err := decodeMap(catalog["data"], &result.Rows); err != nil {
		return result, err
	}
	for _, p := range providers {
		result.Providers[p.Provider] = managementProviderEvidence(src, p)
	}
	var live subGatewayControls
	if controls != nil && decodeMap(controls, &live) == nil {
		result.TierImportKeys = tierImportKeys(live, providers)
	}
	result.CopyKeys = configuredCopyCallers(live, nil)
	for _, c := range live.Temporary {
		for _, p := range providers {
			if c.Provider == configuredImportName(p.Provider, c.KeyID) {
				result.Copies[c.Provider] = true
				break
			}
		}
	}
	return result, nil
}

func (s *Service) saveManagementSnapshot(ctx context.Context, source string, snapshot managementSnapshot) error {
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	_, err = s.control.db.ExecContext(ctx, `INSERT INTO console_channel_management_snapshots(source_id,catalog,checked_at) VALUES($1,$2,$3)
 ON CONFLICT(source_id) DO UPDATE SET catalog=excluded.catalog,checked_at=excluded.checked_at`, source, string(raw), snapshot.CheckedAt)
	return err
}

func (s *Service) managementSnapshots(ctx context.Context) (map[string]managementSnapshot, error) {
	rows, err := s.control.db.QueryContext(ctx, `SELECT source_id,catalog FROM console_channel_management_snapshots`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]managementSnapshot{}
	for rows.Next() {
		var source string
		var raw []byte
		if err = rows.Scan(&source, &raw); err != nil {
			return nil, err
		}
		var snapshot managementSnapshot
		if err = json.Unmarshal(raw, &snapshot); err != nil {
			return nil, err
		}
		out[source] = snapshot
	}
	return out, rows.Err()
}

// Read the gateway catalog, not historical traffic: unused configured channels
// must be manageable too. Account enrichment uses the durable key bindings.
func (s *Service) channelManagement(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("view") == "service-tiers" {
		s.serviceTierInventory(w, r)
		return
	}
	owner, _ := s.controlUser(r)
	bindings, err := s.configuredBindings(r.Context(), owner)
	if err != nil {
		http.Error(w, "渠道绑定读取失败", 503)
		return
	}
	accounts, err := s.bindingAccounts(r.Context())
	if err != nil {
		http.Error(w, "账号读取失败", 503)
		return
	}
	refs, _ := s.control.subChannelRefs(r.Context(), owner)
	sources, err := s.control.listSources(r.Context())
	if err != nil {
		http.Error(w, "来源读取失败", 503)
		return
	}
	snapshots, err := s.managementSnapshots(r.Context())
	if err != nil {
		http.Error(w, "渠道目录读取失败", 503)
		return
	}
	lookup := map[string]subInstalledChannel{}
	for _, binding := range bindings {
		lookup[binding.SourceID+"\n"+binding.Provider] = binding
	}
	data := []managementChannel{}
	unavailable := []string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, source := range sources {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-r.Context().Done():
				return
			}
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			defer cancel()
			src, e := s.control.source(ctx, id)
			snapshot, cached := snapshots[id]
			cached = cached && snapshot.Identity == controlTarget(src)
			if e == nil && !cached {
				if s.skipUnavailableObservation(src) {
					mu.Lock()
					unavailable = append(unavailable, source.Name)
					mu.Unlock()
					return
				}
				snapshot, e = loadManagementSnapshot(ctx, src)
				s.observeSourceFailure(r.Context(), src, e)
			}
			var copyLabels map[string]string
			if e == nil {
				var keys []string
				for _, row := range snapshot.Rows {
					if !snapshot.Copies[row.Provider] && generatedSubProvider(row.Provider) {
						directory, _ := s.savedImportKeys(ctx, src)
						for _, key := range directory {
							keys = append(keys, key.ID)
						}
						break
					}
				}
				copyLabels, _ = readManagementProviderLabels(ctx, s.control.db, src, snapshot, keys, refs)
			}
			mu.Lock()
			defer mu.Unlock()
			if e != nil {
				unavailable = append(unavailable, source.Name)
				return
			}
			if cached && time.Since(time.Unix(snapshot.CheckedAt, 0)) > 5*time.Minute {
				unavailable = append(unavailable, source.Name)
			}
			data = append(data, assembleManagementChannels(src, snapshot, lookup, accounts, owner, copyLabels)...)
		}(source.ID)
	}
	wg.Wait()
	sort.Slice(data, func(i, j int) bool {
		return data[i].SourceID+"\n"+data[i].Provider < data[j].SourceID+"\n"+data[j].Provider
	})
	writeJSON(w, 200, map[string]any{"data": data, "unavailable_sources": unavailable})
}

// Include key-owned copies here: observation rows address the actual serving
// provider, whereas management groups or hides some of those copies.
func (s *Service) serviceTierInventory(w http.ResponseWriter, r *http.Request) {
	owner, _ := s.controlUser(r)
	refs, err := s.control.subChannelRefs(r.Context(), owner)
	if err != nil {
		http.Error(w, "档位分组读取失败", 503)
		return
	}
	sources, err := s.control.listSources(r.Context())
	if err != nil {
		http.Error(w, "来源列表读取失败", 503)
		return
	}
	snapshots, err := s.managementSnapshots(r.Context())
	if err != nil {
		http.Error(w, "档位渠道读取失败", 503)
		return
	}
	data := []managementChannel{}
	unavailable := []string{}
	var mu sync.Mutex
	var workers sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, source := range sources {
		workers.Add(1)
		go func() {
			defer workers.Done()
			select {
			case slots <- struct{}{}:
			case <-r.Context().Done():
				return
			}
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			defer cancel()
			src, err := s.control.source(ctx, source.ID)
			snapshot, cached := snapshots[source.ID]
			if err == nil && (!cached || snapshot.TierImportKeys == nil || snapshot.Identity != controlTarget(src) || time.Since(time.Unix(snapshot.CheckedAt, 0)) > time.Minute) {
				snapshot, err = loadManagementSnapshot(ctx, src)
			}
			var members []managementChannel
			if err == nil {
				snapshot.Copies = nil
				members = assembleManagementChannels(src, snapshot, nil, nil, "", nil)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				unavailable = append(unavailable, source.ID)
				return
			}
			for _, member := range members {
				if member.ServiceTierScope != "" {
					// Resolve group identity after all workers finish. Never
					// publish the saved site or caller ID with tier evidence.
					member.KeyID = snapshot.TierImportKeys[member.Provider]
					data = append(data, member)
				}
			}
		}()
	}
	workers.Wait()
	if err := s.addObservationGroupTiers(r.Context(), data, refs); err != nil {
		http.Error(w, "档位分组检测结果读取失败", 503)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"data": data, "unavailable_sources": unavailable})
}

type channelRoute struct {
	Protocol       string `json:"upstream_protocol,omitempty"`
	EngineOrigin   string `json:"engine_origin,omitempty"`
	Engine         string `json:"engine,omitempty"`
	EngineMode     string `json:"engine_mode,omitempty"`
	OriginProvider string `json:"origin_provider,omitempty"`
	Upstream       string `json:"upstream_model"`
	Provider       string `json:"provider"`
	Model          string `json:"model"`
	KeyID          string `json:"api_key_id"`
	KeyPrefix      string `json:"key_prefix"`
	KeyPosition    int    `json:"key_position"`
	Position       int    `json:"position"`
}

// Keep the internal, editable inventory, but only report serving positions
// from the Key's active group when the gateway supports route groups.
func (s *Service) channelRoutes(w http.ResponseWriter, r *http.Request) {
	src, err := s.control.source(r.Context(), r.PathValue("id"))
	if err != nil {
		http.Error(w, "来源不存在", 404)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var (
		raw        map[string]any
		keysErr    error
		state      map[string]any
		stateErr   error
		allCatalog map[string]any
		allErr     error
	)
	var preWG sync.WaitGroup
	preWG.Add(3)
	go func() {
		defer preWG.Done()
		raw, _, keysErr = fetchSource(ctx, src, "/v1/api-keys", url.Values{"scope": {"internal"}})
	}()
	go func() {
		defer preWG.Done()
		state, _, stateErr = subGateway(ctx, src, "GET", "/v1/channel-controls", nil)
	}()
	go func() {
		defer preWG.Done()
		allCatalog, _, allErr = fetchSource(ctx, src, "/v1/model-channels", url.Values{"endpoint": {"all"}, "stream": {"all"}})
	}()
	preWG.Wait()
	var keys []struct {
		ID       string `json:"key_id"`
		Prefix   string `json:"prefix"`
		Position int    `json:"position"`
	}
	if keysErr != nil || decodeMap(raw["data"], &keys) != nil {
		http.Error(w, "API key 列表读取失败", 503)
		return
	}
	data := []channelRoute{}
	if stateErr != nil {
		http.Error(w, "渠道配置读取失败", 503)
		return
	}
	var orders map[string]map[string][]string
	var orderErr error
	var orderWG sync.WaitGroup
	orderWG.Add(1)
	go func() {
		defer orderWG.Done()
		orders, orderErr = routingOrderDirectory(ctx, src, state, true)
	}()
	unavailable := []string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, key := range keys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				mu.Lock()
				unavailable = append(unavailable, key.ID)
				mu.Unlock()
				return
			}
			defer func() { <-slots }()
			catalog, _, e := fetchInternalModelChannels(ctx, src, key.ID)
			var rows []managementModel
			if e == nil {
				e = decodeMap(catalog["data"], &rows)
			}
			mu.Lock()
			defer mu.Unlock()
			if e != nil {
				unavailable = append(unavailable, key.ID)
				return
			}
			positions := map[string]int{}
			seen := map[string]bool{}
			replaced := configuredExcluded(state, key.ID)
			for _, row := range rows {
				if replaced[row.Provider] {
					continue
				}
				unique := row.Provider + "\n" + row.Model
				if seen[unique] {
					continue
				}
				seen[unique] = true
				positions[row.Model]++
				data = append(data, channelRoute{Provider: row.Provider, Model: row.Model, Upstream: row.Upstream, Engine: row.Engine, EngineMode: row.EngineMode, Protocol: row.Protocol, KeyID: key.ID, KeyPrefix: key.Prefix, KeyPosition: key.Position, Position: positions[row.Model]})
			}
		}()
	}
	wg.Wait()
	orderWG.Wait()
	providers := map[string]bool{}
	for _, route := range data {
		providers[route.Provider] = true
	}
	// A source channel can currently belong to no caller key while its imported
	// copy does. Include the unfiltered catalog when resolving copy origins.
	if allErr == nil {
		var channels []struct {
			Provider string `json:"provider"`
		}
		if decodeMap(allCatalog["data"], &channels) == nil {
			for _, channel := range channels {
				providers[channel.Provider] = true
			}
		}
	}
	owner, _ := s.controlUser(r)
	channels, e := s.control.db.QueryContext(ctx, `SELECT id FROM console_custom_channels WHERE owner=$1`, owner)
	if e != nil {
		http.Error(w, "读取渠道失败", 503)
		return
	}
	defer channels.Close()
	for channels.Next() {
		var id string
		if channels.Scan(&id) != nil {
			http.Error(w, "读取渠道失败", 503)
			return
		}
		providers[customProvider(id)] = true
	}
	if channels.Err() != nil {
		http.Error(w, "读取渠道失败", 503)
		return
	}
	origins := map[string]string{}
	for provider := range providers {
		for _, key := range keys {
			origins[configuredImportName(provider, key.ID)] = provider
		}
	}
	for i := range data {
		data[i].OriginProvider = origins[data[i].Provider]
	}
	// A preview can reuse this full per-source catalog instead of fetching
	// channel-options separately for every caller key. Fence the parallel reads
	// with the same live revision; an inconsistent read is display-only.
	endState, _, endErr := subGateway(ctx, src, "GET", "/v1/channel-controls", nil)
	revision, _ := state["revision"].(string)
	consistent := endErr == nil && orderErr == nil && revision != "" && endState["revision"] == revision
	if !consistent && orders != nil {
		orders = nil
		orderErr = errManagementSourceRevision
	}
	rankChannelRoutes(data, orders, orderErr != nil)
	// Classification is optional display metadata. Unavailable evidence never
	// invents a migration candidate or makes the existing route list disappear.
	if consistent {
		owner, _ := s.controlUser(r)
		if snapshot, _, e := s.importSnapshot(ctx, src, state, revision); e == nil {
			if origins, e := s.snapshotEngineOrigins(ctx, src, snapshot, owner); e == nil {
				for i := range data {
					data[i].EngineOrigin = origins[data[i].Provider]
				}
			}
		}
	}
	writeJSON(w, 200, map[string]any{
		"data": data, "unavailable_keys": unavailable,
		"revision": revision, "snapshot_consistent": consistent, "route_orders": orders,
		"route_orders_unavailable": orderErr != nil,
		"manageable":               state["temporary_channel_management"] == true,
		"batch_revisions":          true, "atomic_batch": true, "optimize_batch": true, "checked_at": time.Now().UnixMilli(),
		"legacy_engine_migration": state["automatic_engine"] == true,
	})
}

func rankChannelRoutes(data []channelRoute, orders map[string]map[string][]string, unavailable bool) {
	type scope struct{ key, model string }
	ranks := map[scope]map[string]int{}
	for key, models := range orders {
		for model, providers := range models {
			positions := make(map[string]int, len(providers))
			for index, provider := range providers {
				positions[provider] = index + 1
			}
			ranks[scope{key, model}] = positions
		}
	}
	if orders != nil || unavailable {
		for i := range data {
			row := &data[i]
			row.Position = ranks[scope{row.KeyID, row.Model}][row.Provider]
		}
	}
	sort.SliceStable(data, func(i, j int) bool {
		a, b := data[i], data[j]
		if a.KeyPosition != b.KeyPosition {
			return a.KeyPosition < b.KeyPosition
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		if a.Position == 0 || b.Position == 0 {
			return a.Position != 0
		}
		return a.Position < b.Position
	})
}
