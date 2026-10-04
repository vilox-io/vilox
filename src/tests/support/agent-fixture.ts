import assert from 'node:assert/strict';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { randomUUID } from 'node:crypto';
import { AgentExecutor, GoalStrategyRegistry, bytesHash, jsonHash, canonicalJson, evaluateScopeEligibility, PublicationRef, verifyTraceSource,
  traceIdentity, type GoalTraceProfile, type Json, type TraceStorePort, type StrategyRegistration, type CaseExecutionResult } from '@vela/wright';
import { runtimeProtocolVersion } from '@vela/device/protocol';
import { TraceRepository, readTraceFacts } from '../../control/trace-repository.js';
import { executionFixture } from './case-fixture.js';
export type AgentFixture = Awaited<ReturnType<typeof executionFixture>>;
export const authorChecks = `
  await ctx.checks.run('ga', { verifies: [A] }, async g => { await g.check('a', async c => { c.expect(await c.captureUI()).ui('condition'); }); });
  await ctx.checks.run('gb', { verifies: [B] }, async g => { await g.check('b', async c => { c.expect(await c.captureUI()).ui('condition'); }); });
`;
export const goalBody = `
export const log=[];
export const runtime={email:'secret-original-02b@example.invalid'};
export const runCase=async ctx=>{
  log.push('author-before'); await ctx.actions.back();
  const A=await ctx.agent.act('A', { email: runtime.email });
  log.push('between');
  const B=await ctx.agent.act('B');
  log.push('checks'); ${authorChecks}
  await ctx.scopes.run('D', async s=>{log.push('deterministic'); await s.actions.back();});
  log.push('author-after');
};`;
export const simpleGoalBody = `export const runtime={email:'secret-original-02b@example.invalid'}; export const runCase=async ctx=>{
  const A=await ctx.agent.act('A', { email: runtime.email });
  const B=await ctx.agent.act('B'); ${authorChecks}
};`;
export const decision = {
  tap: { status: 'action', action: { kind: 'tap', selector: { resourceId: 'download' }, timeoutMs: 1000 } } as Json,
  fill: { status: 'action', action: { kind: 'fill', selector: { resourceId: 'download' }, text: [{ kind: 'slot', name: 'email' }], timeoutMs: 1000 } } as Json,
  back: { status: 'action', action: { kind: 'back' } } as Json,
  done: { status: 'done' } as Json,
  wait: { status: 'wait', condition: { selector: { resourceId: 'download' }, state: 'visible' }, timeoutMs: 1000, stableMs: 0 } as Json,
};
export async function agentHarness(t: { after(fn: () => void | Promise<void>): void }, f: AgentFixture, scripts: Record<string, Json[]> = { A: [decision.tap, decision.fill, decision.wait, decision.done], B: [decision.back, decision.done] }) {
  const counters = { imports: 0, factories: 0, validates: 0, model: 0, requests: [] as { ordinal: number; goal: string; signal: AbortSignal }[] };
  const key = 'test-strategy-' + randomUUID(), root = globalThis as unknown as Record<string, unknown>; root[key] = counters;
  t.after(() => { delete root[key]; });
  const impl = bytesHash(Buffer.from('reviewed-bounded-v2-implementation'));
  const entry = path.join(f.w.root, 'strategy', 'registered.mjs'), builtin = pathToFileURL(path.resolve('packages/wright/dist/index.js')).href;
  const bytes = Buffer.from(`import {createBoundedModelStrategy} from ${JSON.stringify(builtin)};
    globalThis[${JSON.stringify(key)}].imports++;
    export const apiVersion=2; export const implementationHash=${JSON.stringify(impl)};
    export const validate=ports=>{globalThis[${JSON.stringify(key)}].validates++;if('credentials' in ports)throw Error('credential leak');};
    export const createStrategy=ports=>{globalThis[${JSON.stringify(key)}].factories++;return createBoundedModelStrategy(ports);};`);
  mkdirSync(path.dirname(entry), { recursive: true }); writeFileSync(entry, bytes);
  const metadata: StrategyRegistration = { id: 'reviewed-model-v2', apiVersion: 2, implementationHash: impl, module: { hash: bytesHash(bytes), size: bytes.length, mediaType: 'text/javascript' },
    usesModel: true, requiredPorts: ['page', 'actions', 'model', 'budget', 'cancel'], requiredCapabilities: ['semantic-actions'] };
  const registry = new GoalStrategyRegistry();
  registry.register(metadata, { load: async () => ({ bytes: readFileSync(entry), exports: await import(pathToFileURL(entry).href) }) });
  const base = { dataPolicy: { dependence: 'declared' as const, pathParameters: Object.keys(f.m.parameters.values), slots: [] },
    compatibility: { appId: f.m.appId, platform: f.m.platform, deviceProtocolVersion: runtimeProtocolVersion, actionVersion: 'controlled-v2' as const, requiredCapabilities: ['semantic-actions'], geometry: { width: 200, height: 300 }, builds: { policy: 'any' as const } },
    guards: { before: [{ selector: { resourceId: 'download' }, state: 'visible' as const }], after: [{ selector: { resourceId: 'download' }, state: 'visible' as const }] }, maxWaitMs: 1000 };
  const profiles: Record<string, GoalTraceProfile> = { A: { ...base, dataPolicy: { ...base.dataPolicy, slots: [{ name: 'email', type: 'string', sensitive: true }] } }, B: structuredClone(base) };
  const graphs = f.ports.graphs!;
  const traces = new TraceRepository(f.w.database, { strategies: registry, graphs, profile: id => profiles[id] });
  const current = { appId: f.m.appId, platform: f.m.platform, deviceProtocolVersion: runtimeProtocolVersion, actionVersion: 'controlled-v2' as const, capabilities: ['semantic-actions'], buildHash: f.run.request.build.identityHash };
  const install = (overrides: { traces?: TraceStorePort; selection?: { id: string; source: 'explicit' | 'project-default' | 'frozen' }; current?: typeof current } = {}) => {
    f.ports.goal = new AgentExecutor({ registry, traces: overrides.traces ?? traces, graphs, selection: overrides.selection ?? { id: metadata.id, source: 'project-default' }, profiles, current: overrides.current ?? current });
  };
  let cursor: Record<string, number> = {};
  f.ports.model = { request: async (request, signal) => {
    const goal = (request.input as { goal: { id: string } }).goal.id, index = cursor[goal] ?? 0; cursor[goal] = index + 1;
    counters.model++; counters.requests.push({ ordinal: request.modelCallOrdinal, goal, signal });
    assert.ok(Object.isFrozen(request.limits)); assert.equal(signal, f.options.signal ?? signal);
    return structuredClone(scripts[goal]?.[index] ?? decision.done);
  } };
  install();
  const query = (id = 'A') => ({ identity: traceIdentity(f.options.bundle, id, metadata, graphs.resolve(f.options.bundle)!, profiles[id]!), current });
  return { counters, metadata, registry, graphs, profiles, traces, current, install, query, reset: () => { cursor = {}; } };
}
/** Real new Control run/Attempt, SAME immutable body bundle and native fake owner. */
export function nextAgentAttempt(f: AgentFixture, mode: 'learn' | 'replay' | 'relearn') {
  const run = f.w.runs.create({ ...f.run.request, requestId: f.w.database.key('test-rerun'), mode });
  const a = f.w.runs.activate({ schemaVersion: 2, attemptId: run.attempts[0]!.attemptId, expectedGeneration: 0, activationId: f.w.database.key('test-activation'), ownerId: 'worker-test' });
  const grant = { attemptId: a.attemptId, generation: a.generation, ownerId: a.ownerId!, mode };
  f.options.grant = grant; f.options.evidenceIdentityHash = f.w.runs.evidenceIdentity(a.attemptId, a.generation);
  f.grant = grant; f.run = run;
  return grant;
}

/** TEST-ONLY HOST PUBLISHER. Not exported outside src/tests and not an Application
 * command. Reads authoritative SQL+immutable bytes, qualifies every dependency,
 * proves this fake's resource release, then publishes+terminalizes atomically.
 * Production Control/resource authority is explicitly batch03. */
export function publishFromTestHost(f: AgentFixture, h: Awaited<ReturnType<typeof agentHarness>>, options: { afterReferences?: () => void } = {}) {
  const runs = f.w.runs, db = f.w.database;
  const project = () => {
    const a = runs.getAttempt(f.grant.attemptId), facts = readTraceFacts(runs, a.attemptId);
    assert.equal(a.phase, 'sealed'); assert.equal(a.generation, f.grant.generation); assert.equal(a.ownerId, f.grant.ownerId);
    assert.equal(f.resources.size, 0, 'Independent fake resource cleanup confirmation is required');
    for (const e of facts) {
      const evidence = e.fact.kind === 'operation.receipt' ? e.fact.evidence : e.fact.kind === 'check.seal' ? e.fact.result.evidence : [];
      for (const ref of evidence) runs.assets.artifacts.read(ref.artifact);
    }
    const close = { attemptId: a.attemptId, generation: a.generation, ownerId: a.ownerId!, phase: 'sealed' as const, sealSequence: a.sealSequence!, unresolvedFactIds: a.unresolvedFactIds };
    const eligibility = evaluateScopeEligibility({ manifest: f.options.bundle.manifest, grant: f.grant, facts, close,
      cancelRequested: facts.some(e => e.fact.kind === 'execution.error' && e.fact.classification === 'cancel'), pendingOperationIds: runs.recovery(a.attemptId).filter(e => e.fact.kind === 'operation.intent').map(e => (e.fact as { operationId: string }).operationId) });
    const selected = h.traces.candidates(a.attemptId).flatMap(candidate => {
      const proposal = eligibility.find(d => d.scopeInstanceId === candidate.ref.scopeInstanceId)?.proposal;
      if (!proposal) return [];
      const r = candidate.revision, begin = facts.find(e => e.fact.kind === 'scope.begin' && e.fact.scopeInstanceId === r.source.scopeInstanceId)!.fact;
      assert.equal(begin.kind, 'scope.begin');
      if (begin.kind !== 'scope.begin') throw Error('missing scope');
      verifyTraceSource(r, { bundle: f.options.bundle, grant: f.grant, scopeId: begin.scopeId, scopeInstanceId: begin.scopeInstanceId, occurrence: begin.occurrence, slots: begin.slotValues ?? {},
        strategy: h.registry.metadata(r.strategy.id)!, graph: h.graphs.resolve(f.options.bundle)!, maxWaitMs: h.profiles[begin.scopeId]!.maxWaitMs, sourceBuildHash: f.run.request.build.identityHash, facts });
      return [{ ...candidate, proposal }];
    });
    assert.ok(selected.length, 'No independently qualified candidate; never accept a worker eligible bit');
    return { a, facts, selected };
  };
  const before = project(), stable = jsonHash({ a: before.a, facts: before.facts, selected: before.selected });
  return db.transaction(() => {
    const actual = project(); assert.equal(jsonHash(actual), stable, 'No facts/owner/dependency drift before the terminal transaction');
    const publication = PublicationRef.parse({ schemaVersion: 2, publicationId: db.key('test-publication'), attemptId: actual.a.attemptId, generation: actual.a.generation,
      manifestHash: f.options.bundle.manifestArtifact.hash, sealSequence: actual.a.sealSequence!, serverSequence: actual.a.sealSequence! + 1,
      dependencyStateHash: jsonHash(actual.selected.map(c => c.proposal.dependencyStateHash)), revisions: actual.selected.map(c => {
        const r = c.revision, i = r.identity;
        return { schemaVersion: 2, revisionId: r.revisionId, artifact: c.ref.artifact, caseVersionId: i.caseVersionId, scopeId: i.scopeId, helperGraphHash: i.helperGraphHash,
          checkGraphHash: i.checkGraphHash, fixtureGraphHash: i.fixtureGraphHash, parameterIdentityHash: i.parameterIdentityHash, sourceBuildHash: r.source.sourceBuildHash, compatibilityHash: i.compatibilityHash, validatedByFactIds: c.proposal.validatedByFactIds };
      }) });
    db.db.prepare('INSERT INTO trace_publications VALUES(?,?,?,?,?,?,?,?)').run(publication.publicationId, 2, publication.attemptId, publication.generation, publication.manifestHash, publication.sealSequence, jsonHash(publication), canonicalJson(publication));
    for (const c of actual.selected) db.db.prepare('INSERT INTO trace_revisions(revision_id,candidate_id,publication_id) VALUES(?,?,?)').run(c.revision.revisionId, c.ref.candidateId, publication.publicationId);
    options.afterReferences?.();
    assert.equal(db.db.prepare("UPDATE attempts SET phase='terminal' WHERE id=? AND generation=? AND phase='sealed'").run(publication.attemptId, publication.generation).changes, 1);
    return publication;
  });
}
export function assertPassed(result: CaseExecutionResult, count = 2) {
  assert.equal(result.result.businessStatus, 'passed', JSON.stringify(result.result.diagnostics));
  assert.equal(result.result.checks.length, count); assert.equal(result.result.checks.filter(c => c.verdict === 'passed').length, count);
}
