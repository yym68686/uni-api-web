package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type subOptionsRead struct {
	data   map[string]any
	status int
	err    error
}

// At most two concurrent GETs per options request. The buffered result lets
// an earlier-priority failure return without waiting for unrelated slow reads;
// the caller cancels their HTTP contexts on every return path.
func startSubOptionsRead(ctx context.Context, stage string, read func() (map[string]any, int, error)) <-chan subOptionsRead {
	result := make(chan subOptionsRead, 1)
	go func() {
		end := managementReadSpan(ctx, stage)
		data, status, err := read()
		end()
		result <- subOptionsRead{data, status, err}
	}()
	return result
}

type subImportCapabilities struct {
	promptCompaction any
	ultrafastOnly    bool
	alsoAllowsFast   bool
}

// Read both capabilities from the gateway schema, independently of the site probe.
func subGatewayImportCapabilities(ctx context.Context, src controlSource) subImportCapabilities {
	var capabilities subImportCapabilities
	src.Key = managedRuntimeCredential(src)
	if src.Key == "" {
		return capabilities
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	schema, status, err := subGateway(ctx, src, http.MethodGet, "/v1/channel-settings/schema", nil)
	if status == http.StatusNotFound {
		capabilities.promptCompaction = false
		return capabilities
	}
	if err != nil {
		return capabilities
	}
	fields, ok := schema["fields"].([]any)
	if !ok {
		return capabilities
	}
	valid := true
	for _, field := range fields {
		item, _ := field.(map[string]any)
		path, ok := item["path"].(string)
		if !ok || path == "" {
			valid = false
		}
		switch path {
		case "/preferences/compaction_mode":
			capabilities.promptCompaction = true
		case "/preferences/" + ultrafastOnly:
			capabilities.ultrafastOnly = item["type"] == "boolean"
		}
	}
	if valid && capabilities.promptCompaction == nil {
		capabilities.promptCompaction = false
	}
	capabilities.alsoAllowsFast = capabilities.ultrafastOnly && schema[ultrafastOnlySupportsFast] == true
	return capabilities
}

func fetchInternalModelChannels(ctx context.Context, src controlSource, key string) (map[string]any, int, error) {
	return fetchSource(ctx, src, "/v1/model-channels", url.Values{"scope": {"internal"}, "api_key_id": {key}, "endpoint": {"all"}, "stream": {"all"}})
}

func subChannelOptionsData(ctx context.Context, src controlSource, query url.Values) (map[string]any, int, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer managementReadSpan(ctx, "options_gateway")()
	controls := startSubOptionsRead(ctx, "options_controls", func() (map[string]any, int, error) {
		return subGateway(ctx, src, http.MethodGet, "/v1/channel-controls", nil)
	})
	keyList := startSubOptionsRead(ctx, "options_keys", func() (map[string]any, int, error) {
		return fetchSource(ctx, src, "/v1/api-keys", url.Values{"scope": {"internal"}})
	})
	keyInput := query.Get("api_key_id")
	key, keyErr := subRawKey(src.ID, keyInput)
	// API-key labels do not depend on the gateway config revision and may be read
	// alongside it. Position catalogs do: keep them behind the revision read so
	// an older catalog can never be paired with a newer accepted revision.
	state := <-controls
	if state.err != nil {
		return nil, state.status, state.err
	}
	keys := <-keyList
	if keys.err != nil {
		return nil, keys.status, errors.New("无法读取来源 API key")
	}
	channels := []any{}
	var routeOrders map[string][]string
	var capability <-chan subOptionsRead
	if keyInput != "" {
		if keyErr != nil {
			return nil, http.StatusBadRequest, keyErr
		}
		if query.Get("include_compaction_mode") == "true" {
			capability = startSubOptionsRead(ctx, "options_compaction", func() (map[string]any, int, error) {
				gateway := subGatewayImportCapabilities(ctx, src)
				return map[string]any{"gateway_prompt_compaction": gateway.promptCompaction, ultrafastOnly: gateway.ultrafastOnly, ultrafastOnlySupportsFast: gateway.alsoAllowsFast}, http.StatusOK, nil
			})
		}
		catalogRead := startSubOptionsRead(ctx, "options_catalog", func() (map[string]any, int, error) {
			return fetchInternalModelChannels(ctx, src, key)
		})
		type routeOrderRead struct {
			orders map[string]map[string][]string
			err    error
		}
		orderRead := make(chan routeOrderRead, 1)
		go func() {
			end := managementReadSpan(ctx, "options_route_orders")
			orders, err := routingOrderDirectory(ctx, src, state.data, true)
			end()
			orderRead <- routeOrderRead{orders, err}
		}()
		catalog := <-catalogRead
		if catalog.err != nil {
			return nil, catalog.status, errors.New("无法读取当前渠道顺序")
		}
		orderResult := <-orderRead
		if orderResult.err != nil {
			return nil, http.StatusConflict, orderResult.err
		}
		routeOrders = orderResult.orders[key]
		if data, ok := catalog.data["data"].([]any); ok {
			replaced := configuredExcluded(state.data, key)
			for _, row := range data {
				item, _ := row.(map[string]any)
				provider, _ := item["provider"].(string)
				if !replaced[provider] {
					channels = append(channels, row)
				}
			}
		}
	}
	result := map[string]any{"batch_revisions": true, compactionUltrafastOnly: state.data[compactionUltrafastOnly] == true, configuredProtocolField: state.data[configuredProtocolField] == true, "revision": state.data["revision"], "supported": state.data["temporary_channel_import"] == true, "manageable": state.data["temporary_channel_management"] == true, "keys": keys.data["data"], "channels": channels, "provider": subProviderName(query.Get("account_id"), int64Param(query.Get("group_id")), strings.TrimPrefix(keyInput, src.ID+"::"))}
	if len(routeOrders) != 0 {
		result["route_orders"] = routeOrders
	}
	if capability != nil {
		for name, value := range (<-capability).data {
			result[name] = value
		}
	}
	return result, http.StatusOK, nil
}
