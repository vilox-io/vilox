import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
import { build } from "esbuild";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { IDBFactory } from "fake-indexeddb";

const require = createRequire(import.meta.url);
let temporary, App, DeviceCard, CaseEditor, CaseIterationDiff, SCHEMA_HASH;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-recording-route-"));
  const output = join(temporary, "route.mjs");
  await build({ stdin: { contents: `
    export {App} from ${JSON.stringify(resolve("src/App.tsx"))};
    export {DeviceCard} from ${JSON.stringify(resolve("src/features/Devices.tsx"))};
    export {CaseEditor} from ${JSON.stringify(resolve("src/features/Cases.tsx"))};
    export {CaseIterationDiff} from ${JSON.stringify(resolve("src/features/CaseIterationDiff.tsx"))};
    export {SCHEMA_HASH} from ${JSON.stringify(resolve("src/generated/protocol.ts"))};`,
    resolveDir: process.cwd(), loader: "ts" }, outfile: output, bundle: true, format: "esm", platform: "node",
    define: { "import.meta.env.DEV": "false" }, plugins: [{ name: "recording-route", setup(builder) {
      builder.onResolve({ filter: /^react$/ }, () => ({ path: "hooks", namespace: "recording-route" }));
      builder.onResolve({ filter: /^react\// }, args => ({ path: require.resolve(args.path), external: true }));
      builder.onResolve({ filter: /^\//, namespace: "recording-route" }, args => args.path.endsWith("/src/bridge.ts") ? ({ path: args.path, namespace: "file" }) : ({ path: args.path, external: true }));
      builder.onResolve({ filter: /(?:^|\/)bridge$/ }, () => ({ path: "bridge", namespace: "recording-route" }));
      builder.onLoad({ filter: /.*/, namespace: "recording-route" }, ({ path }) => ({ contents: path === "bridge"
        ? `export const call=(...args)=>globalThis.__recordingRoute.call(...args);
           export const subscribe=(...args)=>globalThis.__recordingRoute.subscribe(...args);
           export const startEngine=()=>{throw new Error("no real Engine start");};
           export const requestReference=(method,workspaceId)=>({method,workspaceId,requestId:crypto.randomUUID()});
           export {StudioError,requestResultUnconfirmed,readOriginalRequest} from ${JSON.stringify(resolve("src/bridge.ts"))};`
        : `export * from ${JSON.stringify(require.resolve("react"))};
           export {default} from ${JSON.stringify(require.resolve("react"))};
           export const useState=value=>globalThis.__recordingRouteHooks.state(value);
           export const useRef=value=>globalThis.__recordingRouteHooks.ref(value);
           export const useEffect=(fn,deps)=>globalThis.__recordingRouteHooks.effect(fn,deps);
           export const useSyncExternalStore=(subscribe,read)=>{
             const [value,setValue]=globalThis.__recordingRouteHooks.state(read);
             globalThis.__recordingRouteHooks.effect(()=>{
               const changed=()=>setValue(read());const close=subscribe(changed);changed();return close;
             },[subscribe,read]);return value;
           };
           export const useMemo=(fn,deps)=>globalThis.__recordingRouteHooks.memo(fn,deps);
           export const useCallback=(fn,deps)=>globalThis.__recordingRouteHooks.memo(()=>fn,deps);` }));
    } }] });
  ({ App, DeviceCard, CaseEditor, CaseIterationDiff, SCHEMA_HASH } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });

const tick = () => new Promise(done => setImmediate(done));
function deferred() { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no; }); return { promise, resolve, reject }; }
function elements(element, type) {
  if (!element || typeof element !== "object") return [];
  return [...(element.type === type ? [element] : []), ...[element.props?.children].flat(Infinity).flatMap(child => elements(child, type))];
}
function text(element) {
  if (element === undefined || element === null || typeof element === "boolean") return "";
  if (typeof element !== "object") return String(element);
  return [element.props?.children].flat(Infinity).map(text).join("");
}
function renderHookComponent(component, props = {}) {
  const slots = [], effects = []; let cursor = 0, dirty = false, tree, active = true;
  const hooks = {
    state(initial) {
      const at = cursor++; slots[at] ??= { value: typeof initial === "function" ? initial() : initial };
      return [slots[at].value, next => { const value = typeof next === "function" ? next(slots[at].value) : next;
        if (!Object.is(value, slots[at].value)) { slots[at].value = value; dirty = true; } }];
    },
    ref(initial) { const at = cursor++; slots[at] ??= { value: { current: initial } }; return slots[at].value; },
    memo(factory, deps) { const at = cursor++, previous = slots[at];
      if (!previous || deps.some((value, index) => !Object.is(value, previous.deps[index]))) slots[at] = { value: factory(), deps };
      return slots[at].value;
    },
    effect(effect, deps) { const at = cursor++, previous = slots[at];
      if (!previous || deps.some((value, index) => !Object.is(value, previous.deps[index]))) effects.push(() => {
        previous?.cleanup?.(); slots[at] = { deps, cleanup: effect() };
      });
    },
  };
  function render() {
    assert.ok(active); globalThis.__recordingRouteHooks = hooks; cursor = 0; dirty = false;
    tree = component(props); for (const effect of effects.splice(0)) effect();
  }
  render();
  return { props, render, dirty: () => active && dirty, tree: () => tree,
    elements: type => elements(tree, type), button: label => elements(tree, "button").find(item => text(item).includes(label)),
    close() { if (active) { for (const slot of slots) slot?.cleanup?.(); active = false; } } };
}
const device = { deviceId: "phone", platform: "android", model: "Demo", kind: "simulator", holdId: "hold", epoch: 1,
  capabilities: Object.fromEntries(["observe", "tap", "type", "key", "swipe"].map(key => [key, { status: "available" }])),
  readiness: { program: { status: "ready" } }, control: { status: "connected", sessionId: "native-session" } };
function savedDraft(workspace, params) {
  return { caseId: params.caseId ?? "recorded-exact", workspaceId: workspace, revision: (params.expectedRevision ?? 0) + 1,
    title: params.title, source: params.source, sourceKind: "typescript", draft: true, updatedAt: "now", mockScopes: {}, documentRefs: [] };
}
function environment(override = async () => undefined, options = {}) {
  const previousGlobals = ["window", "localStorage", "indexedDB", "ResizeObserver"].map(name => [name, Object.getOwnPropertyDescriptor(globalThis, name)]);
  const storage = new Map([["vilox:selected-workspace", "w"]]);
  const localStorage = { getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key) };
  const listeners = new Map(), resizeObservers = new Set();
  const location = { hash: "#/overview" };
  const eventWindow = { localStorage, location,
    history: { pushState(_state, _unused, hash) { location.hash = hash; }, replaceState(_state, _unused, hash) { location.hash = hash; } },
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, new Set()); listeners.get(type).add(fn); },
    removeEventListener(type, fn) { listeners.get(type)?.delete(fn); } };
  class ResizeFixture {
    constructor(callback) { this.callback = callback; }
    observe() { resizeObservers.add(this); }
    disconnect() { resizeObservers.delete(this); }
  }
  for (const [name, value] of [["localStorage", localStorage], ["window", eventWindow], ["indexedDB", new IDBFactory()], ["ResizeObserver", ResizeFixture]])
    Object.defineProperty(globalThis, name, { configurable: true, writable: true, value });
  const renderers = [], requests = [], errors = [], opened = [], subscriptions = [], drafts = new Map(); let captures = 0, latestObservation, recording;
  const hold = { holdId: "hold", deviceId: "phone", workspaceId: "w", ownerKind: "manual", state: "active", epoch: "1" };
  const call = async (method, workspace, params = {}, requestId) => {
    requests.push({ method, workspace, params, requestId });
    const replaced = await override(method, workspace, params, requestId);
    if (replaced !== undefined) return replaced;
    if (method === "studio.snapshot") {
      const collections = {runs: [], drafts: [...drafts.values()].filter(draft => draft.workspaceId === workspace), versions: [], sessions: []};
      const revisions = Object.fromEntries(Object.keys(collections).map(collection => [collection, collection === "drafts" ? String(1 + collections.drafts.reduce((sum, draft) => sum + draft.revision, 0)) : "1"]));
      const pages = Object.fromEntries((params.collections ?? Object.keys(collections)).map(collection => [collection, {
        collection, revision: revisions[collection], asOf: "1", unchanged: params.knownRevisions?.[collection] === revisions[collection],
        ...(params.knownRevisions?.[collection] === revisions[collection] ? {} : {items: collections[collection]}),
      }]));
      return {schemaHash: SCHEMA_HASH, asOf: "1", workspaces: ["w", "other"].map(workspaceId => ({workspaceId, name: workspaceId, root: "/owned",apps:{}})),
        devices: [{...device}], manualHolds: [{...hold, workspaceId: workspace}], preparations: [], candidates: [], revisions, pages};
    }
    if (method === "manual.renew") return { renewed: true };
    if (method === "manual.observe") {
      const obsId = "capture-" + ++captures;
      latestObservation = { obsId, appContext: "dev.vilox.demo", captureSeq: String(captures), treeComplete: true, screenshotRef: obsId + "-png",
        deviceId: "phone", epoch: "1", sessionId: "native-session", studioInstanceId: "studio", inputStateHash: "inputs",
        origin: { holdId: "hold", connectionHash: "connection" }, afterSettled: true, viewport: { physicalSize: [100, 100] },
        tree: [{ nodeId: obsId + ":counter", id: "vilox-counter", text: "Tap count: 0",
          enabled: true, visible: true, clickable: true, bounds: [0, 0, 100, 100], children: [] }] };
      return latestObservation;
    }
    if (method === "evidence.read") return { item: { evidenceId: params.evidenceId }, base64: "canonical-capture" };
    if (method === "recording.start") return recording = {recordingId:"r",workspaceId:workspace,deviceId:"phone",holdId:"hold",epoch:"1",sessionId:"native-session",state:"recording",source:"Engine source",steps:[]};
    if (method === "recording.input") { recording = {...recording,source:"Engine settled source",steps:[...recording.steps,{operationId:params.operationId,operation:params.operation,params:params.params}]}; return {recording,input:{settlement:"settled_ok"}}; }
    if (method === "recording.status") return recording;
    if (method === "recording.stop") {const draft=savedDraft(workspace,{title:"Recorded",source:recording.source});drafts.set(draft.caseId,draft);return recording={...recording,state:"stopped",draft:{caseId:draft.caseId,revision:draft.revision}};}
    if (method === "manual.input") return { result: { settlement: "settled_ok" } };
    if (method === "case.save") { const draft = savedDraft(workspace, params); drafts.set(draft.caseId, draft); return draft; }
    if (method === "case.get") {
      const draft = drafts.get(params.caseId);
      if (!draft || draft.workspaceId !== workspace) throw Object.assign(new Error("draft not found"), {code: "NOT_FOUND"});
      return draft;
    }
    assert.fail("unexpected RPC " + method);
  };
  globalThis.__recordingRoute = { call, async subscribe(workspace, changed, offline) { const item = { workspace, changed, offline }; subscriptions.push(item); return () => {}; } };
  function render(component, props) { const ui = renderHookComponent(component, props); renderers.push(ui); return ui; }
  async function settle() {
    for (let count = 0; count < 30; count++) {
      for (const ui of renderers) if (ui.dirty()) ui.render();
      await tick();
      if (!renderers.some(ui => ui.dirty())) return;
    }
    assert.fail("rendering did not settle");
  }
  const perform = async fn => { try { return await fn(); } catch (error) { errors.push(error); } };
  function card(patch = {}) {
    const ui = render(DeviceCard, { device: { ...device }, manualHold: hold, workspace: "w", online: true, attention() {}, perform,
      onDraft: (...args) => opened.push(args), ...patch });
    // Existing interaction cases explicitly join this manual session first.
    if (!options.viewOnly) ui.button("更新画面").props.onClick();
    return ui;
  }
  return { render, card, settle, requests, errors, opened, storage, drafts, subscriptions,
    observation: () => latestObservation,
    emitWindow(type, event = {}) { for (const listener of [...(listeners.get(type) ?? [])]) listener(event); },
    resizeSurface() { for (const observer of [...resizeObservers]) observer.callback([]); },
    close() { for (const ui of renderers.reverse()) ui.close(); delete globalThis.__recordingRoute; delete globalThis.__recordingRouteHooks;
      for (const [name, descriptor] of previousGlobals) { if (descriptor) Object.defineProperty(globalThis, name, descriptor); else delete globalThis[name]; } } };
}
async function startRecording(env, card) { await env.settle(); card.button("录制操作").props.onClick(); await env.settle(); }
async function tapRecorded(env, card) {
  card.button("vilox-counter").props.onClick(); await env.settle();
  card.button("点击选中控件").props.onClick(); await env.settle();
}
// App now supplies these facts through StudioContext to the device workspace.
// Real React browser tests cover wall selection and context delivery; this
// harness exercises the original recording/controller settlement chain.
function appDevice(app) {
  const studio=app.tree().props.value, device=studio.devices[0];
  return device ? {props:{device,workspace:studio.workspace,online:studio.online,perform:studio.perform,
    manualHold:studio.manualHolds.find(hold=>hold.holdId===device.holdId),
    onDraft:studio.openDraft,attention:()=>studio.setAttention(device)}} : undefined;
}
async function openDevices(env, app) {
  await env.settle(); app.elements("button").find(item => item.props["aria-label"] === "设备").props.onClick(); await env.settle();
  return appDevice(app);
}
function canvasHarness(env, card, options = {}) {
  let rect = options.rect ?? { left: 0, top: 0, width: 100, height: 100 };
  const captures = new Set(); let prevented = 0;
  const frameElement = () => card.elements("div").find(item => item.props.className?.startsWith("phone-frame"));
  const imageElement = () => card.elements("img").find(item => item.props["data-control-surface"]);
  const image = { complete: true, naturalWidth: 100, naturalHeight: 100,
    getAttribute: name => name === "src" ? imageElement()?.props.src : undefined,
    getBoundingClientRect: () => ({ ...rect }) };
  const frame = { querySelector: () => imageElement() ? image : null, contains: target => target === image,
    setPointerCapture(id) { if (options.capture === "throws") throw new Error("capture failed"); captures.add(id); },
    hasPointerCapture: id => captures.has(id), releasePointerCapture: id => captures.delete(id),
    focus() { frameElement().props.onFocus(); }, blur() { frameElement().props.onBlur(); } };
  if (options.capture === "unsupported") delete frame.setPointerCapture;
  function send(type, patch = {}) {
    const sample = { pointerId: 1, pointerType: "mouse", isPrimary: true, button: 0,
      buttons: type === "onPointerUp" ? 0 : 1, clientX: 20, clientY: 20, timeStamp: type === "onPointerDown" ? 1000 : 1500, ...patch };
    const event = { ...sample, currentTarget: frame, target: image, preventDefault() { prevented++; },
      nativeEvent: { ...sample, getCoalescedEvents: () => patch.coalesced ?? [] } };
    if (patch.target) event.target = patch.target;
    if (type === "onPointerDown") env.emitWindow("pointerdown", sample);
    frameElement().props[type](event);
  }
  return { send, frame, image, captures, frameElement, prevented: () => prevented,
    setRect(value) { rect = value; },
    click() { frameElement().props.onClick({ currentTarget: frame, target: image, preventDefault() { prevented++; } }); } };
}

test("viewing a surviving CLI hold does not capture, renew or operate its device", async () => {
  const env = environment(undefined, { viewOnly: true });
  try {
    const card = env.card(); await env.settle();
    assert.equal(env.requests.length, 0);
    assert.equal(card.elements("img").length, 0);
    assert.equal(card.button("更新画面").props.disabled, false);
    card.button("更新画面").props.onClick(); await env.settle();
    assert.deepEqual(env.requests.map(item => item.method), ["manual.renew", "manual.observe", "evidence.read"]);
    assert.equal(card.elements("img").length, 1);
  } finally { env.close(); }
});

test("DeviceCard complete pointer tap dispatches once and a following click never dispatches", async () => {
  const env = environment();
  try {
    const card = env.card(); await env.settle(); const canvas = canvasHarness(env, card);
    canvas.send("onPointerDown"); assert.equal(env.requests.filter(item => item.method === "manual.input").length, 0);
    canvas.send("onPointerUp", { clientX: 22, clientY: 21 }); canvas.click(); await env.settle();
    const inputs = env.requests.filter(item => item.method === "manual.input");
    assert.equal(inputs.length, 1); assert.equal(inputs[0].params.operation, "tap");
    assert.deepEqual(inputs[0].params.params, { x: 22, y: 21 });
    assert.equal(inputs[0].params.observationId, "capture-1"); assert.equal(canvas.captures.size, 0);
  } finally { env.close(); }
});

test("canonical recording sends one swipe through recording.input with exact coordinates and stops to one Engine draft", async () => {
 const env=environment();try{const card=env.card();await startRecording(env,card);const canvas=canvasHarness(env,card);canvas.send("onPointerDown",{clientX:10,clientY:80});canvas.send("onPointerUp",{clientX:70,clientY:10,timeStamp:1635.6});canvas.click();await env.settle();const inputs=env.requests.filter(item=>item.method==="recording.input");assert.equal(inputs.length,1);assert.deepEqual(inputs[0].params.params,{from:[10,80],to:[70,10],durationMs:636});assert.equal(env.requests.some(item=>item.method==="manual.input"||item.method==="case.save"),false);card.button("停止并保存录制").props.onClick();await env.settle();assert.equal(env.requests.filter(item=>item.method==="recording.stop").length,1);card.button("查看已保存草稿").props.onClick();await env.settle();assert.deepEqual(env.opened,[["w",{caseId:"recorded-exact",revision:1}]]);}finally{env.close();}
});

test("pending canonical recording input blocks a second gesture until the original receipt", async()=>{const receipt=deferred();const env=environment((method)=>method==="recording.input"?receipt.promise:undefined);try{const card=env.card();await startRecording(env,card);const canvas=canvasHarness(env,card);canvas.send("onPointerDown");canvas.send("onPointerUp",{clientX:80});canvas.send("onPointerDown",{timeStamp:2000});canvas.send("onPointerUp",{clientX:60,timeStamp:2500});await env.settle();assert.equal(env.requests.filter(x=>x.method==="recording.input").length,1);receipt.resolve({recording:{recordingId:"r",workspaceId:"w",deviceId:"phone",holdId:"hold",epoch:"1",sessionId:"native-session",state:"recording",source:"Engine",steps:[]},input:{settlement:"settled_ok"}});await env.settle();assert.equal(env.requests.filter(x=>x.method==="recording.input").length,1);assert.equal(env.requests.some(x=>x.method==="case.save"),false);}finally{env.close();}});

test("known failed recording with no pending input does not manufacture native unknown", async()=>{
  const env=environment(method=>method === "recording.input" ? {recording:{recordingId:"r",workspaceId:"w",deviceId:"phone",holdId:"hold",epoch:"1",sessionId:"native-session",state:"incomplete",errorCode:"RECORDING_OPERATION_FAILED",source:"Engine",steps:[]}} : undefined);
  try{
    const card=env.card();await startRecording(env,card);await tapRecorded(env,card);
    assert.equal(env.errors.at(-1).code,"RECORDING_OPERATION_FAILED");
    assert.equal(card.button("更新画面").props.disabled,false);
    assert.notEqual(card.elements("article")[0].props["data-device-state"],"attention");
    assert.equal(env.requests.filter(item=>item.method === "recording.input").length,1);
    assert.equal(env.requests.some(item=>item.method === "manual.input"),false);
  }finally{env.close();}
});

test("cancel, capture loss, blur, resize and any upstream block invalidate the entire DeviceCard gesture", async () => {
  for (const change of ["cancel", "lostcapture", "blur", "window-blur", "resize", "surface-resize", "offline", "session", "observation", "blocked-then-ready", "permission-then-ready", "unmount"]) {
    const env = environment();
    try {
      const card = env.card(); await env.settle(); const canvas = canvasHarness(env, card);
      canvas.send("onPointerDown");
      if (change === "cancel") canvas.send("onPointerCancel");
      if (change === "lostcapture") canvas.send("onLostPointerCapture");
      if (change === "blur") canvas.frame.blur();
      if (change === "window-blur") env.emitWindow("blur");
      if (change === "resize") env.emitWindow("resize");
      if (change === "surface-resize") { canvas.setRect({ left: 0, top: 0, width: 120, height: 100 }); env.resizeSurface(); canvas.setRect({ left: 0, top: 0, width: 100, height: 100 }); }
      if (change === "offline") { card.props.online = false; card.render(); await env.settle(); }
      if (change === "session") { card.props.device = { ...card.props.device, connectionGeneration: "next" }; card.render(); await env.settle(); }
      if (change === "observation") { card.button("更新画面").props.onClick(); await env.settle(); }
      if (change === "blocked-then-ready") {
        card.props.device = { ...card.props.device, activeInputId: "other" }; card.render(); await env.settle();
        card.props.device = { ...card.props.device, activeInputId: undefined }; card.render(); await env.settle();
      }
      if (change === "permission-then-ready") {
        card.props.device = { ...card.props.device, capabilities: { ...card.props.device.capabilities, swipe: { status: "unsupported" } } }; card.render(); await env.settle();
        card.props.device = { ...card.props.device, capabilities: { ...card.props.device.capabilities, swipe: { status: "available" } } }; card.render(); await env.settle();
      }
      if (change === "unmount") card.close();
      canvas.send("onPointerUp", { clientX: 80 }); await env.settle();
      assert.equal(env.requests.filter(item => item.method === "manual.input").length, 0, change);
      assert.equal(canvas.captures.size, 0, change);
    } finally { env.close(); }
  }
});

test("DeviceCard rejects image boundaries, multiple pointers, non-primary buttons and unavailable capture", async () => {
  for (const change of ["leave-return", "letterbox", "multi", "right", "nonprimary", "overlay", "not-loaded", "capture-throws", "capture-unsupported", "capture-missing", "rect-changed", "image-changed", "viewport-changed"]) {
    const env = environment();
    try {
      const card = env.card(); await env.settle();
      const canvas = canvasHarness(env, card, { capture: change.startsWith("capture-") ? change.slice(8) : undefined,
        ...(change === "letterbox" ? { rect: { left: 0, top: 0, width: 200, height: 100 } } : {}) });
      if (change === "not-loaded") canvas.image.complete = false;
      canvas.send("onPointerDown", change === "right" ? { button: 2, buttons: 2 } : change === "nonprimary" ? { isPrimary: false }
        : change === "overlay" ? { target: { tagName: "BUTTON" } } : {});
      if (change === "leave-return") canvas.send("onPointerMove", { clientX: 101, timeStamp: 1200 });
      if (change === "multi") env.emitWindow("pointerdown", { pointerId: 2, isPrimary: false, button: 0 });
      if (change === "capture-missing") canvas.captures.clear();
      if (change === "rect-changed") canvas.setRect({ left: 1, top: 0, width: 100, height: 100 });
      if (change === "image-changed") canvas.image.getAttribute = () => "different-image";
      if (change === "viewport-changed") {
        env.observation().viewport.physicalSize = [200, 100];
        card.render(); await env.settle();
      }
      canvas.send("onPointerUp", { clientX: change === "leave-return" ? 20 : 80 }); canvas.click(); await env.settle();
      assert.equal(env.requests.filter(item => item.method === "manual.input").length, 0, change);
      assert.equal(canvas.captures.size, 0, change);
    } finally { env.close(); }
  }
});

test("DeviceCard rejects short or long swipes and out-and-return without turning them into taps", async () => {
  for (const duration of [50, 3100, "return", "coalesced-return"]) {
    const env = environment();
    try {
      const card = env.card(); await env.settle(); const canvas = canvasHarness(env, card);
      canvas.send("onPointerDown");
      if (duration === "return") canvas.send("onPointerMove", { clientX: 80, timeStamp: 1200 });
      if (duration === "coalesced-return") canvas.send("onPointerMove", { timeStamp: 1300,
        coalesced: [{ pointerId: 1, pointerType: "mouse", isPrimary: true, button: -1, buttons: 1, clientX: 80, clientY: 20, timeStamp: 1200 }] });
      canvas.send("onPointerUp", { clientX: typeof duration === "number" ? 80 : 20,
        timeStamp: 1000 + (typeof duration === "number" ? duration : 500) }); canvas.click(); await env.settle();
      assert.equal(env.requests.filter(item => item.method === "manual.input").length, 0, String(duration));
      assert.match(text(card.tree()), /尚未执行/);
    } finally { env.close(); }
  }
});

test("Preview pointer targets and the close overlay cannot dispatch a canonical input", async () => {
  const env = environment();
  try {
    const card = env.card(); await env.settle(); const canvas = canvasHarness(env, card);
    canvas.send("onPointerDown"); card.button("实时截图").props.onClick(); await env.settle();
    canvas.send("onPointerUp", { clientX: 80 });
    canvas.send("onPointerDown", { target: { tagName: "CANVAS" } }); canvas.send("onPointerUp", { clientX: 80 });
    canvas.send("onPointerDown", { target: { tagName: "BUTTON" } }); canvas.click(); await env.settle();
    canvas.frameElement().props.onFocus(); await env.settle();
    canvas.frameElement().props.onKeyDown({ currentTarget: canvas.frame, target: { tagName: "BUTTON" }, key: "Enter",
      nativeEvent: { isComposing: false }, preventDefault() { assert.fail("the preview control must retain its default action"); } });
    assert.equal(env.requests.filter(item => item.method === "manual.input").length, 0);
    assert.match(text(card.tree()), /预览中；停止预览后操作采集画面/);
  } finally { env.close(); }
});

test("focused canonical canvas preserves explicit discrete keyboard input", async () => {
  const env = environment();
  try {
    const card = env.card(); await env.settle(); const canvas = canvasHarness(env, card);
    canvas.frameElement().props.onFocus(); await env.settle();
    canvas.frameElement().props.onKeyDown({ currentTarget: canvas.frame, target: canvas.frame, key: "Enter",
      nativeEvent: { isComposing: false }, preventDefault() {} }); await env.settle();
    const inputs = env.requests.filter(item => item.method === "manual.input");
    assert.equal(inputs.length, 1); assert.equal(inputs[0].params.operation, "key"); assert.deepEqual(inputs[0].params.params, { key: "Enter" });
  } finally { env.close(); }
});

// These execute the real component handlers and recording controller with local
// RPC fixtures. They are not packaged GUI, Engine, or native-device acceptance.
test("App rejects invalid or foreign draft routes without switching to Cases", async () => {
  const env = environment();
  try {
    const app = env.render(App), element = await openDevices(env, app), open = element.props.onDraft;
    for (const [workspace, reference] of [["other", { caseId: "case", revision: 1 }], ["w", {}], ["w", { caseId: "", revision: 1 }],
      ["w", { caseId: "case", revision: 0 }], ["w", { caseId: "case", revision: 1.5 }], ["w", { caseId: "case", revision: Number.MAX_SAFE_INTEGER + 1 }]]) {
      open(workspace, reference); await env.settle(); assert.equal(app.elements(CaseEditor).length, 0);
    }
    assert.equal(env.requests.some(item => item.method === "case.save" || item.method === "case.get"), false);
    assert.match(text(app.tree()), /草稿来源身份与当前工作区不一致/);
  } finally { env.close(); }
});

test("App rejects stale routes after leaving and returning to a workspace or going offline", async () => {
  for (const change of ["workspace-return", "offline", "unmount"]) {
    const env = environment();
    try {
      const app = env.render(App), element = await openDevices(env, app), open = element.props.onDraft;
      if (change === "workspace-return") {
        const choose = value => app.elements("select").find(item => item.props["aria-label"] === "选择工作区").props.onChange({ target: { value } });
        choose("other"); await env.settle(); choose("w"); await env.settle();
      } else if (change === "offline") { env.subscriptions.at(-1).offline(); await env.settle(); }
      else app.close();
      open("w", { caseId: "recorded-exact", revision: 2 }); await env.settle();
      assert.equal(app.elements(CaseEditor).length, 0, change);
      assert.equal(env.requests.some(item => item.method === "case.save" || item.method === "case.get"), false);
    } finally { env.close(); }
  }
});

test("iteration displays only the server-provided frozen baseline version alongside its exact source revision", () => {
  const iteration = { baseline: { caseId: "baseline-case", revision: 7, source: "case: accepted", mockScopes: {} },
    baselineVersion: 3, baselineHash: "server-baseline", candidateHash: "server-candidate", changesHash: "server-changes", state: "unchanged", changes: [] };
  const draft = { caseId: "candidate-case", revision: 12, iteration };
  const html = renderToStaticMarkup(createElement(CaseIterationDiff, { draft }));
  assert.match(html, /比较基线 已冻结版本 v3/); assert.match(html, /baseline-case/); assert.match(html, /r7 → 已保存 r12/);
  assert.match(html, /server-baseline/); assert.match(html, /原有条件未改变/);
  const without = renderToStaticMarkup(createElement(CaseIterationDiff, { draft: { ...draft, iteration: { ...iteration, baselineVersion: undefined } } }));
  assert.doesNotMatch(without, /已冻结版本/); assert.match(without, /r7 → 已保存 r12/);
  const dirty = renderToStaticMarkup(createElement(CaseIterationDiff, { draft, dirty: true }));
  assert.doesNotMatch(dirty, /已冻结版本 v3|server-baseline/); assert.match(dirty, /内容尚未保存/);
});
