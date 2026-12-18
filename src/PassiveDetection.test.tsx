import { fireEvent, render, screen } from "@testing-library/react";
import * as Tooltip from "@radix-ui/react-tooltip";
import { expect, it } from "vitest";
import { PassiveDetails, PassiveDetection } from "./PassiveDetection";
import { matchesPassive, passiveSummary } from "./passive";
import { sortChannels } from "./channelSorting";
import { validateFilters } from "./preferences";
import type { Channel } from "./types";

const row = (provider: string, stats: object) =>
  ({ provider, model: "gpt-6.3-astra", stats }) as Channel;
const dual = row("dual", {
  passive: {
    samples: 10,
    checked: 8,
    suspect: 1,
    successful: 1,
    explicit_null: 1,
    standard: 7,
    unexpected_098: 1,
    top_checked: 8,
    top_098: 1,
    top_one: 7,
    top_missing: 2,
    access_missing: 2,
  },
});
const legacy = row("old", { success: 23 });
const partial = row("partial", {
  token_verified_count: 12,
  token_abnormal_count: 0,
});

it("counts categories separately and opens deduplicated attempt evidence", async () => {
  render(
    <Tooltip.Provider>
      <PassiveDetection channels={[dual, legacy, partial]} />
    </Tooltip.Provider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "被动检测 · 2 项异常" }));
  const dialog = await screen.findByRole("dialog");
  expect(dialog).toHaveTextContent("1 / 8 · 12.5%");
  expect(dialog).toHaveTextContent("0 / 12");
  expect(dialog).toHaveTextContent("其中成功 / 原规则拦截");
  fireEvent.click(screen.getByLabelText("关闭被动检测"));
});
it("distinguishes partial, missing and complete measurements", () => {
  expect(passiveSummary([legacy]).label).toBe("无样本");
  expect(passiveSummary([partial]).label).toBe("已测 1/4");
  expect(
    passiveSummary([
      row("missing", {
        passive: { samples: 12, access_missing: 12, top_missing: 12 },
      }),
    ]).label,
  ).toBe("字段不足");
  const good = row("all", {
    passive: {
      samples: 1,
      checked: 1,
      standard: 1,
      top_checked: 1,
      top_one: 1,
    },
    stream_gaps: { samples: 1, output_120: 0 },
    token_verified_count: 1,
  });
  expect(passiveSummary([good]).label).toBe("正常");
  expect(matchesPassive(dual, "sampling")).toBe(true);
  expect(matchesPassive(partial, "any")).toBe(false);
  expect(matchesPassive(dual, "successful")).toBe(true);
  expect(validateFilters({ passiveFilter: "sampling" }).passiveFilter).toBe(
    "sampling",
  );
  expect(validateFilters({ passiveFilter: "junk" }).passiveFilter).toBe("");
  for (const field of ["sampling", "accessNull", "passive"] as const)
    expect(
      sortChannels([legacy, dual, good], [{ field, direction: "desc" }], {
        checks: new Map(),
      }).map((r) => r.provider),
    ).toEqual(["dual", "all", "old"]);
});

it.each([true, false])(
  "appends the weighted Token multiplier to the count (compact=%s)",
  (compact) => {
    const item = (n: number, mean: number | null) =>
      row("token", {
        token_verified_count: 10,
        token_abnormal_count: n,
        token_abnormal_mean_ratio: mean,
      });
    const { rerender } = render(
      <PassiveDetails
        compact={compact}
        channels={[item(1, 2), item(3, 1.5)]}
      />,
    );
    const value = () =>
      screen.getByText("OpenAI Token 异常").nextElementSibling;
    expect(value()).toHaveTextContent("4 / 20 · 20.0% · 1.63×");
    expect(screen.queryByText("异常平均倍数")).not.toBeInTheDocument();
    rerender(<PassiveDetails compact={compact} channels={[item(1, null)]} />);
    expect(value()).not.toHaveTextContent("×");
    rerender(<PassiveDetails compact={compact} channels={[item(0, 2)]} />);
    expect(value()).not.toHaveTextContent("×");
  },
);
