import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import * as Dialog from "@radix-ui/react-dialog";
import { useQueries, useQueryClient } from "@tanstack/react-query";
import { RefreshCw, Sparkles, X } from "./icons";
import { Spinner } from "./ui";
import { channelEngineLabel, channelProtocolLabel } from "./channelProtocol";
import {
  applyOptimization,
  buildOptimizationPlan,
  capabilityLabels,
  optimizationEvents,
  optimizationTarget,
  preservesExistingRoutes,
} from "./channelOptimizationPlan";
import type {
  OptimizationChange,
  OptimizationDestination,
  OptimizationEvent,
  OptimizationProgress,
  OptimizationSnapshot,
  SkippedOptimizationImport,
} from "./channelOptimizationPlan";
import { routeGroupsOptions } from "./routeGroupData";
import "./channelOptimization.css";

export function ChannelOptimization({
  snapshot,
  cancelRead,
  disabled,
  preserveRoutes = false,
}: {
  cancelRead?: () => void;
  preserveRoutes?: boolean;
  snapshot: (
    includeFirstImports?: boolean,
  ) => OptimizationSnapshot | Promise<OptimizationSnapshot>;
  disabled?: boolean;
}) {
  const client = useQueryClient();
  const [input, setInput] = useState<OptimizationSnapshot | null>(null);
  const choices = preserveRoutes
    ? optimizationEvents.filter((event) => preservesExistingRoutes(event.id))
    : optimizationEvents;
  const [events, setEvents] = useState<OptimizationEvent[]>(
    choices.filter((e) => e.id !== "first-import").map((e) => e.id),
  );
  const [selected, setSelected] = useState(new Set<string>());
  const [busy, setBusy] = useState(false),
    [finished, setFinished] = useState(false),
    [error, setError] = useState("");
  const [reading, setReading] = useState(false);
  const [readError, setReadError] = useState("");
  const readingRef = useRef(false);
  const snapshotReader = useRef(snapshot);
  const readSequence = useRef(0);
  const cancel = useRef(cancelRead);
  cancel.current = cancelRead;
  useEffect(() => () => {
    readSequence.current++;
    if (readingRef.current) cancel.current?.();
  }, []);
  const [destination, setDestination] = useState<OptimizationDestination>();
  const [importReading, setImportReading] = useState(false);
  const [importError, setImportError] = useState("");
  const [importsLoaded, setImportsLoaded] = useState(false);
  const firstImport = events.includes("first-import");
  const [progress, setProgress] = useState<
    Record<string, { state: OptimizationProgress; message?: string; skipped?: SkippedOptimizationImport[] }>
  >({});
  const locked = useRef(false);
  const sources = useMemo(() => input ? [...new Set([
    ...Object.keys(input.routes),
    ...(input.importDestinations ?? []).map(key => key.source_id),
  ])] : [], [input]);
  // Directory labels never add/remove targets or change their opaque IDs.
  const keyNames = useQueries({
    queries: sources.map(routeGroupsOptions),
    combine: useCallback((results: { data?: { keys: { id: string; name: string }[] } }[]) =>
      Object.fromEntries(results.map(({data}, i) => [
        sources[i], Object.fromEntries((data?.keys ?? []).map(key => [key.id, key.name])),
      ])), [sources]),
  });
  const keyName = useCallback((source: string, key: string, position: number) =>
    keyNames[source]?.[key] || (position ? `Key ${position}` : "全部 Key"), [keyNames]);
  const plan = useMemo(
    () =>
      input
        ? buildOptimizationPlan(input, events, destination, keyName)
        : { changes: [], notes: [], firstImportNotes: [] },
    [input, events, destination, keyName],
  );
  const groups = useMemo(() => {
    const result = new Map<string, typeof plan.changes>();
    for (const c of plan.changes) {
      const group = result.get(c.binding.id);
      if (group) group.push(c);
      else result.set(c.binding.id, [c]);
    }
    return [...result.values()];
  }, [plan]);
  const eligible = plan.changes.filter((c) => !c.blockedReason);
  function selectChanges(items: OptimizationChange[], checked: boolean) {
    setSelected((old) => {
      const next = new Set(old);
      for (const change of items) {
        if (checked) {
          next.add(change.id);
          if (change.requiresLegacyMigration)
            for (const c of eligible)
              if (
                c.binding.id === optimizationTarget(change).id &&
                c.action === "migrate"
              )
                next.add(c.id);
        } else {
          next.delete(change.id);
          if (change.action === "migrate")
            for (const c of eligible)
              if (
                optimizationTarget(c).id === change.binding.id &&
                c.requiresLegacyMigration
              )
                next.delete(c.id);
        }
      }
      return next;
    });
  }
  const selectedMembership = new Map<string, Set<string>>();
  for (const change of eligible) {
    if (!selected.has(change.id)) continue;
    const update = (binding: OptimizationChange["binding"], add: boolean) => {
      const kept =
        selectedMembership.get(binding.id) ||
        new Set(Object.keys(binding.current));
      if (add) kept.add(change.model);
      else kept.delete(change.model);
      selectedMembership.set(binding.id, kept);
    };
    if (change.action === "switch")
      update(change.binding, false);
    if (
      !change.splitProtocol &&
      (change.action === "add" || change.action === "switch")
    )
      update(optimizationTarget(change), true);
  }
  const tierConflicts = new Map<string, string>();
  for (const change of eligible) {
    if (!change.tier || !selected.has(change.id)) continue;
    const remaining = selectedMembership.get(change.binding.id);
    if (remaining?.size === 0) {
      tierConflicts.set(change.id, "此接入将被移除，请取消该档位变更。");
    } else if (
      remaining &&
      change.action === "tier-add" &&
      !change.tierEvidenceModels?.some((model) => remaining.has(model))
    ) {
      tierConflicts.set(
        change.id,
        "已验证档位的模型将离开此接入，请取消该档位变更。",
      );
    }
  }
  async function open() {
    if (readingRef.current) return;
    readingRef.current = true;
    const sequence = ++readSequence.current;
    setReadError("");
    setReading(true);
    snapshotReader.current = snapshot;
    try {
      // The reader hands off a new, independently decoded response. Treat it
      // as immutable for the lifetime of this review.
      const next = await snapshot();
      if (readSequence.current !== sequence) return;
      setInput({ ...next, filters: { ...next.filters } });
    } catch (error) {
      if (readSequence.current !== sequence) return;
      setReadError(error instanceof Error ? error.message : "优化数据读取失败");
      return;
    } finally {
      if (readSequence.current === sequence) {
        readingRef.current = false;
        setReading(false);
      }
    }
    setSelected(new Set());
    setFinished(false);
    setError("");
    setProgress({});
    setEvents((old) => old.filter((event) => event !== "first-import"));
    setDestination(undefined);
    setImportError("");
    setImportsLoaded(false);
  }
  async function readFirstImports() {
    if (readingRef.current) return;
    readingRef.current = true;
    const sequence = ++readSequence.current;
    setImportReading(true);
    setImportError("");
    try {
      const next = await snapshotReader.current(true);
      if (readSequence.current !== sequence) return;
      if (!Array.isArray(next.importDestinations))
        throw Error("首次接入服务待更新，请稍后重试。");
      // Retrying also replaces the evidence for existing rule suggestions.
      setSelected(new Set());
      setInput({ ...next, filters: { ...next.filters } });
      setImportsLoaded(true);
    } catch (error) {
      if (readSequence.current !== sequence) return;
      setImportError(
        error instanceof Error ? error.message : "首次接入候选读取失败",
      );
    } finally {
      if (readSequence.current === sequence) {
        readingRef.current = false;
        setImportReading(false);
      }
    }
  }
  async function apply() {
    if (
      !input ||
      locked.current ||
      importReading ||
      finished ||
      !selected.size ||
      tierConflicts.size
    )
      return;
    locked.current = true;
    setBusy(true);
    setError("");
    try {
      await applyOptimization(
        eligible.filter((c) => selected.has(c.id)),
        input.routes,
        (source, state, message, skipped) =>
          setProgress((old) => ({ ...old, [source]: { state, message, skipped } })),
      );
      setFinished(true);
    } catch (e) {
      setError(e instanceof Error ? e.message : "优化未完成");
      setFinished(true);
    } finally {
      locked.current = false;
      setBusy(false);
      void Promise.all(
        [
          "custom-channels",
          "channel-management",
          "channel-routes",
          "sub2api-imports",
          "catalog",
          "control-catalog",
          "channel-controls",
          "route-groups",
          "sub-import-options",
          "configured-import-options",
          "management-query",
          "sub2api",
          "service-tier-members",
        ].map((name) => client.invalidateQueries({ queryKey: [name] })),
      );
    }
  }
  return (
    <Dialog.Root
      open={reading || !!input || !!readError}
      onOpenChange={(next) => {
        if (busy) return;
        if (next) open();
        else {
          if (readingRef.current) {
            readSequence.current++;
            readingRef.current = false;
            cancel.current?.();
            setReading(false);
            setImportReading(false);
          }
          setInput(null);
          setReadError("");
        }
      }}
    >
      <Dialog.Trigger asChild>
        <button
          className="button small"
          disabled={disabled || reading}
          aria-label="优化渠道模型"
          aria-busy={reading}
        >
          {reading ? <RefreshCw className="spin" /> : <Sparkles size={15} />}
          优化
        </button>
      </Dialog.Trigger>
      {reading && (
        <Dialog.Portal>
          <Dialog.Overlay className="dialog-overlay" />
          <Dialog.Content className="guide-dialog channel-optimization-dialog optimization-read-error">
            <header>
              <Dialog.Title>正在读取优化预览</Dialog.Title>
              <Dialog.Description>读取当前筛选范围，关闭即可取消。</Dialog.Description>
              <Dialog.Close className="icon-button detail-close" aria-label="关闭优化预览"><X size={18} /></Dialog.Close>
            </header>
            <div className="channel-optimization-body" role="status"><Spinner small /> 正在核对渠道配置和检测记录…</div>
          </Dialog.Content>
        </Dialog.Portal>
      )}
      {readError && (
        <Dialog.Portal>
          <Dialog.Overlay className="dialog-overlay" />
          <Dialog.Content className="guide-dialog channel-optimization-dialog optimization-read-error">
            <header>
              <Dialog.Title>优化预览读取失败</Dialog.Title>
              <Dialog.Description>
                渠道配置未修改。可以重新读取当前筛选范围。
              </Dialog.Description>
              <Dialog.Close
                className="icon-button detail-close"
                disabled={reading}
                aria-label="关闭优化错误"
              >
                <X size={18} />
              </Dialog.Close>
            </header>
            <div className="channel-optimization-body negative" role="alert">
              {readError}
            </div>
            <footer>
              <Dialog.Close className="button small" disabled={reading}>
                关闭
              </Dialog.Close>
              <button
                className="button primary small"
                disabled={disabled || reading}
                aria-busy={reading}
                onClick={() => void open()}
              >
                {reading && <Spinner small />}重新读取
              </button>
            </footer>
          </Dialog.Content>
        </Dialog.Portal>
      )}
      {input && (
        <Dialog.Portal>
          <Dialog.Overlay className="dialog-overlay" />
          <Dialog.Content
            className="guide-dialog channel-optimization-dialog"
            onPointerDownOutside={(e) => e.preventDefault()}
            onEscapeKeyDown={(e) => {
              if (busy) e.preventDefault();
            }}
          >
            <header>
              <Dialog.Title>{preserveRoutes ? "优化请求规则" : "优化渠道模型"}</Dialog.Title>
              <Dialog.Description>
                {preserveRoutes && "可关闭选中的请求能力或首次接入新渠道，保留现有模型和路由顺序。"}分析当前筛选的全部 {input.rows.length} 个渠道
                {input.filters.model && ` · ${input.filters.model}`}
              </Dialog.Description>
              <Dialog.Close
                className="icon-button detail-close"
                disabled={busy}
                aria-label="关闭优化预览"
              >
                <X size={18} />
              </Dialog.Close>
            </header>
            <div className="channel-optimization-body">
              <fieldset
                className="optimization-events"
                disabled={busy || finished || importReading}
              >
                <legend>优化事件</legend>
                {choices.map((event) => (
                  <label key={event.id}>
                    <input
                      type="checkbox"
                      checked={events.includes(event.id)}
                      onChange={(e) => {
                        setEvents((old) =>
                          e.target.checked
                            ? [...old, event.id]
                            : old.filter((id) => id !== event.id),
                        );
                        setSelected(new Set());
                        if (event.id === "first-import") {
                          setDestination(undefined);
                          if (e.target.checked && !importsLoaded) void readFirstImports();
                        }
                      }}
                    />
                    {event.label}
                  </label>
                ))}
              </fieldset>
              {firstImport && (
                <fieldset
                  className="optimization-destination"
                  disabled={busy || finished || importReading}
                >
                  <legend>首次接入目标</legend>
                  <label>
                    来源和 Key
                    <select
                      value={
                        destination
                          ? JSON.stringify([
                              destination.source_id,
                              destination.api_key_id,
                            ])
                          : ""
                      }
                      onChange={(e) => {
                        setDestination(
                          input.importDestinations?.find(
                            (key) =>
                              JSON.stringify([
                                key.source_id,
                                key.api_key_id,
                              ]) === e.target.value,
                          ),
                        );
                        setSelected(
                          (old) =>
                            new Set(
                              [...old].filter(
                                (id) =>
                                  !plan.changes.some(
                                    (change) =>
                                      change.id === id &&
                                      change.action === "first-import",
                                  ),
                              ),
                            ),
                        );
                      }}
                    >
                      <option value="">选择目标来源和 Key</option>
                      {importsLoaded &&
                        input.importDestinations?.map((key) => (
                          <option
                            key={JSON.stringify([
                              key.source_id,
                              key.api_key_id,
                            ])}
                            value={JSON.stringify([
                              key.source_id,
                              key.api_key_id,
                            ])}
                          >
                            {key.source_name} · {keyName(key.source_id, key.api_key_id, key.key_position)}
                            {key.key_prefix && ` · ${key.key_prefix}`}
                          </option>
                        ))}
                    </select>
                  </label>
                  <div className="optimization-destination-status">
                    {importReading && (
                      <span role="status">
                        <Spinner small /> 正在读取首次接入候选…
                      </span>
                    )}
                    {importError && (
                      <div role="alert" className="error-banner">
                        {importError}
                        <button
                          type="button"
                          className="button small"
                          onClick={() => void readFirstImports()}
                        >
                          重新读取首次接入候选
                        </button>
                      </div>
                    )}
                    {importsLoaded && !input.importDestinations?.length && (
                      <span>没有支持批量首次接入的来源和 Key。</span>
                    )}
                    {importsLoaded && !!input.importDestinations?.length && (
                      !input.rows.some((row) => row.first_import)
                        ? <span>当前筛选范围没有尚未接入的站点渠道。</span>
                        : !destination && <span>请选择来源和 Key，查看可首次接入的渠道和模型。</span>
                    )}
                  </div>
                </fieldset>
              )}
              <details className="optimization-help">
                <summary>优化规则</summary>
                {preserveRoutes ? <>
                  <p>预览使用点击时读取的最新检测结果。关闭某项能力后，该类请求会跳过此渠道。普通请求、模型别名和路由顺序保持不变。渠道资料的规则仅用于后续接入，现有接入按来源单独优化。</p>
                  <p>勾选「首次接入新渠道」并选择来源和 Key 后，可从尚未接入的站点分组中选择检测通过的模型。新渠道排在对应模型的路由末尾。</p>
                </> : <>
                <p>
                  新增模型使用已验证可用的检测结果。确认不支持 Tool use、远程压缩或持续模式时，可以关闭整个渠道对应的请求规则。模型和别名保留在原有路由中。
                </p>
                <p>
                  预览使用点击时读取的最新检测结果。开启「首次接入新渠道」后，尚未接入的站点分组可以统一接入所选来源和
                  Key。新增路由排在末尾。
                </p>
                <p>
                  协议冲突时优先复用同一分组、同一 Key
                  下已有的目标协议接入；没有时才新建。切换已接入模型会同时移除它的旧路由，保留未勾选模型及其协议。指纹只依据本轮完整结果，不使用样本不足时展示的上次结果。
                </p>
                <p>
                  档位变更作用于整个接入。新增只依据业务凭据的有效验证；取消要求相关模型都明确不支持或未命中。
                </p>
                <p>现有路由的相对顺序和自定义设置不变。</p></>}
              </details>
              {plan.notes.map((note) => (
                <p className="coverage-note" role="status" key={note}>
                  {note}
                </p>
              ))}
              <div className="optimization-selection">
                <label>
                  <input
                    type="checkbox"
                    aria-label="选择全部优化变更"
                    disabled={
                      busy || finished || importReading || !eligible.length
                    }
                    checked={
                      !!eligible.length &&
                      eligible.every((c) => selected.has(c.id))
                    }
                    onChange={(e) =>
                      setSelected(
                        e.target.checked
                          ? new Set(eligible.map((c) => c.id))
                          : new Set(),
                      )
                    }
                  />
                  全选可应用项
                </label>
                <span>
                  {groups.length} 个{preserveRoutes ? "渠道" : "接入"} ·{" "}
                  {!preserveRoutes && <>{eligible.filter((c) => c.action === "add").length} 项新增 ·{" "}</>}
                  {eligible.filter((c) => c.capability).length} 项关闭请求规则
                  {!!eligible.some((c) => c.action === "first-import") &&
                    ` · ${new Set(eligible.filter((c) => c.action === "first-import").map((c) => c.binding.id)).size} 个首次接入`}
                  {!!eligible.filter((c) => c.action === "switch").length &&
                    ` · ${eligible.filter((c) => c.action === "switch").length} 项协议切换`}
                  {!!eligible.filter((c) => c.action === "migrate").length &&
                    ` · ${eligible.filter((c) => c.action === "migrate").length} 项协议升级`}
                  {!!eligible.filter((c) => c.tier).length &&
                    ` · ${eligible.filter((c) => c.tier).length} 项档位变更`}
                  {plan.changes.length > eligible.length &&
                    ` · ${plan.changes.length - eligible.length} 项需处理`}
                </span>
              </div>
              {!!plan.firstImportNotes.length && (
                <details className="optimization-help">
                  <summary>首次接入跳过说明（{plan.firstImportNotes.length} 条）</summary>
                  <ul className="optimization-skip-notes">
                    {plan.firstImportNotes.map((note) => (
                      <li key={note}>{note}</li>
                    ))}
                  </ul>
                </details>
              )}
              {!plan.changes.length && (!firstImport || destination) && (
                <p className="optimization-empty">
                  {firstImport
                    ? "当前没有符合条件的优化或首次接入建议。"
                    : preserveRoutes ? "当前没有需要关闭的请求规则。" : "没有可优化的已接入模型。"}
                </p>
              )}
              {groups.map((changes) => {
                const b = changes[0].binding,
                  state = progress[b.source];
                const keyLabel = b.customId ? "仅后续接入" : keyName(b.source, b.key, b.keyPosition);
                const first = b.firstImport;
                const skipped = first && state?.skipped?.some(item =>
                  item.account_id === first.account && item.group_id === first.group);
                const applied = state?.state === "done" || state?.state === "partial";
                const sent = changes.some(c => selected.has(c.id));
                const selectable = changes.filter((c) => !c.blockedReason);
                const keptCount =
                  selectedMembership.get(b.id)?.size ??
                  Object.keys(b.current).length;
                return (
                  <section className="optimization-binding" key={b.id}>
                    <header>
                      <label>
                        <input
                          type="checkbox"
                          aria-label={`选择 ${b.sourceName} ${keyLabel} ${b.name} 的优化变更`}
                          disabled={
                            busy ||
                            finished ||
                            importReading ||
                            !selectable.length
                          }
                          checked={
                            !!selectable.length &&
                            selectable.every((c) => selected.has(c.id))
                          }
                          onChange={(e) =>
                            selectChanges(selectable, e.target.checked)
                          }
                        />
                        <strong>{b.name}</strong>
                      </label>
                      <span title={`${b.sourceName} · ${keyLabel}`}>
                        {b.sourceName} · {keyLabel}
                      </span>
                    </header>
                    {!b.firstImport && !b.customId && (
                      <div className="optimization-protocol">
                        <strong>
                          当前协议：{channelProtocolLabel(b.protocol)}
                        </strong>
                        <span>
                          {channelEngineLabel({
                            engine: b.engine,
                            engine_mode: b.engineMode,
                            engine_origin: b.engineOrigin,
                          }) || "未取得实际引擎"}
                        </span>
                        <small>渠道标识：{b.provider}</small>
                      </div>
                    )}
                    {changes.map((c) => (
                      <label
                        className={`optimization-change${c.blockedReason ? " optimization-blocked" : ""}`}
                        key={c.id}
                      >
                        <input
                          type="checkbox"
                          aria-label={`${c.capability ? `关闭 ${capabilityLabels[c.capability]} 请求` : c.action === "migrate" ? "升级旧版默认协议" : `${c.action === "first-import" ? "首次接入" : c.action === "switch" ? "切换协议" : c.action === "add" || c.action === "tier-add" ? "新增" : "取消"} ${c.model}`} · ${b.sourceName} ${keyLabel} ${b.name}`}
                          checked={selected.has(c.id)}
                          disabled={
                            busy ||
                            finished ||
                            importReading ||
                            !!c.blockedReason
                          }
                          onChange={(e) => selectChanges([c], e.target.checked)}
                        />
                        <span
                          className={
                            !c.capability && c.action !== "tier-remove"
                              ? "positive"
                              : "negative"
                          }
                        >
                          {c.capability ? "请求规则 · 关闭" : c.action === "migrate"
                            ? "协议 · 升级"
                            : c.action === "first-import"
                              ? "首次接入"
                              : c.action === "switch"
                                ? "协议 · 切换"
                                : c.reuseBinding
                                  ? "协议 · 复用接入"
                                  : c.splitProtocol
                                    ? "协议 · 新接入"
                                    : c.tier
                                      ? c.action === "tier-add"
                                        ? "接入档位 · 新增"
                                        : "接入档位 · 取消"
                                      : c.action === "add"
                                        ? "模型 · 新增"
                                        : ""}
                        </span>
                        <span>
                          <strong>
                            {c.capability ? `整个渠道 · ${capabilityLabels[c.capability]}` : c.action === "migrate"
                              ? "旧版默认 gpt → 自动识别 codex"
                              : c.tier
                                ? `整个接入 · ${c.tier}`
                                : c.model}
                          </strong>
                          {c.model !== c.upstream && (
                            <small>原模型：{c.upstream}</small>
                          )}
                          {c.action === "switch" && (
                            <small>
                              {channelProtocolLabel(b.protocol)} →{" "}
                              {channelProtocolLabel(c.detectedProtocols?.[0])}
                            </small>
                          )}
                          {c.reuseBinding ? (
                            <small>
                              目标接入：{c.reuseBinding.name} ·{" "}
                              {channelProtocolLabel(c.detectedProtocols?.[0])}
                            </small>
                          ) : c.splitProtocol ? (
                            <small>
                              新接入协议：
                              {channelProtocolLabel(c.splitProtocol)}
                            </small>
                          ) : (
                            c.action !== "migrate" &&
                            !c.tier && (
                              <small>
                                检测协议：
                                {c.detectedProtocols?.length
                                  ? c.detectedProtocols
                                      .map(channelProtocolLabel)
                                      .join(" / ")
                                  : "未记录"}
                              </small>
                            )
                          )}
                        </span>
                        <span>
                          {c.reasons.join("；")}
                          <small>
                            {c.checkedAt
                              ? `检测于 ${new Date(c.checkedAt * 1000).toLocaleString("zh-CN", { hour12: false })}`
                              : ""}
                          </small>
                        </span>
                      </label>
                    ))}
                    {!b.firstImport && !b.customId && !keptCount && (
                      <p className="coverage-note">
                        所选变更后原接入不再有模型，将从此 API key 移除。
                      </p>
                    )}
                    <div role="status" className="optimization-result">
                      {sent && (state?.state === "running" ? "正在应用…" :
                        skipped ? "已跳过：站点限流" : applied ? "已应用" : "")}
                    </div>
                  </section>
                );
              })}
            </div>
            <footer>
              <span>已选 {selected.size} 项变更</span>
              <Dialog.Close asChild>
                <button className="button" disabled={busy}>
                  {finished ? "完成" : "取消"}
                </button>
              </Dialog.Close>
              <button
                className="button primary"
                disabled={
                  busy ||
                  finished ||
                  importReading ||
                  !selected.size ||
                  !!tierConflicts.size
                }
                onClick={() => void apply()}
              >
                {busy ? (
                  <>
                    <Spinner small />
                    正在应用
                  </>
                ) : (
                  "一键应用优化"
                )}
              </button>
            </footer>
            <div className="optimization-receipt" aria-label="应用回执" role="region" tabIndex={finished ? 0 : undefined}>
              {error && <p className="error-banner" role="alert">{error}</p>}
              {Object.entries(progress).map(([source, entry]) => {
                const name = groups.find(items => items[0].binding.source === source)?.[0].binding.sourceName || source;
                if (entry.state === "partial") return <p role="status" key={source}>
                  {name}：已跳过 {entry.skipped?.length} 个受限流的渠道，请查看各渠道的结果。
                </p>;
                if (entry.state !== "error" && entry.state !== "rejected") return null;
                return <p className="error-banner" role="alert" key={source}>
                  {name}{entry.state === "rejected" ? "：本批次未提交路由变更。" : "：本批次优化未确认。"}
                  {entry.message}{" "}
                  {entry.state === "error" && "此提示不代表每个渠道都未通过检测。请刷新核对实际结果。"}
                </p>;
              })}
              {finished && <p>需要重试时，请关闭弹窗、刷新渠道管理后重新分析，避免重复提交已应用的变更。</p>}
            </div>
          </Dialog.Content>
        </Dialog.Portal>
      )}
    </Dialog.Root>
  );
}
