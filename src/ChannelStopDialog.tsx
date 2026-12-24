import { useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import * as Dialog from "@radix-ui/react-dialog";
import { ApiError, controlRequest } from "./api";
import { controlsPath, readControls, type ControlRule, type ControlState } from "./ChannelControls";
import { CompactDialogHeader } from "./CompactDialog";
import { channelName } from "./format";
import { routeGroupsOptions, type RoutingGroup } from "./routeGroupData";
import type { Channel } from "./types";

export type StopTarget = {
  row: Channel;
  source: string;
  key: string;
  group?: RoutingGroup;
  opener: Element | null;
};

async function readStops({row, source, key, group}: StopTarget, signal: AbortSignal) {
  const [state, directory] = await Promise.all([
    readControls(source, signal),
    key && !group ? routeGroupsOptions(source).queryFn({signal}) : undefined,
  ]);
  // Fixed groups use their own disabled list plus model/global controls. The
  // key of the person viewing the group must never widen the set of edits.
  const caller = directory?.keys.find(item => item.id === key);
  const assigned = caller?.models[row.model];
  const owner = group || directory?.groups.find(item => item.id === assigned && (item.model === row.model || directory.cross_model_groups));
  if (directory && (directory.revision !== state.revision || !caller || (assigned && !owner))) {
    throw new Error("分组或停用规则已变化，请重新读取。");
  }
  const applicableKey = owner ? owner.legacy_key_id : key;
  const rules = state.rules.filter(rule => (!rule.api_key_id || rule.api_key_id === applicableKey) &&
    (!rule.model || rule.model === row.model || rule.model === owner?.model) && rule.disabled.includes(row.provider));
  const stoppedGroup = owner && !owner.legacy_key_id && owner.disabled.includes(row.provider) ? owner : undefined;
  return {revision:state.revision, rules, stoppedGroup, keyName:caller?.name};
}

function acknowledges(result: ControlState, expected: ControlRule, revision: string) {
  if (!result?.revision || result.revision === revision || !Array.isArray(result.rules)) return false;
  const saved = result.rules.find(item => item.api_key_id === expected.api_key_id && item.model === expected.model);
  // The gateway removes the rule entirely when both lists are empty.
  if (!saved) return !expected.disabled.length && !expected.order.length;
  return saved.order.length === expected.order.length && saved.order.every((p,i) => p === expected.order[i]) &&
    saved.disabled.length === expected.disabled.length && expected.disabled.every(p => saved.disabled.includes(p));
}

export function ChannelStopDialog({target, session, blocked, close, saved, stopInGroup, openGroup}: {
  target: StopTarget;
  session: string;
  blocked: boolean;
  close: () => void;
  saved: (message: string) => void;
  stopInGroup?: () => void;
  openGroup: (group: RoutingGroup) => void;
}) {
  const {source, row, group} = target;
  const client = useQueryClient();
  const [index, setIndex] = useState<number>();
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const sending = useRef(false);
  const query = useQuery({
    queryKey:["channel-stop-review", session, source, target.key, group?.id, row.provider, row.model],
    queryFn:({signal}) => readStops(target, signal),
    retry:false, gcTime:0, refetchOnMount:"always", refetchOnWindowFocus:false, refetchOnReconnect:false,
  });
  const {rules = [], stoppedGroup, keyName} = query.data ?? {};
  const selected = rules.length === 1 ? rules[0] : index !== undefined ? rules[index] : undefined;
  const unavailable = query.isError || !!problem || (!query.isPending && !rules.length && !stoppedGroup);
  const scope = (rule: ControlRule) => `${rule.api_key_id ? keyName || "所选 API Key" : "全部 API Key"} · ${rule.model || "全部模型"}`;
  async function refresh() {
    await Promise.all([
      client.invalidateQueries({queryKey:["channel-controls",session,source]}),
      client.invalidateQueries({queryKey:["route-groups",source]}),
      ...["catalog","control-catalog","live-metrics","control-persistence","channel-routes","channel-management"]
        .map(name => client.invalidateQueries({queryKey:[name]})),
    ]);
  }
  async function apply() {
    if (blocked || sending.current || !selected || !query.data || query.isFetching || unavailable) return;
    sending.current = true;
    setBusy(true);
    const revision = query.data.revision;
    const next = {...selected, disabled:selected.disabled.filter(provider => provider !== row.provider)};
    try {
      const result = await controlRequest<ControlState>(controlsPath(source), {
        method:"POST", body:JSON.stringify({...next, action:"set", revision}),
      });
      if (!acknowledges(result, next, revision)) throw new Error("未收到与本次修改一致的回执。");
      const key = ["channel-controls",session,source];
      await client.cancelQueries({queryKey:key});
      client.setQueryData(key, result);
      await refresh();
      saved(rules.length > 1 || stoppedGroup ? "已解除所选规则，其他停用仍生效" : "已解除所选规则中的停用");
    } catch (error) {
      const message = error instanceof Error ? error.message : "请求失败。";
      if (error instanceof ApiError && error.code === "channel_applied_incomplete") {
        setProblem(message);
      } else {
        setProblem(error instanceof ApiError && error.status < 500
          ? `未能解除停用。${message}` : `保存结果尚未确认，请先核对在线规则，避免重复提交。${message}`);
      }
      await refresh();
    } finally {
      sending.current = false;
      setBusy(false);
    }
  }
  async function verify() {
    setIndex(undefined);
    const latest = await query.refetch();
    if (latest.isSuccess) {
      setProblem("");
      await refresh();
    }
  }
  return <Dialog.Root open onOpenChange={open => { if (!open && !sending.current) close(); }}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="guide-dialog compact-dialog" onCloseAutoFocus={event => {
        event.preventDefault();
        if (target.opener instanceof HTMLElement && target.opener.isConnected) target.opener.focus({preventScroll:true});
      }}>
        <CompactDialogHeader busy={busy} context="仅修改所选渠道的停用设置，保留顺序和其他渠道。">管理临时停用</CompactDialogHeader>
        <div className="compact-dialog-scroll route-order-feedback" tabIndex={0}>
          <p><strong>{row.source_name || source} · {channelName(row)} · {row.model}</strong></p>
          {row.provider !== channelName(row) && <p className="muted">渠道 ID · {row.provider}</p>}
          {query.isFetching ? <p role="status">正在核对停用规则…</p> : query.isError ? <p role="alert">{query.error.message}</p>
            : problem ? <p role="alert">{problem}</p> : <>
              {rules.length === 1 && <p>停用范围为 <strong>{scope(rules[0])}</strong>。</p>}
              {rules.length > 1 && <fieldset className="route-stop-scopes">
                <legend>选择要解除停用的范围</legend>
                {rules.map((rule,i) => <label key={i}><input type="radio" name="stop-scope" disabled={busy}
                  checked={index === i} onChange={() => setIndex(i)} />{scope(rule)}</label>)}
              </fieldset>}
              {!!rules.length && <p>确认后立即对该范围内的所有调用方生效。{(rules.length > 1 || stoppedGroup) && "其他规则仍会停用此渠道。"}</p>}
              {stoppedGroup && <p>分组「{stoppedGroup.name}」设置了停用。请在组内取消勾选并应用。</p>}
              {!rules.length && !stoppedGroup && <p role="status">当前未查到适用的停用规则。请刷新并核对渠道状态。</p>}
              {blocked && <p role="alert">请先应用或取消当前调整，再修改其他范围的规则。</p>}
            </>}
        </div>
        <div className="compact-dialog-footer">
          <Dialog.Close type="button" className="button small" disabled={busy}>取消</Dialog.Close>
          {stopInGroup && !problem && <button className="button small" type="button" disabled={busy} onClick={stopInGroup}>本组也停用</button>}
          {unavailable ? <button className="button small primary" type="button" disabled={busy || query.isFetching} onClick={() => void verify()}>重新读取</button> : <>
            {stoppedGroup && !group && <button type="button" className="button small" disabled={blocked || busy} onClick={() => openGroup(stoppedGroup)}>前往分组</button>}
            {!!rules.length && <button type="button" className="button small primary" disabled={blocked || !selected || busy || query.isFetching}
              onClick={() => void apply()}>{busy ? "应用中…" : "解除停用并应用"}</button>}
          </>}
        </div>
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>;
}
