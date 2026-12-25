import { useState, useEffect, useRef } from "react";
import * as Dialog from "@radix-ui/react-dialog";
import { controlRequest } from "./api";
import { CompactDialogHeader } from "./CompactDialog";
import { TelegramLearning } from "./TelegramLearning";
import "./telegram.css";

type Override = {
  Threshold?: number | null;
  Floor?: number;
  Yuan?: number;
  Step?: number;
  Cap?: number;
  Hourly?: number;
  Group?: string;
};
type Rules = {
  Quantile?: number;
  Review?: boolean;
  Enabled: boolean;
  Low: boolean;
  Outages: boolean;
  First: boolean;
  Daily: boolean;
  Backup: boolean;
  Quiet: boolean;
  Threshold: number;
  Warning: number;
  Critical: number;
  Margin: number;
  Budget: number;
  Percent: number;
  Hours: number;
  Cooldown: number;
  Count: number;
  Zone: string;
  At: string;
  Source: string;
  Key: string;
  Endpoint: string;
  Stream: string;
  Models: string[];
  Wallets: Record<string, Override>;
};
type Wallet = {
  ID: string;
  Name: string;
  Balance: number | null;
  Checked: number;
  Fresh: boolean;
};
type Settings = {
  rev: number;
  rules: Rules;
  bot: string;
  poll: boolean;
  recipient: string;
  pending: string;
  candidate: string;
  ref: string;
  last: number;
  delivery: string;
  pollError: string;
  sources: Record<string, string>;
  wallets: Wallet[];
};
type Review = {
  Started: number;
  Ends: number;
  Verified: number;
  Depleted: number;
  Within: number;
  Forecast: number;
  Actual: number;
  AbsError: number;
  Rows: {
    ID: string;
    Name: string;
    ExpectedEnd?: number | null;
    Unexplained?: number;
    StartBalance: number | null;
    EndBalance: number | null;
    EndChecked: number;
    Forecast: number;
    Actual: number | null;
    Credits: number;
    Recommended: number;
    Reason: string;
    Valid: boolean;
  }[];
};
type Plan = {
  Quantile?: number;
  WeekError?: number | null;
  WeekSamples?: number;
  Learned: number;
  Calibrated: number;
  Constrained: boolean;
  Needs: number;
  Buffer: number;
  BackupCost: number;
  Required: number;
  Suggestions?: string[];
  Hours: number;
  Created: number;
  Revision: string;
  Normal: number;
  Total: number;
  Partial: boolean;
  Risks: string[];
  Transfers?: string[];
  Rows: (Wallet & {
    Planned?: number;
    SitePrice?: number;
    Model?: {
      Count: number;
      Calibrated: boolean;
      Learned: boolean;
      Expected: number;
      Upper: number;
    };
    DepletedAt: number;
    EndBalance?: number | null;
    Rate: number;
    Target: number;
    Reserve: number;
    Normal: number;
    Topup: number;
    Yuan: number | null;
    Until: string;
    History: string;
  })[];
};
const prefix = "/v1/notifications/";
const read = () => controlRequest<Settings>(prefix + "telegram");
const failure = (e: unknown) =>
  e instanceof Error ? e.message : "请求结果未知，请刷新核对。";
const date = (t: number) =>
  t
    ? new Date(t * 1000).toLocaleString("zh-CN", { hour12: false })
    : "暂无记录";
const format = (v: number | null) => (v == null ? "—" : v.toFixed(2));
function NoticeDialog({
  wide = false,
  title,
  close,
  children,
}: {
  title: string;
  wide?: boolean;
  close: () => void;
  children: React.ReactNode;
}) {
  return (
    <Dialog.Root
      open
      onOpenChange={(v) => {
        if (!v) close();
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay" />
        <Dialog.Content
          aria-describedby={undefined}
          className={
            "guide-dialog compact-dialog tg-dialog" +
            (wide ? " tg-learning-dialog" : "")
          }
        >
          <CompactDialogHeader>{title}</CompactDialogHeader>
          <div className="compact-dialog-scroll tg-panel">{children}</div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
function ReviewDialog({ close }: { close: () => void }) {
  const [review, setReview] = useState<Review | null>();
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    controlRequest<{ review: Review | null }>(prefix + "review", {
      signal: controller.signal,
    })
      .then(({ review }) => {
        if (!controller.signal.aborted) setReview(review ?? null);
      })
      .catch((e) => {
        if (!controller.signal.aborted) setError(failure(e));
      });
    return () => controller.abort();
  }, []);
  return (
    <NoticeDialog title="最近到期复盘" close={close}>
      <div className="tg-review">
        {error ? (
          <p role="alert">{error}</p>
        ) : review === undefined ? (
          <p role="status">读取复盘中…</p>
        ) : review === null ? (
          <p>暂无当前设置的到期复盘。到期后通常需 15–60 分钟核对账单。</p>
        ) : (
          <>
            <h3>
              {date(review.Started)} 至 {date(review.Ends)}
            </h3>
            <p>
              有效样本 {review.Verified}/{review.Rows.length} · 曾耗尽{" "}
              {review.Depleted} · 余量覆盖 {review.Within}/{review.Verified}
            </p>
            {review.Verified > 0 && (
              <p>
                预测消耗 {format(review.Forecast)} · 实际{" "}
                {format(review.Actual)}
                {review.Actual > 0 &&
                  " · 绝对误差合计占实际 " +
                    ((100 * review.AbsError) / review.Actual).toFixed(1) +
                    "%"}
              </p>
            )}
            <small>
              按钱包额度计算。仅统计核实的样本，站外充值和其他变动可能无法识别。
            </small>
            {review.Rows.map((w) => (
              <section className="tg-block" key={w.ID}>
                <strong>
                  {w.Name} · {w.Valid ? "参与学习" : w.Reason}
                </strong>
                <p>
                  预测消耗 {format(w.Forecast)} · 实际 {format(w.Actual)}
                  <br />
                  建议补 {format(w.Recommended)} · 确认到账 {format(w.Credits)}
                  <br />
                  期初 {format(w.StartBalance)} · 期末 {format(w.EndBalance)}
                  {w.ExpectedEnd != null && (
                    <>
                      <br />
                      按确认到账预计期末 {format(w.ExpectedEnd)}
                    </>
                  )}
                  {!!w.Unexplained && (
                    <> · 未核对变动 {format(w.Unexplained)}</>
                  )}
                </p>
                <small>期末余额采样 {date(w.EndChecked)}</small>
              </section>
            ))}
          </>
        )}
      </div>
    </NoticeDialog>
  );
}

export function SleepCheck({
  disabled = false,
  openWallet,
}: {
  disabled?: boolean;
  openWallet?: (id: string) => void;
}) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button
        type="button"
        className="button small ghost"
        disabled={disabled}
        onClick={() => setOpen(true)}
      >
        睡前试算
      </button>
      {open && (
        <SleepContent close={() => setOpen(false)} openWallet={openWallet} />
      )}
    </>
  );
}
function SleepContent({
  close,
  openWallet,
}: {
  close: () => void;
  openWallet?: (id: string) => void;
}) {
  const [settings, setSettings] = useState<Settings>();
  const [hours, setHours] = useState("8"),
    [busy, setBusy] = useState(false),
    [error, setError] = useState(""),
    [plan, setPlan] = useState<Plan>();
  const abort = useRef(new AbortController());
  const selected =
    settings?.wallets.filter((wallet) =>
      Object.hasOwn(settings.rules.Wallets, wallet.ID),
    ).length ?? 0;
  useEffect(() => {
    const controller = new AbortController();
    abort.current = controller;
    read()
      .then((s) => {
        if (!controller.signal.aborted) {
          setSettings(s);
          setHours(String(s.rules.Hours));
        }
      })
      .catch((e) => setError(failure(e)));
    return () => controller.abort();
  }, []);
  async function run() {
    if (!settings || !selected || busy) return;
    const signal = abort.current.signal;
    setBusy(true);
    setError("");
    setPlan(undefined);
    try {
      const { id } = await controlRequest<{ id: string }>(
        prefix + "sleep-plans",
        {
          method: "POST",
          body: JSON.stringify({ rev: settings.rev, hours: Number(hours) }),
          signal,
        },
      );
      for (let i = 0; i < 70 && !signal.aborted; i++) {
        await new Promise((resolve) => setTimeout(resolve, 1800));
        const { result } = await controlRequest<{ result: Plan | null }>(
          prefix + "sleep-plans/" + id,
          { signal },
        );
        if (result) {
          setPlan(result);
          return;
        }
      }
      setError("试算尚未完成，请稍后核对。没有发起付款。");
    } catch (e) {
      setError(failure(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <NoticeDialog title="睡前试算" close={close}>
      <div className="tg-estimate">
        <form
          className="tg-actions"
          onSubmit={(e) => {
            e.preventDefault();
            e.stopPropagation();
            void run();
          }}
        >
          <label>
            保障时长（小时）
            <input
              type="number"
              value={hours}
              min="1"
              max="24"
              required
              onChange={(e) => setHours(e.target.value)}
            />
          </label>
          <button className="button small" disabled={!selected || busy}>
            开始试算
          </button>
        </form>
        <small>
          采用已保存的订阅和备用设置，按钱包原生额度计算。不会下单或调整路由。
        </small>
        <div className="tg-estimate-results">
          {error ? (
            <p role="alert">{error}</p>
          ) : busy || !settings ? (
            <p role="status">正在核对余额、账单和路由…</p>
          ) : !plan ? (
            <p>
              {selected
                ? "已选择 " + selected + " 个钱包"
                : "请先在「设置 → Telegram 通知」选择钱包并保存。"}
            </p>
          ) : (
            <div aria-live="polite">
              <h3>
                {plan.Partial && !plan.Total
                  ? "补款金额待核实"
                  : (plan.Partial ? "可估算部分" : "预计补款") +
                    " ¥" +
                    format(plan.Total)}
              </h3>
              <p>
                正常路由{" "}
                {plan.Partial && !plan.Normal
                  ? "待核实"
                  : "¥" + format(plan.Normal)}{" "}
                · {plan.Hours} 小时 · {date(plan.Created)}
              </p>
              {plan.Quantile && (
                <>
                  <p>
                    基础 ¥{format(plan.Needs)} · 余量及留存 ¥
                    {format(plan.Buffer)} · 备用 ¥{format(plan.BackupCost)}
                  </p>
                  <p>
                    目标 P{plan.Quantile} · 自适应预测 {plan.Learned}/
                    {plan.Rows.length} · 动态余量 {plan.Calibrated}/
                    {plan.Rows.length}
                  </p>
                  {plan.WeekError != null && (
                    <p>
                      近 7 天同长度窗口 · 加权绝对误差{" "}
                      {plan.WeekError.toFixed(1)}%（{plan.WeekSamples}{" "}
                      个钱包样本）
                    </p>
                  )}
                  {plan.Constrained && (
                    <strong>
                      预算或单站限额不足，仍有缺口。可计价需求 ¥
                      {format(plan.Required)}
                    </strong>
                  )}
                </>
              )}
              <small>
                备用按近期实际扣费和候选分组倍率估算。请核实并发容量、重试策略及到账价格。
                {plan.Revision && <> 路由版本 {plan.Revision}</>}
              </small>
              {plan.Transfers?.map((v) => (
                <p key={v}>{v}</p>
              ))}
              {plan.Risks.length > 0 && (
                <ul>
                  {plan.Risks.map((v) => (
                    <li key={v}>{v}</li>
                  ))}
                </ul>
              )}
              {!!plan.Suggestions?.length && (
                <>
                  <h3>可选路由调整（未生效，节省额不可相加）</h3>
                  {plan.Suggestions.map((v, i) => (
                    <p key={i}>{v}</p>
                  ))}
                </>
              )}
              {[...plan.Rows]
                .sort(
                  (a, b) =>
                    (a.DepletedAt || Infinity) - (b.DepletedAt || Infinity),
                )
                .map((w) => (
                  <section className="tg-block" key={w.ID}>
                    <strong>
                      {w.Name} ·{" "}
                      {w.Balance == null
                        ? "余额待核实"
                        : !w.Rate && !w.Topup
                          ? "消耗待核实"
                          : "建议补 " +
                            format(w.Planned ?? w.Topup) +
                            " 额度"}{" "}
                      {w.Yuan != null && (w.Rate > 0 || w.Topup > 0)
                        ? " · 约 ¥" + format(w.Yuan)
                        : ""}
                    </strong>
                    <p>
                      {!!w.DepletedAt && (
                        <>
                          <b>
                            {(w.Balance ?? 0) <= 0
                              ? "余额已耗尽"
                              : "预计耗尽 " + date(w.DepletedAt)}
                          </b>
                          <br />
                        </>
                      )}
                      {w.EndBalance != null && (
                        <>
                          预计期末 {format(w.EndBalance)}（未充值）
                          <br />
                        </>
                      )}
                      余额 {format(w.Balance)} · 正常目标 {format(w.Target)} ·
                      备用 {format(w.Reserve)}
                    </p>
                    <small>
                      {w.History} ·{" "}
                      {w.Rate ? format(w.Rate) + " / 小时" : "消耗待核实"} ·{" "}
                      {w.Until}
                      <br />
                      {!!w.SitePrice && (
                        <>
                          按站点系数 ¥{w.SitePrice}/额度估算，请核对实付价。
                          <br />
                        </>
                      )}
                      {w.Model && (
                        <>
                          {w.Model.Calibrated ? "动态" : "固定"}余量 ·{" "}
                          {w.Model.Count} 个独立样本
                          <br />
                        </>
                      )}
                      余额时间 {date(w.Checked)}
                    </small>
                    {openWallet && (
                      <div>
                        <button
                          className="button small ghost"
                          onClick={() => {
                            close();
                            openWallet(w.ID);
                          }}
                        >
                          查看钱包
                        </button>
                      </div>
                    )}
                  </section>
                ))}
            </div>
          )}
        </div>
      </div>
    </NoticeDialog>
  );
}
function Amount({
  label,
  value,
  change,
  optional = false,
  min = 0,
  max,
  step = "any",
}: {
  label: string;
  value?: number | null;
  change: (v: number | undefined) => void;
  optional?: boolean;
  min?: number;
  max?: number;
  step?: string;
}) {
  return (
    <label>
      {label}
      <input
        type="number"
        min={min}
        max={max}
        step={step}
        required={!optional}
        placeholder={optional ? "默认" : ""}
        value={value ?? ""}
        onChange={(e) =>
          change(e.target.value === "" ? undefined : e.target.valueAsNumber)
        }
      />
    </label>
  );
}
export function TelegramSettings() {
  const [s, set] = useState<Settings>(),
    [draft, edit] = useState<Rules>(),
    [models, modelText] = useState("");
  const [keys, setKeys] = useState<{ key_id: string; prefix: string }[]>([]);
  const [busy, setBusy] = useState(false),
    [error, setError] = useState(""),
    [toast, notify] = useState(""),
    [link, setLink] = useState("");
  const [modal, show] = useState(""),
    [chat, setChat] = useState(""),
    [token, setToken] = useState(""),
    [search, filter] = useState("");
  const [incidents, setIncidents] = useState<string[]>([]);
  const [dirty, mark] = useState(false);
  // Keep unsaved overrides when a wallet is deselected and selected again.
  const walletDrafts = useRef(new Map<string, Override>());
  function load(v: Settings) {
    walletDrafts.current.clear();
    set(v);
    edit(v.rules);
    modelText((v.rules.Models || []).join(", "));
    mark(false);
  }
  useEffect(() => {
    let active = true;
    read()
      .then((v) => {
        if (active) load(v);
      })
      .catch((e) => setError(failure(e)));
    return () => {
      active = false;
    };
  }, []);
  useEffect(() => {
    if (!toast) return;
    const id = setTimeout(() => notify(""), 2600);
    return () => clearTimeout(id);
  }, [toast]);
  useEffect(() => {
    if (!draft?.Source) return;
    const a = new AbortController();
    setKeys([]);
    controlRequest<{ keys: { key_id: string; prefix: string }[] }>(
      prefix + "keys?source=" + encodeURIComponent(draft.Source),
      { signal: a.signal },
    )
      .then((v) => setKeys(v.keys || []))
      .catch(() => {});
    return () => a.abort();
  }, [draft?.Source]);
  useEffect(() => {
    if (!s?.pending || s.candidate || busy) return;
    let active = true;
    const timer = setInterval(() => {
      read()
        .then((v) => {
          if (active && v.rev === s.rev) {
            set(v);
            if (!v.pending) {
              setLink("");
              setError("绑定已过期，请重新验证。");
            }
          }
        })
        .catch(() => {});
    }, 3500);
    return () => {
      active = false;
      clearInterval(timer);
    };
  }, [s?.pending, s?.candidate, s?.rev, busy]);
  async function act(action: string) {
    if (busy) return;
    setBusy(true);
    try {
      if (action === "reload") {
        load(await read());
        notify("已重新读取");
        return;
      }
      if (action === "status") {
        setIncidents(await controlRequest<string[]>(prefix + "incidents"));
        show("status");
        return;
      }
      const save = action === "save";
      const body = save
        ? {
            rules: {
              ...draft,
              Models: Array.from(
                new Set(models.split(/[,，\s]+/).filter(Boolean)),
              ),
            },
          }
        : action === "bind"
          ? { token: token.trim(), chat: chat.trim() }
          : { ref: s?.ref };
      const result = await controlRequest<{ link?: string }>(
        prefix + (save ? "rules" : "telegram/" + action),
        {
          method: save ? "PUT" : "POST",
          redirect: "error",
          body: JSON.stringify({ ...body, rev: s?.rev }),
        },
      );
      if (action === "bind") {
        setToken("");
        setChat("");
        setLink(result.link || "");
        show("");
      }
      if (["unlink", "cancel", "confirm"].includes(action)) {
        setLink("");
        show("");
      }
      const v = await read();
      if (save || action === "unlink") load(v);
      else set(v);
      notify(
        save
          ? "通知设置已保存"
          : action === "test"
            ? "测试消息已送达"
            : action === "bind"
              ? "已验证机器人"
              : "绑定状态已更新",
      );
    } catch (e) {
      setError(failure(e));
    } finally {
      setBusy(false);
    }
  }
  const errorDialog = error && (
    <NoticeDialog title="操作未确认" close={() => setError("")}>
      <div role="alert">{error}</div>
      <small>如已提交，请核对当前状态后再试。</small>
      <button
        className="button small"
        onClick={() => {
          setError("");
          void act("reload");
        }}
      >
        重新读取已保存设置
      </button>
    </NoticeDialog>
  );
  if (!s || !draft)
    return (
      <div className="tg-panel">
        {errorDialog}
        <button
          className="button small"
          disabled={busy}
          onClick={() => void act("reload")}
        >
          重新读取通知设置
        </button>
      </div>
    );
  const r = draft;
  const change = (delta: Partial<Rules>) => {
    edit({ ...r, ...delta });
    mark(true);
  };
  const query = search.trim().toLowerCase();
  const visible = s.wallets.filter((w) => w.Name.toLowerCase().includes(query));
  const selected = s.wallets.filter((w) => !!r.Wallets[w.ID]).length;
  const canClear = query
    ? visible.some((w) => !!r.Wallets[w.ID])
    : Object.keys(r.Wallets).length > 0;
  const selectWallets = (ids: string[], checked: boolean) => {
    const wallets = { ...r.Wallets };
    for (const id of ids) {
      if (checked) {
        wallets[id] ??= walletDrafts.current.get(id) ?? {};
      } else if (wallets[id]) {
        walletDrafts.current.set(id, wallets[id]);
        delete wallets[id];
      }
    }
    change({ Wallets: wallets });
  };
  const update = (id: string, rule: Override) =>
    change({ Wallets: { ...r.Wallets, [id]: rule } });
  const toggle = (k: keyof Rules, label: string) => (
    <label className="tg-check">
      <input
        type="checkbox"
        checked={!!r[k]}
        onChange={(e) => change({ [k]: e.target.checked })}
      />
      {label}
    </label>
  );
  const amount = (
    k: keyof Rules,
    label: string,
    min = 0,
    max?: number,
    step?: string,
  ) => (
    <Amount
      label={label}
      value={r[k] as number}
      min={min}
      max={max}
      step={step}
      change={(v) => change({ [k]: v })}
    />
  );
  const close = () => show("");
  return (
    <div className="tg-panel">
      <div className="tg-actions">
        <h3>Telegram 通知</h3>
        <span>
          {s.bot
            ? "@" +
              s.bot +
              " · " +
              s.recipient +
              (s.poll ? " · 私聊指令" : " · 仅推送")
            : "尚未绑定"}
        </span>
        <span role="status" className="tg-busy">
          {busy ? "处理中…" : ""}
        </span>
      </div>
      <small>
        上次送达 {date(s.last)}　{s.delivery} {s.pollError}
      </small>
      <div className="tg-actions">
        <button
          className="button small"
          disabled={busy}
          onClick={() => show("bind")}
        >
          {s.bot ? "更换机器人" : "绑定机器人"}
        </button>
        <button
          className="button small ghost"
          disabled={busy || !s.bot}
          onClick={() => void act("test")}
        >
          发送测试
        </button>
        <button
          className="button small ghost"
          disabled={busy}
          onClick={() => void act("status")}
        >
          当前告警
        </button>
        <button
          className="button small ghost"
          disabled={busy || !s.bot}
          onClick={() => show("unlink")}
        >
          解绑
        </button>
      </div>
      {modal === "bind" && (
        <NoticeDialog
          title="绑定 Telegram"
          close={() => {
            setToken("");
            setChat("");
            close();
          }}
        >
          <form
            className="tg-fields"
            onSubmit={(e) => {
              e.preventDefault();
              void act("bind");
            }}
          >
            <label>
              Bot Token
              <input
                type="password"
                autoComplete="new-password"
                value={token}
                required
                onChange={(e) => setToken(e.target.value)}
              />
            </label>
            <label>
              Chat ID（可选，仅推送）
              <input
                autoComplete="off"
                placeholder="留空绑定专用 Bot"
                value={chat}
                onChange={(e) => setChat(e.target.value)}
              />
            </label>
            <small>
              专用 Bot 可接收 /sleep 8、/review、/balance、/risk、/cost 和
              /status。已有其他程序使用时请填 Chat
              ID。原绑定保留到新接收人确认。
            </small>
            <button className="button small" disabled={busy}>
              验证机器人
            </button>
          </form>
        </NoticeDialog>
      )}
      {s.pending && modal !== "bind" && (
        <NoticeDialog
          title={"连接 @" + s.pending}
          close={() => void act("cancel")}
        >
          {s.candidate ? (
            <>
              <p>接收人 {s.candidate}，请确认是你授权的聊天。</p>
              <button
                disabled={busy}
                className="button small"
                onClick={() => void act("confirm")}
              >
                确认并发送绑定测试
              </button>
            </>
          ) : (
            <>
              {link && (
                <a
                  className="button small"
                  target="_blank"
                  href={link}
                  rel="noreferrer"
                >
                  打开 Telegram 并点击开始
                </a>
              )}
              <p>
                等待私聊确认，链接 5 分钟有效。
                {!link && "如已离开原页面，请取消后重新绑定。"}
              </p>
            </>
          )}
          <button
            className="button small ghost"
            disabled={busy}
            onClick={() => void act("cancel")}
          >
            取消绑定请求
          </button>
        </NoticeDialog>
      )}
      {modal === "unlink" && (
        <NoticeDialog title="解绑并停用通知？" close={close}>
          <button
            className="button small danger"
            disabled={busy}
            onClick={() => void act("unlink")}
          >
            确认解绑
          </button>
        </NoticeDialog>
      )}
      {modal === "status" && (
        <NoticeDialog title="当前告警" close={close}>
          {incidents.length
            ? incidents.map((v, i) => <p key={i}>{v}</p>)
            : "暂无已触发告警"}
        </NoticeDialog>
      )}
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void act("save");
        }}
      >
        <fieldset disabled={busy} className="tg-block">
          <div className="tg-actions">
            {toggle("Enabled", "启用自动通知")}
            {toggle("Low", "余额预警")}
            {toggle("Outages", "最终 503")}
            {toggle("First", "首个 503 即报")}
          </div>
          <small>
            专用 Bot 绑定后即可私聊。选好监控钱包并保存后，发送 /balance
            查询余额。 仅推送模式不接收指令。
          </small>
          <small>
            余额预警仅提醒近 60
            分钟有实际扣费、余额不高于预警线，且预计在预警时长内耗尽的钱包。进入紧急时长后升级提醒。余额或消耗待核实时可用
            /balance 查看。
          </small>
          <div className="tg-grid">
            {amount("Threshold", "余额预警线")}
            {amount("Warning", "预警剩余小时")}
            {amount("Critical", "紧急剩余小时")}
            {amount("Cooldown", "重复间隔（分钟）", 1, 1440, "1")}
            {amount("Count", "2 分钟内 503 次数", 1, 1000, "1")}
            {amount("Percent", "503 占比（%）", 0.01, 100)}
            <label>
              来源
              <select
                value={r.Source}
                onChange={(e) => change({ Source: e.target.value, Key: "" })}
              >
                {Object.entries(s.sources).map(([k, v]) => (
                  <option key={k} value={k}>
                    {v}
                  </option>
                ))}
              </select>
            </label>
            <label>
              业务 Key
              <select
                value={r.Key}
                onChange={(e) => change({ Key: e.target.value })}
              >
                <option value="">全部 Key</option>
                {r.Key && !keys.some((k) => k.key_id === r.Key) && (
                  <option value={r.Key}>已选 Key · 待核对</option>
                )}
                {keys.map((k) => (
                  <option key={k.key_id} value={k.key_id}>
                    {k.prefix} · {k.key_id.slice(-6)}
                  </option>
                ))}
              </select>
            </label>
            <label>
              端点
              <select
                value={r.Endpoint}
                onChange={(e) => change({ Endpoint: e.target.value })}
              >
                {[
                  "all",
                  "/v1/responses",
                  "/v1/chat/completions",
                  "/v1/messages",
                  "/v1/images/generations",
                  "/v1/embeddings",
                ].map((v) => (
                  <option key={v} value={v}>
                    {v === "all" ? "全部端点" : v}
                  </option>
                ))}
              </select>
            </label>
            <label>
              请求方式
              <select
                value={r.Stream}
                onChange={(e) => change({ Stream: e.target.value })}
              >
                <option value="all">全部</option>
                <option value="true">流式</option>
                <option value="false">非流式</option>
              </select>
            </label>
            <label>
              关键模型
              <input
                placeholder="全部，多个用逗号分隔"
                value={models}
                onChange={(e) => {
                  modelText(e.target.value);
                  mark(true);
                }}
              />
            </label>
          </div>
          <small>
            连续达到次数，或次数与占比都达到时报警。建议选择独立业务
            Key，避免混入诊断流量。范围用于 503
            和备用分析，钱包消耗仍按整个账号计算。
          </small>
        </fieldset>
        <fieldset className="tg-block" disabled={busy}>
          <h3>睡前计划</h3>
          <div className="tg-actions">
            {toggle("Backup", "模拟单站离线")}
            {toggle("Daily", "每日发送报告")}
            {toggle("Review", "到期推送复盘")}
            {toggle("Quiet", "睡眠期间普通消息静音")}
          </div>
          <div className="tg-grid">
            {amount("Hours", "保障时长（小时）", 1, 24, "1")}
            <label>
              保障目标
              <select
                value={r.Quantile || 95}
                onChange={(e) => change({ Quantile: Number(e.target.value) })}
              >
                <option value="90">节省 · P90</option>
                <option value="95">均衡 · P95</option>
                <option value="99">稳健 · P99</option>
              </select>
            </label>
            {amount("Margin", "用量余量（%）", 0, 200)}
            {amount("Budget", "预算上限（¥，0 不限）")}
            <label>
              报告及睡眠开始时间
              <input
                value={r.At}
                type="time"
                required
                onChange={(e) => change({ At: e.target.value })}
              />
            </label>
            <label>
              时区
              <input
                value={r.Zone}
                required
                onChange={(e) => change({ Zone: e.target.value })}
              />
            </label>
          </div>
          <small>
            启用自动通知后每小时试算并学习，样本不足时使用固定余量。保障目标代表消耗分位数，不保证可用率。到期推送只用于
            Bot 发出的计划，网页试算可在此查看复盘。
          </small>
          <div className="tg-actions">
            <button
              type="button"
              className="button small ghost"
              onClick={() => show("review")}
            >
              最近到期复盘
            </button>
            <button
              type="button"
              className="button small ghost"
              onClick={() => show("learning")}
            >
              学习效果
            </button>
          </div>
        </fieldset>
        <fieldset className="tg-block" disabled={busy}>
          <div className="tg-actions">
            <h3 className="tg-wallet-count" aria-live="polite">
              监控钱包 · {selected} / {s.wallets.length}
            </h3>
            <input
              type="search"
              aria-label="搜索钱包"
              placeholder="搜索钱包"
              value={search}
              onChange={(e) => filter(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") e.preventDefault();
              }}
            />
            <div
              className="tg-actions"
              role="group"
              aria-label="批量选择监控钱包"
            >
              <button
                type="button"
                className="button small"
                disabled={visible.every((w) => !!r.Wallets[w.ID])}
                onClick={() =>
                  selectWallets(
                    visible.map((w) => w.ID),
                    true,
                  )
                }
              >
                {query ? "全选匹配项" : "全选"}
              </button>
              <button
                type="button"
                className="button small ghost"
                disabled={!canClear}
                onClick={() =>
                  selectWallets(
                    query ? visible.map((w) => w.ID) : Object.keys(r.Wallets),
                    false,
                  )
                }
              >
                {query ? "清空匹配项" : "清空"}
              </button>
            </div>
          </div>
          <small>
            只刷新勾选的钱包。请同时选中主备站点。展开可设置每个钱包的提醒线和充值单价，未填单价时按站点系数估算人民币金额（默认
            ¥1/额度），请核对后充值。
          </small>
          <div className="tg-wallets">
            {query && !visible.length && <p>没有匹配的钱包</p>}
            {visible.map((w) => {
              const v = r.Wallets[w.ID];
              return (
                <div key={w.ID} className="tg-wallet">
                  <div className="tg-actions">
                    <label className="tg-check">
                      <input
                        type="checkbox"
                        checked={!!v}
                        onChange={(e) =>
                          selectWallets([w.ID], e.target.checked)
                        }
                      />
                      {w.Name}
                    </label>
                    <small>
                      {format(w.Balance)} · {w.Fresh ? "已核实" : "待刷新"} ·{" "}
                      {date(w.Checked)}
                    </small>
                  </div>
                  {v && (
                    <details>
                      <summary>钱包规则</summary>
                      <div className="tg-grid">
                        {(
                          [
                            "Threshold",
                            "Floor",
                            "Hourly",
                            "Yuan",
                            "Step",
                            "Cap",
                          ] as const
                        ).map((k, i) => (
                          <Amount
                            key={k}
                            optional
                            label={
                              [
                                "自定义预警线",
                                "最低留存额度",
                                "假设每小时消耗",
                                "每额度实付（¥）",
                                "充值步长（额度）",
                                "单站补款上限（额度）",
                              ][i]
                            }
                            value={v[k]}
                            change={(n) => update(w.ID, { ...v, [k]: n })}
                          />
                        ))}
                        <label>
                          共同故障组
                          <input
                            placeholder="默认按站点"
                            value={v.Group || ""}
                            onChange={(e) =>
                              update(w.ID, { ...v, Group: e.target.value })
                            }
                          />
                        </label>
                      </div>
                    </details>
                  )}
                </div>
              );
            })}
            {Object.keys(r.Wallets)
              .filter((id) => !s.wallets.some((w) => w.ID === id))
              .map((id) => (
                <button
                  key={id}
                  type="button"
                  className="button small"
                  onClick={() => selectWallets([id], false)}
                >
                  移除失效钱包 {id.slice(-5)}
                </button>
              ))}
          </div>
        </fieldset>
        <div className="tg-actions tg-footer">
          <button type="submit" className="button small" disabled={busy}>
            保存通知设置
          </button>
          <SleepCheck disabled={dirty || busy} />
          <button
            type="button"
            className="button small ghost"
            disabled={busy}
            onClick={() => void act("reload")}
          >
            重新读取
          </button>
          <small style={{ visibility: dirty ? "visible" : "hidden" }}>
            保存后可试算
          </small>
        </div>
      </form>
      {modal === "review" && <ReviewDialog close={close} />}
      {modal === "learning" && (
        <NoticeDialog title="学习效果" wide close={close}>
          <TelegramLearning initialHours={s.rules.Hours} />
        </NoticeDialog>
      )}
      {errorDialog}
      {toast && (
        <div className="route-order-toast" role="status">
          {toast}
        </div>
      )}
    </div>
  );
}
