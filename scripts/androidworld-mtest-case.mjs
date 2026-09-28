import { resolve } from 'node:path';
import { Store, digest, id } from '../dist/store.js';
import { Service } from '../dist/service.js';
import { devices } from '../dist/devices.js';

// Invoked by androidworld-smoke.py after the official task has initialized.
// The frozen MTest check is diagnostic; AndroidWorld supplies the final reward.
const [taskName, goal, home, serial, appId, expectedText] = process.argv.slice(2);
if (!taskName || !goal || !home || !serial || !appId)
  throw new Error('usage: node androidworld-mtest-case.mjs TASK GOAL MTEST_HOME DEVICE_SERIAL APP_ID [EXPECTED_TEXT]');

const store = new Store(resolve(home));
await store.init();
const service = new Service(store);
try {
  const device = (await devices()).find(candidate => candidate.id === serial && candidate.platform === 'android' && candidate.status === 'device');
  if (!device || device.kind !== 'simulator') throw new Error(`AndroidWorld emulator unavailable: ${serial}`);
  const project = await service.call('project.save', {
    id: id('awproject'), name: `AndroidWorld ${taskName} smoke`, appId,
    platform: 'android', contextProvider: 'generic', model: { kind: 'host' },
    maxActions: taskName.startsWith('Clock') ? 10 : 30, timeoutSeconds: 600,
  });
  const topics = [{ id: 'goal', text: goal, path: ['AndroidWorld', taskName] }];
  const source = { name: `AndroidWorld ${taskName}`, topics, images: {}, hash: digest({ topics, images: {} }) };
  const sourceId = id('awsource');
  await store.put('sources', sourceId, source, true);
  const caseId = id('awcase');
  const suite = await service.call('suite.import', { sourceId, suite: {
    id: id('awsuite'), title: source.name, projectId: project.id,
    sourceHash: source.hash, sourceName: source.name, createdAt: new Date().toISOString(),
    coverage: [{ sourceId: 'goal', caseIds: [caseId], reason: 'Official task goal', disposition: 'covered' }],
    cases: [{ id: caseId, title: goal, goal, steps: [goal], sourceIds: ['goal'],
      preconditions: [], constraints: ['Use only MTest device tools; do not inspect AndroidWorld evaluator code.'], unresolved: [],
      checks: [{ id: 'app_foreground', kind: 'foreground', description: 'Target app remains foreground',
        target: appId, operator: 'equals', expected: appId,
        phase: 'final', sourceIds: ['goal'] },
      ...(expectedText ? [{ id: 'goal_signal', kind: 'ui_text', textSource: taskName === 'ClockTimerEntry' ? 'text' : 'description',
        description: 'The visible Clock state matches the requested goal',
        target: expectedText, operator: 'equals', expected: expectedText, phase: 'final', sourceIds: ['goal'] }] : [])],
    }],
  } });
  const task = await service.call('host.prepare', {
    projectId: project.id, kind: 'run', sourceId, suiteId: suite.id, device,
    request: `AndroidWorld goal: ${goal} Operate only through MTest device tools. The official evaluator independently scores the result; do not inspect its implementation or claim a benchmark pass from the MTest foreground check.`,
    captureNetwork: false, configureDeviceProxy: false, coldStart: true,
  });
  await service.call('host.start', { taskId: task.id, authorizeTaskTools: true });
  await service.host.wait(task.id);
  const finished = await store.get('tasks', task.id);
  const runs = await Promise.all((finished.ownedRunIds ?? []).map(runId => store.get('runs', runId)));
  const actionCount = (await Promise.all(runs.map(run => store.events(run.id))))
    .flat().filter(event => event.type === 'action' && event.data?.status === 'dispatched').length;
  process.stdout.write(JSON.stringify({ taskId: task.id, status: finished.status, verdict: finished.verdict ?? 'inconclusive',
    diagnosticOnly: true,
    summary: finished.summary ?? finished.error ?? '', runIds: runs.map(run => run.id), actionCount }) + '\n');
} finally {
  await service.close();
}
