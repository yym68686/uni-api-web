import { createRef } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { controlRequest } from "./api";
import { accountBalanceQuery } from "./accountBalance";
import { ManagementSearch } from "./Sub2apiChecks";
import { ChannelOptimization } from "./ChannelOptimization";
import { optimizationFixture } from "./channelOptimization.test-data";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); vi.useRealTimers(); });

it("coalesces rapid typing, ignores IME drafts, commits Enter/clear and cancels stale timers", () => {
  vi.useFakeTimers();
  const commit = vi.fn(), pending = vi.fn();
  const props = { commit, pending, inputRef: createRef<HTMLInputElement>() };
  const view = render(<ManagementSearch {...props} initial=""/>);
  const field = screen.getByRole("textbox");
  const type = (value: string) => fireEvent.change(field, { target: { value } });
  for (const value of ["a", "ab", "abc", "abcd", "abcde"]) type(value);
  expect(pending).toHaveBeenLastCalledWith(true);
  act(() => vi.advanceTimersByTime(220));
  expect(commit.mock.calls).toEqual([["abcde"]]);
  view.rerender(<ManagementSearch {...props} initial="abcde"/>);
  fireEvent.compositionStart(field);
  type("ni");
  fireEvent.keyDown(field, { key: "Enter" });
  act(() => vi.advanceTimersByTime(500));
  expect(commit).toHaveBeenCalledTimes(1);
  type("你");
  fireEvent.compositionEnd(field);
  fireEvent.keyDown(field, { key: "Enter" });
  expect(commit).toHaveBeenLastCalledWith("你");
  type("");
  expect(commit).toHaveBeenLastCalledWith("");
  type("apply before changing filters");
  fireEvent.blur(field);
  expect(commit).toHaveBeenLastCalledWith("apply before changing filters");
  type("new draft");
  view.unmount();
  vi.runAllTimers();
  expect(commit).toHaveBeenCalledTimes(4);
});

it("cancels the loading dialog and discards a late preview even after another open", async () => {
  const cancel = vi.fn();
  let finish!: (snapshot: ReturnType<typeof optimizationFixture>) => void;
  const first = new Promise<ReturnType<typeof optimizationFixture>>(resolve => { finish = resolve; });
  const snapshot = vi.fn().mockReturnValueOnce(first).mockRejectedValueOnce(Error("second read failed"));
  render(<QueryClientProvider client={new QueryClient()}>
    <ChannelOptimization snapshot={snapshot} cancelRead={cancel} />
  </QueryClientProvider>);
  const open = screen.getByRole("button", {name:"优化渠道模型"});
  fireEvent.click(open);
  expect(screen.getByRole("dialog", {name:"正在读取优化预览"})).toBeVisible();
  fireEvent.click(screen.getByRole("button", {name:"关闭优化预览"}));
  expect(cancel).toHaveBeenCalledTimes(1);
  fireEvent.click(open);
  await screen.findByRole("alert");
  await act(async () => finish(optimizationFixture()));
  expect(screen.getByRole("alert")).toHaveTextContent("second read failed");
});

it("only reuses the actual response after a matching 304 on that resource", async () => {
  const tag = 'W/"fixture"';
  const fetch = vi.fn().mockResolvedValueOnce(Response.json({data:[1]}, {headers:{ETag:tag}}))
    .mockResolvedValueOnce(new Response(null, {status:304,headers:{ETag:tag}}))
    .mockResolvedValueOnce(Response.json({data:[2]}))
    .mockResolvedValueOnce(new Response(null, {status:401}));
  vi.stubGlobal("fetch", fetch);
  const path="/v1/model-fingerprints";
  const previous=await controlRequest(path);
  expect(await controlRequest(path,{}, {previous})).toBe(previous);
  expect(new Headers(fetch.mock.calls[1][1].headers).get("If-None-Match")).toBe(tag);
  await controlRequest(path+"?other",{}, {previous});
  expect(new Headers(fetch.mock.calls[2][1].headers).has("If-None-Match")).toBe(false);
  await expect(controlRequest(path,{}, {previous})).rejects.toMatchObject({status:401});
});

it("batches same-viewer wallets, preserves zero, and falls back only for an expired account", async () => {
  const zero={amount:0,status:"ok",checked_at:1};
  const unknown={amount:null,status:"missing",checked_at:2};
  const fetch=vi.fn(async (url: string) => url.includes("account-balances?") ?
    Response.json({data:{a:zero,b:unknown}}) : Response.json({...zero,amount:3}));
  vi.stubGlobal("fetch",fetch);
  const results=await Promise.all(["a","b","c"].map(id=>accountBalanceQuery("owner",id).queryFn({signal:new AbortController().signal})));
  expect(results.map(item=>item.amount)).toEqual([0,null,3]);
  expect(fetch).toHaveBeenCalledTimes(2);
  expect(fetch.mock.calls[1][0]).toContain("/accounts/c/balance");
});
