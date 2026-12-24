import { expect, it } from "vitest";
import { defaultFilters } from "./preferences";
import { readWorkspace, requestLocation, routingWorkspaceLocation, workspaceHash } from "./workspaceLocation";

it("only opens a recharge link in account mode on the balance page", () => {
  const hash = "#view=balances&recharge=sub_-1_2";
  expect(readWorkspace(hash,true).recharge).toBe("sub_-1_2");
  expect(readWorkspace(hash,false).recharge).toBeNull();
  expect(readWorkspace("#view=sources&recharge=sub_1",true).recharge).toBeNull();
  expect(readWorkspace("#view=balances&recharge=https%3A%2F%2Fexample.org",true).recharge).toBeNull();
});

it("round trips shareable workspace context without free-text diagnostic input or credentials", () => {
  const filters = {...defaultFilters, sourceId:"source-a", keyId:"source-a::opaque", model:"model-a", provider:"channel-a",
    balanceThreshold:"3.25", search:"private free text", failureReason:"upstream_http_429"};
  const hash = workspaceHash("channels",filters,"channel-model-id");
  expect(hash).not.toContain("private");
  expect(readWorkspace(hash,true)).toMatchObject({view:"channels",detail:"channel-model-id",
    filters:{sourceId:"source-a",keyId:"source-a::opaque",model:"model-a",provider:"channel-a",search:"",balanceThreshold:"3.25",failureReason:"upstream_http_429"}});
  expect(workspaceHash("overview", filters)).not.toContain("provider");
  expect(readWorkspace("#view=sources", false).view).toBeUndefined();
});

it("preserves the exact log scope and rejects malformed or future absolute windows", () => {
  const to = Date.now() - 1000;
  const window = {from:to - 23_897,to};
  const selected = {id:"request-1",source:"source-a",instance:"instance-3"};
  const hash = requestLocation({...defaultFilters,sort:"wait-desc",search:"hidden"},selected,window);
  expect(readWorkspace(hash,true)).toMatchObject({view:"requests",request:selected,logWindow:window,filters:{sort:"wait-desc",search:""}});
  expect(readWorkspace("#view=requests&from=1&to=2.5",true).logWindow).toBeNull();
  expect(readWorkspace(requestLocation(defaultFilters,null,{...window,to:Date.now()+600_000}),true).logWindow).toBeNull();
});
it("round-trips source and opaque group-filter Key in account mode only", () => {
  const hash = routingWorkspaceLocation("route-groups","east/+ backup","opaque/key");
  expect(readWorkspace(hash, true)).toMatchObject({view:"route-groups", routingSource:"east/+ backup", groupKey:"opaque/key"});
  expect(readWorkspace(hash, false)).toMatchObject({view:undefined, routingSource:"", groupKey:""});
  expect(routingWorkspaceLocation("route-groups","","opaque/key")).toBe("#view=route-groups");
  const keyPage = routingWorkspaceLocation("api-keys","east","opaque/key");
  expect(readWorkspace(keyPage,true)).toMatchObject({view:"api-keys",routingSource:"east",groupKey:""});
  expect(readWorkspace(keyPage,false).view).toBeUndefined();
});
