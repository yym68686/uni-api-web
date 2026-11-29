import { useId, useState } from "react";

export type CodexContextDefaults = Record<
  string,
  {
    context_window: number | null;
    max_context_window: number | null;
    auto_compact_token_limit: number | null;
    effective_context_window_percent: number;
  }
>;

type Fields = Record<string, unknown>;
type FieldName = "context_window" | "auto_compact_token_limit";
const fields = [
  ["context_window", "默认上下文（tokens）"],
  ["auto_compact_token_limit", "自动压缩阈值（tokens）"],
] as const;

function asMap(value: unknown) {
  return new Map<string, Fields>(
    Object.entries(
      value && typeof value === "object" && !Array.isArray(value) ? value : {},
    ),
  );
}

function validField(value: unknown, limit?: number) {
  return (
    value === undefined ||
    (typeof value === "number" &&
      Number.isSafeInteger(value) &&
      value > 0 &&
      (limit === undefined || value <= limit))
  );
}

export function CodexContextSettings({
  defaults,
  saved,
  base,
  draft,
  busy,
  onChange,
}: {
  defaults: CodexContextDefaults;
  saved: unknown;
  base: unknown;
  draft: unknown;
  busy: boolean;
  onChange: (value: unknown) => void;
}) {
  const id = useId();
  const [selected, select] = useState("");
  const entries = asMap(draft);
  const models = Array.from(
    new Set([
      ...Object.keys(defaults),
      ...asMap(saved).keys(),
      ...asMap(base).keys(),
      ...entries.keys(),
    ]),
  ).sort();
  const slug = models.includes(selected) ? selected : (models[0] ?? "");
  const original = Object.hasOwn(defaults, slug) ? defaults[slug] : undefined;
  const current = asMap(saved).get(slug);
  const inherited = asMap(base).get(slug);
  const edited = entries.get(slug);
  const number = (value: unknown) =>
    typeof value === "number" ? value : undefined;
  const maxWindow =
    original?.max_context_window ?? original?.context_window ?? undefined;
  const window =
    number(edited?.context_window) ?? original?.context_window ?? maxWindow;
  const usablePercent = original?.effective_context_window_percent ?? 95;
  const normalCompact =
    window === undefined ? undefined : Math.floor((window * 90) / 100);
  const maxCompact =
    window === undefined
      ? undefined
      : Math.floor((window * Math.min(90, usablePercent)) / 100);
  const invalid =
    !validField(edited?.context_window, maxWindow) ||
    !validField(edited?.auto_compact_token_limit, maxCompact);

  function editModel(next?: Fields) {
    if (next && Object.keys(next).length) entries.set(slug, next);
    else entries.delete(slug);
    onChange(entries.size ? Object.fromEntries(entries) : undefined);
  }

  function editField(field: FieldName, text: string) {
    const next = { ...edited };
    if (text === "") delete next[field];
    else
      next[field] =
        /^\d+$/.test(text) && Number.isSafeInteger(Number(text))
          ? Number(text)
          : text;
    editModel(next);
  }

  return (
    <div className="settings-codex-context">
      <label htmlFor={id}>公开模型 ID</label>
      <select
        id={id}
        value={slug}
        disabled={busy || invalid || !models.length}
        onChange={(event) => select(event.target.value)}
      >
        {models.length ? (
          models.map((model) => (
            <option key={model} value={model}>
              {model}
            </option>
          ))
        ) : (
          <option value="">此来源没有可配置的 Codex 模型</option>
        )}
      </select>
      {slug && (
        <>
          <div className="settings-codex-context-fields">
            {fields.map(([field, label]) => {
              const isWindow = field === "context_window";
              const value = edited?.[field];
              const limit = isWindow ? maxWindow : maxCompact;
              const fallback = isWindow
                ? (original?.context_window ?? maxWindow)
                : original?.auto_compact_token_limit == null
                  ? normalCompact
                  : Math.min(
                      original.auto_compact_token_limit,
                      normalCompact ?? original.auto_compact_token_limit,
                    );
              const savedWindow =
                number(current?.context_window) ??
                original?.context_window ??
                maxWindow;
              const savedLimit =
                savedWindow === undefined
                  ? undefined
                  : Math.floor((savedWindow * 90) / 100);
              const savedCompact =
                number(current?.auto_compact_token_limit) ??
                original?.auto_compact_token_limit ??
                savedLimit;
              const savedValue = isWindow
                ? savedWindow
                : savedCompact === undefined
                  ? undefined
                  : Math.min(savedCompact, savedLimit ?? savedCompact);
              const valid = validField(value, limit);
              return (
                <div key={field} className="settings-codex-context-field">
                  <label htmlFor={`${id}-${field}-input`}>{label}</label>
                  <input
                    id={`${id}-${field}-input`}
                    type="text"
                    inputMode="numeric"
                    value={value === undefined ? "" : String(value)}
                    placeholder={
                      fallback === undefined ? "目录默认" : String(fallback)
                    }
                    aria-invalid={!valid}
                    aria-describedby={`${id}-${field}`}
                    disabled={busy}
                    onChange={(event) => editField(field, event.target.value)}
                  />
                  <small id={`${id}-${field}`} className="muted">
                    {valid
                      ? `当前 ${savedValue ?? "—"} · 预览 ${value ?? fallback ?? "—"}`
                      : `请输入正整数${limit === undefined ? "" : `，上限 ${limit}`}`}
                  </small>
                </div>
              );
            })}
          </div>
          <div className="settings-codex-context-summary">
            <small className="muted">
              目录上限 {original?.max_context_window ?? "—"} · 可用窗口预览{" "}
              {window === undefined
                ? "—"
                : Math.floor((window * usablePercent) / 100)}{" "}
              tokens
            </small>
            <button
              type="button"
              className="button small ghost"
              disabled={
                busy ||
                fields.every(
                  ([field]) => edited?.[field] === inherited?.[field],
                )
              }
              onClick={() => editModel(inherited)}
            >
              恢复此模型的基础配置
            </button>
          </div>
        </>
      )}
    </div>
  );
}
