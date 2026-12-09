import { isToolUseCheckModel } from "./sub2apiModels";
import type { SubTarget } from "./Sub2apiChecks";
import type { CompactionResult } from "./SubCompaction";

export interface ToolUseModel {
  model: string;
  state: string;
  result?: CompactionResult | null;
}
export interface ToolUseResult extends CompactionResult {
  models?: ToolUseModel[];
}
export const toolUseLabels = {
  supported: "支持工具调用",
  unsupported: "不支持工具调用",
  error: "检测失败",
  untested: "未检测",
  not_applicable: "不适用",
};
export const toolUseDescription =
  "逐个检测渠道已验证可用的 GPT、Codex 和 Gemini 模型。按模型协议调用 Codex custom exec 或 Gemini Function Calling，核对指定工具和参数，不执行工具。检测结果仅代表对应模型本次检测。";
export function toolUseModels(result?: ToolUseResult): ToolUseModel[] {
  if (result?.models) return result.models;
  // Older channel-wide records are evidence for exactly one named model.
  return result?.model ? [{ model: result.model, state: "done", result }] : [];
}
export function modelToolUse(
  target: Pick<SubTarget, "tool_use">,
  model: string,
) {
  if (!isToolUseCheckModel(model)) return undefined;
  const result =
    toolUseModels(target.tool_use).find((m) => m.model === model)?.result ||
    undefined;
  return result?.status === "not_applicable" ? undefined : result;
}
export function toolUseFailed(
  target: Pick<SubTarget, "tool_use">,
  model: string,
) {
  const status = modelToolUse(target, model)?.status;
  return status === "unsupported" || status === "error";
}
export function toolUseCandidates(target: SubTarget) {
  return [
    ...new Set([
      ...(target.models || [])
        .filter((m) => m.result?.availability.status === "success")
        .map((m) => m.model),
      ...(target.result?.availability.status === "success"
        ? [target.result.model]
        : []),
      ...toolUseModels(target.tool_use).map((m) => m.model),
    ]),
  ].filter(isToolUseCheckModel);
}
export function toolUseStatus(target: SubTarget, model?: string) {
  if (model && !isToolUseCheckModel(model)) return "not_applicable";
  if (model) return modelToolUse(target, model)?.status || "untested";
  const statuses = toolUseCandidates(target).map(
    (m) => modelToolUse(target, m)?.status || "untested",
  );
  if (statuses.includes("unsupported")) return "unsupported";
  if (statuses.includes("error")) return "error";
  if (!statuses.length || statuses.includes("untested")) return "untested";
  return "supported";
}
export function toolUseMatches(
  target: SubTarget,
  filter: string,
  model?: string,
) {
  if (!filter) return true;
  if (model) return toolUseStatus(target, model) === filter;
  // A failed/unknown model must remain discoverable in a mixed channel.
  const candidates = toolUseCandidates(target);
  return filter === "supported"
    ? toolUseStatus(target) === filter
    : candidates.length
      ? candidates.some((m) => toolUseStatus(target, m) === filter)
      : toolUseStatus(target) === filter;
}
