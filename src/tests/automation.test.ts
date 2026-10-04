import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp, rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {ObservationUnavailableError, type Driver} from '@vela/device/integration';
import type {Action, Device, Observation} from '@vela/device/protocol';
import {GenericTestProfile, RunCoordinator, type DeviceProvider, type TrafficProvider} from '@vela/wright';
import {ProjectSchema, RunSpecSchema, TestPlanSchema, type NetworkObservation} from '@vela/wright';
import {Store} from '../store.js';

const device: Device = {id: 'android_physical', name: 'Android phone', platform: 'android', kind: 'physical', status: 'device'};
const now = () => new Date().toISOString();
function observation(sequence: number): Observation {
  return {id: `obs_${sequence}`, deviceId: device.id, at: now(), width: 1080, height: 2400, appId: 'com.example.demo', screenshot: Buffer.from(`png-${sequence}`).toString('base64'), tree: '<tree/>', treeFormat: 'xml', treeComplete: true, treeSource: 'fixture', elements: [{id: 'button', text: 'Go', description: '', resourceId: 'go', className: 'Button', clickable: true, visible: true, enabled: true, bounds: [100, 100, 400, 300]}]};
}
class FakeDriver implements Driver {
  readonly device = device;
  observations = 0;
  acts = 0;
  launches = 0;
  closes = 0;
  webviews: any[] = [];
  constructor(private readonly failAction = false, private pendingObservations = 0) {}
  async launch() { this.launches++; return {mode: 'restarted' as const}; }
  async observe() { if (this.pendingObservations-- > 0) throw new ObservationUnavailableError('launch pending'); return observation(++this.observations); }
  async act(_action: Action) { this.acts++; if (this.failAction) throw new Error('transport outcome unknown'); }
  async webview(_appId: string, action: any) { this.webviews.push(action); return action.type === 'list' ? {targets: [{id: 'runtime-target', title: 'fixture', url: 'https://example.test/page'}]} : {dispatched: true}; }
  async close() { this.closes++; }
  async startCapture() { return async () => []; }
}
class FakeDevices implements DeviceProvider {
  acquired = 0;
  released = 0;
  constructor(readonly driver: FakeDriver) {}
  async list() { return [device]; }
  open() { return this.driver; }
  async acquire() { this.acquired++; return async () => { this.released++; }; }
}
class FakeTraffic implements TrafficProvider {
  started = 0;
  closed = 0;
  constructor(readonly value: NetworkObservation) {}
  async start() { this.started++; }
  async snapshot() { return this.value; }
  async close() { this.closed++; }
}
const profile = new GenericTestProfile();
const project = ProjectSchema.parse({id: 'generic_android', name: 'Generic App', appId: 'com.example.demo', platform: 'android', profileId: 'generic', maxActions: 10, timeoutSeconds: 60, updatedAt: now()});
function plan(action: any, check: any) {
  return TestPlanSchema.parse({id: 'plan_one', requestId: 'request_one', projectId: project.id, project: {appId: project.appId, platform: project.platform, profileId: project.profileId}, title: 'Plan', sourceHash: 'a'.repeat(64), createdAt: now(), cases: [{id: 'case_one', title: 'Case', goal: 'Goal', preconditions: [], constraints: [], unresolved: [], sourceIds: [], steps: [{id: 'step_one', title: 'Step', action}], checks: [check]}]});
}
function spec(testPlan: ReturnType<typeof plan>, network = false) {
  return RunSpecSchema.parse({id: 'run_one', projectId: project.id, planId: testPlan.id, caseIds: testPlan.cases.map(testCase => testCase.id), deviceId: device.id, appId: project.appId, platform: 'android', captureNetwork: network, restartApp: true, captureVideo: false, timeoutMs: 60000, maxActions: 10, createdAt: now()});
}
async function workspace() { const root = await mkdtemp(path.join(os.tmpdir(), 'vela-run-')); const store = new Store(root); await store.init(); return {root, store}; }

await test('RunCoordinator produces a passing report and releases every owned resource', async () => {
  const {root, store} = await workspace();
  const driver = new FakeDriver(); const devices = new FakeDevices(driver);
  const testPlan = plan({type: 'observe', screenshot: true, tree: true}, {id: 'foreground', kind: 'foreground', description: 'foreground', target: project.appId, expected: project.appId});
  try {
    const report = await new RunCoordinator(store, profile, {deviceProvider: devices}).run(spec(testPlan), project, testPlan);
    assert.equal(report.verdict, 'passed');
    assert.equal(devices.acquired, 1); assert.equal(devices.released, 1); assert.equal(driver.closes, 1);
    const attempt: any = await store.get('run-attempts', report.attemptId);
    assert.equal(attempt.cleanup.status, 'complete');
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('launch readiness retries observation only and does not dispatch an action', async () => {
  const {root, store} = await workspace();
  const driver = new FakeDriver(false, 2); const devices = new FakeDevices(driver);
  const testPlan = plan({type: 'observe', screenshot: true, tree: true}, {id: 'foreground', kind: 'foreground', description: 'foreground', target: project.appId, expected: project.appId});
  try {
    const report = await new RunCoordinator(store, profile, {deviceProvider: devices}).run(spec(testPlan), project, testPlan);
    assert.equal(report.verdict, 'passed');
    assert.equal(driver.acts, 0);
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('a frozen plan cannot run after the project App identity changes', async () => {
  const {root, store} = await workspace();
  const driver = new FakeDriver(); const devices = new FakeDevices(driver);
  const testPlan = plan({type: 'observe', screenshot: true, tree: true}, {id: 'foreground', kind: 'foreground', description: 'foreground', target: project.appId, expected: project.appId});
  const changed = ProjectSchema.parse({...project, appId: 'com.example.changed', updatedAt: now()});
  const changedSpec = RunSpecSchema.parse({...spec(testPlan), appId: changed.appId});
  try {
    await assert.rejects(new RunCoordinator(store, profile, {deviceProvider: devices}).run(changedSpec, changed, testPlan), /Project identity changed/);
    assert.equal(devices.acquired, 0);
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('WebView steps resolve a frozen URL to one runtime target before mutation', async () => {
  const {root, store} = await workspace();
  const driver = new FakeDriver(); const devices = new FakeDevices(driver);
  const testPlan = plan({type: 'webview', action: {type: 'click', targetUrl: 'https://example.test/page', expectedUrl: 'https://example.test/page', selector: '#submit'}}, {id: 'foreground', kind: 'foreground', description: 'foreground', target: project.appId, expected: project.appId});
  try {
    const report = await new RunCoordinator(store, profile, {deviceProvider: devices}).run(spec(testPlan), project, testPlan);
    assert.equal(report.verdict, 'passed');
    assert.deepEqual(driver.webviews, [{type: 'list'}, {type: 'click', expectedUrl: 'https://example.test/page', selector: '#submit', targetId: 'runtime-target'}]);
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('unknown action outcome is attempted once and never replayed', async () => {
  const {root, store} = await workspace();
  const driver = new FakeDriver(true); const devices = new FakeDevices(driver);
  const first = plan({type: 'tap', selector: {resourceId: 'go'}, timeoutMs: 1000}, {id: 'visible', kind: 'ui_element', description: 'button exists', elementSelector: {resourceId: 'go'}, expected: true});
  const testPlan = TestPlanSchema.parse({...first, cases: [...first.cases, {...first.cases[0]!, id: 'case_two', steps: [{id: 'observe_two', title: 'Observe', action: {type: 'observe', screenshot: true, tree: true}}]}]});
  try {
    const report = await new RunCoordinator(store, profile, {deviceProvider: devices}).run(spec(testPlan), project, testPlan);
    assert.equal(driver.acts, 1);
    assert.equal(driver.launches, 1);
    assert.equal(report.verdict, 'inconclusive');
    assert.equal(report.caseResults[1]?.verdict, 'blocked');
    const events = await store.events(report.attemptId);
    assert.equal(events.filter(event => event.type === 'action_intent').length, 1);
    assert.equal(events.filter(event => event.type === 'action_failed').length, 1);
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('incomplete network evidence cannot produce a passing verdict', async () => {
  const {root, store} = await workspace();
  const driver = new FakeDriver(); const devices = new FakeDevices(driver);
  const traffic = new FakeTraffic({flows: [], inflight: 1, droppedFlows: 0, observedRequestsComplete: false});
  const testPlan = plan({type: 'observe', screenshot: false, tree: true}, {id: 'network', kind: 'network_count', description: 'one request', target: 'api.example.test/items', expected: 1, operator: 'equals'});
  try {
    const report = await new RunCoordinator(store, profile, {deviceProvider: devices, trafficFactory: () => traffic}).run(spec(testPlan, true), project, testPlan);
    assert.equal(report.verdict, 'inconclusive');
    const evidence: any = await store.get('evidence-bundles', report.evidenceBundleId);
    assert.equal(evidence.completeness.network, 'partial');
    assert.equal(traffic.started, 1); assert.equal(traffic.closed, 1);
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});
