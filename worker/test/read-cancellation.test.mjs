import test from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import { getEventListeners } from "node:events";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { nativeOutcome } from "./native-host.mjs";
import { installRuntime, makeContext, executeRegistration } from "../dist/index.js";

function deferred() {
  let resolve;
  const promise = new Promise(ready => { resolve = ready; });
  return { promise, resolve };
}
async function bounded(promise) {
  let timer;
  try {
    return await Promise.race([promise, new Promise((_, reject) => {
      timer = setTimeout(() => reject(new Error("test request did not finish")), 3000);
    })]);
  } finally { clearTimeout(timer); }
}
async function engine(t, handle = () => {}) {
  const root = await mkdtemp(join(tmpdir(), "vilox-read-cancel-"));
  const socket = join(root, "rpc.sock"), calls = [], arrived = deferred();
  const server = http.createServer((request, response) => {
    let body = "";
    request.on("data", chunk => body += chunk);
    request.on("end", () => {
      const closed = deferred();
      const call = { payload: JSON.parse(body), request, response, closed: closed.promise };
      response.once("close", () => closed.resolve());
      calls.push(call);
      arrived.resolve(call);
      handle(call);
    });
  });
  await new Promise(resolve => server.listen(socket, resolve));
  t.after(async () => {
    server.closeAllConnections();
    await new Promise(resolve => server.close(resolve));
    await rm(root, { recursive: true, force: true });
  });
  const state = (attemptId = "attempt", controller = new AbortController()) => ({
    mode: "attempt", deviceId: "fixture-device", root, tests: [], assets: {}, currentFile: "read.vilox.ts",
    execution: { phase: "body", index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: [] },
    signal: controller.signal, fenced: false, frozen: true, token: "test-token", socket,
    workspaceId: "workspace", attemptId,
    projectConfig: { run: { timeouts: { actionability: "150ms" } } },
  });
  async function context(runtime) {
    installRuntime(runtime);
    const value = await makeContext({ options: { requires: {} } });
    t.after(value.cleanup);
    return value.context;
  }
  return { root, calls, arrived: arrived.promise, state, context };
}
const reply = (call, result) => call.response.end(JSON.stringify({ result }));
const noPending = async state => {
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(state.execution.pending.size, 0, "cancelled HTTP read remained in the attempt drain");
  assert.equal(state.fenced, false, "a cancelled pure read fenced native input");
};
const onlyObserve = calls => {
  assert.equal(calls.length, 1, "cancelled wait retried a read or dispatched an input");
  assert.equal(calls[0].payload.params.operation, "observe");
  assert.deepEqual(calls[0].payload.params.params, { projection: "combined" }, "only capture content belongs in the RPC payload");
};

test("pre-aborted observation sends no HTTP request and preserves the exact reason", async t => {
  const host = await engine(t), state = host.state(), context = await host.context(state);
  const controller = new AbortController(), reason = new Error("caller stopped the read");
  controller.abort(reason);
  await assert.rejects(context.ui.observe({ signal: controller.signal }), error => error === reason);
  await noPending(state);
  assert.deepEqual(host.calls, []);
  assert.equal(getEventListeners(controller.signal, "abort").length, 0);
});

test("observation abort closes its held response and leaves another device request intact", async t => {
  const secondArrived = deferred();
  const host = await engine(t, call => { if (call.payload.params.attemptId === "device-b") secondArrived.resolve(call); });
  const first = host.state("device-a"), second = host.state("device-b");
  const a = await host.context(first), b = await host.context(second), controller = new AbortController();
  const reason = new Error("stop only device-a observation");
  installRuntime(first);
  const cancelled = assert.rejects(a.ui.observe({ signal: controller.signal }), error => error === reason);
  const firstCall = await bounded(host.arrived);
  installRuntime(second);
  const observed = b.ui.observe();
  const secondCall = await bounded(secondArrived.promise);
  controller.abort(reason);
  await bounded(cancelled);
  await bounded(firstCall.closed);
  assert.equal(firstCall.response.writableFinished, false);
  assert.equal(firstCall.request.socket.destroyed, true);
  assert.equal(secondCall.request.socket.destroyed, false);
  assert.equal(secondCall.response.destroyed, false);
  reply(secondCall, { obsId: "device-b-normal-read" });
  assert.deepEqual(await bounded(observed), { obsId: "device-b-normal-read" });
  await noPending(first); await noPending(second);
  assert.equal(host.calls.length, 2);
  assert.equal(getEventListeners(controller.signal, "abort").length, 0);
  assert.deepEqual(firstCall.payload.params.params, { projection: "combined" });
});

test("abort closes an observation whose response body is incomplete", async t => {
  const host = await engine(t, call => { call.response.writeHead(200); call.response.write('{"result":'); });
  const state = host.state(), context = await host.context(state), controller = new AbortController();
  const reason = new Error("cancel response body");
  const cancelled = assert.rejects(context.ui.observe({ signal: controller.signal }), error => error === reason);
  const call = await bounded(host.arrived);
  controller.abort(reason);
  await bounded(cancelled); await bounded(call.closed);
  assert.equal(call.response.writableFinished, false);
  await noPending(state); onlyObserve(host.calls);
});

const waits = {
  actionable: context => context.ui.getByTestId("button").click(),
  scroll: context => context.ui.getByTestId("end").scrollIntoViewIfNeeded({ timeoutMs: 150 }),
  collect: context => context.ui.getByTestId("row").collect({
    container: context.ui.getByTestId("list"), start: context.ui.getByTestId("start"),
    end: context.ui.getByTestId("end"), fields: { key: { attribute: "id" } }, stableKey: "key", timeoutMs: 150,
  }),
};
for (const [name, wait] of Object.entries(waits)) {
  for (const external of [false,true]) {
    test(`${name} drains its one Engine-owned deadline/cancellation result`,async t=>{
      const host=await engine(t),controller=new AbortController(),state=host.state("attempt",controller);
      const context=await host.context(state);
      let finished=false;
      const operation=wait(context).finally(()=>{finished=true});
      const outcome=assert.rejects(operation,error=>error.code===(external?"NATIVE_OPERATION_CANCELLED":"NATIVE_OPERATION_TIMEOUT"));
      const call=await bounded(host.arrived);
      assert.equal(call.payload.params.operation,name==="actionable"?"native.action":`native.${name}`);
      assert.equal(call.payload.params.params.timeoutMs,150);
      if(external)controller.abort();
      await new Promise(resolve=>setImmediate(resolve));
      assert.equal(finished,false,"Worker returned before Engine settled its owned operation");
      assert.equal(call.request.socket.destroyed,false);
      const partial={coverage:"partial",reason:external?"aborted":"timeout",range:{startObserved:false,endObserved:false,direction:"up"},pages:0,rows:[],observationIds:[]};
      reply(call,nativeOutcome(call.payload.params,{status:"failed",code:external?"NATIVE_OPERATION_CANCELLED":"NATIVE_OPERATION_TIMEOUT",...(name==="collect"?{collect:partial}:{})}));
      await bounded(outcome);await bounded(call.closed);await noPending(state);
      assert.equal(host.calls.length,1,"Worker retried an owned operation");
      assert.equal(getEventListeners(controller.signal,"abort").length,0);
    });
  }
}

test("normal observation removes the local abort listener and returns the Engine result", async t => {
  const host = await engine(t, call => reply(call, { obsId: "current", tree: [] }));
  const state = host.state(), context = await host.context(state), controller = new AbortController();
  assert.deepEqual(await context.ui.observe({ signal: controller.signal }), { obsId: "current", tree: [] });
  await bounded(host.calls[0].closed);
  assert.equal(getEventListeners(controller.signal, "abort").length, 0);
  controller.abort();
  await noPending(state); onlyObserve(host.calls);
});

test("already dispatched native input still waits for settlement after the attempt signal aborts", async t => {
  const host = await engine(t), controller = new AbortController(), state = host.state("attempt", controller);
  const context = await host.context(state);
  let finished = false;
  const input = context.ui.key("Enter").then(result => { finished = true; return result; });
  const call = await bounded(host.arrived);
  controller.abort();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(finished, false, "attempt abort bypassed native settlement");
  assert.equal(call.request.socket.destroyed, false);
  reply(call, { settlement: "settled_ok", inputId: call.payload.params.params.inputId });
  assert.equal((await bounded(input)).settlement, "settled_ok");
  await noPending(state);
  assert.equal(host.calls.length, 1);
  assert.equal(call.payload.params.operation, "key");
});

test("an Engine timeout drains before lifecycle cleanup",async t=>{
  const host=await engine(t,call=>reply(call,nativeOutcome(call.payload.params,{status:"failed",code:"NATIVE_OPERATION_TIMEOUT"})));
  const state=host.state();delete state.execution;installRuntime(state);
  let after=false;
  const failures=await bounded(executeRegistration({options:{requires:{}},hooks:[{stage:"afterEach",fn:async()=>{after=true}}],fn:context=>context.ui.getByTestId("button").click()}));
  assert.deepEqual(failures.map(({stage,index,code})=>({stage,index,code})),[{stage:"body",index:0,code:"NATIVE_OPERATION_TIMEOUT"}]);
  assert.equal(after,true);await bounded(host.calls[0].closed);await noPending(state);
  assert.equal(host.calls.length,1);assert.equal(host.calls[0].payload.params.operation,"native.action");
  assert.equal(state.execution.phase,"closed");
});
