import assert from 'node:assert/strict';
import test from 'node:test';
import {CheckSchema, type Observation} from '../contracts.js';
import {evaluate} from '../oracles.js';

const observation: Observation = {
  id: 'obs_one', deviceId: 'device', at: new Date().toISOString(), appId: 'target.app', width: 100, height: 100,
  tree: '{}', treeComplete: true, elements: [
    {id: 'target', packageName: 'target.app', className: 'Text', resourceId: 'title', text: 'Target text', description: '', clickable: false, bounds: [0, 0, 50, 20]},
    {id: 'system', packageName: 'system.ui', className: 'Text', resourceId: 'clock', text: 'System-only expected', description: '', clickable: false, bounds: [0, 0, 20, 10]},
  ],
};

await test('UI text verdict ignores another package in a merged platform tree', () => {
  const check = CheckSchema.parse({id: 'text', kind: 'ui_text', description: 'target text', target: 'System-only expected', expected: 'System-only expected'});
  assert.equal(evaluate(check, observation, undefined).verdict, 'failed');
});

await test('native selector absence can prove a negative element check on an incomplete tree', () => {
  const selector = {resourceId: 'missing'};
  const check = CheckSchema.parse({id: 'missing', kind: 'ui_element', description: 'element absent', elementSelector: selector, expected: false});
  const result = evaluate(check, {...observation, treeComplete: false, absenceProof: {selector, source: 'xctest-native-query'}}, undefined);
  assert.equal(result.verdict, 'passed');
});
