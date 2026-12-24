package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const billingFactBatchSize = 5000
const channelSpendBudget = 20 * time.Second

// Old v3 checkpoints kept this tool endpoint in upstream_base. Normalize at
// query time as well as import so existing receipts become attributable without
// rewriting immutable facts or restarting/replaying gateway requests.
const billingSiteSQL = `regexp_replace(COALESCE(upstream_base,''), '/v1/alpha/search/?$', '')`

type attributedSpend struct {
	RateCoefficients  map[string]float64       `json:"rate_coefficients,omitempty"`
	Source            string                   `json:"source_id"`
	Provider          string                   `json:"provider"`
	Model             string                   `json:"model"`
	UpstreamModel     string                   `json:"upstream_model"`
	Status            string                   `json:"status"`
	HistoryReason     string                   `json:"history_incomplete_reason,omitempty"`
	Amount            *float64                 `json:"actual_cost_usd"`
	MatchedAmount     float64                  `json:"matched_cost_usd"`
	Total             int                      `json:"total_attempts"`
	Matched           int                      `json:"matched_attempts"`
	ConfirmedUnbilled int                      `json:"confirmed_unbilled_attempts"`
	Missing           int                      `json:"missing_identifiers"`
	Ambiguous         int                      `json:"ambiguous_attempts"`
	From              int64                    `json:"from"`
	To                int64                    `json:"to"`
	Scope             string                   `json:"scope"`
	LegacyMissing     int                      `json:"missing_correlation_attempts"`
	HeaderMissing     int                      `json:"missing_response_identifiers"`
	Unbound           int                      `json:"unbound_attempts"`
	Pending           int                      `json:"pending_attempts"`
	AbsentReceipts    int                      `json:"absent_receipt_attempts"`
	AbsentStatuses    map[string]int           `json:"absent_receipt_statuses,omitempty"`
	Failed2xxNoUsage  int                      `json:"unmatched_failed_2xx_without_usage,omitempty"`
	CheckedAt         int64                    `json:"checked_at"`
	Refreshing        bool                     `json:"refreshing"`
	SyncError         bool                     `json:"sync_error"`
	MissingStatuses   map[string]int           `json:"missing_response_statuses,omitempty"`
	Message           string                   `json:"message"`
	UnresolvedSamples []unresolvedSpendAttempt `json:"unresolved_samples,omitempty"`
}
type unresolvedSpendAttempt struct {
	RequestID string `json:"request_id"`
	AttemptID string `json:"attempt_id"`
	Endpoint  string `json:"endpoint"`
	Status    int    `json:"status"`
	At        int64  `json:"at"`
	Reason    string `json:"reason"`
}

func (s attributedSpend) MarshalJSON() ([]byte, error) {
	type fields attributedSpend
	var matched, observed *float64
	if s.Status != "history_limited" {
		matched = &s.MatchedAmount
	} else if s.Matched+s.ConfirmedUnbilled > 0 {
		observed = &s.MatchedAmount
	}
	// Older clients interpret any matched amount as a proven lower bound.
	// Missing ownership history cannot provide that guarantee. Expose the
	// currently matched subtotal separately for explicitly provisional displays;
	// neither it nor the resulting profit is an exact total or a proven bound.
	return json.Marshal(struct {
		fields
		MatchedCost  *float64 `json:"matched_cost_usd,omitempty"`
		ObservedCost *float64 `json:"observed_cost_usd,omitempty"`
	}{fields(s), matched, observed})
}

func (s *attributedSpend) unresolved(b billingFact, reason string) {
	if len(s.UnresolvedSamples) < 8 {
		s.UnresolvedSamples = append(s.UnresolvedSamples, unresolvedSpendAttempt{b.Request, b.Attempt, b.Endpoint, b.Status, b.At / 1000, reason})
	}
}

type receiptScope struct {
	Account, Site, Kind string
	Key, Group          int64
	RateCoefficient     float64
}
type billingFact struct {
	Event, Source, Instance, Request, Attempt, Provider, Model, Upstream, Key, Base, Hash string
	ErrorSHA256                                                                           string
	Endpoint                                                                              string
	At, Started                                                                           int64
	IDs                                                                                   []string
	Failed2xxNoUsage                                                                      bool
	Completions                                                                           int
	Status                                                                                int
}

// A 2xx response header may precede a failed stream. Keep the original
// receipt diagnostics and do not count the failure as free or reconciled.
func (s *attributedSpend) absentReceipt(status int, failed2xxNoUsage bool) {
	s.AbsentReceipts++
	if s.AbsentStatuses == nil {
		s.AbsentStatuses = map[string]int{}
	}
	s.AbsentStatuses[strconv.Itoa(status)]++
	if failed2xxNoUsage {
		s.Failed2xxNoUsage++
	}
}

type ledgerCoverage struct {
	From, To sql.NullInt64
	Checked  int64
	Failed   bool
}

func (c ledgerCoverage) provesAbsence(since, at int64) bool {
	return c.From.Valid && c.To.Valid && c.From.Int64 <= since && c.To.Int64 > at && c.Checked >= at
}

func billingRowID(source, provider, model, upstream string) string {
	return mustJSON([]string{source, provider, model, upstream})
}
func siteReceiptIDs(ids []string, kind string) []string {
	out := []string{}
	for _, id := range ids {
		if (kind == "newapi") == strings.HasPrefix(id, "newapi:") {
			out = append(out, id)
		}
	}
	return out
}
func receiptIdentity(account string, key int64, id string) string {
	return account + ":" + strconv.FormatInt(key, 10) + ":" + id
}
func receiptOwnerKey(base, hash, id string) string { return base + "\n" + hash + "\n" + id }

func (s *Service) channelSpend(w http.ResponseWriter, r *http.Request) {
	owner, err := s.controlUser(r)
	if err != nil {
		http.Error(w, "unauthorized", 401)
		return
	}
	if !s.analyticsReady() {
		s.initializing(w)
		return
	}
	allowed, err := s.analyticsSources(r)
	if err != nil {
		http.Error(w, "来源不存在", 404)
		return
	}
	q := r.URL.Query()
	to, err := strconv.ParseInt(q.Get("to"), 10, 64)
	if err != nil || to <= 0 || to > time.Now().Unix()+1 {
		http.Error(w, "时间范围无效", 400)
		return
	}
	from, err := strconv.ParseInt(q.Get("from"), 10, 64)
	if err != nil || from < 0 || from >= to {
		http.Error(w, "时间范围无效", 400)
		return
	}
	f := QueryFilter{SourceIDs: allowed, SourceID: q.Get("source_id"), KeyID: q.Get("key_id"), Model: q.Get("model"), Provider: q.Get("provider"), UpstreamModel: q.Get("upstream_model"), Endpoint: q.Get("endpoint"), Stream: q.Get("stream")}
	if parts := strings.SplitN(f.KeyID, "::", 2); len(parts) == 2 {
		if f.SourceID != "" && f.SourceID != parts[0] {
			http.Error(w, "API key 来源不一致", 400)
			return
		}
		f.SourceID, f.KeyID = parts[0], parts[1]
	}
	// The single analytical slot can already be serving another table. Allow
	// one queue budget plus one read, including any slice fallback. Only this
	// endpoint needs a write deadline beyond the server's default 25 seconds.
	const total = 2 * channelSpendBudget
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(total + 5*time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), total)
	defer cancel()
	rows, err := s.attributedChannelSpend(ctx, owner, f, from, to)
	if errors.Is(err, errAnalyticsPriority) {
		w.Header().Set("Retry-After", "5")
		log.Printf("event=channel_spend_deferred reason=interactive_analytics request_id=%s", consoleRequestID(ctx))
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "billing_deferred", "message": "账单暂缓，稍后自动重试。", "error": "账单核对已暂缓，优先加载渠道统计；稍后自动重试。"})
		return
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			log.Printf("event=channel_spend_timeout request_id=%s", consoleRequestID(ctx))
		} else {
			log.Printf("event=channel_spend_query_failed class=%s request_id=%s", databaseErrorClass(err), consoleRequestID(ctx))
		}
		http.Error(w, "逐请求账单关联暂不可用，请稍后刷新", 503)
		return
	}
	writeJSON(w, 200, map[string]any{"data": rows, "from": from, "to": to, "scope": "matched_requests"})
}
func billingWhere(f QueryFilter, from, to int64) (string, []any) {
	where := []string{"at_ms>=?", "at_ms<?"}
	args := []any{from * 1000, to * 1000}
	for _, entry := range [][2]string{{"provider", f.Provider}, {"model", f.Model}, {"upstream_model", f.UpstreamModel}, {"endpoint", f.Endpoint}, {"key_id", f.KeyID}} {
		if entry[1] != "" && entry[1] != "all" {
			where = append(where, entry[0]+"=?")
			args = append(args, entry[1])
		}
	}
	if f.Stream == "true" || f.Stream == "false" {
		where = append(where, "stream=?")
		args = append(args, f.Stream == "true")
	}
	where, args = sourceWhere(where, args, f)
	return strings.Join(where, " AND "), args
}

// Costs use the same completion timestamp as attempt metrics. A cancelled hedge
// without a completion keeps its observation timestamp. Reused caller IDs are
// deliberately ambiguous instead of choosing a completion arbitrarily.
const billingAlignedSQL = `WITH aligned_billing AS (
 SELECT b.event_id,b.source_id,b.instance_id,b.request_id,b.attempt_id,b.provider,b.key_id,b.model,b.upstream_model,b.endpoint,b.stream,b.started_ms,b.upstream_base,b.upstream_key_hash,b.billing_request_ids,b.status,b.upstream_error_sha256,coalesce(a.completed_at,b.at_ms) AS at_ms,coalesce(a.n,0) AS completions
 FROM facts b LEFT JOIN (
 SELECT source_id,instance_id,request_id,attempt_id,provider,key_id,model,upstream_model,endpoint,stream,max(at_ms) AS completed_at,count(*) AS n
 FROM facts WHERE kind='attempt' GROUP BY source_id,instance_id,request_id,attempt_id,provider,key_id,model,upstream_model,endpoint,stream
 ) a USING(source_id,instance_id,request_id,attempt_id,provider,key_id,model,upstream_model,endpoint,stream)
 WHERE b.kind='billing'
) `

const billingIdentityColumns = "source_id,instance_id,request_id,attempt_id,provider,key_id,model,upstream_model,endpoint,stream"

// The narrow billing projection has status but no outcome or usage. Only
// probe the raw (at_ms,event_id) primary key for a unique 2xx -> 4xx/5xx
// contradiction. A missing/ambiguous completion never explains a receipt gap.
// Resolve the sparse exceptions once in the private snapshot. A correlated
// raw partition lookup inside the paged SELECT triggers expensive planning
// and JIT on every page, even when the entire page has no candidates.
const filterFailed2xxSQL = `UPDATE console_spend_facts b SET failed_event=NULL
 WHERE b.failed_event IS NOT NULL AND NOT COALESCE((SELECT f.kind='attempt' AND f.outcome LIKE 'failed/%' AND f.response_completed IS NOT TRUE
   AND f.input_tokens IS NULL AND f.output_tokens IS NULL AND f.cache_read_tokens IS NULL
   AND f.cache_write_tokens IS NULL AND f.cache_write_1h_tokens IS NULL
   FROM facts f WHERE f.at_ms=b.at_ms AND f.event_id=b.failed_event),false)`

const billingProjection = "event_id," + billingIdentityColumns + ",at_ms,started_ms,upstream_base,upstream_key_hash,billing_request_ids,status,upstream_error_sha256"

// Align billing and find completions with missing correlation in one join of the
// same retained identity scope. The old separate anti-join read both histories
// again. A full join also preserves SQL NULL identity semantics: those rows must
// not acquire a companion merely because both sides have a missing identifier.
// Missing-correlation rows have a NULL event_id (real facts forbid it) and carry
// only the count of completions inside the requested window. They cannot enter
// the receipt-claim or keyset billing paths.
func scopedBillingSnapshot(f QueryFilter, from, to int64) (string, []any) {
	scope, scopeArgs := billingWhere(f, 0, 1)
	scope = strings.TrimPrefix(strings.TrimPrefix(scope, "at_ms>=? AND at_ms<?"), " AND ")
	if scope == "" {
		scope = "true"
	}
	args := []any{from * 1000, to * 1000}
	args = append(args, scopeArgs[2:]...)
	args = append(args, scopeArgs[2:]...)
	args = append(args, from*1000, to*1000)
	identities := make([]string, 0, 10)
	for _, column := range strings.Split(billingIdentityColumns, ",") {
		identities = append(identities, "coalesce(b."+column+",a."+column+") AS "+column)
	}
	return `WITH completions AS (
 SELECT ` + billingIdentityColumns + `,max(at_ms) AS completed_at,count(*) AS n,
 max(event_id) FILTER(WHERE status BETWEEN 400 AND 599) AS failed_event,
 count(*) FILTER(WHERE at_ms>=? AND at_ms<?) AS legacy_count
 FROM facts WHERE kind='attempt' AND ` + scope + ` GROUP BY ` + billingIdentityColumns + `),
 bills AS (SELECT * FROM facts WHERE kind='billing' AND ` + scope + `)
 SELECT b.event_id,` + strings.Join(identities, ",") + `,
 coalesce(a.completed_at,b.at_ms) AS at_ms,b.started_ms,b.upstream_base,b.upstream_key_hash,b.billing_request_ids,b.status,b.upstream_error_sha256,
 CASE WHEN a.n=1 AND b.status BETWEEN 200 AND 299 THEN a.failed_event END AS failed_event,
 coalesce(a.n,0) AS completions,CASE WHEN b.event_id IS NULL THEN a.legacy_count ELSE 0 END AS legacy_count
 FROM bills b FULL JOIN completions a USING(` + billingIdentityColumns + `)
 WHERE (b.event_id IS NOT NULL AND coalesce(a.completed_at,b.at_ms)>=? AND coalesce(a.completed_at,b.at_ms)<?)
 OR (b.event_id IS NULL AND a.legacy_count>0)`, args
}

// Compute competing claims once per request, not once per 5,000-row ledger page.
// Target identities are scoped; competitors deliberately include all sources and
// keys, or one receipt could be charged to multiple callers.
const billingClaimsSQL = `CREATE TEMP TABLE console_spend_claims AS
 WITH target AS (SELECT DISTINCT ` + billingSiteSQL + ` AS upstream_base,upstream_key_hash,unnest(billing_request_ids) AS rid FROM console_spend_facts),
 claims AS (SELECT event_id,` + billingSiteSQL + ` AS upstream_base,upstream_key_hash,unnest(billing_request_ids) AS rid FROM facts WHERE kind='billing')
 SELECT t.upstream_base,t.upstream_key_hash,t.rid,count(DISTINCT c.event_id) AS n
 FROM target t JOIN claims c USING(upstream_base,upstream_key_hash,rid)
 GROUP BY t.upstream_base,t.upstream_key_hash,t.rid`

// Narrow UI scopes need only their receipt identifiers. Probe each hourly GIN
// index once for the entire identifier set, not once per identifier per hour.
// Then preserve global source/key competitors and duplicate-header semantics.
const billingClaimsSeekSQL = `CREATE TEMP TABLE console_spend_claims AS
 WITH target AS MATERIALIZED (SELECT DISTINCT ` + billingSiteSQL + ` AS upstream_base,upstream_key_hash,unnest(billing_request_ids) AS rid FROM console_spend_facts),
 claims AS (SELECT event_id,` + billingSiteSQL + ` AS upstream_base,upstream_key_hash,unnest(billing_request_ids) AS rid FROM facts
 WHERE kind='billing' AND billing_request_ids && ARRAY(SELECT DISTINCT rid FROM target))
 SELECT t.upstream_base,t.upstream_key_hash,t.rid,count(DISTINCT c.event_id) AS n
 FROM target t JOIN claims c USING(upstream_base,upstream_key_hash,rid)
 GROUP BY t.upstream_base,t.upstream_key_hash,t.rid`

// Waiting must not consume the execution budget. Both phases inherit the
// original cancellation, analytics priority and shorter background deadlines.
func (e *Engine) acquireSpendSlot(ctx context.Context, budget time.Duration) (context.Context, func(), error) {
	waitCtx, stopWaiting := context.WithTimeout(ctx, budget)
	release, err := e.acquireAnalytical(waitCtx, "channel_spend")
	stopWaiting()
	if err != nil {
		return nil, nil, err
	}
	readCtx, stopRead := context.WithTimeout(ctx, budget)
	return readCtx, func() {
		stopRead()
		release()
	}, nil
}

func (s *Service) readAttributedChannelSpend(ctx context.Context, owner string, f QueryFilter, from, to int64, capture *spendCapture) (result []attributedSpend, resultErr error) {
	registered, unregisterSpend := s.engine.registerSpend(ctx)
	defer unregisterSpend()
	defer func() {
		if resultErr != nil && errors.Is(context.Cause(registered), errAnalyticsPriority) {
			resultErr = errAnalyticsPriority
		}
	}()
	ctx, release, err := s.engine.acquireSpendSlot(registered, channelSpendBudget)
	if err != nil {
		return nil, err
	}
	defer release()
	operation := s.engine.observeRequestOperation(ctx, "channel_spend")
	defer func() { operation.finish(resultErr) }()
	operation.stage("alignment")
	alignment, alignedArgs := scopedBillingSnapshot(f, from, to)
	// Keep one immutable fact snapshot while processing bounded Go/ledger batches.
	// Materialize alignment once; repeating it for each page rescans all history.
	snapshot, closeSnapshot, err := s.engine.DB.analyticalSnapshot(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer closeSnapshot() // Drop temporary tables and retire this analytical backend.
	billingTable, receiptIndex := "facts", "facts_receipt_ids"
	var projected, projectedClaims bool
	if err = snapshot.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM meta WHERE name='billing_projection_complete' AND value='true'),EXISTS(SELECT 1 FROM meta WHERE name='claim_projection_complete' AND value='true')").Scan(&projected, &projectedClaims); err != nil {
		return nil, err
	}
	if projected {
		billingTable, receiptIndex = "billing_facts", "billing_facts_receipt_ids"
		alignment = strings.ReplaceAll(alignment, "FROM facts", "FROM billing_facts")
		// The edge of a rolling cutoff can seed its identities directly from
		// retained time partitions, without regrouping the long history.
		if to-from <= spendSliceHour {
			// Each seed probes retained partitions for a cross-window companion.
			// Keep that path bounded; dense hours still use the bulk join.
			where, args := billingWhere(f, from, to)
			var small bool
			if err = snapshot.QueryRowContext(ctx, `SELECT count(*)<=256 FROM (SELECT 1 FROM billing_facts WHERE `+where+` LIMIT 257) seeds`, args...).Scan(&small); err != nil {
				return nil, err
			}
			if small {
				alignment, alignedArgs = seekBillingSnapshot(f, from, to)
			}
		}
	}
	// One analytical slot, no parallel workers: keep the scoped identity sort
	// in bounded memory without multiplying the budget across worker processes.
	// The independent 64 MB temporary-file limit remains in force.
	if _, err = snapshot.ExecContext(ctx, "SET LOCAL work_mem='64MB'; SET LOCAL max_parallel_workers_per_gather=0; SET LOCAL jit=off"); err != nil {
		return nil, err
	}
	var claimsComplete bool
	var evictedBefore int64
	if err = snapshot.QueryRowContext(ctx, "SELECT claims_history_complete,evicted_before_ms FROM storage_state WHERE singleton").Scan(&claimsComplete, &evictedBefore); err != nil {
		return nil, err
	}
	if _, err = snapshot.ExecContext(ctx, `CREATE TEMP TABLE console_spend_facts AS `+alignment, alignedArgs...); err != nil {
		return nil, fmt.Errorf("billing alignment: %w", err)
	}
	operation.stage("failed_completions")
	if _, err = snapshot.ExecContext(ctx, filterFailed2xxSQL); err != nil {
		return nil, fmt.Errorf("billing completion evidence: %w", err)
	}
	// Keyset pages must seek once, not sort the remaining full result on each
	// page. Event IDs are validated at ingestion and this index is transaction-local.
	if _, err = snapshot.ExecContext(ctx, "CREATE INDEX ON console_spend_facts(event_id)"); err != nil {
		return nil, err
	}
	// Autovacuum cannot collect statistics for private temporary tables.
	if _, err = snapshot.ExecContext(ctx, "ANALYZE console_spend_facts"); err != nil {
		return nil, err
	}
	if capture != nil && capture.persist {
		// Include legacy-only attempts as well as billing rows so a companion
		// outside the warm slice can invalidate this slice later.
		var identities, receipts, claims, evidence []byte
		if err = snapshot.QueryRowContext(ctx, `SELECT coalesce(jsonb_agg(DISTINCT `+spendIdentityDigestSQL+`),'[]') FROM console_spend_facts`).Scan(&identities); err != nil {
			return nil, err
		}
		if err = snapshot.QueryRowContext(ctx, `SELECT coalesce(jsonb_agg(DISTINCT rid),'[]'), coalesce(jsonb_agg(DISTINCT encode(sha256(convert_to(`+billingSiteSQL+`||E'\n'||coalesce(upstream_key_hash,'')||E'\n'||rid,'UTF8')),'hex')),'[]') FROM console_spend_facts CROSS JOIN LATERAL unnest(billing_request_ids) AS t(rid)`).Scan(&receipts, &claims); err != nil {
			return nil, err
		}
		if err = snapshot.QueryRowContext(ctx, `SELECT coalesce(jsonb_agg(event_id),'[]') FROM console_spend_facts WHERE status=403 AND coalesce(upstream_error_sha256,'')=''`).Scan(&evidence); err != nil {
			return nil, err
		}
		for _, pair := range []struct {
			raw    []byte
			target *[]string
		}{
			{identities, &capture.identities}, {receipts, &capture.receipts}, {claims, &capture.claims}, {evidence, &capture.evidence},
		} {
			if err = json.Unmarshal(pair.raw, pair.target); err != nil {
				return nil, err
			}
		}
	}
	operation.stage("receipt_claims")
	claimQuery := billingClaimsSQL
	var narrow, indexed bool
	// A full Go ledger page has at most 5,000 facts and 15,000 identifiers.
	// The batched GIN probe handles that set once per partition; limiting it to
	// 256 facts sent ordinary model filters back to a full history expansion.
	if err = snapshot.QueryRowContext(ctx, "SELECT count(*)<=? FROM (SELECT 1 FROM console_spend_facts WHERE event_id IS NOT NULL LIMIT ?) f", billingFactBatchSize, billingFactBatchSize+1).Scan(&narrow); err != nil {
		return nil, err
	}
	if projectedClaims {
		claimQuery = projectedBillingClaimsSQL(narrow)
		operation.stage("receipt_claims_projection")
	} else if narrow {
		if err = snapshot.QueryRowContext(ctx, "SELECT coalesce((SELECT indisvalid FROM pg_index WHERE indexrelid=to_regclass(?)),false)", receiptIndex).Scan(&indexed); err != nil {
			return nil, err
		}
		if indexed {
			claimQuery = billingClaimsSeekSQL
			operation.stage("receipt_claims_index")
		}
	}
	claimQuery = strings.ReplaceAll(claimQuery, "FROM facts", "FROM "+billingTable)
	if _, err = snapshot.ExecContext(ctx, claimQuery); err != nil {
		return nil, fmt.Errorf("billing receipt claims: %w", err)
	}
	if !narrow {
		if _, err = snapshot.ExecContext(ctx, "CREATE INDEX ON console_spend_claims(rid)"); err != nil {
			return nil, err
		}
		if _, err = snapshot.ExecContext(ctx, "ANALYZE console_spend_claims"); err != nil {
			return nil, err
		}
	}
	operation.stage("legacy_completions")
	totals := map[string]*attributedSpend{}
	sums := map[string]*big.Rat{}
	ensure := func(source, provider, model, upstream string) *attributedSpend {
		id := billingRowID(source, provider, model, upstream)
		if totals[id] == nil {
			totals[id] = &attributedSpend{Source: source, Provider: provider, Model: model, UpstreamModel: upstream, Status: "complete", From: from, To: to, Scope: "matched_requests"}
			sums[id] = new(big.Rat)
		}
		return totals[id]
	}
	// The full join already checked companions outside the time window, before
	// filtering aligned billing. Reuse its exact missing-correlation counts.
	rows, err := snapshot.QueryContext(ctx, `SELECT source_id,provider,model,upstream_model,sum(legacy_count)::bigint FROM console_spend_facts WHERE event_id IS NULL GROUP BY source_id,provider,model,upstream_model`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var source, provider, model, upstream string
		var count int
		if err = rows.Scan(&source, &provider, &model, &upstream, &count); err != nil {
			rows.Close()
			return nil, err
		}
		item := ensure(source, provider, model, upstream)
		item.Total += count
		item.Missing += count
		item.LegacyMissing += count
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	operation.stage("ledger_pages")
	bindings, err := s.receiptBindings(ctx, owner)
	if err != nil {
		return nil, err
	}
	if capture != nil {
		capture.binding = spendBindingDigest(bindings)
	}
	rowErrors := map[string]bool{}
	claimed := map[string]string{}
	cursor := ""
	pages := 0
	began := time.Now()
	defer func() {
		if resultErr != nil {
			log.Printf("event=channel_spend_incomplete pages=%d channel_models=%d duration_ms=%d", pages, len(totals), time.Since(began).Milliseconds())
		}
	}()
	for {
		operation.stage("fact_page")
		rows, err := snapshot.QueryContext(ctx, `SELECT event_id,source_id,COALESCE(instance_id,''),COALESCE(request_id,''),COALESCE(attempt_id,''),provider,model,upstream_model,key_id,at_ms,COALESCE(started_ms,at_ms),`+billingSiteSQL+`,COALESCE(upstream_key_hash,''),CAST(COALESCE(to_json(billing_request_ids),'[]') AS VARCHAR),completions,COALESCE(status,0),COALESCE(upstream_error_sha256,''),COALESCE(endpoint,''),
 failed_event IS NOT NULL FROM console_spend_facts WHERE event_id>? ORDER BY event_id LIMIT ?`, cursor, billingFactBatchSize)
		if err != nil {
			return nil, err
		}
		facts := []billingFact{}
		for rows.Next() {
			var b billingFact
			var ids []byte
			if err = rows.Scan(&b.Event, &b.Source, &b.Instance, &b.Request, &b.Attempt, &b.Provider, &b.Model, &b.Upstream, &b.Key, &b.At, &b.Started, &b.Base, &b.Hash, &ids, &b.Completions, &b.Status, &b.ErrorSHA256, &b.Endpoint, &b.Failed2xxNoUsage); err != nil {
				rows.Close()
				return nil, err
			}
			if err = json.Unmarshal(ids, &b.IDs); err != nil {
				rows.Close()
				return nil, err
			}
			facts = append(facts, b)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		if len(facts) == 0 {
			break
		}
		pageStart := cursor
		cursor = facts[len(facts)-1].Event
		pages++
		operation.stage("error_evidence")
		if err = s.supplementBillingErrorEvidence(ctx, facts); err != nil {
			return nil, err
		}
		windows := map[string][2]int64{}
		selectedBindings := map[string]receiptScope{}
		ids := map[string]bool{}
		accounts := map[string]bool{}
		for _, b := range facts {
			item := ensure(b.Source, b.Provider, b.Model, b.Upstream)
			item.Total++
			if b.Completions > 1 {
				item.Ambiguous++
				continue
			}
			if len(b.IDs) == 0 && !confirmedBalanceRejection(b) {
				item.Missing++
				item.HeaderMissing++
				if item.MissingStatuses == nil {
					item.MissingStatuses = map[string]int{}
				}
				item.MissingStatuses[strconv.Itoa(b.Status)]++
				if b.Failed2xxNoUsage {
					item.Failed2xxNoUsage++
				}
				capture.markSample(item, b, "missing_response_identifier")
				continue
			}
			matches := bindings[subBindingSite(b.Base)+"\n"+b.Hash]
			if len(matches) != 1 || b.Hash == "" || b.Base == "" {
				item.Missing++
				item.Unbound++
				continue
			}
			scope := matches[0]
			if capture != nil {
				if b.Base != scope.Site {
					capture.unsafe = true // noncanonical historical alias can share a receipt
				}
				capture.account(b, scope.Account)
			}
			if siteRateCoefficient(scope.RateCoefficient) != 1 {
				if item.RateCoefficients == nil {
					item.RateCoefficients = map[string]float64{}
				}
				item.RateCoefficients[scope.Account] = siteRateCoefficient(scope.RateCoefficient)
			}
			selectedBindings[b.Event] = scope
			key := scope.Account
			accounts[scope.Account] = true
			window, exists := windows[key]
			lo := min(b.Started, b.At) - 60000
			if !exists {
				window = [2]int64{max(0, lo), min(time.Now().UnixMilli(), max(to*1000, b.At+60000))}
			} else {
				window[0] = min(window[0], max(0, lo))
				window[1] = max(window[1], min(time.Now().UnixMilli(), max(to*1000, b.At+60000)))
			}
			windows[key] = window
			for _, id := range siteReceiptIDs(b.IDs, scope.Kind) {
				ids[id] = true
			}
		}
		operation.stage("queue_windows")
		if (capture == nil || !capture.persist) && len(windows) > 0 {
			err = s.queueAccountSpendWindows(ctx, windows)
		}
		if err != nil {
			return nil, err
		}
		// Look for competing claims across ALL sources and caller keys, not just the
		// currently selected row. A duplicated ID must never charge two different keys.
		ownership := map[string]int{}
		if len(ids) > 0 {
			// Seek the same immutable page in the analytical snapshot. Avoid
			// serializing every receipt to JSON and reparsing it in PostgreSQL.
			// Competitors still come from the global, unfiltered claim set.
			operation.stage("receipt_claim_lookup")
			claimsSQL := `WITH target AS (
 SELECT DISTINCT ` + billingSiteSQL + ` AS upstream_base,coalesce(upstream_key_hash,'') AS upstream_key_hash,unnest(billing_request_ids) AS rid
 FROM console_spend_facts WHERE event_id>? AND event_id<=?)
 SELECT t.upstream_base,t.upstream_key_hash,t.rid,c.n FROM target t JOIN console_spend_claims c USING(upstream_base,upstream_key_hash,rid)`
			rows, err = snapshot.QueryContext(ctx, claimsSQL, pageStart, cursor)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var base, hash, id string
				var n int
				if err = rows.Scan(&base, &hash, &id, &n); err != nil {
					rows.Close()
					return nil, err
				}
				ownership[receiptOwnerKey(base, hash, id)] = n
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return nil, err
			}
		}
		if err = s.engine.addRetiredClaims(ctx, snapshot, ownership); err != nil {
			return nil, err
		}
		type bill struct {
			ID   int64
			Cost string
		}
		// Read coverage and cached rows from the same snapshot. Otherwise a scan
		// completing between the two reads can falsely label a newly saved bill absent.
		operation.stage("ledger_snapshot")
		ledger, err := s.control.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			return nil, err
		}
		defer ledger.Rollback()
		logs := map[string][]bill{}
		if len(ids) > 0 {
			// Receipt identity includes the remote key. Independent account/request
			// arrays form a cross-product and skip the middle column of the
			// (account_id,key_id,request_id) index, rescanning unrelated keys on
			// every page. Match only the authorized, already-resolved tuples.
			var accounts, requests []string
			var keys []int64
			seen := map[string]bool{}
			for _, fact := range facts {
				scope, ok := selectedBindings[fact.Event]
				if !ok {
					continue
				}
				for _, id := range siteReceiptIDs(fact.IDs, scope.Kind) {
					identity := receiptIdentity(scope.Account, scope.Key, id)
					if seen[identity] {
						continue
					}
					seen[identity] = true
					accounts = append(accounts, scope.Account)
					keys = append(keys, scope.Key)
					requests = append(requests, id)
				}
			}

			// Before the first ANALYZE, PostgreSQL may pick the time index
			// for every request and rescan the same account/key thousands of
			// times. Use a single hash join in that case. On an established
			// ledger keep the indexed probes, avoiding a full scan per page.
			// Planner settings are confined to this read-only transaction.
			operation.stage("receipt_lookup")
			lookupStarted := time.Now()
			var analyzed bool
			if err = ledger.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM pg_stats WHERE tablename='console_sub_spend_logs' AND attname='request_id'
 AND schemaname=(SELECT n.nspname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE c.oid='console_sub_spend_logs'::regclass) AND n_distinct<>0)`).Scan(&analyzed); err != nil {
				return nil, err
			}
			plan := "SET LOCAL enable_hashjoin=off; SET LOCAL enable_mergejoin=off"
			if !analyzed {
				plan = "SET LOCAL enable_nestloop=off; SET LOCAL enable_mergejoin=off"
			}
			if _, err = ledger.ExecContext(ctx, plan); err != nil {
				return nil, err
			}
			rows, err = ledger.QueryContext(ctx, `SELECT l.account_id,l.key_id,l.log_id,l.request_id,l.actual_cost::text
 FROM unnest($1::text[],$2::bigint[],$3::text[]) AS wanted(account_id,key_id,request_id)
 JOIN console_sub_spend_logs l USING(account_id,key_id,request_id)`, accounts, keys, requests)
			if elapsed := time.Since(lookupStarted); elapsed >= time.Second || err != nil {
				log.Printf("event=channel_spend_receipt_lookup page=%d identities=%d duration_ms=%d failed=%t", pages, len(requests), elapsed.Milliseconds(), err != nil)
			}
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var account, rid, cost string
				var key, id int64
				if err = rows.Scan(&account, &key, &id, &rid, &cost); err != nil {
					rows.Close()
					return nil, err
				}
				identity := receiptIdentity(account, key, rid)
				logs[identity] = append(logs[identity], bill{id, cost})
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return nil, err
			}
		}
		coverage := map[string]ledgerCoverage{}
		if len(accounts) > 0 {
			accountIDs := make([]string, 0, len(accounts))
			for account := range accounts {
				accountIDs = append(accountIDs, account)
			}
			operation.stage("coverage_lookup")
			rows, err = ledger.QueryContext(ctx, `SELECT account_id,covered_from,covered_to,checked_at,error<>'' FROM console_sub_account_spend_cache WHERE account_id=ANY($1)`, accountIDs)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var account string
				var state ledgerCoverage
				if err = rows.Scan(&account, &state.From, &state.To, &state.Checked, &state.Failed); err != nil {
					rows.Close()
					return nil, err
				}
				coverage[account] = state
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return nil, err
			}
			if len(coverage) != len(accounts) {
				return nil, sql.ErrNoRows
			}
		}
		if err = ledger.Commit(); err != nil {
			return nil, err
		}
		operation.stage("receipt_aggregate")
		for _, b := range facts {
			scope, ok := selectedBindings[b.Event]
			if !ok {
				continue
			}
			item := ensure(b.Source, b.Provider, b.Model, b.Upstream)
			state := coverage[scope.Account]
			if state.Checked > 0 && (item.CheckedAt == 0 || state.Checked/1000 < item.CheckedAt) {
				item.CheckedAt = state.Checked / 1000
			}
			found := map[int64]bill{}
			ambiguous := false
			for _, id := range siteReceiptIDs(b.IDs, scope.Kind) {
				if ownership[receiptOwnerKey(b.Base, b.Hash, id)] > 1 {
					ambiguous = true
				}
				for _, log := range logs[receiptIdentity(scope.Account, scope.Key, id)] {
					found[log.ID] = log
				}
			}
			if ambiguous || len(found) > 1 {
				item.Ambiguous++
				continue
			}
			if len(found) == 0 {
				// Only the two verified sub2api pre-forward rejection responses are
				// zero-cost evidence. A status code, failed stream, missing bill or
				// current account balance alone is never evidence. A real bill wins.
				if confirmedBalanceRejection(b) {
					item.ConfirmedUnbilled++
					continue
				}
				if capture != nil {
					capture.unmatched(b, scope.Account)
					continue
				}
				if state.Failed {
					rowErrors[billingRowID(b.Source, b.Provider, b.Model, b.Upstream)] = true
				} else if state.provesAbsence(min(b.Started, b.At), b.At) {
					// This only proves that the last complete scan found no receipt.
					// It does not prove zero cost or that a delayed bill cannot appear.
					item.absentReceipt(b.Status, b.Failed2xxNoUsage)
					capture.markSample(item, b, "receipt_absent_after_sync")
				}
				continue
			}
			for _, log := range found {
				receipt := receiptIdentity(scope.Account, scope.Key, strconv.FormatInt(log.ID, 10))
				if previous, exists := claimed[receipt]; exists && previous != b.Event {
					item.Ambiguous++
					continue
				}
				claimed[receipt] = b.Event
				value, ok := new(big.Rat).SetString(log.Cost)
				if !ok || value.Sign() < 0 {
					return nil, errors.New("invalid receipt cost")
				}
				if capture != nil {
					capture.addCost(b, scope.Account, value)
				}
				// Convert each exactly attributed receipt once, before aggregation:
				// one provider may have used different accounts in this window.
				if factor := siteRateCoefficient(scope.RateCoefficient); factor != 1 {
					coefficient, _ := new(big.Rat).SetString(strconv.FormatFloat(factor, 'f', -1, 64))
					value.Mul(value, coefficient)
				}
				sums[billingRowID(b.Source, b.Provider, b.Model, b.Upstream)].Add(sums[billingRowID(b.Source, b.Provider, b.Model, b.Upstream)], value)
				item.Matched++
			}
		}
	}
	if pages > 1 {
		log.Printf("event=channel_spend_batched pages=%d rows=%d duration_ms=%d", pages, len(totals), time.Since(began).Milliseconds())
	}
	out := make([]attributedSpend, 0, len(totals))
	for id, item := range totals {
		amount, _ := sums[id].Float64()
		item.SyncError = rowErrors[id]
		item.MatchedAmount = amount
		finishAttributedSpend(item, amount, claimsComplete, evictedBefore)
		out = append(out, *item)
	}
	return out, nil
}

func finishAttributedSpend(item *attributedSpend, amount float64, claimsComplete bool, evictedBefore int64) {
	item.Pending = max(0, item.Total-item.Matched-item.ConfirmedUnbilled-item.Missing-item.Ambiguous-item.AbsentReceipts)
	item.Refreshing = item.Pending > 0
	item.Status, item.HistoryReason, item.Amount = "complete", "", nil
	switch {
	case !claimsComplete || item.From*1000 < evictedBefore:
		item.Status = "history_limited"
		if !claimsComplete {
			item.HistoryReason = "ownership_history_incomplete"
			item.Message = "历史账单归属证据不完整；暂计金额仅按当前留存记录匹配，可能因历史冲突或缺失而调整，不是完整消费或可信下限"
		} else {
			item.HistoryReason = "requested_range_evicted"
			item.Message = "所选时间范围包含已淘汰的请求历史；暂计金额仅包含当前留存记录的匹配部分，不是完整消费"
		}
	case item.Ambiguous > 0:
		item.Status = "ambiguous"
		item.Message = "账单标识对应多个请求或多条账单，不能准确归属"
	case item.Missing > 0:
		item.Status = "unmatched"
		item.Message = "部分请求缺少上游响应标识或账号关联，不能用共享 Key 总额替代"
	case item.SyncError:
		item.Status = "error"
		item.Message = "站点账单查询失败，后台会自动重试；未匹配金额不按零处理"
	case item.Pending == 0 && item.AbsentReceipts > 0:
		item.Status = "unmatched"
		item.Message = "账单日志已同步，但仍未找到部分请求的账单；金额未知，不按零消费处理"
	case item.Matched+item.ConfirmedUnbilled < item.Total:
		item.Status = "pending"
		item.Message = "正在逐请求同步账单；尚未匹配的请求不按零消费处理"
	default:
		item.Amount = &amount
		item.Message = "按当前来源、调用 Key、渠道、模型、端点与流式筛选关联；每条账单只计一次"
	}
}
func (s *Service) receiptBindings(ctx context.Context, owner string) (map[string][]receiptScope, error) {
	out := map[string][]receiptScope{}
	// Every receipt in this response uses one consistent settings snapshot,
	// including accounts present in both the key index and routing keys.
	tx, err := s.control.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	add := func(base, hash string, scope receiptScope) {
		site := subBindingSite(base)
		if site == "" || hash == "" || scope.Key <= 0 {
			return
		}
		scope.Site = site
		k := site + "\n" + hash
		for _, old := range out[k] {
			if old.Account == scope.Account && old.Key == scope.Key {
				return
			}
		}
		out[k] = append(out[k], scope)
	}
	rows, err := tx.QueryContext(ctx, `SELECT a.id,a.base,i.key_hash,i.remote_key_id,i.group_id,a.provider_kind,a.rate_coefficient FROM console_sub_key_index i JOIN console_sub_accounts a ON a.id=i.account_id WHERE a.owner=$1
 UNION SELECT a.id,h.site,h.key_hash,h.remote_key_id,h.group_id,a.provider_kind,a.rate_coefficient
 FROM console_upstream_history h JOIN console_sub_accounts a ON a.id=h.account_id AND a.base=h.site WHERE a.owner=$1`, owner)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var account, base, hash, kind string
		var key, group int64
		var coefficient float64
		if err = rows.Scan(&account, &base, &hash, &key, &group, &kind, &coefficient); err != nil {
			rows.Close()
			return nil, err
		}
		add(base, hash, receiptScope{Account: account, Key: key, Group: group, Kind: kind, RateCoefficient: coefficient})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	// Imported business keys are available immediately, without waiting for the
	// account-wide key index to refresh. Decrypted values never leave this method.
	rows, err = tx.QueryContext(ctx, `SELECT a.id,a.base,t.routing_key_id,t.group_id,t.encrypted_routing_key,a.provider_kind,a.rate_coefficient FROM console_sub_accounts a JOIN console_sub_targets t ON t.account_id=a.id WHERE a.owner=$1 AND t.routing_key_id>0 AND t.encrypted_routing_key<>''`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var account, base, encrypted, kind string
		var key, group int64
		var coefficient float64
		if err = rows.Scan(&account, &base, &key, &group, &encrypted, &kind, &coefficient); err != nil {
			return nil, err
		}
		secret, e := s.control.decrypt(encrypted)
		if e != nil {
			continue
		}
		add(base, tokenHash(secret), receiptScope{Account: account, Key: key, Group: group, Kind: kind, RateCoefficient: coefficient})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	return out, tx.Commit()
}
