import test, { describe } from 'node:test';
import assert from 'node:assert/strict';
import { jsonHash, type Json, type TraceGuards, type TraceIdentity } from '@vela/wright';
import { executionFixture } from './support/case-fixture.js';
import { agentHarness, assertPassed, decision, nextAgentAttempt, publishFromTestHost, simpleGoalBody } from './support/agent-fixture.js';
import { matchesTraceContext } from '../../packages/wright/dist/trace.js';
import { type RuntimeSnapshot } from '@vela/device/protocol';
import { readTraceFacts } from '../control/trace-repository.js';

test('strict cold miss does not import/factory/validate/call any strategy or model', async t => {
  const f = await executionFixture(t, simpleGoalBody, { mode: 'replay' }), h = await agentHarness(t, f);
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(f.driver.actions.length, 0);
  for (const name of ['imports', 'factories', 'validates', 'model'] as const) assert.equal(h.counters[name], 0);
  assert.ok(r.result.diagnostics?.some(d => d.message.includes('TRACE_MISS')));
});

test('strict explicit model strategy rejects even on published hit BEFORE lookup/load/validate', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); assertPassed(await f.execute()); publishFromTestHost(f, h);
  nextAgentAttempt(f, 'replay'); const baseline = { ...h.counters }, native = f.driver.actions.length;
  h.install({ selection: { id: h.metadata.id, source: 'explicit' }, traces: { lookup: async () => { throw Error('explicit model selection must reject before lookup'); }, storeCandidate: async () => { throw Error('not learning'); } } });
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(f.driver.actions.length, native);
  assert.equal(h.counters.model, baseline.model); assert.equal(h.counters.factories, baseline.factories); assert.equal(h.counters.imports, baseline.imports); assert.equal(h.counters.validates, baseline.validates);
  assert.ok(r.result.diagnostics?.some(d => d.message.includes('REPLAY_EXPLICIT_MODEL_STRATEGY_FORBIDDEN')));
});

for (const path of ['helper:imported-model', 'oracle:model-judge', 'visual:model-locator']) test(`required ${path} is blocked BEFORE body loading, not arbitrary JS sandboxing`, async t => {
  const f = await executionFixture(t, simpleGoalBody, { mode: 'replay' }), h = await agentHarness(t, f);
  f.ports.graphs = { resolve: bundle => ({ ...h.graphs.resolve(bundle)!, requiredModelPaths: [path] }) };
  let bodyLoads = 0; const body = f.options.bodyModule; f.options.bodyModule = { load: async (...args) => { bodyLoads++; return body.load(...args); } };
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(bodyLoads, 0); assert.equal(h.counters.imports, 0); assert.equal(h.counters.model, 0); assert.equal(f.driver.actions.length, 0);
});

test('missing effective graph registration is explicit and rejects before module loading', async t => {
  const f = await executionFixture(t, simpleGoalBody, { mode: 'replay' }), h = await agentHarness(t, f); delete f.ports.graphs;
  f.options.bodyModule = { load: async () => { throw Error('unqualified body import'); } };
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(h.counters.imports, 0); assert.equal(f.driver.actions.length, 0);
  assert.ok(r.result.diagnostics?.some(d => d.message.includes('reviewed effective graph')));
});

const identityHashes = ['scopeHash', 'bodyHash', 'helperGraphHash', 'checkGraphHash', 'fixtureGraphHash', 'parameterIdentityHash', 'strategyHash', 'executionGraphHash', 'dataPolicyHash', 'compatibilityHash', 'guardHash'] as const;
test('all frozen trace identities participate in compatibility; current capabilities/platform/protocol/build are checked', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); assertPassed(await f.execute()); publishFromTestHost(f, h);
  for (const field of identityHashes) await t.test(field, async () => {
    const q = h.query(); const changed: TraceIdentity = { ...q.identity, [field]: jsonHash({ changed: field }) };
    assert.equal((await h.traces.lookup({ ...q, identity: changed })).status, 'incompatible');
  });
  for (const [name, current] of [
    ['capability', { ...h.current, capabilities: [] }], ['platform', { ...h.current, platform: 'ios' as const }],
    ['protocol', { ...h.current, deviceProtocolVersion: 999 }], ['actionVersion', { ...h.current, actionVersion: 'unknown-v3' as 'controlled-v2' }],
  ] as const) await t.test(name, async () => assert.equal((await h.traces.lookup({ ...h.query(), current })).status, 'incompatible'));
  assert.equal((await h.traces.lookup({ ...h.query(), current: { ...h.current, capabilities: [...h.current.capabilities, 'extra'], buildHash: 'b'.repeat(64) } })).status, 'hit', 'any-build policy preserves original source provenance while allowing compatible current builds');
});

test('exact-build policy rejects another build while keeping immutable source provenance', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f);
  for (const p of Object.values(h.profiles)) p.compatibility.builds = { policy: 'exact', hashes: [h.current.buildHash] }; h.install();
  assertPassed(await f.execute()); const pub = publishFromTestHost(f, h);
  assert.equal((await h.traces.lookup(h.query())).status, 'hit');
  assert.equal((await h.traces.lookup({ ...h.query(), current: { ...h.current, buildHash: 'b'.repeat(64) } })).status, 'incompatible');
  assert.equal(pub.revisions[0]!.sourceBuildHash, 'a'.repeat(64));
});

for (const mismatch of ['geometry', 'app', 'tree-error', 'target'] as const) test(`current ${mismatch} mismatch is pre-dispatch and strict replay never learns`, async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); assertPassed(await f.execute()); publishFromTestHost(f, h); nextAgentAttempt(f, 'replay');
  const original = f.driver.observe.bind(f.driver);
  f.driver.observe = async () => {
    const observation = await original();
    if (mismatch === 'geometry') observation.width += 10;
    if (mismatch === 'app') observation.appId = 'wrong.app';
    if (mismatch === 'tree-error') observation.treeError = 'Native tree unavailable';
    if (mismatch === 'target') observation.elements = observation.elements.filter(e => e.resourceId !== 'download');
    return observation;
  };
  const models = h.counters.model, factories = h.counters.factories, native = f.driver.actions.length;
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(h.counters.model, models); assert.equal(h.counters.factories, factories); assert.equal(f.driver.actions.length, native);
});

test('learn can recover from legitimate first precondition miss ONLY before admission; no duplicate old trace prefix', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); assertPassed(await f.execute()); publishFromTestHost(f, h); nextAgentAttempt(f, 'learn'); h.reset();
  const original = f.driver.observe.bind(f.driver); let once = true;
  f.driver.observe = async () => { const observation = await original(); if (once) { once = false; observation.width += 20; } return observation; };
  const models = h.counters.model, native = f.driver.actions.length;
  assertPassed(await f.execute()); assert.equal(h.counters.model, models + 4, 'A learns; B remains a trace hit');
  assert.equal(f.driver.actions.length - native, 3); assert.equal(h.traces.candidates(f.grant.attemptId).length, 1);
});

for (const failure of ['after-ack-postcondition', 'lost-native-ack', 'before-native-dispatch'] as const) test(`partial/admitted replay ${failure} stops without duplicate dispatch OR learning fallback`, async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); assertPassed(await f.execute()); publishFromTestHost(f, h); nextAgentAttempt(f, 'learn'); h.reset();
  const native = f.driver.actions.length, models = h.counters.model, factories = h.counters.factories;
  if (failure === 'lost-native-ack') f.driver.failAfterAction = true;
  if (failure === 'before-native-dispatch') f.driver.failBeforeAction = true;
  if (failure === 'after-ack-postcondition') {
    const act = f.driver.act.bind(f.driver), observe = f.driver.observe.bind(f.driver); let changed = false;
    f.driver.act = async action => { await act(action); changed = true; };
    f.driver.observe = async () => { const observation = await observe(); if (changed) observation.width += 10; return observation; };
  }
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed');
  assert.equal(h.counters.model, models); assert.equal(h.counters.factories, factories); assert.equal(f.driver.actions.length - native, failure === 'before-native-dispatch' ? 0 : 1);
  assert.equal(h.traces.candidates(f.grant.attemptId).length, 0);
  assert.equal(f.w.database.db.prepare('SELECT COUNT(*) n FROM trace_revisions').get()!.n, 2, 'later failure retains older published revisions');
  assert.equal((await h.traces.lookup(h.query())).status, 'hit');
  if (failure === 'lost-native-ack') assert.ok(r.facts.some(e => e.fact.kind === 'operation.receipt' && e.fact.status === 'unknown'));
});

test('entire template is structurally and rebound-payload validated: malformed LATER step dispatches zero actions', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); assertPassed(await f.execute()); publishFromTestHost(f, h);
  const candidate = h.traces.candidates(f.grant.attemptId).find(c => c.revision.identity.scopeId === 'A')!;
  nextAgentAttempt(f, 'learn'); const revision = structuredClone(candidate.revision); (revision.steps[1] as unknown as Record<string, unknown>).selector = { forbidden: 'late-bad-shape' };
  h.install({ traces: { lookup: async () => ({ status: 'hit', revision }), storeCandidate: (id, r) => h.traces.storeCandidate(id, r) } });
  const native = f.driver.actions.length, models = h.counters.model, r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed');
  assert.equal(f.driver.actions.length, native); assert.equal(h.counters.model, models); assert.ok(r.result.diagnostics?.some(d => d.classification === 'contract'));
});

test('wrong typed runtime slot cannot mutate its own trace; independent B still runs once, no strategy import', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); assertPassed(await f.execute()); publishFromTestHost(f, h);
  nextAgentAttempt(f, 'replay'); (f.exports.runtime as { email: Json }).email = 123;
  const models = h.counters.model, factories = h.counters.factories, native = f.driver.actions.length, r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(h.counters.model, models); assert.equal(h.counters.factories, factories); assert.equal(f.driver.actions.length, native + 1); assert.equal(f.driver.actions.at(-1)?.type, 'back', 'only independent B replayed; A dispatched no prefix');
});

test('immutable-store/corruption/protocol exceptions are NOT learning misses', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f);
  h.install({ traces: { lookup: async () => { throw Error('SQLITE_IOERR / corrupt revision / unknown protocol'); }, storeCandidate: (id, r) => h.traces.storeCandidate(id, r) } });
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(h.counters.model, 0); assert.equal(h.counters.imports, 0); assert.equal(f.driver.actions.length, 0);
  assert.ok(r.result.diagnostics?.some(d => d.classification === 'evidence'));
});

test('model wait never takes its selector from the first business check', async t => {
  const f = await executionFixture(t, simpleGoalBody, { manifest: m => { m.checks[0]!.expectation.selector = { resourceId: 'card' }; } }), h = await agentHarness(t, f, { A: [decision.wait, decision.back, decision.done], B: [decision.back, decision.done] });
  // Explicit decision selector is held in the intent/SDK ACK; checks remain separately frozen.
  assertPassed(await f.execute());
  const r = h.traces.candidates(f.grant.attemptId).find(c => c.revision.identity.scopeId === 'A')!.revision;
  assert.equal(r.steps[0]!.kind, 'wait'); assert.deepEqual(r.steps[0]!.kind === 'wait' && r.steps[0]!.condition, { selector: { resourceId: 'download' }, state: 'visible' });
});

describe('Scope and step guards', () => {
const visible = (resourceId: string): TraceGuards['before'][number] => ({ selector: { resourceId }, state: 'visible' });
const navigationBody = `export async function runCase(ctx){const A=await ctx.agent.act('A',{email:'boundary-secret@example.invalid'});await ctx.checks.run('ga',{verifies:[A]},async g=>{await g.check('a',async c=>{c.expect(await c.captureUI()).ui('condition');});});}`;

async function navigation(t: Parameters<typeof executionFixture>[0]) {
  const state = { stage: 0, wrongMiddle: false, disabledExit: false };
  const f = await executionFixture(t, navigationBody, {
    manifest: m => {
      m.scopes = m.scopes.slice(0, 1); m.groups = m.groups.slice(0, 1); m.checks = m.checks.slice(0, 1);
      m.checks[0]!.expectation.selector = { resourceId: 'dialog' }; m.checks[0]!.expectation.expected = 'enabled';
    },
    driver: d => {
      const observe = d.observe.bind(d), act = d.act.bind(d);
      d.observe = async () => {
        const s = await observe();
        s.treeComplete = false;
        const page = state.stage === 0 ? 'home' : state.stage === 1 ? state.wrongMiddle ? 'unexpected-middle' : 'intermediate' : 'dialog';
        s.elements[1]!.resourceId = page; s.elements[1]!.text = page;
        if (state.disabledExit && state.stage === 2) s.elements[1]!.enabled = false;
        return s;
      };
      d.act = async action => { await act(action); if (action.type === 'back') state.stage = Math.min(2, state.stage + 1); };
    },
  });
  const h = await agentHarness(t, f, { A: [decision.back, decision.back, decision.done] });
  h.profiles.A!.guards = { before: [visible('home')], after: [{ selector: { resourceId: 'dialog' }, state: 'enabled' }] }; h.install();
  return { f, h, state };
}

test('positive partial-tree traces learn/publish/replay with acknowledged counters and current business checks', async t => {
  const f = await executionFixture(t, simpleGoalBody, { driver: d => {
    const observe = d.observe.bind(d); d.observe = async () => { const s = await observe(); s.treeComplete = false; return s; };
  } });
  const h = await agentHarness(t, f, { A: [decision.tap, decision.done], B: [decision.back, decision.done] });
  const learned = await f.execute(); assertPassed(learned); assert.equal(f.driver.actions.length, 2);
  const candidates = h.traces.candidates(f.grant.attemptId); assert.equal(candidates.length, 2);
  for (const { revision } of candidates) {
    assert.ok('guardPolicy' in revision); assert.equal(revision.guardPolicy.semantics, 'scope-boundaries-v1');
    assert.ok(revision.steps.every(step => step.before.length && step.after.length));
  }
  for (const check of learned.result.checks) {
    const evidence = check.evidence[0]!; assert.equal(evidence.kind, 'ui_snapshot');
    if (evidence.kind === 'ui_snapshot') { assert.equal(evidence.treeComplete, false); assert.equal(evidence.observation.omittedElements, 0); assert.equal(evidence.observation.filteredElements, 0); }
  }
  publishFromTestHost(f, h); const counters = { ...h.counters }; nextAgentAttempt(f, 'replay');
  const replayed = await f.execute(); assertPassed(replayed); assert.equal(f.driver.actions.length, 4);
  assert.equal(h.counters.model, counters.model); assert.equal(h.counters.imports, counters.imports); assert.equal(h.counters.factories, counters.factories); assert.equal(h.counters.validates, counters.validates);
  assert.equal(h.traces.candidates(f.grant.attemptId).length, 0);
  assert.notEqual(replayed.result.checks[0]!.evidence[0]!.evidenceId, learned.result.checks[0]!.evidence[0]!.evidenceId);
  f.driver.enabled = false; nextAgentAttempt(f, 'replay');
  const disabled = await f.execute(); assert.equal(disabled.result.businessStatus, 'blocked'); // A's actionable tap blocks; independent B still executes once.
  assert.equal(f.driver.actions.length, 5); assert.equal(f.driver.actions.at(-1)!.type, 'back'); assert.equal(h.counters.model, counters.model);
  assert.equal(disabled.scopeEligibility.filter(e => e.proposal).length, 1);
  assert.equal(f.w.database.db.prepare('SELECT COUNT(*) n FROM trace_revisions').get()!.n, 2);
});

test('scope home->dialog learns through intermediate, freezes distinct observed step guards, qualifies and strictly replays', async t => {
  const { f, h, state } = await navigation(t); const learned = await f.execute(); assertPassed(learned, 1);
  const candidate = h.traces.candidates(f.grant.attemptId)[0]!.revision;
  assert.ok('guardPolicy' in candidate); assert.deepEqual(candidate.guardPolicy.scope, h.profiles.A!.guards);
  assert.ok(candidate.steps[0]!.before.some(c => c.selector.resourceId === 'home'));
  assert.ok(candidate.steps[0]!.after.some(c => c.selector.resourceId === 'intermediate'));
  assert.ok(candidate.steps[1]!.before.some(c => c.selector.resourceId === 'intermediate'));
  assert.ok(candidate.steps[1]!.after.some(c => c.selector.resourceId === 'dialog'));
  assert.notDeepEqual(candidate.steps[0]!.after, candidate.guardPolicy.scope.after);
  assert.notEqual(candidate.source.boundaries.entry.operationId, candidate.source.boundaries.exit.operationId);
  const facts = readTraceFacts(f.w.runs, f.grant.attemptId);
  for (const binding of Object.values(candidate.source.boundaries)) {
    const intent = facts.find(e => e.fact.factId === binding.intentFactId)!.fact;
    assert.equal(intent.kind === 'operation.intent' && intent.deviceRequest?.method, 'snapshot');
    assert.ok(facts.some(e => e.fact.factId === binding.receiptFactId && e.fact.kind === 'operation.receipt' && e.fact.status === 'completed'));
  }
  publishFromTestHost(f, h); const models = h.counters.model, factories = h.counters.factories;
  state.stage = 0; nextAgentAttempt(f, 'replay'); const replayed = await f.execute(); assertPassed(replayed, 1);
  assert.deepEqual(f.driver.actions.map(a => a.type), ['back', 'back', 'back', 'back']);
  assert.equal(h.counters.model, models); assert.equal(h.counters.factories, factories);
  assert.equal(replayed.result.checks[0]!.evidence[0]!.attemptId, f.grant.attemptId);
});

for (const wrong of ['entry', 'intermediate', 'scope-exit'] as const) test(`wrong navigation ${wrong} stops strict replay without strategy calls, restart, candidate or publication deletion`, async t => {
  const { f, h, state } = await navigation(t); assertPassed(await f.execute(), 1); publishFromTestHost(f, h);
  const baseline = f.driver.actions.length, models = h.counters.model, factories = h.counters.factories;
  state.stage = wrong === 'entry' ? 2 : 0; state.wrongMiddle = wrong === 'intermediate'; state.disabledExit = wrong === 'scope-exit';
  nextAgentAttempt(f, 'replay'); const out = await f.execute(); assert.notEqual(out.result.businessStatus, 'passed');
  assert.equal(f.driver.actions.length - baseline, wrong === 'entry' ? 0 : wrong === 'intermediate' ? 1 : 2);
  assert.equal(h.counters.model, models); assert.equal(h.counters.factories, factories); assert.equal(h.traces.candidates(f.grant.attemptId).length, 0);
  assert.equal(out.scopeEligibility.filter(e => e.proposal).length, 0);
  if (wrong === 'scope-exit') assert.ok(out.result.errors!.some(e => e.includes('Scope exit guard did not hold after replay')));
  assert.equal((await h.traces.lookup(h.query())).status, 'hit');
});

test('learning with a wrong declared scope entry admits no strategy/model/action/candidate', async t => {
  const { f, h, state } = await navigation(t); state.stage = 2; const out = await f.execute();
  assert.notEqual(out.result.businessStatus, 'passed'); assert.equal(f.driver.actions.length, 0); assert.equal(h.counters.imports, 0); assert.equal(h.counters.factories, 0); assert.equal(h.counters.model, 0); assert.equal(h.traces.candidates(f.grant.attemptId).length, 0);
});

test('trace context uses Device positive/negative, selector-bound native proof, geometry, ambiguity and live freshness semantics', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f);
  const original = await f.session.snapshot({ compact: false, maxElements: 3000 }), compatibility = { ...h.profiles.A!.compatibility, geometry: { width: 200, height: 300, rotation: 0 } };
  original.rotation = 0; original.treeComplete = false; original.omittedElements = 5; original.filteredElements = 3;
  const holds = (s: RuntimeSnapshot, conditions = [visible('download')]) => matchesTraceContext(s, compatibility, conditions);
  assert.equal(holds(original), true);
  const absent = structuredClone(original); absent.elements = absent.elements.filter(e => e.resourceId !== 'download');
  const absence = [{ selector: { resourceId: 'download' }, state: 'absent' as const }];
  assert.equal(holds(absent, absence), false);
  for (const source of ['xctest-native-query', 'uitest-native-query'] as const) { absent.absenceProof = { selector: { resourceId: 'download' }, source }; assert.equal(holds(absent, absence), true); }
  absent.absenceProof = { selector: { resourceId: 'other' }, source: 'uitest-native-query' }; assert.equal(holds(absent, absence), false);
  absent.absenceProof = { selector: { resourceId: 'download' }, source: 'untrusted' } as unknown as RuntimeSnapshot['absenceProof']; assert.equal(holds(absent, absence), false);
  const present = { ...original, absenceProof: { selector: { resourceId: 'download' }, source: 'uitest-native-query' as const } }; assert.equal(holds(present, absence), false);
  delete absent.absenceProof; absent.treeComplete = true; assert.equal(holds(absent, absence), false);
  absent.omittedElements = 0; absent.filteredElements = 0; assert.equal(holds(absent, absence), true);
  const ambiguous = structuredClone(original); ambiguous.elements.push({ ...ambiguous.elements[1]!, id: 'duplicate', ref: '@duplicate' }); assert.equal(holds(ambiguous), false);
  assert.equal(holds(original, [{ selector: { resourceId: 'download', within: { resourceId: 'missing-scope' } }, state: 'visible' }]), false);
  assert.equal(holds({ ...original, treeError: 'collector failed' }), false); assert.equal(holds({ ...original, width: 201 }), false); assert.equal(holds({ ...original, rotation: 90 }), false); assert.equal(holds({ ...original, appId: 'foreign' }), false);
  const clipped = structuredClone(original); clipped.visibilityModel = 'ancestor-clipped'; clipped.elements[0]!.bounds = [0, 0, 5, 5]; clipped.elements[0]!.scrollable = true;
  assert.equal(holds(clipped, [{ selector: { resourceId: 'download' }, state: 'actionable' }]), false);
  const now = Date.now(); assert.equal(matchesTraceContext({ ...original, at: new Date(now - 2000).toISOString() }, compatibility, [visible('download')], now), true);
  assert.equal(matchesTraceContext({ ...original, at: new Date(now - 30001).toISOString() }, compatibility, [visible('download')], now), false);
  assert.equal(matchesTraceContext({ ...original, at: new Date(now + 100).toISOString() }, compatibility, [visible('download')], now), true);
  assert.equal(matchesTraceContext({ ...original, at: new Date(now + 1001).toISOString() }, compatibility, [visible('download')], now), false);
  assert.equal(matchesTraceContext({ ...original, at: 'invalid' }, compatibility, [visible('download')], now), false);
  assert.equal(matchesTraceContext({ ...original, at: new Date(now - 30001).toISOString() }, compatibility, [visible('download')]), true, 'historical source proof does not expire');
});
});
