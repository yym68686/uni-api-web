import {createHash} from 'node:crypto';
import assert from 'node:assert/strict';
import {test} from 'node:test';
import {auditRoutes} from './audit-route-group-migration.mjs';

test('distinguishes explicit members from wildcard, weighted, nested and implicit owned imports', () => {
  const id = 'key-' + createHash('sha256').update('fixture').digest('hex');
  const names = ['fixed','wild','weighted','nested','owned'];
  const channels = ['a','b','c','d','e'];
  const directory = {
    keys:[{id,name:'0-0',enabled:true,models:Object.fromEntries(names.map(m=>[m,m]))}],
    groups:names.map((model,i)=>({id:model,name:model,model,channels:[channels[i]],disabled:[],legacy_key_id:id})),
    providers:Object.fromEntries(channels.map((p,i)=>[p,[names[i]]])),
  };
  const config = {api_keys:[
    {api:'fixture',model:['a/fixed','b/*',{'c/weighted':2},'child/nested']},
    {api:'child',model:['d/nested'],preferences:{rate_limit:'2/min'}},
  ]};
  const rows = new Map(auditRoutes(directory,config,{rules:[],temporary_channels:[{provider:'e',api_key_id:id}]}).map(r=>[r.model,r]));
  assert.equal(rows.get('fixed').pilotCandidate,true);
  assert.deepEqual(rows.get('wild').blockers,['dynamic_membership']);
  assert.deepEqual(rows.get('weighted').blockers,['weighted_routing']);
  assert.deepEqual(rows.get('nested').blockers,['nested_key','nested_key_rate_limit']);
  assert.deepEqual(rows.get('owned').blockers,['dynamic_membership','implicit_owned_import']);
});
