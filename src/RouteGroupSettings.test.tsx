import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { RouteGroupSettings, type RouteGroups } from "./RouteGroupSettings";

const base: RouteGroups = {revision:"r1", writable:true, keys:[{id:"k",name:"旧服务",prefix:"••••",enabled:true,protected:false,models:{m:"g"},disabled_models:[]}],
  groups:[{id:"g",name:"mdefault",model:"m",channels:["second","first"],disabled:[],legacy_key_id:"k"}],providers:{first:["m"],second:["m"]}};
const overview: RouteGroups = {...base,
  keys:[{...base.keys[0], protected:true}, {id:"new",name:"实验服务",prefix:"fixture…5678",enabled:false,protected:false,models:{other:"g-other"}}],
  groups:[...base.groups,{id:"g-other",name:"实验分组",model:"other",channels:["first"],disabled:["first"]},
    {id:"g-reserve",name:"备用分组",model:"m",channels:["first"],disabled:[]}],
};

afterEach(() => vi.unstubAllGlobals());

function setup(reply:(body:Record<string,unknown>)=>Response|Promise<Response>, view=base, props:Partial<Pick<Parameters<typeof RouteGroupSettings>[0],"channel"|"site">>={}, readKey?:(id:string|null)=>Response|Promise<Response>, page:"keys"|"groups"="keys") {
  const mutations:Record<string,unknown>[] = [];
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  vi.stubGlobal("fetch",vi.fn(async (_url:string, init:RequestInit) => {
    const url = new URL(_url);
    if (url.pathname.endsWith("/key-secret")) return readKey?.(url.searchParams.get("key_id")) ?? new Response(null,{status:404});
    if (init.method !== "POST") return Response.json(view);
    const body = JSON.parse(String(init.body));
    mutations.push(body);
    const result = await reply(body);
    return result.ok ? Response.json({...await result.json(),last_operation:body.operation_id}) : result;
  }));
  render(<QueryClientProvider client={client}>{props.channel || props.site
    ? <RouteGroupSettings source="one" sourceName="来源" close={() => {}} {...props} />
    : <RouteGroupSettings source="one" sourceName="来源" page={page} />}
  </QueryClientProvider>);
  return {mutations,client};
}

it("saves only the selected route group's access programs setting", async () => {
  const group = {...base.groups[0],require_access_programs:false};
  const next = {...base,revision:"r2",groups:[{...group,require_access_programs:true}]};
  const {mutations} = setup(() => Response.json(next),{...base,groups:[group]}, {}, undefined, "groups");
  fireEvent.click(await screen.findByRole("button",{name:"设置"}));
  const toggle = screen.getByRole("switch");
  expect(toggle).not.toBeChecked();
  expect(screen.getByRole("button",{name:"确认保存"})).toBeDisabled();
  fireEvent.click(toggle);
  fireEvent.click(screen.getByRole("button",{name:"确认保存"}));
  await screen.findByText("已保存并核对。");
  expect(mutations).toEqual([{
    action:"set_group_access_programs",revision:"r1",operation_id:expect.any(String),
    id:group.id,model:group.model,enabled:true,
  }]);
  fireEvent.click(screen.getByRole("button",{name:"设置"}));
  expect(screen.getByRole("switch")).toBeChecked();
});

const keyMenuButton = (name = "旧服务") => screen.findByRole("button",{name:`${name} 的操作`});

it("requires a key to enable verification and never caches the submitted secret", async () => {
  const group = {...base.groups[0],require_access_programs:false,token_verification:{enabled:false,key_configured:false}};
  const next = {...base,revision:"r2",groups:[{...group,token_verification:{enabled:true,key_configured:true}}]};
  const {mutations,client} = setup(() => Response.json(next),{...base,groups:[group]}, {}, undefined, "groups");
  fireEvent.click(await screen.findByRole("button",{name:"设置"}));
  fireEvent.click(screen.getByRole("switch",{name:"OpenAI 输入 Token 核验"}));
  expect(screen.getByRole("button",{name:"确认保存"})).toBeDisabled();
  const password = screen.getByLabelText("OpenAI API Key");
  expect(password).toHaveAttribute("type","password");
  fireEvent.change(password,{target:{value:"sk-fixture-verifier"}});
  fireEvent.click(screen.getByRole("button",{name:"确认保存"}));
  await screen.findByText("已保存并核对。");
  expect(mutations[0].token_verification).toEqual({enabled:true,api_key:"sk-fixture-verifier"});
  expect(JSON.stringify(client.getQueryData(["route-groups","one"]))).not.toContain("sk-fixture-verifier");
  fireEvent.click(screen.getByRole("button",{name:"设置"}));
  expect(screen.getByRole("switch",{name:"OpenAI 输入 Token 核验"})).toBeChecked();
  expect(screen.getByLabelText("OpenAI API Key")).toHaveValue("");
});

async function openKeyMenu(name?:string) {
  const trigger = await keyMenuButton(name);
  if (trigger.getAttribute("aria-expanded") !== "true") fireEvent.click(trigger);
  return within(screen.getByRole("menu"));
}

async function runKeyAction(action:string, name?:string) {
  fireEvent.click((await openKeyMenu(name)).getByRole("menuitem",{name:action}));
}

async function openKey(name = "旧服务") {
  await runKeyAction("编辑",name);
  return within(screen.getByRole("dialog",{name:"编辑 API Key"}));
}

async function create() {
  await keyMenuButton();
  fireEvent.click(await screen.findByRole("button",{name:"创建 Key"}));
  const dialog = screen.getByRole("dialog",{name:"创建调用 API Key"});
  fireEvent.change(within(dialog).getByRole("textbox",{name:"Key 名称"}),{target:{value:"new key"}});
  fireEvent.click(within(dialog).getByRole("button",{name:"确认保存"}));
}

it("shows a new credential once without putting it in the query cache", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator",Object.assign(Object.create(navigator),{clipboard:{writeText}}));
  const {client,mutations} = setup(() => Response.json({...base,revision:"r2",created:{id:"new",secret:"fixture-one-time"}}));
  await create();
  const dialog = await screen.findByRole("dialog",{name:"新的调用 API Key"});
  expect(within(dialog).getByRole("textbox",{name:"API Key"})).toHaveValue("fixture-one-time");
  expect(JSON.stringify(client.getQueryData(["route-groups","one"]))).not.toContain("fixture-one-time");
  fireEvent.click(within(dialog).getByRole("button",{name:"复制"}));
  expect(await within(dialog).findByText("已复制到剪贴板。")).toBeVisible();
  expect(writeText).toHaveBeenCalledWith("fixture-one-time");
  fireEvent.click(within(dialog).getByRole("button",{name:"完成"}));
  expect(screen.queryByDisplayValue("fixture-one-time")).toBeNull();
  expect(mutations).toHaveLength(1);
});

it("distinguishes imported and inherited groups by their current source Key names", async () => {
  const imported = {id:"owned",name:"mdefault",model:"m",channels:["first"],disabled:[]};
  const view:RouteGroups = {...overview,groups:[base.groups[0],{...imported,source_key_id:"new"}],keys:[
    {...overview.keys[0],name:"生产服务"}, {...overview.keys[1],models:{m:"owned"}},
    {id:"other",name:"第三个 Key",prefix:"••••",enabled:true,protected:false,models:{m:"owned"},disabled_models:[],imported_models:{m:imported}},
  ]};
  const {client} = setup(() => Response.json(view),view);
  const editor = await openKey("第三个 Key");
  const select = editor.getByRole("combobox",{name:"m 的路由分组"});
  expect(within(select).getAllByRole("option")).toHaveLength(2);
  expect(within(select).getByRole("option",{name:"m · 来源 Key：生产服务"})).toHaveValue("g");
  expect(select).toHaveAttribute("title","m · 来源 Key：实验服务 · 已接入渠道");
  client.setQueryData(["route-groups","one"],{...view,keys:view.keys.map(key => key.id === "new" ? {...key,name:"更名后的服务"} : key)});
  expect(await within(select).findByRole("option",{name:"m · 来源 Key：更名后的服务 · 已接入渠道"})).toHaveValue("owned");
});

it("uses one keyboard-accessible menu per row and leaves read-only actions available", async () => {
  setup(() => Response.json(overview),{...overview,writable:false});
  const trigger = await keyMenuButton("实验服务");
  expect(within(trigger.closest("tr")!).getAllByRole("button")).toEqual([trigger]);
  expect(screen.queryByRole("menu")).toBeNull();
  fireEvent.keyDown(trigger,{key:"ArrowDown"});
  const menu = within(screen.getByRole("menu",{name:"实验服务"}));
  const edit = menu.getByRole("menuitem",{name:"编辑"});
  const copy = menu.getByRole("menuitem",{name:"复制"});
  expect(edit).toHaveFocus();
  expect(copy).toBeEnabled();
  for (const name of ["重命名","恢复启用","删除 Key"]) expect(menu.getByRole("menuitem",{name})).toBeDisabled();
  fireEvent.keyDown(edit,{key:"ArrowDown"});
  expect(copy).toHaveFocus();
  fireEvent.keyDown(copy,{key:"Escape"});
  expect(trigger).toHaveFocus();
  expect(screen.queryByRole("menu")).toBeNull();
  await openKey("实验服务");
  fireEvent.click(screen.getByRole("button",{name:"完成"}));
  await waitFor(() => expect(trigger).toHaveFocus());
});

it("copies just the requested row, without sharing its secret with the list or query cache", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator",Object.assign(Object.create(navigator),{clipboard:{writeText}}));
  let respond!: (response:Response)=>void;
  const readKey = vi.fn(() => new Promise<Response>(done => {respond = done;}));
  const {client,mutations} = setup(() => Response.json(overview),overview,{},readKey);
  const button = await keyMenuButton("实验服务");
  expect(readKey).not.toHaveBeenCalled();
  expect(await keyMenuButton()).toBeEnabled();
  await runKeyAction("复制","实验服务");
  expect(button).toHaveAttribute("aria-expanded","false");
  const menu = await openKeyMenu("实验服务");
  expect(menu.getByRole("menuitem",{name:"正在复制…"})).toBeDisabled();
  expect(menu.getByRole("menuitem",{name:"编辑"})).toBeEnabled();
  expect(readKey.mock.calls).toEqual([["new"]]);
  respond(Response.json({secret:"fixture-private"}));
  expect(await screen.findByText("已复制 API Key")).toBeVisible();
  expect(menu.getByRole("menuitem",{name:"复制"})).toBeEnabled();
  expect(writeText).toHaveBeenCalledWith("fixture-private");
  expect(document.body).not.toHaveTextContent("fixture-private");
  expect(JSON.stringify(client.getQueryData(["route-groups","one"]))).not.toContain("fixture-private");
  expect(mutations).toHaveLength(0);
});

it("offers manual copying when clipboard access fails and clears the revealed key on close", async () => {
  vi.stubGlobal("navigator",Object.assign(Object.create(navigator),{clipboard:{writeText:vi.fn().mockRejectedValue(new Error("denied"))}}));
  setup(() => Response.json(base),base,{},() => Response.json({secret:"fixture-private"}));
  const button = await keyMenuButton();
  await runKeyAction("复制");
  const dialog = within(await screen.findByRole("dialog",{name:"复制 API Key"}));
  const input = dialog.getByRole<HTMLInputElement>("textbox",{name:"API Key"});
  expect(input).toHaveValue("fixture-private");
  expect([input.selectionStart,input.selectionEnd]).toEqual([0,input.value.length]);
  fireEvent.click(dialog.getByRole("button",{name:"完成"}));
  expect(screen.queryByDisplayValue("fixture-private")).toBeNull();
  await waitFor(() => expect(button).toHaveFocus());
});

it("shows a separate retryable error dialog if the credential cannot be read", async () => {
  const message = "读取失败".repeat(200);
  const readKey = vi.fn(() => new Response(message,{status:502}));
  setup(() => Response.json(base),base,{},readKey);
  const button = await keyMenuButton();
  await runKeyAction("复制");
  const dialog = within(await screen.findByRole("dialog",{name:"复制 API Key 失败"}));
  expect(dialog.getByRole("alert")).toHaveTextContent(message);
  expect(document.querySelector(".routing-table")).not.toHaveTextContent(message);
  fireEvent.click(dialog.getByRole("button",{name:"关闭详情"}));
  await waitFor(() => expect(button).toHaveFocus());
  await runKeyAction("复制");
  expect(await screen.findByRole("dialog",{name:"复制 API Key 失败"})).toBeVisible();
  expect(readKey).toHaveBeenCalledTimes(2);
});

it("selects the one-time Key for manual copying when clipboard permission fails", async () => {
  vi.stubGlobal("navigator",Object.assign(Object.create(navigator),{clipboard:{writeText:vi.fn().mockRejectedValue(new Error("permission denied"))}}));
  setup(() => Response.json({...base,revision:"r2",created:{id:"new",secret:"fixture-one-time"}}));
  await create();
  const receipt = within(await screen.findByRole("dialog",{name:"新的调用 API Key"}));
  fireEvent.click(receipt.getByRole("button",{name:"复制"}));
  expect(await receipt.findByRole("alert")).toHaveTextContent("手动复制");
  const input = receipt.getByRole<HTMLInputElement>("textbox",{name:"API Key"});
  expect(input).toHaveFocus();
  expect([input.selectionStart,input.selectionEnd]).toEqual([0,input.value.length]);
});

it("keeps a long definite rejection in its dialog and leaves the original routes unchanged", async () => {
  const message = "diagnostic-without-breaks".repeat(120);
  const {mutations} = setup(() => Response.json({message},{status:400}));
  await create();
  const dialog = screen.getByRole("dialog",{name:"创建调用 API Key"});
  expect(await within(dialog).findByRole("alert")).toHaveTextContent(message);
  expect(document.querySelector(".routing-results")).toHaveTextContent("1 个模型");
  expect(within(dialog).queryByRole("button",{name:"核对原操作"})).toBeNull();
  expect(mutations).toHaveLength(1);
});

it("keeps other keys' authorizations out of the detail table and shows the default model name and channel order", async () => {
  setup(() => Response.json(base),overview);
  await keyMenuButton();
  expect(screen.getByRole("table",{name:"调用 Key 列表"})).toBeVisible();
  expect(screen.queryByRole("table",{name:"模型授权"})).toBeNull();
  expect(screen.getByText("受保护")).toBeVisible();
  expect((await openKeyMenu()).queryByRole("menuitem",{name:"删除 Key"})).toBeNull();
  const key = await openKey();
  const inspect = key.getByRole("button",{name:"查看分组 m"});
  expect(key.getByRole("combobox",{name:"m 的路由分组"})).toHaveValue("g");
  expect(screen.queryByRole("rowheader",{name:"other"})).toBeNull();
  fireEvent.click(inspect);
  const details = screen.getByRole("dialog",{name:"路由分组详情"});
  expect(within(details).getByRole("heading",{name:"m"})).toBeVisible();
  const order = details.querySelector("ol")!;
  expect(within(order).getAllByRole("listitem").map(row=>row.textContent)).toEqual(["1second","2first"]);
  fireEvent.click(within(details).getByRole("button",{name:"完成"}));
  fireEvent.click(key.getByRole("button",{name:"完成"}));
  expect((await openKeyMenu("实验服务")).getByRole("menuitem",{name:"恢复启用"})).toBeEnabled();
  await openKey("实验服务");
  expect(screen.getByRole("rowheader",{name:"other"})).toBeVisible();
  expect(screen.queryByRole("rowheader",{name:"m"})).toBeNull();
  fireEvent.change(screen.getByRole("searchbox",{name:"搜索模型或分组"}),{target:{value:"无匹配"}});
  expect(screen.getByText("没有匹配的模型或分组。")).toBeVisible();
});

it("changes only the selected model without editing the group's channels", async () => {
  const next = {...overview,revision:"r2",keys:[{...overview.keys[0],models:{m:"g-reserve"}},overview.keys[1]]};
  const {mutations} = setup(() => Response.json(next),overview);
  const key = await openKey();
  const target = key.getByRole("combobox",{name:"m 的路由分组"});
  expect(within(target).queryByRole("option",{name:"实验分组"})).toBeNull();
  fireEvent.change(target,{target:{value:"g-reserve"}});
  await key.findByText("已保存并核对。");
  expect(target).toHaveValue("g-reserve");
  expect(screen.getAllByRole("dialog")).toHaveLength(1);
  expect(mutations).toEqual([expect.objectContaining({action:"assign",id:"k",model:"m",group:"g-reserve"})]);
});

it("toggles model exposure without removing its group or touching any other Key", async () => {
  let view = overview;
  const {mutations,client} = setup(body => {
    view = {...view,revision:`r${mutations.length + 1}`,keys:[
      {...view.keys[0],disabled_models:body.enabled ? [] : ["m"]},view.keys[1]]};
    return Response.json(view);
  },overview);
  const key = await openKey();
  const toggle = key.getByRole("checkbox",{name:"对外开放 m"});
  expect(toggle).toBeChecked();
  fireEvent.click(toggle);
  await key.findByText("已保存并核对。");
  expect(toggle).not.toBeChecked();
  expect(key.getByRole("combobox",{name:"m 的路由分组"})).toHaveValue("g");
  const keyList = within(screen.getByLabelText("调用 Key 列表"));
  expect(keyList.getByText("旧服务").closest("tr")).toHaveTextContent("0 个模型");
  expect(keyList.getByText("实验服务").closest("tr")).toHaveTextContent("1 个模型");
  fireEvent.click(toggle);
  await key.findByText("已保存并核对。");
  expect(toggle).toBeChecked();
  expect(client.getQueryData(["route-groups","one"])).toMatchObject({keys:overview.keys,groups:overview.groups});
  expect(mutations).toEqual([false,true].map(enabled=>expect.objectContaining({action:"model_status",id:"k",model:"m",enabled})));
});

it.each(["partial","unknown","mismatch"])("keeps the last confirmed model status for a %s receipt", async scenario => {
  const next = {...base,revision:"r2",keys:[{...base.keys[0],disabled_models:["m"]}]};
  const {mutations} = setup(body => {
    if (body.action === "reconcile") return Response.json(next);
    if (scenario === "unknown") return Response.json({message:"请求回执未收到",code:"routing_unconfirmed"},{status:503});
    if (scenario === "mismatch") return Response.json({...base,revision:"r2"});
    return Response.json({...next,persistence_pending:true});
  });
  const key = await openKey();
  const toggle = key.getByRole("checkbox",{name:"对外开放 m"});
  fireEvent.click(toggle);
  const reconcile = await key.findByRole("button",{name:"核对原操作"});
  expect(toggle).toBeChecked();
  expect(toggle).toBeDisabled();
  fireEvent.click(reconcile);
  await key.findByText("已保存并核对。");
  expect(toggle).not.toBeChecked();
  expect(mutations.map(body=>body.action)).toEqual(["model_status","reconcile"]);
  expect(mutations[1].operation_id).toBe(mutations[0].operation_id);
});

it("renames a protected Key without altering the credential or authorization", async () => {
  const next = {...overview,revision:"r2",keys:[{...overview.keys[0],name:"生产业务"},overview.keys[1]]};
  const {mutations,client} = setup(() => Response.json(next),overview);
  await runKeyAction("重命名");
  const dialog = within(screen.getByRole("dialog",{name:"重命名 API Key"}));
  const input = dialog.getByRole("textbox",{name:"Key 名称"});
  expect(input).toHaveValue("旧服务");
  fireEvent.change(input,{target:{value:"  生产业务  "}});
  fireEvent.click(dialog.getByRole("button",{name:"确认保存"}));
  const renamed = await screen.findByRole("row",{name:/生产业务/});
  expect(renamed).toHaveTextContent("受保护");
  expect((await openKeyMenu("生产业务")).queryByRole("menuitem",{name:"删除 Key"})).toBeNull();
  expect(mutations).toEqual([expect.objectContaining({action:"rename_key",id:"k",name:"生产业务",revision:"r1"})]);
  expect(client.getQueryData(["route-groups","one"])).toMatchObject(next);
});

it.each([true,false])("lists only this Key's imported models and preserves requested exposure (%s)", async enabled => {
  const imported = {id:"owned",name:"importdefault",model:"import",channels:["first"],disabled:[]};
  const alternative = {...imported,id:"alternate",name:"备用接入分组"};
  const view:RouteGroups = {...overview,groups:[...overview.groups,alternative],keys:[
    {...overview.keys[0],imported_models:{import:imported}},overview.keys[1],
  ]};
  const next:RouteGroups = {...view,revision:"r2",groups:[...view.groups,imported],keys:[
    {...view.keys[0],imported_models:{},models:{m:"g",import:enabled ? "owned" : "alternate"},disabled_models:enabled ? [] : ["import"]},view.keys[1],
  ]};
  const {mutations} = setup(() => Response.json(next),view);
  const key = await openKey();
  expect(key.queryByRole("button",{name:"授权模型"})).toBeNull();
  expect(key.queryByRole("rowheader",{name:"other"})).toBeNull();
  expect(key.getByRole("checkbox",{name:"对外开放 m"})).toBeChecked();
  const toggle = key.getByRole("checkbox",{name:"对外开放 import"});
  expect(toggle).not.toBeChecked();
  const group = key.getByRole("combobox",{name:"import 的路由分组"});
  expect(group).toHaveValue("owned");
  expect(mutations).toHaveLength(0);
  if (enabled) fireEvent.click(toggle);
  else fireEvent.change(group,{target:{value:"alternate"}});
  await key.findByText("已保存并核对。");
  expect((toggle as HTMLInputElement).checked).toBe(enabled);
  expect(mutations).toEqual([expect.objectContaining({action:"assign",id:"k",model:"import",group:enabled?"owned":"alternate",enabled})]);
});

it("queues different model writes, keeps other controls live, and finishes after closing the editor", async () => {
  const view = {...overview,keys:[{...overview.keys[0],models:{m:"g",other:"g-other"}},overview.keys[1]]};
  const first = {...view,revision:"r2",keys:[{...view.keys[0],disabled_models:["m"]},view.keys[1]]};
  const next = {...first,revision:"r3",keys:[{...first.keys[0],disabled_models:["m","other"]},first.keys[1]]};
  let resolve!: (reply:Response)=>void;
  const delayed = new Promise<Response>(done => {resolve=done;});
  const {mutations,client} = setup(body => body.model === "m" ? delayed : Response.json(next),view);
  const editor = await openKey();
  fireEvent.click(editor.getByRole("checkbox",{name:"对外开放 m"}));
  const other = editor.getByRole("checkbox",{name:"对外开放 other"});
  expect(other).toBeEnabled();
  expect(editor.getByRole("combobox",{name:"m 的路由分组"})).toBeEnabled();
  expect(editor.getByRole("searchbox",{name:"搜索模型或分组"})).toBeEnabled();
  expect(editor.getByRole("button",{name:"关闭"})).toBeEnabled();
  fireEvent.click(other);
  expect(mutations).toHaveLength(1);
  fireEvent.click(editor.getByRole("button",{name:"完成"}));
  resolve(Response.json(first));
  await waitFor(() => expect(client.getQueryData(["route-groups","one"])).toMatchObject(next));
  expect(mutations.map(body=>[body.model,body.revision])).toEqual([["m","r1"],["other","r2"]]);
  const reopened = await openKey();
  expect(reopened.getByRole("checkbox",{name:"对外开放 other"})).not.toBeChecked();
});

it("stops, restores and deletes an ordinary Key without overwriting its model grants or groups", async () => {
  let view = base;
  const {mutations} = setup(body => {
    view = {...view,revision:`r${mutations.length + 1}`,keys:body.action === "delete_key" ? []
      : [{...view.keys[0],enabled:body.enabled === true}]};
    return Response.json(view);
  });
  for (const [button,title] of [["停用","停用调用 Key"],["恢复启用","启用调用 Key"],["删除 Key","撤销并删除调用 Key"]]) {
    await runKeyAction(button);
    const dialog = within(screen.getByRole("dialog",{name:title}));
    fireEvent.click(dialog.getByRole("button",{name:"确认保存"}));
    await screen.findByText("已保存并核对。");
    if (button !== "删除 Key") expect(screen.getByRole("row",{name:/旧服务/})).toHaveTextContent("1 个模型");
  }
  expect(mutations).toEqual([
    expect.objectContaining({action:"key_status",id:"k",enabled:false}),
    expect.objectContaining({action:"key_status",id:"k",enabled:true}),
    expect.objectContaining({action:"delete_key",id:"k"}),
  ]);
  expect(view.groups).toBe(base.groups);
  expect(screen.getByText("还没有调用 Key")).toBeVisible();
});

it("preserves the channel attachment entry point without exposing Key lifecycle actions", async () => {
  const {mutations} = setup(() => Response.json(base),overview,{channel:{name:"candidate",models:["m"]}});
  expect(await screen.findByRole("dialog",{name:"渠道接入路由分组"})).toBeVisible();
  const row = (await screen.findByRole("button",{name:"m"})).closest("tr")!;
  expect(screen.queryByRole("button",{name:"实验分组"})).toBeNull();
  expect(screen.queryByRole("button",{name:"创建 Key"})).toBeNull();
  fireEvent.click(within(row).getByRole("button",{name:"加入分组"}));
  const edit = within(screen.getByRole("dialog",{name:"编辑路由分组"}));
  expect(edit.getByRole("list",{name:"分组渠道顺序"})).toHaveTextContent("candidate");
  expect(edit.getByRole("textbox",{name:"分组名称"})).toHaveValue("m");
  fireEvent.click(edit.getByRole("button",{name:"确认保存"}));
  await waitFor(() => expect(screen.queryByRole("dialog",{name:"编辑路由分组"})).toBeNull());
  expect(mutations).toEqual([expect.objectContaining({action:"save_group",id:"g",name:"mdefault",channels:["second","first","candidate"]})]);
});

it.each(["partial","unknown"])("reconciles a %s create without sending a second mutation", async scenario => {
  const {mutations} = setup(body => body.action === "reconcile" ? Response.json({...base,revision:"r2"}) : scenario === "partial"
    ? Response.json({...base,revision:"r2",persistence_pending:true,created:{id:"new",secret:"fixture-partial"}})
    : Response.json({message:"请求回执未收到",code:"routing_unconfirmed"},{status:503}));
  await create();
  fireEvent.click(await screen.findByRole("button",{name:"核对原操作"}));
  if (scenario === "partial") {
    expect(await screen.findByDisplayValue("fixture-partial")).toBeVisible();
  } else {
    expect(await screen.findByText(/创建响应未取回/)).toBeVisible();
  }
  expect(mutations.map(body=>body.action)).toEqual(["create_key","reconcile"]);
  expect(mutations[1].operation_id).toBe(mutations[0].operation_id);
});

it("searches other models, confirms a shared group and lists both names without opening a paused alias", async () => {
  const short = "claude-haiku-4-5", dated = short+"-20251001";
  const initial = {...base,cross_model_groups:true,
    keys:[{...base.keys[0],models:{[short]:"short",[dated]:"dated"},disabled_models:[short]}],
    groups:[{...base.groups[0],id:"short",name:short+"default",model:short},
      {...base.groups[0],id:"dated",name:dated+"default",model:dated}]};
  const next = {...initial,revision:"r2",keys:[{...initial.keys[0],models:{[short]:"dated",[dated]:"dated"}}]};
  const {mutations} = setup(()=>Response.json(next),initial);
  const editor = await openKey();
  const trigger = editor.getByRole("button",{name:short+" 的路由分组"});
  fireEvent.click(trigger);
  const dialog = within(await screen.findByRole("dialog",{name:"选择路由分组"}));
  fireEvent.change(dialog.getByRole("searchbox"),{target:{value:"20251001"}});
  expect(dialog.queryByText("同模型分组")).toBeNull();
  fireEvent.click(dialog.getByRole("button",{name:/20251001/}));
  expect(mutations).toHaveLength(0);
  expect(dialog.getByText(/固定当前渠道顺序/)).toBeVisible();
  fireEvent.click(dialog.getByRole("button",{name:"取消"}));
  expect(mutations).toHaveLength(0);
  fireEvent.click(trigger);
  fireEvent.click(screen.getByRole("button",{name:/20251001 · 来源/}));
  fireEvent.click(screen.getByRole("button",{name:"确认切换"}));
  await editor.findByText("已保存并核对。");
  expect(mutations).toEqual([expect.objectContaining({action:"assign",id:"k",model:short,group:"dated",group_model:dated})]);
  expect(mutations[0]).not.toHaveProperty("enabled");
  expect(trigger).toHaveTextContent(dated);
  expect(editor.getByRole("checkbox",{name:"对外开放 "+short})).not.toBeChecked();
  fireEvent.click(editor.getByRole("button",{name:"查看分组 "+dated}));
  const links = document.querySelector(".routing-linked-keys")!;
  expect(links).toHaveTextContent(short+" · 未开放");
  expect(links).toHaveTextContent(dated);
});

it.each(["long","partial","unknown","mismatch"])("keeps the original route until a cross-model %s response is resolved",async mode => {
  const initial = {...overview,cross_model_groups:true};
  const next = {...initial,revision:"r2",keys:[{...initial.keys[0],models:{m:"g-other"}},initial.keys[1]]};
  const {mutations} = setup(body => {
    if (body.action === "reconcile") return Response.json(next);
    if (mode==="long") return Response.json({message:"渠道不可用".repeat(500)},{status:400});
    if (mode==="partial") return Response.json({...next,persistence_pending:true});
    if (mode==="mismatch") return Response.json({...next,groups:base.groups});
    return Response.json({message:"回执未收到",code:"routing_unconfirmed"},{status:503});
  },initial);
  const editor = await openKey();
  const trigger=editor.getByRole("button",{name:"m 的路由分组"});
  fireEvent.click(trigger);
  fireEvent.click(screen.getByRole("button",{name:/实验分组 · other/}));
  fireEvent.click(screen.getByRole("button",{name:"确认切换"}));
  await editor.findByRole("alert");
  expect(trigger).toHaveValue("g");
  if(mode==="long") {
    expect(editor.queryByRole("button",{name:"核对原操作"})).toBeNull();
    return;
  }
  fireEvent.click(editor.getByRole("button",{name:"核对原操作"}));
  await editor.findByText("已保存并核对。");
  expect(trigger).toHaveValue("g-other");
  expect(mutations[1]).toMatchObject({action:"reconcile",operation_id:mutations[0].operation_id});
});
