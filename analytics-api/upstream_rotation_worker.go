package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"
)

const upstreamQuiet = 120 * time.Second

func (s *Service) startUpstream(ctx context.Context, j upstreamRotation, in upstreamCommand) (upstreamRotation, error) {
	if j.Reason != "" || in.Binding != j.binding() || in.Revision != j.Revision || !in.Confirmed || !validUpstreamOperation(in.Operation) {
		return j, errUpstreamConflict
	}
	j.ID, j.Nonce, j.RequestHash = in.Operation, randomID(), in.requestHash()
	j.Started = time.Now().UnixMilli()
	j.Since = j.Started
	j.Exclusive = in.Exclusive
	automatic := in.Candidate == ""
	if automatic && (!j.Managed || !j.Exclusive || in.RemoteID != 0) {
		return j, errUpstreamUnavailable
	}
	var err error
	// Capture real dispatch coverage before issuing any remote write.
	j.Baseline, err = s.upstreamEvidence(ctx, j, j.Previous, j.Started-time.Hour.Milliseconds(), j.Started)
	if err != nil {
		return j, err
	}
	if j.Baseline.Completed == 0 {
		return j, upstreamConflict("no_baseline")
	}
	secret := in.Candidate
	if automatic {
		j.Stage = "preparing"
		if j.Kind == "sub2api" {
			secret = "sk-" + randomID() + randomID()
		}
	} else {
		if !validUpstreamKey(secret) || tokenHash(secret) == j.Previous {
			return j, errUpstreamUnavailable
		}
		j.CandidateID = in.RemoteID
		if j.Account != "" {
			if j.CandidateID <= 0 || j.CandidateID == j.PreviousID {
				return j, errUpstreamUnavailable
			}
			next, e := s.remoteUpstream(ctx, &j, j.CandidateID, tokenHash(secret))
			if e != nil || !j.remoteMatches(next) || next.InUse {
				return j, errUpstreamUnavailable
			}
		} else if in.RemoteID != 0 || in.Exclusive {
			return j, errUpstreamUnavailable
		}
		j.Stage = "preloading"
	}
	var encrypted string
	if secret != "" {
		j.Candidate = tokenHash(secret)
		encrypted, err = s.control.encryptUpstreamSecret(j, secret)
		if err != nil {
			return j, err
		}
	}
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return j, err
	}
	defer tx.Rollback()
	policy, err := s.control.checkUpstreamTask(ctx, tx, j)
	if err != nil {
		return j, err
	}
	var exists bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_upstream_rotations WHERE operation_id=$1 OR
 (NOT finished AND (
 (stage<>'awaiting_external' AND (source_id=$2 OR (account_id=$3 AND $3<>''))) OR
 task->>'Candidate'=$4 OR (account_id=$3 AND $3<>'' AND group_id=$5))))`, j.ID, j.Source, j.Account, j.Previous, j.Group).Scan(&exists); err != nil || exists {
		return j, errUpstreamConflict
	}
	if err = s.control.checkUpstreamAccount(ctx, tx, j); err != nil {
		return j, err
	}
	if err = s.control.recheckUpstream(ctx, tx, j, j.PreviousID, j.Previous); err != nil {
		return j, err
	}
	reports, err := j.allReports(ctx, tx)
	if err != nil || j.gatewayBlockForStart(reports) != "" {
		return j, errUpstreamConflict
	}
	if !automatic {
		if err = s.control.confirmCandidate(ctx, tx, &j, policy); err != nil {
			return j, err
		}
	}
	if err = saveUpstream(ctx, tx, j, encrypted, j.Owner, 0); err != nil {
		return j, err
	}
	return j, tx.Commit()
}

func (j upstreamRotation) gatewayBlockForStart(reports []gatewayReceipt) string {
	j.Stage = "preparing"
	return j.gatewayBlock(reports, false)
}

func (s *controlStore) confirmCandidate(ctx context.Context, tx *sql.Tx, j *upstreamRotation, p upstreamPolicy) error {
	if !isCredentialHash(j.Candidate) || j.Candidate == j.Previous || slices.Contains(p.Retired, j.Candidate) || p.Aliases[j.Candidate] != "" {
		return errUpstreamConflict
	}
	var used bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_configured_channels WHERE active AND key_hashes ? $1)
 OR EXISTS(SELECT 1 FROM console_upstream_history WHERE key_hash=$1)
 OR EXISTS(SELECT 1 FROM console_sub_key_index WHERE key_hash=$1 AND (account_id,group_id,remote_key_id)<>($2,$3,$4))`,
		j.Candidate, j.Account, j.Group, j.CandidateID).Scan(&used); err != nil {
		return err
	}
	if used {
		return errUpstreamConflict
	}
	original, err := s.managedVersion(ctx, tx, j.Source, j.Revision)
	if err != nil {
		return err
	}
	if err = s.isolateCandidate(ctx, tx, *j, original.Bundle); err != nil {
		return err
	}
	if err = rejectRetiredUpstreamBundle(original.Bundle, []string{j.Candidate}); err != nil {
		return err
	}
	_, count, err := visitUpstreamSecrets(original.Bundle, j, func(key string) (string, error) {
		if tokenHash(key) == j.Previous {
			return "rotation-check", nil
		}
		return "", nil
	})
	if err != nil || count < len(j.Providers) {
		return errUpstreamConflict
	}
	j.Stage, j.Reason, j.Weight = "preloading", "", 0
	j.Since = time.Now().UnixMilli()
	return advanceUpstreamPolicy(ctx, tx, j, p)
}

// Account claims and every target write share the same row lock order.
// A running check has read the old secret; its lease must end before cutover.
func (s *controlStore) checkUpstreamAccount(ctx context.Context, tx *sql.Tx, j upstreamRotation) error {
	if j.Account == "" {
		return nil
	}
	var free bool
	err := tx.QueryRowContext(ctx, `SELECT state NOT IN ('running','queued') AND job_id='' AND sync_lease_until IS NULL
 FROM console_sub_accounts WHERE id=$1 AND owner=$2 AND base=$3 AND provider_kind=$4 FOR UPDATE`, j.Account, j.Owner, j.Site, j.Kind).Scan(&free)
	if err != nil {
		return err
	}
	if !free {
		return errControlsBusy
	}
	return nil
}

func (s *controlStore) switchUpstream(ctx context.Context, tx *sql.Tx, j *upstreamRotation, secret string, rollback bool) error {
	oldID, newID, from, to := j.PreviousID, j.CandidateID, j.Previous, j.Candidate
	if rollback {
		oldID, newID, from, to = newID, oldID, to, from
	}
	if err := s.checkUpstreamAccount(ctx, tx, *j); err != nil {
		return err
	}
	if err := s.recheckUpstream(ctx, tx, *j, oldID, from); err != nil {
		return err
	}
	if tokenHash(secret) != to {
		return errUpstreamConflict
	}
	if err := s.replaceUpstreamBundle(ctx, tx, j, from, secret); err != nil {
		return err
	}
	if err := s.replaceUpstreamInventory(ctx, tx, *j, from, to); err != nil {
		return err
	}
	if err := s.replaceUpstreamSnapshot(ctx, tx, *j, from, secret); err != nil {
		return err
	}
	if j.Account == "" {
		return nil
	}
	encrypted, err := s.encrypt(secret)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE console_sub_targets SET routing_key_id=$4,encrypted_routing_key=$5,
 remote_key_id=CASE WHEN $6 THEN $4 ELSE remote_key_id END,
 encrypted_key=CASE WHEN $6 THEN $5 ELSE encrypted_key END
 WHERE account_id=$1 AND group_id=$2 AND routing_key_id=$3 AND active AND (remote_key_id=$3)=$6`,
		j.Account, j.Group, oldID, newID, encrypted, j.Shared)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return errUpstreamConflict
	}
	for id, hash := range map[int64]string{oldID: from, newID: to} {
		result, err = tx.ExecContext(ctx, `INSERT INTO console_upstream_history(account_id,group_id,site,remote_key_id,key_hash,logical_id,operation_id)
    VALUES($1,$2,$3,$4,$5,coalesce((SELECT logical_id FROM console_upstream_history WHERE account_id=$1 AND remote_key_id=$6),$7),$7)
    ON CONFLICT(account_id,remote_key_id) DO UPDATE SET key_hash=excluded.key_hash
    WHERE console_upstream_history.site=excluded.site AND console_upstream_history.key_hash=excluded.key_hash AND console_upstream_history.group_id=excluded.group_id`,
			j.Account, j.Group, j.Site, id, hash, oldID, j.ID)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return errUpstreamConflict
		}
	}
	return nil
}

func (s *controlStore) replaceUpstreamSnapshot(ctx context.Context, tx *sql.Tx, j upstreamRotation, from, secret string) error {
	var enc string
	err := tx.QueryRowContext(ctx, `SELECT encrypted_snapshot FROM console_control_snapshots WHERE source_id=$1 AND encrypted_snapshot<>'' FOR UPDATE`, j.Source).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	plain, err := s.decrypt(enc)
	if err != nil {
		return err
	}
	bundle, err := json.Marshal(managedBundle{Schema: 1, Base: json.RawMessage("{}"), Controls: json.RawMessage(plain)})
	if err != nil {
		return err
	}
	updated, count, err := visitUpstreamSecrets(bundle, &j, func(key string) (string, error) {
		if tokenHash(key) == from {
			return secret, nil
		}
		return "", nil
	})
	if err != nil || count == 0 {
		return err
	}
	var next managedBundle
	if err = json.Unmarshal(updated, &next); err != nil {
		return err
	}
	cipher, err := s.encrypt(string(next.Controls))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE console_control_snapshots SET encrypted_snapshot=$2,saved_at=now() WHERE source_id=$1`, j.Source, cipher)
	return err
}

func (s *Service) upstreamLoop(ctx context.Context) {
	if os.Getenv("ROTATION_SOURCE_ID") == "" || os.Getenv("ROTATION_STRICT_ROLES") != "true" {
		return
	}
	for waitStartup(ctx, 10*time.Second) {
		run, cancel := context.WithTimeout(ctx, 40*time.Second)
		s.nextUpstream(run)
		cancel()
	}
}

func (s *Service) nextUpstream(ctx context.Context) {
	source := os.Getenv("ROTATION_SOURCE_ID")
	var id string
	err := s.control.db.QueryRowContext(ctx, `SELECT operation_id FROM console_upstream_rotations WHERE source_id=$1 AND NOT finished
 AND next_run<=clock_timestamp() AND stage<>'awaiting_external' ORDER BY next_run LIMIT 1`, source).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		s.runUpstreamSchedule(ctx, source)
		return
	}
	if err != nil {
		return
	}
	unlock, err := s.control.lockControls(ctx, "upstream:"+source)
	if err != nil {
		return
	}
	defer unlock()
	if err = s.stepUpstream(ctx, source, id); err != nil {
		// No credential material, URLs or remote error bodies are persisted.
		reason := "read_failed"
		if errors.Is(err, errControlsBusy) {
			reason = "account_busy"
		}
		if errors.Is(err, errUpstreamConflict) {
			reason = "binding_changed"
		}
		if errors.Is(err, errUpstreamUnavailable) {
			reason = "remote_unverified"
		}
		s.recordUpstreamWait(ctx, source, id, reason)
	}
}

func (s *Service) recordUpstreamWait(ctx context.Context, source, id, reason string) {
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	j, encrypted, err := loadUpstream(ctx, tx, source, id, true)
	if err != nil || j.finished() {
		return
	}
	actor := ""
	if j.Stage == "creating" {
		reason = "creation_pending"
	}
	if j.Reason != reason {
		actor = "worker"
	}
	j.Reason = reason
	j.Failures = min(j.Failures+1, 6)
	if !j.Sealed {
		j.QuietSince = 0
	}
	if saveUpstream(ctx, tx, j, encrypted, actor, time.Duration(1<<j.Failures)*10*time.Second) == nil {
		_ = tx.Commit()
	}
}

// Workers read remote state outside transactions. Only the holder that commits
// an intent may issue its single write. A restart resumes in read-only mode.
func (s *Service) stepUpstream(ctx context.Context, source, id string) error {
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	j, encrypted, err := loadUpstream(ctx, tx, source, id, false)
	tx.Rollback()
	if err != nil || j.finished() {
		return err
	}
	if !s.upstreamOwner(ctx, j.Owner) || j.Source != os.Getenv("ROTATION_SOURCE_ID") || os.Getenv("ROTATION_STRICT_ROLES") != "true" {
		return errUpstreamConflict
	}
	src, err := s.control.source(ctx, source)
	if err != nil || controlTarget(src) != j.Target {
		return errUpstreamConflict
	}
	switch j.Stage {
	case "preparing", "creating":
		return s.prepareUpstream(ctx, j, encrypted)
	case "revoking", "cleaning":
		return s.finishUpstream(ctx, j, encrypted)
	case "awaiting_external":
		return nil
	case "preloading", "canary", "expanding", "draining", "rolling_back":
		return s.advanceUpstream(ctx, j, encrypted)
	default:
		return errUpstreamConflict
	}
}

func (s *Service) prepareUpstream(ctx context.Context, j upstreamRotation, encrypted string) error {
	old, err := s.remoteUpstream(ctx, &j, j.PreviousID, j.Previous)
	if err != nil || !j.remoteMatches(old) {
		return errUpstreamUnavailable
	}
	var secret string
	if encrypted != "" {
		secret, err = s.control.upstreamSecret(j, encrypted)
		if err != nil {
			return err
		}
	}
	var next int64
	if j.Stage == "preparing" {
		tx, e := s.control.db.BeginTx(ctx, nil)
		if e != nil {
			return e
		}
		defer tx.Rollback()
		if _, e = s.control.checkUpstreamTask(ctx, tx, j); e != nil {
			return e
		}
		if e = s.control.checkUpstreamAccount(ctx, tx, j); e != nil {
			return e
		}
		if e = s.control.recheckUpstream(ctx, tx, j, j.PreviousID, j.Previous); e != nil {
			return e
		}
		reports, e := j.allReports(ctx, tx)
		if e != nil || j.gatewayBlock(reports, false) != "" {
			return errUpstreamConflict
		}
		j.Stage = "creating"
		j.Reason = "creation_pending"
		if e = saveUpstream(ctx, tx, j, encrypted, "worker", 20*time.Second); e != nil {
			return e
		}
		if e = tx.Commit(); e != nil {
			return e
		}
		next, secret, err = s.issueUpstream(ctx, j, old, secret)
	} else {
		next, secret, err = s.findUpstreamCandidate(ctx, j, secret)
	}
	if err != nil {
		return errUpstreamUnavailable
	}
	j.CandidateID, j.Candidate, j.Created = next, tokenHash(secret), true
	candidate, err := s.remoteUpstream(ctx, &j, next, j.Candidate)
	if err != nil || !j.remoteMatches(candidate) || candidate.InUse {
		return errUpstreamUnavailable
	}
	encrypted, err = s.control.encryptUpstreamSecret(j, secret)
	if err != nil {
		return err
	}
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := s.control.checkUpstreamTask(ctx, tx, j)
	if err != nil {
		return err
	}
	if err = s.control.confirmCandidate(ctx, tx, &j, p); err != nil {
		return err
	}
	if err = saveUpstream(ctx, tx, j, encrypted, "worker", 10*time.Second); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) advanceUpstream(ctx context.Context, j upstreamRotation, encrypted string) error {
	now := time.Now().UnixMilli()
	var err error
	priorStage, priorReason := j.Stage, j.Reason
	j.Reason = ""
	if j.Weight > 0 && now > j.Since {
		j.Samples, err = s.upstreamEvidence(ctx, j, j.Candidate, j.Since, now)
		if err != nil {
			return err
		}
	}
	eligible := j.Weight == 0 || j.sampleBlock(now) == ""
	var lastUsed int64
	if eligible && !j.Held && j.Account != "" && j.Stage != "rolling_back" {
		previous, e := s.remoteUpstream(ctx, &j, j.PreviousID, j.Previous)
		if e != nil || !j.remoteMatches(previous) {
			return errUpstreamUnavailable
		}
		candidate, e := s.remoteUpstream(ctx, &j, j.CandidateID, j.Candidate)
		if e != nil || !j.remoteMatches(candidate) {
			return errUpstreamUnavailable
		}
		lastUsed = previous.LastUsed
		if j.Weight == 100 && previous.InUse {
			j.Reason = "external_use"
		}
	}
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	policy, err := s.control.checkUpstreamTask(ctx, tx, j)
	if err != nil {
		return err
	}
	reports, err := j.allReports(ctx, tx)
	if err != nil {
		return err
	}
	if block := j.gatewayBlock(reports, j.Weight == 100 || j.Stage == "rolling_back"); block != "" {
		j.Reason = block
		j.QuietSince = 0
	}
	if j.Reason == "" && j.Weight > 0 {
		j.Reason = j.sampleBlock(now)
	}
	// Pausing holds the traffic share, not the health checks. Rejections
	// can still withdraw a canary and no quiet time accrues during the hold.
	if j.Held {
		j.QuietSince = 0
		if j.Reason == "" {
			j.Reason = "held"
		}
	}
	if j.Reason == "" {
		switch j.Stage {
		case "preloading", "canary", "expanding":
			if err = s.control.recheckUpstream(ctx, tx, j, j.PreviousID, j.Previous); err != nil {
				return err
			}
			switch j.Stage {
			case "preloading":
				j.Stage, j.Weight = "canary", 1
			case "canary":
				j.Stage, j.Weight = "expanding", 10
			case "expanding":
				secret, e := s.control.upstreamSecret(j, encrypted)
				if e != nil {
					return e
				}
				if e = s.control.switchUpstream(ctx, tx, &j, secret, false); e != nil {
					return e
				}
				j.Stage, j.Weight = "draining", 100
			}
			j.Since = now
			j.Samples = upstreamSamples{}
			if err = advanceUpstreamPolicy(ctx, tx, &j, policy); err != nil {
				return err
			}
		case "draining":
			// A request that owned V1 before the flip can finish long after it.
			// A later observation after all consumers drained requires review.
			if j.LastRemoteUse != 0 && lastUsed > j.LastRemoteUse && lastUsed > j.QuietSince {
				j.Reason = "external_use"
				j.QuietSince = 0
				break
			}
			if j.QuietSince == 0 {
				j.QuietSince = now
				j.LastRemoteUse = max(lastUsed, now)
			}
			if now-j.QuietSince < upstreamQuiet.Milliseconds() {
				j.Reason = "quiet"
				break
			}
			if err = s.control.checkUpstreamAccount(ctx, tx, j); err != nil {
				return err
			}
			if err = s.control.recheckUpstream(ctx, tx, j, j.CandidateID, j.Candidate); err != nil {
				return err
			}
			if err = s.control.noUpstreamUse(ctx, tx, j); err != nil {
				return err
			}
			// Irreversibly close the rollback path and stop delivering material
			// before any remote mutation. A future worker can only verify status.
			j.Sealed = true
			j.Stage = "cleaning"
			if err = advanceUpstreamPolicy(ctx, tx, &j, policy); err != nil {
				return err
			}
		case "rolling_back":
			j.Stage = "cancelled"
			if j.Created {
				j.Reason = "candidate_review"
			}
			encrypted = ""
		}
	}
	if j.Reason == "external_use" {
		j.QuietSince = 0
	}
	if j.Reason == "rejected" || j.Reason == "failed" || j.Reason == "limited" || j.Reason == "latency" {
		if j.Weight > 0 && j.Weight < 100 {
			// Freeze new candidate admissions at the next generation. Retain
			// the original for existing requests, without replaying any attempt.
			j.Stage = "rolling_back"
			j.Held = false
			j.Weight = 0
			if err = advanceUpstreamPolicy(ctx, tx, &j, policy); err != nil {
				return err
			}
		}
	}
	j.Failures = 0
	actor := ""
	if j.Stage != priorStage || j.Reason != priorReason {
		actor = "worker"
	}
	delay := 15 * time.Second
	if j.Reason == priorReason && j.Stage == priorStage && (j.Reason == "samples" || j.Reason == "no_baseline" || j.Reason == "missing_route" || j.Reason == "preflight" || j.Reason == "roster") {
		delay = time.Minute
	}
	if err = saveUpstream(ctx, tx, j, encrypted, actor, delay); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *controlStore) noUpstreamUse(ctx context.Context, tx *sql.Tx, j upstreamRotation) error {
	v, err := s.managedVersion(ctx, tx, j.Source, j.Revision)
	if err != nil {
		return err
	}
	if err = rejectRetiredUpstreamBundle(v.Bundle, []string{j.Previous}); err != nil {
		return err
	}
	var used bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_configured_channels WHERE active AND key_hashes ? $1)
 OR EXISTS(SELECT 1 FROM console_sub_targets WHERE account_id=$2 AND $3>0 AND (remote_key_id=$3 OR routing_key_id=$3))`, j.Previous, j.Account, j.PreviousID).Scan(&used); err != nil {
		return err
	}
	if used {
		return errUpstreamConflict
	}
	return nil
}

func (s *Service) finishUpstream(ctx context.Context, j upstreamRotation, encrypted string) error {
	if !j.Sealed {
		return errUpstreamConflict
	}
	now := time.Now().UnixMilli()
	var previous rotationRemote
	var err error
	if j.Account != "" {
		previous, err = s.remoteUpstream(ctx, &j, j.PreviousID, j.Previous)
		if err != nil {
			return errUpstreamUnavailable
		}
		current, e := s.remoteUpstream(ctx, &j, j.CandidateID, j.Candidate)
		if e != nil || !j.remoteMatches(current) {
			return errUpstreamUnavailable
		}
		if !previous.Disabled && (!j.remoteMatches(previous) || previous.InUse || previous.LastUsed > j.QuietSince) {
			return errUpstreamConflict
		}
	}
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if j.Stage == "awaiting_external" {
		// No remote write is allowed after the task has yielded its source.
		if !previous.Disabled || j.Exclusive {
			return errUpstreamUnavailable
		}
		state, e := s.control.managedState(ctx, tx, j.Source, true)
		if e != nil {
			return e
		}
		latest, e := s.control.readUpstreamPolicy(ctx, tx, j.Source)
		if e != nil {
			return e
		}
		j.Revision, j.Generation = state.Published, latest.Generation
	}
	policy, err := s.control.checkUpstreamTask(ctx, tx, j)
	if err != nil || !slices.Contains(policy.Retired, j.Previous) {
		return errUpstreamConflict
	}
	if err = s.control.checkUpstreamAccount(ctx, tx, j); err != nil {
		return err
	}
	if err = s.control.recheckUpstream(ctx, tx, j, j.CandidateID, j.Candidate); err != nil {
		return err
	}
	if err = s.control.noUpstreamUse(ctx, tx, j); err != nil {
		return err
	}
	reports, err := j.allReports(ctx, tx)
	if err != nil {
		return err
	}
	issue := false
	actor := "worker"
	beforeStage, beforeReason := j.Stage, j.Reason
	switch {
	case j.gatewayBlock(reports, true) != "":
		j.Reason = j.gatewayBlock(reports, true)
	case previous.Disabled:
		j.Stage, j.Reason, encrypted = "complete", "", ""
		next := j
		next.Previous, next.PreviousID = j.Candidate, j.CandidateID
		_, err = tx.ExecContext(ctx, `UPDATE console_upstream_schedules SET next_run=now()+interval '1 day'*interval_days,
    reason='',binding=$5 WHERE source_id=$1 AND owner=$2 AND account_id=$3 AND group_id=$4 AND binding=$6`, j.Source, j.Owner, j.Account, j.Group, next.binding(), j.binding())
		if err != nil {
			return err
		}
	case j.Account == "" || !j.Exclusive:
		j.Stage, j.Reason, encrypted = "awaiting_external", "external_proof", ""
	case j.Stage == "revoking":
		j.Reason = "revocation_unconfirmed"
	case j.QuietSince == 0 || now-j.QuietSince < upstreamQuiet.Milliseconds():
		j.Reason = "quiet"
	default:
		j.Stage, j.Reason = "revoking", "revocation_unconfirmed"
		issue = true
	}
	if beforeStage == j.Stage && beforeReason == j.Reason {
		actor = ""
	}
	if err = saveUpstream(ctx, tx, j, encrypted, actor, 20*time.Second); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if issue {
		// Including a timeout: only a later authenticated read can prove success.
		_ = s.disableUpstream(ctx, j)
	}
	return nil
}

// Keep the current rollout installed. A pause is durable across restarts,
// including a subsequent worker read or a credit update on this source.
func (s *Service) holdUpstream(ctx context.Context, viewed upstreamRotation, hold bool) error {
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, enc, err := loadUpstream(ctx, tx, viewed.Source, viewed.ID, true)
	if err != nil {
		return err
	}
	if current.Owner != viewed.Owner || !current.deliversCandidate() || current.Sealed || current.controlTag() != viewed.controlTag() || current.Held == hold {
		return errUpstreamConflict
	}
	current.Held = hold
	current.ControlRevision++
	current.QuietSince = 0
	if current.Reason == "held" {
		current.Reason = ""
	}
	if err = saveUpstream(ctx, tx, current, enc, current.Owner, 0); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) cancelUpstream(ctx context.Context, j upstreamRotation, encrypted string) error {
	if !j.canCancel() {
		return errUpstreamConflict
	}
	if j.Weight == 100 {
		if j.Account == "" {
			return errUpstreamUnavailable
		}
		old, err := s.remoteUpstream(ctx, &j, j.PreviousID, j.Previous)
		if err != nil || !j.remoteMatches(old) {
			return errUpstreamUnavailable
		}
	}
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := s.control.checkUpstreamTask(ctx, tx, j)
	if err != nil || slices.Contains(p.Retired, j.Previous) {
		return errUpstreamConflict
	}
	if j.Weight == 100 {
		version, e := s.control.managedVersion(ctx, tx, j.Source, j.OriginalRevision)
		if e != nil {
			return e
		}
		old := ""
		_, _, e = visitUpstreamSecrets(version.Bundle, &j, func(k string) (string, error) {
			if tokenHash(k) == j.Previous {
				old = k
			}
			return "", nil
		})
		if e != nil || old == "" {
			return errUpstreamConflict
		}
		if err = s.control.switchUpstream(ctx, tx, &j, old, true); err != nil {
			return err
		}
	}
	j.Weight, j.Stage, j.Reason, j.Held = 0, "rolling_back", "", false
	if err = advanceUpstreamPolicy(ctx, tx, &j, p); err != nil {
		return err
	}
	if err = saveUpstream(ctx, tx, j, encrypted, j.Owner, 0); err != nil {
		return err
	}
	return tx.Commit()
}

func (j upstreamRotation) canArchive() bool {
	return j.Stage == "awaiting_external" || (j.Stage == "creating" && j.Failures > 0 && time.Since(time.UnixMilli(j.Since)) >= 2*time.Minute)
}

// The source lock prevents racing a remote write. Archive records an explicit
// hand-off, never a verified revoke. Retired fingerprints remain fenced.
func (s *Service) archiveUpstream(ctx context.Context, j upstreamRotation) error {
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, _, err := loadUpstream(ctx, tx, j.Source, j.ID, true)
	if err != nil || current.Owner != j.Owner || !current.canArchive() || current.Stage != j.Stage {
		return errUpstreamConflict
	}
	if current.Stage == "creating" {
		current.Reason = "creation_review"
	} else {
		current.Reason = "external_review"
	}
	current.Stage = "archived"
	if err = saveUpstream(ctx, tx, current, "", j.Owner, 0); err != nil {
		return err
	}
	return tx.Commit()
}

// A retry changes the generation, never the version or the traffic share.
// This forces gateways to repeat a failed catalog check with the same key.
func (s *Service) recheckUpstreamPreload(ctx context.Context, j upstreamRotation, enc string) error {
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := s.control.checkUpstreamTask(ctx, tx, j)
	if err != nil {
		return err
	}
	if j.Stage != "preloading" || j.Weight != 0 || j.Sealed {
		return errUpstreamConflict
	}
	if err = s.control.recheckUpstream(ctx, tx, j, j.PreviousID, j.Previous); err != nil {
		return err
	}
	if err = advanceUpstreamPolicy(ctx, tx, &j, p); err != nil {
		return err
	}
	j.Reason = "waiting_gateways"
	if err = saveUpstream(ctx, tx, j, enc, j.Owner, 0); err != nil {
		return err
	}
	return tx.Commit()
}

// A manual candidate must not reuse a service token, caller, or probe key.
func (s *controlStore) isolateCandidate(ctx context.Context, tx *sql.Tx, j upstreamRotation, bundle []byte) error {
	for _, name := range []string{"UNI_API_MANAGEMENT_TOKEN", "UNI_API_CONTROL_RESTORE_TOKEN", "FACTS_INGEST_TOKEN", "UNI_API_RUNTIME_CONFIG_TOKEN", "ROTATION_LINK_KEY", "ROTATION_OPERATOR_TOKEN", "UNI_API_CONFIG_ACCESS_TOKEN", "CONTROL_MASTER_KEY"} {
		if tokenHash(os.Getenv(name)) == j.Candidate {
			return errUpstreamConflict
		}
	}
	var doc struct {
		Base struct {
			Keys []struct {
				API string `json:"api"`
			} `json:"api_keys"`
		} `json:"base"`
	}
	if err := json.Unmarshal(bundle, &doc); err != nil {
		return errUpstreamConflict
	}
	for _, k := range doc.Base.Keys {
		if tokenHash(k.API) == j.Candidate {
			return errUpstreamConflict
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT encrypted_key,encrypted_routing_key FROM console_sub_targets WHERE encrypted_key<>'' OR encrypted_routing_key<>''`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var a, b string
		if err = rows.Scan(&a, &b); err != nil {
			return err
		}
		for _, ct := range []string{a, b} {
			if ct == "" {
				continue
			}
			secret, e := s.decrypt(ct)
			if e != nil || tokenHash(secret) == j.Candidate {
				return errUpstreamConflict
			}
		}
	}
	return rows.Err()
}
