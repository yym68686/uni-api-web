import { analyticsRequest, ApiError, channelParams, request } from "./api";
import type { Catalog, Connection, ModelPrice } from "./types";
import {
  canonicalPriceModel,
  chargesCacheWrite,
  salePercent,
  isGeminiHeliumGooglePriceID,
} from "./modelPrices";

export const isManualPrice = (price: ModelPrice) =>
  price.source === "manual" || price.source === "manual-exact";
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
  exact_model_pricing?: boolean;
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
  reference?: string;
  referenceVersion?: string;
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
  requested?: Record<string, Override>;
  upstreams?: Record<string, string[]>;
  references?: Record<string, string>;
  varying?: Map<string, Set<string>>;
  read_only: boolean;
};
export type PriceContext = {
  selected?: PriceChoice;
  exact?: boolean;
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
export type PriceRoute = { model: string; upstream_model?: string | null };

export function globalModelPrices(prices: ModelPrice[]) {
  const catalog = new Map(prices.map((p) => [p.model, p]));
  return prices.map((p) => {
    const id = canonicalPriceModel(p.model);
    const base = catalog.get(id);
    // Old suffix rows were never used in billing. Keep the old effective
    // default until an operator explicitly saves the complete ID.
    if (
      !base ||
      id === p.model ||
      p.source === "manual-exact" ||
      (isGeminiHeliumGooglePriceID(p.model) && p.source === "manual")
    )
      return p;
    return { ...base, model: p.model };
  });
}

// Only resolve a fallback for pricing. The table, editor, drafts and saves
// always use the exact caller-visible model ID.
function upstreamReference(target: string, base: PriceView["base"]) {
  const direct = Object.hasOwn(base, target) ? base[target] : undefined;
  if (isGeminiHeliumGooglePriceID(target) && direct && direct.source !== "fact-discovered") return target;
  if (target.startsWith("google/gemini-") && (!direct || direct.source === "fact-discovered")) {
    const name = canonicalPriceModel(target.slice(7));
    if (base[name]?.verified) return name;
  }
  return canonicalPriceModel(target);
}
function applyRule(base: ModelPrice, rule?: Override): ModelPrice {
  if (!rule) return base;
  const { rates, ...policies } = rule;
  if (!rates) return { ...base, ...policies };
  const { origin: _, ...values } = rates;
  return { ...base, ...values, ...policies, source: "manual" };
}
export function modelRows(view: PriceView, routes: PriceRoute[] = [], extra: string[] = []): PriceView {
  if (!view.requested) return view;
  const targets = new Map<string, Set<string>>();
  const add = (id: string, target: string) => {
    if (!id) return;
    const names = targets.get(id) ?? new Set<string>();
    names.add(target || id);
    targets.set(id, names);
  };
  // Live routes choose the preview, history contributes the remaining IDs.
  for (const row of routes) add(row.model, row.upstream_model?.trim() || row.model);
  for (const [name, list] of Object.entries(view.upstreams ?? {}))
    for (const upstream of list) add(name, upstream);
  const references: Record<string, string> = Object.create(null),
    base: PriceView["base"] = Object.create(null),
    overrides: PriceView["overrides"] = Object.create(null);
  const varying = new Map<string, Set<string>>();
  const names = new Set([
    ...view.data.map((p) => p.model),
    ...targets.keys(),
    ...Object.keys(view.requested),
    ...extra,
  ]);
  const data: ModelPrice[] = [];
  for (const name of [...names].sort()) {
    const candidates = [...(targets.get(name) ?? [name])];
    const resolve = (target: string) => {
      const ref = upstreamReference(target, view.base);
      const global =
        view.base[name]?.source === "manual-exact"
          ? view.base[name]
          : Object.hasOwn(view.base, ref)
            ? view.base[ref]
            : undefined;
      const original = global
        ? { ...global, model: name }
        : {
            ...blankPrice(name),
            sale_percent: salePercent({ model: ref }),
            charge_cache_write: chargesCacheWrite(blankPrice(ref)),
          };
      const rule = Object.hasOwn(view.requested!, name)
        ? view.requested![name]
        : Object.hasOwn(view.overrides, ref)
          ? view.overrides[ref]
          : undefined;
      return { ref, original, rule, price: applyRule(original, rule) };
    };
    const first = resolve(candidates[0]);
    const differences = new Set<string>();
    for (const target of candidates.slice(1)) {
      const alt = resolve(target).price;
      for (const field of rates)
        if (alt[field] !== first.price[field] || alt.verified !== first.price.verified)
          differences.add(field);
      if (salePercent(alt) !== salePercent(first.price)) differences.add("sale_percent");
    }
    if (differences.size) varying.set(name, differences);
    references[name] = first.ref;
    base[name] = first.original;
    if (first.rule && Object.keys(first.rule).length) overrides[name] = first.rule;
    data.push(first.price);
  }
  // An upstream-only legacy rule should not generate a fictitious public ID.
  const used = new Set(
    [...targets.values()].flatMap((upstreams) => [...upstreams].map((t) => upstreamReference(t, view.base))),
  );
  for (const name of Object.keys(view.overrides)) if (!used.has(name)) add(name, name);
  for (const [name, rule] of Object.entries(view.requested))
    if (Object.keys(rule).length && !targets.has(name)) add(name, name);
  return {
    ...view,
    base,
    overrides,
    data,
    references,
    varying,
    aliases: Object.fromEntries([...targets].map(([id, list]) => [id, [...list]])),
  };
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
export async function readPriceRoutes(connection: Connection, scope: PriceScope, signal?: AbortSignal) {
  const result = await request<Catalog>(
    { ...connection, sourceId: scope.source_id },
    "/v1/model-channels?" + channelParams(scope.key_id),
    signal,
  );
  if (!Array.isArray(result.data) || result.unavailable_sources?.length) throw new Error("未读取到实时路由");
  return result.data;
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
  const saved = (data.requested ?? data.overrides)[model] ?? {};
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
  const reference = view.references?.[model] ?? canonicalPriceModel(model);
  const payload = {
    ...(view.requested
      ? { exact: true, reference, reference_version: edit.referenceVersion ?? view.versions[reference] ?? "" }
      : {}),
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
  const receipt = modelRows(result, [{ model, upstream_model: reference }]);
  return receipt.data.find((p) => p.model === model) ?? blankPrice(model);
}
