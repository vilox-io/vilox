import {
  ActionRejectedError,
  DeviceLock,
  ObservationUnavailableError,
  driverFor,
  devices,
  waitForTarget,
  type Driver,
} from '@vela/device/integration';
import type {Action, Device, Observation} from '@vela/device/protocol';
import {bindChecks} from './check-bindings.js';
import {
  CaseSchema,
  EvidenceBundleSchema,
  RunAttemptSchema,
  RunSpecSchema,
  TestPlanSchema,
  TestReportSchema,
  aggregate,
  type CaseResult,
  type Check,
  type CheckResult,
  type EvidenceBundle,
  type NetworkObservation,
  type Project,
  type RunAttempt,
  type RunEvent,
  type RunSpec,
  type Scenario,
  type SourceDocument,
  type TestCase,
  type TestPlan,
  type TestReport,
  type TestRequest,
  type TestStep,
} from './contracts.js';
import {NetworkWorker} from './network.js';
import {evaluate} from './oracles.js';
import {AndroidProxyLease, type ProxyTransport} from './proxy-lease.js';
import {validateScenario} from './scenarios.js';
import {digest, id, Store} from './store.js';
import type {ModelProvider} from './model.js';

export interface ArtifactStore {
  file(...parts: string[]): string;
  put(kind: string, key: string, value: unknown, immutable?: boolean): Promise<void>;
  get<T>(kind: string, key: string): Promise<T>;
  event(ownerId: string, type: string, data: unknown): Promise<RunEvent>;
  events(ownerId: string): Promise<RunEvent[]>;
  blob(ownerId: string, name: string, data: string | Uint8Array): Promise<string>;
}

export interface DeviceProvider {
  list(): Promise<Device[]>;
  open(device: Device): Driver;
  acquire(store: ArtifactStore, deviceId: string): Promise<() => Promise<void>>;
}

export class LocalDeviceProvider implements DeviceProvider {
  list() { return devices(); }
  open(device: Device) { return driverFor(device); }
  async acquire(store: ArtifactStore, deviceId: string) {
    const lock = new DeviceLock();
    await lock.acquire(store, deviceId);
    return () => lock.release();
  }
}

export interface TrafficProvider {
  start(): Promise<void>;
  snapshot(): Promise<NetworkObservation>;
  close(): Promise<void>;
}

export class GoTrafficProvider implements TrafficProvider {
  private readonly worker: NetworkWorker;
  private lease?: AndroidProxyLease;
  constructor(
    private readonly store: Store,
    private readonly attemptId: string,
    private readonly device: Device,
    private readonly driver: Driver,
    private readonly project: Project,
    private readonly scenario?: Scenario,
  ) {
    if (device.platform !== 'android') throw new Error('Network capture is currently supported only on Android');
    this.worker = new NetworkWorker(store, attemptId);
  }

  async start() {
    if (this.scenario) await this.worker.activate(this.scenario, this.project.schemaPath);
    else await this.worker.start();
    if (!this.worker.info) throw new Error('Network worker did not publish a proxy address');
    const lease = new AndroidProxyLease(this.store, this.device, this.driver as unknown as ProxyTransport);
    await lease.attach(this.attemptId, this.worker.info.proxy);
    this.lease = lease;
  }

  snapshot() { return this.worker.snapshot(); }

  async close() {
    const errors: unknown[] = [];
    if (this.lease) {
      try { await this.lease.restore(); } catch (error) { errors.push(error); }
      this.lease = undefined;
    }
    try { await this.worker.stop(); } catch (error) { errors.push(error); }
    if (errors.length) throw new AggregateError(errors, 'Traffic cleanup failed');
  }
}

export class BilibiliAdapter {
  assertProject(project: Project) {
    if (project.businessProfile !== 'bilibili') throw new Error('Vela currently accepts only Bilibili verification projects');
  }

  compileScenario(project: Project, plan: TestPlan, selectedCases: TestCase[], scenario?: Scenario) {
    this.assertProject(project);
    if (!scenario) {
      if (selectedCases.some(testCase => testCase.checks.some(check => check.requiresMock || check.ruleRef === 'scenario'))) throw new Error('Selected cases require a frozen Bilibili fixture scenario');
      return selectedCases;
    }
    if (project.platform !== 'android') throw new Error('Bilibili traffic fixtures are currently executable only on Android');
    validateScenario(scenario);
    if (scenario.projectId !== project.id) throw new Error('Scenario belongs to another project');
    if (!scenario.caseIds.length) throw new Error('Scenario must explicitly bind its test cases');
    for (const testCase of selectedCases) if (!scenario.caseIds.includes(testCase.id)) throw new Error(`Scenario is not bound to case ${testCase.id}`);
    return selectedCases.map(testCase => CaseSchema.parse({...testCase, checks: bindChecks(testCase.checks, scenario)}));
  }
}

export class FixtureCompiler {
  constructor(private readonly adapter = new BilibiliAdapter()) {}
  compile(project: Project, plan: TestPlan, caseIds: string[], scenario?: Scenario) {
    const selected = caseIds.map(caseId => {
      const testCase = plan.cases.find(candidate => candidate.id === caseId);
      if (!testCase) throw new Error(`Plan does not contain case ${caseId}`);
      return testCase;
    });
    if (new Set(caseIds).size !== caseIds.length) throw new Error('RunSpec contains duplicate case IDs');
    return this.adapter.compileScenario(project, plan, selected, scenario);
  }
}

export class TestPlanner {
  constructor(private readonly provider?: ModelProvider) {}

  async plan(project: Project, request: TestRequest, sources: SourceDocument[] = [], signal?: AbortSignal): Promise<TestPlan> {
    if (request.projectId !== project.id) throw new Error('Request belongs to another project');
    const cases = request.cases?.map(testCase => CaseSchema.parse(testCase))
      ?? await this.provider?.plan(project, request, sources, signal)
      ?? (() => { throw new Error('A prose request needs an explicitly configured ModelProvider'); })();
    if (!cases.length) throw new Error('Test plan contains no cases');
    const allowedSources = new Set(request.sourceIds);
    for (const testCase of cases) {
      if (testCase.platform && testCase.platform !== project.platform) throw new Error(`Case ${testCase.id} targets ${testCase.platform}, not project platform ${project.platform}`);
      if (testCase.sourceIds.some(sourceId => !allowedSources.has(sourceId)) || testCase.checks.some(check => check.sourceIds.some(sourceId => !allowedSources.has(sourceId)))) throw new Error(`Case ${testCase.id} references a source outside this request`);
      if (testCase.preconditions.length || testCase.unresolved.length) {
        // The plan remains useful and reviewable, but RunCoordinator will not
        // silently execute a case with unresolved prerequisites.
      }
    }
    return TestPlanSchema.parse({
      id: id('plan'),
      requestId: request.id,
      projectId: project.id,
      project: {appId: project.appId, platform: project.platform, businessProfile: project.businessProfile},
      title: request.title,
      cases,
      sourceHash: digest({title: request.title, goal: request.goal, constraints: request.constraints, sources: sources.map(source => ({name: source.name, hash: source.hash})), cases}),
      createdAt: new Date().toISOString(),
    });
  }
}

export class EvidenceCollector {
  readonly observationIds: string[] = [];
  readonly actionEventIds: string[] = [];
  readonly artifacts: string[] = [];
  readonly warnings: string[] = [];
  private screenshots = 0;

  constructor(private readonly store: ArtifactStore, readonly attemptId: string) {}

  async observation(observation: Observation) {
    const artifactRefs: Record<string, string> = {};
    if (observation.screenshot) {
      const path = await this.store.blob(this.attemptId, `${observation.id}.png`, Buffer.from(observation.screenshot, 'base64'));
      this.artifacts.push(path);
      artifactRefs.screenshot = path;
      this.screenshots++;
    }
    if (observation.tree) {
      const extension = observation.treeFormat === 'json' ? 'json' : 'xml';
      const path = await this.store.blob(this.attemptId, `${observation.id}.${extension}`, observation.tree);
      this.artifacts.push(path);
      artifactRefs.tree = path;
    }
    const event = await this.store.event(this.attemptId, 'observation', {
      id: observation.id,
      at: observation.at,
      appId: observation.appId,
      width: observation.width,
      height: observation.height,
      treeComplete: observation.treeComplete,
      treeSource: observation.treeSource,
      treeError: observation.treeError,
      timings: observation.timings,
      warnings: observation.warnings,
      artifacts: artifactRefs,
    });
    this.observationIds.push(observation.id);
    for (const warning of observation.warnings ?? []) this.warnings.push(warning);
    return observation;
  }

  async action(type: string, data: unknown) {
    const event = await this.store.event(this.attemptId, type, data);
    this.actionEventIds.push(event.id);
    return event;
  }

  addArtifacts(paths: string[]) { this.artifacts.push(...paths); }
  warn(message: string) { this.warnings.push(message); }

  bundle(network: NetworkObservation | undefined, video: EvidenceBundle['completeness']['video'], networkRequested = false, networkSupported = true): EvidenceBundle {
    const networkStatus: EvidenceBundle['completeness']['network'] = networkRequested && !networkSupported ? 'unsupported' : !network ? (networkRequested ? 'partial' : 'not_requested')
      : network.archiveError || network.droppedFlows || network.inflight || network.observedRequestsComplete === false ? 'partial' : 'complete';
    return EvidenceBundleSchema.parse({
      id: id('evidence'),
      attemptId: this.attemptId,
      observationIds: [...new Set(this.observationIds)],
      actionEventIds: [...new Set(this.actionEventIds)],
      networkFlowIds: network?.flows.map(flow => flow.id) ?? [],
      artifacts: [...new Set(this.artifacts)],
      completeness: {device: this.observationIds.length > 0, screenshots: this.screenshots > 0, network: networkStatus, video},
      warnings: [...new Set(this.warnings)],
      createdAt: new Date().toISOString(),
    });
  }
}

export class VerdictEngine {
  evaluate(check: Check, observation: Observation | undefined, network: NetworkObservation | undefined): CheckResult {
    return evaluate(check, observation, network);
  }
}

class UnknownActionOutcomeError extends Error {
  constructor(message: string, options?: ErrorOptions) { super(message, options); this.name = 'UnknownActionOutcomeError'; }
}

export class CaseExecutor {
  private actions = 0;
  constructor(
    private readonly driver: Driver,
    private readonly collector: EvidenceCollector,
    private readonly verdicts: VerdictEngine,
    private readonly spec: RunSpec,
    private readonly traffic?: TrafficProvider,
  ) {}

  private assertBudget(deadline: number) {
    if (Date.now() >= deadline) throw new ActionRejectedError('Run timeout reached before the next action');
    if (this.actions >= this.spec.maxActions) throw new ActionRejectedError('Run action budget exhausted');
  }

  private async observe(options: {screenshot?: boolean; tree?: boolean} = {}) {
    const observation = await this.driver.observe(options);
    return this.collector.observation(observation);
  }

  private async observeAfterLaunch(deadline: number) {
    const launchDeadline = Math.min(deadline, Date.now() + 15_000);
    while (true) {
      try { return await this.observe({screenshot: true, tree: true}); }
      catch (error) {
        if (!(error instanceof ObservationUnavailableError) || Date.now() >= launchDeadline) throw error;
        await new Promise(resolve => setTimeout(resolve, 100));
      }
    }
  }

  private async dispatch(action: Action, observed: Observation, step: TestStep) {
    this.assertBudget(Number.MAX_SAFE_INTEGER);
    const intent = await this.collector.action('action_intent', {caseStepId: step.id, action});
    try {
      await this.driver.act(action, observed);
      this.actions++;
      await this.collector.action('action_completed', {intentId: intent.id, caseStepId: step.id, actionType: action.type});
    } catch (error) {
      const rejected = error instanceof ActionRejectedError;
      await this.collector.action('action_failed', {
        intentId: intent.id,
        caseStepId: step.id,
        actionType: action.type,
        dispatched: rejected ? false : 'unknown',
        error: error instanceof Error ? error.message : String(error),
      });
      if (rejected) throw error;
      throw new UnknownActionOutcomeError(error instanceof Error ? error.message : String(error), {cause: error});
    }
  }

  private async perform(step: TestStep, current: Observation | undefined, deadline: number): Promise<Observation> {
    if (Date.now() >= deadline) throw new ActionRejectedError('Run timeout reached before the next step');
    const action = step.action;
    if (action.type === 'observe') return this.observe({screenshot: action.screenshot, tree: action.tree});

    if (action.type === 'webview') {
      if (!this.driver.webview) throw new ActionRejectedError('Selected platform does not expose a WebView channel');
      const mutating = action.action.type === 'click' || action.action.type === 'fill';
      if (mutating) this.assertBudget(deadline);
      const intent = await this.collector.action('webview_intent', {caseStepId: step.id, action: action.action});
      let mutationCall = false;
      try {
        const plannedAction = action.action;
        let resolved: any = plannedAction;
        if (plannedAction.type !== 'list') {
          const catalog: any = await this.driver.webview(this.spec.appId, {type: 'list'});
          const matches = Array.isArray(catalog?.targets) ? catalog.targets.filter((target: any) => target?.url === plannedAction.targetUrl) : [];
          if (matches.length !== 1 || typeof matches[0]?.id !== 'string') throw new ActionRejectedError('WebView target URL is missing or ambiguous; no mutation dispatched');
          const {targetUrl: _targetUrl, ...planned} = plannedAction;
          resolved = {...planned, targetId: matches[0].id};
          mutationCall = mutating;
        }
        const result = await this.driver.webview(this.spec.appId, resolved);
        if (mutating) this.actions++;
        await this.collector.action('webview_completed', {intentId: intent.id, caseStepId: step.id, actionType: action.action.type, result});
      } catch (error) {
        const rejected = error instanceof ActionRejectedError;
        await this.collector.action('webview_failed', {intentId: intent.id, caseStepId: step.id, actionType: action.action.type, dispatched: rejected || !mutationCall ? false : 'unknown', error: error instanceof Error ? error.message : String(error)});
        if (mutationCall && !rejected) throw new UnknownActionOutcomeError(error instanceof Error ? error.message : String(error), {cause: error});
        throw error;
      }
      return mutating || !current ? this.observe({screenshot: true, tree: true}) : current;
    }

    if (['tap', 'fill', 'long_press', 'double_tap', 'wait_for'].includes(action.type)) {
      const targetAction = action as Extract<typeof action, {selector: unknown; timeoutMs: number}>;
      const target = await waitForTarget(
        () => this.observe({screenshot: false, tree: true}),
        targetAction.selector,
        {timeoutMs: Math.min(targetAction.timeoutMs, Math.max(0, deadline - Date.now())), actionable: action.type !== 'wait_for', appId: this.spec.appId, initialObservation: current},
      );
      if (action.type === 'wait_for') return target.observation;
      const deviceAction: Action = action.type === 'tap'
        ? {type: 'tap', observationId: target.observation.id, elementId: target.element.id}
        : action.type === 'fill'
          ? {type: 'fill', observationId: target.observation.id, elementId: target.element.id, selector: action.selector, text: action.text}
          : action.type === 'long_press'
            ? {type: 'long_press', observationId: target.observation.id, elementId: target.element.id, durationMs: action.durationMs}
            : {type: 'double_tap', observationId: target.observation.id, elementId: target.element.id};
      await this.dispatch(deviceAction, target.observation, step);
      return this.observe({screenshot: true, tree: true});
    }

    const observed = current ?? await this.observe({screenshot: true, tree: true});
    const deviceAction: Action = action.type === 'open_url'
      ? {type: 'open_url', observationId: observed.id, url: action.url}
      : action.type === 'swipe'
        ? {type: 'swipe', observationId: observed.id, fromX: action.fromX, fromY: action.fromY, toX: action.toX, toY: action.toY, durationMs: action.durationMs}
        : action.type === 'wait'
          ? {type: 'wait', milliseconds: action.milliseconds}
          : action.type === 'background'
            ? {type: 'background', observationId: observed.id, milliseconds: action.milliseconds}
            : {type: 'back', observationId: observed.id};
    await this.dispatch(deviceAction, observed, step);
    return this.observe({screenshot: true, tree: true});
  }

  private async evaluateChecks(checks: Check[], observation: Observation | undefined, existing: Map<string, CheckResult>) {
    const delay = Math.max(0, ...checks.map(check => check.window?.minDurationMs ?? 0));
    if (delay) await new Promise(resolve => setTimeout(resolve, delay));
    const needsNetwork = checks.some(check => !['ui_text', 'ui_element', 'ui_geometry', 'foreground', 'visual'].includes(check.kind));
    const network = needsNetwork ? await this.traffic?.snapshot() : undefined;
    let visualObservation = observation;
    if (checks.some(check => check.kind === 'visual') && !visualObservation?.screenshot) visualObservation = await this.observe({screenshot: true, tree: false});
    const results: CheckResult[] = [];
    for (const check of checks) {
      if (check.window?.afterCheckId && !existing.has(check.window.afterCheckId)) {
        results.push({checkId: check.id, verdict: 'blocked', description: check.description, expected: check.expected, evidenceIds: [], reason: `Missing anchor check ${check.window.afterCheckId}`});
      } else results.push(this.verdicts.evaluate(check, check.kind === 'visual' ? visualObservation : observation, network));
    }
    for (const result of results) existing.set(result.checkId, result);
    return results;
  }

  async execute(testCase: TestCase, scenario?: Scenario, deadline = Date.now() + this.spec.timeoutMs): Promise<CaseResult> {
    if (testCase.preconditions.length || testCase.unresolved.length) return {
      caseId: testCase.id,
      scenarioId: scenario?.id ?? null,
      status: 'blocked',
      verdict: 'blocked',
      checks: [],
      error: [...testCase.preconditions, ...testCase.unresolved].join('; '),
    };
    const checkResults = new Map<string, CheckResult>();
    let current: Observation | undefined;
    try {
      const launched = await this.driver.launch(this.spec.appId, this.spec.restartApp);
      await this.collector.action('app_launched', {caseId: testCase.id, appId: this.spec.appId, result: launched ?? null});
      current = await this.observeAfterLaunch(deadline);
      if (current.appId !== this.spec.appId) throw new ActionRejectedError(`Foreground App is ${current.appId || '(unknown)'}, expected ${this.spec.appId}`);
      for (const step of testCase.steps) {
        current = await this.perform(step, current, deadline);
        const checkpoints = testCase.checks.filter(check => check.phase === 'after_step' && check.afterStepId === step.id);
        if (checkpoints.length) await this.evaluateChecks(checkpoints, current, checkResults);
      }
      current = await this.observe({screenshot: true, tree: true});
      await this.evaluateChecks(testCase.checks.filter(check => check.phase === 'final'), current, checkResults);
      const ordered = testCase.checks.map(check => checkResults.get(check.id) ?? ({
        checkId: check.id,
        verdict: 'blocked' as const,
        description: check.description,
        expected: check.expected,
        evidenceIds: [],
        reason: 'Check was not reached',
      }));
      return {caseId: testCase.id, scenarioId: scenario?.id ?? null, status: 'completed', verdict: aggregate(ordered), checks: ordered};
    } catch (error) {
      const rejected = error instanceof ActionRejectedError;
      const unknown = error instanceof UnknownActionOutcomeError;
      return {
        caseId: testCase.id,
        scenarioId: scenario?.id ?? null,
        status: 'blocked',
        verdict: rejected ? 'blocked' : 'inconclusive',
        checks: [...checkResults.values()],
        error: error instanceof Error ? error.message : String(error),
        ...(unknown ? {outcome: 'action_unknown' as const} : {}),
      };
    }
  }
}

export class ReportBuilder {
  build(attempt: RunAttempt, evidence: EvidenceBundle, baseline?: TestReport): TestReport {
    const counts = {total: attempt.results.length, passed: 0, failed: 0, blocked: 0, inconclusive: 0};
    for (const result of attempt.results) counts[result.verdict]++;
    const regressions = baseline ? attempt.results.flatMap(result => {
      const previous = baseline.caseResults.find(candidate => candidate.caseId === result.caseId);
      return previous && previous.verdict !== result.verdict ? [{caseId: result.caseId, previous: previous.verdict, current: result.verdict}] : [];
    }) : [];
    return TestReportSchema.parse({
      id: id('report'),
      attemptId: attempt.id,
      projectId: attempt.projectId,
      planId: attempt.planId,
      verdict: attempt.verdict,
      caseResults: attempt.results,
      evidenceBundleId: evidence.id,
      summary: counts,
      baselineReportId: baseline?.id,
      regressions,
      createdAt: new Date().toISOString(),
    });
  }
}

export interface RunCoordinatorOptions {
  deviceProvider?: DeviceProvider;
  fixtureCompiler?: FixtureCompiler;
  verdictEngine?: VerdictEngine;
  reportBuilder?: ReportBuilder;
  trafficFactory?: (store: Store, attemptId: string, device: Device, driver: Driver, project: Project, scenario?: Scenario) => TrafficProvider;
}

export class RunCoordinator {
  private readonly deviceProvider: DeviceProvider;
  private readonly fixtureCompiler: FixtureCompiler;
  private readonly verdictEngine: VerdictEngine;
  private readonly reportBuilder: ReportBuilder;
  private readonly trafficFactory: NonNullable<RunCoordinatorOptions['trafficFactory']>;

  constructor(private readonly store: Store, options: RunCoordinatorOptions = {}) {
    this.deviceProvider = options.deviceProvider ?? new LocalDeviceProvider();
    this.fixtureCompiler = options.fixtureCompiler ?? new FixtureCompiler();
    this.verdictEngine = options.verdictEngine ?? new VerdictEngine();
    this.reportBuilder = options.reportBuilder ?? new ReportBuilder();
    this.trafficFactory = options.trafficFactory ?? ((...args) => new GoTrafficProvider(...args));
  }

  async run(input: RunSpec, project: Project, plan: TestPlan, scenario?: Scenario, baseline?: TestReport): Promise<TestReport> {
    const spec = RunSpecSchema.parse(input);
    if (spec.projectId !== project.id || spec.planId !== plan.id || plan.projectId !== project.id) throw new Error('RunSpec project/plan identity mismatch');
    if (plan.project.appId !== project.appId || plan.project.platform !== project.platform || plan.project.businessProfile !== project.businessProfile) throw new Error('Project identity changed after the TestPlan was frozen');
    if (spec.appId !== project.appId || spec.platform !== project.platform) throw new Error('RunSpec App identity differs from the project');
    if (Boolean(spec.scenarioId) !== Boolean(scenario) || scenario && spec.scenarioId !== scenario.id) throw new Error('RunSpec scenario identity mismatch');
    if (scenario && !spec.captureNetwork) throw new Error('Fixture scenarios require explicit network capture');
    const cases = this.fixtureCompiler.compile(project, plan, spec.caseIds, scenario);
    const selected = (await this.deviceProvider.list()).find(device => device.id === spec.deviceId);
    if (!selected || selected.status !== 'device') throw new Error(`Selected device is not ready: ${spec.deviceId}`);
    if (selected.platform !== spec.platform) throw new Error('Selected device platform differs from RunSpec');

    const attempt = RunAttemptSchema.parse({
      id: id('attempt'),
      specId: spec.id,
      projectId: project.id,
      planId: plan.id,
      device: selected,
      status: 'running',
      verdict: 'inconclusive',
      results: [],
      startedAt: new Date().toISOString(),
    });
    await this.store.put('run-specs', spec.id, spec, true);
    await this.store.put('run-attempts', attempt.id, attempt);
    const collector = new EvidenceCollector(this.store, attempt.id);
    await this.store.event(attempt.id, 'attempt_started', {specId: spec.id, planId: plan.id, device: selected});

    let release: (() => Promise<void>) | undefined;
    let driver: Driver | undefined;
    let traffic: TrafficProvider | undefined;
    let stopCapture: (() => Promise<string[]>) | undefined;
    let network: NetworkObservation | undefined;
    const networkSupported = selected.platform === 'android';
    let video: EvidenceBundle['completeness']['video'] = spec.captureVideo ? 'partial' : 'not_requested';
    const cleanupErrors: unknown[] = [];
    try {
      release = await this.deviceProvider.acquire(this.store, selected.id);
      driver = this.deviceProvider.open(selected);
      if (driver.appIdentity) {
        const identity = await driver.appIdentity(spec.appId, {strong: true});
        await this.store.event(attempt.id, 'app_identity', identity);
      } else collector.warn('Platform driver does not expose installed build identity');
      if (spec.captureNetwork) {
        if (networkSupported) {
          traffic = this.trafficFactory(this.store, attempt.id, selected, driver, project, scenario);
          await traffic.start();
        } else collector.warn(`${selected.platform} network capture is unsupported; network checks cannot pass`);
      }
      if (spec.captureVideo) {
        try { stopCapture = await driver.startCapture(this.store, attempt.id); }
        catch (error) {
          video = 'unsupported';
          collector.warn(`Video capture unavailable: ${error instanceof Error ? error.message : String(error)}`);
        }
      }
      const executor = new CaseExecutor(driver, collector, this.verdictEngine, spec, traffic);
      const deadline = Date.now() + spec.timeoutMs;
      for (const [index, testCase] of cases.entries()) {
        if (Date.now() >= deadline) {
          attempt.results.push({caseId: testCase.id, scenarioId: scenario?.id ?? null, status: 'blocked', verdict: 'blocked', checks: [], error: 'Run timeout reached'});
          continue;
        }
        const result = await executor.execute(testCase, scenario, deadline);
        attempt.results.push(result);
        if (result.outcome === 'action_unknown') {
          for (const remaining of cases.slice(index + 1)) attempt.results.push({caseId: remaining.id, scenarioId: scenario?.id ?? null, status: 'blocked', verdict: 'blocked', checks: [], error: 'A previous device action has an unknown outcome; no further actions were dispatched'});
          break;
        }
      }
      attempt.verdict = aggregate(attempt.results);
      attempt.status = attempt.results.some(result => result.status === 'blocked') ? 'blocked' : 'completed';
    } catch (error) {
      attempt.status = 'blocked';
      attempt.verdict = 'inconclusive';
      attempt.error = error instanceof Error ? error.message : String(error);
    } finally {
      if (stopCapture) {
        try {
          const paths = await stopCapture();
          collector.addArtifacts(paths);
          video = paths.length ? 'complete' : 'partial';
          if (!paths.length) collector.warn('Video capture produced no retained artifact');
        } catch (error) {
          video = 'partial';
          collector.warn(`Video capture cleanup failed: ${error instanceof Error ? error.message : String(error)}`);
          cleanupErrors.push(error);
        }
      }
      if (traffic) {
        try { network = await traffic.snapshot(); } catch (error) {
          collector.warn(`Network snapshot failed: ${error instanceof Error ? error.message : String(error)}`);
          cleanupErrors.push(error);
        }
        try { await traffic.close(); } catch (error) { cleanupErrors.push(error); }
      }
      if (driver) try { await driver.close?.(); } catch (error) { cleanupErrors.push(error); }
      if (release) try { await release(); } catch (error) { cleanupErrors.push(error); }
    }

    attempt.endedAt = new Date().toISOString();
    attempt.cleanup = cleanupErrors.length
      ? {status: 'failed', reason: cleanupErrors.map(error => error instanceof Error ? error.message : String(error)).join('; '), updatedAt: attempt.endedAt}
      : {status: 'complete', updatedAt: attempt.endedAt};
    if (cleanupErrors.length && attempt.verdict === 'passed') attempt.verdict = 'inconclusive';
    if (cleanupErrors.length) attempt.status = 'blocked';
    const evidence = collector.bundle(network, video, spec.captureNetwork, networkSupported);
    attempt.evidenceBundleId = evidence.id;
    await this.store.put('evidence-bundles', evidence.id, evidence, true);
    await this.store.put('run-attempts', attempt.id, RunAttemptSchema.parse(attempt));
    await this.store.event(attempt.id, 'attempt_finished', {status: attempt.status, verdict: attempt.verdict, evidenceBundleId: evidence.id, cleanup: attempt.cleanup});
    const report = this.reportBuilder.build(attempt, evidence, baseline);
    await this.store.put('test-reports', report.id, report, true);
    return report;
  }
}
