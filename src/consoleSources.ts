import { useQuery } from "@tanstack/react-query";
import { controlRequest } from "./api";
import { channelReadRecovery } from "./channelReadRecovery";
import type { ConsoleSource } from "./SourceSettings";

export function useConsoleSources(session: string, enabled = true, watchStatus = false, recoverReads = false) {
  return useQuery({
    queryKey: ["sources", session],
    queryFn: ({ signal }) =>
      controlRequest<{ data: ConsoleSource[] }>("/v1/sources", {
        signal: AbortSignal.any([signal, AbortSignal.timeout(10_000)]),
      }),
    enabled,
    staleTime: 30_000,
    ...(recoverReads ? channelReadRecovery : { retry: false }),
    refetchOnWindowFocus: false,
    refetchInterval: watchStatus ? 30_000 : false,
    refetchIntervalInBackground: false,
  });
}

export type ConsoleSourcesQuery = ReturnType<typeof useConsoleSources>;
