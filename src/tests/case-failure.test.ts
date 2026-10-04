import test from 'node:test';
import assert from 'node:assert/strict';
import { CaseContext, canonicalJson, evaluateScopeEligibility, type AttemptCloseReceipt, type CaseAuthorContext, type CaseExecutionResult, type ScopeContext } from '@vela/wright';
import { executionFixture, bothScopes } from './support/case-fixture.js';

const proposals = (out: CaseExecutionResult) => out.scopeEligibility.filter(e => e.proposal);
function deferred() { let resolve!: () => void; const promise = new Promise<void>(r => { resolve = r; }); return { promise, resolve }; }

test('a trusted registered unscoped assertion fails the Case but leaves independent scope qualifications separate', async t => {
  const f = await executionFixture(t, `export const state={};export async function runCase(ctx){${bothScopes}state.equal=await ctx.assertions.equal(1,2,'body:independent-business-assertion');}`);
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'failed'); assert.equal(out.result.executionStatus, 'failed'); assert.equal(proposals(out).length, 2);
  assert.equal((f.exports.state as { equal: boolean }).equal, false); assert.deepEqual(out.result.publications, []);
  assert.ok(out.facts.some(e => e.fact.kind === 'assertion.result' && e.fact.verdict === 'failed'));
});

for (const name of ['Error', 'AssertionError', 'UnscopedAssertionError']) test(`arbitrary author ${name} cannot impersonate registered assertion classification`, async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}const error=new Error('unexpected author corruption');error.name=${JSON.stringify(name)};throw error;}`);
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'uncertain'); assert.equal(proposals(out).length, 0); assert.ok(out.result.diagnostics!.some(d => d.classification === 'unclassified'));
});

test('a context runs only one body, even when a host accidentally calls execute twice', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`), context = new CaseContext(f.options);
  const body = f.exports.runCase as (ctx: CaseAuthorContext) => Promise<void>;
  const out = await context.execute(body); assert.equal(out.result.businessStatus, 'passed'); assert.equal(f.driver.actions.length, 2);
  await assert.rejects(context.execute(body), /exactly one Attempt body/); assert.equal(f.driver.actions.length, 2);
});

for (const attack of [
  "try{ctx.page.locator({});}catch{}",
  "try{await ctx.actions.deterministic({kind:'tap',selector:{resourceId:'download'},timeoutMs:0});}catch{}",
  "try{await ctx.page.snapshot({maxElements:0});}catch{}",
  "try{await ctx.scopes.run('invented',async()=>{});}catch{}",
  "try{await ctx.scopes.run('A',async()=>{},{slot:undefined});}catch{}",
  "try{await ctx.assertions.equal(1,1,' ');}catch{}",
  "try{await ctx.fixtures.use('invented');}catch{}",
] as const) test(`caught synchronous validation cannot erase qualification faults: ${attack}`, async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}${attack}}`);
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'uncertain'); assert.equal(proposals(out).length, 0); assert.equal(f.driver.actions.length, 2);
  assert.ok(out.result.diagnostics!.some(d => d.classification === 'contract'));
});

test('an already-aborted grant never admits a body or dispatches work and projects cancellation explicitly', async t => {
  const abort = new AbortController(); abort.abort('caller cancelled before admission');
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, { signal: abort.signal });
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'cancelled', canonicalJson(out.result)); assert.equal(out.result.executionStatus, 'cancelled'); assert.equal(proposals(out).length, 0);
  assert.equal(out.facts.some(e => e.fact.kind === 'body.begin'), false); assert.equal(f.driver.actions.length, 0);
});

test('external cancellation fences late body work; a sealed snapshot cannot be rewritten', async t => {
  const abort = new AbortController(), entered = deferred(), gate = deferred();
  const f = await executionFixture(t, `export const state={};export async function runCase(ctx){${bothScopes}state.entered();await state.gate;try{await ctx.actions.back();}catch{state.fenced=true;}}`, { signal: abort.signal });
  Object.assign(f.exports.state!, { entered: entered.resolve, gate: gate.promise });
  const running = f.execute(); await entered.promise; abort.abort('explicit caller cancel');
  const out = await running, snapshot = canonicalJson(out), count = f.w.runs.facts(f.grant.attemptId).length;
  assert.equal(out.result.businessStatus, 'cancelled', canonicalJson(out.result)); assert.equal(proposals(out).length, 0);
  gate.resolve(); await new Promise(r => setTimeout(r, 50)); assert.equal(f.driver.actions.length, 2); assert.equal(canonicalJson(out), snapshot);
  assert.equal(f.w.runs.facts(f.grant.attemptId).length, count); assert.equal((f.exports.state as { fenced: boolean }).fenced, true); assert.ok(f.late.length > 0);
});

test('one shared deadline includes nested scoped model work and rejects its late result without subsequent Device work', async t => {
  const gate = deferred(), entered = deferred(); let scope: ScopeContext | undefined, modelBudget = 0;
  const f = await executionFixture(t, `export const state={};export async function runCase(ctx){await ctx.scopes.run('A',async s=>{state.scope=s;await s.requestModel({question:'bound'});await s.actions.back();});}`, { budgets: { timeoutMs: 150, cleanupGraceMs: 90 } });
  f.ports.model = { request: async (input, signal) => { modelBudget = input.timeoutMs; assert.equal(input.grant.attemptId, f.grant.attemptId); assert.ok(input.scopeInstanceId); assert.equal(signal, (f.exports.state as { scope: ScopeContext }).scope.signal); entered.resolve(); await gate.promise; return { answer: 'late' }; } };
  try {
    const running = f.execute(); await entered.promise; scope = (f.exports.state as { scope: ScopeContext }).scope;
    const out = await running, snapshot = canonicalJson(out); assert.equal(out.result.businessStatus, 'uncertain'); assert.equal(proposals(out).length, 0); assert.ok(modelBudget > 0 && modelBudget <= 150); assert.equal(scope.signal.aborted, true);
    const operations = out.facts.filter(e => e.fact.kind === 'operation.receipt'); assert.equal(operations.length, 1); assert.equal(operations[0]!.fact.kind === 'operation.receipt' && operations[0]!.fact.status, 'unknown');
    gate.resolve(); await new Promise(r => setTimeout(r, 60)); assert.equal(f.driver.actions.length, 0); assert.equal(canonicalJson(out), snapshot); assert.ok(f.late.length > 0);
  } finally { gate.resolve(); }
});

for (const timeout of ['native-timeout', 'case-deadline', 'explicit-cancel']) test(`${timeout} retains pending native ownership and unknown settlement; timeout is not undo/replay`, async t => {
  const gate = deferred(), entered = deferred(), abort = new AbortController();
  const f = await executionFixture(t, `export async function runCase(ctx){await ctx.scopes.run('A',async s=>{await s.actions.back();await s.actions.back();});${bothScopes}}`, {
    nativeTimeoutMs: timeout === 'native-timeout' ? 90 : 1000, signal: abort.signal,
    budgets: { timeoutMs: timeout === 'case-deadline' ? 150 : 2000, cleanupGraceMs: 100 },
    driver: d => { d.pending = gate.promise; const act = d.act.bind(d); d.act = async action => { entered.resolve(); await act(action); }; },
  });
  try {
    const running = f.execute(); await entered.promise; if (timeout === 'explicit-cancel') abort.abort('cancel pending native operation');
    const out = await running, snapshot = canonicalJson(out), count = f.w.runs.facts(f.grant.attemptId).length;
    assert.equal(out.result.businessStatus, 'uncertain', canonicalJson(out.result)); assert.equal(proposals(out).length, 0); assert.equal(f.driver.actions.length, 1); assert.equal(out.result.unknownOperationIds.length, 1);
    assert.ok(f.w.runs.recovery(f.grant.attemptId).some(e => e.fact.kind === 'operation.receipt' && e.reason === 'unresolved_settlement'));
    gate.resolve(); await new Promise(r => setTimeout(r, 80)); assert.equal(f.driver.actions.length, 1); assert.equal(canonicalJson(out), snapshot); assert.equal(f.w.runs.facts(f.grant.attemptId).length, count);
  } finally { gate.resolve(); }
});

test('a lost SDK terminal receipt is not recovered from history or replayed, and it fences caught dependent admission', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){try{await ctx.actions.back();}catch{}try{await ctx.actions.back();}catch{}}`), batch = f.session.batch.bind(f.session);
  f.session.batch = async (...args) => { await batch(...args); throw Error('transport dropped SDK terminal receipt'); };
  const out = await f.execute(); assert.equal(f.driver.actions.length, 1); assert.equal(out.result.businessStatus, 'uncertain'); assert.equal(proposals(out).length, 0);
  const terminal = out.facts.flatMap(e => e.fact.kind === 'operation.receipt' ? [e.fact] : []); assert.equal(terminal.length, 1); assert.equal(terminal[0]!.status, 'unknown'); assert.equal(terminal[0]!.sdkReceipt, undefined);
  assert.ok((await f.session.history()).some(r => r.id === terminal[0]!.operationId && r.status === 'completed'));
});

test('durable intent ACK cannot defeat a newer SQLite owner/generation', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){await ctx.actions.back();}`);
  f.config.append = async (fact, append) => { const receipt = append(); if (fact.kind === 'operation.intent') f.w.runs.advanceGeneration({ schemaVersion: 2, attemptId: f.grant.attemptId, expectedGeneration: f.grant.generation, activationId: 'recover-after-intent', ownerId: 'worker-new' }); return receipt; };
  const out = await f.execute(); assert.equal(f.driver.actions.length, 0); assert.equal(proposals(out).length, 0); assert.equal(out.result.businessStatus, 'uncertain');
  assert.equal(f.w.runs.getAttempt(f.grant.attemptId).ownerId, 'worker-new'); assert.equal(f.w.runs.getAttempt(f.grant.attemptId).generation, f.grant.generation + 1);
});

for (const phase of ['stop', 'drain', 'seal-missing', 'seal-foreign-owner', 'seal-future-sequence', 'seal-missing-unresolved']) test(`${phase} lifecycle failure is not synthesized as success`, async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`);
  if (phase === 'stop') f.config.stop = async () => { throw Error('stop not confirmed'); };
  else if (phase === 'drain') f.config.drain = async () => { throw Error('drain not confirmed'); };
  else {
    const seal = f.ports.lifecycle.seal; f.ports.lifecycle = { ...f.ports.lifecycle, seal: async grant => {
      if (phase === 'seal-missing') throw Error('seal not confirmed');
      const close = await seal(grant); return { ...close, ...(phase === 'seal-foreign-owner' ? { ownerId: 'foreign' } : phase === 'seal-future-sequence' ? { sealSequence: close.sealSequence + 1 } : { unresolvedFactIds: undefined! }) };
    } };
  }
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'uncertain', canonicalJson(out.result)); assert.equal(proposals(out).length, 0); assert.equal(out.close, undefined);
});

test('scope/group/check post-return registrations are diagnosed, with no extra actions or terminal-fact mutation', async t => {
  const f = await executionFixture(t, `export const state={};export async function runCase(ctx){
    const A=await ctx.scopes.run('A',async s=>{state.scope=s;await s.actions.back();});
    await ctx.checks.run('ga',{verifies:[A]},async g=>{state.group=g;await g.check('a',async c=>{state.check=c;const e=await c.captureUI();state.matcher=c.expect(e);state.matcher.ui('condition');});});
    try{await state.scope.actions.back();}catch{}
    try{await state.group.check('a',async()=>{});}catch{}
    try{state.matcher.ui('condition');}catch{}
    try{await state.check.captureUI();}catch{}
  }`);
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'uncertain'); assert.equal(proposals(out).length, 0); assert.equal(f.driver.actions.length, 1); assert.equal(out.result.checks.filter(c => c.checkId === 'a').length, 1);
  const snapshot = canonicalJson(out), count = f.w.runs.facts(f.grant.attemptId).length, state = f.exports.state as { scope: ScopeContext };
  await assert.rejects(state.scope.actions.back(), /Scope callback registered work after returning/, 'closed admission retains the original fault'); await new Promise(r => setTimeout(r, 30)); assert.equal(canonicalJson(out), snapshot); assert.equal(f.w.runs.facts(f.grant.attemptId).length, count); assert.ok(f.late.length > 0);
});

test('unawaited scoped model work cannot silently qualify a callback that returned success', async t => {
  const gate = deferred();
  const f = await executionFixture(t, `export async function runCase(ctx){await ctx.scopes.run('A',async s=>{void s.requestModel({unawaited:true}).catch(()=>{});});}`, { budgets: { cleanupGraceMs: 90 } });
  f.ports.model = { request: async () => { await gate.promise; return { answer: true }; } };
  try { const out = await f.execute(); assert.equal(out.result.businessStatus, 'uncertain'); assert.equal(proposals(out).length, 0); assert.ok(out.result.diagnostics!.some(d => d.classification === 'pending_work')); }
  finally { gate.resolve(); await new Promise(r => setTimeout(r, 30)); }
});

test('authoritative host diagnostic before seal denies full-ledger qualification and an incomplete worker view cannot qualify', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`), seal = f.ports.lifecycle.seal;
  f.ports.lifecycle.seal = async grant => {
    f.w.runs.append({ schemaVersion: 2, factId: 'host-before-seal', attemptId: grant.attemptId, generation: grant.generation,
      at: new Date().toISOString(), kind: 'execution.error', errorId: 'host-before-seal', classification: 'unclassified', message: 'Host diagnostic outside worker acknowledged copies' });
    return seal(grant);
  };
  const out = await f.execute(), full = f.w.runs.facts(f.grant.attemptId, 0, 10000), attempt = f.w.runs.getAttempt(f.grant.attemptId);
  assert.equal(attempt.phase, 'sealed'); assert.equal(out.close, undefined);
  assert.equal(out.result.businessStatus, 'uncertain'); assert.equal(proposals(out).length, 0);
  assert.equal(full.length, out.facts.length + 1);
  assert.equal(attempt.sealSequence, Math.max(...full.map(e => e.receipt.serverSequence)));
  assert.notEqual(attempt.sealSequence, Math.max(...out.facts.map(e => e.receipt.serverSequence)));
  // The worker intentionally omits its close on a sequence mismatch. Control must
  // supply the actual DB close with its authoritative facts, not that local close.
  const close: AttemptCloseReceipt = { attemptId: attempt.attemptId, generation: attempt.generation, ownerId: attempt.ownerId!, phase: 'sealed',
    sealSequence: attempt.sealSequence!, unresolvedFactIds: attempt.unresolvedFactIds };
  const input = { manifest: f.m, grant: f.grant, close, cancelRequested: false, pendingOperationIds: [] };
  const partial = evaluateScopeEligibility({ ...input, facts: out.facts }), complete = evaluateScopeEligibility({ ...input, facts: full });
  assert.equal(partial.length, 2); assert.equal(complete.length, 2);
  assert.ok(partial.every(e => !e.proposal && e.reasons.includes('owner_or_close_unconfirmed')));
  assert.ok(complete.every(e => !e.proposal && canonicalJson(e.reasons) === canonicalJson(['unclassified'])));
});
