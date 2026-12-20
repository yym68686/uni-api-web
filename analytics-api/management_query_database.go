package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type managementDatabaseView struct {
	Input                  managementQueryInput
	Prices                 []Price
	Bindings               []subInstalledChannel
	References             []subChannelRef
	BindingAccounts        []subBindingAccount
	Sources                []controlSource `json:"-"`
	ReadAt                 time.Time
	EngineOrigins          map[string]map[string]string
	CopyLabels             map[string]map[string]string
	ProjectedModels        bool
	receiptReuse           *managementReceiptReuse
	optimizationImportable map[string]bool
}

// Caller owns one repeatable-read transaction for the complete view. Sources
// are returned privately for live revision fencing; their credentials are
// never part of a page or cursor. No historical request partitions are scanned.
func (s *Service) readManagementDatabaseFrom(ctx context.Context, db controlQueryDB, owner string, facts []managementGatewayFacts) (managementDatabaseView, error) {
	return s.readManagementDatabaseViewFrom(ctx, db, owner, facts, false)
}

func (s *Service) readManagementDatabaseViewFrom(ctx context.Context, db controlQueryDB, owner string, facts []managementGatewayFacts, predicates bool) (managementDatabaseView, error) {
	return s.readManagementDatabaseScopedFrom(ctx, db, owner, facts, predicates, "")
}

func (s *Service) readManagementDatabaseScopedFrom(ctx context.Context, db controlQueryDB, owner string, facts []managementGatewayFacts, predicates bool, model string) (managementDatabaseView, error) {
	return s.readManagementDatabaseModeFrom(ctx, db, owner, facts, predicates, model, false)
}

func (s *Service) readManagementDatabaseModeFrom(ctx context.Context, db controlQueryDB, owner string, facts []managementGatewayFacts, predicates bool, model string, catalogOnly bool) (managementDatabaseView, error) {
	return s.readManagementDatabaseModeWithReceiptsFrom(ctx, db, owner, facts, predicates, model, catalogOnly, nil)
}

func (s *Service) readManagementDatabaseModeWithReceiptsFrom(ctx context.Context, db controlQueryDB, owner string, facts []managementGatewayFacts, predicates bool, model string, catalogOnly bool, reuse *managementReceiptReuse) (managementDatabaseView, error) {
	ctx = managementTraceContext(ctx)
	out := managementDatabaseView{}
	trace := newManagementReadTimeline(ctx, "database_sources")
	defer trace.finish()
	var backendPID int
	if err := db.QueryRowContext(ctx, `SELECT transaction_timestamp(),pg_backend_pid()`).Scan(&out.ReadAt, &backendPID); err != nil {
		return out, err
	}
	managementDatabaseSession(ctx, db, "view", backendPID, out.ReadAt)
	var err error
	out.Sources, err = s.control.managementSourcesFrom(ctx, db)
	if err != nil {
		return out, err
	}
	if err := verifyManagementSources(out.Sources, facts); err != nil {
		return out, err
	}
	out.Input.CustomChannels, err = s.control.readCustomChannelsFrom(ctx, db, owner)
	if err != nil {
		return out, err
	}
	trace.next("database_bindings")
	out.Bindings, err = s.managementBindingsFrom(ctx, db, owner, facts)
	if err != nil {
		return out, err
	}
	out.References, err = s.control.subChannelRefsForAccountFrom(ctx, db, owner, "")
	if err != nil {
		return out, err
	}
	out.BindingAccounts, err = s.bindingAccountsFrom(ctx, db)
	if err != nil {
		return out, err
	}
	out.EngineOrigins = map[string]map[string]string{}
	out.CopyLabels = map[string]map[string]string{}
	for _, source := range facts {
		origins, err := s.managementEngineOriginsFrom(ctx, db, source, out.References)
		if err != nil {
			return out, err
		}
		out.EngineOrigins[source.Source.ID] = origins
		keys := make([]string, 0, len(source.Keys))
		for _, key := range source.Keys {
			keys = append(keys, key.ID)
		}
		labels, err := readManagementProviderLabels(ctx, db, source.Source, managementSnapshotFromFacts(source), keys, out.References)
		if err != nil {
			return out, err
		}
		out.CopyLabels[source.Source.ID] = labels
	}
	trace.next("database_quality")
	endQualityBindings := managementReadSpan(ctx, "database_quality_bindings")
	bindings, err := managementQualityBindings(out.Bindings, out.References, facts)
	endQualityBindings()
	if err != nil {
		return out, err
	}
	shared, err := readSharedQualityProjectionFrom(ctx, db, owner, "", bindings)
	if err != nil {
		return out, err
	}
	trace.next("database_account_headers")
	out.Input.Accounts, err = readSubAccountHeaders(ctx, db, owner, "")
	if err != nil {
		return out, err
	}
	trace.next("database_account_details")
	var signals []managementModelSignals
	var typedPreview bool
	if predicates {
		endPredicates := managementReadSpan(ctx, "database_predicate_snapshot")
		if catalogOnly {
			if tierSelection, _ := ctx.Value(managementTierSelectionKey{}).(bool); tierSelection {
				// Keep the complete model/receipt revision proof, but use typed
				// receipts for the remaining account metadata instead of raw replies.
				signals, out.Input.ModelsRevision, err = readManagementScopedStreams(ctx, db, owner, true, managementStreamScope{CatalogOnly: true, ReceiptReuse: reuse})
			} else {
				out.Input.ModelsRevision, signals, err = readManagementRevisionCatalogFrom(ctx, db, owner, true)
			}
		} else if model != "" {
			names := managementScopeModelNames(model, facts, out.Bindings)
			preview, _ := ctx.Value(managementOptimizationPreviewKey{}).(bool)
			tiers, _ := ctx.Value(managementOptimizationTierFiltersKey{}).(bool)
			if !tiers {
				signals, out.Input.ModelsRevision, err = readManagementScopedSignalsWithReceipts(ctx, db, owner, model, names, reuse)
			}
			// The preview is read-only and has no global action token. An
			// incompatible projection (e.g. service_tiers) must not force
			// it to decode the entire owner's historical model evidence.
			if preview && (tiers || errors.Is(err, errManagementPredicateFallback)) {
				typedPreview = true
				signals, out.Input.ModelsRevision, err = readManagementTypedPreviewSignals(ctx, db, owner, model, names)
			}
		} else {
			signals, out.Input.ModelsRevision, err = readManagementScopedStreams(ctx, db, owner, true, managementStreamScope{ReceiptReuse: reuse})
		}
		endPredicates()
		if err == nil {
			out.receiptReuse = reuse
		}
	}
	if !predicates || errors.Is(err, errManagementPredicateFallback) {
		out.Input.ModelsRevision, err = readManagementModelRevisionFrom(ctx, db, owner)
	}
	if errors.Is(err, errManagementPredicateFallback) {
		out.Input.ModelsRevision, err = "", nil
	}
	if err != nil {
		return out, err
	}
	var readModels func([]subAccount) error
	if signals != nil {
		readModels = func(accounts []subAccount) error {
			index := map[string]*subTarget{}
			for i := range accounts {
				for j := range accounts[i].Targets {
					target := &accounts[i].Targets[j]
					index[qualityGroupID(accounts[i].ID, target.GroupID)] = target
				}
			}
			for _, item := range signals {
				if target := index[qualityGroupID(item.Account, item.Group)]; target != nil {
					target.Models = append(target.Models, item.Model)
				}
			}
			out.ProjectedModels = true
			return nil
		}
	}
	var readRates func() (map[string]map[string]subObservedRate, error)
	if out.Input.ModelsRevision != "" {
		readRates = func() (map[string]map[string]subObservedRate, error) {
			return s.control.subObservedRatesPreparedFrom(ctx, db, owner, "")
		}
	}
	// Paged predicate reads normalize account metadata immediately below, just
	// like page hydration. Use the same fully validated five-field receipts for
	// those summaries. Reads without a same-transaction projection keep the
	// complete raw decoder. Both projected and raw account timings remain
	// distinct from the later page hydration.
	current := out.receiptReuse.current(db, owner)
	readUsage := func(accounts []subAccount) error {
		accountCtx := context.WithValue(ctx, managementAccountReceiptsKey{}, true)
		if out.ProjectedModels && (current != nil || typedPreview) {
			return s.attachManagementSummaryUsageFrom(accountCtx, db, owner, accounts, out.receiptReuse)
		}
		accountCtx = out.receiptReuse.traceRawIDs(accountCtx, db, owner)
		return s.subAttachUsageWithCurrentFrom(accountCtx, db, owner, accounts, current)
	}
	if err = s.readSubAccountDetailsWithReadersFrom(ctx, db, owner, "", 0, "", true, false, out.Input.Accounts, nil, shared, readModels, readRates, true, readUsage); err != nil {
		return out, err
	}
	trace.next("database_normalize")
	// Filter the same summary representation the browser currently receives.
	// Private probe IDs are needed for receipt attachment, then discarded before
	// shared-quality selection and any page serialization.
	if err := normalizeManagementAccounts(out.Input.Accounts); err != nil {
		return out, err
	}
	trace.next("database_configured_checks")
	out.Input.Checks, err = readConfiguredChecksFrom(ctx, db, owner, "", "", "")
	if err != nil {
		return out, err
	}
	for i, check := range out.Input.Checks {
		raw, err := json.Marshal(compactSummary(check))
		if err != nil {
			return out, err
		}
		if err := json.Unmarshal(raw, &out.Input.Checks[i]); err != nil {
			return out, err
		}
		out.Input.Checks[i].DetailsOmitted = true
	}
	trace.next("database_fingerprints")
	fingerprints, err := s.control.readManagementFingerprintsFrom(ctx, db, owner)
	if err != nil {
		return out, err
	}
	out.Input.Fingerprints = []managementFingerprintRecord{}
	for _, record := range fingerprints {
		at := record.UpdatedAtMS
		out.Input.Fingerprints = append(out.Input.Fingerprints, managementFingerprintRecord{fingerprintRecord: record, UpdatedAt: &at})
	}
	out.Input.FingerprintReady = true
	if s.engine == nil {
		return out, errors.New("management pricing unavailable")
	}
	trace.next("database_prices")
	out.Prices, err = s.readManagementPricesFrom(ctx, db)
	return out, err
}

func (s *Service) readManagementPricesFrom(ctx context.Context, db controlQueryDB) ([]Price, error) {
	table := pgx.Identifier{s.engine.historyPath, "prices"}.Sanitize()
	rows, err := db.QueryContext(ctx, `SELECT model,input,output,cache_read,cache_write,cache_write_1h,source,verified,effective_at,charge_cache_write,sale_percent,long_context_premium FROM `+table+` ORDER BY model`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	prices := []Price{}
	for rows.Next() {
		var price Price
		if err := rows.Scan(&price.Model, &price.Input, &price.Output, &price.CacheRead, &price.CacheWrite, &price.CacheWrite1h, &price.Source, &price.Verified, &price.EffectiveAt, &price.ChargeCacheWrite, &price.SalePercent, &price.LongContextPremium); err != nil {
			return nil, err
		}
		prices = append(prices, price)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return withCatalogPrices(prices), nil
}

func normalizeManagementAccounts(accounts []subAccount) error {
	for i := range accounts {
		for j := range accounts[i].Targets {
			target := &accounts[i].Targets[j]
			models := target.Models
			target.Models = nil
			metadata := *target
			rates := target.ObservedRates
			copyRates := managementCanCopyObservedRates(rates)
			if copyRates {
				metadata.ObservedRates = nil
			}
			compacted := compactManagementTargetMetadata(metadata)
			raw, err := json.Marshal(compacted)
			if err != nil {
				return err
			}
			*target = subTarget{}
			err = json.Unmarshal(raw, target)
			if copyRates && compacted != nil && len(rates) > 0 {
				// The old roundtrip cloned the map. Do not alias shared evidence,
				// or restore rates when invalid metadata compacted to JSON null.
				target.ObservedRates = make(map[string]subObservedRate, len(rates))
				for model, rate := range rates {
					target.ObservedRates[model] = rate
				}
			}
			if err != nil {
				return err
			}
			normalizeManagementModels(models)
			target.Models = models
			target.DetailsOmitted = true
		}
	}
	return nil
}

func normalizeManagementModels(models []subModelResult) {
	for i := range models {
		model := &models[i]
		model.Message = summaryMessage(model.Message)
		compactSubModelResult(model.Result)
		if model.Result != nil {
			model.Result.Availability.ID, model.Result.Quality.ID = "", ""
			model.Result.Availability.Message = summaryMessage(model.Result.Availability.Message)
			model.Result.Quality.Message = summaryMessage(model.Result.Quality.Message)
		}
	}
}

func readConfiguredChecksFrom(ctx context.Context, db controlQueryDB, owner, sourceID, provider, model string, tiersOnly ...bool) ([]configuredCheck, error) {
	rows, err := db.QueryContext(ctx, `SELECT c.source_id,c.provider,c.kind,c.model,c.fingerprint,
 CASE WHEN c.state='running' AND c.deadline<now() THEN 'interrupted' ELSE c.state END,c.message,c.result,
 COALESCE(h.total,0),COALESCE(h.successful,0),COALESCE(h.passed,0)
 FROM console_configured_checks c JOIN console_sources s ON s.id=c.source_id
 LEFT JOIN console_quality_totals h ON h.source_id=c.source_id AND h.provider=c.provider WHERE s.enabled
 AND ($1='' OR c.source_id=$1) AND ($2='' OR c.provider=$2)
 AND ($3='' OR c.model=$3 OR c.model='' OR c.model='gpt-6-astra')
 AND c.kind<>$5 AND (NOT $4::boolean OR c.kind IN ('fast','ultrafast','persistent'))
 UNION ALL SELECT '__direct__','console-channel-'||d.id,c.kind,c.model,d.probe_identity,
 CASE WHEN c.state='running' AND c.deadline<now() THEN 'interrupted' ELSE c.state END,c.message,c.result,c.total,c.successful,c.passed
 FROM console_direct_checks c JOIN console_custom_channels d ON d.id=c.channel_id AND d.probe_identity=c.identity
 WHERE d.owner=$6 AND ($1='' OR $1='__direct__') AND ($2='' OR 'console-channel-'||d.id=$2)
 AND ($3='' OR c.model=$3 OR c.model='gpt-6-astra')
 AND (NOT $4 OR c.kind IN ('fast','ultrafast','persistent'))`, sourceID, provider, model, len(tiersOnly) > 0 && tiersOnly[0], astraQualityRule, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []configuredCheck{}
	for rows.Next() {
		var c configuredCheck
		var raw []byte
		if err = rows.Scan(&c.Source, &c.Provider, &c.Kind, &c.Model, &c.Fingerprint, &c.State, &c.Message, &raw, &c.History.Total, &c.History.Successful, &c.History.Passed); err != nil {
			break
		}
		if c.Source == directSource {
			c.Fingerprint = tokenHash(c.Fingerprint)
		}
		if c.Source == directSource && string(raw) == "null" {
			raw = nil
		}
		c.Result = raw
		data = append(data, c)
	}
	if err == nil {
		err = rows.Err()
	}
	if err != nil {
		return nil, err
	}

	return data, nil
}

func (c *controlStore) readManagementFingerprintsFrom(ctx context.Context, db controlQueryDB, owner string) ([]fingerprintRecord, error) {
	return c.readScopedManagementFingerprintsFrom(ctx, db, owner, fingerprintTarget{})
}

func (c *controlStore) readScopedManagementFingerprintsFrom(ctx context.Context, db controlQueryDB, owner string, scope fingerprintTarget, scopes ...string) ([]fingerprintRecord, error) {
	query := `SELECT CASE WHEN f.custom_channel_id IS NOT NULL THEN '__direct__' ELSE COALESCE(f.source_id,'') END,f.provider,COALESCE(f.account_id,''),f.group_id,f.model,
 CASE WHEN f.state='running' AND f.deadline<now() THEN 'interrupted' ELSE f.state END,f.message,f.revision,f.result,
 CASE WHEN f.state='done' AND f.result->>'status' IN ('match','mismatch') THEN NULL ELSE f.previous_verdict->'result' END,
 COALESCE(f.previous_verdict->>'revision',''),
 COALESCE(a.base,''),COALESCE(t.encrypted_key,''),COALESCE(f.sample_state->>'channel_key',''),floor(extract(epoch FROM f.updated_at)*1000)::BIGINT,
 CASE WHEN f.sample_state->>'reference_key'=$2 AND jsonb_typeof(f.sample_state->'entries')='array' THEN jsonb_array_length(f.sample_state->'entries') ELSE 0 END, COALESCE(d.probe_identity,'')
 FROM console_model_fingerprints f LEFT JOIN console_custom_channels d ON d.id=f.custom_channel_id LEFT JOIN console_sub_accounts a ON a.id=f.account_id
 LEFT JOIN console_sub_targets t ON t.account_id=f.account_id AND t.group_id=f.group_id
 LEFT JOIN console_sources s ON s.id=f.source_id WHERE (a.owner=$1 OR s.enabled OR d.owner=$1)`
	args := []any{owner, currentFingerprintCatalog().referenceKey}
	if scope.Account != "" {
		query += ` AND f.account_id=$3 AND f.group_id=$4 AND a.owner=$1`
		args = append(args, scope.Account, scope.Group)
	} else if len(scopes) > 0 {
		query += ` AND f.scope=ANY($3::text[])`
		args = append(args, scopes)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []fingerprintRecord{}
	channelKeys := map[string]string{} // deduplicate decryption across models of the same site target
	for rows.Next() {
		var f fingerprintRecord
		var base, key, sampleKey, identity string
		// Queued, running and unsuccessful checks legitimately have SQL NULL
		// results. database/sql supports NULL for []byte, but not *json.RawMessage.
		var result, previous []byte
		if err = rows.Scan(&f.Source, &f.Provider, &f.Account, &f.Group, &f.Model, &f.State, &f.Message, &f.Revision, &result, &previous, &f.PreviousRevision, &base, &key, &sampleKey, &f.UpdatedAtMS, &f.RetainedSamples, &identity); err != nil {
			break
		}
		f.Result = json.RawMessage(result)
		// A rotated site credential must not inherit an old identity result.
		// A partial round makes no identity claim. Keep its progress visible
		// through routine credential re-encryption; preparation validates its
		// stable channel identity before any continuation can use the samples.
		partial := f.RetainedSamples > 0 && f.RetainedSamples < 3
		f.PreviousResult = json.RawMessage(previous)
		if len(previous) == 0 {
			f.PreviousRevision = ""
		}
		if f.Source == directSource {
			revision := tokenHash(identity)
			if f.Revision != "" && f.Revision != revision {
				continue
			}
			f.fencePrevious(revision)
		}
		if f.Account != "" {
			revision := tokenHash(base + "\n" + key)
			if f.State == "done" && !partial && f.Revision != revision {
				// Older imports could re-encrypt the same credential. Recover
				// only if the completed round is bound to the current identity.
				if key == "" || sampleKey == "" {
					continue
				}
				identity, found := channelKeys[revision]
				if !found {
					if plaintext, err := c.decrypt(key); err == nil && plaintext != "" {
						identity = tokenHash(base + "\n" + plaintext)
					}
					channelKeys[revision] = identity
				}
				if identity != sampleKey {
					continue
				}
			}
			if key == "" {
				revision = ""
			}
			f.fencePrevious(revision)
		}
		data = append(data, f)
	}
	if err == nil {
		err = rows.Err()
	}
	if err != nil {
		return nil, err
	}

	return data, nil
}
