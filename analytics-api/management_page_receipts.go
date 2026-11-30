package main

import (
	"context"
	"database/sql"
	"log"
	"slices"
)

// Management account metadata and hydrated pages normalize every usage to these
// five fields. A valid signal has checked the ENTIRE raw typed payload, not
// just the fields being projected. Missing/unsupported signals retain the raw
// decoder, its errors, and its owner check. No evidence survives this pinned
// snapshot; ordinary account/detail/selection reads remain unchanged.
func (s *Service) attachManagementPageSummaryUsageFrom(ctx context.Context, db controlQueryDB, owner string, accounts []subAccount, reuse *managementReceiptReuse) error {
	return s.attachManagementSummaryUsageFrom(ctx, db, owner, accounts, reuse)
}

func (s *Service) attachManagementSummaryUsageFrom(ctx context.Context, db controlQueryDB, owner string, accounts []subAccount, reuse *managementReceiptReuse) error {
	return s.attachManagementSummaryProbesFrom(ctx, db, owner, subUsageProbes(accounts), reuse)
}

func (s *Service) attachManagementSummaryProbesFrom(ctx context.Context, db controlQueryDB, owner string, probes map[string][]*subProbe, reuse *managementReceiptReuse) error {
	if len(probes) == 0 {
		return ctx.Err()
	}
	raw := func() error {
		return s.subAttachUsageProbesWithCurrentFrom(reuse.traceRawIDs(ctx, db, owner), db, owner, probes, reuse.current(db, owner))
	}
	tx, pinned := db.(*sql.Tx)
	if !pinned || tx == nil {
		return raw()
	}
	var complete bool
	if err := tx.QueryRowContext(ctx, `SELECT complete FROM console_management_projection_state WHERE singleton`).Scan(&complete); err != nil {
		return err
	}
	if !complete {
		return raw()
	}
	enableManagementReceiptSetScope(ctx, db, complete)
	current := reuse.current(db, owner)
	ids := make([]string, 0, len(probes))
	for id := range probes {
		if current == nil || current(id) == nil {
			ids = append(ids, id)
		}
	}
	// Map iteration must not change membership across selected-ID batches:
	// otherwise an unchanged wide page cannot reuse its exact-set snapshots.
	if len(ids) > 4096 {
		slices.Sort(ids)
	}
	stage, event := "hydrate_receipt_signals", "management_page_receipt_signals"
	if managementReceiptPhase(ctx) == "account" {
		stage, event = "database_account_receipt_signals", "management_account_receipt_signals"
	} else {
		// Hydration-only observations must not be consumed by account reads.
		ctx = managementReceiptHydrationObservationContext(ctx)
	}
	end := managementReadSpan(ctx, stage)
	receipts := make(map[string]managementStreamReceipt, len(ids))
	// Keep every lookup on the existing selected-ID reader. Its full-owner
	// scan for huge predicate sets is inappropriate for a bounded page.
	for start := 0; start < len(ids); start += 4096 {
		batch, err := readManagementStreamReceipts(ctx, tx, owner, ids[start:min(start+4096, len(ids))], false)
		if err != nil {
			end()
			return err
		}
		for id, receipt := range batch {
			if receipt.valid {
				receipts[id] = receipt
			}
		}
	}
	end()
	if managementTraceEnabled(ctx) {
		log.Printf("%s requested=%d resolved=%d request_id=%s", event, len(ids), len(receipts), consoleRequestID(ctx))
	}
	lookup := func(id string) *subUsage {
		if current != nil {
			if value := current(id); value != nil {
				return value
			}
		}
		if receipt, found := receipts[id]; found {
			return receipt.usage.expanded()
		}
		return nil
	}
	ctx = reuse.traceRawIDs(ctx, db, owner)
	return s.subAttachUsageProbesWithCurrentFrom(ctx, db, owner, probes, lookup)
}
