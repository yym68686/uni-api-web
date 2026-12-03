package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fingerprintRequest(t *testing.T, s *Service, owner, method string, targets []fingerprintTarget) *httptest.ResponseRecorder {
	t.Helper()
	token, err := s.control.newSession(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, "/v1/model-fingerprints", strings.NewReader(mustJSON(map[string]any{"targets": targets})))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "uni_console_session", Value: token})
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	return w
}

func TestModelFingerprintListIncludesUnfinishedAndFailedJobs(t *testing.T) {
	s, a, src := bindingFixture(t, "https://site.example")
	ctx := context.Background()
	// These states legitimately have SQL NULL results. A single unfinished job
	// must not make the entire list, including completed results, unreadable.
	states := []string{"queued", "running", "error", "interrupted", "done"}
	for _, state := range states {
		target := fingerprintTarget{Source: src.ID, Provider: state, Model: "gpt-6-astra"}
		if err := enqueueFingerprint(ctx, s.control.db, target); err != nil {
			t.Fatal(err)
		}
		var result any
		if state == "done" {
			result = `{"status":"match","probability":1}`
		}
		if _, err := s.control.db.Exec(`UPDATE console_model_fingerprints SET state=$3,result=$4,deadline=now()+interval '30 seconds' WHERE scope=$1 AND model=$2`, target.scope(), target.Model, state, result); err != nil {
			t.Fatal(err)
		}
	}
	w := fingerprintRequest(t, s, a.Owner, "GET", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("mixed fingerprint list: HTTP %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		Data      []fingerprintRecord `json:"data"`
		Supported []string            `json:"supported_models"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Supported) != len(fingerprintModels) {
		t.Fatal("missing model capabilities", out.Supported)
	}
	for _, model := range out.Supported {
		if !fingerprintModel(model) {
			t.Fatal("unsupported capability", model)
		}
	}
	seen := map[string]bool{}
	for _, record := range out.Data {
		if record.Source != src.ID {
			continue
		}
		seen[record.State] = true
		if record.UpdatedAtMS <= 0 {
			t.Fatal("missing result recency", record)
		}
		if record.State == "done" {
			var result struct {
				Status      string  `json:"status"`
				Probability float64 `json:"probability"`
			}
			if err := json.Unmarshal(record.Result, &result); err != nil || result.Status != "match" || result.Probability != 1 {
				t.Fatalf("completed result missing: %s", record.Result)
			}
		} else if string(record.Result) != "null" {
			t.Fatalf("%s must return result:null, got %s", record.State, record.Result)
		}
	}
	if len(seen) != len(states) {
		t.Fatalf("missing states: %v", seen)
	}
}

func TestModelFingerprintQueueScopesLeasesCancelAndExpiry(t *testing.T) {
	s, a, src := bindingFixture(t, "https://site.example")
	key, _ := s.control.encrypt("test-secret")
	_, err := s.control.db.Exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,encrypted_key,active) VALUES($1,1,'one','openai',$2,true)`, a.ID, key)
	if err != nil {
		t.Fatal(err)
	}
	target := fingerprintTarget{Account: a.ID, Group: 1, Model: "gpt-6.1-sol"}
	for range 2 {
		w := fingerprintRequest(t, s, a.Owner, "POST", []fingerprintTarget{target})
		if w.Code != 202 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	var count int
	s.control.db.QueryRow(`SELECT count(*) FROM console_model_fingerprints WHERE account_id=$1`, a.ID).Scan(&count)
	if count != 1 {
		t.Fatal(count)
	}
	if w := fingerprintRequest(t, s, "other-user", "POST", []fingerprintTarget{target}); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	invalid := target
	invalid.Model = "gpt-5.5"
	if w := fingerprintRequest(t, s, a.Owner, "POST", []fingerprintTarget{invalid}); w.Code != 400 {
		t.Fatal(w.Code)
	}
	invalid = target
	invalid.Source = src.ID
	if w := fingerprintRequest(t, s, a.Owner, "POST", []fingerprintTarget{invalid}); w.Code != 400 {
		t.Fatal(w.Code)
	}
	claimed, run, err := s.claimFingerprint(context.Background())
	if err != nil || claimed.scope() != target.scope() {
		t.Fatal(claimed, err)
	}
	t.Cleanup(func() {
		s.control.db.Exec(`DELETE FROM console_fingerprint_site_leases`)
		s.control.db.Exec(`UPDATE console_fingerprint_worker SET deadline=NULL WHERE id=true`)
	})
	native := fingerprintTarget{Source: src.ID, Provider: "native", Model: "gpt-6-astra"}
	if err = s.saveConfiguredInventory(context.Background(), src, []configuredProvider{{Provider: "native", Base: "https://SITE.example:443/v1/responses", API: "test"}}); err != nil {
		t.Fatal(err)
	}
	if err = enqueueFingerprint(context.Background(), s.control.db, native); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.claimFingerprint(context.Background()); err == nil {
		t.Fatal("same-site channels ran concurrently")
	}
	if w := fingerprintRequest(t, s, a.Owner, "DELETE", []fingerprintTarget{target}); w.Code != 202 {
		t.Fatal(w.Code)
	}
	res, err := s.control.db.Exec(`UPDATE console_model_fingerprints SET state='done' WHERE scope=$1 AND model=$2 AND run_id=$3 AND state='running'`, target.scope(), target.Model, run)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n != 0 {
		t.Fatal("late result resurrected cancelled request")
	}
	if err = s.renewFingerprint(context.Background(), target, run); err == nil {
		t.Fatal("cancelled job renewed its lease")
	}
	if _, _, err = s.claimFingerprint(context.Background()); err == nil {
		t.Fatal("cancel released site before the running process stopped")
	}
	if err = s.finishFingerprint(context.Background(), target, run, "done", "", "", nil); err != nil {
		t.Fatal(err)
	}
	second, run2, err := s.claimFingerprint(context.Background())
	if err != nil || second.scope() != native.scope() {
		t.Fatal(second, err)
	}
	s.control.db.Exec(`UPDATE console_model_fingerprints SET deadline=now()-interval '1 second' WHERE scope=$1`, native.scope())
	s.control.db.Exec(`UPDATE console_fingerprint_site_leases SET deadline=now()-interval '1 second' WHERE run_id=$1`, run2)
	if _, _, err = s.claimFingerprint(context.Background()); err == nil {
		t.Fatal("expired paid request was replayed")
	}
	var state string
	s.control.db.QueryRow(`SELECT state FROM console_model_fingerprints WHERE scope=$1`, native.scope()).Scan(&state)
	if state != "interrupted" {
		t.Fatal(state)
	}
}
func TestModelFingerprintEndToEndTargetedThreeCallsAndIndependentQuality(t *testing.T) {
	contracts := map[string]string{
		"gpt-6-astra": "responses", "gpt-6.1-sol": "responses",
		"gemini-3.1-pro": "gemini", "gemini-3.8-flash": "gemini",
		"gemini-4-argon": "gemini", "gemini-4-carbon": "gemini", "deepseek-v4.1-flash-1017": "chat",
	}
	if len(contracts) != len(fingerprintModels) || len(fingerprintProtocols) != len(contracts) {
		t.Fatal("every supported model needs a tested wire contract")
	}
	for requested, protocol := range contracts {
		t.Run(requested, func(t *testing.T) {
			probePath, marker := "/v1/responses", ""
			switch protocol {
			case "gemini":
				probePath, marker = "/v1beta/models/"+requested+":streamGenerateContent", "gemini"
			case "chat":
				probePath, marker = "/v1/chat/completions", "chat"
			}
			raw, err := os.ReadFile("fingerprint/reference-fixture.json")
			if err != nil {
				t.Fatal(err)
			}
			var samples map[string][]struct {
				Text string `json:"text"`
			}
			json.Unmarshal(raw, &samples)
			var calls atomic.Int32
			var targeted atomic.Bool
			targeted.Store(true)
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if protocol == "gemini" && r.Method == "POST" {
					if r.Header.Get("x-goog-api-key") != "gateway-secret" || r.Header.Get("Authorization") != "" || r.URL.RawQuery != "alt=sse" {
						t.Error("wrong native Gemini auth/query")
					}
				} else if r.Header.Get("Authorization") != "Bearer gateway-secret" {
					t.Error("wrong credential")
				}
				switch r.URL.Path {
				case "/v1/observability/runtime":
					caps := map[string]any{"targeted_responses": targeted.Load() || protocol != "responses", "targeted_unconfigured_models": true}
					if targeted.Load() {
						caps["targeted_fingerprint_protocols"] = []string{"gemini", "chat"}
					}
					writeJSON(w, 200, map[string]any{"capabilities": caps})
				case "/v1/channel-settings/providers":
					writeJSON(w, 200, map[string]any{"providers": []configuredProvider{{Provider: "native", Base: "https://upstream.example/v1/responses", API: "upstream-secret"}}})
				case probePath:
					if r.Header.Get("X-Uni-API-Provider") != "native" || r.Header.Get("X-Uni-API-Fingerprint-Protocol") != marker || r.Header.Get("X-Uni-API-Probe-Unconfigured-Model") != "true" {
						t.Error("non-targeted call")
					}
					var body map[string]any
					json.NewDecoder(r.Body).Decode(&body)
					if protocol != "gemini" && (body["model"] != requested || body["stream"] != true) {
						t.Error("incorrect parameters", body["model"])
					}
					n := calls.Add(1)
					text := samples[fingerprintModels[requested].ClassID][(n-1)%3].Text
					w.Header().Set("Content-Type", "text/event-stream")
					switch protocol {
					case "gemini":
						cfg, _ := body["generationConfig"].(map[string]any)
						want := "null"
						if requested == "gemini-4-argon" || requested == "gemini-4-carbon" {
							want = `{"thinkingLevel":"low"}`
						}
						if body["contents"] == nil || body["model"] != nil || body["reasoning"] != nil || body["reasoning_effort"] != nil || mustJSON(cfg["thinkingConfig"]) != want {
							t.Error("wrong native Gemini sampling contract")
						}
						subNativeSSE(w, requested, text)
						return
					case "chat":
						if body["messages"] == nil || body["reasoning_effort"] != "low" || body["reasoning"] != nil {
							t.Error("wrong Chat sampling contract")
						}
						fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", mustJSON(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]string{"content": text}, "finish_reason": "stop"}}}))
						return
					default:
						if body["input"] == nil || mustJSON(body["reasoning"]) != `{"effort":"low"}` || body["reasoning_effort"] != nil {
							t.Error("wrong Responses sampling contract")
						}
					}
					fmt.Fprintf(w, "data: %s\n\n", mustJSON(map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": text}}}}}}))
				default:
					t.Error("unexpected endpoint", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer gateway.Close()
			s, a, src := bindingFixture(t, "https://site.example")
			src.Base = gateway.URL
			s.control.saveSource(context.Background(), src, false)
			target := fingerprintTarget{Source: src.ID, Provider: "native", Model: requested}
			if w := fingerprintRequest(t, s, a.Owner, "POST", []fingerprintTarget{target}); w.Code != 202 {
				t.Fatal(w.Code, w.Body.String())
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if !s.fingerprintOne(ctx) {
				t.Fatal("no job")
			}
			if calls.Load() != 3 {
				t.Fatal("expected exactly three calls", calls.Load())
			}
			w := fingerprintRequest(t, s, a.Owner, "GET", nil)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			var out struct {
				Data []fingerprintRecord `json:"data"`
			}
			json.Unmarshal(w.Body.Bytes(), &out)
			var saved *fingerprintRecord
			for i := range out.Data {
				if out.Data[i].Source == src.ID {
					saved = &out.Data[i]
				}
			}
			if saved == nil || saved.State != "done" || !strings.Contains(string(saved.Result), `"status":"match"`) || saved.Revision == "" {
				t.Fatalf("bad result %+v", saved)
			}
			if strings.Contains(w.Body.String(), "secret") {
				t.Fatal("credential leaked")
			}
			var n int
			s.control.db.QueryRow(`SELECT count(*) FROM console_channel_checks WHERE source_id=$1`, src.ID).Scan(&n)
			if n != 0 {
				t.Fatal("fingerprint polluted legacy quality")
			}
			targeted.Store(false)
			_, err = s.prepareFingerprint(ctx, target)
			if err == nil || calls.Load() != 3 {
				t.Fatal("capability preflight did not fence paid request", err)
			}
		})
	}
}
func TestModelFingerprintSiteResultInvalidatesAfterKeyRotation(t *testing.T) {
	s, a, _ := bindingFixture(t, "https://site.example")
	encrypted, _ := s.control.encrypt("key-one")
	s.control.db.Exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,encrypted_key,active) VALUES($1,1,'group','openai',$2,true)`, a.ID, encrypted)
	target := fingerprintTarget{Account: a.ID, Group: 1, Model: checkModel}
	if err := enqueueFingerprint(context.Background(), s.control.db, target); err != nil {
		t.Fatal(err)
	}
	s.control.db.Exec(`UPDATE console_model_fingerprints SET state='done',revision=$2,result='{"status":"match","probability":1}' WHERE scope=$1`, target.scope(), tokenHash(a.Base+"\n"+encrypted))
	read := func(owner string) []fingerprintRecord {
		w := fingerprintRequest(t, s, owner, "GET", nil)
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		var out struct {
			Data []fingerprintRecord `json:"data"`
		}
		json.Unmarshal(w.Body.Bytes(), &out)
		var records []fingerprintRecord
		for _, r := range out.Data {
			if r.Account == a.ID {
				records = append(records, r)
			}
		}
		return records
	}
	if len(read(a.Owner)) != 1 || len(read("other-owner")) != 0 {
		t.Fatal("scope isolation")
	}
	if _, err := s.control.db.Exec(`UPDATE console_model_fingerprints SET sample_state=jsonb_build_object('channel_key',$2::text) WHERE scope=$1`, target.scope(), tokenHash(a.Base+"\nkey-one")); err != nil {
		t.Fatal(err)
	}
	reencrypted, _ := s.control.encrypt("key-one")
	if _, err := s.control.db.Exec(`UPDATE console_sub_targets SET encrypted_key=$2 WHERE account_id=$1`, a.ID, reencrypted); err != nil {
		t.Fatal(err)
	}
	if len(read(a.Owner)) != 1 {
		t.Fatal("re-encrypting the same credential hid the completed verdict")
	}
	reused, err := s.control.reuseSiteCredential(reencrypted, "key-one")
	if err != nil || reused != reencrypted {
		t.Fatal("an unchanged credential should retain its ciphertext")
	}
	rotated, _ := s.control.encrypt("key-two")
	s.control.db.Exec(`UPDATE console_sub_targets SET encrypted_key=$2 WHERE account_id=$1`, a.ID, rotated)
	if len(read(a.Owner)) != 0 {
		t.Fatal("stale evidence survived credential change")
	}
}

func TestModelFingerprintFailedRetryKeepsLastCompletedVerdict(t *testing.T) {
	s, a, _ := bindingFixture(t, "https://site.example")
	cleanFingerprintLeases(t, s)
	ctx := context.Background()
	encrypted, _ := s.control.encrypt("key-one")
	if _, err := s.control.db.Exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,encrypted_key,active) VALUES($1,1,'group','openai',$2,true)`, a.ID, encrypted); err != nil {
		t.Fatal(err)
	}
	target := fingerprintTarget{Account: a.ID, Group: 1, Model: checkModel}
	revision := tokenHash(a.Base + "\n" + encrypted)
	result := `{"status":"mismatch","probability":0.12,"used_outputs":3}`
	if _, err := s.control.db.Exec(`INSERT INTO console_model_fingerprints(scope,model,account_id,group_id,state,revision,result) VALUES($1,$2,$3,1,'done',$4,$5)`, target.scope(), target.Model, a.ID, revision, result); err != nil {
		t.Fatal(err)
	}
	check := func(state, want string) {
		t.Helper()
		records, err := s.control.readScopedManagementFingerprintsFrom(ctx, s.control.db, a.Owner, target)
		if err != nil || len(records) != 1 || records[0].State != state {
			t.Fatalf("could not read %s attempt: %+v %v", state, records, err)
		}
		var previous struct{ Status string }
		_ = json.Unmarshal(records[0].PreviousResult, &previous)
		if previous.Status != want {
			t.Fatalf("wanted previous status %q, got %s", want, records[0].PreviousResult)
		}
	}
	for _, runState := range []string{"error", "done"} {
		if err := enqueueFingerprint(ctx, s.control.db, target); err != nil {
			t.Fatal(err)
		}
		check("queued", "mismatch")
		claimed, run, err := s.claimFingerprint(ctx)
		if err != nil || claimed != target {
			t.Fatal("could not claim retry", claimed, err)
		}
		var failedResult json.RawMessage
		if runState == "done" {
			failedResult = json.RawMessage(`{"status":"error","used_outputs":0}`)
		}
		if err = s.finishFingerprint(ctx, target, run, runState, "upstream timeout", revision, failedResult); err != nil {
			t.Fatal(err)
		}
		check(runState, "mismatch")
	}
	rotated, _ := s.control.encrypt("key-two")
	if _, err := s.control.db.Exec(`UPDATE console_sub_targets SET encrypted_key=$2 WHERE account_id=$1`, a.ID, rotated); err != nil {
		t.Fatal(err)
	}
	rows, err := s.control.readScopedManagementFingerprintsFrom(ctx, s.control.db, a.Owner, target)
	if err != nil || len(rows) > 0 && rows[0].PreviousResult != nil {
		t.Fatalf("prior verdict leaked across key rotation: %+v %v", rows, err)
	}
}

func TestModelFingerprintAutomaticBatchOnlySupportedAvailableModels(t *testing.T) {
	var failDeepSeek atomic.Bool
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1beta/models/") {
			subNativeSSE(w, subFixtureProbeModel(r), "test")
			return
		}
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Model string `json:"model"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if body.Model == "deepseek-v4.1-flash-1017" && failDeepSeek.Load() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "offline fixture"})
			return
		}
		subSSE(w, "21", body.Model)
	}))
	defer gateway.Close()
	previous := subHTTP
	subHTTP = gateway.Client()
	defer func() { subHTTP = previous }()
	s, a, _ := bindingFixture(t, gateway.URL)
	key, _ := s.control.encrypt("local-test-key")
	_, err := s.control.db.Exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,encrypted_key,active,state) VALUES($1,1,'group','openai',$2,true,'queued')`, a.ID, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{checkModel, "gpt-6.1-sol", "gpt-5.5", "gemini-3.1-pro", "gemini-3.8-flash", "gemini-4-argon", "gemini-4-carbon", "deepseek-v4.1-flash-1017"} {
		if _, err = s.control.db.Exec(`INSERT INTO console_sub_models(account_id,group_id,model,state) VALUES($1,1,$2,'queued')`, a.ID, model); err != nil {
			t.Fatal(err)
		}
	}
	s.control.db.Exec(`UPDATE console_sub_accounts SET job_id='batch',state='running' WHERE id=$1`, a.ID)
	if err = s.subTestTargets(context.Background(), a.ID, gateway.URL, "batch", false); err != nil {
		t.Fatal(err)
	}
	var n int
	s.control.db.QueryRow(`SELECT count(*) FROM console_model_fingerprints WHERE account_id=$1 AND state='queued'`, a.ID).Scan(&n)
	if n != 7 {
		t.Fatal("batch should queue exactly seven supported fingerprints", n)
	}
	if w := fingerprintRequest(t, s, a.Owner, "GET", nil); w.Code != http.StatusOK {
		t.Fatalf("batch-queued fingerprints unreadable: HTTP %d: %s", w.Code, w.Body.String())
	}
	// A failed availability recheck must not enqueue new paid identity work.
	s.control.db.Exec(`UPDATE console_model_fingerprints SET state='done' WHERE account_id=$1`, a.ID)
	s.control.db.Exec(`UPDATE console_sub_models SET state='queued' WHERE account_id=$1 AND model='deepseek-v4.1-flash-1017'`, a.ID)
	s.control.db.Exec(`UPDATE console_sub_accounts SET job_id='failed-availability' WHERE id=$1`, a.ID)
	failDeepSeek.Store(true)
	if err = s.subTestTargets(context.Background(), a.ID, gateway.URL, "failed-availability", false); err != nil {
		t.Fatal(err)
	}
	if err = s.control.db.QueryRow(`SELECT count(*) FROM console_model_fingerprints WHERE account_id=$1 AND state='queued'`, a.ID).Scan(&n); err != nil || n != 0 {
		t.Fatal("failed availability started a fingerprint", n, err)
	}
	// Standalone quality detection must never enqueue a new identity probe.
	s.control.db.Exec(`UPDATE console_model_fingerprints SET state='done' WHERE account_id=$1`, a.ID)
	s.control.db.Exec(`UPDATE console_sub_models SET state='queued' WHERE account_id=$1 AND model=$2`, a.ID, checkModel)
	s.control.db.Exec(`UPDATE console_sub_accounts SET job_id='quality-only' WHERE id=$1`, a.ID)
	if err = s.subTestTargets(context.Background(), a.ID, gateway.URL, "quality-only", true); err != nil {
		t.Fatal(err)
	}
	s.control.db.QueryRow(`SELECT count(*) FROM console_model_fingerprints WHERE account_id=$1 AND state='queued'`, a.ID).Scan(&n)
	if n != 0 {
		t.Fatal("quality probe started a fingerprint", n)
	}
}
