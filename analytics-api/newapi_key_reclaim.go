package main

import (
	"context"
	"database/sql"
	"log"
)

func (s *Service) clearNewAPIPresentObservations(ctx context.Context, account, base string, present []string) error {
	_, err := s.control.db.ExecContext(ctx, `UPDATE console_sub_targets t SET newapi_missing_since=NULL,newapi_last_missing_at=NULL
 FROM console_site_groups g,console_sub_accounts a WHERE t.account_id=$1 AND t.newapi_missing_since IS NOT NULL
 AND a.id=t.account_id AND a.base=$2 AND g.account_id=t.account_id AND g.id=t.group_id AND g.remote_key=ANY($3::text[])`,
		account, base, present)
	return err
}

func recordNewAPIGroupObservations(ctx context.Context, tx *sql.Tx, account string) error {
	_, err := tx.ExecContext(ctx, `UPDATE console_sub_targets SET
 newapi_missing_since=CASE WHEN active THEN NULL ELSE COALESCE(newapi_missing_since,statement_timestamp()) END,
 newapi_last_missing_at=CASE WHEN active THEN NULL ELSE statement_timestamp() END
 WHERE account_id=$1 AND (NOT active OR newapi_missing_since IS NOT NULL)`, account)
	return err
}

// The panel returns no ID on POST success. Associate an acknowledged creation
// with the exact token we adopted from the inventory, inside the creation
// window. Never backfill ownership from a name or an uncertain POST alone.
func (s *Service) rememberNewAPITestKey(ctx context.Context, account, base, job string, group int64, token newAPIToken, user int64) {
	if token.UserID <= 0 || token.UserID != user || token.Created <= 0 {
		return
	}
	_, err := s.control.db.ExecContext(ctx, `UPDATE console_site_key_creates c
 SET owned_key_id=$4,owned_user_id=$5,owned_created_at=$6
 WHERE c.account_id=$1 AND c.acknowledged_base=$2 AND c.name=$3 AND c.owned_key_id=0
 AND to_timestamp($6::bigint) BETWEEN date_trunc('second',c.created_at)-interval '10 seconds'
                                  AND c.acknowledged_at+interval '10 seconds'
 AND EXISTS(SELECT 1 FROM console_sub_targets t JOIN console_sub_accounts a ON a.id=t.account_id
 WHERE t.account_id=$1 AND t.group_id=$7 AND t.remote_key_id=$4 AND a.job_id=$8 AND a.base=$2 AND t.active)`,
		account, base, subKeyName(account, group), token.ID, user, token.Created, group, job)
	if err != nil {
		log.Printf("event=site_test_key_ownership_bind_failed class=%s", databaseErrorClass(err))
	}
}
