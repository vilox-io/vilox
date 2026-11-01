import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
import { build } from "esbuild";
import { IDBFactory } from "fake-indexeddb";
import { createSnapshotRefreshCoordinator, snapshotCollectionsForEvent, STUDIO_COLLECTIONS } from "../src/snapshot-refresh.ts";

const tick = () => new Promise(done => setImmediate(done));
function deferred() { let resolve, reject; const promise = new Promise((yes,no) => {resolve=yes;reject=no;}); return {promise,resolve,reject}; }
function controlled(current=()=>true, failed=()=>{}) {
 const reads=[],published=[],failures=[];let concurrent=0,maximum=0;
 const coordinator=createSnapshotRefreshCoordinator({current,
  read(job){const value=deferred();reads.push({job,...value});maximum=Math.max(maximum,++concurrent);return value.promise.finally(()=>concurrent--);},
  publish(value,job){published.push([job,value]);return true;},
  async failed(error,job){failures.push([job,error]);await failed(error,job);},
 });
 return {...coordinator,reads,published,failures,maximum:()=>maximum};
}
test("live-only events do not request history and unknown events check collection revisions",()=>{
 for(const kind of ["device.control_changed","device.presence_changed","discovery_candidate.updated"])assert.deepEqual(snapshotCollectionsForEvent(kind),[]);
 for(const kind of ["run.updated","verification.reviewed","unknown",null,{}])assert.deepEqual(snapshotCollectionsForEvent(kind),[...STUDIO_COLLECTIONS]);
});
test("one coordinator unions pending collections but a later caller waits for the next real read",async()=>{
 const env=controlled(),first=env.request([]);await tick();
 let finished=false;const second=env.request(["drafts"]).then(v=>{finished=true;return v;}),third=env.request(["versions"]);
 env.reads[0].resolve("live");assert.equal(await first,true);await tick();assert.equal(finished,false);
 assert.deepEqual(env.reads[1].job,{kind:"snapshot",collections:["drafts","versions"]});
 env.reads[1].resolve("case prerequisites");assert.deepEqual(await Promise.all([second,third]),[true,true]);assert.equal(env.maximum(),1);
});
test("sustained SSE bursts allocate one pending read, preserve events arriving during it and never overlap",async t=>{
 t.mock.timers.enable({apis:["setTimeout"]});const env=controlled();
 for(let i=0;i<10000;i++)env.invalidate(["runs"]);
 await tick();assert.equal(env.reads.length,0);t.mock.timers.tick(80);await tick();assert.equal(env.reads.length,1);
 for(let i=0;i<10000;i++)env.invalidate(i%2?["runs"]:["drafts"]);
 t.mock.timers.tick(80);await tick();env.reads[0].resolve("older");await tick();assert.equal(env.reads.length,2);
 assert.deepEqual(new Set(env.reads[1].job.collections),new Set(["drafts","runs"]));env.reads[1].resolve("current");await tick();assert.equal(env.maximum(),1);env.dispose();
});
test("duplicate load-more clicks share one actual page; events do not falsely declare its epoch changed",async t=>{
 t.mock.timers.enable({apis:["setTimeout"]});const env=controlled();
 const one=env.page("runs","cursor"),two=env.page("runs","cursor");await tick();const three=env.page("runs","cursor");
 assert.equal(env.reads.length,1);env.invalidate(["runs"]);t.mock.timers.tick(80);env.reads[0].resolve("old page");
 assert.deepEqual(await Promise.all([one,two,three]),[true,true,true]);await tick();assert.equal(env.published.length,1);
 assert.equal(env.reads[1].job.kind,"snapshot");env.reads[1].resolve("new first page");await tick();assert.equal(env.published.length,2);assert.equal(env.maximum(),1);
});
test("an unrelated collection invalidation does not discard the requested page",async t=>{
 t.mock.timers.enable({apis:["setTimeout"]});const env=controlled(),page=env.page("runs","cursor");await tick();
 env.invalidate(["drafts"]);env.reads[0].resolve("valid run page");assert.equal(await page,true);t.mock.timers.tick(80);await tick();
 env.reads[1].resolve("drafts");await tick();assert.equal(env.published.length,2);env.dispose();
});
test("load-more completes fairly during a continuing unrelated SSE flood",async t=>{
 t.mock.timers.enable({apis:["setTimeout"]});const env=controlled();env.invalidate([...STUDIO_COLLECTIONS]);t.mock.timers.tick(80);await tick();
 const page=env.page("runs","cursor");
 for(let i=0;i<1000;i++)env.invalidate([...STUDIO_COLLECTIONS]);t.mock.timers.tick(80);
 env.reads[0].resolve("unchanged snapshot");await tick();assert.equal(env.reads[1].job.kind,"page");
 for(let i=0;i<1000;i++)env.invalidate([...STUDIO_COLLECTIONS]);t.mock.timers.tick(80);
 env.reads[1].resolve("same-revision run page");assert.equal(await page,true);await tick();assert.equal(env.reads[2].job.kind,"snapshot");env.reads[2].resolve("same revisions");await tick();
 assert.equal(env.maximum(),1);env.dispose();
});
test("operation readback absorbs pending SSE window and dispose rejects old visits",async t=>{
 t.mock.timers.enable({apis:["setTimeout"]});let current=true;const env=controlled(()=>current);
 env.invalidate(["runs"]);const operation=env.request(["versions"]);await tick();
 assert.deepEqual(new Set(env.reads[0].job.collections),new Set(["runs","versions"]));
 const later=env.page("runs","later");current=false;env.dispose();assert.equal(await later,false);
 env.reads[0].resolve("old workspace");assert.equal(await operation,false);t.mock.timers.tick(80);await tick();assert.equal(env.published.length,0);assert.equal(env.reads.length,1);
});

const require = createRequire(import.meta.url);
let temporary, App, CaseEditor, DeviceCard, RunTable, NetworkPage, SCHEMA_HASH, StudioError, RunForm;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-snapshot-refresh-"));
  const output = join(temporary, "app.mjs");
  await build({ stdin: { contents: `
    export {StudioError} from ${JSON.stringify(resolve("src/bridge"))};
    export {App} from ${JSON.stringify(resolve("src/App.tsx"))};
    export {RunForm} from ${JSON.stringify(resolve("src/features/Forms.tsx"))};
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
           export const useSyncExternalStore=(subscribe,read)=>{
             const [value,setValue]=globalThis.__snapshotRefreshHooks.state(read);
             globalThis.__snapshotRefreshHooks.effect(()=>{
               const changed=()=>setValue(read());const close=subscribe(changed);changed();return close;
             },[subscribe,read]);return value;
           };
           export const useCallback=(fn,deps)=>globalThis.__snapshotRefreshHooks.memo(()=>fn,deps);` }));
    } }] });
  ({ App, CaseEditor, DeviceCard, RunTable, NetworkPage, SCHEMA_HASH, StudioError, RunForm } = await import(pathToFileURL(output).href));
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
  const location = { hash: "" };
  const history = { pushState(_state, _unused, hash) { location.hash=hash; }, replaceState(_state, _unused, hash) { location.hash=hash; } };
  for (const [name, value] of [["localStorage", localStorage], ["window", { localStorage, location, history, addEventListener() {}, removeEventListener() {} }], ["indexedDB", new IDBFactory()]])
    Object.defineProperty(globalThis, name, { configurable: true, writable: true, value });
  const requests = [], subscriptions = [], cursors = new Map();
  globalThis.__snapshotRefresh = {
    async call(method, workspace, params = {}) {
      requests.push({ method, workspace, params });
      const value = await read(method, params, workspace);
      if (method === "studio.snapshot") cursors.set(workspace, value.asOf); return value;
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
function snapshot(asOf, params, overrides={}) {
 const items={runs:[{runId:"run-"+asOf}],drafts:[{caseId:"draft-"+asOf}],versions:[{caseId:"version-"+asOf}],sessions:[{sessionId:"session-"+asOf}],...overrides.items};
 const revisions=Object.fromEntries(STUDIO_COLLECTIONS.map(name=>[name,overrides.revisions?.[name]??asOf]));
 const pages=Object.fromEntries((params.collections??STUDIO_COLLECTIONS).map(collection=>[collection,{
  collection,revision:revisions[collection],asOf,unchanged:params.knownRevisions?.[collection]===revisions[collection],
  ...(params.knownRevisions?.[collection]===revisions[collection]?{}:{items:items[collection],...(overrides.next?.[collection]?{nextCursor:overrides.next[collection]}:{})}),
 }]));
 return {schemaHash:SCHEMA_HASH,asOf,workspaces:[{workspaceId:"w",name:"Workspace",root:"/owned"}],devices:overrides.devices??[{deviceId:"device-"+asOf}],candidates:[],manualHolds:[],preparations:[],revisions,pages};
}
test("App live reads update devices without advancing CaseEditor prerequisites or replacing history",async t=>{
 t.mock.timers.enable({apis:["setTimeout"]});let current="10";const env=appEnvironment(async(_method,params)=>snapshot(current,params));
 try{await env.settle();assert.deepEqual(env.requests[0].params,{collections:[...STUDIO_COLLECTIONS],knownRevisions:{}});assert.equal(env.subscriptions[0].after,"10");
  env.page("用例");await env.settle();const original=env.elements(CaseEditor)[0].props;assert.equal(original.asOf,"10");
  current="20";env.subscriptions[0].changed({kind:"device.control_changed"});t.mock.timers.tick(80);await env.settle();
  assert.deepEqual(env.requests[1].params.collections,[]);let editor=env.elements(CaseEditor)[0].props;assert.equal(editor.asOf,"10");assert.deepEqual(editor.drafts,original.drafts);
  env.page("设备");await env.settle();assert.equal(env.elements(DeviceCard)[0].props.device.deviceId,"device-20");
  env.subscriptions[0].changed({kind:"unknown.event"});t.mock.timers.tick(80);await env.settle();env.page("用例");await env.settle();
  editor=env.elements(CaseEditor)[0].props;assert.equal(editor.asOf,"20");assert.deepEqual(editor.drafts,[{caseId:"draft-20"}]);
 }finally{env.close();}
});
test("App appends a real server page, revalidates unchanged collections and replaces only a changed chain",async t=>{
 t.mock.timers.enable({apis:["setTimeout"]});let current="10",changed=false;
 const revisions=Object.fromEntries(STUDIO_COLLECTIONS.map(name=>[name,"1"]));
 const env=appEnvironment(async(method,params)=>{
  if(method==="studio.page")return{collection:"runs",revision:"1",asOf:"11",unchanged:false,items:[{runId:"older-run"}]};
  return snapshot(current,params,{revisions:{...revisions,...(changed?{drafts:"2"}:{})},next:{runs:"run-cursor"}});
 });
 try{await env.settle();env.page("运行");await env.settle();env.button("加载更多运行").props.onClick();await env.settle();
  assert.deepEqual(env.requests[1],{method:"studio.page",workspace:"w",params:{collection:"runs",cursor:"run-cursor"}});
  assert.equal(env.elements(RunTable)[0].props.runs.length,2);assert.equal(env.button("加载更多运行"),undefined);
  current="20";changed=true;env.subscriptions[0].changed({kind:"case.draft_saved"});t.mock.timers.tick(80);await env.settle();
  assert.equal(env.elements(RunTable)[0].props.runs.length,2,"unchanged run page chain was discarded");
  env.page("用例");await env.settle();assert.deepEqual(env.elements(CaseEditor)[0].props.drafts,[{caseId:"draft-20"}]);assert.equal(env.elements(CaseEditor)[0].props.asOf,"20");
 }finally{env.close();}
});
test("stale load-more refreshes just its collection, exposes reset and never advances Verification prerequisites",async t=>{
 t.mock.timers.enable({apis:["setTimeout"]});let current="10";
 const env=appEnvironment(async(method,params)=>{if(method==="studio.page"){current="20";throw new StudioError("STUDIO_PAGE_STALE","list changed");}return snapshot(current,params,{next:{runs:"cursor"}});});
 try{await env.settle();env.page("运行");await env.settle();env.button("加载更多运行").props.onClick();await env.settle();
  t.mock.timers.tick(80);await env.settle();assert.deepEqual(env.requests.at(-1).params.collections,["runs"]);
  env.page("用例");await env.settle();assert.equal(env.elements(CaseEditor)[0].props.asOf,"10");assert.deepEqual(env.elements(CaseEditor)[0].props.drafts,[{caseId:"draft-10"}]);
 }finally{env.close();}
});
test("a changed snapshot replaces the chain before a queued older cursor can dispatch",async t=>{
 t.mock.timers.enable({apis:["setTimeout"]});const held=deferred();let snapshots=0;
 const env=appEnvironment(async(method,params)=>{
  if(method==="studio.page")assert.fail("an obsolete queued cursor must not reach the Engine");
  if(++snapshots===1)return snapshot("10",params,{next:{runs:"old-cursor"}});
  return held.promise;
 });
 try{await env.settle();env.page("运行");await env.settle();
  env.subscriptions[0].changed({kind:"run.updated"});t.mock.timers.tick(80);await tick();
  env.button("加载更多运行").props.onClick();await tick();
  held.resolve(snapshot("20",{collections:[...STUDIO_COLLECTIONS]},{next:{runs:"new-cursor"}}));await env.settle();
  assert.deepEqual(env.elements(RunTable)[0].props.runs,[{runId:"run-20"}]);
  assert.equal(env.requests.filter(value=>value.method==="studio.page").length,0);
  assert.equal(env.requests.filter(value=>value.method==="studio.snapshot").length,2);
  assert.equal(env.button("加载更多运行").props.disabled,false);
 }finally{env.close();}
});
test("an in-flight older page can publish consistently before a real revision change resets its complete chain",async t=>{
 t.mock.timers.enable({apis:["setTimeout"]});const held=deferred();let changed=false;
 const env=appEnvironment(async(method,params)=>method==="studio.page"?held.promise:snapshot(changed?"20":"10",params,{next:{runs:changed?"new-cursor":"old-cursor"}}));
 try{await env.settle();env.page("运行");await env.settle();env.button("加载更多运行").props.onClick();await tick();
  changed=true;env.subscriptions[0].changed({kind:"run.updated"});t.mock.timers.tick(80);
  held.resolve({collection:"runs",revision:"10",asOf:"11",unchanged:false,items:[{runId:"older-run"}]});await env.settle();
  assert.deepEqual(env.elements(RunTable)[0].props.runs,[{runId:"run-20"}]);
  assert.equal(env.requests.filter(value=>value.method==="studio.page").length,1);
  assert.equal(env.requests.filter(value=>value.method==="studio.snapshot").length,2);
 }finally{env.close();}
});
test("oversized current facts show the recovery action instead of silently truncating the snapshot",async()=>{
 const env=appEnvironment(async()=>{throw new StudioError("STUDIO_SNAPSHOT_LIVE_TOO_LARGE","too large");});
 try{await env.settle();assert.ok(env.elements("div").some(value=>text(value).includes("当前设备与工作区事实超过 8 MiB")));assert.equal(env.elements(DeviceCard).length,0);}finally{env.close();}
});
test("App perform waits for its actual post-operation read, then reconnect reads without stale revision assumptions",async t=>{
 t.mock.timers.enable({apis:["setTimeout"]});const held=deferred(),next=deferred();let calls=0;
 const env=appEnvironment(async(_method,params)=>{calls++;if(calls===1)return snapshot("10",params);if(calls===2)return held.promise;if(calls===3)return next.promise;return snapshot("40",params);});
 try{await env.settle();env.page("设备");await env.settle();const perform=env.elements(DeviceCard)[0].props.perform;
  env.subscriptions[0].changed({kind:"device.presence_changed"});t.mock.timers.tick(80);await tick();
  let finished=false;const action=perform(async()=>"receipt").then(value=>{finished=true;return value;});await tick();held.resolve(snapshot("20",{collections:[]}));await env.settle();assert.equal(finished,false);
  next.resolve(snapshot("30",{collections:[...STUDIO_COLLECTIONS]}));assert.equal(await action,"receipt");await env.settle();
  env.subscriptions[0].offline();await env.settle();env.button("重新连接").props.onClick();await env.settle();assert.deepEqual(env.requests.at(-1).params.knownRevisions,{});assert.equal(env.subscriptions.at(-1).after,"40");
  env.page("用例");await env.settle();assert.equal(env.elements(CaseEditor)[0].props.asOf,"40");
 }finally{env.close();}
});
test("App discards late disconnected reads without rendering old device facts or operation success",async t=>{
 t.mock.timers.enable({apis:["setTimeout"]});const held=deferred();let calls=0;
 const env=appEnvironment(async(_method,params)=>++calls===1?snapshot("10",params):calls===2?held.promise:snapshot("30",params));
 try{await env.settle();env.page("设备");await env.settle();const perform=env.elements(DeviceCard)[0].props.perform;
  env.subscriptions[0].changed({kind:"device.presence_changed"});t.mock.timers.tick(80);await tick();const action=perform(async()=>"receipt");await tick();
  env.subscriptions[0].offline();assert.equal(await action,undefined);held.resolve(snapshot("20",{collections:[]}));await env.settle();assert.equal(env.elements(DeviceCard).length,0);
  env.subscriptions[0].changed({kind:"run.updated"});await env.settle();assert.equal(env.requests.length,2);
 }finally{env.close();}
});

test("RunForm keeps older versions and sessions reachable through explicit pagination controls",async()=>{
 const env=appEnvironment(async(method,params)=>method==="studio.page"?{collection:params.collection,revision:"10",asOf:"11",unchanged:false,items:[{caseId:"older-version"}]}:snapshot("10",params,{next:{versions:"versions-cursor",sessions:"sessions-cursor"}}));
 try{await env.settle();env.button("新建运行").props.onClick();await env.settle();assert.ok(env.button("加载更多网络会话"));
  env.button("加载更多冻结版本").props.onClick();await env.settle();assert.equal(env.elements(RunForm)[0].props.versions.length,2);
 }finally{env.close();}
});
for(const borrow of [false,true])test(`exploration borrows only an explicitly selected session (${borrow})`,async()=>{
 const nativeFormData=globalThis.FormData;let values;
 globalThis.FormData=class {getAll(key){return values[key]??[];}get(key){return values[key]??null;}};
 const env=appEnvironment(async(method,params)=>method==="explore.start"?{runId:"explore",workspaceId:"w"}:snapshot("10",params,{devices:[{deviceId:"a",alias:"Phone A"},{deviceId:"b",alias:"Phone B"}],items:{sessions:[{sessionId:"session-a",deviceId:"a",state:"active"},{sessionId:"session-b",deviceId:"b",state:"active"}]},next:{sessions:"session-cursor"}}));
 try{await env.settle();env.button("自然语言探索").props.onClick();await env.settle();assert.ok(env.button("加载更多网络会话"));
  values={devices:["a"],goal:"Explore original Demo","network:a":borrow?"session-a":"","network:b":"session-b"};
  let form=env.elements("form").find(value=>value.props.onChange);form.props.onChange({currentTarget:{}});await env.settle();
  assert.deepEqual(env.elements("select").filter(value=>value.props.name?.startsWith("network:")).map(value=>value.props.name),["network:a"]);
  form=env.elements("form").find(value=>value.props.onChange);form.props.onSubmit({preventDefault(){},currentTarget:{}});await env.settle();
  const request=env.requests.find(value=>value.method==="explore.start");assert.deepEqual(request.params.deviceIds,["a"]);assert.deepEqual(request.params.networkSessions,borrow?{a:"session-a"}:{});
 }finally{env.close();globalThis.FormData=nativeFormData;}
});
