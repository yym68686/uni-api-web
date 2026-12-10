import { useEffect, useEffectEvent, useId, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import * as Dialog from "@radix-ui/react-dialog";
import { ApiError, controlRequest } from "./api";
import { CompactDialogHeader } from "./CompactDialog";
import { providerId } from "./format";
import { Check, Pencil } from "./icons";

const path = "/v1/channel-remarks";
const maximumLength = 1000;
const emptyRemark = { remark: "", revision: 0 };

type RemarkTarget = { source_id: string; provider: string };
type RemarkEntry = RemarkTarget & typeof emptyRemark;
export type EditorTarget = RemarkTarget & { label: string; opener: HTMLButtonElement };

export function useChannelRemarks(session: string, enabled: boolean) {
  const client = useQueryClient();
  const queryKey = ["channel-remarks", session];
  const query = useQuery({
    queryKey,
    enabled,
    staleTime: 30_000,
    retry: false,
    queryFn: async ({ signal }) => {
      const response = await controlRequest<{ data: RemarkEntry[] }>(path, { signal });
      return new Map(response.data.map(entry => [providerId(entry), entry]));
    },
  });
  async function save(target: RemarkTarget, remark: string, revision: number) {
    const { source_id, provider } = target;
    const entry = await controlRequest<RemarkEntry>(path, {
      method: "PUT",
      redirect: "error",
      body: JSON.stringify({ source_id, provider, remark, revision }),
    });
    if (entry?.source_id !== source_id || entry.provider !== provider || entry.remark !== remark || entry.revision !== revision + 1) {
      throw new Error("未收到有效的备注保存回执。");
    }
    await client.cancelQueries({ queryKey, exact: true });
    client.setQueryData<typeof query.data>(queryKey, current => new Map(current || []).set(providerId(entry), entry));
    void client.invalidateQueries({ queryKey, exact: true });
  }
  return { ...query, save };
}

export function ChannelRemarkCell({ target, label, remark, unavailable, edit }: {
  target?: RemarkTarget;
  label: string;
  remark?: string;
  unavailable: boolean;
  edit: (target: EditorTarget) => void;
}) {
  return <td className="column-remark">
    {target ? <button type="button" className="channel-remark-button" aria-label={`编辑 ${label} 的备注`} aria-description={remark || undefined}
      title={remark || (unavailable ? "读取备注" : "添加备注")}
      onClick={event => edit({ ...target, label, opener: event.currentTarget })}>
      <Pencil size={13} aria-hidden="true" />
      <span className={remark ? undefined : "muted"}>{remark || (unavailable ? "查看" : "添加")}</span>
    </button> : <span className="muted">—</span>}
  </td>;
}

export function ChannelRemarkEditor({ target, query, close, saved }: {
  target: EditorTarget;
  query: ReturnType<typeof useChannelRemarks>;
  close: () => void;
  saved: () => void;
}) {
  const field = useId();
  const entry = query.data && (query.data.get(providerId(target)) ?? emptyRemark);
  const [baseline, setBaseline] = useState<typeof emptyRemark>();
  const [draft, setDraft] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<{ text: string; verify: boolean }>();
  const [review, setReview] = useState<typeof emptyRemark>();
  const submitting = useRef(false);
  const original = baseline ?? entry;
  const value = draft ?? original?.remark ?? "";
  const length = Array.from(value).length;
  const nextRemark = value.trim() ? value : "";

  async function submit() {
    if (!original || submitting.current || problem?.verify || length > maximumLength || nextRemark === original.remark) return;
    submitting.current = true;
    setBusy(true);
    setBaseline(original);
    setDraft(value);
    setProblem(undefined);
    setReview(undefined);
    try {
      await query.save(target, nextRemark, original.revision);
      saved();
    } catch (error) {
      const definite = error instanceof ApiError && [400, 401, 403, 404, 405, 413, 415, 422].includes(error.status);
      const conflict = error instanceof ApiError && error.status === 409;
      const text = error instanceof Error && error.message ? error.message : "请求失败。";
      setProblem({ text: definite || conflict ? text : `保存结果尚未确认。${text}`, verify: !definite });
    } finally {
      submitting.current = false;
      setBusy(false);
    }
  }

  async function verify() {
    if (submitting.current) return;
    submitting.current = true;
    setBusy(true);
    try {
      const result = await query.refetch({ throwOnError: true });
      if (!result.data) throw new Error("备注读取失败。");
      const latest = result.data.get(providerId(target)) ?? emptyRemark;
      if (latest.remark === nextRemark) {
        saved();
        return;
      }
      setBaseline(latest);
      setReview(latest);
      setProblem(undefined);
    } catch (error) {
      const text = error instanceof Error ? error.message : "读取失败，请重试。";
      setProblem({ text: `无法核对保存结果。${text}`, verify: true });
    } finally {
      submitting.current = false;
      setBusy(false);
    }
  }

  return <Dialog.Root open onOpenChange={open => { if (!open && !submitting.current) close(); }}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="guide-dialog compact-dialog channel-remark-dialog"
        onEscapeKeyDown={event => { if (submitting.current) event.preventDefault(); }}
        onPointerDownOutside={event => event.preventDefault()}
        onCloseAutoFocus={event => { event.preventDefault(); if (target.opener.isConnected) target.opener.focus({ preventScroll: true }); }}>
        <CompactDialogHeader context={target.label} busy={busy}>编辑渠道备注</CompactDialogHeader>
        <form onSubmit={event => { event.preventDefault(); void submit(); }}>
          <div className="compact-dialog-scroll">
            {original ? <>
              <label htmlFor={field}>备注</label>
              <textarea id={field} value={value} rows={5} disabled={busy || problem?.verify}
                aria-describedby={`${field}-limit`} aria-invalid={length > maximumLength}
                onChange={event => { setBaseline(original); setDraft(event.target.value); }} />
              <p id={`${field}-limit`} className="muted">{length} / {maximumLength} 字。清空后保存可移除备注。</p>
            </> : query.isError ? <p className="error-banner" role="alert">{query.error.message}</p>
              : <p role="status">正在读取备注…</p>}
            {problem && <p className="error-banner" role="alert">{problem.text}</p>}
            {review && <div className="channel-remark-review" role="status">
              <strong>当前备注</strong>
              <p>{review.remark || "（空）"}</p>
              <p>草稿已保留。再次保存将更新当前备注。</p>
            </div>}
          </div>
          <div className="compact-dialog-footer">
            <Dialog.Close className="button small" disabled={busy}>取消</Dialog.Close>
            {problem?.verify ? <button type="button" className="button small primary" disabled={busy} onClick={() => void verify()}>
              {busy ? "核对中…" : "读取最新备注"}
            </button> : !original && query.isError ? <button type="button" className="button small primary" disabled={query.isFetching}
              onClick={() => void query.refetch()}>重新读取</button> :
              <button type="submit" className="button small primary"
                disabled={!original || busy || length > maximumLength || nextRemark === original.remark}>{busy ? "保存中…" : "保存"}</button>}
          </div>
        </form>
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>;
}

export function ChannelRemarkToast({ dismiss }: { dismiss: () => void }) {
  const onDismiss = useEffectEvent(dismiss);
  useEffect(() => {
    const timer = setTimeout(() => onDismiss(), 2400);
    return () => clearTimeout(timer);
  }, []);
  return <div className="route-order-toast channel-remark-toast" role="status"><Check size={15} aria-hidden="true" />备注已保存</div>;
}
