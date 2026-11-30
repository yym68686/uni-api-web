package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"time"
)

// Freeze the UTC day between claiming the account and reading its batch.
// Existing pending rows automatically enter the appropriate lane, without a
// backfill. Both lanes still take the same cross-replica/account-spend lease.
type receiptLane struct {
	day     int64
	history bool
}

func receiptLaneNow(history bool) receiptLane { return receiptLane{time.Now().Unix() / 86400, history} }

const receiptHistoryInterval = 10 * time.Second

func (s *Service) subUsageLoop(ctx context.Context) {
	done := make(chan struct{})
	go func() { defer close(done); s.runReceiptLane(ctx, true) }()
	defer func() { <-done }()
	// Do not repeatedly scan the historical backlog for recent receipts while
	// the online index is being built. No startup DDL or queue rewrite.
	s.control.prepareReceiptIndexLoop(ctx, receiptQueueDayIndex)
	s.runReceiptLane(ctx, false)
}

func (s *Service) runReceiptLane(ctx context.Context, history bool) {
	var after string
	for ctx.Err() == nil {
		lane := receiptLaneNow(history)
		id, base, token, err := s.subClaimUsage(ctx, lane, after)
		delay := 2 * time.Second
		if err == nil {
			after = id
			s.subReadUsage(ctx, id, base, token, lane)
			delay = 250 * time.Millisecond
		} else if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			log.Printf("event=receipt_claim_failed history=%t class=%s", history, databaseErrorClass(err))
		}
		if history {
			delay = receiptHistoryInterval
		}
		if !waitStartup(ctx, delay) {
			return
		}
	}
}

func (lane receiptLane) dueDay() string {
	if lane.history {
		return "started_at/86400 NOT IN ($2::bigint, $2::bigint-1)"
	}
	return "started_at/86400 IN ($2::bigint, $2::bigint-1)"
}

func (s *Service) subClaimUsage(ctx context.Context, lane receiptLane, after string) (id, base, token string, err error) {
	token = randomID()
	err = s.control.db.QueryRowContext(ctx, `UPDATE console_sub_accounts SET usage_lease_token=$1,usage_lease_until=now()+interval '30 seconds' WHERE id=(
		SELECT a.id FROM console_sub_accounts a WHERE (a.usage_lease_until IS NULL OR a.usage_lease_until<now())
		AND coalesce((SELECT true FROM console_sub_usage WHERE account_id=a.id AND status='pending' AND next_attempt<=now() AND `+lane.dueDay()+` LIMIT 1),false)
		ORDER BY (a.id <= $3),a.id FOR UPDATE OF a SKIP LOCKED LIMIT 1) RETURNING id,base`, token, lane.day, after).Scan(&id, &base)
	return
}

func (lane receiptLane) batchSQL() string {
	// Consider only a bounded frontier, then group compatible receipts. Never
	// scan an account's entire history to fill a sparse key/day/cursor batch.
	const cols = "id,key_id,started_at/86400 AS day,scan_page,scan_fingerprint,next_attempt"
	const due = " FROM console_sub_usage WHERE account_id=$1 AND status='pending' AND next_attempt<=now() AND "
	candidates := "SELECT " + cols + due + lane.dueDay() + " ORDER BY next_attempt,key_id,id LIMIT 128"
	if !lane.history {
		// Two ordered seeks on the day index, including across UTC midnight.
		daySeek := "SELECT " + cols + due + "started_at/86400="
		const tail = " ORDER BY next_attempt,id LIMIT 128"
		candidates = "(" + daySeek + "$2::bigint" + tail + ") UNION ALL (" + daySeek + "$2::bigint-1" + tail + ") ORDER BY next_attempt,id LIMIT 128"
	}
	return `WITH candidates AS MATERIALIZED (` + candidates + `), first AS (
		SELECT * FROM candidates ORDER BY next_attempt,id LIMIT 1
	), batch AS MATERIALIZED (
		SELECT c.id FROM candidates c JOIN first f USING(key_id,day,scan_page,scan_fingerprint)
		ORDER BY c.next_attempt,c.id LIMIT 32
	) SELECT u.id,u.group_id,u.key_id,u.model,u.started_at,u.request_ids,u.attempts,u.scan_page,u.scan_match,u.scan_fingerprint
	  FROM batch JOIN console_sub_usage u ON u.id=batch.id WHERE u.account_id=$1 AND u.status='pending'`
}

// A missed complete scan (or transient site failure) stays pending. Never
// sleep for days in the middle of successful pagination or discard late bills.
func receiptRetryFloor(now time.Time, started int64) int {
	switch age := now.Sub(time.Unix(started, 0)); {
	case age >= 30*24*time.Hour:
		return 7 * 24 * 3600
	case age >= 7*24*time.Hour:
		return 24 * 3600
	case age >= 24*time.Hour:
		return 6 * 3600
	case age >= time.Hour:
		return 15 * 60
	default:
		return 0
	}
}

type receiptWrite struct {
	ID          string    `json:"id"`
	Result      *subUsage `json:"result"`
	Attempts    int       `json:"attempts"`
	Delay       int       `json:"delay"`
	Page        int       `json:"page"`
	Candidate   *subUsage `json:"candidate"`
	Fingerprint string    `json:"fingerprint"`
}

func (s *Service) saveReceiptBatch(ctx context.Context, account, lease string, updates []receiptWrite) error {
	data, err := json.Marshal(updates)
	if err != nil {
		return err
	}
	_, err = s.control.db.ExecContext(ctx, `WITH owner AS MATERIALIZED (
		SELECT id FROM console_sub_accounts WHERE id=$1 AND usage_lease_token=$2 AND usage_lease_until>now() FOR SHARE
	) UPDATE console_sub_usage u SET status=b.result->>'status',result=b.result,attempts=b.attempts,
		next_attempt=now()+b.delay*interval '1 second',scan_page=b.page,scan_match=b.candidate,scan_fingerprint=b.fingerprint
	FROM owner,jsonb_to_recordset($3::jsonb) b(id text,result jsonb,attempts int,delay int,page int,candidate jsonb,fingerprint text)
	WHERE u.id=b.id AND u.account_id=owner.id AND u.status='pending'`, account, lease, string(data))
	return err
}
