package main

import (
	"context"
	"database/sql"
	"slices"
	"time"
)

type upstreamSamples struct {
	Completed int64    `json:"completed"`
	Rejected  int64    `json:"rejected"`
	Limited   int64    `json:"limited"`
	Failed    int64    `json:"failed"`
	Cancelled int64    `json:"cancelled"`
	Unknown   int64    `json:"unknown"`
	P95       float64  `json:"p95_ms"`
	Last      int64    `json:"last_dispatch_ms"`
	Routes    []string `json:"routes,omitempty"`
}

// Each billing fact is joined with its own terminal attempt. A 200 header,
// client cancellation or success on a fallback channel cannot advance a job.
// A buffered request can succeed without a protocol-specific terminal frame.
// A stream explicitly reported as unknown must never count as completed.
func (s *Service) upstreamEvidence(ctx context.Context, j upstreamRotation, hash string, from, to int64) (out upstreamSamples, err error) {
	if s.engine == nil || s.engine.DB == nil || from <= 0 || to <= from || hash == "" {
		return out, errUpstreamUnavailable
	}
	rows, err := s.engine.DB.QueryContext(ctx, `WITH bills AS (
 SELECT `+billingIdentityColumns+`,max(started_ms) sent,max(status) status,count(*) n
 FROM facts WHERE kind='billing' AND source_id=? AND upstream_key_hash=? AND at_ms>=? AND at_ms<=? AND started_ms>=?
 GROUP BY `+billingIdentityColumns+`), attempts AS (
 SELECT `+billingIdentityColumns+`,count(*) n,bool_and(coalesce(outcome IN ('success','completed'),false) AND response_completed IS DISTINCT FROM false AND (coalesce(terminal_kind,'') IN ('','completed') OR (NOT stream AND terminal_kind='unknown'))) ok,
 bool_and(coalesce(outcome IN ('cancelled','client_cancelled','hedge_cancelled'),false)) cancelled,
 max(first_output_ms) latency FROM facts WHERE kind='attempt' AND source_id=? AND at_ms>=? AND at_ms<=?
 GROUP BY `+billingIdentityColumns+`)
 SELECT b.provider,b.endpoint,b.upstream_model,
 count(*) FILTER(WHERE b.n=1 AND a.n=1 AND a.ok AND b.status BETWEEN 200 AND 299),
 count(*) FILTER(WHERE b.status IN (401,403)),count(*) FILTER(WHERE b.status=429),
 count(*) FILTER(WHERE (NOT a.ok AND NOT a.cancelled) OR b.status>=500),
 count(*) FILTER(WHERE a.n=1 AND a.cancelled AND b.status BETWEEN 200 AND 299),
 count(*) FILTER(WHERE b.n<>1 OR a.n IS DISTINCT FROM 1 OR b.status IS NULL),
 coalesce(percentile_disc(.95) WITHIN GROUP(ORDER BY a.latency) FILTER(WHERE a.ok),0),max(b.sent)
 FROM bills b LEFT JOIN attempts a USING (`+billingIdentityColumns+`)
 GROUP BY b.provider,b.endpoint,b.upstream_model ORDER BY 1,2,3`, j.Source, hash, from, to, from, j.Source, from, to)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var provider, endpoint, model string
		var row upstreamSamples
		if err = rows.Scan(&provider, &endpoint, &model, &row.Completed, &row.Rejected, &row.Limited, &row.Failed, &row.Cancelled, &row.Unknown, &row.P95, &row.Last); err != nil {
			return out, err
		}
		if _, ok := j.Providers[provider]; !ok {
			return out, errUpstreamConflict
		}
		out.Completed += row.Completed
		out.Rejected += row.Rejected
		out.Limited += row.Limited
		out.Failed += row.Failed
		out.Cancelled += row.Cancelled
		out.Unknown += row.Unknown
		out.P95 = max(out.P95, row.P95)
		out.Last = max(out.Last, row.Last)
		if row.Completed > 0 {
			out.Routes = append(out.Routes, provider+"\n"+endpoint+"\n"+model)
		}
	}
	return out, rows.Err()
}

func (j upstreamRotation) sampleBlock(now int64) string {
	current := j.Samples
	if current.Rejected > 0 {
		return "rejected"
	}
	if current.Limited > 0 {
		return "limited"
	}
	if current.Failed > 0 {
		return "failed"
	}
	if current.Unknown > 0 {
		return "incomplete"
	}
	if current.P95 > 0 && j.Baseline.P95 > 0 && current.P95 > max(j.Baseline.P95*2, j.Baseline.P95+1000) {
		return "latency"
	}
	if j.Baseline.Completed == 0 || len(j.Baseline.Routes) == 0 {
		return "no_baseline"
	}
	elapsed := time.Duration(now-j.Since) * time.Millisecond
	wait, minimum := 5*time.Minute, int64(10)
	switch j.Weight {
	case 10:
		wait, minimum = 10*time.Minute, 50
	case 100:
		wait, minimum = 15*time.Minute, 50
	}
	if current.Completed < minimum {
		return "samples"
	}
	if j.Weight >= 10 {
		for provider := range j.Providers {
			found := false
			for _, route := range current.Routes {
				if len(route) > len(provider) && route[:len(provider)+1] == provider+"\n" {
					found = true
					break
				}
			}
			if !found {
				return "missing_route"
			}
		}
		for _, route := range j.Baseline.Routes {
			if !slices.Contains(current.Routes, route) {
				return "missing_route"
			}
		}
	}
	if elapsed < wait {
		return "observing"
	}
	return ""
}

type upstreamGatewayView struct {
	Instance   string `json:"instance"`
	Generation int64  `json:"generation"`
	Revision   int64  `json:"revision"`
	Draining   int64  `json:"draining"`
	Check      string `json:"check"`
	Sample     int64  `json:"sample_ms"`
}

func (j upstreamRotation) gatewayBlock(reports []gatewayReceipt, drain bool) string {
	if len(reports) == 0 || len(reports) != expectedMembers("ROTATION_GATEWAY_REPLICAS") || !slices.Equal(roster(reports), j.Gateways) {
		return "roster"
	}
	for _, r := range reports {
		u := r.Upstream
		if u == nil || u.Protocol != 1 || !freshUpstream(u) || u.Generation != j.Generation || r.Applied != j.Revision {
			return "waiting_gateways"
		}
		if j.deliversCandidate() {
			if u.Operation != j.ID || u.Weight != j.Weight {
				return "waiting_gateways"
			}
			if u.Check == "rejected" || u.Check == "limited" {
				return u.Check
			}
			if u.Check != "ready" {
				return "preflight"
			}
		} else if u.Operation != "" {
			return "waiting_gateways"
		}
		if drain && (u.Draining != 0 || !j.Sealed && u.LastDrained > j.QuietSince && j.QuietSince != 0) {
			return "draining"
		}
	}
	return ""
}

func (j upstreamRotation) allReports(ctx context.Context, tx *sql.Tx) ([]gatewayReceipt, error) {
	reports, err := gatewayReports(ctx, tx, j.Source)
	if err != nil {
		return nil, err
	}
	// Include EVERY process observed since the task started, even if its last
	// report aged out. A vanished boot is not evidence of a drained consumer.
	var unfamiliar bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_credential_reports
 WHERE source_id=$1 AND seen_at>=to_timestamp($2::double precision/1000) AND NOT (boot_id=ANY($3::text[])))`, j.Source, j.Started, j.Gateways).Scan(&unfamiliar); err != nil {
		return nil, err
	}
	if unfamiliar {
		return nil, nil
	}
	return reports, nil
}
