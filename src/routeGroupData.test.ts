import { expect, it } from "vitest";
import { observationGroupLabels, type CallingKey, type RoutingGroup } from "./routeGroupData";

it("labels all groups with their current source or consumers and never displays opaque IDs", () => {
  const group = (id: string, extra: Partial<RoutingGroup> = {}): RoutingGroup => ({id,model:"neon",name:"neondefault",channels:[],disabled:[],...extra});
  const key = (id: string, name: string, models: CallingKey["models"]): CallingKey =>
    ({id,name,models,enabled:true,protected:false,prefix:"masked"});
  const groups = [
    group("opaque-a",{source_key_id:"owner"}),
    group("opaque-b",{legacy_key_id:"owner"}),
    group("opaque-c"),
    group("opaque-d",{source_key_id:"deleted"}),
  ];
  const keys = [key("owner","重命名后的 Key",{}),key("borrower","使用方",{neon:"opaque-a"}),key("manager","管理方",{neon:"opaque-c"})];
  expect(observationGroupLabels(groups,keys)).toEqual([
    "neon · 来源 Key：重命名后的 Key（分组 #1）",
    "neon · 来源 Key：重命名后的 Key（分组 #2）",
    "neon · 使用 Key：管理方",
    "neon · 未绑定 Key",
  ]);
  expect(observationGroupLabels([groups[0]],keys)).toEqual(["neon · 来源 Key：重命名后的 Key"]);
});
