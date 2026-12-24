import { analyticsRequest, ApiError } from "./api";
import type { Connection, ModelPrice } from "./types";
import { chargesCacheWrite, salePercent } from "./modelPrices";

export const rates = ["input", "output", "cache_read", "cache_write", "cache_write_1h"] as const;
export type Rate = (typeof rates)[number];
export type PriceScope = { source_id: string; key_id: string };
export type PriceChoice = PriceScope & {
  id: string;
  name: string;
  source: string;
  prefix: string;
  historical?: boolean;
  count?: number;
};
export type PriceDirectory = {
  data: ModelPrice[];
  key_pricing?: boolean;
  default_source?: string;
  price_scopes?: (PriceScope & { count: number })[];
};
export type Override = {
  rates?: Pick<ModelPrice, Rate | "verified"> & { origin?: string };
  sale_percent?: number;
  charge_cache_write?: boolean;
  long_context_premium?: boolean;
};
export type PriceEdit = {
  draft: ModelPrice;
  baseline: ModelPrice;
  version?: string;
  origin?: string;
  copySale?: boolean;
  restore?: (keyof Override)[];
  // Keep the values from before any consecutive fills, including manual changes.
  beforeFill?: ModelPrice;
  touched?: Rate[];
};
export type PriceView = PriceScope & {
  data: ModelPrice[];
  base: Record<string, ModelPrice>;
  overrides: Record<string, Override>;
  versions: Record<string, string>;
  operations: Record<string, string>;
  aliases: Record<string, string[]>;
  read_only: boolean;
};
export type PriceContext = {
  selected?: PriceChoice;
  choices: PriceChoice[];
  global: ModelPrice[];
  view?: PriceView;
  aliases: Map<string, string[]>;
  showAll: boolean;
  setShowAll: (next: boolean) => void;
  onReceipt: (v: PriceView) => void;
  refresh: () => void;
};
export const priceScopeID = (s: PriceScope) => JSON.stringify([s.source_id, s.key_id]);
export const choiceLabel = (s?: PriceChoice) =>
  s ? [s.source, s.name, s.prefix].filter(Boolean).join(" · ") : "全局默认";
export const blankPrice = (model: string): ModelPrice => ({
  model,
  input: 0,
  output: 0,
  cache_read: 0,
  cache_write: 0,
  cache_write_1h: 0,
  source: "fact-discovered",
  verified: false,
});
export const policyFields = ["sale_percent", "charge_cache_write", "long_context_premium"] as const;
export function makeOverride(value: ModelPrice, edit: PriceEdit, prior: Override = {}): Override {
  const result = { ...prior },
    old = edit.baseline;
  if (edit.origin || value.verified !== old.verified || rates.some((k) => value[k] !== old[k])) {
    result.rates = {
      input: value.input,
      output: value.output,
      cache_read: value.cache_read,
      cache_write: value.cache_write,
      cache_write_1h: value.cache_write_1h,
      verified: !!value.verified,
      origin: edit.origin || "manual",
    };
  }
  if (edit.copySale || salePercent(value) !== salePercent(old)) result.sale_percent = salePercent(value);
  if (chargesCacheWrite(value) !== chargesCacheWrite(old))
    result.charge_cache_write = chargesCacheWrite(value);
  if (!!value.long_context_premium !== !!old.long_context_premium)
    result.long_context_premium = !!value.long_context_premium;
  for (const field of edit.restore || []) delete result[field];
  return result;
}
export function samePrice(a: ModelPrice, b: ModelPrice) {
  return (
    a.model === b.model &&
    a.source === b.source &&
    !!a.verified === !!b.verified &&
    chargesCacheWrite(a) === chargesCacheWrite(b) &&
    salePercent(a) === salePercent(b) &&
    !!a.long_context_premium === !!b.long_context_premium &&
    rates.every((k) => Object.is(a[k], b[k]))
  );
}
function validateScope(data: PriceView, scope: PriceScope) {
  if (
    !data ||
    data.source_id !== scope.source_id ||
    data.key_id !== scope.key_id ||
    !Array.isArray(data.data) ||
    !data.base ||
    !data.operations ||
    !data.versions ||
    !data.overrides ||
    !data.aliases
  )
    throw new Error("价格响应与所选 Key 不符，请刷新核对。");
  return data;
}
export async function readKeyPrices(connection: Connection, scope: PriceScope, signal?: AbortSignal) {
  const query = new URLSearchParams({ source_id: scope.source_id, key_id: scope.key_id });
  return validateScope(
    await analyticsRequest<PriceView>(connection, "/analytics/v1/key-prices?" + query, signal),
    scope,
  );
}
function confirmed(data: PriceView, model: string, operation: string, override: Override) {
  if (data.operations[model] !== operation) return false;
  const saved = data.overrides[model] ?? {};
  return (
    policyFields.every((k) => saved[k] === override[k]) &&
    (["verified", "origin", ...rates] as const).every((k) => saved.rates?.[k] === override.rates?.[k])
  );
}

export async function saveKeyPrice(
  connection: Connection,
  ctx: PriceContext,
  value: ModelPrice,
  edit: PriceEdit,
) {
  const { selected, view } = ctx;
  if (!selected || !view || view.read_only || priceScopeID(selected) !== priceScopeID(view))
    throw new Error("当前 Key 不可编辑。");
  const model = value.model;
  const override = makeOverride(value, edit, view.overrides[model]);
  const operation = crypto.randomUUID();
  const payload = {
    source_id: selected.source_id,
    key_id: selected.key_id,
    model,
    operation_id: operation,
    version: edit.version ?? "",
    override,
  };
  let result: PriceView | undefined;
  try {
    const response = validateScope(
      await analyticsRequest<PriceView>(connection, "/analytics/v1/key-prices", undefined, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      }),
      selected,
    );
    if (confirmed(response, model, operation, override)) result = response;
  } catch (error) {
    if (error instanceof ApiError && error.status === 409) {
      ctx.refresh();
      throw new Error("已有新版本，请核对最新价格后再编辑。草稿已保留。");
    }
    if (error instanceof ApiError && [400, 401, 403, 404, 405].includes(error.status))
      throw new Error("未能保存，请核对 Key 状态、价格和编辑权限。");
  }
  if (!result) {
    // A disconnect may come after COMMIT. Confirm the original operation, never replay blindly.
    const check = await readKeyPrices(connection, selected).catch(() => undefined);
    if (!check || !confirmed(check, model, operation, override)) {
      ctx.refresh();
      throw new Error("提交结果待确认。草稿已保留，请刷新核对当前 Key 的价格后再操作。");
    }
    result = check;
  }
  ctx.onReceipt(result);
  return result.data.find((p) => p.model === model) ?? blankPrice(model);
}
