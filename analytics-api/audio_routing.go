package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"
)

const audioRule = "/preferences/allow_audio"

func validAudioReceipt(out serviceTierResult) bool {
	switch out.Status {
	case "supported":
		return out.Observed == "audio"
	case "unsupported":
		return out.Observed == "audio_rejected" || out.Observed == "audio_control"
	case "inconclusive":
		return out.Observed == "" || out.Observed == "completed" || out.Observed == "invalid_request"
	}
	return false
}

func audioChanges(names []any) []channelSettingChange {
	seen := map[string]bool{}
	changes := []channelSettingChange{}
	for _, raw := range names {
		name, ok := raw.(string)
		if !ok || strings.TrimSpace(name) == "" || len(name) > 256 || strings.ContainsAny(name, "\r\n") || name == "__uni_console_global_preferences__" || seen[name] {
			continue
		}
		seen[name] = true
		changes = append(changes, channelSettingChange{Provider: name, Set: map[string]any{audioRule: false}})
	}
	return changes
}

// Caller holds the source control lock. The ordinary revision-checked settings
// transaction supplies auditing, rollback and restart recovery for both paths.
func (s *Service) closeAudioLocked(ctx context.Context, src controlSource, owner, revision string, changes []channelSettingChange) error {
	if revision == "" || len(changes) == 0 {
		return errors.New("无法确认音频路由的配置版本")
	}
	w := httptest.NewRecorder()
	in := channelSettingMutation{Operation: "audio-" + randomID(), Revision: revision, Changes: changes}
	s.applyLockedChannelSettings(w, (&http.Request{}).WithContext(ctx), src, owner, in)
	var receipt struct{ Status string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &receipt) != nil || receipt.Status != "applied" {
		return errors.New("音频路由关闭结果待确认，请刷新渠道设置核对")
	}
	return nil
}

// The gateway quarantines only explicit audio denials. Consume the complete
// revision-bound set together, never replay customer requests from this worker.
func (s *Service) persistAudioDenials(ctx context.Context, src controlSource, live map[string]any) {
	names, _ := live["audio_denials"].([]any)
	revision, _ := live["revision"].(string)
	if len(names) == 0 || revision == "" {
		return
	}
	admin, err := serviceTierAdmin(src)
	if err == nil {
		err = s.closeAudioLocked(ctx, admin, "system:audio", revision, audioChanges(names))
	}
	if err != nil {
		log.Printf("audio routing update unconfirmed source=%s", src.ID)
	}
}

func (s *Service) channelAudioProbe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
		Revision string `json:"revision"`
	}
	if !decodeConfiguration(w, r, &in) {
		return
	}
	changes := audioChanges([]any{in.Provider})
	if len(changes) != 1 || strings.TrimSpace(in.Model) == "" || len(in.Model) > 256 || in.Revision == "" || len(in.Revision) > 256 {
		http.Error(w, "请选择渠道与检测模型", 400)
		return
	}
	owner, err := s.controlUser(r)
	if err != nil {
		http.Error(w, "请重新登录", 401)
		return
	}
	src, err := s.settingsSource(r)
	if err != nil {
		http.Error(w, "来源管理员配置不可用", 403)
		return
	}
	ctx, cancel := controlWriteContext(w, r, 100*time.Second)
	defer cancel()
	settings, code, err := s.settingsGateway(ctx, src, http.MethodGet, "/v1/channel-settings?"+url.Values{"provider": {in.Provider}}.Encode(), nil)
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	if settings["revision"] != in.Revision || settings["provider"] != in.Provider {
		http.Error(w, "配置已变化，请刷新后检测", 409)
		return
	}
	doc, _ := settings["effective"].(map[string]any)
	prefs, _ := doc["preferences"].(map[string]any)
	target, err := serviceTierGateway(ctx, src, in.Provider, in.Model, "audio", "", true)
	if err != nil {
		http.Error(w, "来源无法检测音频，请核对网关版本与配置", 502)
		return
	}
	if target.Status == "not_applicable" {
		writeJSON(w, 200, map[string]any{"status": target.Status})
		return
	}
	if target.Status != "ready" {
		http.Error(w, "无法确认待检测渠道", 409)
		return
	}
	out, err := serviceTierGateway(ctx, src, in.Provider, in.Model, "audio", target.Scope, false)
	if err != nil || out.Binding != target.Binding || out.UpstreamModel != target.UpstreamModel {
		http.Error(w, "音频检测结果未确认，请刷新后核对", 409)
		return
	}
	if out.Status == "unsupported" && prefs["allow_audio"] != false {
		unlock := s.waitControlHTTP(w, ctx, src.ID, "关闭音频路由")
		if unlock == nil {
			return
		}
		defer unlock()
		current, err := s.settingsSource(r)
		if err != nil || controlTarget(current) != controlTarget(src) {
			http.Error(w, "来源已变化，请刷新后重新检测", 409)
			return
		}
		live, err := serviceTierGateway(ctx, current, in.Provider, in.Model, "audio", target.Scope, true)
		if err != nil || live.Status != "ready" || live.Binding != target.Binding {
			http.Error(w, "渠道凭据已变化，请刷新后重新检测", 409)
			return
		}
		if err = s.closeAudioLocked(ctx, current, owner, in.Revision, changes); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
	}
	writeJSON(w, 200, map[string]any{"status": out.Status, "disabled": out.Status == "unsupported" || prefs["allow_audio"] == false})
}
