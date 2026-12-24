import type { Stats } from "./types";
import { Tip } from "./ui";
import type { SubChannelSpend } from "./SubChannelSpend";

const known = (value: number | null | undefined): value is number =>
  typeof value === "number" && Number.isFinite(value) && value >= 0;

// Attempt-only estimates are diagnostic. Their bills still count as costs.
// Reject mixed samples from older analytics replicas during a rolling update.
export function requestEstimate(stats?: Stats) {
  if (stats?.requests === 0) return 0;
  const usage = stats?.usage_samples ?? 0;
  if (stats?.requests != null && usage > stats.requests) return null;
  if (stats?.priced_samples != null && stats.priced_samples < usage) return null;
  return known(stats?.estimated_cost_usd) ? stats.estimated_cost_usd : null;
}

// Costs already assigned to this exact caller/filter are a lower bound on the
// total cost. Subtracting that bound gives a profit upper bound, not an estimate
// that assumes the missing requests were free. Never use shared-key totals.
export function channelProfitCost(spend?: SubChannelSpend) {
  if (spend?.scope !== "matched_requests") return undefined;
  if (spend.status === "complete" && known(spend.actual_cost_usd))
    return { actual: spend.actual_cost_usd, upperBound: false };
  const reconciled = (spend.matched_attempts || 0) + (spend.confirmed_unbilled_attempts || 0);
  if (spend.status === "history_limited" && reconciled > 0 && known(spend.observed_cost_usd))
    return { actual: spend.observed_cost_usd, upperBound: false, provisional: true };
  if (spend.status !== "complete" && spend.status !== "history_limited" && reconciled > 0 && known(spend.matched_cost_usd))
    return { actual: spend.matched_cost_usd, upperBound: true };
  return undefined;
}

// A missing field denotes an older analytics server. Explicit null is incomplete.
export function requestRevenue(stats: Stats | undefined, percent: number) {
  if (stats?.requests === 0) return 0;
  const estimate = requestEstimate(stats);
  if (estimate == null) return null;
  if (stats?.estimated_revenue_usd !== undefined) return known(stats.estimated_revenue_usd) ? stats.estimated_revenue_usd : null;
  return !stats?.mixed_sale_percent && known(percent) ? estimate * (percent / 100) : null;
}

export function channelProfit(
  estimated?: number | null,
  actual?: number | null,
  salePercent = 2.5,
  revenueUSD?: number | null,
) {
  if (!known(estimated) || !known(actual) || !known(salePercent)) return null;
  if (revenueUSD !== undefined && !known(revenueUSD)) return null;
  const revenue = (revenueUSD ?? estimated * (salePercent / 100)) * 6.9;
  const amount = revenue - actual;
  if (!Number.isFinite(revenue) || !Number.isFinite(amount)) return null;
  const margin = revenue > 0 ? amount / revenue : null;
  return {
    amount,
    margin: margin != null && Number.isFinite(margin) ? margin : null,
  };
}

export function ChannelProfit({
  estimated,
  actual,
  salePercent = 2.5,
  revenueUSD,
  mixed,
  upperBound = false,
  provisional = false,
}: {
  estimated?: number | null;
  actual?: number | null;
  salePercent?: number;
  revenueUSD?: number | null;
  mixed?: boolean;
  upperBound?: boolean;
  provisional?: boolean;
}) {
  const profit = channelProfit(estimated, actual, salePercent, revenueUSD);
  const number = (value: number) =>
    value.toLocaleString("en-US", {
      minimumFractionDigits: 2,
      maximumFractionDigits: 6,
    });
  const percent =
    profit?.margin == null
      ? "—"
      : `${(profit.margin * 100).toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 })}%`;
  // A current-history subtotal is not guaranteed to be a lower bound. Even if
  // both flags arrive, never present the corresponding profit as an upper bound.
  const bounded = upperBound && !provisional;
  const prefix = bounded ? "≤" : "";
  const displayedPercent = profit?.margin == null ? "—" : prefix + percent;
  const explanation = profit
    ? `${provisional ? "历史不完整，使用当前留存记录匹配的暂计费用计算参考利润。不是完整利润或可信上下限，历史冲突或缺失可能使费用及利润上调或下调，不能据此结算。" : bounded ? "账单尚未全部核对，使用已核对费用计算利润上限。实际费用可能更高，实际利润及利润率可能更低；未核对费用没有按零处理。全部核对完成后自动显示正常利润。" : ""}${revenueUSD != null ? `${mixed ? "混合售卖比例，" : ""}各 Key 的预计收入合计 $${revenueUSD} × 6.9 − ${actual} = ¥${profit.amount}。利润率 = 利润 ÷ 换算后预计收入。` : `仅取数值：${estimated} × ${salePercent}% × 6.9 − ${actual} = ¥${profit.amount}${provisional ? "（暂计参考）" : bounded ? "（上限）" : ""}。利润率 = 利润 ÷（估算消费 × ${salePercent}% × 6.9）。`}${profit.margin == null ? "收入为 0，利润率无法计算。" : ""}收入仅按最终请求估算，重试和并发尝试只计已核对的成本。`
    : "等待估算消费和渠道实际消费均可用后计算；未查询到的金额不按 0 处理。";
  return (
    <Tip keyboard={false} text={`${explanation} 经营参考，成本币种未换算，不可用于对账。`}>
      <div
        className={`channel-profit mono ${profit == null ? "muted" : profit.amount < 0 ? "negative" : provisional ? "profit-provisional" : bounded ? "profit-upper-bound" : profit.amount > 0 ? "profit-positive" : ""}`}
      >
        <span>{profit ? `${prefix}¥${number(profit.amount)}` : "—"}</span>
        <small className="channel-profit-rate">
          {profit && (bounded || provisional) && <span className="profit-bound-label" aria-hidden="true">{provisional ? "暂计" : "上限"}</span>}
          <span aria-label={`${provisional ? "暂计利润率" : bounded ? "利润率上限" : "利润率"} ${displayedPercent}`}>{displayedPercent}</span>
        </small>
      </div>
    </Tip>
  );
}
