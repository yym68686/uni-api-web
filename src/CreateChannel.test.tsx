import { beforeEach, expect, it, vi } from "vitest";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { CreateChannel } from "./CreateChannel";

let mutations: {
  url: string;
  body: { definition: Record<string, unknown>; multiplier: number };
}[];
let responseStatus: number;
let loseACK: boolean;
beforeEach(() => {
  mutations = [];
  responseStatus = 200;
  loseACK = false;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (
        !url.includes("/channel-management/custom/") ||
        init?.method !== "PUT"
      )
        throw Error("Unexpected request");
      const body = JSON.parse(String(init?.body));
      mutations.push({ url, body });
      if (loseACK) throw Error("Connection lost");
      if (responseStatus !== 200)
        return new Response("渠道名称已存在。", { status: responseStatus });
      return Response.json({
        id: url.split("/").at(-1),
        name: body.definition.provider,
        models: body.definition.model,
        multiplier: body.multiplier,
        checks: {},
      });
    }),
  );
});
async function mount() {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <CreateChannel user="fixture" onSaved={() => {}} />
    </QueryClientProvider>,
  );
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "添加渠道" }));
  return user;
}

async function fill(user: ReturnType<typeof userEvent.setup>) {
  await user.type(screen.getByLabelText("渠道名称"), "my-channel.1");
  await user.selectOptions(screen.getByLabelText("渠道引擎"), "claude");
  await user.type(
    screen.getByLabelText("上游地址"),
    "https://gateway.example/v1/messages",
  );
  await user.type(
    screen.getByLabelText("上游 API key"),
    "fixture-secret-a\nfixture-secret-b",
  );
  await user.click(screen.getByRole("button", { name: "手动添加" }));
  await user.type(
    screen.getByLabelText("手动模型名称"),
    "vendor/upstream-model",
  );
  await user.click(screen.getByRole("button", { name: "添加模型" }));
  expect(screen.queryByRole("checkbox")).toBeNull();
  await user.click(screen.getByRole("button", { name: "添加重命名" }));
  await user.type(screen.getByLabelText("重命名 1 对外模型名"), "public-model");
  await user.click(screen.getByRole("button", { name: "手动添加" }));
  await user.type(screen.getByLabelText("手动模型名称"), "second-model");
  await user.click(screen.getByRole("button", { name: "添加模型" }));
}

it("saves an independent channel with no source, group or calling key", async () => {
  const user = await mount();
  expect(screen.queryByLabelText("uni-api 来源")).toBeNull();
  expect(screen.queryByLabelText("路由分组")).toBeNull();
  expect(screen.queryByLabelText("调用 API key")).toBeNull();
  expect(screen.getByLabelText("渠道引擎")).toHaveValue("auto");
  expect(screen.getByRole("spinbutton", { name: "倍率" })).toHaveValue(1);
  await fill(user);
  await user.selectOptions(screen.getByLabelText("渠道引擎"), "auto");
  await user.click(screen.getByRole("button", { name: "保存渠道" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(mutations).toHaveLength(1);
  expect(mutations[0].body.multiplier).toBe(1);
  expect(mutations[0].body.definition).toMatchObject({
    model: [
      "vendor/upstream-model",
      "second-model",
      { "vendor/upstream-model": "public-model" },
    ],
  });
  expect(mutations[0].body.definition).not.toHaveProperty("engine");
  expect(mutations[0].body.definition).not.toHaveProperty("multiplier");
});

it("preserves the definition after rejection and retries the same operation after losing a receipt", async () => {
  const user = await mount();
  await fill(user);
  const multiplier = screen.getByRole("spinbutton", { name: "倍率" });
  for (const value of ["", "-1"]) {
    fireEvent.change(multiplier, { target: { value } });
    await user.click(screen.getByRole("button", { name: "保存渠道" }));
    expect(screen.getByRole("alert")).toHaveTextContent("倍率");
    expect(mutations).toHaveLength(0);
  }
  fireEvent.change(multiplier, { target: { value: "0.025" } });
  responseStatus = 409;
  await user.click(screen.getByRole("button", { name: "保存渠道" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("渠道名称已存在");
  expect(screen.getByLabelText("渠道名称")).toBeEnabled();
  expect(multiplier).toHaveValue(0.025);
  responseStatus = 200;
  loseACK = true;
  await user.click(screen.getByRole("button", { name: "保存渠道" }));
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "暂时无法确认结果",
  );
  expect(screen.getByLabelText("渠道名称")).toBeDisabled();
  loseACK = false;
  await user.click(screen.getByRole("button", { name: "核对保存结果" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(mutations).toHaveLength(3);
  expect(mutations[1].body.multiplier).toBe(0.025);
  expect(mutations[2]).toEqual(mutations[1]);
});

it("saves advanced YAML with platform credentials", async () => {
  const user = await mount();
  fireEvent.change(screen.getByLabelText("倍率"), { target: { value: "0" } });
  await user.click(screen.getByRole("button", { name: "高级配置" }));
  expect(screen.getByLabelText("倍率")).toHaveValue(0);
  fireEvent.change(screen.getByLabelText("渠道配置 · JSON / YAML"), {
    target: {
      value: [
        "provider: aws-test",
        "engine: aws",
        "base_url: https://bedrock.example/v1",
        "model: [m]",
        "aws_access_key: fixture-access",
        "aws_secret_key: fixture-secret",
      ].join("\n"),
    },
  });
  await user.click(screen.getByRole("button", { name: "保存渠道" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(mutations[0].body.multiplier).toBe(0);
  expect(mutations[0].body.definition).toMatchObject({
    provider: "aws-test",
    engine: "aws",
    aws_secret_key: "fixture-secret",
    model: ["m"],
  });
});

it("fetches draft models without saving a channel, refreshes the whole catalog and keeps aliases without route selection", async () => {
  const originalFetch = globalThis.fetch;
  const discoveries: unknown[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (url.endsWith("/discover")) {
        discoveries.push(JSON.parse(String(init?.body)));
        return Response.json({
          models: ["upstream-a", "upstream-b", "upstream-a"],
          endpoint: "https://catalog.example/gateway/v1/models",
        });
      }
      return originalFetch(url, init);
    }),
  );
  const user = await mount();
  await user.selectOptions(screen.getByLabelText("渠道引擎"), "codex");
  await user.type(
    screen.getByLabelText("上游地址"),
    "https://catalog.example/gateway/v1/responses",
  );
  await user.type(
    screen.getByLabelText("上游 API key"),
    "fixture-first-key\nfixture-second-key",
  );
  await user.click(screen.getByRole("button", { name: "获取模型" }));
  expect(await screen.findByText("共 2 个模型")).toBeVisible();
  expect(screen.queryByRole("checkbox")).toBeNull();
  expect(screen.queryByText("全选")).toBeNull();
  expect(discoveries).toEqual([
    {
      base_url: "https://catalog.example/gateway/v1/responses",
      api: "fixture-first-key",
      engine: "codex",
    },
  ]);
  expect(mutations).toHaveLength(0);
  await user.click(screen.getByRole("button", { name: "添加重命名" }));
  await user.type(screen.getByLabelText("重命名 1 对外模型名"), "public-a");
  await user.click(screen.getByRole("button", { name: "获取模型" }));
  await waitFor(() => expect(discoveries).toHaveLength(2));
  expect(screen.queryByRole("checkbox")).toBeNull();
  expect(screen.getByLabelText("重命名 1 对外模型名")).toHaveValue("public-a");
  await user.type(screen.getByLabelText("渠道名称"), "draft-models");
  await user.click(screen.getByRole("button", { name: "高级配置" }));
  expect(
    (screen.getByLabelText("渠道配置 · JSON / YAML") as HTMLTextAreaElement)
      .value,
  ).toContain("public-a");
  await user.click(screen.getByRole("button", { name: "基本配置" }));
  expect(screen.getByText("upstream-b", { selector: "li" })).toBeVisible();
  expect(screen.queryByRole("checkbox")).toBeNull();
  await user.click(screen.getByRole("button", { name: "保存渠道" }));
  await waitFor(() => expect(mutations).toHaveLength(1));
  expect(mutations[0].body.definition.engine).toBe("codex");
  expect(mutations[0].body.definition.model).toEqual([
    "upstream-a",
    "upstream-b",
    { "upstream-a": "public-a" },
  ]);
  expect(JSON.stringify(localStorage)).not.toContain("fixture-first-key");
});
it("cancels old discovery when credentials change or the dialog closes and preserves manually selected models after a failure", async () => {
  const originalFetch = globalThis.fetch;
  let finish!: (response: Response) => void;
  let signal: AbortSignal | null | undefined;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (url.endsWith("/discover")) {
        signal = init?.signal;
        return new Promise<Response>((resolve) => {
          finish = resolve;
        });
      }
      return originalFetch(url, init);
    }),
  );
  const user = await mount();
  await fill(user);
  await user.click(screen.getByRole("button", { name: "获取模型" }));
  await user.type(screen.getByLabelText("上游 API key"), "changed");
  expect(signal?.aborted).toBe(true);
  await act(async () => finish(Response.json({ models: ["stale-model"] })));
  expect(screen.queryByText("stale-model")).not.toBeInTheDocument();
  expect(screen.getByText("second-model", { selector: "li" })).toBeVisible();
  await user.click(screen.getByRole("button", { name: "获取模型" }));
  await act(async () => finish(new Response("获取失败", { status: 400 })));
  expect(screen.getByRole("alert")).toHaveTextContent("获取失败");
  expect(screen.getByText("second-model", { selector: "li" })).toBeVisible();
  expect(screen.getByLabelText("重命名 1 对外模型名")).toHaveValue(
    "public-model",
  );
  await user.click(screen.getByRole("button", { name: "获取模型" }));
  await user.click(screen.getByRole("button", { name: "取消" }));
  expect(signal?.aborted).toBe(true);
  await act(async () => finish(Response.json({ models: ["stale-model"] })));
  await user.click(screen.getByRole("button", { name: "添加渠道" }));
  expect(screen.queryByText("stale-model")).not.toBeInTheDocument();
  expect(screen.getByLabelText("上游 API key")).toHaveValue("");
});
