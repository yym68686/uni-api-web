package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Exercise the actual add-channel HTTP handler, New API token provisioning,
// encrypted credential retention and final atomic gateway route application.
func TestNewAPIImportReportsTokenLimitThenAppliesExactlyOnce(t *testing.T) {
	s, account, owner := newAPITestService(t)
	ctx := context.Background()
	group, err := s.newAPIGroupID(ctx, account, "中转pro分组")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.control.db.Exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,remote_key_id) VALUES($1,$2,'中转pro分组','openai',42) ON CONFLICT(account_id,group_id) DO UPDATE SET active=true`, account, group); err != nil {
		t.Fatal(err)
	}
	models := []string{"gpt-6-astra", "gpt-6-sol", "gpt-6-luna", "gpt-5.6-sol", "gpt-5.6-luna"}
	states := []string{"done", "queued", "interrupted", "skipped", "rejected"}
	for i, model := range models {
		raw, _ := json.Marshal(subResult{Model: model, Availability: subProbe{Status: "success", Protocol: "responses"}})
		if _, err = s.control.db.Exec(`INSERT INTO console_sub_models(account_id,group_id,model,state,result) VALUES($1,$2,$3,$4,$5)`, account, group, model, states[i], string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	groupsRead, creates, reveals, applies, afterCreateLists := 0, 0, 0, 0, 0
	routeName := "uni-console-route-" + account + "-" + fmt.Sprint(group)
	var created newAPIToken
	oldKeyMissing := false
	withSpendUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/user/self/groups":
			groupsRead++
			if groupsRead == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(429)
				return
			}
			newAPIOK(w, map[string]any{"中转pro分组": map[string]any{"ratio": 1}})
		case r.URL.Path == "/api/user/self":
			newAPIOK(w, map[string]any{"id": 7, "username": "fixture"})
		case r.URL.Path == "/api/token/" && r.Method == "GET":
			tokens := []newAPIToken{
				{ID: 43, UserID: 7, Name: routeName + "2", Group: "another-group", Status: 1, Key: "sk-****"},
			}
			if creates == 0 {
				tokens = append(tokens, newAPIToken{ID: 42, UserID: 7, Name: "unrelated", Status: 2, Key: "sk-****"})
			}
			if created.ID > 0 {
				afterCreateLists++
				if afterCreateLists == 1 {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				if afterCreateLists > 2 { // The new key is not visible immediately.
					tokens = append(tokens, created)
				}
			}
			newAPIOK(w, map[string]any{"items": tokens, "total": len(tokens)})
		case r.URL.Path == "/api/token/" && r.Method == "POST":
			creates++
			if creates == 1 {
				writeJSON(w, 200, map[string]any{"success": false, "message": "Maximum number of tokens reached (2)"})
				return
			}
			if creates > 2 && !oldKeyMissing {
				t.Error("duplicated token creation")
			}
			if err := json.NewDecoder(r.Body).Decode(&created); err != nil {
				t.Error(err)
			}
			if created.Name != subKeyName(account, group) || created.Group != "中转pro分组" || !created.Unlimited {
				t.Error("wrong business key scope")
			}
			created.ID, created.UserID, created.Status, created.Key = int64(97+creates), 7, 1, "sk-****"
			newAPIOK(w, nil)
		case r.URL.Path == "/api/token/99" && oldKeyMissing && r.Method == http.MethodGet:
			http.NotFound(w, r)
		case (r.URL.Path == "/api/token/99/key" || r.URL.Path == "/api/token/100/key") && r.Method == http.MethodPost:
			reveals++
			if reveals == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(429)
				return
			}
			newAPIOK(w, map[string]string{"key": "dedicated-business-secret"})
		default:
			t.Error("unexpected upstream operation", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	var applied map[string]any
	callerID := "key-" + strings.Repeat("a", 64)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/channel-controls":
			writeJSON(w, 200, map[string]any{"revision": "boot:1", "instance_id": "boot", "temporary_channel_import": true, "temporary_channel_restore": true, "channel_settings": true, "automatic_engine": true})
		case "/v1/channel-settings/export":
			writeJSON(w, 200, map[string]any{"revision": "boot:1", "channel_settings": map[string]any{}, "temporary_definitions": map[string]any{}})
		case "/v1/model-channels":
			writeJSON(w, 200, map[string]any{"data": []any{}})
		case "/v1/api-keys":
			if r.URL.Query().Get("scope") != "internal" {
				t.Error("channel imports must check the internal calling-key directory")
			}
			writeJSON(w, 200, map[string]any{"can_inspect_all": true, "data": []importKey{{ID: callerID, Position: 1}}})
		case "/v1/channel-controls/restore":
			if r.URL.Query().Has("keep_new_models_private") {
				t.Error("import must expose newly added models to the selected Key by default")
			}
			applies++
			json.NewDecoder(r.Body).Decode(&applied)
			writeJSON(w, 200, map[string]any{"revision": "boot:2", "instance_id": "boot"})
		default:
			t.Error("unexpected gateway operation", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()
	sourceID := "rate-import-" + randomID()[:8]
	t.Cleanup(func() { s.control.db.Exec(`DELETE FROM console_sources WHERE id=$1`, sourceID) })
	if _, err = s.control.saveSource(ctx, controlSource{sourceView: sourceView{ID: sourceID, Name: "Fixture", Base: gateway.URL}, Key: "gateway-secret"}, false); err != nil {
		t.Fatal(err)
	}
	session, err := s.control.newSession(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(subImportInput{AccountID: account, GroupID: group, SourceID: sourceID, KeyID: sourceID + "::" + callerID, Revision: "boot:1", Models: models, Position: 1,
		Protocols: map[string]string{models[0]: "responses"}})
	submit := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/v1/sub2api/channels", strings.NewReader(string(raw)))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: session})
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	w := submit()
	if w.Code != 409 || !strings.Contains(w.Body.String(), "site_token_capacity") || !strings.Contains(w.Body.String(), "令牌已满") {
		t.Fatalf("site token limit not explained: %d %s", w.Code, w.Body.String())
	}
	if creates != 1 || reveals != 0 || applies != 0 {
		t.Fatalf("rejected creation changed routing: creates=%d reveals=%d applies=%d", creates, reveals, applies)
	}
	var retained bool
	if err = s.control.db.QueryRow(`SELECT routing_key_id<>0 OR encrypted_routing_key<>'' FROM console_sub_targets WHERE account_id=$1 AND group_id=$2`, account, group).Scan(&retained); err != nil || retained {
		t.Fatalf("rejected creation retained a key: %t %v", retained, err)
	}
	capacity, err := s.readNewAPITokenCapacity(ctx, account, "https://usage.example", 7)
	if err != nil || capacity.limit != 2 {
		t.Fatalf("capacity=%+v err=%v", capacity, err)
	}
	if _, err := s.control.db.Exec(`UPDATE console_sub_models SET state='done',
 result=jsonb_set(result,'{availability,status}','"error"') WHERE account_id=$1 AND group_id=$2 AND model=$3`, account, group, models[0]); err != nil {
		t.Fatal(err)
	}
	if w := submit(); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "可用检测结果") {
		t.Fatalf("a completed failure should supersede the last success: %d %s", w.Code, w.Body.String())
	}
	if _, err := s.control.db.Exec(`UPDATE console_sub_models SET state='interrupted',
 result=jsonb_set(result,'{availability,status}','"success"') WHERE account_id=$1 AND group_id=$2 AND model=$3`, account, group, models[0]); err != nil {
		t.Fatal(err)
	}
	w = submit()
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if groupsRead != 3 || creates != 2 || afterCreateLists != 3 || reveals != 2 || applies != 1 {
		t.Fatalf("groups=%d creates=%d confirmations=%d reveals=%d applies=%d", groupsRead, creates, afterCreateLists, reveals, applies)
	}
	var encrypted string
	var key, checkID int64
	if err = s.control.db.QueryRow(`SELECT routing_key_id,remote_key_id,encrypted_routing_key FROM console_sub_targets WHERE account_id=$1 AND group_id=$2`, account, group).Scan(&key, &checkID, &encrypted); err != nil {
		t.Fatal(err)
	}
	secret, err := s.control.decrypt(encrypted)
	if err != nil || key != 99 || key != checkID || secret != "sk-dedicated-business-secret" || encrypted == secret {
		t.Fatal("business key not retained encrypted")
	}
	if applied["revision"] != "boot:1" {
		t.Fatal("lost concurrency fence")
	}
	if _, err := s.control.db.Exec(`UPDATE console_sub_targets SET routing_key_id=0,encrypted_routing_key=''
 WHERE account_id=$1 AND group_id=$2`, account, group); err != nil {
		t.Fatal(err)
	}
	reused, err := s.newAPIEnsureKey(ctx, account, "https://usage.example", routeName, group)
	if err != nil || reused.ID != 99 || creates != 2 || reveals != 2 || applies != 1 {
		t.Fatalf("full inventory should adopt a previously saved probe key: key=%d creates=%d reveals=%d applies=%d err=%v",
			reused.ID, creates, reveals, applies, err)
	}
	snapshot, _ := json.Marshal(applied["snapshot"])
	for _, model := range models {
		if !strings.Contains(string(snapshot), model) {
			t.Fatal("missing routed model", model)
		}
	}
	var state string
	s.control.db.QueryRow(`SELECT state FROM console_sub_accounts WHERE id=$1`, account).Scan(&state)
	if state != "idle" {
		t.Fatal("account lease not released")
	}
	oldKeyMissing, created = true, newAPIToken{}
	if _, err := s.control.db.Exec(`UPDATE console_sub_accounts SET state='running',job_id='replace-route-key',lease_until=now()+interval '1 minute' WHERE id=$1`, account); err != nil {
		t.Fatal(err)
	}
	replacement, err := s.newAPIEnsureKey(context.WithValue(ctx, newAPIKeyJobContext{}, "replace-route-key"), account, "https://usage.example", routeName, group)
	if err != nil || replacement.ID != 100 || creates != 3 || applies != 1 {
		t.Fatalf("confirmed removal should allow exactly one replacement: key=%d creates=%d applies=%d err=%v", replacement.ID, creates, applies, err)
	}
}
