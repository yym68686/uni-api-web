import type { QueryClient } from "@tanstack/react-query";
import { ApiError, controlRequest } from "./api";
import { routeGroupsOptions, routeGroupsPath, type RouteGroups } from "./routeGroupData";

export type ModelAction =
  | {action:"model_status"; id:string; model:string; enabled:boolean}
  | {action:"assign"; id:string; model:string; group:string|null; group_model?:string; enabled?:boolean};
type Job = {action:ModelAction; id:string; expectedBinding:string|null; legacyRoute?:string};
type State = {active?:Job; queued:Job[]; unconfirmed?:Job; error?:string; saved?:boolean; checking?:boolean};
const initial:State = {queued:[]};
const queues = new WeakMap<QueryClient,Map<string,ReturnType<typeof createQueue>>>();
const cacheKeys = ["channel-management", "channel-routes", "catalog", "keys", "api-keys", "model-channels", "channel-import-keys", "sub-import-options", "configured-import-options", "sub2api-imports"];

export function invalidateModelRoutes(client:QueryClient) {
  for (const key of cacheKeys) void client.invalidateQueries({queryKey:[key]});
}

const message = (error:unknown) => error instanceof Error ? error.message : "无法确认在线配置。";
export function legacyRoute(view:RouteGroups, groupID:string|null) {
  const group = view.groups.find(group => group.id === groupID);
  return group?.legacy_key_id ? JSON.stringify([group.legacy_key_id,group.channels,group.disabled]) : undefined;
}

// One revision and one last-operation receipt per source. Accept independent
// clicks immediately, but send writes in order using the last confirmed view.
// The queue outlives the modal and is discarded when its login cache is cleared.
function createQueue(client:QueryClient, source:string) {
  const options = routeGroupsOptions(source);
  const path = routeGroupsPath(source);
  const directory = () => client.getQueryCache().find({queryKey:options.queryKey,exact:true});
  let owner:ReturnType<typeof directory>;
  let state = initial;
  const listeners = new Set<()=>void>();
  const getSnapshot = () => ownsDirectory() ? state : initial;
  const publish = (next:State) => { state = next; for (const listener of listeners) listener(); };
  const ownsDirectory = () => !!owner && owner === directory();
  const subscribe = (listener:()=>void) => {listeners.add(listener); return () => {listeners.delete(listener);};};
  const refresh = () => client.fetchQuery({...options,staleTime:0});

  async function send(job:Job, view:RouteGroups, check = false) {
    const result = await controlRequest<RouteGroups>(path,{
      method:"POST", body:JSON.stringify({
        revision:view.revision,operation_id:job.id,...(check ? {action:"reconcile"} : job.action),
      }),
    });
    if (!ownsDirectory()) return;
    const action = job.action;
    const key = Array.isArray(result.keys) && result.keys.find(key => key.id === action.id);
    if (result.last_operation !== job.id || typeof result.revision !== "string" || !Array.isArray(result.groups) || !key ||
      (action.action === "assign" && ((key.models[action.model] ?? null) !== action.group ||
        (action.group_model && !result.groups.some(g => g.id === action.group && g.model === action.group_model)))) ||
      (action.enabled !== undefined && (!Array.isArray(key.disabled_models) || key.disabled_models.includes(action.model) === action.enabled))) {
      throw new Error("回执未确认本次修改。请核对原操作，不要重复提交。");
    }
    if (result.persistence_pending) {
      publish({...state,unconfirmed:job,error:"在线配置已应用，但恢复配置尚未确认。请核对原操作；不要重复提交。"});
      return;
    }
    await client.cancelQueries({queryKey:options.queryKey,exact:true});
    if (!ownsDirectory()) return;
    const {created:_,persistence_pending:__,...confirmed} = result;
    client.setQueryData(options.queryKey,confirmed);
    invalidateModelRoutes(client);
    publish({...state,unconfirmed:undefined,saved:true});
  }

  async function drain():Promise<void> {
    if (!ownsDirectory() || state.active || state.unconfirmed || !state.queued.length) return;
    const [job,...queued] = state.queued;
    publish({...state,active:job,queued});
    try {
      const view = client.getQueryData<RouteGroups>(options.queryKey);
      const action = job.action;
      const key = view?.keys.find(key => key.id === action.id);
      if (!view?.writable || !key || (action.action === "model_status" && !key.models[action.model]) || (action.action === "assign" &&
        ((key.models[action.model] ?? null) !== job.expectedBinding ||
          (action.group_model !== undefined && !view.cross_model_groups) ||
          (action.group !== null && key.imported_models?.[action.group_model ?? action.model]?.id !== action.group &&
            !view.groups.some(group => group.id === action.group && group.model === (action.group_model ?? action.model))) ||
          legacyRoute(view,action.group) !== job.legacyRoute))) {
        publish({...state,error:`${action.model} 的路由配置已变化，本次修改未提交。`,saved:false});
      } else {
        try { await send(job,view); }
        catch (error) {
          if (!ownsDirectory()) return;
          const definite = error instanceof ApiError && error.status < 500 && error.code !== "routing_unconfirmed";
          publish({...state,error:`${action.model}：${message(error)}`,unconfirmed:definite ? undefined : job,saved:false});
          if (definite && error.status === 409) {
            try { await refresh(); }
            catch { if (ownsDirectory()) publish({...state,unconfirmed:job}); }
          }
        }
      }
    } finally {
      if (ownsDirectory()) {
        publish({...state,active:undefined});
        void drain();
      }
    }
  }

  function enqueue(action:ModelAction, view:RouteGroups) {
    if (!ownsDirectory()) {
      owner = directory();
      publish(initial);
    }
    if (!owner) return;
    if ([state.active,state.unconfirmed,...state.queued].some(job =>
      job?.action.id === action.id && job.action.model === action.model && job.action.action === action.action)) return;
    publish({...state,queued:[...state.queued,{
      action,id:crypto.randomUUID(),expectedBinding:view.keys.find(key => key.id === action.id)?.models[action.model] ?? null,
      legacyRoute:action.action === "assign" ? legacyRoute(view,action.group) : undefined,
    }],error:state.unconfirmed || state.active || state.queued.length ? state.error : undefined,saved:false});
    void drain();
  }

  async function recover(check:boolean) {
    const job = state.unconfirmed;
    if (!job || state.active || !ownsDirectory()) return;
    publish({...state,active:job,checking:true});
    try {
      if (check) {
        const view = client.getQueryData<RouteGroups>(options.queryKey);
        if (view) {
          publish({...state,error:undefined});
          await send(job,view,true);
        }
      } else {
        await refresh();
        if (ownsDirectory()) publish({...state,unconfirmed:undefined,error:undefined,saved:false});
      }
    } catch (error) {
      if (ownsDirectory()) publish({...state,error:message(error)});
    } finally {
      if (ownsDirectory()) {
        publish({...state,active:undefined,checking:false});
        void drain();
      }
    }
  }

  return {getSnapshot,subscribe,enqueue,recover};
}

export function modelRouteWrites(client:QueryClient, source:string) {
  let sources = queues.get(client);
  if (!sources) { sources = new Map(); queues.set(client,sources); }
  let queue = sources.get(source);
  if (!queue) { queue = createQueue(client,source); sources.set(source,queue); }
  return queue;
}
