package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"
)

type managementFreshProof struct {
	Epochs          map[string]string
	Stamp           string
	ExportStamp     string
	ReceiptStamp    string
	DisplayVersion  string
	CurrentExport   bool
	HeadersRevision int64
	Until           time.Time
	Facts           []managementGatewayFacts
	Accounts        []subAccount
}
type managementComputedPage struct {
	Proof    managementFreshProof
	Page     managementPageResponse
	Bytes    int
	Plan     []byte
	ListPlan *managementListPagingPlan
}
type managementComputedPages struct {
	mu    sync.Mutex
	pages map[string]managementComputedPage
	order []string
	bytes int
}

func (c *managementComputedPages) get(key string) (managementComputedPage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, exists := c.pages[key]
	if exists {
		// A directory is used on every new page. Keep it recent while admitting
		// hydrated pages, so sequential navigation cannot evict its own plan.
		for i, k := range c.order {
			if k == key {
				c.order = append(append(c.order[:i], c.order[i+1:]...), key)
				break
			}
		}
	}
	return entry, exists
}

func managementComputedKey(owner string, f managementQueryFilters, cursor string) string {
	return tokenHash(owner + "\x00" + mustJSON(f) + "\x00" + cursor + "\x00" + currentFingerprintCatalog().referenceKey)
}

func (s *Service) managementReadProof(ctx context.Context, db controlQueryDB, owner string) (managementFreshProof, time.Time, error) {
	if pool, ok := db.(*sql.DB); ok {
		tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			return managementFreshProof{}, time.Time{}, err
		}
		defer tx.Rollback()
		return s.managementReadProof(ctx, tx, owner)
	}
	proof := managementFreshProof{}
	stages := newManagementReadTimeline(ctx, "proof_compact")
	defer stages.finish()
	compact, err := readManagementCompactProof(ctx, db, owner)
	if err != nil || !compact.ready {
		return proof, time.Time{}, err
	}
	if s.engine == nil {
		return proof, time.Time{}, nil
	}
	var epoch []byte
	var price []byte
	var overrides []byte
	var copyOrigins string
	var until sql.NullTime
	var now time.Time
	var backendPID int
	stages.next("proof_epochs")
	// Engine-origin classification also depends on historical user overrides.
	// Include row generations in the same round trip so concurrent A->B->A edits
	// cannot escape the fence while avoiding a second SQL query per proof read.
	query := `SELECT (SELECT jsonb_agg(jsonb_build_array(relation_name,revision) ORDER BY relation_name) FROM console_management_view_epoch WHERE relation_name<>'console_sub_account_headers'),transaction_timestamp(),(SELECT min(deadline) FROM (SELECT deadline FROM console_configured_checks WHERE state='running' AND deadline>transaction_timestamp() UNION ALL SELECT deadline FROM console_direct_checks WHERE state='running' AND deadline>transaction_timestamp() UNION ALL SELECT deadline FROM console_model_fingerprints WHERE state='running' AND deadline>transaction_timestamp()) d), (SELECT revision FROM console_management_view_epoch WHERE relation_name='console_sub_account_headers'), (SELECT COALESCE(jsonb_agg(jsonb_build_array(to_jsonb(p),p.xmin::text) ORDER BY model),'[]'::jsonb) FROM ` + pgx.Identifier{s.engine.historyPath, "prices"}.Sanitize() + ` p),pg_backend_pid(),
 (SELECT COALESCE(jsonb_agg(jsonb_build_array(source_id,provider,id,row_version) ORDER BY source_id,provider,id,row_version),'[]'::jsonb)
  FROM (SELECT DISTINCT o.source_id,p->>'provider' AS provider,o.id,o.xmin::text AS row_version FROM console_channel_settings_operations o
  CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(o.public_result->'previews')='array' THEN o.public_result->'previews' ELSE '[]'::jsonb END) p
  WHERE o.status<>'rejected' AND p->>'provider' IS NOT NULL AND
  (p->>'created'='true' OR p->'before'->'engine' IS DISTINCT FROM p->'after'->'engine'
  OR p->'before'->'base_url' IS DISTINCT FROM p->'after'->'base_url')) origins),
 (SELECT COALESCE(md5(string_agg(jsonb_build_array(c.source_id,c.provider,c.fingerprint)::text,',' ORDER BY c.source_id,c.provider)),'')
  FROM console_configured_channels c JOIN console_sources s ON s.id=c.source_id AND s.enabled WHERE c.provider NOT LIKE 'sub2api-copy-%')`
	if err = db.QueryRowContext(ctx, query).Scan(&epoch, &now, &until, &proof.HeadersRevision, &price, &backendPID, &overrides, &copyOrigins); err != nil {
		return proof, now, err
	}
	managementDatabaseSession(ctx, db, "proof", backendPID, now)
	var versions [][]json.RawMessage
	if err = json.Unmarshal(epoch, &versions); err != nil {
		return proof, now, err
	}
	proof.Epochs = map[string]string{}
	for _, v := range versions {
		if len(v) != 2 {
			return proof, now, errors.New("invalid management epoch")
		}
		var relation string
		if json.Unmarshal(v[0], &relation) != nil {
			return proof, now, errors.New("invalid management relation")
		}
		proof.Epochs[relation] = string(v[1])
	}
	stages.next("proof_overrides")
	proof.Stamp = tokenHash(mustJSON([]any{compact.revision, string(epoch), string(price), string(overrides), copyOrigins}))
	exportedEpoch := make(map[string]string, len(proof.Epochs))
	for relation, value := range proof.Epochs {
		if relation != "console_control_snapshots" {
			exportedEpoch[relation] = value
		}
	}
	proof.ExportStamp = tokenHash(mustJSON([]any{compact.revision, exportedEpoch, string(price), string(overrides), copyOrigins}))
	if accounts := proof.Epochs["console_sub_accounts"]; accounts != "" {
		proof.ReceiptStamp = tokenHash(mustJSON([]any{compact.receipts, accounts}))
		if summaries, usage := proof.Epochs["console_sub_model_summaries"], proof.Epochs["console_sub_usage"]; summaries != "" && usage != "" {
			proof.DisplayVersion = tokenHash(mustJSON([]string{"management-display-groups-v2", compact.revision, summaries, accounts, usage}))
		}
	}
	if until.Valid {
		proof.Until = until.Time
	}
	stages.next("proof_headers")
	proof.Accounts, err = readSubAccountHeaders(ctx, db, owner, "")
	if err != nil {
		return managementFreshProof{}, now, err
	}
	return proof, now, nil
}

// Return request-local columns for callers that still need to deliver the page.
// Retention deep-clones them independently and keeps its existing failure rules.
func (s *Service) rememberManagementPage(key string, proof *managementFreshProof, page managementPageResponse) *managementColumnPage {
	if proof == nil || proof.Stamp == "" {
		return nil
	}
	columns, err := encodeManagementColumnPage(page)
	if err != nil {
		return nil
	}
	s.rememberManagementColumnPage(key, proof, columns)
	// The live prepared-page helper normalizes nil Rows to an empty slice.
	// Keep the original write path for this legacy shape, including JSON null.
	if columns.Rows == nil {
		return nil
	}
	return &columns
}

func (s *Service) rememberManagementColumnPage(key string, proof *managementFreshProof, columns managementColumnPage) {
	if proof == nil || proof.Stamp == "" {
		return
	}
	// Persist one complete lossless representation. JSON roundtrip discards
	// the wire structs' shadowed legacy fields, which otherwise retain the
	// entire expanded result graph in addition to the columns. Admission must
	// measure this retained representation: expanded rows repeat each model's
	// evidence in targets/checks/selection and can exceed the budget while the
	// canonical columns fit comfortably inside it.
	encodedColumns, err := json.Marshal(columns)
	if err != nil {
		return
	}
	s.rememberManagementColumnBytes(key, proof, encodedColumns, columns.ReadAtMS, columns.ReadAtMS)
}

// Only trusted json.Marshal output for a complete managementColumnPage enters
// here. HTTP validation can move the dynamic read clock to headers (JSON zero),
// so restore that ONE typed top-level field after the independent JSON clone.
// Its required, non-omitempty decimal integer is the only byte-length change;
// account for the original canonical representation, not the smaller HTTP one.
// No byte patching, caller aliases, cache lifetime or proof rules are changed.
func (s *Service) rememberManagementColumnBytes(key string, proof *managementFreshProof, encodedColumns []byte, encodedAt, retainedAt int64) {
	if proof == nil || proof.Stamp == "" {
		return
	}
	storedBytes := len(encodedColumns) + len(strconv.FormatInt(retainedAt, 10)) - len(strconv.FormatInt(encodedAt, 10))
	if storedBytes > 16<<20 {
		log.Printf("management_computation_store skipped=true reason=wire_size bytes=%d", storedBytes)
		return
	}
	var immutable managementColumnPage
	if json.Unmarshal(encodedColumns, &immutable) != nil || immutable.ReadAtMS != encodedAt {
		return
	}
	immutable.ReadAtMS = retainedAt
	compact := immutable.managementPageResponse
	compact.Format = "management-page-v1"
	compact.Rows = make([]managementQueryRow, len(immutable.Rows))
	for i, row := range immutable.Rows {
		compact.Rows[i] = row.managementQueryRow
		compact.Rows[i].Target = row.Target.subTarget
	}
	compact.preparedColumns = &immutable
	s.rememberManagementEntry(key, proof, managementComputedPage{Page: compact, Bytes: storedBytes})
}

func (s *Service) rememberManagementEntry(key string, proof *managementFreshProof, entry managementComputedPage) {
	if proof == nil || proof.Stamp == "" || entry.Bytes > 16<<20 {
		return
	}
	c := &s.managementComputed
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pages == nil {
		c.pages = map[string]managementComputedPage{}
	}
	if old, ok := c.pages[key]; ok {
		c.bytes -= old.Bytes
		delete(c.pages, key)
		for i, k := range c.order {
			if k == key {
				c.order = append(c.order[:i], c.order[i+1:]...)
				break
			}
		}
	}
	for len(c.order) > 0 && (len(c.order) >= 4 || c.bytes+entry.Bytes > 16<<20) {
		old := c.order[0]
		c.order = c.order[1:]
		c.bytes -= c.pages[old].Bytes
		delete(c.pages, old)
	}
	entry.Proof = managementRetainedProof(*proof)
	c.pages[key] = entry
	c.order = append(c.order, key)
	c.bytes += entry.Bytes
}

func managementRetainedProof(proof managementFreshProof) managementFreshProof {
	minimal := proof
	if minimal.CurrentExport {
		minimal.Stamp = minimal.ExportStamp
	}
	minimal.Accounts = nil
	minimal.Facts = make([]managementGatewayFacts, len(proof.Facts))
	for i, f := range proof.Facts {
		minimal.Facts[i] = managementGatewayFacts{Source: f.Source, Revision: f.Revision, ConfigRevision: f.ConfigRevision, AtomicSnapshot: f.AtomicSnapshot}
	}
	return minimal
}

func verifyManagementFacts(ctx context.Context, facts []managementGatewayFacts) error {
	g, child := errgroup.WithContext(ctx)
	g.SetLimit(4)
	for _, f := range facts {
		g.Go(func() error { return verifyManagementGateway(child, f) })
	}
	return g.Wait()
}

// Reuse a computation only after live authorization and revision checks prove
// it describes this request's CURRENT PostgreSQL snapshot and gateway config.
// No stale result is published while validation/recomputation is pending.
func (s *Service) currentComputedManagementPage(ctx context.Context, owner, key string) (managementPageResponse, bool, error) {
	return s.currentComputedManagementPageMode(ctx, owner, key, false)
}
func (s *Service) currentComputedManagementPageMode(ctx context.Context, owner, key string, compact bool) (managementPageResponse, bool, error) {
	ctx = managementTraceContext(ctx)
	entry, exists := s.managementComputed.get(key)
	if !exists {
		log.Printf("management_current_miss reason=absent request_id=%s", consoleRequestID(ctx))
		return managementPageResponse{}, false, nil
	}
	proof, now, valid, err := s.currentManagementProof(ctx, owner, entry.Proof)
	if err != nil || !valid {
		return managementPageResponse{}, false, err
	}
	page := entry.Page
	proof.Facts = entry.Proof.Facts
	page.currentProof = &proof
	page.ReadAtMS = now.UnixMilli()
	current := map[string]subAccount{}
	for _, a := range proof.Accounts {
		current[a.ID] = a
	}
	page.Accounts = append([]subAccount{}, entry.Page.Accounts...)
	for i, a := range page.Accounts {
		fresh, ok := current[a.ID]
		if !ok {
			return managementPageResponse{}, false, nil
		}
		fresh.ActiveGroups, fresh.CompletedGroups = a.ActiveGroups, a.CompletedGroups
		page.Accounts[i] = fresh
	}
	page.Rows = append([]managementQueryRow{}, entry.Page.Rows...)
	for i := range page.Rows {
		if fresh, ok := current[page.Rows[i].Account.ID]; ok {
			page.Rows[i].Account = fresh
		}
	}
	if !compact {
		wire, err := currentManagementColumnPage(page)
		if err != nil {
			return managementPageResponse{}, false, err
		}
		full, err := expandManagementColumnPage(wire)
		if err != nil {
			return managementPageResponse{}, false, err
		}
		return full, true, nil
	}
	return page, true, nil
}

func (s *Service) currentManagementProof(ctx context.Context, owner string, expected managementFreshProof) (managementFreshProof, time.Time, bool, error) {
	if managementListView(ctx) {
		// Use the post-gateway RR snapshot to verify source identity and
		// database versions in one checkout even when no hydration follows.
		var snapshot managementCurrentSnapshot
		proof, at, valid, err := s.currentManagementProofRetaining(ctx, owner, expected, &snapshot)
		if snapshot.tx != nil {
			_ = snapshot.tx.Rollback()
		}
		return proof, at, valid, err
	}
	return s.currentManagementProofRetaining(ctx, owner, expected, nil)
}

type managementProofMissesKey struct{}
type managementProofMisses struct{ rejected []managementFreshProof }

// Paging hydrates in the second, freshly verified RR snapshot rather than
// closing it and opening a third snapshot to prove the SAME versions again.
// Ownership of tx transfers only on a completely successful live proof.
type managementCurrentSnapshot struct {
	tx        *sql.Tx
	directory *managementDirectoryScope
}

func (s *Service) currentManagementProofRetaining(ctx context.Context, owner string, expected managementFreshProof, retained *managementCurrentSnapshot) (_ managementFreshProof, _ time.Time, matched bool, resultErr error) {
	// A cache, validator and directory can all point at the exact same rejected
	// proof. Skip duplicate work within this request. No successful proof or
	// failure is shared across requests or used to authorize a fresh result.
	if misses, ok := ctx.Value(managementProofMissesKey{}).(*managementProofMisses); ok {
		for _, previous := range misses.rejected {
			if managementValidatorProofEqual(expected, previous) {
				log.Printf("management_current_miss reason=already_rejected request_id=%s", consoleRequestID(ctx))
				return managementFreshProof{}, time.Time{}, false, nil
			}
		}
		defer func() {
			if !matched && resultErr == nil && ctx.Err() == nil {
				misses.rejected = append(misses.rejected, expected)
			}
		}()
	}
	// The current proof is cheap and monotonic. Sandwich one live gateway
	// authorization/revision read between two PostgreSQL proofs instead of
	// performing two remote round trips around one database snapshot. Equal
	// proofs establish that the complete stored page was current at the live
	// gateway read. Headers are compared too, even though balance changes do
	// not invalidate the retained channel computation between requests.
	readProof := func() (managementFreshProof, time.Time, bool, error) {
		defer managementReadSpan(ctx, "current_database_proof")()
		tx, err := s.control.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			return managementFreshProof{}, time.Time{}, false, err
		}
		defer tx.Rollback()
		endSources := managementReadSpan(ctx, "sources")
		sources, err := s.control.managementSourcesFrom(ctx, tx)
		endSources()
		if err != nil || verifyManagementSources(sources, expected.Facts) != nil {
			return managementFreshProof{}, time.Time{}, false, err
		}
		p, at, err := s.managementReadProof(ctx, tx, owner)
		return p, at, true, err
	}
	proof, now, sourcesMatch, err := readProof()
	if err != nil || !sourcesMatch {
		return managementFreshProof{}, time.Time{}, false, err
	}
	valid := func(p managementFreshProof, at time.Time) bool {
		return managementProofStamp(p, expected.CurrentExport) != "" && managementProofStamp(p, expected.CurrentExport) == expected.Stamp &&
			(expected.Until.IsZero() || at.Before(expected.Until))
	}
	if !valid(proof, now) {
		changed := []string{}
		for relation, value := range proof.Epochs {
			if expected.CurrentExport && relation == "console_control_snapshots" {
				continue
			}
			if expected.Epochs[relation] != value && strings.HasPrefix(relation, "console_") && len(relation) < 80 {
				changed = append(changed, relation)
			}
		}
		sort.Strings(changed)
		log.Printf("management_current_miss reason=proof relations=%s request_id=%s", strings.Join(changed, ","), consoleRequestID(ctx))
		return managementFreshProof{}, time.Time{}, false, nil
	}
	if err = verifyManagementFacts(ctx, expected.Facts); err != nil {
		if errors.Is(err, errManagementSourceRevision) {
			return managementFreshProof{}, time.Time{}, false, nil
		}
		return managementFreshProof{}, time.Time{}, false, err
	}
	verifySources := func() error {
		current, err := s.readManagementSources(ctx)
		if err != nil {
			return err
		}
		return verifyManagementSources(current, expected.Facts)
	}
	var tx *sql.Tx
	var directory *managementDirectoryScope
	transferred := false
	afterCtx := ctx
	afterDB := controlQueryDB(s.control.db)
	if retained != nil {
		tx, err = s.control.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			return managementFreshProof{}, time.Time{}, false, err
		}
		defer func() {
			if !transferred {
				_ = tx.Rollback()
			}
		}()
		// The final source, database proof, and page hydration share the same
		// post-gateway snapshot. No extra pool checkout is needed for sources.
		endSources := managementReadSpan(ctx, "sources")
		sources, err := s.control.managementSourcesFrom(ctx, tx)
		endSources()
		if err != nil {
			return managementFreshProof{}, time.Time{}, false, err
		}
		if err := verifyManagementSources(sources, expected.Facts); err != nil {
			return managementFreshProof{}, time.Time{}, false, err
		}
		directory = &managementDirectoryScope{store: &s.modelDirectories, database: s.control.db, tx: tx, owner: owner}
		afterCtx = context.WithValue(ctx, managementDirectoryScopeKey{}, directory)
		afterDB = tx
	}
	endAfter := managementReadSpan(ctx, "current_database_proof")
	after, afterAt, err := s.managementReadProof(afterCtx, afterDB, owner)
	endAfter()
	if err != nil {
		return managementFreshProof{}, time.Time{}, false, err
	}
	// A lease extended before it expired has the same display state. If the
	// previous fence was crossed, still perform a new complete read.
	if !valid(after, afterAt) || !managementDeadlineUnchanged(proof.Until, after.Until, afterAt) || proof.HeadersRevision != after.HeadersRevision || mustJSON(proof.Accounts) != mustJSON(after.Accounts) {
		log.Printf("management_current_miss reason=concurrent_change request_id=%s", consoleRequestID(ctx))
		return managementFreshProof{}, time.Time{}, false, nil
	}
	if retained == nil {
		if err := verifySources(); err != nil {
			return managementFreshProof{}, time.Time{}, false, err
		}
	}
	if err = ctx.Err(); err != nil {
		return managementFreshProof{}, time.Time{}, false, err
	}
	if retained != nil {
		retained.tx, retained.directory = tx, directory
		transferred = true
		proof, now = after, afterAt
	}
	proof.CurrentExport = expected.CurrentExport
	proof.Stamp = managementProofStamp(proof, expected.CurrentExport)
	return proof, now, true, nil
}

func managementDeadlineUnchanged(before, after, at time.Time) bool {
	return before.Equal(after) || !before.IsZero() && after.After(before) && at.Before(before)
}

func managementProofStamp(proof managementFreshProof, currentExport bool) string {
	if currentExport {
		return proof.ExportStamp
	}
	return proof.Stamp
}

// Only complete CURRENT gateway definitions eliminate the saved-snapshot
// fallback. A missing definition keeps the original epoch fence intact.
func managementHasCompleteCurrentExport(facts []managementGatewayFacts) bool {
	for _, f := range facts {
		var definitions map[string]json.RawMessage
		var controls subGatewayControls
		if f.Export == nil || decodeMap(f.Export["temporary_definitions"], &definitions) != nil || definitions == nil || decodeMap(f.Controls, &controls) != nil {
			return false
		}
		for _, channel := range controls.Temporary {
			if _, ok := definitions[channel.Provider]; !ok {
				return false
			}
		}
	}
	return true
}
