import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, expect, it, vi } from "vitest";
import { hasStreamWarning, type AstraStreamSignals } from "./AstraStreamSignals";
import { CheckVerdict, QualityEvidence, type ChannelCheck } from "./ChannelChecks";
import { QualityHistory } from "./QualityHistory";
import { astraQualityModel63 } from "./modelQuality";

const sample: AstraStreamSignals = {
  hit_098: true, explicit_null: false,
  events: [
    { stage: "created", top_p: "0.98", access_programs: "standard" },
    { stage: "completed", top_p: "1", access_programs: "standard" },
  ],
};
const check: ChannelCheck = {
  model: astraQualityModel63, source_id: "one", provider: "channel", text: "#",
  checked_at: 123, duration_ms: 700, verdict: "pass", stream_signals: sample,
};

afterEach(() => vi.unstubAllGlobals());

it("shows a stream warning separately from the unchanged verdict and keeps early evidence", () => {
  const view = render(<><CheckVerdict result={check} /><QualityEvidence result={check} /></>);
  expect(screen.getByText("不降智")).toBeVisible();
  expect(screen.getByLabelText("流式回执需复核")).toBeVisible();
  expect(screen.getByText("创建 · top_p=0.98 · cyber=standard")).toBeVisible();
  expect(screen.getByText("完成 · top_p=1 · cyber=standard")).toBeVisible();
  view.rerender(<CheckVerdict result={{ ...check, stream_signals: undefined }} />);
  expect(screen.queryByLabelText("流式回执需复核")).not.toBeInTheDocument();
  expect(hasStreamWarning({ ...sample, requested_098: true })).toBe(false);
  expect(hasStreamWarning({ ...sample, requested_098: true, explicit_null: true })).toBe(true);
});

it("compares only scorable loaded history, counting overlapping hits once and excluding unknowns", async () => {
  const user = userEvent.setup();
  const client = new QueryClient();
  const clean: AstraStreamSignals = { ...sample, hit_098: false, events: sample.events.slice(1) };
  function row(id: number, signals?: AstraStreamSignals, verdict = "pass") {
    return { id: String(id), model: check.model, checked_at: id, verdict, successful: verdict !== "error",
      result: { ...check, stream_signals: signals } };
  }
  vi.stubGlobal("fetch", vi.fn(async (url: string) => Response.json(url.includes("before=2")
    ? { data: [row(1, clean)], next: "" }
    : { data: [
      row(9, sample, "fail"), row(8, { ...sample, explicit_null: true }),
      row(7, { ...clean, explicit_null: true }, "fail"),
      row(6, clean), row(5), row(4, sample, "error"), row(3, { ...sample, requested_098: true }),
      row(2, { ...clean, events: [{ stage: "completed", top_p: "missing", access_programs: "missing" }] }),
    ], next: "2" })));
  const view = render(<QueryClientProvider client={client}>
    <QualityHistory path="/v1/sources/one/channel-checks/history?provider=channel&model=gpt-6.3-astra" compareStreams />
  </QueryClientProvider>);
  await user.click(screen.getByRole("button", { name: "查看降智检测历史" }));
  await user.click(await screen.findByText("按流式回执对比字形通过率"));
  expect(await screen.findByText(/已加载 8 条，纳入 4 条/)).toBeVisible();
  const counts = (name: string) => within(screen.getByText(name).parentElement!);
  expect(counts("仅 top_p=0.98").getByText("0/1 · 0.0%")).toBeVisible();
  expect(counts("两项均命中").getByText("1/1 · 100.0%")).toBeVisible();
  expect(counts("仅 access_programs=null").getByText("0/1 · 0.0%")).toBeVisible();
  const warning = screen.getAllByText("回执提示")[0];
  await user.click(warning);
  expect(within(warning.parentElement!).getByText("回执需复核 · top_p=0.98")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "加载更早记录" }));
  expect(await screen.findByText(/已加载 9 条，纳入 5 条/)).toBeVisible();
  expect(counts("未命中且完成时为 1 + standard").getByText("2/2 · 100.0%")).toBeVisible();
  view.unmount();
  client.clear();
});
