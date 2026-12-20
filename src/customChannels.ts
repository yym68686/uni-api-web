import { controlRequest } from "./api";

export const directSource = "__direct__";
export const customChannelsPath = "/v1/channel-management/custom";
export const customChannelsKey = (user: string) =>
  ["custom-channels", user] as const;
export const customChannelProvider = (id: string) => "console-channel-" + id;

export type CustomChannelCheck = {
  status: string;
  verdict?: string;
  message?: string;
  duration_ms: number;
  checked_at: number;
};

export type CustomChannel = {
  id: string;
  name: string;
  models: string[];
  multiplier?: number;
  checks: Record<string, CustomChannelCheck>;
  rules?: Record<string,boolean>;
  revision?: string;
  probe_fingerprint?: string;
  route_groups?: number;
  routes_unknown?: boolean;
};

export const customChannelsOptions = (user: string) => ({
  queryKey: customChannelsKey(user),
  queryFn: ({ signal }: { signal: AbortSignal }) =>
    controlRequest<{ data: CustomChannel[] }>(customChannelsPath, { signal }),
  retry: false,
});
