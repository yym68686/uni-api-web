package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"
)

type subSyncPlanKey struct{}

type subSyncPlan struct {
	channels      map[int64][]string
	run           string
	initialized   bool
	wake          chan struct{}
	keyAdvanced   bool // Only the key producer mutates this, after saving a ready key.
	modelAdvanced atomic.Bool
}

func subPlan(ctx context.Context) *subSyncPlan {
	plan, _ := ctx.Value(subSyncPlanKey{}).(*subSyncPlan)
	return plan
}

type subSyncPause struct {
	phase string
	until time.Time
	local bool // No request was sent; just reschedule without using a retry.
}

func (p *subSyncPause) Error() string {
	if p.phase == waitingKeyCreate {
		return "等待创建测试密钥：站点限速或冷却中"
	}
	return "等待上游限流冷却"
}

type subSyncSuspension struct {
	key, model                 *subSyncPause
	keyAdvanced, modelAdvanced bool
}

func (p *subSyncSuspension) latest() *subSyncPause {
	if p.key == nil || p.model != nil && p.model.until.After(p.key.until) {
		return p.model
	}
	return p.key
}

func (p *subSyncSuspension) Error() string { return p.latest().Error() }

func (p *subSyncSuspension) failure(tooLong bool) string {
	phase := "模型请求"
	switch {
	case p.key != nil && p.model != nil:
		phase = "测试密钥准备或模型请求"
	case p.key != nil && p.key.phase == waitingKeyCreate:
		phase = "创建测试密钥"
	case p.key != nil:
		phase = "测试密钥准备"
	}
	if tooLong {
		return phase + "冷却超过 24 小时，已暂停自动重试"
	}
	return phase + "持续限流，已停止本轮自动重试"
}

func (s *Service) subPauseSyncJob(ctx context.Context, id, job string, p *subSyncSuspension) (int64, error) {
	keyLimit := 4
	if p.key != nil && p.key.phase == waitingKeyCreate {
		// Allow a single blocked create to age through longer upstream windows.
		keyLimit = 6
	}
	pause := p.latest()
	return s.subProbeWrite(ctx, `UPDATE console_sub_accounts
 SET sync_phase=$3,sync_resume_at=$4,sync_lease_until=NULL,job_id='',
 sync_pause_count=(CASE WHEN $9 THEN 0 ELSE sync_pause_count END)+CASE WHEN $5 THEN 1 ELSE 0 END,
 sync_key_pause_count=(CASE WHEN $7 THEN 0 ELSE sync_key_pause_count END)+CASE WHEN $6 THEN 1 ELSE 0 END
 WHERE id=$1 AND job_id=$2 AND state='running' AND sync_lease_until>clock_timestamp()
 AND (NOT $5 OR $9 OR sync_pause_count<4)
 AND (NOT $6 OR $7 OR sync_key_pause_count<$8)`, id, job, pause.phase, pause.until,
		p.model != nil && !p.model.local, p.key != nil && !p.key.local, p.keyAdvanced, keyLimit, p.modelAdvanced)
}

func (s *Service) subPauseManualCheck(ctx context.Context, id, job string, pause *subSyncPause) (int64, error) {
	return s.subProbeWrite(ctx, `UPDATE console_sub_accounts SET sync_phase='waiting_models',
 sync_resume_at=$3,lease_until=NULL,job_id='',
 sync_pause_count=sync_pause_count+CASE WHEN $4 THEN 0 ELSE 1 END
 WHERE id=$1 AND job_id=$2 AND job_kind='check' AND state='running' AND lease_until>clock_timestamp()
 AND ($4 OR sync_pause_count<4)`, id, job, pause.until, pause.local)
}

func syncRatePause(err error, phase string) *subSyncPause {
	var pause *subSyncPause
	if errors.As(err, &pause) {
		return pause
	}
	var remote *subRemoteError
	if !errors.As(err, &remote) || remote.Status != http.StatusTooManyRequests {
		return nil
	}
	delay := remote.RetryAfter
	if delay <= 0 {
		delay = 30 * time.Second
	}
	return &subSyncPause{phase: phase, until: time.Now().Add(delay)}
}

func (p *subSyncPlan) notify() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// A batch holds one account lease. Key preparation and one draining model
// dispatcher run independently, with one current-job fence for both writers.
func (s *Service) subRunSync(ctx context.Context, id, base, job, run, encrypted string, syncOnly, resumed bool) error {
	plan := &subSyncPlan{run: run, wake: make(chan struct{}, 1)}
	if err := s.control.db.QueryRowContext(ctx, `UPDATE console_sub_accounts SET sync_resume_at=NULL,
 sync_phase=CASE WHEN NOT sync_plan_ready THEN 'discovering' WHEN EXISTS(SELECT 1 FROM console_sub_targets
 WHERE account_id=$1 AND active AND sync_run_id=$3 AND sync_key_state='preparing') THEN 'preparing' ELSE 'probing' END
 WHERE id=$1 AND job_id=$2 AND state='running' AND sync_lease_until>clock_timestamp() RETURNING sync_plan_ready`, id, job, run).Scan(&plan.initialized); err != nil {
		return err
	}
	ctx = context.WithValue(ctx, subSyncPlanKey{}, plan)
	modelDone := make(chan error, 1)
	if !syncOnly {
		go func() {
			for range plan.wake {
				if err := s.subTestTargets(ctx, id, base, job, false); err != nil {
					s.subPublishSyncPause(ctx, id, job, syncRatePause(err, "waiting_models"))
					modelDone <- err
					return
				}
			}
			// A buffered wake may have coalesced several ready groups; draining
			// once after the producer closes also covers the last commit.
			err := s.subTestTargets(ctx, id, base, job, false)
			s.subPublishSyncPause(ctx, id, job, syncRatePause(err, "waiting_models"))
			modelDone <- err
		}()
		if resumed && plan.initialized {
			plan.notify()
		}
	}
	keysErr := s.subSynchronize(ctx, id, base, job, encrypted)
	keyPause := syncRatePause(keysErr, "waiting_keys")
	s.subPublishSyncPause(ctx, id, job, keyPause)
	close(plan.wake)
	var modelErr error
	if !syncOnly {
		modelErr = <-modelDone
	}
	modelPause := syncRatePause(modelErr, "waiting_models")
	if keysErr != nil && keyPause == nil {
		return keysErr
	}
	if modelErr != nil && modelPause == nil {
		return modelErr
	}
	// Ready groups drain independently. When both branches are cooling,
	// checkpoint them together without charging either branch for the other.
	if keyPause != nil || modelPause != nil {
		return &subSyncSuspension{key: keyPause, model: modelPause, keyAdvanced: plan.keyAdvanced, modelAdvanced: plan.modelAdvanced.Load()}
	}
	// Directory reads never enlarge a submitted probe plan or replay a probe.
	if !s.isNewAPI(ctx, id) && ctx.Err() == nil {
		discovery, stop := context.WithTimeout(ctx, 45*time.Second)
		n, f, e := s.discoverDirectory(discovery, "", id, job, 0, plan.channels)
		stop()
		log.Printf("event=site_catalog_sync updated=%d failed=%d class=%s", n, f, databaseErrorClass(e))
	}
	return nil
}

func (s *Service) subPublishSyncPause(ctx context.Context, id, job string, pause *subSyncPause) {
	if pause == nil {
		return
	}
	// The phase is visible while the other branch is still running, but no
	// replica can resume the job until the current worker releases its lease.
	_, _ = s.control.db.ExecContext(ctx, `UPDATE console_sub_accounts SET sync_phase=$3,sync_resume_at=$4
 WHERE id=$1 AND job_id=$2 AND state='running' AND (sync_resume_at IS NULL OR sync_resume_at<$4)`, id, job, pause.phase, pause.until)
}

func (s *Service) subPendingKeyGroups(ctx context.Context, id, run string) ([]subRemoteGroup, error) {
	rows, err := s.control.db.QueryContext(ctx, `SELECT group_id,name,platform,rate FROM console_sub_targets
 WHERE account_id=$1 AND active AND sync_run_id=$2 AND sync_key_state='preparing' ORDER BY group_id`, id, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var groups []subRemoteGroup
	for rows.Next() {
		var g subRemoteGroup
		if err := rows.Scan(&g.ID, &g.Name, &g.Platform, &g.Rate); err != nil {
			return nil, err
		}
		groups = append(groups, g)
	}
	return groups, rows.Err()
}

func syncGroupBilling(g subRemoteGroup, rates map[string]float64, known bool) subBilling {
	if known && !g.Peak {
		rate := g.Rate
		if personal, ok := rates[strconv.FormatInt(g.ID, 10)]; ok {
			rate = personal
		}
		if rate >= 0 {
			return subBilling{Rate: &rate, Source: "panel", CheckedAt: time.Now().Unix()}
		}
	}
	return subBilling{Source: "unavailable"}
}

func (s *Service) subSaveSyncKey(ctx context.Context, id, job string, group int64, key subRemoteKey, billing subBilling, preserveBilling bool) error {
	enc, err := s.control.encrypt(key.Key)
	if err != nil {
		return errors.New("测试 key 加密失败")
	}
	n, err := s.subProbeWrite(ctx, `UPDATE console_sub_targets t SET remote_key_id=$3,encrypted_key=$4,
 billing=CASE WHEN $8 THEN t.billing ELSE $6::jsonb || `+publishedPricesSQL+` END,
 sync_key_state='ready',state=CASE WHEN $7 OR (t.state='error' AND t.sync_key_state='error')
 OR EXISTS(SELECT 1 FROM console_channel_detection_settings d JOIN console_sub_accounts a ON a.owner=d.owner WHERE a.id=t.account_id AND d.account_id=t.account_id AND d.group_id=t.group_id) THEN 'done' ELSE state END,
 message=CASE WHEN t.state='error' AND t.sync_key_state='error' THEN '' ELSE t.message END
 WHERE account_id=$1 AND group_id=$2 AND EXISTS(SELECT 1 FROM console_sub_accounts WHERE id=$1 AND job_id=$5 AND state='running'
 AND (sync_lease_until IS NULL OR sync_lease_until>clock_timestamp()) FOR SHARE)`, id, group, key.ID, enc, job, mustJSON(billing), subSyncMetadataOnly(ctx), preserveBilling)
	if err != nil {
		return errors.New("测试 key 保存失败")
	}
	if n != 1 {
		return context.Canceled
	}
	if p := subPlan(ctx); p != nil {
		p.keyAdvanced = true
		p.notify()
	}
	return nil
}

func (s *Service) subSyncKeyFailed(ctx context.Context, id, job string, group int64, message string) error {
	_, err := s.subProbeWrite(ctx, `WITH failed AS (
 UPDATE console_sub_targets SET state='error',sync_key_state='error',message=$4
 WHERE account_id=$1 AND group_id=$2 AND EXISTS(SELECT 1 FROM console_sub_accounts WHERE id=$1 AND job_id=$3
 AND (sync_lease_until IS NULL OR sync_lease_until>clock_timestamp()) FOR SHARE)
 RETURNING group_id,sync_run_id)
 UPDATE console_sub_models SET state='interrupted',message='测试密钥不可用，未发出检测'
 WHERE account_id=$1 AND (group_id,sync_run_id) IN (SELECT group_id,sync_run_id FROM failed) AND state='queued'`, id, group, job, message)
	return err
}

func (s *Service) subFinishSyncKeys(ctx context.Context, id, job string, failures map[string]int) error {
	message := subTestKeyFailureSummary(failures)
	_, err := s.control.db.ExecContext(ctx, `UPDATE console_sub_accounts SET synced_at=$3,
 message=CASE WHEN $4<>'' THEN $4 WHEN EXISTS(SELECT 1 FROM console_sub_targets WHERE account_id=$1 AND sync_run_id=console_sub_accounts.sync_run_id AND sync_key_state='error') THEN '部分分组测试密钥不可用，详情见表格' ELSE '' END,
 sync_phase=CASE WHEN sync_run_id<>'' AND sync_resume_at IS NULL THEN 'probing' ELSE sync_phase END WHERE id=$1 AND job_id=$2`, id, job, time.Now().Unix(), message)
	return err
}
