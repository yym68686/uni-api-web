import * as Dialog from "@radix-ui/react-dialog";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useRef, useState, type FormEvent, type ReactNode } from "react";
import { ApiError, controlRequest } from "./api";
import { CompactDialogHeader } from "./CompactDialog";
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

export function RouteGroupSettings({source, sourceName, close, restoreFocus, channel, site, sources, onSource}:{
  source:string; sourceName:string; close:()=>void; restoreFocus?:()=>void; channel?:{name:string; models:string[]};
  site?:{account:string; group:number; models:string[]};
  sources?:{id:string; name:string}[];
  onSource?:(source:string)=>void;
}) {
  const cache = useQueryClient();
  const path = routeGroupsPath(source);
  const query = useQuery({
    queryKey:routeGroupsQuery(source),
    queryFn:({signal}) => controlRequest<RouteGroups>(path, {signal}),
    retry:false,
    refetchOnWindowFocus:false,
  });
  const current = query.data;
  const [section,setSection] = useState<"groups" | "keys">(channel || site ? "groups" : "keys");
  const [search,setSearch] = useState("");
  const [edit,setEdit] = useState<Edit | null>(null);
  const [editRevision,setEditRevision] = useState("");
  const [busy,setBusy] = useState(false);
  const inFlight = useRef(false);
  const [pending,setPending] = useState<Pending | null>(null);
  const [feedback,setFeedback] = useState("");
  const [success,setSuccess] = useState("");
  const [secret,setSecret] = useState("");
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
      if (created?.secret) setSecret(created.secret);
      invalidate();
      if (persistence_pending) {
        setPending(operation);
        setFeedback("在线配置已应用，但恢复配置尚未确认。请核对原操作；不要重复提交。");
      } else {
        setPending(null);
        setEdit(null);
        setSuccess(checking && operation.create && !secret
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
  const groups = current?.groups || [];
  const keys = current?.keys || [];
  const byID = new Map(groups.map(group => [group.id, group]));
  const keyNames = new Map(keys.map(key => [key.id, key.name]));
  const matching = (value:string) => value.toLocaleLowerCase().includes(search.trim().toLocaleLowerCase());
  const assignedCount = (id:string) => keys.filter(key => Object.values(key.models).includes(id)).length;
  return <Dialog.Root open onOpenChange={open => {if (!open && !busy && !pending) close();}}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="guide-dialog compact-dialog routing-dialog" onCloseAutoFocus={event => {
        if (restoreFocus) {event.preventDefault(); restoreFocus();}
      }}>
        <CompactDialogHeader context={sourceName} busy={busy || !!pending}>调用 API Key 与路由分组</CompactDialogHeader>
        <div className="routing-toolbar">
          <div className="routing-actions" aria-label="路由设置视图">
            {!channel && !site && <>
              <button type="button" className="button small" aria-pressed={section === "keys"} onClick={() => {setSection("keys");setSearch("");}}>调用 API Key</button>
              <button type="button" className="button small" aria-pressed={section === "groups"} onClick={() => {setSection("groups");setSearch("");}}>路由分组</button>
            </>}
            {sources && <label>目标来源 <select value={source} aria-label="目标来源" onChange={event => onSource?.(event.target.value)}>
              {sources.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
            </select></label>}
          </div>
          <div className="routing-actions">
            <input aria-label="搜索 Key、模型或分组" value={search} onChange={event => setSearch(event.target.value)} placeholder="搜索" />
            {!site && !channel && <button type="button" className="button small" disabled={!current?.writable || busy || !!pending}
              onClick={() => section === "keys" ? begin({type:"create"}) : begin({type:"group",group:{id:"",name:"",model:"",channels:[],disabled:[]}})}>
              {section === "keys" ? "创建 Key" : "创建分组"}
            </button>}
            <button type="button" className="button small" disabled={query.isFetching || busy} onClick={() => {void query.refetch();}}>刷新</button>
          </div>
        </div>
        <div className="routing-notice" role="status">
          {query.isPending ? "正在读取在线配置…" : query.isError ? errorMessage(query.error) :
            !current?.writable ? "只读：请先启用保留临时配置或完整配置托管。" : success}
        </div>
        <div className="compact-dialog-scroll routing-results">
          {section === "groups" && groups.filter(group => matching([group.name, group.model, keyNames.get(group.legacy_key_id || ""), ...group.channels].join(" ")))
            .filter(group => !channel || channel.models.includes(group.model))
            .map(group => <section className="routing-row" key={group.id}>
              <div className="routing-row-text"><strong>{group.name}</strong><small>{group.model} · {group.channels.length} 个渠道 · {assignedCount(group.id)} 个 Key
                {group.legacy_key_id && ` · 旧路由：${keyNames.get(group.legacy_key_id) || group.legacy_key_id}`}
              </small></div>
              <div className="routing-actions">
                <button type="button" className="button small" disabled={!current?.writable}
                  onClick={() => site ? begin({type:"site",group,account:site.account,siteGroup:site.group,models:site.models})
                    : begin({type:"group",group:channel && !group.channels.includes(channel.name)
                      ? {...group,channels:[...group.channels,channel.name]} : group})}>{channel || site ? "加入此分组" : "编辑渠道顺序"}</button>
                {!group.legacy_key_id && !channel && !site && <button type="button" className="button small" disabled={!current?.writable || assignedCount(group.id) > 0}
                  onClick={() => begin({type:"confirm",title:"删除路由分组",description:group.name,action:{action:"remove_group",id:group.id}})}>删除分组</button>}
              </div>
            </section>)}
          {section === "keys" && keys.filter(key => matching([key.name,key.prefix,...Object.keys(key.models)].join(" "))).map(key => <section className="routing-row" key={key.id}>
            <div className="routing-row-text">
              <strong>{key.name}</strong><small>{key.prefix} · {key.enabled ? "已启用" : "已停用"}{key.protected && " · 受保护"}</small>
              {Object.entries(key.models).filter(([,group]) => group !== null).map(([model,group]) =>
                <button type="button" className="routing-model" key={model} disabled={!current?.writable}
                  onClick={() => begin({type:"assign",key,model})}>{model} → {byID.get(group!)?.name || "未知分组"}</button>)}
            </div>
            <div className="routing-actions">
              <button type="button" className="button small" disabled={!current?.writable} onClick={() => begin({type:"assign",key})}>分配模型</button>
              <button type="button" className="button small" disabled={!current?.writable || key.protected}
                onClick={() => begin({type:"confirm",title:key.enabled ? "停用调用 Key" : "启用调用 Key",description:key.name,
                  action:{action:"key_status",id:key.id,enabled:!key.enabled}})}>{key.enabled ? "停用" : "启用"}</button>
              <button type="button" className="button small danger" disabled={!current?.writable || key.protected}
                onClick={() => begin({type:"confirm",title:"撤销并删除调用 Key",description:`${key.name}：此操作无法恢复，历史记录和共享分组会保留。`,
                  action:{action:"delete_key",id:key.id}})}>删除</button>
            </div>
          </section>)}
        </div>
        {edit && current && <EditRouting edit={edit} current={current} savedRevision={editRevision} busy={busy} pending={pending}
          feedback={feedback} close={dismissEdit} reconcile={() => void transact()} submit={action => void transact(action)}
          acknowledge={() => {setPending(null);dismissEdit();void query.refetch();}}
          restoreFocus={() => opener.current?.focus()} />}
        {!!secret && !edit && <Dialog.Root open onOpenChange={open => {if (!open) setSecret("");}}>
          <Dialog.Portal>
            <Dialog.Overlay className="dialog-overlay" />
            <Dialog.Content className="guide-dialog compact-dialog">
              <CompactDialogHeader context="只显示一次。现在复制并保存到安全位置。">新的调用 API Key</CompactDialogHeader>
              <div className="compact-dialog-scroll"><label className="dialog-field">API Key<input autoComplete="off" value={secret} readOnly onFocus={event => event.target.select()} /></label></div>
              <div className="compact-dialog-footer"><Dialog.Close className="button small">完成</Dialog.Close></div>
            </Dialog.Content>
          </Dialog.Portal>
        </Dialog.Root>}
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>;
}

function EditRouting({edit,current,savedRevision,busy,pending,feedback,close,reconcile,submit,acknowledge,restoreFocus}:{
  edit:Edit; current:RouteGroups; savedRevision:string; busy:boolean; pending:Pending | null; feedback:string;
  close:()=>void; reconcile:()=>void; submit:(action:Action)=>void; acknowledge:()=>void; restoreFocus:()=>void;
}) {
  const initial = edit.type === "group" ? edit.group : undefined;
  const [name,setName] = useState(initial?.name || "");
  const [model,setModel] = useState(initial?.model || (edit.type === "assign" ? edit.model || "" : ""));
  const [channels,setChannels] = useState(initial?.channels || []);
  const [disabled,setDisabled] = useState(initial?.disabled || []);
  const [candidate,setCandidate] = useState("");
  const [group,setGroup] = useState(edit.type === "assign" ? edit.key.models[model] || "" : "");
  const [upstream,setUpstream] = useState(edit.type === "site" && edit.models.includes(edit.group.model) ? edit.group.model : "");
  const models = [...new Set([...Object.values(current.providers).flat(), ...current.groups.map(item => item.model)])].sort();
  const available = Object.entries(current.providers).filter(([,names]) => names.includes(model)).map(([id]) => id).filter(id => !channels.includes(id)).sort();
  const changed = savedRevision !== current.revision;
  const title = edit.type === "group" ? (initial?.id ? "编辑路由分组" : "创建路由分组") : edit.type === "assign" ? "分配模型和路由分组" : edit.type === "site" ? "站点渠道加入路由分组" : edit.type === "confirm" ? edit.title : "创建调用 API Key";
  const action:Action | undefined = edit.type === "confirm" ? edit.action :
    edit.type === "create" ? (name.trim() ? {action:"create_key",name:name.trim()} : undefined) :
    edit.type === "group" ? (name.trim() && model ? {action:"save_group",id:initial!.id,name:name.trim(),model,channels,disabled} : undefined) :
    edit.type === "site" ? (upstream ? {action:"site_channel", id:edit.group.id, model:edit.group.model, account_id:edit.account, site_group_id:edit.siteGroup, upstream_model:upstream} : undefined) :
    model && (group || edit.key.models[model]) ? {action:"assign",id:edit.key.id,model,group:group || null} : undefined;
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
  if (edit.type === "confirm") fields = <p>{edit.description}</p>;
  if (edit.type === "group" || edit.type === "create") fields = <label className="dialog-field dialog-field-full">
    {edit.type === "group" ? "分组名称" : "Key 名称"}<input autoComplete="off" required maxLength={edit.type === "group" ? 256 : 100} value={name} onChange={event => setName(event.target.value)} />
  </label>;
  if (edit.type === "group" || edit.type === "assign") fields = <>{fields}
    <label className="dialog-field dialog-field-full">对外模型
      <select value={model} disabled={!!initial?.id} onChange={event => {
        setModel(event.target.value);setChannels([]);setDisabled([]);setCandidate("");
        setGroup(edit.type === "assign" ? edit.key.models[event.target.value] || "" : "");
      }}>
        <option value="">选择模型</option>
        {models.map(item => <option key={item} value={item}>{item}</option>)}
      </select>
    </label>
    {edit.type === "assign" && <label className="dialog-field dialog-field-full">路由分组
      <select value={group} disabled={!model} onChange={event => setGroup(event.target.value)}>
        <option value="">不授权此模型</option>
        {current.groups.filter(item => item.model === model).map(item =>
          <option key={item.id} value={item.id}>{item.name}{item.legacy_key_id ? ` · ${current.keys.find(key => key.id === item.legacy_key_id)?.name || "旧路由"}` : ""}</option>)}
      </select>
    </label>}
    {edit.type === "group" && <>
      {initial?.legacy_key_id && <p className="dialog-field-full">保存后改用此分组的固定顺序，不再跟随该模型的旧 Key 路由、权重或嵌套 Key 限流。</p>}
      <p className="dialog-field-full">影响 {current.keys.filter(key => model && initial?.id && key.models[model] === initial.id).length} 个直接调用 Key；健康检查和协议筛选仍由网关执行。</p>
      <label className="dialog-field">可加入的渠道<select value={candidate} onChange={event => setCandidate(event.target.value)}>
        <option value="">选择渠道</option>
        {available.map(item => <option key={item} value={item}>{item}</option>)}
      </select></label>
      <button type="button" className="button small routing-add" disabled={!candidate} onClick={() => {setChannels([...channels,candidate]);setCandidate("");}}>加入末尾</button>
      <ol className="routing-order dialog-field-full">
        {channels.map((item,index) => <li key={item}>
          <span>{index+1}. {item}</span>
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
            <div className="routing-feedback" role={feedback || changed ? "alert" : "status"}>
              {feedback || (changed && !pending ? "在线版本已更新，请关闭并重新打开编辑器。" : "")}
            </div>
          </div>
          <div className="compact-dialog-footer">
            {pending ? <>
              <button className="button small" type="button" disabled={busy} onClick={acknowledge}>停止核对并刷新</button>
              <button className="button small primary" type="button" disabled={busy} onClick={reconcile}>核对原操作</button>
            </> : <button className="button small primary" type="submit" disabled={busy || changed || !action}>确认保存</button>}
          </div>
        </form>
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>;
}
