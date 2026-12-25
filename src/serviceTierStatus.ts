export const serviceTiers = ["fast", "ultrafast"] as const;
export type ServiceTier = typeof serviceTiers[number];
export const capabilityChecks = [...serviceTiers, "persistent"] as const;
export type ChannelCapabilityCheck = typeof capabilityChecks[number];
export const persistentModel = "gpt-6.3-astra";
export const serviceTierName = { fast: "Fast", ultrafast: "Ultrafast", persistent: "持续模式" } as const;
export const isCapabilityCheck = (value: string): value is ChannelCapabilityCheck =>
  isServiceTier(value) || value === "persistent";
export const acceleratedOnlyLabel = "仅对 Ultrafast/Fast 请求开启";
export const isServiceTier = (value: string): value is ServiceTier => value === "fast" || value === "ultrafast";
export const serviceTierBatchLimit = 30;
export const serviceTierFilterLabels = {
  supported: "已验证支持",
  not_honored: "未命中",
  unsupported: "明确不支持",
  unknown: "未确认",
} as const;
export interface ServiceTierResult {
  status: keyof typeof serviceTierFilterLabels | "inconclusive" | "not_applicable";
  observed?: string;
  checked_at: number;
  binding?: string;
  verified_binding?: string;
  verified_at?: number;
}
export const validTierTime = (at?: number, now = Math.floor(Date.now() / 1000)) =>
  !!at && Number.isSafeInteger(at) && at > 0 && at <= now;
export function serviceTierVerified(result?: ServiceTierResult | null, kind?: string) {
  if (!result?.binding || result.binding !== result.verified_binding) return false;
  if (kind === "persistent") {
    const at = result.verified_at;
    return (result.status === "supported" || result.status === "inconclusive") &&
      !!at && at > 0 && at <= Math.floor(Date.now() / 1000);
  }
  return (result.status === "supported" || result.status === "not_honored" || result.status === "inconclusive") && validTierTime(result.verified_at);
}
