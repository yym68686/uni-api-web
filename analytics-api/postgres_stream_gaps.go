package main

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"
)

// Gap counts are cumulative and per attempt. Existing rollups have no samples.
const gapCounts = "stream_gap_samples,transport_gap_30,transport_gap_60,transport_gap_120,output_gap_30,output_gap_60,output_gap_120"
const gapColumns = gapCounts + ",max_transport_gap_ms,max_output_gap_ms"

func (e *Engine) initializeStreamGapRollups(ctx context.Context) error {
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(8395014)"); err != nil {
		return err
	}
	for _, m := range []struct{ version, checksum, columns string }{
		{"stream_gaps_1", "attempt_gap_ms", gapColumns},
		{"passive_1", "attempt_receipts", passiveColumns},
	} {
		var exists bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM schema_versions WHERE version=$1)", m.version).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			var add []string
			for _, name := range strings.Split(m.columns, ",") {
				add = append(add, "ADD COLUMN "+name+" BIGINT NOT NULL DEFAULT 0")
			}
			if _, err = tx.ExecContext(ctx, "ALTER TABLE rollups "+strings.Join(add, ",")); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO schema_versions(version,checksum) VALUES($1,$2)", m.version, m.checksum); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// Project the timing once before expanding into the three periods. Both clocks
// must be valid: partial/legacy data must never improve a channel's rate.
func gapSource(source string) string {
	return `(SELECT *,CASE WHEN endpoint='/v1/responses' AND timing->>'probe' IS DISTINCT FROM 'true'
            AND timing->'passive'->>'access' IN ('standard','null','empty','missing','other')
            AND timing->'passive'->>'top_p' IN ('1','0.98','missing','other')
            AND jsonb_typeof(timing->'passive'->'requested_098')='boolean'
            AND jsonb_typeof(timing->'passive'->'sent_098')='boolean'
            THEN timing->'passive' END AS p,
        CASE WHEN timing->>'probe' IS DISTINCT FROM 'true' AND transport_ms>=0 AND output_ms>=transport_ms AND output_ms<=9223372036854775807
        AND trunc(transport_ms)=transport_ms AND trunc(output_ms)=output_ms THEN true ELSE false END AS measured
        FROM (SELECT *,
          CASE WHEN jsonb_typeof(timing->'max_transport_gap_ms')='number' THEN (timing->>'max_transport_gap_ms')::numeric END AS transport_ms,
          CASE WHEN jsonb_typeof(timing->'max_output_gap_ms')='number' THEN (timing->>'max_output_gap_ms')::numeric END AS output_ms
          FROM (SELECT *,CASE WHEN kind='attempt' AND stream AND outcome IS DISTINCT FROM 'skipped'
            THEN transport_timing::jsonb END AS timing FROM ` + source + ` OFFSET 0) timings OFFSET 0) gaps OFFSET 0) observed`
}

const gapFactAggregate = `count(*) FILTER(WHERE measured),
    count(*) FILTER(WHERE measured AND transport_ms>=30000),
    count(*) FILTER(WHERE measured AND transport_ms>=60000),
    count(*) FILTER(WHERE measured AND transport_ms>=120000),
    count(*) FILTER(WHERE measured AND output_ms>=30000),
    count(*) FILTER(WHERE measured AND output_ms>=60000),
    count(*) FILTER(WHERE measured AND output_ms>=120000),
    coalesce(max(transport_ms) FILTER(WHERE measured),0)::bigint,
    coalesce(max(output_ms) FILTER(WHERE measured),0)::bigint`

const gapRollupAggregate = `sum(stream_gap_samples),sum(transport_gap_30),sum(transport_gap_60),sum(transport_gap_120),
    sum(output_gap_30),sum(output_gap_60),sum(output_gap_120),max(max_transport_gap_ms),max(max_output_gap_ms)`

type streamGapStats struct {
	Samples             int64 `json:"samples"`
	Transport30         int64 `json:"transport_30"`
	Transport60         int64 `json:"transport_60"`
	Transport120        int64 `json:"transport_120"`
	Output30            int64 `json:"output_30"`
	Output60            int64 `json:"output_60"`
	Output120           int64 `json:"output_120"`
	TransportSuccess120 int64 `json:"transport_120_success"`
	OutputSuccess120    int64 `json:"output_120_success"`
	MaxTransportMS      int64 `json:"max_transport_ms"`
	MaxOutputMS         int64 `json:"max_output_ms"`
}

func (s *streamGapStats) merge(x streamGapStats) {
	s.Samples += x.Samples
	s.Transport30 += x.Transport30
	s.Transport60 += x.Transport60
	s.Transport120 += x.Transport120
	s.Output30 += x.Output30
	s.Output60 += x.Output60
	s.Output120 += x.Output120
	s.TransportSuccess120 += x.TransportSuccess120
	s.OutputSuccess120 += x.OutputSuccess120
	s.MaxTransportMS = max(s.MaxTransportMS, x.MaxTransportMS)
	s.MaxOutputMS = max(s.MaxOutputMS, x.MaxOutputMS)
}

// Old writers can store timing JSON without projecting it during the first
// rolling release. Reconcile a bounded overlap once, off the readiness path.
// New writers already maintain every level atomically, including late facts.
func (e *Engine) reconcileStreamGapRollout(ctx context.Context) {
	var done bool
	if err := e.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM schema_versions WHERE version='stream_gaps_overlap_1')").Scan(&done); err != nil || done {
		return
	}
	if !waitStartup(ctx, 30*time.Second) {
		return
	}
	end := time.Now().Truncate(time.Minute).Add(time.Minute)
	for attempt := 0; attempt < 3; attempt++ {
		err := e.repairStreamGaps(ctx, end.Add(-2*time.Hour), end, 100*time.Millisecond)
		if err == nil {
			_, err = e.DB.ExecContext(ctx, "INSERT INTO schema_versions(version,checksum) VALUES('stream_gaps_overlap_1','recent_attempts') ON CONFLICT DO NOTHING")
		}
		if err == nil {
			log.Print("stream_gap_rollout reconciled")
			return
		}
		if ctx.Err() != nil {
			return
		}
		log.Printf("stream_gap_rollout deferred class=%s", databaseErrorClass(err))
		if !waitStartup(ctx, 30*time.Second) {
			return
		}
	}
}

func (e *Engine) repairStreamGaps(ctx context.Context, from, to time.Time, pace time.Duration) error {
	repair := func(level string, start, end time.Time) error {
		for i := 0; i < 50; i++ {
			if !waitStartup(ctx, pace) {
				return ctx.Err()
			}
			err := e.prepareAttemptBucket(ctx, level, start.UnixMilli(), end.UnixMilli(), gapColumns, gapFactAggregate, gapRollupAggregate)
			if !errors.Is(err, errDurationPreparationBusy) {
				return err
			}
		}
		return errDurationPreparationBusy
	}
	for t := from.Truncate(time.Minute); t.Before(to); t = t.Add(time.Minute) {
		if err := repair("minute", t, t.Add(time.Minute)); err != nil {
			return err
		}
	}
	for t := from.Truncate(time.Hour); t.Before(to); t = t.Add(time.Hour) {
		if err := repair("hour", t, t.Add(time.Hour)); err != nil {
			return err
		}
	}
	y, m, d := from.In(e.Location).Date()
	for t := time.Date(y, m, d, 0, 0, 0, 0, e.Location); t.Before(to); t = t.AddDate(0, 0, 1) {
		if err := repair("day", t, t.AddDate(0, 0, 1)); err != nil {
			return err
		}
	}
	return nil
}
