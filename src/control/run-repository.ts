import { z } from 'zod';
import { AttemptFact, FactReceipt, Identity, UISnapshotArtifact, UICondition, sameUIConditionSelector, checkHasUncertainty, deriveCheckObligations, matchesFrozenEvidenceSource, normalizeControlledDeviceRequest, jsonHash as domainHash, type CaseManifest, type EvidenceRef, SuiteSnapshot } from '@vela/wright';
import { WorkspaceDatabase } from '../workspace-db.js';
import { AssetRepository } from '../assets/asset-repository.js';
import { canonicalJson, jsonHash, isVacuous } from '../assets/bundle.js';
import { RunStartRequest, RunRecord, AttemptRecord, AttemptActivationRequest } from '../application/contracts.js';

export class RunRepositoryError extends Error {
  constructor(readonly code: string, message: string) { super(message); this.name = 'RunRepositoryError'; }
}
function fail(code: string, message: string): never { throw new RunRepositoryError(code, message); }
const sameSet = (a: readonly string[], b: readonly string[]) => a.length === b.length && new Set(a).size === a.length && a.every(v => b.includes(v));
type Descriptor = { category: string; key: string; edge: 'begin' | 'seal' | 'intent' | 'receipt' | 'record'; binding: string | null };
export interface RecoveryEntry { fact: AttemptFact; receipt: FactReceipt; reason: 'begin_without_seal' | 'intent_without_receipt' | 'unresolved_settlement'; }

/** Durable control primitives only: no scheduler, native dispatch, cache publisher or JSON mirror. */
export class RunRepository {
  constructor(readonly database: WorkspaceDatabase, readonly assets = new AssetRepository(database)) {}

  create(input: unknown): RunRecord {
    const request = RunStartRequest.parse(input), hash = jsonHash(request);
    const original = this.request(request.projectId, request.requestId, hash);
    if (original) return this.getRun(original);
    // Read/hash actual immutable assets before entering the synchronous SQL transaction.
    const snapshot = this.assets.getSnapshot(request.projectId, request.snapshotId);
    if (!snapshot.bundles.length) fail('EMPTY_SUITE', 'Regression start requires a nonempty frozen set (64)');
    if (snapshot.hash !== request.snapshotHash) fail('SNAPSHOT_HASH_MISMATCH', 'Start must reference the frozen snapshot hash');
    if (request.build.platform !== request.device.platform || snapshot.executionApplicability.platform !== request.device.platform || snapshot.bundles.some(b => b.manifest.platform !== request.device.platform || !snapshot.executionApplicability.parameterHashes.includes(b.manifest.parameters.hash) || b.manifest.appId !== request.build.appId)) fail('RUN_IDENTITY_MISMATCH', 'Selected execution domain/build/device/case platform and App identity must agree');
    const id = this.database.transaction(() => {
      const retry = this.request(request.projectId, request.requestId, hash);
      if (retry) return retry;
      const row = this.database.db.prepare('SELECT payload_hash FROM suite_snapshots WHERE project_id=? AND snapshot_id=?').get(request.projectId, request.snapshotId);
      if (row?.payload_hash !== request.snapshotHash) fail('SNAPSHOT_HASH_MISMATCH', 'Frozen reference changed');
      const runId = this.database.key('run'), at = new Date().toISOString();
      this.database.db.prepare('INSERT INTO runs VALUES(?,?,?,?,?,?)').run(runId, request.projectId, request.snapshotId, request.snapshotHash, canonicalJson(request), at);
      this.database.db.prepare('INSERT INTO requests VALUES(?,?,?,?)').run(request.projectId, request.requestId, hash, runId);
      for (const [ordinal, bundle] of snapshot.bundles.entries()) {
        this.database.db.prepare('INSERT INTO expected_cases VALUES(?,?,?,?,?)').run(runId, ordinal, bundle.caseId, bundle.versionId, bundle.hash);
        this.database.db.prepare('INSERT INTO attempts(id,run_id,case_id,created_at,updated_at) VALUES(?,?,?,?,?)').run(this.database.key('attempt'), runId, bundle.caseId, at, at);
      }
      return runId;
    });
    return this.getRun(id);
  }

  getRun(runId: string): RunRecord {
    const row = this.database.db.prepare('SELECT * FROM runs WHERE id=?').get(runId);
    if (!row) fail('RUN_NOT_FOUND', runId);
    const snapshot = this.snapshotFromDb(String(row.project_id), String(row.snapshot_id));
    const expectedCases = snapshot.bundles.map(b => ({ caseId: b.caseId, versionId: b.versionId, bundleHash: b.hash, manifestHash: b.manifestArtifact.hash, parameterHash: b.manifest.parameters.hash, checkIds: b.manifest.checks.map(c => c.id) }));
    const rows = this.database.db.prepare('SELECT * FROM attempts WHERE run_id=? ORDER BY created_at,id').all(runId);
    const attempts = rows.map(r => this.attemptRecord(r));
    const frozen = this.database.db.prepare('SELECT * FROM expected_cases WHERE run_id=? ORDER BY ordinal').all(runId);
    if (frozen.some(r => !expectedCases.some(c => c.caseId === r.case_id && c.versionId === r.case_version_id && c.bundleHash === r.bundle_hash))) fail('EXPECTED_SET_CORRUPTED', 'Unexpected/altered accepted case');
    // Always retain the snapshot denominator, even if an accepted scheduling row is missing.
    const missingCaseIds = expectedCases.filter(c => !frozen.some(r => r.case_id === c.caseId) || !attempts.some(a => a.caseId === c.caseId)).map(c => c.caseId);
    return RunRecord.parse({ schemaVersion: 2, runId, projectId: row.project_id, snapshotId: row.snapshot_id, snapshotHash: row.snapshot_hash, request: JSON.parse(String(row.request_payload)), expectedCases, attempts, missingCaseIds, createdAt: row.created_at });
  }

  getAttempt(attemptId: string): AttemptRecord {
    const row = this.database.db.prepare('SELECT * FROM attempts WHERE id=?').get(attemptId);
    if (!row) fail('ATTEMPT_NOT_FOUND', attemptId);
    return this.attemptRecord(row);
  }

  activate(input: unknown): AttemptRecord {
    const request = AttemptActivationRequest.parse(input);
    return this.database.transaction(() => {
      const before = this.getAttempt(request.attemptId);
      if (before.activationId === request.activationId) {
        if (before.ownerId !== request.ownerId || before.generation !== request.expectedGeneration + 1) fail('ACTIVATION_ID_CONFLICT', 'Activation ID reused with different identity');
        return before;
      }
      if (before.active || before.phase !== 'open') fail('ATTEMPT_ALREADY_ACTIVATED', 'An Attempt is admitted once; reruns require a new Attempt');
      this.requireGeneration(before, request.expectedGeneration);
      const at = new Date().toISOString();
      const changed = this.database.db.prepare('UPDATE attempts SET active=1,generation=generation+1,activation_id=?,owner_id=?,updated_at=? WHERE id=? AND generation=? AND active=0 AND phase=?').run(request.activationId, request.ownerId, at, request.attemptId, request.expectedGeneration, 'open');
      if (changed.changes !== 1) fail('CAS_CONFLICT', 'Attempt activation lost the compare-and-swap');
      this.lifecycle(request.attemptId, before.generation + 1, before.phase, before.phase, { activationId: request.activationId, ownerId: request.ownerId });
      return this.getAttempt(request.attemptId);
    });
  }

  /** Hash for event-window provenance, bound to frozen inputs rather than a worker-supplied run label. */
  evidenceIdentity(attemptId: string, generation: number): string {
    const attempt = this.getAttempt(attemptId), manifest = this.manifest(attempt);
    const run = this.database.db.prepare('SELECT request_payload FROM runs WHERE id=?').get(attempt.runId)!;
    const request = RunStartRequest.parse(JSON.parse(String(run.request_payload)));
    return jsonHash({ runId: attempt.runId, attemptId, generation, caseId: attempt.caseId, caseVersionId: manifest.versionId, parameterHash: manifest.parameters.hash, device: request.device, build: request.build });
  }

  /** Explicit recovery ownership change. It fences the old writer and never reopens business admission. */
  advanceGeneration(input: unknown): AttemptRecord {
    const request = AttemptActivationRequest.parse(input);
    return this.database.transaction(() => {
      const before = this.getAttempt(request.attemptId);
      if (before.activationId === request.activationId) {
        if (before.ownerId !== request.ownerId || before.generation !== request.expectedGeneration + 1) fail('ACTIVATION_ID_CONFLICT', 'Recovery activation conflict');
        return before;
      }
      this.requireGeneration(before, request.expectedGeneration);
      if (!before.active || ['sealed', 'terminal'].includes(before.phase)) fail('ATTEMPT_CLOSED', 'Cannot transfer a closed/unactivated Attempt');
      const phase = before.phase === 'open' ? 'stopping' : before.phase;
      this.database.db.prepare('UPDATE attempts SET generation=generation+1,activation_id=?,owner_id=?,phase=?,updated_at=? WHERE id=? AND generation=?').run(request.activationId, request.ownerId, phase, new Date().toISOString(), request.attemptId, request.expectedGeneration);
      this.lifecycle(request.attemptId, before.generation + 1, before.phase, phase, { recovery: true, activationId: request.activationId, ownerId: request.ownerId });
      return this.getAttempt(request.attemptId);
    });
  }

  stop(attemptId: string, generation: number) { return this.changePhase(attemptId, generation, 'open', 'stopping'); }
  drain(attemptId: string, generation: number) { return this.changePhase(attemptId, generation, 'stopping', 'draining'); }
  terminal(attemptId: string, generation: number) { return this.changePhase(attemptId, generation, 'sealed', 'terminal'); }
  seal(attemptId: string, generation: number, unresolvedFactIds: readonly string[] = []): AttemptRecord {
    z.array(Identity).parse(unresolvedFactIds);
    return this.database.transaction(() => {
      const before = this.getAttempt(attemptId); this.requireGeneration(before, generation);
      if (before.phase !== 'draining') fail('PHASE_CONFLICT', 'Seal requires draining');
      const outstanding = this.recovery(attemptId).map(e => e.fact.factId);
      if (!sameSet(unresolvedFactIds, outstanding)) fail('UNSETTLED_FACTS', 'Seal must explicitly retain every incomplete/unknown admitted fact');
      const last = this.database.db.prepare('SELECT COALESCE(MAX(server_sequence),0) AS sequence FROM attempt_facts WHERE attempt_id=?').get(attemptId)!;
      this.database.db.prepare("UPDATE attempts SET phase='sealed',seal_sequence=?,unresolved=?,updated_at=? WHERE id=? AND generation=? AND phase='draining'").run(Number(last.sequence), canonicalJson([...unresolvedFactIds].sort()), new Date().toISOString(), attemptId, generation);
      this.lifecycle(attemptId, generation, before.phase, 'sealed', { sealSequence: Number(last.sequence), unresolvedFactIds: [...unresolvedFactIds] });
      return this.getAttempt(attemptId);
    });
  }

  issueCleanupPermit(attemptId: string, generation: number, resourceIds: readonly string[], actions: readonly ('restore' | 'revoke' | 'release' | 'observe')[], permitId = this.database.key('cleanup')) {
    Identity.parse(permitId); z.array(Identity).min(1).parse(resourceIds); z.array(z.enum(['restore', 'revoke', 'release', 'observe'])).min(1).parse(actions);
    if (new Set(resourceIds).size !== resourceIds.length || new Set(actions).size !== actions.length) fail('CLEANUP_PERMIT_INVALID', 'Duplicate permit scope');
    return this.database.transaction(() => {
      const attempt = this.getAttempt(attemptId); this.requireGeneration(attempt, generation);
      if (!['stopping', 'draining'].includes(attempt.phase)) fail('PHASE_CONFLICT', 'Cleanup permits exist only during finalization');
      const admitted = this.allFacts(attemptId).flatMap(f => f.kind === 'fixture.begin' ? f.resourceIds : []);
      if (resourceIds.some(id => !admitted.includes(id))) fail('CLEANUP_RESOURCE_UNKNOWN', 'Cleanup cannot authorize an unadmitted resource');
      const resources = canonicalJson([...resourceIds].sort()), permitted = canonicalJson([...actions].sort());
      const old = this.database.db.prepare('SELECT * FROM cleanup_permits WHERE id=?').get(permitId);
      if (old) {
        if (old.attempt_id !== attemptId || Number(old.generation) !== generation || old.resources !== resources || old.actions !== permitted) fail('CLEANUP_PERMIT_CONFLICT', permitId);
      } else this.database.db.prepare('INSERT INTO cleanup_permits VALUES(?,?,?,?,?,?)').run(permitId, attemptId, generation, resources, permitted, new Date().toISOString());
      return { schemaVersion: 2 as const, permitId, attemptId, generation, resourceIds: [...resourceIds], actions: [...actions] };
    });
  }

  append(input: unknown): FactReceipt {
    const fact = AttemptFact.parse(input), hash = jsonHash(fact);
    // Lost ACK retries do not imply permission to dispatch or append again, even after sealing/fencing.
    const prior = this.acknowledged(fact.factId, hash);
    if (prior) return prior;
    for (const evidence of this.evidence(fact)) {
      if (evidence.attemptId !== fact.attemptId || evidence.generation !== fact.generation) fail('EVIDENCE_IDENTITY_MISMATCH', 'Evidence must belong to this Attempt/generation');
      const bytes = this.assets.artifacts.read(evidence.artifact);
      if (evidence.kind === 'ui_snapshot') {
        let snapshot: UISnapshotArtifact;
        try { snapshot = UISnapshotArtifact.parse(JSON.parse(bytes.toString('utf8'))); }
        catch { fail('EVIDENCE_CONTENT_INVALID', 'UI artifact must contain typed immutable condition/capture inputs'); }
        const { kind: _kind, evidenceId: _id, integrity: _integrity, artifact: _artifact, ...inputs } = evidence;
        if (canonicalJson(snapshot) !== canonicalJson(inputs)) fail('EVIDENCE_IDENTITY_MISMATCH', 'UI reference must retain the exact artifact condition, observation, proof and capture identity');
      }
      const dependentHashes = evidence.kind === 'visual_comparison' ? [evidence.baselineHash, evidence.actualHash, evidence.configHash] : evidence.kind === 'pb_message' ? [evidence.schemaHash] : [];
      for (const hash of dependentHashes) {
        const row = this.database.db.prepare('SELECT * FROM artifacts WHERE hash=?').get(hash);
        if (!row) fail('EVIDENCE_REFERENCE_INVALID', 'Visual/PB dependent bytes must be indexed before facts');
        this.assets.artifacts.read({ hash, size: Number(row.size), mediaType: String(row.media_type) });
      }
    }
    return this.database.transaction(() => {
      const duplicate = this.acknowledged(fact.factId, hash);
      if (duplicate) return duplicate;
      const attempt = this.getAttempt(fact.attemptId); this.requireGeneration(attempt, fact.generation);
      if (!attempt.active || ['sealed', 'terminal'].includes(attempt.phase)) fail('ATTEMPT_CLOSED', 'No new writes to an unactivated/sealed Attempt');
      const descriptor = describe(fact);
      if (['begin', 'intent'].includes(descriptor.edge) && fact.kind !== 'cleanup.intent' && attempt.phase !== 'open') fail('ADMISSION_CLOSED', 'Finalization rejects new business intents/checks');
      if (fact.kind === 'cleanup.intent' && !['stopping', 'draining'].includes(attempt.phase)) fail('CLEANUP_NOT_PERMITTED', 'Cleanup is narrowly admitted only during finalization');
      if (fact.kind === 'fixture.teardown' && !['stopping', 'draining'].includes(attempt.phase)) fail('CLEANUP_NOT_PERMITTED', 'Fixture teardown is a finalization settlement');
      if (['fixture.use', 'assertion.result'].includes(fact.kind) && attempt.phase !== 'open') fail('ADMISSION_CLOSED', 'Finalization rejects new fixture use/assertions');
      if (this.database.db.prepare('SELECT fact_id FROM attempt_facts WHERE attempt_id=? AND category=? AND entity_key=? AND edge=?').get(fact.attemptId, descriptor.category, descriptor.key, descriptor.edge)) fail('FACT_IDENTITY_CONFLICT', 'An entity edge cannot be resubmitted with a new fact ID');
      if (descriptor.binding && this.database.db.prepare('SELECT fact_id FROM attempt_facts WHERE attempt_id=? AND binding_key=?').get(fact.attemptId, descriptor.binding)) fail('FACT_BINDING_CONFLICT', 'Duplicate operation/check/scope occurrence');
      const manifest = this.manifest(attempt);
      this.validateFact(fact, descriptor, manifest);
      const at = new Date().toISOString();
      const inserted = this.database.db.prepare('INSERT INTO attempt_facts(fact_id,attempt_id,generation,category,entity_key,edge,binding_key,payload_hash,payload,acknowledged_at) VALUES(?,?,?,?,?,?,?,?,?,?)')
        .run(fact.factId, fact.attemptId, fact.generation, descriptor.category, descriptor.key, descriptor.edge, descriptor.binding, hash, canonicalJson(fact), at);
      return FactReceipt.parse({ schemaVersion: 2, factId: fact.factId, attemptId: fact.attemptId, generation: fact.generation, payloadHash: hash, serverSequence: Number(inserted.lastInsertRowid), acknowledgedAt: at });
    });
  }

  /** Readback of exactly the original fact after lost ACK, never native replay. */
  lookupFact(factId: string, payloadHash: string): FactReceipt | undefined { return this.acknowledged(factId, payloadHash); }

  facts(attemptId: string, after = 0, limit = 1000): { fact: AttemptFact; receipt: FactReceipt }[] {
    if (!Number.isSafeInteger(after) || after < 0 || !Number.isInteger(limit) || limit < 1 || limit > 10000) fail('CURSOR_INVALID', 'Invalid bounded fact cursor');
    return this.database.db.prepare('SELECT * FROM attempt_facts WHERE attempt_id=? AND server_sequence>? ORDER BY server_sequence LIMIT ?').all(attemptId, after, limit).map(row => this.factRecord(row));
  }

  /** Read-only recovery projection. No phase changes, synthesized receipts or rerun of actions. */
  recovery(attemptId?: string): RecoveryEntry[] {
    const where = attemptId ? 'WHERE a.attempt_id=?' : '';
    const rows = this.database.db.prepare(`SELECT a.* FROM attempt_facts a ${where} ORDER BY a.server_sequence`).all(...(attemptId ? [attemptId] : []));
    const entries = rows.map(row => ({ ...this.factRecord(row), category: String(row.category), key: String(row.entity_key), edge: String(row.edge) }));
    const recovery: RecoveryEntry[] = [];
    for (const e of entries) {
      if (['begin', 'intent'].includes(e.edge)) {
        if (!entries.some(other => other.fact.attemptId === e.fact.attemptId && other.category === e.category && other.key === e.key && other.edge === (e.edge === 'begin' ? 'seal' : 'receipt'))) recovery.push({ fact: e.fact, receipt: e.receipt, reason: e.edge === 'begin' ? 'begin_without_seal' : 'intent_without_receipt' });
      } else if ('status' in e.fact && (e.fact.status === 'unknown' || e.fact.kind === 'cleanup.receipt' && e.fact.status !== 'confirmed') || e.fact.kind === 'check.seal' && checkHasUncertainty(e.fact.result)) recovery.push({ fact: e.fact, receipt: e.receipt, reason: 'unresolved_settlement' });
    }
    return recovery;
  }

  lifecycleEvents(attemptId: string) {
    return this.database.db.prepare('SELECT * FROM attempt_lifecycle WHERE attempt_id=? ORDER BY sequence').all(attemptId).map(r => ({ sequence: Number(r.sequence), generation: Number(r.generation), from: String(r.from_phase), to: String(r.to_phase), at: String(r.at), detail: JSON.parse(String(r.detail)) }));
  }

  private validateFact(fact: AttemptFact, descriptor: Descriptor, m: CaseManifest) {
    if (['seal', 'receipt'].includes(descriptor.edge)) {
      const begin = this.entityFact(fact.attemptId, descriptor.category, descriptor.key, descriptor.edge === 'seal' ? 'begin' : 'intent');
      if (!begin) fail('FACT_NOT_ADMITTED', 'Settlement must reference a durably admitted begin/intent');
      if (fact.kind === 'operation.receipt' && begin.kind === 'operation.intent') {
        if (begin.operationKind === 'device_action' && fact.status === 'completed' && !fact.nativeReceiptId) fail('NATIVE_RECEIPT_REQUIRED', 'Upper-layer acknowledgement is not a native completion receipt');
        if (begin.deviceRequest && fact.status !== 'unknown') {
          const r = fact.sdkReceipt as Record<string, unknown> | undefined;
          const expectedStatus = r?.status === 'completed' ? 'completed' : r?.status === 'rejected' || r?.status === 'cancelled' && !r?.dispatched ? 'rejected' : 'unknown';
          if (!r || r.id !== begin.operationId || r.id !== fact.nativeReceiptId || r.sessionId !== begin.deviceRequest.sessionId || r.method !== begin.deviceRequest.method || r.requestHash !== begin.inputHash || !r.endedAt || expectedStatus !== fact.status) fail('NATIVE_RECEIPT_MISMATCH', 'Actual SDK receipt must bind the exact admitted request and terminal status');
          if (fact.observationId && (!r.result || typeof r.result !== 'object' || (r.result as Record<string, unknown>).id !== fact.observationId && ((r.result as Record<string, unknown>).observation as Record<string, unknown> | undefined)?.id !== fact.observationId)) fail('EVIDENCE_IDENTITY_MISMATCH', 'Observation must be the one returned by this SDK operation');
        }
        for (const ref of fact.evidence) if (ref.provenance) {
          const p = ref.provenance;
          const check = this.entityFact(fact.attemptId, 'check', p.checkInstanceId, 'begin');
          const group = this.entityFact(fact.attemptId, 'group', p.groupInstanceId, 'begin');
          if (p.operationId !== fact.operationId || p.parameterHash !== m.parameters.hash || begin.checkInstanceId !== p.checkInstanceId || begin.groupInstanceId !== p.groupInstanceId || !check || check.kind !== 'check.begin' || !group || group.kind !== 'group.begin' || !sameSet(p.scopeInstanceIds, check.scopeInstanceIds) || !sameSet(p.scopeInstanceIds, group.scopeInstanceIds) || ref.kind === 'ui_snapshot' && ref.observationId !== fact.observationId) fail('EVIDENCE_PROVENANCE_MISMATCH', 'Evidence must bind this actual operation/check/group/scope occurrence');
        }
      }
      if (fact.kind === 'body.seal') {
        const expected = deriveCheckObligations(m, fact.attemptId, fact.generation, this.allFacts(fact.attemptId)).expectedCheckInstances;
        const ordered = (instances: typeof expected) => [...instances].sort((a, b) => a.checkInstanceId.localeCompare(b.checkInstanceId));
        if (canonicalJson(ordered(fact.expectedCheckInstances)) !== canonicalJson(ordered(expected))) fail('CHECK_DENOMINATOR_MISMATCH', 'Body seal cannot remove uncalled required groups/scope occurrences');
      }
      if (fact.kind === 'group.seal' && begin.kind === 'group.begin') {
        const template = m.groups.find(g => g.id === begin.groupId)!;
        const checks = this.allFacts(fact.attemptId).filter((f): f is Extract<AttemptFact, { kind: 'check.begin' }> => f.kind === 'check.begin' && f.groupId === begin.groupId && f.occurrence === begin.occurrence);
        const sealed = checks.filter(c => this.entityFact(fact.attemptId, 'check', c.checkInstanceId, 'seal'));
        if (!sameSet(fact.checkInstanceIds, sealed.map(c => c.checkInstanceId)) || fact.status === 'completed' && !sameSet(checks.map(c => c.checkId), template.checkIds)) fail('GROUP_NOT_SETTLED', 'Group must retain exactly its settled required named checks');
      }
      if (fact.kind === 'fixture.seal' && begin.kind === 'fixture.begin') {
        const stages = this.allFacts(fact.attemptId).filter(f => 'fixtureId' in f && f.fixtureId === begin.fixtureId);
        if (!stages.some(f => f.kind === 'fixture.prepare') || !stages.some(f => f.kind === 'fixture.teardown') || fact.status === 'healthy' && stages.some(f => 'status' in f && f.status !== 'healthy')) fail('FIXTURE_NOT_SETTLED', 'Healthy fixture seal requires actual version-bound prepare/health/teardown settlements');
      }
      if (fact.kind === 'check.seal') {
        if (begin.kind !== 'check.begin') fail('FACT_BINDING_CONFLICT', 'Not a check begin');
        const result = fact.result, check = m.checks.find(c => c.id === begin.checkId);
        if (!check) fail('FACT_CORRUPTED', `Admitted check.begin references an unknown frozen check: ${begin.checkId}`);
        if (result.attemptId !== fact.attemptId || result.generation !== fact.generation || begin.generation !== fact.generation || result.checkInstanceId !== begin.checkInstanceId || result.occurrence !== begin.occurrence || result.checkId !== begin.checkId || result.groupId !== begin.groupId || !sameSet(result.scopeInstanceIds, begin.scopeInstanceIds) || result.checkKind !== check.kind || result.expectedVersionId !== check.expectation.versionId || result.expectationHash !== jsonHash(check.expectation) || !sameSet(result.requiredEvidenceKinds, check.expectation.requiredEvidenceKinds)) fail('CHECK_CONTRACT_MISMATCH', 'Result does not match its frozen expectation/instance');
        if (result.matchers.some(matcher => !check.matcherIds.includes(matcher.id) || matcher.operator !== check.expectation.operator || matcher.operatorVersion !== check.expectation.operatorVersion || matcher.normalizerVersion !== check.expectation.normalizerVersion)) fail('MATCHER_CONTRACT_MISMATCH', 'Unknown or weakened executed matcher');
        for (const evidence of result.evidence) {
          if (!matchesFrozenEvidenceSource(check, evidence)) fail('EVIDENCE_IDENTITY_MISMATCH', 'Schema/baseline/config/filter must match the frozen evidence source');
          {
            const p = evidence.provenance, op = p ? this.entityFact(fact.attemptId, 'operation', p.operationId, 'intent') : undefined, receipt = p ? this.entityFact(fact.attemptId, 'operation', p.operationId, 'receipt') : undefined;
            if (!p || p.checkInstanceId !== begin.checkInstanceId || p.parameterHash !== m.parameters.hash || !sameSet(p.scopeInstanceIds, begin.scopeInstanceIds) || !op || op.kind !== 'operation.intent' || op.checkInstanceId !== begin.checkInstanceId || op.groupInstanceId !== p.groupInstanceId || !receipt || receipt.kind !== 'operation.receipt' || !receipt.evidence.some(e => canonicalJson(e) === canonicalJson(evidence))) fail('EVIDENCE_PROVENANCE_MISMATCH', 'A named check requires acknowledged current operation/window evidence, not a copied old reference');
          }
          if (evidence.kind === 'event_window' && (evidence.filterHash !== jsonHash(check.expectation.selector) || evidence.runIdentityHash !== this.evidenceIdentity(fact.attemptId, fact.generation))) fail('EVIDENCE_IDENTITY_MISMATCH', 'Event window must preserve the frozen filter and run/parameter identity');
          if (evidence.kind === 'ui_snapshot' && check.kind === 'ui') {
            const frozen = UICondition.parse({ selector: check.expectation.selector, state: check.expectation.expected });
            if (evidence.condition.state !== frozen.state || !sameUIConditionSelector(evidence.condition.selector, frozen.selector)) fail('EVIDENCE_IDENTITY_MISMATCH', 'UI condition/native proof must preserve the exact frozen selector and state');
          }
        }
        if (result.verdict === 'passed' && (!sameSet(result.matchers.map(m => m.id), check.matcherIds) || check.semantics !== 'confirmed' || check.assertionHealth !== 'valid' || check.equivalence === 'unresolved' || isVacuous(check))) fail('CHECK_NOT_QUALIFIED', 'Pass requires every frozen matcher and nonvacuous confirmed semantics');
      }
      if (fact.kind === 'scope.seal') {
        const operations = this.allFacts(fact.attemptId).filter(f => f.kind === 'operation.intent' && f.scopeInstanceId === fact.scopeInstanceId);
        if (!sameSet(fact.operationIds, operations.map(f => (f as Extract<AttemptFact, { kind: 'operation.intent' }>).operationId))) fail('SCOPE_OPERATIONS_MISMATCH', 'Scope must retain its full admitted operation set');
        if (fact.status === 'completed' && fact.operationIds.some(id => {
          const receipt = this.entityFact(fact.attemptId, 'operation', id, 'receipt');
          return !receipt || receipt.kind !== 'operation.receipt' || receipt.status !== 'completed';
        })) fail('SCOPE_NOT_SETTLED', 'Scope completion requires certain operation receipts');
      }
      return;
    }
    const bodySealed = this.entityFact(fact.attemptId, 'body', 'body', 'seal');
    if (fact.kind !== 'cleanup.intent' && fact.kind !== 'execution.error' && bodySealed) fail('BODY_CLOSED', 'No new business registration after body seal');
    if (['scope.begin', 'operation.intent', 'check.begin', 'group.begin', 'fixture.begin', 'assertion.result'].includes(fact.kind) && !this.entityFact(fact.attemptId, 'body', 'body', 'begin')) fail('BODY_NOT_ADMITTED', 'Business facts require acknowledged body.begin');
    if (fact.kind === 'scope.begin') {
      const scope = m.scopes.find(s => s.id === fact.scopeId);
      if (!scope || fact.parameterHash !== m.parameters.hash || !sameSet(fact.requiredGroupIds, m.groups.filter(g => g.scopeIds.includes(fact.scopeId)).map(g => g.id))) fail('SCOPE_CONTRACT_MISMATCH', 'Unknown scope/parameter/group obligation identity');
      this.requireFixtures(fact.attemptId, scope.fixtureIds);
    }
    if (fact.kind === 'operation.intent') {
      const run = this.database.db.prepare('SELECT r.request_payload FROM runs r JOIN attempts a ON a.run_id=r.id WHERE a.id=?').get(fact.attemptId)!;
      if (fact.operationKind === 'model_request' && RunStartRequest.parse(JSON.parse(String(run.request_payload))).mode === 'replay') fail('REPLAY_MODEL_FORBIDDEN', 'Frozen replay mode cannot admit a model request');
      if (fact.scopeInstanceId && !this.entityFact(fact.attemptId, 'scope', fact.scopeInstanceId, 'begin')) fail('SCOPE_NOT_ADMITTED', 'Unknown scope instance');
      if (fact.scopeInstanceId && this.entityFact(fact.attemptId, 'scope', fact.scopeInstanceId, 'seal')) fail('SCOPE_CLOSED', 'Cannot dispatch into sealed scope');
      if (fact.operationKind === 'device_action' && !fact.deviceRequest) fail('OPERATION_CONTRACT_MISMATCH', 'Native actions require their exact SDK request');
      if (fact.deviceRequest) {
        const r = fact.deviceRequest, parsed = normalizeControlledDeviceRequest(r.method, { sessionId: r.sessionId, requestId: fact.operationId, input: r.input });
        if (canonicalJson(parsed.input) !== canonicalJson(r.input) || fact.inputHash !== jsonHash({ method: r.method, input: r.input }) || (['batch', 'act'].includes(r.method) ? fact.operationKind !== 'device_action' : fact.operationKind !== 'read')) fail('OPERATION_CONTRACT_MISMATCH', 'Intent must preserve the exact normalized SDK request before dispatch');
      }
      if (fact.groupInstanceId && (!this.entityFact(fact.attemptId, 'group', fact.groupInstanceId, 'begin') || this.entityFact(fact.attemptId, 'group', fact.groupInstanceId, 'seal'))) fail('GROUP_NOT_ADMITTED', 'Operation requires an open owned group occurrence');
      if (fact.checkInstanceId && (!this.entityFact(fact.attemptId, 'check', fact.checkInstanceId, 'begin') || this.entityFact(fact.attemptId, 'check', fact.checkInstanceId, 'seal'))) fail('CHECK_NOT_ADMITTED', 'Operation requires an open owned named check');
      if (fact.fixtureId && (!this.entityFact(fact.attemptId, 'fixture', fact.fixtureId, 'begin') || this.entityFact(fact.attemptId, 'fixture', fact.fixtureId, 'seal'))) fail('FIXTURE_NOT_ADMITTED', 'Fixture operation requires its admitted lifecycle');
    }
    if (fact.kind === 'group.begin') {
      const template = m.groups.find(g => g.id === fact.groupId);
      const scopes = fact.scopeInstanceIds.map(id => this.entityFact(fact.attemptId, 'scope', id, 'begin'));
      if (!template || scopes.some(s => !s || s.kind !== 'scope.begin' || s.generation !== fact.generation) || !sameSet(scopes.map(s => s?.kind === 'scope.begin' ? s.scopeId : ''), template.scopeIds) || fact.scopeInstanceIds.some(id => !this.entityFact(fact.attemptId, 'scope', id, 'seal'))) fail('GROUP_SCOPE_MISMATCH', 'Group binds exactly the sealed, owned frozen scope set');
      this.requireFixtures(fact.attemptId, template.fixtureIds);
    }
    if (fact.kind === 'check.begin') {
      const group = m.groups.find(g => g.id === fact.groupId);
      if (!group || !group.checkIds.includes(fact.checkId)) fail('CHECK_CONTRACT_MISMATCH', 'Unknown group/check');
      const scopes = fact.scopeInstanceIds.map(id => this.entityFact(fact.attemptId, 'scope', id, 'begin'));
      if (new Set(fact.scopeInstanceIds).size !== fact.scopeInstanceIds.length || scopes.some(s => !s || s.kind !== 'scope.begin' || s.generation !== fact.generation) || !sameSet(scopes.map(s => s && s.kind === 'scope.begin' ? s.scopeId : ''), group.scopeIds)) fail('CHECK_SCOPE_MISMATCH', 'verifies must match the frozen scope set and owned current-generation handles exactly');
      const occurrence = this.allFacts(fact.attemptId).find(f => f.kind === 'group.begin' && f.groupId === fact.groupId && f.occurrence === fact.occurrence);
      if (!occurrence || occurrence.kind !== 'group.begin' || (!sameSet(fact.scopeInstanceIds, occurrence.scopeInstanceIds) || fact.checkInstanceId !== `check_${domainHash([occurrence.groupInstanceId, fact.checkId])}` || this.entityFact(fact.attemptId, 'group', occurrence.groupInstanceId, 'seal'))) fail('CHECK_SCOPE_MISMATCH', 'Named check must preserve its exact owned group occurrence');
      this.requireFixtures(fact.attemptId, group.fixtureIds);
    }
    if (fact.kind === 'fixture.begin') {
      const existing = this.allFacts(fact.attemptId).flatMap(f => f.kind === 'fixture.begin' ? f.resourceIds : []);
      if (!m.fixtures.some(f => f.id === fact.fixtureId) || new Set(fact.resourceIds).size !== fact.resourceIds.length || fact.resourceIds.some(id => existing.includes(id))) fail('FIXTURE_CONTRACT_MISMATCH', 'Unknown fixture/duplicate resource ownership');
    }
    if (['fixture.prepare', 'fixture.health', 'fixture.use', 'fixture.teardown'].includes(fact.kind) && 'fixtureId' in fact) {
      const begin = this.entityFact(fact.attemptId, 'fixture', fact.fixtureId!, 'begin');
      if (!begin || begin.kind !== 'fixture.begin' || begin.generation !== fact.generation || this.entityFact(fact.attemptId, 'fixture', fact.fixtureId!, 'seal')) fail('FIXTURE_NOT_ADMITTED', 'Fixture stage requires its current open lifecycle');
      const stages = this.allFacts(fact.attemptId).filter(f => 'fixtureId' in f && f.fixtureId === fact.fixtureId);
      if (fact.kind === 'fixture.prepare') {
        const frozen = m.fixtures.find(f => f.id === fact.fixtureId)!;
        if (fact.versionId !== frozen.versionId || fact.definitionHash !== frozen.definitionHash) fail('FIXTURE_CONTRACT_MISMATCH', 'Preparation implementation must match the frozen fixture version/hash');
      }
      if (fact.kind === 'fixture.use') {
        if (!stages.some(f => f.kind === 'fixture.prepare' && f.status === 'healthy') || !stages.some(f => f.kind === 'fixture.health' && f.status === 'healthy') || stages.some(f => 'status' in f && f.status !== 'healthy')) fail('FIXTURE_NOT_HEALTHY', 'Recorded fixture use requires actual healthy prepare/health');
        if (fact.scopeInstanceId && !this.entityFact(fact.attemptId, 'scope', fact.scopeInstanceId, 'begin') || fact.groupInstanceId && !this.entityFact(fact.attemptId, 'group', fact.groupInstanceId, 'begin')) fail('FIXTURE_USE_MISMATCH', 'Fixture dependency must reference an admitted owned scope/group');
      }
      if (fact.kind === 'fixture.teardown') {
        const intents = this.allFacts(fact.attemptId).filter((f): f is Extract<AttemptFact, { kind: 'cleanup.intent' }> => f.kind === 'cleanup.intent' && begin.resourceIds.includes(f.resourceId));
        if (!sameSet(fact.cleanupIds, intents.map(i => i.cleanupId)) || fact.status === 'healthy' && begin.resourceIds.some(id => !intents.some(i => i.resourceId === id && this.entityFact(fact.attemptId, 'cleanup', i.cleanupId, 'receipt')?.kind === 'cleanup.receipt' && (this.entityFact(fact.attemptId, 'cleanup', i.cleanupId, 'receipt') as Extract<AttemptFact, { kind: 'cleanup.receipt' }>).status === 'confirmed'))) fail('FIXTURE_NOT_SETTLED', 'Teardown must retain its exact cleanup set and confirmed resource settlements');
      }
    }
    if (fact.kind === 'cleanup.intent') {
      const permit = this.database.db.prepare('SELECT * FROM cleanup_permits WHERE id=?').get(fact.permitId);
      if (!permit || permit.attempt_id !== fact.attemptId || Number(permit.generation) !== fact.generation || !(JSON.parse(String(permit.resources)) as string[]).includes(fact.resourceId) || !(JSON.parse(String(permit.actions)) as string[]).includes(fact.action)) fail('CLEANUP_NOT_PERMITTED', 'Cleanup is limited to this generation, existing resource and action');
    }
  }

  private requireFixtures(attemptId: string, fixtureIds: readonly string[]) {
    for (const id of fixtureIds) {
      if (!this.entityFact(attemptId, 'fixture', id, 'begin')) fail('FIXTURE_NOT_ADMITTED', id);
      const settlement = this.entityFact(attemptId, 'fixture', id, 'seal');
      if (settlement?.kind === 'fixture.seal' && settlement.status !== 'healthy') fail('FIXTURE_NOT_HEALTHY', id);
      if (this.allFacts(attemptId).some(f => f.kind === 'fixture.prepare' && f.fixtureId === id && f.status !== 'healthy' || f.kind === 'fixture.health' && f.fixtureId === id && f.status !== 'healthy')) fail('FIXTURE_NOT_HEALTHY', id);
    }
  }
  private allFacts(attemptId: string): AttemptFact[] { return this.database.db.prepare('SELECT * FROM attempt_facts WHERE attempt_id=? ORDER BY server_sequence').all(attemptId).map(r => this.factRecord(r).fact); }
  private entityFact(attemptId: string, category: string, key: string, edge: string): AttemptFact | undefined {
    const row = this.database.db.prepare('SELECT * FROM attempt_facts WHERE attempt_id=? AND category=? AND entity_key=? AND edge=?').get(attemptId, category, key, edge);
    return row ? this.factRecord(row).fact : undefined;
  }
  private evidence(fact: AttemptFact): EvidenceRef[] { return fact.kind === 'check.seal' ? fact.result.evidence : 'evidence' in fact ? fact.evidence : []; }
  private requireGeneration(attempt: AttemptRecord, generation: number) {
    if (attempt.generation !== generation) fail('STALE_GENERATION', 'Writer generation is no longer current');
  }
  private changePhase(id: string, generation: number, from: AttemptRecord['phase'], to: AttemptRecord['phase']) {
    return this.database.transaction(() => {
      const before = this.getAttempt(id); this.requireGeneration(before, generation);
      if (before.phase !== from) fail('PHASE_CONFLICT', `${from} -> ${to} compare-and-swap rejected`);
      const changed = this.database.db.prepare('UPDATE attempts SET phase=?,updated_at=? WHERE id=? AND generation=? AND phase=?').run(to, new Date().toISOString(), id, generation, from);
      if (changed.changes !== 1) fail('CAS_CONFLICT', 'Phase compare-and-swap failed');
      this.lifecycle(id, generation, from, to, {});
      return this.getAttempt(id);
    });
  }
  private lifecycle(id: string, generation: number, from: string, to: string, detail: unknown) { this.database.db.prepare('INSERT INTO attempt_lifecycle(attempt_id,generation,from_phase,to_phase,at,detail) VALUES(?,?,?,?,?,?)').run(id, generation, from, to, new Date().toISOString(), canonicalJson(detail)); }
  private request(project: string, id: string, hash: string): string | undefined {
    const row = this.database.db.prepare('SELECT * FROM requests WHERE project_id=? AND request_id=?').get(project, id);
    if (row && row.payload_hash !== hash) fail('REQUEST_ID_CONFLICT', 'Same requestId has a different immutable start payload');
    return row ? String(row.run_id) : undefined;
  }
  private acknowledged(id: string, hash: string): FactReceipt | undefined {
    const row = this.database.db.prepare('SELECT * FROM attempt_facts WHERE fact_id=?').get(id);
    if (row && row.payload_hash !== hash) fail('FACT_ID_CONFLICT', 'Same factId has a different payload/Attempt/generation');
    return row ? this.factRecord(row).receipt : undefined;
  }
  private factRecord(row: Record<string, unknown>) {
    const fact = AttemptFact.parse(JSON.parse(String(row.payload)));
    if (jsonHash(fact) !== row.payload_hash || fact.factId !== row.fact_id || fact.attemptId !== row.attempt_id || fact.generation !== Number(row.generation)) fail('FACT_CORRUPTED', 'Fact identity/hash mismatch');
    const receipt = FactReceipt.parse({ schemaVersion: 2, factId: row.fact_id, attemptId: row.attempt_id, generation: Number(row.generation), payloadHash: row.payload_hash, serverSequence: Number(row.server_sequence), acknowledgedAt: row.acknowledged_at });
    return { fact, receipt };
  }
  private attemptRecord(row: Record<string, unknown>): AttemptRecord { return AttemptRecord.parse({ schemaVersion: 2, attemptId: row.id, runId: row.run_id, caseId: row.case_id, generation: Number(row.generation), active: row.active === 1, activationId: row.activation_id, ownerId: row.owner_id, phase: row.phase, sealSequence: row.seal_sequence === null ? null : Number(row.seal_sequence), unresolvedFactIds: JSON.parse(String(row.unresolved)), createdAt: row.created_at, updatedAt: row.updated_at }); }
  private snapshotFromDb(project: string, snapshotId: string): SuiteSnapshot {
    const row = this.database.db.prepare('SELECT * FROM suite_snapshots WHERE project_id=? AND snapshot_id=?').get(project, snapshotId);
    if (!row) fail('SNAPSHOT_NOT_FOUND', snapshotId);
    // Metadata only here; artifact verification is done outside transactions at admission/append.
    const value = SuiteSnapshot.parse(JSON.parse(String(row.payload)));
    const { hash: _hash, ...content } = value;
    if (jsonHash(content) !== row.payload_hash || value.hash !== row.payload_hash) fail('SNAPSHOT_HASH_MISMATCH', snapshotId);
    return value;
  }
  private manifest(attempt: AttemptRecord): CaseManifest {
    const run = this.database.db.prepare('SELECT project_id,snapshot_id FROM runs WHERE id=?').get(attempt.runId)!;
    const bundle = this.snapshotFromDb(String(run.project_id), String(run.snapshot_id)).bundles.find(b => b.caseId === attempt.caseId);
    if (!bundle) fail('EXPECTED_SET_CORRUPTED', 'Attempt is not in the frozen expected set');
    return bundle.manifest;
  }
}

function describe(fact: AttemptFact): Descriptor {
  // Stage, diagnostic and assertion records do not introduce another lifecycle.
  if (fact.kind === 'execution.error') return { category: fact.kind, key: fact.errorId, edge: 'record', binding: null };
  if (fact.kind === 'assertion.result') return { category: fact.kind, key: fact.assertionId, edge: 'record', binding: null };
  if (fact.kind === 'fixture.prepare' || fact.kind === 'fixture.teardown') return { category: fact.kind, key: fact.fixtureId, edge: 'record', binding: null };
  if (fact.kind === 'fixture.health') return { category: fact.kind, key: `${fact.fixtureId}:${fact.occurrence}`, edge: 'record', binding: null };
  if (fact.kind === 'fixture.use') return { category: fact.kind, key: fact.useId, edge: 'record', binding: null };
  const [category, edge] = fact.kind.split('.') as [string, Descriptor['edge']];
  const key = fact.kind === 'group.begin' || fact.kind === 'group.seal' ? fact.groupInstanceId : 'scopeInstanceId' in fact && category === 'scope' ? fact.scopeInstanceId! : 'operationId' in fact ? fact.operationId : 'checkInstanceId' in fact ? fact.checkInstanceId : 'fixtureId' in fact ? fact.fixtureId : 'cleanupId' in fact ? fact.cleanupId : 'body';
  const binding = fact.kind === 'scope.begin' ? `scope:${fact.scopeId}:${fact.occurrence}` : fact.kind === 'group.begin' ? `group:${fact.groupId}:${fact.occurrence}` : fact.kind === 'check.begin' ? `check:${fact.groupId}:${fact.checkId}:${fact.occurrence}` : fact.kind === 'cleanup.intent' ? `cleanup:${fact.permitId}:${fact.resourceId}:${fact.action}` : null;
  return { category, key, edge, binding };
}
