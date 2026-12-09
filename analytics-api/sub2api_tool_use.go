package main

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Same additional_tools/custom exec fixture as the September 17 investigation.
// This is a wire-protocol test only: returned code is never executed.
//
//go:embed probes/tool-use.json
var toolUsePayload []byte

func toolUseBody(model string) []byte {
	var body map[string]any
	if err := json.Unmarshal(toolUsePayload, &body); err != nil {
		panic(err)
	}
	body["model"] = model
	raw, _ := json.Marshal(body)
	return raw
}

func geminiToolUseBody() map[string]any {
	return map[string]any{
		"contents": []any{map[string]any{
			"role":  "user",
			"parts": []any{map[string]string{"text": "Call probe_tool with marker TOOL_PROBE_OK. Do not answer with text."}},
		}},
		"tools": []any{map[string]any{
			"function_declarations": []any{map[string]any{
				"name":        "probe_tool",
				"description": "Returns the marker supplied by the caller.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"marker": map[string]any{"type": "string"},
					},
					"required": []string{"marker"},
				},
			}},
		}},
		"toolConfig": map[string]any{
			"functionCallingConfig": map[string]any{
				"mode":                 "ANY",
				"allowedFunctionNames": []string{"probe_tool"},
			},
		},
		"generationConfig": map[string]any{"temperature": 0, "maxOutputTokens": 64},
	}
}

type toolUseItem struct {
	ID        string `json:"id"`
	CallID    string `json:"call_id"`
	Type      string `json:"type"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Input     string `json:"input"`
	Arguments string `json:"arguments"`
}

// Compare protocol fields, never prose claiming the tool was called. Namespaced
// and bare tool names are accepted; an explicitly wrong namespace is not.
func (item toolUseItem) named(namespace, name string) bool {
	return (item.Namespace == "" || item.Namespace == namespace) && (item.Name == name || item.Name == namespace+"."+name)
}

func subParseGeminiToolUse(start time.Time, model, key string, body io.Reader, out *subProbe) subProbe {
	type functionCall struct {
		valid bool
	}
	calls := map[string]functionCall{}
	var responseModel json.RawMessage
	var completed, failed bool
	var data strings.Builder
	var eventName string
	consume := func() bool {
		payload := strings.TrimSpace(data.String())
		data.Reset()
		name := eventName
		eventName = ""
		if payload == "" || payload == "[DONE]" {
			return false
		}
		if name == "error" {
			out.Message = "Gemini Function Calling 流返回错误"
			failed = true
			return true
		}
		var event struct {
			Model    json.RawMessage `json:"modelVersion"`
			ID       string          `json:"responseId"`
			Error    json.RawMessage `json:"error"`
			Feedback struct {
				BlockReason string `json:"blockReason"`
			} `json:"promptFeedback"`
			Candidates []struct {
				FinishReason string `json:"finishReason"`
				Content      struct {
					Parts []struct {
						FunctionCall *struct {
							Name string         `json:"name"`
							Args map[string]any `json:"args"`
						} `json:"functionCall"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if json.Unmarshal([]byte(payload), &event) != nil {
			out.Message = "Gemini Function Calling 流事件格式无效"
			failed = true
			return true
		}
		if (len(event.Error) > 0 && string(event.Error) != "null") || event.Feedback.BlockReason != "" {
			out.Message = "Gemini Function Calling 响应失败或被拦截"
			failed = true
			return true
		}
		if len(event.Model) > 0 {
			responseModel = event.Model
		}
		if id := subSafeRequestID(event.ID, key); id != "" {
			out.addRequestIDs(id)
		}
		if len(event.Candidates) > 0 && out.ResponseCreatedMS == nil {
			ms := time.Since(start).Milliseconds()
			out.ResponseCreatedMS = &ms
		}
		for _, candidate := range event.Candidates {
			if candidate.FinishReason != "" {
				if candidate.FinishReason != "STOP" {
					out.Message = "Gemini Function Calling 响应未正常完成"
					failed = true
					return true
				}
				completed = true
			}
			for _, part := range candidate.Content.Parts {
				if part.FunctionCall == nil {
					continue
				}
				call := part.FunctionCall
				valid := call.Name == "probe_tool" && len(call.Args) == 1 && call.Args["marker"] == "TOOL_PROBE_OK"
				identity := mustJSON(map[string]any{"name": call.Name, "args": call.Args})
				calls[identity] = functionCall{valid: valid}
				out.toolCalls = true
			}
		}
		return false
	}
	limited := &io.LimitedReader{R: body, N: (2 << 20) + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), 512<<10)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if consume() {
				return *out
			}
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(line[6:])
		}
		if strings.HasPrefix(line, "data:") {
			data.WriteString(strings.TrimPrefix(line[5:], " "))
			data.WriteByte('\n')
			if data.Len() > 512<<10 {
				out.Message = "Gemini Function Calling 事件超出大小限制"
				return *out
			}
		}
	}
	if scanner.Err() != nil || limited.N == 0 {
		out.Message = "Gemini Function Calling 流无效或超出大小限制"
		return *out
	}
	if data.Len() > 0 && consume() {
		return *out
	}
	if failed || !completed {
		if out.Message == "" {
			out.Message = "Gemini Function Calling 流中断或缺少完成标记"
		}
		return *out
	}
	out.ResponseModel, out.ModelMatch = subCompareModel(model, responseModel)
	if key != "" {
		out.ResponseModel = strings.ReplaceAll(out.ResponseModel, key, "[redacted]")
	}
	out.Status = "unsupported"
	out.Message = "Gemini 响应已完成，但未返回唯一且参数正确的 functionCall(probe_tool)"
	if len(calls) == 1 {
		for _, call := range calls {
			if call.valid {
				out.Status = "supported"
				out.Message = "已返回有效 Gemini functionCall(probe_tool) 和指定参数，未执行任何工具代码"
				out.Text = "TOOL_PROBE_OK"
			}
		}
	}
	return *out
}

func subProbeToolUse(ctx context.Context, client *http.Client, base, key, model string) (out subProbe) {
	if !subToolUseSupportedModel(model) {
		return subProbe{RequestedModel: model, Status: "not_applicable", Message: "仅检测支持的 GPT、Codex 或 Gemini 模型"}
	}
	start := time.Now()
	protocol := subModelProtocol(model)
	mode := "tool-use"
	if protocol == "gemini" {
		mode = "tool-use-gemini"
	}
	out = subProbe{ID: "subtools-" + randomID(), StartedAt: start.Unix(), RequestedModel: model, Protocol: protocol, Status: "error", ModelMatch: "unavailable"}
	out.RequestIDs = []string{out.ID, "local:" + out.ID}
	defer func() { out.Duration = time.Since(start).Milliseconds() }()
	req, err := newProbeRequest(ctx, base, key, model, mode, "say test", out.ID)
	if err != nil {
		out.Message = "站点地址无效"
		return
	}
	out.CurlToken = captureProbeCurl(ctx, client, req)
	resp, err := client.Do(req)
	if err != nil {
		if applySiteProbeRejection(&out, err) {
			return
		}
		out.Message = "连接失败或 Tool use 检测超时"
		return
	}
	defer resp.Body.Close()
	out.HTTPStatus = resp.StatusCode
	if values := resp.Header.Values("X-Oneapi-Request-Id"); len(values) == 1 {
		if id := subSafeRequestID(values[0], key); id != "" {
			out.addRequestIDs("newapi:" + id)
		}
	}
	for _, header := range []string{"X-Client-Request-ID", "X-Request-ID", "Request-ID"} {
		if id := subSafeRequestID(resp.Header.Get(header), key); id != "" {
			out.addRequestIDs(id, "client:"+id, "local:"+id)
		}
	}
	if resp.StatusCode != 200 {
		out.Message = fmt.Sprintf("Tool use 请求返回 HTTP %d，无法确认工具兼容性", resp.StatusCode)
		// Only explicit protocol rejection is evidence of incompatibility. An
		// arbitrary 400/404 can also be a model, balance or routing failure.
		if resp.StatusCode == 400 || resp.StatusCode == 422 {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			var problem struct {
				Error struct {
					Code    json.RawMessage `json:"code"`
					Param   string          `json:"param"`
					Message string          `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(raw, &problem) == nil {
				e := problem.Error
				param := strings.ToLower(e.Param)
				message := strings.ToLower(e.Message)
				toolParam := param == "tools" || strings.HasPrefix(param, "tools.") || strings.Contains(param, "additional_tools") || strings.Contains(message, "additional_tools") || strings.Contains(message, "custom tool")
				if protocol == "gemini" {
					toolParam = strings.Contains(message, "function") || strings.Contains(message, "tool") || strings.Contains(param, "tool")
				}
				code := strings.Trim(string(e.Code), `"`)
				rejected := code == "unsupported_parameter" || code == "unsupported_value" || strings.Contains(message, "not supported") || strings.Contains(message, "unsupported") || strings.Contains(message, "unknown parameter") || strings.Contains(message, "not enabled") || strings.Contains(message, "does not support")
				if toolParam && rejected {
					out.Status = "unsupported"
					out.Message = "上游明确拒绝当前模型的工具调用协议"
				}
			}
		}
		return
	}
	if !strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		out.Message = "未返回 Tool use SSE 响应"
		return
	}
	if protocol == "gemini" {
		return subParseGeminiToolUse(start, model, key, resp.Body, &out)
	}
	items := map[string]toolUseItem{}
	add := func(item toolUseItem) bool {
		if item.Type != "custom_tool_call" && item.Type != "function_call" {
			return true
		}
		identity := item.CallID
		if identity != "" {
			item.ID = ""
		} // done and completed may differ only in item metadata.
		if identity == "" {
			identity = item.ID
		}
		if identity == "" {
			identity = mustJSON(item)
		}
		if previous, ok := items[identity]; ok && previous != item {
			out.Message = "工具调用事件前后不一致"
			return false
		}
		if len(items) >= 32 {
			out.Message = "工具调用数量超出检测限制"
			return false
		}
		items[identity] = item
		return true
	}
	var data strings.Builder
	var eventName string
	consume := func() bool {
		payload := strings.TrimSpace(data.String())
		data.Reset()
		name := eventName
		eventName = ""
		if payload == "" || payload == "[DONE]" {
			return false
		}
		var event struct {
			Type     string      `json:"type"`
			Item     toolUseItem `json:"item"`
			Response struct {
				ID     string          `json:"id"`
				Model  json.RawMessage `json:"model"`
				Status string          `json:"status"`
				Error  json.RawMessage `json:"error"`
				Output []toolUseItem   `json:"output"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(payload), &event) != nil {
			out.Message = "Tool use 流式事件格式无效"
			return true
		}
		if event.Type == "" {
			event.Type = name
		}
		if id := subSafeRequestID(event.Response.ID, key); id != "" {
			out.addRequestIDs(id)
		}
		switch event.Type {
		case "response.created":
			if out.ResponseCreatedMS == nil {
				ms := time.Since(start).Milliseconds()
				out.ResponseCreatedMS = &ms
			}
		case "response.output_item.done":
			if !add(event.Item) {
				return true
			}
		case "error", "response.failed", "response.incomplete":
			out.Message = "Tool use 响应失败或未完成，无法确认工具兼容性"
			return true
		case "response.completed":
			if event.Response.Status != "completed" || (len(event.Response.Error) > 0 && string(event.Response.Error) != "null") {
				out.Message = "Tool use 响应未完整完成"
				return true
			}
			for _, item := range event.Response.Output {
				if !add(item) {
					return true
				}
			}
			out.ResponseModel, out.ModelMatch = subCompareModel(model, event.Response.Model)
			if key != "" {
				out.ResponseModel = strings.ReplaceAll(out.ResponseModel, key, "[redacted]")
			}
			out.Status = "unsupported"
			out.Message = "响应已完成，但未返回指定的 custom_tool_call(exec)；本次 Tool use 探针未通过"
			for _, item := range items {
				if len(items) == 1 && item.Type == "custom_tool_call" && item.named("functions", "exec") && strings.TrimSpace(item.CallID) != "" && strings.TrimSpace(item.Input) == `text("TOOL_PROBE_OK");` {
					out.Status = "supported"
					out.Message = "已返回有效 custom_tool_call(exec) 和指定输入；未执行任何工具代码"
					out.Text = `text("TOOL_PROBE_OK");`
					return true
				}
				if item.Type == "function_call" && item.named("mcp__cua_repl", "js") {
					var args struct {
						Code string `json:"code"`
					}
					if json.Unmarshal([]byte(item.Arguments), &args) == nil && args.Code == "NO_EXEC" {
						out.Message = "已提供 exec，但响应返回 NO_EXEC；本次 Tool use 探针未通过"
						out.Text = "NO_EXEC"
					}
				}
			}
			return true
		}
		return false
	}
	limited := &io.LimitedReader{R: resp.Body, N: (2 << 20) + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), 512<<10)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if consume() {
				return
			}
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(line[6:])
		}
		if strings.HasPrefix(line, "data:") {
			data.WriteString(strings.TrimPrefix(line[5:], " "))
			data.WriteByte('\n')
			if data.Len() > 512<<10 {
				out.Message = "Tool use 事件过大"
				return
			}
		}
	}
	if scanner.Err() == nil && limited.N > 0 && data.Len() > 0 && consume() {
		return
	}
	out.Message = "Tool use 流中断、超出大小限制或缺少完成事件"
	return
}

func (s *Service) subToolUseCheck(w http.ResponseWriter, r *http.Request) {
	s.subQueueChecksKind(w, r, "tool_use")
}
