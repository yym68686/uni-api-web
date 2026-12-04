package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestSiteChannelSavePrunesRemovedModelFromSharedGroupAtomically(t *testing.T) {
	const kept, removed, added = "gemini-4-hydrogen", "gemini-3.8-flash", "gemini-4-carbon"
	const group = 7
	s, account, source := bindingFixture(t, "https://site.example")
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.control.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform) VALUES($1,$2,'fixture','gemini')`, account.ID, group)
	exec(`INSERT INTO console_sub_models(account_id,group_id,model,state,result) VALUES($1,$2,$3,'done',$4)`,
		account.ID, group, added, mustJSON(subResult{Model: added, Availability: subProbe{Status: "success", Protocol: "gemini"}}))

	key := "key-" + strings.Repeat("a", 64)
	provider := subProviderName(account.ID, group, key)
	document := map[string]any{"provider": provider, "base_url": "https://site.example/v1beta", "engine": "gemini", "api": "fixture-site-secret", "model": []string{kept, removed}}
	routing := map[string]any{
		"keys": map[string]any{key: map[string]any{"name": "renamed", "models": map[string]string{kept: "kept", removed: "shared"}}},
		"groups": map[string]any{
			"kept":   map[string]any{"name": "kept", "model": kept, "channels": []string{provider}, "disabled": []string{}},
			"shared": map[string]any{"name": "shared", "model": removed, "channels": []string{provider, "other"}, "disabled": []string{provider}},
		},
	}
	digest := tokenHash(canonicalSettings(routing))
	badExport := true
	restores := 0
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/channel-controls":
			writeJSON(w, 200, map[string]any{"revision": "boot:1", "instance_id": "boot", "temporary_channel_management": true,
				"temporary_channel_restore": true, "channel_settings": true, "automatic_engine": true, "routing_digest": digest,
				"temporary_channels": []retainedChannel{{Provider: provider, KeyID: key, Models: []string{kept, removed}}}})
		case "/v1/channel-settings/export":
			export := map[string]any{"revision": "boot:1", "temporary_definitions": map[string]any{provider: document}, "channel_settings": map[string]any{}}
			if !badExport {
				export["routing"] = routing
			}
			writeJSON(w, 200, export)
		case "/v1/model-channels":
			if r.URL.Query().Get("scope") != "internal" {
				t.Error("editing must use internal membership")
			}
			writeJSON(w, 200, map[string]any{"data": []batchCatalogRow{
				{Provider: provider, Model: kept, Engine: "gemini"},
				{Provider: provider, Model: removed, Engine: "gemini"},
				{Provider: "other", Model: removed, Engine: "gemini"},
			}})
		case "/v1/channel-controls/restore":
			restores++
			var input struct {
				Revision string
				Snapshot retainedSnapshot
			}
			var saved struct {
				Groups map[string]targetRouteGroup
				Keys   map[string]any
			}
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Revision != "boot:1" ||
				r.URL.Query().Get("keep_new_models_private") != "true" ||
				json.Unmarshal(input.Snapshot.Routing, &saved) != nil ||
				!reflect.DeepEqual(saved.Groups["shared"].Channels, []string{"other"}) ||
				!reflect.DeepEqual(saved.Groups["shared"].Disabled, []string{}) ||
				!reflect.DeepEqual(saved.Groups["kept"].Channels, []string{provider}) ||
				len(saved.Groups) != 2 || canonicalSettings(saved.Keys) != canonicalSettings(routing["keys"]) ||
				len(input.Snapshot.Channels) != 1 || !reflect.DeepEqual(input.Snapshot.Channels[0].Models, []string{added, kept}) {
				t.Error("atomic save did not preserve valid group membership and permissions", err)
				writeJSON(w, 400, map[string]any{"error": map[string]string{"message": "Group contains an invalid or unavailable channel or model"}})
				return
			}
			writeJSON(w, 200, map[string]any{"revision": "boot:2", "instance_id": "boot"})
		default:
			t.Error("unexpected gateway path", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()
	source.Base = gateway.URL
	if _, err := s.control.saveSource(ctx, source, false); err != nil {
		t.Fatal(err)
	}
	token, err := s.control.newSession(ctx, account.Owner)
	if err != nil {
		t.Fatal(err)
	}
	save := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPatch, "/v1/sub2api/channels", strings.NewReader(mustJSON(subImportInput{
			Action: "replace", SourceID: source.ID, KeyID: key, AccountID: account.ID, GroupID: group,
			Provider: provider, Revision: "boot:1", Models: []string{kept, added}, Position: 1,
		})))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: token})
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	if w := save(); w.Code != 409 || restores != 0 {
		t.Fatal("saved without a matching routing export", w.Code, w.Body.String())
	}
	badExport = false
	if w := save(); w.Code != 200 || restores != 1 || strings.Contains(w.Body.String(), "fixture-site-secret") {
		t.Fatal("save failed", w.Code, w.Body.String())
	}
}
