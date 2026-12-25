import { useMemo } from "react";
import { useQuery, type QueryClient } from "@tanstack/react-query";
import { Check } from "./icons";
import { ApiError, controlRequest } from "./api";
import { channelMembers, type ConfiguredCheck, type ManagementRow } from "./channelManagement";
import type { InstalledChannel } from "./sub2apiImports";
import type { Channel } from "./types";
import { isCapabilityCheck, persistentModel, serviceTierBatchLimit, serviceTierFilterLabels, serviceTierFresh, serviceTierName, serviceTierVerified,
  type ChannelCapabilityCheck, type ServiceTierResult } from "./serviceTierStatus";

export const tierMemberKey = (member: { source_id?: string; provider: string }) =>
  JSON.stringify([member.source_id, member.provider]);
export type TierTarget = {
  source_id: string;
  provider: string;
  model: string;
  scope: string;
};
export const tierTargetKey = ({ source_id, provider, model }: Pick<TierTarget, "source_id" | "provider" | "model">) =>
  JSON.stringify([source_id, provider, model]);
export const tierPending = (c?: ConfiguredCheck) => c?.state === "queued" || c?.state === "running";
const checkKey = (kind: string, target: string) => kind + ":" + target;

export function tierIndex(checks: ConfiguredCheck[]) {
  return new Map(checks.filter(c => isCapabilityCheck(c.kind)).map(c => [
    checkKey(c.kind, JSON.stringify([c.source_id, c.provider, c.model])), c,
  ]));
}
export const tierRecord = (index: ReturnType<typeof tierIndex>, tier: ChannelCapabilityCheck, target: TierTarget) =>
  index.get(checkKey(tier, tierTargetKey(target)));

export function tierTarget(member: InstalledChannel | undefined, model: string, kind?: ChannelCapabilityCheck): TierTarget | undefined {
  if (!member?.service_tier_scope || !member.models.includes(model)) return;
  if (member.engine !== "gpt" && member.engine !== "codex") return;
  const upstream = member.model_mappings?.[model] || model;
  if (kind === "persistent" && upstream !== persistentModel) return;
  if (!/^(gpt|codex)(?:$|[._/-])/i.test(upstream)) return;
  return {source_id: member.source_id, provider: member.provider, model, scope: member.service_tier_scope};
}

export function observedTierTarget(row: Channel, member?: InstalledChannel, kind?: ChannelCapabilityCheck) {
  if (!member || row.upstream_model && row.upstream_model !== (member.model_mappings?.[row.model] || row.model)) return;
  return tierTarget(member, row.model, kind);
}

export function managementTierTargets(row: ManagementRow, imports: InstalledChannel[], model?: string, account?: string, kind?: ChannelCapabilityCheck) {
  const members = row.configured
    ? channelMembers(row.configured).filter(m => !account || m.account_id === account || m.account_ids?.includes(account) ||
        account === "__unassigned__" && !m.account_ids?.length)
    : imports.filter(m => m.kind !== "configured" && m.account_id === row.account.id && m.group_id === row.target.group_id);
  return members.flatMap(member => member.models.flatMap(name => {
    const matches = !model || model === (row.configured ? name : member.model_mappings?.[name] || name);
    const target = matches ? tierTarget(member, name, kind) : undefined;
    return target ? [target] : [];
  }));
}

export function tierResultStatus(check: ConfiguredCheck | undefined, target: TierTarget) {
  const result = check?.fingerprint === target.scope ? check.result as ServiceTierResult | null : null;
  if (serviceTierVerified(result, check?.kind)) return "supported";
  if (result?.binding && serviceTierFresh(result.checked_at) &&
      (result.status === "unsupported" || result.status === "not_honored")) return result.status;
  return tierPending(check) ? "pending" : "unknown";
}

export function observedTierStatus(tier: ChannelCapabilityCheck, row: Channel, member: InstalledChannel | undefined, index: ReturnType<typeof tierIndex>): ReturnType<typeof siteTierStatus> {
  const target = observedTierTarget(row, member, tier);
  if (!target) return;
  const check = tierRecord(index, tier, target);
  if (check?.fingerprint === target.scope && tierPending(check)) return;
  const group = tier === "persistent" ? undefined : member?.group_tier_results?.[row.model]?.[tier];
  const shared = siteTierStatus(group);
  const own = check?.fingerprint === target.scope ? check.result as ServiceTierResult | null : null;
  const ownStatus = tierResultStatus(check, target);
  if (group && shared && (ownStatus === "unknown" || ownStatus === "pending" || !own || group.checked_at > own.checked_at)) return shared;
}

export function siteTierStatus(result?: {status: string; checked_at: number}): "supported" | "unsupported" | "not_honored" | undefined {
  if (serviceTierFresh(result?.checked_at) &&
    (result?.status === "supported" || result?.status === "unsupported" || result?.status === "not_honored"))
    return result.status;
}

export function ServiceTierCell({tier, targets, index, loading, failed, siteStatuses = []}: {
  tier: ChannelCapabilityCheck; targets: TierTarget[]; index: ReturnType<typeof tierIndex>; loading?: boolean; failed?: boolean;
  siteStatuses?: NonNullable<ReturnType<typeof siteTierStatus>>[];
}) {
  if (!siteStatuses.length && targets.length > 0 && (failed || loading)) return <span className="muted">{failed ? "读取失败" : "读取中…"}</span>;
  const statuses = siteStatuses.length ? siteStatuses : targets.map(target => tierResultStatus(tierRecord(index, tier, target), target));
  const detail = siteStatuses.length ? " · 分组检测" : "";
  const verified = statuses.filter(s => s === "supported").length;
  if (verified && verified !== statuses.length)
    return <span className="positive" title={`${verified}/${statuses.length} 个渠道模型已验证支持${detail}`}>部分支持 · {verified}/{statuses.length}</span>;
  const status = statuses.length && statuses.every(s => s === statuses[0]) ? statuses[0] :
    statuses.includes("pending") ? "pending" : "unknown";
  const label = status === "pending" ? "检测中" :
    tier === "persistent" && status === "not_honored" ? "参数被改写" : serviceTierFilterLabels[status];
  return <span className={status === "supported" ? "check-status pass" : status === "unsupported" ? "negative" : "muted"}
    title={`${serviceTierName[tier]} · ${label}${detail}`}>
    {status === "supported" && <Check size={15} aria-hidden="true" />}{label}
  </span>;
}

export function useTierChecks(owner: string, enabled: boolean) {
  const query = useQuery({
    queryKey: ["service-tier-table", owner],
    queryFn: ({signal}) => controlRequest<{data: ConfiguredCheck[]}>("/v1/channel-management/checks?kind=service-tiers", {signal}),
    enabled: enabled && !!owner, retry: false, staleTime: 15000,
    refetchInterval: q => !enabled ? false : q.state.data?.data.some(tierPending) ? 3000 : 60000,
  });
  const index = useMemo(() => tierIndex(query.data?.data || []), [query.data]);
  return {index, isError: !!enabled && query.isError, isPending: !!enabled && query.isPending};
}

export function useTierMembers(owner: string, enabled: boolean) {
  const query = useQuery({
    queryKey: ["service-tier-members", owner],
    queryFn: ({signal}) => controlRequest<{data: InstalledChannel[]; unavailable_sources: string[]}>(
      "/v1/channel-management?view=service-tiers", {signal}),
    enabled: enabled && !!owner, retry: false, staleTime: 30000,
    refetchInterval: enabled ? 60000 : false,
  });
  const members = useMemo(() => new Map((query.data?.data || []).map(member => [tierMemberKey(member), member])), [query.data]);
  return {members, isError: !!enabled && query.isError, isPending: !!enabled && query.isPending,
    unavailable: query.data?.unavailable_sources || [], refetch: query.refetch};
}

export function refreshTierViews(client: QueryClient, owner: string) {
  return Promise.all([
    client.invalidateQueries({queryKey: ["service-tier-members", owner]}, {cancelRefetch: false}),
    client.invalidateQueries({queryKey: ["service-tier-table", owner]}, {cancelRefetch: false}),
    client.invalidateQueries({queryKey: ["service-tier-checks", owner]}, {cancelRefetch: false}),
    client.invalidateQueries({queryKey: ["service-tier-routing"]}, {cancelRefetch: false}),
  ]);
}

export class TierCheckSubmissionError extends Error {
  constructor(error: unknown, queued: number, confirmed: number, batchSize: number, unsent: number) {
    const rejected = error instanceof ApiError && error.status >= 400 && error.status < 500 && error.status !== 408;
    const reason = rejected ? error.message.trim() : error instanceof ApiError ? `HTTP ${error.status}` : "";
    super([
      confirmed ? `前 ${confirmed} 项已收到回执，新增排队 ${queued} 项。` : "",
      `本批 ${batchSize} 项${rejected ? "未入队" : "提交结果未确认"}${reason ? `（${reason}）` : ""}。`,
      unsent ? `后续 ${unsent} 项未提交。` : "",
      !rejected ? "请先核对检测状态，避免重复提交。" : "",
    ].filter(Boolean).join(" "));
    this.title = !rejected ? "批量检测提交结果未确认" : confirmed ? "批量检测未全部提交" : "批量检测失败";
  }
  readonly title: string;
}

export async function submitTierChecks(tier: ChannelCapabilityCheck, targets: TierTarget[], manual: boolean, refresh?: () => void) {
  let queued = 0;
  // The API limit applies to one request, not to the confirmed selection.
  for (let start = 0; start < targets.length; start += serviceTierBatchLimit) {
    const batch = targets.slice(start, start + serviceTierBatchLimit);
    try {
      const receipt = await controlRequest<{queued: number}>("/v1/channel-management/checks", {
        method: "POST", body: JSON.stringify({
          kind: tier, manual, confirmed: true, targets: batch.map(({model, scope, ...target}) =>
            ({...target, models: [model], expected_scope: scope})),
        }),
      }, {localCheckRefresh: true});
      if (!Number.isSafeInteger(receipt?.queued) || receipt.queued < 0 || receipt.queued > batch.length)
        throw Error("无效检测回执");
      queued += receipt.queued;
    } catch (error) {
      // A lost receipt might have committed; refresh, but never replay the POST.
      throw new TierCheckSubmissionError(error, queued, start, batch.length, targets.length - start - batch.length);
    } finally {
      refresh?.();
    }
  }
  return {queued};
}
