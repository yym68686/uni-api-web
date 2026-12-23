import { expect, it, vi } from "vitest";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as Tooltip from "@radix-ui/react-tooltip";
import { SubChannelSpendValue, useScopedChannelSpend, useSubChannelSpend } from "./SubChannelSpend";
import type { SubChannelSpend } from "./SubChannelSpend";
import type { InstalledChannel } from "./sub2apiImports";
import { providerId } from "./format";
import { ChannelProfit, channelProfitCost } from "./ChannelProfit";

const first = {
  source_id: "source-a",
  provider: "sub2api-first",
  account_id: "account",
  group_id: 7,
} as InstalledChannel;
const second = {
  ...first,
  source_id: "source-b",
  provider: "sub2api-second",
} as InstalledChannel;
const providers = [providerId(first), providerId(second)];
const imports = [first, second];
const receipt: SubChannelSpend = {
  status: "complete",
  actual_cost_usd: 0.00008,
  requests: 2,
  from: 1,
  to: 1800000000,
  checked_at: 1800000000,
  key_id: 42,
  scope: "sub2api_business_key",
};
it("uses converted backend consumption once for display and profit", async () => {
  const query = {isPending:false,isError:false,data:{...receipt,scope:"matched_requests" as const,actual_cost_usd:1,rate_coefficients:{account:0.1},total_attempts:2,matched_attempts:2}};
  render(<Tooltip.Provider><SubChannelSpendValue query={query} /><ChannelProfit estimated={100} actual={channelProfitCost(query.data)?.actual} /></Tooltip.Provider>);
  const amount=screen.getByText("$1.00");
  expect(screen.getByText("¥16.25")).toBeVisible();
  fireEvent.focus(amount.closest(".tip-target")!);
  expect(await screen.findByRole("tooltip")).toHaveTextContent("各账号账单已分别乘站点倍率系数（0.1）后汇总");
});
it("counts proven balance rejections as reconciled without inventing a bill", async () => {
  const data: SubChannelSpend = {
    ...receipt,
    scope: "matched_requests",
    status: "complete",
    actual_cost_usd: 1.25,
    total_attempts: 40,
    matched_attempts: 1,
    confirmed_unbilled_attempts: 39,
  };
  render(
    <Tooltip.Provider>
      <SubChannelSpendValue
        query={{ data, isPending: false, isError: false }}
      />
    </Tooltip.Provider>,
  );
  const amount = screen.getByText("$1.25");
  expect(screen.queryByText(/部分/)).not.toBeInTheDocument();
  fireEvent.focus(amount.closest(".tip-target")!);
  const tip = await screen.findByRole("tooltip");
  expect(tip).toHaveTextContent("已核对 40/40");
  expect(tip).toHaveTextContent(
    "39 次经错误响应确认在模型调用前因余额不足被拒绝，消费为零",
  );
});
it("shows a failed sync as an error even while unmatched requests remain pending", () => {
  render(
    <Tooltip.Provider>
      <SubChannelSpendValue query={{
        isPending: false, isError: false,
        data: { ...receipt, scope: "matched_requests", status: "error", actual_cost_usd: null,
          total_attempts: 11, matched_attempts: 0, pending_attempts: 11, refreshing: true, sync_error: true },
      }} />
    </Tooltip.Provider>,
  );
  expect(screen.getByText("查询失败")).toBeVisible();
  expect(screen.queryByText("同步账单")).not.toBeInTheDocument();
  expect(screen.queryByText("$0.00")).not.toBeInTheDocument();
});
function Fixture({
  window,
  cutoff = 1800000000,
}: {
  window: string;
  cutoff?: number;
}) {
  const queries = useSubChannelSpend({
    providers,
    imports,
    session: "fixture",
    window,
    to: cutoff,
    refresh: 0,
    auto: false,
    enabled: true,
  });
  return (
    <>
      {providers.map((id) => (
        <div key={id}>
          <SubChannelSpendValue query={queries.get(id)} />
        </div>
      ))}
    </>
  );
}
it("uses the current combined snapshot without a second billing request", async () => {
  const { useScopedChannelSpend } = await import("./SubChannelSpend");
  const fetch = vi.fn();
  vi.stubGlobal("fetch", fetch);
  const row = {
    source_id: "source-a",
    provider: "shared",
    model: "gpt-6-astra",
    upstream_model: "gpt-6-astra",
  } as import("./types").Channel;
  const base = {
    from: 1,
    to: 100,
    channel_spend: [
      { ...receipt, scope: "matched_requests", ...row, actual_cost_usd: 2 },
    ],
  } as unknown as import("./types").Metrics;
  function Combined({ snapshot }: { snapshot: import("./types").Metrics }) {
    const queries = useScopedChannelSpend({
      rows: [row],
      session: "fixture",
      sourceId: "source-a",
      keyId: "key-a",
      model: row.model,
      endpoint: "all",
      stream: "all",
      from: snapshot.from,
      to: snapshot.to,
      snapshot,
      refresh: 0,
      auto: false,
      enabled: true,
    });
    return <SubChannelSpendValue query={[...queries.values()][0]} />;
  }
  const client = new QueryClient();
  const ui = (snapshot: import("./types").Metrics) => (
    <QueryClientProvider client={client}>
      <Tooltip.Provider>
        <Combined snapshot={snapshot} />
      </Tooltip.Provider>
    </QueryClientProvider>
  );
  const app = render(ui(base));
  expect(screen.getByText("$2.00")).toBeVisible();
  app.rerender(
    ui({
      ...base,
      to: 101,
      channel_spend: [
        { ...base.channel_spend![0], to: 101, actual_cost_usd: 3 },
      ],
    }),
  );
  expect(screen.getByText("$3.00")).toBeVisible();
  expect(screen.queryByText("$2.00")).not.toBeInTheDocument();
  app.rerender(
    ui({
      ...base,
      channel_spend: undefined,
      channel_spend_error: "unavailable",
    }),
  );
  expect(screen.getByText("查询失败")).toBeVisible();
  expect(fetch).not.toHaveBeenCalled();
});
it("shares one business-key query across imported bindings and scopes each time selection", async () => {
  const fetch = vi.fn(async (input: string) => {
    const url = new URL(input);
    return new Response(
      JSON.stringify({
        ...receipt,
        actual_cost_usd: url.searchParams.get("range") === "1h" ? 0.00008 : 5,
      }),
    );
  });
  vi.stubGlobal("fetch", fetch);
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const ui = (window: string) => (
    <QueryClientProvider client={client}>
      <Tooltip.Provider>
        <Fixture window={window} />
      </Tooltip.Provider>
    </QueryClientProvider>
  );
  const app = render(ui("1h"));
  expect(await screen.findAllByText("$0.00008")).toHaveLength(2);
  expect(fetch).toHaveBeenCalledTimes(1);
  const url = new URL(fetch.mock.calls[0][0]);
  expect(url.pathname).toBe(
    "/analytics/v1/sub2api/accounts/account/groups/7/spend",
  );
  expect(url.searchParams.get("range")).toBe("1h");
  expect(url.searchParams.get("to")).toBe("1800000000");
  app.rerender(ui("24h"));
  await waitFor(() => expect(screen.getAllByText("$5.00")).toHaveLength(2));
  expect(fetch).toHaveBeenCalledTimes(2);
  expect(new URL(fetch.mock.calls[1][0]).searchParams.get("range")).toBe("24h");
});

it("never presents partial, unsupported or failed billing as zero", () => {
  const client = new QueryClient();
  const app = render(
    <QueryClientProvider client={client}>
      <Tooltip.Provider>
        <SubChannelSpendValue
          query={{
            data: { ...receipt, status: "pending", actual_cost_usd: null },
            isPending: false,
            isError: false,
          }}
        />
        <SubChannelSpendValue
          query={{
            data: { ...receipt, status: "error", actual_cost_usd: null },
            isPending: false,
            isError: false,
          }}
        />
        <SubChannelSpendValue
          query={{
            data: { ...receipt, status: "unsupported", actual_cost_usd: null },
            isPending: false,
            isError: false,
          }}
        />
        <SubChannelSpendValue
          query={{
            data: { ...receipt, status: "complete", actual_cost_usd: 0 },
            isPending: false,
            isError: false,
          }}
        />
      </Tooltip.Provider>
    </QueryClientProvider>,
  );
  expect(screen.getByText("同步账单")).toBeVisible();
  expect(screen.getByText("查询失败")).toBeVisible();
  expect(screen.getByText("未确认")).toBeVisible();
  expect(screen.getAllByText("$0.00")).toHaveLength(1);
  app.unmount();
});

it("attributes by caller and all analytic filters, without leaking a cached total across selections", async () => {
  const { useScopedChannelSpend } = await import("./SubChannelSpend");
  const { rowId } = await import("./format");
  const row = {
    source_id: "source-a",
    provider: "shared",
    model: "gpt-6-astra",
    upstream_model: "gpt-6-astra",
    endpoint: "/v1/responses",
    stream: true,
  } as import("./types").Channel;
  const fetch = vi.fn(async (input: string) => {
    const q = new URL(input).searchParams;
    return new Response(
      JSON.stringify({
        data: [
          {
            ...row,
            scope: "matched_requests",
            status: q.get("key_id") === "caller-old" ? "unmatched" : "complete",
            actual_cost_usd:
              q.get("key_id") === "caller-a"
                ? 1
                : q.get("key_id") === "caller-b"
                  ? 2
                  : null,
            from: 100,
            to: 200,
          },
        ],
      }),
    );
  });
  vi.stubGlobal("fetch", fetch);
  function Scoped({ caller }: { caller: string }) {
    const queries = useScopedChannelSpend({
      rows: [row],
      session: "test",
      sourceId: "",
      keyId: "source-a::" + caller,
      model: row.model,
      endpoint: row.endpoint,
      stream: "true",
      from: 100,
      to: 200,
      refresh: 0,
      auto: false,
      enabled: true,
    });
    return <SubChannelSpendValue query={queries.get(rowId(row))} />;
  }
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const ui = (key: string) => (
    <QueryClientProvider client={client}>
      <Tooltip.Provider>
        <Scoped caller={key} />
      </Tooltip.Provider>
    </QueryClientProvider>
  );
  const app = render(ui("caller-a"));
  expect(await screen.findByText("$1.00")).toBeVisible();
  expect(
    Object.fromEntries(new URL(fetch.mock.calls[0][0]).searchParams),
  ).toEqual({
    source_id: "source-a",
    key_id: "caller-a",
    provider: "shared",
    model: "gpt-6-astra",
    endpoint: "/v1/responses",
    stream: "true",
    from: "100",
    to: "200",
  });
  app.rerender(ui("caller-b"));
  expect(await screen.findByText("$2.00")).toBeVisible();
  expect(screen.queryByText("$1.00")).toBeNull();
  app.rerender(ui("caller-old"));
  expect(await screen.findByText("无法归属")).toBeVisible();
  expect(screen.queryByText("$0.00")).toBeNull();
});

it.each(["unmatched", "history_limited"])("continues polling delayed receipts (%s) with auto refresh disabled", async (status) => {
  const { useScopedChannelSpend } = await import("./SubChannelSpend");
  const { rowId } = await import("./format");
  const row = {
    source_id: "s",
    provider: "p",
    model: "m",
    upstream_model: "m",
    endpoint: "all",
    stream: null,
  } as import("./types").Channel;
  const initial = {
    ...row,
    scope: "matched_requests",
    status,
    actual_cost_usd: null,
    matched_cost_usd: 0.25,
    observed_cost_usd: status === "history_limited" ? 0.25 : undefined,
    total_attempts: 3,
    matched_attempts: 1,
    missing_identifiers: 1,
    from: 100,
    to: 200,
  };
  const done = {
    ...initial,
    matched_cost_usd: 1,
    observed_cost_usd: status === "history_limited" ? 1 : undefined,
    matched_attempts: 2,
    pending_attempts: 0,
    refreshing: false,
  };
  vi.useFakeTimers();
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(new Response(JSON.stringify({ data: [initial] })))
    .mockImplementation(
      async () => new Response(JSON.stringify({ data: [done] })),
    );
  vi.stubGlobal("fetch", fetch);
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  function Fixture() {
    const result = useScopedChannelSpend({
      rows: [row],
      session: "mixed",
      sourceId: "s",
      keyId: "caller",
      model: "m",
      endpoint: "all",
      stream: "all",
      from: 100,
      to: 200,
      refresh: 0,
      auto: false,
      enabled: true,
    });
    return <SubChannelSpendValue query={result.get(rowId(row))} />;
  }
  const app = render(
    <QueryClientProvider client={client}>
      <Tooltip.Provider>
        <Fixture />
      </Tooltip.Provider>
    </QueryClientProvider>,
  );
  try {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
    expect(screen.getByText(status === "history_limited" ? "暂计 $0.25" : "≥$0.25")).toBeVisible();
    expect(screen.getByText(status === "history_limited" ? "历史不完整 · 匹配 1/3" : "部分 · 1/3")).toBeVisible();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5050);
    });
    expect(fetch).toHaveBeenCalledTimes(2);
    expect(screen.getByText(status === "history_limited" ? "暂计 $1.00" : "≥$1.00")).toBeVisible();
    expect(screen.getByText(status === "history_limited" ? "历史不完整 · 匹配 2/3" : "部分 · 2/3")).toBeVisible();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10000);
    });
    expect(fetch).toHaveBeenCalledTimes(2);
    expect(screen.queryByText("$1.00")).toBeNull();
  } finally {
    app.unmount();
    client.clear();
    vi.useRealTimers();
  }
});

it("explains exact missing categories and distinguishes verified partial spend from the total", async () => {
  const data: SubChannelSpend = {
    ...receipt,
    scope: "matched_requests",
    status: "unmatched",
    actual_cost_usd: null,
    matched_cost_usd: 1.25,
    total_attempts: 10,
    matched_attempts: 3,
    missing_correlation_attempts: 4,
    missing_response_identifiers: 2,
    missing_response_statuses: { "524": 2 },
    unbound_attempts: 1,
    pending_attempts: 0,
  };
  const app = render(
    <Tooltip.Provider>
      <SubChannelSpendValue
        query={{ data, isPending: false, isError: false }}
      />
    </Tooltip.Provider>,
  );
  const amount = screen.getByText("≥$1.25");
  fireEvent.focus(amount.closest(".tip-target")!);
  expect(await screen.findByRole("tooltip")).toHaveTextContent(
    "缺少关联事实 4 次",
  );
  expect(screen.getByRole("tooltip")).toHaveTextContent("HTTP 524：2");
  expect(screen.getByRole("tooltip")).toHaveTextContent("账号关联未确认 1 次");
  expect(screen.getByRole("tooltip")).toHaveTextContent("不是完整消费");
  app.rerender(
    <Tooltip.Provider>
      <SubChannelSpendValue
        query={{
          data: {
            ...data,
            status: "no_records",
            matched_attempts: 0,
            total_attempts: 0,
          },
          isPending: false,
          isError: false,
        }}
      />
    </Tooltip.Provider>,
  );
  expect(screen.queryByText("无法归属")).toBeNull();
  expect(screen.queryByText("$0.00")).toBeNull();
  expect(screen.getByText("—")).toBeVisible();
});

it("distinguishes completed ledger scans from downloads and rechecks absent bills slowly", async () => {
  const { useScopedChannelSpend } = await import("./SubChannelSpend");
  const { rowId } = await import("./format");
  const row = {
    source_id: "s",
    provider: "p",
    model: "m",
    upstream_model: "m",
    endpoint: "all",
    stream: null,
  } as import("./types").Channel;
  const absent = {
    ...row,
    scope: "matched_requests",
    status: "unmatched",
    actual_cost_usd: null,
    matched_cost_usd: 1,
    total_attempts: 2,
    matched_attempts: 1,
    missing_identifiers: 0,
    absent_receipt_attempts: 1,
    absent_receipt_statuses: { "429": 1 },
    pending_attempts: 0,
    refreshing: false,
    from: 100,
    to: 200,
    checked_at: 300,
  };
  const complete = {
    ...absent,
    status: "complete",
    actual_cost_usd: 1.1,
    matched_cost_usd: 1.1,
    matched_attempts: 2,
    absent_receipt_attempts: 0,
  };
  vi.useFakeTimers();
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(new Response(JSON.stringify({ data: [absent] })))
    .mockImplementation(
      async () => new Response(JSON.stringify({ data: [complete] })),
    );
  vi.stubGlobal("fetch", fetch);
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  function Fixture() {
    const result = useScopedChannelSpend({
      rows: [row],
      session: "absent",
      sourceId: "s",
      keyId: "caller",
      model: "m",
      endpoint: "all",
      stream: "all",
      from: 100,
      to: 200,
      refresh: 0,
      auto: false,
      enabled: true,
    });
    return <SubChannelSpendValue query={result.get(rowId(row))} />;
  }
  const app = render(
    <QueryClientProvider client={client}>
      <Tooltip.Provider>
        <Fixture />
      </Tooltip.Provider>
    </QueryClientProvider>,
  );
  try {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
    const amount = screen.getByText("≥$1.00");
    fireEvent.focus(amount.closest(".tip-target")!);
    expect(screen.getByRole("tooltip")).toHaveTextContent(
      "已完成相应时间段的账单同步，但未找到 1 次请求的账单",
    );
    expect(screen.getByRole("tooltip")).toHaveTextContent("HTTP 429：1");
    expect(screen.getByRole("tooltip")).not.toHaveTextContent(
      "账单同步尚未覆盖",
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(15000);
    });
    expect(fetch).toHaveBeenCalledTimes(1);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(46000);
    });
    expect(fetch).toHaveBeenCalledTimes(2);
    expect(screen.getByText("$1.10")).toBeVisible();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(60000);
    });
    expect(fetch).toHaveBeenCalledTimes(2);
  } finally {
    app.unmount();
    client.clear();
    vi.useRealTimers();
  }
});

it("shares exact overview reconciliation and backs off only until receipt coverage changes", async () => {
  const row = {source_id: "s", provider: "p", model: "m", upstream_model: "m"} as import("./types").Channel;
  const rows = [row];
  const client = new QueryClient({defaultOptions: {queries: {retry: false}}});
  const calls: number[] = [];
  const fetch = vi.fn(async () => {
    calls.push(Date.now());
    return Response.json({data: [{...row, from: 100, to: 200, scope: "matched_requests",
      status: calls.length >= 5 ? "complete" : "pending", total_attempts: 2,
      matched_attempts: calls.length >= 5 ? 2 : calls.length >= 4 ? 1 : 0,
      actual_cost_usd: calls.length >= 5 ? 1 : null, checked_at: Date.now() / 1000}]});
  });
  vi.useFakeTimers();
  vi.stubGlobal("fetch", fetch);
  function Observer({refresh = 0}: {refresh?: number}) {
    useScopedChannelSpend({ rows, session: "overview-backoff", sourceId: "s", keyId: "", model: "m",
      endpoint: "all", stream: "all", from: 100, to: 200, refresh, auto: true, enabled: true, overview: true });
    return null;
  }
  const view = (refresh = 0) => <QueryClientProvider client={client}><Observer refresh={refresh} /><Observer refresh={refresh} /></QueryClientProvider>;
  let app = render(view());
  const tick = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
  try {
    await tick(4_999);
    expect(calls).toHaveLength(1);
    await tick(1);
    expect(calls).toHaveLength(2);
    await tick(9_999);
    expect(calls).toHaveLength(2);
    await tick(1);
    expect(calls).toHaveLength(3);
    await tick(20_000);
    expect(calls).toHaveLength(4);
    await tick(5_000);
    expect(calls).toHaveLength(5);
    expect(calls.map(time => time - calls[0])).toEqual([0, 5_000, 15_000, 35_000, 40_000]);
    app.unmount();
    await tick(40_000); // Within overview staleTime, even after revisiting the view.
    app = render(view());
    await tick(1);
    expect(calls).toHaveLength(5);
    app.rerender(view(1)); // Manual refresh bypasses reuse and the backoff.
    await tick(1);
    expect(calls).toHaveLength(6);
    await tick(31_000);
    expect(calls).toHaveLength(6); // No extra poll of an already completed cutoff.
  } finally {
    app.unmount();
    client.clear();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  }
});

it("keeps legacy historical matches unknown without an explicit provisional amount", () => {
 render(<Tooltip.Provider><SubChannelSpendValue query={{isPending:false,isError:false,data:{...receipt,scope:"matched_requests",status:"history_limited",actual_cost_usd:null,matched_cost_usd:5,matched_attempts:3,total_attempts:3}}} /></Tooltip.Provider>);
 expect(screen.getByText("历史不完整")).toBeVisible();
 expect(screen.queryByText("≥$5.00")).toBeNull();
});

it("shows proven zero provisionally but rejects unmatched and shared-key subtotals", () => {
  const data: SubChannelSpend = {...receipt, scope: "matched_requests", status: "history_limited", actual_cost_usd: null, observed_cost_usd: 0, matched_attempts: 0, confirmed_unbilled_attempts: 1, total_attempts: 2};
  const ui = (spend: SubChannelSpend) => <Tooltip.Provider><SubChannelSpendValue query={{data: spend, isPending: false, isError: false}} /></Tooltip.Provider>;
  const view = render(ui(data));
  expect(screen.getByText("暂计 $0.00")).toBeVisible();
  view.rerender(ui({...data, confirmed_unbilled_attempts: 0}));
  expect(screen.getByText("历史不完整")).toBeVisible();
  expect(screen.queryByText(/暂计/)).toBeNull();
  view.rerender(ui({...data, scope: "sub2api_business_key"}));
  expect(screen.queryByText(/暂计/)).toBeNull();
});

it("shows current-history matches provisionally, never as a bound or complete cost", async () => {
  const data: SubChannelSpend = {
    ...receipt, scope: "matched_requests", status: "history_limited",
    actual_cost_usd: null, observed_cost_usd: 5, matched_attempts: 96,
    total_attempts: 98, missing_response_identifiers: 2,
    message: "历史账单归属证据不完整",
  };
  const ui = (spend: SubChannelSpend) => <Tooltip.Provider><SubChannelSpendValue query={{data: spend, isPending: false, isError: false}} /></Tooltip.Provider>;
  const view = render(ui(data));
  const value = screen.getByText("暂计 $5.00");
  expect(screen.getByText("历史不完整 · 匹配 96/98")).toBeVisible();
  fireEvent.focus(value.closest(".tip-target")!);
  const tip = await screen.findByRole("tooltip");
  expect(tip).toHaveTextContent("历史账单归属证据不完整");
  expect(tip).toHaveTextContent("不是完整消费或可信上下限");
  expect(tip).toHaveTextContent("可能上调或下调");
  expect(tip).not.toHaveTextContent("已核对 96");
  view.rerender(ui({...data, observed_cost_usd: 6, matched_attempts: 97}));
  expect(screen.getByText("暂计 $6.00")).toBeVisible();
  expect(screen.queryByText("暂计 $5.00")).toBeNull();
  view.rerender(ui({...data, status: "complete", actual_cost_usd: 7}));
  expect(screen.getByText("$7.00")).toBeVisible();
  expect(screen.queryByText(/暂计/)).toBeNull();
});

it.each([undefined, Number.NaN, Infinity, -1])("rejects unavailable provisional cost %s", value => {
  render(<Tooltip.Provider><SubChannelSpendValue query={{isPending: false, isError: false, data: {...receipt, scope:"matched_requests", status:"history_limited", actual_cost_usd:null, observed_cost_usd:value, matched_attempts:1}}} /></Tooltip.Provider>);
  expect(screen.getByText("历史不完整")).toBeVisible();
  expect(screen.queryByText(/暂计/)).toBeNull();
});

it("backs off deferred billing independently of transport failures", async () => {
  vi.useFakeTimers();
  const fetch = vi.fn()
    .mockImplementationOnce(async () => Response.json({code:"billing_deferred",message:"deferred"},{status:503}))
    .mockImplementationOnce(async () => new Response("unavailable",{status:503}))
    .mockImplementation(async () => Response.json({data:[]}));
  vi.stubGlobal("fetch",fetch);
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  function Deferred() {
    useScopedChannelSpend({rows:[{source_id:"s",provider:"p",model:"m",upstream_model:"m"} as import("./types").Channel],
      session:"deferral",sourceId:"s",keyId:"",model:"m",endpoint:"all",stream:"all",from:100,to:200,refresh:0,auto:false,enabled:true});
    return null;
  }
  const app = render(<QueryClientProvider client={client}><Deferred /></QueryClientProvider>);
  const tick = (ms:number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
  try {
    await tick(4999);
    expect(fetch).toHaveBeenCalledTimes(1);
    await tick(1);
    expect(fetch).toHaveBeenCalledTimes(2);
    await tick(14999);
    expect(fetch).toHaveBeenCalledTimes(2);
    await tick(1);
    expect(fetch).toHaveBeenCalledTimes(3);
  } finally {
    app.unmount(); client.clear(); vi.unstubAllGlobals(); vi.useRealTimers();
  }
});
