package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

const directSource = "__direct__"
const customChannelsPath = "/v1/channel-management/custom"

var customChannelID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var customChannelName = regexp.MustCompile("^[\\p{L}\\p{N}_.-]+$")

type customChannel struct {
	Multiplier float64           `json:"multiplier"`
	Rules      map[string]bool   `json:"rules,omitempty"`
	Revision   string            `json:"revision"`
	Scope      string            `json:"probe_fingerprint"`
	Engine     string            `json:"engine"`
	Mappings   map[string]string `json:"model_mappings,omitempty"`

	ID            string                        `json:"id"`
	Name          string                        `json:"name"`
	Models        []string                      `json:"models"`
	Checks        map[string]customChannelCheck `json:"checks"`
	RouteGroups   int                           `json:"route_groups,omitempty"`
	RoutesUnknown bool                          `json:"routes_unknown,omitempty"`
}

type customChannelCheck struct {
	Status    string `json:"status"`
	Verdict   string `json:"verdict,omitempty"`
	Message   string `json:"message,omitempty"`
	Duration  int64  `json:"duration_ms"`
	CheckedAt int64  `json:"checked_at"`
}

func customProvider(id string) string {
	return "console-channel-" + id
}

// Return mappings in the same direction as the gateway catalog.
func customChannelModels(def map[string]any) (map[string]string, error) {
	entries, ok := def["model"].([]any)
	if !ok || len(entries) == 0 {
		return nil, errors.New("请至少添加一个模型。")
	}
	models := map[string]string{}
	add := func(upstream, public string) bool {
		if !validProbeModel(upstream) || !validProbeModel(public) || (models[public] != "" && models[public] != upstream) {
			return false
		}
		models[public] = upstream
		return true
	}
	for _, entry := range entries {
		switch value := entry.(type) {
		case string:
			if add(value, value) {
				continue
			}
		case map[string]any:
			valid := len(value) > 0
			for upstream, display := range value {
				public, _ := display.(string)
				valid = add(upstream, public) && valid
			}
			if valid {
				continue
			}
		}
		return nil, errors.New("模型名称或映射无效。每个对外模型只能对应一个上游模型。")
	}
	return models, nil
}

func (s *Service) listCustomChannels(w http.ResponseWriter, r *http.Request) {
	owner, err := s.controlUser(r)
	if err != nil {
		http.Error(w, "请重新登录", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	channels, err := s.control.readCustomChannelsFrom(r.Context(), s.control.db, owner)
	if err != nil {
		http.Error(w, "读取自定义渠道失败", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": channels})
}

func (s *controlStore) readCustomChannelsFrom(ctx context.Context, db controlQueryDB, owner string) ([]customChannel, error) {
	rows, err := db.QueryContext(ctx, `SELECT id,name,models,checks,revision,probe_identity,encrypted_definition,multiplier FROM console_custom_channels WHERE owner=$1 ORDER BY created_at,id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	channels := []customChannel{}
	for rows.Next() {
		var c customChannel
		var models, checks []byte
		var identity, encrypted string
		if err = rows.Scan(&c.ID, &c.Name, &models, &checks, &c.Revision, &identity, &encrypted, &c.Multiplier); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(models, &c.Models); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(checks, &c.Checks); err != nil {
			return nil, err
		}
		c.Scope = tokenHash(identity)
		if doc, err := s.directDefinition(encrypted); err == nil {
			c.Rules = directRules(doc)
			c.Mappings, _ = customChannelModels(doc)
			c.Engine, _ = doc["engine"].(string)
			if c.Engine == "" || c.Engine == "auto" {
				address, _ := doc["base_url"].(string)
				protocol, _ := customProbeEndpoint(address, c.Engine)
				c.Engine = map[string]string{"chat": "gpt", "messages": "claude", "responses": "codex", "gemini": "gemini", systemOneProtocol: "typesafe"}[protocol]
			}
		}
		channels = append(channels, c)
	}
	return channels, rows.Err()
}

func (s *Service) saveCustomChannel(w http.ResponseWriter, r *http.Request) {
	owner, err := s.controlUser(r)
	if err != nil {
		http.Error(w, "请重新登录", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("channel")
	if !customChannelID.MatchString(id) {
		http.Error(w, "无效的渠道标识", http.StatusBadRequest)
		return
	}
	var payload map[string]any
	if !decodeConfiguration(w, r, &payload) {
		return
	}
	// Older clients PUT the gateway definition directly. New clients keep
	// console metadata outside it, like the existing PATCH envelope.
	def := payload
	var multiplier *float64
	if r.Method == "PATCH" || payload["provider"] == nil {
		def, _ = payload["definition"].(map[string]any)
		if raw, provided := payload["multiplier"]; provided {
			n, ok := raw.(float64)
			if !ok || subValidCost(&n) == nil {
				http.Error(w, "倍率必须是大于或等于 0 的数字", http.StatusBadRequest)
				return
			}
			multiplier = &n
		}
	}
	var revision string
	var old map[string]any
	if r.Method == "PATCH" {
		revision, _ = payload["revision"].(string)
		rules, _ := payload["rules"].(map[string]any)
		if revision == "" || def == nil {
			http.Error(w, "缺少渠道配置或版本", 400)
			return
		}
		var ok bool
		old, ok = s.readCustomChannel(w, r, owner, id)
		if !ok {
			return
		}
		for k, v := range def {
			if !publicChannelField(k) && v == maskedChannelField {
				if old[k] == nil || (old["base_url"] != def["base_url"] && k != "preferences") {
					http.Error(w, "更换地址后请重新填写渠道凭据", 400)
					return
				}
				def[k] = old[k]
			}
		}
		if len(rules) > 0 {
			// Masked preferences share nested maps with the original.
			var clone map[string]any
			_ = json.Unmarshal([]byte(mustJSON(def)), &clone)
			if err := setDirectRules(clone, rules, false); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			def = clone
		}
	}
	if api, _ := def["api"].(string); api == maskedChannelField || slices.Contains(providerKeys(def["api"]), maskedChannelField) {
		http.Error(w, "请保留原密钥占位符或填写完整的新密钥列表", 400)
		return
	}
	name, _ := def["provider"].(string)
	if len(name) > 100 || !customChannelName.MatchString(name) {
		http.Error(w, "渠道名称需为 1–100 字节，可使用文字、数字、点、下划线或连字符。", http.StatusBadRequest)
		return
	}
	address, _ := def["base_url"].(string)
	base, err := url.Parse(address)
	if err != nil || base.Hostname() == "" || (base.Scheme != "http" && base.Scheme != "https") || base.User != nil || base.Fragment != "" {
		http.Error(w, "请输入完整的上游 HTTP(S) 地址，地址不能包含用户名、密码或片段。", http.StatusBadRequest)
		return
	}
	models, err := customChannelModels(def)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	names := make([]string, 0, len(models))
	for name := range models {
		names = append(names, name)
	}
	slices.Sort(names)
	raw, err := json.Marshal(def)
	if err != nil {
		http.Error(w, "渠道配置无效", http.StatusBadRequest)
		return
	}
	encrypted, err := s.control.encrypt(string(raw))
	if err != nil {
		http.Error(w, "无法保存自定义渠道", http.StatusServiceUnavailable)
		return
	}
	ctx := r.Context()
	if old != nil {
		changed := directIdentityChanged(old, def)
		// A repeat after an uncertain acknowledgement is a no-op only for
		// the identical canonical definition.
		var rate float64
		e := s.control.db.QueryRowContext(ctx, `UPDATE console_custom_channels SET
        name=$3,models=$4,encrypted_definition=$5,revision=gen_random_uuid()::text,multiplier=COALESCE($8,multiplier),
        probe_identity=CASE WHEN $7 THEN gen_random_uuid()::text ELSE probe_identity END,
        checks=CASE WHEN $7 THEN '{}'::jsonb ELSE checks END WHERE owner=$1 AND id=$2 AND revision=$6 RETURNING multiplier`,
			owner, id, name, mustJSON(names), encrypted, revision, changed, multiplier).Scan(&rate)
		if errors.Is(e, sql.ErrNoRows) {
			previous, savedRate, readErr := s.customChannelDefinition(r, owner, id)
			if readErr != nil || !bytes.Equal(previous, raw) || multiplier != nil && savedRate != *multiplier {
				http.Error(w, "渠道已更新，请关闭后重新打开", 409)
				return
			}
			rate = savedRate
		} else if e != nil {
			http.Error(w, "保存未确认，请核对渠道名称和版本后重试", 503)
			return
		}
		writeJSON(w, 200, customChannel{ID: id, Name: name, Models: names, Multiplier: rate})
		return
	}
	rate := 1.0
	if multiplier != nil {
		rate = *multiplier
	}
	result, err := s.control.db.ExecContext(ctx, `INSERT INTO console_custom_channels(owner,id,name,models,encrypted_definition,multiplier)
		VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, owner, id, name, mustJSON(names), encrypted, rate)
	if err != nil {
		http.Error(w, "暂时无法确认保存结果，请核对原操作", http.StatusServiceUnavailable)
		return
	}
	if n, _ := result.RowsAffected(); n == 0 {
		previous, savedRate, err := s.customChannelDefinition(r, owner, id)
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "已有同名渠道。", http.StatusConflict)
			return
		}
		if err != nil {
			http.Error(w, "暂时无法确认保存结果，请核对原操作", http.StatusServiceUnavailable)
			return
		}
		if !bytes.Equal(previous, raw) || rate != savedRate {
			http.Error(w, "此操作已保存其他配置。", http.StatusConflict)
			return
		}
	}
	writeJSON(w, http.StatusOK, customChannel{ID: id, Name: name, Models: names, Multiplier: rate, Checks: map[string]customChannelCheck{}})
}

func (s *Service) customChannelDefinition(r *http.Request, owner, id string) ([]byte, float64, error) {
	var encrypted string
	var rate float64
	if err := s.control.db.QueryRowContext(r.Context(), `SELECT encrypted_definition,multiplier FROM console_custom_channels WHERE owner=$1 AND id=$2`, owner, id).Scan(&encrypted, &rate); err != nil {
		return nil, 0, err
	}
	raw, err := s.control.decrypt(encrypted)
	return []byte(raw), rate, err
}

func (s *Service) readCustomChannel(w http.ResponseWriter, r *http.Request, owner, id string) (map[string]any, bool) {
	raw, _, err := s.customChannelDefinition(r, owner, id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "自定义渠道不存在", http.StatusNotFound)
		return nil, false
	}
	var doc map[string]any
	if err != nil || json.Unmarshal(raw, &doc) != nil {
		http.Error(w, "暂时无法读取自定义渠道", http.StatusServiceUnavailable)
		return nil, false
	}
	return doc, true
}

func (s *Service) checkCustomChannel(w http.ResponseWriter, r *http.Request) {
	owner, err := s.controlUser(r)
	if err != nil {
		http.Error(w, "请重新登录", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		Model string `json:"model"`
	}
	if !decodeConfiguration(w, r, &in) {
		return
	}
	id := r.PathValue("channel")
	var encrypted, identity string
	if err := s.control.db.QueryRowContext(r.Context(), `SELECT encrypted_definition,probe_identity FROM console_custom_channels WHERE owner=$1 AND id=$2`, owner, id).Scan(&encrypted, &identity); err != nil {
		http.Error(w, "渠道不存在", 404)
		return
	}
	doc, err := s.control.directDefinition(encrypted)
	if err != nil || !canProbeDirect(doc) || !validProbeModel(in.Model) {
		http.Error(w, "此配置或模型无法直连检测", 400)
		return
	}
	ctx, cancel := controlWriteContext(w, r, 45*time.Second)
	defer cancel()
	probeCtx, stopProbe := context.WithTimeout(ctx, 35*time.Second)
	check := runCustomChannelCheck(r.WithContext(probeCtx), doc, in.Model)
	stopProbe()
	_, err = s.control.db.ExecContext(ctx, `UPDATE console_custom_channels
		SET checks=jsonb_set(checks,ARRAY[$3::text],$4::jsonb)
		WHERE owner=$1 AND id=$2 AND probe_identity=$6 AND COALESCE((checks->($3::text)->>'checked_at')::bigint,0)<=$5`,
		owner, id, in.Model, mustJSON(check), check.CheckedAt, identity)
	if err != nil {
		http.Error(w, "未能确认检测结果是否保存，请刷新渠道。", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, check)
}

func runCustomChannelCheck(r *http.Request, doc map[string]any, public string) customChannelCheck {
	result := customChannelCheck{Status: "error", CheckedAt: time.Now().Unix()}
	protocol, probeBase, key, upstream := directEndpoint(doc, public)
	if protocol == "" {
		result.Message = "此上游协议需要通过已接入的网关检测。"
		return result
	}
	var probe subProbe
	if protocol == "responses" && public == checkModel {
		probe = subProbeStream(r.Context(), subHTTP, probeBase, key, checkPrompt, upstream)
		result.Verdict = "error"
		if quality := probe.qualityResult(); quality.Status == "success" {
			result.Verdict = checkVerdict(quality.Text)
		}
	} else {
		probe = probeDirectModel(r.Context(), protocol, probeBase, key, upstream)
	}
	result.Status, result.Duration = probe.Status, probe.Duration
	if probe.Status != "success" {
		result.Message = "上游未返回可用的模型响应。请核对上游地址、协议、凭据和模型映射。"
	} else if probe.TerminalStatus == "missing" {
		result.Message = "上游返回了内容，但缺少结束事件。"
	}
	return result
}

func customProbeEndpoint(raw, engine string) (string, string) {
	address, err := url.Parse(raw)
	if err != nil || address.RawQuery != "" || address.ForceQuery {
		return "", ""
	}
	path := strings.TrimRight(address.Path, "/")
	if !slices.Contains([]string{"", "auto", "gpt", "codex", "claude", "gemini", "openrouter", "typesafe"}, engine) {
		return "", ""
	}
	protocol, suffix := "", ""
	for _, route := range []struct{ suffix, protocol string }{
		{"/responses", "responses"}, {"/chat/completions", "chat"}, {"/messages", "messages"}, {"/systemone", systemOneProtocol},
	} {
		if strings.HasSuffix(path, route.suffix) {
			protocol, suffix = route.protocol, route.suffix
			break
		}
	}
	if protocol == "" {
		switch engine {
		case "claude":
			protocol = "messages"
		case "gemini":
			protocol = "gemini"
		case "codex":
			protocol = "responses"
		case "typesafe":
			protocol = systemOneProtocol
		default:
			protocol = "chat"
		}
	}
	address.Path = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(path, suffix), "/v1beta"), "/v1")
	address.RawPath = ""
	return protocol, strings.TrimRight(address.String(), "/")
}

func (s *Service) customRouteGroupMutation(w http.ResponseWriter, r *http.Request, admin controlSource, in *routeGroupMutation) bool {
	owner, _ := s.controlUser(r)
	def, ok := s.readCustomChannel(w, r, owner, in.Channel)
	if !ok {
		return false
	}
	models, _ := customChannelModels(def)
	if models[in.Model] == "" {
		http.Error(w, "渠道没有提供该分组对应的对外模型。", http.StatusBadRequest)
		return false
	}
	view, status, err := s.settingsGateway(r.Context(), admin, http.MethodGet, routeGroupsPath, nil)
	if err != nil {
		routingResponseError(w, status)
		return false
	}
	if view["revision"] != in.Revision {
		routingResponseError(w, http.StatusConflict)
		return false
	}
	var groups []targetRouteGroup
	var providers map[string][]string
	if decodeMap(view["groups"], &groups) != nil || decodeMap(view["providers"], &providers) != nil {
		http.Error(w, "来源未返回有效的路由分组。", http.StatusBadGateway)
		return false
	}
	index := slices.IndexFunc(groups, func(group targetRouteGroup) bool { return group.ID == in.ID && group.Model == in.Model })
	if index < 0 {
		http.Error(w, "所选模型与路由分组不匹配。", http.StatusBadRequest)
		return false
	}
	group := groups[index]
	provider := customProvider(in.Channel)
	// Only forward parameters derived from the stored channel and the live group.
	*in = routeGroupMutation{Revision: in.Revision, Operation: in.Operation, ID: group.ID, Model: group.Model}
	if existing, exists := providers[provider]; exists {
		if !slices.Contains(existing, group.Model) {
			http.Error(w, "网关上的渠道已修改，未提供目标分组的对外模型。", http.StatusConflict)
			return false
		}
		if slices.Contains(group.Channels, provider) {
			writeJSON(w, http.StatusOK, publicRouting(view, true, false))
			return false
		}
		channels := append(group.Channels, provider)
		disabled := append([]string{}, group.Disabled...)
		in.Action, in.Name, in.Channels, in.Disabled = "save_group", group.Name, &channels, &disabled
	} else {
		def["provider"] = provider
		in.Action = "create_channel"
		in.Definition, _ = json.Marshal(def)
	}
	return true
}

const maskedChannelField = "••••••••"

func publicChannelField(name string) bool {
	switch name {
	case "provider", "model", "base_url", "engine", "only_request_types", "exclude_request_types", "timeout", "cooldown":
		return true
	}
	return false
}
func directIdentityChanged(old, next map[string]any) bool {
	identity := func(doc map[string]any) string {
		data := map[string]any{}
		for k, v := range doc {
			switch k {
			case "provider", "only_request_types", "exclude_request_types", "timeout", "cooldown":
				continue
			case "preferences":
				prefs, _ := v.(map[string]any)
				for field, value := range prefs {
					switch field {
					case "allow_audio", "allow_tool_use", "allow_persistent", "service_tier_disabled", "compaction_ultrafast_only":
						continue
					}
					data["preferences."+field] = value
				}
			default:
				data[k] = v
			}
		}
		return mustJSON(data)
	}
	return identity(old) != identity(next)
}
func (s *Service) editCustomChannel(w http.ResponseWriter, r *http.Request) {
	owner, err := s.controlUser(r)
	if err != nil {
		http.Error(w, "请重新登录", 401)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var revision, encrypted string
	var multiplier float64
	if err := s.control.db.QueryRowContext(r.Context(), `SELECT revision,encrypted_definition,multiplier FROM console_custom_channels WHERE owner=$1 AND id=$2`, owner, r.PathValue("channel")).Scan(&revision, &encrypted, &multiplier); err != nil {
		http.Error(w, "无法读取渠道", 404)
		return
	}
	doc, err := s.control.directDefinition(encrypted)
	if err != nil {
		http.Error(w, err.Error(), 503)
		return
	}
	rules := directRules(doc)
	for k := range doc {
		if !publicChannelField(k) {
			doc[k] = maskedChannelField
		}
	}
	writeJSON(w, 200, map[string]any{"revision": revision, "definition": doc, "rules": rules, "multiplier": multiplier})
}
