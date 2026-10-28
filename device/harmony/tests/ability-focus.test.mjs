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

test('background confirms the actual new focus even when UI events never become idle', async () => {
  const h = harness(), time = clock();
  h.state.app = 'org.example.launcher';
  h.fixture.hook = async name => {
    if (name === 'waitForIdle') throw new Error('unrelated animation');
  };
  assert.deepEqual(await source.awaitAbilityBackground(h.driver, app, () => {}, time), {
    status: 'confirmed', bundleName: 'org.example.launcher',
  });
  assert.equal(time.now(), 0);
  assert.equal(h.calls.some(call => call.name === 'waitForIdle'), false);
  assert.equal(h.mutations.length, 0);
});

test('background waits for delayed focus publication without injecting Home again', async () => {
  const h = harness(), time = clock();
  let queries = 0;
  h.fixture.hook = async name => {
    if (name === 'findWindow' && ++queries === 3) h.state.app = 'org.example.launcher';
  };
  assert.deepEqual(await source.awaitAbilityBackground(h.driver, app, () => {}, time), {
    status: 'confirmed', bundleName: 'org.example.launcher',
  });
  assert.equal(queries, 3);
  assert.equal(time.now(), 100);
  assert.equal(h.mutations.length, 0);
});

test('background keeps the original three-second limit when focus never leaves the App', async () => {
  const h = harness(), time = clock();
  assert.deepEqual(await source.awaitAbilityBackground(h.driver, app, () => {}, time), { status: 'unchanged' });
  assert.equal(time.now(), 3000);
  assert.equal(h.mutations.length, 0);
});

test('missing, empty, late and stopped background window reads never confirm a transition', async t => {
  t.mock.method(console, 'error', () => {});
  for (const mode of ['missing', 'empty', 'late', 'stopped', 'unfocused']) {
    const h = harness(), time = clock();
    let stopped = false;
    h.state.app = mode === 'empty' ? '' : 'org.example.launcher';
    if (mode === 'missing') h.driver.findWindow = async () => null;
    if (mode === 'unfocused') h.driver.findWindow = async () => ({
      getBundleName: async () => 'org.example.launcher', isFocused: async () => false,
    });
    h.fixture.after = async name => {
      if (name === 'window.getBundleName') {
        if (mode === 'late') time.advance(3000);
        if (mode === 'stopped') stopped = true;
      }
    };
    const result = await source.awaitAbilityBackground(h.driver, app, () => {
      if (stopped) throw new Error('stopped');
    }, time);
    assert.equal(result.status, mode === 'stopped' ? 'stopped' : mode === 'empty' ? 'read_failed' : 'unchanged');
    assert.equal(result.bundleName, undefined);
    assert.equal(h.mutations.length, 0);
  }
});

test('a failed window read preserves the SDK diagnostic and cannot authorize foreground return', async t => {
  const logs = [];
  t.mock.method(console, 'error', value => logs.push(value));
  const h = harness(), time = clock();
  h.driver.findWindow = async () => { throw Object.assign(new Error('window service unavailable'), { code: 17000005 }); };
  const result = await source.awaitAbilityBackground(h.driver, app, () => {}, time);
  assert.equal(result.status, 'read_failed');
  assert.equal(time.now(), 3000);
  assert.equal(JSON.parse(logs.at(-1).replace('VILOX_FOCUS_READ_FAILURE ', '')).sdkCode, 17000005);
  assert.equal(h.mutations.length, 0);
});
