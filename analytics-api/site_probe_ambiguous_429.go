package main

import (
	"context"
	"encoding/json"
	"log"
	"time"
)

const (
	siteProbe429Window   = time.Minute
	siteProbe429Cooldown = 30 * time.Second
)

type siteProbe429Wave struct {
	Started, RetryAt time.Time
	FirstGroup       int64
	Count            int
	AcrossGroups     bool
	Replied          map[string]bool `json:",omitempty"`
}

// A wave is not evidence of account-wide throttling until its in-flight
// peers have all replied. Another outcome invalidates the whole wave, even
// if it arrived before the first 429. Serial detection still requires a
// short streak across more than one group rather than a single rejection.
func (t *siteProbeTuning) observeAmbiguous429(now, retryAt time.Time, slot siteProbeReservation, group int64, peers map[string]bool) time.Time {
	if t.LastOtherHTTP.After(slot.at) {
		return time.Time{}
	}
	if t.Ambiguous429 == nil || now.Sub(t.Ambiguous429.Started) >= siteProbe429Window {
		t.Ambiguous429 = &siteProbe429Wave{Started: now}
	}
	w := t.Ambiguous429
	// Recent 429 responders can still hold their slots while committing or
	// closing a response. Count only peers whose outcome is actually unknown.
	replied := map[string]bool{slot.id: true}
	waiting := false
	for peer := range peers {
		if w.Replied[peer] {
			replied[peer] = true
		} else {
			waiting = true
		}
	}
	w.Replied = replied
	w.Count++
	if group > 0 {
		if w.FirstGroup == 0 {
			w.FirstGroup = group
		} else if w.FirstGroup != group {
			w.AcrossGroups = true
		}
	}
	if retryAt.After(w.RetryAt) {
		w.RetryAt = retryAt
	}
	if w.Count < 3 || !w.AcrossGroups || waiting {
		return time.Time{}
	}
	t.Ambiguous429 = nil
	if cooldown := now.Add(siteProbe429Cooldown); cooldown.After(w.RetryAt) {
		return cooldown
	}
	return w.RetryAt
}

// Use the admission lock to snapshot the wave and update it across workers
// and replicas. No network I/O happens under this lock.
func (t siteProbeTransport) recordProbeHTTPOutcome(slot siteProbeReservation, limited bool, retryAt time.Time, dispatch *siteProbeDispatch) *subSyncPause {
	if slot.id == "" {
		return nil
	}
	pause, err := t.saveProbeHTTPOutcome(slot, limited, retryAt, dispatch)
	if err != nil {
		log.Printf("event=site_probe_tuning_failed stage=ambiguous_429 class=%s", databaseErrorClass(err))
	}
	return pause
}

func (t siteProbeTransport) saveProbeHTTPOutcome(slot siteProbeReservation, limited bool, retryAt time.Time, dispatch *siteProbeDispatch) (*subSyncPause, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if !limited {
		// A competing response is the common path. One atomic update resets
		// the wave and records a timestamp for slow peers admitted before it.
		_, err := t.s.control.db.ExecContext(ctx, `UPDATE console_site_detection_limits
 SET model_tuning=jsonb_set(model_tuning-'Ambiguous429','{LastOtherHTTP}',to_jsonb(clock_timestamp()))
 WHERE scope=$1 AND retry_at<=$2 AND model_tuning->>'Profile'=$3`, t.budget.scope, slot.at, t.budget.profile.id)
		return nil, err
	}
	tx, err := t.s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var raw []byte
	var retry, now time.Time
	err = tx.QueryRowContext(ctx, `WITH locked AS MATERIALIZED (
 SELECT model_tuning,retry_at FROM console_site_detection_limits WHERE scope=$1 FOR UPDATE
 ) SELECT model_tuning,retry_at,clock_timestamp() FROM locked`, t.budget.scope).Scan(&raw, &retry, &now)
	if err != nil {
		return nil, err
	}
	// Late responses from before a cooldown cannot contribute to a new one.
	if retry.After(slot.at) {
		return nil, nil
	}
	var tuning siteProbeTuning
	if err := json.Unmarshal(raw, &tuning); err != nil {
		return nil, err
	}
	if tuning.Profile != t.budget.profile.id || tuning.LastOtherHTTP.After(slot.at) {
		return nil, nil
	}
	var peers map[string]bool
	var pending []byte
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(jsonb_object_agg(slot,true),'{}'::jsonb)
 FROM console_site_detection_slots WHERE scope=$1 AND slot<>$2 AND until_at>$3`, t.budget.scope, slot.id, now).Scan(&pending); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(pending, &peers); err != nil {
		return nil, err
	}
	var pause *subSyncPause
	if until := tuning.observeAmbiguous429(now, retryAt, slot, t.budget.groupID, peers); !until.IsZero() {
		retry = until
		// Reset only the ongoing throughput experiment, not learned limits.
		pause = &subSyncPause{phase: "waiting_models", until: retry}
		tuning.Revision++
		tuning.Window, tuning.PreviousGoodput = siteProbeWindow{}, 0
	}
	if _, err := tx.ExecContext(ctx, `UPDATE console_site_detection_limits SET model_tuning=$2,retry_at=$3 WHERE scope=$1`, t.budget.scope, mustJSON(tuning), retry); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if pause != nil {
		dispatch.update(tuning)
	}
	return pause, nil
}
