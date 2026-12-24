import { createServer } from 'vite';
import { fileURLToPath } from 'node:url';
import { tmpdir } from 'node:os';
import { resolve } from 'node:path';

const root = fileURLToPath(new URL('../', import.meta.url));
const at = Date.UTC(2026, 10, 26, 0, 0);
const models = ['gpt-6.2-astra','gpt-6.2-sol','claude-fable-5-2','gemini-4-hydrogen'];
const sources = ['华东 A', '备用来源 B', '名称很长的跨区域演示来源'].map((name,i) => ({id:'source-'+(i+1),name,base:'https://long-namespace.gateway-'+(i+1)+'.example.test/v1/production-configuration',has_storage: true}));
const keys = sources.flatMap(s => [{key_id:s.id+'::demo',source_id:s.id,source_name:s.name,position:1,prefix:'demo-…1234'}]);
const longName = '渠道-A-very-long-provider-west-europe-2026-long-name-for-stress-test';
const baseStats = {started:0,success:0,failed:0,success_rate_denominator:0,success_rate:null,inflight:null,skipped:0,client_cancelled:0,hedge_cancelled:0,last_success_at:null};
const channels = Array.from({length:30},(_,i)=>{
  const s=sources[i%3], model=models[i%4], provider=i===0?longName:'渠道-'+String(i+1).padStart(2,'0');
  const started=2460-i*9, share=i===0?0.98:i===1?0.56:0.94-i*.004, success=Math.round(started*share);
  return {source_id:s.id,source_name:s.name,label:provider,provider,model,upstream_model:i===0?model+'-very-long-upstream-model-identifier-2026':model,endpoint:'all',stream:null,eligible:i!==3&&i!==1,reason:i===3?'channel_cooldown':i===1?'temporarily_disabled':'eligible',engine:'gpt',stats:i===2?baseStats:{...baseStats,started,success,failed:started-success,success_rate_denominator:started,success_rate:success/started,inflight:i%6,input_tokens:1234567,output_tokens:199002,cache_read_tokens:763226,usage_samples:2432,estimated_cost_usd:10.65+i/17,last_success_at:Math.floor(at/1000)-i*32}};
});
const extraOrderChannels = Array.from({length:55},(_,i) => ({
  ...channels[0],provider:`extra-order-${i+1}`,label:`extra-order-${i+1}`,upstream_model:models[0],
}));
const observationFixture = scope => scope.includes('-order-pages') ? [...channels,...extraOrderChannels] : channels;
const managed = channels.map(c=>({...c,name:c.provider,kind:'configured',account_id:'',group_id:0,account_ids:[],base:'https://mock-gateway.example.test/v1',api_key_id:'',key_position:0,key_prefix:'',positions:{},revision:'r1',manageable:true,models:[c.model],model_mappings:{[c.model]:c.upstream_model},probe_fingerprint:'audit-only'}));
const tierScope = 'a'.repeat(64);
const fixtureRouting = new Map();
const tierRouting = provider => fixtureRouting.get(provider) || (provider===longName
  ? {fast:'unconfigured',ultrafast:'unconfigured'} : {fast:'enabled',ultrafast:'disabled_verified'});
for (const member of managed) member.service_tier_scope = tierScope;
const groupTierCheckedAt = Math.floor(Date.now()/1000) - 1;
const groupTierResults = (provider, model) => provider === longName && model === channels[0].model ? {
  fast:{status:'supported',observed:'priority',checked_at:groupTierCheckedAt},
  ultrafast:{status:'not_honored',observed:'default',checked_at:groupTierCheckedAt},
} : provider === channels[4].provider && model === channels[4].model ? {
  ultrafast:{status:'supported',observed:'ultrafast',checked_at:groupTierCheckedAt},
} : undefined;
const fixtureChecks = [];
const fingerprintFixture = {
  source_id: channels[0].source_id, provider: channels[0].provider, model: channels[0].model,
  state: 'done', message: '', revision: 'audit-only', result: {
    model: channels[0].model, status: 'match', probability: 0.998, decision: 'scored',
    expected_class: channels[0].model, used_outputs: 3, checked_at: Math.floor(at/1000), candidates: [],
  },
};
const testAccount = {id:'wallet-fixture',name:'跨区域演示钱包账号',base:'https://long-wallet-site.example.test/account-management',email:'visual-audit@example.test',provider_kind:'sub2api',state:'idle',message:'',synced_at:Math.floor(at/1000),targets:[]};
const importModel = models[3];
const importTarget = {group_id:131,name:'接入流程验证渠道',platform:'gemini',active:true,state:'done',message:'',rate:0.1,
  models:[{model:importModel,state:'done',message:'',result:{model:importModel,checked_at:Math.floor(at/1000),
    availability:{status:'success',protocol:'gemini',text:'可用'},quality:{status:'not_applicable'},verdict:'not_applicable'}}]};
const importAccount = {...testAccount,targets:[importTarget]};
const logs = Array.from({length:16},(_,i)=>({event_id:'evt-'+i,source_id:sources[i%3].id,instance_id:'fixture-instance',request_id:'request-audit-a-long-deliberate-trace-id-for-layout-review-'+String(i).padStart(4,'0'),trace_id:'trace-'+i,key_id:'demo',model:models[i%4],endpoint:'/v1/responses',stream:i%4!==3,at_ms:at-i*7300,started_ms:at-i*7300-3900,status:i%3===1?502:200,outcome:i%3===1?'failed':'success',result:i%3===1?'failed':'success',failure_reason:i%3===1?'missing_response_completed':'',response_headers_status:200,duration_ms:3901+i*377,dispatch_ms:88+i*8,response_created_ms:344+i*11,first_text_ms:i%4!==3?1500+i*127:null,input_tokens:19293+i*367,output_tokens:548+i*208,cache_read_tokens:9810}));
for (const [i, log] of logs.entries()) {
  if (i%5===4) continue;
  log.request_type = i%3===0 ? 'compaction' : 'standard';
  log.requested_service_tier = ['ultrafast','fast','default'][i%3];
}
let managementRows;
let firstImportFixture;
const prices = models.map(model => ({model, input: 2.75, output: 12, cache_read: 0.25, cache_write: 2.75, cache_write_1h: 2.75, long_context_premium: false, sale_percent: 100, source: 'manual', verified: true}));
const sortStatus = new Map();
const scenarioModes = new Set(['success', 'failure', 'uncertain', 'long', 'partial', 'read-error']);
const auditRouteOperations = new Map();
const auditRouteChanges = new Map();
function auditRouteView(sid, scope) {
  const routeModels = [...models, 'model-with-an-unbroken-identifier-'.repeat(4), ...Array.from({length:30},(_,i)=>`model-fixture-${i}`)];
  const observationChannels = observationFixture(scope).filter(channel => channel.source_id === sid && channel.model === models[0]);
  const result = {revision:'r1',writable:true,
    groups:[...routeModels.map((model,i)=>({id:`audit-default-${i}`,name:model+'default',model,channels:[longName,'备用渠道'],disabled:[],legacy_key_id:'fixture-key'})),
      {id:'custom-experiment',name:sid==='source-2' ? '备用来源分组' : '实验分组',model:models[0],channels:['备用渠道'],disabled:[]}],
    keys:[{id:'fixture-key',name:'演示 Key',prefix:'demo-…1234',enabled:true,protected:true,disabled_models:[],models:Object.fromEntries(routeModels.map((model,i)=>[model,`audit-default-${i}`]))},
      {id:'alternate',name:'实验 Key',prefix:'demo-…5678',enabled:false,protected:false,disabled_models:[],models:{[models[0]]:'custom-experiment'}}],
    providers:{[longName]:routeModels,'备用渠道':routeModels},last_operation:auditRouteOperations.get(scope)||''};
  if (scope.includes('-alias-')) result.cross_model_groups = true;
  if (scope.includes('-order-')) {
    result.groups[0].channels = observationChannels.map(channel => channel.provider);
    for (const channel of observationChannels) result.providers[channel.provider] = [channel.model];
  }
  for (const change of auditRouteChanges.get(scope) || []) {
    const key = result.keys.find(key => key.id===change.id);
    const group = result.groups.find(group => group.id===change.id);
    if (change.action==='assign' && key) key.models[change.model] = change.group;
    if (change.action==='rename_key' && key) key.name = change.name;
    if (change.action==='model_status' && key) {
      const paused = new Set(key.disabled_models);
      if (change.enabled) paused.delete(change.model); else paused.add(change.model);
      key.disabled_models = [...paused];
    }
    if (change.action==='key_status' && key) key.enabled = change.enabled;
    if (change.action==='rename_group' && group) group.name = change.name;
    if (change.action==='save_group' && group) {
      result.revision = change.operation_id;
      Object.assign(group,{channels:change.channels,disabled:change.disabled});
      delete group.legacy_key_id;
    }
  }
  return result;
}
const longError = '模拟网关错误：' + '上游未确认配置，请人工核对。 audit-upstream-diagnostic-without-wrapping '.repeat(30);
const delay = () => new Promise(resolve => setTimeout(resolve, 900));
const authCookie = 'visual_audit_local=1';
const allowed = (req,u)=>new URL(req.url,'http://127.0.0.1').pathname===u;
const plugin = {
  name:'local-visual-fixture',
  configureServer(server) {
    server.middlewares.use(async (req,res,next)=>{
      const url = new URL(req.url,'http://127.0.0.1');
      const path = url.pathname;
      if (!path.startsWith('/analytics/') && !path.startsWith('/_audit/')) return next();
      const json = (body, status=200) => {res.writeHead(status,{'Content-Type':'application/json; charset=utf-8','Cache-Control':'no-store'});res.end(JSON.stringify(body));};
      if (allowed(req,'/_audit/session') || path.endsWith('/auth/login')) {res.setHeader('Set-Cookie',authCookie+'; Path=/; SameSite=Strict');if(path.startsWith('/_audit/')){res.writeHead(302,{Location:'/#view=overview'});return res.end();}return json({ok:true});}
      if (path.endsWith('/auth/logout')) {res.setHeader('Set-Cookie','visual_audit_local=; Max-Age=0; Path=/');return json({ok:true});}
      if (path.endsWith('/auth/me')) return json({enabled:true,authenticated:req.headers.cookie?.includes(authCookie)??false,browser_session_supported:true,username:'audit-admin'});
      const sid = url.searchParams.get('source_id') || /\/sources\/(source-\d+)\//.exec(path)?.[1];
      if (path === '/_audit/scenario') {
        const mode = url.searchParams.get('mode');
        if (!scenarioModes.has(mode)) return json({modes: [...scenarioModes]}, 400);
        res.setHeader('Set-Cookie', 'visual_audit_mode='+mode+'; Path=/; SameSite=Strict');
        return json({mode});
      }
      if (path === '/_audit/metrics-mode') {
        const mode = url.searchParams.get('mode');
        if (!['normal','slow','fail'].includes(mode)) return json({message:'无效的统计场景'},400);
        res.setHeader('Set-Cookie', 'visual_audit_metrics='+mode+'; Path=/; SameSite=Strict');
        return json({mode});
      }
      const mode = /(?:^|; *)visual_audit_mode=(success|failure|uncertain|long|partial|read-error)(?:;|$)/.exec(req.headers.cookie || '')?.[1] ?? 'success';
      const routeScope = sid+':'+(/(?:^|; *)visual_audit_route_scope=([a-z0-9-]+)(?:;|$)/.exec(req.headers.cookie || '')?.[1] || '');
      const importAudit = routeScope.includes('-import-');
      const optimizationAudit = routeScope.includes('-optimization-');
      const fail = () => json({message:mode==='long'?longError:mode==='uncertain'?'模拟网关未回执，请核对原操作':'模拟配置版本冲突'},mode==='uncertain'?502:409);
      if (req.method !== 'GET' && req.method !== 'HEAD') {
        // In-memory fixture only. All unlisted writes are denied.
        if (!(importAudit && path.endsWith('/sub2api/channels')) && !(optimizationAudit && path.endsWith('/sources/source-1/channel-batch')) && !/^\/analytics\/v1\/(?:prices\/[^/]+|channel-management(?:\/checks)?|sources\/source-\d+\/(?:channel-sort|channel-checks|route-groups|channel-settings(?:\/validate)?)|automations\/audit\/1\/(?:apply|review|rollback))$/.test(path))
          return json({message:'该写操作未在本地审查夹具中实现'},409);
        let data;
        try {
          let body = '';
          for await (const chunk of req) {
            body += chunk;
            if (body.length > 512000) return json({message:'夹具请求过长'},413);
          }
          data = JSON.parse(body || '{}');
        } catch { return json({message:'无效的模拟请求'},400); }
        if (!data || typeof data !== 'object' || Array.isArray(data)) return json({message:'无效的模拟请求'},400);
        await delay();
        if (importAudit && path.endsWith('/sub2api/channels')) {
          if (data.api_key_id !== 'fixture-import' || data.position !== 2 ||
              JSON.stringify(data.models) !== JSON.stringify([importModel]))
            return json({message:'添加表单没有保留模型及请求位置'},422);
          if (mode === 'partial') return json({code:'channel_applied_incomplete',message:'已添加，但需要核对档位。'+longError},502);
          if (mode !== 'success') return fail();
          return json({message:'已临时添加至第 2 位'});
        }
        if (path.endsWith('/route-groups')) {
          if (data.action==='reconcile' && auditRouteOperations.get(routeScope)===data.operation_id) return json(auditRouteView(sid, routeScope));
          if (mode==='failure'||mode==='long') return fail();
          auditRouteOperations.set(routeScope,data.operation_id);
          auditRouteChanges.set(routeScope,[...(auditRouteChanges.get(routeScope) || []),data]);
          if (mode==='uncertain') return fail();
          return json({...auditRouteView(sid, routeScope),persistence_pending:mode==='partial'});
        }
        if (path.endsWith('/channel-sort')) {
          if (data.action==='prepare') return json({receipt:'fixture-sort-'+sid,revision:'r1',changes:(Array.isArray(data.models)?data.models:[]).filter(m=>Array.isArray(m?.providers)&&m.providers.length>1).map(m=>({api_key_id:'demo',key_position:1,model:m.model,before:[...m.providers].reverse(),after:m.providers,upstreams:{}}))});
          if (data.action==='status') return json({status:sortStatus.get(sid)||'pending',revision:'r1'});
          if (mode!=='success') return fail();
          const status=data.action==='undo'?'undone':'applied';
          sortStatus.set(sid,status);
          return json({status,revision:'r1'});
        }
        if (optimizationAudit && path.endsWith('/channel-batch')) {
          await delay();
          if (mode === 'partial') {
            const first = data.first_imports[0];
            return json({ revision: 'r2', first_imports: data.first_imports.length - 1,
              skipped_first_imports: [{ account_id: first.account_id, group_id: first.group_id, reason: 'rate_limited' }] });
          }
          if (mode === 'success') return json({ revision: 'r2', first_imports: data.first_imports.length });
          return fail();
        }
        if (mode!=='success') return fail();
        if (path.includes('/prices/')) {
          const index=prices.findIndex(p=>p.model===data.model);
          if (index!==-1) prices[index]=data;
          return json({price:data});
        }
        if (path.endsWith('/channel-checks')) return json({source_id:sid,provider:data.provider,model:data.model,verdict:'pass',text:'模拟检测通过',checked_at:Math.floor(at/1000),duration_ms:520});
        if (path.endsWith('/channel-settings/validate')) return json({status:'validated',operation_id:data.operation_id,revision:'r1',previews:[]});
        if (path.endsWith('/channel-settings')) {
          for (const choice of data.service_tier_choices || []) fixtureRouting.set(choice.provider,{...tierRouting(choice.provider),[choice.tier]:choice.enabled?'enabled':'disabled_verified'});
          return json({status:'applied',operation_id:data.operation_id,revision:'r1',previews:[]});
        }
        if (path.endsWith('/checks')) {
          if (['fast','ultrafast'].includes(data.kind)) for (const target of data.targets || []) {
            const model = target.models?.[0];
            const check = {source_id:target.source_id,provider:target.provider,model,kind:data.kind,fingerprint:tierScope,state:'queued',result:null};
            fixtureChecks.splice(0,fixtureChecks.length,...fixtureChecks.filter(c=>!(c.provider===check.provider&&c.kind===check.kind&&c.model===check.model)));
            fixtureChecks.push(check);
            setTimeout(()=>Object.assign(check,{state:'done',result:{status:'supported',observed:data.kind,checked_at:Math.floor(Date.now()/1000),verified_at:Math.floor(Date.now()/1000),binding:tierScope,verified_binding:tierScope}}),3000);
          }
          return json({queued:data.targets?.length || 1});
        }
        return json({message:'模拟操作已确认'});
      }
      const scope = rows => sid?rows.filter(r=>r.source_id===sid):rows;
      if (path.endsWith('/sources')) return json({data:sources});
      if (path.endsWith('/api-keys')) return json({data:scope(keys),can_inspect_all:true});
      if (path.endsWith('/prices')) return json({data:prices});
      if (path.endsWith('/channel-options')) return json(importAudit ? {revision:'r1',supported:true,
        keys:[{key_id:'fixture-import',position:1,prefix:'••••'}],
        channels:[{provider:'existing-channel',model:importModel}]} :
        {revision:'r1',keys:scope(keys).map(k=>({...k,key_id:'demo'})),channels:[]});
      if (importAudit && path.endsWith('/import-status')) return json({can_import:true,state:'idle'});
      if (importAudit && path.endsWith('/details')) return json({data:[importAccount]});
      if (path.endsWith('/channel-controls')) return json({revision:'r1',rules:[]});
      if (path.endsWith('/route-groups')) {
        await delay();
        return mode==='read-error' ? json({message:longError},502) : json(auditRouteView(sid, routeScope));
      }
      if (path.endsWith('/service-tier-routing')) {
        await delay();
        const provider = url.searchParams.get('provider');
        const model = url.searchParams.get('model');
        if (mode === 'read-error') return json({message:longError},503);
        const checks = fixtureChecks.filter(c => c.source_id === sid && c.provider === provider && c.model === model);
        return json({scope:tierScope,routing:tierRouting(provider),
          group_results: mode === 'partial' ? undefined : groupTierResults(provider,model),
          group_results_unavailable: mode === 'partial',
          check_results: Object.fromEntries(checks.map(c => [c.kind,{
            status:c.result?.status || '',checked_at:c.result?.checked_at || 0,pending:c.state==='queued',
          }])),
        });
      }
      if (path.endsWith('/service-tier-target')) {
        const candidate = managed.find(member => member.source_id === sid && member.provider === url.searchParams.get('provider'));
        const model = url.searchParams.get('model');
        return json({scope:tierScope, applicable: !!candidate?.models.includes(model) && model.startsWith('gpt-'),
          group_results: candidate?.provider === longName ? {fast:{status:'supported',observed:'priority',checked_at:groupTierCheckedAt}} : {}});
      }
      if (path.endsWith('/model-fingerprints')) return json({data:[fingerprintFixture],supported_models:models});
      if (path.endsWith('/sources/all/channel-checks')) {
        return json({data:[{source_id:channels[0].source_id,provider:longName,model:'gpt-6-astra',
          verdict:'pass',checked_at:Math.floor(at/1000),duration_ms:520,history:{total:2,successful:2,passed:2}}]});
      }
      if (path.endsWith('/channel-settings')) {
        const provider=url.searchParams.get('provider'), member=managed.find(m=>m.provider===provider&&m.source_id===sid);
        if (!member) return json({message:'模拟渠道不存在'},404);
        const document={provider:member.provider,engine:'gpt',base_url:member.base,model:member.models,exclude_endpoints:[],only_request_types:[],exclude_request_types:[]};
        return json({provider,revision:'r1',kind:'configured',base:document,effective:document,override_paths:[],affected_keys:[],available_keys:[],global_preferences:{},schema:{version:1,engines:['gpt','codex'],fields:[
          {path:'/base_url',type:'string',group:'基本与模型'},
          {path:'/exclude_endpoints',type:'json',group:'请求规则'},
          {path:'/only_request_types',type:'json',group:'请求规则'},
          {path:'/exclude_request_types',type:'json',group:'请求规则'},
        ]}});
      }
      if (path.endsWith('/automations/audit')) return json({data:[{id:1,task_id:'fixture-task',task_name:'模拟路由排序',run_at:new Date(at).toISOString(),status:'suggested',source_id:'source-1',model:models[0],reason:'样本达到阈值，建议检查顺序。',before_order:[longName,'渠道-13'],after_order:['渠道-13',longName],changes:[],policy:{},metrics:{comparisons:['按最近一小时的成功率比较']}}]});
      if (path.endsWith('/model-channels') || path.endsWith('/channel-metrics')) return json({data:scope(observationFixture(routeScope)),snapshot_revision:'r1',generated_at:Math.floor(at/1000)});
      if (path.endsWith('/analytics')) {
        const mode = /(?:^|; *)visual_audit_metrics=(slow|fail)(?:;|$)/.exec(req.headers.cookie || '')?.[1];
        if (mode) await delay();
        if (mode === 'fail') return json({message:'模拟统计读取失败'},500);
        return json({data:scope(observationFixture(routeScope)).filter(c => !url.searchParams.get('model') || c.model === url.searchParams.get('model')),total:{requests:25391,attempts:33011,success:31740,failed:1271,input_tokens:32901122,output_tokens:3918242,cache_read_tokens:23045018,estimated_cost_usd:431.289}, models:[],from:Math.floor(at/1000)-(url.searchParams.get('range') === '1h' ? 3600 : 86400),to:Math.floor(at/1000),generated_at:Math.floor(at/1000),coverage:'full',source_freshness:sources.map(s=>({source_id:s.id,latest_fact_at:Math.floor(at/1000)-5,last_exporter_seen_at:Math.floor(at/1000)-4}))});
      }
      if (path.endsWith('/channel-spend')) {
        await delay();
        if (mode === 'failure' || mode === 'long') return fail();
        const selected = scope(channels).filter(c =>
          (!url.searchParams.get('model') || c.model === url.searchParams.get('model')) &&
          (!url.searchParams.get('provider') || c.provider === url.searchParams.get('provider')));
        return json({data:selected.map((c, i) => ({
          source_id:c.source_id, provider:c.provider, model:c.model, upstream_model:c.upstream_model,
          scope:'matched_requests', from:Number(url.searchParams.get('from')), to:Number(url.searchParams.get('to')),
          ...(mode === 'uncertain' && i % 3 === 0
            ? {status:'history_limited', actual_cost_usd:null, matched_attempts:4, observed_cost_usd:1}
            : {status:'complete', actual_cost_usd: i % 2 ? 1 : 15}),
        }))});
      }
      if (path.endsWith('/channel-tier-tps')) {
        await delay();
        if (mode !== 'success') return fail();
        return json({data:scope(channels).filter(c => !url.searchParams.get('model') || c.model === url.searchParams.get('model'))
          .flatMap(c => c.provider === longName ? [{...c,tier:'fast',samples:5,p50:31.5,p95:44}] : c.provider === channels[4].provider ? [{...c,tier:'ultrafast',samples:8,p50:103,p95:147.5}] : [])});
      }
      if (path.endsWith('/key-request-stats')) return json({data:scope(keys).map(k=>({...k,key_id:'demo',requests:3200,success:3140,failed:60})),total:{requests:9600,success:9420,failed:180},import:{caught_up:true}});
      if (path.endsWith('/request-logs')) return json({data:logs,models,next_cursor:'page-2',from:at-86400000,to:at,import:{caught_up:true}});
      if (path.endsWith('/request-trace')) {
        const l=logs.find(x=>x.request_id===url.searchParams.get('request_id'))||logs[1];
        const event={...l,provider:longName,upstream_model:channels[0].upstream_model,attempt_id:'attempt-1',detail:{},transport:{}};
        const events=[
          {...event,kind:'request',stage:'request_start',at_ms:l.started_ms,provider:'',attempt_id:''},
          {...event,event_id:'attempt-1',kind:'attempt',stage:'upstream_start',at_ms:l.started_ms+88},
          {...event,event_id:'headers-1',kind:'attempt',stage:'response_headers',at_ms:l.started_ms+180,status:200},
          {...event,event_id:'done-1',kind:'request',stage:'request_end',attempt_id:'',response_completed:l.status===200},
        ];
        return json({import:{caught_up:true},data:[{source_id:l.source_id,instance_id:l.instance_id,request_id:l.request_id,ambiguous:false,events}]});
      }
      if (optimizationAudit && path.endsWith('/channel-management/optimization-preview')) {
        const fixture = firstImportFixture();
        const include = req.headers['x-console-optimization-imports'] === 'include';
        const routes = { 'source-1': fixture.routes.s };
        for (const item of fixture.imports.data) item.source_id = 'source-1';
        for (const item of fixture.importDestinations) item.source_id = 'source-1';
        return json({ format:'management-optimization-preview-v2', owner:'audit-admin', revision:'r1',
          read_at_ms:Date.now(), total: include ? fixture.rows.length : 1,
          filters:JSON.parse(url.searchParams.get('filters') || '{}'),
          rows: (include ? fixture.rows : fixture.rows.slice(0,1)).map(({id,account,target,first_import}) => ({
            id, account:{id:account.id}, target:{group_id:target.group_id}, first_import,
          })),
          input:{ accounts:fixture.accounts, channels:[], imports:fixture.imports.data, checks:[], routes },
          prices:[], import_destinations:fixture.importDestinations });
      }
      if (path.endsWith('/channel-management/query')) {
        const rows=managementRows(importAudit ? [importAccount] : [],managed,[],'','',[]);
        const offset=Number(url.searchParams.get('cursor')||0),page=rows.slice(offset,offset+25);
        return json({format:'management-page-v1',revision:'fixture-only',read_at_ms:Date.now(),rows:page,total:rows.length,eligible_count:rows.length,offset,page_size:25,next_cursor:offset+25<rows.length?'25':undefined,previous_cursor:offset?'0':undefined,selection_token:'fixture-only',accounts:[testAccount],rates:[],platforms:['gpt'],models,detection_models:models,context:{prices:[],imports:[],routes:{},fingerprints:Object.fromEntries(page.map(r=>[r.id,[]])),fingerprint_models:models}});
      }
      if (path.endsWith('/channel-management/checks')) return json({data:fixtureChecks});
      if (path.endsWith('/channel-management')) return json({data:scope(managed).map(member => ({...member,
        group_tier_results:Object.fromEntries(member.models.flatMap(model => {
          const result = groupTierResults(member.provider,model);
          return result ? [[model,result]] : [];
        })),
      })),unavailable_sources:[]});
      if (path.endsWith('/sub2api/accounts')) return json({data:[testAccount]});
      if (path.endsWith('/sub2api/channels')) {
        const model_billing = {};
        for (const [index, channel] of channels.slice(0, 6).entries()) {
          const rate = [0.04000000000000001, 0.12345678, null, 0, 0.13, 0.1][index];
          (model_billing[channel.source_id] ??= {})[channel.provider] = {
            [channel.upstream_model]: {
              name: channel.provider + '-' + (rate ?? '未知倍率'),
              rate,
              rate_source: index === 1 ? 'advertised' : 'observed',
            },
          };
        }
        return json({data:[],labels:{},model_billing,unavailable_sources:[]});
      }
      if (path.endsWith('/sub2api/accounts/progress')) {
        const stage = /(?:^|; *)visual_probe_stage=(probing|capabilities|success|partial|failure)(?:;|$)/.exec(req.headers.cookie || '')?.[1];
        if (!stage) return json({data:[]});
        const running = stage === 'probing' || stage === 'capabilities';
        const base = {total:20,completed:19,queued:0,running:0,interrupted:0,rejected:1};
        return json({data:[{...testAccount,state:running ? 'running' : stage === 'failure' ? 'error' : 'idle',
          job_kind:running ? 'sync' : '',sync_phase:running ? stage : '',
          active_groups:2,completed_groups:2,
          probe_limits:{declared_concurrency:99999,effective_concurrency:stage === 'capabilities' ? 4 : 2,
            effective_rpm:stage === 'capabilities' ? 120 : 30,source:'上游声明'},
          message:stage === 'failure' || stage === 'partial' ? longError : '',
          progress:{...base,tiers_running:running ? 1 : 0,tiers_queued:running ? 3 : 0,running_models:[],groups:[
            {...base,group_id:1,compaction_state:'running',tool_use_state:'queued'},
            {...base,group_id:2,compaction_state:'queued',tool_use_state:'running'},
          ]},
        }],read_at_ms:Date.now()});
      }
      if (path.endsWith('/accounts/wallet-fixture/balance')) {
        await delay();
        if (mode==='long' || mode==='failure') return fail();
        return json(mode==='uncertain' ? {status:'unknown',amount:null,checked_at:0,error_reason:'模拟响应未提供已核验余额'} : {status:'ok',amount:28.250438,checked_at:Math.floor(at/1000),provider_kind:'sub2api'});
      }
      if (path.endsWith('/channel-balances')) return json({status:'unsupported'});
      if (path.endsWith('/status')) return json({enabled:true,ready:true,data:[]});
      return json({data:[],labels:{},unavailable_sources:[]});
    });
  }
};
const cacheDir = resolve(process.env.UNI_VISUAL_CACHE || tmpdir(), 'uni-console-visual-vite');
const port = Number(process.env.UNI_VISUAL_PORT || 43971);
const server = await createServer({ root, plugins: [plugin], cacheDir, server: { host: '127.0.0.1', port, strictPort: true, fs: {allow:[root, cacheDir]} } });
({managementRows}=await server.ssrLoadModule('/src/channelManagement.ts'));
({firstImportFixture}=await server.ssrLoadModule('/src/channelOptimization.test-data.ts'));
await server.listen();
console.log('Local visual fixture: http://127.0.0.1:'+port);
