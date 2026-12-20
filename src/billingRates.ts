import type { SubTarget } from "./Sub2apiChecks";
import type { ManagedChannel } from "./channelManagement";
import { boundGroups } from "./sub2apiImports";

import { quoteMaximum, validRate, type RateQuote, type UnitRatios } from "./costRates";

export interface ObservedRate {
  units?: UnitRatios;
  rate: number;
  observed_at: number;
}

export const siteRateCoefficient = (value?: number) =>
  typeof value === "number" && Number.isFinite(value) && value > 0 ? value : 1;

export function adjustedSiteRate(value: number | null | undefined, coefficient?: number) {
  if (value == null) return value;
  const factor = siteRateCoefficient(coefficient);
  if (factor === 1 || !Number.isFinite(value)) return value;
  // Match the backend's decimal multiplication without binary float tails in
  // labels or threshold comparisons (e.g. 0.3 × 0.1 must be exactly 0.03).
  const parts = (number: number) => {
    const [mantissa, exponent = "0"] = number.toString().split("e");
    const [whole, fraction = ""] = mantissa.split(".");
    return { digits: BigInt(whole + fraction), exponent: Number(exponent) - fraction.length };
  };
  const a = parts(value), b = parts(factor);
  return Number(`${a.digits * b.digits}e${a.exponent + b.exponent}`);
}

export function matchesBillingRateFilter(
  billing: ReturnType<typeof billingRate>,
  filter: string,
) {
  if (!filter) return true;
  if (filter === "mismatch") return billing.mismatch;
  return billing.rate != null && billing.rate <= Number(filter);
}

export function billingRate(
  target?: SubTarget,
  model = "",
  configured?: ManagedChannel,
) {
  if (target?.billing?.source === "manual" && validRate(target.billing.rate)) {
    const rate = target.billing.rate;
    return {
      rate, minimum: rate, quote: undefined, model: undefined,
      advertised: null, groupRate: null, coefficient: 1,
      observed: false, observedAt: null, mismatch: false,
    };
  }
  const groups = new Set(
    (configured?.members?.length ? configured.members : configured ? [configured] : [])
      .flatMap((member) => boundGroups(member))
      .map((group) => `${group.account_id}:${group.group_id}`),
  );
  const mixed = groups.size > 1;
  const advertised =
    !mixed && validRate(target?.billing?.rate) ? target.billing.rate : null;
  // The legacy group field uses 0 when the upstream omits the multiplier.
  const savedGroupRate = target?.rate;
  const groupRate = advertised ??
    (!mixed && (target?.group_id ?? 0) > 0 && validRate(savedGroupRate) && savedGroupRate > 0 ? savedGroupRate : null);
  const upstream = configured?.model_mappings?.[model] || model;
  const allowedModels = configured
    ? new Set(
        configured.models.map(
          (name) => configured.model_mappings?.[name] || name,
        ),
      )
    : undefined;
  const coefficient = siteRateCoefficient(target?.rate_coefficient);
  const observed = target?.observed_rates;
  const published = target?.billing?.published_units;
  const names = upstream ? [upstream] : allowedModels || new Set([...Object.keys(observed || {}), ...Object.keys(published || {})]);
  const now = Date.now() / 1000;
  let mismatch = false;
  let best: { quote: RateQuote; rate: number; model: string } | undefined;
  let minimum: number | null = null;
  if (!mixed) for (const name of names) {
    const sample = observed?.[name];
    if (advertised != null && validRate(sample?.rate) &&
        Math.abs(sample.rate - advertised) > Math.max(1e-9, Math.abs(advertised) * 1e-9))
      mismatch = true;
    const recent = sample && now - sample.observed_at <= 86400;
    const measured: RateQuote | undefined =
      sample?.units && sample.observed_at > 0 && sample.observed_at <= now
        ? { units: sample.units, source: recent ? "observed" : "historical", at: sample.observed_at, group_rate: sample.rate, coefficient }
        : undefined;
    const units = published?.[name];
    const listed: RateQuote | undefined = units && advertised != null
      ? { units, source: "advertised", at: target?.billing?.published_at, group_rate: advertised, coefficient }
      : undefined;
    const quote = (recent && quoteMaximum(measured) != null) || quoteMaximum(listed) == null ? measured : listed;
    const rate = quoteMaximum(quote);
    if (rate == null || !quote) continue;
    if (!best || rate > best.rate) best = { quote, rate, model: name };
    if (minimum == null || rate < minimum) minimum = rate;
  }
  return {
    rate: best?.rate ?? null,
    minimum, quote: best?.quote, model: best?.model,
    advertised: advertised == null ? null : adjustedSiteRate(advertised, coefficient)!,
    groupRate,
    coefficient,
    observed: !!best && best.quote.source !== "advertised",
    observedAt: best?.quote.at ?? null,
    mismatch,
  };
}
