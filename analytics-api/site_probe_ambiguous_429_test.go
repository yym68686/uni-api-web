package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSiteProbeAmbiguous429WaitsForConcurrentPeers(t *testing.T) {
	for _, successfulPeer := range []int{0, 3, -1} {
		t.Run(fmt.Sprintf("successful_peer=%d", successfulPeer), func(t *testing.T) {
			s, id, _ := newAPITestService(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, err := s.control.db.ExecContext(ctx, `UPDATE console_sub_accounts SET probe_limits='{"rpm_limit":480,"concurrency":4}' WHERE id=$1`, id); err != nil {
				t.Fatal(err)
			}
			budget, err := s.readSiteModelBudget(ctx, id, 1)
			if err != nil {
				t.Fatal(err)
			}
			// Seed a previously verified level in this account only.
			tuning, _ := budget.profile.apply(siteProbeTuning{}, budget.batch, time.Now())
			tuning.Current, tuning.Stable, tuning.RPM, tuning.RPMEvidence, tuning.RPMLimitedAt = 4, 4, 480, siteProbeScopedRPMEvidence, time.Now()
			if _, err := s.control.db.ExecContext(ctx, `INSERT INTO console_site_detection_limits(scope,model_tuning) VALUES($1,$2)`, budget.scope, mustJSON(tuning)); err != nil {
				t.Fatal(err)
			}
			var slots []siteProbeReservation
			for range 4 {
				release, slot, err := s.acquireSiteProbe(ctx, budget, "waiting_models", nil)
				if err != nil {
					t.Fatal(err)
				}
				defer release() // Leave replied slots live as concurrent workers can.
				slots = append(slots, slot)
			}
			for i, slot := range slots {
				// Each response may be observed by a different Service instance.
				budget.groupID = int64(i%2 + 1)
				transport := siteProbeTransport{s: &Service{control: s.control}, budget: budget}
				pause, err := transport.saveProbeHTTPOutcome(slot, i != successfulPeer, time.Time{}, nil)
				if err != nil || (pause != nil) != (i == 3 && successfulPeer == -1) {
					t.Fatalf("slot %d: pause=%v error=%v", i, pause, err)
				}
			}
			var raw []byte
			if err := s.control.db.QueryRowContext(ctx, `SELECT model_tuning FROM console_site_detection_limits WHERE scope=$1`, budget.scope).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &tuning); err != nil || tuning.Current != 4 || tuning.Stable != 4 || tuning.RPM != 480 {
				t.Fatal("known capacity changed", tuning, err)
			}
			if successfulPeer >= 0 && (tuning.Ambiguous429 != nil || tuning.LastOtherHTTP.IsZero()) {
				t.Fatal("a concurrent success did not invalidate the whole wave", tuning)
			}
		})
	}
}

func TestSiteProbeAmbiguous429Window(t *testing.T) {
	for _, tc := range []struct {
		name    string
		groups  []int64 // 0 denotes a non-429 HTTP response.
		overlap bool
		gap     time.Duration
		wantAt  int
	}{
		{"one in eight", []int64{1, 0, 0, 0, 0, 0, 0, 0}, true, time.Second, 0},
		{"last peer succeeds", []int64{1, 2, 1, 1, 1, 1, 2, 0}, true, time.Second, 0},
		{"first peer succeeds", []int64{0, 2, 1, 1, 1, 1, 2, 2}, true, time.Second, 0},
		{"middle peer succeeds", []int64{1, 2, 0, 1, 2, 1, 2, 2}, true, time.Second, 0},
		{"all in one group", []int64{1, 1, 1, 1}, true, time.Second, 0},
		{"all concurrent peers return 429", []int64{1, 2, 1, 2}, true, time.Second, 4},
		{"scattered", []int64{1, 0, 0, 2, 0, 0, 1, 0, 2}, false, time.Second, 0},
		{"stale evidence", []int64{1, 2, 1, 2}, false, 31 * time.Second, 0},
		{"serial streak across groups", []int64{0, 1, 1, 2}, false, time.Second, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			admitted := now.Add(-time.Second)
			active := map[string]bool{}
			if tc.overlap {
				for i := range tc.groups {
					active[fmt.Sprint(i)] = true
				}
			}
			var tuning siteProbeTuning
			for i, group := range tc.groups {
				slot := siteProbeReservation{id: fmt.Sprint(i), at: admitted}
				if !tc.overlap {
					slot.at = now.Add(-time.Millisecond)
				}
				delete(active, slot.id)
				var until time.Time
				if group == 0 {
					tuning.LastOtherHTTP, tuning.Ambiguous429 = now, nil
				} else {
					until = tuning.observeAmbiguous429(now, time.Time{}, slot, group, active)
				}
				if !until.IsZero() != (i+1 == tc.wantAt) {
					t.Fatalf("unexpected cooldown at sample %d: %v", i+1, until)
				}
				now = now.Add(tc.gap)
			}
		})
	}
}

func TestSiteProbeAmbiguous429KeepsResultsAndDoesNotReplay(t *testing.T) {
	for _, widespread := range []bool{false, true} {
		t.Run(fmt.Sprintf("widespread=%t", widespread), func(t *testing.T) {
			s, id, _ := newAPITestService(t)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			db := s.control.db
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := db.ExecContext(ctx, q, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`UPDATE console_sub_accounts SET state='running',job_id='job',probe_limits='{"rpm_limit":480,"concurrency":1}' WHERE id=$1`, id)
			for group := 912; group < 916; group++ {
				key, err := s.control.encrypt(fmt.Sprintf("fixture-%d", group))
				if err != nil {
					t.Fatal(err)
				}
				exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,encrypted_key) VALUES($1,$2,'fixture','openai',$3)`, id, group, key)
				exec(`INSERT INTO console_sub_models(account_id,group_id,model,state,result) VALUES
 ($1,$2,'probe-model','queued','{"availability":{"status":"success","text":"prior"}}')`, id, group)
			}
			var limitedCalls, healthyCalls atomic.Int32
			withSpendUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				key := r.Header.Get("Authorization")
				if strings.HasSuffix(key, "912") || widespread && (strings.HasSuffix(key, "913") || strings.HasSuffix(key, "914")) {
					limitedCalls.Add(1)
					w.Header().Set("Retry-After", "60")
					w.WriteHeader(429)
					fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded"}}`)
					return
				}
				healthyCalls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n")
			}))
			err := s.subTestTargets(ctx, id, "https://usage.example", "job", false)
			wantRejected := 1
			if widespread {
				wantRejected = 3
				var pause *subSyncPause
				if !errors.As(err, &pause) || time.Until(pause.until) < 58*time.Second || healthyCalls.Load() != 0 {
					t.Fatalf("expected a shared Retry-After before dispatching the next item: %v %v %d", err, pause, healthyCalls.Load())
				}
			} else if err != nil || healthyCalls.Load() != 3 {
				t.Fatalf("an isolated 429 stopped healthy work: %v %d", err, healthyCalls.Load())
			}
			var cooling bool
			var rpm, concurrency, stable int
			if err = db.QueryRowContext(ctx, `SELECT retry_at>now(),(model_tuning->>'RPM')::int,(model_tuning->>'Current')::int,
 (model_tuning->>'Stable')::int FROM console_site_detection_limits WHERE scope=$1`, siteModelScope(id)).Scan(&cooling, &rpm, &concurrency, &stable); err != nil || cooling != widespread || rpm != 0 || concurrency != 1 || stable != 1 {
				t.Fatal(cooling, rpm, concurrency, stable, err)
			}
			if widespread {
				// A replacement process can resume untouched work after cooldown.
				exec(`UPDATE console_site_detection_limits SET retry_at=now()-interval '1 second',next_at=now() WHERE scope=$1`, siteModelScope(id))
				next := &Service{control: s.control}
				if err = next.subTestTargets(ctx, id, "https://usage.example", "job", false); err != nil || healthyCalls.Load() != 1 {
					t.Fatal(err, healthyCalls.Load())
				}
			}
			var rejected, done int
			if err = db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE state='rejected' AND message LIKE 'HTTP 429%' AND result->'availability'->>'text'='prior'),
 count(*) FILTER (WHERE state='done' AND result->'availability'->>'status'='success') FROM console_sub_models WHERE account_id=$1`, id).Scan(&rejected, &done); err != nil || rejected != wantRejected || done != 4-wantRejected || limitedCalls.Load() != int32(wantRejected) {
				t.Fatal(rejected, done, limitedCalls.Load(), err)
			}
		})
	}
}

func TestSiteProbeAmbiguous429SkipsOnlyOneCapabilityModel(t *testing.T) {
	for _, kind := range []string{"compaction", "tool_use"} {
		t.Run(kind, func(t *testing.T) {
			s, id, _ := newAPITestService(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			db := s.control.db
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := db.ExecContext(ctx, q, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`UPDATE console_sub_accounts SET state='running',job_id='job',probe_limits='{"rpm_limit":480}' WHERE id=$1`, id)
			key, err := s.control.encrypt("test-fixture")
			if err != nil {
				t.Fatal(err)
			}
			exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,encrypted_key,`+kind+`_state,`+kind+`) VALUES
 ($1,912,'fixture','openai',$2,'queued','{"status":"supported","model":"gpt-a","checked_at":123,"attempts":[]}')`, id, key)
			exec(`INSERT INTO console_sub_models(account_id,group_id,model,state,result) VALUES
 ($1,912,'gpt-a','done','{"availability":{"status":"success"}}'),($1,912,'gpt-b','done','{"availability":{"status":"success"}}')`, id)
			var calls atomic.Int32
			withSpendUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if subFixtureProbeModel(r) == "gpt-a" {
					w.WriteHeader(429)
					fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded"}}`)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, toolUseSSE([]toolUseItem{validToolUseItem()}, nil))
			}))
			if err := s.subRunCapabilities(ctx, id, "https://usage.example", "job", kind, ""); err != nil || calls.Load() != 2 {
				t.Fatal("sibling model did not run", err, calls.Load())
			}
			var raw []byte
			if err := db.QueryRowContext(ctx, `SELECT `+kind+` FROM console_sub_targets WHERE account_id=$1 AND group_id=912`, id).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var saved subCapabilityResult
			if err := json.Unmarshal(raw, &saved); err != nil {
				t.Fatal(err)
			}
			prior := toolUseModelResults(&saved)["gpt-a"]
			if prior == nil || prior.CheckedAt != 123 || prior.Status != "supported" {
				t.Fatal("prior evidence lost", string(raw))
			}
		})
	}
}
