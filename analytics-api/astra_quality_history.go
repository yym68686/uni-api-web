package main

import (
	"context"
	"log"
	"time"
)

const astraShapeBelowThreshold = "回复未达到判定阈值"

// Old replicas may finish checks during a rolling release. Keep checking for
// legacy scores, without delaying startup or the current probe dispatcher.
func (s *controlStore) rescoreAstraHistoryLoop(ctx context.Context) {
	for ctx.Err() == nil {
		batch, cancel := context.WithTimeout(ctx, 15*time.Second)
		count, err := s.rescoreAstraHistoryBatch(batch)
		cancel()
		delay := time.Minute
		if err != nil && ctx.Err() == nil {
			log.Printf("astra_quality history rescore failed class=%s", databaseErrorClass(err))
		} else if count > 0 {
			delay = 100 * time.Millisecond
		}
		if !waitStartup(ctx, delay) {
			return
		}
	}
}

func (s *controlStore) rescoreAstraHistoryBatch(ctx context.Context) (int64, error) {
	// The retained drawing is sufficient only when the original output was
	// hash-only and the outcome was determined by its score.
	rows, err := s.db.QueryContext(ctx, `SELECT id,result->>'text' FROM console_model_quality_history
 WHERE rule=$1 AND model IN ($2,$3) AND successful
 AND (verdict='pass' OR (verdict='fail' AND result->>'message'=$4))
 AND result->'shape'->>'only_hash'='true'
 AND result->'shape'->>'version' IS NULL
 AND result->>'text' LIKE '%#%'
 ORDER BY id DESC LIMIT 32`, astraQualityRule, astraQualityModel, astraQualityModel63, astraShapeBelowThreshold)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type drawing struct {
		id  int64
		art string
	}
	var drawings []drawing
	for rows.Next() {
		var item drawing
		if err := rows.Scan(&item.id, &item.art); err != nil {
			return 0, err
		}
		drawings = append(drawings, item)
	}
	if err := rows.Err(); err != nil || len(drawings) == 0 {
		return 0, err
	}
	type update struct {
		ID      int64         `json:"id"`
		Shape   shapeEvidence `json:"shape"`
		Verdict string        `json:"verdict"`
	}
	updates := make([]update, 0, len(drawings))
	for _, item := range drawings {
		shape := scoreAstraShape(item.art)
		verdict := "fail"
		if shape.OnlyHash && shape.Score >= astraShapeCutoff {
			verdict = "pass"
		}
		updates = append(updates, update{item.id, shape, verdict})
	}
	// Update the aggregate's verdict and the displayed evidence atomically.
	// The version predicate also makes concurrent workers and retries safe.
	res, err := s.db.ExecContext(ctx, `UPDATE console_model_quality_history h SET verdict=u.verdict,
 result=(h.result-'message') || jsonb_build_object('verdict',u.verdict,'shape',u.shape)
 || CASE WHEN u.verdict='fail' THEN jsonb_build_object('message',$2::text) ELSE '{}'::jsonb END
 FROM jsonb_to_recordset($1::jsonb) AS u(id bigint,shape jsonb,verdict text)
 WHERE h.id=u.id AND h.result->'shape'->>'version' IS NULL`, mustJSON(updates), astraShapeBelowThreshold)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
