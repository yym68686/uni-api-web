package main

import (
	"errors"
	"net/http"
	"strings"
)

func directRules(doc map[string]any) map[string]bool {
	prefs, _ := doc["preferences"].(map[string]any)
	tiers, _ := prefs["service_tier_disabled"].(map[string]any)
	rules := map[string]bool{"audio": prefs["allow_audio"] != false, "tool": prefs["allow_tool_use"] != false, "persistent": prefs["allow_persistent"] != false, "fast": tiers["fast"] != true, "ultrafast": tiers["ultrafast"] != true}
	only, _ := doc["only_request_types"].([]any)
	excluded, ok := doc["exclude_request_types"].([]any)
	if len(only) == 0 && (doc["only_request_types"] == nil || mustJSON(doc["only_request_types"]) == "[]") && (ok || doc["exclude_request_types"] == nil) {
		rules["compaction"] = true
		for _, v := range excluded {
			if name, _ := v.(string); strings.EqualFold(strings.TrimSpace(name), "compaction") {
				rules["compaction"] = false
			}
		}
	}
	return rules
}

func setDirectRules(doc map[string]any, rules map[string]any, disableOnly bool) error {
	prefs, _ := doc["preferences"].(map[string]any)
	if prefs == nil {
		if doc["preferences"] != nil {
			return errors.New("请核对高级配置中的 preferences")
		}
		prefs = map[string]any{}
		doc["preferences"] = prefs
	}
	current := directRules(doc)
	for k, v := range rules {
		enabled, valid := v.(bool)
		old, known := current[k]
		if !known || !valid || disableOnly && enabled {
			return errors.New("请求规则无效或不适用")
		}
		if old == enabled {
			continue
		}
		switch k {
		case "audio":
			prefs["allow_audio"] = enabled
		case "tool":
			prefs["allow_tool_use"] = enabled
		case "persistent":
			prefs["allow_persistent"] = enabled
		case "fast", "ultrafast":
			tiers, _ := prefs["service_tier_disabled"].(map[string]any)
			if tiers == nil {
				if prefs["service_tier_disabled"] != nil {
					return errors.New("请核对服务档位配置")
				}
				tiers = map[string]any{}
				prefs["service_tier_disabled"] = tiers
			}
			tiers[k] = !enabled
		case "compaction":
			excluded, _ := doc["exclude_request_types"].([]any)
			next := []any{}
			for _, v := range excluded {
				if name, _ := v.(string); !strings.EqualFold(strings.TrimSpace(name), "compaction") {
					next = append(next, v)
				}
			}
			if !enabled {
				next = append(next, "compaction")
				prefs["compaction_ultrafast_only"] = false
			}
			doc["exclude_request_types"] = next
		}
	}
	return nil
}

func (s *Service) disableDirectRules(w http.ResponseWriter, r *http.Request) {
	owner, err := s.controlUser(r)
	if err != nil {
		http.Error(w, "请重新登录", 401)
		return
	}
	id := r.PathValue("channel")
	var in struct {
		Revision string   `json:"revision"`
		Disable  []string `json:"disable"`
	}
	if !decodeConfiguration(w, r, &in) {
		return
	}
	if len(in.Disable) == 0 || in.Revision == "" {
		http.Error(w, "请选择要关闭的请求规则", 400)
		return
	}
	doc, ok := s.readCustomChannel(w, r, owner, id)
	if !ok {
		return
	}
	changes := map[string]any{}
	for _, k := range in.Disable {
		changes[k] = false
	}
	if err := setDirectRules(doc, changes, true); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	encrypted, err := s.control.encrypt(mustJSON(doc))
	if err != nil {
		http.Error(w, "渠道保存失败", 503)
		return
	}
	res, err := s.control.db.ExecContext(r.Context(), `UPDATE console_custom_channels SET encrypted_definition=$4,revision=gen_random_uuid()::text WHERE id=$1 AND owner=$2 AND revision=$3`, id, owner, in.Revision, encrypted)
	if err != nil {
		http.Error(w, "保存结果未知，请重新读取", 503)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		http.Error(w, "渠道已更新，请重新预览", 409)
		return
	}
	writeJSON(w, 200, map[string]int{"changed": len(changes)})
}
