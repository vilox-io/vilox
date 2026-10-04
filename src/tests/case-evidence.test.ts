import test, { describe } from 'node:test';
import assert from 'node:assert/strict';
import { bytesHash, canonicalJson, jsonHash, type CaseExecutionPorts, type CaseExecutionResult, type CaseManifest, type EvidenceRef, type Json } from '@vela/wright';
import { bothScopes, executionFixture } from './support/case-fixture.js';

function eventB(m: CaseManifest, operator: 'count' | 'equals' = 'count', expected: Json = 1) {
  const b = m.checks[1]!; b.kind = 'event'; b.expectation = { versionId: 'e-event-2', operator, operatorVersion: `${operator}-v1`, normalizerVersion: 'identity-v1', selector: { event: 'booking', card: 85 }, expected, requiredEvidenceKinds: ['event_window'] };
}
const eventBody = (matcher: string) => `export const state={};export async function runCase(ctx){
  const A=await ctx.scopes.run('A',async s=>{await s.actions.back();});
  await ctx.checks.run('ga',{verifies:[A]},async g=>{await g.check('a',async c=>{c.expect(await c.captureUI()).ui('condition');});});
  const B=await ctx.scopes.run('B',async s=>{await s.actions.back();});
  await ctx.checks.run('gb',{verifies:[B]},async g=>{await g.check('b',async c=>{const e=await c.capture();${matcher}});});
}`;
const qualified = (out: CaseExecutionResult) => out.scopeEligibility.filter(e => e.proposal).length;

test('count uses the current selected event collection, durable immutable bytes and exact filter/run/provenance', async t => {
  const f = await executionFixture(t, eventBody(`state.e=e;c.expect(e).toHaveCount('condition',1);`), { manifest: m => eventB(m) });
  const inputs: unknown[] = [], capture = f.ports.capture!.capture;
  f.ports.capture = { capture: async (input, signal) => { inputs.push(input); return capture(input, signal); } };
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'passed', canonicalJson(out.result)); assert.equal(qualified(out), 2);
  const check = out.result.checks.find(c => c.checkId === 'b')!, evidence = check.evidence[0]!;
  assert.equal(check.matchers[0]!.actual, 1); assert.equal(evidence.kind, 'event_window');
  assert.deepEqual(JSON.parse(f.w.assets.artifacts.read(evidence.artifact).toString()), [{ event: 'booking', card: 85 }]);
  if (evidence.kind === 'event_window') { assert.equal(evidence.filterHash, jsonHash(f.m.checks[1]!.expectation.selector)); assert.equal(evidence.runIdentityHash, f.w.runs.evidenceIdentity(f.grant.attemptId, f.grant.generation)); }
  assert.equal(evidence.provenance!.checkInstanceId, check.checkInstanceId); assert.deepEqual(evidence.provenance!.scopeInstanceIds, check.scopeInstanceIds);
  assert.equal(inputs.length, 1); assert.ok(Object.isFrozen(f.exports.state && (f.exports.state as { e: unknown }).e));
});

test('equality executes canonical full equality, not a callback boolean or historical result', async t => {
  const f = await executionFixture(t, eventBody(`c.expect(e).toEqual('condition',[{card:85,event:'booking'}]);return false;`), { manifest: m => eventB(m, 'equals', [{ event: 'booking', card: 85 }]) });
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'passed'); assert.equal(qualified(out), 2);
});

for (const [name, call, change] of [
  ['empty-callback', 'return true;', false],
  ['empty-matcher-set', 'c.expect(e);', false],
  ['omitted-required-matcher', "c.expect(e).toHaveCount('condition',1);", true],
  ['changed-expectation', "try{c.expect(e).toHaveCount('condition',0);}catch{}", false],
  ['changed-operator', "try{c.expect(e).toEqual('condition',1);}catch{}", false],
  ['changed-operator-version', "try{c.expect(e).toHaveCount('condition',1,{operatorVersion:'count-v999'});}catch{}", false],
  ['changed-normalizer', "try{c.expect(e).toHaveCount('condition',1,{normalizerVersion:'ignore-id-v1'});}catch{}", false],
  ['unknown-matcher-id', "try{c.expect(e).toHaveCount('invented',1);}catch{}", false],
  ['duplicate-matcher', "c.expect(e).toHaveCount('condition',1);try{c.expect(e).toHaveCount('condition',1);}catch{}", false],
  ['non-json-expectation-after-pass', "c.expect(e).toHaveCount('condition',1);try{c.expect(e).toHaveCount('condition',undefined);}catch{}", false],
] as const) test(`frozen matcher gate rejects ${name}`, async t => {
  const f = await executionFixture(t, eventBody(call), { manifest: m => { eventB(m); if (change) m.checks[1]!.matcherIds.push('second-obligation'); } });
  const out = await f.execute(); assert.notEqual(out.result.businessStatus, 'passed'); assert.equal(qualified(out), 0);
  if (!['empty-callback', 'empty-matcher-set', 'omitted-required-matcher'].includes(name)) assert.ok(out.result.diagnostics!.some(d => d.classification === 'contract'));
  const seal = out.facts.find(e => e.fact.kind === 'check.seal' && e.fact.result.checkId === 'b');
  if (seal?.fact.kind === 'check.seal') assert.notEqual(seal.fact.result.verdict, 'passed');
});

for (const attack of ['copied', 'forged-value', 'forged-empty', 'prior-occurrence', 'foreign-attempt']) test(`reference-owned evidence rejects ${attack} even when author catches`, async t => {
  const reuse = attack === 'prior-occurrence' ? `
    const B2=await ctx.scopes.run('B',async s=>{await s.actions.back();});
    await ctx.checks.run('gb',{verifies:[B2]},async g=>{await g.check('b',async c=>{await c.capture();try{c.expect(state.e).toHaveCount('condition',1);}catch{}});});` : '';
  const expression = attack === 'copied' ? '{...e}' : attack === 'forged-value' ? '{...e,value:[]}' : attack === 'forged-empty' ? '{value:[],evidence:[]}' : 'state.foreign';
  const body = eventBody(attack === 'prior-occurrence' ? `state.e=e;c.expect(e).toHaveCount('condition',1);` : `try{c.expect(${expression}).toHaveCount('condition',1);}catch{}`).replace(/\}\s*$/, reuse + '}');
  const f = await executionFixture(t, body, { manifest: m => eventB(m) });
  if (attack === 'foreign-attempt') {
    const prior = await executionFixture(t, eventBody(`state.e=e;c.expect(e).toHaveCount('condition',1);`), { manifest: m => eventB(m) });
    await prior.execute(); (f.exports.state as { foreign: unknown }).foreign = (prior.exports.state as { e: unknown }).e;
  }
  const out = await f.execute(); assert.equal(qualified(out), 0); assert.ok(out.result.diagnostics!.some(d => d.classification === 'evidence'));
});

for (const attack of ['wrong-filter', 'wrong-run', 'wrong-kind', 'value-byte-mismatch', 'partial-window', 'partial-integrity', 'artifact-readback-mismatch']) test(`rejects ${attack} capture/immutable evidence`, async t => {
  const f = await executionFixture(t, eventBody(`c.expect(e).toHaveCount('condition',1);`), { manifest: m => eventB(m) }), capture = f.ports.capture!.capture;
  f.ports.capture = { capture: async (input, signal) => {
    const reply = await capture(input, signal), details = reply.details as { kind: string; filterHash: string; runIdentityHash: string; windowComplete: boolean; integrity: string };
    if (attack === 'wrong-filter') details.filterHash = '0'.repeat(64);
    if (attack === 'wrong-run') details.runIdentityHash = '1'.repeat(64);
    if (attack === 'wrong-kind') return { ...reply, details: { kind: 'log', integrity: 'complete', streamId: 'foreign-source' } };
    if (attack === 'value-byte-mismatch') reply.value = [];
    if (attack === 'partial-window') details.windowComplete = false;
    if (attack === 'partial-integrity') details.integrity = 'partial';
    return reply;
  } };
  if (attack === 'artifact-readback-mismatch') {
    const read = f.ports.evidence.read; f.ports.evidence = { ...f.ports.evidence, read: async ref => { const bytes = await read(ref); return ref.mediaType === 'application/json' ? Buffer.concat([bytes, Buffer.from('changed')]) : bytes; } };
  }
  const out = await f.execute(); assert.notEqual(out.result.businessStatus, 'passed'); assert.equal(qualified(out), 0);
  if (!attack.startsWith('partial-')) assert.ok(out.result.diagnostics!.some(d => ['evidence', 'recorder'].includes(d.classification)));
});

for (const state of ['present-partial', 'absent-native-partial', 'absent-unproved-partial', 'ambiguous', 'known-disabled-partial', 'ancestor-clipped-actionable']) test(`current UI proof delegates Device semantics (${state}) rather than blanket treeComplete`, async t => {
  const conditionState = state.startsWith('absent') ? 'absent' : state === 'known-disabled-partial' ? 'enabled' : state === 'ancestor-clipped-actionable' ? 'actionable' : 'visible';
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, {
    manifest: m => { m.checks[1]!.expectation.expected = conditionState; if (conditionState === 'absent') m.checks[1]!.expectation.operator = 'absent'; },
    driver: driver => {
      const observe = driver.observe.bind(driver);
      driver.observe = async () => {
        const snapshot = await observe();
        if (state.includes('partial')) snapshot.treeComplete = false;
        if (state.startsWith('absent')) { snapshot.elements = snapshot.elements.filter(e => e.resourceId !== 'download'); if (state === 'absent-native-partial') snapshot.absenceProof = { selector: { resourceId: 'download' }, source: 'uitest-native-query' }; }
        if (state === 'ambiguous') snapshot.elements.push({ ...snapshot.elements[1]!, id: 'duplicate-' + driver.reads, nativeId: 'duplicate-native-' + driver.reads });
        if (state === 'known-disabled-partial') snapshot.elements[1]!.enabled = false;
        if (state === 'ancestor-clipped-actionable') { snapshot.visibilityModel = 'ancestor-clipped'; snapshot.elements[0]!.bounds = [0, 0, 5, 5]; snapshot.elements[0]!.scrollable = true; }
        return snapshot;
      };
    },
  });
  const out = await f.execute(), b = out.result.checks.find(c => c.checkId === 'b')!;
  assert.equal(b.verdict, ['present-partial', 'absent-native-partial'].includes(state) ? 'passed' : ['known-disabled-partial', 'ancestor-clipped-actionable'].includes(state) ? 'failed' : 'uncertain', canonicalJson(out.result));
  if (state === 'present-partial') assert.equal(qualified(out), 2);
  if (state === 'known-disabled-partial' || state === 'ancestor-clipped-actionable') { assert.equal(out.result.businessStatus, 'failed'); assert.equal(qualified(out), 1); }
  if (state === 'absent-native-partial') { const ref = b.evidence[0]!; assert.equal(ref.kind, 'ui_snapshot'); if (ref.kind === 'ui_snapshot') { assert.equal(ref.treeComplete, false); assert.equal(ref.absenceProof!.source, 'uitest-native-query'); } }
});

test('a rejected UI wait gets an explicitly new snapshot receipt, not last-history evidence or an action replay', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){
    const A=await ctx.scopes.run('A',async()=>{});await ctx.checks.run('ga',{verifies:[A]},async g=>{await g.check('a',async c=>{c.expect(await c.captureUI({wait:true,timeoutMs:100,stableMs:0})).ui('condition');});});
  }`, { manifest: m => { m.scopes = m.scopes.slice(0, 1); m.groups = m.groups.slice(0, 1); m.checks = m.checks.slice(0, 1); m.checks[0]!.expectation.expected = 'enabled'; }, driver: d => { d.enabled = false; } });
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'failed', canonicalJson(out.result)); assert.equal(f.driver.actions.length, 0);
  const requests = out.facts.flatMap(e => e.fact.kind === 'operation.intent' ? [e.fact] : []); assert.deepEqual(requests.map(r => r.deviceRequest!.method), ['wait', 'snapshot']);
  assert.equal(out.result.checks[0]!.evidence[0]!.provenance!.operationId, requests[1]!.operationId);
});

test('a frozen oracle is resolved only by ID/version/implementation bytes, with an actual tracked evaluator', async t => {
  const body = eventBody(`c.expect(e).oracle('condition',1);`);
  const f = await executionFixture(t, body, { manifest: m => { eventB(m); const b = m.checks[1]!; b.kind = 'custom'; b.expectation.operator = 'booking-oracle'; b.oracle = { id: 'registered-business', versionId: 'oracle-v2', implementationHash: bytesHash(Buffer.from(body)) }; } });
  let calls = 0;
  const oracle: NonNullable<CaseExecutionPorts['oracles']>[number] = { ...f.m.checks[1]!.oracle!, evaluate: async input => { calls++; await new Promise(r => setTimeout(r, 40)); return { verdict: Array.isArray(input.value) && input.value.length === input.expected ? 'passed' : 'failed', actual: 1 }; } };
  f.ports.oracles = [oracle];
  const out = await f.execute(); assert.equal(calls, 1); assert.equal(qualified(out), 0); assert.equal(out.result.businessStatus, 'uncertain');
  assert.ok(out.result.diagnostics!.some(d => d.classification === 'pending_work'));
});

test('awaited frozen oracle passes; changing its implementation hash blocks before body admission', async t => {
  const body = eventBody(`await c.expect(e).oracle('condition',1);`);
  for (const wrong of [false, true]) {
    const f = await executionFixture(t, body, { manifest: m => { eventB(m); const b = m.checks[1]!; b.kind = 'custom'; b.expectation.operator = 'booking-oracle'; b.oracle = { id: 'business', versionId: 'oracle-v1', implementationHash: bytesHash(Buffer.from(body)) }; } });
    f.ports.oracles = [{ ...f.m.checks[1]!.oracle!, ...(wrong ? { implementationHash: '0'.repeat(64) } : {}), evaluate: async input => ({ verdict: Array.isArray(input.value) && input.value.length === input.expected ? 'passed' : 'failed' }) }];
    const out = await f.execute(); assert.equal(out.result.businessStatus, wrong ? 'blocked' : 'passed', canonicalJson(out.result)); assert.equal(f.driver.actions.length, wrong ? 0 : 2);
  }
});

test('action-window evidence captured before a later global action is rejected even in the same named check', async t => {
  const f = await executionFixture(t, eventBody(`await ctx.actions.back();try{c.expect(e).toHaveCount('condition',1);}catch{}`), { manifest: m => eventB(m) });
  const out = await f.execute(); assert.equal(qualified(out), 0); assert.ok(out.result.diagnostics!.some(d => d.classification === 'evidence')); assert.equal(f.driver.actions.length, 3);
});
test('current owned semantic observation works once, then intervening action/capture invalidates it before another intent', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}
    const current=await ctx.page.snapshot({compact:false});await ctx.actions.act(current,{type:'back'});
    try{await ctx.actions.act(current,{type:'back'});}catch{}
  }`);
  const out = await f.execute(); assert.equal(f.driver.actions.length, 3); assert.equal(qualified(out), 0); assert.ok(out.result.diagnostics!.some(d => d.classification === 'evidence'));
  assert.equal(out.facts.filter(e => e.fact.kind === 'operation.intent' && e.fact.deviceRequest?.method === 'act').length, 1);
});

test('authentic current semantic actions reject a copied or superseded observation, with no native retry', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}
    const old=await ctx.page.snapshot({compact:false});await ctx.page.snapshot({compact:false});
    try{await ctx.actions.act(old,{type:'back'});}catch{}
    const current=await ctx.page.snapshot({compact:false});try{await ctx.actions.act({...current},{type:'back'});}catch{}
  }`);
  const out = await f.execute(); assert.equal(f.driver.actions.length, 2); assert.equal(qualified(out), 0); assert.ok(out.result.diagnostics!.some(d => d.classification === 'evidence'));
});

describe('Typed evidence sources', () => {
const schemaBytes = Buffer.from('fixture-descriptor-v1; not a production PB schema');
const baselineBytes = Buffer.from('fixture-image-baseline; not a production screenshot');
const actualBytes = Buffer.from('fixture-image-actual; not a production screenshot');
const configBytes = Buffer.from('{"algorithm":"fake-fixture-v1","threshold":0.96}');
const body = `export async function runCase(ctx){
  const A=await ctx.scopes.run('A',async s=>{await s.actions.back();});
  await ctx.checks.run('ga',{verifies:[A]},async g=>{await g.check('a',async c=>{c.expect(await c.captureUI()).ui('condition');});});
  const B=await ctx.scopes.run('B',async s=>{await s.actions.back();});
  await ctx.checks.run('gb',{verifies:[B]},async g=>{await g.check('b',async c=>{c.expect(await c.capture()).toHaveCount('condition',1);});});
}`;
function typedSource(m: CaseManifest, kind: 'pb' | 'visual') {
  const b = m.checks[1]!; b.kind = kind;
  b.expectation = { versionId: 'source-e2', operator: 'count', operatorVersion: 'count-v1', normalizerVersion: 'identity-v1', expected: 1,
    selector: kind === 'pb' ? { schemaHash: bytesHash(schemaBytes), field: 'bookings' } : { baselineHash: bytesHash(baselineBytes), configHash: bytesHash(configBytes) },
    requiredEvidenceKinds: [kind === 'pb' ? 'pb_message' : 'visual_comparison'] };
}
for (const [kind, attack] of [
  ['pb', 'none'], ['pb', 'changed-schema'], ['pb', 'unindexed-schema'], ['pb', 'missing-frozen-schema'],
  ['visual', 'none'], ['visual', 'changed-baseline'], ['visual', 'changed-config'], ['visual', 'unindexed-actual'], ['visual', 'missing-frozen-config'],
] as const) test(`typed ${kind} source preserves immutable dependency identity (${attack}); no guessed schema/baseline`, async t => {
  const f = await executionFixture(t, body, { manifest: m => {
    typedSource(m, kind);
    if (attack === 'missing-frozen-schema') delete (m.checks[1]!.expectation.selector as Record<string, unknown>).schemaHash;
    if (attack === 'missing-frozen-config') delete (m.checks[1]!.expectation.selector as Record<string, unknown>).configHash;
  } });
  for (const bytes of [schemaBytes, baselineBytes, actualBytes, configBytes]) if (!(attack === 'unindexed-schema' && bytes === schemaBytes)) f.w.assets.artifacts.putVerified(bytes);
  const alternative = f.w.assets.artifacts.putVerified(Buffer.from('indexed different version'));
  f.ports.capture = { capture: async input => {
    const value = [{ currentOperation: input.operationId }];
    const details = kind === 'pb' ? { kind: 'pb_message' as const, integrity: 'complete' as const, flowId: 'actual-flow', schemaHash: attack === 'changed-schema' ? alternative.hash : bytesHash(schemaBytes) }
      : { kind: 'visual_comparison' as const, integrity: 'complete' as const, baselineHash: attack === 'changed-baseline' ? alternative.hash : bytesHash(baselineBytes), configHash: attack === 'changed-config' ? alternative.hash : bytesHash(configBytes), actualHash: attack === 'unindexed-actual' ? 'f'.repeat(64) : bytesHash(actualBytes) };
    return { value, bytes: Buffer.from(canonicalJson(value)), mediaType: 'application/json', details };
  } };
  const out = await f.execute();
  if (attack === 'none') {
    assert.equal(out.result.businessStatus, 'passed', canonicalJson(out.result)); assert.equal(out.scopeEligibility.filter(e => e.proposal).length, 2);
    const ref: EvidenceRef = out.result.checks.find(c => c.checkId === 'b')!.evidence[0]!;
    if (ref.kind === 'pb_message') assert.equal(ref.schemaHash, bytesHash(schemaBytes));
    if (ref.kind === 'visual_comparison') { assert.equal(ref.baselineHash, bytesHash(baselineBytes)); assert.equal(ref.actualHash, bytesHash(actualBytes)); assert.equal(ref.configHash, bytesHash(configBytes)); }
  } else {
    assert.notEqual(out.result.businessStatus, 'passed'); assert.equal(out.scopeEligibility.filter(e => e.proposal).length, 0);
    if (attack.startsWith('missing-frozen-')) { assert.equal(out.result.businessStatus, 'blocked'); assert.equal(f.driver.actions.length, 0); }
    else assert.ok(out.result.diagnostics!.some(d => ['evidence', 'recorder'].includes(d.classification)));
  }
});
});
