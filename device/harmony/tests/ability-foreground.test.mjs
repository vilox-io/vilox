import assert from 'node:assert/strict';
import { test } from 'node:test';
import { source, harness, app } from './native-harness.mjs';

function clock() {
  let now = 0;
  return { now: () => now, wait: async duration => { now += duration; }, advance: duration => { now += duration; } };
}

test('foreground uses the compound window query without four more native window refreshes', async () => {
  const h = harness(), time = clock();
  h.fixture.after = async name => {
    if (name.startsWith('window.')) time.advance(2000);
  };
  const result = await source.awaitAbilityForeground(h.driver, app, () => {}, time);
  assert.equal(result, 'aa_start_completed_target_foreground');
  assert.deepEqual(h.calls, [{ name: 'findWindow', args: [{ bundleName: app, focused: true }] }]);
  assert.equal(h.mutations.length, 0);
});

test('foreground launch completes while the application keeps producing UI events', async () => {
  const h = harness();
  h.fixture.hook = async name => {
    if (name === 'waitForIdle') throw new Error('application continuously animates');
  };
  const result = await source.awaitAbilityForeground(h.driver, app, () => {}, clock());
  assert.equal(result, 'aa_start_completed_target_foreground');
  assert.equal(h.calls.some(call => call.name === 'waitForIdle'), false);
  assert.equal(h.mutations.length, 0);
});

test('another owner at the foreground query is not accepted', async () => {
  const h = harness(), time = clock();
  h.fixture.hook = async name => {
    if (name === 'findWindow') h.state.app = 'org.example.other';
  };
  const result = await source.awaitAbilityForeground(h.driver, app, () => {}, time);
  assert.equal(result, 'aa_start_completed_target_not_foreground');
  assert.equal(time.now(), 5000);
  assert.equal(h.mutations.length, 0);
});

test('an unavailable foreground query remains an unavailable read', async () => {
  const h = harness(), time = clock();
  h.fixture.hook = async name => {
    if (name === 'findWindow') throw new Error('window inventory unavailable');
  };
  const result = await source.awaitAbilityForeground(h.driver, app, () => {}, time);
  assert.equal(result, 'aa_start_completed_foreground_read_failed');
  assert.equal(time.now(), 5000);
  assert.equal(h.mutations.length, 0);
});

test('a stopped or late foreground read cannot authorize the next action', async () => {
  for (const mode of ['stopped', 'late']) {
    const h = harness(), time = clock();
    let stopped = false;
    h.fixture.after = async name => {
      if (name === 'findWindow') {
        if (mode === 'stopped') stopped = true;
        else time.advance(6000);
      }
    };
    const result = await source.awaitAbilityForeground(h.driver, app, () => {
      if (stopped) throw new Error('execution stopped');
    }, time);
    assert.equal(result, mode === 'stopped' ? 'aa_start_completed_session_stopping' : 'aa_start_completed_target_not_foreground');
    assert.equal(h.calls.some(call => call.name === 'window.getBundleName'), false);
    assert.equal(h.mutations.length, 0);
  }
});
