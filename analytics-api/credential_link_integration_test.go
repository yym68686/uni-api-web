package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The opt-in cross-project suite starts a real gateway plus the two Go
// packages in isolated PostgreSQL schemas. Only synthetic test data is used.
func TestManagedRotationLinkIntegration(t *testing.T) {
	dir := os.Getenv("ROTATION_FIXTURE_DIR")
	if dir == "" {
		t.Skip("set ROTATION_FIXTURE_DIR to run linked service fixtures")
	}
	store, err := newControlStore(isolatedControlTestDSN(t), strings.Repeat("q", 32))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	source := controlSource{sourceView: sourceView{ID: "local", Name: "Fixture", Base: os.Getenv("ROTATION_GATEWAY_BASE")}, Key: "fixture-owner"}
	ctx := context.Background()
	t.Setenv("ROTATION_STRICT_ROLES", "false")
	if _, err = store.saveSource(ctx, source, false); err != nil {
		t.Fatal(err)
	}
	config := json.RawMessage(`{"schema":1,"base":{"providers":[{"provider":"fixture","base_url":"https://unused.invalid/v1/chat/completions","api":"test-only","model":["standard"]}],"api_keys":[{"api":"fixture-owner","role":"admin","model":["fixture/*"]}]},"controls":{"version":2}}`)
	draft, err := store.saveManagedConfig(ctx, source.ID, managedAction{Action: "draft", Bundle: config})
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"publish", "promote"} {
		if _, err = store.saveManagedConfig(ctx, source.ID, managedAction{Action: action, Draft: draft.Revision}); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ROTATION_STRICT_ROLES", "true")
	svc := &Service{control: store, engine: &Engine{}}
	server := httptest.NewServer(svc.Handler())
	defer server.Close()
	if err = os.WriteFile(filepath.Join(dir, "controller"), []byte(server.URL), 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(180 * time.Second)
	for time.Now().Before(deadline) {
		if _, err = os.Stat(filepath.Join(dir, "complete")); err == nil {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatal("consumer did not complete")
}
