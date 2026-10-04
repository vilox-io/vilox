import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { DeviceClient } from '@vela/device/client';
import { DeviceSessionClient } from '@vela/device';
import { CaseExecutor, executionArtifactGraphHash, canonicalJson, bytesHash, jsonHash, versionHash, type CaseManifest, type CaseExecutionPorts, type CaseExecutionBudgets, type AttemptFact, type FactReceipt, type ScenarioFixture, type Json, type CaseExecutorOptions, type CleanupPermit, type ExecutionDiagnostic } from '@vela/wright';
import { startDeviceDaemon } from '../../../packages/device/dist/daemon.js';
import { LocalDriver } from './device-runtime-fixture.js';
import { temporaryWorkspace, fixtureAssets, rehashBundle, projectId } from './workspace-fixture.js';

export const uiCheck = (manifest: CaseManifest, id: string, state = 'visible') => ({
  id, kind: 'ui' as const, description: `Current Device ${id}`, source: manifest.source,
  expectation: { versionId: 'e1', operator: state === 'absent' ? 'absent' : 'exists', operatorVersion: 'device-condition-v1', normalizerVersion: 'identity-v1', selector: { resourceId: 'download' }, expected: state, requiredEvidenceKinds: ['ui_snapshot' as const] },
  matcherIds: ['condition'], semantics: 'confirmed' as const, assertionHealth: 'valid' as const, equivalence: 'preserved' as const,
});
export interface ExecutionFixtureOptions {
  manifest?(manifest: CaseManifest): void;
  encodeManifest?(manifest: CaseManifest): Uint8Array;
  driver?(driver: LocalDriver): void;
  budgets?: Partial<CaseExecutionBudgets>; nativeTimeoutMs?: number;
  fixtures?: ScenarioFixture[]; mode?: 'learn' | 'replay' | 'relearn';
  signal?: AbortSignal;
  /** Use a real lazy import when testing the pre-module admission boundary. */
  deferBodyModule?: boolean;
}
export async function executionFixture(t: { after(body: () => void | Promise<void>): void }, body: string, options: ExecutionFixtureOptions = {}) {
  const w = temporaryWorkspace(), definition = fixtureAssets();
  let setupComplete = false;
  t.after(() => { if (!setupComplete) w.dispose(); });
  const m = definition.bundle.manifest;
  m.fixtures = []; m.scopes = [{ id: 'A', goal: 'First author goal', cacheable: true, fixtureIds: [] }, { id: 'B', goal: 'Second author goal', cacheable: true, fixtureIds: [] }];
  m.checks = [uiCheck(m, 'a'), uiCheck(m, 'b')];
  m.groups = [{ id: 'ga', versionId: 'g1', checkIds: ['a'], scopeIds: ['A'], fixtureIds: [] }, { id: 'gb', versionId: 'g1', checkIds: ['b'], scopeIds: ['B'], fixtureIds: [] }];
  if (options.fixtures?.length) {
    m.fixtures = options.fixtures.map(f => ({ id: f.id, versionId: f.versionId, definitionHash: f.definitionHash, files: ['fixture.json'], mutable: true, lifetime: 'attempt', requiredCapabilities: [] }));
  }
  options.manifest?.(m);
  m.coverage = m.checks.map(check => ({ ...definition.bundle.manifest.coverage[0]!, checkId: check.id, checkSource: check.source }));
  definition.files.set('case.ts', Buffer.from(body)); rehashBundle(definition.bundle, definition.files);
  if (options.encodeManifest) {
    const bytes = Buffer.from(options.encodeManifest(m));
    definition.files.set(definition.bundle.manifestFile, bytes);
    definition.bundle.manifestArtifact = { ...definition.bundle.manifestArtifact, hash: bytesHash(bytes), size: bytes.length };
    definition.bundle.hash = versionHash(definition.bundle);
  }
  w.service.importRequirement(projectId, definition.requirement, definition.requirementFiles);
  w.service.importDraft(projectId, definition.bundle, definition.files);
  const snapshot = w.service.freeze({ schemaVersion: 2, projectId, suiteId: 'execution', snapshotId: 'execution-snapshot', kind: m.kind, executionApplicability: { platform: 'android', parameterHashes: [m.parameters.hash] },
    cases: [{ id: m.caseId, versionId: m.versionId }], requirements: m.requirements.map(ref => ({ id: ref.requirementId, versionId: ref.versionId })) });
  const device = { id: 'fake-' + path.basename(w.root), name: 'local fake; no device', platform: 'android' as const, kind: 'physical' as const, status: 'device' };
  const driver = new LocalDriver(device); driver.appId = m.appId; options.driver?.(driver);
  const daemon = await startDeviceDaemon(path.join(w.root, 'runtime'), { discover: async () => [device], makeDriver: () => driver, nativeTimeoutMs: options.nativeTimeoutMs ?? 1000, idleTimeoutMs: 0 });
  const client = new DeviceClient(path.join(w.root, 'runtime'));
  const session = new DeviceSessionClient(client, await client.call('open', { deviceId: device.id, appId: m.appId, owner: 'case-test' }));
  const run = w.runs.create({ schemaVersion: 2, projectId, requestId: 'execution-start', snapshotId: snapshot.snapshotId, snapshotHash: snapshot.hash, mode: options.mode ?? 'learn',
    device: { id: device.id, platform: 'android' }, build: { appId: m.appId, platform: 'android', identityHash: 'a'.repeat(64) } });
  const attempt = w.runs.activate({ schemaVersion: 2, attemptId: run.attempts[0]!.attemptId, expectedGeneration: 0, activationId: 'execution-activate', ownerId: 'worker-test' });
  const grant = { attemptId: attempt.attemptId, generation: attempt.generation, ownerId: attempt.ownerId!, mode: options.mode ?? 'learn' };
  const late: ExecutionDiagnostic[] = [], cleanupLog: string[] = [], resources = new Set(options.fixtures?.flatMap(f => [...f.resourceIds]) ?? []);
  const config: {
    append?: (fact: AttemptFact, append: () => FactReceipt) => Promise<FactReceipt>;
    lookup?: (id: string, hash: string) => Promise<FactReceipt | undefined>;
    stop?: () => Promise<void>; drain?: () => Promise<void>;
    cleanup?: CaseExecutionPorts['lifecycle']['executeCleanup'];
    permit?: (input: CleanupPermit) => CleanupPermit;
  } = {};
  const assertOwner: CaseExecutionPorts['lifecycle']['assertOwner'] = async (g, phase) => {
    const a = w.runs.getAttempt(g.attemptId);
    if (!a.active || a.generation !== g.generation || a.ownerId !== g.ownerId || ['sealed', 'terminal'].includes(a.phase) || phase === 'open' && a.phase !== 'open') throw Error('SQLite current owner/phase is fenced');
  };
  const ports: CaseExecutionPorts = {
    device: session,
    // Explicit TEST-ONLY metadata for these isolated fake-body fixtures. Product
    // effective import/helper/oracle graph qualification is deliberately not shipped.
    graphs: { resolve: bundle => ({ registrationId: 'isolated-test-body', authority: 'test-host', artifactGraphHash: executionArtifactGraphHash(bundle), effectiveGraphHash: jsonHash({ body: bundle.manifest.body, files: bundle.files }), requiredModelPaths: [] }) },
    recorder: { append: async f => config.append ? config.append(f, () => w.runs.append(f)) : w.runs.append(f), lookup: async (id, hash) => config.lookup ? config.lookup(id, hash) : w.runs.lookupFact(id, hash) },
    evidence: { putVerified: async (bytes, media) => w.assets.artifacts.putVerified(bytes, media), read: async ref => w.assets.artifacts.read(ref) },
    fixtures: (options.fixtures ?? []).map(f => ({ ...f, definitionHash: m.fixtures.find(ref => ref.id === f.id)!.definitionHash })),
    lifecycle: {
      assertOwner,
      stop: async g => { await assertOwner(g, 'settling'); if (config.stop) return config.stop(); w.runs.stop(g.attemptId, g.generation); },
      drain: async g => { await assertOwner(g, 'settling'); if (config.drain) return config.drain(); w.runs.drain(g.attemptId, g.generation); },
      requestCleanupPermit: async (g, ids, actions) => {
        await assertOwner(g, 'settling'); const permit = w.runs.issueCleanupPermit(g.attemptId, g.generation, ids, actions); return config.permit ? config.permit(permit) : permit;
      },
      executeCleanup: async (input, signal) => {
        await assertOwner(input.grant, 'settling');
        if (!w.runs.facts(input.grant.attemptId).some(e => e.fact.kind === 'cleanup.intent' && e.fact.cleanupId === input.cleanupId && e.fact.resourceId === input.resourceId && e.fact.action === input.action)) throw Error('No durable cleanup intent');
        if (config.cleanup) return config.cleanup(input, signal);
        if (signal.aborted || !resources.has(input.resourceId)) return { status: 'unknown', evidence: [] };
        cleanupLog.push(`${w.runs.getAttempt(input.grant.attemptId).phase}:${input.resourceId}:${input.action}`);
        if (input.action === 'release' || input.action === 'revoke') resources.delete(input.resourceId);
        return { status: 'confirmed', evidence: [] };
      },
      seal: async g => {
        await assertOwner(g, 'settling');
        const outstanding = w.runs.recovery(g.attemptId).map(e => e.fact.factId), closed = w.runs.seal(g.attemptId, g.generation, outstanding);
        return { attemptId: g.attemptId, generation: closed.generation, ownerId: closed.ownerId!, phase: 'sealed', sealSequence: closed.sealSequence!, unresolvedFactIds: closed.unresolvedFactIds };
      },
      reportLateViolation: async (_g, diagnostic) => { late.push(diagnostic); w.database.event(attempt.attemptId, 'execution.late-fence', diagnostic); },
    },
    capture: { usesModel: false, capture: async input => {
      const value: Json = [{ event: 'booking', card: 85 }];
      return { value, bytes: Buffer.from(canonicalJson(value)), mediaType: 'application/json', details: { kind: 'event_window', integrity: 'complete', windowId: 'window-' + input.operationId,
        filterHash: jsonHash(input.check.expectation.selector), runIdentityHash: w.runs.evidenceIdentity(input.grant.attemptId, input.grant.generation), windowComplete: true } };
    } },
  };
  const moduleFile = path.join(w.root, 'body', 'case.mjs'); mkdirSync(path.dirname(moduleFile), { recursive: true });
  const bytes = w.assets.artifacts.read(definition.bundle.files.find(f => f.path === m.body.file)!.artifact); writeFileSync(moduleFile, bytes);
  const loadExports = async () => await import(pathToFileURL(moduleFile).href) as Record<string, unknown>;
  const exports: Record<string, unknown> = options.deferBodyModule ? {} : await loadExports();
  const executorOptions: CaseExecutorOptions = { bundle: snapshot.bundles[0]!, grant, ports, evidenceIdentityHash: w.runs.evidenceIdentity(grant.attemptId, grant.generation),
    budgets: { timeoutMs: 10000, cleanupGraceMs: 1000, ipcTimeoutMs: 200, ackAttempts: 2, maxDecisions: 30, maxActions: 50, maxModelCalls: 30, ...options.budgets }, ...(options.signal ? { signal: options.signal } : {}),
    bodyModule: { load: async input => {
      if (options.deferBodyModule) Object.assign(exports, await loadExports());
      return { bytes: w.assets.artifacts.read(input.artifact), exports };
    } } };
  setupComplete = true;
  t.after(async () => { try { await session.close(); } finally { client.close(); await daemon.close(); w.dispose(); } });
  return { w, definition, m, driver, daemon, session, run, grant, ports, config, resources, cleanupLog, late, exports, options: executorOptions, execute: () => CaseExecutor.execute(executorOptions) };
}
export const bothScopes = `
  const A = await ctx.scopes.run('A', async scope => { await scope.actions.back(); });
  await ctx.checks.run('ga', { verifies: [A] }, async group => { await group.check('a', async check => { check.expect(await check.captureUI()).ui('condition'); }); });
  const B = await ctx.scopes.run('B', async scope => { await scope.actions.back(); });
  await ctx.checks.run('gb', { verifies: [B] }, async group => { await group.check('b', async check => { check.expect(await check.captureUI()).ui('condition'); }); });
`;
export const fixtureDefinition = (id = 'scenario', resourceIds: string[] = []): ScenarioFixture => ({
  id, versionId: 'f1', definitionHash: '0'.repeat(64), resourceIds, requiredCleanup: resourceIds.map(resourceId => ({ resourceId, action: 'release' })),
  prepare: async () => ({ card: 85 }), health: async () => 'healthy', teardown: async (ctx) => { for (const resourceId of resourceIds) await ctx.cleanup(resourceId, 'release'); },
});
