package main

import (
	"errors"
	"net/http"
	"slices"
	"sort"
	"time"
)

type routeMove struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Position int    `json:"position"`
}

// Move only selected providers while retaining the relative order of every
// other provider and the exact disabled policy. Apply all models atomically.
func applyRouteMoves(snapshot *retainedSnapshot, key string, catalog []routeMove, moves []routeMove) error {
	groups, err := readAssignedRouteOrders(*snapshot)
	if err != nil {
		return err
	}
	if err = applyAssignedRouteMoves(snapshot, groups, key, catalog, moves, nil); err != nil {
		return err
	}
	groups.save(snapshot)
	return nil
}

func applyAssignedRouteMoves(snapshot *retainedSnapshot, groups *assignedRouteOrders, key string, catalog []routeMove, moves []routeMove, additions map[string]string) error {
	owned := map[string]bool{}
	for _, channel := range snapshot.Channels {
		if channel.KeyID == key {
			owned[channel.Provider] = true
		}
	}
	orders := map[string][]string{}
	for _, row := range catalog {
		seen := false
		for _, provider := range orders[row.Model] {
			if provider == row.Provider {
				seen = true
			}
		}
		if !seen {
			orders[row.Model] = append(orders[row.Model], row.Provider)
		}
	}
	byModel := map[string][]routeMove{}
	seen := map[string]bool{}
	for _, move := range moves {
		id := move.Provider + "\n" + move.Model
		found := false
		for _, p := range orders[move.Model] {
			if p == move.Provider {
				found = true
			}
		}
		_, group, err := groups.group(key, move.Model)
		if err != nil {
			return err
		}
		if seen[id] || !found || move.Position < 1 || move.Position > max(len(orders[move.Model]), len(group.Channels)) {
			return errors.New("模型或位置已变化，请重新读取路由后重试")
		}
		seen[id] = true
		byModel[move.Model] = append(byModel[move.Model], move)
	}
	for _, rows := range byModel {
		sort.Slice(rows, func(i, j int) bool { return rows[i].Position < rows[j].Position })
		for i := 1; i < len(rows); i++ {
			if rows[i].Position == rows[i-1].Position {
				return errors.New("同一模型的渠道位置不能重复")
			}
		}
	}
	for model, rows := range byModel {
		if owner := groups.importedOwner(key, model); owner != "" {
			if owner != key {
				continue // The assigned group follows its owning Key, not this consumer.
			}
			members := slices.DeleteFunc(slices.Clone(orders[model]), func(provider string) bool { return !owned[provider] })
			rows = slices.DeleteFunc(rows, func(move routeMove) bool { return !owned[move.Provider] })
			if len(rows) > 0 {
				clampRouteMoves(rows, len(members))
				setLegacyRouteOrder(snapshot, key, model, orderedRouteMoves(members, rows))
			}
			continue
		}
		handled, err := groups.apply(key, model, rows, additions)
		if err != nil {
			return err
		}
		if !handled {
			setLegacyRouteOrder(snapshot, key, model, orderedRouteMoves(orders[model], rows))
		} else {
			clearLegacyRouteOrder(snapshot, key, model)
		}
	}
	return nil
}

func clearLegacyRouteOrder(snapshot *retainedSnapshot, key, model string) {
	for i := range snapshot.Rules {
		rule := &snapshot.Rules[i]
		if rule.KeyID == key && rule.Model == model {
			if len(rule.Disabled) == 0 {
				snapshot.Rules = append(snapshot.Rules[:i], snapshot.Rules[i+1:]...)
			} else {
				rule.Order = []string{}
			}
			return
		}
	}
}

func orderedRouteMoves(members []string, moves []routeMove) []string {
	final := make([]string, len(members))
	moved := make(map[string]bool, len(moves))
	for _, move := range moves {
		final[move.Position-1] = move.Provider
		moved[move.Provider] = true
	}
	index := 0
	for _, name := range members {
		if moved[name] {
			continue
		}
		for final[index] != "" {
			index++
		}
		final[index] = name
		index++
	}
	return final
}

func setLegacyRouteOrder(snapshot *retainedSnapshot, key, model string, order []string) {
	for i := range snapshot.Rules {
		rule := &snapshot.Rules[i]
		if rule.KeyID == key && rule.Model == model {
			rule.Order = order
			return
		}
	}
	snapshot.Rules = append(snapshot.Rules, retainedRule{KeyID: key, Model: model, Order: order, Disabled: []string{}})
}

func (s *Service) editChannelRoutes(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Key      string      `json:"api_key_id"`
		Revision string      `json:"revision"`
		Moves    []routeMove `json:"moves"`
	}
	if !decodeConfiguration(w, r, &in) {
		return
	}
	if len(in.Moves) == 0 {
		http.Error(w, "请选择需要调整的模型", 400)
		return
	}
	ctx, cancel := controlWriteContext(w, r, 45*time.Second)
	defer cancel()
	src, err := s.control.source(ctx, r.PathValue("id"))
	if err != nil {
		http.Error(w, "来源不存在", 404)
		return
	}
	key, err := subRawKey(src.ID, in.Key)
	if err != nil {
		http.Error(w, err.Error(), 400)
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
	type catalogReadResult struct {
		raw map[string]any
		err error
	}
	catalogCh := make(chan catalogReadResult, 1)
	go func() {
		raw, _, err := fetchInternalModelChannels(ctx, src, key)
		catalogCh <- catalogReadResult{raw, err}
	}()
	snapshot, code, err := s.readImportSnapshot(ctx, src, state, in.Revision, true)
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	catRes := <-catalogCh
	var catalog []routeMove
	if catRes.err != nil || decodeMap(catRes.raw["data"], &catalog) != nil {
		http.Error(w, "路由读取失败", 503)
		return
	}
	// Use the same effective catalog as channel-options/channel-routes. A
	// key-owned copy suppresses its native provider; that hidden provider must
	// not consume a position when applying the reviewed visible order.
	excluded := configuredExcluded(state, key)
	visible := catalog[:0]
	for _, row := range catalog {
		if !excluded[row.Provider] {
			visible = append(visible, row)
		}
	}
	catalog = visible
	if err = applyRouteMoves(&snapshot, key, catalog, in.Moves); err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	admin := src
	if src.ConfigKey != "" {
		admin.Key = src.ConfigKey
	}
	applied, code, err := subGateway(ctx, admin, "POST", "/v1/channel-controls/restore", map[string]any{"revision": in.Revision, "snapshot": snapshot})
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	if err = s.saveLiveControlsSnapshot(ctx, src, applied, snapshot); err != nil {
		retentionFailure(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"message": "各模型路由位置已保存", "revision": applied["revision"]})
}
