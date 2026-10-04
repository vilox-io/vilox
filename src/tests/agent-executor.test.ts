import test, { describe } from 'node:test';
import assert from 'node:assert/strict';
import { AgentExecutor, GoalStrategyRegistry, TraceError, bytesHash, canonicalJson, jsonHash, traceIdentity, type CaseManifest, type Json, type StrategyRegistration } from '@vela/wright';
import { executionFixture, fixtureDefinition, uiCheck } from './support/case-fixture.js';
import { agentHarness, assertPassed, decision, goalBody, nextAgentAttempt, publishFromTestHost, simpleGoalBody, type AgentFixture } from './support/agent-fixture.js';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { randomUUID } from 'node:crypto';
import { readTraceFacts } from '../control/trace-repository.js';

// This suite executes actual named exports, CaseContext, Device SDK/daemon, SQL and
// immutable filesystem bytes. No real host/model/device/resource is contacted.
test('learn -> immutable candidates -> independent TEST host publish -> strict replay preserves source order/current checks/slots', async t => {
  const f = await executionFixture(t, goalBody, { manifest: m => m.scopes.push({ id: 'D', goal: 'Deterministic tail', cacheable: false, fixtureIds: [] }) });
  const h = await agentHarness(t, f);
  const learned = await f.execute(); assertPassed(learned);
  assert.equal(h.counters.model, 6); assert.equal(h.counters.imports, 1); assert.equal(h.counters.factories, 2); assert.equal(h.counters.validates, 2);
  assert.deepEqual(h.counters.requests.map(r => r.ordinal), [1, 2, 3, 4, 5, 6]);
  const candidates = h.traces.candidates(f.grant.attemptId); assert.equal(candidates.length, 2);
  assert.equal((await h.traces.lookup(h.query())).status, 'miss');
  const a = candidates.find(c => c.revision.identity.scopeId === 'A')!;
  assert.deepEqual(a.revision.steps.map(s => s.kind), ['tap', 'fill', 'wait']);
  assert.equal(a.revision.source.operations.length, 3);
  const encoded = JSON.stringify(a.revision);
  for (const forbidden of ['secret-original-02b@example.invalid', 'button-', 'native-', 'snapshotId', '"ref"', '"x"', '"y"', 'credentials']) assert.ok(!encoded.includes(forbidden), forbidden);
  assert.ok(encoded.includes('"kind":"slot","name":"email"'));
  assert.equal(learned.facts.filter(e => e.fact.kind === 'operation.receipt' && e.fact.modelUsage?.status === 'unknown').length, 6);
  const publication = publishFromTestHost(f, h); assert.equal(publication.revisions.length, 2);
  const oldRevision = a.revision.revisionId, previousCounters = { ...h.counters };
  assert.equal((await h.traces.lookup(h.query())).status, 'hit');
  nextAgentAttempt(f, 'replay');
  (f.exports.runtime as { email: string }).email = 'rebound-new-02b@example.invalid';
  f.ports.model = { request: async () => { throw Error('STRICT REPLAY TOUCHED A MODEL'); } };
  const beforeActions = f.driver.actions.length, replayed = await f.execute(); assertPassed(replayed);
  assert.equal(f.driver.actions.length - beforeActions, 5, 'ordinary author / deterministic actions execute once; only acts are replaced');
  assert.equal(h.counters.model, previousCounters.model); assert.equal(h.counters.imports, previousCounters.imports); assert.equal(h.counters.factories, previousCounters.factories); assert.equal(h.counters.validates, previousCounters.validates);
  const fill = f.driver.actions.slice(beforeActions).find(a => a.type === 'fill'); assert.equal(fill?.type === 'fill' && fill.text, 'rebound-new-02b@example.invalid');
  assert.deepEqual(f.exports.log, ['author-before', 'between', 'checks', 'deterministic', 'author-after', 'author-before', 'between', 'checks', 'deterministic', 'author-after']);
  assert.equal(replayed.facts.filter(e => e.fact.kind === 'check.seal').length, 2);
  assert.equal(h.traces.candidates(f.grant.attemptId).length, 0); assert.equal(f.w.database.db.prepare('SELECT COUNT(*) n FROM trace_revisions').get()!.n, 2);
  assert.equal(h.traces.candidate(a.ref.candidateId).revision.revisionId, oldRevision);
});

test('model done ends only the action scope, NOT required business checks or case verdict', async t => {
  const f = await executionFixture(t, simpleGoalBody, { manifest: m => { m.checks = [uiCheck(m, 'a', 'enabled'), uiCheck(m, 'b', 'enabled')]; }, driver: d => { d.enabled = false; } });
  const h = await agentHarness(t, f, { A: [decision.done], B: [decision.done] });
  const r = await f.execute(); assert.equal(r.result.businessStatus, 'failed');
  assert.equal(r.result.checks.length, 2); assert.ok(r.result.checks.every(c => c.verdict === 'failed'));
  assert.equal(h.counters.model, 2); assert.equal(f.driver.actions.length, 0); assert.equal(h.traces.candidates(f.grant.attemptId).length, 0);
  assert.equal(r.facts.filter(e => e.fact.kind === 'scope.seal' && e.fact.status === 'completed').length, 2);
});

for (const [name, patch] of [
  ['missing registration', 'missing'], ['missing model port', 'model'], ['missing capability', 'capability'],
] as const) test(`explicit strategy error: ${name}, no import/factory/validate/fallback`, async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f);
  if (patch === 'missing') h.install({ selection: { id: 'not-registered', source: 'explicit' } });
  if (patch === 'model') delete f.ports.model;
  if (patch === 'capability') h.install({ current: { ...h.current, capabilities: [] } });
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed');
  assert.equal(h.counters.imports, 0); assert.equal(h.counters.factories, 0); assert.equal(h.counters.validates, 0); assert.equal(h.counters.model, 0); assert.equal(f.driver.actions.length, 0);
  assert.ok(r.result.diagnostics?.some(d => d.classification === 'unsupported'));
});

test('registry ID/module/implementation are immutable and factories receive controlled ports only', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f);
  assert.throws(() => h.registry.register({ ...h.metadata, implementationHash: 'f'.repeat(64) }, { load: async () => { throw Error('unused'); } }), (e: unknown) => e instanceof TraceError && e.code === 'STRATEGY_ID_CONFLICT');
  const registry = new GoalStrategyRegistry();
  registry.register({ ...h.metadata, id: 'mismatched-module' }, { load: async () => ({ bytes: Buffer.from('wrong bytes'), exports: { apiVersion: 2, implementationHash: h.metadata.implementationHash, createStrategy: () => { throw Error('factory forbidden'); } } }) });
  f.ports.goal = new AgentExecutor({ registry, traces: h.traces, graphs: h.graphs, profiles: h.profiles, current: h.current, selection: { id: 'mismatched-module', source: 'explicit' } });
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(h.counters.model, 0); assert.equal(f.driver.actions.length, 0);
});

for (const raw of [{ status: 'wait', durationMs: 100 }, { status: 'wait', reason: 'checks[0]' }, { status: 'action', action: { kind: 'wait', durationMs: 100 } }]) test(`wait needs explicit bounded condition, refuses ${JSON.stringify(raw)}`, async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f, { A: [raw as unknown as Json], B: [decision.done] });
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(h.counters.requests.filter(r => r.goal === 'A').length, 1); assert.equal(h.counters.model, 2, 'B continues once in author source order, not an A strategy fallback'); assert.equal(f.driver.actions.length, 0);
  assert.equal(r.facts.filter(e => e.fact.kind === 'operation.intent' && e.fact.deviceRequest?.method === 'wait').length, 0);
});

for (const limit of ['maxDecisions', 'maxModelCalls', 'maxActions'] as const) test(`Attempt-wide ${limit} does not reset across acts, no model fallback`, async t => {
  const f = await executionFixture(t, simpleGoalBody, { budgets: { [limit]: limit === 'maxActions' ? 2 : 4 } }), h = await agentHarness(t, f);
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed');
  assert.equal(f.driver.actions.length, 2);
  assert.equal(h.counters.model, limit === 'maxActions' ? 5 : 4);
  assert.equal(h.counters.requests[0]!.signal, h.counters.requests.at(-1)!.signal);
  assert.ok(r.result.diagnostics?.some(d => d.message.includes('budget exhausted')));
  assert.equal(r.close?.phase, 'sealed');
});

test('action budget also counts ordinary author and deterministic operations', async t => {
  const f = await executionFixture(t, goalBody, { budgets: { maxActions: 4 }, manifest: m => m.scopes.push({ id: 'D', goal: 'tail', cacheable: false, fixtureIds: [] }) }), h = await agentHarness(t, f);
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(f.driver.actions.length, 4); assert.equal(h.counters.model, 6);
  assert.ok(r.result.diagnostics?.some(d => d.message.includes('actions budget exhausted')));
});

test('unreported data dependence may learn but is not eligible for candidate persistence', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f);
  h.profiles.A!.dataPolicy.dependence = 'unknown'; h.profiles.B!.dataPolicy.dependence = 'unknown'; h.install();
  assertPassed(await f.execute()); assert.equal(h.traces.candidates(f.grant.attemptId).length, 0); assert.equal(h.counters.model, 6);
});

test('per-scope qualification: failed B check does not revoke/publish B and independent A survives', async t => {
  const f = await executionFixture(t, simpleGoalBody, { manifest: m => { m.checks = [uiCheck(m, 'a'), uiCheck(m, 'b', 'enabled')]; }, driver: d => { d.enabled = false; } });
  const h = await agentHarness(t, f, { A: [decision.back, decision.done], B: [decision.back, decision.done] });
  const r = await f.execute(); assert.equal(r.result.businessStatus, 'failed'); assert.equal(h.traces.candidates(f.grant.attemptId).length, 2);
  assert.ok(r.scopeEligibility.find(d => d.proposal?.scopeId === 'A')); assert.ok(!r.scopeEligibility.find(d => d.proposal?.scopeId === 'B'));
  const publication = publishFromTestHost(f, h); assert.deepEqual(publication.revisions.map(r => r.scopeId), ['A']);
  assert.equal((await h.traces.lookup(h.query('A'))).status, 'hit'); assert.equal((await h.traces.lookup(h.query('B'))).status, 'miss');
});

test('shared check group propagates failed business evidence to both goals, no test-host publication', async t => {
  const body = `export const runtime={email:'secret-original-02b@example.invalid'};export const runCase=async ctx=>{
    const A=await ctx.agent.act('A',{email:runtime.email});const B=await ctx.agent.act('B');
    await ctx.checks.run('both',{verifies:[A,B]},async g=>{await g.check('a',async c=>c.expect(await c.captureUI()).ui('condition'));await g.check('b',async c=>c.expect(await c.captureUI()).ui('condition'));});};`;
  const f = await executionFixture(t, body, { manifest: m => { m.groups = [{ id: 'both', versionId: 'g1', checkIds: ['a', 'b'], scopeIds: ['A', 'B'], fixtureIds: [] }]; m.checks = [uiCheck(m, 'a'), uiCheck(m, 'b', 'enabled')]; }, driver: d => { d.enabled = false; } });
  const h = await agentHarness(t, f, { A: [decision.back, decision.done], B: [decision.back, decision.done] });
  const r = await f.execute(); assert.equal(r.result.businessStatus, 'failed'); assert.ok(r.scopeEligibility.every(d => !d.proposal));
  assert.throws(() => publishFromTestHost(f, h), /No independently qualified candidate/); assert.equal(f.w.database.db.prepare('SELECT COUNT(*) n FROM trace_revisions').get()!.n, 0);
});

test('test-host requires actual cleanup facts AND independent fake resource release', async t => {
  const fixture = fixtureDefinition('owned', ['resource-02b']);
  const f = await executionFixture(t, simpleGoalBody, { fixtures: [fixture], manifest: m => { m.scopes.forEach(s => { s.fixtureIds = ['owned']; }); } });
  const h = await agentHarness(t, f), r = await f.execute(); assertPassed(r); assert.equal(f.resources.size, 0); assert.deepEqual(f.cleanupLog, ['draining:resource-02b:release']);
  f.resources.add('resource-02b'); assert.throws(() => publishFromTestHost(f, h), /Independent fake resource cleanup/);
  f.resources.clear(); assert.equal(publishFromTestHost(f, h).revisions.length, 2);
});

test('relearn bypasses lookup, keeps published history; later business failure cannot delete old revisions', async t => {
  const body = simpleGoalBody.replace('};', '};'); // SAME actual bytes for all Attempts.
  const f = await executionFixture(t, body), h = await agentHarness(t, f);
  assertPassed(await f.execute()); const first = publishFromTestHost(f, h), model = h.counters.model;
  nextAgentAttempt(f, 'relearn'); h.reset();
  h.install({ traces: { lookup: async () => { throw Error('relearn must bypass selection'); }, storeCandidate: (id, r) => h.traces.storeCandidate(id, r) } });
  assertPassed(await f.execute()); assert.equal(h.counters.model, model + 6); assert.equal(h.traces.candidates(f.grant.attemptId).length, 2);
  assert.equal(f.w.database.db.prepare('SELECT COUNT(*) n FROM trace_revisions').get()!.n, 2);
  assert.equal(publishFromTestHost(f, h).revisions.length, 2); assert.equal(f.w.database.db.prepare('SELECT COUNT(*) n FROM trace_revisions').get()!.n, 4);
  for (const reference of first.revisions) assert.ok(f.w.database.db.prepare('SELECT revision_id FROM trace_revisions WHERE revision_id=?').get(reference.revisionId));
  assert.notEqual(jsonHash(h.traces.candidates(f.grant.attemptId)), first.dependencyStateHash);
});

describe('Strategy boundaries', () => {
type Harness = Awaited<ReturnType<typeof agentHarness>>;
function registerSource(f: AgentFixture, h: Harness, id: string, body: string, loads?: { value: number }): StrategyRegistration {
  const impl = bytesHash(Buffer.from(body));
  const bytes = Buffer.from(`export const apiVersion=2;export const implementationHash=${JSON.stringify(impl)};
    export const createStrategy=ports=>({execute:async(goal,ctx)=>{${body}}});`);
  const entry = path.join(f.w.root, 'strategy', id + '.mjs'); mkdirSync(path.dirname(entry), { recursive: true }); writeFileSync(entry, bytes);
  const metadata: StrategyRegistration = { ...h.metadata, id, implementationHash: impl, module: { ...h.metadata.module, hash: bytesHash(bytes), size: bytes.length }, usesModel: false, requiredPorts: ['page', 'actions', 'budget', 'cancel'] };
  h.registry.register(metadata, { load: async () => { if (loads) loads.value++; return { bytes: readFileSync(entry), exports: await import(pathToFileURL(entry).href) }; } });
  return metadata;
}

test('a model-free module learns through controlled operations and replays without loading again', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f);
  const loads = { value: 0 }, m = registerSource(f, h, 'model-free-v2', `ports.takeDecision();await ports.perform({kind:'back'});return {status:'completed'};`, loads);
  h.install({ selection: { id: m.id, source: 'explicit' } }); assertPassed(await f.execute());
  assert.equal(h.counters.model, 0); assert.equal(h.counters.imports, 0); assert.equal(f.driver.actions.length, 2);
  const publication = publishFromTestHost(f, h); assert.equal(publication.revisions.length, 2);
  nextAgentAttempt(f, 'replay');
  h.install({ selection: { id: m.id, source: 'explicit' } }); assertPassed(await f.execute());
  assert.equal(h.counters.model, 0); assert.equal(f.driver.actions.length, 4); assert.equal(loads.value, 2, 'only the two learning factories loaded the module; replay never loads it');
  assert.equal((await h.traces.lookup({ identity: traceIdentity(f.options.bundle, 'A', m, h.graphs.resolve(f.options.bundle)!, h.profiles.A!), current: h.current })).status, 'hit');
});

test('a module that declares no model cannot obtain model calls through its ScopeContext', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f);
  const m = registerSource(f, h, 'undeclared-model-v2', `await ctx.requestModel({unexpected:true});return {status:'completed'};`);
  h.install({ selection: { id: m.id, source: 'explicit' } });
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(h.counters.model, 0);
  assert.equal(f.driver.actions.length, 0); assert.equal(h.traces.candidates(f.grant.attemptId).length, 0);
  assert.ok(r.result.diagnostics?.some(e => /model use was not declared/.test(e.message)));
});

test('raw coordinate actions may complete but never become a portable candidate', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f);
  const m = registerSource(f, h, 'coordinate-v2', `ports.takeDecision();const o=await ports.page.snapshot();await ports.actions.act(o,{type:'tap_point',x:0.25,y:0.25});await ports.page.snapshot();return {status:'completed'};`);
  h.install({ selection: { id: m.id, source: 'explicit' } });
  assertPassed(await f.execute()); assert.equal(f.driver.actions.length, 2); assert.equal(h.traces.candidates(f.grant.attemptId).length, 0);
  assert.equal((await h.traces.lookup(h.query())).status, 'miss');
});

test('strict Agent execution uses the graph frozen by Case preflight, not a second contradictory registry resolution', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); assertPassed(await f.execute()); publishFromTestHost(f, h);
  nextAgentAttempt(f, 'replay'); let fallbackResolutions = 0;
  f.ports.goal = new AgentExecutor({ registry: h.registry, traces: h.traces, graphs: { resolve: () => { fallbackResolutions++; throw Error('contradictory second graph'); } },
    selection: { id: h.metadata.id, source: 'project-default' }, profiles: h.profiles, current: h.current });
  assertPassed(await f.execute()); assert.equal(fallbackResolutions, 0);
});

const eventBody = simpleGoalBody.replace("g.check('b', async c => { c.expect(await c.captureUI()).ui('condition');", "g.check('b', async c => { c.expect(await c.capture()).toHaveCount('condition',1);");
function eventExpectation(m: CaseManifest) {
  m.checks[1]!.kind = 'event'; m.checks[1]!.expectation = { versionId: 'current-event-v2', operator: 'count', operatorVersion: 'count-v1', normalizerVersion: 'identity-v1', selector: { event: 'booking', card: 85 }, expected: 1, requiredEvidenceKinds: ['event_window'] };
}

test('published replay still executes current non-UI business checks; a later event failure preserves old history', async t => {
  const f = await executionFixture(t, eventBody, { manifest: eventExpectation }), h = await agentHarness(t, f);
  let captures = 0; const capture = f.ports.capture!.capture;
  f.ports.capture = { usesModel: false, capture: async (...args) => { captures++; return capture(...args); } };
  const first = await f.execute(); assertPassed(first); const oldEvidence = first.result.checks.find(c => c.checkId === 'b')!.evidence[0]!.evidenceId;
  const publication = publishFromTestHost(f, h), calls = h.counters.model;
  nextAgentAttempt(f, 'replay'); const second = await f.execute(); assertPassed(second);
  assert.equal(captures, 2); assert.notEqual(second.result.checks.find(c => c.checkId === 'b')!.evidence[0]!.evidenceId, oldEvidence); assert.equal(h.counters.model, calls);
  nextAgentAttempt(f, 'replay');
  f.ports.capture = { usesModel: false, capture: async (...args) => { captures++; return { ...await capture(...args), value: [], bytes: Buffer.from('[]') }; } };
  const failed = await f.execute(); assert.equal(failed.result.businessStatus, 'failed'); assert.equal(failed.result.checks.find(c => c.checkId === 'b')!.verdict, 'failed');
  assert.equal(captures, 3); assert.equal(h.counters.model, calls); assert.equal((await h.traces.lookup(h.query('B'))).status, 'hit');
  assert.equal(f.w.database.db.prepare('SELECT COUNT(*) n FROM trace_revisions WHERE publication_id=?').get(publication.publicationId)!.n, 2);
});

for (const kind of ['collector', 'oracle'] as const) for (const usesModel of [true, undefined]) test(`strict required ${kind} usesModel=${usesModel} blocks before body load despite a model-free graph claim`, async t => {
  const f = await executionFixture(t, eventBody, { mode: 'replay', manifest: m => {
    eventExpectation(m);
    if (kind === 'oracle') { m.checks[1]!.kind = 'custom'; m.checks[1]!.expectation.operator = 'external-judge'; m.checks[1]!.oracle = { id: 'external-judge', versionId: 'judge-v2', implementationHash: bytesHash(Buffer.from(eventBody)) }; }
  } }), h = await agentHarness(t, f);
  let bodyLoads = 0, hostCalls = 0;
  if (kind === 'collector') f.ports.capture = { usesModel, capture: async () => { hostCalls++; throw Error('must not run'); } };
  else f.ports.oracles = [{ ...f.m.checks[1]!.oracle!, usesModel, evaluate: async () => { hostCalls++; return { verdict: 'passed' }; } }];
  f.options.bodyModule = { load: async () => { bodyLoads++; throw Error('must not load'); } };
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(bodyLoads, 0); assert.equal(hostCalls, 0); assert.equal(h.counters.model, 0); assert.equal(h.counters.imports, 0); assert.equal(f.driver.actions.length, 0);
});
});

describe('Module admission', () => {
for (const qualified of [false, true]) test(`strict missing/model-dependent graph prevents REAL body import side effect (registration=${qualified})`, async t => {
  let hostCalls = 0, loads = 0;
  const key = 'test-model-import-' + randomUUID(), root = globalThis as unknown as Record<string, unknown>;
  root[key] = () => { hostCalls++; }; t.after(() => { delete root[key]; });
  const body = `globalThis[${JSON.stringify(key)}]();\n` + simpleGoalBody;
  const f = await executionFixture(t, body, { mode: 'replay', deferBodyModule: true }), h = await agentHarness(t, f);
  assert.equal(hostCalls, 0, 'fixture setup itself must not import the body');
  if (qualified) f.ports.graphs = { resolve: bundle => ({ ...h.graphs.resolve(bundle)!, requiredModelPaths: ['body:fake-model-import'] }) };
  else delete f.ports.graphs;
  const module = f.options.bodyModule; f.options.bodyModule = { load: async (...args) => { loads++; return module.load(...args); } };
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed');
  assert.equal(loads, 0); assert.equal(hostCalls, 0); assert.equal(h.counters.imports, 0); assert.equal(h.counters.factories, 0); assert.equal(h.counters.validates, 0); assert.equal(h.counters.model, 0); assert.equal(f.driver.actions.length, 0);
  assert.deepEqual(f.exports, {}, 'real deferred module never ran, not just a counting stub');
});
});

describe('Goal and check separation', () => {
const explorationBody = `export async function runCase(ctx){await ctx.agent.act('A');}`;

test('a check-free exploration can act and explicitly wait, but cannot manufacture regression pass/candidates/publication', async t => {
  const f = await executionFixture(t, explorationBody, { manifest: m => {
    m.kind = 'exploration'; m.scopes = [{ ...m.scopes[0]!, cacheable: false }]; m.checks = []; m.groups = []; m.requirements = [];
  } }), h = await agentHarness(t, f, { A: [decision.wait, decision.done] });
  const r = await f.execute(); assert.equal(r.result.executionStatus, 'completed'); assert.equal(r.result.businessStatus, 'not_evaluated');
  assert.deepEqual(r.result.checks, []); assert.equal(h.counters.model, 2);
  assert.equal(r.facts.filter(e => e.fact.kind === 'operation.intent' && e.fact.deviceRequest?.method === 'wait').length, 1);
  assert.equal(h.traces.candidates(f.grant.attemptId).length, 0); assert.deepEqual(r.result.publications, []); assert.ok(r.scopeEligibility.every(d => !d.proposal));
  assert.throws(() => publishFromTestHost(f, h), /No independently qualified candidate/);
});

const pbSchema = Buffer.from('syntax = "proto3"; message Booking { string event = 1; int32 card = 2; }\n');
const pbSchemaHash = bytesHash(pbSchema);
const pbBody = `export async function runCase(ctx){const A=await ctx.agent.act('A',{email:'pb-only-secret@example.invalid'});await ctx.checks.run('ga',{verifies:[A]},async g=>{await g.check('a',async c=>{c.expect(await c.capture()).toHaveCount('count',1);});});}`;
function pbOnly(m: CaseManifest) {
  m.scopes = [m.scopes[0]!];
  const original = m.checks[0]!;
  m.checks = [{ ...original, kind: 'pb', expectation: { versionId: 'e1', operator: 'count', operatorVersion: 'count-v1', normalizerVersion: 'identity-v1', selector: { event: 'booking', schemaHash: pbSchemaHash }, expected: 1, requiredEvidenceKinds: ['pb_message'] }, matcherIds: ['count'] }];
  m.groups = [{ id: 'ga', versionId: 'g1', checkIds: ['a'], scopeIds: ['A'], fixtureIds: [] }];
}

test('PB-only required business check does not become the strategy wait predicate; explicit UI wait and fresh PB evidence qualify separately', async t => {
  const f = await executionFixture(t, pbBody, { manifest: pbOnly }), h = await agentHarness(t, f, { A: [decision.wait, decision.done] });
  assert.equal(f.w.assets.artifacts.putVerified(pbSchema, 'text/plain').hash, pbSchemaHash);
  let captures = 0;
  f.ports.capture = { usesModel: false, capture: async input => {
    captures++;
    assert.equal((input.check.expectation.selector as { schemaHash: string }).schemaHash, pbSchemaHash);
    const value = [{ event: 'booking', card: 85 }];
    return { value, bytes: Buffer.from(canonicalJson(value)), mediaType: 'application/json', details: { kind: 'pb_message', integrity: 'complete', schemaHash: pbSchemaHash, flowId: 'pb-' + input.operationId } };
  } };
  const r = await f.execute(); assertPassed(r, 1); assert.equal(h.counters.model, 2); assert.equal(r.result.checks.length, 1); assert.equal(r.result.checks[0]!.checkId, 'a');
  assert.deepEqual(r.result.checks[0]!.evidence.map(e => e.kind), ['pb_message']); assert.equal(h.traces.candidates(f.grant.attemptId).length, 1);
  const wait = r.facts.find(e => e.fact.kind === 'operation.intent' && e.fact.deviceRequest?.method === 'wait')?.fact;
  assert.ok(wait?.kind === 'operation.intent'); const condition = wait.deviceRequest!.input as { selector: { resourceId: string }; state: string };
  assert.equal(condition.selector.resourceId, 'download'); assert.equal(condition.state, 'visible');
  const evidence = r.result.checks[0]!.evidence[0]!;
  assert.equal(evidence.kind === 'pb_message' && evidence.schemaHash, pbSchemaHash);
  assert.equal(evidence.attemptId, f.grant.attemptId); assert.equal(evidence.generation, f.grant.generation);
  assert.equal(evidence.provenance!.checkInstanceId, r.result.checks[0]!.checkInstanceId);
  assert.ok(r.facts.some(e => e.fact.kind === 'operation.receipt' && e.fact.operationId === evidence.provenance!.operationId));
  const publication = publishFromTestHost(f, h); assert.equal(publication.revisions.length, 1);
  const models = h.counters.model; nextAgentAttempt(f, 'replay');
  const replayed = await f.execute(); assertPassed(replayed, 1);
  assert.equal(captures, 2); assert.equal(h.counters.model, models);
  assert.notEqual(replayed.result.checks[0]!.evidence[0]!.evidenceId, evidence.evidenceId);
  assert.equal(replayed.result.checks[0]!.evidence[0]!.attemptId, f.grant.attemptId);
});

test('candidate artifact/source preparation never performs filesystem reads inside the synchronous SQL writer transaction', async t => {
  const body = `export async function runCase(ctx){const A=await ctx.agent.act('A',{email:'writer-transaction-secret@example.invalid'});await ctx.checks.run('ga',{verifies:[A]},async g=>{await g.check('a',async c=>{c.expect(await c.captureUI()).ui('condition');});});}`;
  const f = await executionFixture(t, body, { manifest: m => { m.scopes = [m.scopes[0]!]; m.checks = [m.checks[0]!]; m.groups = [m.groups[0]!]; } });
  const h = await agentHarness(t, f, { A: [decision.back, decision.done] });
  let reads = 0;
  for (const artifacts of new Set([f.w.assets.artifacts, h.traces.artifacts, h.traces.runs.assets.artifacts])) {
    const read = artifacts.read.bind(artifacts);
    artifacts.read = ref => { reads++; assert.equal(f.w.database.db.isTransaction, false, 'filesystem read while holding SQL writer'); return read(ref); };
  }
  const r = await f.execute(); assertPassed(r, 1); assert.ok(reads > 0); assert.equal(h.traces.candidates(f.grant.attemptId).length, 1);
});
});

describe('Cancellation', () => {
for (const mode of ['cancel', 'deadline'] as const) test(`Agent ${mode} while ModelPort ignores abort retains unknown and forbids late decisions, new calls and candidate writes`, async t => {
  const controller = new AbortController();
  const f = await executionFixture(t, simpleGoalBody, { signal: controller.signal, budgets: { timeoutMs: mode === 'deadline' ? 300 : 3000, cleanupGraceMs: 100 } }), h = await agentHarness(t, f);
  let release!: (value: Json) => void, started!: () => void, calls = 0, modelSignal: AbortSignal | undefined;
  const pending = new Promise<Json>(resolve => { release = resolve; }), beginning = new Promise<void>(resolve => { started = resolve; });
  f.ports.model = { request: async (_request, signal) => { calls++; modelSignal = signal; started(); return pending; } };
  const executing = f.execute(); await beginning;
  if (mode === 'cancel') controller.abort('explicit fake host cancellation');
  const result = await executing; assert.equal(result.result.executionStatus, 'unknown'); assert.equal(result.result.businessStatus, 'uncertain');
  assert.equal(calls, 1); assert.equal(modelSignal?.aborted, true); assert.equal(f.driver.actions.length, 0); assert.equal(h.counters.factories, 1);
  assert.equal(h.traces.candidates(f.grant.attemptId).length, 0); assert.ok(result.result.unknownOperationIds.length > 0);
  assert.ok(result.scopeEligibility.every(d => !d.proposal));
  const sealed = readTraceFacts(f.w.runs, f.grant.attemptId); assert.equal(f.w.runs.getAttempt(f.grant.attemptId).phase, 'sealed');
  release(decision.back); await new Promise(resolve => setTimeout(resolve, 50));
  assert.equal(calls, 1); assert.equal(f.driver.actions.length, 0); assert.equal(h.traces.candidates(f.grant.attemptId).length, 0);
  assert.deepEqual(readTraceFacts(f.w.runs, f.grant.attemptId), sealed, 'late provider result cannot rewrite acknowledged facts');
});

test('provider rejection propagates without a second strategy/model or operation retry', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); let calls = 0;
  f.ports.model = { request: async () => { calls++; throw Error('fake provider unavailable; no fallback allowed'); } };
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(calls, 1); assert.equal(h.counters.factories, 1);
  assert.equal(f.driver.actions.length, 0); assert.equal(h.traces.candidates(f.grant.attemptId).length, 0);
  assert.ok(r.result.errors.some(e => /provider unavailable/.test(e)));
});
});
