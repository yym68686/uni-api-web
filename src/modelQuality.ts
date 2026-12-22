import { sessionExpired } from "./polling";
import { useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { controlRequest } from "./api";
import type { ChannelCheck } from "./ChannelChecks";
import { providerId } from "./format";
import type { QualitySummary } from "./QualityHistory";
import type { Channel } from "./types";

export const astraQualityModel = "gpt-6.2-astra";
export const astraQualityModel63 = "gpt-6.3-astra";
export const astraQualityModels = [astraQualityModel, astraQualityModel63] as const;
export type AstraQualityModel = typeof astraQualityModels[number];
export const legacyQualityModel = "gpt-6-astra";
export const modelQualityBatchLimit = 500;
export const isAstraQualityModel = (model: string): model is AstraQualityModel =>
  model === astraQualityModel || model === astraQualityModel63;
export const isAstraQualityRow = <T extends Pick<Channel, "model">>(row: T): row is T & { model: AstraQualityModel } => isAstraQualityModel(row.model);
export type ModelQualityNotice = { text: string; error?: boolean };

interface ModelQualityEntry {
  source_id: string;
  provider: string;
  state: "queued" | "running" | "interrupted" | "done" | "error";
  message?: string;
  result?: ChannelCheck;
  history: QualitySummary;
}
interface ModelQualityData { data: ModelQualityEntry[]; reference?: string }
type Target = Pick<Channel, "source_id" | "provider">;

export function useAstraQuality(owner: string, enabled: boolean, model: AstraQualityModel = astraQualityModel) {
  const client = useQueryClient();
  const key = ["model-quality-checks", owner, model] as const;
  const path = model === astraQualityModel ? "/v1/model-quality-checks" : `/v1/model-quality-checks/${model}`;
  const active = useRef(new Set<string>());
  const [submitting, setSubmitting] = useState(new Set<string>());
  const [notice, setNotice] = useState<ModelQualityNotice>();
  const query = useQuery({
    queryKey: key,
    enabled,
    retry: false,
    queryFn: ({ signal }) => controlRequest<ModelQualityData>(path, { signal }),
    refetchInterval: q => sessionExpired(q.state.error) ? false : q.state.data?.data.some(c => c.state === "queued" || c.state === "running") ? 3_000 : 15_000,
  });
  const entries = new Map((query.data?.data || []).map(entry => [providerId(entry), entry]));
  const results = new Map<string, ChannelCheck>();
  for (const [id, entry] of entries) {
    if (entry.state === "error" || entry.state === "interrupted" && !entry.result) {
      results.set(id, {
        source_id: entry.source_id, provider: entry.provider, model,
        checked_at: 0, duration_ms: 0, verdict: entry.state, text: "", message: entry.message, history: entry.history,
      });
    } else if (entry.result?.model === model) results.set(id, entry.result);
  }
  const pending = (row: Target) => {
    const id = providerId(row), state = entries.get(id)?.state;
    return submitting.has(id) ? "正在提交…" : state === "queued" ? "已排队" : state === "running" ? "检测中" : "";
  };
  async function submit(rows: (Target & Pick<Channel, "model">)[], manual = false, report = true) {
    const targets = [...new Map(rows.filter(row => row.source_id && row.model === model).map(row => [providerId(row), row])).values()]
      .filter(row => !active.current.has(providerId(row)) && !pending(row))
      .map(({ source_id, provider }) => ({ source_id, provider }));
    if (!enabled || query.isError || query.isPending || !targets.length || targets.length > modelQualityBatchLimit) return;
    for (const target of targets) active.current.add(providerId(target));
    setSubmitting(new Set(active.current));
    if (report) setNotice(undefined);
    try {
      await client.cancelQueries({ queryKey: key });
      const receipt = await controlRequest<{ queued: number; skipped: number }>(path, {
        method: "POST", redirect: "error", body: JSON.stringify({ targets, manual }),
      });
      if (!Number.isInteger(receipt.queued) || !Number.isInteger(receipt.skipped) ||
          receipt.queued < 0 || receipt.skipped < 0 || receipt.queued + receipt.skipped !== targets.length)
        throw Error("未收到有效的检测提交回执");
      if (report) setNotice({ text: `已提交 ${receipt.queued} 项检测${receipt.skipped ? `，跳过 ${receipt.skipped} 项停用或已排队的渠道` : ""}。` });
    } catch (error) {
      const message = `${error instanceof Error ? error.message : "检测提交失败"}。请先刷新核对检测状态，避免重复提交。`;
      if (report) setNotice({ text: message, error: true });
      else throw Error(message);
    } finally {
      await client.invalidateQueries({ queryKey: key }, { cancelRefetch: false });
      void client.invalidateQueries({ queryKey: ["quality-history"] });
      for (const target of targets) active.current.delete(providerId(target));
      setSubmitting(new Set(active.current));
    }
  }
  return { entries, results, pending, submit, notice, clearNotice: () => setNotice(undefined), reference: query.data?.reference,
    submitting: submitting.size > 0, loading: query.isPending, error: query.isError, refetch: query.refetch };
}

export type AstraQuality = ReturnType<typeof useAstraQuality>;
