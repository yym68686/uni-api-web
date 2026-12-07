package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const newAPIBatchKeyPath = "/api/token/batch/keys"

type subProbeLimits struct {
	RPM                  *int   `json:"rpm_limit,omitempty"`
	Concurrency          *int   `json:"concurrency,omitempty"`
	TokenLimit           *int   `json:"token_limit,omitempty"`
	DeclaredRPM          *int   `json:"declared_rpm,omitempty"`
	DeclaredConcurrency  *int   `json:"declared_concurrency,omitempty"`
	EffectiveRPM         int    `json:"effective_rpm,omitempty"`
	EffectiveConcurrency int    `json:"effective_concurrency,omitempty"`
	EffectiveSource      string `json:"source,omitempty"`
}

func positiveProbeLimit(n *int) *int {
	if n == nil || *n <= 0 {
		return nil
	}
	return n
}

func probeCeiling(declared, manual *int, fallback, ceiling int) int {
	value := fallback
	if manual != nil && *manual > 0 {
		value = min(ceiling, *manual)
	}
	if declared != nil && *declared > 0 {
		// Cap before multiplication; remote JSON may contain any valid int.
		headroom := max(1, min(ceiling*2, *declared)*4/5)
		if manual != nil && *manual > 0 {
			headroom = min(headroom, *manual)
		}
		value = headroom
	}
	return min(ceiling, value)
}

func siteKeyScope(base string) string      { return "keys:" + fingerprintSite(base) }
func siteModelScope(account string) string { return "model:" + account }

func (s *Service) siteDetectionCooldown(ctx context.Context, scope, phase string) error {
	var retryAt time.Time
	err := s.control.db.QueryRowContext(ctx, `SELECT retry_at FROM console_site_detection_limits WHERE scope=$1 AND retry_at>now()`, scope).Scan(&retryAt)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	return &subSyncPause{phase: phase, until: retryAt}
}

func (s *Service) saveSiteDetectionCooldown(ctx context.Context, scope string, retryAt time.Time, adaptive bool) error {
	_, err := s.control.db.ExecContext(ctx, `INSERT INTO console_site_detection_limits(scope,retry_at,learned_rpm)
 VALUES($1,$2,CASE WHEN $3 THEN 15 ELSE 0 END) ON CONFLICT(scope) DO UPDATE SET
 retry_at=greatest(console_site_detection_limits.retry_at,excluded.retry_at),
 success_streak=0,learned_rpm=CASE WHEN $3 THEN greatest(4,CASE WHEN console_site_detection_limits.learned_rpm=0 THEN 30 ELSE console_site_detection_limits.learned_rpm END/2) ELSE console_site_detection_limits.learned_rpm END,
 learned_at=now()`, scope, retryAt, adaptive)
	return err
}

type siteModelBudget struct {
	scope, group               string
	groupID                    int64
	rpm, concurrency, groupRPM int
	minGap                     time.Duration
	profile                    siteProbeProfile
	batch                      string
}

func (s *Service) readSiteModelBudget(ctx context.Context, id string, group int64) (siteModelBudget, error) {
	b := siteModelBudget{scope: siteModelScope(id), groupID: group}
	var raw []byte
	var base string
	var groupRPM sql.NullInt64
	err := s.control.db.QueryRowContext(ctx, `SELECT a.base,a.probe_limits,t.probe_rpm,
 COALESCE(NULLIF(a.sync_run_id,''),a.job_id) FROM console_sub_accounts a
 LEFT JOIN console_sub_targets t ON t.account_id=a.id AND t.group_id=$2 WHERE a.id=$1`, id, group).Scan(&base, &raw, &groupRPM, &b.batch)
	if err != nil {
		return b, err
	}
	var limits subProbeLimits
	if err := json.Unmarshal(raw, &limits); err != nil {
		return b, err
	}
	b.profile = modelProbeProfile(base, limits)
	b.rpm, b.concurrency = probeCeiling(limits.DeclaredRPM, limits.RPM, 30, siteProbeMaxConfiguredRPM), b.profile.concurrency
	if group > 0 {
		b.group = b.scope + ":" + strconv.FormatInt(group, 10)
	}
	if groupRPM.Valid && groupRPM.Int64 > 0 {
		g := int(groupRPM.Int64)
		b.groupRPM = probeCeiling(&g, nil, 30, siteProbeMaxConfiguredRPM)
		// Sub2API group RPM overrides the account fallback on the upstream,
		// but the console deliberately retains an account-wide safety budget.
	}
	return b, nil
}

type siteProbeReservation struct {
	id       string
	at       time.Time
	revision int64
	level    int
	peak     int
	paced    bool
}

func (s *Service) siteProbeInitialTuning(ctx context.Context, b siteModelBudget) (siteProbeTuning, error) {
	var tuning siteProbeTuning
	var raw []byte
	err := s.control.db.QueryRowContext(ctx, `SELECT model_tuning FROM console_site_detection_limits WHERE scope=$1`, b.scope).Scan(&raw)
	if err == nil {
		err = json.Unmarshal(raw, &tuning)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return tuning, err
	}
	tuning, _ = b.profile.apply(tuning, b.batch, time.Now())
	return tuning, nil
}

func (s *Service) reserveLegacyKeyRead(ctx context.Context, base string) error {
	// Leave a margin below New API's default 20 reads in 20 minutes.
	// Custom operator limits can still require a Retry-After cooldown.
	gap := 75 * time.Second
	if s.newAPIKeyGap != nil {
		gap = *s.newAPIKeyGap
	}
	if gap <= 0 {
		return nil
	}
	_, err := s.acquireSiteDetection(ctx, siteModelBudget{scope: siteKeyScope(base), minGap: gap}, "waiting_keys")
	return err
}

// Serializes decisions, not network I/O. A short DB transaction reserves
// cadence and an expiring in-flight slot shared by rolling replicas.
func (s *Service) acquireSiteDetection(ctx context.Context, b siteModelBudget, phase string) (func(), error) {
	release, _, err := s.acquireSiteProbe(ctx, b, phase, nil)
	return release, err
}

func (s *Service) acquireSiteProbe(ctx context.Context, b siteModelBudget, phase string, dispatch *siteProbeDispatch) (func(), siteProbeReservation, error) {
	slot := ""
	var reservation siteProbeReservation
	if b.concurrency > 0 {
		slot = randomID()
	}
	for {
		wait, err := s.trySiteProbe(ctx, b, phase, slot, &reservation)
		dispatch.update(siteProbeTuning{Revision: reservation.revision, Current: reservation.level})
		if err != nil {
			return nil, reservation, err
		}
		if wait <= 0 {
			break
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= wait {
			return nil, reservation, &subSyncPause{phase: phase, until: time.Now().Add(wait), local: true}
		}
		if !waitStartup(ctx, wait) {
			return nil, reservation, ctx.Err()
		}
	}
	if slot == "" {
		return func() {}, reservation, nil
	}
	return func() {
		ctx, done := context.WithTimeout(context.Background(), 3*time.Second)
		defer done()
		_, _ = s.control.db.ExecContext(ctx, `DELETE FROM console_site_detection_slots WHERE scope=$1 AND slot=$2`, b.scope, slot)
	}, reservation, nil
}

func (s *Service) trySiteDetection(ctx context.Context, b siteModelBudget, phase, slot string) (time.Duration, error) {
	return s.trySiteProbe(ctx, b, phase, slot, &siteProbeReservation{})
}

func (s *Service) trySiteProbe(ctx context.Context, b siteModelBudget, phase, slot string, reservation *siteProbeReservation) (time.Duration, error) {
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	due := time.Time{}
	rpm := b.rpm
	concurrency := b.concurrency
	lock := func(scope string, model, group bool) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO console_site_detection_limits(scope) VALUES($1) ON CONFLICT DO NOTHING`, scope)
		if err != nil {
			return err
		}
		var retry, next time.Time
		var cooling bool
		var raw []byte
		// Evaluate cooldown after the row lock is acquired. A timestamp
		// captured before waiting can already be stale on a busy account.
		if err := tx.QueryRowContext(ctx, `WITH locked AS MATERIALIZED (
 SELECT retry_at,next_at,model_tuning FROM console_site_detection_limits WHERE scope=$1 FOR UPDATE
 ) SELECT retry_at,next_at,retry_at>clock_timestamp(),CASE WHEN $2 THEN model_tuning ELSE '{}'::jsonb END FROM locked`, scope, model).Scan(&retry, &next, &cooling, &raw); err != nil {
			return err
		}
		if cooling {
			if group {
				return &siteProbeRejection{kind: "group_rate_limited"}
			}
			return &subSyncPause{phase: phase, until: retry}
		}
		if model {
			tuning, changed := siteProbeTuning{}, false
			if err := json.Unmarshal(raw, &tuning); err != nil {
				return err
			}
			tuning, changed = b.profile.apply(tuning, b.batch, time.Now())
			if changed {
				if _, err := tx.ExecContext(ctx, `UPDATE console_site_detection_limits SET model_tuning=$2 WHERE scope=$1`, scope, mustJSON(tuning)); err != nil {
					return err
				}
			}
			rpm, concurrency = b.profile.effectiveRPM(tuning), tuning.Current
			reservation.revision = tuning.Revision
			reservation.level = concurrency
			reservation.paced = reservation.paced || next.After(time.Now()) && b.profile.rpm == 0 && tuning.RPM == 0
		}
		if next.After(due) {
			due = next
		}
		return nil
	}
	if err := lock(b.scope, b.profile.id != "", false); err != nil {
		return 0, err
	}
	if b.group != "" {
		if err := lock(b.group, false, true); err != nil {
			return 0, err
		}
	}
	if due.After(time.Now()) {
		return time.Until(due), tx.Commit()
	}
	if slot != "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM console_site_detection_slots WHERE scope=$1 AND until_at<=now()`, b.scope); err != nil {
			return 0, err
		}
		var active int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM console_site_detection_slots WHERE scope=$1`, b.scope).Scan(&active); err != nil {
			return 0, err
		}
		if active >= concurrency {
			return 250 * time.Millisecond, tx.Commit()
		}
		reservation.peak = active + 1
		reservation.id = slot
		if err := tx.QueryRowContext(ctx, `INSERT INTO console_site_detection_slots(scope,slot,until_at) VALUES($1,$2,clock_timestamp()+interval '5 minutes') RETURNING clock_timestamp()`, b.scope, slot).Scan(&reservation.at); err != nil {
			return 0, err
		}
	}
	setNext := func(scope string, gap time.Duration) error {
		_, err := tx.ExecContext(ctx, `UPDATE console_site_detection_limits SET next_at=clock_timestamp()+$2*interval '1 millisecond' WHERE scope=$1`, scope, gap.Milliseconds())
		return err
	}
	gap := b.minGap
	if gap == 0 {
		gap = time.Minute / time.Duration(max(1, rpm))
	}
	if err := setNext(b.scope, gap); err != nil {
		return 0, err
	}
	if b.group != "" && b.groupRPM > 0 {
		if err := setNext(b.group, time.Minute/time.Duration(b.groupRPM)); err != nil {
			return 0, err
		}
	}
	return 0, tx.Commit()
}

type siteProbeTransport struct {
	s            *Service
	base         http.RoundTripper
	budget       siteModelBudget
	account, job string
	timeout      time.Duration
}

func (s *Service) siteProbeClient(ctx context.Context, base *http.Client, id string, group int64, job string) (*http.Client, error) {
	budget, err := s.readSiteModelBudget(ctx, id, group)
	if err != nil {
		return nil, err
	}
	client := *base
	transport := base.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	client.Transport = siteProbeTransport{s, transport, budget, id, job, base.Timeout}
	// Time waiting for a request slot must not consume the network timeout.
	client.Timeout = 0
	return &client, nil
}

type siteProbeBody struct {
	io.ReadCloser
	once sync.Once
	done func()
}

func (b *siteProbeBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(b.done)
	return err
}

type siteProbeRejection struct {
	kind       string
	httpStatus int
	pause      *subSyncPause
}

const (
	legacySiteAuthMessage  = "上游拒绝测试凭据或访问权限"
	legacySiteQuotaMessage = "上游余额或配额不足"
	legacySiteLimitMessage = "上游拒绝或限制本次请求，保留上次检测结论"
	legacySiteRejectionSQL = `('` + legacySiteAuthMessage + `','` + legacySiteQuotaMessage + `','` + legacySiteLimitMessage + `')`
)

// Old runs saved only the fixed rejection message, not the HTTP status. Map
// it on read without guessing a code, touching results, or replaying requests.
func siteDetectionOutcome(state, message string) string {
	if state == "interrupted" {
		switch message {
		case legacySiteAuthMessage, legacySiteQuotaMessage, legacySiteLimitMessage:
			return "rejected"
		}
	}
	return state
}

func (e *siteProbeRejection) Error() string { return e.kind }
func (e *siteProbeRejection) Unwrap() error {
	if e.pause == nil {
		return nil
	}
	return e.pause
}

func probeHTTPRejection(response *http.Response) (string, siteProbeLimitKind) {
	switch response.StatusCode {
	case 401, 403:
		return "auth_rejected", siteProbeCooldownOnly
	case 402:
		return "quota_rejected", siteProbeCooldownOnly
	case 429:
	default:
		return "", siteProbeCooldownOnly
	}
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 16<<10))
	response.Body.Close()
	response.Body = io.NopCloser(bytes.NewReader(raw))
	// Use upstream error codes and a few unambiguous messages only for
	// classification. Never store or log arbitrary upstream text.
	var envelope struct {
		Code, Message string
		Error         struct{ Code, Type, Message string }
	}
	_ = json.Unmarshal(raw, &envelope)
	hint := strings.ToLower(strings.Join([]string{envelope.Code, envelope.Message, envelope.Error.Code, envelope.Error.Type, envelope.Error.Message}, " "))
	hint = strings.NewReplacer("_", " ", "-", " ").Replace(hint)
	has := func(phrases ...string) bool {
		for _, phrase := range phrases {
			if strings.Contains(hint, phrase) {
				return true
			}
		}
		return false
	}
	for _, quota := range []string{"quota", "insufficient balance", "余额不足", "额度不足", "额度已用尽"} {
		if strings.Contains(hint, quota) {
			return "quota_rejected", siteProbeCooldownOnly
		}
	}
	if has("group rpm exceeded", "group requests per minute limit", "api key rate limit", "api key 5h", "api key 1d", "api key 7d", "分组 rpm", "分组请求频率") {
		return "group_rate_limited", siteProbeGroupLimit
	}
	if has("user rpm exceeded", "account rpm exceeded", "user requests per minute limit", "account requests per minute limit", "用户 rpm", "账号 rpm") {
		return "rate_limited", siteProbeRateLimit
	}
	if has("user concurrency limit", "concurrency limit exceeded for user", "用户并发限制", "用户并发数超过", "账号并发限制") {
		return "rate_limited", siteProbeConcurrencyLimit
	}
	return "unclassified_429", siteProbeCooldownOnly
}

func (t siteProbeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	observation, _ := ctx.Value(siteProbeObservationKey{}).(*siteProbeObservation)
	var dispatch *siteProbeDispatch
	if observation != nil {
		dispatch = observation.dispatch
	} else {
		// Capability probes and fingerprints consume the learned budget.
		t.budget.batch = ""
	}
	release, slot, err := t.s.acquireSiteProbe(ctx, t.budget, "waiting_models", dispatch)
	if err != nil {
		return nil, err
	}
	if t.job != "" {
		var live bool
		err = t.s.control.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_sub_accounts
 WHERE id=$1 AND job_id=$2 AND state='running'
 AND (sync_lease_until IS NULL OR sync_lease_until>clock_timestamp()))`, t.account, t.job).Scan(&live)
		if err != nil || !live {
			release()
			if err != nil {
				return nil, err
			}
			return nil, context.Canceled
		}
	}
	cancel := func() {}
	started := time.Now()
	if t.timeout > 0 {
		var requestCtx context.Context
		requestCtx, cancel = context.WithTimeout(ctx, t.timeout)
		req = req.WithContext(requestCtx)
	}
	response, err := t.base.RoundTrip(req)
	if err != nil {
		observation.capture(slot, started, ctx.Err() == nil)
		cancel()
		t.recordProbeHTTPOutcome(slot, false, time.Time{}, dispatch)
		release()
		return nil, err
	}
	kind, limitKind := probeHTTPRejection(response)
	received := time.Now()
	var delay time.Duration
	var retryAt time.Time
	if kind != "" {
		delay = newAPIRetryAfter(response.Header.Get("Retry-After"), received)
		if delay > 0 {
			retryAt = received.Add(delay)
		}
	}
	aggregatePause := t.recordProbeHTTPOutcome(slot, kind == "unclassified_429", retryAt, dispatch)
	switch kind {
	case "":
		response.Body = &siteProbeBody{ReadCloser: response.Body, done: func() {
			timedOut := errors.Is(req.Context().Err(), context.DeadlineExceeded) && ctx.Err() == nil
			cancel()
			release()
			observation.capture(slot, started, response.StatusCode >= 500 || timedOut)
		}}
		return response, nil
	default:
		response.Body.Close()
		if response.StatusCode == http.StatusUnauthorized {
			observation.capture(slot, started, false)
		}
		cancel()
		pause := aggregatePause
		var saveErr error
		switch {
		case limitKind == siteProbeGroupLimit:
			if t.budget.group != "" {
				if delay == 0 {
					delay = 30 * time.Second
				}
				cooldownCtx, done := context.WithTimeout(context.Background(), 3*time.Second)
				saveErr = t.s.saveSiteDetectionCooldown(cooldownCtx, t.budget.group, received.Add(delay), false)
				done()
			}
		case kind == "rate_limited":
			if delay == 0 {
				delay = 30 * time.Second
			}
			pause = &subSyncPause{phase: "waiting_models", until: time.Now().Add(delay)}
			var reduced bool
			reduced, saveErr = t.updateTuning(slot, pause, limitKind, nil, dispatch)
			pause.local = reduced
		}
		if saveErr != nil {
			log.Printf("event=site_probe_tuning_failed stage=cooldown class=%s", databaseErrorClass(saveErr))
		}
		if response.StatusCode == http.StatusTooManyRequests {
			log.Printf("event=site_probe_429 account_id=%s scope=%s outcome=%s retry_after_seconds=%d in_flight=%d account_cooldown=%t", t.account, limitKind, kind, int(delay.Seconds()), slot.peak, pause != nil)
		}
		release()
		return nil, &siteProbeRejection{kind: kind, httpStatus: response.StatusCode, pause: pause}
	}
}

func (t siteProbeTransport) observe(observation *siteProbeObservation, result subProbe) {
	if observation.sample == nil || t.budget.batch == "" {
		return
	}
	sample := observation.sample
	sample.success = result.Status == "success"
	sample.unauthorized = result.Status == "auth_rejected" && result.HTTPStatus == http.StatusUnauthorized
	sample.backlog = observation.dispatch.hasBacklog()
	if _, err := t.updateTuning(observation.slot, nil, siteProbeRateLimit, sample, observation.dispatch); err != nil {
		log.Printf("event=site_probe_tuning_failed stage=sample class=%s", databaseErrorClass(err))
	}
}

func (t siteProbeTransport) updateTuning(slot siteProbeReservation, pause *subSyncPause, limitKind siteProbeLimitKind, sample *siteProbeSample, dispatch *siteProbeDispatch) (bool, error) {
	ctx, done := context.WithTimeout(context.Background(), 3*time.Second)
	defer done()
	tx, err := t.s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var raw []byte
	var retry time.Time
	if err := tx.QueryRowContext(ctx, `SELECT model_tuning,retry_at FROM console_site_detection_limits WHERE scope=$1 FOR UPDATE`, t.budget.scope).Scan(&raw, &retry); err != nil {
		return false, err
	}
	var tuning siteProbeTuning
	if err := json.Unmarshal(raw, &tuning); err != nil {
		return false, err
	}
	now := time.Now()
	match := tuning.Profile == t.budget.profile.id && tuning.Revision == slot.revision
	before, previousStable, reduced := tuning.Current, tuning.Stable, false
	switch {
	case pause != nil:
		tuning.Ambiguous429 = nil
		if match && (!retry.After(now) || limitKind == siteProbeConcurrencyLimit) {
			reduced = tuning.backoff(t.budget.profile, limitKind, now)
		}
		if retry.After(pause.until) {
			pause.until = retry
		}
		retry = pause.until
	case match && (slot.level == tuning.Current || sample.success) && !retry.After(now):
		if slot.level != tuning.Current {
			sample.peak, sample.paced, sample.backlog = 0, false, false
		}
		tuning.observe(t.budget.profile, *sample, now)
	default:
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE console_site_detection_limits SET model_tuning=$2,retry_at=$3 WHERE scope=$1`, t.budget.scope, mustJSON(tuning), retry); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	dispatch.update(tuning)
	if tuning.Current != before || reduced {
		log.Printf("event=site_probe_tuned account_id=%s concurrency=%d stable=%d rpm=%d", t.account, tuning.Current, tuning.Stable, t.budget.profile.effectiveRPM(tuning))
	}
	if sample != nil && sample.success && tuning.Stable > previousStable {
		log.Printf("event=site_probe_verified account_id=%s stable=%d observed_in_flight=%d", t.account, tuning.Stable, tuning.Stable)
	}
	return reduced, nil
}

func applySiteProbeRejection(out *subProbe, err error) bool {
	var rejection *siteProbeRejection
	var pause *subSyncPause
	switch {
	case errors.As(err, &rejection):
		out.Status = rejection.kind
		out.HTTPStatus = rejection.httpStatus
		out.pause = rejection.pause
		switch rejection.kind {
		case "auth_rejected":
			if rejection.httpStatus == http.StatusUnauthorized {
				out.Message = "HTTP 401：上游鉴权失败"
			} else {
				out.Message = "HTTP 403：上游拒绝访问，请检查分组或协议权限"
			}
		case "quota_rejected":
			out.Message = fmt.Sprintf("HTTP %d：上游余额或配额不足", rejection.httpStatus)
		case "group_rate_limited":
			if rejection.httpStatus == 0 {
				out.Message = "该分组或测试 Key 正在限流冷却，未发出请求"
			} else {
				out.Message = "HTTP 429：该分组或测试 Key 被限流，保留上次检测结论"
			}
		case "unclassified_429":
			out.Message = "HTTP 429：限流来源未确认，保留上次检测结论，本轮不重试此项"
		default:
			out.Message = "HTTP 429：上游拒绝或限制本次请求，保留上次检测结论"
		}
	case errors.As(err, &pause):
		out.Status, out.Message, out.pause = "rate_limited", "等待上游限流冷却，未发出请求", pause
	default:
		return false
	}
	return true
}

func isSiteBlockedProbe(p subProbe) bool {
	return p.Status == "rate_limited" || p.Status == "group_rate_limited" || p.Status == "unclassified_429" || p.Status == "auth_rejected" || p.Status == "quota_rejected"
}

func siteBlockedProbe(result subResult) *subProbe {
	if result.Availability.Status == "error" && result.Availability.HTTPStatus == 0 {
		return &result.Availability
	}
	for _, p := range []subProbe{result.Availability, result.Quality} {
		if isSiteBlockedProbe(p) {
			return &p
		}
	}
	return nil
}

func (s *Service) recordSiteBlockedModel(ctx context.Context, id, job string, group, keyID int64, model, history string, result subResult, blocked *subProbe, resumable bool) error {
	state := "rejected"
	if blocked.HTTPStatus == 0 {
		// No response was received for this item (e.g. queued behind a shared
		// cooldown). Do not attribute another item's upstream status to it.
		state = "interrupted"
	}
	var evidence any
	if result.Availability.Status == "success" {
		result.Quality.ID, result.Quality.RequestIDs = "", nil
		_ = s.subQueueUsage(ctx, id, group, keyID, &result)
		evidence = mustJSON(map[string]any{
			"model": model, "checked_at": result.CheckedAt, "availability": result.Availability,
		})
	} else if resumable && blocked.pause != nil && blocked.Status != "unclassified_429" {
		// A confirmed throttle refused the request. A local cooldown never
		// sent it in the first place. Keep ambiguous failures out of the queue.
		state = "queued"
	}
	if model == checkModel {
		if err := s.control.finishQuality(history, "skipped", false, time.Now().Unix(), nil); err != nil {
			return err
		}
	}
	_, err := s.subProbeWrite(ctx, `UPDATE console_sub_models SET state=$5,message=$6,
 result=CASE WHEN $7::jsonb IS NULL THEN result ELSE COALESCE(NULLIF(result,'null'::jsonb),'{}'::jsonb)||$7::jsonb END
 WHERE account_id=$1 AND group_id=$2 AND model=$3 AND state='running'
 AND EXISTS(SELECT 1 FROM console_sub_accounts WHERE id=$1 AND job_id=$4 AND state='running'
 AND (sync_lease_until IS NULL OR sync_lease_until>clock_timestamp()))`, id, group, model, job, state, blocked.Message, evidence)
	if err != nil {
		return err
	}
	if blocked.pause != nil {
		pause := *blocked.pause
		// Finding a lower limit counts as progress even if all requests in
		// this wave were refused. Other workers can report the same cooldown.
		if blocked.HTTPStatus == 0 {
			pause.local = true
		}
		return &pause
	}
	return nil
}
