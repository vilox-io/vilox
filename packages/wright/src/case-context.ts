import { DeviceOperationError } from '@vela/device';
import type { z } from 'zod';
import { deviceOperations, SnapshotOptions, WaitCondition, BatchRequest, SemanticAction, type OperationReceipt, type RuntimeSnapshot } from '@vela/device/protocol';
import { CaseBudget, CaseTimeoutError, CaseCancelledError } from './budget.js';
import { CaseBundle, AttemptFact, FactReceipt, EvidenceRef, UISnapshotArtifact, UICondition, ExecutionDiagnostic, CaseResult, CaseExecutionBudgets, ModelRequestOutcome,
  type CheckInstance, type CheckGroupInstance, type FrozenCheck, type EvidenceProvenance } from './contract.js';
import { canonicalJson, bytesHash, jsonHash, versionHash, executionId, immutable } from './identity.js';
import { controlledDevice, uiProofFromSnapshot, normalizeControlledDeviceRequest, type ControlledPage, type ControlledActions, type WorkOwner, type ObservationHandle } from './controlled-page.js';
import { CheckLedger, type ChecksPort, type ScopeHandle } from './check-ledger.js';
import { supportsCheck, matchesFrozenEvidenceSource, type EvidenceValue } from './matchers.js';
import { executionArtifactGraphHash } from './trace.js';
import { ExecutionGraphRegistration } from './contract.js';
import { ExecutionFault } from './runtime-fault.js';
import { deriveCheckObligations } from './obligations.js';
import { evaluateScopeEligibility, type AcknowledgedFact, type ScopeEligibilityDecision } from './scope-eligibility.js';
import type { AttemptGrant, CaseExecutionPorts, ScopeContext, Json, ScenarioFixture, CleanupPermit, CleanupAction, AttemptCloseReceipt } from './ports.js';

type Task = { id: number; owner: WorkOwner; role: 'scope' | 'group' | 'check' | 'work'; promise: Promise<unknown> };
type Operation = { id: string; owner: WorkOwner; admitted: boolean; dispatched: boolean; settled: boolean; unknown: boolean; kind: 'read' | 'device_action' | 'model_request' };
type ScopeState = { handle: ScopeHandle; status: 'open' | 'completed' | 'rejected' | 'unknown'; returned: boolean };
type FixtureState = { definition: ScenarioFixture; value?: Json; prepared: 'healthy' | 'failed' | 'unknown'; status: 'healthy' | 'failed' | 'unknown'; healthOccurrence: number; begin: boolean; promise?: Promise<Json>; cleanupIds: string[] };
export interface CaseAuthorContext {
  readonly page: ControlledPage; readonly actions: ControlledActions; readonly checks: ChecksPort;
  readonly parameters: Readonly<Record<string, Json>>; readonly signal: AbortSignal;
  readonly scopes: { run(id: string, body: (scope: ScopeContext) => void | Promise<void>, slots?: Record<string, Json>): Promise<ScopeHandle> };
  readonly agent: { act(id: string, slots?: Record<string, Json>): Promise<ScopeHandle> };
  readonly fixtures: { use<T extends Json = Json>(id: string): Promise<T> };
  readonly assertions: { equal(actual: Json, expected: Json, source: string): Promise<boolean> };
  remaining(maximum?: number): number;
}
export type CaseBody = (context: CaseAuthorContext) => void | Promise<void>;
export interface CaseExecutionResult {
  readonly result: CaseResult; readonly scopeEligibility: readonly ScopeEligibilityDecision[];
  readonly close?: AttemptCloseReceipt; readonly facts: readonly AcknowledgedFact[];
}
export interface CaseContextOptions {
  bundle: CaseBundle; grant: AttemptGrant; budgets: CaseExecutionBudgets; ports: CaseExecutionPorts;
  evidenceIdentityHash: string; signal?: AbortSignal;
}

/** One instance per granted Attempt. Only `author` is passed to test code. All
 * persistence/lifecycle capabilities are private, supplied by the host, and never
 * replaced with a local success recorder or another execution loop. */
export class CaseContext {
  readonly bundle: CaseBundle;
  readonly grant: Readonly<AttemptGrant>;
  readonly budget: CaseBudget;
  readonly author: CaseAuthorContext;
  readonly #ports: CaseExecutionPorts;
  readonly #budgets: CaseExecutionBudgets;
  readonly #evidenceIdentityHash: string;
  readonly #facts: AcknowledgedFact[] = [];
  readonly #diagnostics: ExecutionDiagnostic[] = [];
  readonly #seenErrors = new Map<unknown, ExecutionDiagnostic>();
  readonly #tasks = new Map<number, Task>();
  readonly #pendingAcks = new Set<Promise<FactReceipt>>();
  readonly #operations = new Map<string, Operation>();
  readonly #scopes = new Map<string, ScopeState>();
  readonly #handles = new WeakMap<ScopeHandle, ScopeState>();
  readonly #observations = new WeakMap<ObservationHandle, { owner: WorkOwner; operationId: string }>();
  readonly #evidence = new WeakMap<EvidenceValue, { instance: CheckInstance; group: CheckGroupInstance; operationId: string }>();
  readonly #fixtures = new Map<string, FixtureState>();
  readonly #ledger: CheckLedger;
  #state: 'open' | 'finalizing' | 'closed' = 'open';
  #started = false; #bodyAdmitted = false; #bodyStatus: 'completed' | 'failed' | 'cancelled' | 'unknown' = 'completed';
  #sequence = 0; #taskSequence = 0; #ownerCurrent = true; #recorderFailed = false;
  #cancelRequested = false; #latestObservation?: ObservationHandle; #cleanupBudget?: CaseBudget;
  #close?: AttemptCloseReceipt;
  #admissionFault?: { error: unknown };
  readonly #counts = { decisions: 0, actions: 0, modelCalls: 0 };
  #countExhausted = false;
  #executionGraph?: ExecutionGraphRegistration;

  constructor(options: CaseContextOptions) {
    this.bundle = immutable(CaseBundle.parse(options.bundle));
    this.grant = immutable(structuredClone(options.grant));
    if (!this.grant.ownerId || !this.grant.attemptId || !Number.isSafeInteger(this.grant.generation) || this.grant.generation < 1 || !['learn', 'replay', 'relearn'].includes(this.grant.mode)) throw new ExecutionFault('contract', 'An explicit current Attempt/generation/owner/mode grant is required');
    const p = Object.freeze({ ...options.ports });
    if (!p?.device || !p.recorder?.append || !p.recorder.lookup || !p.evidence?.putVerified || !p.evidence.read || !p.lifecycle?.assertOwner || !p.lifecycle.stop || !p.lifecycle.drain || !p.lifecycle.requestCleanupPermit || !p.lifecycle.executeCleanup || !p.lifecycle.seal || !p.lifecycle.reportLateViolation || !Array.isArray(p.fixtures)) throw new ExecutionFault('unsupported', 'Execution requires supplied Device, Recorder, Evidence, fixture and real lifecycle ports');
    if (versionHash(this.bundle) !== this.bundle.hash || jsonHash(this.bundle.manifest.parameters.values) !== this.bundle.manifest.parameters.hash) throw new ExecutionFault('contract', 'Frozen bundle/parameter data do not match their identities');
    if (p.device.info.appId !== this.bundle.manifest.appId || p.device.info.device.platform !== this.bundle.manifest.platform) throw new ExecutionFault('contract', 'Granted SDK session does not match the frozen target');
    const parsedBudgets = CaseExecutionBudgets.safeParse(options.budgets);
    if (!parsedBudgets.success) throw new ExecutionFault('contract', 'Explicit case, cleanup grace, IPC, ACK, decision/action/model budgets are required');
    const b = parsedBudgets.data;
    if (!/^[a-f0-9]{64}$/.test(options.evidenceIdentityHash)) throw new ExecutionFault('contract', 'Host must supply the frozen run evidence identity');
    this.#ports = p; this.#budgets = Object.freeze({ ...b }); this.#evidenceIdentityHash = options.evidenceIdentityHash;
    this.budget = new CaseBudget(b.timeoutMs, options.signal);
    this.#cancelRequested = this.budget.signal.reason instanceof CaseCancelledError;
    this.budget.signal.addEventListener('abort', () => { if (this.budget.signal.reason instanceof CaseCancelledError) this.#cancelRequested = true; }, { once: true });
    const host = {
      manifest: this.bundle.manifest, grant: this.grant, signal: this.budget.signal, oracles: p.oracles ?? [],
      remaining: (max: number, min?: number) => { this.#guard(); return this.budget.remaining(max, min); },
      guard: (owner?: WorkOwner) => this.#guard(owner), reject: (error: ExecutionFault, owner?: WorkOwner): never => this.#reject(error, owner), acknowledge: (content: Record<string, unknown>) => this.#ack(content).then(() => {}),
      task: <T>(owner: WorkOwner, body: () => Promise<T>) => this.#task(owner, body), pending: (owner: WorkOwner) => this.#pending(owner),
      noteError: (error: unknown, owner?: WorkOwner) => this.#noteError(error, owner),
      validateHandles: (id: string, handles: readonly ScopeHandle[]) => this.#validateHandles(id, handles),
      deviceOperation: <T>(method: 'snapshot' | 'wait' | 'batch' | 'act', input: unknown, owner: WorkOwner) => this.#deviceOperation<T>(method, input, owner),
      ownObservation: (id: string, snapshot: RuntimeSnapshot, owner: WorkOwner) => this.#ownObservation(id, snapshot, owner),
      validateObservation: (handle: ObservationHandle, owner: WorkOwner) => this.#validateObservation(handle, owner),
      captureUI: (check: FrozenCheck, instance: CheckInstance, group: CheckGroupInstance, opt: { wait?: boolean; timeoutMs?: number; stableMs?: number }) => this.#captureUI(check, instance, group, opt),
      capture: (check: FrozenCheck, instance: CheckInstance, group: CheckGroupInstance, input: Json) => this.#capture(check, instance, group, input),
      validateEvidence: (value: EvidenceValue, instance: CheckInstance, group: CheckGroupInstance) => this.#validateEvidence(value, instance, group),
      useFixture: <T extends Json = Json>(id: string, owner: WorkOwner) => this.#useFixture(id, owner) as Promise<T>,
    };
    this.#ledger = new CheckLedger(host);
    const device = controlledDevice(host);
    this.author = Object.freeze({ ...device, checks: this.#ledger.checks, parameters: this.bundle.manifest.parameters.values, signal: this.budget.signal,
      scopes: Object.freeze({ run: (id: string, body: (scope: ScopeContext) => void | Promise<void>, slots: Record<string, Json> = {}) => this.#runScope(id, body, slots) }),
      agent: Object.freeze({ act: (id: string, slots: Record<string, Json> = {}) => {
        this.#guard();
        if (!p.goal || !p.goal.supportedModes.includes(this.grant.mode)) this.#reject(new ExecutionFault('unsupported', 'No granted goal/replay port for this explicit mode'));
        return this.#runScope(id, async scope => {
          const reply = await p.goal!.execute({ id, text: this.bundle.manifest.scopes.find(s => s.id === id)!.goal }, scope);
          this.#guard({ scopeInstanceId: scope.scopeInstanceId });
          if (reply.status !== 'completed') throw new ExecutionFault(reply.status === 'blocked' ? 'unsupported' : 'operation', reply.reason ?? `Goal ${reply.status}`);
        }, slots, 'agent');
      } }),
      fixtures: Object.freeze({ use: <T extends Json = Json>(id: string) => this.#useFixture(id, {}) as Promise<T> }),
      assertions: Object.freeze({ equal: (actual: Json, expected: Json, source: string) => this.#assertEqual(actual, expected, source) }),
      remaining: (max = Infinity) => { this.#guard(); return this.budget.remaining(max); },
    });
  }
  get state() { return this.#state; }
  /** Host entry, not the author's API. Never dispatches the body twice. */
  async execute(body: CaseBody): Promise<CaseExecutionResult> {
    if (this.#started) throw new ExecutionFault('contract', 'A CaseContext executes exactly one Attempt body');
    this.#started = true;
    try {
      await this.budget.run(async () => {
        await this.#preflight();
        this.#guard();
        await this.#assertOwner('open');
        await this.#ack({ kind: 'body.begin' }); this.#bodyAdmitted = true;
        this.#guard(); await body(this.author);
        if (this.#tasks.size) await this.#noteError(new ExecutionFault('pending_work', 'Body returned with registered work still pending'));
      });
    } catch (error) {
      this.#bodyStatus = error instanceof CaseCancelledError ? 'cancelled' : error instanceof CaseTimeoutError ? 'unknown' : error instanceof ExecutionFault && error.classification === 'unsupported' ? 'failed' : 'unknown';
      await this.#noteError(error);
    }
    await this.#finalize();
    return this.#summarize();
  }
  async #preflight() {
    // The artifact identity is its immutable physical bytes, not a required JSON
    // serialization. Verify both that identity and the parsed frozen data before
    // admitting any body/module, fixture or Device work, within the Case budget.
    const artifact = this.bundle.manifestArtifact;
    let bytes: Buffer;
    try { bytes = Buffer.from(await this.#ports.evidence.read(artifact)); }
    catch (error) { throw new ExecutionFault('evidence', `Frozen manifest artifact could not be read: ${String(error)}`); }
    this.#guard(); // A timed-out/cancelled read cannot resume admission later.
    if (bytes.length !== artifact.size || bytesHash(bytes) !== artifact.hash) throw new ExecutionFault('evidence', 'Frozen manifest artifact bytes differ from their hash/size');
    let manifest: unknown;
    try { manifest = JSON.parse(bytes.toString('utf8')); }
    catch { throw new ExecutionFault('contract', 'Frozen manifest artifact must contain valid JSON'); }
    if (canonicalJson(manifest) !== canonicalJson(this.bundle.manifest)) throw new ExecutionFault('contract', 'Frozen manifest artifact JSON differs from the bundle manifest');
    const registeredGraph = this.#ports.graphs?.resolve(this.bundle);
    this.#guard();
    if (registeredGraph) {
      this.#executionGraph = immutable(ExecutionGraphRegistration.parse(registeredGraph));
      if (this.#executionGraph.artifactGraphHash !== executionArtifactGraphHash(this.bundle)) throw new ExecutionFault('contract', 'Effective graph registration differs from the frozen artifacts');
    }
    if (this.grant.mode === 'replay' && (!this.#executionGraph || this.#executionGraph.requiredModelPaths.length)) throw new ExecutionFault('unsupported', 'Strict replay requires a reviewed effective graph with no required model-dependent helper/oracle/visual paths, before body module loading');
    for (const check of this.bundle.manifest.checks) {
      if (!supportsCheck(check, this.#ports.oracles ?? [])) throw new ExecutionFault('unsupported', `Unsupported frozen matcher/oracle: ${check.id}`);
      if (check.kind !== 'ui' && !this.#ports.capture) throw new ExecutionFault('unsupported', `Missing evidence capture port: ${check.id}`);
      if (this.grant.mode === 'replay') {
        if (check.kind !== 'ui' && this.#ports.capture?.usesModel !== false) throw new ExecutionFault('unsupported', `Replay requires an explicitly model-free current collector: ${check.id}`);
        if (check.oracle && this.#ports.oracles?.find(o => o.id === check.oracle!.id)?.usesModel !== false) throw new ExecutionFault('unsupported', `Replay requires an explicitly model-free current business oracle: ${check.id}`);
      }
    }
    const definitions = this.#ports.fixtures;
    if (new Set(definitions.map(d => d.id)).size !== definitions.length) throw new ExecutionFault('contract', 'Duplicate fixture definition');
    for (const ref of this.bundle.manifest.fixtures) {
      const d = definitions.find(d => d.id === ref.id);
      if (!d || d.versionId !== ref.versionId || d.definitionHash !== ref.definitionHash || !d.prepare || !d.health || !d.teardown) throw new ExecutionFault('unsupported', `Missing/version-mismatched fixture lifecycle: ${ref.id}`);
      if (new Set(d.resourceIds).size !== d.resourceIds.length || new Set(d.requiredCleanup.map(c => `${c.resourceId}:${c.action}`)).size !== d.requiredCleanup.length || d.requiredCleanup.some(c => !d.resourceIds.includes(c.resourceId) || !['restore', 'revoke', 'release', 'observe'].includes(c.action)) || d.resourceIds.some(id => !d.requiredCleanup.some(c => c.resourceId === id))) throw new ExecutionFault('contract', 'Fixture cleanup must cover exactly its admitted resources');
      this.#fixtures.set(ref.id, { definition: Object.freeze({ ...d, resourceIds: immutable([...d.resourceIds]), requiredCleanup: immutable(structuredClone(d.requiredCleanup)) }), prepared: 'unknown', status: 'unknown', healthOccurrence: 0, begin: false, cleanupIds: [] });
    }
  }
  #fenceAdmission(error: unknown) {
    // Sticky and synchronous: catching an author-visible error cannot regain
    // business/model/goal admission. Do not abort the budget or fake cancellation;
    // admitted settlements and independently permitted cleanup still own their work.
    this.#admissionFault ??= { error };
    this.#bodyStatus = 'unknown';
  }
  #guard(owner: WorkOwner = {}) {
    if (this.#admissionFault) {
      if (this.#state === 'closed') this.#reportLate(this.#admissionFault.error, owner);
      throw this.#admissionFault.error;
    }
    if (this.#state !== 'open') {
      const fault = new ExecutionFault('late_registration', 'Normal work registered after admission closed');
      this.#reject(fault, owner);
    }
    if (!this.#ownerCurrent || this.#recorderFailed) throw new ExecutionFault('recorder', 'Owner/Recorder grant is no longer usable');
    this.budget.remaining(Infinity);
    if (this.#countExhausted) throw new ExecutionFault('unsupported', 'Frozen Attempt count budget exhausted; no new calls');
    if (owner.scopeInstanceId && this.#scopes.get(owner.scopeInstanceId)?.returned) this.#reject(new ExecutionFault('late_registration', 'Scope callback registered work after returning'), owner);
  }
  #consume(kind: 'decisions' | 'actions' | 'modelCalls', amount: number, owner: WorkOwner) {
    this.#guard(owner);
    const limit = kind === 'decisions' ? this.#budgets.maxDecisions : kind === 'actions' ? this.#budgets.maxActions : this.#budgets.maxModelCalls;
    if (this.#counts[kind] + amount > limit) {
      this.#countExhausted = true;
      this.#reject(new ExecutionFault('unsupported', `Frozen Attempt ${kind} budget exhausted (${limit})`), owner);
    }
    this.#counts[kind] += amount;
  }
  #reject(error: ExecutionFault, owner: WorkOwner = {}): never { void this.#noteError(error, owner); throw error; }
  async #assertOwner(phase: 'open' | 'settling') {
    try { await this.#bounded(() => this.#ports.lifecycle.assertOwner(this.grant, phase)); }
    catch (error) { this.#ownerCurrent = false; throw new ExecutionFault('contract', `Current generation/owner not confirmed: ${String(error)}`); }
  }
  #task<T>(owner: WorkOwner, body: () => Promise<T>, role: Task['role'] = owner.checkInstanceId ? 'check' : owner.groupInstanceId ? 'group' : 'work'): Promise<T> {
    this.#guard(owner);
    const id = ++this.#taskSequence;
    const raw = Promise.resolve().then(() => { this.#guard(owner); return body(); });
    this.#tasks.set(id, { id, owner: { ...owner }, role, promise: raw });
    void raw.catch(error => this.#noteError(error, owner)).finally(() => this.#tasks.delete(id));
    // The raw task remains owned after this race expires; timeout is not undo.
    const result = this.budget.run(() => raw); void result.catch(() => {}); return result;
  }
  #pending(owner: WorkOwner): boolean {
    const tasks = [...this.#tasks.values()];
    if (owner.scopeInstanceId) return tasks.some(t => t.owner.scopeInstanceId === owner.scopeInstanceId && t.role !== 'scope');
    if (owner.checkInstanceId === '*nested*') return tasks.filter(t => t.owner.groupInstanceId === owner.groupInstanceId && t.owner.checkInstanceId).length > 1;
    if (owner.checkInstanceId === '*') return tasks.some(t => t.owner.groupInstanceId === owner.groupInstanceId && t.owner.checkInstanceId);
    return tasks.length > 0;
  }
  async #bounded<T>(body: () => Promise<T>, maximum = this.#budgets.ipcTimeoutMs): Promise<T> {
    let timer: ReturnType<typeof setTimeout> | undefined;
    try { return await Promise.race([Promise.resolve().then(body), new Promise<never>((_, reject) => { timer = setTimeout(() => reject(new ExecutionFault('recorder', 'Granted port response exceeded its bounded IPC budget')), maximum); })]); }
    finally { if (timer) clearTimeout(timer); }
  }
  #ack(content: Record<string, unknown>): Promise<FactReceipt> {
    const promise = this.#persistFact(content); this.#pendingAcks.add(promise);
    void promise.finally(() => this.#pendingAcks.delete(promise)).catch(() => {});
    return promise;
  }
  async #persistFact(content: Record<string, unknown>): Promise<FactReceipt> {
    if (this.#state === 'closed') throw new ExecutionFault('late_registration', 'No facts may be appended by a closed context');
    const fact = immutable(AttemptFact.parse({ ...content, schemaVersion: 2, attemptId: this.grant.attemptId, generation: this.grant.generation,
      factId: executionId('fact', this.grant.attemptId, this.grant.generation, ++this.#sequence), at: new Date().toISOString() }));
    const hash = jsonHash(fact);
    const validate = (input: FactReceipt) => {
      const r = FactReceipt.parse(input);
      if (r.factId !== fact.factId || r.attemptId !== fact.attemptId || r.generation !== fact.generation || r.payloadHash !== hash || this.#facts.some(e => e.receipt.serverSequence === r.serverSequence)) throw new ExecutionFault('contract', 'Invalid durable fact ACK identity/content/sequence');
      return immutable(r);
    };
    let receipt: FactReceipt | undefined, failure: unknown;
    for (let attempt = 0; attempt < this.#budgets.ackAttempts; attempt++) {
      try { receipt = await this.#bounded(() => this.#ports.recorder.append(fact)); break; }
      catch (error) {
        failure = error;
        try { receipt = await this.#bounded(() => this.#ports.recorder.lookup(fact.factId, hash)); if (receipt) break; }
        catch (lookupError) { failure = lookupError; }
      }
    }
    if (!receipt) { this.#recorderFailed = true; throw new ExecutionFault('recorder', `Fact was not durably acknowledged; dependent work stopped: ${String(failure)}`); }
    try {
      const validated = validate(receipt);
      if (this.state === 'closed') throw new ExecutionFault('late_registration', 'Late ACK cannot mutate a closed execution');
      this.#facts.push({ fact, receipt: validated }); return validated;
    } catch (error) { this.#recorderFailed = true; throw error; }
  }
  async #noteError(error: unknown, owner: WorkOwner = {}) {
    if (this.#seenErrors.has(error)) return;
    const classification = error instanceof CaseTimeoutError ? 'deadline' : error instanceof CaseCancelledError ? 'cancel' : error instanceof ExecutionFault ? error.classification : error instanceof DeviceOperationError ? 'operation' : 'unclassified';
    if (['contract', 'evidence', 'recorder', 'unclassified', 'late_registration'].includes(classification) || classification === 'operation' && (!(error instanceof DeviceOperationError) || error.receipt.status === 'unknown' || error.receipt.status === 'cancelled' && error.receipt.dispatched)) this.#fenceAdmission(error);
    const diagnostic = immutable(ExecutionDiagnostic.parse({ errorId: executionId('error', this.grant.attemptId, this.grant.generation, this.#diagnostics.length + 1), classification, message: String(error), ...owner }));
    this.#seenErrors.set(error, diagnostic); this.#diagnostics.push(diagnostic);
    if (this.#state === 'closed') { this.#reportLate(error, owner); return; }
    try { await this.#ack({ ...diagnostic, kind: 'execution.error' }); }
    catch { this.#recorderFailed = true; }
  }
  #reportLate(error: unknown, owner: WorkOwner) {
    const diagnostic = ExecutionDiagnostic.parse({ errorId: executionId('late', this.grant.attemptId, this.grant.generation, ++this.#sequence), classification: 'late_registration', message: String(error), ...owner });
    void this.#bounded(() => this.#ports.lifecycle.reportLateViolation(this.grant, diagnostic)).catch(() => {});
  }
  #validateHandles(groupId: string, handles: readonly ScopeHandle[]): string[] {
    this.#guard();
    const template = this.bundle.manifest.groups.find(g => g.id === groupId)!;
    const states = handles.map(h => this.#handles.get(h));
    if (handles.length !== template.scopeIds.length || new Set(handles).size !== handles.length || states.some(s => !s || !s.returned || s.handle.attemptId !== this.grant.attemptId || s.handle.generation !== this.grant.generation) ||
      template.scopeIds.some(id => states.filter(s => s?.handle.scopeId === id).length !== 1)) this.#reject(new ExecutionFault('contract', 'verifies requires the exact frozen group set of owned, sealed current-generation scope handles'));
    return handles.map(h => h.scopeInstanceId);
  }
  #runScope(id: string, body: (scope: ScopeContext) => void | Promise<void>, slots: Record<string, Json>, execution: 'author' | 'agent' = 'author'): Promise<ScopeHandle> {
    this.#guard();
    const template = this.bundle.manifest.scopes.find(s => s.id === id);
    if (!template) this.#reject(new ExecutionFault('contract', `Unknown frozen scope: ${id}`));
    try { canonicalJson(slots); if (!slots || Array.isArray(slots) || typeof slots !== 'object') throw Error('Slots must be a JSON object'); }
    catch (error) { this.#reject(new ExecutionFault('contract', `Invalid scope slots: ${String(error)}`)); }
    const occurrence = [...this.#scopes.values()].filter(s => s.handle.scopeId === id).length + 1;
    const handle = immutable({ schemaVersion: 2 as const, attemptId: this.grant.attemptId, generation: this.grant.generation, scopeId: id, occurrence, parameterHash: this.bundle.manifest.parameters.hash,
      scopeInstanceId: executionId('scope', this.grant.attemptId, this.grant.generation, id, occurrence) });
    const state: ScopeState = { handle, status: 'open', returned: false }; this.#scopes.set(handle.scopeInstanceId, state); this.#handles.set(handle, state);
    const owner = { scopeInstanceId: handle.scopeInstanceId };
    return this.#task(owner, async () => {
      for (const fixtureId of template.fixtureIds) await this.#useFixture(fixtureId, {});
      await this.#ack({ ...handle, kind: 'scope.begin', execution, requiredGroupIds: this.bundle.manifest.groups.filter(g => g.scopeIds.includes(id)).map(g => g.id), slotValues: structuredClone(slots) });
      for (const fixtureId of template.fixtureIds) await this.#useFixture(fixtureId, owner);
      const controlled = this.#controlled(owner);
      const scope: ScopeContext = Object.freeze({ ...controlled, ...handle, grant: this.grant, bundle: this.bundle, executionGraph: this.#executionGraph, limits: this.#budgets, availablePorts: Object.freeze(['page', 'actions', 'budget', 'cancel', ...(this.#ports.model && this.grant.mode !== 'replay' ? ['model'] : [])]), parameters: this.bundle.manifest.parameters.values, slots: immutable(structuredClone(slots)), signal: this.budget.signal,
        remaining: (max = Infinity) => { this.#guard(owner); return this.budget.remaining(max); }, useFixture: <T extends Json = Json>(fixtureId: string) => this.#useFixture(fixtureId, owner) as Promise<T>,
        requestModel: (input: Json) => this.#modelRequest(input, owner),
        takeDecision: () => this.#consume('decisions', 1, owner),
        acknowledgedOperations: () => {
          this.#guard(owner);
          const ids = new Set(this.#facts.flatMap(e => e.fact.kind === 'operation.intent' && e.fact.scopeInstanceId === handle.scopeInstanceId ? [e.fact.operationId] : []));
          return immutable(this.#facts.filter(e => (e.fact.kind === 'operation.intent' || e.fact.kind === 'operation.receipt') && ids.has(e.fact.operationId)).map(e => structuredClone(e)));
        },
      });
      try { await body(scope); state.status = 'completed'; }
      catch (error) {
        state.status = error instanceof DeviceOperationError && error.receipt.status === 'rejected' || error instanceof ExecutionFault && error.classification === 'unsupported' ? 'rejected' : 'unknown';
        if (execution === 'agent' && !(error instanceof ExecutionFault && error.classification === 'unsupported')) this.#fenceAdmission(error);
        await this.#noteError(error, owner);
        // Agent protocol/storage/partial execution errors stop the case body after
        // this scope's seal. A known blocked scope retains 02a source-order checks
        // and independent-scope eligibility; it is not an import/model fallback.
        if (execution === 'agent' && !(error instanceof ExecutionFault && error.classification === 'unsupported')) throw error;
      }
      finally {
        state.returned = true;
        if (this.#pending(owner)) { state.status = 'unknown'; await this.#noteError(new ExecutionFault('pending_work', 'Scope returned with registered work still pending'), owner); }
        const operationIds = [...this.#operations.values()].filter(o => o.owner.scopeInstanceId === handle.scopeInstanceId && o.admitted).map(o => o.id);
        const outcomes = operationIds.map(id => this.#facts.find(e => e.fact.kind === 'operation.receipt' && e.fact.operationId === id)?.fact);
        if (outcomes.some(r => !r || r.kind !== 'operation.receipt' || r.status === 'unknown')) state.status = 'unknown';
        else if (state.status === 'completed' && outcomes.some(r => r?.kind === 'operation.receipt' && r.status === 'rejected')) state.status = 'rejected';
        await this.#ack({ kind: 'scope.seal', scopeInstanceId: handle.scopeInstanceId, status: state.status, operationIds });
      }
      return handle;
    }, 'scope');
  }
  #controlled(owner: WorkOwner) {
    return controlledDevice({ remaining: (max, min) => { this.#guard(owner); return this.budget.remaining(max, min); },
      reject: (error, o) => this.#reject(error, o),
      deviceOperation: <T>(method: 'snapshot' | 'wait' | 'batch' | 'act', input: unknown, o: WorkOwner) => this.#deviceOperation<T>(method, input, o),
      ownObservation: (id, snapshot, o) => this.#ownObservation(id, snapshot, o), validateObservation: (handle, o) => this.#validateObservation(handle, o),
    }, owner);
  }
  #ownObservation(operationId: string, snapshot: RuntimeSnapshot, owner: WorkOwner): ObservationHandle {
    this.#guard(owner);
    const handle = immutable({ operationId, snapshot: structuredClone(snapshot) }); this.#observations.set(handle, { owner, operationId }); this.#latestObservation = handle; return handle;
  }
  #validateObservation(handle: ObservationHandle, owner: WorkOwner): RuntimeSnapshot {
    this.#guard(owner);
    const binding = this.#observations.get(handle);
    if (!binding || handle !== this.#latestObservation || binding.owner.scopeInstanceId !== owner.scopeInstanceId || binding.owner.fixtureId !== owner.fixtureId) this.#reject(new ExecutionFault('evidence', 'Foreign/copied/stale observation cannot authorize an action'), owner);
    return handle.snapshot as RuntimeSnapshot;
  }
  #newOperation(kind: Operation['kind'], owner: WorkOwner): Operation {
    this.#guard(owner);
    const operation: Operation = { id: executionId('op', this.grant.attemptId, this.grant.generation, this.#operations.size + 1), owner: { ...owner }, kind, admitted: false, dispatched: false, settled: false, unknown: false };
    this.#operations.set(operation.id, operation); return operation;
  }
  #deviceOperation<T>(method: 'snapshot' | 'wait' | 'batch' | 'act', rawInput: unknown, owner: WorkOwner, convert?: (snapshot: RuntimeSnapshot, operationId: string) => Promise<EvidenceRef[]>): Promise<{ receipt: OperationReceipt; value: T; operationId: string }> {
    const op = this.#newOperation(method === 'batch' || method === 'act' ? 'device_action' : 'read', owner);
    const params = normalizeControlledDeviceRequest(method, { sessionId: this.#ports.device.info.id, requestId: op.id, input: rawInput }), input = params.input;
    if (method === 'act') this.#consume('actions', 1, owner);
    if (method === 'batch') this.#consume('actions', BatchRequest.parse(input).steps.filter(s => s.kind !== 'observe' && s.kind !== 'wait').length, owner);
    return this.#task(owner, async () => {
      await this.#ack({ kind: 'operation.intent', operationId: op.id, operationKind: op.kind, inputHash: jsonHash({ method, input }), ...owner, deviceRequest: { sessionId: params.sessionId, method, input } }); op.admitted = true;
      await this.#assertOwner('open'); this.#guard(owner); op.dispatched = true; this.#latestObservation = undefined;
      let sdk: { receipt: OperationReceipt; value: unknown };
      try {
        if (method === 'snapshot') sdk = await this.#ports.device.snapshotWithReceipt(SnapshotOptions.parse(input), op.id);
        else if (method === 'wait') sdk = await this.#ports.device.waitWithReceipt(WaitCondition.parse(input), op.id);
        else if (method === 'batch') sdk = await this.#ports.device.batch(BatchRequest.parse(input), op.id);
        else {
          const action = deviceOperations.act.schema.parse(params).input as { snapshotId: string; action: z.infer<typeof SemanticAction>; observeAfter: boolean };
          sdk = await this.#ports.device.act(action.snapshotId, action.action, { requestId: op.id, observeAfter: action.observeAfter });
        }
      } catch (error) {
        if (error instanceof DeviceOperationError) {
          this.#validateSDK(op, method, input, error.receipt);
          if (error.receipt.status === 'unknown' || error.receipt.status === 'cancelled' && error.receipt.dispatched) this.#fenceAdmission(error);
          await this.#settleSDK(op, method, input, error.receipt, []);
          throw error;
        }
        op.unknown = true;
        const fault = error instanceof ExecutionFault ? error : new ExecutionFault('operation', `SDK outcome unknown; never replay: ${String(error)}`);
        this.#fenceAdmission(fault);
        if (!op.settled && this.#state !== 'closed') await this.#ack({ kind: 'operation.receipt', operationId: op.id, status: 'unknown', evidence: [] }).then(() => { op.settled = true; });
        throw fault;
      }
      const snapshot = method === 'snapshot' || method === 'wait' ? sdk.value as RuntimeSnapshot : (sdk.value as { observation?: RuntimeSnapshot }).observation;
      await this.#assertOwner('settling');
      this.#validateSDK(op, method, input, sdk.receipt);
      if (op.settled || this.#state === 'closed') { this.#reportLate('Late native receipt retained by Device, not applied to sealed Case', owner); throw new ExecutionFault('late_registration', 'Late native receipt'); }
      const evidence = convert && snapshot ? await convert(snapshot, op.id) : [];
      await this.#settleSDK(op, method, input, sdk.receipt, evidence, snapshot?.id);
      return { receipt: sdk.receipt, value: sdk.value as T, operationId: op.id };
    }, 'work');
  }
  #validateSDK(op: Operation, method: string, input: unknown, receipt: OperationReceipt) {
    if (receipt.id !== op.id || receipt.sessionId !== this.#ports.device.info.id || receipt.method !== method || receipt.requestHash !== jsonHash({ method, input }) || !['completed', 'rejected', 'unknown', 'cancelled'].includes(receipt.status) || !receipt.endedAt) throw new ExecutionFault('contract', 'SDK receipt does not bind the exact admitted request and terminal result');
  }
  async #settleSDK(op: Operation, method: string, input: unknown, receipt: OperationReceipt, evidence: EvidenceRef[], observationId?: string) {
    this.#validateSDK(op, method, input, receipt);
    if (op.settled || this.#state === 'closed') { this.#reportLate('Late SDK settlement cannot replace a durable terminal outcome', op.owner); return; }
    await this.#assertOwner('settling');
    const status = receipt.status === 'completed' ? 'completed' : receipt.status === 'unknown' || receipt.status === 'cancelled' && receipt.dispatched ? 'unknown' : 'rejected';
    op.unknown = status === 'unknown';
    await this.#ack({ kind: 'operation.receipt', operationId: op.id, status, nativeReceiptId: receipt.id, sdkReceipt: JSON.parse(JSON.stringify(receipt)), ...(observationId ? { observationId } : {}), evidence }); op.settled = true;
    if (op.unknown && !this.#admissionFault) this.#fenceAdmission(new ExecutionFault('operation', 'Unknown SDK work stops dependent admission; no replay'));
  }
  #provenance(operationId: string, instance: CheckInstance, group: CheckGroupInstance): EvidenceProvenance {
    return { operationId, checkInstanceId: instance.checkInstanceId, groupInstanceId: group.groupInstanceId, scopeInstanceIds: [...instance.scopeInstanceIds], parameterHash: this.bundle.manifest.parameters.hash };
  }
  async #put(bytes: Uint8Array, mediaType: string) {
    const copy = Buffer.from(bytes), artifact = await this.#ports.evidence.putVerified(copy, mediaType), read = await this.#ports.evidence.read(artifact);
    if (artifact.hash !== bytesHash(copy) || artifact.size !== copy.length || artifact.mediaType !== mediaType || !Buffer.from(read).equals(copy)) throw new ExecutionFault('evidence', 'Immutable artifact bytes/ref mismatch');
    return artifact;
  }
  #captureUI(check: FrozenCheck, instance: CheckInstance, group: CheckGroupInstance, options: { wait?: boolean; timeoutMs?: number; stableMs?: number }): Promise<EvidenceValue> {
    const owner = { groupInstanceId: group.groupInstanceId, checkInstanceId: instance.checkInstanceId };
    if (check.kind !== 'ui') this.#reject(new ExecutionFault('contract', 'UI capture requires a frozen UI check'), owner);
    return this.#task(owner, async () => {
      const condition = UICondition.parse({ selector: check.expectation.selector, state: check.expectation.expected });
      let ref: EvidenceRef | undefined;
      const convert = async (snapshot: RuntimeSnapshot, id: string) => {
        const capturedAt = snapshot.at, provenance = this.#provenance(id, instance, group);
        const proof = uiProofFromSnapshot(condition, snapshot);
        const artifactInputs = UISnapshotArtifact.parse({ ...proof, schemaVersion: 2, attemptId: this.grant.attemptId, generation: this.grant.generation, observationId: snapshot.id, capturedAt, provenance });
        const artifact = await this.#put(Buffer.from(canonicalJson(artifactInputs)), 'application/json');
        ref = EvidenceRef.parse({ ...artifactInputs, kind: 'ui_snapshot', evidenceId: executionId('evidence', id, instance.checkInstanceId), artifact, integrity: 'complete' });
        return [ref];
      };
      let result: { operationId: string; value: RuntimeSnapshot };
      if (options.wait) {
        try { result = await this.#deviceOperation<RuntimeSnapshot>('wait', { ...condition, timeoutMs: this.budget.remaining(options.timeoutMs ?? 10000, 100), stableMs: options.stableMs ?? 0 }, owner, convert); }
        catch (error) {
          if (!(error instanceof DeviceOperationError) || error.receipt.status !== 'rejected' || error.receipt.errorCode !== 'WAIT_TIMEOUT') throw error;
          // An explicit fresh read, not a reissued action or history-last guess.
          result = await this.#deviceOperation<RuntimeSnapshot>('snapshot', { compact: false, maxElements: 3000 }, owner, convert);
        }
      } else result = await this.#deviceOperation<RuntimeSnapshot>('snapshot', { compact: false, maxElements: 3000 }, owner, convert);
      if (!ref) throw new ExecutionFault('evidence', 'SDK capture did not produce immutable evidence');
      return this.#ownEvidence({ value: condition.state, evidence: [ref] }, instance, group, result.operationId);
    }, 'work');
  }
  #capture(check: FrozenCheck, instance: CheckInstance, group: CheckGroupInstance, input: Json): Promise<EvidenceValue> {
    const owner = { groupInstanceId: group.groupInstanceId, checkInstanceId: instance.checkInstanceId };
    if (!this.#ports.capture || check.kind === 'ui') this.#reject(new ExecutionFault('unsupported', 'A granted typed evidence capture port is required'), owner);
    const op = this.#newOperation('read', owner);
    return this.#task(owner, async () => {
      await this.#ack({ kind: 'operation.intent', operationId: op.id, operationKind: 'read', ...owner, inputHash: jsonHash({ checkId: check.id, selector: check.expectation.selector, input }) }); op.admitted = true;
      await this.#assertOwner('open'); this.#guard(owner); op.dispatched = true;
      const reply = await this.#ports.capture!.capture({ grant: this.grant, operationId: op.id, groupInstanceId: group.groupInstanceId, checkInstanceId: instance.checkInstanceId, scopeInstanceIds: [...instance.scopeInstanceIds], check, input, timeoutMs: this.budget.remaining(Infinity) }, this.budget.signal);
      await this.#assertOwner('settling');
      if (this.#state === 'closed') throw new ExecutionFault('late_registration', 'Late evidence capture');
      const artifact = await this.#put(reply.bytes, reply.mediaType);
      const ref = EvidenceRef.parse({ ...reply.details, schemaVersion: 2, evidenceId: executionId('evidence', op.id, instance.checkInstanceId), attemptId: this.grant.attemptId, generation: this.grant.generation, capturedAt: new Date().toISOString(), artifact, provenance: this.#provenance(op.id, instance, group) });
      if (!check.expectation.requiredEvidenceKinds.includes(ref.kind) || !matchesFrozenEvidenceSource(check, ref) || ref.kind === 'event_window' && (ref.filterHash !== jsonHash(check.expectation.selector) || ref.runIdentityHash !== this.#evidenceIdentityHash)) throw new ExecutionFault('evidence', 'Capture has the wrong frozen source/filter/run identity');
      if (canonicalJson(JSON.parse(Buffer.from(reply.bytes).toString('utf8'))) !== canonicalJson(reply.value)) throw new ExecutionFault('evidence', 'Selected equality/count value differs from immutable capture bytes');
      await this.#ack({ kind: 'operation.receipt', operationId: op.id, status: 'completed', evidence: [ref] }); op.settled = true;
      return this.#ownEvidence({ value: reply.value, evidence: [ref] }, instance, group, op.id);
    }, 'work');
  }
  #ownEvidence(value: EvidenceValue, instance: CheckInstance, group: CheckGroupInstance, operationId: string): EvidenceValue {
    const token = immutable(structuredClone(value)); this.#evidence.set(token, { instance, group, operationId }); return token;
  }
  #validateEvidence(value: EvidenceValue, instance: CheckInstance, group: CheckGroupInstance) {
    const binding = this.#evidence.get(value);
    if (!binding || binding.instance.checkInstanceId !== instance.checkInstanceId || binding.group.groupInstanceId !== group.groupInstanceId || binding.instance.generation !== this.grant.generation ||
      !this.#facts.some(e => e.fact.kind === 'operation.receipt' && e.fact.operationId === binding.operationId && e.fact.evidence.length && e.fact.evidence.every(ref => value.evidence.some(v => canonicalJson(v) === canonicalJson(ref))))) this.#reject(new ExecutionFault('evidence', 'Foreign/copied/stale operation or scope/window evidence cannot validate this check occurrence'));
    const source = this.#facts.find(e => e.fact.kind === 'operation.intent' && e.fact.operationId === binding.operationId)!;
    if (this.#facts.some(e => e.receipt.serverSequence > source.receipt.serverSequence && e.fact.kind === 'operation.intent' && e.fact.operationKind === 'device_action' && (!e.fact.scopeInstanceId || instance.scopeInstanceIds.includes(e.fact.scopeInstanceId)))) this.#reject(new ExecutionFault('evidence', 'Evidence predates the current scope action window'));
  }
  #modelRequest(input: Json, owner: WorkOwner): Promise<Json> {
    this.#guard(owner);
    if (!owner.scopeInstanceId || !this.#ports.model || this.grant.mode === 'replay') this.#reject(new ExecutionFault('unsupported', 'Model work requires a scoped granted port and a supported non-replay mode'), owner);
    this.#consume('modelCalls', 1, owner);
    const ordinal = this.#counts.modelCalls;
    const op = this.#newOperation('model_request', owner);
    return this.#task(owner, async () => {
      await this.#ack({ kind: 'operation.intent', operationId: op.id, operationKind: 'model_request', inputHash: jsonHash(input), ...owner }); op.admitted = true;
      await this.#assertOwner('open'); this.#guard(owner); op.dispatched = true;
      const outcome = () => {
        const value = this.#ports.model!.outcome?.(op.id);
        if (value === undefined) return undefined;
        const parsed = ModelRequestOutcome.parse(value);
        if (parsed.requestId !== op.id) throw new ExecutionFault('contract', 'Model outcome belongs to another request');
        return parsed;
      };
      try {
        const reply = await this.#ports.model!.request({ grant: this.grant, scopeInstanceId: owner.scopeInstanceId!, requestId: op.id, input, timeoutMs: this.budget.remaining(Infinity), limits: this.#budgets, modelCallOrdinal: ordinal }, this.budget.signal);
        // A fatal fence retains admitted settlements without reopening admission.
        if (op.settled || this.#state === 'closed') { this.#reportLate('Late model reply cannot replace a durable terminal outcome', owner); throw new ExecutionFault('late_registration', 'Late model reply'); }
        this.budget.remaining(Infinity); canonicalJson(reply);
        const receipt = outcome();
        if (receipt && receipt.status !== 'completed') throw new ExecutionFault('contract', 'Model value has no completed application outcome');
        await this.#assertOwner('settling');
        await this.#ack({ kind: 'operation.receipt', operationId: op.id, status: 'completed', modelUsage: receipt?.usage ?? { status: 'unknown' }, evidence: [] }); op.settled = true;
        this.#guard(owner); return reply;
      } catch (error) {
        if (!op.settled && this.#state !== 'closed') {
          try {
            const receipt = outcome();
            if (receipt?.status === 'rejected') {
              await this.#assertOwner('settling');
              await this.#ack({ kind: 'operation.receipt', operationId: op.id, status: 'rejected', modelUsage: receipt.usage, evidence: [] }); op.settled = true;
            }
          } catch (settlementError) { await this.#noteError(settlementError, owner); }
        }
        throw error;
      }
    }, 'work');
  }
  #fixtureContext(id: string) {
    return Object.freeze({ ...this.#controlled({ fixtureId: id }), signal: this.budget.signal, remaining: (max = Infinity) => { this.#guard(); return this.budget.remaining(max); } });
  }
  #useFixture(id: string, owner: WorkOwner): Promise<Json> {
    this.#guard(owner);
    const fixture = this.#fixtures.get(id);
    if (!fixture) this.#reject(new ExecutionFault('contract', `Unknown frozen fixture: ${id}`), owner);
    return this.#task(owner, async () => {
      if (!fixture.promise) fixture.promise = (async () => {
        await this.#ack({ kind: 'fixture.begin', fixtureId: id, resourceIds: [...fixture.definition.resourceIds] }); fixture.begin = true;
        try { fixture.value = await fixture.definition.prepare(this.#fixtureContext(id)); canonicalJson(fixture.value); fixture.prepared = 'healthy'; }
        catch (error) { fixture.prepared = 'failed'; await this.#noteError(new ExecutionFault('fixture_prepare', String(error)), { fixtureId: id }); }
        fixture.status = fixture.prepared;
        await this.#ack({ kind: 'fixture.prepare', fixtureId: id, versionId: fixture.definition.versionId, definitionHash: fixture.definition.definitionHash, status: fixture.prepared });
        if (fixture.prepared !== 'healthy') throw new ExecutionFault('unsupported', `Fixture preparation failed: ${id}`);
        return fixture.value!;
      })();
      const value = await fixture.promise;
      let health: 'healthy' | 'failed' | 'unknown' = 'unknown';
      try { health = await fixture.definition.health(this.#fixtureContext(id), value); if (!['healthy', 'failed', 'unknown'].includes(health)) this.#reject(new ExecutionFault('contract', 'Invalid fixture health result'), { fixtureId: id }); }
      catch (error) { health = 'unknown'; await this.#noteError(new ExecutionFault('fixture_health', String(error)), { fixtureId: id }); }
      if (health !== 'healthy') fixture.status = health;
      await this.#ack({ kind: 'fixture.health', fixtureId: id, occurrence: ++fixture.healthOccurrence, status: health });
      if (health !== 'healthy' || fixture.status !== 'healthy') throw new ExecutionFault('unsupported', `Fixture not healthy: ${id}`);
      await this.#ack({ kind: 'fixture.use', fixtureId: id, useId: executionId('use', this.grant.attemptId, this.grant.generation, this.#sequence + 1), ...owner });
      return immutable(structuredClone(value));
    }, 'work');
  }
  #assertEqual(actual: Json, expected: Json, source: string): Promise<boolean> {
    this.#guard();
    if (typeof source !== 'string' || !source.trim()) this.#reject(new ExecutionFault('contract', 'Unscoped assertions require source provenance'));
    return this.#task({}, async () => {
      const passed = canonicalJson(actual) === canonicalJson(expected);
      await this.#ack({ kind: 'assertion.result', assertionId: executionId('assertion', this.grant.attemptId, this.grant.generation, this.#sequence + 1), source, operator: 'equals', actual, expected, verdict: passed ? 'passed' : 'failed' });
      if (!passed) {
        const diagnostic: ExecutionDiagnostic = { errorId: executionId('error', this.grant.attemptId, this.grant.generation, this.#diagnostics.length + 1), classification: 'unscoped_assertion', message: `Registered equality assertion failed: ${source}` };
        this.#diagnostics.push(immutable(diagnostic)); await this.#ack({ kind: 'execution.error', ...diagnostic });
      }
      return passed;
    });
  }
  async #finalize() {
    this.#state = 'finalizing'; this.#cleanupBudget = new CaseBudget(this.#budgets.cleanupGraceMs);
    try { await this.#bounded(() => this.#ports.lifecycle.stop(this.grant)); await this.#bounded(() => this.#ports.lifecycle.drain(this.grant)); }
    catch (error) { await this.#noteError(new ExecutionFault('recorder', `Stop/drain not confirmed: ${String(error)}`)); }
    if (this.budget.signal.aborted && [...this.#operations.values()].some(o => o.dispatched && !o.settled && o.kind !== 'model_request')) {
      try { await this.#bounded(() => this.#ports.device.cancel({ timeoutMs: Math.min(1500, this.#budgets.cleanupGraceMs) }), Math.min(1500, this.#budgets.cleanupGraceMs)); }
      catch (error) { await this.#noteError(new ExecutionFault('operation', `Cancellation request unconfirmed; native work is not undone: ${String(error)}`)); }
    }
    try { await this.#cleanupBudget.run(async () => { while (this.#tasks.size) await Promise.allSettled([...this.#tasks.values()].map(t => t.promise)); }); }
    catch { /* Retain exact outstanding facts below. Do not replay or manufacture native completion. */ }
    for (const op of this.#operations.values()) if (op.admitted && !op.settled) {
      op.unknown = true;
      try { await this.#ack({ kind: 'operation.receipt', operationId: op.id, status: 'unknown', evidence: [] }); op.settled = true; }
      catch (error) { await this.#noteError(error, op.owner); }
    }
    for (const [id, fixture] of this.#fixtures) if (fixture.begin) await this.#teardownFixture(id, fixture);
    try { await this.#cleanupBudget.run(async () => { while (this.#pendingAcks.size) await Promise.allSettled([...this.#pendingAcks]); }); }
    catch { this.#recorderFailed = true; }
    if (this.#bodyAdmitted) {
      const obligations = deriveCheckObligations(this.bundle.manifest, this.grant.attemptId, this.grant.generation, this.#facts.map(e => e.fact));
      try { await this.#ack({ kind: 'body.seal', status: this.#bodyStatus, expectedCheckInstances: obligations.expectedCheckInstances }); }
      catch (error) { await this.#noteError(error); }
    }
    try {
      await this.#assertOwner('settling');
      const close = await this.#bounded(() => this.#ports.lifecycle.seal(this.grant));
      if (close.attemptId !== this.grant.attemptId || close.generation !== this.grant.generation || close.ownerId !== this.grant.ownerId || close.phase !== 'sealed' || !Array.isArray(close.unresolvedFactIds) || close.unresolvedFactIds.some(id => typeof id !== 'string' || !id) || new Set(close.unresolvedFactIds).size !== close.unresolvedFactIds.length || !Number.isSafeInteger(close.sealSequence) || close.sealSequence !== Math.max(0, ...this.#facts.map(e => e.receipt.serverSequence))) throw new ExecutionFault('contract', 'Invalid host seal receipt');
      this.#close = immutable(structuredClone(close));
    } catch (error) { await this.#noteError(error); }
    this.#state = 'closed';
  }
  async #teardownFixture(id: string, f: FixtureState) {
    let status: FixtureState['status'] = 'healthy', permit: CleanupPermit | undefined, closed = false;
    const completed = new Set<string>(), started = new Set<string>();
    const cleanup = async (resourceId: string, action: CleanupAction) => {
      if (closed || this.#state !== 'finalizing') this.#reject(new ExecutionFault('late_registration', 'Cleanup registered after fixture teardown returned'), { fixtureId: id });
      this.#cleanupBudget!.remaining(Infinity);
      const binding = `${resourceId}:${action}`;
      if (!permit || !f.definition.requiredCleanup.some(c => c.resourceId === resourceId && c.action === action) || started.has(binding)) this.#reject(new ExecutionFault('contract', 'Cleanup requires an exact, unused grant for an existing fixture resource'), { fixtureId: id });
      started.add(binding);
      const cleanupId = executionId('cleanup', this.grant.attemptId, this.grant.generation, id, resourceId, action);
      await this.#ack({ kind: 'cleanup.intent', permitId: permit.permitId, cleanupId, resourceId, action }); f.cleanupIds.push(cleanupId);
      await this.#assertOwner('settling');
      const result = await this.#cleanupBudget!.run(() => this.#ports.lifecycle.executeCleanup({ grant: this.grant, permit: permit!, cleanupId, resourceId, action, timeoutMs: this.#cleanupBudget!.remaining(Infinity) }, this.#cleanupBudget!.signal));
      if (this.state === 'closed') throw new ExecutionFault('late_registration', 'Late cleanup result');
      await this.#ack({ kind: 'cleanup.receipt', cleanupId, status: result.status, evidence: result.evidence });
      if (result.status !== 'confirmed') throw new ExecutionFault('fixture_teardown', 'Cleanup did not confirm resource settlement');
      completed.add(binding);
    };
    try {
      this.#cleanupBudget!.remaining(Infinity);
      if (f.definition.resourceIds.length) {
        permit = await this.#bounded(() => this.#ports.lifecycle.requestCleanupPermit(this.grant, [...f.definition.resourceIds], [...new Set(f.definition.requiredCleanup.map(c => c.action))]));
        if (permit.schemaVersion !== 2 || typeof permit.permitId !== 'string' || !permit.permitId.trim() || permit.attemptId !== this.grant.attemptId || permit.generation !== this.grant.generation || canonicalJson([...permit.resourceIds].sort()) !== canonicalJson([...f.definition.resourceIds].sort()) || canonicalJson([...permit.actions].sort()) !== canonicalJson([...new Set(f.definition.requiredCleanup.map(c => c.action))].sort())) throw new ExecutionFault('contract', 'Cleanup permit is foreign or grants extra work/resources');
      }
      await this.#cleanupBudget!.run(() => f.definition.teardown(Object.freeze({ signal: this.#cleanupBudget!.signal, remaining: (max = Infinity) => this.#cleanupBudget!.remaining(max), cleanup }), f.value));
      if (f.definition.requiredCleanup.some(c => !completed.has(`${c.resourceId}:${c.action}`))) throw new ExecutionFault('fixture_teardown', 'Fixture teardown omitted required resource cleanup');
    } catch (error) { status = error instanceof CaseTimeoutError ? 'unknown' : 'failed'; await this.#noteError(new ExecutionFault('fixture_teardown', String(error)), { fixtureId: id }); }
    finally { closed = true; }
    if (f.status !== 'healthy') status = f.status;
    if (f.definition.requiredCleanup.some(c => !completed.has(`${c.resourceId}:${c.action}`))) status = 'unknown';
    try { await this.#ack({ kind: 'fixture.teardown', fixtureId: id, status, cleanupIds: f.cleanupIds }); await this.#ack({ kind: 'fixture.seal', fixtureId: id, status, evidence: [] }); }
    catch (error) { await this.#noteError(error, { fixtureId: id }); }
    f.status = status;
  }
  #summarize(): CaseExecutionResult {
    const manifest = this.bundle.manifest, facts = this.#facts.map(e => e.fact), obligations = deriveCheckObligations(manifest, this.grant.attemptId, this.grant.generation, facts);
    const checks = [...this.#ledger.summarize()];
    for (const instance of obligations.expectedCheckInstances) if (!checks.some(c => c.checkInstanceId === instance.checkInstanceId)) {
      const check = manifest.checks.find(c => c.id === instance.checkId)!;
      const omitted = obligations.missing.find(o => o.expectedCheckInstances.some(c => c.checkInstanceId === instance.checkInstanceId));
      const executed = facts.some(f => f.kind === 'check.begin' && f.checkInstanceId === instance.checkInstanceId) || omitted?.scopeInstanceIds.some(id => facts.some(f => f.kind === 'scope.seal' && f.scopeInstanceId === id && f.status === 'completed'));
      checks.push({ ...instance, checkKind: check.kind, expectedVersionId: check.expectation.versionId, expectationHash: jsonHash(check.expectation), requiredEvidenceKinds: [...check.expectation.requiredEvidenceKinds],
        verdict: executed ? 'uncertain' : 'blocked', evidenceStatus: 'missing', evidence: [], matchers: [], reason: executed ? 'Executed scope/check lacks required settlement evidence' : 'Known unstarted frozen check obligation' });
    }
    const unknownOperationIds = [...this.#operations.values()].filter(o => o.unknown || o.admitted && !o.settled || o.dispatched && !o.settled).map(o => o.id);
    const resources = [...this.#fixtures.values()].filter(f => f.begin && f.definition.resourceIds.length);
    const cleanupStatus = resources.some(f => f.status === 'unknown' || f.definition.requiredCleanup.some(c => !facts.some(i => i.kind === 'cleanup.intent' && i.resourceId === c.resourceId && i.action === c.action && facts.some(r => r.kind === 'cleanup.receipt' && r.cleanupId === i.cleanupId && r.status === 'confirmed')))) || !this.#close ? 'unresolved' : resources.length ? 'confirmed' : 'not_required';
    const uncertain = unknownOperationIds.length > 0 || this.#recorderFailed || !this.#ownerCurrent || this.#tasks.size > 0 || this.#pendingAcks.size > 0 || cleanupStatus === 'unresolved' || checks.some(c => c.verdict === 'uncertain') || this.#diagnostics.some(d => ['unclassified', 'contract', 'evidence', 'late_registration', 'deadline', 'pending_work'].includes(d.classification));
    const failed = checks.some(c => c.verdict === 'failed') || this.#diagnostics.some(d => d.classification === 'unscoped_assertion');
    const blocked = checks.some(c => c.verdict === 'blocked') || this.#diagnostics.some(d => ['unsupported', 'fixture_prepare', 'fixture_health', 'fixture_teardown', 'operation'].includes(d.classification));
    const businessStatus = manifest.kind === 'exploration' ? 'not_evaluated' : uncertain ? 'uncertain' : this.#cancelRequested ? 'cancelled' : failed ? 'failed' : blocked ? 'blocked' : checks.length ? 'passed' : 'blocked';
    const executionStatus = uncertain ? 'unknown' : this.#cancelRequested ? 'cancelled' : this.#bodyStatus !== 'completed' ? 'blocked' : failed ? 'failed' : blocked ? 'blocked' : 'completed';
    const result = immutable(CaseResult.parse({ schemaVersion: 2, kind: manifest.kind, caseId: manifest.caseId, caseVersionId: manifest.versionId, attemptId: this.grant.attemptId, generation: this.grant.generation,
      executionStatus, businessStatus, expectedCheckIds: manifest.checks.map(c => c.id), expectedCheckInstances: obligations.expectedCheckInstances, checks,
      evidenceStatus: checks.every(c => c.evidenceStatus === 'complete') && !uncertain ? 'complete' : checks.some(c => c.evidence.length) ? 'partial' : 'missing', cleanupStatus, unknownOperationIds, publications: [],
      errors: this.#diagnostics.map(d => d.message), diagnostics: [...this.#diagnostics] }));
    const scopeEligibility = evaluateScopeEligibility({ manifest, grant: this.grant, facts: this.#facts, close: this.#recorderFailed || !this.#ownerCurrent ? undefined : this.#close, cancelRequested: this.#cancelRequested,
      pendingOperationIds: [...this.#operations.values()].filter(o => !o.settled && o.admitted).map(o => o.id) });
    return immutable({ result, scopeEligibility, ...(this.#close ? { close: this.#close } : {}), facts: [...this.#facts] });
  }
}
