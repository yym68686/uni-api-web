import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { observationGroupID, type RouteGroups } from "./routeGroupData";
import { useRouteGroupOrder } from "./useRouteGroupOrder";

const first = {id:"same",model:"model-a",name:"首选",channels:["a","hidden","b","c"],disabled:["hidden"]};
const other = {...first,id:"other",name:"备用",channels:["b"],disabled:[]};
const directory: RouteGroups = {
  revision:"r1",writable:true,providers:{},groups:[first,other],keys:[
    {id:"key-a",name:"A",prefix:"masked",enabled:true,protected:false,models:{"model-a":"same"}},
    {id:"key-b",name:"B",prefix:"masked",enabled:true,protected:false,models:{"model-a":"same"}},
  ],
};
const selection = {id:observationGroupID("east",first.id),source:{id:"east"},directory,group:first};
const selectionWest = {...selection,id:observationGroupID("west",first.id),source:{id:"west"}};
const east = ["route-groups","east"], west = ["route-groups","west"];

function fixture(start = selection) {
  const cache = new QueryClient({defaultOptions:{queries:{retry:false}}});
  cache.setQueryData(east,directory);
  cache.setQueryData(west,directory);
  const mock = vi.fn<(input:string, init?:RequestInit) => Promise<Response>>();
  vi.stubGlobal("fetch",mock);
  const hook = renderHook(({selected}) => useRouteGroupOrder(selected,true),{
    initialProps:{selected:start}, wrapper:({children}:{children:ReactNode}) => <QueryClientProvider client={cache}>{children}</QueryClientProvider>,
  });
  const body = (index:number) => JSON.parse(String(mock.mock.calls[index][1]?.body));
  return {...hook,mock,cache,body};
}

afterEach(() => vi.unstubAllGlobals());

describe("group order drafts", () => {
  it("pins a channel ahead of all hidden members, preserves their relative order, and applies only to this group", async () => {
    const hiddenFirst = {...first,channels:["hidden","a","b","c"]};
    const {result,mock,cache,body} = fixture({...selection,group:hiddenFirst});
    act(() => result.current.start());
    act(() => {
      expect(result.current.moveToTop("hidden")).toBe(false);
      expect(result.current.moveToTop("other-group")).toBe(false);
    });
    expect(result.current.dirty).toBe(false);
    act(() => {expect(result.current.moveToTop("a")).toBe(true);});
    expect(result.current.channels).toEqual(["a","hidden","b","c"]);
    act(() => result.current.discard());
    expect(mock).not.toHaveBeenCalled();
    act(() => result.current.start());
    act(() => {expect(result.current.moveToTop("c")).toBe(true);});
    const pinned = {...hiddenFirst,channels:["c","hidden","a","b"]};
    expect(result.current.channels).toEqual(pinned.channels);
    expect(result.current.disabled).toEqual(["hidden"]);
    mock.mockImplementation(async () => Response.json({...directory,revision:"r2",groups:[pinned,other],last_operation:body(0).operation_id}));
    await act(async () => result.current.apply());
    expect(body(0)).toMatchObject({action:"save_group",id:first.id,channels:pinned.channels,disabled:["hidden"]});
    expect(cache.getQueryData<RouteGroups>(east)?.groups).toEqual([pinned,other]);
    expect(cache.getQueryData(west)).toEqual(directory);
  });

  it("reorders only the visible slots, restores a cancelled draft, and saves the selected group without changing other groups or Key assignments", async () => {
    const {result,mock,rerender,cache,body} = fixture();
    act(() => result.current.start());
    act(() => result.current.move("a","c",true,["a","b","c"]));
    expect(result.current.channels).toEqual(["b","hidden","c","a"]);
    act(() => result.current.discard());
    expect(result.current.active).toBeNull();
    expect(mock).not.toHaveBeenCalled();
    act(() => result.current.start());
    act(() => result.current.move("c","a",false,["a","c"]));
    act(() => result.current.toggle("b",true));
    const changed = {...first,channels:["c","hidden","b","a"],disabled:["hidden","b"]};
    mock.mockImplementation(async () => Response.json({...directory,revision:"r2",groups:[changed,other],last_operation:body(0).operation_id}));
    await act(async () => result.current.apply());
    expect(mock.mock.calls[0][0]).toMatch(/\/sources\/east\/route-groups$/);
    expect(body(0)).toMatchObject({
      revision:"r1",action:"save_group",id:first.id,model:first.model,name:first.name,
      channels:changed.channels,disabled:changed.disabled,
    });
    const updated = cache.getQueryData<RouteGroups>(east)!;
    expect(updated.groups).toEqual([changed,other]);
    expect(updated.keys).toEqual(directory.keys);
    expect(cache.getQueryData(west)).toEqual(directory);
    rerender({selected:{...selection,directory:updated,group:updated.groups[0]}});
    expect(result.current.dirty).toBe(false);
    expect(result.current.stale).toBe(false);
    expect(result.current.saved).toBe(true);
  });

  it("does not restore an east draft when the user switches to the same group ID on another source", () => {
    const {result,mock,rerender} = fixture();
    act(() => result.current.start());
    act(() => result.current.move("b","a",false,["a","b"]));
    rerender({selected:selectionWest});
    expect(result.current.active).toBeNull();
    rerender({selected:selection});
    expect(result.current.active).toBeNull();
    expect(mock).not.toHaveBeenCalled();
  });

  it("blocks a retry of a conflicting revision without discarding the draft", async () => {
    const {result,mock,rerender} = fixture();
    act(() => result.current.start());
    act(() => result.current.move("b","a",false,["a","b"]));
    mock.mockResolvedValueOnce(Response.json({message:"版本冲突"},{status:409}));
    await act(async () => result.current.apply());
    expect(result.current.feedback).toMatchObject({kind:"failure",message:expect.stringContaining("版本冲突")});
    act(() => result.current.dismiss());
    expect(result.current.stale).toBe(true);
    expect(result.current.channels).toEqual(["b","hidden","a","c"]);
    act(() => {expect(result.current.moveToTop("c")).toBe(false);});
    act(() => result.current.apply());
    expect(mock).toHaveBeenCalledTimes(1);
    act(() => result.current.discard());
    rerender({selected:{...selection,directory:{...directory,revision:"r2"}}});
    act(() => result.current.start());
    expect(result.current.active?.revision).toBe("r2");
  });

  it.each(["partial", "unconfirmed", "invalid receipt"])("checks the same operation after %s without retrying a write", async (mode) => {
    const legacy = {...first,legacy_key_id:"key-a"};
    const {result,mock,rerender,body,cache} = fixture({...selection,group:legacy});
    act(() => result.current.start());
    act(() => result.current.move("b","a",false,["a","b"]));
    act(() => result.current.apply());
    expect(result.current.feedback?.kind).toBe("legacy");
    expect(mock).not.toHaveBeenCalled();
    const saved = () => ({...directory,revision:"r2",groups:[{...first,channels:["b","hidden","a","c"]},other],last_operation:body(0).operation_id});
    mock.mockImplementationOnce(async () => mode === "unconfirmed"
      ? Response.json({message:"待确认",code:"routing_unconfirmed"},{status:503})
      : Response.json(mode === "partial" ? {...saved(),persistence_pending:true} : {...saved(),groups:[first,other]}));
    await act(async () => result.current.confirm());
    expect(result.current.feedback).toMatchObject({kind:"pending",operation:body(0).operation_id});
    expect(cache.getQueryData(east)).toEqual(directory);
    rerender({selected:selectionWest});
    expect(result.current.active).toBeNull();
    mock.mockImplementationOnce(async () => Response.json(saved()));
    await act(async () => result.current.reconcile());
    expect(mock.mock.calls[1][0]).toMatch(/\/sources\/east\/route-groups$/);
    expect(body(1)).toEqual({revision:"r1",operation_id:body(0).operation_id,action:"reconcile"});
    expect(cache.getQueryData<RouteGroups>(east)?.revision).toBe("r2");
    expect(cache.getQueryData(west)).toEqual(directory);
    expect(result.current.feedback).toBeNull();
  });
});
