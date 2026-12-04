package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestRoutingOrderUsesTheActiveGroupAndExactProvider(t *testing.T) {
	const key, model, vertex, other = "0-0", "gemini-4-neon", "vertex-1", "other-0.4"
	const pauseModel, pauseKeyModel = "paused-model", "paused-key-model"
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != routeGroupsPath || r.Header.Get("Authorization") != "Bearer fixture-admin" {
			t.Errorf("unexpected route directory request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		writeJSON(w, 200, map[string]any{
			"revision": "r1",
			"keys": []any{
				map[string]any{"id": key, "enabled": true, "models": map[string]string{model: "active", pauseModel: "paused"}, "disabled_models": []string{pauseModel}},
				map[string]any{"id": "paused-key", "enabled": false, "models": map[string]string{pauseKeyModel: "paused-key-group"}},
			},
			"groups": []targetRouteGroup{
				{ID: "active", Model: model, Legacy: key, Channels: []string{"sub102522", other}},
				{ID: "orphan", Model: model, Channels: []string{vertex}},
				{ID: "paused", Model: pauseModel, Channels: []string{vertex}},
				{ID: "paused-key-group", Model: pauseKeyModel, Channels: []string{vertex}},
			},
		})
	}))
	defer gateway.Close()
	src := controlSource{sourceView: sourceView{Base: gateway.URL}, Key: "fixture-observer", ConfigKey: "fixture-admin"}
	state := map[string]any{"revision": "r1", "routing_digest": ""}
	orders, err := routingOrderDirectory(context.Background(), src, state, true)
	if err != nil || !reflect.DeepEqual(orders, map[string]map[string][]string{key: {model: {"sub102522", other}}}) {
		t.Fatalf("wrong serving order: %v %v", orders, err)
	}
	rows := []channelRoute{
		{Provider: vertex, KeyID: key, Model: model, Position: 1},
		{Provider: other, KeyID: key, Model: model, Position: 2},
		{Provider: "sub102522", KeyID: key, Model: model, Position: 3},
	}
	rankChannelRoutes(rows, orders, false)
	if rows[0].Provider != "sub102522" || rows[0].Position != 1 || rows[1].Provider != other || rows[1].Position != 2 || rows[2].Provider != vertex || rows[2].Position != 0 {
		t.Fatal("used the inventory or a similarly named provider as the serving order", rows)
	}
	state["routing_digest"] = "saved"
	orders, err = routingOrderDirectory(context.Background(), src, state, false)
	if err != nil || orders[key][model] != nil || len(orders[key][pauseModel]) != 1 || len(orders["paused-key"][pauseKeyModel]) != 1 {
		t.Fatal("legacy rule editor must not take ownership of paused assignments", orders, err)
	}
	state["revision"] = "r2"
	orders, err = routingOrderDirectory(context.Background(), src, state, true)
	if err == nil || orders != nil {
		t.Fatal("mixed revisions must not publish an authoritative order")
	}
	rankChannelRoutes(rows, nil, true)
	for _, row := range rows {
		if row.Position != 0 {
			t.Fatal("unverified positions must not be returned", row)
		}
	}
}

func TestSiteSaveMovesExactImportIntoItsOnlyServingGroup(t *testing.T) {
	const key, model, vertex, other = "0-0", "gemini-4-neon", "vertex-1", "other-0.4"
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/model-channels" || r.URL.Query().Get("scope") != "internal" {
			t.Errorf("unexpected site import read: %s", r.URL)
			http.NotFound(w, r)
			return
		}
		writeJSON(w, 200, map[string]any{"data": []batchCatalogRow{
			{Provider: vertex, Model: model}, {Provider: other, Model: model}, {Provider: "sub102522", Model: model},
		}})
	}))
	defer gateway.Close()
	channel := retainedChannel{Provider: vertex, KeyID: key, Models: []string{model}}
	snapshot := retainedSnapshot{
		Channels: []retainedChannel{channel},
		Rules: []retainedRule{
			{KeyID: key, Model: model, Order: []string{vertex, other, "sub102522"}},
			{KeyID: "another-key", Model: model, Order: []string{other}},
		},
		Routing: json.RawMessage(`{"keys":{"0-0":{"models":{"gemini-4-neon":"default-saved"}}},"groups":{"default-saved":{"model":"gemini-4-neon","channels":["sub102522","other-0.4"],"disabled":["sub102522"]}}}`),
	}
	src := controlSource{sourceView: sourceView{Base: gateway.URL}, Key: "fixture-admin"}
	svc := &Service{}
	saved, status, err := svc.prepareImportSnapshot(context.Background(), src, snapshot, channel, 1, map[string]int{model: 1}, vertex)
	if err != nil || status != 200 {
		t.Fatalf("site save failed: %d %v", status, err)
	}
	orders, err := readAssignedRouteOrders(saved)
	if err != nil {
		t.Fatal(err)
	}
	_, group, err := orders.group(key, model)
	if err != nil || !reflect.DeepEqual(group.Channels, []string{vertex, "sub102522", other}) || !reflect.DeepEqual(group.Disabled, []string{"sub102522"}) ||
		len(saved.Rules) != 1 || saved.Rules[0].KeyID != "another-key" {
		t.Fatal("save did not update just the active group and remove the obsolete second order", group, saved.Rules, err)
	}
}
