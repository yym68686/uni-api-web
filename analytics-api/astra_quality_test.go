package main

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

//go:embed quality_fixtures/hanzi-style-variation.txt
var astraShapeStyleVariation string

func TestAstraShapeWrongGlyphs(t *testing.T) {
	lines := strings.Split(strings.TrimRight(astraShapeReference, "\n"), "\n")
	left, right := shapeSlice(lines, 0, 26), shapeSlice(lines, 26, 80)
	for _, test := range []struct {
		name string
		a, b []string
	}{
		{"duplicate first glyph", left, left},
		{"duplicate second glyph", right, right},
		{"swapped glyphs", right, left},
		{"truncated drawing", left[:12], right[:12]},
	} {
		t.Run(test.name, func(t *testing.T) {
			var art strings.Builder
			for i, line := range test.a {
				fmt.Fprintf(&art, "%-32s%s\n", line, test.b[i])
			}
			if score := scoreAstraShape(art.String()).Score; score >= astraShapeCutoff {
				t.Fatalf("wrong drawing passed with score %.3f", score)
			}
		})
	}
}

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
	var original, next map[string]json.RawMessage
	must(json.Unmarshal(astraQualityBody, &original) == nil && json.Unmarshal(astraQualityBody63, &next) == nil, "invalid versioned fixture")
	must(string(next["model"]) == `"`+astraQualityModel63+`"`, "wrong model in 6.3 fixture")
	delete(original, "model")
	delete(next, "model")
	var a, b map[string]any
	_ = json.Unmarshal([]byte(mustJSON(original)), &a)
	_ = json.Unmarshal([]byte(mustJSON(next)), &b)
	must(mustJSON(a) == mustJSON(b), "6.3 fixture changed more than model")

	art := "```\n" + astraShapeReference + "\n```"
	for _, model := range []string{astraQualityModel, astraQualityModel63} {
		fixture := astraQualityBody
		if model == astraQualityModel63 {
			fixture = astraQualityBody63
		}
		for _, tc := range []struct {
			name, verdict string
			mode          string
			send          bool
		}{
			{"reference", "pass", "success", true},
			{"shift", "pass", "shift", true},
			{"stroke style variation", "pass", "style", true},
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
			{"gateway rejects observation credential", "error", "forbidden", true},
			{"gateway route restriction", "not_applicable", "route", true},
			{"route miss for another model", "error", "other-route", true},
			{"compaction only", "not_applicable", "compaction", false},
			{"accelerated only", "not_applicable", "accelerated", false},
			{"upstream 404", "error", "upstream", true},
			{"unsupported gateway", "error", "old", false},
			{"unsupported model", "not_applicable", "unsupported", false},
		} {
			t.Run(model+"/"+tc.name, func(t *testing.T) {
				var calls atomic.Int32
				gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					wantAuth := "Bearer admin-test-secret"
					if r.URL.Path == "/v1/responses" {
						calls.Add(1)
						wantAuth = "Bearer observer-test-secret"
					}
					if r.Header.Get("Authorization") != wantAuth {
						t.Errorf("wrong credential role for %s", r.URL.Path)
						w.WriteHeader(http.StatusForbidden)
						return
					}
					switch r.URL.Path {
					case "/v1/observability/runtime":
						writeJSON(w, 200, map[string]any{"capabilities": map[string]bool{"targeted_responses": tc.mode != "old"}})
					case "/v1/model-channels":
						if r.URL.Query().Get("scope") != "internal" || r.URL.Query().Get("model") != model {
							t.Error("preflight inventory was not scoped")
						}
						rows := []map[string]string{{"provider": "selected", "model": model}}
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
						body, _ := io.ReadAll(r.Body)
						if r.Method != "POST" || r.Header.Get("X-Uni-API-Provider") != "selected" ||
							r.Header.Get("X-Uni-API-Probe-Unconfigured-Model") != "" || !bytes.Equal(body, fixture) {
							t.Error("expected exactly the fixed, targeted request")
						}
						if tc.mode == "forbidden" {
							w.WriteHeader(http.StatusForbidden)
							return
						}
						if tc.mode == "route" || tc.mode == "upstream" || tc.mode == "other-route" {
							message := "upstream 404"
							if tc.mode == "route" {
								message = "No available providers at the moment: " + model
							} else if tc.mode == "other-route" {
								message = "No available providers at the moment: " + checkModel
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
						} else if tc.mode == "style" {
							reply = "```text\n" + astraShapeStyleVariation + "```"
						} else if tc.mode == "vertical" {
							lines := strings.Split(astraShapeReference, "\n")
							reply = strings.Join(shapeSlice(lines, 0, 26), "\n") + "\n\n" + strings.Join(shapeSlice(lines, 26, 80), "\n")
						} else if tc.mode == "wrong" {
							reply = "observer-test-secret"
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
				ctx := context.Background()
				out := runAstraQuality(ctx, astraQualityTarget{"one", "selected"}, model, func() (astraQualityRoutes, string) {
					return loadAstraQualityRoutes(ctx, controlSource{sourceView: sourceView{ID: "one", Base: gateway.URL}, Key: "observer-test-secret", ConfigKey: "admin-test-secret"}, model)
				})
				if out.Model != model || out.Verdict != tc.verdict || (calls.Load() == 1) != tc.send {
					t.Fatalf("got verdict=%s message=%s calls=%d", out.Verdict, out.Message, calls.Load())
				}
				if tc.mode == "forbidden" && out.Message != "检测请求返回 HTTP 403" {
					t.Fatalf("wrong error for forbidden response: %s", out.Message)
				}
				if strings.Contains(mustJSON(out), "observer-test-secret") || strings.Contains(mustJSON(out), "additional_tools") {
					t.Fatal("unexpected upstream data in evidence")
				}
				if (out.Shape != nil) != (out.Verdict == "pass" || out.Verdict == "fail") {
					t.Fatal("only completed replies have score evidence")
				}
			})
		}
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
	if counts["pass"]+counts["fail"] != 88 || counts["pass"] == 0 || counts["fail"] == 0 || counts["error"] != 11 || counts["not_applicable"] != 8 {
		t.Fatalf("replay diverges from reviewed report: %+v", counts)
	}
}

func TestAstraQualityDurableQueueAndHistoryIsolation(t *testing.T) {
	ctx := context.Background()
	store, err := newControlStore(isolatedControlTestDSN(t), strings.Repeat("m", 32))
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
			writeJSON(w, 200, map[string]any{"data": []map[string]string{{"provider": "same", "model": r.URL.Query().Get("model")}}})
		case "/v1/responses":
			calls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Request-ID", r.Header.Get("X-Request-ID"))
			var probe struct{ Model string }
			if err := json.NewDecoder(r.Body).Decode(&probe); err != nil {
				t.Error(err)
			}
			if probe.Model == astraQualityModel && calls.Load() > 1 {
				fmt.Fprint(w, "data: {\"type\":\"response.incomplete\"}\n\n")
				return
			}
			fmt.Fprint(w, "data: "+`{"type":"response.created","response":{"top_p":0.98,"access_programs":{"cyber":"standard"}}}`+"\n\n")
			out := map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed", "top_p": 1,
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
	read := func(path string) astraQualityRow {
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
	if state := read(path); state.State != "queued" || state.Result != nil {
		t.Fatalf("unexpected queued state: %+v", state)
	}
	runOne := func() {
		t.Helper()
		jobs, err := service.claimAstraQuality(ctx)
		if err != nil || len(jobs) != 1 || jobs[0].Source != src {
			t.Fatalf("expected one claimed job: %v, %v", jobs, err)
		}
		service.executeAstraQuality(ctx, jobs[0], func() (astraQualityRoutes, string) {
			source, err := store.source(ctx, src)
			if err != nil {
				t.Fatal(err)
			}
			return loadAstraQualityRoutes(ctx, source, jobs[0].model)
		})
	}
	runOne()
	if state := read(path); state.State != "done" || state.Result == nil || state.Result.Verdict != "pass" || state.Result.StreamSignals != nil ||
		state.History != (qualitySummary{Total: 1, Successful: 1, Passed: 1}) {
		t.Fatalf("unexpected result: %+v", state)
	}
	if w := request("POST", path, body, true); w.Code != 202 {
		t.Fatalf("rerun status=%d", w.Code)
	}
	if state := read(path); state.State != "queued" || state.Result == nil || state.Result.Verdict != "pass" {
		t.Fatalf("rerun did not retain last result: %+v", state)
	}
	runOne()
	if calls.Load() != 2 {
		t.Fatalf("expected one request per run, got %d", calls.Load())
	}
	if state := read(path); state.Result == nil || state.Result.Verdict != "error" ||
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
	if w := request("POST", astraQualityPath63, body, false); w.Code != 401 {
		t.Fatalf("6.3 unauthenticated status=%d", w.Code)
	}
	if w := request("POST", astraQualityPath63, body, true); w.Code != 202 || !strings.Contains(w.Body.String(), `"queued":1`) {
		t.Fatalf("6.3 queue status=%d body=%s", w.Code, w.Body.String())
	}
	if state := read(astraQualityPath63); state.State != "queued" || state.Result != nil {
		t.Fatalf("6.3 borrowed previous version's state: %+v", state)
	}
	runOne()
	if state := read(astraQualityPath63); state.State != "done" || state.Result == nil || state.Result.Model != astraQualityModel63 ||
		state.Result.StreamSignals == nil || !state.Result.StreamSignals.Hit098 || state.Result.StreamSignals.ExplicitNull ||
		state.History != (qualitySummary{Total: 1, Successful: 1, Passed: 1}) {
		t.Fatalf("unexpected 6.3 result: %+v", state)
	}
	if state := read(path); state.Result == nil || state.Result.Verdict != "error" || state.History.Total != 2 || calls.Load() != 3 {
		t.Fatalf("6.2 changed or request replayed: %+v calls=%d", state, calls.Load())
	}
	if w := request("GET", history+"&model="+astraQualityModel63, "", true); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"hit_098":true`) ||
		!strings.Contains(w.Body.String(), `"total":1`) || !strings.Contains(w.Body.String(), astraQualityModel63) || strings.Contains(w.Body.String(), astraQualityModel) {
		t.Fatalf("6.3 history status=%d body=%s", w.Code, w.Body.String())
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE console_configured_checks
 SET state='running',deadline=now()-interval '1 second' WHERE source_id=$1`, src); err != nil {
		t.Fatal(err)
	}
	if jobs, err := service.claimAstraQuality(ctx); err != nil || len(jobs) != 0 {
		t.Fatalf("expired running job was eligible for replay: %v, %v", jobs, err)
	}
	var state string
	for _, model := range []string{astraQualityModel, astraQualityModel63} {
		if err := store.db.QueryRowContext(ctx, `SELECT state FROM console_configured_checks WHERE source_id=$1 AND model=$2`, src, model).Scan(&state); err != nil || state != "interrupted" {
			t.Fatalf("expired %s job was not marked interrupted: state=%q err=%v", model, state, err)
		}
	}
}

func TestAstraQualityDispatchesAllChannelsWithoutWaitingForReplies(t *testing.T) {
	store, err := newControlStore(isolatedControlTestDSN(t), strings.Repeat("m", 32))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	const n = 80
	started := make(chan string, n*2)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	releaseCatalog := make(chan struct{})
	unblockCatalog := sync.OnceFunc(func() { close(releaseCatalog) })
	var preflights [2]atomic.Int32
	reply := mustJSON(map[string]any{"type": "response.completed", "response": map[string]any{
		"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant",
			"content": []any{map[string]string{"type": "output_text", "text": astraShapeReference}}}}}})
	for site := range 2 {
		src := fmt.Sprintf("site-%d", site)
		var channels []map[string]string
		for i := range n/2 + 1 {
			channels = append(channels, map[string]string{"provider": fmt.Sprintf("channel-%02d", i), "model": astraQualityModel})
		}
		gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/observability/runtime":
				writeJSON(w, 200, map[string]any{"capabilities": map[string]bool{"targeted_responses": true}})
			case "/v1/model-channels":
				preflights[site].Add(1)
				if site == 0 {
					select {
					case <-releaseCatalog:
					case <-r.Context().Done():
						return
					}
				}
				writeJSON(w, 200, map[string]any{"data": channels})
			case "/v1/channel-settings":
				writeJSON(w, 200, map[string]any{"provider": r.URL.Query().Get("provider"), "effective": map[string]any{}})
			case "/v1/responses":
				select {
				case started <- src + "/" + r.Header.Get("X-Uni-API-Provider"):
				case <-r.Context().Done():
					return
				}
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("X-Request-ID", r.Header.Get("X-Request-ID"))
				fmt.Fprintf(w, "data: %s\n\n", reply)
			default:
				t.Errorf("unexpected gateway path %s", r.URL.Path)
				http.NotFound(w, r)
			}
		}))
		defer gateway.Close()
		if _, err := store.saveSource(ctx, controlSource{sourceView: sourceView{ID: src, Name: src, Base: gateway.URL}, Key: "test-key"}, false); err != nil {
			t.Fatal(err)
		}
	}
	service := &Service{control: store}
	token, err := store.newSession(ctx, "astra-parallel")
	if err != nil {
		t.Fatal(err)
	}
	queue := func(targets []astraQualityTarget, want int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/v1/model-quality-checks", strings.NewReader(mustJSON(map[string]any{"targets": targets}))).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: token})
		w := httptest.NewRecorder()
		service.queueAstraQuality(w, r)
		var receipt struct{ Queued int }
		if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil || w.Code != 202 || receipt.Queued != want {
			t.Fatalf("queue response: code=%d body=%s", w.Code, w.Body.String())
		}
	}
	targets := make([]astraQualityTarget, 0, n)
	for i := range n {
		targets = append(targets, astraQualityTarget{fmt.Sprintf("site-%d", i%2), fmt.Sprintf("channel-%02d", i/2)})
	}
	queue(targets, n)
	if service.configuredCheckOne(ctx) {
		t.Fatal("ordinary worker consumed a model-quality job")
	}
	worker := func() <-chan struct{} {
		done := make(chan struct{})
		go func() { defer close(done); service.astraQualityLoop(ctx) }()
		return done
	}
	stop := func(done <-chan struct{}) {
		unblockCatalog()
		unblock()
		cancel()
		select {
		case <-done:
		case <-time.After(6 * time.Second):
			t.Error("Astra dispatcher did not stop")
		}
	}
	one := worker()
	defer stop(one)
	seen := make(map[string]bool, n+1)
	awaitStarts := func(count int) {
		t.Helper()
		for len(seen) < count {
			select {
			case id := <-started:
				if seen[id] {
					t.Fatalf("duplicate upstream request for %s", id)
				}
				seen[id] = true
			case <-ctx.Done():
				t.Fatalf("only %d of %d channels started while upstream replies were blocked", len(seen), count)
			}
		}
	}
	awaitStarts(n / 2)
	for id := range seen {
		if !strings.HasPrefix(id, "site-1/") {
			t.Fatalf("site-0 sent a request before its independent catalog returned: %s", id)
		}
	}
	unblockCatalog()
	awaitStarts(n)
	if preflights[0].Load() != 1 || preflights[1].Load() != 1 {
		t.Fatalf("expected one shared catalog read per source, got %d and %d", preflights[0].Load(), preflights[1].Load())
	}
	// An extra batch must start while all prior probes are still in flight,
	// even if another dispatcher polls the same database.
	two := worker()
	defer stop(two)
	queue(targets, 0)
	queue([]astraQualityTarget{{"site-0", fmt.Sprintf("channel-%02d", n/2)}}, 1)
	awaitStarts(n + 1)
	unblock()
	for {
		var finished, history int
		err := store.db.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM console_configured_checks WHERE kind=$1 AND state='done'),
 (SELECT count(*) FROM console_model_quality_history WHERE rule=$1 AND verdict='pass')`, astraQualityRule).Scan(&finished, &history)
		if err != nil {
			t.Fatal(err)
		}
		if finished == n+1 && history == n+1 {
			break
		}
		if !waitStartup(ctx, 20*time.Millisecond) {
			t.Fatalf("only %d completed jobs and %d passing results", finished, history)
		}
	}
	select {
	case extra := <-started:
		t.Fatalf("unexpected extra upstream request: %s", extra)
	default:
	}
}

func TestAstraQualityRescoreStoredHistory(t *testing.T) {
	ctx := context.Background()
	store, err := newControlStore(isolatedControlTestDSN(t), strings.Repeat("m", 32))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const source = "astra-rescore-test"
	_, err = store.saveSource(ctx, controlSource{sourceView: sourceView{ID: source, Name: source, Base: "https://example.com"}, Key: "fixture"}, false)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, model, rule, message string
		onlyHash, successful       bool
		version                    int
		want                       string
	}{
		{"63", astraQualityModel63, astraQualityRule, astraShapeBelowThreshold, true, true, 0, "pass"},
		{"62", astraQualityModel, astraQualityRule, astraShapeBelowThreshold, true, true, 0, "pass"},
		{"tool", astraQualityModel63, astraQualityRule, "回复包含工具调用", true, true, 0, "fail"},
		{"other ink", astraQualityModel63, astraQualityRule, astraShapeBelowThreshold, false, true, 0, "fail"},
		{"other rule", astraQualityModel63, "other-rule", astraShapeBelowThreshold, true, true, 0, "fail"},
		{"updated", astraQualityModel63, astraQualityRule, astraShapeBelowThreshold, true, true, astraShapeVersion, "fail"},
		{"interrupted", astraQualityModel63, astraQualityRule, "检测中断，请重新检测", true, false, 0, "interrupted"},
	}
	for _, tc := range cases {
		verdict := "fail"
		if !tc.successful {
			verdict = "interrupted"
		}
		result := ChannelCheck{Verdict: verdict, Model: tc.model, Text: astraShapeStyleVariation, Message: tc.message,
			CheckedAt: 123, RequestID: tc.name, Shape: &shapeEvidence{Score: .787, OnlyHash: tc.onlyHash, Threshold: .8, Version: tc.version}}
		_, err := store.db.ExecContext(ctx, `INSERT INTO console_model_quality_history
 (check_id,source_id,provider,model,rule,checked_at,deadline,verdict,successful,result)
 VALUES($1,$2,'example',$3,$4,123,now(),$5,$6,$7)`, tc.name, source, tc.model, tc.rule, verdict, tc.successful, mustJSON(result))
		if err != nil {
			t.Fatal(err)
		}
	}
	if count, err := store.rescoreAstraHistoryBatch(ctx); err != nil || count != 2 {
		t.Fatalf("first batch updated %d rows: %v", count, err)
	}
	if count, err := store.rescoreAstraHistoryBatch(ctx); err != nil || count != 0 {
		t.Fatalf("repeated batch updated %d rows: %v", count, err)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var verdict string
			var successful bool
			var raw []byte
			err := store.db.QueryRowContext(ctx, `SELECT verdict,successful,result FROM console_model_quality_history WHERE check_id=$1`, tc.name).
				Scan(&verdict, &successful, &raw)
			if err != nil {
				t.Fatal(err)
			}
			var saved ChannelCheck
			if err := json.Unmarshal(raw, &saved); err != nil {
				t.Fatal(err)
			}
			score, version, message := .787, tc.version, tc.message
			if tc.want == "pass" {
				score, version, message = .813, astraShapeVersion, ""
			}
			if verdict != tc.want || successful != tc.successful || saved.Verdict != tc.want ||
				saved.Message != message || saved.Shape == nil || saved.Shape.Version != version || saved.Shape.Score != score ||
				saved.RequestID != tc.name || saved.CheckedAt != 123 || saved.Text != astraShapeStyleVariation {
				t.Fatalf("unexpected row verdict=%s successful=%t result=%s", verdict, successful, raw)
			}
		})
	}
}
