package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
)

// Read the same effective groups that power channel observation. Keep the
// internal catalog's membership (including models the Key does not expose),
// but use effective group membership and order when displaying serving ranks.
// The directory also lets legacy receipts detect a later group assignment.
func routingOrderDirectory(ctx context.Context, src controlSource, state map[string]any, includeInherited bool) (map[string]map[string][]string, error) {
	return readRoutingOrders(ctx, src, state, includeInherited, false)
}

// Forecasts use serving providers only. The configuration editor still needs
// disabled members in their original positions for its read/modify/write path.
func readRoutingOrders(ctx context.Context, src controlSource, state map[string]any, includeInherited, servingOnly bool) (map[string]map[string][]string, error) {
	if digest, supported := state["routing_digest"].(string); !supported || (!includeInherited && digest == "") {
		return nil, nil
	}
	if src.ConfigKey != "" {
		src.Key = src.ConfigKey
	}
	raw, _, err := subGateway(ctx, src, http.MethodGet, routeGroupsPath, nil)
	if err != nil || raw["revision"] != state["revision"] {
		return nil, errors.New("路由分组暂时无法核对，请刷新后重试")
	}
	var groups []targetRouteGroup
	var keys []struct {
		ID       string            `json:"id"`
		Enabled  *bool             `json:"enabled"`
		Models   map[string]string `json:"models"`
		Disabled []string          `json:"disabled_models"`
	}
	if decodeMap(raw["groups"], &groups) != nil || groups == nil ||
		decodeMap(raw["keys"], &keys) != nil || keys == nil {
		return nil, errors.New("来源路由分组数据无效")
	}
	byID := make(map[string]targetRouteGroup, len(groups))
	for _, group := range groups {
		if includeInherited || group.Legacy == "" {
			byID[group.ID] = group
		}
	}
	orders := make(map[string]map[string][]string, len(keys))
	for _, key := range keys {
		paused := make(map[string]bool, len(key.Disabled))
		for _, model := range key.Disabled {
			paused[model] = true
		}
		for model, id := range key.Models {
			if group, ok := byID[id]; ok && (group.Model == model || raw["cross_model_groups"] == true) {
				// For display, a paused model or Key has no serving rank.
				// For the aggregate writer its persisted assignment still owns
				// the order, so do not let that writer fall back to legacy rules.
				if includeInherited && (paused[model] || key.Enabled != nil && !*key.Enabled) {
					continue
				}
				if orders[key.ID] == nil {
					orders[key.ID] = map[string][]string{}
				}
				channels := slices.Clone(group.Channels)
				if servingOnly {
					channels = slices.DeleteFunc(channels, func(provider string) bool { return slices.Contains(group.Disabled, provider) })
				}
				orders[key.ID][model] = channels
			}
		}
	}
	return orders, nil
}

// A materialized group owns the order for an assigned model. Legacy rules
// only own the order of unassigned models and live, Key-owned import groups.
type assignedRouteOrders struct {
	document map[string]json.RawMessage
	groups   map[string]map[string]json.RawMessage
	keys     map[string]struct {
		Models map[string]string `json:"models"`
	}
	touched map[string]string
	dirty   bool
}

func readAssignedRouteOrders(snapshot retainedSnapshot) (*assignedRouteOrders, error) {
	orders := &assignedRouteOrders{touched: map[string]string{}}
	if len(snapshot.Routing) == 0 {
		return orders, nil
	}
	if json.Unmarshal(snapshot.Routing, &orders.document) != nil ||
		json.Unmarshal(orders.document["groups"], &orders.groups) != nil || orders.groups == nil ||
		json.Unmarshal(orders.document["keys"], &orders.keys) != nil || orders.keys == nil {
		return nil, errors.New("来源路由分组数据无效")
	}
	return orders, nil
}

func (orders *assignedRouteOrders) group(key, model string) (string, targetRouteGroup, error) {
	id := orders.keys[key].Models[model]
	if id == "" {
		return "", targetRouteGroup{}, nil
	}
	raw, exists := orders.groups[id]
	var group targetRouteGroup
	var owner string
	ownerField := raw["imported_owner"]
	if !exists || (len(ownerField) > 0 && json.Unmarshal(ownerField, &owner) != nil) ||
		json.Unmarshal(raw["model"], &group.Model) != nil || group.Model == "" ||
		json.Unmarshal(raw["channels"], &group.Channels) != nil || group.Channels == nil ||
		(len(raw["disabled"]) > 0 && json.Unmarshal(raw["disabled"], &group.Disabled) != nil) {
		return "", targetRouteGroup{}, errors.New("来源路由分组数据无效")
	}
	if owner != "" {
		return "", targetRouteGroup{}, nil
	}
	return id, group, nil
}

func (orders *assignedRouteOrders) importedOwner(key, model string) string {
	var owner string
	_ = json.Unmarshal(orders.groups[orders.keys[key].Models[model]]["imported_owner"], &owner)
	return owner
}

func (orders *assignedRouteOrders) exclusive(id, key, model string) bool {
	for other, profile := range orders.keys {
		for alias, binding := range profile.Models {
			if binding == id && (other != key || alias != model) {
				return false
			}
		}
	}
	return true
}

// Bulk and automated changes may reorder the selected Key's existing members,
// but must never change its binding, affect another Key or drop hidden members.
func (orders *assignedRouteOrders) replace(key, model, id string, before, after []string) error {
	currentID, group, err := orders.group(key, model)
	if err != nil {
		return err
	}
	if id == "" || group.Model != model || currentID != id || !orders.exclusive(id, key, model) {
		return errors.New("分组绑定已变化或由多个 Key 使用，请在分组中统一调整")
	}
	if !slices.Equal(group.Channels, before) || len(before) != len(after) {
		return errors.New("分组顺序或成员已变化，请重新读取")
	}
	members := make(map[string]bool, len(before))
	for _, p := range before {
		members[p] = true
	}
	for _, p := range after {
		if !members[p] {
			return errors.New("调序不能修改分组成员")
		}
		delete(members, p)
	}
	orders.groups[id]["channels"], _ = json.Marshal(after)
	orders.dirty = true
	return nil
}

// Positions are absolute in the assigned group. A channel added for a model
// already assigned to this Key can join its exclusive group without granting
// model access. Do not add a Key-owned copy to a group shared with other Keys.
func (orders *assignedRouteOrders) apply(key, model string, moves []routeMove, additions map[string]string) (bool, error) {
	id, group, err := orders.group(key, model)
	if err != nil || id == "" {
		return false, err
	}
	// A public alias cannot add a channel whose mapping is only for the
	// alias, or silently change the order of a different model's group.
	if group.Model != model {
		return true, errors.New("此模型已绑定其他模型的分组，请在分组中统一调整")
	}
	members := slices.Clone(group.Channels)
	disabled := slices.Clone(group.Disabled)
	selected := make([]routeMove, 0, len(moves))
	for _, move := range moves {
		if !slices.Contains(members, move.Provider) {
			origin, adding := additions[move.Provider]
			if !adding {
				continue
			}
			if !orders.exclusive(id, key, model) {
				continue
			}
			// A configured copy may replace its native member in this Key's
			// group. Preserve the disabled flag across that replacement.
			if index := slices.Index(members, origin); origin != "" && index >= 0 {
				members[index] = move.Provider
				if index := slices.Index(disabled, origin); index >= 0 {
					disabled[index] = move.Provider
				}
			} else {
				members = append(members, move.Provider)
			}
		}
		selected = append(selected, move)
	}
	if len(selected) == 0 {
		return true, nil
	}
	// Older editors offered positions from the larger internal inventory.
	// Such a position means the tail of the active group, never an unrelated
	// group's slot. Keep the relative order of multiple tail moves.
	clampRouteMoves(selected, len(members))
	next := orderedRouteMoves(members, selected)
	if slices.Equal(next, group.Channels) && slices.Equal(disabled, group.Disabled) {
		return true, nil
	}
	for _, profile := range orders.keys {
		for alias, binding := range profile.Models {
			if binding == id && alias != model {
				return true, errors.New("多个模型共享此分组，请在分组中统一调整")
			}
		}
	}
	if other := orders.touched[id]; other != "" && other != key {
		return true, errors.New("多个 Key 使用同一分组且请求的顺序不同，请在分组中统一调整")
	}
	orders.touched[id] = key
	orders.groups[id]["channels"], _ = json.Marshal(next)
	orders.groups[id]["disabled"], _ = json.Marshal(append([]string{}, disabled...))
	orders.dirty = true
	return true, nil
}

func clampRouteMoves(moves []routeMove, length int) {
	sort.SliceStable(moves, func(i, j int) bool { return moves[i].Position < moves[j].Position })
	for i := len(moves) - 1; i >= 0; i-- {
		moves[i].Position = min(moves[i].Position, length-len(moves)+i+1)
	}
}

func (orders *assignedRouteOrders) save(snapshot *retainedSnapshot) {
	if orders.dirty {
		orders.document["groups"], _ = json.Marshal(orders.groups)
		snapshot.Routing, _ = json.Marshal(orders.document)
	}
}

// Base-config Keys already inherit their owned imports from the gateway. A
// managed Key has no inherited rules, so give a newly added model its own
// live, Key-owned group in the very same restore. Never override either a
// paused model or an explicit null assignment.
func publishManagedImports(snapshot *retainedSnapshot, key string, models []string) error {
	if len(snapshot.Routing) == 0 || len(models) == 0 {
		return nil
	}
	orders, err := readAssignedRouteOrders(*snapshot)
	if err != nil {
		return err
	}
	var keys map[string]map[string]json.RawMessage
	var profile struct {
		Token    string             `json:"token"`
		Deleted  bool               `json:"deleted"`
		Models   map[string]*string `json:"models"`
		Disabled []string           `json:"disabled_models"`
	}
	if err := json.Unmarshal(orders.document["keys"], &keys); err != nil {
		return errors.New("来源 API key 分组数据无效")
	}
	if keys[key] == nil {
		return nil
	}
	if err := json.Unmarshal([]byte(mustJSON(keys[key])), &profile); err != nil {
		return errors.New("来源 API key 分组数据无效")
	}
	if profile.Token == "" || profile.Deleted {
		return nil
	}
	if profile.Models == nil {
		profile.Models = map[string]*string{}
	}
	changed := false
	for _, model := range models {
		if _, assigned := profile.Models[model]; assigned || slices.Contains(profile.Disabled, model) {
			continue
		}
		// Match uni-api's imported_group_id (SHA-256 of a JSON tuple, with
		// serde_json string escaping). Go's default encoder HTML-escapes.
		var tuple strings.Builder
		enc := json.NewEncoder(&tuple)
		enc.SetEscapeHTML(false)
		_ = enc.Encode([2]string{key, model})
		id := "imported-" + tokenHash(strings.TrimSuffix(tuple.String(), "\n"))
		if _, exists := orders.groups[id]; !exists {
			orders.groups[id] = map[string]json.RawMessage{
				"name": json.RawMessage(mustJSON(model)), "model": json.RawMessage(mustJSON(model)),
				"channels": json.RawMessage(`[]`), "disabled": json.RawMessage(`[]`),
				"imported_owner": json.RawMessage(mustJSON(key)),
			}
		}
		profile.Models[model] = &id
		changed = true
	}
	if changed {
		keys[key]["models"], _ = json.Marshal(profile.Models)
		orders.document["keys"], _ = json.Marshal(keys)
		orders.dirty = true
		orders.save(snapshot)
	}
	return nil
}

func addedModels(next, before []string) []string {
	return slices.DeleteFunc(slices.Clone(next), func(model string) bool { return slices.Contains(before, model) })
}
