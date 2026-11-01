import assert from 'node:assert/strict';
import { test } from 'node:test';
import { source, schema, app, harness, deferred, nativeLayout } from './native-harness.mjs';

const isPaste = call => call.name === 'triggerCombineKeys' && call.args[1] === 2038;

function request(h, overrides = {}) {
  return { protocolVersion: '2.0.0', sessionId: h.id(), actionId: 'action', sequence: '1', app,
    target: { selector: { id: h.state.id } }, action: { kind: 'tap' }, timeoutMs: 1000, ...overrides };
}
function query(h, actionId = 'action', waitMs = 0) { return h.runtime.queryAct({ sessionId: h.id(), actionId, waitMs }); }

test('one Act resolves the portable selector locally and uses the original native input lane', async () => {
  const h = harness(), result = await h.runtime.act(request(h));
  assert.equal(result.effect, 'applied'); assert.equal(result.failure, undefined);
  assert.equal(result.target.matchCount, 1); assert.deepEqual(result.target.bounds, [20, 100, 380, 160]);
  assert.deepEqual(h.mutations, ['component.click']);
  assert.equal(h.calls.filter(call => call.name === 'screenshot').length, 0);
  assert.deepEqual((await query(h)).result, result);
  assert.equal(h.status().state, 'idle');
});

test('public ArkUI multiline/search editors reach the same literal paste lane and unknown editors remain unavailable', async () => {
  for (const type of ['TextArea', 'Search', 'CustomEditor', 'Text']) {
    const h = harness();
    h.fixture.layout = () => { const layout = nativeLayout(h.state); layout.children[0].attributes.type = type; return layout; };
    const result = await h.runtime.act(request(h, {action: {kind: 'type', text: '汉'.repeat(2000), mode: 'replace'}}));
    if (type === 'CustomEditor' || type === 'Text') {
      assert.equal(result.effect, 'not_applied'); assert.equal(result.failure, type === 'CustomEditor' ? 'TARGET_FACT_UNAVAILABLE' : 'TARGET_NOT_EDITABLE');
      assert.deepEqual(h.mutations, []);
    } else {
      assert.equal(result.effect, 'applied'); assert.equal(result.failure, undefined); assert.equal(h.state.text, '汉'.repeat(2000));
      assert.equal(h.calls.filter(isPaste).length, 1);
      assert.deepEqual(h.calls.find(isPaste).args, [2072, 2038]);
      assert.equal(h.calls.find(c => c.name === 'clipboard.setData').args[0], '汉'.repeat(2000));
    }
  }
});

test('a component event wakes a fresh selector check and never stands in for readiness', async () => {
  const h = harness(), entered = deferred(); h.fixture.events = new source.ComponentChanges();
  await h.fixture.events.arm(async () => {}); h.state.enabled = false;
  h.fixture.hook = async name => { if (name === 'waitForChange') entered.resolve(); };
  const pending = h.runtime.act(request(h)); await entered.promise;
  assert.deepEqual(h.mutations, []);
  // This event alone does not enable the target. The second fresh sample must
  // still reject it; only a later real state change permits input.
  h.fixture.events.receive(1);
  let samples = 0;
  h.fixture.hook = async name => {
    if (name === 'layout' && ++samples === 2) { h.state.enabled = true; }
  };
  const result = await pending;
  assert.equal(result.failure, undefined); assert.equal(result.effect, 'applied');
  assert.equal(samples >= 2, true); assert.deepEqual(h.mutations, ['component.click']);
});

test('event waits preserve the one absolute deadline and cancellation with late callbacks', async () => {
  for (const stop of [false, true]) {
    const h = harness(), entered = deferred(); h.fixture.events = new source.ComponentChanges();
    await h.fixture.events.arm(async () => {}); h.state.enabled = false;
    h.fixture.hook = async name => { if (name === 'waitForChange') entered.resolve(); };
    const started = Date.now(), pending = h.runtime.act(request(h, {timeoutMs: 25}));
    await entered.promise;
    if (stop) h.stop();
    const result = await pending;
    assert.equal(result.failure, stop ? 'CANCELLED' : 'TIMEOUT'); assert.equal(result.effect, 'not_applied');
    assert.equal(Date.now() - started < 150, true); assert.deepEqual(h.mutations, []);
    h.fixture.events.receive(1); assert.deepEqual((await query(h)).result, result); assert.deepEqual(h.mutations, []);
    assert.equal(h.calls.filter(c => c.name === 'waitForChange').every(c => c.args[1] <= 25), true);
  }
});
test('ambiguous matches include candidates and are rejected before input', async () => {
  const h = harness();
  h.fixture.layout = () => {
    const layout = nativeLayout(h.state), duplicate = structuredClone(layout.children[0]);
    duplicate.attributes.accessibilityId = '43'; duplicate.attributes.hashcode = '7:43';
    layout.children.push(duplicate); return layout;
  };
  const result = await h.runtime.act(request(h));
  assert.equal(result.effect, 'not_applied'); assert.equal(result.failure, 'AMBIGUOUS');
  assert.equal(result.target.matchCount, 2); assert.equal(result.candidates.length, 2);
  assert.deepEqual(h.mutations, []);
});
test('unknown selector facts do not become absence or an arbitrary nth match', async () => {
  for (const selector of [{ placeholder: '' }, { kind: 'nth', locator: { placeholder: '' }, index: 0 },
    { kind: 'filter', locator: { id: 'vilox-input' }, hasNot: { placeholder: '' } }]) {
    const h = harness();
    if (selector.kind === 'filter') {
      h.fixture.layout = () => {
        const layout = nativeLayout(h.state), child = structuredClone(layout.children[0]);
        child.attributes.accessibilityId = '43'; child.attributes.hashcode = '7:43'; child.attributes.id = 'child';
        layout.children[0].children.push(child); return layout;
      };
    }
    const result = await h.runtime.act(request(h, { target: { selector } }));
    assert.equal(result.failure, 'TARGET_FACT_UNAVAILABLE'); assert.equal(result.effect, 'not_applied');
    assert.deepEqual(h.mutations, []);
  }
});
test('confirmed stale native identity is freshly resolved before a single input', async () => {
  const h = harness(); let reads = 0;
  h.fixture.hook = async name => { if (name === 'layout' && ++reads === 2) h.state.hash = 'new-native-hash'; };
  const result = await h.runtime.act(request(h));
  assert.equal(result.effect, 'applied'); assert.equal(result.failure, undefined);
  assert.deepEqual(h.mutations, ['component.click']); assert.match(result.target.nodeRef, /new-native-hash/);
});
test('deadline and stop before an effect never dispatch input', async () => {
  const timed = harness(); timed.state.enabled = false;
  const result = await timed.runtime.act(request(timed, { timeoutMs: 15 }));
  assert.equal(result.failure, 'TIMEOUT'); assert.equal(result.effect, 'not_applied'); assert.deepEqual(timed.mutations, []);
  const h = harness(), entered = deferred(), release = deferred();
  h.fixture.hook = async name => { if (name === 'layout') { entered.resolve(); await release.promise; } };
  const pending = h.runtime.act(request(h)); await entered.promise; h.stop(); release.resolve();
  const cancelled = await pending;
  assert.equal(cancelled.failure, 'CANCELLED'); assert.equal(cancelled.effect, 'not_applied'); assert.deepEqual(h.mutations, []);
});
test('stop or deadline after confirmed SDK completion retains the applied fact', async () => {
  for (const stop of [true, false]) {
    const h = harness(), entered = deferred(), release = deferred(); let now = 0; h.fixture.now = () => now;
    h.fixture.hook = async name => { if (name === 'component.click') { entered.resolve(); await release.promise; } };
    const pending = h.runtime.act(request(h, { timeoutMs: 50 })); await entered.promise;
    if (stop) h.stop(); else now = 51;
    release.resolve(); const result = await pending;
    assert.equal(result.effect, 'applied'); assert.equal(result.failure, stop ? 'CANCELLED' : 'TIMEOUT');
    assert.deepEqual(h.mutations, ['component.click']); assert.equal((await query(h)).result.effect, 'applied');
  }
});
test('running queries and duplicate requests never inject the same action twice', async () => {
  const h = harness(), entered = deferred(), release = deferred();
  h.fixture.hook = async name => { if (name === 'component.click') { entered.resolve(); await release.promise; } };
  const action = request(h), pending = h.runtime.act(action); await entered.promise;
  assert.equal((await query(h)).status, 'running');
  const duplicate = h.runtime.act({ ...action, action: { kind: 'tap' } });
  const waiting = query(h, 'action', 1000);
  const busy = request(h, { actionId: 'busy-action', sequence: '2' });
  assert.equal((await h.runtime.act(busy)).failure, 'SESSION_BUSY');
  assert.equal((await query(h, 'action', 1)).status, 'running');
  assert.equal((await h.runtime.act(request(h, { action: { kind: 'doubleTap' } }))).failure, 'INVALID_REQUEST');
  release.resolve(); const result = await pending;
  assert.deepEqual(await duplicate, result); assert.deepEqual((await waiting).result, result);
  assert.equal((await h.runtime.act(busy)).failure, 'SESSION_BUSY');
  assert.deepEqual(h.mutations, ['component.click']);
  assert.equal((await query(h, 'never-dispatched')).status, 'unknown');
});
test('an unconfirmed injection remains queryable and cannot be replayed', async () => {
  const h = harness(), action = request(h); let attempts = 0;
  h.fixture.hook = async name => { if (name === 'component.click') { attempts++; throw new Error('lost native completion'); } };
  const result = await h.runtime.act(action);
  assert.equal(result.effect, 'unknown'); assert.equal(result.failure, 'INJECTION_UNCONFIRMED');
  assert.equal(h.status().state, 'restart_required');
  assert.deepEqual((await query(h)).result, result); assert.deepEqual(await h.runtime.act(action), result); assert.equal(attempts, 1);
});
test('verification and capture failures preserve completed input effects', async () => {
  const h = harness(); h.fixture.after = async name => { if (name === 'component.click') { h.state.hash = 'replacement'; h.state.id = 'other-target'; } };
  const gone = await h.runtime.act(request(h, { verify: { kind: 'gone' }, capture: 'afterTreeDiff' }));
  assert.equal(gone.effect, 'applied'); assert.equal(gone.failure, undefined);
  assert.deepEqual(gone.after.treeDiff.map(entry => entry.change), ['removed', 'added']);
  const unavailable = harness();
  const value = await unavailable.runtime.act(request(unavailable, { verify: { kind: 'valueEquals', value: 'text' } }));
  assert.equal(value.effect, 'applied'); assert.equal(value.failure, 'TARGET_FACT_UNAVAILABLE');
  const capture = harness(); capture.fixture.hook = async name => { if (name === 'screenshot') throw new Error('capture failure'); };
  const failed = await capture.runtime.act(request(capture, { capture: 'afterScreenshot' }));
  assert.equal(failed.effect, 'applied'); assert.equal(failed.failure, 'CAPTURE_FAILED');
});
test('Act after captures carry their real local source sequence and application', async () => {
  const h = harness(); let previous;
  for (const [index, capture] of ['afterScreenshot', 'afterTreeDiff'].entries()) {
    const actionId = 'unrelated-input-id-' + index;
    const result = await h.runtime.act(request(h, { actionId, sequence: String(index + 1), capture }));
    assert.equal(result.failure, undefined); assert.equal(result.after.appContext, app);
    assert.match(result.after.captureSeq, /^act:[1-9][0-9]*$/);
    assert.ok(!result.after.captureSeq.includes(actionId)); assert.notEqual(result.after.captureSeq, previous);
    previous = result.after.captureSeq;
    if (capture === 'afterScreenshot') assert.ok(result.after.screenshot);
    else assert.equal(result.after.treeDiffTruncated, false);
  }
});
test('large Act tree differences disclose truncation while preserving the after source', async () => {
  const h = harness(); let applied = false;
  h.fixture.after = async name => { if (name === 'component.click') applied = true; };
  h.fixture.layout = () => {
    const layout = nativeLayout(h.state);
    if (applied) for (let index = 0; index < 505; index++) {
      const node = structuredClone(layout.children[0]);
      Object.assign(node.attributes, { id: 'new-' + index, accessibilityId: String(100 + index), hashcode: 'new-' + index });
      layout.children.push(node);
    }
    return layout;
  };
  const result = await h.runtime.act(request(h, { capture: 'afterTreeDiff' }));
  assert.equal(result.failure, undefined); assert.equal(result.effect, 'applied');
  assert.equal(result.after.treeDiff.length, 500); assert.equal(result.after.treeDiffTruncated, true);
  assert.match(result.after.captureSeq, /^act:/); assert.equal(result.after.appContext, app);
});
test('Act admits any explicitly allowed foreground application and rejects other scopes before input', async () => {
  const secondary = 'dev.vilox.secondary';
  for (const [requestedApp, focusedApp, expected] of [[secondary, secondary, undefined], [secondary, app, 'APP_NOT_FOREGROUND'], ['dev.vilox.outside', 'dev.vilox.outside', 'APP_OUT_OF_SCOPE']]) {
    const h = harness(); h.state.app = focusedApp;
    h.fixture.layout = () => { const layout = nativeLayout(h.state); layout.children[0].attributes.bundleName = focusedApp; return layout; };
    const runtime = new source.NativeRuntime({ ...h.config, allowedApps: [app, secondary] }, h.driver);
    const result = await runtime.act(request(h, { sessionId: runtime.hello('device').session.sessionId, app: requestedApp }));
    assert.equal(result.failure, expected); assert.equal(result.effect, expected ? 'not_applied' : 'applied');
    assert.deepEqual(h.mutations, expected ? [] : ['component.click']);
  }
});
test('Act capability reports actual portable syntax, type modes and verification limits', () => {
  const support = harness().runtime.hello('device').capabilities.act.actSupport;
  assert.equal(support.regexDialect, 're2-linear'); assert.deepEqual(support.regexFlags, ['i', 's']);
  assert.ok(support.selectorFields.includes('scrollable')); assert.ok(!support.selectorFields.includes('placeholder'));
  assert.ok(!support.selectorFields.includes('nodeId')); assert.deepEqual(support.typeModes, ['replace', 'append']);
  assert.deepEqual(support.verifyKinds, ['none', 'gone', 'appears']);
});
test('session lifetime retention exceeds 256 actions and sequence cannot be replayed', async () => {
  const h = harness(), first = request(h, { actionId: 'first', target: { point: [40, 130] } });
  const original = await h.runtime.act(first);
  for (let index = 2; index <= 270; index++) {
    const result = await h.runtime.act({ ...first, actionId: 'action-' + index, sequence: String(index) });
    assert.equal(result.effect, 'applied');
  }
  const count = h.mutations.length;
  assert.deepEqual((await query(h, 'first')).result, original);
  assert.deepEqual(await h.runtime.act(first), original); assert.equal(h.mutations.length, count);
  const replay = await h.runtime.act({ ...first, actionId: 'another' });
  assert.equal(replay.effect, 'not_applied'); assert.equal(replay.failure, 'SEQUENCE_CONSUMED');
});
test('the actual HTTP dispatcher validates Act before SDK access and serves query results', async () => {
  const h = harness(), server = new source.NativeServer(h.config, '/native-act-test', schema, h.driver);
  const action = { ...request(h), sessionId: server.runtime.hello('device').session.sessionId };
  await assert.rejects(server.handle('/v2/act', JSON.stringify({ ...action, unexpected: true })));
  assert.equal(h.calls.length, 0);
  const result = await server.handle('/v2/act', JSON.stringify(action));
  assert.equal(result.effect, 'applied');
  const queried = await server.handle('/v2/act/query', JSON.stringify({ sessionId: action.sessionId, actionId: action.actionId }));
  assert.equal(queried.status, 'finished'); assert.deepEqual(queried.result, result);
  await assert.rejects(server.handle('/v2/act/query', JSON.stringify({ sessionId: action.sessionId, actionId: action.actionId, waitMs: 10001 })));
});
test('semantic gestures and text call the existing real SDK primitives', async () => {
  for (const [action, target, expected] of [
    [{ kind: 'doubleTap' }, undefined, 'doubleClick'],
    [{ kind: 'longPress', durationMs: 2100 }, undefined, 'longClick'],
    [{ kind: 'swipe', direction: 'up' }, undefined, 'swipe'],
    [{ kind: 'drag', to: { point: [80, 240] } }, { point: [40, 130] }, 'drag'],
    [{ kind: 'pinch', scale: 2 }, undefined, 'inject'],
    [{ kind: 'key', key: 'Home' }, null, 'triggerKey'],
    [{ kind: 'key', key: 'Tab' }, null, 'triggerKey'],
  ]) {
    const h = harness(), result = await h.runtime.act(request(h, { action, timeoutMs: 5000, ...(target === null ? { target: undefined } : target ? { target } : {}) }));
    assert.equal(result.effect, 'applied', JSON.stringify(action)); assert.equal(result.failure, undefined, JSON.stringify(action));
    assert.deepEqual(h.mutations, [expected]);
    if (action.kind === 'longPress') assert.equal(h.calls.find(call => call.name === expected).args[2], 2100);
  }
  for (const mode of ['replace', 'append']) {
    const h = harness(); h.state.focused = true; h.state.text = 'before';
    const result = await h.runtime.act(request(h, { action: { kind: 'type', mode, text: '组合 é🙂' } }));
    assert.equal(result.effect, 'applied'); assert.equal(result.failure, undefined);
    assert.equal(h.state.text, (mode === 'append' ? 'before' : '') + '组合 é🙂');
    assert.equal(h.calls.find(call => call.name === 'clipboard.setData').args[0], '组合 é🙂');
    assert.equal(h.calls.some(call => call.name === 'triggerCombineKeys' && call.args[1] === 2082), mode === 'append');
  }
});
test('swipe to uses the requested coordinate endpoints rather than a default direction', async () => {
  for (const [target, expectedStart, expectedBindings] of [
    [{ point: [40.75, 650.5] }, [40, 650], []],
    [undefined, [200, 130], ['42']],
  ]) {
    const h = harness();
    const result = await h.runtime.act(request(h, {
      action: { kind: 'swipe', to: { point: [301.75, 620.5] }, durationMs: 500 }, ...(target ? { target } : {}),
    }));
    assert.equal(result.failure, undefined); assert.equal(result.effect, 'applied');
    assert.deepEqual(h.mutations, ['swipe']);
    assert.deepEqual(h.calls.find(call => call.name === 'swipe').args.slice(0, 4), [...expectedStart, 301, 620]);
    assert.deepEqual(h.calls.filter(call => call.name === 'findComponents').map(call => call.args[0]), expectedBindings);
  }
});
test('swipe to binds both native endpoints and re-resolves a confirmed stale destination before one input', async () => {
  const h = harness(); let reads = 0; let moved = false;
  h.fixture.layout = () => {
    const layout = nativeLayout(h.state), destination = structuredClone(layout.children[0]);
    Object.assign(destination.attributes, { id: 'swipe-end', accessibilityId: '43', hashcode: moved ? 'destination-new' : 'destination-old', bounds: moved ? '[280,600][360,680]' : '[280,400][360,480]' });
    layout.children.push(destination); return layout;
  };
  const lookup = h.driver.findComponents;
  h.driver.findComponents = async (id, ...args) => {
    const targets = await lookup(id, ...args);
    return id === '43' ? [{ ...targets[0], async getId() { return 43; } }] : targets;
  };
  h.fixture.hook = async name => { if (name === 'layout' && ++reads === 4) moved = true; };
  const result = await h.runtime.act(request(h, { action: { kind: 'swipe', to: { selector: { id: 'swipe-end' } }, durationMs: 500 } }));
  assert.equal(result.failure, undefined); assert.equal(result.effect, 'applied');
  assert.deepEqual(h.mutations, ['swipe']);
  assert.deepEqual(h.calls.find(call => call.name === 'swipe').args.slice(0, 4), [200, 130, 320, 640]);
  assert.deepEqual(h.calls.filter(call => call.name === 'findComponents').map(call => call.args[0]), ['42', '42', '43']);
});
test('swipe to rejects an unbindable destination before any input', async () => {
  const h = harness();
  h.fixture.layout = () => {
    const layout = nativeLayout(h.state), destination = structuredClone(layout.children[0]);
    Object.assign(destination.attributes, { id: 'swipe-end', accessibilityId: '9007199254740993', hashcode: 'destination', bounds: '[280,400][360,480]' });
    layout.children.push(destination); return layout;
  };
  const result = await h.runtime.act(request(h, { action: { kind: 'swipe', to: { selector: { id: 'swipe-end' } } } }));
  assert.equal(result.failure, 'TARGET_FACT_UNAVAILABLE'); assert.equal(result.effect, 'not_applied'); assert.deepEqual(h.mutations, []);
});
test('unrepresentable timing, keys text mode and wide AX selectors reject before effects', async () => {
  for (const options of [{ action: { kind: 'longPress', durationMs: 500 } }, { action: { kind: 'type', text: 'text', mode: 'keys' } }]) {
    const h = harness(), result = await h.runtime.act(request(h, options));
    assert.equal(result.effect, 'not_applied'); assert.ok(result.failure); assert.deepEqual(h.mutations, []);
  }
  const h = harness(); h.fixture.layout = () => { const layout = nativeLayout(h.state); layout.children[0].attributes.accessibilityId = '9007199254740993'; return layout; };
  const result = await h.runtime.act(request(h));
  assert.equal(result.failure, 'TARGET_FACT_UNAVAILABLE'); assert.deepEqual(h.mutations, []);
});
test('UiTest speed-only gestures reject unrepresentable caller durations before input', async () => {
  for (const action of [
    { kind: 'swipe', to: { point: [42, 130] }, durationMs: 10000 },
    { kind: 'drag', to: { point: [42, 130] }, durationMs: 3000 },
    { kind: 'pinch', scale: 1.01, durationMs: 10000 },
  ]) {
    const h = harness();
    const result = await h.runtime.act(request(h, { target: { point: [40, 130] }, action }));
    assert.equal(result.failure, 'TARGET_FACT_UNAVAILABLE'); assert.equal(result.effect, 'not_applied'); assert.deepEqual(h.mutations, []);
  }
});
test('setChecked performs one click only when needed and verifies the original native identity', async () => {
  for (const initiallyChecked of [false, true]) {
    const h = harness(); let checked = initiallyChecked;
    h.fixture.layout = () => {
      const layout = nativeLayout(h.state); Object.assign(layout.children[0].attributes, { type: 'Checkbox', checkable: 'true', checked: String(checked) }); return layout;
    };
    h.fixture.after = async name => { if (name === 'component.click') checked = !checked; };
    const result = await h.runtime.act(request(h, { action: { kind: 'setChecked', checked: true } }));
    assert.equal(result.effect, initiallyChecked ? 'not_applied' : 'applied'); assert.equal(result.failure, undefined);
    assert.deepEqual(h.mutations, initiallyChecked ? [] : ['component.click']); assert.equal(checked, true);
  }
});
test('satisfied setChecked reads disabled or covered targets without touch binding or an invented point', async () => {
  for (const attributes of [
    { enabled: 'false', clickable: 'false' },
    { visible: 'false', clickable: 'false', bounds: '[0,0][0,0]' },
    { enabled: 'false', visible: 'false', bounds: '[0,0][0,0]', accessibilityId: '9007199254740993' },
  ]) {
    const h = harness();
    h.fixture.layout = () => {
      const layout = nativeLayout(h.state);
      Object.assign(layout.children[0].attributes, { type: 'Checkbox', checkable: 'true', checked: 'true' }, attributes);
      return layout;
    };
    h.fixture.hook = async name => { if (name === 'findComponents' || name.startsWith('component.')) throw new Error('read-only state must not bind touch'); };
    const result = await h.runtime.act(request(h, { action: { kind: 'setChecked', checked: true } }));
    assert.equal(result.failure, undefined); assert.equal(result.effect, 'not_applied');
    assert.equal(result.target.matchCount, 1); assert.equal(result.target.point, undefined);
    assert.deepEqual(h.mutations, []); assert.ok(!h.calls.some(call => call.name === 'findComponents' || call.name.startsWith('component.')));
    assert.equal(h.calls.filter(call => call.name === 'layout').length, 2);
  }
});
test('setChecked still needs input actionability when its current state differs', async () => {
  const h = harness(); h.state.enabled = false;
  h.fixture.layout = () => {
    const layout = nativeLayout(h.state); Object.assign(layout.children[0].attributes, { type: 'Checkbox', checkable: 'true', checked: 'false' }); return layout;
  };
  const result = await h.runtime.act(request(h, { action: { kind: 'setChecked', checked: true }, timeoutMs: 15 }));
  assert.equal(result.failure, 'TIMEOUT'); assert.equal(result.effect, 'not_applied'); assert.deepEqual(h.mutations, []);
});
test('satisfied setChecked retains required state and requested verification fact checks', async () => {
  for (const verify of [undefined, { kind: 'valueEquals', value: '' }]) {
    const h = harness(); let reads = 0;
    h.fixture.layout = () => {
      const layout = nativeLayout(h.state);
      Object.assign(layout.children[0].attributes, { type: 'Checkbox', checkable: verify === undefined && ++reads > 1 ? 'false' : 'true', checked: 'true' });
      return layout;
    };
    const result = await h.runtime.act(request(h, { action: { kind: 'setChecked', checked: true }, ...(verify ? { verify } : {}) }));
    assert.equal(result.failure, 'TARGET_FACT_UNAVAILABLE'); assert.equal(result.effect, 'not_applied');
    assert.equal(result.target.point, undefined); assert.deepEqual(h.mutations, []);
  }
});
test('scrollUntil obeys the explicit swipe limit and captures the complete action delta', async () => {
  for (const maxSwipes of [0, 1]) {
    const h = harness(); let found = false;
    h.fixture.layout = () => {
      const layout = nativeLayout(h.state), root = layout.children[0];
      Object.assign(root.attributes, { type: 'List', scrollable: 'true' });
      if (found) {
        const child = structuredClone(root); child.attributes.id = 'destination'; child.attributes.accessibilityId = '43';
        child.attributes.hashcode = 'destination-hash'; child.attributes.bounds = '[30,110][350,150]'; root.children.push(child);
      }
      return layout;
    };
    h.fixture.after = async name => { if (name === 'swipe') found = true; };
    const result = await h.runtime.act(request(h, { action: { kind: 'scrollUntil', direction: 'up', until: { id: 'destination' }, maxSwipes }, capture: 'afterTreeDiff' }));
    assert.equal(result.effect, maxSwipes ? 'applied' : 'not_applied'); assert.equal(result.failure, maxSwipes ? undefined : 'SCROLL_EXHAUSTED');
    assert.deepEqual(h.mutations, maxSwipes ? ['swipe'] : []);
    if (maxSwipes) assert.equal(result.after.treeDiff.find(entry => entry.id === 'destination').change, 'added');
  }
});
test('scrollUntil needs no container or touch binding when its target is already visible', async () => {
  const h = harness(); h.state.enabled = false;
  h.fixture.layout = () => {
    const layout = nativeLayout(h.state); layout.children[0].attributes.accessibilityId = '9007199254740993'; return layout;
  };
  const result = await h.runtime.act(request(h, { target: undefined, action: { kind: 'scrollUntil', direction: 'up', until: { id: h.state.id } } }));
  assert.equal(result.failure, undefined); assert.equal(result.effect, 'not_applied');
  assert.equal(result.target.point, undefined); assert.deepEqual(h.mutations, []);
  assert.ok(!h.calls.some(call => call.name === 'findComponents'));
});
test('scrollUntil without a declared container uses only a unique actual scrollable node', async () => {
  for (const ambiguous of [false, true]) {
    const h = harness(); let found = false;
    h.fixture.layout = () => {
      const layout = nativeLayout(h.state); Object.assign(layout.children[0].attributes, { type: 'List', scrollable: 'true' });
      if (ambiguous || found) {
        const node = structuredClone(layout.children[0]);
        Object.assign(node.attributes, { id: found ? 'destination' : 'second-list', accessibilityId: '43', hashcode: 'second', scrollable: ambiguous ? 'true' : 'false' });
        layout.children.push(node);
      }
      return layout;
    };
    h.fixture.after = async name => { if (name === 'swipe') found = true; };
    const result = await h.runtime.act(request(h, { target: undefined, action: { kind: 'scrollUntil', direction: 'up', until: { id: 'destination' }, maxSwipes: 1 } }));
    assert.equal(result.failure, ambiguous ? 'AMBIGUOUS' : undefined); assert.equal(result.effect, ambiguous ? 'not_applied' : 'applied');
    assert.deepEqual(h.mutations, ambiguous ? [] : ['swipe']);
  }
});
test('scrollUntil cannot finish on a matching target outside its declared container', async () => {
  const h = harness();
  h.fixture.layout = () => {
    const layout = nativeLayout(h.state), outside = structuredClone(layout.children[0]);
    Object.assign(layout.children[0].attributes, { type: 'List', scrollable: 'true' });
    Object.assign(outside.attributes, { id: 'destination', accessibilityId: '43', hashcode: 'outside' });
    layout.children.push(outside); return layout;
  };
  const result = await h.runtime.act(request(h, { action: { kind: 'scrollUntil', direction: 'up', until: { id: 'destination' }, maxSwipes: 0 } }));
  assert.equal(result.failure, 'SCROLL_EXHAUSTED'); assert.equal(result.effect, 'not_applied'); assert.deepEqual(h.mutations, []);
});
test('cleanup failure preserves a settled input effect and closes admission', async () => {
  const h = harness(); let applied = false;
  h.fixture.after = async name => { if (name === 'component.click') applied = true; };
  h.fixture.hook = async name => { if (name === 'cleanup' && applied) throw new Error('cleanup unconfirmed'); };
  const result = await h.runtime.act(request(h));
  assert.equal(result.effect, 'applied'); assert.equal(result.failure, 'CAPTURE_FAILED'); assert.equal(h.status().state, 'restart_required');
  assert.equal((await query(h)).result.effect, 'applied'); assert.deepEqual(h.mutations, ['component.click']);
});
test('portable selector composition agrees with captured order, real ancestry and RE2 text semantics', () => {
  const node = (id, text, children = []) => ({ nodeId: id, id, text, bounds: [0, 0, 100, 100], enabled: true, visible: true, children });
  const tree = [node('list', '', [node('row', '第一行 猫', [node('badge', '已选')]), node('row', 'Second É猫', [node('badge', '可用')])]), node('outside', '已选')];
  const run = selector => source.resolveNativeSelector(tree, selector, () => {}).map(value => value.text);
  assert.deepEqual(run({ kind: 'nth', locator: { id: 'row' }, index: -1 }), ['Second É猫']);
  assert.deepEqual(run({ kind: 'descendant', ancestor: { id: 'row' }, locator: { text: '已选' } }), ['已选']);
  assert.deepEqual(run({ kind: 'filter', locator: { id: 'row' }, hasText: '猫 已选' }), ['第一行 猫']);
  assert.deepEqual(run({ kind: 'filter', locator: { id: 'row' }, hasNot: { text: '已选' } }), ['Second É猫']);
  assert.deepEqual(run({ text: { mode: 'regex', pattern: '^second é猫$', flags: 'i' } }), ['Second É猫']);
  for (const [text, pattern, expected] of [['end\n', '^end$', false], ['end\r', '^end$', false], ['end\r\n', '^end$', false], ['🙂', '^.$', true], ['\r', '^.$', true], ['\u00a0', '^\\s$', false]]) {
    assert.equal(source.resolveNativeSelector([node('text', text)], { text: { mode: 'regex', pattern } }, () => {}).length > 0, expected);
  }
  for (const pattern of ['(a+)+$', 'a|b', '(?=x)', '\\p{Han}']) {
    assert.throws(() => source.resolveNativeSelector([], { text: { mode: 'regex', pattern } }, () => {}), source.NativeSelectorUnavailable);
  }
  for (const text of ['prefix\rvalue', 'prefix\nvalue', 'prefix\u2028value']) {
    // JS matches all three with m; the portable RE2 contract only accepts LF.
    assert.equal(/^value$/m.test(text), true);
    assert.throws(() => source.resolveNativeSelector([node('text', text)], { text: { mode: 'regex', pattern: '^value$', flags: 'm' } }, () => {}), source.NativeSelectorUnavailable);
  }
});
test('a failed pure capture retains the lane until the real cleanup drain settles', async () => {
  const h = harness(), entered = deferred(), release = deferred(); let captureFailed = false;
  h.fixture.hook = async (name, args) => {
    if (name === 'screenshot') { captureFailed = true; throw new Error('lost screenshot reply'); }
    if (name === 'cleanup' && captureFailed && args[0] === true) { entered.resolve(); await release.promise; }
  };
  const pending = h.runtime.act(request(h, { capture: 'afterScreenshot' })); await entered.promise;
  assert.equal(h.status().state, 'running');
  const blocked = await h.runtime.act(request(h, { actionId: 'blocked-during-drain', sequence: '2' }));
  assert.equal(blocked.failure, 'SESSION_BUSY'); release.resolve();
  const result = await pending; assert.equal(result.effect, 'applied'); assert.equal(result.failure, 'CAPTURE_FAILED');
  assert.deepEqual(h.mutations, ['component.click']); assert.equal(h.status().state, 'idle');
});
test('Act shares legacy admission and a new session cannot reuse old result identities', async () => {
  const h = harness(), entered = deferred(), release = deferred();
  h.fixture.hook = async name => { if (name === 'component.click') { entered.resolve(); await release.promise; } };
  const action = request(h), pending = h.runtime.act(action); await entered.promise;
  const legacy = h.command('terminate'); legacy.sequence = '2';
  const refused = await h.runtime.execute(legacy);
  assert.equal(refused.status, 'rejected'); assert.equal(refused.code, 'NATIVE_SESSION_BUSY');
  release.resolve(); assert.equal((await pending).effect, 'applied');
  const oldSession = h.id(); h.stop(); await h.runtime.open(oldSession);
  assert.notEqual(h.id(), oldSession); assert.equal((await query(h)).status, 'unknown');
  await assert.rejects(h.runtime.queryAct({ sessionId: oldSession, actionId: action.actionId }));
  assert.equal((await h.runtime.act(action)).failure, 'SESSION_CHANGED'); assert.deepEqual(h.mutations, ['component.click']);
});
test('remounting the same portable target cannot satisfy verify gone', async () => {
  const h = harness(); h.fixture.after = async name => { if (name === 'component.click') h.state.hash = 'remounted-target'; };
  const result = await h.runtime.act(request(h, { verify: { kind: 'gone' }, timeoutMs: 15 }));
  assert.equal(result.effect, 'applied'); assert.equal(result.failure, 'TIMEOUT'); assert.deepEqual(h.mutations, ['component.click']);
});
test('filter text predicates preserve unavailable descendant text through negation', () => {
  const child = { nodeId: 'child', id: 'child', text: '', unavailableFields: ['text'], bounds: [0, 0, 20, 20], enabled: true };
  const row = { nodeId: 'row', id: 'row', text: 'known', bounds: [0, 0, 100, 100], enabled: true, children: [child] };
  for (const predicate of [{ hasText: 'missing' }, { hasNotText: 'missing' }, { hasText: '' }, { hasNotText: '' }]) {
    assert.throws(() => source.resolveNativeSelector([row], { kind: 'filter', locator: { id: 'row' }, ...predicate }, () => {}), source.NativeSelectorUnavailable);
  }
  delete child.unavailableFields;
  const certain = source.resolveNativeSelector([row], { kind: 'filter', locator: { id: 'row' }, hasNotText: 'missing' }, () => {});
  assert.deepEqual(certain.map(value => value.id), ['row']);
});

test('explicit scrollUntil uses the guarded region even when AX scrollable is false or unavailable', async () => {
  for (const scrollable of ['false', undefined]) {
    const h = harness(); let found = false;
    h.fixture.layout = () => {
      const layout = nativeLayout(h.state), root = layout.children[0];
      root.attributes.type = 'CustomView';
      if (scrollable === undefined) delete root.attributes.scrollable;
      else root.attributes.scrollable = scrollable;
      if (found) {
        const child = structuredClone(root); child.children = [];
        Object.assign(child.attributes, {id: 'destination', accessibilityId: '43', hashcode: 'destination', bounds: '[30,110][350,150]'});
        root.children.push(child);
      }
      return layout;
    };
    const captured = source.parseNativeLayout(JSON.stringify(h.fixture.layout()), app, '1', 400, 800);
    assert.equal(captured.nodes[0].scrollable, scrollable === undefined ? undefined : false);
    if (scrollable === undefined) assert.throws(() => source.resolveNativeSelector(captured.tree, {scrollable: true}, () => {}), source.NativeSelectorUnavailable);
    h.fixture.after = async name => { if (name === 'swipe') found = true; };
    const action = request(h, {action: {kind: 'scrollUntil', direction: 'up', until: {id: 'destination'}, maxSwipes: 1}});
    const result = await h.runtime.act(action);
    assert.equal(result.failure, undefined); assert.equal(result.effect, 'applied');
    assert.deepEqual(h.mutations, ['swipe']);
    assert.deepEqual((await query(h)).result, result);
    assert.deepEqual(await h.runtime.act(action), result); assert.deepEqual(h.mutations, ['swipe']);
  }
});

test('implicit scrollUntil cannot infer a container from missing AX scrollable', async () => {
  const h = harness();
  h.fixture.layout = () => { const layout = nativeLayout(h.state); delete layout.children[0].attributes.scrollable; return layout; };
  const result = await h.runtime.act(request(h, {target: undefined,
    action: {kind: 'scrollUntil', direction: 'up', until: {id: 'destination'}, maxSwipes: 1}}));
  assert.equal(result.failure, 'TARGET_FACT_UNAVAILABLE'); assert.equal(result.effect, 'not_applied');
  assert.deepEqual(h.mutations, []);
});

test('explicit non-scrollable regions keep uniqueness, enabled and cancellation admission', async () => {
  for (const change of ['ambiguous', 'disabled', 'cancelled']) {
    const h = harness();
    h.fixture.layout = () => {
      const layout = nativeLayout(h.state), root = layout.children[0]; root.attributes.scrollable = 'false';
      if (change === 'disabled') root.attributes.enabled = 'false';
      if (change === 'ambiguous') {
        const duplicate = structuredClone(root); Object.assign(duplicate.attributes, {accessibilityId: '43', hashcode: 'duplicate'}); layout.children.push(duplicate);
      }
      return layout;
    };
    if (change === 'cancelled') h.fixture.hook = async name => { if (name === 'layout') h.stop(); };
    const result = await h.runtime.act(request(h, {timeoutMs: 15,
      action: {kind: 'scrollUntil', direction: 'up', until: {id: 'destination'}, maxSwipes: 1}}));
    assert.equal(result.failure, change === 'ambiguous' ? 'AMBIGUOUS' : change === 'disabled' ? 'TIMEOUT' : 'CANCELLED');
    assert.equal(result.effect, 'not_applied'); assert.deepEqual(h.mutations, []);
  }
});

test('default swipe and drag preserve a 300ms physical duration across densities', async () => {
  for (const kind of ['swipe', 'drag']) for (const density of [1, 2, 3.25]) {
    const h = harness(); h.state.width = 400 * density; h.state.height = 800 * density;
    const from = [40 * density, 100 * density], to = [40 * density, 700 * density];
    const result = await h.runtime.act(request(h, {target: {point: from}, action: {kind, to: {point: to}}}));
    assert.equal(result.failure, undefined); assert.equal(result.effect, 'applied');
    const call = h.calls.find(call => call.name === kind);
    assert.deepEqual(call.args, [...from, ...to, 2000 * density]);
    assert.equal(Math.hypot(to[0] - from[0], to[1] - from[1]) / call.args[4] * 1000, 300);
    assert.deepEqual(h.mutations, [kind]);
  }
});

test('only unspecified gesture durations may use SDK speed boundaries', async () => {
  for (const [distance, speed, explicitDuration] of [[2, 200, 300], [20000, 40000, 300]]) {
    for (const kind of ['swipe', 'drag']) {
      const h = harness(); h.state.height = 21000;
      const target = {point: [40, 100]}, to = {point: [40, 100 + distance]};
      const result = await h.runtime.act(request(h, {target, action: {kind, to}}));
      assert.equal(result.failure, undefined);
      assert.equal(h.calls.find(call => call.name === kind).args[4], speed);
      assert.equal(distance / speed * 1000, distance === 2 ? 10 : 500);
      const strict = harness(); strict.state.height = 21000;
      const rejected = await strict.runtime.act(request(strict, {target, action: {kind, to, durationMs: explicitDuration}}));
      assert.equal(rejected.failure, 'TARGET_FACT_UNAVAILABLE'); assert.equal(rejected.effect, 'not_applied');
      assert.deepEqual(strict.mutations, []);
    }
  }
});

// Android/iOS share this rule: native visible=true alone cannot satisfy a
// search outside the selected region's same-frame ancestor clipping.
test('scrollUntil consumes the actual ancestor-clipped region and rechecks its until in that frame', async () => {
  for (const revealed of [true, false]) {
    const h = harness(); let moved = false;
    h.fixture.layout = () => {
      const region = nativeLayout(h.state).children[0];
      region.attributes.type = 'Column'; region.attributes.bounds = '[20,100][380,500]';
      const arrived = structuredClone(region);
      Object.assign(arrived.attributes, {id:'arrived',accessibilityId:'43',hashcode:'7:43',bounds:moved?'[40,180][100,220]':'[40,350][100,400]'});
      region.children = [arrived];
      const window = structuredClone(region);
      Object.assign(window.attributes, {id:'window',type:'WindowScene',accessibilityId:'77',hashcode:'7:77',bounds:'[0,0][400,300]'});
      window.children = [region];
      return {attributes:{},children:[window]};
    };
    h.fixture.after = async name => { if (name === 'swipe' && revealed) moved = true; };
    const result = await h.runtime.act(request(h, {action:{kind:'scrollUntil',direction:'up',until:{id:'arrived'},maxSwipes:1}}));
    assert.equal(result.effect,'applied');assert.equal(result.failure,revealed?undefined:'SCROLL_EXHAUSTED');
    const swipes = h.calls.filter(call=>call.name==='swipe');assert.equal(swipes.length,1);
    assert.deepEqual(swipes[0].args.slice(0,4),[200,260,200,140]);
    assert.deepEqual((await query(h)).result,result);
  }
});

test('an unclosed scroll swipe remains unknown and cannot trigger the next search input', async () => {
  const h = harness();let dispatched=0;
  h.fixture.hook=async name=>{if(name==='swipe'){dispatched++;throw new Error('SDK callback lost');}};
  const action=request(h,{action:{kind:'scrollUntil',direction:'up',until:{id:'missing'},maxSwipes:2}});
  const result=await h.runtime.act(action);
  assert.equal(result.effect,'unknown');assert.equal(result.failure,'INJECTION_UNCONFIRMED');
  assert.equal(dispatched,1);assert.equal(h.status().state,'restart_required');
  assert.deepEqual((await query(h)).result,result);assert.deepEqual(await h.runtime.act(action),result);
  assert.equal(dispatched,1);
});
