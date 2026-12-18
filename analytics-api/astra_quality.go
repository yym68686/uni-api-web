package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	astraQueueState    = "quality_queued"
	astraBatchLimit    = 500
	astraQualityPath   = "/v1/model-quality-checks"
	astraQualityPath63 = astraQualityPath + "/" + astraQualityModel63
)

func astraModelQuality(model string) bool {
	return model == astraQualityModel || model == astraQualityModel63
}

func astraQualityRequestModel(r *http.Request) string {
	if r.URL.Path == astraQualityPath63 {
		return astraQualityModel63
	}
	return astraQualityModel
}

type astraQualityTarget struct {
	Source   string `json:"source_id"`
	Provider string `json:"provider"`
}

type astraQualityRow struct {
	astraQualityTarget
	State   string         `json:"state"`
	Message string         `json:"message,omitempty"`
	Result  *ChannelCheck  `json:"result,omitempty"`
	History qualitySummary `json:"history"`
}

// This endpoint is deliberately distinct from the synchronous legacy probe:
// a previous analytics replica must not interpret an ASTRA 6.2 click as a
// request to run the legacy test during a rolling release.
func (s *Service) queueAstraQuality(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Manual  bool                 `json:"manual"`
		Targets []astraQualityTarget `json:"targets"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 512<<10)
	if !decodeConfiguration(w, r, &in) {
		return
	}
	if len(in.Targets) == 0 || len(in.Targets) > astraBatchLimit || in.Manual && len(in.Targets) != 1 {
		http.Error(w, "请选择 1–500 个渠道；手动复检仅接受一个渠道", 400)
		return
	}
	owner, err := s.controlUser(r)
	if err != nil {
		http.Error(w, "login required", 401)
		return
	}
	disabled, _, err := readDisabledDetection(r.Context(), s.control.db, owner)
	if err != nil {
		http.Error(w, "检测开关读取失败", 503)
		return
	}
	sources := map[string]string{}
	targets := map[astraQualityTarget]bool{}
	for _, t := range in.Targets {
		if t.Source == "" || len(t.Source) > 256 || !validProbeModel(t.Provider) || strings.Contains(t.Provider, "/") {
			http.Error(w, "无效来源或渠道", 400)
			return
		}
		if !in.Manual && disabled[(detectionTarget{Source: t.Source, Provider: t.Provider}).scope()] {
			continue
		}
		if _, exists := sources[t.Source]; !exists {
			src, err := s.control.source(r.Context(), t.Source)
			if err != nil {
				http.Error(w, "来源不存在或暂不可用", 404)
				return
			}
			sources[t.Source] = astraSourceTarget(src)
		}
		targets[t] = true
	}
	ordered := make([]astraQualityTarget, 0, len(targets))
	for t := range targets {
		ordered = append(ordered, t)
	}
	// Concurrent batches lock rows in the same order.
	slices.SortFunc(ordered, func(a, b astraQualityTarget) int {
		if order := strings.Compare(a.Source, b.Source); order != 0 {
			return order
		}
		return strings.Compare(a.Provider, b.Provider)
	})
	tx, err := s.control.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "检测队列暂不可用", 503)
		return
	}
	defer tx.Rollback()
	var queued int64
	for _, t := range ordered {
		result, err := tx.ExecContext(r.Context(), `INSERT INTO console_configured_checks(source_id,provider,kind,model,source_target,owner,state)
 VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(source_id,provider,kind,model) DO UPDATE SET
 source_target=excluded.source_target,owner=excluded.owner,state=excluded.state,message='',deadline=NULL,updated_at=now()
 WHERE console_configured_checks.state NOT IN ($7,'running') OR console_configured_checks.deadline<now()`,
			t.Source, t.Provider, astraQualityRule, astraQualityRequestModel(r), sources[t.Source], owner, astraQueueState)
		if err != nil {
			http.Error(w, "检测入队失败，请刷新核对状态", 503)
			return
		}
		count, _ := result.RowsAffected()
		queued += count
	}
	if tx.Commit() != nil {
		http.Error(w, "检测提交状态未确认，请刷新核对", 503)
		return
	}
	writeJSON(w, 202, map[string]any{"queued": queued, "skipped": len(in.Targets) - int(queued)})
}

func astraSourceTarget(src controlSource) string {
	return tokenHash(controlTarget(src) + "\x00" + src.ConfigKey)
}

func (s *Service) astraQuality(w http.ResponseWriter, r *http.Request) {
	model := astraQualityRequestModel(r)
	rows, err := s.control.db.QueryContext(r.Context(), `WITH history AS MATERIALIZED (
 SELECT id,source_id,provider,checked_at,verdict,successful,deadline FROM console_model_quality_history WHERE model=$1 AND rule=$2
 ), totals AS (
 SELECT source_id,provider,count(*) total,count(*) FILTER(WHERE successful) successful,
 count(*) FILTER(WHERE successful AND verdict='pass') passed FROM history GROUP BY source_id,provider
 ), latest AS (
 SELECT DISTINCT ON(source_id,provider) source_id,provider,id,checked_at,verdict FROM history
 WHERE verdict<>'running' OR deadline<now() ORDER BY source_id,provider,id DESC
 )
 SELECT c.source_id,c.provider,CASE WHEN c.state=$3 THEN 'queued' WHEN c.state='running' AND c.deadline<now() THEN 'interrupted' ELSE c.state END,c.message,
 COALESCE(t.total,0),COALESCE(t.successful,0),COALESCE(t.passed,0),
 h.result,l.checked_at,l.verdict
 FROM console_configured_checks c JOIN console_sources s ON s.id=c.source_id AND s.enabled
 LEFT JOIN totals t ON t.source_id=c.source_id AND t.provider=c.provider
 LEFT JOIN latest l ON l.source_id=c.source_id AND l.provider=c.provider
 LEFT JOIN console_model_quality_history h ON h.id=l.id
 WHERE c.kind=$2 AND c.model=$1 ORDER BY c.source_id,c.provider`, model, astraQualityRule, astraQueueState)
	if err != nil {
		http.Error(w, "检测记录暂不可用", 503)
		return
	}
	defer rows.Close()
	data := []astraQualityRow{}
	for rows.Next() {
		var item astraQualityRow
		var raw []byte
		var checkedAt sql.NullInt64
		var verdict sql.NullString
		if err = rows.Scan(&item.Source, &item.Provider, &item.State, &item.Message, &item.History.Total, &item.History.Successful, &item.History.Passed, &raw, &checkedAt, &verdict); err != nil {
			break
		}
		if verdict.Valid {
			check := ChannelCheck{SourceID: item.Source, Provider: item.Provider, Model: model, CheckedAt: checkedAt.Int64, Verdict: "interrupted", Message: "检测中断，请重新检测"}
			if verdict.String != "running" {
				if err = json.Unmarshal(raw, &check); err != nil {
					break
				}
			}
			check.History = &item.History
			item.Result = &check
		}
		data = append(data, item)
	}
	if err != nil || rows.Err() != nil {
		http.Error(w, "检测记录暂不可用", 503)
		return
	}
	writeJSON(w, 200, map[string]any{"data": data, "reference": astraShapeReference})
}

type astraQualityJob struct {
	astraQualityTarget
	model, target, run string
}

func (s *Service) claimAstraQuality(ctx context.Context) ([]astraQualityJob, error) {
	// Keep the original durable queue state across rollouts. Old and new
	// replicas can both poll safely; only the replica that claims a row runs it.
	rows, err := s.control.db.QueryContext(ctx, `WITH expired AS (
 SELECT source_id,provider,model FROM console_configured_checks
 WHERE kind=$1 AND model IN ($2,$4) AND state='running' AND deadline<now() FOR UPDATE SKIP LOCKED
 ), interrupted AS (
 UPDATE console_configured_checks c SET state='interrupted',message='检测中断，请重新检测'
 FROM expired e WHERE (c.source_id,c.provider,c.kind,c.model)=(e.source_id,e.provider,$1,e.model)
 ), jobs AS (
 SELECT source_id,provider,model FROM console_configured_checks WHERE kind=$1 AND model IN ($2,$4) AND state=$3
 FOR UPDATE SKIP LOCKED
 ) UPDATE console_configured_checks c
 SET state='running',run_id=gen_random_uuid()::text,deadline=now()+interval '210 seconds'
 FROM jobs j WHERE (c.source_id,c.provider,c.kind,c.model)=(j.source_id,j.provider,$1,j.model)
 RETURNING c.source_id,c.provider,c.model,c.source_target,c.run_id`, astraQualityRule, astraQualityModel, astraQueueState, astraQualityModel63)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []astraQualityJob
	for rows.Next() {
		var job astraQualityJob
		if err := rows.Scan(&job.Source, &job.Provider, &job.model, &job.target, &job.run); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (s *Service) astraQualityLoop(ctx context.Context) {
	var running sync.WaitGroup
	defer running.Wait()
	log.Print("astra_quality dispatcher ready")
	for ctx.Err() == nil {
		jobs, err := s.claimAstraQuality(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("astra_quality claim failed class=%s", databaseErrorClass(err))
		}
		if err == nil && len(jobs) > 0 {
			log.Printf("astra_quality dispatch jobs=%d", len(jobs))
			// Share the model's inventory within this claim, not across models or config revisions.
			type scope struct{ source, target, model string }
			preflights := make(map[scope]astraQualityPreflight)
			for _, job := range jobs {
				key := scope{job.Source, job.target, job.model}
				preflight := preflights[key]
				if preflight == nil {
					preflight = sync.OnceValues(func() (astraQualityRoutes, string) {
						preCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
						defer cancel()
						src, err := s.control.source(preCtx, key.source)
						if err != nil || astraSourceTarget(src) != key.target {
							return astraQualityRoutes{}, "来源已变更或暂不可用，请刷新后重新检测"
						}
						return loadAstraQualityRoutes(preCtx, src, key.model)
					})
					preflights[key] = preflight
				}
				running.Add(1)
				go func() {
					defer running.Done()
					s.executeAstraQuality(ctx, job, preflight)
				}()
			}
		}
		// Poll for commits from any replica while existing probes are still
		// receiving replies. Nothing below waits for a probe slot.
		if !waitStartup(ctx, time.Second) {
			return
		}
	}
}

func (s *Service) executeAstraQuality(parent context.Context, job astraQualityJob, preflight astraQualityPreflight) {
	ctx, cancel := context.WithTimeout(parent, 180*time.Second)
	defer cancel()
	state, message := s.runAstraQualityJob(ctx, parent, job, preflight)
	c := configuredCheck{Source: job.Source, Provider: job.Provider, Kind: astraQualityRule, Model: job.model}
	s.finishConfiguredCheck(parent, c, job.run, state, message, nil)
}

func (s *Service) runAstraQualityJob(ctx, worker context.Context, job astraQualityJob, preflight astraQualityPreflight) (string, string) {
	_, err := s.control.db.ExecContext(ctx, `INSERT INTO console_model_quality_history
 (check_id,source_id,provider,model,rule,checked_at,deadline)
 VALUES($1,$2,$3,$4,$5,$6,now()+interval '210 seconds')`,
		job.run, job.Source, job.Provider, job.model, astraQualityRule, time.Now().Unix())
	if err != nil {
		return "error", "检测历史保存失败，未发起请求"
	}
	start := time.Now()
	out := runAstraQuality(ctx, job.astraQualityTarget, job.model, preflight)
	out.CheckedAt = time.Now().Unix()
	out.DurationMS = time.Since(start).Milliseconds()
	if worker.Err() != nil && out.Verdict == "error" {
		out.Verdict, out.Message = "interrupted", "检测中断，请重新检测"
	}
	save, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.control.db.ExecContext(save, `UPDATE console_model_quality_history
 SET verdict=$2,successful=$3,checked_at=$4,result=$5 WHERE check_id=$1 AND verdict='running'`,
		job.run, out.Verdict, out.Verdict == "pass" || out.Verdict == "fail", out.CheckedAt, mustJSON(out)); err != nil {
		log.Printf("quality history save failed class=%s", databaseErrorClass(err))
		return "error", "检测结果保存未确认，请刷新核对"
	}
	return "done", ""
}

func astraGatewayRouteMiss(reader io.Reader, model string) bool {
	var response struct {
		Error json.RawMessage `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(reader, 4096)).Decode(&response) != nil {
		return false
	}
	var text string
	if json.Unmarshal(response.Error, &text) != nil {
		var problem struct{ Message string }
		_ = json.Unmarshal(response.Error, &problem)
		text = problem.Message
	}
	return text == "No available providers at the moment: "+model
}

// The inventory includes advertised models even when provider rules make this
// particular standard request ineligible. Read authoritative effective settings
// before billing instead of guessing eligibility from an upstream 404 message.
func astraRouteRestriction(ctx context.Context, src controlSource, provider string) string {
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	src.Key = managedRuntimeCredential(src)
	data, _, err := subGateway(probe, src, "GET", "/v1/channel-settings?"+url.Values{"provider": {provider}}.Encode(), nil)
	var config struct {
		OnlyRequestTypes []string `json:"only_request_types"`
		Preferences      struct {
			AcceleratedOnly bool `json:"ultrafast_only"`
		} `json:"preferences"`
	}
	if err != nil || data["provider"] != provider || data["conflict"] != nil || decodeMap(data["effective"], &config) != nil {
		return ""
	}
	if len(config.OnlyRequestTypes) > 0 {
		return "渠道仅接受指定请求类型，本次未发起请求"
	}
	if config.Preferences.AcceleratedOnly {
		return "渠道仅接受加速档请求，本次未发起请求"
	}
	return ""
}

var astraQualityHTTP = &http.Client{Timeout: 120 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type astraQualityRoutes struct {
	source    controlSource
	providers map[string]bool
}

type astraQualityPreflight func() (astraQualityRoutes, string)

func loadAstraQualityRoutes(ctx context.Context, src controlSource, model string) (astraQualityRoutes, string) {
	// Configuration credentials can read settings, but the gateway only
	// authorizes targeted inference with the source's observation credential.
	inspection := src
	inspection.Key = managedRuntimeCredential(src)
	if inspection.Key == "" {
		return astraQualityRoutes{}, "无法读取来源配置凭据，未发起请求"
	}
	runtime, _, err := subGateway(ctx, inspection, "GET", "/v1/observability/runtime", nil)
	var caps struct {
		Targeted bool `json:"targeted_responses"`
	}
	if err != nil || decodeMap(runtime["capabilities"], &caps) != nil || !caps.Targeted {
		return astraQualityRoutes{}, "无法确认来源支持渠道定向检测，未发起请求"
	}
	catalog, _, err := fetchSource(ctx, inspection, "/v1/model-channels", url.Values{"endpoint": {"/v1/responses"}, "stream": {"true"}, "model": {model}, "scope": {"internal"}})
	var channels []struct{ Provider, Model string }
	if err != nil || decodeMap(catalog["data"], &channels) != nil {
		return astraQualityRoutes{}, "渠道模型列表暂不可用，未发起请求"
	}
	providers := make(map[string]bool, len(channels))
	for _, c := range channels {
		if c.Model == model {
			providers[c.Provider] = true
		}
	}
	return astraQualityRoutes{source: src, providers: providers}, ""
}

func runAstraQuality(ctx context.Context, target astraQualityTarget, model string, preflight astraQualityPreflight) ChannelCheck {
	provider := target.Provider
	out := ChannelCheck{SourceID: target.Source, Provider: provider, Model: model, Verdict: "error"}
	body := astraQualityBody
	if model == astraQualityModel63 {
		body = astraQualityBody63
	} else if model != astraQualityModel {
		out.Message = "无效检测模型，未发起请求"
		return out
	}
	routes, message := preflight()
	if message != "" {
		out.Message = message
		return out
	}
	if !routes.providers[provider] {
		out.Verdict, out.Message = "not_applicable", "渠道未配置此模型，未发起请求"
		return out
	}
	src := routes.source
	if message := astraRouteRestriction(ctx, src, provider); message != "" {
		out.Verdict, out.Message = "not_applicable", message
		return out
	}
	probe := subProbeResponses(ctx, astraQualityHTTP, src.Key, model, true, func(id string) (*http.Request, error) {
		out.RequestID = id
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, src.Base+"/v1/responses", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		// Don't let the transport replay a paid POST on a stale connection.
		req.GetBody = nil
		req.Header.Set("Authorization", "Bearer "+src.Key)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("X-Uni-API-Provider", provider)
		req.Header.Set("X-Request-ID", id)
		return req, nil
	})
	out.Message = probe.Message
	out.StreamSignals = probe.streamSignals
	if out.StreamSignals != nil {
		out.StreamSignals.Requested098 = astraRequested098
	}
	switch probe.Status {
	case "not_applicable":
		out.Verdict = "not_applicable"
	case "inconclusive":
		out.Verdict = "inconclusive"
	case "success":
		evidence := scoreAstraShape(probe.Text)
		out.Text, out.Shape = evidence.Art, &evidence
		out.Verdict = "fail"
		switch {
		case probe.toolCalls:
			out.Message = "回复包含工具调用"
		case evidence.OnlyHash && evidence.Score >= astraShapeCutoff:
			out.Verdict = "pass"
		default:
			out.Message = astraShapeBelowThreshold
		}
	}
	if out.Message == "" && out.Verdict != "pass" {
		out.Message = fmt.Sprintf("无法判定检测结果（HTTP %d）", probe.HTTPStatus)
	}
	return out
}
