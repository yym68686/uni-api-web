import { channelLatency } from "./channelLatency";
import type { Channel } from "./types";
import type { ChannelCheck } from "./ChannelChecks";
import { providerId, rowId } from "./format";
import { isAstraQualityRow, type AstraQualityModel } from "./modelQuality";

export const channelSortFields = [
  { value: "quality", label: "最近检测是否降智", direction: "asc" },
  { value: "probability", label: "不降智概率", direction: "desc" },
  { value: "multiplier", label: "倍率", direction: "asc" },
  { value: "latency", label: "成功尝试首字 P50", direction: "asc" },
  { value: "cache", label: "缓存率", direction: "desc" },
  { value: "success", label: "成功率", direction: "desc" },
  { value: "passive", label: "疑似降智占比", direction: "desc" },
  { value: "accessNull", label: "access_programs 为 null 占比", direction: "desc" },
  { value: "sampling", label: "非指定 top_p 0.98 占比", direction: "desc" },
  { value: "tokenAbnormal", label: "OpenAI Token 异常占比", direction: "desc" },
  { value: "transportGap", label: "传输静默 ≥120 秒占比", direction: "desc" },
  { value: "outputGap", label: "输出静默 ≥120 秒占比", direction: "desc" },
  { value: "wait", label: "请求前等待 P50", direction: "asc" },
  { value: "status", label: "状态", direction: "asc" },
] as const;
export type ChannelSortField = (typeof channelSortFields)[number]["value"];
export interface ChannelSortRule {
  field: ChannelSortField;
  direction: "asc" | "desc";
}
export const qualityFirstRules: ChannelSortRule[] = [
  { field: "quality", direction: "asc" },
  { field: "probability", direction: "desc" },
];

export function parseChannelSortRules(value: string): ChannelSortRule[] {
  try {
    const data: unknown = JSON.parse(value);
    if (!Array.isArray(data)) return [];
    const used = new Set<string>();
    return data
      .filter((rule): rule is ChannelSortRule => {
        if (
          !rule ||
          !channelSortFields.some((f) => f.value === rule.field) ||
          !["asc", "desc"].includes(rule.direction) ||
          used.has(rule.field)
        )
          return false;
        used.add(rule.field);
        return true;
      })
      .map(({ field, direction }) => ({ field, direction }));
  } catch {
    return [];
  }
}

export function activeChannelSortRules(
  sort: string,
  saved: string,
): ChannelSortRule[] {
  if (sort === "custom") return parseChannelSortRules(saved);
  if (sort === "success") return [{ field: "success", direction: "desc" }];
  if (sort === "latency" || sort === "wait")
    return [{ field: sort, direction: "asc" }];
  return [];
}

export interface ChannelSortContext {
  checks: Map<string, ChannelCheck>;
  astraChecks?: Partial<Record<AstraQualityModel, Map<string, ChannelCheck>>>;
}

function sortValue(
  row: Channel,
  field: ChannelSortField,
  context: ChannelSortContext,
): number | null {
  const check = (isAstraQualityRow(row) ? context.astraChecks?.[row.model] : context.checks)?.get(providerId(row));
  switch (field) {
    case "status":
      // Cooldown is transient; group it with available channels rather than
      // treating every ineligible channel as intentionally disabled.
      if (row.reason === "temporarily_disabled") return 1;
      return row.eligible ||
        row.reason === "eligible" ||
        row.reason === "channel_cooldown"
        ? 0
        : null;
    case "quality":
      return check?.verdict === "pass"
        ? 0
        : check?.verdict === "fail"
          ? 1
          : null;
    case "probability":
      return check?.history?.successful
        ? check.history.passed / check.history.successful
        : null;
    case "multiplier":
      return row.billing_status === "lower_bound" || row.billing_multiplier_source === "default"
        ? null : row.billing_multiplier ?? null;
    case "latency":
      return channelLatency(row.stats)?.p50_ms ?? null;
    case "wait":
      return row.stats?.request_to_dispatch?.p50_ms ?? null;
    case "cache":
      return row.stats?.cache_rate ?? null;
    case "tokenAbnormal":
      return row.stats?.token_verified_count ? (row.stats.token_abnormal_count ?? 0) / row.stats.token_verified_count : null;
    case "passive":
    case "sampling":
    case "accessNull": {
      const p = row.stats?.passive;
      if (!p) return null;
      if (field === "passive") return p.checked ? (p.suspect ?? 0) / p.checked : null;
      if (field === "sampling") return p.top_checked ? (p.unexpected_098 ?? 0) / p.top_checked : null;
      const n = (p.standard ?? 0) + (p.explicit_null ?? 0);
      return n ? (p.explicit_null ?? 0) / n : null;
    }
    case "transportGap":
    case "outputGap": {
      const gaps = row.stats?.stream_gaps;
      if (!gaps?.samples) return null;
      return (field === "transportGap" ? gaps.transport_120 : gaps.output_120) / gaps.samples;
    }
    case "success":
      return row.stats?.success_rate ?? null;
  }
}

// Compare later rules only within ties from earlier rules. Missing data stays
// last for each rule in either direction; equal rows retain configuration order.
export function sortChannels(
  rows: Channel[],
  rules: ChannelSortRule[],
  context: ChannelSortContext,
): Channel[] {
  if (!rules.length) return rows;
  return rows
    .map((row, index) => ({
      row,
      index,
      values: rules.map((rule) => sortValue(row, rule.field, context)),
    }))
    .sort((a, b) => {
      for (let i = 0; i < rules.length; i++) {
        const av = a.values[i],
          bv = b.values[i];
        const am = av == null || !Number.isFinite(av),
          bm = bv == null || !Number.isFinite(bv);
        if (am !== bm) return am ? 1 : -1;
        if (am || bm) continue;
        const delta = av! - bv!;
        if (delta) return rules[i].direction === "asc" ? delta : -delta;
      }
      return a.index - b.index;
    })
    .map((item) => item.row);
}

// Keep hidden channels in their slots and preview each source/model separately,
// just as the gateway applies an order. Use live row values with frozen ordering.
export function previewChannelOrder(
  rows: Channel[],
  preview: Channel[],
): Channel[] {
  const current = new Map(rows.map((row) => [rowId(row), row]));
  const selected = new Set<string>();
  const groups = new Map<string, { rows: Channel[]; index: number }>();
  const groupKey = (row: Channel) => JSON.stringify([row.source_id, row.model]);
  for (const row of preview) {
    const id = rowId(row),
      live = current.get(id);
    if (!live || selected.has(id)) continue;
    selected.add(id);
    const key = groupKey(live);
    const group = groups.get(key) || { rows: [], index: 0 };
    group.rows.push(live);
    groups.set(key, group);
  }
  return rows.map((row) => {
    if (!selected.has(rowId(row))) return row;
    const group = groups.get(groupKey(row))!;
    return group.rows[group.index++];
  });
}
