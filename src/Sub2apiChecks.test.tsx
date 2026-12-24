import { afterEach, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as Tooltip from "@radix-ui/react-tooltip";
import { Sub2apiChecks, groupQualityResult } from "./Sub2apiChecks";
import type { SubAccount } from "./Sub2apiChecks";
import { SUB_MODELS, saveSubModels, loadSubModels } from "./sub2apiModels";
import type { SubUsage } from "./sub2apiPriceCheck";
import { installManagementPageFixture } from "../tests/managementPageFixture";
import { availabilityCounts, importModelLabel } from "./sub2apiResults";

afterEach(() => vi.unstubAllGlobals());
it("keeps partial source availability out of the channel management banner", async () => {
  vi.stubGlobal("fetch", vi.fn(async (input: string) => Response.json({
    data: input.endsWith("/accounts") ? fixtures() : [],
    labels: {},
    unavailable_sources: ["DigitalOcean"],
    unavailable_keys: [],
  })));
  mount("offline-source-banner");
  await screen.findAllByText("same-group", { selector: "strong" });
  expect(screen.queryByText(/渠道列表暂不完整/)).not.toBeInTheDocument();
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
});
async function openSites() {
  const selector = within(screen.getByRole("navigation", {name: "管理视图"}));
  const button = selector.getByRole("button", {name: "站点账号"});
  if (button.getAttribute("aria-current") !== "true") await userEvent.click(button);
}
async function openChannels() {
  const selector = within(screen.getByRole("navigation", {name: "管理视图"}));
  const button = selector.getByRole("button", {name: "渠道"});
  if (button.getAttribute("aria-current") !== "true") await userEvent.click(button);
}

const managementColumnStorage = "uni-console:management-columns:v1";
function mount(user = "account", client = new QueryClient({ defaultOptions: { queries: { retry: false } } }), defaultColumns = false) {
  // Workflow tests use an expanded view so diagnostic actions are visible.
  if (!defaultColumns && !localStorage.getItem(managementColumnStorage)) {
    localStorage.setItem(managementColumnStorage, JSON.stringify(["model", "platform", "rate", "availability", "latency", "fingerprint", "protocol", "match", "price", "quality", "compaction", "tool-use", "diagnostics", "checked", "batch"]));
  }
  installManagementPageFixture(user);
  return render(
    <QueryClientProvider client={client}>
      <Tooltip.Provider>
        <Sub2apiChecks user={user} />
      </Tooltip.Provider>
    </QueryClientProvider>,
  );
}
const fixtureUnits = Object.fromEntries(SUB_MODELS.map(model => [model, { input: 1, output: 1 }]));

function fixtures(): SubAccount[] {
  return ["one", "two"].map((id) => ({
    id,
    name: id,
    base: `https://${id}.test`,
    email: `${id}@test.com`,
    state: "idle",
    message: "",
    synced_at: 1,
    targets: [
      {
        group_id: 1,
        name: "same-group",
        platform: "openai",
        channel: "same-channel",
        rate: 0.01,
        billing: { rate: 0.01, source: "key", checked_at: 1, published_units: fixtureUnits },
        key_id: 42,
        active: true,
        state: "done",
        message: "",
        result: {
          model: "gpt-6-astra",
          checked_at: 1,
          verdict: id === "one" ? "pass" : "fail",
          availability: {
            status: "success",
            protocol: "responses",
            text: "test",
            ttft_ms: id === "one" ? 1000 : 6500,
            response_created_ms: id === "one" ? 1000 : 6500,
            duration_ms: 8000,
          },
          quality: {
            status: "success",
            text: id === "one" ? "未知" : "2024-06",
            ttft_ms: 123,
            response_created_ms: 123,
            duration_ms: 456,
          },
        },
      },
    ],
  }));
}

it("shows rate and fingerprint by default and keeps checked columns and their order after a remount", async () => {
  const data = fixtures();
  data[0].targets[0].billing!.rate = 0;
  vi.stubGlobal("fetch", vi.fn(async (input: string) => Response.json({
    data: input.endsWith("/accounts") ? data : [],
  })));
  const user = userEvent.setup();
  const first = mount("management-columns", undefined, true);
  const table = await screen.findByRole("table");
  const labels = () => within(screen.getByRole("table")).getAllByRole("columnheader").map(header => header.textContent?.trim());
  const fingerprintHeading = "模型指纹 概率";
  expect(labels()).toEqual(["渠道 / 站点", "平台 / key", "倍率", "可用性", "首字延迟", fingerprintHeading, "最近检测", "批量检测", "操作"]);
  const rateValues = [...table.querySelectorAll("tbody td[data-column='rate']")].map(cell => cell.textContent);
  expect(rateValues).toEqual(["0公", "0.01公"]);
  const openColumns = async () => {
    await user.click(screen.getByText("筛选", {selector:"summary"}));
    await user.click(screen.getByRole("button", {name:"数据列"}));
  };
  await openColumns();
  await user.click(screen.getByRole("button", {name:"上移倍率列"}));
  await user.click(screen.getByRole("checkbox", {name:"模型指纹"}));
  await user.click(screen.getByRole("checkbox", {name:"模型匹配"}));
  expect(labels().slice(0, 3)).toEqual(["渠道 / 站点", "倍率", "平台 / key"]);
  expect(labels()).not.toContain(fingerprintHeading);
  expect(labels().at(-2)).toBe("模型匹配");
  expect(table.querySelector("tbody td:nth-child(2)")).toHaveAttribute("data-column", "rate");
  first.unmount();
  mount("management-columns", undefined, true);
  await screen.findByRole("table");
  expect(labels().slice(0, 3)).toEqual(["渠道 / 站点", "倍率", "平台 / key"]);
  expect(labels()).not.toContain(fingerprintHeading);
  await openColumns();
  await user.click(screen.getByRole("button", {name:"恢复默认列"}));
  expect(labels()).toContain(fingerprintHeading);
  expect(labels()).not.toContain("模型匹配");
});

it("offers settings for idle and running accounts without starting sync or detection", async () => {
  const data=fixtures(); data[1].state="running";
  const fetch=vi.fn(async(input:string,init?:RequestInit)=>{
    if(init?.method==="PATCH") { data[0].rate_coefficient=0.1; data[0].targets[0].rate_coefficient=0.1; return Response.json({rate_coefficient:0.1}); }
    return Response.json({data:input.endsWith("/accounts")?data:[],labels:{},unavailable_sources:[]});
  });
  vi.stubGlobal("fetch",fetch);
  mount("site-account-settings");
  const user=userEvent.setup();
  await openSites();
  await screen.findByRole("button",{name:"设置站点 one"});
  expect(screen.getByRole("button",{name:"设置站点 two"})).toBeEnabled();
  await user.click(screen.getByRole("button",{name:"设置站点 one"}));
  const coefficient=await screen.findByRole("spinbutton",{name:"倍率系数"});
  const dialog=screen.getByRole("dialog");
  await user.clear(coefficient);
  await user.type(within(dialog).getByRole("spinbutton"),"0.1");
  await user.click(within(dialog).getByRole("button",{name:"保存设置"}));
  await waitFor(()=>expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  await openChannels();
  await waitFor(()=>expect(screen.getByText("0.001")).toBeVisible());
  expect(fetch.mock.calls.filter(([,init])=>init?.method&&init.method!=="GET").map(([url,init])=>[new URL(url).pathname,init?.method])).toEqual([["/analytics/v1/sub2api/accounts/one/settings","PATCH"]]);
});

it("excludes any comma-separated channel name match, preserves site-name matches, and saves and resets the filter", async () => {
  const data = fixtures();
  data[0].targets[0].name = "Claude KiRo proxy";
  data[0].targets.push({ ...data[0].targets[0], group_id: 2, name: "Grok Ultra" });
  data[1].name = "Kiro site";
  data[1].targets[0].name = "Safe channel";
  vi.stubGlobal("fetch", vi.fn(async (input: string) => Response.json({data: input.endsWith("/accounts") ? data : [], labels:{}, unavailable_sources:[]})));
  const user = userEvent.setup();
  let view = mount("exclude-channel-name");
  await screen.findByText("Claude KiRo proxy", {selector:"strong"});
  fireEvent.change(screen.getByRole("textbox", {name:"排除渠道名"}), {target:{value:"kiro,grok"}});
  expect(await screen.findByRole("button", {name:"降智检测 · 1 个渠道"})).toBeEnabled();
  expect(screen.queryByText("Claude KiRo proxy", {selector:"strong"})).not.toBeInTheDocument();
  expect(screen.queryByText("Grok Ultra", {selector:"strong"})).not.toBeInTheDocument();
  expect(screen.getByText("Safe channel", {selector:"strong"})).toBeVisible();
  view.unmount();
  view = mount("exclude-channel-name");
  expect(screen.getByRole("textbox", {name:"排除渠道名"})).toHaveValue("kiro,grok");
  await screen.findByText("Safe channel", {selector:"strong"});
  expect(screen.getByRole("button", {name:"降智检测 · 1 个渠道"})).toBeEnabled();
  fireEvent.change(screen.getByRole("textbox", {name:"排除渠道名"}), {target:{value:" KIRO ， , safe,"}});
  expect(await screen.findByText("Grok Ultra", {selector:"strong"})).toBeVisible();
  expect(screen.getByRole("button", {name:"降智检测 · 1 个渠道"})).toBeEnabled();
  await user.click(screen.getByRole("button", {name:"重置筛选"}));
  expect(screen.getByRole("textbox", {name:"排除渠道名"})).toHaveValue("");
  await screen.findByText("Claude KiRo proxy", {selector:"strong"});
  expect(screen.getByRole("button", {name:"降智检测 · 3 个渠道"})).toBeEnabled();
});

it("filters joined routes independently of the selected model and opens optimization for the filtered scope", async () => {
  const data=fixtures();
  data[0].targets[0].result!.availability.model_match="match";
  data[1].targets[0].result!.availability.model_match="mismatch";
  const installed={account_id:"one",group_id:1,source_id:"primary",source_name:"Fugue",api_key_id:"key",key_position:1,provider:"import-one",name:"one-0.01",models:["gpt-5.5"],positions:{"gpt-5.5":1},revision:"r1",manageable:true};
  const calls:string[]=[];
  vi.stubGlobal("fetch",vi.fn(async(input:string,init?:RequestInit)=>{
    calls.push(init?.method||"GET");
    if(input.endsWith("/accounts"))return Response.json({data});
    if(input.endsWith("/sources"))return Response.json({data:[{id:"primary",name:"Fugue"}]});
    if(new URL(input).pathname.endsWith("/sub2api/channels"))return Response.json({data:[installed],labels:{},unavailable_sources:[]});
    if(input.endsWith("/channel-routes"))return Response.json({revision:"r1",snapshot_consistent:true,manageable:true,atomic_batch:true,optimize_batch:true,unavailable_keys:[],data:[{provider:"import-one",model:"gpt-5.5",upstream_model:"gpt-5.5",api_key_id:"key",key_position:1,position:1,key_prefix:"masked"}]});
    return Response.json({data:[],unavailable_sources:[]});
  }));
  const user=userEvent.setup();let view=mount("optimization-filters");
  await screen.findAllByText("same-group",{selector:"strong"});
  await user.selectOptions(screen.getByLabelText("检测模型筛选"),"gpt-6-astra");
  await user.selectOptions(screen.getByLabelText("是否已加入渠道筛选"),"joined");
  await waitFor(()=>expect(screen.getAllByText("same-group",{selector:"strong"})).toHaveLength(1));
  await user.click(screen.getByRole("button",{name:"优化渠道模型"}));
  expect(await screen.findByRole("checkbox",{name:"关闭不支持的 Tool use 请求"})).toBeVisible();
  expect(screen.getByRole("checkbox",{name:"首次接入新渠道"})).not.toBeChecked();
  expect(screen.queryByRole("checkbox",{name:/新增|切换已接入模型|按检测协议|升级旧版/})).toBeNull();
  expect(calls.every(method=>method==="GET")).toBe(true);
  await user.click(screen.getByRole("button",{name:"取消"}));
  await user.selectOptions(screen.getByLabelText("是否已加入渠道筛选"),"unjoined");
  await user.selectOptions(screen.getByLabelText("模型匹配筛选"),"mismatch");
  expect(screen.getAllByText("same-group",{selector:"strong"})).toHaveLength(1);
  view.unmount();view=mount("optimization-filters");
  expect(screen.getByLabelText("是否已加入渠道筛选")).toHaveValue("unjoined");
  expect(screen.getByLabelText("模型匹配筛选")).toHaveValue("mismatch");
  await user.click(screen.getByRole("button",{name:"重置筛选"}));
  expect(screen.getByLabelText("是否已加入渠道筛选")).toHaveValue("");
  expect(screen.getByLabelText("模型匹配筛选")).toHaveValue("");
});

it("keeps channel loading honest and does not read every source key directory on entry", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(["sources", "quick-entry"], { data: [{ id: "do", name: "DigitalOcean" }] });
  const replies: Record<string, (response: Response) => void> = {};
  const fetcher = vi.fn(async (input: string) => {
    if (input.endsWith("/accounts") || input.endsWith("/channel-management"))
      return new Promise<Response>(resolve => {
        replies[input.endsWith("/accounts") ? "accounts" : "management"] = resolve;
      });
    return Response.json({ data: [], unavailable_sources: [] });
  });
  vi.stubGlobal("fetch", fetcher);
  mount("quick-entry", client);
  await openSites();
  expect(screen.getByRole("region", { name: "站点账号设置" })).not.toHaveTextContent("暂无站点账号");
  await openChannels();
  expect(screen.getByRole("status", { name: "加载渠道检测" })).toBeInTheDocument();
  expect(screen.queryByText("没有匹配的渠道")).not.toBeInTheDocument();
  expect(fetcher.mock.calls.some(([input]) => input.includes("keys_only"))).toBe(false);
  await act(async () => {
    replies.accounts(Response.json({ data: fixtures() }));
    replies.management(Response.json({ data: [], unavailable_sources: [] }));
  });
  await openSites();
  await waitFor(() => expect(within(screen.getByRole("region", { name: "站点账号列表" })).getAllByRole("listitem")).toHaveLength(2));
  await openChannels();
  expect(screen.getAllByText("same-group", { selector: "strong" })).toHaveLength(2);
});

it.each([false,true])("imports sub2api aliases independently of originals (keep %s)", async keep => {
  const data=fixtures().slice(0,1),target=data[0].targets[0];
  target.models=[{model:"codex-auto-review",state:"done",message:"",result:{...target.result!,model:"codex-auto-review"}}];
  target.result=null;
  const writes:any[]=[];
  const pendingPageReads:Array<(response:Response)=>void>=[];
  vi.stubGlobal("fetch",vi.fn(async(input:string,init?:RequestInit)=>{
    if(input.endsWith("/accounts") && writes.length)return new Promise<Response>(resolve=>pendingPageReads.push(resolve));
    if (input.endsWith("/import-status")) return Response.json({ state: "idle", job_kind: "", can_import: true });
    if (input.endsWith("/channel-tier-options")) return Response.json({verified:{},total:1});
    if(init?.method==="POST"){writes.push(JSON.parse(String(init.body)));return Response.json({message:"已添加"});}
    if(input.includes("channel-options"))return Response.json({revision:"r1",supported:true,keys:[{key_id:"k1",position:1,prefix:"masked"}],channels:[]});
    return Response.json({data:input.endsWith("/accounts")?data:input.endsWith("/sources")?[{id:"primary",name:"Fugue"}]:[],labels:{},unavailable_keys:[],unavailable_sources:[]});
  }));
  const user=userEvent.setup();mount(`sub-alias-${keep}`);
  const open=await screen.findByRole("button",{name:"添加到渠道"});
  const table=screen.getByRole("table");
  await openSites();
  const accountRow=screen.getByRole("listitem",{name:data[0].name});
  await user.click(open);
  expect(document.querySelector(".sub-results-table table")).toBe(table);
  expect(pendingPageReads).toHaveLength(0);
  const addAlias=await screen.findByRole("button",{name:"添加重命名"});
  const d=within(screen.getByRole("dialog"));
  await user.click(addAlias);
  expect(d.getByRole("checkbox",{name:"codex-auto-review"})).toBeChecked();
  await user.type(d.getByLabelText("重命名 1 对外模型名"),"gpt-5.6-luna");
  if(!keep)await user.click(d.getByRole("checkbox",{name:"codex-auto-review"}));
  await user.selectOptions(d.getByLabelText("添加到 uni-api 来源"),"primary");
  await waitFor(()=>expect(d.getByLabelText("添加到 API key")).toBeEnabled());
  await user.selectOptions(d.getByLabelText("添加到 API key"),"k1");
  await waitFor(()=>expect(d.getByRole("button",{name:"添加到渠道"})).toBeEnabled());
  await user.click(d.getByRole("button",{name:"添加到渠道"}));
  await waitFor(()=>expect(writes).toHaveLength(1));
  await waitFor(()=>expect(pendingPageReads.length).toBeGreaterThan(0));
  expect(document.querySelector(".sub-results-table table")).toBe(table);
  expect(document.querySelector(".sub-account-rows [role=listitem]")).toBe(accountRow);
  expect(table.parentElement).not.toHaveAttribute("inert");
  expect(screen.queryByRole("status",{name:"加载渠道检测"})).not.toBeInTheDocument();
  await act(async()=>{for(const resolve of pendingPageReads)resolve(Response.json({data}));});
  await waitFor(()=>expect(table.parentElement).not.toHaveAttribute("inert"));
  expect(writes[0].models).toEqual(keep?["codex-auto-review"]:[]);
  expect(writes[0].model_mappings).toEqual({"gpt-5.6-luna":"codex-auto-review"});
});

function channelConfigurationFixture(provider: string, models: string[], revision = "r1") {
  const doc = { provider, base_url: "https://fixture.test/v1/responses", model: models };
  return Response.json({ provider, revision, kind: "configured", base: doc, effective: doc,
    override_paths: [], available_keys: [], affected_keys: [],
    schema: { engines: ["gpt"], fields: [{ path: "/base_url", type: "string", group: "基本与模型" }] } });
}

it("manages initial channels with account/unassigned filters and shows every caller key route", async () => {
  const accounts = fixtures().slice(0, 1);
  const base = { kind: "configured", source_id: "primary", source_name: "Fugue", api_key_id: "", key_position: 0, key_prefix: "", positions: {}, revision: "", manageable: false };
  const configured = [
    { ...base, provider: "initial-bound", name: "initial-bound", account_id: "one", group_id: 1, account_ids: ["one"], engine: "gpt", models: ["gpt-6-astra"], binding_status: "matched", bound_keys: [{ account_id: "one", group_id: 1 }], base: "https://one.test" },
    { ...base, provider: "initial-unassigned", name: "initial-unassigned", account_id: "", group_id: 0, account_ids: [], engine: "claude", models: ["custom-model"], base: "https://unassigned.test" },
  ];
  const writes: any[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    if (init?.method === "POST") { writes.push(JSON.parse(String(init.body))); return new Response("{}", { status: 202 }); }
    if (input.includes("/channel-settings?")) return channelConfigurationFixture("initial-unassigned", ["custom-model"]);
    if (input.includes("/model-catalog?")) return Response.json({ models: [], refreshed_at: null });
    if (input.includes("channel-options")) return Response.json({ revision: "r1", channels: [
      { provider:"peer-1", model:"custom-model" }, { provider:"peer-2", model:"custom-model" },
      { provider:"initial-unassigned", model:"custom-model" },
    ], keys: [{ key_id: "key-2", position: 2, prefix: "masked-two" }] });
    const data = input.endsWith("/channel-management") ? configured : input.endsWith("/accounts") ? accounts : input.endsWith("/channels") ? configured : input.endsWith("/sources") ? [{id:"primary",name:"Fugue"},{id:"do",name:"DigitalOcean"}] : input.endsWith("/channel-routes") ? [
      { provider:"initial-bound", model:"gpt-6-astra", api_key_id:"key-1", key_prefix:"masked-one", key_position:1, position:2 },
      { provider:"initial-bound", model:"gpt-6-astra", api_key_id:"key-2", key_prefix:"masked-two", key_position:2, position:5 },
      { provider:"initial-unassigned", model:"custom-model", api_key_id:"key-2", key_prefix:"masked-two", key_position:2, position:3 },
    ] : [];
    return new Response(JSON.stringify({ data, labels:{}, unavailable_sources:[], unavailable_keys:[] }));
  }));
  const user=userEvent.setup();
  const view=mount("management-fixture");
  await screen.findByText("initial-bound", { selector:"strong" });
  expect(screen.getByRole("heading",{name:"渠道管理"})).toBeVisible();
  expect(screen.getByRole("button",{name:"添加渠道"})).toBeVisible();
  const accountFilter=screen.getByLabelText("sub2api 账号筛选");
  await user.selectOptions(accountFilter,"one");
  expect(screen.getByText("initial-bound", {selector:"strong"})).toBeVisible();
  expect(screen.queryByText("initial-unassigned", {selector:"strong"})).not.toBeInTheDocument();
  const boundRow=screen.getByText("initial-bound", {selector:"strong"}).closest("tr")!;
  await user.click(within(boundRow).getByText("initial-bound", {selector:"strong"}));
  const managementDrawer=within(screen.getByRole("dialog", {name:"initial-bound"}));
  expect(managementDrawer.getByText("模型检测结果")).toBeVisible();
  expect(managementDrawer.getAllByText("gpt-6-astra")[0]).toBeVisible();
  await user.click(managementDrawer.getByRole("button", {name:"关闭渠道详情"}));
  await user.click(screen.getByRole("button",{name:`检测已选 ${SUB_MODELS.length} 个模型 · 1 个渠道`}));
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  expect(writes[0].targets).toHaveLength(1);
  await user.click(within(boundRow).getByRole("button",{name:"已添加 · 2 个 key"}));
  const dialog=within(screen.getByRole("dialog"));
  expect(await dialog.findByText("第 2 位")).toBeVisible();
  await user.selectOptions(dialog.getByLabelText("查看 API key"), "key-2");
  expect(dialog.getByText("第 5 位")).toBeVisible();
  expect(dialog.getByRole("option", {name:/^Key 1 · masked-one · 近 24 小时/})).toBeInTheDocument();
  expect(dialog.getByRole("option", {name:/^Key 2 · masked-two · 近 24 小时/})).toBeInTheDocument();
  await user.click(dialog.getByRole("button",{name:"关闭添加渠道"}));
  await user.selectOptions(accountFilter,"__unassigned__");
  expect(screen.getByText("initial-unassigned",{selector:"strong"})).toBeVisible();
  expect(screen.queryByText("initial-bound",{selector:"strong"})).not.toBeInTheDocument();
  await user.selectOptions(screen.getByLabelText("检测模型筛选"),"custom-model");
  expect(screen.getByText("initial-unassigned",{selector:"strong"})).toBeVisible();
  await user.click(screen.getByRole("button",{name:"已添加 · 1 个 key"}));
  const unified = within(screen.getByRole("dialog",{name:"渠道设置"}));
  await user.click(await unified.findByRole("button",{name:"配置 custom-model"}));
  await waitFor(() => expect(unified.getByRole("combobox",{name:"custom-model 路由位置"})).toHaveValue("3"));
  await user.click(unified.getByRole("button",{name:"关闭渠道设置"}));
  view.unmount();
  mount("management-fixture");
  expect(await screen.findByLabelText("sub2api 账号筛选")).toHaveValue("__unassigned__");
  expect(screen.getByLabelText("检测模型筛选")).toHaveValue("custom-model");
});

it.each([false, true])("edits an unassigned channel's connection settings from its drawer (multiple sources: %s)", async (multiple) => {
  const selectedSource = multiple ? "secondary" : "primary";
  const channels = (multiple ? ["primary", "secondary"] : ["primary"]).map(source => ({
    kind:"configured",source_id:source,source_name:source === "primary" ? "Fugue" : "DigitalOcean",provider:"bananarouter",name:"bananarouter",models:["gpt-5.6-luna"],api_key_id:"",key_position:0,key_prefix:"",positions:{},revision:"",manageable:false,account_id:"",group_id:0,account_ids:[],engine:"codex",
  }));
  let address = "https://upstream.example/v1/responses";
  let revision = "v1";
  let managementReads = 0;
  const settingsReads: string[] = [];
  const writes: {url:string;method:string;body:any}[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input:string, init?:RequestInit) => {
    const url = new URL(input, location.origin);
    if (init?.method === "POST" || init?.method === "PATCH") {
      const body = JSON.parse(String(init.body));
      writes.push({url:url.pathname,method:init.method,body});
      if (init.method === "PATCH") {
        address = body.changes[0].set["/base_url"];
        revision = "v2";
      }
      return Response.json({status:init.method === "PATCH" ? "applied" : "validated",operation_id:body.operation_id,revision,previews:[]});
    }
    if (url.pathname.endsWith("/channel-settings")) {
      settingsReads.push(url.pathname);
      expect(url.searchParams.get("provider")).toBe("bananarouter");
      const document = {provider:"bananarouter",base_url:address,model:["gpt-5.6-luna"],api:[{$secret:"saved-key"}]};
      return Response.json({provider:"bananarouter",revision,kind:"configured",base:document,effective:document,override_paths:[],available_keys:[],affected_keys:[],global_preferences:{},schema:{engines:["codex"],fields:[{path:"/base_url",type:"string",group:"基本与模型"},{path:"/api",type:"keys",group:"密钥"}]}});
    }
    if (url.pathname.endsWith("/channel-management")) managementReads++;
    return Response.json({data:url.pathname.endsWith("/channel-management") ? channels : [],labels:{},unavailable_sources:[],unavailable_keys:[]});
  }));
  const user = userEvent.setup();
  mount(`unassigned-settings-${multiple}`);
  await screen.findByText("bananarouter", {selector:"strong"});
  await user.selectOptions(screen.getByLabelText("sub2api 账号筛选"), "__unassigned__");
  await user.click(screen.getByText("bananarouter", {selector:"strong"}));
  const drawer = within(screen.getByRole("dialog", {name:"bananarouter"}));
  expect(drawer.queryByRole("button", {name:"查看接入配置"})).not.toBeInTheDocument();
  if (multiple) expect(drawer.getByRole("button", {name:"编辑 Fugue"})).toBeVisible();
  await user.click(drawer.getByRole("button", {name:multiple ? "编辑 DigitalOcean" : "编辑渠道"}));
  const settings = within(screen.getByRole("dialog", {name:"渠道设置"}));
  expect(await settings.findByRole("button", {name:"模型与接入"})).toBeVisible();
  expect(await settings.findByLabelText("上游地址")).toHaveValue(address);
  expect(writes).toHaveLength(0);
  await user.clear(settings.getByLabelText("上游地址"));
  await user.type(settings.getByLabelText("上游地址"), "https://replacement.example/v1/responses");
  await user.click(settings.getByRole("button", {name:"密钥"}));
  expect(settings.getByLabelText("上游密钥 1")).toHaveAttribute("type", "password");
  expect(settings.getByLabelText("上游密钥 1")).toHaveValue("");
  await user.type(settings.getByLabelText("上游密钥 1"), "replacement-fixture-key");
  await user.click(settings.getByRole("button", {name:"校验与预览"}));
  await waitFor(() => expect(writes).toHaveLength(1));
  const readsBeforeSave = managementReads;
  await user.click(settings.getByRole("button", {name:"保存并应用"}));
  await settings.findByText("设置已保存并应用");
  await waitFor(() => expect(managementReads).toBeGreaterThan(readsBeforeSave));
  expect(writes.map(write => [write.method, write.url])).toEqual([
    ["POST", `/analytics/v1/sources/${selectedSource}/channel-settings/validate`],
    ["PATCH", `/analytics/v1/sources/${selectedSource}/channel-settings`],
  ]);
  for (const write of writes) expect(write.body.changes).toEqual([{provider:"bananarouter",set:{"/base_url":"https://replacement.example/v1/responses","/api":["replacement-fixture-key"]},remove:[]}]);
  expect(settingsReads.every(path => path.includes(`/sources/${selectedSource}/`))).toBe(true);
  await user.click(settings.getByRole("button", {name:"关闭渠道设置"}));
  expect(screen.getByRole("dialog", {name:"bananarouter"})).toBeVisible();
});

it("loads omitted model results on opening the drawer without reporting untested or losing selection", async () => {
  const accounts = fixtures().slice(0, 1);
  const fullTarget = structuredClone(accounts[0].targets[0]);
  fullTarget.models = [{model:"gpt-6-sol",state:"done",message:"",result:{...fullTarget.result!,model:"gpt-6-sol"}}];
  accounts[0].targets[0] = {...fullTarget,summary_model:"gpt-6-astra",receipt_model:"gpt-6-astra",models:[{model:"gpt-6-sol",state:"done",message:"",result:null}]};
  let resolve!: (response: Response) => void;
  let detailReads = 0;
  const methods: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input:string, init?:RequestInit) => {
    methods.push(init?.method || "GET");
    if(input.includes("/groups/1/details")) {
      detailReads++;
      return new Promise<Response>(done => {resolve=done;});
    }
    return Response.json({data:input.endsWith("/accounts")?accounts:[],labels:{},unavailable_sources:[],unavailable_keys:[]});
  }));
  // The negotiated marker must match the current filter.
  localStorage.setItem("uni-console-sub2api-filters:v1:slim-drawer", JSON.stringify({model:"gpt-6-astra"}));
  const user = userEvent.setup();
  const view = mount("slim-drawer");
  await screen.findByText("same-group",{selector:"strong"});
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "gpt-6-astra");
  await user.click(screen.getByText("same-group",{selector:"strong"}));
  const drawer = within(screen.getByRole("dialog",{name:"same-group"}));
  expect(drawer.getByRole("status", {name:"读取完整模型检测结果"}).textContent).toBe("");
  expect(drawer.queryByText("gpt-6-sol",{selector:"strong"})).not.toBeInTheDocument();
  await act(async () => resolve(Response.json({data:[{...accounts[0],targets:[fullTarget]}]})));
  expect(await drawer.findByText("gpt-6-sol",{selector:"strong"})).toBeVisible();
  expect(drawer.getByText(/最近检测 · gpt-6-astra/)).toBeVisible();
  expect(drawer.queryByRole("status", {name:"读取完整模型检测结果"})).not.toBeInTheDocument();
  await user.click(drawer.getByRole("button",{name:"关闭渠道详情"}));
  await user.click(screen.getByText("same-group",{selector:"strong"}));
  await waitFor(() => expect(detailReads).toBe(2));
  await act(async () => resolve(Response.json({data:[{...accounts[0],targets:[{...fullTarget,summary_model:"gpt-6-astra"}]}]})));
  expect(await screen.findByRole("alert")).toHaveTextContent("完整模型数据不完整");
  expect(screen.queryByText("gpt-6-sol",{selector:"strong"})).not.toBeInTheDocument();
  expect(methods.every(method=>method==="GET")).toBe(true);
  view.unmount();
});

it.each(["standard", "openrouter"])("edits %s routes and endpoints, closes immediately, and reports the background write", async kind => {
  const models = ["gemini-4-carbon", "jev-latest"];
  const openrouter = kind === "openrouter";
  const provider = openrouter ? "openrouter" : "manual";
  const channel = {kind:"configured", source_id:"primary", source_name:"Fugue", provider, name:provider, engine:openrouter ? "typesafe" : "gpt", models, account_ids:[]};
  const rows = models.map(model => ({
    provider, model, api_key_id:"key", key_position:1, key_prefix:"masked", position:2,
    ...(openrouter ? {upstream_protocol_options: model === "jev-latest" ? ["systemone"] : ["chat", "responses", "messages"]} : model === "jev-latest" ? {upstream_protocol:"chat"} : {}),
  }));
  const writes: {path:string; body:any}[] = [];
  let resolveSave!: (response: Response) => void;
  let revision = "r1";
  const fetcher = vi.fn(async (path: string, init?: RequestInit) => {
    if (init?.method === "POST") {
      const body = JSON.parse(String(init.body));
      writes.push({path, body});
      if (path.endsWith("detect-protocol")) return Response.json(openrouter ? {protocol: "chat", confirmed_protocols: ["chat", "messages", "responses"]} : {protocol: "gemini"});
      return new Promise<Response>(resolve => { resolveSave = resolve; });
    }
    if (path.includes("/channel-settings?")) return channelConfigurationFixture(provider, models, revision);
    if (path.includes("/model-catalog?")) return Response.json({ models: [], refreshed_at: null });
    if (path.includes("channel-options")) return Response.json({
      revision, model_upstream_protocols:true, keys:[{key_id:"key",position:1,prefix:"masked"}],
      channels:[...models.map(model => ({provider:"peer", model})), ...rows],
    });
    return Response.json({
      data: path.endsWith("/channel-management") ? [channel] : path.endsWith("/channel-routes") ? rows : [],
      labels:{}, unavailable_keys:[], unavailable_sources:[],
    });
  });
  vi.stubGlobal("fetch", fetcher);
  const user = userEvent.setup();
  mount("manual-protocol-editor", new QueryClient({defaultOptions:{queries:{retry:false}}}));
  await user.click(await screen.findByRole("button",{name:"已添加 · 1 个 key"}));
  const panel = within(screen.getByRole("dialog",{name:"渠道设置"}));
  const positionRole = { name:"gemini-4-carbon 路由位置" };
  await user.click(await panel.findByRole("button", {name:"配置 gemini-4-carbon"}));
  await waitFor(() => expect(panel.getByRole("combobox", positionRole)).toBeEnabled());
  const position = panel.getByRole("combobox", positionRole);
  expect(position).toHaveValue("2");
  await user.selectOptions(position, "1");
  const gemini = panel.getByRole("combobox",{name:"gemini-4-carbon 上游端点"});
  if (openrouter) {
    expect(within(gemini).getByRole("option", {name: /Claude Messages/})).toBeEnabled();
    expect(within(gemini).queryByRole("option", {name: /Gemini|System One/})).not.toBeInTheDocument();
  }
  await user.click(panel.getByRole("button",{name:"自动检测 gemini-4-carbon 的上游端点"}));
  await waitFor(() => expect(gemini).toHaveValue(openrouter ? "chat" : "gemini"));
  if (openrouter) {
    expect(within(gemini).getAllByRole("option", {name: /实测可用/})).toHaveLength(3);
    await user.selectOptions(gemini, "messages");
  }
  expect(writes).toHaveLength(1);
  expect(writes[0]).toMatchObject({path:expect.stringContaining("/detect-protocol"),body:{revision:"r1",model:"gemini-4-carbon",provider}});
  await user.click(panel.getByRole("button", {name:"配置 jev-latest"}));
  expect(panel.queryByRole("combobox",{name:"gemini-4-carbon 上游端点"})).not.toBeInTheDocument();
  const jev = panel.getByRole("combobox",{name:"jev-latest 上游端点"});
  expect(jev).toHaveValue(openrouter ? "" : "chat");
  if (openrouter) {
    expect(within(jev).getByRole("option", {name: /System One/})).toBeEnabled();
    expect(within(jev).queryByRole("option", {name: /Chat Completions/})).not.toBeInTheDocument();
  }
  await user.selectOptions(jev, openrouter ? "systemone" : "messages");
  await user.click(panel.getByRole("button",{name:"应用接入变更"}));
  expect(screen.queryByRole("dialog",{name:"渠道设置"})).not.toBeInTheDocument();
  expect(screen.getByText(/正在后台保存/)).toBeVisible();
  const changes = {positions:{"gemini-4-carbon":1,"jev-latest":2},protocols:{"gemini-4-carbon":openrouter ? "messages" : "gemini","jev-latest":openrouter ? "systemone" : "messages"},edit_provider:provider};
  expect(writes[1]?.body).toMatchObject(changes);
  if (openrouter) {
    revision = "r2";
    await act(async () => resolveSave(new Response("配置版本已变化", {status:409})));
    await user.click(await screen.findByRole("button", {name:"查看回执"}));
    expect(screen.getByText(/保存失败：配置版本已变化/)).toBeVisible();
    expect(screen.queryByRole("dialog",{name:"添加到渠道"})).not.toBeInTheDocument();
    await user.click(screen.getByRole("button",{name:"恢复编辑草稿"}));
    const recovered = within(screen.getByRole("dialog",{name:"添加到渠道"}));
    expect(recovered.getByRole("combobox",{name:"gemini-4-carbon 的路由位置"})).toHaveValue("1");
    expect(await recovered.findByRole("combobox",{name:"gemini-4-carbon 上游端点"})).toHaveValue("messages");
    expect(recovered.getByRole("combobox",{name:"jev-latest 上游端点"})).toHaveValue("systemone");
    expect(await recovered.findByText(/请重新读取当前配置/)).toBeVisible();
    expect(recovered.getByRole("button",{name:"保存更改"})).toBeDisabled();
    await user.click(recovered.getByRole("button",{name:"重新读取配置"}));
    await waitFor(() => expect(recovered.getByRole("button",{name:"保存更改"})).toBeEnabled());
    expect(recovered.getByRole("combobox",{name:"gemini-4-carbon 的路由位置"})).toHaveValue("2");
    await user.selectOptions(recovered.getByRole("combobox",{name:"gemini-4-carbon 的路由位置"}), "1");
    await user.selectOptions(recovered.getByRole("combobox",{name:"gemini-4-carbon 上游端点"}), "messages");
    await user.selectOptions(recovered.getByRole("combobox",{name:"jev-latest 上游端点"}), "systemone");
    await user.click(recovered.getByRole("button",{name:"保存更改"}));
    expect(writes[2]?.body).toMatchObject({...changes, revision:"r2"});
  }
  await act(async () => resolveSave(Response.json({message:"已保存"})));
  expect(await screen.findByText(/已保存/)).toBeVisible();
});

it.each(["site", "native"])("keeps configured model-card price warnings consistent with the %s check and current prices", async evidence => {
  const data = fixtures().slice(0, 1);
  const target = data[0].targets[0];
  const models = ["gpt-6-luna", "gpt-6-sol"];
  target.models = models.map(model => ({
    model, state: "done", message: "", result: {
      ...target.result!, model,
      availability: { ...target.result!.availability, usage: {
        status: "matched", input_tokens: 100, output_tokens: 10,
        input_price: model === "gpt-6-luna" ? 2 : 1, output_price: 10,
      } as SubUsage },
    },
  }));
  target.result = null;
  const channel = {
    kind: "configured", source_id: "primary", source_name: "Fugue",
    provider: "tokensfather-0.149", name: "tokensfather-0.149", engine: "gpt",
    models, account_ids: evidence === "site" ? ["one"] : [], probe_fingerprint: "current",
    ...(evidence === "site" ? { account_id: "one", group_id: 1, binding_status: "matched", bound_keys: [{ account_id: "one", group_id: 1 }] } : {}),
  };
  const rows = models.map(model => ({ provider: channel.provider, model, api_key_id: "key", key_position: 1, key_prefix: "masked", position: 1 }));
  let inputPrice = 1;
  const requests: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    requests.push(init?.method || "GET");
    if (input.includes("/channel-settings?")) return channelConfigurationFixture(channel.provider, models);
    if (input.includes("/model-catalog?")) return Response.json({ models: [], refreshed_at: null });
    if (input.includes("channel-options")) return Response.json({revision:"r1", keys:[{key_id:"key",position:1,prefix:"masked"}],channels:rows});
    return Response.json({data:
      input.endsWith("/prices") ? models.map(model => ({model,input:model === "gpt-6-luna" ? inputPrice : 1,output:10,verified:true})) :
      input.endsWith("/channel-management/checks") ? evidence === "native" ? target.models!.map(c => ({...c,source_id:"primary",provider:channel.provider,kind:"model",fingerprint:"current"})) : [] :
      input.endsWith("/channel-management") ? [channel] :
      (input.endsWith("/accounts") || input.includes("/groups/")) ? evidence === "site" ? data : [] :
      input.endsWith("/channel-routes") ? rows :
      input.endsWith("/sources") ? [{id:"primary",name:"Fugue"}] : [],
      labels:{},unavailable_keys:[],unavailable_sources:[],
    });
  }));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const user = userEvent.setup();
  mount(`configured-price-${evidence}`, client);
  await screen.findByRole("table");
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "gpt-6-luna");
  expect((await screen.findAllByText("异常", {exact:true}))[0]).toBeVisible();
  await user.click(screen.getByRole("button",{name:"已添加 · 1 个 key"}));
  if (evidence === "site") await user.click(await screen.findByRole("button",{name:"编辑 Key 1"}));
  const label = (model: string) => evidence === "site" ? model : `接入 ${model}`;
  const container = evidence === "site" ? "label" : "li";
  const luna = await screen.findByRole("checkbox",{name:label("gpt-6-luna")});
  await waitFor(() => expect(luna).toBeEnabled());
  expect(luna).toBeChecked();
  if (evidence === "native") await user.click(screen.getByRole("button",{name:"配置 gpt-6-luna"}));
  expect(within(luna.closest(container)!).getByText("单价异常")).toHaveClass("negative");
  expect(screen.getByRole("checkbox",{name:label("gpt-6-sol")}).closest(container)).not.toHaveTextContent("单价异常");
  await user.click(luna);
  expect(luna).not.toBeChecked();
  expect(luna.closest(container)).toHaveTextContent("单价异常");
  inputPrice = 2;
  await client.invalidateQueries({queryKey:["management-query"]});
  await waitFor(() => expect(luna.closest(container)).not.toHaveTextContent("单价异常"));
  expect(luna).not.toBeChecked();
  expect(requests.every(method => method === "GET")).toBe(true);
});

it("merges the same native channel across sources in the list and import dialog", async () => {
  const channels = ["fugue", "do"].map((source_id, i) => ({
    kind: "configured", source_id, source_name: i ? "DigitalOcean" : "Fugue",
    provider: "fugue-codex", name: "fugue-codex", base: i ? "https://public.test" : "http://gateway.cluster.local:8000", engine: "gpt",
    models: i ? ["codex-auto-review", "gpt-6-astra"] : ["codex-auto-review"], account_ids: [],
  }));
  vi.stubGlobal("fetch", vi.fn(async (input: string) => {
    if (input.endsWith("/channel-routes")) return Response.json({data:[{
      provider:"fugue-codex", model:"codex-auto-review", api_key_id:"same-key-id", key_prefix:"masked", key_position:1, position:input.includes("/do/") ? 3 : 1,
    }],unavailable_keys:[]});
    return Response.json({data:input.endsWith("/channel-management") ? channels : input.endsWith("/sources") ? [{id:"fugue",name:"Fugue"},{id:"do",name:"DigitalOcean"}] : [], unavailable_sources:[]});
  }));
  const user=userEvent.setup(); mount("cross-source-native");
  await screen.findByRole("button", {name:"已添加 · 2 个 key"});
  expect(screen.getAllByText("fugue-codex", {selector:"strong"})).toHaveLength(1);
  await user.selectOptions(screen.getByLabelText("sub2api 账号筛选"), "__unassigned__");
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "gpt-6-astra");
  await user.click(screen.getByRole("button", {name:"已添加 · 2 个 key"}));
  const dialog=within(screen.getByRole("dialog"));
  expect(await dialog.findByRole("heading", {name:/已添加到 2 个 API key/})).toBeVisible();
  expect(within(dialog.getByRole("region", {name:"Fugue 接入情况"})).getByText("第 1 位")).toBeVisible();
  expect(dialog.queryByRole("region", {name:"DigitalOcean 接入情况"})).not.toBeInTheDocument();
  await user.selectOptions(dialog.getByLabelText("查看 uni-api 来源"), "do");
  expect(within(dialog.getByRole("region", {name:"DigitalOcean 接入情况"})).getByText("第 3 位")).toBeVisible();
});

it("opens the import dialog with the dashboard sources while a background refresh is still pending", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const sources = [
    { id: "primary", name: "Fugue" },
    { id: "digitalocean", name: "DigitalOcean" },
  ];
  client.setQueryData(["sources", "cached-sources"], { data: sources }, { updatedAt: 1 });
  let finishSources!: (response: Response) => void;
  const fetcher = vi.fn(async (input: string) => {
    if (input.endsWith("/v1/sources")) return new Promise<Response>(resolve => { finishSources = resolve; });
    if (input.includes("/channel-options")) return new Response(JSON.stringify({ supported: true, revision: "r1", keys: [{ key_id: "target-key", position: 1, prefix: "masked" }], channels: [] }));
    return new Response(JSON.stringify({ data: input.endsWith("/accounts") ? fixtures().slice(0, 1) : [] }));
  });
  vi.stubGlobal("fetch", fetcher);
  const user = userEvent.setup();
  const view = mount("cached-sources", client);
  await user.click(await screen.findByRole("button", { name: "添加到渠道" }));
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByRole("option", { name: "Fugue" })).toBeInTheDocument();
  expect(dialog.getByRole("option", { name: "DigitalOcean" })).toBeInTheDocument();
  expect(dialog.getByLabelText("添加到 uni-api 来源")).toBeEnabled();
  await user.selectOptions(dialog.getByLabelText("添加到 uni-api 来源"), "digitalocean");
  await waitFor(() => expect(dialog.getByLabelText("添加到 API key")).toBeEnabled());
  expect(dialog.getByRole("option", { name: "Key 1 · masked" })).toBeInTheDocument();
  expect(fetcher.mock.calls.filter(([input]) => input.endsWith("/v1/sources"))).toHaveLength(1);
  finishSources(new Response(JSON.stringify({ data: sources })));
  await waitFor(() => expect(client.isFetching({ queryKey: ["sources"] })).toBe(0));
  view.unmount();
  client.clear();
});

it("loads sources before opening the dialog and offers retry when the initial request fails", async () => {
  let finishSources!: (response: Response) => void;
  const fetcher = vi.fn(async (input: string) => {
    if (input.endsWith("/import-status")) return Response.json({ state: "idle", job_kind: "", can_import: true });
    if (input.endsWith("/v1/sources")) return new Promise<Response>(resolve => { finishSources = resolve; });
    return new Response(JSON.stringify({ data: input.endsWith("/accounts") ? fixtures().slice(0, 1) : [] }));
  });
  vi.stubGlobal("fetch", fetcher);
  const user = userEvent.setup();
  mount("initial-sources");
  const add = await screen.findByRole("button", { name: "添加到渠道" });
  expect(fetcher.mock.calls.filter(([input]) => input.endsWith("/v1/sources"))).toHaveLength(1);
  await user.click(add);
  const dialog = within(screen.getByRole("dialog"));
  const source = dialog.getByRole("combobox", { name: "添加到 uni-api 来源" });
  expect(source).toBeDisabled();
  expect(source).toHaveDisplayValue("正在读取来源…");
  finishSources(new Response("来源服务暂不可用", { status: 503 }));
  await user.click(await dialog.findByRole("button", { name: "重新读取来源" }));
  expect(fetcher.mock.calls.filter(([input]) => input.endsWith("/v1/sources"))).toHaveLength(2);
  finishSources(new Response(JSON.stringify({ data: [{ id: "primary", name: "Fugue" }, { id: "digitalocean", name: "DigitalOcean" }] })));
  await waitFor(() => expect(dialog.getByLabelText("添加到 uni-api 来源")).toBeEnabled());
  expect(dialog.getByRole("option", { name: "Fugue" })).toBeInTheDocument();
  expect(dialog.getByRole("option", { name: "DigitalOcean" })).toBeInTheDocument();
});

it.each([
  ["waiting_keys", "上游限制密钥读取"],
  ["waiting_key_create", "等待创建测试密钥"],
])("shows key progress during %s", async (phase, label) => {
  const [account] = fixtures();
  Object.assign(account, {
    state: "running", job_kind: "sync", sync_phase: phase, sync_retry_at: 1795029600,
    progress: { total: 1254, completed: 0, queued: 1254, running: 0, interrupted: 0, keys_ready: 7, keys_total: 29, running_models: [], groups: [] },
  });
  vi.stubGlobal("fetch", vi.fn(async (input: string) => Response.json({
    data: input.endsWith("/accounts") ? [account] : [],
  })));
  mount("site-key-progress");
  await openSites();
  const row = await screen.findByRole("listitem", { name: account.name });
  expect(within(row).getByRole("status")).toHaveTextContent(label);
  await userEvent.click(await within(row).findByRole("button", { name: "测试密钥 7/29" }));
  const detail = await screen.findByRole("dialog", { name: "同步状态" });
  expect(detail).toHaveTextContent("测试密钥 7/29 已准备");
  expect(detail).toHaveTextContent("模型进度：0/1254");
  expect(detail).toHaveTextContent(/预计.*重试/);
});

it("shows upstream rejections and protocol skips separately from real interruptions", async () => {
  const [account] = fixtures();
  Object.assign(account, {
    state: "running", job_kind: "sync", sync_phase: "probing",
    probe_limits: { declared_concurrency: 99999, effective_rpm: 120, effective_concurrency: 4, source: "上游声明" },
    progress: { total: 722, completed: 614, queued: 4, running: 8, interrupted: 1, rejected: 80, skipped: 15, running_models: [], groups: [] },
  });
  vi.stubGlobal("fetch", vi.fn(async (input: string) => Response.json({
    data: input.endsWith("/accounts") ? [account] : [],
  })));
  mount("site-probe-outcomes");
  await openSites();
  const row = await screen.findByRole("listitem", { name: account.name });
  await userEvent.click(await within(row).findByRole("button", { name: "模型 614/722" }));
  const detail = await screen.findByRole("dialog", { name: "同步状态" });
  expect(detail).toHaveTextContent("80 上游拒绝 · 15 已跳过 · 1 已中断");
  expect(within(detail).getByText("当前模型检测档位：120 RPM · 4 并发")).toBeVisible();
  expect(within(detail).getByText("上游声明：99999 并发")).toBeVisible();

  const check = { model: "claude-fixture", state: "rejected", message: "HTTP 401：上游未通过测试密钥认证", result: account.targets[0].result };
  const forbidden = { ...check, message: "HTTP 403：上游拒绝访问，请检查分组或协议权限" };
  const legacy = { ...check, state: "interrupted", message: "上游拒绝测试凭据或访问权限" };
  const skipped = { ...check, state: "skipped", message: "分组未开放 /v1/messages，未发送检测请求" };
  const interrupted = { ...check, state: "interrupted", message: "服务切换时请求可能已发出，未自动重发" };
  expect([check, forbidden, legacy, skipped, interrupted].map(importModelLabel)).toEqual([
    "上游拒绝 · HTTP 401", "上游拒绝 · HTTP 403", "上游拒绝", "已跳过", "已中断",
  ]);
  expect(availabilityCounts([check, forbidden, legacy, skipped, interrupted])).toMatchObject({
    success: 0, failed: 0, untested: 0, rejected: 3, skipped: 1, interrupted: 1,
  });
});

it.each([
  ["capabilities", "正在检测模型能力"],
  ["tool_use", "正在检测工具调用"],
  ["compaction", "正在检测上下文压缩"],
])("separates capability groups from completed base model checks during %s", async (phase, label) => {
  const [account] = fixtures();
  const base = { total: 20, completed: 19, queued: 0, running: 0, interrupted: 0, rejected: 1 };
  Object.assign(account, {
    state: "running", job_kind: "sync", sync_phase: phase,
    active_groups: 2, completed_groups: 2,
    progress: { ...base, tiers_running: 1, tiers_queued: 3, running_models: [], groups: [
      { ...base, group_id: 1, compaction_state: "running", tool_use_state: "queued" },
      { ...base, group_id: 2, compaction_state: "queued", tool_use_state: "running" },
    ] },
  });
  vi.stubGlobal("fetch", vi.fn(async (input: string) => Response.json({
    data: input.endsWith("/accounts") ? [account] : [],
  })));
  mount("site-capability-progress");
  await openSites();
  const row = await screen.findByRole("listitem", { name: account.name });
  const status = within(row).getByRole("status");
  expect(status).toHaveTextContent(label);
  expect(status).not.toHaveTextContent("2/2");
  await userEvent.click(await within(row).findByRole("button", { name: "模型 19/20" }));
  const detail = await screen.findByRole("dialog", { name: "同步状态" });
  expect(detail).toHaveTextContent("基础模型进度：19/20");
  if (phase !== "tool_use") expect(detail).toHaveTextContent("上下文压缩：1 个分组检测中 · 1 个分组排队");
  if (phase !== "compaction") expect(detail).toHaveTextContent("工具调用：1 个分组检测中 · 1 个分组排队");
  expect(detail).toHaveTextContent("Fast / Ultrafast：1 项检测中 · 3 项排队");
  expect(screen.getByRole("listitem", { name: account.name, hidden: true })).toBe(row);
});

it("filters unit prices across pages and models, persists selection, and scopes both batch checks", async () => {
  const data = fixtures().slice(0, 1);
  const template = data[0].targets[0];
  const usage: SubUsage = {
    status: "matched", actual_cost: .01, total_cost: .1, rate_multiplier: .1,
    input_tokens: 100, output_tokens: 10, cache_read_tokens: 0, cache_creation_tokens: 0,
    input_price: 5, output_price: 30, cache_read_price: null, cache_write_price: null,
    paid_input_price: .5, paid_output_price: 3, duration_ms: 10, first_token_ms: 1,
  };
  const checks = SUB_MODELS.map(model => ({
    model, state: "done", message: "",
    result: { ...template.result!, model, availability: { ...template.result!.availability, usage } },
  }));
  data[0].targets = Array.from({ length: 27 }, (_, i) => ({
    ...template, group_id: i + 1, name: `abnormal-${i + 1}`,
    models: checks.map(check => check.model === "gpt-6-astra" ? {
      ...check, result: { ...check.result, availability: {
        ...check.result.availability, usage: { ...usage, input_price: 6 },
      } },
    } : check),
  }));
  data[0].targets.push(
    { ...template, group_id: 28, name: "all-normal", models: checks },
    { ...template, group_id: 29, name: "partial-normal", models: [checks[0]], result: null },
    { ...template, group_id: 30, name: "not-checked", models: [], result: null },
    { ...template, group_id: 31, name: "pending-price", models: checks.map(check => ({
      ...check, result: { ...check.result, availability: {
        ...check.result.availability, usage: { ...usage, status: "pending" },
      } },
    })) },
  );
  const prices = SUB_MODELS.map(model => ({ model, input: 5, output: 30, verified: true }));
  const writes: { path: string; targets: { group_id: number; models?: string[] }[] }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    if (init?.method === "POST") {
      writes.push({ path: new URL(input, location.origin).pathname, ...JSON.parse(String(init.body)) });
      return new Response("{}", { status: 202 });
    }
    return new Response(JSON.stringify({ data: input.endsWith("/prices") ? prices : input.endsWith("/accounts") ? data : [] }));
  }));
  const user = userEvent.setup();
  let view = mount("price-filter-fixture");
  const filter = await screen.findByLabelText("单价是否异常筛选");
  await user.selectOptions(filter, "abnormal");
  await screen.findByText("abnormal-1");
  expect(screen.queryByText("all-normal")).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "下一页" }));
  expect(screen.getByRole("table").querySelectorAll("tbody tr")).toHaveLength(2);
  await user.click(screen.getByRole("button", { name: "检测全部模型 · 27 个渠道" }));
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0].targets.map(t => t.group_id)).toEqual(Array.from({ length: 27 }, (_, i) => i + 1));
  expect(writes[0].targets[0].models).toEqual(SUB_MODELS);
  await user.click(screen.getByRole("button", { name: "降智检测 · 27 个渠道" }));
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  await waitFor(() => expect(writes).toHaveLength(2));
  expect(writes[1].targets.map(t => t.group_id)).toEqual(writes[0].targets.map(t => t.group_id));
  await user.selectOptions(filter, "normal");
  expect(screen.getByText("all-normal")).toBeVisible();
  expect(screen.queryByText("partial-normal")).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "上一页" })).toBeDisabled();
  await user.selectOptions(filter, "unconfirmed");
  expect(screen.getByText("partial-normal")).toBeVisible();
  expect(screen.getByText("pending-price")).toBeVisible();
  expect(screen.getByText("not-checked")).toBeVisible();
  expect(screen.queryByText("abnormal-1")).not.toBeInTheDocument();
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "gpt-6-astra");
  await user.selectOptions(filter, "normal");
  expect(screen.getByText("partial-normal")).toBeVisible();
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "gpt-5.6-sol");
  expect(screen.getByText("abnormal-1")).toBeVisible();
  expect(screen.queryByText("partial-normal")).not.toBeInTheDocument();
  view.unmount();
  view = mount("price-filter-fixture");
  expect(screen.getByLabelText("单价是否异常筛选")).toHaveValue("normal");
  expect(screen.getByLabelText("检测模型筛选")).toHaveValue("gpt-5.6-sol");
  view.unmount();
  mount("price-other-user");
  expect(screen.getByLabelText("单价是否异常筛选")).toHaveValue("");
}, 20_000);

it("filters unconfirmed prices by numerical agreement and remembers the new selection", async () => {
  const data = fixtures().slice(0, 1), template = data[0].targets[0];
  const models = ["codex-auto-review", "gpt-6-astra"];
  const usage = {status:"matched", input_price:.2, output_price:1.2, input_tokens:100, output_tokens:10} as SubUsage;
  data[0].targets = ["same-price", "different-price", "no-price", "pending-price"].map((name,i) => ({
    ...template, group_id:i+1, name, result:null,
    models:models.map(model => ({model,state:"done",message:"",result:{...template.result!,model,availability:{...template.result!.availability,usage:{...usage,
      ...(i===1 && model==="codex-auto-review" ? {input_price:5,output_price:30}:{}),
      ...(i===2 ? {input_price:null,output_price:null}:{}),
      ...(i===3 ? {status:"pending" as const}:{})
    }}}})),
  }));
  const writes: any[] = [];
  vi.stubGlobal("fetch",vi.fn(async(input:string,init?:RequestInit) => {
    if(init?.method==="POST") {writes.push(JSON.parse(String(init.body)));return Response.json({});}
    return Response.json({data:input.endsWith("/accounts")?data:input.endsWith("/prices")?models.map(model=>({model,input:.2,output:1.2,verified:false})):[]});
  }));
  const user=userEvent.setup();let view=mount("unconfirmed-price-filter");
  const filter=await screen.findByLabelText("单价是否异常筛选");
  await user.selectOptions(screen.getByLabelText("检测模型筛选"),"codex-auto-review");
  await user.selectOptions(filter,"unconfirmed_match");
  expect(await screen.findByText("same-price")).toBeVisible();
  expect(screen.queryByText("different-price")).not.toBeInTheDocument();
  expect(screen.queryByText("no-price")).not.toBeInTheDocument();
  expect(screen.queryByText("pending-price")).not.toBeInTheDocument();
  expect(screen.getByText("参考价未确认")).toBeVisible();
  await user.selectOptions(filter,"unconfirmed_mismatch");
  expect(screen.getByText("different-price")).toBeVisible();
  expect(screen.queryByText("same-price")).not.toBeInTheDocument();
  await user.click(screen.getByRole("button",{name:"检测所选模型 · 1 个渠道"}));
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  expect(writes[0].targets).toEqual([{account_id:"one",group_id:2,models:["codex-auto-review"]}]);
  await user.selectOptions(screen.getByLabelText("检测模型筛选"),"gpt-6-astra");
  expect(screen.queryByText("different-price")).not.toBeInTheDocument();
  await user.selectOptions(screen.getByLabelText("检测模型筛选"),"codex-auto-review");
  view.unmount(); view=mount("unconfirmed-price-filter");
  expect(screen.getByLabelText("单价是否异常筛选")).toHaveValue("unconfirmed_mismatch");
  expect(await screen.findByText("different-price")).toBeVisible();
  await user.selectOptions(screen.getByLabelText("单价是否异常筛选"),"unconfirmed_match");
  view.unmount(); mount("unconfirmed-price-filter");
  expect(screen.getByLabelText("单价是否异常筛选")).toHaveValue("unconfirmed_match");
  expect(await screen.findByText("same-price")).toBeVisible();
});

it("shows shared channel quality and filters it without changing the model availability result", async () => {
  const data = fixtures().slice(0, 1);
  const target = data[0].targets[0];
  target.history = { total: 4, successful: 4, passed: 2 };
  target.quality_check = { history_scope: "account_group", source_id: "source", provider: "p", model: "gpt-6-astra", verdict: "fail", text: "shared answer 20", checked_at: 200, duration_ms: 99 };
  const availability = target.result!.availability;
  expect(groupQualityResult(target)?.availability).toBe(availability);
  expect(target.result!.verdict).toBe("pass");
  vi.stubGlobal("fetch", vi.fn(async (input: string) => new Response(JSON.stringify({ data: input.includes("/accounts") ? data : [] }))));
  mount("shared-quality-fixture");
  const user = userEvent.setup();
  await screen.findByRole("button", {name:/查看 one same-group 的回复与诊断/});
  const table = screen.getAllByRole("table").find(t => t.textContent?.includes("Astra 降智"))!;
  expect(table).toHaveTextContent("50.0%");
  expect(table).toHaveTextContent("降智");
  expect(table).toHaveTextContent("可用");
  await user.click(screen.getByRole("button", {name:/查看 one same-group 的回复与诊断/}));
  expect(await screen.findByText("shared answer 20")).toBeVisible();
  expect(screen.getByRole("dialog")).toHaveTextContent("test");
});

it("runs standalone Astra quality checks for every filtered page regardless of the selected model", async () => {
  const data = fixtures();
  const first = data[0].targets[0];
  data[0].targets = Array.from({ length: 30 }, (_, i) => ({
    ...first,
    group_id: i + 1,
    name: `selected-${i + 1}`,
    models: [
      {
        model: "gpt-6-astra",
        state: "done",
        message: "",
        result: first.result,
      },
      {
        model: "gpt-5.6-sol",
        state: "done",
        message: "",
        result: { ...first.result!, model: "gpt-5.6-sol" },
      },
    ],
  }));
  data[0].targets[28].platform = "anthropic";
  data[0].targets[29].billing = { rate: 2, source: "key", checked_at: 1, published_units: fixtureUnits };
  const writes: { path: string; body: unknown }[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      const { pathname } = new URL(input, location.origin);
      if (init?.method === "POST") {
        writes.push({ path: pathname, body: JSON.parse(init.body as string) });
        return new Response('{"queued":true}', { status: 202 });
      }
      return new Response(
        JSON.stringify(
          pathname.endsWith("/channels") ? { data: [], labels: {} } : { data },
        ),
      );
    }),
  );
  const user = userEvent.setup();
  mount();
  await screen.findByRole("table");
  // This case verifies batch scope, not per-keystroke rendering. Paste the
  // final filter once instead of mounting eight intermediate result pages.
  await user.click(screen.getByLabelText("搜索 sub2api 分组"));
  await user.paste("selected");
  await user.selectOptions(screen.getByLabelText("sub2api 账号筛选"), "one");
  await user.selectOptions(
    screen.getByLabelText("检测模型筛选"),
    "gpt-5.6-sol",
  );
  await user.selectOptions(screen.getByLabelText("平台筛选"), "openai");
  await user.selectOptions(screen.getByLabelText("倍率上限筛选"), "0.01");
  await user.selectOptions(screen.getByLabelText("可用性筛选"), "success");
  await user.selectOptions(screen.getByLabelText("降智筛选"), "pass");
  await user.click(screen.getByRole("button", { name: "下一页" }));
  expect(screen.getByRole("table").querySelectorAll("tbody tr")).toHaveLength(
    3,
  );
  await user.click(
    screen.getByRole("button", { name: "降智检测 · 28 个渠道" }),
  );
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  await waitFor(() =>
    expect(writes).toEqual([
      {
        path: "/analytics/v1/sub2api/quality-checks",
        body: {
          targets: Array.from({ length: 28 }, (_, i) => ({
            account_id: "one",
            group_id: i + 1,
          })),
        },
      },
    ]),
  );
});

it("refreshes Astra availability and model match from quality results without changing sibling models", async () => {
  const data = fixtures().slice(0, 1);
  const target = data[0].targets[0];
  const oldAstra = {
    ...target.result!,
    verdict: "fail",
    availability: {
      ...target.result!.availability,
      status: "error",
      ttft_ms: null,
      response_created_ms: null,
    },
  };
  const sibling = {
    ...target.result!,
    model: "gpt-5.6-sol",
    availability: {
      ...target.result!.availability,
      ttft_ms: 6500,
      response_created_ms: 6500,
      requested_model: "gpt-5.6-sol",
      response_model: "gpt-5.6-sol",
      model_match: "match" as const,
    },
  };
  target.models = [
    { model: "gpt-6-astra", state: "done", message: "", result: oldAstra },
    { model: "gpt-5.6-sol", state: "done", message: "", result: sibling },
  ];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      const { pathname } = new URL(input, location.origin);
      if (pathname.endsWith("/quality-checks") && init?.method === "POST") {
        const probe = {
          status: "success",
          text: "未知",
          ttft_ms: 200,
          response_created_ms: 200,
          duration_ms: 800,
          requested_model: "gpt-6-astra",
          response_model: "gpt-5.6-sol",
          model_match: "mismatch" as const,
        };
        target.models![0].result = {
          model: "gpt-6-astra",
          checked_at: 1800000000,
          verdict: "pass",
          availability: probe,
          quality: probe,
        };
        return new Response('{"queued":true}', { status: 202 });
      }
      return new Response(
        JSON.stringify(
          pathname.endsWith("/channels") ? { data: [], labels: {} } : { data },
        ),
      );
    }),
  );
  const user = userEvent.setup();
  const first = mount();
  await screen.findByRole("table");
  await user.selectOptions(
    screen.getByLabelText("检测模型筛选"),
    "gpt-5.6-sol",
  );
  expect(screen.getByRole("table")).toHaveTextContent("6.50 s");
  await user.click(screen.getByRole("button", { name: "降智检测 · 1 个渠道" }));
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  expect(await screen.findByText("不降智", { selector: "span" })).toBeVisible();
  expect(screen.getByRole("table")).toHaveTextContent("6.50 s");
  await user.selectOptions(
    screen.getByLabelText("检测模型筛选"),
    "gpt-6-astra",
  );
  const table = screen.getByRole("table");
  expect(within(table).getByText("可用", { exact: true })).toBeVisible();
  expect(within(table).getByRole("cell", { name: /^不匹配$/ })).toBeVisible();
  expect(table).toHaveTextContent("200 ms");
  await user.click(
    screen.getByRole("button", { name: "查看 one same-group 的回复与诊断" }),
  );
  expect(
    within(screen.getByRole("dialog")).getByRole("row", {
      name: "返回模型 gpt-5.6-sol",
    }),
  ).toBeVisible();
  first.unmount();
  mount();
  expect(await screen.findByRole("cell", { name: /^不匹配$/ })).toBeVisible();
});

it("shows multipliers as numbers, filters all-page batch targets, and restores persisted results", async () => {
  const data = fixtures();
  const writes: any[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_input: string, init?: RequestInit) => {
      if (init?.method === "POST") {
        writes.push(JSON.parse(init.body as string));
        return new Response('{"queued":true}', { status: 202 });
      }
      return new Response(JSON.stringify({ data }));
    }),
  );
  const user = userEvent.setup();
  const first = mount();
  expect(
    await screen.findByRole("columnheader", { name: "倍率" }),
  ).toBeVisible();
  await user.selectOptions(
    screen.getByLabelText("检测模型筛选"),
    "gpt-6-astra",
  );
  expect(await screen.findAllByText("0.01")).toHaveLength(2);
  expect(screen.getByText("不降智", { selector: "span" })).toBeVisible();
  expect(screen.getByText("降智", { selector: "span" })).toBeVisible();
  const table = screen.getByRole("table");
  expect(table.querySelectorAll(".latency-badge.fast")).toHaveLength(1);
  expect(table.querySelectorAll(".latency-badge.medium")).toHaveLength(1);
  await user.selectOptions(screen.getByLabelText("sub2api 账号筛选"), "two");
  await user.click(
    screen.getByRole("button", { name: "检测所选模型 · 1 个渠道" }),
  );
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  await waitFor(() =>
    expect(writes).toEqual([
      {
        targets: [{ account_id: "two", group_id: 1, models: ["gpt-6-astra"] }],
      },
    ]),
  );
  first.unmount();
  mount();
  expect(await screen.findByText("降智", { selector: "span" })).toBeVisible();
  expect(screen.getByLabelText("sub2api 账号筛选")).toHaveValue("two");
  expect(screen.getByLabelText("检测模型筛选")).toHaveValue("gpt-6-astra");
  expect(writes).toHaveLength(1);
});
it("creates an account without storing its password and supports the 2FA step", async () => {
  const writes: any[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_input: string, init?: RequestInit) => {
      if (init?.method === "POST") {
        writes.push(JSON.parse(init.body as string));
        return new Response(
          JSON.stringify(
            writes.length === 1
              ? { requires_2fa: true, challenge: "opaque" }
              : { queued: true },
          ),
          { status: 200 },
        );
      }
      return new Response('{"data":[]}');
    }),
  );
  const user = userEvent.setup();
  mount();
  await openSites();
  await user.click(screen.getByRole("button", { name: "添加账号" }));
  await user.type(screen.getByLabelText("站点地址"), "https://example.com");
  await user.type(screen.getByLabelText("用户名 / 邮箱"), "me@example.com");
  await user.type(screen.getByLabelText("账号密码"), "private-password");
  await user.click(screen.getByRole("button", { name: "连接并检测" }));
  await user.type(await screen.findByLabelText("六位验证码"), "123456");
  expect(screen.queryByLabelText("账号密码")).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "验证并检测" }));
  await waitFor(() => expect(writes).toHaveLength(2));
  expect(writes[1]).toEqual({ challenge: "opaque", totp_code: "123456" });
  expect(JSON.stringify(localStorage)).not.toContain("private-password");
  expect(JSON.stringify(sessionStorage)).not.toContain("private-password");
});
it("keeps busy accounts from duplicate checks and removes only after explicit selection", async () => {
  const data = fixtures();
  data[0].state = "running";
  data[0].targets[0].state = "running";
  const methods: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      if (init?.method) {
        methods.push(init.method);
        return new Response('{"ok":true}');
      }
      return Response.json({data: input.endsWith("/accounts") ? data : []});
    }),
  );
  const user = userEvent.setup();
  mount();
  await screen.findByLabelText("检测模型筛选");
  await user.selectOptions(
    screen.getByLabelText("检测模型筛选"),
    "gpt-6-astra",
  );
  const one = await screen.findByRole("button", {
    name: "检测 one same-group",
  });
  expect(one).toBeDisabled();
  expect(
    screen.getByRole("button", { name: "检测所选模型 · 1 个渠道" }),
  ).toBeEnabled();
  expect(
    screen.getByRole("button", { name: "降智检测 · 1 个渠道" }),
  ).toBeEnabled();
  await user.selectOptions(screen.getByLabelText("sub2api 账号筛选"), "one");
  expect(
    screen.getByRole("button", { name: "降智检测 · 0 个渠道" }),
  ).toBeDisabled();
  await user.selectOptions(screen.getByLabelText("sub2api 账号筛选"), "");
  await openSites();
  await user.click(screen.getByRole("button", { name: "移除账号 two" }));
  expect(methods).toHaveLength(0);
  const removal = screen.getByRole("dialog", { name: "移除站点账号" });
  expect(document.querySelector(".sub-account-list")).not.toHaveTextContent("确认移除");
  await user.click(within(removal).getByRole("button", { name: "确认移除" }));
  await waitFor(() => expect(methods).toEqual(["DELETE"]));
});
it("isolates row submissions by account, group and check kind, including out-of-order failures", async () => {
  const data = fixtures();
  data[0].targets.push({ ...data[0].targets[0], group_id: 2, name: "second-group" });
  const requests: { path: string; body: any; finish: (response: Response) => void }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    if (init?.method === "POST") return new Promise<Response>(finish => {
      requests.push({ path: input, body: JSON.parse(String(init.body)), finish });
    });
    return new Response(JSON.stringify({ data: input.endsWith("/accounts") ? data : [] }));
  }));
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = mount("scoped-checks", client);
  const compact = await screen.findByRole("button", { name: "检测 one same-group 的远程压缩" });
  const tools = screen.getByRole("button", { name: "检测 one same-group 的 Tool use" });
  const sibling = screen.getByRole("button", { name: "检测 one second-group 的远程压缩" });
  const other = screen.getByRole("button", { name: "检测 two same-group" });
  await user.click(compact);
  expect(compact).toBeDisabled();
  expect(tools).toBeEnabled();
  expect(sibling).toBeEnabled();
  expect(other).toBeEnabled();
  expect(screen.getByRole("button", { name: "检测 one same-group" })).toBeEnabled();
  await user.click(tools);
  await user.click(other);
  expect(requests).toHaveLength(3);
  expect(tools).toBeDisabled();
  expect(other).toBeDisabled();
  await user.click(compact);
  expect(requests).toHaveLength(3);
  expect(requests[0].body.targets).toEqual([{ account_id: "one", group_id: 1 }]);
  expect(requests[1].path).toMatch(/tool-use-checks$/);
  requests[1].finish(new Response("检测提交失败", { status: 503 }));
  const failure = await screen.findByRole("dialog", { name: "渠道检测提交失败" });
  expect(within(failure).getByRole("alert")).toHaveTextContent("HTTP 503");
  await user.click(within(failure).getByRole("button", { name: "知道了" }));
  await waitFor(() => expect(tools).toBeEnabled());
  expect(compact).toBeDisabled();
  expect(other).toBeDisabled();
  data[0].state = "running";
  data[0].job_kind = "compaction";
  data[0].targets[0].state = "queued";
  data[0].targets[0].compaction_state = "running";
  requests[0].finish(new Response("{}", { status: 202 }));
  requests[2].finish(new Response("{}", { status: 202 }));
  await waitFor(() => expect(other).toBeEnabled());
  expect(compact).toBeDisabled();
  expect(tools).toBeEnabled();
  expect(sibling).toBeEnabled();
  expect(screen.getByRole("button", { name: "检测 one same-group" })).toBeEnabled();
  await user.click(sibling);
  expect(requests).toHaveLength(4);
  expect(requests[3].body.targets).toEqual([{ account_id: "one", group_id: 2 }]);
  requests[3].finish(new Response("{}", { status: 202 }));
  await waitFor(() => expect(sibling).toBeEnabled());
  view.unmount();
  client.clear();
});
it("filters models, derives rate options from other filters, applies inclusive caps and both sorts", async () => {
  const data = fixtures();
  data.push({
    ...data[1],
    id: "three",
    name: "three",
    email: "three@test.com",
  });
  data.forEach((a, i) => {
    a.targets = [
      {
        ...a.targets[0],
        billing: { rate: [0.2, 0.07, 0.1][i], source: "key", checked_at: 1, published_units: fixtureUnits },
        models: [
          {
            model: "gpt-6-astra",
            state: "done",
            message: "",
            result: a.targets[0].result,
          },
          {
            model: "gpt-5.6-sol",
            state: "done",
            message: "",
            result: {
              ...a.targets[0].result!,
              model: "gpt-5.6-sol",
              verdict: "not_applicable",
              availability: {
                ...a.targets[0].result!.availability,
                status: i === 1 ? "error" : "success",
              },
              quality: {
                status: "not_applicable",
                text: "",
                ttft_ms: null,
                response_created_ms: null,
                duration_ms: 0,
              },
            },
          },
        ],
      },
    ];
  });
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => new Response(JSON.stringify({ data }))),
  );
  const user = userEvent.setup();
  mount();
  await screen.findByRole("table");
  await user.selectOptions(
    screen.getByLabelText("检测模型筛选"),
    "gpt-5.6-sol",
  );
  await user.selectOptions(screen.getByLabelText("可用性筛选"), "success");
  const cap = screen.getByLabelText("倍率上限筛选");
  expect([...cap.querySelectorAll("option")].map((o) => o.value)).toEqual([
    "",
    "mismatch",
    "0.1",
    "0.2",
  ]);
  await user.selectOptions(screen.getByLabelText("倍率排序"), "asc");
  expect(
    screen.getByRole("table").querySelector("tbody tr")?.textContent,
  ).toContain("three");
  await user.selectOptions(screen.getByLabelText("倍率排序"), "desc");
  expect(
    screen.getByRole("table").querySelector("tbody tr")?.textContent,
  ).toContain("one");
  await user.selectOptions(cap, "0.1");
  expect(screen.getByRole("table").querySelectorAll("tbody tr")).toHaveLength(
    1,
  );
  expect(screen.getByRole("table")).toHaveTextContent("three");
  expect(screen.getByRole("table")).toHaveTextContent("降智");
  expect(
    screen.getByRole("columnheader", { name: "Astra 降智" }),
  ).toBeVisible();
  expect(screen.queryByText(/每个分组独立测试/)).not.toBeInTheDocument();
  expect(screen.queryByText("gpt-6-astra · Responses")).not.toBeInTheDocument();
});

it("shows actual model multipliers and keeps rate filters and sorting consistent with the discrepancy label", async () => {
  const data = fixtures();
  data[0].targets[0].billing!.rate = .3;
  data[1].targets[0].billing!.rate = .4;
  data[0].targets[0].observed_rates = { "gpt-6-astra": { rate: 3, observed_at: Math.floor(Date.now()/1000), units: { input: 1, output: 1 } } };
  data[1].targets[0].observed_rates = { "gpt-6-astra": { rate: .4, observed_at: Math.floor(Date.now()/1000), units: { input: 1, output: 1 } } };
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ data })));
  const user = userEvent.setup();
  const view = mount("observed-rate-filter");
  await screen.findByRole("table");
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "gpt-6-astra");
  expect(screen.getByLabelText("倍率不一致")).toBeVisible();
  expect([...screen.getByLabelText("倍率上限筛选").querySelectorAll("option")].map(option => option.value)).toEqual(["", "mismatch", "0.4", "3"]);
  await user.selectOptions(screen.getByLabelText("倍率排序"), "asc");
  expect(screen.getByRole("table").querySelector("tbody tr")).toHaveTextContent("two");
  await user.selectOptions(screen.getByLabelText("倍率上限筛选"), "0.4");
  expect(screen.getByRole("table").querySelectorAll("tbody tr")).toHaveLength(1);
  expect(screen.queryByLabelText("倍率不一致")).not.toBeInTheDocument();
  await user.selectOptions(screen.getByLabelText("倍率上限筛选"), "mismatch");
  expect(screen.getByRole("table").querySelectorAll("tbody tr")).toHaveLength(1);
  expect(screen.getByRole("table")).toHaveTextContent("one");
  expect(screen.getByLabelText("倍率不一致")).toBeVisible();
  expect(screen.queryByRole("option", { name: /NaN/ })).not.toBeInTheDocument();
  view.unmount();
  mount("observed-rate-filter");
  await screen.findByRole("table");
  expect(screen.getByLabelText("倍率上限筛选")).toHaveValue("mismatch");
  expect(screen.getByRole("table").querySelectorAll("tbody tr")).toHaveLength(1);
  await user.selectOptions(screen.getByLabelText("倍率上限筛选"), "");
  expect(screen.getByRole("table").querySelectorAll("tbody tr")).toHaveLength(2);
});

it("preselects successful models and imports into the selected source key at the selected position", async () => {
  const data = fixtures().slice(0, 1),
    writes: any[] = [];
  data[0].targets[0].models = [
    {
      model: "gpt-6-astra",
      state: "done",
      message: "",
      result: data[0].targets[0].result,
    },
    {
      model: "gpt-5.6-sol",
      state: "done",
      message: "",
      result: {
        ...data[0].targets[0].result!,
        model: "gpt-5.6-sol",
        verdict: "not_applicable",
      },
    },
    {
      model: "gpt-5.5",
      state: "done",
      message: "",
      result: {
        ...data[0].targets[0].result!,
        model: "gpt-5.5",
        availability: {
          ...data[0].targets[0].result!.availability,
          status: "error",
        },
      },
    },
  ];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
    if (input.endsWith("/import-status")) return Response.json({ state: "idle", job_kind: "", can_import: true });
      const u = new URL(input);
      if (u.pathname.endsWith("/sub2api/channels") && init?.method === "POST") {
        writes.push(JSON.parse(init?.body as string));
        return new Response(JSON.stringify({ message: "已临时添加至第 2 位" }));
      }
      if (u.pathname.endsWith("/sources"))
        return new Response(
          JSON.stringify({
            data: [
              { id: "source", name: "DigitalOcean", base: "https://do.test" },
            ],
          }),
        );
      if (u.pathname.endsWith("/channel-options"))
        return new Response(
          JSON.stringify({
            supported: true,
            revision: "revision-1",
            keys: [{ key_id: "key-target", position: 2, prefix: "masked" }],
            channels: [
              { provider: "existing", model: "gpt-6-astra" },
              { provider: "existing", model: "gpt-5.6-sol" },
            ],
          }),
        );
      return Response.json({data: input.endsWith("/accounts") ? data : []});
    }),
  );
  const user = userEvent.setup();
  mount();
  await screen.findByRole("table");
  await user.selectOptions(
    screen.getByLabelText("检测模型筛选"),
    "gpt-6-astra",
  );
  await user.click(screen.getByRole("button", { name: "添加到渠道" }));
  const dialog = screen.getByRole("dialog");
  expect(
    await within(dialog).findByRole("checkbox", { name: "gpt-6-astra" }, {timeout:4000}),
  ).toBeChecked();
  expect(
    within(dialog).getByRole("checkbox", { name: "gpt-5.6-sol" }),
  ).toBeChecked();
  expect(
    within(dialog).getByRole("checkbox", { name: /gpt-5.5/ }),
  ).toBeDisabled();
  await user.selectOptions(
    within(dialog).getByLabelText("添加到 uni-api 来源"),
    "source",
  );
  await waitFor(() =>
    expect(within(dialog).getByLabelText("添加到 API key")).toBeEnabled(),
  );
  await user.selectOptions(
    within(dialog).getByLabelText("添加到 API key"),
    "key-target",
  );
  await waitFor(() =>
    expect(within(dialog).getByLabelText("渠道添加位置")).toBeEnabled(),
  );
  await user.selectOptions(within(dialog).getByLabelText("渠道添加位置"), "2");
  expect(within(dialog).getByLabelText("gpt-6-astra 的路由位置")).toBeDisabled();
  expect(within(dialog).getByLabelText("gpt-5.6-sol 的路由位置")).toHaveValue("2");
  await user.selectOptions(within(dialog).getByLabelText("渠道添加位置"), "per-model");
  expect(within(dialog).getByLabelText("gpt-6-astra 的路由位置")).toBeEnabled();
  await user.selectOptions(within(dialog).getByLabelText("gpt-6-astra 的路由位置"), "1");
  await user.selectOptions(within(dialog).getByLabelText("渠道添加位置"), "2");
  expect(within(dialog).getByLabelText("gpt-6-astra 的路由位置")).toHaveValue("2");
  expect(within(dialog).getByLabelText("gpt-6-astra 的路由位置")).toBeDisabled();
  const add = within(dialog).getByRole("button", { name: "添加到渠道" });
  await waitFor(() => expect(add).toBeEnabled());
  await user.click(add);
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0]).toEqual({
    account_id: "one",
    group_id: 1,
    source_id: "source",
    api_key_id: "key-target",
    models: ["gpt-6-astra", "gpt-5.6-sol"],
    position: 2,
    positions: {"gpt-6-astra":2,"gpt-5.6-sol":2},
    protocols: {"gpt-6-astra":"responses","gpt-5.6-sol":"responses"},
    revision: "revision-1",
  });
  expect(JSON.stringify(writes)).not.toContain("secret");
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "添加到渠道" })).not.toBeInTheDocument());
});

it("filters compaction across all pages, queues by group and reports site evidence separately from import policy", async () => {
  const data = fixtures().slice(0, 1);
  const template = data[0].targets[0];
  data[0].targets = Array.from({ length: 27 }, (_, i) => ({ ...template, group_id: i + 1, name: `compact-${i + 1}`,
    compaction: { status: "supported", model: "gpt-5.6-sol", checked_at: 10, attempts: [] } }));
  data[0].targets.push({ ...template, group_id: 28, name: "no-compact", compaction: { status: "unsupported", checked_at: 10, attempts: [] } },
    { ...template, group_id: 29, name: "unknown-compact" });
  const writes: { targets: {group_id: number; models?: string[]}[] }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    if (init?.method === "POST") { writes.push(JSON.parse(String(init.body))); return new Response("{}", {status:202}); }
    return new Response(JSON.stringify({ data: input.endsWith("/accounts") ? data : [] }));
  }));
  const user = userEvent.setup();
  const view = mount("compaction-filter");
  const filter = await screen.findByLabelText("是否支持压缩筛选");
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "gpt-6-astra");
  await user.selectOptions(filter, "supported");
  await screen.findByText("compact-1");
  expect(screen.queryByText("no-compact")).not.toBeInTheDocument();
  await user.selectOptions(screen.getByLabelText("选择检测项目"), "compaction");
  expect(writes).toHaveLength(0);
  await user.click(screen.getByRole("button", {name:"压缩检测 · 27 个渠道"}));
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0].targets.map(t => t.group_id)).toEqual(Array.from({length:27}, (_,i)=>i+1));
  expect(writes[0].targets.every(t => !t.models)).toBe(true);
  await user.click(screen.getAllByRole("button", {name:"添加到渠道"})[0]);
  await screen.findByRole("button", {name:"关闭添加渠道"}, {timeout: 3000});
  expect(within(screen.getByRole("dialog")).getByRole("combobox", {name:"远程压缩策略"})).toHaveValue("auto");
  expect(within(screen.getByRole("dialog")).getByText("支持压缩")).toBeVisible();
  await user.click(screen.getByRole("button", {name:"关闭添加渠道"}));
  await user.selectOptions(filter,"unsupported");
  await user.click(screen.getByRole("button", {name:"添加到渠道"}));
  await screen.findByRole("button", {name:"关闭添加渠道"}, {timeout: 3000});
  expect(within(screen.getByRole("dialog")).getByRole("combobox", {name:"远程压缩策略"})).toHaveValue("auto");
  expect(within(screen.getByRole("dialog")).getByText("不支持压缩")).toBeVisible();
  await user.click(screen.getByRole("button", {name:"关闭添加渠道"}));
  view.unmount();
  mount("compaction-filter");
  expect(screen.getByLabelText("是否支持压缩筛选")).toHaveValue("unsupported");
  expect(screen.getByLabelText("选择检测项目")).toHaveValue("compaction");
}, 10000);

it("filters Tool use across pages, remembers the filter, and queues only selected groups without prescribing a model", async () => {
  const data = fixtures().slice(0, 1);
  const template = data[0].targets[0];
  data[0].targets = Array.from({ length: 27 }, (_, i) => ({ ...template, group_id: i + 1, name: `tool-${i + 1}`,
    tool_use: { status: "supported", model: "gpt-5.6-sol", checked_at: 10, attempts: [] } }));
  data[0].targets.push(
    { ...template, group_id: 28, name: "no-tools", tool_use: { status: "unsupported", model: "gpt-5.6-sol", checked_at: 11,
      message: "已提供 exec，但响应返回 NO_EXEC", attempts: [{status:"unsupported", text:"NO_EXEC", requested_model:"gpt-5.6-sol", http_status:200, duration_ms:300, ttft_ms:null}] } },
    { ...template, group_id: 29, name: "tool-error", tool_use: { status: "error", model:"gpt-5.6-sol", checked_at: 10, attempts: [] } },
    { ...template, group_id: 30, name: "tool-unknown" },
  );
  const writes: {path:string; targets: {group_id:number;models?:string[]}[]}[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    if (init?.method === "POST") {writes.push({path:new URL(input).pathname,...JSON.parse(String(init.body))});return new Response("{}",{status:202});}
    return new Response(JSON.stringify({ data: input.endsWith("/accounts") ? data : [] }));
  }));
  const user=userEvent.setup();
  const view=mount("tool-filter");
  const filter=await screen.findByLabelText("Tool use 是否支持筛选");
  await user.selectOptions(screen.getByLabelText("检测模型筛选"),"gpt-5.6-sol");
  await user.selectOptions(filter,"supported");
  await screen.findByText("tool-1");
  expect(screen.queryByText("no-tools")).not.toBeInTheDocument();
  await user.click(screen.getByRole("button",{name:"下一页"}));
  expect(screen.getByRole("table").querySelectorAll("tbody tr")).toHaveLength(2);
  await user.selectOptions(screen.getByLabelText("选择检测项目"), "tool-use");
  await user.click(screen.getByRole("button",{name:"Tool use 检测 · 27 个渠道"}));
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  await waitFor(()=>expect(writes).toHaveLength(1));
  expect(writes[0].path).toBe("/analytics/v1/sub2api/tool-use-checks");
  expect(writes[0].targets.map(t=>t.group_id)).toEqual(Array.from({length:27},(_,i)=>i+1));
  expect(writes[0].targets.every(t=>!t.models)).toBe(true);
  await user.selectOptions(filter,"unsupported");
  expect(screen.getByText("no-tools")).toBeVisible();
  expect(screen.getByRole("button",{name:"上一页"})).toBeDisabled();
  await user.click(screen.getByRole("button",{name:"查看 one no-tools 的回复与诊断"}));
  const dialog=within(screen.getByRole("dialog"));
  expect(dialog.getByText("已提供 exec，但响应返回 NO_EXEC")).toBeVisible();
  expect(dialog.getByText("NO_EXEC")).toBeVisible();
  expect(dialog.getAllByText("gpt-5.6-sol").length).toBeGreaterThan(0);
  await user.click(screen.getByRole("button",{name:"关闭检测详情"}));
  await user.click(screen.getByRole("button",{name:"检测 one no-tools 的 Tool use"}));
  await waitFor(()=>expect(writes).toHaveLength(2));
  expect(writes[1].targets).toEqual([{account_id:"one",group_id:28}]);
  await user.selectOptions(filter,"error");expect(screen.getByText("tool-error")).toBeVisible();
  await user.selectOptions(filter,"untested");expect(screen.getByText("tool-unknown")).toBeVisible();
  view.unmount();mount("tool-filter");
  expect(screen.getByLabelText("Tool use 是否支持筛选")).toHaveValue("untested");
});

it("all-models groups channels and probes all supported models despite available/pass filters", async () => {
  const data = fixtures();
  const writes: any[] = [];
  data[0].targets[0].billing = { rate: 0.18, source: "key", checked_at: 1, published_units: fixtureUnits };
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      if (init?.method === "POST") {
        writes.push(JSON.parse(init.body as string));
        return new Response('{"queued":true}');
      }
      return Response.json({data: input.endsWith("/accounts") ? data : []});
    }),
  );
  const user = userEvent.setup();
  mount();
  await screen.findByRole("table");
  expect(screen.getByRole("columnheader", { name: "模型" })).toBeVisible();
  expect(screen.getByRole("table").querySelectorAll("tbody tr")).toHaveLength(
    2,
  );
  await user.selectOptions(screen.getByLabelText("可用性筛选"), "success");
  await user.selectOptions(screen.getByLabelText("降智筛选"), "pass");
  await user.selectOptions(screen.getByLabelText("倍率上限筛选"), "0.18");
  const table = screen.getByRole("table");
  expect(table.querySelectorAll("tbody tr")).toHaveLength(1);
  const availability = within(table).getByText(`1/${SUB_MODELS.length} 可用`).closest(".tip-target")!;
  fireEvent.focus(availability);
  expect(await screen.findByRole("tooltip")).toHaveTextContent(`${SUB_MODELS.length - 1} 个未检测`);
  fireEvent.blur(availability);
  const latencyIndex = within(table)
    .getAllByRole("columnheader")
    .findIndex((h) => h.textContent === "首字延迟");
  expect(
    table.querySelector("tbody tr")?.children[latencyIndex],
  ).toHaveTextContent("—");
  await user.click(
    screen.getByRole("button", { name: "检测全部模型 · 1 个渠道" }),
  );
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0]).toEqual({
    targets: [{ account_id: "one", group_id: 1, models: [...SUB_MODELS] }],
  });
  const rowCheck = screen.getByRole("button", { name: "检测 one same-group" });
  await waitFor(() => expect(rowCheck).toBeEnabled());
  await user.click(rowCheck);
  await waitFor(() => expect(writes).toHaveLength(2));
  expect(writes[1]).toEqual({...writes[0],manual:true});
  await user.click(
    screen.getByRole("button", { name: "查看 one same-group 的回复与诊断" }),
  );
  const details = screen.getByRole("dialog");
  for (const model of SUB_MODELS) {
    await user.selectOptions(within(details).getByLabelText("查看模型"), model);
    expect(
      within(details).getByRole("table", { name: `${model} 检测详情` }),
    ).toBeVisible();
  }
  await user.click(
    within(details).getByRole("button", { name: "关闭检测详情" }),
  );
  await user.click(screen.getByRole("button", { name: "添加到渠道" }));
  const dialog = screen.getByRole("dialog");
  expect(
    await within(dialog).findByRole("checkbox", { name: "gpt-6-astra" }),
  ).toBeChecked();
  expect(
    within(dialog).getByRole("checkbox", { name: "gpt-5.6-sol" }),
  ).toBeDisabled();
  expect(within(dialog).getByRole("checkbox", {name:"gpt-5.6-sol"}).closest("label")).toHaveTextContent("未检测");
});

it("specific model uses Astra group quality and only tests the selected model", async () => {
  const data = fixtures();
  const writes: any[] = [];
  data.forEach((a) => {
    a.targets[0].models = [
      {
        model: "gpt-6-astra",
        state: "done",
        message: "",
        result: a.targets[0].result,
      },
      {
        model: "gpt-5.6-sol",
        state: "done",
        message: "",
        result: {
          ...a.targets[0].result!,
          model: "gpt-5.6-sol",
          verdict: "not_applicable",
          quality: {
            status: "not_applicable",
            text: "",
            ttft_ms: null,
            response_created_ms: null,
            duration_ms: 0,
          },
        },
      },
    ];
  });
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      if (init?.method === "POST") {
        writes.push(JSON.parse(init.body as string));
        return new Response('{"queued":true}');
      }
      return Response.json({data: input.endsWith("/accounts") ? data : []});
    }),
  );
  const user = userEvent.setup();
  mount();
  await screen.findByRole("table");
  await user.selectOptions(
    screen.getByLabelText("检测模型筛选"),
    "gpt-5.6-sol",
  );
  await user.selectOptions(screen.getByLabelText("降智筛选"), "pass");
  await user.selectOptions(screen.getByLabelText("可用性筛选"), "success");
  const table = screen.getByRole("table");
  expect(table.querySelectorAll("tbody tr")).toHaveLength(1);
  expect(table).toHaveTextContent("one");
  expect(table).toHaveTextContent("gpt-5.6-sol");
  expect(table).toHaveTextContent("不降智");
  await user.click(
    screen.getByRole("button", { name: "检测所选模型 · 1 个渠道" }),
  );
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0].targets).toEqual([
    { account_id: "one", group_id: 1, models: ["gpt-5.6-sol"] },
  ]);
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "");
  await waitFor(() => expect(screen.getByRole("table")).toHaveTextContent(`2/${SUB_MODELS.length} 可用`));
  await user.click(
    screen.getByRole("button", { name: "检测全部模型 · 1 个渠道" }),
  );
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  await waitFor(() => expect(writes).toHaveLength(2));
  expect(writes[1].targets[0].models).toEqual([...SUB_MODELS]);
});

it("all-model batch spans all filtered pages and includes failed and untested siblings", async () => {
  const data = fixtures().slice(0, 1);
  const first = data[0].targets[0];
  data[0].targets = Array.from({ length: 28 }, (_, i) => ({
    ...first,
    group_id: i + 1,
    name: "group-" + (i + 1),
    models: [
      {
        model: "gpt-6-astra",
        state: "done",
        message: "",
        result: first.result,
      },
      {
        model: "gpt-5.5",
        state: "done",
        message: "",
        result: {
          ...first.result!,
          model: "gpt-5.5",
          availability: { ...first.result!.availability, status: "error" },
        },
      },
    ],
  }));
  const writes: any[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      if (init?.method === "POST") {
        writes.push(JSON.parse(init.body as string));
        return new Response('{"queued":true}');
      }
      return Response.json({data: input.endsWith("/accounts") ? data : []});
    }),
  );
  const user = userEvent.setup();
  mount();
  await screen.findByRole("table");
  await user.selectOptions(screen.getByLabelText("可用性筛选"), "error");
  expect(screen.getByRole("table").querySelectorAll("tbody tr")).toHaveLength(
    25,
  );
  const status = screen.getAllByText(/可用$/).find(element => element.closest("td"))!.closest(".tip-target")!;
  fireEvent.focus(status);
  expect(await screen.findByRole("tooltip")).toHaveTextContent("1 个失败");
  fireEvent.blur(status);
  await user.click(screen.getByRole("button", { name: "下一页" }));
  expect(screen.getByRole("table").querySelectorAll("tbody tr")).toHaveLength(
    3,
  );
  await user.click(
    screen.getByRole("button", { name: "检测全部模型 · 28 个渠道" }),
  );
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0].targets).toHaveLength(28);
  for (const target of writes[0].targets)
    expect(target.models).toEqual([...SUB_MODELS]);
});

it("shows model matching separately from availability, including missing and historical metadata", async () => {
  const data = fixtures().slice(0, 1),
    target = data[0].targets[0];
  const statuses = [
    "match",
    "mismatch",
    "missing",
    "invalid",
    undefined,
    "unavailable",
  ] as const;
  const fixtureModels = ["gpt-6-astra", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna", "gpt-5.5", "codex-auto-review"];
  fixtureModels.push(...SUB_MODELS.filter(model => !fixtureModels.includes(model)));
  target.models = fixtureModels.map((model, index) => ({
    model,
    state: "done",
    message: "",
    result: {
      ...target.result!,
      model,
      availability: {
        ...target.result!.availability,
        status: index === 5 ? "error" : "success",
        requested_model: model,
        response_model: index === 0 ? model : index === 1 ? "gpt-5.6-luna" : "",
        model_match: statuses[index],
      },
    },
  }));
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string) => {
      if (new URL(input).pathname.endsWith("/sources"))
        return new Response('{"data":[]}');
      return Response.json({data: input.endsWith("/accounts") ? data : []});
    }),
  );
  const user = userEvent.setup();
  mount();
  const table = await screen.findByRole("table");
  const headers = within(table).getAllByRole("columnheader");
  const column = headers.findIndex((h) => h.textContent?.includes("模型匹配"));
  expect(column).toBeGreaterThan(0);
  const summary = table.querySelector("tbody tr")!.children[column];
  expect(summary).toHaveTextContent(`1/${SUB_MODELS.length} 匹配`);
  const modelStatus = summary.querySelector(".tip-target")!;
  fireEvent.focus(modelStatus);
  const diagnostic = await screen.findByRole("tooltip");
  for (const label of ["不匹配", "未返回", "格式无效", "待补测", "无法判定"])
    expect(diagnostic).toHaveTextContent(label);
  fireEvent.blur(modelStatus);
  const expected = [
    "匹配",
    "不匹配",
    "未返回",
    "格式无效",
    "待补测",
    "无法判定",
  ];
  for (let i = 0; i < SUB_MODELS.length; i++) {
    await user.selectOptions(
      screen.getByLabelText("检测模型筛选"),
      fixtureModels[i],
    );
    const currentTable=await screen.findByRole("table");
    const currentHeaders = within(currentTable).getAllByRole("columnheader");
    const currentColumn = currentHeaders.findIndex((h) =>
      h.textContent?.includes("模型匹配"),
    );
    const cell = currentTable.querySelector("tbody tr")!.children[currentColumn];
    expect(
      within(cell as HTMLElement).getByText(expected[i] || "待补测", { exact: true }),
    ).toBeVisible();
  }
  await user.selectOptions(
    screen.getByLabelText("检测模型筛选"),
    "gpt-5.6-sol",
  );
  const selectedTable=await screen.findByRole("table");
  const row = selectedTable.querySelector("tbody tr")!;
  const matchCell =
    row.children[
      within(selectedTable)
        .getAllByRole("columnheader")
        .findIndex((h) => h.textContent?.includes("模型匹配"))
    ];
  expect(within(matchCell as HTMLElement).getByText("不匹配")).toHaveClass(
    "fail",
  );
  await user.click(
    screen.getByRole("button", { name: "查看 one same-group 的回复与诊断" }),
  );
  const details = screen.getByRole("dialog");
  expect(
    within(details).getByRole("row", { name: "请求模型 gpt-5.6-sol" }),
  ).toBeVisible();
  expect(
    within(details).getByRole("row", { name: "返回模型 gpt-5.6-luna" }),
  ).toBeVisible();
  await user.click(
    within(details).getByRole("button", { name: "关闭检测详情" }),
  );
  await user.click(screen.getByRole("button", { name: "添加到渠道" }));
  await waitFor(() => {
    expect(
      within(screen.getByRole("dialog")).getByRole("checkbox", {
        name: "gpt-5.6-sol",
      }),
    ).toBeChecked();
  }, { timeout: 5_000 });
}, 15_000);

it("filters quality thresholds from successful history and applies the selection to batch checks", async () => {
  const data = fixtures().slice(0, 1);
  const template = data[0].targets[0];
  data[0].targets = [0, 89, 90, 95, 100].map((passed, i) => ({
    ...template,
    group_id: i + 1,
    name: `probability-${passed}`,
    // Failed requests increase total, never the probability denominator.
    history: { passed, successful: 100, total: 120 },
  }));
  data[0].targets.push({ ...template, group_id: 6, name: "no-success", history: { passed: 0, successful: 0, total: 3 } });
  const writes: { body: { targets: { group_id: number }[] } }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    if (init?.method === "POST") {
      writes.push({ body: JSON.parse(String(init.body)) });
      return new Response("{}", { status: 202 });
    }
    return new Response(JSON.stringify(input.endsWith("/accounts") ? { data } : { data: [], labels: {}, unavailable_sources: [] }));
  }));
  const user = userEvent.setup();
  let view = mount("quality-threshold");
  await screen.findByText("probability-100");
  const filter = screen.getByLabelText("不降智概率筛选");
  expect(within(filter).getAllByRole("option")).toHaveLength(12);
  expect(screen.getByText("100.0%")).toHaveClass("quality-perfect");
  expect(screen.getByText("90.0%")).toHaveClass("quality-partial");
  expect(screen.getByText("95.0%")).toHaveClass("quality-partial");
  expect(screen.getByText("89.0%")).toHaveClass("quality-poor");
  expect(screen.getByText("0.0%")).toHaveClass("quality-poor");
  await user.selectOptions(filter, "0");
  expect(screen.queryByText("no-success")).not.toBeInTheDocument();
  expect(screen.getByText("probability-0")).toBeVisible();
  await user.selectOptions(filter, "90");
  expect(screen.queryByText("probability-89")).not.toBeInTheDocument();
  expect(screen.getByText("probability-90")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "降智检测 · 3 个渠道" }));
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  expect(writes[0].body.targets.map((target) => target.group_id)).toEqual([3, 4, 5]);
  await user.selectOptions(filter, "100");
  expect(screen.queryByText("probability-95")).not.toBeInTheDocument();
  expect(screen.getByText("probability-100")).toBeVisible();
  view.unmount();
  view = mount("quality-threshold");
  expect(screen.getByLabelText("不降智概率筛选")).toHaveValue("100");
  await screen.findByText("probability-100");
  view.unmount();
  mount("quality-other");
  expect(screen.getByLabelText("不降智概率筛选")).toHaveValue("");
});

it("persists every filter per user and derives platform options from other filters", async () => {
  const data = fixtures();
  data[1].targets[0].platform = "anthropic";
  data[1].targets[0].billing!.rate = 0.2;
  vi.stubGlobal(
    "fetch",
    vi.fn(
      async (input: string) =>
        new Response(
          JSON.stringify(
            input.includes("/channels")
              ? { data: [], labels: {}, unavailable_sources: [] }
              : { data },
          ),
        ),
    ),
  );
  const user = userEvent.setup();
  let view = mount("alice");
  const platforms = await screen.findByLabelText("平台筛选");
  await waitFor(() =>
    expect(within(platforms).getAllByRole("option")).toHaveLength(3),
  );
  await user.selectOptions(screen.getByLabelText("倍率上限筛选"), "0.01");
  expect(
    within(platforms).queryByRole("option", { name: "anthropic" }),
  ).toBeNull();
  await user.selectOptions(platforms, "openai");
  await user.type(screen.getByLabelText("搜索 sub2api 分组"), "one");
  await user.selectOptions(screen.getByLabelText("sub2api 账号筛选"), "one");
  await user.selectOptions(
    screen.getByLabelText("检测模型筛选"),
    "gpt-6-astra",
  );
  await user.selectOptions(screen.getByLabelText("倍率排序"), "desc");
  await user.selectOptions(screen.getByLabelText("可用性筛选"), "success");
  await user.selectOptions(screen.getByLabelText("降智筛选"), "pass");
  view.unmount();
  view = mount("alice");
  await screen.findByText("不降智", { selector: "span" });
  for (const [label, value] of [
    ["搜索 sub2api 分组", "one"],
    ["sub2api 账号筛选", "one"],
    ["检测模型筛选", "gpt-6-astra"],
    ["倍率上限筛选", "0.01"],
    ["倍率排序", "desc"],
    ["可用性筛选", "success"],
    ["降智筛选", "pass"],
    ["平台筛选", "openai"],
  ])
    expect(screen.getByLabelText(label)).toHaveValue(value);
  view.unmount();
  mount("bob");
  expect(screen.getByLabelText("平台筛选")).toHaveValue("");
  expect(screen.getByLabelText("搜索 sub2api 分组")).toHaveValue("");
});

it("lists imported keys, replaces exact models and deletes only the chosen binding", async () => {
  const data = fixtures().slice(0, 1);
  const writes: any[] = [];
  let installed = [
    {
      account_id: "one",
      group_id: 1,
      source_id: "source",
      source_name: "Gateway",
      api_key_id: "key1",
      key_position: 1,
      key_prefix: "masked-one",
      provider: "sub2api-test1",
      protocol: "responses",
      name: "one-0.01",
      models: ["gpt-6-astra", "gpt-5.6-sol"],
      positions: { "gpt-6-astra": 2, "gpt-5.6-sol": 1 },
      revision: "boot:1",
      manageable: true,
    },
    {
      account_id: "one",
      group_id: 1,
      source_id: "source",
      source_name: "Gateway",
      api_key_id: "key2",
      key_position: 2,
      key_prefix: "masked-two",
      provider: "sub2api-test2",
      protocol: "responses",
      name: "one-0.01",
      models: ["gpt-6-astra"],
      positions: { "gpt-6-astra": 2 },
      revision: "boot:1",
      manageable: true,
    },
  ];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      let reply: unknown = { data };
      if (input.includes("channel-options"))
        reply = {
          provider: "sub2api-test1",
          supported: true,
          manageable: true,
          revision: installed[0]?.revision || "boot:3",
          keys: [
            { key_id: "key1", position: 1, prefix: "masked-one" },
            { key_id: "key2", position: 2, prefix: "masked-two" },
          ],
          channels: [{provider:"other",model:"gpt-6-astra"},{provider:"sub2api-test1",model:"gpt-6-astra"},{provider:"sub2api-test1",model:"gpt-5.6-sol"},{provider:"other",model:"gpt-5.6-sol"}],
        };
      else if (input.endsWith("/v1/sources"))
        reply = { data: [{ id: "source", name: "Gateway" }] };
      else if (new URL(input).pathname.endsWith("/v1/sub2api/channels")) {
        if (init?.method === "PATCH") {
          const body = JSON.parse(init.body as string);
          writes.push(body);
          installed = installed
            .filter(
              (i) =>
                body.action !== "delete" || i.api_key_id !== body.api_key_id,
            )
            .map((i) => ({
              ...i,
              revision: `boot:${writes.length + 1}`,
              models: i.api_key_id === body.api_key_id ? body.models : i.models,
            }));
          reply = { message: "已保存" };
        } else reply = { data: installed, labels: {}, unavailable_sources: [] };
      }
      return new Response(JSON.stringify(reply));
    }),
  );
  mount();
  const user = userEvent.setup();
  await user.click(
    await screen.findByRole("button", { name: "已添加 · 2 个 key" }),
  );
  let dialog = screen.getByRole("dialog");
  expect(within(dialog).getByText(/masked-one/)).toBeVisible();
  expect(within(dialog).getByText(/masked-two/)).toBeVisible();
  await user.click(within(dialog).getAllByRole("button", { name: "编辑" })[0]);
  await waitFor(() =>
    expect(
      within(dialog).getByRole("button", { name: "保存更改" }),
    ).toBeEnabled(),
  );
  expect(within(dialog).getByLabelText("gpt-6-astra 的路由位置")).toHaveValue("2");
  expect(within(dialog).getByLabelText("gpt-5.6-sol 的路由位置")).toHaveValue("1");
  expect(within(dialog).getByLabelText("渠道添加位置")).toHaveValue("per-model");
  for (const section of ["模型勾选", "模型重命名", "路由位置"]) {
    expect(within(dialog).getByRole("button", { name: `将${section}应用于所有已保存渠道` })).toBeEnabled();
  }
  expect(within(dialog).getByRole("button", { name: "应用全部于所有已保存渠道" })).toBeEnabled();
  expect(within(dialog).getByLabelText("gpt-6-astra 的路由位置")).toBeEnabled();
  await user.selectOptions(within(dialog).getByLabelText("gpt-6-astra 的路由位置"),"1");
  await user.click(
    within(dialog).getByRole("checkbox", { name: /gpt-5.6-sol/ }),
  );
  await user.click(within(dialog).getByRole("button", { name: "保存更改" }));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0]).toMatchObject({
    action: "replace",
    api_key_id: "key1",
    models: ["gpt-6-astra"],
    positions: {"gpt-6-astra":1},
    revision: "boot:1",
  });
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "添加到渠道" })).not.toBeInTheDocument());
  await user.click(await screen.findByRole("button", { name: "已添加 · 2 个 key" }));
  dialog = screen.getByRole("dialog", { name: "添加到渠道" });
  await waitFor(() => expect(within(dialog).getAllByRole("button", { name: "删除" })[0]).toBeEnabled());
  await user.click(within(dialog).getAllByRole("button", { name: "删除" })[0]);
  await user.click(within(screen.getByRole("dialog", { name: "删除渠道接入" })).getByRole("button", { name: "确认删除" }));
  await waitFor(() => expect(writes).toHaveLength(2));
  expect(writes[1]).toMatchObject({
    action: "delete",
    api_key_id: "key1",
    revision: "boot:2",
  });
  await waitFor(() =>
    expect(within(dialog).queryByText(/masked-one/)).toBeNull(),
  );
  expect(within(dialog).getByText(/masked-two/)).toBeVisible();
  await user.click(
    within(dialog).getByRole("button", { name: "新增接入" }),
  );
  await waitFor(() =>
    expect(within(dialog).getByLabelText("添加到 API key")).toHaveValue("key1"),
  );
});

it("keeps long replies out of the channel list and shows full fields in a dismissible dialog", async () => {
  const data = fixtures().slice(0, 1);
  const target = data[0].targets[0];
  const reply = "至少需要 21 个糖果。\n".repeat(100);
  target.result!.quality.text = reply;
  target.result!.quality.message = "完整降智诊断";
  target.result!.availability.response_created_ms = 200;
  target.message = "同步诊断信息";
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => new Response(JSON.stringify({ data }))),
  );
  const user = userEvent.setup();
  mount();
  const list = await screen.findByRole("table");
  expect(list).not.toHaveTextContent("至少需要 21 个糖果");
  expect(list).not.toHaveTextContent("同步诊断信息");
  const trigger = screen.getByRole("button", {
    name: "查看 one same-group 的回复与诊断",
  });
  await user.click(trigger);
  const dialog = screen.getByRole("dialog");
  const result = within(dialog).getByRole("table");
  const replyRow = within(result).getByRole("row", { name: /^降智回复/ });
  expect(within(replyRow).getByRole("cell").textContent).toBe(reply);
  expect(result).toHaveTextContent("完整降智诊断");
  expect(result).toHaveTextContent("同步诊断信息");
  expect(
    within(result).getByRole("row", { name: /^首字延迟/ }),
  ).toHaveTextContent("200 ms");
  expect(
    within(result).getByRole("row", { name: /^首个文本延迟/ }),
  ).toHaveTextContent("1.00 s");
  await user.selectOptions(
    within(dialog).getByLabelText("查看模型"),
    "gpt-5.6-sol",
  );
  expect(
    within(result).getByRole("row", { name: "最近检测 未检测" }),
  ).toBeVisible();
  expect(result).not.toHaveTextContent("至少需要 21 个糖果");
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(trigger).toHaveFocus();
});

it("syncs all idle accounts independently of channel filters and prevents repeat submissions", async () => {
  const data = fixtures();
  data.push({
    ...data[0],
    id: "busy",
    name: "busy",
    state: "running",
    targets: [],
  });
  const selected = ["gpt-6.1-sol", "gemini-4-argon"];
  saveSubModels("sync-selected", selected);
  const writes: { path: string; models: string[] }[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      const { pathname } = new URL(input, location.origin);
      if (init?.method === "POST") {
        writes.push({ path: pathname, models: JSON.parse(String(init.body)).models });
        data.forEach((account) => {
          if (account.state === "idle") account.state = "queued";
        });
        return new Response('{"queued":2}', { status: 202 });
      }
      return new Response(
        JSON.stringify(
          pathname.endsWith("/channels") ? { data: [], labels: {} } : { data },
        ),
      );
    }),
  );
  const user = userEvent.setup();
  mount("sync-selected");
  await screen.findByRole("table");
  await user.selectOptions(screen.getByLabelText("sub2api 账号筛选"), "one");
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "gpt-6-astra");
  await openSites();
  const button = screen.getByRole("button", { name: "一键同步并检测" });
  expect(button).toHaveTextContent("2 个账号");
  await user.click(button);
  await waitFor(() => expect(button).toBeDisabled());
  expect(writes).toEqual([{ path: "/analytics/v1/sub2api/accounts/sync-selected", models: selected }]);
  expect(
    screen.getByText("已提交 2 个账号，正在后台同步并检测。"),
  ).toBeVisible();
});

it("retains the password through browser verification for encrypted server storage", async () => {
  const writes: any[] = [];
  const onMessage = (event: MessageEvent) => {
    const { channel, id, type } = event.data || {};
    if (channel !== "uni-api-browser-login-v1") return;
    if (type === "login") expect(event.data.input.agreed).toBe(true);
    const data =
      type === "ping"
        ? { channel, id, type: "ready" }
        : type === "login"
          ? {
              channel,
              id,
              type: "result",
              auth: {
                access_token: "browser-session",
                refresh_token: "browser-refresh",
              },
            }
          : null;
    if (data)
      window.dispatchEvent(
        new MessageEvent("message", {
          data,
          origin: location.origin,
          source: window,
        }),
      );
  };
  window.addEventListener("message", onMessage);
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_input: string, init?: RequestInit) => {
      if (init?.method === "POST") {
        writes.push(JSON.parse(init.body as string));
        return new Response(
          JSON.stringify(
            writes.length === 1
              ? {
                  requires_browser: true,
                  agreement: {
                    required: true,
                    revision: "r1",
                    documents: [
                      {
                        id: "terms",
                        title: "原站协议",
                        content_md: "原站协议正文",
                      },
                    ],
                  },
                }
              : { id: "new", queued: true },
          ),
        );
      }
      return new Response('{"data":[]}');
    }),
  );
  try {
    const user = userEvent.setup();
    mount();
  await openSites();
    await user.click(await screen.findByRole("button", { name: "添加账号" }));
    await user.type(screen.getByLabelText("站点地址"), "https://site.example");
    await user.type(screen.getByLabelText("用户名 / 邮箱"), "me@example.com");
    await user.type(screen.getByLabelText("账号密码"), "private-password");
    expect(screen.getByRole("checkbox", { name: /同步并检测已选模型/ })).toBeChecked();
    await user.click(screen.getByRole("button", { name: "连接并检测" }));
    const browserButton = await screen.findByRole("button", {
      name: "使用浏览器登录",
    });
    expect(screen.queryByText("原站协议")).not.toBeInTheDocument();
    expect(
      screen.queryByText("站点要求验证码？使用已登录会话接入"),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
    await waitFor(() => expect(browserButton).toBeEnabled());
    await user.click(browserButton);
    await waitFor(() => expect(writes).toHaveLength(2));
    expect(writes[1]).toEqual({
      name: "",
      base: "https://site.example",
      email: "me@example.com",
      password: "private-password",
      access_token: "browser-session",
      refresh_token: "browser-refresh",
      models: SUB_MODELS,
    });
    await waitFor(() =>
      expect(screen.queryByLabelText("账号密码")).not.toBeInTheDocument(),
    );
    expect(JSON.stringify(localStorage)).not.toContain("private-password");
    expect(JSON.stringify(sessionStorage)).not.toContain("private-password");
  } finally {
    window.removeEventListener("message", onMessage);
  }
});

it("opens account forms in a modal and restores focus when closed", async () => {
  const data = fixtures();
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => new Response(JSON.stringify({ data }))),
  );
  const user = userEvent.setup();
  mount();
  await openSites();
  const opener = screen.getByRole("button", { name: "添加账号" });
  await user.click(opener);
  const dialog = screen.getByRole("dialog", { name: "添加站点账号" });
  expect(within(dialog).getByLabelText("站点地址")).toBeVisible();
  expect(document.querySelector(".sub-accounts .sub-account-form")).toBeNull();
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(opener).toHaveFocus();
  await user.click(screen.getAllByRole("button", { name: "重新登录" })[0]);
  const login = screen.getByRole("dialog", { name: "重新登录站点账号" });
  expect(within(login).getByLabelText("站点地址")).toHaveValue(
    "https://one.test",
  );
  expect(within(login).getByLabelText("账号密码")).toHaveValue("");
  await user.click(within(login).getByRole("button", { name: "关闭账号窗口" }));
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
});

it.each([false, true])("uses the saved password to renew the wallet session without checking models (%s)", async failFirstLogin => {
  const data = fixtures().slice(0, 1);
  data[0].has_saved_password = true;
  const writes: {path: string; body: unknown}[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    if (input.endsWith("/credentials")) return Response.json({password: "saved-site-password"});
    if (init?.method === "POST") {
      writes.push({path: new URL(input).pathname, body: JSON.parse(String(init.body))});
      if (failFirstLogin && writes.length === 1) return new Response("暂不可用", {status: 503});
      return Response.json({authenticated: true, queued: false});
    }
    return Response.json({data: input.endsWith("/accounts") ? data : []});
  }));
  const user = userEvent.setup();
  mount("reauth-scope");
  await openSites();
  await user.click(await screen.findByRole("button", {name: "重新登录"}));
  const dialog = within(screen.getByRole("dialog", {name: "重新登录站点账号"}));
  expect(dialog.getByLabelText("账号密码")).not.toBeRequired();
  await waitFor(() => expect(dialog.getByLabelText("账号密码")).toHaveValue("saved-site-password"));
  expect(dialog.getByLabelText("账号密码")).toHaveAttribute("type", "text");
  expect(dialog.getByPlaceholderText("已保存密码，留空继续使用")).toBeVisible();
  await user.click(dialog.getByRole("button", {name: "登录并返回"}));
  if (failFirstLogin) {
    expect(await screen.findByText(/暂不可用/)).toBeVisible();
    await user.click(dialog.getByRole("button", {name: "登录并返回"}));
  }
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  expect(writes).toEqual([
    {path: "/analytics/v1/sub2api/accounts/one/login", body: {name: "one", base: "https://one.test", email: "one@test.com", password: "saved-site-password"}},
    ...(failFirstLogin ? [{path: "/analytics/v1/sub2api/accounts/one/login", body: {name: "one", base: "https://one.test", email: "one@test.com", password: "saved-site-password"}}] : []),
  ]);
  expect(JSON.stringify(localStorage)).not.toContain("saved-site-password");
  expect(JSON.stringify(sessionStorage)).not.toContain("saved-site-password");
});

it("explains missing legacy credentials and requires them once without submitting an empty login", async () => {
  const data = fixtures().slice(0, 1);
  data[0].has_saved_password = false;
  data[0].state = "error";
  data[0].message = "站点保存的登录会话已失效，请重新登录站点后继续";
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    if (init?.method === "POST") writes.push(JSON.parse(String(init.body)));
    return Response.json({data: input.endsWith("/accounts") ? data : []});
  }));
  const user = userEvent.setup();
  mount();
  await openSites();
  const accountStatus = await screen.findByRole("button", { name: "查看状态" });
  await user.click(accountStatus);
  const diagnostic = await screen.findByRole("dialog", { name: "同步状态" });
  expect(diagnostic).toHaveTextContent(/站点会话已失效，且尚未保存登录密码/);
  await user.keyboard("{Escape}");
  await waitFor(() => expect(accountStatus).toHaveFocus());
  await user.click(screen.getByRole("button", {name: "重新登录"}));
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByLabelText("账号密码")).toBeRequired();
  expect(dialog.getByText(/此账号尚未保存登录密码，请补填一次/)).toBeVisible();
  await user.click(dialog.getByRole("button", {name: "登录并返回"}));
  expect(writes).toEqual([]);
  await user.type(dialog.getByLabelText("账号密码"), "replacement-password");
  await user.click(dialog.getByRole("button", {name: "登录并返回"}));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0]).toMatchObject({password: "replacement-password"});
  expect(JSON.stringify(localStorage)).not.toContain("replacement-password");
  expect(JSON.stringify(sessionStorage)).not.toContain("replacement-password");
});

it("renders the current page's account balances without a duplicate first-paint request", async () => {
  const data = [{...fixtures()[0], name:"live-balance-account", provider_kind:"newapi", balance:{amount:123.45,status:"ok",checked_at:Math.floor(Date.now()/1000)}}];
  const client = new QueryClient();
  const calls:string[]=[];
  vi.stubGlobal("fetch",vi.fn(async(input:string)=>{
    const path=new URL(input,location.origin).pathname;calls.push(path);
    if(path.endsWith("/balance"))throw Error("duplicate balance read");
    return Response.json({data});
  }));
  mount("account", client);
  await openSites();
  expect(await screen.findByText("$123.45")).toBeVisible();
  expect(calls.some(path=>path.endsWith("/balance"))).toBe(false);
  expect(client.getQueryData(["site-account-balance", "account", data[0].id])).toMatchObject({
    provider_kind: "newapi", amount: 123.45, status: "ok",
  });
});

it.each(["expired", "refresh required"])("revalidates a %s account balance while keeping the last value visible", async (scenario) => {
  const now = Math.floor(Date.now() / 1000);
  const balance = {amount: -1.745138, status: "ok", checked_at: now - (scenario === "expired" ? 301 : 0), refresh_required: scenario === "refresh required"};
  const data = [{...fixtures()[0], name: "stale-wallet", balance}];
  let respond!: (response: Response) => void;
  const pending = new Promise<Response>(resolve => { respond = resolve; });
  vi.stubGlobal("fetch", vi.fn(async (input: string) =>
    input.endsWith("/accounts/one/balance") ? pending : Response.json({data})));
  mount();
  await openSites();

  const cell = (await screen.findByRole("listitem", {name: "stale-wallet"})).querySelector(".sub-account-balance") as HTMLElement;
  const slot = cell.querySelector(".sub-account-balance-status");
  expect(within(cell).getByText("$-1.7451")).toBeVisible();
  expect(await within(cell).findByLabelText("正在加载")).toBeVisible();
  const previousTitle = cell.title;

  respond(Response.json({amount: 7.81813, status: "ok", checked_at: now + 1}));
  expect(await within(cell).findByText("$7.8181")).toBeVisible();
  expect(cell.querySelector(".sub-account-balance-status")).toBe(slot);
  expect(within(cell).queryByLabelText("正在加载")).not.toBeInTheDocument();
  if (scenario === "expired") expect(cell.title).not.toEqual(previousTitle);
});

const longBalanceError = "余额服务返回的诊断：" + "wallet-upstream-failure-without-spaces".repeat(40);

it.each([
  ["HTTP failure", Response.json({message: longBalanceError}, {status: 503}), longBalanceError],
  ["upstream failure", Response.json({status: "error", amount: -1.745138, checked_at: 1, error_reason: "login_required"}), "站点会话失效，请重新登录"],
  ["unconfirmed balance", Response.json({status: "unknown", amount: null, checked_at: 0}), ""],
] as const)("keeps the previous account balance and confines %s diagnostics to an accessible dialog", async (_scenario, response, detail) => {
  const data = [{...fixtures()[0], name: "failed-wallet", balance: {amount: -1.745138, status: "ok", checked_at: 1}}];
  vi.stubGlobal("fetch", vi.fn(async (input: string) =>
    input.endsWith("/accounts/one/balance") ? response : Response.json({data})));
  mount();
  await openSites();

  const accountRow = await screen.findByRole("listitem", {name: "failed-wallet"});
  const error = await within(accountRow).findByRole("button", {name: "余额更新失败 · 上次结果"});
  expect(within(accountRow).getByText("$-1.7451")).toBeVisible();
  if (detail) expect(screen.queryByText(detail)).not.toBeInTheDocument();

  await userEvent.click(error);
  const dialog = screen.getByRole("dialog", {name: "余额更新失败"});
  expect(within(dialog).getByText(/余额查询于 .*当前显示上次结果/)).toBeVisible();
  if (detail) expect(within(dialog).getByText(detail)).toBeVisible();
  await userEvent.keyboard("{Escape}");
  await waitFor(() => expect(error).toHaveFocus());
});

it("shows account wallet balances using the shared thresholds", async () => {
  const amounts = [-0.01, 0, 50, 50.01, null];
  const data = amounts.map((_, index) => ({
    ...fixtures()[0],
    id: String(index),
    name: `site-${index}`,
    targets: [],
  }));
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string) => {
      const path = new URL(input, location.origin).pathname;
      const match = path.match(/accounts\/(\d+)\/balance$/);
      return new Response(
        JSON.stringify(
          match
            ? { amount: amounts[Number(match[1])], status: "ok", checked_at: 1 }
            : { data },
        ),
      );
    }),
  );
  mount();
  await openSites();
  for (const [index, tone] of [
    "negative",
    "balance-warning",
    "balance-warning",
    "balance-positive",
    "muted",
  ].entries()) {
    const name = await screen.findByText(`site-${index}`, {
      selector: "strong",
    });
    await waitFor(() =>
      expect(
        name.closest("article")?.querySelector(".sub-account-balance .amount"),
      ).toHaveClass(tone),
    );
  }
  expect(screen.getByText("$0.00")).toHaveClass("balance-warning");
});

it("shows per-request charges and pre-multiplier anomalies, and leaves anomalous imports unchecked", async () => {
  const data = fixtures().slice(0, 1);
  const target = data[0].targets[0];
  const usage = {
    status: "matched" as const, log_id: 101, request_id: "client:site-receipt", actual_cost: .00008,
    total_cost: .0008, rate_multiplier: .1, input_tokens: 100, output_tokens: 10,
    cache_read_tokens: 0, cache_creation_tokens: 0, input_price: 5, output_price: 30,
    cache_read_price: null, cache_write_price: null, paid_input_price: .5, paid_output_price: 3,
    duration_ms: 8000, first_token_ms: 200,
  };
  target.result!.availability = { ...target.result!.availability, id: "probe-say-test", usage };
  target.result!.quality = { ...target.result!.quality, id: "probe-quality", usage: { ...usage, log_id: 102, actual_cost: .0007 } };
  target.models = [
    { model: "gpt-6-astra", state: "done", message: "", result: target.result },
    { model: "gpt-5.6-sol", state: "done", message: "", result: { ...target.result!, model: "gpt-5.6-sol", availability: { ...target.result!.availability, usage: { ...usage, input_price: 4, output_price: 20 } } } },
  ];
  const prices = [
    { model: "gpt-6-astra", input: 10, output: 50, verified: true },
    { model: "gpt-5.6-sol", input: 4, output: 20, verified: true },
  ];
  vi.stubGlobal("fetch", vi.fn(async (input: string) => {
    const path = new URL(input).pathname;
    if (path.endsWith("/prices")) return new Response(JSON.stringify({ data: prices }));
    if (path.endsWith("/sub2api/channels")) return new Response(JSON.stringify({ data: [], labels: {}, unavailable_sources: [] }));
    return new Response(JSON.stringify({ data }));
  }));
  const user = userEvent.setup();
  mount();
  await screen.findByRole("table");
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "gpt-6-astra");
  const table = screen.getByRole("table");
  expect(await within(table).findByText("异常", { exact: true })).toBeVisible();
  expect(within(table).getByText("$5/$30")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "查看 one same-group 的回复与诊断" }));
  const detail = screen.getByRole("dialog");
  expect(within(detail).getByRole("row", { name: /^可用性实际扣费/ })).toHaveTextContent("$0.00008");
  expect(within(detail).getByRole("row", { name: /^降智实际扣费/ })).toHaveTextContent("$0.0007");
  expect(within(detail).getByRole("row", { name: /^可用性倍率前单价/ })).toHaveTextContent("$5/$30");
  expect(within(detail).getByRole("row", { name: /^可用性实付单价/ })).toHaveTextContent("$0.5/$3");
  expect(within(detail).getByRole("row", { name: /^可用性价格设置/ })).toHaveTextContent("$10/$50");
  await user.click(within(detail).getByRole("button", { name: "关闭检测详情" }));
  await user.click(screen.getByRole("button", { name: "添加到渠道" }));
  const dialog = screen.getByRole("dialog");
  const abnormal = within(dialog).getByRole("checkbox", { name: /gpt-6-astra/ });
  expect(abnormal).not.toBeChecked();
  await waitFor(() => expect(abnormal).toBeEnabled());
  expect(within(dialog).getByRole("checkbox", { name: "gpt-5.6-sol" })).toBeChecked();
  await user.click(abnormal);
  expect(abnormal).toBeChecked();
});

it("remembers model settings per user and uses them for batch and row probes", async () => {
  const writes: any[] = [];
  const data = fixtures().slice(0, 1);
  vi.stubGlobal("fetch", vi.fn(async (_input: string, init?: RequestInit) => {
    if (init?.method === "POST") {
      writes.push(JSON.parse(init.body as string));
      return new Response('{"queued":true}');
    }
    return new Response(JSON.stringify({ data }));
  }));
  const user = userEvent.setup();
  let view = mount("model-owner");
  await screen.findByRole("table");
  await user.click(screen.getByRole("button", { name: "检测模型设置" }));
  let dialog = within(screen.getByRole("dialog"));
  expect(dialog.getAllByRole("checkbox")).toHaveLength(SUB_MODELS.length);
  for (const box of dialog.getAllByRole("checkbox")) expect(box).toBeChecked();
  await user.click(dialog.getByRole("button", { name: "清空内置模型" }));
  expect(dialog.getByRole("button", { name: "保存设置" })).toBeDisabled();
  const models = ["deepseek-v4.1-flash-1017", "gemini-4-neon", "claude-opus-5"];
  for (const model of models)
    await user.click(dialog.getByRole("checkbox", { name: model }));
  await user.click(dialog.getByRole("button", { name: "保存设置" }));
  const buttonName = "检测已选 3 个模型 · 1 个渠道";
  await user.click(screen.getByRole("button", { name: buttonName }));
  await user.click(await screen.findByRole("button",{name:"确认提交检测"}));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0]).toEqual({ targets: [{ account_id: "one", group_id: 1, models }] });
  const rowCheck = screen.getByRole("button", { name: "检测 one same-group" });
  await waitFor(() => expect(rowCheck).toBeEnabled());
  await user.click(rowCheck);
  await waitFor(() => expect(writes).toHaveLength(2));
  expect(writes[1]).toEqual({...writes[0],manual:true});
  view.unmount();
  view = mount("model-owner");
  await screen.findByRole("table");
  expect(screen.getByRole("button", { name: buttonName })).toBeEnabled();
  await user.click(screen.getByRole("button", { name: "检测模型设置" }));
  dialog = within(screen.getByRole("dialog"));
  expect(dialog.getAllByRole("checkbox").filter(box => (box as HTMLInputElement).checked)).toHaveLength(3);
  await user.click(dialog.getByRole("button", { name: "全选内置模型" }));
  await user.click(dialog.getByRole("button", { name: "取消" }));
  expect(screen.getByRole("button", { name: buttonName })).toBeEnabled();
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "gpt-6-astra");
  expect(screen.getByRole("button", { name: "检测所选模型 · 1 个渠道" })).toBeEnabled();
  await user.click(screen.getByRole("button", { name: "检测 one same-group" }));
  await waitFor(() => expect(writes).toHaveLength(3));
  expect(writes[2].targets[0].models).toEqual(["gpt-6-astra"]);
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "claude-opus-5");
  await user.click(screen.getByRole("button", { name: "检测所选模型 · 1 个渠道" }));
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  await waitFor(() => expect(writes).toHaveLength(4));
  expect(writes[3].targets[0].models).toEqual(["claude-opus-5"]);
  view.unmount();
  mount("different-owner");
  await screen.findByRole("table");
  await user.click(screen.getByRole("button", { name: "检测模型设置" }));
  for (const box of within(screen.getByRole("dialog")).getAllByRole("checkbox")) expect(box).toBeChecked();
});

it("displays native first-response latency without inventing response.created events", async () => {
  const data = fixtures().slice(0, 1);
  const target = data[0].targets[0];
  const models = ["gemini-3.1-pro", "gemini-4-neon", "claude-opus-5"];
  target.models = models.map((model) => ({
    model, state: "done", message: "", result: { ...target.result!, model,
      availability: { ...target.result!.availability, protocol: model.startsWith("gemini") ? "gemini" as const : "messages" as const, response_created_ms: null, first_response_ms: 120, ttft_ms: 450 },
    },
  }));
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ data }))));
  const user = userEvent.setup();
  mount("native-latency");
  await screen.findByRole("table");
  for (const model of models) {
    await user.selectOptions(screen.getByLabelText("检测模型筛选"), model);
    await user.click(screen.getByRole("button", { name: "查看 one same-group 的回复与诊断" }));
    const dialog = within(screen.getByRole("dialog"));
    expect(dialog.getByRole("row", { name: /首字延迟/ })).toHaveTextContent("120 ms");
    expect(dialog.getByRole("row", { name: /首个文本延迟/ })).toHaveTextContent("450 ms");
    expect(dialog.getByRole("row", { name: /首个文本延迟/ })).not.toHaveTextContent("response.output_text.delta");
    await user.click(dialog.getByRole("button", { name: "关闭检测详情" }));
  }
});

it("detects unassigned configured channels without site keys and isolates busy states", async () => {
  const base = {kind:"configured",source_id:"fugue",source_name:"Fugue",api_key_id:"",key_position:0,key_prefix:"",positions:{},revision:"",manageable:false,account_id:"",group_id:0,account_ids:[],engine:"gpt",probe_fingerprint:"same"};
  const channels = [
    {...base,provider:"native-one",name:"native-one",models:["gpt-6-astra","custom-model"]},
    {...base,provider:"native-one",name:"native-one",source_id:"do",source_name:"DigitalOcean",models:["gpt-6-astra","custom-model"]},
    {...base,provider:"native-two",name:"native-two",models:["custom-model"]},
  ];
  const writes:any[]=[];
  let states:any[]=[];
  let release: (()=>void)|undefined;
  vi.stubGlobal("fetch",vi.fn(async(input:string,init?:RequestInit)=>{
    if(init?.method === "POST") {
      expect(input).toContain("/channel-management/checks");
      const body=JSON.parse(String(init.body));writes.push(body);
      if(body.kind === "tool-use") await new Promise<void>(resolve=>{release=resolve});
      if(body.kind === "check") states=body.targets.flatMap((t:any)=>t.models.map((m:string)=>({source_id:t.source_id,provider:t.provider,model:m,kind:"model",fingerprint:"same",state:"done",message:"",history:{total:1,successful:1,passed:1},result:{model:m,checked_at:42,availability:{status:"success",text:"test",ttft_ms:10,duration_ms:15},quality:{status:"success",text:"21",duration_ms:15,ttft_ms:10},verdict:"pass"}})));
      return Response.json({queued:body.targets.length});
    }
    const url = new URL(input);
    if (url.pathname.endsWith("/channel-management/checks")) {
      const source = url.searchParams.get("source_id"), provider = url.searchParams.get("provider");
      return Response.json({data: states.filter(state => (!source || state.source_id === source) && (!provider || state.provider === provider))});
    }
    return Response.json({data:input.endsWith("/channel-management")?channels:input.endsWith("/sources")?[{id:"fugue",name:"Fugue"},{id:"do",name:"DigitalOcean"}]:[],labels:{},unavailable_sources:[],unavailable_keys:[]});
  }));
  const user=userEvent.setup();mount("unassigned-detection");
  await user.selectOptions(screen.getByLabelText("sub2api 账号筛选"),"__unassigned__");
  const first=within((await screen.findByText("native-one",{selector:"strong"})).closest("tr")!);
  const second=within(screen.getByText("native-two",{selector:"strong"}).closest("tr")!);
  await user.click(first.getByRole("button",{name:"检测 未归属渠道 native-one 的 Tool use"}));
  await waitFor(()=>expect(release).toBeDefined());
  expect(first.getByRole("button",{name:"检测 未归属渠道 native-one 的 Tool use"})).toBeDisabled();
  expect(first.getByRole("button",{name:"检测 未归属渠道 native-one 的远程压缩"})).toBeEnabled();
  expect(second.getByRole("button",{name:"检测 未归属渠道 native-two 的 Tool use"})).toBeEnabled();
  expect(first.getByRole("button",{name:"检测 未归属渠道 native-one"})).toBeEnabled();
  release!();
  await waitFor(()=>expect(first.getByRole("button",{name:"检测 未归属渠道 native-one 的 Tool use"})).toBeEnabled());
  await user.click(screen.getByRole("button",{name:"降智检测 · 2 个渠道"}));
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  expect(writes.at(-1)).toEqual({kind:"quality",targets:[{source_id:"fugue",provider:"native-one",models:["gpt-6-astra"]},{source_id:"fugue",provider:"native-two",models:["gpt-6-astra"]}]});
  await user.selectOptions(screen.getByLabelText("选择检测项目"), "compaction");
  await user.click(screen.getByRole("button",{name:"压缩检测 · 2 个渠道"}));
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  expect(writes.at(-1).targets).toHaveLength(2);
  await user.click(screen.getByRole("button",{name:`检测已选 ${SUB_MODELS.length} 个模型 · 2 个渠道`}));
  await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
  expect(writes.at(-1)).toEqual({kind:"check",full_model_check:true,targets:[{source_id:"fugue",provider:"native-one",models:[...SUB_MODELS]},{source_id:"fugue",provider:"native-two",models:[...SUB_MODELS]}]});
  await user.selectOptions(screen.getByLabelText("检测模型筛选"),"custom-model");
  const updatedFirst=within((await screen.findByText("native-one",{selector:"strong"})).closest("tr")!);
  await user.click(updatedFirst.getByRole("button",{name:"检测 未归属渠道 native-one"}));
  expect(writes.at(-1)).toEqual({kind:"check",full_model_check:true,manual:true,targets:[{source_id:"fugue",provider:"native-one",models:["custom-model"]}]});
  await waitFor(()=>expect(updatedFirst.getByText("可用")).toBeVisible());
  await user.click(updatedFirst.getByRole("button",{name:"查看 未归属渠道 native-one 的回复与诊断"}));
  const dialog=within(screen.getByRole("dialog"));
  expect(dialog.getByRole("heading",{name:"回复 / 诊断"})).toBeVisible();
  expect(dialog.getByText("test")).toBeVisible();
});

it("keeps known models visible across scopes and submits exactly the checked models to native and site channels", async () => {
 const accounts=fixtures().slice(0,1),writes:any[]=[];
 const base={kind:"configured",source_id:"fugue",source_name:"Fugue",api_key_id:"",key_position:0,key_prefix:"",positions:{},revision:"",manageable:false,account_id:"",group_id:0,account_ids:[],engine:"gpt",probe_fingerprint:"same"};
 const channels=[{...base,provider:"native",name:"native",models:["custom-model"]},{...base,source_id:"do",source_name:"DigitalOcean",provider:"native",name:"native",models:["second-model"]}];
 vi.stubGlobal("fetch",vi.fn(async(input:string,init?:RequestInit)=>{
  if(init?.method === "POST"){writes.push({path:input,...JSON.parse(String(init.body))});return Response.json({queued:1});}
  return Response.json({data:input.endsWith("/channel-management")?channels:input.endsWith("/accounts")?accounts:[],labels:{},unavailable_sources:[],unavailable_keys:[]});
 }));
 const user=userEvent.setup();let view=mount('consistent-selection');
 await screen.findByText('native',{selector:'strong'});
 await user.click(screen.getByRole('button',{name:'检测模型设置'}));
 let d=within(screen.getByRole('dialog'));
 expect(d.getByRole('group',{name:'额外模型选择'})).toHaveTextContent('已选 0 / 2');
 expect(d.getByRole('checkbox',{name:'custom-model'})).not.toBeChecked();
 await user.click(d.getByRole('button',{name:'清空内置模型'}));
 await user.click(d.getByRole('button',{name:'清空额外模型'}));
 for(const m of ['gpt-6-sol','second-model'])await user.click(d.getByRole('checkbox',{name:m}));
 await user.click(d.getByRole('button',{name:'保存设置'}));
 await user.click(screen.getByRole('button',{name:'检测已选 2 个模型 · 2 个渠道'}));
 await user.click(await screen.findByRole("button", { name: "确认提交检测" }));
 expect(writes.find(w=>w.path.endsWith('/sub2api/checks')).targets[0].models).toEqual(['gpt-6-sol','second-model']);
 expect(writes.find(w=>w.path.endsWith('/channel-management/checks')).targets).toEqual([{source_id:'fugue',provider:'native',models:['gpt-6-sol']},{source_id:'do',provider:'native',models:['second-model']}]);
 await user.selectOptions(screen.getByLabelText('sub2api 账号筛选'),'__unassigned__');
 await user.selectOptions(screen.getByLabelText('检测模型筛选'),'gpt-6-sol');
 expect(screen.getByText('native',{selector:'strong'})).toBeVisible();
 await user.click(screen.getByRole('button',{name:'检测 未归属渠道 native'}));
 expect(writes.at(-1).targets).toEqual([{source_id:'fugue',provider:'native',models:['gpt-6-sol']}]);
 await user.selectOptions(screen.getByLabelText('检测模型筛选'),'custom-model');
 expect(screen.getByRole('button',{name:'检测 未归属渠道 native'})).toBeEnabled();
 await user.click(screen.getByRole('button',{name:'检测 未归属渠道 native'}));
 expect(writes.at(-1).targets).toEqual([{source_id:'fugue',provider:'native',models:['custom-model']}]);
 view.unmount();view=mount('consistent-selection');
 await screen.findByText('native',{selector:'strong'});
 await user.click(screen.getByRole('button',{name:'检测模型设置'}));d=within(screen.getByRole('dialog'));
 expect(d.getByRole('checkbox',{name:'custom-model'})).not.toBeChecked();
 expect(d.getByRole('checkbox',{name:'second-model'})).toBeChecked();
 await user.click(d.getByRole('button',{name:'取消'}));
 await user.selectOptions(screen.getByLabelText('检测模型筛选'),'');
 await user.selectOptions(screen.getByLabelText('sub2api 账号筛选'),'one');
 await user.click(screen.getByRole('button',{name:'检测模型设置'}));d=within(screen.getByRole('dialog'));
 expect(d.getByRole('checkbox',{name:'custom-model'})).not.toBeChecked();
 expect(d.getByRole('checkbox',{name:'second-model'})).toBeChecked();
});

it("shows model-scoped Tool use and leaves failed models unchecked when importing", async () => {
 const data=fixtures().slice(0,1),t=data[0].targets[0];
 t.models=['gpt-5.5','gpt-6-sol','gpt-6-astra','gpt-6-luna'].map(model=>({model,state:'done',message:'',result:{...t.result!,model}}));
 t.result=null;
 t.quality_check={source_id:"primary",provider:t.channel,model:"gpt-6-astra",verdict:"fail",checked_at:20,text:"",duration_ms:1};
 t.tool_use={status:'unsupported',checked_at:10,attempts:[],models:[
  {model:'gpt-5.5',state:'done',result:{status:'supported',model:'gpt-5.5',checked_at:10,attempts:[]}},
  {model:'gpt-6-sol',state:'done',result:{status:'unsupported',model:'gpt-6-sol',message:'NO_EXEC',checked_at:10,attempts:[]}},
  {model:'gpt-6-astra',state:'done',result:{status:'error',model:'gpt-6-astra',message:'timeout',checked_at:10,attempts:[]}},
 ]};
 const writes:any[]=[];
 vi.stubGlobal('fetch',vi.fn(async(input:string,init?:RequestInit)=>{
    if (input.endsWith("/import-status")) return Response.json({ state: "idle", job_kind: "", can_import: true });
  if (input.endsWith("/channel-tier-options")) return Response.json({verified:{},total:3});
  if(init?.method==='POST'){writes.push(JSON.parse(String(init.body)));return Response.json({message:'已添加'});}
  if(input.includes('channel-options'))return Response.json({revision:'r1',supported:true,keys:[{key_id:'k1',position:1,prefix:'masked'}],channels:[]});
  return Response.json({data:input.endsWith('/accounts')?data:input.endsWith('/sources')?[{id:'primary',name:'Fugue'}]:[],labels:{},unavailable_keys:[],unavailable_sources:[]});
 }));
 const user=userEvent.setup();mount('tool-per-model');
 await user.selectOptions(screen.getByLabelText('检测模型筛选'),'gpt-6-sol');
 expect(await screen.findByText('不支持工具调用',{selector:'span'})).toBeVisible();
 await user.selectOptions(screen.getByLabelText('Tool use 是否支持筛选'),'supported');
 expect(screen.queryByText('same-group',{selector:'strong'})).not.toBeInTheDocument();
 await user.selectOptions(screen.getByLabelText('检测模型筛选'),'gpt-5.5');
 expect(await screen.findByText('same-group',{selector:'strong'})).toBeVisible();
 await user.click(screen.getByRole('button',{name:'添加到渠道'}));
 const d=within(screen.getByRole('dialog'));
 expect(d.getByRole('checkbox',{name:'gpt-6-astra'}).closest('label')).toHaveTextContent('降智');
 expect(d.getByRole('checkbox',{name:'gpt-6-sol'}).closest('label')).not.toHaveTextContent('降智');
 expect(d.getByRole('checkbox',{name:'gpt-5.5'})).toBeChecked();
 expect(d.getByRole('checkbox',{name:/^gpt-6-sol/})).not.toBeChecked();
 expect(d.getByRole('checkbox',{name:/^gpt-6-astra/})).not.toBeChecked();
 expect(d.getByRole('checkbox',{name:'gpt-6-luna'})).toBeChecked();
 expect(d.getByText('Tool use · 不支持工具调用')).toBeVisible();
 await user.click(d.getByRole('checkbox',{name:/^gpt-6-sol/}));
 expect(d.getByRole('checkbox',{name:/^gpt-6-sol/})).toBeChecked();
 await user.selectOptions(d.getByLabelText('添加到 uni-api 来源'),'primary');
 await waitFor(()=>expect(d.getByLabelText('添加到 API key')).toBeEnabled());
 await user.selectOptions(d.getByLabelText('添加到 API key'),'k1');
 await waitFor(()=>expect(d.getByRole('button',{name:'添加到渠道'})).toBeEnabled());
 await user.click(d.getByRole('button',{name:'添加到渠道'}));
 await waitFor(()=>expect(writes).toHaveLength(1));
 expect(writes[0].models).toEqual(expect.arrayContaining(['gpt-5.5','gpt-6-sol','gpt-6-luna']));
 expect(writes[0].models).not.toContain('gpt-6-astra');
});

it("accepts a username without requiring a site type or email-shaped login", async()=>{
 const writes:any[]=[];
 vi.stubGlobal('fetch',vi.fn(async(_input:string,init?:RequestInit)=>{
  if(init?.method==='POST'){writes.push(JSON.parse(String(init.body)));return Response.json({queued:true});}
  return Response.json({data:[]});
 }));
 const user=userEvent.setup();mount();
  await openSites();
 await user.click(await screen.findByRole('button',{name:'添加账号'}));
 const dialog=screen.getByRole('dialog',{name:'添加站点账号'});
 expect(within(dialog).queryByRole('combobox')).not.toBeInTheDocument();
 await user.type(within(dialog).getByLabelText('站点地址'),'https://newapi.example');
 await user.type(within(dialog).getByLabelText('用户名 / 邮箱'),'fixture-user');
 await user.type(within(dialog).getByLabelText('账号密码'),'private-password');
 await user.click(within(dialog).getByRole('button',{name:'连接并检测'}));
 await waitFor(()=>expect(writes).toHaveLength(1));
 expect(writes[0].email).toBe('fixture-user');
 expect(writes[0]).not.toHaveProperty('provider_kind');
});

it("loads original diagnostics only when opened and keeps all model choices", async () => {
  const accounts=fixtures().slice(0,1);
  const target=accounts[0].targets[0];
  target.models=[{model:"gpt-6-astra",state:"done",message:"",result:target.result!},{model:"custom-other",state:"done",message:"",result:{...target.result!,model:"custom-other"}}];
  const fetcher=vi.fn(async (input:string,init?:RequestInit)=>{
    if(input.includes("/details?")){
      const model=new URL(input).searchParams.get("model")!;
      return Response.json({data:[{...accounts[0],targets:[{...target,models:target.models!.filter(m=>m.model===model).map(m=>({...m,result:{...m.result,availability:{...m.result!.availability,text:`Original reply for ${model}`}}}))}]}]});
    }
    if(input.endsWith("/accounts")){
      if(new Headers(init?.headers).get("X-Console-View")==="accounts")return Response.json({data:accounts.map(a=>({...a,targets:[]}))});
      return Response.json({format:"summary-v1",version:"v1",base_version:"",data:[{id:"one",value:{account:{...accounts[0],targets:[]},position:0}},{id:"one:1",value:{account_id:"one",target:{...target,result:null,models:target.models!.map(m=>({...m,result:{...m.result,availability:{...m.result!.availability,text:undefined}}}))},position:0}}],removed:[],order:["one","one:1"]});
    }
    return Response.json({data:[],labels:{},unavailable_keys:[],unavailable_sources:[]});
  });
  vi.stubGlobal("fetch",fetcher);
  mount("compact-detail");
  const user=userEvent.setup();
  await user.click(await screen.findByRole("button",{name:"查看 one same-group 的回复与诊断"}));
  const dialog=within(screen.getByRole("dialog",{name:"回复 / 诊断"}));
  await dialog.findByText("Original reply for gpt-6-astra");
  await user.selectOptions(dialog.getByRole("combobox"),"custom-other");
  await dialog.findByText("Original reply for custom-other");
  expect(dialog.getByRole("option",{name:"gpt-6-astra"})).toBeInTheDocument();
  expect(fetcher.mock.calls.filter(([url])=>url.includes("/details?")).length).toBe(2);
});

it("shows terminal warnings in site checks and imports only the models the user chooses", async()=>{
 const data=fixtures().slice(0,1),target=data[0].targets[0];
 target.models=["gpt-5.5","gpt-6-luna","gpt-6-sol"].map((model,i)=>({model,state:"done",message:"",result:{...target.result!,model,availability:{...target.result!.availability,terminal_status:i===1?"missing" as const:i===2?"missing_output" as const:"complete" as const}}}));
 target.result=null;
 const writes:any[]=[];
 vi.stubGlobal("fetch",vi.fn(async(input:string,init?:RequestInit)=>{
    if (input.endsWith("/import-status")) return Response.json({ state: "idle", job_kind: "", can_import: true });
  if (input.endsWith("/channel-tier-options")) return Response.json({verified:{},total:2});
  if(init?.method==="POST"){writes.push(JSON.parse(String(init.body)));return Response.json({message:"已添加"});}
  if(input.includes("channel-options"))return Response.json({revision:"r1",supported:true,keys:[{key_id:"k1",position:1,prefix:"masked"}],channels:[]});
  return Response.json({data:input.endsWith("/accounts")?data:input.endsWith("/sources")?[{id:"primary",name:"Fugue"}]:[],labels:{},unavailable_keys:[],unavailable_sources:[]});
 }));
 const user=userEvent.setup();mount("terminal-warning");
 await screen.findByRole("table");
 await user.selectOptions(screen.getByLabelText("检测模型筛选"),"gpt-6-luna");
 expect(await screen.findByText("成功，但缺少结束事件",{selector:"span"})).toBeVisible();
 await user.click(screen.getByRole("button",{name:"添加到渠道"}));
 const d=within(screen.getByRole("dialog"));
 expect(d.getByRole("checkbox",{name:"gpt-5.5"})).toBeChecked();
 for(const name of ["gpt-6-luna","gpt-6-sol"]){
  const box=d.getByRole("checkbox",{name});await waitFor(()=>expect(box).toBeEnabled());expect(box).not.toBeChecked();expect(box.closest("label")).toHaveTextContent("成功，但");
 }
 await user.click(d.getByRole("checkbox",{name:"gpt-6-luna"}));
 await user.selectOptions(d.getByLabelText("添加到 uni-api 来源"),"primary");
 await waitFor(()=>expect(d.getByLabelText("添加到 API key")).toBeEnabled());
 await user.selectOptions(d.getByLabelText("添加到 API key"),"k1");
 await waitFor(()=>expect(d.getByRole("button",{name:"添加到渠道"})).toBeEnabled());
 await user.click(d.getByRole("button",{name:"添加到渠道"}));
 await waitFor(()=>expect(writes).toHaveLength(1));
 expect(writes[0].models).toEqual(["gpt-6-luna","gpt-5.5"]);
});

it("rechecks an explicitly filtered native model despite batch exclusions, without probing other models or allowing duplicate submissions", async () => {
  saveSubModels("native-single-probe", ["gpt-6-sol"]);
  const base = {kind:"configured",source_id:"do",source_name:"DigitalOcean",api_key_id:"",key_position:0,key_prefix:"",positions:{},revision:"",manageable:false,account_id:"",group_id:0,account_ids:[],engine:"gpt",probe_fingerprint:"same",provider:"fugue-codex",name:"fugue-codex",models:["gpt-6-luna","gpt-6-sol"]};
  const writes: unknown[] = [];
  let finish!: (response: Response) => void;
  vi.stubGlobal("fetch",vi.fn(async(input:string,init?:RequestInit)=>{
    if(init?.method === "POST") {
      writes.push(JSON.parse(String(init.body)));
      return new Promise<Response>(resolve => {finish=resolve;});
    }
    return Response.json({data:input.endsWith("/channel-management")?[base,{...base,source_id:"fugue",source_name:"Fugue"}]:input.endsWith("/channel-management/checks")?[
      {source_id:"do",provider:"fugue-codex",fingerprint:"same",kind:"model",model:"gpt-6-sol",state:"running",message:"",result:null},
      {source_id:"do",provider:"fugue-codex",fingerprint:"same",kind:"model",model:"gpt-6-luna",state:"done",message:"",result:{model:"gpt-6-luna",checked_at:1,availability:{status:"success",terminal_status:"missing_output",ttft_ms:13440,duration_ms:15000}}},
    ]:[],labels:{},unavailable_sources:[]});
  }));
  mount("native-single-probe");
  const user=userEvent.setup();
  await screen.findByText("fugue-codex",{selector:"strong"});
  await user.selectOptions(screen.getByLabelText("检测模型筛选"),"gpt-6-luna");
  const button=screen.getByRole("button",{name:"检测 未归属渠道 fugue-codex"});
  expect(button).toBeEnabled();
  expect(button).toHaveTextContent("检测此模型");
  expect(screen.getByRole("button",{name:"检测所选模型 · 1 个渠道"})).toBeEnabled();
  await user.dblClick(button);
  expect(writes).toEqual([{kind:"check",full_model_check:true,manual:true,targets:[{source_id:"do",provider:"fugue-codex",models:["gpt-6-luna"]}]}]);
  expect(button).toBeDisabled();
  expect(button).toHaveAttribute("aria-busy","true");
  expect(screen.getByRole("button",{name:"检测所选模型 · 1 个渠道"})).toBeDisabled();
  await act(async()=>finish(Response.json({queued:1})));
  await waitFor(()=>expect(button).toBeEnabled());
  expect(loadSubModels("native-single-probe")).toEqual(["gpt-6-sol"]);
  await user.selectOptions(screen.getByLabelText("检测模型筛选"),"gpt-6-sol");
  await waitFor(()=>expect(screen.getByRole("button",{name:"检测 未归属渠道 fugue-codex"})).toBeDisabled());
});

it("exports the exact attempt for each diagnostic kind without queueing another check", async () => {
  const accounts=fixtures().slice(0,1),target=accounts[0].targets[0];
  target.result!.availability={...target.result!.availability,id:"available",curl_token:"sealed-availability"};
  target.result!.quality={...target.result!.quality,id:"quality",curl_token:"sealed-quality"};
  target.tool_use={status:"supported",checked_at:1,model:"gpt-6-astra",attempts:[{...target.result!.availability,id:"tool",requested_model:"gpt-6-astra",curl_token:"sealed-tool"}]};
  target.compaction={status:"supported",checked_at:1,model:"gpt-5.6-terra",attempts:[{...target.result!.availability,id:"compact",requested_model:"gpt-5.6-terra",curl_token:"sealed-compact"}]};
  const exports:string[]=[];
  vi.stubGlobal("fetch",vi.fn(async(input:string,init?:RequestInit)=>{
    if(init?.method==="POST") {
      expect(input).toContain("/sub2api/check-curl");
      const {token}=JSON.parse(String(init.body));exports.push(token);
      return Response.json({curl:`curl --data '${token}'`,original:true});
    }
    return Response.json({data:input.endsWith("/accounts")?accounts:[],labels:{},unavailable_keys:[],unavailable_sources:[]});
  }));
  const user=userEvent.setup();mount("copy-diagnostic-requests");
  await user.click(await screen.findByRole("button",{name:"查看 one same-group 的回复与诊断"}));
  const dialog=within(screen.getByRole("dialog",{name:"回复 / 诊断"}));
  for (const [name,token] of [
    ["可用性检测复制为 curl","sealed-availability"],
    ["降智检测复制为 curl","sealed-quality"],
    ["Tool use 检测 gpt-6-astra 复制为 curl","sealed-tool"],
    ["远程压缩检测 gpt-5.6-terra 复制为 curl","sealed-compact"],
  ]) {
    await user.click(dialog.getByRole("button",{name}));
    await waitFor(async()=>expect(await navigator.clipboard.readText()).toBe(`curl --data '${token}'`));
  }
  expect(exports).toEqual(["sealed-availability","sealed-quality","sealed-tool","sealed-compact"]);
});

it("copies an unassigned channel's upstream curl from its saved gateway probe", async () => {
  const channel = {kind:"configured",source_id:"fugue",source_name:"Fugue",provider:"bananarouter",name:"bananarouter",models:["gpt-5.6-luna"],api_key_id:"",key_position:0,key_prefix:"",positions:{},revision:"",manageable:false,account_id:"",group_id:0,account_ids:[],engine:"codex",probe_fingerprint:"same"};
  const check = {source_id:"fugue",provider:"bananarouter",kind:"availability",model:"gpt-5.6-luna",fingerprint:"same",state:"done",message:"",result:{model:"gpt-5.6-luna",checked_at:42,availability:{id:"saved-probe",curl_token:"sealed-gateway-probe",requested_model:"gpt-5.6-luna",status:"error",text:"",ttft_ms:null,duration_ms:1},quality:{status:"not_applicable",text:"",ttft_ms:null,duration_ms:0},verdict:"not_applicable"}};
  const curl = "curl --url 'https://upstream.example/v1/responses' --header 'Authorization: Bearer upstream-fixture'";
  const notice = "已按当前渠道配置生成直连请求";
  const exports: unknown[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input:string, init?:RequestInit) => {
    if (init?.method === "POST") {
      expect(input).toContain("/sub2api/check-curl");
      exports.push(JSON.parse(String(init.body)));
      return Response.json({curl,original:false,message:notice});
    }
    return Response.json({data:input.includes("/channel-management/checks")?[check]:input.endsWith("/channel-management")?[channel]:[],labels:{},unavailable_sources:[],unavailable_keys:[]});
  }));
  const user = userEvent.setup();
  mount("unassigned-upstream-curl");
  await user.selectOptions(screen.getByLabelText("sub2api 账号筛选"), "__unassigned__");
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "gpt-5.6-luna");
  await user.click(await screen.findByRole("button", {name:"查看 未归属渠道 bananarouter 的回复与诊断"}));
  const dialog = within(screen.getByRole("dialog", {name:"回复 / 诊断"}));
  await user.click(dialog.getByRole("button", {name:"可用性检测复制为 curl"}));
  await waitFor(async () => expect(await navigator.clipboard.readText()).toBe(curl));
  expect(exports).toEqual([{token:"sealed-gateway-probe"}]);
  expect(dialog.getByRole("status")).toHaveTextContent(notice);
  expect(document.body.textContent).not.toContain("upstream-fixture");
});



it("does not submit all-account sync when no detection models are selected", async () => {
  saveSubModels("sync-empty", []);
  const writes: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    if (init?.method === "POST") writes.push(input);
    return Response.json({data: input.endsWith("/accounts") ? fixtures() : [], labels: {}});
  }));
  const user = userEvent.setup();
  mount("sync-empty");
  await screen.findByRole("table");
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "gpt-6-astra");
  await openSites();
  const button = screen.getByRole("button", {name: "一键同步并检测"});
  expect(button).toBeDisabled();
  await user.click(button);
  expect(writes).toEqual([]);
});


it("does not fall back to unscoped sync on an older backend", async () => {
  saveSubModels("sync-old-backend", ["gemini-4-argon"]);
  const writes: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async(input: string, init?: RequestInit) => {
    if (init?.method === "POST") {writes.push(new URL(input, location.origin).pathname); return new Response("404 page not found", {status: 404});}
    return Response.json({data: input.endsWith("/accounts") ? fixtures() : [], labels: {}});
  }));
  const user = userEvent.setup();
  mount("sync-old-backend");
  await screen.findByRole("table");
  await openSites();
  await user.click(screen.getByRole("button", {name: "一键同步并检测"}));
  expect(await screen.findByText("同步检测服务待更新，请稍后重试。")).toBeVisible();
  expect(writes).toEqual(["/analytics/v1/sub2api/accounts/sync-selected"]);
});

it("keeps accepted sync and the current page when its independent progress read fails without resubmitting", async () => {
  saveSubModels("accepted-sync-read-timeout", ["gemini-4-argon"]);
  let submitted = false;
  const posts: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    if (init?.method === "POST") {
      posts.push(new URL(input,location.origin).pathname);
      submitted = true;
      return Response.json({queued:2},{status:202});
    }
    if (input.endsWith("/accounts")) {
      if (submitted && new Headers(init?.headers).get("X-Console-View") !== "accounts") {
        throw new DOMException("signal timed out","TimeoutError");
      }
      return Response.json({data:fixtures().map(a=>({...a,state:submitted?"queued":"idle",job_kind:submitted?"sync":""}))});
    }
    return Response.json({data:[],labels:{}});
  }));
  const user = userEvent.setup();
  mount("accepted-sync-read-timeout");
  await screen.findByRole("table");
  await openSites();
  await user.click(screen.getByRole("button",{name:"一键同步并检测"}));
  expect(await screen.findByText("已提交 2 个账号，正在后台同步并检测。")).toBeVisible();
  await screen.findByText(/实时进度更新失败/);
  expect(screen.queryByText("signal timed out")).not.toBeInTheDocument();
  expect(screen.queryByRole("button",{name:"停止"})).not.toBeInTheDocument();
  expect(screen.getAllByText("same-group",{selector:"strong"})).toHaveLength(2);
  expect(screen.getByRole("button",{name:"一键同步并检测"})).toBeDisabled();
  await openChannels();
  expect(screen.queryByRole("status",{name:"加载渠道检测"})).not.toBeInTheDocument();
  await openSites();
  await user.click(screen.getByRole("button",{name:"重试进度"}));
  expect(posts).toEqual(["/analytics/v1/sub2api/accounts/sync-selected"]);
});

it.each(["accounts", "channel-management"])("does not report an empty filter result when %s has never loaded", async failedEndpoint => {
  let fail = true;
  const methods: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    methods.push(init?.method || "GET");
    const headersOnly = new Headers(init?.headers).get("X-Console-View") === "accounts";
    if (fail && input.endsWith("/" + failedEndpoint) && !headersOnly)
      throw new DOMException("signal timed out", "TimeoutError");
    if (input.endsWith("/accounts"))
      return Response.json({data: fixtures().map(a => headersOnly ? {...a, targets: []} : a)});
    return Response.json({data: [], labels: {}, unavailable_sources: []});
  }));
  const user = userEvent.setup();
  mount("filter-unavailable-" + failedEndpoint);
  await screen.findByText("暂时无法读取渠道");
  await user.selectOptions(screen.getByLabelText("检测模型筛选"), "gpt-5.5");
  await user.selectOptions(screen.getByLabelText("可用性筛选"), "success");
  expect(await screen.findByText("暂时无法读取渠道")).toBeVisible();
  expect(screen.queryByText("没有匹配的渠道")).not.toBeInTheDocument();
  expect(screen.queryByText("0 个渠道可检测")).not.toBeInTheDocument();
  expect(screen.getByRole("heading", {name:"渠道列表"}).parentElement).toHaveTextContent("—");
  expect(screen.getByRole("button", {name: /检测所选模型/})).toBeDisabled();
  fail = false;
  await user.click(screen.getByRole("button", {name:"刷新渠道管理"}));
  expect(await screen.findByText("没有匹配的渠道")).toBeVisible();
  expect(screen.queryByText("暂时无法读取渠道")).not.toBeInTheDocument();
  expect(screen.getByRole("button", {name:/检测所选模型 · 0 个渠道/})).toBeVisible();
  expect(methods.every(method => method === "GET")).toBe(true);
});

it("shows the durable sync selection instead of the 193-model historical catalog",async()=>{
 const data=fixtures().slice(0,1),a=data[0],t=a.targets[0];
 const models=[...SUB_MODELS,...Array.from({length:193-SUB_MODELS.length},(_,i)=>`extra-${i}`)];
 const selected=models.slice(0,32);
 a.state="running";a.job_kind="sync";a.sync_models=selected;
 t.models=models.map((model,i)=>({model,state:i<32?"queued":"done",message:"",result:{...t.result!,model,availability:{...t.result!.availability,status:"error",model_match:"unavailable"}}}));
 // Checkbox edits made after submission cannot relabel the running job.
 saveSubModels("scope-display",[models[100]],models);
 vi.stubGlobal("fetch",vi.fn(async(input:string)=>Response.json({data:input.endsWith("/accounts")?data:[]})));
 mount("scope-display");
 const table=await screen.findByRole("table");
 const status = within(table).getByText("0/32 可用").closest(".tip-target")!;
 expect(status).toBeVisible();
 fireEvent.focus(status);
 const diagnostic = await screen.findByRole("tooltip");
 expect(diagnostic).toHaveTextContent("本次已选 32 个模型");
 expect(diagnostic).toHaveTextContent("32 个排队 / 检测中");
 expect(diagnostic).toHaveTextContent("全部 193 个模型记录");
 expect(table).not.toHaveTextContent("193 个失败");
});
