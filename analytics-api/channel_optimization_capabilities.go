package main

import (
	"context"
	"errors"
	"slices"
	"strings"
)

type optimizationCapabilityDisable struct {
	Provider   string `json:"provider"`
	Capability string `json:"capability"`
}

func validOptimizationCapabilityDisables(choices []optimizationCapabilityDisable) bool {
	seen := map[optimizationCapabilityDisable]bool{}
	for _, choice := range choices {
		if seen[choice] || strings.TrimSpace(choice.Provider) == "" || len(choice.Provider) > 256 ||
			strings.ContainsAny(choice.Provider, "\r\n/") ||
			!slices.Contains([]string{"tool", "persistent", "compaction"}, choice.Capability) {
			return false
		}
		seen[choice] = true
	}
	return true
}

func addOptimizationCapabilitySettings(ctx context.Context, src controlSource, state map[string]any, in channelBatchInput, settings map[string]map[string]any) (map[string]map[string]any, error) {
	if state["channel_request_capabilities"] != true {
		return nil, errors.New("此来源尚不支持渠道请求规则，请更新 uni-api")
	}
	providers, err := effectiveProviders(ctx, src, true)
	if err != nil {
		return nil, errors.New("无法读取渠道请求规则，请重新预览")
	}
	live := make(map[string]configuredProvider, len(providers))
	for _, p := range providers {
		live[p.Provider] = p
	}
	if settings == nil {
		settings = map[string]map[string]any{}
	}
	for _, choice := range in.CapabilityDisables {
		p := live[choice.Provider]
		if !p.RequestCapabilities[choice.Capability] {
			return nil, errors.New("渠道请求规则已变化，请重新预览")
		}
		for _, target := range in.Targets {
			if target.Provider == p.Provider && p.Temporary && len(target.Models) == len(target.SplitProtocols) {
				return nil, errors.New("所选协议迁移会移除此接入，请取消其中一个变更")
			}
		}
		if settings[p.Provider] == nil {
			settings[p.Provider] = map[string]any{}
		}
		paths := settings[p.Provider]
		switch choice.Capability {
		case "tool":
			paths["/preferences/allow_tool_use"] = false
		case "persistent":
			paths["/preferences/allow_persistent"] = false
		case "compaction":
			if len(p.OnlyRequestTypes) > 0 {
				return nil, errors.New("此渠道限定了请求类型，请在渠道设置中核对压缩规则")
			}
			paths["/exclude_request_types"] = append(slices.Clone(p.ExcludedRequestTypes), "compaction")
			paths["/preferences/compaction_ultrafast_only"] = false
		}
	}
	return settings, nil
}
