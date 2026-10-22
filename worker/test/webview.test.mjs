import test from "node:test";
import assert from "node:assert/strict";
import { createWebViews, webAssertion, WebWaitError } from "../dist/webview.js";

function fixture() {
  const calls = [], inputs = [], bindings = new Map(); let next = 0;
  const controller = new AbortController(), pending = new Set();
  const run = action => {
    const job = action(); pending.add(job);
    void job.then(() => pending.delete(job), () => pending.delete(job));
    return job;
  };
  let override = {}, failInput, readHook, inputHook;
  const read = async (operation, params = {}) => {
    calls.push({ operation, params });
    if (readHook) await readHook(operation);
    if (operation === "web.targets") return [{ targetId: "page", app: "dev.vilox.demo", url: "https://fixture.invalid/", title: "fixture" }];
    if (operation === "web.bind") {
      const binding = { contextId: `context-${++next}`, deviceId: "device", app: "dev.vilox.demo", targetId: "page", url: params.url, documentId: "document", rootPath: params.rootPath ?? [], epoch: "1", providerInstance: "native", nativeObservationId: "obs" };
      bindings.set(binding.contextId, binding); return binding;
    }
    if (operation === "web.inspect") return {
      binding: { ...bindings.get(params.contextId), ...override.binding }, captureId: "capture", complete: true, total: 1, evidenceRef: "evidence",
      elements: [{ nodeId: "node", tag: "INPUT", id: "name", text: "Name", textComplete: true, value: "Vilox", valueAvailable: true, sensitive: false, enabled: true, visible: true, editable: true, focused: true, bounds: { x: 10, y: 20, width: 100, height: 40 }, ...override.element }],
      ...override.inspection,
    };
    if (operation === "check.web") return { status: "pass" };
    throw new Error(`unexpected op ${operation}`);
  };
  const input = async (operation, params) => { inputs.push({ operation, params }); if (inputHook) await inputHook(operation, params); if (failInput) throw failInput; return { settlement: "settled_ok" }; };
  return { web: createWebViews(read, input, { run, signal: controller.signal }), calls, inputs, pending, controller,
    set(value) { override = value; }, fail(value) { failInput = value; }, onRead(value) { readHook = value; }, onInput(value) { inputHook = value; } };
}

test("DOM writes use one Engine admission with capture and native observation identity", async () => {
  const f = fixture(), page = await f.web.page({ url: "https://fixture.invalid/" });
  await page.getByTestId("web-name").fill("Vilox");
  assert.deepEqual(f.inputs, [{ operation: "web.fill", params: { contextId: "context-1", captureId: "capture", selector: { steps: [{ kind: "testId", value: "web-name" }] }, observationId: "obs", text: "Vilox" } }]);
  assert.deepEqual(f.calls.map(call => call.operation), ["web.bind", "web.inspect"]);
  f.fail(new Error("INPUT_UNCERTAIN"));
  await assert.rejects(page.getByTestId("web-submit").click(), /INPUT_UNCERTAIN/);
  assert.equal(f.inputs.length, 2, "an uncertain command is not retried");
});

test("password, disabled, ambiguity and truncated reads cannot become actionable", async () => {
  const f = fixture(), page = await f.web.page({ url: "https://fixture.invalid/" }), field = page.getByTestId("web-name");
  for (const element of [{ sensitive: true, valueAvailable: false }, { enabled: false }, { editable: false }]) {
    f.set({ element }); await assert.rejects(field.fill("x"), /NOT_ACTIONABLE/);
  }
  f.set({ inspection: { complete: false, total: 1001 } });
  await assert.rejects(field.count(), /INCOMPLETE/);
  await assert.rejects(field.click(), /AMBIGUOUS/);
  f.set({ element: { valueAvailable: false, value: undefined } }); await assert.rejects(field.inputValue(), /PROTECTED_OR_UNAVAILABLE/);
  assert.equal(f.inputs.length, 0);
});

test("offscreen DOM input scrolls through Engine and uses a fresh capture before activation", async () => {
  const f = fixture(), page = await f.web.page({ url: "https://fixture.invalid/" });
  f.set({ element: { visible: false } });
  f.onInput(operation => {
    if (operation === "web.scroll") f.set({ inspection: { captureId: "after-scroll" }, binding: { nativeObservationId: "after-scroll-obs" } });
  });
  await page.getByTestId("below-fold").click();
  assert.deepEqual(f.inputs.map(call => [call.operation, call.params.captureId, call.params.observationId]), [
    ["web.scroll", "capture", "obs"], ["web.click", "after-scroll", "after-scroll-obs"],
  ]);
  assert.equal(f.calls.filter(call => call.operation === "web.inspect").length, 2);
  assert.equal(f.pending.size, 0);
});

test("a scroll that cannot expose the target never activates it or loops", async () => {
  const f = fixture(), page = await f.web.page({ url: "https://fixture.invalid/" });
  f.set({ element: { visible: false } });
  await assert.rejects(page.getByTestId("hidden").click(), /NOT_ACTIONABLE/);
  assert.deepEqual(f.inputs.map(call => call.operation), ["web.scroll"]);
  assert.equal(f.calls.filter(call => call.operation === "web.inspect").length, 2);
});

test("lost scroll receipts and cancellation cannot dispatch a later DOM activation", async () => {
  for (const mode of ["unknown", "cancel"]) {
    const f = fixture(), page = await f.web.page({ url: "https://fixture.invalid/" });
    f.set({ element: { visible: false } });
    f.onInput(() => {
      if (mode === "cancel") f.controller.abort();
      else throw new Error("INPUT_UNCERTAIN");
    });
    await assert.rejects(page.getByTestId("below-fold").fill("Vilox"), mode === "cancel" ? /WEB_WAIT_ABORTED/ : /INPUT_UNCERTAIN/);
    assert.deepEqual(f.inputs.map(call => call.operation), ["web.scroll"]);
    assert.equal(f.calls.filter(call => call.operation === "web.inspect").length, 1);
  }
});

test("DOM assertions are independent Engine checks, including negation", async () => {
  const f = fixture(), page = await f.web.page({ url: "https://fixture.invalid/" }), field = page.getByTestId("web-result");
  await webAssertion(field, "result").toHaveText("Submitted: Vilox");
  await webAssertion(field, "disabled").not.toBeEnabled();
  assert.deepEqual(f.calls.filter(call => call.operation === "check.web").map(call => call.params), [
    { obligationId: "result", contextId: "context-1", selector: { steps: [{ kind: "testId", value: "web-result" }] }, matcher: "text", expected: "Submitted: Vilox", negated: false, timeoutMs: 10000 },
    { obligationId: "disabled", contextId: "context-1", selector: { steps: [{ kind: "testId", value: "web-result" }] }, matcher: "enabled", expected: true, negated: true, timeoutMs: 10000 },
  ]);
  assert.equal(f.inputs.length, 0);
});

test("frames and shadow roots stay bound to their parent document and explicit root path", async () => {
  const f = fixture(), page = await f.web.page({ url: "https://fixture.invalid/" });
  const frame = await page.frame("#frame", "about:srcdoc"), shadow = await frame.shadow("#shadow");
  assert.deepEqual(shadow.binding.rootPath, [{ kind: "frame", selector: "#frame", expectedUrl: "about:srcdoc" }, { kind: "shadow", selector: "#shadow" }]);
  assert.equal(f.calls.filter(call => call.operation === "web.bind")[2].params.parentContextId, frame.binding.contextId);
  f.set({ binding: { documentId: "replacement" } });
  await assert.rejects(page.getByTestId("web-name").inputValue(), /CONTEXT_CHANGED/);
  f.set({ binding: { app: "other.app" } });
  await assert.rejects(page.getByTestId("web-name").inputValue(), /CONTEXT_CHANGED/);
  f.set({ binding: { epoch: "2" } });
  await assert.rejects(page.getByTestId("web-name").inputValue(), /CONTEXT_CHANGED/);
});

test("selector limits are canonical and explicit indexing never hides ambiguity", async () => {
  const f = fixture(), page = await f.web.page({ url: "https://fixture.invalid/" });
  assert.throws(() => page.getByTestId("x").nth(-1), /INDEX_INVALID/);
  assert.throws(() => page.getByTestId("x").nth(1000), /INDEX_INVALID/);
  let locator = page.locator("section");
  for (let n = 1; n < 16; n++) locator = locator.locator("div");
  assert.throws(() => locator.locator("button"), /SELECTOR_REQUIRED/);
  assert.equal(f.inputs.length, 0);
});

test("Web wait remains owned throughout its interval and cancellation stops new reads", async () => {
  const f = fixture(), page = await f.web.page({ url: "https://fixture.invalid/" });
  f.set({ element: { visible: false } });
  const waiting = page.getByTestId("button").waitFor({ timeoutMs: 1000 });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(f.calls.filter(call => call.operation === "web.inspect").length, 1);
  assert.equal(f.pending.size, 1);
  f.controller.abort("private cancellation reason");
  await assert.rejects(waiting, error => error instanceof WebWaitError && error.code === "WEB_WAIT_ABORTED" && error.message === "WEB_WAIT_ABORTED");
  assert.equal(f.pending.size, 0);
  assert.equal(f.calls.filter(call => call.operation === "web.inspect").length, 1);
  await assert.rejects(page.getByTestId("button").waitFor(), error => error.code === "WEB_WAIT_ABORTED");
  assert.equal(f.calls.filter(call => call.operation === "web.inspect").length, 1);
});

test("Web wait deadline bounds an unresponsive inspection and ignores its late result", async () => {
  const f = fixture(), page = await f.web.page({ url: "https://fixture.invalid/" });
  let finish;
  const pendingRead = new Promise(resolve => { finish = resolve; });
  f.onRead(operation => operation === "web.inspect" ? pendingRead : undefined);
  await assert.rejects(page.getByTestId("button").waitFor({ timeoutMs: 25 }), error => error instanceof WebWaitError && error.code === "WEB_WAIT_TIMEOUT");
  assert.equal(f.calls.filter(call => call.operation === "web.inspect").length, 1);
  assert.equal(f.pending.size, 0);
  finish();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(f.calls.filter(call => call.operation === "web.inspect").length, 1);
  assert.equal(f.inputs.length, 0);
});

test("Web mutation is owned from inspection through input and never dispatches after pre-input cancellation", async () => {
  const f = fixture(), page = await f.web.page({ url: "https://fixture.invalid/" });
  let finish;
  const pendingRead = new Promise(resolve => { finish = resolve; });
  f.onRead(operation => operation === "web.inspect" ? pendingRead : undefined);
  const clicking = page.getByTestId("button").click();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(f.pending.size, 1);
  f.controller.abort();
  assert.equal(f.pending.size, 1, "the original read still belongs to the operation until it drains");
  finish();
  await assert.rejects(clicking, error => error.code === "WEB_WAIT_ABORTED");
  assert.equal(f.inputs.length, 0);
  assert.equal(f.pending.size, 0);
});

test("cancellation after the Web input boundary waits for its actual receipt and cannot retry it", async () => {
  const f = fixture(), page = await f.web.page({ url: "https://fixture.invalid/" });
  let finish;
  f.onInput(() => new Promise(resolve => { finish = resolve; }));
  const clicking = page.getByTestId("button").click();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(f.inputs.length, 1);
  assert.equal(f.pending.size, 1);
  f.controller.abort();
  assert.equal(f.pending.size, 1);
  finish();
  assert.deepEqual(await clicking, { settlement: "settled_ok" });
  assert.equal(f.inputs.length, 1);
  assert.equal(f.pending.size, 0);
});

test("Web lifecycle injection and bounded wait options are mandatory", async () => {
  assert.throws(() => createWebViews(async () => [], async () => {}), /AUTHOR_OPERATION_LIFECYCLE_REQUIRED/);
  const f = fixture(), page = await f.web.page({ url: "https://fixture.invalid/" });
  const before = f.calls.length;
  for (const options of [{ timeoutMs: 0 }, { timeoutMs: 120001 }, { timeoutMs: NaN }, { state: "unknown" }])
    await assert.rejects(page.getByTestId("button").waitFor(options), error => error.code === "WEB_WAIT_INVALID");
  assert.equal(f.calls.length, before);
});
