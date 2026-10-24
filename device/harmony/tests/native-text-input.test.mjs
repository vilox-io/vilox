import assert from 'node:assert/strict';
import { createHash, randomUUID } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { test } from 'node:test';

// Bundle the real executor, HTTP UiTest adapter, layout parser and durable
// journal. Only Harmony SDK I/O is adapted; no device or installed runtime runs.
const here = path.dirname(fileURLToPath(import.meta.url));
const require = createRequire(path.resolve(here, '../../../worker/package.json'));
const { build } = require('esbuild');
const native = path.resolve(here, '../entry/src/main/ets/native');
const sdkKeys = { KEYCODE_0: 2000, KEYCODE_1: 2001, KEYCODE_2: 2002, KEYCODE_3: 2003, KEYCODE_4: 2004,
  KEYCODE_5: 2005, KEYCODE_6: 2006, KEYCODE_7: 2007, KEYCODE_9: 2009, KEYCODE_A: 2017,
  KEYCODE_COMMA: 2043, KEYCODE_PERIOD: 2044, KEYCODE_SHIFT_LEFT: 2047, KEYCODE_SPACE: 2050,
  KEYCODE_ESCAPE: 2070, KEYCODE_DEL: 2055, KEYCODE_GRAVE: 2056, KEYCODE_MINUS: 2057, KEYCODE_EQUALS: 2058,
  KEYCODE_LEFT_BRACKET: 2059, KEYCODE_RIGHT_BRACKET: 2060, KEYCODE_BACKSLASH: 2061,
  KEYCODE_SEMICOLON: 2062, KEYCODE_APOSTROPHE: 2063, KEYCODE_SLASH: 2064, KEYCODE_CTRL_LEFT: 2072,
  KEYCODE_MOVE_END: 2082, KEYCODE_NUMPAD_MULTIPLY: 2114 };
const bundle = await build({
  stdin: { contents: "export {NativeUiTest} from './NativeUiTest'; export {NativeExecutor} from './NativeExecutor'; export {Journal} from './Journal'; export {NativeIdentity} from './NativeIdentity'; export {protectedKeyPlan,MAX_PROTECTED_KEY_CHARACTERS} from './ProtectedInputPlan';", resolveDir: native, loader: 'ts' },
  bundle: true, platform: 'node', format: 'esm', write: false,
  loader: { '.ets': 'ts' }, resolveExtensions: ['.ets', '.ts', '.js'],
  plugins: [{ name: 'harmony-sdk-io', setup(builder) {
    builder.onResolve({ filter: /^(@ohos\.|@kit\.)/ }, args => ({ path: args.path, namespace: 'sdk' }));
    builder.onLoad({ filter: /.*/, namespace: 'sdk' }, args => ({ loader: 'js', contents:
      args.path === '@ohos.net.http' ? 'export default {RequestMethod:{GET:"GET",POST:"POST"},HttpDataType:{STRING:0},createHttp:()=>globalThis.__textHTTP()};' :
      args.path === '@ohos.file.fs' ? 'export default globalThis.__textFS;' :
      args.path === '@ohos.util' ? 'export default globalThis.__textUtil;' :
      args.path === '@ohos.security.cryptoFramework' ? 'export default globalThis.__textCrypto;' :
      args.path === '@ohos.multimodalInput.keyCode' ? 'export default {KeyCode:' + JSON.stringify(sdkKeys) + '};' :
      args.path === '@ohos.systemDateTime' ? 'export default {TimeType:{STARTUP:0},getUptime:(...args)=>globalThis.__textTime.now(...args)};' :
      args.path === '@kit.TestKit' ? 'export const abilityDelegatorRegistry = {};' :
      'export default {};'
    }));
  } }],
});
const app = 'dev.vilox.demo';
const binding = 'b'.repeat(32);
const effects = ['Component.click', 'Driver.triggerCombineKeys', 'Driver.triggerKey', 'Driver.inputText'];
const oldText = '原始文本🙂e\u0301'.repeat(90);
const newText = '替换后👩🏽‍💻\n第二行 e\u0301';
const singleSymbols = new Map([[2050, ' '], [2056, '`'], [2059, '['], [2060, ']'], [2061, '\\'],
  [2043, ','], [2062, ';'], [2063, "'"], [2064, '/'], [2114, '*'], [2057, '-'], [2044, '.'], [2058, '=']]);
const shiftedSymbols = new Map([[2056, '~'], [2001, '!'], [2002, '@'], [2003, '#'], [2004, '$'],
  [2005, '%'], [2006, '^'], [2007, '&'], [2009, '('], [2000, ')'], [2058, '+'], [2057, '_'],
  [2062, ':'], [2063, '"'], [2043, '<'], [2044, '>'], [2064, '?'], [2059, '{'], [2060, '}'], [2061, '|']]);
function keyCharacter(code, shift) {
  if (code >= 2017 && code <= 2042) return String.fromCharCode((shift ? 65 : 97) + code - 2017);
  if (!shift && code >= 2000 && code <= 2009) return String.fromCharCode(48 + code - 2000);
  const value = (shift ? shiftedSymbols : singleSymbols).get(code);
  assert.notEqual(value, undefined, 'only explicitly mapped character keys may be injected');
  return value;
}

function harnessBounds(value) { return value.match(/-?\d+/g).map(Number); }

async function harness(initial = oldText, protectedText = false) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'vilox-harmony-text-'));
  const files = new Map(), locks = new Map();
  function io(body) { try { return body(); } catch (error) { if (error.code === 'ENOENT') error.code = 13900002; throw error; } }
  globalThis.__textFS = {
    OpenMode: { READ_ONLY: 0, READ_WRITE: 2, CREATE: 0o100, TRUNC: 0o1000, APPEND: 0o2000, DIR: 0o200000 },
    openSync(name, flags) {
      let actual = flags & 2 ? fs.constants.O_RDWR : fs.constants.O_RDONLY;
      if (flags & 0o100) actual |= fs.constants.O_CREAT;
      if (flags & 0o1000) actual |= fs.constants.O_TRUNC;
      if (flags & 0o2000) actual |= fs.constants.O_APPEND;
      if (flags & 0o200000) actual |= fs.constants.O_DIRECTORY;
      const fd = fs.openSync(name, actual, 0o600);
      const file = { fd, path: name,
        tryLock() { assert.equal(locks.has(name), false); locks.set(name, fd); },
        unlock() { assert.equal(locks.get(name), fd); locks.delete(name); }
      };
      files.set(fd, file); return file;
    },
    closeSync(file) { if (locks.get(file.path) === file.fd) locks.delete(file.path); files.delete(file.fd); fs.closeSync(file.fd); },
    statSync(name) { return io(() => fs.statSync(name)); },
    readTextSync(name) { return io(() => fs.readFileSync(name, 'utf8')); },
    writeSync(fd, value) { return fs.writeSync(fd, typeof value === 'string' ? value : Buffer.from(value)); },
    fsyncSync(fd) { fs.fsyncSync(fd); },
    renameSync(from, to) { fs.renameSync(from, to); },
    unlinkSync(name) { return io(() => fs.unlinkSync(name)); }
  };
  globalThis.__textUtil = {
    TextEncoder: class { encodeInto(value) { return new TextEncoder().encode(value); } },
    Base64Helper: class {
      encodeToStringSync(value) { return Buffer.from(value).toString('base64'); }
      decodeSync(value) { return Uint8Array.from(Buffer.from(value, 'base64')); }
    },
    generateRandomUUID: () => randomUUID()
  };
  globalThis.__textCrypto = { createMd() { const hash = createHash('sha256'); return {
    updateSync(value) { hash.update(value.data); }, digestSync() { return { data: new Uint8Array(hash.digest()) }; }
  }; } };
  const time = { value: 1000, now() { return time.value; }, advance(ms) { time.value += ms; } };
  globalThis.__textTime = time;
  const source = path.join(directory, 'real-native-source.mjs');
  fs.writeFileSync(source, bundle.outputFiles[0].text);
  const { NativeExecutor, NativeUiTest, NativeIdentity, Journal, protectedKeyPlan, MAX_PROTECTED_KEY_CHARACTERS } = await import(pathToFileURL(source));
  const journal = new Journal(directory, binding);
  const state = { text: initial, focused: false, selected: false, id: 42, hash: 'native-text-hash', window: '7',
    app, width: 400, height: 800, rotation: 0, bounds: '[20,100][380,160]', handleId: 42, enabled: true,
    visible: true, treeKey: 'demo-text', treeType: 'TextInput', key: 'demo-text', type: 'TextInput',
    generation: 0, invalidateAfter: new Set(effects), componentCount: 1, extraNodes: [], protectedText, cursor: 0 };
  const calls = [], mutations = [];
  const components = new Map(), bindings = [], cleaned = [];
  let nextRef = 3;
  let hook = () => {}, destroys = 0;
  function displayText() { return state.protectedText && state.text !== '' ? '••••' : state.text; }
  function insertCharacter(code, shift) {
    const value = keyCharacter(code, shift);
    if (state.selected) { state.text = value; state.cursor = 1; }
    else { state.text = state.text.slice(0, state.cursor) + value + state.text.slice(state.cursor); state.cursor++; }
    state.selected = false;
  }
  function layout() {
    const target = { attributes: {
      bundleName: app, accessibilityId: String(state.id), hostWindowId: state.window, hashcode: state.hash,
      id: state.treeKey, type: state.treeType, text: state.treeText ?? displayText(), bounds: state.bounds, description: '', hint: '',
      enabled: String(state.enabled), visible: String(state.visible), clickable: 'true', focused: String(state.focused),
      selected: 'false', scrollable: 'false', checkable: 'false'
    }, children: [] };
    return { children: [target, ...state.extraNodes.map(attributes => ({
      attributes: { ...target.attributes, ...attributes }, children: []
    }))] };
  }
  globalThis.__textHTTP = () => ({ async request(url, options) {
    assert.equal(options.usingProxy, false); assert.equal(options.usingCache, false);
    assert.ok(options.readTimeout > 0 && options.readTimeout <= 20000); // Never extend a native call.
    const route = url.split('/').slice(4).join('/');
    const api = route.startsWith('call/') ? route.slice(5) : route;
    const args = JSON.parse(options.extraData || '[]');
    const call = { api, args, caller: options.header['X-Vilox-Object'], connectTimeout: options.connectTimeout, readTimeout: options.readTimeout, at: time.value };
    calls.push(call); await hook('before', call);
    let result, exception;
    const component = components.get(call.caller);
    if (api.startsWith('Component.') && (!component || component.generation !== state.generation ||
        component.hash !== state.hash || component.window !== state.window)) {
      exception = { code: 17000004, message: 'private-sdk-message' };
    } else switch (api) {
      case 'layout': result = { layout: layout() }; break;
      case 'screenshot': result = { screenshot: Buffer.alloc(24, 1).toString('base64') }; break;
      case 'Driver.create': result = 'Driver#1'; break;
      case 'Driver.findWindow': result = 'UiWindow#2'; break;
      case 'UiWindow.getBundleName': result = state.app; break;
      case 'Driver.getDisplaySize': result = { x: state.width, y: state.height }; break;
      case 'Driver.getDisplayRotation': result = state.rotation; break;
      case 'Driver.waitForIdle': result = state.idle ?? true; break;
      case 'Driver.click': case 'Driver.swipe': case 'Driver.drag':
        // The real UiTest message API declares these coordinates as int,
        // despite the public TypeScript API spelling them as number.
        if (!args.every(Number.isInteger)) exception = { code: 401 };
        else result = null;
        break;
      case 'On.accessibilityId': assert.deepEqual(args, [42]); result = 'On#' + nextRef++; break;
      case 'On.inWindow': assert.deepEqual(args, [app]); assert.match(call.caller, /^On#[0-9]+$/); result = 'On#' + nextRef++; break;
      case 'Driver.findComponents': result = Array.from({ length: state.componentCount }, () => {
        const ref = 'Component#' + nextRef++;
        const bound = { ref, generation: state.generation, hash: state.hash, window: state.window };
        components.set(ref, bound); bindings.push(bound); return ref;
      }); break;
      case 'Component.getAccessibilityId': result = state.handleId; break;
      case 'Component.getId': result = state.key; break;
      case 'Component.getType': result = state.type; break;
      case 'Component.getText': result = state.componentText ?? displayText(); break;
      case 'Component.isEnabled': result = state.componentEnabled ?? state.enabled; break;
      case 'Component.isClickable': result = true; break;
      case 'Component.isScrollable': case 'Component.isSelected': result = false; break;
      case 'Component.isFocused': result = state.componentFocused ?? state.focused; break;
      case 'Component.click': state.focused = true; state.cursor = Math.min(1, state.text.length); result = null; break;
      case 'Driver.triggerCombineKeys':
        if (args[0] === 2072) { assert.deepEqual(args, [2072, 2017]); state.selected = true; }
        else { assert.equal(args.length, 2); assert.equal(args[0], 2047); insertCharacter(args[1], true); }
        result = null; break;
      case 'Driver.pressBack': result = null; break;
      case 'Driver.triggerKey':
        assert.equal(args.length, 1);
        if (args[0] === 2055) {
          if (state.selected) { state.text = ''; state.cursor = 0; }
          else if (state.cursor > 0) { state.text = state.text.slice(0, state.cursor - 1) + state.text.slice(state.cursor); state.cursor--; }
          state.selected = false;
        } else if (args[0] === 2070) { /* Escape is a key, never a Back navigation or text edit. */ }
        else if (args[0] === 2082) { state.cursor = state.text.length; state.selected = false; }
        else insertCharacter(args[0], false);
        result = null; break;
      case 'Driver.inputText':
        const bounds = [...harnessBounds(state.bounds)];
        assert.deepEqual(args[0], { x: Math.round((bounds[0] + bounds[2]) / 2), y: Math.round((bounds[1] + bounds[3]) / 2) });
        assert.deepEqual(args[2], { addition: true });
        state.text += args[1]; result = null; break;
      case 'BackendObjectsCleaner':
        for (const ref of args) { components.delete(ref); cleaned.push(ref); }
        result = null; break;
      default: throw new Error('unexpected official API ' + api);
    }
    if ((effects.includes(api) || api === 'Driver.pressBack') && exception === undefined) {
      assert.equal(journal.proof().entries[0].activeContact, true, 'dispatch must persist before each effect');
      mutations.push(api);
      if (state.invalidateAfter.has(api)) state.generation++;
    }
    await hook('after', call);
    const payload = api === 'layout' || api === 'screenshot' ? result :
      { reply: exception !== undefined ? { exception } : state.apiException?.api === api ? { exception: state.apiException.value } : { result } };
    return { responseCode: 200, result: JSON.stringify({ sourceHash: NativeIdentity.sourceHash, controllerBinding: binding, pid: 21, ...payload }) };
  }, destroy() { destroys++; } });
  const executor = new NativeExecutor(journal, [app], new NativeUiTest(binding));
  const capture = await executor.observe();
  const captureRequests = calls.length;
  calls.length = 0;
  const command = { inputId: randomUUID(), payloadHash: 'a'.repeat(64), controllerBinding: binding,
    epoch: journal.epoch, providerInstance: journal.providerInstance, journalInstanceId: journal.journalInstance,
    operation: 'type', params: { app, selector: { nodeId: '1:0' }, text: newText, replace: true },
    observation: { captureSeq: capture.captureSeq, appContext: app, providerInstance: journal.providerInstance,
      epoch: journal.epoch, viewport: capture.viewport } };
  let admitted;
  return { state, calls, mutations, bindings, cleaned, journal, executor, command, protectedKeyPlan, MAX_PROTECTED_KEY_CHARACTERS, time, NativeUiTest,
    hook(value) { hook = value; },
    run() { admitted = journal.admit(command, JSON.stringify(command)); return executor.execute(command, admitted); },
    row() { return journal.proof().entries.find(row => row.inputId === command.inputId); },
    transitions() { return fs.readFileSync(path.join(directory, 'vilox-native-journal.jsonl'), 'utf8').trim().split('\n').map(line => JSON.parse(JSON.parse(line).body)); },
    stop() { journal.fence('2'); },
    cleanup() {
      assert.equal(destroys, calls.length + captureRequests, 'all HTTP requests must be destroyed');
      for (const file of [...files.values()]) globalThis.__textFS.closeSync(file);
      fs.rmSync(directory, { recursive: true, force: true });
    }
  };
}

test('long Unicode replacement, clear and true append use one journal owner and bounded actions', async t => {
  for (const mode of ['replace', 'clear', 'append']) {
    const h = await harness();
    try {
      h.command.params.replace = mode !== 'append';
      h.command.params.text = mode === 'clear' ? '' : newText;
      const result = await h.run();
      assert.equal(result.outcome, 'native_settled_ok', mode);
      assert.equal(h.state.text, mode === 'append' ? oldText + newText : h.command.params.text);
      assert.deepEqual(h.mutations, mode === 'append' ? [effects[0], effects[3]] : mode === 'clear' ? effects.slice(0, 3) : effects);
      const transitions = h.transitions();
      assert.equal(transitions.filter(row => row.kind === 'admitted').length, 1);
      assert.equal(transitions.filter(row => row.kind === 'finished').length, 1);
      assert.equal(transitions.filter(row => row.kind === 'progress' && row.receipt.activeContact === false).length, h.mutations.length);
      assert.equal(h.row().activeContact, false);
      assert.equal(h.calls.some(call => call.api === 'Component.inputText' || call.api === 'Component.clearText'), false);
      const stages = mode === 'append' ? 3 : mode === 'clear' ? 5 : 6;
      const counts = { mode, requests: h.calls.length,
        lookups: h.calls.filter(call => call.api === 'Driver.findComponents').length,
        layouts: h.calls.filter(call => call.api === 'layout').length, effects: h.mutations.length };
      assert.equal(counts.lookups, stages + 1); assert.equal(counts.layouts, 2 + stages * 2);
      assert.equal(counts.requests, { replace: 111, clear: 95, append: 64 }[mode]);
      t.diagnostic(JSON.stringify(counts));
    } finally { h.cleanup(); }
  }
});

test('system-masked TextInput completes through UiTest without claiming plaintext readback', async () => {
  for (const mode of ['replace', 'clear', 'append']) {
    const h = await harness('previous', true);
    try {
      h.command.params.text = mode === 'clear' ? '' : 'fixture-only';
      h.command.params.replace = mode !== 'append';
      const receipt = await h.run();
      assert.equal(receipt.outcome, 'native_settled_ok');
      assert.equal(receipt.terminalBasis, 'text_input_completed_target_verified');
      assert.equal(h.state.text, mode === 'clear' ? '' : mode === 'append' ? 'previousfixture-only' : 'fixture-only');
      assert.equal(h.row().activeContact, false);
      assert.equal(h.transitions().filter(row => row.kind === 'finished').length, 1);
    } finally { h.cleanup(); }
  }
});

test('unrepresentable secret text rejects before lookup, focus or any native request', async () => {
  const h = await harness();
  try {
    h.command.protectedInput = true;
    assert.equal((await h.run()).outcome, 'rejected_before_effect');
    assert.deepEqual(h.calls, []); assert.deepEqual(h.mutations, []);
  } finally { h.cleanup(); }
});

test('the production secret planner matches every printable ASCII key and fully rejects unsupported input', async () => {
  const h = await harness('', true);
  try {
    const printable = Array.from({ length: 95 }, (_, index) => String.fromCharCode(index + 32)).join('');
    const expected = new Map([...singleSymbols].map(([code, character]) => [character, { code, shift: false }]));
    for (const [code, character] of shiftedSymbols) expected.set(character, { code, shift: true });
    for (let offset = 0; offset < 26; offset++) {
      expected.set(String.fromCharCode(97 + offset), { code: 2017 + offset, shift: false });
      expected.set(String.fromCharCode(65 + offset), { code: 2017 + offset, shift: true });
    }
    for (let offset = 0; offset < 10; offset++) expected.set(String(offset), { code: 2000 + offset, shift: false });
    assert.deepEqual(h.protectedKeyPlan(printable), [...printable].map(character => expected.get(character)));
    assert.deepEqual(h.protectedKeyPlan(''), []);
    assert.equal(h.MAX_PROTECTED_KEY_CHARACTERS, 128);
    assert.equal(h.protectedKeyPlan('A'.repeat(128)).length, 128);
    for (const value of ['A'.repeat(129), 'ok🙂', 'ok中', 'oké', 'ok\u0301', 'ok\ud800', 'ok\udc00',
      'ok\n', 'ok\r', 'ok\t', 'ok\0', 'ok\x1b', 'ok\x7f']) assert.equal(h.protectedKeyPlan(value), undefined);
    assert.deepEqual(h.calls, []); assert.deepEqual(h.mutations, []);
  } finally { h.cleanup(); }
});

test('a secret with an unsupported suffix or size never partially types or exposes a private cause', async () => {
  for (const value of ['valid🙂', 'valid中', 'valid\n', 'valid\t', 'valid\x7f', 'x'.repeat(129)]) {
    const h = await harness('old-protected-value', true);
    try {
      h.command.protectedInput = true; h.command.params.text = value;
      const receipt = await h.run();
      assert.equal(receipt.outcome, 'rejected_before_effect');
      assert.equal(receipt.terminalBasis, 'protected_input_native_key_plan_unsupported');
      assert.deepEqual(h.calls, []); assert.deepEqual(h.mutations, []);
      assert.equal(h.state.text, 'old-protected-value'); assert.equal(h.row().activeContact, false);
      assert.equal(h.transitions().filter(row => row.kind === 'finished').length, 1);
    } finally { h.cleanup(); }
  }
});

function secretCalls(h) {
  assert.equal(h.calls.some(call => /inputText|clearText|paste|clipboard/i.test(call.api)), false,
    'a secret may never enter a native API that can write the clipboard');
  return h.calls.filter(call => effects.includes(call.api));
}

test('protected replace, clear, append and empty append use only explicit keys and one journal owner', async () => {
  for (const [mode, value] of [['replace', 'fixture-only'], ['clear', ''], ['append', 'Ab9!?*'], ['empty-append', '']]) {
    const h = await harness('previous', true);
    try {
      h.command.protectedInput = true; h.command.params.text = value;
      h.command.params.replace = mode === 'replace' || mode === 'clear';
      const plan = h.protectedKeyPlan(value);
      const receipt = await h.run();
      assert.equal(receipt.outcome, 'native_settled_ok', mode);
      assert.equal(receipt.terminalBasis, 'protected_key_input_completed_target_verified');
      assert.equal(h.state.text, h.command.params.replace ? value : 'previous' + value);
      const mutationCalls = secretCalls(h);
      const prefix = [{ api: effects[0], args: [] }];
      if (h.command.params.replace) prefix.push({ api: effects[1], args: [2072, 2017] }, { api: effects[2], args: [2055] });
      else if (value !== '') prefix.push({ api: effects[2], args: [2082] });
      const characterCalls = plan.map(key => ({ api: key.shift ? effects[1] : effects[2], args: key.shift ? [2047, key.code] : [key.code] }));
      assert.deepEqual(mutationCalls.map(({ api, args }) => ({ api, args })), [...prefix, ...characterCalls]);
      assert.equal(JSON.stringify(h.calls.map(call => call.args)).includes('fixture-only'), false);
      assert.equal(h.transitions().filter(row => row.kind === 'admitted').length, 1);
      assert.equal(h.transitions().filter(row => row.kind === 'finished').length, 1);
      assert.equal(h.transitions().filter(row => row.kind === 'progress' && !row.receipt.activeContact).length, h.mutations.length);
      assert.equal(h.row().activeContact, false); assert.equal(h.calls.at(-1).api, 'BackendObjectsCleaner');
      // The SDK exposes a fixed mask for every nonempty value, so a successful
      // receipt above cannot have compared protected plaintext or its length.
      assert.equal(h.calls.filter(call => call.api === 'Driver.findComponents').length, h.bindings.length);
      let previous = -1;
      for (const call of mutationCalls) {
        const current = h.calls.indexOf(call);
        const guard = h.calls.slice(previous + 1, current).map(value => value.api);
        assert.ok(guard.includes('layout') && guard.includes('Driver.findComponents') && guard.includes('UiWindow.getBundleName'));
        assert.ok(guard.includes('Driver.getDisplaySize') && guard.includes('Driver.getDisplayRotation'));
        if (previous >= 0) assert.ok(guard.includes('Component.isFocused'));
        previous = current;
      }
    } finally { h.cleanup(); }
  }
});

test('128 protected ASCII characters retain one independently guarded dispatch and progress per key', async t => {
  const h = await harness('previous', true);
  try {
    const printable = Array.from({ length: 95 }, (_, index) => String.fromCharCode(index + 32)).join('');
    const value = printable + 'a'.repeat(33);
    h.command.protectedInput = true; h.command.params.text = value;
    const start = performance.now(); const receipt = await h.run(); const elapsedMs = performance.now() - start;
    assert.equal(receipt.outcome, 'native_settled_ok'); assert.equal(h.state.text, value);
    assert.equal(secretCalls(h).length, 131);
    assert.equal(h.transitions().filter(row => row.kind === 'progress' && !row.receipt.activeContact).length, 131);
    assert.equal(h.calls.filter(call => call.api === 'Driver.findComponents').length, 134);
    assert.equal(h.calls.filter(call => call.api === 'layout').length, 268);
    assert.equal(h.calls.length, 2143);
    t.diagnostic(JSON.stringify({ secretCharacters: 128, hostAdapterElapsedMs: elapsedMs, requests: h.calls.length,
      lookups: 134, layouts: 268, effects: 131, deviceLatencyMeasured: false }));
  } finally { h.cleanup(); }
});

test('Stop after every protected replacement or append effect suppresses all later character keys', async () => {
  for (const replace of [true, false]) {
    const total = replace ? 6 : 5;
    for (let completed = 1; completed <= total; completed++) {
      const h = await harness('previous', true);
      try {
        h.command.protectedInput = true; h.command.params.text = 'A!a'; h.command.params.replace = replace;
        h.hook((phase, call) => { if (phase === 'after' && effects.includes(call.api) && h.mutations.length === completed) h.stop(); });
        const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
        assert.equal(receipt.outcome, 'native_settled_error'); assert.equal(h.mutations.length, completed);
        assert.equal(diagnostic.failedCheck, 'epoch'); assert.equal(diagnostic.epoch, 'false');
        assert.equal(h.transitions().filter(row => row.kind === 'progress' && !row.receipt.activeContact).length, completed);
        assert.equal(h.row().activeContact, false); secretCalls(h);
      } finally { h.cleanup(); }
    }
  }
});

test('the canonical dispatch fence cancels each protected key before it starts', async () => {
  for (let before = 0; before < 5; before++) {
    const h = await harness('previous', true);
    try {
      h.command.protectedInput = true; h.command.params.text = 'Ab';
      const dispatch = h.journal.dispatch.bind(h.journal); let calls = 0;
      h.journal.dispatch = (...args) => { if (calls++ === before) h.stop(); return dispatch(...args); };
      const receipt = await h.run();
      assert.equal(receipt.outcome, before ? 'native_settled_error' : 'rejected_before_effect');
      assert.equal(h.mutations.length, before); assert.equal(h.row().activeContact, false); secretCalls(h);
    } finally { h.cleanup(); }
  }
});

test('unconfirmed completion of any protected effect retains in_flight without retry or global cleanup', async () => {
  for (const replace of [true, false]) {
    const total = replace ? 5 : 4;
    for (let completed = 1; completed <= total; completed++) {
      const h = await harness('previous', true);
      try {
        h.command.protectedInput = true; h.command.params.text = 'Ab'; h.command.params.replace = replace;
        h.hook((phase, call) => {
          if (phase === 'after' && effects.includes(call.api) && h.mutations.length === completed) throw new Error('private-sdk-message');
        });
        await assert.rejects(h.run(), /native dispatch completion unconfirmed/);
        assert.equal(h.row().outcome, 'in_flight'); assert.equal(h.row().activeContact, true);
        assert.equal(h.mutations.length, completed); assert.equal(h.executor.busy, true);
        const calls = secretCalls(h);
        assert.equal(h.calls.at(-1), calls.at(-1));
        assert.equal(h.calls.some(call => call.api === 'BackendObjectsCleaner'), false);
        assert.equal(h.transitions().filter(row => row.kind === 'finished').length, 0);
      } finally { h.cleanup(); }
    }
  }
});

test('pure reads after every confirmed protected effect settle accurately without exposing secret data', async () => {
  for (let completed = 1; completed <= 5; completed++) {
    const h = await harness('previous', true);
    try {
      h.command.protectedInput = true; h.command.params.text = 'Ab';
      h.hook((phase, call) => {
        if (phase === 'before' && call.api === 'Component.getAccessibilityId' && h.mutations.length === completed) {
          h.state.apiException = { api: call.api, value: { code: 17000004, message: 'private-sdk-message', text: 'Ab' } };
        }
      });
      const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
      assert.equal(receipt.outcome, 'native_settled_error'); assert.equal(h.mutations.length, completed);
      assert.equal(diagnostic.failedCheck, 'component_id'); assert.equal(diagnostic.sdkCode, '17000004');
      assert.equal(diagnostic.lastCompletedStep, completed === 1 ? 'focus' : completed === 2 ? 'select_all' : completed === 3 ? 'delete' : 'insert');
      assert.equal(diagnostic.step, completed === 1 ? 'select_all' : completed === 2 ? 'delete' : completed === 3 ? 'verify_empty' : completed === 4 ? 'insert' : 'verify_final');
      assert.equal(h.row().activeContact, false); secretCalls(h);
    } finally { h.cleanup(); }
  }
});

test('protected character keys stop on identity, focus, foreground or viewport loss between characters', async () => {
  for (const change of [state => { state.hash = 'private-value'; }, state => { state.window = '8'; },
    state => { state.id++; }, state => { state.focused = false; }, state => { state.componentFocused = false; },
    state => { state.app = 'other-app'; }, state => { state.width++; }, state => { state.rotation++; }]) {
    for (const completed of [3, 4, 5]) {
      const h = await harness('previous', true);
      try {
        h.command.protectedInput = true; h.command.params.text = 'Ab';
        h.hook((phase, call) => { if (phase === 'after' && effects.includes(call.api) && h.mutations.length === completed) change(h.state); });
        const receipt = await h.run(); textDiagnostic(h, receipt);
        assert.equal(receipt.outcome, 'native_settled_error'); assert.equal(h.mutations.length, completed);
        assert.equal(h.row().activeContact, false); secretCalls(h);
      } finally { h.cleanup(); }
    }
  }
});

test('protected replacement requires a real empty readback and rechecks empty before the first character', async () => {
  for (const failure of ['selection', 'delete', 'before-insert']) {
    const h = await harness('previous', true);
    try {
      h.command.protectedInput = true; h.command.params.text = 'Ab'; let reads = 0;
      h.hook((phase, call) => {
        if (phase === 'after' && call.api === effects[1] && h.mutations.length === 2 && failure === 'selection') h.state.selected = false;
        if (phase === 'after' && call.api === effects[2] && h.mutations.length === 3 && failure === 'delete') h.state.text = 'private-value';
        if (phase === 'before' && call.api === 'layout' && h.mutations.length === 3 && failure === 'before-insert' && ++reads === 3) h.state.text = 'private-value';
      });
      const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
      assert.equal(receipt.outcome, 'native_settled_error'); assert.equal(h.mutations.length, 3);
      assert.equal(diagnostic.failedCheck, failure === 'before-insert' ? 'required_value' : 'readback_value');
      assert.equal(h.row().activeContact, false); secretCalls(h);
    } finally { h.cleanup(); }
  }
});

test('a protected key completion whose progress cannot persist must remain unknown', async () => {
  for (let before = 0; before < 5; before++) {
    const h = await harness('previous', true);
    try {
      h.command.protectedInput = true; h.command.params.text = 'Ab';
      const progress = h.journal.progress.bind(h.journal); let count = 0;
      h.journal.progress = (...args) => { if (count++ === before) throw new Error('private-sdk-message'); return progress(...args); };
      await assert.rejects(h.run(), /native dispatch completion unconfirmed/);
      assert.equal(h.row().outcome, 'in_flight'); assert.equal(h.row().activeContact, true);
      assert.equal(h.mutations.length, before + 1);
      assert.equal(h.calls.some(call => call.api === 'BackendObjectsCleaner'), false); secretCalls(h);
    } finally { h.cleanup(); }
  }
});

test('fractional capture coordinates project to in-bounds UiTest pixels before dispatch', async () => {
  for (const operation of ['tap', 'swipe', 'gesture', 'drag']) {
    const h = await harness();
    try {
      h.command.operation = operation;
      h.command.params = operation === 'tap' ? { app, x: 399.99, y: 799.99 } :
        { app, from: [399.99, 799.99], to: [0.01, 100.75], durationMs: 800 };
      const original = JSON.stringify(h.command.params);
      const result = await h.run();
      assert.equal(result.outcome, 'native_settled_ok', operation);
      const api = 'Driver.' + (operation === 'tap' ? 'click' : operation === 'drag' ? 'drag' : 'swipe');
      const calls = h.calls.filter(call => call.api === api);
      assert.equal(calls.length, 1);
      assert.deepEqual(calls[0].args, operation === 'tap' ? [399, 799] :
        [399, 799, 0, 100, Math.round(Math.hypot(399, 699) * 1000 / 800)]);
      assert.equal(JSON.stringify(h.command.params), original, 'projection must not rewrite the admitted payload');
      assert.equal(h.row().activeContact, false);
      assert.equal(h.transitions().filter(row => row.kind === 'finished').length, 1);
    } finally { h.cleanup(); }
  }
});

test('out-of-capture gesture coordinates reject before UiTest input', async () => {
  for (const coordinate of [-0.01, 400, Infinity, NaN]) {
    const h = await harness();
    try {
      h.command.operation = 'swipe';
      h.command.params = { app, from: [coordinate, 100], to: [20, 100] };
      assert.equal((await h.run()).outcome, 'rejected_before_effect');
      assert.equal(h.calls.some(call => call.api === 'Driver.swipe'), false);
      assert.equal(h.transitions().some(row => row.kind === 'dispatch'), false);
    } finally { h.cleanup(); }
  }
});

test('Stop in the dispatch fence suppresses each next effect', async () => {
  for (let step = 0; step < effects.length; step++) {
    const h = await harness();
    try {
      const dispatch = h.journal.dispatch.bind(h.journal); let number = 0;
      h.journal.dispatch = (...args) => { if (number++ === step) h.stop(); return dispatch(...args); };
      assert.equal((await h.run()).outcome, step === 0 ? 'rejected_before_effect' : 'native_settled_error');
      assert.deepEqual(h.mutations, effects.slice(0, step));
      assert.equal(h.row().activeContact, false);
    } finally { h.cleanup(); }
  }
});

test('Stop during each awaited effect preserves confirmed completion and suppresses later effects', async () => {
  for (let step = 0; step < effects.length; step++) {
    const h = await harness();
    try {
      h.hook((phase, call) => { if (phase === 'after' && call.api === effects[step]) h.stop(); });
      assert.equal((await h.run()).outcome, 'native_settled_error');
      assert.deepEqual(h.mutations, effects.slice(0, step + 1));
      assert.equal(h.row().activeContact, false);
    } finally { h.cleanup(); }
  }
});

test('unconfirmed completion of any mutation leaves the same input in flight without cleanup or retry', async () => {
  for (let step = 0; step < effects.length; step++) {
    const h = await harness();
    try {
      h.hook((phase, call) => { if (phase === 'after' && call.api === effects[step]) throw new Error('lost mutation response'); });
      await assert.rejects(h.run(), /native dispatch completion unconfirmed/);
      assert.equal(h.row().outcome, 'in_flight'); assert.equal(h.row().activeContact, true);
      assert.deepEqual(h.mutations, effects.slice(0, step + 1));
      assert.equal(h.calls.filter(call => call.api === effects[step]).length, 1);
      assert.equal(h.calls.some(call => call.api === 'BackendObjectsCleaner'), false);
      assert.equal(h.executor.busy, true);
      const failed = h.calls.findIndex(call => call.api === effects[step]);
      assert.equal(h.calls.slice(failed + 1).some(call => call.api === 'Driver.findComponents'), false,
        'an unconfirmed mutation must not acquire a replacement handle');
    } finally { h.cleanup(); }
  }
});

test('arbitrary SDK rejection values preserve unknown dispatch without retaining private causes', async () => {
  for (const rejection of [{ code: 1, message: 'private-sdk-value' }, 'private-sdk-value', 42, undefined, null]) {
    for (let step = 0; step < effects.length; step++) {
      const h = await harness();
      try {
        h.hook((phase, call) => { if (phase === 'after' && call.api === effects[step]) throw rejection; });
        await assert.rejects(h.run(), error => {
          assert.equal(error instanceof Error, true);
          assert.equal(error.message, 'native dispatch completion unconfirmed');
          assert.equal(error.cause, undefined);
          assert.equal(JSON.stringify(error).includes('private-sdk-value'), false);
          return true;
        });
        assert.equal(h.row().outcome, 'in_flight'); assert.equal(h.row().activeContact, true);
        assert.deepEqual(h.mutations, effects.slice(0, step + 1));
        assert.equal(h.calls.filter(call => call.api === effects[step]).length, 1);
        assert.equal(h.calls.some(call => call.api === 'BackendObjectsCleaner'), false);
        assert.equal(h.transitions().some(row => row.kind === 'finished'), false);
        assert.equal(h.executor.busy, true);
      } finally { h.cleanup(); }
    }
  }
});

test('pure reads fail at every guard and readback with accurate terminal outcomes', async () => {
  for (const [completed, visit, step, last] of [[0, 3, 'focus', 'none'], [1, 1, 'select_all', 'focus'],
    [2, 1, 'delete', 'select_all'], [3, 1, 'verify_empty', 'delete'],
    [3, 3, 'insert', 'verify_empty'], [4, 1, 'verify_final', 'insert']]) {
    const h = await harness();
    try {
      let failed = false, reads = 0;
      h.hook((phase, call) => {
        if (!failed && phase === 'before' && call.api === 'layout' && h.mutations.length === completed) {
          if (++reads < visit) return;
          failed = true; throw new Error('pure layout read unavailable');
        }
      });
      const result = await h.run();
      assert.equal(result.outcome, completed === 0 ? 'rejected_before_effect' : 'native_settled_error');
      const diagnostic = textDiagnostic(h, result);
      assert.equal(diagnostic.step, step); assert.equal(diagnostic.lastCompletedStep, last);
      assert.equal(diagnostic.failedCheck, 'layout'); assert.equal(diagnostic.readAPI, 'layout');
      assert.equal(diagnostic.reason, 'read_failed'); assert.equal(diagnostic.identity, 'unknown');
      assert.equal(failed, true); assert.deepEqual(h.mutations, effects.slice(0, completed));
      assert.equal(h.row().activeContact, false); assert.equal(h.executor.busy, false);
    } finally { h.cleanup(); }
  }
});

test('target or context changes before the first effect reject without any mutation', async () => {
  for (const change of [state => { state.hash += '-other'; }, state => { state.handleId++; },
    state => { state.app = 'other.app'; }, state => { state.width++; }, state => { state.rotation = 1; }]) {
    const h = await harness();
    try {
      change(h.state);
      assert.equal((await h.run()).outcome, 'rejected_before_effect');
      assert.deepEqual(h.mutations, []); assert.equal(h.row().activeContact, false);
    } finally { h.cleanup(); }
  }
});

test('identity, focus, app and viewport loss before every later step suppress subsequent input', async () => {
  const changes = [
    state => { state.id++; }, state => { state.hash += '-other'; }, state => { state.window = '8'; },
    state => { state.handleId++; }, state => { state.app = 'other.app'; }, state => { state.width++; },
    state => { state.height++; }, state => { state.rotation = 1; }, state => { state.focused = false; },
    state => { state.enabled = false; }, state => { state.bounds = '[20,100][20,160]'; }
  ];
  for (let completed = 1; completed <= effects.length; completed++) {
    for (const change of changes) {
      const h = await harness();
      try {
        h.hook((phase, call) => { if (phase === 'after' && call.api === effects[completed - 1]) change(h.state); });
        assert.equal((await h.run()).outcome, 'native_settled_error');
        assert.deepEqual(h.mutations, effects.slice(0, completed));
        assert.equal(h.row().activeContact, false);
      } finally { h.cleanup(); }
    }
  }
});

test('failed selection, deletion or concurrent edit stops before insertion', async () => {
  for (const condition of ['selection', 'delete', 'changed-before-insert']) {
    const h = await harness();
    try {
      let clearedReads = 0;
      h.hook((phase, call) => {
        if (condition === 'changed-before-insert' && phase === 'before' && call.api === 'layout' && h.mutations.length === 3 && ++clearedReads === 3) h.state.text = 'concurrent edit';
        if (phase !== 'after') return;
        if (condition === 'selection' && call.api === effects[1]) h.state.selected = false;
        if (condition === 'delete' && call.api === effects[2]) h.state.text = 'not empty';
      });
      const result = await h.run();
      assert.equal(result.outcome, 'native_settled_error', condition);
      assert.equal(h.mutations.includes('Driver.inputText'), false);
      assert.equal(h.row().activeContact, false);
    } finally { h.cleanup(); }
  }
});

test('append also retains unknown or failed states without selection or replacement effects', async () => {
  for (const condition of ['lost-focus', 'lost-insert', 'read-after-focus', 'read-after-insert', 'stop-after-focus']) {
    const h = await harness();
    try {
      h.command.params.replace = false;
      h.hook((phase, call) => {
        if (phase === 'after' && call.api === 'Component.click') {
          if (condition === 'lost-focus') throw new Error('lost focus response');
          if (condition === 'stop-after-focus') h.stop();
        }
        if (phase === 'after' && call.api === 'Driver.inputText' && condition === 'lost-insert') throw new Error('lost insert response');
        if (phase === 'before' && call.api === 'layout' &&
          ((h.mutations.length === 1 && condition === 'read-after-focus') ||
           (h.mutations.length === 2 && condition === 'read-after-insert'))) throw new Error('pure read unavailable');
      });
      if (condition.startsWith('lost-')) {
        await assert.rejects(h.run(), /native dispatch completion unconfirmed/);
        assert.equal(h.row().outcome, 'in_flight'); assert.equal(h.row().activeContact, true);
      } else {
        assert.equal((await h.run()).outcome, 'native_settled_error'); assert.equal(h.row().activeContact, false);
      }
      assert.equal(h.mutations.includes('Driver.triggerCombineKeys'), false);
      assert.equal(h.mutations.includes('Driver.triggerKey'), false);
      assert.equal(h.state.text.startsWith(oldText), true);
    } finally { h.cleanup(); }
  }
});

test('failure to persist completion progress cannot settle an input', async () => {
  for (let step = 0; step < effects.length; step++) {
    const h = await harness();
    try {
      const progress = h.journal.progress.bind(h.journal); let number = 0;
      h.journal.progress = (...args) => { if (number++ === step) throw new Error('progress persistence unconfirmed'); return progress(...args); };
      await assert.rejects(h.run(), /native dispatch completion unconfirmed/);
      assert.equal(h.row().outcome, 'in_flight'); assert.equal(h.row().activeContact, true);
      assert.deepEqual(h.mutations, effects.slice(0, step + 1));
    } finally { h.cleanup(); }
  }
});

function textDiagnostic(h, receipt) {
  assert.equal(h.row().terminalBasis, receipt.terminalBasis, 'diagnostic must survive the real durable journal');
  assert.equal(h.transitions().find(row => row.kind === 'finished').receipt.terminalBasis, receipt.terminalBasis);
  const [basis, ...fields] = receipt.terminalBasis.split(' ');
  const diagnostic = { basis, ...Object.fromEntries(fields.map(field => field.split('='))) };
  assert.ok(receipt.terminalBasis.length < 1600, 'fixed diagnostic has a bounded wire size');
  for (const value of [oldText, newText, app, 'demo-text', 'native-text-hash', 'private-sdk-message', 'private-value']) {
    assert.equal(receipt.terminalBasis.includes(value), false, 'no App data or raw failure cause in the receipt');
  }
  assert.doesNotMatch(receipt.terminalBasis, /(?:textLength|textHash|windowId|hashcode|message|stack)=/);
  return diagnostic;
}

test('text guard uses one stage-local lookup and two layout reads in the exact successful SDK order', async () => {
  const h = await harness();
  try {
    assert.equal((await h.run()).outcome, 'native_settled_ok');
    const guard = ['On.accessibilityId', 'On.inWindow', 'Driver.findComponents', 'layout',
      'Component.getAccessibilityId', 'Component.getId', 'Component.getType',
      'Component.isEnabled', 'Component.getText', 'layout', 'Driver.findWindow', 'Driver.getDisplaySize',
      'Driver.getDisplayRotation', 'UiWindow.getBundleName'];
    const focused = [...guard, 'Component.isFocused'];
    assert.deepEqual(h.calls.map(call => call.api), [
      'Driver.findWindow', 'UiWindow.getBundleName', 'Driver.getDisplaySize',
      'layout', 'On.accessibilityId', 'On.inWindow', 'Driver.findComponents', 'Component.getAccessibilityId', 'Component.getId',
      'Component.getType', 'Component.getText', 'Component.isEnabled', 'Component.isClickable',
      'Component.isScrollable', 'Component.isSelected', 'Component.isFocused', 'layout',
      ...guard, effects[0], ...focused, effects[1], ...focused, effects[2],
      ...focused, ...focused, effects[3], ...focused, 'BackendObjectsCleaner'
    ]);
  } finally { h.cleanup(); }
});

test('each logical guard identifies its first failed check and leaves later facts unread', async () => {
  const changes = [
    ['identity', state => { state.hash = 'private-value'; }, 'tree_id'],
    ['tree_id', state => { state.treeKey = 'private-value'; }, 'tree_type'],
    ['tree_type', state => { state.treeType = 'TextArea'; }, 'editable'],
    ['tree_enabled', state => { state.enabled = false; }, 'visible'],
    ['visible', state => { state.visible = false; }, 'component_id'],
    ['component_id', state => { state.handleId++; }, 'component_key'],
    ['component_key', state => { state.key = 'private-value'; }, 'component_type'],
    ['component_type', state => { state.type = 'private-value'; }, 'component_enabled'],
    ['component_enabled', state => { state.componentEnabled = false; }, 'value_type'],
    ['value_type', state => { state.componentText = 42; }, 'tree_value'],
    ['tree_value', state => { state.treeText = 'private-value'; }, 'bounds_width'],
    ['bounds_width', state => { state.bounds = '[20,100][20,160]'; }, 'bounds_height'],
    ['bounds_height', state => { state.bounds = '[20,100][380,100]'; }, 'foreground'],
    ['foreground', state => { state.app = 'private-value'; }, 'width'],
    ['width', state => { state.width++; }, 'height'],
    ['height', state => { state.height++; }, 'rotation'],
    ['rotation', state => { state.rotation = 1; }, 'tree_focus'],
    ['tree_focus', state => { state.focused = false; }, 'component_focus'],
    ['component_focus', state => { state.componentFocused = false; }, 'required_value']
  ];
  for (const [check, change, unread] of changes) {
    const h = await harness();
    try {
      h.hook((phase, call) => { if (phase === 'after' && call.api === effects[0]) change(h.state); });
      const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
      assert.equal(receipt.outcome, 'native_settled_error', check);
      assert.equal(diagnostic.step, 'select_all'); assert.equal(diagnostic.lastCompletedStep, 'focus');
      assert.equal(diagnostic.failedCheck, check); assert.equal(diagnostic.reason, 'check_failed');
      assert.equal(diagnostic.readAPI, 'none'); assert.equal(diagnostic[check], 'false');
      assert.equal(diagnostic[unread], 'unknown'); assert.equal(diagnostic.sdkCode, undefined);
      assert.deepEqual(h.mutations, [effects[0]]);
      if (check === 'tree_focus') assert.equal(h.calls.filter(call => call.api === 'Component.isFocused').length, 1,
        'tree focus failure must not add a component focus read beyond the original lookup');
    } finally { h.cleanup(); }
  }
});

test('every SDK guard read reports its exact API and sanitized numeric exception code', async () => {
  const reads = [
    ['Component.getAccessibilityId', 'component_id', 'component_get_accessibility_id'],
    ['Component.getId', 'component_key', 'component_get_id'],
    ['Component.getType', 'component_type', 'component_get_type'],
    ['Component.isEnabled', 'component_enabled', 'component_is_enabled'],
    ['Component.getText', 'value_type', 'component_get_text'],
    ['Driver.findWindow', 'window', 'driver_find_window'],
    ['Driver.getDisplaySize', 'display_size', 'driver_get_display_size'],
    ['Driver.getDisplayRotation', 'rotation', 'driver_get_display_rotation'],
    ['UiWindow.getBundleName', 'foreground', 'window_get_bundle_name'],
    ['Component.isFocused', 'component_focus', 'component_is_focused']
  ];
  for (const [api, check, readAPI] of reads) {
    const h = await harness();
    try {
      h.hook((phase, call) => {
        if (phase === 'after' && call.api === effects[0]) h.state.apiException = {
          api, value: { code: 17000003, message: 'private-sdk-message', text: oldText, app }
        };
      });
      const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
      assert.equal(receipt.outcome, 'native_settled_error');
      assert.equal(diagnostic.step, 'select_all'); assert.equal(diagnostic.lastCompletedStep, 'focus');
      assert.equal(diagnostic.failedCheck, check); assert.equal(diagnostic.readAPI, readAPI);
      assert.equal(diagnostic.reason, 'read_failed'); assert.equal(diagnostic.sdkCode, '17000003');
      if (check in diagnostic) assert.equal(diagnostic[check], 'unknown');
      assert.deepEqual(h.mutations, [effects[0]]);
    } finally { h.cleanup(); }
  }
});

test('invalid SDK codes, private rejection values and throwing accessors cannot alter read settlement', async () => {
  const throwing = Object.defineProperty(new Error('private-sdk-message'), 'code', { get() { throw new Error('private-value'); } });
  for (const code of [-2147483648, 2147483647, 0, -1, NaN, Infinity, 1.5, 2147483648, -2147483649, '7', undefined]) {
    const h = await harness();
    try {
      h.hook((phase, call) => {
        if (phase === 'before' && call.api === 'layout' && h.mutations.length === 1) throw { code, message: 'private-sdk-message', text: oldText };
      });
      const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
      assert.equal(receipt.outcome, 'native_settled_error');
      assert.equal(diagnostic.sdkCode, Number.isInteger(code) && code >= -2147483648 && code <= 2147483647 ? String(code) : undefined);
      assert.deepEqual(h.mutations, [effects[0]]);
    } finally { h.cleanup(); }
  }
  for (const rejection of [throwing, 'private-sdk-message', null, undefined, 42]) {
    const h = await harness();
    try {
      h.hook((phase, call) => {
        if (phase === 'before' && call.api === 'layout' && h.mutations.length === 1) throw rejection;
      });
      const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
      assert.equal(receipt.outcome, 'native_settled_error'); assert.equal(diagnostic.sdkCode, undefined);
      assert.deepEqual(h.mutations, [effects[0]]);
    } finally { h.cleanup(); }
  }
});

test('clear precondition mismatch, epoch loss and dispatch fencing retain their exact logical stage and previous completion', async () => {
  for (const which of ['verify_empty', 'insert', 'epoch', 'dispatch_fence']) {
    const h = await harness();
    try {
      let read = 0;
      h.hook((phase, call) => {
        if (phase === 'after' && call.api === effects[0] && which === 'epoch') h.stop();
        if (phase === 'after' && call.api === effects[2] && which === 'verify_empty') h.state.text = 'private-value';
        if (phase === 'before' && call.api === 'layout' && h.mutations.length === 3 && which === 'insert' && ++read === 3) h.state.text = 'private-value';
      });
      if (which === 'dispatch_fence') {
        const dispatch = h.journal.dispatch.bind(h.journal); let number = 0;
        h.journal.dispatch = (...args) => { if (number++ === 1) h.stop(); return dispatch(...args); };
      }
      const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
      assert.equal(receipt.outcome, 'native_settled_error');
      assert.equal(diagnostic.step, which === 'dispatch_fence' || which === 'epoch' ? 'select_all' : which);
      assert.equal(diagnostic.lastCompletedStep, { verify_empty: 'delete', insert: 'verify_empty', verify_final: 'insert', epoch: 'focus', dispatch_fence: 'focus' }[which]);
      assert.equal(diagnostic.failedCheck, { verify_empty: 'readback_value', insert: 'required_value', verify_final: 'readback_value', epoch: 'epoch', dispatch_fence: 'dispatch_fence' }[which]);
      assert.equal(diagnostic.readAPI, which === 'dispatch_fence' ? 'journal_dispatch' : 'none');
      if (which === 'epoch') { assert.equal(diagnostic.epoch, 'false'); assert.equal(diagnostic.identity, 'unknown'); }
      assert.equal(h.row().activeContact, false);
    } finally { h.cleanup(); }
  }
});

const rebindingStages = [
  { completed: 0, lookup: 2, postLayout: 4, step: 'focus', last: 'none' },
  { completed: 1, lookup: 1, postLayout: 2, step: 'select_all', last: 'focus' },
  { completed: 2, lookup: 1, postLayout: 2, step: 'delete', last: 'select_all' },
  { completed: 3, lookup: 1, postLayout: 2, step: 'verify_empty', last: 'delete' },
  { completed: 3, lookup: 2, postLayout: 4, step: 'insert', last: 'verify_empty' },
  { completed: 4, lookup: 1, postLayout: 2, step: 'verify_final', last: 'insert' }
];

test('selection and every other completed mutation may invalidate old handles without changing the captured target', async () => {
  for (const invalidation of [new Set([effects[1]]), new Set(effects)]) {
    const h = await harness();
    try {
      h.state.invalidateAfter = invalidation;
      const original = structuredClone(h.executor.frames[0].identities);
      h.hook((phase, call) => {
        if (phase === 'before' && call.api.startsWith('Component.')) {
          const bound = h.bindings.find(binding => binding.ref === call.caller);
          assert.equal(bound.generation, h.state.generation, 'no getter or effect may reuse a stale Component');
        }
      });
      assert.equal((await h.run()).outcome, 'native_settled_ok');
      assert.deepEqual(h.mutations, effects);
      assert.deepEqual(h.executor.frames[0].identities, original);
      assert.equal(h.bindings.length, 7); assert.equal(new Set(h.bindings.map(binding => binding.ref)).size, 7);
      assert.notEqual(h.calls.find(call => call.api === 'Component.click').caller, h.bindings[0].ref,
        'the strict admission handle must not escape into the first stage');
      assert.equal(h.calls.filter(call => call.api === 'BackendObjectsCleaner').length, 1);
      assert.equal(h.calls.at(-1).api, 'BackendObjectsCleaner');
      assert.equal(h.bindings.every(binding => h.cleaned.includes(binding.ref)), true);
      assert.equal(h.transitions().filter(row => row.kind === 'admitted').length, 1);
      assert.equal(h.transitions().filter(row => row.kind === 'progress' && row.receipt.activeContact === false).length, 4);
    } finally { h.cleanup(); }
  }
});

test('a fresh handle can still report 17000004 before delete and settles without retrying the lookup or effect', async () => {
  const h = await harness();
  try {
    h.hook((phase, call) => {
      if (phase === 'before' && call.api === 'Component.getAccessibilityId' && h.mutations.length === 2) {
        h.state.apiException = { api: call.api, value: { code: 17000004, message: 'private-sdk-message' } };
      }
    });
    const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
    assert.equal(receipt.outcome, 'native_settled_error');
    assert.equal(diagnostic.step, 'delete'); assert.equal(diagnostic.lastCompletedStep, 'select_all');
    assert.equal(diagnostic.failedCheck, 'component_id'); assert.equal(diagnostic.sdkCode, '17000004');
    assert.equal(diagnostic.identity, 'true'); assert.equal(diagnostic.component_unique, 'true');
    assert.equal(diagnostic.binding_identity, 'unknown');
    assert.deepEqual(h.mutations, effects.slice(0, 2));
    assert.equal(h.calls.filter(call => call.api === 'Driver.findComponents').length, 4);
    assert.equal(h.calls.filter(call => call.api === 'Component.getAccessibilityId' && call.caller === h.bindings.at(-1).ref).length, 1);
    assert.equal(h.row().activeContact, false);
  } finally { h.cleanup(); }
});

test('the same accessibility ID with a different hash or window is rejected after lookup without rebasing the capture', async () => {
  for (const field of ['hash', 'window']) {
    const h = await harness();
    try {
      const original = structuredClone(h.executor.frames[0].identities);
      h.hook((phase, call) => {
        if (phase === 'after' && call.api === 'Component.getText' && h.mutations.length === 2) h.state[field] = field === 'window' ? '8' : 'private-value';
      });
      const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
      assert.equal(receipt.outcome, 'native_settled_error'); assert.equal(diagnostic.step, 'delete');
      assert.equal(diagnostic.failedCheck, 'binding_identity');
      assert.deepEqual(h.mutations, effects.slice(0, 2));
      assert.deepEqual(h.executor.frames[0].identities, original);
      assert.equal(h.calls.filter(call => call.api === 'Driver.findComponents').length, 4);
    } finally { h.cleanup(); }
  }
});

test('duplicate captured tuples and reused accessibility IDs fail before or after the single lookup', async () => {
  for (const when of ['before', 'after']) {
    for (const duplicate of ['tuple', 'accessibility']) {
      const h = await harness();
      try {
        h.hook((phase, call) => {
          if (phase === 'after' && ((when === 'before' && call.api === effects[1]) ||
              (when === 'after' && call.api === 'Component.getText' && h.mutations.length === 2))) {
            h.state.extraNodes = [duplicate === 'tuple' ? {} : { hashcode: 'private-value', hostWindowId: '8' }];
          }
        });
        const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
        assert.equal(receipt.outcome, 'native_settled_error'); assert.equal(diagnostic.step, 'delete');
        assert.equal(diagnostic.failedCheck, when === 'before' ?
          (duplicate === 'tuple' ? 'identity' : 'accessibility_unique') :
          (duplicate === 'tuple' ? 'binding_identity' : 'binding_accessibility_unique'));
        assert.deepEqual(h.mutations, effects.slice(0, 2));
        assert.equal(h.calls.filter(call => call.api === 'Driver.findComponents').length, 4);
      } finally { h.cleanup(); }
    }
  }
});

test('selector construction and lookup read failures at all six stages preserve completion and sanitized diagnostics', async () => {
  for (const api of ['On.accessibilityId', 'On.inWindow', 'Driver.findComponents']) {
    for (const stage of rebindingStages) {
      const h = await harness();
      try {
        let reads = 0;
        h.hook((phase, call) => {
          if (phase === 'before' && call.api === api && h.mutations.length === stage.completed && ++reads === stage.lookup) {
            h.state.apiException = { api, value: { code: 17000004, message: 'private-sdk-message', text: oldText } };
          }
        });
        const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
        assert.equal(receipt.outcome, stage.completed === 0 ? 'rejected_before_effect' : 'native_settled_error');
        assert.equal(diagnostic.step, stage.step); assert.equal(diagnostic.lastCompletedStep, stage.last);
        assert.equal(diagnostic.failedCheck, 'component_lookup'); assert.equal(diagnostic.readAPI, 'native_find_components');
        assert.equal(diagnostic.sdkCode, '17000004'); assert.equal(diagnostic.component_unique, 'unknown');
        assert.equal(diagnostic.lookupAPI, ({'On.accessibilityId':'selector_create','On.inWindow':'application_filter','Driver.findComponents':'driver_find_components'})[api]);
        assert.equal(reads, stage.lookup, 'failed lookup must not be retried');
        assert.deepEqual(h.mutations, effects.slice(0, stage.completed)); assert.equal(h.row().activeContact, false);
      } finally { h.cleanup(); }
    }
  }
});

test('zero or multiple SDK candidates reject each stage without choosing another component', async () => {
  for (const count of [0, 2]) {
    for (const stage of rebindingStages) {
      const h = await harness();
      try {
        let lookups = 0;
        h.hook((phase, call) => {
          if (phase === 'before' && call.api === 'Driver.findComponents' && h.mutations.length === stage.completed && ++lookups === stage.lookup) h.state.componentCount = count;
        });
        const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
        assert.equal(receipt.outcome, stage.completed === 0 ? 'rejected_before_effect' : 'native_settled_error');
        assert.equal(diagnostic.step, stage.step); assert.equal(diagnostic.lastCompletedStep, stage.last);
        assert.equal(diagnostic.failedCheck, 'component_unique'); assert.equal(diagnostic.component_unique, 'false');
        assert.deepEqual(h.mutations, effects.slice(0, stage.completed));
        assert.equal(lookups, stage.lookup); assert.equal(h.row().activeContact, false);
      } finally { h.cleanup(); }
    }
  }
});

test('a failed second layout read at every stage cannot erase a confirmed mutation or claim a verified binding', async () => {
  for (const stage of rebindingStages) {
    const h = await harness();
    try {
      let layouts = 0;
      h.hook((phase, call) => {
        if (phase === 'before' && call.api === 'layout' && h.mutations.length === stage.completed && ++layouts === stage.postLayout) throw new Error('private-sdk-message');
      });
      const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
      assert.equal(receipt.outcome, stage.completed === 0 ? 'rejected_before_effect' : 'native_settled_error');
      assert.equal(diagnostic.step, stage.step); assert.equal(diagnostic.lastCompletedStep, stage.last);
      assert.equal(diagnostic.failedCheck, 'binding_layout'); assert.equal(diagnostic.readAPI, 'layout');
      assert.equal(diagnostic.identity, 'true'); assert.equal(diagnostic.component_unique, 'true');
      assert.equal(diagnostic.binding_identity, 'unknown');
      assert.deepEqual(h.mutations, effects.slice(0, stage.completed)); assert.equal(h.row().activeContact, false);
    } finally { h.cleanup(); }
  }
});

test('lookup bookends reject concurrent changes to target facts, value and focus', async () => {
  for (const [check, change] of [
    ['tree_id', state => { state.treeKey = 'private-value'; }],
    ['tree_type', state => { state.treeType = 'TextArea'; }],
    ['tree_enabled', state => { state.enabled = false; }],
    ['visible', state => { state.visible = false; }],
    ['binding_value', state => { state.text = 'private-value'; }],
    ['binding_focus', state => { state.focused = false; }]
  ]) {
    const h = await harness();
    try {
      h.hook((phase, call) => {
        if (phase === 'after' && call.api === 'Component.getText' && h.mutations.length === 2) change(h.state);
      });
      const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
      assert.equal(receipt.outcome, 'native_settled_error'); assert.equal(diagnostic.step, 'delete');
      assert.equal(diagnostic.failedCheck, check); assert.equal(diagnostic[check], 'false');
      assert.deepEqual(h.mutations, effects.slice(0, 2)); assert.equal(h.row().activeContact, false);
    } finally { h.cleanup(); }
  }
});

test('Stop while acquiring or verifying a new component suppresses the next effect at every stage', async () => {
  for (const api of ['On.accessibilityId', 'On.inWindow', 'Driver.findComponents', 'layout']) {
    for (const stage of rebindingStages) {
      const h = await harness();
      try {
        let visits = 0;
        const targetVisit = api === 'layout' ? stage.postLayout : stage.lookup;
        h.hook((phase, call) => {
          if (phase === 'after' && call.api === api && h.mutations.length === stage.completed && ++visits === targetVisit) h.stop();
        });
        const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
        assert.equal(receipt.outcome, stage.completed === 0 ? 'rejected_before_effect' : 'native_settled_error');
        assert.equal(diagnostic.step, stage.step); assert.equal(diagnostic.lastCompletedStep, stage.last);
        assert.equal(diagnostic.failedCheck, 'epoch'); assert.equal(diagnostic.epoch, 'false');
        assert.deepEqual(h.mutations, effects.slice(0, stage.completed)); assert.equal(h.row().activeContact, false);
      } finally { h.cleanup(); }
    }
  }
});

test('the original captured facts must still pass strict admission before any stage-local lookup', async () => {
  const h = await harness();
  try {
    h.state.text = 'private-value';
    const receipt = await h.run();
    assert.equal(receipt.outcome, 'rejected_before_effect'); assert.deepEqual(h.mutations, []);
    assert.equal(h.calls.filter(call => call.api === 'Driver.findComponents').length, 0);
    assert.equal(h.row().activeContact, false);
  } finally { h.cleanup(); }
});

test('SDK lookup settles geometry before the first stage tree, without resampling or shortened transport', async () => {
  for (const mode of ['replace', 'clear', 'append', 'protected-append']) {
    const secret = mode.startsWith('protected');
    const h = await harness(oldText, secret);
    try {
      h.command.protectedInput = secret;
      h.command.params.replace = mode === 'replace' || mode === 'clear';
      h.command.params.text = mode === 'clear' ? '' : secret ? 'Aa!' : newText;
      h.hook((phase, call) => {
        if (phase === 'after' && call.api === 'Driver.findComponents' && h.mutations.length === 1) {
          h.state.bounds = '[40,100][380,160]';
          // The official SDK may spend up to 3s waiting before reading its tree.
          h.time.advance(3500);
        }
      });
      assert.equal((await h.run()).outcome, 'native_settled_ok', mode);
      assert.equal(h.state.text, mode === 'clear' ? '' : h.command.params.replace ? newText : oldText + h.command.params.text);
      assert.equal(h.calls.some(call => call.api === 'Driver.waitForIdle'), false);
      for (const call of h.calls) {
        assert.equal(call.connectTimeout, 3000); assert.equal(call.readTimeout, 20000);
      }
      assert.equal(h.mutations.filter(api => api === 'Component.click').length, 1);
    } finally { h.cleanup(); }
  }
});

test('identity changes after lookup never cause a read or effect retry', async () => {
  for (const [field, value, check] of [['hash', 'changed', 'binding_identity'], ['window', '8', 'binding_identity']]) {
    const h = await harness();
    try {
      h.hook((phase, call) => {
        if (phase === 'after' && call.api === 'Component.getText' && h.mutations.length === 1) h.state[field] = value;
      });
      const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
      assert.equal(receipt.outcome, 'native_settled_error');
      assert.equal(diagnostic.failedCheck, check); assert.equal(diagnostic.lastCompletedStep, 'focus');
      assert.deepEqual(h.mutations, ['Component.click']);
      assert.equal(h.calls.filter(call => call.api === 'Driver.findComponents').length, 3);
      assert.equal(h.calls.some(call => call.api === 'Driver.waitForIdle'), false);
    } finally { h.cleanup(); }
  }
});

test('coordinate focus and ordinary insertion reject movement between tree bookends before dispatch', async () => {
  for (const stage of rebindingStages.filter(stage => stage.step === 'focus' || stage.step === 'insert')) {
    const h = await harness();
    try {
      let reads = 0;
      h.hook((phase, call) => {
        if (phase === 'after' && call.api === 'Component.getText' && h.mutations.length === stage.completed && ++reads === stage.lookup) {
          h.state.bounds = '[40,100][380,160]';
        }
      });
      const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
      assert.equal(receipt.outcome, stage.completed === 0 ? 'rejected_before_effect' : 'native_settled_error');
      assert.equal(diagnostic.step, stage.step); assert.equal(diagnostic.failedCheck, 'binding_bounds');
      assert.equal(diagnostic.binding_bounds, 'false');
      assert.deepEqual(h.mutations, effects.slice(0, stage.completed));
      assert.equal(h.row().activeContact, false);
    } finally { h.cleanup(); }
  }
});

test('key-only stages and pure readback accept movement of the same focused positive-area target', async () => {
  for (const stage of rebindingStages.filter(stage => !['focus', 'insert'].includes(stage.step))) {
    const h = await harness();
    try {
      let reads = 0;
      h.hook((phase, call) => {
        if (phase === 'after' && call.api === 'Component.getText' && h.mutations.length === stage.completed && ++reads === stage.lookup) {
          h.state.bounds = '[40,100][380,160]';
        }
      });
      assert.equal((await h.run()).outcome, 'native_settled_ok', stage.step);
      assert.equal(h.state.text, newText); assert.deepEqual(h.mutations, effects);
      assert.equal(h.calls.filter(call => call.api === 'Driver.findComponents').length, 7);
      assert.equal(h.row().activeContact, false);
    } finally { h.cleanup(); }
  }
  for (const replace of [true, false]) {
    const h = await harness(oldText, true);
    try {
      h.command.protectedInput = true; h.command.params.text = 'Aa!'; h.command.params.replace = replace;
      h.hook((phase, call) => {
        if (phase === 'after' && call.api === 'Component.getText' && h.mutations.length > 0) {
          h.state.bounds = h.state.bounds === '[20,100][380,160]' ? '[40,100][380,160]' : '[20,100][380,160]';
        }
      });
      assert.equal((await h.run()).outcome, 'native_settled_ok');
      assert.equal(h.state.text, (replace ? '' : oldText) + 'Aa!');
      assert.equal(h.calls.some(call => call.api === 'Driver.inputText'), false);
      assert.equal(h.row().activeContact, false);
    } finally { h.cleanup(); }
  }
});

test('key-only guards retain positive bounds and report unchecked equality as unknown', async () => {
  for (const [bounds, check] of [['[20,100][20,160]', 'bounds_width'], ['[20,100][380,100]', 'bounds_height']]) {
    const h = await harness();
    try {
      h.hook((phase, call) => {
        if (phase === 'after' && call.api === 'Component.getText' && h.mutations.length === 1) h.state.bounds = bounds;
      });
      const diagnostic = textDiagnostic(h, await h.run());
      assert.equal(diagnostic.step, 'select_all'); assert.equal(diagnostic.failedCheck, check);
      assert.equal(diagnostic.binding_bounds, 'unknown'); assert.deepEqual(h.mutations, ['Component.click']);
    } finally { h.cleanup(); }
  }
});

test('Stop between selector, application filter and SDK lookup suppresses subsequent RPC and input', async () => {
  for (const api of ['On.accessibilityId', 'On.inWindow', 'Driver.findComponents']) {
    const h = await harness();
    try {
      h.hook((phase, call) => { if (phase === 'after' && call.api === api && h.mutations.length === 1) h.stop(); });
      const receipt = await h.run(); const diagnostic = textDiagnostic(h, receipt);
      assert.equal(receipt.outcome, 'native_settled_error'); assert.equal(diagnostic.failedCheck, 'epoch');
      assert.deepEqual(h.mutations, ['Component.click']);
      const at = h.calls.findIndex(call => call.api === api && call.caller && h.calls.indexOf(call) > h.calls.findIndex(c => c.api === 'Component.click'));
      assert.ok(at >= 0); assert.deepEqual(h.calls.slice(at + 1).map(call => call.api), ['BackendObjectsCleaner']);
    } finally { h.cleanup(); }
  }
});


test('Escape emits its native key while Back invokes only the navigation primitive', async () => {
  for (const [key, api, args] of [['Escape', 'Driver.triggerKey', [2070]], ['Back', 'Driver.pressBack', []]]) {
    const h = await harness('unchanged');
    try {
      h.command.operation = 'key';
      h.command.params = { app, key };
      const receipt = await h.run();
      assert.equal(receipt.outcome, 'native_settled_ok');
      const dispatched = h.calls.filter(call => effects.includes(call.api) || call.api === 'Driver.pressBack');
      assert.deepEqual(dispatched.map(call => [call.api, call.args]), [[api, args]]);
      assert.deepEqual(h.mutations, [api]);
      assert.equal(h.state.text, 'unchanged');
      assert.equal(h.row().activeContact, false);
      assert.equal(h.transitions().filter(row => row.kind === 'finished').length, 1);
    } finally { h.cleanup(); }
  }
});
