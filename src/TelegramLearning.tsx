import { useState, useEffect } from "react";
import { controlRequest } from "./api";

type LearningRow = {
  ID: string;
  Name: string;
  Legacy?: {
    Samples: number;
    Under: number;
    Error: number | null;
    MAE: number | null;
  };
  Samples: number;
  Effective: number;
  Discounted: number;
  Under: number;
  OverBuffer: number;
  Settled: number;
  MAE: number | null;
  Error: number | null;
  BaselineError: number | null;
  Factor: number | null;
  Saved: number | null;
  Latest: number;
  Manual: boolean;
  Learned: boolean;
  Calibrated: boolean;
};
type LearningReport = {
  Hours: number;
  Sampled: number;
  Enabled: boolean;
  Stale: boolean;
  Rows: LearningRow[];
};

const percent = (x: number | null) => (x == null ? "—" : x.toFixed(1) + "%");
const stamp = (at: number) =>
  new Date(at * 1000).toLocaleString("zh-CN", {
    month: "numeric",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
const sampleCount = (n: number) => Number(n.toFixed(2)).toString();
function status(w: LearningRow, stale: boolean) {
  if (w.Manual) return "手动用量";
  if (stale) return "路由待核实";
  if (w.Learned) return "自适应";
  if (w.Calibrated) return "余量已校准";
  if (w.Factor == null) return w.Samples ? "暂无基准" : "等待数据";
  if (w.Effective < 8) return "积累样本";
  return "沿用原规则";
}

function MetricRow({ w, stale }: { w: LearningRow; stale: boolean }) {
  const legacy = w.Legacy;
  const improvement =
    w.Error != null && w.BaselineError != null
      ? w.BaselineError - w.Error
      : null;
  return (
    <tr>
      <th scope="row">
        <strong title={w.Name}>{w.Name}</strong>
        <small>
          {status(w, stale)}
          {w.Learned && w.Calibrated ? " · 已校准" : ""}
        </small>
      </th>
      <td data-label="有效样本">
        <b>{w.Samples}</b>
        <small>
          {w.Discounted
            ? "折合 " + sampleCount(w.Effective) + " 个"
            : w.Latest
              ? "最近 " + stamp(w.Latest)
              : "等待到期"}
        </small>
        {legacy && <small>旧版参考 {legacy.Samples} 个</small>}
      </td>
      <td data-label="预测误差">
        <b>{percent(w.Error)}</b>
        <small>
          {w.BaselineError != null
            ? "原规则 " + percent(w.BaselineError)
            : w.MAE != null
              ? "平均差 " + w.MAE.toFixed(2)
              : "暂无对照"}
        </small>
        {improvement != null && Math.abs(improvement) >= 0.05 && (
          <small className={improvement > 0 ? "tg-improved" : "tg-miss"}>
            {improvement > 0 ? "降低 " : "升高 "}
            {Math.abs(improvement).toFixed(1)} 个百分点
          </small>
        )}
        {legacy && (
          <small>
            {legacy.Error != null
              ? "旧版 " + percent(legacy.Error)
              : "旧版平均差 " + (legacy.MAE?.toFixed(2) ?? "—")}
          </small>
        )}
      </td>
      <td data-label="学习系数">
        <b>{w.Factor == null ? "—" : w.Factor.toFixed(2) + "×"}</b>
        <small>
          {w.Factor == null ? "" : w.Learned ? "相对原规则" : "用量未调整"}
        </small>
      </td>
      <td data-label="核实净少充">
        <b>{w.Saved == null ? "—" : w.Saved.toFixed(2)}</b>
        <small>{w.Settled ? w.Settled + " 次已对账" : "暂无实充对照"}</small>
      </td>
      <td data-label="低估风险">
        <b className={w.OverBuffer ? "tg-miss" : ""}>
          {w.Samples ? percent((100 * w.Under) / w.Samples) : "—"}
        </b>
        <small>
          {w.Samples
            ? "超余量 " + w.OverBuffer + " / " + w.Samples
            : "暂无记录"}
        </small>
        {legacy && legacy.Samples > 0 && (
          <small>旧版 {percent((100 * legacy.Under) / legacy.Samples)}</small>
        )}
      </td>
    </tr>
  );
}

export function TelegramLearning({ initialHours }: { initialHours: number }) {
  const [hours, selectHours] = useState(initialHours);
  const [search, filter] = useState("");
  const [attempt, retry] = useState(0);
  const [result, setResult] = useState<LearningReport>();
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError("");
    controlRequest<LearningReport>(
      "/v1/notifications/learning?hours=" + hours,
      { signal: controller.signal },
    )
      .then((data) => {
        if (controller.signal.aborted) return;
        if (
          data?.Hours !== hours ||
          !Array.isArray(data.Rows) ||
          data.Rows.some(
            (w) =>
              !w?.ID ||
              typeof w.Name !== "string" ||
              !Number.isInteger(w.Samples) ||
              ![w.MAE, w.Factor, w.Error, w.BaselineError, w.Saved].every(
                (n) => n === null || Number.isFinite(n),
              ),
          )
        )
          throw new Error("学习数据不完整，请重新读取。");
        setResult(data);
      })
      .catch((e) => {
        if (!controller.signal.aborted)
          setError(e instanceof Error ? e.message : "暂时无法读取学习效果。");
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [hours, attempt]);
  const data = result?.Hours === hours ? result : undefined;
  const rows =
    data?.Rows.filter((w) =>
      w.Name.toLowerCase().includes(search.trim().toLowerCase()),
    ) ?? [];
  const learned = data?.Rows.filter((w) => w.Learned).length;
  return (
    <div className="tg-learning">
      <div className="tg-learning-tools">
        <select
          aria-label="预测时长"
          value={hours}
          onChange={(e) => selectHours(Number(e.target.value))}
        >
          {Array.from({ length: 24 }, (_, i) => (
            <option key={i + 1} value={i + 1}>
              {i + 1} 小时
            </option>
          ))}
        </select>
        <input
          type="search"
          aria-label="筛选学习钱包"
          placeholder="筛选钱包"
          value={search}
          onChange={(e) => filter(e.target.value)}
        />
        <button
          type="button"
          className="button small"
          disabled={loading}
          onClick={() => retry((n) => n + 1)}
        >
          刷新
        </button>
      </div>
      <div
        className="tg-learning-line"
        role={error && data ? "alert" : "status"}
      >
        {loading
          ? "正在读取学习记录…"
          : error
            ? data
              ? "刷新失败，保留上次结果。" + error
              : "读取失败，请重试"
            : data && (
                <>
                  {data.Enabled ? "" : "自动学习已暂停 · "}
                  {data.Stale
                    ? "路由待核实"
                    : "自适应 " + learned + " / " + data.Rows.length}{" "}
                  ·{" "}
                  {data.Sampled
                    ? "采样 " + stamp(data.Sampled)
                    : "等待首次采样"}
                </>
              )}
      </div>
      <div className="tg-learning-body" aria-busy={loading}>
        {error && !data ? (
          <p role="alert">{error}</p>
        ) : (
          data && (
            <>
              {!rows.length ? (
                <p>
                  {data.Rows.length
                    ? "没有匹配的钱包"
                    : "请先选择监控钱包并保存通知设置。"}
                </p>
              ) : (
                <table aria-label="各钱包学习效果">
                  <thead>
                    <tr>
                      {[
                        "监控钱包",
                        "有效样本",
                        "预测误差",
                        "学习系数",
                        "核实净少充",
                        "低估风险",
                      ].map((name) => (
                        <th key={name} scope="col">
                          {name}
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((w) => (
                      <MetricRow key={w.ID} w={w} stale={data.Stale} />
                    ))}
                  </tbody>
                </table>
              )}
            </>
          )
        )}
      </div>
      <details className="tg-learning-help">
        <summary>如何判断是否有进步？</summary>
        <p>
          对比同一批到期窗口的预测误差，越低越好。同时关注超余量次数，避免靠低估消耗减少充值。
        </p>
        <p>
          按已保存的设置统计近 56 天至多 160
          个互不重叠的有效窗口，包含后台试算。1、3、6、8、12、24
          小时会自动积累，其他时长需主动试算。耗尽、断采、跨路由切换或无法对账的窗口不计入，低估比例可能偏低。
        </p>
        <p>
          「旧版参考」单列升级前通过对账、但无法核对钱包路由的历史窗口。只显示样本数、误差和低估比例，不计入当前学习或节省。
        </p>
        <p>
          旧路由样本按 ¼ 折算。至少折合 8
          个样本，且新算法表现优于原规则时才可能启用。学习系数为当前预测消耗除以原规则预测，不含备用和余量。1.00×
          表示用量不变。
        </p>
        <p>
          预测误差为绝对误差之和除以实际总消耗（WAPE），平均差以钱包额度表示。低估风险为实际消耗超过预测的次数占比，下方为连余量也不足的次数。两项统计按窗口原数计算。
        </p>
        <p>
          核实净少充为近 56
          天该时长的原规则建议减去实际到账额度，负数表示多充。仅计按建议实充、到期对平且保留底额和备用的独立计划，排除预算受限和后台试算。不同预测时长不能相加。没有可核实记录时显示「—」。
        </p>
      </details>
    </div>
  );
}
