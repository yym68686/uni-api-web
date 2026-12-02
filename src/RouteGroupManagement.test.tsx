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

function mount(read:(source:string)=>Promise<Response> | Response, sourceID = "", mode: "groups" | "keys" = "groups", initialKey = "") {
  const request = vi.fn((url:string) => {
    if (url.endsWith("/v1/sources")) return Promise.resolve(Response.json({data:sources}));
    return Promise.resolve(read(url.split("/").at(-2) || ""));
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
  expect(await screen.findByRole("button",{name:"model-adefault"})).toBeVisible();
  fireEvent.change(screen.getByRole("combobox",{name:"按对外模型筛选"}),{target:{value:"model-a"}});
  expect(screen.queryByRole("button",{name:"测试组"})).toBeNull();
  fireEvent.change(screen.getByRole("combobox",{name:"来源"}),{target:{value:"west"}});
  expect(screen.queryByRole("button",{name:"model-adefault"})).toBeNull();
  expect(screen.getByRole("button",{name:"创建分组"})).toBeDisabled();
  finishWest(Response.json(forSource("华西渠道")));
  fireEvent.click(await screen.findByRole("button",{name:"model-adefault"}));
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
  expect(await screen.findByRole("button",{name:"model-adefault"})).toBeVisible();
});

it("intersects source, model and Key filters, keeping disabled Keys and shared groups visible", async () => {
  mount(() => Response.json(forSource("渠道")), "east", "groups", "missing-key");
  expect(await screen.findByText(/此 Key 不属于当前来源或已删除/)).toBeVisible();
  const key = screen.getByRole("combobox",{name:"按 API Key 筛选"});
  expect(within(key).getByRole("option",{name:/测试 Key.*已停用/})).toBeVisible();
  fireEvent.change(key,{target:{value:"routine"}});
  expect(screen.getByRole("button",{name:"model-adefault"})).toBeVisible();
  expect(screen.queryByRole("button",{name:"测试组"})).toBeNull();
  fireEvent.change(key,{target:{value:"trial"}});
  expect(screen.getByRole("button",{name:"model-adefault"})).toBeVisible();
  expect(screen.getByRole("button",{name:"测试组"})).toBeVisible();
  fireEvent.change(screen.getByRole("combobox",{name:"按对外模型筛选"}),{target:{value:"model-b"}});
  expect(screen.queryByRole("button",{name:"model-adefault"})).toBeNull();
});

it("opens the dedicated Key page for the selected source and sends its chosen Key to the group page", async () => {
  const {jump} = mount(source => Response.json({...forSource("渠道"),keys:[
    {id:source,name:`${source} · Key`,prefix:"demo",enabled:true,protected:false,models:{}},
  ]}), "west", "keys");
  expect(await screen.findByRole("heading",{name:"west · Key"})).toBeVisible();
  expect(screen.queryByRole("button",{name:"创建分组"})).toBeNull();
  fireEvent.click(screen.getByRole("button",{name:"查看此 Key 的分组"}));
  expect(jump).toHaveBeenCalledWith("west","west");
  fireEvent.change(screen.getByRole("combobox",{name:"来源"}),{target:{value:"east"}});
  expect(await screen.findByRole("heading",{name:"east · Key"})).toBeVisible();
  expect(screen.queryByRole("heading",{name:"west · Key"})).toBeNull();
});

it("keeps a source-scoped read failure separate and does not allow editing it", async () => {
  mount(source => source === "east" ? Response.json(forSource("华东渠道")) : Response.json({message:"华西来源离线"},{status:502}), "west");
  fireEvent.click(await screen.findByRole("button",{name:"配置读取失败 · 查看详情"}));
  expect(within(screen.getByRole("dialog",{name:"配置读取失败"})).getByRole("alert")).toHaveTextContent("华西来源离线");
  expect(document.querySelector(".routing-page-directory button.primary")).toBeDisabled();
  expect(document.querySelector(".routing-page-directory .routing-row")).toBeNull();
});
