import { SleepCheck } from "./TelegramSettings";
import { sessionExpired } from "./polling";
import { channelLatency } from "./channelLatency";
import type { ManagementPagePosition } from "./managementQuery";
import { useDashboardSnapshot } from "./dashboardSnapshot";
import { PageLoading, TableLoading, DetailLoading } from "./PageLoading";
import { LoadingIndicator } from "./LoadingIndicator";
import { CompactDialogHeader } from "./CompactDialog";
import { endpointChoices, readKeys } from "./requestFilters";
import { PassiveDetails } from "./PassiveDetection";
import { matchesPassive, passiveFilters } from "./passive";
import { FailureCounts, failureReasonLabel } from "./FailureCounts";
import { refreshAccountBalanceAfterLogin } from "./accountBalance";
import type { SiteWallet } from "./types";
import { useKeyRequestStats } from "./keyRequestStats";
import { ChannelTierTPS, useChannelTierTPS } from "./channelTierTPS";
import {
  Fragment,
  lazy,
  Suspense,
  useDeferredValue,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { ReactNode } from "react";
import { useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { AnimatePresence, m as motion } from "motion/react";
import * as Dialog from "@radix-ui/react-dialog";
import {
  Activity,
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  CircleHelp,
  Clock3,
  Filter,
  GripVertical,
  KeyRound,
  Layers3,
  RefreshCw,
  Search,
  Server,
  SlidersHorizontal,
  Unplug,
  Wallet,
  X,
} from "./icons";
import {
  ApiError,
  AnalyticsInitializingError,
  initializationRetryInterval,
  channelParams,
  request,
  analyticsRequest,
} from "./api";
import { ObservedAvailabilityFeedback, ObservedDetectionActions, ObservedDetectionRow, useObservedDetection } from "./ObservedDetection";
import { observedTierStatus, ServiceTierCell } from "./serviceTierTable";
import { isCapabilityCheck, serviceTierName } from "./serviceTierStatus";
import {
  ChannelCheckAction,
  LatestChannelCheck,
  qualityForRow,
  useChannelChecks,
  withSubQuality,
  useSubQualitySummary,
} from "./ChannelChecks";
import { astraQualityModel, astraQualityModel63, isAstraQualityRow, useAstraQuality, type AstraQuality } from "./modelQuality";
import {
  useChannelControls,
  ChannelControlReset,
  ChannelRowActions,
  RouteDisableCheckbox,
  RoutePinButton,
  stoppedOutsideScope,
} from "./ChannelControls";
import { ChannelStopDialog, type StopTarget } from "./ChannelStopDialog";
import { useChannelRouteDrag } from "./ChannelRouteDrag";
import { useRouteGroupOrder } from "./useRouteGroupOrder";
import { useSubImports } from "./sub2apiImports";
import type { SubImportsQuery } from "./sub2apiImports";
import { ChannelModels } from "./ChannelModels";
import { DetailDrawer } from "./DetailDrawer";
import { ChannelSortDialog } from "./ChannelSortDialog";
import { previewChannelOrder, sortChannels } from "./channelSorting";
import { applyScopedChannelSort, channelSortScope, deleteSortTemplate, loadChannelSortPreferences, saveChannelSortPreferences, scopedChannelSort } from "./channelSortPreferences";
import { useRouteSorting } from "./routeSorting";

import { SiteLink, useChannelSites, dashboardURL } from "./ChannelSite";
import { ChannelAccess } from "./ChannelAccess";
import { ChannelRemarkCell, ChannelRemarkEditor, ChannelRemarkToast, useChannelRemarks, type EditorTarget } from "./ChannelRemarks";
import { ChannelSettings } from "./ChannelSettings";
import { TrendDataTable, TrendViewSwitch, type TrendMode } from "./TrendView";
import { ChannelDetailTrends } from "./ChannelDetailTrends";
import { ChannelDetailChecks } from "./ChannelDetailChecks";
import { useObservationFingerprints } from "./visibleFingerprints";
import { FingerprintCell, FingerprintColumnHeader, fingerprintNote, observedFingerprints, useModelFingerprints } from "./ModelFingerprints";
import type { GroupRejection } from "./fingerprintRejections";
import type { ChannelTimeseriesProps } from "./channelTimeseries";
import type { ChannelCheck } from "./ChannelChecks";
import { channelName } from "./format";
import { channelBilling, channelObservationName, scopedChannelRate } from "./channelBilling";
import { useConsoleSources } from "./consoleSources";
import {
  defaultFilters,
  loadFilters,
  saveFilters,
  loadView,
  saveView,
} from "./preferences";
import type { Filters, View } from "./preferences";
import {
  balanceIsLow,
  balanceIsKnown,
  count,
  dateTime,
  ms,
  rate,
  rowId,
  providerId,
} from "./format";
import type {
  Catalog,
  Channel,
  Connection,
  Metrics,
} from "./types";
import { Empty, Spinner, Tip } from "./ui";
import { catalogMetrics, channelIdentity, ranges, staleHistorySources, usd } from "./analytics";
import { readMetrics } from "./metricsApi";
import { trafficBuckets } from "./trafficBuckets";
import {
  BalanceValue,
  WalletAmount,
  Status,
  ChannelMetricHeaders,
  ChannelMetricCells,
  ChannelFirstResponse,
} from "./ChannelMetrics";
import { observationColumns, observationPreset, type ChannelMetricLayout } from "./observationColumns";
import { TableColumns, useTableColumns } from "./TableColumns";
import { actualCostRange } from "./actualCost";
import { useScopedChannelSpendResult } from "./SubChannelSpend";
import { balanceSpend } from "./balanceSpend";
import { OverviewProfitTable } from "./OverviewProfitTable";
import { requestEstimate, requestRevenue } from "./ChannelProfit";
import { overviewProfitAmount, summarizeOverviewProfit, type OverviewProfitChannel } from "./overviewProfit";
import { useOverviewProfitSnapshot, type OverviewProfitSnapshot } from "./overviewProfitSnapshot";
import { useChannelAccountBalances, walletGroups, type SiteBalanceResult } from "./ChannelAccountBalances";
import { balanceSite, scheduleBalance } from "./balanceRequests";
import { balanceThresholdState, rankBalanceProviders } from "./balanceFilters";
import { useBalanceModelMetrics, balanceModelMetricID, BalanceModelMetricCells } from "./BalanceModelMetrics";
import { salePercent } from "./modelPrices";
import { ConsoleHeader, ConsoleLocator, ConsoleNavigation } from "./ConsoleChrome";
import { useCompactWorkbench, useWorkbenchTools, WorkbenchDisclosure, WorkbenchNotice, WorkbenchTabs } from "./Workbench";
import { PageBoundary } from "./PageBoundary";
import type { PriceDrafts } from "./PriceSettings";
import type { PriceDirectory } from "./priceScopes";
import { hasChannelScope, isRoutingWorkspace, readWorkspace, requestLocation, routingWorkspaceLocation, validLogWindow, workspaceHash } from "./workspaceLocation";
import { useTheme } from "./theme";
import { groupBindings, groupCatalogRows, observationGroupID, observationGroupLabels, observationGroupSource, routeGroupsOptions, scopedGroupChannels } from "./routeGroupData";
import { channelReadRecovery } from "./channelReadRecovery";
import { loadManagementModule } from "./workspaceModules";
import "./dashboard.css";
const SourceSettings = lazy(() => import("./SourceSettings").then(m => ({default:m.SourceSettings})));
const RouteGroupManagement = lazy(() => import("./RouteGroupManagement").then(m => ({default:m.RouteGroupManagement})));
const Sub2apiChecks = lazy(() => loadManagementModule().then(m => ({default:m.Sub2apiChecks})));
const RequestLogsPage = lazy(() => import("./RequestLogs").then(m => ({default:m.RequestLogsPage})));
const PriceSettings = lazy(() => import("./PriceWorkspace").then(m => ({default:m.PriceWorkspace})));
const Automation = lazy(() => import("./Automation").then(m => ({default:m.Automation})));
const BalanceWalletDialog = lazy(() => import("./BalanceWalletDialog"));
const BalanceRecoveryDialog = lazy(() => import("./BalanceRecoveryDialog").then(module => ({ default: module.BalanceRecoveryDialog })));


function Overview({
  metrics,
  rows,
  live,
  liveError,
  livePending,
  catalogReady,
  historyError,
  profit,
  profitSnapshot,
  profitRefreshing,
  profitRetained,
  showProfitSources,
  onLogs,
  onChannel,
  onProfitChannel,
}: {
  metrics?: Metrics;
  rows: Channel[];
  live: Map<string, number>;
  liveError: boolean;
  livePending: boolean;
  catalogReady: boolean;
  historyError?: string;
  profit?: ReturnType<typeof summarizeOverviewProfit>;
  profitSnapshot?: OverviewProfitSnapshot;
  profitRefreshing: boolean;
  profitRetained: boolean;
  showProfitSources: boolean;
  onLogs: (model?: string, failed?: boolean) => void;
  onChannel: (row: Channel) => void;
  onProfitChannel: (row: OverviewProfitChannel) => void;
}) {
  const total = metrics?.total;
  const models = (metrics?.models || []).filter((item): item is {
    model: string; estimated_cost_usd?: number; input_tokens?: number; output_tokens?: number;
  } => typeof item.model === "string" && !!item.model);
  const listed = new Set(rows.map(rowId));
  const knownLive = [...live].filter(([id]) => listed.has(id));
  const liveComplete = !liveError && !livePending && catalogReady &&
    knownLive.length === listed.size && live.size === listed.size;
  const currentConcurrency = liveComplete ? knownLive.reduce((sum, [, value]) => sum + value, 0) : null;
  const number = (value: unknown) =>
    typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : null;
  const countKnown = (value: unknown) => { const n = number(value); return n == null ? "—" : count(n); };
  const tokenCount = (values: {input_tokens?: unknown;output_tokens?: unknown} | undefined) => {
    const input = number(values?.input_tokens), output = number(values?.output_tokens);
    if (input == null && output == null) return "—";
    return count((input ?? 0) + (output ?? 0));
  };
  const tokenLabel = (values: Parameters<typeof tokenCount>[0]) => {
    const input = number(values?.input_tokens), output = number(values?.output_tokens);
    return input == null && output == null ? "暂无 token 数据" : input == null ? "仅输出 token" : output == null ? "仅输入 token" : "输入与输出 token";
  };
  const money = (value: unknown) => number(value) == null ? "—" : `$${Number(value).toFixed(4)}`;
  const cacheRate =
    number(total?.cache_rate) ??
    (number(total?.input_tokens) && number(total?.cache_read_tokens) != null
      ? total!.cache_read_tokens / total!.input_tokens
      : null);
  const priorityRows = [...rows].sort((a,b) =>
    Number(a.eligible) - Number(b.eligible) ||
    (live.get(rowId(b)) ?? -1) - (live.get(rowId(a)) ?? -1) ||
    (b.stats?.failed || 0) - (a.stats?.failed || 0));
  const offers = new Map<string, Channel>();
  for (const row of metrics?.data || []) {
    if (row.stats?.requests === 0) continue;
    const cost = requestEstimate(row.stats);
    if (cost == null) continue;
    const existing = offers.get(row.model);
    if (!existing || cost > (existing.stats.estimated_cost_usd ?? -1)) offers.set(row.model, row);
  }
  const knownModelCost = models.reduce((sum, item) => sum + (number(item.estimated_cost_usd) ?? 0), 0);
  const rankedModels = [...models].sort((a, b) =>
    (number(b.estimated_cost_usd) ?? -1) - (number(a.estimated_cost_usd) ?? -1) || a.model.localeCompare(b.model));
  const [showAllModels, setShowAllModels] = useState(false);
  const [showAllChannels, setShowAllChannels] = useState(false);
  const previewCount = 8;
  const profitCoverage = profit?.omitted ? ` · ${profit.counted}/${profit.counted + profit.omitted} 渠道` : "";
  const liveProfitBasis = !profit
    ? undefined
    : (profit.failed ? "读取不完整"
      : profit.pending ? "账单核对中"
      : profit.provisional ? "暂计参考"
      : profit.omitted ? "部分渠道小计"
      : "经营参考") + profitCoverage;
  const profitBasis = profitRetained
    ? `${profit?.omitted ? "上次小计" : profit?.provisional ? "上次暂计" : "上次结果"} · ${profitRefreshing ? "核对中" : "未能更新"}`
    : liveProfitBasis;
  const profitDetail = profitSnapshot
    ? [profitBasis, profitRetained && liveProfitBasis, `统计截至 ${dateTime(profitSnapshot.to)}`,
      `核对于 ${dateTime(profitSnapshot.checkedAt / 1_000)}`].filter(Boolean).join(" · ")
    : profitBasis;
  const emptyProfit = profit?.failed ? "账单读取不完整，暂无可排名结果。"
    : profit?.pending ? "正在核对账单…"
    : profit?.omitted || profit?.provisional ? "当前可计算的数据中没有该类渠道与模型。" : undefined;
  return (
    <section className="overview-content">
      <section className="overview-grid" data-profit={profit ? "" : undefined} aria-label="概览指标">
      <MetricCard
        label="请求数量"
        value={countKnown(total?.requests)}
      />
      <MetricCard
        label="渠道尝试"
        value={countKnown(total?.attempts)}
        help="包含重试。"
      />
      <MetricCard
        label="Token 数量"
        value={tokenCount(total)}
        help={tokenLabel(total)}
      />
      <MetricCard
        label="估算消费"
        value={money(total?.estimated_cost_usd)}
        help="按当前模型价格估算。"
      />
      {profit && <MetricCard
        label="利润总额"
        value={profit.amount == null ? "—" : overviewProfitAmount(profit.amount)}
        note={profitBasis}
        noteDetail={profitDetail}
        help={`每笔最终请求只估算一次收入，再扣除已核对的上游消费，含重试费用。自用和赠送额度也会按售卖比例估算收入。未定价或消费无法核对的渠道不计入总额，缺失账单不按零处理；榜单按渠道与模型分别核对。${profit.omitted ? "所示金额仅为可计算渠道的小计。" : ""}${profit.provisional ? "含历史暂计数据，可能调整。" : ""}${profitDetail ? `${profitDetail}。` : ""}仅供经营参考，不用于结算。`}
      />}
      <MetricCard
        label="渠道总并发"
        value={currentConcurrency == null ? "—" : count(currentConcurrency)}
        help={liveError ? "实时并发读取失败" : livePending ? "正在读取实时并发" : liveComplete ? "所列渠道的实时尝试，包含所有 API Key。" : `覆盖不完整 · 已知 ${knownLive.length} 项`}
      />
      <MetricCard
        label="缓存率"
        value={rate(cacheRate)}
        help="缓存读取 / 输入 token"
      />
      </section>
      <div className="overview-panels">
        <section className="overview-panel" aria-label="模型消费">
          <header className="overview-panel-header">
            <h3>模型消费</h3>
            <WorkbenchDisclosure label="日志">
              <button className="button small ghost" onClick={() => onLogs()}>请求日志</button>
              <button className="button small ghost" onClick={() => onLogs(undefined, true)}>失败请求</button>
            </WorkbenchDisclosure>
          </header>
          {rankedModels.length ? <table className="overview-table overview-models">
            <thead><tr><th scope="col">模型</th><th scope="col">Token</th><th scope="col">估算消费</th><th scope="col" title="占已估价消费的比例">占比</th></tr></thead>
            <tbody>{(showAllModels ? rankedModels : rankedModels.slice(0, previewCount)).map(item => {
              const top = offers.get(item.model);
              const cost = number(item.estimated_cost_usd);
              const share = knownModelCost > 0 && cost != null ? cost / knownModelCost : null;
              return <tr key={item.model}>
                <th scope="row"><button className="overview-link" title={top ? `${item.model} · 消费最高渠道：${channelName(top)}` : item.model} onClick={() => onLogs(item.model)}>{item.model}</button></th>
                <td title={tokenLabel(item)}>{tokenCount(item)}</td>
                <td>{money(cost)}</td>
                <td><span className="overview-share">{share == null ? "—" : rate(share)}
                  {share != null && <span className="overview-share-track" aria-hidden="true"><span style={{width:`${Math.min(share, 1) * 100}%`}} /></span>}
                </span></td>
              </tr>;
            })}</tbody>
          </table> : <p className="overview-empty">{historyError ? "模型消费暂不可用" : "暂无消费记录"}</p>}
          {rankedModels.length > previewCount && <button type="button" className="button small ghost overview-more"
            aria-expanded={showAllModels} onClick={() => setShowAllModels(value => !value)}>
            {showAllModels ? "收起" : `查看全部 ${rankedModels.length} 个模型`}
          </button>}
        </section>
        <section className="overview-panel" aria-label="当前渠道">
          <header className="overview-panel-header"><h3>当前渠道</h3></header>
          {priorityRows.length ? <table className="overview-table overview-channels">
            <thead><tr><th scope="col">渠道</th><th scope="col">状态</th><th scope="col">并发</th></tr></thead>
            <tbody>{priorityRows.slice(0, showAllChannels ? 12 : previewCount).map(row => (
              <tr key={rowId(row)}>
                <th scope="row"><button className="overview-link" title={[channelName(row), row.source_name, row.model].filter(Boolean).join(" · ")}
                  onClick={() => onChannel(row)}>{channelName(row)}</button></th>
                <td><Status row={row} /></td><td>{countKnown(live.get(rowId(row)))}</td>
              </tr>
            ))}</tbody>
          </table> : <p className="overview-empty">暂无渠道</p>}
          {priorityRows.length > previewCount && <button type="button" className="button small ghost overview-more"
            aria-expanded={showAllChannels} onClick={() => setShowAllChannels(value => !value)}>
            {showAllChannels ? "收起" : `查看更多 · ${Math.min(priorityRows.length, 12)}`}
          </button>}
        </section>
      </div>
      {profit && <div className="overview-panels overview-profit-panels">
        <OverviewProfitTable title="盈利渠道 TOP 8" entries={profit.gains}
          empty={emptyProfit ?? "当前筛选范围内没有盈利的渠道与模型。"}
          showSource={showProfitSources} onChannel={onProfitChannel} />
        <OverviewProfitTable title="亏损渠道 TOP 8" entries={profit.losses}
          empty={emptyProfit ?? "当前筛选范围内没有亏损的渠道与模型。"}
          showSource={showProfitSources} onChannel={onProfitChannel} />
      </div>}
    </section>
  );
}


const reveal = {
  initial: { opacity: 0, y: 12 },
  animate: { opacity: 1, y: 0 },
  transition: { duration: 0.32 },
};

function MetricCard({
  label,
  value,
  help,
  note,
  noteDetail,
}: {
  label: string;
  help?: ReactNode;
  value: string;
  note?: string;
  noteDetail?: string;
}) {
  return (
    <div className="metric-card" data-note={note ? "" : undefined}>
      <div className="metric-card-label">
        {label}
        {help ? <Tip text={help}><span className="overview-metric-info" aria-label={`${label}说明`}><CircleHelp /></span></Tip> : null}
      </div>
      <div className="metric-card-number" title={value}>{value}</div>
      {note && <p className="overview-profit-basis" title={noteDetail || note}>{note}</p>}
    </div>
  );
}

function Trend({
  connection,
  keyId,
  window,
  model,
  refresh,
  endpoint,
  stream,
}: {
  connection: Connection;
  keyId: string;
  window: string;
  model: string;
  refresh: number;
  endpoint: string;
  stream: string;
}) {
  const series = useQuery({
    queryKey: [
      "trend",
      connection.session,
      keyId,
      window,
      model,
      refresh,
      endpoint,
      stream,
    ],
    queryFn: async ({ signal }) => {
      const analytic = await readMetrics(
        connection,
        "/v1/channel-metrics/timeseries?" +
          channelParams(keyId, window, model, endpoint, stream),
        signal,
        endpoint,
        stream,
      );
      return analytic;
    },
    refetchInterval: initializationRetryInterval,
  });
  const {points, seconds} = useMemo(() => trafficBuckets(series.data?.data || [], series.data?.bucket_seconds || 60), [series.data]);
  const max = Math.max(1, ...points.map(p => p.success + p.failed));
  const [active, setActive] = useState(0), chartHint = useId();
  const [mode, setMode] = useState<TrendMode>("chart");
  const step = seconds % 60 === 0 ? `${seconds / 60} 分钟` : `${seconds} 秒`;
  const current = Math.min(active,points.length - 1);
  const pointText = (p: typeof points[number]) =>
    p.samples ? `${dateTime(p.at)} · 成功 ${p.success} / 失败 ${p.failed} · 源区间峰值 ${p.peak}${p.covered ? "" : " · 覆盖不完整"}` : `${dateTime(p.at)} · 未采集`;
  return (
    <motion.section id="channel-trend" {...reveal} className="trend-panel">
      <div className="panel-heading trend-panel-heading">
        <div>
          <h3>渠道尝试趋势</h3>
          <p className="muted">每 {step} · 重试分别计数</p>
        </div>
        {!series.isPending && !series.isError && points.length > 0 && <TrendViewSwitch value={mode} onChange={setMode} />}
      </div>
      {series.isPending || series.error instanceof AnalyticsInitializingError ? (
        <DetailLoading kind="chart" label="请求趋势" />
      ) : series.isError ? (
        <div className="inline-error">
          趋势暂时不可用。
          <button onClick={() => void series.refetch()}>重试</button>
        </div>
      ) : !points.length ? (
        <p className="muted">当前窗口暂无趋势数据。</p>
      ) : mode === "table" ? (
        <TrendDataTable label="渠道尝试分时数据" columns={["时间", "成功", "失败", "源区间峰值", "覆盖"]}>
          {points.map(p => <tr key={p.at}>
            <th scope="row">{dateTime(p.at)}</th>
            <td>{p.samples ? count(p.success) : "—"}</td>
            <td>{p.samples ? count(p.failed) : "—"}</td>
            <td>{p.samples ? count(p.peak) : "—"}</td>
            <td>{!p.samples ? <span className="muted">未采集</span> : p.covered ? "完整" : <span className="trend-partial">覆盖不完整</span>}</td>
          </tr>)}
        </TrendDataTable>
      ) : (
        <>
          <div className="chart-legend">
            <span>
              <i className="legend-dot success" />
              成功
            </span>
            <span>
              <i className="legend-dot failure" />
              失败
            </span>
          </div>
          <div className="chart-area">
            <div className="chart-axis">
              <span>{max}</span>
              <span>{Math.round(max / 2)}</span>
              <span>0</span>
            </div>
            <div className="bar-chart" role="group" aria-label="渠道尝试趋势，方向键浏览各时间区间" aria-describedby={chartHint} tabIndex={0} onKeyDown={event => {
              if (!["ArrowLeft","ArrowRight","Home","End"].includes(event.key)) return;
              event.preventDefault();
              setActive(event.key === "Home" ? 0 : event.key === "End" ? points.length-1 :
                Math.min(points.length - 1, Math.max(0, current + (event.key === "ArrowLeft" ? -1 : 1))));
            }}>
              {points.map((p,i) => (
                <Tip
                  key={p.at}
                  keyboard={false}
                  text={pointText(p)}
                >
                  <span
                    className={`chart-column ${!p.covered ? "partial" : ""} ${i === current ? "current" : ""}`}
                    onPointerDown={() => setActive(i)}
                    style={{ height: "100%" }}
                  >
                    {!!p.samples && (p.success > 0 || p.failed > 0) && <span
                      className="chart-stack"
                      style={{
                        height: `${Math.max(1, ((p.success + p.failed) / max) * 100)}%`,
                      }}
                    >
                      <span className="bar-failed" style={{ flex: p.failed }} />
                      <span
                        className="bar-success"
                        style={{ flex: p.success }}
                      />
                    </span>}
                  </span>
                </Tip>
              ))}
            </div>
          </div>
          <p id={chartHint} className="chart-inspection" aria-live="polite">{points[current] && pointText(points[current])}</p>
          <div className="chart-times">
            <span>{dateTime(points[0]?.at)}</span>
            <span>所选 key / 模型范围 · 重试分别计数</span>
            <span>{dateTime(points.at(-1)?.at)}</span>
          </div>
        </>
      )}
    </motion.section>
  );
}

function Detail({
  row,
  onClose,
  onLogs,
  balance,
  imports,
  catalog,
  site,
  check,
  astra,
  trend,
  session,
  upstreamGroup,
}: {
  session: string;
  site?: string;
  check?: ChannelCheck;
  astra?: AstraQuality;
  trend: Omit<ChannelTimeseriesProps, "row">;
  row: Channel | null;
  onClose: () => void;
  onLogs: (row: Channel) => void;
  balance?: SiteBalanceResult;
  imports?: SubImportsQuery;
  catalog: Channel[];
  upstreamGroup?: GroupRejection;
}) {
  if (!row) return null;
  const hasControls = !!row.source_id && trend.connection.account;
  return (
    <DetailDrawer key={rowId(row)} title={<SiteLink base={site} provider={row.provider}>{channelObservationName(row)}</SiteLink>}
      context={[row.source_name || row.source_id, row.upstream_model && row.upstream_model !== row.model ? `${row.upstream_model} → ${row.model}` : row.model].filter(Boolean).join(" · ")}
      close={onClose} closeLabel="关闭详情"
      actions={<><Status row={row} upstreamGroup={upstreamGroup} /><button type="button" className="button small" onClick={() => onLogs(row)}>查看相关日志</button></>}
      pages={[
        { id: "overview", label: "概览", content: <>
              <div className="detail-section">
                <h3>时延分布</h3>
                <dl className="detail-stats">
                  <div><dt>请求前等待 p50</dt><dd>{ms(row.stats?.request_to_dispatch?.p50_ms)}</dd></div>
                  <div><dt>首字延迟 p50（成功尝试）</dt>
                    <dd><ChannelFirstResponse stats={row.stats} /></dd></div>
                  <div>
                    <dt>请求前等待 p95</dt>
                    <dd>{ms(row.stats?.request_to_dispatch?.p95_ms)}</dd>
                  </div>
                  <div>
                    <dt>最近一次请求前等待</dt>
                    <dd>{ms(row.stats?.request_to_dispatch?.last_ms)}</dd>
                  </div>
                  <div>
                    <dt>已发起计时样本</dt>
                    <dd>
                      {count(row.stats?.request_to_dispatch?.sample_count || 0)}
                    </dd>
                  </div>
                  <div>
                    <dt>最近成功</dt>
                    <dd>{dateTime(row.stats?.last_success_at)}</dd>
                  </div>
                  <div>
                    <dt>首字延迟 p95</dt>
                    <dd>{ms(channelLatency(row.stats)?.p95_ms)}</dd>
                  </div>
                  <div>
                    <dt>最近一次首字延迟</dt>
                    <dd>{ms(channelLatency(row.stats)?.last_ms)}</dd>
                  </div>
                </dl>
              </div>
              <div className="detail-section">
                <h3>尝试结果</h3>
                <div className="result-grid">
                  <div>
                    <strong>{count(row.stats?.success || 0)}</strong>
                    <span>成功</span>
                  </div>
                  <div>
                    <strong>{count(row.stats?.failed || 0)}</strong>
                    <span>失败</span>
                  </div>
                  <div>
                    <strong>{rate(row.stats?.success_rate)}</strong>
                    <Tip text={<FailureCounts channels={[row]} summary />}><span>成功率 <CircleHelp size={12} /></span></Tip>
                  </div>
                </div>
              </div>
              <div className="detail-section">
                <h3 title="同一站点账号下的渠道共享余额；负余额不会自动停用渠道。">站点余额</h3>
                <BalanceValue balance={balance?.data} loading={imports?.isPending} bindingUnavailable={imports?.isLoadingError} detail />
              </div>
              <div className="detail-section">
                <h3>被动检测</h3>
                <PassiveDetails channels={[row]} />
              </div>
              <ChannelDetailTrends key={`${providerId(row)}:${row.model}:trends`} row={row} {...trend} />
        </> },
        ...(imports ? [{ id: "models", label: "模型", content: <ChannelModels key={`models:${providerId(row)}`} row={row} imports={imports} catalog={catalog} keyId={trend.keyId} session={session} /> }] : []),
        ...(hasControls ? [{ id: "checks", label: "检测", content:
          <ChannelDetailChecks key={`${providerId(row)}:${row.model}:checks`} row={row} owner={session} quality={check} astra={astra} />
        }, { id: "settings", label: "设置", content: <section className="detail-section" aria-label="渠道设置与访问">
                <div className="detail-channel-actions"><h3>设置与访问</h3><ChannelSettings row={row}/></div>
                <ChannelAccess key={`access:${providerId(row)}`} row={row} imports={imports} onRemoved={onClose} />
        </section> }] : []),
      ]} />
  );
}

function Guide({ open, onClose }: { open: boolean; onClose: () => void }) {
  return (
    <Dialog.Root
      open={open}
      onOpenChange={(v) => {
        if (!v) onClose();
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay" />
        <Dialog.Content className="guide-dialog">
          <Dialog.Close
            className="icon-button detail-close"
            aria-label="关闭指标说明"
          >
            <X size={20} />
          </Dialog.Close>
          <Dialog.Title>指标定义</Dialog.Title>
          <Dialog.Description className="sr-only">渠道指标的统计范围与口径</Dialog.Description>
          <div className="guide-items">
            {[
              [
                "请求前等待",
                "从收到请求到发起本次渠道尝试，含排队和前序重试。",
              ],
              [
                "首字延迟",
                "本次渠道请求开始到首个响应事件；详情区分响应创建与首个正文。各阶段的分位数不可相加。",
              ],
              [
                "余额不足",
                "已核验且所有关联站点账号的余额均 ≤ 0。未核验不等于正常。",
              ],
              [
                "费用与利润参考",
                "估算只用已确认价格；暂计账单只含已匹配记录。利润参考不作币种换算，不用于对账。",
              ],
              [
                "请求与尝试",
                "请求按最终结果计一次；一次请求可以有多次渠道尝试。历史指标受筛选影响，路由状态、并发和余额按渠道整体展示。",
              ],
            ].map(([title, text]) => (
              <section key={title}>
                <h3>{title}</h3>
                <p>{text}</p>
              </section>
            ))}
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

export default function Dashboard({
  connection: baseConnection,
  disconnect,
  changeConnection,
}: {
  connection: Connection;
  disconnect: (reason?: string) => void;
  changeConnection: () => void;
}) {
  const [managementPosition, setManagementPosition] = useState<ManagementPagePosition>();
  const [priceDrafts, setPriceDrafts] = useState<PriceDrafts>(() => new Map());
  const [savingPrices, setSavingPrices] = useState(() => new Set<string>());
  useEffect(() => {
    if (!priceDrafts.size) return;
    const warn = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = ""; };
    globalThis.addEventListener("beforeunload", warn);
    return () => globalThis.removeEventListener("beforeunload", warn);
  }, [priceDrafts.size]);
  const preferenceScope = baseConnection.account
    ? JSON.stringify([baseConnection.base, baseConnection.session])
    : baseConnection.base;
  const [incoming] = useState(() => {
    const owner = history.state?.workspaceOwner;
    return readWorkspace(!owner || owner === preferenceScope ? location.hash : "", !!baseConnection.account);
  });
  const initialFilters = (scope: "channels" | "routing" | "balances" | "overview") => {
    const saved = loadFilters(preferenceScope, scope);
    return incoming.view === scope && incoming.filters
      ? {...incoming.filters, search: !incoming.filters.provider && history.state?.workspaceOwner === preferenceScope ? saved.search : ""}
      : saved;
  };
  const [pageFilters, setPageFilters] = useState(() => ({
    channels: initialFilters("channels"),
    routing: initialFilters("routing"),
    balances: initialFilters("balances"),
    overview: initialFilters("overview"),
  }));
  const [view, setView] = useState<View>(() =>
    incoming.view || loadView(baseConnection.base, !!baseConnection.account),
  );
  const [groupScope, setGroupScope] = useState({source:incoming.view === "route-groups" ? incoming.routingSource : "",key:incoming.groupKey,model:"",search:""});
  const [keysSource, setKeysSource] = useState(incoming.view === "api-keys" ? incoming.routingSource : "");
  const sortStorageScope = baseConnection.account ? JSON.stringify([baseConnection.base, baseConnection.session]) : baseConnection.base;
  const [sortPreferences, setSortPreferences] = useState(() => loadChannelSortPreferences(sortStorageScope, pageFilters.channels));
  const routeView = view === "routing";
  const channelView = view === "channels" || routeView;
  const channelScope = channelSortScope(pageFilters[routeView ? "routing" : "channels"]);
  const channelSort = scopedChannelSort(sortPreferences, channelScope);
  const routingSort = useRouteSorting(sortStorageScope);
  const [sortPreview, setSortPreview] = useState<{ scope: string; rows: Channel[] } | null>(null);
  const [sortPreviewActions, setSortPreviewActions] = useState<HTMLDivElement | null>(null);
  const filterScope = view === "balances" || view === "overview" || routeView ? view : "channels";
  const needsChannelData = channelView || view === "balances" || view === "overview" || view === "automations";
  const filters = pageFilters[filterScope];
  const observingAccountChannels = view === "channels" && !!baseConnection.account;
  const observationReads = observingAccountChannels ? channelReadRecovery : {};
  const sourceQuery = useConsoleSources(baseConnection.session, !!baseConnection.account, view === "sources", observingAccountChannels);
  useEffect(() => {
    if (baseConnection.account && view === "sources") void sourceQuery.refetch();
  }, [baseConnection.account, view, sourceQuery.refetch]);
  const sourceList = sourceQuery.data?.data || [];
  const noSources = !!baseConnection.account && sourceQuery.isSuccess && sourceList.length === 0;
  const selectedSourceId = filters.sourceId;
  const observationGroup = observingAccountChannels ? filters.routeGroup : "";
  const groupSources = observingAccountChannels
    ? sourceList.filter(source => !selectedSourceId || source.id === selectedSourceId) : [];
  const groupSourceID = observationGroupSource(observationGroup);
  const groupDirectories = useQueries({queries:groupSources.map(source => ({
    ...routeGroupsOptions(source.id),
    ...(source.id === groupSourceID ? channelReadRecovery : {}),
    staleTime:20_000,
  }))});
  const scopeDirectory = groupDirectories[groupSources.findIndex(source => source.id === groupSourceID)];
  const groupedSources = groupSources.flatMap((source, index) => {
    const directory = groupDirectories[index].data;
    return directory ? [{source,directory,groups:[...directory.groups].sort((a,b) => a.model.localeCompare(b.model) || a.name.localeCompare(b.name))}] : [];
  });
  const groupChoices = groupedSources.map(({source,directory,groups}) => ({source,directory,
    options:groups.map(group => ({source,directory,group,id:observationGroupID(source.id,group.id)})),
  }));
  const observationOptionsForKey = (keyId: string) => !keyId ? groupChoices : groupChoices.map(({source,directory,options}) => {
    const key = directory.keys.find(key => `${source.id}::${key.id}` === keyId || (selectedSourceId === source.id && key.id === keyId));
    return {source,directory,options: key ? options.filter(({group}) => Object.values(key.models).includes(group.id)) : []};
  });
  const visibleGroupChoices = observationOptionsForKey(filters.keyId);
  const selectedGroup = observationGroup ? visibleGroupChoices.flatMap(({options}) => options).find(item => item.id === observationGroup) : undefined;
  const groupFilterEnabled = !!observationGroup || groupedSources.length > 0;
  const groupScopePending = !!observationGroup && !selectedGroup && (sourceQuery.isPending || !!scopeDirectory?.isPending);
  const groupReadFailed = !!observationGroup && ((sourceQuery.isError && !sourceQuery.data) || !!scopeDirectory?.isError);
  const groupWritable = !!selectedGroup?.directory.writable && !!scopeDirectory?.isSuccess;
  const groupOrder = useRouteGroupOrder(selectedGroup, groupWritable);
  const selectedConnectionSource = selectedGroup?.source.id || selectedSourceId;
  const connection = useMemo(
    () => ({
      ...baseConnection,
      sourceId: selectedConnectionSource || undefined,
      session: baseConnection.account
        ? baseConnection.session + ":" + (selectedConnectionSource || "all")
        : baseConnection.session,
    }),
    [baseConnection, selectedConnectionSource],
  );
  // The group narrows the data source, not the Key selector. Keep the selector
  // scoped to the explicit source so users can switch to a Key on another source.
  const keyDirectorySource = observingAccountChannels ? selectedSourceId : selectedConnectionSource;
  const keysConnection = useMemo(() => ({
    ...baseConnection,
    sourceId: keyDirectorySource || undefined,
    session: baseConnection.account ? baseConnection.session + ":" + (keyDirectorySource || "all") : baseConnection.session,
  }),[baseConnection,keyDirectorySource]);
  const {
    keyId,
    model: savedModel,
    provider,
    window,
    balanceFilter,
    balanceTopN,
    balanceThreshold,
    statusFilter,
    failureReason, passiveFilter,
    search,
    endpoint,
    stream,
  } = filters;
  const model = selectedGroup?.group.model || savedModel;
  const [page, setPage] = useState(0),
    [editingRoutes, setEditingRoutes] = useState<"channels" | "routing" | null>(null);
  const [filterTab, setFilterTab] = useState("conditions");
  const adjustingLegacy = channelView && editingRoutes === view && !observationGroup;
  const adjustingChannels = adjustingLegacy || !!groupOrder.active;
  const canEditRoutes = channelView && !!baseConnection.account && !observationGroup;
  const bindings = selectedGroup ? groupBindings(selectedGroup.directory.keys,selectedGroup.group) : [];
  const sharedScope = bindings.some(([,name]) => name !== model) ? JSON.stringify(bindings) : undefined;
  const publicNames = bindings.filter(([id]) => !keyId || keyId === id || keyId === `${selectedConnectionSource}::${id}`).map(([,name]) => name);
  const boundSortOwners = !sharedScope && selectedGroup ? selectedGroup.directory.keys.filter(key => key.models[model] === selectedGroup.group.id) : [];
  const boundSortKey = groupWritable && selectedGroup && !selectedGroup.group.legacy_key_id &&
    boundSortOwners.length === 1 && boundSortOwners[0].enabled && !boundSortOwners[0].disabled_models?.includes(selectedGroup.group.model)
    ? `${selectedGroup.source.id}::${boundSortOwners[0].id}` : "";
  const canApplySort = canEditRoutes || !!boundSortKey;
  const previewingSort = channelView && sortPreview?.scope === channelScope;
  const routeHelpId = useId();
  useEffect(() => setSortPreview(null), [channelScope, view]);
  useEffect(() => setFilterTab("conditions"), [view]);
  const sortRules = channelSort.rules;
  const [sortNeedsRates, setSortNeedsRates] = useState(false);
  useEffect(() => {
    saveView(baseConnection.base, view);
  }, [baseConnection.base, view]);
  useEffect(() => {
    for (const scope of ["channels", "routing", "balances", "overview"] as const)
      saveFilters(preferenceScope, pageFilters[scope], scope);
  }, [preferenceScope, pageFilters]);
  useEffect(() => saveChannelSortPreferences(sortStorageScope, sortPreferences), [sortStorageScope, sortPreferences]);
  const activeFilters = (Object.keys(defaultFilters) as (keyof Filters)[]).filter(
    (key) =>
      ((view === "channels" && key === "provider") ||
        (channelView && ["keyId", "sourceId", "model", "routeGroup", "window", "search", "balanceFilter", "statusFilter", "failureReason", "passiveFilter", "endpoint", "stream", "sort", "sortRules"].includes(key)) ||
        (view === "balances" && ["keyId", "sourceId", "model", "window", "search", "balanceTopN", "balanceThreshold"].includes(key))) &&
      !["sort", "sortRules", "window"].includes(key) && filters[key] !== defaultFilters[key],
  );
  const hasFilters = activeFilters.length > 0 || window !== defaultFilters.window;
  const [detailId, setDetailId] = useState<string | null>(incoming.detail),
    [showTrend, setShowTrend] = useState(false),
    [guide, setGuide] = useState(false),
    [menu, setMenu] = useState(false),
    [refresh, setRefresh] = useState(0);
  const [remarkEditor, setRemarkEditor] = useState<EditorTarget | null>(null);
  const [remarkSaved, setRemarkSaved] = useState<number>();

  const [auto, setAuto] = useState(false);
  const [columnView, setColumnView] = useState<ChannelMetricLayout>("run");
  const [customColumns, setCustomColumns] = useTableColumns("uni-console:channel-columns:v2", observationColumns,
    { key: "uni-console:channel-columns:v1", prepend: ["multiplier"] });
  const compactViewport = useCompactWorkbench();
  const compactObservation = compactViewport && !customColumns && columnView === "run";
  const columnChoices = baseConnection.account ? observationColumns : observationColumns.filter(({ id }) => id !== "remark" && id !== "quality" && id !== "fingerprint" && !isCapabilityCheck(id));
  const visibleColumns = customColumns ? customColumns.filter(id => columnChoices.some(choice => choice.id === id)) : observationPreset(columnView, compactObservation, !!baseConnection.account);
  const observationLayout = customColumns ? "custom" : columnView;
  const showBalanceColumn = visibleColumns.includes("balance");
  const showSpendColumn = sortNeedsRates || visibleColumns.includes("actual") || visibleColumns.includes("profit") || visibleColumns.includes("multiplier") || sortRules.some(rule => rule.field === "multiplier");
  const qualityColumns = visibleColumns.includes("quality") || visibleColumns.includes("fingerprint");
  const { observeHeading, level: toolsLevel } = useWorkbenchTools();
  const inlineModel = !groupFilterEnabled && !routeView && toolsLevel >= 1;
  const inlineKey = !routeView && toolsLevel >= 2;
  const inlineGroup = groupFilterEnabled && toolsLevel >= 1;
  const inlineRoute = (canEditRoutes || groupFilterEnabled) && toolsLevel >= (routeView ? 1 : 3);
  const [balanceView, setBalanceView] = useState("channels");
  const [balanceDetails, setBalanceDetails] = useState(false);
  const [locatedChannel, setLocatedChannel] = useState<Channel | null>(null);
  const [locator, setLocator] = useState(false);
  const locatorOpener = useRef<HTMLElement | null>(null);
  const detailOpener = useRef<HTMLElement | null>(null);
  const emptyChannels = useMemo<Channel[]>(() => [], []);
  const locatorCatalog = useQuery({
    queryKey: ["locator-catalog", baseConnection.session, baseConnection.base],
    queryFn: ({ signal }) => request<Catalog>(baseConnection, "/v1/model-channels?" + channelParams("", "15m", "", "all", "all"), signal),
    enabled: locator && !noSources,
  });
  function openLocator() {
    locatorOpener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setLocator(true);
  }
  useEffect(() => {
    const shortcut = (event: KeyboardEvent) => {
      if (event.isComposing || event.altKey || !(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== "k" || document.querySelector('[role="dialog"]')) return;
      event.preventDefault();
      openLocator();
    };
    globalThis.addEventListener("keydown", shortcut);
    return () => globalThis.removeEventListener("keydown", shortcut);
  }, []);
  const [walletDialog,setWalletDialog] = useState<string|null>(incoming.recharge);
  const [walletRecovery, setWalletRecovery] = useState<{ id: string; requiresBrowser: boolean } | null>(null);
  const [theme, setTheme] = useTheme();
  const deferredSearch = useDeferredValue(search);
  const keys = useQuery({
    enabled: needsChannelData || (!baseConnection.account && view === "prices"),
    queryKey: ["keys", keysConnection.session],
    queryFn: ({ signal }) => readKeys(keysConnection, signal),
    ...observationReads,
  });
  useEffect(() => {
    if (
      keys.error instanceof ApiError &&
      [401, 403].includes(keys.error.status)
    )
      disconnect(keys.error.message);
  }, [keys.error, disconnect]);
  const pendingKeyName = groupScopePending ? "正在读取名称…" : groupReadFailed ? "所选 Key · 名称未读取" : "";
  const observationKeys = new Map((keys.data?.data || []).map(key => [key.key_id,{
    source: key.source_name || "", name: pendingKeyName && (key.key_id === keyId || key.key_id === `${selectedSourceId}::${keyId}`)
      ? pendingKeyName : `Key ${key.position}`, prefix: key.prefix, enabled: true,
  }]));
  for (const {source,directory} of groupChoices) for (const key of directory.keys) {
    observationKeys.set(`${source.id}::${key.id}`,{source:source.name,name:key.name,prefix:key.prefix,enabled:key.enabled});
  }
  const keyAvailable = (id: string) => observationKeys.has(id) ||
    (!!selectedSourceId && !id.includes("::") && observationKeys.has(`${selectedSourceId}::${id}`));
  const keyDirectoryPending = keys.isPending || groupDirectories.some(query => query.isPending);
  const keyRemoved =
    !!keyId &&
    (observingAccountChannels ? !keyAvailable(keyId) && !keyDirectoryPending && !!(keys.data || groupedSources.length)
      : !!keys.data && !keys.data.data.some((item) => item.key_id === keyId));
  const keysLoaded = !!keys.data;
  const invalidGroupScope = !!observationGroup && !selectedGroup;
  const sourceRemoved = !!selectedSourceId && !!sourceQuery.data && !sourceList.some(source => source.id === selectedSourceId);
  const verifiedScope = sourceQuery.isSuccess && !noSources && !sourceRemoved && keys.isSuccess &&
    (!keyId || keyAvailable(keyId)) && (!observationGroup || (!!selectedGroup && !!scopeDirectory?.isSuccess));
  // A live all-source read is authorized independently by the server. Never
  // widen a selected scope or use an unverified directory to restore storage.
  const scopeReady = !observingAccountChannels || (!selectedSourceId && !observationGroup && !keyId) || !!verifiedScope;
  const effectiveWindow = window;
  const effectiveEndpoint = view === "balances" ? "all" : endpoint;
  const effectiveStream = view === "balances" ? "all" : stream;
  const keyRequestStats = useKeyRequestStats(connection, {
    range: effectiveWindow, model, endpoint: effectiveEndpoint, stream: effectiveStream, groupBindings: sharedScope,
  }, (channelView || view === "balances") && !invalidGroupScope && (baseConnection.account || keysLoaded), auto);
  const params = channelParams(
    keyId,
    effectiveWindow,
    "",
    effectiveEndpoint,
    effectiveStream,
  );
  const catalogQuery = useQuery({
    queryKey: ["catalog", connection.session, keyId, effectiveEndpoint, effectiveStream],
    ...observationReads,
    queryFn: ({ signal, client, queryKey }) =>
      request<Catalog>(connection, "/v1/model-channels?" + params, signal, client.getQueryState(queryKey)?.fetchFailureCount),
    enabled:
      needsChannelData && scopeReady &&
      (baseConnection.account || keysLoaded) &&
      !keyRemoved &&
      !invalidGroupScope &&
      (!baseConnection.account || !sourceQuery.isSuccess || sourceList.length > 0),
  });
  const prices = useQuery({
    queryKey: ["prices", connection.session],
    queryFn: ({ signal }) =>
      analyticsRequest<PriceDirectory>(
        connection,
        "/analytics/v1/prices",
        signal,
      ),
    enabled: (baseConnection.account || keysLoaded) && view === "prices",
    refetchInterval: initializationRetryInterval,
    staleTime: 60_000,
  });
  // The catalog supplies model choices independent of the selected model.
  const statisticsModel = channelView || view === "overview" ? model : "";
  const metricsParams = channelParams(keyId, effectiveWindow, statisticsModel, effectiveEndpoint, effectiveStream);
  if (sharedScope) metricsParams.set("group_bindings",sharedScope);
  const metricsKey = ["metrics", connection.session, keyId, effectiveWindow, effectiveEndpoint, effectiveStream, "statistics-v3", statisticsModel,...(sharedScope ? [sharedScope] : [])];
  const metricsQuery = useQuery({
    queryKey: metricsKey,
    ...observationReads,
    queryFn: ({ signal, client, queryKey }) =>
      readMetrics(
        connection,
        "/v1/channel-metrics?" + metricsParams,
        signal,
        effectiveEndpoint,
        effectiveStream,
        false,
        client.getQueryState(queryKey)?.fetchFailureCount,
      ),
    staleTime: view === "overview" ? 60_000 : 30_000,
    enabled: needsChannelData && scopeReady && !noSources && !keyRemoved && !invalidGroupScope && (baseConnection.account || (keysLoaded && !!catalogQuery.data)),
    refetchInterval: (query) => sessionExpired(query.state.error) ? false : initializationRetryInterval(query) || (auto ? 30_000 : false),
    refetchIntervalInBackground: false,
  });
  const denied = [catalogQuery.error, metricsQuery.error].some(e => e instanceof ApiError && [401,403,404].includes(e.status));
  const snapshotScope = observingAccountChannels && verifiedScope && !denied ? JSON.stringify([
      metricsKey, selectedSourceId, sourceList.map(source => source.id).sort(), observationGroup,
      selectedGroup?.group.channels, selectedGroup?.group.disabled, provider, search, statusFilter, passiveFilter, failureReason, balanceFilter,
    ]) : "";
  const saved = useDashboardSnapshot(baseConnection.session, snapshotScope, catalogQuery, metricsQuery);
  const catalog = saved ? { ...catalogQuery, data: saved.catalog, isPending: false } : catalogQuery;
  const metrics = saved ? { ...metricsQuery, data: saved.metrics, isPending: false } : metricsQuery;
  const cachedDashboardAt = saved?.at;
  const retainedAt = cachedDashboardAt || (observingAccountChannels && catalog.data && metrics.data &&
    (catalog.isError || metrics.isError) ? Math.min(catalog.dataUpdatedAt, metrics.dataUpdatedAt) : undefined);
  const detailsAllowed = !observingAccountChannels || (verifiedScope && catalogQuery.isSuccess && metricsQuery.isSuccess);
  const imported = useSubImports(!!baseConnection.account && needsChannelData && detailsAllowed, observingAccountChannels);
  const { siteFor } = useChannelSites(baseConnection, imported.data?.data || [], needsChannelData && detailsAllowed);
  const tierThroughput = useChannelTierTPS(connection, {
    range: effectiveWindow, model: statisticsModel, endpoint: effectiveEndpoint, stream: effectiveStream,
    keyId, to: metrics.data?.to,
  }, channelView && detailsAllowed && !keyRemoved && !invalidGroupScope && !noSources && visibleColumns.some(isCapabilityCheck));
  const liveMetrics = useQuery({
    queryKey: ["live-metrics", connection.session, keyId, effectiveEndpoint, effectiveStream, statisticsModel,...(sharedScope ? [sharedScope] : [])],
    queryFn: async ({ signal }) => {
      const read = (key:string, name:string) => request<Metrics>(connection,
        "/v1/channel-metrics?" + channelParams(key,"1m",name,effectiveEndpoint,effectiveStream),signal);
      if (!sharedScope) return read(keyId,statisticsModel);
      const keys = keyId ? [keyId] : [...new Set(bindings.map(([id]) => id))];
      const results = await Promise.all(keys.map(async key => {
        const names = new Set(bindings.filter(([id]) => id === key || `${selectedConnectionSource}::${id}` === key).map(([,name]) => name));
        const result = await read(key,"");
        return {...result,data:result.data.filter(row => names.has(row.model)).map(row => ({...row,model:statisticsModel}))};
      }));
      return {...results[0],data:results.flatMap(item => item.data),unavailable_sources:results.flatMap(item => item.unavailable_sources ?? [])};
    },
    enabled:
      scopeReady && !keyRemoved &&
      !invalidGroupScope &&
      !noSources &&
      (baseConnection.account || (keysLoaded && !!catalogQuery.data)) &&
      (view === "overview" || channelView),
    staleTime: 2_000,
    gcTime: 0,
    refetchInterval: q => auto && !sessionExpired(q.state.error) ? 5_000 : false,
    refetchIntervalInBackground: false,
  });
  const balanceModelMetrics = useBalanceModelMetrics(connection, {
    range: effectiveWindow, model, keyId, to: metrics.data?.to, refresh, auto,
    enabled: view === "balances" && balanceView === "channels" && balanceDetails && keysLoaded && !keyRemoved && !!metrics.data,
  });
  // A failed background refresh retains the previous result in React Query.
  const liveData = liveMetrics.isSuccess ? liveMetrics.data : undefined;
  const livePartial = !!liveData?.unavailable_sources?.length;
  const staleSources = useMemo(
    () => staleHistorySources(metrics.data, liveData),
    [metrics.data, liveData],
  );
  const staleSourceNames = sourceList
    .filter((source) => staleSources.has(source.id))
    .map((source) => source.name);
  const liveMap = useMemo(() => {
    const values = new Map<string, number>();
    for (const row of liveData?.data || []) {
      if (model && row.model !== model) continue;
      const value = row.stats?.inflight;
      if (value != null && Number.isSafeInteger(value) && value >= 0) values.set(rowId(row), (values.get(rowId(row)) ?? 0) + value);
    }
    return values;
  }, [liveData, model]);
  const queryClient = useQueryClient();
  const remarksVisible = !!baseConnection.account && channelView && visibleColumns.includes("remark");
  const channelRemarks = useChannelRemarks(baseConnection.session, remarksVisible && detailsAllowed);
  const models = useMemo(
    () => [...new Set(catalog.data?.data.map((row) => row.model) || [])].sort(),
    [catalog.data],
  );
  const endpoints = [
    ...new Set([
      ...endpointChoices,
      ...(metrics.data?.available_endpoints || []),
      ...(endpoint === "all" ? [] : [endpoint]),
    ]),
  ].sort();
  const modelRemoved = !observationGroup && !!model && !!catalog.data && !models.includes(model);
  const historyInitializing = metrics.error instanceof AnalyticsInitializingError;
  const error =
    (observationGroup && sourceQuery.isError && !sourceQuery.data ? "来源列表读取失败，已保留原筛选，请重新读取。" : sourceQuery.error?.message) ||
    (sourceRemoved ? "所选来源已移除，请重新选择。" : "") ||
    (groupReadFailed ? "分组目录读取失败，已保留原筛选，请重新读取。" : "") ||
    (invalidGroupScope && !groupScopePending ? keyId && groupChoices.some(({options}) => options.some(option => option.id === observationGroup))
      ? "所选 API Key 未使用此分组，请重新选择分组或清除 Key 筛选。"
      : "当前目录中没有所选分组，请重新选择。" : "") ||
    (keyRemoved
      ? "所选 API key 已移除，请重新选择。"
      : modelRemoved && !(view === "channels" && provider)
        ? "当前 API key 未配置所选模型，请重新选择模型。"
        : keys.error?.message ||
          (historyInitializing ? undefined : metrics.error?.message) ||
          catalog.error?.message);
  const groupCatalog = sharedScope && keyId && catalog.data
    ? {...catalog.data,data:groupCatalogRows(catalog.data.data,publicNames,model)} : catalog.data;
  const rows = useMemo(
    () =>
      (keyRemoved || modelRemoved || sourceRemoved || (observationGroup && !selectedGroup) || (error && !catalog.data))
        ? []
        : (selectedGroup ? scopedGroupChannels(catalogMetrics(groupCatalog,metrics.data), selectedGroup.source.id, selectedGroup.group)
          : catalogMetrics(catalog.data, metrics.data).filter(row => !model || row.model === model))
          .map(row => channelBilling(row, imported.data)),
    [catalog.data, groupCatalog, metrics.data, model, error, imported.data, keyRemoved, modelRemoved, sourceRemoved, observationGroup, selectedGroup],
  );
  const canReadQuality = !!baseConnection.account && channelView && detailsAllowed;
  const fingerprints = useModelFingerprints(canReadQuality, observingAccountChannels ? baseConnection.session : undefined);
  const needsLegacyQuality = !observingAccountChannels || rows.some(row => !isAstraQualityRow(row));
  const readLegacy = !!baseConnection.account && needsChannelData && detailsAllowed && needsLegacyQuality;
  const rawChecks = useChannelChecks(baseConnection.session, readLegacy);
  const subQuality = useSubQualitySummary(readLegacy);
  const qualityResults = useMemo(() =>
    withSubQuality(rawChecks, imported.data?.data || [], subQuality.data?.data || []).results,
    [rawChecks.results, imported.data, subQuality.data],
  );
  const legacyChecks = { ...rawChecks, results: qualityResults };
  const hasAstra62 = rows.some(row => row.model === astraQualityModel);
  const hasAstra63 = rows.some(row => row.model === astraQualityModel63);
  const astra62 = useAstraQuality(baseConnection.session, canReadQuality && hasAstra62, astraQualityModel);
  const astra63 = useAstraQuality(baseConnection.session, canReadQuality && hasAstra63, astraQualityModel63);
  const astra = { [astraQualityModel]: astra62, [astraQualityModel63]: astra63 };
  const checks = { ...legacyChecks, astra };
  const controls = useChannelControls({
    connection: baseConnection,
    rows,
    sourceIds: sourceList
      .filter(
        (source) =>
          (!selectedSourceId || source.id === selectedSourceId) &&
          (!keyId.includes("::") || source.id === keyId.split("::")[0]),
      )
      .map((source) => source.id),
    keyId,
    model,
    enabled: canEditRoutes,
    poll: routeView || adjustingLegacy,
  });
  const tableRows = previewingSort ? previewChannelOrder(rows, sortPreview.rows)
    : adjustingLegacy ? controls.arrange(rows)
    : routeView ? controls.arrange(rows, true) : rows;
  const rankedRows = useMemo(() => {
    if (!groupOrder.channels || groupOrder.channels === selectedGroup?.group.channels || previewingSort) return tableRows;
    const ranks = new Map(groupOrder.channels.map((id,index) => [id,index]));
    return [...tableRows].sort((a,b) => (ranks.get(a.provider) ?? Infinity) - (ranks.get(b.provider) ?? Infinity));
  }, [tableRows,groupOrder.channels,selectedGroup?.group.channels,previewingSort]);
  const rowRanks = useMemo(
    () => new Map(rankedRows.map((row, i) => [rowId(row), i + 1])),
    [rankedRows],
  );
  const text = deferredSearch.toLowerCase();
  const exactProvider = view === "channels" ? provider : "";
  const matchesProvider = (row: Channel) => row.provider === exactProvider && (!selectedSourceId || row.source_id === selectedSourceId);
  const configuredTarget = exactProvider ? catalog.data?.data.find(row => matchesProvider(row) && (!model || row.model === model)) : undefined;
  const targetRow = configuredTarget ?? (exactProvider ? metrics.data?.data.find(row => matchesProvider(row) && (!model || row.model === model)) : undefined);
  const providerLabel = targetRow ? channelObservationName(channelBilling(targetRow, imported.data)) : exactProvider;
  const knownFailures = useMemo(() => {
    const kinds = new Set(["compaction_invalid_output", "compaction_stream_failed", "compaction_unsupported"]);
    if (!channelView) return kinds;
    for (const row of tableRows) {
      let classified = 0;
      for (const [reason, qty] of Object.entries(row.stats?.failure_reasons || {})) {
        if (!Number.isFinite(qty) || qty <= 0) continue;
        classified += qty;
        if (/^[a-z][a-z0-9_]{0,79}$/.test(reason)) kinds.add(reason);
      }
      if ((row.stats?.failed || 0) > classified) kinds.add("unknown");
    }
    if (failureReason && failureReason !== "compaction") kinds.add(failureReason);
    return kinds;
  }, [channelView, tableRows, failureReason]);
  const candidateRows = rankedRows.filter(row =>
    (!exactProvider || matchesProvider(row)) &&
    (!text || `${channelName(row)} ${row.provider} ${row.model} ${row.upstream_model}`.toLowerCase().includes(text)) &&
    (!channelView || !statusFilter || (statusFilter === "eligible") === (row.eligible && !fingerprints.groupRejections.has(providerId(row)))) &&
    (!channelView || !passiveFilter || matchesPassive(row, passiveFilter)) &&
    (!channelView || !failureReason || (() => {
      const failures = row.stats?.failure_reasons || {};
      if (failureReason === "unknown")
        return (failures.unknown || 0) > 0 || (row.stats?.failed || 0) > Object.values(failures).reduce((n, qty) => n + (Number.isFinite(qty) && qty > 0 ? qty : 0), 0);
      if (failureReason === "compaction") return ["compaction_invalid_output", "compaction_stream_failed", "compaction_unsupported"].some(reason => (failures[reason] || 0) > 0);
      return (failures[failureReason] || 0) > 0;
    })()));
  const balanceRanks = view === "balances" ? rankBalanceProviders(candidateRows, balanceTopN) : null;
  const balanceThresholdValid = !balanceThreshold || (Number.isFinite(Number(balanceThreshold)) && Number(balanceThreshold) >= 0);
  const balanceCatalog = balanceRanks?.providers || [...new Set(candidateRows.map(providerId))];
  const pageBounds = (n: number) => Math.min(page,Math.max(0,Math.ceil(n/25)-1))*25;
  const actualRange = useMemo(() => actualCostRange(window), [window]);
  const auditScope = JSON.stringify([view, preferenceScope, selectedConnectionSource, observationGroup, keyId, model, exactProvider, window, endpoint, stream, search, statusFilter, failureReason, passiveFilter, balanceFilter, balanceTopN, balanceThreshold, actualRange.startDate, actualRange.endDate]);
  const [balanceAudit, setBalanceAudit] = useState<{ scope: string; targets: string[] } | null>(null);
  const activeAudit = balanceAudit?.scope === auditScope ? balanceAudit : null;
  useEffect(() => setBalanceAudit(previous => previous?.scope === auditScope ? previous : null), [auditScope]);
  const balanceScope = useMemo(() => new Set(balanceCatalog), [balanceCatalog]);
  const visibleBalanceProviderIds = new Set(
    view==="balances" ? balanceCatalog.slice(pageBounds(balanceCatalog.length),pageBounds(balanceCatalog.length)+25)
      : channelView && showBalanceColumn ? candidateRows.slice(pageBounds(candidateRows.length),pageBounds(candidateRows.length)+25).map(providerId) : [],
  );
  const focusedBalance = detailId ? rows.find(row=>rowId(row)===detailId) : locatedChannel;
  if (focusedBalance) visibleBalanceProviderIds.add(providerId(focusedBalance));
  // An explicit balance criterion needs coverage beyond the visible page.
  const needsBalanceCoverage = channelView ? !!balanceFilter : view === "balances" && !!balanceThreshold && balanceThresholdValid;
  const balanceTargets = [...new Set([...(activeAudit?.targets || []), ...(needsBalanceCoverage ? balanceCatalog : []), ...visibleBalanceProviderIds])];
  const balanceEnabled = channelView || view === "balances" || !!focusedBalance;
  const pollBalances = auto && !activeAudit && !needsBalanceCoverage;
  const balanceMap = useChannelAccountBalances(balanceEnabled ? balanceTargets : [], imported.data?.data || [], baseConnection.session, !!baseConnection.account && balanceEnabled, pollBalances, siteFor);
  const balanceLoading = !!baseConnection.account && imported.isPending;
  const balanceBindingUnavailable = !!baseConnection.account && imported.isLoadingError;
  // Standalone gateways still expose historical deductions via this legacy
  // route. Only retain the cost field; never use this result as a wallet.
  const historicalCostTargets = !baseConnection.account && actualRange.supported
    ? channelView && visibleColumns.includes("actual")
      ? [...new Set(candidateRows.slice(pageBounds(candidateRows.length), pageBounds(candidateRows.length) + 25).map(providerId))]
      : view === "balances" && balanceView === "channels" && balanceDetails && !balanceThreshold
        ? [...visibleBalanceProviderIds] : []
    : [];
  const historicalCostQueries = useQueries({
    queries: historicalCostTargets.map((provider) => ({
      queryKey: [
        "historical-channel-cost",
        connection.session,
        provider,
        model,
        actualRange.startDate,
        actualRange.endDate,
      ],
      queryFn: ({ signal }: { signal: AbortSignal }) =>
        scheduleBalance(
          balanceSite(
            siteFor({ source_id: JSON.parse(provider)[0], provider: JSON.parse(provider)[1] }),
            JSON.parse(provider)[0] || connection.base,
          ),
          async () =>
            (await request<{ actual_cost_usd?: number | null }>(
              {
                ...connection,
                sourceId: JSON.parse(provider)[0] || connection.sourceId,
              },
              "/v1/channel-balances?" +
                new URLSearchParams({
                  provider: JSON.parse(provider)[1],
                  ...(model ? { model } : {}),
                  ...(actualRange.startDate
                    ? { start_date: actualRange.startDate }
                    : {}),
                  ...(actualRange.endDate
                    ? { end_date: actualRange.endDate }
                    : {}),
                }),
              signal,
            )).actual_cost_usd ?? null,
          signal,
          JSON.parse(provider)[0] || connection.sourceId || connection.base,
        ),
      staleTime: 300_000,
      refetchInterval: (q: { state: { error: unknown } }) => auto && !sessionExpired(q.state.error) ? 300_000 : false,
      refetchIntervalInBackground: false,
      retry: false,
    })),
  });
  const historicalCostMap = new Map(historicalCostTargets.map((provider, index) => [provider, historicalCostQueries[index]]));
  const balanceQueries = [...balanceMap.values()];
  const groupedWallets = walletGroups(view === "balances" ? balanceMap : []);
  function recoverWallet(wallet: SiteWallet) {
    setWalletRecovery({ id: wallet.account_id, requiresBrowser: wallet.error_reason === "verification_required" });
  }
  const pendingBalances = balanceQueries.filter(
    (query) => query.isPending,
  ).length;
  let lowCount = 0, knownBalances = 0;
  for (const [provider, query] of balanceMap) {
    if (!balanceScope.has(provider) || !balanceIsKnown(query.data)) continue;
    knownBalances++;
    if (balanceIsLow(query.data)) lowCount++;
  }
  const unknownBalances = Math.max(0,balanceCatalog.length - knownBalances);
  const legacyReady = !needsLegacyQuality || (!!queryClient.getQueryData(["channel-checks", baseConnection.session]) && !!subQuality.data);
  const channelDataComplete = !groupScopePending && catalogQuery.isSuccess && metricsQuery.isSuccess && !!liveData && !!keyRequestStats.data &&
    (!baseConnection.account || (legacyReady && !!imported.data && !!sourceQuery.data));
  const filtered = channelView && balanceFilter ? candidateRows.filter(row => {
    const result = balanceMap.get(providerId(row));
    return balanceIsLow(result?.data);
  }) : candidateRows;
  const firstSource = filtered[0]?.source_id || filtered[0]?.source_name;
  const showObservationSources = channelView && !selectedConnectionSource &&
    filtered.some(row => (row.source_id || row.source_name) !== firstSource);
  const firstProviders = useMemo(() => {
    const index = (items: Channel[]) => {
      const result = new Map<string, Channel>();
      for (const item of items) {
        const id = providerId(item);
        if (!result.has(id)) result.set(id, item);
      }
      return result;
    };
    return view === "balances" ? {filtered: index(filtered), all: index(rows)} : null;
  }, [view, filtered, rows]);
  let thresholdUnknown = 0;
  const balanceProviders = (balanceRanks?.providers || []).filter(provider => {
    if (!balanceThreshold || !balanceThresholdValid) return true;
    const query = balanceMap.get(provider);
    const state = balanceThresholdState(query?.data, balanceThreshold);
    if (state === "unknown") thresholdUnknown++;
    return state === "below";
  });
  // The routing catalog drops removed channels and may include the same model
  // under multiple routes. Finance follows historical facts, not that catalog.
  const overviewRows = useMemo(() => {
    if (view !== "overview" || !metrics.data || sourceRemoved || keyRemoved) return [];
    const names = new Map(sourceQuery.data?.data.map(source => [source.id, source.name]));
    return metrics.data.data.map(row => channelBilling({
      ...row, source_name: row.source_name || names.get(row.source_id || ""),
    }, imported.data));
  }, [view, metrics.data, imported.data, sourceRemoved, keyRemoved, sourceQuery.data]);
  const billing = useScopedChannelSpendResult({ rows: view === "overview" ? overviewRows : filtered, session: connection.session, sourceId: selectedConnectionSource, keyId, model, endpoint: effectiveEndpoint, stream: effectiveStream, from: metricsQuery.data?.from, to: metricsQuery.data?.to, snapshot: metricsQuery.data, snapshotError: metrics.isError, snapshotUpdatedAt: metrics.dataUpdatedAt, refresh, auto, paused: metrics.isFetching || !!saved, overview: view === "overview", enabled: (view === "overview" || view === "balances" && balanceView === "channels" && balanceDetails || channelView && showSpendColumn) && !!baseConnection.account });
  const channelSpend = saved ? new Map<string, never>() : billing.byRow;
  const withScopedRate = (row: Channel) => scopedChannelRate(row, baseConnection.account ? channelSpend.get(rowId(row)) : undefined);
  const balanceFinance = useMemo(() => {
    const result = new Map<
      string,
      {
        estimated: number | null;
        actual: number | null;
        profit: number | null;
        actualUpperBound: boolean;
        provisional: boolean;
        missingPrices: number;
        actualLabel: string;
        actualExplanation: string;
      }
    >();
    if (!balanceRanks || !balanceDetails) return result;
    const byProvider = new Map<string, Channel[]>();
    const seen = new Set<string>();
    for (const row of filtered) {
      // Multiple catalog routes may display the same stats and receipt.
      const key = channelIdentity(row);
      if (seen.has(key)) continue;
      seen.add(key);
      const id = providerId(row);
      const group = byProvider.get(id);
      if (group) group.push(row);
      else byProvider.set(id, [row]);
    }
    for (const provider of balanceRanks.providers) {
      const providerRows = byProvider.get(provider)!;
      const missingPrices = providerRows.filter(row => {
        const stats = row.stats;
        return ((stats?.requests ?? 0) > 0 || (stats?.usage_samples ?? 0) > 0 || (stats?.input_tokens ?? 0) > 0 || (stats?.output_tokens ?? 0) > 0) &&
          requestRevenue(stats, salePercent({ model: row.model, sale_percent: stats?.sale_percent })) == null;
      }).length;
      const estimatedValues = providerRows
        .map((row) => requestEstimate(row.stats))
        .filter((value): value is number => typeof value === "number" && Number.isFinite(value));
      const estimated = estimatedValues.length
        ? estimatedValues.reduce((sum, value) => sum + value, 0)
        : null;
      // Analytics already aggregates provider deductions over the selected
      // window, including rolling ranges such as 1h. Prefer those values over
      // the calendar-day balance endpoint so the actual and estimated columns
      // share the same time range.
      const analyticsCosts = providerRows.map((row) => {
        const stats = row.stats;
        const actual = stats?.actual_cost_usd;
        const samples = stats?.actual_cost_samples;
        const hasUsage =
          (typeof stats?.usage_samples === "number" && stats.usage_samples > 0) ||
          (typeof stats?.estimated_cost_usd === "number" && Number.isFinite(stats.estimated_cost_usd));
        if (!hasUsage && !(typeof samples === "number" && samples > 0)) return null;
        const hasSamples =
          typeof samples === "number" ? samples > 0 : hasUsage && typeof actual === "number";
        return hasSamples && typeof actual === "number" && Number.isFinite(actual)
          ? actual
          : undefined;
      });
      const observedAnalyticsCosts = analyticsCosts.filter(
        (value): value is number | undefined => value !== null,
      );
      const analyticsActual =
        observedAnalyticsCosts.length > 0 && observedAnalyticsCosts.every((value): value is number => value !== undefined)
          ? observedAnalyticsCosts.reduce((sum, value) => sum + value, 0)
          : undefined;
      const spend = balanceSpend(providerRows.map(row => channelSpend.get(rowId(row))));
      const historicalCost = historicalCostMap.get(provider)?.data;
      const fallbackActual = typeof historicalCost === "number" && Number.isFinite(historicalCost) ? historicalCost : null;
      const actual = baseConnection.account ? spend.actual : analyticsActual ?? fallbackActual;
      const actualUpperBound = !!baseConnection.account && spend.upperBound;
      const revenue = estimated == null
        ? null
        : providerRows.reduce((sum, row) => {
            const value = requestRevenue(row.stats, salePercent({ model: row.model, sale_percent: row.stats?.sale_percent }));
            return value == null ? sum : sum + value * 6.9;
          }, 0);
      result.set(provider, {
        estimated,
        actual,
        profit: !missingPrices && revenue != null && actual != null ? revenue - actual : null,
        actualUpperBound,
        provisional: !!baseConnection.account && spend.provisional,
        missingPrices,
        actualLabel: baseConnection.account ? spend.label : "—",
        actualExplanation: baseConnection.account ? spend.explanation : "",
      });
    }
    return result;
  }, [historicalCostMap, balanceRanks, baseConnection.account, channelSpend, filtered, balanceDetails]);
  const observedDetection = useObservedDetection(baseConnection.session, canReadQuality, filtered, checks, fingerprints, visibleColumns.some(isCapabilityCheck));
  const checkingChannels = observedDetection.expanded;
  const total = channelView ? filtered.length : balanceProviders.length;
  const pageCount = Math.max(1, Math.ceil(total / 25)),
    currentPage = Math.min(page, pageCount - 1);
  const pageRows = filtered.slice(currentPage * 25, (currentPage + 1) * 25).map(withScopedRate),
    pageProviders = balanceProviders.slice(
      currentPage * 25,
      (currentPage + 1) * 25,
    );
  const visibleFingerprints = useObservationFingerprints(fingerprints, pageRows,
    observingAccountChannels && detailsAllowed && visibleColumns.includes("fingerprint"));
  const detail = focusedBalance || null;
  // A background poll for the same filter does not remove its usable data.
  const loadingScope = !!saved || groupScopePending || !metrics.data || !catalog.data || (!baseConnection.account && !keys.data);
  const fetching = metrics.isFetching || catalog.isFetching || keys.isFetching;
  const routePage = new Map(adjustingChannels && !previewingSort && !groupOrder.locked ? pageRows.map(row => [rowId(row), row]) : []);
  const moveRouteRelative = (from:Channel, to:Channel, after:boolean) => groupOrder.active
    ? groupOrder.move(from.provider, to.provider, after, pageRows.map(row => row.provider))
    : controls.moveRelative(from, to, after, pageRows);
  const routeDrag = useChannelRouteDrag(JSON.stringify([adjustingChannels, groupOrder.locked, previewingSort, auditScope, currentPage]), routePage, moveRouteRelative);
  const observationTable = useRef<HTMLTableElement>(null);
  const pinFocus = useRef<{id: string; index: number} | null>(null);
  function pinGroupChannel(row: Channel, index: number) {
    if (!groupOrder.moveToTop(row.provider)) return;
    pinFocus.current = {id: rowId(row), index};
  }
  useLayoutEffect(() => {
    const pending = pinFocus.current;
    pinFocus.current = null;
    const body = observationTable.current?.tBodies[0];
    if (!pending || !body) return;
    const frame = requestAnimationFrame(() => {
      if (body !== observationTable.current?.tBodies[0]) return;
      // If the channel moved off-page, continue keyboard editing at the same row slot.
      const target = Array.from(body.rows).find(row => row.dataset.routeRow === pending.id) ?? body.rows[pending.index];
      target?.querySelector<HTMLButtonElement>(".route-grip:not(:disabled)")?.focus({preventScroll:true});
    });
    return () => cancelAnimationFrame(frame);
  }, [groupOrder.channels, currentPage]);
  function setFilter(name: keyof Filters, value: string) {
    setPage(0);
    setPageFilters((current) => ({
      ...current,
      [filterScope]: { ...current[filterScope], ...(name === "sourceId" && current[filterScope].sourceId !== value ? {provider:"",routeGroup:""} : {}), [name]: value },
    }));
  }
  function setObservationGroup(value: string) {
    setPage(0);
    setPageFilters(current => ({...current,channels:{...current.channels,routeGroup:value,model:"",provider:""}}));
  }
  function setObservationKey(value: string) {
    setPage(0);
    const keepGroup = !value || observationOptionsForKey(value).some(({options}) => options.some(option => option.id === observationGroup));
    setPageFilters(current => ({...current,channels:{...current.channels,keyId:value,routeGroup:keepGroup ? current.channels.routeGroup : ""}}));
  }
  // Manual refetch bypasses enabled. Only revalidate the active detail
  // queries after both reads succeed, and never revive a previous view.
  const refreshScope = JSON.stringify([view, metricsKey, observationGroup, selectedSourceId]);
  const activeScope = useRef("");
  useLayoutEffect(() => {
    activeScope.current = refreshScope;
    return () => { activeScope.current = ""; };
  }, [refreshScope]);
  function reload() {
    // A failed source read leaves no group queries to invalidate. Recover
    // the missing directory first, without fetching a broader scope.
    if (observingAccountChannels && sourceQuery.isError && !sourceQuery.data) {
      void sourceQuery.refetch({cancelRefetch:false});
      if (keys.isError) void keys.refetch({cancelRefetch:false});
      return;
    }
    if (groupReadFailed && scopeDirectory) {
      void scopeDirectory.refetch({cancelRefetch:false});
      if (keys.isError) void keys.refetch({cancelRefetch:false});
      return;
    }
    if (
      baseConnection.account &&
      (view === "sources" || (noSources && view !== "prices"))
    ) {
      void sourceQuery.refetch();
      void queryClient.invalidateQueries({ queryKey: ["control-persistence"] });
      return;
    }
    if (view === "prices") {
      for (const key of ["key-prices","price-models","price-keys","route-groups","sources"]) void queryClient.invalidateQueries({ queryKey: [key] });
      void prices.refetch();
      return;
    }
    if (view === "sub2api") {
      void queryClient.invalidateQueries({ queryKey: ["sub2api"] });
      return;
    }
    if (view === "overview") {
      if (baseConnection.account) {
        void sourceQuery.refetch();
        void imported.refetch({ cancelRefetch: false });
      }
      void keys.refetch();
      if (!keyRemoved) {
        void catalog.refetch();
        void metrics.refetch();
        void liveMetrics.refetch();
      }
      setRefresh(value => value + 1);
      return;
    }
    if (channelView && baseConnection.account && !controls.pending) {
      void queryClient.invalidateQueries({ queryKey: ["channel-controls"] });
      void queryClient.invalidateQueries({ queryKey: ["control-catalog"] });
    }
    if (observingAccountChannels) {
      if (sourceQuery.isError || sourceRemoved || (invalidGroupScope && !scopeDirectory)) void sourceQuery.refetch({cancelRefetch:false});
      void queryClient.invalidateQueries({queryKey:["route-groups"]});
      void keys.refetch({cancelRefetch:false});
      if (!scopeReady) return;
      void liveMetrics.refetch({cancelRefetch:false});
      void Promise.all([catalogQuery.refetch({cancelRefetch:false}), metricsQuery.refetch({cancelRefetch:false})])
        .then(([directory, history]) => {
          if (activeScope.current !== refreshScope || !directory.isSuccess || !history.isSuccess) return;
          setRefresh(x => x + 1);
          void keyRequestStats.refetch();
          observedDetection.refreshAvailability();
          if (remarksVisible) void channelRemarks.refetch();
          if (balanceEnabled && detailsAllowed) void imported.refetch({cancelRefetch:false});
          for (const name of ["channel-checks", "sub-quality-summary", "model-quality-checks", "model-fingerprints"]) {
            void queryClient.refetchQueries({queryKey:[name], type:"active"}, {cancelRefetch:false});
          }
        });
      return;
    }
    if (baseConnection.account && channelView) {
      void checks.refetch();
      observedDetection.refreshAvailability();
      if (remarksVisible) void channelRemarks.refetch();
      void subQuality.refetch();
      if (hasAstra62) void astra62.refetch();
      if (hasAstra63) void astra63.refetch();
    }
    if (baseConnection.account && balanceEnabled) void imported.refetch({ cancelRefetch: false });
    void keys.refetch();
    if (!invalidGroupScope) void keyRequestStats.refetch();
    if (channelView && !invalidGroupScope) void liveMetrics.refetch();
    if (
      keysLoaded &&
      !keyRemoved &&
      !invalidGroupScope &&
      (!connection.account || sourceList.length > 0)
    ) {
      void catalog.refetch();
      void metrics.refetch();
    }
    setRefresh((x) => x + 1);
  }
  function refreshBalances() {
    if (baseConnection.account) void imported.refetch({ cancelRefetch: false });
    void queryClient.refetchQueries({type:"active", predicate:query=>{
      const key=query.queryKey;
      return key[0]==="site-account-balance" && key[1]===baseConnection.session;
    }},{cancelRefetch:false});
  }
  const refreshBusy =
    baseConnection.account && (view === "sources" || (noSources && view !== "prices"))
      ? sourceQuery.isFetching
      : view === "prices"
        ? prices.isFetching
        : fetching || groupScopePending || ((channelView || view === "overview") && liveMetrics.isFetching) || (view === "overview" && sourceQuery.isFetching);
  const refreshButton = (
    <button
      className={`button small ${refreshBusy ? "refreshing" : ""}`}
      onClick={reload}
      disabled={refreshBusy}
    >
      <RefreshCw size={15} className={refreshBusy ? "spin" : ""} />
      刷新数据
    </button>
  );
  function selectView(next: View, scope?: Filters, source?:string, key = "") {
    const groupTarget = source === undefined ? groupScope : {source,key,model:"",search:""};
    const routingSource = next === "route-groups" ? groupTarget.source : (source ?? keysSource);
    if (view !== next) {
      history.pushState({workspaceOwner:preferenceScope}, "", isRoutingWorkspace(next) ? routingWorkspaceLocation(next, routingSource, groupTarget.key)
        : workspaceHash(next, scope ?? (hasChannelScope(next) ? pageFilters[next] : undefined)));
      setDetailId(null);
      setLocatedChannel(null);
      setBalanceAudit(null);
      setShowTrend(false);
      focusWorkspace.current = true;
    }
    if (source !== undefined && next === "route-groups") setGroupScope(groupTarget);
    if (source !== undefined && next === "api-keys") setKeysSource(source);
    setView(next);
    setPage(0);
    setMenu(false);
  }
  function openRelatedLogs(nextModel?: string, failed = false, target?: Channel) {
    const sourceId = target?.source_id || selectedConnectionSource;
    const carryKey = sourceId === selectedSourceId || !selectedSourceId && (!keyId.includes("::") || keyId.split("::")[0] === sourceId);
    const scope = {...defaultFilters, model:nextModel || model, sourceId, keyId:carryKey ? keyId : "", window, endpoint, stream,
      statusFilter:failed ? "failed" : ""};
    const from = (metrics.data?.from || 0) * 1000, to = (metrics.data?.to || 0) * 1000;
    history.pushState(null, "", requestLocation(scope,null,validLogWindow(from,to) ? {from,to} : null));
    setView("requests");
    setDetailId(null);
    setLocatedChannel(null);
    setMenu(false);
    focusWorkspace.current = true;
  }
  function openProfitChannel(row: OverviewProfitChannel) {
    const sourceId = row.source_id || selectedSourceId;
    const carryKey = sourceId === selectedSourceId || !selectedSourceId && (!keyId.includes("::") || keyId.split("::")[0] === sourceId);
    const next = { ...defaultFilters, sourceId, keyId: carryKey ? keyId : "", provider: row.provider,
      model: row.model, window, endpoint, stream };
    setPageFilters(current => ({...current, channels: next}));
    setEditingRoutes(null);
    selectView("channels", next);
  }
  function openDetail(id: string) {
    detailOpener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setLocatedChannel(null);
    history.pushState({channelDetail:true, workspaceOwner:preferenceScope}, "", workspaceHash(view, filters, id));
    setDetailId(id);
  }
  function closeDetail() {
    if (locatedChannel) setLocatedChannel(null);
    else if (history.state?.channelDetail) history.back();
    else {
      history.replaceState({workspaceOwner:preferenceScope}, "", workspaceHash(view, filters));
      setDetailId(null);
    }
    requestAnimationFrame(() => detailOpener.current?.focus({preventScroll:true}));
  }
  const mainRef = useRef<HTMLElement>(null);
  const focusWorkspace = useRef(false);
  useEffect(() => {
    if (focusWorkspace.current) {
      focusWorkspace.current = false;
      if (globalThis.scrollY > 0) globalThis.scrollTo({top:0,behavior:"instant"});
      const title = mainRef.current?.querySelector<HTMLElement>("h2");
      if (title) {
        title.tabIndex = -1;
        title.focus({preventScroll:true});
      } else mainRef.current?.focus({preventScroll:true});
    }
  }, [view]);
  useEffect(() => {
    const owner = history.state?.workspaceOwner;
    if ((owner && owner !== preferenceScope) || !readWorkspace(location.hash, !!baseConnection.account).view)
      history.replaceState({workspaceOwner:preferenceScope}, "", workspaceHash(view));
    const restore = () => {
      if (history.state?.workspaceOwner && history.state.workspaceOwner !== preferenceScope) return;
      const next = readWorkspace(location.hash, !!baseConnection.account);
      if (!next.view) return;
      const scope = next.view;
      setView(scope);
      setWalletDialog(next.recharge);
      if (scope === "api-keys") setKeysSource(next.routingSource);
      if (scope === "route-groups") setGroupScope(current => current.source === next.routingSource && current.key === next.groupKey
        ? current : {source:next.routingSource,key:next.groupKey,model:"",search:""});
      setDetailId(next.detail);
      setLocatedChannel(null);
      if (scope !== "channels" && scope !== "routing") setEditingRoutes(null);
      setBalanceAudit(null);
      if (next.filters && hasChannelScope(scope)) {
        const sharedFilters = next.filters;
        setPageFilters(current => ({...current, [scope]: {...sharedFilters, search:sharedFilters.provider ? "" : current[scope].search}}));
      }
      setPage(0);
      setMenu(false);
    };
    globalThis.addEventListener("popstate", restore);
    return () => globalThis.removeEventListener("popstate", restore);
  }, [baseConnection.account, preferenceScope]);
  useEffect(() => {
    if (!hasChannelScope(view)) return;
    history.replaceState({...history.state, workspaceOwner:preferenceScope}, "", workspaceHash(view, filters, detailId));
  }, [view, filters, detailId, preferenceScope]);
  const nav = (
    <ConsoleNavigation
      view={view}
      account={!!baseConnection.account}
      onSelect={selectView}
    />
  );
  const historyImport = metrics.data?.import;
  const historyMessages = [
    historyInitializing && metrics.data && "历史数据正在初始化，暂显示上次成功读取的数据。",
    !historyInitializing && staleSources.size > 0 && `历史同步滞后：${staleSourceNames.join("、") || "当前来源"}。统计可能缺少近期请求。`,
    historyImport && !historyImport.caught_up && (!historyImport.scanning || historyImport.audit_complete === false || !!historyImport.error_class || historyImport.remaining_objects > 0) &&
      (historyImport.error_class ? `采集异常：${historyImport.error_class}` : historyImport.audit_complete === false ? "来源上报尚未追平或存在记录缺口。" : "正在接收请求记录，统计尚不完整。"),
    metrics.data?.coverage === "partial" && "当前筛选范围的历史记录不完整。",
  ];
  const profitScopeAvailable = view === "overview" && !!baseConnection.account && !sourceRemoved && !keyRemoved && !noSources;
  const historyIncomplete = !metrics.data || !!error || historyMessages.some(Boolean) || !!metrics.data.unavailable_sources?.length;
  const liveProfit = useMemo(() => view === "overview" && baseConnection.account
    ? summarizeOverviewProfit(overviewRows, channelSpend, historyIncomplete) : undefined,
  [view, baseConnection.account, overviewRows, channelSpend, historyIncomplete]);
  const profitRefreshing = metrics.isFetching || historyInitializing || billing.isFetching ||
    (overviewRows.length > 0 && billing.isPending);
  const profitCheckedAt = Math.max(metrics.dataUpdatedAt, billing.dataUpdatedAt);
  const currentProfit = useMemo<OverviewProfitSnapshot | undefined>(() => {
    if (!profitScopeAvailable || profitRefreshing || metrics.isError || billing.isError || cachedDashboardAt ||
      !metrics.data || liveProfit?.amount == null) return undefined;
    const { from, to, timezone } = metrics.data;
    if (!Number.isFinite(from) || !Number.isFinite(to) || from > to) return undefined;
    return { from, to, timezone, checkedAt: profitCheckedAt, profit: { ...liveProfit, amount: liveProfit.amount } };
  }, [profitScopeAvailable, profitRefreshing, metrics.isError, billing.isError, cachedDashboardAt,
    metrics.data, liveProfit, profitCheckedAt]);
  const lastProfit = useOverviewProfitSnapshot(profitScopeAvailable ? baseConnection.session : "", [
    JSON.stringify([selectedSourceId, keyId, window, model, effectiveEndpoint, effectiveStream]), window,
  ], currentProfit);
  const shownProfit = currentProfit ?? lastProfit;
  const observationMessages = [
    ...historyMessages,
    channelView && liveMetrics.isError && "实时并发读取失败，请刷新后重试。",
    channelView && livePartial && "部分来源的实时并发暂不可用。",
    previewingSort && "排序预览 · 未应用到路由",
    !!error && rows.length > 0 && `刷新失败，保留当前数据。${error}`,
    baseConnection.account && imported.isError && (imported.data
      ? "渠道关联刷新失败，暂显示上次读取的名称和站点关联。"
      : "渠道关联读取失败，部分名称和站点余额暂不可用。"),
    imported.data?.billing_rates_unavailable && "部分账单倍率暂不可用。",
    view === "balances" && !balanceThresholdValid && "余额阈值需为非负金额；已保留上次条件。",
    channelView && !!cachedDashboardAt && `上次读取于 ${dateTime(cachedDashboardAt / 1000)} · ${fetching ? "正在更新" : "更新未完成"}，账单暂不可用。`,
    channelView && needsLegacyQuality && (qualityColumns || checkingChannels) && checks.error && `最近检测结果读取失败：${checks.error.message}`,
    channelView && balanceFilter && unknownBalances > 0 && `仅显示已核验且不足的渠道 · ${unknownBalances} 个未核验`,
    view === "balances" && thresholdUnknown > 0 && `${thresholdUnknown} 个渠道未能判定阈值；仅显示已确认结果。`,
    channelView && checkingChannels && (observedDetection.notice?.text || observedDetection.batchIssue),
  ];
  const routeButton = <button className="button small route-edit-trigger" type="button"
    aria-pressed={adjustingChannels} disabled={!!saved || routingSort.busy || groupOrder.busy || !!groupOrder.feedback ||
      (!!observationGroup && (!groupWritable || previewingSort || controls.pending || controls.drafts.size > 0))}
    onClick={event => {
      if (!canEditRoutes && !selectedGroup) return;
      const disclosure = event.currentTarget.closest<HTMLDetailsElement>(".workbench-disclosure");
      if (disclosure) disclosure.open = false;
      if (selectedGroup) {
        setEditingRoutes(null);
        groupOrder.start();
      } else if (view === "channels" || view === "routing") setEditingRoutes(view);
      requestAnimationFrame(() => mainRef.current?.querySelector<HTMLElement>(".route-editor-actions button:not(:disabled)")?.focus({preventScroll: true}));
    }}><SlidersHorizontal size={14} aria-hidden="true" />调整顺序</button>;
  const activeRouteButton = (canEditRoutes || selectedGroup) ? routeButton : null;
  const finishRouteEdit = () => {
    if (groupOrder.active) groupOrder.discard();
    else controls.discardAll();
    setEditingRoutes(null);
    requestAnimationFrame(() => mainRef.current?.querySelector<HTMLElement>(
      inlineRoute ? ".workbench-tools .route-edit-trigger" : ".channel-filter-disclosure > summary",
    )?.focus({preventScroll:true}));
  };
  const hasRouteDrafts = controls.drafts.size > 0;
  const routeDirty = groupOrder.active ? groupOrder.dirty : hasRouteDrafts;
  const routeSaving = groupOrder.active ? groupOrder.busy : controls.draftsPending;
  const [stopTarget, setStopTarget] = useState<StopTarget>();
  const [stopNotice, setStopNotice] = useState<string>();
  useEffect(() => {
    if (!stopNotice) return;
    if (groupOrder.busy) {
      setStopNotice(undefined);
      return;
    }
    const timer = setTimeout(() => setStopNotice(undefined), 3000);
    return () => clearTimeout(timer);
  }, [stopNotice, groupOrder.busy]);
  function inspectStop(row: Channel) {
    if (!row.source_id) return;
    setStopTarget({row, source:row.source_id, key:keyId.split("::").at(-1) || "",
      group:groupOrder.active?.group, opener:document.activeElement});
  }
  const routeActions = <div className="route-editor-actions" role="group" aria-label="请求顺序编辑">
    <button type="button" className={`button small ${routeDirty ? "primary" : ""}`}
      aria-label={routeDirty ? groupOrder.active ? "应用分组顺序" : "应用全部临时修改" : "完成调整"}
      title={routeDirty ? groupOrder.active ? "应用当前分组的顺序和停用修改" : "应用所有范围的顺序和停用修改" : "退出顺序编辑"}
      disabled={routeSaving || routingSort.busy || (routeDirty && (previewingSort || groupOrder.locked))} aria-busy={routeSaving || undefined}
      onClick={() => !routeDirty ? finishRouteEdit() : groupOrder.active ? groupOrder.apply() : void controls.applyAll()}>
      {routeSaving ? <Spinner small /> : <Check size={13} aria-hidden="true" />}{routeDirty ? "应用" : "完成"}
    </button>
    <button type="button" className="button small" aria-label="取消调整" title="退出并放弃未应用的修改"
      disabled={routeSaving || groupOrder.feedback?.kind === "pending"} onClick={finishRouteEdit}><X size={14} aria-hidden="true" /></button>
  </div>;
  const timeFilter = <label className="select-field time-select">
    <Clock3 size={15} aria-hidden="true" />
    <select aria-label="时间范围筛选" value={window} onChange={event => setFilter("window", event.target.value)}>
      {ranges.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
    </select>
    <ChevronDown size={13} aria-hidden="true" />
  </label>;
  const routeIssues = groupOrder.stale ? "在线分组已变化。请取消调整，再基于最新顺序编辑。" : adjustingLegacy && !controls.pending && controls.draftIssues.length ?
    `未应用的修改已保留：${controls.draftIssues.map(issue =>
      `${sourceList.find(source => source.id === issue.source)?.name || issue.source}：${issue.message}`).join("；")}` : "";
  const apiKeyFilter = <label className="select-field key-select">
    <KeyRound size={15} aria-hidden="true" />
    <select aria-label="API key 筛选" value={keyId} onChange={e => observingAccountChannels ? setObservationKey(e.target.value) : setFilter("keyId", e.target.value)}>
      <option value="">全部 API Key</option>
      {observingAccountChannels ? <>
        {keyId && !observationKeys.has(keyId) && <option value={keyId}>{keyAvailable(keyId)
          ? observationKeys.get(`${selectedSourceId}::${keyId}`)?.name
          : keyDirectoryPending ? "正在读取所选 API Key…" : "所选 API Key 不可用"}</option>}
        {[...observationKeys].map(([id,key]) => <option key={id} value={id}>
          {key.source ? `${key.source} · ` : ""}{key.name} · {key.prefix}{!key.enabled ? " · 已停用" : ""}
        </option>)}
      </> : <>
        {keyRemoved && <option value={keyId}>已移除的 API key</option>}
        {keys.data?.data.map(key => <option key={key.key_id} value={key.key_id}>
        {key.source_name ? `${key.source_name} · ` : ""}Key {key.position} · {key.prefix}
        </option>)}
      </>}
    </select>
    <ChevronDown size={13} aria-hidden="true" />
  </label>;
  const modelFilter = <label className="select-field model-select">
    <Layers3 size={15} aria-hidden="true" />
    <select aria-label="模型筛选" value={model} onChange={e => setFilter("model", e.target.value)}>
      <option value="">全部模型</option>
      {modelRemoved && <option value={model}>{model} · 未配置</option>}
      {models.map(name => <option key={name}>{name}</option>)}
    </select>
    <ChevronDown size={13} aria-hidden="true" />
  </label>;
  const retainedScope = !observationGroup && !!savedModel;
  const noKeyGroups = !!keyId && !visibleGroupChoices.some(({options}) => options.length > 0);
  const visibleGroupLabels = observationGroupLabels(visibleGroupChoices.map(({source,directory,options}) => ({
    source:source.id, keys:directory.keys, groups:options.map(({group}) => group),
  })));
  const observationGroupFilter = <label className="select-field model-select observation-group-select">
    <Layers3 size={15} aria-hidden="true" />
    <select aria-label="分组筛选" value={observationGroup || (retainedScope ? "current" : "")} onChange={event => setObservationGroup(event.target.value)}>
      <option value="">{noKeyGroups ? (keyDirectoryPending ? "正在读取此 Key 的分组…" : "此 Key 无可选分组") : "全部分组"}</option>
      {retainedScope && <option value="current" disabled>当前范围 · {savedModel}</option>}
      {observationGroup && !selectedGroup && <option value={observationGroup} disabled>{groupScopePending ? "正在读取所选分组…" : groupReadFailed ? "分组目录读取失败" : "所选分组不可用"}</option>}
      {visibleGroupChoices.map(({source,options}) => options.length > 0 && <optgroup key={source.id} label={source.name}>
        {options.map(item => <option key={item.id} value={item.id}>{visibleGroupLabels.get(item.id)}</option>)}
      </optgroup>)}
    </select><ChevronDown size={13} aria-hidden="true" />
  </label>;
  const routeScopeLabel = (source: string, rawKey: string, target: string) => {
    const key = keys.data?.data.find(item => item.key_id === rawKey || item.key_id === `${source}::${rawKey}`);
    return [sourceList.find(item => item.id === source)?.name || source, key ? `Key ${key.position} · ${key.prefix}` : rawKey ? "所选调用 Key" : "全部调用 Key", target || "全部模型"].join(" · ");
  };
  const pendingRouteScopes = [...controls.drafts.values()].map(({source, rule}) => routeScopeLabel(source, rule.api_key_id, rule.model));
  const previousRanks = previewingSort ? new Map((routeView ? controls.arrange(rows, true) : rows).map((row, i) => [rowId(row), i + 1])) : undefined;
  const observationHeader = <>
    {(routeView || previewingSort) && <th className="rank">{previewingSort ? "原 → 新" : "#"}</th>}
    <th className="channel-identity">渠道</th>
    {checkingChannels && <th className={`observation-detection-actions${observedDetection.project === "availability" ? " observation-availability-column" : ""}`}>检测操作</th>}
    <ChannelMetricHeaders keySelected={!!keyId} liveReadAt={liveData ? liveMetrics.dataUpdatedAt : undefined} channels={filtered} columns={visibleColumns} renderDetection={id => id === "quality"
      ? <th className="column-quality"><Tip text="按来源和渠道显示最近结果。gpt-6.2-astra 和 gpt-6.3-astra 各自显示本型号结果，其他行沿用 gpt-6-astra 的渠道结果。检测与指标时间范围无关。">是否降智 <CircleHelp size={12} /></Tip></th>
      : id === "fingerprint" ? <th className="column-quality column-fingerprint"><FingerprintColumnHeader help={`显示此来源、此渠道、当前模型的最新指纹结果，与渠道管理和详情共享数据，与指标时间范围无关。${fingerprintNote}`}/></th>
      : <th className="column-quality">{serviceTierName[id]}</th>} />
  </>;
  return (
    <div className="app-shell">
      {channelView && (stopNotice || groupOrder.saved) && <div className="route-order-toast" role="status"><Check size={15} aria-hidden="true" />{stopNotice || "分组顺序已保存"}</div>}
      {stopTarget && <ChannelStopDialog target={stopTarget} session={baseConnection.session}
        blocked={routeDirty || controls.pending || groupOrder.busy || routingSort.busy}
        close={() => setStopTarget(undefined)}
        saved={message => { setStopTarget(undefined); setStopNotice(message); }}
        stopInGroup={stopTarget.group && groupOrder.active?.scope === observationGroupID(stopTarget.source, stopTarget.group.id) && !groupOrder.locked ? () => {
          groupOrder.toggle(stopTarget.row.provider, true);
          setStopTarget(undefined);
        } : undefined}
        openGroup={group => {
          const next = {...defaultFilters, sourceId:stopTarget.source, keyId, window, provider:stopTarget.row.provider,
            routeGroup:observationGroupID(stopTarget.source, group.id)};
          setStopTarget(undefined);
          setPageFilters(current => ({...current, channels:next}));
          setEditingRoutes(null);
          selectView("channels", next);
        }} />}
      {remarkSaved !== undefined && <ChannelRemarkToast key={remarkSaved} dismiss={() => setRemarkSaved(undefined)} />}
      {remarkEditor && <ChannelRemarkEditor target={remarkEditor} query={channelRemarks} close={() => setRemarkEditor(null)}
        saved={() => { setRemarkEditor(null); setRemarkSaved(performance.now()); }} />}
      {groupOrder.feedback && <Dialog.Root open onOpenChange={open => { if (!open) groupOrder.dismiss(); }}>
        <Dialog.Portal>
          <Dialog.Overlay className="dialog-overlay" />
          <Dialog.Content className="guide-dialog compact-dialog" aria-describedby={undefined}
            onCloseAutoFocus={event => {
              event.preventDefault();
              mainRef.current?.querySelector<HTMLElement>(".route-editor-actions button:not(:disabled), .route-edit-slot button:not(:disabled)")?.focus({preventScroll:true});
            }}>
            <CompactDialogHeader busy={groupOrder.busy || groupOrder.feedback.kind === "pending"}>{
              groupOrder.feedback.kind === "legacy" ? "切换到分组固定顺序" :
              groupOrder.feedback.kind === "pending" ? "分组顺序保存待确认" : "未保存分组顺序"
            }</CompactDialogHeader>
            <div className="compact-dialog-scroll route-order-feedback" tabIndex={0}>
              <p>{groupOrder.feedback.kind === "legacy"
                ? "保存后，此分组会使用固定渠道顺序，不再继承该模型的旧 Key 路由、权重或嵌套 Key 限流。"
                : groupOrder.feedback.message}</p>
            </div>
            <div className="compact-dialog-footer">
              {groupOrder.feedback.kind === "pending" ? <>
                <button className="button small" type="button" disabled={groupOrder.busy} onClick={() => void groupOrder.reload()}>停止核对并刷新</button>
                <button className="button small primary" type="button" disabled={groupOrder.busy} onClick={() => void groupOrder.reconcile()}>核对原操作</button>
              </> : <>
                <Dialog.Close className="button small" type="button">{groupOrder.feedback.kind === "legacy" ? "返回列表" : "关闭"}</Dialog.Close>
                {groupOrder.feedback.kind === "legacy" && <button className="button small primary" type="button" disabled={groupOrder.stale}
                  onClick={() => void groupOrder.confirm()}>确认应用</button>}
              </>}
            </div>
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>}
      <aside className="sidebar">{nav}</aside>
      <Dialog.Root open={menu} onOpenChange={setMenu}>
        <Dialog.Portal>
          <Dialog.Overlay className="dialog-overlay" />
          <Dialog.Content className="mobile-sidebar">
            <Dialog.Title className="sr-only">主导航</Dialog.Title>
            <Dialog.Description className="sr-only">
              选择控制台视图
            </Dialog.Description>
            <Dialog.Close
              className="icon-button mobile-menu-close"
              aria-label="关闭菜单"
            >
              <X size={20} />
            </Dialog.Close>
            {nav}
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>
      <div className="main-shell">
        <ConsoleHeader
          view={view}
          theme={theme}
          onMenu={() => setMenu(true)}
          onTheme={() => setTheme(theme === "dark" ? "light" : "dark")}
          onLocate={view === "requests" ? undefined : openLocator}
          onGuide={() => setGuide(true)}
          identity={baseConnection.account ? baseConnection.session : undefined}
          account={!!baseConnection.account}
          onDisconnect={() => disconnect()}
          onConnection={() =>
            baseConnection.account ? selectView("sources") : changeConnection()
          }
        />
        <main className="workspace" aria-label="工作区" tabIndex={-1} ref={mainRef}><PageBoundary key={view}><Suspense fallback={<PageLoading view={view} />}>
          {view === "overview" && !noSources && <header className="data-heading overview-heading" aria-label="总览统计范围">
            <div className="data-title"><h2>总览</h2><span className="overview-notice-slot"><WorkbenchNotice messages={[...historyMessages, error && `读取不完整：${error}`]} /></span></div>
            <div className="overview-tools">
              <label className="select-field overview-select"><Clock3 size={14} aria-hidden="true" /><select aria-label="总览时间范围" value={window} onChange={event => setFilter("window",event.target.value)}>
                {ranges.map(([value,label]) => <option value={value} key={value}>{label}</option>)}
              </select><ChevronDown size={12} aria-hidden="true" /></label>
              {baseConnection.account && <label className="select-field overview-select overview-select-wide"><Server size={14} aria-hidden="true" /><select aria-label="总览来源" value={selectedSourceId} onChange={event => {
                setFilter("sourceId",event.target.value); setFilter("keyId","");
              }}>
                <option value="">全部来源</option>
                {sourceRemoved && <option value={selectedSourceId}>来源已移除</option>}
                {sourceList.map(source => <option value={source.id} key={source.id}>{source.name}</option>)}
              </select><ChevronDown size={12} aria-hidden="true" /></label>}
              <label className="select-field overview-select overview-select-wide"><KeyRound size={14} aria-hidden="true" /><select aria-label="总览调用 Key" value={keyId} onChange={event => setFilter("keyId",event.target.value)}>
                <option value="">全部 Key</option>
                {keyRemoved && <option value={keyId}>Key 已移除</option>}
                {keys.data?.data.map(key => <option value={key.key_id} key={key.key_id}>{key.source_name ? key.source_name + " · " : ""}Key {key.position} · {key.prefix}</option>)}
              </select><ChevronDown size={12} aria-hidden="true" /></label>
              <label className="select-field overview-select overview-select-wide"><Layers3 size={14} aria-hidden="true" /><select aria-label="总览模型" value={model} onChange={event => setFilter("model",event.target.value)}>
                <option value="">全部模型</option>
                {model && !models.includes(model) && <option value={model}>{model}（当前目录未确认）</option>}
                {models.map(value => <option value={value} key={value}>{value}</option>)}
              </select><ChevronDown size={12} aria-hidden="true" /></label>
              <button type="button" className="button small overview-refresh" disabled={refreshBusy} aria-label="刷新数据"
                title="刷新数据" onClick={reload}><RefreshCw size={15} className={refreshBusy ? "spin" : ""} /></button>
            </div>
          </header>}
          {view === "requests" ? <RequestLogsPage connection={baseConnection} sources={sourceList}/> : view === "sub2api" && baseConnection.account ? (
            <Sub2apiChecks
              key={baseConnection.session}
              user={baseConnection.session}
              initialPosition={managementPosition}
              onPositionChange={setManagementPosition}
              onRouting={() => selectView("routing")}
            />
          ) : baseConnection.account && isRoutingWorkspace(view) ? (
            <RouteGroupManagement user={baseConnection.session} catalog={sourceQuery} sourceID={view === "route-groups" ? groupScope.source : keysSource} mode={view === "api-keys" ? "keys" : "groups"}
              onSource={sourceID => {
                history.replaceState({workspaceOwner:preferenceScope}, "", routingWorkspaceLocation(view,sourceID));
                if (view === "route-groups") setGroupScope({source:sourceID,key:"",model:"",search:""});
                else setKeysSource(sourceID);
              }}
              filterKey={groupScope.key} groupFilters={groupScope} onGroupFilters={filters => setGroupScope(current => ({...current,...filters}))}
              onFilterKey={(keyID, sourceID) => {
                history.replaceState({workspaceOwner:preferenceScope}, "", routingWorkspaceLocation("route-groups",sourceID,keyID));
                setGroupScope(current => ({...current,source:sourceID,key:keyID}));
              }}
              onManageOther={(sourceID,keyID) => selectView(view === "api-keys" ? "route-groups" : "api-keys",undefined,sourceID,keyID)}
              onSettings={() => selectView("sources")} />
          ) : baseConnection.account && view === "sources" ? (
            <SourceSettings
              sources={sourceList}
              loading={sourceQuery.isPending}
              readError={sourceQuery.error?.message}
              refreshAction={refreshButton}
              onManageKeys={sourceID => selectView("api-keys", undefined, sourceID)}
              onSaved={() => {
                queryClient.removeQueries({ queryKey: ["channel-import-keys"] });
                queryClient.removeQueries({ queryKey: ["sub-import-options"] });
                queryClient.removeQueries({ queryKey: ["configured-import-options"] });
                void sourceQuery.refetch();
                void queryClient.invalidateQueries({ queryKey: ["keys"] });
                void queryClient.invalidateQueries({ queryKey: ["catalog"] });
                void queryClient.invalidateQueries({ queryKey: ["metrics"] });
              }}
            />
          ) : noSources && (channelView || view === "balances" || view === "overview") ? (
            <section className="data-panel">
              <div className="data-heading"><h2>{routeView ? "路由顺序" : channelView ? "渠道观测" : view === "balances" ? "余额管理" : "总览"}</h2></div>
              <Empty title="还没有来源" icon={<Server size={22} />}>
                <button className="button primary" onClick={() => selectView("sources")}>添加来源</button>
              </Empty>
            </section>
          ) : view === "automations" && baseConnection.account ? (
            <Automation sources={sourceList} models={models} />
          ) : view === "prices" ? (
            <PriceSettings
              prices={prices.data?.data || []}
              directory={prices.data}
              sources={sourceList}
              sourceError={sourceQuery.isError}
              drafts={priceDrafts}
              onDraftChange={setPriceDrafts}
              pendingModels={savingPrices}
              onPendingChange={setSavingPrices}
              refreshAction={refreshButton}
              loading={prices.isPending}
              error={prices.error?.message}
              connection={connection}
              onSaved={(price) => {
                void queryClient.invalidateQueries({queryKey:["key-prices"]});
                void queryClient.invalidateQueries({queryKey:["sub2api-prices"]});
                queryClient.setQueryData<PriceDirectory>(["prices", connection.session], old => ({
                  ...old,
                  data: [...(old?.data || []).filter(item => item.model !== price.model), price],
                }));
                void prices.refetch();
                void queryClient.invalidateQueries({ queryKey: ["metrics"] });
              }}
            />
          ) : view === "overview" && !shownProfit && ((!metrics.data && (metrics.isPending || historyInitializing)) || (!catalog.data && catalog.isPending)) ? (
            <PageLoading view="overview" />
          ) : view === "overview" ? (
            <Overview
              metrics={metrics.data}
              rows={rows}
              live={liveMap}
              liveError={liveMetrics.isError}
              livePending={liveMetrics.isPending}
              catalogReady={!!catalog.data && !catalog.isError && !catalog.data.unavailable_sources?.length && !livePartial}
              historyError={metrics.error?.message}
              profit={shownProfit?.profit ?? liveProfit}
              profitSnapshot={shownProfit}
              profitRefreshing={profitRefreshing}
              profitRetained={!!lastProfit && !currentProfit}
              showProfitSources={!selectedSourceId && sourceList.length > 1 && !keyId}
              onLogs={openRelatedLogs}
              onProfitChannel={openProfitChannel}
              onChannel={row => {
                const next = {...filters};
                setPageFilters(current => ({...current, channels:next}));
                history.pushState({workspaceOwner:preferenceScope}, "", workspaceHash("channels",next,rowId(row)));
                setView("channels");
                setPage(0);
                setDetailId(rowId(row));
              }}
            />
          ) : null}
          {!noSources && (channelView || view === "balances") ? (
            <section className="data-panel channel-browser" data-channel-data-state={channelView ? (channelDataComplete ? "complete" : "loading") : undefined}>
              <div className="data-heading workbench-heading" ref={observeHeading}>
                <div className="data-title">
                  <h2>{routeView ? "路由顺序" : channelView ? "渠道观测" : "余额管理"}</h2>
                  <span className="observation-notice-slot">
                    <WorkbenchNotice urgent={!!routeIssues || !!error && rows.length > 0 || balanceBindingUnavailable || !!observedDetection.notice?.error} messages={[...observationMessages, routeIssues]} />
                  </span>
                  {channelView && <span className="sr-only" aria-label="排序">{previewingSort ? "排序预览 · 未应用到路由" : selectedGroup ? "按所选分组的渠道顺序" : keyId ? "按当前 API key 的请求顺序" : sortRules.length ? "按自定义规则" : "按渠道配置顺序"}</span>}
                </div>
                <div className="workbench-tools">
                  {routeView && <button type="button" className="button small ghost" onClick={() => selectView("sub2api")}><ChevronLeft size={14} />渠道管理</button>}
                  <div className="workbench-time-slot">{adjustingChannels && !inlineRoute ? routeActions : timeFilter}</div>
                  {inlineModel && modelFilter}
                  {inlineKey && apiKeyFilter}
                  {inlineGroup && observationGroupFilter}
                  {inlineRoute && <div className="route-edit-slot">{adjustingChannels ? routeActions : activeRouteButton}</div>}
                  {view === "balances" && !!baseConnection.account && <SleepCheck openWallet={setWalletDialog}/> }
                  {view === "balances" && <WorkbenchDisclosure label="检查余额" icon={<Wallet size={14} aria-hidden="true" />}>
                    <button type="button" className="button small" disabled={!activeAudit && (!balanceCatalog.length || search !== deferredSearch)} onClick={event => {
                      if (activeAudit) setBalanceAudit(null);
                      else setBalanceAudit({scope:auditScope, targets:[...balanceCatalog]});
                      const menu = event.currentTarget.closest("details");
                      if (menu) { menu.open = false; menu.querySelector("summary")?.focus(); }
                    }}>{activeAudit ? "停止检查" : `检查 ${count(balanceCatalog.length)} 个渠道`}</button>
                  </WorkbenchDisclosure>}
                  <WorkbenchDisclosure key={view} className="channel-filter-disclosure" label={`筛选${activeFilters.length ? ` ${activeFilters.length}` : ""}`} icon={<Filter size={14} aria-hidden="true" />}
                    title={[search, model, selectedSourceId && sourceList.find(source => source.id === selectedSourceId)?.name, statusFilter === "eligible" ? "可用" : statusFilter ? "不可用" : ""].filter(Boolean).join(" · ") || undefined}>
                <WorkbenchTabs label="筛选面板" value={filterTab} onChange={setFilterTab}
                  tabs={[["conditions","条件"],["display","显示"],["tools","工具"]]} />
                <section hidden={filterTab !== "conditions"} aria-label="筛选条件">
                <div className="data-actions" id="channel-workspace-actions">
                  <div className="search-field">
                    <Search size={17} />
                    <input
                      aria-label="搜索渠道或模型"
                      placeholder="搜索渠道、模型…"
                      value={search}
                      onChange={(e) => setFilter("search", e.target.value)}
                    />
                    {search && (
                      <button
                        className="icon-button"
                        onClick={() => setFilter("search", "")}
                        aria-label="清除搜索"
                      >
                        <X size={14} />
                      </button>
                    )}
                  </div>
                </div>
                  <div className="channel-filter-grid">
                {adjustingChannels && !inlineRoute && <div className="channel-filter-field"><span>时间</span>{timeFilter}</div>}
                {sourceList.length > 0 && (
                  <label className="channel-filter-field">来源<span className="select-field">
                    <select
                      aria-label="uni-api 来源"
                      value={selectedSourceId}
                      onChange={(e) => {
                        setFilter("sourceId", e.target.value);
                        setFilter("keyId", "");
                      }}
                    >
                      <option value="">全部来源</option>
                      {sourceList.map((source) => (
                        <option value={source.id} key={source.id}>
                          {source.name}
                        </option>
                      ))}
                    </select>
                    <ChevronDown size={13} />
                  </span></label>
                )}
                {!inlineKey && <div className="channel-filter-field"><span>API Key</span>{apiKeyFilter}</div>}
                {groupFilterEnabled ? !inlineGroup && <div className="channel-filter-field"><span>分组</span>{observationGroupFilter}</div>
                  : !inlineModel && <div className="channel-filter-field"><span>模型</span>{modelFilter}</div>}
                {view === "balances" && (
                  <>
                    <label className="channel-filter-field">优先级<span className="select-field">
                      <select
                        aria-label="模型优先级筛选"
                        value={balanceTopN}
                        onChange={(e) => setFilter("balanceTopN", e.target.value)}
                      >
                        <option value="">全部优先级</option>
                        {[1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 20, 50, 100].map((rank) => (
                          <option key={rank} value={rank}>
                            前 {rank} 名渠道
                          </option>
                        ))}
                      </select>
                      <ChevronDown size={12} />
                    </span></label>
                    <label className="channel-filter-field">
                      余额低于 $
                      <input
                        className="channel-filter-number" aria-label="余额低于美元"
                        type="number"
                        min="0"
                        step="any"
                        aria-invalid={!balanceThresholdValid}
                        placeholder="不限"
                        value={balanceThreshold}
                        onChange={(e) => setFilter("balanceThreshold", e.target.value)}
                      />
                    </label>
                  </>
                )}
                {channelView && (
                  <>
                    <label className="channel-filter-field">端点<span className="select-field">
                      <select
                        aria-label="端点筛选"
                        value={endpoint}
                        onChange={(e) => setFilter("endpoint", e.target.value)}
                      >
                        <option value="all">全部端点</option>
                        {endpoints.map((path) => (
                          <option key={path} value={path}>
                            {path}
                          </option>
                        ))}
                      </select>
                      <ChevronDown size={12} />
                    </span></label>
                    <label className="channel-filter-field">流式<span className="select-field">
                      <select
                        aria-label="流式状态筛选"
                        value={stream}
                        onChange={(e) => setFilter("stream", e.target.value)}
                      >
                        <option value="all">全部流式状态</option>
                        <option value="true">流式</option>
                        <option value="false">非流式</option>
                      </select>
                      <ChevronDown size={12} />
                    </span></label>
                    <label className="channel-filter-field">路由状态<span className="select-field">
                      <select
                        aria-label="渠道状态筛选"
                        value={statusFilter}
                        onChange={(e) => setFilter("statusFilter", e.target.value)}
                      >
                        <option value="">全部状态</option>
                        <option value="eligible">可用渠道</option>
                        <option value="unavailable">不可用渠道</option>
                      </select>
                      <ChevronDown size={12} />
                    </span></label>
                    <label className="channel-filter-field">被动检测<span className="select-field">
                      <select aria-label="被动检测筛选" value={passiveFilter} onChange={e => setFilter("passiveFilter", e.target.value)}>
                        <option value="">全部检测结果</option>
                        {Object.entries(passiveFilters).map(([value,label]) => <option key={value} value={value}>{label}</option>)}
                      </select>
                      <ChevronDown size={12} />
                    </span></label>
                    <label className="channel-filter-field">失败原因<span className="select-field">
                      <select
                        aria-label="失败原因筛选"
                        title="筛选当前范围内存在此类失败的渠道；成功率仍按全部尝试统计"
                        value={failureReason}
                        onChange={(e) => setFilter("failureReason", e.target.value)}
                      >
                        <option value="">全部失败原因</option>
                        <option value="compaction">压缩失败</option>
                        {[...knownFailures].map(reason => <option key={reason} value={reason}>
                          {failureReasonLabel(reason) === "其他失败" && reason !== "other" ? `其他失败 · ${reason}` : failureReasonLabel(reason)}
                        </option>)}
                      </select>
                      <ChevronDown size={12} />
                    </span></label>
                  </>
                )}
                  </div>
                  <footer className="channel-filter-footer">
                    {channelView && (
                    <button
                      className={`filter-chip ${balanceFilter ? "active" : ""}`}
                      aria-pressed={!!balanceFilter}
                      onClick={() =>
                        setFilter("balanceFilter", balanceFilter ? "" : "low")
                      }
                    >
                      <Wallet size={13} />
                      余额不足{balanceFilter && <X size={12} />}
                    </button>
                    )}
                {hasFilters && (
                  <button
                    className="filter-chip"
                    onClick={() => {
                      setPageFilters((current) => ({
                        ...current,
                        [filterScope]: { ...defaultFilters },
                      }));
                      setPage(0);
                    }}
                  >
                    <X size={12} /> 重置筛选
                  </button>
                )}
                  </footer>
                </section>
                <section hidden={filterTab !== "display"} aria-label="显示设置">
                  {channelView ? <div className="channel-filter-grid">
                    <div className="channel-filter-field"><span>列预设</span>
                    <label className="select-field">
                      <select aria-label="渠道表列布局" value={observationLayout} onChange={e=>{
                        setCustomColumns(null);
                        setColumnView(e.target.value as ChannelMetricLayout);
                      }}>
                        <option value="run">运行列</option><option value="quality">质量列</option>
                        <option value="finance">费用列</option><option value="all">全部列</option>
                        {customColumns && <option value="custom" disabled>自定义列</option>}
                      </select><ChevronDown size={12} />
                    </label>
                    </div>
                    <div className="channel-filter-field"><span>排序</span>
                  {channelView && <ChannelSortDialog key={channelScope} rules={sortRules}
                    onRateDemand={setSortNeedsRates}
                    ratesPending={!!baseConnection.account && filtered.length > 0 && billing.isPending && !metrics.isError && metrics.data?.from != null && metrics.data?.to != null}
                    previewRows={rules=>{const visible=new Set(filtered.map(rowId));return sortChannels(rows.filter(row=>visible.has(rowId(row))).map(withScopedRate),rules,{checks:checks.results,astraChecks:{[astraQualityModel]:astra62.results,[astraQualityModel63]:astra63.results}});}}
                    onPreview={preview=>{setSortPreview(preview?{scope:channelScope,rows:preview}:null);setPage(0);}}
                    previewActionsTarget={canApplySort ? sortPreviewActions : undefined}
                    labelRows={rows}
                    routing={canApplySort ? routingSort : undefined}
                    keyId={boundSortKey || keyId}
                    groupID={boundSortKey ? selectedGroup?.group.id : undefined}
                    routeApplyDisabled={loadingScope||!!error||controls.pending||controls.drafts.size>0||!!groupOrder.active||!!(balanceFilter&&pendingBalances)||search!==deferredSearch}
                    scopeLabel={[
                      model || "全部模型",
                      ...(exactProvider ? [`渠道：${providerLabel}`] : []),
                      sourceList.find(s=>s.id===selectedSourceId)?.name || "全部来源",
                      keyId ? [keys.data?.data.find(k=>k.key_id===keyId)?.source_name, `Key ${keys.data?.data.find(k=>k.key_id===keyId)?.position || "（已选）"}`].filter(Boolean).join(" · ") : "全部 API key",
                      ranges.find(([value])=>value===window)?.[1] || window,
                      endpoint === "all" ? "全部端点" : endpoint,
                      stream === "all" ? "全部流式状态" : stream === "true" ? "流式" : "非流式",
                      statusFilter ? statusFilter === "eligible" ? "可用渠道" : "不可用渠道" : "全部状态",
                      ...(balanceFilter ? ["余额不足"] : []),
                      ...(passiveFilter ? [passiveFilters[passiveFilter as keyof typeof passiveFilters]] : []),
                      ...(failureReason ? [`包含${failureReason === "compaction" ? "压缩失败" : failureReasonLabel(failureReason)}`] : []),
                      ...(search ? [`搜索：${search}`] : []),
                    ].join(" · ")}
                    templates={sortPreferences.templates}
                    templateId={channelSort.templateId}
                    suggestedTemplateId={!Object.hasOwn(sortPreferences.scopes,channelScope) ? sortPreferences.modelTemplates[model] : undefined}
                    onSaveTemplate={(name,rules) => {
                      const id=crypto.randomUUID();
                      setSortPreferences(current=>({...current,templates:[...current.templates,{id,name,rules:rules.map(r=>({...r}))}]}));
                      return id;
                    }}
                    onRenameTemplate={(id,name)=>setSortPreferences(current=>({...current,templates:current.templates.map(t=>t.id===id?{...t,name}:t)}))}
                    onDeleteTemplate={id=>setSortPreferences(current=>deleteSortTemplate(current,id))}
                    onApply={(rules,templateId) => {
                    setPage(0);
                    setSortPreferences(current=>applyScopedChannelSort(current,channelScope,model,{sort:rules.length?"custom":"config",rules,templateId}));
                  }} />}
                    </div>
                  </div> :
                    <label className="channel-filter-checkbox"><input type="checkbox" checked={balanceDetails} onChange={event => setBalanceDetails(event.target.checked)} /> 性能与费用列</label>
                  }
                {channelView && <TableColumns choices={columnChoices} value={visibleColumns} onChange={setCustomColumns}
                  onReset={() => { setCustomColumns(null); setColumnView("run"); }} />}
                </section>
                <section hidden={filterTab !== "tools"} aria-label="渠道工具">
                  {channelView && <ObservedAvailabilityFeedback detection={observedDetection} />}
                  <div className="channel-filter-toolbox">
                  {canApplySort && routingSort.pending && <button className="button small" title="恢复上一次应用前的路由顺序" disabled={routingSort.busy || hasRouteDrafts || controls.pending || !!groupOrder.active} onClick={()=>void routingSort.undo()}>撤回排序</button>}
                  {canApplySort && routingSort.error && <WorkbenchNotice label="排序操作失败" messages={[routingSort.error]} />}
                  {(canEditRoutes || selectedGroup) && !inlineRoute && !adjustingChannels && activeRouteButton}
                  {selectedGroup && <p className="routing-muted">{keyId ? "分组决定显示的渠道及顺序；统计仅计入所选 API Key 的流量。"
                    : "分组决定显示的渠道及顺序；统计仍汇总该来源和模型下这些渠道的流量。"}</p>}
                  {adjustingLegacy && !previewingSort && !routingSort.busy && <ChannelControlReset controls={controls} sources={sourceList} keys={keys.data?.data || []} />}
                  {adjustingLegacy && hasRouteDrafts && <button type="button" className="button small"
                    aria-label="放弃全部临时修改" disabled={controls.draftsPending} onClick={controls.discardAll}>放弃草稿</button>}
                  {channelView && (
                    <ObservedDetectionActions
                      checks={checks}
                      detection={observedDetection}
                      disabled={
                        !baseConnection.account ||
                        loadingScope ||
                        !!error ||
                        search !== deferredSearch ||
                        !!(balanceFilter && pendingBalances)
                      }
                    />
                  )}
                  {view === "balances" && <button className="button small" onClick={refreshBalances}><Wallet size={14}/> 刷新已查余额</button>}
                  {channelView && (
                    <button
                      className={`button small ghost ${showTrend ? "selected" : ""}`}
                      aria-expanded={showTrend}
                      aria-controls="channel-trend"
                      onClick={() => setShowTrend(!showTrend)}
                    >
                      <Activity size={15} />
                      {showTrend ? "收起趋势" : "查看趋势"}
                    </button>
                  )}
                  <label className="auto-refresh">
                    <input
                      type="checkbox"
                      checked={auto}
                      onChange={(e) => setAuto(e.target.checked)}
                    />
                    <span />
                    自动刷新
                  </label>
                  </div>
                {!!keys.data?.data.length && <details className="workbench-key-rates data-disclosure">
                  <summary>调用 Key 成功率</summary>
                  <dl>{keys.data.data.filter(key => !observingAccountChannels || !selectedConnectionSource || key.source_id === selectedConnectionSource).map(key => <div key={key.key_id}>
                    <dt>{key.source_name ? `${key.source_name} · ` : ""}Key {key.position} · {key.prefix}</dt>
                    <dd>{keyRequestStats.label(key)}</dd>
                  </div>)}</dl>
                </details>}
                </section>
                  </WorkbenchDisclosure>
                </div>
              </div>
              {exactProvider && <div className="observation-provider-scope">
                <button type="button" className="button small" aria-label="清除渠道筛选"
                  title={[providerLabel, model].filter(Boolean).join(" · ")} onClick={() => setFilter("provider", "")}>
                  <span>{`渠道：${[providerLabel, model].filter(Boolean).join(" · ")}`}</span><X size={12} aria-hidden="true" />
                </button>
              </div>}
              {canApplySort && <div className="channel-sort-preview-actions" ref={setSortPreviewActions} />}
              {adjustingLegacy && pendingRouteScopes.length > 0 && <div className="route-edit-scope">
                <details>
                  <summary>草稿范围 · {pendingRouteScopes.length} 项</summary>
                  <ul>{pendingRouteScopes.map(scope => <li key={scope}>{scope}</li>)}</ul>
                </details>
              </div>}
              {adjustingChannels && <span id={routeHelpId} className="sr-only">{groupOrder.active
                ? "拖动或按上下方向键可调整当前页可见渠道的相对顺序。点置顶或按 Home 移到整个分组的第一位，当前页保持不变。"
                : "在当前页的同一来源内拖动渠道。键盘可用上下方向键移动，Home 置顶。同一渠道的所有模型一起移动。"}</span>}
              {view === "balances" && <WorkbenchTabs label="余额视图" value={balanceView} onChange={setBalanceView} tabs={[["wallets","站点钱包"],["channels","关联渠道"]]} />}
              {view === "balances" && balanceView === "wallets" ? <section className="wallet-summary" aria-label="站点钱包">
                {groupedWallets.size === 0 && (balanceLoading
                  ? !(catalog.isPending || metrics.isPending) && <LoadingIndicator label="查询站点关联" />
                  : <p>{balanceBindingUnavailable ? "渠道关联读取失败" : "当前范围暂无已核验站点账号"}</p>)}
                <ul>{[...groupedWallets].map(([id,entry])=><li key={id}>
                  <strong>{entry.label}</strong><span><WalletAmount wallet={entry.wallet} />
                    {" · "}关联 {entry.providers.size} 个渠道
                    {!!entry.wallet.checked_at && <small className="muted"> · 查询于 {dateTime(entry.wallet.checked_at)}</small>}</span>
                  {entry.wallet.status === "error" && ["verification_required", "login_required"].includes(entry.wallet.error_reason ?? "") &&
                    <button type="button" className="button small" onClick={() => recoverWallet(entry.wallet)}>重新登录站点</button>}
                  {entry.wallet.provider_kind !== "openrouter" && <button type="button" className="button small" onClick={()=>setWalletDialog(id)}>充值设置与订单</button>}
                </li>)}</ul>
                {!!groupedWallets.size && <p className="wallet-count">共 {count(groupedWallets.size)} 个钱包</p>}
              </section> : null}
              <AnimatePresence>
                {showTrend && channelView && !error && (
                  <Trend
                    key={`${keyId}-${window}-${model}-${endpoint}-${stream}`}
                    connection={connection}
                    keyId={keyId}
                    window={window}
                    model={model}
                    refresh={refresh}
                    endpoint={endpoint}
                    stream={stream}
                  />
                )}
              </AnimatePresence>
              {error && !rows.length ? (
                <div role="alert" className="table-error">
                  <Unplug size={26} />
                  <h3>暂时无法读取渠道</h3>
                  <p>{error}</p>
                  <button className="button" onClick={reload}>
                    重新读取
                  </button>
                </div>
              ) : groupScopePending || catalog.isPending || metrics.isPending || (historyInitializing && !metrics.data) ? (
                <TableLoading kind={channelView ? "channels" : "balances"} />
              ) : total === 0 ? (
                pendingBalances && (channelView ? balanceFilter : balanceThreshold)
                  ? <LoadingIndicator size="panel" label="确认渠道余额" />
                  : <Empty title="没有匹配的渠道" icon={<Search size={26} />}>
                    {exactProvider && !configuredTarget && !catalog.data?.unavailable_sources?.length
                      ? "当前配置或所选 API Key 中没有此渠道与模型。可清除渠道筛选后查看其他渠道。"
                      : "尝试调整模型、优先级或余额条件，或清除搜索条件。"}
                  </Empty>
              ) : channelView ? (
                <div className="table-scroll" tabIndex={0} role="region" aria-label="渠道观测表" data-group-order-editing={!!groupOrder.active || undefined}>
                  <table ref={observationTable} className="channel-table observation-table" data-columns={observationLayout} data-compact={compactObservation || undefined}
                    data-ranked={routeView || previewingSort || undefined} data-preview={previewingSort || undefined} data-editing={adjustingChannels || undefined}
                    style={observationLayout === "custom" ? {minWidth: `max(100%, ${170 + 110 * visibleColumns.length}px)`} : undefined}>
                    <thead>
                      <tr>{observationHeader}</tr>
                    </thead>
                    <tbody>
                      {pageRows.map((row, index) => {
                        const balance = balanceMap.get(providerId(row));
                        const historicalCost = historicalCostMap.get(providerId(row));
                        const control = adjustingLegacy ? controls.info(row) : null;
                        const routeDisabled = previewingSort || routingSort.busy || (groupOrder.active
                          ? groupOrder.locked : !control?.ready || control.pending || control.stale);
                        const displayName = channelObservationName(row);
                        const rowSource = showObservationSources ? row.source_name : undefined;
                        const routeLabel = `${row.source_name || row.source_id || ""} ${displayName} ${row.model}`.trim();
                        const upstreamGroup = fingerprints.groupRejections.get(providerId(row));
                        return (
                          <tr key={rowId(row)} data-route-row={!routeDisabled ? rowId(row) : undefined}
                            data-source-name={row.source_name}>
                            {(routeView || previewingSort) && <td className="rank mono">
                              {previewingSort && <span className="rank-before">{previousRanks?.get(rowId(row)) ?? "—"} → </span>}
                              {String(rowRanks.get(rowId(row))).padStart(2, "0")}
                            </td>}
                            <td className="channel-identity"><div className="channel-row-identity">
                              {(control || groupOrder.active) && <button type="button" className="icon-button route-grip" aria-label={`移动 ${routeLabel}`}
                                aria-describedby={routeHelpId} aria-keyshortcuts="ArrowUp ArrowDown Home" disabled={routeDisabled}
                                title={previewingSort ? "取消排序预览后可手动调整" :
                                  control?.error || (control?.stale || groupOrder.stale ? "规则已变化，请先放弃草稿" :
                                    control && !control.ready ? "正在读取调序所需的数据" : "拖动排序（也可用上下方向键）")}
                                {...routeDrag(row)} onKeyDown={event => {
                                  const direction = event.key === "ArrowUp" ? -1 : event.key === "ArrowDown" ? 1 : 0;
                                  if (!direction && event.key !== "Home") return;
                                  event.preventDefault();
                                  const handle = event.currentTarget;
                                  if (groupOrder.active) {
                                    if (!direction) {
                                      pinGroupChannel(row, index);
                                      return;
                                    }
                                    const target = pageRows[index + direction];
                                    if (target) moveRouteRelative(row, target, direction > 0);
                                  } else if (direction) controls.move(row, direction, pageRows);
                                  else controls.moveToTop(row);
                                  requestAnimationFrame(() => handle.focus({preventScroll:true}));
                                }}><GripVertical size={16} aria-hidden="true" /></button>}
                              <button
                                className="channel-link"
                                aria-label={`查看 ${displayName} ${row.model} 详情`}
                                onClick={() => openDetail(rowId(row))}
                              >
                                <span>
                                  <strong title={displayName}>{displayName}</strong>
                                  {(!model || rowSource) && <small>{!model && row.model}{!model && rowSource && " · "}{rowSource && <span className="source-label">{rowSource}</span>}</small>}
                                </span>
                              </button>
                              {control && <ChannelRowActions row={row} controls={controls} state={control} disabled={routeDisabled} onInspect={() => inspectStop(row)} />}
                              {groupOrder.active && <div className="route-row-actions">
                                <RoutePinButton label={routeLabel} title="置顶到当前分组的第一位"
                                  disabled={routeDisabled || groupOrder.channels?.[0] === row.provider} onClick={() => pinGroupChannel(row, index)} />
                                <RouteDisableCheckbox group label={routeLabel} disabled={routeDisabled}
                                  checked={groupOrder.active.disabled.includes(row.provider)}
                                  inherited={stoppedOutsideScope(row, groupOrder.active.group.disabled)}
                                  onInspect={() => inspectStop(row)}
                                  onChange={checked => groupOrder.toggle(row.provider, checked)} />
                              </div>}
                            </div></td>
                            {checkingChannels && (observedDetection.project === "quality"
                              ? <ChannelCheckAction row={row} checks={checks} />
                              : <ObservedDetectionRow row={row} detection={observedDetection} />)}
                            <ChannelMetricCells
                              compact={compactObservation}
                              row={row}
                              upstreamGroup={upstreamGroup}
                              inflight={liveMap.get(rowId(row))}
                              balance={balance}
                              balanceLoading={balanceLoading}
                              balanceBindingUnavailable={balanceBindingUnavailable}
                              actualRange={actualRange}
                              historicalCost={historicalCost && { amount: historicalCost.data, pending: historicalCost.isPending }}
                              spend={baseConnection.account ? channelSpend.get(rowId(row)) : undefined}
                              importedChannel={!!baseConnection.account && row.provider.startsWith("sub2api-")}
                              stale={staleSources.has(row.source_id || "")}
                              metricsUnavailable={!metrics.data}
                              columns={visibleColumns}
                              remarkCell={remarksVisible && <ChannelRemarkCell target={row.source_id ? { source_id: row.source_id, provider: row.provider } : undefined}
                                label={routeLabel} remark={channelRemarks.data?.get(providerId(row))?.remark} unavailable={channelRemarks.isError}
                                edit={setRemarkEditor} />}
                              renderDetection={id => id === "quality" ? <LatestChannelCheck row={row} checks={checks} /> : id === "fingerprint" ? <td className="column-quality column-fingerprint"><FingerprintCell
                                entries={observedFingerprints(row, visibleFingerprints.index, fingerprints.members.get(providerId(row)), fingerprints.supportedModels)}
                                error={visibleFingerprints.error} loading={visibleFingerprints.isPending}
                                supportedModels={fingerprints.supportedModels}
                              /></td> : <td className="column-quality column-service-tier"><div className="channel-tier-verdict"><ServiceTierCell tier={id}
                                targets={[observedDetection.tierTargetFor(row, id)].filter(target => target !== undefined)}
                                index={observedDetection.tierChecks.index}
                                siteStatuses={[observedTierStatus(id, row, observedDetection.tierMembers.members.get(providerId(row)),
                                  observedDetection.tierChecks.index)].filter(status => status !== undefined)}
                                loading={observedDetection.tierMembers.isPending || observedDetection.tierChecks.isPending}
                                failed={observedDetection.tierMembers.isError || observedDetection.tierChecks.isError ||
                                  observedDetection.tierMembers.unavailable.includes(row.source_id || "")}
                              /></div>{id !== "persistent" && <ChannelTierTPS value={tierThroughput.get(row, id)} loading={tierThroughput.loading} failed={tierThroughput.failed} />}</td>}
                            />
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              ) : balanceView === "channels" ? (
                <div className="table-scroll" tabIndex={0} role="region" aria-label="渠道余额表，可横向滚动">
                  <table className="channel-table balance-table" data-details={balanceDetails || undefined}>
                    <thead>
                      <tr>
                        <th className="channel-identity">渠道</th>
                        {balanceDetails && <>
                        <th>模型 / 优先级</th>
                        <th data-align="end" title="该渠道该模型的成功尝试 ÷（成功 + 失败）；取消和跳过不计入。">渠道成功率</th>
                        <th data-align="end" title="渠道请求开始至首个正文增量的 P50，缺失时显示 —。">首字 P50</th>
                        <th data-align="end" title="当前渠道单次尝试从开始到结束的 P50，包含成功和失败，不包含前序重试。">总耗时 P50</th>
                        <th data-align="end">估算消费</th>
                        <th data-align="end">渠道实际消费</th>
                        <th data-align="end">渠道利润参考</th>
                        </>}
                        <th data-align="end">站点余额</th>
                        <th className="balance-check">核验 / 查询</th>
                      </tr>
                    </thead>
                    <tbody>
                      {pageProviders.map(provider => {
                    const balance = balanceMap.get(provider);
                    const providerName = firstProviders?.filtered.get(provider);
                    const displayName = providerName
                      ? channelName(providerName)
                      : JSON.parse(provider)[1];
                    const sourceRow = firstProviders?.all.get(provider);
                    const sourceName = sourceRow?.source_name;
                    const sourceLink = siteFor(sourceRow) || dashboardURL(sourceList.find((source) => source.id === sourceRow?.source_id)?.base);
                    const ranks = balanceRanks?.ranks.get(provider) || [];
                    const modelRanks = balanceDetails ? ranks : ranks.slice(0,1);
                    const checkedWallets = (balance?.data || []).filter(wallet => wallet.checked_at && wallet.checked_at > 0);
                    let newest = 0, oldest = Infinity;
                    for (const wallet of checkedWallets) {
                      newest = Math.max(newest, wallet.checked_at!);
                      oldest = Math.min(oldest, wallet.checked_at!);
                    }
                    const finance = balanceFinance.get(provider);
                    return (
                      <Fragment key={provider}>{modelRanks.map(({ model: modelName, rank }, modelIndex) => <tr key={modelName} className={modelIndex === 0 ? "balance-provider-start" : "balance-model-continuation"}>
                        {modelIndex === 0 && <td className="channel-identity" rowSpan={modelRanks.length}>
                          <div className="balance-channel">
                            <span>
                              <strong>{providerName ? <button type="button" className="channel-link" onClick={() => openDetail(rowId(providerName))}>{displayName}</button> : <SiteLink base={sourceLink}>{displayName}</SiteLink>}</strong>
                              <small>{sourceName || "uni-api"}</small>
                            </span>
                          </div>
                        </td>}
                        {balanceDetails && <><td>
                          <div className="balance-model-ranks">
                              <span>
                                {modelName}<small>第 {rank} 位</small>
                              </span>
                          </div>
                        </td>
                        <BalanceModelMetricCells
                          value={balanceModelMetrics.byModel.get(balanceModelMetricID(sourceRow?.source_id || "", sourceRow?.provider || JSON.parse(provider)[1], modelName))}
                          pending={balanceModelMetrics.isPending}
                          error={balanceModelMetrics.isError}
                          partial={balanceModelMetrics.data?.import?.caught_up === false}
                        />
                        </>}
                        {modelIndex === 0 && <>
                        {balanceDetails && <>
                        <td rowSpan={modelRanks.length} data-align="end">
                          <span className={`mono balance-finance ${finance?.estimated == null ? "muted" : ""}`}>
                            {finance?.estimated == null ? "—" : usd(finance.estimated)}
                            {!!finance?.missingPrices && <small className="profit-bound-label">有 {finance.missingPrices} 项用量未定价</small>}
                          </span>
                        </td>
                        <td rowSpan={modelRanks.length} data-align="end">
                          <span title={finance?.actualExplanation} className={`mono balance-finance ${finance?.actual == null ? "muted" : ""}`}>
                            {finance?.actual == null ? finance?.actualLabel || "—" : `${finance.actualUpperBound ? "≥" : ""}${usd(finance.actual)}`}
                            {finance?.actual != null && finance.provisional && <small className="profit-bound-label">暂计</small>}
                          </span>
                        </td>
                        <td rowSpan={modelRanks.length} data-align="end">
                          <span title={finance?.actualExplanation} className={`mono balance-finance ${finance?.profit == null ? "muted" : finance.profit < 0 ? "negative" : "profit-positive"}`}>
                            {finance?.profit == null ? "—" : `${finance.actualUpperBound ? "≤" : ""}¥${finance.profit.toFixed(2)}`}
                            {finance?.profit != null && finance.provisional && <small className="profit-bound-label">暂计</small>}
                          </span>
                        </td>
                        </>}
                        <td rowSpan={modelRanks.length} data-align="end">
                          <BalanceValue
                            balance={balance?.data}
                            loading={balanceLoading}
                            bindingUnavailable={balanceBindingUnavailable}
                            placeholder
                          />
                        </td>
                        <td rowSpan={modelRanks.length} className="balance-check">
                          {balanceIsLow(balance?.data) ? (
                            <span className="status-pill cooling">余额不足</span>
                          ) : balanceLoading || balance?.isPending ? (
                            <LoadingIndicator size="inline" label="查询余额状态" />
                          ) : balance?.data.some(wallet => wallet.status === "error") ? (
                            <span className="status-pill cooling">更新失败</span>
                          ) : balanceIsKnown(balance?.data) ? (
                            <span className="status-pill healthy">已核验</span>
                          ) : (
                            <span className="muted">{balanceBindingUnavailable ? "读取失败" : "未核验"}</span>
                          )}
                          <small className="balance-check-time">{newest ? <>{newest !== oldest && <small>最早 {dateTime(oldest)}<br /></small>}{dateTime(newest)}
                            {(balance?.data.length ?? 0) > 1 && <><br /><small>{checkedWallets.length} / {balance?.data.length} 个账号</small></>}</> : "暂无"}</small>
                        </td>
                        </>}
                      </tr>)}</Fragment>
                    );
                  })}
                    </tbody>
                  </table>
                </div>
              ) : null}
              <div className="balance-progress-slot" role="status">
                {pendingBalances > 0 && <span><Spinner small /> 余额查询 {balanceQueries.length - pendingBalances}/{balanceQueries.length}</span>}
              </div>
              {!(view === "balances" && balanceView === "wallets") && <div className="table-footer">
                <span className="observation-count">
                  {retainedAt
                    ? <span className="snapshot-time" role="status" title={dateTime(retainedAt / 1000)}>上次数据 {new Date(retainedAt).toTimeString().slice(0,8)}</span>
                    : error && !rows.length
                    ? "数据不可用"
                    : `${count(total)} ${channelView && !model ? "条渠道 / 模型" : "个渠道"}`}
                  {!cachedDashboardAt && !error && balanceCatalog.length > 0 && <span className="balance-coverage">余额已核验 {knownBalances}/{balanceCatalog.length}{knownBalances > 0 ? ` · 不足 ${lowCount}` : ""}</span>}
                </span>
                <div className="pagination">
                  <button type="button" className="icon-button" aria-label="刷新数据" title="刷新数据" disabled={refreshBusy} onClick={reload}>
                    <RefreshCw size={15} className={refreshBusy ? "spin" : ""} />
                  </button>
                  <button
                    className="icon-button"
                    disabled={currentPage === 0}
                    onClick={() => setPage(currentPage - 1)}
                    aria-label="上一页"
                  >
                    <ChevronLeft size={16} />
                  </button>
                  <span>
                    {currentPage + 1}{" "}
                    <span className="muted">/ {pageCount}</span>
                  </span>
                  <button
                    className="icon-button"
                    disabled={currentPage + 1 >= pageCount}
                    onClick={() => setPage(currentPage + 1)}
                    aria-label="下一页"
                  >
                    <ChevronRight size={16} />
                  </button>
                </div>
              </div>}
            </section>
          ) : null}
        </Suspense></PageBoundary></main>
      </div>
      {detail && <PageBoundary key={rowId(detail)} onDismiss={closeDetail}><Detail
        session={baseConnection.session}
        row={detail}
        upstreamGroup={channelView ? fingerprints.groupRejections.get(providerId(detail)) : undefined}
        site={siteFor(detail) || dashboardURL(sourceList.find((source) => source.id === detail?.source_id)?.base)}
        check={detail ? qualityForRow(detail, checks) : undefined}
        astra={isAstraQualityRow(detail) ? astra[detail.model] : undefined}
        trend={{ connection, keyId, window, endpoint, stream, refresh }}
        catalog={catalog.data?.data || []}
        imports={baseConnection.account ? imported : undefined}
        onClose={closeDetail}
        onLogs={row => openRelatedLogs(row.model, false, row)}
        balance={detail ? balanceMap.get(providerId(detail)) : undefined}
      /></PageBoundary>}
      <ConsoleLocator open={locator} onOpenChange={open => {
        setLocator(open);
        if (!open) requestAnimationFrame(() => {
          if (!document.querySelector('[role="dialog"]')) locatorOpener.current?.focus({preventScroll:true});
        });
      }} account={!!baseConnection.account}
        channels={locatorCatalog.data?.data || emptyChannels} loading={locatorCatalog.isFetching} failed={locatorCatalog.isError}
        onPage={selectView}
        onChannel={row => {
          detailOpener.current = locatorOpener.current;
          setLocatedChannel(rows.find(candidate => rowId(candidate) === rowId(row)) || row);
        }}
        onRequest={id => {
          const hash = requestLocation({...defaultFilters}, {id,source:""}, null);
          if (view === "requests") {
            history.pushState({workspaceOwner:preferenceScope}, "", hash);
            globalThis.dispatchEvent(new PopStateEvent("popstate", {state:history.state}));
          } else {
            history.pushState({workspaceOwner:preferenceScope}, "", hash);
            setView("requests");
            setDetailId(null);
            setLocatedChannel(null);
          }
        }} />
      <Guide open={guide} onClose={() => setGuide(false)} />
      {walletRecovery && <PageBoundary key={walletRecovery.id} onDismiss={() => setWalletRecovery(null)}>
        <Suspense fallback={<LoadingIndicator label="加载站点登录" />}>
          <BalanceRecoveryDialog
            id={walletRecovery.id}
            user={baseConnection.session}
            requiresBrowser={walletRecovery.requiresBrowser}
            close={() => setWalletRecovery(null)}
            saved={() => {
              setWalletRecovery(null);
              void refreshAccountBalanceAfterLogin(queryClient, baseConnection.session, walletRecovery.id);
              void queryClient.invalidateQueries({ queryKey: ["sub2api-headers"] });
              void queryClient.invalidateQueries({ queryKey: ["management-query", baseConnection.session] });
              void queryClient.invalidateQueries({ queryKey: ["sub-sync-progress", baseConnection.session] });
            }}
          />
        </Suspense>
      </PageBoundary>}
      {walletDialog && <PageBoundary key={walletDialog} onDismiss={()=>setWalletDialog(null)}><Suspense fallback={
        <Dialog.Root open onOpenChange={open => { if (!open) setWalletDialog(null); }}>
          <Dialog.Portal>
            <Dialog.Overlay className="dialog-overlay" />
            <Dialog.Content className="guide-dialog compact-dialog" aria-describedby={undefined}>
              <CompactDialogHeader>站点账号充值</CompactDialogHeader>
              <LoadingIndicator label="加载充值设置" />
            </Dialog.Content>
          </Dialog.Portal>
        </Dialog.Root>
      }>
        <BalanceWalletDialog key={walletDialog} id={walletDialog} close={()=>setWalletDialog(null)}/>
      </Suspense></PageBoundary>}
    </div>
  );
}
