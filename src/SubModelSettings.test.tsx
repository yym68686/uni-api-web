import { expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { SubModelSettings } from "./SubModelSettings";
import { SUB_MODELS } from "./sub2apiModels";

it("selects GPT 6.2 Astra, 6.3 Astra, and 6.2 Sol independently of older models", async () => {
 const save=vi.fn(),user=userEvent.setup();
 render(<SubModelSettings models={['gpt-6-astra','gpt-6.1-sol']} onSave={save}/>);
 await user.click(screen.getByRole('button',{name:'检测模型设置'}));
 const dialog=within(screen.getByRole('dialog'));
 for(const model of ['gpt-6.2-astra','gpt-6.3-astra','gpt-6.2-sol']){
  const checkbox=dialog.getByRole('checkbox',{name:model});
  expect(checkbox).not.toBeChecked();
  expect(checkbox.closest('label')).toHaveTextContent('Responses');
  await user.click(checkbox);
 }
 for(const model of ['gpt-6-astra','gpt-6.1-sol'])await user.click(dialog.getByRole('checkbox',{name:model}));
 await user.click(dialog.getByRole('button',{name:'保存设置'}));
 expect(save).toHaveBeenCalledExactlyOnceWith(['gpt-6.2-astra','gpt-6.3-astra','gpt-6.2-sol']);
});

it.each(['gemini-4-hydrogen','gemini-4-helium','gemini-4-neon','gemini-3.1-flash-lite'])('selects %s independently with the native Gemini protocol',async model=>{
 const save=vi.fn(),user=userEvent.setup();
 render(<SubModelSettings models={['gemini-4-carbon']} onSave={save}/>);
 await user.click(screen.getByRole('button',{name:'检测模型设置'}));
 const dialog=within(screen.getByRole('dialog'));
 const checkbox=dialog.getByRole('checkbox',{name:model});
 expect(checkbox).not.toBeChecked();
 expect(checkbox.closest('label')).toHaveTextContent('Gemini 原生');
 await user.click(dialog.getByRole('checkbox',{name:'gemini-4-carbon'}));
 await user.click(checkbox);
 await user.click(dialog.getByRole('button',{name:'保存设置'}));
 expect(save).toHaveBeenCalledExactlyOnceWith([model]);
});

it('selects Carbon independently with the native Gemini protocol',async()=>{
 const save=vi.fn(),user=userEvent.setup();
 render(<SubModelSettings models={['gemini-4-argon']} onSave={save}/>);
 await user.click(screen.getByRole('button',{name:'检测模型设置'}));
 const dialog=within(screen.getByRole('dialog'));
 const carbon=dialog.getByRole('checkbox',{name:'gemini-4-carbon'});
 expect(carbon).not.toBeChecked();
 expect(carbon.closest('label')).toHaveTextContent('Gemini 原生');
 await user.click(dialog.getByRole('checkbox',{name:'gemini-4-argon'}));
 await user.click(carbon);
 await user.click(dialog.getByRole('button',{name:'保存设置'}));
 expect(save).toHaveBeenCalledExactlyOnceWith(['gemini-4-carbon']);
});

it("selects both Claude 5.6 models with Messages without selecting 5.5", async () => {
  const save = vi.fn(), user = userEvent.setup();
  render(<SubModelSettings models={[]} onSave={save} />);
  await user.click(screen.getByRole("button", { name: "检测模型设置" }));
  const dialog = within(screen.getByRole("dialog"));
  const models = ["claude-opus-5-6", "claude-sonnet-5-6"];
  for (const model of models) {
    const checkbox = dialog.getByRole("checkbox", { name: model });
    expect(checkbox.closest("label")).toHaveTextContent("Messages");
    await user.click(checkbox);
    expect(dialog.getByRole("checkbox", { name: model.replace("-5-6", "-5-5") })).not.toBeChecked();
  }
  await user.click(dialog.getByRole("button", { name: "保存设置" }));
  expect(save).toHaveBeenCalledExactlyOnceWith(models);
});

it("selects Fable 5.2 independently of Fable 5.1", async () => {
 const save=vi.fn(),user=userEvent.setup();
 render(<SubModelSettings models={['claude-fable-5-1']} onSave={save}/>);
 await user.click(screen.getByRole('button',{name:'检测模型设置'}));
 const dialog=within(screen.getByRole('dialog'));
 const next=dialog.getByRole('checkbox',{name:'claude-fable-5-2'});
 expect(next).not.toBeChecked();
 expect(next.closest('label')).toHaveTextContent('Messages');
 await user.click(dialog.getByRole('checkbox',{name:'claude-fable-5-1'}));
 await user.click(next);
 await user.click(dialog.getByRole('button',{name:'保存设置'}));
 expect(save).toHaveBeenCalledExactlyOnceWith(['claude-fable-5-2']);
});

it("can select only GPT 6.1 Terra for batch detection", async () => {
 const save=vi.fn(),user=userEvent.setup();
 render(<SubModelSettings models={[]} onSave={save}/>);
 await user.click(screen.getByRole("button",{name:"检测模型设置"}));
 const dialog=within(screen.getByRole("dialog"));
 const terra=dialog.getByRole("checkbox",{name:"gpt-6.1-terra"});
 expect(terra.closest("label")).toHaveTextContent("Responses");
 await user.click(terra);
 await user.click(dialog.getByRole("button",{name:"保存设置"}));
 expect(save).toHaveBeenCalledExactlyOnceWith(["gpt-6.1-terra"]);
});

it("lets operators add GLM-5.4 without reselecting GLM-5.3", async () => {
  const save = vi.fn(), user = userEvent.setup();
  render(<SubModelSettings models={[]} onSave={save} />);
  await user.click(screen.getByRole("button", { name: "检测模型设置" }));
  const dialog = within(screen.getByRole("dialog"));
  await user.click(dialog.getByRole("checkbox", { name: "glm-5.4" }));
  expect(dialog.getByRole("checkbox", { name: "glm-5.3" })).not.toBeChecked();
  await user.click(dialog.getByRole("button", { name: "保存设置" }));
  expect(save).toHaveBeenCalledExactlyOnceWith(["glm-5.4"]);
});

it("selects and clears built-in and extra models independently", async () => {
 const save=vi.fn(),user=userEvent.setup();
 render(<SubModelSettings models={[SUB_MODELS[0],"extra-a"]} extraModels={["extra-a","extra-b",SUB_MODELS[0],"extra-b"]} onSave={save}/>);
 await user.click(screen.getByRole("button",{name:"检测模型设置"}));
 const dialog=within(screen.getByRole("dialog"));
 expect(dialog.getByRole("group",{name:"额外模型选择"})).toHaveTextContent("已选 1 / 2");
 await user.click(dialog.getByRole("button",{name:"全选内置模型"}));
 expect(dialog.getByRole("checkbox",{name:"extra-b"})).not.toBeChecked();
 expect(dialog.getByRole("checkbox",{name:"extra-a"})).toBeChecked();
 await user.click(dialog.getByRole("button",{name:"清空额外模型"}));
 expect(dialog.getByRole("checkbox",{name:SUB_MODELS[0]})).toBeChecked();
 expect(dialog.getByRole("checkbox",{name:"extra-a"})).not.toBeChecked();
 await user.click(dialog.getByRole("button",{name:"全选额外模型"}));
 await user.click(dialog.getByRole("button",{name:"清空内置模型"}));
 expect(dialog.getByRole("checkbox",{name:SUB_MODELS[0]})).not.toBeChecked();
 expect(dialog.getByRole("checkbox",{name:"extra-b"})).toBeChecked();
 await user.click(dialog.getByRole("button",{name:"保存设置"}));
 expect(save).toHaveBeenCalledExactlyOnceWith(["extra-a","extra-b"]);
});
