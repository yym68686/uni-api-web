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
