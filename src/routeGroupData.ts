import { controlRequest } from "./api";
import type { Channel } from "./types";

export type RoutingGroup = {
  id: string; name: string; model: string; channels: string[]; disabled: string[]; legacy_key_id?: string;
  source_key_id?: string;
};
export type CallingKey = {
  id: string; name: string; prefix: string; enabled: boolean; protected: boolean; models: Record<string, string | null>;
  disabled_models?: string[]; managed?: boolean;
  imported_models?: Record<string, RoutingGroup>;
};
export type RouteGroups = {
  revision: string; writable: boolean; groups: RoutingGroup[];
  keys: CallingKey[]; providers: Record<string, string[]>;
  last_operation?: string;
  persistence_pending?: boolean; created?: { id: string; secret: string };
};

// Keep the generated name in the routing directory and write payloads; only
// shorten the exact default-name convention when presenting it to users.
export const isDefaultRouteGroup = (group: RoutingGroup) => group.name === `${group.model}default`;
export const routeGroupDisplayName = (group: RoutingGroup) => isDefaultRouteGroup(group) ? group.model : group.name;
export const routeGroupModelLabel = (group: RoutingGroup) => isDefaultRouteGroup(group) ? group.model : `${group.name} · ${group.model}`;

export function observationGroupLabels(groups: RoutingGroup[], keys: CallingKey[]) {
  const keyNames = new Map(keys.map(key => [key.id, key.name]));
  const consumers = new Map<string, Set<string>>();
  for (const key of keys) for (const id of Object.values(key.models)) if (id) {
    if (!consumers.has(id)) consumers.set(id, new Set());
    consumers.get(id)!.add(key.name);
  }
  const labels = groups.map(group => {
    const base = routeGroupModelLabel(group);
    const origin = keyNames.get(group.source_key_id || group.legacy_key_id || "");
    const users = [...(consumers.get(group.id) ?? [])].sort().join("、");
    return `${base} · ${origin ? `来源 Key：${origin}` : users ? `使用 Key：${users}` : "未绑定 Key"}`;
  });
  const duplicates = new Map<string, string[]>();
  groups.forEach((group, index) => {
    const label = labels[index];
    if (!duplicates.has(label)) duplicates.set(label, []);
    duplicates.get(label)!.push(group.id);
  });
  const numbered = new Map<string, number>();
  for (const ids of duplicates.values()) if (ids.length > 1) ids.sort().forEach((id, i) => numbered.set(id, i + 1));
  return labels.map((label, index) => numbered.has(groups[index].id) ? `${label}（分组 #${numbered.get(groups[index].id)}）` : label);
}

export const routeGroupsPath = (source: string) => `/v1/sources/${encodeURIComponent(source)}/route-groups`;
export const routeGroupsOptions = (source: string) => ({
  queryKey: ["route-groups", source],
  queryFn: async ({signal}: {signal: AbortSignal}) => {
    const result = await controlRequest<RouteGroups>(routeGroupsPath(source), {signal});
    if (!Array.isArray(result?.groups) || !Array.isArray(result?.keys)) throw new Error("此来源未提供路由分组目录。");
    return result;
  },
  retry: false,
  refetchOnWindowFocus: false,
});

export const observationGroupID = (source: string, id: string) => JSON.stringify([source, id]);
export function scopedGroupChannels(rows: Channel[], source: string, group: RoutingGroup) {
  const ranks = new Map(group.channels.map((name, index) => [name, index]));
  const disabled = new Set(group.disabled);
  return rows.filter(row => row.source_id === source && row.model === group.model && ranks.has(row.provider))
    .sort((a,b) => ranks.get(a.provider)! - ranks.get(b.provider)!)
    .map(row => disabled.has(row.provider) ? {...row, eligible:false, reason:"temporarily_disabled"} : row);
}
