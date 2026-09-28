import type {z} from 'zod';
import {DeviceOperationError, type DeviceSessionClient} from '@vela/device';
import {DeviceRuntimeError} from '@vela/device/protocol';
import {evaluateCondition} from '@vela/device/selectors';
import {RegressionCase, type CaseResult} from './contract.js';
import {CaseBudget, CaseTimeoutError} from './budget.js';
import type {ExecutionStrategy, AgentDecision} from './strategy.js';

type Step = <T>(name: string, body: () => Promise<T>) => Promise<T>;
const directStep: Step = async (_name, body) => body();

/** One case budget covers actions, model decisions and independent checks. Never replay mutations. */
export async function executeCase(session: DeviceSessionClient, input: z.input<typeof RegressionCase>, step: Step = directStep, strategy?: ExecutionStrategy): Promise<CaseResult> {
  const spec = RegressionCase.parse(input), started = performance.now(), budget = new CaseBudget(spec.timeoutMs);
  const result: CaseResult = {caseId: spec.id, verdict: 'blocked', checks: [], sessionId: session.info.id, durationMs: 0};
  let devicePending = false;
  const deviceCall = <T>(body: () => Promise<T>) => budget.run(async () => {
    devicePending = true;
    try { return await body(); } finally { devicePending = false; }
  });
  const wait = (condition: z.input<typeof import('@vela/device/protocol').WaitCondition>) =>
    deviceCall(() => session.wait({...condition, timeoutMs: budget.remaining(condition.timeoutMs ?? 10000, 100)}));

  try {
    if (spec.goal && !strategy) throw Error('Natural-language goal requires an explicitly selected execution strategy');
    for (const [index, action] of spec.steps.entries()) {
      await budget.run(() => step(`${index + 1}. ${action.kind}`, () => deviceCall(() =>
        session.batch({steps: [action], timeoutMs: budget.remaining(120000, 100)}))));
    }
    if (spec.goal) {
      const decisions: AgentDecision[] = []; result.decisions = decisions;
      let done = false;
      for (let index = 0; index < spec.maxDecisions; index++) {
        const snapshot = await deviceCall(() => session.snapshot({compact: false, maxElements: 3000}));
        const decision = await budget.run(() => step(`决策 ${index + 1}`, () => {
          const timeoutMs = budget.remaining(Infinity);
          return strategy!.decide(spec.goal!, snapshot, [...decisions], [...spec.texts], {signal: budget.signal, timeoutMs});
        }));
        decisions.push(decision);
        if (decision.status === 'done') { done = true; break; }
        if (decision.status === 'wait') {
          try { await wait({...spec.checks[0]!.condition, timeoutMs: 1000}); }
          catch (error) {
            if (!(error instanceof DeviceOperationError) || error.receipt.errorCode !== 'WAIT_TIMEOUT') throw error;
          }
        } else if (decision.status === 'action' && decision.action) {
          await deviceCall(() => session.act(snapshot.id, decision.action!, {observeAfter: false}));
        } else {
          result.verdict = decision.status === 'uncertain' ? 'uncertain' : 'blocked';
          result.error = decision.reason ?? decision.status;
          return result;
        }
      }
      if (!done) { result.verdict = 'uncertain'; result.error = 'Decision limit reached; no action replayed'; return result; }
    }
    for (const check of spec.checks) {
      try {
        const observation = await budget.run(() => step(`核对：${check.description}`, () => wait(check.condition)));
        result.checks.push({id: check.id, source: check.source, verdict: 'passed', snapshotId: observation.id});
      } catch (error) {
        if (error instanceof CaseTimeoutError) throw error;
        let verdict: CaseResult['verdict'] = error instanceof DeviceOperationError && error.receipt.status === 'cancelled' ? 'cancelled' : 'uncertain';
        let snapshotId: string | undefined;
        if (error instanceof DeviceOperationError && error.receipt.status === 'rejected' && error.receipt.errorCode === 'WAIT_TIMEOUT') {
          try {
            const observation = await deviceCall(() => session.snapshot({compact: false, maxElements: 3000}));
            snapshotId = observation.id;
            // Failure needs fresh complete evidence; disappearance and invisibility are distinct states.
            if (observation.treeComplete && !observation.treeError && observation.omittedElements === 0 &&
                evaluateCondition(observation, check.condition).status === 'unmatched') verdict = 'failed';
          } catch (followupError) {
            if (followupError instanceof CaseTimeoutError) throw followupError;
          }
        }
        result.checks.push({id: check.id, source: check.source, verdict, snapshotId, reason: String(error)});
        result.verdict = verdict; result.error = String(error); return result;
      }
    }
    result.verdict = 'passed';
    return result;
  } catch (error) {
    result.error = String(error);
    if (error instanceof CaseTimeoutError) {
      result.verdict = 'uncertain';
      if (devicePending) {
        // Cancellation stops following actions, never pretends an in-flight native call was undone.
        try { await session.cancel({timeoutMs: 1500}); }
        catch (cancelError) { result.error += '; cancellation unconfirmed: ' + String(cancelError); }
      }
    } else if (error instanceof DeviceOperationError) {
      result.verdict = error.receipt.status === 'unknown' ? 'uncertain' : error.receipt.status === 'cancelled' ? 'cancelled' : 'blocked';
    } else {
      result.verdict = error instanceof DeviceRuntimeError && error.code === 'CANCELLED' ? 'cancelled' : error instanceof DeviceRuntimeError && (error.dispatched || ['TRANSPORT_TIMEOUT', 'TRANSPORT_CLOSED', 'PROTOCOL_ERROR', 'RECEIPT_UNAVAILABLE'].includes(error.code)) ? 'uncertain' : 'blocked';
    }
    return result;
  } finally { result.durationMs = performance.now() - started; }
}
