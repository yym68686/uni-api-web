package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestReceiptRetryFloors(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	for _, c := range []struct{ age, floor time.Duration }{
		{0, 0}, {time.Hour - time.Second, 0}, {time.Hour, 15 * time.Minute},
		{24 * time.Hour, 6 * time.Hour}, {7 * 24 * time.Hour, 24 * time.Hour}, {30 * 24 * time.Hour, 7 * 24 * time.Hour},
	} {
		if got := time.Duration(receiptRetryFloor(now, now.Add(-c.age).Unix())) * time.Second; got != c.floor {
			t.Errorf("age %s: floor %s, want %s", c.age, got, c.floor)
		}
	}
}

func TestReceiptLanesSeparateBacklogAndPreserveLateMatches(t *testing.T) {
	s, account, _ := subUsageTestService(t)
	ctx := context.Background()
	if ready, err := s.control.prepareReceiptIndex(ctx, receiptQueueDayIndex); !ready || err != nil {
		t.Fatal(ready, err)
	}
	hot := receiptLaneNow(false)
	cold := receiptLane{hot.day, true}
	// Simulate a pre-upgrade overdue batch, then insert recent work behind it.
	for _, c := range []struct {
		id       string
		key, day int64
	}{{"old-a", 42, hot.day - 35}, {"old-b", 42, hot.day - 35}, {"yesterday", 43, hot.day - 1}, {"today", 44, hot.day}} {
		p := subProbe{ID: account + c.id, StartedAt: c.day * 86400, RequestIDs: []string{c.id}}
		if err := s.subQueueUsage(ctx, account, 7, c.key, &subResult{Availability: p}); err != nil {
			t.Fatal(err)
		}
	}
	ready := false
	fail := false
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/usage" {
			t.Errorf("unexpected probe: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		key := r.URL.Query().Get("api_key_id")
		if fail {
			http.Error(w, "temporarily unavailable", 503)
			return
		}
		items := []subUsageLog{}
		if key == "42" && ready {
			items = append(items, usageFixture(123, "old-b"))
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": items, "pages": 1}})
	}))
	defer up.Close()
	oldHTTP := subHTTP
	u, _ := url.Parse(up.URL)
	subHTTP = &http.Client{Transport: subTestTransport{u, http.DefaultTransport}}
	defer func() { subHTTP = oldHTTP }()
	worker := func(lane receiptLane) {
		t.Helper()
		id, base, lease, err := s.subClaimUsage(ctx, lane, "")
		if err != nil || id != account {
			t.Fatalf("claim %v: %s %v", lane, id, err)
		}
		s.subReadUsage(ctx, id, base, lease, lane)
	}
	worker(hot)
	worker(hot)
	if _, _, _, err := s.subClaimUsage(ctx, hot, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("fresh worker picked history: %v", err)
	}
	worker(cold)
	check := func(id string, wantAttempts int, wantState string, slow bool) {
		t.Helper()
		var attempts int
		var status string
		var delayed, unknown bool
		if err := s.control.db.QueryRow(`SELECT attempts,status,next_attempt>now()+interval '6 days',result->>'actual_cost' IS NULL FROM console_sub_usage WHERE id=$1`, account+id).Scan(&attempts, &status, &delayed, &unknown); err != nil {
			t.Fatal(err)
		}
		if attempts != wantAttempts || status != wantState || delayed != slow || (wantState == "pending" && !unknown) {
			t.Fatalf("%s: attempts=%d status=%s delayed=%v unknown=%v", id, attempts, status, delayed, unknown)
		}
	}
	check("old-a", 1, "pending", true)
	check("old-b", 1, "pending", true)
	if _, _, _, err := s.subClaimUsage(ctx, cold, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deferred history re-claimed: %v", err)
	}
	due := func() {
		t.Helper()
		if _, err := s.control.db.Exec("UPDATE console_sub_usage SET next_attempt=now() WHERE account_id=$1 AND key_id=42", account); err != nil {
			t.Fatal(err)
		}
	}
	fail = true
	due()
	worker(cold)
	check("old-a", 1, "pending", true)
	fail = false
	ready = true
	due()
	worker(cold)
	check("old-b", 1, "matched", false)
	check("old-a", 2, "pending", true)
}

func TestReceiptBatchLeaseAndAccountFence(t *testing.T) {
	s, account, _ := subUsageTestService(t)
	_, foreign, _ := subUsageTestService(t)
	ctx := context.Background()
	for i, id := range []string{account, foreign} {
		p := subProbe{ID: id, StartedAt: time.Now().Unix(), RequestIDs: []string{fmt.Sprint(i)}}
		if err := s.subQueueUsage(ctx, id, 7, 42, &subResult{Availability: p}); err != nil {
			t.Fatal(err)
		}
	}
	updates := []receiptWrite{{ID: account, Result: &subUsage{Status: "matched"}, Page: 1}, {ID: foreign, Result: &subUsage{Status: "matched"}, Page: 1}}
	if _, err := s.control.db.Exec(`UPDATE console_sub_accounts SET usage_lease_token='current',usage_lease_until=now()+interval '30 seconds' WHERE id=$1`, account); err != nil {
		t.Fatal(err)
	}
	check := func(id, want string) {
		t.Helper()
		var v string
		if err := s.control.db.QueryRow("SELECT status FROM console_sub_usage WHERE id=$1", id).Scan(&v); err != nil || v != want {
			t.Fatalf("got %s want %s (%v)", v, want, err)
		}
	}
	if err := s.saveReceiptBatch(ctx, account, "stale", updates); err != nil {
		t.Fatal(err)
	}
	check(account, "pending")
	if err := s.saveReceiptBatch(ctx, account, "current", updates); err != nil {
		t.Fatal(err)
	}
	check(account, "matched")
	check(foreign, "pending")
}

func TestReceiptFreshSeekWithLargeOverdueHistory(t *testing.T) {
	s, account, _ := subUsageTestService(t)
	ctx := context.Background()
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// Model a deep account without touching the real queue or firing its
	// management triggers. Exercise the production query and index definition.
	for _, q := range []string{
		"CREATE TEMP TABLE console_sub_usage (LIKE console_sub_usage INCLUDING DEFAULTS) ON COMMIT DROP",
		"ALTER TABLE pg_temp.console_sub_usage ADD PRIMARY KEY(id)",
		"CREATE INDEX ON pg_temp.console_sub_usage(account_id,next_attempt,key_id) WHERE status='pending'",
		"CREATE INDEX ON pg_temp.console_sub_usage" + receiptQueueDayIndex.definition,
	} {
		if _, err = tx.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	hot := receiptLaneNow(false)
	_, err = tx.ExecContext(ctx, `INSERT INTO pg_temp.console_sub_usage(id,account_id,group_id,key_id,model,started_at,request_ids,next_attempt)
		SELECT i::text,$1,1,1,'m',($2::bigint-CASE WHEN i<=20000 THEN 35 ELSE 0 END)*86400,'[]'::jsonb,
		now()-CASE WHEN i<=20000 THEN interval '20 days' ELSE interval '0 days' END-i*interval '1 second'
		FROM generate_series(1,20032) i`, account, hot.day)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, "ANALYZE pg_temp.console_sub_usage"); err != nil {
		t.Fatal(err)
	}
	for _, day := range []int64{hot.day, hot.day + 3} {
		var raw []byte
		if err = tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) "+hot.batchSQL(), account, day).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var p []struct {
			Plan struct {
				Rows  int `json:"Actual Rows"`
				Hits  int `json:"Local Hit Blocks"`
				Reads int `json:"Local Read Blocks"`
			}
		}
		if err = json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		want := 32
		if day != hot.day {
			want = 0
		}
		if len(p) != 1 || p[0].Plan.Rows != want || p[0].Plan.Hits+p[0].Plan.Reads > 320 {
			t.Fatalf("unbounded fresh seek: day=%d plan=%s", day, raw)
		}
		t.Logf("history=20000 returned=%d buffer accesses=%d", want, p[0].Plan.Hits+p[0].Plan.Reads)
	}
}
