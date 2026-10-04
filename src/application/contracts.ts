import { z } from 'zod';
import {
  Identity, Hash, Platform, JsonValue, CaseBundle, RequirementVersion,
  CaseResult, FrozenCaseRef, ExpectedCaseChecks, ExecutionApplicability, AttemptPhase, AttemptFact, FactReceipt, AssetValidation, Readiness,
} from '@vela/wright';

/** Application envelopes reference Wright's domain objects; they never redefine Case/Check. */
const version = { schemaVersion: z.literal(2) };
export const AssetVersionSelection = z.object({ id: Identity, versionId: Identity }).strict();
export const FreezeSuiteRequest = z.object({
  ...version, projectId: Identity, suiteId: Identity, snapshotId: Identity, kind: z.enum(['regression', 'exploration']),
  executionApplicability: ExecutionApplicability,
  cases: z.array(AssetVersionSelection).max(10000), requirements: z.array(AssetVersionSelection),
}).strict();
export type FreezeSuiteRequest = z.infer<typeof FreezeSuiteRequest>;
export const AssetImportRequest = z.object({
  ...version, projectId: Identity, expectedVersion: Identity.nullable(), bundle: CaseBundle,
  // Transport bytes only. Static validation still verifies every decoded file hash/size.
  files: z.record(z.string(), z.string()),
}).strict();
export const AssetValidateRequest = AssetImportRequest.omit({ expectedVersion: true }).extend({ capabilities: z.array(z.string().min(1)).optional(), readiness: Readiness.optional() });
export const AssetValidateResponse = z.object({ ...version, validation: AssetValidation }).strict();
export const AssetShowResponse = z.object({ ...version, bundle: CaseBundle, validation: AssetValidation }).strict();
export const RequirementImportRequest = z.object({
  ...version, projectId: Identity, expectedVersion: Identity.nullable(), requirement: RequirementVersion, files: z.record(z.string(), z.string()),
}).strict();
/** External serials follow Device OpenDeviceSession, not internal Vela entity IDs. No normalization. */
export const ExternalDeviceId = z.string().min(1).max(250);
export const RunStartRequest = z.object({
  ...version, requestId: Identity, projectId: Identity, snapshotId: Identity, snapshotHash: Hash,
  mode: z.enum(['learn', 'replay', 'relearn']),
  device: z.object({ id: ExternalDeviceId, platform: Platform }).strict(),
  build: z.object({ appId: z.string().min(1), platform: Platform, identityHash: Hash }).strict(),
}).strict();
export type RunStartRequest = z.infer<typeof RunStartRequest>;
export const RunGetRequest = z.object({ ...version, projectId: Identity, runId: Identity }).strict();
export const RunCancelRequest = z.object({ ...version, projectId: Identity, runId: Identity, requestId: Identity, reason: z.string().min(1) }).strict();
export const AttemptRecord = z.object({
  ...version, attemptId: Identity, runId: Identity, caseId: Identity, generation: z.number().int().nonnegative(), active: z.boolean(),
  activationId: Identity.nullable(), ownerId: Identity.nullable(), phase: AttemptPhase,
  sealSequence: z.number().int().nonnegative().safe().nullable(), unresolvedFactIds: z.array(Identity), createdAt: z.iso.datetime(), updatedAt: z.iso.datetime(),
}).strict();
export type AttemptRecord = z.infer<typeof AttemptRecord>;
export const RunRecord = z.object({
  ...version, runId: Identity, projectId: Identity, snapshotId: Identity, snapshotHash: Hash,
  request: RunStartRequest, expectedCases: z.array(FrozenCaseRef).min(1), attempts: z.array(AttemptRecord), missingCaseIds: z.array(Identity), createdAt: z.iso.datetime(),
}).strict();
export type RunRecord = z.infer<typeof RunRecord>;
export const RunAccepted = z.object({ ...version, accepted: z.literal(true), run: RunRecord }).strict();
export const AttemptActivationRequest = z.object({
  ...version, attemptId: Identity, expectedGeneration: z.number().int().nonnegative(), activationId: Identity, ownerId: Identity,
}).strict();
export const AppendAttemptFactRequest = z.object({ ...version, fact: AttemptFact }).strict();
export const AppendAttemptFactResponse = z.object({ ...version, accepted: z.literal(true), receipt: FactReceipt }).strict();
export const ApplicationError = z.object({
  code: z.string().min(1), category: z.enum(['invalid_input', 'service_unavailable', 'forbidden', 'internal_error']),
  message: z.string().min(1), phase: z.string().min(1), retryability: z.enum(['never', 'query_original', 'after_correction']),
  dispatchState: z.enum(['not_dispatched', 'unknown']), operationId: Identity.optional(), evidenceRefs: z.array(z.string()),
}).strict();
export type ApplicationError = z.infer<typeof ApplicationError>;
/** Trusted internal Coordinator facts, not a worker/CLI/MCP admission schema.
 * Trust/reconstruction labels record adapter decisions; Zod validation cannot prove
 * origin, ownership, independent graph reconstruction or publication eligibility.
 * Batch02 Control must supply SQLite/ledger-derived sets and verified adapter facts.
 */
export const RunOutcomeFacts = z.object({
  ...version, kind: z.enum(['regression', 'exploration']), expectedCases: z.array(FrozenCaseRef),
  expectedCaseChecks: z.array(ExpectedCaseChecks), cases: z.array(CaseResult),
  missingCases: z.array(z.object({ caseId: Identity, reason: z.enum(['blocked', 'evidence_missing']), detail: z.string().min(1) }).strict()),
  rawReportTrust: z.enum(['complete', 'partial', 'missing', 'invalid']), reportTrust: z.enum(['complete', 'partial', 'missing', 'invalid']), reportReconstructed: z.boolean(),
  runner: z.object({ status: z.enum(['not_started', 'running', 'exited']), exitCode: z.number().int().nullable(), signal: z.string().nullable(), runnerFailed: z.boolean() }).strict(),
  cancelRequested: z.boolean(), cancelAcknowledged: z.boolean(), cancelConfirmed: z.boolean(),
  unknownOperationIds: z.array(Identity), evidenceIssues: z.array(z.string()), cleanupStatus: z.enum(['confirmed', 'not_required', 'unresolved']),
  businessFailures: z.array(z.object({ caseId: Identity, checkId: Identity.optional(), reason: z.string().min(1) }).strict()),
  blockedReasons: z.array(z.string()), internalErrors: z.array(z.string()),
}).strict();
export type RunOutcomeFacts = z.infer<typeof RunOutcomeFacts>;
export const CommandProjectionInput = z.object({
  ...version, commandKind: z.enum(['query', 'accepted', 'completed', 'wait']), requestId: Identity.optional(), runId: Identity.optional(),
  result: RunOutcomeFacts.optional(), error: ApplicationError.optional(), queryResult: JsonValue.optional(),
}).strict();
export const CommandOutcome = z.object({
  ...version, cliContractVersion: z.literal(2), commandStatus: z.enum(['completed', 'accepted', 'failed']),
  exitCode: z.union([z.literal(0), z.literal(1), z.literal(2), z.literal(3), z.literal(4), z.literal(64), z.literal(69), z.literal(70), z.literal(77)]),
  businessStatus: z.enum(['not_evaluated', 'passed', 'failed', 'blocked', 'uncertain', 'cancelled', 'exploration_completed']),
  requestId: Identity.optional(), runId: Identity.optional(), result: RunOutcomeFacts.optional(), rawResult: JsonValue.optional(),
  error: ApplicationError.optional(), queryResult: JsonValue.optional(), projectionIssues: z.array(z.string()),
}).strict().superRefine((v, ctx) => {
  if (v.commandStatus === 'accepted' && !v.runId) ctx.addIssue({ code: 'custom', message: 'Accepted command requires runId' });
  if (v.businessStatus === 'passed' && (v.commandStatus !== 'completed' || v.exitCode !== 0 || !v.result || v.result.kind !== 'regression')) ctx.addIssue({ code: 'custom', message: 'Command acceptance is not test pass' });
});
export type CommandOutcome = z.infer<typeof CommandOutcome>;
