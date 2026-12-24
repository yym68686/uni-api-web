package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRouteGroupsRealGatewayRetention(t *testing.T) {
	binary, dsn := os.Getenv("TEST_UNI_API_BINARY"), os.Getenv("TEST_CONTROL_DATABASE_URL")
	if binary == "" || dsn == "" {
		t.Skip("local uni-api binary and PostgreSQL required")
	}
	const admin = "admin-fixture"
	ctx := context.Background()
	dir := t.TempDir()
	config := filepath.Join(dir, "api.json")
	if err := os.WriteFile(config, []byte(`{"providers":[{"provider":"first","engine":"gpt","base_url":"http://127.0.0.1:1/v1/responses","api":"fixture-upstream","model":["m"]},{"provider":"second","engine":"gpt","base_url":"http://127.0.0.1:1/v1/responses","api":"fixture-upstream","model":["m"]}],"api_keys":[{"api":"admin-fixture","model":["second/m","first/m"]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	store, err := newControlStore(dsn, strings.Repeat("r", 32))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	src := controlSource{sourceView: sourceView{ID: "routing-real-" + randomID()[:10], Name: "Local", Base: "http://" + listener.Addr().String()}, Key: admin}
	defer store.db.Exec(`DELETE FROM console_sources WHERE id=$1`, src.ID)
	if _, err = store.saveSource(ctx, src, false); err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.Exec(`INSERT INTO console_control_snapshots(source_id,enabled) VALUES($1,false) ON CONFLICT(source_id) DO UPDATE SET enabled=false`, src.ID); err != nil {
		t.Fatal(err)
	}
	s := &Service{control: store}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/runtime-restore/{id}", s.bootstrapControls)
	console := httptest.NewServer(mux)
	defer console.Close()
	start := func() func() {
		log, err := os.CreateTemp(dir, "gateway-*.log")
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(binary)
		cmd.Dir, cmd.Stdout, cmd.Stderr = dir, log, log
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "PORT=" + strconv.Itoa(port),
			"DISABLE_DATABASE=true", "UNI_API_CONFIG_PATH=" + config, "RUST_RESPONSES_CONFIG_SNAPSHOT_PATH=" + filepath.Join(dir, "snapshot.json"),
			"UNI_API_SHARED_MEMORY_RESERVATION_PATH=" + filepath.Join(dir, "ledger"), "RUST_REQUEST_SPOOL_DIRECTORY=" + filepath.Join(dir, "spool"),
			"RUST_REQUEST_SPOOL_DISK_RESERVE_BPS=0", "RUST_REQUEST_SPOOL_INODE_RESERVE_BPS=0", "NO_PROXY=127.0.0.1,localhost",
			"UNI_API_CONTROL_RESTORE_URL=" + console.URL + "/v1/runtime-restore/" + src.ID, "UNI_API_CONTROL_RESTORE_TOKEN=" + admin}
		if err := cmd.Start(); err != nil {
			log.Close()
			t.Fatal(err)
		}
		stop := func() { _ = cmd.Process.Kill(); _ = cmd.Wait(); _ = log.Close() }
		for until := time.Now().Add(12 * time.Second); time.Now().Before(until); {
			if _, _, err := s.settingsGateway(ctx, src, "GET", routeGroupsPath, nil); err == nil {
				return stop
			}
			time.Sleep(30 * time.Millisecond)
		}
		stop()
		raw, _ := os.ReadFile(log.Name())
		t.Fatalf("gateway did not start: %s", raw)
		return nil
	}
	stop := start()
	defer func() { stop() }()
	if _, err = store.db.Exec(`UPDATE console_control_snapshots SET enabled=true WHERE source_id=$1`, src.ID); err != nil {
		t.Fatal(err)
	}
	session, err := store.newSession(ctx, "routing-test")
	if err != nil {
		t.Fatal(err)
	}
	callPath := func(path string, body any, want int) map[string]any {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		r := httptest.NewRequest(method, "/v1/sources/"+src.ID+"/route-groups"+path, strings.NewReader(mustJSON(body)))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: session})
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s route groups: got %d, want %d: %s", method, w.Code, want, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("route groups response can be cached")
		}
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	call := func(body any, want int) map[string]any { return callPath("", body, want) }
	before := call(nil, 200)
	var groups []targetRouteGroup
	if decodeMap(before["groups"], &groups) != nil || len(groups) != 1 || groups[0].Name != "mdefault" || !reflect.DeepEqual(groups[0].Channels, []string{"second", "first"}) || before["writable"] != true {
		t.Fatal("default route lost its name, permission, or original order", before)
	}
	create := map[string]any{"revision": before["revision"], "operation_id": "create", "action": "create_key", "name": "fixture"}
	created := call(create, 200)
	newKey, _ := created["created"].(map[string]any)
	token, _ := newKey["secret"].(string)
	if token == "" || created["persistence_pending"] == true || strings.Contains(mustJSON(call(nil, 200)), token) {
		t.Fatal("new key not persisted or leaked in a later response")
	}
	keySecretPath := "/key-secret?key_id=" + url.QueryEscape(newKey["id"].(string))
	if copied := callPath(keySecretPath, nil, 200); len(copied) != 1 || copied["secret"] != token {
		t.Fatal("copy did not return only the selected calling Key")
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/sources/"+src.ID+"/route-groups"+keySecretPath, nil))
	if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), token) {
		t.Fatal("anonymous copy request was not rejected")
	}
	call(create, 409)
	// Exercise the production site-channel endpoint with a managed caller;
	// the panel, gateway and database are local fixtures only.
	accountID := "sub_" + randomID()[:16]
	defer store.db.Exec(`DELETE FROM console_sub_accounts WHERE id=$1`, accountID)
	createdCredentials := make(chan struct{}, 8)
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data any
		switch r.URL.Path {
		case "/api/v1/groups/available":
			data = []subRemoteGroup{{ID: 131, Name: "gemini", Platform: "openai", AllowMessagesDispatch: new(bool)}}
		case "/api/v1/keys":
			if r.Method == http.MethodGet {
				data = map[string]any{"items": []any{}, "pages": 1}
			} else {
				createdCredentials <- struct{}{}
				data = subRemoteKey{ID: 99, Name: subRouteKeyName(accountID, 131), GroupID: 131, Key: "local-upstream-business-key", Status: "active"}
			}
		case "/api/v1/keys/99":
			data = subRemoteKey{ID: 99, Name: subRouteKeyName(accountID, 131), GroupID: 131, Key: "local-upstream-business-key", Status: "active"}
		default:
			t.Errorf("unexpected local panel request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": data})
	}))
	defer panel.Close()
	panelURL, err := url.Parse(panel.URL)
	if err != nil {
		t.Fatal(err)
	}
	previousHTTP := subHTTP
	subHTTP = &http.Client{Transport: subTestTransport{panelURL, http.DefaultTransport}}
	defer func() { subHTTP = previousHTTP }()
	auth, err := store.encrypt(`{"access_token":"test-panel-session"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO console_sub_accounts(id,owner,name,base,email,encrypted_auth) VALUES($1,'routing-test','tokents','https://site.example','test@example.com',$2)`, accountID, auth); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,active) VALUES($1,131,'gemini','openai',true)`, accountID); err != nil {
		t.Fatal(err)
	}
	const upstream = "gemini-4-hydrogen"
	modelNames := []string{upstream}
	for i := 1; i < 100; i++ {
		modelNames = append(modelNames, fmt.Sprintf("gemini-fixture-%03d", i))
	}
	for _, model := range modelNames {
		verified := mustJSON(subResult{Model: model, Availability: subProbe{Status: "success", Protocol: "gemini"}})
		if _, err := store.db.Exec(`INSERT INTO console_sub_models(account_id,group_id,model,state,result) VALUES($1,131,$2,'done',$3)`, accountID, model, verified); err != nil {
			t.Fatal(err)
		}
	}
	keyID := newKey["id"].(string)
	importSite := func(action string, revision any, models []string, want int) {
		t.Helper()
		method := http.MethodPost
		if action != "" {
			method = http.MethodPatch
		}
		r := httptest.NewRequest(method, "/v1/sub2api/channels", strings.NewReader(mustJSON(map[string]any{
			"action": action, "account_id": accountID, "group_id": 131, "source_id": src.ID, "api_key_id": keyID,
			"revision": revision, "position": 1, "models": models,
		})))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: session})
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("site import %q: got %d, want %d: %s", action, w.Code, want, w.Body.String())
		}
	}
	importSite("", created["revision"], []string{"gemini-not-tested"}, 400)
	if len(createdCredentials) != 0 {
		t.Fatal("a rejected import created a site credential")
	}
	importSite("", created["revision"], modelNames, 200)
	caller := src
	caller.Key = token
	checkModels := func(want ...string) {
		t.Helper()
		result, _, err := s.settingsGateway(ctx, caller, "GET", "/v1/models", nil)
		var rows []struct{ ID string }
		if err != nil || decodeMap(result["data"], &rows) != nil || len(rows) != len(want) {
			t.Fatalf("unexpected public model list: %v %v", result, err)
		}
		actual := []string{}
		for _, row := range rows {
			actual = append(actual, row.ID)
		}
		expected := slices.Clone(want)
		slices.Sort(actual)
		slices.Sort(expected)
		if !slices.Equal(actual, expected) {
			t.Fatalf("unexpected public models: %v", actual)
		}
	}
	checkModels(modelNames...)
	otherModels := slices.DeleteFunc(slices.Clone(modelNames), func(model string) bool { return model == upstream })
	checkInternal := func(count int) {
		t.Helper()
		raw, _, e := fetchInternalModelChannels(ctx, src, keyID)
		rows, ok := raw["data"].([]any)
		if e != nil || !ok || len(rows) != count {
			t.Fatalf("internal model catalog has %d rows, want %d: %v", len(rows), count, e)
		}
	}
	checkInternal(100)
	current := call(nil, 200)
	importedModelGroup := func(view map[string]any) (string, int) {
		t.Helper()
		var keys []struct {
			ID     string            `json:"id"`
			Models map[string]string `json:"models"`
		}
		if err := decodeMap(view["keys"], &keys); err != nil {
			t.Fatal(err)
		}
		for _, key := range keys {
			if key.ID == keyID {
				return key.Models[upstream], len(key.Models)
			}
			if key.Models[upstream] != "" {
				t.Fatal("unrelated Key received imported models")
			}
		}
		t.Fatal("calling Key missing from directory")
		return "", 0
	}
	owned, count := importedModelGroup(current)
	if owned == "" || count != 100 {
		t.Fatalf("expected 100 public imported models, got %d", count)
	}
	current = call(map[string]any{"revision": current["revision"], "operation_id": "close-import", "action": "model_status", "id": keyID, "model": upstream, "enabled": false}, 200)
	checkModels(otherModels...)
	// Explicit group attachment remains separate and doesn't require a Key
	// mapping, even if an older client still includes the calling-key field.
	attach := map[string]any{"revision": current["revision"], "operation_id": "attach", "action": "site_channel", "id": groups[0].ID, "model": "m", "account_id": accountID, "site_group_id": 131, "upstream_model": upstream, "calling_key_id": keyID}
	attached := callPath("/site-channel", attach, 200)
	if attached["persistence_pending"] == true || !strings.Contains(mustJSON(attached["groups"]), "site-route-") {
		t.Fatal("site channel was not durably added to the selected group")
	}
	checkExclusions := func() {
		t.Helper()
		exported, _, err := s.settingsGateway(ctx, src, "GET", "/v1/channel-settings/export", nil)
		var definitions map[string]map[string]any
		if err != nil || decodeMap(exported["temporary_definitions"], &definitions) != nil || len(definitions) != 2 {
			t.Fatal("expected both the imported and group route definitions", err, len(definitions))
		}
		for provider, definition := range definitions {
			if mustJSON(definition["exclude_endpoints"]) != `["/v1/messages"]` {
				t.Fatal("missing endpoint exclusion", provider)
			}
		}
	}
	checkExclusions()
	attach["revision"] = attached["revision"]
	attach["operation_id"] = "duplicate-attach"
	callPath("/site-channel", attach, 409)
	if len(createdCredentials) != 1 {
		t.Fatal("site credential was not reused")
	}
	checkModels(otherModels...)
	assigned := call(map[string]any{"revision": attached["revision"], "operation_id": "assign", "action": "assign", "id": keyID, "model": "m", "group": groups[0].ID}, 200)
	checkModels(append(slices.Clone(otherModels), "m")...)
	adminID := "key-" + tokenHash(admin)
	request := httptest.NewRequest(http.MethodPatch, "/v1/sources/"+src.ID+"/channel-routes", strings.NewReader(mustJSON(map[string]any{
		"api_key_id": adminID, "revision": assigned["revision"], "moves": []routeMove{{Provider: "first", Model: "m", Position: 1}},
	})))
	request.Header.Set("Content-Type", "application/json")
	request.AddCookie(&http.Cookie{Name: "uni_console_session", Value: session})
	writer := httptest.NewRecorder()
	s.Handler().ServeHTTP(writer, request)
	if writer.Code != 200 {
		t.Fatalf("edit assigned group: %d %s", writer.Code, writer.Body.String())
	}
	verifyOrder := func() map[string]any {
		t.Helper()
		view := call(nil, 200)
		var entries []targetRouteGroup
		if err := decodeMap(view["groups"], &entries); err != nil {
			t.Fatal(err)
		}
		for _, group := range entries {
			if group.ID == groups[0].ID && len(group.Channels) > 0 && group.Channels[0] == "first" {
				return view
			}
		}
		t.Fatal("effective group still ignores the saved first position")
		return nil
	}
	assigned = verifyOrder()
	paused := call(map[string]any{"revision": assigned["revision"], "operation_id": "pause-model", "action": "model_status", "id": keyID, "model": "m", "enabled": false}, 200)
	checkModels(otherModels...)
	verified := mustJSON(subResult{Model: "m", Availability: subProbe{Status: "success", Protocol: "gemini"}})
	if _, err := store.db.Exec(`INSERT INTO console_sub_models(account_id,group_id,model,state,result) VALUES($1,131,'m','done',$2)`, accountID, verified); err != nil {
		t.Fatal(err)
	}
	// Add an internal model with the same name as a paused public assignment.
	importSite("replace", paused["revision"], append(append([]string{}, modelNames[:99]...), "m"), 200)
	checkInternal(100)
	checkModels(slices.DeleteFunc(slices.Clone(otherModels), func(model string) bool { return model == modelNames[99] })...)
	current = call(nil, 200)
	disabled := call(map[string]any{"revision": current["revision"], "operation_id": "pause-key", "action": "key_status", "id": keyID, "enabled": false}, 200)
	if callPath(keySecretPath, nil, 200)["secret"] != token {
		t.Fatal("a paused but existing Key could not be copied")
	}
	importSite("replace", disabled["revision"], modelNames, 200)
	checkInternal(100)
	if _, status, _ := s.settingsGateway(ctx, caller, "GET", "/v1/models", nil); status != 403 {
		t.Fatal("paused Key could call public API", status)
	}
	current = call(nil, 200)
	enabled := call(map[string]any{"revision": current["revision"], "operation_id": "resume-key", "action": "key_status", "id": keyID, "enabled": true}, 200)
	call(map[string]any{"revision": enabled["revision"], "operation_id": "resume-model", "action": "model_status", "id": keyID, "model": "m", "enabled": true}, 200)
	stop()
	stop = start()
	checkModels(append(slices.Clone(otherModels), "m")...)
	checkInternal(100)
	restarted := verifyOrder()
	checkExclusions()
	if _, count := importedModelGroup(restarted); count != 101 {
		t.Fatalf("public model assignments not restored: %d", count)
	}
	if !strings.Contains(mustJSON(restarted["groups"]), "site-route-") {
		t.Fatal("site channel did not survive restart")
	}
	if restarted["cross_model_groups"] != true {
		t.Fatal("missing cross-model capability")
	}
	alias := call(map[string]any{"revision": restarted["revision"], "operation_id": "alias", "action": "assign", "id": keyID, "model": "public-alias", "group": groups[0].ID, "group_model": "m"}, 200)
	if alias["persistence_pending"] == true {
		t.Fatal("shared group not persisted")
	}
	stop()
	stop = start()
	checkModels(append(slices.Clone(otherModels), "m", "public-alias")...)
	restarted = verifyOrder()
	deleted := call(map[string]any{"revision": restarted["revision"], "operation_id": "delete", "action": "delete_key", "id": newKey["id"]}, 200)
	if deleted["persistence_pending"] == true {
		t.Fatal("revocation not persisted")
	}
	callPath(keySecretPath, nil, 404)
	stop()
	stop = start()
	if _, status, _ := s.settingsGateway(ctx, caller, "GET", "/v1/models", nil); status != 403 {
		t.Fatal("revoked key worked after restart", status)
	}
	checkInternal(100)
}
