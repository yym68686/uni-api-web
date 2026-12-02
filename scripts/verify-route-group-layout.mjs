// Start scripts/frontend-fixture.mjs first. Pass CHROME_BIN for your local Chrome.
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { setTimeout as pause } from 'node:timers/promises';

const origin = 'http://127.0.0.1:'+(process.env.UNI_VISUAL_PORT || 43971);
const profile = await mkdtemp(join(tmpdir(), 'uni-route-layout-'));
const chrome = spawn(process.env.CHROME_BIN || 'google-chrome', ['--headless', '--remote-debugging-port=43972', '--no-first-run', '--user-data-dir='+profile, 'about:blank'], {stdio:'ignore'});
let socket;
async function until(probe, label) {
  for (let i=0; i<150; i++) {
    const result = await probe().catch(() => null);
    if (result) return result;
    await pause(50);
  }
  throw new Error(`Timed out: ${label}`);
}
try {
  const target = await until(async () => (await (await fetch('http://127.0.0.1:43972/json/list')).json()).find(tab=>tab.type==='page'), 'Chrome');
  socket = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise((resolve,reject)=>{ socket.onopen=resolve; socket.onerror=reject; });
  const waiting = new Map();
  let next = 0;
  socket.onmessage = event => {
    const value=JSON.parse(event.data);
    if (!waiting.has(value.id)) return;
    const {resolve,reject}=waiting.get(value.id);
    waiting.delete(value.id);
    if (value.error) reject(new Error(value.error.message));
    else resolve(value.result);
  };
  const command=(method,params={}) => new Promise((resolve,reject)=>{
    const id=++next;
    waiting.set(id,{resolve,reject});
    socket.send(JSON.stringify({id,method,params}));
  });
  const run=async expression=>{
    const value=await command('Runtime.evaluate',{expression,returnByValue:true});
    if(value.exceptionDetails) throw new Error(value.exceptionDetails.exception?.description || value.exceptionDetails.text);
    return value.result.value;
  };
  const click=(selector,text)=>until(()=>run(`(() => {const el = [...document.querySelectorAll(${JSON.stringify(selector)})].find(x => (x.getAttribute('aria-label') || x.textContent.trim()) === ${JSON.stringify(text)} && !x.disabled); if (!el) return false; el.click(); return true;})()`),text);
  const change=(selector,value)=>run(`(() => {const el=document.querySelector(${JSON.stringify(selector)});el.value=${JSON.stringify(value)};el.dispatchEvent(new Event('change',{bubbles:true}));return true;})()`);
  const bounds=()=>run(`(() => {
    const box = e => Array.from(['x','y','width','height'], k => Math.round(e.getBoundingClientRect()[k] * 10)/10);
    const root=document.documentElement, dlg=document.querySelector('.routing-workspace');
    return {toolbar:box(dlg.querySelector('.routing-toolbar')),row:box(dlg.querySelector('.routing-row')),scroll:window.scrollY,
      overflow:root.scrollWidth-root.clientWidth, panels:[...document.querySelectorAll('.routing-management,.routing-workspace,.routing-edit-dialog,.routing-inspect-dialog,.routing-results,.routing-scroll,.routing-feedback,.routing-notice,.routing-read-error')].map(x=>x.scrollWidth-x.clientWidth)};
  })()`);
  const same=(before,after,label)=>{
    assert.deepEqual(after.toolbar,before.toolbar,label+' toolbar moved (document scroll '+before.scroll+' → '+after.scroll+')');
    assert.deepEqual(after.row,before.row,label+' route row moved');
    assert.ok(after.overflow<=1 && after.panels.every(n=>n<=1),label+' horizontal overflow: '+JSON.stringify(after));
  };
  async function receipt(before,width,mode) {
    await click('.routing-edit-dialog button','确认保存');
    same(before,await bounds(),`${width}/${mode} pending`);
    const ended=()=>until(()=>run(`document.querySelector('.routing-notice')?.textContent.includes('已保存并核对')`),'confirmed receipt');
    if(mode==='success') await ended();
    else {
      await until(()=>run(`document.querySelector('.routing-feedback[role=alert]')?.textContent.length > ${mode==='long'?500:3}`),'dialog feedback');
      same(before,await bounds(),`${width}/${mode} outcome`);
      if(mode==='partial'||mode==='uncertain') {
        await click('.routing-edit-dialog button','核对原操作');
        await ended();
      }
    }
    same(before,await bounds(),`${width}/${mode} finish`);
  }
  await command('Page.navigate',{url:origin+'/_audit/session'});
  await until(()=>run(`document.cookie.includes('visual_audit_local=1')`), 'fixture session');
  for (const width of [1280,375,320]) {
    await command('Emulation.setDeviceMetricsOverride',{width,height:850,deviceScaleFactor:1,mobile:false});
    for (const mode of ['success','long','partial','uncertain']) {
      await command('Network.setCookie',{name:'visual_audit_mode',value:mode,url:origin});
      await command('Page.navigate',{url:origin+'/?key-layout='+width+'-'+mode+(mode==='success'?'#view=sources':'#view=api-keys&source=source-1')});
      if(mode==='success') {
        await click('button','管理 华东 A');
        await click('[role=menuitem]','API Key 管理');
        await until(()=>run(`location.hash === '#view=api-keys&source=source-1'`),'same-source Settings shortcut');
      }
      await until(()=>run(`document.querySelectorAll('.routing-model-table tbody tr').length === 35`),'default key model table');
      const keyPick=async id=>{
        if(width>640) await click('.routing-key-option',id==='alternate'?'实验 Keydemo-…5678已停用1 个模型':'演示 Keydemo-…1234已启用35 个模型');
        else await change('.routing-key-select select',id);
        await until(()=>run(`document.querySelectorAll('.routing-model-table tbody tr').length === ${id==='alternate'?1:35}`),'selected Key table');
      };
      if (mode==='success') {
        const keyBounds=await bounds();
        await keyPick('alternate');
        assert.ok((await bounds()).panels.every(n=>n<=1),'key view overflow at '+width);
        await keyPick('fixture-key');
        await click('.routing-scroll button','查看分组 claude-fable-5-2default（claude-fable-5-2）');
        await until(()=>run(`document.querySelector('.routing-inspect-order')?.children.length===2`),'read-only group detail');
        same(keyBounds,await bounds(),`${width} group inspection`);
        await click('.routing-inspect-dialog button','完成');
        await command('Network.setCookie',{name:'visual_audit_mode',value:'read-error',url:origin});
        await click('.routing-toolbar button','刷新配置');
        same(keyBounds,await bounds(),`${width} refresh pending`);
        await click('.routing-notice button','配置读取失败 · 查看详情');
        await until(()=>run(`document.querySelector('.routing-read-error')?.textContent.length>500`),'long refresh error');
        same(keyBounds,await bounds(),`${width} refresh failure`);
        await click('.routing-inspect-dialog button','关闭详情');
        await command('Network.setCookie',{name:'visual_audit_mode',value:'success',url:origin});
        await click('.routing-toolbar button','刷新配置');
        await until(()=>run(`document.querySelector('.routing-notice')?.textContent.includes('在线配置')`),'refresh recovery');
        same(keyBounds,await bounds(),`${width} refresh recovery`);
      }
      await keyPick('alternate');
      const keyBefore=await bounds();
      await click('.routing-detail-header button','恢复启用');
      same(keyBefore,await bounds(),`${width}/${mode} Key dialog`);
      await receipt(keyBefore,width,mode);
      if (mode==='success') {
        await click('.routing-toolbar button','查看此 Key 的分组');
        await until(()=>run(`location.hash === '#view=route-groups&source=source-1&key=alternate' && document.querySelectorAll('.routing-group-name').length === 1 && document.querySelector('.routing-group-name').textContent === '实验分组'`),'same-source and Key-filtered shortcut');
        await change('.routing-page-heading select','source-2');
        await until(()=>run(`location.hash.endsWith('source-2') && [...document.querySelectorAll('.routing-group-name')].some(x=>x.textContent==='备用来源分组')`),'source B, distinct directory');
        await change('.routing-group-filters select','gemini-4-hydrogen');
        await until(()=>run(`document.querySelectorAll('.routing-page-directory .routing-row').length === 1`),'model filter for source B');
        await change('.routing-page-heading select','source-1');
        await until(()=>run(`document.querySelectorAll('.routing-page-directory .routing-row').length === 36`),'source filter resets model');
      } else {
        await command('Page.navigate',{url:origin+'/?layout='+width+'-'+mode+'#view=route-groups&source=source-1'});
      }
      await until(()=>run(`document.querySelector('.routing-row')?.textContent.includes('default')`),'old route');
      await pause(150);
      const before=await bounds();
      if (mode==='success') {
        await command('Network.setCookie',{name:'visual_audit_mode',value:'read-error',url:origin});
        await click('.routing-toolbar button','刷新配置');
        await click('.routing-notice button','配置读取失败 · 查看详情');
        await until(()=>run(`document.querySelector('.routing-read-error')?.textContent.length>500`),'long group refresh error');
        same(before,await bounds(),`${width} groups refresh failure`);
        await click('.routing-inspect-dialog button','关闭详情');
        await command('Network.setCookie',{name:'visual_audit_mode',value:'success',url:origin});
        await click('.routing-toolbar button','刷新配置');
        await until(()=>run(`document.querySelector('.routing-notice')?.textContent.includes('在线配置')`),'groups refresh recovery');
        same(before,await bounds(),`${width} groups refresh recovery`);
      }
      await click('.routing-row button','编辑渠道顺序');
      await pause(150);
      same(before,await bounds(),`${width}/${mode} initial`);
      await receipt(before,width,mode);
      console.log(`PASS ${width}px ${mode}`);
    }
  }
} finally {
  socket?.close();
  if(chrome.pid && chrome.exitCode===null) {
    await Promise.race([new Promise(resolve=>{chrome.once('exit',resolve);chrome.kill();}),pause(1500)]);
  }
  await rm(profile,{recursive:true,force:true});
}
