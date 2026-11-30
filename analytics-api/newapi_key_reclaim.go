package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type newAPIImportSourceContext struct{}

func (s *Service) clearNewAPIPresentObservations(ctx context.Context, account, base string, present []string) error {
	_, err := s.control.db.ExecContext(ctx, `UPDATE console_sub_targets t SET newapi_missing_since=NULL,newapi_last_missing_at=NULL
 FROM console_site_groups g,console_sub_accounts a WHERE t.account_id=$1 AND t.newapi_missing_since IS NOT NULL
 AND a.id=t.account_id AND a.base=$2 AND g.account_id=t.account_id AND g.id=t.group_id AND g.remote_key=ANY($3::text[])`,
		account, base, present)
	return err
}

func recordNewAPIGroupObservations(ctx context.Context, tx *sql.Tx, account string) error {
	_, err := tx.ExecContext(ctx, `UPDATE console_sub_targets SET
 newapi_missing_since=CASE WHEN active THEN NULL ELSE COALESCE(newapi_missing_since,statement_timestamp()) END,
 newapi_last_missing_at=CASE WHEN active THEN NULL ELSE statement_timestamp() END
 WHERE account_id=$1 AND (NOT active OR newapi_missing_since IS NOT NULL)`, account)
	return err
}

// The panel returns no ID on POST success. Associate an acknowledged creation
// with the exact token we adopted from the inventory, inside the creation
// window. Never backfill ownership from a name or an uncertain POST alone.
func (s *Service) rememberNewAPIGroupKey(ctx context.Context, account, base, job string, group int64, token newAPIToken, user int64) {
	if token.UserID <= 0 || token.UserID != user || token.Created <= 0 {
		return
	}
	_, err := s.control.db.ExecContext(ctx, `UPDATE console_site_key_creates c
 SET owned_key_id=$4,owned_user_id=$5,owned_created_at=$6
 WHERE c.account_id=$1 AND c.acknowledged_base=$2 AND c.name=$3 AND c.owned_key_id=0
 AND to_timestamp($6::bigint) BETWEEN date_trunc('second',c.created_at)-interval '10 seconds'
                                  AND c.acknowledged_at+interval '10 seconds'
 AND EXISTS(SELECT 1 FROM console_sub_targets t JOIN console_sub_accounts a ON a.id=t.account_id
 WHERE t.account_id=$1 AND t.group_id=$7 AND a.job_id=$8 AND a.state='running' AND a.base=$2 AND t.active)`,
		account, base, token.Name, token.ID, user, token.Created, group, job)
	if err != nil {
		log.Printf("event=site_test_key_ownership_bind_failed class=%s", databaseErrorClass(err))
	}
}

type newAPIReclaimCandidate struct {
	group, id, user, created int64
	remote, encrypted        string
	idleSince                time.Time
	active                   bool
	legacy                   bool
	routingID                int64
	lastUsed                 int64
}

// The same predicates apply both during selection and with the account row
// fenced immediately before sending DELETE. Historical facts are only read.
const newAPICleanupCandidates = `
 WITH usage AS MATERIALIZED (
 SELECT key_id,max(started_at) AS last_used,
 bool_or(status IN ('pending','missing') AND started_at>=extract(epoch FROM now()-interval '7 days')) AS unsettled
 FROM console_sub_usage WHERE account_id=$1 AND ($3::bigint=0 OR key_id=$3) GROUP BY key_id
 )
 SELECT t.group_id,binding.key_id,c.owned_user_id,
 CASE WHEN binding.legacy THEN floor(extract(epoch FROM c.created_at))::bigint ELSE c.owned_created_at END,g.remote_key,
 CASE WHEN t.remote_key_id=binding.key_id THEN t.encrypted_key ELSE '' END,
 CASE WHEN NOT t.active THEN t.newapi_missing_since
      WHEN t.routing_key_id>0 AND t.routing_key_id=t.remote_key_id THEN date_trunc('minute',now())-interval '1 hour'
      ELSE date_trunc('hour',now())-interval '24 hours' END,
 t.active,binding.legacy,t.routing_key_id,
 GREATEST(COALESCE(u.last_used,0),COALESCE((SELECT l.at_ms/1000 FROM console_sub_spend_logs l
   WHERE l.account_id=$1 AND l.key_id=binding.key_id ORDER BY l.at_ms DESC LIMIT 1),0))
 FROM console_sub_targets t JOIN console_site_groups g ON g.account_id=t.account_id AND g.id=t.group_id
 JOIN console_site_key_creates c ON c.account_id=t.account_id AND c.name='uni-console-check-'||t.account_id||'-'||t.group_id
 CROSS JOIN LATERAL (SELECT CASE WHEN c.owned_key_id>0 THEN c.owned_key_id ELSE t.remote_key_id END AS key_id,
 (c.owned_key_id=0 AND c.acknowledged_at IS NULL AND c.created_at < (
   SELECT applied_at FROM console_schema_migrations WHERE version='0036_newapi_test_key_reclamation')) AS legacy) binding
 LEFT JOIN usage u ON u.key_id=binding.key_id
 WHERE t.account_id=$1 AND binding.key_id>0 AND (binding.legacy AND t.encrypted_key<>'' OR
   c.acknowledged_base=$2 AND c.owned_key_id>0 AND c.owned_user_id>0 AND c.owned_created_at>0 AND c.acknowledged_at IS NOT NULL)
 AND (t.active OR t.newapi_last_missing_at >= t.newapi_missing_since+interval '72 hours')
 AND (binding.key_id=t.remote_key_id OR t.routing_key_id>0)
 AND t.state NOT IN ('queued','running') AND t.compaction_state NOT IN ('queued','running') AND t.tool_use_state NOT IN ('queued','running')
 AND NOT EXISTS(SELECT 1 FROM console_sub_targets r WHERE r.account_id=$1 AND
   (r.routing_key_id=binding.key_id OR r.group_id<>t.group_id AND r.remote_key_id=binding.key_id))
 AND NOT EXISTS(SELECT 1 FROM console_sub_models m WHERE m.account_id=$1 AND m.group_id=t.group_id AND m.state IN ('queued','running'))
 AND NOT EXISTS(SELECT 1 FROM console_sub_check_queue q WHERE q.account_id=$1 AND q.group_id=t.group_id)
 AND NOT EXISTS(SELECT 1 FROM console_model_fingerprints f WHERE f.account_id=$1 AND f.group_id=t.group_id AND f.state IN ('queued','running'))
 AND NOT COALESCE(u.unsettled,false)
 AND NOT EXISTS(SELECT 1 FROM console_newapi_key_reclaims r WHERE r.account_id=$1 AND r.base=$2 AND r.remote_key_id=binding.key_id
   AND r.state IN ('deleted','rejected'))
 AND ($3::bigint=0 OR binding.key_id=$3)`

func readNewAPIReclaimCandidates(ctx context.Context, db controlQueryDB, account, base string, key int64) ([]newAPIReclaimCandidate, error) {
	rows, err := db.QueryContext(ctx, newAPICleanupCandidates, account, base, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var candidates []newAPIReclaimCandidate
	for rows.Next() {
		var c newAPIReclaimCandidate
		if err := rows.Scan(&c.group, &c.id, &c.user, &c.created, &c.remote, &c.encrypted, &c.idleSince, &c.active, &c.legacy, &c.routingID, &c.lastUsed); err != nil {
			return nil, err
		}
		if c.lastUsed < c.idleSince.Unix() {
			candidates = append(candidates, c)
		}
	}
	return candidates, rows.Err()
}

func (c newAPIReclaimCandidate) matches(account string, user int64, token newAPIToken) bool {
	if token.ID != c.id || token.UserID != user || token.Name != subKeyName(account, c.group) ||
		token.Group != c.remote || token.Created <= 0 || token.Accessed < token.Created || token.Accessed >= c.idleSince.Unix() {
		return false
	}
	if c.legacy {
		// Older rows from before ownership receipts must match the local
		// create window and the saved key's ID and secret. The latter is
		// compared to the unmasked upstream credential before DELETE.
		return c.encrypted != "" && token.Created >= c.created-10 && token.Created <= c.created+10
	}
	return token.UserID == c.user && token.Created == c.created
}

func newAPIReclaimRouteFailure(ctx context.Context, stage, source string, status int, class string) error {
	log.Printf("event=site_test_key_reclaim_route_check_failed stage=%s source_id=%q gateway_status=%d class=%s request_id=%q",
		stage, source, status, class, consoleRequestID(ctx))
	return errors.New("无法核对路由引用，未清理任何 Key")
}

// Saved routes can veto cleanup for any source. Enabled sources also require
// a live check for temporary routes absent from the configured inventory.
func (s *Service) newAPIReclaimRouteClear(ctx context.Context, tx *sql.Tx, sources []controlSource, secret string) (bool, error) {
	var referenced bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_configured_channels WHERE key_hashes ? $1 OR key_hashes ? $2)`,
		tokenHash(secret), tokenHash(strings.TrimPrefix(secret, "sk-"))).Scan(&referenced)
	if err != nil {
		return false, newAPIReclaimRouteFailure(ctx, "configured_channels", "", 0, databaseErrorClass(err))
	}
	if referenced {
		return false, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT 'snapshot',source_id,encrypted_snapshot FROM console_control_snapshots WHERE encrypted_snapshot<>''
 UNION ALL SELECT 'bootstrap',source_id,encrypted_snapshot FROM console_control_bootstraps
 UNION ALL SELECT 'managed',s.source_id,v.encrypted_bundle FROM console_managed_config_state s JOIN console_managed_config_versions v
 ON s.source_id=v.source_id AND v.revision IN (s.published_revision,s.draft_revision)`)
	if err != nil {
		return false, newAPIReclaimRouteFailure(ctx, "saved_configuration", "", 0, databaseErrorClass(err))
	}
	for rows.Next() {
		var kind, source, encrypted string
		if err := rows.Scan(&kind, &source, &encrypted); err != nil {
			rows.Close()
			return false, newAPIReclaimRouteFailure(ctx, "saved_configuration", "", 0, databaseErrorClass(err))
		}
		var raw string
		if kind == "managed" {
			raw, err = s.control.openManagedBundle(source, encrypted)
			if err != nil {
				rows.Close()
				return false, newAPIReclaimRouteFailure(ctx, "saved_configuration", source, 0, "invalid_managed_bundle")
			}
		} else {
			raw, err = s.control.decrypt(encrypted)
			if err != nil || !json.Valid([]byte(raw)) {
				rows.Close()
				return false, newAPIReclaimRouteFailure(ctx, "saved_configuration", source, 0, "invalid_"+kind)
			}
		}
		if strings.Contains(raw, strings.TrimPrefix(secret, "sk-")) {
			rows.Close()
			return false, nil
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return false, newAPIReclaimRouteFailure(ctx, "saved_configuration", "", 0, databaseErrorClass(err))
	}
	for _, src := range sources {
		if src.configKeyError != nil {
			return false, newAPIReclaimRouteFailure(ctx, "live_credentials", src.ID, 0, "invalid_configuration")
		}
		if src.ConfigKey != "" {
			src.Key = src.ConfigKey
		}
		// A static config fallback cannot prove that temporary routes are absent.
		res, status, err := subGateway(ctx, src, http.MethodGet, "/v1/channel-settings/providers", nil)
		if err != nil {
			class := sourceTransportErrorClass(err)
			if class == "" {
				class = "gateway_error"
			}
			return false, newAPIReclaimRouteFailure(ctx, "live_providers", src.ID, status, class)
		}
		var providers []configuredProvider
		if decodeMap(res["providers"], &providers) != nil || providers == nil {
			return false, newAPIReclaimRouteFailure(ctx, "live_providers", src.ID, status, "invalid_response")
		}
		for _, provider := range providers {
			for _, key := range providerKeys(provider.API) {
				if newAPIKeyValue(key) == secret {
					return false, nil
				}
			}
		}
	}
	return true, nil
}

// Prevent another console operation from adding or restoring a route between
// the final route check and DELETE. All locks share one short transaction;
// contention skips cleanup rather than waiting while another import is active.
func (s *Service) newAPIReclaimRouteLocks(ctx context.Context, tx *sql.Tx) ([]controlSource, error) {
	// Freeze source registration and enablement. Managed config can be
	// committed directly by a gateway without the console advisory lock,
	// so fence its state changes until the deletion decision is sent, too.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE console_sources, console_managed_config_state IN SHARE MODE NOWAIT`); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,enabled FROM console_sources ORDER BY id`)
	if err != nil {
		return nil, err
	}
	type sourceState struct {
		id      string
		enabled bool
	}
	var states []sourceState
	for rows.Next() {
		var state sourceState
		if err := rows.Scan(&state.id, &state.enabled); err != nil {
			rows.Close()
			return nil, err
		}
		states = append(states, state)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	held, _ := ctx.Value(newAPIImportSourceContext{}).(string)
	sources := make([]controlSource, 0, len(states))
	for _, state := range states {
		// A source disabled during an earlier write may still have that
		// write in flight. Keep its advisory lock for the saved-route check.
		if state.id != held {
			var locked bool
			if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock($1)`, controlLockID(state.id)).Scan(&locked); err != nil || !locked {
				return nil, errControlsBusy
			}
		}
		if !state.enabled {
			continue
		}
		src, err := s.control.sourceFrom(ctx, tx, state.id)
		if err != nil {
			return nil, newAPIReclaimRouteFailure(ctx, "live_credentials", state.id, 0, "source_unavailable")
		}
		sources = append(sources, src)
	}
	return sources, nil
}

type newAPIReclaimError struct {
	cause   error
	message string
}

var errNewAPIReclaimCandidateChanged = errors.New("检测 Key 的身份或近期使用状态已变化")

func (e *newAPIReclaimError) Error() string { return e.message }
func (e *newAPIReclaimError) Unwrap() error { return e.cause }

func (s *Service) newAPIProvisionGroupKey(ctx context.Context, account, base, job, name, group string, user int64, used int, protected map[string]bool) error {
	err := s.newAPICreateOwnedKey(ctx, account, base, job, name, group)
	var remote *subRemoteError
	if job == "" || !errors.As(err, &remote) || !remote.tokenLimitReached || remote.requiresBrowser() {
		return err
	}
	s.rememberNewAPITokenCapacity(ctx, account, base, user, used, err)
	reclaimed, cleanupErr := s.newAPIReclaimOne(ctx, account, base, job, job+":"+name, group, protected)
	if cleanupErr != nil {
		if pause := syncRatePause(cleanupErr, waitingKeyCreate); pause != nil {
			return pause
		}
		return &newAPIReclaimError{err, "站点释放 Key 名额时未能完成核对。" + cleanupErr.Error()}
	}
	if !reclaimed {
		return errNewAPIGroupKeyCapacity
	}
	// Exactly one create retry with the same pacing, durable intent and
	// uncertain-write handling. Never recursively reclaim on another rejection.
	err = s.newAPICreateOwnedKey(ctx, account, base, job, name, group)
	s.rememberNewAPITokenCapacity(ctx, account, base, user, used, err)
	return err
}

func (s *Service) newAPIReclaimOne(parent context.Context, account, base, job, scope, wantedGroup string, protected map[string]bool) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	var already bool
	if err := s.control.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_newapi_key_reclaims
 WHERE account_id=$1 AND attempt_scope=$2)`, account, scope).Scan(&already); err != nil || already {
		return false, err
	}
	candidates, err := readNewAPIReclaimCandidates(ctx, s.control.db, account, base, 0)
	if err != nil {
		return false, errors.New("无法核对检测 Key 的本地使用记录")
	}
	var pendingScope string
	var pendingGroup, pendingKey int64
	var pendingRecent bool
	err = s.control.db.QueryRowContext(ctx, `SELECT attempt_scope,group_id,remote_key_id,created_at>now()-interval '2 minutes'
 FROM console_newapi_key_reclaims WHERE account_id=$1 AND base=$2 AND state='pending'`, account, base).Scan(&pendingScope, &pendingGroup, &pendingKey, &pendingRecent)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, errors.New("无法核对上次清理结果")
	}
	if pendingKey == 0 && len(candidates) == 0 {
		return false, nil
	}
	auth, _, err := s.newAPIAuthAt(ctx, account, base)
	if err != nil || auth.UserID <= 0 {
		return false, errors.New("无法验证站点账号，未清理任何 Key")
	}
	var groups map[string]newAPIGroup
	if err := s.newAPICall(ctx, account, base, http.MethodGet, "/api/user/self/groups", nil, &groups); err != nil {
		return false, errors.New("无法复核站点分组，未清理任何 Key")
	}
	if _, ok := groups[wantedGroup]; !ok {
		return false, errors.New("目标分组当前不可用，未清理任何 Key")
	}
	present := make([]string, 0, len(groups))
	for name := range groups {
		present = append(present, name)
	}
	if err := s.clearNewAPIPresentObservations(ctx, account, base, present); err != nil {
		return false, errors.New("无法保存最新分组状态，未清理任何 Key")
	}
	inventory, err := s.newAPIReadTokenInventory(ctx, account, base, true)
	if err != nil {
		return false, errors.New("无法完整复核站点令牌，未清理任何 Key")
	}
	tokens, names := map[int64]newAPIToken{}, map[string]int{}
	for _, token := range inventory {
		tokens[token.ID] = token
		names[token.Name]++
	}
	if pendingKey != 0 {
		// A new run may reconcile an old attempt but must not replay DELETE.
		if _, exists := tokens[pendingKey]; exists {
			var current newAPIToken
			if pendingRecent || s.newAPICall(ctx, account, base, http.MethodGet, fmt.Sprintf("/api/token/%d", pendingKey), nil, &current) != nil || current.ID != pendingKey {
				return false, errors.New("上次自动清理的结果尚未确认，请稍后重试")
			}
			// Both reads still show it after the write window. Exclude that ID
			// from future attempts and allow another eligible token to be used.
			s.setNewAPIReclaimState(account, pendingScope, "rejected")
		} else if err := s.finishNewAPIReclaim(ctx, account, base, pendingScope, pendingGroup, pendingKey); err != nil {
			return false, err
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := max(candidates[i].lastUsed, tokens[candidates[i].id].Accessed), max(candidates[j].lastUsed, tokens[candidates[j].id].Accessed)
		if a == b {
			return candidates[i].id < candidates[j].id
		}
		return a < b
	})
	routes, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return false, errors.New("无法锁定路由状态，未清理任何 Key")
	}
	defer routes.Rollback()
	sources, err := s.newAPIReclaimRouteLocks(ctx, routes)
	if err != nil {
		return false, errors.New("路由状态无法核对或正在修改，未清理任何 Key")
	}
	for _, c := range candidates {
		if c.id == pendingKey {
			continue
		}
		token := tokens[c.id]
		route := tokens[c.routingID]
		dedicated := route.ID > 0 && route.Group == c.remote && route.UserID == auth.UserID &&
			route.Name == subRouteKeyName(account, c.group) && newAPIGroupTokenUsable(route)
		_, available := groups[c.remote]
		if (c.remote == wantedGroup || protected[c.remote] || c.encrypted == "") && !dedicated ||
			(available && !c.active) ||
			!c.matches(account, auth.UserID, token) || names[token.Name] != 1 {
			continue
		}
		secret, err := s.newAPIReclaimSecret(ctx, account, base, c)
		if err != nil {
			continue
		}
		clear, err := s.newAPIReclaimRouteClear(ctx, routes, sources, secret)
		if err != nil {
			return false, err
		}
		if clear {
			deleted, err := s.sendNewAPIReclaim(ctx, account, base, job, scope, c, auth, secret)
			if !errors.Is(err, errNewAPIReclaimCandidateChanged) {
				return deleted, err
			}
		}
	}
	return false, nil
}

func (s *Service) newAPIReclaimSecret(ctx context.Context, account, base string, c newAPIReclaimCandidate) (string, error) {
	var plain string
	var err error
	if c.encrypted != "" {
		plain, err = s.control.decrypt(c.encrypted)
	} else {
		var data struct {
			Key string `json:"key"`
		}
		err = s.newAPICall(ctx, account, base, http.MethodPost, fmt.Sprintf("/api/token/%d/key", c.id), nil, &data)
		plain = data.Key
	}
	if secret := newAPIKeyValue(plain); err == nil && secret != "" {
		return secret, nil
	}
	return "", errors.New("无法核对待回收 Key")
}

// Some New API sites allow at most three days per account log query.
// Check the full idle interval in adjacent inclusive Unix-second ranges,
// newest first, and stop as soon as any event rules out this candidate.
func (s *Service) newAPIReclaimUsageIdle(ctx context.Context, account, base, name string, since time.Time) (bool, error) {
	const maxRange = int64(3 * 24 * time.Hour / time.Second)
	first, end := since.Unix(), time.Now().Unix()
	if first <= 0 || first > end {
		return false, errors.New("无法确认站点用量，未删除")
	}
	for end >= first {
		start := max(first, end-maxRange+1)
		q := url.Values{"p": {"1"}, "page_size": {"1"}, "type": {"0"}, "token_name": {name},
			"start_timestamp": {strconv.FormatInt(start, 10)}, "end_timestamp": {strconv.FormatInt(end, 10)}}
		var usage struct {
			Total *int              `json:"total"`
			Items []json.RawMessage `json:"items"`
		}
		err := s.newAPICall(ctx, account, base, http.MethodGet, "/api/log/self?"+q.Encode(), nil, &usage)
		if pause := syncRatePause(err, waitingKeyCreate); pause != nil {
			return false, pause
		}
		if err != nil || usage.Total == nil || *usage.Total < 0 || usage.Items == nil {
			return false, errors.New("无法确认站点用量，未删除")
		}
		if *usage.Total != 0 || len(usage.Items) != 0 {
			return false, nil
		}
		end = start - 1
	}
	return true, nil
}

func (s *Service) sendNewAPIReclaim(ctx context.Context, account, base, job, scope string, c newAPIReclaimCandidate, auth subAuth, secret string) (bool, error) {
	path := "/api/token/" + strconv.FormatInt(c.id, 10)
	var fresh newAPIToken
	// Use the same validated account on the last direct lookup and DELETE.
	if err := newAPIJSON(ctx, base, http.MethodGet, path, &auth, nil, &fresh); err != nil {
		return false, errors.New("检测 Key 的远端身份或使用记录已变动，未删除")
	}
	if !c.matches(account, auth.UserID, fresh) {
		return false, errNewAPIReclaimCandidateChanged
	}
	actual := newAPIKeyValue(fresh.Key)
	if actual == "" {
		var data struct {
			Key string `json:"key"`
		}
		if err := s.newAPICall(ctx, account, base, http.MethodPost, path+"/key", nil, &data); err != nil {
			return false, errors.New("无法确认检测 Key 与站点原件一致，未删除")
		}
		actual = newAPIKeyValue(data.Key)
	}
	if actual != secret {
		return false, errNewAPIReclaimCandidateChanged
	}
	// Some New API builds initialize accessed_time but do not update it on
	// every model call. Require a clean upstream usage window as well.
	idle, err := s.newAPIReclaimUsageIdle(ctx, account, base, fresh.Name, c.idleSince)
	if err != nil {
		return false, err
	}
	if !idle {
		return false, errNewAPIReclaimCandidateChanged
	}
	n, err := s.subProbeWrite(ctx, `INSERT INTO console_newapi_key_reclaims(account_id,base,attempt_scope,group_id,remote_key_id)
 VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, account, base, scope, c.group, c.id)
	if err != nil || n != 1 {
		return false, errors.New("无法登记本次清理，未发送删除")
	}
	sent := false
	defer func() {
		if !sent {
			s.setNewAPIReclaimState(account, scope, "not_sent")
		}
	}()
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return false, errors.New("无法锁定账号，未发送删除")
	}
	defer tx.Rollback()
	var locked string
	// Fence stop/re-login, probe promotion and usage claim before sending a
	// destructive request. The lock is held only for the bounded DELETE.
	err = tx.QueryRowContext(ctx, `SELECT id FROM console_sub_accounts WHERE id=$1 AND base=$2 AND job_id=$3
 AND state='running' AND provider_kind='newapi'
 AND (CASE WHEN job_kind='sync' THEN COALESCE(sync_lease_until,lease_until) ELSE lease_until END)>clock_timestamp()+interval '7 seconds'
 FOR UPDATE NOWAIT`, account, base, job).Scan(&locked)
	if err != nil {
		return false, errors.New("账号任务或账单状态已变化，未发送删除")
	}
	candidates, err := readNewAPIReclaimCandidates(ctx, tx, account, base, c.id)
	if err != nil || len(candidates) != 1 || !c.same(candidates[0]) {
		return false, errors.New("检测 Key 的本地使用状态已变化，未发送删除")
	}
	var referenced bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_configured_channels WHERE key_hashes ? $1)`, tokenHash(secret)).Scan(&referenced); err != nil || referenced {
		return false, errors.New("检测 Key 的路由引用已变化，未发送删除")
	}
	if ctx.Err() != nil {
		return false, errors.New("清理超时，未发送删除")
	}
	if err := s.siteDetectionCooldown(ctx, newAPIKeyCreateScope(base), waitingKeyCreate); err != nil {
		return false, errors.New("站点正在冷却或无法核对冷却状态，未发送删除")
	}
	writeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	sent = true
	err = newAPIJSON(writeCtx, base, http.MethodDelete, path, &auth, nil, nil)
	cancel()
	_ = tx.Rollback()
	if err != nil {
		var remote *subRemoteError
		if errors.As(err, &remote) && remote.upstreamHTTPStatus >= 400 && remote.upstreamHTTPStatus < 500 && remote.upstreamHTTPStatus != 404 {
			s.setNewAPIReclaimState(account, scope, "rejected")
			if pause := syncRatePause(remote, waitingKeyCreate); pause != nil {
				writeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				if err := s.saveSiteDetectionCooldown(writeCtx, newAPIKeyCreateScope(base), pause.until, false); err != nil {
					log.Printf("event=site_test_key_reclaim_cooldown_failed class=%s", databaseErrorClass(err))
				}
				cancel()
				return false, pause
			}
			return false, errors.New("站点拒绝清理检测 Key，未重试创建")
		}
		return false, errors.New("检测 Key 删除结果待核对，不会重放删除或重试创建")
	}
	inventory, err := s.newAPIReadTokenInventory(ctx, account, base, true)
	if err != nil {
		return false, errors.New("无法确认检测 Key 已删除，未重试创建")
	}
	for _, token := range inventory {
		if token.ID == c.id {
			return false, errors.New("站点令牌清单仍有该 Key，未重试创建")
		}
	}
	if err := s.finishNewAPIReclaim(ctx, account, base, scope, c.group, c.id); err != nil {
		return false, err
	}
	log.Printf("event=site_test_key_reclaimed account_id=%s group_id=%d remote_key_id=%d request_id=%q", account, c.group, c.id, consoleRequestID(ctx))
	return true, nil
}

func (c newAPIReclaimCandidate) same(other newAPIReclaimCandidate) bool {
	return c.group == other.group && c.id == other.id && c.user == other.user && c.created == other.created &&
		c.encrypted == other.encrypted && c.remote == other.remote && c.idleSince.Equal(other.idleSince) &&
		c.active == other.active && c.legacy == other.legacy && c.routingID == other.routingID && c.lastUsed == other.lastUsed
}

func (s *Service) setNewAPIReclaimState(account, scope, state string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := s.control.db.ExecContext(ctx, `UPDATE console_newapi_key_reclaims SET state=$3,resolved_at=now()
 WHERE account_id=$1 AND attempt_scope=$2 AND state='pending'`, account, scope, state)
	if err != nil {
		log.Printf("event=site_test_key_reclaim_audit_failed class=%s", databaseErrorClass(err))
	}
}

func (s *Service) finishNewAPIReclaim(ctx context.Context, account, base, scope string, group, key int64) error {
	var saved int
	err := s.control.db.QueryRowContext(ctx, `WITH completed AS (
 UPDATE console_newapi_key_reclaims SET state='deleted',resolved_at=now()
 WHERE account_id=$1 AND attempt_scope=$3 AND base=$2 AND state='pending' AND group_id=$4 AND remote_key_id=$5 RETURNING account_id
 ), retired_key AS (
 UPDATE console_sub_targets SET remote_key_id=0,encrypted_key='',sync_key_state=''
 WHERE account_id IN (SELECT account_id FROM completed) AND group_id=$4 AND remote_key_id=$5
 AND EXISTS(SELECT 1 FROM console_sub_accounts WHERE id=$1 AND base=$2)
 ), released_name AS (
 DELETE FROM console_site_key_creates WHERE account_id IN (SELECT account_id FROM completed)
 AND name=$6 AND (acknowledged_base=$2 AND owned_key_id=$5 OR owned_key_id=0 AND acknowledged_at IS NULL
   AND created_at<(SELECT applied_at FROM console_schema_migrations WHERE version='0036_newapi_test_key_reclamation'))
 ) SELECT 1 FROM completed`, account, base, scope, group, key, subKeyName(account, group)).Scan(&saved)
	if err != nil {
		return errors.New("清理结果保存失败，未重试创建")
	}
	return nil
}
