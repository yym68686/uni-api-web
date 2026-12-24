package main

import (
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
)

// Store both forms so older workers, old queued messages, and an explicit
// Telegram entity parse rejection can all use plain text.
type tgLine struct {
	plain, markdown string
	columns         string // repeat the heading on each page of a table
}
type tgReport []tgLine

func tgText(s string) tgLine {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\_*[]()~`>#+-=|{}.!", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return tgLine{plain: s, markdown: b.String()}
}
func tgBold(s string) tgLine {
	v := tgText(s)
	v.markdown = "*" + v.markdown + "*"
	return v
}
func tgCode(s string) tgLine {
	return tgLine{plain: s, markdown: "`" + strings.NewReplacer("\\", "\\\\", "`", "\\`").Replace(s) + "`"}
}
func tgJoin(parts ...tgLine) tgLine {
	var v tgLine
	for _, p := range parts {
		v.plain += p.plain
		v.markdown += p.markdown
	}
	return v
}
func tgRow(columns string, parts ...tgLine) tgLine {
	line := tgJoin(parts...)
	line.columns = columns
	return line
}
func (s *Service) tgLink(label, fragment string) tgLine {
	v := tgText(strings.Join(strings.Fields(label), " "))
	base := strings.TrimRight(s.cfg.PublicOrigin, "/")
	if !strings.HasPrefix(base, "https://") || v.plain == "" {
		return v
	}
	target := strings.NewReplacer("\\", "\\\\", ")", "\\)").Replace(base + "/#" + fragment)
	v.markdown = "[" + v.markdown + "](" + target + ")"
	return v
}
func (s *Service) walletLink(id, name string) tgLine {
	if id == "" {
		return tgText(name)
	}
	return s.tgLink(name, "view=balances&recharge="+url.QueryEscape(id))
}
func (s *Service) tgFooter() tgLine {
	if !strings.HasPrefix(s.cfg.PublicOrigin, "https://") {
		return tgLine{}
	}
	return tgJoin(s.tgLink("余额管理", "view=balances"), tgText("  ·  "), s.tgLink("路由", "view=routing"), tgText("  ·  "), s.tgLink("请求", "view=requests"))
}
func (d tgReport) pages() []tgLine {
	var pages []tgLine
	var page tgLine
	var units, count int
	var columns string
	for i, line := range d {
		if line.plain == "" {
			continue
		}
		n := len(utf16.Encode([]rune(line.plain))) + 1
		// Only malformed or abnormally long external data can exceed one page.
		if n > 3500 {
			line = tgText(string([]rune(line.plain)[:1600]) + "…")
			n = len(utf16.Encode([]rune(line.plain))) + 1
		}
		// Each row can contain both a link and a code/bold span. Leave
		// room for headers and navigation on dense wallet lists.
		headingSize := func() int {
			if line.columns == "" || columns == line.columns {
				return 0
			}
			return len(utf16.Encode([]rune(line.columns))) + 1
		}
		// Keep short trailing notes and navigation with the last rows.
		if units+n+headingSize() > 3600 || count >= 40 && (line.columns != "" || len(d)-i > 2) {
			pages = append(pages, page)
			page = tgBold(fmt.Sprintf("续表 · 第 %d 页", len(pages)+1))
			units, count, columns = 32, 0, ""
		}
		if page.plain != "" {
			page = tgJoin(page, tgText("\n"))
		}
		if size := headingSize(); size > 0 {
			page = tgJoin(page, tgCode(line.columns), tgText("\n"))
			units += size
		}
		columns = line.columns
		page = tgJoin(page, line)
		units += n
		count++
	}
	if page.plain != "" {
		pages = append(pages, page)
	}
	return pages
}

// Telegram does not render links inside a code block. Align the numeric
// columns first, leaving each name as a separate, tappable text link.
func (s *Service) walletTable(data []forecastWallet, cost bool) tgReport {
	title, header := "钱包余额", "余额（额度）  剩余(h)  钱包"
	if cost {
		title, header = "消耗估算", "额度/小时  钱包 · 依据"
	}
	out := tgReport{tgBold(fmt.Sprintf("%s · %d 个钱包", title, len(data)))}
	if strings.HasPrefix(s.cfg.PublicOrigin, "https://") {
		out = append(out, tgText("点击钱包名称打开充值页"))
	}
	for _, w := range data {
		link := s.walletLink(w.ID, w.Name)
		if cost {
			rate := "—"
			if w.Rate > 0 {
				rate = fmt.Sprintf("%.2f", w.Rate)
			}
			out = append(out, tgRow(header, tgCode(fmt.Sprintf("%9s", rate)), tgText("  "), link, tgText(" · "+w.History)))
			continue
		}
		amount, hours := "—", "—"
		if w.Fresh && w.Balance != nil {
			amount = fmt.Sprintf("%.2f", *w.Balance)
			if w.Rate > 0 {
				hours = fmt.Sprintf("%.1f", math.Max(0, *w.Balance/w.Rate))
			}
		}
		var note tgLine
		if !w.Fresh || w.Balance == nil {
			note = tgText(" · 余额待核实 " + w.Reason)
		}
		out = append(out, tgRow(header, tgCode(fmt.Sprintf("%10s  %6s", amount, hours)), tgText("  "), link, note))
	}
	if !cost {
		out = append(out, tgText("— 表示余额或剩余时间待核实"))
	}
	return append(out, s.tgFooter())
}

func (s *Service) alertMessage(lines []signalTG, status bool) tgReport {
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].level > lines[j].level })
	title := "监控动态"
	if status {
		title = "当前告警"
	}
	out := tgReport{tgBold(fmt.Sprintf("%s · %d 条", title, len(lines)))}
	for _, sig := range lines {
		label := "🟠 预警"
		if sig.level == 2 {
			label = "🔴 紧急"
		} else if sig.level == 0 {
			label = "🟢 已恢复"
		}
		body := tgText(sig.summary)
		kind, id, _ := strings.Cut(sig.subject, "/")
		if kind == "low" || kind == "stale" {
			// The suffix is generated by balanceLine. Names may contain separators.
			if pos := strings.LastIndex(sig.summary, " · 余额"); pos > 0 {
				body = tgJoin(s.walletLink(id, sig.summary[:pos]), tgText(sig.summary[pos:]))
			}
		}
		out = append(out, tgJoin(tgBold(label), tgText("  "), body))
	}
	return append(out, s.tgFooter())
}

func (s *Service) planMessage(p *sleepPlan) tgReport {
	out := tgReport{tgBold(fmt.Sprintf("睡前检查 · %d 小时", p.Hours))}
	loc, err := time.LoadLocation(p.Zone)
	if err != nil {
		loc = time.UTC
	}
	if p.Quantile > 0 {
		start := time.Unix(p.Created, 0).In(loc)
		out = append(out, tgText(fmt.Sprintf("%s → %s · 目标 P%d", start.Format("01/02 15:04"), start.Add(time.Duration(p.Hours)*time.Hour).Format("01/02 15:04"), p.Quantile)),
			tgText(fmt.Sprintf("自适应预测 %d/%d · 动态余量 %d/%d", p.Learned, len(p.Rows), p.Calibrated, len(p.Rows))))
		if p.Calibrated < len(p.Rows) {
			out = append(out, tgText("样本不足时沿用固定余量，目标覆盖率尚待验证。"))
		}
	}
	if p.WeekError != nil {
		out = append(out, tgText(fmt.Sprintf("近 7 天同长度窗口 · 加权绝对误差 %.1f%%（%d 个钱包样本）", *p.WeekError, p.WeekSamples)))
	}
	if p.Partial {
		out = append(out, tgBold("⚠ 仅含可估算部分，仍需核实"))
	}
	if p.Partial && p.Total == 0 {
		out = append(out, tgText("补款金额待核实"))
	} else {
		out = append(out, tgJoin(tgText(fmt.Sprintf("正常 ¥%.2f  ·  ", p.Normal)), tgBold(fmt.Sprintf("计划 ¥%.2f", p.Total))))
	}
	if p.Quantile > 0 && p.Total > 0 {
		out = append(out, tgText(fmt.Sprintf("基础 ¥%.2f · 余量及留存 ¥%.2f · 备用 ¥%.2f", p.Needs, p.Buffer, p.BackupCost)))
	}
	if p.EstimatedPrices > 0 {
		out = append(out, tgText(fmt.Sprintf("带 ≈ 的 %d 个钱包按站点系数估价，付款前请核对。", p.EstimatedPrices)))
	}
	if p.Constrained {
		out = append(out, tgBold("预算或单站受限，仍有缺口"))
	}
	soonest := math.Inf(1)
	var first tgLine
	var rows, urgent tgReport
	sorted := append([]planRow(nil), p.Rows...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].DepletedAt < sorted[j].DepletedAt })
	for _, row := range sorted {
		if row.Balance == nil {
			continue
		}
		link := s.walletLink(row.ID, row.Name)
		if row.Rate > 0 {
			h := max(0, *row.Balance/row.Rate)
			if row.DepletedAt > 0 {
				h = float64(row.DepletedAt-p.Created) / 3600
			}
			if h < soonest {
				first, soonest = link, h
			}
		}
		if row.Topup <= 0 && (row.DepletedAt == 0 || row.Rate <= 0) {
			continue
		}
		cash := "—"
		if row.Yuan != nil {
			cash = fmt.Sprintf("%.2f", *row.Yuan)
			if row.SitePrice > 0 {
				cash = "≈" + cash
			}
		}
		planned := row.Planned
		if p.Quantile == 0 {
			planned = row.Topup
		}
		if row.DepletedAt > 0 {
			at := time.Unix(row.DepletedAt, 0).In(loc).Format("15:04")
			if *row.Balance <= 0 {
				at = "已空"
			}
			urgent = append(urgent, tgRow("耗尽    补额度   实付¥   钱包", tgCode(fmt.Sprintf("%5s %8.2f %7s", at, planned, cash)), tgText("  "), link))
		} else {
			rows = append(rows, tgRow("补额度   实付估算(¥)   钱包", tgCode(fmt.Sprintf("%9.2f  %8s", planned, cash)), tgText("  "), link))
		}
	}
	if first.plain != "" {
		out = append(out, tgJoin(first, tgText(fmt.Sprintf(" 最早耗尽，约剩 %.1f 小时。", soonest))))
	}
	out = append(out, tgText("预算为估算，未下单。请核对备用容量与重试设置。"))
	if len(urgent) > 0 {
		out = append(out, tgBold("预计时段内耗尽或已空"))
		out = append(out, urgent...)
	}
	if len(rows) > 0 {
		out = append(out, tgBold("安全余量、留存与备用"))
		out = append(out, rows...)
	}
	if len(rows)+len(urgent) == 0 && !p.Partial {
		out = append(out, tgBold("无需补款"))
	}
	for _, group := range []struct {
		title string
		items []string
	}{{"风险提示", p.Risks}, {"备用路径", p.Transfers}, {"可选改路由方案（未生效，节省额不可相加）", p.Suggestions}} {
		if len(group.items) == 0 {
			continue
		}
		out = append(out, tgBold(group.title))
		for _, v := range group.items {
			if risk, ok := p.riskWallets[v]; ok {
				out = append(out, tgJoin(tgText("• "), s.walletLink(risk.id, risk.name), tgText(" · "+risk.reason)))
				continue
			}
			if route, ok := p.routeWallets[v]; ok {
				out = append(out, tgJoin(tgText("• "+route.model+" · "), s.walletLink(route.from, route.fromName), tgText(" 离线 → "), s.walletLink(route.to, route.toName)))
				continue
			}
			out = append(out, tgText("• "+v))
		}
	}
	return append(out, s.tgFooter())
}

func (s *Service) reviewMessage(r *forecastReview, detail bool) tgReport {
	if r == nil {
		return tgReport{tgBold("暂无当前设置的到期复盘"), tgText("到期后等待账单核实，通常需 15–60 分钟。")}
	}
	loc, e := time.LoadLocation(r.Zone)
	if e != nil {
		loc = time.UTC
	}
	out := tgReport{tgBold("用量预测复盘"), tgText(time.Unix(r.Started, 0).In(loc).Format("01/02 15:04") + " → " + time.Unix(r.Ends, 0).In(loc).Format("01/02 15:04")), tgText(fmt.Sprintf("%d 小时 · 可学习 %d/%d · 曾耗尽 %d", (r.Ends-r.Started)/3600, r.Verified, len(r.Rows), r.Depleted))}
	if r.Verified > 0 {
		out = append(out, tgText(fmt.Sprintf("有效样本合计 · 预测 %.2f · 实际 %.2f 额度", r.Forecast, r.Actual)),
			tgText(fmt.Sprintf("余量覆盖 %d/%d", r.Within, r.Verified)))
		if r.Actual > 0 {
			out = append(out, tgText(fmt.Sprintf("绝对误差合计占实际 %.1f%%", 100*r.AbsError/r.Actual)))
		}
	}
	if !detail {
		return append(out, tgText("发送 /review 查看各钱包余额和到账明细。"))
	}
	for _, w := range r.Rows {
		amount := func(v *float64) string {
			if v == nil {
				return "—"
			}
			return fmt.Sprintf("%.2f", *v)
		}
		out = append(out, tgRow("预测     实耗     期末    钱包", tgCode(fmt.Sprintf("%7.2f %8s %8s", w.Forecast, amount(w.Actual), amount(w.EndBalance))), tgText("  "), s.walletLink(w.ID, w.Name)))
		if w.Credits > 0 || w.Reason != "" || w.ExpectedEnd != nil {
			note := fmt.Sprintf("确认到账 %.2f", w.Credits)
			if w.ExpectedEnd != nil {
				note += fmt.Sprintf(" · 预计期末 %.2f", *w.ExpectedEnd)
			}
			if w.Unexplained != 0 {
				note += fmt.Sprintf(" · 未核对变动 %+.2f", w.Unexplained)
			}
			if w.Reason != "" {
				note += " · " + w.Reason
			}
			out[len(out)-1] = tgRow("预测     实耗     期末    钱包", out[len(out)-1], tgText("\n"+note))
		}
	}
	return append(out, s.tgFooter())
}
