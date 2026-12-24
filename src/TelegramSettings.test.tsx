import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { TelegramSettings } from "./TelegramSettings";
import { controlRequest } from "./api";
vi.mock("./api", () => ({ controlRequest: vi.fn() }));
const call = vi.mocked(controlRequest);
const settings = {
  rev: 1,
  bot: "",
  recipient: "",
  pending: "",
  candidate: "",
  delivery: "",
  sources: { primary: "主站" },
  wallets: [{ ID: "a", Name: "站点甲", Balance: 3, Fresh: true, Checked: 12 }],
  rules: {
    Enabled: false,
    Low: true,
    Outages: true,
    First: false,
    Daily: false,
    Quiet: false,
    Backup: true,
    Threshold: 50,
    Warning: 2,
    Critical: 0.5,
    Hours: 8,
    Margin: 25,
    Budget: 0,
    Percent: 5,
    Count: 3,
    Cooldown: 30,
    Zone: "Asia/Shanghai",
    At: "23:00",
    Source: "primary",
    Key: "",
    Endpoint: "all",
    Stream: "all",
    Models: [],
    Wallets: { a: {} },
  },
};
afterEach(() => call.mockReset());
it("replaces the token entry dialog with the expiring private binding link", async () => {
  call.mockImplementation(async (path) =>
    path.endsWith("bind")
      ? { link: "https://t.me/fixture_bot?start=nonce" }
      : path.includes("keys?")
        ? { keys: [] }
        : {
            ...settings,
            pending: call.mock.calls.length > 2 ? "fixture_bot" : "",
          },
  );
  render(<TelegramSettings />);
  fireEvent.click(await screen.findByText("绑定机器人"));
  fireEvent.change(screen.getByLabelText("Bot Token"), {
    target: { value: "fixture_token" },
  });
  fireEvent.click(screen.getByText("验证机器人"));
  expect(await screen.findByRole("link")).toHaveAttribute(
    "href",
    "https://t.me/fixture_bot?start=nonce",
  );
  expect(screen.queryByLabelText("Bot Token")).toBeNull();
});
it("saves explicit zero overrides and presents an uncertain write in a dialog", async () => {
  call.mockImplementation(async (path) => {
    if (path.endsWith("rules")) throw new Error("无法确认".repeat(250));
    return path.includes("keys?") ? { keys: [] } : settings;
  });
  render(<TelegramSettings />);
  fireEvent.change(await screen.findByLabelText("自定义预警线"), {
    target: { value: "0" },
  });
  fireEvent.click(screen.getByText("保存通知设置"));
  expect(await screen.findByRole("dialog")).toHaveAccessibleName("操作未确认");
  const body = call.mock.calls.find(([p]) => p.endsWith("rules"))?.[1]?.body;
  expect(JSON.parse(String(body)).rules.Wallets.a.Threshold).toBe(0);
  expect(screen.getByRole("alert")).toHaveTextContent("无法确认");
});
it.each([{}, { deleted: {} }])(
  "blocks both click and form submission when no saved wallet is available (%j)",
  async (Wallets) => {
    call.mockImplementation(async (path) =>
      path.includes("keys?")
        ? { keys: [] }
        : { ...settings, rules: { ...settings.rules, Wallets } },
    );
    render(<TelegramSettings />);
    fireEvent.click(await screen.findByText("睡前试算"));
    expect(await screen.findByText(/请先在.*选择钱包并保存/)).toBeVisible();
    const start = screen.getByText("开始试算");
    expect(start).toBeDisabled();
    fireEvent.click(start);
    fireEvent.submit(start.closest("form")!);
    expect(
      call.mock.calls.some(([, init]) =>
        ["POST", "PUT"].includes(init?.method ?? ""),
      ),
    ).toBe(false);
  },
);
it("keeps a partial sleep estimate from submitting the surrounding settings form", async () => {
  call.mockImplementation(async (path) =>
    path.endsWith("/telegram")
      ? settings
      : path.endsWith("sleep-plans")
        ? { id: "job" }
        : {
            result: {
              Hours: 8,
              Total: 10,
              Normal: 5,
              Created: 42,
              Partial: true,
              Risks: ["账单不完整"],
              Rows: [],
            },
          },
  );
  render(<TelegramSettings />);
  fireEvent.click(await screen.findByText("睡前试算"));
  await waitFor(() => expect(screen.getByText("开始试算")).toBeEnabled());
  fireEvent.click(screen.getByText("开始试算"));
  expect(
    await screen.findByText("账单不完整", {}, { timeout: 5000 }),
  ).toBeVisible();
  expect(screen.getByText(/可估算部分/)).toBeVisible();
  expect(call.mock.calls.some(([, init]) => init?.method === "PUT")).toBe(
    false,
  );
  expect(
    call.mock.calls.filter(([, init]) => init?.method === "POST"),
  ).toHaveLength(1);
});
