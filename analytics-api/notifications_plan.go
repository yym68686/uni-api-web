package main

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"time"
)

type planRow struct {
	Route                                string   `json:",omitempty"`
	BaselineTopup                        *float64 `json:",omitempty"`
	Floor                                float64  `json:",omitempty"`
	SitePrice, UnitPrice                 float64
	Model                                estimate
	DepletedAt                           int64
	EndBalance                           *float64
	Planned                              float64
	Manual                               bool
	ID, Name, History, Group, Until      string
	Checked                              int64
	Balance                              *float64
	Rate, Target, Reserve, Normal, Topup float64
	Yuan                                 *float64
}
type sleepPlan struct {
	WeekError                           *float64
	WeekSamples                         int
	EstimatedPrices                     int
	Quantile, Learned, Calibrated       int
	Zone                                string
	Needs, Buffer, BackupCost, Required float64
	Constrained                         bool
	routes                              forecastRoutes
	Profile                             string `json:",omitempty"`
	Scope                               string `json:",omitempty"`
	fixedMargin                         float64
	candidates                          map[planLoad][]alternative
	Suggestions                         []string
	Hours                               int
	Created                             int64
	Revision                            string
	Normal, Total                       float64
	Rows                                []planRow
	Risks                               []string
	Transfers                           []string
	Partial                             bool
	routeWallets                        map[string]transferWallets
	riskWallets                         map[string]riskWallet
}
type riskWallet struct{ id, name, reason string }
type transferWallets struct{ model, from, fromName, to, toName string }
type demandPath struct{ key, model, endpoint string }
type planLoad struct {
	demandPath
	wallet, provider string
	cost             float64
}
type alternative struct {
	wallet     string
	multiplier float64
}
type costRoute struct{ key, provider, model, endpoint, wallet string }

func (p *sleepPlan) warn(v string) {
	p.Partial = true
	if len(p.Risks) < 50 && !slices.Contains(p.Risks, v) {
		p.Risks = append(p.Risks, v)
	}
}
func (p *sleepPlan) warnWallet(w forecastWallet, reason string) {
	line := w.Name + " · " + reason
	before := len(p.Risks)
	p.warn(line)
	if len(p.Risks) > before {
		if p.riskWallets == nil {
			p.riskWallets = map[string]riskWallet{}
		}
		p.riskWallets[line] = riskWallet{w.ID, w.Name, reason}
	} else if prior, ok := p.riskWallets[line]; ok && prior.id != w.ID {
		// A shared display name must never link to the wrong account.
		delete(p.riskWallets, line)
	}
}
func (s *Service) runPlan(ctx context.Context, c noticeConfig) {
	var id string
	var send bool
	var rev int64
	db := s.control.db
	if err := db.QueryRowContext(ctx, `SELECT id,revision,hours,send FROM console_notify_plans WHERE owner=$1 AND result IS NULL ORDER BY created LIMIT 1`, c.Owner).Scan(&id, &rev, &c.Rules.Hours, &send); err != nil {
		return
	}
	p := sleepPlan{Hours: c.Rules.Hours, Created: time.Now().Unix(), Rows: []planRow{}, Risks: []string{}}
	if c.Rev != rev {
		p.warn("设置已变化，请重新试算。")
		send = false
	} else {
		work, cancel := context.WithTimeout(ctx, 90*time.Second)
		s.buildPlan(work, c, &p)
		cancel()
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE console_notify_plans SET result=$2 WHERE id=$1 AND result IS NULL`, id, mustJSON(p))
	if err != nil {
		return
	}
	n, _ := res.RowsAffected()
	if n == 1 && c.Rev == rev && len(p.Rows) > 0 {
		if err = saveTrial(ctx, tx, c, id, &p, false, send); err != nil {
			return
		}
	}
	if send && n == 1 {
		// With alerts disabled, only a private command can request a sent plan.
		if err = enqueueTG(ctx, tx, c, s.planMessage(&p), false, !c.Rules.Enabled); err != nil {
			return
		}
	}
	_ = tx.Commit()
}
func (s *Service) buildPlan(ctx context.Context, c noticeConfig, p *sleepPlan) {
	data, e := s.forecastWallets(ctx, c, true)
	if e != nil || len(data) == 0 {
		p.warn("请核对订阅钱包与账单同步状态。")
		return
	}
	if len(data) < len(c.Rules.Wallets) {
		p.warn("部分钱包已移除，请更新订阅。")
	}
	var order bool
	if err := s.control.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_recharge_jobs WHERE owner=$1 AND account_id=ANY($2::text[]) AND state NOT IN ('done','failed','closed'))`, c.Owner, walletKeys(c.Rules)).Scan(&order); err != nil || order {
		p.warn("充值订单尚未核清，请先检查原订单，勿重复付款。")
	}
	loads := []planLoad{}
	routes := map[planLoad]alternative{}
	if c.Rules.Backup {
		if err := s.planRoutes(ctx, c, p, data, &loads, routes); err != nil {
			p.warn("路由或账单暂不可核实，以下仅为正常消耗估算。")
			loads = nil
		}
	}
	if p.routes.Global == "" && c.Rules.Enabled {
		p.routes = s.forecastRoute(ctx, c)
	}
	history, err := s.trainingSet(ctx, c, p.Hours, p.routes, p.Created)
	if err != nil {
		p.warn("历史复盘暂不可用，按固定余量估算。")
	}
	var totalActual, totalError float64
	for i := range data {
		w := &data[i]
		for _, sample := range history[w.ID] {
			if sample.Start < p.Created-7*86400 || w.Rule.Hourly > 0 {
				continue
			}
			p.WeekSamples++
			totalError += math.Abs(sample.Actual - sample.Expected)
			totalActual += sample.Actual
		}
		w.model = estimateSpend(*w, c, p.Hours, p.Created, history[w.ID])
		if w.model.Learned {
			w.Rate = w.model.Expected / float64(p.Hours)
			w.History = fmt.Sprintf("自适应预测 · %d 个独立窗口", w.model.Count)
		}
		if w.model.Extreme {
			p.warnWallet(*w, "历史误差超过 200% 余量上限，需人工核对。")
		}
	}
	if totalActual > 0 {
		pct := 100 * totalError / totalActual
		p.WeekError = &pct
	}
	pricePlan(c.Rules, p, data, loads, routes)
	freezeBaseline(c.Rules, p, data, loads, routes)
}
func (s *Service) planRoutes(ctx context.Context, c noticeConfig, p *sleepPlan, wallets []forecastWallet, loads *[]planLoad, routes map[planLoad]alternative) error {
	r := c.Rules
	src, err := s.control.source(ctx, r.Source)
	if err != nil {
		return err
	}
	gateway, err := readManagementGateway(ctx, src)
	if err != nil {
		return err
	}
	p.Revision = gateway.Revision
	p.candidates = make(map[planLoad][]alternative)
	identities, bound, refs, err := s.forecastBindings(ctx, c, gateway)
	p.routes = identities
	if err != nil {
		return err
	}
	byProvider := map[string]qualityBinding{}
	for _, b := range bound {
		byProvider[b.Provider] = b
	}
	groups := map[string]string{}
	for _, w := range wallets {
		groups[w.ID] = w.group()
	}
	rates := map[string]float64{}
	for _, ref := range refs {
		if ref.RawRate != nil {
			rates[qualityGroupID(ref.Account, ref.Group)] = *ref.RawRate
		}
	}
	end := time.Now().Unix() / 900 * 900
	start := end - 3600
	var boundary int64
	err = s.engine.DB.QueryRowContext(ctx, "SELECT greatest(first_received_ms,gap_after_ms,evicted_before_ms) FROM ingest_sources CROSS JOIN storage_state WHERE source_id=? AND singleton", r.Source).Scan(&boundary)
	if err != nil || boundary > start*1000 {
		p.warn("近期请求有采集缺口，无法确认备用覆盖。")
	}
	captured := newSpendCapture(false)
	totals := map[costRoute]float64{}
	captured.onDebit = func(b billingFact, account string, amount float64) {
		if _, ok := groups[account]; !ok {
			return
		}
		if len(r.Models) > 0 && !slices.Contains(r.Models, b.Model) {
			return
		}
		totals[costRoute{b.Key, b.Provider, b.Model, b.Endpoint, account}] += amount
	}
	rows, err := s.readAttributedChannelSpend(ctx, c.Owner, QueryFilter{SourceID: r.Source, SourceIDs: []string{r.Source}, KeyID: r.Key, Endpoint: r.Endpoint, Stream: r.Stream}, start, end, captured)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if len(r.Models) > 0 && !slices.Contains(r.Models, row.Model) {
			continue
		}
		if row.Status != "complete" {
			p.warn("部分实际扣费未匹配，备用需求可能低估。")
		}
	}
	seen := map[string]bool{}
	for k, cost := range totals {
		if cost <= 0 {
			continue
		}
		if byProvider[k.provider].Account != k.wallet {
			p.warn(k.model + " · 近期渠道与当前钱包绑定不同。")
			continue
		}
		seen[k.model] = true
		*loads = append(*loads, planLoad{demandPath{k.key, k.model, k.endpoint}, k.wallet, k.provider, cost})
	}
	for _, m := range r.Models {
		if !seen[m] {
			p.warn(m + " · 无可归属的近期扣费，备用待核实。")
		}
	}
	if len(*loads) == 0 {
		p.warn("无可归属的业务扣费，无法计算备用。")
		return nil
	}
	sort.Slice(*loads, func(i, j int) bool { return (*loads)[i].cost > (*loads)[j].cost })
	paths := map[demandPath][]automationChannel{}
	for _, d := range *loads {
		channels, ok := paths[d.demandPath]
		if !ok {
			if len(paths) >= 32 {
				p.warn("路由超过 32 组，请缩小模型范围以核实全部备用。")
				break
			}
			channels, err = s.automationCatalog(ctx, src, AutomationTask{Kind: "quality", KeyID: d.key, Model: d.model, Policy: AutomationPolicy{Endpoint: d.endpoint, Stream: r.Stream}})
			paths[d.demandPath] = channels
			if err != nil {
				p.warn(d.model + " · 无法确认有效路由。")
				continue
			}
		}
		primary := byProvider[d.provider]
		for _, ch := range channels {
			if !ch.Eligible {
				continue
			}
			b := byProvider[ch.Provider]
			if b.Account == "" || groups[b.Account] == "" {
				p.warn(d.model + " · 路由含未订阅或未绑定钱包，接替顺序待核实。")
				continue
			}
			if groups[b.Account] == groups[d.wallet] {
				continue
			}
			from, to := rates[qualityGroupID(primary.Account, primary.Group)], rates[qualityGroupID(b.Account, b.Group)]
			factor := 1.0
			if from > 0 && to > 0 {
				factor = to / from
			} else {
				if _, chosen := routes[d]; !chosen {
					p.warn(d.model + " · 备用单价未知，暂按相同额度消耗试算。")
				} else {
					continue
				}
			}
			option := alternative{b.Account, factor}
			if _, ok := routes[d]; !ok {
				routes[d] = option
			}
			if from > 0 && to > 0 {
				p.candidates[d] = append(p.candidates[d], option)
			}
		}
	}
	if err = verifyManagementGateway(ctx, gateway); err != nil {
		return err
	}
	return nil
}
func (w forecastWallet) group() string {
	if w.Rule.Group != "" {
		return "group:" + w.Rule.Group
	}
	return w.site
}
func pricePlan(r noticeRules, p *sleepPlan, wallets []forecastWallet, loads []planLoad, routes map[planLoad]alternative) {
	// A whole site fails together. All demand moving to the same survivor in
	// that scenario is additive. Different single-site failures are exclusive.
	names := map[string]string{}
	group := map[string]string{}
	base := map[string]float64{}
	raw := map[string]float64{}
	for _, d := range loads {
		raw[d.wallet] += d.cost
	}
	for _, w := range wallets {
		names[w.ID] = w.Name
		group[w.ID] = w.group()
		base[w.ID] = max(w.Rate, raw[w.ID])
		if w.model.Learned {
			base[w.ID] = w.Rate
		}
	}
	moved := map[string]map[string]float64{}
	for _, d := range loads {
		dest, ok := routes[d]
		site := group[d.wallet]
		if !ok || dest.multiplier <= 0 || group[dest.wallet] == "" || group[dest.wallet] == site {
			p.warn(d.model + " · " + d.endpoint + " 缺少已核实的独立备用站点。")
			continue
		}
		line := fmt.Sprintf("%s · %s 离线 → %s", d.model, names[d.wallet], names[dest.wallet])
		if !slices.Contains(p.Transfers, line) {
			p.Transfers = append(p.Transfers, line)
			if p.routeWallets == nil {
				p.routeWallets = map[string]transferWallets{}
			}
			p.routeWallets[line] = transferWallets{d.model, d.wallet, names[d.wallet], dest.wallet, names[dest.wallet]}
		} else if prior, ok := p.routeWallets[line]; ok && (prior.from != d.wallet || prior.to != dest.wallet) {
			// The same display names can belong to different accounts.
			delete(p.routeWallets, line)
		}
		if moved[site] == nil {
			moved[site] = map[string]float64{}
		}
		scale := 1.0
		if raw[d.wallet] > 0 {
			scale = base[d.wallet] / raw[d.wallet]
		}
		moved[site][dest.wallet] += d.cost * scale * dest.multiplier
	}
	p.fixedMargin = r.Margin
	p.Quantile = r.percentile()
	p.Zone = r.Zone
	for _, w := range wallets {
		rule := w.Rule
		rate := base[w.ID]
		if w.Rate <= 0 {
			p.warnWallet(w, "消耗历史不足，请核对或填写小时用量。")
		}
		if rate > w.Rate {
			w.History = "近期业务扣费"
		}
		w.Rate = rate
		extra := 0.0
		for _, scenario := range moved {
			extra = max(extra, scenario[w.ID])
		}
		margin := r.Margin / 100
		if w.model.Calibrated && w.model.Expected > 0 {
			margin = w.model.Upper/w.model.Expected - 1
			p.Calibrated++
		}
		if w.model.Learned {
			p.Learned++
		}
		m := float64(p.Hours) * (1 + margin)
		// Actual plan rates can include the live traffic floor. Compare
		// like for like in reviews, including the buffer used at issuance.
		model := w.model
		model.Baseline = max(model.Baseline, raw[w.ID]*float64(p.Hours))
		model.Upper = rate * m
		row := planRow{Floor: rule.Floor, UnitPrice: rule.Yuan, Model: model, Manual: rule.Hourly > 0, ID: w.ID, Name: w.Name, Group: rule.Group, Rate: rate, Checked: w.Checked, History: w.History, Until: w.remaining(), Target: m*rate + rule.Floor, Reserve: m * extra}
		if !w.Fresh || w.Balance == nil {
			p.warnWallet(w, "缺少新鲜余额。")
			p.Rows = append(p.Rows, row)
			continue
		}
		row.Balance = w.Balance
		if rate > 0 {
			projected := *w.Balance - rate*float64(p.Hours)
			row.EndBalance = &projected
			hours := w.model.remaining(*w.Balance, rate)
			row.Until = fmt.Sprintf("约 %.1f 小时", hours)
			if projected <= 0 {
				row.DepletedAt = p.Created + int64(math.Round(hours*3600))
			}
		} else if *w.Balance <= 0 {
			row.DepletedAt = p.Created
		}
		if rate <= 0 && extra <= 0 && rule.Floor == 0 {
			// Never suggest paying off an inactive account just because its
			// last recorded credit was negative.
			p.Rows = append(p.Rows, row)
			continue
		}
		row.Normal = roundedCredits(row.Target-*w.Balance, rule.Step)
		row.Topup = roundedCredits(row.Target+row.Reserve-*w.Balance, rule.Step)
		if rule.Yuan <= 0 && w.Coefficient > 0 {
			row.SitePrice = w.Coefficient
			row.UnitPrice = w.Coefficient
			if row.Topup > 0 {
				p.EstimatedPrices++
			}
		}
		if row.Topup > 0 && row.UnitPrice <= 0 {
			p.warnWallet(w, "未填写充值单价，未计入人民币合计。")
		}
		p.Rows = append(p.Rows, row)
	}
	p.allocate(r, wallets, group)
	p.compareRoutes(wallets, group, base, raw, moved, routes)
	sort.Strings(p.Risks)
	sort.Strings(p.Transfers)
}
