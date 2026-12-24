import { expect, it } from "vitest";
import { groupBindings, groupCatalogRows, observationGroupID, observationGroupLabels, type CallingKey, type RoutingGroup } from "./routeGroupData";

const group = (id: string, extra: Partial<RoutingGroup> = {}): RoutingGroup => ({id,model:"neon",name:"neondefault",channels:[],disabled:[],...extra});
const key = (id: string, name: string, models: CallingKey["models"] = {}): CallingKey =>
  ({id,name,models,enabled:true,protected:false,prefix:"masked"});
const labelsFor = (groups: RoutingGroup[], keys: CallingKey[]) => {
  const labels = observationGroupLabels([{source:"fugue",groups,keys}]);
  return groups.map(({id}) => labels.get(observationGroupID("fugue",id)));
};

it("appends only the current Key names and distinguishes otherwise identical group labels", () => {
  const groups = [
    group("opaque-a",{source_key_id:"owner"}),
    group("opaque-b",{legacy_key_id:"owner"}),
    group("opaque-c"),
    group("opaque-d",{source_key_id:"deleted"}),
  ];
  const keys = [key("owner","重命名后的 Key",{}),key("borrower","使用方",{neon:"opaque-a"}),key("manager","管理方",{neon:"opaque-c"})];
  expect(labelsFor(groups,keys)).toEqual([
    "neon · 重命名后的 Key（分组 #1）",
    "neon · 重命名后的 Key（分组 #2）",
    "neon · 管理方",
    "neon",
  ]);
});

it("hides a common Key only across the offered groups, without merging duplicate labels", () => {
  const keys = [key("owner","0-0",{neon:"fallback"}),key("other","gemini2b")];
  const groups = [group("managed",{source_key_id:"owner"}),group("fallback"),
    group("carbon",{model:"carbon",name:"carbondefault",legacy_key_id:"owner"})];
  expect(labelsFor(groups,keys)).toEqual(["neon（分组 #2）","neon（分组 #1）","carbon"]);
  expect(labelsFor([...groups,group("other",{source_key_id:"other"})],keys)).toEqual([
    "neon · 0-0（分组 #2）","neon · 0-0（分组 #1）","carbon · 0-0","neon · gemini2b",
  ]);
});


it("keeps each binding scoped to its Key and shows a shared channel only once", () => {
  const bindings = groupBindings([key("a","A",{short:"g",dated:"g"}), key("b","B",{short:"other",dated:"g"})], group("g",{model:"dated"}));
  expect(bindings).toEqual([["a","short"],["a","dated"],["b","dated"]]);
  const rows = ["short","dated","other"].map(model => ({provider:"p",model,upstream_model:"actual"})) as import("./types").Channel[];
  expect(groupCatalogRows(rows,["short","dated"],"dated")).toEqual([rows[1]]);
  expect(groupCatalogRows(rows.slice(0,1),["short"],"dated")).toEqual([rows[1]]);
  expect(groupCatalogRows(rows.slice(0,1),["dated"],"dated")).toEqual([]);
});
