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
  const bounds=()=>run(`(() => {
    const box = e => Array.from(['x','y','width','height'], k => Math.round(e.getBoundingClientRect()[k] * 10)/10);
    const root=document.documentElement, dlg=document.querySelector('.routing-dialog');
    return {toolbar:box(dlg.querySelector('.routing-toolbar')),row:box(dlg.querySelector('.routing-row')),
      overflow:root.scrollWidth-root.clientWidth, panels:[...document.querySelectorAll('.routing-dialog,.routing-edit-dialog,.routing-results,.routing-feedback')].map(x=>x.scrollWidth-x.clientWidth)};
  })()`);
  const same=(before,after,label)=>{
    assert.deepEqual(after.toolbar,before.toolbar,label+' toolbar moved');
    assert.deepEqual(after.row,before.row,label+' route row moved');
    assert.ok(after.overflow<=1 && after.panels.every(n=>n<=1),label+' horizontal overflow: '+JSON.stringify(after));
  };
  await command('Page.navigate',{url:origin+'/_audit/session'});
  await until(()=>run(`document.cookie.includes('visual_audit_local=1')`), 'fixture session');
  for (const width of [1280,375]) {
    await command('Emulation.setDeviceMetricsOverride',{width,height:850,deviceScaleFactor:1,mobile:false});
    for (const mode of ['success','long','partial','uncertain']) {
      await command('Network.setCookie',{name:'visual_audit_mode',value:mode,url:origin});
      await command('Page.navigate',{url:origin+'/?layout='+width+'-'+mode+'#view=sources'});
      await click('button','管理 华东 A');
      await click('[role=menuitem]','调用 API Key 与路由分组');
      await click('.routing-toolbar button','路由分组');
      await until(()=>run(`document.querySelector('.routing-row')?.textContent.includes('default')`),'old route');
      await pause(150);
      const before=await bounds();
      await click('.routing-row button','编辑渠道顺序');
      await pause(150);
      same(before,await bounds(),`${width}/${mode} initial`);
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
