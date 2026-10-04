import test from 'node:test';
import assert from 'node:assert/strict';
import { canonicalJson, type CaseManifest, type ScenarioFixture } from '@vela/wright';
import { executionFixture, bothScopes, fixtureDefinition } from './support/case-fixture.js';

function dependsOnA(m: CaseManifest) { m.scopes[0]!.fixtureIds = ['scenario']; m.groups[0]!.fixtureIds = ['scenario']; }
const proposalIds = (out: Awaited<ReturnType<Awaited<ReturnType<typeof executionFixture>>['execute']>>) => out.scopeEligibility.flatMap(e => e.proposal ? [e.proposal.scopeId] : []);

test('actual fixture prepares once, health executes on each use, dependencies are durable and cleanup is permit-bound after drain', async t => {
  let preparations = 0, health = 0, teardown = 0;
  const fixture = fixtureDefinition('scenario', ['fake-account', 'fake-rules']);
  fixture.prepare = async ctx => { preparations++; await ctx.actions.back(); return { seeded: true, card: 85 }; };
  fixture.health = async (ctx, value) => { health++; assert.deepEqual(value, { seeded: true, card: 85 }); await ctx.page.snapshot({ compact: false }); return 'healthy'; };
  fixture.teardown = async ctx => { teardown++; await ctx.cleanup('fake-rules', 'release'); await ctx.cleanup('fake-account', 'release'); };
  const f = await executionFixture(t, `export const state=[];export async function runCase(ctx){
    state.push(await ctx.fixtures.use('scenario'));state.push(await ctx.fixtures.use('scenario'));${bothScopes}
  }`, { fixtures: [fixture], manifest: dependsOnA });
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'passed', canonicalJson(out.result)); assert.equal(out.result.cleanupStatus, 'confirmed');
  assert.equal(preparations, 1); assert.equal(teardown, 1); assert.equal(health, 6); assert.equal(f.resources.size, 0);
  assert.deepEqual(f.cleanupLog, ['draining:fake-rules:release', 'draining:fake-account:release']);
  assert.equal(proposalIds(out).length, 2);
  const stages = out.facts.filter(e => e.fact.kind.startsWith('fixture.'));
  assert.equal(stages.filter(e => e.fact.kind === 'fixture.begin').length, 1);
  assert.equal(stages.filter(e => e.fact.kind === 'fixture.prepare').length, 1);
  const prepare = stages.find(e => e.fact.kind === 'fixture.prepare')!.fact;
  if (prepare.kind === 'fixture.prepare') assert.equal(prepare.definitionHash, f.m.fixtures[0]!.definitionHash);
  assert.equal(stages.filter(e => e.fact.kind === 'fixture.health').length, 6);
  assert.ok(stages.some(e => e.fact.kind === 'fixture.use' && e.fact.scopeInstanceId));
  assert.ok(stages.some(e => e.fact.kind === 'fixture.use' && e.fact.groupInstanceId));
  const permit = f.w.database.db.prepare('SELECT * FROM cleanup_permits').get()!;
  assert.equal(permit.attempt_id, f.grant.attemptId); assert.equal(Number(permit.generation), f.grant.generation);
  assert.deepEqual(JSON.parse(String(permit.resources)), ['fake-account', 'fake-rules']);
  assert.equal(f.driver.actions.length, 3); assert.equal(f.w.runs.recovery(f.grant.attemptId).length, 0);
});

for (const problem of ['prepare-failed', 'health-failed', 'prepare-timeout']) test(`${problem} blocks dependent scope admission and still attempts real teardown`, async t => {
  let teardown = 0, health = 0;
  const fixture = fixtureDefinition('scenario', ['fake-rules']);
  if (problem === 'prepare-failed') fixture.prepare = async () => { throw Error('seed fixture rejected'); };
  if (problem === 'prepare-timeout') fixture.prepare = async () => { await new Promise(r => setTimeout(r, 250)); return {}; };
  fixture.health = async () => { health++; return problem === 'health-failed' ? 'failed' : 'healthy'; };
  const original = fixture.teardown; fixture.teardown = async (ctx, value) => { teardown++; return original(ctx, value); };
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, { fixtures: [fixture], manifest: dependsOnA,
    ...(problem === 'prepare-timeout' ? { budgets: { timeoutMs: 70, cleanupGraceMs: 100 } } : {}) });
  const out = await f.execute(); assert.notEqual(out.result.businessStatus, 'passed'); assert.equal(proposalIds(out).length, 0);
  assert.equal(out.facts.filter(e => e.fact.kind === 'scope.begin').length, 0); assert.equal(f.driver.actions.length, 0);
  if (problem !== 'prepare-timeout') { assert.equal(teardown, 1); assert.equal(f.resources.size, 0); assert.equal(out.result.cleanupStatus, 'confirmed'); }
  else { assert.equal(out.result.businessStatus, 'uncertain'); assert.equal(out.result.cleanupStatus, 'unresolved'); await new Promise(r => setTimeout(r, 300)); }
  if (problem === 'prepare-failed') assert.equal(health, 0);
});

for (const problem of ['omitted-cleanup', 'extra-resource', 'extra-action', 'duplicate-cleanup', 'cleanup-failed', 'cleanup-intent-ack-rejected', 'cleanup-receipt-ack-rejected', 'foreign-permit', 'permit-extra-resource', 'permit-extra-action']) test(`real cleanup cannot be replaced by a success lifecycle (${problem})`, async t => {
  const fixture = fixtureDefinition('scenario', ['fake-rules']);
  if (problem === 'omitted-cleanup') fixture.teardown = async () => {};
  if (problem === 'extra-resource') fixture.teardown = async ctx => { await ctx.cleanup('unowned-account', 'release'); };
  if (problem === 'extra-action') fixture.teardown = async ctx => { await ctx.cleanup('fake-rules', 'revoke'); };
  if (problem === 'duplicate-cleanup') fixture.teardown = async ctx => { await ctx.cleanup('fake-rules', 'release'); await ctx.cleanup('fake-rules', 'release'); };
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, { fixtures: [fixture], manifest: dependsOnA });
  if (problem === 'cleanup-failed') f.config.cleanup = async () => ({ status: 'failed', evidence: [] });
  if (problem === 'cleanup-intent-ack-rejected' || problem === 'cleanup-receipt-ack-rejected') f.config.append = async (fact, append) => {
    if (fact.kind === (problem === 'cleanup-intent-ack-rejected' ? 'cleanup.intent' : 'cleanup.receipt')) throw Error('SQLite/transport refusal'); return append();
  };
  if (problem === 'foreign-permit') f.config.permit = p => ({ ...p, generation: p.generation + 1 });
  if (problem === 'permit-extra-resource') f.config.permit = p => ({ ...p, resourceIds: [...p.resourceIds, 'unowned-account'] });
  if (problem === 'permit-extra-action') f.config.permit = p => ({ ...p, actions: [...p.actions, 'revoke'] });
  const out = await f.execute(); assert.notEqual(out.result.businessStatus, 'passed'); assert.equal(proposalIds(out).length, 0);
  if (problem !== 'duplicate-cleanup') assert.equal(out.result.cleanupStatus, 'unresolved');
  if (['extra-resource', 'extra-action', 'foreign-permit', 'permit-extra-resource', 'permit-extra-action', 'cleanup-intent-ack-rejected'].includes(problem)) { assert.equal(f.cleanupLog.length, 0); assert.equal(f.resources.size, 1); }
  if (problem === 'duplicate-cleanup') { assert.equal(f.cleanupLog.length, 1); assert.equal(f.resources.size, 0); }
});

test('lost cleanup ACKs recover the same fact without repeating restore/release effects', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, { fixtures: [fixtureDefinition('scenario', ['fake-rules'])], manifest: dependsOnA });
  const lost = new Set<string>();
  f.config.append = async (fact, append) => { const receipt = append(); if (fact.kind.startsWith('cleanup.') && !lost.has(fact.kind)) { lost.add(fact.kind); throw Error('lost durable ACK'); } return receipt; };
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'passed'); assert.equal(f.cleanupLog.length, 1); assert.equal(lost.size, 2); assert.equal(proposalIds(out).length, 2);
});

test('unresolved cleanup retains the original intent and never rewrites a sealed Case on late settlement', async t => {
  let release!: () => void;
  const gate = new Promise<void>(r => { release = r; });
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, { fixtures: [fixtureDefinition('scenario', ['fake-rules'])], manifest: dependsOnA, budgets: { cleanupGraceMs: 100 } });
  f.config.cleanup = async () => { await gate; f.resources.delete('fake-rules'); return { status: 'confirmed', evidence: [] }; };
  try {
    const out = await f.execute(), bytes = canonicalJson(out);
    assert.equal(out.result.cleanupStatus, 'unresolved'); assert.equal(out.result.businessStatus, 'uncertain'); assert.equal(proposalIds(out).length, 0);
    assert.ok(f.w.runs.recovery(f.grant.attemptId).some(e => e.fact.kind === 'cleanup.intent' && e.reason === 'intent_without_receipt'));
    const count = f.w.runs.facts(f.grant.attemptId).length; release(); await new Promise(r => setTimeout(r, 60));
    assert.equal(canonicalJson(out), bytes); assert.equal(f.w.runs.facts(f.grant.attemptId).length, count);
  } finally { release(); }
});

test('a relevant resource-less fixture teardown failure blocks its scope, not a known independent scope', async t => {
  const fixture = fixtureDefinition(); fixture.teardown = async () => { throw Error('teardown state check failed'); };
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, { fixtures: [fixture], manifest: dependsOnA });
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'blocked'); assert.deepEqual(proposalIds(out), ['B']); assert.equal(out.result.cleanupStatus, 'not_required');
  assert.ok(out.scopeEligibility.find(e => e.proposal?.scopeId === 'B')); assert.ok(out.scopeEligibility.some(e => e.reasons.includes('fixture_not_healthy:scenario')));
});

for (const attack of ['hash', 'missing', 'missing-cleanup-definition']) test(`fixture ${attack} mismatch is rejected before body/native admission`, async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, { fixtures: [fixtureDefinition('scenario', ['fake-rules'])], manifest: dependsOnA });
  const definitions = [...f.ports.fixtures];
  f.ports.fixtures = attack === 'missing' ? [] : definitions.map(d => ({ ...d, ...(attack === 'hash' ? { definitionHash: '1'.repeat(64) } : { requiredCleanup: [] }) }));
  const out = await f.execute(); assert.equal(out.facts.some(e => e.fact.kind === 'body.begin'), false); assert.equal(f.driver.actions.length, 0); assert.equal(proposalIds(out).length, 0);
});

test('dynamic fixture use records the actual owned scope dependency, even if not declared on that scope', async t => {
  const fixture: ScenarioFixture = fixtureDefinition(); fixture.teardown = async () => { throw Error('dependency failed late'); };
  const body = bothScopes.replace("await scope.actions.back();", "await scope.useFixture('scenario'); await scope.actions.back();");
  const f = await executionFixture(t, `export async function runCase(ctx){${body}}`, { fixtures: [fixture] });
  const out = await f.execute(); assert.equal(out.result.businessStatus, 'blocked'); assert.deepEqual(proposalIds(out), ['B']);
  const a = out.facts.find(e => e.fact.kind === 'scope.begin' && e.fact.scopeId === 'A')!.fact;
  assert.ok(out.facts.some(e => e.fact.kind === 'fixture.use' && 'scopeInstanceId' in a && e.fact.scopeInstanceId === a.scopeInstanceId));
});
