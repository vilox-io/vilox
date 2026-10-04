import { AttemptFact, FactReceipt, CheckResult, checkHasUncertainty, sameCheckInstance, type CaseManifest, type CheckInstance } from './contract.js';
import { matchesFrozenEvidenceSource } from './matchers.js';
import { deriveCheckObligations } from './obligations.js';
import { canonicalJson, immutable, jsonHash } from './identity.js';
import type { AttemptCloseReceipt, AttemptGrant } from './ports.js';

export interface AcknowledgedFact { fact: AttemptFact; receipt: FactReceipt }
export interface EligibleScopeProposal {
  scopeId: string; scopeInstanceId: string; occurrence: number; attemptId: string; generation: number;
  parameterHash: string; validatedByFactIds: readonly string[]; dependencyStateHash: string;
}
export interface ScopeEligibilityDecision { scopeInstanceId: string; reasons: readonly string[]; proposal?: EligibleScopeProposal }
export interface EligibilityInput {
  manifest: CaseManifest; grant: AttemptGrant; facts: readonly AcknowledgedFact[];
  close: AttemptCloseReceipt | undefined; cancelRequested: boolean; pendingOperationIds: readonly string[];
}
/** Qualification is a full-graph/fact projection, not the Case verdict and not a
 * caller's `eligible` bit. Control must reread its own acknowledged facts/owner/close.
 */
export function evaluateScopeEligibility(input: EligibilityInput): readonly ScopeEligibilityDecision[] {
  const { manifest: m, grant } = input, invalid: string[] = [];
  const acknowledged: AttemptFact[] = [];
  const sequences = new Set<number>(), ids = new Set<string>();
  for (const entry of input.facts) {
    const f = AttemptFact.safeParse(entry.fact), r = FactReceipt.safeParse(entry.receipt);
    if (!f.success || !r.success || f.data.attemptId !== grant.attemptId || f.data.generation !== grant.generation ||
      r.data.factId !== f.data.factId || r.data.attemptId !== f.data.attemptId || r.data.generation !== f.data.generation || r.data.payloadHash !== jsonHash(f.data) || sequences.has(r.data.serverSequence) || ids.has(f.data.factId)) { invalid.push('invalid_acknowledged_fact'); continue; }
    sequences.add(r.data.serverSequence); ids.add(f.data.factId); acknowledged.push(f.data);
  }
  const global = new Set(invalid);
  const close = input.close;
  if (!close || close.attemptId !== grant.attemptId || close.generation !== grant.generation || close.ownerId !== grant.ownerId || close.phase !== 'sealed' || close.sealSequence !== Math.max(0, ...sequences)) global.add('owner_or_close_unconfirmed');
  if (close && (!Array.isArray(close.unresolvedFactIds) || close.unresolvedFactIds.length)) global.add('unresolved_settlement');
  if (input.cancelRequested) global.add('cancelled');
  if (input.pendingOperationIds.length) global.add('pending_owned_operations');
  const body = acknowledged.find(f => f.kind === 'body.seal');
  if (!body) global.add('body_not_sealed');
  else if (body.kind === 'body.seal' && (body.status === 'unknown' || body.status === 'cancelled')) global.add('body_not_settled');
  const errors = acknowledged.filter((f): f is Extract<AttemptFact, { kind: 'execution.error' }> => f.kind === 'execution.error');
  for (const e of errors) if (['unclassified', 'contract', 'evidence', 'recorder', 'late_registration', 'deadline', 'cancel'].includes(e.classification) || e.classification === 'pending_work' && !e.scopeInstanceId) global.add(e.classification);
  const intents = acknowledged.filter((f): f is Extract<AttemptFact, { kind: 'operation.intent' }> => f.kind === 'operation.intent');
  const receipts = acknowledged.filter((f): f is Extract<AttemptFact, { kind: 'operation.receipt' }> => f.kind === 'operation.receipt');
  for (const intent of intents) {
    const receipt = receipts.find(r => r.operationId === intent.operationId);
    if (!receipt || receipt.status === 'unknown') global.add('unknown_operation');
    if (intent.operationKind === 'device_action' && receipt?.status === 'completed' && !receipt.nativeReceiptId) global.add('native_receipt_missing');
  }
  const cleanupIntents = acknowledged.filter((f): f is Extract<AttemptFact, { kind: 'cleanup.intent' }> => f.kind === 'cleanup.intent');
  const cleanupReceipts = acknowledged.filter((f): f is Extract<AttemptFact, { kind: 'cleanup.receipt' }> => f.kind === 'cleanup.receipt');
  if (cleanupIntents.some(i => !cleanupReceipts.some(r => r.cleanupId === i.cleanupId && r.status === 'confirmed')) ||
    acknowledged.some(f => f.kind === 'fixture.begin' && f.resourceIds.length && (!acknowledged.some(s => s.kind === 'fixture.seal' && s.fixtureId === f.fixtureId && s.status === 'healthy') ||
      f.resourceIds.some(id => !cleanupIntents.some(i => i.resourceId === id && cleanupReceipts.some(r => r.cleanupId === i.cleanupId && r.status === 'confirmed')))))) global.add('cleanup_unconfirmed');
  const obligations = deriveCheckObligations(m, grant.attemptId, grant.generation, acknowledged);
  const scopes = acknowledged.filter((f): f is Extract<AttemptFact, { kind: 'scope.begin' }> => f.kind === 'scope.begin');
  return immutable(scopes.map(scope => {
    const reasons = new Set(global), template = m.scopes.find(s => s.id === scope.scopeId);
    if (!template?.cacheable) reasons.add('not_cacheable');
    if (scope.parameterHash !== m.parameters.hash) reasons.add('parameter_identity_mismatch');
    const seal = acknowledged.find(f => f.kind === 'scope.seal' && f.scopeInstanceId === scope.scopeInstanceId);
    if (!seal || seal.kind !== 'scope.seal' || seal.status !== 'completed') reasons.add('scope_not_completed');
    const operations = intents.filter(f => f.scopeInstanceId === scope.scopeInstanceId);
    if (operations.some(i => !receipts.some(r => r.operationId === i.operationId && r.status === 'completed'))) reasons.add('scope_operation_not_completed');
    if (seal?.kind === 'scope.seal' && (seal.operationIds.length !== operations.length || operations.some(i => !seal.operationIds.includes(i.operationId)))) reasons.add('scope_operation_set_mismatch');
    if (errors.some(e => e.classification === 'pending_work' && e.scopeInstanceId === scope.scopeInstanceId)) reasons.add('scope_returned_with_pending_work');
    const expected = obligations.expectedCheckInstances.filter(c => c.scopeInstanceIds.includes(scope.scopeInstanceId));
    if (!expected.length) reasons.add('no_required_checks');
    if (obligations.missing.some(o => o.scopeInstanceIds.includes(scope.scopeInstanceId))) reasons.add('missing_required_group');
    const validatingFacts: string[] = [];
    const qualifies = (instance: CheckInstance) => {
      const fact = acknowledged.find(f => f.kind === 'check.seal' && f.checkInstanceId === instance.checkInstanceId);
      if (!fact || fact.kind !== 'check.seal') return false;
      const parsed = CheckResult.safeParse(fact.result), frozen = m.checks.find(c => c.id === instance.checkId);
      if (!parsed.success || !frozen || !sameCheckInstance(parsed.data, instance)) return false;
      const c = parsed.data, e = frozen.expectation;
      const all = c.verdict === 'passed' && !checkHasUncertainty(c) && frozen.semantics === 'confirmed' && frozen.assertionHealth === 'valid' && frozen.equivalence !== 'unresolved' &&
        c.checkKind === frozen.kind && c.expectationHash === jsonHash(e) && c.expectedVersionId === e.versionId && canonicalJson([...c.requiredEvidenceKinds].sort()) === canonicalJson([...e.requiredEvidenceKinds].sort()) &&
        c.matchers.length === frozen.matcherIds.length && frozen.matcherIds.every(id => c.matchers.some(matcher => matcher.id === id && matcher.verdict === 'passed' && matcher.operator === e.operator && matcher.operatorVersion === e.operatorVersion && matcher.normalizerVersion === e.normalizerVersion)) &&
        c.evidence.every(ref => matchesFrozenEvidenceSource(frozen, ref) && ref.provenance && ref.provenance.checkInstanceId === c.checkInstanceId && ref.provenance.parameterHash === m.parameters.hash &&
          canonicalJson([...ref.provenance.scopeInstanceIds].sort()) === canonicalJson([...instance.scopeInstanceIds].sort()) &&
          receipts.some(r => r.operationId === ref.provenance!.operationId && r.evidence.some(evidence => canonicalJson(evidence) === canonicalJson(ref))));
      if (all) validatingFacts.push(fact.factId);
      return all;
    };
    if (expected.some(c => !qualifies(c))) reasons.add('required_checks_not_qualified');
    const groupIds = m.groups.filter(g => g.scopeIds.includes(scope.scopeId)).map(g => g.id);
    const relatedGroups = acknowledged.filter((f): f is Extract<AttemptFact, { kind: 'group.begin' }> => f.kind === 'group.begin' && f.scopeInstanceIds.includes(scope.scopeInstanceId));
    if (groupIds.some(id => !relatedGroups.some(g => g.groupId === id))) reasons.add('missing_required_group');
    if (relatedGroups.some(g => !acknowledged.some(f => f.kind === 'group.seal' && f.groupInstanceId === g.groupInstanceId && f.status === 'completed'))) reasons.add('group_not_settled');
    const dependencies = new Set([...(template?.fixtureIds ?? []), ...m.groups.filter(g => groupIds.includes(g.id)).flatMap(g => g.fixtureIds)]);
    for (const f of acknowledged) if (f.kind === 'fixture.use' && (f.scopeInstanceId === scope.scopeInstanceId || relatedGroups.some(g => g.groupInstanceId === f.groupInstanceId))) dependencies.add(f.fixtureId);
    for (const id of dependencies) {
      const stages = acknowledged.filter(f => 'fixtureId' in f && f.fixtureId === id);
      if (!stages.some(f => f.kind === 'fixture.seal' && f.status === 'healthy') || !stages.some(f => f.kind === 'fixture.prepare' && f.status === 'healthy') || stages.some(f => 'status' in f && f.status !== 'healthy')) reasons.add(`fixture_not_healthy:${id}`);
    }
    const decision: ScopeEligibilityDecision = { scopeInstanceId: scope.scopeInstanceId, reasons: [...reasons].sort() };
    if (!reasons.size) decision.proposal = immutable({ scopeId: scope.scopeId, scopeInstanceId: scope.scopeInstanceId, occurrence: scope.occurrence, attemptId: grant.attemptId, generation: grant.generation,
      parameterHash: m.parameters.hash, validatedByFactIds: validatingFacts.sort(), dependencyStateHash: jsonHash({ scope, expected, dependencies: [...dependencies].sort(), facts: acknowledged, close }) });
    return decision;
  }));
}
