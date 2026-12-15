import { renderHook } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { clearDashboardSnapshots } from "./dashboardSnapshot";
import { useOverviewProfitSnapshot, type OverviewProfitSnapshot } from "./overviewProfitSnapshot";

it("isolates persisted profits by account and all filters, does not cross a calendar boundary, and clears on logout", () => {
  const clock = vi.spyOn(Date, "now").mockReturnValue(Date.parse("2026-12-01T15:59:00Z"));
  const checkedAt = Date.now();
  const snapshot: OverviewProfitSnapshot = { from: checkedAt / 1000 - 300, to: checkedAt / 1000,
    timezone: "Asia/Shanghai", checkedAt, profit: {amount: 1, counted: 1, omitted: 0, pending: false,
      failed: false, provisional: false, gains: [], losses: []} };
  const scope = ["source", "key", "today", "model", "endpoint", "stream"];
  const hook = (account: string, selected: string[], current?: OverviewProfitSnapshot) =>
    renderHook(() => useOverviewProfitSnapshot(account, [JSON.stringify(selected), selected[2]], current));
  try {
    const oldKey = "uni-console-overview-profit:v1:" + JSON.stringify([location.origin, "alice"]);
    localStorage.setItem(oldKey, JSON.stringify([[JSON.stringify(scope), snapshot]]));
    expect(hook("alice", scope).result.current).toBeUndefined();
    hook("alice", scope, snapshot).unmount();
    const reload = hook("alice", scope);
    expect(reload.result.current).toEqual(snapshot);
    reload.unmount();
    expect(hook("bob", scope).result.current).toBeUndefined();
    scope.forEach((_, i) => {
      expect(hook("alice", scope.map((value, j) => i === j ? `${value}-other` : value)).result.current).toBeUndefined();
    });
    clock.mockReturnValue(checkedAt + 120_000);
    expect(hook("alice", scope).result.current).toBeUndefined();
    clock.mockReturnValue(checkedAt);
    clearDashboardSnapshots();
    expect(localStorage.getItem(oldKey)).toBeNull();
    expect(hook("alice", scope).result.current).toBeUndefined();
  } finally {
    clearDashboardSnapshots();
    clock.mockRestore();
  }
});
