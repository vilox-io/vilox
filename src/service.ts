import {ActionSchema, ProjectSchema, RunSpecSchema, ScenarioSchema, TestRequestInputSchema, TestRequestSchema, type Observation, type Project, type Scenario, type SourceDocument, type TestPlan, type TestReport} from './contracts.js';
import {LocalDeviceProvider, RunCoordinator, TestPlanner} from './automation.js';
import {modelProvider} from './model.js';
import {doctor} from './diagnostics.js';
import {readSource} from './intake.js';
import {bytesHash, id, Store} from './store.js';
import {validateScenario} from './scenarios.js';
import {createScenario} from './scenarios.js';
import {listAdFixtures, readAdFixture} from './ad-fixture-catalog.js';
import {createPlacementScenario} from './placement-recipes.js';
import {createSplashScenario} from './splash-recipes.js';
import {parseMockJson} from './mock-intake.js';
import {baselineFromFlow, readBaseline} from './baselines.js';
import {trafficReport} from './traffic.js';
import {helperStatus, installHelper} from './helper-install.js';
import {prepareCertificate} from './certificates.js';
import {NetworkWorker} from './network.js';
import {importLocalBapis} from './local-bapis.js';
import {protocolQuery} from './protocol-query.js';
import {parseExactJSON} from './exact-json.js';
import {z} from 'zod';
import path from 'node:path';
import {readFile} from 'node:fs/promises';
import {ObservationUnavailableError, type Driver} from '@vela/device/integration';
import type {Device} from '@vela/device/protocol';

const ProjectInputSchema = ProjectSchema.omit({updatedAt: true});
const PlanCreateSchema = z.object({project: ProjectInputSchema.optional(), request: TestRequestInputSchema}).strict();
const RunInputSchema = z.object({
  planId: z.string().min(1),
  deviceId: z.string().min(1),
  caseIds: z.array(z.string().min(1)).optional(),
  scenarioId: z.string().min(1).optional(),
  captureNetwork: z.boolean().optional(),
  captureVideo: z.boolean().default(false),
  restartApp: z.boolean().default(true),
  baselineReportId: z.string().min(1).optional(),
}).strict();

interface DebugSession {
  id: string;
  device: Device;
  appId: string;
  driver: Driver;
  release: () => Promise<void>;
  observation: Observation;
  startedAt: string;
}

export class Service {
  private readonly deviceProvider = new LocalDeviceProvider();
  private readonly debugSessions = new Map<string, DebugSession>();
  private closing?: Promise<void>;
  private closed = false;

  constructor(readonly store: Store) {}

  async init() { await this.store.init(); }

  private assertOpen() {
    if (this.closed || this.closing) throw new Error('Vela service is shutting down');
  }

  private async project(idValue: unknown) {
    return ProjectSchema.parse(await this.store.get<Project>('projects', z.string().min(1).parse(idValue)));
  }

  private async saveProject(input: unknown) {
    const value = ProjectSchema.parse({...ProjectInputSchema.parse(input), updatedAt: new Date().toISOString()});
    await this.store.put('projects', value.id, value);
    return value;
  }

  private async createPlan(input: unknown) {
    const value = PlanCreateSchema.parse(input);
    const project = value.project ? await this.saveProject(value.project) : await this.project(value.request.projectId);
    if (value.request.projectId !== project.id) throw new Error('Plan request and project identities differ');
    const request = TestRequestSchema.parse({...value.request, id: id('request'), createdAt: new Date().toISOString()});
    const sources: SourceDocument[] = [];
    for (const sourceId of request.sourceIds) sources.push(await this.store.get<SourceDocument>('sources', sourceId));
    const plan = await new TestPlanner(modelProvider(project)).plan(project, request, sources);
    await this.store.put('test-requests', request.id, request, true);
    await this.store.put('test-plans', plan.id, plan, true);
    return plan;
  }

  private async importSource(filePath: string) {
    const source = await readSource(path.resolve(filePath));
    const sourceId = id('source');
    const images: Record<string, string> = {}, published = new Map<string, string>();
    for (const [name, encoded] of Object.entries(source.images)) {
      const bytes = Buffer.from(encoded, 'base64'), extension = path.extname(name).toLowerCase();
      if (!['.png', '.jpg', '.jpeg', '.webp'].includes(extension)) throw new Error(`Unsupported source image: ${name}`);
      const key = `${bytesHash(bytes)}${extension}`;
      let artifact = published.get(key);
      if (!artifact) { artifact = await this.store.blob(sourceId, `image-${key}`, bytes); published.set(key, artifact); }
      images[name] = artifact;
    }
    await this.store.put('sources', sourceId, {...source, images}, true);
    return {sourceId, name: source.name, hash: source.hash, topicCount: source.topics.length, imageCount: Object.keys(source.images).length};
  }

  private async executeRun(input: unknown, requireBaseline = false) {
    const value = RunInputSchema.parse(input);
    if (requireBaseline && !value.baselineReportId) throw new Error('Regression execution requires baselineReportId');
    const plan = await this.store.get<TestPlan>('test-plans', value.planId);
    const project = await this.project(plan.projectId);
    const scenario = value.scenarioId ? ScenarioSchema.parse(await this.store.get<Scenario>('scenarios', value.scenarioId)) : undefined;
    const baseline = value.baselineReportId ? await this.store.get<TestReport>('test-reports', value.baselineReportId) : undefined;
    if (baseline && (baseline.projectId !== project.id || baseline.planId !== plan.id)) throw new Error('Baseline report belongs to another project or plan');
    const spec = RunSpecSchema.parse({
      id: id('run'),
      projectId: project.id,
      planId: plan.id,
      caseIds: value.caseIds ?? plan.cases.map(testCase => testCase.id),
      deviceId: value.deviceId,
      appId: project.appId,
      platform: project.platform,
      scenarioId: scenario?.id,
      captureNetwork: value.captureNetwork ?? Boolean(scenario),
      captureVideo: value.captureVideo,
      restartApp: value.restartApp,
      timeoutMs: project.timeoutSeconds * 1000,
      maxActions: project.maxActions,
      createdAt: new Date().toISOString(),
    });
    return new RunCoordinator(this.store).run(spec, project, plan, scenario, baseline);
  }

  private publicObservation(observation: Observation) {
    return {
      ...observation,
      screenshot: observation.screenshot,
      tree: observation.tree,
      elementCount: observation.elements.length,
    };
  }

  private async debugStart(input: unknown) {
    const value = z.object({deviceId: z.string().min(1), appId: z.string().regex(/^[A-Za-z0-9_.-]+$/), restartApp: z.boolean().default(false)}).strict().parse(input);
    const device = (await this.deviceProvider.list()).find(candidate => candidate.id === value.deviceId);
    if (!device || device.status !== 'device') throw new Error('Selected device is not ready');
    const release = await this.deviceProvider.acquire(this.store, device.id);
    let driver: Driver | undefined;
    try {
      driver = this.deviceProvider.open(device);
      const launch = await driver.launch(value.appId, value.restartApp);
      const deadline = Date.now() + 15_000;
      let observation: Observation;
      while (true) {
        try { observation = await driver.observe({screenshot: true, tree: true}); break; }
        catch (error) {
          if (!(error instanceof ObservationUnavailableError) || Date.now() >= deadline) throw error;
          await new Promise(resolve => setTimeout(resolve, 100));
        }
      }
      if (observation.appId !== value.appId) throw new Error(`Foreground App is ${observation.appId || '(unknown)'}`);
      const session: DebugSession = {id: id('debug'), device, appId: value.appId, driver, release, observation, startedAt: new Date().toISOString()};
      this.debugSessions.set(session.id, session);
      await this.store.event(session.id, 'debug_started', {device, appId: value.appId, launch});
      return {sessionId: session.id, device, appId: value.appId, observation: this.publicObservation(observation)};
    } catch (error) {
      try { await driver?.close?.(); } finally { await release(); }
      throw error;
    }
  }

  private debugSession(input: unknown) {
    const sessionId = z.string().min(1).parse(input);
    const session = this.debugSessions.get(sessionId);
    if (!session) throw new Error('Unknown debug session');
    return session;
  }

  private async debugObserve(input: unknown) {
    const value = z.object({sessionId: z.string().min(1), screenshot: z.boolean().default(true), tree: z.boolean().default(true)}).strict().parse(input);
    const session = this.debugSession(value.sessionId);
    const observation = await session.driver.observe({screenshot: value.screenshot, tree: value.tree});
    session.observation = observation;
    await this.store.event(session.id, 'debug_observation', {id: observation.id, appId: observation.appId, at: observation.at});
    return {sessionId: session.id, observation: this.publicObservation(observation)};
  }

  private async debugAct(input: unknown) {
    const value = z.object({sessionId: z.string().min(1), action: ActionSchema}).strict().parse(input);
    const session = this.debugSession(value.sessionId);
    await this.store.event(session.id, 'debug_action_intent', {action: value.action});
    try {
      await session.driver.act(value.action, session.observation);
      const observation = await session.driver.observe({screenshot: true, tree: true});
      session.observation = observation;
      await this.store.event(session.id, 'debug_action_completed', {type: value.action.type, observationId: observation.id});
      return {sessionId: session.id, observation: this.publicObservation(observation)};
    } catch (error) {
      await this.store.event(session.id, 'debug_action_failed', {type: value.action.type, outcome: 'not_replayed', error: error instanceof Error ? error.message : String(error)});
      throw error;
    }
  }

  private async closeDebug(sessionId: string) {
    const session = this.debugSession(sessionId);
    const errors: unknown[] = [];
    try { await session.driver.close?.(); } catch (error) { errors.push(error); }
    try { await session.release(); } catch (error) { errors.push(error); }
    if (!errors.length) this.debugSessions.delete(sessionId);
    if (errors.length) throw new AggregateError(errors, 'Debug session cleanup failed');
    await this.store.event(session.id, 'debug_closed', {});
    return {sessionId, closed: true};
  }

  async state() {
    const [projects, requests, plans, scenarios, attempts, reports] = await Promise.all([
      this.store.list<Project>('projects'),
      this.store.list('test-requests'),
      this.store.list<TestPlan>('test-plans'),
      this.store.list<Scenario>('scenarios'),
      this.store.list('run-attempts'),
      this.store.list<TestReport>('test-reports'),
    ]);
    return {
      product: {name: 'Vela', apiVersion: 1, profile: 'bilibili'},
      projects,
      requests,
      plans,
      scenarios: scenarios.map(scenario => ({id: scenario.id, name: scenario.name, projectId: scenario.projectId, caseIds: scenario.caseIds, ruleCount: scenario.rules.length, createdAt: scenario.createdAt})),
      attempts,
      reports,
      debugSessions: [...this.debugSessions.values()].map(session => ({id: session.id, device: session.device, appId: session.appId, startedAt: session.startedAt, observationId: session.observation.id})),
    };
  }

  async call(method: string, input: unknown = {}) {
    this.assertOpen();
    switch (method) {
      case 'service.info': return {product: {name: 'Vela', apiVersion: 1, profile: 'bilibili'}};
      case 'workspace.state': return this.state();
      case 'project.save': return this.saveProject(input);
      case 'project.get': return this.project((input as {id?: unknown})?.id);
      case 'project.list': return this.store.list<Project>('projects');
      case 'source.import': {
        const value = z.object({path: z.string().min(1)}).strict().parse(input);
        return this.importSource(value.path);
      }
      case 'source.list': return (await this.store.keys('sources')).map(sourceId => ({sourceId}));
      case 'plan.create': return this.createPlan(input);
      case 'plan.file': {
        const value = z.object({path: z.string().min(1)}).strict().parse(input);
        const document = z.object({project: ProjectInputSchema.optional(), request: TestRequestInputSchema, sourcePaths: z.array(z.string()).max(20).default([])}).strict().parse(parseExactJSON(await readFile(path.resolve(value.path), 'utf8')));
        const sourceIds = [...document.request.sourceIds];
        for (const sourcePath of document.sourcePaths) sourceIds.push((await this.importSource(sourcePath)).sourceId);
        return this.createPlan({project: document.project, request: {...document.request, sourceIds}});
      }
      case 'plan.get': return this.store.get('test-plans', z.object({id: z.string()}).parse(input).id);
      case 'plan.list': return this.store.list<TestPlan>('test-plans');
      case 'scenario.save': {
        const scenario = ScenarioSchema.parse(input);
        validateScenario(scenario);
        await this.store.put('scenarios', scenario.id, scenario, true);
        return scenario;
      }
      case 'scenario.get': return this.store.get('scenarios', z.object({id: z.string()}).parse(input).id);
      case 'scenario.list': return this.store.list<Scenario>('scenarios');
      case 'scenario.import': {
        const value = z.object({projectId: z.string(), name: z.string().min(1), text: z.string(), caseIds: z.array(z.string()).min(1)}).strict().parse(input);
        await this.project(value.projectId);
        const parsed = parseMockJson(value.text);
        if (parsed.kind !== 'rules') throw new Error('Scenario import requires explicit host/path rules, not an unbound response body');
        const scenario = createScenario(value.projectId, value.name, parsed.rules, [], value.caseIds);
        await this.store.put('scenarios', scenario.id, scenario, true);
        return scenario;
      }
      case 'scenario.placement': {
        const value = z.record(z.string(), z.unknown()).parse(input) as any;
        const scenario = createPlacementScenario(value);
        validateScenario(scenario);
        await this.store.put('scenarios', scenario.id, scenario, true);
        return scenario;
      }
      case 'scenario.splash': {
        const value = z.record(z.string(), z.unknown()).parse(input) as any;
        const scenario = createSplashScenario(value);
        validateScenario(scenario);
        await this.store.put('scenarios', scenario.id, scenario, true);
        return scenario;
      }
      case 'fixture.list': {
        const value = z.object({projectId: z.string()}).strict().parse(input);
        return listAdFixtures(await this.project(value.projectId));
      }
      case 'fixture.read': {
        const value = z.object({projectId: z.string(), id: z.string(), kind: z.string(), index: z.number().int().nonnegative()}).strict().parse(input);
        return readAdFixture(await this.project(value.projectId), value.id, value.kind as any, value.index);
      }
      case 'baseline.create': {
        const value = z.object({projectId: z.string(), attemptId: z.string(), flowId: z.string()}).strict().parse(input);
        return baselineFromFlow(this.store, await this.project(value.projectId), value.attemptId, value.flowId);
      }
      case 'baseline.read': {
        const value = z.object({projectId: z.string(), id: z.string(), field: z.string().default('')}).strict().parse(input);
        return readBaseline(this.store, await this.project(value.projectId), value.id, value.field);
      }
      case 'run.execute': return this.executeRun(input, false);
      case 'regress.execute': return this.executeRun(input, true);
      case 'run.get': return this.store.get('run-attempts', z.object({id: z.string()}).parse(input).id);
      case 'run.list': return this.store.list('run-attempts');
      case 'run.events': return this.store.events(z.object({id: z.string()}).parse(input).id);
      case 'run.traffic': return trafficReport(this.store, z.object({id: z.string()}).parse(input).id);
      case 'report.get': return this.store.get('test-reports', z.object({id: z.string()}).parse(input).id);
      case 'report.list': return this.store.list<TestReport>('test-reports');
      case 'devices': return this.deviceProvider.list();
      case 'doctor': return doctor();
      case 'helper.status': {
        const value = z.object({deviceId: z.string()}).strict().parse(input);
        const device = (await this.deviceProvider.list()).find(candidate => candidate.id === value.deviceId);
        if (!device) throw new Error('Unknown device');
        return helperStatus(device);
      }
      case 'helper.install': {
        const value = z.object({deviceId: z.string()}).strict().parse(input);
        const device = (await this.deviceProvider.list()).find(candidate => candidate.id === value.deviceId);
        if (!device) throw new Error('Unknown device');
        return installHelper(device, this.store);
      }
      case 'network.certificate': {
        const value = z.object({deviceId: z.string().optional()}).strict().parse(input);
        const device = value.deviceId ? (await this.deviceProvider.list()).find(candidate => candidate.id === value.deviceId) : undefined;
        if (value.deviceId && !device) throw new Error('Unknown device');
        const worker = new NetworkWorker(this.store);
        try { return await prepareCertificate(this.store, worker, device); }
        finally { await worker.stop(); }
      }
      case 'protocol.local-bapis': {
        const value = z.object({projectId: z.string(), root: z.string().optional()}).strict().parse(input);
        return importLocalBapis(this.store, await this.project(value.projectId), value.root);
      }
      case 'protocol.describe': {
        const value = z.object({projectId: z.string(), symbol: z.string().optional(), query: z.string().optional(), offset: z.number().optional(), limit: z.number().optional()}).strict().parse(input);
        return protocolQuery(this.store, await this.project(value.projectId), value);
      }
      case 'debug.start': return this.debugStart(input);
      case 'debug.observe': return this.debugObserve(input);
      case 'debug.act': return this.debugAct(input);
      case 'debug.close': return this.closeDebug(z.object({sessionId: z.string()}).parse(input).sessionId);
      default: throw new Error(`Unknown operation ${method}`);
    }
  }

  close(): Promise<void> {
    if (this.closed) return Promise.resolve();
    if (this.closing) return this.closing;
    const closing = (async () => {
      const errors: unknown[] = [];
      for (const sessionId of [...this.debugSessions.keys()]) try { await this.closeDebug(sessionId); } catch (error) { errors.push(error); }
      if (errors.length) throw new AggregateError(errors, 'Service cleanup failed');
      this.store.close();
      this.closed = true;
    })();
    this.closing = closing;
    void closing.then(() => { if (this.closing === closing) this.closing = undefined; }, () => { if (this.closing === closing) this.closing = undefined; });
    return closing;
  }
}
