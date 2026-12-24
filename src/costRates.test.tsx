import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import * as Tooltip from "@radix-ui/react-tooltip";
import { expect, it } from "vitest";
import { billingRate, matchesBillingRateFilter } from "./billingRates";
import { channelBilling, scopedChannelRate } from "./channelBilling";
import { sortChannels } from "./channelSorting";
import { emptyStats } from "./analytics";
import { ChannelMetricCells } from "./ChannelMetrics";
import type { Channel } from "./types";
import type { SubChannelSpend } from "./SubChannelSpend";
import type { SubTarget } from "./Sub2apiChecks";
import { quoteMaximum, rateText } from "./costRates";

const model = "claude-opus-5-5";
const units = {input:1.4,output:1.45,cache_read:1.4,cache_write:1.45,cache_write_1h:1.4};
const quote = {source:"advertised" as const, units, group_rate:.75, coefficient:1};
const channel = channelBilling({
  source_id:"primary",provider:"ccode",model:"alias",upstream_model:model,
  stats:{...emptyStats(),requests:123,usage_samples:123,estimated_cost_usd:42,official_cost_usd:7.4183588},
} as Channel, {data:[],labels:{},unavailable_sources:[],model_billing:{primary:{ccode:{[model]:{
  name:"ccode-0.75",rate:.75,coefficient:1,rate_source:"business",quote,
}}}}});
const receipt = (patch:Partial<SubChannelSpend>={}) => ({
  isPending:false,isError:false,
  data:{scope:"matched_requests",status:"complete",matched_attempts:123,from:1,to:2,
    total_attempts:284, actual_cost_usd:7.840308, ...patch} as SubChannelSpend
});

it("reproduces ccode's 123 receipts including the paid disconnect, independent of manual pricing", () => {
  expect(channel.billing_multiplier).toBe(1.0875);
  expect(rateText(1.0875,3)).toBe("1.088");
  const row = scopedChannelRate(channel,receipt({rate_coefficient:.5}));
  expect(row.billing_multiplier).toBeCloseTo(1.056879049851296,12);
  expect(row.billing_details).toContain("分组倍率 0.75");
  expect(row.billing_details).toContain("5.6 / 4");
  expect(row.billing_multiplier_source).toBe("business");
  expect(row.stats.estimated_cost_usd).toBe(42);
  const pending = scopedChannelRate(channel,receipt({status:"history_limited",actual_cost_usd:null,observed_cost_usd:7.840308}));
  expect(pending.billing_status).toBe("provisional");
  expect(pending.billing_multiplier).toBe(row.billing_multiplier);
});

it("never promotes partial costs, attempted usage, shared totals or missing prices to complete business rates", () => {
  const p = scopedChannelRate(channel,receipt({status:"pending",matched_cost_usd:.1}));
  expect(p.billing_status).toBe("lower_bound");
  expect(sortChannels([p,channel],[{field:"multiplier",direction:"asc"}],{checks:new Map()})).toEqual([channel,p]);
  for (const stats of [{requests:0},{usage_samples:124},{official_cost_usd:0},{official_cost_usd:undefined},{official_cost_usd:NaN}]) {
    const fallback = scopedChannelRate({...channel,stats:{...channel.stats,...stats}},receipt());
    expect(fallback.billing_multiplier).toBe(.75);
    expect(fallback.billing_multiplier_source).toBe("default");
  }
  expect(scopedChannelRate(channel,receipt({actual_cost_usd:0})).billing_multiplier).toBe(0);
  expect(scopedChannelRate(channel,receipt({scope:"sub2api_business_key"})).billing_multiplier_source).toBe("advertised");
  expect(scopedChannelRate(channel,{isError:true,isPending:false,data:undefined}).billing_details).toContain("查询失败");
  expect(scopedChannelRate(channel,receipt({status:"no_records",matched_attempts:0})).billing_multiplier).toBe(1.0875);
  expect(quoteMaximum({...quote,units:{input:1,output:Infinity}})).toBeNull();
});

it("does not price 86 final requests with 28 receipts while the ccode ledger catches up", () => {
  const windowRow = {
    ...channel,
    stats: { ...channel.stats, requests: 86, usage_samples: 86, official_cost_usd: 17.2210486 },
  };
  const sample = (patch: Partial<SubChannelSpend>) => receipt({
    status: "history_limited", actual_cost_usd: null, total_attempts: 118,
    matched_attempts: 28, observed_cost_usd: 10.7448, ...patch,
  });
  const incomplete = scopedChannelRate(windowRow, sample({}));
  expect(incomplete.billing_multiplier).toBe(1.0875);
  expect(incomplete.billing_multiplier_source).toBe("advertised");
  expect(incomplete.billing_details).toContain("已匹配扣费 28 笔");
  expect(incomplete.billing_details).not.toContain("0.624");
  expect(scopedChannelRate({ ...windowRow, billing_quote: undefined }, sample({})).billing_multiplier).toBe(.75);
  const misleading = sample({ matched_attempts: 87, absent_receipt_statuses: { "200": 1 } });
  expect(scopedChannelRate(windowRow, misleading).billing_multiplier).toBe(1.0875);
  const updated = scopedChannelRate(incomplete, sample({
    matched_attempts: 86, observed_cost_usd: 18.245436, absent_receipt_statuses: { "429": 32 },
  }));
  expect(updated.billing_multiplier).toBeCloseTo(1.0594846, 7);
  expect(updated.billing_status).toBe("provisional");
  expect(sortChannels([incomplete, updated], [{ field: "multiplier", direction: "asc" }], { checks: new Map() }))
    .toEqual([updated, incomplete]);
  const partialUsage = { ...windowRow, stats: { ...windowRow.stats, usage_samples: 84 } };
  expect(scopedChannelRate(partialUsage, receipt({ status: "pending", matched_cost_usd: 8 })).billing_multiplier_source)
    .toBe("advertised");
});

it("uses the highest component in management and applies known group and site factors once", () => {
  const target = {billing:{rate:.75,source:"panel",checked_at:1,published_units:{[model]:units}}} as unknown as SubTarget;
  const rate = billingRate(target,model);
  expect(rate.rate).toBe(1.0875);
  expect(matchesBillingRateFilter(rate,"1")).toBe(false);
  expect(matchesBillingRateFilter(rate,"1.0875")).toBe(true);
  expect(billingRate({...target,rate_coefficient:.5},model).rate).toBe(.54375);
  expect(billingRate(target,"unrelated").rate).toBeNull();
  const detected = {rate:.8,observed_at:Math.floor(Date.now()/1000),units:{input:1,output:1}};
  expect(billingRate({...target,observed_rates:{[model]:detected}},model).rate).toBe(.8);
  expect(billingRate({...target,observed_rates:{[model]:{...detected,observed_at:1}}},model).rate).toBe(1.0875);
});

it("keeps estimates, receipts, incomplete history and failures in one column with a readable breakdown", async () => {
  const display = (row:Channel) => <Tooltip.Provider delayDuration={0}><table><tbody><tr>
    <ChannelMetricCells row={row} columns={["multiplier"]} actualRange={{supported:false}} />
  </tr></tbody></table></Tooltip.Provider>;
  const view = render(display(scopedChannelRate(channel,receipt())));
  const cell = screen.getByRole("cell");
  expect(cell).toHaveTextContent("1.057账");
  const user=userEvent.setup();
  await user.hover(screen.getByText("1.057"));
  expect(await screen.findByRole("tooltip")).toHaveTextContent("7.4183588");
  await user.unhover(screen.getByText("1.057"));
  view.rerender(display(scopedChannelRate(channel,receipt({status:"history_limited",observed_cost_usd:7.840308}))));
  expect(cell).toHaveTextContent("1.057暂");
  view.rerender(display(scopedChannelRate(channel,receipt({status:"pending",matched_cost_usd:7.840308}))));
  expect(cell).toHaveTextContent("≥1.057账");
  view.rerender(display(scopedChannelRate(channel,{isPending:false,isError:true,data:undefined})));
  expect(cell).toHaveTextContent("1.0875公");
  expect(screen.getAllByRole("cell")).toEqual([cell]);
});

it("keeps the group default out of the rate cell while a window with usage waits for its bill", async () => {
  const unquoted = { ...channel, billing_quote: undefined, billing_default_multiplier: 0.2 };
  const waiting = { isPending: true, isError: false, data: undefined };
  const failed = { isPending: false, isError: true, data: undefined };
  const display = (row: Channel) => <Tooltip.Provider delayDuration={0}><table><tbody><tr>
    <ChannelMetricCells row={row} columns={["multiplier"]} actualRange={{supported:false}} />
  </tr></tbody></table></Tooltip.Provider>;
  const view = render(display(scopedChannelRate(unquoted, waiting)));
  const cell = screen.getByRole("cell");
  expect(cell.textContent).toBe("核对中");
  view.rerender(display(scopedChannelRate(unquoted, failed)));
  expect(cell.textContent).toBe("未取得");
  const user = userEvent.setup();
  await user.hover(screen.getByText("未取得"));
  const tip = await screen.findByRole("tooltip");
  expect(tip).toHaveTextContent("查询失败");
  expect(tip).toHaveTextContent("默认倍率 0.2×");
  await user.unhover(screen.getByText("未取得"));
  view.rerender(display(scopedChannelRate(unquoted, receipt())));
  expect(cell.textContent).toBe("1.057账");
  view.rerender(display(scopedChannelRate(unquoted, { ...receipt(), isError: true })));
  expect(cell.textContent).toBe("1.057暂");
  view.rerender(display(scopedChannelRate({ ...unquoted, stats: emptyStats() }, waiting)));
  expect(cell.textContent).toBe("0.2默认");
  expect(screen.getAllByRole("cell")).toEqual([cell]);
});

it("shows the provisional weighted multiplier when the only missing 2xx failed without usage", async () => {
  const astra = {
    ...channel, model: "gpt-6.3-astra", upstream_model: "gpt-6.3-astra",
    billing_quote: undefined, billing_default_multiplier: 0.2,
    stats: {
      ...channel.stats, requests: 1650, usage_samples: 1589, priced_samples: 1589,
      official_cost_usd: 283.4812232, estimated_cost_usd: 283.4812232, sale_percent: 1.8,
    },
  };
  const sample = (patch: Partial<SubChannelSpend> = {}) => receipt({
    status: "history_limited", actual_cost_usd: null, observed_cost_usd: 28.53762436,
    total_attempts: 1866, matched_attempts: 1654, absent_receipt_statuses: { "200": 1 },
    unmatched_failed_2xx_without_usage: 1, ...patch,
  });
  const spend = sample();
  const row = scopedChannelRate(astra, spend);
  expect(row.billing_multiplier).toBeCloseTo(0.1006684818, 10);
  expect(row.billing_status).toBe("provisional");
  expect(row.billing_multiplier_source).toBe("business");
  render(<Tooltip.Provider delayDuration={0}><table><tbody><tr>
    <ChannelMetricCells row={row} columns={["multiplier", "profit"]} spend={spend} actualRange={{supported:false}} />
  </tr></tbody></table></Tooltip.Provider>);
  const [rate, profit] = screen.getAllByRole("cell");
  expect(rate).toHaveTextContent("0.101暂");
  expect(profit).toHaveTextContent("¥6.670744暂计18.95%");
  await userEvent.setup().hover(screen.getByText("0.101"));
  const tip = await screen.findByRole("tooltip");
  expect(tip).toHaveTextContent("分组默认倍率 0.2×");
  expect(tip).toHaveTextContent("1 次收到 HTTP 2xx 后失败");
  expect(tip).toHaveTextContent("费用仍待核对");
  expect(tip).not.toHaveTextContent("暂不计算");

  for (const patch of [
    { unmatched_failed_2xx_without_usage: undefined },
    { unmatched_failed_2xx_without_usage: 2 },
    { missing_response_statuses: { "206": 1 } },
    { matched_attempts: 1588, confirmed_unbilled_attempts: 210 },
  ]) {
    const incomplete = scopedChannelRate(astra, sample(patch));
    expect(incomplete.billing_multiplier_source).toBe("default");
    expect(incomplete.billing_multiplier).toBe(0.2);
  }
});
