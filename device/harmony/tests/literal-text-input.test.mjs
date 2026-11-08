import assert from 'node:assert/strict';
import {after, test} from 'node:test';
import {createRequire} from 'node:module';
import {execFileSync} from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {source, schema, app, harness, deferred} from './native-harness.mjs';

const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'vilox-uitest-napi-string-'));
after(() => fs.rmSync(directory, {recursive: true, force: true}));
const include = [path.resolve(path.dirname(process.execPath), '../include/node'), '/opt/homebrew/include/node',
  '/usr/local/include/node', '/Applications/DevEco-Studio.app/Contents/tools/node/include/node']
  .find(value => fs.existsSync(path.join(value, 'node_api.h')));
assert.ok(include, 'Installed Node NAPI headers are required; no dependency download');
const library = path.join(directory, 'uitest_napi_string.node');
execFileSync('clang++', ['-std=c++17', '-Wall', '-Wextra', '-Werror', '-shared', '-fPIC',
  ...(process.platform === 'darwin' ? ['-undefined', 'dynamic_lookup'] : []), '-I', include,
  fileURLToPath(new URL('./uitest_napi_string.cpp', import.meta.url)), '-o', library], {timeout: 30000});
const napi = createRequire(import.meta.url)(library);
const isPaste = call => call.name === 'triggerCombineKeys' && call.args[1] === 2038;
const isEnd = call => call.name === 'triggerCombineKeys' && call.args[1] === 2082;

test('real NAPI fixed buffer truncates the complete 2000-Han UiTest parameter JSON before parsing', () => {
  const original = JSON.stringify([{x: 210, y: 230}, '汉'.repeat(2000), {addition: false, paste: true}]);
  assert.ok(Buffer.byteLength(original) > 6000);
  const copied = napi.copy(original);
  assert.ok(Buffer.byteLength(copied) <= 1023);
  assert.throws(() => JSON.parse(copied), SyntaxError);
  assert.equal(napi.copy('[2072,2038]'), '[2072,2038]');
});

function literalHarness() {
  const h = harness();
  h.fixture.hook = async (name, args) => {
    if (name === 'triggerCombineKeys' || name === 'triggerKey') {
      assert.deepEqual(JSON.parse(napi.copy(JSON.stringify(args))), args);
    }
  };
  return h;
}
function request(h, text = '汉'.repeat(2000), mode = 'replace') {
  return {protocolVersion: '2.0.0', sessionId: h.id(), actionId: 'long-text', sequence: '1', app,
    target: {selector: {id: h.state.id}}, action: {kind: 'type', text, mode}, timeoutMs: 1000};
}

test('production Act stages complete local-only literal text and uses only small NAPI key arguments', async () => {
  for (const text of ['汉'.repeat(2000), 'start\r\n' + 'different 👩🏽‍💻 e\u0301 \\"\t\u0000 line\n'.repeat(180) + 'END']) {
    for (const mode of ['replace', 'append']) {
      const h = literalHarness(); h.state.text = 'first line\nold middle\nLAST';
      h.state.caret = 3;
      const action = request(h, text, mode), before = h.state.text, result = await h.runtime.act(action);
      assert.equal(result.effect, 'applied'); assert.equal(result.failure, undefined);
      assert.equal(h.state.text, (mode === 'append' ? before : '') + text);
      assert.deepEqual(h.calls.filter(call => call.name === 'clipboard.setData').map(call => call.args), [[text, 1, 'text/plain']]);
      assert.equal(h.calls.filter(isPaste).length, 1);
      assert.equal(h.calls.filter(isEnd).length, mode === 'append' ? 1 : 0);
      assert.equal(h.calls.filter(call => call.name === 'component.click').length, 1);
      assert.equal(h.calls.some(call => call.name === 'inputText'), false);
      // No reread/restore of global clipboard, or replay from action/query IDs.
      const count = h.mutations.length;
      assert.deepEqual((await h.runtime.queryAct({sessionId: h.id(), actionId: action.actionId})).result, result);
      assert.deepEqual(await h.runtime.act(action), result); assert.equal(h.mutations.length, count);
      assert.equal(h.state.clipboard, text); assert.equal(h.status().state, 'idle');
    }
  }
});

for (const change of ['identity', 'focus', 'enabled', 'visible', 'foreground', 'stop', 'deadline']) {
  test('clipboard completion followed by ' + change + ' permits no paste or clear on a different target', async () => {
    const h = literalHarness(); let now = 0; h.fixture.now = () => now;
    h.state.text = 'old value';
    h.fixture.after = async name => {
      if (name !== 'clipboard.setData') return;
      if (change === 'identity') h.state.hash = '7:replacement';
      if (change === 'focus') h.state.focused = false;
      if (change === 'enabled') h.state.enabled = false;
      if (change === 'visible') h.state.visible = false;
      if (change === 'foreground') h.state.app = 'org.example.other';
      if (change === 'stop') h.stop();
      if (change === 'deadline') now = 1001;
    };
    const result = await h.runtime.act(request(h));
    assert.equal(result.effect, 'applied'); assert.ok(result.failure);
    assert.deepEqual(h.mutations, ['component.click', 'clipboard.setData']);
    assert.equal(h.state.text, 'old value');
    assert.equal(h.status().state, change === 'stop' ? 'stopped' : 'idle');
  });
}

test('append rechecks the same target after Ctrl+End before admitting the paste', async () => {
  const h = literalHarness(); h.state.text = 'line1\nline2\nline3';
  h.fixture.after = async (name, args) => { if (isEnd({name,args})) h.state.hash = '7:replacement'; };
  const result = await h.runtime.act(request(h, 'suffix', 'append'));
  assert.equal(result.effect, 'applied'); assert.ok(result.failure);
  assert.equal(h.calls.filter(isEnd).length, 1); assert.equal(h.calls.filter(isPaste).length, 0);
  assert.equal(h.state.text, 'line1\nline2\nline3');
});

test('clipboard busy/prohibited failures retain checked SDK codes, do not clear the editor or retry', async () => {
  for (const code of [27787277, 27787278]) {
    const h = literalHarness(); h.state.text = 'old value';
    h.fixture.hook = async name => { if (name === 'clipboard.setData') throw {code, message: 'private text or App identifier'}; };
    const logs = [], prior = console.error; console.error = value => logs.push(value);
    let result;
    try { result = await h.runtime.act(request(h)); } finally { console.error = prior; }
    assert.equal(result.effect, 'unknown'); assert.equal(result.failure, 'INJECTION_UNCONFIRMED');
    assert.equal(h.calls.filter(call => call.name === 'clipboard.setData').length, 1);
    assert.equal(h.calls.filter(isPaste).length, 0); assert.equal(h.state.text, 'old value');
    assert.equal(h.status().state, 'restart_required');
    assert.equal(logs.length, 1); assert.match(logs[0], new RegExp('step=clipboard .*sdkCode=' + code));
    assert.doesNotMatch(logs[0], /private text|App identifier|汉/);
  }
});

test('unknown paste keeps the original receipt and never rewrites clipboard or injects input again', async () => {
  const h = literalHarness(), original = h.fixture.hook;
  h.fixture.hook = async (name, args) => { await original(name, args); if (isPaste({name,args})) throw new Error('SDK completion lost'); };
  const action = request(h), result = await h.runtime.act(action);
  assert.equal(result.effect, 'unknown'); assert.equal(result.failure, 'INJECTION_UNCONFIRMED');
  assert.equal(h.calls.filter(isPaste).length, 1); assert.equal(h.status().state, 'restart_required');
  assert.deepEqual((await h.runtime.queryAct({sessionId: h.id(), actionId: action.actionId})).result, result);
  assert.deepEqual(await h.runtime.act(action), result);
  assert.equal(h.calls.filter(isPaste).length, 1); assert.equal(h.calls.filter(call => call.name === 'clipboard.setData').length, 1);
});

test('stop during asynchronous clipboard write retains the lane until completion without clearing or pasting', async () => {
  const h = literalHarness(), entered = deferred(), release = deferred();
  h.state.text = 'old';
  h.fixture.hook = async name => { if (name === 'clipboard.setData') { entered.resolve(); await release.promise; } };
  const pending = h.runtime.act(request(h)); await entered.promise;
  const beforeStop = h.calls.filter(call => call.name === 'cleanup').length;
  assert.equal(h.stop().state, 'stopping');
  assert.equal(h.calls.filter(call => call.name === 'cleanup').length, beforeStop);
  release.resolve(); const result = await pending;
  assert.equal(result.effect, 'applied'); assert.equal(result.failure, 'CANCELLED');
  assert.equal(h.state.text, 'old'); assert.equal(h.calls.filter(isPaste).length, 0); assert.equal(h.status().state, 'stopped');
  assert.ok(h.calls.filter(call => call.name === 'cleanup').length > beforeStop);
});

test('production HTTP framing assembles every split UTF-8 byte and query does not duplicate literal paste', async () => {
  const h = literalHarness(), server = new source.NativeServer(h.config, '/diagnostic', schema, h.driver, h.diagnostic);
  const sessionId = server.runtime.hello('device').session.sessionId, action = {...request(h), sessionId};
  async function exchange(route, value) {
    const callbacks = new Map(), sent = [];
    let finish; const closed = new Promise(resolve => { finish = resolve; });
    server.accept({on: (name, callback) => callbacks.set(name, callback), off: name => callbacks.delete(name),
      async send({data}) { sent.push(data); }, async close() { finish(); }});
    const body = JSON.stringify(value);
    const wire = Buffer.from(`POST ${route} HTTP/1.1\r\nContent-Length: ${Buffer.byteLength(body)}\r\nConnection: close\r\n\r\n${body}`);
    for (let offset = 0; offset < wire.length; offset++) callbacks.get('message')({message: Uint8Array.of(wire[offset]).buffer});
    await closed;
    assert.equal(sent.length, 1); assert.match(sent[0], /^HTTP\/1.1 200 OK/);
    return JSON.parse(sent[0].split('\r\n\r\n')[1]);
  }
  const result = await exchange('/v2/act', action);
  assert.equal(result.failure, undefined); assert.equal(result.effect, 'applied'); assert.equal(h.state.text, action.action.text);
  assert.deepEqual((await exchange('/v2/act/query', {sessionId, actionId: action.actionId})).result, result);
  assert.equal(h.calls.filter(isPaste).length, 1);
});

test('default type verification settles SDK acknowledgement when App maxlength discards an appended suffix', async () => {
  const h = literalHarness(); h.state.text = '汉'.repeat(2000);
  h.fixture.after = async (name, args) => { if (isPaste({name,args})) h.state.text = h.state.text.slice(0, 2000); };
  const action = request(h, '尾', 'append'), result = await h.runtime.act(action);
  assert.equal(result.effect, 'applied'); assert.equal(result.failure, undefined);
  assert.equal(h.state.text, '汉'.repeat(2000)); assert.equal(h.calls.filter(isPaste).length, 1);
  assert.equal(h.status().state, 'idle');
  assert.deepEqual((await h.runtime.queryAct({sessionId: h.id(), actionId: action.actionId})).result, result);
  assert.deepEqual(await h.runtime.act(action), result); assert.equal(h.calls.filter(isPaste).length, 1);
});

test('default type verification permits App normalization while explicit equality still needs readable public facts', async () => {
  for (const explicit of [false, true]) {
    const h = literalHarness();
    h.fixture.after = async (name, args) => { if (isPaste({name,args})) h.state.text = 'NORMALIZED'; };
    const action = {...request(h, 'original'), ...(explicit ? {verify: {kind: 'valueEquals', value: 'original'}} : {})};
    const result = await h.runtime.act(action);
    assert.equal(result.effect, 'applied');
    assert.equal(result.failure, explicit ? 'TARGET_FACT_UNAVAILABLE' : undefined);
    assert.equal(h.state.text, 'NORMALIZED'); assert.equal(h.calls.filter(isPaste).length, 1);
  }
});
