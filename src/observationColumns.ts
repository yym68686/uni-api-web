export const observationColumns = [
  { id: "remark", label: "备注", className: "column-remark" },
  { id: "multiplier", label: "倍率", className: "observation-multiplier" },
  { id: "status", label: "路由状态", className: "" },
  { id: "inflight", label: "当前并发", className: "column-run observation-inflight" },
  { id: "success", label: "尝试成功率", className: "column-run column-success" },
  { id: "passive", label: "被动检测", className: "column-run column-passive" },
  { id: "attempts", label: "尝试数", className: "column-quality" },
  { id: "wait", label: "请求前等待", className: "column-quality" },
  { id: "latency", label: "首字延迟", className: "column-run" },
  { id: "duration", label: "总时间", className: "column-quality" },
  { id: "usage", label: "Token / 缓存率", className: "column-finance" },
  { id: "estimated", label: "估算消费", className: "column-finance" },
  { id: "actual", label: "实际消费", className: "column-finance" },
  { id: "profit", label: "利润参考", className: "column-finance" },
  { id: "balance", label: "站点余额", className: "column-balance" },
  { id: "quality", label: "是否降智", className: "column-quality" },
  { id: "fingerprint", label: "指纹", className: "column-quality" },
  { id: "fast", label: "Fast", className: "column-quality" },
  { id: "ultrafast", label: "Ultrafast", className: "column-quality" },
  { id: "persistent", label: "持续模式", className: "column-quality" },
] as const;

export type ObservationColumn = typeof observationColumns[number]["id"];
export type DetectionColumn = "quality" | "fingerprint" | "fast" | "ultrafast" | "persistent";
export const observationColumnClass = Object.fromEntries(observationColumns.map(({ id, className }) => [id, className])) as Record<ObservationColumn, string>;
export type ChannelMetricLayout = "run" | "quality" | "finance" | "all";

export function observationPreset(layout: ChannelMetricLayout, compact = false, account = false): ObservationColumn[] {
  const remarks: ObservationColumn[] = account ? ["remark"] : [];
  if (compact && layout === "run") return ["multiplier", "status", "success", "passive", "balance", ...remarks];
  const detection: ObservationColumn[] = account && (layout === "quality" || layout === "all") ? ["quality", "fingerprint"] : [];
  return ["multiplier", ...detection, ...observationColumns.filter(({ id, className }) =>
    id !== "remark" && id !== "multiplier" && id !== "quality" && id !== "fingerprint" && ((id === "fast" || id === "ultrafast" || id === "persistent") ? layout === "all" && account :
      layout === "all" || (layout === "quality" && (id === "success" || id === "passive")) || id === "status" || id === "balance" || className.startsWith(`column-${layout}`)),
  ).map(({ id }) => id), ...remarks];
}
