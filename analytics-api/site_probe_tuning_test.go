package main

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestSiteProbeDropsOnlyLegacyRPMLearning(t *testing.T) {
	now := time.Now()
	declared := 20
	p := modelProbeProfile("https://fixture.example", subProbeLimits{DeclaredConcurrency: &declared})
	legacy := siteProbeTuning{Profile: p.id, Batch: "batch", Revision: 5, Current: 8, Stable: 4, Upper: 16,
		RPM: 1, RPMLimitedAt: now, UpdatedAt: now, Verified: []int{2, 4}}
	clean, changed := p.apply(legacy, "batch", now)
	if !changed || clean.Revision != 6 || clean.Current != 2 || clean.Stable != 4 || clean.Upper != 16 || p.effectiveRPM(clean) != 30 {
		t.Fatalf("legacy RPM did not restart conservatively: %+v", clean)
	}
	clean.backoff(p, siteProbeRateLimit, now)
	clean, changed = p.apply(clean, "batch", now)
	if changed || p.effectiveRPM(clean) != 23 || clean.Current != 2 {
		t.Fatalf("explicit account RPM feedback was not retained: %+v", clean)
	}
}

func TestSiteProbeTuningFindsAndRemembersStableConcurrency(t *testing.T) {
	p := modelProbeProfile("https://fixture.example", subProbeLimits{})
	now := time.Now()
	tuning, _ := p.apply(siteProbeTuning{}, "first", now)
	for _, level := range []int{2, 4, 8, 16, 32, 64, 100} {
		if tuning.Current != level {
			t.Fatalf("got level %d, want %d", tuning.Current, level)
		}
		for range min(50, max(4, level/2)) {
			now = now.Add(time.Second / time.Duration(level))
			tuning.observe(p, siteProbeSample{group: 1, model: "available", started: now.Add(-time.Millisecond),
				duration: time.Millisecond, peak: level, backlog: true, success: true}, now)
		}
	}
	tuning, _ = p.apply(tuning, "second", now.Add(time.Hour))
	if tuning.Current != 100 || tuning.Stable != 100 || p.effectiveRPM(tuning) != 3000 {
		t.Fatalf("stable capacity not reused: %+v", tuning)
	}
	for _, want := range []int{75, 56, 42, 31, 23, 17, 12, 9, 6, 4, 3, 2} {
		if !tuning.backoff(p, siteProbeConcurrencyLimit, now) || tuning.Current != want {
			t.Fatalf("got %d, want backoff to %d", tuning.Current, want)
		}
		if want == 75 {
			resumed, _ := p.apply(tuning, "after-throttle", now.Add(time.Hour))
			if resumed.Current != 64 || resumed.Stable != 64 {
				t.Fatalf("did not resume at the highest remaining verified level: %+v", resumed)
			}
		}
	}
	if tuning.backoff(p, siteProbeConcurrencyLimit, now) {
		t.Fatal("reduced below the automatic floor")
	}
	tuning.Stable, tuning.Current = 64, 64
	tuning.backoff(p, siteProbeRateLimit, now)
	if tuning.Current != 64 || p.effectiveRPM(tuning) >= 1920 {
		t.Fatal("RPM throttle changed concurrency or did not reduce RPM")
	}
	tuning, _ = p.apply(tuning, "expired", now.Add(25*time.Hour))
	if tuning.Current != 2 || p.effectiveRPM(tuning) != 30 {
		t.Fatal("expired history must start at 2 with a fresh rate")
	}
}

func TestSiteProbeTuningOnlyBacksOffForBroadRegression(t *testing.T) {
	p := modelProbeProfile("https://fixture.example", subProbeLimits{})
	now := time.Now()
	for _, broad := range []bool{false, true} {
		tuning, _ := p.apply(siteProbeTuning{}, "first", now)
		tuning.Current, tuning.Stable = 8, 4
		tuning.Healthy = map[string]int64{"1:a": 200, "2:b": 200}
		for i := range 4 {
			sample := siteProbeSample{group: 1, model: "a", started: now.Add(-time.Second), unavailable: true}
			if broad && i%2 == 1 {
				sample.group, sample.model = 2, "b"
			}
			tuning.observe(p, sample, now)
		}
		if broad && tuning.Current != 4 || !broad && tuning.Current != 8 {
			t.Fatalf("broad=%t, got level %d", broad, tuning.Current)
		}
	}
}

func TestSiteProbeUnauthorizedCanExploreWithoutVerifyingCapacity(t *testing.T) {
	p := modelProbeProfile("https://fixture.example", subProbeLimits{})
	now := time.Now()
	tuning, _ := p.apply(siteProbeTuning{}, "batch", now)
	for _, level := range []int{2, 4} {
		if tuning.Current != level {
			t.Fatalf("current level=%d, want %d", tuning.Current, level)
		}
		for range 4 {
			now = now.Add(time.Second / time.Duration(level))
			tuning.observe(p, siteProbeSample{group: 1, model: "fixture", started: now.Add(-time.Millisecond),
				peak: level, backlog: true, unauthorized: true}, now)
		}
	}
	if tuning.Current != 8 || tuning.Stable != 2 || len(tuning.Verified) != 0 || len(tuning.Healthy) != 0 {
		t.Fatalf("401 should explore without verifying model capacity: %+v", tuning)
	}
	next, _ := p.apply(tuning, "next-batch", now.Add(time.Minute))
	if next.Current != 2 {
		t.Fatalf("next batch should start at the last stable level, got %d", next.Current)
	}
}

func TestSiteProbeDispatchRampsOnHTTP401(t *testing.T) {
	s, id, _ := newAPITestService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db := s.control.db
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	key, err := s.control.encrypt("fixture")
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE console_sub_accounts SET state='queued',job_kind='check',probe_limits='{"declared_concurrency":99999}' WHERE id=$1`, id)
	exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,encrypted_key) VALUES($1,911,'fixture','openai',$2),($1,912,'fixture','openai',$2)`, id, key)
	exec(`INSERT INTO console_sub_models(account_id,group_id,model,state)
 SELECT $1,g.id,'fixture-model-'||n::text,'queued' FROM (VALUES (911),(912)) AS g(id) CROSS JOIN generate_series(1,4) n`, id)
	var calls atomic.Int32
	withSpendUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	job, err := s.subClaimJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.subTestTargets(ctx, id, "https://usage.example", job.token, false); err != nil {
		t.Fatal(err)
	}
	var current, stable, learnedRPM, rejections int
	var cooling bool
	if err := db.QueryRowContext(ctx, `SELECT (model_tuning->>'Current')::int,(model_tuning->>'Stable')::int,
 (model_tuning->>'RPM')::int,retry_at>now() FROM console_site_detection_limits WHERE scope=$1`, siteModelScope(id)).Scan(&current, &stable, &learnedRPM, &cooling); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM console_sub_models WHERE account_id=$1 AND state='rejected' AND message LIKE 'HTTP 401%'`, id).Scan(&rejections); err != nil {
		t.Fatal(err)
	}
	if current < 4 || stable != 2 || learnedRPM != 0 || cooling || calls.Load() != 8 || rejections != 8 {
		t.Fatalf("unexpected dispatch result: current=%d stable=%d learnedRPM=%d cooling=%t requests=%d rejected=%d", current, stable, learnedRPM, cooling, calls.Load(), rejections)
	}
}

func TestSiteProbeDispatchLearnsAndResumesManualBatch(t *testing.T) {
	s, id, _ := newAPITestService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	db := s.control.db
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	key, err := s.control.encrypt("fixture")
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE console_sub_accounts SET state='queued',job_kind='check',probe_limits='{"rpm_limit":480}' WHERE id=$1`, id)
	exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,encrypted_key) VALUES($1,912,'fixture','openai',$2)`, id, key)
	exec(`INSERT INTO console_sub_models(account_id,group_id,model,state)
 SELECT $1,912,'fixture-model-'||lpad(n::text,2,'0'),'queued' FROM generate_series(1,24) n`, id)
	var calls, active, peak atomic.Int32
	var throttle atomic.Bool
	withSpendUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		defer active.Add(-1)
		for seen := peak.Load(); n > seen && !peak.CompareAndSwap(seen, n); seen = peak.Load() {
		}
		calls.Add(1)
		if throttle.Load() && n >= 2 {
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"code":"concurrency_limit_exceeded","message":"Concurrency limit exceeded for user"}}`)
			return
		}
		time.Sleep(550 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n")
	}))

	// Use the main dispatcher directly with the fixture's existing test key.
	job, err := s.subClaimJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.subTestTargets(ctx, id, "https://usage.example", job.token, false); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 24 || peak.Load() < 4 {
		t.Fatalf("expected all 24 probes and live ramp, calls=%d peak=%d", calls.Load(), peak.Load())
	}
	var learned int
	if err := db.QueryRowContext(ctx, `SELECT (model_tuning->>'Stable')::int FROM console_site_detection_limits WHERE scope=$1`, siteModelScope(id)).Scan(&learned); err != nil || learned < 4 {
		t.Fatal(learned, err)
	}

	exec(`UPDATE console_sub_accounts SET provider_kind='sub2api',state='queued',job_kind='check',job_id='',lease_until=NULL WHERE id=$1`, id)
	exec(`UPDATE console_sub_models SET state='queued' WHERE account_id=$1 AND group_id=912 AND model IN ('fixture-model-01','fixture-model-02','fixture-model-03')`, id)
	throttle.Store(true)
	if !s.subWorkOne(ctx) {
		t.Fatal("manual check not claimed")
	}
	var phase, run string
	var paused bool
	if err := db.QueryRowContext(ctx, `SELECT sync_phase,sync_run_id,job_id='' AND lease_until IS NULL AND sync_resume_at>now()
 FROM console_sub_accounts WHERE id=$1`, id).Scan(&phase, &run, &paused); err != nil || phase != "waiting_models" || !paused {
		t.Fatal(phase, run, paused, err)
	}
	if _, err := s.subClaimJob(ctx); err == nil {
		t.Fatal("claimed before Retry-After")
	}
	var complete int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM console_sub_models WHERE account_id=$1 AND sync_run_id=$2 AND state='done'`, id, run).Scan(&complete); err != nil || complete < 1 {
		t.Fatal(complete, err)
	}
	exec(`UPDATE console_sub_accounts SET sync_resume_at=now() WHERE id=$1`, id)
	exec(`UPDATE console_site_detection_limits SET retry_at=now(),next_at=now() WHERE scope=$1`, siteModelScope(id))
	throttle.Store(false)
	before := calls.Load()
	if !s.subWorkOne(ctx) || calls.Load()-before != 3-int32(complete) {
		t.Fatalf("manual resume replayed completed work or missed queued work: got %d new requests, previously done %d", calls.Load()-before, complete)
	}
}
