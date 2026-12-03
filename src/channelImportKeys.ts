import { useEffect, useState } from "react";
import { useQueries, useQueryClient } from "@tanstack/react-query";
import type { QueryClient } from "@tanstack/react-query";
import { ApiError, controlRequest } from "./api";
import { channelReadRecovery } from "./channelReadRecovery";
import { routeGroupsOptions, type RouteGroups } from "./routeGroupData";
import type { KeyInfo } from "./types";

export interface ChannelImportKeys {
  keys: KeyInfo[];
  stale?: boolean;
  refresh_failed?: boolean;
}

export function importKeyLabel(key: KeyInfo) {
  return `${key.name || `Key ${key.position}`} · ${key.prefix}`;
}

// Take the first option once per draft (or source change), including on a
// cold read. If it disappears during refresh, require an explicit replacement
// instead of silently changing the destination of the pending write.
export function useDefaultChannelChoice(
  ids: readonly string[],
  adding: boolean,
  initial?: string,
) {
  const [choice, setChoice] = useState<string | null>(initial || null);
  const first = ids[0];
  useEffect(() => {
    if (adding && choice === null && first) {
      setChoice((current) => current ?? first);
    }
  }, [adding, choice, first]);
  const selected = choice ?? (adding ? first : undefined) ?? "";
  return [adding && !ids.includes(selected) ? "" : selected, setChoice] as const;
}

// Only the authoritative key directory can seed a selector. Route inventories
// omit keys with no routes, so they must never masquerade as a complete list.
function cachedKeys(client: QueryClient, source: string) {
  const directories = client
    .getQueryCache()
    .findAll({ queryKey: ["keys"] })
    .filter((query) => query.state.data && !query.state.isInvalidated)
    .sort((a, b) => b.state.dataUpdatedAt - a.state.dataUpdatedAt);
  for (const query of directories) {
    const data = query.state.data as {
      data?: KeyInfo[];
      unavailable_sources?: string[];
    };
    if (data.unavailable_sources?.length || !Array.isArray(data.data)) continue;
    const keys = data.data.filter(
      (key) => key.source_id === source || key.key_id.startsWith(`${source}::`),
    );
    if (!keys.length) continue;
    return {
      data: {
        keys: keys.map((key) => ({
          ...key,
          key_id: key.key_id.replace(`${source}::`, ""),
        })),
      },
      updatedAt: query.state.dataUpdatedAt,
    };
  }
}

// Shared by the page and both channel editors; React Query deduplicates reads.
// Data stays in the login's QueryClient and is cleared on logout, never on disk.
export function useChannelImportKeys(sources: string[]) {
  const client = useQueryClient();
  const queries = useQueries({
    queries: sources.map((source) => {
      const cached = cachedKeys(client, source);
      return {
        queryKey: ["channel-import-keys", source],
        queryFn: async ({ signal }: { signal: AbortSignal }) => {
          try {
            const data = await controlRequest<ChannelImportKeys>(
              "/v1/sub2api/channel-options?" +
                new URLSearchParams({ source_id: source, keys_only: "true" }),
              // The server bounds a cold directory read to eight seconds. Leave
              // time for transport and report a useful timeout, never DOM text.
              {
                signal: AbortSignal.any([signal, AbortSignal.timeout(15_000)]),
              },
            );
            if (!Array.isArray(data.keys))
              throw new Error("来源返回了无效的 API key 列表。");
            return data;
          } catch (error) {
            if (signal.aborted || error instanceof ApiError) throw error;
            throw new Error("API key 列表暂时无法更新，请稍后重试。", { cause: error });
          }
        },
        initialData: cached?.data,
        initialDataUpdatedAt: cached?.updatedAt,
        staleTime: 30_000,
        refetchInterval: (query: { state: { data?: ChannelImportKeys } }) =>
          query.state.data?.stale && !query.state.data.refresh_failed
            ? 2000
            : 60_000,
        ...channelReadRecovery,
        refetchOnWindowFocus: false,
      };
    }),
  });
  const names = useQueries({
    queries: sources.map((source,index) => ({
      ...routeGroupsOptions(source),
      enabled: !!queries[index].data?.keys.length && !queries[index].isError,
      select: (directory: RouteGroups) =>
        new Map(directory.keys.map(key => [key.id,key.name])),
    })),
  });
  // The import directory still controls membership and selection. The routing
  // directory supplies labels only, keyed by opaque ID within the same source.
  return queries.map((query,index) => {
    if (query.error instanceof ApiError && [401, 403].includes(query.error.status))
      return { ...query,data:undefined };
    const labels = names[index].data;
    return !query.data || !labels?.size ? query : {...query,data:{
      ...query.data,keys:query.data.keys.map(key => ({...key,name:labels.get(key.key_id) || key.name})),
    }};
  });
}
