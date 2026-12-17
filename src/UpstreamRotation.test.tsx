import { afterEach, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { UpstreamRotation } from "./UpstreamRotation";

const preview = {
  provider: "chat",
  slot: 0,
  site: "https://site.example",
  kind: "sub2api",
  can_start: true,
  automatic: true,
  binding: "preview",
  revision: 9,
  providers: { chat: 0, responses: 1 },
  shared: true,
  expected: 2,
  ready: 2,
};
const empty = { tasks: [], expected: 2, gateways: [] };
function result(id: string) {
  return {
    ...empty,
    tasks: [
      {
        operation_id: id,
        providers: preview.providers,
        stage: "draining",
        weight: 100,
        control_tag: "inspection-1",
        can_hold: true,
        held: false,
        can_cancel: true,
        generation: 5,
        reason: "draining",
        samples: {
          completed: 61,
          rejected: 0,
          limited: 0,
          failed: 0,
          p95_ms: 300,
        },
      },
    ],
  };
}
const button = (name: string) => screen.getByRole("button", { name });
function show(dirty = false) {
  const client = new QueryClient({
    defaultOptions: { queries: { gcTime: 0 } },
  });
  render(
    <QueryClientProvider client={client}>
      <UpstreamRotation source="local" provider="chat" slot={0} dirty={dirty} />
    </QueryClientProvider>,
  );
  fireEvent.click(button("预览密钥 1 的轮换影响"));
}
async function confirm() {
  await screen.findByText("responses");
  fireEvent.click(screen.getByLabelText(/确认没有其他使用方/));
  fireEvent.click(screen.getByLabelText(/已核对使用范围/));
}
afterEach(() => {
  sessionStorage.clear();
  vi.unstubAllGlobals();
});

it("merges all references, requires explicit permission and shows the active drain", async () => {
  let accepted = "";
  const actions: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, options: RequestInit) => {
      if (options.method === "POST") {
        const body = JSON.parse(String(options.body));
        actions.push(body.action);
        if (body.action === "preview") return Response.json(preview);
        accepted = body.operation_id;
        expect(body.confirmed && body.exclusive).toBe(true);
        expect(body.revision).toBe(9);
      }
      return Response.json(accepted ? result(accepted) : empty);
    }),
  );
  show();
  expect(button("立即轮换")).toBeDisabled();
  await confirm();
  expect(screen.getByText(/检测和业务共用/)).toBeInTheDocument();
  fireEvent.click(button("立即轮换"));
  await screen.findByText("全量切换与排空");
  expect(screen.getByText("61")).toBeInTheDocument();
  expect(actions).toEqual(["preview", "start"]);
  expect(sessionStorage.length).toBe(0);
});

it("queries the original operation after an ambiguous response and clears manual input", async () => {
  let id = "";
  let posts = 0;
  let checked = false;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, options: RequestInit) => {
      if (options.method === "POST") {
        const body = JSON.parse(String(options.body));
        if (body.action === "preview") return Response.json(preview);
        posts++;
        id = body.operation_id;
        expect(body.candidate).toBe("synthetic-candidate");
        expect(body.remote_id).toBe(43);
        throw new TypeError("lost response");
      }
      if (id && url.includes("operation_id=" + id)) checked = true;
      return Response.json(checked ? result(id) : empty);
    }),
  );
  show();
  await confirm();
  fireEvent.click(screen.getByLabelText("手动提供候选密钥"));
  fireEvent.change(screen.getByLabelText("新密钥"), {
    target: { value: "synthetic-candidate" },
  });
  fireEvent.change(screen.getByLabelText("新密钥的远端 ID"), {
    target: { value: "43" },
  });
  fireEvent.click(button("立即轮换"));
  await screen.findByText(/提交结果待确认/);
  expect(button("立即轮换")).toBeDisabled();
  expect(document.body.innerHTML).not.toContain("synthetic-candidate");
  expect(JSON.stringify(sessionStorage)).not.toContain("synthetic-candidate");
  fireEvent.click(button("查询原任务"));
  await screen.findByText("全量切换与排空");
  expect(posts).toBe(1);
  expect(checked).toBe(true);
});

it("keeps an explicit refusal in the reserved error area and does not start with a dirty draft", async () => {
  const error = "权限与站点绑定不一致".repeat(50);
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, o: RequestInit) => {
      if (o.method === "POST") return new Response(error, { status: 409 });
      return Response.json(empty);
    }),
  );
  show();
  expect(await screen.findByRole("alert")).toHaveTextContent(error);
  expect(button("立即轮换")).toBeDisabled();
  fireEvent.click(button("关闭轮换"));
  await waitFor(() =>
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
  );
});
it("prevents launching on an unsaved key order", () => {
  show(true);
  expect(button("预览密钥 1 的轮换影响")).toBeDisabled();
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
});
it("only schedules on explicit confirmation and never includes the candidate", async () => {
  let enabled = false;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, o: RequestInit) => {
      if (o.method !== "POST") return Response.json(empty);
      const body = JSON.parse(String(o.body));
      if (body.action === "preview")
        return Response.json({
          ...preview,
          schedule: enabled ? { enabled, interval_days: 91 } : undefined,
        });
      expect(body.action).toBe("schedule");
      expect(body.candidate).toBeUndefined();
      expect(body.interval_days).toBe(91);
      enabled = body.enabled;
      return Response.json({ enabled });
    }),
  );
  show();
  await confirm();
  fireEvent.change(screen.getByLabelText("间隔天数"), {
    target: { value: "91" },
  });
  fireEvent.click(button("启用定时"));
  await screen.findByText("自动轮换已启用");
  expect(button("关闭定时")).toBeEnabled();
  expect(enabled).toBe(true);
});

it("binds pause and resume to the last observed task and never submits new material", async () => {
  let held = false;
  let current = "inspection-1";
  const actions: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, o: RequestInit) => {
      if (o.method === "POST") {
        const command = JSON.parse(String(o.body));
        expect(command.operation_id).toBe("in-progress");
        expect(command.control_tag).toBe(current);
        expect(command.candidate).toBeUndefined();
        actions.push(command.action);
        held = command.action === "pause";
        current = "inspection-" + (actions.length + 1);
      }
      const response = result("in-progress");
      response.tasks[0].held = held;
      response.tasks[0].control_tag = current;
      return Response.json(response);
    }),
  );
  show();
  fireEvent.click(await screen.findByRole("button", { name: "暂停推进" }));
  await screen.findByText(/已暂停推进/);
  expect(screen.getByText("100%")).toBeInTheDocument();
  await waitFor(() => expect(button("恢复推进")).toBeEnabled());
  fireEvent.click(button("恢复推进"));
  await screen.findByRole("button", { name: "暂停推进" });
  expect(actions).toEqual(["pause", "resume"]);
});

it("discards a rollback confirmation if the observed generation changes", async () => {
  let tag = "first";
  let writes = 0;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, o: RequestInit) => {
      if (o.method === "POST") writes++;
      const res = result("in-progress");
      res.tasks[0].control_tag = tag;
      return Response.json(res);
    }),
  );
  show();
  fireEvent.click(await screen.findByRole("button", { name: "停止轮换" }));
  fireEvent.click(screen.getByLabelText(/确认原密钥仍然可信/));
  expect(button("确认回退")).toBeEnabled();
  tag = "second";
  fireEvent.click(button("刷新"));
  await screen.findByRole("button", { name: "停止轮换" });
  expect(
    screen.queryByRole("button", { name: "确认回退" }),
  ).not.toBeInTheDocument();
  expect(writes).toBe(0);
});
