package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestCredentialRotationEvidenceAndAtomicRecovery(t *testing.T) {
	store, err := newControlStore(isolatedControlTestDSN(t), strings.Repeat("s", 32))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	id := "rotation-fixture"
	caller := "key-" + strings.Repeat("a", 64)
	next := strings.Repeat("b", 64)
	verifier := strings.Repeat("c", 64)
	channel := "example-channel"
	base := "https://gateway.invalid"
	source := controlSource{sourceView: sourceView{ID: id, Name: "Fixture", Base: base}, Key: "fixture-admin"}
	if _, err = store.saveSource(ctx, source, false); err != nil {
		t.Fatal(err)
	}
	save := func(a managedAction) managedCommit {
		result, err := store.saveManagedConfig(ctx, id, a)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	draft := save(managedAction{Action: "draft", Bundle: json.RawMessage(`{"schema":1,"base":{"api_keys":["fixture"]},"controls":{"version":2}}`)}).Revision
	save(managedAction{Action: "publish", Draft: draft})
	save(managedAction{Action: "promote", Draft: draft})
	t.Setenv("ROTATION_SOURCE_ID", id)
	t.Setenv("ROTATION_GATEWAY_BASE", base)
	t.Setenv("ROTATION_BINDINGS", `[{"channel_id":"example-channel","caller_id":"`+caller+`"}]`)
	t.Setenv("ROTATION_GATEWAY_REPLICAS", "2")
	t.Setenv("ROTATION_CONSUMER_REPLICAS", "1")
	t.Setenv("ROTATION_STRICT_ROLES", "true")
	rotationTestTokens(t)
	t.Setenv("ROTATION_QUIET_WINDOW", "30s")
	report := func(instance string, revision int64, accepted []string, streams int64) {
		r := gatewayReceipt{Protocol: 1, Boot: instance, Instance: instance, Revision: revision, Applied: draft, Accepted: accepted, Activity: map[string]credentialActivity{caller: {InFlight: streams}}}
		body, _ := json.Marshal(r)
		if err := store.recordGateway(ctx, source, base64.RawURLEncoding.EncodeToString(body)); err != nil {
			t.Fatal(err)
		}
	}
	report("one", 0, []string{caller}, 0)
	msg := rotationMessage{ID: "task", Channel: channel, Action: "start", Expected: draft}
	check := func(want string) rotationJob {
		got, err := store.advanceRotation(ctx, id, msg, "fixture")
		if err != nil || got.State != want {
			t.Fatalf("want %s got %s %s %v", want, got.State, got.Reason, err)
		}
		return got
	}
	if _, err = store.advanceRotation(ctx, id, msg, "fixture"); !errors.Is(err, errRotationNotReady) {
		t.Fatal("one instance cannot acknowledge for both", err)
	}
	report("two", 0, []string{caller}, 0)
	observe := func(id string, gen int64) {
		t.Helper()
		if err := store.observeConsumer(ctx, source.ID, rotationMessage{Channel: channel, Worker: "worker", ActiveID: id, ActiveGen: gen, SentAt: time.Now().UnixNano()}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = store.advanceRotation(ctx, id, msg, "fixture"); !errors.Is(err, errRotationNotReady) {
		t.Fatal("missing worker", err)
	}
	observe(caller, 1)
	check("preparing")
	check("preparing")
	msg = rotationMessage{ID: "task", Channel: channel, Worker: "worker", Action: "poll", Stage: "prepared", Version: next, Proof: verifier, Generation: 1}
	check("publishing")
	report("one", 1, []string{caller, next}, 0)
	check("publishing")
	report("two", 1, []string{caller, next}, 1)
	check("validating")
	msg.Stage = "validated"
	msg.Catalog = strings.Repeat("d", 64)
	check("switching")
	check("switching")
	msg.Stage = "committed"
	msg.Generation = 2
	check("draining")
	msg.Stage = "drained"
	if got := check("draining"); got.Reason != "consumer_not_ready" {
		t.Fatal("stale receipt accepted", got.Reason)
	}
	observe(next, 2)
	job := check("draining")
	job.Switched = time.Now().Add(-time.Minute)
	doc, _ := json.Marshal(job)
	if _, err = store.db.Exec(`UPDATE console_credential_rotations SET receipt=$1 WHERE source_id=$2`, string(doc), id); err != nil {
		t.Fatal(err)
	}
	check("draining")
	report("two", 1, []string{caller, next}, 0)
	check("revoking")
	report("one", 2, []string{next}, 0)
	check("revoking")
	report("two", 2, []string{next}, 0)
	check("cleanup")
	msg.Stage = "cleaned"
	check("completed")
	check("completed")
	data, err := store.rotationStatus(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	output, _ := json.Marshal(data)
	if strings.Contains(string(output), verifier) {
		t.Fatal("verifier escaped in admin status")
	}
}

func TestRotationRolesCannotSubstituteForOneAnother(t *testing.T) {
	source := controlSource{sourceView: sourceView{ID: "local", Base: "https://fixture.invalid"}, Key: "legacy"}
	before := controlTarget(source)
	t.Setenv("ROTATION_SOURCE_ID", source.ID)
	t.Setenv("ROTATION_GATEWAY_BASE", source.Base)
	t.Setenv("ROTATION_STRICT_ROLES", "true")
	rotationTestTokens(t)
	if err := applyControlIdentity(&source); err != nil {
		t.Fatal(err)
	}
	if source.Key == source.ConfigKey || before != controlTarget(source) {
		t.Fatal("lost separation or restoration binding")
	}
	if runtimeAuthorization(source, "FACTS_INGEST_TOKEN", "Bearer "+source.Key, source.Key) ||
		runtimeAuthorization(source, "FACTS_INGEST_TOKEN", "Bearer legacy", source.Key) ||
		!runtimeAuthorization(source, "FACTS_INGEST_TOKEN", "Bearer "+strings.Repeat("c", 40), source.Key) {
		t.Fatal("invalid role separation")
	}
}
func rotationTestTokens(t *testing.T) {
	t.Helper()
	for n, key := range []string{"UNI_API_MANAGEMENT_TOKEN", "UNI_API_CONTROL_RESTORE_TOKEN", "FACTS_INGEST_TOKEN", "UNI_API_RUNTIME_CONFIG_TOKEN", "ROTATION_LINK_KEY", "ROTATION_OPERATOR_TOKEN", "UNI_API_CONFIG_ACCESS_TOKEN"} {
		t.Setenv(key, strings.Repeat(string(rune('a'+n)), 40))
	}

}

// Several deployments still use the same legacy selector. Absence of even
// one process must block both the initial cutover and final revocation.
func TestRotationSharedLegacyCohort(t *testing.T) {
	store, err := newControlStore(isolatedControlTestDSN(t), strings.Repeat("s", 32))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	source := controlSource{sourceView: sourceView{ID: "shared", Name: "Fixture", Base: "https://gateway.invalid"}, Key: "legacy-key"}
	id := source.ID
	if _, err = store.saveSource(ctx, source, false); err != nil {
		t.Fatal(err)
	}
	draft, err := store.saveManagedConfig(ctx, id, managedAction{Action: "draft", Bundle: json.RawMessage(`{"schema":1,"base":{"api_keys":["legacy-key"]},"controls":{"version":2}}`)})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"publish", "promote"} {
		if _, err = store.saveManagedConfig(ctx, id, managedAction{Action: a, Draft: draft.Revision}); err != nil {
			t.Fatal(err)
		}
	}
	caller := "key-" + tokenHash(source.Key)
	channels := []string{"one", "two", "three"}
	binds := []credentialBinding{}
	for _, ch := range channels {
		binds = append(binds, credentialBinding{Channel: ch, Caller: caller, Workload: ch, Split: true})
	}
	raw, _ := json.Marshal(binds)
	t.Setenv("ROTATION_SOURCE_ID", id)
	t.Setenv("ROTATION_GATEWAY_BASE", source.Base)
	t.Setenv("ROTATION_BINDINGS", string(raw))
	t.Setenv("ROTATION_STRICT_ROLES", "true")
	t.Setenv("ROTATION_QUIET_WINDOW", "30s")
	t.Setenv("ROTATION_GATEWAY_REPLICAS", "1")
	t.Setenv("ROTATION_CONSUMER_REPLICAS", "1")
	rotationTestTokens(t)
	accepted := []string{caller}
	legacy := credentialActivity{Requests: 10, Completed: 9, InFlight: 1, Last: 1}
	report := func(revision int64) {
		t.Helper()
		doc, _ := json.Marshal(gatewayReceipt{Protocol: 1, Boot: "test", Instance: "gw", Revision: revision, Applied: draft.Revision, Accepted: accepted, Elevated: []string{caller}, Management: caller, Activity: map[string]credentialActivity{caller: legacy}})
		if err := store.recordGateway(ctx, source, base64.RawURLEncoding.EncodeToString(doc)); err != nil {
			t.Fatal(err)
		}
	}
	observe := func(ch, version string, gen int64) {
		t.Helper()
		m := rotationMessage{Channel: ch, Worker: ch, ActiveID: version, ActiveGen: gen, SentAt: time.Now().UnixNano()}
		if err := store.observeConsumer(ctx, id, m); err != nil {
			t.Fatal(err)
		}
		if err := store.observeConsumer(ctx, id, m); !errors.Is(err, errRotationConflict) {
			t.Fatal("duplicate heartbeat", err)
		}
	}
	report(0)
	start := rotationMessage{ID: "one-task", Action: "start", Channel: "one", Expected: draft.Revision}
	observe("one", caller, 1)
	observe("two", caller, 1)
	if _, err = store.advanceRotation(ctx, id, start, "admin"); !errors.Is(err, errRotationNotReady) {
		t.Fatal("expected missing peer", err)
	}
	observe("three", caller, 1)
	check := func(m rotationMessage, state string) rotationJob {
		t.Helper()
		j, err := store.advanceRotation(ctx, id, m, "fixture")
		if err != nil || j.State != state || !j.NoRollback {
			t.Fatalf("channel %s expected %s got %s (%s), err=%v", m.Channel, state, j.State, j.Reason, err)
		}
		return j
	}
	check(start, "preparing")
	cancel := start
	cancel.Action = "cancel"
	check(cancel, "discarding")
	for _, ch := range channels {
		m := rotationMessage{Action: "poll", Channel: ch, Worker: ch}
		m.ID = check(m, "discarding").ID
		check(m, "discard_cleanup")
		m.Stage = "cleaned"
		m.Version = caller
		check(m, "cancelled")
	}
	start.ID = "second"
	check(start, "preparing")
	messages := []rotationMessage{}
	for i, ch := range channels {
		m := rotationMessage{Action: "poll", Channel: ch, Worker: ch, Generation: 1, Stage: "prepared", Version: tokenHash(ch), Proof: tokenHash("candidate" + ch)}
		m.ID = check(m, "preparing").ID
		check(m, "publishing")
		messages = append(messages, m)
		accepted = append(accepted, m.Version)
		report(int64(i + 1))
	}
	for i, m := range messages {
		check(m, "validating")
		m.Catalog = tokenHash("catalog" + m.Channel)
		m.Stage = "validated"
		if i == len(messages)-1 {
			check(m, "switching")
		} else {
			check(m, "validating")
		}
		messages[i] = m
	}
	for i, m := range messages {
		m.Stage = "committed"
		m.Generation++
		observe(m.Channel, m.Version, m.Generation)
		j := check(m, "draining")
		j.Switched = time.Now().Add(-time.Minute)
		doc, _ := json.Marshal(j)
		if _, err = store.db.Exec(`UPDATE console_credential_rotations SET receipt=$1 WHERE source_id=$2 AND operation_id=$3`, string(doc), id, j.ID); err != nil {
			t.Fatal(err)
		}
		m.Stage = "drained"
		if i == len(messages)-1 {
			check(m, "draining")
			legacy.InFlight = 0
			legacy.Completed++
			report(3)
			check(m, "revoking")
		} else {
			check(m, "draining")
		}
		messages[i] = m
	}
	accepted = accepted[1:]
	report(4)
	for _, m := range messages {
		cleanup := check(m, "cleanup")
		if cleanup.LastLegacy != legacy {
			t.Fatalf("channel %s lost the final shared drain evidence: %+v", m.Channel, cleanup.LastLegacy)
		}
		m.Stage = "cleaned"
		check(m, "completed")
	}
	// Older controllers kept a pre-drain observation for peers that
	// acknowledged before the member that triggered retirement.
	staleID := messages[2].ID
	if _, err = store.db.Exec(`UPDATE console_credential_rotations SET receipt=jsonb_set(receipt,'{old_usage,in_flight}','1') WHERE source_id=$1 AND operation_id=$2`, id, staleID); err != nil {
		t.Fatal(err)
	}
	status, err := store.rotationStatus(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	completed := 0
	for _, job := range status.(map[string]any)["jobs"].([]rotationJob) {
		if job.State == "completed" {
			completed++
			if job.LastLegacy != legacy {
				t.Fatalf("stale retirement evidence for %s: %+v", job.Channel, job.LastLegacy)
			}
		} else if job.LastLegacy == legacy {
			t.Fatal("cancelled job inherited unrelated evidence")
		}
	}
	if completed != 3 {
		t.Fatal("missing shared retirement receipts")
	}
	var persisted int
	if err = store.db.QueryRow(`SELECT (receipt#>>'{old_usage,in_flight}')::int FROM console_credential_rotations WHERE source_id=$1 AND operation_id=$2`, id, staleID).Scan(&persisted); err != nil || persisted != 1 {
		t.Fatal("status changed original observation", err)
	}
	start.ID = "independent"
	job, err := store.advanceRotation(ctx, id, start, "fixture")
	if err != nil || job.Old != messages[0].Version || job.NoRollback {
		t.Fatal("subsequent independent rotation failed", err)
	}
}
