import { vi, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { PriceSettings } from "./PriceSettings";
import { makeOverride, saveKeyPrice, priceScopeID, blankPrice } from "./priceScopes";
import type { PriceContext, PriceView, PriceChoice } from "./priceScopes";
import { requestRevenue } from "./ChannelProfit";
import { emptyStats } from "./analytics";

const connection = { session: "pricing", key: "", base: "", account: true };
const a = { source_id: "primary", key_id: "key-a" };
const b = { source_id: "other", key_id: "key-a" };
const choice = (s: typeof a): PriceChoice => ({
  ...s,
  id: priceScopeID(s),
  name: "调用 Key",
  prefix: "演示",
  source: s.source_id,
});
const model = "claude-sonnet-4-6";
const base = {
  ...blankPrice(model),
  source: "manual",
  input: 3,
  output: 15,
  cache_read: 0.3,
  cache_write: 3.75,
  cache_write_1h: 6,
  verified: true,
  sale_percent: 15,
};
function context(): PriceContext {
  const view: PriceView = {
    ...a,
    data: [base],
    aliases: { [model]: ["public"] },
    overrides: {},
    versions: { [model]: "abc" },
    operations: {},
    base: { [model]: base },
    read_only: false,
  };
  return {
    selected: choice(a),
    choices: [choice(a), choice(b)],
    global: [base],
    view,
    aliases: new Map(Object.entries(view.aliases)),
    refresh: vi.fn(),
    onReceipt: vi.fn(),
    showAll: false,
    setShowAll: vi.fn(),
  };
}

it("saves only explicit settings, preserves zero and supports inheritance", () => {
  const updated = { ...base, sale_percent: 0 };
  const edit = { draft: updated, baseline: base };
  expect(makeOverride(updated, edit)).toEqual({ sale_percent: 0 });
  expect(makeOverride({ ...base, charge_cache_write: false }, edit)).toEqual({ charge_cache_write: false });
  expect(makeOverride(updated, { ...edit, restore: ["sale_percent"] }, { sale_percent: 5 })).toEqual({});
  expect(
    requestRevenue(
      { ...emptyStats(), estimated_cost_usd: 9, mixed_sale_percent: true, estimated_revenue_usd: 0.325 },
      5,
    ),
  ).toBe(0.325);
  expect(
    requestRevenue(
      { ...emptyStats(), estimated_cost_usd: 9, mixed_sale_percent: true, estimated_revenue_usd: null },
      5,
    ),
  ).toBeNull();
});

it.each([true, false])(
  "reads back the original scope after an uncertain submission, committed=%s",
  async (committed) => {
    const ctx = context();
    let op = "";
    const fetcher = vi.fn(async (url: string, init: RequestInit) => {
      if (init.method === "PUT") {
        const body = JSON.parse(String(init.body));
        expect(body).toMatchObject({ ...a, model, version: "abc", override: { sale_percent: 0 } });
        op = body.operation_id;
        return new Response("", { status: 503 });
      }
      expect(url).toContain("source_id=primary&key_id=key-a");
      return Response.json({
        ...ctx.view,
        operations: { [model]: committed ? op : "unrelated" },
        overrides: { [model]: { sale_percent: 0 } },
        data: [{ ...base, sale_percent: 0 }],
      });
    });
    vi.stubGlobal("fetch", fetcher);
    const draft = { ...base, sale_percent: 0 };
    const run = saveKeyPrice(connection, ctx, draft, { draft, baseline: base, version: "abc" });
    if (committed) await expect(run).resolves.toEqual(draft);
    else await expect(run).rejects.toThrow("待确认");
    expect(ctx.onReceipt).toHaveBeenCalledTimes(committed ? 1 : 0);
    expect(fetcher).toHaveBeenCalledTimes(2);
  },
);

function open(ctx: PriceContext, price = base as ReturnType<typeof blankPrice>) {
  render(
    <PriceSettings
      connection={connection}
      loading={false}
      prices={[price]}
      context={ctx}
      onSaved={vi.fn()}
    />,
  );
  fireEvent.click(screen.getByRole("button", { name: "编辑 " + price.model }));
}
it("copies a confirmed price across sources and models while retaining the target policy", async () => {
  const ctx = context();
  const source = { ...base, model: "vendor/test", input: 7, sale_percent: 20 };
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => Response.json({ ...ctx.view, ...b, data: [source] })),
  );
  open(ctx);
  fireEvent.click(screen.getByRole("button", { name: "从已有模型填入" }));
  fireEvent.change(screen.getByLabelText("复制来源"), { target: { value: priceScopeID(b) } });
  fireEvent.click(await screen.findByText("vendor/test"));
  expect(screen.getByLabelText(model + " 输入价格")).toHaveValue(7);
  expect(screen.getByLabelText(model + " 售卖价格百分比")).toHaveValue(15);
  fireEvent.click(screen.getByText("撤销填入"));
  expect(screen.getByLabelText(model + " 输入价格")).toHaveValue(3);
});

it("prefills available fields without zeroing missing prices or overwriting a later edit", async () => {
  const ctx = context(),
    name = "vendor/extra";
  ctx.aliases.set(name, ["public"]);
  let respond!: (value: Response) => void;
  vi.stubGlobal(
    "fetch",
    vi.fn(
      () =>
        new Promise<Response>((resolve) => {
          respond = resolve;
        }),
    ),
  );
  open(ctx, blankPrice(name));
  const form = within(screen.getByRole("dialog", { name }));
  await waitFor(() => expect(respond).toBeDefined());
  fireEvent.change(form.getByLabelText(name + " 输入价格"), { target: { value: "7" } });
  respond(
    Response.json({
      model: name,
      source: "https://models.litellm.ai/",
      provider: "vendor",
      input: "1",
      output: "3",
      cache_read: "0",
      updated_at: "2026-01-01",
    }),
  );
  await waitFor(() => expect(form.getByLabelText(name + " 输出价格")).toHaveValue(3));
  expect(form.getByLabelText(name + " 输入价格")).toHaveValue(7);
  expect(form.getByLabelText(name + " 缓存读取价格")).toHaveValue(0);
  expect(form.getByLabelText(name + " 缓存写入 · 1 小时价格")).toHaveValue(null);
  expect(form.getByText("保存到此 Key")).toBeDisabled();
});

it("keeps the target's own values across repeated fills with missing fields", async () => {
  const ctx = context();
  ctx.global = [
    { ...base, model: "other-one", input: 22, cache_write_1h: 31, sale_percent: 77 },
    { ...base, model: "gpt-6.2-astra", input: 55, cache_write: 9, cache_write_1h: 9 },
  ];
  open(ctx);
  const copy = async (name: string, includeSale = false) => {
    fireEvent.click(screen.getByRole("button", { name: "从已有模型填入" }));
    fireEvent.change(screen.getByLabelText("复制来源"), { target: { value: "" } });
    if (includeSale) fireEvent.click(screen.getByLabelText("同时复制售卖比例"));
    const picker = within(screen.getByRole("dialog", { name: "填入已有价格" }));
    fireEvent.click(await picker.findByText(name));
  };
  const hour = () => screen.getByLabelText(model + " 缓存写入 · 1 小时价格");
  await copy("other-one", true);
  expect(hour()).toHaveValue(31);
  expect(screen.getByLabelText(model + " 售卖价格百分比")).toHaveValue(77);
  await copy("gpt-6.2-astra");
  expect(screen.getByLabelText(model + " 输入价格")).toHaveValue(55);
  expect(hour()).toHaveValue(6);
  expect(screen.getByLabelText(model + " 售卖价格百分比")).toHaveValue(15);
  expect(screen.getByText(/缺少1 小时缓存写/)).toBeVisible();
  await copy("gpt-6.2-astra");
  expect(hour()).toHaveValue(6);
});
it("restores the whole override without submitting to the global endpoint", async () => {
  const ctx = context();
  const price = { ...base, input: 7, sale_percent: 0 };
  ctx.view!.overrides[model] = { rates: price, sale_percent: 0 };
  const put = vi.fn(async (url, init) => {
    const body = JSON.parse(init.body);
    expect(String(url)).toMatch(/\/analytics\/v1\/key-prices$/);
    expect(body.override).toEqual({});
    expect(body.version).toBe("abc");
    return Response.json({ ...ctx.view, overrides: {}, operations: { [model]: body.operation_id } });
  });
  vi.stubGlobal("fetch", put);
  open(ctx, price);
  fireEvent.click(screen.getByText("全部恢复全局"));
  expect(screen.getByLabelText(model + " 输入价格")).toHaveValue(3);
  expect(screen.getByLabelText(model + " 售卖价格百分比")).toHaveValue(15);
  fireEvent.click(screen.getByRole("button", { name: "保存到此 Key" }));
  await waitFor(() => expect(ctx.onReceipt).toHaveBeenCalledTimes(1));
  expect(put).toHaveBeenCalledTimes(1);
});
