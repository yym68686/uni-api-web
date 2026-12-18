import { useMemo, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Play, ScanLine, X } from "./icons";
import { controlRequest } from "./api";
import { checkTargets, type Checks } from "./ChannelChecks";
import { detectionKey, useChannelDetection } from "./channelDetection";
import { useConfiguredChecks } from "./channelManagement";
import {
  DetectionAction,
  detectionProjectLabels,
  detectionProjects,
  useDetectionProject,
} from "./DetectionAction";
import { fingerprintKey } from "./fingerprintResults";
import { channelName, providerId } from "./format";
import {
  fingerprintBusy,
  FINGERPRINT_BATCH_LIMIT,
  type useModelFingerprints,
} from "./ModelFingerprints";
import { compactionLabels } from "./SubCompaction";
import { capabilityCheckScope, isCapabilityCheckModel, isToolUseCheckModel, toolUseCheckScope } from "./sub2apiModels";
import { toolUseLabels } from "./toolUse";
import type { Channel } from "./types";
import { Spinner } from "./ui";
import { isCapabilityCheck, serviceTierFilterLabels } from "./serviceTierStatus";
import { observedTierTarget, refreshTierViews, submitTierChecks, tierRecord, tierResultStatus,
  useTierChecks, useTierMembers, type TierTarget } from "./serviceTierTable";
import { astraQualityModels, isAstraQualityModel, isAstraQualityRow, legacyQualityModel, modelQualityBatchLimit, type AstraQualityModel } from "./modelQuality";

type Target = { source_id: string; provider: string; model: string; scope?: string };
type Fingerprints = Pick<
  ReturnType<typeof useModelFingerprints>,
  "index" | "members" | "groupRejections" | "supportedModels" | "isPending" | "isError"
>;
const pending = (state?: string) => state === "queued" || state === "running";

export function useObservedDetection(
  owner: string,
  visible: boolean,
  rows: Channel[],
  checks: Checks,
  fingerprints: Fingerprints,
  tierColumns = false,
) {
  const [project, selectProject] = useDetectionProject(
    "observation",
    owner,
    detectionProjects,
  );
  const [expanded, setExpanded] = useState(false);
  const [qualityPreference, setQualityPreference] = useState<AstraQualityModel | typeof legacyQualityModel>(legacyQualityModel);
  const [notices, setNotices] = useState(new Map<string, { text: string; error?: boolean }>());
  const [submitting, setSubmitting] = useState<Set<string>>(new Set());
  const inFlight = useRef(new Set<string>());
  const batchInFlight = useRef(new Set<string>());
  const [activeBatches, setActiveBatches] = useState(new Set<string>());
  const batchKey = JSON.stringify([owner, project]);
  function setNotice(notice?: { text: string; error?: boolean }) {
    setNotices(current => {
      const next = new Map(current);
      if (notice) next.set(batchKey, notice);
      else next.delete(batchKey);
      return next;
    });
  }
  const client = useQueryClient();
  const additional = visible && expanded && project !== "quality";
  const detection = useChannelDetection(owner, additional);
  const capability = project === "compaction" || project === "tool-use";
  const tier = isCapabilityCheck(project) ? project : undefined;
  const tierEnabled = visible && (tierColumns || (expanded && !!tier));
  const tierChecks = useTierChecks(owner, tierEnabled);
  const tierMembers = useTierMembers(owner, tierEnabled);
  const tierTargetFor = (row: Channel, kind = tier) => observedTierTarget(row, tierMembers.members.get(providerId(row)), kind);
  const configured = useConfiguredChecks(additional && capability);
  const configuredIndex = useMemo(
    () =>
      new Map(
        (configured.data?.data || []).map((check) => [
          `${check.kind}:${fingerprintKey(check)}`,
          check,
        ]),
      ),
    [configured.data],
  );
  const qualityChoices = [legacyQualityModel, ...astraQualityModels].filter(model =>
    rows.some(row => row.source_id && (model === legacyQualityModel ? !isAstraQualityRow(row) : row.model === model)));
  const qualityModel = qualityChoices.includes(qualityPreference) ? qualityPreference : qualityChoices[0] ?? legacyQualityModel;
  const astraBatch = isAstraQualityModel(qualityModel);
  const qualityCheck = isAstraQualityModel(qualityModel) ? checks.astra?.[qualityModel] : undefined;
  const qualityRows = project === "quality" ? checkTargets(rows.filter(row => astraBatch ? row.model === qualityModel : !isAstraQualityRow(row)))
    .filter(row => row.source_id && (astraBatch ? !qualityCheck?.pending(row) : !checks.pending.has(providerId(row)))) : [];

  function targetFor(row: Channel): Target | undefined {
    if (!row.source_id) return;
    if (tier) return tierTargetFor(row);
    if (project === "fingerprint") {
      if (
        fingerprints.isPending ||
        fingerprints.isError ||
        !fingerprints.supportedModels.includes(row.model)
      )
        return;
      const member = fingerprints.members.get(providerId(row));
      if (
        !member?.models.includes(row.model) ||
        (member.model_mappings?.[row.model] || row.model) !== row.upstream_model
      )
        return;
    } else if (!(project === "compaction" ? isCapabilityCheckModel(row.model) : isToolUseCheckModel(row.model))) return;
    // The existing compaction probe automatically picks a suitable model per channel.
    return {
      source_id: row.source_id,
      provider: row.provider,
      model: project === "compaction" ? "" : row.model,
    };
  }
  const entry = (target: Target) =>
    tier && target.scope ? tierRecord(tierChecks.index, tier, target as TierTarget) :
      configuredIndex.get(`${project}:${fingerprintKey(target)}`);
  const submissionKey = (target: Target) => JSON.stringify([owner,project,fingerprintKey(target)]);
  const busy = (target: Target) =>
    submitting.has(submissionKey(target)) ||
    (project === "fingerprint"
      ? fingerprintBusy(fingerprints.index.get(fingerprintKey(target)))
      : pending(entry(target)?.state));
  const batchTargets = new Map<string, Target>();
  let skippedDisabled = 0;
  if (additional && !detection.isPending && !detection.isError) {
    for (const row of rows) {
      const target = targetFor(row);
      if (!target || busy(target) || detection.disabled.has(detectionKey(target))) continue;
      if ((tier || project === "fingerprint") && (row.reason === "temporarily_disabled" ||
          row.reason === "no_provider_key" || (project === "fingerprint" && fingerprints.groupRejections.has(providerId(row))))) {
        skippedDisabled++;
        continue;
      }
      batchTargets.set(fingerprintKey(target), target);
    }
  }
  const total = project === "quality" ? qualityRows.length : batchTargets.size;
  const batchIssue = project === "quality" && astraBatch
    ? !qualityCheck || qualityCheck.error ? "检测状态读取失败，请刷新后重试。"
      : qualityCheck.loading ? "正在读取检测状态…"
      : total > modelQualityBatchLimit ? `单次最多提交 ${modelQualityBatchLimit} 项检测，请缩小筛选范围。`
      : !total ? "当前筛选没有可提交的检测对象。" : ""
    : !additional
    ? ""
    : detection.isError
      ? "检测开关读取失败，无法批量检测。"
      : detection.isPending
        ? "正在读取批量检测设置…"
        : tier && (tierMembers.isPending || tierMembers.isError || tierChecks.isPending || tierChecks.isError)
          ? "档位检测数据尚不可用。"
          : project === "fingerprint" &&
            (fingerprints.isPending || fingerprints.isError)
          ? "指纹检测支持信息尚不可用。"
          : project === "fingerprint" && total > FINGERPRINT_BATCH_LIMIT
            ? `单次最多提交 ${FINGERPRINT_BATCH_LIMIT} 项指纹检测，请缩小筛选范围。`
            : !total
              ? skippedDisabled ? "当前筛选中的停用或无密钥渠道已跳过，可逐个手动复检。" : "当前筛选没有可发起此项检测的渠道。"
              : "";

  async function queue(targets: Target[], manual = false) {
    if (project === "quality" || !manual && batchInFlight.current.has(batchKey)) return;
    targets = targets.filter(target => !inFlight.current.has(submissionKey(target)) && !busy(target));
    if (!targets.length) return;
    const keys = targets.map(submissionKey);
    keys.forEach(key => inFlight.current.add(key));
    setSubmitting(new Set(inFlight.current));
    if (!manual) {
      batchInFlight.current.add(batchKey);
      setActiveBatches(new Set(batchInFlight.current));
    }
    setNotice(undefined);
    try {
      const fingerprint = project === "fingerprint";
      const result = tier ? await submitTierChecks(tier, targets as TierTarget[], manual, () => {
        void refreshTierViews(client, owner);
      }) : await controlRequest<{ queued?: number }>(
        fingerprint
          ? "/v1/model-fingerprints"
          : "/v1/channel-management/checks",
        {
          method: "POST",
          body: JSON.stringify(
            fingerprint
              ? { targets }
              : {
                  kind: project,
                  ...(manual ? { manual: true } : {}),
                  targets: targets.map(({ model, ...target }) => ({
                    ...target,
                    models: model ? [model] : [],
                  })),
                },
          ),
        },
      );
      setNotice({
        text: `已提交${detectionProjectLabels[project]} · ${result.queued ?? targets.length} 项`,
      });
      if (!tier) await client.invalidateQueries({
        queryKey: [fingerprint ? "model-fingerprints" : "configured-checks"],
      });
    } catch (error) {
      setNotice({
        text: error instanceof Error ? error.message : "检测提交失败",
        error: true,
      });
    } finally {
      keys.forEach(key => inFlight.current.delete(key));
      setSubmitting(new Set(inFlight.current));
      if (!manual) {
        batchInFlight.current.delete(batchKey);
        setActiveBatches(new Set(batchInFlight.current));
      }
    }
  }

  return {
    project,
    expanded,
    total,
    batchIssue,
    skippedDisabled,
    tierChecks,
    tierMembers,
    tierTargetFor,
    qualityChoices,
    qualityModel,
    astraBatch,
    qualityCheck,
    setQualityPreference,
    notice: project === "quality" ? qualityCheck?.notice : notices.get(batchKey),
    active: activeBatches.has(batchKey),
    select(next: typeof project) {
      setNotice(undefined);
      qualityCheck?.clearNotice();
      selectProject(next);
    },
    open: () => setExpanded(true),
    close() {
      if (project === "quality") checks.stop();
      qualityCheck?.clearNotice();
      setNotice(undefined);
      setExpanded(false);
    },
    runAll: () =>
      project === "quality"
        ? astraBatch ? !batchIssue && qualityCheck?.submit(qualityRows) : checks.runAll(qualityRows)
        : !batchIssue && queue([...batchTargets.values()]),
    rowAction(row: Channel) {
      const target = targetFor(row);
      const record = target && (capability || tier) ? entry(target) : undefined;
      const status = tier && target?.scope ? tierResultStatus(record, target as TierTarget)
        : (record?.result as { status?: string } | null)?.status;
      const labels: Record<string, string> =
        tier ? serviceTierFilterLabels : project === "compaction" ? compactionLabels : toolUseLabels;
      return {
        applicable: !!target && (!tier || (!tierChecks.isError && !tierChecks.isPending)),
        busy: !!target && busy(target),
        status:
          record?.state === "done"
            ? labels[status || ""] || "检测完成"
            : record?.state === "error"
              ? "检测失败"
              : record?.state === "interrupted"
                ? "已中断"
                : record?.state === "queued"
                  ? "已排队"
                  : record?.state === "running"
                    ? "检测中"
                    : "",
        message: record?.message,
        run: () => target && (!tier || !tierChecks.isError && !tierChecks.isPending) && !busy(target) && void queue([target], true),
      };
    },
  };
}

type Detection = ReturnType<typeof useObservedDetection>;

export function ObservedDetectionActions({
  detection,
  checks,
  disabled,
}: {
  detection: Detection;
  checks: Checks;
  disabled: boolean;
}) {
  const quality = detection.project === "quality";
  const count = quality && checks.batch ? checks.batch.total : detection.total;
  const runLabel = `一键${quality ? "检测" : detectionProjectLabels[detection.project]} · ${count}`;
  const busy = quality ? !!checks.batch || !!detection.qualityCheck?.submitting : detection.active;
  return (
    <div className="check-toolbar-actions">
      {detection.expanded && quality && !detection.astraBatch && checks.batch && (
        <span className="muted" role="status">
          {checks.batch.done} / {checks.batch.total}
        </span>
      )}
      {detection.expanded && quality && detection.qualityChoices.length > 1 && (
        <select className="quality-batch-model" aria-label="批量检测模型"
          value={detection.qualityModel} disabled={busy}
          onChange={event => {
            const model = event.target.value;
            if (model === legacyQualityModel || isAstraQualityModel(model)) detection.setQualityPreference(model);
          }}>
          {detection.qualityChoices.map(model => <option key={model} value={model}>{model}</option>)}
        </select>
      )}
      <DetectionAction
        projects={detectionProjects}
        project={detection.project}
        onSelect={detection.select}
      >
        {detection.expanded ? (
          <button
            className="button primary small"
            aria-label={runLabel}
            aria-busy={busy}
            title={
              detection.batchIssue || detectionProjectLabels[detection.project]
            }
            disabled={
              disabled ||
              busy ||
              !detection.total ||
              !!detection.batchIssue
            }
            onClick={() => void detection.runAll()}
          >
            {busy ? <Spinner small /> : <ScanLine size={16} />}
            {runLabel}
          </button>
        ) : (
          <button className="button small" onClick={detection.open}>
            <ScanLine size={15} />
            {detectionProjectLabels[detection.project]}
          </button>
        )}
      </DetectionAction>
      {detection.expanded && detection.skippedDisabled > 0 && (
        <small className="muted">已跳过 {detection.skippedDisabled} 个停用或无密钥项</small>
      )}
      {detection.expanded && (
        <button
          className="button small"
          disabled={detection.active}
          onClick={detection.close}
        >
          <X size={14} />
          {quality && (!detection.astraBatch || checks.batch) ? "取消检测" : "收起检测"}
        </button>
      )}
    </div>
  );
}

export function ObservedDetectionRow({
  row,
  detection,
}: {
  row: Channel;
  detection: Detection;
}) {
  const action = detection.rowAction(row);
  return (
    <td className="observation-detection-actions">
      <div className="quality-status-stack">
        <button
          className="button small"
          disabled={!action.applicable || action.busy}
          aria-busy={action.busy}
          title={
            detection.project === "fingerprint" || isCapabilityCheck(detection.project)
              ? undefined
              : detection.project === "compaction" ? capabilityCheckScope : toolUseCheckScope
          }
          aria-label={`重新检测 ${row.source_name || row.source_id || ""} ${channelName(row)} ${row.model}`}
          onClick={action.run}
        >
          {action.busy ? <Spinner small /> : <Play size={13} />}
          {!action.applicable ? "不适用" : action.busy ? "检测中…" : "重新检测"}
        </button>
        {action.status && (
          <small className="muted" title={action.message}>
            {action.status}
          </small>
        )}
      </div>
    </td>
  );
}
