import { controlRequest } from "./api";
import { balanceSite, scheduleBalance } from "./balanceRequests";
import type { QueryClient } from "@tanstack/react-query";

export interface AccountBalance {
  amount: number | null;
  status: string;
  checked_at: number;
  provider_kind?: string;
  error_reason?: string;
  refresh_required?: boolean;
}

export async function refreshAccountBalanceAfterLogin(client: QueryClient, user: string, id: string) {
  const queryKey = ["site-account-balance", user, id];
  await client.cancelQueries({ queryKey, exact: true });
  await client.invalidateQueries({ queryKey, exact: true });
}

type WalletRead = {
  id: string;
  signal: AbortSignal;
  resolve: (balance: AccountBalance | undefined) => void;
  reject: (error: unknown) => void;
};
const queued = new Map<string, WalletRead[]>();

// A microtask combines sibling queries without sharing query state, error
// status or cancellation between wallets. No response is retained here.
function readFreshWallets(user: string, id: string, signal: AbortSignal) {
  return new Promise<AccountBalance | undefined>((resolve, reject) => {
    const items = queued.get(user) ?? [];
    if (!items.length) {
      queued.set(user, items);
      queueMicrotask(() => {
        queued.delete(user);
        const live = items.filter(item => {
          if (!item.signal.aborted) return true;
          item.reject(item.signal.reason);
          return false;
        });
        for (let i = 0; i < live.length; i += 32) void readBatch(live.slice(i, i + 32));
      });
    }
    items.push({ id, signal, resolve, reject });
  });
}

async function readBatch(items: WalletRead[]) {
  if (items.length < 3) {
    for (const item of items) item.resolve(undefined);
    return;
  }
  const controller = new AbortController();
  const cancel = () => {
    if (items.every(item => item.signal.aborted)) controller.abort();
  };
  for (const item of items) item.signal.addEventListener("abort", cancel);
  try {
    const params = new URLSearchParams(items.map(({ id }) => ["id", id]));
    const result = await controlRequest<{data: Record<string, AccountBalance>}>(
      "/v1/sub2api/account-balances?" + params, { signal: controller.signal },
    );
    for (const item of items) {
      if (item.signal.aborted) item.reject(item.signal.reason);
      else {
        const balance = result?.data && !Array.isArray(result.data) && Object.hasOwn(result.data, item.id)
          ? result.data[item.id] : undefined;
        item.resolve(balance && typeof balance.checked_at === "number" && typeof balance.status === "string" &&
          (balance.amount === null || Number.isFinite(balance.amount)) ? balance : undefined);
      }
    }
  } catch (error) {
    // Older servers lack the bulk endpoint. Never fan out an auth or service error.
    for (const item of items) {
      if (error instanceof Error && "status" in error && error.status === 404) item.resolve(undefined);
      else item.reject(error);
    }
  } finally {
    for (const item of items) item.signal.removeEventListener("abort", cancel);
  }
}

// A wallet belongs to an account, not a channel, model, source or time filter.
// Every view uses the same query so a refresh updates all references together.
export function accountBalanceQuery(user: string, id: string, base?: string) {
  return {
    queryKey: ["site-account-balance", user, id],
    queryFn: async ({ signal }: { signal: AbortSignal }) => {
      const cached = await readFreshWallets(user, id, signal);
      signal.throwIfAborted();
      return cached ?? scheduleBalance(
        balanceSite(base, `account:${id}`),
        () => controlRequest<AccountBalance>(
          `/v1/sub2api/accounts/${encodeURIComponent(id)}/balance`,
          { signal },
        ),
        signal,
      );
    },
    retry: false,
    staleTime: 60_000,
  };
}
