import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { RouteGroupSettings, type RouteGroups } from "./RouteGroupSettings";
import { SUB_MODELS } from "./sub2apiModels";

const base: RouteGroups = {revision:"r1", writable:true, keys:[{id:"k",name:"旧服务",prefix:"••••",enabled:true,protected:false,models:{m:"g"}}],
  groups:[{id:"g",name:"mdefault",model:"m",channels:["second","first"],disabled:[],legacy_key_id:"k"}],providers:{first:["m"],second:["m"]}};
const overview: RouteGroups = {...base,
  keys:[{...base.keys[0], protected:true}, {id:"new",name:"实验服务",prefix:"fixture…5678",enabled:false,protected:false,models:{other:"g-other"}}],
  groups:[...base.groups,{id:"g-other",name:"实验分组",model:"other",channels:["first"],disabled:["first"]},
    {id:"g-reserve",name:"备用分组",model:"m",channels:["first"],disabled:[]}],
};

afterEach(() => vi.unstubAllGlobals());

function setup(reply:(body:Record<string,unknown>)=>Response, view=base, props:Partial<Pick<Parameters<typeof RouteGroupSettings>[0],"channel"|"site">>={}) {
  const mutations:Record<string,unknown>[] = [];
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  vi.stubGlobal("fetch",vi.fn(async (_url:string, init:RequestInit) => {
    if (init.method !== "POST") return Response.json(view);
    const body = JSON.parse(String(init.body));
    mutations.push(body);
    const result = reply(body);
    return result.ok ? Response.json({...await result.json(),last_operation:body.operation_id}) : result;
  }));
  render(<QueryClientProvider client={client}>{props.channel || props.site
    ? <RouteGroupSettings source="one" sourceName="来源" close={() => {}} {...props} />
    : <RouteGroupSettings source="one" sourceName="来源" page="keys" />}
  </QueryClientProvider>);
  return {mutations,client};
}

async function openKey(name = "旧服务") {
  fireEvent.click(await screen.findByRole("button",{name:`编辑 ${name}`}));
  return within(screen.getByRole("dialog",{name:"编辑 API Key"}));
}

async function create() {
  await screen.findByRole("button",{name:"编辑 旧服务"});
  fireEvent.click(await screen.findByRole("button",{name:"创建 Key"}));
  const dialog = screen.getByRole("dialog",{name:"创建调用 API Key"});
  fireEvent.change(within(dialog).getByRole("textbox",{name:"Key 名称"}),{target:{value:"new key"}});
  fireEvent.click(within(dialog).getByRole("button",{name:"确认保存"}));
}

it("shows a new credential once without putting it in the query cache", async () => {
  const {client,mutations} = setup(() => Response.json({...base,revision:"r2",created:{id:"new",secret:"fixture-one-time"}}));
  await create();
  const dialog = await screen.findByRole("dialog",{name:"新的调用 API Key"});
  expect(within(dialog).getByRole("textbox",{name:"API Key"})).toHaveValue("fixture-one-time");
  expect(JSON.stringify(client.getQueryData(["route-groups","one"]))).not.toContain("fixture-one-time");
  fireEvent.click(within(dialog).getByRole("button",{name:"完成"}));
  expect(screen.queryByDisplayValue("fixture-one-time")).toBeNull();
  expect(mutations).toHaveLength(1);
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

it("keeps other keys' authorizations out of the detail table and exposes the default group's full name and channel order", async () => {
  setup(() => Response.json(base),overview);
  await screen.findByRole("button",{name:"编辑 旧服务"});
  expect(screen.getByRole("table",{name:"调用 Key 列表"})).toBeVisible();
  expect(screen.queryByRole("table",{name:"模型授权"})).toBeNull();
  expect(screen.getByText("受保护")).toBeVisible();
  expect(within(screen.getByRole("row",{name:/旧服务/})).queryByRole("button",{name:"删除 Key"})).toBeNull();
  const key = await openKey();
  const inspect = key.getByRole("button",{name:"查看分组 mdefault（m）"});
  expect(inspect).toHaveTextContent("mdefault");
  expect(screen.queryByRole("rowheader",{name:"other"})).toBeNull();
  fireEvent.click(inspect);
  const details = screen.getByRole("dialog",{name:"路由分组详情"});
  expect(within(details).getByRole("heading",{name:"mdefault"})).toBeVisible();
  const order = details.querySelector("ol")!;
  expect(within(order).getAllByRole("listitem").map(row=>row.textContent)).toEqual(["1second","2first"]);
  fireEvent.click(within(details).getByRole("button",{name:"完成"}));
  fireEvent.click(key.getByRole("button",{name:"完成"}));
  expect(screen.getByRole("button",{name:"恢复启用"})).toBeEnabled();
  await openKey("实验服务");
  expect(screen.getByRole("rowheader",{name:"other"})).toBeVisible();
  expect(screen.queryByRole("rowheader",{name:"m"})).toBeNull();
  fireEvent.change(screen.getByRole("searchbox",{name:"搜索模型或分组"}),{target:{value:"无匹配"}});
  expect(screen.getByText("没有匹配的模型或分组。")).toBeVisible();
});

it("changes only the selected model without editing the group's channels", async () => {
  const {mutations} = setup(() => Response.json({...overview,revision:"r2"}),overview);
  const key = await openKey();
  fireEvent.click(key.getByRole("button",{name:"更换 m 的分组"}));
  const edit = screen.getByRole("dialog",{name:"更换模型分组"});
  const save = within(edit).getByRole("button",{name:"确认保存"});
  expect(save).toBeDisabled();
  const target = within(edit).getByRole("combobox",{name:"分配到"});
  expect(within(target).queryByRole("option",{name:"实验分组"})).toBeNull();
  fireEvent.change(target,{target:{value:"g-reserve"}});
  fireEvent.click(save);
  await key.findByText("已保存并核对。");
  expect(mutations).toEqual([expect.objectContaining({action:"assign",id:"k",model:"m",group:"g-reserve"})]);
});

it("reuses the complete built-in model list and requires a same-model group to grant access", async () => {
  const [unrouted,routed] = SUB_MODELS;
  const view = {...overview,groups:[...overview.groups,{id:"ready",name:`${routed}default`,model:routed,channels:["first"],disabled:[]}]};
  const {mutations} = setup(() => Response.json({...view,revision:"r2"}),view);
  const key = await openKey();
  fireEvent.click(key.getByRole("button",{name:"授权模型"}));
  const dialog = within(screen.getByRole("dialog",{name:"授权模型"}));
  const models = dialog.getByRole("combobox",{name:"对外模型"});
  expect(within(models).getByRole("group",{name:"内置模型"}).textContent).toBe(SUB_MODELS.join(""));
  expect(within(models).getByRole("group",{name:"来源已有模型"})).toHaveTextContent("other");
  const group = dialog.getByRole("combobox",{name:"路由分组"});
  const save = dialog.getByRole("button",{name:"确认保存"});
  fireEvent.change(models,{target:{value:unrouted}});
  expect(group).toBeDisabled();
  expect(save).toBeDisabled();
  expect(dialog.getByText(/还没有这个模型的路由分组/)).toBeVisible();
  expect(mutations).toHaveLength(0);
  fireEvent.change(dialog.getByRole("searchbox"),{target:{value:routed}});
  fireEvent.change(models,{target:{value:routed}});
  expect(within(group).getAllByRole("option").map(node=>node.getAttribute("value"))).toEqual(["","ready"]);
  fireEvent.change(group,{target:{value:"ready"}});
  fireEvent.click(save);
  await key.findByText("已保存并核对。");
  expect(mutations).toEqual([expect.objectContaining({action:"assign",id:"k",model:routed,group:"ready"})]);
});

it("stops, restores and deletes an ordinary Key without overwriting its model grants or groups", async () => {
  let view = base;
  const {mutations} = setup(body => {
    view = {...view,revision:`r${mutations.length + 1}`,keys:body.action === "delete_key" ? []
      : [{...view.keys[0],enabled:body.enabled === true}]};
    return Response.json(view);
  });
  for (const [button,title] of [["停用","停用调用 Key"],["恢复启用","启用调用 Key"],["删除 Key","撤销并删除调用 Key"]]) {
    fireEvent.click(await screen.findByRole("button",{name:button}));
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
  setup(() => Response.json(base),overview,{channel:{name:"candidate",models:["m"]}});
  expect(await screen.findByRole("dialog",{name:"渠道接入路由分组"})).toBeVisible();
  expect(await screen.findByRole("button",{name:"mdefault"})).toBeVisible();
  expect(screen.queryByRole("button",{name:"实验分组"})).toBeNull();
  expect(screen.queryByRole("button",{name:"创建 Key"})).toBeNull();
  fireEvent.click(within(screen.getByRole("row",{name:/mdefault/})).getByRole("button",{name:"加入分组"}));
  expect(screen.getByRole("list",{name:"分组渠道顺序"})).toHaveTextContent("candidate");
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
