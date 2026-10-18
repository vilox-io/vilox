import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp, rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {
  AgentTraceSchema,
  agentTraceId,
  ProjectSchema,
  StepActionSchema,
  type AgentTrace,
  type TestPlan,
  type TestReport,
  type WrightModel
} from '@vilox/wright';
import {ActionRejectedError, type Driver, type DeviceAllocator} from '@vilox/device/integration';
import type {Action, Device, Observation} from '@vilox/device/protocol';
import {Service} from '../service.js';
import {Store} from '../store.js';

const device: Device = {
  id: 'replay-service-fixture',
  name: 'Replay service fixture',
  platform: 'android',
  kind: 'simulator',
  status: 'device'
};
const appId = 'dev.vilox.replay';

class ReplayDriver implements Driver {
  readonly device = device;
  readonly actions: Action[] = [];
  readonly launches: boolean[] = [];
  sequence = 0;
  closed = 0;
  done = false;
  startLabel = 'Go';
  failAction = false;
  failClose = false;

  reset(startLabel = 'Go') {
    this.startLabel = startLabel;
    this.done = false;
  }
  async launch(_appId: string, restartApp = false) {
    this.launches.push(restartApp);
    if (restartApp) this.done = false;
  }
  async observe(): Promise<Observation> {
    return {
      id: `replay_observation_${++this.sequence}`,
      deviceId: device.id,
      at: new Date().toISOString(),
      appId,
      width: 100,
      height: 200,
      tree: '{}',
      treeFormat: 'json',
      treeComplete: true,
      elements: [
        {
          id: 'go',
          resourceId: 'go',
          text: this.done ? 'Done' : this.startLabel,
          description: '',
          className: 'Button',
          role: 'button',
          clickable: true,
          visible: true,
          enabled: true,
          bounds: [10, 10, 80, 50]
        }
      ]
    };
  }
  async act(action: Action) {
    this.actions.push(action);
    if (this.failAction) throw new Error('Fixture input outcome is unknown');
    this.done = true;
  }
  async appIdentity(selectedAppId: string) {
    return {
      appId: selectedAppId,
      contentIdentity: {algorithm: 'sha256', scope: 'installed-bundle', digest: 'a'.repeat(64), files: 1}
    };
  }
  async runtimeContext() {
    return {
      os: 'android-fixture',
      display: '100x200',
      density: 'fixture-density',
      theme: 'fixture-light',
      font: '1.0',
      locale: 'fixture-en',
      appLocale: 'system'
    };
  }
  async close() {
    this.closed++;
    if (this.failClose) throw new Error('Fixture native cleanup is unconfirmed');
  }
  createRecording() {
    return {
      start: async () => {},
      quiesce: () => {},
      stop: async () => ({artifacts: [], source: 'fixture', mode: 'native' as const, completeness: 'partial' as const})
    };
  }
}

interface ReplayFixture {
  store: Store;
  service: Service;
  driver: ReplayDriver;
  calls: {list: number; open: number; acquire: number; release: number; model: number};
  controls: {allowModel: boolean};
}

async function fixture(work: (value: ReplayFixture) => Promise<void>) {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vilox-replay-service-')),
    store = new Store(root),
    driver = new ReplayDriver(),
    calls = {list: 0, open: 0, acquire: 0, release: 0, model: 0},
    controls = {allowModel: true};
  const model: WrightModel = {
    plan: async () => {
      throw new Error('The fixture uses explicit frozen cases');
    },
    decide: async ({history}) => {
      calls.model++;
      if (!controls.allowModel) throw new Error('Replay must not fall back to a model');
      return history.length
        ? {status: 'done', summary: 'The recorded action completed'}
        : {
            status: 'action',
            rationale: 'Tap the observed button',
            action: {type: 'tap', selector: {resourceId: 'go'}, timeoutMs: 1000}
          };
    }
  };
  const allocator: DeviceAllocator = {
    list: async () => {
      calls.list++;
      return [device];
    },
    open: () => {
      calls.open++;
      return driver;
    },
    acquire: async () => {
      calls.acquire++;
      return async () => {
        calls.release++;
      };
    }
  };
  const service = new Service(store, {profilePlugins: [], deviceAllocator: allocator, modelFactory: () => model});
  try {
    await service.init();
    await work({store, service, driver, calls, controls});
  } finally {
    driver.failClose = false;
    try {
      await service.close();
    } finally {
      store.close();
      await rm(root, {recursive: true, force: true});
    }
  }
}

async function makePlan(
  service: Service,
  options: {
    projectId?: string;
    appId?: string;
    caseId?: string;
    stepId?: string;
    goal?: string;
    constraints?: string[];
    deterministic?: boolean;
  } = {}
) {
  const projectId = options.projectId ?? 'replay_project',
    selectedAppId = options.appId ?? appId,
    action = StepActionSchema.parse(
      options.deterministic
        ? {type: 'back'}
        : {
            type: 'agent',
            goal: options.goal ?? 'Tap Go and finish',
            constraints: options.constraints ?? [],
            maxDecisions: 3,
            cache: 'fallback'
          }
    );
  return service.call<TestPlan>('plan.create', {
    project: {id: projectId, name: 'Replay project', appId: selectedAppId, platform: 'android'},
    request: {
      projectId,
      title: 'Frozen replay case',
      goal: 'Run the selected recorded task',
      cases: [
        {
          id: options.caseId ?? 'replay_case',
          title: 'Recorded task',
          goal: 'Run the recorded action',
          steps: [{id: options.stepId ?? 'agent_step', title: 'Recorded action', action}],
          checks: [{id: 'foreground', kind: 'foreground', description: 'Exact App', expected: selectedAppId}]
        }
      ]
    }
  });
}

function traceFor(plan: TestPlan): AgentTrace {
  const project = ProjectSchema.parse({...plan.projectSnapshot, updatedAt: plan.createdAt}),
    testCase = plan.cases[0]!,
    step = testCase.steps[0]!;
  if (step.action.type !== 'agent') throw new Error('The trace fixture requires an Agent step');
  const startFingerprint = 'b'.repeat(64),
    environmentHash = 'c'.repeat(64),
    at = new Date().toISOString();
  return AgentTraceSchema.parse({
    id: agentTraceId(project, testCase.id, step.id, step.action.goal, step.action.constraints, startFingerprint, environmentHash),
    projectId: project.id,
    caseId: testCase.id,
    stepId: step.id,
    goal: step.action.goal,
    constraints: step.action.constraints,
    environmentHash,
    startFingerprint,
    actions: [],
    complete: true,
    createdAt: at,
    updatedAt: at
  });
}

const replayInput = (plan: TestPlan, traceId: string) => ({
  planId: plan.id,
  traceId,
  deviceId: device.id,
  caseIds: ['replay_case']
});

async function assertNoExecution(f: ReplayFixture) {
  assert.deepEqual(f.calls, {list: 0, open: 0, acquire: 0, release: 0, model: 0});
  assert.deepEqual(f.driver.actions, []);
  assert.deepEqual(await f.store.keys('runtime-bindings'), []);
  assert.deepEqual(await f.store.keys('run-attempts'), []);
  assert.deepEqual((await f.service.state()).activeOperations, []);
}

async function recordTrace(f: ReplayFixture, plan: TestPlan) {
  const before = new Set(await f.store.keys('action-traces')),
    report = await f.service.call<TestReport>('run.execute', {planId: plan.id, deviceId: device.id});
  assert.equal(report.verdict, 'passed', JSON.stringify(report));
  const traces = (await f.store.list<AgentTrace>('action-traces')).filter((trace) => !before.has(trace.id));
  assert.equal(traces.length, 1);
  return traces[0]!;
}

for (const mismatch of ['project', 'case', 'step', 'goal', 'constraints', 'non-agent'] as const)
  test(`Service replay rejects a different frozen ${mismatch} before device discovery`, async () =>
    fixture(async (f) => {
      const source = await makePlan(f.service),
        trace = traceFor(source);
      await f.store.put('action-traces', trace.id, trace);
      const target = await makePlan(f.service, {
        ...(mismatch === 'project' ? {projectId: 'other_project', appId: 'dev.vilox.other', deterministic: true} : {}),
        ...(mismatch === 'case' ? {caseId: 'other_case'} : {}),
        ...(mismatch === 'step' ? {stepId: 'other_step'} : {}),
        ...(mismatch === 'goal' ? {goal: 'A different task'} : {}),
        ...(mismatch === 'constraints' ? {constraints: ['A different constraint']} : {}),
        ...(mismatch === 'non-agent' ? {deterministic: true} : {})
      });
      await assert.rejects(
        f.service.call('replay.profile.run', replayInput(target, trace.id)),
        (error) => error instanceof ActionRejectedError && /project identities|Agent step/.test(error.message)
      );
      await assertNoExecution(f);
    }));

for (const invalid of ['aliased', 'incomplete', 'identity'] as const)
  test(`Service replay rejects an ${invalid} trace before device discovery`, async () =>
    fixture(async (f) => {
      const plan = await makePlan(f.service),
        trace = traceFor(plan),
        stored = invalid === 'incomplete' ? {...trace, complete: false} : invalid === 'identity' ? {...trace, id: 'trace_spoofed'} : trace,
        key = invalid === 'aliased' ? 'trace_alias' : stored.id;
      await f.store.put('action-traces', key, stored);
      await assert.rejects(
        f.service.call('replay.profile.run', replayInput(plan, key)),
        (error) => error instanceof ActionRejectedError && /identity|complete Agent trace/.test(error.message)
      );
      await assertNoExecution(f);
    }));

test('Service replay requires the exact frozen plan record before device discovery', async () =>
  fixture(async (f) => {
    const plan = await makePlan(f.service),
      trace = traceFor(plan);
    await f.store.put('action-traces', trace.id, trace);
    await f.store.put('test-plans', 'plan_alias', plan, true);
    const {projectSnapshot: _snapshot, definition: _definition, ...legacy} = plan;
    await f.store.put('test-plans', 'plan_without_snapshot', {...legacy, id: 'plan_without_snapshot'}, true);
    for (const planId of ['plan_alias', 'plan_without_snapshot'])
      await assert.rejects(
        f.service.call('replay.profile.run', {...replayInput(plan, trace.id), planId}),
        /selected frozen plan identity/
      );
    await assertNoExecution(f);
  }));

test('Service replays a trace generated by its normal run and preserves explicit launch choices', async () =>
  fixture(async (f) => {
    const plan = await makePlan(f.service),
      trace = await recordTrace(f, plan),
      modelCalls = f.calls.model;
    f.controls.allowModel = false;
    for (const restartApp of [undefined, true]) {
      f.driver.reset();
      const report = await f.service.call<TestReport>('replay.profile.run', {
        ...replayInput(plan, trace.id),
        ...(restartApp === undefined ? {} : {restartApp})
      });
      assert.equal(report.verdict, 'passed', JSON.stringify(report));
      const events = await f.store.events(report.attemptId);
      assert.ok(events.some((event) => event.type === 'agent_replay_completed' && (event.data as {traceId?: string}).traceId === trace.id));
      assert.equal(events.some((event) => event.type === 'model_call_started'), false);
    }
    assert.equal(f.calls.model, modelCalls);
    assert.equal(f.driver.actions.length, 3);
    assert.deepEqual(f.driver.launches, [false, false, true]);
    assert.equal(f.driver.closed, 3);
    assert.equal(f.calls.acquire, 3);
    assert.equal(f.calls.release, 3);
    assert.deepEqual(await f.store.get('action-traces', trace.id), trace);
  }));

test('Service refuses a different valid start-state cache instead of substituting it for the requested trace', async () =>
  fixture(async (f) => {
    const plan = await makePlan(f.service),
      original = await recordTrace(f, plan);
    f.driver.reset('Other start');
    const alternate = await recordTrace(f, plan);
    assert.notEqual(original.id, alternate.id);
    assert.equal(original.environmentHash, alternate.environmentHash);
    const indexes = await f.store.list('agent-trace-indexes'),
      traces = await f.store.list('action-traces'),
      modelCalls = f.calls.model,
      actions = f.driver.actions.length;
    f.controls.allowModel = false;
    f.driver.reset('Other start');
    const refused = await f.service.call<TestReport>('replay.profile.run', replayInput(plan, original.id));
    assert.equal(refused.verdict, 'blocked', JSON.stringify(refused));
    assert.match(refused.caseResults[0]!.error!, /Requested replay Trace differs/);
    assert.equal(refused.caseResults[0]!.outcome, undefined);
    assert.equal(f.driver.actions.length, actions);
    assert.equal(f.calls.model, modelCalls);
    assert.equal((await f.store.get<{cleanup: {status: string}}>('run-attempts', refused.attemptId)).cleanup.status, 'complete');
    assert.equal((await f.store.events(refused.attemptId)).some((event) => event.type === 'agent_replay_started' || event.type === 'model_call_started'), false);
    const matching = await f.service.call<TestReport>('replay.profile.run', replayInput(plan, alternate.id));
    assert.equal(matching.verdict, 'passed', JSON.stringify(matching));
    assert.equal(f.driver.actions.length, actions + 1);
    assert.equal(f.calls.model, modelCalls);
    assert.deepEqual(await f.store.list('agent-trace-indexes'), indexes);
    assert.deepEqual(await f.store.list('action-traces'), traces);
  }));

test('Service pins the validated trace contents when the shared record changes before native execution', async () =>
  fixture(async (f) => {
    const plan = await makePlan(f.service),
      trace = await recordTrace(f, plan),
      changed = {...trace, actions: [...trace.actions, ...trace.actions]},
      get = f.store.get.bind(f.store),
      actions = f.driver.actions.length,
      modelCalls = f.calls.model;
    let traceReads = 0;
    f.store.get = async <T>(kind: string, key: string): Promise<T> => {
      const value = await get<T>(kind, key);
      if (kind === 'action-traces' && key === trace.id && ++traceReads === 1)
        await f.store.put('action-traces', trace.id, changed);
      return value;
    };
    f.controls.allowModel = false;
    f.driver.reset();
    try {
      const report = await f.service.call<TestReport>('replay.profile.run', replayInput(plan, trace.id));
      assert.equal(report.verdict, 'passed', JSON.stringify(report));
      assert.equal(traceReads, 1);
      assert.equal(f.driver.actions.length, actions + 1);
      assert.equal(f.calls.model, modelCalls);
      assert.deepEqual(await get('action-traces', trace.id), changed);
    } finally {
      f.store.get = get;
    }
  }));

test('Service trace binding preserves unknown input accounting without replay or model fallback', async () =>
  fixture(async (f) => {
    const plan = await makePlan(f.service),
      trace = await recordTrace(f, plan),
      actions = f.driver.actions.length,
      modelCalls = f.calls.model;
    f.driver.reset();
    f.driver.failAction = true;
    f.controls.allowModel = false;
    const report = await f.service.call<TestReport>('replay.profile.run', replayInput(plan, trace.id));
    assert.equal(report.verdict, 'inconclusive', JSON.stringify(report));
    assert.equal(report.caseResults[0]!.outcome, 'action_unknown');
    assert.equal(f.driver.actions.length, actions + 1);
    assert.equal(f.calls.model, modelCalls);
    assert.equal((await f.store.events(report.attemptId)).filter((event) => event.type === 'action_intent').length, 1);
    assert.equal((await f.store.get<{cleanup: {status: string}}>('run-attempts', report.attemptId)).cleanup.status, 'complete');
    assert.equal(f.calls.release, 2);
  }));

test('Service trace binding retains failed native cleanup and never upgrades the replay verdict', async () =>
  fixture(async (f) => {
    const plan = await makePlan(f.service),
      trace = await recordTrace(f, plan),
      actions = f.driver.actions.length,
      modelCalls = f.calls.model;
    f.driver.reset();
    f.driver.failClose = true;
    f.controls.allowModel = false;
    const report = await f.service.call<TestReport>('replay.profile.run', replayInput(plan, trace.id));
    assert.equal(report.verdict, 'inconclusive', JSON.stringify(report));
    assert.equal((await f.store.get<{cleanup: {status: string}}>('run-attempts', report.attemptId)).cleanup.status, 'failed');
    assert.equal((await f.service.state()).pendingCleanup.length, 1);
    assert.equal(f.calls.release, 1);
    assert.equal(f.driver.actions.length, actions + 1);
    assert.equal(f.calls.model, modelCalls);
  }));
