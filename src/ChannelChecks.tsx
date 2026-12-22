import { sessionExpired } from "./polling";
import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, X, CircleHelp, Play, TriangleAlert } from "./icons";
import { hasStreamWarning, StreamEvidence, type AstraStreamSignals } from "./AstraStreamSignals";
import { controlRequest } from "./api";
import { LoadingIndicator } from "./LoadingIndicator";
import { providerId, channelName } from "./format";
import type { Channel } from "./types";
import type { InstalledChannel } from "./sub2apiImports";
import { boundGroups } from "./sub2apiImports";
import { Spinner, Tip } from "./ui";
import { QualityProbability, qualityTooltip } from "./QualityHistory";
import type { QualitySummary } from "./QualityHistory";
import { isAstraQualityRow, type AstraQuality, type AstraQualityModel } from "./modelQuality";

export interface ChannelCheck {
  stream_signals?: AstraStreamSignals;
  curl_token?: string;
	 history_scope?: "account_group";
  history?: QualitySummary;
  origin?: string;
  source_id: string;
  provider: string;
  model: string;
  verdict: "pass" | "fail" | "inconclusive" | "error" | "not_applicable" | "interrupted";
  text: string;
  message?: string;
  checked_at: number;
  duration_ms: number;
  request_id?: string;
  shape?: { score: number; left: number; right: number; only_hash: boolean; threshold: number };
}
export function checkTargets(rows: Channel[]) {
  return [...new Map(rows.map((row) => [providerId(row), row])).values()];
}
export function useChannelChecks(session: string, enabled: boolean) {
  const client = useQueryClient();
  const queryKey = ["channel-checks", session];
  const query = useQuery({
    queryKey,
    structuralSharing: false,
    queryFn: ({ signal }) =>
      controlRequest<{ data: ChannelCheck[] }>(
        "/v1/sources/all/channel-checks",
        { signal }, { previous: client.getQueryData(queryKey) },
      ),
    enabled,
    staleTime: 30_000,
    refetchInterval: q => enabled && !sessionExpired(q.state.error) ? 15000 : false,
    retry: false,
  });
  const [pending, setPending] = useState<Set<string>>(new Set());
  const [errors, setErrors] = useState<Map<string, ChannelCheck>>(new Map());
  const [batch, setBatch] = useState<{ done: number; total: number } | null>(
    null,
  );
  const active = useRef(new Map<string, { abort: AbortController; batchSignal?: AbortSignal }>());
  const controller = useRef(new AbortController());
  const batchController = useRef<AbortController | null>(null);
  useEffect(() => {
    const abort = new AbortController();
    controller.current = abort;
    return () => abort.abort();
  }, [session]);
  async function run(row: Channel, batchSignal?: AbortSignal) {
    const id = providerId(row),
      abort = new AbortController(),
      signal = AbortSignal.any([
        controller.current.signal,
        abort.signal,
        ...(batchSignal ? [batchSignal] : []),
      ]);
    if (active.current.has(id) || !row.source_id || !enabled || signal.aborted)
      return;
    active.current.set(id, { abort, batchSignal });
    setPending(new Set(active.current.keys()));
    setErrors((old) => {
      const next = new Map(old);
      next.delete(id);
      return next;
    });
    try {
      await client.cancelQueries({ queryKey });
      signal.throwIfAborted();
      const result = await controlRequest<ChannelCheck>(
        `/v1/sources/${encodeURIComponent(row.source_id!)}/channel-checks`,
        {
          method: "POST",
          body: JSON.stringify({ provider: row.provider }),
          signal: AbortSignal.any([signal, AbortSignal.timeout(60_000)]),
        },
      );
      signal.throwIfAborted();
      client.setQueryData<{ data: ChannelCheck[] }>(queryKey, (previous) => ({
        data: [
          ...(previous?.data || []).filter((item) => providerId(item) !== id),
          result,
        ],
      }));
    } catch (error) {
      if (!signal.aborted)
        setErrors((old) =>
          new Map(old).set(id, {
            source_id: row.source_id!,
            provider: row.provider,
            model: "gpt-6-astra",
            verdict: "error",
            text: "",
            message: error instanceof Error ? error.message : "检测失败",
            checked_at: Date.now() / 1000,
            duration_ms: 0,
          }),
        );
    } finally {
      void client.invalidateQueries({ queryKey: ["quality-history"] });
      void client.invalidateQueries({ queryKey: ["sub-quality-summary"] });
      void client.invalidateQueries({ queryKey: ["sub2api"] });
      // A canceled request may settle after another check of this channel starts.
      if (active.current.get(id)?.abort === abort) {
        active.current.delete(id);
        if (!controller.current.signal.aborted)
          setPending(new Set(active.current.keys()));
      }
    }
  }
  async function runAll(rows: Channel[]) {
    if (batchController.current || !enabled) return;
    const queue = checkTargets(rows).filter(row => row.source_id && !active.current.has(providerId(row)));
    if (!queue.length) return;
    const abort = new AbortController();
    batchController.current = abort;
    let done = 0;
    setBatch({ done, total: queue.length });
    try {
      await Promise.all(
        queue.map(async (row) => {
          await run(row, abort.signal);
          done++;
          if (
            batchController.current === abort &&
            !abort.signal.aborted &&
            !controller.current.signal.aborted
          )
            setBatch({ done, total: queue.length });
        }),
      );
    } finally {
      if (batchController.current === abort) {
        batchController.current = null;
        if (!controller.current.signal.aborted) setBatch(null);
      }
    }
  }
  const results = useMemo(() => {
    const latest = new Map(
      (query.data?.data || []).map((item) => [providerId(item), item]),
    );
    for (const [id, item] of errors) {
      if (item.checked_at > (latest.get(id)?.checked_at || 0))
        latest.set(id, { ...item, history: latest.get(id)?.history, history_scope: latest.get(id)?.history_scope });
    }
    return latest;
  }, [query.data, errors]);
  return {
    results,
    pending,
    batch,
    run,
    runAll,
    stop: () => {
      const batch = batchController.current;
      batch?.abort();
      for (const [id, entry] of active.current) {
        if (batch && entry.batchSignal !== batch.signal) continue;
        entry.abort.abort();
        active.current.delete(id);
      }
      batchController.current = null;
      setPending(new Set(active.current.keys()));
      setBatch(null);
    },
    error: query.error,
    loading: query.isPending,
    refetch: query.refetch,
  };
}
export type Checks = ReturnType<typeof useChannelChecks> & { astra?: Partial<Record<AstraQualityModel, AstraQuality>> };
export function qualityForRow(row: Channel, checks: Checks) {
  return (isAstraQualityRow(row) ? checks.astra?.[row.model]?.results : checks.results)?.get(providerId(row));
}
// A sub2api group may be installed into several caller keys. Its checks are
// counted once per channel view, alongside checks sent through this gateway.
interface SubQuality { account_id: string; group_id: number; check: ChannelCheck; history: QualitySummary }
export function useSubQualitySummary(enabled: boolean) {
  return useQuery({ queryKey: ["sub-quality-summary"], structuralSharing: false, queryFn: ({ signal, client, queryKey }) => controlRequest<{ data: SubQuality[] }>("/v1/sub2api/quality-summary", { signal }, { previous: client.getQueryData(queryKey) }), enabled, retry: false, refetchInterval: q => enabled && !sessionExpired(q.state.error) ? 15000 : false });
}
export function withSubQuality(checks: Checks, installed: InstalledChannel[], summaries: SubQuality[]): Checks {
  const results = new Map(checks.results);
  const targets = new Map(summaries.map((item) => [`${item.account_id}:${item.group_id}`, item]));
  for (const channel of installed) {
    const groups = boundGroups(channel).flatMap(group => {
      const target = targets.get(`${group.account_id}:${group.group_id}`);
      return target ? [target] : [];
    });
    if (!groups.length) continue;
    const sub = groups.map(group => group.check).filter(Boolean).sort((a,b) => b.checked_at-a.checked_at)[0];
    const id = providerId(channel);
    const direct = checks.results.get(id);
    // New servers already return the shared, deduplicated group history. Keep
    // the legacy one-way fallback only for old responses during rolling release.
    if (direct?.history_scope === "account_group") {
      if (groups.length === 1 && sub?.history_scope === "account_group" &&
          (sub.checked_at > direct.checked_at ||
            (sub.checked_at === direct.checked_at && groups[0].history.total > (direct.history?.total || 0))))
        results.set(id, { ...sub, source_id: channel.source_id, provider: channel.provider, history: groups[0].history });
      continue;
    }
    if (groups.length === 1 && sub?.history_scope === "account_group") {
      results.set(id, { ...sub, source_id: channel.source_id, provider: channel.provider, history: groups[0].history });
      continue;
    }
    const h = groups.reduce((sum, group) => ({ total: sum.total + group.history.total, successful: sum.successful + group.history.successful, passed: sum.passed + group.history.passed }), { total: 0, successful: 0, passed: 0 });
    const history = {
      total: (direct?.history?.total || 0) + (h?.total || 0),
      successful: (direct?.history?.successful || 0) + (h?.successful || 0),
      passed: (direct?.history?.passed || 0) + (h?.passed || 0),
    };
    if (sub && sub.checked_at > (direct?.checked_at || 0)) {
      results.set(id, { source_id: channel.source_id, provider: channel.provider, model: "gpt-6-astra", checked_at: sub.checked_at, verdict: ["pass", "fail", "inconclusive"].includes(sub.verdict) ? sub.verdict as ChannelCheck["verdict"] : "error", text: sub.text, message: sub.message, duration_ms: sub.duration_ms, origin: "sub2api", history });
    } else if (direct) results.set(id, { ...direct, history });
  }
  return { ...checks, results };
}
export const qualityVerdictLabels = {
  pass: "不降智", fail: "降智", inconclusive: "无法判定", error: "检测失败", not_applicable: "不适用", interrupted: "已中断",
};
export function CheckVerdict({ result }: { result: ChannelCheck }) {
  return (
    <span className={`check-status ${result.verdict}`}>
      {hasStreamWarning(result.stream_signals) ? (
        <TriangleAlert className="astra-stream-warning" aria-label="流式回执需复核" />
      ) : result.verdict === "pass" ? (
        <Check size={18} />
      ) : result.verdict === "fail" ? (
        <X size={18} />
      ) : (
        <CircleHelp size={17} />
      )}
      {qualityVerdictLabels[result.verdict]}
    </span>
  );
}
export function QualityEvidence({ result, reference }: { result: ChannelCheck; reference?: string }) {
  return <div className="quality-evidence">
    {result.checked_at > 0 && <div>最近检测：{new Date(result.checked_at * 1000).toLocaleString("zh-CN", { hour12: false })}</div>}
    <div>检测模型：{result.model}{result.origin ? ` · ${result.origin}` : ""}</div>
    {result.stream_signals && <StreamEvidence signals={result.stream_signals} />}
    {result.shape && <div>相似度：{result.shape.score.toFixed(3)}（阈值 {result.shape.threshold.toFixed(2)}）<br />
      第一字 {result.shape.left.toFixed(3)} · 第二字 {result.shape.right.toFixed(3)}{!result.shape.only_hash && " · 笔画含其他字符"}</div>}
    {result.request_id && <div>请求 ID：{result.request_id}</div>}
    {result.duration_ms > 0 && <div>耗时：{(result.duration_ms / 1000).toFixed(1)} 秒</div>}
    {result.history && result.history.total > 0 && <div>{qualityTooltip(result.history, result.checked_at, result.origin)}</div>}
    {result.message && <div>{result.message}</div>}
    {result.text ? result.shape ?
      <div className="quality-drawings">{reference && <div>参考<pre>{reference}</pre></div>}<div>回复<pre>{result.text}</pre></div></div> : <div>{result.text}</div>
      : !result.message && <div>未返回有效回复</div>}
  </div>;
}
export function LatestChannelCheck({
  row,
  checks,
}: {
  row: Channel;
  checks: Checks;
}) {
  const id = providerId(row), astra = isAstraQualityRow(row), modelQuality = astra ? checks.astra?.[row.model] : undefined,
    result = qualityForRow(row, checks),
    pending = astra ? modelQuality?.pending(row) : checks.pending.has(id) ? "检测中" : "",
    error = astra ? modelQuality?.error : checks.error,
    loading = astra ? modelQuality?.loading : checks.loading;
  return (
    <td className="latest-channel-check column-quality">
      <div className="quality-status-stack">
        {result ? <>
          <Tip text={<QualityEvidence result={result} reference={modelQuality?.reference} />}>
            <CheckVerdict result={result} />
          </Tip>
          <QualityProbability history={result.history} checkedAt={result.checked_at} origin={result.origin} />
        </> : loading && !error ? <LoadingIndicator size="inline" label="读取检测结果" />
          : <span className="muted">{error ? "读取失败" : "未检测"}</span>}
      </div>
      <small className="channel-quality-feedback" aria-live="polite">
        {pending ? `${pending}${result ? " · 上次结果" : ""}` : result && error ? "更新失败 · 上次结果" : ""}
      </small>
    </td>
  );
}
export function ChannelCheckAction({
  row,
  checks,
}: {
  row: Channel;
  checks: Checks;
}) {
  const astra = isAstraQualityRow(row), modelQuality = astra ? checks.astra?.[row.model] : undefined;
  const pending = astra ? modelQuality?.pending(row) : checks.pending.has(providerId(row)) ? "检测中" : "";
  return (
    <td className="observation-detection-actions">
      <button
        className="button small quality-row-action"
        disabled={!row.source_id || !!pending || astra && (!modelQuality || modelQuality.error || modelQuality.loading)}
        onClick={() => { void (astra ? modelQuality?.submit([row], true) : checks.run(row)); }}
        aria-label={`重新检测 ${row.source_name || row.source_id || ""} ${channelName(row)} ${row.model}`}
      >
        {pending ? <Spinner small /> : <Play size={13} />}
        {pending || "重新检测"}
      </button>
    </td>
  );
}
