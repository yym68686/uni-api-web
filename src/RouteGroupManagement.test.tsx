import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { RouteGroupManagement } from "./RouteGroupManagement";
import { useConsoleSources } from "./consoleSources";
import type { RouteGroups } from "./RouteGroupSettings";

const sources = [{id:"east",name:"华东"}, {id:"west",name:"华西"}];
const forSource = (channel:string): RouteGroups => ({
  revision:"r1", writable:true, providers:{[channel]:["model-a"]}, keys:[
    {id:"routine",name:"业务 Key",prefix:"demo…a",enabled:true,protected:true,models:{"model-a":"g"}},
    {id:"trial",name:"测试 Key",prefix:"demo…b",enabled:false,protected:false,models:{"model-a":"g","model-b":"other"}},
  ],
  groups:[
    {id:"g",name:"model-adefault",model:"model-a",channels:[channel],disabled:[]},
    {id:"other",name:"测试组",model:"model-b",channels:[],disabled:[]},
  ],
});
afterEach(() => vi.unstubAllGlobals());

function mount(read:(source:string, init?:RequestInit)=>Promise<Response> | Response, sourceID = "", mode: "groups" | "keys" = "groups", initialKey = "") {
  const request = vi.fn((url:string, init?:RequestInit) => {
    if (url.endsWith("/v1/sources")) return Promise.resolve(Response.json({data:sources}));
    return Promise.resolve(read(url.split("/").at(-2) || "", init));
  });
  vi.stubGlobal("fetch",request);
  const client = new QueryClient();
  const jump = vi.fn();
  function TestPage() {
    const catalog = useConsoleSources("test");
    const [selected, setSelected] = useState(sourceID);
    const [filterKey,setFilterKey] = useState(initialKey);
    return <RouteGroupManagement catalog={catalog} sourceID={selected} mode={mode} filterKey={filterKey} onFilterKey={setFilterKey}
      onSource={source => {setSelected(source);setFilterKey("");}} onSettings={vi.fn()} onManageOther={jump} />;
  }
  render(<QueryClientProvider client={client}><TestPage /></QueryClientProvider>);
  return {request,jump};
}

it("filters the active source by model and never shows the previous source's same-named group while loading", async () => {
  let finishWest!: (value: Response) => void;
  const west = new Promise<Response>(resolve => {finishWest = resolve;});
  const {request} = mount(source => source === "east" ? Response.json(forSource("华东渠道")) : west);
  expect(await screen.findByRole("button",{name:"model-a"})).toHaveAttribute("title","model-a");
  fireEvent.change(screen.getByRole("combobox",{name:"按对外模型筛选"}),{target:{value:"model-a"}});
  expect(screen.queryByRole("button",{name:"测试组"})).toBeNull();
  fireEvent.change(screen.getByRole("combobox",{name:"来源"}),{target:{value:"west"}});
  expect(screen.queryByRole("button",{name:"model-a"})).toBeNull();
  expect(screen.getByRole("button",{name:"创建分组"})).toBeDisabled();
  finishWest(Response.json(forSource("华西渠道")));
  fireEvent.click(await screen.findByRole("button",{name:"model-a"}));
  const details = screen.getByRole("dialog",{name:"路由分组详情"});
  expect(within(details).getByText("华西渠道")).toBeVisible();
  expect(within(details).queryByText("华东渠道")).toBeNull();
  expect(request.mock.calls.map(([url]) => url)).toEqual([
    expect.stringContaining("/v1/sources"),expect.stringContaining("/east/route-groups"),expect.stringContaining("/west/route-groups"),
  ]);
});

it("does not fall back to a different source when a linked source is missing", async () => {
  const {request} = mount(() => Response.json(forSource("华东渠道")), "missing");
  expect(await screen.findByText(/此来源不在当前账号/)).toBeVisible();
  expect(screen.getByRole("combobox",{name:"来源"})).toHaveValue("");
  expect(request).toHaveBeenCalledTimes(1);
  fireEvent.change(screen.getByRole("combobox",{name:"来源"}),{target:{value:"east"}});
  expect(await screen.findByRole("button",{name:"model-a"})).toBeVisible();
});

it("intersects source, model and Key filters, keeping disabled Keys and shared groups visible", async () => {
  mount(() => Response.json(forSource("渠道")), "east", "groups", "missing-key");
  expect(await screen.findByText(/此 Key 不属于当前来源或已删除/)).toBeVisible();
  const key = screen.getByRole("combobox",{name:"按 API Key 筛选"});
  expect(within(key).getByRole("option",{name:/测试 Key.*已停用/})).toBeVisible();
  fireEvent.change(key,{target:{value:"routine"}});
  expect(screen.getByRole("button",{name:"model-a"})).toBeVisible();
  expect(screen.queryByRole("button",{name:"测试组"})).toBeNull();
  fireEvent.change(key,{target:{value:"trial"}});
  expect(screen.getByRole("button",{name:"model-a"})).toBeVisible();
  expect(screen.getByRole("button",{name:"测试组"})).toBeVisible();
  fireEvent.change(screen.getByRole("combobox",{name:"按对外模型筛选"}),{target:{value:"model-b"}});
  expect(screen.queryByRole("button",{name:"model-a"})).toBeNull();
});

it("puts all filters outside the table and sends a metadata-only rename for an inherited group", async () => {
  let routing = forSource("渠道");
  routing.groups[0].legacy_key_id = "routine";
  const {request} = mount((_source, init) => {
    if (init?.method === "POST") {
      const body = JSON.parse(String(init.body));
      routing = {...routing,revision:"r2",last_operation:body.operation_id,groups:routing.groups.map(group =>
        group.id === body.id ? {...group,name:body.name} : group)};
    }
    return Response.json(routing);
  });
  const row = (await screen.findByRole("button",{name:"model-a"})).closest("tr")!;
  const toolbar = row.closest("section")!.querySelector(".routing-toolbar")!;
  expect(within(toolbar as HTMLElement).getAllByRole("combobox")).toHaveLength(3);
  expect(within(toolbar as HTMLElement).getByRole("searchbox")).toBeVisible();
  expect(screen.queryByRole("heading",{name:"分组管理"})).toBeNull();
  const actions = within(row.lastElementChild as HTMLElement);
  expect(actions.getByRole("button",{name:"设置"})).toBeDisabled();
  expect(actions.getAllByRole("button").map(button => button.getAttribute("aria-label") || button.textContent)).toEqual(["设置","重命名","删除"]);
  expect(actions.getByRole("button",{name:"删除"})).toBeDisabled();
  fireEvent.click(actions.getByRole("button",{name:"重命名"}));
  const dialog = within(screen.getByRole("dialog",{name:"重命名分组"}));
  expect(dialog.queryByRole("combobox")).toBeNull();
  expect(dialog.getByRole("textbox",{name:"分组名称"})).toHaveValue("model-a");
  expect(dialog.getByRole("button",{name:"确认保存"})).toBeDisabled();
  fireEvent.change(dialog.getByRole("textbox",{name:"分组名称"}),{target:{value:"新的默认组名称"}});
  fireEvent.click(dialog.getByRole("button",{name:"确认保存"}));
  expect(await screen.findByRole("button",{name:"新的默认组名称"})).toBeVisible();
  const write = request.mock.calls.find(([,init]) => init?.method === "POST");
  expect(JSON.parse(String(write?.[1]?.body))).toEqual({action:"rename_group",revision:"r1",operation_id:expect.any(String),id:"g",model:"model-a",name:"新的默认组名称"});
  expect(routing.keys[0].models).toEqual({"model-a":"g"});
  expect(routing.groups[0].channels).toEqual(["渠道"]);
});

it("opens the dedicated Key list for the selected source and sends its chosen Key to the group page", async () => {
  const {jump} = mount(source => Response.json({...forSource("渠道"),keys:[
    {id:source,name:`${source} · Key`,prefix:"demo",enabled:true,protected:false,models:{}},
  ]}), "west", "keys");
  expect(await screen.findByRole("rowheader",{name:/west · Key/})).toBeVisible();
  expect(screen.queryByRole("heading",{name:"API Key 管理"})).toBeNull();
  expect(screen.queryByRole("button",{name:"创建分组"})).toBeNull();
  fireEvent.click(screen.getByRole("button",{name:"west · Key 的操作"}));
  fireEvent.click(screen.getByRole("menuitem",{name:"编辑"}));
  const edit = within(screen.getByRole("dialog",{name:"编辑 API Key"}));
  fireEvent.click(edit.getByRole("button",{name:"查看此 Key 的分组"}));
  expect(jump).toHaveBeenCalledWith("west","west");
  fireEvent.click(edit.getByRole("button",{name:"完成"}));
  fireEvent.change(screen.getByRole("combobox",{name:"来源"}),{target:{value:"east"}});
  expect(await screen.findByRole("rowheader",{name:/east · Key/})).toBeVisible();
  expect(screen.queryByRole("rowheader",{name:/west · Key/})).toBeNull();
});

it("keeps a source-scoped read failure separate and does not allow editing it", async () => {
  mount(source => source === "east" ? Response.json(forSource("华东渠道")) : Response.json({message:"华西来源离线"},{status:502}), "west");
  fireEvent.click(await screen.findByRole("button",{name:"配置读取失败 · 查看详情"}));
  expect(within(screen.getByRole("dialog",{name:"配置读取失败"})).getByRole("alert")).toHaveTextContent("华西来源离线");
  expect(document.querySelector(".routing-page-directory button.primary")).toBeDisabled();
  expect(document.querySelector(".routing-page-directory .routing-row")).toBeNull();
});
