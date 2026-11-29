package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestNewAPIMetadataSyncCreatesKeyOnlyWhenChecking(t *testing.T) {
	t.Setenv("TEST_CONTROL_DATABASE_URL", isolatedControlTestDSN(t))
	s, account, _ := newAPITestService(t)
	ctx := context.Background()
	db := s.control.db
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	var tokens []newAPIToken
	inventories, creates, probes := 0, 0, 0
	withSpendUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/user/self/groups":
			newAPIOK(w, map[string]any{"first": map[string]any{"ratio": 1}, "second": map[string]any{"ratio": 2}})
		case r.URL.Path == "/api/user/models":
			newAPIOK(w, []string{"fixture-model"})
		case r.URL.Path == "/api/user/self":
			newAPIOK(w, newAPIUser{ID: 7})
		case r.URL.Path == "/api/token/" && r.Method == "GET":
			inventories++
			items := append([]newAPIToken{}, tokens...)
			newAPIOK(w, map[string]any{"items": items, "total": len(items)})
		case r.URL.Path == "/api/token/" && r.Method == "POST":
			creates++
			var token newAPIToken
			want := []string{"first", "second"}[min(creates-1, 1)]
			if err := json.NewDecoder(r.Body).Decode(&token); err != nil || token.Group != want {
				t.Errorf("unexpected creation: group=%q err=%v", token.Group, err)
			}
			token.ID, token.UserID, token.Status, token.Key, token.Created = int64(100+creates), 7, 1, "sk-fixture-"+want, time.Now().Unix()
			tokens = append(tokens, token)
			newAPIOK(w, nil)
		case r.URL.Path == "/v1/responses":
			probes++
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"test\"}\n\n")
		default:
			t.Errorf("unexpected upstream %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	exec(`UPDATE console_sub_accounts SET state='queued',job_kind='sync',sync_models='[]',probe_limits='{"rpm_limit":480}' WHERE id=$1`, account)
	if !s.subWorkOne(ctx) || creates != 0 || inventories != 0 || probes != 0 {
		t.Fatalf("metadata-only sync used detection keys: %d %d %d", creates, inventories, probes)
	}
	var group int64
	if err := db.QueryRow(`SELECT group_id FROM console_sub_targets WHERE account_id=$1 AND name='first' AND state='done' AND sync_key_state='not_needed'`, account).Scan(&group); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if code, err := s.subEnqueueCheck(ctx, tx, subSelection{AccountID: account, GroupID: group}, "check", "fixture-model"); err != nil || code != 202 {
		t.Fatal(code, err)
	}
	if err := s.subPromoteAccountChecks(ctx, tx, account); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if !s.subWorkOne(ctx) || creates != 1 || probes != 1 {
		t.Fatalf("explicit check did not create and use one key: %d %d", creates, probes)
	}
	var owned int64
	if err := db.QueryRow(`SELECT owned_key_id FROM console_site_key_creates WHERE account_id=$1 AND name=$2`,
		account, subKeyName(account, group)).Scan(&owned); err != nil || owned != 101 {
		t.Fatalf("verified create was not bound: id=%d err=%v", owned, err)
	}
	var second int64
	if err := db.QueryRow(`SELECT group_id FROM console_sub_targets WHERE account_id=$1 AND name='second' AND encrypted_key=''`, account).Scan(&second); err != nil {
		t.Fatal(err)
	}
	plan, err := s.prepareFingerprint(ctx, fingerprintTarget{Account: account, Group: second, Model: checkModel})
	if err != nil || creates != 2 || probes != 1 || plan.config["key"] != "sk-fixture-second" {
		t.Fatalf("explicit fingerprint did not prepare one Key before probing: %d %d %v", creates, probes, err)
	}
	var state, job string
	if err := db.QueryRow(`SELECT state,job_id FROM console_sub_accounts WHERE id=$1`, account).Scan(&state, &job); err != nil || state != "idle" || job != "" {
		t.Fatalf("fingerprint preparation left the account claimed: %s %s %v", state, job, err)
	}
}
