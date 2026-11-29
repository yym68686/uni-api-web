package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestNewAPISyncUsesExistingBusinessKeyAndDoesNotReserveSlots(t *testing.T) {
	s, account, _ := newAPITestService(t)
	ctx := context.Background()
	const base = "https://usage.example"
	if _, err := s.control.db.Exec(`UPDATE console_sub_accounts SET state='running',job_id='sync-keys',
 probe_limits='{"token_limit":4,"routing_key_reserve":2}' WHERE id=$1`, account); err != nil {
		t.Fatal(err)
	}
	var groups []subRemoteGroup
	for _, remote := range []string{"existing", "new", "last"} {
		group, err := s.newAPIGroupID(ctx, account, remote)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.control.db.Exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform)
 VALUES($1,$2,$3,'openai')`, account, group, remote); err != nil {
			t.Fatal(err)
		}
		groups = append(groups, subRemoteGroup{ID: group})
	}
	if _, err := s.control.db.Exec(`UPDATE console_sub_targets SET routing_key_id=2 WHERE account_id=$1 AND group_id=$2`, account, groups[0].ID); err != nil {
		t.Fatal(err)
	}
	tokens := []newAPIToken{
		{ID: 1, UserID: 7, Name: "disabled", Status: 2},
		{ID: 2, UserID: 7, Name: subRouteKeyName(account, groups[0].ID), Group: "existing", Status: 1, Unlimited: true, Key: "sk-existing"},
	}
	creates := 0
	withSpendUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/user/self":
			newAPIOK(w, newAPIUser{ID: 7})
		case r.URL.Path == "/api/token/" && r.Method == http.MethodGet:
			newAPIOK(w, map[string]any{"items": tokens, "total": len(tokens)})
		case r.URL.Path == "/api/token/" && r.Method == http.MethodPost:
			var token newAPIToken
			if err := json.NewDecoder(r.Body).Decode(&token); err != nil {
				t.Error(err)
			}
			if token.Group != "new" && token.Group != "last" {
				t.Errorf("created a key for an unexpected group %q", token.Group)
			}
			creates++
			token.ID, token.UserID, token.Status, token.Key = int64(len(tokens)+1), 7, 1, "sk-new"
			tokens = append(tokens, token)
			newAPIOK(w, nil)
		default:
			t.Errorf("unexpected upstream request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	for i := 0; i < 2; i++ {
		if err := s.subSyncNewAPIKeys(ctx, account, base, "sync-keys", groups, nil, true, false); err != nil {
			t.Fatal(err)
		}
	}
	var ready, waiting int
	if err := s.control.db.QueryRow(`SELECT count(*) FILTER(WHERE encrypted_key<>''),
 count(*) FILTER(WHERE state='error') FROM console_sub_targets WHERE account_id=$1`, account).Scan(&ready, &waiting); err != nil {
		t.Fatal(err)
	}
	if creates != 2 || ready != 3 || waiting != 0 {
		t.Fatalf("creates=%d ready=%d waiting=%d", creates, ready, waiting)
	}
}

func TestNewAPIUnknownTokenCapacityPersistsUntilInventoryShrinks(t *testing.T) {
	s, account, _ := newAPITestService(t)
	ctx := context.Background()
	const base = "https://usage.example"
	if !s.rememberNewAPITokenCapacity(ctx, account, base, 7, 50, &subRemoteError{tokenLimitReached: true}) {
		t.Fatal("unformatted upstream token limit was ignored")
	}
	capacity, err := s.readNewAPITokenCapacity(ctx, account, base, 7)
	if err != nil || capacity.limit != 0 || !capacity.full(50) || capacity.full(49) {
		t.Fatalf("capacity=%+v err=%v", capacity, err)
	}
	other, err := s.readNewAPITokenCapacity(ctx, account, base, 8)
	if err != nil || other.full(50) {
		t.Fatalf("capacity leaked across remote users: %+v err=%v", other, err)
	}
}
