import { canonicalJson, bytesHash, jsonHash, versionHash } from '@vela/wright';
export { canonicalJson, bytesHash, jsonHash, versionHash } from '@vela/wright';
import {
  CaseBundle, RequirementVersion, SuiteSnapshot,
  type CaseManifest, type SourceRef, type FrozenCheck, type AssetValidation as ContractAssetValidation,
} from '@vela/wright';
export { CaseBundle, CaseManifest, RequirementVersion, RequirementCoverageBinding, SuiteSnapshot } from '@vela/wright';

export function sourceKey(source: SourceRef, parameterHash?: string): string { return jsonHash({ source, parameterHash: parameterHash ?? null }); }
export type AssetFiles = ReadonlyMap<string, Uint8Array>;
export type AssetValidation = ContractAssetValidation;
export type AssetIssue = AssetValidation['issues'][number];
function initial(): AssetValidation {
  return { schemaVersion: 2, schemaValid: false, issues: [], conversion: 'unmapped', semantics: 'semantics_unknown', assertionHealth: 'pending_review', mapping: 'deferred', acceptance: 'not_run', capability: 'unknown', readiness: 'unknown', freezeable: false, runnable: false };
}
function add(v: AssetValidation, code: string, message: string, severity: 'error' | 'gap' = 'error') { v.issues.push({ code, message, severity }); }
function validateSourceSpan(v: AssetValidation, source: SourceRef, bytes: Uint8Array) {
  const lines = Buffer.from(bytes).toString('utf8').split('\n').length;
  if ((source.startLine ?? 1) > lines || (source.endLine ?? 1) > lines) add(v, 'SOURCE_SPAN_INVALID', `Source location lies outside frozen bytes: ${source.file}`);
}
export function requirementSources(requirement: RequirementVersion): SourceRef[] { return [requirement.source, ...requirement.clauses.map(c => c.source)]; }
export function caseSources(manifest: CaseManifest): SourceRef[] { return [manifest.source, ...manifest.checks.map(c => c.source)]; }

/** Pure: caller supplies actual bytes. Never reads paths, loads modules or collects tests. */
export function validateRequirement(input: unknown, files: AssetFiles): AssetValidation {
  const v = initial(), parsed = RequirementVersion.safeParse(input);
  if (!parsed.success) { add(v, 'SCHEMA_INVALID', parsed.error.message); return v; }
  const requirement = parsed.data;
  v.schemaValid = true; v.conversion = 'compiled'; v.semantics = requirement.semantics; v.assertionHealth = 'valid';
  if (versionHash(requirement) !== requirement.hash) add(v, 'REQUIREMENT_HASH_MISMATCH', 'Requirement metadata was altered');
  for (const source of requirementSources(requirement)) {
    const bytes = files.get(source.file);
    if (!bytes || bytesHash(bytes) !== source.fileHash) add(v, 'SOURCE_HASH_MISMATCH', `Missing or altered source: ${source.file}`);
    else validateSourceSpan(v, source, bytes);
  }
  if (requirement.semantics !== 'confirmed') add(v, 'SEMANTICS_UNKNOWN', requirement.gaps.join('; '), 'gap');
  v.freezeable = !v.issues.length;
  return v;
}
const evidenceByKind = { ui: 'ui_snapshot', network: 'network_flow', pb: 'pb_message', event: 'event_window', visual: 'visual_comparison' } as const;
const primitiveOperators = new Set(['equals', 'count', 'exists', 'absent', 'isNull', 'fieldSubset', 'ordered', 'deduplicated', 'noneInWindow', 'visualSimilarity']);
export function isVacuous(check: FrozenCheck): boolean {
  return ['fieldSubset'].includes(check.expectation.operator) &&
    (check.expectation.expected === null || typeof check.expectation.expected !== 'object' || Array.isArray(check.expectation.expected) || Object.keys(check.expectation.expected).length === 0);
}

export function validateBundle(input: unknown, requirements: readonly RequirementVersion[], files: AssetFiles, capabilities?: readonly string[], readiness: AssetValidation['readiness'] = 'unknown'): AssetValidation {
  const v = initial(), parsed = CaseBundle.safeParse(input);
  if (!parsed.success) { add(v, 'SCHEMA_INVALID', parsed.error.message); return v; }
  const bundle = parsed.data, m = bundle.manifest;
  v.schemaValid = true; v.conversion = m.migration.conversion; v.semantics = m.migration.semantics; v.assertionHealth = m.migration.assertionHealth; v.mapping = 'mapped';
  if (versionHash(bundle) !== bundle.hash) add(v, 'BUNDLE_HASH_MISMATCH', 'Bundle metadata was altered');
  if (jsonHash(m.parameters.values) !== m.parameters.hash) add(v, 'PARAMETER_HASH_MISMATCH', 'Parameter identity does not match its values');
  const expectedFiles = [{ path: bundle.manifestFile, artifact: bundle.manifestArtifact }, ...bundle.files];
  for (const file of expectedFiles) {
    const bytes = files.get(file.path);
    if (!bytes || bytes.byteLength !== file.artifact.size || bytesHash(bytes) !== file.artifact.hash) add(v, 'FILE_HASH_MISMATCH', `Missing or altered frozen file: ${file.path}`);
  }
  for (const name of files.keys()) if (!expectedFiles.some(f => f.path === name)) add(v, 'UNDECLARED_FILE', `Undeclared bundle file: ${name}`);
  const manifestBytes = files.get(bundle.manifestFile);
  if (manifestBytes) {
    try { if (canonicalJson(JSON.parse(Buffer.from(manifestBytes).toString('utf8'))) !== canonicalJson(m)) add(v, 'MANIFEST_MISMATCH', 'Manifest bytes differ from domain metadata'); }
    catch { add(v, 'MANIFEST_INVALID', 'Manifest file is not JSON data'); }
  }
  for (const source of caseSources(m)) {
    if (!bundle.files.some(f => f.role === 'source' && f.path === source.file && f.artifact.hash === source.fileHash)) add(v, 'SOURCE_HASH_MISMATCH', `Source is not frozen: ${source.file}`);
    const bytes = files.get(source.file); if (bytes) validateSourceSpan(v, source, bytes);
  }
  for (const fixture of m.fixtures) {
    const refs = fixture.files.map(file => bundle.files.find(f => f.path === file)?.artifact ?? null);
    if (jsonHash(refs) !== fixture.definitionHash) add(v, 'FIXTURE_HASH_MISMATCH', `Fixture graph was altered: ${fixture.id}`);
  }
  for (const ref of m.requirements) {
    const matches = requirements.filter(r => r.requirementId === ref.requirementId && r.versionId === ref.versionId);
    if (matches.length !== 1 || matches[0]!.hash !== ref.hash || versionHash(matches[0]!) !== ref.hash) { add(v, 'REQUIREMENT_REFERENCE_INVALID', `Missing, ambiguous or altered requirement: ${ref.requirementId}`); continue; }
    const r = matches[0]!;
    if (!r.applicability.some(a => a.platform === m.platform && a.parameterHash === m.parameters.hash)) add(v, 'REQUIREMENT_SCOPE_MISMATCH', `Requirement does not apply: ${r.requirementId}`);
    if (r.semantics !== 'confirmed') { v.semantics = 'semantics_unknown'; add(v, 'SEMANTICS_UNKNOWN', `Requirement semantics unknown: ${r.requirementId}`, 'gap'); }
    for (const clauseId of ref.clauseIds) if (!r.clauses.some(c => c.id === clauseId)) add(v, 'REQUIREMENT_CLAUSE_UNKNOWN', `Unknown clause: ${clauseId}`);
  }
  for (const binding of m.coverage) {
    const r = requirements.find(r => r.requirementId === binding.requirementId && r.versionId === binding.requirementVersionId);
    const clause = r?.clauses.find(c => c.id === binding.clauseId), check = m.checks.find(c => c.id === binding.checkId);
    if (!clause || canonicalJson(clause.source) !== canonicalJson(binding.requirementSource)) add(v, 'REQUIREMENT_SOURCE_MISMATCH', `Wrong coverage source: ${binding.clauseId}`);
    if (!check || canonicalJson(check.source) !== canonicalJson(binding.checkSource)) add(v, 'CHECK_SOURCE_MISMATCH', `Wrong check source: ${binding.checkId}`);
  }
  for (const check of m.checks) {
    if (check.oracle && !bundle.files.some(f => ['body', 'helper'].includes(f.role) && f.artifact.hash === check.oracle!.implementationHash)) add(v, 'ORACLE_HASH_MISMATCH', `Custom oracle implementation is not frozen: ${check.id}`);
    if (check.kind !== 'custom' && !check.expectation.requiredEvidenceKinds.includes(evidenceByKind[check.kind])) add(v, 'EVIDENCE_KIND_MISMATCH', `Wrong evidence type: ${check.id}`);
    if (check.semantics !== 'confirmed' || check.equivalence === 'unresolved') { v.semantics = 'semantics_unknown'; add(v, 'SEMANTICS_UNKNOWN', `Unconfirmed check/equivalence: ${check.id}`, 'gap'); }
    if (isVacuous(check)) { v.assertionHealth = 'vacuous_assertion'; add(v, 'VACUOUS_ASSERTION', `Empty/invalid field subset: ${check.id}`, 'gap'); }
    else if (check.assertionHealth !== 'valid') { if (v.assertionHealth !== 'vacuous_assertion') v.assertionHealth = check.assertionHealth; add(v, 'ASSERTION_REVIEW_REQUIRED', check.id, 'gap'); }
    if (check.kind !== 'custom' && !primitiveOperators.has(check.expectation.operator)) { v.conversion = 'needs_adapter'; add(v, 'OPERATOR_UNSUPPORTED', check.expectation.operator, 'gap'); }
  }
  if (m.migration.conversion !== 'compiled') add(v, 'CONVERSION_INCOMPLETE', m.migration.gaps.join('; '), 'gap');
  if (m.migration.semantics !== 'confirmed') add(v, 'SEMANTICS_UNKNOWN', m.migration.gaps.join('; '), 'gap');
  if (m.migration.assertionHealth !== 'valid') add(v, 'ASSERTION_REVIEW_REQUIRED', m.migration.gaps.join('; '), 'gap');
  // Static capabilities do not certify live device/build/account readiness or runtime acceptance.
  v.readiness = readiness;
  const needed = [...m.requiredCapabilities, ...m.fixtures.flatMap(f => f.requiredCapabilities)];
  if (capabilities !== undefined) {
    const missing = needed.filter(c => !capabilities.includes(c));
    v.capability = missing.length ? 'unsupported' : 'supported';
    if (missing.length) add(v, 'CAPABILITY_MISSING', missing.join(', '), 'gap');
  }
  // Freezing establishes an immutable executable asset, not device readiness or runtime acceptance.
  v.freezeable = !v.issues.some(i => i.severity === 'error' || i.code !== 'CAPABILITY_MISSING' && m.kind === 'regression');
  v.runnable = v.freezeable && v.capability === 'supported' && v.readiness === 'ready';
  return v;
}

/** Full clause denominator within the explicit execution domain; never edits global requirement applicability. */
export function validateSuiteCoverage(snapshot: SuiteSnapshot): AssetIssue[] {
  const issues: AssetIssue[] = [], addIssue = (message: string, code = 'SUITE_COVERAGE_INVALID') => issues.push({ code, message, severity: 'error' as const });
  const selected = snapshot.executionApplicability;
  if (versionHash(snapshot) !== snapshot.hash) addIssue('Snapshot hash mismatch');
  for (const b of snapshot.bundles) if (b.manifest.platform !== selected.platform || !selected.parameterHashes.includes(b.manifest.parameters.hash)) addIssue(`Bundle outside selected execution domain: ${b.caseId}`, 'SUITE_APPLICABILITY_INVALID');
  if (snapshot.kind === 'regression') for (const hash of selected.parameterHashes) {
    if (!snapshot.requirements.some(r => r.applicability.some(a => a.platform === selected.platform && a.parameterHash === hash))) addIssue(`Selected execution domain has no requirement obligations: ${selected.platform}/${hash}`, 'SUITE_APPLICABILITY_INVALID');
  }
  for (const r of snapshot.requirements) for (const a of r.applicability.filter(a => a.platform === selected.platform && selected.parameterHashes.includes(a.parameterHash))) for (const clause of r.clauses) {
    if (!snapshot.bundles.some(b => b.manifest.coverage.some(c => c.requirementId === r.requirementId && c.requirementVersionId === r.versionId && c.clauseId === clause.id && c.platform === a.platform && c.parameterHash === a.parameterHash))) addIssue(`Missing obligation: ${r.requirementId}/${clause.id}/${a.platform}/${a.parameterHash}`);
  }
  for (const bundle of snapshot.bundles) for (const ref of bundle.manifest.requirements) {
    if (!snapshot.requirements.some(r => r.requirementId === ref.requirementId && r.versionId === ref.versionId && r.hash === ref.hash)) addIssue(`Unfrozen requirement: ${ref.requirementId}`);
  }
  return issues;
}
export class AssetError extends Error {
  constructor(readonly code: string, message: string) { super(message); this.name = 'AssetError'; }
}
export function requireValid(validation: AssetValidation) {
  const errors = validation.issues.filter(i => i.severity === 'error');
  if (errors.length) throw new AssetError(errors[0]!.code, errors.map(i => i.message).join('; '));
}
