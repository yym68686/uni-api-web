package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
)

// Exercise HTTP queue -> durable claim -> complete sync using local fixtures,
// including site-discovered models and successful historical results.
func TestSubSyncSelectedModelsReachEveryProbeStage(t *testing.T) {
	for _, test := range []struct {
		models   []string
		disabled bool
		single   bool
	}{
		{}, {models: []string{"gemini-4-argon"}},
		{models: []string{"gpt-6.1-sol", "gemini-4-argon", "extra-selected"}},
		{models: []string{"gpt-6.1-sol", "gemini-4-argon", "extra-selected"}, disabled: true},
		{models: []string{"gemini-4-argon"}, single: true},
		{models: []string{"gpt-6.1-sol", "gemini-4-argon", "extra-selected"}, single: true},
		{models: []string{"gpt-6.1-sol", "gemini-4-argon", "extra-selected"}, single: true, disabled: true},
	} {
		selected := test.models
		name := strings.Join(selected, "+")
		if test.disabled {
			name += "-disabled"
		}
		if test.single {
			name += "-single"
		}
		t.Run(name, func(t *testing.T) {
			s, account, owner := newAPITestService(t)
			ctx := context.Background()
			group, err := s.newAPIGroupID(ctx, account, "default")
			if err != nil {
				t.Fatal(err)
			}
			oldTools := subCapabilityResult{Status: "supported", Model: "gpt-5.6-terra", CheckedAt: 123, Attempts: []subProbe{}}
			oldResult := subResult{Model: "gpt-5.6-terra", CheckedAt: 123, Availability: subProbe{Status: "success"}}
			if _, err = s.control.db.Exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,state,compaction_state,compaction,tool_use_state,tool_use) VALUES($1,$2,'default','openai','done','done',$3,'done',$3)`, account, group, mustJSON(oldTools)); err != nil {
				t.Fatal(err)
			}
			if test.disabled {
				target := detectionTarget{Account: account, Group: group}
				if _, err = s.control.db.Exec(`INSERT INTO console_channel_detection_settings(owner,scope,account_id,group_id) VALUES($1,$2,$3,$4)`, owner, target.scope(), account, group); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { s.control.db.Exec(`DELETE FROM console_channel_detection_settings WHERE owner=$1`, owner) })
			}
			for _, model := range []string{"gpt-5.6-terra", "gpt-6-astra", "extra-unselected"} {
				saved := oldResult
				saved.Model = model
				if _, err = s.control.db.Exec(`INSERT INTO console_sub_models(account_id,group_id,model,state,result) VALUES($1,$2,$3,'done',$4)`, account, group, model, mustJSON(saved)); err != nil {
					t.Fatal(err)
				}
			}
			key := newAPIToken{ID: 51, UserID: 7, Name: subKeyName(account, group), Group: "default", Key: "sk-local-fixture", Status: 1, Unlimited: true}
			var mu sync.Mutex
			calls := map[string]int{}
			withSpendUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/user/self/groups":
					newAPIOK(w, map[string]any{"default": map[string]any{"ratio": 0.25}})
				case "/api/user/models":
					newAPIOK(w, []string{"extra-selected", "extra-unselected", "gpt-5.6-terra"})
				case "/api/token/":
					if r.Method != "GET" {
						t.Error("unexpected token creation")
					}
					newAPIOK(w, map[string]any{"items": []newAPIToken{key}, "total": 1})
				default:
					if r.Method != "POST" || !(strings.HasPrefix(r.URL.Path, "/v1/") || strings.HasPrefix(r.URL.Path, "/v1beta/models/")) {
						t.Error("unexpected request", r.Method, r.URL.Path)
						http.NotFound(w, r)
						return
					}
					compact := subFixtureCompaction(r)
					model := subFixtureProbeModel(r)
					mu.Lock()
					calls[model]++
					mu.Unlock()
					if test.disabled || !slices.Contains(selected, model) {
						t.Error("unchecked model was probed", model)
					}
					if compact {
						compactSSE(w, model, `[{"type":"compaction","encrypted_content":"opaque"}]`)
					} else if r.URL.Path == "/v1/responses" {
						subSSE(w, "test", model)
					} else if subModelProtocol(model) == "gemini" {
						var payload struct {
							Tools []json.RawMessage `json:"tools"`
						}
						if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
							t.Error(err)
							return
						}
						if len(payload.Tools) == 0 {
							subNativeSSE(w, model, "test")
							return
						}
						w.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprintf(w, "data: {\"modelVersion\":%q,\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"name\":\"probe_tool\",\"args\":{\"marker\":\"TOOL_PROBE_OK\"}}}]},\"finishReason\":\"STOP\"}]}\n\n", model)
					} else {
						subNativeSSE(w, model, "test")
					}
				}
			}))
			token, _ := s.control.newSession(ctx, owner)
			path := "/v1/sub2api/accounts/sync-selected"
			if test.single {
				path = "/v1/sub2api/accounts/" + account + "/sync-selected"
			}
			if len(selected) == 0 {
				path = "/v1/sub2api/accounts/sync-only"
			}
			r := httptest.NewRequest("POST", path, strings.NewReader(mustJSON(map[string]any{"models": selected})))
			r.Header.Set("Content-Type", "application/json")
			r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: token})
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, r)
			if w.Code != 202 {
				t.Fatalf("queue %d: %s", w.Code, w.Body.String())
			}
			if len(selected) == 0 {
				var stored []byte
				if err = s.control.db.QueryRow(`SELECT sync_models FROM console_sub_accounts WHERE id=$1`, account).Scan(&stored); err != nil || string(stored) != "[]" {
					t.Fatal("sync-only lost durable empty scope", string(stored), err)
				}
			}
			// A newly created worker instance must recover the submitted selection.
			worker := &Service{control: s.control, newAPILogGap: s.newAPILogGap}
			claimed, err := worker.subClaimJob(ctx)
			if err != nil || claimed.id != account {
				t.Fatalf("claim: %s %v", claimed.id, err)
			}
			worker.subRunJob(ctx, claimed)
			var state, message string
			if err = s.control.db.QueryRow(`SELECT state,message FROM console_sub_accounts WHERE id=$1`, account).Scan(&state, &message); err != nil || state != "idle" {
				t.Fatalf("worker: %s %s %v", state, message, err)
			}
			mu.Lock()
			gotCalls := map[string]int{}
			for k, v := range calls {
				gotCalls[k] = v
			}
			mu.Unlock()
			if !test.disabled && len(selected) > 0 && gotCalls["gemini-4-argon"] != 2 {
				t.Fatal("Gemini availability/tool-use probes were not both scoped", gotCalls)
			}
			if !test.disabled && len(selected) > 1 && (gotCalls["gpt-6.1-sol"] != 3+subFixtureTierProbeCountForModel("gpt-6.1-sol") || gotCalls["extra-selected"] != 1) {
				t.Fatal("availability/compression/tools not scoped", gotCalls)
			}
			wantCalls := len(selected)
			if test.disabled {
				wantCalls = 0
			}
			if len(gotCalls) != wantCalls {
				t.Fatal("unexpected probe model", gotCalls)
			}
			rows, err := s.control.db.Query(`SELECT model FROM console_model_fingerprints WHERE account_id=$1 ORDER BY model`, account)
			if err != nil {
				t.Fatal(err)
			}
			fingerprints := []string{}
			for rows.Next() {
				var m string
				if err = rows.Scan(&m); err != nil {
					t.Fatal(err)
				}
				fingerprints = append(fingerprints, m)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				t.Fatal(err)
			}
			want := []string{}
			if !test.disabled && len(selected) > 0 {
				want = append(want, "gemini-4-argon")
			}
			if !test.disabled && len(selected) > 1 {
				want = append(want, "gpt-6.1-sol")
			}
			sort.Strings(want)
			if !reflect.DeepEqual(fingerprints, want) {
				t.Fatal("fingerprint scope", fingerprints, want)
			}
			var historical subResult
			var raw []byte
			if err = s.control.db.QueryRow(`SELECT result FROM console_sub_models WHERE account_id=$1 AND model='gpt-5.6-terra'`, account).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			if err = json.Unmarshal(raw, &historical); err != nil || historical.CheckedAt != 123 {
				t.Fatal("unchecked history changed", historical, err)
			}
			if err = s.control.db.QueryRow(`SELECT tool_use FROM console_sub_targets WHERE account_id=$1 AND group_id=$2`, account, group).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var tools subCapabilityResult
			if err = json.Unmarshal(raw, &tools); err != nil {
				t.Fatal(err)
			}
			if history := toolUseModelResults(&tools)["gpt-5.6-terra"]; history == nil || history.CheckedAt != 123 {
				t.Fatal("unchecked tool history lost", tools)
			}
			if !test.disabled && slices.Contains(selected, "gemini-4-argon") {
				if result := toolUseModelResults(&tools)["gemini-4-argon"]; result == nil || result.Status != "supported" {
					t.Fatal("Gemini tool use result was not recorded", tools)
				}
			}
			if len(selected) == 0 || test.disabled {
				var queued, complete int
				if err = s.control.db.QueryRow(`SELECT count(*) FROM console_sub_models WHERE account_id=$1 AND state IN ('queued','running')`, account).Scan(&queued); err != nil || queued != 0 {
					t.Fatal("sync-only queued model work", queued, err)
				}
				if err = s.control.db.QueryRow(`SELECT count(*) FROM console_sub_targets WHERE account_id=$1 AND active AND state='done'`, account).Scan(&complete); err != nil || complete != 1 {
					t.Fatal("sync-only group not completed", complete, err)
				}
				headers, err := readSubAccountHeaders(ctx, s.control.db, owner, account)
				if err != nil || len(headers) != 1 || (len(selected) == 0 && !headers[0].SyncOnly) {
					t.Fatal("sync-only header missing", err)
				}
			}
			if len(selected) <= 1 || test.disabled {
				if err = s.control.db.QueryRow(`SELECT compaction FROM console_sub_targets WHERE account_id=$1 AND group_id=$2`, account, group).Scan(&raw); err != nil {
					t.Fatal(err)
				}
				var compact subCapabilityResult
				json.Unmarshal(raw, &compact)
				if compact.CheckedAt != 123 {
					t.Fatal("Gemini-only sync launched GPT capability probe", compact)
				}
			}
		})
	}
}

func TestSiteTierProbeRequiresSelectedModelScope(t *testing.T) {
	model := "gpt-6.2-sol"
	if subTierProbeSelected(context.Background(), 1, model) {
		t.Fatal("unscoped legacy sync must not add billable tier probes")
	}
	if !subTierProbeSelected(withSubSyncModels(context.Background(), []string{model}), 1, model) {
		t.Fatal("new-site sync must probe explicitly selected models")
	}
	if subTierProbeSelected(withSubSyncModels(context.Background(), []string{"gpt-6-astra"}), 1, model) {
		t.Fatal("new-site sync probed a model outside the user's selection")
	}
	manual := context.WithValue(context.Background(), siteModelCheckScopeKey{}, map[int64][]string{1: {model}})
	if !subTierProbeSelected(manual, 1, model) || subTierProbeSelected(manual, 2, model) {
		t.Fatal("manual check must remain scoped to its selected group")
	}
}
