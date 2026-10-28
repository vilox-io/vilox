import { before, after, test } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
let directory, createAppManagement, StudioError, terminalLocator;
before(async () => {
  directory = await mkdtemp(join(tmpdir(), "vilox-app-management-"));
  const output = join(directory, "apps.mjs");
  await build({ stdin: { contents: 'export { createAppManagement, terminalLocator } from "./features/AppManagement"; export { StudioError } from "./bridge";', resolveDir: resolve("src"), loader: "ts" }, outfile: output, bundle: true, platform: "node", format: "esm" });
  ({ createAppManagement, StudioError, terminalLocator } = await import(pathToFileURL(output).href));
});
after(async () => { if (directory) await rm(directory, { recursive: true }); });
function harness(invoke) {
  let context = { deviceId: "device-a", online: true }, view;
  const saved = new Map(), calls = [];
  const storage = { getItem: key => saved.get(key) ?? null, setItem: (key, value) => saved.set(key, value) };
  const controller = createAppManagement(() => context, value => { view = value; }, storage, async (...args) => {
    calls.push(args); return invoke(...args);
  });
  controller.select();
  return { controller, calls, storage, saved, view: () => view, select: patch => { context = { ...context, ...patch }; controller.select(); } };
}
function receipt(method, params, patch = {}) {
  return { operationId: "app-original", deviceId: params.deviceId, workspaceId: "", action: method.replace("device.app.", ""),
    appId: params.appId, state: "settled_ok", ...patch };
}
function deferred() { let resolve; const promise = new Promise(done => { resolve = done; }); return { resolve, promise }; }

test("manual release preserves unknown, requires the exact confirmed operation and permits a new request", async () => {
  const original = receipt("device.app.install", { deviceId: "device-a" }, { state: "unknown", resolution: "unresolved" });
  const released = { ...original, resolution: "manually_released", receiptId: "app_release_original" };
  const ui = harness(async (method, workspace, params) => {
    if (method === "device.app.releaseUnknown") {
      assert.equal(workspace, ""); assert.deepEqual(params, { operationId: original.operationId }); return released;
    }
    return method === "device.app.install" ? original : receipt(method, params);
  });
  await ui.controller.execute("install", { file: "/Users/test/App.ipa" });
  await assert.rejects(ui.controller.releaseUnknown("another-operation"), /原操作已变化/);
  assert.equal(ui.calls.length, 1);
  await ui.controller.releaseUnknown(original.operationId);
  assert.equal(ui.view().operation.state, "unknown");
  assert.equal(terminalLocator(ui.view().locator, ui.view().operation), true);
  await ui.controller.execute("launch", { appId: "dev.demo" });
  assert.deepEqual(ui.calls.map(call => call[0]), ["device.app.install", "device.app.releaseUnknown", "device.app.launch"]);
});

test("a lost release response requires querying the original and never replays the install", async () => {
  const original = receipt("device.app.install", { deviceId: "device-a" }, { state: "unknown", resolution: "unresolved" });
  const ui = harness(async method => {
    if (method === "device.app.install") return original;
    if (method === "device.app.releaseUnknown") throw new Error("connection lost");
    assert.equal(method, "device.operation.get");
    return { result: { ...original, resolution: "manually_released", receiptId: "app_release_original" } };
  });
  await ui.controller.execute("install", { file: "/Users/test/App.ipa" });
  await ui.controller.releaseUnknown(original.operationId);
  assert.equal(terminalLocator(ui.view().locator, ui.view().operation), false);
  await assert.rejects(ui.controller.execute("install", { file: "/Users/test/App.ipa" }), /原 App 操作/);
  await ui.controller.readOriginal();
  assert.equal(ui.view().operation.state, "unknown");
  assert.equal(terminalLocator(ui.view().locator, ui.view().operation), true);
  assert.deepEqual(ui.calls.map(call => call[0]), ["device.app.install", "device.app.releaseUnknown", "device.operation.get"]);
});

test("App operations are independent of a workspace and uninstall requires a distinct confirmation", async () => {
  const ui = harness(async (method, workspace, params) => receipt(method, params));
  for (const [action, params] of [["install", { file: "/Users/test/App.apk" }], ["launch", { appId: "dev.demo" }], ["terminate", { appId: "dev.demo" }]]) {
    await ui.controller.execute(action, params);
    assert.equal(ui.view().operation.state, "settled_ok");
    const [method, workspace, sent, requestId] = ui.calls.at(-1);
    assert.equal(method, "device.app." + action); assert.equal(workspace, "");
    assert.deepEqual(sent, { ...params, deviceId: "device-a" }); assert.ok(requestId);
    assert.equal(JSON.parse(ui.saved.get("vilox:app-operation:device-a")).request.requestId, requestId);
  }
  await assert.rejects(ui.controller.execute("uninstall", { appId: "dev.demo" }), /明确确认/);
  assert.equal(ui.calls.length, 3);
  await ui.controller.execute("uninstall", { appId: "dev.demo" }, true);
  assert.equal(ui.calls.at(-1)[0], "device.app.uninstall");
});

test("a lost install response is recovered through its request and original operation without replay", async () => {
  let stage = 0;
  const ui = harness(async (method, workspace, params) => {
    assert.equal(workspace, "");
    if (stage++ === 0) throw new Error("connection lost");
    if (method === "request.status") return { status: "complete", result: { error: { code: "APP_OPERATION_RESULT_UNCONFIRMED", message: "unknown", data: { operationId: "app-original" } } } };
    assert.equal(method, "device.operation.get"); assert.deepEqual(params, { operationId: "app-original" });
    return { result: receipt("device.app.install", { deviceId: "device-a" }) };
  });
  await ui.controller.execute("install", { file: "/Users/test/App.hap" });
  assert.equal(ui.view().locator.operationId, undefined);
  await assert.rejects(ui.controller.execute("install", { file: "/Users/test/App.hap" }), /原 App 操作/);
  await ui.controller.readOriginal();
  assert.equal(ui.view().operation.state, "settled_ok");
  assert.deepEqual(ui.calls.map(call => call[0]), ["device.app.install", "request.status", "device.operation.get"]);
});

test("changing device or going offline rejects late results without overwriting the new owner", async () => {
  const pending = deferred();
  const ui = harness(async () => pending.promise);
  const started = ui.controller.execute("launch", { appId: "dev.demo" });
  ui.select({ deviceId: "device-b" }); pending.resolve(receipt("device.app.launch", { deviceId: "device-a", appId: "dev.demo" }));
  await started; assert.equal(ui.view().deviceId, "device-b"); assert.equal(ui.view().operation, undefined);
  assert.ok(ui.saved.has("vilox:app-operation:device-a"));
  ui.select({ deviceId: "device-a", online: false }); assert.equal(ui.view().locator.deviceId, "device-a");
  await ui.controller.readOriginal(); assert.equal(ui.calls.length, 1);
});

test("original pending or mismatched receipts cannot release the client mutation fence", async () => {
  const ui = harness(async (method, workspace, params) => {
    if (method === "device.app.launch") return receipt(method, params, { state: "unknown" });
    return receipt("device.app.launch", { deviceId: "other", appId: "dev.demo" });
  });
  await ui.controller.execute("launch", { appId: "dev.demo" });
  await ui.controller.readOriginal(); assert.match(ui.view().error, /不一致/);
  await assert.rejects(ui.controller.execute("terminate", { appId: "dev.demo" }), /原 App 操作/);
  assert.equal(ui.calls.length, 2);
});

test("local locator storage failures stop dispatch and corrupt records are never overwritten", async () => {
  const ui = harness(async () => assert.fail("must not dispatch"));
  ui.storage.setItem = () => { throw new Error("storage unavailable"); };
  await assert.rejects(ui.controller.execute("launch", { appId: "dev.demo" }), /storage/); assert.equal(ui.calls.length, 0);
  ui.saved.set("vilox:app-operation:device-a", "broken JSON"); ui.select({});
  assert.equal(ui.view().storageUnconfirmed, true);
  await assert.rejects(ui.controller.execute("launch", { appId: "dev.demo" }), /原操作记录/); assert.equal(ui.calls.length, 0);
});

test("the platform-scoped App inventory is labeled as partial and cannot borrow another device", async () => {
  const ui = harness(async () => ({ deviceId: "device-a", apps: [{ appId: "dev.demo", name: "Demo" }], scope: "user-visible", complete: false, source: "platform tool", observedAt: "now" }));
  await ui.controller.list(); assert.equal(ui.view().inventory.complete, false);
  assert.deepEqual(ui.calls, [["device.app.list", "", { deviceId: "device-a" }]]);
});

test("an explicit admission rejection retains its original locator and reload permits a new action without a fake AppOperation", async () => {
  let rejected = true;
  const ui = harness(async (method, workspace, params) => {
    if (rejected) throw new StudioError("DEVICE_BUSY", "device busy", { appAdmission: "rejected_before_effect" });
    return receipt(method, params);
  });
  await ui.controller.execute("launch", { appId: "dev.demo" });
  const original = ui.view().locator;
  assert.equal(original.admissionRejected, true); assert.equal(original.errorCode, "DEVICE_BUSY");
  assert.equal(ui.view().operation, undefined); assert.equal(terminalLocator(original), true);
  assert.equal(JSON.parse(ui.saved.get("vilox:app-operation:device-a")).request.requestId, original.request.requestId);
  ui.select({}); assert.equal(ui.view().locator.admissionRejected, true);
  rejected = false; await ui.controller.execute("terminate", { appId: "dev.demo" });
  assert.deepEqual(ui.calls.map(call => call[0]), ["device.app.launch", "device.app.terminate"]);
});

test("complete original request readback can establish admission rejection without querying or manufacturing an operation", async () => {
  const ui = harness(async method => {
    if (method === "device.app.install") throw new Error("response lost");
    assert.equal(method, "request.status");
    return { status: "complete", result: { error: { code: "APP_MANAGEMENT_UNSUPPORTED", message: "unsupported", data: { appAdmission: "rejected_before_effect" } } } };
  });
  await ui.controller.execute("install", { file: "/Users/test/App.apk" });
  const originalRequest = ui.view().locator.request.requestId;
  await ui.controller.readOriginal();
  assert.equal(ui.view().operation, undefined); assert.equal(ui.view().locator.admissionRejected, true);
  assert.equal(ui.view().locator.errorCode, "APP_MANAGEMENT_UNSUPPORTED");
  assert.equal(ui.view().locator.request.requestId, originalRequest); assert.equal(terminalLocator(ui.view().locator), true);
  assert.deepEqual(ui.calls.map(call => call[0]), ["device.app.install", "request.status"]);
});

test("an operation identity and admission-rejected marker in the same response are contradictory on both paths", async () => {
  for (const direct of [false, true]) {
    const data = { appAdmission: "rejected_before_effect", operationId: "app-dispatched" };
    const ui = harness(async method => {
      if (method === "device.app.launch") {
        if (direct) throw new StudioError("DEVICE_BUSY", "conflict", data);
        throw new Error("response lost");
      }
      return { status: "complete", result: { error: { code: "DEVICE_BUSY", message: "conflict", data } } };
    });
    if (direct) await assert.rejects(ui.controller.execute("launch", { appId: "dev.demo" }), /矛盾/);
    else { await ui.controller.execute("launch", { appId: "dev.demo" }); await ui.controller.readOriginal(); assert.match(ui.view().error, /矛盾/); }
    assert.equal(ui.view().locator.admissionRejected, undefined); assert.equal(terminalLocator(ui.view().locator), false);
    await assert.rejects(ui.controller.execute("terminate", { appId: "dev.demo" }), /原 App 操作/);
    assert.equal(ui.calls.filter(call => call[0] === "device.app.terminate").length, 0);
  }
});

test("error codes and unmarked complete errors never prove no effect or release the mutation fence", async () => {
  for (const code of ["DEVICE_BUSY", "APP_MANAGEMENT_UNSUPPORTED", "OPERATION_FAILED"]) {
    const ui = harness(async method => {
      if (method === "device.app.launch") throw new StudioError(code, "unqualified error");
      return { status: "complete", result: { error: { code, message: "unqualified error" } } };
    });
    await ui.controller.execute("launch", { appId: "dev.demo" }); await ui.controller.readOriginal();
    assert.equal(ui.view().locator.admissionRejected, undefined); assert.equal(terminalLocator(ui.view().locator), false);
    await assert.rejects(ui.controller.execute("terminate", { appId: "dev.demo" }), /原 App 操作/);
  }
});
