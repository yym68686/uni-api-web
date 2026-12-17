import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { controlRequest } from "./api";
import "./credential-rotations.css";

interface Binding {
  channel_id: string;
  caller_id: string;
  label?: string;
  split_control?: boolean;
  rotation_days?: number;
}
interface Job {
  channel_id: string;
  state: string;
  operation_id: string;
  updated_at: string;
  credential_id?: string;
  old_id: string;
  reason?: string;
  no_rollback?: boolean;
  consumers?: string[];
  workers?: string[];
  usage?: Activity;
  old_usage?: Activity;
}
interface Activity {
  completed: number;
  rejected: number;
  failed: number;
  requests: number;
  in_flight: number;
  last_used_ms: number;
}
interface Receipt {
  accepted: string[];
  activity: Record<string, Activity>;
  boot_id: string;
  instance_id: string;
  applied_revision: number;
  revision: number;
}
interface Status {
  jobs: Job[];
  bindings: Binding[] | null;
  gateways: Receipt[] | null;
  expected_gateways: number;
  expected_consumers: number;
  consumers?: {
    worker: string;
    channel_id: string;
    active_id: string;
    generation: number;
  }[];
  applied_revision: number;
  policy_revision: number;
  strict_roles: boolean;
}
const phaseNames: Record<string, string> = {
  preparing: "准备新凭据",
  publishing: "等待网关同步",
  validating: "校验模型目录",
  switching: "核对渠道提交",
  draining: "等待旧请求结束",
  revoking: "等待撤销回执",
  cleanup: "清理旧凭据",
  completed: "轮换完成",
  cancelled: "已取消",
  rolled_back: "已回退",
  discarding: "撤下候选版本",
  discard_cleanup: "清理候选版本",
  rolling_back: "重新校验旧版",
  rollback_draining: "等待新版请求结束",
  rollback_revoking: "撤销新版",
  rollback_cleanup: "清理新版",
};
const reasons: Record<string, string> = {
  usage_failed: "新版出现认证、限额或请求异常，已暂停自动撤销",
  instance_changed: "实例已变化，请核对实际在服进程",
  credential_mismatch: "身份或版本未通过核对",
  waiting_for_peers: "等待共用旧密钥的其他渠道完成切换",
  gateway_not_ready: "网关版本未对齐",
  consumer_not_ready: "部分消费端尚未确认",
  waiting_for_drain: "正在观察旧版用量",
  revocation_pending: "部分网关尚未撤销",
  configuration_changed: "来源版本已变化，请核对配置",
  catalog_changed: "模型目录或渠道版本有变化",
  validation_failed: "消费端校验未通过",
  target_changed: "目标与绑定不一致",
};
const final = new Set(["completed", "cancelled", "rolled_back"]);
const alias = (id?: string) => (id ? id.slice(-10) : "—");

export function CredentialRotations({ source }: { source: string }) {
  const path =
    "/v1/sources/" + encodeURIComponent(source) + "/credential-rotations";
  const [selection, setSelection] = useState("");
  const [uncertain, setUncertain] = useState(false);
  const [busy, setBusy] = useState(false);
  const query = useQuery({
    queryKey: ["credential-rotations", source],
    queryFn: ({ signal }) => controlRequest<Status>(path, { signal }),
    refetchInterval: (q) =>
      q.state.data?.jobs.some((j) => !final.has(j.state)) ? 5000 : 30000,
    staleTime: 0,
    retry: false,
  });
  const data = query.data;
  const bindings = data?.bindings ?? [];
  const selected =
    bindings.find((b) => b.channel_id === selection) ?? bindings[0];
  const jobs = (data?.jobs ?? []).filter(
    (j) => j.channel_id === selected?.channel_id,
  );
  const current = jobs[0];
  const gateways = data?.gateways ?? [];
  const applied = gateways.filter(
    (r) =>
      r.revision === data?.policy_revision &&
      r.applied_revision === data?.applied_revision,
  );
  const ready =
    !!data?.strict_roles &&
    applied.length > 0 &&
    applied.length === data.expected_gateways &&
    applied.length === gateways.length;
  const active = current && !final.has(current.state);
  const processes =
    data?.consumers?.filter((c) => c.channel_id === selected?.channel_id) ?? [];
  const shared = processes.some((p) => p.active_id === selected?.caller_id);
  const peers = shared
    ? bindings.filter((b) => b.caller_id === selected?.caller_id)
    : selected
      ? [selected]
      : [];
  const bound =
    !!data &&
    peers.every(
      (b) =>
        data.expected_consumers > 0 &&
        data.consumers?.filter((c) => c.channel_id === b.channel_id).length ===
          data.expected_consumers,
    );
  const locked = busy || query.isError || query.isFetching || uncertain;
  const canStart =
    ready && bound && !data?.jobs.some((j) => !final.has(j.state));
  const due =
    current?.state === "completed" && selected?.rotation_days
      ? new Date(
          new Date(current.updated_at).getTime() +
            selected.rotation_days * 86400000,
        )
      : null;
  async function perform(action: string) {
    if (!selected || !data || locked) return;
    if (
      action === "emergency_revoke" &&
      !window.confirm(
        `立即撤销旧版 ${alias(current?.old_id)} 会拒绝仍使用它的请求，且无法回退。确认继续？`,
      )
    )
      return;
    setBusy(true);
    try {
      await controlRequest<Job>(path, {
        method: "POST",
        body: JSON.stringify({
          action,
          channel_id: selected.channel_id,
          operation_id:
            action === "start" ? crypto.randomUUID() : current?.operation_id,
          expected_revision: data.applied_revision,
        }),
      });
    } catch {
      setUncertain(true);
    } finally {
      await query.refetch();
      setBusy(false);
    }
  }
  return (
    <section className="rot-panel">
      <div className="rot-heading">
        <strong>业务密钥</strong>
        <button
          className="button small"
          disabled={busy || query.isFetching}
          onClick={async () => {
            const result = await query.refetch();
            if (result.isSuccess) setUncertain(false);
          }}
        >
          刷新
        </button>
      </div>
      <div className="rot-message" role="status">
        {query.isError
          ? "暂时无法读取轮换状态"
          : query.isPending
            ? "正在读取版本"
            : !selected
              ? "此来源尚未绑定消费渠道"
              : busy
                ? "正在提交"
                : uncertain
                  ? "提交结果待核对，请刷新查看任务状态"
                  : ready
                    ? bound
                      ? "网关与消费进程已确认"
                      : "等待全部消费进程确认"
                    : "等待身份分离和网关确认"}
      </div>
      {selected && data && (
        <>
          <label>
            消费渠道
            <select
              value={selected.channel_id}
              onChange={(e) => {
                setSelection(e.target.value);
              }}
              disabled={busy}
            >
              {bindings.map((b) => (
                <option key={b.channel_id} value={b.channel_id}>
                  {b.label ?? alias(b.channel_id)} · {alias(b.caller_id)}
                </option>
              ))}
            </select>
          </label>
          <div className="rot-heading">
            <strong>
              {current
                ? (phaseNames[current.state] ?? current.state)
                : "尚未轮换"}
            </strong>
            <span>
              已同步 {applied.length} / {data.expected_gateways}
            </span>
          </div>
          <div className="rot-message">
            {current?.reason
              ? (reasons[current.reason] ?? "等待消费端检查")
              : current?.no_rollback || (selected.split_control && !current)
                ? "已启用单向迁移，禁止恢复旧密钥"
                : "普通用户的 API Key 保持不变"}
          </div>
          <div className="rot-heading">
            <span>
              在线进程 {processes.length} / {data.expected_consumers}
            </span>
            <span>当前代次 {processes[0]?.generation ?? "—"}</span>
          </div>
          {peers.length > 1 && (
            <small>
              本次将同时切换{" "}
              {peers.map((b) => b.label ?? alias(b.channel_id)).join("、")}
              ，全部排空后撤销共享旧版。
            </small>
          )}
          {due && (
            <small>
              {due.getTime() - Date.now() < 604800000
                ? "轮换即将到期"
                : "下次定期轮换"}{" "}
              · {due.toLocaleDateString()}
            </small>
          )}
          <div className="rot-versions">
            {Array.from(
              new Set(
                [
                  current?.old_id ?? selected.caller_id,
                  current?.credential_id,
                ].filter((v): v is string => !!v),
              ),
            ).map((id) => {
              const records = gateways
                .map((g) => g.activity?.[id])
                .filter(Boolean);
              const saved =
                id === current?.old_id ? current?.old_usage : current?.usage;
              if (!records.length && saved) records.push(saved);
              const completed = records.reduce((v, a) => v + a.completed, 0);
              const last = Math.max(0, ...records.map((a) => a.last_used_ms));
              const accepted = gateways.filter((g) =>
                g.accepted.includes(id),
              ).length;
              return (
                <div key={id}>
                  <code>{alias(id)}</code>
                  <span>
                    {gateways.length ? accepted + " 个实例接受" : "待确认"}
                  </span>
                  <span>
                    {records.reduce((v, a) => v + a.requests, 0)} 次 · 在途{" "}
                    {records.reduce((v, a) => v + a.in_flight, 0)}
                  </span>
                  <small>
                    {completed
                      ? "已完成 " + completed + " 次业务请求"
                      : "暂无完成的业务样本"}
                  </small>
                  <small>
                    拒绝 {records.reduce((v, a) => v + a.rejected, 0)} · 失败{" "}
                    {records.reduce((v, a) => v + a.failed, 0)}
                  </small>
                  <small>
                    最近使用{" "}
                    {last ? new Date(last).toLocaleString() : "暂无样本"}
                  </small>
                </div>
              );
            })}
          </div>
          <fieldset
            className="rot-actions"
            aria-label="轮换操作"
            disabled={locked}
          >
            {!active && (
              <button
                className="button primary"
                disabled={!canStart}
                onClick={() => void perform("start")}
              >
                轮换密钥
              </button>
            )}
            {active &&
              ["preparing", "publishing", "validating"].includes(
                current.state,
              ) && (
                <button
                  className="button small"
                  onClick={() => void perform("cancel")}
                >
                  取消轮换
                </button>
              )}
            {active && current.state === "draining" && !current.no_rollback && (
              <button
                className="button small"
                onClick={() => void perform("rollback")}
              >
                安全回退
              </button>
            )}
            {active && current.state === "draining" && (
              <button
                className="button small"
                onClick={() => void perform("emergency_revoke")}
              >
                紧急撤销旧版
              </button>
            )}
            {active &&
              [
                "configuration_changed",
                "gateway_not_ready",
                "revocation_pending",
                "instance_changed",
                "consumer_not_ready",
              ].includes(current.reason ?? "") && (
                <button
                  className="button small"
                  onClick={() => void perform("revalidate")}
                >
                  核对并重新验证
                </button>
              )}
          </fieldset>
          <details>
            <summary>实例与排空回执</summary>
            {gateways.map((g) => (
              <div className="rot-heading" key={g.boot_id}>
                <span>
                  网关 {alias(g.instance_id)} · {g.boot_id.slice(0, 16)}
                </span>
                <span>
                  配置 {g.applied_revision} · 策略 {g.revision}
                </span>
              </div>
            ))}
            {processes.map((p) => (
              <div className="rot-heading" key={p.worker}>
                <span>
                  消费进程 {alias(p.worker)} · 第 {p.generation} 代
                </span>
                <span>
                  版本 {alias(p.active_id)}
                  {current?.consumers?.includes(p.worker) && " · 已排空"}
                </span>
              </div>
            ))}
          </details>
          {jobs.length > 0 && (
            <details>
              <summary>轮换记录</summary>
              {jobs.map((j) => (
                <div className="rot-heading" key={j.operation_id}>
                  <time>{new Date(j.updated_at).toLocaleString()}</time>
                  <span>{phaseNames[j.state] ?? j.state}</span>
                  <code>{alias(j.operation_id)}</code>
                </div>
              ))}
            </details>
          )}
        </>
      )}
    </section>
  );
}
