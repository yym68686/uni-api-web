import { useQueries, useQuery } from "@tanstack/react-query";
import { controlRequest } from "./api";
import { channelReadRecovery } from "./channelReadRecovery";
import { channelMembers } from "./channelManagement";
import type { ManagedChannel } from "./channelManagement";
import type { ModelRouteOrders } from "./ModelPositions";
export interface ChannelRoute {
  engine_origin?: "legacy_default" | "user_override" | "unknown";
  engine?: string;
  engine_mode?: string;
  provider: string;
  origin_provider?: string;
  model: string;
  upstream_model?: string;
  upstream_protocol?: string;
  api_key_id: string;
  key_prefix: string;
  key_position: number;
  position: number;
}
export interface Routes {
  data: ChannelRoute[];
  unavailable_keys: string[];
  revision?: string;
  route_orders?: Record<string, ModelRouteOrders> | null;
  route_orders_unavailable?: boolean;
  snapshot_consistent?: boolean;
  manageable?: boolean;
  batch_revisions?: boolean;
  atomic_batch?: boolean;
  optimize_batch?: boolean;
  request_capabilities?: Record<string, Partial<Record<"tool" | "persistent" | "compaction", boolean>>>;
  optimize_extended?: boolean;
  optimize_protocol_moves?: boolean;
  legacy_engine_migration?: boolean;
  checked_at?: number;
}
export const routeOptions = (source: string) => ({
  queryKey: ["channel-routes", source],
  queryFn: ({ signal }: { signal: AbortSignal }) =>
    controlRequest<Routes>(
      `/v1/sources/${encodeURIComponent(source)}/channel-routes`,
      { signal },
    ),
  staleTime: 15000,
  ...channelReadRecovery,
  refetchInterval: 60000,
});
export const useChannelRoutes = (source: string) =>
  useQuery(routeOptions(source));
export const useAllChannelRoutes = (sources: string[]) =>
  useQueries({ queries: sources.map(routeOptions) });
export function providerRoutes(routes: ChannelRoute[], providers: string[]) {
  return routes.filter(
    (r) =>
      providers.includes(r.provider) ||
      (!!r.origin_provider && providers.includes(r.origin_provider)),
  );
}
export function routeKeyCount(routes: ChannelRoute[]) {
  return new Set(routes.map((r) => r.api_key_id)).size;
}
export function managedRouteCount(
  item: ManagedChannel,
  sources: string[],
  queries: { data?: Routes; isError?: boolean }[],
) {
  let count = 0,
    loaded = false,
    partial = false;
  for (const member of channelMembers(item)) {
    const query = queries[sources.indexOf(member.source_id)];
    if (!query?.data) {
      partial = true;
      continue;
    }
    loaded = true;
    count += routeKeyCount(providerRoutes(query.data.data, [member.provider]));
    partial ||= !!query.isError || !!query.data.unavailable_keys?.length;
  }
  return loaded ? { count, partial } : null;
}
