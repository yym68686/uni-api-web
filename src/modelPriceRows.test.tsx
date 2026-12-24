import { expect, it, vi } from "vitest";
import { render, screen, fireEvent, within, waitFor } from "@testing-library/react";
import { PriceSettings } from "./PriceSettings";
import { MODEL_PRICE_CATALOG } from "./modelPrices";
import { globalModelPrices, modelRows, priceScopeID, type PriceContext, type PriceView } from "./priceScopes";

const scope = { source_id: "source", key_id: "key" };
const selected = { ...scope, id: priceScopeID(scope), source: "来源", name: "测试", prefix: "demo" };
const model = "deepseek-v4.1-flash-1214";
const first = model + "-abliterated",
  fast = first + "-fast";
const price = { ...MODEL_PRICE_CATALOG.find((p) => p.model === model)!, sale_percent: 2.5 };
const routes = [
  { model: first, upstream_model: model },
  { model: fast, upstream_model: model },
  { model: fast, upstream_model: model },
];
const raw = (): PriceView => ({
  ...scope,
  base: { [model]: price },
  data: [{ ...price, sale_percent: 75 }],
  overrides: { [model]: { sale_percent: 75 } },
  requested: {},
  versions: { [model]: "base-version" },
  operations: {},
  aliases: { [model]: [first, fast] },
  upstreams: { [first]: [model], [fast]: [fast] },
  read_only: false,
});
const connection = { base: "", key: "", session: "test", account: true };
function renderRows(view: PriceView) {
  const context: PriceContext = {
    exact: true,
    selected,
    choices: [selected],
    global: [price],
    view,
    aliases: new Map(Object.entries(view.aliases)),
    onReceipt: vi.fn(),
    refresh: vi.fn(),
    showAll: false,
    setShowAll: vi.fn(),
  };
  render(
    <PriceSettings
      connection={connection}
      loading={false}
      prices={view.data}
      context={context}
      onSaved={vi.fn()}
    />,
  );
  return context;
}
it("shows the two complete public names once, saves only the requested suffix and keeps the original family price", async () => {
  const view = modelRows(raw(), routes);
  const ctx = renderRows(view);
  expect(screen.getAllByRole("button", { name: /^编辑 / })).toHaveLength(2);
  expect(screen.queryByRole("button", { name: "编辑 " + model })).toBeNull();
  const button = (id: string) => screen.getByRole("button", { name: "编辑 " + id });
  for (const id of [first, fast]) {
    const row = within(button(id).closest("tr")!);
    expect(row.getByText("75%")).toBeVisible();
    expect(row.getByText("$0.3")).toBeVisible();
  }
  fireEvent.click(button(fast));
  const dialog = within(screen.getByRole("dialog", { name: fast }));
  expect(dialog.queryByLabelText(fast + " 缓存写入 · 1 小时价格")).toBeNull();
  const fetcher = vi.fn(async (_url, init) => {
    const body = JSON.parse(init.body);
    return Response.json({
      ...raw(),
      operations: { [fast]: body.operation_id },
      requested: { [fast]: body.override },
    });
  });
  vi.stubGlobal("fetch", fetcher);
  fireEvent.change(dialog.getByLabelText(fast + " 售卖价格百分比"), { target: { value: "0" } });
  fireEvent.click(dialog.getByText("保存到此 Key"));
  await waitFor(() => expect(ctx.onReceipt).toHaveBeenCalledOnce());
  expect(JSON.parse(fetcher.mock.calls[0][1].body)).toMatchObject({
    ...scope,
    model: fast,
    exact: true,
    reference: model,
    reference_version: "base-version",
    version: "",
    override: { sale_percent: 0 },
  });
  const after = modelRows(vi.mocked(ctx.onReceipt).mock.calls[0][0], routes);
  expect(after.data.find((p) => p.model === fast)?.sale_percent).toBe(0);
  expect(after.data.find((p) => p.model === first)?.sale_percent).toBe(75);
});
it("resolves individual rows on refresh, copy and global reset without borrowing sibling overrides", () => {
  const view = raw();
  view.requested = { [model]: { sale_percent: 30 }, [fast]: {}, [first]: { sale_percent: 100 } };
  const resolved = modelRows(view);
  const get = (name: string) => resolved.data.find((p) => p.model === name);
  expect(get(fast)).toMatchObject({ model: fast, sale_percent: 2.5, input: 0.3 });
  expect(get(first)).toMatchObject({ sale_percent: 100 });
  expect(get(model)).toMatchObject({ sale_percent: 30 });
  expect(resolved.overrides[fast]).toBeUndefined();
});
it("keeps historical names and a single name served by multiple upstreams distinct", () => {
  const view = raw();
  view.upstreams = { alias: [model, "other"], [fast]: [model] };
  const resolved = modelRows(view, [{ model: first, upstream_model: model }]);
  expect(Object.keys(resolved.aliases).sort()).toEqual([first, fast, "alias"].sort());
  expect(resolved.varying?.has("alias")).toBe(true);
  view.requested = { alias: { sale_percent: 28 } };
  const changed = modelRows(view);
  expect(changed.varying?.get("alias")?.has("input")).toBe(true);
  expect(changed.varying?.get("alias")?.has("sale_percent")).toBe(false);
  expect(changed.data.find((p) => p.model === "alias")?.sale_percent).toBe(28);
  expect(resolved.data.filter((p) => p.model === "alias")).toHaveLength(1);
  expect(resolved.data.find((p) => p.model === first)?.sale_percent).toBe(75);
});
it("shows inherited global suffix rates and allows explicitly editing a complete global ID", () => {
  const stale = { ...price, model: fast, input: 9, source: "fact-discovered" };
  expect(globalModelPrices([price, stale])[1]).toMatchObject({ model: fast, input: 0.3 });
  expect(globalModelPrices([price, { ...stale, source: "manual-exact" }])[1]).toMatchObject({
    model: fast,
    input: 9,
  });
  const ctx: PriceContext = {
    exact: true,
    choices: [],
    global: [price],
    aliases: new Map(),
    onReceipt: vi.fn(),
    refresh: vi.fn(),
    showAll: false,
    setShowAll: vi.fn(),
  };
  render(
    <PriceSettings
      connection={connection}
      loading={false}
      prices={[price]}
      context={ctx}
      onSaved={vi.fn()}
    />,
  );
  fireEvent.change(screen.getByLabelText("搜索模型价格"), { target: { value: fast } });
  fireEvent.click(screen.getByText("为此 ID 添加价格"));
  expect(screen.getByRole("dialog", { name: fast })).toBeVisible();
  expect(screen.getByLabelText(fast + " 输入价格")).toHaveValue(0.3);
});
