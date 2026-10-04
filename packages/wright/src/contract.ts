import { z } from 'zod';
import { UICondition, UIConditionProof, evaluateUIConditionProof, knownUIEvidenceUncertainty } from './ui-evidence.js';
export * from './ui-evidence.js';

/** Current test-domain authority. No application, persistence or business-plugin imports. */
export const Identity = z.string().regex(/^[A-Za-z0-9_.-]{1,160}$/);
export const Hash = z.string().regex(/^[a-f0-9]{64}$/);
export const Platform = z.enum(['android', 'ios', 'harmony']);
export type Platform = z.infer<typeof Platform>;
/** One target platform and its explicitly selected parameter domain; requirements retain their global applicability. */
export const ExecutionApplicability = z.object({
  platform: Platform, parameterHashes: z.array(Hash).min(1),
}).strict().superRefine((v, ctx) => unique(v.parameterHashes, ctx, 'execution parameter'));
export type ExecutionApplicability = z.infer<typeof ExecutionApplicability>;
export const JsonValue = z.json();
export const CaseExecutionBudgets = z.object({
  timeoutMs: z.number().int().positive().safe(), cleanupGraceMs: z.number().int().positive().safe(), ipcTimeoutMs: z.number().int().positive().safe(),
  ackAttempts: z.number().int().min(1).max(3), maxDecisions: z.number().int().nonnegative().safe(), maxActions: z.number().int().nonnegative().safe(), maxModelCalls: z.number().int().nonnegative().safe(),
}).strict();
export type CaseExecutionBudgets = z.infer<typeof CaseExecutionBudgets>;
/** Missing provider metrics stay absent/unknown; local denial is explicitly not sent. */
export const ModelUsage = z.discriminatedUnion('status', [
  z.object({ status: z.literal('unknown') }).strict(),
  z.object({ status: z.literal('not_sent') }).strict(),
  z.object({ status: z.literal('reported'), inputTokens: z.number().int().nonnegative().safe().optional(), outputTokens: z.number().int().nonnegative().safe().optional(),
    totalTokens: z.number().int().nonnegative().safe().optional(), cost: z.object({ amount: z.number().finite().nonnegative(), currency: z.string().min(1).max(12) }).strict().optional(),
  }).strict().refine(value => value.inputTokens !== undefined || value.outputTokens !== undefined || value.totalTokens !== undefined || value.cost !== undefined, 'Reported usage needs an actual provider metric'),
]);
export type ModelUsage = z.infer<typeof ModelUsage>;
/** Receipt from the granted application ModelPort, not caller-supplied authority. */
export const ModelRequestOutcome = z.object({ requestId: Identity, status: z.enum(['completed', 'rejected', 'unknown']), usage: ModelUsage }).strict();
export type ModelRequestOutcome = z.infer<typeof ModelRequestOutcome>;
export const RelativeFile = z.string().min(1).max(500).refine(value =>
  !value.startsWith('/') && !value.includes('\\') && !value.includes(':') &&
  value.split('/').every(part => part !== '' && part !== '.' && part !== '..'), 'Expected a bundle-relative file');
export const ArtifactRef = z.object({ hash: Hash, size: z.number().int().nonnegative().safe(), mediaType: z.string().min(1) }).strict();
export type ArtifactRef = z.infer<typeof ArtifactRef>;
export const SourceRef = z.object({
  repository: z.string().min(1), snapshot: z.string().min(1), file: RelativeFile, fileHash: Hash,
  symbol: z.string().min(1).optional(), startLine: z.number().int().positive().optional(), endLine: z.number().int().positive().optional(),
}).strict().superRefine((v, ctx) => {
  if (v.endLine !== undefined && (v.startLine === undefined || v.endLine < v.startLine)) issue(ctx, 'Invalid source span');
});
export type SourceRef = z.infer<typeof SourceRef>;
export const ParameterIdentity = z.object({ values: z.record(z.string(), JsonValue), hash: Hash }).strict();
export const Semantics = z.enum(['confirmed', 'semantics_unknown']);
export const AssertionHealth = z.enum(['valid', 'vacuous_assertion', 'pending_review']);
export const Readiness = z.enum(['ready', 'not_ready', 'unknown']);
export const AssetValidation = z.object({
  schemaVersion: z.literal(2), schemaValid: z.boolean(),
  issues: z.array(z.object({ code: z.string().min(1), message: z.string(), severity: z.enum(['error', 'gap']) }).strict()),
  conversion: z.enum(['unmapped', 'needs_adapter', 'compiled']), semantics: Semantics, assertionHealth: AssertionHealth,
  mapping: z.enum(['mapped', 'deferred']), acceptance: z.literal('not_run'), capability: z.enum(['supported', 'unsupported', 'unknown']),
  readiness: Readiness, freezeable: z.boolean(), runnable: z.boolean(),
}).strict();
export type AssetValidation = z.infer<typeof AssetValidation>;
export const MigrationState = z.object({
  conversion: z.enum(['unmapped', 'needs_adapter', 'compiled']), semantics: Semantics, assertionHealth: AssertionHealth,
  converterVersion: z.string().min(1), responsibility: z.string().min(1), basis: z.string().min(1),
  gaps: z.array(z.string().min(1)), nextReviewAt: z.string().min(1).optional(),
}).strict().superRefine((v, ctx) => {
  if ((v.semantics !== 'confirmed' || v.assertionHealth !== 'valid' || v.conversion !== 'compiled') && !v.gaps.length) issue(ctx, 'Migration gaps require an explicit reason');
});
export const RequirementVersion = z.object({
  schemaVersion: z.literal(2), kind: z.literal('vela.requirement'), requirementId: Identity, versionId: Identity, hash: Hash,
  title: z.string().min(1), source: SourceRef, originalText: z.string().min(1), intent: z.string().min(1),
  clauses: z.array(z.object({ id: Identity, text: z.string().min(1), source: SourceRef }).strict()).min(1),
  applicability: z.array(z.object({ platform: Platform, parameterHash: Hash }).strict()).min(1),
  semantics: Semantics, responsibility: z.string().min(1), changeBasis: z.string().min(1), gaps: z.array(z.string().min(1)),
}).strict().superRefine((v, ctx) => {
  unique(v.clauses.map(c => c.id), ctx, 'requirement clause');
  unique(v.applicability.map(a => `${a.platform}:${a.parameterHash}`), ctx, 'requirement applicability');
  if (v.semantics === 'semantics_unknown' && !v.gaps.length) issue(ctx, 'Unknown requirement semantics require a gap');
});
export type RequirementVersion = z.infer<typeof RequirementVersion>;
export const RequirementRef = z.object({ requirementId: Identity, versionId: Identity, hash: Hash, clauseIds: z.array(Identity).min(1) }).strict();
export const RequirementCoverageBinding = z.object({
  schemaVersion: z.literal(2), requirementId: Identity, requirementVersionId: Identity, clauseId: Identity, requirementSource: SourceRef,
  caseId: Identity, caseVersionId: Identity, checkId: Identity, checkSource: SourceRef,
  platform: Platform, parameterHash: Hash, mapping: z.literal('mapped'),
}).strict();
export type RequirementCoverageBinding = z.infer<typeof RequirementCoverageBinding>;
export const EvidenceKind = z.enum(['ui_snapshot', 'network_flow', 'pb_message', 'event_window', 'visual_comparison', 'log']);
export const CheckKind = z.enum(['ui', 'network', 'pb', 'event', 'visual', 'custom']);
export const FrozenExpectation = z.object({
  versionId: Identity, operator: z.string().min(1), operatorVersion: z.string().min(1), normalizerVersion: z.string().min(1),
  selector: JsonValue, expected: JsonValue, requiredEvidenceKinds: z.array(EvidenceKind).min(1),
}).strict().superRefine((v, ctx) => unique(v.requiredEvidenceKinds, ctx, 'evidence kind'));
export const FrozenCheck = z.object({
  id: Identity, kind: CheckKind, description: z.string().min(1), source: SourceRef, expectation: FrozenExpectation,
  matcherIds: z.array(Identity).min(1), semantics: Semantics, assertionHealth: AssertionHealth,
  equivalence: z.enum(['preserved', 'approved_change', 'unresolved']), changeBasis: z.string().min(1).optional(),
  oracle: z.object({ id: Identity, versionId: Identity, implementationHash: Hash }).strict().optional(),
}).strict().superRefine((v, ctx) => {
  unique(v.matcherIds, ctx, 'matcher');
  if (v.equivalence === 'approved_change' && !v.changeBasis) issue(ctx, 'Approved semantic changes require a business basis');
  if (v.kind === 'custom' && !v.oracle) issue(ctx, 'Custom checks require a frozen oracle');
  if (v.kind === 'ui' && !UICondition.safeParse({ selector: v.expectation.selector, state: v.expectation.expected }).success) issue(ctx, 'UI expectation requires a Device selector and condition state');
});
export type FrozenCheck = z.infer<typeof FrozenCheck>;
export const FixtureRef = z.object({
  id: Identity, versionId: Identity, definitionHash: Hash, files: z.array(RelativeFile).min(1),
  mutable: z.boolean(), lifetime: z.enum(['attempt', 'suite']), requiredCapabilities: z.array(z.string().min(1)),
}).strict().superRefine((v, ctx) => {
  unique(v.files, ctx, 'fixture file');
  if (v.mutable && v.lifetime !== 'attempt') issue(ctx, 'Mutable fixtures must be Attempt-scoped');
});
export const ActionScope = z.object({ id: Identity, goal: z.string().min(1), cacheable: z.boolean(), fixtureIds: z.array(Identity) }).strict();
export const RequiredCheckGroup = z.object({
  id: Identity, versionId: Identity, checkIds: z.array(Identity).min(1), scopeIds: z.array(Identity), fixtureIds: z.array(Identity),
}).strict();
export const CaseManifest = z.object({
  schemaVersion: z.literal(2), kind: z.enum(['regression', 'exploration']), caseId: Identity, versionId: Identity, title: z.string().min(1),
  platform: Platform, appId: z.string().min(1), source: SourceRef, parameters: ParameterIdentity, migration: MigrationState,
  body: z.object({ file: RelativeFile, exportName: Identity, apiVersion: z.literal(2), manifestVersionId: Identity }).strict(),
  helperFiles: z.array(RelativeFile), fixtures: z.array(FixtureRef), scopes: z.array(ActionScope),
  checks: z.array(FrozenCheck), groups: z.array(RequiredCheckGroup), requirements: z.array(RequirementRef),
  coverage: z.array(RequirementCoverageBinding), requiredCapabilities: z.array(z.string().min(1)),
}).strict().superRefine((v, ctx) => {
  for (const [label, ids] of [
    ['fixture', v.fixtures.map(f => f.id)], ['scope', v.scopes.map(s => s.id)], ['check', v.checks.map(c => c.id)],
    ['group', v.groups.map(g => g.id)], ['helper file', v.helperFiles], ['requirement', v.requirements.map(r => r.requirementId)],
  ] as const) unique(ids, ctx, label);
  if (v.body.manifestVersionId !== v.versionId) issue(ctx, 'Body must reference this manifest version');
  if (v.kind === 'regression' && (!v.checks.length || !v.requirements.length)) issue(ctx, 'Regression requires checks and requirement coverage');
  const scopes = new Set(v.scopes.map(s => s.id)), checks = new Set(v.checks.map(c => c.id)), fixtures = new Set(v.fixtures.map(f => f.id));
  const boundChecks: string[] = [];
  for (const group of v.groups) {
    unique(group.checkIds, ctx, 'group check binding'); unique(group.scopeIds, ctx, 'group scope binding'); unique(group.fixtureIds, ctx, 'group fixture binding');
    for (const id of group.scopeIds) if (!scopes.has(id)) issue(ctx, `Unknown scope binding: ${id}`);
    for (const id of group.checkIds) if (!checks.has(id)) issue(ctx, `Unknown check binding: ${id}`);
    for (const id of group.fixtureIds) if (!fixtures.has(id)) issue(ctx, `Unknown fixture binding: ${id}`);
    boundChecks.push(...group.checkIds);
  }
  unique(boundChecks, ctx, 'check ownership');
  for (const id of checks) if (!boundChecks.includes(id)) issue(ctx, `Missing check group: ${id}`);
  for (const scope of v.scopes) {
    unique(scope.fixtureIds, ctx, 'scope fixture binding');
    for (const id of scope.fixtureIds) if (!fixtures.has(id)) issue(ctx, `Unknown fixture dependency: ${id}`);
    if (scope.cacheable && !v.groups.some(g => g.scopeIds.includes(scope.id) && g.checkIds.length)) issue(ctx, `Cacheable scope requires relevant checks: ${scope.id}`);
  }
  for (const ref of v.requirements) unique(ref.clauseIds, ctx, 'requirement clause binding');
  unique(v.coverage.map(b => `${b.requirementId}:${b.clauseId}:${b.checkId}`), ctx, 'coverage binding');
  for (const binding of v.coverage) {
    const ref = v.requirements.find(r => r.requirementId === binding.requirementId);
    if (!ref || ref.versionId !== binding.requirementVersionId || !ref.clauseIds.includes(binding.clauseId)) issue(ctx, 'Unknown requirement coverage');
    if (!checks.has(binding.checkId) || binding.caseId !== v.caseId || binding.caseVersionId !== v.versionId || binding.platform !== v.platform || binding.parameterHash !== v.parameters.hash) issue(ctx, 'Coverage identity mismatch');
  }
  for (const ref of v.requirements) for (const clauseId of ref.clauseIds) {
    if (!v.coverage.some(b => b.requirementId === ref.requirementId && b.clauseId === clauseId)) issue(ctx, `Missing requirement coverage: ${ref.requirementId}/${clauseId}`);
  }
  if (v.kind === 'regression') for (const check of v.checks) if (!v.coverage.some(b => b.checkId === check.id)) issue(ctx, `Check lacks requirement coverage: ${check.id}`);
});
export type CaseManifest = z.infer<typeof CaseManifest>;
export const BundleFile = z.object({ path: RelativeFile, role: z.enum(['body', 'helper', 'fixture', 'schema', 'source']), artifact: ArtifactRef }).strict();
export const CaseBundle = z.object({
  schemaVersion: z.literal(2), kind: z.literal('vela.case-bundle'), caseId: Identity, versionId: Identity, hash: Hash,
  manifestFile: RelativeFile, manifestArtifact: ArtifactRef, manifest: CaseManifest, files: z.array(BundleFile).min(1),
}).strict().superRefine((v, ctx) => {
  if (v.caseId !== v.manifest.caseId || v.versionId !== v.manifest.versionId) issue(ctx, 'Bundle/manifest identity mismatch');
  unique([v.manifestFile, ...v.files.map(f => f.path)], ctx, 'bundle file');
  if (!v.files.some(f => f.path === v.manifest.body.file && f.role === 'body')) issue(ctx, 'Missing body file');
  for (const helper of v.manifest.helperFiles) if (!v.files.some(f => f.path === helper && f.role === 'helper')) issue(ctx, `Missing helper: ${helper}`);
  if (v.files.some(f => f.role === 'body' && f.path !== v.manifest.body.file || f.role === 'helper' && !v.manifest.helperFiles.includes(f.path))) issue(ctx, 'Undeclared executable file');
  for (const fixture of v.manifest.fixtures) for (const file of fixture.files) if (!v.files.some(f => f.path === file)) issue(ctx, `Missing fixture file: ${file}`);
});
export type CaseBundle = z.infer<typeof CaseBundle>;
export const FrozenCaseRef = z.object({
  caseId: Identity, versionId: Identity, bundleHash: Hash, manifestHash: Hash, parameterHash: Hash, checkIds: z.array(Identity),
}).strict().superRefine((v, ctx) => unique(v.checkIds, ctx, 'frozen expected check'));
export type FrozenCaseRef = z.infer<typeof FrozenCaseRef>;
export const SuiteSnapshot = z.object({
  schemaVersion: z.literal(2), kind: z.enum(['regression', 'exploration']), snapshotId: Identity, suiteId: Identity, hash: Hash,
  executionApplicability: ExecutionApplicability,
  requirements: z.array(RequirementVersion), bundles: z.array(CaseBundle).min(1).max(10000),
}).strict().superRefine((v, ctx) => {
  unique(v.bundles.map(b => b.caseId), ctx, 'expected case'); unique(v.requirements.map(r => r.requirementId), ctx, 'snapshot requirement');
  if (v.bundles.some(b => b.manifest.kind !== v.kind)) issue(ctx, 'Suite/case kind mismatch');
  if (v.kind === 'regression' && !v.requirements.length) issue(ctx, 'Regression snapshot requires requirements');
});
export type SuiteSnapshot = z.infer<typeof SuiteSnapshot>;

/** Every evidence value binds its current operation, check and scope. */
export const EvidenceProvenance = z.object({
  operationId: Identity, groupInstanceId: Identity, checkInstanceId: Identity,
  scopeInstanceIds: z.array(Identity), parameterHash: Hash,
}).strict().superRefine((v, ctx) => unique(v.scopeInstanceIds, ctx, 'evidence scope instance'));
export type EvidenceProvenance = z.infer<typeof EvidenceProvenance>;
const evidenceBase = {
  schemaVersion: z.literal(2), evidenceId: Identity, attemptId: Identity, generation: z.number().int().positive(),
  artifact: ArtifactRef, integrity: z.enum(['complete', 'partial', 'missing']), capturedAt: z.iso.datetime(),
  provenance: EvidenceProvenance,
};
/** The JSON artifact retains the same condition inputs and capture identity as its UI evidence reference. */
export const UISnapshotArtifact = UIConditionProof.safeExtend({
  schemaVersion: z.literal(2), attemptId: Identity, generation: z.number().int().positive(), observationId: Identity, capturedAt: z.iso.datetime(), provenance: EvidenceProvenance,
});
export type UISnapshotArtifact = z.infer<typeof UISnapshotArtifact>;
export const EvidenceRef = z.discriminatedUnion('kind', [
  UIConditionProof.safeExtend({ ...evidenceBase, kind: z.literal('ui_snapshot'), observationId: Identity }),
  z.object({ ...evidenceBase, kind: z.literal('network_flow'), captureId: Identity, flowId: Identity }).strict(),
  z.object({ ...evidenceBase, kind: z.literal('pb_message'), flowId: Identity, schemaHash: Hash }).strict(),
  z.object({ ...evidenceBase, kind: z.literal('event_window'), windowId: Identity, filterHash: Hash, runIdentityHash: Hash, windowComplete: z.boolean() }).strict(),
  z.object({ ...evidenceBase, kind: z.literal('visual_comparison'), baselineHash: Hash, actualHash: Hash, configHash: Hash }).strict(),
  z.object({ ...evidenceBase, kind: z.literal('log'), streamId: Identity }).strict(),
]);
export type EvidenceRef = z.infer<typeof EvidenceRef>;
export const CheckInstance = z.object({
  schemaVersion: z.literal(2), attemptId: Identity, generation: z.number().int().positive(),
  checkInstanceId: Identity, checkId: Identity, groupId: Identity, occurrence: z.number().int().positive(), scopeInstanceIds: z.array(Identity),
}).strict().superRefine((v, ctx) => unique(v.scopeInstanceIds, ctx, 'scope instance'));
export type CheckInstance = z.infer<typeof CheckInstance>;
export const CheckGroupInstance = z.object({
  schemaVersion: z.literal(2), attemptId: Identity, generation: z.number().int().positive(),
  groupInstanceId: Identity, groupId: Identity, occurrence: z.number().int().positive(), scopeInstanceIds: z.array(Identity),
}).strict().superRefine((v, ctx) => unique(v.scopeInstanceIds, ctx, 'group scope instance'));
export type CheckGroupInstance = z.infer<typeof CheckGroupInstance>;
export const ActionScopeInstance = z.object({
  schemaVersion: z.literal(2), attemptId: Identity, generation: z.number().int().positive(),
  scopeInstanceId: Identity, scopeId: Identity, occurrence: z.number().int().positive(), parameterHash: Hash,
}).strict();
export type ActionScopeInstance = z.infer<typeof ActionScopeInstance>;
export const ExecutionErrorClassification = z.enum(['unscoped_assertion', 'fixture_prepare', 'fixture_health', 'fixture_teardown', 'unsupported', 'recorder', 'contract', 'evidence', 'unclassified', 'pending_work', 'late_registration', 'cancel', 'deadline', 'operation']);
export const ExecutionDiagnostic = z.object({
  errorId: Identity, classification: ExecutionErrorClassification, message: z.string().min(1),
  scopeInstanceId: Identity.optional(), fixtureId: Identity.optional(), checkInstanceId: Identity.optional(), groupInstanceId: Identity.optional(), operationId: Identity.optional(),
}).strict();
export type ExecutionDiagnostic = z.infer<typeof ExecutionDiagnostic>;
export function sameCheckInstance(a: CheckInstance, b: CheckInstance): boolean {
  return a.attemptId === b.attemptId && a.generation === b.generation && a.checkInstanceId === b.checkInstanceId &&
    a.checkId === b.checkId && a.groupId === b.groupId && a.occurrence === b.occurrence &&
    a.scopeInstanceIds.length === b.scopeInstanceIds.length && a.scopeInstanceIds.every(id => b.scopeInstanceIds.includes(id));
}
/** Control MUST derive this denominator from frozen SQLite/ledger facts at integration; this schema cannot prove its origin. */
export const ExpectedCaseChecks = z.object({
  schemaVersion: z.literal(2), caseId: Identity, caseVersionId: Identity, attemptId: Identity, generation: z.number().int().positive(),
  expectedCheckInstances: z.array(CheckInstance),
}).strict().superRefine((v, ctx) => validateExpectedInstances(v, ctx));
export type ExpectedCaseChecks = z.infer<typeof ExpectedCaseChecks>;
export const CheckResult = CheckInstance.safeExtend({
  checkKind: CheckKind, expectedVersionId: Identity, expectationHash: Hash,
  requiredEvidenceKinds: z.array(EvidenceKind).min(1), verdict: z.enum(['passed', 'failed', 'blocked', 'uncertain', 'cancelled']),
  evidenceStatus: z.enum(['complete', 'partial', 'missing']), evidence: z.array(EvidenceRef),
  matchers: z.array(z.object({ id: Identity, operator: z.string().min(1), operatorVersion: z.string().min(1), normalizerVersion: z.string().min(1), verdict: z.enum(['passed', 'failed', 'uncertain']), actual: JsonValue.optional() }).strict()),
  reason: z.string().min(1).optional(),
}).superRefine((v, ctx) => {
  unique(v.matchers.map(m => m.id), ctx, 'executed matcher'); unique(v.evidence.map(e => e.evidenceId), ctx, 'evidence');
  if (v.evidence.some(e => e.attemptId !== v.attemptId || e.generation !== v.generation)) issue(ctx, 'Evidence belongs to another Attempt/generation');
  const complete = v.evidenceStatus === 'complete' && !v.evidence.some(e => e.integrity !== 'complete' || e.kind === 'event_window' && !e.windowComplete) &&
    v.requiredEvidenceKinds.every(kind => v.evidence.some(e => e.kind === kind));
  const ui = v.evidence.filter(e => e.kind === 'ui_snapshot');
  // Global tree completeness is not evidence integrity. Device can prove a positive
  // match or a known mismatch on a partial tree; missing targets need relevant proof.
  if (v.verdict === 'passed' && (!v.matchers.length || v.matchers.some(m => m.verdict !== 'passed') || !complete ||
    v.checkKind === 'ui' && !ui.length || ui.some(e => evaluateUIConditionProof(e).status !== 'matched'))) issue(ctx, 'Pass requires executed matchers and complete typed evidence');
  if (v.checkKind === 'ui' && v.verdict === 'failed' && (!v.matchers.length || !v.matchers.some(m => m.verdict === 'failed') || v.matchers.some(m => m.verdict === 'uncertain') ||
    !complete || !ui.length || ui.some(e => evaluateUIConditionProof(e).status !== 'unmatched'))) issue(ctx, 'UI failure requires executed matchers and a known Device condition mismatch');
});
export type CheckResult = z.infer<typeof CheckResult>;

function factRecord(value: unknown): Record<string, unknown> { return value !== null && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {}; }
function factItems(value: unknown): unknown[] { return Array.isArray(value) ? value : []; }
/** A blocked/cancelled check with no matcher or capture was not executed; begin alone is not observation. */
export function checkWasExecuted(input: unknown): boolean {
  const c = factRecord(input);
  return c.verdict === 'passed' || c.verdict === 'failed' || c.verdict === 'uncertain' || factItems(c.matchers).length > 0 || factItems(c.evidence).length > 0;
}
/** Missing means uncollected OR lost; partial explicitly means attempted/collected but incomplete. */
export function checkHasUncertainty(input: unknown): boolean {
  const c = factRecord(input);
  return c.verdict === 'uncertain' || c.evidenceStatus === 'partial' || c.evidenceStatus === 'missing' && checkWasExecuted(c) ||
    factItems(c.matchers).some(m => factRecord(m).verdict === 'uncertain') || factItems(c.evidence).some(raw => {
      const e = factRecord(raw);
      return e.integrity === 'partial' || e.integrity === 'missing' || e.kind === 'event_window' && e.windowComplete === false ||
        e.kind === 'ui_snapshot' && knownUIEvidenceUncertainty(e);
    });
}
export const TraceRevisionRef = z.object({
  schemaVersion: z.literal(2), revisionId: Identity, artifact: ArtifactRef, caseVersionId: Identity, scopeId: Identity,
  helperGraphHash: Hash, checkGraphHash: Hash, fixtureGraphHash: Hash, parameterIdentityHash: Hash,
  sourceBuildHash: Hash, compatibilityHash: Hash, validatedByFactIds: z.array(Identity).min(1),
}).strict();
export const PublicationRef = z.object({
  schemaVersion: z.literal(2), publicationId: Identity, attemptId: Identity, generation: z.number().int().positive(),
  manifestHash: Hash, sealSequence: z.number().int().nonnegative().safe(), serverSequence: z.number().int().positive().safe(),
  dependencyStateHash: Hash, revisions: z.array(TraceRevisionRef).min(1),
}).strict();
export type TraceRevisionRef = z.infer<typeof TraceRevisionRef>;
export type PublicationRef = z.infer<typeof PublicationRef>;
/** These are references, not a publication command or a worker-provided eligibility flag. */
export const CaseResult = z.object({
  schemaVersion: z.literal(2), kind: z.enum(['regression', 'exploration']), caseId: Identity, caseVersionId: Identity, attemptId: Identity, generation: z.number().int().positive(),
  executionStatus: z.enum(['completed', 'failed', 'blocked', 'cancelled', 'unknown']),
  businessStatus: z.enum(['passed', 'failed', 'blocked', 'uncertain', 'cancelled', 'not_evaluated']),
  expectedCheckIds: z.array(Identity), expectedCheckInstances: z.array(CheckInstance), checks: z.array(CheckResult),
  evidenceStatus: z.enum(['complete', 'partial', 'missing']), cleanupStatus: z.enum(['confirmed', 'not_required', 'unresolved']),
  unknownOperationIds: z.array(Identity), publications: z.array(PublicationRef), errors: z.array(z.string()),
  diagnostics: z.array(ExecutionDiagnostic).optional(),
}).strict().superRefine((v, ctx) => {
  unique(v.expectedCheckIds, ctx, 'expected check'); validateExpectedInstances(v, ctx);
  unique(v.checks.map(c => c.checkInstanceId), ctx, 'result check instance');
  unique(v.checks.map(c => `${c.groupId}:${c.checkId}:${c.occurrence}`), ctx, 'result check occurrence');
  if (v.expectedCheckInstances.some(c => !v.expectedCheckIds.includes(c.checkId))) issue(ctx, 'Unexpected expected check template');
  if (v.checks.some(c => !v.expectedCheckInstances.some(expected => sameCheckInstance(c, expected)))) issue(ctx, 'Unexpected or mismatched check instance result');
  if (v.kind === 'exploration' && (v.businessStatus === 'passed' || v.publications.length)) issue(ctx, 'Exploration cannot pass regression or publish cache');
  if (v.businessStatus === 'passed' && (!v.expectedCheckIds.length || v.executionStatus !== 'completed' || v.evidenceStatus !== 'complete' || v.cleanupStatus === 'unresolved' || v.unknownOperationIds.length ||
    v.expectedCheckIds.some(id => !v.expectedCheckInstances.some(c => c.checkId === id)) ||
    v.expectedCheckInstances.some(expected => !v.checks.some(c => sameCheckInstance(c, expected) && c.verdict === 'passed')))) issue(ctx, 'Incomplete case cannot pass');
});
export type CaseResult = z.infer<typeof CaseResult>;

/** Metadata is resolved without importing the strategy module. */
export const StrategyRegistration = z.object({
  id: Identity, apiVersion: z.literal(2), module: ArtifactRef, implementationHash: Hash,
  usesModel: z.boolean(), requiredPorts: z.array(z.enum(['page', 'actions', 'model', 'budget', 'cancel'])), requiredCapabilities: z.array(Identity),
}).strict().superRefine((v, ctx) => {
  unique(v.requiredPorts, ctx, 'strategy port'); unique(v.requiredCapabilities, ctx, 'strategy capability');
  if (v.usesModel !== v.requiredPorts.includes('model')) issue(ctx, 'Model dependence must be declared by the required model port');
});
export type StrategyRegistration = z.infer<typeof StrategyRegistration>;
/** Supplied by a reviewed host registry, not inferred from a helper list or ready flag.
 * Product effective-graph registration/qualification is the 02c integration boundary. */
export const ExecutionGraphRegistration = z.object({
  registrationId: Identity, authority: z.enum(['control', 'test-host']), artifactGraphHash: Hash, effectiveGraphHash: Hash,
  requiredModelPaths: z.array(z.string().min(1)),
}).strict();
export type ExecutionGraphRegistration = z.infer<typeof ExecutionGraphRegistration>;
export const TraceDataPolicy = z.object({
  dependence: z.enum(['declared', 'unknown']), pathParameters: z.array(Identity),
  slots: z.array(z.object({ name: Identity, type: z.enum(['string', 'number', 'boolean']), sensitive: z.boolean() }).strict()),
}).strict().superRefine((v, ctx) => { unique(v.pathParameters, ctx, 'path parameter'); unique(v.slots.map(s => s.name), ctx, 'runtime slot'); });
export type TraceDataPolicy = z.infer<typeof TraceDataPolicy>;
export const TraceText = z.array(z.discriminatedUnion('kind', [
  z.object({ kind: z.literal('literal'), value: z.string().max(4096) }).strict(),
  z.object({ kind: z.literal('slot'), name: Identity }).strict(),
])).min(1).max(100);
export type TraceText = z.infer<typeof TraceText>;
const traceGuards = { before: z.array(UICondition).min(1).max(30), after: z.array(UICondition).min(1).max(30) };
export const TraceGuards = z.object(traceGuards).strict();
export type TraceGuards = z.infer<typeof TraceGuards>;
/** Scope entry/exit and observed step context are distinct immutable policies. */
export const TraceGuardPolicy = z.object({
  semantics: z.literal('scope-boundaries-v1'), scope: TraceGuards, steps: z.literal('observed-positive-v1'),
}).strict();
export type TraceGuardPolicy = z.infer<typeof TraceGuardPolicy>;
/** Strategy requests contain actions, not claimed observations or scope guards. */
export const TraceAction = z.discriminatedUnion('kind', [
  z.object({ kind: z.literal('tap'), selector: UICondition.shape.selector, timeoutMs: z.number().int().min(100).max(30000) }).strict(),
  z.object({ kind: z.literal('fill'), selector: UICondition.shape.selector, text: TraceText, timeoutMs: z.number().int().min(100).max(30000) }).strict(),
  z.object({ kind: z.literal('open_url'), url: TraceText }).strict(),
  z.object({ kind: z.literal('back') }).strict(),
  z.object({ kind: z.literal('wait'), condition: UICondition, timeoutMs: z.number().int().min(100).max(60000), stableMs: z.number().int().min(0).max(3000) }).strict(),
]);
export type TraceAction = z.infer<typeof TraceAction>;
/** Recorded per-step guards come from ACKed observations. No ref/ID/coordinates. */
export const TraceStep = z.discriminatedUnion('kind', [
  z.object({ ...traceGuards, kind: z.literal('tap'), selector: UICondition.shape.selector, timeoutMs: z.number().int().min(100).max(30000) }).strict(),
  z.object({ ...traceGuards, kind: z.literal('fill'), selector: UICondition.shape.selector, text: TraceText, timeoutMs: z.number().int().min(100).max(30000) }).strict(),
  z.object({ ...traceGuards, kind: z.literal('open_url'), url: TraceText }).strict(),
  z.object({ ...traceGuards, kind: z.literal('back') }).strict(),
  z.object({ ...traceGuards, kind: z.literal('wait'), condition: UICondition, timeoutMs: z.number().int().min(100).max(60000), stableMs: z.number().int().min(0).max(3000) }).strict(),
]);
export type TraceStep = z.infer<typeof TraceStep>;
export const TraceCompatibility = z.object({
  appId: z.string().min(1), platform: Platform, deviceProtocolVersion: z.number().int().positive(), actionVersion: z.literal('controlled-v2'),
  requiredCapabilities: z.array(Identity), geometry: z.object({ width: z.number().positive(), height: z.number().positive(), rotation: z.number().optional() }).strict(),
  builds: z.discriminatedUnion('policy', [z.object({ policy: z.literal('any') }).strict(), z.object({ policy: z.literal('exact'), hashes: z.array(Hash).min(1) }).strict()]),
}).strict().superRefine((v, ctx) => unique(v.requiredCapabilities, ctx, 'trace capability'));
export type TraceCompatibility = z.infer<typeof TraceCompatibility>;
export const TraceIdentity = z.object({
  caseId: Identity, caseVersionId: Identity, scopeId: Identity, scopeHash: Hash, bodyHash: Hash,
  helperGraphHash: Hash, checkGraphHash: Hash, fixtureGraphHash: Hash, parameterIdentityHash: Hash,
  strategyHash: Hash, executionGraphHash: Hash, dataPolicyHash: Hash, compatibilityHash: Hash, guardHash: Hash,
}).strict();
export type TraceIdentity = z.infer<typeof TraceIdentity>;
const traceOperationBinding = z.object({ operationId: Identity, inputHash: Hash, intentFactId: Identity, receiptFactId: Identity, sdkReceiptHash: Hash }).strict();
const traceSource = z.object({
  attemptId: Identity, generation: z.number().int().positive(), ownerId: Identity, scopeInstanceId: Identity, occurrence: z.number().int().positive(),
  bundleHash: Hash, manifestHash: Hash, sourceBuildHash: Hash, operations: z.array(traceOperationBinding).min(1),
}).strict();
export const TraceRevision = z.object({
  schemaVersion: z.literal(2), revisionId: Identity, identity: TraceIdentity, strategy: StrategyRegistration, graph: ExecutionGraphRegistration,
  maxWaitMs: z.number().int().min(100).max(60000), dataPolicy: TraceDataPolicy, compatibility: TraceCompatibility,
  steps: z.array(TraceStep).min(1).max(500),
  guardPolicy: TraceGuardPolicy,
  source: traceSource.extend({ boundaries: z.object({ entry: traceOperationBinding, exit: traceOperationBinding }).strict() }).strict(),
}).strict().superRefine((v, ctx) => {
  if (v.dataPolicy.dependence !== 'declared') issue(ctx, 'Unknown data dependence is not portable/cache eligible');
  if (v.source.operations.length !== v.steps.length) issue(ctx, 'Every template step must bind an actual acknowledged operation');
  unique(v.source.operations.map(o => o.operationId), ctx, 'trace operation');
  for (const step of v.steps) for (const part of step.kind === 'fill' ? step.text : step.kind === 'open_url' ? step.url : []) {
    if (part.kind === 'slot' && !v.dataPolicy.slots.some(s => s.name === part.name)) issue(ctx, 'Undeclared trace slot');
  }
});
export type TraceRevision = z.infer<typeof TraceRevision>;
export const TraceCandidateRef = z.object({
  schemaVersion: z.literal(2), candidateId: Identity, revisionId: Identity, artifact: ArtifactRef,
  attemptId: Identity, generation: z.number().int().positive(), scopeInstanceId: Identity, lookupKey: Hash,
}).strict();
export type TraceCandidateRef = z.infer<typeof TraceCandidateRef>;

const factBase = { schemaVersion: z.literal(2), factId: Identity, attemptId: Identity, generation: z.number().int().positive(), at: z.iso.datetime() };
export const AttemptFact = z.discriminatedUnion('kind', [
  z.object({ ...factBase, kind: z.literal('body.begin') }).strict(),
  z.object({ ...factBase, kind: z.literal('body.seal'), status: z.enum(['completed', 'failed', 'cancelled', 'unknown']), error: z.string().optional(), expectedCheckInstances: z.array(CheckInstance) }).strict(),
  z.object({ ...factBase, kind: z.literal('scope.begin'), scopeId: Identity, scopeInstanceId: Identity, execution: z.enum(['author', 'agent']), occurrence: z.number().int().positive(), parameterHash: Hash, requiredGroupIds: z.array(Identity), slotValues: z.record(z.string(), JsonValue) }).strict(),
  z.object({ ...factBase, kind: z.literal('scope.seal'), scopeInstanceId: Identity, status: z.enum(['completed', 'rejected', 'unknown']), operationIds: z.array(Identity) }).strict(),
  z.object({ ...factBase, kind: z.literal('operation.intent'), operationId: Identity, operationKind: z.enum(['device_action', 'model_request', 'read']), scopeInstanceId: Identity.optional(), inputHash: Hash,
    deviceRequest: z.object({ sessionId: Identity, method: z.enum(['snapshot', 'wait', 'batch', 'act']), input: JsonValue }).strict().optional(),
    groupInstanceId: Identity.optional(), checkInstanceId: Identity.optional(), fixtureId: Identity.optional(),
  }).strict(),
  z.object({ ...factBase, kind: z.literal('operation.receipt'), operationId: Identity, status: z.enum(['completed', 'rejected', 'unknown']), nativeReceiptId: Identity.optional(), sdkReceipt: JsonValue.optional(), observationId: Identity.optional(), modelUsage: ModelUsage.optional(), evidence: z.array(EvidenceRef) }).strict(),
  CheckGroupInstance.safeExtend({ ...factBase, kind: z.literal('group.begin') }),
  z.object({ ...factBase, kind: z.literal('group.seal'), groupInstanceId: Identity, status: z.enum(['completed', 'blocked', 'unknown']), checkInstanceIds: z.array(Identity) }).strict(),
  CheckInstance.safeExtend({ ...factBase, kind: z.literal('check.begin') }),
  z.object({ ...factBase, kind: z.literal('check.seal'), checkInstanceId: Identity, result: CheckResult }).strict().superRefine((v, ctx) => {
    if (v.result.checkInstanceId !== v.checkInstanceId || v.result.attemptId !== v.attemptId || v.result.generation !== v.generation) issue(ctx, 'Check seal/result instance identity mismatch');
  }),
  z.object({ ...factBase, kind: z.literal('fixture.begin'), fixtureId: Identity, resourceIds: z.array(Identity) }).strict(),
  z.object({ ...factBase, kind: z.literal('fixture.seal'), fixtureId: Identity, status: z.enum(['healthy', 'failed', 'unknown']), evidence: z.array(EvidenceRef) }).strict(),
  z.object({ ...factBase, kind: z.literal('fixture.prepare'), fixtureId: Identity, versionId: Identity, definitionHash: Hash, status: z.enum(['healthy', 'failed', 'unknown']) }).strict(),
  z.object({ ...factBase, kind: z.literal('fixture.health'), fixtureId: Identity, occurrence: z.number().int().positive(), status: z.enum(['healthy', 'failed', 'unknown']) }).strict(),
  z.object({ ...factBase, kind: z.literal('fixture.use'), fixtureId: Identity, useId: Identity, scopeInstanceId: Identity.optional(), groupInstanceId: Identity.optional() }).strict(),
  z.object({ ...factBase, kind: z.literal('fixture.teardown'), fixtureId: Identity, status: z.enum(['healthy', 'failed', 'unknown']), cleanupIds: z.array(Identity) }).strict(),
  ExecutionDiagnostic.safeExtend({ ...factBase, kind: z.literal('execution.error') }),
  z.object({ ...factBase, kind: z.literal('assertion.result'), assertionId: Identity, source: z.string().min(1), operator: z.literal('equals'), actual: JsonValue, expected: JsonValue, verdict: z.enum(['passed', 'failed']) }).strict(),
  z.object({ ...factBase, kind: z.literal('cleanup.intent'), permitId: Identity, cleanupId: Identity, resourceId: Identity, action: z.enum(['restore', 'revoke', 'release', 'observe']) }).strict(),
  z.object({ ...factBase, kind: z.literal('cleanup.receipt'), cleanupId: Identity, status: z.enum(['confirmed', 'failed', 'unknown']), evidence: z.array(EvidenceRef) }).strict(),
]);
export type AttemptFact = z.infer<typeof AttemptFact>;
export const FactReceipt = z.object({
  schemaVersion: z.literal(2), factId: Identity, attemptId: Identity, generation: z.number().int().positive(), payloadHash: Hash,
  serverSequence: z.number().int().positive().safe(), acknowledgedAt: z.iso.datetime(),
}).strict();
export type FactReceipt = z.infer<typeof FactReceipt>;
export const AttemptPhase = z.enum(['open', 'stopping', 'draining', 'sealed', 'terminal']);

function validateExpectedInstances(v: { attemptId: string; generation: number; expectedCheckInstances: CheckInstance[] }, ctx: z.RefinementCtx) {
  unique(v.expectedCheckInstances.map(c => c.checkInstanceId), ctx, 'expected check instance');
  unique(v.expectedCheckInstances.map(c => `${c.groupId}:${c.checkId}:${c.occurrence}`), ctx, 'expected check occurrence');
  if (v.expectedCheckInstances.some(c => c.attemptId !== v.attemptId || c.generation !== v.generation)) issue(ctx, 'Expected check instance belongs to another Attempt/generation');
}
function issue(ctx: z.RefinementCtx, message: string) { ctx.addIssue({ code: 'custom', message }); }
function unique(values: readonly string[], ctx: z.RefinementCtx, label: string) {
  if (new Set(values).size !== values.length) issue(ctx, `Duplicate ${label}`);
}
