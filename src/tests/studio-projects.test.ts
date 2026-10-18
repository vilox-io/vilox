import assert from 'node:assert/strict';
import test from 'node:test';
import {ZodError} from 'zod';
import {ProjectInputSchema, ProjectSchema} from '@vilox/wright/project';
import {studioProjects} from '../studio-projects.js';

const project = {
  id: 'current-android',
  name: 'Current Android',
  appId: 'dev.vilox.demo',
  platform: 'android',
  caseMaxActions: 23,
  caseTimeoutMs: 120000,
  modelBudget: {maxTotalTokens: 12000, maxCostUsd: 0.2},
  updatedAt: '2026-10-17T00:00:00.000Z'
};

test('current project inputs retain their identities and exact execution and model budgets', () => {
  const records = Object.freeze([
    Object.freeze({...project}),
    Object.freeze({...project, id: 'current-ios', name: 'Current iOS', platform: 'ios'})
  ]);
  const original = structuredClone(records),
    result = studioProjects(records);
  assert.deepEqual(result.map((item) => item.id), ['current-android', 'current-ios']);
  assert.deepEqual(result.map((item) => item.platform), ['android', 'ios']);
  for (const input of result) {
    assert.equal(ProjectInputSchema.safeParse(input).success, true);
    assert.equal('updatedAt' in input, false);
    assert.equal(input.caseMaxActions, project.caseMaxActions);
    assert.equal(input.caseTimeoutMs, project.caseTimeoutMs);
    assert.deepEqual(input.modelBudget, project.modelBudget);
  }
  assert.deepEqual(records, original, 'Reading current projects must preserve the stored records');
});

test('any obsolete or malformed project rejects the complete list without changing its records', () => {
  const invalidRecords: unknown[] = [
    {...project, id: 'vela-demo-android', maxActions: 5, timeoutSeconds: 30},
    null,
    {...project, id: 'bad/id'},
    {...project, id: 'bad-timestamp', updatedAt: 'invalid'}
  ];
  for (const invalid of invalidRecords) {
    const records = Object.freeze([project, invalid, {...project, id: 'current-ios', platform: 'ios'}]),
      original = structuredClone(records);
    assert.throws(
      () => studioProjects(records),
      (cause) => cause instanceof ZodError && cause.issues.some((issue) => issue.path[0] === 1)
    );
    assert.deepEqual(records, original, 'A rejected list must not migrate or remove its invalid record');
  }
});

test('an invalid outer project.list response is rejected instead of becoming an empty list', () => {
  for (const response of [undefined, null, {}, {projects: [project]}, 'projects', 1])
    assert.throws(
      () => studioProjects(response),
      (cause) =>
        cause instanceof ZodError &&
        cause.issues.some(
          (issue) => issue.code === 'invalid_type' && issue.expected === 'array' && issue.path.length === 0
        )
    );
  assert.deepEqual(studioProjects([]), []);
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
      original = structuredClone(record);
    assert.equal(ProjectSchema.safeParse(record).success, false);
    assert.throws(
      () => studioProjects([record]),
      (cause) => cause instanceof ZodError && cause.message.includes(variant.field.split('.').at(-1)!)
    );
    assert.deepEqual(record, original, 'Unknown budgets must never be removed or converted');
  }
});
