// Read-only production audit. The seed supplies a credential for the named
// gateway; policy always comes from that gateway, not from the local seed.
import {createHash} from 'node:crypto';
import {readFileSync, writeFileSync} from 'node:fs';
import {parse} from 'yaml';
import {pathToFileURL} from 'node:url';

const idFor = token => 'key-' + createHash('sha256').update(token.trim()).digest('hex');
const equal = (a,b) => JSON.stringify(a) === JSON.stringify(b);
const sorted = values => [...values].sort();
const ruleNames = key => {
  const list = (Array.isArray(key.model) ? key.model : []).flatMap(rule =>
    typeof rule === 'string' ? [rule] : Object.keys(rule ?? {}).sort().slice(0,1));
  return list.length ? list : ['all'];
};

export function auditRoutes(directory, config, controls) {
  const configured = new Map(config.api_keys.map(key => [key.api.trim(), key]));
  const byID = new Map([...configured].map(([token,key]) => [idFor(token), key]));
  const keys = new Map(directory.keys.map(k => [k.id,k]));
  // The gateway adds an implicit provider/* rule for each Key-owned import
  // during overlay, even if /v1/api_config has no wildcard for this model.
  const owned = new Map((controls.temporary_channels ?? []).map(p => [p.provider,p.api_key_id]));
  const rows = directory.groups.filter(g => g.legacy_key_id).map(group => {
    const owner = keys.get(group.legacy_key_id);
    const configuredKey = byID.get(group.legacy_key_id);
    const model = group.model;
    const before = {order:group.channels, disabled:sorted(group.disabled), bound:owner?.models[model] === group.id,
      keyEnabled:owner?.enabled ?? false, modelPaused:owner?.disabled_models?.includes(model) ?? false};
    const after = {...before, order:[...new Set(before.order)], disabled:before.disabled.filter(p => before.order.includes(p))};
    const reasons = new Set();
    const consumers = directory.keys.filter(k => k.models[model] === group.id);
    if (!configuredKey || !before.bound || consumers.length !== 1) reasons.add('binding_unverified');
    if (!before.keyEnabled || before.modelPaused || !before.order.length || !equal(before,after)) reasons.add('access_or_membership_unverified');
    if (before.order.some(p => !directory.providers[p]?.includes(model))) reasons.add('catalog_mismatch');
    const applicable = controls.rules.filter(r => (!r.api_key_id || r.api_key_id === owner?.id) && (!r.model || r.model === model));
    const hasFixedOverride = applicable.some(r => r.order?.length);
    if (before.order.some(p => owned.get(p) === owner?.id && owned.has(p))) {
      reasons.add('dynamic_membership');
      reasons.add('implicit_owned_import');
    }
    if (configuredKey) {
      const prefs = configuredKey.preferences ?? {};
      const algorithm = (prefs.SCHEDULING_ALGORITHM ?? prefs.api_key_schedule_algorithm ?? 'fixed_priority').toString().trim().toLowerCase();
      if (algorithm !== 'fixed_priority') reasons.add('non_fixed_scheduler');
      const weights = new Set(Object.keys(configuredKey.weights ?? {}));
      for (const rule of Array.isArray(configuredKey.model) ? configuredKey.model : [])
        if (rule && typeof rule === 'object') for (const item of Object.keys(rule)) weights.add(item);
      if (before.order.some(p => weights.has(`${p}/${model}`) || weights.has(`${p}/*`))) reasons.add('weighted_routing');
      const visited = new Set();
      const walk = key => {
        if (visited.has(key)) return;
        visited.add(key);
        for (const raw of ruleNames(key)) {
          const rule = raw.trim();
          const slash = rule.indexOf('/');
          if (slash === -1) {
            if (rule === 'all' || rule === model || rule === `<${model}>`) reasons.add('dynamic_membership');
            continue;
          }
          const alias = rule.slice(0,slash), selected = rule.slice(slash+1);
          if (selected !== '*' && selected !== model) continue;
          if (configured.has(alias)) {
            const child = configured.get(alias);
            reasons.add('nested_key');
            if (child.preferences?.rate_limit != null) reasons.add('nested_key_rate_limit');
            walk(child);
          } else if (selected === '*' && directory.providers[alias]?.includes(model)) reasons.add('dynamic_membership');
        }
      };
      walk(configuredKey);
    }
    return {key:owner?.name ?? '(unknown)',keyID:group.legacy_key_id,groupID:group.id,model,group:group.name,before,after,
      sameMembers:equal(sorted(before.order),sorted(after.order)),sameOrder:equal(before.order,after.order),
      sameDisabled:equal(before.disabled,after.disabled),sameConfiguredPermission:before.bound && before.keyEnabled && !before.modelPaused,
      hasFixedOverride, blockers:[...reasons].sort(), pilotCandidate:reasons.size === 0};
  });
  return rows.sort((a,b) => Number(b.key === '0-0')-Number(a.key === '0-0') || a.key.localeCompare(b.key) || a.model.localeCompare(b.model));
}

async function main() {
  const [seedPath, base, reportPath] = process.argv.slice(2);
  if (!seedPath || !base || !reportPath || new URL(base).protocol !== 'https:') throw new Error('usage: node scripts/audit-route-group-migration.mjs <gateway-admin-seed.yaml> <https-gateway-origin> <report.json>');
  const seed = parse(readFileSync(seedPath,'utf8'));
  const admin = seed.api_keys.find(k => k.role === 'admin');
  if (!admin?.api) throw new Error('No admin credential in seed');
  const get = async (path, query, token = admin.api) => {
    const url = new URL(path,base);
    if (query) url.search = new URLSearchParams(query).toString();
    const res = await fetch(url,{headers:{Authorization:`Bearer ${token}`},redirect:'error',signal:AbortSignal.timeout(20000)});
    if (!res.ok) throw new Error(`${path}: HTTP ${res.status}`);
    return res.json();
  };
  const start = await get('/v1/channel-controls');
  const [directory,{api_config:config}] = await Promise.all([get('/v1/route-groups'),get('/v1/api_config')]);
  const rows = auditRoutes(directory,config,start);
  const credentials = new Map(config.api_keys.map(k => [idFor(k.api), k.api]));
  for (const key of directory.keys) {
    const groupModels = new Set(directory.groups.filter(g => g.legacy_key_id === key.id).map(g => g.model));
    if (groupModels.size === 0) continue;
    const [publicCatalog, listed] = await Promise.all([
      get('/v1/model-channels',{api_key_id:key.id,endpoint:'all',stream:'all'}),
      (key.enabled && credentials.has(key.id)) ? get('/v1/models',null,credentials.get(key.id)) : null,
    ]);
    if (publicCatalog.api_key_id !== key.id || !Array.isArray(publicCatalog.data)) throw new Error(`Could not verify route catalogue for ${key.name}`);
    const listedModels = Array.isArray(listed?.data) ? new Set(listed.data.map(m=>m.id)) : null;
    for (const row of rows.filter(r => r.keyID === key.id && groupModels.has(r.model))) {
      const current = publicCatalog.data.filter(c => c.model === row.model);
      const order = current.map(c => c.provider);
      row.catalog = {order, exposed:current.length > 0, listedByCallingKey:listedModels?.has(row.model) ?? null,
        eligible:current.filter(c => c.eligible).map(c => c.provider),
        disabled:sorted(current.filter(c => c.reason === 'temporarily_disabled').map(c => c.provider))};
      if (!equal(order,row.before.order) || !equal(row.catalog.disabled,row.after.disabled) ||
          row.catalog.exposed !== row.sameConfiguredPermission || row.catalog.listedByCallingKey !== row.sameConfiguredPermission) {
        row.blockers.push('observed_catalog_differs_from_fixed_projection');
        row.pilotCandidate = false;
      }
    }
  }
  const end = await get('/v1/channel-controls');
  if (start.revision !== directory.revision || start.revision !== end.revision || start.config_revision !== end.config_revision) throw new Error('Gateway configuration changed during audit; no report written');
  const summary = {groups:directory.groups.length,inherited:rows.length,startupRestore:directory.startup_restore,
    managedConfigRevision:start.managed_config_revision ?? null,
    byKey:Object.fromEntries([...new Set(rows.map(r=>r.key))].map(key=>{
      const targets = rows.filter(r=>r.key===key);
      return [key,{inherited:targets.length,candidates:targets.filter(r=>r.pilotCandidate).length}];
    })), blockers:Object.fromEntries(sorted(new Set(rows.flatMap(r=>r.blockers))).map(reason=>[reason,rows.filter(r=>r.blockers.includes(reason)).length])),
    candidates:rows.filter(r=>r.pilotCandidate).map(({key,model,before})=>({key,model,channels:before.order.length}))};
  const reportRows = rows.map(({keyID,groupID,...row}) => row);
  writeFileSync(reportPath,JSON.stringify({checkedAt:new Date().toISOString(),summary,rows:reportRows},null,2)+'\n',{mode:0o600,flag:'wx'});
  console.log(JSON.stringify(summary,null,2));
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) await main();
