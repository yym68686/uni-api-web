package main

import "context"

func (e *Engine) initializeTokenVerificationRollups(ctx context.Context) error {
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(8395014)"); err != nil {
		return err
	}
	var exists bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM schema_versions WHERE version='token_verification_1')").Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if _, err = tx.ExecContext(ctx, "ALTER TABLE rollups ADD COLUMN token_ratio_sum DOUBLE PRECISION NOT NULL DEFAULT 0"); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO schema_versions(version,checksum) VALUES('token_verification_1','token_ratio_sum')"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const tokenRatioFactAggregate = `sum(CASE WHEN kind='token_verification' AND outcome='abnormal'
	THEN (trace_detail::jsonb->>'reported_input_tokens')::double precision /
		nullif((trace_detail::jsonb->>'official_input_tokens')::double precision,0) ELSE 0 END)`
