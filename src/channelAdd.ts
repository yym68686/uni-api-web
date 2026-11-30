import { ApiError } from "./api";
import type { ModelAlias } from "./ModelAliases";

export interface ChannelAddDraft {
  source: string;
  key: string;
  aliases: ModelAlias[];
  position: number;
  perModel: boolean;
  modelPositions: Record<string, number>;
  error?: string;
}

export type SiteCompactionMode = "auto" | "enabled" | "disabled" | "ultrafast";

export interface SiteChannelAddDraft extends ChannelAddDraft {
  verify?: boolean;
  modelChoices: Record<string, boolean>;
  protocols: Record<string, string>;
  compactionMode: SiteCompactionMode;
  ultrafastOnly?: boolean;
  serviceTierChoices?: Partial<Record<"fast" | "ultrafast", boolean>>;
}

export interface ConfiguredChannelAddDraft extends ChannelAddDraft {
  models: string[];
  protocols?: Record<string, string>;
  editingProvider?: string;
  revision?: string;
}

export interface ChannelAddRequest<D> {
  id: string;
  action?: "save";
  label: string;
  path: "/v1/sub2api/channels" | "/v1/sub2api/channels/ultrafast-compaction" | "/v1/sub2api/channels/accelerated-only" | "/v1/channel-management";
  body: string;
  draft: D;
  refresh: () => void;
}

export type SubmitChannelAdd<D> = (request: ChannelAddRequest<D>) => boolean;

export function channelWriteProblem(error: unknown, verb: "添加" | "保存") {
  const detail = error instanceof Error ? error.message : "未收到服务端回执。";
  if (error instanceof ApiError) {
    if (error.code === "channel_applied_incomplete") return { message: detail, verify: true };
    if (error.code === "console_upstream_unreached") {
      return { message: `${verb}请求未送达。${detail}`, verify: false };
    }
    if (error.status >= 400 && error.status < 500 && error.status !== 408) {
      return { message: `${verb}失败：${detail}`, verify: false };
    }
  }
  return { message: `${verb}结果未确认：${detail} 请先核对接入状态。`, verify: true };
}
