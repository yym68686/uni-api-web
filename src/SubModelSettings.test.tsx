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

const group = { account_id:"site", account:"want2024", group_id:16,name:"国模", can_check:true, models:["vendor/a","example-tts"],added:["vendor/a"],source:"key plaza",refreshed_at:100, failed:false };
function openDirectory(groupData=[group],fail=false){
 const writes:{path:string; body:any}[]=[];
 vi.stubGlobal("fetch",vi.fn(async (url:string,init?:RequestInit)=>{
  if(init?.method==="POST"){
   writes.push({path:url,body:JSON.parse(String(init.body))});
   if(fail)return new Response("目录已变化",{status:409});
   return Response.json({updated:1,failed:0});
  }
  return Response.json({groups:groupData,custom:{}});
 }));
 const user=userEvent.setup(),save=vi.fn(),onQueued=vi.fn();
 render(<SubModelSettings models={[SUB_MODELS[0],"old-selection"]} extraModels={["other-site-id"]} directory={{account:"",search:"want2024",unavailable:true,onQueued}} onSave={save}/>);
 return {user,writes,save,onQueued};
}
it("refreshes group metadata independently and never expands the selection or probes",async()=>{
 const {user,writes,save}=openDirectory();
 await user.click(screen.getByLabelText("检测模型设置"));
 expect(await screen.findByLabelText("vendor/a")).not.toBeChecked();
 expect(screen.getByLabelText("example-tts")).toBeDisabled();
 await user.selectOptions(screen.getByLabelText("目录分组"),"16");
 await user.click(screen.getByText("刷新目录"));
 expect(await screen.findByText(/更新 1 个分组/)).toBeVisible();
 expect(writes).toEqual([{path:expect.stringMatching(/accounts\/site\/model-catalog$/),body:{group_id:16}}]);
 await user.click(screen.getByLabelText("vendor/a"));
 await user.selectOptions(screen.getByLabelText("模型来源"),"all");
 await user.type(screen.getByLabelText("搜索模型"),"other-site");
 expect(screen.getByLabelText("other-site-id")).not.toBeChecked();
 await user.click(screen.getByText("保存设置"));
 expect(save).toHaveBeenCalledWith([SUB_MODELS[0],"vendor/a","old-selection"]);
});
it("previews exactly the per-group additions, omits stale, disabled and nontext entries and requires confirmation",async()=>{
 const {user,writes,onQueued}=openDirectory([group,{...group,group_id:17,failed:true},{...group,group_id:18,can_check:false},{...group,group_id:19,models:["b","c"],added:["b","example-tts"]}]);
 await user.click(screen.getByLabelText("检测模型设置"));
 await screen.findByLabelText("vendor/a");
 await user.selectOptions(screen.getByLabelText("分组检测范围"),"added");
 await user.click(screen.getByText("预览分组检测"));
 expect(screen.getByText(/2 个分组 · 2 个模型 · 预计 2 次基础请求/)).toBeVisible();
 expect(writes).toEqual([]);
 await user.click(screen.getByText("确认提交分组检测"));
 expect(await screen.findByText(/已提交，请在渠道管理/)).toBeVisible();
 expect(onQueued).toHaveBeenCalledOnce();
 expect(writes[0].body).toEqual({directory_mode:"added",targets:[{account_id:"site",group_id:16,models:["vendor/a"]},{account_id:"site",group_id:19,models:["b"]}]});
});
it("does not resubmit when a group changed after preview",async()=>{
 const {user,writes,onQueued}=openDirectory([group],true);
 await user.click(screen.getByLabelText("检测模型设置"));
 await screen.findByLabelText("vendor/a");
 await user.selectOptions(screen.getByLabelText("分组检测范围"),"upstream");
 await user.click(screen.getByText("预览分组检测"));
 await user.click(screen.getByText("确认提交分组检测"));
 expect(await screen.findByRole("alert")).toHaveTextContent("核对任务状态");
 expect(writes).toHaveLength(1);
 expect(onQueued).not.toHaveBeenCalled();
});
it("saves manual protocol choices only on explicit save and without selecting the model",async()=>{
 const {user,writes,save}=openDirectory();
 await user.click(screen.getByLabelText("检测模型设置"));
 await screen.findByLabelText("vendor/a");
 await user.type(screen.getByLabelText("手动模型 ID"),"vendor/new");
 await user.selectOptions(screen.getByLabelText("检测协议"),"chat");
 await user.click(screen.getByText("添加或更新"));
 expect(screen.getByLabelText("vendor/new")).not.toBeChecked();
 expect(writes).toHaveLength(0);
 await user.click(screen.getByText("保存设置"));
 expect(writes[0].body).toEqual({models:{"vendor/new":"chat"}});
 expect(save).toHaveBeenCalledWith([SUB_MODELS[0],"old-selection"]);
});
