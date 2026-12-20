import { useEffect, useRef, useState } from "react";
import * as Dialog from "@radix-ui/react-dialog";
import { Plus, SlidersHorizontal, Braces, Download } from "./icons";
import { useQueryClient } from "@tanstack/react-query";
import { parse, stringify } from "yaml";
import { ApiError, controlRequest } from "./api";

import { CreateChannelModels } from "./CreateChannelModels";
import {
  readCreationModels,
  writeCreationModels,
} from "./creationModelMapping";
import type { ModelAlias } from "./ModelAliases";
import { Spinner } from "./ui";
import { automaticChannelDocument } from "./channelProtocol";
import { CompactDialogHeader } from "./CompactDialog";
import {
  customChannelsPath,
  customChannelsKey,
  type CustomChannel,
} from "./customChannels";

type Document = Record<string, unknown>;
const engineNames: Record<string, string> = {
  auto: "自动识别（由 uni-api 按上游地址判断）",
  gpt: "OpenAI / 兼容接口",
  codex: "Codex",
  claude: "Claude",
  gemini: "Gemini",
  typesafe: "TypeSafe / Jev",
  aws: "AWS Bedrock",
  vertex: "Vertex AI",
  "vertex-gemini": "Vertex Gemini",
  "vertex-claude": "Vertex Claude",
  azure: "Azure OpenAI",
  "azure-databricks": "Azure Databricks",
  openrouter: "OpenRouter",
  cloudflare: "Cloudflare Workers AI",
  cohere: "Cohere",
  jina: "Jina",
  tavily: "Tavily",
  exa: "Exa",
  "doubao-translation": "豆包翻译",
};
const initialDocument = (): Document => ({
  provider: "",
  engine: "auto",
  base_url: "",
  model: [],
});
const platformFields: Record<string, string> = {
  project_id: "项目 ID",
  region: "区域",
  client_email: "服务账号邮箱",
  private_key: "服务账号私钥",
  aws_access_key: "AWS access key",
  aws_secret_key: "AWS secret key",
  aws_session_token: "AWS session token",
  cf_account_id: "Cloudflare 账号 ID",
};
const isObject = (value: unknown): value is Document =>
  !!value && typeof value === "object" && !Array.isArray(value);

export function CreateChannel({
  user,
  onSaved,
}: {
  user: string;
  onSaved: () => void;
}) {
  const cache = useQueryClient();
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState<Document>(initialDocument);
  const [knownModels, setKnownModels] = useState<string[]>([]);
  const [selectedModels, setSelectedModels] = useState<string[]>([]);
  const [aliases, setAliases] = useState<ModelAlias[]>([]);
  const [discovering, setDiscovering] = useState(false);
  const [discoveryError, setDiscoveryError] = useState("");
  const [discoveryNote, setDiscoveryNote] = useState("");
  const discovery = useRef<AbortController | null>(null);
  useEffect(() => () => discovery.current?.abort(), []);
  const modelOptions = [
    ...new Set([
      ...knownModels,
      ...selectedModels,
      ...aliases.map((a) => a.upstream),
    ]),
  ];
  function cancelDiscovery() {
    discovery.current?.abort();
    discovery.current = null;
    setDiscovering(false);
    setDiscoveryError("");
    setDiscoveryNote("");
  }
  const [keyText, setKeyText] = useState("");
  const [advanced, setAdvanced] = useState(false);
  const [raw, setRaw] = useState("");
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  const [pending, setPending] = useState<{ id: string; body: string } | null>(
    null,
  );
  const submitting = useRef(false);
  const edit = (field: string, value: unknown) => {
    if (field === "base_url" || field === "engine") cancelDiscovery();
    setDraft((old) => ({ ...old, [field]: value }));
    setMessage("");
  };
  function basicDocument() {
    const models = writeCreationModels(selectedModels, aliases);
    const secrets = keyText
      .split("\n")
      .map((s) => s.trim())
      .filter(Boolean);
    const next: Document = { ...draft, model: models };
    if (secrets.length) next.api = secrets.length === 1 ? secrets[0] : secrets;
    else delete next.api;
    return next;
  }
  function readDocument() {
    if (!advanced) return basicDocument();
    const result: unknown = parse(raw);
    if (!isObject(result)) throw Error("请输入单个渠道的 JSON 或 YAML 对象。");
    return result;
  }
  function switchMode(next: boolean) {
    cancelDiscovery();
    try {
      const doc = readDocument();
      if (next) setRaw(stringify(doc));
      else {
        setDraft(doc);
        const models = readCreationModels(doc.model);
        setSelectedModels(models.originals);
        setAliases(models.aliases);
        setKnownModels((old) => [
          ...new Set([
            ...old,
            ...models.originals,
            ...models.aliases.map((a) => a.upstream),
          ]),
        ]);
        setKeyText(
          Array.isArray(doc.api)
            ? doc.api.join("\n")
            : typeof doc.api === "string"
              ? doc.api
              : "",
        );
        setRaw("");
      }
      setAdvanced(next);
      setMessage("");
    } catch (error) {
      setMessage(error instanceof Error ? error.message : "配置格式无效");
    }
  }
  function clearDraft() {
    setDraft(initialDocument());
    setRaw("");
    setKeyText("");
    setKnownModels([]);
    setSelectedModels([]);
    setAliases([]);
    cancelDiscovery();
    setAdvanced(false);
  }
  async function fetchModels() {
    if (discovery.current || !String(draft.base_url).trim()) return;
    const abort = new AbortController();
    discovery.current = abort;
    setDiscovering(true);
    setDiscoveryError("");
    setDiscoveryNote("");
    try {
      const result = await controlRequest<{
        models: string[];
        endpoint: string;
      }>(`${customChannelsPath}/discover`, {
        method: "POST",
        signal: AbortSignal.any([abort.signal, AbortSignal.timeout(30000)]),
        body: JSON.stringify({
          base_url: String(draft.base_url).trim(),
          api:
            keyText
              .split("\n")
              .map((k) => k.trim())
              .find(Boolean) || "",
          engine: draft.engine === "auto" ? undefined : String(draft.engine),
        }),
      });
      if (abort.signal.aborted) return;
      if (
        !Array.isArray(result.models) ||
        result.models.some((m) => typeof m !== "string" || !m.trim())
      )
        throw Error("上游模型列表格式无效");
      const found = [...new Set(result.models)];
      setKnownModels([
        ...new Set([
          ...found,
          ...selectedModels,
          ...aliases.map((a) => a.upstream),
        ]),
      ]);
      // Refreshing the catalog must preserve deliberate deselections and aliases.
      if (!modelOptions.length && !selectedModels.length && !aliases.length)
        setSelectedModels(found);
      setDiscoveryNote(
        found.length
          ? `已获取 ${found.length} 个模型`
          : "上游返回空模型列表，可手动添加",
      );
    } catch (error) {
      if (!abort.signal.aborted)
        setDiscoveryError(
          error instanceof ApiError && error.status === 404
            ? "当前服务暂未提供模型获取功能，请稍后刷新重试"
            : error instanceof Error
              ? error.message
              : "获取模型失败",
        );
    } finally {
      if (discovery.current === abort) {
        discovery.current = null;
        setDiscovering(false);
      }
    }
  }
  async function save() {
    if (submitting.current || discovering) return;
    submitting.current = true;
    setBusy(true);
    setMessage("");
    let operation = pending;
    try {
      if (!operation) {
        const definition = automaticChannelDocument(readDocument());
        operation = {
          id: crypto.randomUUID(),
          body: JSON.stringify(definition),
        };
        setPending(operation);
      }
      const channel = await controlRequest<CustomChannel>(
        `${customChannelsPath}/${operation.id}`,
        {
          method: "PUT",
          body: operation.body,
          signal: AbortSignal.timeout(30_000),
        },
      );
      if (channel?.id !== operation.id || !Array.isArray(channel.models))
        throw new Error("未收到保存回执。");
      void cache.invalidateQueries({ queryKey: customChannelsKey(user) });
      setPending(null);
      clearDraft();
      setOpen(false);
      onSaved();
    } catch (error) {
      const detail = error instanceof Error ? error.message : "保存失败";
      if (
        !operation ||
        (error instanceof ApiError &&
          [400, 401, 403, 409, 413, 422].includes(error.status))
      ) {
        setPending(null);
        setMessage(detail);
      } else {
        setMessage(`暂时无法确认结果，请核对保存结果。${detail}`);
      }
    } finally {
      submitting.current = false;
      setBusy(false);
    }
  }
  function changeOpen(next: boolean) {
    if (busy || (!next && pending)) return;
    setOpen(next);
    if (!next) {
      clearDraft();
      setMessage("");
    }
  }
  const engine = String(draft.engine ?? "auto");
  const cloudFields =
    engine === "aws"
      ? ["region", "aws_access_key", "aws_secret_key", "aws_session_token"]
      : engine.startsWith("vertex")
        ? ["project_id", "region", "client_email", "private_key"]
        : engine === "cloudflare"
          ? ["cf_account_id"]
          : [];
  return (
    <Dialog.Root open={open} onOpenChange={changeOpen}>
      <Dialog.Trigger asChild>
        <button className="button small ghost">
          <Plus size={15} />
          添加渠道
        </button>
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay channel-settings-overlay" />
        <Dialog.Content
          className="guide-dialog compact-dialog create-channel-dialog"
          aria-describedby={undefined}
        >
          <CompactDialogHeader busy={busy || !!pending}>
            添加渠道
          </CompactDialogHeader>
          <div className="compact-dialog-scroll create-channel-body">
            <fieldset disabled={busy || !!pending}>
              <div className="create-channel-mode" aria-label="渠道填写方式">
                <button
                  aria-pressed={!advanced}
                  onClick={() => switchMode(false)}
                >
                  <SlidersHorizontal size={15} />
                  基本配置
                </button>
                <button
                  aria-pressed={advanced}
                  onClick={() => switchMode(true)}
                >
                  <Braces size={15} />
                  高级配置
                </button>
              </div>
              {advanced ? (
                <label>
                  渠道配置 · JSON / YAML
                  <textarea
                    aria-label="渠道配置 · JSON / YAML"
                    className="create-channel-raw"
                    spellCheck={false}
                    value={raw}
                    onChange={(e) => setRaw(e.target.value)}
                  />
                </label>
              ) : (
                <>
                  <div className="create-channel-grid">
                    <label>
                      渠道名称
                      <input
                        value={String(draft.provider)}
                        placeholder="例如 my-channel"
                        onChange={(e) => edit("provider", e.target.value)}
                      />
                    </label>
                    <label>
                      渠道引擎
                      <select
                        value={engine}
                        onChange={(e) => edit("engine", e.target.value)}
                      >
                        {engine !== "auto" && !engineNames[engine] && (
                          <option value={engine}>{engine}</option>
                        )}
                        {Object.entries(engineNames).map(([value, label]) => (
                          <option key={value} value={value}>
                            {label}
                          </option>
                        ))}
                      </select>
                    </label>
                  </div>
                  <label>
                    上游地址
                    <input
                      value={String(draft.base_url)}
                      placeholder="https://api.example.com/v1/responses"
                      onChange={(e) => edit("base_url", e.target.value)}
                      spellCheck={false}
                    />
                  </label>
                  <label>
                    上游 API key
                    <textarea
                      value={keyText}
                      onChange={(e) => {
                        cancelDiscovery();
                        setKeyText(e.target.value);
                      }}
                      autoComplete="off"
                      spellCheck={false}
                      rows={2}
                      placeholder="每行一个密钥；AWS / Vertex 可使用下方平台凭据"
                    />
                  </label>
                  {!!cloudFields.length && (
                    <div className="create-channel-grid">
                      {cloudFields.map((field) => (
                        <label key={field}>
                          {platformFields[field]}
                          {field === "private_key" ? (
                            <textarea
                              rows={4}
                              value={String(draft[field] || "")}
                              onChange={(e) => edit(field, e.target.value)}
                              spellCheck={false}
                              autoComplete="off"
                            />
                          ) : (
                            <input
                              value={String(draft[field] || "")}
                              onChange={(e) => edit(field, e.target.value)}
                              type={
                                field.startsWith("aws_") ? "password" : "text"
                              }
                              autoComplete="off"
                            />
                          )}
                        </label>
                      ))}
                    </div>
                  )}
                  <CreateChannelModels
                    models={modelOptions}
                    selected={selectedModels}
                    aliases={aliases}
                    disabled={busy || discovering || !!pending}
                    onSelect={setSelectedModels}
                    onAliases={setAliases}
                    onAdd={(model) => {
                      setKnownModels((v) => [...new Set([...v, model])]);
                      setSelectedModels((v) => [...new Set([...v, model])]);
                    }}
                    discovery={
                      <button
                        type="button"
                        className="button small"
                        disabled={discovering || !String(draft.base_url).trim()}
                        onClick={() => void fetchModels()}
                      >
                        {discovering ? (
                          <Spinner small />
                        ) : (
                          <Download size={14} />
                        )}{" "}
                        {discovering ? "获取中…" : "获取模型"}
                      </button>
                    }
                  />
                  <p
                    role={discoveryError ? "alert" : "status"}
                    className={`create-models-feedback ${discoveryError ? "negative" : "muted"}`}
                  >
                    {discoveryError || discoveryNote}
                  </p>
                </>
              )}
            </fieldset>
          </div>
          <footer className="compact-dialog-footer">
            <p
              role={message ? "alert" : "status"}
              className="create-channel-feedback"
            >
              {message}
            </p>
            <Dialog.Close asChild>
              <button
                className="button small ghost"
                disabled={busy || !!pending}
              >
                取消
              </button>
            </Dialog.Close>
            <button
              className="button small primary"
              disabled={busy || discovering}
              onClick={() => void save()}
            >
              {busy ? "处理中…" : pending ? "核对保存结果" : "保存渠道"}
            </button>
            {pending && (
              <button
                type="button"
                className="button small ghost"
                disabled={busy}
                onClick={() => {
                  setPending(null);
                  clearDraft();
                  setOpen(false);
                  void cache.invalidateQueries({
                    queryKey: customChannelsKey(user),
                  });
                  void cache.invalidateQueries({ queryKey: ["management-query", user] });
                }}
              >
                关闭并刷新列表
              </button>
            )}
          </footer>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
