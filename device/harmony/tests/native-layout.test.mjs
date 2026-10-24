import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { randomUUID } from 'node:crypto';
import { after, test } from 'node:test';

const here = path.dirname(fileURLToPath(import.meta.url));
const require = createRequire(path.resolve(here, '../../../worker/package.json'));
const { build } = require('esbuild');
const bundle = await build({
  stdin: { contents: "export { NativeUiTest } from './NativeUiTest'; export { NativeExecutor } from './NativeExecutor'; export { NativeIdentity } from './NativeIdentity'; export { parseNativeLayout } from './NativeLayout'; export { CaptureStage, NativeObservationFailure, ObservationFailureCode, nativeSDKCode } from './NativeReadError';", resolveDir: path.resolve(here, '../entry/src/main/ets/native'), loader: 'ts' },
  bundle: true, platform: 'node', format: 'esm', write: false,
  loader: { '.ets': 'ts' }, resolveExtensions: ['.ets', '.ts', '.js'],
  plugins: [{ name: 'capture-sdk-boundary', setup(builder) {
    builder.onResolve({ filter: /^\.\/NativeUiTest$/ }, args => ({ path: args.path, namespace: 'bridge' }));
    builder.onLoad({ filter: /.*/, namespace: 'bridge' }, () => ({ contents: 'export class NativeUiTest { constructor() { return globalThis.layoutNative; } } export class NativeComponent {} export class NativeReadAbandoned extends Error {}', loader: 'js' }));
    builder.onResolve({ filter: /^(@ohos\.|@kit\.)/ }, args => ({ path: args.path, namespace: 'sdk' }));
    builder.onLoad({ filter: /.*/, namespace: 'sdk' }, args => ({ contents:
      args.path === '@ohos.net.http' ? 'export default { RequestMethod: {GET: "GET"}, HttpDataType: {STRING: 0}, createHttp() { return globalThis.layoutHTTP.createHttp(); } };' :
      args.path === '@ohos.file.fs' ? 'export default globalThis.layoutFS;' :
      args.path === '@ohos.util' ? 'export default globalThis.layoutUtil;' :
      args.path === '@kit.TestKit' ? 'export const abilityDelegatorRegistry = { getAbilityDelegator: () => globalThis.layoutDelegator };' :
      'export default {};', loader: 'js' }));
  } }],
});
globalThis.layoutFS = {
  OpenMode: { READ_ONLY: fs.constants.O_RDONLY }, statSync: fs.statSync, unlinkSync: fs.unlinkSync,
  accessSync: name => fs.existsSync(name), openSync: (name, flags) => ({ fd: fs.openSync(name, flags) }),
  closeSync: file => fs.closeSync(file.fd), readSync: (fd, bytes) => fs.readSync(fd, new Uint8Array(bytes)),
};
globalThis.layoutUtil = { generateRandomUUID: () => randomUUID(),
  Base64Helper: class { encodeToStringSync(bytes) { return Buffer.from(bytes).toString('base64'); } },
  TextDecoder: { create() { return { decodeWithStream: bytes => new TextDecoder('utf-8', { fatal: true }).decode(bytes) }; } },
};
const bundleDirectory = fs.mkdtempSync(path.join(os.tmpdir(), 'vilox-layout-test-module-'));
after(() => fs.rmSync(bundleDirectory, { recursive: true, force: true }));
const bundlePath = path.join(bundleDirectory, 'native-layout.mjs');
fs.writeFileSync(bundlePath, bundle.outputFiles[0].text);
const source = await import(pathToFileURL(bundlePath).href);
const app = 'dev.vilox.demo';
function node(nativeId, id, children = [], overrides = {}) {
  return { attributes: { accessibilityId: String(nativeId), hostWindowId: '7', hashcode: '41:' + nativeId,
    id, type: 'Button', text: 'Repeated', description: '', hint: '', bounds: '[10,20][90,60]',
    enabled: 'true', clickable: 'true', visible: 'true', focused: 'false', selected: 'false',
    scrollable: 'false', checkable: 'false', checked: 'false', ...overrides }, children };
}
function layout() {
  return { attributes: {}, children: [node(1, 'window', [
    node(2, 'left', [node(3, 'duplicate')], { type: 'Column' }),
    node(4, 'right', [node(5, 'duplicate')], { type: 'Column' }),
  ], { bundleName: app, type: 'WindowScene' })] };
}
function parse(value = layout()) { return source.parseNativeLayout(JSON.stringify(value), app, '9', 100, 200); }

test('bulk layout preserves actual ancestry and separate AX identities despite duplicate business ids/text', () => {
  const value = layout();
  value.children.push(node(6, 'foreign', [], { bundleName: 'another.app' }));
  const result = parse(value);
  assert.equal(result.tree.length, 1);
  assert.equal(result.nodes.length, 5);
  assert.equal(result.tree[0].children[0].children[0].id, 'duplicate');
  assert.equal(result.tree[0].children[1].children[0].id, 'duplicate');
  assert.equal(result.tree[0].children[0].children[0], result.nodes[2]);
  assert.deepEqual(result.identities.map(i => i.accessibilityId), ['1', '2', '3', '4', '5']);
});

test('layout keeps platform visibility, known empty text and safe clipped bounds', () => {
  const value = layout(), field = value.children[0].children[0];
  Object.assign(field.attributes, { type: 'TextInput', text: '', bounds: '[-30,-10][20,40]', visible: 'false' });
  const actual = parse(value).nodes[1];
  assert.equal(actual.text, ''); assert.equal(actual.visible, false);
  assert.equal(actual.inputProtection, 'unknown'); assert.equal(actual.editable, true);
  assert.deepEqual(actual.bounds, [0, 0, 20, 40]);
});

test('layout preserves original text and metadata without policy transformation', () => {
  const value = layout(), field = value.children[0].children[0];
  Object.assign(field.attributes, { type: 'TextInput', text: 'Token=原始值; password=unchanged',
    description: 'Cookie=session-value', hint: 'original-hint' });
  const actual = parse(value).nodes[1];
  assert.equal(actual.text, field.attributes.text);
  assert.equal(actual.label, field.attributes.description);
  assert.equal(actual.hint, field.attributes.hint);
});

test('actual zero-valued window root and int32 selector boundary retain their native identities and ancestry', () => {
  const value = layout();
  Object.assign(value.children[0].attributes, { accessibilityId: '0', hashcode: '7:0', type: 'root', clickable: 'false' });
  const result = parse(value);
  assert.equal(result.tree[0], result.nodes[0]);
  assert.equal(result.tree[0].class, 'root');
  assert.deepEqual(result.identities[0], { accessibilityId: '0', windowId: '7', hashcode: '7:0' });
  assert.equal(result.tree[0].children[0], result.nodes[1]);
  assert.deepEqual(result.identities.map(identity => identity.accessibilityId), ['0', '2', '3', '4', '5']);
  value.children[0].attributes.accessibilityId = '2147483647';
  assert.equal(parse(value).identities[0].accessibilityId, '2147483647');
});

test('capture retains wide Web AX IDs exactly alongside actionable native nodes', () => {
  const value = layout();
  value.children[0].children[1].children.push(node('9895604649985', 'web-root', [
    node('9007199254740993', 'web-field', [], { type: 'textField' }),
    node('18446744073709551615', 'web-button', [], { type: 'button' }),
  ], { type: 'rootWebArea' }));
  const captured = parse(value);
  assert.equal(captured.nodes.length, 8);
  assert.deepEqual(captured.identities.slice(-3).map(i => i.accessibilityId),
    ['9895604649985', '9007199254740993', '18446744073709551615']);
  assert.equal(captured.tree[0].children[0].children[0].id, 'duplicate');
  assert.equal(captured.tree[0].children[1].children[1].children[0].id, 'web-field');
});

test('malformed identities/attributes/hierarchy cannot create partial capture or a rounded native selector', () => {
  for (const override of [{ accessibilityId: '18446744073709551616' }, { accessibilityId: '123456789012345678901' },
    { accessibilityId: '-1' }, { accessibilityId: '00' }, { accessibilityId: '01' }, { accessibilityId: '+1' },
    { accessibilityId: '3.5' }, { hashcode: '' },
    { enabled: 'unknown' }, { visible: undefined }, { bounds: '[2,2][1,1]' }]) {
    const value = layout(); Object.assign(value.children[0].children[0].attributes, override);
    assert.throws(() => parse(value));
  }
  const missing = layout(); missing.children[0].children[0].children = null;
  assert.throws(() => parse(missing));
  const foreign = layout(); foreign.children[0].attributes.bundleName = 'another.app';
  assert.throws(() => parse(foreign));
  const deep = layout(); let current = deep.children[0];
  for (let i = 0; i < 101; i++) { const child = node(20 + i, 'nested'); current.children = [child]; current = child; }
  assert.throws(() => parse(deep));
});

function harness() {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'vilox-native-layout-'));
  const events = []; let snapshots = [layout(), layout()];
  globalThis.layoutDriver = {
    async findWindow() { return { async getBundleName() { return app; }, async isFocused() { return true; } }; },
    async getDisplaySize() { return { x: 100, y: 200 }; }, async getDisplayRotation() { return 0; },
    async screenshot() { events.push('screenshot'); return new ArrayBuffer(24); },
  };
  const target = { async getId() { return 3; }, async getKey() { return 'duplicate'; },
    async getType() { return 'Button'; }, async getText() { return 'Repeated'; },
    async isEnabled() { return true; }, async isClickable() { return true; },
    async isScrollable() { return false; }, async isSelected() { return false; }, async isFocused() { return false; } };
  globalThis.layoutIdentityDriver = { async findComponents(selector) { events.push(selector); return [target]; } };
  globalThis.layoutNative = { ...globalThis.layoutDriver, accessibilityScope() { return 'app'; }, async cleanup() {},
    async layout() { events.push('layout'); return JSON.stringify(snapshots.shift() ?? layout()); },
    findComponents: id => globalThis.layoutIdentityDriver.findComponents({ nativeId: id }) };
  const journal = { epoch: '2', providerInstance: 'provider', journalInstance: 'journal', controller: 'b'.repeat(32) };
  const executor = new source.NativeExecutor(journal, [app], new source.NativeUiTest('b'.repeat(32)));
  const layouts = [], readLayout = executor.layout.bind(executor);
  executor.layout = async (...args) => { const value = await readLayout(...args); layouts.push(value); return value; };
  return { executor, events, target, layouts, setSnapshots(value) { snapshots = value; },
    cleanup() { assert.equal(fs.readdirSync(directory).length, 0); fs.rmSync(directory, { recursive: true, force: true }); }, directory };
}

test('bulk capture reads its pinned loopback source without an App sandbox file', async () => {
  const h = harness(); try {
    const value = await h.executor.layout(app, '1', 100, 200);
    assert.equal(value.nodes.length, 5);
    assert.equal(fs.readdirSync(h.directory).length, 0);
  } finally { h.cleanup(); }
});

test('App context requires a published App and matches its live foreground without tree/pixels or new capture authority', async () => {
  const h = harness();
  try {
    await assert.rejects(h.executor.appContext('2'), /observed App context required/);
    await h.executor.observe();
    const sequence = h.executor.seq, frames = h.executor.frames.length;
    h.events.length = 0;
    globalThis.layoutNative.findWindow = async filter => {
      assert.deepEqual(filter, { focused: true, bundleName: app });
      return { getBundleName() { assert.fail('no second window inventory read'); }, isFocused() { assert.fail('no second window inventory read'); } };
    };
    assert.equal(await h.executor.appContext('2'), app);
    assert.deepEqual(h.events, []);
    assert.equal(h.executor.seq, sequence);
    assert.equal(h.executor.frames.length, frames);
    await assert.rejects(h.executor.appContext('3'), /epoch/);
    globalThis.layoutNative.findWindow = async () => null;
    assert.equal(await h.executor.appContext('2'), 'unknown');
    globalThis.layoutNative.findWindow = async () => { h.executor.journal.epoch = '3'; return {}; };
    await assert.rejects(h.executor.appContext('2'), /context changed/);
    h.executor.busy = true;
    await assert.rejects(h.executor.appContext('3'), /lane busy/);
    assert.deepEqual(h.events, []);
  } finally { h.cleanup(); }
});

test('App context retains admission until its actual read and cleanup settle', async () => {
  const h = harness();
  await h.executor.observe();
  let finish;
  const gate = new Promise(resolve => { finish = resolve; });
  globalThis.layoutNative.findWindow = async () => { await gate; return null; };
  const reading = h.executor.appContext('2');
  try {
    await assert.rejects(h.executor.appContext('2'), /lane busy/);
    finish();
    assert.equal(await reading, 'unknown');
    assert.equal(h.executor.busy, false);
    globalThis.layoutNative.cleanup = async () => { throw new Error('drain unconfirmed'); };
    await assert.rejects(h.executor.appContext('2'), /drain unconfirmed/);
    assert.equal(h.executor.busy, true);
  } finally { finish(); h.cleanup(); }
});

test('capture is two bulk snapshots around one screenshot; only binding resolves a native target', async () => {
  const h = harness(); try {
    const observation = await h.executor.observe();
    assert.equal(observation.treeStructure, 'hierarchical');
    assert.equal(observation.capture.method, 'harmony-uitest-bookends-v1');
    assert.deepEqual(observation.capture.source, { journalInstanceId: 'journal', controllerBinding: 'b'.repeat(32) });
    assert.equal(observation.tree, h.layouts[0].tree);
    assert.equal(observation.capture.peerTree, h.layouts[1].tree);
    assert.notEqual(observation.capture.peerTree, observation.tree);
    assert.deepEqual(observation.capture.peerTree, observation.tree);
    assert.deepEqual(h.events, ['layout', 'screenshot', 'layout']);
    assert.equal(fs.readdirSync(h.directory).length, 0);
    const target = await h.executor.find({ nodeId: '1:2' }, { epoch: '2', observation: { captureSeq: '1', appContext: app } });
    assert.equal(target, h.target);
    assert.deepEqual(h.events[4], { nativeId: '3' }); // never resource id 'duplicate'
  } finally { h.cleanup(); }
});

test('zero root binding sends its exact numeric AX selector without replacing or omitting the root', async () => {
  const h = harness();
  const value = layout();
  Object.assign(value.children[0].attributes, { accessibilityId: '0', hashcode: '7:0', type: 'root', clickable: 'false' });
  h.setSnapshots([value, value, value, value]);
  h.target.getId = async () => 0;
  h.target.getKey = async () => 'window';
  h.target.getType = async () => 'root';
  h.target.isClickable = async () => false;
  try {
    const observation = await h.executor.observe();
    assert.equal(observation.tree[0].nodeId, '1:0');
    const target = await h.executor.find({ nodeId: '1:0' }, { epoch: '2', observation: { captureSeq: '1', appContext: app } });
    assert.equal(target, h.target);
    assert.deepEqual(h.events, ['layout', 'screenshot', 'layout', 'layout', { nativeId: '0' }, 'layout']);
  } finally { h.cleanup(); }
});

test('foreign-window AX collision rejects before target lookup even when its inspector key differs', async () => {
  const h = harness();
  globalThis.layoutNative.accessibilityScope = () => 'all_windows';
  try {
    await h.executor.observe();
    const changed = layout();
    changed.children.push(node(3, 'unrelated-key', [], { bundleName: 'another.app', hostWindowId: '99', hashcode: '99:3' }));
    h.setSnapshots([changed]);
    await assert.rejects(h.executor.find({ nodeId: '1:2' }, { epoch: '2', observation: { captureSeq: '1', appContext: app } }), /ambiguous/);
    assert.equal(h.events.filter(value => typeof value === 'object').length, 0);
  } finally { h.cleanup(); }
});

test('changed valid snapshot pair returns typed invalidation and publishes no frame', async () => {
  const h = harness(); try {
    const changed = layout(); changed.children[0].children[0].attributes.text = 'Changed';
    h.setSnapshots([layout(), changed]);
    await assert.rejects(h.executor.observe(), e => e instanceof source.NativeObservationFailure && e.code === source.ObservationFailureCode.CaptureChanged);
    assert.equal(h.executor.frames.length, 0); assert.equal(h.executor.seq, 0);
    assert.equal(fs.readdirSync(h.directory).length, 0);
  } finally { h.cleanup(); }
});

test('missing initial window is unavailable and a disappearing captured window invalidates the frame', async () => {
  for (const missingAt of [1, 2]) {
    const h = harness();
    let reads = 0, cleanups = 0;
    globalThis.layoutNative.findWindow = async () => ++reads === missingAt ? null : {async getBundleName() {return app;}};
    globalThis.layoutNative.cleanup = async () => {cleanups++;};
    const before = JSON.stringify(h.executor.journal);
    try {
      await assert.rejects(h.executor.observe(), error => {
        assert.equal(error.code, missingAt === 1 ? source.ObservationFailureCode.CaptureFailed : source.ObservationFailureCode.CaptureChanged);
        assert.equal(error.diagnostics[0].stage, missingAt === 1 ? source.CaptureStage.Window : source.CaptureStage.FinalRead);
        return true;
      });
      assert.equal(reads, missingAt);
      assert.equal(cleanups, 1);
      assert.equal(h.executor.busy, false);
      assert.equal(h.executor.frames.length, 0);
      assert.equal(h.executor.seq, 0);
      assert.equal(JSON.stringify(h.executor.journal), before);
    } finally {h.cleanup();}
  }
});

test('same business facts with a different native identity cannot replace a captured target', async () => {
  const h = harness(); try {
    await h.executor.observe();
    const replacement = layout(), attributes = replacement.children[0].children[0].children[0].attributes;
    attributes.accessibilityId = '99'; attributes.hashcode = '41:99';
    h.setSnapshots([replacement]);
    await assert.rejects(h.executor.find({ nodeId: '1:2' }, { epoch: '2', observation: { captureSeq: '1', appContext: app } }));
    assert.equal(h.events.some(e => typeof e === 'object'), false);
  } finally { h.cleanup(); }
});

test('every capture boundary retains its fixed stage and checked SDK code without changing journal state', async () => {
  for (const stage of Object.values(source.CaptureStage)) {
    const h = harness();
    const journalBefore = JSON.stringify(h.executor.journal);
    let cleanups = 0, layouts = 0;
    const failure = () => { throw Object.assign(new Error('private-app-content-token'), { code: 2300001 }); };
    globalThis.layoutNative.cleanup = async () => { cleanups++; if (stage === 'cleanup') failure(); };
    if (stage === 'window') globalThis.layoutNative.findWindow = failure;
    if (stage === 'geometry') globalThis.layoutNative.getDisplaySize = failure;
    if (stage === 'layout') globalThis.layoutNative.layout = failure;
    if (stage === 'screenshot') globalThis.layoutNative.screenshot = failure;
    if (stage === 'final_read') globalThis.layoutNative.layout = async () => {
      if (++layouts === 2) failure();
      return JSON.stringify(layout());
    };
    try {
      await assert.rejects(h.executor.observe(), error => {
        assert.equal(error.code, source.ObservationFailureCode.CaptureFailed);
        assert.deepEqual(error.diagnostics, [{ stage, sdkCode: 2300001 }]);
        assert.equal(JSON.stringify(error).includes('private-app-content-token'), false);
        return true;
      });
      assert.equal(cleanups, 1);
      assert.equal(h.executor.busy, stage === 'cleanup');
      assert.equal(JSON.stringify(h.executor.journal), journalBefore);
      assert.equal(h.executor.frames.length, 0);
      assert.equal(h.executor.seq, 0);
    } finally { h.cleanup(); }
  }
});

test('cleanup diagnostics preserve an earlier capture invalidation rather than masking its public outcome', async () => {
  const h = harness();
  const changed = layout(); changed.children[0].attributes.text = 'changed';
  h.setSnapshots([layout(), changed]);
  globalThis.layoutNative.cleanup = async () => { throw Object.assign(new Error('private cleanup content'), { code: 13900001 }); };
  try {
    await assert.rejects(h.executor.observe(), error => {
      assert.equal(error.code, source.ObservationFailureCode.CaptureChanged);
      assert.deepEqual(error.diagnostics, [{ stage: 'final_read', sdkCode: undefined }, { stage: 'cleanup', sdkCode: 13900001 }]);
      return true;
    });
    assert.equal(h.executor.busy, true);
    assert.equal(h.executor.frames.length, 0);
  } finally { h.cleanup(); }
});

test('busy observation retains its public outcome and never enters capture or cleanup', async () => {
  const h = harness(); h.executor.busy = true;
  globalThis.layoutNative.cleanup = async () => { assert.fail('busy observation touched capture resources'); };
  try {
    await assert.rejects(h.executor.observe(), error => {
      assert.equal(error.code, source.ObservationFailureCode.Busy);
      assert.deepEqual(error.diagnostics, []);
      return true;
    });
    assert.deepEqual(h.events, []);
  } finally { h.cleanup(); }
});

test('SDK diagnostics accept only integer int32 codes, never descriptions or loosely coerced values', () => {
  for (const code of [0, -1, 2300001, -2147483648, 2147483647]) {
    assert.equal(source.nativeSDKCode({ code, message: 'private app data' }), code);
  }
  for (const code of ['2300001', 'private-app-data', undefined, null, 1.5, NaN, Infinity, 2147483648, -2147483649]) {
    assert.equal(source.nativeSDKCode({ code, message: 'private app data' }), undefined);
  }
  assert.equal(source.nativeSDKCode(null), undefined);
  assert.equal(source.nativeSDKCode('private app data'), undefined);
});

test('candidate uses one layout without pixels or retained input authority and shares capture sequence', async () => {
  const h = harness();
  try {
    const candidate = await h.executor.candidate();
    assert.deepEqual(h.events, ['layout']);
    assert.equal(candidate.captureSeq, '1'); assert.equal(candidate.epoch, '2');
    assert.deepEqual(candidate.source, { journalInstanceId: 'journal', controllerBinding: 'b'.repeat(32) });
    assert.equal(candidate.appContext, app); assert.equal(candidate.treeStructure, 'hierarchical');
    assert.equal(candidate.treeComplete, true); assert.equal(candidate.tree[0].children[0].children[0].id, 'duplicate');
    assert.equal(Object.hasOwn(candidate, 'keyboardVisible'), false);
    assert.equal(Object.hasOwn(candidate, 'screenshot'), false); assert.equal(Object.hasOwn(candidate, 'capture'), false);
    assert.deepEqual(h.executor.frames, []); assert.equal(h.executor.frameBytes, 0);
    assert.equal(h.executor.width, 0); assert.equal(h.executor.height, 0);
    await assert.rejects(h.executor.find({ nodeId: '1:2' }, { epoch: '2', observation: { captureSeq: '1', appContext: app } }), /capture-local/);
    assert.deepEqual(h.events, ['layout'], 'candidate selector must not bind a native input target');
    const first = await h.executor.observe(), next = await h.executor.candidate(), last = await h.executor.observe();
    assert.deepEqual([first.captureSeq, next.captureSeq, last.captureSeq], ['2', '3', '4']);
    assert.deepEqual(h.executor.frames.map(frame => frame.sequence), ['2', '4']);
    assert.equal(h.events.filter(event => event === 'screenshot').length, 2);
  } finally { h.cleanup(); }
});

for (const changed of ['app', 'size', 'rotation', 'epoch', 'window', 'cleanup-epoch']) {
  test('candidate rejects actual ' + changed + ' changes without retaining a frame or sequence', async () => {
    const h = harness(); let windows = 0, sizes = 0, rotations = 0, cleanups = 0;
    globalThis.layoutNative.findWindow = async () => {
      windows++;
      if (changed === 'window' && windows === 2) return null;
      return { async getBundleName() { return changed === 'app' && windows === 2 ? 'another.app' : app; } };
    };
    globalThis.layoutNative.getDisplaySize = async () => ({ x: changed === 'size' && ++sizes === 2 ? 101 : 100, y: 200 });
    globalThis.layoutNative.getDisplayRotation = async () => changed === 'rotation' && ++rotations === 2 ? 1 : 0;
    const readLayout = globalThis.layoutNative.layout;
    globalThis.layoutNative.layout = async () => { const value = await readLayout(); if (changed === 'epoch') h.executor.journal.epoch = '3'; return value; };
    globalThis.layoutNative.cleanup = async () => { cleanups++; if (changed === 'cleanup-epoch') h.executor.journal.epoch = '3'; };
    try {
      await assert.rejects(h.executor.candidate(), error => error instanceof source.NativeObservationFailure && error.code === source.ObservationFailureCode.CaptureChanged);
      assert.equal(h.executor.seq, 0); assert.deepEqual(h.executor.frames, []); assert.equal(h.executor.busy, false);
      assert.equal(cleanups, 1); assert.equal(h.events.filter(event => event === 'layout').length, 1);
      assert.equal(h.events.includes('screenshot'), false);
    } finally { h.cleanup(); }
  });
}

for (const broken of ['window', 'app', 'size', 'rotation', 'final-size', 'final-rotation', 'layout', 'cleanup']) {
  test('candidate reports permanent ' + broken + ' failure without polling or calling observe', async () => {
    const h = harness(); let reads = 0, cleanups = 0;
    const journalBefore = JSON.stringify(h.executor.journal);
    h.executor.observe = async () => { assert.fail('candidate must not fall back to full capture'); };
    if (broken === 'window') globalThis.layoutNative.findWindow = async () => null;
    if (broken === 'app') globalThis.layoutNative.findWindow = async () => ({ async getBundleName() { return ''; } });
    if (broken === 'size' || broken === 'final-size') globalThis.layoutNative.getDisplaySize = async () => ({ x: broken === 'size' || ++reads === 2 ? 0 : 100, y: 200 });
    if (broken === 'rotation' || broken === 'final-rotation') globalThis.layoutNative.getDisplayRotation = async () => broken === 'rotation' || ++reads === 2 ? 4 : 0;
    if (broken === 'layout') globalThis.layoutNative.layout = async () => { h.events.push('layout'); return '{"children":[]}'; };
    globalThis.layoutNative.cleanup = async () => { cleanups++; if (broken === 'cleanup') throw new Error('cleaner failed'); };
    try {
      await assert.rejects(h.executor.candidate(), error => error instanceof source.NativeObservationFailure && error.code === source.ObservationFailureCode.CaptureFailed);
      assert.equal(h.executor.seq, 0); assert.deepEqual(h.executor.frames, []);
      assert.equal(h.executor.busy, broken === 'cleanup'); assert.equal(cleanups, 1);
      assert.equal(JSON.stringify(h.executor.journal), journalBefore);
      assert.ok(h.events.filter(event => event === 'layout').length <= 1); assert.equal(h.events.includes('screenshot'), false);
    } finally { h.cleanup(); }
  });
}

test('busy candidate never starts layout or cleanup', async () => {
  const h = harness(); h.executor.busy = true;
  globalThis.layoutNative.cleanup = async () => assert.fail('busy candidate touched the native cleaner');
  try {
    await assert.rejects(h.executor.candidate(), error => error.code === source.ObservationFailureCode.Busy);
    assert.deepEqual(h.events, []); assert.equal(h.executor.seq, 0);
  } finally { h.cleanup(); }
});

test('candidate classifies a failed epoch read after cleanup as a permanent typed read failure', async () => {
  const h = harness(); let cleaned = false;
  globalThis.layoutNative.cleanup = async () => { cleaned = true; };
  Object.defineProperty(h.executor.journal, 'epoch', { get() {
    if (cleaned) throw Object.assign(new Error('epoch storage unavailable'), {code: 13900001});
    return '2';
  } });
  try {
    await assert.rejects(h.executor.candidate(), error => {
      assert.equal(error.code, source.ObservationFailureCode.CaptureFailed);
      assert.deepEqual(error.diagnostics, [{stage: source.CaptureStage.FinalRead, sdkCode: 13900001}]);
      return true;
    });
    assert.equal(h.executor.busy, false); assert.equal(h.executor.seq, 0); assert.deepEqual(h.executor.frames, []);
    assert.equal(h.events.includes('screenshot'), false);
  } finally { h.cleanup(); }
});
