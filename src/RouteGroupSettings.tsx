import * as Dialog from "@radix-ui/react-dialog";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useId, useMemo, useRef, useState, useSyncExternalStore, type FormEvent, type ReactNode } from "react";
import { ApiError, controlRequest } from "./api";
import { CompactDialogHeader } from "./CompactDialog";
import { customChannelProvider, customChannelsOptions } from "./customChannels";
import { ChevronDown, CircleCheck, Copy, KeyRound, Layers, Plus, RefreshCw, Search, Settings } from "./icons";
import { IntentMenu } from "./IntentMenu";
import { invalidateModelRoutes, legacyRoute, modelRouteWrites, type ModelAction } from "./modelRouteWrites";
import { SUB_MODELS } from "./sub2apiModels";
import { isDefaultRouteGroup, routeGroupDisplayName, routeGroupsOptions, routeGroupsPath, type CallingKey, type RouteGroups, type RoutingGroup } from "./routeGroupData";
import { useCallingKeyCopy } from "./useCallingKeyCopy";
import "./routeGroups.css";

export type { RouteGroups, RoutingGroup } from "./routeGroupData";
type Action =
  | {action:"save_group"; id: string; name: string; model: string; channels: string[]; disabled: string[]}
  | {action:"rename_group"; id: string; name: string; model: string}
  | {action:"set_group_access_programs"; id: string; model: string; enabled: boolean;
      token_verification?: {enabled:boolean; api_key?:string}}
  | {action:"remove_group"; id: string}
  | {action:"create_key"; name: string}
  | {action:"rename_key"; id: string; name: string}
  | {action:"key_status"; id: string; enabled: boolean}
  | {action:"delete_key"; id: string}
  | {action:"site_channel"; id:string; model:string; account_id:string; site_group_id:number; upstream_model:string}
  | {action:"custom_channel"; id:string; model:string; channel_id:string}
  | Assignment;
type Edit = {type:"group"; group: RoutingGroup} | {type:"rename"; group: RoutingGroup} | {type:"renameKey"; key: CallingKey} | {type:"create"}
  | {type:"groupSettings"; group: RoutingGroup}
  | {type:"custom"; group: RoutingGroup; user:string}
  | {type:"site"; group:RoutingGroup; account:string; siteGroup:number; models:string[]; keyCount:number}
  | {type:"confirm"; title:string; description:string; action:Action};
type Assignment = Extract<ModelAction,{action:"assign"}>;
type Pending = {id:string; create:boolean; rename?:Extract<Action,{action:"rename_key"}>;
  settings?:{id:string; enabled:boolean; tokenEnabled?:boolean; keyConfigured?:boolean}};

const errorMessage = (error: unknown) => error instanceof Error ? error.message : "无法确认在线配置。";
const matches = (query: string, ...values: string[]) => values.some(value => value.toLowerCase().includes(query.trim().toLowerCase()));

function KeyState({callingKey}: {callingKey: CallingKey}) {
  return <span className={`routing-key-state ${callingKey.enabled ? "is-enabled" : ""}`}>
    <span aria-hidden="true" />{callingKey.enabled ? "已启用" : "已停用"}
  </span>;
}

function RoutingSearch({label, value, onChange}: {label:string;value:string;onChange:(value:string)=>void}) {
  return <label className="routing-search"><Search /><input type="search" aria-label={label} placeholder={label} value={value}
    onChange={event => onChange(event.target.value)} /></label>;
}

type GroupChoice = {group:RoutingGroup; text:string};

function GroupPicker({model,groupID,choices,disabled,revision,choose}:{
  model:string; groupID?:string; choices:GroupChoice[]; disabled:boolean; revision:string; choose:(group:RoutingGroup)=>void;
}) {
  const [opened,setOpened] = useState("");
  const [query,setQuery] = useState("");
  const [pending,setPending] = useState<GroupChoice>();
  const current = choices.find(item => item.group.id === groupID);
  const changed = !!opened && revision !== opened;
  const close = () => {setOpened("");setQuery("");setPending(undefined);};
  const submit = (choice:GroupChoice) => {
    if (disabled || changed || choice.group.id === groupID) return;
    close();
    choose(choice.group);
  };
  const visible = opened ? choices.filter(({group,text}) => matches(query,group.model,text)) : [];
  return <Dialog.Root open={!!opened} onOpenChange={open => open ? setOpened(revision) : close()}>
    <Dialog.Trigger asChild>
      <button type="button" className="routing-group-picker" disabled={disabled} value={groupID}
        aria-label={`${model} 的路由分组`} title={current?.text}>
        <span>{current?.text ?? "分组不可用"}</span><ChevronDown aria-hidden="true" />
      </button>
    </Dialog.Trigger>
    <Dialog.Portal><Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="guide-dialog compact-dialog routing-workspace routing-picker-dialog">
        <CompactDialogHeader context={`对外模型 · ${model}`}>{pending ? "确认切换分组" : "选择路由分组"}</CompactDialogHeader>
        {!pending && <div className="routing-key-editor-tools">
          <RoutingSearch label="搜索分组、模型或 Key" value={query} onChange={setQuery} />
        </div>}
        <div className="compact-dialog-scroll routing-picker-body">
          {pending ? <>
            <p>将 <strong>{model}</strong> 的请求全部交给 <strong>{pending.text}</strong>。</p>
            <p>按目标模型 <strong>{pending.group.model}</strong> 的渠道映射转发。对外名称和开放状态保持不变。</p>
            {pending.group.legacy_key_id && <p>目标分组沿用旧路由。切换后会固定当前渠道顺序，也会影响原来使用该组的 Key。</p>}
            {!pending.group.channels.some(channel => !pending.group.disabled.includes(channel)) &&
              <p>目标分组暂无启用的渠道，请求将无法转发。</p>}
          </> : <>
            {[true,false].map(same => {
              const section = visible.filter(item => (item.group.model === model) === same);
              return section.length > 0 && <section key={String(same)}>
                <h3>{same ? "同模型分组" : "其他模型分组"}</h3>
                {section.map(choice => {
                  const selected = choice.group.id === groupID;
                  return <button key={choice.group.id} type="button" aria-current={selected}
                    disabled={changed || disabled} onClick={() => {
                      if (selected) close();
                      else if (!same || current?.group.model !== model || choice.group.legacy_key_id) setPending(choice);
                      else submit(choice);
                    }}>
                    <span>{choice.text}</span>{selected && <CircleCheck aria-label="当前分组" />}
                  </button>;
                })}
              </section>;
            })}
            {!visible.length && <p>没有匹配的分组。</p>}
          </>}
        </div>
        <div className="compact-dialog-footer">
          <span className="routing-picker-status" role="status">{changed && "配置已更新，请关闭后重新选择。"}</span>
          <Dialog.Close className="button small">取消</Dialog.Close>
          {pending && <button type="button" className="button small primary"
            disabled={changed || disabled} onClick={() => submit(pending)}>确认切换</button>}
        </div>
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>;
}

type RoutingWorkspaceProps = {
  source:string; sourceName:string; user?:string; restoreFocus?:()=>void; channel?:{name:string; models:string[];customId?:string;displayName?:string};
  site?:{account:string; group:number; models:string[]};
  sources?:{id:string; name:string}[];
  onSource?:(source:string)=>void;
  filterKey?:string;
  onFilterKey?:(keyID:string)=>void;
  onManageOther?:(keyID?:string)=>void;
  sourceFilter?: ReactNode;
  groupFilters?: {model:string; search:string};
  onGroupFilters?:(filters:{model:string; search:string})=>void;
} & ({page:"groups" | "keys"; close?:never} | {page?:never; close:()=>void});

export function RouteGroupSettings({source, sourceName, user, page, close, restoreFocus, channel, site, sources, onSource, filterKey = "", onFilterKey, onManageOther, sourceFilter, groupFilters, onGroupFilters}:RoutingWorkspaceProps) {
  const cache = useQueryClient();
  const path = routeGroupsPath(source);
  const options = routeGroupsOptions(source);
  const query = useQuery(options);
  const modelWrites = modelRouteWrites(cache,source);
  const modelWrite = useSyncExternalStore(modelWrites.subscribe,modelWrites.getSnapshot);
  const keyCopy = useCallingKeyCopy(source);
  const current = query.data;
  const pickGroup = !!channel || !!site;
  const [keySearch,setKeySearch] = useState("");
  const [modelSearch,setModelSearch] = useState("");
  const [localGroupSearch,setLocalGroupSearch] = useState("");
  const [localGroupModel,setLocalGroupModel] = useState("");
  const groupSearch = groupFilters?.search ?? localGroupSearch;
  const groupModel = groupFilters?.model ?? localGroupModel;
  const [selectedKeyID,setSelectedKeyID] = useState("");
  const keyEditorOpener = useRef<HTMLElement | null>(null);
  const [inspectID,setInspectID] = useState("");
  const [readError,setReadError] = useState<string | null>(null);
  const inspectOpener = useRef<HTMLElement | null>(null);
  const modelList = useRef<HTMLDivElement | null>(null);
  const titleID = useId();
  const [edit,setEdit] = useState<Edit | null>(null);
  const [editRevision,setEditRevision] = useState("");
  const [busy,setBusy] = useState(false);
  const inFlight = useRef(false);
  const [pending,setPending] = useState<Pending | null>(null);
  const [feedback,setFeedback] = useState("");
  const [inlineConfirm,setInlineConfirm] = useState<{action:Assignment;legacy:string} | null>(null);
  const [success,setSuccess] = useState("");
  const [createdKey,setCreatedKey] = useState<RouteGroups["created"]>();
  const [modelReceiptOpen,setModelReceiptOpen] = useState(false);
  const opener = useRef<HTMLElement | null>(null);
  const begin = (next:Edit, trigger?:HTMLElement) => {
    opener.current = trigger || (document.activeElement instanceof HTMLElement ? document.activeElement : null);
    setEditRevision(current?.revision || "");
    setFeedback("");
    setSuccess("");
    setEdit(next);
  };
  const dismissEdit = () => {
    setEdit(null);
    setFeedback("");
  };
  const modelWriting = !!(modelWrite.active || modelWrite.queued.length || modelWrite.unconfirmed);
  async function transact(action?:Action) {
    if (inFlight.current || modelWriting || !current || (action && !current.writable) || (!action && !pending)) return;
    inFlight.current = true;
    setBusy(true);
    setFeedback("");
    const checking = !action;
    const operation: Pending = action ? {
      id:crypto.randomUUID(), create:action.action === "create_key",
      rename:action.action === "rename_key" ? action : undefined,
      settings:action.action === "set_group_access_programs" ? {
        id:action.id, enabled:action.enabled, tokenEnabled:action.token_verification?.enabled,
        keyConfigured:action.token_verification?.api_key === undefined ? undefined : !!action.token_verification.api_key,
      } : undefined,
    } : pending!;
    if (action) setSuccess("");
    try {
      const result = await controlRequest<RouteGroups>(action?.action === "site_channel" ? path + "/site-channel" : path, {
        method:"POST",
        body:JSON.stringify({revision:editRevision, operation_id:operation.id, ...(action || {action:"reconcile"})}),
      });
      if (result.last_operation !== operation.id || typeof result.revision !== "string" || !Array.isArray(result.groups) || !Array.isArray(result.keys)) {
        throw new Error("没有收到可确认的路由回执。请核对原操作，不要重复提交。");
      }
      const {created, persistence_pending, ...view} = result;
      if (operation.rename && !result.keys.some(key => key.id === operation.rename?.id && key.name === operation.rename.name)) {
        throw new Error("回执未确认本次重命名。请核对原操作，不要重复提交。");
      }
      const settings = operation.settings;
      if (settings && !result.groups.some(group => group.id === settings.id && group.require_access_programs === settings.enabled
        && (settings.tokenEnabled === undefined || group.token_verification?.enabled === settings.tokenEnabled)
        && (settings.keyConfigured === undefined || group.token_verification?.key_configured === settings.keyConfigured))) {
        throw new Error("回执未确认本次分组设置。请核对原操作。");
      }
      await cache.cancelQueries({queryKey:options.queryKey});
      cache.setQueryData(options.queryKey, view);
      if (created?.secret) setCreatedKey(created);
      invalidateModelRoutes(cache);
      if (persistence_pending) {
        setPending(operation);
        setFeedback("在线配置已应用，但恢复配置尚未确认。请核对原操作；不要重复提交。");
      } else {
        setPending(null);
        setEdit(null);
        const createdID = created?.id || (checking && operation.create ? createdKey?.id : undefined);
        if (createdID) setKeySearch("");
        setSuccess(checking && operation.create && !createdKey?.secret && !created?.secret
          ? "已确认 Key 创建；创建响应未取回，无法再次查看密钥。请撤销该 Key 后再创建。"
          : "已保存并核对。");
      }
    } catch (error) {
      if (checking || !(error instanceof ApiError) || error.status >= 500 || error.code === "routing_unconfirmed") {
        setPending(operation);
      } else if (error.status === 409) {
        void query.refetch();
      }
      setFeedback(errorMessage(error));
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }
  const runModelAction = (action:ModelAction) => {
    if (current?.writable && !query.isError && !inFlight.current && !pending) {
      setSuccess("");
      modelWrites.enqueue(action,current);
    }
  };
  const jobs = [modelWrite.active,modelWrite.unconfirmed,...modelWrite.queued].filter(job => job !== undefined);
  const modelHasJob = (id:string, model:string, action:ModelAction["action"]) =>
    jobs.some(job => job.action.id === id && job.action.model === model && job.action.action === action);
  const {groups,keys,byID,keyNames,keyLabels,assignedKeys,keyRoutes,enabledCounts} = useMemo(() => {
    const groups = current?.groups ?? [];
    const keys = current?.keys ?? [];
    const keyRoutes = new Map(keys.map(key => [key.id, Object.entries(key.models).filter(([,id]) => id !== null).sort(([a],[b]) => a.localeCompare(b))]));
    const assignedKeys = new Map<string, CallingKey[]>();
    for (const key of keys) for (const id of new Set(Object.values(key.models))) {
      if (id === null) continue;
      const groupKeys = assignedKeys.get(id);
      if (groupKeys) groupKeys.push(key);
      else assignedKeys.set(id, [key]);
    }
    const enabledCounts = new Map(keys.map(key => {
      const disabled = new Set(key.disabled_models);
      return [key.id,keyRoutes.get(key.id)?.filter(([model]) => !disabled.has(model)).length ?? 0];
    }));
    const nameCounts = new Map<string,number>();
    for (const key of keys) nameCounts.set(key.name,(nameCounts.get(key.name) ?? 0) + 1);
    const keyLabels = new Map(keys.map((key,index) => [key.id,nameCounts.get(key.name) === 1 ? key.name : `${key.name}（#${index+1} · ${key.prefix}）`]));
    return {groups,keys,keyRoutes,assignedKeys,enabledCounts,keyLabels,byID:new Map(groups.map(group => [group.id,group])),keyNames:new Map(keys.map(key => [key.id,key.name]))};
  }, [current]);
  const candidateGroups = groups.filter(group => !channel || channel.models.includes(group.model));
  const groupModels = [...new Set(candidateGroups.map(group => group.model))].sort();
  const visibleGroups = candidateGroups.filter(group => (!groupModel || group.model === groupModel) &&
    (!filterKey || assignedKeys.get(group.id)?.some(key => key.id === filterKey)) &&
    (matches(groupSearch,group.name,group.model,keyNames.get(group.source_key_id || group.legacy_key_id || "") || "") ||
      assignedKeys.get(group.id)?.some(key => Object.entries(key.models).some(([model,id]) => id === group.id && matches(groupSearch,model))) ||
      group.channels.some(channel => matches(groupSearch,channel))))
    .sort((a,b) => a.model.localeCompare(b.model) || a.name.localeCompare(b.name));
  const visibleKeys = keys.filter(key => matches(keySearch,key.name,key.prefix));
  const selectedKey = keys.find(key => key.id === selectedKeyID);
  const selectedRoutes = selectedKey ? [...new Set([
    ...Object.keys(selectedKey.imported_models || {}),
    ...(keyRoutes.get(selectedKey.id) || []).map(([model]) => model),
  ])].sort((a,b) => a.localeCompare(b)).map(model => {
    const binding = selectedKey.models[model];
    const candidate = selectedKey.imported_models?.[model];
    const imported = candidate && (byID.get(candidate.id) ?? candidate);
    return {model,binding,imported,group:binding ? byID.get(binding) : imported};
  }) : [];
  // Build one searchable directory per Key. Only the opened picker renders the list.
  const choices = useMemo(() => {
    if (!selectedKey) return [];
    const imported = Object.values(selectedKey.imported_models ?? {}).filter(item => !byID.has(item.id));
    const all = [...groups,...imported].sort((a,b) => a.model.localeCompare(b.model) || a.name.localeCompare(b.name));
    const counts = new Map<string,number>();
    const items = all.map(group => {
      const isImported = selectedKey.imported_models?.[group.model]?.id === group.id;
      const source = group.source_key_id || group.legacy_key_id || (isImported ? selectedKey.id : undefined);
      const users = assignedKeys.get(group.id)?.map(key => keyLabels.get(key.id));
      const origin = source ? `来源 Key：${keyLabels.get(source) ?? "不在当前列表"}` : users?.length ? `使用 Key：${users.join("、")}` : "未绑定 Key";
      const name = routeGroupDisplayName(group);
      const label = current?.cross_model_groups && name !== group.model ? `${name} · ${group.model}` : name;
      const text = `${label} · ${origin}${isImported ? " · 已接入渠道" : ""}`;
      counts.set(text,(counts.get(text) ?? 0)+1);
      return {group,text};
    });
    return items.map((item,index) => counts.get(item.text) === 1 ? item : {...item,text:`${item.text}（分组 #${index+1}）`});
  },[current,selectedKey,groups,byID,assignedKeys,keyLabels]);
  const paused = new Set(selectedKey?.disabled_models);
  const visibleRoutes = selectedRoutes.filter(({model,group}) => matches(modelSearch,model,group?.name || "",group?.model || ""));
  const inspected = byID.get(inspectID) || selectedRoutes.find(({group}) => group?.id === inspectID)?.group;
  const modelWritable = !!current?.writable && !query.isError && !busy && !pending;
  const writable = modelWritable && !modelWriting && !inlineConfirm;
  const canManageModelStatus = Array.isArray(selectedKey?.disabled_models);
  const chooseKey = (id:string) => {
    setSelectedKeyID(id); setModelSearch(""); setSuccess(""); setFeedback(""); setInlineConfirm(null);
    if (modelList.current) modelList.current.scrollTop = 0;
  };
  const inspectGroup = (id:string, opener:HTMLElement) => { inspectOpener.current = opener; setInspectID(id); };
  const showReadError = () => setReadError(errorMessage(query.error));
  const groupFilterControls = <>
    <RoutingSearch label="搜索分组、模型或渠道" value={groupSearch} onChange={search => onGroupFilters ? onGroupFilters({search,model:groupModel}) : setLocalGroupSearch(search)} />
    <select aria-label="按对外模型筛选" value={groupModel} onChange={event => onGroupFilters ? onGroupFilters({search:groupSearch,model:event.target.value}) : setLocalGroupModel(event.target.value)}>
      {groupModel && !groupModels.includes(groupModel) && <option value={groupModel}>{groupModel}</option>}
      <option value="">全部模型</option>{groupModels.map(model => <option key={model} value={model}>{model}</option>)}
    </select>
    {page === "groups" && <select aria-label="按 API Key 筛选" value={filterKey} onChange={event => onFilterKey?.(event.target.value)}>
      <option value="">全部 API Key</option>
      {filterKey && !keyNames.has(filterKey) && <option value={filterKey}>{query.isPending ? "正在读取所选 Key…" : "所选 Key 不可用"}</option>}
      {keys.map(key => <option key={key.id} value={key.id}>{key.name} · {key.prefix}{!key.enabled ? " · 已停用" : ""}</option>)}
    </select>}
  </>;
  const modelMessage = modelWrite.unconfirmed ? (modelWrite.checking ? "正在核对原操作…" : modelWrite.error)
    : modelWrite.error || (modelWriting ? "正在保存…" : modelWrite.saved ? "已保存并核对。" : "");
  const modelRecovery = modelWrite.unconfirmed && <div className="routing-actions">
    <button type="button" className="button small" disabled={!!modelWrite.active} onClick={() => void modelWrites.recover(false)}>停止核对并刷新</button>
    <button type="button" className="button small primary" disabled={!!modelWrite.active} onClick={() => void modelWrites.recover(true)}>核对原操作</button>
  </div>;
  const notice = <div className="routing-notice" role="status" tabIndex={success?.length > 35 ? 0 : undefined}>
    {query.isFetching ? "正在读取在线配置…" : query.isError ? <button className="routing-text-button" type="button" onClick={showReadError}>配置读取失败 · 查看详情</button>
      : current && !current.writable ? "只读 · 请检查来源的配置托管或启动恢复。"
      : success ? <span className="routing-saved"><CircleCheck />{success}</span>
      : !selectedKey && (modelWrite.error || modelWrite.unconfirmed) ? <button type="button" className="routing-text-button" onClick={() => setModelReceiptOpen(true)}>模型修改 · 查看结果</button>
      : modelWriting && !selectedKey ? "正在保存…" : !selectedKey && modelWrite.saved ? "已保存并核对。"
      : current ? <span className="routing-live"><span aria-hidden="true" />在线配置</span> : null}
  </div>;
  const editor = edit && current && <EditRouting edit={edit} current={current} savedRevision={editRevision} busy={busy} pending={pending}
    feedback={feedback} close={dismissEdit} reconcile={() => void transact()} submit={action => void transact(action)}
    acknowledge={() => {setPending(null);dismissEdit();void query.refetch();}}
    restoreFocus={() => opener.current?.focus({preventScroll:true})} />;
  const workspace = <>
        {!page && <CompactDialogHeader context={<><span className="routing-source">{sourceName}</span><span className="routing-context">
          {channel ? channel.displayName || channel.name : site ? "选择站点渠道的目标分组" : "Key 决定可调用哪些模型；分组决定每个模型的渠道顺序。"}</span></>}
          busy={busy || !!pending}>{pickGroup ? "渠道接入路由分组" : "调用 API Key 管理"}</CompactDialogHeader>}
        <div className={`routing-toolbar${page ? " routing-flat-toolbar" : ""}`}>
          {page ? <div className="routing-group-filters">{sourceFilter}{page === "groups" ? groupFilterControls :
            <RoutingSearch label="搜索 Key" value={keySearch} onChange={setKeySearch} />}</div>
            : pickGroup ? sources && <label className="routing-source-select">目标来源 <select value={source} aria-label="目标来源" onChange={event => onSource?.(event.target.value)}>
              {sources.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
            </select></label> : null}
          <div className="routing-actions routing-primary-actions">
            <button type="button" className="button small routing-refresh" aria-label="刷新配置" title="刷新配置" disabled={query.isFetching || busy || !!modelWrite.active}
              onClick={() => {setSuccess(""); void query.refetch();}}><RefreshCw className={query.isFetching ? "spin" : undefined} /></button>
            {!pickGroup && <button type="button" className="button small primary" disabled={!writable}
              onClick={() => page === "groups" ? begin({type:"group",group:{id:"",name:"",model:groupModel,channels:[],disabled:[]}}) : begin({type:"create"})}>
              {page === "groups" ? <Plus /> : <KeyRound />}{page === "groups" ? "创建分组" : "创建 Key"}
            </button>}
          </div>
        </div>
        <div className="routing-results routing-group-layout">
          {page === "keys" ? <div className="routing-scroll"><table className="routing-table routing-keys-table" aria-label="调用 Key 列表">
            <thead><tr><th scope="col">API Key</th><th scope="col">状态 / 授权</th><th scope="col">操作</th></tr></thead>
            <tbody>{visibleKeys.map(key => <tr key={key.id} className="routing-row">
              <th scope="row"><strong>{key.name}</strong><code className="routing-row-meta">{key.prefix}</code></th>
              <td><KeyState callingKey={key} /><span className="routing-row-meta"><span>{enabledCounts.get(key.id) ?? 0} 个模型</span>{key.protected && <span>受保护</span>}</span></td>
              <td><IntentMenu label={`${keyLabels.get(key.id)} 的操作`} context={key.name} triggerText="操作" items={[
                {label:"编辑", run:trigger => {keyEditorOpener.current = trigger; chooseKey(key.id);}},
                {label:keyCopy.copying === key.id ? "正在复制…" : "复制", title:"复制完整 API Key",
                  disabled:keyCopy.copying === key.id, run:trigger => void keyCopy.copy(key,trigger)},
                {label:"重命名", title:!Array.isArray(key.disabled_models) ? "来源需更新 uni-api" : undefined,
                  disabled:!writable || !Array.isArray(key.disabled_models), run:trigger => begin({type:"renameKey",key},trigger)},
                ...(!key.protected ? [
                  {label:key.enabled ? "停用" : "恢复启用", disabled:!writable, run:(trigger:HTMLButtonElement) => begin({type:"confirm",title:key.enabled ? "停用调用 Key" : "启用调用 Key",
                    description:key.enabled ? `停用后，${key.name} 暂时无法发起请求。已有模型授权会保留。` : `重新启用 ${key.name}，恢复已保存的模型授权。`,
                    action:{action:"key_status",id:key.id,enabled:!key.enabled}},trigger)},
                  {label:"删除 Key", danger:true, disabled:!writable, run:(trigger:HTMLButtonElement) => begin({type:"confirm",title:"撤销并删除调用 Key",
                    description:`${key.name}：此操作无法恢复，历史记录和共享分组会保留。`,action:{action:"delete_key",id:key.id}},trigger)},
                ] : []),
              ]} /></td>
            </tr>)}</tbody>
          </table>{!visibleKeys.length && <p className="routing-empty">{query.isPending ? "正在读取调用 Key…" : query.isError ? "未能读取在线配置" : keys.length ? "没有匹配的 Key" : "还没有调用 Key"}</p>}</div>
          : <>
            {!page && <div className="routing-group-heading"><div className="routing-section-heading"><div><h3 id={titleID}>选择目标分组 <span>{visibleGroups.length}</span></h3>
              <p>渠道加入后，使用该分组的 Key 都会受到影响。</p></div></div>
              <div className="routing-group-filters">{groupFilterControls}</div></div>}
            <div className="routing-scroll">
              <table className="routing-table routing-groups-table" aria-label={page ? `分组目录 ${visibleGroups.length} / ${groups.length}` : undefined} aria-labelledby={page ? undefined : titleID}><thead><tr><th scope="col">分组 / 对外模型</th><th scope="col">使用情况</th><th scope="col">操作</th></tr></thead>
                <tbody>{visibleGroups.map(group => {
                  const count = assignedKeys.get(group.id)?.length ?? 0;
                  const attached = !!channel && group.channels.includes(channel.name);
                  const isDefault = isDefaultRouteGroup(group);
                  const name = routeGroupDisplayName(group);
                  return <tr className="routing-row" key={group.id}>
                    <th scope="row"><button type="button" className="routing-group-name" title={name} onClick={event => inspectGroup(group.id,event.currentTarget)}>{name}</button>
                      <span className="routing-row-meta" title={group.legacy_key_id ? `${group.model} · 沿用 ${keyNames.get(group.legacy_key_id) || "旧 Key"}` : group.model}>
                        {isDefault ? <span className="routing-default-tag">默认</span> : <span>{group.model}</span>}{group.legacy_key_id && <span>沿用 {keyNames.get(group.legacy_key_id) || "旧 Key"}</span>}</span></th>
                    <td><span className="routing-usage"><span>{group.channels.length} 渠道</span><span>{count} Key</span></span></td>
                    <td><div className="routing-actions routing-group-actions">
                      {pickGroup ? <button type="button" className="button small" disabled={!writable || attached}
                        onClick={() => site ? begin({type:"site",group,account:site.account,siteGroup:site.group,models:site.models,keyCount:count})
                          : channel?.customId ? begin({type:"confirm",title:"加入路由分组",description:`将 ${channel.displayName} 的 ${group.model} 加入 ${sourceName} 的 ${name}？`,action:{action:"custom_channel",id:group.id,model:group.model,channel_id:channel.customId}})
                          : begin({type:"group",group:channel ? {...group,channels:[...group.channels,channel.name]} : group})}>
                        {attached ? "已在分组" : "加入分组"}
                      </button> : <>
                      <button type="button" className="button small" aria-label="设置" title="分组设置"
                        disabled={!writable || group.require_access_programs === undefined}
                        onClick={event => begin({type:"groupSettings",group},event.currentTarget)}><Settings aria-hidden="true" /></button>
                      <button type="button" className="button small" disabled={!writable} onClick={() => begin({type:"rename",group})}>重命名</button>
                      <button type="button" className="button small" disabled={!writable || !!group.legacy_key_id || count > 0}
                        title={count ? "先从调用 Key 解除分组引用" : undefined}
                        onClick={() => begin({type:"confirm",title:"删除路由分组",description:`删除「${name}」不会移除上游渠道。`,action:{action:"remove_group",id:group.id}})}>删除</button></>}
                    </div></td>
                  </tr>;
                })}</tbody>
              </table>
              {!visibleGroups.length && <p className="routing-empty">{query.isPending ? "正在读取路由分组…" : query.isError ? "未能读取在线配置"
                : filterKey && !keyNames.has(filterKey) ? "此 Key 不属于当前来源或已删除。请选择其他 Key。"
                : filterKey ? "此 Key 没有符合条件的分组。" : "没有匹配的路由分组。"}</p>}
            </div>
          </>}
        </div>
        <footer className="routing-footer">{notice}</footer>
        {readError !== null && <RoutingReadError title="配置读取失败" context={sourceName} message={readError} close={() => setReadError(null)} />}
        {modelReceiptOpen && !selectedKey && <Dialog.Root open onOpenChange={open => {if (!open) setModelReceiptOpen(false);}}>
          <Dialog.Portal><Dialog.Overlay className="dialog-overlay" />
            <Dialog.Content className="guide-dialog compact-dialog routing-inspect-dialog">
              <CompactDialogHeader context={sourceName}>模型修改结果</CompactDialogHeader>
              <div className="compact-dialog-scroll routing-read-error" role="status">{modelMessage}</div>
              <div className="compact-dialog-footer">{modelRecovery}<Dialog.Close className="button small">完成</Dialog.Close></div>
            </Dialog.Content>
          </Dialog.Portal>
        </Dialog.Root>}
        {inspected && <GroupInspection group={inspected} keys={assignedKeys.get(inspected.id) || []} close={() => setInspectID("")}
          onCustom={page === "groups" && user && writable ? () => {
            setInspectID("");
            begin({type:"custom",group:inspected,user},inspectOpener.current ?? undefined);
          } : undefined}
          restoreFocus={() => inspectOpener.current?.focus({preventScroll:true})} />}
        {selectedKey && page === "keys" && <Dialog.Root open onOpenChange={open => {
          if (open || busy || pending || inspectID) return;
          setInlineConfirm(null);setSelectedKeyID("");
        }}>
          <Dialog.Portal><Dialog.Overlay className="dialog-overlay" />
          <Dialog.Content className="guide-dialog compact-dialog routing-workspace routing-key-editor" onCloseAutoFocus={event => {
            event.preventDefault(); keyEditorOpener.current?.focus({preventScroll:true});
          }}>
            <CompactDialogHeader context={selectedKey.name} busy={busy || !!pending}>编辑 API Key</CompactDialogHeader>
            <div className="routing-key-editor-tools">
              <RoutingSearch label="搜索模型或分组" value={modelSearch} onChange={setModelSearch} />
            </div>
            <div className="routing-scroll" ref={modelList}><table className="routing-table routing-model-table" aria-label="模型授权">
              <thead><tr><th scope="col" className="routing-model-toggle">开放</th><th scope="col">对外模型</th><th scope="col">路由分组</th></tr></thead>
              <tbody>{visibleRoutes.map(({model,binding,imported,group}) => {
                const groupID = binding || imported?.id;
                const groupName = group && routeGroupDisplayName(group);
                const optionLabels = current?.cross_model_groups ? [] : choices.filter(item => item.group.model === model);
                const selectedLabel = optionLabels.find(item => item.group.id === groupID)?.text;
                const assigning = modelHasJob(selectedKey.id,model,"assign");
                const toggling = modelHasJob(selectedKey.id,model,"model_status");
                return <tr key={model}><td className="routing-model-toggle"><input type="checkbox" aria-label={`对外开放 ${model}`}
                  title={canManageModelStatus ? "仅影响此 Key，保留路由分组" : "来源需更新 uni-api"}
                  checked={!!binding && !paused.has(model)} disabled={!modelWritable || !canManageModelStatus || !group || assigning || toggling}
                  onChange={event => {
                    if (binding) runModelAction({action:"model_status",id:selectedKey.id,model,enabled:event.target.checked});
                    else if (imported) runModelAction({action:"assign",id:selectedKey.id,model,group:imported.id,enabled:true});
                  }} /></td>
                  <th scope="row" className="routing-identifier">{model}</th>
                  <td><div className="routing-inline-group">
                    {current?.cross_model_groups ? <GroupPicker model={model} groupID={groupID} choices={choices} revision={current.revision}
                      disabled={!modelWritable || assigning || (!binding && !canManageModelStatus)}
                      choose={target => runModelAction({action:"assign",id:selectedKey.id,model,group:target.id,
                        ...(target.model !== model ? {group_model:target.model} : {}),...(!binding ? {enabled:false} : {})})} />
                    : <select aria-label={`${model} 的路由分组`} title={selectedLabel} value={groupID} disabled={!modelWritable || assigning || (!binding && !canManageModelStatus)}
                      onChange={event => {
                        const target = byID.get(event.target.value);
                        if (!current || !target || target.model !== model || target.id === groupID) return;
                        const action:Assignment = {action:"assign",id:selectedKey.id,model,group:target.id,...(!binding ? {enabled:false} : {})};
                        const legacy = legacyRoute(current,target.id);
                        if (legacy) {
                          setSuccess(""); setFeedback("");
                          setInlineConfirm({action,legacy});
                        } else runModelAction(action);
                      }}>
                      {!group && <option value={groupID} disabled>分组不可用</option>}
                      {optionLabels.map(item => <option key={item.group.id} value={item.group.id}>{item.text}</option>)}
                    </select>}
                    {group && <button type="button" className="routing-text-button routing-inline-inspect" title="查看分组"
                      aria-label={`查看分组 ${groupName}${groupName === model ? "" : `（${model}）`}`}
                      onClick={event => inspectGroup(group.id,event.currentTarget)}><Layers /></button>}
                  </div></td></tr>;
              })}</tbody></table>
              {!visibleRoutes.length && <p className="routing-empty">{selectedRoutes.length ? "没有匹配的模型或分组。" : "这个 Key 暂无已接入的模型。"}</p>}
            </div>
            <div className="compact-dialog-footer">
              {onManageOther && <button type="button" className="button small" onClick={() => onManageOther(selectedKey.id)}><Layers />查看此 Key 的分组</button>}
              <Dialog.Close type="button" className="button small">完成</Dialog.Close>
            </div>
            <div className="routing-key-editor-receipt">
              <div className="routing-inline-message" role={modelWrite.error || inlineConfirm ? "alert" : "status"}
                tabIndex={modelWrite.error || inlineConfirm ? 0 : undefined}>
                {inlineConfirm ? (!current || inlineConfirm.legacy !== legacyRoute(current,inlineConfirm.action.group) ? "在线配置已更新，请取消后重新选择。"
                  : "此分组沿用旧 Key 路由。切换会将其固定为当前顺序，也会影响原来使用该组的 Key。")
                  : modelMessage}
              </div>
              {inlineConfirm && <div className="routing-actions">
                <button type="button" className="button small" onClick={() => setInlineConfirm(null)}>取消</button>
                <button type="button" className="button small primary" disabled={!modelWritable || !current || inlineConfirm.legacy !== legacyRoute(current,inlineConfirm.action.group)} onClick={() => {
                  const {action} = inlineConfirm; setInlineConfirm(null); runModelAction(action);
                }}>确认切换</button>
              </div>}
              {!inlineConfirm && modelRecovery}
            </div>
          </Dialog.Content></Dialog.Portal>
        </Dialog.Root>}
        {editor}
        {!!createdKey?.secret && !edit && <CreatedKeyReceipt key={createdKey.id} secret={createdKey.secret} close={() => setCreatedKey(undefined)} />}
        {keyCopy.copied && <div className="routing-copy-toast" role="status"><CircleCheck aria-hidden="true" />已复制 API Key</div>}
        {keyCopy.dialog && ("error" in keyCopy.dialog
          ? <RoutingReadError title="复制 API Key 失败" context={keyCopy.dialog.name} message={keyCopy.dialog.error} close={keyCopy.close} />
          : <CreatedKeyReceipt secret={keyCopy.dialog.secret} close={keyCopy.close} manualCopy={keyCopy.dialog} />)}
  </>;
  if (page) return <section className={`routing-workspace routing-page-directory routing-flat-page routing-${page}-page`} aria-label={page === "keys" ? "调用 API Key" : "路由分组"}>{workspace}</section>;
  return <Dialog.Root open onOpenChange={open => {if (!open && !busy && !pending) close();}}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="guide-dialog compact-dialog routing-workspace routing-dialog" onCloseAutoFocus={event => {
        if (restoreFocus) {event.preventDefault(); restoreFocus();}
      }}>{workspace}</Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>;
}

function CreatedKeyReceipt({secret,close,manualCopy}: {secret:string;close:()=>void;manualCopy?:{name:string;opener:HTMLElement}}) {
  const input = useRef<HTMLInputElement>(null);
  const [copyState,setCopyState] = useState<"idle"|"ok"|"failed">(manualCopy ? "failed" : "idle");
  async function copy() {
    try {
      await navigator.clipboard.writeText(secret);
      setCopyState("ok");
    } catch {
      input.current?.focus();
      input.current?.select();
      setCopyState("failed");
    }
  }
  return <Dialog.Root open onOpenChange={open => {if (!open) close();}}>
    <Dialog.Portal><Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="guide-dialog compact-dialog" onOpenAutoFocus={event => {
        if (manualCopy) {event.preventDefault(); input.current?.focus(); input.current?.select();}
      }} onCloseAutoFocus={event => {
        if (manualCopy) {event.preventDefault(); manualCopy.opener.focus({preventScroll:true});}
      }}>
        <CompactDialogHeader context={manualCopy?.name ?? "现在复制并保存到安全位置。"}>{manualCopy ? "复制 API Key" : "新的调用 API Key"}</CompactDialogHeader>
        <div className="compact-dialog-scroll">
          <label className="dialog-field">API Key<input ref={input} autoComplete="off" value={secret} readOnly onFocus={event => event.target.select()} /></label>
          <p className="routing-copy-status" role={copyState === "failed" ? "alert" : "status"}>
            {copyState === "ok" ? "已复制到剪贴板。" : copyState === "failed" ? "无法访问剪贴板，请手动复制已选中的密钥。" : ""}
          </p>
        </div>
        <div className="compact-dialog-footer">
          <button type="button" className="button small primary" onClick={() => void copy()}><Copy />复制</button>
          <Dialog.Close type="button" className="button small">完成</Dialog.Close>
        </div>
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>;
}

export function RoutingReadError({title,context,message,close}: {title:string;context?:string;message:string;close:()=>void}) {
  const previousFocus = useRef<HTMLElement | null>(null);
  return <Dialog.Root open onOpenChange={open => {if (!open) close();}}><Dialog.Portal>
    <Dialog.Overlay className="dialog-overlay" /><Dialog.Content className="guide-dialog compact-dialog routing-inspect-dialog"
      onOpenAutoFocus={() => {previousFocus.current = document.activeElement as HTMLElement;}}
      onCloseAutoFocus={event => {event.preventDefault(); previousFocus.current?.focus({preventScroll:true});}}>
      <CompactDialogHeader context={context}>{title}</CompactDialogHeader>
      <div className="compact-dialog-scroll routing-read-error" role="alert" tabIndex={0}>{message}</div>
      <div className="compact-dialog-footer"><Dialog.Close className="button small">关闭详情</Dialog.Close></div>
    </Dialog.Content>
  </Dialog.Portal></Dialog.Root>;
}

function GroupInspection({group,keys,close,restoreFocus,onCustom}: {group:RoutingGroup;keys:CallingKey[];close:()=>void;restoreFocus:()=>void;onCustom?:()=>void}) {
  const disabled = new Set(group.disabled);
  return <Dialog.Root open onOpenChange={open => {if (!open) close();}}><Dialog.Portal>
    <Dialog.Overlay className="dialog-overlay" />
    <Dialog.Content className="guide-dialog compact-dialog routing-inspect-dialog" onCloseAutoFocus={event => {event.preventDefault();restoreFocus();}}>
      <CompactDialogHeader context={`路由模型：${group.model}`}>路由分组详情</CompactDialogHeader>
      <div className="compact-dialog-scroll routing-inspect-body">
        <h3>{routeGroupDisplayName(group)}</h3>
        <p>{group.legacy_key_id ? "沿用旧路由策略。下方为已配置的渠道顺序。" : "按下列顺序尝试可用渠道。"}</p>
        <h4>使用此分组的 Key（{keys.length}）</h4>
        {keys.length ? <ul className="routing-linked-keys">{keys.map(key => <li key={key.id}><strong>{key.name}{!key.enabled && " · 已停用"}</strong>
          {Object.entries(key.models).filter(([,id]) => id === group.id).map(([model]) =>
            <div key={model}>{model}{key.disabled_models?.includes(model) && " · 未开放"}</div>)}
        </li>)}</ul> : <p>暂无 Key 使用。</p>}
        <h4>渠道顺序（{group.channels.length}）</h4>
        {group.channels.length ? <ol className="routing-order routing-inspect-order">{group.channels.map((name,index) => <li key={name}>
          <span className="routing-order-index">{index+1}</span><span className="routing-identifier">{name}</span>
          {disabled.has(name) && <small className="routing-muted">组内停用</small>}
        </li>)}</ol> : <p>尚未添加渠道。</p>}
      </div>
      <div className="compact-dialog-footer">{onCustom && <button type="button" className="button small" onClick={onCustom}>加入自定义渠道</button>}<Dialog.Close className="button small">完成</Dialog.Close></div>
    </Dialog.Content>
  </Dialog.Portal></Dialog.Root>;
}

function EditRouting({edit,current,savedRevision,busy,pending,feedback,close,reconcile,submit,acknowledge,restoreFocus}:{
  edit:Edit; current:RouteGroups; savedRevision:string; busy:boolean; pending:Pending | null; feedback:string;
  close:()=>void; reconcile:()=>void; submit:(action:Action)=>void; acknowledge:()=>void; restoreFocus:()=>void;
}) {
  const initial = edit.type === "group" || edit.type === "rename" ? edit.group : undefined;
  const initialName = initial ? routeGroupDisplayName(initial) : edit.type === "renameKey" ? edit.key.name : "";
  const [name,setName] = useState(initialName);
  const [model,setModel] = useState(initial?.model || "");
  const [modelQuery,setModelQuery] = useState("");
  const [channels,setChannels] = useState(initial?.channels || []);
  const [disabled,setDisabled] = useState(initial?.disabled || []);
  const [requireAccessPrograms,setRequireAccessPrograms] = useState(edit.type === "groupSettings" && edit.group.require_access_programs === true);
  const tokenSettings = edit.type === "groupSettings" ? edit.group.token_verification : undefined;
  const [verifyTokens,setVerifyTokens] = useState(tokenSettings?.enabled ?? false);
  const [openAIKey,setOpenAIKey] = useState("");
  const [clearOpenAIKey,setClearOpenAIKey] = useState(false);
  const replacementKey = clearOpenAIKey ? "" : openAIKey.trim() || undefined;
  const tokenUpdate = tokenSettings && (tokenSettings.enabled !== verifyTokens || replacementKey !== undefined)
    ? {enabled:verifyTokens,api_key:replacementKey} : undefined;
  const tokenSettingsValid = !verifyTokens || (replacementKey === undefined ? tokenSettings?.key_configured : !!replacementKey);
  const [candidate,setCandidate] = useState("");
  const customChannels = useQuery({...customChannelsOptions(edit.type === "custom" ? edit.user : ""), enabled:edit.type === "custom"});
  const candidates = edit.type === "custom" ? (customChannels.data?.data ?? []).filter(
    channel => channel.models.includes(edit.group.model) && !edit.group.channels.includes(customChannelProvider(channel.id))
  ) : [];
  const [upstream,setUpstream] = useState(() => {
    if (edit.type !== "site") return "";
    return [edit.group.model,...(edit.models.length === 1 ? edit.models : [])]
      .find((item):item is string => !!item && edit.models.includes(item)) || "";
  });
  const modelOptions = useMemo(() => {
    const builtIn = new Set(SUB_MODELS);
    const additional = new Set([...Object.values(current.providers).flat(), ...current.groups.map(item => item.model)]);
    return {builtIn:SUB_MODELS, additional:[...additional].filter(name => !builtIn.has(name)).sort()};
  }, [current]);
  const visibleBuiltIn = modelOptions.builtIn.filter(item => item === model || matches(modelQuery,item));
  const visibleAdditional = modelOptions.additional.filter(item => item === model || matches(modelQuery,item));
  const available = Object.entries(current.providers).filter(([,names]) => names.includes(model)).map(([id]) => id).filter(id => !channels.includes(id)).sort();
  const changed = savedRevision !== current.revision;
  const title = edit.type === "custom" ? "自定义渠道加入分组" : edit.type === "groupSettings" ? "分组设置" : edit.type === "rename" ? "重命名分组" : edit.type === "renameKey" ? "重命名 API Key" : edit.type === "group" ? (initial?.id ? "编辑路由分组" : "创建路由分组") : edit.type === "site" ? "站点渠道加入路由分组" : edit.type === "confirm" ? edit.title : "创建调用 API Key";
  const action:Action | undefined = edit.type === "confirm" ? edit.action :
    edit.type === "create" ? (name.trim() ? {action:"create_key",name:name.trim()} : undefined) :
    edit.type === "renameKey" ? (name.trim() && name.trim() !== edit.key.name ? {action:"rename_key",id:edit.key.id,name:name.trim()} : undefined) :
    edit.type === "rename" ? (name.trim() && name.trim() !== initialName ? {action:"rename_group",id:edit.group.id,model:edit.group.model,name:name.trim()} : undefined) :
    edit.type === "groupSettings" ? (tokenSettingsValid && (requireAccessPrograms !== edit.group.require_access_programs || tokenUpdate)
      ? {action:"set_group_access_programs",id:edit.group.id,model:edit.group.model,enabled:requireAccessPrograms,token_verification:tokenUpdate} : undefined) :
    edit.type === "group" ? (name.trim() && model ? {action:"save_group",id:edit.group.id,name:name.trim() === initialName ? edit.group.name : name.trim(),model,channels,disabled} : undefined) :
    edit.type === "custom" ? (candidates.some(channel => channel.id === candidate)
      ? {action:"custom_channel",id:edit.group.id,model:edit.group.model,channel_id:candidate} : undefined) :
    upstream ? {action:"site_channel", id:edit.group.id, model:edit.group.model, account_id:edit.account, site_group_id:edit.siteGroup, upstream_model:upstream} : undefined;
  function apply(event:FormEvent) {
    event.preventDefault();
    if (action && !busy && !pending && !changed) submit(action);
  }
  function move(index:number, offset:number) {
    const next = channels.slice();
    [next[index],next[index+offset]] = [next[index+offset],next[index]];
    setChannels(next);
  }
  let fields:ReactNode;
  if (edit.type === "groupSettings") fields = <><label className="dialog-field-full routing-access-programs">
    <input type="checkbox" role="switch" checked={requireAccessPrograms} onChange={event => setRequireAccessPrograms(event.target.checked)} />
    首个 SSE 事件的 access_programs 为空时切换渠道
  </label>
    {tokenSettings && <>
      <label className="dialog-field-full routing-access-programs">
        <input type="checkbox" role="switch" checked={verifyTokens} onChange={event => {
          setVerifyTokens(event.target.checked);
          if (event.target.checked) setClearOpenAIKey(false);
        }} />
        OpenAI 输入 Token 核验
      </label>
      <label className="dialog-field dialog-field-full">OpenAI API Key
        <input type="password" autoComplete="new-password" maxLength={512} value={openAIKey}
          placeholder={tokenSettings.key_configured ? "已配置，留空保留" : "sk-…"} disabled={clearOpenAIKey}
          required={verifyTokens && !tokenSettings.key_configured}
          onChange={event => setOpenAIKey(event.target.value)} />
      </label>
      {tokenSettings.key_configured && !verifyTokens && <label className="dialog-field-full routing-access-programs">
        <input type="checkbox" checked={clearOpenAIKey} onChange={event => setClearOpenAIKey(event.target.checked)} />
        清除已配置的 Key
      </label>}
    </>}
  </>;
  if (edit.type === "custom") fields = <>
    <p className="dialog-field-full routing-edit-note">{routeGroupDisplayName(edit.group)} · {edit.group.model}
      {edit.group.legacy_key_id && "。添加后，此分组将改用固定渠道顺序。"}</p>
    <label className="dialog-field dialog-field-full">自定义渠道
      <select value={candidate} onChange={event => setCandidate(event.target.value)}>
        <option value="">{customChannels.isPending ? "正在读取…" : customChannels.isError ? "渠道读取失败" : candidates.length ? "选择渠道" : "没有匹配的自定义渠道"}</option>
        {candidates.map(channel => <option key={channel.id} value={channel.id}>{channel.name}</option>)}
      </select>
    </label>
    {customChannels.isError && <button type="button" className="button small" onClick={() => void customChannels.refetch()}>重新读取</button>}
  </>;
  if (edit.type === "site") fields = <>
    <p className="dialog-field-full">对外模型 {edit.group.model} · 加到「{routeGroupDisplayName(edit.group)}」末尾。</p>
    {edit.keyCount > 1 && <p className="dialog-field-full">这会同时影响使用该分组的 {edit.keyCount} 个 Key。</p>}
    {edit.group.legacy_key_id && <p className="dialog-field-full">添加后，此旧模型路由切换到分组的固定顺序。</p>}
    <label className="dialog-field dialog-field-full">上游已验证模型
      <select value={upstream} onChange={event => setUpstream(event.target.value)} required>
        <option value="">选择上游模型</option>
        {edit.models.map(item => <option key={item} value={item}>{item}</option>)}
      </select>
    </label>
  </>;
  if (edit.type === "confirm") fields = <p className="dialog-field-full routing-edit-note">{edit.description}</p>;
  if (edit.type === "group" || edit.type === "rename" || edit.type === "create" || edit.type === "renameKey") fields = <label className="dialog-field dialog-field-full">
    {edit.type === "create" || edit.type === "renameKey" ? "Key 名称" : "分组名称"}<input autoComplete="off" required maxLength={edit.type === "create" || edit.type === "renameKey" ? 100 : 520} value={name} onChange={event => setName(event.target.value)} />
  </label>;
  if (edit.type === "group") fields = <>{fields}
    {initial?.id ? <div className="dialog-field dialog-field-full">对外模型<strong className="routing-identifier">{model}</strong></div> :
    <>
      <label className="dialog-field dialog-field-full">搜索内置模型或来源模型
        <input type="search" autoComplete="off" value={modelQuery} onChange={event => setModelQuery(event.target.value)} />
      </label>
      <label className="dialog-field dialog-field-full">对外模型
        <select value={model} onChange={event => {
          setModel(event.target.value);setChannels([]);setDisabled([]);setCandidate("");
        }}>
          <option value="">{visibleBuiltIn.length + visibleAdditional.length ? "选择模型" : "没有匹配的模型"}</option>
          {!!visibleBuiltIn.length && <optgroup label="内置模型">{visibleBuiltIn.map(item => <option key={item} value={item}>{item}</option>)}</optgroup>}
          {!!visibleAdditional.length && <optgroup label="来源已有模型">{visibleAdditional.map(item => <option key={item} value={item}>{item}</option>)}</optgroup>}
        </select>
      </label>
    </>}
      {initial?.legacy_key_id && <p className="dialog-field-full">保存后改用此分组的固定顺序，不再跟随该模型的旧 Key 路由、权重或嵌套 Key 限流。</p>}
      <p className="dialog-field-full routing-edit-note">这个分组有 {current.keys.filter(key => initial?.id && Object.values(key.models).includes(initial.id)).length} 个 Key 使用。组内停用不会影响该渠道在其他分组中的状态。</p>
      <label className="dialog-field">可加入的渠道<select value={candidate} onChange={event => setCandidate(event.target.value)}>
        <option value="">选择渠道</option>
        {available.map(item => <option key={item} value={item}>{item}</option>)}
      </select></label>
      <button type="button" className="button small routing-add" disabled={!candidate} onClick={() => {setChannels([...channels,candidate]);setCandidate("");}}>加入末尾</button>
      <ol className="routing-order dialog-field-full" aria-label="分组渠道顺序">
        {channels.map((item,index) => <li key={item}>
          <span className="routing-order-index">{index+1}</span><span className="routing-identifier">{item}</span>
          <div className="routing-actions">
            <label><input type="checkbox" checked={disabled.includes(item)} onChange={event => setDisabled(event.target.checked ? [...disabled,item] : disabled.filter(id => id !== item))} /> 组内停用</label>
            <button className="button small" type="button" disabled={index === 0} onClick={() => move(index,-1)} aria-label={`上移 ${item}`}>↑</button>
            <button className="button small" type="button" disabled={index === channels.length-1} onClick={() => move(index,1)} aria-label={`下移 ${item}`}>↓</button>
            <button className="button small" type="button" onClick={() => {setChannels(channels.filter(id => id !== item));setDisabled(disabled.filter(id => id !== item));}} aria-label={`移除 ${item}`}>移除</button>
          </div>
        </li>)}
      </ol>
  </>;
  const content = <>
        <CompactDialogHeader context={edit.type === "renameKey" ? edit.key.name : edit.type === "groupSettings" ? routeGroupDisplayName(edit.group) : undefined} busy={busy || !!pending}>{title}</CompactDialogHeader>
        <form className="compact-dialog-form" onSubmit={apply}>
          <div className="compact-dialog-scroll">
            <fieldset className="dialog-field-grid" disabled={busy || !!pending}>{fields}</fieldset>
            <div className="routing-feedback" role={feedback || changed ? "alert" : "status"} tabIndex={feedback ? 0 : undefined}>
              {feedback || (changed && !pending ? "在线版本已更新，请关闭并重新打开编辑器。" : "")}
            </div>
          </div>
          <div className="compact-dialog-footer">
            {pending ? <>
              <button className="button small" type="button" disabled={busy} onClick={acknowledge}>停止核对并刷新</button>
              <button className="button small primary" type="button" disabled={busy} onClick={reconcile}>核对原操作</button>
            </> : <><Dialog.Close type="button" className="button small" disabled={busy}>取消</Dialog.Close><button className={`button small ${edit.type === "confirm" && (edit.action.action === "delete_key" || edit.action.action === "remove_group") ? "danger" : "primary"}`}
              type="submit" disabled={busy || changed || !action}>确认保存</button></>}
          </div>
        </form>
  </>;
  return <Dialog.Root open onOpenChange={open => {if (!open && !busy && !pending) close();}}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="guide-dialog compact-dialog routing-edit-dialog"
        onCloseAutoFocus={event => {event.preventDefault();restoreFocus();}}>{content}</Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>;
}
