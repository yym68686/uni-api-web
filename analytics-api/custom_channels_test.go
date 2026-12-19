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
	call("PUT", path, definition, auth, 200)
	call("PUT", path, definition, auth, 200)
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
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["model"] != "vendor/model" {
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
				if json.Unmarshal(in.Definition, &doc) != nil || doc["provider"] != customProvider(id) || doc["api"] != "only-server-credential" {
					t.Fatal("gateway did not receive the stored channel")
				}
			} else if in.Channels == nil || strings.Join(*in.Channels, ",") != "existing,"+customProvider(id) ||
				in.Disabled == nil || strings.Join(*in.Disabled, ",") != "existing" {
				t.Fatal("adding an existing provider changed group order or disabled members")
			}
		})
	}
}
