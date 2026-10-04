import { mkdtempSync, rmSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { CaseManifest, CaseBundle, RequirementVersion, type CheckResult, type CheckInstance, type Platform, type AttemptFact } from '@vela/wright';
import { WorkspaceDatabase } from '../../workspace-db.js';
import { AssetRepository } from '../../assets/asset-repository.js';
import { AssetService } from '../../application/asset-service.js';
import { RunRepository } from '../../control/run-repository.js';
import { bytesHash, jsonHash, canonicalJson, versionHash } from '../../assets/bundle.js';
import type { RunStartRequest, RunOutcomeFacts } from '../../application/contracts.js';

export const at = '2026-10-03T12:00:00.000Z';
export const projectId = 'private-test';
export function fixtureAssets(options: { caseId?: string; platform?: Platform; scopes?: boolean; marker?: string } = {}) {
  const caseId = options.caseId ?? 'case-a', platform = options.platform ?? 'android';
  const parameterValues = { card: 85 }, parameterHash = jsonHash(parameterValues);
  const sourceBytes = Buffer.from(`# inert import source; never load/collect conftest\nopen(${JSON.stringify(options.marker ?? '/never-execute-this-source')}, 'w').write('unsafe')\n`);
  const requirementBytes = Buffer.from('Booking emits exactly one event for this frozen parameter and platform.\n');
  const source = { repository: 'fixture', snapshot: 'fixed-source-snapshot', file: 'source/case.py', fileHash: bytesHash(sourceBytes), symbol: caseId, startLine: 1, endLine: 2 };
  const requirementSource = { repository: 'requirements-fixture', snapshot: 'fixed-requirement-snapshot', file: 'requirements.txt', fileHash: bytesHash(requirementBytes), startLine: 1, endLine: 1 };
  const requirement = RequirementVersion.parse({
    schemaVersion: 2, kind: 'vela.requirement', requirementId: `req-${platform}`, versionId: 'r1', hash: '0'.repeat(64),
    title: 'Event obligation', source: requirementSource, originalText: requirementBytes.toString().trim(), intent: 'Preserve exact event count',
    clauses: [{ id: 'event-count', text: 'Exactly one event', source: requirementSource }], applicability: [{ platform, parameterHash }],
    semantics: 'confirmed', responsibility: 'test-maintainer', changeBasis: 'Frozen representative positive/negative examples', gaps: [],
  });
  requirement.hash = versionHash(requirement);
  const manifest = CaseManifest.parse({
    schemaVersion: 2, kind: 'regression', caseId, versionId: 'c1', title: `Case ${caseId}`, platform, appId: 'example.fixture', source,
    parameters: { values: parameterValues, hash: parameterHash },
    migration: { conversion: 'compiled', semantics: 'confirmed', assertionHealth: 'valid', converterVersion: 'fixture-converter-v2', responsibility: 'test-maintainer', basis: 'Representative count contract', gaps: [] },
    body: { file: 'case.ts', exportName: 'runCase', apiVersion: 2, manifestVersionId: 'c1' }, helperFiles: ['helper.ts'],
    fixtures: [{ id: 'scenario', versionId: 'f1', definitionHash: '0'.repeat(64), files: ['fixture.json'], mutable: true, lifetime: 'attempt', requiredCapabilities: ['event_capture'] }],
    scopes: options.scopes === false ? [] : [{ id: 'book', goal: 'Book the fixture card', cacheable: true, fixtureIds: ['scenario'] }],
    checks: [{ id: 'event-count', kind: 'event', description: 'One booking event', source,
      expectation: { versionId: 'e1', operator: 'count', operatorVersion: 'count-v1', normalizerVersion: 'identity-v1', selector: { event: 'booking' }, expected: 1, requiredEvidenceKinds: ['event_window'] },
      matcherIds: ['count'], semantics: 'confirmed', assertionHealth: 'valid', equivalence: 'preserved' }],
    groups: [{ id: 'booking-result', versionId: 'g1', checkIds: ['event-count'], scopeIds: options.scopes === false ? [] : ['book'], fixtureIds: ['scenario'] }],
    requirements: [{ requirementId: requirement.requirementId, versionId: requirement.versionId, hash: requirement.hash, clauseIds: ['event-count'] }],
    coverage: [{ schemaVersion: 2, requirementId: requirement.requirementId, requirementVersionId: requirement.versionId, clauseId: 'event-count', requirementSource,
      caseId, caseVersionId: 'c1', checkId: 'event-count', checkSource: source, platform, parameterHash, mapping: 'mapped' }], requiredCapabilities: ['ui_actions'],
  });
  const files = new Map<string, Uint8Array>([
    ['case.manifest.json', Buffer.from(canonicalJson(manifest))],
    ['case.ts', Buffer.from(`import fs from 'node:fs'; fs.writeFileSync(${JSON.stringify(options.marker ?? '/never-execute-this-body')}, 'unsafe'); throw Error('must not evaluate case body');\n`)],
    ['helper.ts', Buffer.from(`throw Error('must not evaluate helper'); export const caseId=${JSON.stringify(caseId)};\n`)],
    ['fixture.json', Buffer.from('{"card":85,"scenario":"private-test"}\n')],
    [source.file, sourceBytes],
  ]);
  const artifact = (name: string) => ({ hash: bytesHash(files.get(name)!), size: files.get(name)!.byteLength, mediaType: 'application/octet-stream' });
  const bundle = {
    schemaVersion: 2 as const, kind: 'vela.case-bundle' as const, caseId, versionId: 'c1', hash: '0'.repeat(64), manifestFile: 'case.manifest.json', manifestArtifact: artifact('case.manifest.json'), manifest,
    files: [{ path: 'case.ts', role: 'body' as const, artifact: artifact('case.ts') }, { path: 'helper.ts', role: 'helper' as const, artifact: artifact('helper.ts') }, { path: 'fixture.json', role: 'fixture' as const, artifact: artifact('fixture.json') }, { path: source.file, role: 'source' as const, artifact: artifact(source.file) }],
  };
  rehashBundle(bundle, files);
  return { requirement, requirementFiles: new Map([[requirementSource.file, requirementBytes]]), bundle: CaseBundle.parse(bundle), files };
}
export function rehashBundle(bundle: CaseBundle, files: Map<string, Uint8Array>) {
  for (const f of bundle.files) {
    const bytes = files.get(f.path)!;
    f.artifact = { hash: bytesHash(bytes), size: bytes.byteLength, mediaType: 'application/octet-stream' };
  }
  for (const f of bundle.manifest.fixtures) f.definitionHash = jsonHash(f.files.map(name => bundle.files.find(file => file.path === name)!.artifact));
  const manifest = Buffer.from(canonicalJson(bundle.manifest)); files.set(bundle.manifestFile, manifest);
  bundle.manifestArtifact = { hash: bytesHash(manifest), size: manifest.length, mediaType: 'application/octet-stream' };
  bundle.hash = versionHash(bundle);
}
export function temporaryWorkspace() {
  const root = mkdtempSync(path.join(os.tmpdir(), 'vela-test-'));
  const database = new WorkspaceDatabase(root), assets = new AssetRepository(database), service = new AssetService(assets), runs = new RunRepository(database, assets);
  return { root, database, assets, service, runs, dispose() { database.close(); rmSync(root, { recursive: true, force: true }); } };
}
export function installedSuite(w: ReturnType<typeof temporaryWorkspace>, count = 2) {
  const definitions = Array.from({ length: count }, (_, i) => fixtureAssets({ caseId: `case-${String.fromCharCode(97 + i)}` }));
  for (const d of definitions) { w.service.importRequirement(projectId, d.requirement, d.requirementFiles); w.service.importDraft(projectId, d.bundle, d.files); }
  const snapshot = w.service.freeze({ schemaVersion: 2, projectId, suiteId: 'suite', snapshotId: 'snapshot-1', kind: 'regression',
    executionApplicability: { platform: 'android', parameterHashes: [definitions[0]!.bundle.manifest.parameters.hash] },
    cases: definitions.map(d => ({ id: d.bundle.caseId, versionId: d.bundle.versionId })), requirements: [{ id: definitions[0]!.requirement.requirementId, versionId: 'r1' }] });
  const request: RunStartRequest = { schemaVersion: 2, projectId, requestId: 'start-1', snapshotId: snapshot.snapshotId, snapshotHash: snapshot.hash, mode: 'learn', device: { id: 'fake-device', platform: 'android' }, build: { appId: 'example.fixture', platform: 'android', identityHash: 'a'.repeat(64) } };
  return { definitions, snapshot, request };
}
export function factBase(attemptId: string, generation: number, factId: string) { return { schemaVersion: 2 as const, attemptId, generation, factId, at }; }
export function checkResult(attemptId: string, generation: number, scopeInstanceIds: string[] = ['scope-1'], checkInstanceId = 'check-1', occurrence = 1): CheckResult {
  const expectation = fixtureAssets().bundle.manifest.checks[0]!.expectation;
  return {
    schemaVersion: 2, attemptId, generation, checkInstanceId, occurrence, checkId: 'event-count', groupId: 'booking-result', checkKind: 'event', scopeInstanceIds,
    expectedVersionId: 'e1', expectationHash: jsonHash(expectation), requiredEvidenceKinds: ['event_window'], verdict: 'passed', evidenceStatus: 'complete',
    evidence: [{ schemaVersion: 2, evidenceId: 'event-evidence', attemptId, generation, artifact: { hash: 'b'.repeat(64), size: 1, mediaType: 'application/octet-stream' }, integrity: 'complete', capturedAt: at,
      provenance: { operationId: 'capture-' + checkInstanceId, checkInstanceId, groupInstanceId: 'group-' + occurrence, scopeInstanceIds: [...scopeInstanceIds], parameterHash: fixtureAssets().bundle.manifest.parameters.hash },
      kind: 'event_window', windowId: 'window', filterHash: 'c'.repeat(64), runIdentityHash: 'd'.repeat(64), windowComplete: true }],
    matchers: [{ id: 'count', operator: 'count', operatorVersion: 'count-v1', normalizerVersion: 'identity-v1', verdict: 'passed', actual: 1 }],
  };
}
export function checkInstance(result: CheckResult): CheckInstance {
  const { schemaVersion, attemptId, generation, checkInstanceId, checkId, groupId, occurrence, scopeInstanceIds } = result;
  return { schemaVersion, attemptId, generation, checkInstanceId, checkId, groupId, occurrence, scopeInstanceIds: [...scopeInstanceIds] };
}
export function passedFacts(): RunOutcomeFacts {
  const check = checkResult('attempt-a', 1);
  return {
    schemaVersion: 2, kind: 'regression', expectedCases: [{ caseId: 'case-a', versionId: 'c1', bundleHash: '1'.repeat(64), manifestHash: '2'.repeat(64), parameterHash: '3'.repeat(64), checkIds: ['event-count'] }], expectedCaseChecks: [{ schemaVersion: 2, caseId: 'case-a', caseVersionId: 'c1', attemptId: 'attempt-a', generation: 1, expectedCheckInstances: [checkInstance(check)] }], cases: [{ schemaVersion: 2, kind: 'regression', caseId: 'case-a', caseVersionId: 'c1', attemptId: 'attempt-a', generation: 1, executionStatus: 'completed', businessStatus: 'passed',
      expectedCheckIds: ['event-count'], expectedCheckInstances: [checkInstance(check)], checks: [check], evidenceStatus: 'complete', cleanupStatus: 'confirmed', unknownOperationIds: [], publications: [], errors: [] }],
    missingCases: [], rawReportTrust: 'complete', reportTrust: 'complete', reportReconstructed: false, runner: { status: 'exited', exitCode: 0, signal: null, runnerFailed: false },
    cancelRequested: false, cancelAcknowledged: false, cancelConfirmed: false, unknownOperationIds: [], evidenceIssues: [], cleanupStatus: 'confirmed', businessFailures: [], blockedReasons: [], internalErrors: [],
  };
}
