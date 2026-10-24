import assert from 'node:assert/strict';
import { createHash, randomUUID } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { test } from 'node:test';
import { execFileSync } from 'node:child_process';

// Execute the current ArkTS journal/fence source, using a local file adapter.
// This exercises protocol/ordering failures, not Harmony kernel acceptance.
const here = path.dirname(fileURLToPath(import.meta.url));
const require = createRequire(path.resolve(here, '../../../worker/package.json'));
const { build } = require('esbuild');
const native = path.resolve(here, '../entry/src/main/ets/native');
const bundle = await build({
  stdin: { contents: "export { Journal, JournalReadFailure, JournalReadStage } from './Journal'; export { FenceFile } from './FenceFile'; export { NativeUiTest } from './NativeUiTest'; export { NativeExecutor } from './NativeExecutor'; export { nativeEditable } from './NativeSemantics'; export { visualGuardBounds } from './VisualGuard'; export { abilityLaunchCommand, abilityLaunchCompletion } from './AbilityLaunch'; export { awaitAbilityForeground } from './AbilityForeground';", resolveDir: native, loader: 'ts' },
  bundle: true, platform: 'node', format: 'esm', write: false,
  loader: { '.ets': 'ts' }, resolveExtensions: ['.ets', '.ts', '.js'],
  plugins: [{ name: 'local-sdk-adapter', setup(builder) {
    builder.onResolve({ filter: /^\.\/NativeUiTest$/ }, args => ({ path: args.path, namespace: 'bridge' }));
    builder.onLoad({ filter: /.*/, namespace: 'bridge' }, () => ({ contents: 'export class NativeUiTest { constructor() { return { ...globalThis.__viloxLocalDriver, accessibilityScope() { return "app"; }, async cleanup() {} }; } } export class NativeComponent {} export class NativeReadAbandoned extends Error {}', loader: 'js' }));
    builder.onResolve({ filter: /^(@ohos\.|@kit\.)/ }, args => ({ path: args.path, namespace: 'sdk' }));
    builder.onLoad({ filter: /.*/, namespace: 'sdk' }, args => ({ contents:
      args.path === '@ohos.net.http' ? 'export default {};' :
      args.path === '@ohos.file.fs' ? 'export default globalThis.__viloxLocalFS;' :
      args.path === '@ohos.util' ? 'export default globalThis.__viloxLocalUtil;' :
      args.path === '@ohos.multimedia.image' ? 'export default { PixelMapFormat: { RGBA_8888: 3 }, createImageSource(...args) { return globalThis.__viloxLocalImage.createImageSource(...args); } };' :
      args.path === '@ohos.systemDateTime' ? 'export default { TimeType: { STARTUP: 0 }, getUptime(...args) { return globalThis.__viloxLocalUptime(...args); } };' :
      args.path === '@ohos.security.cryptoFramework' ? 'export default globalThis.__viloxLocalCrypto;' :
      args.path === '@ohos.multimodalInput.keyCode' ? 'export default {};' :
      args.path === '@kit.TestKit' ? 'export const abilityDelegatorRegistry = { getAbilityDelegator() { return globalThis.__viloxLocalDelegator(); } };' :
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
  globalThis.__viloxLocalUptime = () => performance.now();
  globalThis.__viloxLocalCrypto = { createMd() { const hash = createHash('sha256'); return { updateSync(value) { hash.update(value.data); }, digestSync() { return { data: new Uint8Array(hash.digest()) }; } }; } };
  return { directory, events, locks, failSync(name) { failSyncPath = name; }, failClose(name) { failClosePath = name; },
    async load() { const source = path.join(directory, 'current-source.mjs'); fs.writeFileSync(source, bundle.outputFiles[0].text); return import(pathToFileURL(source)); },
    retireJournalOwner() { for (const file of [...files.values()]) if (file.path.endsWith('/vilox-native-journal.lock')) globalThis.__viloxLocalFS.closeSync(file); },
    cleanup() { for (const file of [...files.values()]) globalThis.__viloxLocalFS.closeSync(file); fs.rmSync(directory, { recursive: true, force: true }); },
  };
}
function command(journal, id = 'input_fixture') {
  return { inputId: id, payloadHash: 'a'.repeat(64), controllerBinding: 'controller_fixture', epoch: journal.epoch,
    providerInstance: journal.providerInstance, journalInstanceId: journal.journalInstance, operation: 'tap', params: {} };
}

test('visual guard and native editable facts preserve exact known and unknown boundaries', async () => {
  const h = harness(); try {
    const { visualGuardBounds, nativeEditable } = await h.load();
    assert.deepEqual(visualGuardBounds('tap', false, { bounds: [1, 2, 4, 5] }, 2, 3, 6, 6), [1, 2, 4, 5]);
    assert.equal(visualGuardBounds('type', true, undefined, undefined, undefined, 6, 6), undefined);
    for (const bounds of [[-1, 2, 4, 5], [1, 2, 7, 5], [1, 2, 1, 5], [1, 2.5, 4, 5], [1, 2, 4]]) {
      assert.throws(() => visualGuardBounds('tap', false, { bounds }, 2, 3, 6, 6));
    }
    assert.throws(() => visualGuardBounds('tap', false, { bounds: [0, 0, 4096, 4096] }, 2, 3, 5000, 5000));
    assert.throws(() => visualGuardBounds('type', false, { bounds: [1, 2, 4, 5] }, 2, 3, 6, 6));
    assert.throws(() => visualGuardBounds('tap', true, { bounds: [1, 2, 4, 5] }, 2, 3, 6, 6));
    assert.throws(() => visualGuardBounds('tap', false, { bounds: [1, 2, 4, 5] }, 4, 3, 6, 6));
    assert.equal(nativeEditable('TextInput'), true);
    for (const type of ['Column', 'Row', 'Stack', 'Text', 'Button']) assert.equal(nativeEditable(type), false);
    for (const type of ['TextArea', 'Search', 'CustomTextInput', '']) assert.equal(nativeEditable(type), undefined);
  } finally { h.cleanup(); }
});

test('visual pixel changes or decode failure reject before dispatch and release image resources', async () => {
  for (const condition of ['same', 'changed', 'decode-failed', 'release-failed']) {
    const h = harness(); try {
      const source = await h.load();
      const journal = new source.Journal(h.directory, 'controller_fixture');
      const app = 'dev.vilox.demo';
      let clicks = 0, released = 0;
      const driver = {
        async findWindow() { return { async getBundleName() { return app; } }; },
        async getDisplaySize() { return { x: 100, y: 200 }; },
        async getDisplayRotation() { return 0; },
        async screenshot() { return new Uint8Array(24).fill(condition === 'changed' ? 2 : 1).buffer; },
        async click() { assert.equal(released, 4); clicks++; },
      };
      globalThis.__viloxLocalDriver = driver;
      globalThis.__viloxLocalFS.readSync = (fd, bytes) => fs.readSync(fd, new Uint8Array(bytes), 0, bytes.byteLength, 0);
      globalThis.__viloxLocalImage = {
        PixelMapFormat: { RGBA_8888: 3 },
        createImageSource(png) { return {
          async getImageInfo() { return { size: { width: 100, height: 200 } }; },
          async createPixelMap(options) {
            if (condition === 'decode-failed') throw new Error('fixture decode failed');
            assert.equal(options.desiredPixelFormat, 3);
            return {
              async getImageInfo() { return { size: options.desiredRegion.size, pixelFormat: 3 }; },
              async readPixels(area) { new Uint8Array(area.pixels).fill(new Uint8Array(png)[0]); },
              async release() { released++; if (condition === 'release-failed') throw new Error('fixture release failed'); },
            };
          },
          async release() { released++; },
        }; },
      };
      const executor = new source.NativeExecutor(journal, [app], new source.NativeUiTest('b'.repeat(32)));
      const png = new Uint8Array(24).fill(1).buffer;
      executor.frames.push({ sequence: '1', app, epoch: journal.epoch, rotation: 0, width: 100, height: 200, nodes: [], targets: [], png });
      const input = { ...command(journal), params: { app, x: 20, y: 30, visualGuard: { bounds: [10, 20, 30, 40] } },
        observation: { captureSeq: '1', appContext: app, providerInstance: journal.providerInstance, epoch: journal.epoch, viewport: { physicalSize: [100, 200] } } };
      const admitted = journal.admit(input, JSON.stringify(input));
      const result = await executor.execute(input, admitted);
      assert.equal(result.outcome, condition === 'same' ? 'native_settled_ok' : 'rejected_before_effect');
      assert.equal(clicks, condition === 'same' ? 1 : 0);
      assert.equal(released, condition === 'decode-failed' ? 1 : condition === 'release-failed' ? 2 : 4);
      assert.equal(journal.proof().entries[0].activeContact, false);
      assert.equal(fs.readdirSync(h.directory).some(name => name.endsWith('.png')), false);
    } finally { h.cleanup(); }
  }
});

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
    const { Journal, FenceFile, JournalReadFailure, JournalReadStage } = await h.load();
    const journal = new Journal(h.directory, 'controller_fixture');
    await new FenceFile(h.directory).localStop(); journal.proof();
    fs.writeFileSync(path.join(h.directory, 'vilox-native-epoch'), '1');
    assert.throws(() => journal.proof(), error => error instanceof JournalReadFailure && error.stage === JournalReadStage.EpochSync);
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


test('a retired provider leaves unknown receipts intact without occupying the new provider lane', async () => {
  const h = harness(); try {
    const { Journal, FenceFile } = await h.load();
    const old = new Journal(h.directory, 'controller_fixture');
    const original = command(old, 'old-unknown');
    const wire = JSON.stringify(original);
    const receipt = old.admit(original, wire);
    await old.dispatch(receipt, original.epoch, true, async () => {});
    const oldRow = structuredClone(old.proof().entries[0]);
    h.retireJournalOwner();
    const current = new Journal(h.directory, 'controller_fixture');
    assert.notEqual(current.providerInstance, old.providerInstance);
    const next = command(current, 'current-input');
    const admitted = current.admit(next, JSON.stringify(next));
    assert.equal(admitted.outcome, 'in_flight');
    const competing = command(current, 'competing-input');
    assert.equal(current.admit(competing, JSON.stringify(competing)).terminalBasis, 'native_lane_busy');
    await new FenceFile(h.directory).localStop();
    const afterFence = command(current, 'after-fence');
    assert.equal(current.admit(afterFence, JSON.stringify(afterFence)).terminalBasis, 'native_lane_busy');
    assert.deepEqual(current.admit(original, wire), oldRow);
    assert.throws(() => current.admit({ ...original, payloadHash: 'b'.repeat(64) }, 'different-wire'), /INPUT_ID_CONFLICT/);
    assert.throws(() => current.progress(receipt, false), /input transition conflict/);
    assert.throws(() => current.finish(receipt, 'native_settled_ok', 'not_real'), /input transition conflict/);
    assert.throws(() => current.finish({ ...receipt, providerInstance: current.providerInstance }, 'native_settled_ok', 'forged_owner'), /input transition conflict/);
    assert.deepEqual(current.proof().entries.find(row => row.inputId === original.inputId), oldRow);
    current.finish(admitted, 'native_settled_ok', 'actual_current_completion');
    const final = current.proof();
    assert.deepEqual(final.entries.find(row => row.inputId === original.inputId), oldRow);
    assert.equal(final.complete, true);
  } finally { h.cleanup(); }
});

// Run the current executor and durable journal against local SDK fixtures.
// No fixture result is Harmony kernel, simulator, or App acceptance.
async function executorHarness(options = {}) {
  const h = harness();
  const source = await h.load();
  const journal = new source.Journal(h.directory, 'controller_fixture');
  const app = 'dev.vilox.demo';
  const background = options.operation === 'background';
  const input = { ...command(journal), operation: background ? 'background' : 'launch',
    params: { app, abilityName: 'EntryAbility', ...(background ? { durationMs: 0, launchType: 'singleton' } : {}), ...options.params },
    observation: { captureSeq: '1', appContext: app, providerInstance: journal.providerInstance, epoch: journal.epoch, viewport: { physicalSize: [100, 200] } },
  };
  const admitted = journal.admit(input, JSON.stringify(input));
  let foreground = background ? app : 'com.ohos.sceneboard';
  let reads = 0;
  let ticks = 0;
  // Each clock read accounts for adapter work without spending five real
  // seconds on every timeout test. Direct helper tests below use exact ticks.
  globalThis.__viloxLocalUptime = () => { ticks += 100; return ticks; };
  const calls = [];
  const driver = {
    async findWindow(filter) {
      reads++;
      if (options.onRead) {
        const override = await options.onRead({ reads, journal, filter });
        if (override !== undefined) return override;
      }
      return { async getBundleName() { return foreground; }, async isFocused() { return true; } };
    },
    async getDisplaySize() { return { x: 100, y: 200 }; },
    async getDisplayRotation() { return 0; },
    async waitForIdle() {
      if (options.onIdle) return options.onIdle({ journal });
      return true;
    },
    async pressHome() { calls.push('home'); foreground = 'com.ohos.sceneboard'; },
  };
  const delegator = {
    async executeShellCommand(shell, timeout) {
      calls.push({ shell, timeout });
      if (options.onShell) return options.onShell({ shell, timeout, journal });
      if (!options.wrongForeground) foreground = app;
      return options.result ?? { exitCode: 0, stdResult: 'start ability successfully.\n' };
    },
  };
  globalThis.__viloxLocalDriver = driver;
  globalThis.__viloxLocalDelegator = () => {
    if (options.onDelegator) options.onDelegator(journal);
    return delegator;
  };
  const executor = new source.NativeExecutor(journal, [app], new source.NativeUiTest('b'.repeat(32)));
  if (background) executor.frames.push({ sequence: '1', app, epoch: input.epoch, rotation: 0, width: 100, height: 200, nodes: [], targets: [] });
  return { ...h, ...source, journal, input, admitted, calls, reads: () => reads,
    execute: () => executor.execute(input, admitted),
    row: () => journal.proof().entries.find(row => row.inputId === input.inputId),
  };
}

test('aa launch encodes every argument as a literal shell word, preserving exact string values', async () => {
  const h = harness(); try {
    const { abilityLaunchCommand } = await h.load();
    const parameters = {
      empty: '', spaces: '  two words  ', quote: `single' and "double"`, unicode: '鸿蒙🙂',
      newline: 'first\nsecond', backslash: '\\literal\\',
      shell: `$(touch ${h.directory}/injected); \`touch ${h.directory}/injected\` #`,
    };
    const stub = path.join(h.directory, 'aa');
    fs.writeFileSync(stub, '#!/bin/sh\nexec "$VILOX_TEST_NODE" -e \'process.stdout.write(JSON.stringify(process.argv.slice(1)))\' -- "$@"\n', { mode: 0o700 });
    const shell = abilityLaunchCommand('dev.vilox.demo', 'EntryAbility', parameters);
    assert.ok(shell.startsWith('aa start -b '));
    const actual = JSON.parse(execFileSync('/bin/sh', ['-c', shell], {
      env: { ...process.env, PATH: h.directory + path.delimiter + process.env.PATH, VILOX_TEST_NODE: process.execPath }, encoding: 'utf8',
    }));
    const expected = ['start', '-b', 'dev.vilox.demo', '-a', 'EntryAbility'];
    for (const key of Object.keys(parameters).sort()) expected.push(...(parameters[key] === '' ? ['--psn', key] : ['--ps', key, parameters[key]]));
    assert.deepEqual(actual, expected);
    assert.equal(fs.existsSync(path.join(h.directory, 'injected')), false);
  } finally { h.cleanup(); }
});

test('unrepresentable aa arguments fail before dispatch without quoting them into diagnostics', async () => {
  const h = harness(); try {
    const { abilityLaunchCommand } = await h.load();
    for (const parameters of [{ token: '\u0000secret' }, { '': 'v' }, { '-b': 'v' }, { token: '-b' }, { token: '--debug' },
      { perfCmd: 'secret' }, { debugApp: 'secret' }, { isDelegatorCall: 'secret' }]) {
      assert.throws(() => abilityLaunchCommand('dev.vilox.demo', 'EntryAbility', parameters), /^Error: ability_argument_unrepresentable$/);
    }
    assert.throws(() => abilityLaunchCommand('dev.vilox.demo; echo unsafe', 'EntryAbility'));
  } finally { h.cleanup(); }
  const x = await executorHarness({ operation: 'background', params: { arguments: { token: '-b' } } }); try {
    const result = await x.execute();
    assert.equal(result.outcome, 'rejected_before_effect');
    assert.deepEqual(x.calls, []);
    assert.ok(!result.terminalBasis.includes('token'));
  } finally { x.cleanup(); }
});

test('aa completion requires official whole-line success and a completed process wait status', async () => {
  const h = harness(); try {
    const { abilityLaunchCompletion: classify } = await h.load();
    assert.equal(classify({ exitCode: 0, stdResult: 'start ability successfully.\n' }), 'started');
    assert.equal(classify({ exitCode: 256, stdResult: 'error: failed to start ability.\n' }), 'failed');
    assert.equal(classify({ exitCode: 0, stdResult: 'error: failed to start ability.\nerror detail\n' }), 'failed');
    for (const result of [undefined, { exitCode: -1, stdResult: 'start ability successfully.\n' },
      { exitCode: 9, stdResult: '' }, { exitCode: 0, stdResult: '' },
      { exitCode: 0, stdResult: 'not start ability successfully.' },
      { exitCode: 0, stdResult: 'start ability successfully.\nerror: failed to start ability.\n' }]) {
      assert.equal(classify(result), 'unconfirmed');
    }
  } finally { h.cleanup(); }
});

test('launch dispatches exactly once and settles only after actual target foreground confirmation', async () => {
  const h = await executorHarness({ params: { arguments: { source: 'literal value' } } }); try {
    const result = await h.execute();
    assert.equal(result.outcome, 'native_settled_ok');
    assert.equal(result.terminalBasis, 'aa_start_completed_target_foreground');
    assert.equal(h.calls.length, 1);
    assert.equal(h.calls[0].timeout, 10);
    assert.match(h.calls[0].shell, / --ps 'source' 'literal value'$/);
    assert.equal(h.reads(), 1);
    assert.equal(h.row().activeContact, false);
    assert.ok(!result.terminalBasis.includes('literal value'));
  } finally { h.cleanup(); }
});

test('completed launch waits through a missing or replaced window without reissuing aa', async () => {
  const h = await executorHarness({ onRead({ reads, filter }) {
    assert.deepEqual(filter, { bundleName: 'dev.vilox.demo', focused: true });
    if (reads === 1) return null;
    if (reads === 2) return { async getBundleName() { throw new Error('window was replaced'); } };
  } }); try {
    const result = await h.execute();
    assert.equal(result.outcome, 'native_settled_ok');
    assert.equal(result.terminalBasis, 'aa_start_completed_target_foreground');
    assert.equal(h.reads(), 3);
    assert.equal(h.calls.length, 1);
    assert.equal(h.row().activeContact, false);
  } finally { h.cleanup(); }
});

async function foregroundHarness() {
  const h = harness();
  const source = await h.load();
  let now = 0, epoch = '1';
  const waits = [], filters = [], idleBudgets = [];
  const app = 'dev.vilox.demo';
  const window = { async getBundleName() { return app; }, async isFocused() { return true; } };
  const driver = {
    async findWindow(filter) { filters.push({ at: now, filter }); return window; },
    async waitForIdle(idle, budget) { idleBudgets.push({ idle, budget }); return true; },
  };
  const time = { now() { return now; }, async wait(ms) { waits.push(ms); now += ms; } };
  return { ...h, app, window, driver, time, waits, filters, idleBudgets,
    get now() { return now; }, advance(ms) { now += ms; }, setEpoch(value) { epoch = value; },
    run: () => source.awaitAbilityForeground(driver, app, '1', () => epoch, time),
  };
}

test('foreground timeout is one monotonic budget including all reads, idle waits and pauses', async () => {
  const h = await foregroundHarness(); try {
    const find = h.driver.findWindow;
    h.driver.findWindow = async filter => { const result = await find(filter); h.advance(400); return result; };
    h.driver.waitForIdle = async (idle, budget) => {
      h.idleBudgets.push({ idle, budget }); h.advance(700); return false;
    };
    assert.equal(await h.run(), 'aa_start_completed_target_not_foreground');
    assert.equal(h.now, 5000);
    assert.deepEqual(h.idleBudgets.map(x => x.budget), [4600, 3450, 2300, 1150]);
    assert.ok(h.filters.every(x => x.at < 5000));
    assert.ok(h.filters.every(x => x.filter.bundleName === h.app && x.filter.focused === true));
    assert.deepEqual(h.waits, [50, 50, 50, 50]);
  } finally { h.cleanup(); }
});

test('neither a wrong bundle nor a non-focused target can confirm foreground', async () => {
  for (const variant of ['bundle', 'focus', 'null']) {
    const h = await foregroundHarness(); try {
      const find = h.driver.findWindow;
      h.driver.findWindow = async filter => {
        const result = await find(filter); h.advance(600);
        return variant === 'null' ? null : result;
      };
      h.window.getBundleName = async () => variant === 'bundle' ? 'another.app' : h.app;
      h.window.isFocused = async () => variant !== 'focus';
      assert.equal(await h.run(), 'aa_start_completed_target_not_foreground');
      assert.equal(h.idleBudgets.length, 0);
      assert.ok(h.now >= 5000 && h.now < 5600);
    } finally { h.cleanup(); }
  }
});

test('foreground confirmation must remain focused on the same native window after idle', async () => {
  for (const variant of ['bundle', 'focus', 'lost']) {
    const h = await foregroundHarness(); try {
      let bundleReads = 0, focusReads = 0;
      h.window.getBundleName = async () => {
        bundleReads++;
        if (variant === 'lost' && bundleReads === 2) throw new Error('original window lost');
        return variant === 'bundle' && bundleReads === 2 ? 'another.app' : h.app;
      };
      h.window.isFocused = async () => !(variant === 'focus' && ++focusReads === 2);
      assert.equal(await h.run(), 'aa_start_completed_target_foreground');
      assert.equal(h.filters.length, 2);
      assert.equal(h.waits.length, 1);
    } finally { h.cleanup(); }
  }
});

test('an SDK read returning after the deadline cannot turn a timed out launch into success', async () => {
  const h = await foregroundHarness(); try {
    h.window.isFocused = async () => { h.advance(5100); return true; };
    assert.equal(await h.run(), 'aa_start_completed_target_not_foreground');
    assert.equal(h.filters.length, 1);
    assert.equal(h.idleBudgets.length, 0);
    assert.equal(h.waits.length, 0);
  } finally { h.cleanup(); }
});

test('epoch changes during each foreground await stop all subsequent reads', async () => {
  for (const stage of ['before', 'find', 'bundle', 'focus', 'idle', 'final-bundle', 'final-focus', 'pause']) {
    const h = await foregroundHarness(); try {
      const events = [];
      const step = name => { events.push(name); if (stage === name) h.setEpoch('2'); };
      let bundleReads = 0, focusReads = 0;
      h.driver.findWindow = async () => { step('find'); return stage === 'pause' ? null : h.window; };
      h.window.getBundleName = async () => { step(++bundleReads === 1 ? 'bundle' : 'final-bundle'); return h.app; };
      h.window.isFocused = async () => { step(++focusReads === 1 ? 'focus' : 'final-focus'); return true; };
      h.driver.waitForIdle = async () => { step('idle'); return true; };
      h.time.wait = async ms => { step('pause'); h.advance(ms); };
      if (stage === 'before') h.setEpoch('2');
      assert.equal(await h.run(), 'aa_start_completed_epoch_changed');
      if (stage === 'before') assert.deepEqual(events, []);
      else assert.equal(events.at(-1), stage);
    } finally { h.cleanup(); }
  }
});

test('persistent foreground read failure or a bad monotonic clock cannot fabricate confirmation', async () => {
  const h = await foregroundHarness(); try {
    h.driver.findWindow = async () => { h.advance(950); throw new Error('private window detail'); };
    assert.equal(await h.run(), 'aa_start_completed_foreground_read_failed');
    assert.equal(h.now, 5000);
    assert.equal(h.waits.length, 5);
  } finally { h.cleanup(); }
  const bad = await foregroundHarness(); try {
    let calls = 0;
    bad.time.now = () => ++calls < 3 ? 100 : 99;
    assert.equal(await bad.run(), 'aa_start_completed_foreground_read_failed');
    assert.equal(bad.filters.length, 1);
    assert.equal(bad.waits.length, 0);
  } finally { bad.cleanup(); }
});

test('completed launch with wrong foreground or failed pure read settles error, without another input', async () => {
  for (const options of [{ wrongForeground: true }, { onRead() { throw new Error('sensitive read detail'); } }, { onIdle() { return false; } }]) {
    const h = await executorHarness(options); try {
      const result = await h.execute();
      assert.equal(result.outcome, 'native_settled_error');
      assert.match(result.terminalBasis, /^aa_start_completed_/);
      assert.ok(!result.terminalBasis.includes('sensitive'));
      assert.equal(h.calls.length, 1);
      assert.equal(h.row().outcome, 'native_settled_error');
      assert.equal(h.row().activeContact, false);
    } finally { h.cleanup(); }
  }
});

test('explicit completed aa failure settles error before foreground reads', async () => {
  const h = await executorHarness({ result: { exitCode: 256, stdResult: 'error: failed to start ability.\n' } }); try {
    const result = await h.execute();
    assert.equal(result.outcome, 'native_settled_error');
    assert.equal(result.terminalBasis, 'aa_start_completed_error');
    assert.equal(h.reads(), 0);
    assert.equal(h.calls.length, 1);
  } finally { h.cleanup(); }
});

test('shell timeout, signal, throw or uninterpretable receipt leaves unknown input intact and is never replayed', async () => {
  for (const options of [{ result: { exitCode: -1, stdResult: '' } }, { result: { exitCode: 9, stdResult: '' } },
    { result: { exitCode: 0, stdResult: 'unrecognized output' } }, { onShell() { throw new Error('private native failure'); } }]) {
    const h = await executorHarness(options); try {
      await assert.rejects(h.execute(), /^Error: native dispatch completion unconfirmed$/);
      assert.equal(h.row().outcome, 'in_flight');
      const next = h.journal.admit({ ...h.input, inputId: 'competing' }, 'new');
      assert.equal(next.terminalBasis, 'native_lane_busy');
      assert.equal(h.calls.length, 1);
      assert.equal(h.reads(), 0);
    } finally { h.cleanup(); }
  }
});

test('fence before launch prevents all shell input', async () => {
  const h = await executorHarness({ onDelegator(journal) { journal.fence('2'); } }); try {
    const result = await h.execute();
    assert.equal(result.outcome, 'rejected_before_effect');
    assert.equal(h.calls.length, 0);
    assert.equal(h.journal.proof().fenceEpoch, '2');
  } finally { h.cleanup(); }
});

test('fence while one aa call is pending keeps unknown until its actual completion, then settles without more input', async () => {
  let complete;
  const h = await executorHarness({ onShell() { return new Promise(resolve => { complete = resolve; }); } }); try {
    const pending = h.execute();
    assert.equal(h.calls.length, 1);
    await new h.FenceFile(h.directory).localStop();
    assert.equal(h.row().outcome, 'in_flight');
    complete({ exitCode: 0, stdResult: 'start ability successfully.\n' });
    const result = await pending;
    assert.equal(result.outcome, 'native_settled_error');
    assert.equal(result.terminalBasis, 'aa_start_completed_epoch_changed');
    assert.equal(result.epoch, '1');
    assert.equal(h.calls.length, 1);
    assert.equal(h.reads(), 0);
    assert.equal(h.journal.proof().fenceEpoch, '2');
  } finally { h.cleanup(); }
});

test('background reactivation shares the same exact aa path and confirms actual foreground', async () => {
  const h = await executorHarness({ operation: 'background' }); try {
    const result = await h.execute();
    assert.equal(result.outcome, 'native_settled_ok');
    assert.equal(result.terminalBasis, 'aa_start_completed_target_foreground');
    assert.equal(h.calls.length, 2);
    assert.equal(h.calls[0], 'home');
    assert.equal(h.calls[1].shell, "aa start -b 'dev.vilox.demo' -a 'EntryAbility'");
  } finally { h.cleanup(); }
});

test('a completed Home call followed by failed read or fence does not reactivate or invent unknown native work', async () => {
  for (const options of [{ onIdle() { throw new Error('read failed'); } }, { onIdle({ journal }) { journal.fence('2'); return true; } },
    { onDelegator(journal) { journal.fence('2'); } }, { onDelegator() { throw new Error('delegator unavailable'); } }]) {
    const h = await executorHarness({ operation: 'background', ...options }); try {
      const result = await h.execute();
      assert.equal(result.outcome, 'native_settled_error');
      assert.deepEqual(h.calls, ['home']);
      assert.equal(h.row().outcome, 'native_settled_error');
      assert.equal(h.row().activeContact, false);
    } finally { h.cleanup(); }
  }
});

test('background reactivation tool uncertainty is preserved, while completed wrong foreground is an error', async () => {
  for (const options of [{ result: { exitCode: -1, stdResult: '' } }, { onShell() { throw new Error('tool failure'); } }]) {
    const h = await executorHarness({ operation: 'background', ...options }); try {
      await assert.rejects(h.execute(), /native dispatch completion unconfirmed/);
      assert.equal(h.row().outcome, 'in_flight');
      assert.equal(h.calls.length, 2);
      assert.equal(h.calls[0], 'home');
    } finally { h.cleanup(); }
  }
  const h = await executorHarness({ operation: 'background', wrongForeground: true }); try {
    const result = await h.execute();
    assert.equal(result.outcome, 'native_settled_error');
    assert.equal(result.terminalBasis, 'aa_start_completed_target_not_foreground');
    assert.equal(h.calls.length, 2);
  } finally { h.cleanup(); }
});
