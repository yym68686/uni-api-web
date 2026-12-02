import { useState } from "react";
import { Layers, RefreshCw, Server } from "./icons";
import { RouteGroupSettings, RoutingReadError } from "./RouteGroupSettings";
import type { ConsoleSourcesQuery } from "./consoleSources";

export function RouteGroupManagement({catalog, sourceID, onSource, onSettings}: {
  catalog: ConsoleSourcesQuery;
  sourceID: string;
  onSource: (sourceID: string) => void;
  onSettings: () => void;
}) {
  const sources = catalog.data?.data || [];
  const active = sourceID ? sources.find(item => item.id === sourceID) : sources[0];
  const [readError, setReadError] = useState<string | null>(null);
  return <div className="routing-management">
    <header className="routing-page-heading">
      <div>
        <h2><Layers aria-hidden="true" />分组管理</h2>
        <p>按来源管理每个模型的渠道顺序。多个调用 Key 可以共享同一个分组。</p>
      </div>
      <label className="routing-source-select">
        <Server aria-hidden="true" /><span>来源</span>
        <select value={active?.id ?? ""} disabled={!sources.length} onChange={event => onSource(event.target.value)}>
          {!active && <option value="">{catalog.isPending ? "正在读取来源…" : sources.length ? "请选择来源" : "没有可选的来源"}</option>}
          {sources.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
        </select>
      </label>
    </header>
    {active ? <RouteGroupSettings key={active.id} page source={active.id} sourceName={active.name} /> :
      <section className="routing-page-unavailable">
        {catalog.isPending ? <p role="status">正在读取来源…</p> :
          catalog.isError ? <>
            <button type="button" className="routing-text-button" onClick={() => setReadError(catalog.error?.message || "来源目录读取失败。")}>来源读取失败 · 查看详情</button>
            <button type="button" className="button small" disabled={catalog.isFetching} onClick={() => void catalog.refetch()}>
              <RefreshCw className={catalog.isFetching ? "spin" : undefined} />刷新来源</button>
          </> : sources.length ? <p>此来源不在当前账号的目录中，请从上方选择其他来源。</p> :
            <><p>还没有配置来源。</p><button type="button" className="button small" onClick={onSettings}>前往来源设置</button></>}
      </section>}
    {readError !== null && <RoutingReadError title="来源读取失败" message={readError} close={() => setReadError(null)} />}
  </div>;
}
