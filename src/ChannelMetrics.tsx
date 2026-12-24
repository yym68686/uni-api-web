import { Fragment, type ReactNode } from "react";
import { channelLatency, channelLatencyKind } from "./channelLatency";
import { PassiveDetection } from "./PassiveDetection";
import { FailureCounts } from "./FailureCounts";
import { BalanceAmount } from "./BalanceAmount";
import { LatencyBadge } from "./LatencyBadge";
import { CircleHelp, Info } from "./icons";
import type { Channel, Distribution, SiteWallet, Stats } from "./types";
import type { SiteBalanceResult } from "./ChannelAccountBalances";
import { Tip } from "./ui";
import { LoadingIndicator } from "./LoadingIndicator";
import {
  hasWalletAmount,
  walletStatusLabel,
  dateTime,
  ms,
  count,
  rate,
  reasonLabel,
} from "./format";
import { usd } from "./analytics";
import type { ActualCostRange } from "./actualCost";
import { SubChannelSpendValue } from "./SubChannelSpend";
import type { SubChannelSpendResult } from "./SubChannelSpend";
import { salePercent } from "./modelPrices";
import { ChannelProfit, channelProfitCost, requestEstimate, requestRevenue } from "./ChannelProfit";
import { groupRejectionDetail, type GroupRejection } from "./fingerprintRejections";
import { observationPreset, type ChannelMetricLayout, type ObservationColumn, type DetectionColumn } from "./observationColumns";
import { channelBillingHint, channelBillingMarker, channelDefaultRate, channelDefaultRateHint } from "./channelBilling";

import { rateText, validRate } from "./costRates";
type MetricColumnsProps = {
  layout?: ChannelMetricLayout;
  compact?: boolean;
  columns?: readonly ObservationColumn[];
  renderDetection?: (id: DetectionColumn) => ReactNode;
};
export function WalletAmount({ wallet, inlineDetails = false }: { wallet: SiteWallet; inlineDetails?: boolean }) {
  const known = hasWalletAmount(wallet);
  return <>
    {known && <BalanceAmount value={wallet.amount} />}
    {wallet.status === "error" && !inlineDetails ? <>
      {!known && <span className="muted">—</span>}
      <Tip text={<>{walletStatusLabel(wallet)}{wallet.checked_at ? <><br />查询于 {dateTime(wallet.checked_at)}</> : null}</>}>
        <span className="wallet-status-detail"><Info className="wallet-status-info" aria-label="余额更新详情" />{known ? "上次余额" : "更新失败"}</span>
      </Tip>
    </> : (wallet.status !== "ok" || !known) && <small className="muted"> {walletStatusLabel(wallet)}</small>}
  </>;
}
export function BalanceValue({
  balance,
  loading,
  bindingUnavailable,
  detail = false,
  placeholder = false,
}: {
  balance?: SiteWallet[];
  loading?: boolean;
  bindingUnavailable?: boolean;
  detail?: boolean;
  placeholder?: boolean;
}) {
  if (!balance?.length) {
    return loading
      ? <LoadingIndicator size="inline" label="查询余额" />
      : <span className="muted">{bindingUnavailable ? "关联读取失败" : placeholder ? "—" : "站点账号未核验"}</span>;
  }
  if (!detail && balance.length > 1) {
    return <Tip text={<div className="table-diagnostic-tip">
      {balance.map(wallet => <div key={wallet.account_id}>
        <strong>{wallet.label || "站点账号"}</strong> · <WalletAmount wallet={wallet} inlineDetails />
        {wallet.checked_at ? <div>{dateTime(wallet.checked_at)}</div> : null}
      </div>)}
      <div>各账号余额单独显示，不合计。</div>
    </div>}>
      <span className="mono">{balance.length} 个站点账号</span>
    </Tip>;
  }
  return (
    <div className={`balance-values ${detail ? "expanded" : ""}`}>
      {balance.map(wallet => wallet.status === "error" ? (
        <span key={wallet.account_id} className="amount">
          {detail && wallet.label && <small>{wallet.label} </small>}
          <WalletAmount wallet={wallet} />
        </span>
      ) : (
        <Tip key={wallet.account_id} keyboard={detail} text={<>
          <strong>{wallet.label || "站点账号余额"}</strong><br />
          {wallet.checked_at ? `查询时间 ${dateTime(wallet.checked_at)}` : "暂无查询时间"}<br />
          同一站点账号的渠道共享余额，不可相加。
        </>}>
          <span className="amount">
            {detail && wallet.label && <small>{wallet.label} </small>}
            <WalletAmount wallet={wallet} />
          </span>
        </Tip>
      ))}
    </div>
  );
}
function DispatchTiming({ value }: { value?: Distribution }) {
  return (
    <Tip
      keyboard={false}
      text={
        <>
          <strong>请求进入 uni-api → 渠道 HTTP 发起前</strong>
          <br />
          p95 {ms(value?.p95_ms)} · 最近 {ms(value?.last_ms)}
          <br />
          {count(value?.sample_count || 0)} 次样本 · 分位值为直方图上界估计
          <br />
          包含读包、排队与前序重试；不包含入口前耗时。
        </>
      }
    >
      <span className={`metric-value ${value?.p50_ms == null ? "muted" : ""}`}>
        {ms(value?.p50_ms)}
      </span>
    </Tip>
  );
}

const timingDetail = (value?: Distribution) =>
  `p50 ${ms(value?.p50_ms)} · p95 ${ms(value?.p95_ms)} · 最近 ${ms(value?.last_ms)}`;

export function ChannelFirstResponse({ stats, showP95 = false }: { stats?: Stats; showP95?: boolean }) {
  const kind = channelLatencyKind(stats);
  const value = channelLatency(stats, kind);
  const failed = stats?.failed_response_created;
  const samples = value?.sample_count ?? 0;
  return <Tip text={<>
    <strong>渠道请求发起 → {kind === "text" ? "首个上游正文片段" : "首个 response.created"}</strong>
    <br />
    仅统计成功完成的渠道尝试 · {count(samples)} 次首字样本
    <br />
    {timingDetail(value)} · 分位值为直方图上界估计
    {failed && <>
      <br />
      失败尝试（仅供排障） · {count(failed.sample_count)} 次首字样本
      {!!failed.sample_count && <><br />{timingDetail(failed)}</>}
    </>}
    {!!stats?.first_output?.sample_count && <>
      <br />
      首个上游输出（含正文、推理或工具调用）：{count(stats.first_output.sample_count)} 次 · {timingDetail(stats.first_output)}
    </>}
    <br />
    首个上游正文片段（所有尝试）：{count(stats?.first_text?.sample_count || 0)} 次 · {timingDetail(stats?.first_text)}
  </>}>
    <span className="dual-metric">
      {samples > 0 ? <>
        <LatencyBadge value={value?.p50_ms} />
        {showP95 && <span className="muted mono" aria-label={`p95 ${ms(value?.p95_ms)}`}>{ms(value?.p95_ms)}</span>}
        {kind === "text" && <small className="muted">正文</small>}
      </> : <span className="muted">
        {!value ? "未记录" : stats?.success === 0 ? "无成功样本" : "无首字样本"}
      </span>}
    </span>
  </Tip>;
}
export function Status({ row, upstreamGroup }: { row: Channel; upstreamGroup?: GroupRejection }) {
  if (upstreamGroup) return <Tip text={`${groupRejectionDetail(upstreamGroup)} 此状态来自指纹采样，不会自动修改网关规则。`}>
    <span className="status-pill cooling"><span className="tiny-dot" />分组已停用</span>
  </Tip>;
  return (
    <span className={`status-pill ${row.eligible ? "healthy" : row.reason === "channel_cooldown" ? "warning" : "cooling"}`}>
      <span className="tiny-dot" />
      {reasonLabel[row.reason] || (row.eligible ? "可用" : "不可用")}
    </span>
  );
}
export function TotalTiming({ value, successfulAttempts }: { value?: Distribution; successfulAttempts?: number }) {
  const samples = value?.sample_count || 0;
  const recorded = samples > 0;
  const missingLabel = value && successfulAttempts === 0 ? "无成功样本" : "未记录";
  return (
    <Tip keyboard={false} text={<>
      <strong>当前渠道尝试开始 → 离开当前渠道</strong><br />
      仅统计成功结束的渠道尝试；流式请求计到流结束。失败、取消、跳过及进行中的尝试不计入。
      不包含尝试此渠道之前的排队、前序重试，也不包含后续渠道耗时。<br />
      p50 {ms(value?.p50_ms)} · p95 {ms(value?.p95_ms)} · 最近 {ms(value?.last_ms)}<br />
      {count(samples)} 次耗时样本 · 分位值为直方图上界估计
      {!recorded ? <><br />当前范围未记录成功尝试的总时间。</> : (successfulAttempts ?? 0) > samples && <><br />部分成功尝试未记录耗时或历史摘要尚未补齐，仅统计已有耗时样本。</>}
    </>}>
      <div className="dual-metric" aria-label="渠道总时间">
        {recorded ? <>
          <span className="mono" aria-label={`总时间 p50 ${ms(value?.p50_ms)}`}>{ms(value?.p50_ms)}</span>
          <span className="muted mono" aria-label={`总时间 p95 ${ms(value?.p95_ms)}`}>{ms(value?.p95_ms)}</span>
        </> : <span className="muted">{missingLabel}</span>}
      </div>
    </Tip>
  );
}
export function ChannelMetricHeaders({
  keySelected = false,
  liveReadAt,
  channels = [],
  layout = "all",
  compact = false,
  columns = observationPreset(layout, compact),
  renderDetection,
}: MetricColumnsProps & {
  keySelected?: boolean;
  liveReadAt?: number;
  channels?: Channel[];
}) {
  function header(id: ObservationColumn) {
    switch (id) {
      case "remark": return <th scope="col" className="column-remark">备注</th>;
      case "multiplier": return <th scope="col" className="observation-multiplier"><Tip text="折算后的上游扣费 ÷ 最终请求的官方标价。账为实账，暂为暂计，≥ 为下限。缺少业务用量时依次显示检测、公布、历史分项中的最高倍率。">倍率</Tip></th>;
      case "status": return <th className="observation-status">路由状态</th>;
      case "inflight": return <th className="column-run observation-inflight">
        <Tip text={<>
          该渠道与模型在采样时尚未结束的上游尝试数，包含所有 API Key。按端点和流式条件筛选，与历史时间范围无关。
          <br />{liveReadAt ? `读取于 ${dateTime(liveReadAt / 1000)}。` : "暂未获取当前并发。"}开启自动刷新后每 5 秒更新。
        </>}>
          {keySelected ? "渠道总并发" : "当前并发"} <CircleHelp size={12} />
        </Tip>
      </th>;
      case "success": return <th className="column-run column-success">
        <Tip text={<FailureCounts channels={channels} summary />}>
          尝试成功率
        </Tip>
      </th>;
      case "passive": return <th scope="col" className="column-run column-passive"><PassiveDetection channels={channels} header /></th>;
      case "attempts": return <th className="column-quality">尝试数</th>;
      case "wait": return <th className="column-quality">
        <Tip text="请求进入 uni-api → 渠道 HTTP 发起前。包含前序重试耗时，悬停或展开查看详情。">
          请求前等待 <small>p50</small>
        </Tip>
      </th>;
      case "latency": return <th className="column-run">
        <Tip keyboard={false} text="仅统计成功完成的渠道尝试。优先使用首个 response.created；无创建事件样本时，显示首个上游正文片段的延迟。">首字 <small>p50 / p95</small></Tip>
      </th>;
      case "duration": return <th className="column-quality">
        <Tip text="当前渠道单次成功尝试从开始到离开的总时间；流式请求计到流结束。失败、取消、跳过及进行中的尝试不计入。不包含前序重试和后续渠道耗时。p50 / p95 为直方图上界估计。">
          总时间 <small>p50 / p95</small>
        </Tip>
      </th>;
      case "usage": return <th className="column-finance">Token / 缓存率</th>;
      case "estimated": return <th className="column-finance">估算消费</th>;
      case "actual": return <th className="column-finance">
        <Tip text="已关联账单按上游响应标识逐请求归属，跟随来源、调用 API key、渠道、模型、时间、端点和流式筛选。重试单独关联且每条账单只计一次；账单未完整匹配时显示已核对消费下界及利润上限。未接入关联的渠道按日金额仅作参考。">
          {keySelected ? "渠道实际消费" : "实际消费"} <CircleHelp size={12} />
        </Tip>
      </th>;
      case "profit": return <th className="column-finance">
        <Tip text="最终请求估算消费 × 售卖比例 × 6.9 − 渠道实际消费数值。只有尝试时，估算消费仅供排查，收入为零。成本未进行币种换算，不是财务利润，不能用于对账。覆盖不足时按现有记录标记暂计或上限。">
          利润参考 <CircleHelp size={12} />
        </Tip>
      </th>;
      case "balance": return <th className="column-balance">站点余额</th>;
      default: return renderDetection?.(id);
    }
  }
  return columns.map(id => <Fragment key={id}>{header(id)}</Fragment>);
}
export function ChannelMetricCells({
  row,
  inflight,
  balance,
  balanceLoading = false,
  balanceBindingUnavailable = false,
  actualRange,
  historicalCost,
  spend,
  importedChannel = false,
  stale = false,
  metricsUnavailable = false,
  layout = "all",
  compact = false,
  columns = observationPreset(layout, compact),
  renderDetection,
  remarkCell,
  upstreamGroup,
}: MetricColumnsProps & {
  row: Channel;
  inflight?: number | null;
  balance?: SiteBalanceResult;
  balanceLoading?: boolean;
  balanceBindingUnavailable?: boolean;
  actualRange: ActualCostRange;
  historicalCost?: { amount?: number | null; pending: boolean };
  spend?: SubChannelSpendResult;
  importedChannel?: boolean;
  stale?: boolean;
  metricsUnavailable?: boolean;
  remarkCell?: ReactNode;
  upstreamGroup?: GroupRejection;
}) {
  function cell(id: ObservationColumn) {
    switch (id) {
      case "remark": return remarkCell;
      case "multiplier": {
        const rate = row.billing_multiplier;
        const hasRate = validRate(rate);
        const value = hasRate ? rate : channelDefaultRate(row);
        const source = hasRate ? row.billing_multiplier_source : "default";
        const hint = hasRate || row.billing_details ? channelBillingHint(row) : channelDefaultRateHint(row);
        const marker = hasRate && row.billing_status === "provisional" ? "暂" : source && channelBillingMarker[source];
        const placeholder = row.billing_status === "unpriced" ? "未定价" : row.billing_status === "checking" ? "核对中" : row.billing_status === "unavailable" ? "未取得" : null;
        const prefix = hasRate && row.billing_status === "lower_bound" ? "≥" : "";
        const content =
          <span className="observation-rate-value" title={row.billing_details ? undefined : hint}>
            <span>{placeholder ?? prefix + rateText(value, source === "business" ? 3 : 4)}</span>
            {!placeholder && marker && <small>{marker}</small>}
          </span>;
        return <td className="observation-multiplier mono">
          {row.billing_details ? <Tip text={<span className="rate-details">{hint}</span>}>{content}</Tip> : content}
        </td>;
      }
      case "status": return <td className="observation-status"><Status row={row} upstreamGroup={upstreamGroup} /></td>;
      case "inflight": return <td className="mono column-run observation-inflight">{inflight == null ? "—" : inflight}</td>;
      case "success": {
        const measured = row.stats?.success_rate;
        const success = measured != null && measured >= 0 && measured <= 1 ? measured : null;
        const tone = success == null ? undefined : success >= 0.95 ? "healthy" : success >= 0.8 ? "warning" : "critical";
        return <td className="column-run column-success">
        <Tip keyboard={false} text={<FailureCounts channels={[row]} summary />}>
          <div className="success-cell">
            <span
              className={success == null ? "mono muted" : "mono attempt-rate"}
              data-tone={tone}
            >
              {success == null ? <span className="observation-no-sample">{row.history_configured === false ? "未接入" : stale ? "未同步" : metricsUnavailable ? "未取得" : "无样本"}</span> : rate(success)}
            </span>
            {!!row.stats?.success_rate_denominator && <small>{count(row.stats.success || 0)}/{count(row.stats.success_rate_denominator)}</small>}
          </div>
        </Tip>
      </td>;
      }
      case "passive": return <td className="column-run column-passive">
        <PassiveDetection channels={[row]} empty={row.history_configured === false ? "未接入" : stale ? "未同步" : metricsUnavailable ? "未取得" : undefined} />
      </td>;
      case "attempts": return <td className="mono column-quality">
        {metricsUnavailable
          ? "—"
          : row.history_configured === false
            ? "未接入"
            : stale && !row.stats?.success_rate_denominator
              ? "未同步"
              : count(row.stats?.success_rate_denominator || 0)}
      </td>;
      case "wait": return <td className="column-quality">
        <DispatchTiming value={row.stats?.request_to_dispatch} />
      </td>;
      case "latency": return <td className="column-run">
        <ChannelFirstResponse stats={row.stats} showP95 />
      </td>;
      case "duration": return <td className="column-quality">
        <TotalTiming value={row.stats?.duration} successfulAttempts={row.stats?.success} />
      </td>;
      case "usage": return <td className="mono column-finance">
        {row.stats?.usage_samples
          ? count(
              (row.stats.input_tokens || 0) + (row.stats.output_tokens || 0),
            )
          : "—"}
        <small className="usage-cache">{rate(row.stats?.cache_rate)}</small>
      </td>;
      case "estimated": return <td className="mono column-finance">{usd(row.stats?.estimated_cost_usd)}</td>;
      case "actual": return <td className="mono column-finance">
        {spend || importedChannel ? (
          <SubChannelSpendValue query={spend} />
        ) : !actualRange.supported ? (
          <Tip keyboard={false} text="此渠道未关联 sub2api 账号的业务 Key，只能读取上游按日汇总；当前滚动窗口不显示整日金额。">
            <span className="muted">按日</span>
          </Tip>
        ) : historicalCost?.pending ? (
          <LoadingIndicator size="inline" label="查询历史消费" />
        ) : historicalCost?.amount == null ? (
          <span className="muted">—</span>
        ) : (
          usd(historicalCost.amount)
        )}
      </td>;
      case "profit": {
        const profitCost = channelProfitCost(spend?.data);
        const percent = salePercent({ model: row.model, sale_percent: row.stats?.sale_percent });
        return <td className="column-finance">
        <ChannelProfit
          estimated={requestEstimate(row.stats)}
          revenueUSD={row.stats?.estimated_revenue_usd !== undefined || row.stats?.mixed_sale_percent ? requestRevenue(row.stats, percent) : undefined}
          mixed={row.stats?.mixed_sale_percent}
          actual={profitCost?.actual}
          upperBound={profitCost?.upperBound}
          provisional={profitCost?.provisional}
          salePercent={percent}
        />
      </td>;
      }
      case "balance": return <td className="column-balance">
        {compact && !balance?.data?.length && !balanceLoading && !balance?.isPending && !balanceBindingUnavailable ? <span className="muted">未核验</span> :
        <BalanceValue
          balance={balance?.data}
          loading={balanceLoading || balance?.isPending}
          bindingUnavailable={balanceBindingUnavailable}
        />}
      </td>;
      default: return renderDetection?.(id);
    }
  }
  return columns.map(id => <Fragment key={id}>{cell(id)}</Fragment>);
}
