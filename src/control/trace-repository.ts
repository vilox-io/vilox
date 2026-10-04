import { TraceCandidateRef, PublicationRef, Identity, validateTraceRevision, verifyTraceSource, compatibleTrace, traceIdentity,
  canonicalJson, bytesHash, jsonHash, immutable, type CaseBundle, type TraceRevision, type TraceStorePort, type TraceLookupQuery, type TraceLookupResult,
  type GoalStrategyRegistry, type ExecutionGraphPort, type GoalTraceProfile, type AcknowledgedFact } from '@vela/wright';
import { WorkspaceDatabase } from '../workspace-db.js';
import { LocalArtifacts } from '../assets/artifacts.js';
import { RunRepository } from './run-repository.js';

export class TraceRepositoryError extends Error {
  constructor(readonly code: string, message: string) { super(message); this.name = 'TraceRepositoryError'; }
}
function fail(code: string, message: string): never { throw new TraceRepositoryError(code, message); }
export interface TraceSourceRegistry {
  strategies: Pick<GoalStrategyRegistry, 'metadata'>; graphs: ExecutionGraphPort;
  profile(scopeId: string): GoalTraceProfile | undefined;
}
/** Concrete immutable candidates and published-only selection. NO publisher here:
 * a product passed/eligible bit cannot create a published revision. */
export class TraceRepository implements TraceStorePort {
  readonly artifacts: LocalArtifacts; readonly runs: RunRepository;
  constructor(readonly database: WorkspaceDatabase, readonly registry?: TraceSourceRegistry) {
    this.artifacts = new LocalArtifacts(database); this.runs = new RunRepository(database);
  }
  async storeCandidate(candidateId: string, input: TraceRevision): Promise<TraceCandidateRef> {
    Identity.parse(candidateId);
    const revision = validateTraceRevision(input), bytes = Buffer.from(canonicalJson(revision));
    const original = this.database.db.prepare('SELECT * FROM trace_candidates WHERE candidate_id=?').get(candidateId);
    if (original) {
      const ref = this.reference(original);
      if (ref.artifact.hash !== bytesHash(bytes) || canonicalJson(this.candidate(candidateId).revision) !== canonicalJson(revision)) fail('CANDIDATE_ID_CONFLICT', 'Immutable candidate ID already has different bytes');
      return ref; // Exact lost-ACK retry is not new authority, even after sealing.
    }
    const verifiedBundle = this.verifyOpenSource(revision);
    // fsync and no-replace link BEFORE SQL; a failed transaction leaves an orphan,
    // never a candidate/revision referring to absent or partially written bytes.
    const artifact = this.artifacts.prepare(bytes, 'application/vnd.vela.trace+json');
    return this.database.transaction(() => {
      const duplicate = this.database.db.prepare('SELECT * FROM trace_candidates WHERE candidate_id=?').get(candidateId);
      if (duplicate) {
        const ref = this.reference(duplicate);
        if (ref.artifact.hash !== artifact.hash) fail('CANDIDATE_ID_CONFLICT', candidateId);
        return ref;
      }
      this.verifyOpenSource(revision, verifiedBundle); // Current SQL owner/facts; no filesystem reads inside the writer transaction.
      this.artifacts.index([artifact]);
      const s = revision.source, lookupKey = jsonHash(revision.identity);
      this.database.db.prepare('INSERT INTO trace_candidates VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)').run(candidateId, 2, revision.revisionId, artifact.hash, artifact.size, artifact.mediaType,
        s.attemptId, s.generation, s.scopeInstanceId, lookupKey, revision.identity.caseId, revision.identity.scopeId, new Date().toISOString());
      return TraceCandidateRef.parse({ schemaVersion: 2, candidateId, revisionId: revision.revisionId, artifact, attemptId: s.attemptId, generation: s.generation, scopeInstanceId: s.scopeInstanceId, lookupKey });
    });
  }
  candidate(candidateId: string): { ref: TraceCandidateRef; revision: TraceRevision } {
    const row = this.database.db.prepare('SELECT * FROM trace_candidates WHERE candidate_id=?').get(candidateId);
    if (!row) fail('CANDIDATE_NOT_FOUND', candidateId);
    const ref = this.reference(row);
    let revision: TraceRevision;
    try {
      const bytes = this.artifacts.read(ref.artifact);
      revision = validateTraceRevision(JSON.parse(bytes.toString('utf8')));
      if (bytes.toString('utf8') !== canonicalJson(revision)) fail('TRACE_CORRUPT', 'Candidate is not canonical immutable JSON');
    } catch (error) { fail('TRACE_CORRUPT', `Candidate bytes/hash/protocol failure: ${String(error)}`); }
    const s = revision.source;
    if (ref.revisionId !== revision.revisionId || ref.attemptId !== s.attemptId || ref.generation !== s.generation || ref.scopeInstanceId !== s.scopeInstanceId || ref.lookupKey !== jsonHash(revision.identity) || row.case_id !== revision.identity.caseId || row.scope_id !== revision.identity.scopeId) fail('TRACE_CORRUPT', 'Candidate SQL/byte identities disagree');
    return { ref, revision };
  }
  candidates(attemptId: string) {
    return this.database.db.prepare('SELECT candidate_id FROM trace_candidates WHERE attempt_id=? ORDER BY created_at,candidate_id').all(attemptId).map(row => this.candidate(String(row.candidate_id)));
  }
  async lookup(query: TraceLookupQuery): Promise<TraceLookupResult> {
    // Inner joins can conceal damaged foreign-key references. Start at revisions and
    // reject missing publication/candidate references instead of treating them as misses.
    const rows = this.database.db.prepare(`SELECT r.sequence,r.revision_id,r.candidate_id,r.publication_id,c.case_id,c.scope_id
      FROM trace_revisions r LEFT JOIN trace_candidates c ON c.candidate_id=r.candidate_id
      WHERE (c.case_id=? AND c.scope_id=?) OR c.candidate_id IS NULL ORDER BY r.sequence DESC`).all(query.identity.caseId, query.identity.scopeId);
    let incompatible = false, disabled = false;
    for (const row of rows) {
      const { ref, revision } = this.candidate(String(row.candidate_id));
      const p = this.database.db.prepare('SELECT * FROM trace_publications WHERE publication_id=?').get(String(row.publication_id));
      if (!p || p.schema_version !== 2) fail('TRACE_CORRUPT', 'Missing/unsupported publication reference');
      let publication: PublicationRef;
      try { publication = PublicationRef.parse(JSON.parse(String(p.payload))); }
      catch (error) { fail('TRACE_CORRUPT', `Invalid publication reference: ${String(error)}`); }
      const reference = publication.revisions.find(r => r.revisionId === revision.revisionId);
      const a = this.runs.getAttempt(publication.attemptId);
      const facts = readTraceFacts(this.runs, publication.attemptId), factIds = new Set(facts.map(e => e.fact.factId));
      if (p.payload_hash !== jsonHash(publication) || p.publication_id !== publication.publicationId || p.attempt_id !== publication.attemptId || Number(p.generation) !== publication.generation || p.manifest_hash !== publication.manifestHash || Number(p.seal_sequence) !== publication.sealSequence ||
        a.phase !== 'terminal' || a.sealSequence !== publication.sealSequence || a.generation !== publication.generation || row.revision_id !== revision.revisionId || publication.attemptId !== ref.attemptId || publication.generation !== ref.generation || publication.manifestHash !== revision.source.manifestHash ||
        !reference || canonicalJson(reference.artifact) !== canonicalJson(ref.artifact) || reference.caseVersionId !== revision.identity.caseVersionId || reference.scopeId !== revision.identity.scopeId || reference.helperGraphHash !== revision.identity.helperGraphHash || reference.checkGraphHash !== revision.identity.checkGraphHash || reference.fixtureGraphHash !== revision.identity.fixtureGraphHash || reference.parameterIdentityHash !== revision.identity.parameterIdentityHash || reference.sourceBuildHash !== revision.source.sourceBuildHash || reference.compatibilityHash !== revision.identity.compatibilityHash || reference.validatedByFactIds.some(id => !factIds.has(id))) fail('TRACE_CORRUPT', 'Published reference/hash/source/sealed facts disagree');
      // Reconstruct against the retained source ledger and physical evidence,
      // using the published frozen registration, not today's changed registry.
      // Historical corruption is an error, never a learning/cache miss.
      try {
        const run = this.runs.getRun(a.runId), bundle = this.runs.assets.getSnapshot(run.projectId, run.snapshotId).bundles.find(b => b.caseId === a.caseId)!;
        const begin = facts.find(e => e.fact.kind === 'scope.begin' && e.fact.scopeInstanceId === revision.source.scopeInstanceId)?.fact;
        const seal = facts.find(e => e.fact.kind === 'scope.seal' && e.fact.scopeInstanceId === revision.source.scopeInstanceId)?.fact;
        if (!begin || begin.kind !== 'scope.begin' || begin.execution !== 'agent' || begin.scopeId !== revision.identity.scopeId || begin.occurrence !== revision.source.occurrence || !seal || seal.kind !== 'scope.seal' || seal.status !== 'completed' || revision.source.ownerId !== a.ownerId) fail('TRACE_CORRUPT', 'Published source scope/owner is not complete');
        for (const e of facts) {
          const evidence = e.fact.kind === 'operation.receipt' ? e.fact.evidence : e.fact.kind === 'check.seal' ? e.fact.result.evidence : [];
          for (const ref of evidence) this.artifacts.read(ref.artifact);
        }
        verifyTraceSource(revision, { bundle, grant: { attemptId: a.attemptId, generation: a.generation, ownerId: a.ownerId!, mode: run.request.mode }, scopeId: begin.scopeId,
          scopeInstanceId: begin.scopeInstanceId, occurrence: begin.occurrence, slots: begin.slotValues, strategy: revision.strategy, graph: revision.graph,
          sourceBuildHash: run.request.build.identityHash, facts, maxWaitMs: revision.maxWaitMs });
      } catch (error) { fail('TRACE_CORRUPT', `Published source/evidence readback failure: ${String(error)}`); }
      if (this.database.db.prepare('SELECT revision_id FROM trace_disabled WHERE revision_id=?').get(revision.revisionId)) { if (ref.lookupKey === jsonHash(query.identity)) disabled = true; continue; }
      if (compatibleTrace(revision, query)) return { status: 'hit', revision };
      incompatible = true;
    }
    return disabled ? { status: 'disabled', reason: 'Compatible revision was explicitly disabled' } : incompatible ? { status: 'incompatible', reason: 'Published history exists but no compatible frozen identity/platform/capability/build policy' } : { status: 'miss', reason: 'No published revision; candidates are not selectable' };
  }
  private reference(row: Record<string, unknown>): TraceCandidateRef {
    if (row.schema_version !== 2) fail('TRACE_CORRUPT', 'Unsupported stored candidate version');
    return TraceCandidateRef.parse({ schemaVersion: 2, candidateId: row.candidate_id, revisionId: row.revision_id,
      artifact: { hash: row.artifact_hash, size: Number(row.artifact_size), mediaType: row.media_type }, attemptId: row.attempt_id, generation: Number(row.generation), scopeInstanceId: row.scope_instance_id, lookupKey: row.lookup_key });
  }
  private verifyOpenSource(revision: TraceRevision, verifiedBundle?: CaseBundle): CaseBundle {
    if (!('guardPolicy' in revision)) fail('CANDIDATE_LEGACY_POLICY', 'New candidates must declare scope-boundary/observed-step semantics; historical bytes remain read-only');
    const s = revision.source, a = this.runs.getAttempt(s.attemptId);
    if (!a.active || a.phase !== 'open' || a.generation !== s.generation || a.ownerId !== s.ownerId) fail('CANDIDATE_FENCED', 'Candidate storage needs the current owner, generation and open Attempt');
    const run = this.runs.getRun(a.runId), accepted = run.expectedCases.find(c => c.caseId === a.caseId);
    const bundle = verifiedBundle ?? immutable(this.runs.assets.getSnapshot(run.projectId, run.snapshotId).bundles.find(b => b.caseId === a.caseId)!);
    if (!accepted || bundle.hash !== accepted.bundleHash || bundle.manifestArtifact.hash !== accepted.manifestHash) fail('CANDIDATE_SOURCE_MISMATCH', 'Frozen accepted SQL bundle changed before candidate indexing');
    if (bundle.hash !== s.bundleHash || bundle.manifestArtifact.hash !== s.manifestHash || run.request.build.identityHash !== s.sourceBuildHash) fail('CANDIDATE_SOURCE_MISMATCH', 'Source is not this Attempt frozen bundle/build');
    const facts = readTraceFacts(this.runs, s.attemptId);
    const begin = facts.find(e => e.fact.kind === 'scope.begin' && e.fact.scopeInstanceId === s.scopeInstanceId)?.fact;
    if (!begin || begin.kind !== 'scope.begin' || begin.execution !== 'agent' || begin.scopeId !== revision.identity.scopeId || begin.occurrence !== s.occurrence || facts.some(e => e.fact.kind === 'scope.seal' && e.fact.scopeInstanceId === s.scopeInstanceId)) fail('CANDIDATE_SCOPE_CLOSED', 'Candidates describe only work inside the live corresponding agent.act');
    const strategy = this.registry?.strategies.metadata(revision.strategy.id), graph = this.registry?.graphs.resolve(bundle), profile = this.registry?.profile(begin.scopeId);
    if (!strategy || !graph || !profile || canonicalJson(strategy) !== canonicalJson(revision.strategy) || canonicalJson(graph) !== canonicalJson(revision.graph) || canonicalJson(traceIdentity(bundle, begin.scopeId, strategy, graph, profile)) !== canonicalJson(revision.identity)) fail('CANDIDATE_REGISTRATION', 'Candidate must bind current host strategy/graph/profile registrations');
    verifyTraceSource(revision, { bundle, grant: { attemptId: a.attemptId, generation: a.generation, ownerId: a.ownerId!, mode: run.request.mode }, scopeId: begin.scopeId,
      scopeInstanceId: begin.scopeInstanceId, occurrence: begin.occurrence, slots: begin.slotValues, strategy, graph, sourceBuildHash: run.request.build.identityHash, facts, maxWaitMs: profile.maxWaitMs });
    return bundle;
  }
}
/** Complete SQL readback, not the worker's acknowledged subset or eligible bit. */
export function readTraceFacts(runs: RunRepository, attemptId: string): AcknowledgedFact[] {
  const all: AcknowledgedFact[] = []; let after = 0;
  while (true) { const page = runs.facts(attemptId, after, 10000); all.push(...page); if (page.length < 10000) return all; after = page.at(-1)!.receipt.serverSequence; }
}
