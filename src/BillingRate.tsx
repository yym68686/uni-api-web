import type { SubTarget } from "./Sub2apiChecks";
import type { ManagedChannel } from "./channelManagement";
import { billingRate } from "./billingRates";
import { quoteLines, rateText } from "./costRates";
import { channelBillingMarker } from "./channelBilling";
import { CircleAlert } from "./icons";
import { Tip } from "./ui";

export function BillingRate({
  target, model = "", configured, compact = false,
}: {
  target: SubTarget;
  model?: string;
  configured?: ManagedChannel;
  compact?: boolean;
}) {
  const { rate, quote, model: upstream, mismatch, advertised, coefficient, groupRate } = billingRate(target, model, configured);
  const manual = target.billing?.source === "manual" && rate != null;
  const description = manual ? `渠道倍率 ${rate}×，用于渠道管理的价格对比、筛选和排序。` : [
    rate != null
      ? "按官方标价归一化，显示已知分项的最高倍率" + (model ? "" : "，跨模型取最高值")
      : groupRate != null ? `默认倍率 ${rateText(groupRate, 8)}×（分组倍率）` : "默认倍率 1×（分组倍率未提供或无法确定）",
    ...(quote && upstream ? [upstream, ...quoteLines(quote, upstream)] : ["站点系数 " + rateText(coefficient, 8)]),
    ...(advertised != null ? ["公布分组倍率 " + rateText(target.billing!.rate!, 8)] : []),
    ...(mismatch ? ["检测分组倍率与公布值不一致"] : []),
  ].join("\n");
  const content = <span className="mono management-metric normalized-cost">
    <span>{rateText(rate ?? groupRate ?? 1)}</span>
    <small>{manual ? (rate === 1 ? "默认" : "手动") : channelBillingMarker[quote?.source ?? "default"]}</small>
    {mismatch && <CircleAlert className="negative" aria-label="倍率不一致" size={12} />}
  </span>;
  return compact
    ? <Tip text={<span className="rate-details">{description}</span>}>{content}</Tip>
    : <div title={description}>{content}<small className="check-source rate-details">{description}</small></div>;
}
