package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAstraQualityRequestAndTerminal(t *testing.T) {
	type input struct {
		Type  string `json:"type"`
		Tools []struct {
			Name  string            `json:"name"`
			Tools []json.RawMessage `json:"tools"`
		} `json:"tools"`
	}
	var fixture struct {
		Model     string         `json:"model"`
		Stream    bool           `json:"stream"`
		Store     bool           `json:"store"`
		Input     []input        `json:"input"`
		Reasoning map[string]any `json:"reasoning"`
	}
	must := func(ok bool, msg string) {
		t.Helper()
		if !ok {
			t.Fatal(msg)
		}
	}
	must(json.Unmarshal(astraQualityBody, &fixture) == nil, "invalid fixture")
	must(fixture.Model == astraQualityModel && fixture.Stream && !fixture.Store &&
		fixture.Reasoning["effort"] == "xhigh" && len(fixture.Input) == 3 && fixture.Input[0].Type == "additional_tools", "request contract changed")
	var tools int
	for _, namespace := range fixture.Input[0].Tools {
		tools += len(namespace.Tools)
	}
	must(len(fixture.Input[0].Tools) == 3 && tools == 11, "not the full tool fixture")
	must(!bytes.Contains(astraQualityBody, []byte("/Users/")) &&
		!bytes.Contains(astraQualityBody, []byte("codex://threads/")), "local context leaked")

	art := "```\n" + astraShapeReference + "\n```"
	for _, tc := range []struct {
		name, verdict string
		mode          string
		send          bool
	}{
		{"reference", "pass", "success", true},
		{"shift", "pass", "shift", true},
		{"vertical", "pass", "vertical", true},
		{"complete but wrong", "fail", "wrong", true},
		{"decorated wrong ink", "fail", "other-ink", true},
		{"complete with tool call", "fail", "tool", true},
		{"done message fallback", "pass", "item", true},
		{"text done fallback", "pass", "textdone", true},
		{"delta only despite completion", "error", "delta-only", true},
		{"empty final", "error", "empty", true},
		{"missing end", "error", "missing", true},
		{"terminal error", "error", "error", true},
		{"missing correlation", "inconclusive", "unrelated", true},
		{"gateway route restriction", "not_applicable", "route", true},
		{"compaction only", "not_applicable", "compaction", false},
		{"accelerated only", "not_applicable", "accelerated", false},
		{"upstream 404", "error", "upstream", true},
		{"unsupported gateway", "error", "old", false},
		{"unsupported model", "not_applicable", "unsupported", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer admin-test-secret" {
					t.Error("did not use dedicated admin credential")
				}
				switch r.URL.Path {
				case "/v1/observability/runtime":
					writeJSON(w, 200, map[string]any{"capabilities": map[string]bool{"targeted_responses": tc.mode != "old"}})
				case "/v1/model-channels":
					if r.URL.Query().Get("scope") != "internal" || r.URL.Query().Get("model") != astraQualityModel {
						t.Error("preflight inventory was not scoped")
					}
					rows := []map[string]string{{"provider": "selected", "model": astraQualityModel}}
					if tc.mode == "unsupported" {
						rows[0]["model"] = checkModel
					}
					writeJSON(w, 200, map[string]any{"data": rows})
				case "/v1/channel-settings":
					effective := map[string]any{}
					if tc.mode == "compaction" {
						effective["only_request_types"] = []string{"compaction"}
					}
					if tc.mode == "accelerated" {
						effective["preferences"] = map[string]bool{"ultrafast_only": true}
					}
					writeJSON(w, 200, map[string]any{"provider": r.URL.Query().Get("provider"), "effective": effective})
				case "/v1/responses":
					calls.Add(1)
					body, _ := io.ReadAll(r.Body)
					if r.Method != "POST" || r.Header.Get("X-Uni-API-Provider") != "selected" ||
						r.Header.Get("X-Uni-API-Probe-Unconfigured-Model") != "" || !bytes.Equal(body, astraQualityBody) {
						t.Error("expected exactly the fixed, targeted request")
					}
					if tc.mode == "route" || tc.mode == "upstream" {
						message := "upstream 404"
						if tc.mode == "route" {
							message = "No available providers at the moment: " + astraQualityModel
						}
						writeJSON(w, 404, map[string]any{"error": map[string]string{"message": message}})
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					if tc.mode != "unrelated" {
						w.Header().Set("X-Request-ID", r.Header.Get("X-Request-ID"))
					}
					send := func(event map[string]any) { fmt.Fprintf(w, "data: %s\n\n", mustJSON(event)) }
					send(map[string]any{"type": "response.output_text.delta", "delta": art})
					if tc.mode == "missing" {
						return
					}
					if tc.mode == "error" {
						send(map[string]any{"type": "response.error"})
						return
					}
					reply := art
					if tc.mode == "shift" {
						reply = "\n         " + strings.ReplaceAll(astraShapeReference, "\n", "\n         ")
					} else if tc.mode == "vertical" {
						lines := strings.Split(astraShapeReference, "\n")
						reply = strings.Join(shapeSlice(lines, 0, 26), "\n") + "\n\n" + strings.Join(shapeSlice(lines, 26, 80), "\n")
					} else if tc.mode == "wrong" {
						reply = "admin-test-secret"
					} else if tc.mode == "other-ink" {
						reply = strings.Replace(art, "##", "##x", 1)
					}
					item := map[string]any{"type": "message", "role": "assistant", "status": "completed",
						"content": []any{map[string]any{"type": "output_text", "text": reply}}}
					output := []any{item}
					switch tc.mode {
					case "tool":
						output = append(output, map[string]string{"type": "function_call", "name": "not-executed"})
					case "item":
						send(map[string]any{"type": "response.output_item.done", "item": item})
						output = nil
					case "textdone":
						send(map[string]any{"type": "response.output_text.done", "text": art})
						output = nil
					case "delta-only":
						output = nil
					case "empty":
						output = []any{map[string]any{"type": "message", "role": "assistant"}}
					}
					send(map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed", "output": output}})
				default:
					t.Error("unexpected outbound request")
					w.WriteHeader(500)
				}
			}))
			defer gateway.Close()
			out := runAstraQuality(context.Background(), controlSource{sourceView: sourceView{ID: "one", Base: gateway.URL}, Key: "observer", ConfigKey: "admin-test-secret"}, "selected")
			if out.Verdict != tc.verdict || (calls.Load() == 1) != tc.send {
				t.Fatalf("got verdict=%s message=%s calls=%d", out.Verdict, out.Message, calls.Load())
			}
			if strings.Contains(mustJSON(out), "admin-test-secret") || strings.Contains(mustJSON(out), "additional_tools") {
				t.Fatal("unexpected upstream data in evidence")
			}
			if (out.Shape != nil) != (out.Verdict == "pass" || out.Verdict == "fail") {
				t.Fatal("only completed replies have score evidence")
			}
		})
	}
}

func TestAstraQualityReplayCorpus(t *testing.T) {
	path := os.Getenv("ASTRA_REPLAY_FIXTURE")
	if path == "" {
		t.Skip("private replay evidence not in source control")
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	counts := map[string]int{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var row struct {
			HTTP                    int
			Text, Terminal, Variant string
			ResponseStatus          string
			Error                   struct{ Category string }
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal("invalid row")
		}
		if row.Variant != "full" {
			continue
		}
		shape := scoreAstraShape(row.Text)
		switch {
		case row.HTTP == 404 && row.Error.Category == "no_matching_channel":
			counts["not_applicable"]++
		case row.HTTP != 200 || row.Terminal != "response.completed" || row.ResponseStatus != "completed" || strings.TrimSpace(row.Text) == "":
			counts["error"]++
		case shape.OnlyHash && shape.Score >= astraShapeCutoff:
			counts["pass"]++
		default:
			counts["fail"]++
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if counts["pass"] != 49 || counts["fail"] != 39 || counts["error"] != 11 || counts["not_applicable"] != 8 {
		t.Fatalf("replay diverges from reviewed report: %+v", counts)
	}
}

func TestAstraQualityDurableQueueAndHistoryIsolation(t *testing.T) {
	dsn := os.Getenv("TEST_CONTROL_DATABASE_URL")
	if dsn == "" {
		t.Skip("local PostgreSQL required")
	}
	ctx := context.Background()
	store, err := newControlStore(dsn, strings.Repeat("m", 32))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var calls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/observability/runtime":
			writeJSON(w, 200, map[string]any{"capabilities": map[string]bool{"targeted_responses": true}})
		case "/v1/model-channels":
			writeJSON(w, 200, map[string]any{"data": []map[string]string{{"provider": "same", "model": astraQualityModel}}})
		case "/v1/responses":
			calls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Request-ID", r.Header.Get("X-Request-ID"))
			if calls.Load() > 1 {
				fmt.Fprint(w, "data: {\"type\":\"response.incomplete\"}\n\n")
				return
			}
			out := map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed",
				"output": []any{map[string]any{"type": "message", "role": "assistant",
					"content": []any{map[string]string{"type": "output_text", "text": astraShapeReference}}}}}}
			fmt.Fprintf(w, "data: %s\n\n", mustJSON(out))
		}
	}))
	defer gateway.Close()
	src := "astra-quality-" + randomID()
	_, err = store.saveSource(ctx, controlSource{sourceView: sourceView{ID: src, Name: src, Base: gateway.URL}, Key: "credential"}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.ExecContext(ctx, `DELETE FROM console_sources WHERE id=$1`, src)
	token, err := store.newSession(ctx, "astra-quality-test")
	if err != nil {
		t.Fatal(err)
	}
	service, _ := NewService(stateTestEngine(t), Config{Upstream: gateway.URL})
	service.control = store
	request := func(method, path string, body string, auth bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if auth {
			r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: token})
		}
		w := httptest.NewRecorder()
		service.Handler().ServeHTTP(w, r)
		return w
	}
	path := "/v1/model-quality-checks"
	body := mustJSON(map[string]any{"targets": []astraQualityTarget{{src, "same"}, {src, "same"}}})
	if w := request("POST", path, body, false); w.Code != 401 {
		t.Fatalf("unauthenticated status=%d", w.Code)
	}
	for _, want := range []string{`"queued":1`, `"queued":0`} {
		if w := request("POST", path, body, true); w.Code != 202 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("queue status=%d body=%s", w.Code, w.Body.String())
		}
	}
	read := func() astraQualityRow {
		t.Helper()
		w := request("GET", path, "", true)
		var result struct{ Data []astraQualityRow }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatalf("get status=%d body=%s", w.Code, w.Body.String())
		}
		for _, row := range result.Data {
			if row.Source == src {
				return row
			}
		}
		t.Fatal("missing current source")
		return astraQualityRow{}
	}
	if state := read(); state.State != "queued" || state.Result != nil {
		t.Fatalf("unexpected queued state: %+v", state)
	}
	if !service.configuredCheckOne(ctx) {
		t.Fatal("worker did not claim job")
	}
	if state := read(); state.State != "done" || state.Result == nil || state.Result.Verdict != "pass" ||
		state.History != (qualitySummary{Total: 1, Successful: 1, Passed: 1}) {
		t.Fatalf("unexpected result: %+v", state)
	}
	if w := request("POST", path, body, true); w.Code != 202 {
		t.Fatalf("rerun status=%d", w.Code)
	}
	if state := read(); state.State != "queued" || state.Result == nil || state.Result.Verdict != "pass" {
		t.Fatalf("rerun did not retain last result: %+v", state)
	}
	if !service.configuredCheckOne(ctx) || calls.Load() != 2 {
		t.Fatalf("expected one request per run, got %d", calls.Load())
	}
	if state := read(); state.Result == nil || state.Result.Verdict != "error" ||
		state.History != (qualitySummary{Total: 2, Successful: 1, Passed: 1}) {
		t.Fatalf("unexpected error result: %+v", state)
	}

	history := "/v1/sources/" + src + "/channel-checks/history?provider=same"
	if w := request("GET", history+"&model="+astraQualityModel+"&before=0", "", true); w.Code != 400 {
		t.Fatalf("invalid cursor status=%d", w.Code)
	}
	if w := request("GET", history+"&model="+astraQualityModel, "", true); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"total":2`) || !strings.Contains(w.Body.String(), astraQualityRule) {
		t.Fatalf("new history status=%d body=%s", w.Code, w.Body.String())
	}
	if w := request("GET", history, "", true); w.Code != 200 || !strings.Contains(w.Body.String(), `"total":0`) {
		t.Fatalf("legacy history contaminated: status=%d body=%s", w.Code, w.Body.String())
	}
}
