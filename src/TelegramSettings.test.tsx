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
it("selects and clears only matches and restores custom rules until saving", async () => {
  const data = {
    ...settings,
    wallets: ["North 1", "North 2", "South"].map((Name, i) => ({
      ...settings.wallets[0],
      ID: String(i),
      Name,
    })),
    rules: {
      ...settings.rules,
      Wallets: {
        "0": { Threshold: 0, Yuan: 1.25, Group: "a" },
        "2": { Floor: 5 },
      },
    },
  };
  call.mockImplementation(async (path) =>
    path.includes("keys?") ? { keys: [] } : data,
  );
  render(<TelegramSettings />);
  const search = await screen.findByLabelText("搜索钱包");
  const filter = (value: string) =>
    fireEvent.change(search, { target: { value } });
  fireEvent.click(screen.getByText("全选"));
  expect(screen.getByText("全选")).toBeDisabled();
  expect(screen.getByText("监控钱包 · 3 / 3")).toBeVisible();
  filter(" north ");
  fireEvent.click(screen.getByText("清空匹配项"));
  expect(screen.getByText("监控钱包 · 1 / 3")).toBeVisible();
  expect(screen.getByText("清空匹配项")).toBeDisabled();
  filter("none");
  expect(screen.getByText("全选匹配项")).toBeDisabled();
  expect(screen.getByText("清空匹配项")).toBeDisabled();
  filter("");
  expect(screen.getByLabelText("South")).toBeChecked();
  fireEvent.click(screen.getByText("清空"));
  expect(screen.getByText("清空")).toBeDisabled();
  expect(screen.getByText("监控钱包 · 0 / 3")).toBeVisible();
  fireEvent.click(screen.getByText("全选"));
  expect(screen.getByText("睡前试算")).toBeDisabled();
  expect(call.mock.calls.some(([, init]) => init?.method === "PUT")).toBe(
    false,
  );
  fireEvent.click(screen.getByText("保存通知设置"));
  expect(await screen.findByText("通知设置已保存")).toBeVisible();
  const writes = call.mock.calls.filter(([, init]) => init?.method === "PUT");
  expect(writes).toHaveLength(1);
  expect(JSON.parse(String(writes[0][1]?.body)).rules.Wallets).toEqual({
    ...data.rules.Wallets,
    "1": {},
  });
});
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
it("saves the coverage target and review opt-in, and reads reconciled spending", async () => {
  call.mockImplementation(async (path) =>
    path.endsWith("review")
      ? {
          review: {
            Started: 1,
            Ends: 3601,
            Forecast: 12,
            Actual: 10,
            AbsError: 2,
            Verified: 1,
            Within: 1,
            Depleted: 0,
            Rows: [
              {
                Name: "站点",
                ID: "w",
                Valid: true,
                StartBalance: 30,
                EndBalance: 25,
                EndChecked: 3605,
                Recommended: 8,
                Credits: 5,
                Forecast: 12,
                Actual: 10,
                Reason: "",
              },
            ],
          },
        }
      : path.includes("keys?")
        ? { keys: [] }
        : settings,
  );
  render(<TelegramSettings />);
  const choice = await screen.findByLabelText("保障目标");
  expect(choice).toHaveValue("95");
  fireEvent.change(choice, { target: { value: "99" } });
  fireEvent.click(screen.getByLabelText("到期推送复盘"));
  fireEvent.click(screen.getByText("保存通知设置"));
  await waitFor(() =>
    expect(call.mock.calls.some(([, init]) => init?.method === "PUT")).toBe(
      true,
    ),
  );
  const [, init] = call.mock.calls.find(([, init]) => init?.method === "PUT")!;
  const payload = JSON.parse(String(init?.body));
  expect(payload.rules).toMatchObject({ Quantile: 99, Review: true });
  await waitFor(() => expect(screen.getByText("最近到期复盘")).toBeEnabled());
  fireEvent.click(screen.getByText("最近到期复盘"));
  expect(await screen.findByText(/站点 · 参与学习/)).toBeVisible();
  expect(screen.getByText(/确认到账 5.00/)).toBeVisible();
  expect(
    call.mock.calls.filter(([, init]) => init?.method === "POST"),
  ).toHaveLength(0);
});

it("compares the same horizon in a read-only wallet report and keeps rows on a failed refresh", async () => {
  const record = {
    ID: "a",
    Name: "站点甲",
    Legacy: { Samples: 5, Error: 27, Under: 2, MAE: 7 },
    Samples: 12,
    Effective: 9,
    Discounted: 4,
    Under: 3,
    OverBuffer: 1,
    Latest: 1,
    MAE: 1,
    Error: 12,
    BaselineError: 15,
    Factor: 0.9,
    Saved: null,
    Settled: 0,
    Learned: true,
    Manual: false,
    Calibrated: false,
  };
  let fail = false;
  call.mockImplementation(async (path) => {
    if (path.includes("learning?")) {
      if (fail) throw new Error("连接中断");
      const Hours = Number(path.split("hours=")[1]);
      return {
        Hours,
        Enabled: true,
        Sampled: 1,
        Rows: [{ ...record, Saved: Hours === 3 ? 0 : null }],
      };
    }
    return path.includes("keys?") ? { keys: [] } : settings;
  });
  render(<TelegramSettings />);
  fireEvent.click(await screen.findByText("学习效果"));
  expect(await screen.findByText("折合 9 个")).toBeVisible();
  for (const s of ["旧版参考 5 个", "旧版 27.0%", "旧版 40.0%"])
    expect(screen.getByText(s)).toBeVisible();
  expect(screen.getByLabelText("预测时长")).toHaveValue("8");
  for (const text of [
    "12.0%",
    "原规则 15.0%",
    "降低 3.0 个百分点",
    "0.90×",
    "暂无实充对照",
    "25.0%",
    "超余量 1 / 12",
  ])
    expect(screen.getByText(text)).toBeVisible();
  fireEvent.change(screen.getByLabelText("筛选学习钱包"), {
    target: { value: "xyz" },
  });
  expect(screen.getByText("没有匹配的钱包")).toBeVisible();
  fireEvent.change(screen.getByLabelText("筛选学习钱包"), {
    target: { value: "" },
  });
  fireEvent.change(screen.getByLabelText("预测时长"), {
    target: { value: "3" },
  });
  expect(await screen.findByText("0.00")).toBeVisible();
  fail = true;
  fireEvent.click(screen.getByRole("button", { name: "刷新" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("连接中断");
  expect(screen.getByText("0.00")).toBeVisible();
  expect(
    call.mock.calls.every(([, init]) => !init?.method || init.method === "GET"),
  ).toBe(true);
});
