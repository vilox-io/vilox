import test from 'node:test';
import assert from 'node:assert/strict';
import { inspectInput, editInputField, readInputField, generateInputVariants } from '../field-variants.js';
import { parseExactJSON, stringifyExactJSON } from '../exact-json.js';

const body = { top_replies: [{ content: { cache: '{"ad_content":{"id":9223372036854775807,"extra":{"card":{"app_download_style":{"detail_img_layout":1}}}}}' } }], gateway: { untouched: true } };
const address = ['/top_replies/0/content/cache', '/ad_content/extra/card/app_download_style/detail_img_layout'];
test('nested comment JSON can be inspected and edited without renaming fields or losing int64', () => {
  const result = inspectInput(body, 'detail_img_layout');
  assert.deepEqual(result.fields[0]!.address, address);
  const next = editInputField(body, address, 0) as typeof body;
  assert.equal(readInputField(next, address).value, 0);
  assert.equal(readInputField(body, address).value, 1);
  assert.match(next.top_replies[0]!.content.cache, /9223372036854775807/);
  assert.deepEqual(next.gateway, body.gateway);
  assert.equal(readInputField(editInputField(body, address, undefined, true), address).exists, false);
  assert.throws(() => editInputField(body, ['/__proto__/x'], true), /JSON Pointer/);
});
test('explicit vertical/horizontal/absent variants preserve the source and record data-only acceptance', () => {
  const result = generateInputVariants(body, { axes: [{ address, basis: 'supplied field contract', choices: [{ label: '横图', value: 0 }, { label: '竖图', value: 1 }, { label: '缺省', remove: true }] }] });
  assert.equal(result.total, 3);
  assert.deepEqual(result.variants.map(v => readInputField(v.body, address).value), [0, 1, undefined]);
  assert.equal(result.acceptance, 'data-candidates-not-device-verified');
  assert.match(stringifyExactJSON(result.variants[0]!.body), /9223372036854775807/);
});
test('constraints exclude invalid inputs explicitly and budgets never silently truncate', () => {
  const axes = [{ address: ['/a'], basis: 'contract', choices: [{ label: 'a0', value: 0 }, { label: 'a1', value: 1 }] }, { address: ['/b'], basis: 'contract', choices: [{ label: 'b0', value: 0 }, { label: 'b1', value: 1 }] }];
  assert.throws(() => generateInputVariants({ a: 0, b: 0 }, { axes, mode: 'combinations', limit: 3 }), /4 个变体/);
  const result = generateInputVariants({ a: 0, b: 0 }, { axes, mode: 'combinations', constraints: [{ address: ['/a'], operator: 'equals', value: 1, reason: 'a must be enabled' }] });
  assert.equal(result.variants.length, 2); assert.equal(result.excluded.length, 2);
  assert.equal(result.total, result.variants.length + result.excluded.length);
});
test('exact numbers remain leaves and field traversal has explicit truncation', () => {
  const input = parseExactJSON('{"id":9223372036854775807,"x":0}', false);
  assert.equal(inspectInput(input).fields[0]!.kind, 'int64');
  assert.equal(inspectInput(input, '', 1).truncated, true);
});

test('equals constraints require a value and distinguish explicit null from absent fields', () => {
  const axes = [{ address: ['/a'], basis: 'nullable field contract', choices: [{ label: 'null', value: null }, { label: 'zero', value: 0 }, { label: 'absent', remove: true }] }];
  const constraint = { address: ['/a'], operator: 'equals', reason: 'nullable branch' };
  assert.throws(() => generateInputVariants({ a: 1 }, { axes, constraints: [constraint] }), /必须显式提供/);
  const result = generateInputVariants({ a: 1 }, { axes, constraints: [{ ...constraint, value: null }] });
  assert.deepEqual(result.variants.map(v => v.body), [{ a: null }]);
  assert.deepEqual(result.excluded.map(v => v.title), ['zero', 'absent']);
});
