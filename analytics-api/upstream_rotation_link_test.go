package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ROTATION_GATEWAY_TEST_BIN is the absolute path produced by
// cargo test --locked --lib --no-run in the gateway repository. This fixture
// only uses loopback HTTP, synthetic secrets and an isolated PostgreSQL schema.
func TestUpstreamRotationTwoProcesses(t *testing.T) {
	binary := os.Getenv("ROTATION_GATEWAY_TEST_BIN")
	if binary == "" {
		t.Skip("opt-in cross-repository integration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	var v1, v2, wrong, catalogs atomic.Int64
	hold := make(chan struct{})
	release := sync.OnceFunc(func() { close(hold) })
	site := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if key != rotationOriginal && key != "candidate-fixture-key" {
			wrong.Add(1)
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/v1/models" {
			catalogs.Add(1)
			writeJSON(w, 200, map[string]any{"data": []any{map[string]string{"id": "standard"}}})
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			wrong.Add(1)
			http.NotFound(w, r)
			return
		}
		if key == rotationOriginal {
			v1.Add(1)
		} else {
			v2.Add(1)
		}
		var request struct {
			Stream bool `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		if request.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"fixture\",\"object\":\"chat.completion.chunk\",\"model\":\"standard\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"before\"}}]}\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-hold:
			case <-ctx.Done():
				return
			}
			fmt.Fprint(w, "data: {\"id\":\"fixture\",\"object\":\"chat.completion.chunk\",\"model\":\"standard\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"after\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"reply","model":"standard","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	ca := configureUpstreamTestTLS(t, site)
	site.StartTLS()
	defer site.Close()
	defer release()
	cert := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca}), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := newControlStore(isolatedControlTestDSN(t), strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := &Service{control: store, cfg: Config{AdminUsername: "operator"}, engine: postgresTestEngine(t)}
	f := &upstreamFixture{t: t, s: s, source: "source", owner: "operator"}
	sources := []string{}
	for range 2 {
		ln, e := net.Listen("tcp", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		sources = append(sources, ln.Addr().String())
		ln.Close()
	}
	base := "http://" + sources[0]
	t.Setenv("ROTATION_STRICT_ROLES", "false")
	if _, err = store.saveSource(ctx, controlSource{sourceView: sourceView{ID: f.source, Name: "Gateway", Base: base}, Key: "fixture-owner"}, false); err != nil {
		t.Fatal(err)
	}
	config := json.RawMessage(fmt.Sprintf(`{"schema":1,"base":{"providers":[{"provider":"chat","base_url":"%s/v1/chat/completions","api":"origin-fixture-key","model":["standard"]}],"api_keys":[{"api":"fixture-owner","role":"admin","model":["chat/*"]},{"api":"fixture-client","model":["chat/*"]}]},"controls":{"version":2}}`, site.URL))
	published, err := store.saveManagedConfig(ctx, f.source, managedAction{Action: "draft", Bundle: config})
	if err != nil {
		t.Fatal(err)
	}
	for _, act := range []string{"publish", "promote"} {
		if _, err = store.saveManagedConfig(ctx, f.source, managedAction{Action: act, Draft: published.Revision}); err != nil {
			t.Fatal(err)
		}
	}
	rotationTestTokens(t)
	t.Setenv("ROTATION_STRICT_ROLES", "true")
	t.Setenv("ROTATION_SOURCE_ID", f.source)
	t.Setenv("ROTATION_GATEWAY_REPLICAS", "2")
	t.Setenv("ROTATION_GATEWAY_BASE", base)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/runtime-config/{id}", s.runtimeConfiguration)
	mux.HandleFunc("POST /v1/runtime-config/{id}", s.runtimeConfiguration)
	mux.HandleFunc("POST /v1/runtime-facts/{id}", s.ingestFacts)
	controller := httptest.NewServer(mux)
	defer controller.Close()
	for i, addr := range sources {
		_, port, _ := net.SplitHostPort(addr)
		id := fmt.Sprintf("gateway-%d", i)
		cmd := exec.CommandContext(ctx, binary, "--ignored", "--exact", "app::upstream_rotation_fixture", "--nocapture")
		cmd.Dir = t.TempDir()
		cmd.Env = []string{"PORT=" + port, "DISABLE_DATABASE=true", "INSTANCE_ID=" + id, "HOSTNAME=" + id,
			"UNI_API_MANAGED_CONFIG_URL=" + controller.URL + "/v1/runtime-config/" + f.source,
			"FACTS_INGEST_URL=" + controller.URL + "/v1/runtime-facts/" + f.source,
			"UNI_API_MANAGED_ADMIN_ID=key-" + tokenHash("fixture-owner"), "UNI_API_MANAGED_ALLOW_LOCAL_SEED=false", "ROTATION_FIXTURE_CERT=" + cert}
		for _, key := range []string{"UNI_API_MANAGEMENT_TOKEN", "UNI_API_CONFIG_ACCESS_TOKEN", "UNI_API_RUNTIME_CONFIG_TOKEN", "FACTS_INGEST_TOKEN", "UNI_API_CONTROL_RESTORE_TOKEN"} {
			cmd.Env = append(cmd.Env, key+"="+os.Getenv(key))
		}
		log, e := os.Create(filepath.Join(cmd.Dir, "gateway.log"))
		if e != nil {
			t.Fatal(e)
		}
		cmd.Stdout, cmd.Stderr = log, log
		if e = cmd.Start(); e != nil {
			t.Fatal(e)
		}
		defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait(); log.Close() }()
	}
	wait := func(label string, check func() bool) {
		t.Helper()
		deadline := time.Now().Add(32 * time.Second)
		for time.Now().Before(deadline) && ctx.Err() == nil {
			if check() {
				return
			}
			time.Sleep(400 * time.Millisecond)
		}
		t.Fatalf("%s timed out. v1=%d v2=%d wrong=%d catalog=%d", label, v1.Load(), v2.Load(), wrong.Load(), catalogs.Load())
	}
	reports := func() []gatewayReceipt {
		tx, e := store.db.BeginTx(ctx, nil)
		if e != nil {
			t.Fatal(e)
		}
		defer tx.Rollback()
		rr, e := gatewayReports(ctx, tx, f.source)
		if e != nil {
			t.Fatal(e)
		}
		return rr
	}
	wait("gateway readiness", func() bool {
		rr := reports()
		return len(rr) == 2 && rr[0].Applied == published.Revision && rr[1].Applied == published.Revision
	})
	send := func(i int, stream bool) (*http.Response, error) {
		body := fmt.Sprintf(`{"model":"standard","stream":%v,"messages":[{"role":"user","content":"test"}]}`, stream)
		req, e := http.NewRequestWithContext(ctx, "POST", "http://"+sources[i%2]+"/v1/chat/completions", strings.NewReader(body))
		if e != nil {
			return nil, e
		}
		req.Header.Set("Authorization", "Bearer fixture-client")
		req.Header.Set("Content-Type", "application/json")
		return http.DefaultClient.Do(req)
	}
	batch := func(n int) {
		t.Helper()
		workers := make(chan struct{}, 8)
		var wg sync.WaitGroup
		var failed atomic.Int64
		for i := range n {
			workers <- struct{}{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-workers }()
				res, e := send(i, false)
				if e != nil {
					failed.Add(1)
					return
				}
				defer res.Body.Close()
				raw, e := io.ReadAll(res.Body)
				if e != nil || res.StatusCode != 200 || !bytes.Contains(raw, []byte(`"content":"ok"`)) {
					failed.Add(1)
				}
			}()
		}
		wg.Wait()
		if failed.Load() != 0 {
			t.Fatalf("failed %d of %d requests", failed.Load(), n)
		}
	}
	batch(2)
	j, e := s.previewUpstream(ctx, f.owner, f.source, "chat", 0)
	if e != nil || j.Reason != "" || j.Managed {
		t.Fatal("preview", e, j.Reason)
	}
	wait("baseline", func() bool {
		b, e := s.upstreamEvidence(ctx, j, j.Previous, time.Now().Add(-time.Minute).UnixMilli(), time.Now().UnixMilli())
		if e != nil {
			t.Fatal("baseline evidence", e)
		}
		if b.Failed != 0 {
			t.Fatalf("buffered success classified as failure: complete=%d failed=%d", b.Completed, b.Failed)
		}
		return b.Completed >= 2
	})
	long, e := send(0, true)
	if e != nil {
		t.Fatal(e)
	}
	defer long.Body.Close()
	reader := bufio.NewReader(long.Body)
	first, e := reader.ReadString('\n')
	if e != nil || !strings.Contains(first, "before") {
		t.Fatal("SSE did not start", long.StatusCode, e)
	}
	j, e = s.startUpstream(ctx, j, upstreamCommand{Operation: randomID(), Confirmed: true, Binding: j.binding(), Revision: j.Revision, Candidate: "candidate-fixture-key"})
	if e != nil {
		t.Fatal(e)
	}
	installed := func() { wait("install "+j.Stage, func() bool { return j.gatewayBlock(reports(), false) == "" }) }
	installed()
	if catalogs.Load() != 4 || v2.Load() != 0 {
		t.Fatal("candidate was not staged correctly")
	}
	for i, stage := range []string{"canary", "expanding", "draining"} {
		j = f.step(j, stage)
		installed()
		start := time.Now().UnixMilli()
		before := v2.Load()
		n := []int{1000, 500, 50}[i]
		batch(n)
		want := int64(n * j.Weight / 100)
		if got := v2.Load() - before; got != want {
			t.Fatalf("weight %d%% gave %d instead of %d", j.Weight, got, want)
		}
		wait("real terminal billing facts", func() bool {
			b, e := s.upstreamEvidence(ctx, j, j.Candidate, start, time.Now().UnixMilli())
			return e == nil && b.Completed >= want
		})
		j = f.elapsed(j, 16*time.Minute)
		t.Logf("%s verified %d candidate responses out of %d", stage, want, n)
	}
	wait("SSE drain guard", func() bool { return j.gatewayBlock(reports(), true) == "draining" })
	j = f.step(j, "draining")
	if j.Reason != "draining" {
		t.Fatal("old stream was not accounted for", j.Reason)
	}
	release()
	tail, e := io.ReadAll(reader)
	if e != nil || !bytes.Contains(tail, []byte("after")) || !bytes.Contains(tail, []byte("[DONE]")) {
		t.Fatal("old stream interrupted", e)
	}
	wait("drain acknowledgement", func() bool { return j.gatewayBlock(reports(), true) == "" })
	j = f.step(j, "draining")
	if j.Reason != "quiet" {
		t.Fatal("quiet period not started", j.Reason)
	}
	// Keep both clocks real for the final drain. A translated controller clock
	// cannot prove that a gateway's latest release predates the quiet window.
	if !waitStartup(ctx, upstreamQuiet+time.Second) {
		t.Fatal("interrupted quiet period")
	}
	j = f.step(j, "cleaning")
	installed()
	j = f.step(j, "awaiting_external")
	if !j.Sealed || j.finished() || wrong.Load() != 0 || v1.Load()+v2.Load() != 1553 {
		t.Fatal("dispatch duplication or false remote confirmation", v1.Load(), v2.Load(), wrong.Load())
	}
}

func configureUpstreamTestTLS(t *testing.T, server *httptest.Server) []byte {
	t.Helper()
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	root := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	cert, e := x509.CreateCertificate(rand.Reader, root, root, pub, priv)
	if e != nil {
		t.Fatal(e)
	}
	root, e = x509.ParseCertificate(cert)
	if e != nil {
		t.Fatal(e)
	}
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: root.NotBefore, NotAfter: root.NotAfter, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	signed, e := x509.CreateCertificate(rand.Reader, leaf, root, pub, priv)
	if e != nil {
		t.Fatal(e)
	}
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{signed, cert}, PrivateKey: key}}}
	return cert
}
