import { rate } from "./format";
import { astraQualityModel63 } from "./modelQuality";
import "./astraStreamSignals.css";

const stages = {
  created: "创建", in_progress: "生成中", completed: "完成", done: "done",
  incomplete: "未完成", failed: "失败", error: "错误", cancelled: "已取消",
};

export interface AstraStreamSignals {
  hit_098: boolean;
  explicit_null: boolean;
  requested_098?: boolean;
  events: {
    stage: keyof typeof stages;
    top_p: string;
    access_programs: "null" | "missing" | "standard" | "other";
  }[];
}

export function hasStreamWarning(signals?: AstraStreamSignals) {
  return !!signals && (signals.explicit_null || (signals.hit_098 && !signals.requested_098));
}

const value = (field: string) => field === "missing" ? "缺失" : field === "other" ? "其他" : field;

export function StreamEvidence({ signals }: { signals: AstraStreamSignals }) {
  const warnings = [
    signals.hit_098 && !signals.requested_098 && "top_p=0.98",
    signals.explicit_null && "access_programs=null",
  ].filter(Boolean);
  return <div className="astra-stream-evidence">
    {warnings.length > 0 && <div className="astra-stream-warning">回执需复核 · {warnings.join("、")}</div>}
    {signals.requested_098 && <div>请求已指定 top_p=0.98</div>}
    {signals.events.map((event, i) => <div key={i}>
      {stages[event.stage]} · top_p={value(event.top_p)} · {event.access_programs === "standard"
        ? "cyber=standard" : `access_programs=${value(event.access_programs)}`}
    </div>)}
    <div className="muted">回执仅供排查，不影响字形判定。</div>
  </div>;
}

interface Sample {
  model: string;
  successful: boolean;
  verdict: string;
  result: { stream_signals?: AstraStreamSignals };
}

// Compare like-for-like, scorable attempts only. A missing field does not
// qualify a sample for the 1 + standard reference group.
function groupFor(entry: Sample) {
  const signals = entry.result.stream_signals;
  if (entry.model !== astraQualityModel63 || !entry.successful || !signals || signals.requested_098 ||
      (entry.verdict !== "pass" && entry.verdict !== "fail")) return;
  const final = signals.events.at(-1);
  if (final?.stage !== "completed") return;
  if (signals.hit_098) return signals.explicit_null ? "both" : "top";
  if (signals.explicit_null) return "access";
  if (final.access_programs === "standard" && ["1", '"1"', '"1.0"'].includes(final.top_p)) return "reference";
}

export function StreamComparison({ entries }: { entries: Sample[] }) {
  const groups = {
    top: { label: "仅 top_p=0.98", passed: 0, total: 0 },
    access: { label: "仅 access_programs=null", passed: 0, total: 0 },
    both: { label: "两项均命中", passed: 0, total: 0 },
    reference: { label: "未命中且完成时为 1 + standard", passed: 0, total: 0 },
  };
  let included = 0;
  for (const entry of entries) {
    const key = groupFor(entry);
    if (!key) continue;
    included++;
    groups[key].total++;
    if (entry.verdict === "pass") groups[key].passed++;
  }
  return <details className="astra-stream-comparison">
    <summary>按流式回执对比字形通过率</summary>
    <div>
      {Object.values(groups).map(({ label, passed, total }) => <div key={label}>
        <span>{label}</span><span>{total ? `${passed}/${total} · ${rate(passed / total)}` : "暂无样本"}</span>
      </div>)}
      <p className="muted">已加载 {entries.length} 条，纳入 {included} 条可分组的有效检测。单次命中只计一组，小样本仅供参考。</p>
    </div>
  </details>;
}
