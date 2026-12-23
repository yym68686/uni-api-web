package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const compactionUltrafastOnly = "compaction_ultrafast_only"
const ultrafastOnly = "ultrafast_only"
const ultrafastOnlyImportPath = "/v1/sub2api/channels/ultrafast-only"
const ultrafastOnlySupportsFast = "ultrafast_only_supports_fast"
const acceleratedOnlyImportPath = "/v1/sub2api/channels/accelerated-only"

type subImportInput struct {
	Provider                string            `json:"provider,omitempty"`
	Protocols               map[string]string `json:"protocols,omitempty"`
	AllowUnverifiedModels   bool              `json:"allow_unverified_models,omitempty"`
	Positions               map[string]int    `json:"positions,omitempty"`
	ModelMappings           map[string]string `json:"model_mappings,omitempty"`
	CompactionEnabled       *bool             `json:"compaction_enabled,omitempty"`
	CompactionUltrafastOnly bool              `json:"compaction_ultrafast_only,omitempty"`
	UltrafastOnly           bool              `json:"ultrafast_only,omitempty"`
	ServiceTierEnabled      map[string]bool   `json:"service_tier_enabled,omitempty"`
	ServiceTierSiteChoices  map[string]bool   `json:"service_tier_site_choices,omitempty"`
	Action                  string            `json:"action"`
	AccountID               string            `json:"account_id"`
	GroupID                 int64             `json:"group_id"`
	SourceID                string            `json:"source_id"`
	KeyID                   string            `json:"api_key_id"`
	Revision                string            `json:"revision"`
	Models                  []string          `json:"models"`
	Position                int               `json:"position"`
}

func subProviderName(account string, group int64, key string) string {
	return "sub2api-" + tokenHash(account + ":" + strconv.FormatInt(group, 10) + ":" + key)[:24]
}
func subRawKey(source, key string) (string, error) {
	if parts := strings.SplitN(key, "::", 2); len(parts) == 2 {
		if parts[0] != source {
			return "", errors.New("API key 不属于所选来源")
		}
		key = parts[1]
	}
	if !strings.HasPrefix(key, "key-") || len(key) != 68 {
		return "", errors.New("请选择有效 API key")
	}
	return key, nil
}
func subGateway(ctx context.Context, src controlSource, method, path string, body any) (map[string]any, int, error) {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, src.Base+path, bytes.NewReader(raw))
	if err != nil {
		return nil, 502, errors.New("来源地址无效")
	}
	req.Header.Set("Authorization", "Bearer "+src.Key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	trace := newManagementGatewayReadTrace(ctx, method, path)
	defer trace.finish()
	resp, err := sourceHTTP.Do(req)
	if err != nil {
		trace.headers(0)
		failure := &sourceTransportError{message: "无法确认来源结果，请刷新后核对，勿重复提交", cause: err}
		managementSourceTransportFailure(ctx, method, path, failure)
		return nil, 502, failure
	}
	trace.headers(resp.StatusCode)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		switch resp.StatusCode {
		case 404:
			return nil, 404, errors.New("来源尚不支持临时添加渠道，请更新 uni-api")
		case 409:
			return nil, 409, errors.New("渠道顺序已变化或来源已重启，请刷新弹窗后重试")
		case 401, 403:
			return nil, 403, errors.New("来源密钥无管理权限")
		case 400:
			// Gateway diagnostics are allowlisted; never echo an upstream body
			// that might contain credentials or provider configuration.
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			var problem struct {
				Error struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			_ = json.Unmarshal(raw, &problem)
			switch problem.Error.Message {
			case "Retained API key no longer exists", "Retained key unavailable", "Selected API key does not exist":
				return nil, 400, errors.New("所选 API Key 已不存在或来源需要更新，请刷新弹窗后核对。")
			case "Invalid retained configuration", "Too many temporary scopes", "Too many temporary channels":
				return nil, 400, errors.New("来源拒绝配置快照，可能已达到路由规则或临时渠道数量上限；未提交本来源修改，请核对配置容量")
			case "Retained rule references an unavailable channel":
				return nil, 400, errors.New("来源路由引用的渠道或模型已变化；未提交本来源修改，请重新核对")
			case "Group contains an invalid or unavailable channel or model":
				return nil, 400, errors.New("路由分组仍引用无效渠道或模型；配置未更改，请核对分组成员")
			case "Edit the routing group before editing its channels here":
				return nil, 400, errors.New("该渠道属于路由分组，当前网关不支持直接删除；请更新 uni-api 后重试")
			case "Model protocol requires a standard HTTP API-key provider and base path":
				return nil, 400, errors.New("此渠道不支持所选上游端点。请选择一个可用端点，或沿用渠道默认端点。配置未更改")
			case "Invalid Gemini upstream model path":
				return nil, 400, errors.New("该上游模型名称不能用于 Gemini 原生端点。配置未更改")
			}
			return nil, 400, errors.New("所选 key、模型或位置已失效，请刷新弹窗后重试")
		}
		return nil, 502, errors.New("来源未完成添加，请刷新后核对")
	}
	raw, err = readConfiguration(resp.Body)
	trace.read(len(raw))
	var data map[string]any
	if err != nil {
		return nil, 502, errors.New("来源返回无效状态，请刷新核对")
	}
	err = json.Unmarshal(raw, &data)
	trace.decoded(err == nil)
	if err != nil {
		return nil, 502, errors.New("来源返回无效状态，请刷新核对")
	}
	return data, 200, nil
}
func (s *Service) subChannelOptions(w http.ResponseWriter, r *http.Request) {
	src, err := s.control.source(r.Context(), r.URL.Query().Get("source_id"))
	if err != nil {
		http.Error(w, "请选择 uni-api 来源", 404)
		return
	}
	// The destination selector needs only opaque caller IDs and masked labels.
	// Never make it wait for channel-controls or a key's model catalog; those
	// live reads still fence every subsequent route edit with a revision.
	if r.URL.Query().Get("keys_only") == "true" {
		keys, status, err := s.channelImportKeys(r.Context(), src)
		if err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		writeJSON(w, 200, keys)
		return
	}
	data, status, err := subChannelOptionsData(managementTraceContext(r.Context()), src, r.URL.Query())
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

// Import owns the account job lease while it reconciles/creates a business key.
// Report that prerequisite separately from upstream group availability, without
// contacting the site or changing the running sync/check task.
type subImportAccountState struct {
	State     string `json:"state"`
	JobKind   string `json:"job_kind"`
	CanImport bool   `json:"can_import"`
	Message   string `json:"message,omitempty"`
}

func (s *Service) subReadImportAccountState(ctx context.Context, account, owner string) (subImportAccountState, error) {
	var state subImportAccountState
	err := s.control.db.QueryRowContext(ctx, `SELECT state,job_kind FROM console_sub_accounts WHERE id=$1 AND owner=$2`, account, owner).Scan(&state.State, &state.JobKind)
	if err != nil {
		return state, err
	}
	state.CanImport = state.State != "running" && state.State != "queued"
	if !state.CanImport {
		task := map[string]string{"sync": "同步检测", "check": "模型检测", "quality": "降智检测", "compaction": "压缩检测", "tool_use": "工具调用检测", "import": "添加渠道"}[state.JobKind]
		if task == "" {
			task = "处理任务"
		}
		state.Message = "账号正在" + task + "，完成后可添加渠道。当前选择会保留。"
	}
	return state, nil
}

func subImportAccountError(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "账号不存在或无权访问", http.StatusNotFound)
	} else {
		http.Error(w, "暂时无法读取账号状态，请稍后重试", http.StatusServiceUnavailable)
	}
}

func (s *Service) subImportAccountStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, _ := s.controlUser(r)
	endRead := managementReadSpan(managementTraceContext(r.Context()), "import_account_status_read")
	state, err := s.subReadImportAccountState(r.Context(), r.PathValue("id"), owner)
	endRead()
	if err != nil {
		subImportAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

type siteRoutingAccount struct {
	id, job, name, base, auth, providerKind string
	synced                                  int64
}

func (s *Service) claimSiteRoutingAccount(ctx context.Context, owner, id string, lease time.Duration) (siteRoutingAccount, error) {
	a := siteRoutingAccount{id: id, job: randomID()}
	err := s.control.db.QueryRowContext(ctx, `UPDATE console_sub_accounts SET state='running',job_id=$3,job_kind='import',lease_until=now()+$4*interval '1 second',message='' WHERE id=$1 AND owner=$2 AND state NOT IN ('running','queued') RETURNING name,base,encrypted_auth,synced_at,provider_kind`, id, owner, a.job, int64(lease.Seconds())).Scan(&a.name, &a.base, &a.auth, &a.synced, &a.providerKind)
	return a, err
}

func (s *Service) releaseSiteRoutingAccount(a siteRoutingAccount) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = s.control.db.ExecContext(ctx, `UPDATE console_sub_accounts SET state='idle',job_id='',job_kind='',lease_until=NULL WHERE id=$1 AND job_id=$2`, a.id, a.job)
}

type siteRoutingGroup struct {
	active                 bool
	storedKey              string
	storedTestKey          string
	testKey, storedRouteID int64
}

func (s *Service) readSiteRoutingGroup(ctx context.Context, account string, group int64) (siteRoutingGroup, error) {
	var g siteRoutingGroup
	err := s.control.db.QueryRowContext(ctx, `SELECT active,encrypted_routing_key,encrypted_key,remote_key_id,routing_key_id FROM console_sub_targets WHERE account_id=$1 AND group_id=$2`, account, group).Scan(&g.active, &g.storedKey, &g.storedTestKey, &g.testKey, &g.storedRouteID)
	return g, err
}

func (s *Service) subImportChannel(w http.ResponseWriter, r *http.Request) {
	var in subImportInput
	if !decodeConfiguration(w, r, &in) {
		return
	}
	// Dedicated endpoints keep an older analytics replica from silently
	// accepting an import without its requested routing restrictions.
	requiresFastSupport := r.URL.Path == acceleratedOnlyImportPath
	if requiresFastSupport || r.URL.Path == ultrafastOnlyImportPath {
		in.UltrafastOnly = true
	} else if in.UltrafastOnly {
		http.Error(w, "Ultrafast 专用渠道必须通过专用入口提交", http.StatusBadRequest)
		return
	}
	if r.URL.Path == "/v1/sub2api/channels/ultrafast-compaction" {
		in.CompactionUltrafastOnly = true
	} else if in.CompactionUltrafastOnly && !in.UltrafastOnly {
		http.Error(w, "仅 Ultrafast 压缩必须通过专用入口提交", http.StatusBadRequest)
		return
	}
	if in.CompactionUltrafastOnly && in.CompactionEnabled != nil && !*in.CompactionEnabled {
		http.Error(w, "排除压缩与仅 Ultrafast 压缩不能同时开启", http.StatusBadRequest)
		return
	}
	owner, _ := s.controlUser(r)
	publicModels, modelErr := importPublicModels(in.Models, in.ModelMappings)
	if modelErr != nil || !validTierChoices(in.ServiceTierEnabled) || !validTierChoices(in.ServiceTierSiteChoices) ||
		validateModelPositions(publicModels, in.Positions) != nil || in.Position < 1 || len(in.Revision) > 256 {
		http.Error(w, "请选择模型和有效位置", 400)
		return
	}
	for tier := range in.ServiceTierSiteChoices {
		if _, duplicate := in.ServiceTierEnabled[tier]; duplicate {
			http.Error(w, "档位设置重复", 400)
			return
		}
	}
	seen := map[string]bool{}
	for _, model := range importUpstreamModels(in.Models, in.ModelMappings) {
		if !validProbeModel(model) || seen[model] {
			http.Error(w, "模型无效或重复", 400)
			return
		}
		seen[model] = true
	}
	key, err := subRawKey(in.SourceID, in.KeyID)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	ctx, cancel := controlWriteContext(w, r, 45*time.Second)
	defer cancel()
	accountState, err := s.subReadImportAccountState(ctx, in.AccountID, owner)
	if err != nil {
		subImportAccountError(w, err)
		return
	}
	if !accountState.CanImport {
		http.Error(w, accountState.Message, http.StatusConflict)
		return
	}
	src, err := s.control.source(ctx, in.SourceID)
	if err != nil {
		http.Error(w, "来源不存在", 404)
		return
	}
	unlock := s.waitControlHTTP(w, ctx, src.ID, "添加")
	if unlock == nil {
		return
	}
	defer unlock()
	state, err := s.reconcileControls(ctx, src)
	status := 409
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	if state["temporary_channel_import"] != true {
		http.Error(w, "该来源尚不支持临时添加渠道", 400)
		return
	}
	if state["revision"] != in.Revision {
		http.Error(w, "渠道顺序已变化，请刷新弹窗后重试", 409)
		return
	}
	if state["temporary_channel_restore"] != true || state["channel_settings"] != true {
		http.Error(w, "来源不支持按协议原子添加，请更新 uni-api", 400)
		return
	}
	if state["automatic_engine"] != true {
		http.Error(w, "来源尚不支持按地址自动识别引擎，请更新 uni-api", 400)
		return
	}
	if in.CompactionUltrafastOnly && state[compactionUltrafastOnly] != true {
		http.Error(w, "来源尚不支持仅 Ultrafast 压缩，请更新 uni-api", http.StatusConflict)
		return
	}
	// Validate live destination membership before creating a site credential.
	// The internal directory ignores serving status and model permissions.
	if err := verifyImportDestination(ctx, src, key); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	allowsFast := false
	if in.UltrafastOnly {
		capabilities := subGatewayImportCapabilities(ctx, src)
		if requiresFastSupport && !capabilities.alsoAllowsFast {
			http.Error(w, "无法确认来源支持 Ultrafast/Fast 请求规则，请刷新或更新 uni-api", http.StatusConflict)
			return
		}
		if !capabilities.ultrafastOnly {
			http.Error(w, "无法确认来源支持 Ultrafast 专用渠道，请刷新或更新 uni-api", http.StatusConflict)
			return
		}
		allowsFast = capabilities.alsoAllowsFast
	}
	// Claim account to serialize refresh-token rotation, key creation and stop.
	account, err := s.claimSiteRoutingAccount(ctx, owner, in.AccountID, 90*time.Second)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			subImportAccountError(w, err)
			return
		}
		// A job can start between the preflight read and this atomic claim.
		current, readErr := s.subReadImportAccountState(ctx, in.AccountID, owner)
		if readErr != nil {
			subImportAccountError(w, readErr)
			return
		}
		message := current.Message
		if message == "" {
			message = "账号任务状态已变化，请重试。当前选择会保留。"
		}
		http.Error(w, message, http.StatusConflict)
		return
	}
	defer s.releaseSiteRoutingAccount(account)
	group, err := s.readSiteRoutingGroup(ctx, in.AccountID, in.GroupID)
	if err != nil || !group.active {
		http.Error(w, "分组不可用，请同步后重试", 400)
		return
	}
	for _, model := range importUpstreamModels(in.Models, in.ModelMappings) {
		var success bool
		err = s.control.db.QueryRowContext(ctx, siteModelAvailableSQL, in.AccountID, in.GroupID, model).Scan(&success)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "模型检测结果暂时无法读取，请稍后重试", 503)
			return
		}
		if !success {
			http.Error(w, "所选模型需要该分组已有的可用检测结果", 400)
			return
		}
	}
	protocols, protocolErr := s.importProtocols(ctx, in.AccountID, in.GroupID, importUpstreamModels(in.Models, in.ModelMappings), in.Protocols)
	if protocolErr != nil {
		http.Error(w, protocolErr.Error(), 400)
		return
	}
	in.Protocols = protocols
	ultrafastEnabled := in.ServiceTierEnabled["ultrafast"] || in.ServiceTierSiteChoices["ultrafast"]
	fastEnabled := allowsFast && (in.ServiceTierEnabled["fast"] || in.ServiceTierSiteChoices["fast"])
	if in.UltrafastOnly && !ultrafastEnabled && !fastEnabled {
		for _, protocol := range protocols {
			if protocol == "responses" {
				message := "Ultrafast 专用渠道需要开启已验证的 Ultrafast 档位"
				if allowsFast {
					message = "请至少开启一个已验证的 Ultrafast 或 Fast 档位"
				}
				http.Error(w, message, http.StatusConflict)
				return
			}
		}
	}
	upstreamKey, credentialStatus, err := s.prepareSiteRoutingKey(ctx, src, account, in.GroupID, group, protocols)
	if err != nil {
		var remote *subRemoteError
		var pending *newAPIRouteKeyPending
		var recovery *newAPIReclaimError
		if errors.As(err, &recovery) {
			writeJSON(w, http.StatusConflict, map[string]string{"code": "site_route_key_pending", "message": recovery.Error()})
			return
		}
		if errors.Is(err, errNewAPIGroupKeyCapacity) || (errors.As(err, &remote) && remote.tokenLimitReached) {
			writeJSON(w, http.StatusConflict, map[string]string{
				"code": "site_token_capacity", "message": errNewAPIGroupKeyCapacity.Error(),
			})
			return
		}
		if errors.As(err, &pending) {
			writeJSON(w, http.StatusConflict, map[string]string{"code": "site_route_key_pending", "message": pending.Error()})
			return
		}
		http.Error(w, err.Error(), credentialStatus)
		return
	}
	provider := subProviderName(in.AccountID, in.GroupID, key)
	applied, restoredSnapshot, status, err := s.subImportCompactionChannelSnapshot(ctx, src, state, in, key, provider, account.base, upstreamKey)
	if applied != nil {
		// The restore may have succeeded even if its tier readback failed.
		// Persist the live import and tell the user to check it, not to retry.
		if e := s.saveLiveControlsSnapshot(ctx, src, applied, restoredSnapshot); e != nil {
			retentionFailure(w, e)
			return
		}
	}
	if err != nil {
		if applied != nil {
			writeJSON(w, status, map[string]string{"code": "channel_applied_incomplete", "message": err.Error()})
			return
		}
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, 200, map[string]any{"provider": provider, "models": publicModels, "position": in.Position, "message": fmt.Sprintf("已临时添加至第 %d 位", in.Position)})
}

var errMessagesDispatchDisabled = errors.New("站点分组已禁用 Messages，请移除该协议的模型或重新检测后再接入")

// Carry the current site policy with the credential across all import paths.
// A Responses channel can also receive downstream Messages unless excluded.
type siteRoutingKey struct {
	secret           string
	messagesDisabled bool
}

func (k siteRoutingKey) document(base string) map[string]any {
	doc := map[string]any{"base_url": base, "api": []string{k.secret}}
	if k.messagesDisabled {
		doc["exclude_endpoints"] = []string{"/v1/messages"}
	}
	return doc
}

func (s *Service) prepareSiteRoutingKey(ctx context.Context, src controlSource, a siteRoutingAccount, group int64, g siteRoutingGroup, protocols map[string]string) (siteRoutingKey, int, error) {
	account, job, base, providerKind := a.id, a.job, a.base, a.providerKind
	call, groups, err := s.subPanel(context.WithValue(ctx, newAPIImportSourceContext{}, src.ID), account, base, job, a.auth)
	if err != nil {
		return siteRoutingKey{}, 400, err
	}
	access, err := readSubGroupAccess(groups, group, g.testKey, func(path string, out any) error { return call("GET", path, nil, out, "") })
	if err != nil {
		return siteRoutingKey{}, 502, err
	}
	if !access.Available {
		if err := s.saveSubGroupAccess(ctx, account, group, job, a.synced, access); err != nil {
			return siteRoutingKey{}, 503, errors.New("无法保存最新分组状态，请稍后重新检查")
		}
		return siteRoutingKey{}, 409, errors.New(access.Message)
	}
	if access.messagesDisabled {
		for _, protocol := range protocols {
			if protocol == "messages" {
				return siteRoutingKey{}, http.StatusConflict, errMessagesDispatchDisabled
			}
		}
	}
	routeName := subRouteKeyName(account, group)
	var routeKey subRemoteKey
	ensureRouteKey := func() error {
		return call("POST", "/api/v1/keys", map[string]any{"name": routeName, "group_id": group}, &routeKey, "route-"+account+"-"+strconv.FormatInt(group, 10))
	}
	if providerKind == "newapi" {
		err = ensureRouteKey()
	} else if g.storedKey != "" {
		// Read the dedicated upstream record, so revoked/disabled keys cannot be silently imported.
		err = call("GET", "/api/v1/keys/"+strconv.FormatInt(g.storedRouteID, 10), nil, &routeKey, "")
	} else {
		progress := keyPageProgress{}
		for page := 1; ; page++ {
			var listing struct {
				Items []subRemoteKey `json:"items"`
				Pages int            `json:"pages"`
			}
			err = call("GET", "/api/v1/keys?search="+url.QueryEscape(routeName)+"&page_size=100&page="+strconv.Itoa(page), nil, &listing, "")
			if err != nil {
				break
			}
			if err = progress.advance(listing.Items); err != nil {
				break
			}
			for _, k := range listing.Items {
				if k.Name == routeName && k.GroupID == group {
					routeKey = k
					break
				}
			}
			if routeKey.ID > 0 || len(listing.Items) == 0 || (listing.Pages == 0 && len(listing.Items) < 100) || (listing.Pages > 0 && page >= listing.Pages) {
				break
			}
		}
		if err == nil && routeKey.ID == 0 {
			err = ensureRouteKey()
		}
	}
	if err != nil {
		return siteRoutingKey{}, 400, err
	}
	shared := providerKind == "newapi"
	verified := false
	if routeKey.ID > 0 && routeKey.ID == g.storedRouteID && routeKey.Key != "" {
		err = s.control.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_upstream_history
        WHERE account_id=$1 AND group_id=$2 AND site=$3 AND remote_key_id=$4 AND key_hash=$5)`, account, group, base, routeKey.ID, tokenHash(routeKey.Key)).Scan(&verified)
		if err != nil {
			return siteRoutingKey{}, 503, errors.New("无法核对当前业务 Key 的版本")
		}
	}
	if routeKey.Key == "" || routeKey.GroupID != group ||
		(!verified && routeKey.Name != routeName && !(shared && routeKey.Name == subKeyName(account, group))) || subTestKeyStateError(routeKey) != nil {
		return siteRoutingKey{}, 400, errors.New("分组 Key 无法使用，请核对站点状态后重试")
	}
	previous := g.storedKey
	if shared && g.storedTestKey != "" {
		previous = g.storedTestKey
	}
	encrypted, err := s.control.reuseSiteCredential(previous, routeKey.Key)
	if err != nil {
		return siteRoutingKey{}, 503, errors.New("业务 key 保存失败")
	}
	result, err := s.control.db.ExecContext(ctx, `UPDATE console_sub_targets SET encrypted_routing_key=$3,routing_key_id=$4,
 encrypted_key=CASE WHEN $6 THEN $3 ELSE encrypted_key END,remote_key_id=CASE WHEN $6 THEN $4 ELSE remote_key_id END,
 sync_key_state=CASE WHEN $6 THEN 'ready' ELSE sync_key_state END,
 state=CASE WHEN $6 AND state='error' AND sync_key_state='error' THEN 'done' ELSE state END,
 message=CASE WHEN $6 AND state='error' AND sync_key_state='error' THEN '' ELSE message END
 WHERE account_id=$1 AND group_id=$2 AND EXISTS(SELECT 1 FROM console_sub_accounts WHERE id=$1 AND job_id=$5)`, account, group, encrypted, routeKey.ID, job, shared)
	if err != nil {
		return siteRoutingKey{}, 503, errors.New("业务 key 保存失败")
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return siteRoutingKey{}, 409, errors.New("操作已停止，请刷新核对")
	}
	return siteRoutingKey{secret: routeKey.Key, messagesDisabled: access.messagesDisabled}, http.StatusOK, nil
}

func (c *controlStore) reuseSiteCredential(previous, key string) (string, error) {
	if previous != "" {
		if plaintext, err := c.decrypt(previous); err == nil && plaintext == key {
			return previous, nil
		}
	}
	return c.encrypt(key)
}

func int64Param(v string) int64 { n, _ := strconv.ParseInt(v, 10, 64); return n }

// The existing atomic snapshot API installs the new channel, request-type
// policy and priority together. The caller holds the source lock; both
// export and final apply must match the same revision.
func (s *Service) subImportCompactionChannel(ctx context.Context, src controlSource, state map[string]any, in subImportInput, key, provider, base, upstreamKey string) (map[string]any, int, error) {
	applied, _, status, err := s.subImportCompactionChannelSnapshot(ctx, src, state, in, key, provider, base, siteRoutingKey{secret: upstreamKey})
	return applied, status, err
}

func (s *Service) subImportCompactionChannelSnapshot(ctx context.Context, src controlSource, state map[string]any, in subImportInput, key, provider, base string, routingKey siteRoutingKey) (map[string]any, retainedSnapshot, int, error) {
	upstreamKey := routingKey.secret
	if state["automatic_engine"] != true {
		return nil, retainedSnapshot{}, 400, errors.New("来源尚不支持按地址自动识别引擎，请更新 uni-api")
	}
	if in.CompactionUltrafastOnly && state[compactionUltrafastOnly] != true {
		return nil, retainedSnapshot{}, http.StatusConflict, errors.New("来源尚不支持仅 Ultrafast 压缩，请更新 uni-api")
	}
	public, err := importPublicModels(in.Models, in.ModelMappings)
	if err != nil {
		return nil, retainedSnapshot{}, 400, err
	}
	snapshot, code, err := s.readImportSnapshot(ctx, src, state, in.Revision, true)
	if err != nil {
		return nil, retainedSnapshot{}, code, err
	}
	for _, p := range snapshot.Channels {
		if p.Provider == provider {
			return nil, retainedSnapshot{}, 409, errors.New("渠道已存在，请使用编辑")
		}
	}
	excluded := []string{}
	if in.CompactionEnabled != nil && !*in.CompactionEnabled {
		excluded = append(excluded, "compaction")
	}
	protocols, err := s.importProtocols(ctx, in.AccountID, in.GroupID, importUpstreamModels(in.Models, in.ModelMappings), in.Protocols)
	if err != nil {
		return nil, retainedSnapshot{}, 400, err
	}
	parts, err := partitionChannelModels(publicChannelModels(in.Models, in.ModelMappings), protocols)
	if err != nil {
		return nil, retainedSnapshot{}, 400, err
	}
	document := routingKey.document(base)
	document["provider"], document["exclude_request_types"] = provider, excluded
	preferences := map[string]any{}
	if in.CompactionUltrafastOnly {
		preferences[compactionUltrafastOnly] = true
	}
	if in.UltrafastOnly {
		preferences[ultrafastOnly] = true
	}
	if len(preferences) > 0 {
		document["preferences"] = preferences
	}
	appliedTiers := map[string]bool{}
	var tierProvider string
	for index, part := range parts {
		name := provider
		if index > 0 {
			name = protocolProvider(provider, part.Protocol)
		}
		channel, err := protocolChannel(retainedChannel{KeyID: key, Key: upstreamKey, Models: public}, document, name, part)
		if err != nil {
			return nil, retainedSnapshot{}, 400, err
		}
		for _, existing := range snapshot.Channels {
			if existing.Provider == name {
				return nil, retainedSnapshot{}, 409, errors.New("渠道已存在，请使用编辑")
			}
		}
		snapshot, code, err = s.prepareImportSnapshot(ctx, src, snapshot, channel, in.Position, protocolPositions(channel.Models, in.Positions))
		if err != nil {
			return nil, retainedSnapshot{}, code, err
		}
		if err = publishManagedImports(&snapshot, channel.KeyID, channel.Models); err != nil {
			return nil, retainedSnapshot{}, 409, err
		}
		if part.Protocol == "responses" {
			tierProvider = name
			// These are opt-outs at the gateway. Omitting an unchecked tier
			// would silently leave it on after import, even without evidence.
			set := map[string]any{
				"/preferences/service_tier_disabled/fast":      true,
				"/preferences/service_tier_disabled/ultrafast": true,
			}
			if in.ServiceTierEnabled["fast"] || in.ServiceTierEnabled["ultrafast"] {
				plan, err := s.planServiceTierImport(ctx, src, name, channel.Base, upstreamKey, part.Models)
				if err != nil {
					return nil, retainedSnapshot{}, 409, errors.New("档位检测证据无法确认，请刷新后重试")
				}
				for path, value := range importTierSettings(plan, in) {
					set[path] = value
				}
				for tier, count := range plan.counts {
					if in.ServiceTierEnabled[tier] && count > 0 {
						appliedTiers[tier] = true
					}
				}
			}
			if in.ServiceTierSiteChoices["fast"] || in.ServiceTierSiteChoices["ultrafast"] {
				shared, err := s.planGroupTierImport(ctx, src, name, channel.Base, upstreamKey, part.Models, in)
				if err != nil {
					return nil, retainedSnapshot{}, 409, errors.New("站点档位检测结果无法确认，请刷新后重试")
				}
				for path, value := range shared.set {
					set[path] = value
				}
				for tier, count := range shared.counts {
					if count > 0 {
						set["/preferences/service_tier_disabled/"+tier] = false
						appliedTiers[tier] = true
					}
				}
			}
			if snapshot.Settings == nil {
				snapshot.Settings = map[string]json.RawMessage{}
			}
			snapshot.Settings[name] = json.RawMessage(mustJSON(map[string]any{"set": set}))
		}
	}
	for tier, enabled := range in.ServiceTierEnabled {
		if enabled && !appliedTiers[tier] {
			return nil, retainedSnapshot{}, 409, errors.New("所选档位的验证已失效，请刷新后重试")
		}
	}
	for tier, enabled := range in.ServiceTierSiteChoices {
		if enabled && !appliedTiers[tier] {
			return nil, retainedSnapshot{}, 409, errors.New("所选档位的站点检测结果已失效，请刷新后重试")
		}
	}
	admin := src
	if src.ConfigKey != "" {
		admin.Key = src.ConfigKey
	}
	applied, code, err := subGateway(ctx, admin, "POST", "/v1/channel-controls/restore", map[string]any{"revision": in.Revision, "snapshot": snapshot})
	if err != nil {
		return nil, retainedSnapshot{}, code, err
	}
	if appliedTiers["fast"] || appliedTiers["ultrafast"] {
		// Verify after the gateway activates the restored configuration (and
		// after its managed-config round trip). A stored patch is not proof
		// the receipt still qualifies against the effective provider.
		readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := verifyImportedTiers(readCtx, src, tierProvider, in); err != nil {
			return applied, snapshot, http.StatusBadGateway, err
		}
	}
	return applied, snapshot, code, nil
}

func (s *Service) importSnapshot(ctx context.Context, src controlSource, state map[string]any, revision string) (retainedSnapshot, int, error) {
	return s.readImportSnapshot(ctx, src, state, revision, false)
}

func (s *Service) readImportSnapshot(ctx context.Context, src controlSource, state map[string]any, revision string, includeRouting bool) (retainedSnapshot, int, error) {
	if state["temporary_channel_restore"] != true || state["channel_settings"] != true {
		return retainedSnapshot{}, 400, errors.New("来源尚不支持带请求规则的渠道添加，请更新 uni-api")
	}
	admin := src
	if src.ConfigKey != "" {
		admin.Key = src.ConfigKey
	}
	exported, code, err := s.settingsGateway(ctx, admin, "GET", "/v1/channel-settings/export", nil)
	if err != nil {
		return retainedSnapshot{}, code, err
	}
	if exported["revision"] != revision {
		return retainedSnapshot{}, 409, errors.New("渠道配置已变化，请刷新后重试")
	}
	var live retainedLive
	var definitions map[string]json.RawMessage
	snapshot := retainedSnapshot{Version: 2, Channels: []retainedChannel{}}
	if decodeMap(state, &live) != nil || decodeMap(exported["temporary_definitions"], &definitions) != nil || definitions == nil || decodeMap(exported["channel_settings"], &snapshot.Settings) != nil || snapshot.Settings == nil {
		return retainedSnapshot{}, 502, errors.New("来源配置快照无效")
	}
	snapshot.Rules = append([]retainedRule{}, live.Rules...)
	if includeRouting && live.RoutingDigest != "" {
		routing := exported["routing"]
		if routing == nil || tokenHash(canonicalSettings(routing)) != live.RoutingDigest {
			return retainedSnapshot{}, 409, errors.New("路由分组版本已变化，请刷新后重试")
		}
		snapshot.Routing, err = json.Marshal(routing)
		if err != nil {
			return retainedSnapshot{}, 502, errors.New("来源路由分组数据无效")
		}
	}
	// Legacy temporary channels without advanced settings are intentionally
	// absent from the gateway's definition export. Reuse only a retained snapshot
	// proven to describe this exact live revision and source credential.
	var retained map[string]retainedChannel
	for _, p := range live.Channels {
		raw, ok := definitions[p.Provider]
		if !ok {
			if retained == nil {
				record, e := s.control.retainedRecord(ctx, src.ID)
				if e != nil || record.Revision != revision || record.Target != controlTarget(src) {
					return retainedSnapshot{}, 409, errors.New("请先启用并同步保留临时配置，再添加带请求规则的渠道")
				}
				saved, e := s.control.retainedSnapshot(record)
				if e != nil {
					return retainedSnapshot{}, 503, errors.New("已保存的渠道配置暂不可用")
				}
				retained = map[string]retainedChannel{}
				for _, c := range saved.Channels {
					retained[c.Provider] = c
				}
			}
			c, exists := retained[p.Provider]
			if !exists || c.KeyID != p.KeyID || c.Key == "" {
				return retainedSnapshot{}, 502, errors.New("来源未提供完整渠道定义，未添加")
			}
			c.Models = p.Models
			snapshot.Channels = append(snapshot.Channels, c)
			continue
		}
		var doc struct {
			Base string `json:"base_url"`
			API  any    `json:"api"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			return retainedSnapshot{}, 502, errors.New("来源渠道定义无效")
		}
		keys := providerKeys(doc.API)
		secret := "__full_definition__"
		if len(keys) > 0 {
			secret = keys[0]
		}
		snapshot.Channels = append(snapshot.Channels, retainedChannel{Provider: p.Provider, KeyID: p.KeyID, Base: doc.Base, Key: secret, Models: p.Models, Definition: raw})
	}
	return snapshot, 200, nil
}

func (s *Service) applyImportSnapshot(ctx context.Context, src controlSource, snapshot retainedSnapshot, revision string, channel retainedChannel, position int, positions map[string]int, suppress ...string) (map[string]any, int, error) {
	applied, _, code, err := s.applyImportSnapshotReturning(ctx, src, snapshot, revision, channel, position, positions, suppress...)
	return applied, code, err
}

func (s *Service) applyImportSnapshotReturning(ctx context.Context, src controlSource, snapshot retainedSnapshot, revision string, channel retainedChannel, position int, positions map[string]int, suppress ...string) (map[string]any, retainedSnapshot, int, error) {
	added := slices.Clone(channel.Models)
	for _, prior := range snapshot.Channels {
		if prior.Provider == channel.Provider && prior.KeyID == channel.KeyID {
			added = addedModels(channel.Models, prior.Models)
			break
		}
	}
	next, code, err := s.prepareImportSnapshot(ctx, src, snapshot, channel, position, positions, suppress...)
	if err != nil {
		return nil, retainedSnapshot{}, code, err
	}
	if err = publishManagedImports(&next, channel.KeyID, added); err != nil {
		return nil, retainedSnapshot{}, 409, err
	}
	admin := src
	if src.ConfigKey != "" {
		admin.Key = src.ConfigKey
	}
	applied, code, err := subGateway(ctx, admin, "POST", "/v1/channel-controls/restore", map[string]any{"revision": revision, "snapshot": next})
	return applied, next, code, err
}

func (s *Service) prepareImportSnapshot(ctx context.Context, src controlSource, snapshot retainedSnapshot, channel retainedChannel, position int, positions map[string]int, suppress ...string) (retainedSnapshot, int, error) {
	if err := validateModelPositions(channel.Models, positions); err != nil {
		return snapshot, 400, err
	}
	replaced := snapshotExcluded(snapshot.Rules, snapshot.Channels, channel.KeyID)
	for _, provider := range suppress {
		if provider != "" {
			replaced[provider] = true
		}
	}
	// Prune only models no longer offered by this copy. Keep disabled policies
	// and broader ordering scopes for models that remain in service.
	kept := map[string]bool{}
	for _, model := range channel.Models {
		kept[model] = true
	}
	if err := replaceRoutingGroupMembers(&snapshot, channel.Provider, func(names []string, model string) []string {
		if !kept[model] {
			return withoutProvider(names, channel.Provider)
		}
		return names
	}); err != nil {
		return snapshot, 409, err
	}
	groups, err := readAssignedRouteOrders(snapshot)
	if err != nil {
		return snapshot, 409, err
	}
	for i := range snapshot.Rules {
		r := &snapshot.Rules[i]
		if r.Model != "" && !kept[r.Model] {
			r.Order = withoutProvider(r.Order, channel.Provider)
			r.Disabled = withoutProvider(r.Disabled, channel.Provider)
		}
	}
	next := snapshot.Channels[:0]
	for _, old := range snapshot.Channels {
		if old.Provider != channel.Provider {
			next = append(next, old)
		}
	}
	snapshot.Channels = next
	delete(snapshot.Settings, channel.Provider)
	catalog, code, err := fetchInternalModelChannels(ctx, src, channel.KeyID)
	if err != nil {
		return snapshot, code, err
	}
	var channels []struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
	}
	if decodeMap(catalog["data"], &channels) != nil {
		return snapshot, 502, errors.New("渠道顺序无效")
	}
	owned := map[string]bool{}
	for _, installed := range snapshot.Channels {
		if installed.KeyID == channel.KeyID {
			owned[installed.Provider] = true
		}
	}
	for _, model := range channel.Models {
		modelPosition := position
		if p, ok := positions[model]; ok {
			modelPosition = p
		}
		order := []string{}
		seen := map[string]bool{}
		for _, c := range channels {
			if c.Model == model && c.Provider != channel.Provider && !replaced[c.Provider] && !seen[c.Provider] {
				order = append(order, c.Provider)
				seen[c.Provider] = true
			}
		}
		_, assigned, groupErr := groups.group(channel.KeyID, model)
		if groupErr != nil {
			return snapshot, 409, groupErr
		}
		if modelPosition < 1 || modelPosition > max(len(order)+1, len(assigned.Channels)+1) {
			return snapshot, 400, errors.New("添加位置已失效，请刷新后重试")
		}
		origin := ""
		for _, provider := range suppress {
			if provider != channel.Provider && slices.Contains(assigned.Channels, provider) {
				origin = provider
				break
			}
		}
		if handled, e := groups.apply(channel.KeyID, model, []routeMove{{Provider: channel.Provider, Model: model, Position: modelPosition}}, map[string]string{channel.Provider: origin}); e != nil {
			return snapshot, 409, e
		} else if handled {
			clearLegacyRouteOrder(&snapshot, channel.KeyID, model)
			continue
		}
		if owner := groups.importedOwner(channel.KeyID, model); owner != "" {
			if owner != channel.KeyID {
				continue
			}
			order = slices.DeleteFunc(order, func(provider string) bool { return !owned[provider] })
			modelPosition = min(modelPosition, len(order)+1)
		}
		order = append(order, "")
		copy(order[modelPosition:], order[modelPosition-1:])
		order[modelPosition-1] = channel.Provider
		setLegacyRouteOrder(&snapshot, channel.KeyID, model, order)
	}
	groups.save(&snapshot)
	snapshot.Channels = append(snapshot.Channels, channel)
	if len(snapshot.Rules) > 128 {
		// Single-channel saves need the same scope-budget handling as batch
		// edits. Validate equivalent ordering against the resulting catalog,
		// including newly added models and excluding removed/suppressed rows.
		rows := []batchCatalogRow{}
		for _, row := range channels {
			if row.Provider != channel.Provider && !replaced[row.Provider] {
				rows = append(rows, batchCatalogRow{Provider: row.Provider, Model: row.Model})
			}
		}
		moves := []routeMove{}
		for _, model := range channel.Models {
			rows = append(rows, batchCatalogRow{Provider: channel.Provider, Model: model})
			moves = append(moves, routeMove{Provider: channel.Provider, Model: model})
		}
		compactBatchRouteRules(&snapshot, map[string][]batchCatalogRow{channel.KeyID: rows}, map[string][]routeMove{channel.KeyID: moves})
	}
	return snapshot, 200, nil
}
