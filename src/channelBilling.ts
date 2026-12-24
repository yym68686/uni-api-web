import type { Channel } from "./types";
import { channelProfitCost } from "./ChannelProfit";
import type { SubChannelSpendResult } from "./SubChannelSpend";
import { quoteLines, quoteMaximum, rateText, validRate } from "./costRates";
import type { SubImports } from "./sub2apiImports";
import { channelName, dateTime } from "./format";

// Only strip the suffix from API-generated billing labels. Configured names
// (including copies) may legitimately end in a hyphen and a number.
const billingSuffix = /-(?:\d+(?:\.\d+)?|未知倍率)$/;
const importedProvider = /^sub2api-[a-f0-9]{24}(?:--[\w-]+)?$/;

export function channelObservationName(row: Pick<Channel, "provider" | "provider_name" | "observation_name">): string {
  return row.observation_name || channelName(row);
}

export function channelBilling(row: Channel, imports?: SubImports): Channel {
  const source = row.source_id || "";
  const observed =
    imports?.model_billing?.[source]?.[row.provider]?.[
      row.upstream_model || row.model
    ];
  const label = observed?.name ?? imports?.labels?.[source]?.[row.provider];
  const quote = observed?.quote;
  const rate = quoteMaximum(quote);
  const configuredRate = observed?.default_rate ?? (observed?.rate_source === "advertised" ? observed.rate : null);
  const coefficient = observed?.coefficient;
  const groupRate = imports?.group_multipliers?.[source]?.[row.provider] ??
    (validRate(configuredRate) ? configuredRate / (validRate(coefficient) && coefficient > 0 ? coefficient : 1) : quote?.group_rate);
  return {
    ...row,
    provider_name: label ?? row.provider_name,
    observation_name: observed || importedProvider.test(row.provider) ? label?.replace(billingSuffix, "") : undefined,
    billing_multiplier: rate,
    billing_multiplier_source: rate != null ? quote?.source : undefined,
    billing_multiplier_observed_at: quote?.at,
    billing_quote: rate != null ? quote : undefined,
    billing_raw: observed?.rate,
    billing_default_multiplier: validRate(groupRate) ? groupRate : undefined,
  };
}

export const channelDefaultRate = (row: Channel) =>
  validRate(row.billing_default_multiplier) ? row.billing_default_multiplier : 1;

export function channelDefaultRateHint(row: Channel) {
  const basis = validRate(row.billing_default_multiplier) ? "分组倍率" : "分组倍率未提供，使用通用参考值";
  return "默认倍率 " + rateText(channelDefaultRate(row), 8) + "×（" + basis + "）。";
}

// The spend query has already applied each site's coefficient and deduplicated
// retries. Never divide a shared-key total, use attempt tokens, or apply it again.
export function scopedChannelRate(row: Channel, result?: SubChannelSpendResult): Channel {
  const bill = result?.data;
  const cost = channelProfitCost(bill);
  const official = row.stats?.official_cost_usd;
  const requests = row.stats?.requests ?? 0;
  const usage = row.stats?.usage_samples ?? 0;
  if (requests > 0 && usage > 0 && row.stats?.priced_samples === 0 && official == null) {
    return {...row, billing_multiplier:null, billing_multiplier_source:undefined, billing_status:"unpriced",
      billing_details:"当前用量没有可用标价，无法计算倍率或利润。请在模型价格中核对上游模型 ID 和单价。"};
  }
  const quote = row.billing_quote;
  const details: string[] = [];
  const validBasis = requests > 0 && usage > 0 && usage <= requests && validRate(official) && official > 0;
  const matched = bill?.matched_attempts ?? 0;
  const reconciled = matched + (bill?.confirmed_unbilled_attempts ?? 0);
  // history_limited takes precedence over pending/missing receipts on the
  // server. A partial numerator cannot price the full token mix. Pre-forward
  // rejections have no usage and cannot fill the gap. Retries mean that
  // enough receipts is necessary, but never proof of full coverage.
  // Only the server can identify a unique failed completion with no usage.
  // Unknown terminals and older API responses retain the conservative fallback.
  let missing2xx = 0;
  for (const counts of [bill?.missing_response_statuses, bill?.absent_receipt_statuses]) {
    for (const [code, n] of Object.entries(counts ?? {})) {
      if (/^2\d\d$/.test(code) && n > 0) missing2xx += n;
    }
  }
  const failed2xx = bill?.unmatched_failed_2xx_without_usage ?? 0;
  const missingSuccess = missing2xx > 0 && missing2xx !== failed2xx;
  const insufficient = cost?.provisional && (matched < usage || missingSuccess);
  const incompleteBound = cost?.upperBound && usage < requests;
  const multiple = cost && validBasis && reconciled > 0 && !insufficient && !incompleteBound
    ? cost.actual / official : null;
  const normalized = validRate(multiple);
  const paidWithoutBasis = !!cost && cost.actual > 0 && !validBasis;
  const quotedRate = paidWithoutBasis ? null : quoteMaximum(quote);
  const usesDefault = !normalized && quotedRate == null;
  let status: Channel["billing_status"];
  if (normalized && cost && bill) {
    const partial = cost.upperBound;
    status = partial ? "lower_bound" : cost.provisional || usage < requests || result?.isError ? "provisional" : undefined;
    details.push(
      (status === "provisional" ? "暂计" : partial ? "下限" : "实账") + " · 按所选窗口的实际用量加权",
      "折算成本 ¥" + rateText(cost.actual, 8) + " ÷ 官方标价 $" + rateText(official!, 8) + " = " + rateText(multiple, 7) + "×",
      "最终请求用量 " + usage + "/" + requests + "，已匹配 " + matched + " 笔扣费",
      "分子含已匹配的重试和失败扣款，分母只计最终请求。",
    );
    if (cost.provisional) details.push("留存历史不完整，后续可能上调或下调。");
    if (partial) details.push("账单尚未全部核对，仅统计已匹配的成本。");
    if (usage < requests) details.push("部分请求缺少用量，倍率仅供参考。");
    if (result?.isError) details.push("本次刷新失败，显示上一次核对结果。");
  } else if (paidWithoutBasis && cost) {
    details.push("已关联成本 ¥" + rateText(cost.actual, 8) + "，缺少可用的最终请求官方标价，无法计算窗口倍率。");
  } else if ((insufficient || incompleteBound) && cost) {
    details.push(
      "窗口账单与用量尚未对齐，暂不计算加权倍率。",
      "有用量的最终请求 " + usage + " 条，已匹配扣费 " + matched + " 笔，合计 ¥" + rateText(cost.actual, 8),
    );
    if (missingSuccess) details.push("部分 HTTP 2xx 响应缺少扣费凭证，无法确认用量是否已覆盖。");
    if (incompleteBound) details.push("部分请求缺少用量，无法确定成本倍率下限。");
  } else if (result?.isError) {
    if (!bill && usesDefault && validBasis) status = "unavailable";
    details.push("本次账单查询失败。");
  } else if (result?.isPending) {
    if (!bill && usesDefault && validBasis) status = "checking";
    details.push("正在查询所选窗口的业务账单。");
  } else {
    details.push("所选窗口暂无可计算的业务账单。");
  }
  if (failed2xx > 0) {
    details.push(`${failed2xx} 次收到 HTTP 2xx 后失败，未上报用量，费用仍待核对。`);
  }
  if (usesDefault) details.push(channelDefaultRateHint(row));
  else if (normalized && validRate(row.billing_default_multiplier) && quote?.group_rate !== row.billing_default_multiplier) {
    details.push("分组默认倍率 " + rateText(row.billing_default_multiplier, 8) + "×，仅供参考。");
  }
  if (quote) {
    details.push(normalized || paidWithoutBasis ? "以下为分项参考，独立于窗口加权结果" : "按可核实分项的最高倍率展示",
      ...quoteLines(quote, row.upstream_model || row.model));
  } else if (!normalized) details.push("暂无可核实的分项价格。");
  return {
    ...row,
    billing_multiplier: normalized ? multiple : quotedRate ?? channelDefaultRate(row),
    billing_multiplier_source: normalized ? "business" : usesDefault ? "default" : quote?.source,
    billing_status: status,
    billing_details: details.join("\n"),
  };
}

export const channelBillingMarker = {
  business: "账", observed: "测", advertised: "公", historical: "旧", mixed: "混", default: "默认",
} as const;

export function channelBillingHint(row: Channel): string | undefined {
  if (row.billing_details) return row.billing_details;
  const at = row.billing_multiplier_observed_at;
  const date = at ? `账单时间：${dateTime(at)}。` : "";
  const value = row.billing_multiplier;
  switch (row.billing_multiplier_source) {
    case "business": return `近期业务账单倍率：${value}。${date}后续请求倍率可能变化。`;
    case "observed": return `检测令牌账单倍率：${value}。${date}非业务账单。`;
    case "advertised": return `渠道管理公布倍率：${value}（待核对）。仅用于显示与排序，不代表已核实的实际消费。`;
    case "historical": return `历史检测倍率：${value}。${date}没有近期账单或公布倍率，不代表当前业务倍率。`;
    case "mixed": return `倍率：${value}。各绑定的数值一致，但证据来源不同。`;
  }
}
