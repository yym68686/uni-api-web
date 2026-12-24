package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const routeGroupsPath = "/v1/route-groups"

type routeGroupMutation struct {
	Revision          string                       `json:"revision"`
	Operation         string                       `json:"operation_id"`
	Action            string                       `json:"action"`
	ID                string                       `json:"id,omitempty"`
	Name              string                       `json:"name,omitempty"`
	Model             string                       `json:"model,omitempty"`
	Channels          *[]string                    `json:"channels,omitempty"`
	Disabled          *[]string                    `json:"disabled,omitempty"`
	Enabled           *bool                        `json:"enabled,omitempty"`
	TokenVerification *routeGroupTokenVerification `json:"token_verification,omitempty"`
	Group             json.RawMessage              `json:"group,omitempty"`
	GroupModel        string                       `json:"group_model,omitempty"`
	Definition        json.RawMessage              `json:"definition,omitempty"`
	Channel           string                       `json:"channel_id,omitempty"`
	Account           string                       `json:"account_id,omitempty"`
	SiteGroup         int64                        `json:"site_group_id,omitempty"`
	Upstream          string                       `json:"upstream_model,omitempty"`
	// Older clients supplied a calling key. Accept the field during rollout,
	// but only the selected group and site evidence determine the mutation.
	CallingKey string `json:"calling_key_id,omitempty"`
}

type routeGroupTokenVerification struct {
	Enabled bool    `json:"enabled"`
	APIKey  *string `json:"api_key,omitempty"`
}

type targetRouteGroup struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Model    string   `json:"model"`
	Channels []string `json:"channels"`
	Disabled []string `json:"disabled"`
	Legacy   string   `json:"legacy_key_id"`
}

// Gateway GET never includes token material. Project the top-level contract
// again here so the private restore/export document cannot reach the browser.
func publicRouting(raw map[string]any, writable, created bool) map[string]any {
	public := map[string]any{"writable": writable}
	if raw["cross_model_groups"] == true {
		public["cross_model_groups"] = true
	}
	for _, key := range []string{"revision", "last_operation", "keys", "groups", "providers"} {
		public[key] = raw[key]
	}
	if created {
		if value, ok := raw["created"].(map[string]any); ok {
			public["created"] = map[string]any{"id": value["id"], "secret": value["secret"]}
		}
	}
	return public
}

func routingResponseError(w http.ResponseWriter, status int) {
	message := "路由配置读取失败，请稍后核对。"
	switch status {
	case 404, 405:
		status, message = 404, "此来源尚不支持路由分组，请先更新 uni-api。"
	case 401, 403:
		message = "来源管理凭据没有路由配置权限。"
	case 400:
		message = "路由修改未应用。请核对模型、渠道、分组引用及受保护的 Key。"
	case 409:
		message = "在线配置版本已变化。请重新读取并检查影响范围后再提交。"
	}
	http.Error(w, message, status)
}

func (s *Service) callingKeySecret(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.controlSession(r) {
		http.Error(w, "请重新登录", http.StatusUnauthorized)
		return
	}
	id := r.URL.Query().Get("key_id")
	if len(id) != len("key-")+2*sha256.Size || !strings.HasPrefix(id, "key-") || strings.ContainsFunc(id[4:], func(c rune) bool {
		return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f')
	}) {
		http.Error(w, "无效的 API Key 标识。", http.StatusBadRequest)
		return
	}
	admin, err := s.settingsSource(r)
	if err != nil {
		http.Error(w, "来源管理凭据不可用。", http.StatusForbidden)
		return
	}
	path := routeGroupsPath + "/key-secret?" + url.Values{"key_id": {id}}.Encode()
	value, status, err := s.settingsGateway(r.Context(), admin, http.MethodGet, path, nil)
	if err != nil {
		switch status {
		case http.StatusNotFound, http.StatusMethodNotAllowed:
			http.Error(w, "此 Key 不存在，或此来源尚未更新到支持复制的版本。", http.StatusNotFound)
		case http.StatusUnauthorized, http.StatusForbidden:
			http.Error(w, "来源管理凭据没有读取 Key 的权限。", http.StatusForbidden)
		default:
			http.Error(w, "无法读取此 Key，请稍后重试。", http.StatusBadGateway)
		}
		return
	}
	secret, ok := value["secret"].(string)
	if value["id"] != id || !ok || secret == "" || fmt.Sprintf("key-%x", sha256.Sum256([]byte(secret))) != id {
		http.Error(w, "来源返回的 Key 与所选行不符。", http.StatusBadGateway)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"secret": secret})
}

func (s *Service) routeGroups(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.controlSession(r) {
		http.Error(w, "请重新登录", http.StatusUnauthorized)
		return
	}
	original, err := s.control.source(r.Context(), r.PathValue("id"))
	if err != nil {
		http.Error(w, "来源不存在", http.StatusNotFound)
		return
	}
	admin, err := s.settingsSource(r)
	if err != nil {
		http.Error(w, "来源管理凭据不可用", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	var input routeGroupMutation
	if r.Method == http.MethodPost {
		if !decodeConfiguration(w, r, &input) {
			return
		}
		if input.Operation == "" || len(input.Operation) > 128 || len(input.Revision) > 512 || input.Action == "" {
			http.Error(w, "无效的路由操作", http.StatusBadRequest)
			return
		}
		writeCtx, cancel := controlWriteContext(w, r, 45*time.Second)
		defer cancel()
		ctx = writeCtx
		unlock := s.waitControlHTTP(w, ctx, original.ID, "修改路由分组")
		if unlock == nil {
			return
		}
		defer unlock()
	}
	managed, err := s.control.managedState(ctx, s.control.db, original.ID, false)
	if err != nil {
		http.Error(w, "配置持久化状态不可用", http.StatusServiceUnavailable)
		return
	}
	record, err := s.control.retainedRecord(ctx, original.ID)
	if err != nil {
		http.Error(w, "配置持久化状态不可用", http.StatusServiceUnavailable)
		return
	}
	writable := managed.Published != 0 || record.Enabled
	if r.Method == http.MethodGet {
		raw, status, err := s.settingsGateway(ctx, admin, http.MethodGet, routeGroupsPath, nil)
		if err != nil {
			routingResponseError(w, status)
			return
		}
		writeJSON(w, 200, publicRouting(raw, writable && (managed.Published != 0 || raw["startup_restore"] == true), false))
		return
	}
	if !writable {
		http.Error(w, "请先为此来源启用「保留临时配置」或「完整配置托管」。", http.StatusConflict)
		return
	}
	type routeCurrentRes struct {
		data   map[string]any
		status int
		err    error
	}
	var currentCh chan routeCurrentRes
	if managed.Published == 0 {
		currentCh = make(chan routeCurrentRes, 1)
		go func() {
			data, status, err := s.settingsGateway(ctx, admin, http.MethodGet, routeGroupsPath, nil)
			currentCh <- routeCurrentRes{data, status, err}
		}()
	}
	state, err := s.reconcileControls(ctx, original)
	if currentCh != nil {
		res := <-currentCh
		if res.err != nil {
			routingResponseError(w, res.status)
			return
		}
		if res.data["startup_restore"] != true {
			http.Error(w, "该来源尚未配置启动恢复，修改无法安全保留。", http.StatusConflict)
			return
		}
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"code": "routing_unconfirmed", "message": "无法确认运行时和持久配置一致，请先核对来源状态。"})
		return
	}
	if input.Action == "reconcile" {
		raw, status, err := s.settingsGateway(ctx, admin, http.MethodGet, routeGroupsPath, nil)
		if err != nil {
			routingResponseError(w, status)
			return
		}
		if raw["last_operation"] != input.Operation || raw["revision"] != state["revision"] {
			writeJSON(w, 409, map[string]string{"code": "routing_unconfirmed", "message": "未找到可确认的操作回执。请核对当前 Key 和路由；不要重复创建。"})
			return
		}
		writeJSON(w, 200, publicRouting(raw, writable, false))
		return
	}
	if state["revision"] != input.Revision {
		routingResponseError(w, 409)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/site-channel") {
		if input.Action != "site_channel" {
			http.Error(w, "无效的站点接入操作", 400)
			return
		}
		if err := s.siteRouteGroupMutation(w, r.WithContext(ctx), original, admin, &input); err != nil {
			return
		}
	} else if input.Action == "custom_channel" {
		if !customChannelID.MatchString(input.Channel) {
			http.Error(w, "无效的自定义渠道", http.StatusBadRequest)
			return
		}
		if !s.customRouteGroupMutation(w, r.WithContext(ctx), admin, &input) {
			return
		}
	} else if input.Action == "site_channel" {
		http.Error(w, "请选择站点接入入口", 400)
		return
	}
	raw, status, err := s.settingsGateway(ctx, admin, http.MethodPost, routeGroupsPath, input)
	if err != nil {
		if status >= 500 {
			writeJSON(w, 503, map[string]string{"code": "routing_unconfirmed", "message": "提交结果待确认，请核对原操作。不要重复提交。"})
		} else {
			routingResponseError(w, status)
		}
		return
	}
	live, _, liveErr := s.settingsGateway(ctx, admin, http.MethodGet, "/v1/channel-controls", nil)
	if liveErr != nil || live["revision"] != raw["revision"] || s.saveLiveControls(ctx, original, live) != nil {
		result := publicRouting(raw, writable, input.Action == "create_key")
		result["persistence_pending"] = true
		writeJSON(w, 200, result)
		return
	}
	_, _ = s.control.db.ExecContext(ctx, `DELETE FROM console_channel_management_snapshots WHERE source_id=$1`, original.ID)
	writeJSON(w, 200, publicRouting(raw, writable, input.Action == "create_key"))
}

// Resolve only a previously verified site model, then reuse the site's business
// credential. The provider identity is independent of the destination group and
// caller Key. Attaching an already-created provider does not rotate credentials.
func (s *Service) siteRouteGroupMutation(w http.ResponseWriter, r *http.Request, source, admin controlSource, in *routeGroupMutation) error {
	fail := func(status int, message string) error {
		http.Error(w, message, status)
		return errors.New(message)
	}
	ctx := r.Context()
	if in.Account == "" || in.SiteGroup <= 0 || !validProbeModel(in.Upstream) || in.ID == "" || in.Model == "" {
		return fail(400, "请选择有效的站点、已验证模型和路由分组。")
	}
	owner, _ := s.controlUser(r)
	view, status, err := s.settingsGateway(ctx, admin, http.MethodGet, routeGroupsPath, nil)
	if err != nil {
		routingResponseError(w, status)
		return err
	}
	if view["revision"] != in.Revision {
		return fail(409, "路由分组已变化，请刷新。")
	}
	var groups []targetRouteGroup
	if decodeMap(view["groups"], &groups) != nil {
		return fail(502, "来源未返回有效的路由分组。")
	}
	index := slices.IndexFunc(groups, func(group targetRouteGroup) bool { return group.ID == in.ID && group.Model == in.Model })
	if index < 0 {
		return fail(400, "所选模型与路由分组不匹配。")
	}
	group := groups[index]
	account, err := s.claimSiteRoutingAccount(ctx, owner, in.Account, 90*time.Second)
	if err != nil {
		subImportAccountError(w, err)
		return err
	}
	defer s.releaseSiteRoutingAccount(account)
	site, err := s.readSiteRoutingGroup(ctx, in.Account, in.SiteGroup)
	if err != nil || !site.active {
		return fail(400, "站点分组不可用，请先同步。")
	}
	var available bool
	err = s.control.db.QueryRowContext(ctx, siteModelAvailableSQL, in.Account, in.SiteGroup, in.Upstream).Scan(&available)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fail(503, "模型检测结果暂时无法读取。")
	}
	if !available {
		return fail(400, "该模型尚未在此站点分组完成可用性验证。")
	}
	protocols, err := s.importProtocols(ctx, in.Account, in.SiteGroup, []string{in.Upstream}, nil)
	if err != nil {
		return fail(400, "该模型没有可用的上游协议，请重新检测。")
	}
	parts, err := partitionChannelModels(map[string]string{in.Model: in.Upstream}, protocols)
	if err != nil || len(parts) != 1 {
		return fail(400, "无法为模型确定上游协议。")
	}
	provider := "site-route-" + tokenHash(in.Account + "\n" + strconv.FormatInt(in.SiteGroup, 10) + "\n" + in.Model + "\n" + in.Upstream + "\n" + parts[0].Protocol)[:24]
	if slices.Contains(group.Channels, provider) {
		return fail(409, "此渠道已在所选分组。")
	}
	if providers, ok := view["providers"].(map[string]any); ok && providers[provider] != nil {
		channels := append(group.Channels, provider)
		disabled := append([]string{}, group.Disabled...)
		in.Action, in.Name, in.Channels, in.Disabled = "save_group", group.Name, &channels, &disabled
	} else {
		key, status, err := s.prepareSiteRoutingKey(ctx, source, account, in.SiteGroup, site, protocols)
		if errors.Is(err, errMessagesDispatchDisabled) {
			return fail(status, err.Error())
		}
		if err != nil {
			return fail(status, "站点业务 Key 尚未确认，请核对站点登录及密钥状态。")
		}
		document := key.document(account.base)
		document["preferences"] = map[string]any{"service_tier_disabled": map[string]bool{"fast": true, "ultrafast": true}}
		definition, err := protocolChannel(retainedChannel{}, document, provider, parts[0])
		if err != nil {
			return fail(400, "站点渠道定义无效。")
		}
		in.Action, in.Definition = "create_channel", definition.Definition
	}
	in.Account, in.SiteGroup, in.Upstream, in.CallingKey = "", 0, "", ""
	return nil
}
