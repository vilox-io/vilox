import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp, readFile} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {evaluateCondition} from '@vela/device/selectors';
import {DeviceClient} from '@vela/device/client';
import {DeviceSessionClient, openDeviceSession} from '@vela/device';
import {executeCase} from '@vela/wright';
import EvidenceReporter from '../../packages/wright/dist/reporter.js';
import {startDeviceDaemon} from '../../packages/device/dist/daemon.js';
import {runtimeFixture, LocalDriver} from './support/device-runtime-fixture.js';

const checks = [{id: 'download', description: 'button present', source: 'fixture requirement', condition: {selector: {text: '下载'}, state: 'visible' as const, timeoutMs: 100, stableMs: 0}}];
const spec = {id: 'one', title: 'one', timeoutMs: 1000, steps: [], checks};

async function setup(t: {after(fn: () => Promise<void>): void}) {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vela-layer-review-'));
  const device = {id: path.basename(root), name: 'fixture', platform: 'android' as const, kind: 'physical' as const, status: 'device'};
  const driver = new LocalDriver(device), daemon = await startDeviceDaemon(root, {discover: async () => [device], makeDriver: () => driver});
  const client = new DeviceClient(root);
  t.after(async () => { client.close(); await daemon.close(); });
  const session = new DeviceSessionClient(client, await client.call('open', {deviceId: device.id, appId: driver.appId, owner: 'review'}));
  return {driver, session, daemon, root, device};
}

test('shared condition semantics distinguish zero-area visibility, hidden presence, and missing scope', async t => {
  const {driver, session} = await setup(t);
  const original = driver.observe.bind(driver);
  const obs = await original(), target = obs.elements[1]!;
  target.bounds = [40, 40, 40, 80];
  assert.equal(evaluateCondition(obs, {selector: {text: '下载'}, state: 'visible'}).status, 'unmatched');
  target.visible = false;
  assert.equal(evaluateCondition(obs, {selector: {text: '下载'}, state: 'absent'}).status, 'unmatched');
  assert.equal(evaluateCondition(obs, {selector: {text: '下载', within: {text: 'missing'}}, state: 'absent'}).status, 'inconclusive');
  target.enabled = undefined;
  assert.equal(evaluateCondition(obs, {selector: {text: '下载'}, state: 'disabled'}).status, 'inconclusive');
  driver.observe = async () => { const o = await original(); o.elements[1]!.visible = false; return o; };
  const result = await executeCase(session, {...spec, checks: [{...checks[0]!, condition: {...checks[0]!.condition, state: 'absent'}}]});
  assert.equal(result.verdict, 'failed');
  await session.close();
});

test('wait tolerates a not-yet-present container and exposes targets beyond the compact limit', async t => {
  const {driver, session} = await setup(t);
  const original = driver.observe.bind(driver); let reads = 0;
  driver.observe = async () => {
    const obs = await original(); reads++;
    if (reads === 1) return {...obs, elements: []};
    const button = obs.elements[1]!;
    return {...obs, elements: [obs.elements[0]!, ...Array.from({length: 550}, (_, i) => ({...button, id: 'filler-' + i, text: 'filler-' + i, resourceId: 'filler-' + i, clickable: false, enabled: false, bounds: [0, 0, 0, 0] as [number, number, number, number]})), button]};
  };
  const snapshot = await session.wait({selector: {text: '下载', within: {text: '测试卡片'}}, state: 'actionable', stableMs: 0, timeoutMs: 1000});
  const target = snapshot.elements.find(e => e.text === '下载');
  assert.ok(target); assert.ok(snapshot.elements.length > 500); assert.ok(reads >= 2);
  await session.act(snapshot.id, {type: 'tap', ref: target.ref});
  assert.equal(driver.actions.length, 1);
  await session.close();
});

test('cancel blocks requests already queued behind the in-flight action', async () => {
  const f = await runtimeFixture(); let release!: () => void;
  try {
    const snapshot = (await f.runtime.execute(f.session.id, 's', 'snapshot', {})).result as any;
    f.driver.pending = new Promise<void>(resolve => { release = resolve; });
    const first = f.runtime.execute(f.session.id, 'first', 'act', {snapshotId: snapshot.id, action: {type: 'tap', ref: snapshot.elements[1].ref}});
    while (!f.driver.actions.length) await new Promise(resolve => setTimeout(resolve, 1));
    const second = f.runtime.execute(f.session.id, 'second', 'batch', {steps: [{kind: 'tap', selector: {text: '下载'}}]});
    const rejected = assert.rejects(second, error => (error as any).code === 'CANCELLED');
    f.runtime.cancel(f.session.id); release();
    assert.equal((await first).status, 'cancelled'); await rejected;
    assert.equal(f.driver.actions.length, 1);
  } finally { release?.(); await f.runtime.shutdown(); }
});

test('whole-case deadline discards a late model decision without dispatching its action', async t => {
  const {driver, session} = await setup(t);
  let release!: (decision: any) => void, signal: AbortSignal | undefined;
  const started = performance.now();
  const result = await executeCase(session, {...spec, goal: 'navigate'}, undefined, {
    decide: async (_goal, _snapshot, _history, _texts, context) => {
      signal = context?.signal;
      return new Promise(resolve => { release = resolve; });
    },
  });
  assert.equal(result.verdict, 'uncertain'); assert.equal(signal?.aborted, true);
  assert.ok(performance.now() - started < 3000);
  release({status: 'action', operation: 'BACK', latencyMs: 2000, action: {type: 'back'}});
  await new Promise(resolve => setTimeout(resolve, 30));
  assert.equal(driver.actions.length, 0);
  await session.close();
});

test('a delayed step callback cannot start a device operation after case timeout', async t => {
  const {driver, session} = await setup(t);
  let invoke!: () => Promise<unknown>;
  const result = await executeCase(session, {...spec, steps: [{kind: 'back'}]}, async (_name, body) => {
    invoke = body; return new Promise(() => {});
  });
  assert.equal(result.verdict, 'uncertain');
  await assert.rejects(invoke(), /deadline/);
  assert.equal(driver.actions.length, 0);
  await session.close();
});

test('SDK validates open before starting a daemon and shares concurrent close calls', async t => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vela-open-invalid-'));
  await assert.rejects(openDeviceSession(path.join(root, 'must-not-exist'), {deviceId: '', appId: 'bad app', owner: ''}));
  await assert.rejects(readFile(path.join(root, 'must-not-exist')), {code: 'ENOENT'});
  const {session} = await setup(t);
  const [one, two] = await Promise.all([session.close(), session.close()]);
  assert.equal(one.state, 'closed'); assert.equal(two.id, one.id);
});

test('report cannot pass after runner failure, missing cases, or absent assertion evidence', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vela-report-integrity-'));
  for (const mode of ['runner-failed', 'missing-case', 'no-evidence', 'bad-evidence', 'passed']) {
    const outputFile = path.join(root, mode + '.json'), reporter = new EvidenceReporter({outputFile});
    reporter.onBegin({} as any, {allTests: () => mode === 'missing-case' ? [{id: 'one'}, {id: 'two'}] : [{id: 'one'}]} as any);
    reporter.onTestEnd({id: 'one', title: 'one'} as any, {status: 'passed', annotations: [{type: 'vela.verdict', description: 'passed'}], attachments: mode === 'no-evidence' ? [] : [{name: 'vela-case-result', body: Buffer.from(JSON.stringify({verdict: 'passed', checks: mode === 'bad-evidence' ? [null] : [{verdict: 'passed', snapshotId: 'proof'}]}))}], errors: [], retry: 0, duration: 1} as any);
    reporter.onEnd({status: mode === 'runner-failed' ? 'failed' : 'passed', duration: 1} as any);
    const report = JSON.parse(await readFile(outputFile, 'utf8'));
    assert.equal(report.verdict, mode === 'passed' ? 'passed' : 'uncertain');
    if (mode === 'missing-case') assert.equal(report.missingCases.length, 1);
  }
});

test('deadline requests cancellation and retains ownership while a native action is unsettled', async t => {
  const {driver, session, daemon} = await setup(t);
  let release!: () => void;
  driver.pending = new Promise<void>(resolve => { release = resolve; });
  try {
    const result = await executeCase(session, {...spec, steps: [{kind: 'back'}, {kind: 'back'}]});
    assert.equal(result.verdict, 'uncertain');
    assert.equal(driver.actions.length, 1);
    assert.equal(daemon.runtime.activeSessionCount, 1);
    // The native call has not acknowledged cancellation; a new writer must not take over.
    const closing = session.close();
    release(); await closing;
    assert.equal(driver.actions.length, 1);
    assert.equal(daemon.runtime.activeSessionCount, 0);
  } finally { release(); }
});

test('Wright screen fixture runs a phone assertion without launching a browser or a model', async t => {
  const {writeFile} = await import('node:fs/promises');
  const {execFile} = await import('node:child_process');
  const {promisify} = await import('node:util');
  const {createRequire} = await import('node:module');
  const root = await mkdtemp(path.join(os.tmpdir(), 'vela-screen-fixture-'));
  const device = {id: path.basename(root), name: 'fixture', platform: 'android' as const, kind: 'physical' as const, status: 'device'};
  const driver = new LocalDriver(device), daemon = await startDeviceDaemon(path.join(root, 'runtime'), {discover: async () => [device], makeDriver: () => driver});
  t.after(() => daemon.close());
  const suiteFile = path.join(root, 'suite.json');
  await writeFile(suiteFile, JSON.stringify({schemaVersion: 1, kind: 'vela.device-regression', id: 'fixture', appId: driver.appId, platform: 'android', cases: [spec]}));
  const fixtures = new URL('../../packages/wright/dist/fixtures.js', import.meta.url).href;
  const wright = new URL('../../packages/wright/dist/index.js', import.meta.url).href;
  await writeFile(path.join(root, 'screen.spec.mjs'), `import {test} from ${JSON.stringify(fixtures)};import {expect} from ${JSON.stringify(wright)};test('phone screen',async({screen})=>{await expect(screen.getByText('下载')).toBeVisible({source:'fixture requirement',stableMs:0,timeoutMs:100});});`);
  const config = path.join(root, 'playwright.config.mjs');
  await writeFile(config, 'export default ' + JSON.stringify({testDir: root, testMatch: 'screen.spec.mjs', workers: 1, retries: 0, timeout: 10000, reporter: 'line', outputDir: path.join(root, 'output')}) + ';');
  const cli = createRequire(import.meta.url).resolve('@playwright/test/cli');
  await promisify(execFile)(process.execPath, [cli, 'test', '--config', config], {timeout: 20000, env: {...process.env, VELA_REGRESSION_CONFIG: JSON.stringify({root: path.join(root, 'runtime'), deviceIds: [device.id], suiteFile})}});
  assert.equal(driver.launches, 1); assert.equal(driver.actions.length, 0);
  assert.equal(daemon.runtime.activeSessionCount, 0);
});
