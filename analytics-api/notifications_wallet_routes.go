package main

import (
	"context"
	"log"
	"slices"
	"sort"
	"time"
)

// Global is the compatibility fence for pre-upgrade records and unavailable
// binding evidence. Only digests, never gateway credentials, enter snapshots.
type forecastRoutes struct {
	Global string
	Wallet map[string]string
}

func (s *Service) forecastRoute(parent context.Context, c noticeConfig) forecastRoutes {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	src, err := s.control.source(ctx, c.Rules.Source)
	if err != nil {
		return forecastRoutes{}
	}
	// During a rolling gateway change, controls and the active group directory
	// can briefly describe different revisions. Retry one complete snapshot
	// within the original deadline rather than combining mismatched reads.
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return forecastRoutes{}
			case <-time.After(350 * time.Millisecond):
			}
		}
		gateway, err := readManagementGateway(ctx, src)
		if err == nil {
			routes, _, _, e := s.forecastBindings(ctx, c, gateway)
			if e == nil && routes.Wallet != nil {
				return routes
			}
		}
	}
	// Never infer a stable wallet from an unavailable snapshot.
	log.Print("event=forecast_route_fallback")
	doc, _, err := subGateway(ctx, src, "GET", "/v1/channel-controls", nil)
	if err != nil {
		return forecastRoutes{}
	}
	config, _ := doc["config_revision"].(string)
	revision, _ := doc["revision"].(string)
	return forecastRoutes{Global: routeIdentity(src.ID, config, revision)}
}

// Both hourly forecasts and /sleep must use the same ownership and active
// group information. Avoid a second gateway snapshot when computing backups.
func (s *Service) forecastBindings(ctx context.Context, c noticeConfig, g managementGatewayFacts) (forecastRoutes, []qualityBinding, []subChannelRef, error) {
	r := forecastRoutes{Global: routeIdentity(g.Source.ID, g.ConfigRevision, g.Revision)}
	facts := []managementGatewayFacts{g}
	bindings, err := s.managementBindingsFrom(ctx, s.control.db, c.Owner, facts)
	if err != nil {
		return r, nil, nil, err
	}
	refs, err := s.control.subChannelRefs(ctx, c.Owner)
	if err != nil {
		return r, nil, nil, err
	}
	bound, err := managementQualityBindings(bindings, refs, facts)
	if err != nil {
		return r, nil, nil, err
	}
	orders, err := readRoutingOrders(ctx, g.Source, g.Controls, true, true)
	if err != nil {
		// The legacy fence is conservative but still allows backup pricing
		// using the separate eligible-channel lookup in planRoutes.
		return r, bound, refs, nil
	}
	r.Wallet = walletRouteDigests(g, bound, refs, orders, c.Rules.Wallets)
	return r, bound, refs, nil
}

type forecastPath struct{ key, model string }

// Use serving rank within a key/model, not a catalog offset, group label,
// or revision. A different model or a reorder behind a provider cannot move
// it. For unassigned legacy gateways the controls override the catalog.
func walletRouteDigests(g managementGatewayFacts, bound []qualityBinding, refs []subChannelRef, orders map[string]map[string][]string, selected map[string]walletRule) map[string]string {
	var live retainedLive
	if decodeMap(g.Controls, &live) != nil {
		return nil
	}
	catalog := map[forecastPath]map[string]managementModel{}
	if orders == nil {
		orders = map[string]map[string][]string{}
		disabled := map[forecastPath][]string{}
		for _, rule := range live.Rules {
			disabled[forecastPath{rule.KeyID, rule.Model}] = rule.Disabled
		}
		for _, key := range g.Keys {
			excluded := snapshotExcluded(live.Rules, live.Channels, key.ID)
			orders[key.ID] = map[string][]string{}
			for _, row := range g.Routes[key.ID] {
				path := forecastPath{key.ID, row.Model}
				if !excluded[row.Provider] && !slices.Contains(disabled[path], row.Provider) {
					orders[key.ID][row.Model] = append(orders[key.ID][row.Model], row.Provider)
				}
			}
		}
		for _, rule := range live.Rules {
			providers := orders[rule.KeyID][rule.Model]
			if len(providers) > 0 && len(rule.Order) > 0 {
				rank := map[string]int{}
				for i, id := range rule.Order {
					rank[id] = i + 1
				}
				sort.SliceStable(providers, func(i, j int) bool {
					a, b := rank[providers[i]], rank[providers[j]]
					return a > 0 && (b == 0 || a < b)
				})
			}
		}
	}
	for key, rows := range g.Routes {
		for _, row := range rows {
			path := forecastPath{key, row.Model}
			if catalog[path] == nil {
				catalog[path] = map[string]managementModel{}
			}
			catalog[path][row.Provider] = row
		}
	}
	rates := map[string]*float64{}
	sites := map[string]map[string]bool{}
	for _, ref := range refs {
		rates[qualityGroupID(ref.Account, ref.Group)] = ref.RawRate
		site := subBindingSite(ref.Base)
		if sites[site] == nil {
			sites[site] = map[string]bool{}
		}
		sites[site][ref.Account] = true
	}
	bindings := map[string]qualityBinding{}
	for _, b := range bound {
		bindings[b.Provider] = b
	}
	config := map[string]string{}
	bases := map[string]string{}
	for _, p := range g.Providers {
		bases[p.Provider] = subBindingSite(p.Base)
		config[p.Provider] = tokenHash(mustJSON([]any{p.Base, p.RequestCapabilities, p.ExcludedRequestTypes, p.OnlyRequestTypes, p.ServiceTierScope, p.ServiceTierRouting}))
	}
	parts := map[string][]string{}
	for key, models := range orders {
		for model, providers := range models {
			for rank, id := range providers {
				row := catalog[forecastPath{key, model}][id]
				b := bindings[id]
				digest := tokenHash(mustJSON([]any{key, model, rank, id, row.Upstream, row.Engine, row.EngineMode, row.Protocol, config[id], b.Group, rates[qualityGroupID(b.Account, b.Group)]}))
				if b.Account != "" {
					parts[b.Account] = append(parts[b.Account], digest)
				} else {
					// Ambiguous keys can affect their own site, never every other site.
					for wallet := range sites[bases[id]] {
						parts[wallet] = append(parts[wallet], digest)
					}
				}
			}
		}
	}
	out := map[string]string{}
	for id := range selected {
		sort.Strings(parts[id])
		out[id] = tokenHash(mustJSON([]any{g.Source.ID, g.Source.Base, id, parts[id]}))
	}
	return out
}
