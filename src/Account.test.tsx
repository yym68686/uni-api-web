import { it, expect, vi } from "vitest";
import { act, fireEvent, render, screen, within, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as Tooltip from "@radix-ui/react-tooltip";
import { MotionConfig, LazyMotion, domAnimation } from "motion/react";
import App from "./App";
import { emptyStats } from "./analytics";
import { saveView } from "./preferences";
import { dateTime } from "./format";
import type { AccountBalance } from "./accountBalance";
function mount() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const app = render(
    <QueryClientProvider client={client}>
      <MotionConfig reducedMotion="always">
        <LazyMotion features={domAnimation}>
          <Tooltip.Provider>
            <App />
          </Tooltip.Provider>
        </LazyMotion>
      </MotionConfig>
    </QueryClientProvider>,
  );
  return { ...app, client };
}

it("shows the same verified site wallet on linked channels and never queries gateway key balances", async () => {
  saveView(location.origin, "channels");
  const rows = ["sub2api-group-a", "sub2api-group-b", "unlinked"].map(provider => ({
    source_id: "primary", source_name: "Fugue", provider, model: "model-a",
    upstream_model: "model-a", endpoint: "all", stream: null, eligible: true, reason: "eligible",
    stats: emptyStats(),
  }));
  const calls: string[] = [];
  let logged = false;
  let wallet: AccountBalance = { status: "ok", amount: 28.250438, checked_at: 200, provider_kind: "sub2api" };
  const writes: { path: string; body: unknown }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string, init?: RequestInit) => {
    const { pathname } = new URL(input, location.origin);
    calls.push(pathname);
    if (pathname.endsWith("/auth/me"))
      return Response.json({ enabled: true, authenticated: logged, username: logged ? "wallet-admin" : "" });
    if (pathname.endsWith("/auth/login")) {
      logged = true;
      return Response.json({ ok: true });
    }
    if (init?.method === "POST") {
      writes.push({ path: pathname, body: JSON.parse(String(init.body)) });
      if (pathname.endsWith("/accounts/site/login")) {
        wallet = { status: "ok", amount: 26.75, checked_at: 400, provider_kind: "sub2api" };
        return Response.json({ authenticated: true, queued: false });
      }
    }
    if (pathname.endsWith("/accounts/site/login"))
      return Response.json({ id: "site", name: "mysandbox", base: "https://upstream.test", email: "fixture@example.com", provider_kind: "sub2api", has_saved_password: true });
    if (pathname.endsWith("/accounts/site/credentials"))
      return Response.json({ password: "fixture-password" });
    if (pathname.endsWith("/channel-balances"))
      return Response.json({ status: "complete", keys: [
        { status: "access_denied", http_status: 403 },
        { status: "ok", amount: -5, kind: "key_quota" },
      ] });
    const body = pathname.endsWith("/sources") ? { data: [{ id: "primary", name: "Fugue", base: "https://fixture.test", has_storage: true }] }
      : pathname.endsWith("/sub2api/channels") ? {
        data: rows.slice(0, 2).map((row, i) => ({ ...row, base: "https://upstream.test", account_id: "site", group_id: i + 1, models: [row.model] })),
        labels: {}, unavailable_sources: [],
      }
      : pathname.endsWith("/accounts/site/balance") ? wallet
      : /\/(model-channels|channel-metrics|analytics)$/.test(pathname) ? { data: rows, snapshot_revision: "r1", total: { requests: 1 } }
      : { data: [], labels: {}, can_inspect_all: true, unavailable_sources: [] };
    return Response.json(body);
  }));
  const user = userEvent.setup();
  mount();
  await user.type(await screen.findByLabelText("用户名"), "admin");
  await user.type(screen.getByLabelText("密码"), "password-test");
  await user.click(screen.getByRole("button", { name: /登录/ }));
  const table = await screen.findByRole("table", {}, { timeout: 5_000 });
  await waitFor(() => expect(within(table).getAllByText("$28.2504")).toHaveLength(2));
  expect(within(table).getByText("站点账号未核验")).toBeVisible();
  expect(within(table).queryByText(/鉴权失败|额度|\$-5/)).not.toBeInTheDocument();
  expect(calls.filter(path => path.endsWith("/accounts/site/balance"))).toHaveLength(1);
  await user.click(screen.getByRole("button", { name: /查看 sub2api-group-a/ }));
  const detail = await screen.findByRole("dialog");
  expect(within(detail).getByRole("heading", { name: "站点余额" })).toBeVisible();
  expect(within(detail).getByText("$28.2504")).toBeVisible();
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("button", { name: "余额管理" }));
  const balances = await screen.findByRole("table", {}, { timeout: 5_000 });
  expect(within(balances).getAllByText("$28.2504")).toHaveLength(2);
  await user.click(screen.getByRole("button", { name: "站点钱包" }));
  const summary = screen.getByRole("region", { name: "站点钱包" });
  expect(within(summary).getByText("$28.2504")).toBeVisible();
  expect(within(summary).getByText(/关联 2 个渠道/)).toBeVisible();

  wallet = { ...wallet, status: "error" };
  await user.click(screen.getByRole("button", { name: "工具" }));
  await user.click(screen.getByRole("button", { name: "刷新已查余额" }));
  const balanceInfo = async (detail: string) => {
    const icon = await within(summary).findByRole("img", { name: "余额更新详情" });
    fireEvent.focus(icon.closest(".tip-target")!);
    await waitFor(() => expect(screen.getByRole("tooltip")).toHaveTextContent(detail));
    fireEvent.blur(icon.closest(".tip-target")!);
  };
  await balanceInfo("更新失败 · 上次余额");
  expect(within(summary).getByText("$28.2504")).toBeVisible();
  expect(calls.filter(path => path.endsWith("/accounts/site/balance"))).toHaveLength(2);
  expect(calls.some(path => path.endsWith("/channel-balances"))).toBe(false);

  wallet = { ...wallet, error_reason: "rate_limited" };
  await user.click(screen.getByRole("button", { name: "刷新已查余额" }));
  await balanceInfo("站点限流，请稍后刷新");
  expect(within(summary).queryByRole("button", { name: "重新登录站点" })).not.toBeInTheDocument();

  wallet = { ...wallet, error_reason: "verification_required" };
  await user.click(screen.getByRole("button", { name: "刷新已查余额" }));
  await balanceInfo("站点要求人机验证");
  expect(summary).toHaveTextContent(dateTime(200));
  const onBrowserMessage = (event: MessageEvent) => {
    const { channel, id, type } = event.data || {};
    if (channel !== "uni-api-browser-login-v1" || !["ping", "login"].includes(type)) return;
    window.dispatchEvent(new MessageEvent("message", {
      source: window, origin: location.origin,
      data: type === "ping" ? { channel, id, type: "ready" } : {
        channel, id, type: "result", auth: { access_token: "browser-access", refresh_token: "browser-refresh" },
      },
    }));
  };
  window.addEventListener("message", onBrowserMessage);
  try {
    await user.click(within(summary).getByRole("button", { name: "重新登录站点" }));
    const browserLogin = await screen.findByRole("button", { name: "使用浏览器登录" });
    await waitFor(() => expect(browserLogin).toBeEnabled());
    expect(screen.getByLabelText("站点地址")).toHaveAttribute("readonly");
    await user.click(browserLogin);
    expect(await within(summary).findByText("$26.75")).toBeVisible();
    expect(summary).toHaveTextContent(dateTime(400));
    expect(within(summary).queryByRole("img", { name: "余额更新详情" })).not.toBeInTheDocument();
    expect(writes).toEqual([{ path: "/analytics/v1/sub2api/accounts/site/login", body: {
      name: "mysandbox", base: "https://upstream.test", email: "fixture@example.com",
      password: "fixture-password", access_token: "browser-access", refresh_token: "browser-refresh",
    } }]);
  } finally {
    window.removeEventListener("message", onBrowserMessage);
  }
}, 15_000);

it.each([true,false])("shows the shared model fingerprint without starting a probe (summary=%s)", async (summary) => {
  const row = {source_id:"one",source_name:"One",provider:"native",model:"gemini-4-argon",upstream_model:"gemini-4-argon",engine:"gemini",endpoint:"all",stream:null,eligible:true,reason:"eligible",stats:emptyStats()};
  const fetchMock = vi.fn(async (input: string, _init?: RequestInit) => {
    const {pathname,searchParams} = new URL(input, location.origin);
    if (summary && pathname.endsWith("/model-fingerprints")) {
      const job = {account_id:"site",group_id:1,model:row.model,state:"done",revision:"site-key",updated_at_ms:500};
      return Response.json(searchParams.has("scopes")
        ? {scoped:true,read_at_ms:600,data:[{...job,result:{status:"mismatch",probability:.1,used_outputs:3,checked_at:1,prediction_name:"Other model"}}]}
        : {summary:true,supported_models:[row.model],data:[job,{...job,group_id:2}]});
    }
    const body = pathname.endsWith("/auth/me") ? {enabled:true,authenticated:true,username:"fingerprint-admin"}
      : pathname.endsWith("/sources") ? {data:[{id:"one",name:"One",base:"https://one.test",has_storage:true}]}
      : pathname.endsWith("/channel-management") ? {data:[{source_id:"one",source_name:"One",provider:"native",models:[row.model],probe_fingerprint:"current",kind:"configured",binding_status:"matched",bound_keys:[{account_id:"site",group_id:1}]}],unavailable_sources:[]}
      : pathname.endsWith("/model-fingerprints") ? {data:[{account_id:"site",group_id:1,model:row.model,state:"done",message:"",revision:"site-key",result:{status:"mismatch",probability:.1,used_outputs:3,checked_at:1,prediction_name:"Other model"}}],supported_models:[row.model]}
      : /\/(model-channels|channel-metrics|analytics)$/.test(pathname) ? {data:[row],snapshot_revision:"r1",total:{requests:1}}
      : {data:[],labels:{},can_inspect_all:true,status:"unsupported"};
    return Response.json(body);
  });
  vi.stubGlobal("fetch", fetchMock);
  const app = mount();
  // The table waits for the lazy dashboard and its session-scoped reads.
  const table = await screen.findByRole("table", {}, { timeout: 5_000 });
  const user = userEvent.setup();
  await user.click(document.querySelector<HTMLElement>(".channel-browser .workbench-disclosure:last-child summary")!);
  await user.selectOptions(screen.getByLabelText("渠道表列布局"),"quality");
  const headers = within(table).getAllByRole("columnheader");
  const quality = headers.findIndex(header => header.textContent?.includes("是否降智"));
  expect(headers[quality + 1]).toHaveTextContent("指纹");
  const status = await within(table).findByText("不匹配");
  expect(status.closest("td")).toHaveTextContent("10.0%");
  const reads = fetchMock.mock.calls.filter(([url]) => url.includes("/model-fingerprints")).map(([url]) => new URL(url, location.origin).searchParams);
  expect(reads).toHaveLength(summary ? 2 : 1);
  expect(reads[0].get("view")).toBe("observation");
  if (summary) expect(JSON.parse(reads[1].get("scopes")!)).toEqual([{account_id:"site",group_id:1,model:row.model}]);
  expect(fetchMock.mock.calls.every(([, init]) => !init?.method || init.method === "GET")).toBe(true);
  app.unmount();
});

it.each([
  ["overview", "总览", "dark"],
  ["channels", "渠道观测", "light"],
  ["sub2api", "渠道管理", "dark"],
  ["prices", "模型价格", "light"],
  ["balances", "余额管理", "dark"],
  ["sources", "设置", "light"],
  ["requests", "请求日志", "dark"],
  ["automations", "自动化", "light"],
] as const)(
  "restores the %s shell and saved theme while authentication is pending",
  async (view, label, theme) => {
    saveView(location.origin, view);
    localStorage.setItem("uni-console-theme", theme);
    document.documentElement.dataset.theme =
      theme === "dark" ? "light" : "dark";
    let resolveAuth!: (response: Response) => void;
    const auth = new Promise<Response>((resolve) => {
      resolveAuth = resolve;
    });
    const fetchMock = vi.fn(async (input: string) => {
      const { pathname } = new URL(input, location.origin);
      if (pathname.endsWith("/auth/me")) return auth;
      const body = pathname.endsWith("/sources")
        ? {
            data: [
              {
                id: "one",
                name: "One",
                base: "https://one.test",
                has_storage: true,
              },
            ],
          }
        : { data: [], labels: {}, can_inspect_all: true };
      return new Response(JSON.stringify(body));
    });
    vi.stubGlobal("fetch", fetchMock);
    const app = mount();
    expect(screen.getByRole("status", { name: "正在恢复会话" }).textContent).toBe("");
    expect(document.documentElement).toHaveAttribute("data-theme", theme);
    expect(
      app.container.querySelector('.startup-screen .sidebar [aria-current="page"]'),
    ).toHaveTextContent(label);
    expect(
      app.container.querySelector(".startup-screen .workspace > .page-loading > .spinner"),
    ).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock.mock.calls[0][0]).toContain("/auth/me");
    expect(screen.queryByRole("navigation")).not.toBeInTheDocument();
    await act(async () => {
      resolveAuth(
        new Response(
          JSON.stringify({
            enabled: true,
            authenticated: true,
            username: "admin",
          }),
        ),
      );
    });
    const navigation = within(await screen.findByRole("navigation", {name:"主导航"}));
    expect(
      navigation.getByRole("button", { name: new RegExp(`^${label}`) }),
    ).toHaveAttribute("aria-current", "page");
    expect(document.documentElement).toHaveAttribute("data-theme", theme);
    expect(
      app.container.querySelector(".startup-screen"),
    ).not.toBeInTheDocument();
  },
);

it("leaves the loading shell for login when the restored session has expired", async () => {
  saveView(location.origin, "sources");
  let resolveAuth!: (response: Response) => void;
  const auth = new Promise<Response>((resolve) => {
    resolveAuth = resolve;
  });
  const fetchMock = vi.fn(() => auth);
  vi.stubGlobal("fetch", fetchMock);
  const app = mount();
  expect(screen.getByRole("status")).toBeInTheDocument();
  await act(async () => {
    resolveAuth(
      new Response(
        JSON.stringify({ enabled: true, authenticated: false, username: "" }),
      ),
    );
  });
  await waitFor(() => expect(screen.getByLabelText("用户名")).toBeVisible());
  expect(
    app.container.querySelector(".startup-screen"),
  ).not.toBeInTheDocument();
  expect(fetchMock).toHaveBeenCalledTimes(1);
});

it.each([
  ["总览", "总览"],
  ["渠道观测", "渠道观测"],
  ["渠道管理", "渠道管理"],
  ["模型价格", "模型价格"],
  ["余额管理", "余额管理"],
  ["设置", "设置"],
])(
  "restores %s on refresh before the source request finishes",
  async (label, content) => {
    const sourceData = {
      data: [
        { id: "one", name: "One", base: "https://one.test", has_storage: true },
      ],
    };
    let sourceResponse = Promise.resolve(
      new Response(JSON.stringify(sourceData)),
    );
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: string) => {
        const { pathname } = new URL(input, location.origin);
        if (pathname.endsWith("/sources"))
          return (await sourceResponse).clone();
        const body = pathname.endsWith("/auth/me")
          ? { enabled: true, authenticated: true, username: "admin" }
          : { data: [], labels: {}, can_inspect_all: true };
        return new Response(JSON.stringify(body));
      }),
    );
    const user = userEvent.setup();
    const first = mount();
    await screen.findByRole("heading", { name: "渠道观测" });
    const navigation = within(screen.getByRole("navigation", {name:"主导航"}));
    await user.click(navigation.getByRole("button", { name: /^总览/ }));
    await user.click(
      navigation.getByRole("button", { name: new RegExp(`^${label}`) }),
    );
    const assertContent = () => within(screen.getByRole("main")).getByRole("heading", { name: content });
    await waitFor(() => expect(assertContent()).toBeVisible());
    first.unmount();

    let resolveSources!: (response: Response) => void;
    sourceResponse = new Promise((resolve) => {
      resolveSources = resolve;
    });
    const restored = mount();
    const restoredNavigation = within(await screen.findByRole("navigation", {name:"主导航"}));
    expect(
      restoredNavigation.getByRole("button", { name: new RegExp(`^${label}`) }),
    ).toHaveAttribute("aria-current", "page");
    expect(assertContent()).toBeInTheDocument();
    await act(async () => {
      resolveSources(new Response(JSON.stringify(sourceData)));
    });
    await waitFor(() =>
      expect(restored.client.getQueryState(["sources", "admin"])?.status).toBe(
        "success",
      ),
    );
    expect(
      restoredNavigation.getByRole("button", { name: new RegExp(`^${label}`) }),
    ).toHaveAttribute("aria-current", "page");
    await waitFor(() =>
      expect(assertContent()).toBeVisible(),
    );
  },
);

it.each(["configured", "empty", "failed"] as const)(
  "keeps observation visible while sources load, then handles a %s response",
  async (result) => {
    let sourceReads = 0;
    let resolveSources!: (response: Response) => void;
    const sources = new Promise<Response>((resolve) => {
      resolveSources = resolve;
    });
    const row = {
      source_id: "one",
      source_name: "One",
      provider: "channel-one",
      model: "model-a",
      upstream_model: "model-a",
      endpoint: "all",
      stream: null,
      eligible: true,
      reason: "eligible",
      stats: emptyStats(),
    };
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: string) => {
        const { pathname } = new URL(input, location.origin);
        if (pathname.endsWith("/sources")) {
          sourceReads++;
          // A retry gets a fresh body even when both responses are 503.
          return (await sources).clone();
        }
        const body = pathname.endsWith("/auth/me")
          ? { enabled: true, authenticated: true, username: "admin" }
          : pathname.endsWith("/api-keys")
            ? { can_inspect_all: true, data: [] }
            : /\/(model-channels|channel-metrics|analytics)$/.test(pathname)
              ? { data: [row], snapshot_revision: "1", total: { requests: 0 } }
              : { data: [], labels: {}, status: "unsupported" };
        return new Response(JSON.stringify(body));
      }),
    );
    mount();
    await screen.findByRole("status", {name:"加载渠道"});
    expect(screen.getByRole("heading", { name: "渠道观测" })).toBeVisible();
    expect(
      screen.queryByRole("heading", { name: "uni-api 来源" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByText(/还没有来源/)).not.toBeInTheDocument();

    await act(async () => {
      resolveSources(
        result === "failed"
          ? new Response("来源服务暂不可用", { status: 503 })
          : new Response(
              JSON.stringify({
                data:
                  result === "empty"
                    ? []
                    : [
                        {
                          id: "one",
                          name: "One",
                          base: "https://one.test",
                          has_storage: true,
                        },
                      ],
              }),
            ),
      );
    });
    if (result === "empty") {
      expect(await screen.findByText(/还没有来源/)).toBeVisible();
      expect(screen.getByRole("button", { name: "添加来源" })).toBeEnabled();
    } else {
      if (result === "configured") {
        expect(await screen.findByRole("table")).toBeVisible();
        expect(screen.getByText("channel-one")).toBeVisible();
        expect(screen.queryByLabelText("加载渠道")).not.toBeInTheDocument();
      } else {
        expect(await screen.findByRole("alert", {}, { timeout: 3000 })).toHaveTextContent("来源服务暂不可用");
        expect(sourceReads).toBe(2);
        expect(screen.getByRole("table")).toBeVisible();
        expect(screen.getByText("channel-one")).toBeVisible();
      }
      expect(
        screen.queryByRole("heading", { name: "uni-api 来源" }),
      ).not.toBeInTheDocument();
      expect(screen.queryByText(/还没有来源/)).not.toBeInTheDocument();
    }
  },
);

it("uses account login, restores a cookie session and scopes same-name channels by source", async () => {
  let logged = false;
  const calls: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      const url = new URL(input, location.origin);
      calls.push(url.pathname + url.search);
      expect(
        (init?.headers as Record<string, string>)?.Authorization,
      ).toBeUndefined();
      let body: any = {};
      const selected =
        url.pathname.includes("/sources/one/") ||
        url.searchParams.get("source_id") === "one";
      const rows = (selected ? ["one"] : ["one", "two"]).map(
        (source_id, i) => ({
          source_id,
          source_name: source_id,
          provider: "shared",
          model: "model-a",
          upstream_model: "model-a",
          endpoint: "all",
          stream: null,
          eligible: true,
          reason: "eligible",
          stats: {
            ...emptyStats(),
            success: i + 1,
            success_rate_denominator: i + 1,
          },
        }),
      );
      if (url.pathname.endsWith("/auth/me"))
        body = {
          enabled: true,
          authenticated: logged,
          username: logged ? "admin" : "",
        };
      else if (url.pathname.endsWith("/auth/login")) {
        logged = true;
        body = { ok: true };
      } else if (url.pathname.endsWith("/auth/logout")) {
        logged = false;
        body = { ok: true };
      } else if (url.pathname.endsWith("/sources"))
        body = {
          data: [
            {
              id: "one",
              name: "One",
              base: "https://one.test",
              has_storage: true,
            },
            {
              id: "two",
              name: "Two",
              base: "https://two.test",
              has_storage: true,
            },
          ],
        };
      else if (url.pathname.endsWith("channel-checks")) body = { data: [] };
      else if (url.pathname.endsWith("api-keys"))
        body = { can_inspect_all: true, data: [] };
      else if (url.pathname.endsWith("channel-balances"))
        body = { status: "unsupported", provider: "shared" };
      else if (url.pathname.endsWith("analytics"))
        body = {
          data: rows,
          total: { requests: 3 },
          models: [],
          coverage: "available_history",
        };
      else body = { data: rows, snapshot_revision: "1" };
      return new Response(JSON.stringify(body));
    }),
  );
  const user = userEvent.setup();
  const first = mount();
  await user.type(await screen.findByLabelText("用户名"), "admin");
  await user.type(screen.getByLabelText("密码"), "password-test");
  await user.click(screen.getByRole("button", { name: /登录/ }));
  const table = await screen.findByRole("table");
  expect(within(table).getAllByRole("row")).toHaveLength(3);
  expect(screen.getByLabelText("uni-api 来源")).toHaveValue("");
  await user.selectOptions(screen.getByLabelText("uni-api 来源"), "one");
  await waitFor(() =>
    expect(within(screen.getByRole("table")).getAllByRole("row")).toHaveLength(
      2,
    ),
  );
  expect(calls.some((x) => x.includes("source_id=one"))).toBe(true);
  first.unmount();
  mount();
  await screen.findByRole("table");
  expect(screen.queryByLabelText("密码")).toBeNull();
  await user.click(screen.getByRole("button", { name: "退出登录" }));
  await screen.findByLabelText("用户名");
  expect(logged).toBe(false);
});
it("does not downgrade authentication on a network error", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => {
      throw new TypeError("network");
    }),
  );
  mount();
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "账户服务暂不可用",
  );
  expect(screen.queryByLabelText(/访问密钥/)).toBeNull();
});

it("shows zero attempts for an idle selected key while shared channels have traffic from another key", async () => {
  const calls: URL[] = [];
  const channel = (provider: string) => ({
    source_id: "primary",
    source_name: "Fugue",
    provider,
    model: "gpt-6-astra",
    upstream_model: "gpt-6-astra",
    endpoint: "all",
    stream: null,
    eligible: true,
    reason: "eligible",
    stats: emptyStats(),
  });
  const catalog = [channel("self-channel"), channel("business-channel")];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string) => {
      const url = new URL(input, location.origin);
      calls.push(url);
      let body: unknown;
      if (url.pathname.endsWith("/auth/me"))
        body = { enabled: true, authenticated: true, username: "admin" };
      else if (url.pathname.endsWith("/sources"))
        body = {
          data: [
            {
              id: "primary",
              name: "Fugue",
              base: "https://gateway.example",
              has_storage: true,
            },
          ],
        };
      else if (url.pathname.endsWith("/api-keys"))
        body = {
          can_inspect_all: true,
          data: [
            {
              key_id: "primary::key-business",
              position: 1,
              prefix: "business",
            },
            { key_id: "primary::key-2b", position: 2, prefix: "2b" },
          ],
        };
      else if (url.pathname.endsWith("/model-channels"))
        body = { data: catalog, snapshot_revision: "1" };
      else if (url.pathname.endsWith("/channel-metrics"))
        body = {
          data: catalog.map((row) => ({
            ...row,
            stats: { ...emptyStats(), inflight: 9 },
          })),
          generated_at: 1800000000,
        };
      else if (url.pathname.endsWith("/analytics")) {
        const idle = url.searchParams.get("key_id") === "key-2b";
        body = {
          data: idle
            ? []
            : [
                {
                  ...catalog[1],
                  stats: {
                    ...emptyStats(),
                    success: 7,
                    success_rate_denominator: 7,
                    success_rate: 1,
                    input_tokens: 100,
                    output_tokens: 20,
                    usage_samples: 7,
                    estimated_cost_usd: 5,
                  },
                },
              ],
          total: { requests: idle ? 0 : 7, attempts: idle ? 0 : 7 },
          models: [],
          coverage: "available_history",
        };
      } else if (url.pathname.endsWith("/channel-balances"))
        body = { status: "unsupported" };
      else body = { data: [], labels: {}, unavailable_sources: [] };
      return new Response(JSON.stringify(body));
    }),
  );
  mount();
  const user = userEvent.setup();
  const business = () =>
    screen.getByText("business-channel", { selector: "strong" }).closest("tr")!;
  const metric = (name: string) => {
    const headers = screen.getAllByRole("columnheader");
    const index = headers.findIndex(header => header.textContent?.trim() === name);
    expect(index).toBeGreaterThanOrEqual(0);
    return within(business()).getAllByRole("cell")[index];
  };
  await screen.findByText("business-channel");
  await user.click(document.querySelector<HTMLElement>(".channel-browser .workbench-disclosure:last-child summary")!);
  await user.selectOptions(screen.getByLabelText("渠道表列布局"),"all");
  await waitFor(() =>
    expect(metric("尝试数")).toHaveTextContent(/^7$/),
  );
  await user.selectOptions(
    screen.getByLabelText("API key 筛选"),
    "primary::key-2b",
  );
  await waitFor(() =>
    expect(metric("尝试数")).toHaveTextContent(/^0$/),
  );
  expect(metric("尝试成功率")).toHaveTextContent("无样本");
  expect(metric("Token / 缓存率")).not.toHaveTextContent("120");
  expect(metric("估算消费")).not.toHaveTextContent("5.00");
  expect(
    screen.getByRole("columnheader", { name: "渠道总并发" }),
  ).toBeVisible();
  expect(metric("渠道总并发")).toHaveTextContent(/^9$/);
  expect(
    screen.getByRole("columnheader", { name: "渠道实际消费" }),
  ).toBeVisible();
  expect(
    calls.some(
      (u) =>
        u.pathname.endsWith("/analytics") &&
        u.searchParams.get("source_id") === "primary" &&
        u.searchParams.get("key_id") === "key-2b",
    ),
  ).toBe(true);
  await user.click(screen.getByRole("button", { name: "工具" }));
  await user.click(screen.getByRole("button", { name: "查看趋势" }));
  await waitFor(() =>
    expect(
      calls.some(
        (u) =>
          u.searchParams.get("timeseries") === "true" &&
          u.searchParams.get("key_id") === "key-2b",
      ),
    ).toBe(true),
  );
  await user.selectOptions(screen.getByLabelText("API key 筛选"), "");
  await waitFor(() =>
    expect(metric("尝试数")).toHaveTextContent(/^7$/),
  );
});

it("shows 24h balance deductions and profit with inactive models, model filtering and query failures", async () => {
  saveView(location.origin, "balances");
  const rows=["active-a","active-b","retry","idle"].map(model=>({source_id:"primary",source_name:"Fugue",provider:"balance-test",model,upstream_model:model,endpoint:"all",stream:null,position:1,eligible:true,reason:"eligible",stats:emptyStats()}));
  let fail=false;
  const calls:URL[]=[];
  vi.stubGlobal("fetch",vi.fn(async(input:string)=>{
    const url=new URL(input,location.origin);calls.push(url);
    let body:unknown={data:[],labels:{},unavailable_sources:[]};
    if(url.pathname.endsWith("/auth/me"))body={enabled:true,authenticated:true,username:"balance-admin"};
    else if(url.pathname.endsWith("/sources"))body={data:[{id:"primary",name:"Fugue",base:"https://fixture.test",has_storage:true}]};
    else if(url.pathname.endsWith("/api-keys"))body={can_inspect_all:true,data:[{key_id:"primary::business",source_id:"primary",position:1,prefix:"masked"}]};
    else if(url.pathname.endsWith("/model-channels"))body={data:[...rows,{...rows[0],endpoint:"/v1/responses",position:2}],snapshot_revision:"1"};
    else if(url.pathname.endsWith("/analytics"))body={data:rows.map((row,i)=>({...row,stats:i===3?emptyStats():{
      ...emptyStats(),started:1,requests:i===2?0:1,success:i===2?0:1,failed:i===2?1:0,
      usage_samples:1,estimated_cost_usd:(i+1)*100,sale_percent:2.5,
    }})),total:{requests:2},from:100,to:url.searchParams.get("range")==="24h"?86500:1000,coverage:"full",generated_at:86500};
    else if(url.pathname.endsWith("/channel-spend")){
      if(fail)return new Response("账单核对失败",{status:503});
      const model=url.searchParams.get("model");
      body={data:rows.slice(0,3).filter(row=>!model||row.model===model).map(row=>({...row,status:"complete",scope:"matched_requests",actual_cost_usd:rows.indexOf(row)+2,from:100,to:86500}))};
    }else if(url.pathname.endsWith("/channel-balances"))body={status:"unsupported"};
    return Response.json(body);
  }));
  const {client}=mount();const user=userEvent.setup();
  await screen.findByRole("button",{name:"balance-test"});
  await user.click(document.querySelector<HTMLElement>(".channel-browser .workbench-disclosure:last-child summary")!);
  await user.click(screen.getByRole("button", {name:"显示"}));
  await user.click(screen.getByRole("checkbox",{name:"性能与费用列"}));
  await user.selectOptions(screen.getByLabelText("时间范围筛选"),"24h");
  const cells=()=>within(screen.getByRole("button",{name:"balance-test"}).closest("tr")!).getAllByRole("cell");
  await waitFor(()=>expect(cells()[6]).toHaveTextContent("$9.00"));
  expect(cells()[7]).toHaveTextContent("¥42.75");
  expect(calls.filter(u=>u.pathname.endsWith("/channel-spend")).at(-1)?.searchParams.get("to")).toBe("86500");
  await user.selectOptions(screen.getByLabelText("模型筛选"),"active-b");
  await waitFor(()=>expect(cells()[6]).toHaveTextContent("$3.00"));
  expect(cells()[7]).toHaveTextContent("¥31.50");
  await user.selectOptions(screen.getByLabelText("模型筛选"),"retry");
  await waitFor(()=>expect(cells()[6]).toHaveTextContent("$4.00"));
  expect(cells()[7]).toHaveTextContent("¥-4.00");
  fail=true;
  client.removeQueries({queryKey:["channel-spend"]});
  await user.selectOptions(screen.getByLabelText("模型筛选"),"active-a");
  await waitFor(()=>expect(cells()[6]).toHaveTextContent("查询失败"));
  expect(cells()[7]).toHaveTextContent("—");
});

it("starts independent observation reads before sources, keys or catalog resolve", async()=>{
 const calls:string[]=[];
 vi.stubGlobal("fetch",vi.fn(async(input:string)=>{
  const path=new URL(input,location.origin).pathname;calls.push(path);
  if(path.endsWith('/auth/me'))return Response.json({enabled:true,authenticated:true,username:'parallel-admin'});
  return new Promise<Response>(()=>{});
 }));
 saveView(location.origin,'channels');mount();
 await waitFor(()=>expect(calls.some(path=>path.endsWith('/analytics'))).toBe(true));
 for(const suffix of ['/sources','/api-keys','/model-channels','/channel-metrics','/key-request-stats'])expect(calls.some(path=>path.endsWith(suffix))).toBe(true);
 expect(screen.getByLabelText('加载渠道')).toBeVisible();
});

it("invalidates failed or missing live readings and refreshes when the model changes", async () => {
  const rows = ["a", "b"].map(source => ({
    source_id: source, source_name: source, provider: "shared", model: "model-x",
    upstream_model: "x", endpoint: "all", stream: null, eligible: true, reason: "eligible",
    stats: emptyStats(),
  }));
  const models: (string | null)[] = [];
  let mode = "ok";
  vi.stubGlobal("fetch", vi.fn(async (input: string) => {
    const { pathname, searchParams } = new URL(input, location.origin);
    if (pathname.endsWith("/auth/me")) return Response.json({enabled:true, authenticated:true, username:"live-admin"});
    if (pathname.endsWith("/sources")) return Response.json({data:rows.map(r => ({
      id:r.source_id, name:r.source_name, base:"https://fixture.test", has_storage:true,
    }))});
    if (pathname.endsWith("/channel-metrics")) {
      models.push(searchParams.get("model"));
      if (mode === "failed") return new Response("unavailable", {status:502});
      const data = rows.map((row, i) => ({...row, stats:{...row.stats, inflight:i ? 3 : 0}}));
      if (mode === "partial") return Response.json({data:data.slice(0,1), unavailable_sources:["b"]});
      if (mode === "extra") return Response.json({data:[...data, {...data[1],provider:"removed"}]});
      return Response.json({data});
    }
    if (/\/(model-channels|analytics)$/.test(pathname)) return Response.json({data:rows, total:{requests:0}, snapshot_revision:"r"});
    return Response.json({data:[], labels:{}, unavailable_sources:[], can_inspect_all:true});
  }));
  saveView(location.origin, "channels");
  const {client, container} = mount();
  const readings = () => Array.from(container.querySelectorAll("td.observation-inflight"), td => td.textContent).sort();
  const refetch = () => act(async () => { await client.refetchQueries({queryKey:["live-metrics"], type:"active"}); });
  await waitFor(() => expect(readings()).toEqual(["0", "3"]));
  mode = "failed";
  await refetch();
  await waitFor(() => expect(readings()).toEqual(["—", "—"]));
  expect(screen.getByText(/实时并发读取失败/)).toBeInTheDocument();
  mode = "partial";
  await refetch();
  await waitFor(() => expect(readings()).toEqual(["0", "—"]));
  expect(screen.getByText(/部分来源的实时并发暂不可用/)).toBeInTheDocument();
  mode = "ok";
  await userEvent.setup().selectOptions(screen.getByLabelText("模型筛选"), "model-x");
  await waitFor(() => expect(readings()).toEqual(["0", "3"]));
  expect(models.at(-1)).toBe("model-x");
  expect(screen.queryByText(/部分来源的实时并发暂不可用/)).not.toBeInTheDocument();
  await userEvent.setup().click(screen.getByRole("button", {name:"总览"}));
  const total = () => screen.getByText("渠道总并发").closest(".metric-card")!.querySelector(".metric-card-number");
  await waitFor(() => expect(total()).toHaveTextContent(/^3$/));
  mode = "extra";
  await refetch();
  await waitFor(() => expect(total()).toHaveTextContent(/^—$/));
  mode = "failed";
  await refetch();
  await waitFor(() => expect(container.querySelector(".overview-channels")).not.toHaveTextContent("3"));
});

it("restores only verified channel history after authentication and directory validation", async()=>{
 const row={source_id:'one',source_name:'One',provider:'cached-channel',model:'gpt-6-astra',upstream_model:'gpt-6-astra',endpoint:'all',stream:null,eligible:true,reason:'eligible',stats:{...emptyStats(),success:7,started:7,success_rate:1,success_rate_denominator:7}};
 let delayed=false;
 let authorize!: (value:Response)=>void;
 const pendingDirectory=new Promise<Response>(resolve=>{authorize=resolve});
 const fetcher=vi.fn(async(input:string)=>{
  const path=new URL(input,location.origin).pathname;
  if(path.endsWith('/auth/me'))return Response.json({enabled:true,authenticated:true,username:'snapshot-admin'});
  if(delayed && path.endsWith('/api-keys'))return pendingDirectory;
  if(delayed && !path.endsWith('/sources'))return new Promise<Response>(()=>{});
  if(path.endsWith('/sources'))return Response.json({data:[{id:'one',name:'One',base:'https://one.test',has_storage:true}]});
  if(path.endsWith('/api-keys'))return Response.json({can_inspect_all:true,data:[],snapshot_revision:'r1'});
  if(path.endsWith('/key-request-stats'))return Response.json({data:[],total:{requests:7,success:7,failed:0,success_rate:1}});
  if(path.endsWith('/channel-metrics'))return Response.json({data:[{...row,stats:{...row.stats,inflight:325}}]});
  if(/\/(model-channels|channel-metrics|analytics)$/.test(path))return Response.json({data:[row],snapshot_revision:'r1',total:{requests:7},channel_spend:[],from:1,to:2});
  if(path.endsWith('/channel-balances'))return Response.json({status:'complete',keys:[{kind:'wallet',status:'ok',amount:20,currency:'USD'}]});
  return Response.json({data:[],labels:{},unavailable_sources:[],unavailable_keys:[]});
 });
 vi.stubGlobal('fetch',fetcher);saveView(location.origin,'channels');
 const first=mount();
 await waitFor(()=>expect(first.container.querySelector('[data-channel-data-state="complete"]')).toBeInTheDocument());
 expect(first.container.querySelector('td.observation-inflight')).toHaveTextContent(/^325$/);
 await waitFor(()=>expect(Object.keys(localStorage).some(k=>k.startsWith('uni-console-dashboard:'))).toBe(true));
 first.unmount();first.client.clear();delayed=true;fetcher.mockClear();
 const second=mount();
 await waitFor(()=>expect(fetcher.mock.calls.some(([url])=>url.includes('/api-keys'))).toBe(true));
 expect(screen.queryByText('cached-channel')).not.toBeInTheDocument();
 authorize(Response.json({can_inspect_all:true,data:[],snapshot_revision:'r1'}));
 await screen.findByText('cached-channel');
 expect(second.container.querySelector('[data-channel-data-state="complete"]')).not.toBeInTheDocument();
 expect(second.client.getQueriesData({queryKey:["metrics"]}).every(([,entry])=>!entry)).toBe(true);
 expect(fetcher.mock.calls.some(([url])=>/channel-spend|model-fingerprints|channel-checks|quality-summary/.test(url))).toBe(false);
 expect(second.container.querySelector('td.observation-inflight')).toHaveTextContent(/^—$/);
 expect(screen.queryByLabelText('加载渠道')).not.toBeInTheDocument();
 expect(screen.queryByLabelText('加载统计指标')).not.toBeInTheDocument();
 expect(screen.getByText(/上次读取于/)).toHaveTextContent('正在更新');
 expect(fetcher.mock.calls.some(([url])=>url.includes('/v1/analytics?'))).toBe(true);
});
