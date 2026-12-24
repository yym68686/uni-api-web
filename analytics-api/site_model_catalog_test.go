package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSiteModelCatalogGroupedDiscoveryAndQueue(t *testing.T) {
	s, id, owner := subUsageTestService(t)
	ctx := context.Background()
	token, err := s.control.newSession(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	defer s.control.db.Exec("DELETE FROM console_site_model_preferences WHERE owner=$1", owner)
	for i := 1; i <= 2; i++ {
		key, _ := s.control.encrypt(fmt.Sprintf("fixture-key-%d", i))
		if _, err := s.control.db.Exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,encrypted_key,remote_key_id) VALUES($1,$2,'same','openai',$3,$2)`, id, i, key); err != nil {
			t.Fatal(err)
		}
	}
	var stage atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("unexpected mutation", r.URL.Path)
		}
		switch r.URL.Path {
		case "/api/v1/channels/available":
			http.NotFound(w, r)
		case "/api/v1/model-plaza":
			fmt.Fprint(w, `{"code":0,"data":{"groups":[{"id":1,"models":[{"name":"panel-only"},{"name":"example-a"}]},{"id":3,"models":[{"name":"foreign"}]}]}}`)
		case "/v1/models":
			if r.Header.Get("Authorization") == "Bearer fixture-key-2" {
				fmt.Fprint(w, `{"data":[{"id":"example-b"}]}`)
				return
			}
			if r.Header.Get("Authorization") != "Bearer fixture-key-1" {
				t.Error("wrong group")
			}
			switch stage.Load() {
			case 0:
				fmt.Fprint(w, `{"data":[{"id":"example-a"}]}`)
			case 1:
				fmt.Fprint(w, `{"data":[{"id":"example-a"},{"id":"vendor/G-2"},{"id":"example-tts"}]}`)
			default:
				fmt.Fprint(w, `{"data":[]}`)
			}
		default:
			t.Error("unexpected probe", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	old := subHTTP
	subHTTP = &http.Client{Transport: subTestTransport{u, http.DefaultTransport}}
	defer func() { subHTTP = old }()
	if _, _, err = s.discoverDirectory(ctx, "other", id, "", 0, nil); err == nil {
		t.Fatal("cross-owner read")
	}
	call := func(handler http.HandlerFunc, body string, code int) string {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: token})
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != code {
			t.Fatalf("%d wanted %d: %s", w.Code, code, w.Body.String())
		}
		return w.Body.String()
	}
	read := func() ([]siteDirectoryUpdate, [][]string) {
		raw := call(s.siteCatalog, "", 200)
		var a struct{ Groups []siteDirectoryUpdate }
		var b struct{ Groups []struct{ Added []string } }
		if json.Unmarshal([]byte(raw), &a) != nil || json.Unmarshal([]byte(raw), &b) != nil || len(a.Groups) != 2 || strings.Contains(raw, "fixture-key") {
			t.Fatal("invalid response")
		}
		return a.Groups, [][]string{b.Groups[0].Added, b.Groups[1].Added}
	}
	call(s.refreshSiteCatalog, `{}`, 200)
	groups, adds := read()
	if !slices.Equal(groups[0].Names, []string{"example-a", "panel-only"}) || len(adds[0]) != 0 || !slices.Equal(groups[1].Names, []string{"example-b"}) {
		t.Fatal(groups, adds)
	}
	stage.Store(1)
	call(s.refreshSiteCatalog, `{"group_id":1}`, 200)
	groups, adds = read()
	if !slices.Equal(adds[0], []string{"example-tts", "vendor/G-2"}) {
		t.Fatal(groups, adds)
	}
	var count int
	if err := s.control.db.QueryRow("SELECT count(*) FROM console_sub_models WHERE account_id=$1", id).Scan(&count); err != nil || count != 0 {
		t.Fatal(err, count)
	}
	call(s.saveSiteModels, `{"models":{"vendor/G-2":"chat"}}`, 200)
	call(s.saveSiteModels, `{"models":{"vendor/G-2":"invalid"}}`, 400)
	call(s.saveSiteModels, `{"models":{"example-tts":"messages"}}`, 400)
	enqueue := func(mode string, models []string, want int) {
		call(s.subCheck, mustJSON(map[string]any{"targets": []subSelection{{AccountID: id, GroupID: 1, Models: models}}, "directory_mode": mode}), want)
	}
	enqueue("selected", nil, 409)
	enqueue("added", []string{"example-a"}, 409)
	stage.Store(2)
	call(s.refreshSiteCatalog, `{"group_id":1}`, 200)
	after, _ := read()
	if !after[0].Failed || !slices.Equal(after[0].Names, groups[0].Names) {
		t.Fatal(after)
	}
	enqueue("added", []string{"vendor/G-2"}, 409)
	enqueue("manual", []string{"vendor/G-2"}, 202)
	if err := s.control.db.QueryRow("SELECT count(*) FROM console_sub_models WHERE account_id=$1 AND model='vendor/G-2' AND group_id=1 AND state='queued'", id).Scan(&count); err != nil || count != 1 {
		t.Fatal(err, count)
	}
}

func TestSiteModelManualProtocolAndNamespacedPrice(t *testing.T) {
	ctx := context.Background()
	const model = "vendor/example"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Method != "POST" {
			t.Error("wrong protocol", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-ID", "catalog-test")
		fmt.Fprint(w, "data: {\"model\":\"vendor/example\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"test\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	p := runSiteModelProbe(ctx, server.Client(), server.URL, "fixture-token", model, "chat").Availability
	if p.Status != "success" || p.ModelMatch != "match" || p.Protocol != "chat" || !slices.Contains(p.RequestIDs, "catalog-test") {
		t.Fatalf("manual protocol %+v", p)
	}
	e := stateTestEngine(t)
	s := &Service{engine: e}
	w := httptest.NewRecorder()
	s.savePrice(w, httptest.NewRequest("PUT", "/v1/prices", strings.NewReader(`{"model":"vendor/example","source":"manual","input":3,"output":4,"verified":true}`)))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	prices, err := e.Prices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, price := range prices {
		if price.Model == model && price.Input == 3 && price.Verified && price.Source == "manual" {
			return
		}
	}
	t.Fatal("missing manual price")
}
