import { expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as Tooltip from "@radix-ui/react-tooltip";
import { LazyMotion, domAnimation, MotionConfig } from "motion/react";
import App from "./App";
import { emptyStats } from "./analytics";
import { defaultFilters, saveFilters } from "./preferences";
import { readWorkspace, workspaceHash } from "./workspaceLocation";
import { clearOverviewProfitSnapshots } from "./overviewProfitSnapshot";
import { observationGroupID } from "./routeGroupData";

it("opens the linked wallet's recharge settings without placing an order", async () => {
  const recharge: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input),location.origin);
    if (url.pathname.endsWith("/auth/me")) return Response.json({enabled:true,authenticated:true,username:"wallet-owner"});
    if (url.pathname.endsWith("/sources")) return Response.json({data:[{id:"primary",name:"primary"}]});
    if (url.pathname.endsWith("/sub2api/accounts")) return Response.json({data:["sub_a","sub_b"].map(id=>({id,name:id,base:"https://site.example",provider_kind:"newapi",targets:[]}))});
    if (url.pathname.includes("/recharge/")) {
      recharge.push((init?.method || "GET")+" "+url.pathname);
      return Response.json(url.pathname.endsWith("/settings") ? {config:{},supported:false} : {jobs:[]});
    }
    return Response.json({data:[],can_inspect_all:true,total:emptyStats(),from:100,to:200,coverage:"full"});
  }));
  history.replaceState(null,"","#view=balances&recharge=sub_b");
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  const app = render(<QueryClientProvider client={client}><MotionConfig reducedMotion="always"><LazyMotion features={domAnimation}><Tooltip.Provider><App /></Tooltip.Provider></LazyMotion></MotionConfig></QueryClientProvider>);
  try {
    const link = await screen.findByRole("link",{name:"打开原站钱包"},{timeout:6000});
    expect(link).toHaveAttribute("href","https://site.example/wallet");
    expect(screen.getByRole("link",{name:"旧版充值页"})).toHaveAttribute("href","https://site.example/console/topup");
    expect(recharge.length).toBeGreaterThan(0);
    expect(recharge.every(r => r.startsWith("GET /analytics/v1/sub2api/accounts/sub_b/recharge/"))).toBe(true);
    await userEvent.setup().click(screen.getByRole("button",{name:"关闭站点设置"}));
    await waitFor(()=>expect(screen.queryByRole("dialog")).toBeNull());
  } finally {
    app.unmount();
    client.clear();
    history.replaceState(null,"","#view=channels");
    vi.unstubAllGlobals();
  }
});

it("narrows routing groups and statistics by API Key without conflating sources", async () => {
  const model = "gpt-a";
  const sources = ["east","west"].map(id => ({id,name:id,has_storage:true}));
  const callingKeys = [
    {id:"same-key", name:"批处理",prefix:"masked",enabled:true,models:{[model]:"same"}},
    {id:"shares", name:"共享 Key",prefix:"shared",enabled:true,models:{[model]:"same"}},
    {id:"empty", name:"空 Key",prefix:"empty",enabled:false,models:{}},
  ];
  const rows = sources.flatMap(({id:source_id}) => ["first","middle","last"].map(provider => ({
    source_id,model,provider,upstream_model:model,eligible:true,reason:"eligible",endpoint:"all",stream:null,stats:emptyStats(),
  })));
  const reads:URL[] = [];
  vi.stubGlobal("fetch",vi.fn(async (input:string) => {
    const url = new URL(input,location.origin);
    const source = url.pathname.split("/sources/")[1]?.split("/")[0];
    if (url.pathname.endsWith("/auth/me")) return Response.json({enabled:true,authenticated:true,username:"group-admin"});
    if (url.pathname.endsWith("/sources")) return Response.json({data:sources});
    if (url.pathname.endsWith("/route-groups")) return Response.json({revision:"r1",writable:true,keys:source === "east" ? callingKeys : [
      {...callingKeys[0],models:{[model]:"other"}},
    ],providers:{},groups:[{
      id:"same",name:`${model}default`,model,channels:source === "east" ? ["last","first"] : ["middle"],disabled:["first"],
    },{
      id:"other",name:"backup-default",model,channels:["middle"],disabled:[],
    }]});
    if (url.pathname.endsWith("/api-keys")) return Response.json({can_inspect_all:true,data:sources.flatMap(({id}) =>
      callingKeys.filter(key => key.enabled && (!source || source === "all" || source === id) && (id === "east" || key.id === "same-key"))
        .map((key,index) => ({key_id:`${id}::${key.id}`,source_id:id,source_name:id,position:index+1,prefix:key.prefix})))});
    if (url.pathname.endsWith("/channel-metrics") || url.pathname.endsWith("/model-channels") || url.pathname.endsWith("/analytics")) {
      reads.push(url);
      const scope = url.searchParams.get("source_id") || source;
      return Response.json({data:rows.filter(row => !scope || scope === "all" || row.source_id === scope),total:emptyStats(),from:100,to:200,coverage:"full"});
    }
    return Response.json({data:[],can_inspect_all:true});
  }));
  history.replaceState(null,"","#view=channels");
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  const app = render(<QueryClientProvider client={client}><MotionConfig reducedMotion="always"><LazyMotion features={domAnimation}><Tooltip.Provider><App /></Tooltip.Provider></LazyMotion></MotionConfig></QueryClientProvider>);
  const user = userEvent.setup();
  await screen.findByRole("heading",{name:"渠道观测"},{timeout:5000});
  await user.click(document.querySelector<HTMLElement>(".channel-filter-disclosure > summary")!);
  const selector = await screen.findByRole("combobox",{name:"分组筛选"});
  const east = within(within(selector).getByRole("group",{name:"east"}));
  const west = within(within(selector).getByRole("group",{name:"west"}));
  expect(east.getByRole("option",{name:`${model} · 共享 Key、批处理`})).toHaveValue(observationGroupID("east","same"));
  expect(east.getByRole("option",{name:`backup-default · ${model}`})).toHaveValue(observationGroupID("east","other"));
  expect(west.getByRole("option",{name:`backup-default · ${model} · 批处理`})).toHaveValue(observationGroupID("west","other"));
  const keySelector = screen.getByRole("combobox",{name:"API key 筛选"});
  expect(screen.queryByLabelText("模型筛选")).toBeNull();
  const labels = () => within(screen.getByRole("region",{name:"渠道观测表"})).getAllByRole("button",{name:/^查看 .* 详情$/}).map(node => node.getAttribute("aria-label"));
  await user.selectOptions(selector,observationGroupID("east","same"));
  await waitFor(() => expect(labels()).toEqual(["查看 last gpt-a 详情","查看 first gpt-a 详情"]));
  expect(reads.some(url => url.pathname.endsWith("/analytics") && url.searchParams.get("source_id") === "east" && url.searchParams.get("model") === model && !url.searchParams.get("key_id"))).toBe(true);
  expect(readWorkspace(location.hash,true).filters?.routeGroup).toBe(observationGroupID("east","same"));
  await user.selectOptions(selector,observationGroupID("west","same"));
  await waitFor(() => expect(labels()).toEqual(["查看 middle gpt-a 详情"]));
  const groupValues = () => within(selector).getAllByRole<HTMLOptionElement>("option").map(option => option.value);
  expect(groupValues()).toHaveLength(5);
  await user.selectOptions(keySelector,"east::same-key");
  expect(selector).toHaveValue("");
  expect(groupValues()).toEqual(["",observationGroupID("east","same")]);
  await user.selectOptions(selector,observationGroupID("east","same"));
  expect(keySelector).toHaveValue("east::same-key");
  await waitFor(() => expect(labels()).toEqual(["查看 last gpt-a 详情","查看 first gpt-a 详情"]));
  expect(reads.some(url => url.pathname.endsWith("/analytics") && url.searchParams.get("source_id") === "east" && url.searchParams.get("key_id") === "same-key" && url.searchParams.get("model") === model)).toBe(true);
  expect(readWorkspace(location.hash,true).filters).toMatchObject({keyId:"east::same-key",routeGroup:observationGroupID("east","same")});
  await user.selectOptions(keySelector,"east::shares");
  expect(selector).toHaveValue(observationGroupID("east","same"));
  await user.selectOptions(keySelector,"west::same-key");
  expect(selector).toHaveValue("");
  expect(groupValues()).toEqual(["",observationGroupID("west","other")]);
  expect(within(selector).getByRole("option",{name:`backup-default · ${model}`})).toHaveValue(observationGroupID("west","other"));
  await user.selectOptions(keySelector,"east::empty");
  expect(keySelector).toHaveValue("east::empty");
  expect(within(keySelector).getByRole("option",{name:/空 Key.*已停用/})).toBeInTheDocument();
  expect(groupValues()).toEqual([""]);
  expect(within(selector).getByRole("option",{name:"此 Key 无可选分组"})).toBeInTheDocument();
  await user.selectOptions(keySelector,"");
  expect(groupValues()).toHaveLength(5);
  await user.selectOptions(keySelector,"east::shares");
  await user.selectOptions(selector,observationGroupID("east","same"));
  await user.selectOptions(keySelector,"");
  expect(selector).toHaveValue(observationGroupID("east","same"));
  await user.selectOptions(selector,"");
  await waitFor(() => expect(labels()).toHaveLength(6));
  await act(async () => {
    history.pushState(null,"",workspaceHash("channels",{...defaultFilters,keyId:"west::same-key",routeGroup:observationGroupID("east","same")}));
    dispatchEvent(new PopStateEvent("popstate"));
  });
  expect(await screen.findByText("所选 API Key 未使用此分组，请重新选择分组或清除 Key 筛选。")).toBeVisible();
  expect(screen.queryByRole("region",{name:"渠道观测表"})).toBeNull();
  await user.selectOptions(selector,observationGroupID("west","other"));
  await waitFor(() => expect(labels()).toEqual(["查看 middle gpt-a 详情"]));
  await user.selectOptions(screen.getByRole("combobox",{name:"uni-api 来源"}),"east");
  expect(keySelector).toHaveValue("");
  expect(selector).toHaveValue("");
  await waitFor(() => expect(groupValues()).toEqual(["",observationGroupID("east","other"),observationGroupID("east","same")]));
  expect(within(keySelector).queryByRole("option",{name:/west/})).toBeNull();
  app.unmount(); client.clear();
});

it.each(["sources", "route-groups", "transient", "network"] as const)("recovers a saved group after a %s read failure without querying all channels", async (failure) => {
  const model = "claude-opus-5-5";
  const routeGroup = observationGroupID("east", "opus");
  const keyId = "east::k";
  const row = {source_id:"east",model,provider:"ccode",upstream_model:model,eligible:true,reason:"eligible",endpoint:"all",stream:null,stats:emptyStats()};
  let recovered = false;
  let directoryReads = 0;
  const attempts = new Map<string, number>();
  const scopes: URL[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input:string) => {
    const url = new URL(input,location.origin);
    const path = url.pathname;
    if (failure === "network") {
      const route = ["/sources","/sub2api/channels","/api-keys","/model-channels","/analytics"].find(route => path.endsWith(route));
      if (route) {
        attempts.set(route, (attempts.get(route) || 0) + 1);
        if (attempts.get(route) === 1) {
          if (route === "/api-keys") throw new TypeError("network");
          if (route === "/model-channels") {
            return new Response(new ReadableStream({start(controller) {
              controller.error(new DOMException("timeout","TimeoutError"));
            }}));
          }
          return new Response("temporary", {status:502});
        }
      }
    }
    if (path.endsWith("/auth/me")) return Response.json({enabled:true,authenticated:true,username:"scope-recovery"});
    if (path.endsWith("/sources")) {
      if (failure === "sources" && !recovered) throw new TypeError("network");
      return Response.json({data:[{id:"east",name:"Fugue",has_storage:true}]});
    }
    if (path.endsWith("/route-groups")) {
      directoryReads++;
      if (failure === "transient" && directoryReads === 1) throw new TypeError("network");
      if (failure === "route-groups" && !recovered) return new Response("missing permission", {status:403});
      return Response.json({revision:"r1",writable:true,keys:[{id:"k",name:"0-0",prefix:"masked",enabled:true,models:{[model]:"opus"}}],
        providers:{},groups:[{id:"opus",name:model+"default",model,channels:["ccode"],disabled:[]}]});
    }
    if (path.endsWith("/api-keys")) return Response.json({can_inspect_all:true,data:[{key_id:keyId,source_id:"east",source_name:"Fugue",position:1,prefix:"masked"}]});
    if (path.endsWith("/model-channels") || path.endsWith("/channel-metrics") || path.endsWith("/analytics")) {
      scopes.push(url);
      return Response.json({data:[row,{...row,provider:"unrelated"}],total:emptyStats(),from:100,to:200,coverage:"full"});
    }
    return Response.json({data:[],can_inspect_all:true});
  }));
  history.replaceState(null,"",workspaceHash("channels",{...defaultFilters,keyId,routeGroup}));
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  const app = render(<QueryClientProvider client={client}><MotionConfig reducedMotion="always"><LazyMotion features={domAnimation}><Tooltip.Provider><App /></Tooltip.Provider></LazyMotion></MotionConfig></QueryClientProvider>);
  await screen.findByRole("heading",{name:"渠道观测"},{timeout:5000});
  if (failure === "sources" || failure === "route-groups") {
    const message = failure === "sources" ? "来源列表读取失败" : "分组目录读取失败";
    expect(await screen.findByText(message+"，已保留原筛选，请重新读取。",{}, {timeout:3000})).toBeVisible();
    expect(directoryReads).toBe(failure === "sources" ? 0 : 1);
    expect(scopes).toHaveLength(0);
    expect(screen.queryByText(/已移除|所选分组不可用/)).toBeNull();
    await userEvent.setup().click(document.querySelector<HTMLElement>(".channel-filter-disclosure > summary")!);
    const selected = screen.getByRole("combobox",{name:"API key 筛选"}) as HTMLSelectElement;
    expect(selected.value).toBe(keyId);
    expect(selected.selectedOptions[0].textContent).toContain("所选 Key · 名称未读取");
    await userEvent.setup().click(document.querySelector<HTMLElement>(".channel-filter-disclosure > summary")!);
    recovered = true;
    await userEvent.setup().click(screen.getByRole("button",{name:"重新读取"}));
  }
  expect(await screen.findByRole("button",{name:"查看 ccode "+model+" 详情"},{timeout:5000})).toBeVisible();
  expect(screen.queryByRole("button",{name:/查看 unrelated/})).toBeNull();
  expect(directoryReads).toBe(failure === "route-groups" || failure === "transient" ? 2 : 1);
  if (failure === "network") {
    await waitFor(() => expect(Object.fromEntries(attempts)).toEqual({
      "/sources":2, "/sub2api/channels":2, "/api-keys":2, "/model-channels":2, "/analytics":2,
    }), {timeout:2500});
    expect(screen.queryByText(/渠道关联读取失败/)).toBeNull();
  }
  expect(scopes.length).toBeGreaterThan(0);
  expect(scopes.every(url => url.pathname.includes("/sources/east/") || url.searchParams.get("source_id") === "east")).toBe(true);
  expect(readWorkspace(location.hash,true).filters).toMatchObject({keyId,routeGroup});
  app.unmount();
  client.clear();
});

it("recovers channel names and balances on refresh even if only billing rates remain unavailable", async () => {
  localStorage.setItem("uni-console:channel-columns:v1", JSON.stringify(["success", "balance"]));
  const provider = "sub2api-0123456789abcdef01234567";
  const channels = [{
    source_id: "primary", provider, provider_name: "网关渠道名", model: "gpt-6-luna", upstream_model: "gpt-6-luna",
    eligible: true, reason: "eligible", endpoint: "all", stream: null,
    stats: { ...emptyStats(), success: 9, failed: 1, success_rate_denominator: 10, success_rate: .9 },
  }];
  let available = false;
  vi.stubGlobal("fetch", vi.fn(async (input: string) => {
    const { pathname } = new URL(input, location.origin);
    if (pathname.endsWith("/auth/me")) return Response.json({ enabled: true, authenticated: true, username: "binding-test" });
    if (pathname.endsWith("/sources")) return Response.json({ data: [{ id: "primary", name: "Fugue", base: "https://gateway.test" }] });
    if (pathname.endsWith("/api-keys")) return Response.json({ can_inspect_all: true, data: [] });
    if (pathname.endsWith("/sub2api/channels")) {
      if (!available) return new Response("渠道关联读取失败", { status: 503 });
      return Response.json({
        data: [{ source_id: "primary", provider, account_id: "site-account", group_id: 7 }],
        labels: { primary: { [provider]: "站点渠道-未知倍率" } },
        billing_rates_unavailable: true, unavailable_sources: [],
      });
    }
    if (pathname.endsWith("/accounts/site-account/balance")) return Response.json({ amount: 12.5, status: "ok", checked_at: 100 });
    if (pathname.endsWith("/model-channels") || pathname.endsWith("/channel-metrics") || pathname.endsWith("/analytics")) {
      return Response.json({ data: channels, total: { ...emptyStats(), requests: 10 }, from: 100, to: 200, coverage: "full" });
    }
    return Response.json({ data: [], unavailable_sources: [] });
  }));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const app = render(<QueryClientProvider client={client}><MotionConfig reducedMotion="always"><LazyMotion features={domAnimation}><Tooltip.Provider><App /></Tooltip.Provider></LazyMotion></MotionConfig></QueryClientProvider>);
  await screen.findByRole("heading", { name: "渠道观测" }, { timeout: 5000 });
  const observationTable = () => within(screen.getByRole("region", { name: "渠道观测表" }));
  await waitFor(() => expect(observationTable().getByText("关联读取失败")).toBeVisible(), { timeout: 5000 });
  const table = observationTable();
  expect(table.getByText("网关渠道名")).toBeVisible();
  expect(table.getByText("90.0%")).toBeVisible();

  available = true;
  const refresh = screen.getByRole("button", { name: "刷新数据" });
  await waitFor(() => expect(refresh).toBeEnabled());
  await userEvent.setup().click(refresh);
  await waitFor(() => expect(observationTable().getByText("$12.50")).toBeVisible(), { timeout: 5000 });
  expect(observationTable().getByText("站点渠道")).toBeVisible();
  expect(observationTable().queryByText("关联读取失败")).toBeNull();
  expect(screen.getByText("部分账单倍率暂不可用。")).toBeInTheDocument();
  app.unmount();
  client.clear();
});

it("shows and refreshes channel statistics independently of slow or failed billing", async () => {
  localStorage.setItem("uni-console:channel-columns:v1", JSON.stringify(["success", "balance"]));
  saveFilters(JSON.stringify([location.origin, "billing-test"]), { ...defaultFilters, window: "24h", model: "gpt-6-luna", keyId: "primary::caller" });
  const channels = ["gpt-6-luna", "gpt-6-astra"].map(model => ({
    source_id: "primary", source_name: "Fugue", provider: "test-channel", model, upstream_model: model,
    eligible: true, reason: "eligible", endpoint: "all", stream: null,
    stats: { ...emptyStats(), success: 9, failed: 1, success_rate_denominator: 10, success_rate: .9,
      first_text: { p50_ms: 1200, p95_ms: 2000, sample_count: 9 }, estimated_cost_usd: 2 },
  }));
  let metricsReads = 0;
  const metricsModels: (string | null)[] = [];
  let finishRefresh: (() => void) | undefined;
  const bills: { url: URL; signal: AbortSignal; fail: () => void }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    const u = new URL(input, location.origin);
    if (u.pathname.endsWith("/auth/me")) return Response.json({ enabled: true, authenticated: true, username: "billing-test" });
    if (u.pathname.endsWith("/sources")) return Response.json({ data: [{ id: "primary", name: "Fugue", base: "https://gateway.test", has_storage: true }] });
    if (u.pathname.endsWith("/api-keys")) return Response.json({ can_inspect_all: true, data: [{ key_id: "primary::caller", source_id: "primary", position: 1, prefix: "masked" }] });
    if (u.pathname.endsWith("/model-channels") || u.pathname.endsWith("/channel-metrics")) return Response.json({ data: channels });
    if (u.pathname.endsWith("/sub2api/channels")) return Response.json({
      data: [], labels: {primary: {"test-channel": "渠道-2026-0.04"}},
      group_multipliers: {primary: {"test-channel": 0.12}},
      model_billing: {primary: {"test-channel": {
        "gpt-6-luna": {name: "渠道-2026-0.04", rate: 0.04, rate_source: "advertised", quote: {source:"advertised", group_rate:0.04, coefficient:1, units:{input:1,output:1.5}}},
        "gpt-6-astra": {name: "渠道-2026-未知倍率", rate: null},
      }}},
      unavailable_sources: [],
    });
    if (u.pathname.endsWith("/channel-controls")) return Response.json({ revision: "r1", instance_id: "gateway", rules: [] });
    if (u.pathname.endsWith("/analytics")) {
      // The former combined request cannot finish while billing is pending.
      if (u.searchParams.has("include_spend")) throw new Error("signal timed out");
      metricsReads++;
      metricsModels.push(u.searchParams.get("model"));
      if (metricsReads === 2) await new Promise<void>(resolve => { finishRefresh = resolve; });
      return Response.json({ data: channels.filter(row => !u.searchParams.get("model") || row.model === u.searchParams.get("model")), total: { ...emptyStats(), requests: 20 }, from: 100, to: 200 + metricsReads, coverage: "full" });
    }
    if (u.pathname.endsWith("/channel-spend")) return new Promise<Response>((resolve, reject) => {
      const signal = init!.signal!;
      bills.push({ url: u, signal, fail: () => resolve(new Response("账单核对暂不可用", { status: 503 })) });
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
    });
    return Response.json({ data: [], total: { requests: 0 }, unavailable_sources: [] });
  }));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 300000 } } });
  const app = render(<QueryClientProvider client={client}><MotionConfig reducedMotion="always"><LazyMotion features={domAnimation}><Tooltip.Provider><App /></Tooltip.Provider></LazyMotion></MotionConfig></QueryClientProvider>);
  const user = userEvent.setup();
  await screen.findByRole("heading",{name:"渠道观测"},{timeout:5000});
  const migratedTable = await screen.findByRole("table");
  expect(within(migratedTable).getAllByRole("columnheader").map(cell => cell.textContent))
    .toEqual(["渠道", "倍率", "尝试成功率", "站点余额"]);
  localStorage.removeItem("uni-console:channel-columns:v1");
  await user.click(document.querySelector<HTMLElement>(".channel-browser .workbench-disclosure:last-child summary")!);
  await user.selectOptions(screen.getByLabelText("渠道表列布局"),"all");
  const table = await screen.findByRole("table");
  const rateColumn = within(table).getByRole("columnheader", { name: "倍率" }) as HTMLTableCellElement;
  const channelRow = (await within(table).findByRole("button", { name: "查看 渠道-2026 gpt-6-luna 详情" })).closest("tr")!;
  expect(within(channelRow).getAllByRole("cell")[rateColumn.cellIndex]).toHaveTextContent(/^0\.06公$/);
  expect(within(channelRow).queryByText("渠道-2026-0.04")).not.toBeInTheDocument();
  expect(within(channelRow).queryByText("Fugue")).not.toBeInTheDocument();
  expect(within(table).getByText("90.0%")).toBeVisible();
  await waitFor(() => expect(bills).toHaveLength(1));
  expect(metricsModels).toEqual(["gpt-6-luna"]);
  expect(Object.fromEntries(bills[0].url.searchParams)).toMatchObject({ source_id: "primary", key_id: "caller", model: "gpt-6-luna", from: "100", to: "201" });
  expect(screen.queryByText("暂时无法读取渠道")).not.toBeInTheDocument();

  await user.click(screen.getByRole("button", { name: "刷新数据" }));
  await waitFor(() => expect(bills[0].signal.aborted).toBe(true));
  expect(within(screen.getByRole("table")).getByText("90.0%")).toBeVisible();
  expect(bills).toHaveLength(1);
  await act(async () => finishRefresh!());
  await waitFor(() => expect(bills).toHaveLength(2));
  expect(bills[1].url.searchParams.get("to")).toBe("202");
  await act(async () => bills[1].fail());
  await screen.findByText("查询失败");
  expect(within(screen.getByRole("table")).getByText("90.0%")).toBeVisible();
  expect(screen.queryByText("暂时无法读取渠道")).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "刷新数据" })).toBeEnabled();

  await user.selectOptions(screen.getByLabelText("模型筛选"), "gpt-6-astra");
  await waitFor(() => expect(bills).toHaveLength(3));
  expect(metricsReads).toBe(3);
  const unknownRow = (await screen.findByRole("button", { name: "查看 渠道-2026 gpt-6-astra 详情" })).closest("tr")!;
  expect(within(unknownRow).getAllByRole("cell")[rateColumn.cellIndex]).toHaveTextContent(/^0\.12默认$/);
  await act(async () => bills[2].fail());
  expect(within(unknownRow).getAllByRole("cell")[rateColumn.cellIndex]).toHaveTextContent(/^0\.12默认$/);
  expect(metricsModels).toEqual(["gpt-6-luna", "gpt-6-luna", "gpt-6-astra"]);
  expect(bills[2].url.searchParams.get("model")).toBe("gpt-6-astra");
  expect(bills[2].url.searchParams.get("to")).toBe("203");
  expect(screen.getByRole("option", { name: "gpt-6-luna" })).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "总览" }));
  await waitFor(() => expect(metricsReads).toBe(4));
  expect(metricsModels[3]).toBeNull();
  app.unmount();
  client.clear();
});

it("limits billing and source labels to the filtered scope", async () => {
  saveFilters(JSON.stringify([location.origin, "provider-scope-test"]), { ...defaultFilters, window: "24h", model: "gpt-6-luna", search: "needle-channel" });
  const sources = [
    { id: "primary", name: "Fugue", base: "https://gateway.test", has_storage: true },
    { id: "backup", name: "备用", base: "https://backup.test", has_storage: true },
  ];
  const channels = ["needle-channel", "unrelated-channel"].map((provider, index) => ({
    source_id: sources[index].id, source_name: sources[index].name, provider, model: "gpt-6-luna", upstream_model: "gpt-6-luna",
    eligible: true, reason: "eligible", endpoint: "all", stream: null,
    stats: { ...emptyStats(), success: 9, failed: 1, success_rate_denominator: 10, success_rate: .9 },
  }));
  const bills: URL[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string) => {
    const u = new URL(input, location.origin);
    if (u.pathname.endsWith("/auth/me")) return Response.json({ enabled: true, authenticated: true, username: "provider-scope-test" });
    if (u.pathname.endsWith("/sources")) return Response.json({ data: sources });
    if (u.pathname.endsWith("/api-keys")) return Response.json({ can_inspect_all: true, data: [{ key_id: "primary::caller", source_id: "primary", position: 1, prefix: "masked" }] });
    if (u.pathname.endsWith("/model-channels") || u.pathname.endsWith("/channel-metrics")) return Response.json({ data: channels });
    if (u.pathname.endsWith("/channel-controls")) return Response.json({ revision: "r1", instance_id: "gateway", rules: [] });
    if (u.pathname.endsWith("/analytics")) return Response.json({ data: channels, total: { ...emptyStats(), requests: 20 }, from: 100, to: 200, coverage: "full" });
    if (u.pathname.endsWith("/channel-spend")) {
      bills.push(u);
      return Response.json({ data: channels.filter(c => !u.searchParams.get("provider") || c.provider === u.searchParams.get("provider")).map(c => ({ ...c, status: "complete", scope: "matched_requests", from: 100, to: 200, actual_cost_usd: c.provider === "needle-channel" ? 1 : 2 })) });
    }
    return Response.json({ data: [], total: { requests: 0 }, unavailable_sources: [] });
  }));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const app = render(<QueryClientProvider client={client}><MotionConfig reducedMotion="always"><LazyMotion features={domAnimation}><Tooltip.Provider><App /></Tooltip.Provider></LazyMotion></MotionConfig></QueryClientProvider>);
  const user = userEvent.setup();
  await screen.findByRole("heading",{name:"渠道观测"},{timeout:5000});
  await user.click(document.querySelector<HTMLElement>(".channel-browser .workbench-disclosure:last-child summary")!);
  await user.selectOptions(screen.getByLabelText("渠道表列布局"),"all");
  await waitFor(() => expect(bills).toHaveLength(1));
  expect(bills[0].searchParams.get("provider")).toBe("needle-channel");
  expect(await screen.findByText("$1.00")).toBeVisible();
  const table = within(screen.getByRole("table"));
  expect(table.queryByText("Fugue")).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "清除搜索" }));
  await waitFor(() => expect(bills).toHaveLength(2));
  expect(bills[1].searchParams.has("provider")).toBe(false);
  expect(await screen.findByText("$2.00")).toBeVisible();
  expect(table.getByText("Fugue")).toBeVisible();
  expect(table.getByText("备用")).toBeVisible();
  const reads = bills.length;
  await user.type(screen.getByRole("textbox", { name: "搜索渠道或模型" }), "nonexistent-provider");
  await screen.findByText("没有匹配的渠道");
  expect(bills).toHaveLength(reads);
  app.unmount();
  client.clear();
});

it("opens the exact source, channel and model from the profit rankings", async () => {
  const overview = { ...defaultFilters, keyId: "primary::caller", window: "7d", endpoint: "/v1/responses", stream: "true" };
  history.replaceState(null, "", workspaceHash("overview", overview));
  saveFilters(JSON.stringify([location.origin, "profit-ranking-test"]), { ...defaultFilters, search: "old unrelated search" });
  const makeChannel = (provider: string, model: string, source_id = "primary") => ({
    provider, model, source_id, source_name: source_id === "primary" ? "Fugue" : "备用",
    upstream_model: model, eligible: true, reason: "eligible", endpoint: "all", stream: null,
    stats: { ...emptyStats(), started: 1, requests: 1, usage_samples: 1, priced_samples: 1,
      estimated_cost_usd: 100, sale_percent: 10 },
  });
  const a = makeChannel("target", "gpt-a"), b = makeChannel("target", "gpt-b");
  const similarlyNamed = makeChannel("target-backup", "gpt-b");
  const otherSource = makeChannel("target", "gpt-b", "backup");
  const historical = makeChannel("retired", "gpt-retired");
  const catalog = [a, b, similarlyNamed, otherSource];
  const historyRows = [a, b, similarlyNamed, historical];
  vi.stubGlobal("fetch", vi.fn(async (input: string) => {
    const url = new URL(input, location.origin);
    const { pathname, searchParams } = url;
    if (pathname.endsWith("/auth/me")) return Response.json({ enabled: true, authenticated: true, username: "profit-ranking-test" });
    if (pathname.endsWith("/sources")) return Response.json({ data: ["primary", "backup"].map(id => ({id, name:id, base:`https://${id}.test`, has_storage:true})) });
    if (pathname.endsWith("/api-keys")) return Response.json({ can_inspect_all: true, data: [{ key_id: "primary::caller", source_id: "primary", position: 1, prefix: "masked" }] });
    if (pathname.endsWith("/model-channels") || pathname.endsWith("/channel-metrics")) return Response.json({ data: catalog });
    if (pathname.endsWith("/analytics")) return Response.json({ data: historyRows.filter(row => !searchParams.get("model") || row.model === searchParams.get("model")),
      total: { ...emptyStats(), requests: 4 }, from: 100, to: 200, coverage: "full" });
    if (pathname.endsWith("/channel-spend")) return Response.json({ data: historyRows.map((row, i) => ({ ...row,
      status: "complete", scope: "matched_requests", actual_cost_usd: i === 2 ? 19 : 100 + i, from: 100, to: 200 })) });
    return Response.json({ data: [], unavailable_sources: [] });
  }));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const app = render(<QueryClientProvider client={client}><MotionConfig reducedMotion="always"><LazyMotion features={domAnimation}><Tooltip.Provider><App /></Tooltip.Provider></LazyMotion></MotionConfig></QueryClientProvider>);
  const user = userEvent.setup();
  try {
    const losses = within(await screen.findByRole("region", { name: "亏损渠道 TOP 8" }));
    expect(await losses.findByRole("button", {name: "在渠道观测筛选 target · gpt-a"})).toBeVisible();
    await user.click(losses.getByRole("button", {name: "在渠道观测筛选 target · gpt-b"}));
    const expected = { ...overview, sourceId: "primary", provider: "target", model: "gpt-b" };
    expect(readWorkspace(location.hash, true)).toMatchObject({ view: "channels", detail: null, filters: expected });
    const table = within(await screen.findByRole("region", { name: "渠道观测表" }));
    expect(table.getAllByRole("row")).toHaveLength(2);
    expect(table.getByRole("button", { name: "查看 target gpt-b 详情" })).toBeVisible();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "清除渠道筛选" }));
    expect(table.getByRole("button", { name: "查看 target-backup gpt-b 详情" })).toBeVisible();
    expect(readWorkspace(location.hash,true).filters).toEqual({ ...expected, provider: "" });

    await act(async () => history.back());
    const returned = await screen.findByRole("button", { name: "在渠道观测筛选 retired · gpt-retired" });
    expect(readWorkspace(location.hash, true).filters).toEqual(overview);
    await user.click(returned);
    expect(await screen.findByText(/当前配置或所选 API Key 中没有此渠道与模型/)).toBeVisible();
    expect(screen.queryByRole("region", {name: "渠道观测表"})).not.toBeInTheDocument();
    expect(screen.getByRole("button", {name: "清除渠道筛选"})).toHaveTextContent("retired · gpt-retired");
    await act(async () => history.back());
    await screen.findByRole("heading", { name: "总览" });
    await act(async () => history.forward());
    await screen.findByText(/当前配置或所选 API Key 中没有此渠道与模型/);
    expect(readWorkspace(location.hash,true).filters).toMatchObject({ sourceId: "primary", provider: "retired", model: "gpt-retired" });
  } finally {
    app.unmount();
    client.clear();
    history.replaceState(null, "", "/");
  }
});

it("retains a scope's profit and rankings across reload and failed checks, then replaces both with a labeled partial result", async () => {
  history.replaceState(null, "", workspaceHash("overview", defaultFilters));
  const make = (provider: string) => ({ provider, model: "gpt-a", upstream_model: "gpt-a", source_id: "primary",
    eligible: true, reason: "eligible", endpoint: "all", stream: null,
    stats: { ...emptyStats(), started: 1, requests: 1, usage_samples: 1, priced_samples: 1,
      estimated_cost_usd: 100, sale_percent: 10 } });
  const rows = [make("only-old-gain"), make("only-new-gain")];
  let release: ((value: Response) => void) | undefined;
  let next = 200;
  let defer = false;
  const pending = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (input: string) => {
    const {pathname, searchParams} = new URL(input, location.origin);
    if (pathname.endsWith("/auth/me")) return Response.json({enabled: true, authenticated: true, username: "retained-profit-test"});
    if (pathname.endsWith("/sources")) return Response.json({data: [{id: "primary", name: "Fugue", base: "https://primary.test", has_storage: true}]});
    if (pathname.endsWith("/api-keys")) return Response.json({can_inspect_all: true, data: []});
    if (pathname.endsWith("/analytics")) return Response.json({data: rows, total: emptyStats(), from: 100, to: next, coverage: "full"});
    if (pathname.endsWith("/model-channels") || pathname.endsWith("/channel-metrics")) return Response.json({data: rows});
    if (pathname.endsWith("/channel-spend")) {
      pending(searchParams.get("to"));
      if (defer) return new Promise<Response>(resolve => { release = resolve; });
      return Response.json({data: rows.map((row, index) => ({...row, scope: "matched_requests", status: "complete",
        actual_cost_usd: index ? 80 : 1, from: 100, to: next}))});
    }
    return Response.json({data: [], unavailable_sources: []});
  }));
  function mount() {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const app = render(<QueryClientProvider client={client}><MotionConfig reducedMotion="always"><LazyMotion features={domAnimation}><Tooltip.Provider><App /></Tooltip.Provider></LazyMotion></MotionConfig></QueryClientProvider>);
    return () => { app.unmount(); client.clear(); };
  }
  const user = userEvent.setup();
  const gain = (name: string) => within(screen.getByRole("region", { name: "盈利渠道 TOP 8" }))
    .getByRole("button", { name: `在渠道观测筛选 ${name} · gpt-a` });
  const amount = () => screen.getByText("利润总额").closest(".metric-card")!.querySelector(".metric-card-number")!.textContent;
  let unmount = mount();
  try {
    await waitFor(() => expect(gain("only-old-gain")).toBeVisible());
    const oldAmount = amount();
    expect(oldAmount).not.toBe("—");
    expect(pending).toHaveBeenCalledTimes(1);
    unmount();

    defer = true;
    next++;
    unmount = mount(); // New QueryClient, as on a full page reload.
    expect(await screen.findByText("上次结果 · 核对中")).toHaveAttribute("title", expect.stringContaining("统计截至"));
    expect(amount()).toBe(oldAmount);
    expect(gain("only-old-gain")).toBeVisible();
    await waitFor(() => expect(pending).toHaveBeenLastCalledWith("201"));
    await act(async () => release?.(new Response("暂不能查账", {status: 503})));
    expect(await screen.findByText("上次结果 · 未能更新")).toBeVisible();
    expect(amount()).toBe(oldAmount);
    expect(gain("only-old-gain")).toBeVisible();

    next++;
    await user.click(screen.getByRole("button", {name: "刷新数据"}));
    expect(await screen.findByText("上次结果 · 核对中")).toBeVisible();
    await waitFor(() => expect(pending).toHaveBeenLastCalledWith("202"));
    await act(async () => release?.(Response.json({data: [
      {...rows[0], scope: "matched_requests", status: "error", sync_error: true, actual_cost_usd: null, from: 100, to: next},
      {...rows[1], scope: "matched_requests", status: "complete", actual_cost_usd: 2, from: 100, to: next},
    ]})));
    expect(await screen.findByText("读取不完整 · 1/2 渠道")).toBeVisible();
    expect(amount()).not.toBe(oldAmount);
    expect(gain("only-new-gain")).toBeVisible();
    expect(screen.queryByRole("button", {name: /筛选 only-old-gain/})).not.toBeInTheDocument();

    next++;
    await user.selectOptions(screen.getByRole("combobox", {name: "总览时间范围"}), "1h");
    await waitFor(() => expect(pending).toHaveBeenLastCalledWith("203"));
    await waitFor(() => expect(amount()).toBe("—"));
    expect(screen.queryByRole("button", {name: /筛选 only-new-gain/})).not.toBeInTheDocument();
    expect(screen.queryByText(/上次结果/)).not.toBeInTheDocument();
  } finally {
    unmount();
    clearOverviewProfitSnapshots();
    history.replaceState(null, "", "/");
    vi.unstubAllGlobals();
  }
});

it("loads the Astra table before optional reads on first paint and manual refresh", async () => {
  const model = "gpt-6.3-astra";
  const row = {source_id:"east",provider:"one",model,upstream_model:model,eligible:true,reason:"eligible",endpoint:"all",stream:null,stats:emptyStats()};
  const reads:string[] = [];
  const histories:((value:Response)=>void)[] = [];
  const result = () => Response.json({data:[row],total:emptyStats(),from:100,to:200,coverage:"full"});
  vi.stubGlobal("fetch",vi.fn(async(input:string) => {
    const url = new URL(input,location.origin);
    const route = url.pathname.split("/").pop()!;
    reads.push(route);
    if (route === "me") return Response.json({enabled:true,authenticated:true,username:"priority"});
    if (route === "sources") return Response.json({data:[{id:"east",name:"east"}]});
    if (route === "api-keys") return Response.json({can_inspect_all:true,data:[]});
    if (route === "analytics") return new Promise<Response>(resolve => histories.push(resolve));
    if (route === "model-channels" || route === "channel-metrics") return result();
    if (route === "model-fingerprints") return Response.json({summary:true,data:[],supported_models:[model]});
    if (route === "route-groups") return Response.json({keys:[],groups:[],providers:{}});
    return Response.json({data:[],unavailable_sources:[]});
  }));
  history.replaceState(null,"",workspaceHash("channels",{...defaultFilters,sourceId:"east",model}));
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  const app = render(<QueryClientProvider client={client}><MotionConfig reducedMotion="always"><LazyMotion features={domAnimation}><Tooltip.Provider><App /></Tooltip.Provider></LazyMotion></MotionConfig></QueryClientProvider>);
  const details = ["channel-checks","quality-summary","model-fingerprints",model,"channel-management","channels"];
  for (const round of [0,1]) {
    if (round) {
      reads.length = 0;
      await userEvent.setup().click(screen.getByRole("button",{name:"刷新数据"}));
      expect(screen.getByRole("table")).toBeVisible();
    }
    await waitFor(()=>expect(histories).toHaveLength(1),{timeout:5000});
    expect(reads).toContain("model-channels");
    expect(reads.filter(name => details.includes(name))).toEqual([]);
    await act(async()=>histories.shift()!(result()));
    await waitFor(()=>expect(reads).toContain("model-fingerprints"));
    expect(reads).toContain(model);
    expect(reads).not.toContain("channel-checks");
    expect(reads).not.toContain("quality-summary");
    expect(screen.getByRole("table")).toBeVisible();
  }
  app.unmount(); client.clear();
});
