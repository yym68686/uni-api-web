import * as Dialog from "@radix-ui/react-dialog";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useId, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";
import { ApiError, controlRequest } from "./api";
import { CompactDialogHeader } from "./CompactDialog";
import { ChevronRight, CircleCheck, KeyRound, Layers, Plus, RefreshCw, Search, ShieldCheck } from "./icons";
import { SUB_MODELS } from "./sub2apiModels";
import "./routeGroups.css";

export type RoutingGroup = {
  id: string; name: string; model: string; channels: string[]; disabled: string[]; legacy_key_id?: string;
};
type CallingKey = {
  id: string; name: string; prefix: string; enabled: boolean; protected: boolean; models: Record<string, string | null>;
};
export type RouteGroups = {
  revision: string; writable: boolean; groups: RoutingGroup[];
  keys: CallingKey[]; providers: Record<string, string[]>;
  last_operation?: string;
  persistence_pending?: boolean; created?: { id: string; secret: string };
};
type Action =
  | {action:"save_group"; id: string; name: string; model: string; channels: string[]; disabled: string[]}
  | {action:"remove_group"; id: string}
  | {action:"create_key"; name: string}
  | {action:"key_status"; id: string; enabled: boolean}
  | {action:"delete_key"; id: string}
  | {action:"site_channel"; id:string; model:string; account_id:string; site_group_id:number; upstream_model:string}
  | {action:"assign"; id: string; model: string; group: string | null};
type Edit = {type:"group"; group: RoutingGroup} | {type:"create"} | {type:"assign"; key:CallingKey; model?:string}
  | {type:"site"; group:RoutingGroup; account:string; siteGroup:number; models:string[]}
  | {type:"confirm"; title:string; description:string; action:Action};
type Pending = { id: string; create: boolean };

export const routeGroupsPath = (source: string) => `/v1/sources/${encodeURIComponent(source)}/route-groups`;
const routeGroupsQuery = (source: string) => ["route-groups", source];
const errorMessage = (error: unknown) => error instanceof Error ? error.message : "无法确认在线配置。";
const matches = (query: string, ...values: string[]) => values.some(value => value.toLowerCase().includes(query.trim().toLowerCase()));
const defaultName = (group: RoutingGroup) => group.name === `${group.model}default`;

function KeyState({callingKey}: {callingKey: CallingKey}) {
  return <span className={`routing-key-state ${callingKey.enabled ? "is-enabled" : ""}`}>
    <span aria-hidden="true" />{callingKey.enabled ? "已启用" : "已停用"}
  </span>;
}

function RoutingSearch({label, value, onChange}: {label:string;value:string;onChange:(value:string)=>void}) {
  return <label className="routing-search"><Search /><input type="search" aria-label={label} placeholder={label} value={value}
    onChange={event => onChange(event.target.value)} /></label>;
}

type RoutingWorkspaceProps = {
  source:string; sourceName:string; restoreFocus?:()=>void; channel?:{name:string; models:string[]};
  site?:{account:string; group:number; models:string[]};
  sources?:{id:string; name:string}[];
  onSource?:(source:string)=>void;
  filterKey?:string;
  onFilterKey?:(keyID:string)=>void;
  onManageOther?:(keyID?:string)=>void;
} & ({page:"groups" | "keys"; close?:never} | {page?:never; close:()=>void});

export function RouteGroupSettings({source, sourceName, page, close, restoreFocus, channel, site, sources, onSource, filterKey = "", onFilterKey, onManageOther}:RoutingWorkspaceProps) {
  const cache = useQueryClient();
  const path = routeGroupsPath(source);
  const query = useQuery({
    queryKey:routeGroupsQuery(source),
    queryFn:({signal}) => controlRequest<RouteGroups>(path, {signal}),
    retry:false,
    refetchOnWindowFocus:false,
  });
  const current = query.data;
  const pickGroup = !!channel || !!site;
  const isDirectory = page !== "keys" && (page === "groups" || pickGroup);
  const [keySearch,setKeySearch] = useState("");
  const [modelSearch,setModelSearch] = useState("");
  const [groupSearch,setGroupSearch] = useState("");
  const [groupModel,setGroupModel] = useState("");
  const [selectedKeyID,setSelectedKeyID] = useState("");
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
  const [success,setSuccess] = useState("");
  const [createdKey,setCreatedKey] = useState<RouteGroups["created"]>();
  const opener = useRef<HTMLElement | null>(null);
  const begin = (next:Edit) => {
    opener.current = document.activeElement as HTMLElement;
    setEditRevision(current?.revision || "");
    setFeedback("");
    setSuccess("");
    setEdit(next);
  };
  const dismissEdit = () => {
    setEdit(null);
    setFeedback("");
  };
  const invalidate = () => {
    for (const key of ["channel-management", "channel-routes", "catalog", "keys", "api-keys", "model-channels", "channel-import-keys", "sub-import-options", "configured-import-options"]) {
      void cache.invalidateQueries({queryKey:[key]});
    }
  };
  async function transact(action?:Action) {
    if (inFlight.current || !current?.writable || (!action && !pending)) return;
    inFlight.current = true;
    setBusy(true);
    setFeedback("");
    const checking = !action;
    const operation = action ? {id:crypto.randomUUID(), create:action.action === "create_key"} : pending!;
    try {
      const result = await controlRequest<RouteGroups>(action?.action === "site_channel" ? path + "/site-channel" : path, {
        method:"POST",
        body:JSON.stringify({revision:editRevision, operation_id:operation.id, ...(action || {action:"reconcile"})}),
      });
      if (result.last_operation !== operation.id || typeof result.revision !== "string" || !Array.isArray(result.groups) || !Array.isArray(result.keys)) {
        throw new Error("没有收到可确认的路由回执。请核对原操作，不要重复提交。");
      }
      const {created, persistence_pending, ...view} = result;
      await cache.cancelQueries({queryKey:routeGroupsQuery(source)});
      cache.setQueryData(routeGroupsQuery(source), view);
      if (created?.secret) setCreatedKey(created);
      invalidate();
      if (persistence_pending) {
        setPending(operation);
        setFeedback("在线配置已应用，但恢复配置尚未确认。请核对原操作；不要重复提交。");
      } else {
        setPending(null);
        setEdit(null);
        const createdID = created?.id || (checking && operation.create ? createdKey?.id : undefined);
        if (createdID) { setKeySearch(""); setModelSearch(""); setSelectedKeyID(createdID); }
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
  const {groups,keys,byID,keyNames,assignedKeys,keyRoutes} = useMemo(() => {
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
    return {groups,keys,keyRoutes,assignedKeys,byID:new Map(groups.map(group => [group.id,group])),keyNames:new Map(keys.map(key => [key.id,key.name]))};
  }, [current]);
  const candidateGroups = groups.filter(group => !channel || channel.models.includes(group.model));
  const groupModels = [...new Set(candidateGroups.map(group => group.model))].sort();
  const visibleGroups = candidateGroups.filter(group => (!groupModel || group.model === groupModel) &&
    (!filterKey || assignedKeys.get(group.id)?.some(key => key.id === filterKey)) &&
    (matches(groupSearch,group.name,group.model,keyNames.get(group.legacy_key_id || "") || "") ||
      group.channels.some(channel => matches(groupSearch,channel))))
    .sort((a,b) => a.model.localeCompare(b.model) || a.name.localeCompare(b.name));
  const visibleKeys = keys.filter(key => matches(keySearch,key.name,key.prefix));
  const selectedKey = visibleKeys.find(key => key.id === selectedKeyID) || visibleKeys[0];
  const selectedRoutes = (selectedKey && keyRoutes.get(selectedKey.id)) || [];
  const visibleRoutes = selectedRoutes.filter(([model,id]) => matches(modelSearch,model,byID.get(id!)?.name || ""));
  const inspected = byID.get(inspectID);
  const writable = !!current?.writable && !query.isError && !busy && !pending;
  const chooseKey = (id:string) => {
    setSelectedKeyID(id); setModelSearch("");
    if (modelList.current) modelList.current.scrollTop = 0;
  };
  const inspectGroup = (id:string, opener:HTMLElement) => { inspectOpener.current = opener; setInspectID(id); };
  const showReadError = () => setReadError(errorMessage(query.error));
  const workspace = <>
        {!page && <CompactDialogHeader context={<><span className="routing-source">{sourceName}</span><span className="routing-context">
          {channel ? channel.name : site ? "选择站点渠道的目标分组" : "Key 决定可调用哪些模型；分组决定每个模型的渠道顺序。"}</span></>}
          busy={busy || !!pending}>{pickGroup ? "渠道接入路由分组" : "调用 API Key 管理"}</CompactDialogHeader>}
        <div className="routing-toolbar">
          {page === "groups" ? <h3 id={titleID}>分组目录 <span>{visibleGroups.length} / {groups.length}</span></h3>
            : page === "keys" ? <button type="button" className="button small routing-manage" disabled={busy || !!pending || !selectedKey || !onManageOther}
              onClick={() => onManageOther?.(selectedKey?.id)}><Layers />查看此 Key 的分组<ChevronRight /></button>
            : pickGroup ? sources && <label className="routing-source-select">目标来源 <select value={source} aria-label="目标来源" onChange={event => onSource?.(event.target.value)}>
              {sources.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
            </select></label> : null}
          <div className="routing-actions routing-primary-actions">
            <button type="button" className="button small routing-refresh" aria-label="刷新配置" title="刷新配置" disabled={query.isFetching || busy}
              onClick={() => {setSuccess(""); void query.refetch();}}><RefreshCw className={query.isFetching ? "spin" : undefined} /></button>
            {!pickGroup && <button type="button" className="button small primary" disabled={!writable}
              onClick={() => page === "groups" ? begin({type:"group",group:{id:"",name:"",model:groupModel,channels:[],disabled:[]}}) : begin({type:"create"})}>
              {page === "groups" ? <Plus /> : <KeyRound />}{page === "groups" ? "创建分组" : "创建 Key"}
            </button>}
          </div>
        </div>
        <div className={`routing-results ${isDirectory ? "routing-group-layout" : "routing-key-layout"}`}>
          {!isDirectory ? <>
            <aside className="routing-directory" aria-label="调用 Key 列表">
              <div className="routing-directory-header"><h3>调用 Key <span>{keys.length}</span></h3>
                <RoutingSearch label="搜索 Key" value={keySearch} onChange={value => {setKeySearch(value);setModelSearch("");}} />
              </div>
              <ul className="routing-key-list">{visibleKeys.map(key => <li key={key.id}>
                <button type="button" className="routing-key-option" aria-pressed={key.id === selectedKey?.id} onClick={() => chooseKey(key.id)}>
                  <span className="routing-key-label"><strong>{key.name}</strong><code>{key.prefix}</code></span>
                  <span className="routing-key-meta"><KeyState callingKey={key} /><small>{keyRoutes.get(key.id)?.length ?? 0} 个模型</small></span>
                </button>
              </li>)}</ul>
              <label className="routing-key-select"><span>选择调用 Key</span><select value={selectedKey?.id || ""} onChange={event => chooseKey(event.target.value)}>
                {!visibleKeys.length && <option value="">没有可选的 Key</option>}
                {visibleKeys.map(key => <option key={key.id} value={key.id}>{key.name} · {key.prefix} · {keyRoutes.get(key.id)?.length ?? 0} 个模型</option>)}
              </select></label>
            </aside>
            <section className="routing-detail" aria-labelledby={titleID}>
              {selectedKey ? <>
                <div className="routing-detail-header">
                  <div className="routing-selected-key"><h3 id={titleID}>{selectedKey.name}</h3><div><code>{selectedKey.prefix}</code><KeyState callingKey={selectedKey} />
                    {selectedKey.protected && <span className="routing-protected"><ShieldCheck />受保护</span>}</div></div>
                  {!selectedKey.protected && <div className="routing-actions" aria-label="当前 Key 的管理操作">
                    <button type="button" className="button small" disabled={!writable} onClick={() => begin({type:"confirm",title:selectedKey.enabled ? "停用调用 Key" : "启用调用 Key",
                      description:selectedKey.enabled ? `停用后，${selectedKey.name} 暂时无法发起请求。已有模型授权会保留。` : `重新启用 ${selectedKey.name}，恢复已保存的模型授权。`,
                      action:{action:"key_status",id:selectedKey.id,enabled:!selectedKey.enabled}})}>{selectedKey.enabled ? "停用" : "恢复启用"}</button>
                    <button type="button" className="button small danger" disabled={!writable} onClick={() => begin({type:"confirm",title:"撤销并删除调用 Key",
                      description:`${selectedKey.name}：此操作无法恢复，历史记录和共享分组会保留。`,action:{action:"delete_key",id:selectedKey.id}})}>删除 Key</button>
                  </div>}
                </div>
                <div className="routing-section-heading"><div><h4>模型授权 <span>{selectedRoutes.length}</span></h4>
                  <p>只可调用下列模型。授权或改分组不会改变渠道顺序。</p></div>
                  <button type="button" className="button small" disabled={!writable} onClick={() => begin({type:"assign",key:selectedKey})}><Plus />授权模型</button>
                </div>
                <div className="routing-model-filter"><RoutingSearch label="搜索模型或分组" value={modelSearch} onChange={setModelSearch} /></div>
                <div className="routing-scroll" ref={modelList}>
                  <table className="routing-table routing-model-table"><thead><tr><th scope="col">对外模型</th><th scope="col">当前分组</th><th scope="col">操作</th></tr></thead>
                    <tbody>{visibleRoutes.map(([model,groupID]) => {
                      const group = byID.get(groupID!);
                      return <tr className="routing-row" key={model}>
                        <th scope="row"><span className="routing-identifier">{model}</span></th>
                        <td>{group ? <button type="button" className={`routing-group-link ${defaultName(group) ? "is-default" : ""}`}
                          aria-label={`查看分组 ${group.name}（${model}）`} title={group.name} onClick={event => inspectGroup(group.id,event.currentTarget)}>
                          <span>{defaultName(group) ? "默认分组" : group.name}</span><ChevronRight /></button> : <span className="routing-muted">分组不可用</span>}</td>
                        <td><button type="button" className="button small routing-change" disabled={!writable} aria-label={`更换 ${model} 的分组`}
                          onClick={() => begin({type:"assign",key:selectedKey,model})}>改分组</button></td>
                      </tr>;
                    })}</tbody>
                  </table>
                  {!visibleRoutes.length && <p className="routing-empty">{selectedRoutes.length ? "没有匹配的模型或分组。" : "这个 Key 暂未授权模型。授权后才能发起模型请求。"}</p>}
                </div>
              </> : <div className="routing-empty"><h3 id={titleID}>{query.isPending ? "正在读取调用 Key" : query.isError ? "未能读取在线配置" : keys.length ? "没有匹配的 Key" : "还没有调用 Key"}</h3></div>}
            </section>
          </> : <>
            <div className="routing-group-heading">{!page && <div className="routing-section-heading"><div><h3 id={titleID}>选择目标分组 <span>{visibleGroups.length}</span></h3>
              <p>渠道加入后，使用该分组的 Key 都会受到影响。</p></div></div>}
              <div className="routing-group-filters"><RoutingSearch label="搜索分组、模型或渠道" value={groupSearch} onChange={setGroupSearch} />
                <select aria-label="按对外模型筛选" value={groupModel} onChange={event => setGroupModel(event.target.value)}>
                  <option value="">全部模型</option>{groupModels.map(model => <option key={model} value={model}>{model}</option>)}
                </select>
                {page === "groups" && onFilterKey && <select aria-label="按 API Key 筛选" value={filterKey} onChange={event => onFilterKey(event.target.value)}>
                  <option value="">全部 API Key</option>
                  {filterKey && !keyNames.has(filterKey) && <option value={filterKey}>{query.isPending ? "正在读取所选 Key…" : "所选 Key 不可用"}</option>}
                  {keys.map(key => <option key={key.id} value={key.id}>{key.name} · {key.prefix}{!key.enabled ? " · 已停用" : ""}</option>)}
                </select>}
              </div></div>
            <div className="routing-scroll">
              <table className="routing-table routing-groups-table" aria-labelledby={titleID}><thead><tr><th scope="col">分组 / 对外模型</th><th scope="col">使用情况</th><th scope="col">操作</th></tr></thead>
                <tbody>{visibleGroups.map(group => {
                  const count = assignedKeys.get(group.id)?.length ?? 0;
                  const attached = !!channel && group.channels.includes(channel.name);
                  return <tr className="routing-row" key={group.id}>
                    <th scope="row"><button type="button" className="routing-group-name" title={group.name} onClick={event => inspectGroup(group.id,event.currentTarget)}>{group.name}</button>
                      <span className="routing-row-meta"><span>{group.model}</span>{page && defaultName(group) && <span className="routing-default-tag">默认</span>}{group.legacy_key_id && <span>沿用 {keyNames.get(group.legacy_key_id) || "旧 Key"}</span>}</span></th>
                    <td><span className="routing-usage"><span>{group.channels.length} 渠道</span><span>{count} Key</span></span></td>
                    <td><div className="routing-actions routing-group-actions">
                      <button type="button" className="button small" disabled={!writable || attached}
                        onClick={() => site ? begin({type:"site",group,account:site.account,siteGroup:site.group,models:site.models})
                          : begin({type:"group",group:channel ? {...group,channels:[...group.channels,channel.name]} : group})}>
                        {attached ? "已在分组" : pickGroup ? "加入分组" : "编辑渠道顺序"}
                      </button>
                      {!group.legacy_key_id && !pickGroup && <button type="button" className="button small" disabled={!writable || count > 0}
                        title={count ? "先从调用 Key 解除分组引用" : undefined}
                        onClick={() => begin({type:"confirm",title:"删除路由分组",description:`删除「${group.name}」不会移除上游渠道。`,action:{action:"remove_group",id:group.id}})}>删除分组</button>}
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
        <footer className="routing-footer">
          <div className="routing-notice" role="status" tabIndex={success?.length > 35 ? 0 : undefined}>
            {query.isFetching ? "正在读取在线配置…" : query.isError ? <button className="routing-text-button" type="button" onClick={showReadError}>配置读取失败 · 查看详情</button>
              : current && !current.writable ? "只读 · 请检查来源的配置托管或启动恢复。"
              : success ? <span className="routing-saved"><CircleCheck />{success}</span>
              : current ? <span className="routing-live"><span aria-hidden="true" />在线配置</span> : null}
          </div>
        </footer>
        {readError !== null && <RoutingReadError title="配置读取失败" context={sourceName} message={readError} close={() => setReadError(null)} />}
        {inspected && <GroupInspection group={inspected} keys={assignedKeys.get(inspected.id) || []} close={() => setInspectID("")}
          restoreFocus={() => inspectOpener.current?.focus({preventScroll:true})} />}
        {edit && current && <EditRouting edit={edit} current={current} savedRevision={editRevision} busy={busy} pending={pending}
          feedback={feedback} close={dismissEdit} reconcile={() => void transact()} submit={action => void transact(action)}
          openGroups={onManageOther && (() => onManageOther())}
          acknowledge={() => {setPending(null);dismissEdit();void query.refetch();}}
          restoreFocus={() => opener.current?.focus({preventScroll:true})} />}
        {!!createdKey?.secret && !edit && <Dialog.Root open onOpenChange={open => {if (!open) setCreatedKey(undefined);}}>
          <Dialog.Portal>
            <Dialog.Overlay className="dialog-overlay" />
            <Dialog.Content className="guide-dialog compact-dialog">
              <CompactDialogHeader context="只显示一次。现在复制并保存到安全位置。">新的调用 API Key</CompactDialogHeader>
              <div className="compact-dialog-scroll"><label className="dialog-field">API Key<input autoComplete="off" value={createdKey.secret} readOnly onFocus={event => event.target.select()} /></label></div>
              <div className="compact-dialog-footer"><Dialog.Close className="button small">完成</Dialog.Close></div>
            </Dialog.Content>
          </Dialog.Portal>
        </Dialog.Root>}
  </>;
  if (page) return <section className="routing-workspace routing-page-directory" aria-labelledby={titleID}>{workspace}</section>;
  return <Dialog.Root open onOpenChange={open => {if (!open && !busy && !pending) close();}}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="guide-dialog compact-dialog routing-workspace routing-dialog" onCloseAutoFocus={event => {
        if (restoreFocus) {event.preventDefault(); restoreFocus();}
      }}>{workspace}</Dialog.Content>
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

function GroupInspection({group,keys,close,restoreFocus}: {group:RoutingGroup;keys:CallingKey[];close:()=>void;restoreFocus:()=>void}) {
  const disabled = new Set(group.disabled);
  return <Dialog.Root open onOpenChange={open => {if (!open) close();}}><Dialog.Portal>
    <Dialog.Overlay className="dialog-overlay" />
    <Dialog.Content className="guide-dialog compact-dialog routing-inspect-dialog" onCloseAutoFocus={event => {event.preventDefault();restoreFocus();}}>
      <CompactDialogHeader context={`对外模型：${group.model}`}>路由分组详情</CompactDialogHeader>
      <div className="compact-dialog-scroll routing-inspect-body">
        <h3>{group.name}</h3>
        <p>{group.legacy_key_id ? "沿用旧路由策略。下方为已配置的渠道顺序。" : "按下列顺序尝试可用渠道。"}</p>
        <h4>使用此分组的 Key（{keys.length}）</h4>
        {keys.length ? <ul className="routing-linked-keys">{keys.map(key => <li key={key.id}>{key.name}{!key.enabled && " · 已停用"}</li>)}</ul> : <p>暂无 Key 使用。</p>}
        <h4>渠道顺序（{group.channels.length}）</h4>
        {group.channels.length ? <ol className="routing-order routing-inspect-order">{group.channels.map((name,index) => <li key={name}>
          <span className="routing-order-index">{index+1}</span><span className="routing-identifier">{name}</span>
          {disabled.has(name) && <small className="routing-muted">组内停用</small>}
        </li>)}</ol> : <p>尚未添加渠道。</p>}
      </div>
      <div className="compact-dialog-footer"><Dialog.Close className="button small">完成</Dialog.Close></div>
    </Dialog.Content>
  </Dialog.Portal></Dialog.Root>;
}

function EditRouting({edit,current,savedRevision,busy,pending,feedback,close,reconcile,submit,acknowledge,restoreFocus,openGroups}:{
  edit:Edit; current:RouteGroups; savedRevision:string; busy:boolean; pending:Pending | null; feedback:string;
  close:()=>void; reconcile:()=>void; submit:(action:Action)=>void; acknowledge:()=>void; restoreFocus:()=>void; openGroups?:()=>void;
}) {
  const initial = edit.type === "group" ? edit.group : undefined;
  const [name,setName] = useState(initial?.name || "");
  const [model,setModel] = useState(initial?.model || (edit.type === "assign" ? edit.model || "" : ""));
  const [modelQuery,setModelQuery] = useState("");
  const [channels,setChannels] = useState(initial?.channels || []);
  const [disabled,setDisabled] = useState(initial?.disabled || []);
  const [candidate,setCandidate] = useState("");
  const [group,setGroup] = useState(edit.type === "assign" ? edit.key.models[model] || "" : "");
  const [upstream,setUpstream] = useState(edit.type === "site" && edit.models.includes(edit.group.model) ? edit.group.model : "");
  const groupsForModel = current.groups.filter(item => item.model === model);
  const modelOptions = useMemo(() => {
    const builtIn = new Set(SUB_MODELS);
    const additional = new Set([...Object.values(current.providers).flat(), ...current.groups.map(item => item.model)]);
    if (edit.type === "assign") for (const [name,id] of Object.entries(edit.key.models)) if (id) additional.add(name);
    return {builtIn:SUB_MODELS, additional:[...additional].filter(name => !builtIn.has(name)).sort()};
  }, [current,edit]);
  const visibleBuiltIn = modelOptions.builtIn.filter(item => item === model || matches(modelQuery,item));
  const visibleAdditional = modelOptions.additional.filter(item => item === model || matches(modelQuery,item));
  const available = Object.entries(current.providers).filter(([,names]) => names.includes(model)).map(([id]) => id).filter(id => !channels.includes(id)).sort();
  const changed = savedRevision !== current.revision;
  const originalGroup = edit.type === "assign" ? edit.key.models[model] || "" : "";
  const chosenGroup = groupsForModel.find(item => item.id === group);
  const title = edit.type === "group" ? (initial?.id ? "编辑路由分组" : "创建路由分组") : edit.type === "assign" ? (edit.model ? "更换模型分组" : "授权模型") : edit.type === "site" ? "站点渠道加入路由分组" : edit.type === "confirm" ? edit.title : "创建调用 API Key";
  const action:Action | undefined = edit.type === "confirm" ? edit.action :
    edit.type === "create" ? (name.trim() ? {action:"create_key",name:name.trim()} : undefined) :
    edit.type === "group" ? (name.trim() && model ? {action:"save_group",id:initial!.id,name:name.trim(),model,channels,disabled} : undefined) :
    edit.type === "site" ? (upstream ? {action:"site_channel", id:edit.group.id, model:edit.group.model, account_id:edit.account, site_group_id:edit.siteGroup, upstream_model:upstream} : undefined) :
    model && group !== originalGroup && (!group || chosenGroup) ? {action:"assign",id:edit.key.id,model,group:group || null} : undefined;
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
  if (edit.type === "site") fields = <>
    <p className="dialog-field-full">对外模型 {edit.group.model} · 加到「{edit.group.name}」末尾。</p>
    {edit.group.legacy_key_id && <p className="dialog-field-full">添加后，此旧模型路由切换到分组的固定顺序。</p>}
    <label className="dialog-field dialog-field-full">上游已验证模型
      <select value={upstream} onChange={event => setUpstream(event.target.value)} required>
        <option value="">选择上游模型</option>
        {edit.models.map(item => <option key={item} value={item}>{item}</option>)}
      </select>
    </label>
  </>;
  if (edit.type === "confirm") fields = <p className="dialog-field-full routing-edit-note">{edit.description}</p>;
  if (edit.type === "group" || edit.type === "create") fields = <label className="dialog-field dialog-field-full">
    {edit.type === "group" ? "分组名称" : "Key 名称"}<input autoComplete="off" required maxLength={edit.type === "group" ? 256 : 100} value={name} onChange={event => setName(event.target.value)} />
  </label>;
  if (edit.type === "group" || edit.type === "assign") fields = <>{fields}
    {initial?.id || (edit.type === "assign" && edit.model) ? <div className="dialog-field dialog-field-full">对外模型<strong className="routing-identifier">{model}</strong></div> :
    <>
      <label className="dialog-field dialog-field-full">搜索内置模型或来源模型
        <input type="search" autoComplete="off" value={modelQuery} onChange={event => setModelQuery(event.target.value)} />
      </label>
      <label className="dialog-field dialog-field-full">对外模型
        <select value={model} onChange={event => {
          setModel(event.target.value);setChannels([]);setDisabled([]);setCandidate("");
          setGroup(edit.type === "assign" ? edit.key.models[event.target.value] || "" : "");
        }}>
          <option value="">{visibleBuiltIn.length + visibleAdditional.length ? "选择模型" : "没有匹配的模型"}</option>
          {!!visibleBuiltIn.length && <optgroup label="内置模型">{visibleBuiltIn.map(item => <option key={item} value={item}>{item}</option>)}</optgroup>}
          {!!visibleAdditional.length && <optgroup label="来源已有模型">{visibleAdditional.map(item => <option key={item} value={item}>{item}</option>)}</optgroup>}
        </select>
      </label>
    </>}
    {edit.type === "assign" && <><label className="dialog-field dialog-field-full">{originalGroup ? "分配到" : "路由分组"}
      <select value={group} disabled={!model || (!groupsForModel.length && !originalGroup)} onChange={event => setGroup(event.target.value)}>
        <option value="">{originalGroup ? "取消此模型的授权" : "选择路由分组"}</option>
        {groupsForModel.map(item =>
          <option key={item.id} value={item.id}>{item.name}{item.legacy_key_id ? ` · ${current.keys.find(key => key.id === item.legacy_key_id)?.name || "旧路由"}` : ""}</option>)}
      </select>
    </label>
      {model && !groupsForModel.length && !originalGroup && <div className="routing-edit-note dialog-field-full">
        <p>当前来源还没有这个模型的路由分组。先创建分组并添加可用渠道，再回来授权。</p>
        {openGroups && <button type="button" className="button small" onClick={openGroups}>前往分组管理</button>}
      </div>}
      {group !== originalGroup && <p className="routing-edit-note dialog-field-full">{!group ? "保存后，此 Key 将无法调用该模型。" : chosenGroup?.legacy_key_id ? "选择此旧路由会将它转为固定顺序，也会影响原来使用该组的 Key。" : chosenGroup && !chosenGroup.channels.some(channel => !chosenGroup.disabled.includes(channel)) ? "这个分组当前没有启用的渠道。可以保存授权，但调用要等分组有可用渠道。" : "只修改此 Key 的模型授权，不改变分组内的渠道顺序。"}</p>}
    </>}
    {edit.type === "group" && <>
      {initial?.legacy_key_id && <p className="dialog-field-full">保存后改用此分组的固定顺序，不再跟随该模型的旧 Key 路由、权重或嵌套 Key 限流。</p>}
      <p className="dialog-field-full routing-edit-note">这个分组有 {current.keys.filter(key => model && initial?.id && key.models[model] === initial.id).length} 个 Key 使用。组内停用不会影响该渠道在其他分组中的状态。</p>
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
    </>}
  </>;
  return <Dialog.Root open onOpenChange={open => {if (!open && !busy && !pending) close();}}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="guide-dialog compact-dialog routing-edit-dialog"
        onCloseAutoFocus={event => {event.preventDefault();restoreFocus();}}>
        <CompactDialogHeader context={edit.type === "assign" ? edit.key.name : undefined} busy={busy || !!pending}>{title}</CompactDialogHeader>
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
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>;
}
