import { act, render, renderHook, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as Tooltip from "@radix-ui/react-tooltip";
import type { ReactNode } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { LatestChannelCheck, qualityForRow, type ChannelCheck, type Checks } from "./ChannelChecks";
import { astraQualityModel, astraQualityModel63, useAstraQuality } from "./modelQuality";
import { useObservedDetection } from "./ObservedDetection";
import { providerId } from "./format";
import type { Channel } from "./types";

const row = { source_id: "source", provider: "p", model: astraQualityModel } as Channel;
const history = { total: 2, successful: 1, passed: 0 };
const fail: ChannelCheck = {
  ...row, source_id: "source", verdict: "fail", checked_at: 1700000000, duration_ms: 60000, text: "  #\n ##",
  shape: { score: 0.731, left: 0.745, right: 0.719, threshold: 0.8, only_hash: true }, history,
};
const legacy = { ...fail, shape: undefined, model: "gpt-6-astra", verdict: "pass" as const, text: "21" };
const asChecks = (astra: ReturnType<typeof useAstraQuality>) => ({
  astra: { [astraQualityModel]: astra }, results: new Map([[providerId(row), legacy]]), pending: new Set(), loading: false,
}) as unknown as Checks;
function setup() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) =>
    <QueryClientProvider client={client}><Tooltip.Provider delayDuration={0}>{children}</Tooltip.Provider></QueryClientProvider>;
  return { client, wrapper };
}
afterEach(() => vi.unstubAllGlobals());

it("batches 6.3 independently when the same channel serves both versions", async () => {
  const row63 = { ...row, model: astraQualityModel63 };
  const posts: { path: string; body: unknown }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (path: string, init?: RequestInit) => {
    const endpoint = String(path);
    const next = endpoint.endsWith(`/${astraQualityModel63}`);
    if (init?.method === "POST") {
      posts.push({ path: endpoint, body: JSON.parse(String(init.body)) });
      return Response.json({ queued: 1, skipped: 0 });
    }
    return Response.json({ data: next ? [] : [{ source_id: "source", provider: "p", state: "queued", result: fail, history }] });
  }));
  const { wrapper, client } = setup();
  const { result, unmount } = renderHook(() => {
    const earlier = useAstraQuality("user", true);
    const latest = useAstraQuality("user", true, astraQualityModel63);
    const checks = { ...asChecks(earlier), astra: { [astraQualityModel]: earlier, [astraQualityModel63]: latest } };
    const detection = useObservedDetection("user", true, [row, row63], checks, {} as Parameters<typeof useObservedDetection>[4]);
    return { detection, checks, earlier };
  }, { wrapper });
  await waitFor(() => expect(result.current.earlier.pending(row)).toBe("已排队"));
  expect(qualityForRow(row63, result.current.checks)).toBeUndefined();
  expect(qualityForRow(row, result.current.checks)?.verdict).toBe("fail");
  act(() => result.current.detection.setQualityPreference(astraQualityModel63));
  await waitFor(() => expect(result.current.detection.batchIssue).toBe(""));
  expect(result.current.detection.qualityChoices).toEqual([astraQualityModel, astraQualityModel63]);
  expect(result.current.detection.total).toBe(1);
  await act(async () => { await result.current.detection.runAll(); });
  expect(posts).toEqual([{ path: expect.stringMatching(/\/v1\/model-quality-checks\/gpt-6\.3-astra$/), body: { targets: [{ source_id: "source", provider: "p" }], manual: false } }]);
  unmount();
  client.clear();
});

it("uses the same column, never borrows the legacy verdict, and restores durable pending on remount", async () => {
  let state = "queued";
  let evidence: ChannelCheck | undefined;
  const fetchMock = vi.fn(async () => Response.json({
    data: [{ source_id: "source", provider: "p", state, result: evidence, history }],
  }));
  vi.stubGlobal("fetch", fetchMock);
  const { wrapper, client } = setup();
  function Table() {
    const astra = useAstraQuality("user", true);
    expect(qualityForRow({ ...row, model: legacy.model }, asChecks(astra))?.verdict).toBe("pass");
    return <table><tbody><tr><LatestChannelCheck row={row} checks={asChecks(astra)} /></tr></tbody></table>;
  }
  const first = render(<Table />, { wrapper });
  expect(await screen.findByText("已排队")).toBeVisible();
  expect(screen.queryByText("不降智")).not.toBeInTheDocument();
  first.unmount();
  evidence = fail;
  state = "running";
  const second = render(<Table />, { wrapper });
  expect(await screen.findByText("检测中 · 上次结果")).toBeVisible();
  expect(screen.getByText("降智")).toBeVisible();
  expect(screen.queryByText(/0.731|Codex/)).not.toBeInTheDocument();
  state = "done";
  await act(async () => { await client.invalidateQueries({ queryKey: ["model-quality-checks"] }); });
  await waitFor(() => expect(screen.queryByText("检测中 · 上次结果")).not.toBeInTheDocument());
  second.unmount();
  client.clear();
});

it.each(["partial", "uncertain"] as const)("submits one batch and reconciles a %s receipt without replaying", async mode => {
  const posts: unknown[] = [];
  let sent = false;
  const fetchMock = vi.fn(async (path: string, init?: RequestInit) => {
    expect(path).toContain("/v1/model-quality-checks");
    if (init?.method === "POST") {
      posts.push(JSON.parse(String(init.body)));
      sent = true;
      return mode === "partial" ? Response.json({ queued: 1, skipped: 1 })
        : new Response("回执未确认", { status: 502 });
    }
    return Response.json({ data: sent ? [{ source_id: "source", provider: "p", state: "queued", history }] : [] });
  });
  vi.stubGlobal("fetch", fetchMock);
  const { wrapper, client } = setup();
  const { result, unmount } = renderHook(() => useAstraQuality("user", true), { wrapper });
  await waitFor(() => expect(result.current.loading).toBe(false));
  await act(async () => { await result.current.submit([row, row, { ...row, provider: "two" }]); });
  expect(posts).toEqual([{ targets: [{ source_id: "source", provider: "p" }, { source_id: "source", provider: "two" }], manual: false }]);
  expect(result.current.pending(row)).toBe("已排队");
  expect(result.current.notice?.text).toContain(mode === "partial" ? "跳过 1" : "请先刷新核对");
  unmount();
  client.clear();
});
