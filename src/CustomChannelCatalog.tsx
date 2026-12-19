import {
  useEffect,
  useEffectEvent,
  useRef,
  useState,
  type ReactNode,
} from "react";
import * as Dialog from "@radix-ui/react-dialog";
import { useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, controlRequest } from "./api";
import { CompactDialogHeader } from "./CompactDialog";
import { CreateChannel } from "./CreateChannel";
import { Check, RefreshCw } from "./icons";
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
  customChannelsOptions,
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
      已保存，可在「自定义渠道」查看
    </div>
  );
}

export function CustomChannelCatalog({
  user,
  sources,
  sourcesUnavailable,
  onSaved,
}: {
  user: string;
  sources: ConsoleSource[];
  sourcesUnavailable: boolean;
  onSaved: () => void;
}) {
  const channels = useQuery(customChannelsOptions(user));
  const views = useQueries({
    queries: sources.map((source) => routeGroupsOptions(source.id)),
  });
  const routes: RouteSource[] = sources.map((source, index) => ({
    id: source.id,
    name: source.name,
    view: views[index].data,
    failed: views[index].isError,
  }));
  const uncertain =
    sourcesUnavailable || routes.some((route) => !route.view || route.failed);
  const [search, setSearch] = useState("");
  const [error, setError] = useState("");
  const [active, setActive] = useState<{
    id: string;
    mode: "check" | "route";
  }>();
  const channel = channels.data?.data.find((item) => item.id === active?.id);
  const query = search.trim().toLowerCase();
  const rows =
    channels.data?.data.filter((item) =>
      [item.name, ...item.models].some((text) =>
        text.toLowerCase().includes(query),
      ),
    ) ?? [];
  return (
    <section className="data-panel custom-channels" aria-label="自定义渠道">
      <div className="management-filterbar custom-channel-toolbar">
        <label className="search-field">
          <input
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            aria-label="搜索自定义渠道"
            placeholder="搜索渠道或模型…"
          />
        </label>
        <div className="management-actions">
          <button
            type="button"
            className="button small"
            aria-label="刷新自定义渠道"
            onClick={() => {
              void channels.refetch();
              for (const view of views) void view.refetch();
            }}
          >
            <RefreshCw
              size={15}
              className={channels.isFetching ? "spin" : undefined}
            />
          </button>
          <CreateChannel user={user} onSaved={onSaved} />
        </div>
      </div>
      <div
        className="table-scroll"
        role="region"
        aria-label="自定义渠道列表"
        tabIndex={0}
      >
        <table className="channel-table custom-channel-table">
          <thead>
            <tr>
              <th scope="col">渠道</th>
              <th scope="col">模型</th>
              <th scope="col">检测</th>
              <th scope="col">路由接入</th>
              <th scope="col">操作</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((item) => {
              const provider = customChannelProvider(item.id);
              const attached = routes.flatMap((route) =>
                (route.view?.groups ?? [])
                  .filter((group) => group.channels.includes(provider))
                  .map(
                    (group) => `${route.name} · ${routeGroupModelLabel(group)}`,
                  ),
              );
              const tested = Object.values(item.checks);
              return (
                <tr key={item.id}>
                  <th scope="row">{item.name}</th>
                  <td>{item.models.length} 个模型</td>
                  <td>
                    {tested.length
                      ? `${tested.filter((check) => check.status === "success").length}/${tested.length} 可用`
                      : "未检测"}
                  </td>
                  <td>
                    <span
                      className="custom-channel-attachment"
                      title={attached.join("、")}
                    >
                      {attached.length
                        ? `${attached.length} 个分组${uncertain ? " · 部分来源待确认" : ""}`
                        : uncertain
                          ? "接入状态待确认"
                          : "未接入"}
                    </span>
                  </td>
                  <td>
                    <div className="custom-channel-row-actions">
                      <button
                        className="button small"
                        onClick={() =>
                          setActive({ id: item.id, mode: "check" })
                        }
                      >
                        检测模型
                      </button>
                      <button
                        className="button small"
                        onClick={() =>
                          setActive({ id: item.id, mode: "route" })
                        }
                      >
                        加入路由
                      </button>
                    </div>
                  </td>
                </tr>
              );
            })}
            {!rows.length && (
              <tr>
                <td colSpan={5}>
                  {channels.isError ? (
                    <button
                      className="button small"
                      onClick={() => setError(channels.error.message)}
                    >
                      读取失败 · 查看详情
                    </button>
                  ) : channels.isPending ? (
                    "正在读取自定义渠道…"
                  ) : query ? (
                    "没有匹配的渠道"
                  ) : (
                    "暂无自定义渠道"
                  )}
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
      {error && (
        <CustomDialog
          title="读取自定义渠道失败"
          close={() => setError("")}
          footer={<Dialog.Close className="button small">关闭</Dialog.Close>}
        >
          <p role="alert">{error}</p>
        </CustomDialog>
      )}
      {channel && active?.mode === "check" && (
        <CheckChannelDialog
          user={user}
          channel={channel}
          close={() => setActive(undefined)}
        />
      )}
      {channel && active?.mode === "route" && (
        <AttachChannelDialog
          channel={channel}
          routes={routes}
          close={() => setActive(undefined)}
        />
      )}
    </section>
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
  close,
}: {
  user: string;
  channel: CustomChannel;
  close: () => void;
}) {
  const cache = useQueryClient();
  const [model, setModel] = useState(channel.models[0] ?? "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const lock = useRef(false);
  const check = channel.checks[model];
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
  close,
}: {
  channel: CustomChannel;
  routes: RouteSource[];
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
      title="加入路由"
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
            <option value="">选择来源</option>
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
