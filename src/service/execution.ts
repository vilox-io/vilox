import {
  RuntimeBindingInputSchema,
  RuntimeBindingSchema,
  verifyRuntimeBinding,
  verifyTestDefinition,
  digest,
  type RuntimeBinding
} from '@vilox/wright';
import {RunInputSchema, RunBatchInputSchema, PlanBatchInputSchema} from '../run-input.js';
import {
  ExplorationCoordinator,
  ExplorationInputSchema,
  ExplorationTraceSchema,
  FreezeExplorationInputSchema,
  ProjectSchema,
  ProjectInputSchema,
  toProjectInput,
  freezeRunProject,
  RunSpecSchema,
  ScenarioSchema,
  TestRequestInputSchema,
  TestRequestSchema,
  freezeExploration,
  explorationReport,
  type ExplorationTrace,
  type Project,
  type Scenario,
  type SourceDocument,
  type TestPlan,
  type RunAttempt,
  type TestReport
} from '@vilox/wright';
import {
  collectFromConfig,
  executeSuite,
  RunSelectionSchema,
  FixtureCompiler,
  aggregate,
  ExecutionBudget,
  type CodeExecutor,
  RunCoordinator,
  BatchEnvironmentScope,
  BatchPreparationScope,
  TestPlanner,
  AgentTraceSchema,
  agentTraceId,
  TestPlanSchema,
  type AgentTrace,
  type ArtifactStore
} from '@vilox/wright';
import {id} from '../store.js';
import {BatchNetworkRuntime} from '../batch-network.js';
import {freezeNetworkSchema, verifyFrozenNetworkSchema} from '../network-schema.js';
import {parseExactJSON} from '@vilox/wright';
import {z} from 'zod';
import path from 'node:path';
import {readFile} from 'node:fs/promises';
import {
  OwnedDeviceAcquisition,
  type DeviceReservation,
  DeviceSession,
  ActionRejectedError
} from '@vilox/device/integration';
import {GoTrafficProvider} from '../traffic-provider.js';
import {
  MockAdmissionInputSchema,
  MockAdmissionResultSchema,
  verifyMockAdmission,
  MockAdmissionExecutionError,
  type MockAdmissionResult
} from '@vilox/wright';
import {admitNativeMock, admissionBinarySha256} from '../network-admission.js';
import type {ServiceContext} from './context.js';
import type {ProjectCatalog} from './catalog.js';
import type {BatchResult, BatchReport} from './contracts.js';
export type SuiteExecutionResult = Awaited<ReturnType<typeof executeSuite>> & {id: string};

const PlanCreateSchema = z
  .object({project: ProjectInputSchema.optional(), request: TestRequestInputSchema})
  .strict();

interface PreparedRun {
  binding: RuntimeBinding;
  value: z.output<typeof RunInputSchema>;
  plan: TestPlan;
  project: Project;
  scenario?: Scenario;
  baseline?: TestReport;
  admission?: MockAdmissionResult;
}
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

export class ExecutionService {
  constructor(
    private readonly context: ServiceContext,
    private readonly catalog: ProjectCatalog
  ) {}

  readonly methods = [
    'suite.execute',
    'suite.collect',
    'runtime.bind',
    'runtime.receipt',
    'runtime.binding',
    'replay.profile.run',
    'plan.create',
    'plan.batch',
    'plan.file',
    'plan.get',
    'plan.list',
    'exploration.execute',
    'exploration.freeze',
    'exploration.report',
    'exploration.get',
    'exploration.list',
    'scenario.admit',
    'scenario.admission',
    'run.execute',
    'run.batch',
    'regress.execute'
  ] as const;

  async createPlan(input: unknown, preparedProject?: Project, parentSignal?: AbortSignal) {
    const value = PlanCreateSchema.parse(input);
    if (value.project && value.request.projectId !== value.project.id)
      throw new Error('Plan request and project identities differ');
    const selectedProject =
      preparedProject ??
      (value.project
        ? await this.catalog.saveProject(value.project)
        : await this.catalog.project(value.request.projectId));
    if (value.request.projectId !== selectedProject.id)
      throw new Error('Plan request and project identities differ');
    const request = TestRequestSchema.parse({
      ...value.request,
      id: id('request'),
      createdAt: new Date().toISOString()
    });
    const sources: SourceDocument[] = [];
    for (const sourceId of request.sourceIds)
      sources.push(await this.context.store.get<SourceDocument>('sources', sourceId));
    const profile = this.context.profiles.profileFor(selectedProject.profileId),
      controller = new AbortController();
    const signal = parentSignal ? AbortSignal.any([parentSignal, controller.signal]) : controller.signal;
    this.context.activeOperations.set(request.id, {
      kind: 'planning',
      controller,
      startedAt: request.createdAt,
      label: request.title
    });
    try {
      const project = freezeRunProject(
        preparedProject ??
          (await freezeNetworkSchema(
            this.context.store,
            selectedProject,
            (runId, options) => this.context.createNetworkWorker(runId, options),
            signal
          ))
      );
      const plan = await new TestPlanner(profile, this.context.modelFactory(project, profile)).plan(
        project,
        request,
        sources,
        signal
      );
      signal.throwIfAborted();
      await this.context.store.put('test-requests', request.id, request, true);
      await this.context.store.put('test-plans', plan.id, plan, true);
      return plan;
    } finally {
      this.context.activeOperations.delete(request.id);
    }
  }

  async createPlanBatch(input: unknown) {
    await this.context.assertCurrentRuntime();
    const value = PlanBatchInputSchema.parse(input),
      projectId = value.requests[0]!.projectId;
    if (
      value.requests.some((request) => request.projectId !== projectId) ||
      (value.project && value.project.id !== projectId)
    )
      throw new Error('Plan batch requests must belong to one project');
    const operationId = id('preparation'),
      controller = new AbortController();
    this.context.activeOperations.set(operationId, {
      kind: 'planning',
      controller,
      startedAt: new Date().toISOString(),
      label: 'Prepare plan batch'
    });
    try {
      const selected = value.project
        ? await this.catalog.saveProject(value.project)
        : await this.catalog.project(projectId);
      const project = freezeRunProject(
          await freezeNetworkSchema(
            this.context.store,
            selected,
            (runId, options) => this.context.createNetworkWorker(runId, options),
            controller.signal
          )
        ),
        plans: TestPlan[] = [];
      for (const request of value.requests) {
        controller.signal.throwIfAborted();
        plans.push(await this.createPlan({request}, project, controller.signal));
      }
      return {plans};
    } finally {
      this.context.activeOperations.delete(operationId);
    }
  }

  async admitScenario(input: unknown, parentSignal?: AbortSignal) {
    await this.context.assertCurrentRuntime();
    const value = MockAdmissionInputSchema.parse(input);
    const plan = await this.context.store.get<TestPlan>('test-plans', value.planId);
    verifyTestDefinition(plan);
    if (!plan.projectSnapshot) throw new Error('Admission requires a frozen TestDefinition');
    const project = freezeRunProject(
      ProjectSchema.parse({...plan.projectSnapshot, updatedAt: plan.createdAt})
    );
    const scenario = ScenarioSchema.parse(
      await this.context.store.get<Scenario>('scenarios', value.scenarioId)
    );
    const caseIds = value.caseIds ?? plan.cases.map((testCase) => testCase.id);
    new FixtureCompiler(this.context.profiles.profileFor(project.profileId)).compile(
      project,
      plan,
      caseIds,
      scenario
    );
    const operationId = id('admission'),
      controller = new AbortController(),
      signal = parentSignal ? AbortSignal.any([parentSignal, controller.signal]) : controller.signal;
    this.context.activeOperations.set(operationId, {
      kind: 'admission',
      controller,
      startedAt: new Date().toISOString(),
      label: 'Offline Mock admission'
    });
    try {
      return await admitNativeMock(
        this.context.store,
        {
          plan,
          scenario,
          caseIds,
          runtimeId: this.context.runtimeId,
          timeoutMs: value.timeoutMs,
          operationId
        },
        {
          ...this.context.admissionOptions,
          retain: (id, cleanup) => this.context.admissionCleanup.set(id, cleanup),
          release: (id) => this.context.admissionCleanup.delete(id)
        },
        signal
      );
    } finally {
      this.context.activeOperations.delete(operationId);
    }
  }

  async admitPreparedRun(item: PreparedRun, signal?: AbortSignal) {
    signal?.throwIfAborted();
    const {value, plan, project, scenario} = item,
      caseIds = value.caseIds ?? plan.cases.map((testCase) => testCase.id);
    new FixtureCompiler(this.context.profiles.profileFor(project.profileId)).compile(
      project,
      plan,
      caseIds,
      scenario
    );
    if (!scenario) {
      if (value.mockAdmissionId || item.admission)
        throw new MockAdmissionExecutionError('unexpected_admission');
      return;
    }
    if (value.captureNetwork === false) throw new Error('Fixture scenarios require network capture');
    const result =
      item.admission ??
      (value.mockAdmissionId
        ? MockAdmissionResultSchema.parse(
            await this.context.store.get('mock-admissions', value.mockAdmissionId)
          )
        : await this.admitScenario({planId: plan.id, scenarioId: scenario.id, caseIds}, signal));
    const verified = verifyMockAdmission(result, {
      plan,
      project,
      scenario,
      caseIds,
      runtimeId: this.context.runtimeId
    });
    // A saved receipt cannot authorize another installed binary or a changed graph.
    await this.context.assertCurrentRuntime();
    if (verified.nativeBinarySha256 !== (await admissionBinarySha256(this.context.admissionOptions.binary)))
      throw new MockAdmissionExecutionError(
        'binary_binding_mismatch',
        {id: verified.id, hash: verified.hash},
        verified.status
      );
    if (project.schemaPath)
      await verifyFrozenNetworkSchema(this.context.store, project.schemaPath, project.schemaSnapshot!.hash);
    signal?.throwIfAborted();
    item.admission = verified;
    return verified;
  }

  async bindRuntime(input: unknown) {
    await this.context.assertCurrentRuntime();
    const value = RuntimeBindingInputSchema.parse(input),
      plan = await this.context.store.get<TestPlan>('test-plans', value.planId);
    if (!plan.projectSnapshot) throw new Error('A RuntimeBinding requires a frozen TestDefinition');
    const project = freezeRunProject(
      ProjectSchema.parse({
        ...plan.projectSnapshot,
        ...(value.networkRoute === undefined ? {} : {networkRoute: value.networkRoute ?? undefined}),
        deviceId: value.deviceId,
        updatedAt: new Date().toISOString()
      })
    );
    this.context.profiles.profileFor(project.profileId).validateProject(project);
    if (project.schemaPath)
      await verifyFrozenNetworkSchema(this.context.store, project.schemaPath, project.schemaSnapshot!.hash);
    const content = {
      id: id('binding'),
      planId: plan.id,
      definitionHash: verifyTestDefinition(plan),
      runtimeId: this.context.runtimeId,
      deviceId: value.deviceId,
      projectSnapshot: toProjectInput(project),
      ...(value.environment ? {environment: value.environment} : {}),
      createdAt: new Date().toISOString()
    };
    const binding = RuntimeBindingSchema.parse({...content, hash: digest(content)});
    await this.context.store.put('runtime-bindings', binding.id, binding, true);
    return binding;
  }

  async prepareRun(input: unknown, requireBaseline = false): Promise<PreparedRun> {
    const value = RunInputSchema.parse(input);
    if (requireBaseline && !value.baselineReportId)
      throw new Error('Regression execution requires baselineReportId');
    const plan = await this.context.store.get<TestPlan>('test-plans', value.planId);
    if (!plan.projectSnapshot)
      throw new Error('Plan has no frozen project configuration; create a new plan before execution');
    const binding = value.runtimeBindingId
      ? verifyRuntimeBinding(
          await this.context.store.get<RuntimeBinding>('runtime-bindings', value.runtimeBindingId),
          plan,
          this.context.runtimeId
        )
      : await this.bindRuntime({planId: plan.id, deviceId: value.deviceId, environment: value.environment});
    if (
      binding.deviceId !== value.deviceId ||
      (value.environment && digest(value.environment) !== digest(binding.environment))
    )
      throw new Error('Run input differs from its immutable RuntimeBinding');
    value.environment = binding.environment;
    const project = freezeRunProject(
      ProjectSchema.parse({...binding.projectSnapshot, updatedAt: binding.createdAt})
    );
    const scenario = value.scenarioId
      ? ScenarioSchema.parse(await this.context.store.get<Scenario>('scenarios', value.scenarioId))
      : undefined;
    const baseline = value.baselineReportId
      ? await this.context.store.get<TestReport>('test-reports', value.baselineReportId)
      : undefined;
    if (baseline && (baseline.projectId !== project.id || baseline.planId !== plan.id))
      throw new Error('Baseline report belongs to another project or plan');
    return {value, plan, project, scenario, baseline, binding};
  }

  async executeRun(
    input: unknown,
    requireBaseline = false,
    executeCode?: CodeExecutor,
    parentSignal?: AbortSignal,
    reservation?: DeviceReservation,
    suiteId?: string,
    batch?: {
      prepared: PreparedRun;
      session: DeviceSession;
      network: BatchNetworkRuntime;
      id: string;
      environment?: BatchEnvironmentScope;
      preparation: BatchPreparationScope;
    },
    replayTrace?: AgentTrace
  ) {
    this.context.assertOpen();
    await this.context.assertCurrentRuntime();
    const prepared = batch?.prepared ?? (await this.prepareRun(input, requireBaseline));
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
      const admission = await this.admitPreparedRun(prepared, budget.signal);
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
        const item = await this.prepareRun(run);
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
        await this.admitPreparedRun(item, controller.signal);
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
              const report = await this.executeRun(
                item.prepared.value,
                false,
                undefined,
                controller.signal,
                undefined,
                undefined,
                {prepared: item.prepared, session, network, id: operationId, environment, preparation}
              );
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
            this.admitScenario(
              input,
              signal ? AbortSignal.any([controller.signal, signal]) : controller.signal
            ),
          allocate: (criteria, signal, timeoutMs) =>
            this.context.devicePool.reserve(this.context.store, criteria, {signal, timeoutMs}),
          call: <T>(method: string, input?: unknown) => this.context.dispatch(method, input) as Promise<T>,
          executeCode: (input, execute, signal, reservation) =>
            this.executeRun(
              input,
              false,
              execute,
              AbortSignal.any([controller.signal, signal]),
              reservation,
              operationId
            )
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

  async explore(input: unknown) {
    await this.context.assertCurrentRuntime();
    const operationId = id('exploration'),
      controller = new AbortController();
    this.context.activeOperations.set(operationId, {
      kind: 'exploration',
      controller,
      startedAt: new Date().toISOString(),
      label: '智能探索'
    });
    try {
      const value = ExplorationInputSchema.parse(input),
        project = freezeRunProject(
          await freezeNetworkSchema(
            this.context.store,
            await this.catalog.project(value.projectId),
            (runId, options) => this.context.createNetworkWorker(runId, options),
            controller.signal
          )
        ),
        profile = this.context.profiles.profileFor(project.profileId);
      controller.signal.throwIfAborted();
      const model = this.context.modelFactory(project, profile);
      if (!model) throw new Error('Intelligent exploration requires an explicitly configured project model');
      return await new ExplorationCoordinator(this.context.store, profile, model, {
        signal: controller.signal,
        traceId: operationId,
        deviceAllocator: this.context.deviceAllocator,
        screenTextProviderFactory: this.context.screenTextProviderFactory,
        onCleanupFailure: (id, session) => this.context.cleanupSessions.set(id, session),
        onCleanupPending: (id, device, completion) => this.context.trackCleanup(id, device.id, completion)
      }).explore(value, project);
    } finally {
      this.context.activeOperations.delete(operationId);
    }
  }

  async freeze(input: unknown) {
    const value = FreezeExplorationInputSchema.parse(input);
    for (const sourceId of value.sourceIds) await this.context.store.get<SourceDocument>('sources', sourceId);
    const trace = ExplorationTraceSchema.parse(
      await this.context.store.get<ExplorationTrace>('explorations', value.explorationId)
    );
    const project = ProjectSchema.parse({...trace.projectSnapshot, updatedAt: trace.startedAt}),
      profile = this.context.profiles.profileFor(project.profileId);
    const {request, plan} = freezeExploration(value, trace, project, profile);
    await this.context.store.put('test-requests', request.id, request, true);
    await this.context.store.put('test-plans', plan.id, plan, true);
    return plan;
  }

  async handle(method: string, input: unknown = {}): Promise<unknown> {
    switch (method) {
      case 'suite.execute':
        return this.executeSuite(input);
      case 'suite.collect': {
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
      case 'runtime.bind':
        return this.bindRuntime(input);
      case 'runtime.receipt':
        return this.context.store.get(
          'execution-receipts',
          z.object({id: z.string()}).strict().parse(input).id
        );
      case 'runtime.binding':
        return this.context.store.get(
          'runtime-bindings',
          z.object({id: z.string()}).strict().parse(input).id
        );
      case 'replay.profile.run': {
        const value = z
          .object({
            traceId: z.string().min(1),
            planId: z.string().min(1),
            deviceId: z.string().min(1),
            caseIds: z.array(z.string().min(1)).optional(),
            captureNetwork: z.boolean().optional(),
            captureVideo: z.boolean().optional(),
            restartApp: z.boolean().default(false)
          })
          .strict()
          .parse(input);
        const trace = AgentTraceSchema.parse(await this.context.store.get('action-traces', value.traceId));
        if (trace.id !== value.traceId)
          throw new ActionRejectedError('Requested replay Trace record identity differs');
        if (!trace.complete)
          throw new ActionRejectedError('Replay execution requires a complete Agent trace');
        if (!value.caseIds?.length || !value.caseIds.includes(trace.caseId))
          throw new Error('Replay execution must include the trace caseId');
        const plan = TestPlanSchema.parse(await this.context.store.get('test-plans', value.planId));
        if (plan.id !== value.planId || !plan.projectSnapshot)
          throw new ActionRejectedError('Replay execution requires the selected frozen plan identity');
        verifyTestDefinition(plan);
        const project = ProjectSchema.parse({...plan.projectSnapshot, updatedAt: plan.createdAt});
        if (
          plan.projectId !== trace.projectId ||
          project.id !== trace.projectId ||
          project.appId !== plan.project.appId ||
          project.platform !== plan.project.platform ||
          project.profileId !== plan.project.profileId
        )
          throw new ActionRejectedError('Replay trace and frozen plan project identities differ');
        const testCase = plan.cases.find((candidate) => candidate.id === trace.caseId),
          step = testCase?.steps.find((candidate) => candidate.id === trace.stepId);
        if (
          !step ||
          step.action.type !== 'agent' ||
          step.action.goal !== trace.goal ||
          digest(step.action.constraints) !== digest(trace.constraints)
        )
          throw new ActionRejectedError('Replay trace does not match the frozen plan Agent step');
        if (
          agentTraceId(
            project,
            trace.caseId,
            trace.stepId,
            trace.goal,
            trace.constraints,
            trace.startFingerprint,
            trace.environmentHash
          ) !== trace.id
        )
          throw new ActionRejectedError('Replay trace content differs from its identity');
        return this.executeRun(
          {
            planId: value.planId,
            deviceId: value.deviceId,
            caseIds: value.caseIds,
            agentCache: 'strict',
            captureNetwork: value.captureNetwork,
            captureVideo: value.captureVideo,
            restartApp: value.restartApp
          },
          false,
          undefined,
          undefined,
          undefined,
          undefined,
          undefined,
          trace
        );
      }
      case 'plan.create':
        return this.createPlan(input);
      case 'plan.batch':
        return this.createPlanBatch(input);
      case 'plan.file': {
        const value = z
          .object({path: z.string().min(1)})
          .strict()
          .parse(input);
        const document = z
          .object({
            project: ProjectInputSchema.optional(),
            request: TestRequestInputSchema,
            sourcePaths: z.array(z.string()).max(20).default([])
          })
          .strict()
          .parse(parseExactJSON(await readFile(path.resolve(value.path), 'utf8')));
        const sourceIds = [...document.request.sourceIds];
        for (const sourcePath of document.sourcePaths)
          sourceIds.push((await this.catalog.importSource(sourcePath)).sourceId);
        return this.createPlan({project: document.project, request: {...document.request, sourceIds}});
      }
      case 'plan.get':
        return this.context.store.get('test-plans', z.object({id: z.string()}).parse(input).id);
      case 'plan.list':
        return this.context.store.list<TestPlan>('test-plans');
      case 'exploration.execute':
        return this.explore(input);
      case 'exploration.freeze':
        return this.freeze(input);
      case 'exploration.report': {
        const value = z
          .object({id: z.string().min(1)})
          .strict()
          .parse(input);
        const trace = ExplorationTraceSchema.parse(
          await this.context.store.get<ExplorationTrace>('explorations', value.id)
        );
        return explorationReport(trace);
      }
      case 'exploration.get':
        return this.context.store.get('explorations', z.object({id: z.string()}).parse(input).id);
      case 'exploration.list':
        return this.context.store.list<ExplorationTrace>('explorations');
      case 'scenario.admit':
        return this.admitScenario(input);
      case 'scenario.admission':
        return this.context.store.get(
          'mock-admissions',
          z
            .object({id: z.string().min(1)})
            .strict()
            .parse(input).id
        );
      case 'run.execute':
        return this.executeRun(input, false);
      case 'run.batch':
        return this.executeBatch(input);
      case 'regress.execute':
        return this.executeRun(input, true);
      default:
        throw new Error('Unknown execution operation ' + method);
    }
  }
}
