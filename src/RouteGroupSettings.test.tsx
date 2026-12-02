import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { RouteGroupSettings, type RouteGroups } from "./RouteGroupSettings";

const base: RouteGroups = {revision:"r1", writable:true, keys:[{id:"k",name:"旧服务",prefix:"••••",enabled:true,protected:false,models:{m:"g"}}],
  groups:[{id:"g",name:"mdefault",model:"m",channels:["second","first"],disabled:[],legacy_key_id:"k"}],providers:{first:["m"],second:["m"]}};

afterEach(() => vi.unstubAllGlobals());

function setup(reply:(body:Record<string,unknown>)=>Response) {
  const mutations:Record<string,unknown>[] = [];
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  vi.stubGlobal("fetch",vi.fn(async (_url:string, init:RequestInit) => {
    if (init.method !== "POST") return Response.json(base);
    const body = JSON.parse(String(init.body));
    mutations.push(body);
    const result = reply(body);
    return result.ok ? Response.json({...await result.json(),last_operation:body.operation_id}) : result;
  }));
  render(<QueryClientProvider client={client}><RouteGroupSettings source="one" sourceName="来源" close={() => {}} /></QueryClientProvider>);
  return {mutations,client};
}

async function create() {
  await screen.findByRole("button",{name:"m → mdefault"});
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
  expect(document.querySelector(".routing-results")).toHaveTextContent("mdefault");
  expect(within(dialog).queryByRole("button",{name:"核对原操作"})).toBeNull();
  expect(mutations).toHaveLength(1);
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
