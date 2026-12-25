import { expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ChannelOptimization } from "./ChannelOptimization";
import { optimizationTierChanges } from "./channelOptimizationTiers";
import {
  existingProtocolFixture,
  fingerprintOptimizationFixture,
  firstImportFixture,
  optimizationFixture,
  modelCheck,
  protocolSwitchFixture,
} from "./channelOptimization.test-data";

function mockOptimizationWrites(write: (url: string, init?: RequestInit) => unknown) {
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) =>
    url.endsWith("/route-groups") ? Promise.resolve(Response.json({ groups: [], keys: [] })) : write(url, init),
  );
}

it("explains an existing route with a different upstream without offering changes based on site probes", async () => {
  const snapshot = optimizationFixture();
  snapshot.imports.data[0].site_address_mismatch = true;
  snapshot.accounts[0].targets[0].models![0] = modelCheck("old", "error");
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelOptimization snapshot={() => snapshot} />
    </QueryClientProvider>,
  );

  await user.click(screen.getByRole("button", { name: "优化渠道模型" }));
  const dialog = within(screen.getByRole("dialog", { name: "优化渠道模型" }));
  expect(dialog.getByText(/Site-0.1 · Fugue · Key 1：已接入。路由上游与站点账号地址无法匹配/)).toBeVisible();
  expect(dialog.queryByRole("checkbox", { name: /^新增 new|^取消 old/ })).not.toBeInTheDocument();
  expect(dialog.getByRole("button", { name: "一键应用优化" })).toBeDisabled();
});

it("cancels a pending first-import preview and ignores its response after reopening", async () => {
  let finish!: (value: ReturnType<typeof firstImportFixture>) => void;
  const pending = new Promise<ReturnType<typeof firstImportFixture>>(resolve => { finish = resolve; });
  const cancelRead = vi.fn();
  const user = userEvent.setup();
  mockOptimizationWrites(vi.fn());
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelOptimization preserveRoutes cancelRead={cancelRead}
        snapshot={(include) => include ? pending : optimizationFixture()} />
    </QueryClientProvider>,
  );
  const open = () => user.click(screen.getByRole("button", { name: "优化渠道模型" }));
  await open();
  await user.click(screen.getByRole("checkbox", { name: "首次接入新渠道" }));
  expect(screen.getByText(/正在读取首次接入候选/)).toBeVisible();
  await user.click(screen.getByRole("button", { name: "取消" }));
  expect(cancelRead).toHaveBeenCalledOnce();
  await open();
  await act(async () => finish(firstImportFixture()));
  expect(screen.getByRole("checkbox", { name: "首次接入新渠道" })).not.toBeChecked();
  expect(screen.getByText(/分析当前筛选的全部 1 个渠道/)).toBeVisible();
  expect(screen.queryByRole("combobox")).toBeNull();
});

it.each(["success", "failure", "rejected", "incomplete", "rate-limited"])(
  "applies first imports to the reviewed Key and handles a %s receipt",
  async (outcome) => {
    const initial = optimizationFixture();
    const expanded = firstImportFixture();
    const snapshot = vi.fn((include?: boolean) =>
      include ? expanded : initial,
    );
    const longError = "首次接入被拒绝 " + "长错误".repeat(90);
    const write = vi.fn(async (_url: string, _init?: RequestInit) =>
      outcome === "failure"
        ? new Response(longError, { status: 409 })
        : outcome === "rejected"
          ? Response.json({ code: "optimization_first_import_not_submitted", message: longError }, { status: 409 })
          : Response.json({
            revision: "r2",
            first_imports: outcome === "success" ? 2 : 1,
            ...(outcome === "rate-limited" && { skipped_first_imports: [
              { account_id: "a", group_id: 2, reason: "rate_limited" },
            ] }),
          }),
    );
    const directory = { groups: [], keys: [
      { id: "key", name: "0-0" }, { id: "other", name: "gemini2b" },
    ] };
    vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) =>
      url.endsWith("/route-groups") ? Response.json(directory) : write(url, init),
    ));
    try {
      const user = userEvent.setup();
      const queryClient = new QueryClient();
      render(
        <QueryClientProvider client={queryClient}>
          <div data-testid="toolbar">
            <ChannelOptimization snapshot={snapshot} />
          </div>
          <table data-testid="channels">
            <tbody>
              <tr>
                <td>Site</td>
              </tr>
            </tbody>
          </table>
        </QueryClientProvider>,
      );
      await user.click(screen.getByRole("button", { name: "优化渠道模型" }));
      const dialog = within(
        screen.getByRole("dialog", { name: "优化渠道模型" }),
      );
      const first = dialog.getByRole("checkbox", { name: "首次接入新渠道" });
      expect(first).not.toBeChecked();
      expect(dialog.queryByRole("combobox")).not.toBeInTheDocument();
      await user.click(first);
      const key = dialog.getByRole("combobox", { name: "来源和 Key" });
      expect(key).toHaveValue("");
      expect(
        dialog.queryByRole("checkbox", { name: /首次接入 gemini/ }),
      ).not.toBeInTheDocument();
      await user.selectOptions(
        key,
        await dialog.findByRole("option", { name: /0-0/ }),
      );
      await user.click(
        dialog.getByRole("checkbox", { name: /首次接入 gemini.*Gemini NX/ }),
      );
      await user.selectOptions(
        key,
        dialog.getByRole("option", { name: /gemini2b/ }),
      );
      expect(
        dialog.getByRole("button", { name: "一键应用优化" }),
      ).toBeDisabled();
      const skipped = dialog.getByText(/Gemini NX.*已跳过.*incomplete/);
      expect(skipped).not.toBeVisible();
      await user.click(dialog.getByText(/首次接入跳过说明/));
      expect(skipped).toBeVisible();
      await user.click(
        dialog.getByRole("checkbox", { name: "选择全部优化变更" }),
      );
      act(() => {
        queryClient.setQueryData(["route-groups", "s"], { ...directory, keys: [
          directory.keys[0], { id: "other", name: "gemini2b 已重命名" },
        ] });
      });
      expect(key).toHaveValue(JSON.stringify(["s", "other"]));
      expect(await dialog.findByRole("option", { name: /gemini2b 已重命名/ })).toBeVisible();
      expect(dialog.getByRole("checkbox", { name: /选择 Fugue gemini2b 已重命名 .*Gemini NX 的优化变更/ })).toBeChecked();
      expect(write).not.toHaveBeenCalled();
      await user.click(dialog.getByRole("button", { name: "一键应用优化" }));
      if (outcome === "success") {
        await waitFor(() =>
          expect(dialog.getAllByText("已应用")).toHaveLength(3),
        );
      } else if (outcome === "rate-limited") {
        expect(await dialog.findByText("已跳过：站点限流")).toBeVisible();
        expect(dialog.getAllByText("已应用")).toHaveLength(2);
      } else {
        const alert = await dialog.findByRole("alert");
        expect(alert).toHaveTextContent(outcome === "incomplete" ? "首次接入未收到完整回执" : longError);
        expect(alert).toHaveTextContent(outcome === "rejected" ? "本批次未提交路由变更" : "本批次优化未确认");
        expect(dialog.queryByText("已应用", { exact: true })).not.toBeInTheDocument();
      }
      expect(screen.getByTestId("toolbar")).toHaveTextContent(/^优化$/);
      expect(screen.getByTestId("channels")).toHaveTextContent(/^Site$/);
      expect(
        dialog.getByRole("button", { name: "一键应用优化" }),
      ).toBeDisabled();
      expect(JSON.parse(String(write.mock.calls[0][1]?.body))).toMatchObject({
        revision: "r1",
        part: "optimize_import",
        first_import_key: "other",
        first_imports: [
          {
            account_id: "a",
            group_id: 2,
            models: { "gemini-4-hydrogen": "gemini" },
          },
          {
            account_id: "a",
            group_id: 3,
            models: { "gemini-4-hydrogen": "gemini" },
          },
        ],
        targets: [
          {
            api_key_id: "key",
            provider: "p",
            models: { old: "old", new: "new" },
          },
        ],
      });
      expect(write).toHaveBeenCalledTimes(1);
      expect(snapshot.mock.calls).toEqual([[], [true]]);
      await user.click(dialog.getByRole("button", { name: "完成" }));
      await user.click(screen.getByRole("button", { name: "优化渠道模型" }));
      expect(
        screen.getByRole("checkbox", { name: "首次接入新渠道" }),
      ).not.toBeChecked();
    } finally {
      vi.unstubAllGlobals();
    }
  },
);

it("keeps the fingerprint mismatch out of route mutations", async () => {
  const user = userEvent.setup();
  render(<QueryClientProvider client={new QueryClient()}>
    <ChannelOptimization snapshot={fingerprintOptimizationFixture} />
  </QueryClientProvider>);
  await user.click(screen.getByRole("button", {name:"优化渠道模型"}));
  expect(screen.queryByRole("checkbox", {name:/取消 old/})).not.toBeInTheDocument();
});

it("shows the two protocols and applies only the selected existing model's switch", async () => {
  const snapshot = protocolSwitchFixture("existing");
  const fetch = vi.fn(async (_url: string, _init?: RequestInit) =>
    Response.json({ revision: "r2", protocol_moves: 1 }),
  );
  mockOptimizationWrites(fetch);
  try {
    const user = userEvent.setup();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelOptimization snapshot={() => snapshot} />
      </QueryClientProvider>,
    );
    await user.click(screen.getByRole("button", { name: "优化渠道模型" }));
    const change = screen.getByRole("checkbox", {
      name: "切换协议 gpt-6.2-sol · Fugue Key 1 kedaya-0.11",
    });
    const row = within(change.closest("label")!);
    expect(row.getByText(/Claude Messages.*→.*Responses/)).toBeVisible();
    expect(row.getByText(/目标接入：kedaya Responses/)).toBeVisible();
    await user.click(change);
    expect(screen.getByText("已选 1 项变更")).toBeVisible();
    expect(fetch).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "一键应用优化" }));
    await screen.findByText("已应用");
    const body = JSON.parse(String(fetch.mock.calls[0][1]?.body));
    expect(body.part).toBe("optimize_protocol");
    expect(body.protocol_moves).toHaveLength(1);
    expect(
      body.targets.find(
        (target: { provider: string }) => target.provider === "p--messages",
      ).models["sol-alias"],
    ).toBe("gpt-6.2-sol");
  } finally {
    vi.unstubAllGlobals();
  }
});

it("lets kedaya be selected from the original card and applies only to its existing Responses binding", async () => {
  const snapshot = existingProtocolFixture();
  const fetch = vi.fn(async (_url: string, _init?: RequestInit) =>
    Response.json({ revision: "r2" }),
  );
  mockOptimizationWrites(fetch);
  try {
    const user = userEvent.setup();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelOptimization snapshot={() => snapshot} />
      </QueryClientProvider>,
    );
    await user.click(screen.getByRole("button", { name: "优化渠道模型" }));
    expect(
      screen.getByText(
        "目标接入：kedaya Responses · Responses / Codex · codex",
      ),
    ).toBeVisible();
    const add = screen.getByRole("checkbox", {
      name: "新增 gpt-6.2-sol · Fugue Key 1 kedaya-0.11",
    });
    expect(add).toBeEnabled();
    await user.click(add);
    expect(add).toBeChecked();
    expect(screen.getByText("已选 1 项变更")).toBeVisible();
    await user.click(
      screen.getByRole("checkbox", { name: "选择全部优化变更" }),
    );
    expect(add).not.toBeChecked();
    await user.click(
      screen.getByRole("checkbox", { name: "选择全部优化变更" }),
    );
    expect(add).toBeChecked();
    expect(screen.getByText("已选 1 项变更")).toBeVisible();
    expect(fetch).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "一键应用优化" }));
    await screen.findByText("已应用");
    expect(fetch).toHaveBeenCalledTimes(1);
    const body = JSON.parse(String(fetch.mock.calls[0][1]?.body));
    expect(body.targets).toEqual([
      {
        api_key_id: "key",
        provider: "p",
        account_id: "a",
        group_id: 1,
        current: { "kept-alias": "kept-upstream" },
        models: { "kept-alias": "kept-upstream", "gpt-6.2-sol": "gpt-6.2-sol" },
        positions: { "kept-alias": 2, "gpt-6.2-sol": 2 },
      },
    ]);
  } finally {
    vi.unstubAllGlobals();
  }
});

it("keeps the toolbar unchanged on a long read error and retries from a dialog", async () => {
  const error = "数据读取超时。（请求编号：" + "x".repeat(200) + "）";
  const snapshot = vi
    .fn()
    .mockRejectedValueOnce(new Error(error))
    .mockResolvedValueOnce(optimizationFixture());
  render(
    <QueryClientProvider client={new QueryClient()}>
      <div data-testid="toolbar">
        <ChannelOptimization snapshot={snapshot} />
      </div>
    </QueryClientProvider>,
  );
  const user = userEvent.setup();
  const toolbar = screen.getByTestId("toolbar");
  const button = screen.getByRole("button", { name: "优化渠道模型" });
  await user.click(button);
  const failure = await screen.findByRole("dialog", {
    name: "优化预览读取失败",
  });
  expect(within(failure).getByRole("alert")).toHaveTextContent(error);
  expect(toolbar.children).toHaveLength(1);
  expect(toolbar.firstElementChild).toBe(button);
  expect(toolbar).toHaveTextContent(/^优化$/);
  await user.click(within(failure).getByRole("button", { name: "重新读取" }));
  expect(
    await screen.findByRole("dialog", { name: "优化渠道模型" }),
  ).toBeVisible();
  expect(snapshot).toHaveBeenCalledTimes(2);
});

it("offers all four speed-tier events and applies only chosen changes in the shared batch", async () => {
  const snapshot = optimizationFixture();
  const scope = "a".repeat(64);
  const binding = "b".repeat(64);
  const now = Math.floor(Date.now() / 1000);
  snapshot.routes.s.optimize_extended = true;
  Object.assign(snapshot.imports.data[0], {
    service_tier_scope: scope,
    models: ["gpt-old"],
    service_tier_routing: { fast: "enabled", ultrafast: "disabled_verified" },
  });
  snapshot.routes.s.data[0].model = snapshot.routes.s.data[0].upstream_model =
    "gpt-old";
  snapshot.accounts[0].targets[0].models![0] = modelCheck("gpt-old");
  snapshot.checks = [
    { kind: "fast", status: "not_honored" },
    { kind: "ultrafast", status: "supported" },
  ].map(({ kind, status }) => ({
    source_id: "s",
    provider: "p",
    kind: kind as "fast" | "ultrafast",
    model: "gpt-old",
    fingerprint: scope,
    state: "done",
    message: "",
    history: undefined,
    result: {
      binding,
      status: status as "not_honored" | "supported",
      checked_at: now,
      verified_at: now,
      verified_binding: binding,
    },
  }));
  expect(optimizationTierChanges(snapshot, ["fast-remove"])).toEqual([]);
  // Only an unverified miss is eligible for a manual removal proposal.
  Object.assign(snapshot.checks[0].result!, { verified_at: undefined, verified_binding: undefined });
  const fetch = vi.fn(async (_url: string, _init?: RequestInit) =>
    Response.json({ revision: "r2", tier_changes: 1 }),
  );
  mockOptimizationWrites(fetch);
  try {
    const user = userEvent.setup();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelOptimization snapshot={() => snapshot} />
      </QueryClientProvider>,
    );
    await user.click(screen.getByRole("button", { name: "优化渠道模型" }));
    const events = within(screen.getByRole("group", { name: "优化事件" }));
    for (const name of [
      "新增 Fast",
      "取消 Fast",
      "新增 Ultrafast",
      "取消 Ultrafast",
    ]) {
      expect(events.getByRole("checkbox", { name })).toBeInTheDocument();
    }
    expect(
      screen.queryByRole("button", { name: "保存档位" }),
    ).not.toBeInTheDocument();
    await user.click(events.getByRole("checkbox", { name: "新增 Ultrafast" }));
    expect(
      screen.queryByRole("checkbox", {
        name: "新增 Ultrafast · Fugue Key 1 Site-0.1",
      }),
    ).not.toBeInTheDocument();
    await user.click(
      screen.getByRole("checkbox", {
        name: "取消 Fast · Fugue Key 1 Site-0.1",
      }),
    );
    await user.click(
      screen.getByRole("checkbox", { name: "新增 new · Fugue Key 1 Site-0.1" }),
    );
    await user.click(screen.getByRole("button", { name: "一键应用优化" }));
    await screen.findByText("已应用");
    expect(fetch).toHaveBeenCalledTimes(1);
    const [url, init] = fetch.mock.calls[0];
    expect(new URL(url).pathname).toBe("/analytics/v1/sources/s/channel-batch");
    expect(JSON.parse(String(init?.body))).toMatchObject({
      revision: "r1",
      targets: [
        { provider: "p", models: { "gpt-old": "gpt-old", new: "new" } },
      ],
      tier_choices: [{ provider: "p", scope, tier: "fast", enabled: false }],
    });
  } finally {
    vi.unstubAllGlobals();
  }
});

it("previews a selectable new protocol on an automatic site import and submits the selected split", async () => {
  const snapshot = optimizationFixture();
  snapshot.routes.s.optimize_extended =
    snapshot.routes.s.legacy_engine_migration = true;
  Object.assign(snapshot.imports.data[0], {
    provider: "p--messages",
    engine: "claude",
    engine_mode: "auto",
  });
  Object.assign(snapshot.routes.s.data[0], {
    provider: "p--messages",
    engine: "claude",
    engine_mode: "auto",
  });
  const fetch = vi.fn(async (_url: string, _init?: RequestInit) =>
    Response.json({ revision: "r2" }),
  );
  mockOptimizationWrites(fetch);
  try {
    const user = userEvent.setup();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelOptimization snapshot={() => snapshot} />
      </QueryClientProvider>,
    );
    await user.click(screen.getByRole("button", { name: "优化渠道模型" }));
    expect(
      screen.getByText("当前协议：Claude Messages · claude"),
    ).toBeInTheDocument();
    expect(
      screen.getByText("新接入协议：Responses / Codex · codex"),
    ).toBeInTheDocument();
    expect(fetch).not.toHaveBeenCalled();
    await user.click(
      screen.getByRole("checkbox", { name: "新增 new · Fugue Key 1 Site-0.1" }),
    );
    await user.click(screen.getByRole("button", { name: "一键应用优化" }));
    await screen.findByText("已应用");
    expect(
      JSON.parse(String(fetch.mock.calls[0][1]?.body)).targets[0],
    ).toMatchObject({
      provider: "p--messages",
      current: { old: "old" },
      models: { old: "old", new: "new" },
      split_protocols: { new: "responses" },
      positions: { old: 1, new: 2 },
    });
  } finally {
    vi.unstubAllGlobals();
  }
});
it("shows legacy retirement and couples a model addition to its selected protocol upgrade", async () => {
  const snapshot = optimizationFixture();
  snapshot.imports.data[0].engine = "gpt";
  snapshot.routes.s.data[0].engine = "gpt";
  snapshot.routes.s.data[0].engine_mode = "explicit";
  snapshot.routes.s.data[0].engine_origin = "legacy_default";
  snapshot.routes.s.legacy_engine_migration = true;
  const fetch = vi.fn(async (_url: string, _init?: RequestInit) =>
    Response.json({ revision: "r2" }),
  );
  mockOptimizationWrites(fetch);
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelOptimization snapshot={() => snapshot} />
    </QueryClientProvider>,
  );
  await user.click(screen.getByRole("button", { name: "优化渠道模型" }));
  expect(screen.getByText("旧版默认 gpt → 自动识别 codex")).toBeInTheDocument();
  expect(screen.getByText("旧版默认：gpt")).toBeInTheDocument();
  const add = screen.getByRole("checkbox", {
    name: "新增 new · Fugue Key 1 Site-0.1",
  });
  const migrate = screen.getByRole("checkbox", {
    name: "升级旧版默认协议 · Fugue Key 1 Site-0.1",
  });
  await user.click(add);
  expect(migrate).toBeChecked();
  await user.click(migrate);
  expect(add).not.toBeChecked();
  await user.click(add);
  await user.click(screen.getByRole("button", { name: "一键应用优化" }));
  await screen.findByText("已应用");
  expect(
    JSON.parse(fetch.mock.calls[0][1]!.body as string).targets[0],
  ).toMatchObject({
    migrate_legacy_engine: true,
    models: { old: "old", new: "new" },
  });
});

it("shows current and detected protocols per channel and all-selection excludes incompatible additions", async () => {
  const snapshot = optimizationFixture();
  snapshot.imports.data.push({
    ...snapshot.imports.data[0],
    provider: "claude-copy",
    name: "Messages Site",
    engine: "claude",
    engine_mode: "explicit",
  });
  snapshot.routes.s.data.push({
    ...snapshot.routes.s.data[0],
    provider: "claude-copy",
    engine: "claude",
  });
  const fetch = vi.fn(async () => Response.json({ revision: "r2" }));
  mockOptimizationWrites(fetch);
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelOptimization snapshot={() => snapshot} />
    </QueryClientProvider>,
  );
  await user.click(screen.getByRole("button", { name: "优化渠道模型" }));
  const blocked = screen.getByRole("checkbox", {
    name: "新增 new · Fugue Key 1 Messages Site",
  });
  expect(blocked).toBeDisabled();
  const group = blocked.closest(".optimization-binding") as HTMLElement;
  expect(
    within(group).getByText("当前协议：Claude Messages · claude"),
  ).toBeInTheDocument();
  expect(
    within(group).getByText("检测协议：Responses / Codex · codex"),
  ).toBeInTheDocument();
  expect(
    within(group).getByText("显式配置：claude（来源未确认）"),
  ).toBeInTheDocument();
  await user.click(screen.getByRole("checkbox", { name: "选择全部优化变更" }));
  expect(blocked).not.toBeChecked();
  expect(screen.getByText("已选 1 项变更")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "一键应用优化" }));
  await screen.findByText("已应用");
  expect(
    JSON.parse(
      (fetch.mock.calls as unknown as [string, RequestInit][])[0][1]
        .body as string,
    ).targets.map((t: { provider: string }) => t.provider),
  ).toEqual(["p"]);
});

it("previews without writes and applies only explicitly checked changes", async () => {
  const snapshot = optimizationFixture();
  snapshot.accounts[0].targets[0].models = [modelCheck("gpt-old")];
  snapshot.imports.data[0].models = ["gpt-old"];
  snapshot.routes.s.data[0].model = "gpt-old";
  snapshot.routes.s.data[0].upstream_model = "gpt-old";
  snapshot.routes.s.request_capabilities = {p:{tool:true}};
  snapshot.accounts[0].targets[0].tool_use = {status:"unsupported", checked_at:100, attempts:[], models:[
    {model:"gpt-old",state:"done",result:{status:"unsupported",checked_at:100,attempts:[]}},
  ]};
  const fetch = vi.fn(async (_url: string, _init?: RequestInit) =>
    Response.json({ revision: "r2", capability_changes:1 }),
  );
  mockOptimizationWrites(fetch);
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={client}>
      <ChannelOptimization snapshot={() => snapshot} />
    </QueryClientProvider>,
  );
  await user.click(screen.getByRole("button", { name: "优化渠道模型" }));
  expect(
    screen.getByRole("dialog", { name: "优化渠道模型" }),
  ).toBeInTheDocument();
  expect(fetch).not.toHaveBeenCalled();
  expect(screen.getByRole("button", { name: "一键应用优化" })).toBeDisabled();
  await user.click(
    screen.getByRole("checkbox", { name: "关闭 Tool use 请求 · Fugue Key 1 Site-0.1" }),
  );
  await user.click(screen.getByRole("button", { name: "一键应用优化" }));
  await screen.findByText("已应用");
  const body = JSON.parse(fetch.mock.calls[0][1]!.body as string);
  expect(body).toMatchObject({
    revision: "r1",
    part: "optimize",
    targets: [],
    capability_disables:[{provider:"p",capability:"tool"}],
  });
  expect(fetch).toHaveBeenCalledTimes(1);
  expect(screen.getByRole("button", { name: "一键应用优化" })).toBeDisabled();
  await user.click(screen.getByRole("button", { name: "完成" }));
  await waitFor(() =>
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
  );
});

it("supports event selection and cancel; freezes the preview scope while open", async () => {
  const snapshot = optimizationFixture();
  const fetch = vi.fn();
  mockOptimizationWrites(fetch);
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelOptimization snapshot={() => snapshot} />
    </QueryClientProvider>,
  );
  await user.click(screen.getByRole("button", { name: "优化渠道模型" }));
  snapshot.filters.model = "unrelated";
  expect(
    screen.getByRole("checkbox", { name: "新增 new · Fugue Key 1 Site-0.1" }),
  ).toBeInTheDocument();
  await user.click(screen.getByRole("checkbox", { name: "选择全部优化变更" }));
  await user.click(screen.getByRole("checkbox", { name: "新增可用模型" }));
  expect(screen.getByRole("button", { name: "一键应用优化" })).toBeDisabled();
  await user.click(screen.getByRole("button", { name: "取消" }));
  expect(fetch).not.toHaveBeenCalled();
});

it.each([["vendor/actual-model"], [undefined]])(
  "offers no route removal for a mismatch (%s)",
  async (returnedModel) => {
    const snapshot = optimizationFixture();
    const check = modelCheck("old");
    check.result!.availability.model_match = "mismatch";
    check.result!.availability.response_model = returnedModel;
    snapshot.accounts[0].targets[0].models = [check];
    const fetch = vi.fn();
    mockOptimizationWrites(fetch);
    const user = userEvent.setup();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelOptimization snapshot={() => snapshot} />
      </QueryClientProvider>,
    );
    await user.click(screen.getByRole("button", { name: "优化渠道模型" }));
    expect(screen.queryByRole("checkbox", {name:/取消 old/})).not.toBeInTheDocument();
    expect(screen.getByRole("button",{name:"一键应用优化"})).toBeDisabled();
    expect(fetch).not.toHaveBeenCalled();
  },
);

it("reports a rejected atomic source batch once without accusing every selected channel", async () => {
  const snapshot = optimizationFixture();
  snapshot.imports.data.push({
    ...snapshot.imports.data[0],
    provider: "peer-binding",
    name: "Other Site",
  });
  snapshot.routes.s.data.push({
    ...snapshot.routes.s.data[0],
    provider: "peer-binding",
    position: 2,
  });
  const fetch = vi.fn(
    async () =>
      new Response(
        "新增或重命名模型必须在当前渠道检测可用，请先完成检测；未通过：new",
        { status: 400 },
      ),
  );
  mockOptimizationWrites(fetch);
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelOptimization snapshot={() => snapshot} />
    </QueryClientProvider>,
  );
  await user.click(screen.getByRole("button", { name: "优化渠道模型" }));
  await user.click(screen.getByRole("checkbox", { name: "选择全部优化变更" }));
  await user.click(screen.getByRole("button", { name: "一键应用优化" }));
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("Fugue：本批次优化未确认");
  expect(alert).toHaveTextContent("此提示不代表每个渠道都未通过检测");
  expect(alert.closest(".optimization-binding")).toBeNull();
  expect(screen.getAllByRole("alert")).toHaveLength(1);
  expect(fetch).toHaveBeenCalledTimes(1);
  expect(screen.getByRole("button", { name: "一键应用优化" })).toBeDisabled();
});
