import { useEffect, useMemo, useState } from "react";
import type { OverviewChannelProfit, OverviewProfitSummary } from "./overviewProfit";

const prefix = "uni-console-overview-profit:";
const ttl = 30 * 60_000;
const maxEntries = 8;
const maxBytes = 128_000;
type Scope = [key: string, window: string];
type Snapshot = {
  from: number;
  to: number;
  timezone?: string;
  checkedAt: number;
  profit: OverviewProfitSummary & { amount: number };
};

const storageKey = (account: string) => prefix + "v2:" + JSON.stringify([location.origin, account]);
const isNumber = (value: unknown) => typeof value === "number" && Number.isFinite(value);
const validRank = (value: OverviewChannelProfit) => value && typeof value.id === "string" &&
  isNumber(value.amount) && typeof value.provisional === "boolean" && value.row &&
  typeof value.row.provider === "string" && typeof value.row.model === "string" &&
  [value.row.source_id, value.row.source_name, value.row.provider_name, value.row.observation_name]
    .every(field => field === undefined || typeof field === "string");

function read(account: string): [string, Snapshot][] {
  try {
    const raw = localStorage.getItem(storageKey(account));
    if (!raw || raw.length > maxBytes) return [];
    const entries: [string, Snapshot][] = JSON.parse(raw);
    if (!Array.isArray(entries) || entries.length > maxEntries) return [];
    return entries.filter(([key, value]) => {
      const profit = value?.profit;
      return typeof key === "string" && !!profit && isNumber(profit.amount) &&
        [profit.counted, profit.omitted].every(n => Number.isInteger(n) && n >= 0) &&
        [profit.pending, profit.failed, profit.provisional].every(flag => typeof flag === "boolean") &&
        [profit.gains, profit.losses].every(rows => Array.isArray(rows) && rows.length <= 8 && rows.every(validRank)) &&
        validRange(value) && (value.timezone === undefined || typeof value.timezone === "string");
    });
  } catch { return []; }
}

function validRange(value: Snapshot) {
  const now = Date.now();
  return isNumber(value.from) && isNumber(value.to) && value.from <= value.to &&
    isNumber(value.checkedAt) && value.checkedAt > 0 && value.checkedAt <= now &&
    now - value.checkedAt <= ttl;
}

function sameCalendarPeriod(snapshot: Snapshot, window: string) {
  if (!["today", "week", "month", "year"].includes(window)) return true;
  if (!snapshot.timezone) return false;
  try {
    const format = new Intl.DateTimeFormat("en-CA", { timeZone: snapshot.timezone,
      year: "numeric", month: "2-digit", day: "2-digit" });
    const period = (time: number) => {
      const parts = Object.fromEntries(format.formatToParts(time).map(part => [part.type, part.value]));
      const day = Date.UTC(+parts.year, +parts.month - 1, +parts.day);
      if (window === "today") return day;
      if (window === "week") return day - ((new Date(day).getUTCDay() + 6) % 7) * 86_400_000;
      return window === "month" ? `${parts.year}-${parts.month}` : parts.year;
    };
    return period(snapshot.to * 1_000) === period(Date.now());
  } catch { return false; }
}

export function useOverviewProfitSnapshot(account: string, [key, window]: Scope, current?: Snapshot) {
  const saved = useMemo(() => account ? read(account).find(([scope]) => scope === key)?.[1] : undefined, [account, key]);
  const [last, setLast] = useState<{ account: string; key: string; snapshot: Snapshot }>();
  useEffect(() => {
    if (!account || !current || !validRange(current)) return;
    setLast({ account, key, snapshot: current });
    try {
      const entries = read(account);
      const previous = entries.find(([scope]) => scope === key)?.[1];
      if (previous && (previous.to > current.to || previous.to === current.to && previous.checkedAt >= current.checkedAt)) return;
      const raw = JSON.stringify([[key, current], ...entries.filter(([scope]) => scope !== key)].slice(0, maxEntries));
      if (raw.length <= maxBytes) localStorage.setItem(storageKey(account), raw);
    } catch { /* Persistence is optional; the open page still retains the result. */ }
  }, [account, key, current]);
  const result = last?.account === account && last.key === key ? last.snapshot : saved;
  return result && validRange(result) && sameCalendarPeriod(result, window) ? result : undefined;
}

export function clearOverviewProfitSnapshots() {
  try {
    for (const name of Object.keys(localStorage)) if (name.startsWith(prefix)) localStorage.removeItem(name);
  } catch { /* Storage may be unavailable. */ }
}

export type OverviewProfitSnapshot = Snapshot;
