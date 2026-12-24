import { useState } from "react";
import type { ComponentProps, SetStateAction } from "react";
import { useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { PriceSettings } from "./PriceSettings";
import { readKeys } from "./requestFilters";
import { routeGroupsOptions } from "./routeGroupData";
import { canonicalPriceModel } from "./modelPrices";

import {
  choiceLabel,
  priceScopeID,
  readKeyPrices,
  readPriceRoutes,
  globalModelPrices,
  modelRows,
} from "./priceScopes";
import type { PriceChoice, PriceDirectory, PriceView } from "./priceScopes";

type Props = ComponentProps<typeof PriceSettings> & {
  directory?: PriceDirectory;
  sources: { id: string; name: string }[];
  sourceError?: boolean;
};
const filteredMap = <T,>(map: Map<string, T>, prefix: string) =>
  new Map(
    [...map].flatMap(([key, v]) => (key.startsWith(prefix) ? [[key.slice(prefix.length), v] as const] : [])),
  );
function updateScope<T>(all: Map<string, T>, prefix: string, update: SetStateAction<Map<string, T>>) {
  const next = typeof update === "function" ? update(filteredMap(all, prefix)) : update;
  const result = new Map(all);
  for (const key of all.keys()) if (key.startsWith(prefix)) result.delete(key);
  for (const [key, v] of next) result.set(prefix + key, v);
  return result;
}

export function PriceWorkspace({ directory, sources, sourceError, ...props }: Props) {
  const { connection, prices } = props;
  const client = useQueryClient();
  const [selected, setSelected] = useState<PriceChoice>();
  const [filter, setFilter] = useState("");
  const [showAll, setShowAll] = useState(false);
  const active = !!directory?.key_pricing;
  const routes = useQueries({
    queries: sources.map((src) => ({ ...routeGroupsOptions(src.id), enabled: active, staleTime: 30000 })),
  });
  const keys = useQuery({
    queryKey: ["price-keys", connection.session],
    queryFn: ({ signal }) => readKeys({ ...connection, sourceId: undefined }, signal),
    enabled: active && (!connection.account || routes.some((q) => q.isError)),
    retry: false,
  });
  const byId = new Map<string, PriceChoice>();
  const put = (source_id: string, key_id: string, name: string, prefix: string, historical = false) => {
    const id = priceScopeID({ source_id, key_id });
    byId.set(id, {
      source_id,
      key_id,
      id,
      name,
      prefix,
      historical,
      source: sources.find((s) => s.id === source_id)?.name || source_id,
    });
  };
  for (const k of keys.data?.data ?? []) {
    const source = k.source_id || directory?.default_source || "primary";
    const id = k.key_id.startsWith(source + "::") ? k.key_id.slice(source.length + 2) : k.key_id;
    put(source, id, k.name || "Key " + k.position, k.prefix);
  }
  sources.forEach((source, i) => {
    for (const k of routes[i].data?.keys ?? [])
      put(source.id, k.id, k.name + (k.enabled ? "" : " · 已停用"), k.prefix);
  });
  for (const scope of directory?.price_scopes ?? []) {
    const id = priceScopeID(scope);
    if (!byId.has(id)) put(scope.source_id, scope.key_id, "历史 Key", scope.key_id.slice(0, 12) + "…", true);
    byId.get(id)!.count = scope.count;
  }
  const choices = [...byId.values()];
  const current = selected && (byId.get(selected.id) ?? selected);
  const scopeID = current?.id || "global";
  const queryKey = ["key-prices", connection.session, scopeID];
  const scoped = useQuery({
    queryKey,
    enabled: active && !!current,
    queryFn: ({ signal }) => readKeyPrices(connection, current!, signal),
    retry: false,
    refetchOnWindowFocus: false,
  });
  const catalog = useQuery({
    queryKey: ["price-models", connection.session, scopeID],
    enabled: active && !!current && !current.historical,
    retry: false,
    refetchOnWindowFocus: false,
    queryFn: ({ signal }) => readPriceRoutes(connection, current!, signal),
  });
  if (!active && !selected) return <PriceSettings {...props} />;
  const prefix = scopeID + "\0";
  const drafts = props.drafts && filteredMap(props.drafts, prefix);
  const view = scoped.data && modelRows(scoped.data, catalog.data, [...(drafts?.keys() ?? [])]);
  const aliases = new Map<string, string[]>(Object.entries(view?.aliases ?? {}));
  // Older analytics replicas only understand upstream-wide writes.
  if (!view?.requested)
    for (const row of catalog.data ?? []) {
      const billed = (row.upstream_model || "").trim() || row.model;
      let model = canonicalPriceModel(billed);
      if (
        model.startsWith("google/gemini-") &&
        !scoped.data?.data.some((p) => p.model === model && p.source !== "fact-discovered")
      ) {
        const base = canonicalPriceModel(model.slice(7));
        if (scoped.data?.data.some((p) => p.model === base && p.verified)) model = base;
      }
      aliases.set(model, [...new Set([...(aliases.get(model) ?? []), row.model])]);
    }
  const refresh = () => {
    void scoped.refetch();
    void client.invalidateQueries({ queryKey: ["metrics"] });
  };
  const receive = (view: PriceView) => {
    void client.cancelQueries({ queryKey });
    client.setQueryData<PriceView>(queryKey, (old) => ({
      ...view,
      aliases: old?.aliases || view.aliases,
      upstreams: old?.upstreams || view.upstreams,
      data: [
        ...view.data,
        ...(old?.data.filter(
          (p) => p.source === "fact-discovered" && !view.data.some((n) => n.model === p.model),
        ) ?? []),
      ],
    }));
    void client.invalidateQueries({ queryKey: ["prices"] });
    refresh();
  };
  const select = (item?: PriceChoice) => {
    setSelected(item);
    setShowAll(false);
  };
  const matches = choices.filter((item) =>
    choiceLabel(item).toLowerCase().includes(filter.trim().toLowerCase()),
  );
  const unavailable =
    sourceError || keys.isError || (!active && !!current) || !!(current && !byId.has(current.id));
  const global = directory?.exact_model_pricing ? globalModelPrices(prices) : prices;
  const activePrices = current ? (view?.data ?? []) : global;
  const loading = current
    ? active && (scoped.isPending || catalog.isLoading) && !scoped.isError
    : props.loading;
  const issue =
    props.error ||
    (current && (!active || scoped.isError || !byId.has(current.id)) ? "当前 Key 价格未核实" : undefined);
  return (
    <div className="price-workspace">
      <aside className="price-key-list" aria-label="价格分组">
        <input
          className="price-key-search"
          type="search"
          aria-label="搜索调用 Key"
          placeholder="搜索来源或 Key"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        />
        <select
          className="price-key-select"
          aria-label="选择价格分组"
          value={scopeID}
          onChange={(e) => select(byId.get(e.target.value))}
        >
          <option value="global">全局默认</option>
          {current && !matches.some((item) => item.id === current.id) && (
            <option value={current.id}>{choiceLabel(current)}</option>
          )}
          {matches.map((item) => (
            <option key={item.id} value={item.id}>
              {choiceLabel(item)}
            </option>
          ))}
        </select>
        <div className="price-key-scroll">
          <button className="price-key-item" aria-pressed={!current} onClick={() => select()}>
            <strong>全局默认</strong>
            <small>所有来源共用</small>
          </button>
          {[...new Set(matches.map((c) => c.source_id))].map((id) => (
            <section key={id}>
              <h3>{matches.find((c) => c.source_id === id)?.source}</h3>
              {matches
                .filter((c) => c.source_id === id)
                .map((c) => (
                  <button
                    className="price-key-item"
                    key={c.id}
                    aria-pressed={c.id === current?.id}
                    onClick={() => select(c)}
                  >
                    <strong>{c.name || "调用 Key"}</strong>
                    <small>
                      {c.prefix} · {c.count ?? 0} 项独立设置
                    </small>
                  </button>
                ))}
            </section>
          ))}
          {!matches.length && (
            <small>
              {routes.some((r) => r.isLoading) || keys.isLoading ? "读取调用 Key…" : "没有匹配的调用 Key"}
            </small>
          )}
        </div>
        <small className="price-directory-status" role="status">
          {unavailable
            ? "部分 Key 目录不可用，请刷新"
            : catalog.isError
              ? "路由未读取，仅列历史和已有价格"
              : ""}
        </small>
      </aside>
      <PriceSettings
        {...props}
        key={scopeID}
        prices={activePrices}
        loading={loading}
        error={issue}
        drafts={drafts}
        onDraftChange={
          props.onDraftChange && ((update) => props.onDraftChange!((old) => updateScope(old, prefix, update)))
        }
        pendingModels={
          props.pendingModels &&
          new Set(
            [...props.pendingModels].filter((k) => k.startsWith(prefix)).map((k) => k.slice(prefix.length)),
          )
        }
        onPendingChange={
          props.onPendingChange &&
          ((update) =>
            props.onPendingChange!((old) => {
              const map = new Map([...old].map((k) => [k, true]));
              return new Set(
                updateScope(
                  map,
                  prefix,
                  (prev) =>
                    new Map(
                      [...(typeof update === "function" ? update(new Set(prev.keys())) : update)].map((k) => [
                        k,
                        true,
                      ]),
                    ),
                ).keys(),
              );
            }))
        }
        context={{
          selected: current,
          choices,
          global,
          exact: current ? !!view?.requested : !!directory?.exact_model_pricing,
          view,
          aliases,
          showAll,
          setShowAll,
          onReceipt: receive,
          refresh,
        }}
      />
    </div>
  );
}
