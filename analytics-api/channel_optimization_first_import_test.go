package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestOptimizationFirstImportWritesOneRestoreAndAppendsRoutes(t *testing.T) {
	s := managementHydrationFixture(t)
	s.control.controlLocks = s.control.db
	ctx := context.Background()
	caller := "key-" + strings.Repeat("a", 64)
	existing := managementModel{Provider: "native", Model: "gemini-4-hydrogen", Engine: "gemini"}
	const first, second = int64(1), int64(2)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.control.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	auth, err := s.control.encrypt(`{"access_token":"panel-secret"}`)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE console_sub_accounts SET encrypted_auth=$1 WHERE id='a'`, auth)
	for _, group := range []int64{first, second} {
		for model, protocol := range map[string]string{"gemini-4-hydrogen": "gemini", "fixture-responses": "responses"} {
			result := subResult{Model: model, CheckedAt: 10, Availability: subProbe{Status: "success", Protocol: protocol, ModelMatch: "match"}}
			exec(`INSERT INTO console_sub_models(account_id,group_id,model,state,result) VALUES('a',$1,$2,'done',$3)`, group, model, mustJSON(result))
		}
	}
	var mu sync.Mutex
	created, restores := 0, 0
	keys := map[int64]subRemoteKey{}
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		success := func(data any) { writeJSON(w, 200, map[string]any{"code": 0, "data": data}) }
		switch r.URL.Path {
		case "/api/v1/groups/available":
			success([]subRemoteGroup{{ID: first, Name: "G1", Platform: "openai"}, {ID: second, Name: "G2", Platform: "openai"}})
		case "/api/v1/keys":
			if r.Method == http.MethodGet {
				data := []subRemoteKey{}
				for _, key := range keys {
					data = append(data, key)
				}
				success(map[string]any{"items": data, "pages": 1})
				return
			}
			var item subRemoteKey
			if err := json.NewDecoder(r.Body).Decode(&item); err != nil || keys[item.GroupID].ID != 0 {
				t.Error("duplicate or invalid credential provisioning", err)
			}
			created++
			item.ID, item.Key, item.Status = int64(100+created), "business-secret", "active"
			keys[item.GroupID] = item
			success(item)
		default:
			t.Error("unexpected test panel path", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer panel.Close()
	previous := subHTTP
	panelURL, _ := url.Parse(panel.URL)
	subHTTP = &http.Client{Transport: subTestTransport{panelURL, http.DefaultTransport}}
	defer func() { subHTTP = previous }()

	revision := "boot:1"
	live := retainedSnapshot{Rules: []retainedRule{{KeyID: caller, Model: existing.Model, Order: []string{"native"}, Disabled: []string{"native"}}}, Channels: []retainedChannel{}}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		controls := map[string]any{"revision": revision, "config_revision": "cfg", "instance_id": "boot",
			"temporary_channel_import": true, "temporary_channel_restore": true, "temporary_channel_management": true,
			"automatic_engine": true, "channel_settings": true, "temporary_channels": live.Channels, "rules": live.Rules}
		providers := []configuredProvider{{Provider: "native", Base: "https://native.test/v1beta", API: "native-secret"}}
		catalog := []managementModel{existing}
		definitions := map[string]json.RawMessage{}
		for _, channel := range live.Channels {
			providers = append(providers, configuredProvider{Provider: channel.Provider, Base: channel.Base, Temporary: true})
			definitions[channel.Provider] = channel.Definition
			for _, model := range channel.Models {
				catalog = append(catalog, managementModel{Provider: channel.Provider, Model: model})
			}
		}
		export := map[string]any{"revision": revision, "channel_settings": map[string]any{}, "temporary_definitions": definitions}
		switch r.URL.Path {
		case "/v1/channel-controls":
			writeJSON(w, 200, controls)
		case "/v1/channel-settings/management-revision":
			writeJSON(w, 200, map[string]any{"format": "management-revision-v1", "revision": revision, "config_revision": "cfg"})
		case "/v1/channel-settings/management-snapshot":
			writeJSON(w, 200, map[string]any{"format": "management-snapshot-v1", "revision": revision, "config_revision": "cfg", "controls": controls,
				"keys": []managementGatewayKey{{ID: caller, Prefix: "masked", Position: 1}}, "catalog": catalog,
				"routes": map[string][]managementModel{caller: catalog}, "providers": providers, "export": export})
		case "/v1/channel-settings/export":
			writeJSON(w, 200, export)
		case "/v1/model-channels":
			writeJSON(w, 200, map[string]any{"data": catalog})
		case "/v1/channel-controls/restore":
			restores++
			var body struct {
				Revision string
				Snapshot retainedSnapshot
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Revision != revision {
				t.Error("invalid atomic restore", err, body.Revision)
				http.Error(w, "stale", 409)
				return
			}
			live, revision = body.Snapshot, "boot:2"
			writeJSON(w, 200, map[string]any{"revision": revision, "instance_id": "boot"})
		default:
			t.Error("unexpected gateway path", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()
	source := controlSource{sourceView: sourceView{ID: "source", Base: gateway.URL, Name: "Gateway"}, Key: "admin-secret"}
	if _, err := s.control.saveSource(ctx, source, false); err != nil {
		t.Fatal(err)
	}
	token, err := s.control.newSession(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path string, body io.Reader, include bool) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, body)
		r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: token})
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(managementOptimizationViewHeader, managementOptimizationCompactView)
		if include {
			r.Header.Set("X-Console-Optimization-Imports", "include")
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	path := "/v1/channel-management/optimization-preview?" + url.Values{"filters": {mustJSON(managementQueryFilters{Model: existing.Model, Availability: "success", GroupStatus: "available", Sort: "asc"})}}.Encode()
	for _, include := range []bool{false, true} {
		w := request(http.MethodGet, path, nil, include)
		var preview managementOptimizationCompactResponse
		if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil || w.Code != 200 || preview.Total != 2 ||
			len(preview.ImportDestinations) != 1 || preview.ImportDestinations[0].KeyID != caller ||
			preview.Rows[0].FirstImport != include || preview.Rows[1].FirstImport != include ||
			(len(preview.Input.Accounts[0].Targets) == 2) != include || strings.Contains(w.Body.String(), "native-secret") {
			t.Fatalf("incorrect first import preview (enabled=%v) %d %v %s", include, w.Code, err, w.Body.String())
		}
	}
	in := channelBatchInput{Revision: revision, Part: "optimize_import", FirstImportKey: caller,
		FirstImports: []optimizationFirstImport{
			{Account: "a", Group: first, Models: map[string]string{existing.Model: "gemini", "fixture-responses": "responses"}},
			{Account: "a", Group: second, Models: map[string]string{existing.Model: "gemini"}},
		}}
	apply := func() *httptest.ResponseRecorder {
		return request(http.MethodPost, "/v1/sources/source/channel-batch", strings.NewReader(mustJSON(in)), false)
	}
	exec(`UPDATE console_sub_models SET result=jsonb_set(result,'{availability,terminal_status}','"missing"') WHERE model=$1 AND group_id=$2`, existing.Model, second)
	if w := apply(); w.Code != http.StatusConflict || created != 0 || restores != 0 {
		t.Fatal("stale or unhealthy evidence caused writes", w.Code, w.Body.String(), created, restores)
	}
	exec(`UPDATE console_sub_models SET result=result #- '{availability,terminal_status}' WHERE model=$1 AND group_id=$2`, existing.Model, second)
	w := apply()
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"first_imports":2`) || created != 2 || restores != 1 || len(live.Channels) != 3 {
		t.Fatalf("first import failed: %d %s credentials=%d restores=%d channels=%d", w.Code, w.Body.String(), created, restores, len(live.Channels))
	}
	one, two := subProviderName("a", first, caller), subProviderName("a", second, caller)
	wantOrder := []string{"native", protocolProvider(one, "gemini"), two}
	if !reflect.DeepEqual(live.Rules[0].Order, wantOrder) || !reflect.DeepEqual(live.Rules[0].Disabled, []string{"native"}) ||
		!strings.Contains(string(live.Settings[one]), "service_tier_disabled") || strings.Contains(w.Body.String(), "business-secret") {
		t.Fatal("route order, disabled rules, tier defaults or credential scope changed", live.Rules)
	}
	in.Revision = revision
	if w := apply(); w.Code != http.StatusConflict || created != 2 || restores != 1 {
		t.Fatal("already connected groups were submitted again", w.Code, w.Body.String(), created, restores)
	}
}
