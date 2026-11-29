package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"log"
	"time"
)

func (s *controlStore) prepareDetectionReceiptIndexLoop(ctx context.Context) {
	for ctx.Err() == nil {
		build, cancel := context.WithTimeout(ctx, 10*time.Minute)
		ready, err := s.prepareDetectionReceiptIndex(build)
		cancel()
		if ready {
			return
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("event=detection_receipt_index_deferred class=%s", databaseErrorClass(err))
		}
		if !waitStartup(ctx, 30*time.Second) {
			return
		}
	}
}

// Build outside the transactional startup migrations so the receipt worker
// can keep writing and the replacement can become ready during the build.
func (s *controlStore) prepareDetectionReceiptIndex(ctx context.Context) (bool, error) {
	const indexState = `SELECT (SELECT indisvalid FROM pg_index WHERE indexrelid=to_regclass('console_sub_usage_receipt_lookup'))`
	var index sql.NullBool
	if err := s.db.QueryRowContext(ctx, indexState).Scan(&index); err != nil || index.Bool {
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
	if err = conn.QueryRowContext(ctx, indexState).Scan(&index); err != nil || index.Bool {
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
		if _, err = conn.ExecContext(ctx, "DROP INDEX CONCURRENTLY console_sub_usage_receipt_lookup"); err != nil {
			return false, err
		}
	}
	if _, err = conn.ExecContext(ctx, `CREATE INDEX CONCURRENTLY console_sub_usage_receipt_lookup ON console_sub_usage(account_id,key_id,started_at)`); err != nil {
		return false, err
	}
	log.Print("event=detection_receipt_index_ready")
	return true, nil
}
