import assert from 'node:assert/strict';
import { createHash, randomUUID } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { test } from 'node:test';

// Execute the current ArkTS journal/fence source, using a local file adapter.
// This exercises protocol/ordering failures, not Harmony kernel acceptance.
const here = path.dirname(fileURLToPath(import.meta.url));
const require = createRequire(path.resolve(here, '../../../worker/package.json'));
const { build } = require('esbuild');
const native = path.resolve(here, '../entry/src/main/ets/native');
const bundle = await build({
  stdin: { contents: "export { Journal } from './Journal'; export { FenceFile } from './FenceFile';", resolveDir: native, loader: 'ts' },
  bundle: true, platform: 'node', format: 'esm', write: false,
  loader: { '.ets': 'ts' }, resolveExtensions: ['.ets', '.ts', '.js'],
  plugins: [{ name: 'local-sdk-adapter', setup(builder) {
    builder.onResolve({ filter: /^@ohos\./ }, args => ({ path: args.path, namespace: 'sdk' }));
    builder.onLoad({ filter: /.*/, namespace: 'sdk' }, args => ({ contents:
      args.path === '@ohos.file.fs' ? 'export default globalThis.__viloxLocalFS;' :
      args.path === '@ohos.util' ? 'export default globalThis.__viloxLocalUtil;' :
      args.path === '@ohos.security.cryptoFramework' ? 'export default globalThis.__viloxLocalCrypto;' :
      'export {};', loader: 'js' }));
  } }],
});

function harness() {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'vilox-local-stop-'));
  const locks = new Map();
  const files = new Map();
  const events = [];
  let failSyncPath = '';
  let failClosePath = '';
  function wrap(error) { if (error.code === 'ENOENT') error.code = 13900002; throw error; }
  function openSync(name, flags) {
    let actual = flags & 2 ? fs.constants.O_RDWR : fs.constants.O_RDONLY;
    if (flags & 0o100) actual |= fs.constants.O_CREAT;
    if (flags & 0o1000) actual |= fs.constants.O_TRUNC;
    if (flags & 0o2000) actual |= fs.constants.O_APPEND;
    if (flags & 0o200000) actual |= fs.constants.O_DIRECTORY;
    const fd = fs.openSync(name, actual, 0o600);
    const file = { fd, path: name,
      tryLock() { if (locks.has(name)) { const error = new Error('busy'); error.code = 13900034; throw error; } locks.set(name, fd); events.push('lock:' + path.basename(name)); },
      async lock() { while (locks.has(name)) await new Promise(resolve => setTimeout(resolve, 1)); this.tryLock(); },
      unlock() { assert.equal(locks.get(name), fd); locks.delete(name); events.push('unlock:' + path.basename(name)); },
    };
    files.set(fd, file);
    return file;
  }
  globalThis.__viloxLocalFS = {
    OpenMode: { READ_ONLY: 0, READ_WRITE: 2, CREATE: 0o100, TRUNC: 0o1000, APPEND: 0o2000, DIR: 0o200000 },
    openSync,
    closeSync(file) { if (locks.get(file.path) === file.fd) locks.delete(file.path); files.delete(file.fd); fs.closeSync(file.fd); if (file.path === failClosePath) { failClosePath = ''; throw new Error('close unconfirmed'); } },
    statSync(name) { try { return fs.statSync(name); } catch (error) { wrap(error); } },
    readTextSync(name) { try { return fs.readFileSync(name, 'utf8'); } catch (error) { wrap(error); } },
    writeSync(fd, value) { events.push('write:' + path.basename(files.get(fd).path)); return fs.writeSync(fd, typeof value === 'string' ? value : Buffer.from(value)); },
    fsyncSync(fd) { const name = files.get(fd).path; events.push('sync:' + path.basename(name)); if (name === failSyncPath) throw new Error('disk unavailable'); fs.fsyncSync(fd); },
    renameSync(from, to) { events.push('rename:' + path.basename(to)); fs.renameSync(from, to); },
    unlinkSync(name) { try { fs.unlinkSync(name); } catch (error) { wrap(error); } },
  };
  globalThis.__viloxLocalUtil = { TextEncoder: class { encodeInto(value) { return new TextEncoder().encode(value); } }, generateRandomUUID: () => randomUUID() };
  globalThis.__viloxLocalCrypto = { createMd() { const hash = createHash('sha256'); return { updateSync(value) { hash.update(value.data); }, digestSync() { return { data: new Uint8Array(hash.digest()) }; } }; } };
  return { directory, events, locks, failSync(name) { failSyncPath = name; }, failClose(name) { failClosePath = name; },
    async load() { const source = path.join(directory, 'current-source.mjs'); fs.writeFileSync(source, bundle.outputFiles[0].text); return import(pathToFileURL(source)); },
    cleanup() { for (const file of [...files.values()]) globalThis.__viloxLocalFS.closeSync(file); fs.rmSync(directory, { recursive: true, force: true }); },
  };
}
function command(journal, id = 'input_fixture') {
  return { inputId: id, payloadHash: 'a'.repeat(64), controllerBinding: 'controller_fixture', epoch: journal.epoch,
    providerInstance: journal.providerInstance, journalInstanceId: journal.journalInstance, operation: 'tap', params: {} };
}

test('unprepared UI cannot claim a successful local stop', async () => {
  const h = harness(); try {
    const { FenceFile } = await h.load();
    await assert.rejects(new FenceFile(h.directory).localStop());
    assert.equal(fs.existsSync(path.join(h.directory, 'vilox-native-epoch')), false);
  } finally { h.cleanup(); }
});

test('local fence advances while native completion is pending, with no fake settlement or repeat', async () => {
  const h = harness(); try {
    const { Journal, FenceFile } = await h.load();
    const journal = new Journal(h.directory, 'controller_fixture');
    const input = command(journal);
    const wire = JSON.stringify(input);
    const admitted = journal.admit(input, wire);
    let complete; let injections = 0;
    const pending = journal.dispatch(admitted, input.epoch, true, () => { injections++; return new Promise(resolve => { complete = resolve; }); });
    assert.equal(await new FenceFile(h.directory).localStop(), '2');
    const proof = journal.proof();
    assert.equal(proof.fenceEpoch, '2');
    assert.equal(proof.entries[0].outcome, 'in_flight');
    assert.equal(proof.entries[0].activeContact, true);
    assert.throws(() => journal.dispatch(admitted, input.epoch, false, async () => { injections++; }), /fence advanced/);
    assert.equal(journal.admit(input, wire).inputId, input.inputId);
    assert.equal(injections, 1);
    complete(); await pending;
    assert.equal(journal.finish(admitted, 'native_settled_ok', 'actual_native_completion').epoch, '1');
    const final = journal.proof();
    assert.equal(final.entries[0].outcome, 'native_settled_ok');
    assert.equal(final.entries[0].activeContact, false);
    assert.equal(final.fenceEpoch, '2');
    assert.equal(journal.proof().fenceSeq, final.fenceSeq);
  } finally { h.cleanup(); }
});

test('stop between admission and dispatch prevents the first native effect', async () => {
  const h = harness(); try {
    const { Journal, FenceFile } = await h.load();
    const journal = new Journal(h.directory, 'controller_fixture');
    const input = command(journal); const receipt = journal.admit(input, JSON.stringify(input));
    await new FenceFile(h.directory).localStop();
    let calls = 0;
    assert.throws(() => journal.dispatch(receipt, input.epoch, false, async () => { calls++; }), /fence advanced/);
    assert.equal(calls, 0);
    assert.equal(journal.proof().entries[0].outcome, 'in_flight');
    assert.equal(journal.admit({ ...input, inputId: 'input_after_stop' }, 'new').outcome, 'rejected_before_effect');
  } finally { h.cleanup(); }
});

test('shared lock excludes dispatch, and async local stop waits without holding the event loop', async () => {
  const h = harness(); try {
    const { Journal, FenceFile } = await h.load();
    const journal = new Journal(h.directory, 'controller_fixture');
    const input = command(journal); const receipt = journal.admit(input, JSON.stringify(input));
    const lock = globalThis.__viloxLocalFS.openSync(path.join(h.directory, 'vilox-native-epoch.lock'), 0o102);
    lock.tryLock(true);
    let effects = 0;
    assert.throws(() => journal.dispatch(receipt, input.epoch, false, async () => { effects++; }), /busy/);
    const pending = new FenceFile(h.directory).localStop();
    await new Promise(resolve => setTimeout(resolve, 5));
    assert.equal(fs.readFileSync(path.join(h.directory, 'vilox-native-epoch'), 'utf8'), '1');
    lock.unlock(); globalThis.__viloxLocalFS.closeSync(lock);
    assert.equal(await pending, '2'); assert.equal(effects, 0);
  } finally { h.cleanup(); }
});

test('fence commits file sync, rename and directory sync in that order; sync failure never reports success', async () => {
  const h = harness(); try {
    const { Journal, FenceFile } = await h.load();
    new Journal(h.directory, 'controller_fixture');
    h.events.length = 0;
    assert.equal(await new FenceFile(h.directory).localStop(), '2');
    const fileSync = h.events.findIndex(value => value.startsWith('sync:.vilox-native-epoch-'));
    const rename = h.events.indexOf('rename:vilox-native-epoch');
    const directorySync = h.events.indexOf('sync:' + path.basename(h.directory));
    assert.ok(fileSync >= 0 && fileSync < rename && rename < directorySync);
    h.failSync(h.directory);
    await assert.rejects(new FenceFile(h.directory).localStop(), /disk unavailable/);
    assert.equal(fs.readFileSync(path.join(h.directory, 'vilox-native-epoch'), 'utf8'), '3');
  } finally { h.cleanup(); }
});

test('malformed or rolled back fence blocks admission and cannot produce a trustworthy proof', async () => {
  const h = harness(); try {
    const { Journal, FenceFile } = await h.load();
    const journal = new Journal(h.directory, 'controller_fixture');
    await new FenceFile(h.directory).localStop(); journal.proof();
    fs.writeFileSync(path.join(h.directory, 'vilox-native-epoch'), '1');
    assert.throws(() => journal.proof(), /rollback/);
    assert.throws(() => journal.admit(command(journal), 'new'));
    fs.writeFileSync(path.join(h.directory, 'vilox-native-epoch'), 'invalid');
    await assert.rejects(new FenceFile(h.directory).localStop(), /integrity/);
  } finally { h.cleanup(); }
});

test('journal close failure after fsync cannot yield a complete proof or admit another effect', async () => {
  const h = harness(); try {
    const { Journal } = await h.load();
    const journal = new Journal(h.directory, 'controller_fixture');
    const input = command(journal);
    h.failClose(path.join(h.directory, 'vilox-native-journal.jsonl'));
    assert.throws(() => journal.admit(input, JSON.stringify(input)), /close unconfirmed/);
    assert.equal(journal.proof().complete, false);
    assert.throws(() => journal.admit({ ...input, inputId: 'input_after_unknown' }, 'new'), /not trustworthy/);
  } finally { h.cleanup(); }
});
