import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { RouteGroupSettings, type RouteGroups } from "./RouteGroupSettings";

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
  render(<QueryClientProvider client={client}><RouteGroupSettings source="one" sourceName="来源" close={() => {}} {...props} /></QueryClientProvider>);
  return {mutations,client};
}

async function create() {
  await screen.findByRole("button",{name:"查看分组 mdefault（m）"});
  fireEvent.click(screen.getByRole("button",{name:"创建 Key"}));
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
  expect(document.querySelector(".routing-results")).toHaveTextContent("默认分组");
  expect(within(dialog).queryByRole("button",{name:"核对原操作"})).toBeNull();
  expect(mutations).toHaveLength(1);
});

it("keeps other keys' authorizations out of the detail table and exposes the default group's full name and channel order", async () => {
  setup(() => Response.json(base),overview);
  const inspect = await screen.findByRole("button",{name:"查看分组 mdefault（m）"});
  expect(inspect).toHaveTextContent("默认分组");
  expect(screen.getByText("受保护")).toBeVisible();
  expect(screen.queryByRole("button",{name:"撤销 Key"})).toBeNull();
  expect(screen.queryByRole("rowheader",{name:"other"})).toBeNull();
  fireEvent.click(inspect);
  const details = screen.getByRole("dialog",{name:"路由分组详情"});
  expect(within(details).getByRole("heading",{name:"mdefault"})).toBeVisible();
  const order = details.querySelector("ol")!;
  expect(within(order).getAllByRole("listitem").map(row=>row.textContent)).toEqual(["1second","2first"]);
  fireEvent.click(within(details).getByRole("button",{name:"完成"}));
  fireEvent.click(screen.getByRole("button",{name:/实验服务/}));
  expect(screen.getByRole("rowheader",{name:"other"})).toBeVisible();
  expect(screen.queryByRole("rowheader",{name:"m"})).toBeNull();
  expect(screen.getByRole("button",{name:"启用"})).toBeEnabled();
  fireEvent.change(screen.getByRole("searchbox",{name:"搜索模型或分组"}),{target:{value:"无匹配"}});
  expect(screen.getByText("没有匹配的模型或分组。")).toBeVisible();
});

it("changes only the selected model without editing the group's channels", async () => {
  const {mutations} = setup(() => Response.json({...overview,revision:"r2"}),overview);
  fireEvent.click(await screen.findByRole("button",{name:"更换 m 的分组"}));
  const edit = screen.getByRole("dialog",{name:"更换模型分组"});
  const save = within(edit).getByRole("button",{name:"确认保存"});
  expect(save).toBeDisabled();
  const target = within(edit).getByRole("combobox",{name:"分配到"});
  expect(within(target).queryByRole("option",{name:"实验分组"})).toBeNull();
  fireEvent.change(target,{target:{value:"g-reserve"}});
  fireEvent.click(save);
  await screen.findByText("已保存并核对。");
  expect(mutations).toEqual([expect.objectContaining({action:"assign",id:"k",model:"m",group:"g-reserve"})]);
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
