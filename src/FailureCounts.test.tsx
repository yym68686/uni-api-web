import { render, screen, within } from "@testing-library/react";
import { expect, it } from "vitest";
import { StreamGapCounts } from "./StreamGapCounts";
import { FailureCounts } from "./FailureCounts";
import type { Channel } from "./types";

it("shows scoped reason counts once and keeps missing historical reasons separate", () => {
  render(
    <FailureCounts
      channels={
        [
          {
            stats: {
              failed: 8,
              failure_reasons: {
                responses_max_output_tokens: 2,
                missing_response_completed: 2,
                empty_access_programs: 1,
                upstream_http_429: 1,
              },
            },
          },
          {
            stats: {
              failed: 2,
              failure_reasons: { responses_max_output_tokens: 2 },
            },
          },
        ] as unknown as Channel[]
      }
    />,
  );
  const region = within(screen.getByRole("region", { name: "失败原因次数" }));
  for (const [label, value] of [
    ["输出达到上限", "4 次"],
    ["缺少完成事件", "2 次"],
    ["access_programs 为空", "1 次"],
    ["上游 HTTP 429", "1 次"],
    ["历史记录未采集失败分类", "2 次"],
  ]) {
    expect(
      within(region.getByText(label).parentElement!).getByText(value),
    ).toBeVisible();
  }
  expect(region.getByText("10 次")).toBeVisible();
});

it("shows the empty result without explanatory prose", () => {
  render(<FailureCounts channels={[]} />);
  expect(screen.getByText("当前范围暂无失败记录")).toBeVisible();
  expect(screen.queryByText(/首字延迟沿用列表口径/)).not.toBeInTheDocument();
});

it("names compaction failures separately from successful fallback attempts", () => {
  render(<FailureCounts channels={[{ stats: { success: 7, failed: 4, failure_reasons: {
    compaction_invalid_output: 2, compaction_stream_failed: 1, compaction_unsupported: 1,
  } } }] as unknown as Channel[]} summary />);
  expect(screen.getByText("压缩响应无效")).toBeVisible();
  expect(screen.getByText("压缩响应中断")).toBeVisible();
  expect(screen.getByText("渠道不支持压缩")).toBeVisible();
  expect(screen.getByText("7 次")).toBeVisible();
});

it("weights silence by measured attempts and separates missing history", () => {
  const legacy = { stats: { success: 200 } } as Channel;
  const { rerender } = render(<StreamGapCounts channels={[legacy]} />);
  expect(screen.getByText("暂无样本")).toBeInTheDocument();
  expect(screen.queryByRole("table")).toBeNull();
  const row = (samples: number, n: number) => ({
    stats: { success: samples, stream_gaps: { samples,
      transport_30: n, transport_60: n, transport_120: n,
      output_30: samples, output_60: samples, output_120: samples,
      transport_120_success: n, output_120_success: samples,
      max_transport_ms: n * 120000, max_output_ms: n * 120000 + 120000 } },
  }) as Channel;
  rerender(<StreamGapCounts channels={[row(1,1), row(9,0), legacy]} />);
  const table = within(screen.getByRole("table"));
  expect(table.getByRole("row", { name: /≥120 秒/ })).toHaveTextContent("1 次 (10.0%)10 次 (100.0%)");
  expect(table.getByRole("row", { name: /其中成功/ })).toHaveTextContent("1 次10 次");
  expect(table.getByRole("row", { name: /最长/ })).toHaveTextContent("120.00 s240.00 s");
});
