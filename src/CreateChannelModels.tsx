import { useState } from "react";
import type { ReactNode } from "react";
import { Plus, Search } from "./icons";
import { ModelAliases, aliasMappings } from "./ModelAliases";
import type { ModelAlias } from "./ModelAliases";
import "./createChannelModels.css";

export function CreateChannelModels({
  models,
  aliases,
  onAliases,
  onAdd,
  disabled,
  discovery,
}: {
  models: string[];
  aliases: ModelAlias[];
  onAliases: (aliases: ModelAlias[]) => void;
  onAdd: (model: string) => void;
  disabled: boolean;
  discovery: ReactNode;
}) {
  const [search, setSearch] = useState("");
  const [manual, setManual] = useState(false);
  const [name, setName] = useState("");
  const [error, setError] = useState("");
  const visible = models.filter((m) =>
    m.toLowerCase().includes(search.trim().toLowerCase()),
  );
  function add() {
    const model = name.trim();
    if (!model || /[\r\n\t]/.test(model)) {
      setError("请输入有效的模型名称");
      return;
    }
    onAdd(model);
    setName("");
    setManual(false);
    setSearch("");
    setError("");
  }
  const mapping = aliasMappings(aliases, models);
  return (
    <section className="create-channel-models" aria-label="模型与映射">
      <div className="create-models-heading">
        <h3>
          上游模型 <small>共 {models.length} 个模型</small>
        </h3>
        <div className="create-models-actions">
          {discovery}
          <button
            type="button"
            className="button small"
            disabled={disabled}
            onClick={() => setManual((v) => !v)}
          >
            <Plus size={14} />
            手动添加
          </button>
        </div>
      </div>
      {manual && (
        <div className="create-model-manual">
          <input
            aria-label="手动模型名称"
            placeholder="输入上游模型名称"
            autoFocus
            value={name}
            disabled={disabled}
            onChange={(e) => setName(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                add();
              }
            }}
          />
          <button
            type="button"
            className="button small"
            disabled={disabled || !name.trim()}
            onClick={add}
          >
            添加模型
          </button>
          {error && (
            <p role="alert" className="negative">
              {error}
            </p>
          )}
        </div>
      )}
      {!!models.length && (
        <div className="create-models-filter">
          <label>
            <Search size={14} />
            <input
              aria-label="搜索上游模型"
              placeholder="搜索模型…"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          </label>
        </div>
      )}
      {models.length ? (
        <>
          <ul className="upstream-catalog" aria-label="上游模型目录">
            {visible.map((model) => (
              <li key={model}>{model}</li>
            ))}
          </ul>
          {!visible.length && <p className="muted">没有匹配的模型</p>}
        </>
      ) : (
        <p className="create-models-empty">获取上游模型，或手动添加模型名称</p>
      )}
      <ModelAliases
        models={models}
        aliases={aliases}
        onChange={onAliases}
        disabled={disabled}
      />
      {mapping.error && (
        <p role="alert" className="negative">
          {mapping.error.replace(
            "取消勾选同名原模型或更换名称",
            "更换对外名称",
          )}
        </p>
      )}
    </section>
  );
}
