import type {Element, Observation} from './contracts.js';
import {selectElements, actionable, SelectorScopeMissingError, SelectorSchema, type Selector} from './locator.js';

export type ConditionState = 'visible' | 'absent' | 'enabled' | 'disabled' | 'checked' | 'unchecked' | 'actionable';
export type ConditionObservation = Pick<Observation, 'elements' | 'width' | 'height' | 'treeComplete' | 'treeError' | 'visibilityModel' | 'absenceProof'> & {omittedElements?: number; filteredElements?: number};
export interface ConditionEvaluation {
  status: 'matched' | 'unmatched' | 'inconclusive' | 'ambiguous';
  reason: string;
  target?: Element;
  key?: string;
}

/** One state interpretation for runtime waits and independent test verdicts. No IO or retries. */
export function evaluateCondition(observation: ConditionObservation, condition: {selector: Selector; state: ConditionState}): ConditionEvaluation {
  if (observation.treeError) return {status: 'inconclusive', reason: 'tree_unavailable'};
  let targets: Element[];
  try { targets = selectElements(observation.elements, condition.selector); }
  catch (error) {
    if (error instanceof SelectorScopeMissingError) return {status: 'inconclusive', reason: 'scope_missing'};
    throw error;
  }
  if (targets.length > 1) return {status: 'ambiguous', reason: 'multiple_targets'};
  const target = targets[0];
  const complete = observation.treeComplete === true && (observation.omittedElements ?? 0) === 0 && (observation.filteredElements ?? 0) === 0;
  if (condition.state === 'absent') {
    if (target) return {status: 'unmatched', reason: 'target_present', target};
    const proved=['xctest-native-query','uitest-native-query'].includes(observation.absenceProof?.source??'')&&JSON.stringify(SelectorSchema.parse(observation.absenceProof!.selector))===JSON.stringify(SelectorSchema.parse(condition.selector));
    return complete||proved ? {status: 'matched', reason: 'target_absent', key: 'absent'} : {status: 'inconclusive', reason: 'incomplete_tree'};
  }
  if (!target) return {status: complete ? 'unmatched' : 'inconclusive', reason: 'target_missing'};
  const visible = isVisible(target, observation);
  // Compact snapshots omit layout ancestors and possible occluders. A known
  // disabled/hidden target is still not actionable; otherwise ask the daemon.
  if(condition.state==='actionable'&&visible!==false&&target.enabled!==false&&
     ((observation.filteredElements??0)>0||(observation.omittedElements??0)>0))
    return {status:'inconclusive',reason:'partial_geometry',target};
  const value = condition.state === 'visible' ? visible
    : condition.state === 'actionable' ? (visible === true && target.enabled === true ? actionable(target, observation) : visible === false || target.enabled === false ? false : undefined)
    : condition.state === 'enabled' ? target.enabled
    : condition.state === 'disabled' ? (target.enabled === undefined ? undefined : !target.enabled)
    : condition.state === 'checked' ? target.checked
    : target.checked === undefined ? undefined : !target.checked;
  if (value === undefined) return {status: 'inconclusive', reason: 'state_unknown', target};
  return {
    status: value ? 'matched' : 'unmatched', reason: value ? 'state_matches' : 'state_differs', target,
    key: JSON.stringify([target.resourceId, target.text, target.description, target.className, target.bounds, target.enabled, target.checked, target.visible]),
  };
}

function isVisible(target: Element, observation: ConditionObservation): boolean | undefined {
  if (target.visible === undefined) return undefined;
  if (!target.visible) return false;
  const [left, top, right, bottom] = target.bounds;
  return Math.min(right, observation.width) > Math.max(left, 0) && Math.min(bottom, observation.height) > Math.max(top, 0);
}
