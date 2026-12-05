package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSiteCapabilityPoolRefillsBeforeSlowSiblingFinishes(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	pool := newSiteCapabilityPool(2)
	defer pool.close()
	started := make(chan int, 3)
	release := [3]chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		pool.probe(ctx, len(release), true, func(i int) bool {
			started <- i
			select {
			case <-release[i]:
			case <-ctx.Done():
			}
			return true
		})
	}()
	defer func() { cancel(); <-done }()
	next := func() int {
		t.Helper()
		select {
		case i := <-started:
			return i
		case <-ctx.Done():
			t.Fatal("a free worker did not accept queued work")
			return -1
		}
	}
	a, b := next(), next()
	if a+b != 1 {
		t.Fatal("wrong initial work", a, b)
	}
	close(release[b])
	if i := next(); i != 2 {
		t.Fatal("did not refill freed slot", i)
	}
	close(release[a])
	close(release[2])
	<-done
}

func TestSubSiteCapabilitiesOverlapWithSharedHTTPBudget(t *testing.T) {
	s, id, _ := newAPITestService(t)
	db := s.control.db
	job := claimHandoffFixture(t, s, id, `["gpt-a","gpt-b","gpt-c"]`)
	key, err := s.control.encrypt("fixture-key")
	if err != nil {
		t.Fatal(err)
	}
	handoffFixtureExec(t, db, `UPDATE console_sub_accounts SET probe_limits='{"rpm_limit":480,"concurrency":3}' WHERE id=$1`, id)
	budget, err := s.readSiteModelBudget(t.Context(), id, 1)
	if err != nil {
		t.Fatal(err)
	}
	tuning := siteProbeTuning{Profile: budget.profile.id, Batch: job.run, Current: 3, Stable: 3, Upper: 3, UpdatedAt: time.Now()}
	handoffFixtureExec(t, db, `INSERT INTO console_site_detection_limits(scope,model_tuning) VALUES($1,$2)`, budget.scope, mustJSON(tuning))
	handoffFixtureExec(t, db, `INSERT INTO console_sub_targets(account_id,group_id,name,platform,state,encrypted_key,remote_key_id,sync_run_id,sync_key_state)
 VALUES($1,1,'fixture','openai','done',$2,31,$3,'ready')`, id, key, job.run)
	handoffFixtureExec(t, db, `INSERT INTO console_sub_models(account_id,group_id,model,state,result,sync_run_id,pending_tiers)
 VALUES($1,1,'gpt-a','done','{"availability":{"status":"success"}}',$2,ARRAY['fast','ultrafast']),
 ($1,1,'gpt-b','done','{"availability":{"status":"success"}}',$2,'{}'),
 ($1,1,'gpt-c','done','{"availability":{"status":"success"}}',$2,'{}')`, id, job.run)

	type event struct{ kind, model string }
	started := make(chan event, 10)
	release := make(chan struct{})
	var active, peak, compactions, tools, tiers atomic.Int32
	withSpendUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		compact := subFixtureCompaction(r)
		var req struct {
			Model string
			Tier  string `json:"service_tier"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		kind := "tool"
		var toolNumber int32
		switch {
		case compact:
			kind = "compaction"
			compactions.Add(1)
		case req.Tier != "":
			kind = req.Tier
			tiers.Add(1)
		default:
			toolNumber = tools.Add(1)
		}
		started <- event{kind, req.Model}
		// Hold two independent tools and compaction open together. Tiers
		// still share the same slots but do not block this assertion.
		if compact || toolNumber > 0 && toolNumber <= 2 {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		switch {
		case compact:
			compactSSE(w, req.Model, `[{"type":"compaction","encrypted_content":"opaque"}]`)
		case req.Tier != "":
			fmt.Fprintf(w, `{"id":"resp-tier","model":%q,"service_tier":%q,"status":"completed","output":[]}`, req.Model, req.Tier)
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, toolUseSSE([]toolUseItem{validToolUseItem()}, nil))
		}
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	if err = s.subQueueSyncCapabilities(ctx, id, job.token); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.subRunCapabilities(ctx, id, job.base, job.token, "sync", job.run) }()
	completed := false
	defer func() {
		cancel()
		// Join before the fake transport is restored by test cleanup.
		if !completed {
			<-done
		}
	}()
	seenCompact, seenTools := false, map[string]bool{}
	for !seenCompact || len(seenTools) < 2 {
		select {
		case e := <-started:
			if e.kind == "compaction" {
				seenCompact = true
			}
			if e.kind == "tool" {
				seenTools[e.model] = true
			}
		case <-ctx.Done():
			t.Fatal("capability requests did not overlap", seenCompact, seenTools)
		}
	}
	close(release)
	err = <-done
	completed = true
	if err != nil {
		t.Fatal(err)
	}
	if peak.Load() != 3 || compactions.Load() != 1 || tools.Load() != 3 || tiers.Load() != 2 {
		t.Fatal("incorrect request counts or cap", peak.Load(), compactions.Load(), tools.Load(), tiers.Load())
	}
	var compactState, toolState string
	if err := db.QueryRow(`SELECT compaction_state,tool_use_state FROM console_sub_targets WHERE account_id=$1`, id).Scan(&compactState, &toolState); err != nil || compactState != "done" || toolState != "done" {
		t.Fatal("results not persisted", compactState, toolState, err)
	}
	if err := s.subRunCapabilities(ctx, id, job.base, job.token, "sync", job.run); err != nil || tiers.Load() != 2 {
		t.Fatal("finished tiers replayed", err, tiers.Load())
	}
}

func TestSubSiteMainProbeFillsBeforePersistingSlowResult(t *testing.T) {
	s, id, _ := newAPITestService(t)
	db := s.control.db
	job := claimHandoffFixture(t, s, id, `["gpt-a","gpt-b"]`)
	key, err := s.control.encrypt("fixture-key")
	if err != nil {
		t.Fatal(err)
	}
	handoffFixtureExec(t, db, `INSERT INTO console_sub_targets(account_id,group_id,name,platform,state,encrypted_key,remote_key_id,sync_run_id,sync_key_state)
 VALUES($1,1,'fixture','openai','queued',$2,31,$3,'ready')`, id, key, job.run)
	handoffFixtureExec(t, db, `INSERT INTO console_sub_models(account_id,group_id,model,state,sync_run_id)
 VALUES($1,1,'gpt-a','queued',$2),($1,1,'gpt-b','queued',$2)`, id, job.run)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, subSyncPlanKey{}, &subSyncPlan{run: job.run})
	ctx = withSubSyncModels(ctx, []string{"gpt-a", "gpt-b"})
	first, second := make(chan struct{}), make(chan struct{})
	unblock := make(chan struct{})
	withSpendUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		model := subFixtureProbeModel(r)
		switch model {
		case "gpt-a":
			close(first)
			select {
			case <-unblock:
			case <-r.Context().Done():
				return
			}
		case "gpt-b":
			close(second)
		default:
			t.Error("unexpected model", model)
		}
		subSSE(w, "test", model)
	}))
	done := make(chan error, 1)
	go func() { done <- s.subTestTargets(ctx, id, job.base, job.token, false) }()
	completed := false
	defer func() {
		cancel()
		if !completed {
			<-done
		}
	}()
	select {
	case <-first:
	case <-ctx.Done():
		t.Fatal("first model did not start")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT model FROM console_sub_models WHERE account_id=$1 AND model='gpt-a' FOR UPDATE`, id); err != nil {
		t.Fatal(err)
	}
	close(unblock)
	select {
	case <-second:
	case <-ctx.Done():
		t.Fatal("result persistence blocked the next model")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	err = <-done
	completed = true
	if err != nil {
		t.Fatal(err)
	}
	var queued string
	if err := db.QueryRow(`SELECT string_agg(array_to_string(pending_tiers,','),';' ORDER BY model)
 FROM console_sub_models WHERE account_id=$1 AND state='done'`, id).Scan(&queued); err != nil || queued != "fast,ultrafast;fast,ultrafast" {
		t.Fatal("main results and tier queue not committed together", queued, err)
	}
}

func TestSiteSyncHandoffDoesNotReplayClaimedTier(t *testing.T) {
	s, id, _ := newAPITestService(t)
	db := s.control.db
	job := claimHandoffFixture(t, s, id, `["gpt-a"]`)
	key, err := s.control.encrypt("fixture-key")
	if err != nil {
		t.Fatal(err)
	}
	handoffFixtureExec(t, db, `INSERT INTO console_sub_targets(account_id,group_id,name,platform,state,encrypted_key,sync_run_id,sync_key_state)
 VALUES($1,1,'fixture','openai','done',$2,$3,'ready')`, id, key, job.run)
	handoffFixtureExec(t, db, `INSERT INTO console_sub_models(account_id,group_id,model,state,result,sync_run_id,pending_tiers)
 VALUES($1,1,'gpt-a','done','{"availability":{"status":"success"}}',$2,ARRAY['fast','ultrafast'])`, id, job.run)
	// Isolate tier replay behavior from other already completed stages.
	handoffFixtureExec(t, db, `UPDATE console_sub_accounts SET sync_phase='capabilities' WHERE id=$1`, id)
	var fast, ultra atomic.Int32
	arrived := make(chan struct{})
	withSpendUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tier string `json:"service_tier"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		switch req.Tier {
		case "fast":
			if fast.Add(1) == 1 {
				close(arrived)
			}
			<-r.Context().Done()
		case "ultrafast":
			ultra.Add(1)
			fmt.Fprint(w, `{"id":"resp-ultrafast","model":"gpt-a","service_tier":"ultrafast","status":"completed","output":[]}`)
		default:
			t.Error("unexpected probe", req.Tier)
		}
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan struct{})
	job.phase = "capabilities"
	go func() {
		defer close(done)
		s.subRunJob(ctx, job)
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-arrived:
	case <-ctx.Done():
		t.Fatal("tier request did not start")
	}
	cancel()
	<-done
	resumed, err := s.subClaimJob(t.Context())
	if err != nil || resumed.phase != "capabilities" || resumed.run != job.run {
		t.Fatal("capability handoff lost", resumed.phase, err)
	}
	s.subRunJob(t.Context(), resumed)
	var state, tier, message string
	if err := db.QueryRow(`SELECT a.state,COALESCE(m.result->'service_tiers'->'ultrafast'->>'status',''),a.message
 FROM console_sub_accounts a JOIN console_sub_models m ON m.account_id=a.id WHERE a.id=$1`, id).Scan(&state, &tier, &message); err != nil ||
		state != "idle" || tier != "supported" || !strings.Contains(message, "未自动重发") || fast.Load() != 1 || ultra.Load() != 1 {
		t.Fatal("wrong resumed result or request counts", state, tier, message, fast.Load(), ultra.Load(), err)
	}
}

func TestSiteExpiredManualCheckClearsTierWorkButKeepsResult(t *testing.T) {
	s, id, _ := newAPITestService(t)
	db := s.control.db
	handoffFixtureExec(t, db, `UPDATE console_sub_accounts SET state='running',job_kind='check',job_id='expired',
 sync_phase='capabilities',lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, id)
	handoffFixtureExec(t, db, `INSERT INTO console_sub_targets(account_id,group_id,name,platform,state)
 VALUES($1,1,'fixture','openai','done')`, id)
	handoffFixtureExec(t, db, `INSERT INTO console_sub_models(account_id,group_id,model,state,result,pending_tiers,running_tiers)
 VALUES($1,1,'gpt-a','done','{"availability":{"status":"success"}}',ARRAY['ultrafast'],ARRAY['fast'])`, id)
	if err := s.subExpireJobs(t.Context()); err != nil {
		t.Fatal(err)
	}
	var accountState, modelState, result string
	var tierWork int
	err := db.QueryRow(`SELECT a.state,m.state,m.result->'availability'->>'status',cardinality(m.pending_tiers)+cardinality(m.running_tiers)
 FROM console_sub_accounts a JOIN console_sub_models m ON m.account_id=a.id WHERE a.id=$1`, id).Scan(&accountState, &modelState, &result, &tierWork)
	if err != nil || accountState != "interrupted" || modelState != "done" || result != "success" || tierWork != 0 {
		t.Fatal("expired manual check retained stale work or lost its result", accountState, modelState, result, tierWork, err)
	}
}
