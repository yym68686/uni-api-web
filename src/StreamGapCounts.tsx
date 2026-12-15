import { count, ms, rate } from "./format";
import type { Channel, StreamGapStats } from "./types";

export function StreamGapCounts({ channels }: { channels: Channel[] }) {
  const samples = channels.flatMap(({ stats }) =>
    stats.stream_gaps?.samples ? [stats.stream_gaps] : [],
  );
  const sum = (key: keyof StreamGapStats) =>
    samples.reduce((total, s) => total + s[key], 0);
  const total = sum("samples");
  const frequency = (n: number) =>
    count(n) +
    " 次 (" +
    (n > 0 && n / total < 0.001 ? "<0.1%" : rate(n / total)) +
    ")";
  const peak = (key: "max_transport_ms" | "max_output_ms") =>
    ms(samples.reduce((max, s) => Math.max(max, s[key]), 0));
  return (
    <div className="stream-gaps">
      <h4>
        流式响应质量
        <span className="muted">
          {total ? count(total) + " 次采样" : "暂无样本"}
        </span>
      </h4>
      {total > 0 && (
        <>
          <table aria-label="上游静默次数及占比">
            <thead>
              <tr>
                <th scope="col">持续时间</th>
                <th scope="col">传输静默</th>
                <th scope="col">有效输出静默</th>
              </tr>
            </thead>
            <tbody>
              {([30, 60, 120] as const).map((seconds) => (
                <tr key={seconds}>
                  <th scope="row">≥{seconds} 秒</th>
                  <td>{frequency(sum(`transport_${seconds}`))}</td>
                  <td>{frequency(sum(`output_${seconds}`))}</td>
                </tr>
              ))}
              <tr>
                <th scope="row">其中成功</th>
                <td>{count(sum("transport_120_success"))} 次</td>
                <td>{count(sum("output_120_success"))} 次</td>
              </tr>
              <tr>
                <th scope="row">最长</th>
                <td>{peak("max_transport_ms")}</td>
                <td>{peak("max_output_ms")}</td>
              </tr>
            </tbody>
          </table>
          <p className="muted">
            从上游首块起，每次尝试每档计一次。心跳只重置传输计时。“其中成功”仅统计
            ≥120 秒的尝试。
          </p>
        </>
      )}
    </div>
  );
}
