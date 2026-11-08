import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { createRequire } from 'node:module';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';
import { createUiTestSDKTestInclude } from './uitest-host-log-stub.mjs';

// Run the production server, capture and bridge over real local TCP. Only the
// Harmony SDK boundary and local diagnostic dependency are controlled here;
// these tests do not claim Harmony device acceptance.
const here = path.dirname(fileURLToPath(import.meta.url));
const require = createRequire(path.resolve(here, '../../../worker/package.json'));
const { build } = require('esbuild');
const native = path.resolve(here, '../entry/src/main/ets/native');
const nativeSchema = fs.readFileSync(path.resolve(here, '../../../contracts/generated/native-schema.json'), 'utf8');
const bundle = await build({
  stdin: { contents: "export {NativeServer} from './NativeServer'; export {NativeUiTest} from './NativeUiTest'; export {NativeIdentity} from './NativeIdentity';", resolveDir: native, loader: 'ts' },
  bundle: true, platform: 'node', format: 'cjs', write: false,
  loader: { '.ets': 'ts' }, resolveExtensions: ['.ets', '.ts', '.js'],
  plugins: [{ name: 'sdk-read-lifetime-boundary', setup(builder) {
    builder.onResolve({ filter: /^\.\/LocalRuntime$/ }, args => ({ path: args.path, namespace: 'fixture' }));
    builder.onLoad({ filter: /.*/, namespace: 'fixture' }, () => ({ loader: 'js', contents: 'export const LocalRuntime = { record() {} };' }));
    builder.onResolve({ filter: /^(@ohos\.|@kit\.)/ }, args => ({ path: args.path, namespace: 'sdk' }));
    builder.onLoad({ filter: /.*/, namespace: 'sdk' }, args => ({ loader: 'js', contents:
      args.path === '@ohos.net.socket' ? 'export default {constructTCPSocketServerInstance: () => fixture.socketServer};' :
      args.path === '@ohos.net.http' ? 'export default {RequestMethod:{GET:"GET",POST:"POST"},HttpDataType:{STRING:0},createHttp:()=>fixture.createHttp()};' :
      args.path === '@ohos.util' ? 'export default fixture.util;' :
      args.path === '@ohos.deviceInfo' ? 'export default {productModel:"SDK fixture",osFullName:"SDK fixture"};' :
      args.path === '@ohos.systemDateTime' ? 'export default {TimeType:{STARTUP:0},getUptime:()=>performance.now()};' :
      args.path === '@kit.TestKit' ? 'export const abilityDelegatorRegistry = {};' : 'export default {};' }));
  } }],
});
const binding = 'prepare_' + 'b'.repeat(32), app = 'dev.vilox.demo';
const turn = () => new Promise(setImmediate);
function deferred() { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no; }); return { promise, resolve, reject }; }
async function until(predicate) {
  const deadline = Date.now() + 5000;
  while (!predicate()) { assert.ok(Date.now() < deadline, 'controlled SDK test did not reach its barrier'); await turn(); }
}
function layout() {
  return { attributes: {}, children: [{ attributes: { bundleName: app, accessibilityId: '1', hostWindowId: '7', hashcode: '7:1',
    id: 'root', type: 'Button', text: '', bounds: '[0,0][100,200]', description: '', hint: '',
    enabled: 'true', clickable: 'true', visible: 'true', focused: 'false', selected: 'false', scrollable: 'false', checkable: 'false' }, children: [] }] };
}

async function harness({ pauseAt, beforeMessage, cleanupFailure = false, lostFirstRead = false } = {}) {
  const pause = deferred(), reached = deferred(), calls = [], events = [], connections = [], sockets = new Set(), logs = [];
  const clients = new Set();
  const handles = new Set(), rows = new Map(); let windowId = 0, destroyed = 0, active = 0, nativeIdentity;
  const fixture = { calls, events, connections, logs, handles, pauseAt, cleanupFailure };
  fixture.util = { generateRandomUUID: () => "session-unique",
    TextEncoder: class { encodeInto(value) { return new TextEncoder().encode(value); } },
    TextDecoder: { create() { return { decodeWithStream: bytes => new TextDecoder('utf-8', { fatal: true }).decode(bytes) }; } },
    Base64Helper: class {
      encodeToStringSync(bytes) { return Buffer.from(bytes).toString('base64'); }
      decodeSync(value) { return Uint8Array.from(Buffer.from(value, 'base64')); }
    },
  };
  fixture.createHttp = () => ({
    async request(url, options) {
      const route = url.split('/').slice(4).join('/');
      const args = JSON.parse(options.extraData || '[]');
      calls.push({ route, args, caller: options.header['X-Vilox-Object'] });
      const index = calls.length; events.push('start:' + index + ':' + route); active++;
      assert.equal(active, 1, 'capture and cleanup must use one serialized native lane');
      let reply;
      if (route === 'call/Driver.create') reply = { reply: { result: 'Driver#1' } };
      else if (route === 'call/Driver.findWindow') { const ref = 'UiWindow#' + (++windowId); handles.add(ref); reply = { reply: { result: ref } }; }
      else if (route === 'call/UiWindow.getBundleName') reply = { reply: { result: app } };
      else if (route === 'call/Driver.getDisplaySize') reply = { reply: { result: { x: 100, y: 200 } } };
      else if (route === 'call/Driver.getDisplayRotation') reply = { reply: { result: 0 } };
      else if (route === 'layout') reply = { layout: layout() };
      else if (route === 'screenshot') reply = { screenshot: Buffer.alloc(24, 1).toString('base64') };
      else if (route === 'call/BackendObjectsCleaner') reply = { reply: { result: null } };
      else if (route === 'call/Driver.click') reply = { reply: { result: null } };
      else assert.fail('unexpected native API ' + route);
      try {
        if (lostFirstRead && index === 1) {
          // The SDK request failed while the synchronous backend still owns
          // the call. Only a later serialized response can establish drain.
          fixture.backendPending = true; reached.resolve();
          throw Object.assign(new Error('read reply unavailable'), { code: 2300002 });
        }
        if (fixture.pauseAt === index || fixture.pauseAt === route) { reached.resolve(); await pause.promise; }
        if (route === 'call/BackendObjectsCleaner') {
          if (fixture.backendPending) { await pause.promise; fixture.backendPending = false; }
          if (fixture.cleanupFailure) throw Object.assign(new Error('controlled cleanup failure'), { code: 2300001 });
          for (const ref of args) { assert.equal(handles.delete(ref), true, 'every returned handle is cleaned exactly once'); }
        }
        events.push('complete:' + index + ':' + route);
        return { responseCode: 200, result: JSON.stringify({ preparationId: binding, pid: 71, ...reply }) };
      } finally { active--; }
    },
    destroy() { assert.equal(active, 0, 'no in-flight native request is destroyed by outer cancellation'); destroyed++; },
  });
  const serverEvents = new EventEmitter();
  const tcp = net.createServer({ allowHalfOpen: true }, raw => {
    sockets.add(raw); const callbacks = new EventEmitter();
    const connection = { callbacks, raw, sends: [],
      on: (name, callback) => callbacks.on(name, callback),
      off: (name, callback) => callbacks.off(name, callback),
      async send(options) { connection.sends.push(options.data); await new Promise((resolve, reject) => raw.write(options.data, error => error ? reject(error) : resolve())); },
      async close() { raw.end(); },
    };
    connections.push(connection); serverEvents.emit('connect', connection);
    raw.on('data', bytes => {
      if (beforeMessage) { callbacks.emit(beforeMessage, { code: 2300002 }); beforeMessage = undefined; }
      callbacks.emit('message', { message: Uint8Array.from(bytes).buffer });
    });
    // Official netstack emits close on receive EOF, including FIN half-close.
    raw.on('end', () => { events.push('socket:close'); callbacks.emit('close'); });
    raw.on('close', () => { sockets.delete(raw); callbacks.emit('close'); });
    raw.on('error', error => { if (callbacks.listenerCount('error')) callbacks.emit('error', error); });
  });
  fixture.socketServer = { on: (name, callback) => serverEvents.on(name, callback),
    async listen(options) { await new Promise((resolve, reject) => { tcp.once('error', reject); tcp.listen(options.port, options.address, resolve); }); },
    async close() { for (const socket of sockets) socket.destroy(); await new Promise(resolve => tcp.close(resolve)); },
  };
  const module = { exports: {} };
  vm.runInNewContext(bundle.outputFiles[0].text, { fixture, module, exports: module.exports, Uint8Array, ArrayBuffer,
    setTimeout, performance, console: { error: value => logs.push(value), info() {} } });
  const { NativeServer, NativeIdentity, NativeUiTest } = module.exports; nativeIdentity = NativeIdentity;
  const server = new NativeServer({ deviceId: 'test-device', preparationId: binding, port: 0, listenHost: '127.0.0.1', allowedApps: [app] }, '/files', nativeSchema, new NativeUiTest(binding), message => logs.push(message));
  await server.start();
  async function request(route = '/v2/observe', { lifetime = true, body, projection = 'combined', headers = '' } = {}) {
    if (body === undefined) body = { sessionId: server.runtime.hello('test-device').session.sessionId, ...(route === '/v2/observe' ? { projection } : route === '/v2/candidate' ? { fields: ['id', 'text', 'visible', 'keyboardVisible'] } : {}) };
    const client = net.createConnection({ host: '127.0.0.1', port: tcp.address().port, allowHalfOpen: true });
    clients.add(client); client.on('close', () => clients.delete(client));
    client.on('error', () => {}); let received = '';
    client.on('data', bytes => { received += bytes.toString(); });
    await new Promise(resolve => client.once('connect', resolve));
    await until(() => connections.some(connection => connection.raw.remotePort === client.localPort));
    const connection = connections.find(connection => connection.raw.remotePort === client.localPort), encoded = JSON.stringify(body);
    client.write('POST ' + route + ' HTTP/1.1\r\nConnection: close\r\nContent-Length: ' + Buffer.byteLength(encoded) + '\r\n' +
      (lifetime ? 'X-Vilox-Read-Lifetime: connection\r\n' : '') + headers + '\r\n' + encoded);
    return { client, connection, received: () => received,
      async abandon(kind) {
        if (kind === 'close') { client.end(); await until(() => events.includes('socket:close')); }
        else connection.callbacks.emit('error', { code: 2300002 });
      },
      async done() {
        try { await until(() => connection.callbacks.listenerCount('close') === 0 && connection.callbacks.listenerCount('error') === 0); }
        catch (error) { throw new Error('request did not finish: ' + JSON.stringify({ calls, events, logs, sends: connection.sends }), { cause: error }); }
        client.destroy();
      },
    };
  }
  return { fixture, server, executor: server.runtime.executor, status: () => server.runtime.hello('test-device').session, calls, events, handles, logs, rows, reached, pause, request,
    active: () => active, destroyed: () => destroyed,
    async close() {
      pause.resolve();
      try { await server.close(); }
      finally {
        for (const client of clients) client.destroy();
        for (const socket of sockets) socket.destroy();
        if (tcp.listening) await new Promise(resolve => tcp.close(resolve));
      }
    },
  };
}

async function productionReadTrace(route, projection) {
  const h = await harness();
  try {
    const r = await h.request(route, { projection }); await r.done();
    assert.match(r.connection.sends[0], /^HTTP\/1.1 200 OK/);
    const response = JSON.parse(r.connection.sends[0].split('\r\n\r\n')[1]);
    if (route === '/v2/observe') assert.equal(response.projection, projection);
    assert.equal(h.status().state, 'idle'); assert.equal(h.executor.seq, 1); assert.equal(h.handles.size, 0);
    assert.equal(h.calls.at(-1).route, 'call/BackendObjectsCleaner');
    assert.equal(h.calls.filter(call => call.route === 'call/BackendObjectsCleaner').length, 1);
    return h.calls.slice(0, -1).map(call => call.route);
  } finally { await h.close(); }
}
// Derive cancellation points from the production path for each projection.
// A newly added RPC must be tested too, rather than falling outside a numeric loop.
const observationTraces = [];
for (const projection of ['tree', 'pixels', 'combined']) observationTraces.push({ projection, routes: await productionReadTrace('/v2/observe', projection) });
const candidateTrace = await productionReadTrace('/v2/candidate');
test('production read traces honor every projection and expose all cancellation points', t => {
  for (const profile of observationTraces) {
    assert.ok(profile.routes.length > 0);
    assert.equal(profile.routes.includes('screenshot'), profile.projection !== 'tree');
    assert.equal(profile.routes.includes('layout'), profile.projection !== 'pixels');
    t.diagnostic(profile.projection + ': ' + profile.routes.join(' -> '));
  }
  assert.ok(candidateTrace.length > 0); assert.equal(candidateTrace.includes('screenshot'), false);
});
test('invalid observation projections are rejected by the production validator before SDK admission', async () => {
  const h = await harness();
  try {
    for (const projection of [undefined, 'auto']) {
      const body = { sessionId: h.status().sessionId, ...(projection === undefined ? {} : { projection }) };
      const r = await h.request('/v2/observe', { body }); await r.done();
      assert.match(r.connection.sends[0], /^HTTP\/1.1 400 Bad Request/);
      assert.equal(JSON.parse(r.connection.sends[0].split('\r\n\r\n')[1]).code, 'NATIVE_OBSERVATION_REQUEST_INVALID');
      assert.equal(h.calls.length, 0); assert.equal(h.executor.seq, 0); assert.equal(h.status().state, 'idle');
    }
  } finally { await h.close(); }
});

for (const kind of ['close', 'error']) {
  test('queued declared read abandoned by ' + kind + ' starts no native RPC', async () => {
    const h = await harness({ beforeMessage: kind });
    try {
      const r = await h.request(); await r.done();
      assert.equal(h.calls.length, 0); assert.equal(h.status().state, 'idle');
      assert.equal(h.executor.seq, 0); assert.equal(h.executor.frames.length, 0);
      assert.deepEqual(r.connection.sends, []); assert.deepEqual(h.logs, []);
    } finally { await h.close(); }
  });

  for (const profile of observationTraces) for (let pauseAt = 1; pauseAt <= profile.routes.length; pauseAt++) {
    test('declared ' + profile.projection + ' read ' + kind + ' during actual RPC ' + pauseAt + ' drains before stopping the next phase', async () => {
      const h = await harness({ pauseAt });
      try {
        const r = await h.request('/v2/observe', { projection: profile.projection }); await h.reached.promise; await r.abandon(kind);
        assert.equal(h.active(), 1); assert.equal(h.status().state, 'running');
        assert.equal(h.calls.length, pauseAt); assert.equal(h.destroyed(), pauseAt - 1);
        assert.deepEqual(h.calls.map(call => call.route), profile.routes.slice(0, pauseAt));
        assert.equal(h.executor.seq, 0); assert.equal(h.executor.frames.length, 0);
        const busy = await h.request(); await busy.done();
        assert.equal(JSON.parse(busy.connection.sends[0].split('\r\n\r\n')[1]).code, 'NATIVE_OBSERVATION_BUSY');
        assert.equal(h.calls.length, pauseAt);
        h.pause.resolve(); await r.done();
        assert.equal(h.active(), 0); assert.equal(h.status().state, 'idle');
        assert.equal(h.executor.seq, 0); assert.equal(h.executor.frames.length, 0); assert.equal(h.handles.size, 0);
        assert.equal(h.calls.filter(call => call.route !== 'call/BackendObjectsCleaner').length, pauseAt);
        assert.deepEqual(r.connection.sends, []);
        assert.equal(h.calls.at(-1).route, 'call/BackendObjectsCleaner');
        if (pauseAt === 1) assert.deepEqual(h.calls.at(-1).args, []); // Retain the driver, no findWindow starts.
        assert.equal(h.destroyed(), h.calls.length);
        // The next independent observation reuses the one returned driver and
        // the shared handle ledger; the prior connection's check cannot leak.
        h.fixture.pauseAt = undefined;
        const next = await h.request('/v2/observe', { projection: profile.projection }); await next.done();
        assert.match(next.connection.sends[0], /^HTTP\/1.1 200 OK/);
        assert.equal(h.calls.filter(call => call.route === 'call/Driver.create').length, 1);
        assert.equal(h.executor.seq, 1); assert.equal(h.handles.size, 0);
      } finally { await h.close(); }
    });
  }
}

test('the production C++ accept/Serve loop serializes an empty cleaner after a lost in-flight read', () => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'vilox-read-drain-'));
  try {
    const binary = path.join(directory, 'drain');
    const include = createUiTestSDKTestInclude(directory);
    execFileSync('clang++', ['-std=c++17', '-Wall', '-Wextra', '-Werror', '-pthread', '-I', include,
      '-DVILOX_NATIVE_SOURCE_SHA256="' + 'a'.repeat(64) + '"', path.join(here, 'read-cancellation-drain.cpp'), '-o', binary], { timeout: 30000 });
    execFileSync(binary, [], { timeout: 10000 });
  } finally { fs.rmSync(directory, { recursive: true, force: true }); }
});

test('cancellation during real cleanup retains busy until drain and never publishes a completed frame', async () => {
  const h = await harness({ pauseAt: 'call/BackendObjectsCleaner' });
  try {
    const r = await h.request(); await h.reached.promise; await r.abandon('close');
    assert.equal(h.active(), 1); assert.equal(h.status().state, 'running');
    assert.equal(h.executor.seq, 0); assert.equal(h.executor.frames.length, 0); assert.equal(h.handles.size, 2);
    h.pause.resolve(); await r.done();
    assert.equal(h.status().state, 'idle'); assert.equal(h.executor.seq, 0); assert.equal(h.executor.frames.length, 0);
    assert.equal(h.handles.size, 0); assert.deepEqual(r.connection.sends, []); assert.deepEqual(h.logs, []);
  } finally { await h.close(); }
});

test('a failed cleanup cannot release the native lane or hide its diagnostic behind read cancellation', async () => {
  const h = await harness({ pauseAt: 2, cleanupFailure: true });
  try {
    const r = await h.request(); await h.reached.promise; await r.abandon('error'); h.pause.resolve(); await r.done();
    assert.equal(h.status().state, 'restart_required'); assert.equal(h.executor.seq, 0); assert.equal(h.executor.frames.length, 0);
    assert.equal(h.handles.size, 1); assert.equal(h.calls.at(-1).route, 'call/BackendObjectsCleaner');
    assert.deepEqual(r.connection.sends, []);
    assert.ok(h.logs.some(line => line.includes('stage=cleanup sdkCode=2300001')));
    const busy = await h.request(); await busy.done();
    assert.match(busy.connection.sends[0], /NATIVE_OBSERVATION_SESSION_STOPPING/);
  } finally { await h.close(); }
});

test('an empty handle ledger after a lost read still waits for the real serialized drain barrier', async () => {
  const h = await harness({ lostFirstRead: true });
  try {
    const r = await h.request(); await h.reached.promise;
    await until(() => h.calls.length === 2); await r.abandon('close');
    assert.equal(h.fixture.backendPending, true); assert.equal(h.status().state, 'running');
    assert.equal(h.executor.seq, 0); assert.equal(h.executor.frames.length, 0);
    assert.deepEqual(h.calls.map(call => call.route), ['call/Driver.create', 'call/BackendObjectsCleaner']);
    assert.deepEqual(h.calls[1].args, []);
    h.pause.resolve(); await r.done();
    assert.equal(h.fixture.backendPending, false); assert.equal(h.status().state, 'idle');
    assert.equal(h.executor.seq, 0); assert.equal(h.executor.frames.length, 0);
    assert.deepEqual(r.connection.sends, []);
    assert.ok(h.logs.some(line => line.includes('VILOX_NATIVE_CAPTURE_FAILED stage=window sdkCode=2300002')));
  } finally { await h.close(); }
});

test('generic HTTP FIN half-close does not opt into read abandonment', async () => {
  for (const headers of ['']) {
    const h = await harness({ pauseAt: 2 });
    try {
      const r = await h.request('/v2/observe', { lifetime: false, headers });
      await h.reached.promise; await r.abandon('close'); h.pause.resolve(); await r.done();
      assert.match(r.connection.sends[0], /^HTTP\/1.1 200 OK/);
      assert.equal(h.executor.seq, 1); assert.equal(h.executor.frames.length, 1); assert.equal(h.handles.size, 0);
    } finally { await h.close(); }
  }
});

test('duplicate lifetime declarations cannot choose an ambiguous read contract', async () => {
  const h = await harness();
  try {
    const r = await h.request('/v2/observe', { headers: 'X-Vilox-Read-Lifetime: unrelated\r\n' });
    await until(() => r.client.readableEnded); r.client.destroy();
    assert.equal(h.calls.length, 0); assert.equal(h.executor.seq, 0);
    assert.deepEqual(r.connection.sends, []);
  } finally { await h.close(); }
});

for (const kind of ['close', 'error']) {
  test('queued candidate abandoned by ' + kind + ' starts no native read', async () => {
    const h = await harness({ beforeMessage: kind });
    try {
      const r = await h.request('/v2/candidate'); await r.done();
      assert.equal(h.calls.length, 0); assert.equal(h.status().state, 'idle'); assert.equal(h.executor.seq, 0);
      assert.equal(h.executor.frames.length, 0); assert.deepEqual(r.connection.sends, []);
    } finally { await h.close(); }
  });
  for (let pauseAt = 1; pauseAt <= candidateTrace.length; pauseAt++) {
    test('candidate ' + kind + ' during RPC ' + pauseAt + ' drains and never publishes an input frame', async () => {
      const h = await harness({ pauseAt });
      try {
        const r = await h.request('/v2/candidate'); await h.reached.promise; await r.abandon(kind);
        assert.equal(h.active(), 1); assert.equal(h.status().state, 'running'); assert.equal(h.calls.length, pauseAt);
        assert.deepEqual(h.calls.map(call => call.route), candidateTrace.slice(0, pauseAt));
        const busy = await h.request(); await busy.done();
        assert.equal(JSON.parse(busy.connection.sends[0].split('\r\n\r\n')[1]).code, 'NATIVE_OBSERVATION_BUSY');
        assert.equal(h.calls.length, pauseAt, 'observe must share the candidate native lane');
        h.pause.resolve(); await r.done();
        assert.equal(h.active(), 0); assert.equal(h.status().state, 'idle');
        assert.equal(h.executor.seq, 0); assert.equal(h.executor.frames.length, 0); assert.equal(h.handles.size, 0);
        assert.equal(h.calls.filter(call => call.route !== 'call/BackendObjectsCleaner').length, pauseAt);
        assert.equal(h.calls.at(-1).route, 'call/BackendObjectsCleaner'); assert.equal(h.destroyed(), h.calls.length);
        assert.equal(h.calls.some(call => call.route === 'screenshot'), false); assert.deepEqual(r.connection.sends, []);
        h.fixture.pauseAt = undefined;
        const next = await h.request('/v2/candidate'); await next.done();
        assert.match(next.connection.sends[0], /^HTTP\/1.1 200 OK/);
        const candidate = JSON.parse(next.connection.sends[0].split('\r\n\r\n')[1]);
        assert.equal(candidate.captureSeq, '1'); assert.equal(Object.hasOwn(candidate, 'keyboardVisible'), false);
        assert.equal(h.executor.frames.length, 0); assert.equal(h.executor.seq, 1);
        assert.equal(h.calls.filter(call => call.route === 'call/Driver.create').length, 1); assert.equal(h.handles.size, 0);
      } finally { await h.close(); }
    });
  }
}

for (const cleanupFailure of [false, true]) {
  test('candidate cancellation during cleanup ' + (cleanupFailure ? 'failure keeps the lane closed' : 'waits for actual drain'), async () => {
    const h = await harness({ pauseAt: 'call/BackendObjectsCleaner', cleanupFailure });
    try {
      const r = await h.request('/v2/candidate'); await h.reached.promise; await r.abandon('close');
      assert.equal(h.active(), 1); assert.equal(h.status().state, 'running'); assert.equal(h.handles.size, 2);
      h.pause.resolve(); await r.done();
      assert.equal(h.status().state, cleanupFailure ? 'restart_required' : 'idle'); assert.equal(h.executor.seq, 0); assert.equal(h.executor.frames.length, 0);
      assert.deepEqual(r.connection.sends, []); assert.equal(h.handles.size, cleanupFailure ? 2 : 0);
      assert.equal(h.calls.some(call => call.route === 'screenshot'), false);
      if (cleanupFailure) assert.ok(h.logs.some(line => line.includes('method=candidate')));
    } finally { await h.close(); }
  });
}

test('candidate rejects duplicate read lifetimes before any native access', async () => {
  const h = await harness();
  try {
    const r = await h.request('/v2/candidate', { headers: 'X-Vilox-Read-Lifetime: unrelated\r\n' });
    await until(() => r.client.readableEnded); r.client.destroy();
    assert.equal(h.calls.length, 0); assert.equal(h.executor.seq, 0); assert.deepEqual(r.connection.sends, []);
  } finally { await h.close(); }
});

for (const kind of ['close', 'error']) {
  test('native input remains awaited and settled normally after client ' + kind + ', even with the read-only header', async () => {
    const h = await harness();
    try {
      const observed = await h.request(); await observed.done();
      const capture = JSON.parse(observed.connection.sends[0].split('\r\n\r\n')[1]);
      h.fixture.pauseAt = 'call/Driver.click';
      const command = { protocolVersion: '2.0.0', requestId: 'input-1', sequence: '1', sessionId: h.status().sessionId,
        operation: 'tap', params: { app, x: 5, y: 5 },
        observation: { captureSeq: capture.captureSeq, sessionId: capture.sessionId, appContext: capture.appContext, viewport: capture.viewport } };
      const r = await h.request('/v2/execute', { body: command });
      await h.reached.promise; await r.abandon(kind);
      assert.equal(h.status().state, 'running'); assert.equal(h.active(), 1);
      h.pause.resolve(); await r.done();
      assert.equal(h.status().state, 'idle'); assert.equal(h.handles.size, 0);
      assert.equal(h.calls.filter(call => call.route === 'call/Driver.click').length, 1);
      const duplicate = await h.request('/v2/execute', { body: command }); await duplicate.done();
      assert.equal(h.calls.filter(call => call.route === 'call/Driver.click').length, 1);
    } finally { await h.close(); }
  });
}

test('wrong-session execution is a correlated refusal over real TCP and never an input replay',async()=>{
 const h=await harness();
 try{
  const current=h.status().sessionId;
  const command={protocolVersion:'2.0.0',requestId:'wrong-session-request',sessionId:'retired-session',sequence:'1',operation:'terminate',params:{app}};
  const r=await h.request('/v2/execute',{body:command});await r.done();
  assert.match(r.connection.sends[0],/^HTTP\/1.1 200 OK/);
  const result=JSON.parse(r.connection.sends[0].split('\r\n\r\n')[1]);
  assert.equal(result.status,'rejected');assert.equal(result.code,'NATIVE_SESSION_CHANGED');assert.equal(result.requestId,command.requestId);assert.equal(result.sessionId,command.sessionId);
  assert.equal(h.status().sessionId,current);assert.equal(h.status().state,'idle');assert.equal(h.calls.length,0);
 }finally{await h.close();}
});
