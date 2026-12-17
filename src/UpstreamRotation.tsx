import { useEffect, useRef, useState } from "react";
import * as Dialog from "@radix-ui/react-dialog";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, controlRequest } from "./api";
import { X } from "./icons";
import "./upstream-rotation.css";

type Location = { source: string; provider: string; slot: number };
type Preview = {
  site: string;
  kind: string;
  automatic: boolean;
  can_start: boolean;
  reason: string;
  binding: string;
  revision: number;
  providers: Record<string, number>;
  shared: boolean;
  expected: number;
  ready: number;
  baseline?: number;
  schedule?: {
    enabled: boolean;
    interval_days: number;
    next_ms: number;
    reason: string;
  };
};
type Task = {
  operation_id: string;
  stage: string;
  providers: Record<string, number>;
  generation: number;
  weight: number;
  shared: boolean;
  reason: string;
  sealed: boolean;
  can_cancel: boolean;
  control_tag: string;
  can_hold?: boolean;
  held?: boolean;
  can_archive?: boolean;
  external: boolean;
  finished: boolean;
  started_ms: number;
  revision: number;
  samples: {
    completed: number;
    cancelled?: number;
    unknown?: number;
    rejected: number;
    limited: number;
    failed: number;
    p95_ms: number;
  };
};
type Status = {
  tasks: Task[];
  expected: number;
  gateways: {
    instance: string;
    revision: number;
    generation: number;
    check: string;
    draining: number;
    sample_ms: number;
  }[];
};
const stageNames: Record<string, string> = {
  preparing: "准备新密钥",
  creating: "核对创建结果",
  preloading: "预装与目录验证",
  canary: "小流量验证",
  expanding: "扩大验证范围",
  draining: "全量切换与排空",
  revoking: "等待停用回执",
  cleaning: "禁止旧版回退，核对消费者",
  complete: "已完成",
  rolling_back: "回退中",
  cancelled: "已取消",
  awaiting_external: "已切换，待上游确认",
  archived: "已归档 · 上游待人工核对",
};
const reasons: Record<string, string> = {
  held: "管理员已暂停推进，仍会检查凭据拒绝和流量异常。",
  owner_unverified: "管理员身份暂时无法确认，将延后核对。",
  unsupported_slot: "仅支持绑定 HTTPS 站点的普通 API Key。",
  multiple_sites: "同一密钥用于不同站点，需要先核对所有引用。",
  duplicate_slot: "同一渠道中存在重复密钥，请先合并。",
  tier_evidence: "渠道依赖服务等级证明，需要先验证新版本的等级。",
  multiple_sources: "密钥跨来源共用，请先核对其他来源的消费者。",
  ownership_conflict: "账号、分组或远端密钥 ID 无法唯一确认。",
  unsupported_site: "站点类型暂不支持双版本轮换。",
  unmanaged: "来源尚未完成独立的管理凭据与配置托管。",
  unverified_references: "配置中存在无法确认站点或位置的引用，请先核对渠道。",
  evidence_unavailable: "无法读取当前密钥的请求基线，请核对统计服务。",
  busy: "此来源已有轮换任务，完成后可再次预览。",
  pending_draft: "存在尚未发布的配置草稿。",
  retired: "这个版本已禁止重新启用。",
  roster: "网关实例名册不一致或回执已过期。",
  remote_unverified: "无法确认上游权限、账号或远端版本。",
  policy_unsupported: "站点限制无法安全继承，或不能同时维持两个有效版本。",
  waiting_gateways: "等待所有网关确认目标代次。",
  preflight: "网关未能验证候选模型目录或安全策略。",
  creation_pending: "创建结果待核对，系统不会重复创建。",
  creation_review: "上游可能已创建候选密钥。请在站点核对，未切换流量。",
  external_review: "已完成本地切换，尚无旧密钥停用证明。",
  needs_review: "本次轮换已停止，核对上游后可重新启用定时。",
  needs_preflight: "已关联站点账号，须逐项确认站点能力、权限和流量基线。",
  external_candidate: "需要提供新密钥并在站点确认旧密钥停用。",
  binding_changed: "站点绑定或配置已变化，请核对当前引用。",
  account_busy: "正在等待站点账号的其他任务结束。",
  read_failed: "状态读取失败，后台会稍后重试。",
  external_use: "旧版仍有来自其他消费者的用量，需要核对。",
  external_proof: "旧版已停止派发，请在原站点停用后核对。",
  candidate_review: "已切回旧版，请核对并处理未使用的候选。",
  revocation_unconfirmed: "停用请求已发出，正在等待站点确认。",
  draining: "等待切换前的请求和检测任务结束。",
  quiet: "等待连续 120 秒无旧版使用。",
  samples: "等待候选版本获得足够的真实成功样本。",
  observing: "样本数已达到要求，继续观察。",
  limited: "候选版本遇到限流。",
  failed: "候选请求失败，已停止放量。",
  latency: "候选版本的首包耗时超出基线。",
  incomplete: "等待完整的请求终态及计费回执。",
  no_baseline: "过去一小时内没有可用的成功基线。",
  missing_route: "仍有渠道、协议或模型缺少成功样本。",
  rejected: "上游拒绝了新凭据，已停止放量。",
  not_ready: "条件尚未满足，等待下次检查。",
};
const explain = (code?: string) =>
  code ? reasons[code] || "请核对站点和网关回执。" : "";
function message(error: unknown) {
  return error instanceof Error ? error.message : "状态暂不可用，稍后重试。";
}
function References({ items }: { items: Record<string, number> }) {
  return (
    <ul className="ur-references">
      {Object.entries(items).map(([name, slot]) => (
        <li key={name}>
          <span>{name}</span>
          <span>密钥 {slot + 1}</span>
        </li>
      ))}
    </ul>
  );
}
function Panel({ source, provider, slot }: Location) {
  const client = useQueryClient();
  const path =
    "/v1/sources/" + encodeURIComponent(source) + "/upstream-rotations";
  const queryKey = ["upstream-rotations", source];
  const pendingName = JSON.stringify([
    "upstream-rotation",
    source,
    provider,
    slot,
  ]);
  const [uncertain, setUncertain] = useState(
    () => sessionStorage.getItem(pendingName) || "",
  );
  const [feedback, setFeedback] = useState("");
  const [busy, setBusy] = useState(false);
  const [manual, setManual] = useState(false);
  const [remote, setRemote] = useState("");
  const [exclusive, setExclusive] = useState(false);
  const [confirmed, setConfirmed] = useState(false);
  const [confirmTag, setConfirmTag] = useState<string>();
  const [days, setDays] = useState<number>();
  const secret = useRef<HTMLInputElement>(null);
  const requestInFlight = useRef(false);
  const status = useQuery({
    queryKey,
    queryFn: ({ signal }) =>
      controlRequest<Status>(path, { signal, cache: "no-store" }),
    retry: false,
    refetchInterval: (q) =>
      q.state.data?.tasks.some((t) => !t.finished) ? 10000 : false,
    staleTime: 0,
  });
  const latest = status.data?.tasks.find((t) => t.providers[provider] === slot);
  const active = latest && !latest.finished ? latest : undefined;
  const cancel = !!confirmTag && confirmTag === active?.control_tag;
  const preview = useQuery({
    queryKey: [...queryKey, "preview", provider, slot],
    queryFn: ({ signal }) =>
      controlRequest<Preview>(path, {
        method: "POST",
        body: JSON.stringify({ action: "preview", provider, slot }),
        signal,
      }),
    enabled: !active && !!status.data && !uncertain,
    refetchOnWindowFocus: false,
    retry: false,
    gcTime: 0,
  });
  const p = preview.data;
  const manualInput = manual || !p?.automatic;
  const external = p?.kind === "external";
  const interval = days ?? p?.schedule?.interval_days ?? 90;
  const disabled =
    busy ||
    !!uncertain ||
    !p?.can_start ||
    preview.isFetching ||
    !!preview.error ||
    !confirmed ||
    !status.data ||
    !!status.error;
  const [hasSecret, setHasSecret] = useState(false);
  useEffect(() => {
    if (
      uncertain &&
      status.data?.tasks.some((t) => t.operation_id === uncertain)
    ) {
      sessionStorage.removeItem(pendingName);
      setUncertain("");
      setFeedback("");
    }
  }, [uncertain, pendingName, status.data]);
  async function downloadInventory() {
    if (requestInFlight.current) return;
    setBusy(true);
    requestInFlight.current = true;
    try {
      const { entries } = await controlRequest<{
        entries: Pick<Preview, "kind" | "reason" | "shared" | "providers">[];
      }>(path, {
        method: "POST",
        body: JSON.stringify({ action: "inventory" }),
      });
      const rows = entries.map((entry) => ({
        站点类型: entry.kind || "待核对",
        渠道及序号: Object.entries(entry.providers).map(([name, i]) => ({
          渠道: name,
          序号: i + 1,
        })),
        业务与检测共用: entry.shared,
        处理建议: explain(entry.reason),
      }));
      const url = URL.createObjectURL(
        new Blob([JSON.stringify(rows, null, 2)], { type: "application/json" }),
      );
      const link = document.createElement("a");
      link.href = url;
      link.download = "upstream-key-inventory.json";
      link.click();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
      setFeedback(
        "已导出 " + rows.length + " 项本地关联信息。执行前仍需逐项核对站点。",
      );
    } catch (e) {
      setFeedback(message(e));
    } finally {
      requestInFlight.current = false;
      setBusy(false);
    }
  }
  async function refresh() {
    setFeedback("");
    if (uncertain) {
      try {
        const receipt = await controlRequest<Status>(
          path + "?" + new URLSearchParams({ operation_id: uncertain }),
          { cache: "no-store" },
        );
        if (!receipt.tasks.some((t) => t.operation_id === uncertain)) {
          setFeedback("尚未查到原任务，请稍后再次查询。");
          return;
        }
        sessionStorage.removeItem(pendingName);
        setUncertain("");
      } catch (e) {
        setFeedback(message(e));
        return;
      }
    }
    await status.refetch();
    if (!active) await preview.refetch();
  }
  async function submit(
    action:
      | "start"
      | "cancel"
      | "recheck"
      | "schedule"
      | "archive"
      | "pause"
      | "resume",
    enable = false,
  ) {
    if (requestInFlight.current || uncertain) return;
    const op = action === "start" ? crypto.randomUUID() : active?.operation_id;
    requestInFlight.current = true;
    setBusy(true);
    setFeedback("");
    try {
      if (action === "start" && op) sessionStorage.setItem(pendingName, op);
      const body = JSON.stringify({
        action,
        provider,
        slot,
        operation_id: op,
        control_tag: active?.control_tag,
        confirmed: true,
        exclusive,
        binding: p?.binding,
        revision: p?.revision,
        enabled: enable,
        interval_days: interval,
        candidate:
          action === "start" && manualInput ? secret.current?.value : undefined,
        remote_id:
          action === "start" && manualInput && !external
            ? Number(remote)
            : undefined,
      });
      if (secret.current) secret.current.value = "";
      setHasSecret(false);
      if (action === "schedule") {
        const result = await controlRequest<{ enabled: boolean }>(path, {
          method: "POST",
          body,
        });
        if (result.enabled !== enable) throw new Error("策略结果待核对");
        await preview.refetch();
        setFeedback(enable ? "自动轮换已启用" : "自动轮换已关闭");
      } else {
        const result = await controlRequest<Status>(path, {
          method: "POST",
          body,
        });
        if (!result.tasks?.some((t) => t.operation_id === op))
          throw new Error("等待任务回执");
        sessionStorage.removeItem(pendingName);
        client.setQueryData(queryKey, result);
        await status.refetch();
      }
      setConfirmTag(undefined);
      setConfirmed(false);
      setExclusive(false);
    } catch (e) {
      if (
        action === "start" &&
        op &&
        !(e instanceof ApiError && e.status >= 400 && e.status < 500)
      ) {
        setUncertain(op);
        setFeedback("提交结果待确认。请查询原任务，避免重复创建。");
      } else {
        sessionStorage.removeItem(pendingName);
        setFeedback(message(e));
        if (action === "schedule") await preview.refetch();
        if (active) await status.refetch();
      }
    } finally {
      requestInFlight.current = false;
      setBusy(false);
    }
  }
  const diagnostic =
    feedback ||
    (uncertain
      ? "提交结果待确认，请查询原任务。"
      : status.error
        ? message(status.error)
        : !active && preview.error
          ? message(preview.error)
          : "");
  return (
    <>
      <div className="ur-content">
        {active ? (
          <section>
            <div className="ur-title">
              <strong>{stageNames[active.stage]}</strong>
              <span>第 {active.generation} 代</span>
            </div>
            <dl className="ur-metrics">
              {[
                ["新版份额", active.weight + "%"],
                ["已完成", active.samples.completed],
                ["鉴权拒绝", active.samples.rejected],
                ["限流", active.samples.limited],
                ["失败", active.samples.failed],
              ].map(([title, n]) => (
                <div key={title}>
                  <dt>{title}</dt>
                  <dd>{n}</dd>
                </div>
              ))}
            </dl>
            {active.can_hold && (
              <div className="ur-hold">
                <span>
                  {active.held
                    ? "已暂停推进，保持当前份额。异常保护仍然生效。"
                    : active.weight === 100
                      ? "暂停可推迟旧版停用。恢复后重新计算静默时间。"
                      : "暂停可保持当前份额，继续收集请求结果。"}
                </span>
                <button
                  type="button"
                  className="button small"
                  disabled={
                    busy || cancel || !!status.error || !active.control_tag
                  }
                  onClick={() => void submit(active.held ? "resume" : "pause")}
                >
                  {active.held ? "恢复推进" : "暂停推进"}
                </button>
              </div>
            )}
            <p>
              {explain(active.reason) ||
                "后台会继续核对各实例的状态，关闭窗口不影响进度。"}
            </p>
            <p>
              已取消 {active.samples.cancelled ?? 0} · 待核对{" "}
              {active.samples.unknown ?? 0} · 首包 P95{" "}
              {active.samples.p95_ms > 0
                ? Math.round(active.samples.p95_ms) + " ms"
                : "暂无数据"}
            </p>
            <References items={active.providers} />
            <h4>
              网关回执 · {status.data?.gateways.length} /{" "}
              {status.data?.expected}
            </h4>
            {status.data?.gateways.map((g) => (
              <div key={g.instance} className="ur-receipt">
                <strong>{g.instance}</strong>
                <span>
                  第 {g.generation} 代 · 排空中 {g.draining} ·{" "}
                  {g.check === "ready"
                    ? "目录已核对"
                    : g.check === "idle"
                      ? "无候选"
                      : g.check}
                </span>
              </div>
            ))}
            {active.sealed && <p>旧版已禁止重新启用，等待上游状态确认。</p>}
            {cancel && (
              <label className="ur-choice">
                <input
                  type="checkbox"
                  checked={confirmed}
                  onChange={(e) => setConfirmed(e.target.checked)}
                />
                {active.can_archive
                  ? "由我继续核对上游状态。归档会关闭定时，不代表旧密钥已经停用。"
                  : "确认原密钥仍然可信且可用，并停止本次轮换"}
              </label>
            )}
          </section>
        ) : p && !uncertain ? (
          <section>
            <div className="ur-title">
              <strong>
                影响范围 · {Object.keys(p.providers).length} 个渠道
              </strong>
              <span>配置版本 {p.revision}</span>
            </div>
            <p>
              {p.site} ·{" "}
              {p.kind === "external"
                ? "外部管理"
                : p.kind === "newapi"
                  ? "New API"
                  : p.kind === "sub2api"
                    ? "Sub2API"
                    : "待核对站点"}
            </p>
            <References items={p.providers} />
            <p>
              {p.shared
                ? "检测和业务共用同一密钥，将一起迁移。"
                : "独立的检测密钥保持原值。"}{" "}
              网关就绪 {p.ready} / {p.expected}。
              {p.baseline !== undefined &&
                p.can_start &&
                `最近一小时有 ${p.baseline} 次成功请求。`}
            </p>
            {p.can_start && (
              <p>
                在原密钥流量内按 1% → 10% → 100%
                放量。样本不足时等待自然流量，不额外发送收费推理。灰度首批请求仍可能失败。
                {p.kind === "external"
                  ? "外部管理的密钥须自行核对授权与额度，全量后需在站点停用旧版。"
                  : "校验分组、模型和费率。封闭回退后仅能向新版本恢复。"}
              </p>
            )}
            {p.reason && <p className="ur-warning">{explain(p.reason)}</p>}
            {p.can_start && (
              <>
                {p.automatic && (
                  <label className="ur-choice">
                    <input
                      type="checkbox"
                      checked={manual}
                      onChange={(e) => {
                        setManual(e.target.checked);
                        setHasSecret(false);
                      }}
                    />
                    手动提供候选密钥
                  </label>
                )}
                {manualInput && (
                  <div className="ur-fields">
                    <label>
                      新密钥
                      <input
                        type="password"
                        ref={secret}
                        autoComplete="new-password"
                        onChange={(e) => setHasSecret(!!e.target.value.trim())}
                      />
                    </label>
                    {!external && (
                      <label>
                        新密钥的远端 ID
                        <input
                          type="number"
                          min="1"
                          value={remote}
                          onChange={(e) => setRemote(e.target.value)}
                        />
                      </label>
                    )}
                  </div>
                )}
                {external && (
                  <p className="ur-warning">
                    请在站点核对权限、配额、费率和有效期。切换后由你在站点停用旧密钥，系统无法自动确认撤销。
                  </p>
                )}
                {!external && (
                  <label className="ur-choice">
                    <input
                      type="checkbox"
                      checked={exclusive}
                      onChange={(e) => setExclusive(e.target.checked)}
                    />
                    确认没有其他使用方，授权排空后在站点停用旧密钥
                  </label>
                )}
                <label className="ur-choice">
                  <input
                    type="checkbox"
                    checked={confirmed}
                    onChange={(e) => setConfirmed(e.target.checked)}
                  />
                  已核对使用范围、权限和费用，允许双版本并行
                </label>
              </>
            )}
            {p.schedule && !p.schedule.enabled && p.schedule.reason && (
              <p className="ur-warning">
                自动轮换已关闭。{explain(p.schedule.reason)}
              </p>
            )}
            {(p.automatic || p.schedule?.enabled) && (
              <div className="ur-schedule">
                <strong>自动轮换</strong>
                <span>
                  {p.schedule?.enabled
                    ? "已启用，每 " + p.schedule.interval_days + " 天"
                    : "默认关闭"}
                </span>
                {!p.schedule?.enabled && (
                  <label>
                    间隔天数
                    <input
                      type="number"
                      min="1"
                      max="365"
                      value={interval}
                      onChange={(e) => setDays(Number(e.target.value))}
                    />
                  </label>
                )}
                <button
                  className="button small"
                  disabled={
                    busy ||
                    (!p.schedule?.enabled &&
                      (disabled ||
                        !exclusive ||
                        manual ||
                        interval < 1 ||
                        interval > 365 ||
                        !Number.isInteger(interval)))
                  }
                  onClick={() => void submit("schedule", !p.schedule?.enabled)}
                >
                  {p.schedule?.enabled ? "关闭定时" : "启用定时"}
                </button>
                {p.schedule?.enabled && p.schedule.next_ms > 0 && (
                  <small>
                    下次核对时间为{" "}
                    {new Date(p.schedule.next_ms).toLocaleString("zh-CN", {
                      hour12: false,
                    })}
                  </small>
                )}
                {p.schedule?.enabled && p.schedule.reason && (
                  <small>{explain(p.schedule.reason)}</small>
                )}
              </div>
            )}
            <button
              className="button small"
              type="button"
              disabled={busy}
              onClick={() => void downloadInventory()}
            >
              导出此来源的密钥关联清单
            </button>
            {latest?.finished && (
              <p>
                最近一次轮换 · {stageNames[latest.stage]}{" "}
                {explain(latest.reason)}
              </p>
            )}
          </section>
        ) : (
          <p>
            {uncertain
              ? "等待确认本次操作"
              : status.isFetching || preview.isFetching
                ? "正在核对关联渠道和网关…"
                : "当前没有可用的预览"}
          </p>
        )}
      </div>
      <div className="ur-feedback" role={diagnostic ? "alert" : "status"}>
        {busy ? "正在提交…" : diagnostic}
      </div>
      <footer>
        <button
          className="button small"
          onClick={() => void refresh()}
          disabled={busy || status.isFetching || preview.isFetching}
        >
          {uncertain ? "查询原任务" : "刷新"}
        </button>
        {active ? (
          <>
            {(active.can_cancel || active.can_archive) && (
              <button
                className="button small"
                disabled={busy || !active.control_tag || !!status.error}
                onClick={() => {
                  setConfirmTag(cancel ? undefined : active.control_tag);
                  setConfirmed(false);
                }}
              >
                {active.can_archive
                  ? cancel
                    ? "取消归档"
                    : "人工接管"
                  : cancel
                    ? "继续轮换"
                    : "停止轮换"}
              </button>
            )}
            {cancel ? (
              <button
                className="button small"
                disabled={!confirmed || busy || !!status.error}
                onClick={() =>
                  void submit(active.can_archive ? "archive" : "cancel")
                }
              >
                {active.can_archive ? "确认归档" : "确认回退"}
              </button>
            ) : (
              (!active.external || active.stage === "preloading") && (
                <button
                  className="button small primary"
                  disabled={busy || !active.control_tag || !!status.error}
                  onClick={() => void submit("recheck")}
                >
                  重新核对
                </button>
              )
            )}
          </>
        ) : (
          <button
            className="button small primary"
            disabled={
              disabled ||
              (manualInput
                ? !hasSecret ||
                  (!external &&
                    (!Number.isSafeInteger(Number(remote)) ||
                      Number(remote) < 1))
                : !exclusive)
            }
            onClick={() => void submit("start")}
          >
            立即轮换
          </button>
        )}
      </footer>
    </>
  );
}

export function UpstreamRotation({
  source,
  provider,
  slot,
  dirty,
}: Location & { dirty: boolean }) {
  return (
    <Dialog.Root>
      <Dialog.Trigger asChild>
        <button
          type="button"
          className="button small ur-open"
          disabled={dirty}
          title={dirty ? "请先处理设置草稿" : "预览影响和轮换策略"}
          aria-label={`预览密钥 ${slot + 1} 的轮换影响`}
        >
          轮换
        </button>
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay ur-overlay" />
        <Dialog.Content className="ur-panel">
          <header>
            <div>
              <Dialog.Title>上游密钥轮换</Dialog.Title>
              <Dialog.Description>
                {provider} · 密钥 {slot + 1}
              </Dialog.Description>
            </div>
            <Dialog.Close asChild>
              <button aria-label="关闭轮换" className="settings-icon-button">
                <X size={18} />
              </button>
            </Dialog.Close>
          </header>
          <Panel source={source} provider={provider} slot={slot} />
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
