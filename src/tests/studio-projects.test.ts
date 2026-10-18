import assert from 'node:assert/strict';
import test from 'node:test';
import {ProjectInputSchema, ProjectSchema} from '@vilox/wright/project';
import {studioProjects} from '../studio-projects.js';

const project = {
  id: 'current-android',
  name: 'Current Android',
  appId: 'dev.vilox.demo',
  platform: 'android',
  caseMaxActions: 23,
  caseTimeoutMs: 120000,
  updatedAt: '2026-10-17T00:00:00.000Z'
};

test('valid projects survive mixed history while invalid identities and fields remain visible', () => {
  const legacy = {
    ...project,
    id: 'vela-demo-android',
    name: 'Vela Demo Android',
    maxActions: 5,
    timeoutSeconds: 30
  };
  const records = Object.freeze([
    Object.freeze({...project}),
    Object.freeze(legacy),
    Object.freeze({...project, id: 'current-ios', name: 'Current iOS', platform: 'ios'})
  ]);
  const original = structuredClone(records),
    result = studioProjects(records);
  assert.deepEqual(result.projects.map((item) => item.id), ['current-android', 'current-ios']);
  for (const input of result.projects) {
    assert.equal(ProjectInputSchema.safeParse(input).success, true);
    assert.equal('updatedAt' in input, false);
    assert.equal(input.caseMaxActions, project.caseMaxActions);
    assert.equal(input.caseTimeoutMs, project.caseTimeoutMs);
  }
  assert.equal(result.invalidProjects.length, 1);
  const invalid = result.invalidProjects[0]!;
  assert.equal(invalid.index, 1);
  assert.equal(invalid.id, legacy.id);
  assert.equal(invalid.name, legacy.name);
  assert.deepEqual(invalid.problems.map((problem) => problem.field), ['maxActions', 'timeoutSeconds']);
  assert.ok(invalid.problems.every((problem) => problem.message.length > 0));
  assert.deepEqual(records, original, 'Projection must preserve every historical record');
});

test('an invalid outer project.list response remains a protocol error', () => {
  for (const response of [undefined, null, {}, {projects: [project]}, 'projects', 1])
    assert.throws(() => studioProjects(response), /project\.list response must be an array/);
  assert.deepEqual(studioProjects([]), {projects: [], invalidProjects: []});
});

test('obsolete and unknown budget fields retain the strict ProjectSchema rejection', () => {
  const variants: {field: string; extra: Record<string, unknown>}[] = [
    {field: 'maxActions', extra: {maxActions: 20}},
    {field: 'timeoutSeconds', extra: {timeoutSeconds: 45}},
    {field: 'caseTimeoutSeconds', extra: {caseTimeoutSeconds: 60}},
    {field: 'modelBudget.maxTokens', extra: {modelBudget: {maxTokens: 1000}}}
  ];
  for (const variant of variants) {
    const record = {...project, ...variant.extra},
      original = structuredClone(record),
      result = studioProjects([record]);
    assert.equal(ProjectSchema.safeParse(record).success, false);
    assert.deepEqual(result.projects, []);
    assert.equal(result.invalidProjects.length, 1);
    assert.ok(result.invalidProjects[0]!.problems.some((problem) => problem.field === variant.field));
    assert.deepEqual(record, original, 'Unknown budgets must never be removed or converted');
  }
});

test('malformed records report their own field issues without inventing project identities', () => {
  const result = studioProjects([
    null,
    {...project, id: 'bad/id'},
    {...project, id: 'bad-timestamp', updatedAt: 'invalid'},
    project
  ]);
  assert.deepEqual(result.projects.map((item) => item.id), [project.id]);
  assert.equal(result.invalidProjects.length, 3);
  assert.equal(result.invalidProjects[0]!.id, undefined);
  assert.equal(result.invalidProjects[0]!.name, undefined);
  assert.equal(result.invalidProjects[0]!.problems[0]!.field, '$');
  assert.equal(result.invalidProjects[1]!.id, 'bad/id');
  assert.ok(result.invalidProjects[1]!.problems.some((problem) => problem.field === 'id'));
  assert.ok(result.invalidProjects[2]!.problems.some((problem) => problem.field === 'updatedAt'));
});
