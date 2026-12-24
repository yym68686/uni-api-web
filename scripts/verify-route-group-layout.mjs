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
  const runScope = Date.now().toString(36);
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
  const click=(selector,text)=>until(()=>run(`(() => {const el = [...document.querySelectorAll(${JSON.stringify(selector)})].find(x => (x.getAttribute('aria-label') || x.textContent.trim()) === ${JSON.stringify(text)} && !x.disabled); if (!el) return false; el.focus({preventScroll:true}); el.click(); return true;})()`),text);
  const keyAction=async (key, action) => {
    await click('.routing-keys-table button',`${key} 的操作`);
    await click('.routing-keys-table [role=menuitem]',action);
  };
  const change=(selector,value)=>run(`(() => {
    const el=document.querySelector(${JSON.stringify(selector)});
    Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el),'value').set.call(el,${JSON.stringify(value)});
    el.dispatchEvent(new Event(el instanceof HTMLInputElement ? 'input' : 'change',{bubbles:true}));
    return true;
  })()`);
  const bounds=()=>run(`(() => {
    const box = e => Array.from(['x','y','width','height'], k => Math.round(e.getBoundingClientRect()[k] * 10)/10);
    const root=document.documentElement, dlg=document.querySelector('.routing-flat-page');
    return {toolbar:box(dlg.querySelector('.routing-toolbar')),row:box(dlg.querySelector('.routing-row')),scroll:window.scrollY,
      overflow:root.scrollWidth-root.clientWidth, panels:[...document.querySelectorAll('.routing-management,.routing-workspace,.routing-edit-dialog,.routing-inspect-dialog,.routing-results,.routing-scroll,.routing-feedback,.routing-notice,.routing-read-error,.routing-inline-message')].map(x=>x.scrollWidth-x.clientWidth)};
  })()`);
  const same=(before,after,label)=>{
    assert.deepEqual(after.toolbar,before.toolbar,label+' toolbar moved (document scroll '+before.scroll+' → '+after.scroll+')');
    assert.deepEqual(after.row,before.row,label+' route row moved');
    assert.ok(after.overflow<=1 && after.panels.every(n=>n<=1),label+' horizontal overflow: '+JSON.stringify(after));
  };
  // Exercise the real site-channel add form and its background receipt, not
  // the separate group attachment picker.
  await command('Network.enable');
  await command('Page.navigate',{url:origin+'/_audit/session'});
  await until(()=>run(`document.cookie.includes('visual_audit_local=1')`),'fixture session');
  if (process.argv.includes('--capability-progress-only')) {
    for (const width of [1280,375,320]) {
      await command('Emulation.setDeviceMetricsOverride',{width,height:850,deviceScaleFactor:1,mobile:false});
      const stage = value => command('Network.setCookie',{name:'visual_probe_stage',value,url:origin});
      await stage('probing');
      await command('Page.navigate',{url:origin+'/?probe-layout='+width+'#view=sub2api'});
      await click('button','站点账号');
      await until(()=>run(`document.querySelector('.sub-account-progress')?.textContent.includes('检测中')`),'base model status');
      await click('.sub-account-status-slot button','模型 19/20');
      const diagnosticHas = text => run(`document.querySelector('.account-diagnostic')?.textContent.includes(${JSON.stringify(text)})`);
      await until(()=>diagnosticHas('当前模型检测档位：30 RPM · 2 并发'),'initial model scheduling limit');
      assert.ok(await diagnosticHas('上游声明：99999 并发'));
      const probeBounds=()=>run(`(() => {
        const box = e => ['x','y','width','height'].map(k=>Math.round(e.getBoundingClientRect()[k]*10)/10);
        const toolbar=document.querySelector('[aria-label="管理视图"]');
        const row=document.querySelector('.sub-account');
        return toolbar && row && {toolbar:box(toolbar),row:box(row),overflow:document.documentElement.scrollWidth-document.documentElement.clientWidth,
          panels:[...document.querySelectorAll('.account-diagnostic')].map(e=>e.scrollWidth-e.clientWidth)};
      })()`);
      const before=await until(probeBounds,'site layout');
      await stage('capabilities');
      await until(()=>run(`document.querySelector('.account-diagnostic')?.textContent.includes('工具调用：1 个分组检测中')`),'separate capability progress');
      assert.ok(await diagnosticHas('当前模型检测档位：120 RPM · 4 并发'));
      same(before,await probeBounds(),width+' capability progress');
      for (const [value,label] of [['partial','已同步'],['failure','同步失败'],['success','已同步']]) {
        await stage(value);
        await command('Page.reload');
        await click('button','站点账号');
        await until(()=>run(`document.querySelector('.sub-account-progress')?.textContent.includes(${JSON.stringify(label)})`),value+' status');
        const beforeDialog=await until(probeBounds,'settled site layout');
        await click('.sub-account-status-slot button',value==='success'?'模型 19/20':'查看状态');
        await until(()=>run(`document.querySelector('.account-diagnostic')?.textContent.includes(${JSON.stringify(value==='success'?'模型进度':'模拟网关错误')})`),value+' diagnostic');
        same(beforeDialog,await probeBounds(),width+' '+value+' dialog');
      }
      console.log(`PASS ${width}px capability progress, success, partial, failure`);
    }
  } else if (process.argv.includes('--optimization-only')) {
    for (const width of [1280,375,320]) for (const mode of ['success','long','partial','uncertain']) {
      await command('Emulation.setDeviceMetricsOverride',{width,height:850,deviceScaleFactor:1,mobile:false});
      await command('Network.setCookie',{name:'visual_audit_mode',value:mode,url:origin});
      await command('Network.setCookie',{name:'visual_audit_route_scope',value:`${runScope}-optimization-${width}-${mode}`,url:origin});
      await command('Page.navigate',{url:origin+'/?optimization-layout='+width+'-'+mode+'#view=sub2api'});
      const optimizationBounds = () => run(`(() => {
        const box = e => ['x','y','width','height'].map(k=>Math.round(e.getBoundingClientRect()[k]*10)/10);
        const toolbar = document.querySelector('.management-toolbar'), row = document.querySelector('.sub-table tbody tr');
        const root = document.documentElement, dialog = document.querySelector('.channel-optimization-dialog');
        return toolbar && row && {toolbar:box(toolbar),row:box(row),scroll:window.scrollY,
          overflow:root.scrollWidth-root.clientWidth, panels:[...document.querySelectorAll('.channel-optimization-dialog,.channel-optimization-body,.optimization-receipt')].map(e=>e.scrollWidth-e.clientWidth),
          footer:dialog ? box(dialog.querySelector('footer')) : null,
          binding:dialog?.querySelector('.optimization-binding') && box(dialog.querySelector('.optimization-binding'))};
      })()`);
      const before = await until(optimizationBounds,'management fixture row');
      if (width < 1100) await run(`document.querySelector('.secondary-actions').open = true`);
      await click('.management-toolbar button','优化渠道模型');
      await until(()=>run(`[...document.querySelectorAll('.optimization-events label')].some(label => {
        if (!label.textContent.includes('首次接入新渠道')) return false;
        label.querySelector('input').click(); return true;
      })`),'enable first imports');
      const selector = '.optimization-destination select';
      await until(()=>run(`document.querySelector('${selector}')?.options.length > 1`),'destinations');
      const value = await run(`document.querySelector('${selector}').options[1].value`);
      await change(selector,value);
      await click('.optimization-selection input','选择全部优化变更');
      const preview = await optimizationBounds();
      await click('.channel-optimization-dialog button','一键应用优化');
      same(before,await optimizationBounds(),`${width}/optimization/${mode} pending`);
      const outcome = mode==='success' ? '已应用' : mode==='partial' ? '已跳过：站点限流' : '本批次优化未确认';
      await until(()=>run(`document.querySelector('.channel-optimization-dialog')?.textContent.includes(${JSON.stringify(outcome)}) && [...document.querySelectorAll('.channel-optimization-dialog footer button')].some(el=>el.textContent.trim()==='完成')`),outcome);
      const settled = await optimizationBounds();
      same(before,settled,`${width}/optimization/${mode} finish`);
      assert.deepEqual(settled.footer,preview.footer,'optimization footer moved');
      assert.deepEqual(settled.binding,preview.binding,'optimization result moved the row');
      if (mode==='long') {
        const wraps = await run(`(() => {const receipt=document.querySelector('.optimization-receipt'); return receipt.scrollHeight>receipt.clientHeight && receipt.scrollWidth===receipt.clientWidth})()`);
        assert.ok(wraps,'long error must wrap and scroll inside the receipt');
      }
      await click('.channel-optimization-dialog footer button','完成');
      console.log(`PASS ${width}px channel optimization ${mode}`);
    }
  } else {
  const keyEditorOnly = process.argv.includes('--key-editor-only');
  const orderOnly = process.argv.includes('--order-only');
  if (!keyEditorOnly && !orderOnly) for (const width of [1280,375,320]) for (const mode of ['success','long','partial','uncertain']) {
    await command('Emulation.setDeviceMetricsOverride',{width,height:850,deviceScaleFactor:1,mobile:false});
    await command('Network.setCookie',{name:'visual_audit_mode',value:mode,url:origin});
    await command('Network.setCookie',{name:'visual_audit_route_scope',value:`${runScope}-import-${width}-${mode}`,url:origin});
    await command('Page.navigate',{url:origin+'/?import-layout='+width+'-'+mode+'#view=sub2api'});
    const tableBounds = () => run(`(() => {
      const box=node=>['x','y','width','height'].map(key=>Math.round(node.getBoundingClientRect()[key]*10)/10);
      const toolbar=document.querySelector('.management-toolbar'), row=[...document.querySelectorAll('.sub-table tbody tr')].find(row=>row.textContent.includes('接入流程验证渠道'));
      const root=document.documentElement;
      return toolbar && row && {toolbar:box(toolbar),row:box(row),scroll:scrollY,overflow:root.scrollWidth-root.clientWidth,
        panels:[...document.querySelectorAll('.receipt-diagnostic,.channel-add-receipt')].map(node=>node.scrollWidth-node.clientWidth)};
    })()`);
    const before=await until(tableBounds,'site import fixture row');
    await until(()=>run(`(() => {
      const row=[...document.querySelectorAll('.sub-table tbody tr')].find(row=>row.textContent.includes('接入流程验证渠道'));
      const button=[...row.querySelectorAll('button')].find(button=>button.textContent.trim()==='添加到渠道' && !button.disabled);
      if (!button) return false;
      button.click();
      return true;
    })()`),'open site channel form');
    const position='select[aria-label="渠道添加位置"]';
    await until(()=>run(`!!document.querySelector('.sub-import-dialog ${position} option[value="2"]')`),'request position from internal channels');
    await change(position,'2');
    await click('.sub-import-dialog button[type=submit]','添加到渠道');
    await until(()=>run(`document.querySelector('.channel-add-receipt')?.textContent.includes('正在后台添加')`),'pending background receipt');
    same(before,await tableBounds(),`${width}/channel import/${mode} pending`);
    if (mode==='success') {
      await until(()=>run(`document.querySelector('.channel-add-receipt')?.textContent.includes('已临时添加至第 2 位')`),'confirmed channel addition');
    } else {
      await click('.channel-add-receipt button','查看回执');
      const description=await until(()=>run(`document.querySelector('.receipt-diagnostic p')?.textContent`),'channel import diagnostic');
      assert.ok(description.includes(mode==='partial'?'已添加，但需要核对':mode==='uncertain'?'结果未确认':'添加失败'));
      if (mode==='long'||mode==='partial') assert.ok(description.length>500);
      same(before,await tableBounds(),`${width}/channel import/${mode} diagnostic`);
      await click('[role=dialog] button','关闭回执');
    }
    same(before,await tableBounds(),`${width}/channel import/${mode} finish`);
    console.log(`PASS ${width}px site channel addition ${mode}`);
  }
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
    if (!keyEditorOnly) {
    await command('Network.setCookie',{name:'visual_audit_mode',value:'success',url:origin});
    await command('Network.setCookie',{name:'visual_audit_route_scope',value:`${runScope}-${width}-observation`,url:origin});
    await command('Page.navigate',{url:origin+'/?observation-layout='+width+'#view=channels&scope=1'});
    const keySelect = 'select[aria-label="API key 筛选"]';
    const groupSelect = 'select[aria-label="分组筛选"]';
    const readObservation = () => run(`(() => {
      const key = document.querySelector(${JSON.stringify(keySelect)}), group = document.querySelector(${JSON.stringify(groupSelect)});
      const heading = document.querySelector('.channel-browser .workbench-heading'), result = document.querySelector('.channel-browser .table-scroll');
      return key && group && heading && {key:key.value,group:group.value,options:group.options.length,
        keyCount:document.querySelectorAll(${JSON.stringify(keySelect)}).length,groupCount:document.querySelectorAll(${JSON.stringify(groupSelect)}).length,
        headingY:heading.getBoundingClientRect().y, headingHeight:heading.getBoundingClientRect().height,
        tableY:result?.getBoundingClientRect().y, overflow:document.documentElement.scrollWidth-document.documentElement.clientWidth};
    })()`);
    const observationBefore = await until(async()=>{const state=await readObservation();return state?.options===109 && state.tableY!=null && state;},'all sources with unfiltered observation groups');
    await run(`document.querySelector('.channel-filter-disclosure').open = true`);
    await change(keySelect,'source-1::fixture-key');
    await until(async()=>{const state=await readObservation();return state?.options===36 && state.tableY!=null && state;},'only groups assigned to fixture Key');
    await change(groupSelect,JSON.stringify(['source-1','audit-default-0']));
    const selectedObservation = await until(async()=>{const state=await readObservation();return state?.group && state.tableY!=null && state;},'filtered group channels');
    assert.equal(selectedObservation.key,'source-1::fixture-key');
    assert.equal(selectedObservation.keyCount,1);
    assert.equal(selectedObservation.groupCount,1);
    assert.equal(selectedObservation.headingY,observationBefore.headingY);
    assert.equal(selectedObservation.headingHeight,observationBefore.headingHeight);
    assert.equal(selectedObservation.tableY,observationBefore.tableY);
    assert.ok(selectedObservation.overflow<=1,`${width}px observation overflow`);
    await change(keySelect,'source-2::alternate');
    await until(async()=>{const state=await readObservation();return state?.options===2 && state.group==='' && state;},'switching sources through the Key selector');
    await change(keySelect,'');
    await until(async()=>{const state=await readObservation();return state?.options===109 && state.key==='' && state;},'restored observation groups');
    console.log(`PASS ${width}px Key and group observation filters`);
    for (const mode of ['success','long','partial','uncertain']) {
      await command('Network.setCookie',{name:'visual_audit_mode',value:mode,url:origin});
      await command('Network.setCookie',{name:'visual_audit_route_scope',value:`${runScope}-order-${width}-${mode}`,url:origin});
      const params = new URLSearchParams({view:'channels',scope:'1',routeGroup:JSON.stringify(['source-1','audit-default-0'])});
      await command('Page.navigate',{url:origin+'/?order-layout='+width+'-'+mode+'#'+params});
      const order = await until(()=>run(`(() => {
        const rows=[...document.querySelectorAll('.observation-table tbody .channel-link')];
        return rows.length===3 && rows.map(row=>row.getAttribute('aria-label'));
      })()`),'three observable group members');
      const enterOrder = async () => {
        if (!await run(`!!document.querySelector('.workbench-tools .route-edit-trigger')`)) {
          await run(`document.querySelector('.channel-filter-disclosure').open = true`);
          await run(`[...document.querySelectorAll('.channel-filter-disclosure .workbench-tabs button')].find(button=>button.textContent.trim()==='工具').click()`);
        }
        await click('.route-edit-trigger','调整顺序');
        assert.equal(await run(`document.querySelectorAll('[role=dialog]').length`),0);
      };
      const coordinates = () => run(`(() => {
        const [first,second] = [...document.querySelectorAll('.observation-table .route-grip')].map(node=>node.getBoundingClientRect());
        return {x: Math.round(first.x+first.width/2),from:Math.round(first.y+first.height/2),to:Math.round(second.y+second.height/2+6)};
      })()`);
      const labels = () => run(`[...document.querySelectorAll('.observation-table tbody .channel-link')].map(row=>row.getAttribute('aria-label'))`);
      async function dragFirst() {
        const {x,from,to} = await coordinates();
        await command('Input.dispatchMouseEvent',{type:'mousePressed',x,y:from,button:'left',buttons:1,clickCount:1});
        await command('Input.dispatchMouseEvent',{type:'mouseMoved',x,y:to,button:'left',buttons:1});
        await until(()=>run(`document.querySelector('.observation-table tr[data-route-drop=after]') !== null`),'row drag target');
        await command('Input.dispatchMouseEvent',{type:'mouseReleased',x,y:to,button:'left',buttons:0,clickCount:1});
        await until(async()=> (await labels())[0]===order[1],'first two channels reordered in the table');
      }
      if (mode==='success') {
        await enterOrder();
        await dragFirst();
        await click('.route-editor-actions button','取消调整');
        assert.deepEqual(await labels(),order);
        await enterOrder();
        assert.equal(await run(`document.querySelector('.observation-table .route-pin').disabled`),true);
        await run(`[...document.querySelectorAll('.observation-table .route-grip')].at(-1).focus()`);
        await command('Input.dispatchKeyEvent',{type:'rawKeyDown',key:'Home',code:'Home',windowsVirtualKeyCode:36});
        await command('Input.dispatchKeyEvent',{type:'keyUp',key:'Home',code:'Home',windowsVirtualKeyCode:36});
        await until(async()=> (await labels())[0]===order[2],'Home pins the last channel');
        await click('.route-editor-actions button','取消调整');
        assert.deepEqual(await labels(),order);
      }
      await enterOrder();
      await run(`document.querySelectorAll('.observation-table .route-pin')[1].click()`);
      await until(async()=> (await labels())[0]===order[1],'pin button puts a channel first');
      await until(()=>run(`document.activeElement === document.querySelector('.observation-table .route-grip')`),'focus follows the pinned channel');
      assert.equal(await run(`document.querySelector('.observation-table .route-pin').disabled`),true);
      const orderBounds = () => run(`(() => {
        const box = node => ['x','y','width','height'].map(key=>Math.round(node.getBoundingClientRect()[key]*10)/10);
        const root=document.documentElement;
        return {toolbar:box(document.querySelector('.workbench-heading')),
          row:box(document.querySelector('.observation-table tbody tr')),
          overflow:root.scrollWidth-root.clientWidth,
          panels:[...document.querySelectorAll('.route-order-feedback')].map(panel=>panel.scrollWidth-panel.clientWidth)};
      })()`);
      const before = await orderBounds();
      await click('.route-editor-actions button','应用分组顺序');
      await click('[role=dialog] button','确认应用');
      same(before,await orderBounds(),`${width}/group order/${mode} pending`);
      if (mode!=='success') {
        await until(()=>run(`document.querySelector('.route-order-feedback')?.textContent.trim().length > ${mode==='long'?500:4}
          && document.querySelector('[role=dialog] h2').textContent !== '切换到分组固定顺序'`),'group order problem');
        same(before,await orderBounds(),`${width}/group order/${mode} outcome`);
        if (mode==='long') {
          await click('.compact-dialog-footer button','关闭');
          assert.deepEqual(await labels(),[order[1],order[0],order[2]]);
          await click('.route-editor-actions button','取消调整');
          assert.deepEqual(await labels(),order);
        } else await click('.compact-dialog-footer button','核对原操作');
      }
      if (mode!=='long') {
        await until(()=>run(`document.querySelector('.route-order-toast')?.textContent.includes('已保存')`),'group order saved');
        same(before,await orderBounds(),`${width}/group order/${mode} finish`);
        await click('.route-editor-actions button','完成调整');
        assert.deepEqual(await labels(),[order[1],order[0],order[2]]);
      }
      console.log(`PASS ${width}px in-table group ordering (${mode})`);
    }
    {
      await command('Network.setCookie',{name:'visual_audit_mode',value:'success',url:origin});
      await command('Network.setCookie',{name:'visual_audit_route_scope',value:`${runScope}-${width}-order-pages`,url:origin});
      const params = new URLSearchParams({view:'channels',scope:'1',routeGroup:JSON.stringify(['source-1','audit-default-0'])});
      await command('Page.navigate',{url:origin+'/?order-pages#'+params});
      const firstChannel = () => run(`document.querySelector('.observation-table tbody .channel-link')?.getAttribute('aria-label')`);
      const initialFirst = await until(firstChannel,'first channel on page 1');
      await run(`document.querySelector('.channel-filter-disclosure').open = true;
        [...document.querySelectorAll('.channel-filter-disclosure .workbench-tabs button')].find(button=>button.textContent.trim()==='工具').click()`);
      await click('.route-edit-trigger','调整顺序');
      await click('.pagination button','下一页');
      const slot = 10;
      const row = `.observation-table tbody tr:nth-child(${slot + 1})`;
      const target = await until(()=>run(`document.querySelector('${row} .channel-link')?.getAttribute('aria-label')`),'channel on page 2');
      const position = () => run(`(() => {
        const region = document.querySelector('[aria-label="渠道观测表"]');
        return {scroll: window.scrollY, top: region.scrollTop, left: region.scrollLeft, page: document.querySelector('.pagination > span').textContent.trim()};
      })()`);
      await run(`document.querySelector('${row} .route-pin').scrollIntoView({block:'center'})`);
      const before = await position();
      assert.ok(before.scroll > 0, 'must test while scrolled');
      const point = await run(`(() => {
        const r = document.querySelector('${row} .route-pin').getBoundingClientRect();
        return {x:r.x + r.width/2, y:r.y + r.height/2};
      })()`);
      for (const [type,buttons] of [['mousePressed',1],['mouseReleased',0]]) {
        await command('Input.dispatchMouseEvent',{type,...point,button:'left',buttons,clickCount:1});
      }
      await until(()=>run(`document.activeElement === document.querySelector('${row} .route-grip')
        && ![...document.querySelectorAll('.observation-table .channel-link')].some(el=>el.getAttribute('aria-label') === ${JSON.stringify(target)})`),'pinning keeps focus on the same row slot');
      assert.deepEqual(await position(),before,'pinning must keep page and scroll position');
      await click('.pagination button','上一页');
      assert.equal(await firstChannel(),target,'pinned channel becomes first on page 1');
      assert.notEqual(target,initialFirst);
      await click('.route-editor-actions button','取消调整');
      assert.equal(await firstChannel(),initialFirst);
      console.log(`PASS ${width}px pinning keeps page 2 and scroll position`);
    }
    }
    if (!orderOnly) for (const mode of ['success','long','partial','uncertain']) {
      await command('Network.setCookie',{name:'visual_audit_mode',value:mode,url:origin});
      await command('Network.setCookie',{name:'visual_audit_route_scope',value:`${runScope}-alias-${width}-${mode}`,url:origin});
      await command('Page.navigate',{url:origin+'/?alias-layout='+width+'-'+mode+'#view=api-keys&source=source-1'});
      await until(()=>run("document.querySelectorAll('.routing-keys-table tbody tr').length===2"),'key directory');
      const before = await bounds();
      await keyAction('演示 Key','编辑');
      const picker = '.routing-group-picker[aria-label="gpt-6.2-astra 的路由分组"]';
      const modelBounds = () => run(`[...document.querySelectorAll('.routing-key-editor-tools,.routing-model-table thead,.routing-model-table tr:has(${picker}),.routing-key-editor .compact-dialog-footer')].map(e=>{const r=e.getBoundingClientRect();return [r.x,r.y,r.width,r.height]})`);
      await until(()=>run(`document.querySelector('${picker}')?.value==='audit-default-0'`),'group trigger');
      const stable = await modelBounds();
      await click('.routing-group-picker','gpt-6.2-astra 的路由分组');
      await until(()=>run("!!document.querySelector('.routing-picker-dialog input')"),'search box');
      same(before,await bounds(),`${width}/${mode} open group search`);
      await change('.routing-picker-dialog input','gpt-6.2-sol');
      await click('.routing-picker-body button','gpt-6.2-sol · 来源 Key：演示 Key');
      same(before,await bounds(),`${width}/${mode} confirm cross-model target`);
      await click('.routing-picker-dialog button','确认切换');
      await until(()=>run("document.querySelector('.routing-inline-message')?.textContent.includes('正在保存')"),'assignment pending');
      assert.deepEqual(await modelBounds(),stable);
      same(before,await bounds(),`${width}/${mode} pending assignment`);
      if (mode!=='success') {
        await until(()=>run(`document.querySelector('.routing-inline-message[role=alert]')?.textContent.length > ${mode==='long'?500:3}`),'assignment feedback');
        assert.equal(await run(`document.querySelector('${picker}').value`),'audit-default-0');
        assert.deepEqual(await modelBounds(),stable);
        same(before,await bounds(),`${width}/${mode} assignment response`);
        if (mode!=='long') await click('.routing-key-editor-receipt button','核对原操作');
      }
      if (mode!=='long') await until(()=>run(`document.querySelector('${picker}').value==='audit-default-1'`),'confirmed shared group');
      assert.deepEqual(await modelBounds(),stable);
      same(before,await bounds(),`${width}/${mode} assignment settled`);
      console.log(`PASS ${width}px shared model group ${mode}`);
    }
    if (!orderOnly) for (const mode of ['success','long','partial','uncertain']) {
      await command('Network.setCookie',{name:'visual_audit_mode',value:mode,url:origin});
      await command('Network.setCookie',{name:'visual_audit_route_scope',value:`${runScope}-${width}-${mode}`,url:origin});
      await command('Page.navigate',{url:origin+'/?key-layout='+width+'-'+mode+(mode==='success'?'#view=sources':'#view=api-keys&source=source-1')});
      if(mode==='success') {
        await click('button','管理 华东 A');
        await click('[role=menuitem]','API Key 管理');
        await until(()=>run(`location.hash === '#view=api-keys&source=source-1'`),'same-source Settings shortcut');
      }
      await until(()=>run(`document.querySelectorAll('.routing-keys-table tbody tr').length === 2`),'flat Key table');
      const model = 'gpt-6.2-astra';
      const groupMenu = `select[aria-label="${model} 的路由分组"]`;
      const checkbox = `input[aria-label="对外开放 ${model}"]`;
      const modelBounds = () => run(`[...document.querySelectorAll('.routing-key-editor-tools,.routing-model-table thead,.routing-model-table tr:has(${checkbox}),.routing-key-editor .compact-dialog-footer')]
        .map(node=>{const rect=node.getBoundingClientRect();return [rect.x,rect.y,rect.width,rect.height]})`);
      const inlineBefore = await bounds();
      await keyAction('演示 Key','编辑');
      await until(()=>run(`document.querySelector('${checkbox}')?.checked`),'checked model in Key editor');
      assert.match(await run(`document.querySelector('${groupMenu}').selectedOptions[0]?.textContent`),/^gpt-6\.2-astra · 来源 Key：演示 Key$/);
      const stable = await modelBounds();
      await click('.routing-model-table input',`对外开放 ${model}`);
      await until(()=>run(`document.querySelector('.routing-inline-message').textContent === '正在保存…'`),'awaiting model mutation');
      assert.ok(await run(`(() => {
        const dlg=document.querySelector('.routing-key-editor');
        const enabled=text=>[...dlg.querySelectorAll('button')].some(button=>(button.getAttribute('aria-label') || button.textContent.trim())===text && !button.disabled);
        return [...dlg.querySelectorAll('input[type=checkbox]')].filter(box=>!box.disabled).length===34
          && !dlg.querySelector('${groupMenu}').disabled && ['关闭','完成','查看此 Key 的分组','查看分组 gpt-6.2-astra'].every(enabled);
      })()`),'only the submitted checkbox may be disabled');
      assert.deepEqual(await modelBounds(),stable);
      same(inlineBefore,await bounds(),`${width}/${mode} pending model update`);
      if (mode !== 'success') {
        await until(()=>run(`document.querySelector('.routing-inline-message[role=alert]')?.textContent.length > ${mode==='long'?500:3}`),'model update feedback');
        assert.ok(await run(`document.querySelector('${checkbox}').checked`),'model status remains unchanged until confirmed');
        assert.deepEqual(await modelBounds(),stable);
        same(inlineBefore,await bounds(),`${width}/${mode} model update feedback`);
        if (mode !== 'long') await click('.routing-key-editor-receipt button','核对原操作');
      }
      if (mode !== 'long') {
        await until(()=>run(`document.querySelector('${checkbox}').checked === false
          && document.querySelector('${groupMenu}').value === 'audit-default-0'
          && document.querySelector('.routing-inline-message').textContent.includes('已保存并核对')`),'model paused while preserving its group');
        assert.deepEqual(await modelBounds(),stable);
      }
      same(inlineBefore,await bounds(),`${width}/${mode} model update settled`);
      await click('.routing-key-editor button','完成');
      if (mode==='success') {
        const keyBounds=await bounds();
        await keyAction('实验 Key','编辑');
        await until(()=>run(`document.querySelectorAll('.routing-model-table tbody tr').length === 1`),'alternate Key model table');
        same(keyBounds,await bounds(),`${width} alternate Key editor`);
        await click('.routing-key-editor button','完成');
        await keyAction('演示 Key','编辑');
        await until(()=>run(`document.querySelectorAll('.routing-model-table tbody tr').length === 35`),'default Key model table');
        await change(groupMenu,'custom-experiment');
        await until(()=>run(`document.querySelectorAll('[role=dialog]').length === 1 &&
          document.querySelector('${groupMenu}').value === 'custom-experiment' &&
          !document.querySelector('${checkbox}').checked &&
          document.querySelector('.routing-key-editor-receipt')?.textContent.includes('已保存并核对')`),'group changes inline without republishing the model');
        same(keyBounds,await bounds(),`${width} model assignment saved`);
        await click('.routing-scroll button','查看分组 claude-fable-5-2');
        await until(()=>run(`document.querySelector('.routing-inspect-order')?.children.length===2`),'read-only group detail');
        same(keyBounds,await bounds(),`${width} group inspection`);
        await click('.routing-inspect-dialog button','完成');
        await click('.routing-key-editor button','完成');
        await keyAction('演示 Key','重命名');
        await until(()=>run(`document.querySelector('.routing-edit-dialog fieldset input')?.value === '演示 Key'`),'rename a protected Key');
        await change('.routing-edit-dialog fieldset input','演示业务 Key');
        await receipt(keyBounds,width,mode);
        await until(()=>run(`!!document.querySelector('.routing-keys-table button[aria-label="演示业务 Key 的操作"]')`),'new Key name');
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
      const keyBefore=await bounds();
      await keyAction('实验 Key','恢复启用');
      same(keyBefore,await bounds(),`${width}/${mode} Key dialog`);
      await receipt(keyBefore,width,mode);
      if (mode==='success') {
        await keyAction('实验 Key','编辑');
        await click('.routing-key-editor button','查看此 Key 的分组');
        await until(()=>run(`location.hash === '#view=route-groups&source=source-1&key=alternate' && document.querySelectorAll('.routing-group-name').length === 1 && document.querySelector('.routing-group-name').textContent === '实验分组'`),'same-source and Key-filtered shortcut');
        await change('.routing-source-filter select','source-2');
        await until(()=>run(`location.hash.endsWith('source-2') && [...document.querySelectorAll('.routing-group-name')].some(x=>x.textContent==='备用来源分组')`),'source B, distinct directory');
        await change('.routing-group-filters select[aria-label="按对外模型筛选"]','gemini-4-hydrogen');
        await until(()=>run(`document.querySelectorAll('.routing-page-directory .routing-row').length === 1`),'model filter for source B');
        const apiKeyFilter = 'select[aria-label="按 API Key 筛选"]';
        const modelFilter = 'select[aria-label="按对外模型筛选"]';
        const groupSearch = 'input[aria-label="搜索分组、模型或渠道"]';
        await change(apiKeyFilter,'fixture-key');
        await change(groupSearch,'default');
        const go = async (name) => {
          if (width < 700) await click('.menu-toggle','打开菜单');
          await click('.observatory-nav button',name);
        };
        await go('API Key');
        await until(()=>run(`location.hash.includes('view=api-keys') && !!document.querySelector('.routing-keys-table')`),'navigate to API Key');
        await change('.routing-source-filter select','source-1');
        await go('分组管理');
        await until(()=>run(`location.hash.includes('source=source-2') &&
          document.querySelector('${apiKeyFilter}')?.value === 'fixture-key' &&
          document.querySelector('${modelFilter}')?.value === 'gemini-4-hydrogen' &&
          document.querySelector('${groupSearch}')?.value === 'default' &&
          document.querySelectorAll('.routing-page-directory .routing-row').length === 1`),'all four group filters survive leaving the page');
        await change('.routing-source-filter select','source-1');
        await until(()=>run(`document.querySelectorAll('.routing-page-directory .routing-row').length === 36`),'source filter resets model');
      } else {
        await command('Page.navigate',{url:origin+'/?layout='+width+'-'+mode+'#view=route-groups&source=source-1'});
      }
      await until(()=>run(`document.querySelector('.routing-row .routing-default-tag') && !document.querySelector('.routing-group-name').textContent.endsWith('default')`),'default route shows its model name');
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
      await click('.routing-row:first-child button','重命名');
      await until(()=>run(`!!document.querySelector('.routing-edit-dialog fieldset input')`),'rename field');
      await change('.routing-edit-dialog fieldset input',`区域分组 ${width}-${mode}`);
      await until(()=>run(`!document.querySelector('.routing-edit-dialog button[type=submit]').disabled`),'rename ready');
      same(before,await bounds(),`${width}/${mode} initial`);
      await receipt(before,width,mode);
      if (mode !== 'long') {
        const updatedName = JSON.stringify(`区域分组 ${width}-${mode}`);
        await until(()=>run(`document.querySelector('.routing-group-name')?.textContent === ${updatedName}`),'renamed group displayed');
      }
      console.log(`PASS ${width}px ${mode}`);
    }
  }
  }
} finally {
  socket?.close();
  if(chrome.pid && chrome.exitCode===null) {
    await Promise.race([new Promise(resolve=>{chrome.once('exit',resolve);chrome.kill();}),pause(1500)]);
  }
  await rm(profile,{recursive:true,force:true});
}
