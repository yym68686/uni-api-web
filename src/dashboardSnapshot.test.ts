import { expect, it } from "vitest";
import { emptyStats } from "./analytics";
import { clearDashboardSnapshots, readDashboardSnapshot, saveDashboardSnapshot } from "./dashboardSnapshot";
import type { Catalog, Metrics } from "./types";

const scope = JSON.stringify(["alice:all","primary::key-one","24h","all","all","gpt-6-astra","group1"]);
const row = {source_id:"primary", provider:"one", model:"gpt-6-astra", upstream_model:"gpt-6-astra",
  api_key:"secret", stats:{...emptyStats(), success:42, inflight:325, actual_cost_usd:123, token:"secret"}};
const catalog = {data:[row], password:"secret"} as unknown as Catalog;
const metrics = {data:[row], from:1, to:100, channel_spend:[{ amount:123 }], models:["x".repeat(3_000_000)]} as unknown as Metrics;
const write = (at = Date.now()) => saveDashboardSnapshot("alice",scope,at,catalog,metrics);
const name = () => Object.keys(localStorage).find(key => key.startsWith("uni-console-dashboard:"))!;

it("keeps the exact directory/history pair without probes, credentials, gauges or bills", () => {
  const at = Date.now() - 100;
  write(at);
  const raw = localStorage.getItem(name())!;
  expect(raw.length).toBeLessThan(2000);
  expect(raw).not.toMatch(/inflight|secret|actual_cost|channel_spend|api_key|password/);
  const saved = readDashboardSnapshot("alice",scope)!;
  expect(saved.at).toBe(at);
  expect(saved.catalog.data[0].provider).toBe("one");
  expect(saved.metrics.data[0].stats.success).toBe(42);
  expect(saved.metrics.data[0].stats.inflight).toBeUndefined();
  expect(row.stats.inflight).toBe(325);
  expect(readDashboardSnapshot("bob",scope)).toBeUndefined();
  for (const value of JSON.parse(scope)) expect(readDashboardSnapshot("alice",scope.replace(value,"changed"))).toBeUndefined();
});

it("ignores incompatible, corrupt, future and expired entries and clears on logout", () => {
  for (const at of [Date.now()+60000, Date.now()-31*60_000]) {
    write(at);
    expect(readDashboardSnapshot("alice",scope)).toBeUndefined();
  }
  write();
  const key = name();
  const original = JSON.parse(localStorage.getItem(key)!);
  for (const raw of ["not json", JSON.stringify({...original, version:2}), JSON.stringify({...original, catalog:{data:[null]}})]) {
    localStorage.setItem(key,raw);
    expect(readDashboardSnapshot("alice",scope)).toBeUndefined();
  }
  clearDashboardSnapshots();
  expect(localStorage.getItem(key)).toBeNull();
});

it("never replaces the last good result with partial or oversized results", () => {
  const at = Date.now()-1000;
  write(at);
  saveDashboardSnapshot("alice",scope,Date.now(),{...catalog,unavailable_sources:["primary"]},metrics);
  saveDashboardSnapshot("alice",scope,Date.now(),catalog,{...metrics,unavailable_sources:["primary"]});
  saveDashboardSnapshot("alice",scope,Date.now(),catalog,{...metrics,data:[{...metrics.data[0], provider:"值".repeat(1_100_000)}]});
  expect(readDashboardSnapshot("alice",scope)?.at).toBe(at);
});
