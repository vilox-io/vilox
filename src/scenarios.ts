import { isDeepStrictEqual } from 'node:util';
import { PatchSchema, RuleSchema, ScenarioSchema, type Patch, type MockRule, type Scenario } from './contracts.js';
import { digest, id } from './store.js';

const forbidden = new Set(['__proto__', 'prototype', 'constructor']);
export function pointerParts(pointer: string): string[] {
  if (pointer === '') return [];
  if (!pointer.startsWith('/')) throw new Error('Field paths must use JSON Pointer');
  return pointer.slice(1).split('/').map(part => {
    if (/~(?:[^01]|$)/.test(part)) throw new Error('Invalid JSON Pointer escape');
    const s = part.replaceAll('~1', '/').replaceAll('~0', '~');
    if (forbidden.has(s)) throw new Error('Unsafe property in field path'); return s;
  });
}
export function getField(root: unknown, pointer: string): { exists: boolean; value?: unknown } {
  let value: any = root;
  for (const p of pointerParts(pointer)) {
    if (value === null || typeof value !== 'object' || !Object.hasOwn(value, p)) return { exists: false };
    value = value[p];
  }
  return { exists: true, value };
}
export function patchValue(input: unknown, patches: Patch[]): unknown {
  let output = structuredClone(input);
  for (const raw of patches) {
    const p = PatchSchema.parse(raw); const parts = pointerParts(p.path);
    if(p.op==='assert_unset'){
      if(!parts.length||p.value!==undefined||p.selector)throw Error('Unset guard requires a field path without value or selector');
      const current=getField(input,p.path);
      if(current.exists&&current.value!==null&&!(Array.isArray(current.value)&&current.value.length===0))throw Error('Ad target is occupied: '+p.path);
      continue;
    }
    if (p.op === 'assert_no_view_ad') { if (p.path !== '/cm' || p.value !== undefined) throw new Error('View ad guard requires /cm without a value'); continue; }
    if (p.op === 'assert_no_feed_ad') { if (!/^\/data\/items\/(0|[1-9]\d*)$/.test(p.path) || p.value !== undefined) throw new Error('Feed ad guard requires an item index without a value'); continue; }
    if (p.op === 'inject_feed_item') {
      if (!/^\/data\/items\/(0|[1-9]\d*)$/.test(p.path)) throw new Error('Feed injection requires an item index');
      const current=getField(output,p.path).value as any;
      if (!current || typeof current!=='object' || current.idx===undefined || current.ad_info!=null || current.adInfo!=null) throw new Error('Feed slot is absent, occupied or lacks its cursor');
      if (!p.value || typeof p.value!=='object' || Array.isArray(p.value)) throw new Error('Feed injection requires an item');
      const candidate=structuredClone(p.value) as Record<string,unknown>; candidate.idx=current.idx;
      output=patchValue(output,[{op:'replace',path:p.path,value:candidate}]); continue;
    }
    if (p.op === 'inject_story_item') {
      if (!/^\/data\/items\/(0|[1-9]\d*)$/.test(p.path)) throw new Error('Story injection requires an item index');
      const current=getField(output,p.path).value as any;
      if (!current || typeof current!=='object' || Array.isArray(current) || current.ad_info!=null || current.adInfo!=null) throw new Error('Story slot is absent or occupied');
      if (!p.value || typeof p.value!=='object' || Array.isArray(p.value) || !(p.value as any).ad_info || typeof (p.value as any).ad_info!=='object' || Array.isArray((p.value as any).ad_info)) throw new Error('Story injection requires an advertising item');
      output=patchValue(output,[{op:'replace',path:p.path,value:p.value}]); continue;
    }
    if (p.op !== 'remove' && !Object.hasOwn(p, 'value')) throw new Error(`${p.op} needs a value`);
    if (p.op === 'test') { if (!isDeepStrictEqual(getField(output, p.path), { exists: true, value: p.value })) throw new Error(`Patch precondition failed: ${p.path}`); continue; }
    if (!parts.length) { if (p.op === 'remove') throw new Error('Cannot remove entire fixture'); output = structuredClone(p.value); continue; }
    const key = parts.pop()!;
    let parent: any = output;
    for (const token of parts) {
      if (parent === null || typeof parent !== 'object' || !Object.hasOwn(parent, token)) throw new Error(`Missing patch parent: ${p.path}`);
      parent = parent[token];
    }
    if (parent === null || typeof parent !== 'object') throw new Error(`Invalid patch parent: ${p.path}`);
    if (Array.isArray(parent)) {
      if (key !== '-' && !/^(0|[1-9]\d*)$/.test(key)) throw new Error('Invalid array index');
      const i = key === '-' ? parent.length : Number(key);
      if (i > parent.length || (p.op !== 'add' && i >= parent.length)) throw new Error('Array index out of range');
      if (p.op === 'add') parent.splice(i, 0, structuredClone(p.value));
      else if (p.op === 'remove') parent.splice(i, 1);
      else parent[i] = structuredClone(p.value);
    } else {
      if (p.op !== 'add' && !Object.hasOwn(parent, key)) throw new Error(`Missing patch target: ${p.path}`);
      if (p.op === 'remove') delete parent[key]; else parent[key] = structuredClone(p.value);
    }
  }
  return output;
}
export function createScenario(projectId: string, name: string, rules: MockRule[], changes: { ruleId: string; patches: Patch[] }[] = [], caseIds: string[] = [], strictHosts: string[] = []): Scenario {
  const baseline = rules.map(r => RuleSchema.parse(r));
  const result = structuredClone(baseline);
  const seen = new Set<string>();
  for (const r of result) { if (seen.has(r.id)) throw new Error('Duplicate rule ID'); seen.add(r.id); }
  for (const change of changes) {
    const rule = result.find(r => r.id === change.ruleId); if (!rule) throw new Error(`Unknown rule ${change.ruleId}`);
    for(const patch of change.patches){
      if(patch.selector){
        if(rule.mode!=='pb_patch')throw new Error('PB list selectors require a pb_patch rule');
        const collection=pointerParts(patch.selector.collection),target=pointerParts(patch.path);
        if(target.length<=collection.length||collection.some((part,i)=>part!==target[i])||!/^(0|[1-9]\d*)$/.test(target[collection.length]!))throw new Error('PB selector must bind the baseline list index in its patch path');
        const list=getField(rule.body,patch.selector.collection).value;
        if(!Array.isArray(list))throw new Error('PB selector collection is not a baseline list');
        const matches=list.flatMap((item,i)=>isDeepStrictEqual(getField(item,patch.selector!.field),{exists:true,value:patch.selector!.equals})?[i]:[]);
        if(matches.length!==1||matches[0]!==Number(target[collection.length]))throw new Error('PB selector must identify exactly the baseline target');
      }
    }
    rule.body = patchValue(rule.body, change.patches);
    if (rule.mode === 'pb_patch' || rule.mode === 'json_patch') {
      if (change.patches.some(p => !p.path.startsWith('/'))) throw new Error('PB fields require an explicit JSON Pointer');
      rule.patches.push(...change.patches.map(p => PatchSchema.parse(p)));
    }
  }
  for (const rule of result) if ((rule.mode === 'pb_patch' || rule.mode === 'json_patch') && rule.patches.length === 0) throw new Error('Typed patch scenario needs at least one field patch');
  const content = { projectId, baselineHash: digest(baseline), rules: result, patches: changes, caseIds, strictHosts };
  return ScenarioSchema.parse({ ...content, id: id('scene'), name, notes: '', createdAt: new Date().toISOString(), hash: digest(content) });
}
export function validateScenario(scenario: Scenario) {
  ScenarioSchema.parse(scenario);
  const { projectId, baselineHash, rules, patches, caseIds, strictHosts } = scenario;
  if (digest({ projectId, baselineHash, rules, patches, caseIds, strictHosts }) !== scenario.hash) throw new Error('Scenario content changed after materialization');
}
export function importHassan(items: any[]): MockRule[] {
  return items.map((r, i) => {
    if (r.advanced_mode) throw new Error(`Rule ${r.id}: advanced filters require an explicit adapter`);
    if (r.query || r.port || r.mapped_response_ecode || r.mapped_response_headers || r.mapped_response_trailers) throw new Error(`Rule ${r.id}: extra matching/response semantics require an explicit adapter; nothing was discarded`);
    if (!r.host || String(r.path).startsWith('reg:')) throw new Error(`Rule ${r.id}: explicit host and path required`);
    const body = typeof r.mapped_response_object === 'string' ? JSON.parse(r.mapped_response_object) : r.mapped_response_object;
    return RuleSchema.parse({ id: `hassan_${r.id ?? i}`, host: r.host, path: r.path,
      method: r.method || 'POST', protocol: r.protocol === 'grpc' || /\/[^/]+\.[^/]+\//.test(r.path) ? 'grpc' : 'json', body,
      status: r.mapped_response_status || 200, delayMs: r.delay || 0 });
  });
}
