import assert from 'node:assert/strict';
import {test} from 'node:test';
import {harness, nativeLayout, app} from './native-harness.mjs';

const isPaste = (name, args) => name === 'triggerCombineKeys' && args[1] === 2038;
function input(h, text, sequence = '1', mode = 'replace') {
  return {protocolVersion: '2.0.0', sessionId: h.id(), actionId: 'phase-' + sequence,
    sequence, app, target: {selector: {id: h.state.id}}, action: {kind: 'type', text, mode}, timeoutMs: 1000};
}
async function recording(body) {
  const logs = [], errors = [], info = console.info, error = console.error;
  console.info = message => logs.push(message); console.error = message => errors.push(message);
  try { await body(logs, errors); } finally { console.info = info; console.error = error; }
}
function fields(logs) {
  return logs.map(line => {
    assert.match(line, /^VILOX_TEXT_INPUT_PHASE session=[a-f0-9-]+ sequence=[0-9]+ time_ms=[0-9]+ step=[a-z_]+ phase=[a-z_]+(?: valueEmpty=(?:true|false) focused=(?:true|false))?$/);
    return Object.fromEntries(line.slice('VILOX_TEXT_INPUT_PHASE '.length).split(' ').map(pair => pair.split('=')));
  });
}

test('same-hint literal records one exact original input and keeps plaintext and selector out of phases', async () => {
  await recording(async logs => {
    for (const hint of ['Username', 'Nickname']) {
      const h = harness(); h.fixture.now = () => 170;
      h.state.id = 'private-logical-id';
      h.fixture.layout = () => { const layout = nativeLayout(h.state); layout.children[0].attributes.hint = hint; return layout; };
      const start = logs.length, action = input(h, hint), result = await h.runtime.act(action);
      assert.equal(result.effect, 'applied'); assert.equal(result.failure, undefined);
      assert.equal(h.state.text, hint);
      const phases = fields(logs.slice(start));
      assert.ok(phases.every(entry => entry.session === h.id() && entry.sequence === '1' && entry.time_ms === '170'));
      assert.deepEqual(phases.filter(entry => entry.step === 'insert').map(entry => entry.phase), ['admitted', 'dispatch', 'completed']);
      assert.deepEqual(phases.filter(entry => entry.step === 'select_all').map(entry => entry.phase), ['admitted', 'not_needed']);
      assert.equal(phases.find(entry => entry.phase === 'readback').valueEmpty, 'false');
      assert.equal(phases.at(-1).phase, 'finished');
      assert.doesNotMatch(logs.slice(start).join('\n'), /Username|Nickname|private-logical-id|dev\.vilox/);
      const count = logs.length, mutations = h.mutations.length;
      assert.deepEqual(await h.runtime.act(action), result);
      assert.equal(logs.length, count); assert.equal(h.mutations.length, mutations);
    }
  });
});

test('long Unicode literal and append preserve exact values and one paste per original command', async () => {
  await recording(async logs => {
    const h = harness(), initial = '汉'.repeat(1200) + 'e\u0301👩🏽‍💻'.repeat(30), suffix = '追加🙂';
    assert.equal((await h.runtime.act(input(h, initial))).failure, undefined);
    assert.equal(h.state.text, initial);
    assert.equal((await h.runtime.act(input(h, suffix, '2', 'append'))).failure, undefined);
    assert.equal(h.state.text, initial + suffix);
    assert.deepEqual(h.calls.filter(call => call.name === 'clipboard.setData').map(call => call.args[0]), [initial, suffix]);
    assert.equal(h.calls.filter(call => isPaste(call.name, call.args)).length, 2);
    const phases = fields(logs).filter(entry => entry.sequence === '2');
    assert.deepEqual(phases.filter(entry => entry.step === 'move_to_end').map(entry => entry.phase), ['admitted', 'dispatch', 'completed']);
    assert.equal(phases.filter(entry => entry.step === 'insert' && entry.phase === 'dispatch').length, 1);
    assert.doesNotMatch(logs.join('\n'), /汉|追加|👩|🙂/);
  });
});

test('key completion and App value remain distinct facts without a hidden equality requirement or retry', async () => {
  await recording(async logs => {
    const h = harness();
    // Fault model of a missing/empty App paste callback. It does not identify
    // which unrecorded native stage caused the original device incident.
    h.fixture.after = async (name, args) => { if (isPaste(name, args)) h.state.text = ''; };
    const result = await h.runtime.act(input(h, 'Nickname'));
    assert.equal(result.effect, 'applied'); assert.equal(result.failure, undefined);
    const phases = fields(logs);
    assert.equal(phases.filter(entry => entry.step === 'insert' && entry.phase === 'completed').length, 1);
    assert.equal(phases.find(entry => entry.phase === 'readback').valueEmpty, 'true');
    assert.equal(phases.at(-1).phase, 'finished');
    assert.equal(h.calls.filter(call => isPaste(call.name, call.args)).length, 1);
  });
});

test('App formatting and masked values preserve SDK completion without asserting the requested literal', async () => {
  await recording(async logs => {
    for (const transformed of ['', 'FORMATTED', '••••']) {
      const h = harness();
      h.fixture.after = async (name, args) => { if (isPaste(name, args)) h.state.text = transformed; };
      const result = await h.runtime.act(input(h, 'private-requested-value'));
      assert.equal(result.failure, undefined); assert.equal(h.state.text, transformed);
    }
    assert.doesNotMatch(logs.join('\n'), /private-requested-value|FORMATTED|••••/);
  });
});

test('changed target or focus between staged clipboard and paste still denies the next mutation', async () => {
  await recording(async logs => {
    for (const change of ['identity', 'focus']) {
      const h = harness(), start = logs.length;
      h.fixture.after = async name => {
        if (name !== 'clipboard.setData') return;
        if (change === 'identity') h.state.hash = '7:replacement'; else h.state.focused = false;
      };
      const result = await h.runtime.act(input(h, 'private-value'));
      assert.equal(result.effect, 'applied'); assert.ok(result.failure);
      assert.equal(h.calls.filter(call => isPaste(call.name, call.args)).length, 0);
      const phases = fields(logs.slice(start));
      assert.equal(phases.filter(entry => entry.step === 'clipboard' && entry.phase === 'completed').length, 1);
      assert.equal(phases.some(entry => entry.step === 'insert' && entry.phase === 'dispatch'), false);
      assert.equal(phases.at(-1).phase, 'failed');
    }
  });
});

test('unknown paste logs unconfirmed once and preserves the original unknown receipt without resend', async () => {
  await recording(async (logs, errors) => {
    const h = harness();
    h.fixture.hook = async (name, args) => { if (isPaste(name, args)) throw {code: 17000007, message: 'private-SDK-error'}; };
    const action = input(h, 'private-requested-value'), result = await h.runtime.act(action);
    assert.equal(result.effect, 'unknown'); assert.equal(result.failure, 'INJECTION_UNCONFIRMED');
    assert.equal(h.status().state, 'restart_required');
    const phases = fields(logs);
    assert.deepEqual(phases.filter(entry => entry.step === 'insert').map(entry => entry.phase), ['admitted', 'dispatch', 'unconfirmed']);
    assert.equal(phases.some(entry => entry.phase === 'finished' || entry.phase === 'readback'), false);
    assert.equal(errors.length, 1); assert.match(errors[0], /sdkCode=17000007/);
    assert.doesNotMatch([...logs, ...errors].join('\n'), /private-SDK-error|private-requested-value|dev\.vilox/);
    const count = logs.length;
    assert.deepEqual(await h.runtime.act(action), result);
    assert.equal(logs.length, count); assert.equal(h.calls.filter(call => isPaste(call.name, call.args)).length, 1);
  });
});
