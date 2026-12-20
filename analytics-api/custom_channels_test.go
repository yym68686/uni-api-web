package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDirectResultRedactsEchoWithoutCorruptingStatus(t *testing.T) {
	probe := subProbe{Text: "echo 200", Status: "success", ResponseModel: "echo-success", RequestIDs: []string{"200"}, HTTPStatus: 200}
	out := redactDirectResult(subResult{Availability: probe, CheckedAt: 200}, []string{"200", "success"}).(subResult)
	p := out.Availability
	if out.CheckedAt != 200 || p.HTTPStatus != 200 || p.Status != "success" || p.Text != "echo [redacted]" || p.ResponseModel != "echo-[redacted]" || p.RequestIDs[0] != "[redacted]" {
		t.Fatalf("unexpected redaction: %+v", out)
	}
}

func TestCustomChannelSavedAndAttachedIndependently(t *testing.T) {
	store, err := newControlStore(isolatedControlTestDSN(t), strings.Repeat("c", 32))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	const id = "42f85667-951a-43d6-978d-e99d29387e57"
	const definition = `{"provider":"测试渠道","base_url":"https://test.example/v1/chat/completions","api":"only-server-credential","model":[{"vendor/model":"public-model"}]}`
	auth, err := store.newSession(ctx, "catalog-owner")
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.newSession(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{control: store}
	handler := s.controlHandler()
	call := func(method, path, body, session string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "uni_console_session", Value: session})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: want %d, got %d: %s", method, path, want, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "only-server-credential") {
			t.Fatal("upstream credential returned to client")
		}
		return w.Body.String()
	}
	path := customChannelsPath + "/" + id
	if got := call("PUT", path, definition, auth, 200); !strings.Contains(got, `"multiplier":1`) {
		t.Fatal("legacy create must default to 1")
	}
	call("PUT", path, definition, auth, 200)
	another := customChannelsPath + "/a51debf3-34bd-4238-80d2-7d4e63bcf8df"
	create := func(value string) string {
		return `{"definition":` + strings.Replace(definition, "测试渠道", "第二渠道", 1) + `,"multiplier":` + value + `}`
	}
	for _, invalid := range []string{"null", "-0.02", `"0.5"`, "false"} {
		call("PUT", another, create(invalid), auth, 400)
	}
	call("PUT", another, create("0.025"), auth, 200)
	call("PUT", another, create("0.025"), auth, 200)
	call("PUT", another, create("1"), auth, 409)
	if got := call("GET", another, "", auth, 200); !strings.Contains(got, `"multiplier":0.025`) {
		t.Fatal("create lost channel multiplier")
	}
	call("PUT", path, definition, other, 409)
	call("PUT", path, strings.Replace(definition, "only-server-credential", "replacement", 1), auth, 409)
	if catalog := call("GET", customChannelsPath, "", auth, 200); !strings.Contains(catalog, "public-model") || strings.Count(catalog, id) != 1 {
		t.Fatal(catalog)
	}
	if catalog := call("GET", customChannelsPath, "", other, 200); strings.Contains(catalog, id) {
		t.Fatal("other account can read channel")
	}
	var encrypted string
	if err := store.db.QueryRow(`SELECT encrypted_definition FROM console_custom_channels WHERE id=$1`, id).Scan(&encrypted); err != nil || strings.Contains(encrypted, "only-server-credential") {
		t.Fatalf("channel definition was not stored encrypted: %v", err)
	}

	previous := subHTTP
	t.Cleanup(func() { subHTTP = previous })
	subHTTP = &http.Client{Transport: draftModelsRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer only-server-credential" {
			t.Fatalf("unexpected upstream request %v", r.URL)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["model"] != "vendor/model" && !strings.HasPrefix(body["model"].(string), "extra-") {
			t.Fatalf("check did not address the mapped upstream model: %v", body)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}},
			Body: io.NopCloser(strings.NewReader("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"test\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))}, nil
	})}
	if check := call("POST", path+"/check", `{"model":"public-model"}`, auth, 200); !strings.Contains(check, `"status":"success"`) {
		t.Fatal(check)
	}
	if catalog := call("GET", customChannelsPath, "", auth, 200); !strings.Contains(catalog, `"status":"success"`) {
		t.Fatal("check did not persist")
	}

	var initial struct {
		Revision   string         `json:"revision"`
		Definition map[string]any `json:"definition"`
		Multiplier float64        `json:"multiplier"`
	}
	if err := json.Unmarshal([]byte(call("GET", path, "", auth, 200)), &initial); err != nil || initial.Multiplier != 1 {
		t.Fatal("legacy edit must default to 1")
	}
	initial.Multiplier = -1
	call("PATCH", path, mustJSON(initial), auth, 400)
	initial.Multiplier = 0
	call("PATCH", path, mustJSON(initial), auth, 200)
	call("PATCH", path, mustJSON(initial), auth, 200)
	initial.Multiplier = 1
	call("PATCH", path, mustJSON(initial), auth, 409)
	if body := call("GET", customChannelsPath, "", auth, 200); !strings.Contains(body, `"multiplier":0,`) || !strings.Contains(body, `"status":"success"`) {
		t.Fatal("free rate or existing check lost")
	}

	for _, fixture := range []struct {
		name      string
		providers map[string][]string
		want      string
	}{
		{"first-source", map[string][]string{"existing": {"public-model"}}, "create_channel"},
		{"second-source", map[string][]string{}, "create_channel"},
		{"reuse-provider", map[string][]string{customProvider(id): {"public-model"}}, "save_group"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != routeGroupsPath {
					t.Errorf("unexpected gateway request %s %s", r.Method, r.URL)
				}
				writeJSON(w, 200, map[string]any{"revision": "r1", "providers": fixture.providers, "groups": []targetRouteGroup{
					{ID: "g", Model: "public-model", Name: "group", Channels: []string{"existing"}, Disabled: []string{"existing"}},
				}})
			}))
			defer gateway.Close()
			req := httptest.NewRequest("POST", routeGroupsPath, nil)
			req.AddCookie(&http.Cookie{Name: "uni_console_session", Value: auth})
			w := httptest.NewRecorder()
			in := routeGroupMutation{Action: "custom_channel", Channel: id, ID: "g", Model: "public-model", Revision: "r1", Operation: "operation"}
			src := controlSource{sourceView: sourceView{ID: fixture.name, Base: gateway.URL}}
			if !s.customRouteGroupMutation(w, req, src, &in) || in.Action != fixture.want {
				t.Fatalf("mutation %s, response %s", in.Action, w.Body)
			}
			if in.Action == "create_channel" {
				var doc map[string]any
				if json.Unmarshal(in.Definition, &doc) != nil || doc["provider"] != customProvider(id) || doc["api"] != "only-server-credential" || doc["multiplier"] != nil {
					t.Fatal("gateway did not receive the stored channel")
				}
			} else if in.Channels == nil || strings.Join(*in.Channels, ",") != "existing,"+customProvider(id) ||
				in.Disabled == nil || strings.Join(*in.Disabled, ",") != "existing" {
				t.Fatal("adding an existing provider changed group order or disabled members")
			}
		})
	}

	var saved struct {
		Revision   string         `json:"revision"`
		Definition map[string]any `json:"definition"`
	}
	if json.Unmarshal([]byte(call("GET", path, "", auth, 200)), &saved) != nil || saved.Definition["api"] != maskedChannelField {
		t.Fatal("edit must keep the key on the server")
	}
	call("GET", path, "", other, 404)
	const checksPath = "/v1/channel-management/checks"
	target := map[string]any{"source_id": directSource, "provider": customProvider(id), "models": []string{"public-model", "extra-1", "extra-2", "extra-3", "extra-4", "extra-5", "extra-6"}}
	submit := mustJSON(map[string]any{"kind": "check", "manual": true, "full_model_check": true, "targets": []any{target}})
	call("POST", checksPath, submit, other, 409)
	if receipt := call("POST", checksPath, submit, auth, 202); !strings.Contains(receipt, `"queued":7`) {
		t.Fatal(receipt)
	}
	if receipt := call("POST", checksPath, submit, auth, 202); !strings.Contains(receipt, `"queued":0`) {
		t.Fatal(receipt)
	}
	for i := 0; i < 7; i++ {
		if did, err := s.runNextDirectCheck(ctx); !did || err != nil {
			t.Fatalf("worker %d: %v", i, err)
		}
	}
	if did, err := s.runNextDirectCheck(ctx); did || err != nil {
		t.Fatalf("duplicate job: %v", err)
	}
	records := call("GET", checksPath+"?source_id=__direct__", "", auth, 200)
	if !strings.Contains(records, "extra-6") || !strings.Contains(records, `"status":"success"`) {
		t.Fatal(records)
	}
	if strings.Contains(call("GET", checksPath, "", other, 200), "extra-6") {
		t.Fatal("other user saw checks")
	}
	original, _ := s.control.directDefinition(encrypted)
	desired := map[string]string{"renamed": "extra-6", "model": "vendor/model"}
	if err := s.validateDirectChanges(ctx, "catalog-owner", id, saved.Revision, original, original, nil, desired); err != nil {
		t.Fatal(err)
	}
	desired["unverified"] = "not-checked"
	if s.validateDirectChanges(ctx, "catalog-owner", id, saved.Revision, original, original, nil, desired) == nil {
		t.Fatal("unverified model accepted")
	}
	disable := mustJSON(map[string]any{"disable": []string{"tool", "persistent", "compaction"}, "revision": saved.Revision})
	call("POST", path+"/rules", disable, auth, 200)
	call("POST", path+"/rules", disable, auth, 409)
	if !strings.Contains(call("GET", path, "", auth, 200), `"tool":false`) {
		t.Fatal("request rules not saved")
	}
	if !strings.Contains(call("GET", checksPath, "", auth, 200), "extra-6") {
		t.Fatal("switches must not clear results")
	}
	if json.Unmarshal([]byte(call("GET", path, "", auth, 200)), &saved) != nil {
		t.Fatal("edit read failed")
	}
	changeRate := mustJSON(map[string]any{"definition": saved.Definition, "revision": saved.Revision, "multiplier": 0.35})
	call("PATCH", path, changeRate, auth, 200)
	if !strings.Contains(call("GET", checksPath, "", auth, 200), "extra-6") {
		t.Fatal("multiplier change invalidated detection evidence")
	}
	if json.Unmarshal([]byte(call("GET", path, "", auth, 200)), &saved) != nil {
		t.Fatal("edit read failed")
	}
	saved.Definition["api"] = "replacement"
	call("PATCH", path, mustJSON(saved), auth, 200)
	call("PATCH", path, mustJSON(saved), auth, 200)
	if strings.Contains(call("GET", checksPath, "", auth, 200), "extra-6") {
		t.Fatal("rotated key inherited old evidence")
	}
	if !strings.Contains(call("GET", path, "", auth, 200), `"multiplier":0.35`) {
		t.Fatal("legacy edit reset multiplier")
	}
}
