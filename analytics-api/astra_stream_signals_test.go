package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAstraStreamSignalFields(t *testing.T) {
	if astraRequested098 {
		t.Fatal("unexpected sampling override on the fixed probe")
	}
	for _, tc := range []struct {
		top, access, wantTop, wantAccess string
		hit, null                        bool
	}{
		{"0.98", `{"cyber":"standard"}`, "0.98", "standard", true, false},
		{`"0.98"`, "", `"0.98"`, "missing", true, false},
		{"98e-2", "null", "0.98", "null", true, true},
		{"0.9800", "{}", "0.98", "other", true, false},
		{"1.0", "null", "1", "null", false, true},
		{"1", `{"cyber":"standard"}`, "1", "standard", false, false},
		{`"1.0"`, "", `"1.0"`, "missing", false, false},
		{"", "", "missing", "missing", false, false},
		{"null", `{"cyber":null}`, "null", "other", false, false},
		{`"0.980"`, `"null"`, "other", "other", false, false},
		{"0.98000000000000001", `{"cyber":"private"}`, "other", "other", false, false},
		{`"private"`, `["private"]`, "other", "other", false, false},
	} {
		var tracker astraStreamTracker
		if !tracker.observe("response.completed", "private", json.RawMessage(tc.top), json.RawMessage(tc.access)) {
			t.Fatal("unexpected correlation failure")
		}
		s := tracker.signals
		if s.Hit098 != tc.hit || s.ExplicitNull != tc.null || len(s.Events) != 1 ||
			s.Events[0] != (astraSignalEvent{"completed", tc.wantTop, tc.wantAccess}) || strings.Contains(mustJSON(s), "private") {
			t.Errorf("unexpected signal for %q/%q: %+v", tc.top, tc.access, s)
		}
	}
}

func TestAstraStreamSignalsAcrossEvents(t *testing.T) {
	const created = "event: response.created\ndata: " + `{"response":{"id":"private","top_p":0.98,"access_programs":{"cyber":"standard"}}}` + "\n\n"
	const progress = "data: " + `{"type":"response.in_progress","response":{"id":"private","top_p":"0.98","access_programs":null}}` + "\n\n"
	const completed = "data: " + `{"type":"response.completed","response":{"id":"private","status":"completed","top_p":1.0,"access_programs":{"cyber":"standard"},"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"bad drawing"}]}]}}` + "\n\n"
	const done = "data: " + `{"type":"response.done","response":{"top_p":0.98}}` + "\n\n"
	for _, tc := range []struct {
		name, body, verdict string
		events              int
		hit, null           bool
	}{
		{"creation retained", created + completed, "fail", 2, true, false},
		{"completion only", strings.Replace(completed, "1.0", "0.98", 1), "fail", 1, true, false},
		{"both during progress", strings.Repeat(progress, 100) + completed, "fail", 2, true, true},
		{"later progress hits", strings.ReplaceAll(progress, "0.98", "1") + progress + completed, "fail", 3, true, true},
		{"clean", completed, "fail", 1, false, false},
		{"truncated", created, "error", 1, true, false},
		{"done alone", done, "error", 1, true, false},
		{"failed", "data: " + `{"type":"response.failed","response":{"access_programs":null}}`, "error", 1, false, true},
		{"incomplete", created + "data: " + `{"type":"response.incomplete","response":{}}`, "error", 2, true, false},
		{"mixed IDs", created + strings.Replace(completed, "private", "another", 1), "inconclusive", 0, false, false},
		{"duplicate creation", created + created + completed, "inconclusive", 0, false, false},
		{"unrelated event", "data: " + `{"type":"response.output_item.added","response":{"access_programs":null}}` + "\n\n" + completed, "fail", 1, false, false},
		{"http 503", "", "error", 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var requests atomic.Int32
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/channel-settings" {
					writeJSON(w, 200, map[string]any{"provider": "probe", "effective": map[string]any{}})
					return
				}
				requests.Add(1)
				if tc.body == "" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("X-Request-ID", r.Header.Get("X-Request-ID"))
				fmt.Fprint(w, tc.body)
			}))
			defer gateway.Close()
			source := controlSource{sourceView: sourceView{Base: gateway.URL}, Key: "secret"}
			out := runAstraQuality(context.Background(), astraQualityTarget{"test", "probe"}, astraQualityModel63, func() (astraQualityRoutes, string) {
				return astraQualityRoutes{source: source, providers: map[string]bool{"probe": true}}, ""
			})
			s := out.StreamSignals
			if requests.Load() != 1 || out.Verdict != tc.verdict || strings.Contains(mustJSON(out), "private") ||
				(s == nil) != (tc.events == 0) || s != nil && (len(s.Events) != tc.events || s.Hit098 != tc.hit || s.ExplicitNull != tc.null) {
				t.Fatalf("requests=%d verdict=%s signals=%+v", requests.Load(), out.Verdict, s)
			}
		})
	}
}
