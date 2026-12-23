import { afterEach, expect, it, vi } from "vitest";
import { AnalyticsInitializingError, ApiError, analyticsRequest, controlRequest, request } from "./api";
import { channelReadRecovery } from "./channelReadRecovery";
import { readSummary } from "./summaryFeed";
import type { Connection } from "./types";
import { RequestTimeoutError } from "./requestDeadline";

afterEach(() => vi.restoreAllMocks());
it("retries transient observation reads only once, never a denied, cancelled, malformed or initializing read", async () => {
  const connection: Connection = {account:true,base:"",key:"",session:"test"};
  const timeout = new DOMException("deadline","TimeoutError");
  const cancelled = new DOMException("cancelled","AbortError");
  const fetch = vi.spyOn(globalThis,"fetch")
    .mockRejectedValueOnce(timeout)
    .mockRejectedValueOnce(new TypeError("network"))
    .mockResolvedValueOnce(new Response("invalid json"))
    .mockRejectedValueOnce(cancelled);
  const failure = async (signal?: AbortSignal) =>
    request(connection, "/v1/model-channels",signal).then(() => {throw new Error("unexpected successful read")}, (error:Error) => error);
  const timedOut = await failure();
  expect(timedOut.message).toContain("连接超时");
  for (const error of [timedOut,await failure(),new ApiError("gateway",502)]) {
    expect(channelReadRecovery.retry(0,error)).toBe(true);
    expect(channelReadRecovery.retry(1,error)).toBe(false);
  }
  for (const error of [await failure(),await failure(AbortSignal.abort()),new ApiError("denied",403),new AnalyticsInitializingError()])
    expect(channelReadRecovery.retry(0,error)).toBe(false);
  expect(fetch).toHaveBeenCalledTimes(4);
});

for (const body of [false, true]) {
  it(`classifies deadline during ${body ? "body decoding" : "headers"} across read APIs`, async () => {
    const warning = vi.spyOn(console, "warn").mockImplementation(() => {});
    vi.spyOn(globalThis, "fetch").mockImplementation(async (_url, init) => {
      expect(new Headers(init?.headers).get("X-Console-Request-ID")).toMatch(/^[\da-f-]{36}$/);
      if (!body) throw new DOMException("signal timed out", "TimeoutError");
      const response = Response.json({});
      vi.spyOn(response, "json").mockRejectedValue(new DOMException("signal timed out", "TimeoutError"));
      return response;
    });
    for (const run of [
      () => analyticsRequest({} as Connection, "/analytics/v1/analytics"),
      () => controlRequest("/v1/sub2api/channels"),
      () => readSummary("/v1/sub2api/accounts", undefined, new AbortController().signal),
    ]) {
      await expect(run()).rejects.toBeInstanceOf(RequestTimeoutError);
      await expect(run()).rejects.toThrow("数据读取超时");
    }
    for (const [event, detail] of warning.mock.calls) {
      expect(event).toBe("console_request_timeout");
      expect(detail).toEqual({
        request_id: expect.stringMatching(/^[\da-f-]{36}$/),
        phase: body ? "response_body" : "response_headers",
        elapsed_ms: expect.any(Number),
        headers_ms: body ? expect.any(Number) : null,
        body_ms: body ? expect.any(Number) : null,
      });
    }
    expect(warning).toHaveBeenCalledTimes(6);
  });
}
it("preserves cancellation and never retries an uncertain write", async () => {
  const warning = vi.spyOn(console, "warn").mockImplementation(() => {});
  const fetch = vi.spyOn(globalThis, "fetch").mockRejectedValue(new DOMException("signal timed out", "TimeoutError"));
  await expect(controlRequest("/v1/write", {method:"PATCH"})).rejects.toThrow("保存结果尚未确认");
  expect(fetch).toHaveBeenCalledTimes(1);
  expect(JSON.stringify(warning.mock.calls)).not.toContain("/v1/write");
  warning.mockClear();
  const c = new AbortController(); c.abort();
  const reason = new DOMException("left page", "AbortError"); fetch.mockRejectedValueOnce(reason);
  await expect(controlRequest("/v1/read", {signal:c.signal})).rejects.toBe(reason);
  expect(warning).not.toHaveBeenCalled();
});

it("classifies an explicit per-operation timeout without treating it as navigation", async () => {
  const c = new AbortController();
  const timeout = new DOMException("signal timed out", "TimeoutError");
  c.abort(timeout);
  vi.spyOn(globalThis, "fetch").mockRejectedValue(timeout);
  await expect(controlRequest("/v1/read", {signal:c.signal})).rejects.toBeInstanceOf(RequestTimeoutError);
});

it.each(["POST", "PATCH"])("retries a channel %s only after the proxy confirms no delivery", async method => {
  const body = JSON.stringify({revision: "r1"});
  const fetch = vi.spyOn(globalThis, "fetch")
    .mockResolvedValueOnce(new Response("<html>502 Bad Gateway</html>", {
      status: 502, headers: {"Content-Type": "text/html", "X-Console-Upstream-Unreached": "1"},
    }))
    .mockResolvedValueOnce(Response.json({message: "已保存"}));
  await expect(controlRequest("/v1/sub2api/channels", {method, body})).resolves.toEqual({message: "已保存"});
  expect(fetch).toHaveBeenCalledTimes(2);
  const [first, second] = fetch.mock.calls;
  expect(first?.[1]).toMatchObject({method, body, redirect: "error"});
  expect(second).toEqual(first);
});

it.each([502, 504, 200])("does not replay a channel save with an unconfirmed HTTP %i response", async status => {
  const fetch = vi.spyOn(globalThis, "fetch").mockResolvedValue(status === 200
    ? Response.json({})
    : new Response("<html>502 Bad Gateway</html>", {status, headers: {"Content-Type": "text/html"}}));
  await expect(controlRequest("/v1/sub2api/channels", {method: "PATCH"})).rejects.toThrow(
    status === 200 ? "未收到有效的渠道回执" : `服务暂时无法响应（HTTP ${status}`,
  );
  expect(fetch).toHaveBeenCalledTimes(1);
});

it("correlates interrupted catalog and analytics bodies without exposing request or response content", async () => {
  const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
  const connection: Connection = {account:true,base:"",key:"",session:"test"};
  const partial = new TextEncoder().encode("私有响应");
  const ids: string[] = [];
  vi.spyOn(globalThis, "fetch").mockImplementation(async (_url, init) => {
    ids.push(new Headers(init?.headers).get("X-Console-Request-ID")!);
    let sent = false;
    return new Response(new ReadableStream({
      pull(controller) {
        if (sent) return controller.error(new DOMException("private details","TimeoutError"));
        controller.enqueue(partial);
        sent = true;
      },
    }), { headers: {"X-Fugue-Edge-Request-ID":ids.length === 1 ? "edge_1234567890abcdef_abc" : "arbitrary-secret"} });
  });
  await expect(request(connection,"/v1/model-channels?key=secret",undefined,1)).rejects.toBeInstanceOf(RequestTimeoutError);
  await expect(analyticsRequest(connection,"/analytics/v1/analytics?key=secret",undefined,{},0)).rejects.toBeInstanceOf(RequestTimeoutError);
  expect(new Set(ids).size).toBe(2);
  expect(warn).toHaveBeenCalledTimes(2);
  for (const [i,[event,detail]] of warn.mock.calls.entries()) {
    expect(event).toBe("console_request_timeout");
    expect(detail).toMatchObject({request_id:ids[i],route:i ? "analytics":"catalog",retry:i ? 0:1,
      phase:"response_body",decoded_bytes:partial.byteLength,status:200,edge_request_id:i ? null:"edge_1234567890abcdef_abc"});
  }
  expect(JSON.stringify(warn.mock.calls)).not.toMatch(/secret|private|私有响应|\/v1\//);
});

it("keeps direct cross-origin gateway reads free of console-specific headers", async () => {
  const fetch = vi.spyOn(globalThis,"fetch").mockResolvedValueOnce(Response.json({data:[]}));
  await request({base:"https://gateway.test",key:"test",session:"test"},"/v1/model-channels");
  expect(new Headers(fetch.mock.calls[0][1]?.headers).has("X-Console-Request-ID")).toBe(false);
});
