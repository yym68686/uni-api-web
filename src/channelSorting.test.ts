import { expect, it } from "vitest";
import type { Channel } from "./types";
import type { ChannelCheck } from "./ChannelChecks";
import { providerId } from "./format";
import {
  activeChannelSortRules,
  parseChannelSortRules,
  previewChannelOrder,
  qualityFirstRules,
  sortChannels,
} from "./channelSorting";

const row = (
  provider: string,
  stats: Record<string, unknown> = {},
  source_id = "a",
) =>
  ({
    provider,
    source_id,
    model: "gpt-6-sol",
    stats,
  }) as unknown as Channel;
const names = (rows: Channel[]) => rows.map((r) => r.provider);
it("groups available and cooling together, separates temporarily disabled, and applies later rules within each group", () => {
  const rows = [
    {
      ...row("disabled-high", { success_rate: 1 }),
      eligible: false,
      reason: "temporarily_disabled",
    },
    {
      ...row("available-low", { success_rate: 0.5 }),
      eligible: true,
      reason: "eligible",
    },
    {
      ...row("cooling-high", { success_rate: 0.9 }),
      eligible: false,
      reason: "channel_cooldown",
    },
    {
      ...row("disabled-low", { success_rate: 0.2 }),
      eligible: false,
      reason: "temporarily_disabled",
    },
    {
      ...row("no-key", { success_rate: 1 }),
      eligible: false,
      reason: "no_provider_key",
    },
    row("unknown"),
  ];
  const rules = [
    { field: "status", direction: "asc" },
    { field: "success", direction: "desc" },
  ] as const;
  expect(names(sortChannels(rows, [...rules], { checks: new Map() }))).toEqual([
    "cooling-high",
    "available-low",
    "disabled-high",
    "disabled-low",
    "no-key",
    "unknown",
  ]);
  expect(
    names(
      sortChannels(rows, [{ field: "status", direction: "desc" }, rules[1]], {
        checks: new Map(),
      }),
    ),
  ).toEqual([
    "disabled-high",
    "disabled-low",
    "cooling-high",
    "available-low",
    "no-key",
    "unknown",
  ]);
  expect(names(sortChannels(rows, [rules[0]], { checks: new Map() }))).toEqual([
    "available-low",
    "cooling-high",
    "disabled-high",
    "disabled-low",
    "no-key",
    "unknown",
  ]);
  expect(parseChannelSortRules(JSON.stringify(rules))).toEqual(rules);
});
it("groups latest quality first and then sorts probability within both groups, in either direction", () => {
  const rows = [
    row("fail-low"),
    row("pass-low"),
    row("fail-high"),
    row("pass-high"),
    row("unknown"),
  ];
  const checks = new Map(
    rows.slice(0, 4).map((r) => [
      providerId(r),
      {
        verdict: r.provider.startsWith("pass") ? "pass" : "fail",
        history: {
          total: 12,
          successful: 10,
          passed: r.provider.endsWith("high") ? 9 : 2,
        },
      } as ChannelCheck,
    ]),
  );
  expect(names(sortChannels(rows, qualityFirstRules, { checks }))).toEqual([
    "pass-high",
    "pass-low",
    "fail-high",
    "fail-low",
    "unknown",
  ]);
  expect(
    names(
      sortChannels(
        rows,
        [
          { field: "quality", direction: "desc" },
          { field: "probability", direction: "asc" },
        ],
        { checks },
      ),
    ),
  ).toEqual(["fail-low", "fail-high", "pass-low", "pass-high", "unknown"]);
  expect(names(rows)).toEqual([
    "fail-low",
    "pass-low",
    "fail-high",
    "pass-high",
    "unknown",
  ]);
});

it("uses the displayed native body clock for latency sorting, never unscoped clocks", () => {
  const rows = [
    row("unknown", { first_text: { sample_count: 1, p50_ms: 1 } }),
    row("native", { successful_first_text: { sample_count: 2, p50_ms: 200 } }),
    row("responses", { successful_response_created: { sample_count: 1, p50_ms: 100 }, successful_first_text: { sample_count: 1, p50_ms: 300 } }),
  ];
  expect(names(sortChannels(rows, [{ field: "latency", direction: "asc" }], { checks: new Map() }))).toEqual(["responses", "native", "unknown"]);
});

it("uses channel metrics, zero values and source-specific billing, while missing data stays last", () => {
  const rows = [
    row("a", {
      success_rate: 0.9,
      cache_rate: 0.8,
      successful_response_created: { p50_ms: 8000 },
    }),
    row("b", {
      success_rate: 0,
      cache_rate: 0,
      successful_response_created: { p50_ms: 0 },
    }),
    row("c", { response_created: { p50_ms: 1 }, failed_response_created: { p50_ms: 1 } }),
    row("d", { success_rate: NaN }),
  ];
  const context = { checks: new Map() };
  rows[0].billing_multiplier = .2;
  rows[1].billing_multiplier = 0;
  const other = { ...row("a", {}, "other"), billing_multiplier: .01 };
  for (const field of ["success", "cache", "latency", "multiplier"] as const) {
    expect(
      names(sortChannels(rows, [{ field, direction: "asc" }], context)),
    ).toEqual(["b", "a", "c", "d"]);
    expect(
      names(sortChannels(rows, [{ field, direction: "desc" }], context)),
    ).toEqual(["a", "b", "c", "d"]);
  }
  expect(
    names(
      sortChannels(
        [rows[0], other, rows[1]],
        [{ field: "multiplier", direction: "asc" }],
        context,
      ),
    ),
  ).toEqual(["b", "a", "a"]);
  const result = sortChannels(
    [rows[0], other],
    [{ field: "multiplier", direction: "asc" }],
    context,
  );
  expect(result[0].source_id).toBe("other");
});

it("honors arbitrary rule priority and retains configuration order for exact ties", () => {
  const rows = [
    row("a", { success_rate: 0.9, cache_rate: 0.1 }),
    row("b", { success_rate: 0.8, cache_rate: 0.9 }),
    row("c", { success_rate: 0.8, cache_rate: 0.9 }),
  ];
  const rules = [
    { field: "success", direction: "desc" },
    { field: "cache", direction: "desc" },
  ] as const;
  expect(names(sortChannels(rows, [...rules], { checks: new Map() }))).toEqual([
    "a",
    "b",
    "c",
  ]);
  expect(
    names(sortChannels(rows, [...rules].reverse(), { checks: new Map() })),
  ).toEqual(["b", "c", "a"]);
  expect(sortChannels(rows, [], { checks: new Map() })).toBe(rows);
});

it("validates persisted rules and migrates existing quick sorts", () => {
  expect(parseChannelSortRules("invalid")).toEqual([]);
  expect(parseChannelSortRules('{"field":"cache"}')).toEqual([]);
  expect(
    parseChannelSortRules(
      JSON.stringify([
        null,
        { field: "quality", direction: "asc" },
        { field: "quality", direction: "desc" },
        { field: "invalid", direction: "asc" },
        { field: "success", direction: "wrong" },
      ]),
    ),
  ).toEqual([{ field: "quality", direction: "asc" }]);
  expect(activeChannelSortRules("success", "")).toEqual([
    { field: "success", direction: "desc" },
  ]);
  expect(activeChannelSortRules("latency", "")).toEqual([
    { field: "latency", direction: "asc" },
  ]);
  expect(
    activeChannelSortRules("custom", JSON.stringify(qualityFirstRules)),
  ).toEqual(qualityFirstRules);
});

it("keeps preview swaps within the source/model and visible slots while retaining fresh metrics", () => {
  const rows = [
    row("a"),
    row("hidden"),
    row("x", {}, "b"),
    row("b"),
    { ...row("other-model"), model: "gpt-6-luna" },
  ];
  const proposal = [rows[4], rows[3], rows[2], rows[0]];
  const live = rows.map((r) => ({ ...r, stats: { ...r.stats!, success: 7 } }));
  const result = previewChannelOrder(live, proposal);
  expect(names(result)).toEqual(["b", "hidden", "x", "a", "other-model"]);
  expect(result.every((r) => r.stats?.success === 7)).toBe(true);
  expect(names(previewChannelOrder(live.slice(0, 3), proposal))).toEqual([
    "a",
    "hidden",
    "x",
  ]);
});

it("compares 120s silence rates with missing samples last", () => {
  const rows = [
    row("unknown"),
    row("low", { stream_gaps: { samples: 100, transport_120: 2, output_120: 50 } }),
    row("high", { stream_gaps: { samples: 10, transport_120: 1, output_120: 2 } }),
  ];
  expect(names(sortChannels(rows, [{ field: "transportGap", direction: "desc" }], { checks: new Map() }))).toEqual(["high", "low", "unknown"]);
  expect(names(sortChannels(rows, [{ field: "outputGap", direction: "desc" }], { checks: new Map() }))).toEqual(["low", "high", "unknown"]);
});
