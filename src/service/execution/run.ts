import {
  toProjectInput,
  RunSpecSchema,
  ExecutionBudget,
  RunCoordinator,
  type ArtifactStore,
  MockAdmissionExecutionError
} from '@vilox/wright';
import {id} from '../../store.js';
import {ActionRejectedError} from '@vilox/device/integration';
import {GoTrafficProvider} from '../../traffic-provider.js';
import type {ServiceContext} from '../context.js';
import type {RunExecutionOptions} from './types.js';
import type {RunPreparation} from './preparation.js';

export class RunExecution {
  constructor(
    private readonly context: Pick<
      ServiceContext,
      | 'activeOperations'
      | 'assertCurrentRuntime'
      | 'assertOpen'
      | 'cleanupSessions'
      | 'deviceAllocator'
      | 'modelFactory'
      | 'networkRuntimePool'
      | 'profiles'
      | 'runtimeId'
      | 'screenTextProviderFactory'
      | 'store'
      | 'trackCleanup'
    >,
    private readonly preparation: Pick<RunPreparation, 'prepareRun' | 'admitPreparedRun'>
  ) {}

  async executeRun(input: unknown, options: RunExecutionOptions = {}) {
    const {requireBaseline = false, executeCode, parentSignal, reservation, suiteId, batch, replayTrace} = options;
    this.context.assertOpen();
    await this.context.assertCurrentRuntime();
    const prepared = batch?.prepared ?? (await this.preparation.prepareRun(input, requireBaseline));
    const {value, plan, project, scenario, baseline, binding} = prepared;
    let spec = RunSpecSchema.parse({
      id: id('run'),
      runtimeBindingId: binding.id,
      runtimeBindingHash: binding.hash,
      definitionHash: binding.definitionHash,
      projectId: project.id,
      projectSnapshot: toProjectInput(project),
      planId: plan.id,
      caseIds: value.caseIds ?? plan.cases.map((testCase) => testCase.id),
      deviceId: value.deviceId,
      appId: project.appId,
      platform: project.platform,
      scenarioId: scenario?.id,
      captureNetwork: value.captureNetwork ?? Boolean(scenario),
      captureVideo: value.captureVideo,
      restartApp: value.restartApp,
      environment: value.environment,
      diagnostics: value.diagnostics,
      suiteTimeoutMs: value.suiteTimeoutMs,
      allocationTimeoutMs: value.allocationTimeoutMs,
      setupTimeoutMs: value.setupTimeoutMs,
      cleanupTimeoutMs: value.cleanupTimeoutMs,
      caseTimeoutMs: value.caseTimeoutMs ?? project.caseTimeoutMs,
      agentCache: value.agentCache,
      caseMaxActions: value.caseMaxActions ?? project.caseMaxActions,
      createdAt: new Date().toISOString()
    });
    const profile = this.context.profiles.profileFor(project.profileId);
    this.context.assertOpen();
    parentSignal?.throwIfAborted();
    if (suiteId)
      await this.context.store.put(
        'suite-runs',
        spec.id,
        {
          suiteId,
          specId: spec.id,
          planId: plan.id,
          deviceId: value.deviceId,
          sessionId: reservation?.sessionId,
          startedAt: spec.createdAt
        },
        true
      );
    const controller = new AbortController(),
      budget = new ExecutionBudget(
        'suite',
        value.suiteTimeoutMs,
        parentSignal ? AbortSignal.any([parentSignal, controller.signal]) : controller.signal
      );
    this.context.activeOperations.set(spec.id, {
      kind: 'run',
      controller,
      startedAt: spec.createdAt,
      label: plan.title
    });
    let coordinated = false;
    try {
      budget.check();
      const admission = await this.preparation.admitPreparedRun(prepared, budget.signal);
      budget.check();
      if (admission)
        spec = RunSpecSchema.parse({...spec, mockAdmission: {id: admission.id, hash: admission.hash}});
      const store = this.context.store,
        replaySnapshot = replayTrace ? structuredClone(replayTrace) : undefined;
      // The engine computes the native start/environment identity. Pin its lookup
      // to this request without changing the shared cache or exposing the snapshot.
      const runStore: ArtifactStore = replaySnapshot
        ? {
            file: store.file.bind(store),
            put: store.put.bind(store),
            get: async <T>(kind: string, key: string): Promise<T> => {
              if (kind === 'action-traces') {
                if (key !== replaySnapshot.id)
                  throw new ActionRejectedError(
                    'Requested replay Trace differs from the current Agent identity; no other trace was replayed'
                  );
                return structuredClone(replaySnapshot) as T;
              }
              return store.get<T>(kind, key);
            },
            event: store.event.bind(store),
            events: store.events.bind(store),
            blob: store.blob.bind(store),
            readArtifact: store.readArtifact.bind(store)
          }
        : store;
      coordinated = true;
      return await new RunCoordinator(runStore, profile, {
        signal: budget.signal,
        mockAdmission: admission,
        screenTextProviderFactory: this.context.screenTextProviderFactory,
        deviceAllocator: this.context.deviceAllocator,
        executeCode,
        reservation,
        session: batch?.session,
        batchId: batch?.id,
        batchEnvironment: batch?.environment,
        batchPreparation: batch?.preparation,
        environmentSignature: this.context.runtimeId,
        onCleanupFailure: (id, session) => this.context.cleanupSessions.set(id, session),
        onCleanupPending: (id, device, completion) => this.context.trackCleanup(id, device.id, completion),
        trafficFactory: (...args) =>
          args[2].platform === 'android' || args[4].networkRoute
            ? new GoTrafficProvider(
                ...args,
                this.context.networkRuntimePool,
                batch ? {runtime: batch.network, session: batch.session} : undefined
              )
            : undefined,
        secretResolver: (name, selectedProject) =>
          selectedProject.secretEnv[name] ? process.env[selectedProject.secretEnv[name]!] : undefined,
        model: this.context.modelFactory(project, profile)
      }).run(spec, project, plan, scenario, baseline);
    } catch (error) {
      if (!coordinated) {
        await this.context.store.put('run-specs', spec.id, spec, true);
        await this.context.store.event(spec.id, 'mock_admission_rejected', {
          mockAdmission: error instanceof MockAdmissionExecutionError ? error.reference : undefined,
          code:
            error instanceof MockAdmissionExecutionError
              ? error.code
              : budget.signal.aborted
                ? 'cancelled'
                : 'preparation_failed',
          admissionStatus: error instanceof MockAdmissionExecutionError ? error.admissionStatus : undefined
        });
      }
      throw error;
    } finally {
      budget.close();
      this.context.activeOperations.delete(spec.id);
    }
  }
}
