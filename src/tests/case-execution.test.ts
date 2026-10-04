import test from 'node:test';
import assert from 'node:assert/strict';
import { CaseContext, CaseExecutor, evaluateScopeEligibility, deriveCheckObligations, canonicalJson, jsonHash, type AttemptFact } from '@vela/wright';
import { executionFixture, bothScopes, uiCheck } from './support/case-fixture.js';

const proposals = (out: Awaited<ReturnType<typeof CaseExecutor.execute>>) => out.scopeEligibility.flatMap(e => e.proposal ? [e.proposal] : []);

test('actual async export executes mixed page/action/goal/scope/check callbacks in author order over SDK daemon and SQLite', async t => {
  const f = await executionFixture(t, `export const state=[];
    export async function runCase(ctx) {
      state.push('body'); await ctx.actions.back();
      const observation=await ctx.page.snapshot({compact:false}); state.push(observation.operationId);
      const A=await ctx.agent.act('A', {card:ctx.parameters.card}); state.push('A');
      await ctx.checks.run('ga',{verifies:[A]},async group=>{state.push('ga');await group.check('a',async check=>{check.expect(await check.captureUI()).ui('condition');});});
      await ctx.page.getById('download').fill('business input'); state.push('fill');
      const B=await ctx.scopes.run('B',async scope=>{await scope.page.getById('download').click();}); state.push('B');
      await ctx.checks.run('gb',{verifies:[B]},async group=>{state.push('gb');await group.check('b',async check=>{check.expect(await check.captureUI()).ui('condition');});});
      state.push(Object.keys(ctx).sort());
    }`);
  const goals: unknown[] = [];
  f.ports.goal = { supportedModes: ['learn'], execute: async (goal, scope) => { goals.push([goal, scope.slots, scope.parameters]); await scope.actions.back(); return { status: 'completed' }; } };
  const out = await f.execute();
  assert.equal(out.result.businessStatus, 'passed', canonicalJson(out.result));
  assert.deepEqual(f.driver.actions.map(a => a.type), ['back', 'back', 'fill', 'tap']);
  const state = f.exports.state as unknown[];
  assert.deepEqual(state.filter(v => typeof v === 'string' && !v.startsWith('op_')), ['body', 'A', 'ga', 'fill', 'B', 'gb']);
  assert.deepEqual(goals, [[{ id: 'A', text: 'First author goal' }, { card: 85 }, { card: 85 }]]);
  assert.equal((state.at(-1) as string[]).includes('device'), false); assert.equal((state.at(-1) as string[]).includes('recorder'), false);
  assert.equal(proposals(out).length, 2); assert.equal(out.result.publications.length, 0);
  assert.ok(Object.isFrozen(out)); assert.ok(Object.isFrozen(proposals(out)[0]));
  const durable = f.w.runs.facts(f.grant.attemptId), sdk = await f.session.history();
  assert.deepEqual(out.facts, durable);
  for (const { fact, receipt } of durable) if (fact.kind === 'operation.receipt' && fact.sdkReceipt) {
    const native = sdk.find(r => r.id === fact.operationId)!;
    assert.deepEqual(fact.sdkReceipt, JSON.parse(JSON.stringify(native)));
    const intent = durable.find(e => e.fact.kind === 'operation.intent' && e.fact.operationId === fact.operationId)!;
    assert.ok(intent.receipt.serverSequence < receipt.serverSequence);
    for (const evidence of fact.evidence) { assert.equal(evidence.provenance!.operationId, native.id); assert.equal(evidence.provenance!.parameterHash, f.m.parameters.hash); f.w.assets.artifacts.read(evidence.artifact); }
  }
  assert.deepEqual(evaluateScopeEligibility({ manifest: f.m, grant: f.grant, facts: durable, close: out.close, cancelRequested: false, pendingOperationIds: [] }), out.scopeEligibility);
  assert.equal(f.w.runs.getAttempt(f.grant.attemptId).phase, 'sealed');
});

test('repeated occurrences are independent and source order does not collapse A1/A2', async t => {
  const f = await executionFixture(t, `export const state=[];export async function runCase(ctx){
    for(let i=0;i<2;i++){const A=await ctx.scopes.run('A',async s=>{await s.actions.back();});state.push(A);
      await ctx.checks.run('ga',{verifies:[A]},async g=>{await g.check('a',async c=>{c.expect(await c.captureUI()).ui('condition');});});}
    const B=await ctx.scopes.run('B',async s=>{await s.actions.back();});
    await ctx.checks.run('gb',{verifies:[B]},async g=>{await g.check('b',async c=>{c.expect(await c.captureUI()).ui('condition');});});
  }`);
  const out = await f.execute(), handles = f.exports.state as { scopeInstanceId: string; occurrence: number }[];
  assert.equal(out.result.businessStatus, 'passed'); assert.equal(proposals(out).length, 3);
  assert.notEqual(handles[0]!.scopeInstanceId, handles[1]!.scopeInstanceId); assert.deepEqual(handles.map(h => h.occurrence), [1, 2]);
  assert.deepEqual(out.result.checks.filter(c => c.groupId === 'ga').map(c => c.occurrence), [1, 2]);
  assert.equal(new Set(out.result.checks.map(c => c.checkInstanceId)).size, 3);
});

test('shared group binds explicit A2+B1, not a Cartesian product, and A1 missing its group stays owed', async t => {
  const f = await executionFixture(t, `export const state=[];export async function runCase(ctx){
    const A1=await ctx.scopes.run('A',async s=>{await s.actions.back();});
    const A2=await ctx.scopes.run('A',async s=>{await s.actions.back();});
    const B1=await ctx.scopes.run('B',async s=>{await s.actions.back();});state.push(A1,A2,B1);
    await ctx.checks.run('shared',{verifies:[A2,B1]},async g=>{await g.check('shared-check',async c=>{c.expect(await c.captureUI()).ui('condition');});});
  }`, { manifest: m => { m.checks = [uiCheck(m, 'shared-check')]; m.groups = [{ id: 'shared', versionId: 'g1', checkIds: ['shared-check'], scopeIds: ['A', 'B'], fixtureIds: [] }]; } });
  const out = await f.execute(), [a1, a2, b1] = f.exports.state as { scopeInstanceId: string }[];
  assert.equal(out.result.businessStatus, 'uncertain');
  assert.deepEqual(proposals(out).map(p => p.scopeInstanceId).sort(), [a2!.scopeInstanceId, b1!.scopeInstanceId].sort());
  assert.ok(out.scopeEligibility.find(e => e.scopeInstanceId === a1!.scopeInstanceId)!.reasons.includes('missing_required_group'));
  assert.equal(out.result.expectedCheckInstances.length, 2);
  assert.deepEqual(out.result.checks.find(c => c.verdict === 'passed')!.scopeInstanceIds, [a2!.scopeInstanceId, b1!.scopeInstanceId]);
});

test('completed A2 whose required group is never called creates a durable missing obligation', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}
    await ctx.scopes.run('A',async scope=>{await scope.actions.back();});
  }`);
  const out = await f.execute();
  assert.equal(out.result.businessStatus, 'uncertain'); assert.equal(out.result.expectedCheckInstances.length, 3);
  assert.equal(out.result.checks.filter(c => c.verdict === 'uncertain').length, 1); assert.equal(proposals(out).length, 2);
  const derived = deriveCheckObligations(f.m, f.grant.attemptId, f.grant.generation, f.w.runs.facts(f.grant.attemptId).map(e => e.fact));
  assert.deepEqual(derived.expectedCheckInstances, out.result.expectedCheckInstances);
  assert.equal(derived.missing[0]!.reason, 'missing_group');
});

for (const attack of ['copied', 'forged', 'omitted', 'extra', 'duplicate', 'wrong-scope']) test(`rejects ${attack} scope handles before a check/evidence dispatch, even if author catches`, async t => {
  const values: Record<string, string> = { copied: '[{...A}]', forged: '[{...A,scopeInstanceId:"fake-owned"}]', omitted: '[]', extra: '[A,B]', duplicate: '[A,A]', 'wrong-scope': '[B]' };
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}
    try{await ctx.checks.run('ga',{verifies:${values[attack]}},async g=>{throw Error('must never call');});}catch{}
  }`);
  const out = await f.execute();
  assert.equal(proposals(out).length, 0); assert.ok(out.result.diagnostics!.some(d => d.classification === 'contract'));
  assert.equal(out.facts.filter(e => e.fact.kind === 'group.begin').length, 2);
});

test('a scope handle from another Attempt/context cannot verify a new group', async t => {
  const first = await executionFixture(t, `export let saved;export async function runCase(ctx){saved=await ctx.scopes.run('A',async s=>{await s.actions.back();});}`);
  await first.execute();
  const next = await executionFixture(t, `export const state={};export async function runCase(ctx){${bothScopes}try{await ctx.checks.run('ga',{verifies:[state.foreign]},async()=>{});}catch{}}`);
  (next.exports.state as { foreign: unknown }).foreign = first.exports.saved;
  const out = await next.execute(); assert.equal(proposals(out).length, 0); assert.ok(out.result.diagnostics!.some(d => d.classification === 'contract'));
});

test('lost begin/intent/receipt ACKs recover the original ID/content and do not redispatch', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`);
  const lost = new Set<string>(), attempts: AttemptFact[] = [];
  f.config.append = async (fact, append) => {
    attempts.push(fact);
    if (fact.kind === 'operation.intent' && fact.operationKind === 'device_action') assert.equal(f.driver.actions.length, attempts.filter(a => a.kind === 'operation.intent' && a.operationKind === 'device_action').length - 1);
    const ack = append();
    if (['scope.begin', 'check.begin', 'operation.intent', 'operation.receipt'].includes(fact.kind) && !lost.has(fact.kind)) { lost.add(fact.kind); throw Error('transport lost ACK after durable COMMIT'); }
    return ack;
  };
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'passed', canonicalJson(out.result)); assert.equal(f.driver.actions.length, 2);
  assert.equal(new Set(attempts.map(f => f.factId)).size, attempts.length);
  assert.equal(lost.size, 4); assert.equal(out.facts.length, attempts.length);
});

for (const kind of ['body.begin', 'scope.begin', 'group.begin', 'check.begin', 'operation.intent']) test(`durable ${kind} rejection stops its dependent work before SDK dispatch`, async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, { budgets: { ipcTimeoutMs: 30 } });
  const attempts: AttemptFact[] = [];
  f.config.append = async (fact, append) => { if (fact.kind === kind) { attempts.push(fact); throw Error('durable host refused'); } return append(); };
  const out = await f.execute();
  assert.notEqual(out.result.businessStatus, 'passed'); assert.equal(proposals(out).length, 0);
  assert.equal(f.driver.actions.length, ['group.begin', 'check.begin'].includes(kind) ? 1 : 0);
  assert.equal(attempts.length, 2); assert.deepEqual(attempts[0], attempts[1]);
});

test('delayed operation-intent ACK stays within the shared case deadline and cannot dispatch late', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, { budgets: { timeoutMs: 50, cleanupGraceMs: 150, ipcTimeoutMs: 150 } });
  f.config.append = async (fact, append) => { if (fact.kind === 'operation.intent') await new Promise(r => setTimeout(r, 90)); return append(); };
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'uncertain'); assert.equal(f.driver.actions.length, 0); assert.equal(proposals(out).length, 0);
  await new Promise(r => setTimeout(r, 120)); assert.equal(f.driver.actions.length, 0);
});

test('corrupted ACK hash cannot authorize native work', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`);
  f.config.append = async (fact, append) => { const ack = append(); return fact.kind === 'operation.intent' ? { ...ack, payloadHash: 'f'.repeat(64) } : ack; };
  const out = await f.execute(); assert.equal(f.driver.actions.length, 0); assert.equal(proposals(out).length, 0); assert.equal(out.result.businessStatus, 'uncertain');
});

for (const attack of ['missing-export', 'wrong-bytes', 'sync-export']) test(`binds manifest.body.exportName and actual async artifact (${attack})`, async t => {
  const f = await executionFixture(t, attack === 'sync-export' ? 'export function runCase(ctx){return ctx.actions.back();}' : 'export async function runCase(ctx){await ctx.actions.back();}',
    { manifest: m => { if (attack === 'missing-export') m.body.exportName = 'differentExport'; } });
  if (attack === 'wrong-bytes') f.options.bodyModule = { load: async () => ({ exports: f.exports, bytes: Buffer.from('changed bytes') }) };
  const out = await f.execute(); assert.equal(f.driver.actions.length, 0); assert.equal(proposals(out).length, 0); assert.ok(out.result.diagnostics!.some(d => d.classification === 'contract'));
});

test('refuses omitted lifecycle or recorder ports and unsupported goal/replay/model modes', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){await ctx.agent.act('A');}`, { mode: 'replay' });
  assert.throws(() => new CaseContext({ ...f.options, ports: { ...f.ports, lifecycle: undefined } as unknown as typeof f.ports }), /real lifecycle/);
  const out = await f.execute(); assert.equal(f.driver.actions.length, 0); assert.ok(out.result.diagnostics!.some(d => d.classification === 'unsupported'));
  assert.equal(out.result.expectedCheckIds.length, 2); assert.equal(out.result.expectedCheckInstances.length, 2); assert.equal(out.result.businessStatus, 'blocked');
});

test('eligibility validates ACK/owner/close rather than a trusted caller eligible flag', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`), out = await f.execute();
  assert.equal(proposals(out).length, 2);
  for (const transform of [
    () => ({ ...out.facts[0]!, receipt: { ...out.facts[0]!.receipt, payloadHash: 'a'.repeat(64) } }),
    () => ({ ...out.facts[0]!, receipt: { ...out.facts[0]!.receipt, generation: 999 } }),
  ]) {
    const facts = [transform(), ...out.facts.slice(1)];
    assert.equal(evaluateScopeEligibility({ manifest: f.m, grant: f.grant, facts, close: out.close, cancelRequested: false, pendingOperationIds: [] }).filter(e => e.proposal).length, 0);
  }
  for (const close of [undefined, { ...out.close!, ownerId: 'foreign' }, { ...out.close!, generation: 999 }, { ...out.close!, unresolvedFactIds: ['unresolved'] }])
    assert.equal(evaluateScopeEligibility({ manifest: f.m, grant: f.grant, facts: out.facts, close, cancelRequested: false, pendingOperationIds: [] }).filter(e => e.proposal).length, 0);
  assert.notEqual(jsonHash(out.facts), '');
});
