package main

import (
	"fmt"
	"math"
	"sort"
)

func creditStep(step float64) float64 {
	if step > 0 {
		return step
	}
	return .01
}
func roundedCredits(x, step float64) float64 {
	step = creditStep(step)
	return math.Ceil(max(0., x)/step-1e-9) * step
}
func yuan(credits, price float64) float64 { return math.Ceil(credits*price*100-1e-8) / 100 }

// Funding stages use cumulative, rounded requirements. Money already
// allocated is never counted twice. A hard cap cannot be rounded upwards.
func (p *sleepPlan) allocate(r noticeRules, wallets []forecastWallet, groups map[string]string) {
	rules := map[string]walletRule{}
	caps, spent := map[string]float64{}, map[string]float64{}
	for _, w := range wallets {
		if w.Rule.Yuan == 0 {
			w.Rule.Yuan = w.Coefficient
		}
		rules[w.ID] = w.Rule
		g := groups[w.ID]
		if w.Rule.Cap > 0 && (caps[g] == 0 || caps[g] > w.Rule.Cap) {
			caps[g] = w.Rule.Cap
		}
	}
	order := make([]int, 0, len(p.Rows))
	for i, row := range p.Rows {
		if row.Balance == nil || row.Topup <= 0 {
			continue
		}
		order = append(order, i)
		p.Required += yuan(row.Topup, rules[row.ID].Yuan)
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := p.Rows[order[i]], p.Rows[order[j]]
		if (a.DepletedAt == 0) != (b.DepletedAt == 0) {
			return a.DepletedAt != 0
		}
		if a.DepletedAt != b.DepletedAt {
			return a.DepletedAt < b.DepletedAt
		}
		return rules[a.ID].Yuan < rules[b.ID].Yuan
	})
	for stage := range 3 {
		for _, i := range order {
			w := &p.Rows[i]
			rule, g := rules[w.ID], groups[w.ID]
			required := w.Topup
			switch stage {
			case 0:
				required = roundedCredits(w.Rate*float64(p.Hours)-*w.Balance, rule.Step)
			case 1:
				required = w.Normal
			}
			goal := min(w.Topup, required)
			if goal <= w.Planned {
				continue
			}
			if caps[g] > 0 {
				goal = min(goal, w.Planned+max(0., caps[g]-spent[g]))
			}
			old := yuan(w.Planned, rule.Yuan)
			if r.Budget > 0 {
				if rule.Yuan <= 0 {
					continue
				}
				available := math.Floor((r.Budget-p.Total+old)*100+1e-7) / 100
				goal = min(goal, available/rule.Yuan)
			}
			step := creditStep(rule.Step)
			goal = math.Max(w.Planned, math.Floor(goal/step+1e-8)*step)
			cost := yuan(goal, rule.Yuan)
			if r.Budget > 0 && p.Total+cost-old > r.Budget+1e-8 {
				continue
			}
			spent[g] += goal - w.Planned
			w.Planned = goal
			if rule.Yuan > 0 {
				w.Yuan = &cost
			}
			p.Total += cost - old
		}
		if stage == 0 {
			p.Needs = p.Total
		}
		if stage == 1 {
			p.Normal = p.Total
		}
	}
	p.Buffer = p.Normal - p.Needs
	p.BackupCost = p.Total - p.Normal
	for _, i := range order {
		w := p.Rows[i]
		if w.Topup-w.Planned > 1e-7 {
			p.Constrained = true
			p.warnWallet(wallets[i], fmt.Sprintf("预算、单站限额或单价限制，仍缺 %.2f 额度。", w.Topup-w.Planned))
		}
	}
	if p.Constrained {
		p.warn("当前分配无法满足全部保障目标，请核实后再充值。")
	}
}

// A cheaper destination requires a routing decision. Compare the marginal
// change in reserve across ALL failure groups; never fund an unselected path
// as if the gateway had already changed. Suggestions are independent.
func (p *sleepPlan) compareRoutes(wallets []forecastWallet, groups map[string]string, base, raw map[string]float64, moved map[string]map[string]float64, routes map[planLoad]alternative) {
	if p.Constrained || len(p.candidates) == 0 {
		return
	}
	rows := map[string]planRow{}
	rules := map[string]walletRule{}
	for i, w := range wallets {
		rows[w.ID] = p.Rows[i]
		if w.Rule.Yuan == 0 {
			w.Rule.Yuan = w.Coefficient
		}
		rules[w.ID] = w.Rule
	}
	for path, options := range p.candidates {
		current, ok := routes[path]
		if !ok || raw[path.wallet] <= 0 {
			continue
		}
		known := false
		for _, opt := range options {
			if opt == current {
				known = true
			}
		}
		if !known {
			continue
		}
		group := groups[path.wallet]
		load := path.cost * base[path.wallet] / raw[path.wallet]
		cost := func(id string, delta float64) float64 {
			row, rule := rows[id], rules[id]
			if row.Balance == nil || rule.Yuan <= 0 || rule.Cap > 0 {
				return math.Inf(1)
			}
			peak := 0.
			for g, scenario := range moved {
				extra := scenario[id]
				if g == group {
					extra += delta
				}
				peak = max(peak, extra)
			}
			factor := float64(p.Hours) * (1 + p.fixedMargin/100)
			if row.Model.Calibrated && row.Model.Expected > 0 {
				factor = float64(p.Hours) * row.Model.Upper / row.Model.Expected
			}
			return yuan(roundedCredits(row.Target+factor*peak-*row.Balance, rule.Step), rule.Yuan)
		}
		best := 0.
		var dest string
		for _, alt := range options {
			if current.wallet == alt.wallet {
				continue
			}
			saved := cost(current.wallet, 0) - cost(current.wallet, -load*current.multiplier) + cost(alt.wallet, 0) - cost(alt.wallet, load*alt.multiplier)
			if saved > best+.005 {
				best, dest = saved, alt.wallet
			}
		}
		if dest != "" {
			p.Suggestions = append(p.Suggestions, fmt.Sprintf("%s · %s 的备用由 %s 改为 %s 可少补约 ¥%.2f", path.model, rows[path.wallet].Name, rows[current.wallet].Name, rows[dest].Name, best))
		}
	}
	sort.Strings(p.Suggestions)
}

// Re-price the original rule at issuance, never with hindsight. Keep the
// same routes, floors, steps, backup loads, caps and budget for both plans.
func freezeBaseline(r noticeRules, p *sleepPlan, data []forecastWallet, loads []planLoad, routes map[planLoad]alternative) {
	if p.Constrained || p.Learned+p.Calibrated == 0 {
		return
	}
	base := append([]forecastWallet(nil), data...)
	for i, w := range base {
		if w.model.Learned {
			base[i].Rate = w.model.Baseline / float64(p.Hours)
		}
		base[i].model = estimate{}
	}
	original := sleepPlan{Hours: p.Hours, Created: p.Created}
	pricePlan(r, &original, base, loads, routes)
	if original.Constrained {
		return
	}
	for i := range p.Rows {
		row := &p.Rows[i]
		if row.Model.Learned || row.Model.Calibrated {
			row.BaselineTopup = &original.Rows[i].Planned
		}
	}
}

// Signed native credits versus the original plan, not cash profit. Require a
// real reconciled top-up matching the proposal and the reserve still intact.
// A skipped payment or a shadow prediction is never evidence of savings.
func verifiedSavings(row planRow, review reviewRow) *float64 {
	if !review.Valid || review.unrelatedCredit || review.Depleted || row.BaselineTopup == nil || review.Credits <= 0 || math.Abs(review.Credits-row.Planned) > 1e-7 ||
		review.EndBalance == nil || *review.EndBalance+1e-7 < row.Floor+row.Reserve {
		return nil
	}
	saved := *row.BaselineTopup - review.Credits
	return &saved
}
