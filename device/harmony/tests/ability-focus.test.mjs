import assert from 'node:assert/strict';
import { test } from 'node:test';
import { source, harness, app, abilityLifecycleDump } from './native-harness.mjs';

function clock() {
  let now = 0;
  return { now: () => now, wait: async duration => { now += duration; }, advance: duration => { now += duration; } };
}
function identity(h) {
  return { userId: '100', missionId: '157', recordId: h.state.recordId, startTime: h.state.startTime,
    bundleName: app, abilityName: h.state.abilityName };
}
function query(h, state, expected) {
  return { bundleName: app, abilityName: h.state.abilityName, state, ...(expected ? { expected } : {}) };
}
function reader(h, time, current = () => {}, diagnostic = h.diagnostic) {
  return new source.AbilityLifecycle(current, () => { h.fixture.resourceUncertain = true; }, diagnostic, time);
}

test('foreground uses one official PAGE dump without native window refreshes', async () => {
  const h = harness(), time = clock();
  h.fixture.after = async name => {
    if (name.startsWith('window.')) time.advance(2000);
  };
  const result = await reader(h, time).awaitState(query(h, 'FOREGROUND'), 5000);
  assert.equal(result.status, 'confirmed');
  assert.deepEqual(h.calls, [{ name: 'lifecycleRead', args: ['aa dump -l', 5] }]);
  assert.equal(h.mutations.length, 0);
});

test('foreground launch completes while the application keeps producing UI events', async () => {
  const h = harness();
  h.fixture.hook = async name => {
    if (name === 'waitForIdle') throw new Error('application continuously animates');
  };
  const result = await reader(h, clock()).awaitState(query(h, 'FOREGROUND'), 5000);
  assert.equal(result.status, 'confirmed');
  assert.equal(h.calls.some(call => call.name === 'waitForIdle'), false);
  assert.equal(h.mutations.length, 0);
});

test('another bundle in the lifecycle dump is not accepted', async () => {
  const h = harness(), time = clock();
  h.fixture.lifecycleDump = () => abilityLifecycleDump(h.state).replaceAll(app, 'org.example.other');
  const result = await reader(h, time).awaitState(query(h, 'FOREGROUND'), 5000);
  assert.equal(result.status, 'not_observed');
  assert.equal(result.reason, 'target_missing');
  assert.equal(time.now(), 5000);
  assert.equal(h.mutations.length, 0);
});

test('an unavailable lifecycle query remains an unavailable read', async () => {
  const h = harness(), time = clock();
  h.fixture.hook = async name => {
    if (name === 'lifecycleRead') throw new Error('ability lifecycle unavailable');
  };
  const result = await reader(h, time).awaitState(query(h, 'FOREGROUND'), 5000);
  assert.equal(result.status, 'read_failed');
  assert.equal(h.calls.filter(call => call.name === 'lifecycleRead').length, 1);
  assert.equal(h.fixture.resourceUncertain, true);
  assert.equal(h.mutations.length, 0);
});

test('a stopped or late foreground read cannot authorize the next action', async () => {
  for (const mode of ['stopped', 'late']) {
    const h = harness(), time = clock();
    let stopped = false;
    h.fixture.after = async name => {
      if (name === 'lifecycleRead') {
        if (mode === 'stopped') stopped = true;
        else time.advance(6000);
      }
    };
    const result = await reader(h, time, () => {
      if (stopped) throw new Error('execution stopped');
    }).awaitState(query(h, 'FOREGROUND'), 5000);
    assert.equal(result.status, mode === 'stopped' ? 'stopped' : 'not_observed');
    assert.equal(h.calls.some(call => call.name.startsWith('window.')), false);
    assert.equal(h.mutations.length, 0);
  }
});

test('background confirms the actual PAGE transition even when UI events never become idle', async () => {
  const h = harness(), time = clock();
  h.state.abilityState = 'BACKGROUND';
  h.fixture.hook = async name => {
    if (name === 'waitForIdle') throw new Error('unrelated animation');
  };
  assert.deepEqual(await reader(h, time).awaitState(query(h, 'BACKGROUND', identity(h)), 3000), {
    status: 'confirmed', reason: 'target_state', record: { ...identity(h), state: 'BACKGROUND' },
  });
  assert.equal(time.now(), 0);
  assert.equal(h.calls.some(call => call.name === 'waitForIdle'), false);
  assert.equal(h.mutations.length, 0);
});

test('background waits for delayed lifecycle publication without injecting Home again', async () => {
  const h = harness(), time = clock();
  let queries = 0;
  h.fixture.hook = async name => {
    if (name === 'lifecycleRead' && ++queries === 3) h.state.abilityState = 'BACKGROUND';
  };
  assert.deepEqual(await reader(h, time).awaitState(query(h, 'BACKGROUND', identity(h)), 3000), {
    status: 'confirmed', reason: 'target_state', record: { ...identity(h), state: 'BACKGROUND' },
  });
  assert.equal(queries, 3);
  assert.equal(time.now(), 100);
  assert.equal(h.mutations.length, 0);
});

test('background keeps the original three-second limit when the PAGE never leaves foreground', async () => {
  const h = harness(), time = clock();
  const result = await reader(h, time).awaitState(query(h, 'BACKGROUND', identity(h)), 3000);
  assert.equal(result.status, 'not_observed');
  assert.equal(result.record.state, 'FOREGROUND');
  assert.equal(time.now(), 3000);
  assert.equal(h.mutations.length, 0);
});

test('missing, empty, late, stopped and foreground PAGE reads never confirm a transition', async () => {
  for (const mode of ['missing', 'empty', 'late', 'stopped', 'foreground']) {
    const h = harness(), time = clock();
    let stopped = false;
    h.state.abilityState = mode === 'foreground' ? 'FOREGROUND' : 'BACKGROUND';
    if (mode === 'missing') h.fixture.lifecycleDump = () => abilityLifecycleDump(undefined);
    if (mode === 'empty') h.fixture.lifecycleDump = () => '';
    h.fixture.after = async name => {
      if (name === 'lifecycleRead') {
        if (mode === 'late') time.advance(3000);
        if (mode === 'stopped') stopped = true;
      }
    };
    const result = await reader(h, time, () => {
      if (stopped) throw new Error('stopped');
    }).awaitState(query(h, 'BACKGROUND', identity(h)), 3000);
    assert.equal(result.status, mode === 'stopped' ? 'stopped' : mode === 'empty' ? 'read_failed' : 'not_observed');
    assert.equal(h.mutations.length, 0);
  }
});

test('a failed lifecycle read preserves the SDK diagnostic and cannot authorize foreground return', async () => {
  const logs = [];
  const h = harness(), time = clock();
  h.fixture.hook = async name => {
    if (name === 'lifecycleRead') throw Object.assign(new Error('ability service unavailable'), { code: 17000005 });
  };
  const result = await reader(h, time, () => {}, sample => logs.push(sample)).awaitState(query(h, 'BACKGROUND', identity(h)), 3000);
  assert.equal(result.status, 'read_failed');
  assert.equal(h.calls.filter(call => call.name === 'lifecycleRead').length, 1);
  assert.equal(logs.at(-1).sdkCode, 17000005);
  assert.equal(h.mutations.length, 0);
});
