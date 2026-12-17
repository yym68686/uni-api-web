package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const rotationOriginal = "origin-fixture-key"
const rotationSite = "https://panel.example"
const rotationBundle = `{"schema":1,"base":{"api_keys":[{"api":"unrelated-caller"}],"providers":[{"provider":"chat","base_url":"https://panel.example/v1/chat/completions","api":["independent-key","origin-fixture-key"],"model":["standard"]}]},"controls":{"version":2,"temporary_channels":[{"provider":"messages","api_key":"origin-fixture-key","base_url":"https://panel.example/v1/messages","api_key_id":"test","models":["standard"]}],"channel_settings":{"chat":{"set":{"/api":["independent-key","origin-fixture-key"]}}}}}`

func TestUpstreamRotationBindsEachSlotAndRejectsAmbiguity(t *testing.T) {
	providers := []configuredProvider{
		{Provider: "chat", Base: rotationSite + "/v1/chat/completions", API: []any{"independent-key", rotationOriginal}, ServiceTierRouting: map[string]string{"fast": "unconfigured"}},
		{Provider: "messages", Base: rotationSite + "/v1/messages", API: rotationOriginal, Temporary: true},
	}
	p := upstreamReferences(providers, "chat", 1)
	if p.Reason != "" || p.Previous != tokenHash(rotationOriginal) || len(p.Providers) != 2 || p.Providers["chat"] != 1 || p.Providers["messages"] != 0 {
		t.Fatal("incomplete preview", p.Reason)
	}
	providers[0].ServiceTierRouting["fast"] = "enabled"
	if upstreamReferences(providers, "chat", 1).Reason != "tier_evidence" {
		t.Fatal("inherited stale service tier")
	}
	providers[0].ServiceTierRouting = nil
	providers[1].Base = "https://other.example/v1"
	if upstreamReferences(providers, "chat", 1).Reason != "multiple_sites" {
		t.Fatal("cross-site alias accepted")
	}
	providers[1].Base = rotationSite
	providers[1].API = []any{rotationOriginal, rotationOriginal}
	if upstreamReferences(providers, "chat", 1).Reason != "duplicate_slot" {
		t.Fatal("repeated slot accepted")
	}
	data, n, err := visitUpstreamSecrets([]byte(rotationBundle), &p, func(k string) (string, error) {
		if k == rotationOriginal {
			return "candidate-fixture-key", nil
		}
		return "", nil
	})
	if err != nil || n != 3 || strings.Contains(string(data), rotationOriginal) || strings.Count(string(data), "independent-key") != 2 || !strings.Contains(string(data), "unrelated-caller") {
		t.Fatal("bundle did not preserve unrelated references", n, err)
	}
	if rejectRetiredUpstreamBundle([]byte(rotationBundle), []string{p.Previous}) == nil {
		t.Fatal("retired credential restored from an old snapshot")
	}
}

type upstreamFixture struct {
	t                                          *testing.T
	s                                          *Service
	owner, source                              string
	seq                                        int64
	mu                                         sync.Mutex
	old, newKey, name                          string
	creates, disables                          int
	disabled, dropCreate, dropDisable, limited bool
}

func newUpstreamFixture(t *testing.T) *upstreamFixture {
	t.Helper()
	store, err := newControlStore(isolatedControlTestDSN(t), strings.Repeat("t", 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	f := &upstreamFixture{t: t, old: rotationOriginal, owner: "operator", source: "source"}
	f.s = &Service{control: store, cfg: Config{AdminUsername: f.owner}, engine: postgresTestEngine(t)}
	ctx := context.Background()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/channel-settings/providers" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, 200, map[string]any{"providers": []any{
			map[string]any{"provider": "chat", "api": []any{"independent-key", rotationOriginal}, "base_url": rotationSite + "/v1/chat/completions", "service_tier_routing": map[string]string{"fast": "unconfigured"}},
			map[string]any{"provider": "messages", "api": rotationOriginal, "base_url": rotationSite + "/v1/messages", "temporary": true},
		}})
	}))
	t.Cleanup(gateway.Close)
	src := controlSource{sourceView: sourceView{ID: f.source, Name: "synthetic", Base: gateway.URL}, Key: "fixture-owner"}
	t.Setenv("ROTATION_STRICT_ROLES", "false")
	if _, err = store.saveSource(ctx, src, false); err != nil {
		t.Fatal(err)
	}
	published, err := store.saveManagedConfig(ctx, f.source, managedAction{Action: "draft", Bundle: json.RawMessage(rotationBundle)})
	if err != nil {
		t.Fatal(err)
	}
	for _, act := range []string{"publish", "promote"} {
		if _, err = store.saveManagedConfig(ctx, f.source, managedAction{Action: act, Draft: published.Revision}); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ROTATION_SOURCE_ID", src.ID)
	t.Setenv("ROTATION_GATEWAY_BASE", gateway.URL)
	t.Setenv("ROTATION_GATEWAY_REPLICAS", "2")
	t.Setenv("ROTATION_STRICT_ROLES", "true")
	rotationTestTokens(t)
	auth, _ := store.encrypt(`{"access_token":"fixture-control"}`)
	secret, _ := store.encrypt(f.old)
	if _, err = store.db.Exec(`INSERT INTO console_sub_accounts(id,owner,name,base,email,encrypted_auth) VALUES('account',$1,'test',$2,'test@example.org',$3)`, f.owner, rotationSite, auth); err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.Exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,remote_key_id,encrypted_key,routing_key_id,encrypted_routing_key)
 VALUES('account',7,'team','openai',42,$1,42,$1)`, secret); err != nil {
		t.Fatal(err)
	}
	site := httptest.NewServer(http.HandlerFunc(f.panel))
	t.Cleanup(site.Close)
	u, _ := url.Parse(site.URL)
	previous := subHTTP
	subHTTP = &http.Client{Transport: subTestTransport{u, http.DefaultTransport}}
	t.Cleanup(func() { subHTTP = previous })
	f.reports(upstreamRotation{Revision: published.Revision}, 0)
	return f
}

func (f *upstreamFixture) panel(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := func(id int) map[string]any {
		value, name, state := f.old, "prior", "active"
		if id == 43 {
			value, name = f.newKey, f.name
		} else if f.disabled {
			state = "inactive"
		}
		limit := 0
		if f.limited {
			limit = 12
		}
		return map[string]any{"id": id, "key": value, "user_id": 5, "group_id": 7, "name": name, "status": state, "quota": limit, "last_used_at": nil, "current_concurrency": 0, "expires_at": nil, "ip_whitelist": []string{"192.0.2.0/28"}, "ip_blacklist": []string{}, "rate_limit_5h": 0, "rate_limit_1d": 0, "rate_limit_7d": 0}
	}
	var data any
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/auth/me":
		data = map[string]any{"id": 5, "balance": 23}
	case "GET /api/v1/groups/available":
		data = []any{map[string]any{"id": 7, "status": "active", "platform": "openai", "rate_multiplier": 1}}
	case "GET /api/v1/keys/42":
		data = key(42)
	case "GET /api/v1/keys/43":
		data = key(43)
	case "POST /api/v1/keys":
		f.creates++
		var request struct {
			Name   string   `json:"name"`
			Custom string   `json:"custom_key"`
			Allow  []string `json:"ip_whitelist"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil || request.Custom == "" || r.Header.Get("Idempotency-Key") == "" || len(request.Allow) != 1 || request.Allow[0] != "192.0.2.0/28" {
			f.t.Error("creation intent lost policy")
			w.WriteHeader(400)
			return
		}
		f.newKey, f.name = request.Custom, request.Name
		if f.dropCreate {
			w.WriteHeader(504)
			return
		}
		data = key(43)
	case "GET /api/v1/keys":
		data = map[string]any{"items": []any{key(43)}, "total": 1}
	case "PUT /api/v1/keys/42":
		var request map[string]any
		if json.NewDecoder(r.Body).Decode(&request) != nil || request["status"] != "inactive" || len(request) != 1 {
			f.t.Error("not a status-only write")
		}
		f.disables++
		f.disabled = true
		if f.dropDisable {
			w.WriteHeader(504)
			return
		}
		data = key(42)
	default:
		f.t.Errorf("unexpected site operation %s %s", r.Method, r.URL.Path)
		w.WriteHeader(404)
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "data": data})
}

func (f *upstreamFixture) reports(j upstreamRotation, draining int64) {
	f.t.Helper()
	for _, boot := range []string{"first", "second"} {
		f.seq++
		report := &upstreamReport{Protocol: 1, Generation: j.Generation, Seq: f.seq, Sample: time.Now().UnixMilli(), Check: "idle"}
		if j.deliversCandidate() {
			report.Operation, report.Weight, report.Check = j.ID, j.Weight, "ready"
		}
		if boot == "second" {
			report.Draining = draining
		}
		r := gatewayReceipt{Protocol: 1, Boot: boot, Instance: boot, Applied: j.Revision, Upstream: report}
		raw, _ := json.Marshal(r)
		if err := f.s.control.recordGateway(context.Background(), controlSource{sourceView: sourceView{ID: f.source}}, base64.RawURLEncoding.EncodeToString(raw)); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *upstreamFixture) evidence(hash string, n int, at time.Time) {
	f.t.Helper()
	var events []Fact
	for i := 0; i < n; i++ {
		id := randomID()
		b := attributedFact(id, "non-secret-caller", at)
		b.UpstreamKeyHash = hash
		b.UpstreamBase = rotationSite
		b.StartedMS = at.Add(-time.Second).UnixMilli()
		b.Provider = "chat"
		b.Status = 200
		if i%2 != 0 {
			b.Provider = "messages"
			b.Endpoint = "/v1/messages"
		}
		a := b
		a.Kind, a.EventID, a.Outcome = "attempt", id+"-end", "success"
		a.UpstreamKeyHash, a.UpstreamBase, a.BillingRequestIDs = "", "", nil
		events = append(events, b, a)
	}
	if err := f.s.engine.Import(context.Background(), randomID(), "v1", events); err != nil {
		f.t.Fatal(err)
	}
}
func (f *upstreamFixture) start() upstreamRotation {
	f.t.Helper()
	ctx := context.Background()
	f.evidence(tokenHash(f.old), 2, time.Now().Add(-2*time.Minute))
	preview, err := f.s.previewUpstream(ctx, f.owner, f.source, "chat", 1)
	if err != nil || preview.Reason != "" || !preview.Managed || !preview.Shared {
		f.t.Fatalf("preview blocked %s %v", preview.Reason, err)
	}
	j, err := f.s.startUpstream(ctx, preview, upstreamCommand{Operation: randomID(), Confirmed: true, Exclusive: true, Revision: preview.Revision, Binding: preview.binding()})
	if err != nil {
		f.t.Fatal(err)
	}
	return j
}
func (f *upstreamFixture) read(id string) upstreamRotation {
	f.t.Helper()
	j, _, e := f.s.readUpstream(context.Background(), f.owner, f.source, id)
	if e != nil {
		f.t.Fatal(e)
	}
	return j
}
func (f *upstreamFixture) step(j upstreamRotation, want string) upstreamRotation {
	f.t.Helper()
	if e := f.s.stepUpstream(context.Background(), f.source, j.ID); e != nil {
		f.t.Fatalf("step %s: %v", j.Stage, e)
	}
	next := f.read(j.ID)
	if next.Stage != want {
		f.t.Fatalf("wanted %s got %s (%s) completed %d", want, next.Stage, next.Reason, next.Samples.Completed)
	}
	return next
}
func (f *upstreamFixture) elapsed(j upstreamRotation, age time.Duration) upstreamRotation {
	f.t.Helper()
	field := "Since"
	if j.QuietSince > 0 {
		field = "QuietSince"
	}
	if _, e := f.s.control.db.Exec(`UPDATE console_upstream_rotations SET task=jsonb_set(task,$2::text[],to_jsonb($3::bigint)) WHERE operation_id=$1`, j.ID, []string{field}, time.Now().Add(-age).UnixMilli()); e != nil {
		f.t.Fatal(e)
	}
	return f.read(j.ID)
}

func TestUpstreamRotationSharedReferenceLifecycle(t *testing.T) {
	f := newUpstreamFixture(t)
	ctx := context.Background()
	f.dropCreate, f.dropDisable = true, true
	src, err := f.s.control.source(ctx, f.source)
	if err != nil {
		t.Fatal(err)
	}
	channels, err := effectiveProviders(ctx, src, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.s.saveConfiguredInventory(ctx, src, channels); err != nil {
		t.Fatal(err)
	}
	j := f.start()
	if err := f.s.stepUpstream(ctx, j.Source, j.ID); err == nil {
		t.Fatal("ambiguous creation reported success")
	}
	j = f.read(j.ID)
	if j.Stage != "creating" {
		t.Fatal("create intent was not durable")
	}
	j = f.step(j, "preloading")
	if f.creates != 1 {
		t.Fatal("duplicate create after lost response")
	}
	if _, err := f.s.control.saveManagedConfig(ctx, j.Source, managedAction{Action: "commit", Expected: j.Revision, Bundle: json.RawMessage(rotationBundle)}); !errors.Is(err, errUpstreamConflict) {
		t.Fatal("configuration changed during preflight", err)
	}
	j = f.step(j, "preloading")
	if j.Reason != "waiting_gateways" {
		t.Fatal("moved on without gateway acknowledgements", j.Reason)
	}
	f.reports(j, 0)
	j = f.step(j, "canary")
	f.reports(j, 0)
	j = f.elapsed(j, 6*time.Minute)
	j = f.step(j, "canary")
	if j.Reason != "samples" {
		t.Fatal("no candidate traffic did not block", j.Reason)
	}
	f.evidence(j.Candidate, 10, time.Now().Add(-time.Minute))
	j = f.step(j, "expanding")
	f.reports(j, 0)
	j = f.elapsed(j, 11*time.Minute)
	f.evidence(j.Candidate, 50, time.Now().Add(-time.Minute))
	if _, e := f.s.control.db.Exec("UPDATE console_sub_accounts SET state='running',job_id='probe'"); e != nil {
		t.Fatal(e)
	}
	if err := f.s.stepUpstream(ctx, j.Source, j.ID); !errors.Is(err, errControlsBusy) {
		t.Fatal("cutover during shared probe", err)
	}
	if _, e := f.s.control.db.Exec("UPDATE console_sub_accounts SET state='idle',job_id=''"); e != nil {
		t.Fatal(e)
	}
	j = f.step(j, "draining")
	if j.Revision == j.OriginalRevision {
		t.Fatal("production bundle did not advance")
	}
	var same bool
	if err := f.s.control.db.QueryRow("SELECT routing_key_id=43 AND remote_key_id=43 AND encrypted_key=encrypted_routing_key FROM console_sub_targets").Scan(&same); err != nil || !same {
		t.Fatal("inconsistent probe/route cutover", err)
	}
	f.reports(j, 1)
	j = f.elapsed(j, 16*time.Minute)
	j = f.step(j, "draining")
	if j.Reason != "draining" || j.Sealed {
		t.Fatal("late stream was ignored")
	}
	f.reports(j, 0)
	j = f.step(j, "draining")
	if j.Reason != "quiet" || j.QuietSince == 0 {
		t.Fatal("quiet window not started", j.Reason)
	}
	j = f.elapsed(j, 3*time.Minute)
	j = f.step(j, "cleaning")
	if !j.Sealed || f.disables != 0 {
		t.Fatal("remote write before irreversible fence was confirmed")
	}
	if err := f.s.cancelUpstream(ctx, j, ""); !errors.Is(err, errUpstreamConflict) {
		t.Fatal("rollback accepted after seal")
	}
	j = f.step(j, "cleaning")
	if f.disables != 0 {
		t.Fatal("no receipt for retirement generation")
	}
	f.reports(j, 0)
	j = f.step(j, "revoking")
	if f.disables != 1 {
		t.Fatal("expected a single disable")
	}
	f.reports(j, 0)
	j = f.step(j, "complete")
	if f.disables != 1 {
		t.Fatal("duplicate disable after lost response")
	}
	shared, err := f.s.rotatedProbeKeys(ctx, j.Account, j.Site)
	if err != nil || shared[j.Group].id != j.CandidateID {
		t.Fatal("sync lost rotated probe identity", err)
	}
	call := func(method, path string, body, out any, op string) error {
		if method != "GET" || path != "/api/v1/keys/43" || body != nil {
			t.Fatal("unexpected mutation during sync")
		}
		return f.s.subUsageGET(ctx, j.Account, j.Site, path, out)
	}
	probe, err := shared[j.Group].read(call, j.Group)
	if err != nil || probe.ID != j.CandidateID || probe.Key != f.newKey {
		t.Fatal("sync selected an unrelated original", err)
	}
	if _, err = shared[j.Group].read(call, j.Group+1); err == nil {
		t.Fatal("adopted wrong group")
	}
	if _, err := f.s.control.saveManagedConfig(ctx, j.Source, managedAction{Action: "commit", Expected: j.Revision, Bundle: json.RawMessage(rotationBundle)}); !errors.Is(err, errUpstreamConflict) {
		t.Fatal("restored old version", err)
	}
	var clean bool
	if err := f.s.control.db.QueryRow(`SELECT encrypted_candidate='' AND finished FROM console_upstream_rotations WHERE operation_id=$1`, j.ID).Scan(&clean); err != nil || !clean {
		t.Fatal("online material retained", err)
	}
	var count int
	if err := f.s.control.db.QueryRow("SELECT count(DISTINCT remote_key_id) FROM console_upstream_history WHERE account_id='account'").Scan(&count); err != nil || count != 2 {
		t.Fatal("lost billing ownership", err)
	}
	out := httptest.NewRecorder()
	f.s.upstreamStatus(ctx, out, j.Owner, j.Source, j.ID)
	if out.Code != 200 || strings.Contains(out.Body.String(), j.Previous) || strings.Contains(out.Body.String(), j.Candidate) || strings.Contains(out.Body.String(), f.newKey) {
		t.Fatal("disclosed credential information or missing status", out.Code)
	}
}

func TestUpstreamRotationEligibilityAndProof(t *testing.T) {
	f := newUpstreamFixture(t)
	f.limited = true
	p, err := f.s.previewUpstream(context.Background(), f.owner, f.source, "chat", 1)
	if err != nil || p.Reason != "policy_unsupported" || p.Managed {
		t.Fatal("cloned finite allocation", err, p.Reason)
	}
	if f.creates != 0 {
		t.Fatal("preview wrote to upstream")
	}
	now := time.Now().UnixMilli()
	j := upstreamRotation{Providers: map[string]int{"chat": 0}, Weight: 10, Since: now - 1000000, Baseline: upstreamSamples{Completed: 8, Routes: []string{"chat\n/v1/chat/completions\nm"}}}
	j.Samples = upstreamSamples{Completed: 80, Routes: []string{"chat\n/v1/messages\nm"}}
	if j.sampleBlock(now) != "missing_route" {
		t.Fatal("another endpoint counted as success")
	}
	j.Samples.Rejected = 1
	if j.sampleBlock(now) != "rejected" {
		t.Fatal("candidate rejection ignored")
	}
	r := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	f.s.upstreamAdmin(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatal(fmt.Sprintf("unauthorized response %d", w.Code))
	}
}

func TestUpstreamRotationNewAPIIdentityAndPermissions(t *testing.T) {
	s, account, owner := newAPITestService(t)
	ctx := context.Background()
	group, err := s.newAPIGroupID(ctx, account, "business")
	if err != nil {
		t.Fatal(err)
	}
	j := upstreamRotation{Nonce: randomID(), Owner: owner, Account: account, Site: "https://usage.example", Group: group, Kind: "newapi", PreviousID: 81, Previous: tokenHash("sk-fixture-original"), UserID: 7, Stage: "creating", Started: time.Now().UnixMilli(), Exclusive: true}
	creates, stops := 0, 0
	var ambiguous, drift, missing bool
	token := func(id int) map[string]any {
		name, status := "original", 1
		if id != 81 {
			name = j.remoteName()
		} else if stops > 0 {
			status = 2
		}
		item := map[string]any{"id": id, "user_id": 7, "name": name, "key": "***", "status": status, "group": "business", "unlimited_quota": true, "expired_time": -1, "allow_ips": "192.0.2.3", "model_limits_enabled": false, "model_limits": "", "cross_group_retry": false, "allow_user_quota_query": false, "accessed_time": 0, "created_time": time.Now().Unix(), "used_quota": 0}
		if drift {
			item["allow_ips"] = ""
		}
		if missing {
			delete(item, "model_limits_enabled")
		}
		return item
	}
	withSpendUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data any
		switch r.Method + " " + r.URL.Path {
		case "GET /api/user/self":
			data = map[string]any{"id": 7, "quota": 100}
		case "GET /api/user/self/groups":
			data = map[string]any{"business": map[string]any{"ratio": 1.25}}
		case "GET /api/token/81":
			data = token(81)
		case "GET /api/token/82":
			data = token(82)
		case "POST /api/token/81/key":
			data = map[string]any{"key": "fixture-original"}
		case "POST /api/token/82/key":
			data = map[string]any{"key": "fixture-candidate"}
		case "POST /api/token/":
			var in map[string]any
			if json.NewDecoder(r.Body).Decode(&in) != nil || in["name"] != j.remoteName() || in["group"] != "business" || in["allow_ips"] != "192.0.2.3" {
				t.Error("creation changed group or IP permissions")
			}
			creates++
		case "GET /api/token/":
			items := []any{token(81), token(82)}
			if ambiguous {
				items = append(items, token(83))
			}
			data = map[string]any{"items": items, "total": len(items)}
		case "PUT /api/token/":
			var in map[string]int
			if r.URL.Query().Get("status_only") != "true" || json.NewDecoder(r.Body).Decode(&in) != nil || len(in) != 2 || in["id"] != 81 || in["status"] != 2 {
				t.Error("unscoped revoke")
			}
			stops++
		default:
			t.Errorf("unexpected New API request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		newAPIOK(w, data)
	}))
	old, e := s.remoteUpstream(ctx, &j, 81, j.Previous)
	if e != nil || !old.Eligible {
		t.Fatal("old key was not verifiable", e)
	}
	j.Permissions = old.Permissions
	id, secret, e := s.issueUpstream(ctx, j, old, "")
	if e != nil || id != 82 || secret != "sk-fixture-candidate" || creates != 1 {
		t.Fatal("create and recover by identity", e)
	}
	j.CandidateID, j.Candidate = id, tokenHash(secret)
	current, e := s.remoteUpstream(ctx, &j, id, j.Candidate)
	if e != nil || !j.remoteMatches(current) {
		t.Fatal("verified key did not match", e)
	}
	ambiguous = true
	if _, _, e = s.findUpstreamCandidate(ctx, j, ""); e == nil || creates != 1 {
		t.Fatal("reused ambiguous identity")
	}
	drift = true
	current, e = s.remoteUpstream(ctx, &j, id, j.Candidate)
	if e == nil && j.remoteMatches(current) {
		t.Fatal("IP restriction widened")
	}
	drift, missing = false, true
	if _, e = s.remoteUpstream(ctx, &j, id, j.Candidate); e == nil {
		t.Fatal("missing model scope accepted")
	}
	missing = false
	if s.disableUpstream(ctx, j) == nil || stops != 0 {
		t.Fatal("unsealed retirement")
	}
	j.Sealed, j.Stage = true, "revoking"
	if err = s.disableUpstream(ctx, j); err != nil {
		t.Fatal(err)
	}
	disabled, e := s.remoteUpstream(ctx, &j, 81, j.Previous)
	if e != nil || !disabled.Disabled || stops != 1 {
		t.Fatal("authenticated revoke confirmation failed", e)
	}
}

func TestUpstreamRotationKeepsCreditsAndBlocksStaleWrites(t *testing.T) {
	f := newUpstreamFixture(t)
	ctx := context.Background()
	j := f.start()
	j = f.step(j, "preloading")
	in := managedAction{Action: "commit", Expected: j.Revision, Operation: randomID(), Digest: tokenHash("fixture"), Credits: new(float64)}
	*in.Credits = 10
	doc := strings.Replace(rotationBundle, `"api":"unrelated-caller"`, `"api":"unrelated-caller","preferences":{"credits":10}`, 1)
	in.Bundle = json.RawMessage(strings.Replace(doc, "independent-key", "injected", 1))
	if _, err := f.s.control.saveManagedConfig(ctx, j.Source, in); !errors.Is(err, errUpstreamConflict) {
		t.Fatal("unrelated edit committed under payment operation", err)
	}
	in.Bundle = json.RawMessage(doc)
	paid, err := f.s.control.saveManagedConfig(ctx, j.Source, in)
	if err != nil || paid.Revision <= j.Revision {
		t.Fatal("legitimate payment blocked", err)
	}
	again, err := f.s.control.saveManagedConfig(ctx, j.Source, in)
	if err != nil || !again.Duplicate || again.Revision != paid.Revision {
		t.Fatal("payment applied twice", err)
	}
	prev := j
	j = f.read(j.ID)
	if j.Revision != paid.Revision || j.Generation != prev.Generation || j.PolicyRevision != prev.Revision {
		t.Fatal("payment changed rollout identity")
	}
	if err = f.s.advanceUpstream(ctx, prev, ""); !errors.Is(err, errUpstreamConflict) {
		t.Fatal("accepted stale revision", err)
	}
	f.reports(j, 0)
	j = f.step(j, "canary")
	_, enc, err := f.s.readUpstream(ctx, j.Owner, j.Source, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.s.cancelUpstream(ctx, j, enc); err != nil {
		t.Fatal(err)
	}
	j = f.read(j.ID)
	f.reports(j, 1)
	j = f.step(j, "rolling_back")
	f.reports(j, 0)
	j = f.step(j, "cancelled")
	if !j.finished() || f.disables != 0 || j.Reason != "candidate_review" {
		t.Fatal("cancellation lost review state")
	}
}

func TestUpstreamRotationChecksDormantScopeAndRetries(t *testing.T) {
	j := upstreamRotation{Previous: tokenHash(rotationOriginal), Site: rotationSite, Providers: map[string]int{"chat": 1, "messages": 0}}
	for _, raw := range []string{strings.Replace(rotationBundle, "panel.example", "other.example", 1), strings.Replace(rotationBundle, `"set":{`, `"set":{"/base_url":"https://other.example",`, 1)} {
		if _, err := candidateUpstreamBundle([]byte(raw), j, j.Previous, "test-candidate"); !errors.Is(err, errUpstreamConflict) {
			t.Fatal("replaced credential under a different destination")
		}
	}
	if validUpstreamKey("$PLACEHOLDER") {
		t.Fatal("configuration interpolation accepted")
	}
	req := upstreamCommand{Operation: randomID(), Candidate: "test-candidate", Provider: "chat", Slot: 1}
	digest := req.requestHash()
	req.Candidate = "test-other"
	if digest == req.requestHash() {
		t.Fatal("identity collision on different payloads")
	}
}

func TestUpstreamRotationSchedulerAndUnconfirmedCreation(t *testing.T) {
	f := newUpstreamFixture(t)
	ctx := context.Background()
	f.evidence(tokenHash(f.old), 2, time.Now().Add(-2*time.Minute))
	p, err := f.s.previewUpstream(ctx, f.owner, f.source, "chat", 1)
	if err != nil || p.Reason != "" {
		t.Fatal("cannot preview", err, p.Reason)
	}
	cmd := upstreamCommand{Confirmed: true, Enabled: true, Exclusive: true, Binding: p.binding(), Revision: p.Revision, Days: 90}
	if err = f.s.scheduleUpstream(ctx, p, cmd); err != nil {
		t.Fatal(err)
	}
	f.s.runUpstreamSchedule(ctx, f.source)
	var count int
	db := f.s.control.db
	if err = db.QueryRow("SELECT count(*) FROM console_upstream_rotations").Scan(&count); err != nil || count != 0 {
		t.Fatal("schedule ran early", err)
	}
	if _, err = db.Exec("UPDATE console_upstream_schedules SET next_run=now()-interval '5 minutes'"); err != nil {
		t.Fatal(err)
	}
	f.s.runUpstreamSchedule(ctx, f.source)
	var id string
	if err = db.QueryRow("SELECT operation_id FROM console_upstream_rotations").Scan(&id); err != nil {
		t.Fatal("schedule did not start", err)
	}
	f.dropCreate = true
	f.s.nextUpstream(ctx)
	j := f.read(id)
	if j.Stage != "creating" || j.Reason != "creation_pending" || f.creates != 1 {
		t.Fatal("lost creation not preserved", j.Stage, j.Reason)
	}
	if f.s.archiveUpstream(ctx, j) == nil {
		t.Fatal("archived in-flight operation")
	}
	j = f.elapsed(j, 3*time.Minute)
	if err = f.s.archiveUpstream(ctx, j); err != nil {
		t.Fatal(err)
	}
	j = f.read(j.ID)
	var enabled bool
	if err = db.QueryRow("SELECT enabled FROM console_upstream_schedules").Scan(&enabled); err != nil || enabled || j.Stage != "archived" || j.Reason != "creation_review" || !j.finished() {
		t.Fatal("incorrectly continued unverified creation", err)
	}
	f.s.nextUpstream(ctx)
	if f.creates != 1 || f.disables != 0 {
		t.Fatal("duplicate remote mutation")
	}
}

func TestUpstreamRotationAdminAndTaskPrivacy(t *testing.T) {
	f := newUpstreamFixture(t)
	j := f.step(f.start(), "preloading")
	request := func(owner, method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/v1/sources/"+f.source+"/upstream-rotations", strings.NewReader(body))
		req.SetPathValue("id", f.source)
		req.Header.Set("Content-Type", "application/json")
		if owner != "" {
			token, err := f.s.control.newSession(context.Background(), owner)
			if err != nil {
				t.Fatal(err)
			}
			req.AddCookie(&http.Cookie{Name: "uni_console_session", Value: token})
		}
		w := httptest.NewRecorder()
		f.s.upstreamAdmin(w, req)
		return w
	}
	for _, owner := range []string{"", "subscriber"} {
		for _, method := range []string{"GET", "POST"} {
			if w := request(owner, method, "{}"); w.Code != 403 {
				t.Fatalf("unexpected status %d for non-admin", w.Code)
			}
		}
	}
	w := request(f.owner, "GET", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), j.ID) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("admin receipt missing", w.Code)
	}
	for _, s := range []string{f.old, f.newKey, j.Candidate, j.Previous, j.Nonce, j.Permissions} {
		if s == "" || strings.Contains(w.Body.String(), s) {
			t.Fatal("exposed sensitive material")
		}
	}
	body, _ := json.Marshal(upstreamCommand{Action: "start", Provider: j.Provider, Slot: j.Slot, Operation: j.ID, Confirmed: true, Exclusive: true, Binding: "changed"})
	if w = request(f.owner, "POST", string(body)); w.Code != 409 {
		t.Fatal("unexpected payload replay", w.Code)
	}
	update := func(action, tag string, want int) {
		t.Helper()
		body, _ := json.Marshal(upstreamCommand{Action: action, Operation: j.ID, ControlTag: tag, Confirmed: true})
		result := request(f.owner, "POST", string(body))
		if result.Code != want {
			t.Fatalf("expected %d for %s, got %d", want, action, result.Code)
		}
	}
	update("pause", "", 409)
	update("pause", j.controlTag(), 200)
	paused := f.read(j.ID)
	if !paused.Held {
		t.Fatal("HTTP pause not persisted")
	}
	update("cancel", j.controlTag(), 409)
	update("resume", paused.controlTag(), 200)
	update("pause", j.controlTag(), 409)
	if f.read(j.ID).Held {
		t.Fatal("stale pause changed current task")
	}

}

func TestUpstreamRotationPersistentAdmin(t *testing.T) {
	f := newUpstreamFixture(t)
	ctx := context.Background()
	f.s.cfg.AdminUsername = ""
	if f.s.upstreamOwner(ctx, f.owner) {
		t.Fatal("no persisted user")
	}
	if err := f.s.control.ensureBootstrap(f.owner, "test-only-passphrase"); err != nil {
		t.Fatal(err)
	}
	if !f.s.upstreamOwner(ctx, f.owner) || f.s.upstreamOwner(ctx, "someone-else") {
		t.Fatal("lost persisted administrator")
	}
	if _, err := f.s.control.db.Exec("INSERT INTO console_users(username,password_hash) VALUES('subscriber','disabled')"); err != nil {
		t.Fatal(err)
	}
	if f.s.upstreamOwner(ctx, f.owner) || f.s.upstreamOwner(ctx, "subscriber") {
		t.Fatal("inferred multiuser privilege")
	}
	f.s.cfg.AdminUsername = f.owner
	if !f.s.upstreamOwner(ctx, f.owner) || f.s.upstreamOwner(ctx, "subscriber") {
		t.Fatal("administrator mismatch")
	}
}

func TestUpstreamRotationInventoryAndRetry(t *testing.T) {
	f := newUpstreamFixture(t)
	ctx := context.Background()
	entries, err := f.s.upstreamInventory(ctx, f.owner, f.source)
	if err != nil || len(entries) != 2 || entries[0].Reason != "external_candidate" || !entries[1].Shared || entries[1].Reason != "needs_preflight" || len(entries[1].Providers) != 2 {
		t.Fatal("inventory lost shared slot", err)
	}
	encoded, _ := json.Marshal(entries)
	for _, word := range []string{f.old, tokenHash(f.old), "binding", "independent-key"} {
		if strings.Contains(string(encoded), word) {
			t.Fatal("secret in inventory")
		}
	}
	if f.creates != 0 {
		t.Fatal("inventory created key")
	}
	j := f.step(f.start(), "preloading")
	_, enc, err := f.s.readUpstream(ctx, j.Owner, j.Source, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.s.recheckUpstreamPreload(ctx, j, enc); err != nil {
		t.Fatal(err)
	}
	next := f.read(j.ID)
	if next.Weight != 0 || next.Generation <= j.Generation || next.Candidate != j.Candidate || f.creates != 1 {
		t.Fatal("retry changed candidate or admitted traffic")
	}
	f.reports(j, 0)
	if f.step(next, "preloading").Reason != "waiting_gateways" {
		t.Fatal("accepted old preflight")
	}
	f.reports(next, 0)
	f.step(next, "canary")
}

func TestUpstreamRotationScheduleSurvivesTransientChecks(t *testing.T) {
	f := newUpstreamFixture(t)
	ctx := context.Background()
	db := f.s.control.db
	f.evidence(tokenHash(f.old), 2, time.Now().Add(-2*time.Minute))
	j, err := f.s.previewUpstream(ctx, f.owner, f.source, "chat", 1)
	if err != nil || j.Reason != "" {
		t.Fatal("preview failed", err, j.Reason)
	}
	cmd := upstreamCommand{Confirmed: true, Enabled: true, Exclusive: true, Binding: j.binding(), Revision: j.Revision, Days: 14}
	if err = f.s.scheduleUpstream(ctx, j, cmd); err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		if _, e := db.Exec("UPDATE console_upstream_schedules SET next_run=now()-interval '1 minute'"); e != nil {
			t.Fatal(e)
		}
		f.s.runUpstreamSchedule(ctx, f.source)
	}
	check := func(wantEnabled bool, wantReason string, wantTasks int) {
		t.Helper()
		var enabled, deferred bool
		var reason string
		var tasks int
		if e := db.QueryRow("SELECT enabled,reason,next_run>now(),(SELECT count(*) FROM console_upstream_rotations) FROM console_upstream_schedules").Scan(&enabled, &reason, &deferred, &tasks); e != nil {
			t.Fatal(e)
		}
		if enabled != wantEnabled || reason != wantReason || tasks != wantTasks || !deferred || f.creates != 0 || f.disables != 0 {
			t.Fatalf("expected enabled=%v reason=%q jobs=%d and no remote writes, got enabled=%v reason=%q deferred=%v jobs=%d", wantEnabled, wantReason, wantTasks, enabled, reason, deferred, tasks)
		}
	}
	if _, err = db.Exec("UPDATE console_credential_reports SET seen_at=now()-interval '1 hour'"); err != nil {
		t.Fatal(err)
	}
	run()
	check(true, "roster", 0)
	f.reports(j, 0)
	f.s.cfg.AdminUsername = "other-admin"
	run()
	check(true, "owner_unverified", 0)
	f.s.cfg.AdminUsername = f.owner
	f.limited = true
	run()
	check(true, "policy_unsupported", 0)
	f.limited = false
	run()
	check(true, "", 1)
}

func TestUpstreamRotationScheduleRejectsChangedConsumers(t *testing.T) {
	f := newUpstreamFixture(t)
	ctx := context.Background()
	f.evidence(tokenHash(f.old), 2, time.Now().Add(-time.Minute))
	j, err := f.s.previewUpstream(ctx, f.owner, f.source, "chat", 1)
	if err != nil || j.Reason != "" {
		t.Fatal(err, j.Reason)
	}
	cmd := upstreamCommand{Confirmed: true, Enabled: true, Exclusive: true, Binding: j.binding(), Revision: j.Revision, Days: 7}
	if err = f.s.scheduleUpstream(ctx, j, cmd); err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.control.db.Exec("UPDATE console_sub_targets SET encrypted_key='',remote_key_id=0"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.control.db.Exec("UPDATE console_upstream_schedules SET next_run=now()-interval '1 day'"); err != nil {
		t.Fatal(err)
	}
	f.s.runUpstreamSchedule(ctx, f.source)
	var disabled bool
	err = f.s.control.db.QueryRow("SELECT NOT enabled AND reason='binding_changed' AND NOT EXISTS(SELECT 1 FROM console_upstream_rotations) FROM console_upstream_schedules").Scan(&disabled)
	if err != nil || !disabled {
		t.Fatal("a changed consumer binding must require fresh authorization", err)
	}
}

func TestUpstreamRotationPausePreservesPolicyAndSafetyChecks(t *testing.T) {
	f := newUpstreamFixture(t)
	ctx := context.Background()
	j := f.step(f.start(), "preloading")
	f.reports(j, 0)
	if err := f.s.holdUpstream(ctx, j, true); err != nil {
		t.Fatal(err)
	}
	held := f.step(j, "preloading")
	if !held.Held || held.Reason != "held" || held.controlTag() == j.controlTag() || held.Weight != 0 || held.Generation != j.Generation || held.Candidate != j.Candidate {
		t.Fatal("paused preloading changed the dispatched policy or lost its control revision")
	}
	if err := f.s.holdUpstream(ctx, j, false); !errors.Is(err, errUpstreamConflict) {
		t.Fatal("stale confirmation resumed a paused task", err)
	}
	if err := f.s.holdUpstream(ctx, held, false); err != nil {
		t.Fatal(err)
	}
	j = f.step(held, "canary")
	f.reports(j, 0)
	if err := f.s.holdUpstream(ctx, j, true); err != nil {
		t.Fatal(err)
	}
	j = f.elapsed(j, 6*time.Minute)
	f.evidence(j.Candidate, 10, time.Now().Add(-time.Minute))
	j = f.step(j, "canary")
	if j.Reason != "held" || j.Samples.Completed != 10 || j.Weight != 1 {
		t.Fatal("paused canary did not retain its traffic share and collect evidence")
	}
	if _, err := f.s.control.db.Exec(`UPDATE console_credential_reports SET report=jsonb_set(report,'{upstream,check}','"rejected"')`); err != nil {
		t.Fatal(err)
	}
	j = f.step(j, "rolling_back")
	if j.Held || j.Reason != "rejected" || j.Weight != 0 {
		t.Fatal("a pause suppressed automatic canary rollback", j.Reason)
	}
	if err := f.s.holdUpstream(ctx, j, true); !errors.Is(err, errUpstreamConflict) {
		t.Fatal("held rollback")
	}
	f.reports(j, 0)
	f.step(j, "cancelled")
	if f.creates != 1 || f.disables != 0 {
		t.Fatal("pause triggered extra site writes")
	}
}

func TestUpstreamRotationExcludesCancellationsButRejectsBrokenStreams(t *testing.T) {
	f := newUpstreamFixture(t)
	at := time.Now().Add(-time.Minute)
	hash := tokenHash(f.old)
	var events []Fact
	for _, outcome := range []string{"client_cancelled", "hedge_cancelled", "cancelled", "success", "failed/upstream_response_failed"} {
		b := attributedFact(randomID(), "caller", at)
		b.UpstreamKeyHash = hash
		b.UpstreamBase = rotationSite
		b.Provider = "chat"
		b.Status = 200
		a := b
		a.Kind, a.EventID, a.Outcome = "attempt", b.EventID+"-end", outcome
		done := outcome == "success"
		a.ResponseCompleted = &done
		a.UpstreamKeyHash, a.UpstreamBase, a.BillingRequestIDs = "", "", nil
		events = append(events, b, a)
	}
	ctx := context.Background()
	if err := f.s.engine.Import(ctx, randomID(), "v1", events); err != nil {
		t.Fatal(err)
	}
	s, err := f.s.upstreamEvidence(ctx, upstreamRotation{Source: f.source, Providers: map[string]int{"chat": 0}}, hash, at.Add(-2*time.Minute).UnixMilli(), time.Now().UnixMilli())
	if err != nil || s.Cancelled != 3 || s.Failed != 1 || s.Completed != 1 || s.Unknown != 0 {
		t.Fatalf("incorrectly classified attempt outcomes: %+v %v", s, err)
	}
}
