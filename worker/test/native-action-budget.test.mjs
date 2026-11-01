import test from "node:test";
import assert from "node:assert/strict";
import { finalizeRegistrations, installRuntime, makeContext } from "../dist/index.js";
import { nativeHost, nativeOutcome } from "./native-host.mjs";

test("scroll authoring preserves an explicit long budget and omits an undeclared swipe limit", async () => {
  await nativeHost(async (context, calls) => {
    const target = context.ui.getByTestId("row_4999");
    await target.scrollIntoViewIfNeeded();
    await target.scrollIntoViewIfNeeded({ maxSwipes: 400, timeoutMs: 200000 });
    await target.scrollIntoViewIfNeeded({ maxSwipes: 0 });
    assert.equal(calls.length, 3);
    assert.equal(Object.hasOwn(calls[0].params, "maxSwipes"), false);
    assert.equal(calls[0].params.timeoutMs, 30000);
    assert.equal(calls[1].params.maxSwipes, 400);
    assert.equal(calls[1].params.timeoutMs, 200000);
    assert.equal(calls[2].params.maxSwipes, 0);
  });
});

test("long press and double tap each author exactly one atomic input operation", async () => {
  await nativeHost(async (context, calls) => {
    const target = context.ui.getByTestId("gesture_target");
    await target.longPress({ durationMs: 1200, timeoutMs: 200000 });
    await target.doubleTap();
    await target.longPress();
    assert.equal(calls.length, 3);
    assert.ok(calls.every(call => call.operation === "native.action"));
    assert.deepEqual(calls.map(call => call.params.action), ["longPress", "doubleTap", "longPress"]);
    assert.equal(calls[0].params.durationMs, 1200);
    assert.equal(calls[0].params.timeoutMs, 200000);
    assert.equal(Object.hasOwn(calls[1].params, "durationMs"), false);
    assert.equal(calls[1].params.timeoutMs, context.timeouts.actionabilityMs);
    assert.equal(calls[2].params.durationMs, 1500);
  });
});

test("atomic gesture uncertainty fences subsequent input without a host replay", async () => {
  await nativeHost(async (context, calls) => {
    const target = context.ui.getByTestId("gesture_target");
    await assert.rejects(target.doubleTap(), /NATIVE_EXECUTION_INTERRUPTED/);
    await assert.rejects(target.longPress(), /INPUT_FENCED/);
    assert.equal(calls.length, 1);
  }, request => nativeOutcome(request, { status: "interrupted", code: "NATIVE_EXECUTION_INTERRUPTED" }));
});

test("project actionability preserves long author budgets and rejects inexact milliseconds", async () => {
  await nativeHost(async () => {
    assert.doesNotThrow(() => finalizeRegistrations({ run: { timeouts: { actionability: "200s" } } }));
    assert.doesNotThrow(() => finalizeRegistrations({ run: { timeouts: { actionability: "9223372036855ms" } } }));
    assert.throws(() => finalizeRegistrations({ run: { timeouts: { actionability: "9007199254740992ms" } } }), /INVALID_ACTIONABILITY_BUDGET/);
  });
});


test("attempt context exposes a fixed bound device identity without an observation", async () => {
  await nativeHost(async (context, calls, state) => {
    assert.equal(context.deviceId, "fixture-device");
    assert.equal(Reflect.set(context, "deviceId", "forged"), false);
    state.deviceId = "later-runtime-change";
    assert.equal(context.deviceId, "fixture-device");
    assert.equal(calls.length, 0);
  });
});

test("attempt context requires its explicit device binding", async () => {
  for (const deviceId of [undefined, "", "   "]) {
    installRuntime({ mode: "attempt", deviceId, root: "/isolated", tests: [], assets: {}, currentFile: "identity.vilox.ts", signal: new AbortController().signal, fenced: false, frozen: true });
    await assert.rejects(makeContext({ options: { requires: {} } }), /ATTEMPT_DEVICE_ID_REQUIRED/);
  }
});

test("all native action facades preserve explicit app, verification and capture without a second RPC", async () => {
  await nativeHost(async (context,calls) => {
    const target=context.ui.getByTestId("target"), other=context.ui.getByTestId("other");
    const options={app:"other.authorized.app",capture:"afterScreenshot",verify:{kind:"appears",selector:{id:"result"}},timeoutMs:7654};
    // Verification uses the generated native contract, never a Worker-side read.
    await target.click(options);await target.longPress({...options,durationMs:999});await target.doubleTap(options);
    await target.fill("text",options);await target.clear(options);await target.type("append",options);
    await target.check(options);await target.uncheck(options);await target.dragTo(other,options);await target.pinch(1.2,options);await target.scroll("up",options);
    assert.equal(calls.length,11);
    for(const call of calls){assert.equal(call.operation,"native.action");assert.equal(call.params.app,options.app);assert.equal(call.params.timeoutMs,7654);assert.deepEqual(call.params.verify,options.verify);assert.equal(call.params.capture,"afterScreenshot");}
    await target.click();
    assert.equal(Object.hasOwn(calls.at(-1).params,"app"),false,"Engine owns current foreground App selection");
  });
});

test("scroll and collection propagate their declared app scope to the owning Engine operation", async()=>{
 await nativeHost(async(context,calls)=>{
  const row=context.ui.getByTestId("row"),container=context.ui.getByTestId("list");
  await row.scrollIntoViewIfNeeded({app:"permitted.app",verify:{kind:"appears",selector:{id:"row"}},capture:"afterTreeDiff",container});
  await row.collect({app:"permitted.app",container,start:row,end:row,fields:{id:{attribute:"id"}},stableKey:"id"});
  assert.deepEqual(calls.map(c=>c.operation),["native.scroll","native.collect"]);
  assert.equal(calls[0].params.app,"permitted.app");assert.equal(calls[0].params.capture,"afterTreeDiff");assert.deepEqual(calls[0].params.container,{id:"list"});
  assert.equal(calls[1].params.app,"permitted.app");
 },request=>nativeOutcome(request,request.operation==="native.collect"?{collect:{coverage:"complete",reason:"",range:{startObserved:true,endObserved:true,direction:"up"},pages:1,rows:[],observationIds:[]}}:{}));
});

test("app author selectors share atomic Locator semantics and explicit App ownership", async () => {
  await nativeHost(async (context, calls) => {
    await context.app.getByTestId("submit").tap({ app: "authorized.other", capture: "afterTreeDiff" });
    await context.app.getByRole("textField", { name: "Account" }).fill("9007199254740993 Ω🙂");
    await context.app.getByText("Open").tap();
    assert.deepEqual(calls.map(call => call.operation), ["native.action", "native.action", "native.action"]);
    assert.deepEqual(calls[0].params.selector, { id: "submit" });
    assert.equal(calls[0].params.app, "authorized.other");
    assert.equal(calls[0].params.capture, "afterTreeDiff");
    assert.deepEqual(calls[1].params.selector, { role: "textField", label: "Account" });
    assert.equal(calls[1].params.text, "9007199254740993 Ω🙂");
    assert.equal(calls[1].params.replace, true);
    assert.equal(Object.hasOwn(calls[1].params, "app"), false);
    assert.deepEqual(context.app.locator({ id: "a" }).selector, context.ui.locator({ id: "a" }).selector);
  });
});
