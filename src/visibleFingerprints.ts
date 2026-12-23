import { observationPoll, sessionExpired } from "./polling";
import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { controlRequest } from "./api";
import { channelMembers, type ManagementRow } from "./channelManagement";
import { fencePreviousFingerprint, fingerprintKey } from "./fingerprintResults";
import type { ManagementPage } from "./managementQuery";
import type { Channel } from "./types";
import type { FingerprintRecord, FingerprintTarget, useModelFingerprints } from "./ModelFingerprints";

type Response = { scoped?: boolean; read_at_ms?: number; data: FingerprintRecord[] };
type FingerprintChannel = Omit<FingerprintTarget, "model">;
const channelKey = ({source_id, provider, account_id, group_id}: FingerprintChannel) =>
  JSON.stringify([source_id || "", provider || "", account_id || "", group_id || 0]);

async function readScopedFingerprints(scopes: FingerprintChannel[], signal: AbortSignal, observation = false) {
  const batches = [];
  let batch: FingerprintChannel[] = [];
  const path = (scopes: FingerprintChannel[]) =>
    "/v1/model-fingerprints?" + (observation ? "view=observation&" : "") + "scopes=" + encodeURIComponent(JSON.stringify(scopes));
  for (const scope of scopes) {
    if (batch.length && (batch.length === 16 || path([...batch, scope]).length > 6000)) {
      batches.push(batch);
      batch = [];
    }
    batch.push(scope);
  }
  if (batch.length) batches.push(batch);
  const response = await Promise.all(batches.map(batch => controlRequest<Response>(
    path(batch), {signal, cache:"no-store"},
  )));
  return response.every(part => part.scoped && part.read_at_ms && Array.isArray(part.data))
    ? { supported: true, readAt: Math.min(...response.map(part => part.read_at_ms!)), records: response.flatMap(part => part.data) }
    : { supported: false, readAt: 0, records: [] };
}

export function useVisibleFingerprints(owner: string, page?: ManagementPage) {
  const scopes = useMemo(() => {
    const channels = new Map<string, FingerprintChannel>();
    for (const entries of Object.values(page?.context.fingerprints || {})) {
      for (const { target, record } of entries) {
        for (const scope of record ? [target, record] : [target]) {
          // Pick scope fields only; records may carry the full verdict.
          const { source_id, provider, account_id, group_id } = scope;
          channels.set(channelKey(scope), { source_id, provider, account_id, group_id });
        }
      }
    }
    return [...channels.values()];
  }, [page]);
  const query = useQuery({
    queryKey: ["model-fingerprints", "management", owner, scopes],
    enabled: scopes.length > 0,
    queryFn: ({signal}) => readScopedFingerprints(scopes, signal),
    refetchInterval: query => sessionExpired(query.state.error) || query.state.data?.supported === false ? false
      : query.state.data?.records.some(r => r.state === "queued" || r.state === "running") ? 3000 : 8000,
    refetchOnWindowFocus: false,
    retry: false,
  });
  const index = useMemo(() => new Map(query.data?.records.map(record => [fingerprintKey(record), record])), [query.data]);
  return (row: ManagementRow, displayed?: ManagementPage) => {
    const entries = displayed?.context.fingerprints[row.id] || [];
    if (!page || displayed !== page || !query.data?.supported || query.data.readAt < page.read_at_ms) return entries;
    if (!entries.length) return entries;
    const members = row.configured ? channelMembers(row.configured) : [];
    return entries.map(entry => {
      const key = fingerprintKey(entry.target);
      const old = entry.record;
      const shared = old && fingerprintKey(old) !== key ? index.get(fingerprintKey(old)) : undefined;
      const direct = index.get(key);
      const member = members.find(m => m.source_id === entry.target.source_id && m.provider === entry.target.provider);
      const candidate = direct && (!direct.source_id || direct.state !== "done" || direct.revision === member?.probe_fingerprint)
        ? (direct.source_id ? fencePreviousFingerprint(direct, member?.probe_fingerprint) : direct)
        : undefined;
      const record = candidate && (!shared || (candidate.updated_at_ms || 0) >= (shared.updated_at_ms || 0))
        ? candidate
        : shared && old
          // Reuse the existing sharing decision; do not infer a new binding.
          ? (shared.source_id ? fencePreviousFingerprint(shared,
              old.revision || old.previous_revision) : shared)
          : undefined;
      return { ...entry, record };
    });
  };
}

// Resolve sharing and local rejection against the complete lightweight index
// first. Fetch only the winning job identities for visible cells. Never attach
// a verdict to a different job or a changed credential during a refresh.
export function useObservationFingerprints(base: ReturnType<typeof useModelFingerprints>, rows: Channel[], enabled: boolean) {
  const wanted = new Map<string, FingerprintTarget>();
  const cells = new Map<string, FingerprintRecord>();
  if (enabled && base.summaryOwner) for (const row of rows) {
    const key = fingerprintKey(row);
    const record = base.index.get(key);
    if (!record) continue;
    const {source_id, provider, account_id, group_id, model} = record;
    wanted.set(fingerprintKey(record), {source_id, provider, account_id, group_id, model});
    cells.set(key, record);
  }
  const versions = [...cells.values()].map(r => [fingerprintKey(r), r.revision, r.state, r.updated_at_ms]);
  const query = useQuery({
    queryKey: ["model-fingerprints", "observation-page", base.summaryOwner, versions],
    enabled: wanted.size > 0 && !base.isError,
    queryFn: async ({signal}) => {
      const result = await readScopedFingerprints([...wanted.values()], signal, true);
      if (!result.supported) throw new Error("模型指纹明细暂不可用");
      return new Map(result.records.map(record => [fingerprintKey(record), record]));
    },
    retry: false, staleTime: 60_000, gcTime: 60_000,
    refetchInterval: q => q.state.error ? observationPoll(q.state.error) : false,
  });
  if (!base.summaryOwner) return base; // Rolling upgrade with an older API.
  const index = new Map<string, FingerprintRecord>();
  for (const [key, summary] of cells) {
    const full = query.data?.get(fingerprintKey(summary));
    if (!full || full.updated_at_ms !== summary.updated_at_ms || full.revision !== summary.revision || full.state !== summary.state) continue;
    const member = base.members.get(JSON.stringify([full.source_id, full.provider]));
    index.set(key, full.source_id ? fencePreviousFingerprint(full, member?.probe_fingerprint) : full);
  }
  return { index, isPending: base.isPending || (wanted.size > 0 && query.isPending), error: base.error || query.error };
}
