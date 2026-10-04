import test from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, chmodSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { canonicalJson, jsonHash, verifyTraceSource, type TraceRevision, type ArtifactRef } from '@vela/wright';
import { WorkspaceDatabase, WORKSPACE_SCHEMA_VERSION } from '../workspace-db.js';
import { TraceRepository, TraceRepositoryError, readTraceFacts } from '../control/trace-repository.js';
import { executionFixture } from './support/case-fixture.js';
import { agentHarness, nextAgentAttempt, publishFromTestHost, assertPassed, simpleGoalBody } from './support/agent-fixture.js';

test('concrete candidates survive reopen, are immutable/idempotent and never selectable before authorized test-host publication', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); assertPassed(await f.execute());
  const candidates = h.traces.candidates(f.grant.attemptId), a = candidates[0]!;
  assert.equal((await h.traces.lookup(h.query())).status, 'miss');
  assert.deepEqual(await h.traces.storeCandidate(a.ref.candidateId, a.revision), a.ref);
  assert.equal(h.traces.candidates(f.grant.attemptId).length, 2);
  await assert.rejects(h.traces.storeCandidate(a.ref.candidateId, { ...a.revision, source: { ...a.revision.source, sourceBuildHash: 'b'.repeat(64) } }), /different bytes/);
  await assert.rejects(h.traces.storeCandidate('late-different-id', a.revision), (e: unknown) => e instanceof TraceRepositoryError && e.code === 'CANDIDATE_FENCED');
  assert.throws(() => f.w.database.db.prepare("UPDATE trace_candidates SET scope_id='different' WHERE candidate_id=?").run(a.ref.candidateId), /immutable record/);
  assert.throws(() => f.w.database.db.prepare('DELETE FROM trace_candidates WHERE candidate_id=?').run(a.ref.candidateId), /immutable record/);
  f.w.database.close();
  const reopened = new WorkspaceDatabase(f.w.root), repo = new TraceRepository(reopened); t.after(() => reopened.close());
  assert.equal(reopened.db.prepare('PRAGMA user_version').get()!.user_version, WORKSPACE_SCHEMA_VERSION);
  assert.deepEqual(repo.candidate(a.ref.candidateId), a); assert.equal((await repo.lookup(h.query())).status, 'miss');
  assert.equal(reopened.db.prepare('SELECT COUNT(*) n FROM trace_publications').get()!.n, 0);
});

test('test-host publication+terminal is one SQL transaction; injected failure leaves candidate only, reopen recovers no phantom revision', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); assertPassed(await f.execute());
  assert.throws(() => publishFromTestHost(f, h, { afterReferences: () => { throw Error('test-only fault after references'); } }), /fault after references/);
  assert.equal(f.w.runs.getAttempt(f.grant.attemptId).phase, 'sealed');
  for (const table of ['trace_publications', 'trace_revisions']) assert.equal(f.w.database.db.prepare(`SELECT COUNT(*) n FROM ${table}`).get()!.n, 0);
  assert.equal(h.traces.candidates(f.grant.attemptId).length, 2); assert.equal((await h.traces.lookup(h.query())).status, 'miss');
  f.w.database.close(); assert.equal((await h.traces.lookup(h.query())).status, 'miss');
  const publication = publishFromTestHost(f, h); assert.equal(f.w.runs.getAttempt(f.grant.attemptId).phase, 'terminal');
  assert.equal((await h.traces.lookup(h.query())).status, 'hit');
  f.w.database.close(); const reopened = new TraceRepository(f.w.database);
  assert.equal((await reopened.lookup(h.query())).status, 'hit'); assert.equal(publication.revisions.length, 2);
  assert.throws(() => f.w.database.db.prepare('DELETE FROM trace_revisions').run(), /immutable record/);
  assert.throws(() => f.w.database.db.prepare("UPDATE trace_publications SET payload='{}'").run(), /immutable record/);
});

for (const phase of ['draining', 'fenced'] as const) test(`candidate storage rereads actual ${phase} owner/generation, not a worker eligible bit`, async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f), original = h.traces.storeCandidate.bind(h.traces);
  h.traces.storeCandidate = async (id, revision) => {
    if (phase === 'fenced') f.w.runs.advanceGeneration({ schemaVersion: 2, attemptId: f.grant.attemptId, expectedGeneration: f.grant.generation, activationId: 'trace-recovery', ownerId: 'recovery-host' });
    else { f.w.runs.stop(f.grant.attemptId, f.grant.generation); f.w.runs.drain(f.grant.attemptId, f.grant.generation); }
    return original(id, revision);
  };
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(h.traces.candidates(f.grant.attemptId).length, 0);
  assert.equal(f.w.database.db.prepare('SELECT COUNT(*) n FROM trace_revisions').get()!.n, 0);
});

test('candidate SQL failure after durable blob preparation rolls back artifact/candidate references, leaves only an unselectable orphan', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f), prepared: ArtifactRef[] = [], prepare = h.traces.artifacts.prepare.bind(h.traces.artifacts);
  h.traces.artifacts.prepare = (bytes, media) => { const ref = prepare(bytes, media); prepared.push(ref); return ref; };
  f.w.database.db.exec("CREATE TRIGGER test_only_candidate_failure BEFORE INSERT ON trace_candidates BEGIN SELECT RAISE(ABORT,'injected candidate SQL failure'); END;");
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(prepared.length, 1);
  const ref = prepared[0]!; assert.ok(existsSync(path.join(h.traces.artifacts.directory, ref.hash)));
  assert.equal(f.w.database.db.prepare('SELECT * FROM artifacts WHERE hash=?').get(ref.hash), undefined);
  assert.equal(h.traces.candidates(f.grant.attemptId).length, 0); assert.equal((await h.traces.lookup(h.query())).status, 'miss');
  assert.ok(r.result.diagnostics?.some(d => d.classification === 'evidence'));
});

test('artifact preparation failure produces zero SQL references and no published selection', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f);
  h.traces.artifacts.prepare = () => { throw Error('injected fsync/link failure'); };
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(h.traces.candidates(f.grant.attemptId).length, 0); assert.equal((await h.traces.lookup(h.query())).status, 'miss');
});

for (const forgery of ['step-text', 'step-guard', 'scope-guard', 'boundary-binding', 'input-hash', 'intent-fact', 'receipt-fact', 'sdk-hash', 'source-bundle'] as const) test(`candidate must match actual acknowledged intent/receipt identity: reject forged ${forgery}`, async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f), store = h.traces.storeCandidate.bind(h.traces);
  h.traces.storeCandidate = async (id, original) => {
    const r = structuredClone(original);
    if (forgery === 'step-text') { const step = r.steps.find(s => s.kind === 'fill')!; assert.equal(step.kind, 'fill'); if (step.kind === 'fill') step.text = [{ kind: 'literal', value: 'dishonest-unrelated-fill' }]; }
    if (forgery === 'step-guard') r.steps[0]!.before = [{ selector: { resourceId: 'fabricated-context' }, state: 'visible' }];
    if (forgery === 'scope-guard' && 'guardPolicy' in r) { r.guardPolicy.scope.before = [{ selector: { resourceId: 'fabricated-entry' }, state: 'visible' }]; r.identity.guardHash = jsonHash(r.guardPolicy); }
    if (forgery === 'boundary-binding' && 'guardPolicy' in r) r.source.boundaries.entry.receiptFactId = r.source.boundaries.exit.receiptFactId;
    if (forgery === 'input-hash') r.source.operations[0]!.inputHash = 'f'.repeat(64);
    if (forgery === 'intent-fact') r.source.operations[0]!.intentFactId = 'not-the-actual-intent';
    if (forgery === 'receipt-fact') r.source.operations[0]!.receiptFactId = 'not-the-actual-receipt';
    if (forgery === 'sdk-hash') r.source.operations[0]!.sdkReceiptHash = 'f'.repeat(64);
    if (forgery === 'source-bundle') r.source.bundleHash = 'f'.repeat(64);
    return store(id, r);
  };
  const result = await f.execute(); assert.notEqual(result.result.businessStatus, 'passed'); assert.equal(h.traces.candidates(f.grant.attemptId).length, 0);
  assert.ok(result.result.diagnostics?.some(d => d.classification === 'evidence'));
});

for (const tamper of ['bytes', 'sql-reference', 'unsupported-protocol', 'native-source', 'business-evidence'] as const) test(`published ${tamper} corruption is explicit, not a miss or learning fallback`, async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); assertPassed(await f.execute()); publishFromTestHost(f, h);
  const candidate = h.traces.candidates(f.grant.attemptId).find(c => c.revision.identity.scopeId === 'A')!;
  if (tamper === 'bytes') { const file = path.join(h.traces.artifacts.directory, candidate.ref.artifact.hash); chmodSync(file, 0o600); writeFileSync(file, 'tampered'); }
  else if (tamper === 'native-source') {
    const source = structuredClone(readTraceFacts(f.w.runs, f.grant.attemptId).find(e => e.fact.factId === candidate.revision.source.operations[0]!.intentFactId)!.fact);
    assert.equal(source.kind, 'operation.intent'); if (source.kind !== 'operation.intent') throw Error('missing source intent');
    source.inputHash = 'f'.repeat(64); // Repair the outer payload checksum too: source-binding validation must still reject.
    f.w.database.db.exec('DROP TRIGGER attempt_facts_immutable_update');
    f.w.database.db.prepare('UPDATE attempt_facts SET payload=?,payload_hash=? WHERE fact_id=?').run(canonicalJson(source), jsonHash(source), source.factId);
  } else if (tamper === 'business-evidence') {
    const check = readTraceFacts(f.w.runs, f.grant.attemptId).find(e => e.fact.kind === 'check.seal')!.fact;
    if (check.kind !== 'check.seal') throw Error('missing check');
    const file = path.join(h.traces.artifacts.directory, check.result.evidence[0]!.artifact.hash); chmodSync(file, 0o600); writeFileSync(file, '{}');
  } else {
    f.w.database.db.exec('DROP TRIGGER trace_candidates_immutable_update');
    if (tamper === 'unsupported-protocol') f.w.database.db.exec('PRAGMA ignore_check_constraints=ON');
    f.w.database.db.prepare(`UPDATE trace_candidates SET ${tamper === 'sql-reference' ? 'artifact_size=artifact_size+1' : 'schema_version=99'} WHERE candidate_id=?`).run(candidate.ref.candidateId);
    f.w.database.db.exec('PRAGMA ignore_check_constraints=OFF');
  }
  // CHECK constraints remain authority; deliberately use SQLite's test-only bypass
  // only for the unknown-protocol corruption fixture.
  await assert.rejects(h.traces.lookup(h.query()));
  nextAgentAttempt(f, 'learn'); const models = h.counters.model, factories = h.counters.factories, native = f.driver.actions.length;
  const r = await f.execute(); assert.notEqual(r.result.businessStatus, 'passed'); assert.equal(h.counters.model, models); assert.equal(h.counters.factories, factories); assert.equal(f.driver.actions.length, native);
});

test('test-host rereads check evidence hashes; post-ACK evidence tampering cannot publish candidates', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); assertPassed(await f.execute());
  const facts = readTraceFacts(f.w.runs, f.grant.attemptId), check = facts.find(e => e.fact.kind === 'check.seal')!.fact;
  assert.equal(check.kind, 'check.seal'); if (check.kind !== 'check.seal') throw Error('no check');
  const file = path.join(h.traces.artifacts.directory, check.result.evidence[0]!.artifact.hash); chmodSync(file, 0o600); writeFileSync(file, '{}');
  assert.throws(() => publishFromTestHost(f, h), /corrupt|hash|missing/i); assert.equal(f.w.runs.getAttempt(f.grant.attemptId).phase, 'sealed'); assert.equal((await h.traces.lookup(h.query())).status, 'miss');
});

test('test-only disability hides only selected revision and preserves immutable history/candidates', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); assertPassed(await f.execute()); const p = publishFromTestHost(f, h), a = p.revisions.find(r => r.scopeId === 'A')!;
  f.w.database.db.prepare('INSERT INTO trace_disabled VALUES(?,?,?)').run(a.revisionId, 'TEST-ONLY policy disable', new Date().toISOString());
  assert.equal((await h.traces.lookup(h.query())).status, 'disabled'); assert.equal((await h.traces.lookup(h.query('B'))).status, 'hit');
  assert.equal(f.w.database.db.prepare('SELECT COUNT(*) n FROM trace_revisions').get()!.n, 2); assert.equal(h.traces.candidates(f.grant.attemptId).length, 2);
});

test('test-host cannot use stale candidate source facts or a caller provided passed/eligible bit', async t => {
  const f = await executionFixture(t, simpleGoalBody), h = await agentHarness(t, f); const result = await f.execute(); assertPassed(result);
  const candidate = h.traces.candidates(f.grant.attemptId)[0]!, r = candidate.revision;
  const facts = readTraceFacts(f.w.runs, f.grant.attemptId).filter(e => !r.source.operations.some(o => o.receiptFactId === e.fact.factId));
  const begin = readTraceFacts(f.w.runs, f.grant.attemptId).find(e => e.fact.kind === 'scope.begin' && e.fact.scopeInstanceId === r.source.scopeInstanceId)!.fact;
  assert.equal(begin.kind, 'scope.begin'); if (begin.kind !== 'scope.begin') throw Error('no scope');
  assert.throws(() => verifyTraceSource(r, { bundle: f.options.bundle, grant: f.grant, scopeId: begin.scopeId, scopeInstanceId: begin.scopeInstanceId, occurrence: begin.occurrence, slots: begin.slotValues ?? {},
    strategy: h.metadata, graph: h.graphs.resolve(f.options.bundle)!, maxWaitMs: h.profiles[begin.scopeId]!.maxWaitMs, sourceBuildHash: f.run.request.build.identityHash, facts }), /Incomplete|actual ACKed/);
  assert.equal('publish' in h.traces, false); assert.equal('publishPassed' in h.traces, false); assert.equal('publishEligible' in h.traces, false);
  assert.equal((await h.traces.lookup(h.query())).status, 'miss'); assert.notEqual(jsonHash(result.scopeEligibility), r.identity.scopeHash);
});
