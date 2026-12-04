import { afterEach, expect, it, vi } from "vitest";
import type { ComponentProps } from "react";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as Tooltip from "@radix-ui/react-tooltip";
import { Sub2apiImport } from "./Sub2apiImport";
import type { SubAccount, SubTarget } from "./Sub2apiChecks";
import type { InstalledChannel, SubImportsQuery } from "./sub2apiImports";
import type { ConsoleSourcesQuery } from "./consoleSources";
import type { ModelPrice } from "./types";

afterEach(() => vi.unstubAllGlobals());
const account = {
  id: "account",
  name: "站点",
  base: "https://site.test",
  email: "fixture@example.com",
  targets: [],
} as unknown as SubAccount;
const target = {
  group_id: 1,
  name: "Claude Max",
  models: [],
  result: null,
} as unknown as SubTarget;
const imported = (source: string): InstalledChannel => ({
  account_id: "account",
  group_id: 1,
  source_id: source,
  source_name: source === "primary" ? "Fugue" : "DigitalOcean",
  api_key_id: "key1",
  key_position: 1,
  key_prefix: "masked-one",
  provider: "temp",
  name: `站点接入-${source}`,
  models: ["claude-opus-5-5"],
  positions: { "claude-opus-5-5": 2 },
  revision: "r1",
  manageable: true,
  protocol: "messages",
  engine: "claude",
  engine_mode: "auto",
});
const configured = (source: string): InstalledChannel => ({
  ...imported(source),
  models: ["claude-opus-5-5", "native-only", "do-only"],
  kind: "configured",
  provider: "native",
  name: `原生-${source}`,
  api_key_id: "",
  key_position: 0,
  key_prefix: "",
  binding_status: "matched",
  bound_keys: [
    {
      account_id: "account",
      account_name: "站点",
      base: "https://site.test",
      group_id: 1,
      remote_key_id: 42,
    },
  ],
});
function mount(checkedTarget: SubTarget = target, prices?: ModelPrice[],
  addProps?: Pick<ComponentProps<typeof Sub2apiImport>, "initialAdd" | "submitAdd">,
  data: InstalledChannel[] = [
    imported("primary"),
    imported("do"),
    configured("primary"),
    configured("do"),
  ]) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return {client, ...render(
    <QueryClientProvider client={client}>
      <Tooltip.Provider>
        <Sub2apiImport
          {...addProps}
          account={account}
          target={checkedTarget}
          prices={prices}
          imports={
            {
              data: { data, labels: {}, unavailable_sources: [] },
              isPending: false,
              isError: false,
            } as unknown as SubImportsQuery
          }
          sources={
            {
              data: {
                data: [
                  { id: "primary", name: "Fugue" },
                  { id: "do", name: "DigitalOcean" },
                ],
              },
            } as ConsoleSourcesQuery
          }
          close={() => {}}
        />
      </Tooltip.Provider>
    </QueryClientProvider>,
  )};
}
const route = (
  provider: string,
  model: string,
  key = "key1",
  position = 1,
) => ({
  provider,
  model,
  api_key_id: key,
  key_position: key === "key1" ? 1 : 2,
  key_prefix: key === "key1" ? "masked-one" : "masked-two",
  position,
});

it("reads the serving order for a site-only binding and never shows its obsolete saved position", async () => {
  const model = "gemini-4-neon";
  const vertex = "apichatgpt-vertex-1";
  const other = "apichatgpt-other-0.4";
  let resolveInitial!: (response: Response) => void;
  const initial = new Promise<Response>(resolve => { resolveInitial = resolve; });
  const response = (channels: string[], extra = {}) => Response.json({
    data: [route(vertex, model), route(other, model)],
    unavailable_keys: [],
    route_orders: {key1:{[model]:channels}},
    ...extra,
  });
  let next: () => Response | Promise<Response> = () => initial;
  vi.stubGlobal("fetch", vi.fn(async (input: string) => {
    if (input.endsWith("/primary/channel-routes")) return next();
    return Response.json({data:[], unavailable_sources:[]});
  }));
  const {client} = mount(target, undefined, undefined, [{
    ...imported("primary"), provider: vertex, name: "apichatgpt-1",
    models:[model], positions:{[model]:1},
  }]);
  const table = screen.getByRole("table", {name:"当前模型路由"});
  const selectors = screen.getByLabelText("查看 API key");
  const row = within(table).getByRole("row", {name:/gemini-4-neon/});
  expect(row).toHaveTextContent("正在核对");
  expect(row).not.toHaveTextContent("第 1 位");
  resolveInitial(response(["sub102522", other]));
  await within(row).findByText("未接入当前分组");
  const refresh = () => client.invalidateQueries({queryKey:["channel-routes","primary"]});
  next = () => response([vertex, "sub102522", other]);
  await refresh();
  await within(row).findByText("第 1 位");
  next = () => response([vertex], {snapshot_consistent:false, route_orders_unavailable:true});
  await refresh();
  await within(row).findByText("无法核对");
  next = () => new Response("网关暂时不可用".repeat(100), {status:503});
  await refresh();
  expect(row).toHaveTextContent("无法核对");
  expect(row).not.toHaveTextContent("网关暂时不可用");
  expect(screen.getByRole("table", {name:"当前模型路由"})).toBe(table);
  expect(screen.getByLabelText("查看 API key")).toBe(selectors);
});

it("defaults away from an exact-group confirmed or provisional mismatch but permits explicit choice", async () => {
 const mismatch = {state:"done", account_id:account.id, group_id:target.group_id, model:"gpt-6-sol", result:{status:"mismatch",probability:0}};
 const data = [
   mismatch,
   {...mismatch, model:"gpt-6.2-sol", result:{...mismatch.result, status:"insufficient", decision:"partial", used_outputs:2,
     prediction:"gpt-6-astra", expected_class:"gpt-6.2-sol", expected_class_id:"gpt-6.2-sol",
     candidates:[{model:"gpt-6-astra",display_name:"GPT-6 Astra",probability:null}]}},
   {...mismatch, model:"gpt-6.2-astra", result:{status:"insufficient",decision:"partial",probability:null}},
   {...mismatch, model:"gpt-5.5", group_id:2},
 ];
 vi.stubGlobal("fetch", vi.fn(async (input:string) => {
   if (input.includes("/model-fingerprints?")) {
     expect(Object.fromEntries(new URL(input).searchParams)).toEqual({account_id:account.id,group_id:"1"});
     return Response.json({data});
   }
   return Response.json({data:[],unavailable_keys:[],unavailable_sources:[]});
 }));
 const models = [...data.map(row=>row.model), "gpt-5.6-sol"].map(model => ({model,state:"done",message:"",result:{model,availability:{status:"success",protocol:"responses"}}}));
 mount({...target,active:true,models} as SubTarget);
 const user = userEvent.setup();
 await user.click(await screen.findByRole("button",{name:/新增接入/}));
 const checkbox = (name:string) => screen.getByRole("checkbox",{name});
 await waitFor(()=>expect(checkbox("gpt-6-sol")).toBeEnabled());
 expect(checkbox("gpt-6-sol")).not.toBeChecked();
 expect(checkbox("gpt-6.2-sol")).not.toBeChecked();
 expect(checkbox("gpt-6.2-astra")).toBeChecked();
 expect(checkbox("gpt-5.5")).toBeChecked();
 expect(checkbox("gpt-5.6-sol")).toBeChecked();
 expect(checkbox("gpt-6-sol").closest("label")).toHaveTextContent("不匹配");
 expect(checkbox("gpt-6.2-sol").closest("label")).toHaveTextContent("暂判不匹配");
 await user.click(checkbox("gpt-6-sol"));
 expect(checkbox("gpt-6-sol")).toBeChecked();
 await user.click(checkbox("gpt-6.2-sol"));
 expect(checkbox("gpt-6.2-sol")).toBeChecked();
});

it("waits for complete group receipts before initializing import defaults", async () => {
  let resolve!: (response: Response) => void;
  const calls: {url:string; init?:RequestInit}[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    calls.push({url,init});
    if (url.includes("/groups/1/details")) return new Promise<Response>(done => {resolve=done;});
    return Response.json({ data: [], unavailable_keys: [], unavailable_sources: [] });
  }));
  mount({...target, receipt_model:"gpt-5.5"}, [
    {model:"gpt-5.5",input:1,output:2,verified:true},
    {model:"gpt-6-sol",input:1,output:2,verified:true},
  ] as ModelPrice[]);
  expect((await screen.findByRole("status", {name:"读取完整模型检测结果"})).textContent).toBe("");
  expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
  expect(screen.queryByRole("button",{name:"添加到渠道"})).not.toBeInTheDocument();
  const models = ["gpt-5.5","gpt-6-sol"].map((model,index)=>({model,state:"done",message:"",result:{model,checked_at:1,verdict:"pass",
    availability:{status:"success",protocol:"responses",usage:{status:"matched",input_price:index?99:1,output_price:2,input_tokens:5,output_tokens:5}},quality:{status:"error"}}}));
  resolve(Response.json({format:"summary-v1",version:"full",base_version:"",removed:[],order:["group"],data:[{id:"group",value:{account_id:account.id,target:{...target,models}}}]}));
  const user=userEvent.setup();
  await user.click(await screen.findByRole("button",{name:/新增接入/}));
  expect(screen.getByRole("checkbox",{name:/^gpt-5.5/})).toBeChecked();
  expect(screen.getByRole("checkbox",{name:/^gpt-6-sol/})).not.toBeChecked();
  const detail=calls.find(call=>call.url.includes("/groups/1/details"))!;
  expect(detail.url).toContain("include_rates=0");
  expect(detail.url).not.toContain("model=");
  expect(new Headers(detail.init?.headers).get("X-Console-View")).toBe("summary");
  expect(calls.every(call=>!call.init?.method)).toBe(true);
});

it("keeps import unavailable after an incomplete group read and allows explicit retry", async () => {
  let reads=0;
  vi.stubGlobal("fetch",vi.fn(async (url:string)=>{
    if(url.includes("/groups/1/details")) {
      reads++;
      return reads===1 ? Response.json({data:[{...account,targets:[{...target,group_id:999}]}]})
        : Response.json({data:[{...account,targets:[target]}]});
    }
    return Response.json({data:[],unavailable_keys:[],unavailable_sources:[]});
  }));
  mount({...target,receipt_model:"gpt-5.5"});
  expect(await screen.findByRole("alert")).toHaveTextContent("完整模型数据不完整");
  expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
  await userEvent.setup().click(screen.getByRole("button",{name:"重试"}));
  await screen.findByRole("button",{name:/新增接入/});
  expect(reads).toBe(2);
});
it("uses one source/key selector and one table for native and imported routes, preserving edit scope", async () => {
  const writes: any[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      if (input.endsWith("/import-status")) return Response.json({ state: "idle", job_kind: "", can_import: true });
      if (init?.method === "PATCH" || init?.method === "POST") {
        writes.push({ path: input, body: JSON.parse(String(init.body)) });
        return Response.json({ message: "已更新" });
      }
      if (input.includes("channel-options"))
        return Response.json({
          revision: "fresh",
          keys: [
            { key_id: "key1", position: 1, prefix: "masked-one" },
            { key_id: "key2", position: 2, prefix: "masked-two" },
          ],
          channels: [
            { provider: "peer", model: "native-only" },
            { provider: "native", model: "native-only" },
          ],
        });
      if (input.includes("/groups/")) return Response.json({data:[{...account, targets:[target]}]});
      if (input.includes("/primary/"))
        return Response.json({
          data: [
            { ...route("temp", "claude-opus-5-5"), origin_provider: "native" }, // same binding discovered twice
            route("native", "claude-opus-5-5"), // distinct provider must remain
            route("native", "native-only", "key2", 2),
            route("unrelated", "must-not-show", "key3"),
          ],
          unavailable_keys: [],
        });
      return Response.json({
        data: [route("native", "do-only")],
        unavailable_keys: [],
      });
    }),
  );
  mount();
  const user = userEvent.setup();
  await screen.findByRole("button", { name: "已接入 3" });
  expect(screen.getAllByLabelText("查看 uni-api 来源")).toHaveLength(1);
  expect(screen.getAllByLabelText("查看 API key")).toHaveLength(1);
  expect(screen.queryByText(/已有渠道 ·/)).not.toBeInTheDocument();
  expect(screen.getAllByText(/自动识别（实际：claude）/).length).toBeGreaterThan(0);
  for (const row of document.querySelectorAll(".route-binding-provider")) {
    expect(
      within(row as HTMLElement)
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual(["编辑", "渠道设置", "删除"]);
  }
  const table = screen.getByRole("table", { name: "当前模型路由" });
  expect(within(table).getAllByRole("row")).toHaveLength(3);
  expect(table).toHaveTextContent("站点接入-primary");
  expect(table).toHaveTextContent("原生-primary");
  expect(table).toHaveTextContent("第 2 位");
  expect(table).toHaveTextContent("第 1 位");
  expect(table).not.toHaveTextContent("do-only");
  expect(
    screen.getByLabelText("查看 API key").querySelectorAll("option"),
  ).toHaveLength(2);
  await user.selectOptions(screen.getByLabelText("查看 API key"), "key2");
  expect(screen.getByRole("table")).toHaveTextContent("native-only");
  expect(screen.getByRole("table")).not.toHaveTextContent("claude-opus-5-5");
  expect(screen.getByRole("button", { name: "删除" })).toBeEnabled();
  expect(screen.getByRole("button", { name: "渠道设置" })).toBeEnabled();
  await user.click(screen.getByRole("button", { name: "编辑" }));
  const edit = within(screen.getByRole("dialog", { name: "添加到渠道" }));
  await waitFor(() =>
    expect(edit.getByLabelText("native-only 的路由位置")).toBeEnabled(),
  );
  expect(edit.getByRole("checkbox", { name: "native-only" })).toBeChecked();
  expect(edit.getByRole("button", { name: "添加重命名" })).toBeVisible();
  expect(edit.getByLabelText("添加到 API key")).toHaveValue("key2");
  expect(edit.getByLabelText("渠道添加位置")).toHaveValue("per-model");
  await user.selectOptions(edit.getByLabelText("native-only 的路由位置"), "1");
  await user.click(edit.getByRole("button", { name: "保存更改" }));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0]).toEqual({
    path: expect.stringContaining("/v1/channel-management"),
    body: {
      source_id: "primary",
      provider: "native",
      edit_provider: "native",
      api_key_id: "key2",
      revision: "fresh",
      models: ["native-only"],
      model_mappings: {},
      position: 1,
      positions: { "native-only": 1 },
    },
  });
  await waitFor(() =>
    expect(
      screen.queryByRole("button", { name: "保存更改" }),
    ).not.toBeInTheDocument(),
  );
  await user.selectOptions(screen.getByLabelText("查看 uni-api 来源"), "do");
  expect(screen.getByLabelText("查看 API key")).toHaveValue("key1");
  expect(screen.getByRole("table")).toHaveTextContent("do-only");
  expect(screen.getByRole("table")).not.toHaveTextContent("native-only");
  await user.click(screen.getAllByRole("button", { name: "删除" })[0]);
  let confirmation = within(screen.getByRole("dialog", { name: "删除渠道接入" }));
  expect(confirmation.getByText("DigitalOcean · Key 1")).toBeVisible();
  expect(confirmation.getByText("站点接入-do")).toBeVisible();
  await user.click(confirmation.getByRole("button", { name: "取消" }));
  expect(writes).toHaveLength(1);
  expect(screen.queryByRole("dialog", { name: "删除渠道接入" })).not.toBeInTheDocument();
  await user.click(screen.getAllByRole("button", { name: "删除" })[0]);
  await user.click(screen.getByRole("button", { name: "确认删除" }));
  await waitFor(() => expect(writes).toHaveLength(2));
  expect(writes[1].body).toMatchObject({
    action: "delete",
    source_id: "do",
    api_key_id: "key1",
    account_id: "account",
    group_id: 1,
  });
});
it("keeps imported bindings visible when native routes fail and can retry the shared selector", async () => {
  let failed = true;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string) => {
      if (input.includes("/primary/"))
        return failed
          ? new Response("路由暂不可用", { status: 503 })
          : Response.json({
              data: [route("native", "native-only", "key2")],
              unavailable_keys: [],
            });
      return Response.json({ data: [], unavailable_keys: [] });
    }),
  );
  mount();
  const user = userEvent.setup();
  expect(await screen.findByRole("alert")).toHaveTextContent("路由暂不可用");
  expect(screen.getByRole("table")).toHaveTextContent("claude-opus-5-5");
  expect(screen.getAllByLabelText("查看 API key")).toHaveLength(1);
  failed = false;
  await user.click(screen.getByRole("button", { name: "重新读取路由" }));
  await screen.findByRole("option", { name: /^Key 2 · masked-two · 近 24 小时/ });
  await user.selectOptions(screen.getByLabelText("查看 API key"), "key2");
  expect(screen.getByRole("table")).toHaveTextContent("native-only");
});

it("keeps saved site models checked but blocks untested models in edit mode",async()=>{
 const writes:any[]=[];
 vi.stubGlobal('fetch',vi.fn(async(input:string,init?:RequestInit)=>{
  if(init?.method==='PATCH'){writes.push(JSON.parse(String(init.body)));return Response.json({message:'已更新'});}
  if(input.includes('channel-options'))return Response.json({revision:'r1',supported:true,manageable:true,provider:'temp',keys:[{key_id:'key1',position:1,prefix:'masked'}],channels:[{provider:'temp',model:'claude-opus-5-5'}]});
  return Response.json({data:[],unavailable_keys:[],unavailable_sources:[]});
 }));
 mount();const user=userEvent.setup();
 await user.click(await screen.findByRole('button',{name:'编辑'}));
 const saved=await screen.findByRole('checkbox',{name:/^claude-opus-5-5/});
 expect(saved).toBeChecked();
 const added=screen.getByRole('checkbox',{name:/^gpt-6-sol/});
 expect(added).toBeDisabled();expect(added).not.toBeChecked();
 await user.click(added);
 await waitFor(()=>expect(screen.getByRole('button',{name:'保存更改'})).toBeEnabled());
 await user.click(screen.getByRole('button',{name:'保存更改'}));
 await waitFor(()=>expect(writes).toHaveLength(1));
 expect(writes[0]).toMatchObject({action:'replace',models:['claude-opus-5-5']});
});

it("uses the same availability restrictions for site edits and aliases",async()=>{
 const writes:any[]=[];
 vi.stubGlobal('fetch',vi.fn(async(input:string,init?:RequestInit)=>{
  if(init?.method==='PATCH'){writes.push(JSON.parse(String(init.body)));return Response.json({message:'已更新'});}
  if(input.includes('channel-options'))return Response.json({revision:'r1',supported:true,manageable:true,provider:'temp',keys:[{key_id:'key1',position:1,prefix:'masked'}],channels:[{provider:'temp',model:'claude-opus-5-5'}]});
  return Response.json({data:[],unavailable_keys:[],unavailable_sources:[]});
 }));
 const models=[['claude-opus-5-5','error'],['gpt-6-sol','error'],['gpt-5.5','success']].map(([model,status])=>({model,state:'done',message:'',result:{model,availability:{status,protocol:'responses'}}}));
 mount({...target,models} as SubTarget);
 const user=userEvent.setup();
 await user.click(await screen.findByRole('button',{name:'编辑'}));
 await waitFor(()=>expect(screen.getByRole('button',{name:'保存更改'})).toBeEnabled());
 const saved=screen.getByRole('checkbox',{name:'claude-opus-5-5'});
 expect(saved).toBeChecked();expect(saved).toBeEnabled();
 const failed=screen.getByRole('checkbox',{name:'gpt-6-sol'});
 expect(failed).toBeDisabled();expect(failed.closest('label')).toHaveTextContent('检测失败');
 await user.click(screen.getByRole('checkbox',{name:'gpt-5.5'}));
 await user.click(screen.getByRole('button',{name:'添加重命名'}));
 expect(within(screen.getByLabelText('重命名 1 上游模型')).getByRole('option',{name:'gpt-6-sol'})).toBeDisabled();
 await user.click(screen.getByRole('button',{name:'删除重命名 1'}));
 await user.click(saved);expect(saved).toBeDisabled();
 await user.click(screen.getByRole('button',{name:'保存更改'}));
 await waitFor(()=>expect(writes).toHaveLength(1));
 expect(writes[0].models).toEqual(['gpt-5.5']);
});

it("recovers an expired site session in place without slow refetches or losing the import draft", async () => {
  const writes: { path: string; body: any }[] = [];
  let importAttempts = 0;
  let postFailureReads = 0;
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
      if (input.endsWith("/import-status")) return Response.json({ state: "idle", job_kind: "", can_import: true });
    if (input.endsWith("/channel-tier-options")) return Response.json({verified: {}, total: 1});
    if (init?.method === "POST") {
      writes.push({ path: input, body: JSON.parse(String(init.body)) });
      if (input.endsWith("/accounts/account/login")) return Response.json({ authenticated: true, queued: false });
      importAttempts++;
      return importAttempts === 1
        ? new Response("站点保存的登录会话已失效，请重新登录站点后继续", { status: 400 })
        : Response.json({ message: "添加成功" });
    }
    if (input.includes("channel-options")) return Response.json({
      revision: "r1", supported: true, manageable: true,
      keys: [{ key_id: "key2", position: 2, prefix: "masked-two" }],
      channels: [{ provider: "peer", model: "gpt-6-sol" }, { provider: "peer", model: "public-alias" }],
    });
    if (importAttempts > 0) {
      postFailureReads++;
      // Unrelated source reads may stay pending. Authentication recovery must
      // never wait for them or unnecessarily start them after a rejected add.
      return new Promise<Response>(() => {});
    }
    return Response.json({ data: [], unavailable_keys: [], unavailable_sources: [] });
  }));
  const models = ["gpt-6-sol", "gpt-5.5"].map(model => ({
    model, state: "done", message: "", result: { model, availability: { status: "success", protocol: "responses" } },
  }));
  mount({ ...target, models } as SubTarget);
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: /新增接入/ }));
  await user.selectOptions(screen.getByLabelText("添加到 uni-api 来源"), "primary");
  await user.selectOptions(screen.getByLabelText("添加到 API key"), "key2");
  await waitFor(() => expect(screen.getByRole("button", { name: "添加到渠道" })).toBeEnabled());
  await user.click(screen.getByRole("checkbox", { name: "gpt-5.5" }));
  await user.click(screen.getByRole("button", { name: "添加重命名" }));
  await user.selectOptions(screen.getByLabelText("重命名 1 上游模型"), "gpt-6-sol");
  await user.type(screen.getByLabelText("重命名 1 对外模型名"), "public-alias");
  await user.selectOptions(screen.getByLabelText("渠道添加位置"), "per-model");
  await user.selectOptions(screen.getByLabelText("gpt-6-sol 的路由位置"), "2");
  await waitFor(() => expect(screen.getByRole("button", { name: "添加到渠道" })).toBeEnabled());
  await user.click(screen.getByRole("button", { name: "添加到渠道" }));
  const recover = await screen.findByRole("button", { name: "重新登录站点" });
  expect(recover).toBeEnabled();
  expect(screen.getByRole("button", { name: "关闭添加渠道" })).toBeEnabled();
  expect(postFailureReads).toBe(0);
  await user.click(recover);
  let login = screen.getByRole("dialog", { name: "重新登录站点账号" });
  await user.click(within(login).getByRole("button", { name: "取消" }));
  expect(screen.getByLabelText("重命名 1 对外模型名")).toHaveValue("public-alias");
  await user.click(screen.getByRole("button", { name: "重新登录站点" }));
  login = screen.getByRole("dialog", { name: "重新登录站点账号" });
  await user.type(within(login).getByLabelText("账号密码"), "fixture-password");
  await user.click(within(login).getByRole("button", { name: "登录并返回" }));
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "重新登录站点账号" })).not.toBeInTheDocument());
  expect(screen.getByLabelText("添加到 uni-api 来源")).toHaveValue("primary");
  expect(screen.getByLabelText("添加到 API key")).toHaveValue("key2");
  expect(screen.getByRole("checkbox", { name: "gpt-6-sol" })).toBeChecked();
  expect(screen.getByRole("checkbox", { name: "gpt-5.5" })).not.toBeChecked();
  expect(screen.getByLabelText("重命名 1 对外模型名")).toHaveValue("public-alias");
  expect(screen.getByLabelText("gpt-6-sol 的路由位置")).toHaveValue("2");
  expect(postFailureReads).toBe(0);
  expect(writes[1].path).toMatch(/\/accounts\/account\/login$/);
  await user.click(screen.getByRole("button", { name: "添加到渠道" }));
  await waitFor(() => expect(importAttempts).toBe(2));
  expect(writes[2].body).toEqual(writes[0].body);
  expect(JSON.stringify(localStorage)).not.toContain("fixture-password");
  expect(JSON.stringify(sessionStorage)).not.toContain("fixture-password");
});

it("checks live group state without blocking source selection and disables stale successful models", async () => {
  let resolveAccess!: (response: Response) => void;
  let recovered = false;
  const writes: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
      if (input.endsWith("/import-status")) return Response.json({ state: "idle", job_kind: "", can_import: true });
    if (input.endsWith("/channel-tier-options")) return Response.json({verified: {}, total: 1});
    if (init?.method === "POST") { writes.push(input); return Response.json({}); }
    if (input.endsWith("/groups/1/access")) {
      if (recovered) return Response.json({ available: true, status: "available" });
      return new Promise<Response>(resolve => { resolveAccess = resolve; });
    }
    if (input.includes("channel-options")) return Response.json({
      revision: "r1", supported: true, manageable: true,
      keys: [{ key_id: "key2", position: 2, prefix: "masked-two" }],
      channels: [],
    });
    return Response.json({ data: [], unavailable_keys: [], unavailable_sources: [] });
  }));
  const models = [{ model: "gpt-6-sol", state: "done", message: "", result: { model: "gpt-6-sol", availability: { status: "success", protocol: "responses" } } }];
  mount({ ...target, active: true, models } as SubTarget);
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: /新增接入/ }));
  await user.selectOptions(screen.getByLabelText("添加到 uni-api 来源"), "primary");
  await user.selectOptions(screen.getByLabelText("添加到 API key"), "key2");
  expect(screen.getByLabelText("添加到 API key")).toBeEnabled();
  resolveAccess(Response.json({ available: false, status: "disabled", message: "站点已停用该分组，无法新增接入。" }));
  await screen.findByText("站点已停用该分组，无法新增接入。");
  expect(screen.getByRole("button", { name: "添加到渠道" })).toBeDisabled();
  expect(screen.getByRole("checkbox", { name: "gpt-6-sol" })).toBeDisabled();
  expect(writes).toHaveLength(0);
  recovered = true;
  await user.click(screen.getByRole("button", { name: "重新检查分组状态" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "添加到渠道" })).toBeEnabled());
  expect(screen.getByRole("checkbox", { name: "gpt-6-sol" })).toBeChecked();
  expect(screen.getByLabelText("添加到 API key")).toHaveValue("key2");
  expect(writes).toHaveLength(0);
});

it("waits for the live account task and automatically restores add without losing the draft", async () => {
  let running = true;
  let statusReads = 0;
  const writes: any[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    if (input.endsWith("/channel-tier-options")) return Response.json({verified: {}, total: 1});
    if (input.endsWith("/import-status")) {
      statusReads++;
      return Response.json(running
        ? { state: "running", job_kind: "sync", can_import: false, message: "账号正在同步检测，完成后可添加渠道。当前选择会保留。" }
        : { state: "idle", job_kind: "", can_import: true });
    }
    if (init?.method === "POST") { writes.push(JSON.parse(String(init.body))); return Response.json({ message: "已添加" }); }
    if (input.endsWith("/groups/1/access")) return Response.json({ available: true, status: "available" });
    if (input.includes("channel-options")) return Response.json({
      revision: "r1", supported: true, manageable: true,
      keys: [{ key_id: "key2", position: 2, prefix: "masked-two" }], channels: [],
    });
    return Response.json({ data: [], unavailable_keys: [], unavailable_sources: [] });
  }));
  // The account prop is an old snapshot; submission must use live task state.
  const models = ["gpt-6-sol", "gpt-5.5"].map(model => ({ model, state: "done", message: "", result: { model, availability: { status: "success", protocol: "responses" } } }));
  mount({ ...target, active: true, models } as SubTarget);
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: /新增接入/ }));
  await screen.findByText(/账号正在同步检测/);
  await user.selectOptions(screen.getByLabelText("添加到 uni-api 来源"), "primary");
  await user.selectOptions(screen.getByLabelText("添加到 API key"), "key2");
  await user.click(screen.getByRole("checkbox", { name: "gpt-5.5" }));
  await user.click(screen.getByRole("button", { name: "添加重命名" }));
  await user.selectOptions(screen.getByLabelText("重命名 1 上游模型"), "gpt-6-sol");
  await user.type(screen.getByLabelText("重命名 1 对外模型名"), "public-alias");
  expect(screen.getByRole("button", { name: "添加到渠道" })).toBeDisabled();
  await user.click(screen.getByRole("button", { name: "添加到渠道" }));
  expect(writes).toHaveLength(0);
  running = false;
  // No manual refresh and no auto-submit: the local status poll unlocks the form.
  await waitFor(() => expect(screen.getByRole("button", { name: "添加到渠道" })).toBeEnabled(), { timeout: 7000 });
  expect(statusReads).toBeGreaterThanOrEqual(2);
  expect(screen.queryByText(/账号正在同步检测/)).not.toBeInTheDocument();
  expect(screen.getByLabelText("添加到 API key")).toHaveValue("key2");
  expect(screen.getByRole("checkbox", { name: "gpt-5.5" })).not.toBeChecked();
  expect(screen.getByLabelText("重命名 1 对外模型名")).toHaveValue("public-alias");
  expect(writes).toHaveLength(0);
  await user.click(screen.getByRole("button", { name: "添加到渠道" }));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0].model_mappings).toEqual({ "public-alias": "gpt-6-sol" });
}, 12000);

it.each([false, true])("preselects Fast and submits it with the correct evidence scope (site-only: %s)", async (siteOnly) => {
  let resolveOptions!: (response: Response) => void;
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/channel-tier-options")) {
      expect(JSON.parse(String(init?.body))).toMatchObject({
        account_id: account.id, group_id: 1, source_id: "primary", api_key_id: "key2",
        models: ["gpt-6-sol"], protocols: {"gpt-6-sol": "responses"},
      });
      return new Promise<Response>(resolve => {resolveOptions = resolve;});
    }
    if (url.endsWith("/import-status")) return Response.json({state: "idle", can_import: true});
    if (url.endsWith("/groups/1/access")) return Response.json({available: true, status: "available"});
    if (url.includes("channel-options")) return Response.json({
      revision: "r1", supported: true, manageable: true,
      keys: [{key_id: "key2", position: 2, prefix: "masked-two"}], channels: [],
    });
    if (init?.method === "POST") {
      writes.push(JSON.parse(String(init.body)));
      return Response.json({message: "已添加"});
    }
    return Response.json({data: [], unavailable_keys: [], unavailable_sources: []});
  }));
  const model = "gpt-6-sol";
  mount({...target, active: true,
    models: [{model, state: "done", message: "", result: {model, availability: {status: "success", protocol: "responses"}}}],
  } as SubTarget);
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", {name: /新增接入/}));
  await user.selectOptions(screen.getByLabelText("添加到 uni-api 来源"), "primary");
  await user.selectOptions(screen.getByLabelText("添加到 API key"), "key2");
  const group = within(screen.getByRole("group", {name: "渠道能力"}));
  expect(group.getByRole("combobox", {name: "远程压缩策略"})).toHaveValue("auto");
  const fast = group.getByRole("checkbox", {name: "开启 Fast"});
  const ultra = group.getByRole("checkbox", {name: "开启 Ultrafast"});
  const add = screen.getByRole("button", {name: "添加到渠道"});
  await waitFor(() => expect(resolveOptions).toBeTypeOf("function"));
  expect(add).toBeDisabled();
  resolveOptions(Response.json({
    verified: siteOnly ? {} : {fast: 1},
    site_supported: {fast: 1},
    total: 1,
  }));
  await waitFor(() => expect(fast).toBeChecked());
  expect(ultra).not.toBeChecked();
  expect(ultra).toBeDisabled();
  expect(group.getByText(siteOnly ? "分组已验证支持" : "已验证 1/1")).toBeVisible();
  if (!siteOnly) await user.click(fast);
  await user.click(add);
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0]).toMatchObject({
    service_tier_enabled: siteOnly ? {} : {fast: false},
    service_tier_site_choices: siteOnly ? {fast: true} : {},
    models: [model],
  });
});

it.each([true, false])("only offers Ultrafast compaction on a compatible destination (%s)", async (supported) => {
  const writes: {path: string; body: unknown}[] = [];
  vi.stubGlobal("fetch", vi.fn(async (path: string, init?: RequestInit) => {
    if (path.endsWith("/channel-tier-options")) return Response.json({verified: {}, total: 1});
    if (path.endsWith("/import-status")) return Response.json({state: "idle", can_import: true});
    if (path.endsWith("/groups/1/access")) return Response.json({available: true, status: "available"});
    if (path.includes("channel-options")) return Response.json({
      supported: true, manageable: true, revision: "r1", compaction_ultrafast_only: supported,
      keys: [{key_id: "key2", position: 2, prefix: "masked-two"}], channels: [],
    });
    if (init?.method === "POST") {
      writes.push({path, body: JSON.parse(String(init.body))});
      return Response.json({message: "已添加"});
    }
    return Response.json({data: [], unavailable_keys: [], unavailable_sources: []});
  }));
  const model = "gpt-6-sol";
  mount({...target, active: true,
    models: [{model, state: "done", message: "", result: {model, availability: {status: "success", protocol: "responses"}}}],
  } as SubTarget);
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", {name: /新增接入/}));
  await user.selectOptions(screen.getByLabelText("添加到 uni-api 来源"), "primary");
  await user.selectOptions(screen.getByLabelText("添加到 API key"), "key2");
  const add = screen.getByRole("button", {name: "添加到渠道"});
  await waitFor(() => expect(add).toBeEnabled());
  const mode = screen.getByRole("combobox", {name: "远程压缩策略"});
  const scope = within(mode).getByRole("option", {name: "仅 Ultrafast"});
  if (supported) {
    expect(screen.getByRole("checkbox", {name: "开启 Ultrafast"})).toBeDisabled();
    await user.selectOptions(mode, "ultrafast");
    expect(mode).toHaveValue("ultrafast");
  } else {
    expect(scope).toBeDisabled();
  }
  await user.click(add);
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(new URL(writes[0].path).pathname).toMatch(supported
    ? /\/sub2api\/channels\/ultrafast-compaction$/
    : /\/sub2api\/channels$/);
  if (supported) expect(writes[0].body).toMatchObject({compaction_enabled: true});
});

it.each([
  {gateway: true, site: undefined, mode: "auto", expected: undefined, status: "支持"},
  {gateway: true, site: "unsupported", mode: "auto", expected: undefined, status: "支持"},
  {gateway: null, site: "unsupported", mode: "auto", expected: undefined, status: "未确认"},
  {gateway: false, site: "unsupported", mode: "auto", expected: false, status: "不支持"},
  {gateway: false, site: "supported", mode: "auto", expected: undefined, status: "不支持"},
  {gateway: true, site: "supported", mode: "disabled", expected: false, status: "支持"},
  {gateway: false, site: "unsupported", mode: "enabled", expected: true, status: "不支持"},
] as const)("applies Gemini compression policy for gateway $gateway, site $site and mode $mode", async ({gateway, site, mode, expected, status}) => {
  const writes: Record<string, unknown>[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    if (input.endsWith("/channel-tier-options")) return Response.json({verified: {}, total: 1});
    if (input.endsWith("/import-status")) return Response.json({state: "idle", can_import: true});
    if (input.endsWith("/groups/1/access")) return Response.json({available: true, status: "available"});
    if (input.includes("channel-options")) {
      const params = new URL(input).searchParams;
      if (params.has("api_key_id")) expect(params.get("include_compaction_mode")).toBe("true");
      return Response.json({
        supported: true, manageable: true, revision: "r1", gateway_prompt_compaction: gateway,
        keys: [{key_id: "key2", position: 2, prefix: "masked-two"}], channels: [],
      });
    }
    if (init?.method === "POST") {
      writes.push(JSON.parse(String(init.body)));
      return Response.json({message: "已添加"});
    }
    return Response.json({data: [], unavailable_keys: [], unavailable_sources: []});
  }));
  const model = "gemini-4-neon";
  mount({...target, active: true,
    compaction: site && {status: site, model: "gpt-5.6-sol", checked_at: 1, attempts: []},
    models: [{model, state: "done", message: "", result: {model, availability: {status: "success", protocol: "responses"}}}],
  } as SubTarget);
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", {name: /新增接入/}));
  await user.selectOptions(screen.getByLabelText("添加到 uni-api 来源"), "primary");
  await user.selectOptions(screen.getByLabelText("添加到 API key"), "key2");
  const add = screen.getByRole("button", {name: "添加到渠道"});
  await waitFor(() => expect(add).toBeEnabled());
  expect(screen.getByText("网关压缩适配：" + status)).toBeVisible();
  const select = screen.getByRole("combobox", {name: "远程压缩策略"});
  expect(select).toHaveValue("auto");
  if (mode !== "auto") await user.selectOptions(select, mode);
  await user.click(add);
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0]).toMatchObject({models: [model]});
  if (expected === undefined) expect(writes[0]).not.toHaveProperty("compaction_enabled");
  else expect(writes[0]).toHaveProperty("compaction_enabled", expected);
});

it.each(["auto", "disabled"] as const)("preserves %s in a reopened draft and re-evaluates only automatic policy after switching sources", async mode => {
  vi.stubGlobal("fetch", vi.fn(async (input: string) => {
    if (input.endsWith("/channel-tier-options")) return Response.json({verified: {}, total: 1});
    if (input.endsWith("/import-status")) return Response.json({state: "idle", can_import: true});
    if (input.endsWith("/groups/1/access")) return Response.json({available: true, status: "available"});
    if (input.includes("channel-options")) {
      const modern = new URL(input).searchParams.get("source_id") === "primary";
      return Response.json({
        supported: true, manageable: true, revision: "r1", gateway_prompt_compaction: modern,
        keys: [{key_id: "key2", position: 2, prefix: "masked-two"}], channels: [],
      });
    }
    return Response.json({data: [], unavailable_keys: [], unavailable_sources: []});
  }));
  const model = "gemini-4-neon";
  const checkedTarget = {...target, active: true,
    models: [{model, state: "done", message: "", result: {model, availability: {status: "success", protocol: "responses"}}}],
  } as SubTarget;
  const submitAdd = vi.fn<NonNullable<ComponentProps<typeof Sub2apiImport>["submitAdd"]>>(() => true);
  const user = userEvent.setup();
  const initial = mount(checkedTarget, undefined, {submitAdd});
  await user.click(await screen.findByRole("button", {name: /新增接入/}));
  await user.selectOptions(screen.getByLabelText("添加到 uni-api 来源"), "do");
  await user.selectOptions(screen.getByLabelText("添加到 API key"), "key2");
  await waitFor(() => expect(screen.getByRole("button", {name: "添加到渠道"})).toBeEnabled());
  if (mode !== "auto") await user.selectOptions(screen.getByRole("combobox", {name: "远程压缩策略"}), mode);
  await user.click(screen.getByRole("button", {name: "添加到渠道"}));
  expect(submitAdd).toHaveBeenCalledOnce();
  const [{body, draft}] = submitAdd.mock.calls[0];
  expect(JSON.parse(body)).toHaveProperty("compaction_enabled", false);
  expect(draft.compactionMode).toBe(mode);
  initial.unmount();

  mount(checkedTarget, undefined, {submitAdd, initialAdd: {...draft, error: "模拟网关配置冲突"}});
  expect(await screen.findByText("模拟网关配置冲突")).toBeVisible();
  expect(screen.getByRole("combobox", {name: "远程压缩策略"})).toHaveValue(mode);
  await user.selectOptions(screen.getByLabelText("添加到 uni-api 来源"), "primary");
  await user.selectOptions(screen.getByLabelText("添加到 API key"), "key2");
  await waitFor(() => expect(screen.getByRole("button", {name: "添加到渠道"})).toBeEnabled());
  await user.click(screen.getByRole("button", {name: "添加到渠道"}));
  expect(submitAdd).toHaveBeenCalledTimes(2);
  const retried = JSON.parse(submitAdd.mock.calls[1][0].body);
  if (mode === "auto") expect(retried).not.toHaveProperty("compaction_enabled");
  else expect(retried).toHaveProperty("compaction_enabled", false);
});

it.each(["auto", "disabled", "ultrafast"] as const)("writes the Ultrafast/Fast routing rule independently of %s compression", async mode => {
  vi.stubGlobal("fetch", vi.fn(async (input: string) => {
    if (input.endsWith("/channel-tier-options")) return Response.json({site_supported: {fast: 1, ultrafast: 1}, total: 1});
    if (input.endsWith("/import-status")) return Response.json({state: "idle", can_import: true});
    if (input.endsWith("/groups/1/access")) return Response.json({available: true, status: "available"});
    if (input.includes("channel-options")) {
      const supported = new URL(input).searchParams.get("source_id") === "primary";
      return Response.json({
        supported: true, manageable: true, revision: "r1", gateway_prompt_compaction: true,
        ultrafast_only: true, ultrafast_only_supports_fast: supported, compaction_ultrafast_only: true,
        keys: [{key_id: "key2", position: 2, prefix: "masked-two"}], channels: [],
      });
    }
    return Response.json({data: [], unavailable_keys: [], unavailable_sources: []});
  }));
  const model = "gpt-6-sol";
  const checkedTarget = {...target, active: true,
    models: [{model, state: "done", message: "", result: {model, availability: {status: "success", protocol: "responses"}}}],
  } as SubTarget;
  const submitAdd = vi.fn<NonNullable<ComponentProps<typeof Sub2apiImport>["submitAdd"]>>(() => true);
  const user = userEvent.setup();
  const initial = mount(checkedTarget, undefined, {submitAdd});
  await user.click(await screen.findByRole("button", {name: /新增接入/}));
  const source = screen.getByLabelText("添加到 uni-api 来源");
  await user.selectOptions(source, "primary");
  await user.selectOptions(screen.getByLabelText("添加到 API key"), "key2");
  const add = screen.getByRole("button", {name: "添加到渠道"});
  const scope = screen.getByRole("checkbox", {name: "仅对 Ultrafast/Fast 请求开启"});
  const compression = screen.getByRole("combobox", {name: "远程压缩策略"});
  await waitFor(() => expect(add).toBeEnabled());
  expect(scope).not.toBeChecked();
  if (mode !== "auto") await user.selectOptions(compression, mode);
  await user.click(scope);
  expect(compression).toHaveValue(mode);
  const ultra = screen.getByRole("checkbox", {name: "开启 Ultrafast"});
  const fast = screen.getByRole("checkbox", {name: "开启 Fast"});
  await user.click(ultra);
  expect(add).toBeEnabled();
  await user.click(fast);
  expect(add).toBeDisabled();
  expect(screen.getByText("请至少开启一个已验证的 Ultrafast 或 Fast 档位。")).toBeVisible();
  await user.click(fast);
  if (mode === "ultrafast") {
    await user.click(ultra);
    await user.click(fast);
  }
  await user.click(add);
  expect(submitAdd).toHaveBeenCalledOnce();
  const [{body, draft, path}] = submitAdd.mock.calls[0];
  expect(path).toBe("/v1/sub2api/channels/accelerated-only");
  const write = JSON.parse(body);
  expect(write).toMatchObject({
    ultrafast_only: true, service_tier_site_choices: {fast: mode !== "ultrafast", ultrafast: mode === "ultrafast"},
  });
  if (mode === "auto") expect(write).not.toHaveProperty("compaction_enabled");
  else expect(write.compaction_enabled).toBe(mode === "ultrafast");
  if (mode === "ultrafast") expect(write.compaction_ultrafast_only).toBe(true);
  else expect(write).not.toHaveProperty("compaction_ultrafast_only");
  if (mode !== "auto") return;
  initial.unmount();

  mount(checkedTarget, undefined, {submitAdd, initialAdd: {...draft, error: "模拟配置冲突"}});
  const restored = await screen.findByRole("checkbox", {name: "仅对 Ultrafast/Fast 请求开启"});
  expect(restored).toBeChecked();
  await user.selectOptions(screen.getByLabelText("添加到 uni-api 来源"), "do");
  await user.selectOptions(screen.getByLabelText("添加到 API key"), "key2");
  await waitFor(() => expect(screen.getByText("此来源的 Ultrafast/Fast 请求规则暂不可用。")).toBeVisible());
  expect(screen.getByRole("button", {name: "添加到渠道"})).toBeDisabled();
  expect(restored).toBeChecked();
  await user.click(restored);
  expect(restored).toBeDisabled();
  await waitFor(() => expect(screen.getByRole("button", {name: "添加到渠道"})).toBeEnabled());
});

it("keeps addition blocked when account state cannot be read and permits an explicit retry", async () => {
  let failed = true;
  vi.stubGlobal("fetch", vi.fn(async (input: string) => {
    if (input.endsWith("/import-status")) return failed
      ? new Response("暂时无法读取账号状态，请稍后重试", { status: 503 })
      : Response.json({ state: "idle", job_kind: "", can_import: true });
    if (input.includes("channel-options")) return Response.json({
      revision: "r1", supported: true, manageable: true,
      keys: [{ key_id: "key2", position: 2, prefix: "masked-two" }], channels: [],
    });
    return Response.json({ data: [], unavailable_keys: [], unavailable_sources: [] });
  }));
  const models = [{ model: "gpt-6-sol", state: "done", message: "", result: { model: "gpt-6-sol", availability: { status: "success", protocol: "responses" } } }];
  mount({ ...target, models } as SubTarget);
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: /新增接入/ }));
  await user.selectOptions(screen.getByLabelText("添加到 uni-api 来源"), "primary");
  await user.selectOptions(screen.getByLabelText("添加到 API key"), "key2");
  expect(screen.getByRole("button", { name: "添加到渠道" })).toBeDisabled();
  failed = false;
  await user.click(await screen.findByRole("button", { name: "重新读取账号状态" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "添加到渠道" })).toBeEnabled());
});

it("uses the existing account summary when the new status endpoint has not rolled out yet", async () => {
  const reads: { path: string; view?: string }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    reads.push({ path: input, view: (init?.headers as Record<string, string>)?.["X-Console-View"] });
    if (input.endsWith("/import-status")) return new Response("404 page not found", { status: 404 });
    if (input.endsWith("/accounts")) return Response.json({
      format: "summary-v1", version: "v1", base_version: "", removed: [], order: ["account"],
      data: [{ id: "account", value: { position: 0, account: { ...account, state: "running", job_kind: "sync" } } }],
    });
    return Response.json({ data: [], unavailable_keys: [], unavailable_sources: [] });
  }));
  mount();
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: /新增接入/ }));
  await screen.findByText(/账号任务进行中，完成后可添加渠道/);
  expect(screen.getByRole("button", { name: "添加到渠道" })).toBeDisabled();
  expect(reads.filter(read => read.path.endsWith("/accounts"))).toEqual([
    { path: expect.any(String), view: "accounts" },
  ]);
  expect(screen.queryByText(/暂时无法核对账号任务状态/)).not.toBeInTheDocument();
});
