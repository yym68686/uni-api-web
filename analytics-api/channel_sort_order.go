package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"sync"
	"time"
)

type channelSortSelection struct {
	Model     string   `json:"model"`
	Providers []string `json:"providers"`
}
type channelSortChange struct {
	GroupID     string            `json:"group_id,omitempty"`
	Key         string            `json:"api_key_id"`
	KeyPosition int               `json:"key_position"`
	Model       string            `json:"model"`
	Before      []string          `json:"before"`
	After       []string          `json:"after"`
	Upstreams   map[string]string `json:"upstreams"`
}

// The receipt is authenticated with the control store's stable encryption key.
// It contains orders only, never provider credentials. Returning it BEFORE a
// write lets the client recover and undo even if the apply response is lost.
type channelSortReceipt struct {
	Version        int                 `json:"version"`
	Owner          string              `json:"owner"`
	Source         string              `json:"source"`
	Target         string              `json:"target"`
	Revision       string              `json:"revision"`
	ConfigRevision string              `json:"config_revision"`
	BeforeDigest   string              `json:"before_digest"`
	AfterDigest    string              `json:"after_digest"`
	BeforeRules    []retainedRule      `json:"before_rules"`
	AfterRules     []retainedRule      `json:"after_rules"`
	Changes        []channelSortChange `json:"changes"`
}

func sortSnapshotDigest(snapshot retainedSnapshot) string {
	snapshot.Rules = append([]retainedRule{}, snapshot.Rules...)
	sort.Slice(snapshot.Rules, func(i, j int) bool {
		return snapshot.Rules[i].KeyID+"\n"+snapshot.Rules[i].Model < snapshot.Rules[j].KeyID+"\n"+snapshot.Rules[j].Model
	})
	for i := range snapshot.Rules {
		snapshot.Rules[i].Disabled = append([]string{}, snapshot.Rules[i].Disabled...)
		sort.Strings(snapshot.Rules[i].Disabled)
		snapshot.Rules[i].Order = append([]string{}, snapshot.Rules[i].Order...)
	}
	snapshot.Channels = append([]retainedChannel{}, snapshot.Channels...)
	if len(snapshot.Routing) > 0 {
		snapshot.Routing = json.RawMessage(canonicalSettings(snapshot.Routing))
	}
	sort.Slice(snapshot.Channels, func(i, j int) bool { return snapshot.Channels[i].Provider < snapshot.Channels[j].Provider })
	for i := range snapshot.Channels {
		c := &snapshot.Channels[i]
		c.Models = append([]string{}, c.Models...)
		sort.Strings(c.Models)
		var definition any
		if json.Unmarshal(c.Definition, &definition) == nil {
			c.Definition, _ = json.Marshal(definition)
		}
	}
	raw, _ := json.Marshal(snapshot)
	return tokenHash(string(raw))
}

func rewriteChannelSort(snapshot *retainedSnapshot, receipt channelSortReceipt, undo bool) error {
	orders, err := readAssignedRouteOrders(*snapshot)
	if err != nil {
		return err
	}
	for _, change := range receipt.Changes {
		if change.GroupID == "" {
			if orders.keys[change.Key].Models[change.Model] != "" {
				return errors.New("模型已绑定分组，旧排序记录不能覆盖该分组")
			}
			continue
		}
		before, after := change.Before, change.After
		if undo {
			before, after = after, before
		}
		if err := orders.replace(change.Key, change.Model, change.GroupID, before, after); err != nil {
			return err
		}
	}
	orders.save(snapshot)
	return nil
}
func channelSortOrders(rows []batchCatalogRow, selections []channelSortSelection, key string, keyPosition int) ([]channelSortChange, error) {
	orders := map[string][]string{}
	upstreams := map[string]map[string]string{}
	for _, row := range rows {
		if upstreams[row.Model] == nil {
			upstreams[row.Model] = map[string]string{}
		}
		if _, ok := upstreams[row.Model][row.Provider]; ok {
			continue
		}
		up := row.Upstream
		if up == "" {
			up = row.Model
		}
		upstreams[row.Model][row.Provider] = up
		orders[row.Model] = append(orders[row.Model], row.Provider)
	}
	changes := []channelSortChange{}
	seen := map[string]bool{}
	for _, selection := range selections {
		if selection.Model == "" || seen[selection.Model] {
			return nil, errors.New("排序模型无效或重复")
		}
		seen[selection.Model] = true
		providers := map[string]bool{}
		wanted := []string{}
		for _, p := range selection.Providers {
			if p == "" || providers[p] {
				return nil, errors.New("排序渠道无效或重复")
			}
			providers[p] = true
			if _, ok := upstreams[selection.Model][p]; ok {
				wanted = append(wanted, p)
			}
		}
		before := orders[selection.Model]
		after := append([]string{}, before...)
		n := 0
		for i, p := range before {
			if providers[p] {
				after[i] = wanted[n]
				n++
			}
		}
		if reflect.DeepEqual(before, after) || len(wanted) < 2 {
			continue
		}
		changes = append(changes, channelSortChange{Key: key, KeyPosition: keyPosition, Model: selection.Model, Before: before, After: after, Upstreams: upstreams[selection.Model]})
	}
	return changes, nil
}

func setChannelSortRules(snapshot *retainedSnapshot, changes []channelSortChange) {
	for _, change := range changes {
		if change.GroupID != "" {
			continue
		}
		found := false
		for i := range snapshot.Rules {
			if snapshot.Rules[i].KeyID == change.Key && snapshot.Rules[i].Model == change.Model {
				snapshot.Rules[i].Order = append([]string{}, change.After...)
				found = true
				break
			}
		}
		if !found {
			snapshot.Rules = append(snapshot.Rules, retainedRule{KeyID: change.Key, Model: change.Model, Order: append([]string{}, change.After...), Disabled: []string{}})
		}
	}
}
func (s *controlStore) sealChannelSort(receipt channelSortReceipt) (string, error) {
	raw, err := json.Marshal(receipt)
	if err != nil {
		return "", err
	}
	return s.encrypt(string(raw))
}
func (s *controlStore) openChannelSort(token, owner string, src controlSource) (channelSortReceipt, error) {
	var receipt channelSortReceipt
	raw, err := s.decrypt(token)
	if err != nil || json.Unmarshal([]byte(raw), &receipt) != nil || (receipt.Version != 1 && receipt.Version != 2) || receipt.Owner != owner || receipt.Source != src.ID || receipt.Target != controlTarget(src) {
		return receipt, errors.New("排序记录无效或来源身份已变化，请重新预览")
	}
	return receipt, nil
}
func (s *Service) sortCatalog(ctx context.Context, src controlSource, state map[string]any, key string) ([]batchCatalogRow, error) {
	raw, _, err := fetchInternalModelChannels(ctx, src, key)
	var rows []batchCatalogRow
	if err != nil || decodeMap(raw["data"], &rows) != nil {
		return nil, errors.New("实际请求路由读取失败")
	}
	excluded := configuredExcluded(state, key)
	visible := []batchCatalogRow{}
	for _, row := range rows {
		if !excluded[row.Provider] {
			visible = append(visible, row)
		}
	}
	return visible, nil
}

func (s *Service) liveSortCatalog(ctx context.Context, src controlSource, key string) ([]batchCatalogRow, error) {
	raw, _, err := fetchSource(ctx, src, "/v1/model-channels", url.Values{"api_key_id": {key}, "endpoint": {"all"}, "stream": {"all"}})
	var rows []batchCatalogRow
	if err != nil || raw["api_key_id"] != key || decodeMap(raw["data"], &rows) != nil {
		return nil, errors.New("实际分组渠道目录读取失败")
	}
	return rows, nil
}

// The inventory can contain unexposed imports and excludes some providers
// shown in serving groups. Use the serving catalogue only for assigned models.
func (s *Service) sortTargetCatalog(ctx context.Context, src controlSource, state map[string]any, key string, orders *assignedRouteOrders, models []string) ([]batchCatalogRow, error) {
	bound := map[string]bool{}
	legacy := false
	for _, model := range models {
		id, _, err := orders.group(key, model)
		if err != nil {
			return nil, err
		}
		if id != "" {
			bound[model] = true
		} else {
			legacy = true
		}
	}
	var (
		internal, serving []batchCatalogRow
		internalErr, servingErr error
	)
	if legacy && len(bound) > 0 {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			internal, internalErr = s.sortCatalog(ctx, src, state, key)
		}()
		go func() {
			defer wg.Done()
			serving, servingErr = s.liveSortCatalog(ctx, src, key)
		}()
		wg.Wait()
	} else if legacy {
		internal, internalErr = s.sortCatalog(ctx, src, state, key)
	} else if len(bound) > 0 {
		serving, servingErr = s.liveSortCatalog(ctx, src, key)
	}
	if internalErr != nil {
		return nil, internalErr
	}
	if servingErr != nil {
		return nil, servingErr
	}
	rows := []batchCatalogRow{}
	for _, row := range internal {
		if !bound[row.Model] {
			rows = append(rows, row)
		}
	}
	for _, row := range serving {
		if bound[row.Model] {
			rows = append(rows, row)
		}
	}
	return rows, nil
}
func verifySortCatalog(rows []batchCatalogRow, change channelSortChange, after bool) bool {
	order := []string{}
	ups := map[string]string{}
	for _, row := range rows {
		if row.Model == change.Model {
			if _, ok := ups[row.Provider]; ok {
				continue
			}
			up := row.Upstream
			if up == "" {
				up = row.Model
			}
			ups[row.Provider] = up
			order = append(order, row.Provider)
		}
	}
	expected := change.Before
	if after {
		expected = change.After
	}
	return reflect.DeepEqual(order, expected) && reflect.DeepEqual(ups, change.Upstreams)
}

func (s *Service) channelSortOrder(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action  string                 `json:"action"`
		Key     string                 `json:"api_key_id"`
		GroupID string                 `json:"group_id"`
		Models  []channelSortSelection `json:"models"`
		Receipt string                 `json:"receipt"`
	}
	if !decodeConfiguration(w, r, &in) {
		return
	}
	if in.Action != "prepare" && in.Action != "apply" && in.Action != "undo" && in.Action != "status" {
		http.Error(w, "无效排序操作", 400)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(115 * time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), 110*time.Second)
	defer cancel()
	src, err := s.control.source(ctx, r.PathValue("id"))
	if err != nil {
		http.Error(w, "来源不存在", 404)
		return
	}
	owner, _ := s.controlUser(r)
	unlock := s.waitControlHTTP(w, ctx, src.ID, "操作")
	if unlock == nil {
		return
	}
	defer unlock()
	var state map[string]any
	if in.Action == "status" {
		// Receipt recovery only observes the gateway; it must never restore
		// retained configuration as a side effect of checking a sort receipt.
		state, _, err = subGateway(ctx, src, "GET", "/v1/channel-controls", nil)
	} else {
		state, err = s.reconcileControls(ctx, src)
	}
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	revision, _ := state["revision"].(string)
	configRevision, _ := state["config_revision"].(string)
	var receipt channelSortReceipt
	if in.Action != "prepare" {
		receipt, err = s.control.openChannelSort(in.Receipt, owner, src)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}
	snapshot, code, err := s.readImportSnapshot(ctx, src, state, revision, receipt.Version != 1)
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	if in.Action == "prepare" {
		if len(in.Models) == 0 {
			http.Error(w, "当前筛选没有可排序渠道", 400)
			return
		}
		assigned, err := readAssignedRouteOrders(snapshot)
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		key := ""
		if in.Key != "" {
			key, err = subRawKey(src.ID, in.Key)
		}
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if in.GroupID != "" {
			if key == "" || len(in.Models) != 1 {
				http.Error(w, "请明确选择使用该分组的 Key 和模型", 400)
				return
			}
			id, _, err := assigned.group(key, in.Models[0].Model)
			if err != nil || id != in.GroupID || !assigned.exclusive(id, key, in.Models[0].Model) {
				http.Error(w, "Key 当前未独立使用所选分组，请刷新后重新预览", 409)
				return
			}
		}
		raw, _, err := fetchSource(ctx, src, "/v1/api-keys", nil)
		var keys []struct {
			ID       string `json:"key_id"`
			Position int    `json:"position"`
		}
		if err != nil || decodeMap(raw["data"], &keys) != nil {
			http.Error(w, "API key 列表读取失败", 503)
			return
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i].Position < keys[j].Position })
		if configRevision == "" {
			http.Error(w, "来源未提供基础配置版本，请更新 uni-api 后重试", 409)
			return
		}
		receipt := channelSortReceipt{Version: 2, Owner: owner, Source: src.ID, Target: controlTarget(src), Revision: revision, ConfigRevision: configRevision, BeforeDigest: sortSnapshotDigest(snapshot), BeforeRules: append([]retainedRule(nil), snapshot.Rules...), Changes: []channelSortChange{}}
		matched := false
		models := make([]string, 0, len(in.Models))
		for _, selection := range in.Models {
			models = append(models, selection.Model)
		}
		type keyEntry struct {
			ID       string
			Position int
		}
		selectedKeys := make([]keyEntry, 0, len(keys))
		for _, k := range keys {
			if key != "" && k.ID != key {
				continue
			}
			matched = true
			selectedKeys = append(selectedKeys, keyEntry{ID: k.ID, Position: k.Position})
		}
		keyRows := make([][]batchCatalogRow, len(selectedKeys))
		keyErrs := make([]error, len(selectedKeys))
		if len(selectedKeys) == 1 {
			keyRows[0], keyErrs[0] = s.sortTargetCatalog(ctx, src, state, selectedKeys[0].ID, assigned, models)
		} else if len(selectedKeys) > 1 {
			var wg sync.WaitGroup
			slots := make(chan struct{}, 6)
			for i, k := range selectedKeys {
				wg.Add(1)
				go func(i int, id string) {
					defer wg.Done()
					select {
					case slots <- struct{}{}:
					case <-ctx.Done():
						keyErrs[i] = ctx.Err()
						return
					}
					defer func() { <-slots }()
					keyRows[i], keyErrs[i] = s.sortTargetCatalog(ctx, src, state, id, assigned, models)
				}(i, k.ID)
			}
			wg.Wait()
		}
		for i, k := range selectedKeys {
			if keyErrs[i] != nil {
				http.Error(w, keyErrs[i].Error(), 503)
				return
			}
			changes, err := channelSortOrders(keyRows[i], in.Models, k.ID, k.Position)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			for _, change := range changes {
				id, group, err := assigned.group(change.Key, change.Model)
				if err != nil {
					http.Error(w, err.Error(), 409)
					return
				}
				if id != "" {
					if !slices.Equal(group.Channels, change.Before) {
						http.Error(w, "实际渠道目录与分组成员不一致；请在该分组内检查顺序", 409)
						return
					}
					change.GroupID = id
				}
				receipt.Changes = append(receipt.Changes, change)
			}
		}
		if !matched {
			http.Error(w, "所选 API key 已不存在", 409)
			return
		}
		if err = rewriteChannelSort(&snapshot, receipt, false); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		setChannelSortRules(&snapshot, receipt.Changes)
		receipt.AfterRules = snapshot.Rules
		receipt.AfterDigest = sortSnapshotDigest(snapshot)
		token, err := s.control.sealChannelSort(receipt)
		if err != nil {
			http.Error(w, "无法生成撤回记录", 500)
			return
		}
		writeJSON(w, 200, map[string]any{"receipt": token, "changes": receipt.Changes, "revision": revision})
		return
	}
	digest := sortSnapshotDigest(snapshot)
	status := "conflict"
	if configRevision != receipt.ConfigRevision {
		status = "conflict"
	} else if digest == receipt.BeforeDigest {
		status = "before"
	} else if digest == receipt.AfterDigest {
		status = "applied"
	}
	if in.Action == "status" {
		writeJSON(w, 200, map[string]any{"status": status, "revision": revision})
		return
	}
	if in.Action == "apply" && status == "applied" || in.Action == "undo" && status == "before" {
		writeJSON(w, 200, map[string]any{"status": status, "revision": revision})
		return
	}
	if (in.Action == "apply" && (status != "before" || revision != receipt.Revision)) || (in.Action == "undo" && status != "applied") {
		http.Error(w, "路由配置在预览或应用后已变化，未执行覆盖；请刷新核对", 409)
		return
	}
	catalogs := map[string][]batchCatalogRow{}
	var assigned map[string]map[string][]string
	if receipt.Version == 1 {
		assigned, err = routingOrderDirectory(ctx, src, state, false)
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
	}
	targets, err := readAssignedRouteOrders(snapshot)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	models := make(map[string][]string)
	for _, change := range receipt.Changes {
		models[change.Key] = append(models[change.Key], change.Model)
	}
	if err = rewriteChannelSort(&snapshot, receipt, in.Action == "undo"); err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	uniqueKeys := make([]string, 0, len(models))
	seenKeys := make(map[string]bool, len(models))
	for _, change := range receipt.Changes {
		if _, grouped := assigned[change.Key][change.Model]; grouped {
			http.Error(w, "模型已使用独立分组，请在该分组内调整顺序", 409)
			return
		}
		if !seenKeys[change.Key] {
			seenKeys[change.Key] = true
			uniqueKeys = append(uniqueKeys, change.Key)
		}
	}
	if len(uniqueKeys) == 1 {
		rows, err := s.sortTargetCatalog(ctx, src, state, uniqueKeys[0], targets, models[uniqueKeys[0]])
		if err != nil {
			http.Error(w, err.Error(), 503)
			return
		}
		catalogs[uniqueKeys[0]] = rows
	} else if len(uniqueKeys) > 1 {
		keyRows := make([][]batchCatalogRow, len(uniqueKeys))
		keyErrs := make([]error, len(uniqueKeys))
		var wg sync.WaitGroup
		slots := make(chan struct{}, 6)
		for i, k := range uniqueKeys {
			wg.Add(1)
			go func(i int, k string) {
				defer wg.Done()
				select {
				case slots <- struct{}{}:
				case <-ctx.Done():
					keyErrs[i] = ctx.Err()
					return
				}
				defer func() { <-slots }()
				keyRows[i], keyErrs[i] = s.sortTargetCatalog(ctx, src, state, k, targets, models[k])
			}(i, k)
		}
		wg.Wait()
		for i, k := range uniqueKeys {
			if keyErrs[i] != nil {
				http.Error(w, keyErrs[i].Error(), 503)
				return
			}
			catalogs[k] = keyRows[i]
		}
	}
	for _, change := range receipt.Changes {
		if !verifySortCatalog(catalogs[change.Key], change, in.Action == "undo") {
			http.Error(w, "渠道成员、模型映射或实际顺序已变化，未执行覆盖；请重新预览", 409)
			return
		}
	}
	if in.Action == "apply" {
		snapshot.Rules = append([]retainedRule{}, receipt.AfterRules...)
		status = "applied"
	} else {
		snapshot.Rules = append([]retainedRule{}, receipt.BeforeRules...)
		status = "before"
	}
	admin := src
	if src.ConfigKey != "" {
		admin.Key = src.ConfigKey
	}
	applied, code, err := subGateway(ctx, admin, "POST", "/v1/channel-controls/restore", map[string]any{"revision": revision, "snapshot": snapshot})
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	if err = s.saveLiveControlsSnapshot(ctx, src, applied, snapshot); err != nil {
		retentionFailure(w, err)
		return
	}
	if len(snapshot.Routing) != 0 && applied["routing_digest"] != tokenHash(canonicalSettings(snapshot.Routing)) {
		http.Error(w, "已提交，但来源分组顺序核对失败；请核对原操作，勿重复提交", 503)
		return
	}
	writeJSON(w, 200, map[string]any{"status": status, "revision": applied["revision"]})
}
