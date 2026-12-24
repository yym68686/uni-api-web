import { useEffect, useState } from "react";
import * as Dialog from "@radix-ui/react-dialog";
import { Settings2 } from "./icons";
import { CompactDialogHeader } from "./CompactDialog";
import { SUB_MODELS } from "./sub2apiModels";
import { controlRequest } from "./api";
import {
  directoryPlan,
  modelProtocol,
  modes,
  nonText,
  protocols,
  uniqueModels,
  validModelID,
  type DirectoryMode,
  type SiteDirectory,
} from "./siteModelDirectory";

interface SettingsProps {
  models: string[];
  extraModels?: string[];
  onSave: (models: string[]) => void;
  directory?: {
    account: string;
    search: string;
    unavailable: boolean;
    onQueued: () => void;
  };
}

const filters = {
  all: "全部已知",
  builtin: "内置",
  upstream: "上游目录",
  added: "本次新增",
  selected: "已勾选",
  manual: "手动添加",
  media: "非文本",
};
const sourceNames: Record<string, string> = {
  key: "检测 Key",
  plaza: "模型广场",
  channel: "渠道声明",
  newapi: "New API",
};
const readCatalog = (signal?: AbortSignal) =>
  controlRequest<SiteDirectory>("/v1/sub2api/model-catalog", { signal });

export function SubModelSettings(props: SettingsProps) {
  const [open, setOpen] = useState(false);
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger asChild>
        <button
          className="button small sub-check-icon"
          aria-label="检测模型设置"
          title="检测模型设置"
        >
          <Settings2 size={15} />
        </button>
      </Dialog.Trigger>
      {open && (
        <Dialog.Portal>
          <Dialog.Overlay className="dialog-overlay" />
          <ModelDialog {...props} close={() => setOpen(false)} />
        </Dialog.Portal>
      )}
    </Dialog.Root>
  );
}

function ModelDialog({
  models,
  extraModels = [],
  onSave,
  directory,
  close,
}: SettingsProps & { close: () => void }) {
  const [draft, setDraft] = useState(
    () => new Set(models.filter((m) => !nonText(m))),
  );
  const [snapshot, setSnapshot] = useState<SiteDirectory>({
    groups: [],
    custom: {},
  });
  const [account, setAccount] = useState("");
  const [group, setGroup] = useState("");
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<keyof typeof filters>("all");
  const [limit, setLimit] = useState(80);
  const [input, setInput] = useState("");
  const [protocol, setProtocol] = useState("auto");
  const [changes, setChanges] = useState<Record<string, string>>({});
  const [mode, setMode] = useState<DirectoryMode>("selected");
  const [preview, setPreview] = useState<ReturnType<typeof directoryPlan>>();
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState("");
  const [submitted, setSubmitted] = useState(false);
  const [loading, setLoading] = useState(!!directory);
  const [initial] = useState(directory);
  useEffect(() => {
    if (!initial) return;
    const controller = new AbortController();
    void readCatalog(controller.signal)
      .then((data) => {
        if (controller.signal.aborted) return;
        if (!Array.isArray(data.groups)) throw Error("目录暂不可用");
        setSnapshot(data);
        const matches = uniqueModels(
          data.groups
            .filter((g) =>
              initial.account
                ? g.account_id === initial.account
                : g.account === initial.search.trim(),
            )
            .map((g) => g.account_id),
        );
        if (matches.length === 1) setAccount(matches[0]);
      })
      .catch(() => {
        if (!controller.signal.aborted)
          setError(
            "站点目录读取失败，请重新打开设置重试。已保存的选择仍可使用。",
          );
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [initial]);
  const accounts = new Map(
    snapshot.groups.map((g) => [g.account_id, g.account]),
  );
  const siteGroups = snapshot.groups.filter((g) => g.account_id === account);
  const scope = account
    ? siteGroups.filter((g) => !group || String(g.group_id) === group)
    : snapshot.groups;
  const upstream = new Set(scope.flatMap((g) => g.models));
  const added = new Set(scope.flatMap((g) => (g.failed ? [] : g.added)));
  const prefs = { ...snapshot.custom, ...changes };
  const manual = input.trim();
  const available = uniqueModels([
    ...SUB_MODELS,
    ...upstream,
    ...Object.keys(prefs),
    ...models,
    ...extraModels,
    ...snapshot.groups.flatMap((g) => g.models),
  ]);
  const chosen = available.filter((m) => draft.has(m));
  const filtered = available.filter((m) => {
    if (!m.toLowerCase().includes(query.trim().toLowerCase())) return false;
    switch (filter) {
      case "builtin":
        return SUB_MODELS.includes(m);
      case "upstream":
        return upstream.has(m);
      case "added":
        return added.has(m);
      case "selected":
        return draft.has(m);
      case "manual":
        return Object.hasOwn(prefs, m);
      case "media":
        return nonText(m);
      default:
        return true;
    }
  });
  const builtins = filtered.filter((m) => SUB_MODELS.includes(m));
  const extras = filtered.filter((m) => !SUB_MODELS.includes(m));
  const problem = !draft.size
    ? "至少选择一个模型"
    : draft.size > 256
      ? "默认检测最多选择 256 个模型"
      : "";
  const failed = scope.filter((g) => g.failed).length;
  const last = Math.max(0, ...scope.map((g) => g.refreshed_at));
  const sources = uniqueModels(scope.flatMap((g) => g.source.split(" ")))
    .map((s) => sourceNames[s])
    .filter(Boolean);
  const manualError = !validModelID(manual)
    ? "请填写有效的模型 ID（最多 256 字节）"
    : nonText(manual)
      ? "非文本模型不支持当前检测协议"
      : "";
  const plan =
    account && !loading
      ? directoryPlan(scope, mode, chosen, manual)
      : undefined;
  const changed = Object.keys(changes).length > 0;
  const saving = !!busy;
  const status =
    error ||
    busy ||
    notice ||
    (loading
      ? "正在读取分组目录…"
      : directory?.unavailable
        ? "渠道表尚未就绪，站点目录独立读取。"
        : "新模型默认不勾选。无定价的模型无法估算利润。");
  function clearNotice() {
    setError("");
    setNotice("");
  }
  function select(names: string[], checked: boolean) {
    const next = new Set(draft);
    for (const m of names)
      if (!nonText(m)) {
        if (checked) next.add(m);
        else next.delete(m);
      }
    setDraft(next);
  }
  function add() {
    clearNotice();
    if (manualError) {
      setError(manualError);
      return;
    }
    if (SUB_MODELS.includes(manual)) {
      setError("内置模型已有固定协议，请直接勾选。");
      return;
    }
    setChanges({ ...changes, [manual]: protocol });
    setQuery(manual);
    setFilter("manual");
    setLimit(80);
    setNotice("已加入草稿，保存设置后生效。需要默认检测时请勾选。");
  }
  async function refresh() {
    setBusy("正在读取上游模型，不发送推理请求…");
    clearNotice();
    try {
      const result = await controlRequest<{ updated: number; failed: number }>(
        `/v1/sub2api/accounts/${encodeURIComponent(account)}/model-catalog`,
        { method: "POST", body: JSON.stringify({ group_id: Number(group) }) },
      );
      const next = await readCatalog();
      if (!Array.isArray(next.groups))
        throw Error("刷新后读取失败，请重新打开设置核对。");
      setSnapshot(next);
      setQuery("");
      setFilter("upstream");
      setLimit(80);
      setNotice(
        `更新 ${result.updated} 个分组，失败 ${result.failed} 个。失败分组保留上次目录。`,
      );
    } catch (e) {
      setError(
        e instanceof Error ? e.message : "刷新失败，请重新打开设置核对。",
      );
    } finally {
      setBusy("");
    }
  }
  async function save() {
    if (problem || saving) return;
    if (changed) {
      setBusy("正在保存检测协议…");
      clearNotice();
      try {
        await controlRequest("/v1/sub2api/model-preferences", {
          method: "POST",
          body: JSON.stringify({ models: changes }),
        });
      } catch (e) {
        setError(e instanceof Error ? e.message : "检测协议保存失败");
        return;
      } finally {
        setBusy("");
      }
    }
    onSave(chosen);
    close();
  }
  function review() {
    clearNotice();
    if (!plan || !account) {
      setError("请先选择站点");
      return;
    }
    if (mode === "manual" && manualError) {
      setError(manualError);
      return;
    }
    if (
      changed ||
      (mode === "manual" &&
        protocol !== (Object.hasOwn(prefs, manual) ? prefs[manual] : "auto"))
    ) {
      setError(
        "如需修改协议，请点击「添加或更新」并保存设置，再重新打开预览。",
      );
      return;
    }
    if (mode === "selected" && problem) {
      setError(problem);
      return;
    }
    if (!plan.count) {
      setError(
        "没有可检测项。请检查目录、检测开关、专用 Key 和账号任务状态。首次同步只建立新增基线。",
      );
      return;
    }
    setSubmitted(false);
    setPreview(plan);
  }
  async function submit() {
    if (!preview || saving || submitted) return;
    setBusy("正在提交分组检测…");
    clearNotice();
    try {
      await controlRequest("/v1/sub2api/checks", {
        method: "POST",
        body: JSON.stringify({
          directory_mode: mode,
          targets: preview.targets,
        }),
      });
      directory?.onQueued();
      setSubmitted(true);
      setNotice("已提交，请在渠道管理查看进度。");
    } catch (e) {
      setError(
        (e instanceof Error ? e.message : "提交结果未知") +
          " 请先核对任务状态，再重新预览。",
      );
      setPreview(undefined);
    } finally {
      setBusy("");
    }
  }
  function list(label: string, names: string[], count: number) {
    if (!names.length) return null;
    const text = names.filter((m) => !nonText(m));
    return (
      <section className="catalog-block">
        <div
          className="sub-model-settings-actions"
          role="group"
          aria-label={label + "选择"}
        >
          <span>
            {label} · 已选 {text.filter((m) => draft.has(m)).length} /{" "}
            {text.length}
            {names.length > text.length &&
              ` · 非文本 ${names.length - text.length}`}
          </span>
          <button
            className="button small"
            aria-label={"全选" + label}
            disabled={!text.length}
            onClick={() => select(text, true)}
          >
            全选
          </button>
          <button
            className="button small"
            aria-label={"清空" + label}
            disabled={!text.length}
            onClick={() => select(text, false)}
          >
            清空
          </button>
        </div>
        <div className="sub-model-settings-options">
          {names.slice(0, count).map((m) => (
            <label key={m}>
              <input
                type="checkbox"
                aria-label={m}
                disabled={nonText(m)}
                checked={draft.has(m)}
                onChange={(e) => select([m], e.target.checked)}
              />
              <span>
                {m}
                <small>
                  {nonText(m) ? "非文本 · 仅展示" : modelProtocol(m, prefs)}
                  {upstream.has(m) ? " · 上游" : ""}
                  {added.has(m) ? " · 新增" : ""}
                  {Object.hasOwn(prefs, m) ? " · 手动" : ""}
                </small>
              </span>
            </label>
          ))}
        </div>
        {names.length > count && (
          <button
            className="button small"
            onClick={() => setLimit(limit + 100)}
          >
            显示更多（剩余 {names.length - count}）
          </button>
        )}
      </section>
    );
  }
  return (
    <Dialog.Content
      className="guide-dialog compact-dialog sub-model-settings"
      onEscapeKeyDown={(e) => {
        if (saving) e.preventDefault();
      }}
      onPointerDownOutside={(e) => {
        if (saving) e.preventDefault();
      }}
    >
      <CompactDialogHeader
        context={
          preview
            ? "仅提交以下分组和模型，不改变默认勾选或路由。"
            : "勾选用于账号同步和未指定模型的批量检测。分组检测独立提交。"
        }
        closeLabel="关闭模型设置"
        busy={saving}
      >
        {preview ? "核对分组检测范围" : "检测模型设置"}
      </CompactDialogHeader>
      <div className="catalog-message" role={error ? "alert" : "status"}>
        {status}
      </div>
      {preview ? (
        <div className="compact-dialog-scroll catalog-review">
          <strong>
            {accounts.get(account)} · {modes[mode]}
          </strong>
          <p>
            {preview.targets.length} 个分组 · {preview.unique} 个模型 · 预计{" "}
            {preview.count} 次基础请求
          </p>
          <p>
            跳过 {preview.skipped}{" "}
            个未就绪、关闭检测或无符合项的分组。实际检测可能收费，质量和能力等附加检测另计。
          </p>
          {preview.targets.map((t) => (
            <details key={t.group_id}>
              <summary>
                #{t.group_id}{" "}
                {scope.find((g) => g.group_id === t.group_id)?.name} ·{" "}
                {t.models.length} 项
              </summary>
              <p>
                {t.models
                  .map((m) => m + " (" + modelProtocol(m, prefs) + ")")
                  .join("、")}
              </p>
            </details>
          ))}
        </div>
      ) : (
        <div className="compact-dialog-scroll">
          <fieldset disabled={saving} className="catalog-controls">
            {directory && (
              <>
                <div className="catalog-line">
                  <select
                    aria-label="目录站点"
                    value={account}
                    disabled={loading}
                    onChange={(e) => {
                      setAccount(e.target.value);
                      setGroup("");
                      clearNotice();
                      setFilter(e.target.value ? "upstream" : "all");
                      setQuery("");
                      setLimit(80);
                    }}
                  >
                    <option value="">全部站点</option>
                    {[...accounts].map(([id, name]) => (
                      <option key={id} value={id}>
                        {name}
                        {[...accounts.values()].filter((n) => n === name)
                          .length > 1
                          ? " · " + id.slice(-6)
                          : ""}
                      </option>
                    ))}
                  </select>
                  <select
                    aria-label="目录分组"
                    value={group}
                    disabled={!account}
                    onChange={(e) => {
                      setGroup(e.target.value);
                      clearNotice();
                      setFilter("upstream");
                      setQuery("");
                      setLimit(80);
                    }}
                  >
                    <option value="">全部分组</option>
                    {siteGroups.map((g) => (
                      <option key={g.group_id} value={g.group_id}>
                        #{g.group_id} {g.name}
                      </option>
                    ))}
                  </select>
                  <button
                    className="button small"
                    disabled={!account}
                    onClick={() => void refresh()}
                  >
                    刷新目录
                  </button>
                </div>
                <div className="catalog-info">
                  {upstream.size} 个上游模型 · {added.size} 个新增 · {failed}{" "}
                  组失败
                  {last
                    ? " · 最近更新 " + new Date(last * 1000).toLocaleString()
                    : " · 尚未刷新"}
                  {sources.length ? " · " + sources.join(" / ") : ""}
                </div>
                <div className="catalog-line">
                  <input
                    aria-label="手动模型 ID"
                    placeholder="手动输入模型 ID"
                    value={input}
                    onChange={(e) => {
                      setInput(e.target.value);
                      setProtocol(
                        Object.hasOwn(prefs, e.target.value.trim())
                          ? prefs[e.target.value.trim()]
                          : "auto",
                      );
                      clearNotice();
                    }}
                  />
                  <select
                    aria-label="检测协议"
                    value={protocol}
                    disabled={loading || SUB_MODELS.includes(manual)}
                    onChange={(e) => setProtocol(e.target.value)}
                  >
                    {Object.entries(protocols).map(([p, name]) => (
                      <option key={p} value={p}>
                        {name}
                      </option>
                    ))}
                  </select>
                  <button
                    className="button small"
                    disabled={loading || !manual}
                    onClick={add}
                  >
                    添加或更新
                  </button>
                </div>
                <div className="catalog-line">
                  <select
                    aria-label="分组检测范围"
                    value={mode}
                    onChange={(e) => {
                      setMode(e.target.value as DirectoryMode);
                      clearNotice();
                    }}
                  >
                    {Object.entries(modes).map(([p, name]) => (
                      <option key={p} value={p}>
                        {name}
                      </option>
                    ))}
                  </select>
                  <button
                    className="button small"
                    disabled={!account}
                    onClick={review}
                  >
                    预览分组检测
                  </button>
                </div>
              </>
            )}
            <div className="catalog-line">
              <input
                type="search"
                aria-label="搜索模型"
                placeholder="搜索模型 ID"
                value={query}
                onChange={(e) => {
                  setQuery(e.target.value);
                  setLimit(80);
                }}
              />
              <select
                aria-label="模型来源"
                value={filter}
                onChange={(e) => {
                  setFilter(e.target.value as keyof typeof filters);
                  setLimit(80);
                }}
              >
                {Object.entries(filters).map(([p, name]) => (
                  <option value={p} key={p}>
                    {name}
                  </option>
                ))}
              </select>
            </div>
            <div className="catalog-info">
              匹配 {filtered.length} 个 ·
              全选和清空仅影响当前筛选的文本模型，含未展开项
            </div>
            {list("内置模型", builtins, builtins.length)}
            {list("额外模型", extras, limit)}
          </fieldset>
        </div>
      )}
      <div className="compact-dialog-footer">
        {preview ? (
          <>
            <button
              className="button"
              disabled={saving}
              onClick={() => {
                setPreview(undefined);
                clearNotice();
              }}
            >
              {submitted ? "返回设置" : "返回修改"}
            </button>
            {submitted ? (
              <Dialog.Close className="button primary">完成</Dialog.Close>
            ) : (
              <button
                className="button primary"
                disabled={saving}
                onClick={() => void submit()}
              >
                确认提交分组检测
              </button>
            )}
          </>
        ) : (
          <>
            <span className="dialog-footer-note">
              {problem || `默认检测已选 ${draft.size} 个`}
            </span>
            <Dialog.Close className="button" disabled={saving}>
              取消
            </Dialog.Close>
            <button
              className="button primary"
              disabled={!!problem || saving}
              onClick={() => void save()}
            >
              保存设置
            </button>
          </>
        )}
      </div>
    </Dialog.Content>
  );
}
