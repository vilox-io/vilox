import type { z } from 'zod';
import type { DeviceSessionClient } from '@vela/device';
import type { AttemptFact, FactReceipt, ArtifactRef, EvidenceRef, FrozenCheck, ExecutionDiagnostic, JsonValue, CaseBundle, ExecutionGraphRegistration, TraceRevision, TraceCandidateRef, TraceIdentity, CaseExecutionBudgets, ModelRequestOutcome } from './contract.js';
import type { ControlledPage, ControlledActions } from './controlled-page.js';

export type Json = z.infer<typeof JsonValue>;
export interface AttemptGrant {
  attemptId: string; generation: number; ownerId: string; mode: 'learn' | 'replay' | 'relearn';
}
/** Supplied by Control. Local acknowledged copies are not a durable worker ledger. */
export interface AttemptRecorder {
  append(fact: AttemptFact): Promise<FactReceipt>;
  lookup(factId: string, payloadHash: string): Promise<FactReceipt | undefined>;
}
export interface ExecutionEvidenceStore {
  putVerified(bytes: Uint8Array, mediaType: string): Promise<ArtifactRef>;
  read(ref: ArtifactRef): Promise<Uint8Array>;
}
export type CleanupAction = 'restore' | 'revoke' | 'release' | 'observe';
export interface CleanupPermit {
  schemaVersion: 2; permitId: string; attemptId: string; generation: number; resourceIds: string[]; actions: CleanupAction[];
}
export interface AttemptCloseReceipt {
  attemptId: string; generation: number; ownerId: string; phase: 'sealed'; sealSequence: number; unresolvedFactIds: string[];
}
/** No always-success lifecycle and no implicit device close. Grants only existing
 * resources; the host retains native ownership even when the worker times out. */
export interface AttemptLifecyclePort {
  assertOwner(grant: AttemptGrant, phase: 'open' | 'settling'): Promise<void>;
  stop(grant: AttemptGrant): Promise<void>;
  drain(grant: AttemptGrant): Promise<void>;
  requestCleanupPermit(grant: AttemptGrant, resourceIds: string[], actions: CleanupAction[]): Promise<CleanupPermit>;
  executeCleanup(input: { grant: AttemptGrant; permit: CleanupPermit; cleanupId: string; resourceId: string; action: CleanupAction; timeoutMs: number }, signal: AbortSignal): Promise<{ status: 'confirmed' | 'failed' | 'unknown'; evidence: EvidenceRef[] }>;
  seal(grant: AttemptGrant): Promise<AttemptCloseReceipt>;
  // Closed contexts cannot append. Host records a separate diagnostic/fence, never
  // rewrites an immutable terminal Case or retroactively publishes its candidates.
  reportLateViolation(grant: AttemptGrant, diagnostic: ExecutionDiagnostic): Promise<void>;
}
export interface ScopedModelRequest {
  grant: AttemptGrant; scopeInstanceId: string; requestId: string; input: Json; timeoutMs: number;
  limits: Readonly<CaseExecutionBudgets>; modelCallOrdinal: number;
}
export interface ModelPort {
  request(input: ScopedModelRequest, signal: AbortSignal): Promise<Json>;
  /** Local copy of the application's returned outcome; never a second usage authority. */
  outcome?(requestId: string): ModelRequestOutcome | undefined;
}
export interface ScopeContext {
  readonly scopeInstanceId: string; readonly scopeId: string; readonly occurrence: number;
  readonly grant: Readonly<AttemptGrant>; readonly bundle: CaseBundle; readonly executionGraph?: ExecutionGraphRegistration; readonly parameters: Readonly<Record<string, Json>>; readonly slots: Readonly<Record<string, Json>>;
  readonly signal: AbortSignal; readonly page: ControlledPage; readonly actions: ControlledActions;
  remaining(maximum?: number): number;
  useFixture<T extends Json = Json>(id: string): Promise<T>;
  requestModel(input: Json): Promise<Json>;
  /** Shared Attempt counter; a strategy owns the loop, not a fresh per-act budget. */
  takeDecision(): void;
  readonly limits: Readonly<CaseExecutionBudgets>;
  readonly availablePorts: readonly string[];
  /** ACKed controlled facts only, no Recorder append/publication capability. */
  acknowledgedOperations(): readonly { fact: AttemptFact; receipt: FactReceipt }[];
}
/** Exactly one strategy or replayer runs inside the already-owned scope. */
export interface GrantedGoalPort {
  readonly supportedModes: readonly AttemptGrant['mode'][];
  execute(goal: { id: string; text: string }, context: ScopeContext): Promise<{ status: 'completed' | 'blocked' | 'unknown'; reason?: string }>;
}
type EvidenceDetails = EvidenceRef extends infer E ? E extends EvidenceRef ? Omit<E, 'schemaVersion' | 'evidenceId' | 'attemptId' | 'generation' | 'artifact' | 'capturedAt' | 'provenance'> : never : never;
export interface EvidenceCapturePort {
  /** Host declaration; strict replay requires an explicitly model-free collector. */
  readonly usesModel?: boolean;
  capture(input: { grant: AttemptGrant; operationId: string; groupInstanceId: string; checkInstanceId: string; scopeInstanceIds: string[]; check: FrozenCheck; input: Json; timeoutMs: number }, signal: AbortSignal): Promise<{ value: Json; bytes: Uint8Array; mediaType: string; details: EvidenceDetails }>;
}
export interface OracleRegistration {
  id: string; versionId: string; implementationHash: string;
  /** Host declaration; required replay oracles must be explicitly model-free. */
  readonly usesModel?: boolean;
  evaluate(input: { check: FrozenCheck; value: Json; evidence: readonly EvidenceRef[]; expected: Json }, signal: AbortSignal): Promise<{ verdict: 'passed' | 'failed' | 'uncertain'; actual?: Json }>;
}
export interface FixturePreparationContext {
  readonly signal: AbortSignal; readonly page: ControlledPage; readonly actions: ControlledActions;
  remaining(maximum?: number): number;
}
export interface FixtureTeardownContext {
  readonly signal: AbortSignal;
  remaining(maximum?: number): number;
  cleanup(resourceId: string, action: CleanupAction): Promise<void>;
}
export interface ScenarioFixture {
  id: string; versionId: string; definitionHash: string;
  resourceIds: readonly string[];
  requiredCleanup: readonly { resourceId: string; action: CleanupAction }[];
  prepare(context: FixturePreparationContext): Promise<Json>;
  health(context: FixturePreparationContext, value: Json): Promise<'healthy' | 'failed' | 'unknown'>;
  teardown(context: FixtureTeardownContext, value: Json | undefined): Promise<void>;
}
export interface CaseExecutionPorts {
  device: DeviceSessionClient; recorder: AttemptRecorder; evidence: ExecutionEvidenceStore; lifecycle: AttemptLifecyclePort;
  fixtures: readonly ScenarioFixture[];
  graphs?: ExecutionGraphPort;
  goal?: GrantedGoalPort; model?: ModelPort; capture?: EvidenceCapturePort; oracles?: readonly OracleRegistration[];
}
export type { CaseExecutionBudgets } from './contract.js';
/** Host metadata only. Missing/unqualified effective registrations are explicit;
 * a worker helper-byte list does not establish the effective graph. */
export interface ExecutionGraphPort {
  resolve(bundle: CaseBundle): ExecutionGraphRegistration | undefined;
}
export interface TraceLookupQuery {
  identity: TraceIdentity;
  current: { appId: string; platform: 'android' | 'ios' | 'harmony'; deviceProtocolVersion: number; actionVersion: 'controlled-v2'; capabilities: readonly string[]; buildHash: string };
}
export type TraceLookupResult = { status: 'hit'; revision: TraceRevision } | { status: 'miss' | 'incompatible' | 'disabled'; reason: string };
/** No publish/eligible flag: Control alone will own the batch03 publication entry. */
export interface TraceStorePort {
  lookup(query: TraceLookupQuery): Promise<TraceLookupResult>;
  storeCandidate(candidateId: string, revision: TraceRevision): Promise<TraceCandidateRef>;
}
