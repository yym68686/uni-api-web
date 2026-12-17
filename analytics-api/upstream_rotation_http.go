package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"regexp"
	"time"
)

type upstreamCommand struct {
	Action     string `json:"action"`
	Operation  string `json:"operation_id"`
	ControlTag string `json:"control_tag"`
	Provider   string `json:"provider"`
	Slot       int    `json:"slot"`
	Binding    string `json:"binding"`
	Revision   int64  `json:"revision"`
	Confirmed  bool   `json:"confirmed"`
	Exclusive  bool   `json:"exclusive"`
	Candidate  string `json:"candidate"`
	RemoteID   int64  `json:"remote_id"`
	Days       int    `json:"interval_days"`
	Enabled    bool   `json:"enabled"`
}

var upstreamOperationPattern = regexp.MustCompile("^[0-9a-zA-Z_-]{16,80}$")

func validUpstreamOperation(id string) bool { return upstreamOperationPattern.MatchString(id) }

type upstreamSchedule struct {
	Enabled bool   `json:"enabled"`
	Days    int    `json:"interval_days"`
	Due     int64  `json:"next_ms"`
	Reason  string `json:"reason"`
}

// The bootstrap variables can be removed once the database owns the
// administrator account. Never guess who should administer a multi-user store.
func (s *Service) upstreamOwner(ctx context.Context, owner string) bool {
	if owner == "" || s.control == nil {
		return false
	}
	if s.cfg.AdminUsername != "" {
		return owner == s.cfg.AdminUsername
	}
	var sole bool
	err := s.control.db.QueryRowContext(ctx, `SELECT count(*)=1 AND coalesce(min(username)=$1,false) FROM console_users`, owner).Scan(&sole)
	return err == nil && sole
}

func (s *Service) upstreamAdmin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, err := s.controlUser(r)
	if err != nil || !s.upstreamOwner(r.Context(), owner) {
		http.Error(w, "仅限控制台管理员", 403)
		return
	}
	source := r.PathValue("id")
	if source == "" || source != os.Getenv("ROTATION_SOURCE_ID") {
		http.Error(w, "该来源尚未启用上游轮换", 404)
		return
	}
	ctx, cancel := controlWriteContext(w, r, 35*time.Second)
	defer cancel()
	if r.Method == http.MethodGet {
		s.upstreamStatus(ctx, w, owner, source, r.URL.Query().Get("operation_id"))
		return
	}
	var in upstreamCommand
	if !decodeControl(w, r, &in) {
		return
	}
	if in.Action == "inventory" {
		entries, e := s.upstreamInventory(ctx, owner, source)
		if e != nil {
			upstreamError(w, e)
			return
		}
		writeJSON(w, 200, map[string]any{"entries": entries})
		return
	}
	if in.Action == "preview" {
		j, e := s.previewUpstream(ctx, owner, source, in.Provider, in.Slot)
		if e != nil {
			upstreamError(w, e)
			return
		}
		if j.Reason == "" {
			now := time.Now()
			j.Baseline, e = s.upstreamEvidence(ctx, j, j.Previous, now.Add(-time.Hour).UnixMilli(), now.UnixMilli())
			if e != nil {
				j.Reason = "evidence_unavailable"
			} else if j.Baseline.Completed == 0 {
				j.Reason = "no_baseline"
			}
		}
		preview := j.publicPreview()
		if j.Account != "" {
			var p upstreamSchedule
			e = s.control.db.QueryRowContext(ctx, `SELECT enabled,interval_days,(extract(epoch FROM next_run)*1000)::bigint,reason
          FROM console_upstream_schedules WHERE owner=$1 AND source_id=$2 AND account_id=$3 AND group_id=$4`, owner, source, j.Account, j.Group).Scan(&p.Enabled, &p.Days, &p.Due, &p.Reason)
			if e == nil {
				preview.Schedule = &p
			} else if !errors.Is(e, sql.ErrNoRows) {
				upstreamError(w, e)
				return
			}
		}
		writeJSON(w, 200, preview)
		return
	}
	unlock, err := s.control.lockControls(ctx, "upstream:"+source)
	if err != nil {
		upstreamError(w, err)
		return
	}
	defer unlock()
	switch in.Action {
	case "schedule", "start":
		if in.Action == "start" {
			previous, _, e := s.readUpstream(ctx, owner, source, in.Operation)
			if e == nil {
				if previous.RequestHash != in.requestHash() {
					upstreamError(w, errUpstreamConflict)
					return
				}
				s.upstreamStatus(ctx, w, owner, source, in.Operation)
				return
			}
			if !errors.Is(e, sql.ErrNoRows) {
				upstreamError(w, e)
				return
			}
		}
		j, e := s.previewUpstream(ctx, owner, source, in.Provider, in.Slot)
		if e != nil {
			upstreamError(w, e)
			return
		}
		if in.Action == "schedule" {
			if err = s.scheduleUpstream(ctx, j, in); err != nil {
				upstreamError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"enabled": in.Enabled})
			return
		}
		if _, err = s.startUpstream(ctx, j, in); err != nil {
			upstreamError(w, err)
			return
		}
	case "cancel", "recheck", "archive", "pause", "resume":
		j, enc, e := s.readUpstream(ctx, owner, source, in.Operation)
		if e != nil || !in.Confirmed || j.finished() || in.ControlTag != j.controlTag() {
			upstreamError(w, errUpstreamConflict)
			return
		}
		if in.Action == "pause" || in.Action == "resume" {
			if err = s.holdUpstream(ctx, j, in.Action == "pause"); err != nil {
				upstreamError(w, err)
				return
			}
		} else if in.Action == "archive" {
			if err = s.archiveUpstream(ctx, j); err != nil {
				upstreamError(w, err)
				return
			}
		} else if in.Action == "cancel" {
			if err = s.cancelUpstream(ctx, j, enc); err != nil {
				upstreamError(w, err)
				return
			}
		} else if j.Stage == "preloading" {
			if err = s.recheckUpstreamPreload(ctx, j, enc); err != nil {
				upstreamError(w, err)
				return
			}
		} else if j.Stage == "awaiting_external" {
			if j.Account == "" {
				upstreamError(w, errUpstreamUnavailable)
				return
			}
			if err = s.finishUpstream(ctx, j, enc); err != nil {
				upstreamError(w, err)
				return
			}
		} else {
			if _, err = s.control.db.ExecContext(ctx, `UPDATE console_upstream_rotations SET next_run=now() WHERE source_id=$1 AND operation_id=$2 AND NOT finished`, source, in.Operation); err != nil {
				upstreamError(w, err)
				return
			}
		}
	default:
		http.Error(w, "无效操作", 400)
		return
	}
	s.upstreamStatus(ctx, w, owner, source, in.Operation)
}

func upstreamError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errControlsBusy):
		http.Error(w, "已有操作进行中，请查询原任务", 409)
	case errors.Is(err, errUpstreamConflict):
		http.Error(w, "配置、实例或验收条件已变化。请刷新预览，并核对最近一小时的成功请求。", 409)
	case errors.Is(err, errUpstreamUnavailable):
		http.Error(w, "无法确认凭据权限或上游状态，已停止操作", 422)
	default:
		http.Error(w, "轮换状态暂不可用，请查询原任务", 503)
	}
}

func (s *Service) readUpstream(ctx context.Context, owner, source, id string) (j upstreamRotation, encrypted string, err error) {
	tx, err := s.control.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return j, "", err
	}
	defer tx.Rollback()
	j, encrypted, err = loadUpstream(ctx, tx, source, id, false)
	if err == nil && j.Owner != owner {
		return upstreamRotation{}, "", errUpstreamConflict
	}
	return
}

func (s *Service) upstreamStatus(ctx context.Context, w http.ResponseWriter, owner, source, id string) {
	tx, err := s.control.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		upstreamError(w, err)
		return
	}
	defer tx.Rollback()
	reports, err := gatewayReports(ctx, tx, source)
	if err != nil {
		upstreamError(w, err)
		return
	}
	gateways := []upstreamGatewayView{}
	for _, r := range reports {
		u := r.Upstream
		if u != nil {
			gateways = append(gateways, upstreamGatewayView{Instance: r.Instance, Generation: u.Generation, Revision: r.Applied, Draining: u.Draining, Check: u.Check, Sample: u.Sample})
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT task FROM console_upstream_rotations WHERE owner=$1 AND source_id=$2 AND ($3='' OR operation_id=$3)
 ORDER BY finished,created_at DESC LIMIT 20`, owner, source, id)
	if err != nil {
		upstreamError(w, err)
		return
	}
	defer rows.Close()
	tasks := []any{}
	for rows.Next() {
		var j upstreamRotation
		var raw []byte
		if rows.Scan(&raw) != nil || json.Unmarshal(raw, &j) != nil {
			upstreamError(w, errUpstreamUnavailable)
			return
		}
		j.Samples.Routes = nil
		tasks = append(tasks, map[string]any{"operation_id": j.ID, "providers": j.Providers, "provider": j.Provider, "slot": j.Slot, "stage": j.Stage, "reason": j.Reason,
			"sealed": j.Sealed, "generation": j.Generation, "revision": j.Revision, "weight": j.Weight, "shared": j.Shared, "samples": j.Samples,
			"since_ms": j.Since, "quiet_since": j.QuietSince, "started_ms": j.Started, "finished": j.finished(), "external": j.Account == "",
			"can_archive": j.canArchive(), "can_cancel": j.canCancel(), "control_tag": j.controlTag(), "can_hold": j.deliversCandidate(), "held": j.Held})
	}
	if err = rows.Err(); err != nil {
		upstreamError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"tasks": tasks, "gateways": gateways, "expected": expectedMembers("ROTATION_GATEWAY_REPLICAS")})
}

func (s *Service) scheduleUpstream(ctx context.Context, j upstreamRotation, in upstreamCommand) error {
	if j.Account == "" || !in.Confirmed || in.Binding != j.binding() {
		return errUpstreamConflict
	}
	if !in.Enabled {
		_, err := s.control.db.ExecContext(ctx, `UPDATE console_upstream_schedules SET enabled=false,reason='' WHERE source_id=$1 AND owner=$2 AND account_id=$3 AND group_id=$4`, j.Source, j.Owner, j.Account, j.Group)
		return err
	}
	if !j.Managed || j.Reason != "" || !in.Exclusive || in.Days < 1 || in.Days > 365 || in.Revision != j.Revision {
		return errUpstreamUnavailable
	}
	result, err := s.control.db.ExecContext(ctx, `INSERT INTO console_upstream_schedules(source_id,owner,account_id,group_id,provider,slot,binding,interval_days,next_run,enabled)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,clock_timestamp()+$8::integer*interval '1 day',true)
 ON CONFLICT(source_id,account_id,group_id) DO UPDATE SET enabled=true,provider=excluded.provider,slot=excluded.slot,binding=excluded.binding,
 interval_days=excluded.interval_days,next_run=excluded.next_run,reason='' WHERE console_upstream_schedules.owner=excluded.owner`,
		j.Source, j.Owner, j.Account, j.Group, j.Provider, j.Slot, j.binding(), in.Days)
	if err != nil {
		return err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return errUpstreamConflict
	}
	return nil
}

func (s *Service) runUpstreamSchedule(ctx context.Context, source string) {
	var account, owner, provider, binding string
	var group int64
	var slot int
	err := s.control.db.QueryRowContext(ctx, `SELECT account_id,owner,group_id,provider,slot,binding FROM console_upstream_schedules
 WHERE enabled AND source_id=$1 AND next_run<=now() AND NOT EXISTS(SELECT 1 FROM console_upstream_rotations WHERE source_id=$1 AND NOT finished AND stage<>'awaiting_external')
 ORDER BY next_run LIMIT 1`, source).Scan(&account, &owner, &group, &provider, &slot, &binding)
	if err != nil {
		return
	}
	unlock, err := s.control.lockControls(ctx, "upstream:"+source)
	if err != nil {
		return
	}
	defer unlock()
	result, err := s.control.db.ExecContext(ctx, `UPDATE console_upstream_schedules SET next_run=now()+interval '1 hour',reason='preparing'
 WHERE source_id=$1 AND account_id=$2 AND group_id=$3 AND owner=$4 AND binding=$5 AND enabled AND next_run<=now()`, source, account, group, owner, binding)
	if err != nil {
		return
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return
	}
	// Delay a schedule whose owner can no longer be verified so that it
	// cannot starve all later schedules. Recheck ownership on every run.
	if !s.upstreamOwner(ctx, owner) {
		_, _ = s.control.db.ExecContext(ctx, `UPDATE console_upstream_schedules SET reason='owner_unverified'
 WHERE source_id=$1 AND account_id=$2 AND group_id=$3 AND owner=$4 AND binding=$5`, source, account, group, owner, binding)
		return
	}
	j, e := s.previewUpstream(ctx, owner, source, provider, slot)
	reason := "read_failed"
	if e == nil {
		reason = j.Reason
		// A blocked preview is incomplete (for example, while waiting for a
		// gateway it has no remote permissions). Only a completed comparison
		// can invalidate the operator's binding. Neither path may start a job.
		if reason == "" && (binding != j.binding() || !j.Managed || j.Account != account || j.Group != group) {
			reason = "binding_changed"
		}
		if reason == "" {
			_, e = s.startUpstream(ctx, j, upstreamCommand{Operation: randomID(), Confirmed: true, Exclusive: true, Revision: j.Revision, Binding: binding})
			if e != nil {
				reason = "not_ready"
			}
		}
	}
	_, _ = s.control.db.ExecContext(ctx, `UPDATE console_upstream_schedules SET reason=$4,enabled=enabled AND $4<>'binding_changed'
 WHERE source_id=$1 AND account_id=$2 AND group_id=$3`, source, account, group, reason)
}

// Never export token values, fingerprints, binding challenges, account IDs
// or remote names. Per-key execution always refreshes every precondition.
func (s *Service) upstreamInventory(ctx context.Context, owner, source string) ([]upstreamPreview, error) {
	src, err := s.control.source(ctx, source)
	if err != nil {
		return nil, err
	}
	providers, err := effectiveProviders(ctx, src, true)
	if err != nil {
		return nil, err
	}
	targets := map[string]*upstreamRotation{}
	ordered := []*upstreamRotation{}
	for _, p := range providers {
		for slot, key := range providerKeys(p.API) {
			hash := tokenHash(key)
			if _, seen := targets[hash]; seen {
				continue
			}
			j := upstreamReferences(providers, p.Provider, slot)
			j.Owner, j.Source = owner, source
			ordered = append(ordered, &j)
			targets[hash] = &j
		}
	}
	tx, err := s.control.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = s.control.resolveUpstreams(ctx, tx, source, targets); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	out := make([]upstreamPreview, 0, len(ordered))
	for _, j := range ordered {
		if j.Reason == "" {
			if j.Account == "" {
				j.Reason = "external_candidate"
			} else {
				j.Reason = "needs_preflight"
			}
		}
		out = append(out, upstreamPreview{Provider: j.Provider, Slot: j.Slot, Kind: j.Kind, Providers: j.Providers, Shared: j.Shared, Reason: j.Reason})
	}
	return out, nil
}
