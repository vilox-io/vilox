import { performance } from 'node:perf_hooks';
import { expect, type TestContext } from '@vilox/test';
import { id, open } from '../tests/lab';

export const metrics = ['tap', 'type20', 'visible', 'tree'] as const;
export type Metric = typeof metrics[number];
export interface Plan {
  version: 'vilox-native-bench-1';
  iterations: number;
  warmup: number;
  caseTimeoutMs: number;
  metrics: Metric[];
}

function object(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}

function passed(value: unknown, observed: unknown = value): void {
  if (!object(value) || value.status !== 'pass') throw new Error('BENCH_CHECK_NOT_PASSED', { cause: observed });
}

function equal(actual: unknown, expected: unknown, observed: unknown = { actual, expected }): void {
  if (actual !== expected) throw new Error('BENCH_CHECK_NOT_PASSED', { cause: observed });
}

/** Failures stop this attempt. In particular, an unknown input is never retried. */
export async function sample(context: TestContext, plan: Plan, metric: Metric,
  phase: 'warmup' | 'measured', index: number, operation: () => Promise<unknown>,
  validate: (result: unknown) => Promise<unknown>, summarize: (result: unknown) => unknown = value => value): Promise<void> {
  const start = performance.now();
  let operationMs: number | undefined;
  let result: unknown;
  let validation: unknown;
  let failure: unknown;
  let failed = false;
  let stage = 'operation';
  try {
    result = await operation();
    operationMs = performance.now() - start;
    stage = 'validation';
    validation = await validate(result);
  } catch (error) {
    operationMs ??= performance.now() - start;
    failed = true;
    failure = error;
    if (error instanceof Error && error.message === 'BENCH_CHECK_NOT_PASSED') validation = error.cause;
  }
  const end = performance.now();
  const record = { version: plan.version, metric, phase, index, deviceId: context.deviceId,
    clock: 'node:perf_hooks.performance', timeOriginMs: performance.timeOrigin,
    startMs: start, operationMs, validationMs: end - start - operationMs,
    status: failed ? 'failed' : 'passed',
    ...(failed ? { failureStage: stage, error: failure instanceof Error ? failure.message : String(failure) } : {}),
    ...(result === undefined ? {} : { result: summarize(result) }),
    ...(validation === undefined ? {} : { validation }) };
  try {
    // Evidence persistence and semantic checks are outside operationMs. Every
    // prefix sample survives a later failure; no success-only reservoir exists.
    await context.testInfo.attach(`bench-v1/${metric}/${phase}/${index}.json`, {
      body: JSON.stringify(record), contentType: 'application/json' });
  } catch (error) {
    if (!failed) throw error;
    throw new AggregateError([failure, error], 'BENCH_SAMPLE_AND_ATTACHMENT_FAILED');
  }
  if (failed) throw failure;
}

export function treeSummary(value: unknown, deviceId: string, requireVisible = false): Record<string, unknown> {
  if (!object(value) || value.deviceId !== deviceId || value.appContext !== 'dev.vilox.lab' ||
      value.projection !== 'tree' || value.treeComplete !== true || !Array.isArray(value.tree) ||
      !['hierarchical', 'flat'].includes(String(value.treeStructure)) ||
      typeof value.captureSeq !== 'string' || !value.captureSeq || typeof value.obsId !== 'string' || !value.obsId ||
      typeof value.treeRef !== 'string' || !value.treeRef || typeof value.sessionId !== 'string' || !value.sessionId)
    throw new Error('BENCH_TREE_SOURCE_INCOMPLETE');
  let nodeCount = 0;
  let targetCount = 0;
  const visit = (nodes: unknown[]) => {
    for (const node of nodes) {
      if (!object(node) || typeof node.nodeId !== 'string' || !node.nodeId ||
          (node.children !== undefined && !Array.isArray(node.children))) throw new Error('BENCH_TREE_STRUCTURE_INVALID');
      nodeCount++;
      if (node.id === 'lab-render-surface') {
        targetCount++;
        if (requireVisible && (node.visible !== true ||
            Array.isArray(node.unavailableFields) && node.unavailableFields.includes('visible') ||
            !Array.isArray(node.bounds) || node.bounds.length !== 4 || !node.bounds.every(Number.isFinite) ||
            node.bounds[2] <= node.bounds[0] || node.bounds[3] <= node.bounds[1]))
          throw new Error('BENCH_VISIBLE_NOT_VERIFIED');
      }
      if (Array.isArray(node.children)) visit(node.children);
    }
  };
  visit(value.tree);
  if (targetCount !== 1) throw new Error('BENCH_TREE_TARGET_MISSING_OR_AMBIGUOUS');
  return { obsId: value.obsId, captureSeq: value.captureSeq, treeRef: value.treeRef, sessionId: value.sessionId,
    deviceId, appContext: value.appContext, treeStructure: value.treeStructure, treeComplete: true,
    nodeCount, targetCount, responseJsonBytes: Buffer.byteLength(JSON.stringify(value)),
    representation: 'public-observe-tree', compactTreeEndpointMeasured: false };
}

/** Same UI, actions and assertions on every platform; the driver freezes Plan. */
export async function runMetric(context: TestContext, plan: Plan, metric: Metric): Promise<void> {
  if (plan.version !== 'vilox-native-bench-1' || !Number.isSafeInteger(plan.iterations) || plan.iterations < 1 ||
      !Number.isSafeInteger(plan.warmup) || plan.warmup < 0 || !plan.metrics.includes(metric))
    throw new Error('BENCH_PLAN_INVALID');
  await open(context, metric === 'type20' ? 'login' : 'render', { renderDelay: 'off' });
  const target = id(context, metric === 'type20' ? 'lab-login-nickname' : 'lab-render-surface');
  passed(await expect(target, 'ready').toBeVisible());
  const actuals: unknown[] = [], expecteds: unknown[] = [];
  const recordValue = (actual: unknown, expected: unknown, observed?: unknown) => {
    equal(actual, expected, observed);
    actuals.push(actual); expecteds.push(expected);
  };
  if (metric === 'type20') {
    // Keep the keyboard and focus established before measuring replacement.
    await target.fill('x'.repeat(20), { capture: 'none' });
    const initial = await target.inputValue();
    recordValue(initial, 'x'.repeat(20));
  } else if (metric === 'tap') {
    recordValue(await id(context, 'lab-render-taps').textContent(), 'Custom taps: 0');
  }
  let ordinal = 0;
  for (const phase of ['warmup', 'measured'] as const) {
    const count = phase === 'warmup' ? plan.warmup : plan.iterations;
    for (let index = 0; index < count; index++) {
      ordinal++;
      if (metric === 'tap') {
        await sample(context, plan, metric, phase, index, () => target.click({ capture: 'none' }), async () => {
          const actual = await id(context, 'lab-render-taps').textContent();
          recordValue(actual, 'Custom taps: ' + ordinal);
          return { actual, expected: 'Custom taps: ' + ordinal };
        });
      } else if (metric === 'type20') {
        const value = 'v' + String(ordinal).padStart(19, '0');
        await sample(context, plan, metric, phase, index, () => target.fill(value, { capture: 'none' }), async () => {
          const actual = await target.inputValue();
          recordValue(actual, value, { actual, expected: value, utf16Length: value.length });
          return { actual, expected: value, utf16Length: value.length };
        });
      } else if (metric === 'visible') {
        await sample(context, plan, metric, phase, index, () => target.waitFor({ state: 'visible', timeoutMs: 10000 }), async result => {
          // Public wait returns its matched Observation; timeouts and unknown
          // facts throw. Retain and verify that actual visible source receipt.
          return { ...treeSummary(result, context.deviceId, true), expected: 'visible', status: 'matched' };
        });
      } else {
        await sample(context, plan, metric, phase, index, () => context.ui.observe({ projection: 'tree' }), async result => {
          const summary = treeSummary(result, context.deviceId);
          recordValue(summary.targetCount, 1, summary);
          return summary;
        }, result => {
          // Preserve malformed responses too, without serializing another full tree.
          if (!object(result)) return result;
          const { tree: _tree, ...metadata } = result;
          return metadata;
        });
      }
    }
  }
  // Required checks settle once. Every sample has already validated its real
  // result and persisted evidence; any failure above leaves correctness unrun.
  if (metric === 'visible') passed(await expect(target, 'correctness').toBeVisible());
  else passed(await expect(actuals, 'correctness').toEqual(expecteds));
}
