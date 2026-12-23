package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAudioRoutingReceiptsAndDirectSettings(t *testing.T) {
	for _, v := range []serviceTierResult{{Status: "unsupported"}, {Status: "not_honored", Observed: "audio"}, {Status: "unsupported", Observed: "completed"}, {Status: "supported", Observed: "audio_rejected"}} {
		if validAudioReceipt(v) {
			t.Fatal("ambiguous evidence accepted", v)
		}
	}
	doc := map[string]any{}
	if !directRules(doc)["audio"] {
		t.Fatal("audio disabled by default")
	}
	if err := setDirectRules(doc, map[string]any{"audio": false}, false); err != nil || directRules(doc)["audio"] || !directRules(doc)["tool"] || directIdentityChanged(map[string]any{}, doc) {
		t.Fatal(err, doc)
	}
	if len(audioChanges([]any{nil, "one", "one", "two", "__uni_console_global_preferences__"})) != 2 {
		t.Fatal("invalid targets")
	}
}

func TestAudioProbeAndLiveDenialsPersistOnlyConfirmedClosures(t *testing.T) {
	svc, _, owner := subUsageTestService(t)
	ctx := context.Background()
	id := "audio-" + randomID()[:10]
	defer func() {
		svc.control.db.Exec("DELETE FROM console_channel_settings_operations WHERE source_id=$1", id)
		svc.control.db.Exec("DELETE FROM console_configured_channels WHERE source_id=$1", id)
		svc.control.db.Exec("DELETE FROM console_sources WHERE id=$1", id)
	}()
	scope, binding := strings.Repeat("a", 64), strings.Repeat("b", 64)
	revision := "r1"
	result := "inconclusive"
	var probes, writes int
	settings := map[string]any{}
	intent := map[string]any{"settings": settings, "temporary_definitions": map[string]any{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case serviceTierProbePath:
			var input struct {
				Tier   string
				Verify bool   `json:"verify_only"`
				Scope  string `json:"expected_scope"`
			}
			if json.NewDecoder(r.Body).Decode(&input) != nil || input.Tier != "audio" {
				t.Error("bad probe")
			}
			out := serviceTierResult{Status: "ready", Scope: scope, Binding: binding, UpstreamModel: "model", CheckedAt: time.Now().Unix()}
			if !input.Verify {
				if input.Scope != scope {
					t.Error("unfenced probe")
				}
				probes++
				out.Status = result
				switch result {
				case "unsupported":
					out.Observed = "audio_control"
				case "supported":
					out.Observed = "audio"
				case "changed":
					out.Status = "unsupported"
					out.Observed = "audio_rejected"
					revision = "r2"
				}
			}
			writeJSON(w, 200, out)
		case "/v1/channel-controls":
			writeJSON(w, 200, map[string]any{"revision": revision, "instance_id": "instance", "channel_settings": true, "channel_settings_digest": tokenHash(canonicalSettings(settings)), "rules": []any{}, "temporary_channels": []any{}})
		case "/v1/channel-settings/providers":
			writeJSON(w, 200, map[string]any{"providers": []any{}})
		case "/v1/channel-settings/export":
			writeJSON(w, 200, map[string]any{"revision": revision, "channel_settings": settings, "temporary_definitions": map[string]any{}})
		case "/v1/channel-settings/validate":
			writeJSON(w, 200, map[string]any{"status": "validated", "revision": revision, "intent": intent})
		case "/v1/channel-settings":
			if r.Method == "GET" {
				writeJSON(w, 200, map[string]any{"provider": "one", "revision": revision, "effective": map[string]any{}})
				return
			}
			var in channelSettingMutation
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Revision != revision || len(in.Changes) != 1 || len(in.Changes[0].Set) != 1 || in.Changes[0].Set[audioRule] != false {
				t.Error("unsafe settings mutation", in)
			}
			writes++
			settings[in.Changes[0].Provider] = map[string]any{"set": map[string]any{audioRule: false}, "remove": []string{}}
			revision += "x"
			writeJSON(w, 200, map[string]any{"status": "applied", "revision": revision, "intent": intent})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	src := controlSource{sourceView: sourceView{ID: id, Name: "Audio", Base: server.URL}, Key: "catalog", ConfigKey: "admin"}
	if _, err := svc.control.saveSource(ctx, src, false); err != nil {
		t.Fatal(err)
	}
	token, err := svc.control.newSession(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	probe := func(rev string, code int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/v1/sources/"+id+"/channel-settings/audio-probe", strings.NewReader(mustJSON(map[string]any{"provider": "one", "model": "model", "revision": rev})))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: token})
		w := httptest.NewRecorder()
		svc.controlHandler().ServeHTTP(w, r)
		if w.Code != code || strings.Contains(w.Body.String(), binding) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	probe("stale", 409)
	probe("r1", 200)
	result = "supported"
	probe("r1", 200)
	result = "changed"
	probe("r1", 409)
	if writes != 0 || probes != 3 {
		t.Fatal(writes, probes)
	}
	result = "unsupported"
	probe("r2", 200)
	if writes != 1 || settings["one"] == nil {
		t.Fatal(writes, settings)
	}
	svc.persistAudioDenials(ctx, src, map[string]any{"revision": revision, "audio_denials": []any{"two"}})
	if writes != 2 || settings["two"] == nil || probes != 4 {
		t.Fatal(writes, probes, settings)
	}
	record, err := svc.control.retainedRecord(ctx, id)
	if err != nil || record.Revision != revision || record.Encrypted == "" {
		t.Fatal("retention not confirmed", err)
	}
}
