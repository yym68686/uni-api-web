import * as Dialog from "@radix-ui/react-dialog";
import { X } from "./icons";
import { Tip } from "./ui";
import { count, rate } from "./format";
import { StreamGapCounts } from "./StreamGapCounts";
import { passiveSummary } from "./passive";
import type { Channel } from "./types";
import "./channelDetail.css";

const ratio = (n: number, total: number) =>
  total
    ? count(n) +
      " / " +
      count(total) +
      " · " +
      (n && n / total < 0.001 ? "<0.1%" : rate(n / total))
    : "无有效样本";

export function PassiveDetails({
  channels,
  compact = false,
}: {
  channels: Channel[];
  compact?: boolean;
}) {
  const {
    p,
    verified,
    abnormal,
    meanRatio,
    gaps,
    stalls,
    rejected,
    accessChecked,
  } = passiveSummary(channels);
  const accessOther = p.samples - accessChecked - p.empty - p.access_missing;
  const topOther = p.samples - p.top_098 - p.top_one - p.top_missing;
  return (
    <section
      className="failure-counts passive-details"
      aria-label="被动检测明细"
    >
      <h4>
        疑似降智 <span>{ratio(p.suspect, p.checked)}</span>
      </h4>
      <p className="muted">
        按上游尝试去重，两项回执任一命中计一次。仅作提示。
      </p>
      <dl>
        {!!p.suspect && (
          <div>
            <dt>其中成功 / 原规则拦截</dt>
            <dd>
              {count(p.successful)} / {count(p.blocked)}
            </dd>
          </div>
        )}
        <div>
          <dt>OpenAI Token 异常</dt>
          <dd>
            {ratio(abnormal, verified)}
            {meanRatio != null && (
              <span title="异常样本的平均放大倍数">
                {" "}
                · {meanRatio.toFixed(2)}×
              </span>
            )}
          </dd>
        </div>
        <div>
          <dt>输出静默 ≥120 秒</dt>
          <dd>{ratio(stalls, gaps)}</dd>
        </div>
        <div>
          <dt>access_programs 为 null</dt>
          <dd>{ratio(p.explicit_null, accessChecked)}</dd>
        </div>
        <div>
          <dt>非指定 top_p 0.98</dt>
          <dd>{ratio(p.unexpected_098, p.top_checked)}</dd>
        </div>
      </dl>
      {!compact && (
        <>
          <h4>
            Responses 流式回执 <span>{count(p.samples)} 次</span>
          </h4>
          {!!p.samples && (
            <dl>
              <div>
                <dt>standard / null / 空对象</dt>
                <dd>
                  {count(p.standard)} / {count(p.explicit_null)} /{" "}
                  {count(p.empty)}
                </dd>
              </div>
              <div>
                <dt>access_programs 缺失 / 其他</dt>
                <dd>
                  {count(p.access_missing)} / {count(accessOther)}
                </dd>
              </div>
              <div>
                <dt>top_p 为 1 / 0.98</dt>
                <dd>
                  {count(p.top_one)} / {count(p.top_098)}
                </dd>
              </div>
              <div>
                <dt>top_p 缺失 / 其他</dt>
                <dd>
                  {count(p.top_missing)} / {count(topOther)}
                </dd>
              </div>
              <div>
                <dt>0.98 客户端指定 / 仅网关指定</dt>
                <dd>
                  {count(p.requested_098)} / {count(p.wire_098)}
                </dd>
              </div>
            </dl>
          )}
          <p className="muted">
            仅显式 null 或 GPT-6.3-Astra 非指定的 0.98
            计入疑似。至少一项可判读才计入分母。Token 和静默单独统计。
          </p>
          {!!rejected && (
            <p>
              原 access_programs 规则共拦截 {count(rejected)}{" "}
              次，含空对象等情况。
            </p>
          )}
          <StreamGapCounts channels={channels} />
        </>
      )}
    </section>
  );
}

export function PassiveDetection({
  channels,
  header = false,
  empty,
}: {
  channels: Channel[];
  header?: boolean;
  empty?: string;
}) {
  const { label, issues, measured } = passiveSummary(channels);
  const title = header ? "被动检测" : empty || label;
  return (
    <Dialog.Root>
      <Tip
        keyboard={false}
        text={<PassiveDetails channels={channels} compact />}
      >
        <Dialog.Trigger asChild>
          <button
            type="button"
            className="passive-trigger"
            data-tone={
              header
                ? "header"
                : empty
                  ? "muted"
                  : issues
                    ? "warning"
                    : measured === 4
                      ? "healthy"
                      : "muted"
            }
            aria-label={header ? "被动检测汇总" : "被动检测 · " + title}
            onClick={(e) => e.stopPropagation()}
          >
            {title}
          </button>
        </Dialog.Trigger>
      </Tip>
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay" />
        <Dialog.Content
          className="guide-dialog passive-dialog"
          onClick={(e) => e.stopPropagation()}
        >
          <header>
            <Dialog.Title>被动检测</Dialog.Title>
            <Dialog.Close className="icon-button" aria-label="关闭被动检测">
              <X size={17} />
            </Dialog.Close>
          </header>
          <Dialog.Description>
            {header
              ? "当前筛选范围 · " + count(channels.length) + " 个渠道"
              : [channels[0]?.provider, channels[0]?.model]
                  .filter(Boolean)
                  .join(" · ")}
          </Dialog.Description>
          <PassiveDetails channels={channels} />
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
