import { useEffect, useMemo, useRef, useState } from "react";
import * as Dialog from "@radix-ui/react-dialog";
import { useQueryClient } from "@tanstack/react-query";
import { createPortal } from "react-dom";
import { Check, Play, ScanLine, X } from "./icons";
import { ApiError, controlRequest } from "./api";
import { checkTargets, type Checks } from "./ChannelChecks";
import { detectionKey, useChannelDetection } from "./channelDetection";
import { useConfiguredChecks } from "./channelManagement";
import {
  DetectionAction,
  detectionProjectLabels,
  observationDetectionProjects,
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
import { importModelLabel } from "./sub2apiResults";
import type { SubTarget } from "./Sub2apiChecks";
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
type AvailabilityFeedback = {
  owner: string;
  title: string;
  description?: string;
  detail?: string;
  trigger?: HTMLElement;
};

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
    observationDetectionProjects,
  );
  const [expanded, setExpanded] = useState(false);
  const [qualityPreference, setQualityPreference] = useState<AstraQualityModel | typeof legacyQualityModel>(legacyQualityModel);
  const [notices, setNotices] = useState(new Map<string, { text: string; error?: boolean }>());
  const [submitting, setSubmitting] = useState<Set<string>>(new Set());
  const inFlight = useRef(new Set<string>());
  const batchInFlight = useRef(new Set<string>());
  const [activeBatches, setActiveBatches] = useState(new Set<string>());
  const [availabilityBatchCount, setAvailabilityBatchCount] = useState<number>();
  const [availabilityFeedback, setAvailabilityFeedback] = useState<AvailabilityFeedback>();
  useEffect(() => {
    if (!availabilityFeedback || availabilityFeedback.description) return;
    const timer = window.setTimeout(() => setAvailabilityFeedback(undefined), 4000);
    return () => window.clearTimeout(timer);
  }, [availabilityFeedback]);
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
  const availability = project === "availability";
  const capability = project === "compaction" || project === "tool-use";
  const tier = isCapabilityCheck(project) ? project : undefined;
  const tierEnabled = visible && (tierColumns || (expanded && !!tier));
  const tierChecks = useTierChecks(owner, tierEnabled);
  const tierMembers = useTierMembers(owner, tierEnabled);
  const tierTargetFor = (row: Channel, kind = tier) => observedTierTarget(row, tierMembers.members.get(providerId(row)), kind);
  const configured = useConfiguredChecks(additional && (capability || availability), availability);
  const availabilityReady = !configured.isPending && !configured.isError;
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
    if (availability) return row.model ? { source_id: row.source_id, provider: row.provider, model: row.model } : undefined;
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
  let availabilityPending = false;
  let skippedDisabled = 0;
  if (additional && !detection.isPending && !detection.isError) {
    for (const row of rows) {
      const target = targetFor(row);
      if (!target || detection.disabled.has(detectionKey(target))) continue;
      if (busy(target)) {
        if (availability) availabilityPending = true;
        continue;
      }
      if ((tier || project === "fingerprint") && (row.reason === "temporarily_disabled" ||
          row.reason === "no_provider_key" || (project === "fingerprint" && fingerprints.groupRejections.has(providerId(row))))) {
        skippedDisabled++;
        continue;
      }
      batchTargets.set(fingerprintKey(target), target);
    }
  }
  const total = project === "quality" ? qualityRows.length : batchTargets.size;
  const batchIssue = availability && additional && !availabilityReady
    ? configured.isError ? "可用性检测状态读取失败。" : "正在读取可用性检测状态…"
    : project === "quality" && astraBatch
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
              ? availabilityPending ? "当前可批量检测的项目均已排队或正在检测。" : skippedDisabled ? "当前筛选中的停用或无密钥渠道已跳过，可逐个手动复检。" : "当前筛选没有可发起此项检测的渠道。"
              : "";

  async function queue(targets: Target[], manual = false) {
    if (project === "quality" || (!manual || availability) && batchInFlight.current.has(batchKey)) return;
    targets = targets.filter(target => !inFlight.current.has(submissionKey(target)) && !busy(target));
    if (!targets.length) return;
    const keys = targets.map(submissionKey);
    keys.forEach(key => inFlight.current.add(key));
    setSubmitting(new Set(inFlight.current));
    if (!manual || availability) {
      batchInFlight.current.add(batchKey);
      setActiveBatches(new Set(batchInFlight.current));
    }
    setNotice(undefined);
    const trigger = availability && document.activeElement instanceof HTMLElement ? document.activeElement : undefined;
    if (availability) {
      setAvailabilityFeedback(undefined);
      if (!manual) setAvailabilityBatchCount(targets.length);
    }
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
        { localCheckRefresh: availability },
      );
      if (availability) {
        const queued = result?.queued;
        if (typeof queued !== "number" || !Number.isInteger(queued) || queued < 0 || queued > targets.length)
          throw new Error("服务返回的入队数量无效。");
        setAvailabilityFeedback(queued === targets.length
          ? { owner, title: `已提交可用性检测 · ${queued} 项` }
          : {
              owner,
              title: `已提交可用性检测 · ${queued} / ${targets.length} 项`,
              description: "其余目标可能已在队列中，或已关闭批量检测。请查看各渠道的检测状态。",
              trigger,
            });
        return;
      }
      setNotice({
        text: `已提交${detectionProjectLabels[project]} · ${result.queued ?? targets.length} 项`,
      });
      if (!tier) await client.invalidateQueries({
        queryKey: [fingerprint ? "model-fingerprints" : "configured-checks"],
      });
    } catch (error) {
      const message = error instanceof Error ? error.message : undefined;
      if (availability) {
        const rejected = error instanceof ApiError && error.status >= 400 && error.status < 500 && error.status !== 408;
        setAvailabilityFeedback({
          owner,
          title: rejected ? "可用性检测提交失败" : "可用性检测提交状态未确认",
          description: rejected ? "请根据下方信息处理后重试。" : "请求可能已入队。请查看各渠道的检测状态，再决定是否重试。",
          detail: message,
          trigger,
        });
      } else setNotice({ text: message || "检测提交失败", error: true });
    } finally {
      if (availability) {
        await client.invalidateQueries({ queryKey: ["configured-checks"], exact: true });
        setAvailabilityBatchCount(undefined);
      }
      keys.forEach(key => inFlight.current.delete(key));
      setSubmitting(new Set(inFlight.current));
      if (!manual || availability) {
        batchInFlight.current.delete(batchKey);
        setActiveBatches(new Set(batchInFlight.current));
      }
    }
  }

  return {
    project,
    expanded,
    total,
    availabilityBatchCount,
    refreshAvailability() {
      if (availability && additional) {
        void configured.refetch({ cancelRefetch: false });
        void detection.refetch({ cancelRefetch: false });
      }
    },
    availabilityFeedback: availabilityFeedback?.owner === owner ? availabilityFeedback : undefined,
    dismissAvailabilityFeedback: () => setAvailabilityFeedback(undefined),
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
      const record = target && (availability || capability || tier) ? entry(target) : undefined;
      const status = tier && target?.scope ? tierResultStatus(record, target as TierTarget)
        : (record?.result as { status?: string } | null)?.status;
      const labels: Record<string, string> =
        tier ? serviceTierFilterLabels : project === "compaction" ? compactionLabels : toolUseLabels;
      const applicable = !!target && (!availability || availabilityReady) && (!tier || (!tierChecks.isError && !tierChecks.isPending));
      return {
        applicable,
        blocked: availability && activeBatches.has(batchKey),
        busy: !!target && busy(target),
        status:
          availability
            ? !target ? "不适用" : record ? importModelLabel({ model: row.model, state: record.state, message: record.message, result: record.result as SubTarget["result"] })
              : configured.isError ? "读取失败" : configured.isPending ? "读取中…" : "未检测"
            : record?.state === "done"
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
        run: () => target && applicable && !busy(target) && void queue([target], true),
      };
    },
  };
}

type Detection = ReturnType<typeof useObservedDetection>;

export function ObservedAvailabilityFeedback({ detection }: { detection: Detection }) {
  const feedback = detection.availabilityFeedback;
  if (!feedback) return null;
  if (!feedback.description) return createPortal(
    <div className="route-order-toast" role="status"><Check size={15} aria-hidden="true" />{feedback.title}</div>,
    document.body,
  );
  return (
    <Dialog.Root open onOpenChange={open => { if (!open) detection.dismissAvailabilityFeedback(); }}>
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay" />
        <Dialog.Content className="guide-dialog compact-dialog" onCloseAutoFocus={event => {
          event.preventDefault();
          const trigger = feedback.trigger;
          const target = trigger?.isConnected && !trigger.matches(":disabled") && trigger.getClientRects().length ? trigger :
            document.querySelector<HTMLElement>(".channel-filter-disclosure[open] .detection-action-picker select, .channel-filter-disclosure:not([open]) > summary");
          target?.focus({ preventScroll: true });
        }}>
          <div className="compact-dialog-header">
            <div><Dialog.Title>{feedback.title}</Dialog.Title><Dialog.Description>{feedback.description}</Dialog.Description></div>
          </div>
          {feedback.detail && <div className="compact-dialog-scroll route-order-feedback" tabIndex={0}>{feedback.detail}</div>}
          <div className="compact-dialog-footer"><Dialog.Close className="button primary small">关闭</Dialog.Close></div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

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
  const availability = detection.project === "availability";
  const count = availability ? detection.availabilityBatchCount ?? detection.total : quality && checks.batch ? checks.batch.total : detection.total;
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
        projects={observationDetectionProjects}
        project={detection.project}
        onSelect={detection.select}
      >
        {detection.expanded ? (
          <button
            className={`button primary small${availability ? " observation-availability-run" : ""}`}
            aria-label={runLabel}
            aria-busy={busy}
            title={
              detection.batchIssue || (availability ? "检测当前筛选范围内所有分页的渠道与模型" : detectionProjectLabels[detection.project])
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
  const availability = detection.project === "availability";
  return (
    <td className="observation-detection-actions">
      <div className={`quality-status-stack${availability ? " observation-availability-status" : ""}`}>
        <button
          className="button small"
          disabled={!action.applicable || action.busy || action.blocked}
          aria-busy={action.busy}
          title={
            availability || detection.project === "fingerprint" || isCapabilityCheck(detection.project)
              ? undefined
              : detection.project === "compaction" ? capabilityCheckScope : toolUseCheckScope
          }
          aria-label={`重新检测 ${row.source_name || row.source_id || ""} ${channelName(row)} ${row.model}`}
          onClick={action.run}
        >
          {action.busy ? <Spinner small /> : <Play size={13} />}
          {!action.applicable && !availability ? "不适用" : action.busy ? "检测中…" : "重新检测"}
        </button>
        {action.status && (
          <small className="muted" title={availability ? [action.status, action.message].filter(Boolean).join(" · ") : action.message}>
            {action.status}
          </small>
        )}
      </div>
    </td>
  );
}
