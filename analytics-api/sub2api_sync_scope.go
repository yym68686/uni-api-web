package main

import (
	"context"
)

type subSyncScopeKey struct{}
type siteModelCheckScopeKey struct{}

func (s *Service) scopeSiteModelCheck(ctx context.Context, account, run string) (context.Context, error) {
	rows, err := s.control.db.QueryContext(ctx, `SELECT group_id,model FROM console_sub_models
 WHERE account_id=$1 AND (state='queued' OR $2<>'' AND sync_run_id=$2)`, account, run)
	if err != nil {
		return ctx, err
	}
	defer rows.Close()
	groups := map[int64][]string{}
	for rows.Next() {
		var group int64
		var model string
		if err := rows.Scan(&group, &model); err != nil {
			return ctx, err
		}
		groups[group] = append(groups[group], model)
	}
	return context.WithValue(ctx, siteModelCheckScopeKey{}, groups), rows.Err()
}

func siteModelCheckScope(ctx context.Context, group int64) ([]string, bool) {
	groups, ok := ctx.Value(siteModelCheckScopeKey{}).(map[int64][]string)
	return groups[group], ok
}

func siteCapabilityScope(ctx context.Context, group int64) context.Context {
	if models, ok := siteModelCheckScope(ctx, group); ok {
		return withSubSyncModels(ctx, models)
	}
	return ctx
}

func subSyncMetadataOnly(ctx context.Context) bool {
	models, scoped := ctx.Value(subSyncScopeKey{}).([]string)
	return scoped && models != nil && len(models) == 0
}

// The durable sync task captures the checkbox selection at submission time.
// The worker normalizes a missing legacy scope to metadata-only at claim.
func withSubSyncModels(ctx context.Context, models []string) context.Context {
	return context.WithValue(ctx, subSyncScopeKey{}, models)
}

func subSyncScopeModels(ctx context.Context) []string {
	models, _ := ctx.Value(subSyncScopeKey{}).([]string)
	return models
}

func subSyncIncludesModel(ctx context.Context, model string) bool {
	models, scoped := ctx.Value(subSyncScopeKey{}).([]string)
	if !scoped {
		return true
	}
	for _, selected := range models {
		if model == selected {
			return true
		}
	}
	return false
}

// Initial account synchronization carries the model selection submitted by
// the user, while a manual model check carries a per-group queue snapshot.
// Speed-tier probes are billable, so run them only for models explicitly
// selected in one of those scopes; an unscoped legacy sync must not expand
// into extra requests.
func subTierProbeSelected(ctx context.Context, group int64, model string) bool {
	if models, scoped := siteModelCheckScope(ctx, group); scoped {
		for _, selected := range models {
			if selected == model {
				return true
			}
		}
		return false
	}
	models, scoped := ctx.Value(subSyncScopeKey{}).([]string)
	if !scoped {
		return false
	}
	for _, selected := range models {
		if selected == model {
			return true
		}
	}
	return false
}

func subSyncModelResults(ctx context.Context, models []subModelResult) []subModelResult {
	out := make([]subModelResult, 0, len(models))
	for _, model := range models {
		if subSyncIncludesModel(ctx, model.Model) {
			out = append(out, model)
		}
	}
	return out
}

func subCapabilityPhase(phase string) bool {
	return phase == "capabilities" || phase == "compaction" || phase == "tool_use"
}

// Only successful models in this sync can trigger capability probes. Gemini
// qualifies for Tool use, while GPT and Codex qualify for both checks.
func (s *Service) subQueueSyncCapabilities(ctx context.Context, id, job string) error {
	geminiModels := []string{}
	for _, model := range subModels {
		if subModelProtocol(model) == "gemini" {
			geminiModels = append(geminiModels, model)
		}
	}
	// Publish both queues atomically. A resumed job never requeues finished
	// or uncertain work. An older checkpoint may already have queued one kind.
	_, err := s.subProbeWrite(ctx, `WITH previous AS (
 SELECT id,sync_phase FROM console_sub_accounts
 WHERE id=$1 AND job_id=$2 AND state='running' AND sync_lease_until>clock_timestamp()
 AND sync_phase<>'capabilities' FOR UPDATE
 ), advanced AS (
 UPDATE console_sub_accounts a SET sync_phase='capabilities'
 FROM previous p WHERE a.id=p.id
 RETURNING a.id,a.owner,a.sync_models,a.sync_run_id,p.sync_phase AS old_phase
 ), eligible AS (
 SELECT a.id,t.group_id,a.old_phase,a.sync_models IS NULL AS unscoped,
   COALESCE(bool_or(m.model LIKE 'gpt%' OR m.model LIKE 'codex%'),false) AS compaction,
   COALESCE(bool_or($3::jsonb ? m.model),false) AS gemini_tools
 FROM advanced a JOIN console_sub_targets t ON t.account_id=a.id
 LEFT JOIN console_sub_models m ON m.account_id=t.account_id AND m.group_id=t.group_id AND a.sync_models ? m.model
 AND (a.sync_run_id='' OR m.sync_run_id=a.sync_run_id)
 AND m.state='done' AND m.result->'availability'->>'status'='success'
 WHERE t.active AND t.state='done' AND a.old_phase<>'tool_use'
 AND NOT EXISTS(SELECT 1 FROM console_channel_detection_settings d WHERE d.owner=a.owner AND d.account_id=t.account_id AND d.group_id=t.group_id)
 GROUP BY a.id,t.group_id,a.old_phase,a.sync_models IS NULL
 ) UPDATE console_sub_targets t SET
 compaction_state=CASE WHEN e.old_phase<>'compaction' AND (e.unscoped OR e.compaction) THEN 'queued' ELSE t.compaction_state END,
 tool_use_state='queued'
 FROM eligible e WHERE t.account_id=e.id AND t.group_id=e.group_id AND (e.unscoped OR e.compaction OR e.gemini_tools)`, id, job, mustJSON(geminiModels))
	return err
}
