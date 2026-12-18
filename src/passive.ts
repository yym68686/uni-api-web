import type { Channel, PassiveStats } from "./types";

export const passiveFilters = {
  any: "任一异常",
  token: "Token 异常",
  gap: "静默 ≥120 秒",
  access: "access_programs 为 null",
  sampling: "非指定 top_p 0.98",
  suspect: "疑似降智",
  successful: "疑似且尝试成功",
};

export function passiveSummary(rows: Channel[]) {
  let verified = 0,
    abnormal = 0,
    ratioSum = 0,
    ratioSamples = 0,
    gaps = 0,
    stalls = 0,
    rejected = 0;
  const p: Required<PassiveStats> = {
    samples: 0,
    standard: 0,
    explicit_null: 0,
    empty: 0,
    access_missing: 0,
    top_one: 0,
    top_098: 0,
    top_missing: 0,
    requested_098: 0,
    wire_098: 0,
    top_checked: 0,
    unexpected_098: 0,
    checked: 0,
    suspect: 0,
    blocked: 0,
    successful: 0,
  };
  for (const { stats } of rows) {
    if (!stats) continue;
    const n = stats.token_abnormal_count ?? 0;
    verified += stats.token_verified_count ?? 0;
    abnormal += n;
    const mean = stats.token_abnormal_mean_ratio;
    if (mean != null && Number.isFinite(mean) && mean > 0) {
      ratioSum += n * mean;
      ratioSamples += n;
    }
    gaps += stats.stream_gaps?.samples ?? 0;
    stalls += stats.stream_gaps?.output_120 ?? 0;
    rejected += stats.failure_reasons?.empty_access_programs ?? 0;
    if (stats.passive)
      for (const k of Object.keys(p) as (keyof PassiveStats)[])
        p[k] += stats.passive[k] ?? 0;
  }
  const accessChecked = p.standard + p.explicit_null;
  const issues = [abnormal, stalls, p.explicit_null, p.unexpected_098].filter(
    Boolean,
  ).length;
  const measured = [verified, gaps, accessChecked, p.top_checked].filter(
    Boolean,
  ).length;
  const label = issues
    ? issues + " 项异常"
    : measured === 4
      ? "正常"
      : measured
        ? "已测 " + measured + "/4"
        : p.samples
          ? "字段不足"
          : "无样本";
  return {
    p,
    verified,
    abnormal,
    meanRatio: ratioSamples ? ratioSum / ratioSamples : null,
    gaps,
    stalls,
    rejected,
    accessChecked,
    issues,
    measured,
    label,
  };
}

export function matchesPassive(row: Channel, filter: string) {
  const { issues, abnormal, stalls, p } = passiveSummary([row]);
  switch (filter) {
    case "any":
      return !!issues;
    case "token":
      return !!abnormal;
    case "gap":
      return !!stalls;
    case "access":
      return !!p.explicit_null;
    case "sampling":
      return !!p.unexpected_098;
    case "suspect":
      return !!p.suspect;
    case "successful":
      return !!p.successful;
    default:
      return true;
  }
}
