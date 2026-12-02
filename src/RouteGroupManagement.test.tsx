import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { RouteGroupManagement } from "./RouteGroupManagement";
import { useConsoleSources } from "./consoleSources";
import type { RouteGroups } from "./RouteGroupSettings";

const sources = [{id:"east",name:"华东"}, {id:"west",name:"华西"}];
const forSource = (channel:string): RouteGroups => ({
  revision:"r1", writable:true, providers:{[channel]:["model-a"]}, keys:[],
  groups:[
    {id:"g",name:"model-adefault",model:"model-a",channels:[channel],disabled:[]},
    {id:"other",name:"测试组",model:"model-b",channels:[],disabled:[]},
  ],
});
afterEach(() => vi.unstubAllGlobals());

function mount(read:(source:string)=>Promise<Response> | Response, sourceID = "") {
  const request = vi.fn((url:string) => {
    if (url.endsWith("/v1/sources")) return Promise.resolve(Response.json({data:sources}));
    return Promise.resolve(read(url.split("/").at(-2) || ""));
  });
  vi.stubGlobal("fetch",request);
  const client = new QueryClient();
  function TestPage() {
    const catalog = useConsoleSources("test");
    const [selected, setSelected] = useState(sourceID);
    return <RouteGroupManagement catalog={catalog} sourceID={selected} onSource={setSelected} onSettings={vi.fn()} />;
  }
  render(<QueryClientProvider client={client}><TestPage /></QueryClientProvider>);
  return request;
}

it("filters the active source by model and never shows the previous source's same-named group while loading", async () => {
  let finishWest!: (value: Response) => void;
  const west = new Promise<Response>(resolve => {finishWest = resolve;});
  const fetch = mount(source => source === "east" ? Response.json(forSource("华东渠道")) : west);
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
  expect(fetch.mock.calls.map(([url]) => url)).toEqual([
    expect.stringContaining("/v1/sources"),expect.stringContaining("/east/route-groups"),expect.stringContaining("/west/route-groups"),
  ]);
});

it("does not fall back to a different source when a linked source is missing", async () => {
  const request = mount(() => Response.json(forSource("华东渠道")), "missing");
  expect(await screen.findByText(/此来源不在当前账号/)).toBeVisible();
  expect(screen.getByRole("combobox",{name:"来源"})).toHaveValue("");
  expect(request).toHaveBeenCalledTimes(1);
  fireEvent.change(screen.getByRole("combobox",{name:"来源"}),{target:{value:"east"}});
  expect(await screen.findByRole("button",{name:"model-adefault"})).toBeVisible();
});

it("keeps a source-scoped read failure separate and does not allow editing it", async () => {
  mount(source => source === "east" ? Response.json(forSource("华东渠道")) : Response.json({message:"华西来源离线"},{status:502}), "west");
  fireEvent.click(await screen.findByRole("button",{name:"配置读取失败 · 查看详情"}));
  expect(within(screen.getByRole("dialog",{name:"配置读取失败"})).getByRole("alert")).toHaveTextContent("华西来源离线");
  expect(document.querySelector(".routing-page-directory button.primary")).toBeDisabled();
  expect(document.querySelector(".routing-page-directory .routing-row")).toBeNull();
});
