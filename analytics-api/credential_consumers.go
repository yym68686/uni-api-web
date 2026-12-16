package main

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"
)

type credentialConsumer struct {
	Channel    string    `json:"channel_id"`
	Worker     string    `json:"worker"`
	Version    string    `json:"active_id"`
	Generation int64     `json:"generation"`
	Seen       time.Time `json:"seen_at"`
}

// An idle poll proves that this process can read and decrypt the active
// generation before we let an administrator start an operation. A duplicate
// authenticated sample cannot extend its own lifetime.
func (s *controlStore) observeConsumer(ctx context.Context, source string, m rotationMessage) error {
	if m.SentAt < time.Now().Add(-time.Minute).UnixNano() || m.SentAt > time.Now().Add(time.Minute).UnixNano() ||
		m.ActiveGen < 1 || !isCredentialHash(strings.TrimPrefix(m.ActiveID, "key-")) {
		return errRotationConflict
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO console_credential_consumers(source_id,channel_id,worker,active_id,generation,sent_at)
        VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(source_id,channel_id,worker)
        DO UPDATE SET active_id=excluded.active_id,generation=excluded.generation,sent_at=excluded.sent_at,seen_at=clock_timestamp()
        WHERE excluded.sent_at>console_credential_consumers.sent_at`, source, m.Channel, m.Worker, m.ActiveID, m.ActiveGen, m.SentAt)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errRotationConflict
	}
	return nil
}

func consumerReports(ctx context.Context, tx *sql.Tx, source string) ([]credentialConsumer, error) {
	rows, err := tx.QueryContext(ctx, `SELECT channel_id,worker,active_id,generation,seen_at FROM console_credential_consumers
        WHERE source_id=$1 AND seen_at > clock_timestamp() - interval '65 seconds' ORDER BY channel_id,worker`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []credentialConsumer{}
	for rows.Next() {
		var c credentialConsumer
		if err = rows.Scan(&c.Channel, &c.Worker, &c.Version, &c.Generation, &c.Seen); err != nil {
			return nil, err
		}
		items = append(items, c)
	}
	return items, rows.Err()
}

func (j *rotationJob) checkConsumers(ctx context.Context, tx *sql.Tx, source, version string, gen int64, capture bool) error {
	entries, err := consumerReports(ctx, tx, source)
	if err != nil {
		return err
	}
	var seen []string
	for _, e := range entries {
		if e.Channel != j.Channel {
			continue
		}
		if version != "" && (e.Version != version || gen > 0 && e.Generation != gen) {
			return errRotationNotReady
		}
		seen = append(seen, e.Worker)
	}
	if len(seen) == 0 || len(seen) != expectedMembers("ROTATION_CONSUMER_REPLICAS") {
		return errRotationNotReady
	}
	if capture {
		j.Workers = seen
		return nil
	}
	if !slices.Equal(j.Workers, seen) {
		return errRotationNotReady
	}
	return nil
}
