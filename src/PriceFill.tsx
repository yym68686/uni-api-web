import { useEffect, useRef, useState } from "react";
import * as Dialog from "@radix-ui/react-dialog";
import { analyticsRequest, ApiError } from "./api";
import { canonicalPriceModel, salePercent, MODEL_PRICE_CATALOG } from "./modelPrices";
import { choiceLabel, isManualPrice, rates, readKeyPrices, readPriceRoutes, modelRows } from "./priceScopes";
import type { PriceContext, PriceEdit, Rate } from "./priceScopes";
import type { Connection, ModelPrice } from "./types";
import { X } from "./icons";

type Quote = {
  model: string;
  source: string;
  provider: string;
  stale: boolean;
  updated_at: string;
} & Partial<Record<Rate, string>>;
type Props = {
  connection: Connection;
  context: PriceContext;
  current: ModelPrice;
  edit?: PriceEdit;
  unpriced: boolean;
  disabled: boolean;
  kind: string;
  apply: (edit?: PriceEdit) => void;
  looking: (busy: boolean) => void;
};
export function PriceFill(props: Props) {
  const { connection, context, current, unpriced, disabled, kind, edit, apply, looking } = props;
  const latest = useRef(props);
  latest.current = props;
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false);
  const [quote, setQuote] = useState<Quote>();
  const [undo, setUndo] = useState<{ edit?: PriceEdit }>();
  const [picker, setPicker] = useState(false);
  const request = useRef<AbortController | null>(null);
  const [copySale, setCopySale] = useState(false);
  const [query, setQuery] = useState("");
  const scope = context.selected?.id || "";
  const [from, setFrom] = useState(scope);
  const [other, setOther] = useState<{ id: string; data?: ModelPrice[]; error?: boolean }>();
  const choice = context.choices.find((c) => c.id === from);
  const [retry, setRetry] = useState(0);
  const model = current.model;
  function cancel() {
    request.current?.abort();
    request.current = null;
    setBusy(false);
    looking(false);
  }
  function fill(source: Partial<ModelPrice>, origin: string, withSale: boolean, snapshot?: ModelPrice) {
    const { edit, current, apply, context } = latest.current;
    const previous = edit?.draft || current;
    const draft = { ...previous };
    // A second fill must not silently mix a first source's fields with the next.
    const prior = { ...(edit?.beforeFill ?? previous) };
    if (!edit && !current.verified && !isManualPrice(current)) for (const k of rates) prior[k] = NaN;
    if (edit?.copySale && !withSale) draft.sale_percent = salePercent(prior);
    const missing: string[] = [];
    for (const field of rates) {
      if (
        (kind === "input" && field.startsWith("cache_write")) ||
        (kind === "flat" && field === "cache_write_1h")
      )
        continue;
      if (
        snapshot &&
        !Object.is(previous[field], snapshot[field]) &&
        !(Number.isNaN(previous[field]) && unpriced && !edit?.touched?.includes(field))
      )
        continue;
      const v = source[field];
      if (typeof v === "number" && Number.isFinite(v) && v >= 0 && v <= 1e9) draft[field] = v;
      else {
        draft[field] = prior[field];
        missing.push(
          {
            input: "输入",
            output: "输出",
            cache_read: "缓存读",
            cache_write: "缓存写",
            cache_write_1h: "1 小时缓存写",
          }[field],
        );
      }
    }
    if (withSale) draft.sale_percent = source.sale_percent;
    setUndo({ edit });
    apply({
      ...edit,
      draft,
      origin,
      beforeFill: prior,
      copySale: withSale,
      baseline: edit?.baseline ?? current,
      version: edit?.version ?? context.view?.versions[model] ?? "",
      restore: edit?.restore?.filter((f) => f !== "rates" && !(withSale && f === "sale_percent")),
    });
    setMessage(
      missing.length
        ? "缺少" + missing.join("、") + "报价，请核对原值并补全空项。"
        : "已填入草稿，保存后生效。",
    );
  }
  async function lookup(auto = false) {
    cancel();
    setQuote(undefined);
    setMessage("");
    const controller = new AbortController();
    request.current = controller;
    const snapshot = edit?.draft ?? current;
    setBusy(true);
    looking(true);
    try {
      const v = await analyticsRequest<Quote>(
        connection,
        "/analytics/v1/price-quotes/litellm?" + new URLSearchParams({ model }),
        controller.signal,
      );
      if (controller.signal.aborted || latest.current.disabled) return;
      if (!v.model || !/^https:\/\//.test(v.source) || !rates.some((k) => v[k] != null)) throw new Error();
      setQuote(v);
      if (v.stale && auto) {
        setMessage("目录暂不可用，可手动采用上次的参考价。");
        return;
      }
      const data: Partial<ModelPrice> = {};
      for (const k of rates) if (typeof v[k] === "string" && v[k]!.trim() !== "") data[k] = Number(v[k]);
      fill(data, "LiteLLM · " + v.model, false, snapshot);
    } catch (e) {
      if (!controller.signal.aborted)
        setMessage(
          e instanceof ApiError && e.status === 404
            ? "LiteLLM 未匹配，可从已有模型填入。"
            : "LiteLLM 暂不可用，已有价格未改动。",
        );
    } finally {
      if (!controller.signal.aborted) {
        setBusy(false);
        looking(false);
      }
    }
  }
  useEffect(() => {
    if (unpriced && !disabled) void lookup(true);
    return () => {
      request.current?.abort();
    };
  }, []);
  useEffect(() => {
    if (!picker || !choice || from === scope) return;
    const id = from,
      controller = new AbortController();
    setOther(undefined);
    readKeyPrices(connection, choice, controller.signal).then(
      async (raw) => {
        const routes =
          raw.requested && !raw.read_only
            ? await readPriceRoutes(connection, choice, controller.signal).catch(() => [])
            : [];
        const v = modelRows(raw, routes);
        if (!controller.signal.aborted)
          setOther({ id, data: v.data.filter((p) => !v.varying?.has(p.model)) });
      },
      () => {
        if (!controller.signal.aborted) setOther({ id, error: true });
      },
    );
    return () => controller.abort();
  }, [picker, from, scope, retry, !!choice]);
  const remote = other?.id === from ? other : undefined;
  const prices = !from
    ? context.global
    : from === scope
      ? context.view?.data
      : choice
        ? remote?.data
        : undefined;
  const matches = prices?.filter(
    (p) =>
      p.verified &&
      (from !== scope || !context.view?.varying?.has(p.model)) &&
      (from !== scope || p.model !== model) &&
      p.model.toLowerCase().includes(query.trim().toLowerCase()),
  );
  const origin = edit?.origin || context.view?.overrides[model]?.rates?.origin;
  return (
    <div className="price-fill">
      <div className="price-fill-actions">
        <button
          className="button small"
          type="button"
          onClick={() => (busy ? cancel() : void lookup())}
          disabled={disabled}
        >
          {busy ? "取消查询" : "填入 LiteLLM 参考价"}
        </button>
        <Dialog.Root
          open={picker}
          onOpenChange={(open) => {
            if (open) {
              cancel();
              setQuery("");
              setFrom(scope);
              setCopySale(false);
              setOther(undefined);
            }
            setPicker(open);
          }}
        >
          <Dialog.Trigger className="button small" type="button" disabled={disabled}>
            从已有模型填入
          </Dialog.Trigger>
          <Dialog.Portal>
            <Dialog.Overlay className="dialog-overlay" />
            <Dialog.Content className="connection-dialog price-copy-dialog">
              <div className="price-edit-heading">
                <Dialog.Title>填入已有价格</Dialog.Title>
                <Dialog.Close aria-label="关闭价格选择" className="icon-button">
                  <X size={18} />
                </Dialog.Close>
              </div>
              <Dialog.Description>
                目标 · {choiceLabel(context.selected)} / {model}
              </Dialog.Description>
              <div className="price-copy-tools">
                <select
                  aria-label="复制来源"
                  value={from}
                  onChange={(e) => {
                    setOther(undefined);
                    setFrom(e.target.value);
                  }}
                >
                  <option value="">全局默认</option>
                  {context.choices.map((c) => (
                    <option key={c.id} value={c.id}>
                      {choiceLabel(c)}
                    </option>
                  ))}
                </select>
                <input
                  type="search"
                  aria-label="搜索来源模型"
                  placeholder="搜索来源模型"
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                />
              </div>
              <label className="price-copy-sale">
                <input type="checkbox" checked={copySale} onChange={(e) => setCopySale(e.target.checked)} />
                同时复制售卖比例
              </label>
              <small>输入 / 输出 / 缓存读 / 缓存写（默认、长时） · 售卖比例</small>
              <div className="price-copy-list">
                {matches?.map((p) => (
                  <button
                    type="button"
                    key={p.model}
                    disabled={disabled}
                    onClick={() => {
                      const data: Partial<ModelPrice> = { ...p, sale_percent: salePercent(p) };
                      if (
                        kind === "ttl" &&
                        MODEL_PRICE_CATALOG.some(
                          (c) => c.model === canonicalPriceModel(p.model) && c.cache_write_kind !== "ttl",
                        )
                      ) {
                        // A single advertised rate does not establish the target's 1h tariff.
                        delete data.cache_write_1h;
                      }
                      setQuote(undefined);
                      fill(data, choiceLabel(choice) + " / " + p.model, copySale);
                      setPicker(false);
                    }}
                  >
                    <strong>{p.model}</strong>
                    <span>
                      {rates.map((k) => "$" + p[k]).join(" / ")} · {salePercent(p)}%
                    </span>
                  </button>
                ))}
                {matches?.length === 0 && <p role="status">没有匹配的已确认价格</p>}
                {!prices &&
                  (remote?.error || !choice ? (
                    <div role="alert">
                      此来源读取失败。
                      <button type="button" className="button small" onClick={() => setRetry((n) => n + 1)}>
                        重试
                      </button>
                    </div>
                  ) : (
                    <span role="status">正在读取价格…</span>
                  ))}
              </div>
            </Dialog.Content>
          </Dialog.Portal>
        </Dialog.Root>
        {undo && edit && (
          <button
            type="button"
            className="button small"
            disabled={disabled}
            onClick={() => {
              cancel();
              apply(undo.edit);
              setUndo(undefined);
              setQuote(undefined);
              setMessage("已撤销填入。");
            }}
          >
            撤销填入
          </button>
        )}
      </div>
      <div className="price-fill-status" role="status">
        {busy ? (
          "正在查询 LiteLLM…"
        ) : (
          <>
            {edit && quote && (
              <a href={quote.source} target="_blank" rel="noreferrer">
                {quote.provider} · {quote.model} · {quote.stale ? "过期缓存 " : ""}
                {new Date(quote.updated_at).toLocaleString()}
              </a>
            )}
            {(!quote || !edit) && origin && origin !== "manual" && <span>取自 {origin}</span>}
            <span>{edit || !undo ? message : ""}</span>
            {quote && edit && <span>仅填标准单价，请核对区域和阶梯规则。</span>}
          </>
        )}
      </div>
    </div>
  );
}
