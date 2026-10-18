import {collectFromConfig, executeSuite, RunSelectionSchema} from '@vilox/wright';
import {id} from '../../store.js';
import {z} from 'zod';
import path from 'node:path';
import type {ServiceContext} from '../context.js';
import type {RunExecution} from './run.js';
import type {MockAdmission} from './admission.js';

export class SuiteExecution {
  constructor(
    private readonly context: Pick<
      ServiceContext,
      | 'activeOperations'
      | 'assertCurrentRuntime'
      | 'devicePool'
      | 'dispatch'
      | 'operationOwner'
      | 'store'
    >,
    private readonly runs: Pick<RunExecution, 'executeRun'>,
    private readonly admission: Pick<MockAdmission, 'admitScenario'>
  ) {}

  async executeSuite(input: unknown) {
    await this.context.assertCurrentRuntime();
    const value = z
      .object({config: z.string().min(1), selection: RunSelectionSchema.default({})})
      .strict()
      .parse(input);
    const operationId = id('suite'),
      controller = new AbortController(),
      startedAt = new Date().toISOString(),
      owner = this.context.operationOwner();
    this.context.activeOperations.set(operationId, {
      kind: 'suite',
      controller,
      startedAt,
      label: path.basename(value.config)
    });
    try {
      await this.context.store.put('suite-results', operationId, {
        id: operationId,
        config: value.config,
        startedAt,
        owner,
        status: 'running'
      });
      const output = await executeSuite(
        {
          admitMock: (input, signal) =>
            this.admission.admitScenario(
              input,
              signal ? AbortSignal.any([controller.signal, signal]) : controller.signal
            ),
          allocate: (criteria, signal, timeoutMs) =>
            this.context.devicePool.reserve(this.context.store, criteria, {signal, timeoutMs}),
          call: <T>(method: string, input?: unknown) => this.context.dispatch(method, input) as Promise<T>,
          executeCode: (input, execute, signal, reservation) =>
            this.runs.executeRun(input, {
              executeCode: execute,
              parentSignal: AbortSignal.any([controller.signal, signal]),
              reservation,
              suiteId: operationId
            })
        },
        value.config,
        value.selection,
        controller.signal
      );
      await this.context.store.put('suite-results', operationId, {
        id: operationId,
        config: value.config,
        startedAt,
        owner,
        finishedAt: new Date().toISOString(),
        status: output.report.status,
        ...output
      });
      return {...output, id: operationId};
    } catch (error) {
      await this.context.store.put('suite-results', operationId, {
        id: operationId,
        config: value.config,
        startedAt,
        owner,
        finishedAt: new Date().toISOString(),
        status: controller.signal.aborted ? 'cancelled' : 'failed',
        error: error instanceof Error ? error.message : String(error)
      });
      throw error;
    } finally {
      this.context.activeOperations.delete(operationId);
    }
  }

  async collect(input: unknown) {
    await this.context.assertCurrentRuntime();
    const value = z
      .object({config: z.string().min(1), selection: RunSelectionSchema.default({})})
      .strict()
      .parse(input);
    const collected = await collectFromConfig(path.resolve(value.config), value.selection);
    return collected.definitions.map(({testCase, selection}) => ({
      selection,
      id: testCase.id,
      title: testCase.title,
      tags: testCase.tags,
      platform: testCase.platform,
      dependsOn: testCase.dependsOn,
      source: testCase.source,
      sourceHash: testCase.codeHash
    }));
  }
}
