package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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
			data = []subRemoteGroup{{ID: 131, Name: "gemini", Platform: "openai"}}
		case "/api/v1/keys":
			if r.Method == http.MethodGet {
				data = map[string]any{"items": []any{}, "pages": 1}
			} else {
				createdCredentials <- struct{}{}
				data = subRemoteKey{ID: 99, Name: subRouteKeyName(accountID, 131), GroupID: 131, Key: "local-upstream-business-key", Status: "active"}
			}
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
	verified := mustJSON(subResult{Model: "gemini-4-hydrogen", Availability: subProbe{Status: "success", Protocol: "gemini"}})
	if _, err := store.db.Exec(`INSERT INTO console_sub_models(account_id,group_id,model,state,result) VALUES($1,131,'gemini-4-hydrogen','done',$2)`, accountID, verified); err != nil {
		t.Fatal(err)
	}
	legacy := httptest.NewRequest(http.MethodPost, "/v1/sub2api/channels", strings.NewReader(mustJSON(map[string]any{
		"account_id": accountID, "group_id": 131, "source_id": src.ID, "api_key_id": newKey["id"],
		"revision": created["revision"], "position": 1, "models": []string{"gemini-4-hydrogen"},
	})))
	legacy.Header.Set("Content-Type", "application/json")
	legacy.AddCookie(&http.Cookie{Name: "uni_console_session", Value: session})
	legacyResult := httptest.NewRecorder()
	s.Handler().ServeHTTP(legacyResult, legacy)
	if legacyResult.Code != http.StatusConflict || !strings.Contains(legacyResult.Body.String(), "routing_group_required") {
		t.Fatalf("legacy import did not direct the new Key to groups: %d %s", legacyResult.Code, legacyResult.Body.String())
	}
	attach := map[string]any{"revision": created["revision"], "operation_id": "attach", "action": "site_channel", "id": groups[0].ID, "model": "m", "account_id": accountID, "site_group_id": 131, "upstream_model": "gemini-4-hydrogen", "calling_key_id": newKey["id"]}
	callPath("/site-channel", attach, 409)
	if len(createdCredentials) != 0 {
		t.Fatal("a rejected import created a site credential")
	}
	assigned := call(map[string]any{"revision": created["revision"], "operation_id": "assign", "action": "assign", "id": newKey["id"], "model": "m", "group": groups[0].ID}, 200)
	if assigned["persistence_pending"] == true {
		t.Fatal("assignment not persisted")
	}
	attach["revision"] = assigned["revision"]
	attached := callPath("/site-channel", attach, 200)
	if attached["persistence_pending"] == true || !strings.Contains(mustJSON(attached["groups"]), "site-route-") {
		t.Fatal("site channel was not durably added to the authorized group")
	}
	attach["revision"] = attached["revision"]
	attach["operation_id"] = "duplicate-attach"
	callPath("/site-channel", attach, 409)
	if len(createdCredentials) != 1 {
		t.Fatal("site credential was not reused")
	}
	stop()
	stop = start()
	caller := src
	caller.Key = token
	models, _, err := s.settingsGateway(ctx, caller, "GET", "/v1/models", nil)
	if err != nil || !strings.Contains(mustJSON(models["data"]), `"id":"m"`) {
		t.Fatal("caller route did not survive restart", err)
	}
	restarted := call(nil, 200)
	if !strings.Contains(mustJSON(restarted["groups"]), "site-route-") {
		t.Fatal("site channel did not survive restart")
	}
	deleted := call(map[string]any{"revision": restarted["revision"], "operation_id": "delete", "action": "delete_key", "id": newKey["id"]}, 200)
	if deleted["persistence_pending"] == true {
		t.Fatal("revocation not persisted")
	}
	stop()
	stop = start()
	if _, status, _ := s.settingsGateway(ctx, caller, "GET", "/v1/models", nil); status != 403 {
		t.Fatal("revoked key worked after restart", status)
	}
}
