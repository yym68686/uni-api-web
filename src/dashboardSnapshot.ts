import { useEffect, useMemo } from "react";
import type { UseQueryResult } from "@tanstack/react-query";
import type { Catalog, Channel, Metrics } from "./types";
import { clearOverviewProfitSnapshots } from "./overviewProfitSnapshot";

const prefix = "uni-console-dashboard:v1:";
const ttl = 30 * 60_000;
const maxBytes = 3_000_000;
const key = (user: string) => prefix + JSON.stringify([location.origin, user]);
type Snapshot = { version: 3; user: string; scope: string; at: number; catalog: Catalog; metrics: Metrics };

// Keep the pair together and out of the QueryClient. A snapshot must never
// authenticate a source, enable an edit or count as a successful live read.
function catalogRow(row: Channel) {
  const { source_id, source_name, provider, provider_name, model, upstream_model, engine, engine_mode,
    position, endpoint, stream, eligible, reason, history_configured } = row;
  return { source_id, source_name, provider, provider_name, model, upstream_model, engine, engine_mode,
    position, endpoint, stream, eligible, reason, history_configured };
}
const excluded = new Set(["inflight", "actual_cost_usd", "actual_cost_samples", "actual_cost_source",
  "api_key", "api_keys", "encrypted_key", "password", "key", "token", "curl_token", "authorization",
  "cookie", "access_token", "refresh_token", "secret"]);

export function saveDashboardSnapshot(user: string, scope: string, at: number, catalog: Catalog, metrics: Metrics) {
  if (!user || !scope || !at || catalog.unavailable_sources?.length || metrics.unavailable_sources?.length) return;
  try {
    const { from, to, generated_at, window_minutes, available_endpoints, coverage, dropped,
      collection_started_at, statistics_scope, source_freshness, order, timezone } = metrics;
    const raw = JSON.stringify({
      version: 3, user, scope, at,
      catalog: { data: catalog.data.map(catalogRow) },
      metrics: { from, to, generated_at, window_minutes, available_endpoints, coverage, dropped,
        collection_started_at, statistics_scope, source_freshness, order, timezone,
        data: metrics.data.map(({source_id, provider, model, upstream_model, stats}) =>
          ({source_id, provider, model, upstream_model, stats})) },
    }, (name, value) => excluded.has(name.toLowerCase()) ? undefined : value);
    if (raw.length <= maxBytes && new Blob([raw]).size <= maxBytes) localStorage.setItem(key(user), raw);
  } catch { /* Optional storage never blocks a live read. */ }
}

function validRow(row: Channel) {
  return !!row && typeof row.provider === "string" && typeof row.model === "string" && typeof row.upstream_model === "string";
}
export function readDashboardSnapshot(user: string, scope: string): Snapshot | undefined {
  if (!user || !scope) return;
  try {
    const raw = localStorage.getItem(key(user));
    if (!raw || raw.length > maxBytes) return;
    const saved: Snapshot = JSON.parse(raw);
    if (saved.version !== 3 || saved.user !== user || saved.scope !== scope ||
        !Number.isFinite(saved.at) || saved.at > Date.now() || Date.now() - saved.at > ttl ||
        !Array.isArray(saved.catalog?.data) || !saved.catalog.data.every(validRow) ||
        !Array.isArray(saved.metrics?.data) || !saved.metrics.data.every(row => validRow(row) && row.stats && typeof row.stats === "object") ||
        !Number.isFinite(saved.metrics.from) || !Number.isFinite(saved.metrics.to) ||
        !Array.isArray(saved.metrics.available_endpoints ?? []) || !Array.isArray(saved.metrics.source_freshness ?? [])) return;
    return saved;
  } catch { /* Ignore corrupt, unavailable and pre-v3 caches. */ }
}

export function useDashboardSnapshot(user: string, scope: string, catalog: UseQueryResult<Catalog>, metrics: UseQueryResult<Metrics>) {
  const missing = !catalog.data || !metrics.data;
  const saved = useMemo(() => missing ? readDashboardSnapshot(user, scope) : undefined, [user, scope, missing]);
  const settled = !!scope && catalog.isSuccess && metrics.isSuccess && !catalog.isFetching && !metrics.isFetching;
  const at = Math.min(catalog.dataUpdatedAt, metrics.dataUpdatedAt);
  const directory = catalog.data, history = metrics.data;
  useEffect(() => {
    if (!settled || !directory || !history) return;
    const write = () => saveDashboardSnapshot(user, scope, at, directory, history);
    if (typeof globalThis.requestIdleCallback === "function") {
      const id = globalThis.requestIdleCallback(write, {timeout:600});
      return () => globalThis.cancelIdleCallback(id);
    }
    const id = setTimeout(write, 100);
    return () => clearTimeout(id);
  }, [settled, user, scope, at, directory, history, catalog.dataUpdatedAt, metrics.dataUpdatedAt]);
  return saved && Date.now() - saved.at <= ttl ? saved : undefined;
}

export function clearDashboardSnapshots() {
  clearOverviewProfitSnapshots();
  try {
    for (const name of Object.keys(localStorage)) if (name.startsWith(prefix)) localStorage.removeItem(name);
  } catch {}
}
