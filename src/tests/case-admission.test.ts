import test from 'node:test';
import assert from 'node:assert/strict';
import { CaseContext, bytesHash, canonicalJson, versionHash, type CaseManifest } from '@vela/wright';
import { projectId } from './support/workspace-fixture.js';
import { executionFixture, bothScopes, fixtureDefinition } from './support/case-fixture.js';

// Ordinary JSON with both noncanonical key order and whitespace, frozen as-is.
const prettyManifest = (manifest: CaseManifest) => Buffer.from(JSON.stringify(
  Object.fromEntries(Object.entries(manifest).reverse()), null, 2) + '\n');

function trackWork(f: Awaited<ReturnType<typeof executionFixture>>) {
  const calls = { bodyLoads: 0, fixturePrepares: 0 };
  const load = f.options.bodyModule.load;
  f.options.bodyModule = { load: async (...args) => { calls.bodyLoads++; return load(...args); } };
  const prepare = f.ports.fixtures[0]!.prepare;
  f.ports.fixtures = f.ports.fixtures.map(definition => ({ ...definition, prepare: async context => {
    calls.fixturePrepares++; return prepare(context);
  } }));
  return calls;
}
const withFixture = () => ({ fixtures: [fixtureDefinition()], manifest: (m: CaseManifest) => { m.scopes[0]!.fixtureIds = ['scenario']; }, encodeManifest: prettyManifest });

function assertBeforeDispatch(f: Awaited<ReturnType<typeof executionFixture>>, calls: ReturnType<typeof trackWork>, out: Awaited<ReturnType<typeof f.execute>>) {
  assert.notEqual(out.result.businessStatus, 'passed');
  assert.equal(out.facts.some(e => e.fact.kind === 'body.begin' || e.fact.kind === 'fixture.begin' || e.fact.kind === 'operation.intent'), false);
  assert.deepEqual(calls, { bodyLoads: 0, fixturePrepares: 0 });
  assert.equal(f.driver.actions.length, 0);
  assert.equal(out.scopeEligibility.some(e => e.proposal), false);
}

test('noncanonical physical manifest JSON imports, freezes and executes without rewriting its immutable identity', async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, withFixture());
  const original = structuredClone(f.options.bundle), bytes = f.definition.files.get(original.manifestFile)!;
  assert.notEqual(bytesHash(bytes), bytesHash(Buffer.from(canonicalJson(original.manifest))));
  assert.deepEqual(f.w.assets.artifacts.read(original.manifestArtifact), Buffer.from(bytes));
  assert.equal(original.manifestArtifact.size, bytes.byteLength);
  assert.equal(original.hash, versionHash(original));
  let verified = false;
  const read = f.ports.evidence.read, load = f.options.bodyModule.load;
  f.ports.evidence.read = async ref => {
    if (!verified) {
      assert.deepEqual(ref, original.manifestArtifact);
      assert.equal(f.driver.actions.length, 0);
      assert.equal(f.w.runs.facts(f.grant.attemptId).length, 0);
      const actual = await read(ref); verified = true; return actual;
    }
    return read(ref);
  };
  f.options.bodyModule = { load: async (...args) => { assert.equal(verified, true); return load(...args); } };
  f.ports.fixtures = f.ports.fixtures.map(definition => ({ ...definition, prepare: async context => {
    assert.equal(verified, true); return definition.prepare(context);
  } }));
  const out = await f.execute();
  assert.equal(out.result.businessStatus, 'passed', canonicalJson(out.result));
  assert.equal(f.driver.actions.length, 2);
  assert.equal(out.scopeEligibility.filter(e => e.proposal).length, 2);
  assert.deepEqual(f.options.bundle, original);
  assert.deepEqual(f.w.assets.getCase(projectId, original.caseId, original.versionId), original);
  assert.deepEqual(f.w.assets.artifacts.read(original.manifestArtifact), Buffer.from(bytes));
});

for (const attack of ['same-size-tamper', 'wrong-size', 'unreadable'] as const) test(`frozen manifest ${attack} is rejected before body loading, fixture or SDK dispatch`, async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, withFixture());
  const calls = trackWork(f), read = f.ports.evidence.read;
  f.ports.evidence.read = async ref => {
    const bytes = Buffer.from(await read(ref));
    assert.deepEqual(ref, f.options.bundle.manifestArtifact);
    if (attack === 'unreadable') throw Error('immutable manifest unavailable');
    if (attack === 'wrong-size') return Buffer.concat([bytes, Buffer.from(' ')]);
    const index = bytes.indexOf('Case case-a'); assert.ok(index >= 0);
    bytes[index] = '!'.charCodeAt(0); // Still valid JSON and the same size, but a different hash.
    return bytes;
  };
  const out = await f.execute();
  assertBeforeDispatch(f, calls, out);
  assert.ok(out.result.diagnostics!.some(d => d.classification === 'evidence'));
  assert.deepEqual(await f.session.history(), []);
});

for (const attack of ['different-json-content', 'invalid-json'] as const) test(`manifest ${attack} cannot pass even with self-consistent artifact and bundle hashes`, async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, withFixture());
  const calls = trackWork(f), bundle = structuredClone(f.options.bundle);
  const bytes = attack === 'invalid-json' ? Buffer.from('{not JSON') : prettyManifest({ ...bundle.manifest, title: 'Substituted manifest content' });
  // A new attacker-supplied reference, not a rewrite/rehash of the stored version.
  bundle.manifestArtifact = f.w.assets.artifacts.putVerified(bytes, bundle.manifestArtifact.mediaType);
  bundle.hash = versionHash(bundle); f.options.bundle = bundle;
  assert.equal(bytesHash(bytes), bundle.manifestArtifact.hash);
  assert.equal(bytes.length, bundle.manifestArtifact.size);
  const out = await f.execute();
  assertBeforeDispatch(f, calls, out);
  assert.ok(out.result.diagnostics!.some(d => d.classification === 'contract'));
  assert.deepEqual(await f.session.history(), []);
});

for (const identity of ['bundle', 'parameter'] as const) test(`static ${identity} identity checks remain mandatory despite async manifest verification`, async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, withFixture());
  const calls = trackWork(f), bundle = structuredClone(f.options.bundle);
  if (identity === 'bundle') bundle.hash = 'f'.repeat(64);
  else { bundle.manifest.parameters.values.card = 86; bundle.hash = versionHash(bundle); }
  let reads = 0; f.ports.evidence.read = async () => { reads++; throw Error('must not read'); };
  assert.throws(() => new CaseContext({ ...f.options, bundle }), /Frozen bundle\/parameter data/);
  assert.equal(reads, 0); assert.deepEqual(calls, { bodyLoads: 0, fixturePrepares: 0 });
  assert.equal(f.driver.actions.length, 0);
});

test('manifest IO consumes the shared Case budget and a late read cannot admit body/fixture/native work', { timeout: 5000 }, async t => {
  const f = await executionFixture(t, `export async function runCase(ctx){${bothScopes}}`, { ...withFixture(), budgets: { timeoutMs: 120, cleanupGraceMs: 100 } });
  const calls = trackWork(f), read = f.ports.evidence.read;
  let entered!: () => void, release!: () => void;
  const started = new Promise<void>(resolve => { entered = resolve; }), gate = new Promise<void>(resolve => { release = resolve; });
  f.ports.evidence.read = async ref => { entered(); await gate; return read(ref); };
  try {
    const running = f.execute(); await started;
    const out = await running, bytes = canonicalJson(out), factCount = f.w.runs.facts(f.grant.attemptId).length;
    assertBeforeDispatch(f, calls, out);
    assert.equal(out.result.businessStatus, 'uncertain');
    assert.ok(out.result.diagnostics!.some(d => d.classification === 'deadline'));
    release(); await new Promise(resolve => setTimeout(resolve, 50));
    assert.deepEqual(calls, { bodyLoads: 0, fixturePrepares: 0 });
    assert.equal(f.driver.actions.length, 0); assert.deepEqual(await f.session.history(), []);
    assert.equal(f.w.runs.facts(f.grant.attemptId).length, factCount);
    assert.equal(canonicalJson(out), bytes);
    assert.ok(f.late.length > 0);
  } finally { release(); }
});
