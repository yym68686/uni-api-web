import {
  act,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as Tooltip from "@radix-ui/react-tooltip";
import { expect, it, vi } from "vitest";
import { Sub2apiImport } from "./Sub2apiImport";
import { ConfiguredChannelDialog } from "./ChannelRoutes";
import { useChannelImportKeys, useDefaultChannelChoice } from "./channelImportKeys";
import { ChannelImportKeyFeedback } from "./ChannelImportKeyFeedback";
import type { ManagedChannel } from "./channelManagement";
import type { SubAccount, SubTarget } from "./Sub2apiChecks";
import type { SubImportsQuery } from "./sub2apiImports";
import type { ConsoleSourcesQuery } from "./consoleSources";
import type { RoutingGroup } from "./routeGroupData";

const model = "gpt-6-sol";
const sources = [
  { id: "fugue", name: "Fugue" },
  { id: "do", name: "DigitalOcean" },
];
const keys = (source: string) =>
  [1, 2].map((n) => ({
    key_id: `${source}-key-${n}`,
    prefix: `${source}-masked-${n}`,
    position: n,
  }));
const result = {
  model,
  checked_at: 1,
  availability: { status: "success", protocol: "responses", text: "ok", duration_ms: 1, ttft_ms: 1 },
  quality: {
    status: "not_applicable",
    text: "",
    duration_ms: 0,
    ttft_ms: null,
  },
  verdict: "not_applicable",
};
const members = sources.map((s) => ({
  source_id: s.id,
  source_name: s.name,
  provider: "native",
  name: "native",
  models: [model],
  kind: "configured",
})) as ManagedChannel[];

it.each(["site", "native"])(
  "%s selector switches synchronously using cached keys while slow routes and key refresh stay pending",
  async (kind) => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    for (const s of sources)
      client.setQueryData(
        ["channel-import-keys", s.id],
        { keys: keys(s.id) },
        { updatedAt: Date.now() - 60_000 },
      );
    const pending: {
      source: string;
      key: string;
      resolve: (response: Response) => void;
    }[] = [];
    const writes: unknown[] = [];
    const keyReads: ((response: Response | PromiseLike<Response>) => void)[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: string, init?: RequestInit) => {
      if (input.endsWith("/import-status")) return Response.json({ state: "idle", job_kind: "", can_import: true });
        if (input.endsWith("/channel-tier-options")) return Response.json({verified: {}, total: 1});
        const u = new URL(input);
        if (init?.method === "POST") {
          writes.push(JSON.parse(String(init.body)));
          return Response.json({ message: "saved" });
        }
        if (u.pathname.endsWith("/channel-options")) {
          if (u.searchParams.has("keys_only"))
            return new Promise<Response>((resolve) => keyReads.push(resolve));
          return new Promise<Response>((resolve) =>
            pending.push({
              source: u.searchParams.get("source_id")!,
              key: u.searchParams.get("api_key_id")!,
              resolve,
            }),
          );
        }
        if (u.pathname.endsWith("/channel-management/checks"))
          return Response.json({
            data: members.map((m) => ({
              source_id: m.source_id,
              provider: m.provider,
              kind: "model",
              model,
              fingerprint: "",
              state: "done",
              message: "",
              result,
            })),
          });
        return Response.json({
          data: u.pathname.endsWith("/channel-management") ? members : [],
          unavailable_keys: [],
          unavailable_sources: [],
        });
      }),
    );
    render(
      <QueryClientProvider client={client}>
        <Tooltip.Provider>
          {kind === "site" ? (
            <Sub2apiImport
              account={{ id: "site", name: "Site" } as SubAccount}
              target={
                {
                  group_id: 1,
                  name: "Group",
                  models: [{ model, state: "done", message: "", result }],
                } as SubTarget
              }
              imports={
                {
                  data: { data: [], labels: {}, unavailable_sources: [] },
                  isPending: false,
                  isError: false,
                } as unknown as SubImportsQuery
              }
              sources={{ data: { data: sources } } as ConsoleSourcesQuery}
              close={() => {}}
            />
          ) : (
            <ConfiguredChannelDialog
              item={{ ...members[0], members }}
              close={() => {}}
            />
          )}
        </Tooltip.Provider>
      </QueryClientProvider>,
    );
    const select = await screen.findByLabelText("添加到 uni-api 来源");
    const key = screen.getByLabelText("添加到 API key");
    expect(select).toHaveValue("fugue");
    expect(key).toBeEnabled();
    expect(
      within(key).getByRole("option", { name: "Key 1 · fugue-masked-1" }),
    ).toBeInTheDocument();
    expect(
      within(key).queryByRole("option", { name: /do-masked/ }),
    ).not.toBeInTheDocument();
    expect(key).toHaveValue("fugue-key-1");
    await waitFor(() => expect(pending).toHaveLength(1));
    expect(pending[0]).toMatchObject({ source: "fugue", key: "fugue-key-1" });
    expect(key).toBeEnabled();
    expect(screen.getByLabelText("渠道添加位置")).toBeDisabled();
    expect(screen.getByRole("button", { name: "添加到渠道" })).toBeDisabled();
    fireEvent.change(select, { target: { value: "do" } });
    expect(key).toBeEnabled();
    expect(key).toHaveValue("do-key-1");
    await waitFor(() => expect(pending).toHaveLength(2));
    expect(pending[1]).toMatchObject({ source: "do", key: "do-key-1" });
    expect(
      within(key).getByRole("option", { name: "Key 1 · do-masked-1" }),
    ).toBeInTheDocument();
    const rejectKeyReads = () => {
      for (const resolve of keyReads.splice(0)) resolve(Promise.reject(new DOMException("signal timed out", "TimeoutError")));
    };
    expect(keyReads).toHaveLength(2);
    await act(async () => rejectKeyReads());
    await waitFor(() => expect(keyReads).toHaveLength(2));
    await act(async () => rejectKeyReads());
    await screen.findByText("暂时无法更新 API key，已保留上次列表；保存前会核对最新配置。");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.queryByText("signal timed out")).not.toBeInTheDocument();
    expect(key).toBeEnabled();
    expect(
      within(key).queryByRole("option", { name: /fugue-masked/ }),
    ).not.toBeInTheDocument();
    fireEvent.change(key, { target: { value: "do-key-2" } });
    await waitFor(() => expect(pending).toHaveLength(3));
    // Late replies for earlier destinations must not unlock saving.
    await act(async () => {
      for (const read of pending.slice(0, 2)) read.resolve(
        Response.json({
          supported: true,
          manageable: true,
          revision: "old-fugue",
          keys: keys(read.source),
          channels: [],
        }),
      );
    });
    expect(key).toHaveValue("do-key-2");
    expect(screen.getByRole("button", { name: "添加到渠道" })).toBeDisabled();
    await act(async () =>
      pending[2].resolve(
        Response.json({
          supported: true,
          manageable: true,
          revision: "fresh-do",
          keys: keys("do"),
          channels: [],
        }),
      ),
    );
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "添加到渠道" })).toBeEnabled(),
    );
    fireEvent.click(screen.getByRole("button", { name: "添加到渠道" }));
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0]).toMatchObject({
      source_id: "do",
      api_key_id: "do-key-2",
      revision: "fresh-do",
    });
  },
);

it("pins the first result of a cold directory and never redirects a draft after an option is removed", () => {
  const { result, rerender } = renderHook(
    ({ ids }) => useDefaultChannelChoice(ids, true),
    { initialProps: { ids: [] as string[] } },
  );
  expect(result.current[0]).toBe("");
  rerender({ ids: ["first", "second"] });
  expect(result.current[0]).toBe("first");
  rerender({ ids: ["second", "first"] });
  expect(result.current[0]).toBe("first");
  rerender({ ids: ["second"] });
  expect(result.current[0]).toBe("");
  act(() => result.current[1]("second"));
  rerender({ ids: ["third", "second"] });
  expect(result.current[0]).toBe("second");
});

function Directory() {
  const [query] = useChannelImportKeys(["do"]);
  return (
    <><select aria-label="directory" disabled={!query.data?.keys.length}>
      {query.data?.keys.map((key) => (
        <option key={key.key_id} value={key.key_id}>
          {key.prefix}
        </option>
      ))}
    </select><ChannelImportKeyFeedback directory={query} /></>
  );
}

it.each([false,true])("uses the current name and sends managed Key imports to the authorized group (assigned: %s)", async (assigned) => {
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  const id = "new-calling-key";
  const group:RoutingGroup = {id:"group-m",name:"Gemini shared",model,channels:[],disabled:[]};
  const key = {id,name:"gemini2b",enabled:true,protected:false,managed:true,prefix:"fixture-mask",disabled_models:[],models:assigned ? {[model]:group.id} : {}};
  let view = {revision:"r1",writable:true,keys:[key],groups:[group,{...group,id:"unrelated",name:"Unrelated"}],providers:{}};
  const writes:{path:string; body:Record<string,unknown>}[] = [];
  vi.stubGlobal("fetch",vi.fn(async (input:string,init?:RequestInit) => {
    const url = new URL(input);
    if (url.pathname.endsWith("/route-groups/site-channel")) {
      const body = JSON.parse(String(init?.body));
      writes.push({path:url.pathname,body});
      view = {...view,revision:"r2",groups:[{...group,channels:["test-provider"]}]};
      return Response.json({...view,last_operation:body.operation_id});
    }
    if (init?.method === "POST" && url.pathname.endsWith("/channels")) {
      writes.push({path:url.pathname,body:JSON.parse(String(init.body))});
      return new Response(null,{status:400});
    }
    if (url.pathname.endsWith("/route-groups")) return Response.json(view);
    if (url.pathname.endsWith("/channel-options")) return Response.json({
      keys:[{key_id:id,position:9,prefix:"fixture-mask"}],revision:"r1",channels:[],supported:true,
    });
    if (url.pathname.endsWith("/import-status")) return Response.json({can_import:true,state:"idle",job_kind:""});
    return Response.json({data:[]});
  }));
  render(<QueryClientProvider client={client}><Tooltip.Provider>
    <Sub2apiImport account={{id:"site",name:"tokents"} as SubAccount}
      target={{group_id:131,name:"gemini",models:[{model,state:"done",message:"",result}]} as SubTarget}
      imports={{data:{data:[]},isPending:false,isError:false} as unknown as SubImportsQuery}
      sources={{data:{data:sources.slice(0,1)}} as ConsoleSourcesQuery} close={()=>{}} />
  </Tooltip.Provider></QueryClientProvider>);
  const chooser = await screen.findByRole("button",{name:"选择此 Key 的分组"});
  const keySelect = screen.getByRole("combobox",{name:"添加到 API key"});
  expect(await within(keySelect).findByRole("option",{name:"gemini2b · fixture-mask"})).toBeInTheDocument();
  expect(keySelect).toHaveValue(id);
  fireEvent.click(chooser);
  const groups = within(await screen.findByRole("dialog",{name:"渠道接入路由分组"}));
  expect(groups.queryByText("Unrelated")).toBeNull();
  if (!assigned) {
    expect(groups.getByText(/先在「API Key」页授权模型/)).toBeVisible();
    expect(writes).toHaveLength(0);
    return;
  }
  fireEvent.click(groups.getByRole("button",{name:"加入分组"}));
  const edit = within(screen.getByRole("dialog",{name:"站点渠道加入路由分组"}));
  expect(edit.getByRole("combobox",{name:"上游已验证模型"})).toHaveValue(model);
  fireEvent.click(edit.getByRole("button",{name:"确认保存"}));
  expect(await groups.findByText("已保存并核对。")).toBeVisible();
  expect(writes).toEqual([{path:"/analytics/v1/sources/fugue/route-groups/site-channel",body:expect.objectContaining({
    action:"site_channel",id:group.id,calling_key_id:id,model,upstream_model:model,account_id:"site",site_group_id:131,revision:"r1",
  })}]);
});

it("reuses a complete login-scoped directory, normalizes source prefixes and preserves empty-route keys", () => {
  const client = new QueryClient();
  client.setQueryData(["keys", "session:all"], {
    data: [...keys("fugue"), ...keys("do")].map((key) => ({
      ...key,
      source_id: key.key_id.startsWith("do") ? "do" : "fugue",
      key_id: `${key.key_id.startsWith("do") ? "do" : "fugue"}::${key.key_id}`,
    })),
    unavailable_sources: [],
  });
  const fetch = vi.fn();
  vi.stubGlobal("fetch", fetch);
  render(
    <QueryClientProvider client={client}>
      <Directory />
    </QueryClientProvider>,
  );
  expect(screen.getByLabelText("directory")).toBeEnabled();
  expect(
    screen.getAllByRole("option").map((o) => (o as HTMLOptionElement).value),
  ).toEqual(["do-key-1", "do-key-2"]);
  expect(fetch.mock.calls.some(([url]) => String(url).includes("keys_only"))).toBe(false);
});

it("shows a recoverable cold timeout and revokes cached keys after explicit permission failure", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const directoryFetch = vi.fn().mockRejectedValueOnce(new DOMException("signal timed out", "TimeoutError"))
    .mockRejectedValueOnce(new DOMException("signal timed out", "TimeoutError"))
    .mockResolvedValueOnce(Response.json({keys:keys("do")}))
    .mockResolvedValueOnce(new Response("来源密钥无管理权限，请检查设置",{status:403}));
  vi.stubGlobal("fetch",(url:string) => String(url).includes("keys_only") ?
    directoryFetch() : Promise.resolve(new Response(null,{status:404})));
  render(<QueryClientProvider client={client}><Directory /></QueryClientProvider>);
  expect(await screen.findByRole("alert")).toHaveTextContent("API key 列表暂时无法更新，请稍后重试。");
  expect(directoryFetch).toHaveBeenCalledTimes(2);
  expect(screen.getByLabelText("directory")).toBeDisabled();
  fireEvent.click(screen.getByRole("button",{name:"重新读取 API key"}));
  await waitFor(()=>expect(screen.getByLabelText("directory")).toBeEnabled());
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  await act(async()=>{await client.invalidateQueries({queryKey:["channel-import-keys","do"]});});
  await waitFor(()=>expect(screen.getByLabelText("directory")).toBeDisabled());
  expect(screen.getByRole("alert")).toHaveTextContent("来源密钥无管理权限");
  expect(screen.queryByRole("option")).not.toBeInTheDocument();
  expect(directoryFetch).toHaveBeenCalledTimes(4);
});

it("keeps a server-cached directory selectable and explains background refresh failure", async () => {
  vi.stubGlobal("fetch",vi.fn(async()=>Response.json({keys:keys("do"),stale:true,refresh_failed:true})));
  render(<QueryClientProvider client={new QueryClient()}><Directory /></QueryClientProvider>);
  await waitFor(()=>expect(screen.getByLabelText("directory")).toBeEnabled());
  expect(screen.getByRole("status")).toHaveTextContent("已保留上次列表");
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  expect(screen.getByRole("button",{name:"重新读取 API key"})).toBeEnabled();
});

it("does not seed partial directories and stops displaying revoked keys on successful refresh", async () => {
  const client = new QueryClient();
  client.setQueryData(["keys", "session:all"], {
    data: keys("do").map((key) => ({ ...key, source_id: "do" })),
    unavailable_sources: ["DigitalOcean"],
  });
  let finish!: (response: Response) => void;
  vi.stubGlobal(
    "fetch",
    vi.fn(() => new Promise<Response>((resolve) => (finish = resolve))),
  );
  render(
    <QueryClientProvider client={client}>
      <Directory />
    </QueryClientProvider>,
  );
  expect(screen.getByLabelText("directory")).toBeDisabled();
  await act(async () => finish(Response.json({ keys: keys("do") })));
  await waitFor(() => expect(screen.getByLabelText("directory")).toBeEnabled());
  await act(async () => {
    void client.invalidateQueries({ queryKey: ["channel-import-keys", "do"] });
  });
  expect(screen.getByLabelText("directory")).toBeEnabled();
  await act(async () => finish(Response.json({ keys: [] })));
  await waitFor(() =>
    expect(screen.getByLabelText("directory")).toBeDisabled(),
  );
  expect(screen.queryByRole("option")).not.toBeInTheDocument();
});

it("does not reuse directory data invalidated by a source credential change", async () => {
  const client = new QueryClient();
  client.setQueryData(["keys", "session:all"], {data: keys("do").map(key => ({...key, source_id: "do"}))});
  await client.invalidateQueries({queryKey: ["keys"]});
  vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>(() => {})));
  render(<QueryClientProvider client={client}><Directory /></QueryClientProvider>);
  expect(screen.getByLabelText("directory")).toBeDisabled();
  expect(screen.queryByRole("option")).not.toBeInTheDocument();
});
