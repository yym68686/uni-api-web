package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSubInstalledChannelsManagementUsesLiveOwnedBindings(t *testing.T) {
	dsn := os.Getenv("TEST_CONTROL_DATABASE_URL")
	if dsn == "" {
		t.Skip("PostgreSQL required")
	}
	store, e := newControlStore(dsn, strings.Repeat("m", 32))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	owner := "management-" + randomID()[:8]
	account := "sub_" + randomID()[:16]
	source := "source-" + randomID()[:8]
	key := "key-" + strings.Repeat("b", 64)
	other := "key-" + strings.Repeat("c", 64)
	defer store.db.Exec(`DELETE FROM console_sub_accounts WHERE id=$1`, account)
	defer store.db.Exec(`DELETE FROM console_sources WHERE id=$1`, source)
	routeSecret, _ := store.encrypt("routing-secret")
	auth, _ := store.encrypt(`{"access_token":"panel-secret"}`)
	_, e = store.db.Exec(`INSERT INTO console_sub_accounts(id,owner,name,base,email,encrypted_auth) VALUES($1,$2,'My Site','https://example.com','test@example.com',$3)`, account, owner, auth)
	if e != nil {
		t.Fatal(e)
	}
	_, e = store.db.Exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,billing,encrypted_routing_key,remote_key_id) VALUES($1,7,'Group','openai','{"rate":0.18}',$2,625)`, account, routeSecret)
	if e != nil {
		t.Fatal(e)
	}
	provider := subProviderName(account, 7, key)
	messages := protocolProvider(provider, "messages")
	detectedAt := time.Now().Add(-time.Minute).Unix()
	_, e = store.db.Exec(`INSERT INTO console_sub_usage(id,account_id,group_id,key_id,model,started_at,request_ids,status,result) VALUES($1,$2,7,625,$3,$4,'[]','matched','{"status":"matched","input_price":10,"total_cost":1,"actual_cost":3}')`, randomID(), account, checkModel, detectedAt)
	if e != nil {
		t.Fatal(e)
	}
	otherProvider := subProviderName(account, 7, other)
	// A second group was inserted at position 1 on the same caller key,
	// shifting the first group down. Deleting the first must preserve this one.
	_, e = store.db.Exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,encrypted_routing_key) VALUES($1,8,'Second group','openai',$2)`, account, routeSecret)
	if e != nil {
		t.Fatal(e)
	}
	newFirst := subProviderName(account, 8, key)
	order := []string{newFirst, provider, "existing"}
	revision := "boot:1"
	models := []string{checkModel, "gpt-5.6-sol"}
	deleted := false
	messagesPresent := false
	writes := 0
	var last map[string]any
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer admin-secret" {
			t.Error("wrong admin auth")
		}
		switch r.URL.Path {
		case "/v1/api-keys":
			writeJSON(w, 200, map[string]any{"data": []any{map[string]any{"key_id": key, "prefix": "masked-one", "position": 1}, map[string]any{"key_id": other, "prefix": "masked-two", "position": 2}}})
		case "/v1/model-channels":
			catalog := []map[string]any{}
			if !deleted {
				for _, model := range models {
					catalog = append(catalog, map[string]any{"provider": provider, "model": model, "upstream_model": model, "engine": "codex", "engine_mode": "auto"})
				}
			}
			writeJSON(w, 200, map[string]any{"data": catalog})
		case "/v1/channel-controls":
			temporary := []any{map[string]any{"provider": otherProvider, "api_key_id": other, "models": []string{checkModel}}, map[string]any{"provider": newFirst, "api_key_id": key, "models": []string{checkModel}}}
			if !deleted {
				temporary = append(temporary, map[string]any{"provider": provider, "api_key_id": key, "models": models})
			}
			if messagesPresent {
				temporary = append(temporary, map[string]any{"provider": messages, "api_key_id": key, "models": []string{"claude-fixture"}})
			}
			writeJSON(w, 200, map[string]any{"instance_id": "boot", "revision": revision, "temporary_channel_management": true, "temporary_channel_restore": true, "automatic_engine": true, "channel_settings": true, "temporary_channels": temporary, "rules": []any{map[string]any{"api_key_id": key, "model": checkModel, "order": order}}})
		case "/v1/channel-settings/export":
			definitions := map[string]any{}
			for _, name := range []string{provider, otherProvider, newFirst} {
				definitions[name] = map[string]any{"provider": name, "engine": "codex", "base_url": "https://example.com/v1/responses", "api": []string{"routing-secret"}, "model": models}
			}
			writeJSON(w, 200, map[string]any{"revision": revision, "temporary_definitions": definitions, "channel_settings": map[string]any{}})
		case "/v1/channel-controls/restore":
			var body struct {
				Revision string           `json:"revision"`
				Snapshot retainedSnapshot `json:"snapshot"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			if body.Revision != revision {
				http.Error(w, "conflict", 409)
				return
			}
			for _, channel := range body.Snapshot.Channels {
				if channel.Provider == provider {
					models = channel.Models
				}
			}
			last = map[string]any{"provider": provider, "action": "replace"}
			order = []string{provider, newFirst, "existing"}
			writes++
			revision = "boot:" + string(rune('1'+writes))
			writeJSON(w, 200, map[string]any{"instance_id": "boot", "revision": revision})
		case "/v1/temporary-channels":
			last = nil
			json.NewDecoder(r.Body).Decode(&last)
			// Match the Rust gateway's Vec<String> decoding: absent defaults
			// to [], but null is rejected before the action can run.
			if models, present := last["models"]; present {
				if _, ok := models.([]any); !ok {
					http.Error(w, "invalid type: null, expected a sequence", 400)
					return
				}
			}
			if last["revision"] != revision {
				http.Error(w, "conflict", 409)
				return
			}
			writes++
			if last["action"] == "delete" {
				switch last["provider"] {
				case messages:
					messagesPresent = false
				case provider:
					deleted = true
					order = []string{newFirst, "existing"}
				default:
					t.Error("unexpected provider in delete", last["provider"])
				}
			} else {
				raw, _ := json.Marshal(last["models"])
				json.Unmarshal(raw, &models)
				order = []string{provider, newFirst, "existing"}
			}
			revision = "boot:" + string(rune('1'+writes))
			writeJSON(w, 200, map[string]any{"instance_id": "boot", "revision": revision})
		default:
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()
	if _, e = store.saveSource(context.Background(), controlSource{sourceView: sourceView{ID: source, Name: "Gateway", Base: gateway.URL}, Key: "admin-secret"}, false); e != nil {
		t.Fatal(e)
	}
	s := &Service{control: store}
	session, _ := store.newSession(context.Background(), owner)
	foreign, _ := store.newSession(context.Background(), owner+"-foreign")
	request := func(method, cookie string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "/v1/sub2api/channels", strings.NewReader(string(raw)))
		r.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: cookie})
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	if w := request("GET", "", nil); w.Code != 401 {
		t.Fatal("anonymous allowed", w.Code)
	}
	w := request("GET", session, nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var listing struct {
		Data                    []subInstalledChannel                                `json:"data"`
		Labels                  map[string]map[string]string                         `json:"labels"`
		Multipliers             map[string]map[string]*float64                       `json:"multipliers"`
		ModelBilling            map[string]map[string]map[string]subChannelModelRate `json:"model_billing"`
		BillingRatesUnavailable bool                                                 `json:"billing_rates_unavailable"`
	}
	json.Unmarshal(w.Body.Bytes(), &listing)
	if len(listing.Data) != 3 || listing.Labels[source][provider] != "My Site-0.18" {
		t.Fatal("missing live association", w.Body.String())
	}
	if listing.Multipliers[source][provider] == nil || *listing.Multipliers[source][provider] != .18 || listing.Multipliers[source][newFirst] != nil {
		t.Fatal("billing multipliers missing or unknown rate fabricated")
	}
	verified := listing.ModelBilling[source][provider][checkModel]
	advertised := listing.ModelBilling[source][provider]["gpt-5.6-sol"]
	if verified.Name != "My Site-3" || verified.RateSource != "observed" || advertised.Name != "My Site-0.18" || advertised.Rate == nil || *advertised.Rate != .18 || advertised.RateSource != "advertised" || advertised.ObservedAt != 0 {
		t.Fatal("model billing did not separate actual and unverified rates", w.Body.String())
	}
	for _, v := range listing.Data {
		if v.Provider == provider && (v.Positions[checkModel] != 2 || v.KeyPrefix != "masked-one" || !v.Manageable || v.Engine != "codex" || v.EngineMode != "auto") {
			t.Fatal("wrong key/position", v)
		}
	}
	if strings.Contains(w.Body.String(), "secret") {
		t.Fatal("credentials exposed")
	}
	if _, err := store.db.Exec(`UPDATE console_sub_accounts SET rate_coefficient=0.1 WHERE id=$1`, account); err != nil {
		t.Fatal(err)
	}
	scaled := request("GET", session, nil)
	if scaled.Code != 200 || json.Unmarshal(scaled.Body.Bytes(), &listing) != nil {
		t.Fatal("scaled display read failed", scaled.Code, scaled.Body.String())
	}
	if got := listing.ModelBilling[source][provider]["gpt-5.6-sol"]; got.Name != "My Site-0.018" || got.RateSource != "advertised" || got.ObservedAt != 0 {
		t.Fatal("advertised fallback lost the current coefficient or fabricated a receipt", got)
	}
	if got := listing.ModelBilling[source][provider][checkModel]; got.Name != "My Site-0.3" || got.RateSource != "observed" || got.ObservedAt != detectedAt {
		t.Fatal("receipt precedence or coefficient changed", got)
	}
	// Bindings used by an editor must be independent of receipt-rate history.
	// Lock only the isolated fixture's table and compare every binding field.
	lock, err := store.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	if _, err = lock.Exec("LOCK TABLE console_sub_usage IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	var bindingView struct {
		Data   []subInstalledChannel        `json:"data"`
		Labels map[string]map[string]string `json:"labels"`
	}
	var trace bytes.Buffer
	previousLog := log.Writer()
	log.SetOutput(&trace)
	defer log.SetOutput(previousLog)
	for _, query := range []string{"view=bindings", "view=bindings&source_id=" + source} {
		trace.Reset()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		r := httptest.NewRequest("GET", "/v1/sub2api/channels?"+query, nil).WithContext(ctx)
		r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: session})
		fast := httptest.NewRecorder()
		s.Handler().ServeHTTP(fast, r)
		cancel()
		if fast.Code != 200 {
			t.Fatal("bindings waited for billing", fast.Code, fast.Body.String())
		}
		if err := json.Unmarshal(fast.Body.Bytes(), &bindingView); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(bindingView.Data, listing.Data) || !reflect.DeepEqual(bindingView.Labels, listing.Labels) {
			t.Fatal("binding semantics changed")
		}
		if strings.Contains(fast.Body.String(), "model_billing") || strings.Contains(fast.Body.String(), "multipliers") {
			t.Fatal("bindings claimed billing evidence")
		}
		for _, stage := range []string{"bindings_refs", "bindings_sources", "bindings_gateways", "bindings_gateway_controls", "bindings_gateway_keys", "bindings_gateway_catalog", "bindings_owned_lookup", "bindings_configured", "bindings_index_accounts", "bindings_index_keys", "bindings_inventory", "bindings_encode"} {
			if !strings.Contains(trace.String(), "stage="+stage+" ") {
				t.Fatal("bindings read lost timing stage", stage)
			}
		}
		if !strings.Contains(trace.String(), "stage=bindings_configured_read ") {
			t.Fatal("parallel configured read lost its independent timing")
		}
		if strings.Count(trace.String(), "read_kind=import_bindings") != 2 {
			t.Fatal("fast bindings request lost start/completion classification")
		}
		for _, private := range []string{source, account, key, gateway.URL, "admin-secret", "routing-secret", "panel-secret"} {
			if strings.Contains(trace.String(), private) {
				t.Fatal("bindings timing leaked a private value")
			}
		}
	}
	for _, cookie := range []string{session, foreign} {
		r := httptest.NewRequest("GET", "/v1/sub2api/channels?view=bindings&account_id="+account+"&group_id=7", nil)
		r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: cookie})
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal("scoped binding read failed", w.Code)
		}
		var got struct {
			Data   []subInstalledChannel        `json:"data"`
			Labels map[string]map[string]string `json:"labels"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if cookie == foreign {
			if len(got.Data) != 0 || len(got.Labels) != 0 {
				t.Fatal("group scope bypassed ownership")
			}
			continue
		}
		want := []subInstalledChannel{}
		for _, item := range listing.Data {
			if item.Provider == provider || item.Provider == otherProvider {
				want = append(want, item)
			}
		}
		if len(want) != 2 || !reflect.DeepEqual(got.Data, want) || len(got.Labels[source]) != 2 || got.Labels[source][provider] != listing.Labels[source][provider] {
			t.Fatal("group scope lost complete binding fields or retained another group")
		}
	}
	for _, query := range []string{"account_id=" + account, "group_id=7", "account_id=" + account + "&group_id=0", "account_id=" + account + "&group_id=bad"} {
		r := httptest.NewRequest("GET", "/v1/sub2api/channels?view=bindings&"+query, nil)
		r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: session})
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 400 {
			t.Fatal("invalid group scope accepted", w.Code)
		}
	}
	log.SetOutput(previousLog)
	degraded := request("GET", session, nil)
	partial := listing
	partial.Data, partial.Labels, partial.ModelBilling = nil, nil, nil
	if degraded.Code != 200 || json.Unmarshal(degraded.Body.Bytes(), &partial) != nil {
		t.Fatal("billing failure hid the channel listing", degraded.Code, degraded.Body.String())
	}
	if !partial.BillingRatesUnavailable || !reflect.DeepEqual(partial.Data, listing.Data) || !reflect.DeepEqual(partial.Labels, listing.Labels) {
		t.Fatal("billing failure changed channel names or wallet bindings", degraded.Body.String())
	}
	if rate := partial.ModelBilling[source][provider][checkModel]; rate.RateSource != "advertised" || rate.ObservedAt != 0 {
		t.Fatal("billing failure mislabeled fallback evidence", rate)
	}
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	w = request("GET", foreign, nil)
	json.Unmarshal(w.Body.Bytes(), &listing)
	if len(listing.Data) != 0 {
		t.Fatal("foreign owner bindings exposed")
	}
	readInfo := func(cookie, reveal string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/v1/sources/"+source+"/channel-info?provider="+provider+"&reveal="+reveal, nil)
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: cookie})
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	if w := readInfo("", "true"); w.Code != 401 {
		t.Fatal("anonymous secret read", w.Code)
	}
	if w := readInfo(foreign, "true"); w.Code != 404 {
		t.Fatal("foreign secret read", w.Code)
	}
	if w := readInfo(session, "false"); w.Code != 200 || strings.Contains(w.Body.String(), "routing-secret") || !strings.Contains(w.Body.String(), "https://example.com/dashboard") {
		t.Fatal("unrequested key exposed or bad URL", w.Code)
	}
	if w := readInfo(session, "true"); w.Code != 200 || !strings.Contains(w.Body.String(), "routing-secret") || strings.Contains(w.Body.String(), "panel-secret") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("wrong scoped credential", w.Code)
	}
	in := subImportInput{Action: "replace", AccountID: account, GroupID: 7, SourceID: source, KeyID: key, Revision: "boot:1", Models: []string{checkModel}, Protocols: map[string]string{"gpt-6-sol": "responses"}, Position: 1}
	if w = request("PATCH", foreign, in); w.Code != 404 {
		t.Fatal("foreign mutation allowed", w.Code)
	}
	in.Models = []string{"gpt-5.5"}
	if w = request("PATCH", session, in); w.Code != 400 {
		t.Fatal("untested new model allowed", w.Code)
	}
	in.Models = []string{checkModel}
	if w = request("PATCH", session, in); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var savedRevision struct {
		Revision string `json:"revision"`
	}
	if json.Unmarshal(w.Body.Bytes(), &savedRevision) != nil || savedRevision.Revision != revision {
		t.Fatal("missing exact applied revision", w.Body.String())
	}
	if len(models) != 1 || last["provider"] != provider || last["action"] != "replace" {
		t.Fatal("wrong replacement", last)
	}
	if w = request("PATCH", session, in); w.Code != 409 {
		t.Fatal("stale edit accepted", w.Code)
	}
	if writes != 1 {
		t.Fatal("rejected request mutated gateway", writes)
	}
	// Old clients cannot bypass availability validation with the former override.
	in.Revision = revision
	in.AllowUnverifiedModels = true
	in.Models = []string{checkModel, "gpt-6-sol"}
	if w = request("PATCH", foreign, in); w.Code != 404 {
		t.Fatal("explicit edit bypassed owner", w.Code)
	}
	if w = request("PATCH", session, in); w.Code != 400 || writes != 1 {
		t.Fatal("untested explicit selection changed routes", w.Code, w.Body.String())
	}
	_, e = store.db.Exec(`INSERT INTO console_sub_models(account_id,group_id,model,state,result) VALUES($1,7,'gpt-6-sol','done',$2)`, account, mustJSON(subResult{Model: "gpt-6-sol", Availability: subProbe{Status: "error"}}))
	if e != nil {
		t.Fatal(e)
	}
	if w = request("PATCH", session, in); w.Code != 400 || writes != 1 {
		t.Fatal("failed model changed routes", w.Code, w.Body.String())
	}
	_, e = store.db.Exec(`UPDATE console_sub_models SET result=$2 WHERE account_id=$1 AND model='gpt-6-sol'`, account, mustJSON(subResult{Model: "gpt-6-sol", Availability: subProbe{Status: "success"}}))
	if e != nil {
		t.Fatal(e)
	}
	if w = request("PATCH", session, in); w.Code != 200 {
		t.Fatal("verified extra model rejected", w.Code, w.Body.String())
	}
	if len(models) != 2 || writes != 2 {
		t.Fatal("manual model was not saved", models, writes)
	}
	in.Revision = revision
	in.Models = []string{"bad\nmodel"}
	if w = request("PATCH", session, in); w.Code != 400 || writes != 2 {
		t.Fatal("invalid explicit model changed config", w.Code)
	}
	in.Action = "delete"
	in.Revision = revision
	in.Models = nil
	// One account/group/key can expose multiple channel identities. An old
	// caller cannot choose among them; the exact protocol channel can be removed.
	messagesPresent = true
	if w = request("PATCH", session, in); w.Code != 409 || writes != 2 || deleted || !messagesPresent {
		t.Fatal("ambiguous deletion changed a route", w.Code, w.Body.String())
	}
	in.Provider = otherProvider
	if w = request("PATCH", session, in); w.Code != 400 || writes != 2 {
		t.Fatal("deletion escaped the specified key", w.Code, w.Body.String())
	}
	in.Provider = messages
	if w = request("PATCH", session, in); w.Code != 200 || writes != 3 || deleted || messagesPresent || last["provider"] != messages || last["api_key_id"] != key {
		t.Fatal("wrong protocol binding removed", w.Code, w.Body.String(), last)
	}
	in.Revision = revision
	in.Provider = "" // The legacy form still works for a lone unqualified provider.
	if w = request("PATCH", session, in); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if json.Unmarshal(w.Body.Bytes(), &savedRevision) != nil || savedRevision.Revision != revision {
		t.Fatal("missing deletion revision", w.Body.String())
	}
	if _, ok := last["models"]; ok {
		t.Fatal("delete must not send replacement models")
	}
	if _, ok := last["position"]; ok {
		t.Fatal("delete must not send a position")
	}
	if w := readInfo(session, "true"); w.Code != 404 {
		t.Fatal("deleted channel still exposes credential", w.Code)
	}
	w = request("GET", session, nil)
	json.Unmarshal(w.Body.Bytes(), &listing)
	if len(listing.Data) != 2 {
		t.Fatal("other binding lost", w.Body.String())
	}
	for _, item := range listing.Data {
		if item.Provider == newFirst && (item.KeyID != key || item.Positions[checkModel] != 1) {
			t.Fatal("the other group lost first priority", item)
		}
		if item.Provider != newFirst && item.Provider != otherProvider {
			t.Fatal("wrong channel survived deletion", item.Provider)
		}
	}
	if _, exists := listing.Labels[source][provider]; exists {
		t.Fatal("deleted channel unnecessarily expanded label response")
	}
	if w = request("PATCH", session, in); w.Code != 409 {
		t.Fatal("old delete revision accepted")
	}
	in.Revision = revision
	if w = request("PATCH", session, in); w.Code != 404 {
		t.Fatal("deleted binding still found")
	}
}
