import { useEffect, useRef, type RefObject } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, controlRequest, currentBlockingControlWriteGeneration, currentControlWriteGeneration } from "./api";
import { managementReadTrace } from "./managementReadTrace";
import type { ManagementReadTrace } from "./managementReadTrace";
import { createManagementReadTriggers, managementReadTrigger } from "./managementReadTrigger";
import type { ManagementReadTrigger } from "./managementReadTrigger";
import {
  decodeManagementPage,
  managementPageMediaType,
} from "./managementQueryWire";
import type {
  ManagementRow,
  ManagedChannel,
  ConfiguredCheck,
} from "./channelManagement";
import type { SubAccount } from "./Sub2apiChecks";
import type { SubFilters } from "./sub2apiPreferences";
import type { InstalledChannel } from "./sub2apiImports";
import type { Routes } from "./channelRouteData";
import type { ModelPrice } from "./types";
import type { OptimizationDestination, OptimizationScopeRow, OptimizationSnapshot } from "./channelOptimizationPlan";
import type { FingerprintTarget, FingerprintRecord } from "./ModelFingerprints";

export interface ManagementPage {
  format: "management-page-v1";
  owner?: string;
  revision: string;
  read_at_ms: number;
  metadata_version?: string;
  rows: ManagementRow[];
  total: number;
  eligible_count: number;
  offset: number;
  page_size: 25;
  next_cursor?: string;
  previous_cursor?: string;
  selection_token: string;
  accounts: SubAccount[];
  rates: number[];
  platforms: string[];
  models: string[];
  detection_models: string[];
  context: {
    prices: ModelPrice[];
    imports: InstalledChannel[];
    routes: Record<string, Routes>;
    fingerprints: Record<
      string,
      { target: FingerprintTarget; record?: FingerprintRecord }[]
    >;
    fingerprint_models: string[];
  };
}

export interface ManagementPagePosition {
  owner: string;
  filter: string;
  cursor: string;
}

export interface ManagementNavigation extends ManagementPagePosition {
  action: "reset" | "next" | "previous";
  started: number;
}

declare global {
  var __uniManagementBootstrap:
    | {
        owner: string;
        filters: string;
        startedAt: number;
        controller: AbortController;
        result: Promise<ManagementPage>;
        overview?: boolean;
      }
    | undefined;
}

const managementReadTimings = new WeakMap<
  ManagementPage,
  { started: number; decoded: number; trigger: ManagementReadTrigger; transport?: ManagementReadTrace; navigation?: Pick<ManagementNavigation, "action" | "started"> }
>();
const managementPageGeneration = new WeakMap<ManagementPage, number>();

export interface ManagementSelection {
  format: "management-selection-v1";
  revision: string;
  read_at_ms: number;
  rows: ManagementRow[];
  eligible: ManagementRow[];
  total: number;
  eligible_count: number;
  input: {
    accounts: SubAccount[];
    channels: ManagedChannel[];
    imports: InstalledChannel[];
    checks: ConfiguredCheck[];
    fingerprints?: FingerprintRecord[] | null;
    routes: Record<string, Routes>;
    unavailable_sources: string[] | null;
    unavailable_imports: string[] | null;
  };
  prices: ModelPrice[];
}

export interface ManagementOptimizationPreview extends Omit<ManagementSelection, "format"> {
  format: "management-optimization-preview-v1";
  owner: string;
  filters: SubFilters;
  fingerprint_reference?: string;
  import_destinations?: OptimizationDestination[];
}

interface CompactManagementOptimizationPreview
  extends Omit<ManagementOptimizationPreview, "format" | "eligible" | "eligible_count" | "rows"> {
  format: "management-optimization-preview-v2";
  rows: OptimizationScopeRow[];
}
type OptimizationPreview = ManagementOptimizationPreview | CompactManagementOptimizationPreview;

export interface ManagementTierSelection extends Pick<ManagementSelection, "revision" | "read_at_ms" | "total" | "eligible_count" | "eligible"> {
  format: "management-tier-selection-v1";
  imports: InstalledChannel[];
  checks: ConfiguredCheck[];
}

const path = (
  filters: SubFilters,
  token?: { cursor?: string; selection?: string; refreshCursor?: boolean; selectedReceipts?: boolean },
) => {
  // Keep default reads compatible with the previous backend during rollout.
  // A requested exclusion must always reach the server, including selections.
  const { excludeName, fast, ultrafast, ...existingFilters } = filters;
  const query = new URLSearchParams({ filters: JSON.stringify({
    ...existingFilters, ...(excludeName ? { excludeName } : {}),
    ...(fast ? { fast } : {}), ...(ultrafast ? { ultrafast } : {}),
  }) });
  if (token?.cursor) { query.set("cursor", token.cursor); if(token.refreshCursor)query.set("refresh_cursor","1"); }
  if (token?.selection) query.set("selection", token.selection);
  if (token?.selectedReceipts && filters.model && !token.selection) query.set("receipt_view", "selected");
  if (token?.selectedReceipts && filters.model && !token.selection) query.set("model_view", "selected");
  return `/v1/channel-management/query?${query}`;
};
const count = (value: unknown): value is number =>
  Number.isSafeInteger(value) && (value as number) >= 0;
const uniqueRows = (rows: ManagementRow[]) =>
  rows.every(
    (row) =>
      typeof row?.id === "string" &&
      row.id &&
      row.account &&
      row.target &&
      Array.isArray(row.checks),
  ) && new Set(rows.map((row) => row.id)).size === rows.length;

const metadataVersion = /^[a-f0-9]{64}$/;
type ManagementMetadata = Pick<ManagementPage, "rates" | "platforms" | "models" | "detection_models"> &
  Pick<ManagementPage["context"], "prices" | "fingerprint_models">;
let managementMetadata: { owner: string; version: string; fields: ManagementMetadata } | undefined;

function rememberManagementMetadata(owner: string, page: ManagementPage) {
  if (page.owner !== owner || !page.metadata_version || !metadataVersion.test(page.metadata_version)) return;
  const { rates, platforms, models, detection_models, context: { prices, fingerprint_models } } = page;
  managementMetadata = { owner, version: page.metadata_version, fields: { rates, platforms, models, detection_models, prices, fingerprint_models } };
}

function fillManagementMetadata(page: ManagementPage, known?: typeof managementMetadata): ManagementPage {
  if (!known || page.owner !== known.owner || page.metadata_version !== known.version || !page.context) return page;
  const { rates, platforms, models, detection_models, prices, fingerprint_models } = known.fields;
  if ([page.rates, page.platforms, page.models, page.detection_models, page.context.prices, page.context.fingerprint_models].some(v => v !== null)) return page;
  return { ...page, rates, platforms, models, detection_models, context: { ...page.context, prices, fingerprint_models } };
}

export async function readManagementPage(
  filters: SubFilters,
  cursor: string,
  signal: AbortSignal,
  owner?: string,
  trigger: ManagementReadTrigger = "unspecified",
  includePrices = false,
  overview = false,
): Promise<ManagementPage> {
  if (owner) {
    const bootstrap = globalThis.__uniManagementBootstrap;
    delete globalThis.__uniManagementBootstrap;
    if (bootstrap) {
      if (
        !cursor && !includePrices && Boolean(bootstrap.overview) === overview &&
        bootstrap.owner === owner &&
        bootstrap.filters === JSON.stringify(filters) &&
        Date.now() - bootstrap.startedAt < 10_000
      ) {
        const abort = () => bootstrap.controller.abort(signal.reason);
        if (signal.aborted) abort();
        else signal.addEventListener("abort", abort, { once: true });
        try {
          const early = await bootstrap.result;
          const page = validateManagementPage(early);
          signal.throwIfAborted();
          // Older backends do not attest the owner, so negotiate a normal
          // authenticated read rather than accept an unbound early response.
          if (page.owner === owner) {
            const timing = managementReadTimings.get(early);
            if (timing) managementReadTimings.set(page, timing);
            rememberManagementMetadata(owner, page);
            return page;
          }
        } finally {
          signal.removeEventListener("abort", abort);
        }
      }
      bootstrap.controller.abort();
    }
  }
  // Capture the exact version sent with this request. A concurrent refresh
  // may install a new one before the response arrives.
  const known = owner && managementMetadata?.owner === owner ? managementMetadata : undefined;
  const started = performance.now();
  const read = (refreshCursor: boolean, selectedReceipts = !!filters.model) => controlRequest<unknown>(path(filters, { cursor, refreshCursor, selectedReceipts }), {
    signal,
    cache: "no-cache",
    headers: {
      Accept: managementPageMediaType,
      ...(includePrices ? {} : { "X-Console-Management-View": overview ? "overview-v1" : "list-v1" }),
      "X-Console-Current-Validation": "1",
      "X-Console-Management-Metadata": known?.version ?? "1",
      "X-Console-Read-Trigger": managementReadTrigger(trigger),
    },
  });
  let response: unknown;
  try { response = await read(!!cursor); }
  catch (error) {
    // A frontend can precede the API during a rolling release. Only the old
    // parser's exact unsupported-parameter response permits a complete legacy
    // read without the new receipt projection or cursor refresh parameter.
    if ((!cursor && !filters.model) || !(error instanceof ApiError) || error.status !== 400 || error.message.trim() !== "筛选参数无效") throw error;
    response = await read(false, false);
  }
  signal.throwIfAborted();
  const page = validateManagementPage(response, known);
  if (page.rows.some(row => row.target.receipt_model && row.target.receipt_model !== filters.model))
    throw Error("渠道回执模型范围不一致，请重新读取");
  if (page.rows.some(row => row.target.summary_model && (row.target.summary_model !== filters.model || row.target.receipt_model !== filters.model || row.configured)))
    throw Error("渠道摘要模型范围不一致，请重新读取");
  if (owner && page.owner && page.owner !== owner)
    throw Error("登录账号已变化，请重新读取");
  if (owner) rememberManagementMetadata(owner, page);
  managementReadTimings.set(page, { started, decoded: performance.now(), trigger: managementReadTrigger(trigger), transport: managementReadTrace(response) });
  return page;
}

function validateManagementPage(response: unknown, known?: typeof managementMetadata): ManagementPage {
  const page = fillManagementMetadata(decodeManagementPage(response), known);
  if (
    page.format !== "management-page-v1" ||
    !page.revision ||
    !page.selection_token ||
    !count(page.read_at_ms) ||
    !count(page.total) ||
    !count(page.eligible_count) ||
    page.eligible_count > page.total ||
    !count(page.offset) ||
    page.offset % 25 ||
    page.page_size !== 25 ||
    page.offset > page.total ||
    !Array.isArray(page.rows) ||
    page.rows.length !== Math.min(25, page.total - page.offset) ||
    !uniqueRows(page.rows) ||
    !Array.isArray(page.accounts) ||
    page.accounts.some(
      (account) =>
        !Array.isArray(account.targets) || account.targets.length > 0,
    ) ||
    !Array.isArray(page.rates) ||
    !Array.isArray(page.platforms) ||
    !Array.isArray(page.models) ||
    !Array.isArray(page.detection_models) ||
    (page.offset + page.rows.length < page.total && !page.next_cursor) ||
    (page.offset > 0 && !page.previous_cursor)
  ) {
    throw Error("渠道分页数据不完整，请重新读取");
  }
  if (
    !page.context ||
    !Array.isArray(page.context.prices) ||
    !Array.isArray(page.context.imports) ||
    !page.context.routes ||
    !page.context.fingerprints ||
    !Array.isArray(page.context.fingerprint_models) ||
    page.rows.some((row) => !Array.isArray(page.context.fingerprints[row.id]))
  )
    throw Error("渠道显示数据不完整，请重新读取");
  return page;
}

export function managementPageQueryKey(
  owner: string,
  filters: SubFilters,
  cursor = "",
  includePrices = false,
  overview = false,
) {
  return ["management-query", owner, filters, cursor, ...(includePrices ? ["prices"] : overview ? ["overview"] : [])] as const;
}

export function prefetchManagementPage(
  client: ReturnType<typeof useQueryClient>,
  owner: string,
  filters: SubFilters,
  cursor: string,
  includePrices = false,
  overview = false,
) {
  if (!owner || !cursor) return;
  const queryKey = managementPageQueryKey(owner, filters, cursor, includePrices, overview);
  const existing = client.getQueryState<ManagementPage>(queryKey);
  if (
    existing?.data &&
    !existing.isInvalidated &&
    managementPageGeneration.get(existing.data) === currentControlWriteGeneration() &&
    Date.now() - existing.dataUpdatedAt < 60_000
  ) {
    return;
  }
  void client.prefetchQuery({
    queryKey,
    queryFn: async ({ signal }) => {
      const generation = currentControlWriteGeneration();
      const page = await readManagementPage(filters, cursor, signal, owner, "page_change", includePrices, overview);
      managementPageGeneration.set(page, generation);
      return page;
    },
    staleTime: 60_000,
    gcTime: 90_000,
  });
}

// The same owner, filters, page and projection can reuse a recent validation.
// Stale pages stay visible during validation, but cannot authorize actions.
export function useManagementPage(
  owner: string,
  filters: SubFilters,
  cursor = "",
  navigation?: RefObject<ManagementNavigation | undefined>,
  includePrices = false,
  overview = false,
) {
  const client = useQueryClient();
  const triggers = useRef<ReturnType<typeof createManagementReadTriggers> | undefined>(undefined);
  if (!triggers.current) triggers.current = createManagementReadTriggers();
  useEffect(() => {
    const refresh = () => {
      triggers.current!.acceptedWrite(owner);
      void client.invalidateQueries({ queryKey: ["management-query", owner] });
    };
    window.addEventListener("uni-console-control-write", refresh);
    return () =>
      window.removeEventListener("uni-console-control-write", refresh);
  }, [client, owner]);
  const queryKey = managementPageQueryKey(owner, filters, cursor, includePrices, overview);
  const scope = JSON.stringify(queryKey);
  const query = useQuery({
    queryKey,
    queryFn: async ({ signal }) => {
      const generation = currentControlWriteGeneration();
      const filter = JSON.stringify(filters);
      const position = navigation?.current;
      const matches = position?.owner === owner && position.filter === filter && position.cursor === cursor;
      if (matches && navigation) navigation.current = undefined;
      const page = await readManagementPage(filters, cursor, signal, owner, triggers.current!.next(owner, filter, cursor), includePrices, overview);
      managementPageGeneration.set(page, generation);
      const timing = managementReadTimings.get(page);
      if (timing && matches && position.started <= timing.started) {
        timing.navigation = { action: position.action, started: position.started };
      }
      return page;
    },
    enabled: !!owner,
    // Retry a conflicting first-page read once. Cursors are tied to the old
    // revision, and submitting an action always needs explicit confirmation.
    retry: (attempt, error) => !cursor && attempt === 0 && error instanceof ApiError && error.status === 409,
    retryDelay: 350,
    staleTime: query => query.state.data &&
      managementPageGeneration.get(query.state.data) === currentControlWriteGeneration() ? 60_000 : 0,
    gcTime: 90_000,
    // Keep validation independent of focus, reconnect and polling.
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    structuralSharing: false,
    refetchInterval: false,
  });
  useEffect(() => {
    // Bound inactive pages during fast filter/page exploration. Never evict
    // an observed, fetching or still-prefetching query.
    const cache = client.getQueryCache();
    const pages = cache.findAll({ queryKey: ["management-query", owner] })
      .filter(item => !item.getObserversCount() && item.state.fetchStatus === "idle")
      .sort((a, b) => b.state.dataUpdatedAt - a.state.dataUpdatedAt);
    for (const page of pages.slice(6)) cache.remove(page);
  }, [client, owner, scope, query.dataUpdatedAt]);
  // A matching in-memory snapshot can paint immediately on remount. Keep the
  // last validated page mounted while a new filter or page is read.
  const displayed = useRef<{owner:string;scope:string;page:ManagementPage;model:string}|undefined>(undefined);
  if (owner && query.data && managementPageGeneration.has(query.data) &&
      (displayed.current?.owner !== owner || (!query.isFetching && !query.isError)))
    displayed.current={owner,scope,page:query.data,model:filters.model};
  const current = !!owner && !query.isFetching && !query.isError && !!query.data &&
    managementPageGeneration.get(query.data) === currentControlWriteGeneration();
  const previous = displayed.current?.owner===owner?displayed.current:undefined;
  // A read or evidence update cannot change which target a displayed row
  // addresses. Full-selection actions still require a current revision/token.
  const shownGeneration = previous && managementPageGeneration.get(previous.page);
  const canUseDisplayed = previous?.scope === scope && shownGeneration !== undefined &&
    (query.isFetching || shownGeneration < currentControlWriteGeneration()) &&
    !(query.error instanceof ApiError && [401, 403].includes(query.error.status)) &&
    shownGeneration >= currentBlockingControlWriteGeneration();
  useEffect(() => {
    const page = query.data;
    if (!owner || query.isFetching || query.isError || !page) return;
    const timing = managementReadTimings.get(page);
    if (!timing) return;
    let second = 0;
    const first = requestAnimationFrame(() => {
      second = requestAnimationFrame(() => {
        const painted = performance.now();
        // Local diagnostics only: no owner, URL, filters, credentials or
        // response contents are logged or transmitted anywhere.
        console.info(
          "management_page_current",
          JSON.stringify({
            request_id: timing.transport?.requestId ?? null,
            read_trigger: timing.trigger,
            read_trigger_scope: "client_declared_not_authoritative",
            current_validation_acknowledged: timing.transport?.validationAcknowledged ?? null,
            response_headers_ms: timing.transport ? Math.round(timing.transport.headers - timing.transport.started) : null,
            body_and_json_ms: timing.transport ? Math.round(timing.transport.decoded - timing.transport.headers) : null,
            wire_expand_and_validate_ms: timing.transport ? Math.round(timing.decoded - timing.transport.decoded) : null,
            read_at_ms: page.read_at_ms,
            rows: page.rows.length,
            total: page.total,
            request_to_paint_ms: Math.round(painted - timing.started),
            ...(timing.navigation && {
              navigation_action: timing.navigation.action,
              click_to_paint_ms: Math.round(painted - timing.navigation.started),
              page_number: page.offset / page.page_size + 1,
            }),
            decoded_to_paint_ms: Math.round(painted - timing.decoded),
            navigation_to_paint_ms: Math.round(painted),
          }),
        );
      });
    });
    return () => {
      cancelAnimationFrame(first);
      cancelAnimationFrame(second);
    };
  }, [owner, query.data, query.isFetching, query.isError]);
  return {
    ...query,
    data: current ? query.data : undefined,
    readCurrentPage: async (): Promise<ManagementPage> => {
      if (current && query.data && !client.getQueryState(queryKey)?.isInvalidated &&
          managementPageGeneration.get(query.data) === currentControlWriteGeneration())
        return query.data;
      const result = await query.refetch({ cancelRefetch: false, throwOnError: true });
      if (!result.data || managementPageGeneration.get(result.data) !== currentControlWriteGeneration())
        throw Error("渠道结果已变化，请重新读取后再试");
      return result.data;
    },
    waitForRefresh: async () => {
      const cached = client.getQueryCache().find({ queryKey, exact: true });
      let waited: Promise<unknown> | undefined;
      // Accepted writes can replace an older in-flight read. Follow that
      // replacement without starting another GET or holding locks after navigation.
      while (cached?.isActive() && cached.state.fetchStatus === "fetching") {
        const fetch = cached.promise;
        if (!fetch || fetch === waited) break;
        waited = fetch;
        await fetch.catch(() => undefined);
      }
    },
    displayPage: previous?.page,
    displayModel: previous?.model || "",
    updating: !!previous && query.isFetching,
    interactivePage: current ? query.data : canUseDisplayed ? previous?.page : undefined,
  };
}

export async function readManagementSelection(
  filters: SubFilters,
  page: ManagementPage,
  signal: AbortSignal,
): Promise<ManagementSelection> {
  const selection = await controlRequest<ManagementSelection>(
    path(filters, { selection: page.selection_token }),
    { signal },
  );
  signal.throwIfAborted();
  if (
    selection.format !== "management-selection-v1" ||
    selection.revision !== page.revision ||
    selection.total !== page.total ||
    selection.eligible_count !== page.eligible_count
  ) {
    throw Error("完整筛选结果已变化或读取不完整，请刷新渠道后重试");
  }
  validateManagementSelection(selection);
  return selection;
}

export async function readManagementCheckSelection(
  filters: SubFilters,
  page: ManagementPage,
  signal: AbortSignal,
): Promise<Pick<ManagementSelection, "revision" | "total" | "eligible">> {
  let selection: (Omit<Pick<ManagementSelection, "format" | "revision" | "total" | "eligible_count" | "read_at_ms" | "eligible">, "format"> &
    { format: "management-check-selection-v1" | "management-selection-v1" });
  try {
    selection = await controlRequest(
      path(filters, { selection: page.selection_token }) + "&check_selection=1",
      { signal },
    );
  } catch (error) {
    if (error instanceof ApiError && error.status === 400 && error.message.trim() === "筛选参数无效")
      throw Error("批量检测服务正在更新，请稍后重试。");
    // Never retry using the full diagnostic response during a rolling deploy.
    throw error;
  }
  signal.throwIfAborted();
  if (
    !selection ||
    !["management-check-selection-v1", "management-selection-v1"].includes(selection.format) ||
    selection.revision !== page.revision ||
    selection.total !== page.total ||
    selection.eligible_count !== page.eligible_count ||
    !count(selection.read_at_ms) ||
    !Array.isArray(selection.eligible) ||
    selection.eligible.length !== page.eligible_count ||
    !uniqueRows(selection.eligible)
  ) {
    throw Error("完整筛选结果已变化或读取不完整，请刷新渠道后重试");
  }
  return selection;
}

export async function readManagementTierSelection(
  filters: SubFilters,
  page: ManagementPage,
  signal: AbortSignal,
): Promise<ManagementTierSelection> {
  let selection: ManagementTierSelection;
  try {
    selection = await controlRequest(path(filters, { selection: page.selection_token }) + "&check_selection=tier", { signal });
  } catch (error) {
    if (error instanceof ApiError && error.status === 400 && error.message.trim() === "筛选参数无效")
      throw Error("档位检测服务正在更新，请稍后重试。");
    throw error;
  }
  signal.throwIfAborted();
  if (
    selection?.format !== "management-tier-selection-v1" ||
    selection.revision !== page.revision ||
    selection.total !== page.total ||
    selection.eligible_count !== page.eligible_count ||
    !count(selection.read_at_ms) ||
    !Array.isArray(selection.eligible) ||
    selection.eligible.length !== page.eligible_count ||
    !uniqueRows(selection.eligible) ||
    !Array.isArray(selection.imports) ||
    !Array.isArray(selection.checks)
  ) {
    throw Error("完整筛选结果已变化或读取不完整，请刷新渠道后重试");
  }
  return selection;
}

function validateManagementSelection(selection: ManagementSelection | ManagementOptimizationPreview) {
  if (
    !selection.revision ||
    !count(selection.read_at_ms) ||
    !count(selection.total) ||
    !count(selection.eligible_count) ||
    selection.eligible_count > selection.total ||
    !Array.isArray(selection.rows) ||
    selection.rows.length !== selection.total ||
    !uniqueRows(selection.rows) ||
    !Array.isArray(selection.eligible) ||
    selection.eligible.length !== selection.eligible_count ||
    !uniqueRows(selection.eligible) ||
    !selection.input ||
    !Array.isArray(selection.input.accounts) ||
    !Array.isArray(selection.input.channels) ||
    !Array.isArray(selection.input.imports) ||
    !Array.isArray(selection.input.checks) ||
    !selection.input.routes ||
    !Array.isArray(selection.prices)
  ) {
    throw Error("完整筛选结果已变化或读取不完整，请刷新渠道后重试");
  }
  const all = new Set(selection.rows.map((row) => row.id));
  if (selection.eligible.some((row) => !all.has(row.id)))
    throw Error("检测选择与筛选结果不一致，请重新读取");
}

function validateCompactOptimizationPreview(preview: CompactManagementOptimizationPreview) {
  if (
    !preview.revision ||
    !count(preview.read_at_ms) ||
    !count(preview.total) ||
    !Array.isArray(preview.rows) ||
    preview.rows.length !== preview.total ||
    !preview.rows.every(row => typeof row?.id === "string" && row.id &&
      typeof row.account?.id === "string" && count(row.target?.group_id) &&
      (row.configured == null
        ? !!row.account.id && row.target.group_id > 0
        : typeof row.configured.source_id === "string" && typeof row.configured.provider === "string" &&
          Array.isArray(row.configured.members))) ||
    new Set(preview.rows.map(row => row.id)).size !== preview.rows.length ||
    !preview.input ||
    !Array.isArray(preview.input.accounts) ||
    !Array.isArray(preview.input.channels) ||
    !Array.isArray(preview.input.imports) ||
    !Array.isArray(preview.input.checks) ||
    !preview.input.routes ||
    !Array.isArray(preview.prices)
  ) {
    throw Error("优化预览读取不完整，请重新读取");
  }
}

// Opening a preview starts a new review; it does not execute the old page's
// selection. Never fall back to a stale page or weaken batch detection's fence.
export async function readManagementOptimizationPreview(
  owner: string,
  filters: SubFilters,
  signal: AbortSignal,
  includeFirstImports = false,
  rulesOnly = false,
): Promise<OptimizationPreview> {
  let preview: OptimizationPreview;
  try {
    preview = await controlRequest<OptimizationPreview>(
      path(filters).replace("/query?", "/optimization-preview?"),
      { signal, cache: "no-store", headers: {
        "X-Console-Optimization-View": "compact-v2",
        ...(rulesOnly && !includeFirstImports && { "X-Console-Optimization-Rules": "only" }),
        ...(includeFirstImports && { "X-Console-Optimization-Imports": "include" }),
      } },
    );
  } catch (error) {
    if (error instanceof ApiError && (error.status === 404 || error.status === 400 && error.message.trim() === "筛选参数无效"))
      throw Error("优化预览服务待更新，请稍后重试");
    throw error;
  }
  signal.throwIfAborted();
  if (!preview || preview.owner !== owner ||
    !preview.filters || Object.entries(filters).some(([key, value]) => (preview.filters[key as keyof SubFilters] || "") !== value))
    throw Error("优化预览范围不一致，请重新读取");
  if (preview.format === "management-optimization-preview-v2") validateCompactOptimizationPreview(preview);
  else if (preview.format === "management-optimization-preview-v1") validateManagementSelection(preview);
  else throw Error("优化预览数据格式不支持，请刷新后重试");
  return preview;
}

export function managementOptimizationSnapshot(
  selection: Pick<OptimizationPreview, "rows" | "input" | "prices" | "fingerprint_reference" | "import_destinations">,
  filters: SubFilters,
): OptimizationSnapshot {
  return {
    rows: selection.rows,
    accounts: selection.input.accounts,
    inventory: selection.input.channels,
    imports: {
      data: selection.input.imports,
      labels: {},
      unavailable_sources: selection.input.unavailable_imports || [],
    },
    routes: selection.input.routes,
    checks: selection.input.checks,
    fingerprints: selection.input.fingerprints || [],
    fingerprintReference: selection.fingerprint_reference,
    importDestinations: selection.import_destinations,
    prices: selection.prices,
    filters: { ...filters },
  };
}
