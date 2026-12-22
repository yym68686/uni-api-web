import { expect, it } from "vitest";
import {
  canonicalPriceModel,
  displayedModelPrices,
  MODEL_PRICE_CATALOG,
} from "./modelPrices";
import { SUB_MODELS } from "./sub2apiModels";
import { configuredPrice, referencePrice } from "./sub2apiPriceCheck";

it.each([
  ["gpt-6.3-astra", "gpt-6.2-astra", 8, 40, .4, 10],
  ["gpt-6.2-astra", "gpt-6-astra", 8, 40, .4, 10],
  ["gpt-6.2-sol", "gpt-6.1-sol", 2, 10, .1, 2.5],
] as const)("gives %s official prices independent of %s and preserves overrides", (model, inherited, input, output, read, write) => {
  const reference = MODEL_PRICE_CATALOG.find(p => p.model === model)!;
  const previous = MODEL_PRICE_CATALOG.find(p => p.model === inherited)!;
  expect(MODEL_PRICE_CATALOG.filter(p => p.model === model)).toHaveLength(1);
  expect(reference).toMatchObject({
    input, output, cache_read: read, cache_write: write, cache_write_1h: write,
    verified: true, source: "https://developers.openai.com/api/docs/pricing", cache_write_kind: "flat", long_context_premium: true,
  });
  expect(reference.note).toContain("12 小时");
  expect(canonicalPriceModel(model + "-high")).toBe(model);
  expect(canonicalPriceModel(inherited + "-high")).toBe(inherited);
  const custom = { ...reference, input: 7, source: "manual", verified: false };
  const oldCustom = { ...previous, input: 9, source: "manual", verified: true };
  const displayed = displayedModelPrices([custom, oldCustom]);
  expect(displayed.find(p => p.model === model)).toEqual(custom);
  expect(displayed.find(p => p.model === inherited)).toEqual(oldCustom);
  expect(referencePrice(model, [custom])).toBeUndefined();
  expect(referencePrice(model + "-high", [previous, reference])).toEqual(reference.verified ? reference : undefined);
  const placeholder = { ...reference, input: 0, output: 0, cache_read: 0, cache_write: 0, cache_write_1h: 0, source: "fact-discovered", verified: false };
  expect(displayedModelPrices([placeholder]).find(p => p.model === model)).toMatchObject(reference);
  expect(displayedModelPrices([{...placeholder,long_context_premium:false}]).find(p=>p.model===model)?.long_context_premium).toBe(false);
});

it.each([
 ['gemini-4-helium',1.5,7.5,.075],
 ['gemini-4-hydrogen',1.5,7.5,.075],
 ['gemini-4-neon',3,15,.15],
 ['gemini-3.1-flash-lite',.25,1.5,.025],
] as const)('keeps %s reference prices and operator overrides independent of other Gemini models',(model,input,output,cacheRead)=>{
 const reference=MODEL_PRICE_CATALOG.find(p=>p.model===model)!;
 expect(reference).toMatchObject({input,output,cache_read:cacheRead,cache_write:input,cache_write_1h:input,verified:true});
 expect(canonicalPriceModel(model+'-high')).toBe(model);
 const custom={...reference,input:7,source:'manual',verified:false};
 const carbon={...reference,model:'gemini-4-carbon',input:9,source:'manual'};
 const prices=displayedModelPrices([custom,carbon]);
 expect(prices.find(p=>p.model===model)).toEqual(custom);
 expect(prices.find(p=>p.model==='gemini-4-carbon')).toEqual(carbon);
 expect(referencePrice(model,[custom])).toBeUndefined();
 expect(referencePrice(model+'-high',[carbon,reference])).toEqual(reference);
});

it("uses the Helium reference for Google's API ID and honors an explicit price for it", () => {
  const model = "gemini-4-helium";
  const official = "gemini-helium";
  const reference = MODEL_PRICE_CATALOG.find(price => price.model === model)!;
  const manual = { ...reference, model: official, input: 2, source: "manual", verified: false };
  expect(canonicalPriceModel(official + "-high")).toBe(model);
  expect(referencePrice(official, [reference])).toEqual(reference);
  expect(configuredPrice(official, [reference, manual])).toEqual(manual);
  expect(configuredPrice(model, [reference, manual])).toEqual(reference);
});

it('keeps Carbon reference prices and operator overrides separate from Argon',()=>{
 const model='gemini-4-carbon',reference=MODEL_PRICE_CATALOG.find(p=>p.model===model)!;
 expect(reference).toMatchObject({input:2,output:10,cache_read:.1,cache_write:2,cache_write_1h:2,verified:true});
 expect(canonicalPriceModel(model+'-high')).toBe(model);
 const custom={...reference,input:7,source:'manual',verified:false};
 const argon={...reference,model:'gemini-4-argon',input:9,source:'manual'};
 const prices=displayedModelPrices([custom,argon]);
 expect(prices.find(p=>p.model===model)).toEqual(custom);
 expect(prices.find(p=>p.model==='gemini-4-argon')).toEqual(argon);
 expect(referencePrice(model,[custom])).toBeUndefined();
 expect(referencePrice(model+'-high',[argon,reference])).toEqual(reference);
});

it('prices Fable 5.2 independently from older Fable versions and preserves operator prices',()=>{
 const model='claude-fable-5-2',reference=MODEL_PRICE_CATALOG.find(p=>p.model===model)!;
 expect(reference).toMatchObject({input:8,output:40,cache_read:.2,cache_write:10,cache_write_1h:16,verified:true});
 expect(canonicalPriceModel(model+'-thinking')).toBe(model);
 expect(canonicalPriceModel('claude-fable-5-1-thinking')).toBe('claude-fable-5-1');
 const custom={...reference,input:9,source:'manual',verified:false};
 const prices=displayedModelPrices([custom]);
 expect(prices.find(p=>p.model===model)).toEqual(custom);
 expect(prices.find(p=>p.model==='claude-fable-5-1')).toMatchObject({input:10,output:50,cache_read:.25});
 expect(referencePrice(model+'-thinking',[reference])).toEqual(reference);
 expect(referencePrice(model,[custom])).toBeUndefined();
});

it("uses GPT 6.1 Terra's official reference while preserving operator overrides", () => {
 const model="gpt-6.1-terra";
 const reference=MODEL_PRICE_CATALOG.find(p=>p.model===model)!;
 expect(reference).toMatchObject({input:1,output:5,cache_read:.05,cache_write:1.25,cache_write_1h:1.25,verified:true});
 expect(canonicalPriceModel(model+"-high")).toBe(model);
 const previous={...reference,model:"gpt-5.6-terra",input:9,source:"manual"};
 const custom={...reference,input:3,verified:false,source:"manual"};
 expect(displayedModelPrices([previous,custom]).find(p=>p.model===model)).toEqual(custom);
 expect(referencePrice(model,[previous,custom])).toBeUndefined();
 expect(referencePrice(model+"-high",[previous,reference])).toEqual(reference);
});

it("keeps Kimi K3.1 Pro unconfirmed and independent from K3 or saved operator prices",()=>{
 const model="kimi-k3.1-pro";
 const p=MODEL_PRICE_CATALOG.find(p=>p.model===model)!;
 expect(p).toMatchObject({verified:false,input:0,output:0,cache_read:0,cache_write:0,cache_write_1h:0});
 expect(referencePrice(model,MODEL_PRICE_CATALOG)).toBeUndefined();
 expect(canonicalPriceModel(model+"-thinking")).toBe(model);
 const manual={...p,input:7,output:11,source:"manual",verified:true};
 expect(displayedModelPrices([manual]).find(p=>p.model===model)).toEqual(manual);
 expect(referencePrice(model,[manual])).toEqual(manual);
});

it("lists GLM-5.4 for detection and pricing without inheriting GLM-5.3 rates", () => {
  const model = "glm-5.4";
  const reference = displayedModelPrices([]).find((p) => p.model === model)!;
  expect(SUB_MODELS.filter((name) => name === model)).toEqual([model]);
  expect(reference).toMatchObject({
    verified: false, input: 0, output: 0, cache_read: 0, cache_write: 0, cache_write_1h: 0,
  });
  expect(canonicalPriceModel(model + "-thinking")).toBe(model);
  expect(referencePrice(model + "-thinking", MODEL_PRICE_CATALOG)).toBeUndefined();
  expect(referencePrice("glm-5.3", MODEL_PRICE_CATALOG)).toMatchObject({
    input: 1.4, output: 4.4, verified: true,
  });
  const manual = { ...reference, input: 2, output: 5, source: "manual", verified: true };
  expect(displayedModelPrices([manual]).find((p) => p.model === model)).toEqual(manual);
  expect(referencePrice(model + "-thinking", [manual])).toEqual(manual);
});

it("keeps DeepSeek Flash 1017 pricing independent of the previous Flash model", () => {
  const model = "deepseek-v4.1-flash-1017";
  const reference = MODEL_PRICE_CATALOG.find(p => p.model === model)!;
  expect(reference).toMatchObject({ input: .3, output: 1.2, cache_read: .006, cache_write: .3, cache_write_1h: .3, verified: true });
  expect(canonicalPriceModel(model + "-thinking")).toBe(model);
  const previous = { ...reference, model: "deepseek-v4.1-flash", input: 9, source: "manual" };
  const custom = { ...reference, input: 2, source: "manual", verified: false };
  expect(displayedModelPrices([previous, custom]).find(p => p.model === model)).toEqual(custom);
  expect(referencePrice(model, [previous, custom])).toBeUndefined();
  expect(referencePrice(model + "-thinking", [previous, reference])).toEqual(reference);
});

it("shows exactly the detection models, preserves manual values and fills old placeholders", () => {
  const base = MODEL_PRICE_CATALOG.find((p) => p.model === "gemini-3.1-pro")!;
  const prices = displayedModelPrices([
    { ...base, model: "gemini-3.1-pro-search", input: 999 },
    { ...base, model: "legacy-model", input: 888 },
    { ...base, input: 7, source: "manual", verified: false },
  ]);
  expect(prices.map((p) => p.model)).toEqual(
    MODEL_PRICE_CATALOG.map((p) => p.model),
  );
  expect(SUB_MODELS.some((model) => model.startsWith("jev-"))).toBe(false);
  expect(prices.find((p) => p.model === base.model)).toMatchObject({
    input: 7,
    verified: false,
  });
  expect(prices.filter((p) => !p.verified).map(p => p.model)).toEqual(["gpt-6.1-sol", "codex-auto-review", "glm-5.4", "kimi-k3.1-pro", "gemini-3.1-pro"]);
  const placeholder = {
    ...base,
    input: 0,
    output: 0,
    cache_read: 0,
    cache_write: 0,
    cache_write_1h: 0,
    verified: false,
    source: "fact-discovered",
  };
  expect(
    displayedModelPrices([placeholder]).find((p) => p.model === base.model),
  ).toMatchObject({ input: 2, output: 12, verified: true });
  expect(
    displayedModelPrices([]).find((p) => p.model === "codex-auto-review")
      ?.verified,
  ).toBe(false);
});

it("uses the longest complete model prefix, ignoring stale suffix prices and respecting unconfirmed bases", () => {
  const base = MODEL_PRICE_CATALOG.find((p) => p.model === "gemini-3.1-pro")!;
  const suffix = { ...base, model: "gemini-3.1-pro-search", input: 999 };
  expect(referencePrice(suffix.model, [suffix, base])).toEqual(base);
  expect(
    referencePrice(suffix.model, [suffix, { ...base, verified: false }]),
  ).toBeUndefined();
  expect(canonicalPriceModel("glm-5.3-flash-thinking")).toBe("glm-5.3-flash");
  expect(canonicalPriceModel("claude-fable-5-1-thinking")).toBe(
    "claude-fable-5-1",
  );
  expect(canonicalPriceModel("gpt-5.50")).toBe("gpt-5.50");
  expect(canonicalPriceModel("gpt-6.1-sol-thinking")).toBe("gpt-6.1-sol");
  expect(referencePrice("gpt-6.1-sol", MODEL_PRICE_CATALOG)).toBeUndefined();
  expect(canonicalPriceModel("claude-opus-5-5-thinking")).toBe("claude-opus-5-5");
  expect(canonicalPriceModel("claude-sonnet-5-5")).toBe("claude-sonnet-5-5");
  expect(canonicalPriceModel("claude-sonnet-5-5-thinking")).toBe("claude-sonnet-5-5");
  const sonnet55 = MODEL_PRICE_CATALOG.find(p => p.model === "claude-sonnet-5-5")!;
  const sonnet5 = { ...sonnet55, model: "claude-sonnet-5", input: 999 };
  expect(referencePrice("claude-sonnet-5-5-thinking", [sonnet5, sonnet55])).toEqual(sonnet55);
  expect(canonicalPriceModel("gemini-3.1-pro-search")).toBe(base.model);
});

it("includes the official Haiku rates without changing saved operator prices", () => {
  const reference = MODEL_PRICE_CATALOG.find(p => p.model === "claude-haiku-5-5")!;
  expect(reference).toMatchObject({ input: .1, output: .5, cache_read: .01, cache_write: .125, cache_write_1h: .2, verified: true, prompt_price_tier: { threshold_tokens: 100000, input_multiplier: 5, output_multiplier: 5, cache_multiplier: 5 } });
  const custom = { ...reference, input: .3, source: "manual", verified: false };
  expect(displayedModelPrices([custom]).find(p => p.model === custom.model)).toEqual(custom);
  expect(canonicalPriceModel("claude-haiku-5-5-thinking")).toBe("claude-haiku-5-5");
});

it("uses Gemini 4 Argon reference prices for aliases and preserves saved prices", () => {
  const reference = MODEL_PRICE_CATALOG.find(p => p.model === "gemini-4-argon")!;
  expect(reference).toMatchObject({ input: 2, output: 10, cache_read: .1, verified: true });
  expect(referencePrice("gemini-4-argon-high", MODEL_PRICE_CATALOG)).toEqual(reference);
  const custom = { ...reference, input: 4, output: 20, source: "manual", verified: false };
  expect(displayedModelPrices([custom]).find(p => p.model === custom.model)).toEqual(custom);
  expect(referencePrice(custom.model, [custom])).toBeUndefined();
});
