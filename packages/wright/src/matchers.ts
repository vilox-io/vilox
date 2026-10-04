import { UICondition, evaluateUIConditionProof, sameUIConditionSelector, type FrozenCheck, type CheckResult, type EvidenceRef } from './contract.js';
import type { Json, OracleRegistration } from './ports.js';
import { canonicalJson, immutable, jsonHash } from './identity.js';
import { ExecutionFault } from './runtime-fault.js';

export interface EvidenceValue {
  readonly value: Json;
  readonly evidence: readonly EvidenceRef[];
}
export interface MatcherOptions { operator?: string; operatorVersion?: string; normalizerVersion?: string }
export type MatcherResult = CheckResult['matchers'][number];
export interface RegisteredMatchers {
  toEqual(id: string, expected: Json, options?: MatcherOptions): boolean;
  toHaveCount(id: string, expected: number, options?: MatcherOptions): boolean;
  ui(id: string, condition?: { selector: unknown; state: unknown }, options?: MatcherOptions): boolean;
  oracle(id: string, expected: Json, options?: MatcherOptions): Promise<boolean>;
}
function sourceBindings(check: FrozenCheck): Record<string, unknown> {
  const selector = check.expectation.selector;
  return selector && typeof selector === 'object' && !Array.isArray(selector) ? selector : {};
}
/** Versioned schema/baseline/config selection is part of the frozen source, not
 * a capture callback's choice. Native/network adapter trust remains a host port. */
export function matchesFrozenEvidenceSource(check: FrozenCheck, ref: EvidenceRef): boolean {
  const source = sourceBindings(check);
  if (ref.kind === 'pb_message') return source.schemaHash === ref.schemaHash;
  if (ref.kind === 'visual_comparison') return source.baselineHash === ref.baselineHash && source.configHash === ref.configHash;
  if (ref.kind === 'event_window') return ref.filterHash === jsonHash(check.expectation.selector);
  if (ref.kind === 'ui_snapshot') {
    const condition = UICondition.safeParse({ selector: check.expectation.selector, state: check.expectation.expected });
    return condition.success && ref.condition.state === condition.data.state && sameUIConditionSelector(ref.condition.selector, condition.data.selector);
  }
  return true;
}
export function supportsCheck(check: FrozenCheck, oracles: readonly OracleRegistration[]): boolean {
  const source = sourceBindings(check), hash = (value: unknown) => typeof value === 'string' && /^[a-f0-9]{64}$/.test(value);
  if (check.expectation.requiredEvidenceKinds.includes('pb_message') && !hash(source.schemaHash) || check.expectation.requiredEvidenceKinds.includes('visual_comparison') && (!hash(source.baselineHash) || !hash(source.configHash))) return false;
  if (check.kind === 'ui' && !UICondition.safeParse({ selector: check.expectation.selector, state: check.expectation.expected }).success) return false;
  if (check.oracle) return oracles.some(o => o.id === check.oracle!.id && o.versionId === check.oracle!.versionId && o.implementationHash === check.oracle!.implementationHash);
  const e = check.expectation;
  if (e.normalizerVersion !== 'identity-v1') return false;
  if (check.kind === 'ui') return ['exists', 'absent', 'ui.condition'].includes(e.operator) && e.operatorVersion === 'device-condition-v1' &&
    (e.operator === 'ui.condition' || (e.expected === 'absent' ? e.operator === 'absent' : e.operator === 'exists'));
  return e.operator === 'equals' && e.operatorVersion === 'equals-v1' || e.operator === 'count' && e.operatorVersion === 'count-v1' && Number.isSafeInteger(e.expected) && (e.expected as number) >= 0;
}
/** All calls go through this object; callbacks themselves are not check truth. */
export function registeredMatchers(input: {
  check: FrozenCheck; evidence: EvidenceValue; signal: AbortSignal; oracles: readonly OracleRegistration[];
  guard(): void; reject(error: ExecutionFault): never; record(result: MatcherResult): void; task<T>(body: () => Promise<T>): Promise<T>;
}): RegisteredMatchers {
  const { check, evidence } = input, frozen = check.expectation;
  const validate = (id: string, operator: string, expected: Json, options: MatcherOptions = {}) => {
    input.guard();
    let sameExpected = false;
    try { sameExpected = canonicalJson(expected) === canonicalJson(frozen.expected); }
    catch { input.reject(new ExecutionFault('contract', 'Matcher expected value must be canonical JSON')); }
    if (!check.matcherIds.includes(id) || operator !== frozen.operator || (options.operator ?? operator) !== frozen.operator ||
      (options.operatorVersion ?? frozen.operatorVersion) !== frozen.operatorVersion || (options.normalizerVersion ?? frozen.normalizerVersion) !== frozen.normalizerVersion || !sameExpected) {
      input.reject(new ExecutionFault('contract', 'Matcher ID/operator/normalizer/expected does not match the frozen contract'));
    }
    if (!supportsCheck(check, input.oracles)) input.reject(new ExecutionFault('unsupported', 'No registered implementation for this frozen operator/oracle'));
  };
  const record = (id: string, verdict: MatcherResult['verdict'], actual?: Json) => {
    input.guard();
    input.record(immutable({ id, operator: frozen.operator, operatorVersion: frozen.operatorVersion, normalizerVersion: frozen.normalizerVersion, verdict, ...(actual === undefined ? {} : { actual }) }));
    return verdict === 'passed';
  };
  return Object.freeze({
    toEqual(id: string, expected: Json, options?: MatcherOptions) {
      validate(id, 'equals', expected, options);
      if (check.oracle) input.reject(new ExecutionFault('contract', 'A frozen oracle cannot be replaced by a standard matcher'));
      return record(id, canonicalJson(evidence.value) === canonicalJson(expected) ? 'passed' : 'failed', evidence.value);
    },
    toHaveCount(id: string, expected: number, options?: MatcherOptions) {
      validate(id, 'count', expected, options);
      if (check.oracle || !Array.isArray(evidence.value)) input.reject(new ExecutionFault('contract', 'Count requires the current selected collection and the frozen count operator'));
      return record(id, evidence.value.length === expected ? 'passed' : 'failed', evidence.value.length);
    },
    ui(id: string, condition?: { selector: unknown; state: unknown }, options?: MatcherOptions) {
      const expected = UICondition.parse({ selector: frozen.selector, state: frozen.expected });
      if (condition && (condition.state !== expected.state || !sameUIConditionSelector(condition.selector, expected.selector))) input.reject(new ExecutionFault('contract', 'A stronger/weaker/different UI condition cannot replace the frozen predicate'));
      validate(id, frozen.operator, expected.state, options);
      if (check.kind !== 'ui' || check.oracle) input.reject(new ExecutionFault('contract', 'UI matcher requires the frozen Device condition check'));
      const captures = evidence.evidence.filter(e => e.kind === 'ui_snapshot');
      if (!captures.length) input.reject(new ExecutionFault('evidence', 'UI matcher requires current UI evidence'));
      const evaluations = captures.map(e => evaluateUIConditionProof(e));
      const verdict = evaluations.every(e => e.status === 'matched') ? 'passed' : evaluations.every(e => e.status === 'unmatched') ? 'failed' : 'uncertain';
      return record(id, verdict, evaluations.map(e => ({ status: e.status, reason: e.reason })));
    },
    oracle(id: string, expected: Json, options?: MatcherOptions) {
      return input.task(async () => {
        validate(id, frozen.operator, expected, options);
        if (!check.oracle) input.reject(new ExecutionFault('contract', 'No frozen custom oracle'));
        const oracle = input.oracles.find(o => o.id === check.oracle!.id && o.versionId === check.oracle!.versionId && o.implementationHash === check.oracle!.implementationHash)!;
        const result = await oracle.evaluate({ check, expected, value: evidence.value, evidence: evidence.evidence }, input.signal);
        if (!['passed', 'failed', 'uncertain'].includes(result.verdict)) input.reject(new ExecutionFault('contract', 'Invalid oracle verdict'));
        return record(id, result.verdict, result.actual);
      });
    },
  });
}
