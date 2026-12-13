import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { ApiError, controlRequest } from "./api";
import { moveVisibleProvider } from "./ChannelControls";
import { routeGroupsOptions, routeGroupsPath, type RouteGroups, type RoutingGroup } from "./routeGroupData";

type Selection = {id: string; source: {id:string}; directory: RouteGroups; group: RoutingGroup};
type Draft = {
  scope: string; source: string; revision: string; group: RoutingGroup;
  channels: string[]; disabled: string[]; conflicted?: boolean;
};
type Feedback =
  | {kind: "legacy"}
  | {kind: "failure"; message: string}
  | {kind: "pending"; operation: string; message: string};

const sameOrder = (a: string[], b: string[]) => a.length === b.length && a.every((item,index) => item === b[index]);

export function useRouteGroupOrder(selection: Selection | undefined, editable: boolean) {
  const cache = useQueryClient();
  const [draft, setDraft] = useState<Draft | null>(null);
  const [busy, setBusy] = useState(false);
  const [feedback, setFeedback] = useState<Feedback | null>(null);
  const [saved, setSaved] = useState(false);
  const inFlight = useRef(false);
  const active = draft?.scope === selection?.id ? draft : null;
  const stale = !!active && (!!active.conflicted || active.revision !== selection?.directory.revision || !editable);
  const orderChanged = !!active && !sameOrder(active.channels, active.group.channels);
  const disabledChanged = !!active && (active.disabled.length !== active.group.disabled.length ||
    active.disabled.some(provider => !active.group.disabled.includes(provider)));
  const dirty = orderChanged || disabledChanged;
  const locked = stale || busy || !!feedback;

  useEffect(() => {
    // A draft must never become editable under another group. An in-flight
    // receipt still belongs to its original group, even if navigation occurred.
    if (draft && !active && !busy && feedback?.kind !== "pending") {
      setDraft(null);
      setFeedback(null);
    }
  }, [active,busy,draft,feedback]);
  // Temporary controls and route groups share a revision. A clean editor can
  // follow a refreshed directory, but never rebase pending edits or conflicts.
  useEffect(() => {
    if (!active || !selection || dirty || busy || feedback || active.conflicted || !editable ||
        active.revision === selection.directory.revision) return;
    const {group, directory} = selection;
    setDraft(current => current !== active ? current : {
      ...current, revision:directory.revision, group, channels:group.channels, disabled:group.disabled,
    });
  }, [active, selection, dirty, busy, feedback, editable]);
  useEffect(() => {
    if (!saved) return;
    const timer = window.setTimeout(() => setSaved(false), 3000);
    return () => window.clearTimeout(timer);
  }, [saved]);

  function start() {
    if (!selection || !editable || busy || feedback || !selection.directory.revision) return;
    const {id, source, directory, group} = selection;
    setSaved(false);
    setDraft({scope:id, source:source.id, revision:directory.revision, group, channels:group.channels, disabled:group.disabled});
  }
  function discard() {
    if (inFlight.current || feedback?.kind === "pending") return;
    setDraft(null);
    setFeedback(null);
  }
  function move(provider: string, target: string, after: boolean, visible: readonly string[]) {
    if (!active || locked || inFlight.current) return;
    setDraft(current => {
      if (!current || current.scope !== active.scope) return current;
      const channels = moveVisibleProvider(current.channels, new Set(visible), provider, target, after);
      return channels === current.channels ? current : {...current,channels};
    });
  }
  function moveToTop(provider: string) {
    if (!active || locked || inFlight.current || active.channels.indexOf(provider) <= 0) return false;
    setDraft(current => {
      if (!current || current.scope !== active.scope) return current;
      const index = current.channels.indexOf(provider);
      if (index <= 0) return current;
      return {...current,channels:[provider,...current.channels.slice(0,index),...current.channels.slice(index+1)]};
    });
    return true;
  }
  function toggle(provider: string, stopped: boolean) {
    if (!active || locked || inFlight.current || !active.channels.includes(provider)) return;
    setDraft(current => current?.scope !== active.scope ? current : {
      ...current,
      disabled: stopped ? [...new Set([...current.disabled,provider])] : current.disabled.filter(item => item !== provider),
    });
  }
  async function send(checking: boolean) {
    const target = checking ? draft : active;
    if (!target || inFlight.current || (checking ? feedback?.kind !== "pending" : stale || !dirty || (feedback && feedback.kind !== "legacy"))) return;
    const operation = feedback?.kind === "pending" ? feedback.operation : crypto.randomUUID();
    inFlight.current = true;
    setBusy(true);
    if (!checking) setFeedback(null);
    setSaved(false);
    const options = routeGroupsOptions(target.source);
    try {
      const {group, channels, disabled, revision} = target;
      const result = await controlRequest<RouteGroups>(routeGroupsPath(target.source), {
        method:"POST",
        body:JSON.stringify({revision,operation_id:operation,...(checking ? {action:"reconcile"} : {
          action:"save_group",id:group.id,name:group.name,model:group.model,channels,disabled,
        })}),
      });
      const savedGroup = result?.groups?.find(item => item.id === group.id);
      if (result?.last_operation !== operation || typeof result.revision !== "string" ||
        !Array.isArray(result.keys) || !savedGroup || savedGroup.model !== group.model ||
        !sameOrder(savedGroup.channels, channels) || savedGroup.disabled.length !== disabled.length ||
        savedGroup.disabled.some(provider => !disabled.includes(provider))) {
        throw new Error("没有收到与本次调整一致的回执。请核对原操作，不要重复提交。");
      }
      if (result.persistence_pending) {
        setFeedback({kind:"pending",operation,message:"在线顺序已更新，但重启恢复配置尚未确认。请核对原操作，不要重复提交。"});
        return;
      }
      await cache.cancelQueries({queryKey:options.queryKey});
      cache.setQueryData(options.queryKey, result);
      for (const key of ["channel-management","channel-routes","catalog","model-channels","sub-import-options","configured-import-options"]) {
        void cache.invalidateQueries({queryKey:[key]});
      }
      setFeedback(null);
      setDraft({...target, revision:result.revision, group:savedGroup, channels:savedGroup.channels, disabled:savedGroup.disabled});
      setSaved(true);
    } catch (error) {
      const message = error instanceof Error ? error.message : "无法确认在线配置。";
      if (checking || !(error instanceof ApiError) || error.status >= 500 || error.code === "routing_unconfirmed") {
        setFeedback({kind:"pending",operation,message});
      } else {
        const conflict = error.status === 409;
        if (conflict) {
          setDraft({...target,conflicted:true});
          void cache.invalidateQueries({queryKey:options.queryKey});
        }
        setFeedback({kind:"failure",message:conflict ? `在线版本已变化，请取消调整，再基于最新顺序编辑。\n${message}` : message});
      }
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }
  function apply() {
    if (!active || locked || !dirty) return;
    if (active.group.legacy_key_id) setFeedback({kind:"legacy"});
    else void send(false);
  }
  async function reload() {
    if (!draft || feedback?.kind !== "pending" || inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    const options = routeGroupsOptions(draft.source);
    try {
      await cache.cancelQueries({queryKey:options.queryKey});
      await cache.fetchQuery(options);
      setDraft(null);
      setFeedback(null);
    } catch (error) {
      const message = error instanceof Error ? error.message : "暂时无法读取分组。";
      setFeedback({...feedback,message:`未能刷新在线分组。仍可核对原操作。\n${message}`});
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }
  return {
    active, channels:active?.channels, disabled:active?.disabled, dirty, stale, locked, busy, feedback, saved,
    start, discard, move, moveToTop, toggle, apply, reload,
    confirm: () => send(false), reconcile: () => send(true),
    dismiss: () => { if (!inFlight.current && feedback?.kind !== "pending") setFeedback(null); },
  };
}
