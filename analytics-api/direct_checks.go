package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"
)

type directJob struct {
	id, identity, kind, model, owner, run string
	full                                  bool
}

func (s *controlStore) directDefinition(encrypted string) (map[string]any, error) {
	raw, err := s.decrypt(encrypted)
	var doc map[string]any
	if err != nil || json.Unmarshal([]byte(raw), &doc) != nil || doc == nil {
		return nil, errors.New("渠道配置无法读取")
	}
	return doc, nil
}

func (j directJob) enqueue(ctx context.Context, tx *sql.Tx, kind, model string, full bool) (int64, error) {
	result, err := tx.ExecContext(ctx, `INSERT INTO console_direct_checks(channel_id,identity,kind,model,full_check)
 VALUES($1,$2,$3,$4,$5) ON CONFLICT(channel_id,identity,kind,model) DO UPDATE SET
 state='queued',message='',deadline=NULL,updated_at=now(),full_check=excluded.full_check
 WHERE console_direct_checks.state NOT IN ('queued','running') OR console_direct_checks.deadline<now()`, j.id, j.identity, kind, model, full)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *Service) directCheckLoop(ctx context.Context) {
	for ctx.Err() == nil {
		did, err := s.runNextDirectCheck(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("direct_check failed class=%s", databaseErrorClass(err))
		}
		if !did || err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
	}
}

// Claim only jobs for the current upstream identity. Never replay an expired
// request automatically. Re-submission explicitly replaces its run id.
func (s *Service) runNextDirectCheck(ctx context.Context) (bool, error) {
	j := directJob{run: randomID()}
	var encrypted string
	err := s.control.db.QueryRowContext(ctx, `WITH job AS (
 SELECT j.channel_id,j.identity,j.kind,j.model,d.encrypted_definition,d.owner
 FROM console_direct_checks j JOIN console_custom_channels d ON d.id=j.channel_id AND d.probe_identity=j.identity
 WHERE j.state='queued' ORDER BY j.updated_at, j.kind<>'model',j.model LIMIT 1 FOR UPDATE OF j SKIP LOCKED)
 UPDATE console_direct_checks c SET state='running',deadline=now()+interval '120 seconds',run_id=$1
 FROM job WHERE (c.channel_id,c.identity,c.kind,c.model)=(job.channel_id,job.identity,job.kind,job.model)
 RETURNING c.channel_id,c.identity,c.kind,c.model,c.full_check,job.owner,job.encrypted_definition`, j.run).Scan(&j.id, &j.identity, &j.kind, &j.model, &j.full, &j.owner, &encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	doc, err := s.control.directDefinition(encrypted)
	var result any
	if err == nil {
		probe, cancel := context.WithTimeout(ctx, 95*time.Second)
		result, err = j.probe(probe, doc)
		cancel()
	}
	state, message, raw := "done", "", mustJSON(redactDirectResult(result, providerKeys(doc["api"])))
	if err != nil {
		state, message = "error", err.Error()
	}
	var total, success, passed int
	out, ok := result.(subResult)
	if ok && out.Verdict != "not_applicable" {
		total = 1
		if out.Quality.Status == "success" {
			success = 1
		}
		if out.Verdict == "pass" {
			passed = 1
		}
	}
	res, err := s.control.db.ExecContext(ctx, `UPDATE console_direct_checks c SET state=$2,message=$3,result=$4,updated_at=now(),deadline=NULL,
 total=total+$5,successful=successful+$6,passed=passed+$7 WHERE run_id=$1 AND state='running'
 AND EXISTS(SELECT 1 FROM console_custom_channels d WHERE d.id=c.channel_id AND d.probe_identity=c.identity)`, j.run, state, message, raw, total, success, passed)
	if err != nil {
		return true, err
	}
	if n, _ := res.RowsAffected(); n > 0 && ok && j.full && out.Availability.Status == "success" && fingerprintModel(j.model) {
		err = enqueueAutomaticFingerprint(ctx, s.control.db, fingerprintTarget{Source: directSource, Provider: customProvider(j.id), Model: j.model}, j.owner)
	}
	return true, err
}

// Scrub upstream-controlled strings before serialization. Replacing bytes in
// the JSON itself can break field names, timestamps and status codes.
func redactDirectResult(result any, keys []string) any {
	clean := func(s string) string {
		for _, key := range keys {
			if key != "" {
				s = strings.ReplaceAll(s, key, "[redacted]")
			}
		}
		return s
	}
	probe := func(p *subProbe) {
		p.Text, p.Message, p.ResponseModel = clean(p.Text), clean(p.Message), clean(p.ResponseModel)
		for i, id := range p.RequestIDs {
			p.RequestIDs[i] = clean(id)
		}
	}
	switch v := result.(type) {
	case subResult:
		probe(&v.Availability)
		probe(&v.Quality)
		return v
	case subCapabilityResult:
		v.Message = clean(v.Message)
		for i := range v.Attempts {
			probe(&v.Attempts[i])
		}
		return v
	case serviceTierResult:
		v.Observed = clean(v.Observed)
		return v
	}
	return result
}

func canProbeDirect(doc map[string]any) bool {
	prefs, _ := doc["preferences"].(map[string]any)
	for _, k := range []string{"headers", "proxy", "proxy_url", "request_headers", "request_body"} {
		if doc[k] != nil || prefs[k] != nil {
			return false
		}
	}
	return true
}

func directEndpoint(doc map[string]any, model string) (protocol, base, key, upstream string) {
	address, _ := doc["base_url"].(string)
	engine, _ := doc["engine"].(string)
	protocol, base = customProbeEndpoint(address, engine)
	if keys := providerKeys(doc["api"]); len(keys) > 0 {
		key = keys[0]
	}
	models, _ := customChannelModels(doc)
	upstream = models[model]
	if upstream == "" {
		upstream = model
	}
	return
}

func (j directJob) probe(ctx context.Context, doc map[string]any) (any, error) {
	protocol, base, key, upstream := directEndpoint(doc, j.model)
	if protocol == "" || !canProbeDirect(doc) {
		return nil, errors.New("此协议或网络配置暂不支持上游直连检测")
	}
	if isChannelCapabilityCheck(j.kind) {
		if protocol != "responses" || !subTierModel(upstream) || !supportsServiceTierProbe(upstream, j.kind) || j.kind == persistentCheck && upstream != persistentModel {
			return nil, errors.New("该模型或协议不适用此检测")
		}
		p := probeSiteTier(ctx, subHTTP, base, key, upstream, j.kind)
		scope := tokenHash(j.identity)
		out := serviceTierResult{Status: p.Status, Observed: p.Observed, CheckedAt: p.CheckedAt, Scope: scope, Binding: scope, UpstreamModel: upstream}
		if p.Status == "supported" {
			out.VerifiedAt = p.CheckedAt
			out.VerifiedBinding = scope
		}
		return out, nil
	}
	if j.kind == "tool-use" || j.kind == "compaction" {
		var probe subProbe
		if j.kind == "tool-use" && (protocol == "responses" || protocol == "gemini" && subModelProtocol(upstream) == "gemini") {
			probe = subProbeToolUse(ctx, subHTTP, base, key, upstream)
		} else if j.kind == "compaction" && protocol == "responses" {
			probe = subProbeCompaction(ctx, subHTTP, base, key, upstream)
		} else {
			return nil, errors.New("此协议暂不支持该能力的直连检测")
		}
		return subCapabilityResult{Model: j.model, Status: probe.Status, CheckedAt: time.Now().Unix(), Message: probe.Message, Attempts: []subProbe{probe}}, nil
	}
	out := subResult{Model: j.model, Verdict: "not_applicable", Quality: subProbe{Status: "not_applicable"}}
	out.Availability = probeDirectModel(ctx, protocol, base, key, upstream)
	if protocol == "responses" && j.kind == "model" && j.model == checkModel {
		out.Verdict = "error"
		out.Quality = subProbe{Status: "skipped", Message: "可用性检测未通过"}
		if out.Availability.Status == "success" {
			out.Quality = subProbeStream(ctx, subHTTP, base, key, checkPrompt, upstream).qualityResult()
			if out.Quality.Status == "success" {
				out.Verdict = checkVerdict(out.Quality.Text)
			}
		}
	}
	out.CheckedAt = time.Now().Unix()
	return out, nil
}

func (s *Service) validateDirectChanges(ctx context.Context, owner, id, revision string, template, document map[string]any, current, desired map[string]string) error {
	needed := newChannelModels(current, desired)
	if len(needed) == 0 {
		return nil
	}
	for _, k := range []string{"api", "base_url", "engine", "headers", "proxy", "private_key", "aws_secret_key"} {
		if mustJSON(template[k]) != mustJSON(document[k]) {
			return errors.New("已接入渠道的凭据或地址已变化，请在对应来源重新检测后编辑")
		}
	}
	var identity string
	var raw []byte
	if s.control.db.QueryRowContext(ctx, `SELECT probe_identity,checks FROM console_custom_channels WHERE owner=$1 AND id=$2 AND revision=$3`, owner, id, revision).Scan(&identity, &raw) != nil {
		return errors.New("渠道配置已变更，请重新读取")
	}
	mapped, _ := customChannelModels(template)
	evidence := map[string]modelEvidence{}
	add := func(model string, v modelEvidence) {
		if mapped[model] != "" {
			model = mapped[model]
		}
		if old, ok := evidence[model]; ok {
			v = newestModelEvidence(old, v)
		}
		evidence[model] = v
	}
	var legacy map[string]customChannelCheck
	if json.Unmarshal(raw, &legacy) != nil {
		return errors.New("旧检测结果读取失败")
	}
	for m, v := range legacy {
		add(m, modelEvidence{"done", &subResult{CheckedAt: v.CheckedAt, Availability: subProbe{Status: v.Status}}})
	}
	checks, err := readConfiguredChecksFrom(ctx, s.control.db, owner, directSource, customProvider(id), "")
	if err != nil {
		return errors.New("无法读取检测证据")
	}
	for _, c := range checks {
		if (c.Kind == "model" || c.Kind == "availability") && c.Fingerprint == tokenHash(identity) {
			var r *subResult
			_ = json.Unmarshal(c.Result, &r)
			add(c.Model, modelEvidence{c.State, r})
		}
	}
	for m := range needed {
		if !evidence[m].available() {
			return errors.New("请先完成所选模型的可用性检测")
		}
	}
	return nil
}

func probeDirectModel(ctx context.Context, protocol, base, key, upstream string) subProbe {
	source := controlSource{sourceView: sourceView{Base: base}, Key: key}
	switch protocol {
	case "chat":
		return probeConfiguredChat(ctx, subHTTP, source, upstream)
	case systemOneProtocol:
		return probeConfiguredSystemOne(ctx, subHTTP, source, upstream)
	case "responses":
		return subProbeStream(ctx, subHTTP, base, key, "say test", upstream)
	default:
		return subProbeNativeProtocol(ctx, subHTTP, base, key, upstream, protocol)
	}
}
