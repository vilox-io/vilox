import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { after, test } from 'node:test';
const here = path.dirname(fileURLToPath(import.meta.url));
const require = createRequire(path.resolve(here, '../../../worker/package.json'));
const { build } = require('esbuild');
const bundle = await build({ stdin: { contents: "export {NativeUiTest} from './NativeUiTest'; export {NativeIdentity} from './NativeIdentity';", resolveDir: path.resolve(here, '../entry/src/main/ets/native'), loader: 'ts' },
  bundle: true, platform: 'node', format: 'esm', write: false, loader: {'.ets': 'ts'}, resolveExtensions: ['.ets'],
  plugins: [{name: 'official-sdk-transport', setup(builder) {
    builder.onResolve({filter: /^@ohos\./}, args => ({path: args.path, namespace: 'sdk'}));
    builder.onLoad({filter: /.*/, namespace: 'sdk'}, args => ({loader: 'js', contents: args.path === '@ohos.net.http'
      ? 'export default {RequestMethod: {GET:"GET",POST:"POST"},HttpDataType:{STRING:0},createHttp:()=>globalThis.bridgeHTTP()};'
      : args.path === '@ohos.systemDateTime' ? 'export default {TimeType:{STARTUP:0},getUptime:()=>performance.now()};'
      : args.path === '@ohos.deviceInfo' ? 'export default globalThis.bridgeDeviceInfo;'
      : 'export default {Base64Helper: class {decodeSync(value) {return Uint8Array.from(Buffer.from(value,"base64"));}}};'}));
  }}]});
const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'vilox-uitest-transport-'));
globalThis.bridgeDeviceInfo = {sdkApiVersion: 21};
after(() => fs.rmSync(directory, {recursive: true, force: true}));
const file = path.join(directory, 'bridge.mjs'); fs.writeFileSync(file, bundle.outputFiles[0].text);
const {NativeUiTest, NativeIdentity} = await import(pathToFileURL(file).href);
const binding = 'prepare_' + 'b'.repeat(32);
function harness(handler) {
  const calls = []; let destroyed = 0;
  globalThis.bridgeHTTP = () => ({async request(url, options) {
    calls.push({url, ...options});
    assert.equal(options.usingProxy, false); assert.equal(options.usingCache, false);
    assert.equal(options.connectTimeout, 3000); assert.equal(options.readTimeout, 20000);
    return handler(url.split('/').slice(4).join('/'), options);
  }, destroy() {destroyed++;}});
  return {bridge: new NativeUiTest(binding), calls, destroyed: () => destroyed};
}
function response(value) { return {responseCode: 200, result: JSON.stringify({preparationId: binding, pid: 21, ...value})}; }

test('one driver, actual AX handles and explicit backend cleanup share a bound transport', async () => {
  const h = harness((route, options) => {
    const api = route.slice(5), args = JSON.parse(options.extraData || '[]');
    const result = api === 'Driver.create' ? 'Driver#1' : api === 'On.accessibilityId' ? 'On#2'
      : api === 'On.inWindow' ? 'On#4' : api === 'Driver.findComponents' ? ['Component#3'] : api === 'Component.getAccessibilityId' ? 789 : null;
    if (api === 'On.accessibilityId') {assert.equal(options.header['X-Vilox-Object'], 'On#seed'); assert.deepEqual(args,[789]);}
    if (api === 'On.inWindow') {assert.equal(options.header['X-Vilox-Object'], 'On#2'); assert.deepEqual(args,['dev.vilox.demo']);}
    if (api === 'BackendObjectsCleaner') assert.deepEqual(args, ['On#2','On#4','Component#3']);
    return response({reply: {result}});
  });
  const targets = await h.bridge.findComponents('789', 'dev.vilox.demo', () => {});
  assert.equal(await targets[0].getId(),789);
  await targets[0].click(); await h.bridge.cleanup(); await h.bridge.cleanup();
  assert.equal(h.calls.filter(c=>c.url.endsWith('/Driver.create')).length,1);
  assert.equal(h.calls.filter(c=>c.url.endsWith('/BackendObjectsCleaner')).length,1);
  assert.equal(h.destroyed(),h.calls.length);
});

test('API22 component event transport preserves the official callback and keeps observer out of temporary cleanup', async () => {
  globalThis.bridgeDeviceInfo.sdkApiVersion = 23;
  let generation = 0, events = [], armed = new Set();
  const h = harness((route, options) => {
    if (route.startsWith('events/')) {
      assert.equal(options.header['X-Vilox-Object'], 'UIEventObserver#2');
      const captured = events; events = [];
      return response({eventGeneration: String(generation), events: captured, eventOverflow: false});
    }
    const api = route.slice(5), args = JSON.parse(options.extraData || '[]');
    if (api === 'UIEventObserver.once') {
      assert.equal(args[0], 'componentEventOccur'); assert.deepEqual(args[2], {timeout: 2147483647});
      assert.equal(args[3], 'vilox_component#' + args[1]); assert.equal(armed.has(args[1]), false); armed.add(args[1]);
    }
    if (api === 'BackendObjectsCleaner') assert.deepEqual(args, []);
    return response({reply: {result: api === 'Driver.create' ? 'Driver#1' : api === 'Driver.createUIEventObserver' ? 'UIEventObserver#2' : null}});
  });
  try {
    assert.equal(await h.bridge.changeGeneration(), '0'); assert.equal(armed.size, 5);
    await h.bridge.forObservation(() => {}).changeGeneration();
    assert.equal(h.calls.filter(c => c.url.endsWith('/UIEventObserver.once')).length, 5);
    generation++; armed.delete(5);
    events.push({api: 'UIEventObserver.once', this: 'UIEventObserver#2', args: [{componentEventType: 5, text: 'actual'}, 'vilox_component#5', false, true]});
    await h.bridge.waitForChange('0', 37);
    assert.equal(await h.bridge.changeGeneration(), '1'); assert.equal(armed.size, 5);
    assert.equal(h.calls.filter(c => c.url.endsWith('/UIEventObserver.once')).length, 6);
    await h.bridge.cleanup(true);
    assert.equal(h.destroyed(), h.calls.length);
  } finally { globalThis.bridgeDeviceInfo.sdkApiVersion = 21; }
});

test('API21 does not invent component event support or send observer RPCs', async () => {
  const h = harness(() => assert.fail('unsupported event registration dispatched'));
  assert.equal(await h.bridge.changeGeneration(), undefined); assert.equal(h.calls.length, 0);
});

test('foreign, malformed or dropped component callbacks cannot become a successful event receipt', async () => {
  globalThis.bridgeDeviceInfo.sdkApiVersion = 23;
  try {
    for (const callback of [
      {api: 'UIEventObserver.once', this: 'UIEventObserver#99', args: [{componentEventType: 1}, 'vilox_component#1', false, true]},
      {api: 'UIEventObserver.once', this: 'UIEventObserver#2', args: [{componentEventType: 0}, 'vilox_component#0', false, true]},
      {api: 'Driver.click', this: 'UIEventObserver#2', args: [{componentEventType: 1}, 'vilox_component#1', false, true]},
      {api: 'UIEventObserver.once', this: 'UIEventObserver#2', args: [{componentEventType: 1}, 'vilox_component#5', false, true]}
    ]) {
      const h = harness(route => response(route.startsWith('events/') ? {eventGeneration: '1', events: [callback]} :
        {reply: {result: route.endsWith('Driver.create') ? 'Driver#1' : 'UIEventObserver#2'}}));
      await assert.rejects(h.bridge.changeGeneration());
      assert.equal(h.calls.filter(c => c.url.endsWith('/UIEventObserver.once')).length, 0);
    }
  } finally { globalThis.bridgeDeviceInfo.sdkApiVersion = 21; }
});

test('wide capture identities never round into an int32 UiTest selector or send lookup RPCs', async () => {
  const h = harness(() => assert.fail('unrepresentable selector reached native transport'));
  for (const id of ['2147483648', '9895604649985', '9007199254740993', '18446744073709551615', '-1', '01', '3.5']) {
    await assert.rejects(h.bridge.findComponents(id, 'dev.vilox.demo', () => {}), /cannot represent captured accessibility identity/);
  }
  assert.equal(h.calls.length, 0);
  assert.equal(h.destroyed(), 0);
});

test('lost or rejected native response is never retried and releases the request', async () => {
  for (const failure of ['lost','exception','identity','status']) {
    const h = harness(() => {
      if(failure==='lost') throw new Error('connection lost after native dispatch');
      if(failure==='exception') return response({reply: {exception: {code:1}}});
      if(failure==='status') return {responseCode:503,result:'{}'};
      return response({preparationId:'prepare_'+'0'.repeat(32),reply:{result:null}});
    });
    await assert.rejects(h.bridge.call('Component.click','Component#3',[]));
    assert.equal(h.calls.length,1); assert.equal(h.destroyed(),1);
  }
});

test('selection uses the same driver and only the explicit official combination-key API', async () => {
  const h = harness((route, options) => {
    if (route === 'call/Driver.create') return response({reply: {result: 'Driver#1'}});
    assert.equal(route, 'call/Driver.triggerCombineKeys');
    assert.equal(options.header['X-Vilox-Object'], 'Driver#1');
    assert.deepEqual(JSON.parse(options.extraData), [2072, 2017]);
    return response({reply: {result: null}});
  });
  await h.bridge.triggerCombineKeys(2072, 2017);
  await h.bridge.triggerCombineKeys(2072, 2017);
  assert.equal(h.calls.filter(call => call.url.endsWith('/Driver.create')).length, 1);
  assert.equal(h.calls.length, 3);
  assert.equal(h.destroyed(), h.calls.length);
});

test('a lost selection completion is never retried', async () => {
  const h = harness(route => {
    if (route === 'call/Driver.create') return response({reply: {result: 'Driver#1'}});
    assert.equal(route, 'call/Driver.triggerCombineKeys');
    throw new Error('selection completion unavailable');
  });
  await assert.rejects(h.bridge.triggerCombineKeys(2072, 2017));
  assert.equal(h.calls.length, 2);
  assert.equal(h.destroyed(), h.calls.length);
});

test('framework exceptions retain only checked SDK codes and never raw descriptions', async () => {
  for (const code of [17000001, '17000001', 1.5, 2147483648, undefined]) {
    const h = harness(() => response({reply: {exception: {code, message:'private-page-token-cookie'}}}));
    await assert.rejects(h.bridge.call('Component.click','Component#3',[]), error => {
      assert.equal(error.code, code === 17000001 ? code : undefined);
      assert.equal(error.message, 'native API completion unconfirmed');
      assert.equal(JSON.stringify(error).includes('private-page-token-cookie'), false);
      return true;
    });
    assert.equal(h.calls.length,1); assert.equal(h.destroyed(),1);
  }
});

test('foreground lifecycle uses the same native driver and actual window focus', async () => {
  const h = harness((route, options) => {
    const api = route.slice(5);
    if (api === 'Driver.findWindow') assert.deepEqual(JSON.parse(options.extraData), [{bundleName:'dev.vilox.demo',focused:true}]);
    const result = api === 'Driver.create' ? 'Driver#1' : api === 'Driver.findWindow' ? 'UiWindow#2'
      : api === 'UiWindow.getBundleName' ? 'dev.vilox.demo' : api === 'UiWindow.isFocused' ? true : null;
    return response({reply:{result}});
  });
  const window = await h.bridge.findWindow({bundleName:'dev.vilox.demo',focused:true});
  assert.equal(await window.getBundleName(),'dev.vilox.demo');
  assert.equal(await window.isFocused(),true);
  await h.bridge.cleanup();
  assert.equal(h.calls.filter(c=>c.url.endsWith('/Driver.create')).length,1);
  assert.equal(h.destroyed(),h.calls.length);
});

test('official absent window is null without a temporary handle or cleanup RPC', async () => {
  const h = harness(route => {
    if (route === 'call/Driver.create') return response({reply: {result: 'Driver#1'}});
    assert.equal(route, 'call/Driver.findWindow');
    return response({reply: {result: null}});
  });
  assert.equal(await h.bridge.findWindow({focused: true}), null);
  await h.bridge.cleanup();
  assert.equal(h.calls.length, 2);
  assert.equal(h.destroyed(), 2);
});

test('invalid non-null window results remain rejected rather than treated as absence', async () => {
  for (const result of ['', 'UiWindow#bad', 'Component#1', 0, false, {}]) {
    const h = harness(route => response({reply: {result: route === 'call/Driver.create' ? 'Driver#1' : result}}));
    await assert.rejects(h.bridge.findWindow({focused: true}), /UiTest handle invalid/);
    assert.equal(h.calls.length, 2);
    await h.bridge.cleanup();
    assert.equal(h.calls.length, 2);
  }
});

test('hierarchy and bounded screenshot are returned without any App file or shell command', async () => {
  const png = Buffer.alloc(24,5);
  const h = harness(route => response(route==='layout' ? {layout:{children:[]}} : route==='call/Driver.create'
    ? {reply:{result:'Driver#1'}} : {screenshot:png.toString('base64')}));
  assert.deepEqual(await h.bridge.layout('screen'),{text:'{"children":[]}',basis:'merged'});
  assert.deepEqual(Buffer.from(await h.bridge.screenshot()),png);
  assert.equal(h.calls.at(-1).header['X-Vilox-Object'],'Driver#1');
  assert.equal(h.destroyed(),3);
});
