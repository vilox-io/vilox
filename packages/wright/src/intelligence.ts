import {ActionRejectedError, type Driver} from '@vela/device/integration';
import type {Observation} from '@vela/device/protocol';
import {
  CaseSchema,
  ExplorationInputSchema,
  ExplorationTraceSchema,
  FreezeExplorationInputSchema,
  RunSpecSchema,
  TestPlanSchema,
  TestRequestSchema,
  type ExplorationInput,
  type ExplorationTrace,
  type FreezeExplorationInput,
  type Project,
  type StepAction,
  type TestPlan,
  type TestRequest,
} from './contracts.js';
import {digest, id} from './identity.js';
import type {ExplorationModel} from './model.js';
import type {TestProfile} from './profile.js';
import type {DeviceAllocator} from '@vela/device/integration';
import {CaseExecutor, EvidenceCollector, UnknownActionOutcomeError, VerdictEngine, type ArtifactStore} from './runtime.js';
import {LocalDeviceAllocator} from '@vela/device/integration';

export interface ExplorationCoordinatorOptions { deviceAllocator?: DeviceAllocator }

export class ExplorationCoordinator {
  private readonly devices: DeviceAllocator;
  constructor(private readonly store: ArtifactStore, private readonly profile: TestProfile, private readonly model: ExplorationModel, options: ExplorationCoordinatorOptions = {}) {
    this.devices = options.deviceAllocator ?? new LocalDeviceAllocator();
  }

  async explore(raw: ExplorationInput, project: Project): Promise<ExplorationTrace> {
    const input = ExplorationInputSchema.parse(raw);
    this.profile.validateProject(project);
    if (input.projectId !== project.id) throw new Error('Exploration belongs to another project');
    const device = (await this.devices.list()).find(candidate => candidate.id === input.deviceId);
    if (!device || device.status !== 'device') throw new Error(`Selected device is not ready: ${input.deviceId}`);
    if (device.platform !== project.platform) throw new Error('Selected device platform differs from the project');
    const traceId = id('exploration'), startedAt = new Date().toISOString(), deadline = Date.now() + input.timeoutMs;
    const collector = new EvidenceCollector(this.store, traceId), steps: ExplorationTrace['steps'] = [];
    const observationIds: string[] = [];
    let driver: Driver | undefined, release: (() => Promise<void>) | undefined, current: Observation | undefined;
    let status: ExplorationTrace['status'] = 'blocked', summary: string | undefined, reason: string | undefined;
    const cleanupErrors: unknown[] = [];
    await this.store.event(traceId, 'exploration_started', {projectId: project.id, device, goal: input.goal, limits: {maxDecisions: input.maxDecisions, maxActions: input.maxActions, timeoutMs: input.timeoutMs}});
    try {
      release = await this.devices.acquire(this.store, device.id);
      driver = this.devices.open(device);
      if (driver.appIdentity) await this.store.event(traceId, 'app_identity', await driver.appIdentity(project.appId, {strong: true}));
      const spec = RunSpecSchema.parse({
        id: id('explore_run'), projectId: project.id, planId: traceId, caseIds: ['intelligent_exploration'], deviceId: device.id,
        appId: project.appId, platform: project.platform, captureNetwork: false, captureVideo: false, restartApp: input.restartApp,
        timeoutMs: input.timeoutMs, maxActions: input.maxActions, createdAt: startedAt,
      });
      const executor = new CaseExecutor(driver, collector, new VerdictEngine(this.profile), spec);
      current = await executor.start(deadline, input.restartApp);
      observationIds.push(current.id);
      const history: {action: unknown; outcome: 'completed'}[] = [];
      for (let decisionIndex = 0; decisionIndex < input.maxDecisions; decisionIndex++) {
        const remaining = deadline - Date.now();
        if (remaining <= 0) { reason = 'Exploration deadline reached'; break; }
        const visible = current.elements.filter(element => element.visible !== false).slice(0, 1000).map(element => ({
          id: element.id, text: element.text, description: element.description, resourceId: element.resourceId, className: element.className,
          role: element.role, enabled: element.enabled, visible: element.visible, editable: element.editable, clickable: element.clickable, bounds: element.bounds,
        }));
        const decision = await this.model.decide({
          project, goal: input.goal, constraints: input.constraints,
          observation: {id: current.id, appId: current.appId, width: current.width, height: current.height, elements: visible, treeComplete: current.treeComplete, treeError: current.treeError},
          history, remainingDecisions: input.maxDecisions - decisionIndex, remainingActions: input.maxActions - executor.actionCount,
          profileInstructions: this.profile.planningInstructions(project),
        }, AbortSignal.timeout(Math.max(1, remaining)));
        await this.store.event(traceId, 'exploration_decision', {index: decisionIndex, decision});
        if (decision.status === 'done') { status = 'completed'; summary = decision.summary; break; }
        if (decision.status === 'blocked') { status = 'blocked'; reason = decision.reason; break; }
        const stepId = `step_${decisionIndex + 1}`, before = current.id, stepStartedAt = new Date().toISOString();
        current = await executor.performAction(stepId, decision.rationale, decision.action as StepAction, current, deadline);
        observationIds.push(current.id);
        steps.push({id: stepId, action: decision.action, rationale: decision.rationale, beforeObservationId: before, afterObservationId: current.id, startedAt: stepStartedAt, endedAt: new Date().toISOString()});
        history.push({action: decision.action, outcome: 'completed'});
      }
      if (status !== 'completed' && !reason) reason = 'Exploration decision budget exhausted';
    } catch (error) {
      if (error instanceof UnknownActionOutcomeError) status = 'unknown';
      else if (error instanceof ActionRejectedError) status = 'blocked';
      else status = 'unknown';
      reason = error instanceof Error ? error.message : String(error);
      await this.store.event(traceId, 'exploration_failed', {status, reason});
    } finally {
      if (driver) try { await driver.close?.(); } catch (error) { cleanupErrors.push(error); }
      if (release) try { await release(); } catch (error) { cleanupErrors.push(error); }
    }
    if (cleanupErrors.length) {
      status = 'unknown';
      reason = [reason, ...cleanupErrors.map(error => error instanceof Error ? error.message : String(error))].filter(Boolean).join('; ');
    }
    const trace = ExplorationTraceSchema.parse({
      id: traceId, projectId: project.id, project: {appId: project.appId, platform: project.platform, profileId: project.profileId}, device,
      goal: input.goal, constraints: input.constraints, status, steps, observationIds: [...new Set([...observationIds, ...collector.observationIds])],
      summary, reason, startedAt, endedAt: new Date().toISOString(), cleanup: cleanupErrors.length ? {status: 'failed', reason} : {status: 'complete'},
    });
    await this.store.put('explorations', trace.id, trace, true);
    await this.store.event(trace.id, 'exploration_finished', {status: trace.status, stepCount: trace.steps.length, cleanup: trace.cleanup});
    return trace;
  }
}

export function freezeExploration(raw: FreezeExplorationInput, trace: ExplorationTrace, project: Project, profile: TestProfile): {request: TestRequest; plan: TestPlan} {
  const input = FreezeExplorationInputSchema.parse(raw);
  profile.validateProject(project);
  if (trace.id !== input.explorationId || trace.projectId !== project.id || trace.project.appId !== project.appId || trace.project.platform !== project.platform || trace.project.profileId !== project.profileId) throw new Error('Exploration identity differs from the selected project');
  if (trace.status !== 'completed' || trace.cleanup.status !== 'complete' || !trace.steps.length) throw new Error('Only a completed, clean exploration with acknowledged actions can be frozen');
  const testCase = CaseSchema.parse({
    id: `case_${trace.id.slice(-12)}`, title: input.title, goal: trace.goal, platform: project.platform, profileData: undefined,
    preconditions: [], constraints: trace.constraints,
    steps: trace.steps.map(step => ({id: step.id, title: step.rationale, action: step.action})),
    checks: input.checks, sourceIds: input.sourceIds, unresolved: [],
  });
  profile.validateCase(testCase);
  const createdAt = new Date().toISOString(), request = TestRequestSchema.parse({
    id: id('request'), projectId: project.id, title: input.title, goal: trace.goal, constraints: trace.constraints,
    sourceIds: input.sourceIds, cases: [testCase], createdAt,
  });
  const plan = TestPlanSchema.parse({
    id: id('plan'), requestId: request.id, projectId: project.id,
    project: {appId: project.appId, platform: project.platform, profileId: project.profileId}, title: input.title, cases: [testCase],
    sourceHash: digest({explorationId: trace.id, steps: trace.steps, checks: input.checks, sourceIds: input.sourceIds}), createdAt,
  });
  return {request, plan};
}
