import { z } from 'zod';
import { SelectorSchema, evaluateCondition, type ConditionEvaluation } from '@vela/device/selectors';

/** A frozen UI expectation uses the existing selector JSON and expected state, not another native oracle. */
export const UICondition = z.object({
  selector: SelectorSchema, state: z.enum(['visible', 'absent', 'enabled', 'disabled', 'checked', 'unchecked', 'actionable']),
}).strict();
export type UICondition = z.infer<typeof UICondition>;
export const NativeAbsenceProof = z.object({
  selector: SelectorSchema, source: z.enum(['xctest-native-query', 'uitest-native-query']),
}).strict();

// Only the immutable inputs consumed by Device's pure condition/selector/geometry authority.
// This is not a second Device Observation transport. Do not omit ancestors, occluders or
// collection counters and then claim full geometry/absence; retain the actual capture inputs.
const conditionElement = z.object({
  id: z.string().min(1), text: z.string(), description: z.string(), resourceId: z.string(), className: z.string(),
  clickable: z.boolean(), bounds: z.tuple([z.number(), z.number(), z.number(), z.number()]),
  parentId: z.string().optional(), role: z.string().optional(), enabled: z.boolean().optional(), visible: z.boolean().optional(),
  checked: z.boolean().optional(), scrollable: z.boolean().optional(), windowId: z.number().optional(),
  windowType: z.number().optional(), windowLayer: z.number().optional(), zIndex: z.number().optional(), drawingOrder: z.number().optional(),
}).strict();
export const UIConditionObservation = z.object({
  elements: z.array(conditionElement), width: z.number().positive(), height: z.number().positive(),
  visibilityModel: z.enum(['per-node', 'ancestor-clipped']).optional(), treeError: z.string().min(1).optional(),
  omittedElements: z.number().int().nonnegative(), filteredElements: z.number().int().nonnegative(),
}).strict().superRefine((v, ctx) => {
  if (new Set(v.elements.map(e => e.id)).size !== v.elements.length) ctx.addIssue({ code: 'custom', message: 'Duplicate UI element identity' });
});
export const UIConditionProof = z.object({
  condition: UICondition, observation: UIConditionObservation, treeComplete: z.boolean(), absenceProof: NativeAbsenceProof.optional(),
}).strict().superRefine((v, ctx) => {
  if (v.absenceProof && !sameUIConditionSelector(v.absenceProof.selector, v.condition.selector)) ctx.addIssue({ code: 'custom', message: 'Native absence proof must bind the exact condition selector' });
});
export type UIConditionProof = z.infer<typeof UIConditionProof>;

/** SelectorSchema's normalized ordering is also the exact binding used by Device.evaluateCondition. */
export function sameUIConditionSelector(a: unknown, b: unknown): boolean {
  const left = SelectorSchema.safeParse(a), right = SelectorSchema.safeParse(b);
  return left.success && right.success && JSON.stringify(left.data) === JSON.stringify(right.data);
}
export function evaluateUIConditionProof(proof: UIConditionProof): ConditionEvaluation {
  try {
    return evaluateCondition({ ...proof.observation, treeComplete: proof.treeComplete, ...(proof.absenceProof ? { absenceProof: proof.absenceProof } : {}) }, proof.condition);
  } catch {
    // Device throws for some ambiguous selector scopes. Neither an exception nor an
    // incomplete/ambiguous observation can establish a settled UI verdict.
    return { status: 'inconclusive', reason: 'selector_evaluation_rejected' };
  }
}

/** Recognizable observation uncertainty survives unrelated malformed report fields. */
export function knownUIEvidenceUncertainty(input: unknown): boolean {
  if (!input || typeof input !== 'object' || Array.isArray(input)) return false;
  const v = input as Record<string, unknown>;
  const condition = UICondition.safeParse(v.condition), observation = UIConditionObservation.safeParse(v.observation);
  if (!condition.success || !observation.success || typeof v.treeComplete !== 'boolean') return false;
  const native = NativeAbsenceProof.safeParse(v.absenceProof);
  // An arbitrary/wrong-selector proof is not authority. Evaluate recognizable inputs
  // without it; target-missing on an incomplete tree remains uncertain, not a pass.
  const proof = native.success && sameUIConditionSelector(native.data.selector, condition.data.selector) ? native.data : undefined;
  const result = evaluateUIConditionProof({ condition: condition.data, observation: observation.data, treeComplete: v.treeComplete, ...(proof ? { absenceProof: proof } : {}) });
  return result.status === 'inconclusive' || result.status === 'ambiguous';
}
