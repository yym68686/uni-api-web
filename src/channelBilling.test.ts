import { expect, it } from "vitest";
import { channelBilling, channelBillingHint, channelObservationName, scopedChannelRate } from "./channelBilling";
import { emptyStats } from "./analytics";
import { channelName } from "./format";
import { sortChannels } from "./channelSorting";
import type { Channel } from "./types";
import type { SubImports } from "./sub2apiImports";

const row = {
  source_id: "fugue",
  provider: "opaque",
  model: "alias",
  upstream_model: "luna",
} as Channel;
const imports: SubImports = {
  data: [],
  labels: { fugue: { opaque: "codex5-0.3" } },
  unavailable_sources: [],
  model_billing: {
    fugue: {
      opaque: {
        luna: { name: "codex5-3", rate: 3, quote: {source:"observed",group_rate:3,coefficient:1,units:{input:1,output:1}} },
        astra: { name: "codex5-0.3", rate: 0.3 },
        unknown: { name: "codex5-未知倍率", rate: null },
      },
    },
  },
};

it("separates model-specific multipliers from observation names without changing existing labels or route identity", () => {
  const observed = channelBilling(row, imports);
  expect(channelName(observed)).toBe("codex5-3");
  expect(channelObservationName(observed)).toBe("codex5");
  expect(observed.provider).toBe("opaque");
  expect(observed.billing_multiplier).toBe(3);
  expect(
    channelName(channelBilling({ ...row, upstream_model: "astra" }, imports)),
  ).toBe("codex5-0.3");
  expect(
    channelName(channelBilling({ ...row, upstream_model: "unknown" }, imports)),
  ).toBe("codex5-未知倍率");
  expect(channelObservationName(channelBilling({ ...row, upstream_model: "unknown" }, imports))).toBe("codex5");
  expect(
    channelBilling({ ...row, source_id: "other" }, imports).billing_multiplier,
  ).toBeNull();
});

it("sorts model-specific multipliers without guessing missing metadata from provider-wide rates", () => {
  const expensive = channelBilling(row, imports);
  const cheap = { ...row, provider: "cheap", billing_multiplier: 1 };
  const unknown = { ...row, provider: "unverified", billing_multiplier: null };
  const context = {
    checks: new Map(),
  };
  expect(
    sortChannels(
      [expensive, unknown, cheap],
      [{ field: "multiplier", direction: "asc" }],
      context,
    ).map((value) => value.provider),
  ).toEqual(["cheap", "opaque", "unverified"]);
  expect(
    channelBilling(row, { ...imports, model_billing: undefined }).provider_name,
  ).toBe("codex5-0.3");
});

it("shows an unbound copy's source label without changing route identity or inventing a rate", () => {
  const copy = { ...row, provider: "sub2api-copy-4ce253a5f4587683da99" };
  const listing = {
    data: [],
    labels: { fugue: { [copy.provider]: "openai-next-2026" } },
    model_billing: {},
    unavailable_sources: [],
  };
  const result = channelBilling(copy, listing);
  expect(channelName(result)).toBe("openai-next-2026");
  expect(channelObservationName(result)).toBe("openai-next-2026");
  expect(channelName(channelBilling({ ...copy, source_id: "other" }, listing))).toBe(copy.provider);
  expect(result.provider).toBe(copy.provider);
  expect(result.billing_multiplier).toBeNull();
  expect(result.billing_multiplier_source).toBeUndefined();
});

it("hides unnormalized provider-wide rates even with legacy data and strips only the generated suffix", () => {
  const provider = "sub2api-1234567890abcdef12345678--responses";
  const imported = { ...row, provider };
  const metadata = {
    data: [],
    labels: { fugue: { [provider]: "渠道-2026--0.13" } },
    multipliers: { fugue: { [provider]: 0.13 } },
    unavailable_sources: [],
  };
  const legacy = channelBilling(imported, metadata);
  expect(channelObservationName(legacy)).toBe("渠道-2026-");
  expect(legacy.billing_multiplier).toBeNull();
  expect(legacy.billing_multiplier_source).toBeUndefined();
  const current = channelBilling(imported, { ...metadata, model_billing: {} });
  expect(channelObservationName(current)).toBe("渠道-2026-");
  expect(current.billing_multiplier).toBeNull();
});

it("keeps raw advertised rates out of numeric comparisons without changing labels or spend", () => {
  const unverified = {
    ...row,
    stats: { actual_cost_usd: 4, actual_cost_samples: 2 },
  } as Channel;
  const result = channelBilling(unverified, {
    ...imports,
    model_billing: {
      fugue: {
        opaque: {
          luna: { name: "codex5-0.13", rate: 0.13, rate_source: "advertised" },
        },
      },
    },
  });
  expect(channelName(result)).toBe("codex5-0.13");
  expect(result.billing_multiplier).toBeNull();
  expect(result.billing_multiplier_source).toBeUndefined();
  expect(result.billing_raw).toBe(0.13);
  expect(result.stats).toBe(unverified.stats);
  expect(result.stats.actual_cost_usd).toBe(4);
  expect(channelBillingHint(result)).toBeUndefined();
  expect(sortChannels(
    [{ ...row, provider: "expensive", billing_multiplier: 1 }, result],
    [{ field: "multiplier", direction: "asc" }],
    { checks: new Map() },
  ).map(value => value.provider)).toEqual(["expensive", "opaque"]);
});

it("uses the unadjusted group rate even with traffic and an older raw rate", () => {
  const quiet = { ...row, stats: emptyStats() };
  const observed = channelBilling(quiet, { ...imports, model_billing: { fugue: { opaque: {
    luna: { name: "codex5-0.9", rate: 0.9, rate_source: "historical", coefficient: 0.5, default_rate: 0.08 },
  } } } });
  const fallback = scopedChannelRate(observed);
  expect(fallback.billing_multiplier).toBe(0.16);
  expect(fallback.billing_multiplier_source).toBe("default");
  expect(channelBillingHint(fallback)).toContain("默认倍率 0.16×（分组倍率）");
  expect(scopedChannelRate(channelBilling(quiet)).billing_multiplier).toBe(1);
  expect(scopedChannelRate({ ...observed, stats: { ...quiet.stats, started: 10, requests: 10, usage_samples: 8 } }).billing_multiplier).toBe(0.16);
  expect(scopedChannelRate(channelBilling(quiet, { ...imports, model_billing: {}, group_multipliers: { fugue: { opaque: 0 } } })).billing_multiplier).toBe(0);
  expect(scopedChannelRate(channelBilling(quiet, imports)).billing_multiplier_source).toBe("observed");
  const verified = { ...fallback, provider: "verified", billing_multiplier: 2, billing_multiplier_source: "observed" as const };
  expect(sortChannels([fallback, verified], [{ field: "multiplier", direction: "asc" }], { checks: new Map() }))
    .toEqual([verified, fallback]);
});

it("keeps unpriced traffic out of multiplier rankings even when the group has a default",()=>{
 const result=scopedChannelRate({...row,billing_default_multiplier:0.2,stats:{...emptyStats(),requests:1,usage_samples:1,priced_samples:0,official_cost_usd:null}});
 expect(result.billing_multiplier).toBeNull();
 expect(result.billing_status).toBe("unpriced");
 expect(channelBillingHint(result)).toContain("无法计算倍率");
});
