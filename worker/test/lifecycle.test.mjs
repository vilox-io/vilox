import test from "node:test";
import { fixtureResolve } from "./engine-resolve-fixture.mjs";
import assert from "node:assert/strict";
import http from "node:http";
import Ajv2020 from "ajv/dist/2020.js";
import schema from "../dist/generated/schema.json" with { type: "json" };
const ajv = new Ajv2020({ strict: false });
ajv.addSchema(schema);
const validAuthorFailure = ajv.compile({ $ref: schema.$id + "#/$defs/AuthorFailure" });
import { mkdtemp, mkdir, readFile, writeFile, symlink, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { spawn } from "node:child_process";
import { nativeOutcome } from "./native-host.mjs";
import { collect } from "../dist/runner.js";
import { installRuntime, finalizeRegistrations, test as authorTest, executeRegistration, fixture } from "../dist/index.js";

const failureCodes = failures => failures.map(({stage,index,code})=>({stage,index,code}));
const sdk = fileURLToPath(new URL("../", import.meta.url));
async function project(files, handler = () => ({ result: {} })) {
  const root = await mkdtemp(join(tmpdir(), "vilox-lifecycle-"));
  await mkdir(join(root, "node_modules/@vilox"), { recursive: true });
  await symlink(sdk, join(root, "node_modules/@vilox/test"));
  for (const [name, source] of Object.entries(files)) await writeFile(join(root, name), source);
  const socket = join(root, "engine.sock"), calls = [];
  const server = http.createServer((request, response) => {
    let body = "";
    request.on("data", chunk => body += chunk);
    request.on("end", async () => {
      const payload = JSON.parse(body);
      calls.push(payload);
      const result = await handler(payload, calls);
      response.setHeader("content-type", "application/json");
      response.end(JSON.stringify(result));
    });
  });
  await new Promise(resolve => server.listen(socket, resolve));
  const input = join(root, "input.json");
  let snapshotPath, sequence = 0;
  await writeFile(input, JSON.stringify({ root, entryPoints: Object.keys(files).filter(name => name.endsWith(".vilox.ts")) }));
  async function freeze() {
    snapshotPath = join(root, `snapshot-${++sequence}.json`);
    await collect(input, snapshotPath);
    return JSON.parse(await readFile(snapshotPath, "utf8"));
  }
  async function run(snapshot, title, id = "attempt", onStart = () => {}) {
    const directory = join(root, id);
    await mkdir(directory, { recursive: true });
    const path = join(directory, "snapshot.json");
    await writeFile(path, await readFile(snapshotPath));
    const selected = snapshot.manifest.find(entry => entry.title === title);
    assert.ok(selected, title);
    const child = spawn(process.execPath, [join(sdk, "dist/runner.js"), "attempt", path, selected.testId], {
      env: { ...process.env, VILOX_SOCKET: socket, VILOX_ATTEMPT_TOKEN: "test-token", VILOX_DEVICE_ID: "fixture-device", VILOX_DEVICE_PLATFORM: "android", VILOX_ATTEMPT_ID: id, VILOX_WORKSPACE: "workspace" },
      stdio: ["ignore", "pipe", "pipe"],
    });
    let output = "", stderr = "";
    child.stdout.on("data", chunk => output += chunk);
    child.stderr.on("data", chunk => stderr += chunk);
    onStart(child);
    const code = await new Promise((resolve, reject) => {
      child.on("error", reject);
      child.on("exit", resolve);
    });
    assert.equal(stderr, "", stderr);
    const result = JSON.parse(output.trim().split("\n").at(-1));
    for (const failure of result.failures ?? []) assert.equal(validAuthorFailure(failure), true, JSON.stringify(validAuthorFailure.errors));
    return { code, result, output };
  }
  return { root, calls, freeze, run, close: async () => {
    await new Promise(resolve => server.close(resolve));
    await rm(root, { recursive: true, force: true });
  } };
}
const labels = calls => calls.filter(call => call.params.operation === "backend").map(call => call.params.params.body?.label);
const resources = `const resource = fixture('resource',async(ctx,use)=>{
  await ctx.backend.post('/events',{label:'fixture-setup'});
  try { await use({count:0}); }
  finally { await ctx.backend.post('/events',{label:'fixture-teardown'}); }
});`;

test("author module initialization cannot dispatch before the selected execution owns operations", async () => {
  const p = await project({ "case.vilox.ts": `import {test,op} from '@vilox/test';
    let refused=0;
    if(process.env.VILOX_ATTEMPT_ID){
      for(const dispatch of [()=>op('observe',{}),()=>op('key',{key:'Enter',inputId:'startup'})]){
        try{void dispatch();throw Error('initialization operation was admitted')}
        catch(error){if(error.code!=='ATTEMPT_LIFECYCLE_NOT_ACTIVE'||error.details?.notAdmitted!==true)throw error;refused++}
      }
    }
    test('startup',{requires:{}},async ctx=>{if(refused!==2)throw Error('missing admission guard');await ctx.backend.post('/events',{label:'body'})});` });
  try {
    const outcome = await p.run(await p.freeze(), "startup");
    assert.equal(outcome.code, 0, outcome.output);
    assert.deepEqual(p.calls.map(call => call.params.operation), ["backend"]);
    assert.deepEqual(labels(p.calls), ["body"]);
  } finally { await p.close(); }
});

test("dependent fixtures close before their dependencies and cannot create fixtures during teardown", async () => {
  const p = await project({ "case.vilox.ts": `import {test,fixture} from '@vilox/test';
    const dependency=fixture('dependency',async(ctx,use)=>{await ctx.backend.post('/events',{label:'dependency-setup'});await use(1);await ctx.backend.post('/events',{label:'dependency-close'})});
    const dependent=fixture('dependent',async(ctx,use)=>{await ctx.use(dependency);await use(2);await ctx.backend.post('/events',{label:'dependent-close'})});
    test('dependency-order',{requires:{}},async ctx=>{await ctx.use(dependent)});
    const resurrect=fixture('resurrect',async(ctx,use)=>{await use(1);await ctx.use(dependency)});
    test('cleanup-closed',{requires:{}},async ctx=>{await ctx.use(resurrect)});` });
  try {
    const snapshot = await p.freeze();
    const outcome = await p.run(snapshot, "dependency-order");
    assert.equal(outcome.code, 0, outcome.output);
    assert.deepEqual(labels(p.calls), ["dependency-setup", "dependent-close", "dependency-close"]);
    const count = p.calls.length;
    const closed = await p.run(snapshot, "cleanup-closed", "second");
    assert.equal(closed.code, 1, closed.output);
    assert.ok(closed.result.failures.some(failure => failure.stage === "fixture"));
    assert.ok(!p.calls.slice(count).some(call => call.params.operation === "fixture.open" && call.params.params.name === "dependency"));
  } finally { await p.close(); }
});

test("cyclic fixture dependencies reject promptly and preserve unresolved teardown evidence", async () => {
  const p = await project({ "case.vilox.ts": `import {test,fixture} from '@vilox/test';
    const a=fixture('a',async(ctx,use)=>{await ctx.use(b);await use(1)});
    const b=fixture('b',async(ctx,use)=>{await ctx.use(a);await use(2)});
    test('cycle',{requires:{},timeoutMs:3000},async ctx=>{await Promise.all([ctx.use(a),ctx.use(b)])});` });
  try {
    const outcome = await p.run(await p.freeze(), "cycle");
    assert.equal(outcome.code, 1, outcome.output);
    assert.equal(outcome.result.status, "error");
    assert.equal(p.calls.filter(call => call.params.operation === "fixture.close").length, 2);
  } finally { await p.close(); }
});

test("file hooks apply before/after declarations, share only one attempt fixture, and do not cross author files", async () => {
  const p = await project({
    "case.vilox.ts": `import {test,fixture,beforeEach,afterEach} from '@vilox/test';${resources}
      test('selected',{requires:{}},async ctx=>{const value=await ctx.use(resource);value.count++;await ctx.backend.post('/events',{label:'body',count:value.count})});
      beforeEach(async ctx=>{const value=await ctx.use(resource);value.count++;await ctx.backend.post('/events',{label:'before',count:value.count})});
      afterEach(async ctx=>{const value=await ctx.use(resource);await ctx.backend.post('/events',{label:'after',count:value.count})});`,
    "other.vilox.ts": `import {test} from '@vilox/test';test.beforeEach(()=>{throw new Error('wrong-file-hook')});test('other',{requires:{}},async()=>{});`,
  });
  try {
    const snapshot = await p.freeze();
    const outcome = await p.run(snapshot, "selected");
    assert.equal(outcome.code, 0, outcome.output);
    assert.equal(outcome.result.status, "completed");
    assert.deepEqual(labels(p.calls), ["fixture-setup", "before", "body", "after", "fixture-teardown"]);
    assert.deepEqual(p.calls.filter(call => call.params.operation === "backend" && call.params.params.body.count).map(call => call.params.params.body.count), [1, 2, 2]);
    assert.deepEqual(p.calls.filter(call => call.params.operation.startsWith("fixture.")).map(call => call.params.operation), ["fixture.open", "fixture.close"]);
  } finally { await p.close(); }
});

test("config and plain-helper hooks cannot inherit the last test file", async () => {
  for (const extra of [
    { "vilox.config.ts": `import {test} from '@vilox/test';test.beforeEach(()=>{});export default {};` },
    { "helper.ts": `import {test} from '@vilox/test';test.beforeEach(()=>{});` },
  ]) {
    const p = await project({
      "case.vilox.ts": `${extra["helper.ts"] ? "import './helper';" : ""}import {test} from '@vilox/test';test('scope',{requires:{}},async()=>{});`,
      ...extra,
    });
    try { await assert.rejects(p.freeze(), /AUTHOR_HOOK_REQUIRES_TEST_FILE/); }
    finally { await p.close(); }
  }
});

test("a failed before hook skips body, attempts every after hook, and preserves bounded diagnostics and fixture cleanup", async () => {
  const p = await project({ "case.vilox.ts": `import {test,fixture,OpError} from '@vilox/test';${resources}
    test.beforeEach(async ctx=>{await ctx.use(resource);await ctx.backend.post('/events',{label:'before'});throw new Error('private-setup-secret')});
    test.beforeEach(async ctx=>{await ctx.backend.post('/events',{label:'unreached-before'})});
    test('broken',{requires:{}},async ctx=>{await ctx.backend.post('/events',{label:'unreached-body'})});
    test.afterEach(async ctx=>{await ctx.backend.post('/events',{label:'after-one'});throw new OpError('private-forged-code',{})});
    test.afterEach(async ctx=>{await ctx.backend.post('/events',{label:'after-two'})});` });
  try {
    const outcome = await p.run(await p.freeze(), "broken");
    assert.equal(outcome.code, 1);
    assert.deepEqual(labels(p.calls), ["fixture-setup", "before", "after-one", "after-two", "fixture-teardown"]);
    assert.deepEqual(failureCodes(outcome.result.failures), [
      { stage: "beforeEach", index: 0, code: "AUTHOR_EXECUTION_ERROR" },
      { stage: "afterEach", index: 0, code: "OPERATION_FAILED" },
    ]);
    assert.equal(outcome.result.failures[0].message,"private-setup-secret");
    assert.match(outcome.result.failures[0].stack,/private-setup-secret/);
  } finally { await p.close(); }
});

test("every fixture is cleaned in reverse order even if an earlier fixture teardown fails", async () => {
  const p = await project({ "case.vilox.ts": `import {test,fixture} from '@vilox/test';
    const first=fixture('first',async(ctx,use)=>{try{await use(1)}finally{await ctx.backend.post('/events',{label:'first-clean'})}});
    const second=fixture('second',async(ctx,use)=>{try{await use(2)}finally{await ctx.backend.post('/events',{label:'second-clean'});throw new Error('private-fixture-secret')}});
    test('cleanup',{requires:{}},async ctx=>{await ctx.use(first);await ctx.use(second)});` });
  try {
    const outcome = await p.run(await p.freeze(), "cleanup");
    assert.equal(outcome.code, 1);
    assert.deepEqual(labels(p.calls), ["second-clean", "first-clean"]);
    assert.deepEqual(p.calls.filter(call => call.params.operation === "fixture.close").map(call => call.params.params), [
      { name: "second", status: "unresolved" }, { name: "first", status: "closed" },
    ]);
    assert.deepEqual(failureCodes(outcome.result.failures), [{ stage: "fixture", index: 0, code: "FIXTURE_CLEANUP_UNRESOLVED" }]);
    assert.equal(outcome.result.failures[0].message,"private-fixture-secret");
  } finally { await p.close(); }
});

test("cancellation skips body but retains after hooks and fixture cleanup without admitting new native input", async () => {
  let started;
  const ready = new Promise(resolve => started = resolve);
  const p = await project({ "case.vilox.ts": `import {test,fixture} from '@vilox/test';${resources}
    test.beforeEach(async ctx=>{await ctx.use(resource);await ctx.backend.post('/events',{label:'waiting'});await new Promise(resolve=>ctx.signal.addEventListener('abort',resolve,{once:true}))});
    test('cancel',{requires:{}},async ctx=>{await ctx.backend.post('/events',{label:'unreached-body'})});
    test.afterEach(async ctx=>{await ctx.ui.key('Enter')});
    test.afterEach(async ctx=>{await ctx.backend.post('/events',{label:'after-cancel'})});` }, payload => {
      if (payload.params.params.body?.label === "waiting") started();
      return { result: {} };
    });
  try {
    const outcome = await p.run(await p.freeze(), "cancel", "cancelled", child => void ready.then(() => setTimeout(() => child.kill("SIGTERM"), 20)));
    assert.equal(outcome.code, 1);
    assert.deepEqual(labels(p.calls), ["fixture-setup", "waiting", "after-cancel", "fixture-teardown"]);
    assert.ok(outcome.result.failures.some(failure => failure.code === "CANCELLED"));
    assert.equal(p.calls.some(call => call.params.operation === "key"), false);
  } finally { await p.close(); }
});

test("pending SDK work settles before cleanup and its floated failure cannot produce a completed attempt", async () => {
  let settled = false;
  const p = await project({ "case.vilox.ts": `import {test,fixture,op} from '@vilox/test';${resources}
    test('pending',{requires:{}},async ctx=>{await ctx.use(resource);void op('key',{key:'Enter',inputId:'input'})});
    test.afterEach(async ctx=>{await ctx.backend.post('/events',{label:'after'})});` }, async payload => {
      if (payload.params.operation === "key") {
        await new Promise(resolve => setTimeout(resolve, 40));
        settled = true;
        return { error: { code: "NATIVE_EXECUTION_INTERRUPTED", message: "private-input-secret" } };
      }
      if (["after", "fixture-teardown"].includes(payload.params.params.body?.label)) assert.equal(settled, true);
      return { result: {} };
    });
  try {
    const outcome = await p.run(await p.freeze(), "pending");
    assert.equal(outcome.code, 1);
    assert.equal(outcome.result.fenced, true);
    assert.deepEqual(labels(p.calls), ["fixture-setup", "after", "fixture-teardown"]);
    assert.ok(outcome.result.failures.some(failure => failure.stage === "operation" && failure.code === "NATIVE_EXECUTION_INTERRUPTED"));
    assert.ok(outcome.result.failures.some(failure=>failure.message?.includes("private-input-secret")));
  } finally { await p.close(); }
});

test("explicitly handled rejections support negative cases without poisoning the attempt", async () => {
  const p = await project({ "case.vilox.ts": `import {test,op} from '@vilox/test';
    test('handled',{requires:{}},async ctx=>{
      let caught=0;
      try { await op('observe',{}); } catch(error) { if(error.code!=='READ_EXPECTED')throw error;caught++; }
      await op('observe',{}).catch(error=>{if(error.code!=='READ_EXPECTED')throw error;caught++});
      const result=await Promise.allSettled([op('observe',{})]);
      if(result[0].status!=='rejected'||result[0].reason.code!=='READ_EXPECTED'||caught!==2)throw Error('negative case failed');
      try { await ctx.agent.waitFor(()=>false,{timeoutMs:10,intervalMs:1}); }
      catch(error) { if(error.code!=='AGENT_WAIT_INVALID')throw error; }
    });` }, () => ({ error: { code: "READ_EXPECTED" } }));
  try {
    const outcome = await p.run(await p.freeze(), "handled");
    assert.equal(outcome.code, 0, outcome.output);
    assert.deepEqual(failureCodes(outcome.result.failures), []);
    assert.equal(p.calls.length, 3);
  } finally { await p.close(); }
});

test("catching an uncertain input cannot clear its fence or dispatch another input", async () => {
  const p = await project({ "case.vilox.ts": `import {test,op} from '@vilox/test';
    test('caught-uncertain',{requires:{}},async()=>{
      try{await op('key',{key:'Enter',inputId:'uncertain'})}catch(error){if(error.code!=='NATIVE_EXECUTION_INTERRUPTED')throw error}
      try{await op('key',{key:'Enter',inputId:'blocked'})}catch(error){if(error.code!=='INPUT_FENCED')throw error}
    });` }, () => ({ error: { code: "NATIVE_EXECUTION_INTERRUPTED" } }));
  try {
    const outcome = await p.run(await p.freeze(), "caught-uncertain");
    // A handled author rejection is not the business verdict. Engine admission
    // still receives this fence and the original durable unknown input.
    assert.deepEqual(failureCodes(outcome.result.failures), []);
    assert.equal(outcome.result.fenced, true);
    assert.equal(p.calls.length, 1);
    assert.equal(p.calls[0].params.params.inputId, "uncertain");
  } finally { await p.close(); }
});

test("a failed chained operation still fails the body unless its rejection is handled", async () => {
  const p = await project({ "case.vilox.ts": `import {test,op} from '@vilox/test';
    test('propagated',{requires:{}},async()=>{await op('observe',{}).then(()=>{})});
    test('handled-chain',{requires:{}},async()=>{await op('observe',{}).then(()=>{}).catch(error=>{if(error.code!=='READ_EXPECTED')throw error})});`
  }, () => ({ error: { code: "READ_EXPECTED" } }));
  try {
    const snapshot = await p.freeze();
    const failure = await p.run(snapshot, "propagated");
    assert.equal(failure.code, 1, failure.output);
    assert.deepEqual(failureCodes(failure.result.failures), [{ stage: "body", index: 0, code: "READ_EXPECTED" }]);
    const handled = await p.run(snapshot, "handled-chain", "handled-chain");
    assert.equal(handled.code, 0, handled.output);
    assert.deepEqual(handled.result.failures, []);
  } finally { await p.close(); }
});

test("fixed WebView validation failures retain their code with their original diagnostics", async () => {
  const p = await project({ "case.vilox.ts": `import {test} from '@vilox/test';
    test('web-local',{requires:{}},async ctx=>{await ctx.web.page({url:'https://example.test/'})});
    test('web-caught',{requires:{}},async ctx=>{try{await ctx.web.page({url:'https://example.test/'})}catch(error){if(error.message!=='WEB_BINDING_INVALID')throw error}});`
  });
  try {
    const snapshot = await p.freeze();
    const invalid = await p.run(snapshot, "web-local");
    assert.equal(invalid.code, 1, invalid.output);
    assert.deepEqual(failureCodes(invalid.result.failures), [{ stage: "body", index: 0, code: "WEB_BINDING_INVALID" }]);
    const caught = await p.run(snapshot, "web-caught", "web-caught");
    assert.equal(caught.code, 0, caught.output);
    assert.deepEqual(caught.result.failures, []);
  } finally { await p.close(); }
});

test("parallel attempt processes never share mutable file fixture state", async () => {
  const p = await project({ "case.vilox.ts": `import {test,fixture} from '@vilox/test';
    const resource=fixture('resource',async(ctx,use)=>{await use({count:0})});
    test.beforeEach(async ctx=>{(await ctx.use(resource)).count++});
    for(const title of ['a','b'])test(title,{requires:{}},async ctx=>{await ctx.backend.post('/events',{label:title,count:(await ctx.use(resource)).count})});` });
  try {
    const snapshot = await p.freeze();
    const outcomes = await Promise.all([p.run(snapshot, "a", "parallel-a"), p.run(snapshot, "b", "parallel-b")]);
    assert.deepEqual(outcomes.map(outcome => outcome.code), [0, 0]);
    assert.deepEqual(p.calls.filter(call => call.params.operation === "backend").map(call => call.params.params.body.count), [1, 1]);
    assert.deepEqual(new Set(p.calls.filter(call => call.params.operation === "fixture.open").map(call => call.params.attemptId)), new Set(["parallel-a", "parallel-b"]));
  } finally { await p.close(); }
});

test("a floated async native facade failure is attributed before afterEach without terminating cleanup", async () => {
  const p = await project({ "case.vilox.ts": `import {test,fixture} from '@vilox/test';${resources}
    test('unawaited-facade',{requires:{}},async ctx=>{await ctx.use(resource);void ctx.app.launch()});
    test.afterEach(async ctx=>{await ctx.backend.post('/events',{label:'after'})});` }, payload => ({
      result: payload.params.operation === "launch" ? { settlement: "settled_error" } : {},
    }));
  try {
    const outcome = await p.run(await p.freeze(), "unawaited-facade");
    assert.equal(outcome.code, 1);
    assert.deepEqual(labels(p.calls), ["fixture-setup", "after", "fixture-teardown"]);
    assert.ok(outcome.result.failures.some(failure => failure.stage === "body" && failure.code === "NATIVE_INPUT_ERROR"));
  } finally { await p.close(); }
});

const actionableCapture = sequence => ({
  obsId: `obs-${sequence}`, treeStructure: "hierarchical", captureSeq: String(sequence), deviceId: "device", appContext: "example.app",
  epoch: "epoch", providerInstance: "provider", studioInstanceId: "studio", origin: { holdId: "hold", connectionHash: "a".repeat(64) }, inputStateHash: "state", afterSettled: true,
  viewport: { physicalSize: [400, 800] },
  tree: [{ nodeId: `node-${sequence}`, id: "button", enabled: true, visible: true, bounds: [0, 100, 200, 160] }],
});

test("an unawaited Locator owns its Engine compound result before afterEach starts", async () => {
  const p = await project({ "case.vilox.ts": `import {test} from '@vilox/test';
    test('pending-locator',{requires:{}},async ctx=>{void ctx.ui.locator({id:'button'}).click()});
    test.afterEach(async ctx=>{await ctx.backend.post('/events',{label:'after'})});` }, async payload => {
      if(payload.params.operation==="native.action") {
        await new Promise(resolve=>setTimeout(resolve,30));
        return {result:nativeOutcome(payload.params,{observationRefs:["actual-full"],inputRefs:["actual-child"]})};
      }
      return {result:{}};
    });
  try {
    const outcome=await p.run(await p.freeze(),"pending-locator");
    assert.equal(outcome.code,0,outcome.output);
    assert.deepEqual(p.calls.map(call=>call.params.operation),["native.action","backend"]);
    assert.deepEqual(outcome.result.failures,[]);
  } finally {await p.close();}
});

test("cancelled floated Locator drains the Engine result before cleanup and never retries", async () => {
  let entered,release;
  const ready=new Promise(resolve=>entered=resolve),settled=new Promise(resolve=>release=resolve);
  const p=await project({"case.vilox.ts":`import {test} from '@vilox/test';
    test('cancel-locator',{requires:{}},async ctx=>{void ctx.ui.locator({id:'button'}).click()});
    test.afterEach(async ctx=>{await ctx.backend.post('/events',{label:'after'})});`},async payload=>{
      if(payload.params.operation==="native.action") {entered();await settled;return {result:nativeOutcome(payload.params,{status:"failed",code:"NATIVE_OPERATION_CANCELLED"})};}
      return {result:{}};
    });
  try {
    const outcome=await p.run(await p.freeze(),"cancel-locator","cancelled-locator",child=>void ready.then(()=>{child.kill("SIGTERM");setTimeout(release,30)}));
    assert.equal(outcome.code,1);
    assert.deepEqual(p.calls.map(call=>call.params.operation),["native.action","backend"]);
    assert.ok(outcome.result.failures.some(failure=>["CANCELLED","NATIVE_OPERATION_CANCELLED"].includes(failure.code)));
  } finally {release();await p.close();}
});

test("a floated Agent wait and its input continuation drain before afterEach", async () => {
  let sequence = 0;
  const p = await project({ "case.vilox.ts": `import {test} from '@vilox/test';
    test('pending-agent',{requires:{}},async ctx=>{void ctx.agent.waitFor(observation=>observation.captureSeq==='2',{intervalMs:25}).then(()=>ctx.ui.key('Enter'))});
    test.afterEach(async ctx=>{await ctx.backend.post('/events',{label:'after'})});` }, async payload => {
      if (payload.params.operation === "observe") return { result: actionableCapture(++sequence) };
      if (payload.params.operation === "key") await new Promise(resolve => setTimeout(resolve, 30));
      return { result: { settlement: "settled_ok" } };
    });
  try {
    const outcome = await p.run(await p.freeze(), "pending-agent");
    assert.equal(outcome.code, 0, outcome.output);
    assert.deepEqual(p.calls.map(call => call.params.operation), ["observe", "observe", "key", "backend"]);
  } finally { await p.close(); }
});

test("hooks participate in the frozen registration identity and late registrations are rejected", async () => {
  const p = await project({ "case.vilox.ts": `import {test} from '@vilox/test';test('identity',{requires:{}},async()=>{});test.beforeEach(()=>{const version='one'});` });
  try {
    const before = await p.freeze();
    await writeFile(join(p.root, "case.vilox.ts"), `import {test} from '@vilox/test';test('identity',{requires:{}},async()=>{});test.beforeEach(()=>{const version='two'});`);
    const after = await p.freeze();
    assert.notEqual(before.manifest[0].hash, after.manifest[0].hash);
    assert.throws(() => authorTest.beforeEach(() => {}), /AUTHOR_REGISTRATION_CLOSED/);
  } finally { await p.close(); }
});

test("concurrent requests for one fixture are deduplicated and a finished context cannot issue late operations", async () => {
  const p = await project({ "case.vilox.ts": `import {test} from '@vilox/test';test('placeholder',{requires:{}},async()=>{});` });
  try {
    let captured, setups = 0;
    const value = fixture("shared", async (_, use) => { setups++; await use({ count: 0 }); });
    const r = { mode: "attempt", deviceId: "fixture-device", root: p.root, tests: [], assets: {}, currentFile: "case.vilox.ts", token: "test-token", socket: join(p.root, "engine.sock"), attemptId: "local", workspaceId: "workspace", signal: new AbortController().signal, fenced: false, frozen: true };
    installRuntime(r);
    authorTest("dedupe", { requires: {} }, async ctx => {
      captured = ctx;
      const [first, second] = await Promise.all([ctx.use(value), ctx.use(value)]);
      assert.equal(first, second);
    });
    finalizeRegistrations({});
    assert.deepEqual(await executeRegistration(r.tests[0]), []);
    assert.equal(setups, 1);
    const count = p.calls.length;
    await assert.rejects(captured.backend.get("/late"), /ATTEMPT_LIFECYCLE_CLOSED/);
    assert.equal(p.calls.length, count);
  } finally { await p.close(); }
});

test("a floated direct selector input owns Engine resolution through settlement before cleanup", async () => {
  const p = await project({ "case.vilox.ts": `import {test} from '@vilox/test';
    test('direct-resolve',{requires:{}},async ctx=>{const capture=await ctx.ui.observe();void ctx.ui.tap({id:'button'},{observationId:capture.obsId})});
    test.afterEach(async ctx=>{await ctx.backend.post('/events',{label:'after'})});` }, async payload => {
    if (payload.params.operation === "observe") return { result: actionableCapture(1) };
    if (payload.params.operation === "resolve") { await new Promise(resolve => setTimeout(resolve, 30)); return { result: await fixtureResolve(actionableCapture(1))(payload.params.params) }; }
    return { result: { settlement: "settled_ok" } };
  });
  try {
    const outcome = await p.run(await p.freeze(), "direct-resolve");
    assert.equal(outcome.code, 0, outcome.output);
    assert.deepEqual(p.calls.map(call => call.params.operation), ["observe", "resolve", "tap", "backend"]);
    assert.deepEqual(p.calls[2].params.params.selector, { nodeId: "node-1" });
    assert.equal(p.calls[2].params.params.observationId, "obs-1");
  } finally { await p.close(); }
});

test("author diagnostics preserve thrown values and mark all truncation explicitly", async () => {
 const p=await project({"case.vilox.ts":`import {test} from '@vilox/test';test('large',{requires:{}},async()=>{const error=new Error('m'.repeat(5000),{cause:{code:'c'.repeat(100)}});error.stack='s'.repeat(17000);throw error});test('forged-definition',{requires:{}},async()=>{throw new Error('DEFINITION_MISMATCH: authored message')});`});
 try{
  const snapshot=await p.freeze();const large=await p.run(snapshot,"large");const failure=large.result.failures[0];
  assert.equal(failure.code,"AUTHOR_EXECUTION_ERROR");assert.equal(failure.message.length,4000);assert.equal(failure.stack.length,16000);assert.equal(failure.causeCode.length,80);assert.equal(failure.diagnosticsTruncated,true);
  const authored=await p.run(snapshot,"forged-definition","forged-definition");assert.equal(authored.result.failures[0].code,"AUTHOR_EXECUTION_ERROR");assert.equal(authored.result.failures[0].message,"DEFINITION_MISMATCH: authored message");
 }finally{await p.close();}
});

test("a floated network stop failure belongs to the author operation before cleanup",async()=>{
 for(const kind of ["record","mock"]){
  let settled=false;
  const source=`import {test} from '@vilox/test';test('stop',{requires:{}},async ctx=>{const handle=await ctx.net.${kind}(${kind==="record"?"{}":"[{id:'test',action:'mock',host:'example.test',path:'/one',status:200,body:'ok'}]"});void handle.stop()});test.afterEach(async ctx=>{await ctx.backend.post('/after',{})});`;
  const p=await project({"case.vilox.ts":source},payload=>{
   const operation=payload.params.operation;
   if(operation==="net.record.start")return {result:{recordingId:"record",bindingId:"binding",attemptId:"attempt",state:"recording",startedAt:new Date().toISOString(),afterSeq:0,count:0,evidenceRefs:[]}};
   if(operation==="net.mock")return {result:{mockId:"mock",bindingId:"binding",version:"1",rulesHash:"a".repeat(64),ruleRevision:"rule"}};
   if(operation==="net.record.stop"||operation==="net.unmock"){settled=true;return {error:{code:"NETWORK_STOP_EXPECTED_FAILURE"}}}
   if(operation==="backend")assert.equal(settled,true,"afterEach ran before the stop receipt");
   return {result:{}};
  });
  try{
   const outcome=await p.run(await p.freeze(),"stop");
   assert.equal(outcome.code,1,outcome.output);
   assert.ok(outcome.result.failures.some(failure=>failure.stage==="operation"&&failure.code==="NETWORK_STOP_EXPECTED_FAILURE"),JSON.stringify(outcome.result));
  }finally{await p.close()}
 }
});
