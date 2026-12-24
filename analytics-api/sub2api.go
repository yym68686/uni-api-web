package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type subModelResult struct {
	Model   string     `json:"model"`
	State   string     `json:"state"`
	Message string     `json:"message"`
	Result  *subResult `json:"result"`
}
type subTarget struct {
	RateCoefficient float64                    `json:"rate_coefficient,omitempty"`
	SummaryModel    string                     `json:"summary_model,omitempty"`
	ReceiptModel    string                     `json:"receipt_model,omitempty"`
	DetailsOmitted  bool                       `json:"details_omitted,omitempty"`
	ListSummary     bool                       `json:"list_summary,omitempty"`
	ListOverview    *managementOverview        `json:"list_overview,omitempty"`
	CheckSourceID   string                     `json:"check_source_id,omitempty"`
	ObservedRates   map[string]subObservedRate `json:"observed_rates,omitempty"`
	ToolUse         *subCapabilityResult       `json:"tool_use,omitempty"`
	ToolUseState    string                     `json:"tool_use_state"`
	Compaction      *subCompaction             `json:"compaction,omitempty"`
	CompactionState string                     `json:"compaction_state"`
	QualityCheck    *ChannelCheck              `json:"quality_check,omitempty"`
	History         qualitySummary             `json:"history"`
	Models          []subModelResult           `json:"models"`
	GroupID         int64                      `json:"group_id"`
	Name            string                     `json:"name"`
	Platform        string                     `json:"platform"`
	Channel         string                     `json:"channel"`
	Rate            float64                    `json:"rate"`
	KeyID           int64                      `json:"key_id"`
	Active          bool                       `json:"active"`
	State           string                     `json:"state"`
	Message         string                     `json:"message"`
	Result          *subResult                 `json:"result"`
	Billing         *subBilling                `json:"billing"`
}
type subAccount struct {
	RateCoefficient  float64            `json:"rate_coefficient,omitempty"`
	ActiveGroups     *int               `json:"active_groups,omitempty"`
	CompletedGroups  *int               `json:"completed_groups,omitempty"`
	HasSavedPassword bool               `json:"has_saved_password"`
	ProviderKind     string             `json:"provider_kind"`
	LoginName        string             `json:"login_name"`
	ID               string             `json:"id"`
	Name             string             `json:"name"`
	Base             string             `json:"base"`
	Email            string             `json:"email"`
	State            string             `json:"state"`
	JobKind          string             `json:"job_kind"`
	SyncModels       []string           `json:"sync_models,omitempty"`
	SyncOnly         bool               `json:"sync_only,omitempty"`
	Progress         *subSyncProgress   `json:"progress,omitempty"`
	SyncPhase        string             `json:"sync_phase,omitempty"`
	SyncRetryAt      int64              `json:"sync_retry_at,omitempty"`
	ProbeLimits      subProbeLimits     `json:"probe_limits"`
	Message          string             `json:"message"`
	SyncedAt         int64              `json:"synced_at"`
	Targets          []subTarget        `json:"targets"`
	Balance          *subAccountBalance `json:"balance"`
}
type subChallenge struct {
	Owner, Base, Email, Name, Temp string
	Password                       string
	AccountID                      string
	AccountBase                    string
	SyncModels                     []string
	Until                          int64
}

func (s *Service) subAccounts(w http.ResponseWriter, r *http.Request) {
	owner, _ := s.controlUser(r)
	// Group summaries initialize import defaults. Correlate their existing
	// readers even below the old slow-account threshold, without extra reads.
	if consoleObservedReadKind(r) == "sub_group_summary" {
		r = r.WithContext(managementTraceContext(r.Context()))
	}
	trace := newSubAccountsReadTrace(r)
	defer trace.finish()
	accountID, groupID := r.PathValue("id"), int64Param(r.PathValue("group"))
	if summaryView(r) == "rates" {
		if r.URL.Query().Get("account_id") != "" || r.PathValue("id") != "" {
			http.Error(w, "账单倍率范围无效", http.StatusBadRequest)
			return
		}
		trace.next("observed_rates")
		s.subAccountRatesSummary(w, r, owner)
		return
	}
	if scoped := r.URL.Query().Get("account_id"); scoped != "" {
		if accountID != "" || summaryView(r) != "summary" {
			http.Error(w, "账号范围仅用于摘要读取", 400)
			return
		}
		accountID = scoped
	}
	omitRates := r.URL.Query().Get("include_rates") == "0"
	if omitRates && (accountID == "" || summaryView(r) != "summary") {
		http.Error(w, "账单倍率范围无效", http.StatusBadRequest)
		return
	}
	accounts, err := readSubAccountHeaders(r.Context(), s.control.db, owner, accountID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if accountID != "" && len(accounts) == 0 {
		http.Error(w, "分组不存在", 404)
		return
	}
	trace.next("shared_quality")
	trace.accounts = len(accounts)
	if summaryView(r) == "accounts" {
		if err := s.subAccountProgress(r.Context(), owner, accounts); err != nil {
			http.Error(w, "账号状态暂不可用", 503)
			return
		}
		w.Header().Set("X-Console-Account-Scope", "v2")
		trace.next("serialize")
		s.writeAccountSummary(w, r, accounts)
		return
	}
	if err := s.readSubAccountDetailsFrom(r.Context(), s.control.db, owner, accountID, groupID, r.URL.Query().Get("model"), summaryView(r) == "summary", omitRates, accounts, trace); err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if r.PathValue("id") != "" && (len(accounts) != 1 || len(accounts[0].Targets) != 1) {
		http.Error(w, "分组不存在", 404)
		return
	}
	trace.next("serialize")
	if summaryView(r) == "summary" {
		s.writeAccountSummary(w, r, accounts)
		return
	}
	writeJSON(w, 200, map[string]any{"data": accounts})
}

type subInitialModelsKey struct{}

func subInitialModels(r *http.Request) []string {
	if models, ok := r.Context().Value(subInitialModelsKey{}).([]string); ok && models != nil {
		return models
	}
	return []string{}
}

func (s *Service) subAddAccount(w http.ResponseWriter, r *http.Request) {
	owner, _ := s.controlUser(r)
	var in struct {
		Username               string            `json:"username"`
		Name                   string            `json:"name"`
		Base                   string            `json:"base"`
		PreviousBase           string            `json:"previous_base"`
		Email                  string            `json:"email"`
		Password               string            `json:"password"`
		Access                 string            `json:"access_token"`
		Refresh                string            `json:"refresh_token"`
		BrowserKind            string            `json:"browser_kind"`
		BrowserUserID          int64             `json:"browser_user_id"`
		BrowserUsername        string            `json:"browser_username"`
		BrowserCookies         map[string]string `json:"browser_cookies"`
		BrowserSessionID       string            `json:"browser_session_id"`
		BrowserAccessExpiresAt int64             `json:"browser_access_expires_at"`
		Challenge              string            `json:"challenge"`
		Code                   string            `json:"totp_code"`
		Models                 []string          `json:"models"`
	}
	if !decodeConfiguration(w, r, &in) {
		return
	}
	if in.Username != "" {
		in.Email = in.Username
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	var auth subAuth
	var err error
	accountID := r.PathValue("id")
	if accountID == "" && in.Challenge == "" {
		models, ok := validatedSubSyncModels(w, in.Models, true)
		if !ok {
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), subInitialModelsKey{}, models))
	}
	var savedKind string
	if accountID != "" {
		// Changing a site requires an explicit compare-and-swap and fresh input;
		// legacy clients cannot redirect the server's saved credentials.
		requestedBase := in.Base
		var state, encryptedPassword string
		err = s.control.db.QueryRowContext(ctx, `SELECT base,email,name,provider_kind,state,encrypted_login_password FROM console_sub_accounts WHERE id=$1 AND owner=$2`, accountID, owner).Scan(&in.Base, &in.Email, &in.Name, &savedKind, &state, &encryptedPassword)
		if err != nil {
			http.Error(w, "账号不存在", 404)
			return
		}
		if state == "queued" || state == "running" {
			http.Error(w, "该账号已有任务进行中，请等待完成", 409)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), subLoginBaseKey{}, in.Base))
		if in.PreviousBase != "" {
			if in.PreviousBase != in.Base {
				http.Error(w, "站点地址已变化，请刷新后重试", 409)
				return
			}
			in.Base, err = subBase(requestedBase)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
		}
		// Reuse credentials only after ownership and the immutable site identity
		// have been checked. Password reads use the separate credentials endpoint.
		if in.Password == "" && in.Access == "" && in.BrowserKind != "newapi" && in.Challenge == "" {
			if in.Base != subLoginBase(r) {
				http.Error(w, "更改站点地址需要填写密码或完成浏览器登录", 400)
				return
			}
			if encryptedPassword == "" {
				http.Error(w, subMissingLoginPasswordMessage, 400)
				return
			}
			in.Password, err = s.control.decrypt(encryptedPassword)
			if err != nil || in.Password == "" {
				http.Error(w, "自动登录凭据无法解密，请重新输入密码", 400)
				return
			}
		}
	}
	if in.Challenge != "" {
		plain, e := s.control.decrypt(in.Challenge)
		var challenge subChallenge
		parseErr := json.Unmarshal([]byte(plain), &challenge)
		originalBase := challenge.AccountBase
		if originalBase == "" {
			originalBase = challenge.Base // Previously issued same-site challenges.
		}
		if e != nil || parseErr != nil || challenge.Owner != owner || challenge.AccountID != accountID || challenge.Until < time.Now().Unix() || (accountID != "" && (originalBase != subLoginBase(r) || challenge.Email != in.Email)) {
			http.Error(w, "验证会话已失效，请重新登录", 400)
			return
		}
		if accountID == "" {
			r = r.WithContext(context.WithValue(r.Context(), subInitialModelsKey{}, challenge.SyncModels))
		}
		if strings.HasPrefix(challenge.Temp, "newapi:") {
			s.newAPIAddAccount(w, r, challenge.Base, challenge.Email, challenge.Name, challenge.Password, strings.TrimPrefix(challenge.Temp, "newapi:"), in.Code)
			return
		}
		in.Base, in.Email, in.Name = challenge.Base, challenge.Email, challenge.Name
		in.Password = challenge.Password
		if len(in.Code) != 6 {
			http.Error(w, "请输入六位验证码", 400)
			return
		}
		err = subJSON(ctx, subHTTP, in.Base, "POST", "/api/v1/auth/login/2fa", "", map[string]string{"temp_token": challenge.Temp, "totp_code": in.Code}, &auth, "")
	} else {
		in.Base, err = subBase(in.Base)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		in.Email = strings.TrimSpace(in.Email)
		in.Name = strings.TrimSpace(in.Name)
		if len(in.Name) > 120 || len(in.Email) > 320 || in.Email == "" || len(in.Password) > 1024 || len(in.Access) > 8192 || len(in.Refresh) > 8192 {
			http.Error(w, "账号信息无效", 400)
			return
		}
		if in.Name == "" {
			u, _ := url.Parse(in.Base)
			in.Name = u.Hostname()
		}
		if in.BrowserKind != "" && in.BrowserKind != "newapi" {
			http.Error(w, "浏览器登录类型无效", 400)
			return
		}
		if in.BrowserKind == "newapi" {
			if savedKind != "" && savedKind != "newapi" {
				http.Error(w, "账号站点类型不一致", 400)
				return
			}
			s.newAPIBrowserAccount(w, r, in.Base, in.Email, in.Name, in.Password, newAPIBrowserAuth{
				Access: in.Access, UserID: in.BrowserUserID, Username: in.BrowserUsername,
				SessionID: in.BrowserSessionID, AccessExpiry: in.BrowserAccessExpiresAt, Cookies: in.BrowserCookies,
			})
			return
		}
		if in.Access == "" {
			kind, e := savedKind, error(nil)
			if kind == "" {
				kind, e = detectSite(ctx, in.Base)
			}
			if e != nil {
				http.Error(w, e.Error(), 400)
				return
			}
			if kind == "newapi" {
				s.newAPIAddAccount(w, r, in.Base, in.Email, in.Name, in.Password, "", "")
				return
			}
		}
		if in.Access != "" {

			auth = subAuth{Access: strings.TrimSpace(in.Access), Refresh: strings.TrimSpace(in.Refresh)}
			var user struct {
				Email string `json:"email"`
			}
			err = subJSON(ctx, subHTTP, in.Base, "GET", "/api/v1/auth/me", auth.Access, nil, &user, "")
			if err == nil && !strings.EqualFold(user.Email, in.Email) {
				http.Error(w, "会话令牌与填写的邮箱不一致", 400)
				return
			}
		} else {
			if in.Password == "" {
				http.Error(w, "请输入密码或会话令牌", 400)
				return
			}
			err = subJSON(ctx, subHTTP, in.Base, "POST", "/api/v1/auth/login", "", map[string]string{"email": in.Email, "password": in.Password}, &auth, "")
		}
	}
	if err != nil {
		var remote *subRemoteError
		if errors.As(err, &remote) && remote.requiresBrowser() {
			writeJSON(w, 200, map[string]any{"requires_browser": true, "browser_base": in.Base})
			return
		}
		http.Error(w, err.Error(), 400)
		return
	}
	if auth.Requires2FA {
		raw, _ := json.Marshal(subChallenge{Owner: owner, Base: in.Base, Email: in.Email, Name: in.Name, Password: in.Password, Temp: auth.Temp, AccountID: accountID, AccountBase: subLoginBase(r), SyncModels: subInitialModels(r), Until: time.Now().Add(5 * time.Minute).Unix()})
		challenge, e := s.control.encrypt(string(raw))
		if e != nil {
			http.Error(w, "验证会话创建失败", 503)
			return
		}
		writeJSON(w, 200, map[string]any{"requires_2fa": true, "challenge": challenge})
		return
	}
	if auth.Access == "" {
		http.Error(w, "站点未返回登录凭据", 400)
		return
	}
	// Verify the authenticated identity even after the TOTP exchange.
	var profile struct {
		Email string `json:"email"`
	}
	if err = subJSON(ctx, subHTTP, in.Base, "GET", "/api/v1/auth/me", auth.Access, nil, &profile, ""); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if !strings.EqualFold(profile.Email, in.Email) {
		http.Error(w, "登录账号与邮箱不一致", 400)
		return
	}
	in.Email = strings.ToLower(profile.Email)
	if auth.ExpiresIn > 0 {
		auth.ExpiresAt = time.Now().Add(time.Duration(auth.ExpiresIn) * time.Second).Unix()
	}
	auth.Temp = ""
	auth.Requires2FA = false
	raw, _ := json.Marshal(auth)
	encrypted, err := s.control.encrypt(string(raw))
	if err != nil {
		http.Error(w, "凭据保存失败", 503)
		return
	}
	encryptedPassword := ""
	if in.Password != "" {
		encryptedPassword, err = s.control.encrypt(in.Password)
		if err != nil {
			http.Error(w, "凭据保存失败", 503)
			return
		}
	}
	if accountID != "" {
		s.subSaveLogin(w, r, in.Base, in.Email, "sub2api", encrypted, encryptedPassword)
		return
	}
	var id string
	err = s.control.db.QueryRowContext(ctx, `INSERT INTO console_sub_accounts(id,owner,name,base,email,encrypted_auth,encrypted_login_password,state,job_kind,sync_models) VALUES($1,$2,$3,$4,$5,$6,$7,'queued','sync',$8) ON CONFLICT(owner,base,email) DO UPDATE SET name=excluded.name,encrypted_auth=excluded.encrypted_auth,encrypted_login_password=CASE WHEN excluded.encrypted_login_password<>'' THEN excluded.encrypted_login_password ELSE console_sub_accounts.encrypted_login_password END,state='queued',job_kind='sync',sync_models=excluded.sync_models,job_id='',message='',lease_until=NULL WHERE console_sub_accounts.state NOT IN ('queued','running') RETURNING id`, "sub_"+randomID()[:16], owner, in.Name, in.Base, in.Email, encrypted, encryptedPassword, mustJSON(subInitialModels(r))).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "该账号已有任务进行中，请等待完成", 409)
		return
	}
	if err != nil {
		http.Error(w, "账号保存失败", 503)
		return
	}
	writeJSON(w, 202, map[string]any{"id": id, "queued": true})
}

// Reauthenticate without a sync job, model probes, or route changes. Same-site
// logins preserve edit drafts; an explicit address change invalidates checks.
func (s *Service) subSaveLogin(w http.ResponseWriter, r *http.Request, base, login, kind, encrypted, encryptedPassword string) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	owner, _ := s.controlUser(r)
	id := r.PathValue("id")
	unlock, err := s.subLockAuth(ctx, id)
	if err != nil {
		http.Error(w, "账号会话正在更新，请稍后重试", 409)
		return
	}
	defer unlock()
	previousBase := subLoginBase(r)
	if previousBase != "" && previousBase != base {
		s.subSaveSiteAddress(w, r, ctx, previousBase, base, login, kind, encrypted, encryptedPassword)
		return
	}
	// Keep the last successful balance and timestamp as a fallback, but have
	// the next balance read validate the newly saved session even within its TTL.
	result, err := s.control.db.ExecContext(ctx, `UPDATE console_sub_accounts SET encrypted_auth=$3,encrypted_login_password=CASE WHEN $7<>'' THEN $7 ELSE encrypted_login_password END,balance=balance || '{"refresh_required":true}'::jsonb,state='idle',message='' WHERE id=$1 AND owner=$2 AND base=$4 AND lower(email)=lower($5) AND provider_kind=$6 AND state NOT IN ('queued','running')`, id, owner, encrypted, base, login, kind, encryptedPassword)
	if err != nil {
		http.Error(w, "凭据保存失败", 503)
		return
	}
	if n, _ := result.RowsAffected(); n != 1 {
		http.Error(w, "账号已变化或有任务进行中，请重试", 409)
		return
	}
	writeJSON(w, 200, map[string]any{"id": id, "base": base, "authenticated": true, "queued": false})
}

func (s *Service) subSync(w http.ResponseWriter, r *http.Request) {
	models, ok := decodeSubSyncModels(w, r)
	if !ok {
		return
	}
	owner, _ := s.controlUser(r)
	result, err := s.control.db.ExecContext(r.Context(), `UPDATE console_sub_accounts SET state='queued',job_kind='sync',sync_models=$3,job_id='',lease_until=NULL,message='' WHERE id=$1 AND owner=$2 AND state NOT IN ('queued','running')`, r.PathValue("id"), owner, mustJSON(models))
	if err != nil {
		http.Error(w, "无法同步账号", 503)
		return
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		http.Error(w, "账号不存在或已有任务进行中", 409)
		return
	}
	writeJSON(w, 202, map[string]bool{"queued": true})
}

func (s *Service) subSyncAll(w http.ResponseWriter, r *http.Request) {
	models, ok := decodeSubSyncModels(w, r)
	if !ok {
		return
	}
	s.queueSubSyncAll(w, r, models)
}

// Both single-account and all-account syncs capture the same explicit scope.
// Reject missing/empty selections before touching durable jobs; NULL is only
// retained for initial account creation and already queued legacy work.
func decodeSubSyncModels(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	var in struct {
		Models []string `json:"models"`
	}
	if !decodeConfiguration(w, r, &in) {
		return nil, false
	}
	return validatedSubSyncModels(w, in.Models, false)
}

func validatedSubSyncModels(w http.ResponseWriter, input []string, allowEmpty bool) ([]string, bool) {
	if (!allowEmpty && len(input) == 0) || len(input) > 256 {
		http.Error(w, "请在检测模型设置中选择模型（最多 256 个）", 400)
		return nil, false
	}
	models := []string{}
	seen := map[string]bool{}
	for _, model := range input {
		if !validProbeModel(model) || nonTextModel.MatchString(model) {
			http.Error(w, "无效的文本检测模型", 400)
			return nil, false
		}
		if !seen[model] {
			models = append(models, model)
			seen[model] = true
		}
	}
	return models, true
}

// An explicit empty scope is understood by existing workers as no model
// probes. A dedicated endpoint cannot fall back to a legacy detect-all call.
func (s *Service) subSyncAllOnly(w http.ResponseWriter, r *http.Request) {
	s.queueSubSyncAll(w, r, []string{})
}

func (s *Service) queueSubSyncAll(w http.ResponseWriter, r *http.Request, models []string) {
	owner, _ := s.controlUser(r)
	var queued int
	// Lock in the same order as grouped checks. One atomic update prevents
	// partial submission and re-queuing accounts claimed by another request.
	err := s.control.db.QueryRowContext(r.Context(), `WITH candidates AS (
		SELECT id FROM console_sub_accounts WHERE owner=$1 AND state NOT IN ('queued','running') ORDER BY id FOR UPDATE
	), queued AS (
		UPDATE console_sub_accounts a SET state='queued',job_kind='sync',sync_models=$2,job_id='',lease_until=NULL,message=''
		FROM candidates c WHERE a.id=c.id AND a.state NOT IN ('queued','running') RETURNING a.id
	) SELECT count(*) FROM queued`, owner, mustJSON(models)).Scan(&queued)
	if err != nil {
		http.Error(w, "无法批量同步账号", 503)
		return
	}
	writeJSON(w, 202, map[string]int{"queued": queued})
}

func (s *Service) subDelete(w http.ResponseWriter, r *http.Request) {
	owner, _ := s.controlUser(r)
	var recharge bool
	if err := s.control.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM console_recharge_jobs WHERE account_id=$1 AND owner=$2)`, r.PathValue("id"), owner).Scan(&recharge); err != nil {
		http.Error(w, "删除前无法确认充值记录，请稍后重试", 503)
		return
	}
	if recharge {
		http.Error(w, "此账号有充值账目，请保留账号以便核对原订单和恢复资料；当前不能直接删除", 409)
		return
	}
	result, err := s.control.db.ExecContext(r.Context(), `DELETE FROM console_sub_accounts WHERE id=$1 AND owner=$2 AND state NOT IN ('running','queued')
 AND NOT EXISTS(SELECT 1 FROM console_upstream_rotations WHERE account_id=$1 AND NOT finished)`, r.PathValue("id"), owner)
	if err != nil {
		http.Error(w, "删除失败", 503)
		return
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		http.Error(w, "请先停止任务，或账号已不存在", 409)
		return
	}
	// Do not modify unrelated upstream keys. The UI explicitly describes local removal.
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (s *Service) subStop(w http.ResponseWriter, r *http.Request) {
	owner, _ := s.controlUser(r)
	tx, err := s.control.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "停止失败", 503)
		return
	}
	defer tx.Rollback()
	var id string
	err = tx.QueryRowContext(r.Context(), `UPDATE console_sub_accounts SET state='stopped',job_kind='',job_id='',lease_until=NULL,sync_lease_until=NULL,sync_phase='',sync_retry_at=NULL,sync_resume_at=NULL,message='检测已停止' WHERE id=$1 AND owner=$2 RETURNING id`, r.PathValue("id"), owner).Scan(&id)
	if err != nil {
		http.Error(w, "账号不存在", 404)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `UPDATE console_model_fingerprints SET state='interrupted',message='检测已停止',deadline=NULL WHERE account_id=$1 AND state IN ('queued','running')`, id); err != nil {
		http.Error(w, "停止检测失败", 503)
		return
	}
	_, err = tx.ExecContext(r.Context(), `WITH stopped AS (UPDATE console_sub_targets SET state='interrupted',message='检测已停止，已有结果保留' WHERE account_id=$1 AND state IN ('queued','running') RETURNING group_id) UPDATE console_sub_models SET state='interrupted',message='检测已停止' WHERE account_id=$1 AND state IN ('queued','running')`, id)
	if err == nil {
		_, err = tx.ExecContext(r.Context(), `UPDATE console_sub_targets SET compaction_state='interrupted' WHERE account_id=$1 AND compaction_state IN ('queued','running')`, id)
	}
	if err == nil {
		_, err = tx.ExecContext(r.Context(), `UPDATE console_sub_targets SET tool_use_state='interrupted' WHERE account_id=$1 AND tool_use_state IN ('queued','running')`, id)
	}
	if err == nil {
		_, err = tx.ExecContext(r.Context(), `UPDATE console_sub_models SET pending_tiers='{}',running_tiers='{}'
 WHERE account_id=$1 AND (cardinality(pending_tiers)>0 OR cardinality(running_tiers)>0)`, id)
	}
	if err == nil {
		_, err = tx.ExecContext(r.Context(), `DELETE FROM console_sub_check_queue WHERE account_id=$1`, id)
	}
	if err != nil || tx.Commit() != nil {
		http.Error(w, "停止失败", 503)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

type subSelection struct {
	AccountID string   `json:"account_id"`
	GroupID   int64    `json:"group_id"`
	Models    []string `json:"models"`
}

func (s *Service) subCheck(w http.ResponseWriter, r *http.Request) {
	s.subQueueChecks(w, r, false)
}

func (s *Service) subQualityCheck(w http.ResponseWriter, r *http.Request) {
	s.subQueueChecks(w, r, true)
}

func (s *Service) subQueueChecks(w http.ResponseWriter, r *http.Request, qualityOnly bool) {
	kind := "check"
	if qualityOnly {
		kind = "quality"
	}
	s.subQueueChecksKind(w, r, kind)
}

func (s *Service) subQueueChecksKind(w http.ResponseWriter, r *http.Request, kind string) {
	owner, _ := s.controlUser(r)
	var in struct {
		Targets       []subSelection `json:"targets"`
		DirectoryMode string         `json:"directory_mode"`
		Manual        bool           `json:"manual"`
	}
	if !decodeConfiguration(w, r, &in) {
		return
	}
	if len(in.Targets) == 0 {
		http.Error(w, "请至少选择一个分组", 400)
		return
	}
	tx, err := s.control.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "任务创建失败", 503)
		return
	}
	defer tx.Rollback()
	// Consistent account lock order also prevents overlapping batches from deadlocking.
	disabled, _, err := readDisabledDetection(r.Context(), tx, owner)
	if err != nil {
		http.Error(w, "检测开关读取失败", 503)
		return
	}
	sort.Slice(in.Targets, func(i, j int) bool { return in.Targets[i].AccountID < in.Targets[j].AccountID })
	// Lock each account once. Active work keeps its lease and original job kind;
	// unrelated checks are saved separately until that worker has finished.
	busy := map[string]bool{}
	seen := map[string]bool{}
	for _, target := range in.Targets {
		if in.DirectoryMode != "" && (in.Manual || kind != "check" || target.AccountID != in.Targets[0].AccountID) {
			http.Error(w, "检测范围无效", 400)
			return
		}
		if !in.Manual && disabled[(detectionTarget{Account: target.AccountID, Group: target.GroupID}).scope()] {
			if in.DirectoryMode != "" {
				http.Error(w, "检测开关已变化，请重新预览", 409)
				return
			}
			continue
		}
		if _, ok := busy[target.AccountID]; !ok {
			var state, jobKind string
			err = tx.QueryRowContext(r.Context(), `SELECT state,job_kind FROM console_sub_accounts WHERE id=$1 AND owner=$2 FOR UPDATE`, target.AccountID, owner).Scan(&state, &jobKind)
			if err != nil || ((state == "queued" || state == "running") && jobKind == "sync") {
				http.Error(w, "所选账号不存在或正在同步，请稍后重试", 409)
				return
			}
			busy[target.AccountID] = state == "queued" || state == "running"
		}
		if in.DirectoryMode != "" && (busy[target.AccountID] || !validateDirectoryTarget(r.Context(), tx, in.DirectoryMode, target)) {
			http.Error(w, "账号忙或分组目录已变更，请重新打开并预览", 409)
			return
		}
		models := subSelectionModels(target, kind)
		for _, model := range models {
			if kind == "check" && nonTextModel.MatchString(model) {
				http.Error(w, "非文本模型不能使用文本检测", 400)
				return
			}
			if model != "" && !validProbeModel(model) {
				http.Error(w, "不支持的检测模型", 400)
				return
			}
			key := target.AccountID + ":" + strconv.FormatInt(target.GroupID, 10) + ":" + model
			if seen[key] {
				continue
			}
			seen[key] = true
			code, e := s.subEnqueueCheck(r.Context(), tx, target, kind, model)
			if e != nil {
				http.Error(w, e.Error(), code)
				return
			}
		}
	}
	// Start idle accounts immediately; busy accounts retain their current work.
	for id, active := range busy {
		if !active {
			if err = s.subPromoteAccountChecks(r.Context(), tx, id); err != nil {
				http.Error(w, "任务创建失败", 503)
				return
			}
		}
	}
	if tx.Commit() != nil {
		http.Error(w, "任务创建失败", 503)
		return
	}
	writeJSON(w, 202, map[string]bool{"queued": true})
}

// Durable queue with leases: page reloads do not cancel work. Interrupted paid
// requests are never automatically replayed after a process crash.
type subJob struct {
	syncModels                       []byte
	id, base, kind, encrypted, token string
	run, phase                       string
	paused                           bool
}

func (s *Service) subWorkerLoop(parent context.Context) {
	s.subWorkerLoopWithDrain(parent, func(ctx context.Context) bool {
		return subDrainRequested(ctx, subDrainMetricsURL)
	})
}

func (s *Service) subWorkerLoopWithDrain(parent context.Context, probe func(context.Context) bool) {
	ctx, stop := context.WithCancel(parent)
	defer stop()
	// Do not claim even the first job if this instance is already draining.
	if ctx.Err() != nil || probe(ctx) {
		return
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Add(1)
	go func() {
		defer wg.Done()
		subWatchDrain(ctx, probe, stop)
	}()
	for ctx.Err() == nil {
		if s.subExpireJobs(ctx) == nil {
			// Claim before launching: every queued account gets its own worker, while
			// the database lease still prevents duplicate work across replicas.
			for ctx.Err() == nil {
				job, err := s.subClaimJob(ctx)
				if err != nil {
					break
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					jobCtx := parent
					if job.kind == "sync" {
						jobCtx = ctx
					}
					s.subRunJob(jobCtx, job)
				}()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (s *Service) subExpireJobs(ctx context.Context) error {
	if err := s.subSuspendSync(ctx, "", ""); err != nil {
		return err
	}
	// Expiry means the previous worker cannot report safely. Preserve old results.
	_, err := s.control.db.ExecContext(ctx, `WITH expired AS (
 UPDATE console_sub_accounts SET state='interrupted',message='服务重启或任务中断，请手动重新检测',job_kind='',job_id='',lease_until=NULL,sync_phase='',sync_retry_at=NULL
 WHERE state='running' AND lease_until<now() RETURNING id
 ), targets AS (UPDATE console_sub_targets SET state='interrupted',message='上次检测中断'
 WHERE account_id IN (SELECT id FROM expired) AND state IN ('running','queued') RETURNING account_id)
 UPDATE console_sub_models SET state=CASE WHEN state IN ('running','queued') THEN 'interrupted' ELSE state END,
 message=CASE WHEN state IN ('running','queued') THEN '上次检测中断' ELSE message END,
 pending_tiers='{}',running_tiers='{}'
 WHERE account_id IN (SELECT id FROM expired) AND (state IN ('running','queued') OR cardinality(pending_tiers)>0 OR cardinality(running_tiers)>0)`)
	if err != nil {
		return err
	}
	_, err = s.control.db.ExecContext(ctx, `UPDATE console_sub_targets t SET compaction_state='interrupted' WHERE compaction_state IN ('queued','running') AND NOT EXISTS(SELECT 1 FROM console_sub_accounts a WHERE a.id=t.account_id AND a.state IN ('queued','running'))`)
	if err == nil {
		_, err = s.control.db.ExecContext(ctx, `UPDATE console_sub_targets t SET tool_use_state='interrupted' WHERE tool_use_state IN ('queued','running') AND NOT EXISTS(SELECT 1 FROM console_sub_accounts a WHERE a.id=t.account_id AND a.state IN ('queued','running'))`)
	}
	return err
}

func (s *Service) subClaimJob(ctx context.Context) (subJob, error) {
	var job subJob
	if err := s.subPromoteChecks(ctx); err != nil {
		return job, err
	}
	err := s.control.db.QueryRowContext(ctx, `UPDATE console_sub_accounts SET state='running',job_id=CASE WHEN job_kind='sync' THEN $2||$1 ELSE $1 END,
 sync_run_id=CASE WHEN state='queued' AND job_kind IN ('sync','check') THEN $1 WHEN state='running' THEN sync_run_id ELSE '' END,
 sync_phase=CASE WHEN state='queued' AND job_kind='sync' THEN 'discovering' WHEN job_kind='check' THEN '' WHEN state='running' THEN sync_phase ELSE '' END,
 sync_retry_at=NULL,sync_resume_at=NULL,
 sync_pause_count=CASE WHEN state='running' THEN sync_pause_count ELSE 0 END,
 sync_key_pause_count=CASE WHEN state='running' THEN sync_key_pause_count ELSE 0 END,
 sync_models=CASE WHEN job_kind='sync' THEN COALESCE(sync_models,'[]'::jsonb) ELSE sync_models END,
 sync_plan_ready=state='running' AND sync_plan_ready,
 sync_handoff_partial=state='running' AND sync_handoff_partial,
 lease_until=CASE WHEN job_kind<>'sync' THEN clock_timestamp()+$3*interval '1 second' END,
 sync_lease_until=CASE WHEN job_kind='sync' THEN clock_timestamp()+$3*interval '1 second' END
 WHERE id=(SELECT id FROM console_sub_accounts WHERE state='queued' OR
   (state='running' AND lease_until IS NULL AND sync_lease_until IS NULL AND
    (job_kind IN ('sync','check') AND job_id='' AND sync_resume_at<=now() OR job_kind='sync' AND sync_retry_at<=now()))
   ORDER BY created_at FOR UPDATE SKIP LOCKED LIMIT 1)
 RETURNING id,base,job_kind,encrypted_auth,COALESCE(sync_models,'null'::jsonb),job_id,sync_run_id,sync_phase,sync_phase NOT IN ('','discovering')`,
		randomID(), subSyncLeasePrefix, int(subJobLeaseDuration/time.Second)).Scan(&job.id, &job.base, &job.kind, &job.encrypted, &job.syncModels, &job.token, &job.run, &job.phase, &job.paused)
	return job, err
}

// Synchronous queue execution is useful for a caller processing a single job.
func (s *Service) subWorkOne(ctx context.Context) bool {
	if s.subExpireJobs(ctx) != nil {
		return false
	}
	job, err := s.subClaimJob(ctx)
	if err != nil {
		return false
	}
	s.subRunJob(ctx, job)
	return true
}

func (s *Service) subRunJob(parent context.Context, claimed subJob) {
	maxRuntime := 30 * time.Minute
	if claimed.kind == "sync" || claimed.kind == "check" {
		// Bulk model checks and synchronization can both span large plans.
		maxRuntime = 4 * time.Hour
	}
	deadline, done := context.WithTimeout(parent, maxRuntime)
	defer done()
	ctx, cancel := context.WithCancelCause(deadline)
	defer cancel(nil)
	id, base, kind, encrypted, job := claimed.id, claimed.base, claimed.kind, claimed.encrypted, claimed.token
	var err error
	if kind == "sync" && len(claimed.syncModels) > 0 {
		var models []string
		if err = json.Unmarshal(claimed.syncModels, &models); err == nil {
			if models == nil {
				models = []string{}
			}
			ctx = withSubSyncModels(ctx, models)
		}
	}
	syncOnly := kind == "sync" && subSyncMetadataOnly(ctx)

	heartbeatDone := make(chan struct{})
	go func(leaseCtx context.Context) {
		defer close(heartbeatDone)
		s.subRenewJobLease(leaseCtx, id, job, cancel)
	}(ctx)
	defer func() { cancel(nil); <-heartbeatDone }()
	if err == nil && kind == "sync" && !syncOnly && !claimed.paused {
		_, err = s.control.db.ExecContext(ctx, `UPDATE console_sub_targets SET tool_use_state='interrupted' WHERE account_id=$1 AND tool_use_state IN ('queued','running')`, id)
		if err == nil {
			_, err = s.control.db.ExecContext(ctx, `UPDATE console_sub_targets SET compaction_state='interrupted' WHERE account_id=$1 AND compaction_state IN ('queued','running')`, id)
		}
	}
	pauseGaveUp := false
	if err == nil && kind == "sync" && !subCapabilityPhase(claimed.phase) {
		err = s.subRunSync(ctx, id, base, job, claimed.run, encrypted, syncOnly, claimed.paused)
		var pause *subSyncSuspension
		if errors.As(err, &pause) && ctx.Err() == nil {
			if time.Until(pause.latest().until) > 24*time.Hour {
				err = errors.New(pause.failure(true))
			} else {
				// Stop the heartbeat before releasing the lease, so it cannot
				// accidentally turn a paused job back into a leased one.
				cancel(nil)
				<-heartbeatDone
				saveCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
				n, saveErr := s.subPauseSyncJob(saveCtx, id, job, pause)
				done()
				if saveErr != nil {
					// The lease expiry path can resume the plan and any cooldown
					// already published by the model/key branch.
					log.Printf("event=site_detection_cooldown_save_failed class=%s", databaseErrorClass(saveErr))
					return
				}
				if n == 1 {
					log.Printf("event=site_detection_deferred account_id=%s phase=%s", id, pause.latest().phase)
					return
				}
				pauseGaveUp = true
				err = errors.New(pause.failure(false))
			}
		}
	}
	if err == nil && !syncOnly && ctx.Err() == nil && (kind == "check" || kind == "quality") {
		err = s.subPrepareNewAPIManualKeys(ctx, id, base, job, kind)
		if err == nil && kind == "check" {
			ctx, err = s.scopeSiteModelCheck(ctx, id, claimed.run)
		}
		if err == nil {
			err = s.subTestTargets(ctx, id, base, job, kind == "quality")
			pause := syncRatePause(err, "waiting_models")
			if kind == "check" && ctx.Err() == nil && pause != nil && !pause.until.After(time.Now().Add(24*time.Hour)) {
				cancel(nil)
				<-heartbeatDone
				saveCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
				n, saveErr := s.subPauseManualCheck(saveCtx, id, job, pause)
				done()
				if saveErr != nil {
					log.Printf("event=site_detection_cooldown_save_failed class=%s", databaseErrorClass(saveErr))
				} else if n == 1 {
					return
				}
				pauseGaveUp = true
				err = errors.New("模型请求持续限流，已停止本轮自动重试")
			}
		}
	} else if err == nil && ctx.Err() == nil && (kind == "compaction" || kind == "tool_use") {
		err = s.subPrepareNewAPIManualKeys(ctx, id, base, job, kind)
	}
	if err == nil && !syncOnly && ctx.Err() == nil {
		switch kind {
		case "sync":
			err = s.subQueueSyncCapabilities(ctx, id, job)
		case "check", "compaction", "tool_use":
			phase := kind
			if kind == "check" {
				phase = "capabilities"
			}
			_, err = s.subProbeWrite(ctx, `UPDATE console_sub_accounts SET sync_phase=$3
 WHERE id=$1 AND job_id=$2 AND state='running' AND lease_until>clock_timestamp()`, id, job, phase)
		}
		if err == nil && kind != "quality" {
			err = s.subRunCapabilities(ctx, id, base, job, kind, claimed.run)
		}
	}
	finishCtx, finishCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer finishCancel()
	if kind == "sync" && parent.Err() != nil {
		// All probe goroutines have joined. Release only this lease, leaving
		// never-started work in the plan for the next instance.
		<-heartbeatDone
		if err := s.subSuspendSync(finishCtx, id, job); err != nil {
			log.Printf("event=site_detection_handoff_failed class=%s", databaseErrorClass(err))
		} else {
			log.Print("event=site_detection_handoff")
		}
		return
	}
	if errors.Is(context.Cause(ctx), errSubLeaseLost) {
		// Do not finalize a job we no longer own. Expiry recovers its queue.
		return
	}
	state, message := "idle", ""
	if err != nil {
		state, message = "error", err.Error()
	}
	if ctx.Err() != nil && !pauseGaveUp {
		state, message = "interrupted", "任务中断，请手动重试；未自动重发检测请求"
	}
	// Fence all late completions against stop/re-login/new worker operations.
	_, err = s.subProbeWrite(finishCtx, `WITH finished AS (UPDATE console_sub_accounts SET state=$3,
 message=CASE WHEN $3<>'idle' THEN $4 WHEN job_kind='sync' AND sync_handoff_partial THEN
 concat_ws('；',NULLIF(message,''),'服务切换后已继续排队项目，可能已发出的请求未自动重发') ELSE message END,
 sync_run_id=CASE WHEN job_kind='check' THEN '' ELSE sync_run_id END,
 job_kind='',job_id='',lease_until=NULL,sync_lease_until=NULL,sync_phase='',sync_retry_at=NULL,sync_resume_at=NULL
 WHERE id=$1 AND job_id=$2 AND COALESCE(sync_lease_until,lease_until)>clock_timestamp() RETURNING id),
 targets AS (UPDATE console_sub_targets SET
 state=CASE WHEN state IN ('queued','running') THEN 'interrupted' ELSE state END,
 compaction_state=CASE WHEN NOT $5 AND compaction_state IN ('queued','running') THEN 'interrupted' ELSE compaction_state END,
 tool_use_state=CASE WHEN NOT $5 AND tool_use_state IN ('queued','running') THEN 'interrupted' ELSE tool_use_state END,
 message=CASE WHEN state NOT IN ('queued','running') THEN message
 WHEN $6='sync' AND sync_key_state='preparing' THEN '测试密钥未就绪，未发出检测请求' ELSE '任务未完成，请重试' END
 WHERE account_id IN (SELECT id FROM finished) AND
 (state IN ('queued','running') OR NOT $5 AND (compaction_state IN ('queued','running') OR tool_use_state IN ('queued','running')))
 RETURNING account_id,group_id,sync_key_state)
 UPDATE console_sub_models m SET state=CASE WHEN state IN ('queued','running') THEN 'interrupted' ELSE state END,
 pending_tiers='{}',running_tiers='{}',
 message=CASE WHEN state NOT IN ('queued','running') THEN message
 WHEN $6='sync' AND EXISTS(SELECT 1 FROM targets t WHERE t.account_id=m.account_id AND t.group_id=m.group_id AND t.sync_key_state='preparing')
 THEN '测试密钥未就绪，未发出检测请求' ELSE '任务未完成，请重试' END
 WHERE NOT $5 AND account_id IN (SELECT id FROM finished) AND
 (state IN ('queued','running') OR cardinality(pending_tiers)>0 OR cardinality(running_tiers)>0)`, id, job, state, message, syncOnly, kind)
	if err != nil {
		log.Printf("event=site_detection_finalize_failed class=%s", databaseErrorClass(err))
	}
}

func (s *Service) subPanel(ctx context.Context, id, base, job, encrypted string) (func(string, string, any, any, string) error, []subRemoteGroup, error) {
	var kind string
	if err := s.control.db.QueryRowContext(ctx, `SELECT provider_kind FROM console_sub_accounts WHERE id=$1 AND job_id=$2`, id, job).Scan(&kind); err != nil {
		return nil, nil, context.Canceled
	}
	if kind == "newapi" {
		return s.newAPIPanel(ctx, id, base, job)
	}
	authCtx, authCancel := context.WithTimeout(ctx, 15*time.Second)
	defer authCancel()
	unlock, lockErr := s.subLockAuth(authCtx, id)
	if lockErr != nil {
		return nil, nil, errors.New("账号会话正在更新，请稍后重试")
	}
	var email, encryptedPassword string
	if err := s.control.db.QueryRowContext(authCtx, `SELECT encrypted_auth,email,encrypted_login_password FROM console_sub_accounts WHERE id=$1 AND job_id=$2`, id, job).Scan(&encrypted, &email, &encryptedPassword); err != nil {
		unlock()
		return nil, nil, context.Canceled
	}
	plain, err := s.control.decrypt(encrypted)
	if err != nil {
		unlock()
		return nil, nil, errors.New("账号凭据无法解密，请重新登录")
	}
	var auth subAuth
	if json.Unmarshal([]byte(plain), &auth) != nil {
		unlock()
		return nil, nil, errors.New("账号凭据无效，请重新登录")
	}
	password := ""
	if encryptedPassword != "" {
		password, err = s.control.decrypt(encryptedPassword)
		if err != nil {
			unlock()
			return nil, nil, errors.New("自动登录凭据无法解密，请重新登录")
		}
	}
	// The lock protects the credential snapshot only. Remote requests, including
	// renewal after a 401, must run outside it so renewal can acquire the lock.
	unlock()
	renew := func() error {
		renewCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		unlock, e := s.subLockAuth(renewCtx, id)
		if e != nil {
			return errors.New("账号会话正在更新，请稍后重试")
		}
		defer unlock()
		var currentEncrypted, currentPassword string
		if e = s.control.db.QueryRowContext(renewCtx, `SELECT encrypted_auth,encrypted_login_password FROM console_sub_accounts WHERE id=$1 AND job_id=$2`, id, job).Scan(&currentEncrypted, &currentPassword); e != nil {
			return context.Canceled
		}
		if currentEncrypted != encrypted {
			// Another request renewed this account while this job was waiting.
			currentPlain, decodeErr := s.control.decrypt(currentEncrypted)
			if decodeErr != nil || json.Unmarshal([]byte(currentPlain), &auth) != nil {
				return errors.New("账号凭据无法解密，请重新登录")
			}
			encrypted = currentEncrypted
			if currentPassword != "" {
				password, _ = s.control.decrypt(currentPassword)
			}
			return nil
		}
		var next subAuth
		var lastErr error
		if auth.Refresh != "" {
			lastErr = subJSON(renewCtx, subHTTP, base, "POST", "/api/v1/auth/refresh", "", map[string]string{"refresh_token": auth.Refresh}, &next, "")
			if lastErr == nil && next.Access != "" {
				if next.Refresh == "" {
					next.Refresh = auth.Refresh
				}
				next.ExpiresAt = time.Now().Add(time.Duration(next.ExpiresIn) * time.Second).Unix()
			}
		}
		if lastErr != nil || next.Access == "" {
			if password == "" && currentPassword != "" {
				password, _ = s.control.decrypt(currentPassword)
			}
			if password == "" {
				return subMissingLoginPasswordError(lastErr)
			}
			next = subAuth{}
			lastErr = subJSON(renewCtx, subHTTP, base, "POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": password}, &next, "")
			if lastErr == nil && next.Requires2FA {
				return errors.New("站点需要二次验证，请手动完成登录")
			}
			if lastErr == nil && next.Access != "" {
				var profile struct {
					Email string `json:"email"`
				}
				lastErr = subJSON(renewCtx, subHTTP, base, "GET", "/api/v1/auth/me", next.Access, nil, &profile, "")
				if lastErr == nil && !strings.EqualFold(profile.Email, email) {
					lastErr = errors.New("自动登录账号身份不匹配")
				}
			}
			if lastErr != nil || next.Access == "" {
				if lastErr != nil {
					return lastErr
				}
				return errors.New("自动登录失败，请重新登录")
			}
			next.ExpiresAt = time.Now().Add(time.Duration(next.ExpiresIn) * time.Second).Unix()
		}
		auth = next
		raw, _ := json.Marshal(auth)
		encoded, e := s.control.encrypt(string(raw))
		if e != nil {
			return errors.New("凭据保存失败")
		}
		result, e := s.control.db.ExecContext(renewCtx, `UPDATE console_sub_accounts SET encrypted_auth=$3 WHERE id=$1 AND job_id=$2 AND encrypted_auth=$4`, id, job, encoded, encrypted)
		if e != nil {
			return errors.New("凭据保存失败")
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return context.Canceled
		}
		encrypted = encoded
		return nil
	}
	call := func(method, path string, body, out any, idem string) error {
		err := subJSON(ctx, subHTTP, base, method, path, auth.Access, body, out, idem)
		var remoteErr *subRemoteError
		if errors.As(err, &remoteErr) && remoteErr.Status == 401 && (method == "GET" || idem != "") {
			if renewErr := renew(); renewErr != nil {
				return renewErr
			}
			return subJSON(ctx, subHTTP, base, method, path, auth.Access, body, out, idem)
		}
		return err
	}
	var groups []subRemoteGroup
	err = call("GET", "/api/v1/groups/available", nil, &groups, "")
	if err != nil {
		return nil, nil, err
	}
	return call, groups, nil
}

func (s *Service) subSynchronize(ctx context.Context, id, base, job, encrypted string) error {
	plan := subPlan(ctx)
	var pending []subRemoteGroup
	if plan != nil && plan.initialized {
		var err error
		pending, err = s.subPendingKeyGroups(ctx, id, plan.run)
		if err != nil {
			return err
		}
		if len(pending) == 0 {
			return nil
		}
	}
	call, groups, err := s.subPanel(ctx, id, base, job, encrypted)
	if err != nil {
		return err
	}
	newAPI := s.isNewAPI(ctx, id)
	var userRates map[string]float64
	// New API's panel adapter synthesizes this from the same group response
	// we just read, so a second upstream group list adds no information.
	ratesKnown := newAPI || call("GET", "/api/v1/groups/rates", nil, &userRates, "") == nil
	if plan == nil || !plan.initialized {
		if err := s.subDiscoverSync(ctx, id, base, job, groups, call, newAPI); err != nil {
			return err
		}
	} else {
		available := make(map[int64]subRemoteGroup, len(groups))
		for _, group := range groups {
			available[group.ID] = group
		}
		groups = groups[:0]
		for _, planned := range pending {
			group, ok := available[planned.ID]
			if !ok {
				if err := s.subSyncKeyFailed(ctx, id, job, planned.ID, "上游分组已不可用，请重新同步"); err != nil {
					return err
				}
				continue
			}
			groups = append(groups, group)
		}
	}
	if newAPI {
		if plan == nil || !plan.initialized {
			run := ""
			if plan != nil {
				run = plan.run
			}
			pending, err = s.subPendingKeyGroups(ctx, id, run)
			if err != nil {
				return err
			}
			needed := make(map[int64]bool, len(pending))
			for _, group := range pending {
				needed[group.ID] = true
			}
			selected := groups[:0]
			for _, group := range groups {
				if needed[group.ID] {
					selected = append(selected, group)
				}
			}
			groups = selected
		}
		return s.subSyncNewAPIKeys(ctx, id, base, job, groups, userRates, ratesKnown, false)
	}
	// A rotated shared key has a provider-issued identity and no longer uses
	// the deterministic test key name. Never fall back to the historical listing.
	shared, err := s.rotatedProbeKeys(ctx, id, base)
	if err != nil {
		return err
	}
	keys := map[string]subRemoteKey{}
	progress := keyPageProgress{}
	for page := 1; ; page++ {
		var listing struct {
			Items []subRemoteKey `json:"items"`
			Total int            `json:"total"`
			Pages int            `json:"pages"`
		}
		path := "/api/v1/keys?search=" + url.QueryEscape("uni-console-check-"+id+"-") + "&page_size=100&page=" + strconv.Itoa(page)
		if e := call("GET", path, nil, &listing, ""); e != nil {
			return e
		}
		if e := progress.advance(listing.Items); e != nil {
			return e
		}
		for _, key := range listing.Items {
			keys[key.Name] = key
		}
		if len(listing.Items) == 0 || (listing.Pages == 0 && len(listing.Items) < 100) || (listing.Pages > 0 && page >= listing.Pages) {
			break
		}
	}
	failures := map[string]int{}
	for _, g := range groups {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		name := subKeyName(id, g.ID)
		key, found := keys[name]
		var storedID int64
		var storedEncrypted, storedKey string
		if _, rotated := shared[g.ID]; !rotated && found && key.Quota != nil && *key.Quota == 1 {
			if err := s.control.db.QueryRowContext(ctx, `SELECT remote_key_id,encrypted_key FROM console_sub_targets WHERE account_id=$1 AND group_id=$2`, id, g.ID).Scan(&storedID, &storedEncrypted); err != nil {
				return errors.New("测试 key 读取失败")
			}
			if storedEncrypted != "" {
				var err error
				storedKey, err = s.control.decrypt(storedEncrypted)
				if err != nil {
					return errors.New("测试 key 无法解密")
				}
			}
		}
		var e error
		if binding, ok := shared[g.ID]; ok {
			key, e = binding.read(call, g.ID)
		} else {
			key, e = subPrepareTestKey(call, id, g.ID, key, found, storedID, storedKey)
		}
		if e != nil {
			if plan != nil {
				if pause := syncRatePause(e, "waiting_keys"); pause != nil {
					return pause
				}
			}
			failures[subTestKeyFailureKind(e)]++
			if err := s.subSyncKeyFailed(ctx, id, job, g.ID, e.Error()); err != nil {
				return err
			}
			continue
		}
		billing := syncGroupBilling(g, userRates, ratesKnown)
		if !newAPI {
			billing = subKeyBilling(ctx, subHTTP, base, key.Key, billing)
		}
		if err := s.subSaveSyncKey(ctx, id, job, g.ID, key, billing, false); err != nil {
			return err
		}
	}
	return s.subFinishSyncKeys(ctx, id, job, failures)
}

func (s *Service) subDiscoverSync(ctx context.Context, id, base, job string, groups []subRemoteGroup, call subPanelCall, newAPI bool) error {
	var discoveredLimits any
	if subPlan(ctx) != nil && !newAPI {
		var limits subProbeLimits
		if call("GET", "/api/v1/auth/me", nil, &limits, "") == nil {
			discoveredLimits = mustJSON(map[string]any{"declared_rpm": positiveProbeLimit(limits.RPM), "declared_concurrency": positiveProbeLimit(limits.Concurrency)})
		}
	}
	groupModels := map[int64][]string{}
	if newAPI {
		for _, g := range groups {
			var remote string
			if err := s.control.db.QueryRowContext(ctx, `SELECT remote_key FROM console_site_groups WHERE account_id=$1 AND id=$2`, id, g.ID).Scan(&remote); err != nil {
				return err
			}
			var models []string
			if err := s.newAPICall(ctx, id, base, "GET", "/api/user/models?group="+url.QueryEscape(remote), nil, &models); err != nil {
				return err
			}
			for _, model := range models {
				if !validProbeModel(model) {
					return errors.New("站点模型名称无效")
				}
			}
			groupModels[g.ID] = models
		}
	}
	// Optional enrichment: many sites intentionally turn this endpoint off.
	var channels []siteChannel
	_ = call("GET", "/api/v1/channels/available", nil, &channels, "")
	if p := subPlan(ctx); p != nil && !newAPI {
		p.channels = channelDeclarations(channels)
	}
	labels := map[int64]string{}
	for _, c := range channels {
		for _, p := range c.Platforms {
			for _, g := range p.Groups {
				labels[g.ID] = c.Name
			}
		}
	}
	return s.subSaveDiscoveredSync(ctx, id, job, groups, labels, groupModels, newAPI, discoveredLimits)
}

// Retry only a rolled-back database statement, never the upstream probe.
func (s *Service) subProbeWrite(ctx context.Context, query string, args ...any) (int64, error) {
	for attempt := 0; ; attempt++ {
		res, err := s.control.db.ExecContext(ctx, query, args...)
		if err == nil {
			return res.RowsAffected()
		}
		if databaseErrorClass(err) != "database_transaction" || attempt >= 4 {
			return 0, err
		}
		if !waitStartup(ctx, time.Duration(attempt+1)*25*time.Millisecond) {
			return 0, ctx.Err()
		}
	}
}

func (s *Service) subClaimModel(ctx context.Context, id, job, model string, group int64) (int64, error) {
	return s.subProbeWrite(ctx, `UPDATE console_sub_models SET state='running',message='',
 sync_run_id=COALESCE((SELECT NULLIF(sync_run_id,'') FROM console_sub_accounts WHERE id=$1 AND job_kind='check'),sync_run_id)
 WHERE account_id=$1 AND group_id=$2 AND model=$3 AND state='queued'
 AND EXISTS(SELECT 1 FROM console_sub_accounts WHERE id=$1 AND job_id=$4
 AND (sync_lease_until IS NULL OR sync_lease_until>clock_timestamp()) FOR SHARE)`, id, group, model, job)
}

func (s *Service) subTestTargets(ctx context.Context, id, base, job string, qualityOnly bool) error {
	ctx = withProbeCurl(ctx, s.control, probeCurlScope{Account: id})
	run := ""
	if p := subPlan(ctx); p != nil {
		run = p.run
	}
	rows, err := s.control.db.QueryContext(ctx, `SELECT m.group_id,m.model,t.encrypted_key,t.remote_key_id,coalesce(pref.protocol,'auto')
 FROM console_sub_models m JOIN console_sub_targets t USING(account_id,group_id)
 JOIN console_sub_accounts account ON account.id=m.account_id
 LEFT JOIN console_site_model_preferences pref ON pref.owner=account.owner AND pref.model=m.model WHERE m.account_id=$1 AND t.active AND t.state<>'error' AND m.state='queued' AND t.encrypted_key<>'' AND (NOT $2 OR m.model=$3)
 AND ($4='' OR (m.sync_run_id=$4 AND t.sync_run_id=$4 AND t.sync_key_state='ready'))
 ORDER BY row_number() OVER (PARTITION BY m.group_id ORDER BY m.model),m.group_id`, id, qualityOnly, checkModel, run)
	if err != nil {
		return errors.New("测试 key 读取失败")
	}
	type target struct {
		id, keyID            int64
		model, key, protocol string
	}
	targets := []target{}
	for rows.Next() {
		var t target
		if err = rows.Scan(&t.id, &t.model, &t.key, &t.keyID, &t.protocol); err != nil {
			break
		}
		if subSyncIncludesModel(ctx, t.model) {
			targets = append(targets, t)
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return errors.New("测试 key 读取失败")
	}
	clients := map[int64]*http.Client{}
	workers := 0
	var initial siteProbeTuning
	for _, t := range targets {
		if clients[t.id] != nil {
			continue
		}
		client, e := s.siteProbeClient(ctx, subHTTP, id, t.id, job)
		if e != nil {
			return e
		}
		clients[t.id] = client
		// Transport admission applies the learned limit before any request.
		if workers == 0 {
			budget := client.Transport.(siteProbeTransport).budget
			workers = budget.concurrency
			initial, err = s.siteProbeInitialTuning(ctx, budget)
			if err != nil {
				return err
			}
		}
	}
	dispatch := newSiteProbeDispatch(len(targets), initial)
	jobs := make(chan target)
	// Release a primary worker after the probe, not after result writes and
	// fingerprint scheduling. Bound the write backlog so slow storage still
	// applies backpressure instead of accumulating results indefinitely.
	post := make(chan func(), workers)
	var writers sync.WaitGroup
	for range min(4, workers, len(targets)) {
		writers.Add(1)
		go func() {
			defer writers.Done()
			for save := range post {
				save()
			}
		}()
	}
	errs := make(chan error, len(targets)*4)
	pauseSending := make(chan struct{})
	var once sync.Once
	runTarget := func(t target) {
		if ctx.Err() != nil {
			return
		}
		n, e := s.subClaimModel(ctx, id, job, t.model, t.id)
		if e != nil {
			log.Printf("sub_sync_write_failed stage=claim_model class=%s", databaseErrorClass(e))
			errs <- errors.New("检测进度保存失败")
			return
		}
		if n != 1 {
			return
		}
		key, e := s.control.decrypt(t.key)
		if e != nil {
			errs <- errors.New("测试 key 无法解密")
			return
		}
		historyID := "sub:" + job + ":" + strconv.FormatInt(t.id, 10) + ":" + randomID()[:8]
		const probeBudget = 8 * time.Minute
		if t.model == checkModel {
			if e = s.control.beginQuality(ctx, historyID, qualityScope{Account: id, Group: t.id}, probeBudget+15*time.Second); e != nil {
				errs <- errors.New("检测历史保存失败")
				return
			}
		}
		observation := &siteProbeObservation{dispatch: dispatch, group: t.id, model: t.model}
		probeCtx, cancel := context.WithTimeout(context.WithValue(ctx, siteProbeObservationKey{}, observation), probeBudget)
		var result subResult
		if qualityOnly {
			result = subRunQualityProbe(probeCtx, clients[t.id], base, key)
		} else {
			result = runSiteModelProbe(probeCtx, clients[t.id], base, key, t.model, t.protocol)
		}
		cancel()
		if ctx.Err() == nil && !qualityOnly {
			clients[t.id].Transport.(siteProbeTransport).observe(observation, result.Availability)
		}
		result.Availability.Text = strings.ReplaceAll(result.Availability.Text, key, "[redacted]")
		result.Quality.Text = strings.ReplaceAll(result.Quality.Text, key, "[redacted]")
		blocked := siteBlockedProbe(result)
		if blocked != nil {
			if blocked.pause != nil {
				once.Do(func() { close(pauseSending) })
			}
			if e := s.recordSiteBlockedModel(ctx, id, job, t.id, t.keyID, t.model, historyID, result, blocked, run != "" || !qualityOnly); e != nil {
				errs <- e
			}
			return
		}
		post <- func() {
			if e = s.subQueueUsage(ctx, id, t.id, t.keyID, &result); e != nil {
				for _, probe := range []*subProbe{&result.Availability, &result.Quality} {
					if probe.ID != "" {
						probe.Usage = &subUsage{Status: "unavailable", Message: "账单核验任务保存失败"}
					}
				}
			}
			if t.model == checkModel {
				verdict := result.Verdict
				if result.Quality.Status == "skipped" {
					verdict = "skipped"
				}
				if ctx.Err() == context.Canceled && result.Quality.Status != "success" {
					verdict = "cancelled"
				}
				if e = s.control.finishQuality(historyID, verdict, result.Quality.Status == "success", result.CheckedAt, result); e != nil {
					errs <- errors.New("检测历史保存失败")
					return
				}
			}
			if ctx.Err() != nil {
				return
			}
			raw, _ := json.Marshal(result)
			pendingTiers := []string{}
			if !qualityOnly && subTierProbeSelected(ctx, t.id, t.model) &&
				result.Availability.Status == "success" && result.Availability.Protocol == "responses" {
				pendingTiers = append(pendingTiers, subSiteProbeTiers(t.model)...)
			}
			n, e = s.subProbeWrite(ctx, `UPDATE console_sub_models SET state='done',
 result=$4::jsonb || CASE WHEN jsonb_typeof(result->'service_tiers')='object' THEN jsonb_build_object('service_tiers',result->'service_tiers') ELSE '{}'::jsonb END,
 pending_tiers=$6::text[],
 running_tiers='{}',
 message='' WHERE account_id=$1 AND group_id=$2 AND model=$3 AND state='running' AND EXISTS(SELECT 1 FROM console_sub_accounts WHERE id=$1 AND job_id=$5 AND (sync_lease_until IS NULL OR sync_lease_until>clock_timestamp()) FOR SHARE)`, id, t.id, t.model, string(raw), job, pendingTiers)
			if e != nil {
				log.Printf("sub_sync_write_failed stage=save_result class=%s", databaseErrorClass(e))
				errs <- errors.New("检测结果保存失败")
				return
			}
			if p := subPlan(ctx); p != nil && n == 1 {
				p.modelAdvanced.Store(true)
			}
			if n != 1 {
				return
			}
			if !qualityOnly && fingerprintModel(t.model) && result.Availability.Status == "success" {
				// Enqueue only while this account job is still current. Stop
				// shares the account lock and also cancels fingerprint jobs.
				tx, e := s.control.db.BeginTx(ctx, nil)
				if e == nil {
					var current bool
					var owner string
					e = tx.QueryRowContext(ctx, `SELECT job_id=$2,owner FROM console_sub_accounts WHERE id=$1 FOR UPDATE`, id, job).Scan(&current, &owner)
					if e == nil && current {
						fp := fingerprintTarget{Account: id, Group: t.id, Model: t.model}
						if _, selected := siteModelCheckScope(ctx, t.id); selected {
							e = enqueueFingerprint(ctx, tx, fp)
						} else {
							e = enqueueAutomaticFingerprint(ctx, tx, fp, owner)
						}
					}
					if e == nil {
						e = tx.Commit()
					} else {
						_ = tx.Rollback()
					}
				}
				if e != nil {
					errs <- errors.New("模型指纹入队失败，请单独重新检测")
				}
			}
			// Preserve the legacy Astra projection for older clients during rollout.
			if t.model == checkModel {
				_, e = s.subProbeWrite(ctx, `UPDATE console_sub_targets SET result=$3 WHERE account_id=$1 AND group_id=$2 AND EXISTS(SELECT 1 FROM console_sub_accounts WHERE id=$1 AND job_id=$4)`, id, t.id, string(raw), job)
				if e != nil {
					log.Printf("sub_sync_write_failed stage=save_result class=%s", databaseErrorClass(e))
					errs <- errors.New("检测结果保存失败")
				}
			}
		}
	}
	var wg sync.WaitGroup
	for range min(workers, len(targets)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range jobs {
				runTarget(t)
				dispatch.finish()
			}
		}()
	}
send:
	for _, t := range targets {
		if !dispatch.start(ctx) {
			break
		}
		dispatch.take()
		select {
		case jobs <- t:
		case <-ctx.Done():
			dispatch.finish()
			break send
		case <-pauseSending:
			dispatch.finish()
			break send
		}
	}
	close(jobs)
	wg.Wait()
	close(post)
	writers.Wait()
	close(errs)
	var pause *subSyncPause
	for e := range errs {
		if next := syncRatePause(e, "waiting_models"); next != nil {
			if pause == nil {
				copy := *next
				pause = &copy
			} else {
				if pause.until.Before(next.until) {
					pause.until = next.until
				}
				pause.local = pause.local && next.local
			}
		} else if e != nil {
			return e
		}
	}
	if pause != nil {
		return pause
	}
	_, err = s.control.db.ExecContext(ctx, `UPDATE console_sub_targets t SET state='done',message='' WHERE account_id=$1 AND state<>'error' AND active AND ($3='' OR (t.sync_run_id=$3 AND t.sync_key_state='ready')) AND NOT EXISTS(SELECT 1 FROM console_sub_models m WHERE m.account_id=t.account_id AND m.group_id=t.group_id AND m.state IN ('queued','running') AND ($3='' OR m.sync_run_id=$3)) AND EXISTS(SELECT 1 FROM console_sub_accounts WHERE id=$1 AND job_id=$2)`, id, job, run)
	if err != nil {
		return errors.New("分组状态保存失败")
	}
	return ctx.Err()
}
