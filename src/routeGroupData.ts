import { controlRequest } from "./api";
import type { Channel } from "./types";

export type RoutingGroup = {
  id: string; name: string; model: string; channels: string[]; disabled: string[]; legacy_key_id?: string;
  source_key_id?: string;
  require_access_programs?: boolean;
  token_verification?: {enabled: boolean; key_configured: boolean};
};
export type CallingKey = {
  id: string; name: string; prefix: string; enabled: boolean; protected: boolean; models: Record<string, string | null>;
  disabled_models?: string[]; managed?: boolean;
  imported_models?: Record<string, RoutingGroup>;
};
export type RouteGroups = {
  revision: string; writable: boolean; groups: RoutingGroup[];
  keys: CallingKey[]; providers: Record<string, string[]>;
  cross_model_groups?: boolean;
  last_operation?: string;
  persistence_pending?: boolean; created?: { id: string; secret: string };
};

// Keep the generated name in the routing directory and write payloads; only
// shorten the exact default-name convention when presenting it to users.
export const isDefaultRouteGroup = (group: RoutingGroup) => group.name === `${group.model}default`;
export const routeGroupDisplayName = (group: RoutingGroup) => isDefaultRouteGroup(group) ? group.model : group.name;
export const routeGroupModelLabel = (group: RoutingGroup) => isDefaultRouteGroup(group) ? group.model : `${group.name} · ${group.model}`;

export function observationGroupLabels(sections: {source: string; groups: RoutingGroup[]; keys: CallingKey[]}[]) {
  const entries = sections.filter(({groups}) => groups.length > 0).map(({source,groups,keys}) => {
    const byID = new Map(keys.map(key => [key.id, key]));
    const consumers = new Map<string, Set<CallingKey>>();
    for (const key of keys) for (const id of Object.values(key.models)) if (id) {
      if (!consumers.has(id)) consumers.set(id, new Set());
      consumers.get(id)!.add(key);
    }
    return {source, options:groups.map(group => {
      const origin = byID.get(group.source_key_id || group.legacy_key_id || "");
      return {group, keys:origin ? [origin] : [...(consumers.get(group.id) ?? [])]};
    })};
  });
  const commonKey = entries.length === 1 ? entries[0].options[0].keys[0] : undefined;
  const hideKeyNames = !!commonKey && entries[0].options.every(({keys}) => keys.length === 1 && keys[0].id === commonKey.id);
  const labels = new Map<string, string>();
  for (const {source,options} of entries) {
    const byLabel = new Map<string, string[]>();
    for (const {group,keys} of options) {
      const base = routeGroupModelLabel(group);
      const keyLabel = hideKeyNames ? "" : [...new Set(keys.map(key => key.name).filter(Boolean))].sort().join("、");
      const label = keyLabel ? `${base} · ${keyLabel}` : base;
      if (!byLabel.has(label)) byLabel.set(label, []);
      byLabel.get(label)!.push(group.id);
    }
    for (const [label,ids] of byLabel) ids.sort().forEach((id, i) => {
      labels.set(observationGroupID(source,id), ids.length > 1 ? `${label}（分组 #${i + 1}）` : label);
    });
  }
  return labels;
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
// The saved scope is untrusted URL or preference data. Resolve it only
// against the sources already returned for this account.
export function observationGroupSource(scope: string) {
  if (!scope) return "";
  try {
    const fields: unknown = JSON.parse(scope);
    return Array.isArray(fields) && fields.length === 2 && typeof fields[0] === "string" && typeof fields[1] === "string"
      ? fields[0] as string : "";
  } catch {
    return "";
  }
}

export function scopedGroupChannels(rows: Channel[], source: string, group: RoutingGroup) {
  const ranks = new Map(group.channels.map((name, index) => [name, index]));
  const disabled = new Set(group.disabled);
  return rows.filter(row => row.source_id === source && row.model === group.model && ranks.has(row.provider))
    .sort((a,b) => ranks.get(a.provider)! - ranks.get(b.provider)!)
    .map(row => disabled.has(row.provider) ? {...row, eligible:false, reason:"temporarily_disabled"} : row);
}

// Keep Key/model pairs together. A different Key can use the same public
// name for another group, including one with the very same providers.
export function groupBindings(keys:CallingKey[],group:RoutingGroup) {
  return keys.flatMap(key => Object.entries(key.models)
    .filter(([,id]) => id === group.id)
    .map(([model]) => [key.id,model] as const));
}

export function groupCatalogRows(rows:Channel[], models:string[], target:string) {
  const allowed = new Set(models);
  const seen = new Set<string>();
  return rows.flatMap(row => {
    if (!allowed.has(row.model) || seen.has(row.provider)) return [];
    seen.add(row.provider);
    return [{...row,model:target}];
  });
}
