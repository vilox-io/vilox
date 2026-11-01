import assert from 'node:assert/strict';
import { test } from 'node:test';
import { harness, deferred } from './native-harness.mjs';

test('press gestures dispatch one native primitive with the caller duration', async () => {
  for (const [operation, durationMs, api] of [['doubleTap', undefined, 'doubleClick'], ['longPress', 4200, 'longClick']]) {
    const h = harness(), observation = await h.observe();
    const params = { x: 40, y: 130, ...(durationMs === undefined ? {} : { durationMs }) };
    const result = await h.runtime.execute(h.command(operation, params, observation));
    assert.equal(result.status, 'completed');
    assert.deepEqual(h.mutations, [api]);
    const call = h.calls.find(call => call.name === api);
    assert.deepEqual(call.args, durationMs === undefined ? [40, 130] : [40, 130, durationMs]);
  }
});

test('UiTest unsupported hold timing is rejected before a native mutation', async () => {
  const h = harness(), observation = await h.observe();
  const result = await h.runtime.execute(h.command('longPress', { x: 40, y: 130, durationMs: 1200 }, observation));
  assert.equal(result.status, 'rejected');
  assert.equal(result.code, 'LONG_PRESS_DURATION_UNSUPPORTED');
  assert.deepEqual(h.mutations, []);
});

test('stop while an atomic gesture awaits SDK completion cannot admit a second gesture', async () => {
  const h = harness(), observation = await h.observe(), entered = deferred(), release = deferred();
  h.fixture.hook = async name => { if (name === 'doubleClick') { entered.resolve(); await release.promise; } };
  const command = h.command('doubleTap', { x: 40, y: 130 }, observation);
  const pending = h.runtime.execute(command);
  await entered.promise;
  assert.equal(h.stop().state, 'stopping');
  assert.equal((await h.runtime.execute(h.command('doubleTap', { x: 40, y: 130 }, observation))).status, 'rejected');
  release.resolve();
  assert.equal((await pending).status, 'interrupted');
  assert.deepEqual(h.mutations, ['doubleClick']);
});
