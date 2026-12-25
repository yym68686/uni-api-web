import { render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { observedTierStatus, ServiceTierCell, tierIndex, tierResultStatus } from "./serviceTierTable";
import { serviceTiers } from "./serviceTierStatus";
import type { Channel } from "./types";
import type { InstalledChannel } from "./sub2apiImports";
import type { ConfiguredCheck } from "./channelManagement";

it("keeps old tier verification only on its original channel and binding", () => {
  const now = Math.floor(Date.now() / 1000);
  const at = now - 365 * 86400;
  const target = {source_id: "primary", provider: "test", model: "gpt-6.3-astra", scope: "a".repeat(64)};
  const binding = "b".repeat(64);
  const result = {status: "supported" as const, binding, verified_binding: binding, checked_at: at, verified_at: at};
  const check: ConfiguredCheck = {...target, kind: "persistent", fingerprint: target.scope,
    state: "done", message: "", history: undefined, result};
  expect(tierResultStatus(check, target)).toBe("supported");
  expect(tierResultStatus(check, {...target, scope: "different"})).toBe("unknown");
  for (const kind of serviceTiers) expect(tierResultStatus({...check, kind}, target)).toBe("supported");
  for (const status of ["unsupported", "not_honored"] as const)
    expect(tierResultStatus({...check, result: {...result, status}}, target)).toBe(status);
  for (const change of [{binding: "changed"}, {verified_at: 0}, {verified_at: now + 86400}]) {
    expect(tierResultStatus({...check, result: {...result, ...change}}, target)).toBe("unknown");
  }
});

it.each(serviceTiers)(
  "%s uses the availability style for verified support only",
  (tier) => {
    const { rerender } = render(
      <ServiceTierCell
        tier={tier}
        index={new Map()}
        targets={[]}
        siteStatuses={["supported"]}
      />,
    );
    const supported = screen.getByText("已验证支持");
    expect(supported).toHaveClass("check-status", "pass");
    expect(supported.querySelector("svg")).toHaveAttribute(
      "aria-hidden",
      "true",
    );
    rerender(
      <ServiceTierCell
        tier={tier}
        index={new Map()}
        targets={[]}
        siteStatuses={["not_honored"]}
      />,
    );
    expect(screen.getByText("未命中")).not.toHaveClass("pass");
  },
);

it("shows the imported group's Ultrafast result for the matching public and upstream model only", () => {
  const checked = Math.floor(Date.now()/1000);
  const scope = "a".repeat(64);
  const row = {source_id:"primary",provider:"ccodex-ultra",model:"public-alias",upstream_model:"gpt-6.2-sol"} as Channel;
  const member: InstalledChannel = {source_id:"primary", source_name:"Fugue", provider:row.provider, name:"ccodex",
    account_id:"ccodex", group_id:7, api_key_id:"", key_position:0, key_prefix:"", positions:{}, revision:"v1", manageable:true,
    engine:"codex", models:[row.model], model_mappings:{[row.model]:row.upstream_model}, service_tier_scope:scope,
    group_tier_results:{[row.model]:{ultrafast:{status:"supported",checked_at:checked-5}}}};
  expect(observedTierStatus("ultrafast", row, member, tierIndex([]))).toBe("supported");
  expect(observedTierStatus("fast", row, member, tierIndex([]))).toBeUndefined();
  expect(observedTierStatus("ultrafast", {...row,upstream_model:"gpt-different"}, member, tierIndex([]))).toBeUndefined();
  const exact: ConfiguredCheck = {source_id:member.source_id, provider:row.provider, model:row.model,
    state:"done", kind:"ultrafast", fingerprint:scope, message:"", history:undefined,
    result:{status:"not_honored",binding:scope,checked_at:checked}};
  expect(observedTierStatus("ultrafast", row, member, tierIndex([exact]))).toBeUndefined();
  expect(observedTierStatus("ultrafast", row, member, tierIndex([{...exact, result:{status:"inconclusive",checked_at:checked}}]))).toBe("supported");
});
