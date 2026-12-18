import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { randomUUID } from 'node:crypto';
import { after } from 'node:test';

const here = path.dirname(fileURLToPath(import.meta.url));
const require = createRequire(path.resolve(here, '../../../worker/package.json'));
const { build } = require('esbuild');
const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'vilox-native-lane-'));
after(() => fs.rmSync(directory, { recursive: true, force: true }));

const env = globalThis.__viloxHarmonyEnv = {
  now: () => performance.now(),
  driver: undefined,
  ax: undefined,
  fs: undefined,
  http: undefined,
  image: undefined,
  delegator: {
    executeShellCommand: async shell => ({ exitCode: 0, stdResult: shell.startsWith('echo ') ? shell.slice(5) + '\n' : '' })
  }
};
installFs();

function installFs({ refuse = undefined } = {}) {
  env.fs = {
    OpenMode: { CREATE: 0o100, TRUNC: 0o1000, READ_WRITE: 2, READ_ONLY: 0 },
    openSync(name, mode) { return { fd: fs.openSync(name, mode === 0 ? 'r' : 'w+') }; },
    closeSync(file) { fs.closeSync(file.fd); },
    statSync: fs.statSync,
    readSync(fd, bytes, options) {
      return fs.readSync(fd, new Uint8Array(bytes), 0, options.length, options.offset);
    },
    unlinkSync(name) {
      if (refuse !== undefined && refuse(name)) { throw new Error('unlink refused'); }
      fs.unlinkSync(name);
    }
  };
  return env.fs;
}

const built = await build({
  stdin: {
    contents: `export { ExecutionSession, ExecutionTask, ExecutionStopped, ExecutionAdmissionFailure } from './ExecutionSession';
export { UiTestLane, UiTestLease, UiTestLaneTimeout } from './UiTestLane';
export { NativeRuntime } from './NativeRuntime';
export { NativeExecutor } from './NativeExecutor';
export { DirectUiTest } from './DirectUiTest';
export { NativeUiTest, NativeReadAbandoned } from './NativeUiTest';
export { MjpegStream } from './MjpegStream';
export { LayoutBasis, LayoutReadPurpose, AccessibilityScope } from './UiTestBackend';
export { NativeObservationFailure, ObservationFailureCode, CaptureStage } from './NativeReadError';`,
    resolveDir: path.resolve(here, '../entry/src/main/ets/native'),
    loader: 'ts'
  },
  bundle: true,
  platform: 'node',
  format: 'esm',
  write: false,
  loader: { '.ets': 'ts' },
  resolveExtensions: ['.ets', '.ts', '.js'],
  plugins: [{
    name: 'harmony-sdk-boundary',
    setup(builder) {
      builder.onResolve({ filter: /^(@ohos\.|@kit\.)/ }, args => ({ path: args.path, namespace: 'sdk' }));
      builder.onLoad({ filter: /.*/, namespace: 'sdk' }, args => ({
        loader: 'js',
        contents: sdkModule(args.path)
      }));
    }
  }]
});

function sdkModule(id) {
  switch (id) {
    case '@ohos.systemDateTime':
      return `export default { TimeType: { STARTUP: 0 }, getUptime: () => globalThis.__viloxHarmonyEnv.now() };`;
    case '@ohos.util':
      return `export default {
        generateRandomUUID: () => ${JSON.stringify(randomUUID())}.replaceAll('-', ''),
        TextEncoder: class { encodeInto(text) { return new TextEncoder().encode(text); } },
        TextDecoder: { create() { return { decodeWithStream(bytes) { return new TextDecoder('utf-8', { fatal: true }).decode(bytes); } }; } },
        Base64Helper: class { encodeToStringSync(bytes) { return Buffer.from(bytes).toString('base64'); } decodeSync(text) { return new Uint8Array(Buffer.from(text, 'base64')); } }
      };`;
    case '@ohos.file.fs':
      return `export default new Proxy({}, { get(_target, key) {
        const value = globalThis.__viloxHarmonyEnv.fs[key];
        return typeof value === 'function' ? value.bind(globalThis.__viloxHarmonyEnv.fs) : value;
      } });`;
    case '@kit.TestKit':
      return `export const Driver = { create: () => globalThis.__viloxHarmonyEnv.driver };
export const UiDriver = { create: () => globalThis.__viloxHarmonyEnv.ax };
export const BY = { id: value => ({ id: value }) };
export const ON = { id: value => ({ kind: 'id', value }), type: value => ({ kind: 'type', value }) };
export const PointerMatrix = { create: (fingers, steps) => ({ fingers, steps, points: [], setPoint(...args) { this.points.push(args); } }) };
export const abilityDelegatorRegistry = { getAbilityDelegator: () => globalThis.__viloxHarmonyEnv.delegator };`;
    case '@ohos.net.http':
      return `const http = {
        RequestMethod: { GET: 0, POST: 1 },
        HttpDataType: { STRING: 0 },
        createHttp() {
          return {
            request(url, options) { return globalThis.__viloxHarmonyEnv.http.request(url, options); },
            destroy() {}
          };
        }
      };
export default http;`;
    case '@ohos.multimodalInput.keyCode':
      return `export default { KeyCode: {
        KEYCODE_HOME: 1, KEYCODE_CTRL_LEFT: 2072, KEYCODE_A: 2017, KEYCODE_V: 2038, KEYCODE_MOVE_END: 2082,
        KEYCODE_DEL: 2055, KEYCODE_ENTER: 2054, KEYCODE_ESCAPE: 2070, KEYCODE_TAB: 2049
      } };`;
    case '@ohos.deviceInfo':
      return `export default { sdkApiVersion: 26 };`;
    case '@ohos.multimedia.image':
      return `export default new Proxy({}, { get(_target, key) {
        return globalThis.__viloxHarmonyEnv.image[key];
      } });`;
    case '@ohos.net.socket':
      return `export default {};`;
    default:
      return `export default {};`;
  }
}

const modulePath = path.join(directory, 'native.mjs');
fs.writeFileSync(modulePath, built.outputFiles[0].text);
export const source = await import(pathToFileURL(modulePath).href);
export { env, installFs };

export const app = 'dev.vilox.demo';
export const preparationId = 'prepare_' + 'a'.repeat(32);
export const config = {
  deviceId: 'device-1',
  preparationId,
  listenHost: '127.0.0.1',
  port: 37191,
  editorPort: 37192
};

export function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
}

export function nativeLayout(state = {}) {
  const value = {
    hash: '7:42',
    id: 'vilox-input',
    text: '',
    bounds: '[20,100][380,160]',
    enabled: true,
    visible: true,
    focused: false,
    ...state
  };
  return {
    attributes: {},
    children: [{
      attributes: {
        bundleName: app,
        accessibilityId: '42',
        hostWindowId: '7',
        hashcode: value.hash,
        id: value.id,
        type: 'Text',
        text: value.text,
        description: '',
        hint: '',
        bounds: value.bounds,
        enabled: String(value.enabled),
        visible: String(value.visible),
        clickable: 'true',
        focused: String(value.focused),
        selected: 'false',
        scrollable: 'false',
        checkable: 'false',
        checked: 'false'
      },
      children: []
    }]
  };
}

export function fakeEditor() {
  return {
    settled: true,
    confirmSettled() { if (!this.settled) { throw new Error('editor capture settlement unconfirmed'); } },
    async read() { return { text: '{}', basis: 'window_local' }; },
    async abilityList() { return ''; },
    async launch() { },
    async type() { }
  };
}

export function fakeBackend() {
  const lane = new source.UiTestLane();
  const hooks = {};
  const events = [];
  let sequence = 0;
  let active = 0;
  let maxActive = 0;
  let cleanupCalls = 0;
  let previewDrops = 0;
  let screenCapCalls = 0;
  const state = { app };
  const record = (name, detail) => {
    events.push({ sequence: ++sequence, name, detail });
  };
  const enter = name => {
    active++;
    if (active > maxActive) { maxActive = active; }
    record(name + ':start');
  };
  const settle = name => {
    active--;
    record(name + ':end');
  };
  // Invoke synchronously so a thrown backend error remains a pre-dispatch
  // throw rather than becoming a rejected promise.
  const call = (name, action) => {
    enter(name);
    let result;
    try {
      result = action();
    } catch (error) {
      active--;
      record(name + ':throw');
      throw error;
    }
    return Promise.resolve(result).then(value => {
      settle(name);
      return value;
    }, error => {
      active--;
      record(name + ':error');
      throw error;
    });
  };

  const sdk = {
    layout(purpose) {
      return call('layout', () => {
        if (hooks.layout !== undefined) { return hooks.layout(purpose); }
        return Promise.resolve({ text: JSON.stringify(nativeLayout(state)), basis: 'merged' });
      });
    },
    screenshot() {
      return call('screenshot', () => {
        if (hooks.screenshot !== undefined) { return hooks.screenshot(); }
        return Promise.resolve(new ArrayBuffer(24));
      });
    },
    screenCap() {
      return call('screenCap', () => {
        if (hooks.screenCap !== undefined) { return hooks.screenCap(); }
        return Promise.resolve(new ArrayBuffer(24));
      });
    },
    click(x, y) {
      return call('click', () => {
        if (hooks.click !== undefined) { return hooks.click(x, y); }
        return Promise.resolve();
      });
    },
    longClick(x, y, durationMs) {
      return call('longClick', () => hooks.longClick ? hooks.longClick(x, y, durationMs) : Promise.resolve());
    },
    doubleClick(x, y) {
      return call('doubleClick', () => hooks.doubleClick ? hooks.doubleClick(x, y) : Promise.resolve());
    },
    pressBack() { return call('pressBack', () => hooks.pressBack ? hooks.pressBack() : Promise.resolve()); },
    pressHome() { return call('pressHome', () => hooks.pressHome ? hooks.pressHome() : Promise.resolve()); },
    triggerKey(code) { return call('triggerKey', () => hooks.triggerKey ? hooks.triggerKey(code) : Promise.resolve()); },
    triggerCombineKeys(first, second) {
      return call('triggerCombineKeys', () => hooks.triggerCombineKeys ? hooks.triggerCombineKeys(first, second) : Promise.resolve());
    },
    swipe(x1, y1, x2, y2, speed) {
      return call('swipe', () => hooks.swipe ? hooks.swipe(x1, y1, x2, y2, speed) : Promise.resolve());
    },
    drag(x1, y1, x2, y2, speed) {
      return call('drag', () => hooks.drag ? hooks.drag(x1, y1, x2, y2, speed) : Promise.resolve());
    },
    inputFocusedText(text, deadline) {
      return call('inputFocusedText', () => hooks.inputFocusedText ? hooks.inputFocusedText(text, deadline) : Promise.resolve());
    },
    pasteFocusedText(text, point) {
      return call('pasteFocusedText', () => hooks.pasteFocusedText ? hooks.pasteFocusedText(text, point) : Promise.resolve());
    }
  };

  class Backend {
    constructor(current) { this.current = current; }
    accessibilityScope() { return 'all_windows'; }
    forObservation(current) { return new Backend(current); }
    checkCurrent() { if (this.current !== undefined) { this.current(); } }
    acquireOperation(deadline) { return lane.acquire(deadline); }
    async cleanup(drain = false) {
      const lease = await lane.acquire();
      try {
        await this.cleanupOwned(drain);
      } finally {
        lease.release();
      }
    }
    async cleanupOwned(drain = false) {
      if (!lane.exclusiveHeld()) { throw new Error('cleanup requires exclusive lane ownership'); }
      const index = ++cleanupCalls;
      record('cleanup:begin', index);
      enter('cleanup');
      try {
        if (hooks.cleanup !== undefined) { await hooks.cleanup(drain, index); }
      } finally {
        active--;
        record('cleanup:end', index);
      }
    }
    async previewScreenshot() {
      const lease = lane.tryPreview();
      if (lease === undefined) {
        previewDrops++;
        record('preview:dropped');
        return undefined;
      }
      screenCapCalls++;
      record('preview:acquired');
      try {
        return await sdk.screenCap();
      } finally {
        lease.release();
        record('preview:released');
      }
    }
    async changeToken() { this.checkCurrent(); return '0'; }
    async waitForChange() { this.checkCurrent(); }
    async layout(purpose) { this.checkCurrent(); return sdk.layout(purpose); }
    async screenshot() { this.checkCurrent(); return sdk.screenshot(); }
    async findWindow(filter) {
      this.checkCurrent();
      if (filter.bundleName !== undefined && filter.bundleName !== state.app) { return null; }
      return {
        getBundleName: () => call('window.getBundleName', () => {
          this.checkCurrent();
          return Promise.resolve(state.app);
        })
      };
    }
    async findComponents() { this.checkCurrent(); return []; }
    async getDisplaySize() { this.checkCurrent(); return { x: 400, y: 800 }; }
    async getDisplayRotation() { this.checkCurrent(); return 0; }
    click(x, y) { this.checkCurrent(); return sdk.click(x, y); }
    longClick(x, y, durationMs) { this.checkCurrent(); return sdk.longClick(x, y, durationMs); }
    doubleClick(x, y) { this.checkCurrent(); return sdk.doubleClick(x, y); }
    inputFocusedText(text, deadline) { this.checkCurrent(); return sdk.inputFocusedText(text, deadline); }
    pasteFocusedText(text, point) { this.checkCurrent(); return sdk.pasteFocusedText(text, point); }
    pressBack() { this.checkCurrent(); return sdk.pressBack(); }
    pressHome() { this.checkCurrent(); return sdk.pressHome(); }
    triggerKey(code) { this.checkCurrent(); return sdk.triggerKey(code); }
    triggerCombineKeys(first, second) { this.checkCurrent(); return sdk.triggerCombineKeys(first, second); }
    swipe(x1, y1, x2, y2, speed) { this.checkCurrent(); return sdk.swipe(x1, y1, x2, y2, speed); }
    drag(x1, y1, x2, y2, speed) { this.checkCurrent(); return sdk.drag(x1, y1, x2, y2, speed); }
    async createPointers() {
      this.checkCurrent();
      return { inject: speed => call('inject', () => hooks.inject ? hooks.inject(speed) : Promise.resolve(true)) };
    }
  }

  const backend = new Backend(undefined);
  return {
    backend,
    lane,
    hooks,
    state,
    events,
    get active() { return active; },
    get maxActive() { return maxActive; },
    get cleanupCalls() { return cleanupCalls; },
    get previewDrops() { return previewDrops; },
    get screenCapCalls() { return screenCapCalls; },
    eventSequence(name) {
      const event = events.find(entry => entry.name === name);
      return event === undefined ? -1 : event.sequence;
    },
    count(name, afterSequence = 0) {
      return events.filter(entry => entry.name === name && entry.sequence > afterSequence).length;
    }
  };
}

export function actRequest(sessionId, actionId = 'action-1', sequence = '1', timeoutMs = 2000) {
  return {
    protocolVersion: '2.0.0',
    actionId,
    sessionId,
    sequence,
    app,
    target: { point: [50, 100] },
    action: { kind: 'tap' },
    timeoutMs
  };
}
