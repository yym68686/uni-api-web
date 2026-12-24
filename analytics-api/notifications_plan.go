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
	ID, Name, History, Group, Until      string
	Checked                              int64
	Balance                              *float64
	Rate, Target, Reserve, Normal, Topup float64
	Yuan                                 *float64
}
type sleepPlan struct {
	Hours         int
	Created       int64
	Revision      string
	Normal, Total float64
	Rows          []planRow
	Risks         []string
	Transfers     []string
	Partial       bool
}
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
func (p *sleepPlan) message() string {
	total := "预计补款"
	if p.Partial {
		total = "可估算部分，仍需核实"
	}
	text := fmt.Sprintf("睡前检查 · %d 小时 · %s\n正常 ¥%.2f · 计划 ¥%.2f", p.Hours, total, p.Normal, p.Total)
	if p.Partial && p.Total == 0 {
		text = fmt.Sprintf("睡前检查 · %d 小时 · 补款金额待核实", p.Hours)
	}
	// Compare normal burn rates. Reserve funds cover mutually exclusive outages.
	var first string
	soonest := math.Inf(1)
	for _, row := range p.Rows {
		if row.Balance == nil || row.Rate <= 0 {
			continue
		}
		if h := max(0, *row.Balance/row.Rate); h < soonest {
			first, soonest = row.Name, h
		}
	}
	if first != "" {
		text += fmt.Sprintf("\n按已知消耗，%s 最早耗尽，约剩 %.1f 小时。", first, soonest)
	}
	for i, v := range p.Transfers {
		if i >= 4 {
			break
		}
		text += "\n" + v
	}
	for i, v := range p.Risks {
		if i == 5 {
			break
		}
		text += "\n⚠ " + v
	}
	for _, w := range p.Rows {
		if w.Balance == nil || w.Topup <= 0 {
			continue
		}
		text += fmt.Sprintf("\n%s 补 %.2f 额度", w.Name, w.Topup)
		if w.Yuan != nil {
			text += fmt.Sprintf("（约 ¥%.2f）", *w.Yuan)
		} else {
			text += "（待核价）"
		}
	}
	return text + "\n预算为估算，未下单。请核对备用容量与重试设置。"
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
	if send && n == 1 {
		// With alerts disabled, only a private command can request a sent plan.
		if err = enqueueTG(ctx, tx, c, p.message()+s.noticeLinks(), false, !c.Rules.Enabled); err != nil {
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
	pricePlan(c.Rules, p, data, loads, routes)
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
	facts := []managementGatewayFacts{gateway}
	bindings, err := s.managementBindingsFrom(ctx, s.control.db, c.Owner, facts)
	if err != nil {
		return err
	}
	refs, err := s.control.subChannelRefs(ctx, c.Owner)
	if err != nil {
		return err
	}
	bound, err := managementQualityBindings(bindings, refs, facts)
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
				p.warn(d.model + " · 备用单价未知，暂按相同额度消耗试算。")
			}
			routes[d] = alternative{b.Account, factor}
			break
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
	capTotals := map[string]float64{}
	for _, w := range wallets {
		rule := w.Rule
		rate := base[w.ID]
		if w.Rate <= 0 {
			p.warn(w.Name + " · 消耗历史不足，请核对或填写小时用量。")
		}
		w.Rate = rate
		extra := 0.0
		for _, scenario := range moved {
			extra = max(extra, scenario[w.ID])
		}
		m := float64(p.Hours) * (1 + r.Margin/100)
		row := planRow{ID: w.ID, Name: w.Name, Group: rule.Group, Rate: rate, Checked: w.Checked, History: w.History, Until: w.remaining(), Target: m*rate + rule.Floor, Reserve: m * extra}
		if !w.Fresh || w.Balance == nil {
			p.warn(w.Name + " · 缺少新鲜余额。")
			p.Rows = append(p.Rows, row)
			continue
		}
		row.Balance = w.Balance
		round := func(x float64) float64 {
			if x <= 0 {
				return 0
			}
			step := rule.Step
			if step == 0 {
				step = .01
			}
			return math.Ceil(x/step-1e-9) * step
		}
		row.Normal = round(row.Target - *w.Balance)
		row.Topup = round(row.Target + row.Reserve - *w.Balance)
		capTotals[group[w.ID]] += row.Topup
		if row.Topup > 0 && rule.Yuan <= 0 {
			p.warn(w.Name + " · 未填写充值单价，未计入人民币合计。")
		} else {
			price := math.Ceil(row.Topup*rule.Yuan*100-1e-8) / 100
			row.Yuan = &price
			p.Total += price
			p.Normal += math.Ceil(row.Normal*rule.Yuan*100-1e-8) / 100
		}
		p.Rows = append(p.Rows, row)
	}
	for _, w := range wallets {
		if w.Rule.Cap > 0 && capTotals[group[w.ID]] > w.Rule.Cap {
			p.warn(w.Name + " · 同站补款超过额度上限，请调整路由。")
		}
	}
	if r.Budget > 0 && p.Total > r.Budget {
		p.warn(fmt.Sprintf("超出预算 ¥%.2f，当前计划不可执行。", p.Total-r.Budget))
	}
	sort.Strings(p.Risks)
	sort.Strings(p.Transfers)
}
