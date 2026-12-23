// One deadline covers headers AND body decoding. Caller cancellation stays
// cancellation; timeouts carry a safe correlation ID and never retry writes.
export class RequestTimeoutError extends Error {
  readonly requestId: string;
  constructor(requestId: string, write: boolean, connection = false) {
    super((write
      ? "请求超时，保存结果尚未确认。请先读取最新状态，勿重复提交。"
      : connection ? "连接超时，请稍后重试。" : "数据读取超时，请稍后重试读取。") + `（请求编号：${requestId}）`);
    this.name = "RequestTimeoutError";
    this.requestId = requestId;
  }
}

// DOMExceptions from another realm do not necessarily extend this realm's Error.
export const isTimeoutError = (value: unknown) =>
  typeof value === "object" && value !== null && "name" in value && value.name === "TimeoutError";

export async function withRequestDeadline<T>(
  signal: AbortSignal | null | undefined,
  milliseconds: number,
  write: boolean,
  run: (signal: AbortSignal, requestId: string, responseReceived: (response: Response) => void,
    readJSON: (response: Response) => Promise<unknown>) => Promise<T>,
  trace?: { route: "catalog" | "analytics" | "proxy"; retry: number },
): Promise<T> {
  const timeout = AbortSignal.timeout(milliseconds);
  const combined = signal ? AbortSignal.any([signal, timeout]) : timeout;
  const requestId = crypto.randomUUID();
  const started = performance.now();
  let headersAt: number | undefined;
  let edge: string | null = null;
  let bytes = 0, status: number | null = null;
  async function readJSON(response: Response) {
    if (!trace || !response.body) return response.json();
    // Fetch exposes decoded bytes. Count chunks without cloning the response
    // or retaining any content in the diagnostic record.
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let text = "";
    try {
      for (;;) {
        const {done, value} = await reader.read();
        if (done) return JSON.parse(text + decoder.decode());
        bytes += value.byteLength;
        text += decoder.decode(value, {stream:true});
      }
    } finally {
      reader.releaseLock();
    }
  }
  try {
    return await run(combined, requestId, response => {
      headersAt ??= performance.now();
      status = response.status;
      const id = response.headers?.get("X-Fugue-Edge-Request-ID");
      if (id && /^edge_[a-f0-9]{1,32}_[a-f0-9]{1,32}$/i.test(id)) edge = id;
    }, readJSON);
  } catch (error) {
    if (signal?.aborted && signal.reason?.name !== "TimeoutError") throw error;
    const expired = timeout.aborted || isTimeoutError(signal?.reason) || isTimeoutError(error);
    if (expired || trace) {
      const ended = performance.now();
      // Correlate browser-only delays without logging URLs, filters, headers,
      // response bodies, credentials or raw exception messages.
      console.warn(expired ? "console_request_timeout" : "console_request_failed", {
        ...(trace && { route: trace.route, retry: trace.retry, decoded_bytes: bytes, edge_request_id: edge, status }),
        request_id: requestId,
        phase: headersAt === undefined ? "response_headers" : status != null && status >= 400 ? "response_status" : "response_body",
        elapsed_ms: Math.round(ended - started),
        headers_ms: headersAt === undefined ? null : Math.round(headersAt - started),
        body_ms: headersAt === undefined ? null : Math.round(ended - headersAt),
      });
    }
    if (expired) throw new RequestTimeoutError(requestId, write, trace?.route === "proxy" || trace?.route === "catalog");
    throw error;
  }
}
