package main

import (
	"net/http"
	"net/url"
	"strings"
	"time"
)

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

func (s *Service) channelAudioProbe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
		Revision string `json:"revision"`
	}
	if !decodeConfiguration(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Provider) == "" || len(in.Provider) > 256 || strings.ContainsAny(in.Provider, "\r\n") || in.Provider == "__uni_console_global_preferences__" || strings.TrimSpace(in.Model) == "" || len(in.Model) > 256 || in.Revision == "" || len(in.Revision) > 256 {
		http.Error(w, "请选择渠道与检测模型", 400)
		return
	}
	_, err := s.controlUser(r)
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
	// The gateway owns temporary, model-scoped isolation. Never turn
	// an observation into a persistent, channel-wide administrator choice.
	live, _, err := s.settingsGateway(ctx, src, http.MethodGet, "/v1/channel-settings?"+url.Values{"provider": {in.Provider}}.Encode(), nil)
	if err != nil || live["revision"] != in.Revision || live["provider"] != in.Provider {
		http.Error(w, "渠道配置已变化，请刷新后重新检测", 409)
		return
	}
	writeJSON(w, 200, map[string]any{"status": out.Status, "disabled": prefs["allow_audio"] == false})
}
