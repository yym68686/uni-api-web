import { canonicalPriceModel, MODEL_PRICE_CATALOG } from "./modelPrices";
import { dateTime } from "./format";

export type UnitRatios = {
  input: number;
  output: number;
  cache_read?: number;
  cache_write?: number;
  cache_write_1h?: number;
};

export type RateQuote = {
  source: "observed" | "advertised" | "historical";
  at?: number;
  units: UnitRatios;
  group_rate: number;
  coefficient: number;
};

export const validRate = (n: unknown): n is number =>
  typeof n === "number" && Number.isFinite(n) && n >= 0;

const parts = [
  ["input", "输入"],
  ["output", "输出"],
  ["cache_read", "缓存读取"],
  ["cache_write", "5 分钟写入"],
  ["cache_write_1h", "1 小时写入"],
] as const;

const rateFormats = new Map<number, Intl.NumberFormat>();

export function rateText(value: number, digits = 4) {
  if ((value > 0 && value < Math.pow(10, -digits)) || value >= 10000)
    return value.toExponential(2);
  // Decimal half-up rounding keeps 1.0875 at 1.088 even on binary floats.
  let format = rateFormats.get(digits);
  if (!format) {
    format = new Intl.NumberFormat("en-US", { useGrouping: false, maximumFractionDigits: digits });
    rateFormats.set(digits, format);
  }
  return format.format(value);
}

// Mirror the server's managementCostRate, including its decimal precision.
// Quotes have no traffic mix. The maximum protects a max-rate filter from
// admitting a group with an expensive output or cache component.
export function quoteMaximum(quote?: RateQuote): number | null {
  if (!quote || !validRate(quote.group_rate) || !validRate(quote.coefficient) || quote.coefficient === 0 ||
      !quote.units || !quote.units.input || !quote.units.output) return null;
  const values = parts.map(([key]) => quote.units[key] ?? 0);
  if (!values.every(validRate)) return null;
  const max = Math.max(...values) * quote.group_rate * quote.coefficient;
  return validRate(max) ? Number(max.toPrecision(12)) : null;
}

const labels = {
  observed: "近期检测账单",
  historical: "历史检测账单",
  advertised: "原站公布单价",
};

export function quoteLines(quote: RateQuote, model: string): string[] {
  const name = canonicalPriceModel(model.replace(/^google\/(?=gemini-)/, ""));
  const price = MODEL_PRICE_CATALOG.find((p) => p.verified && p.model === name);
  const factor = quote.group_rate * quote.coefficient;
  const lines = [
    labels[quote.source] + (quote.at ? " · " + dateTime(quote.at) : ""),
    "分组倍率 " + rateText(quote.group_rate, 8) + " × 站点系数 " + rateText(quote.coefficient, 8),
    "项目　归一化倍率　底价 / 官方价（每百万 token）",
  ];
  for (const [key, label] of parts) {
    const ratio = quote.units[key];
    if (!ratio) continue;
    const ref = price?.[key];
    const pair = ref ? "　" + rateText(ratio * ref, 6) + " / " + rateText(ref, 6) : "";
    lines.push(label + "　" + rateText(ratio * factor, 6) + "×" + pair);
  }
  return lines;
}
