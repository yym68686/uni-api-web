export interface Connection {
  base: string;
  key: string;
  session: string;
  sourceId?: string;
  account?: boolean;
}
export interface KeyInfo {
  source_id?: string;
  source_name?: string;
  key_id: string;
  prefix: string;
  position: number;
  name?: string;
  is_current?: boolean;
}
export interface Distribution {
  sample_count: number;
  mean_ms: number | null;
  last_ms: number | null;
  last_observed_at?: number;
  p50_ms: number | null;
  p95_ms: number | null;
}
export interface StreamGapStats {
  samples: number;
  transport_30: number;
  transport_60: number;
  transport_120: number;
  output_30: number;
  output_60: number;
  output_120: number;
  transport_120_success: number;
  output_120_success: number;
  max_transport_ms: number;
  max_output_ms: number;
}
export interface PassiveStats {
  samples: number;
  standard: number;
  explicit_null: number;
  empty: number;
  access_missing: number;
  top_one: number;
  top_098: number;
  top_missing: number;
  requested_098: number;
  wire_098: number;
  top_checked: number;
  unexpected_098: number;
  checked: number;
  suspect: number;
  blocked: number;
  successful?: number;
}
export interface Stats {
  passive?: PassiveStats;
  stream_gaps?: StreamGapStats;
  token_verified_count?: number;
  token_abnormal_count?: number;
  token_abnormal_mean_ratio?: number | null;
  requests?: number;
  failure_reasons?: Record<string, number> | null;
  input_tokens?: number;
  output_tokens?: number;
  usage_samples?: number;
  priced_samples?: number;
  cache_rate?: number | null;
  cache_read_tokens?: number;
  cache_samples?: number;
  official_cost_usd?: number | null;
  estimated_cost_usd?: number | null;
  estimated_revenue_usd?: number | null;
  mixed_sale_percent?: boolean;
  actual_cost_usd?: number | null;
  actual_cost_samples?: number;
  actual_cost_source?: string;
  sale_percent?: number;
  started: number;
  success: number;
  failed: number;
  success_rate_denominator: number;
  success_rate: number | null;
  inflight: number | null;
  skipped: number;
  client_cancelled: number;
  hedge_cancelled: number;
  first_output?: Distribution;
  response_created?: Distribution;
  successful_response_created?: Distribution;
  failed_response_created?: Distribution;
  first_text?: Distribution;
  successful_first_text?: Distribution;
  request_to_dispatch?: Distribution;
  duration?: Distribution;
  last_success_at: number | null;
}
export type ChannelBillingSource = "business" | "observed" | "advertised" | "historical" | "mixed";
export interface Channel {
  billing_details?: string;
  billing_quote?: import("./costRates").RateQuote;
  billing_raw?: number | null;
  billing_default_multiplier?: number;
  billing_status?: "unpriced" | "provisional" | "lower_bound" | "checking" | "unavailable";
  billing_multiplier?: number | null;
  billing_multiplier_source?: ChannelBillingSource | "default";
  billing_multiplier_observed_at?: number;
  observation_name?: string;
  provider_name?: string;
  history_configured?: boolean;
  source_id?: string;
  source_name?: string;
  provider: string;
  model: string;
  upstream_model: string;
  engine: string;
  engine_mode?: string;
  position?: number;
  endpoint: string;
  stream: boolean | null;
  eligible: boolean;
  reason: string;
  stats: Stats;
  points?: (Stats & {
    timestamp: number;
    passive_checked?: number;
    passive_suspect?: number;
    passive_rate?: number;
    passive_null?: number;
    passive_098?: number;
    bucket_start?: number;
    bucket_end?: number;
    covered: boolean;
  })[];
}
export interface Catalog {
  unavailable_sources?: string[];
  data: Channel[];
  snapshot_revision: string;
}
export interface Metrics extends Catalog {
  timezone?: string;
  channel_spend?: (import("./SubChannelSpend").SubChannelSpend &
    Pick<Channel, "source_id" | "provider" | "model" | "upstream_model">)[];
  channel_spend_error?: string;
  bucket_seconds?: number;
  source_freshness?: { source_id: string; latest_fact_at: number }[];
  filters?: { endpoint: string; stream: string };
  available_endpoints?: string[];
  generated_at: number;
  from: number;
  to: number;
  window_minutes: number;
  coverage: string;
  dropped: number;
  collection_started_at: number;
  order: string;
  statistics_scope: string;
  import?: {
    caught_up: boolean;
    scanning?: boolean;
    audit_complete?: boolean;
    remaining_objects: number;
    error_class?: string;
    last_scan_ms?: number;
  };
  total?: Record<string, any>;
  models?: Record<string, any>[];
}
export interface PromptPriceTier {
  threshold_tokens: number;
  input_multiplier: number;
  output_multiplier: number;
  cache_multiplier: number;
}
export interface ModelPrice {
  prompt_price_tier?: PromptPriceTier;
  model: string;
  input: number;
  output: number;
  cache_read: number;
  cache_write: number;
  cache_write_1h: number;
  charge_cache_write?: boolean;
  long_context_premium?: boolean;
  sale_percent?: number;
  source?: string;
  verified?: boolean;
}
export interface SiteWallet {
  account_id: string;
  label?: string;
  provider_kind?: string;
  status: string;
  amount?: number | null;
  checked_at?: number;
  error_reason?: string;
}
