import { TableLoading } from "./PageLoading";
import { useEffect, useMemo, useRef, useState } from "react";
import type { ReactNode, Dispatch, SetStateAction } from "react";
import * as Dialog from "@radix-ui/react-dialog";
import {
  Check,
  ExternalLink,
  Info,
  Pencil,
  Save,
  Search,
  SlidersHorizontal,
  X,
} from "./icons";
import { analyticsRequest } from "./api";
import type { Connection, ModelPrice } from "./types";
import { Spinner } from "./ui";
import { WorkbenchDisclosure, WorkbenchNotice } from "./Workbench";
import { TableColumns, useTableColumns } from "./TableColumns";
import { serviceTierPrice, tierPriceText } from "./serviceTierPrices";
import {
  canonicalPriceModel,
  chargesCacheWrite,
  salePercent,
  displayedModelPrices,
  MODEL_PRICE_CATALOG,
  promptPriceTier,
  priceForPrompt,
} from "./modelPrices";
import { validModelID } from "./siteModelDirectory";
import "./priceSettings.css";

import {PriceFill} from "./PriceFill";
import {blankPrice,choiceLabel,isManualPrice,policyFields,rates,samePrice,saveKeyPrice} from "./priceScopes";
import type {PriceContext,PriceEdit,Override} from "./priceScopes";
export type PriceDrafts = Map<string, PriceEdit>;

const fields = [
  ["input", "输入"],
  ["output", "输出"],
  ["cache_read", "缓存读取"],
  ["cache_write", "缓存写入 · 5 分钟"],
  ["cache_write_1h", "缓存写入 · 1 小时"],
] as const;
const priceColumns = [
  ...fields.map(([id, label]) => ({
    id,
    label: id === "cache_write" ? "缓存写入 · 默认 / 5 分钟" :
      id === "cache_write_1h" ? "缓存写入 · 长时 / 1 小时" : label,
  })),
  { id: "sale_percent", label: "售卖比例" },
  { id: "fast", label: "Fast" },
  { id: "ultrafast", label: "Ultrafast" },
] as const;
const priceColumnLabels = new Map(priceColumns.map(({ id, label }) => [id, label]));
const defaultPriceColumns = ["input", "output", "cache_read", "fast", "ultrafast"] as const;
const references = new Map(MODEL_PRICE_CATALOG.map(entry => [entry.model, entry] as const));
function priceReference(model:string) {
  return references.get(model) ?? {
    verified:false, source:"", cache_write_kind:"ttl",
    note:"额外模型没有内置标价。请核对实际使用的上游模型 ID 和各项单价，手动确认后可用于估算。手动价格不作为官方标价。",
  };
}
const MAX_PRICE = 1_000_000_000;
const MAX_SALE = 1_000_000;

function priceColumnValue(price: ModelPrice, column: (typeof priceColumns)[number]["id"], referenceID = price.model) {
  const reference = priceReference(referenceID);
  if (column === "fast" || column === "ultrafast") {
    const entry = serviceTierPrice(price.model, column);
    return entry ? <a className="price-tier-reference" href={entry.source} target="_blank" rel="noreferrer"
      title={`官方参考价 · 输入 / 输出 / 缓存读取${entry.note ? " · " + entry.note : ""}`}>{tierPriceText(entry.rate)}</a> : "—";
  }
  if (column === "sale_percent") return `${salePercent(price)}%`;
  if (!price.verified && !reference.verified && !isManualPrice(price)) return "—";
  if (column === "cache_write" || column === "cache_write_1h") {
    if (reference.cache_write_kind === "input") return "同输入";
    if (reference.cache_write_kind === "flat" && column === "cache_write_1h") return "同默认";
  }
  return `$${price[column]}`;
}

function PriceDetails({ model,referenceID }: { model: string;referenceID:string }) {
  const reference = priceReference(referenceID);
  return <section className="price-reference-panel" aria-label={`${model} 价格说明`}>
    <p className="price-details-note">{reference.note}</p>
    <p>
      {reference.cache_write_kind === "input"
        ? "缓存写入按输入价格计算。修改输入价格后，两个缓存写入价格会同步更新。"
        : reference.cache_write_kind === "flat"
          ? "缓存写入使用统一价格，不按缓存时长分档。"
          : "缓存写入分别使用 5 分钟与 1 小时价格。"}
      关闭写入计费后不计该项费用，价格设置仍保留。
    </p>
    {(["fast", "ultrafast"] as const).map(tier => {
      const entry = serviceTierPrice(model, tier);
      return entry && <div className="price-tier-detail" key={tier}>
        <strong>{tier === "fast" ? "Fast" : "Ultrafast"} 官方参考价</strong>
        <div>输入 / 输出 / 缓存读取：{tierPriceText(entry.rate)}</div>
        <div>缓存写入（{entry.cacheDuration.join(" / ")}）：${entry.rate[3]} / ${entry.rate[4]}</div>
        {entry.note && <small>{entry.note}</small>}
      </div>;
    })}
    {reference.verified && reference.source.startsWith("https://") && (
      <a
        className="price-reference-link"
        href={reference.source}
        target="_blank"
        rel="noreferrer"
      >
        查看官方价格来源 <ExternalLink size={14} />
      </a>
    )}
  </section>;
}

function PriceEditor({
  price,
  context,
  connection,
  onSaved,
  readOnly,
  edit,
  onEdit,
  pending,
  onPending, details, setDetails, detailsTrigger,
}: {
  price: ModelPrice;
  context?:PriceContext;
  connection: Connection;
  onSaved: (price: ModelPrice) => void;
  readOnly?: boolean;
  edit?: PriceEdit;
  onEdit: (model: string, edit?: PriceEdit) => void;
  pending: boolean;
  onPending: (model: string, pending: boolean) => void;
  details: boolean;
  setDetails: (value: boolean) => void;
  detailsTrigger: React.RefObject<HTMLButtonElement | null>;
}) {
  const referenceID = context?.view?.references?.[price.model] ?? canonicalPriceModel(price.model);
  const reference = priceReference(referenceID);
  const referenceVersion=context?.view?.versions[referenceID]??"";
  const targets=context?.aliases.get(price.model)??[];
  const [receipt, setReceipt] = useState<{ value: ModelPrice; against: ModelPrice }>();
  const current = receipt?.against === price ? receipt.value : price;
  const draft = edit?.draft || current;
  const dirty = !!edit;
  const [error, setError] = useState("");
  const saving = useRef(false);
  const saved = !!receipt && !dirty;
  const [looking,setLooking]=useState(false);
  const scoped=!!context?.selected;
  const existing=context?.view?.overrides[price.model];
  const version=context?.view?.versions[price.model]??"";
  const base=context?.view?.base[price.model]??context?.view?.base[referenceID]??blankPrice(price.model);
  const changedReference = edit?.reference !== undefined &&
    (edit.reference !== referenceID || edit.referenceVersion !== referenceVersion);
  const conflicted = !!edit && (!samePrice(edit.baseline,current) || scoped && (edit.version !== version || changedReference));
  const blank = !reference.verified && !current.verified && !isManualPrice(current);
  const apply = (next?:PriceEdit) => {
    onEdit(price.model,next && {
      ...next, reference:next.reference ?? referenceID, referenceVersion:next.referenceVersion ?? referenceVersion,
    });
    setError("");
    setReceipt(undefined);
  };
  function restore(fields:(keyof Override)[]){
    const next={...draft};
    if(fields.includes("rates")){
      for(const k of rates)next[k]=base[k];
      next.verified=base.verified;
    }
    if(fields.includes("sale_percent"))next.sale_percent=salePercent(base);
    if(fields.includes("charge_cache_write"))next.charge_cache_write=chargesCacheWrite(base);
    if(fields.includes("long_context_premium"))next.long_context_premium=base.long_context_premium??false;
    apply({...edit,draft:next,baseline:edit?.baseline??current,version:edit?.version??version,
      restore:[...new Set([...(edit?.restore??[]),...fields])],
      beforeFill:edit?.beforeFill&&{...edit.beforeFill,...(fields.includes("rates")?Object.fromEntries(rates.map(k=>[k,base[k]])):{}),...(fields.includes("sale_percent")?{sale_percent:salePercent(base)}:{})},
      origin:fields.includes("rates")?undefined:edit?.origin,copySale:fields.includes("sale_percent")?false:edit?.copySale});
  }
  const change = (patch: Partial<ModelPrice>) => {
    const next={...draft};
    if(context&&blank&&!dirty)for(const field of rates)next[field]=NaN;
    const group=policyFields.find(k=>k in patch)??"rates";
    apply({...edit,draft:{...next,...patch},baseline:edit?.baseline || current,version:edit?.version??version,
      touched:[...new Set([...(edit?.touched??[]),...rates.filter(k=>k in patch)])],
      beforeFill:edit?.beforeFill&&{...edit.beforeFill,...patch},
      copySale:group==="sale_percent"?false:edit?.copySale,
      restore:edit?.restore?.filter(k=>k!==group)});
    setError("");
  };
  function discard() {
    onEdit(price.model);
    setError("");
  }
  const visibleFields = fields.filter(
    ([field]) =>
      reference.cache_write_kind === "ttl" ||
      (field !== "cache_write_1h" &&
        (reference.cache_write_kind === "flat" || field !== "cache_write")),
  );
  const tier = promptPriceTier(referenceID);
  const highPrice = tier ? priceForPrompt({...draft,model:referenceID}, tier.threshold_tokens + 1) : undefined;
  const tierLimit = tier ? `${tier.threshold_tokens / 1000}k` : "";
  const unpriced = blank && !dirty;
  const canAdopt = !scoped && !dirty && !isManualPrice(current) && reference.verified;
  const invalid = visibleFields.some(([field]) => !Number.isFinite(draft[field]) || draft[field] < 0 || draft[field] > MAX_PRICE) ||
    !Number.isFinite(salePercent(draft)) || salePercent(draft) < 0 || salePercent(draft) > MAX_SALE;
  const blocked = !!readOnly || looking || pending || invalid || conflicted || unpriced || (!dirty && !canAdopt);
  async function save() {
    if (saving.current || blocked) return;
    saving.current = true;
    onPending(price.model, true);
    setError("");
    try {
      const next = {
        ...draft,
        source: context?.exact && !scoped && !references.has(price.model) ? "manual-exact":"manual",
        prompt_price_tier: tier,
        charge_cache_write: chargesCacheWrite(draft),
        long_context_premium: tier ? false : draft.long_context_premium ?? false,
        sale_percent: salePercent(draft),
      };
      if (reference.cache_write_kind === "input")
        next.cache_write = next.cache_write_1h = next.input;
      if (reference.cache_write_kind === "flat")
        next.cache_write_1h = next.cache_write;
      if(context?.selected){
        if(!edit)return;
        const savedPrice=await saveKeyPrice(connection,context,next,edit);
        setReceipt({value:savedPrice,against:price});
        discard();
        return;
      }
      const result = await analyticsRequest<{ price: ModelPrice }>(
        connection,
        references.has(price.model) ? `/analytics/v1/prices/${encodeURIComponent(price.model)}` : "/analytics/v1/prices",
        undefined,
        {
          method: "PUT",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(next),
        },
      );
      if (result.price?.sale_percent !== next.sale_percent) {
        throw new Error("服务尚未确认售卖比例，请刷新后重新保存。");
      }
      if (result.price?.long_context_premium !== next.long_context_premium) {
        throw new Error("服务尚未确认长上下文加价设置，请刷新后重新保存。");
      }
      if (tier && (
        result.price?.prompt_price_tier?.threshold_tokens !== tier.threshold_tokens ||
        result.price.prompt_price_tier.input_multiplier !== tier.input_multiplier ||
        result.price.prompt_price_tier.output_multiplier !== tier.output_multiplier ||
        result.price.prompt_price_tier.cache_multiplier !== tier.cache_multiplier
      )) {
        throw new Error("服务尚未确认 100k 分档规则，请等待后台更新后重新保存。");
      }
      if (result.price.model !== next.model ||
          fields.some(([field]) => result.price[field] !== next[field]) ||
          chargesCacheWrite(result.price) !== next.charge_cache_write ||
          !!result.price.verified !== !!next.verified) {
        throw new Error("服务返回的价格与提交内容不一致，请刷新核对。");
      }
      setReceipt({value: result.price, against: price});
      discard();
      onSaved(result.price);
    } catch (error) {
      setError(error instanceof Error ? error.message : "保存失败");
    } finally {
      saving.current = false;
      onPending(price.model, false);
    }
  }
  const renderRate = ([field, label]: (typeof fields)[number]) => {
    const fieldLabel = field === "cache_write" && reference.cache_write_kind === "flat"
      ? "缓存写入 · 统一单价" : label;
    const value = draft[field];
    return (
      <label className="price-field" key={field}>
        <span>{fieldLabel}{tier && <small>≤{tierLimit}</small>}</span>
        <span className="price-input-wrap">
          <span aria-hidden="true">$</span>
          <input
            className="price-number-input"
            aria-label={`${price.model} ${fieldLabel}价格`}
            aria-invalid={dirty && (!Number.isFinite(value) || value < 0 || value > MAX_PRICE) || undefined}
            type="number"
            inputMode="decimal"
            min="0"
            max={MAX_PRICE}
            step="any"
            required
            value={unpriced || !Number.isFinite(value) ? "" : value}
            placeholder={unpriced ? "未公布" : ""}
            disabled={pending || readOnly}
            onChange={event => change({ [field]: event.target.valueAsNumber })}
          />
        </span>
        {highPrice && (
          <small className="price-tier-rate" aria-label={`${price.model} 超过${tierLimit} ${label}价格`}>
            <span>&gt;{tierLimit}</span>
            <span>{Number.isFinite(highPrice[field]) ? `$${Number(highPrice[field].toPrecision(12))}` : "—"}</span>
          </small>
        )}
      </label>
    );
  };
  const sourceLabel = scoped ? existing ? "此 Key 单独设置" : "继承全局" : isManualPrice(current)
    ? "自定义价格"
    : current.source?.startsWith("inherited:")
      ? "沿用参考价"
      : reference.verified ? "官方参考价" : "未定价";
  const disabled = pending || !!readOnly;
  return (
    <form className="price-editor" noValidate onSubmit={event => {
      event.preventDefault();
      void save();
    }}>
      <header className="price-edit-header">
        <div className="price-edit-heading">
          <div>
            <Dialog.Description className={context?"price-edit-kicker":"sr-only"}>{context?choiceLabel(context.selected):"编辑模型价格"}</Dialog.Description>
            <Dialog.Title tabIndex={-1}>{price.model}</Dialog.Title>
          </div>
          <Dialog.Close type="button" className="icon-button" aria-label="关闭价格编辑" disabled={pending}><X size={18} /></Dialog.Close>
        </div>
        <div className="price-edit-meta">
          <button ref={detailsTrigger} className="button small price-info" type="button" aria-expanded={details}
            aria-label={details ? "返回价格编辑" : `查看 ${price.model} 价格说明`} onClick={() => setDetails(!details)}>
            <Info />{details ? "返回编辑" : "价格说明"}
          </button>
        </div>
      </header>
      {details && <div className="price-edit-body">
        <strong>{sourceLabel}</strong><PriceDetails model={price.model} referenceID={referenceID} />
      </div>}
      <div className="price-edit-body" hidden={details}>
        {context&&<section className="price-fill-section">
          {scoped&&<div className="price-scope-note">全局输入 / 输出 / 缓存读 · {base.verified?`$${base.input} / $${base.output} / $${base.cache_read}`:"未定价"} · 售卖 {salePercent(base)}%
            {!!targets.length&&<div>{context.exact?"对应上游":"关联对外模型"} · {targets.join("、")}</div>}
            {context.view?.varying?.has(price.model)&&<div>单价按实际路由继承，当前预览 {targets[0]}。设置的项目将应用到该名称的所有路由。</div>}
          </div>}
          <PriceFill context={context} current={current} connection={connection} edit={edit}
            disabled={disabled||conflicted} unpriced={unpriced} apply={apply} looking={setLooking} kind={reference.cache_write_kind}/>
          {existing&&<div className="price-fill-actions">
            <button type="button" className="button small" disabled={disabled||looking} onClick={()=>restore(["rates",...policyFields])}>全部恢复全局</button>
            {existing.rates&&<button type="button" className="button small" disabled={disabled||looking} onClick={()=>restore(["rates"])}>单价跟随全局</button>}
            {existing.charge_cache_write!=null&&<button type="button" className="button small" disabled={disabled||looking} onClick={()=>restore(["charge_cache_write"])}>缓存规则跟随全局</button>}
            {existing.long_context_premium!=null&&<button type="button" className="button small" disabled={disabled||looking} onClick={()=>restore(["long_context_premium"])}>长上下文跟随全局</button>}
            {existing.sale_percent!=null&&<button type="button" className="button small" disabled={disabled||looking} onClick={()=>restore(["sale_percent"])}>比例跟随全局</button>}
          </div>}
          {edit?.restore?.length ? <small>保存后恢复所选设置，跟随全局价格。</small>:null}
        </section>}
        <fieldset className="price-edit-section">
          <legend>基础单价 <small>美元 / 百万 token</small></legend>
          <div className="price-rate-grid">
            {visibleFields.slice(0, 2).map(renderRate)}
          </div>
        </fieldset>
        <fieldset className="price-edit-section">
          <legend>缓存单价 <small>美元 / 百万 token</small></legend>
          <div className="price-rate-grid" data-ttl={reference.cache_write_kind === "ttl" || undefined}>
            {visibleFields.slice(2).map(renderRate)}
          </div>
          {reference.cache_write_kind !== "ttl" && (
            <p className="price-section-note">
              {reference.cache_write_kind === "input"
                ? "缓存写入随输入单价，不单独设置 5 分钟或 1 小时价格。"
                : "缓存写入使用统一单价，不按时长分档。"}
            </p>
          )}
        </fieldset>
        <fieldset className="price-edit-section">
          <legend>估算规则</legend>
          <label className="price-rule">
            <span><strong>售卖比例</strong></span>
            <span className="price-input-wrap price-percent">
              <input
                className="price-number-input"
                aria-label={`${price.model} 售卖价格百分比`}
                type="number"
                inputMode="decimal"
                min="0"
                max={MAX_SALE}
                step="any"
                required
                value={Number.isFinite(salePercent(draft)) ? salePercent(draft) : ""}
                disabled={disabled}
                onChange={event => change({ sale_percent: event.target.valueAsNumber })}
              />
              <span aria-hidden="true">%</span>
            </span>
          </label>
          <PriceToggle name={`${price.model} 计算缓存写入费用`} label="计算缓存写入费用"
            checked={chargesCacheWrite(draft)} disabled={disabled}
            onChange={charge_cache_write => change({ charge_cache_write })} />
          {tier ? (
            <div className="price-rule">
              <span><strong>长上下文</strong><small>总输入（含缓存）超过 {tierLimit}，整次请求单价 ×{tier.input_multiplier}。</small></span>
              <span className="price-source-badge">自动分档</span>
            </div>
          ) : (
            <PriceToggle name={`${price.model} 超过272k加价`} label="超过 272k 加价"
              hint="总输入（含缓存）超过 272,000 token 时，输入及缓存单价 ×2，输出 ×1.5。"
              checked={draft.long_context_premium ?? false} disabled={disabled}
              onChange={long_context_premium => change({ long_context_premium })} />
          )}
          <PriceToggle name={`${price.model} 确认价格并用于估算`} label="确认价格并用于估算"
            checked={!!draft.verified} disabled={disabled}
            onChange={verified => change({ verified })} />
        </fieldset>
      </div>
      <footer className="price-edit-footer" hidden={details}>
        <div className="price-form-status" aria-live="polite">
        {!readOnly && <p role="status">{pending ? "正在保存…" : saved ? "价格已保存" : dirty
          ? invalid || conflicted || error ? "未保存" : scoped?"仅修改此 Key 的当前模型，会重算历史估算。":context?"修改会影响继承此价格的 Key，并重算历史估算。":"未保存 · 修改会重算历史估算，不影响实际扣费。"
          : ""}</p>}
        {readOnly && <p role="status">{context?.view?.read_only?"此 Key 已退出实时目录，仅可查看或作为复制来源。":"当前价格读取失败，刷新成功后才能编辑。"}</p>}
        {conflicted && <p role="alert">服务端价格已变化，请放弃草稿以查看最新价格。</p>}
        {error && <p role="alert">{price.model}：{error}</p>}
        {dirty && invalid && <p role="status">请核对价格和售卖比例的范围。</p>}
        </div>
        <div className="price-edit-actions">
          <div>
            {dirty && <button className="button small" type="button" disabled={pending} onClick={discard}>放弃草稿</button>}
            <button className="button primary small" type="submit" disabled={blocked}>
              {pending ? <Spinner small /> : saved ? <Check size={14} /> : <Save size={14} />}
              {pending ? "保存中" : saved ? "已保存" : canAdopt ? "采用参考价" : scoped?"保存到此 Key":"保存价格"}
            </button>
          </div>
        </div>
      </footer>
    </form>
  );
}

function PriceToggle({ name, label, hint, checked, disabled, onChange }: {
  name: string;
  label: string;
  hint?: string;
  checked: boolean;
  disabled: boolean;
  onChange: (checked: boolean) => void;
}) {
  return (
    <label className="price-rule">
      <span><strong>{label}</strong>{hint && <small>{hint}</small>}</span>
      <span className="price-table-toggle">
        <input type="checkbox" aria-label={name} checked={checked} disabled={disabled}
          onChange={event => onChange(event.target.checked)} />
        <span aria-hidden="true" />
      </span>
    </label>
  );
}

export function PriceSettings({
  prices,
  context,
  loading,
  error,
  connection,
  onSaved,
  refreshAction,
  drafts: externalDrafts,
  onDraftChange,
  pendingModels: externalPending,
  onPendingChange,
}: {
  prices: ModelPrice[];
  context?:PriceContext;
  loading: boolean;
  error?: string;
  connection: Connection;
  onSaved: (price: ModelPrice) => void;
  refreshAction?: ReactNode;
  drafts?: PriceDrafts;
  onDraftChange?: Dispatch<SetStateAction<PriceDrafts>>;
  pendingModels?: Set<string>;
  onPendingChange?: Dispatch<SetStateAction<Set<string>>>;
}) {
  const [filter, setFilter] = useState("");
  const [customColumns, setCustomColumns] = useTableColumns("uni-console:price-columns:v2", priceColumns,
    {key:"uni-console:price-columns:v1", append:["fast","ultrafast"]});
  const visibleColumns = customColumns ?? (context?["input","output","cache_read","sale_percent"] as const:defaultPriceColumns);
  const scoped=!!context?.selected;
  const readOnly=!!error||!!context?.view?.read_only||scoped&&!context?.view;
  const [editing, setEditing] = useState("");
  const [details, setDetails] = useState(false);
  const detailsTrigger = useRef<HTMLButtonElement>(null);
  const editorOpener = useRef<HTMLElement | null>(null);
  const [localDrafts, setLocalDrafts] = useState<PriceDrafts>(() => new Map());
  const drafts = externalDrafts ?? localDrafts;
  const setDrafts = onDraftChange ?? setLocalDrafts;
  const [localPending, setLocalPending] = useState(() => new Set<string>());
  const pendingModels = externalPending ?? localPending;
  const setPendingModels = onPendingChange ?? setLocalPending;
  const [newNames,setNewNames]=useState<string[]>([]);
  const all = useMemo(() => {
    const byName=new Map(prices.map(p=>[p.model,p]));
    const list=displayedModelPrices(prices).map(p=>context?.exact&&scoped?byName.get(p.model)??p:p);
    const known=new Set(list.map(p=>p.model));
    for(const price of prices) {
      if(!known.has(price.model) && (context?.exact||canonicalPriceModel(price.model)===price.model) &&
          validModelID(price.model) && (context||["manual","fact-discovered"].includes(price.source||""))) {
        list.push(price);
        known.add(price.model);
      }
    }
    for(const model of new Set([...newNames,...drafts.keys(),...(context?.aliases.keys()??[])])) {
      if(!known.has(model)) {
        const fallback=context?.exact?byName.get(canonicalPriceModel(model)):undefined;
        list.push(fallback?{...fallback,model}:blankPrice(model));
      }
    }
    return list;
  }, [prices,newNames,drafts,context]);
  const requested=filter.trim();
  const priceModel=context?.exact?requested:canonicalPriceModel(requested);
  const existing=all.some(p=>p.model===priceModel);
  const visible = all.filter(({model}) => {
    const names = context?.aliases.get(model) ?? [];
    const relevant = names.length || (!context?.exact && context?.view?.overrides[model]) ||
      drafts.has(model) || newNames.includes(model);
    if (scoped && !context?.showAll && !requested && !relevant) return false;
    return (context?.exact ? [model] : [model,...names]).some(id=>id.toLowerCase().includes(requested.toLowerCase()));
  });
  const editedPrice = all.find(price => price.model === editing);
  const dirtyCount = drafts.size;
  useEffect(() => {
    if (!dirtyCount || externalDrafts) return;
    const warn = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = ""; };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirtyCount, !!externalDrafts]);
  return (
    <section className="data-panel prices-panel">
      <div className="data-heading price-heading workbench-heading">
        <div className="data-title">
          <SlidersHorizontal size={19} />
          <h2>模型价格</h2>
          {!context&&<WorkbenchNotice urgent label="价格读取失败" messages={[error && `${error} · 当前配置未核实，参考价只读。`]} />}
        </div>
        <div className="workbench-tools">
          <WorkbenchDisclosure label={filter ? "筛选 1" : "筛选"} icon={<Search size={14} aria-hidden="true" />}>
          <label className="price-search-field">
            <Search size={15} aria-hidden="true" />
            <input
              className="price-search"
              aria-label="搜索模型价格"
              placeholder="搜索模型价格…"
              value={filter}
              onChange={(event) => setFilter(event.target.value)}
            />
          </label>
          <button type="button" className="button small" disabled={readOnly||loading||!validModelID(requested)}
            title={context?.exact?"输入完整模型 ID，保留全部后缀。":"输入完整的上游模型 ID。版本后缀沿用对应基础模型价格。"}
            onClick={event=>{
              editorOpener.current=event.currentTarget;
              setDetails(false);
              if(!existing)setNewNames(names=>[...names,priceModel]);
              setEditing(priceModel);
            }}>{!existing?"为此 ID 添加价格":priceModel===requested?"编辑此模型价格":"编辑基础模型价格"}</button>
          <TableColumns choices={priceColumns} value={visibleColumns} onChange={setCustomColumns}
            onReset={() => setCustomColumns(null)} />
          </WorkbenchDisclosure>
          {refreshAction}
        </div>
      </div>
      {context&&<div className="price-scope-title">
        <strong title={choiceLabel(context.selected)}>{choiceLabel(context.selected)}</strong>
        {scoped&&<label><input type="checkbox" checked={context.showAll} onChange={e=>context.setShowAll(e.target.checked)}/>全部模型</label>}
        <div className="price-scope-status" role="status">{error?"读取失败，当前价格只读，请刷新。":context.view?.read_only?"历史 Key · 只读":scoped?context.exact?"按完整调用模型名称单独计价":"按实际调用的上游模型计价":"未单独设置的 Key 继承全局价格"}</div>
      </div>}
      {loading ? <TableLoading kind="prices" /> : <>
      <div className="price-overview-wrap" role="region" aria-label="模型价格列表" tabIndex={0}>
        <table className="price-overview-table" aria-label="模型价格">
          <thead>
            <tr>
              <th scope="col">模型</th>
              {visibleColumns.map(column => <th scope="col" key={column}>{priceColumnLabels.get(column)}{column !== "sale_percent" && <small className="price-column-unit">{column === "fast" || column === "ultrafast" ? "输入 / 输出 / 缓存读取" : "美元 / 百万 token"}</small>}</th>)}
            </tr>
          </thead>
          <tbody>
            {visible.map(price => {
              const referenceID=context?.view?.references?.[price.model]??canonicalPriceModel(price.model);
              const published = price.verified || isManualPrice(price) || references.get(referenceID)?.verified;
              const varying=context?.view?.varying?.get(price.model);
              return <tr key={price.model}>
                <th scope="row"><button type="button" className="price-model-open" aria-label={`编辑 ${price.model}`} title={`编辑 ${price.model}`} onClick={event => {
                  editorOpener.current = event.currentTarget;
                  setDetails(false);
                  setEditing(price.model);
                }}>
                  <span>{price.model}</span>
                  <span className="price-edit-affordance" aria-hidden="true"><Pencil />编辑</span>
                </button>
                {context?<small className="price-row-state">
                  {drafts.has(price.model)?"未保存":varying?"部分按上游继承":!price.verified?(published?"待确认":"未定价"):scoped?
                    context.view?.overrides[price.model]?(Object.keys(context.view.overrides[price.model]).length===1&&context.view.overrides[price.model].sale_percent!=null?"仅调比例":"单独设置"):"继承全局":
                    isManualPrice(price)?"全局自定义":"全局参考价"}
                  {!context.exact&&context.aliases.get(price.model)?.some(name=>name!==price.model)&&<span title={context.aliases.get(price.model)?.join("、")}> ← {context.aliases.get(price.model)?.filter(n=>n!==price.model).join("、")}</span>}
                </small>:(drafts.has(price.model) || !price.verified) && <small>{drafts.has(price.model) ? "未保存" : published ? "待确认" : "Standard 未定价"}</small>}</th>
                {visibleColumns.map(column => <td key={column}>{varying?.has(column)?"按上游":priceColumnValue(price, column,referenceID)}</td>)}
              </tr>;
            })}
            {!visible.length && (
              <tr>
                <td colSpan={1 + visibleColumns.length} className="price-empty">
                  没有匹配的模型
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
      <div className="price-table-footer">
        <span>
          {filter||scoped
            ? `显示 ${visible.length} / ${all.length} 个模型`
            : `共 ${all.length} 个模型`}
        </span>
        <span>美元 / 百万 token · Fast / Ultrafast 官方参考价{dirtyCount > 0 && ` · ${dirtyCount} 项未保存`}</span>
      </div>
      </>}
      <Dialog.Root open={!!editedPrice} onOpenChange={open => { if (!open && !pendingModels.has(editing)) setEditing(""); }}>
        {editedPrice && <Dialog.Portal>
          <Dialog.Overlay className="dialog-overlay" />
          <Dialog.Content className="connection-dialog price-edit-dialog" onEscapeKeyDown={event => {
            if (details) { event.preventDefault(); setDetails(false); detailsTrigger.current?.focus(); }
          }} onCloseAutoFocus={event => {
            event.preventDefault();
            editorOpener.current?.focus({preventScroll:true});
          }}>
              <PriceEditor key={editedPrice.model} price={editedPrice} connection={connection} onSaved={onSaved} readOnly={readOnly} context={context}
                details={details} setDetails={setDetails} detailsTrigger={detailsTrigger}
                edit={drafts.get(editedPrice.model)} pending={pendingModels.has(editedPrice.model)}
                onPending={(model, pending) => setPendingModels(previous => {
                  const next = new Set(previous);
                  if (pending) next.add(model); else next.delete(model);
                  return next;
                })}
                onEdit={(model, edit) => setDrafts(previous => {
                  const next = new Map(previous);
                  if (edit) next.set(model,edit); else next.delete(model);
                  return next;
                })} />
          </Dialog.Content>
        </Dialog.Portal>}
      </Dialog.Root>
    </section>
  );
}
