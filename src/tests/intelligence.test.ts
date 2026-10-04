import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp, rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import type {Action, Device, Observation} from '@vela/device/protocol';
import type {Driver} from '@vela/device/integration';
import {
  ExplorationCoordinator,
  GenericTestProfile,
  ProjectSchema,
  freezeExploration,
  type DeviceProvider,
  type ExplorationDecision,
  type WrightModel,
} from '@vela/wright';
import {Store} from '../store.js';
import {Service} from '../service.js';

const device: Device = {id: 'device_one', name: 'Phone', platform: 'android', kind: 'physical', status: 'device'};
const project = ProjectSchema.parse({id: 'generic_app', name: 'Generic App', appId: 'dev.vela.demo', platform: 'android', profileId: 'generic', updatedAt: new Date().toISOString()});
let sequence = 0;
function observation(): Observation {
  return {id: `obs_${++sequence}`, deviceId: device.id, at: new Date().toISOString(), appId: project.appId, width: 100, height: 200, tree: '{}', treeFormat: 'json', treeComplete: true,
    elements: [{id: 'go', resourceId: 'go', text: 'Go', description: '', className: 'Button', clickable: true, visible: true, enabled: true, bounds: [10, 10, 80, 50]}]};
}
class FakeDriver implements Driver {
  readonly device = device;
  actions: Action[] = [];
  closed = false;
  async launch() { return {mode: 'restarted' as const}; }
  async observe() { return observation(); }
  async act(action: Action) { this.actions.push(action); }
  async close() { this.closed = true; }
  async appIdentity(appId: string) { return {appId, source: 'fixture'}; }
  async startCapture() { return async () => []; }
}
class FakeDevices implements DeviceProvider {
  released = false;
  constructor(readonly driver: FakeDriver) {}
  async list() { return [device]; }
  open() { return this.driver; }
  async acquire() { return async () => { this.released = true; }; }
}
class ScriptedModel implements WrightModel {
  calls = 0;
  async plan(): Promise<never> { throw new Error('Planning is outside this scripted exploration test'); }
  async decide(): Promise<ExplorationDecision> {
    this.calls++;
    return this.calls === 1
      ? {status: 'action', rationale: 'Tap the observed Go button', action: {type: 'tap', selector: {resourceId: 'go'}, timeoutMs: 1000}}
      : {status: 'done', summary: 'Reached the intended state'};
  }
}

await test('VelaWright exploration uses guarded semantic actions and freezes only reviewed checks', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vela-wright-')), store = new Store(root); await store.init();
  const driver = new FakeDriver(), devices = new FakeDevices(driver), model = new ScriptedModel(), profile = new GenericTestProfile();
  try {
    const trace = await new ExplorationCoordinator(store, profile, model, {deviceProvider: devices}).explore({projectId: project.id, deviceId: device.id, goal: 'Tap Go', constraints: [], maxDecisions: 3, maxActions: 2, timeoutMs: 10000, restartApp: true}, project);
    assert.equal(trace.status, 'completed');
    assert.equal(trace.steps.length, 1);
    assert.equal(driver.actions.length, 1);
    assert.equal(driver.actions[0]?.type, 'tap');
    assert.equal(trace.cleanup.status, 'complete');
    assert.equal(devices.released, true);
    assert.equal(driver.closed, true);
    assert.equal(Object.hasOwn(trace, 'verdict'), false);
    const frozen = freezeExploration({explorationId: trace.id, title: 'Frozen Go flow', checks: [{id: 'foreground', kind: 'foreground', description: 'App remains foreground', target: project.appId, expected: project.appId}], sourceIds: []}, trace, project, profile);
    assert.equal(frozen.plan.project.profileId, 'generic');
    assert.equal(frozen.plan.cases[0]?.steps.length, 1);
    assert.equal(frozen.plan.cases[0]?.checks[0]?.expected, project.appId);
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('VelaWright refuses to freeze a completed exploration with no acknowledged action', () => {
  const profile = new GenericTestProfile(), now = new Date().toISOString();
  const trace: any = {id: 'exploration_empty', projectId: project.id, project: {appId: project.appId, platform: project.platform, profileId: project.profileId}, device, goal: 'Observe only', constraints: [], status: 'completed', steps: [], observationIds: ['obs_empty'], summary: 'done', startedAt: now, endedAt: now, cleanup: {status: 'complete'}};
  assert.throws(() => freezeExploration({explorationId: trace.id, title: 'Empty', checks: [{id: 'foreground', kind: 'foreground', description: 'foreground', target: project.appId, expected: project.appId}]}, trace, project, profile), /acknowledged actions/);
});

await test('Service exposes scripted exploration and freeze without external model credentials', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vela-service-explore-')), store = new Store(root);
  const driver = new FakeDriver(), devices = new FakeDevices(driver), model = new ScriptedModel();
  const service = new Service(store, {deviceProvider: devices, modelFactory: () => model});
  const {updatedAt: _updatedAt, ...projectInput} = project;
  try {
    await service.init();
    await service.call('project.save', projectInput);
    const trace: any = await service.call('exploration.execute', {projectId: project.id, deviceId: device.id, goal: 'Tap Go', constraints: [], maxDecisions: 3, maxActions: 2, timeoutMs: 10000, restartApp: true});
    const plan: any = await service.call('exploration.freeze', {explorationId: trace.id, title: 'Service frozen flow', checks: [{id: 'foreground', kind: 'foreground', description: 'App remains foreground', target: project.appId, expected: project.appId}], sourceIds: []});
    assert.equal(trace.status, 'completed');
    assert.equal(plan.cases[0]?.steps[0]?.action.type, 'tap');
    assert.equal((await service.call('exploration.list') as any[]).length, 1);
  } finally { await service.close(); await rm(root, {recursive: true, force: true}); }
});
