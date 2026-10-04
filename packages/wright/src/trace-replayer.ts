import { DeviceBatchStep, type OperationReceipt } from '@vela/device/protocol';
import { TraceRevision, TraceStep, TraceAction, evaluateUIConditionProof, type TraceCompatibility } from './contract.js';
import { uiProofFromSnapshot } from './controlled-page.js';
import { jsonHash, immutable } from './identity.js';
import { compatibleTrace, bindTraceText, validateTraceBindings, matchesTraceContext, TraceError, traceFail } from './trace.js';
import type { ScopeContext, TraceLookupQuery, Json } from './ports.js';

export function validateTraceRevision(input: unknown): TraceRevision {
  const parsed = TraceRevision.safeParse(input);
  if (!parsed.success) traceFail('TRACE_CORRUPT', `Invalid complete trace template: ${parsed.error.message}`);
  const r = parsed.data, i = r.identity;
  if (r.strategy.apiVersion !== 2 || i.strategyHash !== jsonHash(r.strategy) || i.executionGraphHash !== r.graph.effectiveGraphHash || i.dataPolicyHash !== jsonHash(r.dataPolicy) ||
    i.compatibilityHash !== jsonHash({ compatibility: r.compatibility, maxWaitMs: r.maxWaitMs }) || i.guardHash !== jsonHash(r.guardPolicy) ||
    r.steps.some(s => s.kind === 'wait' && s.timeoutMs > r.maxWaitMs)) traceFail('TRACE_CORRUPT', 'Trace metadata/policy identity mismatch');
  return immutable(r);
}
export function boundTraceStep(step: TraceAction, policy: TraceRevision['dataPolicy'], slots: Readonly<Record<string, Json>>) {
  if (step.kind === 'tap') return DeviceBatchStep.parse({ kind: 'tap', selector: step.selector, timeoutMs: step.timeoutMs });
  if (step.kind === 'fill') return DeviceBatchStep.parse({ kind: 'fill', selector: step.selector, text: bindTraceText(step.text, policy, slots), timeoutMs: step.timeoutMs });
  if (step.kind === 'open_url') return DeviceBatchStep.parse({ kind: 'open_url', url: bindTraceText(step.url, policy, slots) });
  if (step.kind === 'back') return DeviceBatchStep.parse({ kind: 'back' });
  return DeviceBatchStep.parse({ kind: 'wait', condition: { ...step.condition, timeoutMs: step.timeoutMs, stableMs: step.stableMs } });
}
/** Learning requests cannot supply claims about observed step or scope state. */
export async function performTraceAction(scope: ScopeContext, input: TraceAction, compatibility: TraceCompatibility, policy: TraceRevision['dataPolicy']): Promise<OperationReceipt | undefined> {
  const action = TraceAction.safeParse(input);
  if (!action.success) traceFail('TRACE_PROTOCOL', 'Strategy perform requires a portable action, not scope/step guard claims');
  return performControlledStep(scope, { ...action.data, before: [], after: [] }, compatibility, policy);
}
/** Fixed recorded guards are used only for replay. */
export async function performTraceStep(scope: ScopeContext, step: TraceStep, compatibility: TraceCompatibility, policy: TraceRevision['dataPolicy']): Promise<OperationReceipt | undefined> {
  return performControlledStep(scope, TraceStep.parse(step), compatibility, policy);
}
async function performControlledStep(scope: ScopeContext, step: TraceStep, compatibility: TraceCompatibility, policy: TraceRevision['dataPolicy']): Promise<OperationReceipt | undefined> {
  scope.remaining();
  const action = boundTraceStep(step, policy, scope.slots);
  const before = await scope.page.snapshot({ compact: false, maxElements: 3000 });
  if (!matchesTraceContext(before.snapshot, compatibility, step.before, Date.now())) traceFail('TRACE_CONTEXT_MISS', 'Current App/page/geometry does not satisfy the trace precondition');
  if (action.kind === 'tap' || action.kind === 'fill') {
    const proof = uiProofFromSnapshot({ selector: action.selector, state: 'actionable' }, before.snapshot as Parameters<typeof uiProofFromSnapshot>[1]);
    if (evaluateUIConditionProof(proof).status !== 'matched') traceFail('TRACE_CONTEXT_MISS', 'A fresh unique actionable semantic target is required');
  }
  scope.remaining();
  let receipt: OperationReceipt | undefined;
  if (action.kind === 'tap') receipt = await scope.page.locator(action.selector).click({ timeoutMs: action.timeoutMs });
  else if (action.kind === 'fill') receipt = await scope.page.locator(action.selector).fill(action.text, { timeoutMs: action.timeoutMs });
  else if (action.kind === 'open_url') receipt = await scope.actions.openUrl(action.url);
  else if (action.kind === 'back') receipt = await scope.actions.back();
  else if (action.kind === 'wait') await scope.page.wait(action.condition);
  else traceFail('TRACE_PROTOCOL', 'Unsupported portable step');
  scope.remaining();
  const after = await scope.page.snapshot({ compact: false, maxElements: 3000 });
  if (!matchesTraceContext(after.snapshot, compatibility, step.after, Date.now())) traceFail('TRACE_POSTCONDITION', 'Trace postcondition/context did not hold after the controlled operation');
  return receipt;
}
export type TraceReplayOutcome = { status: 'completed'; attemptedSteps: number } | { status: 'miss'; attemptedSteps: 0; reason: string };
/** A fixed cursor. No retries/restarts and no learning after any step admission. */
export class TraceReplayer {
  async replay(input: unknown, scope: ScopeContext, query: TraceLookupQuery): Promise<TraceReplayOutcome> {
    const revision = validateTraceRevision(input);
    if (!compatibleTrace(revision, query)) return { status: 'miss', attemptedSteps: 0, reason: 'Trace compatibility mismatch' };
    if (revision.graph.requiredModelPaths.length) traceFail('TRACE_MODEL_PATH', 'Required model-dependent oracle/helper/visual paths are forbidden in strict replay');
    validateTraceBindings(revision.dataPolicy, scope.parameters, scope.slots);
    // ALL shape, slot and Device payload validation before even the first mutation.
    try { for (const step of revision.steps) boundTraceStep(step, revision.dataPolicy, scope.slots); }
    catch (error) { if (error instanceof TraceError) throw error; traceFail('TRACE_CORRUPT', `Invalid rebound trace payload: ${String(error)}`); }
    let attemptedSteps = 0;
    const entry = await scope.page.snapshot({ compact: false, maxElements: 3000 });
    if (!matchesTraceContext(entry.snapshot, revision.compatibility, revision.guardPolicy.scope.before, Date.now())) return { status: 'miss', attemptedSteps: 0, reason: 'Scope entry guard did not hold' };
    for (const step of revision.steps) {
      try {
        // A precondition miss is safe only before any controlled action is admitted.
        const baseline = scope.acknowledgedOperations().filter(e => e.fact.kind === 'operation.intent' && (e.fact.operationKind === 'device_action' || e.fact.deviceRequest?.method === 'wait')).length;
        try { await performTraceStep(scope, step, revision.compatibility, revision.dataPolicy); attemptedSteps++; }
        catch (error) {
          const current = scope.acknowledgedOperations().filter(e => e.fact.kind === 'operation.intent' && (e.fact.operationKind === 'device_action' || e.fact.deviceRequest?.method === 'wait')).length;
          if (current > baseline) attemptedSteps++;
          throw error;
        }
      } catch (error) {
        if (error instanceof TraceError && error.code === 'TRACE_CONTEXT_MISS' && attemptedSteps === 0) return { status: 'miss', attemptedSteps: 0, reason: error.message };
        // Native unknown/cancellation remains unknown in CaseContext; never reissue.
        throw error;
      }
    }
    const exit = await scope.page.snapshot({ compact: false, maxElements: 3000 });
    if (!matchesTraceContext(exit.snapshot, revision.compatibility, revision.guardPolicy.scope.after, Date.now())) traceFail('TRACE_POSTCONDITION', 'Scope exit guard did not hold after replay');
    return { status: 'completed', attemptedSteps };
  }
}
