package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"log"
	"time"
)

func (s *controlStore) prepareDetectionReceiptIndexLoop(ctx context.Context) {
	s.prepareReceiptIndexLoop(ctx, detectionReceiptIndex)
}

type receiptIndex struct{ name, definition string }

// Most usage rows are pending. Keep management reads off the pending queue
// even when the owner has many targets. The partial index stays small and
// does not index the receipt payload or arbitrary model strings.
var matchedRateIndex = receiptIndex{"console_sub_usage_matched_rate", "(account_id,group_id,key_id) WHERE status='matched'"}
var detectionReceiptIndex = receiptIndex{"console_sub_usage_receipt_lookup", "(account_id,key_id,started_at)"}
var receiptQueueDayIndex = receiptIndex{"console_sub_usage_queue_day", "(account_id,(started_at/86400),next_attempt,id) WHERE status='pending'"}

func (s *controlStore) prepareReceiptIndexLoop(ctx context.Context, spec receiptIndex) {
	for ctx.Err() == nil {
		build, cancel := context.WithTimeout(ctx, 10*time.Minute)
		ready, err := s.prepareReceiptIndex(build, spec)
		cancel()
		if ready {
			return
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("event=detection_receipt_index_deferred index=%s class=%s", spec.name, databaseErrorClass(err))
		}
		if !waitStartup(ctx, 30*time.Second) {
			return
		}
	}
}

// Build outside the transactional startup migrations so the receipt worker
// can keep writing and the replacement can become ready during the build.
func (s *controlStore) prepareDetectionReceiptIndex(ctx context.Context) (bool, error) {
	return s.prepareReceiptIndex(ctx, detectionReceiptIndex)
}

func (s *controlStore) prepareReceiptIndex(ctx context.Context, spec receiptIndex) (bool, error) {
	const indexState = `SELECT (SELECT indisvalid FROM pg_index WHERE indexrelid=to_regclass($1))`
	var index sql.NullBool
	if err := s.db.QueryRowContext(ctx, indexState, spec.name).Scan(&index); err != nil || index.Bool {
		return index.Bool, err
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	var acquired bool
	if err = conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock(8395044)").Scan(&acquired); err != nil || !acquired {
		return false, err
	}
	// Close the physical session even on cancellation to release the lock.
	defer conn.Raw(func(any) error { return driver.ErrBadConn })
	if err = conn.QueryRowContext(ctx, indexState, spec.name).Scan(&index); err != nil || index.Bool {
		return index.Bool, err
	}
	// DROP and CREATE CONCURRENTLY can wait on existing billing transactions
	// without blocking normal writes. Let each wait out the two-minute spend
	// worker so an old receipt scan cannot force us to discard each build.
	if _, err = conn.ExecContext(ctx, "SET lock_timeout='3min'"); err != nil {
		return false, err
	}
	if index.Valid {
		// A blocked or interrupted concurrent build can leave an invalid index.
		if _, err = conn.ExecContext(ctx, "DROP INDEX CONCURRENTLY "+spec.name); err != nil {
			return false, err
		}
	}
	if _, err = conn.ExecContext(ctx, "CREATE INDEX CONCURRENTLY "+spec.name+" ON console_sub_usage"+spec.definition); err != nil {
		return false, err
	}
	log.Printf("event=detection_receipt_index_ready index=%s", spec.name)
	return true, nil
}
