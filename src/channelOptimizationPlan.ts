import { ApiError, controlRequest } from "./api";
import {
  channelProtocolLabel,
  channelProtocols,
  protocolForEngine,
} from "./channelProtocol";
import { fingerprintKey, sharedFingerprintIndex } from "./fingerprintResults";
import { customChannelsPath, directSource } from "./customChannels";
import { fingerprintVerdict, type FingerprintRecord } from "./ModelFingerprints";
import {
  optimizationTierChanges,
  tierOptimizationEvents,
} from "./channelOptimizationTiers";
import { persistentModel, validTierTime, serviceTierVerified, type ServiceTier, type ServiceTierResult } from "./serviceTierStatus";
import { billingRate, matchesBillingRateFilter } from "./billingRates";
import { boundGroups } from "./sub2apiImports";
import { isCapabilityCheckModel, isToolUseCheckModel } from "./sub2apiModels";
import type { InstalledChannel, SubImports } from "./sub2apiImports";
import {
  channelMembers,
  configuredUpstreamModelChecks,
  configuredQualityResult,
} from "./channelManagement";
import type {
  ConfiguredCheck,
  ManagedChannel,
  ManagementRow,
} from "./channelManagement";
import type { SubAccount, SubTarget } from "./Sub2apiChecks";
import type { Routes } from "./channelRouteData";
import type { SubFilters } from "./sub2apiPreferences";
import {
  modelChecks,
  modelIsDefaultSelected,
  modelMatchStatus,
  groupQualityResult,
} from "./sub2apiResults";
import type { SubModelCheck } from "./sub2apiResults";
import { assessPrice, matchesPriceFilter } from "./sub2apiPriceCheck";
import { toolUseModels } from "./toolUse";
import type { ToolUseResult, ToolUseModel } from "./toolUse";
import type { CompactionResult } from "./SubCompaction";
import type { ModelPrice } from "./types";

export const optimizationEvents = [
  { id: "add", label: "新增可用模型" },
  { id: "first-import", label: "首次接入新渠道" },
  { id: "legacy", label: "升级旧版默认协议" },
  { id: "protocol", label: "按检测协议接入模型" },
  { id: "protocol-switch", label: "切换已接入模型的协议" },
  { id: "tool", label: "关闭不支持的 Tool use 请求" },
  { id: "compaction", label: "关闭不支持的远程压缩请求" },
  { id: "persistent", label: "关闭不支持的持续模式请求" },
  ...tierOptimizationEvents,
] as const;
export type RequestCapability = "tool" | "compaction" | "persistent";
export const capabilityLabels: Record<RequestCapability, string> = { tool: "Tool use", compaction: "远程压缩", persistent: "持续模式" };
export type OptimizationEvent = (typeof optimizationEvents)[number]["id"];
// First imports append new routes. They never need model or protocol edits on
// existing bindings, but do need the full fingerprint checks for new groups.
export function preservesExistingRoutes(event: OptimizationEvent) {
  return ["first-import", "tool", "persistent", "compaction", "fast-remove", "ultrafast-remove"].includes(event);
}
export type OptimizationScopeRow = Pick<ManagementRow, "id" | "configured" | "custom_channel"> & {
  account: Pick<SubAccount, "id">;
  target: Pick<SubTarget, "group_id">;
  first_import?: boolean;
};

export interface OptimizationDestination {
  source_id: string;
  source_name: string;
  api_key_id: string;
  key_prefix: string;
  key_position: number;
}

export interface OptimizationSnapshot {
  rows: OptimizationScopeRow[];
  accounts: SubAccount[];
  inventory: ManagedChannel[];
  imports: SubImports;
  routes: Record<string, Routes>;
  checks: ConfiguredCheck[];
  fingerprints?: FingerprintRecord[];
  fingerprintReference?: string;
  importDestinations?: OptimizationDestination[];
  prices: ModelPrice[];
  filters: SubFilters;
}
export interface OptimizationBinding {
  customId?:string;
  id: string;
  source: string;
  sourceName: string;
  key: string;
  keyPosition: number;
  provider: string;
  name: string;
  installed?: InstalledChannel;
  native?: ManagedChannel;
  current: Record<string, string>;
  revision: string;
  engine?: string;
  engineMode?: string;
  protocol?: string;
  engineOrigin?: string;
  legacyEngineEligible?: boolean;
  firstImport?: { account: string; group: number };
}
export interface OptimizationChange {
  id: string;
  binding: OptimizationBinding;
  model: string;
  upstream: string;
  action:
    | "add"
    | "capability-disable"
    | "switch"
    | "migrate"
    | "first-import"
    | "tier-add"
    | "tier-remove";
  reasons: string[];
  capability?: RequestCapability;
  checkedAt: number;
  detectedProtocols?: string[];
  blockedReason?: string;
  requiresLegacyMigration?: boolean;
  splitProtocol?: string;
  reuseBinding?: OptimizationBinding;
  protocolMove?: {
    protocol: string;
    provider: string;
  };
  tier?: ServiceTier;
  tierScope?: string;
  tierEvidenceModels?: string[];
}
export interface OptimizationPlan {
  changes: OptimizationChange[];
  notes: string[];
  firstImportNotes: string[];
}
export const optimizationTarget = (change: OptimizationChange) =>
  change.reuseBinding ?? change.binding;
const providerID = (source: string, provider: string) =>
  JSON.stringify([source, provider]);
const bindingID = (source: string, key: string, provider: string) =>
  JSON.stringify([source, key, provider]);
const protocolRoot = (provider: string) =>
  provider.replace(/--(?:responses|messages|gemini|chat)$/, "");
const protocolSibling = (provider: string, protocol: string) =>
  `${protocolRoot(provider)}--${protocol}`;

// A configured provider only counts as joined when an actual caller key routes
// to it (or its key-owned copy). An unreadable source is never "not joined".
export function managementJoinState(
  row: OptimizationScopeRow,
  imports: SubImports | undefined,
  routes: Record<string, Routes>,
): "joined" | "unjoined" | "unknown" {
  if (!imports) return "unknown";
  const members = row.configured
    ? channelMembers(row.configured)
    : imports.data.filter((i) =>
        boundGroups(i).some(
          (g) =>
            g.account_id === row.account.id &&
            g.group_id === row.target.group_id,
        ),
      );
  if (
    members.some(
      (m) => m.kind !== "configured" && !!m.api_key_id && m.models.length > 0,
    )
  )
    return "joined";
  let unknown = !!imports.unavailable_sources?.length;
  for (const member of members) {
    const data = routes[member.source_id];
    if (
      data?.data.some(
        (r) =>
          r.api_key_id &&
          (r.provider === member.provider ||
            r.origin_provider === member.provider),
      )
    )
      return "joined";
    unknown ||=
      !data ||
      !!data.unavailable_keys?.length ||
      data.snapshot_consistent === false;
  }
  return unknown ? "unknown" : "unjoined";
}

interface Evidence {
  check: SubModelCheck;
  tool?: ToolUseModel;
  compaction?: CompactionResult;
  compactionState?: string;
  degraded: boolean;
  target?: SubTarget;
  accountId?: string;
  canAdd: boolean;
  qualityVerdict?: string;
  fingerprint?: FingerprintRecord;
}
const running = (state?: string) => state === "queued" || state === "running";
function siteTool(
  target: SubTarget | undefined,
  model: string,
): ToolUseModel | undefined {
  const saved = toolUseModels(target?.tool_use).find((c) => c.model === model);
  if (isToolUseCheckModel(model) && saved?.result?.status === "not_applicable")
    return undefined;
  return running(target?.tool_use_state)
    ? { model, state: target!.tool_use_state!, result: saved?.result }
    : saved;
}
function evidenceFor(
  binding: OptimizationBinding,
  upstream: string,
  snapshot: OptimizationSnapshot,
  fingerprints: Map<string, FingerprintRecord>,
): Evidence[] {
  const siteGroups = boundGroups(binding.installed || binding.native);
  const targets = siteGroups.map((group) =>
    snapshot.accounts
      .find((a) => a.id === group.account_id)
      ?.targets.find((t) => t.group_id === group.group_id),
  );
  if (!binding.native)
    return targets.map((target, i) => ({
      target,
      accountId: siteGroups[i]?.account_id,
      canAdd:
        !!target?.active &&
        !!target.key_id &&
        !running(
          snapshot.accounts.find((a) => a.id === siteGroups[i]?.account_id)
            ?.state,
        ),
      qualityVerdict: target ? groupQualityResult(target)?.verdict : undefined,
      check: target
        ? modelChecks(target).find((c) => c.model === upstream) || {
            model: upstream,
            state: "idle",
            message: "",
            result: null,
          }
        : { model: upstream, state: "idle", message: "", result: null },
      fingerprint: fingerprints.get(
        fingerprintKey({
          account_id: siteGroups[i].account_id,
          group_id: siteGroups[i].group_id,
          model: upstream,
        }),
      ),
      tool: siteTool(target, upstream),
      compaction: target?.compaction,
      compactionState: target?.compaction_state,
      degraded:
        upstream === "gpt-6-astra" &&
        !!target &&
        groupQualityResult(target)?.verdict === "fail",
    }));
  const member = binding.native;
  const fingerprintTarget = fingerprintKey({
    source_id: member.source_id,
    provider: member.provider,
    model: upstream,
  });
  // A different caller-key copy or credential must not inherit a removal.
  const fingerprint =
    binding.provider === member.provider &&
    (member.model_mappings?.[upstream] || upstream) === upstream
      ? fingerprints.get(fingerprintTarget)
      : undefined;
  const native = snapshot.checks.filter(
    (c) =>
      c.source_id === member.source_id &&
      c.provider === member.provider &&
      (c.fingerprint || "") === (member.probe_fingerprint || ""),
  );
  const toolCandidates = native
    .filter((c) => c.kind === "tool-use")
    .flatMap((c) =>
      c.model
        ? [
            {
              model: member.model_mappings?.[c.model] || c.model,
              state: c.state,
              result: c.result as ToolUseResult | null,
            },
          ]
        : toolUseModels(c.result as ToolUseResult | undefined).map((entry) => ({
            ...entry,
            model: member.model_mappings?.[entry.model] || entry.model,
            state: running(c.state) ? c.state : entry.state,
          })),
    )
    .filter((c) => c.model === upstream);
  const directTool = toolCandidates.sort(
    (a, b) =>
      Number(running(b.state)) - Number(running(a.state)) ||
      (b.result?.checked_at || 0) - (a.result?.checked_at || 0),
  )[0];
  const directCompaction = native
    .filter(
      (c) =>
        c.kind === "compaction" &&
        (c.result as CompactionResult | null)?.model === upstream,
    )
    .sort(
      (a, b) => (b.result?.checked_at || 0) - (a.result?.checked_at || 0),
    )[0];
  // Evaluate every bound key group, not a presentation row merged across sources.
  return (targets.length ? targets : [undefined]).map((target, i) => {
    const scoped: ManagedChannel = {
      ...member,
      kind: "configured",
      binding_status: "matched",
      bound_keys: siteGroups[i]
        ? [{ ...siteGroups[i], account_name: "", base: "", remote_key_id: 0 }]
        : [],
    };
    const checks = configuredUpstreamModelChecks(
      scoped,
      snapshot.accounts,
      native,
      [upstream],
    );
    const check = checks[0];
    const savedTool = siteTool(target, upstream);
    const tool =
      directTool &&
      (running(directTool.state) ||
        (directTool.result?.checked_at || 0) >=
          (savedTool?.result?.checked_at || 0))
        ? directTool
        : savedTool;
    const compaction =
      directCompaction &&
      (directCompaction.result?.checked_at || 0) >=
        (target?.compaction?.checked_at || 0)
        ? (directCompaction.result as CompactionResult)
        : target?.compaction;
    return {
      target,
      accountId: siteGroups[i]?.account_id,
      canAdd:
        !target ||
        (!!target.active &&
          !running(
            snapshot.accounts.find((a) => a.id === siteGroups[i]?.account_id)
              ?.state,
          )),
      qualityVerdict: configuredQualityResult(scoped, snapshot.accounts, native)
        ?.verdict,
      check: { ...check, model: upstream },
      fingerprint:
        fingerprint &&
        (fingerprintKey(fingerprint) !== fingerprintTarget ||
          (!!member.probe_fingerprint &&
            fingerprint.revision === member.probe_fingerprint))
          ? fingerprint
          : undefined,
      tool,
      compaction,
      compactionState:
        compaction === target?.compaction
          ? target?.compaction_state
          : directCompaction?.state,
      degraded:
        upstream === "gpt-6-astra" &&
        configuredQualityResult(scoped, snapshot.accounts, native)?.verdict ===
          "fail",
    };
  });
}

function modelMatchesFilters(
  e: Evidence,
  filters: SubFilters,
  prices: ModelPrice[],
) {
  const c = e.check;
  const billing = billingRate(e.target, c.model);
  return (
    (!filters.accountId ||
      (filters.accountId === "__unassigned__"
        ? !e.accountId
        : filters.accountId === e.accountId)) &&
    matchesBillingRateFilter(billing, filters.maxRate) &&
    (!filters.platform || e.target?.platform === filters.platform) &&
    (!filters.quality || e.qualityVerdict === filters.quality) &&
    (!filters.minQuality ||
      (!!e.target?.history?.successful &&
        e.target.history.passed * 100 >=
          Number(filters.minQuality) * e.target.history.successful)) &&
    (!filters.minFingerprint ||
      (fingerprintVerdict(e.fingerprint)?.probability ?? -1) >= Number(filters.minFingerprint) / 100) &&
    (!filters.compaction ||
      (e.compaction?.status || "untested") === filters.compaction) &&
    (!filters.availability ||
      (filters.availability === "untested"
        ? !c.result
        : c.result?.availability.status === filters.availability)) &&
    matchesPriceFilter(filters.priceStatus, [c], prices) &&
    (!filters.modelMatch || modelMatchStatus(c) === filters.modelMatch) &&
    (!filters.toolUse ||
      (e.tool?.result?.status || "untested") === filters.toolUse)
  );
}
function fingerprintMismatch(record?: FingerprintRecord) {
  const result = record?.result;
  if (
    record?.state === "done" &&
    result?.status === "mismatch" &&
    result.decision !== "not_model" &&
    result.used_outputs >= 3
  )
    return result;
}

function faults(
  e: Evidence,
  model: string,
  prices: ModelPrice[],
): [string, string][] {
  const result: [string, string][] = [];
  if (!running(e.check.state)) {
    if (e.check.result?.availability.status === "error")
      result.push(["availability", "可用性检测失败"]);
    if (hasModelMismatch(e.check)) result.push(["match", "返回模型不匹配"]);
    if (assessPrice(e.check, prices).status === "abnormal")
      result.push(["price", "单价异常"]);
  }
  if (fingerprintMismatch(e.fingerprint))
    result.push(["fingerprint", "模型指纹不匹配"]);
  if (
    isToolUseCheckModel(model) &&
    !running(e.tool?.state) &&
    e.tool?.result?.status === "unsupported"
  )
    result.push(["tool", "不支持 Tool use"]);
  if (e.degraded && !running(e.check.state))
    result.push(["quality", "Astra 最近检测降智"]);
  if (
    isCapabilityCheckModel(model) &&
    !running(e.compactionState) &&
    e.compaction?.model === model &&
    e.compaction.status === "unsupported"
  )
    result.push(["compaction", "该模型不支持远程压缩"]);
  return result;
}

function hasModelMismatch(check: SubModelCheck) {
  const status = modelMatchStatus(check);
  return status === "mismatch" || status === "invalid";
}

function firstImportChanges(
  snapshot: OptimizationSnapshot,
  destination: OptimizationDestination,
  fingerprints: Map<string, FingerprintRecord>,
  notes: Set<string>,
): OptimizationChange[] {
  const route = snapshot.routes[destination.source_id];
  if (
    !route?.revision ||
    !route.snapshot_consistent ||
    route.unavailable_keys?.length
  )
    return [];
  const accounts = new Map(
    snapshot.accounts.map((account) => [account.id, account]),
  );
  const targets = new Map(
    snapshot.accounts.flatMap((account) =>
      account.targets.map(
        (target) =>
          [JSON.stringify([account.id, target.group_id]), target] as const,
      ),
    ),
  );
  const changes: OptimizationChange[] = [];
  for (const row of snapshot.rows) {
    if (!row.first_import || row.configured) continue;
    const id = JSON.stringify([row.account.id, row.target.group_id]);
    const account = accounts.get(row.account.id);
    const target = targets.get(id);
    if (!account || !target) continue;
    const name = [account.name, target.name].filter(Boolean).join(" / ");
    if (!target.active || !target.key_id || running(account.state)) {
      notes.add(
        `${name}：${running(account.state) ? "账号正在执行任务" : "分组或检测 Key 不可用"}，已跳过。`,
      );
      continue;
    }
    const binding: OptimizationBinding = {
      id,
      source: destination.source_id,
      sourceName: destination.source_name,
      key: destination.api_key_id,
      keyPosition: destination.key_position,
      provider: "",
      name,
      current: {},
      revision: route.revision,
      firstImport: { account: account.id, group: target.group_id },
    };
    const qualityVerdict = groupQualityResult(target)?.verdict;
    const before = changes.length;
    const skipped = new Map<string, string[]>();
    const skip = (reason: string, model: string) => {
      const models = skipped.get(reason);
      if (models) models.push(model);
      else skipped.set(reason, [model]);
    };
    for (const check of modelChecks(target)) {
      const model = check.model;
      if (snapshot.filters.model && model !== snapshot.filters.model) continue;
      if (check.state !== "done" || !modelIsDefaultSelected(check)) {
        if (check.result || snapshot.filters.model)
          skip("没有完整的可用检测结果", model);
        continue;
      }
      const record = fingerprints.get(
        fingerprintKey({
          account_id: account.id,
          group_id: target.group_id,
          model,
        }),
      );
      const tool = siteTool(target, model);
      const evidence: Evidence = {
        check,
        target,
        accountId: account.id,
        canAdd: true,
        tool,
        qualityVerdict,
        compaction: target.compaction,
        compactionState: target.compaction_state,
        degraded: model === "gpt-6-astra" && qualityVerdict === "fail",
        fingerprint: record,
      };
      if (!modelMatchesFilters(evidence, snapshot.filters, snapshot.prices))
        continue;
      const problems = faults(evidence, model, snapshot.prices);
      if (
        problems.length ||
        (isToolUseCheckModel(model) &&
          (running(tool?.state) || tool?.result?.status === "error"))
      ) {
        for (const [, reason] of problems) skip(reason, model);
        if (!problems.length) skip("Tool use 检测未完成或失败", model);
        continue;
      }
      const protocol = check.result!.availability.protocol;
      if (
        !protocol ||
        !channelProtocols.some((spec) => spec.protocol === protocol)
      ) {
        skip("检测协议未确认", model);
        continue;
      }
      changes.push({
        id: JSON.stringify([
          "first-import",
          destination.source_id,
          destination.api_key_id,
          id,
          model,
        ]),
        binding,
        model,
        upstream: model,
        action: "first-import",
        reasons: ["首次接入，排在该模型现有路由末尾"],
        checkedAt: check.result!.checked_at,
        detectedProtocols: [protocol],
      });
    }
    if (skipped.size) {
      const details = [...skipped].map(
        ([reason, models]) => `${reason}（${models.join("、")}）`,
      );
      notes.add(`${name}：已跳过 ${details.join("；")}。`);
    } else if (changes.length === before)
      notes.add(`${name}：没有符合当前筛选的可用模型，已跳过。`);
  }
  return changes;
}

function directRuleChanges(snapshot:OptimizationSnapshot,events:OptimizationEvent[]){
  const changes=new Map<string,OptimizationChange>();
  for(const row of snapshot.rows){
    const channel=row.custom_channel;
    if(!channel?.revision || !channel.rules || !row.configured)continue;
    const member=channelMembers(row.configured).find(m=>m.source_id===directSource);
    if(!member?.probe_fingerprint)continue;
    const source=directSource+channel.id;
    const binding:OptimizationBinding={id:source,source,customId:channel.id,sourceName:"渠道资料",key:"",keyPosition:0,provider:member.provider,name:channel.name,revision:channel.revision,current:{}};
    for(const check of snapshot.checks){
      if(check.source_id!==directSource || check.provider!==member.provider || check.state!=="done" || check.fingerprint!==member.probe_fingerprint || (snapshot.filters.model && snapshot.filters.model!==check.model)) continue;
      const rule=check.kind==="tool-use"?"tool":check.kind;
      if(rule==="model"||rule==="availability"||!channel.rules[rule])continue;
      const event=rule==="fast"||rule==="ultrafast"?`${rule}-remove` as const:rule;
      const result=check.result as ServiceTierResult|null;
      if(!events.includes(event)||!result || !validTierTime(result.checked_at) || (result.status!=="unsupported" && result.status!=="not_honored"))continue;
      if((rule==="fast"||rule==="ultrafast"||rule==="persistent") && result.binding!==member.probe_fingerprint)continue;
      if((rule==="fast"||rule==="ultrafast") && member.models.some(model=>!snapshot.checks.some(other=>{
        const observed=other.result as ServiceTierResult|null;
        return other.source_id===directSource && other.provider===member.provider && other.fingerprint===member.probe_fingerprint &&
          other.kind===rule && other.model===model && other.state==="done" && observed?.binding===member.probe_fingerprint &&
          validTierTime(observed?.checked_at) && !serviceTierVerified(observed,rule) && (observed?.status==="unsupported"||observed?.status==="not_honored");
      })))continue;
      const id=JSON.stringify([source,rule]);
      const detail=`${check.model} · ${result.status==="unsupported"?"不支持":"请求参数未生效"}`;
      const existing=changes.get(id);
      if(existing){existing.reasons.push(detail);continue;}
      const base={id,binding,reasons:[detail],checkedAt:result.checked_at};
      if(rule==="fast"||rule==="ultrafast")changes.set(id,{...base,model:rule,upstream:rule,action:"tier-remove",tier:rule});
      else changes.set(id,{...base,model:"",upstream:"",action:"capability-disable",capability:rule});
    }
  }
  return [...changes.values()];
}

export function buildOptimizationPlan(
  snapshot: OptimizationSnapshot,
  events: OptimizationEvent[],
  destination?: OptimizationDestination,
  keyLabel: (source: string, key: string, position: number) => string =
    (_source, _key, position) => position ? `Key ${position}` : "全部 Key",
): OptimizationPlan {
  const notes = new Set<string>(),
    changes: OptimizationChange[] = [];
  const capabilityChanges = new Map<string, OptimizationChange>();
  const firstImportNotes = new Set<string>();
  const preserveRoutes = events.every(preservesExistingRoutes);
  const importTarget = events.includes("first-import") ? destination : undefined;
  const fingerprints = preserveRoutes && !importTarget && !snapshot.filters.minFingerprint
    ? new Map<string, FingerprintRecord>() : sharedFingerprintIndex(
    (snapshot.fingerprints || []).map((record) =>
      snapshot.fingerprintReference &&
      record.result?.reference_commit !== snapshot.fingerprintReference
        ? { ...record, result: null }
        : record,
    ),
    snapshot.inventory,
    [],
    snapshot.imports.data,
    snapshot.imports.unavailable_sources,
  );
  // Preserve the original first inventory match and candidate iteration
  // order. boundGroups already collapses duplicate keys for a single import.
  const inventory = new Map<string, ManagedChannel>();
  for (const member of snapshot.inventory) {
    const key = providerID(member.source_id, member.provider);
    if (!inventory.has(key)) inventory.set(key, member);
  }
  const byGroup = new Map<string, InstalledChannel[]>();
  for (const installed of snapshot.imports.data) {
    for (const group of boundGroups(installed)) {
      const key = JSON.stringify([group.account_id, group.group_id]);
      const matches = byGroup.get(key);
      if (matches) matches.push(installed);
      else byGroup.set(key, [installed]);
    }
  }
  const allowedNative = new Map<string, ManagedChannel>();
  const allowedSite = new Map<string, InstalledChannel>();
  for (const row of snapshot.rows) {
    if (row.configured)
      for (const member of channelMembers(row.configured).filter(m=>m.source_id!==directSource))
        allowedNative.set(
          providerID(member.source_id, member.provider),
          member,
        );
    else
      for (const installed of byGroup.get(JSON.stringify([row.account.id, row.target.group_id])) ?? []) {
        if (installed.kind === "configured") {
          const member = inventory.get(providerID(installed.source_id, installed.provider));
          if (member)
            allowedNative.set(
              providerID(member.source_id, member.provider),
              member,
            );
        } else
          allowedSite.set(
            bindingID(
              installed.source_id,
              installed.api_key_id,
              installed.provider,
            ),
            installed,
          );
      }
  }
  const sources = new Set(
    [...allowedNative.values(), ...allowedSite.values()].map(
      (m) => m.source_id,
    ),
  );
  for (const source of sources) {
    const routes = snapshot.routes[source];
    if (
      !routes?.revision ||
      !routes.snapshot_consistent ||
      routes.unavailable_keys?.length ||
      !routes.manageable ||
      !routes.atomic_batch ||
      !routes.optimize_batch
    ) {
      notes.add(
        `${[...allowedNative.values(), ...allowedSite.values()].find((m) => m.source_id === source)?.source_name || source}：路由快照不完整或优化能力尚未就绪，已跳过。`,
      );
      continue;
    }
    const bindings = new Map<string, OptimizationBinding>();
    const splitClaims = new Map<string, string>();
    const routesByBinding = new Map<string, Routes["data"]>();
    const occupiedProviders = new Set([
      ...snapshot.imports.data
        .filter((item) => item.source_id === source)
        .map((item) => item.provider),
      ...routes.data.map((route) => route.provider),
    ]);
    for (const route of routes.data) {
      const id = bindingID(source, route.api_key_id, route.provider);
      const routeRows = routesByBinding.get(id);
      if (routeRows) routeRows.push(route);
      else routesByBinding.set(id, [route]);
      const installed = allowedSite.get(id);
      const native = allowedNative.get(
        providerID(source, route.origin_provider || route.provider),
      );
      if (!installed && !native) continue;
      const binding = bindings.get(id) || {
        id,
        source,
        sourceName: (installed || native)!.source_name,
        key: route.api_key_id,
        keyPosition: route.key_position,
        provider: route.provider,
        name: (installed || native)!.name,
        native: installed ? undefined : native,
        installed,
        current: {},
        revision: routes.revision,
      };
      binding.current[route.model] = route.upstream_model || route.model;
      bindings.set(id, binding);
    }
    // Resolve every binding before suggesting changes. A sibling can appear
    // after the original channel in the caller-key catalog.
    const validBindings = new Map<string, OptimizationBinding>();
    for (const binding of bindings.values()) {
      // Site checks cannot establish model health at another upstream.
      if (binding.installed?.site_address_mismatch) {
        notes.add(
          `${binding.name} · ${binding.sourceName} · ${keyLabel(binding.source, binding.key, binding.keyPosition)}：已接入。路由上游与站点账号地址无法匹配，已跳过基于站点检测的模型和协议优化。`,
        );
        continue;
      }
      const routeRows = routesByBinding.get(binding.id)!;
      const engines = [
        ...new Set(
          routeRows.map((r) => r.engine).filter((v): v is string => !!v),
        ),
      ];
      // The caller-key catalog is authoritative. Never infer a protocol from a
      // model name or a provider suffix; copies can have independent overrides.
      binding.engine =
        engines.length === 1
          ? engines[0]
          : engines.length
            ? undefined
            : (binding.installed || binding.native)?.engine;
      binding.engineMode =
        routeRows.find((r) => r.engine_mode)?.engine_mode ||
        (binding.installed || binding.native)?.engine_mode;
      binding.protocol = protocolForEngine(binding.engine);
      const origins = [
        ...new Set(routeRows.map((r) => r.engine_origin || "unknown")),
      ];
      binding.engineOrigin = origins.length === 1 ? origins[0] : "unknown";
      binding.legacyEngineEligible =
        !!binding.installed &&
        routes.legacy_engine_migration === true &&
        binding.engine === "gpt" &&
        binding.engineOrigin === "legacy_default";
      if (
        binding.installed &&
        (Object.keys(binding.current).length !==
          binding.installed.models.length ||
          binding.installed.models.some(
            (m) =>
              binding.current[m] !==
              (binding.installed?.model_mappings?.[m] || m),
          ))
      ) {
        notes.add(
          `${binding.name} · ${keyLabel(binding.source, binding.key, binding.keyPosition)}：模型配置已变化，已跳过，请刷新渠道管理。`,
        );
        continue;
      }
      validBindings.set(binding.id, binding);
    }
    for (const binding of validBindings.values()) {
      const enabledRules = routes.request_capabilities?.[binding.provider];
      if (preserveRoutes && !enabledRules?.tool && !enabledRules?.compaction && !enabledRules?.persistent) continue;
      const groups = boundGroups(binding.installed || binding.native);
      const migrate = binding.legacyEngineEligible && events.includes("legacy");
      if (migrate)
        changes.push({
          id: JSON.stringify([binding.id, "legacy-engine", "migrate"]),
          binding,
          model: "",
          upstream: "",
          action: "migrate",
          checkedAt: 0,
          reasons: [
            "删除旧版自动写入的 gpt，引擎改由现有 Responses 地址识别；已有模型、映射和请求顺序保留",
          ],
        });
      const names = new Set(Object.values(binding.current));
      if (!preserveRoutes) for (const g of groups)
        for (const c of modelChecks(
          snapshot.accounts
            .find((a) => a.id === g.account_id)
            ?.targets.find((t) => t.group_id === g.group_id) ||
            ({ models: [], result: null } as unknown as SubTarget),
        ))
          names.add(c.model);
      if (!preserveRoutes && binding.native)
        for (const c of snapshot.checks)
          if (
            c.source_id === source &&
            c.provider === binding.native.provider &&
            (c.kind === "model" || c.kind === "availability")
          )
            names.add(binding.native.model_mappings?.[c.model] || c.model);
      for (const upstream of names) {
        const publicModels = Object.keys(binding.current).filter(
          (m) => binding.current[m] === upstream,
        );
        const scope = snapshot.filters.model;
        if (
          scope &&
          scope !== upstream &&
          !publicModels.includes(scope) &&
          (binding.native?.model_mappings?.[scope] || scope) !== upstream
        )
          continue;
        const evidence = evidenceFor(binding, upstream, snapshot, fingerprints);
        if (
          !evidence.length ||
          !evidence.some((e) =>
            modelMatchesFilters(e, snapshot.filters, snapshot.prices),
          )
        )
          continue;
        const problems = evidence.flatMap((e) =>
          faults(e, upstream, snapshot.prices),
        );
        const filteredEvidence = evidence.filter((e) =>
          modelMatchesFilters(e, snapshot.filters, snapshot.prices),
        );
        const checkedAt = Math.max(
          0,
          ...evidence.map((e) => e.check.result?.checked_at || 0),
          ...evidence.map((e) => e.tool?.result?.checked_at || 0),
          ...evidence.map((e) => e.fingerprint?.result?.checked_at || 0),
        );
        const detectedProtocols = [
          ...new Set(
            evidence.flatMap((e) =>
              e.check.result?.availability.status === "success" &&
              e.check.result.availability.protocol
                ? [e.check.result.availability.protocol]
                : [],
            ),
          ),
        ];
        if (publicModels.length) {
          const enabled = routes.request_capabilities?.[binding.provider];
          const advise = (capability: RequestCapability, reason: string, at: number) => {
            if (!events.includes(capability) || enabled?.[capability] !== true) return;
            const id = JSON.stringify([source, binding.provider, capability]);
            const existing = capabilityChanges.get(id);
            const detail = `${upstream}：${reason}`;
            if (existing) {
              if (!existing.reasons.includes(detail)) existing.reasons.push(detail);
              existing.checkedAt = Math.max(existing.checkedAt, at);
            } else {
              capabilityChanges.set(id, {
                id, binding, action: "capability-disable", capability,
                model: "", upstream: "", reasons: [detail], checkedAt: at,
              });
            }
          };
          for (const e of filteredEvidence) {
            for (const [event, reason] of faults(e, upstream, snapshot.prices)) {
              if (event === "tool") advise(event, reason, e.tool?.result?.checked_at || 0);
              if (event === "compaction") advise(event, reason, e.compaction?.checked_at || 0);
            }
          }
          if (upstream === persistentModel && events.includes("persistent") && enabled?.persistent) {
            for (const model of publicModels) {
              const check = snapshot.checks.find(c => c.source_id === source && c.provider === binding.provider &&
                c.kind === "persistent" && c.model === model);
              const result = check?.result as ServiceTierResult | undefined;
              const scope = (binding.installed ?? binding.native)?.service_tier_scope;
              if (scope && check?.fingerprint === scope && check.state === "done" && result?.binding && validTierTime(result.checked_at) &&
                (result.status === "unsupported" || result.status === "not_honored"))
                advise("persistent", result.status === "unsupported" ? "持续模式不受支持" : "持续模式参数未生效", result.checked_at);
            }
          }
        }
        if (preserveRoutes) continue;
        const canConnect =
          !problems.length &&
          evidence.every(
            (e) =>
              modelMatchesFilters(e, snapshot.filters, snapshot.prices) &&
              e.canAdd &&
              e.check.state === "done" &&
              modelIsDefaultSelected(e.check) &&
              (!isToolUseCheckModel(upstream) ||
                (!running(e.tool?.state) &&
                  e.tool?.result?.status !== "error")),
          );
        if (!canConnect) continue;
        const effectiveProtocol = migrate ? "responses" : binding.protocol;
        const conflicting =
          !!binding.installed &&
          !!effectiveProtocol &&
          detectedProtocols.some((protocol) => protocol !== effectiveProtocol);
        const detected =
          detectedProtocols.length === 1 &&
          channelProtocols.find((p) => p.protocol === detectedProtocols[0]);
        const switching = publicModels.length > 0;
        if (
          switching
            ? !events.includes("protocol-switch") ||
              !routes.optimize_protocol_moves ||
              !conflicting
            : !events.includes("add") ||
              Object.hasOwn(binding.current, upstream)
        )
          continue;
        for (const model of switching ? publicModels : [upstream]) {
          if (switching && scope && scope !== upstream && scope !== model)
            continue;
          let splitProtocol: string | undefined;
          let reuseBinding: OptimizationBinding | undefined;
          let protocolMove: OptimizationChange["protocolMove"];
          let conflictDetail = "请在添加到渠道中按协议拆分";
          if (
            switching &&
            (binding.engineMode !== "auto" ||
              binding.engineOrigin === "user_override")
          )
            conflictDetail = "当前接入使用显式配置或人工覆盖，不能自动切换";
          if (
            conflicting &&
            detected &&
            (switching || events.includes("protocol")) &&
            routes.optimize_extended &&
            routes.legacy_engine_migration &&
            binding.installed?.manageable &&
            binding.engineMode === "auto" &&
            binding.engineOrigin !== "user_override"
          ) {
            const root = protocolRoot(binding.provider);
            const sibling = protocolSibling(
              binding.provider,
              detected.protocol,
            );
            const siblingID = bindingID(source, binding.key, sibling);
            const rootID = bindingID(source, binding.key, root);
            const compatible = [siblingID, rootID]
              .map((id) => validBindings.get(id))
              .filter(
                (target): target is OptimizationBinding =>
                  !!target?.installed?.manageable &&
                  target.id !== binding.id &&
                  target.installed.account_id ===
                    binding.installed!.account_id &&
                  target.installed.group_id === binding.installed!.group_id &&
                  (target.legacyEngineEligible &&
                  events.includes("legacy") &&
                  (!switching || target.current[model] !== upstream)
                    ? "responses"
                    : target.protocol) === detected.protocol,
              );
            // Match normal additions: do not add another public name for an
            // upstream already served, or replace an existing alias.
            if (
              !switching &&
              compatible.some((target) =>
                Object.values(target.current).includes(upstream),
              )
            )
              continue;
            reuseBinding =
              (switching
                ? compatible.find(
                    (target) => target.current[model] === upstream,
                  )
                : undefined) ??
              compatible.find(
                (target) => !Object.hasOwn(target.current, model),
              );
            if (compatible.length && !reuseBinding) {
              conflictDetail = "目标协议接入已使用同名模型，不能覆盖现有映射";
            } else if (
              !reuseBinding &&
              (occupiedProviders.has(sibling) ||
                (rootID !== binding.id &&
                  (allowedSite.get(rootID)?.protocol === detected.protocol ||
                    routesByBinding
                      .get(rootID)
                      ?.some(
                        (r) =>
                          protocolForEngine(r.engine) === detected.protocol,
                      ))))
            ) {
              conflictDetail =
                "无法确认已有目标协议接入的完整配置，请刷新渠道管理";
            } else if (
              !reuseBinding &&
              splitClaims.has(siblingID) &&
              splitClaims.get(siblingID) !== binding.id
            ) {
              conflictDetail = "已在同一 Key 的另一接入中列出该协议变更";
            } else if (!reuseBinding) {
              splitClaims.set(siblingID, binding.id);
              splitProtocol = detected.protocol;
            }
            if (switching && (reuseBinding || splitProtocol))
              protocolMove = {
                protocol: detected.protocol,
                provider: reuseBinding?.provider || sibling,
              };
          }
          changes.push({
            id: JSON.stringify([binding.id, model]),
            binding,
            model,
            upstream,
            action: switching ? "switch" : "add",
            reasons: [
              switching
                ? reuseBinding
                  ? "移除该模型的旧协议路由，复用同一 Key 的目标接入"
                  : splitProtocol
                    ? "为该模型建立检测通过的协议路由，同时移除旧路由"
                    : "检测通过的协议与当前接入不同"
                : reuseBinding
                  ? "新增到同一 Key 下已有的协议接入；保留原协议和现有模型"
                  : splitProtocol
                    ? "按检测协议自动创建接入；保留原协议和现有模型"
                    : "检测可用，未发现单价、模型匹配、指纹或能力异常",
            ],
            checkedAt,
            detectedProtocols,
            requiresLegacyMigration: reuseBinding
              ? !!reuseBinding.legacyEngineEligible && events.includes("legacy")
              : !!migrate && !splitProtocol && !switching,
            splitProtocol,
            reuseBinding,
            protocolMove,
            blockedReason: binding.installed
              ? !binding.protocol
                ? "当前渠道协议未确认，请刷新或检查渠道配置"
                : !detectedProtocols.length
                  ? "检测未记录上游协议，请先重新检测该模型"
                  : conflicting && !splitProtocol && !reuseBinding
                    ? `协议冲突：当前 ${channelProtocolLabel(binding.protocol)}，检测 ${detectedProtocols.map(channelProtocolLabel).join(" / ")}；${conflictDetail}`
                    : undefined
              : undefined,
          });
        }
      }
    }
  }
  // Prefer the selectable suggestion on the original conflict card over a
  // second copy on the destination card. One model write, one selection.
  const additions = new Map<string, OptimizationChange>();
  const destinationID = (c: OptimizationChange) => {
    const b = c.binding;
    const provider =
      c.protocolMove?.provider ??
      (c.splitProtocol
        ? protocolSibling(b.provider, c.splitProtocol)
        : optimizationTarget(c).provider);
    return JSON.stringify([bindingID(b.source, b.key, provider), c.model]);
  };
  for (const change of changes) {
    if (
      (change.action !== "add" && change.action !== "switch") ||
      change.blockedReason
    )
      continue;
    const id = destinationID(change);
    const prev = additions.get(id);
    if (
      !prev ||
      (prev.action !== "switch" &&
        (change.action === "switch" ||
          (change.reuseBinding && !prev.reuseBinding)))
    )
      additions.set(id, change);
  }
  return {
    changes: [
      ...changes.filter(
        (c) =>
          (c.action !== "add" && c.action !== "switch") ||
          !!c.blockedReason ||
          additions.get(destinationID(c)) === c,
      ),
      ...capabilityChanges.values(),
      ...directRuleChanges(snapshot,events),
      ...optimizationTierChanges(snapshot, events),
      ...(importTarget
        ? firstImportChanges(snapshot, importTarget, fingerprints, firstImportNotes)
        : []),
    ],
    notes: [...notes],
    firstImportNotes: [...firstImportNotes],
  };
}

// Derive final memberships first, preserve surviving order, append additions.
// Only selected changes enter the request; aliases and unrelated models survive.
export function optimizationRequests(
  changes: OptimizationChange[],
  routes: Record<string, Routes>,
) {
  const blocked = changes.find((c) => c.blockedReason);
  if (blocked)
    throw Error(
      `${blocked.binding.name} · ${blocked.model}：${blocked.blockedReason}`,
    );
  const bindings = new Map<
    string,
    {
      binding: OptimizationBinding;
      models: Record<string, string>;
      migrate: boolean;
      splitProtocols: Record<string, string>;
    }
  >();
  const migrations = new Set(
    changes.filter((c) => c.action === "migrate").map((c) => c.binding.id),
  );
  const membership = (target: OptimizationBinding) => {
    const item = bindings.get(target.id) || {
      binding: target,
      models: { ...target.current },
      migrate: migrations.has(target.id),
      splitProtocols: {},
    };
    bindings.set(target.id, item);
    return item;
  };
  for (const c of changes) {
    if (c.capability || c.tier || c.binding.firstImport) continue;
    const target = optimizationTarget(c);
    if (c.requiresLegacyMigration && !migrations.has(target.id))
      throw Error(`${target.name}：请同时勾选旧版默认协议升级`);
    const item = membership(target);
    if (c.action === "add") {
      item.models[c.model] = c.upstream;
      if (c.splitProtocol) item.splitProtocols[c.model] = c.splitProtocol;
    } else if (c.action === "switch") {
      if (!c.protocolMove || (!c.splitProtocol && !c.reuseBinding))
        throw Error("目标协议未确认，请重新读取优化预览");
      if (c.splitProtocol) {
        item.splitProtocols[c.model] = c.splitProtocol;
      } else {
        delete membership(c.binding).models[c.model];
        item.models[c.model] = c.upstream;
      }
    }
  }
  const orders = new Map<string, string[]>();
  const orderID = (source: string, key: string, model: string) =>
    JSON.stringify([source, key, model]);
  for (const [source, data] of Object.entries(routes)) {
    for (const [key, assignments] of Object.entries(data.route_orders || {}))
      for (const [model, providers] of Object.entries(assignments))
        orders.set(orderID(source, key, model), [...providers]);
    for (const r of data.data) {
      if (Object.hasOwn(data.route_orders?.[r.api_key_id] || {}, r.model)) continue;
      const id = orderID(source, r.api_key_id, r.model),
        list = orders.get(id) || [];
      if (!list.includes(r.provider)) list.push(r.provider);
      orders.set(id, list);
    }
  }
  for (const c of changes) {
    if (!c.protocolMove) continue;
    const b = c.binding;
    const id = orderID(b.source, b.key, c.model);
    const list = orders.get(id);
    if (!list?.includes(b.provider) && !Object.hasOwn(routes[b.source]?.route_orders?.[b.key] || {}, c.model))
      throw Error("模型路由已变化，请重新读取优化预览");
    if (!list?.includes(b.provider)) continue;
    const destination = c.protocolMove.provider;
    orders.set(
      id,
      list.includes(destination)
        ? list.filter((p) => p !== b.provider)
        : list.map((p) => (p === b.provider ? destination : p)),
    );
  }
  for (const { binding: b, models, splitProtocols } of bindings.values())
    for (const model of Object.keys(b.current))
      if (!Object.hasOwn(models, model) || splitProtocols[model]) {
        const id = orderID(b.source, b.key, model);
        const order = orders.get(id) || [];
        orders.set(id, splitProtocols[model]
          ? order.map(p => p === b.provider ? protocolSibling(p, splitProtocols[model]) : p)
          : order.filter(p => p !== b.provider));
      }
  for (const { binding: b, models, splitProtocols } of bindings.values())
    for (const model of Object.keys(models)) {
      const id = orderID(b.source, b.key, model),
        list = orders.get(id) || [];
      const provider = splitProtocols[model]
        ? protocolSibling(b.provider, splitProtocols[model])
        : b.provider;
      if (!list.includes(provider)) list.push(provider);
      orders.set(id, list);
    }
  type Request = {
    revision: string;
    part: "optimize" | "optimize_protocol" | "optimize_import";
    first_import_key?: string;
    first_imports?: {
      account_id: string;
      group_id: number;
      models: Record<string, string>;
    }[];
    protocol_moves?: {
      api_key_id: string;
      from_provider: string;
      to_provider: string;
      model: string;
      protocol: string;
    }[];
    capability_disables?: { provider: string; capability: RequestCapability }[];
    tier_choices?: {
      provider: string;
      scope: string;
      tier: ServiceTier;
      enabled: boolean;
      evidence_models: string[];
    }[];
    targets: {
      api_key_id: string;
      provider: string;
      account_id?: string;
      group_id?: number;
      origin_provider?: string;
      current: Record<string, string>;
      models: Record<string, string>;
      positions: Record<string, number>;
      migrate_legacy_engine?: boolean;
      split_protocols?: Record<string, string>;
    }[];
  };
  const requests = new Map<string, Request>();
  for (const {
    binding: b,
    models,
    migrate,
    splitProtocols,
  } of bindings.values()) {
    const request: Request = requests.get(b.source) || {
      revision: b.revision,
      part: "optimize" as const,
      targets: [],
    };
    if (request.revision !== b.revision)
      throw Error("来源配置版本不一致，请重新分析");
    request.targets.push({
      api_key_id: b.key,
      provider: b.provider,
      ...(b.installed
        ? { account_id: b.installed.account_id, group_id: b.installed.group_id }
        : { origin_provider: b.native!.provider }),
      current: b.current,
      ...(migrate &&
      !Object.keys(splitProtocols).length &&
      Object.keys(models).length
        ? { migrate_legacy_engine: true }
        : {}),
      ...(Object.keys(splitProtocols).length
        ? { split_protocols: splitProtocols }
        : {}),
      models,
      positions: Object.fromEntries(
        Object.keys(models).map((model) => [
          model,
          (orders.get(orderID(b.source, b.key, model)) || []).indexOf(
            splitProtocols[model]
              ? protocolSibling(b.provider, splitProtocols[model])
              : b.provider,
          ) + 1,
        ]),
      ),
    });
    requests.set(b.source, request);
  }
  for (const c of changes) {
    if (!c.protocolMove) continue;
    const request = requests.get(c.binding.source)!;
    // Older backends must reject a switch rather than apply only its removal.
    request.part = "optimize_protocol";
    (request.protocol_moves ??= []).push({
      api_key_id: c.binding.key,
      from_provider: c.binding.provider,
      to_provider: c.protocolMove.provider,
      model: c.model,
      protocol: c.protocolMove.protocol,
    });
  }
  for (const change of changes) {
    if (!change.tier || !change.tierScope || !change.tierEvidenceModels?.length)
      continue;
    const b = change.binding;
    const membership = bindings.get(b.id);
    if (
      membership &&
      !Object.keys(membership.models).some(
        (model) => !membership.splitProtocols[model],
      )
    )
      throw Error(
        `${b.name}：所选变更会移除原接入，请取消该接入的档位变更后继续`,
      );
    if (
      membership &&
      change.action === "tier-add" &&
      !change.tierEvidenceModels.some(
        (model) =>
          membership.models[model] === b.current[model] &&
          !!b.current[model] &&
          !membership.splitProtocols[model],
      )
    )
      throw Error(
        `${b.name}：已验证档位的模型将离开原接入，请取消该接入的档位变更`,
      );
    const request: Request = requests.get(b.source) || {
      revision: b.revision,
      part: "optimize" as const,
      targets: [],
    };
    if (request.revision !== b.revision)
      throw Error("来源配置版本不一致，请重新分析");
    (request.tier_choices ??= []).push({
      provider: b.provider,
      scope: change.tierScope,
      tier: change.tier,
      enabled: change.action === "tier-add",
      evidence_models: change.tierEvidenceModels,
    });
    requests.set(b.source, request);
  }
  for (const { binding: b, capability } of changes) {
    if (!capability) continue;
    const request: Request = requests.get(b.source) ?? { revision: b.revision, part: "optimize", targets: [] };
    if (request.revision !== b.revision)
      throw Error("来源配置版本不一致，请重新分析");
    (request.capability_disables ??= []).push({ provider: b.provider, capability });
    requests.set(b.source, request);
  }
  const firstImports = new Map<
    string,
    NonNullable<Request["first_imports"]>[number]
  >();
  for (const change of changes) {
    const b = change.binding;
    if (!b.firstImport) continue;
    const protocol = change.detectedProtocols?.[0];
    const request: Request = requests.get(b.source) || {
      revision: b.revision,
      part: "optimize_import",
      targets: [],
    };
    if (
      !protocol ||
      request.revision !== b.revision ||
      (request.first_import_key && request.first_import_key !== b.key)
    )
      throw Error("首次接入的目标或检测协议已变化，请重新预览");
    const item = firstImports.get(b.id) ?? {
      account_id: b.firstImport.account,
      group_id: b.firstImport.group,
      models: Object.create(null) as Record<string, string>,
    };
    if (!firstImports.has(b.id)) (request.first_imports ??= []).push(item);
    firstImports.set(b.id, item);
    item.models[change.model] = protocol;
    request.part = "optimize_import";
    request.first_import_key = b.key;
    requests.set(b.source, request);
  }
  return requests;
}
export type OptimizationProgress = "running" | "done" | "partial" | "rejected" | "error";
export type SkippedOptimizationImport = { account_id: string; group_id: number; reason: "rate_limited" };

export async function applyOptimization(
  changes: OptimizationChange[],
  routes: Record<string, Routes>,
  progress: (
    source: string,
    state: OptimizationProgress,
    message?: string,
    skipped?: SkippedOptimizationImport[],
  ) => void,
) {
  const gateway=optimizationRequests(changes.filter(c=>!c.binding.customId),routes);
  const local=new Map<string,OptimizationChange[]>();
  for(const c of changes)if(c.binding.customId) {
    if(c.blockedReason || !(c.action==="capability-disable"&&c.capability||c.action==="tier-remove"&&c.tier))throw Error("渠道资料只支持关闭请求规则");
    const group = local.get(c.binding.source);
    if (group) group.push(c);
    else local.set(c.binding.source, [c]);
  }
  await Promise.all([
    ...[...local].map(async ([source,items])=>{
      const {customId,revision}=items[0].binding;
      const disable=[...new Set(items.map(item=>item.capability||item.tier))];
      progress(source,"running");
      try {
        const receipt=await controlRequest<{changed:number}>(`${customChannelsPath}/${customId}/rules`,{method:"POST",body:JSON.stringify({disable,revision}),signal:AbortSignal.timeout(30000)},{deferManagementRefresh:true});
        if(receipt?.changed!==disable.length)throw Error("未取得完整回执，请刷新核对");
        progress(source,"done");
      }catch(error){progress(source,error instanceof ApiError && error.status===409?"rejected":"error",error instanceof Error?error.message:"保存结果未知，请重新读取");}
    }),
    ...[...gateway].map(async ([source, body]) => {
      progress(source, "running");
      try {
        const result = await controlRequest<{
          revision: string;
          tier_changes?: number;
          capability_changes?: number;
          protocol_moves?: number;
          first_imports?: number;
          skipped_first_imports?: SkippedOptimizationImport[];
        }>(
          `/v1/sources/${encodeURIComponent(source)}/channel-batch`,
          {
            method: "POST",
            signal: AbortSignal.timeout(120000),
            body: JSON.stringify(body),
          },
          { backgroundChannelAdd: true, deferManagementRefresh: true },
        );
        if (!result.revision) throw Error("未取得应用版本，请刷新核对实际结果");
        const skipped = result.skipped_first_imports ?? [];
        const importId = (item: { account_id: string; group_id: number }) =>
          JSON.stringify([item.account_id, item.group_id]);
        const imports = new Set(body.first_imports?.map(importId));
        if (!Array.isArray(skipped) || skipped.some(item =>
          item?.reason !== "rate_limited" || !imports.delete(importId(item)),
        ) || (body.first_imports?.length && result.first_imports !== imports.size))
          throw Error("首次接入未收到完整回执，请刷新核对实际结果");
        if (
          body.protocol_moves?.length &&
          result.protocol_moves !== body.protocol_moves.length
        )
          throw Error("协议切换未收到完整回执，请刷新核对实际结果");
        if (
          body.tier_choices?.length &&
          result.tier_changes !== body.tier_choices.length
        )
          throw Error("档位变更未收到完整回执，请刷新核对实际结果");
        if (body.capability_disables?.length && result.capability_changes !== body.capability_disables.length)
          throw Error("请求规则未收到完整回执，请刷新核对实际结果");
        if (skipped.length) progress(source, "partial", undefined, skipped);
        else progress(source, "done");
      } catch (e) {
        const rejected =
          e instanceof ApiError && e.code === "optimization_first_import_not_submitted";
        progress(
          source,
          rejected ? "rejected" : "error",
          e instanceof Error ? e.message : "应用未确认，请刷新核对",
        );
      }
    }),
  ]);
}
