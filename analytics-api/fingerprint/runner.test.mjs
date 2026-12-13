import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { collect, detect, loadReference, models, score, scoreCollected } from './runner.mjs';
import { parseNumbers } from './upstream/fingerprint-core.js';
import { analyzeSharedOutputs } from './upstream/shared-detector.ts';
import { provisionalProbabilities } from './provisional-probabilities.ts';
import { generateChallenges } from './upstream/challenge-browser.js';
import { completeGemini } from './gemini.mjs';
import { unsupportedEffortMessage } from './response-errors.mjs';
const fixture = JSON.parse(readFileSync(new URL('./reference-fixture.json', import.meta.url)));
const reference = loadReference();

test('DeepSeek 1017 uses its existing independent low-effort class and unchanged upstream scoring', () => {
  const model = 'deepseek-v4.1-flash-1017';
  const classes = JSON.parse(readFileSync(new URL('./models.json', import.meta.url)));
  const catalog = JSON.parse(readFileSync(new URL('../model_catalog.json', import.meta.url)));
  assert.ok(models.includes(model));
  assert.ok(catalog.some(entry => entry.model === model));
  assert.deepEqual(classes[model], {class_id:model,class_name:model,effort:'low'});
  assert.equal(reference.bank.models.find(entry => entry.id === model).response_count, 36);
  assert.ok(reference.detector.model_ids.includes('deepseek-v4.1-flash'));
  for (const count of [1,2,3]) {
    const outputs = fixture[model].slice(0,count);
    const result = score(model,outputs,reference);
    const original = analyzeSharedOutputs(outputs,reference.bank,reference.detector,{allowPartial:true});
    assert.equal(result.expected_class,model);
    assert.equal(result.prediction,model);
    assert.equal(result.used_outputs,count);
    assert.equal(result.status,count === 3 ? 'match' : 'insufficient');
    assert.equal(result.decision,count === 3 ? 'scored' : 'partial');
    assert.equal(result.probability,original.results.find(r=>r.model===model).probability);
    assert.deepEqual(result.candidates.map(({estimated_probability: _estimate,...candidate})=>candidate),original.results.slice(0,5));
    if (count === 3) assert.ok(!('estimated_probability' in result));
  }
  const mismatch = score(model,fixture['gpt-6-astra'],reference);
  assert.equal(mismatch.status,'mismatch');
  assert.equal(mismatch.prediction,'gpt-6-astra');
  assert.ok(mismatch.probability < mismatch.candidates[0].probability);
  for (const alias of ['deepseek-flash','deepseek-v4.1-flash']) {
    assert.equal(models.includes(alias),false,'do not infer the 1017 identity from another request model');
  }
});

test('DeepSeek 1017 preserves exact model and low effort in Responses, Chat and Messages probes', async () => {
  const model = 'deepseek-v4.1-flash-1017';
  for (const format of ['responses','openai','anthropic']) {
    let calls = 0;
    const result = await detect({model,format,base_url:'https://mock.example',key:'secret'},async(url,_cfg,body)=>{
      assert.equal(url,`https://mock.example/v1/${format==='responses'?'responses':format==='openai'?'chat/completions':'messages'}`);
      assert.equal(body.model,model);
      assert.equal(body.stream,true);
      if (format==='responses') assert.deepEqual(body.reasoning,{effort:'low'});
      else if (format==='openai') assert.equal(body.reasoning_effort,'low');
      else {
        assert.deepEqual(body.thinking,{type:'adaptive'});
        assert.deepEqual(body.output_config,{effort:'low'});
      }
      const text = fixture[model][calls++].text;
      return Response.json(format==='responses'
        ? {status:'completed',output:[{type:'message',content:[{type:'output_text',text}]}]}
        : format==='openai'
          ? {choices:[{message:{content:text},finish_reason:'stop'}]}
          : {content:[{type:'text',text}],stop_reason:'end_turn'});
    });
    assert.equal(calls,3);
    assert.equal(result.status,'match');
    assert.equal(result.prediction,model);
    assert.equal(result.used_outputs,3);
    assert.ok(!JSON.stringify(result).includes('secret'));
  }
});

const incompatibleResponsesError = {message:'reasoning is not supported for Claude/Gemini Responses compatibility',type:'invalid_request_error',code:'invalid_request'};
test('explicit upstream and targeted gateway refusals stop after one request in every sampling protocol', async () => {
  const wrapped = error => ({error:{message:JSON.stringify(error)}});
  for (const [status, payload, code, targeted = false] of [
    [403, wrapped({code:'GROUP_DELETED',message:'private upstream text'}), 'group_deleted'],
    [403, {error:{code:'GROUP_DISABLED',message:'private upstream text'}}, 'group_disabled'],
    [403, {code:'GROUP_NOT_ALLOWED'}, 'group_not_allowed'],
    [403, {error:{code:'INSUFFICIENT_BALANCE'}}, 'insufficient_balance'],
    [404, wrapped({error:{type:'model_not_found'}}), 'model_not_found'],
    [503, {error:{type:'new_api_error',code:'model_not_found',message:'private upstream text'}}, 'upstream_model_unavailable'],
    [503, wrapped({error:{type:'new_api_error',code:'model_not_found',message:'private upstream text'}}), 'upstream_model_unavailable'],
    [503, {error:{message:'All matching channels are temporarily disabled'}}, 'route_temporarily_disabled', true],
    [410, {error:{message:'private upstream text'}}, 'endpoint_gone'],
  ]) for (const format of ['openai','gemini','responses','anthropic']) {
    let calls = 0, checkpoints = 0;
    const collected = await collect({model:'deepseek-v4.1-flash-1017',format,base_url:'https://mock.example',key:'private-token',targeted},
      async () => {calls++; return Response.json(payload,{status});}, undefined,
      async ({samples}) => {checkpoints++; assert.equal(samples.at(-1).error_code,code);});
    const result = scoreCollected(collected, reference);
    assert.deepEqual([calls,checkpoints,result.status,result.used_outputs,result.samples[0].http_status],[1,1,'error',0,status]);
    assert.ok(!JSON.stringify(result).includes('private'));
  }
});

test('unstructured refusals, non-targeted 503, rate limits and broken streams are not terminal', async () => {
  const base = {model:'deepseek-v4.1-flash-1017',format:'openai',base_url:'https://mock.example',key:'private'};
  for (const [status, payload] of [
    [403,{error:{message:'GROUP_DELETED'}}],
    [403,{error:{code:'group_deleted'}}],
    [403,{error:{message:JSON.stringify({error:{message:JSON.stringify({code:'GROUP_DELETED'})}})}}],
    [404,{error:{message:'model_not_found'}}],
    [503,{error:{code:'GROUP_DELETED'}}],
    [503,{error:{type:'new_api_error',message:'model_not_found'}}],
    [503,{error:{type:'other_error',code:'model_not_found'}}],
    [503,{error:{message:'All matching channels are temporarily disabled'}}],
    [502,{error:{code:'GROUP_DELETED'}}],
    [429,{error:{code:'GROUP_DELETED'}}],
  ]) {
    const result = await collect(base,async()=>Response.json(payload,{status}));
    assert.equal(result.samples.length,3);
    assert.ok(result.samples.every(s=>s.state==='error' && !s.error_code && s.http_status===status));
  }
  const result = await collect(base, async()=>new Response('data: {"error":{"message":"private upstream text"}}\n\n',{headers:{'Content-Type':'text/event-stream'}}));
  assert.equal(result.samples.length,3);
  assert.ok(result.samples.every(s=>s.state==='error' && !s.error_code && s.http_status===200 && s.message==='上游流式响应报告错误。'));
});

test('exact Gemini Responses effort rejection stops without weakening the reference or making fallback calls',async()=>{
  for (const model of ['gemini-4-argon','gemini-4-carbon']) for (const wrapped of [false,true]) {
    let calls=0;
    const checkpoints=[];
    const collected=await collect({model,format:'responses',base_url:'https://mock.example',key:'secret'},async(url,_cfg,body)=>{
      calls++;
      assert.equal(url,'https://mock.example/v1/responses');
      assert.equal(body.model,model);assert.deepEqual(body.reasoning,{effort:'low'});
      const payload={error:incompatibleResponsesError,debug:'private upstream data'};
      return Response.json(wrapped?{error:{message:JSON.stringify(payload)}}:payload,{status:400});
    },undefined,async c=>checkpoints.push(scoreCollected(c,reference,true)));
    const result=scoreCollected(collected,reference,true);
    assert.equal(calls,1);assert.equal(checkpoints.length,1);
    assert.equal(result.status,'error');assert.equal(result.probability,null);assert.equal(result.used_outputs,0);
    assert.deepEqual(result.candidates,[]);assert.equal(result.samples.length,1);assert.equal(result._resume,undefined);
    assert.equal(result.samples[0].http_status,400);assert.equal(result.samples[0].error_code,'reference_effort_unsupported');
    assert.equal(result.samples[0].message,unsupportedEffortMessage);
    assert.ok(!JSON.stringify(result).includes('private upstream data'));
    assert.ok(!JSON.stringify(result).includes(incompatibleResponsesError.message));
  }
});

test('only the exact applicable HTTP rejection stops a round and arbitrary error text never escapes',async()=>{
  const base={model:'gemini-4-argon',format:'responses',base_url:'https://mock.example',key:'secret'};
  for (const [config,payload,status] of [
    [base,{error:{...incompatibleResponsesError,message:'private token secret'}},400],
    [base,{error:{...incompatibleResponsesError,type:'another_type'}},400],
    [base,{error:{...incompatibleResponsesError,code:'another_code'}},400],
    [base,{error:{message:incompatibleResponsesError.message}},400],
    [base,{error:{message:JSON.stringify({error:{...incompatibleResponsesError,code:'another_code'}})}},400],
    [base,{error:{message:JSON.stringify({error:incompatibleResponsesError}),type:'another_type'}},400],
    [base,{error:{message:JSON.stringify({error:{message:JSON.stringify({error:incompatibleResponsesError})}})}},400],
    [base,{error:incompatibleResponsesError},429],
    [{...base,model:'gemini-3.1-pro'},{error:incompatibleResponsesError},400],
    [{...base,model:'gpt-6-astra'},{error:incompatibleResponsesError},400],
    [{...base,format:'openai'},{error:incompatibleResponsesError},400],
    [{...base,format:'gemini'},{error:incompatibleResponsesError},400],
  ]) {
    let calls=0;
    const collected=await collect(config,async()=>{calls++;return Response.json(payload,{status})});
    assert.equal(calls,3);
    assert.ok(collected.samples.every(s=>s.http_status===status && s.message==='请求失败或输出不完整' && !s.error_code));
    assert.ok(!JSON.stringify(scoreCollected(collected,reference)).includes('private token'));
  }
  for (const body of ['not JSON','{"error":'+ ' '.repeat(2*1024*1024)]) {
    let calls=0;
    const collected=await collect(base,async()=>{calls++;return new Response(body,{status:400})});
    assert.equal(calls,3);assert.ok(collected.samples.every(s=>s.http_status===400 && !s.error_code));
  }
});

test('effort rejection checkpoints retained partial evidence before stopping',async()=>{
  const config={model:'gemini-4-argon',format:'responses',base_url:'https://mock.example',key:'secret'};
  let calls=0;
  const checkpoints=[];
  const collected=await collect(config,async()=>++calls===1
    ? Response.json({status:'completed',output:[{type:'message',content:[{type:'output_text',text:fixture['gemini-4-argon'][0].text}]}]})
    : Response.json({error:incompatibleResponsesError},{status:400}),undefined,async c=>checkpoints.push(scoreCollected(c,reference,true)));
  const result=scoreCollected(collected,reference,true);
  assert.equal(calls,2);assert.equal(checkpoints.length,2);assert.equal(result.used_outputs,1);
  assert.equal(result.decision,'partial');assert.equal(result.status,'insufficient');assert.equal(result.probability,null);
  assert.equal(result._resume.entries.length,1);assert.equal(result.samples.at(-1).error_code,'reference_effort_unsupported');
  calls=0;
  await assert.rejects(collect(config,async()=>{calls++;return Response.json({error:incompatibleResponsesError},{status:400})},undefined,async()=>{throw Error('checkpoint unavailable')}),/checkpoint unavailable/);
  assert.equal(calls,1);
});

test('separate collection and scoring preserve results and never return raw outputs', async () => {
  let active=0,maxActive=0,calls=0;
  const collected=await collect({base_url:'https://mock.example',key:'secret',model:'gpt-6-astra'},async()=>{
    maxActive=Math.max(maxActive,++active);
    await new Promise(resolve=>setTimeout(resolve,1));
    active--;calls++;
    return Response.json({status:'completed',output:[{type:'message',role:'assistant',content:[{type:'output_text',text:fixture['gpt-6-astra'][0].text}]}]});
  });
  assert.equal(calls,3);assert.equal(maxActive,1);
  const actual=scoreCollected(collected,reference);
  const expected=score(collected.model,collected.outputs,reference);
  assert.equal(actual.status,expected.status);
  assert.equal(actual.probability,expected.probability);
  assert.deepEqual(actual.candidates,expected.candidates);
  assert.deepEqual(actual.samples,collected.samples);
  assert.equal(actual.outputs,undefined);
  assert.equal(actual._resume,undefined);
  collected.samples[0].state='error';
  assert.equal(scoreCollected(collected,reference).status,'error');
  assert.equal(scoreCollected(collected,reference).probability,null);
});

test('partial rounds retain only valid numeric evidence and request only missing samples',async()=>{
  const config={base_url:'https://mock.example',key:'secret',model:'gpt-6-astra'};
  const checkpoints=[];
  let calls=0;
  const response=text=>Response.json({status:'completed',output:[{type:'message',role:'assistant',content:[{type:'output_text',text}]}]});
  const first=await collect(config,async()=>++calls===1?response(fixture['gpt-6-astra'][0].text):Response.json({error:{}},{status:429}),undefined,async c=>checkpoints.push(scoreCollected(c,reference,true)));
  const a=scoreCollected(first,reference,true);
  assert.equal(calls,3);assert.equal(a.used_outputs,1);assert.equal(a._resume.entries.length,1);assert.equal(checkpoints[0].used_outputs,1);
  assert.ok(checkpoints.every(c=>c.decision==='partial' && c.candidates.length===5 && c.probability===null));
  assert.equal(a._resume.entries[0].text,undefined);assert.ok(a._resume.entries[0].numbers.every(Number.isInteger));
  calls=0;
  const second=await collect({...config,resume:a._resume},async()=>++calls===1?response(fixture['gpt-6-astra'][1].text):Response.json({error:{}},{status:429}));
  const b=scoreCollected(second,reference,true);
  assert.equal(calls,2);assert.equal(b.used_outputs,2);assert.equal(b._resume.entries[0].sample.request_id,a._resume.entries[0].sample.request_id);
  for(const result of [a,b]) {
    assert.equal(result.status,'insufficient');assert.equal(result.decision,'partial');
    assert.ok(result.prediction);assert.equal(result.probability,null);
    assert.ok(result.candidates.every(c=>c.probability===null));
    assert.ok(result.samples.some(s=>s.http_status===429),'failed requests remain visible alongside the ranking');
  }
  calls=0;
  const third=await collect({...config,resume:b._resume},async()=>{calls++;return response(fixture['gpt-6-astra'][2].text)});
  const c=scoreCollected(third,reference,true);
  assert.equal(calls,1);assert.equal(c.used_outputs,3);assert.equal(c.status,'match');assert.equal(new Set(c._resume.entries.map(e=>e.expected_count)).size,3);
  assert.equal(c.decision,'scored');assert.ok(c.probability>0);
  const uninterrupted=fixture['gpt-6-astra'].map(({text},index)=>({text,expected_count:third.outputs[index].expected_count}));
  for (const bank of [reference,{...reference,limitToRequestedCount:true}]) {
    assert.deepEqual(scoreCollected(third,bank,true).candidates,score('gpt-6-astra',uninterrupted,bank).candidates);
  }
  calls=0;
  await collect({...config,resume:c._resume},async()=>{calls++;return response(fixture['gpt-6-astra'][0].text)});
  assert.equal(calls,3,'a completed round must start over on the next explicit detection');
});

test('resume rejects incompatible or invalid evidence and checkpoint failure never repeats a paid call',async()=>{
  const config={base_url:'https://mock.example',key:'secret',model:'gpt-6-astra'};
  const response=()=>Response.json({status:'completed',output:[{type:'message',role:'assistant',content:[{type:'output_text',text:fixture['gpt-6-astra'][0].text}]}]});
  const initial=scoreCollected(await collect(config,async()=>response()),reference,true)._resume;
  initial.entries=initial.entries.slice(0,1);
  for(const mutation of [r=>r.model='gpt-6.1-sol',r=>r.format='gemini',r=>r.reference_key='old',r=>r.entries[0].numbers=[1,2,3],r=>r.entries[0].numbers[0]=356,r=>r.entries.push(r.entries[0])]){
    const resume=structuredClone(initial);mutation(resume);let calls=0;
    await collect({...config,resume},async()=>{calls++;return response()});assert.equal(calls,3);
  }
  let calls=0;
  await assert.rejects(collect(config,async()=>{calls++;return response()},undefined,async()=>{throw Error('persistence failed')}),/persistence failed/);
  assert.equal(calls,1);
  const failed=await collect({...config,resume:initial},async()=>Response.json({error:{}},{status:429}));
  assert.deepEqual(scoreCollected(failed,reference,true)._resume.entries,initial.entries);
});

test('only new catalogs cap ranking at each requested count and still report all parsed numbers', () => {
  const model = 'gpt-6-astra';
  const current = {...reference, limitToRequestedCount:true};
  const examples = fixture[model].map(({text}) => {
    const numbers = parseNumbers(text).slice(0,292);
    return {text:numbers.join(' '), expected_count:numbers.length};
  });
  for (const count of [1,2,3]) {
    const exact = examples.slice(0,count);
    const extra = exact.map(sample => ({...sample, text:sample.text+' 31 23 71 13 9 49 65 91'}));
    const result = score(model,extra,current);
    assert.equal(result.decision,count===3 ? 'scored' : 'partial');
    assert.deepEqual(result.candidates,score(model,exact,current).candidates);
    assert.notDeepEqual(result.candidates,score(model,extra,reference).candidates);
    assert.deepEqual(result.diagnostics.map(item=>item.parsed_numbers),exact.map(item=>item.expected_count+8));
  }
});

test('full reference bank, original scoring and the merged Astra/Sol class are preserved', () => {
  assert.equal(reference.bank.models.length, 69);
  for (const model of ['gpt-6-astra', 'gpt-6.1-sol']) {
    const result = score(model, fixture['gpt-6-astra'], reference);
    const original = analyzeSharedOutputs(fixture['gpt-6-astra'], reference.bank, reference.detector);
    assert.equal(result.status, 'match');
    assert.equal(result.decision, 'scored');
    assert.equal(result.probability, original.results.find(r => r.model === 'gpt-6-astra').probability);
    assert.deepEqual(result.candidates, original.results.slice(0,5));
    assert.equal(result.probability_scope, 'reference-closed-set');
  }
});
test('mismatch probability is for requested class rather than confidence in the wrong model', () => {
  const result = score('gpt-6.1-sol',fixture['claude-haiku-4.5'],reference);
  assert.equal(result.status,'mismatch');
  assert.equal(result.prediction,'claude-haiku-4.5');
  assert.ok(result.probability < result.candidates[0].probability);
});
test('one or two valid samples estimate candidate and target probabilities against the full bank', () => {
  for (const model of models) for (const count of [1,2]) {
    const valid=fixture['gpt-6-astra'].slice(0,count);
    for(const outputs of [valid,[...valid,...Array(3-count).fill({text:'1 2 3',expected_count:300})]]) {
      const result=score(model,outputs,reference);
      const original=analyzeSharedOutputs(outputs,reference.bank,reference.detector,{allowPartial:true});
      assert.equal(result.status,'insufficient');assert.equal(result.decision,'partial');
      assert.equal(result.used_outputs,count);assert.equal(result.prediction,original.prediction);
      assert.deepEqual(result.candidates.map(({estimated_probability: _estimate,...candidate})=>candidate),original.results.slice(0,5));
      assert.equal(result.probability,null);assert.equal(result.probability_scope,null);
      assert.ok(result.candidates.every(c=>c.probability===null));
      const estimates=provisionalProbabilities(original.results.map(r=>r.score));
      assert.equal(result.estimated_probability_scope,'reference-closed-set');
      assert.equal(result.estimated_probability,estimates[original.results.findIndex(r=>r.model===result.expected_class_id)]);
      assert.deepEqual(result.candidates.map(c=>c.estimated_probability),estimates.slice(0,5));
      assert.ok(estimates.slice(0,5).reduce((a,b)=>a+b,0)<1);
    }
  }
});
test('provisional normalization preserves rank without overflow and rejects missing evidence', () => {
  const [a,b,c]=provisionalProbabilities([1000,999,999]);
  assert.ok(a>b && b===c);
  assert.ok(Math.abs(a+b+c-1)<1e-12);
  assert.equal(provisionalProbabilities([1,undefined]),null);
  assert.equal(provisionalProbabilities([1,Infinity]),null);
  assert.equal(provisionalProbabilities([1]),null);
});
test('empty or invalid samples have no candidates or fabricated match probability', () => {
  for (const outputs of [[],Array(3).fill({text:'1,2,3',expected_count:300})]) {
    const result=score('gpt-6-astra',outputs,reference);
    assert.equal(result.status,'insufficient'); assert.equal(result.probability,null);
    assert.ok(!('estimated_probability' in result));
    assert.equal(result.decision,'unscorable');assert.deepEqual(result.candidates,[]);
  }
  assert.throws(()=>score('gpt-5.5',fixture['gpt-6-astra'],reference),/unsupported_model/);
});
test('generates three independent supported-length challenges', () => {
  const challenges=generateChallenges(3);
  assert.equal(new Set(challenges.map(c=>c.expected_count)).size,3);
  assert.equal(new Set(challenges.map(c=>c.id)).size,3);
  assert.ok(challenges.every(c=>c.expected_count>=292 && c.expected_count<=332));
});

test('non-model-like numeric sequences cannot produce an identity or probability', () => {
  const output={text:Array.from({length:300},(_,i)=>i%355+1).join(' '),expected_count:300};
  for(const count of [1,2,3]) {
    const outputs=Array(count).fill(output);
    const result=score('gemini-4-carbon',outputs,reference);
    const original=analyzeSharedOutputs(outputs,reference.bank,reference.detector,{allowPartial:true});
    assert.equal(original.decision,'not_model');
    assert.equal(result.decision,original.decision);assert.equal(result.status,'insufficient');
    assert.equal(result.probability,null);assert.equal(result.prediction,'');
    assert.deepEqual(result.candidates,[]);
  }
});

test('Carbon native collection uses low effort and shares exact upstream scoring', async () => {
  let calls=0;
  const result=await detect({model:'gemini-4-carbon',format:'gemini',base_url:'https://mock.example',key:'secret'},async(url,_cfg,body)=>{
    assert.equal(url,'https://mock.example/v1beta/models/gemini-4-carbon:streamGenerateContent?alt=sse');
    assert.equal(body.generationConfig.thinkingConfig.thinkingLevel,'low');
    const text=fixture['gemini-4-carbon'][calls++].text;
    return Response.json({candidates:[{content:{parts:[{text:'hidden reasoning',thought:true},{text}]},finishReason:'STOP'}]});
  });
  const expected=score('gemini-4-carbon',fixture['gemini-4-carbon'],reference);
  assert.equal(calls,3);assert.equal(result.status,'match');assert.equal(result.expected_class,'gemini-4-carbon');
  assert.equal(result.probability,expected.probability);assert.deepEqual(result.candidates,expected.candidates);
});
test('uses targeted Responses requests, strict completion, and no retries or secret persistence', async () => {
  let calls=0;const requests=[];
  const transport=async(_url,config,body)=>{
    calls++;requests.push({config,body});
    if(calls===2)return Response.json({error:{message:'secret-key should not persist'}},{status:429});
    return Response.json({status:'completed',output:[{type:'message',role:'assistant',content:[{type:'output_text',text:fixture['gpt-6-astra'][0].text}]}]});
  };
  const result=await detect({base_url:'https://mock.example',key:'secret-key',model:'gpt-6.1-sol'},transport);
  assert.equal(calls,3);assert.equal(result.status,'insufficient');assert.equal(result.decision,'partial');assert.equal(result.probability,null);
  for(const {config,body} of requests){
    assert.equal(config.model,'gpt-6.1-sol');assert.deepEqual(body.reasoning,{effort:'low'});
    assert.equal(body.stream,true);assert.equal(body.store,false);assert.equal(body.max_output_tokens,8192);
    assert.ok(body.input[0].content.includes('355'));
  }
  assert.equal(result.samples[1].http_status,429);assert.ok(!JSON.stringify(result).includes('secret-key'));
});
test('configured private HTTP endpoints keep provider targeting and never follow redirects', async () => {
  const original=globalThis.fetch;let calls=0;
  globalThis.fetch=async(url,init)=>{
    calls++;assert.equal(url.href,'http://gateway.internal:8000/v1/responses');
    assert.equal(init.headers['X-Uni-API-Provider'],'test-provider');
    assert.equal(init.headers['X-Uni-API-Probe-Unconfigured-Model'],'true');
    assert.equal(init.headers.Authorization,'Bearer secret');assert.equal(init.redirect,'error');
    return Response.json({status:'completed',output:[{type:'message',role:'assistant',content:[{type:'output_text',text:fixture['gpt-6-astra'][0].text}]}]});
  };
  try {
    const result=await detect({base_url:'http://gateway.internal:8000',key:'secret',provider:'test-provider',allow_unconfigured:true,model:'gpt-6-astra'});
    assert.equal(calls,3);assert.equal(result.used_outputs,3);
  } finally {globalThis.fetch=original}
});
test('error SSE and truncated completion cannot count as complete samples', async () => {
  for(const sse of ['data: {"type":"response.output_text.delta","delta":"1 2 3"}\n\n','data: {"type":"error","message":"private"}\n\n']) {
    const result=await detect({base_url:'https://mock.example',key:'secret',model:'gpt-6-astra'},async()=>new Response(sse,{headers:{'content-type':'text/event-stream'}}));
    assert.equal(result.status,'error');assert.equal(result.probability,null);
  }
});

test('catalog Gemini fingerprints require an upstream reference and use its exact class', async () => {
  const catalog = JSON.parse(readFileSync(new URL('../model_catalog.json', import.meta.url)));
  const classes = JSON.parse(readFileSync(new URL('./models.json', import.meta.url)));
  const referenced = [];
  for (const entry of catalog.filter(p => p.model.startsWith('gemini-'))) {
    const id = entry.model === 'gemini-3.1-pro' ? 'gemini-3.1-pro-preview' : entry.model;
    if (!reference.detector.model_ids.includes(id)) {
      assert.equal(models.includes(entry.model), false);
      assert.equal(classes[entry.model], undefined);
      assert.throws(() => score(entry.model, fixture['gemini-4-argon'], reference), /unsupported_model/);
      let calls = 0;
      await assert.rejects(detect({model:entry.model,format:'gemini',base_url:'https://mock.example',key:'secret'},async()=>{calls++;return Response.json({});}), /unsupported_model/);
      assert.equal(calls, 0, 'a missing fingerprint reference must not start a paid probe');
      continue;
    }
    referenced.push(entry.model);
    assert.ok(models.includes(entry.model));
    const outputs = fixture[id], result = score(entry.model, outputs, reference);
    const original = analyzeSharedOutputs(outputs, reference.bank, reference.detector);
    assert.equal(classes[entry.model].class_id, id);
    assert.equal(result.status, 'match');
    assert.equal(result.expected_class, id);
    assert.equal(result.probability, original.results.find(r => r.model === id).probability);
    assert.deepEqual(result.candidates, original.results.slice(0,5));
    const mismatch = score(entry.model, fixture['gpt-6-astra'], reference);
    assert.equal(mismatch.status, 'mismatch');
    assert.ok(mismatch.probability < mismatch.candidates[0].probability);
  }
  assert.deepEqual(referenced.sort(), ['gemini-3.1-pro','gemini-3.8-flash','gemini-4-argon','gemini-4-carbon']);
});

test('Gemini native challenges use sequential requests, low Argon thinking, and visible text only', async () => {
  let active = 0, peak = 0, calls = 0;
  const result = await detect({model:'gemini-4-argon',base_url:'https://mock.example',key:'secret'},async(url,cfg,body)=>{
    assert.equal(url,'https://mock.example/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse');
    assert.deepEqual(body.generationConfig,{maxOutputTokens:8192,thinkingConfig:{thinkingLevel:'low'}});
    assert.equal(body.model,undefined); assert.ok(body.contents[0].parts[0].text.includes('355'));
    peak = Math.max(peak,++active);
    const text = fixture['gemini-4-argon'][calls++ % 3].text;
    await new Promise(resolve=>setTimeout(resolve,1)); active--;
    const payload = `data: ${JSON.stringify({candidates:[{index:0,content:{parts:[{text:'private thinking',thought:true}]}}]})}\r\n\r\ndata: ${JSON.stringify({candidates:[{index:0,content:{parts:[{text}]},finishReason:'STOP'}]})}\r\n\r\n`;
    const bytes = new TextEncoder().encode(payload);
    return new Response(new ReadableStream({start(controller){for(let i=0;i<bytes.length;i+=7)controller.enqueue(bytes.slice(i,i+7));controller.close()}}),{headers:{'Content-Type':'text/event-stream'}});
  });
  assert.equal(calls,3);assert.equal(peak,1);assert.equal(result.status,'match');
  assert.ok(!JSON.stringify(result).includes('private thinking'));
  for (const model of ['gemini-3.1-pro','gemini-3.8-flash']) {
    const collected = await collect({model,format:'gemini',base_url:'https://mock.example',key:'secret'},async(_url,_cfg,body)=>{
      assert.equal(body.generationConfig.thinkingConfig,undefined);
      return Response.json({candidates:[{content:{parts:[{text:'1 2 3'}]},finishReason:'STOP'}]});
    });
    assert.equal(collected.samples.filter(s=>s.state==='done').length,3);
  }
});

test('Gemini truncation, safety blocks, errors and reasoning-only outputs never become mismatch', async () => {
  const text = fixture['gemini-4-argon'][0].text;
  for (const payload of [
    {candidates:[{content:{parts:[{text}]}}]},
    {candidates:[{content:{parts:[{text}]},finishReason:'MAX_TOKENS'}]},
    {candidates:[{content:{parts:[{text,thought:true}]},finishReason:'STOP'}]},
    {candidates:[{content:{parts:[{functionCall:{name:'fake'}}]},finishReason:'STOP'}]},
    {promptFeedback:{blockReason:'SAFETY'}},
    {error:{message:'do not persist this'}}
  ]) {
    let calls=0;
    const result=await detect({model:'gemini-4-argon',format:'gemini',base_url:'https://mock.example',key:'secret'},async()=>{calls++;return new Response(`data: ${JSON.stringify(payload)}\n\n`,{headers:{'Content-Type':'text/event-stream'}})});
    assert.equal(calls,3);assert.equal(result.status,'error');assert.equal(result.probability,null);
    assert.ok(!JSON.stringify(result).includes('do not persist this'));
  }
  await assert.rejects(completeGemini({model:'gemini-4-argon',baseUrl:'https://mock.example',effort:'low'},'test',async()=>Response.json({error:{message:'private'}},{status:429})),e=>e.httpStatus===429);
});

test('Gemini Chat Completions compatibility preserves requested model and reference effort', async()=>{
  let calls=0;
  const result=await detect({model:'gemini-4-argon',format:'openai',base_url:'https://mock.example',key:'secret'},async(url,_cfg,body)=>{
    assert.equal(url,'https://mock.example/v1/chat/completions');assert.equal(body.model,'gemini-4-argon');
    assert.equal(body.reasoning_effort,'low');assert.equal(body.max_tokens,8192);
    return Response.json({choices:[{message:{content:fixture['gemini-4-argon'][calls++%3].text},finish_reason:'stop'}]});
  });
  assert.equal(calls,3);assert.equal(result.status,'match');
});
