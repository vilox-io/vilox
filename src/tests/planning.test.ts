import assert from 'node:assert/strict';
import test from 'node:test';
import {WrightCorePolicy, TestPlanner} from '@vilox/wright';
import {ProjectSchema, TestRequestSchema} from '@vilox/wright';
import {Store} from '../store.js';
import {Service} from '../service.js';
import {mkdtemp,rm,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';

const profile = new WrightCorePolicy();
const project = ProjectSchema.parse({id: 'core_android', name: 'Core Android', appId: 'com.example.demo', platform: 'android', updatedAt: new Date().toISOString()});
const request = TestRequestSchema.parse({
  id: 'request_one', projectId: project.id, title: 'Demo contract', goal: 'verify foreground identity', constraints: [], sourceIds: [], createdAt: new Date().toISOString(),
  cases: [{
    id: 'case_one', title: 'Foreground', goal: 'The selected app remains foreground', preconditions: [], constraints: [], unresolved: [], sourceIds: [],
    steps: [{id: 'observe_one', title: 'Observe', action: {type: 'observe', screenshot: true, tree: true}}],
    checks: [{id: 'foreground_one', kind: 'foreground', description: 'Expected app is foreground', target: project.appId, expected: project.appId}],
  }],
});

await test('TestPlanner freezes explicit cases without requiring a model', async () => {
  const plan = await new TestPlanner(profile).plan(project, request);
  assert.equal(plan.requestId, request.id);
  assert.equal(plan.cases[0]?.checks[0]?.expected, project.appId);
  assert.match(plan.sourceHash, /^[a-f0-9]{64}$/);
});

await test('TestPlanner refuses prose-only requests without an explicit ModelProvider', async () => {
  const prose = TestRequestSchema.parse({...request, id: 'request_two', cases: undefined});
  await assert.rejects(new TestPlanner(profile).plan(project, prose), /ModelProvider/);
});

await test('desktop request-file import freezes explicit cases without a model', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vilox-plan-file-')), file = path.join(root, 'request.json');
  const store = new Store(path.join(root, 'workspace')), service = new Service(store);
  const {updatedAt: _updatedAt, ...projectInput} = project;
  const {id: _id, createdAt: _createdAt, ...requestInput} = request;
  await writeFile(file, JSON.stringify({project: projectInput, request: requestInput, sourcePaths: []}));
  try {
    await service.init();
    const plan: any = await service.call('plan.file', {path: file});
    assert.equal(plan.project.appId, project.appId);
    assert.equal(plan.cases.length, 1);
  } finally { await service.close();store.close(); await rm(root, {recursive: true, force: true}); }
});
