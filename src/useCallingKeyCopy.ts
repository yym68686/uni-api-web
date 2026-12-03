import { useEffect, useRef, useState } from "react";
import { controlRequest } from "./api";
import { routeGroupsPath, type CallingKey } from "./routeGroupData";

export function useCallingKeyCopy(source: string) {
  const active = useRef<{id:string; controller:AbortController} | null>(null);
  const [copying,setCopying] = useState("");
  const [copied,setCopied] = useState("");
  const [dialog,setDialog] = useState<{name:string; opener:HTMLElement} & ({secret:string} | {error:string})>();
  useEffect(() => () => active.current?.controller.abort(), [source]);
  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(""), 2400);
    return () => clearTimeout(timer);
  }, [copied]);

  async function copy(key: CallingKey, opener: HTMLElement) {
    if (active.current?.id === key.id) return;
    active.current?.controller.abort();
    const controller = new AbortController();
    const {signal} = controller;
    active.current = {id:key.id,controller};
    setCopying(key.id);
    setCopied("");
    try {
      const credential = controlRequest<{secret?:string}>(`${routeGroupsPath(source)}/key-secret?${new URLSearchParams({key_id:key.id})}`, {signal,redirect:"error"})
        .then(result => {
          signal.throwIfAborted();
          if (typeof result?.secret !== "string" || !result.secret) throw new Error("未能读取此 Key，请重试。");
          return result.secret;
        });
      // Safari requires initiating the clipboard write during the click, even
      // though the credential is only fetched on demand.
      let clipboard: Promise<boolean> | undefined;
      if (navigator.clipboard?.write && typeof ClipboardItem === "function") {
        try {
          const text = credential.then(secret => new Blob([secret],{type:"text/plain"}));
          void text.catch(() => {});
          clipboard = navigator.clipboard.write([new ClipboardItem({"text/plain":text})]).then(() => true, () => false);
        } catch { /* use writeText or manual copy below */ }
      }
      const secret = await credential;
      try {
        if (!await clipboard) {
          signal.throwIfAborted();
          await navigator.clipboard.writeText(secret);
        }
        if (!signal.aborted) setCopied(key.name);
      } catch {
        if (!signal.aborted) setDialog({name:key.name,opener,secret});
      }
    } catch (error) {
      if (!signal.aborted) setDialog({name:key.name,opener,error:error instanceof Error ? error.message : "无法读取此 Key，请稍后重试。"});
    } finally {
      if (!signal.aborted) {
        active.current = null;
        setCopying("");
      }
    }
  }

  return {copy,copying,copied,dialog,close:() => setDialog(undefined)};
}
