import { expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { CredentialRotations } from "./CredentialRotations";

const legacy = "key-" + "a".repeat(64);
const version = "b".repeat(64);
const channel = "channel-a";
const job = {
  channel_id: channel,
  operation_id: "rotation-request",
  old_id: legacy,
  credential_id: version,
  no_rollback: true,
  state: "draining",
  updated_at: "2025-01-11T10:00:00Z",
  consumers: ["worker"],
};
function source(active: boolean) {
  return {
    bindings: [{ channel_id: channel, caller_id: legacy, label: "Gateway" }],
    jobs: active ? [job] : [],
    consumers: [
      {
        channel_id: channel,
        worker: "worker",
        active_id: active ? version : legacy,
        generation: active ? 2 : 1,
      },
    ],
    gateways: [
      {
        instance_id: "gateway",
        boot_id: "session",
        revision: 2,
        applied_revision: 4,
        accepted: [legacy, version],
        activity: {},
      },
    ],
    expected_gateways: 1,
    expected_consumers: 1,
    strict_roles: true,
    policy_revision: 2,
    applied_revision: 4,
  };
}
function show() {
  const client = new QueryClient({
    defaultOptions: { queries: { gcTime: 0 } },
  });
  render(
    <QueryClientProvider client={client}>
      <CredentialRotations source="fixture" />
    </QueryClientProvider>,
  );
}
function button(name: string) {
  return screen.getByRole("button", { name });
}

it("requires a fresh read after a lost submission and recovers the accepted operation", async () => {
  let started = false;
  const posts: unknown[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, options: RequestInit) => {
      if (options.method === "POST") {
        posts.push(JSON.parse(String(options.body)));
        throw new Error("response lost");
      }
      return Response.json(source(started));
    }),
  );
  show();
  fireEvent.click(await screen.findByRole("button", { name: "轮换密钥" }));
  await screen.findByText(/提交结果待核对/);
  expect(button("轮换密钥")).toBeDisabled();
  started = true;
  fireEvent.click(button("刷新"));
  await waitFor(() => expect(button("紧急撤销旧版")).toBeEnabled());
  expect(
    screen.queryByRole("button", { name: "安全回退" }),
  ).not.toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: "轮换密钥" }),
  ).not.toBeInTheDocument();
  expect(posts).toEqual([
    {
      channel_id: channel,
      action: "start",
      operation_id: expect.any(String),
      expected_revision: 4,
    },
  ]);
});

it("does not permit a mutation against stale receipts and keeps refresh available", async () => {
  let online = true;
  vi.stubGlobal(
    "fetch",
    vi.fn(async () =>
      online
        ? Response.json(source(true))
        : new Response("error".repeat(1000), { status: 503 }),
    ),
  );
  show();
  await screen.findByRole("button", { name: "紧急撤销旧版" });
  online = false;
  fireEvent.click(button("刷新"));
  await screen.findByText("暂时无法读取轮换状态");
  expect(button("紧急撤销旧版")).toBeDisabled();
  expect(button("刷新")).toBeEnabled();
  online = true;
  fireEvent.click(button("刷新"));
  await waitFor(() => expect(button("紧急撤销旧版")).toBeEnabled());
  fireEvent.click(screen.getByText("实例与排空回执"));
  expect(screen.getByText(/版本 .*已排空/)).toBeVisible();
});
