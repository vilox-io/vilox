import {RunBatchInputSchema} from '../../run-input.js';
import type {RunAttempt} from '@vilox/wright';
import {FixtureCompiler, aggregate, BatchEnvironmentScope, BatchPreparationScope} from '@vilox/wright';
import {id} from '../../store.js';
import {BatchNetworkRuntime} from '../../batch-network.js';
import {verifyFrozenNetworkSchema} from '../../network-schema.js';
import {OwnedDeviceAcquisition, DeviceSession} from '@vilox/device/integration';
import type {ServiceContext} from '../context.js';
import type {BatchResult, BatchReport} from '../contracts.js';
import type {PreparedRun} from './types.js';
import type {RunPreparation} from './preparation.js';
import type {RunExecution} from './run.js';

function waitForBatchWork<T>(task: Promise<T>, signal: AbortSignal): Promise<T> {
  return new Promise((resolve, reject) => {
    const abort = () => reject(signal.reason ?? new Error('Batch cancelled'));
    signal.addEventListener('abort', abort, {once: true});
    task.then(
      (value) => {
        signal.removeEventListener('abort', abort);
        resolve(value);
      },
      (error) => {
        signal.removeEventListener('abort', abort);
        reject(error);
      }
    );
    if (signal.aborted) abort();
  });
}

export class BatchExecution {
  constructor(
    private readonly context: Pick<
      ServiceContext,
      | 'activeOperations'
      | 'assertCurrentRuntime'
      | 'cleanupSessions'
      | 'createNetworkWorker'
      | 'deviceAllocator'
      | 'operationOwner'
      | 'profiles'
      | 'store'
      | 'trackCleanup'
    >,
    private readonly preparation: Pick<RunPreparation, 'prepareRun' | 'admitPreparedRun'>,
    private readonly runs: Pick<RunExecution, 'executeRun'>
  ) {}

  async executeBatch(input: unknown) {
    await this.context.assertCurrentRuntime();
    const value = RunBatchInputSchema.parse(input),
      operationId = id('batch'),
      controller = new AbortController();
    const began = performance.now();
    let executionBegan: number | undefined;
    const result: BatchResult = {
      id: operationId,
      owner: this.context.operationOwner(),
      startedAt: new Date().toISOString(),
      status: 'running',
      phase: 'preparing',
      timings: {preparationMs: 0, executionMs: 0, finalizationMs: 0, totalMs: 0},
      verdict: 'inconclusive',
      reports: [],
      unexecuted: [],
      cleanup: {status: 'pending', errors: []}
    };
    const network = new BatchNetworkRuntime(this.context.store, operationId, (runId, options) =>
      this.context.createNetworkWorker(runId, options)
    );
    let persistence: Promise<void> = Promise.resolve(),
      stopReason: string | undefined;
    const save = () => {
      const snapshot = structuredClone(result),
        pending = persistence.then(() => this.context.store.put('batch-results', operationId, snapshot));
      persistence = pending.catch(() => {});
      return pending;
    };
    const stop = (reason: string) => {
      if (controller.signal.aborted) return;
      stopReason = reason;
      controller.abort(new Error(reason));
    };
    const timer = setTimeout(() => stop('Batch timeout reached'), value.timeoutMs);
    this.context.activeOperations.set(operationId, {
      kind: 'batch',
      controller,
      startedAt: result.startedAt,
      label: `Run ${value.runs.length} prepared inputs`
    });
    try {
      await save();
      await this.context.store.event(operationId, 'batch_started', {
        runs: value.runs.length,
        timeoutMs: value.timeoutMs
      });
      const prepared: PreparedRun[] = [],
        verifiedGraphs = new Set<string>();
      for (const run of value.runs) {
        controller.signal.throwIfAborted();
        const item = await this.preparation.prepareRun(run);
        item.value.cleanupTimeoutMs ??= value.cleanupTimeoutMs;
        const cases = new FixtureCompiler(this.context.profiles.profileFor(item.project.profileId)).compile(
          item.project,
          item.plan,
          item.value.caseIds ?? item.plan.cases.map((c) => c.id),
          item.scenario
        );
        if (cases.some((c) => c.mode === 'code'))
          throw new Error('Code tests require their source configuration; use vilox test');
        if (item.scenario && item.value.captureNetwork === false)
          throw new Error('Fixture scenarios require network capture');
        await this.preparation.admitPreparedRun(item, controller.signal);
        if (item.value.captureNetwork ?? Boolean(item.scenario)) {
          network.validate(item.project, item.value.deviceId, item.scenario);
          if (item.project.schemaPath) {
            const key = item.project.schemaPath + '\0' + item.project.schemaSnapshot!.hash;
            if (!verifiedGraphs.has(key)) {
              await verifyFrozenNetworkSchema(
                this.context.store,
                item.project.schemaPath,
                item.project.schemaSnapshot!.hash
              );
              verifiedGraphs.add(key);
            }
          }
        }
        prepared.push(item);
      }
      const groups = new Map<string, {index: number; prepared: PreparedRun}[]>();
      prepared.forEach((item, index) => {
        const group = groups.get(item.value.deviceId) ?? [];
        if (group.length && group[0]!.prepared.project.platform !== item.project.platform)
          throw new Error('Batch device platform changed');
        group.push({index, prepared: item});
        groups.set(item.value.deviceId, group);
      });
      const listed = await waitForBatchWork(this.context.deviceAllocator.list(), controller.signal);
      for (const [deviceId, group] of groups) {
        const device = listed.find((d) => d.id === deviceId);
        if (!device || device.status !== 'device' || device.platform !== group[0]!.prepared.project.platform)
          throw new Error('Batch selected device is unavailable or has a different platform');
      }
      const preparationBegan = performance.now();
      await waitForBatchWork(network.prepare(controller.signal), controller.signal);
      await this.context.store.event(operationId, 'batch_network_prepared', {
        durationMs: performance.now() - preparationBegan
      });
      executionBegan = performance.now();
      result.timings!.preparationMs = executionBegan - began;
      result.phase = 'running';
      await save();
      const outcomes = await Promise.allSettled(
        [...groups].map(async ([deviceId, runs]) => {
          const device = listed.find((d) => d.id === deviceId)!,
            allocationSignal = AbortSignal.any([
              controller.signal,
              AbortSignal.timeout(runs[0]!.prepared.value.allocationTimeoutMs ?? 30000)
            ]);
          let acquisition: OwnedDeviceAcquisition | undefined, session: DeviceSession | undefined;
          try {
            controller.signal.throwIfAborted();
            acquisition = new OwnedDeviceAcquisition(
              this.context.deviceAllocator,
              this.context.store,
              device,
              {signal: allocationSignal}
            );
            session = await waitForBatchWork(acquisition.result, allocationSignal);
            const environment =
                value.environmentScope === 'batch'
                  ? new BatchEnvironmentScope(this.context.store, operationId, session)
                  : undefined,
              preparation = new BatchPreparationScope(operationId, session);
            await this.context.store.event(operationId, 'batch_device_acquired', {
              deviceId,
              sessionId: session.id
            });
            for (const item of runs) {
              if (controller.signal.aborted) break;
              const began = performance.now();
              await this.context.store.event(operationId, 'batch_run_started', {
                index: item.index,
                deviceId,
                planId: item.prepared.plan.id,
                scenarioId: item.prepared.scenario?.id
              });
              const report = await this.runs.executeRun(item.prepared.value, {
                parentSignal: controller.signal,
                batch: {prepared: item.prepared, session, network, id: operationId, environment, preparation}
              });
              const completedReport: BatchReport = {
                index: item.index,
                deviceId,
                planId: report.planId,
                scenarioId: item.prepared.scenario?.id,
                reportId: report.id,
                attemptId: report.attemptId,
                verdict: report.verdict,
                durationMs: performance.now() - began
              };
              result.reports.push(completedReport);
              if (
                preparation.failed ||
                environment?.failed ||
                network.failed ||
                session.pendingWork ||
                report.caseResults.some(
                  (c) => c.outcome === 'action_unknown' || (c.codeCleanup && c.codeCleanup !== 'complete')
                )
              )
                stop(
                  'Native work, environment, Mock activation, action outcome or cleanup remains unsettled; no later batch input was dispatched'
                );
              if (value.stopOnFailure && report.verdict !== 'passed') stop('A batch input did not pass');
              const attempt = await this.context.store.get<RunAttempt>('run-attempts', report.attemptId);
              if (attempt.cleanup?.status !== 'complete')
                stop(
                  'Native work, Mock activation, action outcome or cleanup remains unsettled; no later batch input was dispatched'
                );
              await this.context.store.event(operationId, 'batch_run_completed', completedReport);
              await save();
              if (controller.signal.aborted) break;
            }
          } catch (error) {
            stop(error instanceof Error ? error.message : String(error));
            throw error;
          } finally {
            if (acquisition)
              try {
                const pending = !acquisition.settled,
                  closing = acquisition.close({
                    timeoutMs: value.cleanupTimeoutMs,
                    onCleanupFailure: async (owner, error) => {
                      this.context.cleanupSessions.set(operationId + '_' + deviceId, owner);
                      await this.context.store.event(operationId, 'batch_cleanup_failed', {
                        deviceId,
                        sessionId: owner.id,
                        error: String(error)
                      });
                    }
                  });
                if (pending)
                  this.context.trackCleanup(
                    operationId + '_' + deviceId,
                    deviceId,
                    acquisition.cleanupCompletion!
                  );
                await closing;
              } catch (error) {
                if (session) this.context.cleanupSessions.set(operationId + '_' + deviceId, session);
                result.cleanup.errors.push(String(error));
              }
          }
        })
      );
      const errors = outcomes
        .filter((o): o is PromiseRejectedResult => o.status === 'rejected')
        .map((o) => String(o.reason));
      if (errors.length) result.error = errors.join('; ');
      result.status = controller.signal.aborted ? 'stopped' : 'completed';
    } catch (error) {
      result.status = 'failed';
      result.error = error instanceof Error ? error.message : String(error);
    } finally {
      clearTimeout(timer);
      const finalizationBegan = performance.now();
      if (executionBegan === undefined) result.timings!.preparationMs = finalizationBegan - began;
      else result.timings!.executionMs = finalizationBegan - executionBegan;
      result.phase = 'cleanup';
      try {
        await save();
      } catch (error) {
        result.status = 'failed';
        result.error = 'Batch progress persistence failed: ' + String(error);
      }
      try {
        await network.close();
      } catch (error) {
        result.cleanup.errors.push(String(error));
      }
      if (controller.signal.aborted && !stopReason) {
        stopReason = 'Batch cancelled';
        result.status = 'cancelled';
      }
      const completed = new Set(result.reports.map((r) => r.index));
      result.reports.sort((a, b) => a.index - b.index);
      result.unexecuted = value.runs.flatMap((run, index) =>
        completed.has(index)
          ? []
          : [
              {
                index,
                deviceId: run.deviceId,
                reason: stopReason ?? result.error ?? 'Batch did not dispatch this input'
              }
            ]
      );
      result.cleanup.status = result.cleanup.errors.length ? 'failed' : 'complete';
      result.finishedAt = new Date().toISOString();
      if (result.cleanup.status === 'failed' && result.status === 'completed') result.status = 'failed';
      result.verdict = aggregate([
        ...result.reports,
        ...(result.status !== 'completed' ||
        result.error ||
        result.unexecuted.length ||
        result.cleanup.errors.length
          ? [{verdict: 'inconclusive' as const}]
          : [])
      ]);
      result.phase = 'finished';
      result.timings!.finalizationMs = performance.now() - finalizationBegan;
      result.timings!.totalMs = performance.now() - began;
      try {
        await save();
        await this.context.store.event(operationId, 'batch_finished', {
          status: result.status,
          verdict: result.verdict,
          cleanup: result.cleanup,
          timings: result.timings
        });
      } finally {
        this.context.activeOperations.delete(operationId);
      }
    }
    return result;
  }
}
