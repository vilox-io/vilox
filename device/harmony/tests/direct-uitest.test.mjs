import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { after, test } from 'node:test';

// The actual adapter, real filesystem and controlled official SDK boundary.
// These tests establish cancellation/resource contracts, not phone acceptance.
const here = path.dirname(fileURLToPath(import.meta.url));
const require = createRequire(path.resolve(here, '../../../worker/package.json'));
const { build } = require('esbuild');
const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'vilox-direct-uitest-'));
after(() => fs.rmSync(directory, { recursive: true, force: true }));
const built = await build({
  stdin: { contents: "export {DirectUiTest} from './DirectUiTest'; export {NativeReadAbandoned} from './NativeUiTest';", resolveDir: path.resolve(here, '../entry/src/main/ets/native'), loader: 'ts' },
  bundle: true, platform: 'node', format: 'esm', write: false,
  loader: { '.ets': 'ts' }, resolveExtensions: ['.ets', '.ts', '.js'],
  plugins: [{ name: 'official-sdk-boundary', setup(builder) {
    builder.onResolve({ filter: /^(@ohos\.|@kit\.)/ }, args => ({ path: args.path, namespace: 'sdk' }));
    builder.onLoad({ filter: /.*/, namespace: 'sdk' }, args => ({ loader: 'js', contents:
      args.path === '@kit.TestKit' ? 'export const Driver={create:()=>fixture.driver()}, UiDriver={create:()=>fixture.ax()}, BY={id:id=>fixture.by(id)}, PointerMatrix={create:(...args)=>fixture.matrix(...args)};' :
      args.path === '@ohos.file.fs' ? 'export default fixture.fs;' :
      args.path === '@ohos.systemDateTime' ? 'export default {TimeType:{STARTUP:0},getUptime:()=>performance.now()};' :
      args.path === '@ohos.util' ? 'export default {TextDecoder:{create:()=>({decodeWithStream:bytes=>new TextDecoder("utf-8",{fatal:true}).decode(bytes)})}};' :
      'export default {};'
    }));
  } }],
});
const fixture = globalThis.fixture = { fs: {} };
const modulePath = path.join(directory, 'adapter.mjs');
fs.writeFileSync(modulePath, built.outputFiles[0].text);
const source = await import(pathToFileURL(modulePath));
const binding = 'prepare_' + 'a'.repeat(32);
function deferred() { let resolve; const promise = new Promise(yes => { resolve = yes; }); return { promise, resolve }; }
function harness({ partial = false, capture = async () => true, remove = () => {} } = {}) {
  const cache = fs.mkdtempSync(path.join(directory, 'capture-'));
  const calls = [], descriptors = new Set();
  const sdk = {
    async dumpLayout(name) { calls.push(['dump', name]); fs.appendFileSync(name, '{"complete":"原文"}'); return capture(); },
    async screenCap(name) { calls.push(['png', name]); fs.appendFileSync(name, Buffer.alloc(24, 7)); return capture(); },
    async getDisplaySize() { return { x: 100, y: 200 }; },
    async findWindow() { return null; },
    async injectMultiPointerAction(matrix, speed) { calls.push(['inject', matrix, speed]); return true; },
  };
  let drivers = 0, ax = 0;
  fixture.driver = () => { drivers++; return sdk; };
  fixture.ax = () => { ax++; return { async findComponents(selector) { calls.push(['lookup', selector]); return fixture.targets; } }; };
  fixture.by = id => ({ id });
  fixture.targets = [];
  fixture.matrix = (fingers, steps) => ({ fingers, steps, points: [], setPoint(...args) { this.points.push(args); } });
  Object.assign(fixture.fs, {
    OpenMode: { CREATE: 0o100, TRUNC: 0o1000, READ_WRITE: 2, READ_ONLY: 0 },
    openSync(name, mode) {
      const file = { fd: fs.openSync(name, mode === 0 ? 'r' : 'w+') };
      descriptors.add(file.fd); return file;
    },
    closeSync(file) { fs.closeSync(file.fd); descriptors.delete(file.fd); },
    statSync: fs.statSync,
    readSync(fd, bytes, options) { return fs.readSync(fd, new Uint8Array(bytes), 0, partial ? Math.min(3, options.length) : options.length, options.offset); },
    unlinkSync(name) { remove(name); fs.unlinkSync(name); },
  });
  return { cache, calls, descriptors, sdk, instances: () => ({ drivers, ax }), backend: () => new source.DirectUiTest(cache, binding) };
}

test('observation facades share one SDK session and read exact original files including partial reads', async () => {
  const h = harness({ partial: true }), backend = h.backend();
  assert.deepEqual(await backend.forObservation(() => {}).layout('screen'), {text:'{"complete":"原文"}',basis:'merged'});
  assert.deepEqual(new Uint8Array(await backend.forObservation(() => {}).screenshot()), new Uint8Array(24).fill(7));
  assert.deepEqual(h.instances(), { drivers: 1, ax: 1 });
  assert.notEqual(h.calls[0][1], h.calls[1][1]);
  assert.deepEqual(fs.readdirSync(h.cache), []); assert.equal(h.descriptors.size, 0);
  await backend.cleanup(true);
});

test('component callbacks wake the original direct session and rearm only consumed one-shot subscriptions', async () => {
  const h = harness(), callbacks = new Map(); let observers = 0, registrations = 0;
  h.sdk.createUIEventObserver = () => { observers++; return {once(name, kind, options, callback) {
    assert.equal(name, 'componentEventOccur');
    // The official frontend's "int" checker narrows via signed atoi before
    // its int64 expiry parser. A JS safe integer is not an SDK-safe integer.
    if (!Number.isInteger(options.timeout) || options.timeout < 500 || options.timeout > 2147483647) throw new Error('SDK timeout integer invalid');
    assert.equal(callbacks.has(kind), false); callbacks.set(kind, callback); registrations++;
  }}; };
  const owner = h.backend();
  const token = await owner.changeGeneration();
  assert.equal(token, '0'); assert.equal(callbacks.size, 5);
  for (let i = 0; i < 1000; i++) assert.equal(await owner.forObservation(() => {}).changeGeneration(), token);
  assert.equal(observers, 1); assert.equal(registrations, 5);
  let settled = false;
  const waiting = owner.waitForChange(token, 100).then(() => { settled = true; });
  await Promise.resolve(); assert.equal(settled, false);
  const callback = callbacks.get(4); callbacks.delete(4); callback({componentEventType: 4});
  await waiting; assert.equal(settled, true);
  assert.equal(await owner.changeGeneration(), '1'); assert.equal(registrations, 6); assert.equal(callbacks.size, 5);
  await owner.cleanup(true); assert.equal(observers, 1);
});

test('abandoned observation waits actual native completion and removes its file before releasing the caller', async () => {
  const pause = deferred(), entered = deferred(); let abandoned = false, completed = false;
  const h = harness({ capture: async () => { entered.resolve(); await pause.promise; return true; } });
  const owner = h.backend(), observation = owner.forObservation(() => { if (abandoned) throw new source.NativeReadAbandoned(); });
  const pending = observation.layout('screen').then(() => { completed = true; }, error => { completed = true; throw error; });
  await entered.promise; abandoned = true;
  await assert.rejects(owner.cleanup(true), /still active/);
  assert.equal(completed, false); assert.equal(fs.readdirSync(h.cache).length, 1);
  const rejected = assert.rejects(pending, source.NativeReadAbandoned);
  pause.resolve(); await rejected;
  assert.equal(h.calls.length, 1); assert.equal(h.descriptors.size, 0);
  assert.deepEqual(fs.readdirSync(h.cache), []); await owner.cleanup(true);
});

test('false SDK capture is rejected once and its owned file is closed and removed', async () => {
  const h = harness({ capture: async () => false }), backend = h.backend();
  await assert.rejects(backend.screenshot(), /capture failed/);
  assert.equal(h.calls.length, 1); assert.equal(h.descriptors.size, 0); assert.deepEqual(fs.readdirSync(h.cache), []);
});

test('a denied file removal stays in the cleanup ledger rather than pretending completion', async () => {
  let denied = true;
  const h = harness({ remove: () => { if (denied) throw new Error('denied'); } }), backend = h.backend();
  await assert.rejects(backend.layout('screen'), /denied/);
  await assert.rejects(backend.cleanup(true), /denied/);
  assert.equal(h.descriptors.size, 0); assert.equal(fs.readdirSync(h.cache).length, 1);
  denied = false; await backend.cleanup(true); assert.deepEqual(fs.readdirSync(h.cache), []);
});

test('numeric AX lookup searches all windows without concealing collisions with App/key/type filters', async () => {
  const h = harness(), backend = h.backend();
  const first = { async getId() { return 15; }, async getKey() { throw new Error('lookup must not conceal collisions by key'); }, async click() { h.calls.push(['clicked', first]); } };
  fixture.targets = [first, { async getId() { return 15; } }];
  const targets = await backend.findComponents('15', 'dev.vilox.demo', () => {});
  assert.equal(targets.length, 2); assert.deepEqual(h.calls[0], ['lookup', { id: 15 }]);
  assert.equal(await targets[0].getId(), 15); assert.equal(await targets[1].getId(), 15);
  // Caller only dispatches after its full uniqueness and layout bookend checks.
  assert.equal(h.calls.length, 1);
  fixture.targets = [first];
  const unique = await backend.findComponents('15', 'dev.vilox.demo', () => {});
  await unique[0].click(); assert.equal(h.calls.at(-1)[1], first);
  for (const id of ['2147483648', '9007199254740993', '01', '-1', '1.0']) {
    await assert.rejects(backend.findComponents(id, 'dev.vilox.demo', () => {}), /cannot represent/);
  }
  assert.equal(h.calls.filter(value => value[0] === 'lookup').length, 2);
});

test('multi-pointer setup uses synchronous public matrix calls and retains that matrix for one awaited injection', async () => {
  const h = harness(), backend = h.backend();
  const points = [[{ x: 10, y: 20 }, { x: 12, y: 20 }], [{ x: 30, y: 20 }, { x: 28, y: 20 }]];
  const matrix = await backend.createPointers(points); assert.equal(h.calls.length, 0);
  assert.equal(await matrix.inject(600), true);
  assert.equal(h.calls.length, 1); assert.equal(h.calls[0][1].points.length, 4); assert.equal(h.calls[0][2], 600);
});
