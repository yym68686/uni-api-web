package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Legacy results prove only their named model. A group summary is never copied
// to siblings. Keep each completed result if a later model fails or is stopped.
func toolUseModelResults(saved *subCapabilityResult) map[string]*subCapabilityResult {
	out := map[string]*subCapabilityResult{}
	if saved == nil {
		return out
	}
	for _, m := range saved.Models {
		if m.Result != nil {
			out[m.Model] = m.Result
		}
	}
	if len(saved.Models) == 0 && saved.Model != "" {
		out[saved.Model] = saved
	}
	return out
}

func summarizeToolUse(models []subToolUseModel) subCapabilityResult {
	out := subCapabilityResult{Status: "supported", Models: models, Attempts: []subProbe{}, CheckedAt: time.Now().Unix()}
	passed, failed, unknown := 0, 0, 0
	for _, m := range models {
		if m.Result != nil {
			out.Attempts = append(out.Attempts, m.Result.Attempts...)
		}
		if m.State != "done" || m.Result == nil {
			unknown++
			continue
		}
		switch m.Result.Status {
		case "supported":
			passed++
		case "unsupported":
			failed++
		default:
			unknown++
		}
	}
	if unknown > 0 || len(models) == 0 {
		out.Status = "error"
	}
	if failed > 0 {
		out.Status = "unsupported"
	}
	out.Message = fmt.Sprintf("%d/%d 个可用模型支持工具调用；%d 个不支持，%d 个未完成或检测失败", passed, len(models), failed, unknown)
	if len(models) == 0 {
		out.Message = "没有已检测可用的 GPT、Codex 或 Gemini 模型，请先运行模型检测"
	}
	return out
}

func subToolUseModels(models []subModelResult) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, model := range models {
		if subToolUseSupportedModel(model.Model) && model.State == "done" && model.Result != nil && model.Result.Availability.Status == "success" && !seen[model.Model] {
			out = append(out, model.Model)
			seen[model.Model] = true
		}
	}
	rank := func(model string) int {
		if model == "gpt-5.6-terra" {
			return 0
		}
		if strings.HasPrefix(model, "gpt-") {
			return 1
		}
		if subModelProtocol(model) == "responses" {
			return 2
		}
		return 3
	}
	sort.SliceStable(out, func(i, j int) bool {
		if rank(out[i]) != rank(out[j]) {
			return rank(out[i]) < rank(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

func (s *Service) subTestAllModelTools(ctx context.Context, id, base, job string, pool *siteCapabilityPool) error {
	ctx = withProbeCurl(ctx, s.control, probeCurlScope{Account: id})
	rows, err := s.control.db.QueryContext(ctx, `SELECT group_id,encrypted_key,remote_key_id,tool_use,
 COALESCE((SELECT jsonb_agg(jsonb_build_object('model',m.model,'state',m.state,'result',m.result)) FROM console_sub_models m WHERE m.account_id=t.account_id AND m.group_id=t.group_id),'[]'::jsonb)
 FROM console_sub_targets t WHERE account_id=$1 AND active AND tool_use_state='queued' ORDER BY group_id`, id)
	if err != nil {
		return err
	}
	type target struct {
		group, keyID int64
		key          string
		models       []subModelResult
		previous     *subCapabilityResult
	}
	var targets []target
	for rows.Next() {
		var t target
		var raw, previous []byte
		if err = rows.Scan(&t.group, &t.key, &t.keyID, &previous, &raw); err != nil {
			break
		}
		if err = json.Unmarshal(raw, &t.models); err != nil {
			break
		}
		if len(previous) > 0 {
			if err = json.Unmarshal(previous, &t.previous); err != nil {
				break
			}
		}
		targets = append(targets, t)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return err
	}
	run := func(t target) error {
		ctx := siteCapabilityScope(ctx, t.group)
		key, e := s.control.decrypt(t.key)
		if e != nil {
			return errors.New("Tool use 检测 key 无法解密")
		}
		previous := toolUseModelResults(t.previous)
		models := []subToolUseModel{}
		for _, model := range subToolUseModels(subSyncModelResults(ctx, t.models)) {
			models = append(models, subToolUseModel{Model: model, State: "queued", Result: previous[model]})
		}
		expectedState := "queued"
		save := func(state string) error {
			// A scoped sync only replaces selected models. Retain unchecked
			// per-model history without putting it into the probe loop.
			savedModels := append([]subToolUseModel{}, models...)
			if _, scoped := ctx.Value(subSyncScopeKey{}).([]string); scoped && t.previous != nil {
				if len(t.previous.Models) > 0 {
					for _, previousModel := range t.previous.Models {
						if !subSyncIncludesModel(ctx, previousModel.Model) {
							savedModels = append(savedModels, previousModel)
						}
					}
				} else if t.previous.Model != "" && !subSyncIncludesModel(ctx, t.previous.Model) {
					savedModels = append(savedModels, subToolUseModel{Model: t.previous.Model, State: "done", Result: t.previous})
				}
			}
			result := summarizeToolUse(savedModels)
			n, e := s.subProbeWrite(ctx, `UPDATE console_sub_targets SET tool_use_state=$4,tool_use=$5,tool_read_version=tool_read_version+1,
 state=CASE WHEN $4='done' AND state IN ('queued','running') THEN 'done' ELSE state END
 WHERE account_id=$1 AND group_id=$2 AND tool_use_state=$6 AND EXISTS(SELECT 1 FROM console_sub_accounts
 WHERE id=$1 AND job_id=$3 AND state='running' AND (sync_lease_until IS NULL OR sync_lease_until>clock_timestamp()) FOR SHARE)`, id, t.group, job, state, mustJSON(result), expectedState)
			if e != nil {
				return e
			}
			if n != 1 {
				return context.Canceled
			}
			expectedState = state
			return nil
		}
		if e = save("running"); e != nil {
			return e
		}
		client, err := s.siteProbeClient(ctx, subHTTP, id, t.group, job)
		if err != nil {
			return err
		}
		// Network requests can overlap, but updates to this group's result
		// are serialized so a sibling cannot overwrite a completed model.
		var mu sync.Mutex
		var saveErr error
		blocked := false
		start := func(i int) bool {
			mu.Lock()
			defer mu.Unlock()
			if blocked || saveErr != nil || ctx.Err() != nil {
				return false
			}
			models[i].State = "running"
			saveErr = save("running")
			return saveErr == nil
		}
		pool.probe(ctx, len(models), true, func(i int) bool {
			if !start(i) {
				return false
			}
			probeCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
			model := models[i].Model // Model is immutable; State and Result are group-locked.
			probe := subProbeToolUse(probeCtx, client, base, key, model)
			cancel()
			rejected := isSiteBlockedProbe(probe)
			if !rejected && ctx.Err() == nil {
				usage := subResult{Model: model, Availability: probe}
				if s.subQueueUsage(ctx, id, t.group, t.keyID, &usage) == nil {
					probe = usage.Availability
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if saveErr != nil || ctx.Err() != nil {
				return false
			}
			if rejected {
				models[i].State = "interrupted"
				if probe.Status != "unclassified_429" || probe.pause != nil {
					blocked = true
				}
			} else {
				models[i].Result = &subCapabilityResult{Model: model, Status: probe.Status, Message: probe.Message, CheckedAt: time.Now().Unix(), Attempts: []subProbe{probe}}
				models[i].State = "done"
			}
			saveErr = save("running")
			return !blocked && saveErr == nil
		})
		if saveErr != nil {
			return saveErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if blocked {
			for i := range models {
				if models[i].State == "queued" {
					models[i].State = "interrupted"
				}
			}
			return save("interrupted")
		}
		return save("done")
	}
	return runSiteWork(ctx, pool.limit, targets, run)
}
