import { expect, it, vi, afterEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ChannelSettings, GLOBAL_SETTINGS_SCOPE } from "./ChannelSettings";

afterEach(() => vi.unstubAllGlobals());
it("edits source global timeouts and hedging through the retained preview/apply contract", async () => {
  const writes: any[] = [];
  const prefs = {
    timeout_policy: {
      rules: [
        {
          match: {
            endpoint: "/v1/responses",
            stream: false,
            model: ["gpt-5*", "gpt-6*"],
          },
          timeout: { total: 100 },
        },
      ],
    },
    hedging: {
      enabled: true,
      max_inflight_attempts: 3,
      winner_policy: "first_valid_success",
    },
  };
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      if (init?.method) {
        const body = JSON.parse(String(init.body));
        writes.push({ path: input, method: init.method, ...body });
        return Response.json({
          status: init.method === "POST" ? "validated" : "applied",
          operation_id: body.operation_id,
          previews: [],
        });
      }
      if (
        input.includes("channel-setting-templates") ||
        input.endsWith("/operations")
      )
        return Response.json({ data: [] });
      return Response.json({
        provider: GLOBAL_SETTINGS_SCOPE,
        kind: "global",
        revision: "r1",
        base: { provider: GLOBAL_SETTINGS_SCOPE, preferences: prefs },
        effective: { provider: GLOBAL_SETTINGS_SCOPE, preferences: prefs },
        override_paths: [],
        available_keys: [],
        affected_keys: [{ key_id: "all", models: [] }],
        global_preferences: {},
        schema: {
          fields: [
            {
              path: "/preferences/timeout_policy",
              group: "超时与冷却",
              type: "json",
            },
            { path: "/preferences/hedging", group: "并行请求", type: "json" },
          ],
          engines: [],
          key_algorithms: [],
        },
      });
    }),
  );
  render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <ChannelSettings
        row={{
          provider: GLOBAL_SETTINGS_SCOPE,
          source_id: "do",
          source_name: "DigitalOcean",
          provider_name: "全局设置",
          model: "",
        }}
      />
    </QueryClientProvider>,
  );
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "全局设置" }));
  await screen.findByRole("button", { name: "校验与预览" });
  expect(screen.getByLabelText("规则 1 模型")).toHaveValue("gpt-5*, gpt-6*");
  expect(screen.getByLabelText("规则 1 流式状态")).toHaveValue("false");
  expect(screen.getByLabelText("规则 1 总时长超时（秒）")).toHaveValue(100);
  await user.clear(screen.getByLabelText("规则 1 总时长超时（秒）"));
  await user.type(screen.getByLabelText("规则 1 总时长超时（秒）"), "180");
  await user.click(screen.getByRole("button", { name: "并行请求" }));
  expect(screen.getByRole("checkbox", { name: "启用 hedging" })).toBeChecked();
  await user.click(screen.getByRole("checkbox", { name: "启用 hedging" }));
  await user.click(screen.getByRole("button", { name: "校验与预览" }));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0]).toMatchObject({
    path: expect.stringContaining(
      "/analytics/v1/sources/do/channel-settings/validate",
    ),
    changes: [
      {
        provider: GLOBAL_SETTINGS_SCOPE,
        set: {
          "/preferences/hedging": {
            enabled: false,
            max_inflight_attempts: 3,
            winner_policy: "first_valid_success",
          },
          "/preferences/timeout_policy": {
            rules: [
              {
                match: {
                  endpoint: "/v1/responses",
                  stream: false,
                  model: ["gpt-5*", "gpt-6*"],
                },
                timeout: { total: 180 },
              },
            ],
          },
        },
      },
    ],
  });
  expect(
    screen.queryByRole("button", { name: "模板与批量" }),
  ).not.toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: "Codex 默认上下文" }),
  ).not.toBeInTheDocument();
});

it("validates and saves Codex context by model while preserving other base values", async () => {
  const path = "/preferences/codex_model_context_overrides";
  const neon = "gemini-4-neon";
  const writes: { method: string; changes: unknown; operation_id: string }[] =
    [];
  const limits = {
    context_window: 272000,
    max_context_window: 872000,
    auto_compact_token_limit: null,
    effective_context_window_percent: 95,
  };
  const document = (context_window: number) => ({
    provider: GLOBAL_SETTINGS_SCOPE,
    preferences: {
      codex_model_context_overrides: {
        [neon]: { context_window },
        "vendor/other": { context_window: 250000 },
      },
    },
  });
  let effective = document(220000);
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      if (init?.method) {
        const body = JSON.parse(String(init.body));
        writes.push({ ...body, method: init.method });
        if (init.method === "PATCH") effective = document(240000);
        return Response.json({
          status: init.method === "POST" ? "validated" : "applied",
          operation_id: body.operation_id,
          previews: [],
        });
      }
      if (
        input.includes("channel-setting-templates") ||
        input.endsWith("/operations")
      )
        return Response.json({ data: [] });
      return Response.json({
        provider: GLOBAL_SETTINGS_SCOPE,
        kind: "global",
        revision: "r1",
        base: document(240000),
        effective,
        override_paths: [path],
        available_keys: [],
        affected_keys: [],
        global_preferences: {},
        codex_model_context_defaults: {
          [neon]: limits,
          "vendor/other": limits,
        },
        schema: {
          fields: [{ path, group: "Codex 默认上下文", type: "json" }],
          engines: [],
          key_algorithms: [],
        },
      });
    }),
  );
  render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <ChannelSettings
        row={{
          provider: GLOBAL_SETTINGS_SCOPE,
          source_id: "do",
          source_name: "DigitalOcean",
          provider_name: "全局设置",
          model: "",
        }}
      />
    </QueryClientProvider>,
  );
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "全局设置" }));
  await user.click(
    await screen.findByRole("button", { name: "Codex 默认上下文" }),
  );
  const model = screen.getByRole("combobox", { name: "公开模型 ID" });
  const window = screen.getByRole("textbox", { name: "默认上下文（tokens）" });
  const compact = screen.getByRole("textbox", {
    name: "自动压缩阈值（tokens）",
  });
  expect(model).toHaveValue(neon);
  expect(window).toHaveValue("220000");
  expect(compact).toHaveAccessibleDescription("当前 198000 · 预览 198000");
  await user.type(compact, "210000");
  expect(model).toBeDisabled();
  expect(compact).toHaveAccessibleDescription("请输入正整数，上限 198000");
  await user.click(screen.getByRole("button", { name: "校验与预览" }));
  expect(writes).toHaveLength(0);
  await user.click(
    screen.getByRole("button", { name: "恢复此模型的基础配置" }),
  );
  expect(window).toHaveValue("240000");
  expect(compact).toHaveAccessibleDescription("当前 198000 · 预览 216000");
  await user.selectOptions(model, "vendor/other");
  expect(window).toHaveValue("250000");
  await user.selectOptions(model, neon);
  await user.click(screen.getByRole("button", { name: "校验与预览" }));
  await user.click(await screen.findByRole("button", { name: "查看校验结果" }));
  const save = screen.getByRole("button", { name: "保存并应用" });
  await waitFor(() => expect(save).toBeEnabled());
  expect(
    screen.getByRole("heading", { name: "校验与影响范围" }).closest("section"),
  ).toHaveFocus();
  await user.click(save);
  await screen.findByText("设置已保存并应用");
  expect(writes.map((write) => write.method)).toEqual(["POST", "PATCH"]);
  expect(writes[1].operation_id).toBe(writes[0].operation_id);
  expect(writes[1].changes).toEqual(writes[0].changes);
  expect(writes[1].changes).toEqual([
    {
      provider: GLOBAL_SETTINGS_SCOPE,
      set: {
        [path]: document(240000).preferences.codex_model_context_overrides,
      },
      remove: [],
    },
  ]);
});
