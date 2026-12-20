import { useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { importKeyLabel, useChannelImportKeys, useDefaultChannelChoice } from "./channelImportKeys";
import { useRouteKeyRequestStats } from "./keyRequestStats";
import { ChannelImportKeyFeedback } from "./ChannelImportKeyFeedback";
import * as Dialog from "@radix-ui/react-dialog";
import { Ellipsis, Plus, X } from "./icons";
import { controlRequest } from "./api";
import { channelReadRecovery } from "./channelReadRecovery";
import { Spinner } from "./ui";
import { LoadingIndicator } from "./LoadingIndicator";
import type { ConfiguredChannelAddDraft, SubmitChannelAdd } from "./channelAdd";
import { ChannelBatchApply } from "./ChannelBatchApply";
import type { BatchPart, BatchDraft, BatchScope } from "./channelBatch";
import {
  ChannelBindingActions,
  RemoveConfiguredBinding,
} from "./ChannelBindingActions";
import type { ConfiguredCheck, ManagedChannel } from "./channelManagement";
import { channelMembers,configuredModelChecks,configuredToolUseResult,useConfiguredChecks,useChannelManagement } from "./channelManagement";
import { ChannelModelSelection, splitChannelModels, modelIsAvailable, unavailableModelChanges, retainedOnlyModels } from "./ChannelModelSelection";
import { importModelLabel, modelIsDefaultSelected, probeHasWarning } from "./sub2apiResults";
import { SUB_MODELS } from "./sub2apiModels";
import {useSubGroupAccounts} from "./sub2apiAccounts";
import {boundGroups} from "./sub2apiImports";
import {toolUseFailed,modelToolUse,toolUseLabels} from "./toolUse";
import { configuredQualityResult } from "./channelManagement";
import { ModelQualityWarning } from "./ModelQualityWarning";
import { ModelPriceWarning } from "./Sub2apiPricing";
import { ConfiguredModelProtocols } from "./ConfiguredModelProtocols";
import { ChannelModelAccessTable } from "./ChannelModelAccessTable";
import type { CatalogModel } from "./ChannelModelCatalog";
import { channelProtocols, configuredChannelProtocols } from "./channelProtocol";
import {
  managedRouteCount,
  providerRoutes,
  useAllChannelRoutes,
  useChannelRoutes,
} from "./channelRouteData";
import { ModelAliases, aliasMappings } from "./ModelAliases";
import type { ModelAlias } from "./ModelAliases";
import type { KeyInfo, ModelPrice } from "./types";
import type { ChannelRoute } from "./channelRouteData";
import { directSource, type CustomChannel } from "./customChannels";
import { RouteGroupSettings } from "./RouteGroupSettings";
import {
  ModelPositions,
  selectedModelPositions,
  modelPositionLimit,
  positionChannels,
  providerModelPositions,
  type ModelRouteOrders,
} from "./ModelPositions";

type AccessRead = {
  error: Error | null;
  isFetching: boolean;
  refetch: (options: { cancelRefetch: boolean }) => Promise<unknown>;
};

export function ChannelRoutes({
  sourceId,
  sourceName,
  providers,
  onEditModels,
  sourcePicker,
  initialKey = "",
}: {
  sourceId: string;
  sourceName?: string;
  providers: string[];
  onEditModels: (rows: ChannelRoute[]) => void;
  sourcePicker?: ReactNode;
  initialKey?: string;
}) {
  const query = useChannelRoutes(sourceId);
  const rows = providerRoutes(query.data?.data || [], providers);
  const keys = [...new Set(rows.map((row) => row.api_key_id))];
  const keyRequestStats = useRouteKeyRequestStats(sourceId, keys.length > 0);
  const [chosenKey, setChosenKey] = useState(initialKey);
  const selectedKey = keys.includes(chosenKey) ? chosenKey : keys[0];
  return (
    <>
      {query.isPending && (
        <LoadingIndicator size={query.data ? "compact" : "panel"} label="读取路由位置" />
      )}
      {(query.error || !!query.data?.unavailable_keys?.length) && (
        <div className="error-banner" role="alert">
          {query.error?.message ||
            "部分 API key 路由暂不可用，当前列表不完整。"}
          <button
            className="button small"
            onClick={() => void query.refetch()}
            disabled={query.isFetching}
          >
            重新读取路由
          </button>
        </div>
      )}
      <div className="route-destination-grid route-browse-selectors">
        {sourcePicker}
        <label className="sub-import-field">
          API key
          <select
            aria-label="查看 API key"
            title="近 24 小时全部模型的最终请求成功率；每个请求经过重试后的最终结果只计一次。"
            value={selectedKey || ""}
            disabled={!keys.length}
            onChange={(e) => setChosenKey(e.target.value)}
          >
            {!keys.length && <option value="">暂无已接入的 API key</option>}
            {keys.map((key) => {
              const row = rows.find((r) => r.api_key_id === key)!;
              return (
                <option key={key} value={key}>
                  Key {row.key_position} · {row.key_prefix}
                  {" · 近 24 小时 · "}{keyRequestStats.label({ key_id: key, source_id: sourceId })}
                </option>
              );
            })}
          </select>
        </label>
      </div>
      {rows.length > 0 && (
        <section className="sub-installed route-selected-binding">
          {keys
            .filter((key) => key === selectedKey)
            .map((key) => {
              const models = rows.filter((row) => row.api_key_id === key);
              const first = models[0];
              return (
                <article key={key}>
                  <div className="route-binding-heading">
                    <div>
                      <strong>
                        {sourceName && `${sourceName} · `}Key{" "}
                        {first.key_position}
                      </strong>
                      <small>{models.length} 个模型</small>
                    </div>
                    <div className="route-key-actions">
                      {[...new Set(models.map((r) => r.provider))].map(
                        (provider) => {
                          const providerRows = models.filter(
                            (r) => r.provider === provider,
                          );
                          const target = {
                            source_id: sourceId,
                            source_name: sourceName,
                            provider,
                            name: provider,
                            model: providerRows[0].model,
                          };
                          return (
                            <ChannelBindingActions
                              key={provider}
                              target={target}
                              editLabel={
                                new Set(models.map((r) => r.provider)).size ===
                                1
                                  ? `编辑 Key ${first.key_position}`
                                  : `编辑 Key ${first.key_position} 的模型 ${provider}`
                              }
                              onEdit={() => onEditModels(providerRows)}
                              remove={
                                <RemoveConfiguredBinding
                                  target={target}
                                  keyId={key}
                                  keyPosition={first.key_position}
                                />
                              }
                            />
                          );
                        },
                      )}
                    </div>
                  </div>
                  <RouteModelTable rows={models}
                    orders={query.data?.route_orders == null ? undefined : query.data.route_orders[key] ?? {}}
                    orderUnavailable={query.isError || query.data?.route_orders_unavailable ||
                      (query.data?.route_orders != null && query.data.snapshot_consistent === false)} />
                </article>
              );
            })}
        </section>
      )}
      {query.isSuccess &&
        !query.data.unavailable_keys?.length &&
        !rows.length && <p className="muted">尚未配置到任何 API key。</p>}
    </>
  );
}

export function RouteModelTable({
  rows,
  showChannel = false,
  orders,
  orderPending,
  orderUnavailable,
}: {
  rows: {
    provider: string;
    model: string;
    upstream_model?: string;
    upstream_protocol?: string;
    position?: number;
    channel?: string;
  }[];
  showChannel?: boolean;
  orders?: ModelRouteOrders;
  orderPending?: boolean;
  orderUnavailable?: boolean;
}) {
  function positionLabel(row: typeof rows[number]) {
    if (orderUnavailable) return "无法核对";
    if (orderPending) return "正在核对";
    if (orders) {
      const rank = Object.hasOwn(orders, row.model) ? orders[row.model].indexOf(row.provider) + 1 : 0;
      return rank ? `第 ${rank} 位` : "未接入当前分组";
    }
    return row.position ? `第 ${row.position} 位` : "默认顺序";
  }
  const showProtocol = rows.some(row => row.upstream_protocol);
  return (
    <div className="route-model-table">
      <table aria-label="当前模型路由">
        <thead>
          <tr>
            {showChannel && <th>渠道</th>}
            <th>原来的名字</th>
            <th>重命名后的名字</th>
            <th>路由位置</th>
            {showProtocol && <th>上游端点</th>}
          </tr>
        </thead>
        <tbody>
          {rows.map((row, i) => (
            <tr key={`${row.model}:${i}`}>
              {showChannel && <td>{row.channel}</td>}
              <td>{row.upstream_model || row.model}</td>
              <td>{row.model}</td>
              <td><span className="route-model-position">{positionLabel(row)}</span></td>
              {showProtocol && <td>{configuredChannelProtocols.find(option => option.protocol === row.upstream_protocol)?.endpoint || "渠道默认"}</td>}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function ConfiguredChannelDialog({
  item: group,
  custom,
  close,
  initialEdit,
  initialSourceId,
  nested = false,
  batchScope,
  prices,
  initialAdd,
  submitAdd,
  catalog,
}: {
  item: ManagedChannel;
  custom?: CustomChannel;
  close: () => void;
  initialEdit?: ChannelRoute[];
  initialSourceId?: string;
  nested?: boolean;
  batchScope?: BatchScope;
  prices?: ModelPrice[];
  initialAdd?: ConfiguredChannelAddDraft;
  submitAdd?: SubmitChannelAdd<ConfiguredChannelAddDraft>;
  catalog?: { models: CatalogModel[]; ownerKey?: string; actions: ReactNode; extra: ReactNode; feedback: ReactNode; pending: boolean; read: AccessRead };
}) {
  const client = useQueryClient();
  const members = channelMembers(group);
  const toolChecks = useConfiguredChecks(true, !!catalog);
  const inventory = useChannelManagement();
  const sourceId = initialAdd?.source || initialSourceId;
  const [memberId, setMemberId] = useState(members.some(m => m.source_id === sourceId) ? sourceId! : members[0].source_id);
  const member = members.find((m) => m.source_id === memberId) || members[0];
  // A site binding carries identity only and may have an empty model list.
  // Hydrate from the already-loaded live inventory instead of treating it as
  // the channel definition or allowing it to hide the saved routes.
  const item = custom ? member : inventory.data?.data.find(m=>m.source_id===member.source_id&&m.provider===member.provider) || member;
  const accounts = useSubGroupAccounts(boundGroups(item), true, !!catalog);
  const sources = members.map((m) => m.source_id);
  const keyDirectories = useChannelImportKeys(sources);
  const keyDirectory = keyDirectories[sources.indexOf(item.source_id)];
  const routes = useAllChannelRoutes(sources);
  const counts = managedRouteCount(group, sources, routes);
  const [adding, setAdding] = useState(!!initialAdd);
  const [addingToGroup, setAddingToGroup] = useState(false);
  const modeChosen = useRef(!!initialAdd);
  useEffect(() => {
    if (!catalog && !modeChosen.current && counts && !counts.partial) {
      setAdding(counts.count === 0);
      modeChosen.current = true;
    }
  }, [counts, catalog]);
  const [editingProvider, setEditingProvider] = useState(initialAdd?.editingProvider || "");
  const toolDefaultsPending=toolChecks.isPending || accounts.isPending;
  const toolDefaultsError=toolChecks.isError || accounts.isError;
  const initializedEdit = useRef(initialAdd?.editingProvider ? `${initialAdd.source}:${initialAdd.key}:${initialAdd.editingProvider}` : "");
  const [selectedOverride, setSelected] = useState<string[]|null>(initialAdd?.models || null);
  const [aliases, setAliases] = useState<ModelAlias[]>(initialAdd?.aliases || []);
  const evidence=custom?{...item,source_id:directSource}:item;
  const modelOptions = [
    ...new Set([...item.models, ...(selectedOverride||[]), ...aliases.map(a=>a.upstream),
      ...(catalog ? catalog.models.map(m => m.model) : custom? []:SUB_MODELS),
      ...providerRoutes(routes[sources.indexOf(item.source_id)]?.data?.data||[],[item.provider]).flatMap(r=>[r.model,r.upstream_model||r.model]),
      ...(catalog ? [] : (toolChecks.data?.data||[]).filter(c=>c.source_id===evidence.source_id&&c.provider===item.provider&&(c.kind==="model"||c.kind==="availability")).map(c=>c.model))]),
  ];
  // Legacy single-probe results are still valid until a credential change.
  const results=[...(toolChecks.data?.data||[])];
  if(custom)for(const [model,check] of Object.entries(custom.checks||{})){
    results.push({model,source_id:directSource,provider:item.provider,fingerprint:item.probe_fingerprint||"",kind:"availability",state:"done",message:check.message||"",
      result:{model,checked_at:check.checked_at,availability:{status:check.status,duration_ms:check.duration_ms}}} as ConfiguredCheck);
  }
  const allChecks=configuredModelChecks(evidence,accounts.data?.data||[],results,modelOptions);
  const toolTarget={tool_use:configuredToolUseResult(evidence,accounts.data?.data||[],toolChecks.data?.data||[],modelOptions)};
  const quality=configuredQualityResult(evidence,accounts.data?.data||[],toolChecks.data?.data||[]);
  const checkByModel = new Map(allChecks.map(check => [check.model, check]));
  const canSelectModel=(model:string)=>!toolDefaultsPending&&!toolDefaultsError&&modelIsAvailable(checkByModel.get(model));
  const selected=selectedOverride ?? (catalog ? [] : item.models.filter(model=>canSelectModel(model)&&modelIsDefaultSelected(checkByModel.get(model))&&!toolUseFailed(toolTarget,model)));
  const mapping = aliasMappings(aliases, selected);
  const [key, setKey] = useDefaultChannelChoice(
    keyDirectory?.data?.keys.filter(k => !catalog?.ownerKey || k.key_id === catalog.ownerKey).map((key) => key.key_id) ?? [],
    adding && !editingProvider,
    initialAdd?.key || catalog?.ownerKey,
  );
  const [position, setPosition] = useState(initialAdd?.position ?? 1);
  const [perModel, setPerModel] = useState(initialAdd?.perModel ?? false);
  const [modelPositions, setModelPositions] = useState<Record<string, number>>(
    initialAdd?.modelPositions || {},
  );
  const activePositions = perModel ? modelPositions : {};
  const [protocolChoices, setProtocolChoices] = useState<Record<string, string>>(initialAdd?.protocols || {});
  const [draftRevision, setDraftRevision] = useState(initialAdd?.editingProvider ? initialAdd.revision : undefined);
  const [detecting, setDetecting] = useState(false);
  const [probing, setProbing] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(initialAdd?.error || "");
  const [success, setSuccess] = useState("");
  function beginEdit(member: ManagedChannel, rows: ChannelRoute[]) {
    modeChosen.current = true;
    setMemberId(member.source_id);
    initializedEdit.current = "";
    setEditingProvider(rows[0].provider);
    setAdding(true);
    setKey(rows[0].api_key_id);
    setPosition(1);
    setPerModel(true);
    setProtocolChoices({});
    setDraftRevision(undefined);
    setModelPositions(
      Object.fromEntries(rows.map((r) => [r.model, r.position])),
    );
    const {originals,aliases:renamed}=splitChannelModels(rows,member);
    setSelected(originals);
    setAliases(renamed);
    setError("");
    setSuccess("");
    void client.invalidateQueries({
      queryKey: ["configured-import-options", member.source_id],
    });
  }
  useEffect(() => {
    if (initialEdit?.length) beginEdit(item, initialEdit);
    // A supplied edit is the initial state of this dialog, never replayed on refetch.
  }, []);
  const itemRoutes = routes[sources.indexOf(item.source_id)]?.data;
  useEffect(() => {
    if (!catalog || modeChosen.current || !itemRoutes || itemRoutes.snapshot_consistent === false ||
      (catalog.ownerKey ? itemRoutes.unavailable_keys?.includes(catalog.ownerKey) : itemRoutes.unavailable_keys?.length)) return;
    const relevant = providerRoutes(itemRoutes.data, [item.provider]).filter(r => !catalog.ownerKey || r.api_key_id === catalog.ownerKey);
    const first = [...relevant].sort((a,b) => a.key_position - b.key_position)[0];
    if (first) beginEdit(item, relevant.filter(r => r.api_key_id === first.api_key_id && r.provider === first.provider));
    else {
      modeChosen.current = true;
      setPerModel(true);
      setAdding(true);
    }
  }, [catalog, item, itemRoutes]);
  const options = useQuery({
    queryKey: ["configured-import-options", item.source_id, key],
    queryFn: async ({ signal }) => {
      const result = await controlRequest<{
        revision: string;
        model_upstream_protocols?: boolean;
        route_orders?: ModelRouteOrders;
        keys: KeyInfo[];
        channels: {
          provider: string;
          model: string;
          upstream_model?: string;
          upstream_protocol?: string;
          upstream_protocol_options?: string[];
        }[];
      }>(
        "/v1/sub2api/channel-options?" +
          new URLSearchParams({ source_id: item.source_id, api_key_id: key }),
        { signal },
      );
      if (!Array.isArray(result.channels) || !Array.isArray(result.keys) || !result.revision)
        throw Error("API key 路由响应不完整，请重新读取配置");
      return result;
    },
    enabled: adding && !!key,
    ...channelReadRecovery,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  const savedModels=Object.fromEntries((options.data?.channels||[]).filter(r=>!!editingProvider&&r.provider===editingProvider).map(r=>[r.model,r.upstream_model||item.model_mappings?.[r.model]||r.model]));
  const desiredModels=Object.fromEntries([...selected.map(m=>[m,item.model_mappings?.[m]||m]),...Object.entries(mapping.mappings).map(([name,m])=>[name,item.model_mappings?.[m]||m])]);
  const savedProtocols = Object.fromEntries((options.data?.channels || []).filter(row => row.provider === (editingProvider || item.provider) && row.upstream_protocol).map(row => [row.upstream_model || row.model, row.upstream_protocol!]));
  const protocolProvider = editingProvider || item.provider;
  const supportedProtocols = options.data?.channels.find(row => row.provider === protocolProvider)?.upstream_protocol_options
    ?? item.upstream_protocol_options ?? (["gpt", "codex", "claude", "gemini", "openrouter"].includes(item.engine) ? channelProtocols.map(option => option.protocol) : []);
  const protocolModels = [...new Map([...selected, ...Object.values(mapping.mappings)].map(model => {
    const upstream = item.model_mappings?.[model] || model;
    const modelRow = options.data?.channels.find(row => row.provider === protocolProvider && (row.upstream_model || row.model) === upstream);
    const existing = editingProvider ? modelRow : undefined;
    const supported = (modelRow?.upstream_protocol_options ?? supportedProtocols).filter(protocol => protocol !== "gemini" || upstream.split("/").every(part => /^[a-zA-Z0-9._-]+$/.test(part) && part !== "." && part !== ".."));
    return [upstream, { upstream, provider: existing ? editingProvider : item.provider, model: existing?.model || model, supported }] as const;
  })).values()];
  const servingUpstreams = new Set(Object.values(savedModels));
  const suggestedProtocols = Object.fromEntries(protocolModels.flatMap(({upstream,supported}) => {
    if (servingUpstreams.has(upstream) || savedProtocols[upstream]) return [];
    const protocol = allChecks.find(check => (item.model_mappings?.[check.model] || check.model) === upstream && modelIsAvailable(check))?.result?.availability?.suggested_upstream_protocol;
    return protocol && supported.includes(protocol) ? [[upstream, protocol]] : [];
  }));
  const invalidProtocol = !!options.data?.model_upstream_protocols && protocolModels.some(({upstream,supported}) => !!protocolChoices[upstream] && !supported.includes(protocolChoices[upstream]));
  const staleDraft = !!draftRevision && !!options.data && draftRevision !== options.data.revision;
  const invalidModels=unavailableModelChanges(desiredModels,savedModels,upstream=>allChecks.some(c=>(item.model_mappings?.[c.model]||c.model)===upstream&&canSelectModel(c.model)));
  const routePending = !!catalog && (!adding || !key || !options.data || options.isFetching || !!options.error || (!!editingProvider && initializedEdit.current !== `${item.source_id}:${key}:${editingProvider}`));
  const positionRows = positionChannels(options.data?.channels || [], options.data?.route_orders);
  const currentPositions = providerModelPositions(positionRows, editingProvider);
  useEffect(() => {
    if (
      !editingProvider ||
      inventory.isPending ||
      !options.data ||
      options.isFetching ||
      options.isError ||
      initializedEdit.current === `${item.source_id}:${key}:${editingProvider}`
    )
      return;
    const {originals,aliases:renamed}=splitChannelModels(options.data.channels.filter(r=>r.provider===editingProvider),item);
    if (!originals.length && !renamed.length) {
      setError("此 API key 的渠道已变化，请重新打开编辑。");
      return;
    }
    setSelected(originals);
    setAliases(renamed);
    setModelPositions(currentPositions);
    const revision = options.data.revision;
    if (catalog) setDraftRevision(previous => previous ?? revision);
    initializedEdit.current = `${item.source_id}:${key}:${editingProvider}`;
  }, [editingProvider, options.data, options.isFetching, options.isError, item, key, inventory.isPending, catalog]);
  const positions = mapping.models.length
    ? Math.min(
        ...mapping.models.map(model => modelPositionLimit(model, positionRows, editingProvider)),
      )
    : 1;
  const canSaveModels = !catalog || Object.keys(protocolChoices).length > 0 ||
    Object.keys(savedModels).length !== Object.keys(desiredModels).length ||
    Object.entries(desiredModels).some(([name, up]) => savedModels[name] !== up) ||
    Object.keys(savedModels).some(name => currentPositions[name] != null && (activePositions[name] ?? Math.min(position, positions)) !== currentPositions[name]);
  function batchDraft(part:BatchPart):BatchDraft {
    const resolve=(m:string)=>item.model_mappings?.[m]||m;
    const originals=Object.fromEntries(selected.map(m=>[m,resolve(m)]));
    const renamed=Object.fromEntries(Object.entries(mapping.mappings).map(([name,m])=>[name,resolve(m)]));
    const desired={...originals,...renamed};
    return {part,name:group.name,scope:batchScope||{kind:"configured",source:item.source_id,provider:item.provider},originals,aliases:renamed,models:desired,retainedOnly:retainedOnlyModels(desired,savedModels,up=>allChecks.some(c=>resolve(c.model)===up&&canSelectModel(c.model))),positions:selectedModelPositions(mapping.models,activePositions,Math.min(position,positions)),anchor:{source:item.source_id,key,provider:editingProvider,revision:options.data?.revision||""}};
  }
  function batchButton(part:BatchPart,section?:string) {
    if(!editingProvider || custom)return undefined;
    return <ChannelBatchApply section={section} draft={()=>batchDraft(part)}
      disabled={busy||detecting||staleDraft||Object.keys(protocolChoices).length>0||invalidModels.length>0||toolDefaultsPending||toolDefaultsError||inventory.isPending||options.isFetching||options.isError||!options.data||!key||(part!=="models"&&!!mapping.error)||((part==="all"||part==="positions")&&!mapping.models.length)}
      onApplied={()=>{if (catalog || initialEdit) close(); else { setSuccess("批量操作结果已更新，请核对各来源接入状态。"); setAdding(false); }}}/>;
  }
  const saveDisabled = !!(
      busy ||
      routePending || !canSaveModels ||
      detecting ||
      inventory.isPending ||
      toolDefaultsPending || toolDefaultsError ||
      mapping.error || invalidModels.length>0 || invalidProtocol || staleDraft ||
      !key ||
      options.isFetching || options.isError ||
      !keyDirectory?.data?.keys.some(k => k.key_id === key) ||
      !options.data?.keys.some(k => k.key_id === key) ||
      !mapping.models.length ||
      mapping.models.some(m => (activePositions[m] ?? Math.min(position, positions)) > modelPositionLimit(m, positionRows, editingProvider)) ||
      !options.data
    );
  async function save() {
    if (saveDisabled || !options.data) return;
    const protocols = options.data.model_upstream_protocols ? Object.fromEntries(protocolModels.filter(({upstream}) => Object.hasOwn(protocolChoices, upstream) || Object.hasOwn(suggestedProtocols, upstream)).map(({upstream}) => [upstream, protocolChoices[upstream] ?? suggestedProtocols[upstream]])) : {};
    const body = JSON.stringify({
      source_id: item.source_id,
      provider: item.provider,
      ...(custom ? {custom_id:custom.id, custom_revision:custom.revision}:{}),
      ...(editingProvider ? { edit_provider: editingProvider } : {}),
      api_key_id: key,
      revision: options.data.revision,
      models: selected,
      model_mappings: mapping.mappings,
      position: Math.min(position, positions),
      positions: selectedModelPositions(mapping.models, activePositions, Math.min(position, positions)),
      ...(Object.keys(protocols).length ? { protocols } : {}),
    });
    const refresh = () => {
      void Promise.all(
        [
          "channel-management",
          "channel-routes",
          "catalog",
          "control-catalog",
          "sub2api-imports",
          "channel-controls",
          "route-groups",
          "configured-import-options",
        ].map((name) => client.invalidateQueries({ queryKey: [name] })),
      );
    };
    if (submitAdd) {
      if (!submitAdd({
        id: JSON.stringify(["configured", item.source_id, item.provider, key]),
        ...(editingProvider ? { action: "save" as const } : {}),
        label: `${item.source_name} / ${item.name}`,
        path: "/v1/channel-management",
        body,
        draft: { source: item.source_id, key, models: selected, aliases, position, perModel, modelPositions, protocols, editingProvider, revision: options.data.revision },
        refresh,
      })) setError("此渠道已有请求在处理，请等待回执。");
      return;
    }
    setBusy(true);
    setError("");
    setSuccess("");
    try {
      const result = await controlRequest<{ message: string }>(
        "/v1/channel-management",
        { method: "POST", signal: AbortSignal.timeout(60000), body },
      );
      setSuccess(result.message);
      setAdding(false);
      close();
      refresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : "添加失败");
      // Keep the failed revision until the user explicitly reloads, so retrying
      // cannot silently overwrite a concurrent configuration change.
    } finally {
      setBusy(false);
    }
  }
  async function probeModel(model: string) {
    if (probing) return;
    setProbing(model);
    setError("");
    try {
      await controlRequest("/v1/channel-management/checks", { method: "POST",
        body: JSON.stringify({ kind: "availability", manual: true, targets: [{ source_id: evidence.source_id, provider: item.provider, models: [model] }] }),
      });
      await toolChecks.refetch();
    } catch (error) {
      setError(error instanceof Error ? error.message : "模型检测启动失败");
    } finally { setProbing(""); }
  }
  function renderModelAccess(protocol: (upstream: string) => ReactNode, toolbar: ReactNode, feedback: ReactNode) {
    type Entry = { name: string; original?: string; aliasIndex?: number };
    const namesByUpstream = new Map<string, Entry[]>();
    const upstreamOf = (model: string) => item.model_mappings?.[model] || model;
    const append = (up: string, entry: Entry) => {
      const entries = namesByUpstream.get(up) || [];
      entries.push(entry);
      namesByUpstream.set(up, entries);
    };
    for (const model of selected) append(upstreamOf(model), { name: model, original: model });
    aliases.forEach((alias, aliasIndex) => append(upstreamOf(alias.upstream), { name: alias.public, aliasIndex }));
    const savedNamesByUpstream = new Map<string, string[]>();
    // The saved-route snapshot is available before the Key's editable options.
    // Neither source reads from the open editor's checked state.
    const savedEntries = options.data ? Object.entries(savedModels) : (itemRoutes?.data || [])
      .filter(route => !!key && !!editingProvider && route.api_key_id === key && route.provider === editingProvider)
      .map(route => [route.model, route.upstream_model || upstreamOf(route.model)] as const);
    for (const [name, upstream] of savedEntries) {
      const names = savedNamesByUpstream.get(upstream);
      if (names) names.push(name);
      else savedNamesByUpstream.set(upstream, [name]);
    }
    const upstreams = [...new Set([...(catalog?.models.map(m => m.model) || []), ...modelOptions.map(upstreamOf), ...namesByUpstream.keys(), ...savedNamesByUpstream.keys()])].sort();
    const controlDisabled = busy || detecting || inventory.isPending || routePending;
    return <ChannelModelAccessTable disabled={busy || detecting} routePending={routePending || inventory.isPending} protocol={protocol}
      loading={!!catalog?.pending || !itemRoutes && !routes[sources.indexOf(item.source_id)]?.isError}
      toolbar={toolbar} feedback={feedback}
      rows={upstreams.map(upstream => {
        const check = checkByModel.get(upstream);
        const status = check ? importModelLabel(check) : "未检测";
        const availability = check?.result?.availability;
        const reason = check?.state === "error" ? check.message?.trim()
          : availability?.message?.trim() || check?.message?.trim();
        const http = check?.state !== "error" && availability?.http_status && availability.http_status >= 400
          ? `HTTP ${availability.http_status}` : "";
        const failureReason = status === "检测失败"
          ? (http && !reason?.includes(http) ? [http, reason].filter(Boolean).join(" · ") : reason) || "本次检测没有记录详细原因。"
          : undefined;
        return { upstream, names: (namesByUpstream.get(upstream) || []).map(m => m.name),
          savedNames: savedNamesByUpstream.get(upstream) || [],
          canEnable: canSelectModel(upstream) || servingUpstreams.has(upstream),
          canRename: canSelectModel(upstream),
          checking: check?.state === "running" || check?.state === "queued" || probing === upstream,
          status, failureReason, tone: canSelectModel(upstream) ? "success" : status === "未检测" || status === "排队中" || status === "检测中" ? "idle" : "error",
          diagnostics: <><ModelQualityWarning model={upstream} result={quality} />
            <ModelPriceWarning check={check} prices={prices} /></> };
      })}
      onToggle={({upstream}, checked) => {
        if (checked) {
          const prior = Object.entries(savedModels).filter(([,up]) => up === upstream);
          if (prior.length) {
            const restore = splitChannelModels(prior.map(([model, up]) => ({ model, upstream_model: up })), item);
            setSelected([...selected, ...restore.originals]);
            setAliases([...aliases, ...restore.aliases]);
          } else {
            setSelected([...selected, upstream]);
          }
        } else {
          setSelected(selected.filter(model => upstreamOf(model) !== upstream));
          setAliases(aliases.filter(alias => upstreamOf(alias.upstream) !== upstream));
        }
      }}
      onRename={(up, index, name) => {
        const entry = namesByUpstream.get(up)?.[index];
        if (!entry) return;
        if (entry.original !== undefined) {
          setSelected(selected.filter(model => upstreamOf(model) !== up));
          const originals = namesByUpstream.get(up)!.flatMap(e =>
            e.original === undefined ? [] : [{ upstream: e.original, public: e === entry ? name : e.name }]);
          setAliases([...originals, ...aliases]);
        } else {
          setAliases(aliases.map((alias,i) => i === entry.aliasIndex ? { ...alias, public: name } : alias));
        }
        const prior = activePositions[entry.name.trim()];
        if (prior != null) setModelPositions(old => ({ ...old, [name.trim()]: Math.min(prior, modelPositionLimit(name.trim(), positionRows, editingProvider)) }));
      }}
      onAlias={upstream => setAliases([...aliases, { upstream, public: "" }])}
      onRemoveAlias={(up, index) => {
        const entry = namesByUpstream.get(up)?.[index];
        if (!entry) return;
        if (entry.original !== undefined) setSelected(selected.filter(model => model !== entry.original));
        else setAliases(aliases.filter((_,i) => i !== entry.aliasIndex));
      }}
      onProbe={model => void probeModel(model)}
      position={name => {
        if (!name.trim()) return "—";
        const limit = modelPositionLimit(name.trim(), positionRows, editingProvider);
        return <select aria-label={`${name} 路由位置`} disabled={controlDisabled || !perModel}
          value={activePositions[name.trim()] ?? Math.min(position, positions)}
          onChange={event => setModelPositions(old => ({...old, [name.trim()]: Number(event.target.value)}))}>
          {Array.from({ length: limit }, (_,i) => <option key={i} value={i+1}>第 {i+1} 位</option>)}
        </select>;
      }}
    />;
  }
  if (catalog) {
    const directoryKeys = keyDirectory?.data?.keys.filter(k => !catalog.ownerKey || k.key_id === catalog.ownerKey) || [];
    const routeQuery = routes[sources.indexOf(item.source_id)];
    const selectedKey = directoryKeys.find(k => k.key_id === key);
    const snapshotUnavailable = itemRoutes?.snapshot_consistent === false ||
      (catalog.ownerKey ? itemRoutes?.unavailable_keys?.includes(catalog.ownerKey) : !!itemRoutes?.unavailable_keys?.length);
    const loading = !adding && routeQuery?.isPending || !!key && options.isFetching || keyDirectory?.isPending || toolDefaultsPending;
    const controlsBusy = busy || detecting || !adding;
    const readIssues: { label: string; read: AccessRead }[] = [];
    function readIssue(label: string, read?: AccessRead, incomplete?: boolean) {
      if (read && (read.error || incomplete)) readIssues.push({ label, read });
    }
    readIssue("模型目录", catalog.read);
    readIssue("API key 列表", keyDirectory, keyDirectory?.data?.refresh_failed);
    readIssue("路由列表", routeQuery, snapshotUnavailable);
    readIssue("接入配置", options);
    readIssue("模型检测记录", toolChecks);
    readIssue("站点检测记录", accounts);
    function changeKey(id: string) {
      const existing = providerRoutes(itemRoutes?.data || [], [item.provider]).filter(r => r.api_key_id === id);
      const provider = existing.find(r => r.origin_provider)?.provider || existing[0]?.provider;
      if (provider) beginEdit(item, existing.filter(r => r.provider === provider));
      else {
        setKey(id);
        setEditingProvider("");
        setDraftRevision(undefined);
        setSelected([]);
        setAliases([]);
        setPosition(1);
        setPerModel(true);
        setModelPositions({});
        setProtocolChoices({});
        setError("");
      }
    }
    const toolbar = <div className="channel-model-toolbar">
      <div className="channel-model-target" aria-busy={!!loading}>
        <label><span>API key</span>
          <select aria-label="添加到 API key" value={selectedKey ? key : ""} disabled={controlsBusy || !directoryKeys.length || (!!selectedKey && directoryKeys.length === 1) || snapshotUnavailable}
            onChange={e => changeKey(e.target.value)}>
            {!selectedKey && <option value="" disabled>{loading ? "—" : directoryKeys.length ? "选择 API key" : "暂无 API key"}</option>}
            {directoryKeys.map(k => <option key={k.key_id} value={k.key_id}>{importKeyLabel(k)}</option>)}
          </select>
        </label>
        <label><span>路由位置</span>
          <select aria-label="渠道添加位置" value={perModel ? "per-model" : Math.min(position, positions)} disabled={controlsBusy || routePending}
            onChange={e => {
              const next = e.target.value;
              if (next === "per-model") {
                setPerModel(true);
              } else {
                setPosition(Number(next));
                setPerModel(false);
                setModelPositions({});
              }
            }}>
            <option value="per-model">逐模型</option>
            {Array.from({length: positions}, (_, i) => <option key={i} value={i+1}>统一第 {i+1} 位</option>)}
          </select>
        </label>
        <span className="channel-model-progress">{loading && <LoadingIndicator size="inline" label="读取接入配置" />}</span>
      </div>
      <div className="channel-catalog-actions">{catalog.actions}</div>
      {catalog.extra}
    </div>;
    const feedback = <>
      {catalog.feedback}
      {readIssues.length > 0 && <div role="alert" className="channel-model-error">
        <span title={readIssues.length > 1 ? readIssues.flatMap(({label, read}) => read.error ? [`${label}：${read.error.message}`] : []).join("\n") : undefined}>{readIssues.length === 1 ? readIssues[0].read.error?.message || `${readIssues[0].label}未完整读取。`
          : `暂时无法读取：${readIssues.map(issue => issue.label).join("、")}。`}</span>
        <button type="button" className="button small" disabled={busy || readIssues.every(issue => issue.read.isFetching)}
          onClick={() => {
            for (const { read } of readIssues)
              if (!read.isFetching) void read.refetch({ cancelRefetch: false });
          }}>重试读取</button>
      </div>}
      {(error || staleDraft) && <div role="alert" className="channel-model-error">
        {staleDraft ? "配置已变化，请重新读取。" : error}
        <button type="button" className="button small" disabled={busy || detecting || options.isFetching} onClick={() => {
          initializedEdit.current = "";
          setError("");
          if (staleDraft) { setDraftRevision(undefined); setProtocolChoices({}); }
          if (key) void options.refetch({ cancelRefetch: false });
          void routeQuery?.refetch({ cancelRefetch: false });
          void keyDirectory?.refetch({ cancelRefetch: false });
        }}>重新读取接入</button>
      </div>}
      {(mapping.error || (!toolDefaultsError && invalidModels.length > 0) || invalidProtocol) && <div role="alert" className="channel-model-error">
        {mapping.error || (!toolDefaultsError && invalidModels.length ? `未通过检测：${invalidModels.join("、")}` : "请选择有效的上游端点。")}
      </div>}
    </>;
    return <section className="channel-model-route-workspace" aria-label="当前 Key 的接入配置">
      <ConfiguredModelProtocols source={item.source_id} revision={options.data?.revision || ""}
        scope={JSON.stringify([item.source_id, key, editingProvider, options.data?.revision])}
        models={options.data?.model_upstream_protocols ? protocolModels : []}
        saved={savedProtocols} choices={protocolChoices} suggested={suggestedProtocols}
        onChange={(model, protocol) => setProtocolChoices(old => ({ ...old, [model]: protocol }))}
        disabled={controlsBusy || routePending} onDetecting={setDetecting}
        render={protocol => renderModelAccess(protocol, toolbar, feedback)} />
      <footer className="settings-footer channel-model-footer">
        {editingProvider && selectedKey && <details className="channel-model-more">
          <summary className="settings-icon-button" aria-label="更多接入操作" title="更多接入操作"><Ellipsis size={19} /></summary>
          <div>
            {batchButton("all")}
            <RemoveConfiguredBinding target={{ source_id: item.source_id, source_name: item.source_name, provider: editingProvider, name: item.name, model: item.models[0] || "" }}
              keyId={key} keyPosition={selectedKey.position} disabled={controlsBusy || routePending} onRemoved={close} />
            <ChannelBatchApply remove draft={() => batchDraft("delete")} disabled={controlsBusy || routePending || !counts?.count || counts.partial} onApplied={close} />
          </div>
        </details>}
        <button type="button" className="button primary" disabled={saveDisabled} onClick={() => void save()}>
          {busy && <Spinner small />}应用接入变更
        </button>
      </footer>
    </section>;
  }
  const content = <>
          <header className="route-dialog-header">
            <Dialog.Title>添加到渠道</Dialog.Title>
            <Dialog.Description>
              {group.name} · {group.source_name}
            </Dialog.Description>
            <Dialog.Close
              className="icon-button detail-close"
              aria-label="关闭添加渠道"
              disabled={busy}
            >
              <X size={18} />
            </Dialog.Close>
          </header>
          <nav className="route-mode-tabs" aria-label="渠道接入视图">
            <button type="button" disabled={busy || !item.models.length} onClick={() => setAddingToGroup(true)}>
              加入路由分组
            </button>
            <button
              type="button"
              aria-pressed={!adding}
              disabled={busy}
              onClick={() => {
                modeChosen.current = true;
                setAdding(false);
                setError("");
              }}
            >
              已接入
              {counts
                ? ` · ${counts.partial ? "至少 " : ""}${counts.count} 个 Key`
                : ""}
            </button>
            <button
              type="button"
              aria-pressed={adding}
              disabled={busy}
              onClick={() => {
                if (adding) return;
                modeChosen.current = true;
                setAdding(true);
                setEditingProvider("");
                setMemberId(members[0].source_id);
                setPerModel(false);
                setModelPositions({});
                setProtocolChoices({});
                setDraftRevision(undefined);
                setSelected(null);
                setAliases([]);
                setKey(null);
                setPosition(1);
                setError("");
                setSuccess("");
              }}
            >
              <Plus size={14} />
              {editingProvider && adding ? "编辑接入" : "新增接入"}
            </button>
          </nav>
          <div className="route-dialog-body">
            {!adding && (
              <section
                className="configured-source"
                aria-label={`${item.source_name} 接入情况`}
              >
                <div className="route-section-heading">
                  <h3>
                    {counts
                      ? `已添加到 ${counts.partial ? "至少 " : ""}${counts.count} 个 API key`
                      : "已保存接入"}
                  </h3>
                  {!custom && <ChannelBatchApply remove draft={()=>batchDraft("delete")} disabled={busy||!counts?.count||counts.partial}
                    onApplied={()=>{setSuccess("批量删除结果已更新，请核对各来源接入状态。");if(initialEdit)close();}}/>}
                </div>
                <ChannelRoutes
                  key={item.source_id}
                  sourceId={item.source_id}
                  sourceName={item.source_name}
                  providers={[item.provider]}
                  initialKey={key}
                  onEditModels={(rows) => beginEdit(item, rows)}
                  sourcePicker={
                    <label className="sub-import-field">
                      uni-api 来源
                      <select
                        aria-label="查看 uni-api 来源"
                        value={item.source_id}
                        onChange={(e) => setMemberId(e.target.value)}
                      >
                        {members.map((m) => (
                          <option key={m.source_id} value={m.source_id}>
                            {m.source_name}
                          </option>
                        ))}
                      </select>
                    </label>
                  }
                />
              </section>
            )}
            {success && (
              <p role="status" className="sub-import-success">
                {success}
              </p>
            )}
            {(error || options.error || staleDraft) && (
              <p role="alert" className="negative">
                {staleDraft ? "配置已变化。请重新读取当前配置，再核对并应用更改。" : error || options.error?.message}
                <button
                  className="button small"
                  disabled={busy || options.isFetching || inventory.isPending}
                  onClick={() => {
                    initializedEdit.current = "";
                    setError("");
                    if (staleDraft) {
                      setDraftRevision(undefined);
                      setProtocolChoices({});
                    }
                    void options.refetch();
                    void keyDirectory?.refetch();
                  }}
                >
                  重新读取配置
                </button>
              </p>
            )}
            {adding && <ChannelImportKeyFeedback directory={keyDirectory} />}
            {adding && (
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  void save();
                }}
              >
                <h3>
                  {editingProvider
                    ? "编辑此 API key 的模型"
                    : "添加模型到 API key"}
                </h3>
                {toolDefaultsPending && <LoadingIndicator size="compact" label="读取各模型检测结果" />}
                {toolDefaultsError && <div className="error-banner" role="alert">模型检测记录读取失败。<button type="button" className="button small" onClick={()=>{void toolChecks.refetch();void accounts.refetch();}}>重试</button></div>}
                <div className="route-destination-grid">
                  <label className="sub-import-field">
                    uni-api 来源
                    <select
                      aria-label="添加到 uni-api 来源"
                      value={item.source_id}
                      disabled={busy || !!editingProvider}
                      onChange={(e) => {
                        const next = members.find(
                          (m) => m.source_id === e.target.value,
                        )!;
                        setMemberId(next.source_id);
                        setSelected(null);
                        setAliases([]);
                        setKey(null);
                        setPosition(1);
                        setPerModel(false);
                        setModelPositions({});
                        setProtocolChoices({});
                        setError("");
                      }}
                    >
                      {members.map((m) => (
                        <option key={m.source_id} value={m.source_id}>
                          {m.source_name}
                        </option>
                      ))}
                    </select>
                  </label>
                  <label className="sub-import-field">
                    API key
                    <select
                      aria-label="添加到 API key"
                      value={key}
                      disabled={busy || !keyDirectory?.data?.keys.length}
                      onChange={(e) => {
                        if (editingProvider) {
                          const candidates = providerRoutes(
                            routes[sources.indexOf(item.source_id)]?.data
                              ?.data || [],
                            [item.provider],
                          ).filter((r) => r.api_key_id === e.target.value);
                          const provider =
                            candidates.find((r) => r.origin_provider)
                              ?.provider || candidates[0]?.provider;
                          if (provider)
                            beginEdit(
                              item,
                              candidates.filter((r) => r.provider === provider),
                            );
                        } else {
                          setKey(e.target.value);
                          setPosition(1);
                          setPerModel(false);
                          setModelPositions({});
                          setProtocolChoices({});
                        }
                      }}
                    >
                      {!editingProvider && (
                        <option value="" disabled>{keyDirectory?.data ? keyDirectory.data.keys.length ? "选择 API key" : "暂无 API key" : keyDirectory?.isError ? "API key 加载失败" : "正在读取 API key…"}</option>
                      )}
                      {keyDirectory?.data?.keys
                        .filter(
                          (k) =>
                            !editingProvider ||
                            providerRoutes(
                              routes[sources.indexOf(item.source_id)]?.data
                                ?.data || [],
                              [item.provider],
                            ).some((r) => r.api_key_id === k.key_id),
                        )
                        .map((k) => (
                          <option key={k.key_id} value={k.key_id}>
                            {importKeyLabel(k)}
                          </option>
                        ))}
                    </select>
                  </label>
                  <label className="sub-import-field">
                    调整位置
                    <select
                      aria-label="渠道添加位置"
                      value={
                        perModel ? "per-model" : Math.min(position, positions)
                      }
                      onChange={(e) => {
                        if (e.target.value === "per-model") {
                          setPerModel(true);
                        } else {
                          setPosition(Number(e.target.value));
                          setPerModel(false);
                          setModelPositions({});
                        }
                      }}
                      disabled={busy || !options.data || options.isFetching || options.isError || !key}
                    >
                      <option value="per-model">逐模型微调</option>
                      {Array.from({ length: positions }, (_, i) => (
                        <option key={i} value={i + 1}>
                          第 {i + 1} 位
                        </option>
                      ))}
                    </select>
                  </label>
                </div>
                {!!key && options.isFetching && <LoadingIndicator size="compact" label="读取所选 API key 的路由位置" />}
                {mapping.models.length > 0 && <ModelPositions
                  actions={batchButton("positions","路由位置")}
                  models={mapping.models}
                  channels={positionRows}
                  provider={editingProvider}
                  positions={activePositions}
                  defaultPosition={Math.min(position, positions)}
                  onChange={setModelPositions}
                  disabled={busy || options.isFetching || options.isError || !options.data || !key || !perModel}
                  uniform={!perModel}
                />}
                {protocolModels.length > 0 && options.data?.model_upstream_protocols &&
                  <ConfiguredModelProtocols key={JSON.stringify([item.source_id, key, editingProvider, options.data.revision])}
                    source={item.source_id} revision={options.data.revision} models={protocolModels}
                    saved={savedProtocols} choices={protocolChoices} suggested={suggestedProtocols}
                    onChange={(model, protocol) => setProtocolChoices(old => ({ ...old, [model]: protocol }))}
                    disabled={busy || options.isFetching || options.isError} onDetecting={setDetecting} />}
                {protocolModels.length > 0 && options.data?.model_upstream_protocols === false &&
                  <p className="muted">该来源的 uni-api 尚不支持按模型设置上游端点，现有端点不变。</p>}
                {editingProvider && Object.keys(protocolChoices).length > 0 &&
                  <p className="muted">端点设置只应用于当前 Key。请先保存，再执行跨渠道批量调整。</p>}
                {<ChannelModelSelection
                  models={modelOptions}
                  canSelect={canSelectModel}
                  selected={selected} onChange={setSelected} editing={!!editingProvider}
                  disabled={busy || options.isFetching || inventory.isPending || toolDefaultsPending || toolDefaultsError}
                  actions={batchButton("models","模型勾选")}
                  status={model=>{
                    const check=allChecks.find(c=>c.model===model);
                    const warning=probeHasWarning(check?.result?.availability);
                    return <>
                      <ModelQualityWarning model={model} result={quality} />
                      <ModelPriceWarning check={check} prices={prices} />
                      {(!canSelectModel(model)||warning)&&<small className={warning?"completion-warning":undefined}>{importModelLabel(check||{model,state:"idle",message:"",result:null})}</small>}
                      {toolUseFailed(toolTarget,model)&&<small className="negative">Tool use · {toolUseLabels[modelToolUse(toolTarget,model)!.status]}</small>}
                    </>;
                  }}
                />}
                {<ModelAliases
                  actions={batchButton("aliases","模型重命名")}
                  models={modelOptions}
                  canSelect={canSelectModel}
                  aliases={aliases}
                  onChange={setAliases}
                  disabled={busy || options.isFetching}
                />}
                {!!invalidModels.length && <p role="alert" className="negative">新增模型须检测可用：{invalidModels.join("、")}</p>}
                {mapping.error && (
                  <p role="alert" className="negative">
                    {mapping.error}
                  </p>
                )}
                <div className="sub-import-actions">
                  {batchButton("all")}
                  <button
                    type="button"
                    className="button"
                    disabled={busy}
                    onClick={() => (initialEdit ? close() : setAdding(false))}
                  >
                    取消
                  </button>
                  <button
                    className="button primary"
                    disabled={saveDisabled}
                  >
                    {busy ? <Spinner small /> : <Plus size={14} />}
                    {editingProvider ? "保存更改" : "添加到渠道"}
                  </button>
                </div>
              </form>
            )}
          </div>
  </>;
  return (
    <Dialog.Root open onOpenChange={open => { if (!open && !busy) close(); }}>
      <Dialog.Portal>
        <Dialog.Overlay className={`dialog-overlay${initialEdit || nested ? " route-edit-overlay" : ""}`} />
        <Dialog.Content
          className={`guide-dialog sub-import-dialog route-workspace${initialEdit || nested ? " route-edit-dialog" : ""}`}
          onEscapeKeyDown={e => { if (busy) e.preventDefault(); }}
          onPointerDownOutside={e => { if (busy) e.preventDefault(); }}
        >
          {content}
          {addingToGroup && <RouteGroupSettings source={item.source_id} sourceName={item.source_name}
            channel={{name:item.provider,models:item.models,customId:custom?.id,displayName:custom?.name}} close={() => setAddingToGroup(false)} />}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
