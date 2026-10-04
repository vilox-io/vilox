import type { AttemptFact, CaseManifest, CheckGroupInstance, CheckInstance } from './contract.js';
import { executionId, immutable } from './identity.js';

export function groupCheckInstances(manifest: CaseManifest, group: CheckGroupInstance): CheckInstance[] {
  const template = manifest.groups.find(g => g.id === group.groupId);
  if (!template) throw Error(`Unknown frozen group: ${group.groupId}`);
  return template.checkIds.map(checkId => ({ schemaVersion: 2, attemptId: group.attemptId, generation: group.generation,
    groupId: group.groupId, occurrence: group.occurrence, scopeInstanceIds: [...group.scopeInstanceIds], checkId,
    checkInstanceId: executionId('check', group.groupInstanceId, checkId) }));
}
export interface MissingObligation {
  groupId: string; scopeInstanceIds: string[]; reason: 'unstarted' | 'missing_group'; expectedCheckInstances: CheckInstance[];
}
export interface CheckObligations {
  expectedCheckInstances: CheckInstance[]; missing: MissingObligation[];
}
/** Pure denominator reconstruction, usable by Control without a worker result.
 * Each scope occurrence owes every frozen relevant group. A shared group may bind
 * A2+B1 (not a Cartesian product); it discharges only those exact anchors. Every
 * template remains in the denominator even when no scope/group has started.
 */
export function deriveCheckObligations(manifest: CaseManifest, attemptId: string, generation: number, facts: readonly AttemptFact[]): CheckObligations {
  const current = facts.filter(f => f.attemptId === attemptId && f.generation === generation);
  const scopes = current.filter((f): f is Extract<AttemptFact, { kind: 'scope.begin' }> => f.kind === 'scope.begin');
  const groups = current.filter((f): f is Extract<AttemptFact, { kind: 'group.begin' }> => f.kind === 'group.begin');
  const expectedCheckInstances: CheckInstance[] = [], missing: MissingObligation[] = [];
  for (const template of manifest.groups) {
    const instances = groups.filter(g => g.groupId === template.id);
    for (const instance of instances) expectedCheckInstances.push(...groupCheckInstances(manifest, instance));
    const anchors = scopes.filter(s => template.scopeIds.includes(s.scopeId));
    const omitted = anchors.filter(s => !instances.some(g => g.scopeInstanceIds.includes(s.scopeInstanceId)));
    let occurrence = Math.max(0, ...expectedCheckInstances.filter(c => c.groupId === template.id).map(c => c.occurrence));
    const add = (scopeInstanceIds: string[], reason: MissingObligation['reason']) => {
      const group: CheckGroupInstance = { schemaVersion: 2, attemptId, generation, groupId: template.id, occurrence: ++occurrence, scopeInstanceIds,
        groupInstanceId: executionId('missing-group', attemptId, generation, template.id, ...scopeInstanceIds) };
      const checks = groupCheckInstances(manifest, group);
      expectedCheckInstances.push(...checks); missing.push({ groupId: template.id, scopeInstanceIds, reason, expectedCheckInstances: checks });
    };
    for (const anchor of omitted) add([anchor.scopeInstanceId], 'missing_group');
    if (!anchors.length && !instances.length && !expectedCheckInstances.some(c => c.groupId === template.id)) add([], 'unstarted');
  }
  return immutable({ expectedCheckInstances, missing });
}
