package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChannelRemarksPersistenceAndConflict(t *testing.T) {
	store, err := newControlStore(isolatedControlTestDSN(t), strings.Repeat("m", 32))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.db.Exec(`INSERT INTO console_sources(id,name,base,encrypted_key) VALUES
		('east','华东','https://east.example','unused'),('west','华西','https://west.example','unused')`); err != nil {
		t.Fatal(err)
	}
	session, err := store.newSession(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{control: store}
	handler := service.Handler()
	call := func(method, body, token, origin string, status int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, "https://console.example/v1/channel-remarks", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		if token != "" {
			request.AddCookie(&http.Cookie{Name: "uni_console_session", Value: token})
		}
		if origin != "" {
			request.Header.Set("Origin", origin)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("%s: got %d, want %d: %s", method, response.Code, status, response.Body)
		}
		return response
	}
	const provider = "same/provider"
	latest := channelRemark{SourceID: "east", Provider: provider, Remark: "运维备注\n📝"}
	call("GET", "", "", "", 401)
	call("PUT", mustJSON(latest), "", "", 401)
	call("PUT", mustJSON(latest), session, "https://other.example", 403)
	if got := call("GET", "", session, "", 200).Body.String(); !strings.Contains(got, `"data":[]`) {
		t.Fatalf("initial list: %s", got)
	}
	put := func(entry channelRemark, wantStatus int) channelRemark {
		t.Helper()
		response := call("PUT", mustJSON(entry), session, "", wantStatus)
		var actual channelRemark
		if wantStatus == 200 {
			if err := json.Unmarshal(response.Body.Bytes(), &actual); err != nil {
				t.Fatal(err)
			}
			entry.Revision++
			if actual != entry {
				t.Fatalf("receipt = %+v, want %+v", actual, entry)
			}
		}
		return actual
	}
	put(channelRemark{SourceID: "east", Provider: provider, Remark: strings.Repeat("📝", 1001)}, 400)
	put(channelRemark{SourceID: "missing", Provider: provider, Remark: "不存在"}, 404)
	latest = put(latest, 200)
	west := put(channelRemark{SourceID: "west", Provider: provider, Remark: "另一来源"}, 200)
	stale := latest
	latest.Remark = strings.Repeat("📝", 1000)
	latest = put(latest, 200)
	put(stale, 409)
	latest.Remark = ""
	latest = put(latest, 200)
	put(channelRemark{SourceID: "east", Provider: provider, Remark: "旧页面的首次添加"}, 409)
	handler = (&Service{control: store}).Handler()
	var result struct{ Data []channelRemark }
	if err := json.Unmarshal(call("GET", "", session, "", 200).Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	bySource := make(map[string]channelRemark)
	for _, entry := range result.Data {
		bySource[entry.SourceID] = entry
	}
	if len(bySource) != 2 || bySource["east"] != latest || bySource["west"] != west {
		t.Fatalf("persisted notes = %+v", bySource)
	}
}
