import { render, screen, within } from "@testing-library/react";
import { expect, it } from "vitest";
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
