import { SUB_MODELS, subModelProtocolLabel } from "./sub2apiModels";

export interface DirectoryGroup {
  account_id: string;
  account: string;
  group_id: number;
  name: string;
  models: string[];
  added: string[];
  failed: boolean;
  source: string;
  refreshed_at: number;
  can_check: boolean;
}
export interface SiteDirectory {
  groups: DirectoryGroup[];
  custom: Record<string, string>;
}

export const protocols = {
  auto: "自动",
  chat: "Chat Completions",
  responses: "Responses",
  messages: "Messages",
  gemini: "Gemini 原生",
};
export const modes = {
  selected: "当前勾选",
  upstream: "各组上游模型",
  added: "各组本次新增",
  manual: "手动指定一个 ID",
};
export type DirectoryMode = keyof typeof modes;
export const uniqueModels = (ids: string[]) => [...new Set(ids)];
export function modelProtocol(id: string, preferences: Record<string, string>) {
  const p = Object.hasOwn(preferences, id) ? preferences[id] : "auto";
  return p === "auto" || SUB_MODELS.includes(id)
    ? subModelProtocolLabel(id)
    : protocols[p as keyof typeof protocols];
}
// Keep in sync with nonTextModel in site_model_catalog.go. Discovery is
// broader than the protocols this text-only detector can run.
export const nonText = (name: string) =>
  /(^|[-_/.])(images?|audio|tts|asr|whisper|dall-e|video|sora|veo|embeddings?|rerank|moderation|imagen|transcribe|realtime|music)([-_/.0-9]|$)/i.test(
    name,
  );
export function validModelID(name: string) {
  return (
    name !== "" &&
    name.trim() === name &&
    new TextEncoder().encode(name).length <= 256 &&
    !/[\r\n\t\0\uFFFD]/.test(name)
  );
}
export function directoryPlan(
  groups: DirectoryGroup[],
  mode: DirectoryMode,
  selected: string[],
  manual: string,
) {
  const targets = groups.flatMap((g) => {
    if (
      !g.can_check ||
      ((mode === "upstream" || mode === "added") &&
        (g.failed || !g.refreshed_at))
    )
      return [];
    const ids =
      mode === "selected"
        ? selected
        : mode === "manual"
          ? [manual]
          : mode === "added"
            ? g.added
            : g.models;
    const models = uniqueModels(ids).filter(
      (m) => validModelID(m) && !nonText(m),
    );
    return models.length
      ? [{ account_id: g.account_id, group_id: g.group_id, models }]
      : [];
  });
  const names = targets.flatMap((t) => t.models);
  return {
    targets,
    count: names.length,
    unique: new Set(names).size,
    skipped: groups.length - targets.length,
  };
}
