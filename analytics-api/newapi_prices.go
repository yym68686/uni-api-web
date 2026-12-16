package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log"
	"math"
	"time"
)

// The public model catalog and the account's group rate are independent.
// Parse only rules whose pre-discount unit prices are unambiguous. In
// particular, do not use legacy model_ratio alongside a tiered expression.
type newAPIPrice struct {
	Model      string   `json:"model_name"`
	Groups     []string `json:"enable_groups"`
	QuotaType  *int     `json:"quota_type"`
	Mode       string   `json:"billing_mode"`
	Expr       string   `json:"billing_expr"`
	Input      float64  `json:"model_ratio"`
	Output     float64  `json:"completion_ratio"`
	CacheRead  float64  `json:"cache_ratio"`
	CacheWrite float64  `json:"cache_creation_ratio"`
}

func (m newAPIPrice) unitPrices(quota float64) subUnitPrices {
	if m.QuotaType == nil || *m.QuotaType != 0 {
		return subUnitPrices{}
	}
	switch m.Mode {
	case "tiered_expr":
		// A simple, single unconditional tier has the same prices for all
		// requests. Unsupported expressions have no advertised fallback.
		tier := newAPITier.FindStringSubmatch(m.Expr)
		if tier == nil || len(m.Expr) > 8192 {
			return subUnitPrices{}
		}
		parts, ok := newAPIExpressionPrices(base64.StdEncoding.EncodeToString([]byte(m.Expr)), tier[1])
		if !ok {
			return subUnitPrices{}
		}
		return subUnitPrices{parts["p"], parts["c"], parts["cr"], parts["cc"], parts["cc1h"]}
	case "", "ratio":
		if m.Expr != "" || quota <= 0 || math.IsInf(quota, 0) || math.IsNaN(quota) {
			return subUnitPrices{}
		}
		input := m.Input * 1e6 / quota
		return subUnitPrices{Input: input, Output: input * m.Output, Read: input * m.CacheRead, Write: input * m.CacheWrite}
	default:
		return subUnitPrices{}
	}
}

func publicGroupPrices(list []newAPIPrice, quota float64) map[string]map[string]subUnitPrices {
	out := make(map[string]map[string]subUnitPrices)
	for _, m := range list {
		if len(m.Model) > 192 {
			continue
		}
		if _, p := lookupUsagePrice(officialPriceMap, m.Model, ""); !p.Verified {
			continue
		}
		prices := m.unitPrices(quota)
		for _, group := range m.Groups {
			if group == "" || group == "auto" || len(group) > 256 {
				continue
			}
			if out[group] == nil {
				out[group] = map[string]subUnitPrices{}
			}
			if old, found := out[group][m.Model]; found && old != prices {
				out[group][m.Model] = subUnitPrices{}
				continue
			}
			if len(out[group]) < 256 {
				out[group][m.Model] = prices
			}
		}
	}
	for _, quotes := range out {
		for model, p := range quotes {
			if !p.valid() {
				delete(quotes, model)
			}
		}
	}
	return out
}

// Public prices belong to the site and group, independent of which test
// key was just synchronized. Changing a site's address clears billing.
const publishedPricesSQL = `jsonb_strip_nulls(jsonb_build_object(
 'published_prices',t.billing->'published_prices','published_at',t.billing->'published_at'))`

const newAPIPriceRefresh = 6 * time.Hour

// Keep a small public snapshot with the existing group metadata. Never put
// remote requests on the dashboard or management query path. Reads use the
// same restricted HTTP client as site sync, without cookies or credentials.
func (s *Service) refreshNewAPIPrices(ctx context.Context, base string) error {
	var list []newAPIPrice
	if err := newAPIJSON(ctx, base, "GET", "/api/pricing", nil, nil, &list); err != nil {
		return err
	}
	quota := 0.0
	for _, p := range list {
		if p.Mode == "" || p.Mode == "ratio" {
			if _, ref := lookupUsagePrice(officialPriceMap, p.Model, ""); ref.Verified {
				quota, _ = newAPIQuota(ctx, base)
				break
			}
		}
	}
	groups := publicGroupPrices(list, quota)
	raw, err := json.Marshal(groups)
	if err != nil || len(raw) > 4<<20 {
		return errSubResponseTooLarge
	}
	// A concurrent refresh or account edit must win. Never replace the
	// original group rate, key metadata or account settings.
	_, err = s.control.db.ExecContext(ctx, `UPDATE console_sub_targets t SET billing=t.billing ||
 jsonb_build_object('published_prices',coalesce($2::jsonb->g.remote_key,'{}'::jsonb),'published_at',$3::bigint)
 FROM console_sub_accounts a JOIN console_site_groups g ON g.account_id=a.id
 WHERE t.account_id=a.id AND t.group_id=g.id AND a.provider_kind='newapi' AND a.base=$1
 AND t.active AND jsonb_typeof(t.billing->'rate')='number'
 AND coalesce((t.billing->>'published_at')::bigint,0)<$4`, base, string(raw), time.Now().Unix(), time.Now().Add(-newAPIPriceRefresh).Unix())
	return err
}

func (s *Service) newAPIPriceLoop(ctx context.Context) {
	for ctx.Err() == nil {
		rows, err := s.control.db.QueryContext(ctx, `SELECT DISTINCT a.base FROM console_sub_accounts a JOIN console_sub_targets t ON t.account_id=a.id
 WHERE a.provider_kind='newapi' AND t.active AND jsonb_typeof(t.billing->'rate')='number'
 AND coalesce((t.billing->>'published_at')::bigint,0)<$1 ORDER BY a.base`, time.Now().Add(-newAPIPriceRefresh).Unix())
		var bases []string
		if err == nil {
			for rows.Next() {
				var base string
				if err = rows.Scan(&base); err != nil {
					break
				}
				bases = append(bases, base)
			}
			if err == nil {
				err = rows.Err()
			}
			rows.Close()
		}
		if err != nil && ctx.Err() == nil {
			log.Print("event=public_model_prices status=list_failed")
		} else if len(bases) > 0 {
			failed := 0
			for _, base := range bases {
				if ctx.Err() != nil {
					return
				}
				call, cancel := context.WithTimeout(ctx, 12*time.Second)
				if s.refreshNewAPIPrices(call, base) != nil {
					failed++
				}
				cancel()
			}
			log.Printf("event=public_model_prices sites=%d failed=%d", len(bases), failed)
		}
		if !waitStartup(ctx, 15*time.Minute) {
			return
		}
	}
}
