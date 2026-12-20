import {
  useEffect,
  useEffectEvent,
  useRef,
  useState,
  type ReactNode,
} from "react";
import * as Dialog from "@radix-ui/react-dialog";
import { useQueries, useQueryClient } from "@tanstack/react-query";
import { ApiError, controlRequest } from "./api";
import { CompactDialogHeader } from "./CompactDialog";
import { Check } from "./icons";
import type { ConsoleSource } from "./SourceSettings";
import {
  routeGroupModelLabel,
  routeGroupsOptions,
  routeGroupsPath,
  type RouteGroups,
} from "./routeGroupData";
import {
  customChannelProvider,
  customChannelsKey,
  customChannelsPath,
  type CustomChannel,
  type CustomChannelCheck,
} from "./customChannels";

type RouteSource = {
  id: string;
  name: string;
  view?: RouteGroups;
  failed: boolean;
};
const channelURL = (id: string) =>
  `${customChannelsPath}/${encodeURIComponent(id)}`;

export function CustomChannelSaved({ dismiss }: { dismiss: () => void }) {
  const onDismiss = useEffectEvent(dismiss);
  useEffect(() => {
    const timer = window.setTimeout(() => onDismiss(), 3000);
    return () => window.clearTimeout(timer);
  }, []);
  return (
    <div className="route-order-toast" role="status">
      <Check size={15} aria-hidden="true" />
      渠道已保存
    </div>
  );
}

export function CustomChannelDialog({
  user,
  channel,
  mode,
  model,
  sources,
  sourcesUnavailable,
  close,
}: {
  user: string;
  channel: CustomChannel;
  mode: "check" | "route";
  model: string;
  sources: ConsoleSource[];
  sourcesUnavailable: boolean;
  close: () => void;
}) {
  const views = useQueries({
    queries:
      mode === "route"
        ? sources.map((source) => routeGroupsOptions(source.id))
        : [],
  });
  if (mode === "check") {
    return (
      <CheckChannelDialog
        user={user}
        channel={channel}
        initialModel={model}
        close={close}
      />
    );
  }
  return (
    <AttachChannelDialog
      channel={channel}
      sourcesUnavailable={sourcesUnavailable}
      routes={sources.map((source, index) => ({
        id: source.id,
        name: source.name,
        view: views[index].data,
        failed: views[index].isError,
      }))}
      close={close}
    />
  );
}

function CustomDialog({
  title,
  name,
  busy = false,
  close,
  children,
  footer,
}: {
  title: string;
  name?: string;
  busy?: boolean;
  close: () => void;
  children: ReactNode;
  footer: ReactNode;
}) {
  const opener = useRef<HTMLElement | null>(null);
  return (
    <Dialog.Root
      open
      onOpenChange={(open) => {
        if (!open && !busy) close();
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay" />
        <Dialog.Content
          className="guide-dialog compact-dialog custom-channel-dialog"
          aria-describedby={undefined}
          onOpenAutoFocus={() => {
            opener.current = document.activeElement as HTMLElement;
          }}
          onCloseAutoFocus={(event) => {
            event.preventDefault();
            opener.current?.focus({ preventScroll: true });
          }}
        >
          <CompactDialogHeader busy={busy} context={name}>
            {title}
          </CompactDialogHeader>
          <div className="compact-dialog-scroll custom-channel-dialog-body">
            {children}
          </div>
          <footer className="compact-dialog-footer">{footer}</footer>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

function CheckChannelDialog({
  user,
  channel,
  initialModel,
  close,
}: {
  user: string;
  channel: CustomChannel;
  initialModel: string;
  close: () => void;
}) {
  const cache = useQueryClient();
  const [model, setModel] = useState(
    channel.models.includes(initialModel)
      ? initialModel
      : (channel.models[0] ?? ""),
  );
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const lock = useRef(false);
  const [checks, setChecks] = useState(channel.checks);
  const check = checks[model];
  async function run() {
    if (lock.current || !model) return;
    lock.current = true;
    setBusy(true);
    setError("");
    try {
      const result = await controlRequest<CustomChannelCheck>(
        channelURL(channel.id) + "/check",
        {
          method: "POST",
          body: JSON.stringify({ model }),
          signal: AbortSignal.timeout(50_000),
        },
      );
      if (!result?.checked_at) throw new Error("检测结果待确认，请刷新渠道。");
      setChecks((previous) => ({ ...previous, [model]: result }));
      cache.setQueryData<{ data: CustomChannel[] }>(
        customChannelsKey(user),
        (old) =>
          old && {
            data: old.data.map((item) =>
              item.id === channel.id
                ? { ...item, checks: { ...item.checks, [model]: result } }
                : item,
            ),
          },
      );
    } catch (error) {
      setError(
        error instanceof Error ? error.message : "检测结果待确认，请刷新渠道。",
      );
      void cache.invalidateQueries({ queryKey: customChannelsKey(user) });
      void cache.invalidateQueries({ queryKey: ["management-query", user] });
    } finally {
      lock.current = false;
      setBusy(false);
    }
  }
  const verdict =
    check?.verdict === "pass"
      ? "质量检测通过"
      : check?.verdict === "fail"
        ? "质量检测未通过"
        : check?.verdict === "error"
          ? "质量结果待确认"
          : "";
  return (
    <CustomDialog
      title="检测模型"
      name={channel.name}
      busy={busy}
      close={close}
      footer={
        <>
          <Dialog.Close className="button small ghost" disabled={busy}>
            关闭
          </Dialog.Close>
          <button
            className="button small primary"
            disabled={busy || !model}
            onClick={() => void run()}
          >
            {busy ? "检测中…" : "开始检测"}
          </button>
        </>
      }
    >
      <label className="dialog-field">
        模型
        <select
          value={model}
          disabled={busy}
          onChange={(event) => {
            setModel(event.target.value);
            setError("");
          }}
        >
          {channel.models.map((name) => (
            <option key={name}>{name}</option>
          ))}
        </select>
      </label>
      <p
        className="custom-channel-feedback"
        role={error || check?.status === "error" ? "alert" : "status"}
      >
        {error ||
          (busy
            ? "正在请求上游模型…"
            : check
              ? [
                  check.status === "success" ? "可用" : "检测失败",
                  verdict,
                  check.message,
                  check.duration_ms ? `${check.duration_ms} ms` : "",
                ]
                  .filter(Boolean)
                  .join(" · ")
              : "未检测")}
      </p>
    </CustomDialog>
  );
}

type PendingAttach = {
  source: string;
  group: string;
  model: string;
  operation: string;
};

function AttachChannelDialog({
  channel,
  routes,
  sourcesUnavailable,
  close,
}: {
  channel: CustomChannel;
  routes: RouteSource[];
  sourcesUnavailable: boolean;
  close: () => void;
}) {
  const cache = useQueryClient();
  const [source, setSource] = useState("");
  const [groupID, setGroupID] = useState("");
  const [busy, setBusy] = useState(false);
  const [pending, setPending] = useState<PendingAttach>();
  const [message, setMessage] = useState("");
  const [applied, setApplied] = useState(false);
  const lock = useRef(false);
  const view = routes.find((route) => route.id === source)?.view;
  const provider = customChannelProvider(channel.id);
  const groups =
    view?.groups.filter((group) => channel.models.includes(group.model)) ?? [];
  const group = groups.find((item) => item.id === groupID);
  const refresh = () => {
    for (const name of [
      "route-groups",
      "channel-management",
      "management-query",
      "channel-routes",
      "catalog",
      "control-catalog",
    ])
      void cache.invalidateQueries({ queryKey: [name] });
  };
  async function submit() {
    if (lock.current || (!pending && (!group || !view?.writable))) return;
    const operation = pending ?? {
      source,
      group: group!.id,
      model: group!.model,
      operation: crypto.randomUUID(),
    };
    lock.current = true;
    setBusy(true);
    setApplied(false);
    setMessage("");
    try {
      const result = await controlRequest<RouteGroups>(
        routeGroupsPath(operation.source),
        {
          method: "POST",
          signal: AbortSignal.timeout(50_000),
          body: JSON.stringify(
            pending
              ? { action: "reconcile", operation_id: operation.operation }
              : {
                  action: "custom_channel",
                  channel_id: channel.id,
                  id: operation.group,
                  model: operation.model,
                  operation_id: operation.operation,
                  revision: view!.revision,
                },
          ),
        },
      );
      if (
        !result?.groups?.some(
          (item) =>
            item.id === operation.group &&
            item.model === operation.model &&
            item.channels.includes(provider),
        )
      )
        throw new Error("回执未确认目标分组已接入渠道。");
      if (result.persistence_pending)
        throw new Error("渠道已加入在线分组，恢复配置待确认。");
      setPending(undefined);
      setApplied(true);
      setMessage("渠道已加入路由。");
      refresh();
    } catch (error) {
      const rejected =
        !pending &&
        error instanceof ApiError &&
        error.code !== "routing_unconfirmed" &&
        [400, 401, 403, 404, 409, 413, 422].includes(error.status);
      setPending(rejected ? undefined : operation);
      const detail =
        error instanceof Error ? error.message : "无法提交路由修改";
      setMessage(rejected ? detail : `${detail} 请核对原操作。`);
      refresh();
    } finally {
      lock.current = false;
      setBusy(false);
    }
  }
  const attached = routes.flatMap((route) =>
    (route.view?.groups ?? [])
      .filter((item) => item.channels.includes(provider))
      .map((item) => `${route.name} · ${routeGroupModelLabel(item)}`),
  );
  return (
    <CustomDialog
      title="路由接入"
      name={channel.name}
      busy={busy}
      close={close}
      footer={
        <>
          <Dialog.Close className="button small ghost" disabled={busy}>
            {pending ? "关闭并查看当前分组" : "关闭"}
          </Dialog.Close>
          <button
            className="button small primary"
            disabled={
              busy ||
              (!pending &&
                (!group ||
                  !view?.writable ||
                  group.channels.includes(provider)))
            }
            onClick={() => void submit()}
          >
            {busy ? "处理中…" : pending ? "核对接入结果" : "加入分组"}
          </button>
        </>
      }
    >
      <fieldset className="dialog-field-grid" disabled={busy || !!pending}>
        <label className="dialog-field">
          uni-api 来源
          <select
            value={source}
            onChange={(event) => {
              setSource(event.target.value);
              setGroupID("");
              setMessage("");
            }}
          >
            <option value="">
              {sourcesUnavailable
                ? "来源读取中或暂不可用"
                : routes.length
                  ? "选择来源"
                  : "暂无来源"}
            </option>
            {routes.map((route) => (
              <option key={route.id} value={route.id}>
                {route.name}
              </option>
            ))}
          </select>
        </label>
        <label className="dialog-field">
          路由分组
          <select
            value={groupID}
            onChange={(event) => {
              setGroupID(event.target.value);
              setMessage("");
            }}
            disabled={!view?.writable}
          >
            <option value="">选择路由分组</option>
            {groups.map((item) => (
              <option
                key={item.id}
                value={item.id}
                disabled={item.channels.includes(provider)}
              >
                {routeGroupModelLabel(item)}
                {item.channels.includes(provider) ? " · 已接入" : ""}
              </option>
            ))}
          </select>
        </label>
      </fieldset>
      <p
        className="custom-channel-feedback"
        role={message && !applied ? "alert" : "status"}
      >
        {message ||
          (source &&
            (!view
              ? routes.find((route) => route.id === source)?.failed
                ? "此来源的路由分组当前不可读取。"
                : "正在读取路由分组…"
              : !view.writable
                ? "此来源尚未启用可写的路由分组。"
                : !groups.length
                  ? "此来源暂无匹配对外模型的分组。"
                  : group?.legacy_key_id
                    ? "添加后，旧模型路由将切换到该分组的固定渠道顺序。"
                    : ""))}
      </p>
      {attached.length > 0 && (
        <details>
          <summary>已接入分组（{attached.length}）</summary>
          <ul>
            {attached.map((name, index) => (
              <li key={index}>{name}</li>
            ))}
          </ul>
        </details>
      )}
    </CustomDialog>
  );
}
