package main

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type fingerprintTarget struct {
	Source   string `json:"source_id,omitempty"`
	Provider string `json:"provider,omitempty"`
	Account  string `json:"account_id,omitempty"`
	Group    int64  `json:"group_id,omitempty"`
	Model    string `json:"model"`
}
type fingerprintRecord struct {
	fingerprintTarget
	State            string          `json:"state"`
	Message          string          `json:"message"`
	Revision         string          `json:"revision"`
	UpdatedAtMS      int64           `json:"updated_at_ms"`
	Result           json.RawMessage `json:"result"`
	PreviousResult   json.RawMessage `json:"previous_result,omitempty"`
	PreviousRevision string          `json:"previous_revision,omitempty"`
	RetainedSamples  int             `json:"retained_samples,omitempty"`
}

func (r *fingerprintRecord) fencePrevious(revision string) {
	if revision == "" || revision != r.PreviousRevision {
		r.PreviousResult, r.PreviousRevision = nil, ""
	}
}

// Shared by the UI, API and scorer so each model uses the same reference class.
//
//go:embed fingerprint/models.json
var fingerprintModelsJSON []byte

// Wire contracts are independent of the scorer bank. Resume proofs already
// fence the actual format, so unaffected models keep their partial samples.
//
//go:embed fingerprint/protocols.json
var fingerprintProtocolsJSON []byte

var fingerprintProtocols = func() map[string]string {
	var protocols map[string]string
	if err := json.Unmarshal(fingerprintProtocolsJSON, &protocols); err != nil {
		panic(err)
	}
	return protocols
}()

type fingerprintReference struct {
	ClassID   string `json:"class_id"`
	Effort    string `json:"effort"`
	MaxTokens int    `json:"max_tokens,omitempty"`
}

func fingerprintWireFormat(protocol string) string {
	switch protocol {
	case "responses", "gemini":
		return protocol
	case "chat":
		return "openai"
	case "messages":
		return "anthropic"
	default:
		return ""
	}
}

func validFingerprintContract(protocol, effort string) bool {
	if fingerprintWireFormat(protocol) == "" {
		return false
	}
	switch effort {
	case "default", "low":
		return true
	case "none":
		return protocol == "chat" || protocol == "messages"
	case "minimal":
		return protocol == "chat"
	default:
		return false
	}
}

var fingerprintModels = func() map[string]fingerprintReference {
	var models map[string]fingerprintReference
	if err := json.Unmarshal(fingerprintModelsJSON, &models); err != nil {
		panic(err)
	}
	return models
}()

func fingerprintModel(model string) bool {
	_, ok := currentFingerprintCatalog().models[model]
	return ok
}
func (t fingerprintTarget) scope() string {
	return mustJSON([]any{t.Source, t.Provider, t.Account, t.Group})
}
func (t fingerprintTarget) valid() bool {
	return fingerprintModel(t.Model) && t.validScope()
}
func (t fingerprintTarget) validScope() bool {
	return t.Model != "" && len(t.Model) <= 128 && t.validChannel()
}
func (t fingerprintTarget) validChannel() bool {
	return (t.Source != "" && t.Provider != "" && len(t.Provider) <= 256 && !strings.ContainsAny(t.Provider, "\r\n/") && t.Account == "" && t.Group == 0) || (t.Source == "" && t.Provider == "" && t.Account != "" && t.Group > 0)
}

type fingerprintDB interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func enqueueFingerprint(ctx context.Context, db fingerprintDB, t fingerprintTarget) error {
	return enqueueFingerprintForOwner(ctx, db, t, nil)
}

func enqueueAutomaticFingerprint(ctx context.Context, db fingerprintDB, t fingerprintTarget, owner string) error {
	return enqueueFingerprintForOwner(ctx, db, t, &owner)
}

func enqueueFingerprintForOwner(ctx context.Context, db fingerprintDB, t fingerprintTarget, owner *string) error {
	if !t.valid() {
		return errors.New("检测目标无效或模型未接入指纹参考库")
	}
	_, err := db.ExecContext(ctx, `INSERT INTO console_model_fingerprints(scope,model,source_id,provider,account_id,group_id,custom_channel_id)
 SELECT $1,$2,NULLIF(NULLIF($3,''),'__direct__'),$4,NULLIF($5,''),$6,CASE WHEN $3='__direct__' THEN substr($4,17) END
 WHERE $7::text IS NULL OR COALESCE((SELECT models ? $2 FROM console_fingerprint_preferences WHERE owner=$7),$8::boolean)
 ON CONFLICT(scope,model) DO UPDATE SET
 state='queued',message='',
 previous_verdict=CASE WHEN console_model_fingerprints.state='done' AND console_model_fingerprints.result->>'status' IN ('match','mismatch') THEN
  jsonb_build_object('revision',console_model_fingerprints.revision,'result',console_model_fingerprints.result)
  ELSE console_model_fingerprints.previous_verdict END,
 result=CASE WHEN console_model_fingerprints.sample_state IS NOT NULL AND console_model_fingerprints.result->>'used_outputs' IN ('1','2') THEN console_model_fingerprints.result END,
 revision=CASE WHEN console_model_fingerprints.sample_state IS NOT NULL AND console_model_fingerprints.result->>'used_outputs' IN ('1','2') THEN console_model_fingerprints.revision ELSE '' END,
 sample_state=CASE WHEN console_model_fingerprints.result->>'used_outputs' IN ('1','2') THEN console_model_fingerprints.sample_state END,
 deadline=NULL,site_key='',updated_at=now()
 WHERE console_model_fingerprints.state NOT IN ('queued','running') OR console_model_fingerprints.deadline<now()`,
		t.scope(), t.Model, t.Source, t.Provider, t.Account, t.Group, owner, slices.Contains(defaultAutomaticFingerprintModels, t.Model))
	return err
}

// Observation needs job identity, revision and local rejection evidence for
// filtering and sharing across pages. Rankings, messages and previous verdicts
// are fetched separately for the visible records using the scoped endpoint.
func summarizeFingerprint(record *fingerprintRecord) {
	record.Message = ""
	record.PreviousResult = nil
	var result struct {
		CheckedAt int64 `json:"checked_at"`
		Samples   []struct {
			State  string `json:"state"`
			Status int    `json:"http_status,omitempty"`
			Code   string `json:"error_code,omitempty"`
		} `json:"samples,omitempty"`
	}
	raw := record.Result
	record.Result = nil
	if record.State == "done" && json.Unmarshal(raw, &result) == nil {
		record.Result, _ = json.Marshal(result)
	}
}

func (s *Service) modelFingerprints(w http.ResponseWriter, r *http.Request) {
	owner, _ := s.controlUser(r)
	account, group := r.URL.Query().Get("account_id"), r.URL.Query().Get("group_id")
	scoped := r.URL.Query().Has("scopes")
	var target fingerprintTarget
	var scopes []string
	observation := r.URL.Query().Get("view") == "observation"
	wanted := make(map[fingerprintTarget]bool)
	if scoped {
		var channels []fingerprintTarget
		raw := r.URL.Query().Get("scopes")
		if account != "" || group != "" || len(raw) > 8192 || json.Unmarshal([]byte(raw), &channels) != nil || len(channels) == 0 || len(channels) > 16 {
			http.Error(w, "指纹检测范围无效", 400)
			return
		}
		for _, channel := range channels {
			if !channel.validChannel() || (observation && !channel.validScope()) {
				http.Error(w, "指纹检测范围无效", 400)
				return
			}
			scopes = append(scopes, channel.scope())
			wanted[channel] = true
		}
	}
	if account != "" || group != "" {
		id, err := strconv.ParseInt(group, 10, 64)
		if err != nil || id <= 0 || account == "" {
			http.Error(w, "指纹分组无效", 400)
			return
		}
		target.Account, target.Group = account, id
	}
	var tag string
	if !scoped {
		var hit bool
		tag, hit = s.validateObservation(w, r, owner, true)
		if hit {
			return
		}
	}
	readAt := time.Now().UnixMilli()
	data, err := s.control.readScopedManagementFingerprintsFrom(r.Context(), s.control.db, owner, target, scopes...)
	if err != nil {
		http.Error(w, "模型指纹记录读取失败", 503)
		return
	}
	if scoped && observation {
		visible := data[:0]
		for _, record := range data {
			if wanted[record.fingerprintTarget] {
				visible = append(visible, record)
			}
		}
		data = visible
	}
	legacy := s.annotateLegacyFingerprintRejections(r.Context(), data)
	if !legacy && tag != "" {
		for _, f := range data {
			if f.State == "running" {
				tag = ""
				break
			}
		}
		s.stampObservation(w, r, owner, true, tag)
	}
	if scoped {
		writeJSON(w, 200, map[string]any{"scoped": true, "read_at_ms": readAt, "data": data})
		return
	}
	catalog := currentFingerprintCatalog()
	response := map[string]any{"data": data, "supported_models": catalog.names, "reference_commit": catalog.commit}
	if account == "" && observation {
		for i := range data {
			summarizeFingerprint(&data[i])
		}
		response["summary"] = true
	}
	writeJSON(w, 200, response)
}
func (s *Service) queueModelFingerprints(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Targets []fingerprintTarget `json:"targets"`
	}
	if !decodeConfiguration(w, r, &in) {
		return
	}
	if len(in.Targets) == 0 || len(in.Targets) > 512 {
		http.Error(w, "请选择 1–512 个检测项", 400)
		return
	}
	owner, _ := s.controlUser(r)
	tx, err := s.control.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "检测入队失败", 503)
		return
	}
	defer tx.Rollback()
	for _, t := range in.Targets {
		if !t.validScope() || (r.Method != "DELETE" && !fingerprintModel(t.Model)) {
			http.Error(w, "检测目标无效或模型未接入指纹参考库", 400)
			return
		}
		var allowed bool
		if t.Account != "" {
			err = tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM console_sub_targets t JOIN console_sub_accounts a ON a.id=t.account_id
 WHERE a.owner=$1 AND a.id=$2 AND t.group_id=$3 AND t.active AND (t.encrypted_key<>'' OR a.provider_kind='newapi'))`, owner, t.Account, t.Group).Scan(&allowed)
		} else if t.Source == directSource {
			err = tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM console_custom_channels WHERE owner=$1 AND 'console-channel-'||id=$2)`, owner, t.Provider).Scan(&allowed)
		} else {
			err = tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM console_sources WHERE id=$1 AND enabled)`, t.Source).Scan(&allowed)
		}
		if err != nil {
			http.Error(w, "检测状态读取失败", 503)
			return
		}
		if !allowed {
			http.Error(w, "渠道不可用或无权访问", 404)
			return
		}
		if r.Method == "DELETE" {
			_, err = tx.ExecContext(r.Context(), `UPDATE console_model_fingerprints SET state='interrupted',message='检测已取消',deadline=NULL WHERE scope=$1 AND model=$2 AND state IN ('queued','running')`, t.scope(), t.Model)
		} else {
			err = enqueueFingerprint(r.Context(), tx, t)
		}
		if err != nil {
			http.Error(w, "检测入队失败", 503)
			return
		}
	}
	if tx.Commit() != nil {
		http.Error(w, "检测入队失败", 503)
		return
	}
	writeJSON(w, 202, map[string]bool{"accepted": true})
}

type fingerprintPlan struct {
	client         http.Client
	config         map[string]any
	revision, site string
	sampleKey      string
}

func savedFingerprintProtocol(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return ""
	}
	path := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(path, "/v1/responses"):
		return "responses"
	case strings.HasSuffix(path, "/v1/chat/completions"):
		return "chat"
	case strings.HasSuffix(path, "/v1/messages"):
		return "messages"
	case strings.HasSuffix(path, "/v1beta"), strings.HasSuffix(path, "/v1beta/models"):
		return "gemini"
	case strings.HasSuffix(path, "/v1/systemone"):
		return systemOneProtocol
	}
	return ""
}

// Resolve the actual upstream before reserving its site and sending paid probes.
func (s *Service) prepareFingerprint(ctx context.Context, t fingerprintTarget) (fingerprintPlan, error) {
	plan := fingerprintPlan{}
	if !t.valid() {
		return plan, errors.New("不支持的指纹检测模型")
	}
	catalog := currentFingerprintCatalog()
	protocol := catalog.protocols[t.Model]
	format := fingerprintWireFormat(protocol)
	if format == "" {
		return plan, errors.New("模型未配置指纹采样协议")
	}
	config := map[string]any{"model": t.Model, "format": format, "catalog": catalog}
	revision := ""
	client := *subHTTP
	client.Timeout = 250 * time.Second
	if t.Account != "" {
		var base, encrypted, kind string
		var needsGroupKey bool
		read := func() error {
			return s.control.db.QueryRowContext(ctx, `SELECT a.base,t.encrypted_key,a.provider_kind,
 (t.encrypted_key='' OR t.sync_key_state='error' OR (t.routing_key_id>0 AND t.remote_key_id<>t.routing_key_id)) FROM console_sub_targets t
 JOIN console_sub_accounts a ON a.id=t.account_id WHERE t.account_id=$1 AND t.group_id=$2 AND t.active`,
				t.Account, t.Group).Scan(&base, &encrypted, &kind, &needsGroupKey)
		}
		err := read()
		if err == nil && kind == "newapi" && needsGroupKey {
			if err := s.subPrepareNewAPIFingerprintKey(ctx, t.Account, base, t.Group); err != nil {
				return plan, err
			}
			err = read()
		}
		if err != nil || encrypted == "" {
			return plan, errors.New("站点渠道已不可用")
		}
		key, err := s.control.decrypt(encrypted)
		if err != nil {
			return plan, errors.New("测试 key 无法解密")
		}
		revision = tokenHash(base + "\n" + encrypted)
		// Encryption uses a fresh nonce on every normal synchronization. Bind
		// resumable evidence to the actual credential, not its changing ciphertext.
		plan.sampleKey = tokenHash(base + "\n" + key)
		plan.site = fingerprintSite(base)
		config["base_url"], config["key"] = base, key
		bounded, err := s.siteProbeClient(ctx, &client, t.Account, t.Group, "")
		if err != nil {
			return plan, err
		}
		client = *bounded
	} else if t.Source == directSource {
		var encrypted, identity string
		err := s.control.db.QueryRowContext(ctx, `SELECT encrypted_definition,probe_identity FROM console_custom_channels WHERE 'console-channel-'||id=$1`, t.Provider).Scan(&encrypted, &identity)
		if err != nil {
			return plan, errors.New("渠道已不可用")
		}
		doc, err := s.control.directDefinition(encrypted)
		if err != nil {
			return plan, err
		}
		protocol, base, key, upstream := directEndpoint(doc, t.Model)
		if !validFingerprintContract(protocol, catalog.models[t.Model].Effort) || fingerprintWireFormat(protocol) == "" || !canProbeDirect(doc) {
			return plan, errors.New("上游直连协议不支持参考采样")
		}
		revision = tokenHash(identity)
		plan.sampleKey, plan.site = revision, fingerprintSite(base)
		config["format"], config["base_url"], config["key"], config["upstream_model"] = fingerprintWireFormat(protocol), base, key, upstream
	} else {
		src, err := s.control.source(ctx, t.Source)
		if err != nil {
			return plan, errors.New("来源已不可用")
		}
		preflight, done := context.WithTimeout(ctx, 15*time.Second)
		defer done()
		runtime, _, err := subGateway(preflight, src, "GET", "/v1/observability/runtime", nil)
		var caps struct {
			Targeted     bool     `json:"targeted_responses"`
			Unconfigured bool     `json:"targeted_unconfigured_models"`
			Fingerprints []string `json:"targeted_fingerprint_protocols"`
			Upstream     bool     `json:"targeted_upstream_protocols"`
		}
		if err != nil || decodeMap(runtime["capabilities"], &caps) != nil || !caps.Targeted {
			return plan, errors.New("来源不支持渠道定向检测")
		}
		providers, err := effectiveProviders(preflight, src, true)
		if err != nil {
			return plan, errors.New("无法确认渠道配置")
		}
		var endpoint configuredModelEndpoint
		var explicit bool
		for _, p := range providers {
			if p.Provider == t.Provider {
				revision = configuredProbeFingerprint(src, p)
				plan.site = fingerprintSite(p.Base)
				endpoint, explicit = p.ModelEndpoints[t.Model]
				break
			}
		}
		if revision == "" {
			return plan, errors.New("渠道已不存在")
		}
		plan.sampleKey = revision
		targetProtocol, allowUnconfigured := "", caps.Unconfigured
		if explicit {
			protocol = savedFingerprintProtocol(endpoint.Base)
			format = fingerprintWireFormat(protocol)
			if format == "" {
				return plan, errors.New("已配置的模型端点不支持文本指纹采样")
			}
			if !validFingerprintContract(protocol, catalog.models[t.Model].Effort) {
				return plan, errors.New("已配置的模型端点不支持参考采样力度")
			}
			if protocol != "responses" {
				if !caps.Upstream {
					return plan, errors.New("来源网关不支持按已配置端点检测，请更新网关")
				}
				// The gateway derives this exact wire endpoint using the same
				// destination resolver as the saved model setting. Do not use
				// the legacy fingerprint marker that forces a Gemini sibling.
				targetProtocol = "endpoint-" + protocol
			}
			config["format"] = format
			allowUnconfigured = false
			plan.site = fingerprintSite(endpoint.Base)
			plan.sampleKey = tokenHash(revision + "\n" + format + "\n" + endpoint.Base + "\n" + endpoint.Upstream)
		} else if protocol == "messages" && caps.Upstream {
			targetProtocol = "endpoint-messages"
		} else if protocol != "responses" {
			if !slices.Contains(caps.Fingerprints, protocol) {
				return plan, errors.New("来源网关不支持此模型的定向指纹协议（" + protocol + "），请更新网关")
			}
			targetProtocol = protocol
		}
		config["base_url"], config["key"], config["provider"], config["allow_unconfigured"] = src.Base, src.Key, t.Provider, allowUnconfigured
		config["targeted"] = true
		client = http.Client{Timeout: 250 * time.Second, Transport: configuredProbeTransport{base: http.DefaultTransport, provider: t.Provider, allowUnconfigured: allowUnconfigured, fingerprintProtocol: targetProtocol}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	if plan.site == "" {
		return plan, errors.New("无法确认渠道上游站点")
	}
	plan.client, plan.config, plan.revision = client, config, revision
	return plan, nil
}

func runFingerprintProcess(ctx context.Context, config map[string]any) (json.RawMessage, error) {
	process := &sharedFingerprintWorker
	if catalog, _ := config["catalog"].(*fingerprintCatalog); catalog != nil {
		process = catalog.process
		delete(config, "catalog")
	}
	raw, err := process.detect(ctx, config)
	if err != nil {
		return nil, err
	}
	var result struct {
		Model, Status string
		Probability   *float64 `json:"probability"`
	}
	if json.Unmarshal(raw, &result) != nil || result.Model != config["model"] || (result.Status != "match" && result.Status != "mismatch" && result.Status != "error" && result.Status != "insufficient") || (result.Probability != nil && (*result.Probability < 0 || *result.Probability > 1)) {
		return nil, errors.New("指纹结果无效")
	}
	return raw, nil
}

// Keep upstream I/O in Go: site probes retain the existing DNS/IP restrictions,
// source probes retain targeting, and neither upstream credential reaches Node.
// The loopback bridge accepts at most three requests for one fixed model/path.
func runFingerprintViaTransport(ctx context.Context, client *http.Client, config map[string]any) (json.RawMessage, error) {
	return runFingerprintViaTransportProgress(ctx, client, config, nil, nil)
}

func runFingerprintViaTransportProgress(ctx context.Context, client *http.Client, config map[string]any, resume json.RawMessage, checkpoint func(json.RawMessage, json.RawMessage) error) (json.RawMessage, error) {
	model, _ := config["model"].(string)
	base, _ := config["base_url"].(string)
	key, _ := config["key"].(string)
	var path, query string
	switch config["format"] {
	case "responses":
		path = "/v1/responses"
	case "anthropic":
		path = "/v1/messages"
	case "gemini":
		path = "/v1beta/models/" + url.PathEscape(model) + ":streamGenerateContent"
		query = "alt=sse"
	case "openai":
		path = "/v1/chat/completions"
	default:
		return nil, errors.New("缺少有效的指纹采样协议")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, errors.New("指纹检测传输初始化失败")
	}
	token := randomID()
	var requests atomic.Int32
	var checkpoints atomic.Int32
	requestLimit := int32(3)
	if count, valid := validateFingerprintSamples(resume, config); valid && count < 3 {
		requestLimit -= int32(count)
	}
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/checkpoint" && r.URL.RawQuery == "" && r.Header.Get("Authorization") == "Bearer "+token && checkpoint != nil {
			if checkpoints.Add(1) > requestLimit {
				http.Error(w, "invalid checkpoint", 400)
				return
			}
			raw, err := io.ReadAll(io.LimitReader(r.Body, fingerprintSampleBytes+1))
			public, samples, decodeErr := decodeFingerprintCheckpoint(raw, config)
			if err != nil || decodeErr != nil || checkpoint(public, samples) != nil {
				http.Error(w, "checkpoint unavailable", 503)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != "POST" || r.URL.EscapedPath() != path || r.URL.RawQuery != query || r.Header.Get("Authorization") != "Bearer "+token && r.Header.Get("x-api-key") != token && r.Header.Get("x-goog-api-key") != token {
			http.Error(w, "invalid probe", 403)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 16385))
		if err != nil || len(raw) > 16384 {
			http.Error(w, "invalid body", 400)
			return
		}
		var body struct {
			Model string `json:"model"`
		}
		decodeErr := json.Unmarshal(raw, &body)
		validBody := decodeErr == nil && body.Model == model
		// Native Gemini selects the fixed model in the URL, never in the body.
		if config["format"] == "gemini" {
			validBody = decodeErr == nil && body.Model == "" && len(raw) > 0 && raw[0] == '{'
		}
		if !validBody || requests.Add(1) > requestLimit {
			http.Error(w, "invalid probe", 400)
			return
		}
		call, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(r.Context(), cancel)
		defer stop()
		upstreamPath := path
		if upstream, ok := config["upstream_model"].(string); ok && upstream != model {
			if config["format"] == "gemini" {
				upstreamPath = "/v1beta/models/" + url.PathEscape(upstream) + ":streamGenerateContent"
			} else {
				var payload map[string]json.RawMessage
				if json.Unmarshal(raw, &payload) != nil {
					http.Error(w, "invalid body", 400)
					return
				}
				payload["model"], _ = json.Marshal(upstream)
				raw, _ = json.Marshal(payload)
			}
		}
		destination := strings.TrimRight(base, "/") + upstreamPath
		if query != "" {
			destination += "?" + query
		}
		req, err := http.NewRequestWithContext(call, "POST", destination, bytes.NewReader(raw))
		if err != nil {
			http.Error(w, "invalid endpoint", 502)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("X-Request-ID", r.Header.Get("X-Request-ID"))
		if path == "/v1/messages" {
			req.Header.Set("x-api-key", key)
			req.Header.Set("anthropic-version", "2023-06-01")
		} else if config["format"] == "gemini" {
			req.Header.Set("x-goog-api-key", key)
		} else {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		response, err := client.Do(req)
		if err != nil {
			var probe subProbe
			if applySiteProbeRejection(&probe, err) {
				status := http.StatusTooManyRequests
				if probe.Status == "quota_rejected" {
					status = http.StatusPaymentRequired
				}
				if probe.Status == "auth_rejected" {
					status = http.StatusUnauthorized
				}
				if probe.pause != nil {
					w.Header().Set("Retry-After", strconv.Itoa(max(1, int(time.Until(probe.pause.until).Seconds()))))
				}
				http.Error(w, probe.Message, status)
				return
			}
			http.Error(w, "upstream unavailable", 502)
			return
		}
		defer response.Body.Close()
		w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
		w.WriteHeader(response.StatusCode)
		reader := io.LimitReader(response.Body, (2<<20)+1)
		buffer := make([]byte, 8192)
		for {
			n, e := reader.Read(buffer)
			if n > 0 {
				if _, err = w.Write(buffer[:n]); err != nil {
					return
				}
				_ = http.NewResponseController(w).Flush()
			}
			if e != nil {
				return
			}
		}
	})}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	local := map[string]any{"model": model, "base_url": "http://" + listener.Addr().String(), "key": token, "format": config["format"]}
	local["catalog"] = config["catalog"]
	local["targeted"] = config["targeted"]
	if len(resume) > 0 {
		local["resume"] = resume
	}
	local["checkpoint"] = checkpoint != nil
	raw, err := runFingerprintProcess(ctx, local)
	if err != nil {
		return nil, err
	}
	public, _, err := decodeFingerprintCheckpoint(raw, config)
	return public, err
}
