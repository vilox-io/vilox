import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
import { build } from "esbuild";
import { IDBFactory } from "fake-indexeddb";
import { createSnapshotRefreshCoordinator, snapshotViewForEvent } from "../src/snapshot-refresh.ts";

const tick = () => new Promise(done => setImmediate(done));
function deferred() {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
}
function controlled(current = () => true, failed = async () => {}) {
  const reads = [], published = [], failures = [];
  let concurrent = 0, maximum = 0;
  const coordinator = createSnapshotRefreshCoordinator({
    current,
    read(view) {
      const result = deferred(); reads.push({ view, ...result });
      maximum = Math.max(maximum, ++concurrent);
      return result.promise.finally(() => concurrent--);
    },
    publish(value, view) { published.push([view, value]); return true; },
    async failed(error, view) { failures.push([view, error.message]); await failed(error, view); },
  });
  return { ...coordinator, reads, published, failures, maximum: () => maximum };
}

test("only the three proven live-only event kinds select live; every other kind requests full", () => {
  for (const kind of ["device.control_changed", "device.presence_changed", "discovery_candidate.updated"])
    assert.equal(snapshotViewForEvent(kind), "live");
  for (const kind of ["run.updated", "draft.updated", "network.updated", "preparation.updated", "workspace.updated", "device.created", "new.event", "", null, undefined, {}])
    assert.equal(snapshotViewForEvent(kind), "full");
});

test("events arriving during a read get the next actual read and pending live upgrades to full", async () => {
  const env = controlled();
  const first = env.request("live"); await tick();
  let laterDone = false;
  const second = env.request("live").then(value => { laterDone = true; return value; });
  const third = env.request("full"), fourth = env.request("live");
  assert.deepEqual(env.reads.map(item => item.view), ["live"]);
  env.reads[0].resolve("old live"); assert.equal(await first, true); await tick();
  assert.equal(laterDone, false, "later callers cannot resolve from the earlier response");
  assert.deepEqual(env.reads.map(item => item.view), ["live", "full"]);
  env.reads[1].resolve("new full");
  assert.deepEqual(await Promise.all([second, third, fourth]), [true, true, true]);
  assert.deepEqual(env.published, [["live", "old live"], ["full", "new full"]]);
  assert.equal(env.maximum(), 1);
});

test("a live event during full still causes a later live read, while identical pending requests merge", async () => {
  const env = controlled();
  const first = env.request(); await tick();
  const events = [env.request("live"), env.request("live"), env.request("live")];
  env.reads[0].resolve("full before event"); await first; await tick();
  assert.deepEqual(env.reads.map(item => item.view), ["full", "live"]);
  env.reads[1].resolve("live after event"); assert.deepEqual(await Promise.all(events), [true, true, true]);
  assert.equal(env.maximum(), 1);
});

test("same pending turn coalesces, full wins regardless of arrival order, and responses are not cached", async () => {
  for (const views of [["live", "full", "live"], ["full", "live", "full"]]) {
    const env = controlled(); const requests = views.map(view => env.request(view));
    await tick(); assert.deepEqual(env.reads.map(item => item.view), ["full"]);
    env.reads[0].resolve("one"); assert.deepEqual(await Promise.all(requests), [true, true, true]);
    const next = env.request("live"); await tick(); assert.equal(env.reads.length, 2);
    env.reads[1].resolve("two"); assert.equal(await next, true);
  }
});

test("SSE invalidations coalesce across event turns and immediate reads absorb the pending window", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const env = controlled();
  assert.equal(env.invalidate("live"), undefined); await tick();
  assert.equal(env.invalidate("full"), undefined); await tick();
  assert.equal(env.invalidate("live"), undefined); await tick();
  assert.equal(env.reads.length, 0);
  t.mock.timers.tick(79); await tick(); assert.equal(env.reads.length, 0);
  t.mock.timers.tick(1); await tick(); assert.deepEqual(env.reads.map(item => item.view), ["full"]);
  env.invalidate("live"); await tick();
  env.reads[0].resolve("full before later event");
  await tick(); assert.equal(env.reads.length, 1, "in-flight completion does not defeat the event window");
  const operation = env.request(); await tick();
  assert.deepEqual(env.reads.map(item => item.view), ["full", "full"], "operation does not wait for the pending window");
  env.reads[1].resolve("operation plus event"); assert.equal(await operation, true);
  t.mock.timers.tick(80); await tick(); assert.equal(env.reads.length, 2, "the absorbed event timer cannot reread");
  env.invalidate("live"); env.dispose();
  t.mock.timers.tick(80); await tick(); assert.equal(env.reads.length, 2, "dispose clears the event timer");
});

test("blocked reads retain one invalidation batch without a Promise or waiter per SSE event", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const env = controlled(), first = env.request(); await tick();
  let allocations = 0;
  const originalPromise = globalThis.Promise;
  const observedPromise = new Proxy(originalPromise, {
    construct(target, args, newTarget) { allocations++; return Reflect.construct(target, args, newTarget); },
  });
  for (let turn = 0; turn < 3; turn++) {
    globalThis.Promise = observedPromise;
    try {
      for (let event = 0; event < 10000; event++)
        assert.equal(env.invalidate(event === 100 ? "full" : "live"), undefined);
    } finally { globalThis.Promise = originalPromise; }
    await tick();
  }
  assert.equal(allocations, 0, "invalidation is a fact marker and creates no waiting Promise");
  t.mock.timers.tick(80); await tick(); assert.equal(env.reads.length, 1);
  env.reads[0].resolve("before invalidations"); assert.equal(await first, true); await tick();
  assert.deepEqual(env.reads.map(item => item.view), ["full", "full"]);
  env.reads[1].resolve("all pending invalidations"); await tick();
  assert.deepEqual(env.published, [["full", "before invalidations"], ["full", "all pending invalidations"]]);
  assert.equal(env.maximum(), 1); env.dispose();
});

test("failure settles only its own callers and completes error handling before the next read", async () => {
  const handling = deferred(), env = controlled(() => true, () => handling.promise);
  const first = env.request(); await tick();
  let nextDone = false; const next = env.request("live").then(value => { nextDone = true; return value; });
  env.reads[0].reject(new Error("unavailable")); await tick();
  assert.equal(env.reads.length, 1, "offline recovery must finish before a later success can publish");
  assert.equal(nextDone, false); assert.deepEqual(env.failures, [["full", "unavailable"]]);
  handling.resolve(); assert.equal(await first, false); await tick();
  env.reads[1].resolve("recovered"); assert.equal(await next, true);
  assert.deepEqual(env.published, [["live", "recovered"]]);
});

test("leaving a workspace drops queued reads and late success or failure cannot publish after an ABA return", async () => {
  for (const rejected of [false, true]) {
    let visit = 1;
    const old = controlled(() => visit === 1);
    let firstDone = false;
    const first = old.request().then(value => { firstDone = true; return value; }); await tick(); const pending = old.request("live");
    visit = 2; old.dispose(); assert.equal(await pending, false);
    assert.equal(firstDone, false, "in-flight read finishes for real before its abandoned waiter ends");
    const next = controlled(() => visit === 2); const fresh = next.request(); await tick();
    next.reads[0].resolve("new workspace visit"); assert.equal(await fresh, true);
    visit = 3; // Same workspace name can return, but the old visit stays invalid.
    if (rejected) old.reads[0].reject(new Error("late failure")); else old.reads[0].resolve("late success");
    assert.equal(await first, false); await tick();
    assert.deepEqual(old.published, []); assert.deepEqual(old.failures, []); assert.equal(old.reads.length, 1);
    assert.equal(await old.request(), false); assert.deepEqual(next.published, [["full", "new workspace visit"]]);
  }
});

const require = createRequire(import.meta.url);
let temporary, App, CaseEditor, DeviceCard, RunTable, NetworkPage, SCHEMA_HASH;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-snapshot-refresh-"));
  const output = join(temporary, "app.mjs");
  await build({ stdin: { contents: `
    export {App} from ${JSON.stringify(resolve("src/App.tsx"))};
    export {CaseEditor} from ${JSON.stringify(resolve("src/features/Cases.tsx"))};
    export {DeviceCard} from ${JSON.stringify(resolve("src/features/Devices.tsx"))};
    export {RunTable} from ${JSON.stringify(resolve("src/features/Runs.tsx"))};
    export {NetworkPage} from ${JSON.stringify(resolve("src/features/Network.tsx"))};
    export {SCHEMA_HASH} from ${JSON.stringify(resolve("src/generated/protocol.ts"))};`,
    resolveDir: process.cwd(), loader: "ts" }, outfile: output, bundle: true, format: "esm", platform: "node",
    define: { "import.meta.env.DEV": "false" }, plugins: [{ name: "snapshot-refresh", setup(builder) {
      builder.onResolve({ filter: /^react$/ }, () => ({ path: "hooks", namespace: "snapshot-refresh" }));
      builder.onResolve({ filter: /^react\// }, args => ({ path: require.resolve(args.path), external: true }));
      builder.onResolve({ filter: /^\//, namespace: "snapshot-refresh" }, args => ({ path: args.path, external: true }));
      builder.onResolve({ filter: /(?:^|\/)bridge$/ }, () => ({ path: "bridge", namespace: "snapshot-refresh" }));
      builder.onLoad({ filter: /.*/, namespace: "snapshot-refresh" }, ({ path }) => ({ contents: path === "bridge"
        ? `export const call=(...args)=>globalThis.__snapshotRefresh.call(...args);
           export const subscribe=(...args)=>globalThis.__snapshotRefresh.subscribe(...args);
           export const startEngine=()=>{throw new Error("no real Engine start");};
           export const requestReference=(method,workspaceId)=>({method,workspaceId,requestId:crypto.randomUUID()});
           export class StudioError extends Error { constructor(code,message) { super(message); this.code=code; } }`
        : `export * from ${JSON.stringify(require.resolve("react"))};
           export {default} from ${JSON.stringify(require.resolve("react"))};
           export const useState=value=>globalThis.__snapshotRefreshHooks.state(value);
           export const useRef=value=>globalThis.__snapshotRefreshHooks.ref(value);
           export const useEffect=(fn,deps)=>globalThis.__snapshotRefreshHooks.effect(fn,deps);
           export const useCallback=(fn,deps)=>globalThis.__snapshotRefreshHooks.memo(()=>fn,deps);` }));
    } }] });
  ({ App, CaseEditor, DeviceCard, RunTable, NetworkPage, SCHEMA_HASH } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });

function elements(element, type) {
  if (!element || typeof element !== "object") return [];
  return [...(element.type === type ? [element] : []), ...[element.props?.children].flat(Infinity).flatMap(child => elements(child, type))];
}
function text(element) {
  if (element === undefined || element === null || typeof element === "boolean") return "";
  if (typeof element !== "object") return String(element);
  return [element.props?.children].flat(Infinity).map(text).join("");
}
function appEnvironment(read) {
  const previous = ["window", "localStorage", "indexedDB"].map(name => [name, Object.getOwnPropertyDescriptor(globalThis, name)]);
  const storage = new Map([["vilox:selected-workspace", "w"]]);
  const localStorage = { getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key) };
  for (const [name, value] of [["localStorage", localStorage], ["window", { localStorage, addEventListener() {}, removeEventListener() {} }], ["indexedDB", new IDBFactory()]])
    Object.defineProperty(globalThis, name, { configurable: true, writable: true, value });
  const requests = [], subscriptions = [], cursors = new Map();
  globalThis.__snapshotRefresh = {
    async call(method, workspace, params = {}) {
      assert.equal(method, "studio.snapshot"); requests.push({ workspace, params });
      const snapshot = await read(params.view ?? "full", workspace);
      cursors.set(workspace, snapshot.asOf); return snapshot;
    },
    async subscribe(workspace, changed, offline) {
      const subscription = { workspace, changed, offline, after: cursors.get(workspace), disposed: false };
      subscriptions.push(subscription); return () => { subscription.disposed = true; };
    },
  };
  const slots = [], effects = []; let cursor = 0, dirty = false, tree, active = true;
  globalThis.__snapshotRefreshHooks = {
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
  function render() { cursor = 0; dirty = false; tree = App(); for (const effect of effects.splice(0)) effect(); }
  async function settle() {
    for (let count = 0; count < 30; count++) {
      if (active && dirty) render(); await tick();
      if (!dirty) return;
    }
    assert.fail("App did not settle");
  }
  render();
  return { requests, subscriptions, settle, elements: type => elements(tree, type),
    page(label) { elements(tree, "button").find(item => item.props["aria-label"] === label).props.onClick(); },
    button(label) { return elements(tree, "button").find(item => text(item).includes(label)); },
    close() {
      for (const slot of slots) slot?.cleanup?.(); active = false;
      delete globalThis.__snapshotRefresh; delete globalThis.__snapshotRefreshHooks;
      for (const [name, descriptor] of previous) { if (descriptor) Object.defineProperty(globalThis, name, descriptor); else delete globalThis[name]; }
    },
  };
}
function snapshot(asOf, complete = true) {
  return { schemaHash: SCHEMA_HASH, asOf, workspaces: [{ workspaceId: "w", name: "Workspace", root: "/owned" }],
    devices: [{ deviceId: "device-" + asOf }], candidates: [], manualHolds: [], preparations: [],
    ...(complete ? { runs: [{ runId: "run-" + asOf }], drafts: [{ caseId: "draft-" + asOf }],
      versions: [{ caseId: "version-" + asOf }], sessions: [{ sessionId: "session-" + asOf }] } : {}) };
}

test("App live events update device facts without replacing history or advancing the full CaseEditor cursor", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  let full = snapshot("10");
  const env = appEnvironment(async view => view === "live" ? snapshot("20", false) : full);
  try {
    await env.settle(); assert.deepEqual(env.requests, [{ workspace: "w", params: {} }]);
    assert.equal(env.subscriptions[0].after, "10");
    env.page("用例"); await env.settle();
    assert.equal(env.elements(CaseEditor)[0].props.asOf, "10");
    env.subscriptions[0].changed({ kind: "device.control_changed" }); t.mock.timers.tick(80); await env.settle();
    let editor = env.elements(CaseEditor)[0].props;
    assert.equal(editor.asOf, "10"); assert.deepEqual(editor.drafts, full.drafts); assert.deepEqual(editor.versions, full.versions);
    env.page("设备"); await env.settle(); assert.equal(env.elements(DeviceCard)[0].props.device.deviceId, "device-20");
    env.page("运行"); await env.settle(); assert.deepEqual(env.elements(RunTable)[0].props.runs, full.runs);
    env.page("网络"); await env.settle(); assert.deepEqual(env.elements(NetworkPage)[0].props.sessions, full.sessions);
    full = snapshot("30"); env.subscriptions[0].changed({ kind: "new.unclassified.event" }); t.mock.timers.tick(80); await env.settle();
    assert.deepEqual(env.requests.map(item => item.params), [{}, { view: "live" }, {}]);
    env.page("用例"); await env.settle(); editor = env.elements(CaseEditor)[0].props;
    assert.equal(editor.asOf, "30"); assert.deepEqual(editor.drafts, full.drafts);
  } finally { env.close(); }
});

test("App perform waits for its next full read and reconnect takes full before subscribing", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const held = deferred(), nextFull = deferred(); let calls = 0;
  const env = appEnvironment(async view => {
    calls++; if (calls === 1) return snapshot("10");
    if (view === "live") return held.promise;
    if (calls === 3) return nextFull.promise;
    return snapshot("40");
  });
  try {
    await env.settle(); env.page("设备"); await env.settle();
    const perform = env.elements(DeviceCard)[0].props.perform;
    env.subscriptions[0].changed({ kind: "device.presence_changed" }); t.mock.timers.tick(80); await tick();
    let finished = false; const action = perform(async () => "completed operation").then(value => { finished = true; return value; });
    await tick(); held.resolve(snapshot("20", false)); await env.settle();
    assert.equal(finished, false); assert.deepEqual(env.requests.map(item => item.params), [{}, { view: "live" }, {}]);
    nextFull.resolve(snapshot("30")); assert.equal(await action, "completed operation"); await env.settle();
    env.subscriptions[0].offline(); await env.settle();
    env.button("重新连接").props.onClick(); await env.settle();
    assert.equal(env.requests.at(-1).params.view, undefined); assert.equal(env.subscriptions.at(-1).after, "40");
    assert.equal(env.subscriptions[0].disposed, true);
    env.page("用例"); await env.settle(); assert.equal(env.elements(CaseEditor)[0].props.asOf, "40");
  } finally { env.close(); }
});

test("disconnection discards old reads and cannot present an uncovered perform refresh as success", async t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const held = deferred(); let calls = 0;
  const env = appEnvironment(async view => ++calls === 1 ? snapshot("10") : view === "live" ? held.promise : snapshot("30"));
  try {
    await env.settle(); env.page("设备"); await env.settle();
    const perform = env.elements(DeviceCard)[0].props.perform;
    env.subscriptions[0].changed({ kind: "device.control_changed" }); t.mock.timers.tick(80); await tick();
    const action = perform(async () => "operation receipt", "must wait for its actual refresh"); await tick();
    env.subscriptions[0].offline(); assert.equal(await action, undefined);
    held.resolve(snapshot("20", false)); await env.settle();
    assert.equal(env.elements(DeviceCard).length, 0);
    assert.equal(env.button("must wait for its actual refresh"), undefined);
    env.subscriptions[0].changed({ kind: "run.updated" }); await env.settle();
    assert.equal(env.requests.length, 2, "a disconnected subscription cannot enqueue a late read");
    env.button("重新连接").props.onClick(); await env.settle();
    assert.deepEqual(env.requests.map(item => item.params), [{}, { view: "live" }, {}]);
    assert.equal(env.elements(DeviceCard)[0].props.device.deviceId, "device-30");
  } finally { env.close(); }
});
