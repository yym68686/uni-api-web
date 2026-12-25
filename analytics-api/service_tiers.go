package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"
)

const serviceTierBatchLimit = 30
const serviceTierProbePath = "/v1/channel-settings/service-tier-probe"

const persistentCheck = "persistent"
const persistentModel = "gpt-6.3-astra"

func isServiceTier(tier string) bool { return tier == "fast" || tier == "ultrafast" }

func isChannelCapabilityCheck(kind string) bool {
	return isServiceTier(kind) || kind == persistentCheck
}

type serviceTierResult struct {
	Status          string `json:"status"`
	Observed        string `json:"observed,omitempty"`
	CheckedAt       int64  `json:"checked_at"`
	Binding         string `json:"binding,omitempty"`
	Scope           string `json:"scope,omitempty"`
	VerifiedAt      int64  `json:"verified_at,omitempty"`
	VerifiedBinding string `json:"verified_binding,omitempty"`
	Compatibility   string `json:"compatibility,omitempty"`
	UpstreamModel   string `json:"upstream_model,omitempty"`
}

func serviceTierDigest(value string) bool {
	return len(value) == 64 && strings.Trim(value, "0123456789abcdef") == ""
}

func validTierTime(at, now int64) bool { return at > 0 && at <= now }

// Reapplying a saved receipt needs the same live binding, but
// does not require another probe. Fresh probe responses are checked separately.
func (r serviceTierResult) canPublish(tier string, now int64) bool {
	if tier == persistentCheck {
		return r.boundReceipt(now) && (r.Status == "supported" || r.Status == "inconclusive")
	}
	return isServiceTier(tier) && serviceTierFilterStatus(r, now) == "supported"
}

func (r serviceTierResult) boundReceipt(now int64) bool {
	return serviceTierDigest(r.VerifiedBinding) && r.Binding == r.VerifiedBinding && validTierTime(r.VerifiedAt, now)
}

func serviceTierScope(src controlSource, scope string) string {
	if !serviceTierDigest(scope) {
		return ""
	}
	return tokenHash(controlTarget(src) + "\n" + scope)
}

func serviceTierAdmin(src controlSource) (controlSource, error) {
	if src.configKeyError != nil {
		return src, errors.New("来源管理员密钥不可用")
	}
	if src.ConfigKey != "" {
		src.Key = src.ConfigKey
	}
	return src, nil
}

func serviceTierGateway(ctx context.Context, src controlSource, provider, model, tier, scope string, verify bool) (serviceTierResult, error) {
	var out serviceTierResult
	payload := map[string]any{"provider": provider, "model": model, "tier": tier, "verify_only": verify, "expected_scope": scope}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, src.Base+serviceTierProbePath, bytes.NewBufferString(mustJSON(payload)))
	if err != nil {
		return out, errors.New("来源地址无效")
	}
	req.Header.Set("Authorization", "Bearer "+src.Key)
	req.Header.Set("Content-Type", "application/json")
	// Never repeat a POST after a lost response or redirect.
	req.GetBody = nil
	client := &http.Client{Timeout: 48 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return out, errors.New("检测结果未确认")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
	case 401, 403:
		return out, errors.New("来源密钥没有档位检测权限")
	case 409:
		return out, errors.New("渠道配置已变化，请重新检测")
	default:
		return out, errors.New("来源无法完成档位检测")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(body) > 4096 || json.Unmarshal(body, &out) != nil || !serviceTierDigest(out.Scope) ||
		(scope != "" && out.Scope != scope) {
		return serviceTierResult{}, errors.New("来源返回了无效的档位检测结果")
	}
	if verify && out.Status == "ready" && serviceTierDigest(out.Binding) {
		return out, nil
	}
	switch out.Status {
	case "supported", "not_honored", "unsupported", "inconclusive":
		// Only a new synchronous probe has a delivery deadline. Saved evidence never ages out.
		now := time.Now().Unix()
		if !serviceTierDigest(out.Binding) || !validTierTime(out.CheckedAt, now) || now-out.CheckedAt > 300 {
			return serviceTierResult{}, errors.New("来源返回了无效的档位检测结果")
		}
	case "not_applicable":
		return serviceTierResult{Status: out.Status, Scope: out.Scope, CheckedAt: time.Now().Unix()}, nil
	default:
		return serviceTierResult{}, errors.New("来源返回了无效的档位检测结果")
	}
	if tier == "audio" {
		if !validAudioReceipt(out) {
			return serviceTierResult{}, errors.New("来源未确认音频检测结果")
		}
	} else if tier == persistentCheck {
		switch out.Observed {
		case "", "disabled", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent":
		default:
			return serviceTierResult{}, errors.New("来源返回了无效的实际推理强度")
		}
		if out.Status == "supported" && out.Observed != "disabled" {
			return serviceTierResult{}, errors.New("来源未确认持续模式参数")
		}
	} else {
		switch out.Observed {
		case "", "fast", "priority", "ultrafast", "default", "flex", "scale":
		default:
			return serviceTierResult{}, errors.New("来源返回了无效的实际档位")
		}
		if out.Status == "supported" && !(out.Observed == tier || tier == "fast" && out.Observed == "priority") {
			return serviceTierResult{}, errors.New("来源返回的实际档位与检测档位不符")
		}
	}
	// Never import verification fields supplied by an upstream or compatibility proxy.
	out.VerifiedAt, out.VerifiedBinding = 0, ""
	if !serviceTierDigest(out.Compatibility) {
		out.Compatibility = ""
	}
	if out.Status == "supported" {
		out.VerifiedAt, out.VerifiedBinding = out.CheckedAt, out.Binding
	}
	return out, nil
}

func (s *Service) runServiceTierCheck(ctx context.Context, src controlSource, c *configuredCheck, run string, result *any) error {
	admin, err := serviceTierAdmin(src)
	if err != nil {
		return err
	}
	preflight, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	runtime, _, err := subGateway(preflight, admin, http.MethodGet, "/v1/observability/runtime", nil)
	versionKey := "service_tier_probe_version"
	if c.Kind == persistentCheck {
		versionKey = "persistent_probe_version"
	}
	if err != nil || runtime[versionKey] != float64(1) {
		return errors.New("此来源尚不支持档位检测，未发起上游请求")
	}
	// The captured scope fences the POST against a concurrent credential change.
	target, err := serviceTierGateway(preflight, admin, c.Provider, c.Model, c.Kind, "", true)
	if err != nil {
		return err
	}
	scope := serviceTierScope(src, target.Scope)
	if c.requestedScope != "" && c.requestedScope != scope {
		return errors.New("渠道配置已变化，未发起上游请求")
	}
	c.Fingerprint = scope
	if target.Status == "not_applicable" {
		target.Scope = ""
		*result = target
		return nil
	}
	if target.Status != "ready" {
		return errors.New("无法确认待检测渠道")
	}
	model := target.UpstreamModel
	if model == "" {
		model = c.Model
	}
	if c.Kind == persistentCheck && model != persistentModel || !supportsServiceTierProbe(model, c.Kind) {
		*result = serviceTierResult{Status: "not_applicable", CheckedAt: time.Now().Unix(), UpstreamModel: model}
		return nil
	}
	out, err := serviceTierGateway(ctx, admin, c.Provider, c.Model, c.Kind, target.Scope, false)
	if err != nil {
		return err
	}
	if out.Binding != target.Binding {
		return errors.New("渠道凭据已变化，请重新检测")
	}
	out.Scope = ""
	*result = out
	if c.Kind == persistentCheck {
		return s.publishPersistentCheck(ctx, admin, *c, target, out, "persistent-"+run)
	}
	return nil
}

func (s *Service) saveServiceTierResult(ctx context.Context, c configuredCheck, run, state, message string, raw any) {
	// Do not replace or extend past evidence on transport errors, missing
	// fields or a Fast ramp returning default. A definitive denial removes it.
	_, err := s.control.db.ExecContext(ctx, `UPDATE console_configured_checks SET state=$6,message=$7,
 result=CASE
   WHEN $8::jsonb IS NULL AND ($9='' OR fingerprint=$9) THEN result
   WHEN ($8::jsonb->>'status'='inconclusive' OR ($3<>'persistent' AND $8::jsonb->>'status'='not_honored')) AND fingerprint=$9
        AND result->>'verified_binding'=$8::jsonb->>'binding'
   THEN $8::jsonb || jsonb_build_object('verified_at',result->'verified_at','verified_binding',result->'verified_binding',
     'compatibility',COALESCE(NULLIF($8::jsonb->>'compatibility',''),result->>'compatibility'),
     'upstream_model',COALESCE(NULLIF($8::jsonb->>'upstream_model',''),result->>'upstream_model'))
   ELSE $8::jsonb END,
 fingerprint=CASE WHEN $9='' THEN fingerprint ELSE $9 END,updated_at=now(),deadline=NULL
 WHERE source_id=$1 AND provider=$2 AND kind=$3 AND model=$4 AND run_id=$5 AND state='running'`,
		c.Source, c.Provider, c.Kind, c.Model, run, state, message, raw, c.Fingerprint)
	if err != nil {
		log.Printf("service_tier_check save failed class=%s", databaseErrorClass(err))
	}
}

// Save routing evidence before the worker exposes a successful detection.
func (s *Service) publishPersistentCheck(ctx context.Context, src controlSource, check configuredCheck, target, result serviceTierResult, operation string) error {
	if result.Status != "supported" && result.Status != "unsupported" && result.Status != "not_honored" {
		return nil
	}
	unlock, err := s.control.waitControlOperation(ctx, src.ID)
	if err != nil {
		return err
	}
	defer unlock()
	settings, _, err := s.settingsGateway(ctx, src, http.MethodGet, "/v1/channel-settings?"+url.Values{"provider": {check.Provider}}.Encode(), nil)
	if err != nil {
		return err
	}
	live, err := serviceTierGateway(ctx, src, check.Provider, check.Model, persistentCheck, target.Scope, true)
	if err != nil || live.Status != "ready" || live.Binding != target.Binding {
		return errors.New("渠道配置或凭据已变化，请重新检测")
	}
	revision, _ := settings["revision"].(string)
	if revision == "" {
		return errors.New("未能确认当前配置版本")
	}
	path := "/preferences/service_tier_evidence/" + live.Binding + "/" + persistentCheck
	// Read the exact nested receipt so repeated negative checks do not publish
	// empty configuration revisions on managed gateways.
	var current int64
	effective, _ := settings["effective"].(map[string]any)
	prefs, _ := effective["preferences"].(map[string]any)
	evidence, _ := prefs["service_tier_evidence"].(map[string]any)
	binding, _ := evidence[live.Binding].(map[string]any)
	if stamp, ok := binding[persistentCheck].(float64); ok {
		current = int64(stamp)
	}
	change := channelSettingChange{Provider: check.Provider}
	if result.Status == "supported" {
		if current >= result.VerifiedAt {
			return nil
		}
		change.Set = map[string]any{path: result.VerifiedAt}
	} else {
		if current == 0 {
			return nil
		}
		change.Remove = []string{path}
	}
	w := httptest.NewRecorder()
	r := (&http.Request{}).WithContext(ctx)
	s.applyLockedChannelSettings(w, r, src, check.owner, channelSettingMutation{Operation: operation, Revision: revision, Changes: []channelSettingChange{change}})
	var receipt struct {
		Status string
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &receipt) != nil || receipt.Status != "applied" {
		return errors.New("持续模式路由更新未确认，请核对渠道设置后重试")
	}
	return nil
}

func (s *Service) publishServiceTier(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider  string `json:"provider"`
		Model     string `json:"model"`
		Tier      string `json:"tier"`
		Operation string `json:"operation_id"`
		Remove    bool   `json:"remove"`
	}
	if !decodeConfiguration(w, r, &in) {
		return
	}
	if !isChannelCapabilityCheck(in.Tier) || in.Provider == "" || in.Model == "" || in.Operation == "" ||
		len(in.Operation) > 128 || len(in.Model) > 256 || len(in.Provider) > 256 {
		http.Error(w, "无效档位发布请求", 400)
		return
	}
	ctx := r.Context()
	src, err := s.control.source(ctx, r.PathValue("id"))
	if err != nil {
		http.Error(w, "来源不存在", 404)
		return
	}
	admin, err := serviceTierAdmin(src)
	if err != nil {
		http.Error(w, err.Error(), 403)
		return
	}
	var raw []byte
	var fingerprint, state string
	err = s.control.db.QueryRowContext(ctx, `SELECT result,fingerprint,state FROM console_configured_checks
 WHERE source_id=$1 AND provider=$2 AND model=$3 AND kind=$4 AND source_target=$5`, src.ID, in.Provider, in.Model, in.Tier, controlTarget(src)).Scan(&raw, &fingerprint, &state)
	var result serviceTierResult
	if err != nil || state == "queued" || state == "running" || json.Unmarshal(raw, &result) != nil ||
		(!in.Remove && !result.canPublish(in.Tier, time.Now().Unix())) {
		http.Error(w, "没有可发布的有效档位证据，请先检测", 409)
		return
	}
	settings, code, err := s.settingsGateway(ctx, admin, "GET", "/v1/channel-settings?"+url.Values{"provider": {in.Provider}}.Encode(), nil)
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	target, err := serviceTierGateway(ctx, admin, in.Provider, in.Model, in.Tier, "", true)
	if err != nil || target.Status != "ready" || serviceTierScope(src, target.Scope) != fingerprint ||
		(!in.Remove && target.Binding != result.VerifiedBinding) {
		http.Error(w, "渠道配置或凭据已变化，请重新检测", 409)
		return
	}
	revision, _ := settings["revision"].(string)
	if revision == "" {
		http.Error(w, "未能确认当前配置版本", 409)
		return
	}
	path := "/preferences/service_tier_evidence/" + target.Binding + "/" + in.Tier
	change := channelSettingChange{Provider: in.Provider}
	if in.Remove {
		change.Remove = []string{path}
	} else {
		change.Set = map[string]any{path: result.VerifiedAt}
	}
	s.applyChannelSettings(w, r, channelSettingMutation{Operation: in.Operation, Revision: revision, Changes: []channelSettingChange{change}})
}
