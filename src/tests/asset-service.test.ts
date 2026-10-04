import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync, writeFileSync, readdirSync, chmodSync } from 'node:fs';
import path from 'node:path';
import { CaseBundle, CaseManifest, CaseResult, CheckResult, SuiteSnapshot } from '@vela/wright';
import { AssetRepository } from '../assets/asset-repository.js';
import { AssetService } from '../application/asset-service.js';
import { AssetError, validateBundle, validateSuiteCoverage, versionHash } from '../assets/bundle.js';
import { WorkspaceDatabase } from '../workspace-db.js';
import { fixtureAssets, rehashBundle, temporaryWorkspace, projectId, checkResult } from './support/workspace-fixture.js';

const codes = (v: ReturnType<typeof validateBundle>) => v.issues.map(i => i.code);
const rejectsWith = (fn: () => unknown, code: string) => assert.throws(fn, (e: unknown) => e instanceof AssetError && e.code === code);
function freezeOne(w: ReturnType<typeof temporaryWorkspace>, d: ReturnType<typeof fixtureAssets>, snapshotId = 'snapshot') {
  return w.service.freeze({ schemaVersion: 2, projectId, suiteId: 'suite', snapshotId, kind: d.bundle.manifest.kind, executionApplicability: { platform: d.bundle.manifest.platform, parameterHashes: [d.bundle.manifest.parameters.hash] }, cases: [{ id: d.bundle.caseId, versionId: d.bundle.versionId }], requirements: [{ id: d.requirement.requirementId, versionId: d.requirement.versionId }] });
}

test('imports/freeze read real immutable bytes, source mappings and old versions; never load body/helper/conftest', t => {
  const w = temporaryWorkspace(); t.after(() => w.dispose());
  const marker = path.join(w.root, 'must-not-exist'), d = fixtureAssets({ marker });
  const before = structuredClone(d.bundle), beforeFiles = [...d.files].map(([name, bytes]) => [name, Buffer.from(bytes)]);
  const direct = validateBundle(d.bundle, [d.requirement], d.files);
  assert.equal(direct.freezeable, true); assert.equal(direct.runnable, false); assert.equal(direct.acceptance, 'not_run');
  assert.deepEqual(d.bundle, before); assert.deepEqual([...d.files].map(([name, bytes]) => [name, Buffer.from(bytes)]), beforeFiles);
  w.service.importRequirement(projectId, d.requirement, d.requirementFiles);
  w.service.importDraft(projectId, d.bundle, d.files);
  const first = freezeOne(w, d);
  assert.equal(existsSync(marker), false);
  const shown = w.service.show(projectId, d.bundle.caseId);
  assert.equal(shown.validation.conversion, 'compiled'); assert.equal(shown.validation.semantics, 'confirmed');
  assert.equal(shown.validation.assertionHealth, 'valid'); assert.equal(shown.validation.mapping, 'mapped');
  assert.equal(shown.validation.capability, 'unknown'); assert.equal(shown.validation.readiness, 'unknown');
  assert.equal(w.service.validate(projectId, d.bundle, d.files, ['ui_actions', 'event_capture']).runnable, false);
  assert.equal(w.service.validate(projectId, d.bundle, d.files, ['ui_actions', 'event_capture']).readiness, 'unknown');
  assert.equal(w.service.validate(projectId, d.bundle, d.files, ['ui_actions', 'event_capture'], 'ready').runnable, true);
  assert.equal(w.service.validate(projectId, d.bundle, d.files, ['ui_actions']).capability, 'unsupported');
  assert.equal(w.service.validate(projectId, d.bundle, d.files, ['ui_actions', 'event_capture'], 'not_ready').runnable, false);
  assert.equal(w.service.validate(projectId, d.bundle, d.files, ['ui_actions', 'event_capture']).acceptance, 'not_run');
  const mappings = w.assets.sourceMappings(projectId, d.bundle.manifest.source.fileHash);
  assert.equal(mappings.length, 1); assert.equal(mappings[0]!.parameterHash, d.bundle.manifest.parameters.hash);
  assert.equal(mappings[0]!.converterVersion, 'fixture-converter-v2');
  assert.equal(w.assets.sourceMappings(projectId, d.requirement.source.fileHash)[0]!.kind, 'requirement');
  w.service.importDraft(projectId, d.bundle, d.files); assert.equal(w.assets.listVersions(projectId, 'case', d.bundle.caseId).length, 1);
  w.service.importRequirement(projectId, d.requirement, d.requirementFiles); assert.equal(w.assets.listVersions(projectId, 'requirement', d.requirement.requirementId).length, 1);

  const next = structuredClone(d.bundle), nextFiles = new Map(d.files);
  next.versionId = 'c2'; next.manifest.versionId = 'c2'; next.manifest.body.manifestVersionId = 'c2'; next.manifest.coverage[0]!.caseVersionId = 'c2';
  next.manifest.checks[0]!.expectation.versionId = 'e2'; next.manifest.checks[0]!.expectation.expected = 2;
  nextFiles.set('case.ts', Buffer.from('throw Error("new immutable version, still not executed");'));
  rehashBundle(next, nextFiles);
  rejectsWith(() => w.service.saveVersion(projectId, next, nextFiles, 'not-current'), 'ASSET_VERSION_CONFLICT');
  w.service.saveVersion(projectId, next, nextFiles, 'c1');
  assert.equal(w.assets.getCase(projectId, d.bundle.caseId).versionId, 'c2');
  assert.deepEqual(w.assets.getSnapshot(projectId, first.snapshotId), first);
  assert.deepEqual(w.assets.getCase(projectId, d.bundle.caseId, 'c1'), before);
  d.files.set('case.ts', Buffer.from('original workspace changed after import'));
  assert.deepEqual(w.assets.getCase(projectId, d.bundle.caseId, 'c1'), before);
  const changedSameIdentity = structuredClone(next); changedSameIdentity.manifest.title = 'tamper'; rehashBundle(changedSameIdentity, nextFiles);
  rejectsWith(() => w.service.saveVersion(projectId, changedSameIdentity, nextFiles, 'c2'), 'IMMUTABLE_VERSION_CONFLICT');
  const dbFile = path.join(w.root, 'workspace.sqlite'); w.database.close(); assert.equal(existsSync(dbFile), true);
  const reopened = new WorkspaceDatabase(w.root);
  try {
    const repository = new AssetRepository(reopened), service = new AssetService(repository);
    assert.deepEqual(repository.getSnapshot(projectId, first.snapshotId), first);
    assert.equal(service.show(projectId, d.bundle.caseId).bundle.versionId, 'c2');
    assert.equal(repository.listVersions(projectId, 'case', d.bundle.caseId).length, 2);
    assert.equal(existsSync(marker), false);
  } finally { reopened.close(); }
});

test('rejects bytes/helper/source/parameter/coverage mismatches without inserting references', t => {
  const w = temporaryWorkspace(); t.after(() => w.dispose());
  const d = fixtureAssets(); w.service.importRequirement(projectId, d.requirement, d.requirementFiles);
  const bodyBytes = new Map(d.files); bodyBytes.set('case.ts', Buffer.from('tampered'));
  assert.ok(codes(validateBundle(d.bundle, [d.requirement], bodyBytes)).includes('FILE_HASH_MISMATCH'));
  rejectsWith(() => w.service.importDraft(projectId, d.bundle, bodyBytes), 'FILE_HASH_MISMATCH');
  const helperBytes = new Map(d.files); helperBytes.delete('helper.ts');
  assert.ok(codes(validateBundle(d.bundle, [d.requirement], helperBytes)).includes('FILE_HASH_MISMATCH'));
  const parameter = structuredClone(d.bundle), parameterFiles = new Map(d.files); parameter.manifest.parameters.values.card = 100; rehashBundle(parameter, parameterFiles);
  assert.ok(codes(validateBundle(parameter, [d.requirement], parameterFiles)).includes('PARAMETER_HASH_MISMATCH'));
  const checkSource = structuredClone(d.bundle), checkFiles = new Map(d.files); checkSource.manifest.coverage[0]!.checkSource.symbol = 'wrong-symbol'; rehashBundle(checkSource, checkFiles);
  assert.ok(codes(validateBundle(checkSource, [d.requirement], checkFiles)).includes('CHECK_SOURCE_MISMATCH'));
  const reqSource = structuredClone(d.bundle), reqFiles = new Map(d.files); reqSource.manifest.coverage[0]!.requirementSource.startLine = 2; reqSource.manifest.coverage[0]!.requirementSource.endLine = 2; rehashBundle(reqSource, reqFiles);
  assert.ok(codes(validateBundle(reqSource, [d.requirement], reqFiles)).includes('REQUIREMENT_SOURCE_MISMATCH'));
  const source = structuredClone(d.bundle), sourceFiles = new Map(d.files); source.manifest.source.fileHash = 'e'.repeat(64); rehashBundle(source, sourceFiles);
  assert.ok(codes(validateBundle(source, [d.requirement], sourceFiles)).includes('SOURCE_HASH_MISMATCH'));
  const badVersion = structuredClone(d.bundle), versionFiles = new Map(d.files); badVersion.manifest.requirements[0]!.hash = 'e'.repeat(64); rehashBundle(badVersion, versionFiles);
  rejectsWith(() => w.service.importDraft(projectId, badVersion, versionFiles), 'REQUIREMENT_REFERENCE_INVALID');
  const extraFile = new Map(d.files); extraFile.set('../escape', Buffer.from('not allowed'));
  assert.ok(codes(validateBundle(d.bundle, [d.requirement], extraFile)).includes('UNDECLARED_FILE'));
  assert.equal(w.database.db.prepare('SELECT COUNT(*) AS count FROM case_versions').get()!.count, 0);
  assert.equal(w.database.db.prepare('SELECT COUNT(*) AS count FROM artifacts').get()!.count, 1);
});

test('schema bindings are unique, declared, nonempty when cacheable, and body versions cannot drift', () => {
  const d = fixtureAssets(), m = d.bundle.manifest;
  const mutations: ((v: typeof m) => void)[] = [
    v => v.checks.push(structuredClone(v.checks[0]!)),
    v => v.scopes.push(structuredClone(v.scopes[0]!)),
    v => v.groups[0]!.checkIds.push('event-count'),
    v => v.groups[0]!.scopeIds.push('undeclared'),
    v => v.groups[0]!.fixtureIds.push('undeclared'),
    v => { v.groups = []; },
    v => { v.scopes[0]!.cacheable = true; v.groups[0]!.scopeIds = []; },
    v => { v.body.manifestVersionId = 'different'; },
    v => { v.coverage[0]!.caseId = 'different'; },
    v => { v.coverage = []; },
  ];
  for (const mutate of mutations) { const value = structuredClone(m); mutate(value); assert.equal(CaseManifest.safeParse(value).success, false); }
  const deterministic = fixtureAssets({ scopes: false });
  assert.equal(CaseManifest.safeParse(deterministic.bundle.manifest).success, true);
  assert.equal(validateBundle(deterministic.bundle, [deterministic.requirement], deterministic.files).freezeable, true);
  const duplicatedFile = structuredClone(d.bundle); duplicatedFile.files.push(structuredClone(duplicatedFile.files[0]!));
  assert.equal(CaseBundle.safeParse(duplicatedFile).success, false);
  const wrongFixture = structuredClone(m); wrongFixture.fixtures[0]!.lifetime = 'attempt';
  assert.equal(CaseManifest.safeParse({ ...wrongFixture, fixtures: [{ ...wrongFixture.fixtures[0], lifetime: 'run' }] }).success, false);
});

test('compilation success does not hide vacuous assertions, unknown semantics, unresolved equivalence or unsupported adapters', t => {
  const w = temporaryWorkspace(); t.after(() => w.dispose());
  const d = fixtureAssets(); w.service.importRequirement(projectId, d.requirement, d.requirementFiles);
  const mutations: { name: string; change: (b: typeof d.bundle) => void; issue: string }[] = [
    { name: 'vacuous', change: b => { b.manifest.checks[0]!.expectation.operator = 'fieldSubset'; b.manifest.checks[0]!.expectation.expected = {}; }, issue: 'VACUOUS_ASSERTION' },
    { name: 'unknown', change: b => { b.manifest.checks[0]!.semantics = 'semantics_unknown'; }, issue: 'SEMANTICS_UNKNOWN' },
    { name: 'equivalence', change: b => { b.manifest.checks[0]!.equivalence = 'unresolved'; }, issue: 'SEMANTICS_UNKNOWN' },
    { name: 'adapter', change: b => { b.manifest.checks[0]!.expectation.operator = 'unsupportedOracle'; }, issue: 'OPERATOR_UNSUPPORTED' },
    { name: 'health', change: b => { b.manifest.checks[0]!.assertionHealth = 'pending_review'; }, issue: 'ASSERTION_REVIEW_REQUIRED' },
  ];
  for (const entry of mutations) {
    const draft = fixtureAssets({ caseId: entry.name }), bundle = draft.bundle, files = draft.files; entry.change(bundle); rehashBundle(bundle, files);
    const validation = validateBundle(bundle, [d.requirement], files, ['ui_actions', 'event_capture']);
    assert.equal(bundle.manifest.migration.conversion, 'compiled'); assert.equal(validation.freezeable, false); assert.equal(validation.runnable, false);
    assert.equal(validation.acceptance, 'not_run'); assert.ok(codes(validation).includes(entry.issue), entry.name);
    w.service.importDraft(projectId, bundle, files); // Explicitly inspectable, nonexecutable immutable draft.
    assert.equal(w.service.show(projectId, bundle.caseId).validation.freezeable, false);
    rejectsWith(() => freezeOne(w, draft, entry.name), 'ASSET_NOT_FREEZEABLE');
  }
  assert.equal(w.database.db.prepare('SELECT COUNT(*) AS count FROM case_versions').get()!.count, mutations.length);
});

test('freezes full clause obligations within the explicit platform/parameter domain; preserves Android/iOS/Harmony', t => {
  const w = temporaryWorkspace(); t.after(() => w.dispose());
  for (const platform of ['android', 'ios', 'harmony'] as const) {
    const d = fixtureAssets({ caseId: `case-${platform}`, platform });
    w.service.importRequirement(projectId, d.requirement, d.requirementFiles); w.service.importDraft(projectId, d.bundle, d.files);
    const snapshot = freezeOne(w, d, `snapshot-${platform}`);
    assert.equal(snapshot.bundles[0]!.manifest.platform, platform);
    assert.deepEqual(validateSuiteCoverage(snapshot), []);
  }
  const d = fixtureAssets({ caseId: 'missing-clause' });
  d.requirement.versionId = 'r2'; d.requirement.clauses.push({ ...d.requirement.clauses[0]!, id: 'omitted-clause', text: 'An obligation not represented by the selected check' }); d.requirement.hash = versionHash(d.requirement);
  d.bundle.manifest.requirements[0] = { requirementId: d.requirement.requirementId, versionId: 'r2', hash: d.requirement.hash, clauseIds: ['event-count'] };
  d.bundle.manifest.coverage[0]!.requirementVersionId = 'r2'; rehashBundle(d.bundle, d.files);
  w.service.saveRequirementVersion(projectId, d.requirement, d.requirementFiles, 'r1'); w.service.importDraft(projectId, d.bundle, d.files);
  rejectsWith(() => freezeOne(w, d, 'missing'), 'SUITE_COVERAGE_INVALID');
  assert.equal(w.database.db.prepare("SELECT COUNT(*) AS count FROM suite_snapshots WHERE snapshot_id='missing'").get()!.count, 0);
  rejectsWith(() => w.service.freeze({ schemaVersion: 2, projectId, suiteId: 'suite', snapshotId: 'empty', kind: 'regression', executionApplicability: { platform: 'android', parameterHashes: [d.bundle.manifest.parameters.hash] }, cases: [], requirements: [] }), 'EMPTY_SUITE');
  assert.equal(SuiteSnapshot.safeParse({ schemaVersion: 2, kind: 'regression', snapshotId: 'empty', suiteId: 'suite', hash: 'e'.repeat(64), executionApplicability: { platform: 'android', parameterHashes: [d.bundle.manifest.parameters.hash] }, requirements: [], bundles: [] }).success, false);
});

test('exploration can retain explicit gaps and no checks, but cannot claim regression pass/publication', t => {
  const w = temporaryWorkspace(); t.after(() => w.dispose());
  const d = fixtureAssets({ scopes: false });
  d.bundle.manifest.kind = 'exploration'; d.bundle.manifest.checks = []; d.bundle.manifest.groups = []; d.bundle.manifest.coverage = []; d.bundle.manifest.requirements = [];
  d.bundle.manifest.migration.semantics = 'semantics_unknown'; d.bundle.manifest.migration.gaps = ['Exploratory only; no proved regression oracle']; rehashBundle(d.bundle, d.files);
  w.service.importDraft(projectId, d.bundle, d.files);
  const snapshot = w.service.freeze({ schemaVersion: 2, projectId, suiteId: 'explore', snapshotId: 'explore', kind: 'exploration', executionApplicability: { platform: 'android', parameterHashes: [d.bundle.manifest.parameters.hash] }, cases: [{ id: d.bundle.caseId, versionId: 'c1' }], requirements: [] });
  assert.equal(snapshot.kind, 'exploration'); assert.equal(w.service.show(projectId, d.bundle.caseId).validation.semantics, 'semantics_unknown');
  const result = { schemaVersion: 2, kind: 'exploration', caseId: d.bundle.caseId, caseVersionId: 'c1', attemptId: 'explore-attempt', generation: 1, executionStatus: 'completed', businessStatus: 'not_evaluated', expectedCheckIds: [], expectedCheckInstances: [], checks: [], evidenceStatus: 'complete', cleanupStatus: 'not_required', unknownOperationIds: [], publications: [], errors: [] };
  assert.equal(CaseResult.safeParse(result).success, true);
  assert.equal(CaseResult.safeParse({ ...result, businessStatus: 'passed' }).success, false);
  assert.equal(CaseResult.safeParse({ ...result, publications: [{ schemaVersion: 2, publicationId: 'p', projectId, attemptId: 'explore-attempt', traceRevisionId: 'r', traceHash: 'e'.repeat(64), committedAt: '2026-10-03T00:00:00.000Z' }] }).success, false);
  const passed = checkResult('attempt', 1);
  assert.equal(CheckResult.safeParse(passed).success, true);
  assert.equal(CheckResult.safeParse({ ...passed, matchers: [] }).success, false);
  assert.equal(CheckResult.safeParse({ ...passed, evidence: [] }).success, false);
  assert.equal(CheckResult.safeParse({ ...passed, evidence: [{ ...passed.evidence[0], integrity: 'partial' }] }).success, false);
});

test('asset transaction rollback keeps references atomic; corrupted immutable disk bytes fail closed', t => {
  const w = temporaryWorkspace(); t.after(() => w.dispose());
  const d = fixtureAssets(); w.service.importRequirement(projectId, d.requirement, d.requirementFiles);
  w.database.db.exec("CREATE TRIGGER test_case_coverage_failure BEFORE INSERT ON case_coverage BEGIN SELECT RAISE(ABORT,'injected failure'); END;");
  assert.throws(() => w.service.importDraft(projectId, d.bundle, d.files), /injected failure/);
  assert.equal(w.database.db.prepare('SELECT COUNT(*) AS count FROM case_versions').get()!.count, 0);
  assert.equal(w.database.db.prepare('SELECT COUNT(*) AS count FROM asset_files WHERE kind=\'case\'').get()!.count, 0);
  assert.equal(w.database.db.prepare('SELECT COUNT(*) AS count FROM asset_heads WHERE kind=\'case\'').get()!.count, 0);
  assert.equal(w.database.db.prepare('SELECT COUNT(*) AS count FROM artifacts').get()!.count, 1);
  // Bytes are deliberately written first. A failed SQL reference may leave harmless unreferenced blobs.
  assert.ok(readdirSync(w.assets.artifacts.directory).length > 1);
  w.database.db.exec('DROP TRIGGER test_case_coverage_failure'); w.service.importDraft(projectId, d.bundle, d.files);
  assert.throws(() => w.database.db.prepare("UPDATE case_versions SET payload='{}'").run(), /immutable/);
  assert.throws(() => w.database.db.prepare('DELETE FROM asset_sources').run(), /immutable/);
  const body = d.bundle.files.find(f => f.role === 'body')!, file = path.join(w.assets.artifacts.directory, body.artifact.hash);
  assert.equal(readFileSync(file).length, body.artifact.size);
  // Test-owned fault injection, not mutation of a production asset.
  chmodSync(file, 0o600); writeFileSync(file, 'corruption');
  rejectsWith(() => w.service.show(projectId, d.bundle.caseId), 'ARTIFACT_HASH_MISMATCH');
});

test('requirement and case share immutable source bytes with independent explicit MIME reference labels', t => {
  const w = temporaryWorkspace(); t.after(() => w.dispose()); const d = fixtureAssets();
  const source = structuredClone(d.bundle.manifest.source), bytes = d.files.get(source.file)!;
  d.requirement.source = source; d.requirement.clauses[0]!.source = structuredClone(source); d.requirement.hash = versionHash(d.requirement);
  d.bundle.manifest.requirements[0]!.hash = d.requirement.hash; d.bundle.manifest.coverage[0]!.requirementSource = structuredClone(source); rehashBundle(d.bundle, d.files);
  const file = d.bundle.files.find(f => f.path === source.file)!; file.artifact.mediaType = 'text/x-python'; d.bundle.hash = versionHash(d.bundle);
  w.service.importRequirement(projectId, d.requirement, new Map([[source.file, bytes]]));
  w.service.importDraft(projectId, d.bundle, d.files);
  const textRef = w.assets.artifacts.putVerified(bytes, 'text/plain');
  assert.equal(textRef.hash, file.artifact.hash); assert.equal(textRef.mediaType, 'text/plain');
  assert.deepEqual(w.assets.artifacts.read(textRef), Buffer.from(bytes)); assert.deepEqual(w.assets.artifacts.read(file.artifact), Buffer.from(bytes));
  assert.equal(w.database.db.prepare('SELECT COUNT(*) AS count FROM artifacts WHERE hash=?').get(source.fileHash)!.count, 1);
  w.database.close();
  const reopened = new WorkspaceDatabase(w.root);
  try {
    const repository = new AssetRepository(reopened), bundle = repository.getCase(projectId, d.bundle.caseId);
    assert.deepEqual(bundle, d.bundle); assert.equal(bundle.files.find(f => f.path === source.file)!.artifact.mediaType, 'text/x-python');
    assert.deepEqual(repository.getRequirement(projectId, d.requirement.requirementId), d.requirement);
    assert.deepEqual(Buffer.from(repository.files(projectId, 'requirement', d.requirement.requirementId, 'r1').get(source.file)!), Buffer.from(bytes));
    assert.deepEqual(Buffer.from(repository.files(projectId, 'case', d.bundle.caseId, 'c1').get(source.file)!), Buffer.from(bytes));
    assert.deepEqual(repository.artifacts.read({ ...file.artifact, mediaType: 'application/octet-stream' }), Buffer.from(bytes));
    rejectsWith(() => repository.artifacts.read({ ...file.artifact, size: file.artifact.size + 1 }), 'ARTIFACT_REFERENCE_INVALID');
  } finally { reopened.close(); }
  const altered = new Map(d.files); altered.set(source.file, Buffer.from('changed source'));
  assert.ok(w.service.validate(projectId, d.bundle, altered).issues.some(i => i.code === 'FILE_HASH_MISMATCH'));
  assert.ok(w.service.validateRequirement(d.requirement, new Map([[source.file, Buffer.from('changed source')]])).issues.some(i => i.code === 'SOURCE_HASH_MISMATCH'));
});
