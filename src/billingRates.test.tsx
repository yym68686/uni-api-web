import { expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { BillingRate } from "./BillingRate";
import { billingRate, matchesBillingRateFilter } from "./billingRates";
import type { SubTarget } from "./Sub2apiChecks";
import type { ManagedChannel } from "./channelManagement";

const target: SubTarget = {
  group_id: 33,
  name: "group",
  platform: "openai",
  channel: "opaque",
  rate: 0.3,
  key_id: 625,
  active: true,
  state: "idle",
  message: "",
  result: null,
  billing: { rate: 0.3, source: "key", checked_at: 1 },
  observed_rates: {
    luna: { rate: 3, units: {input: 1,output: 1}, observed_at: 100 },
    astra: { rate: 0.3, units: {input: 1,output: 1}, observed_at: 101 },
    free: { rate: 0, units: {input: 1,output: 1}, observed_at: 102 },
  },
};
const configured: ManagedChannel = {
  account_id: "a",
  account_ids: ["a"],
  group_id: 33,
  source_id: "s",
  source_name: "Fugue",
  api_key_id: "key",
  key_position: 1,
  key_prefix: "sk-",
  provider: "opaque",
  name: "channel",
  models: ["luna"],
  positions: {},
  revision: "1",
  manageable: true,
  engine: "gpt",
};

it.each([0, 0.025, 1])("uses the manual channel multiplier %s across models without applying a site coefficient", (rate) => {
  const manual = { ...target, rate_coefficient: 0.2, billing: { source: "manual", rate, checked_at: 0 } };
  render(<BillingRate target={manual} model="luna" />);
  expect(screen.getByText(String(rate))).toBeVisible();
  expect(screen.getByText(rate === 1 ? "默认" : "手动")).toBeVisible();
  expect(screen.queryByText(/公布分组倍率/)).toBeNull();
  const result = billingRate(manual,"luna",configured);
  expect(result).toMatchObject({ rate, minimum: rate, observed: false, mismatch: false });
  expect(matchesBillingRateFilter(result,String(rate))).toBe(true);
  expect(matchesBillingRateFilter(result,"mismatch")).toBe(false);
});

it("shows receipt rate with a discrepancy annotation only in management", () => {
  render(<BillingRate target={target} model="luna" />);
  expect(screen.getByText("3")).toBeVisible();
  expect(screen.getByText(/检测分组倍率与公布值不一致/)).toHaveTextContent("公布分组倍率 0.3");
  expect(billingRate(target, "astra")).toMatchObject({
    rate: 0.3,
    mismatch: false,
    observed: true,
  });
  expect(billingRate(target, "free")).toMatchObject({
    rate: 0,
    mismatch: true,
    observed: true,
  });
});

it("keeps unknown models unverified and uses the highest observed rate for a mixed model group", () => {
  render(<BillingRate target={{ ...target, rate_coefficient: 0.1 }} model="missing" />);
  expect(screen.getByText("0.3")).toBeVisible();
  expect(screen.getByText("默认")).toBeVisible();
  expect(matchesBillingRateFilter(billingRate(target, "missing"), "1")).toBe(false);
  expect(billingRate(target, "missing")).toMatchObject({
    rate: null,
    observed: false,
    mismatch: false,
  });
  expect(billingRate(target)).toMatchObject({
    minimum: 0,
    rate: 3,
    mismatch: true,
  });
  const mapped = {
    ...configured,
    models: ["public"],
    model_mappings: { public: "luna" },
  };
  expect(billingRate(target, "public", mapped)).toMatchObject({
    rate: 3,
    observed: true,
  });
});

it.each([
  [{ rate: 0.12, billing: null }, 0.12],
  [{ rate: 0.12, billing: { rate: 0, source: "panel", checked_at: 1 } }, 0],
  [{ rate: 0, billing: null }, 1],
  [{ rate: 0.12, group_id: 0, billing: null }, 1],
] as const)("displays a numeric default for a queued model (%j)", (patch, expected) => {
  render(<BillingRate target={{ ...target, ...patch, rate_coefficient: 0.1 }} model="missing" />);
  expect(screen.getByText(String(expected))).toBeVisible();
  expect(screen.getByText("默认")).toBeVisible();
});

it("filters only verified discrepancies for the selected model or any model", () => {
  expect(matchesBillingRateFilter(billingRate(target, "luna"), "mismatch")).toBe(true);
  expect(matchesBillingRateFilter(billingRate(target, "astra"), "mismatch")).toBe(false);
  expect(matchesBillingRateFilter(billingRate(target, "missing"), "mismatch")).toBe(false);
  expect(matchesBillingRateFilter(billingRate(target, "free"), "mismatch")).toBe(true);
  expect(matchesBillingRateFilter(billingRate(target), "mismatch")).toBe(true);
});

it("does not reuse one group's multiplier for a provider with multiple bound groups", () => {
  const configured = {
    kind: "configured",
    binding_status: "matched",
    models: ["luna"],
    bound_keys: [
      { account_id: "a", group_id: 1 },
      { account_id: "a", group_id: 2 },
    ],
  } as ManagedChannel;
  expect(billingRate(target, "luna", configured)).toMatchObject({
    rate: null,
    observed: false,
    advertised: null,
    groupRate: null,
  });
});

it("converts advertised and observed rates once without changing raw evidence", () => {
  const adjusted = { ...target, rate_coefficient: 0.1 };
  const before = JSON.stringify(adjusted);
  expect(billingRate(adjusted, "astra")).toMatchObject({rate: 0.03, advertised: 0.03, mismatch: false});
  expect(billingRate(adjusted, "luna")).toMatchObject({rate: 0.3, advertised: 0.03, mismatch: true});
  expect(billingRate(adjusted, "missing")).toMatchObject({rate: null, observed: false});
  expect(billingRate(adjusted)).toMatchObject({minimum: 0, rate: 0.3});
  expect(matchesBillingRateFilter(billingRate(adjusted, "astra"), "0.03")).toBe(true);
  expect(billingRate(adjusted, "free").rate).toBe(0);
  render(<BillingRate target={adjusted} model="astra" />);
  expect(screen.getByText("0.03").closest("[title]")).toHaveAttribute("title", expect.stringContaining("站点系数 0.1"));
  expect(JSON.stringify(adjusted)).toBe(before);
  expect(billingRate({...target, rate_coefficient: 1}, "astra").rate).toBe(0.3);
});
