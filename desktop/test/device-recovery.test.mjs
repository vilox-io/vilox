import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
import { preparation, operation, projection, plan, memoryStorage, deferred } from "./device-recovery.fixtures.mjs";
let directory, createDeviceRecovery;
before(async () => {
  directory = await mkdtemp(join(tmpdir(), "vilox-recovery-controller-"));
  const out = join(directory, "controller.mjs");
  await build({ entryPoints: [resolve("src/features/device-recovery.ts")], outfile: out, bundle: true, format: "esm", platform: "node" });
  ({ createDeviceRecovery } = await import(pathToFileURL(out).href));
});
after(async () => { if (directory) await rm(directory, { recursive: true }); });
function harness(invoke, storage = memoryStorage()) {
  let context = { workspace: "workspace-a", deviceId: "device-a", online: true }, view;
  const calls = [];
  const controller = createDeviceRecovery(() => context, next => { view = next; }, storage, async (...args) => { calls.push(args); return invoke(...args); });
  controller.select();
  return { controller, storage, calls, view: () => view, changeContext: patch => { context = { ...context, ...patch }; }, select: patch => { context = { ...context, ...patch }; controller.select(); } };
}
const mutations = ui => ui.calls.filter(([method]) => ["device.closePreparationResources", "device.app.reconcile", "device.app.recovery.execute"].includes(method));
async function reviewPreparation(ui) { await ui.controller.readPreparations(); ui.controller.review({ kind: "preparation", preparation: ui.view().preparations[0] }); }
async function reviewApp(ui, workspace = "") { await ui.controller.readApp("app-original", workspace); ui.controller.review({ kind: "app", operation: ui.view().operation, plan: ui.view().plan }); }

test("preparations keep exact workspace/device and read failures retain original facts", async () => {
  let fail = false;
  const ui = harness(async (method, ws, params) => { assert.equal(method, "device.preparations"); assert.equal(ws, "workspace-a"); assert.deepEqual(params, { deviceId: "device-a" }); if (fail) throw Error("SQLITE_READ_FAILURE"); return [preparation()]; });
  await ui.controller.readPreparations(); fail = true; await ui.controller.readPreparations();
  assert.equal(ui.view().preparations[0].steps[0].state, "unknown"); assert.equal(ui.view().preparations[0].resources[0].status, "unresolved"); assert.match(ui.view().error, /SQLITE_READ_FAILURE/);
  assert.equal(mutations(ui).length, 0);
});

test("explicit preparation confirmation persists canonical request before original-ID dispatch", async () => {
  const storage = memoryStorage();
  const ui = harness(async (method, ws, params, requestId) => {
    if (method === "device.preparations") return [preparation()];
    assert.equal(method, "device.closePreparationResources"); assert.equal(ws, "workspace-a"); assert.deepEqual(params, { preparationId: "prepare-original" });
    const locator = JSON.parse([...storage.values.values()][0]); assert.equal(locator.request.requestId, requestId); assert.equal(locator.settled, false); assert.match(requestId, /^\d+:[A-Za-z0-9_-]{16,}$/);
    return preparation({ state: "resources_closed" });
  }, storage);
  await ui.controller.confirm(); assert.equal(mutations(ui).length, 0);
  await reviewPreparation(ui); assert.equal(mutations(ui).length, 0);
  await ui.controller.confirm(); assert.equal(mutations(ui).length, 1); assert.equal(ui.view().preparations[0].state, "resources_closed");
  assert.equal(ui.view().preparations[0].steps[0].state, "unknown"); assert.equal(ui.view().locator.settled, true);
});

test("a resource/identity change after review rejects final dispatch and retains new actual record", async () => {
  let changed = false;
  const ui = harness(async () => [preparation(changed ? { resources: [], updatedAt: "new-revision" } : {})]);
  await reviewPreparation(ui); changed = true; await ui.controller.confirm();
  assert.equal(mutations(ui).length, 0); assert.match(ui.view().error, /已变化/); assert.equal(ui.view().preparations[0].updatedAt, "new-revision");
});

for (const [status, method] of [["reconcilable", "device.app.reconcile"], ["closable_before_dispatch", "device.app.recovery.execute"], ["retirable_transaction", "device.app.recovery.execute"]]) {
  test(`${status} uses only the original operation/plan after final confirmation`, async () => {
    const ui = harness(async (name, ws, params) => {
      assert.equal(ws, "");
      if (name === "device.operation.get") return projection();
      if (name === "device.app.recovery.plan") return plan({ status });
      assert.equal(name, method); assert.deepEqual(params, status === "reconcilable" ? { operationId: "app-original" } : { planId: "app_recovery_original" });
      return operation({ state: "rejected_before_effect", resolution: "not_dispatched" });
    });
    await reviewApp(ui); assert.equal(mutations(ui).length, 0); await ui.controller.confirm();
    assert.equal(mutations(ui).length, 1); assert.equal(ui.view().locator.request.method, method);
    assert.equal(ui.view().operation.operationId, "app-original");
  });
}

test("unresolved and already closed plans never offer an executable confirmation", async () => {
  for (const status of ["unresolved", "already_closed"]) {
    const ui = harness(async method => method === "device.operation.get" ? projection() : plan({ status }));
    await reviewApp(ui); assert.equal(ui.view().confirmation, undefined); await ui.controller.confirm(); assert.equal(mutations(ui).length, 0);
  }
});

test("foreign device, workspace, native operation and mismatched plan are rejected without fallback", async () => {
  for (const result of [projection({ deviceId: "device-b" }), projection({ workspaceId: "workspace-b" }), { ...projection(), kind: "native" }]) {
    const ui = harness(async () => result); await ui.controller.readApp("app-original", "");
    assert.equal(ui.calls.length, 1); assert.equal(ui.view().operation, undefined); assert.match(ui.view().error, /原 App 操作/);
  }
  const ui = harness(async method => method === "device.operation.get" ? projection({ workspaceId: "workspace-a" }) : plan({ workspaceId: "workspace-a", operationId: "another-original" }));
  await ui.controller.readApp("app-original", "workspace-a"); assert.equal(ui.view().plan, undefined); assert.match(ui.view().error, /计划.*不一致/);
});

test("a changed App plan/source after review is not executed", async () => {
  let changed = false;
  const ui = harness(async method => method === "device.operation.get" ? projection() : plan(changed ? { planId: "new-plan", operationRevision: 5 } : {}));
  await reviewApp(ui); changed = true; await ui.controller.confirm(); assert.equal(mutations(ui).length, 0); assert.match(ui.view().error, /计划已变化/);
});

test("lost response survives controller reopen and queries only the durable original request", async () => {
  const storage = memoryStorage();
  const ui = harness(async method => { if (method === "device.preparations") return [preparation()]; throw Error("response lost"); }, storage);
  await reviewPreparation(ui); await ui.controller.confirm();
  const requestId = ui.view().locator.request.requestId; assert.equal(ui.view().locator.settled, false);
  const reopened = harness(async (method, ws, params) => { assert.equal(ws, "workspace-a"); if (method === "device.preparations") return [preparation({ state: "resources_closed" })]; assert.equal(method, "request.status"); assert.deepEqual(params, { method: "device.closePreparationResources", requestId }); return { status: "complete", result: { result: preparation({ state: "resources_closed" }) } }; }, storage);
  await reopened.controller.confirm(); assert.equal(reopened.calls.length, 0);
  await reopened.controller.readRequest(); assert.equal(reopened.view().locator.settled, true); assert.equal(reopened.view().preparations[0].steps[0].state, "unknown");
  assert.equal(mutations(ui).length, 1); assert.equal(mutations(reopened).length, 0);
});

test("not-found/unknown original requests retain the fence and a complete error stays visible", async () => {
  let phase = 0;
  const ui = harness(async method => {
    if (method === "device.preparations") return [preparation()];
    if (method === "device.closePreparationResources") throw Error("lost");
    if (phase++ === 0) return { status: "not_found", result: null };
    return { status: "complete", result: { error: { code: "ORIGINAL_SOURCE_UNKNOWN", message: "cannot establish closure" } } };
  });
  await reviewPreparation(ui); await ui.controller.confirm(); await ui.controller.readRequest(); assert.equal(ui.view().locator.settled, false); assert.match(ui.view().error, /not_found/);
  await ui.controller.confirm(); assert.equal(mutations(ui).length, 1);
  await ui.controller.readRequest(); assert.equal(ui.view().locator.settled, true); assert.match(ui.view().error, /ORIGINAL_SOURCE_UNKNOWN/); assert.equal(ui.view().preparations[0].state, "interrupted");
  await reviewPreparation(ui); await ui.controller.confirm(); assert.equal(mutations(ui).length, 1); assert.match(ui.view().error, /不会重复执行/);
});

test("switching device or workspace fences late reads and final pre-dispatch identity checks", async () => {
  for (const patch of [{ deviceId: "device-b" }, { workspace: "workspace-b" }]) {
    const late = deferred(); let calls = 0;
    const ui = harness(async () => ++calls === 1 ? [preparation()] : late.promise);
    await reviewPreparation(ui); const pending = ui.controller.confirm(); ui.select(patch); late.resolve([preparation()]); await pending;
    assert.equal(mutations(ui).length, 0); assert.equal(ui.view().preparations.length, 0); assert.equal(ui.view().confirmation, undefined);
  }
});

test("late mutation receipt cannot populate another owner; original pending locator remains readable", async () => {
  const late = deferred(), admitted = deferred();
  const ui = harness(async method => { if (method === "device.preparations") return [preparation()]; admitted.resolve(); return late.promise; });
  await reviewPreparation(ui); const pending = ui.controller.confirm(); await admitted.promise; const original = ui.view().locator;
  ui.select({ workspace: "workspace-b", deviceId: "device-b" }); late.resolve(preparation({ state: "resources_closed" })); await pending;
  assert.equal(ui.view().locator, undefined); assert.equal(ui.view().preparations.length, 0);
  ui.select({ workspace: "workspace-a", deviceId: "device-a" }); assert.equal(ui.view().locator.request.requestId, original.request.requestId); assert.equal(ui.view().locator.settled, false);
});

test("storage failure, corrupt locator, and another panel's durable write prevent mutations", async () => {
  const storage = memoryStorage();
  const ui = harness(async () => [preparation()], storage); await reviewPreparation(ui);
  storage.setItem = () => { throw Error("disk unavailable"); }; await ui.controller.confirm(); assert.equal(mutations(ui).length, 0); assert.match(ui.view().error, /disk unavailable/);
  const other = memoryStorage(); const scopeKey = 'vilox:device-recovery:["workspace-a","device-a"]'; other.values.set(scopeKey, "bad JSON");
  const corrupted = harness(async () => [preparation()], other); await reviewPreparation(corrupted); await corrupted.controller.confirm(); assert.ok(corrupted.view().storageError); assert.equal(mutations(corrupted).length, 0);
  const conflict = harness(async () => [preparation()]); await reviewPreparation(conflict); conflict.storage.values.set(scopeKey, "another panel intent"); await conflict.controller.confirm(); assert.match(conflict.view().error, /记录已变化/); assert.equal(mutations(conflict).length, 0);
});

test("mismatched status receipts never settle a pending request or replace original records", async () => {
  const ui = harness(async method => { if (method === "device.preparations") return [preparation()]; if (method === "device.closePreparationResources") throw Error("lost"); return { status: "complete", result: { result: preparation({ deviceId: "device-b" }) } }; });
  await reviewPreparation(ui); await ui.controller.confirm(); await ui.controller.readRequest(); assert.equal(ui.view().locator.settled, false); assert.equal(ui.view().preparations[0].deviceId, "device-a"); assert.match(ui.view().error, /不一致/);
});


test("a scope change before the React selection effect cannot dispatch the old confirmation", async () => {
  const ui = harness(async method => method === "device.operation.get" ? projection() : plan());
  await reviewApp(ui); const before = ui.calls.length; ui.changeContext({ workspace: "workspace-b" }); await ui.controller.confirm();
  assert.equal(ui.calls.length, before); assert.equal(mutations(ui).length, 0); assert.match(ui.view().error, /已变化/);
});

test("a failed subsequent operation or plan read preserves the last actual original records", async () => {
  let fail = false;
  const ui = harness(async method => { if (fail && method === "device.app.recovery.plan") throw Error("PLAN_STORE_READ_FAILED"); return method === "device.operation.get" ? projection() : plan(); });
  await ui.controller.readApp("app-original", ""); fail = true; await ui.controller.readApp("app-original", "");
  assert.equal(ui.view().operation.operationId, "app-original"); assert.equal(ui.view().plan.planId, "app_recovery_original"); assert.match(ui.view().error, /PLAN_STORE_READ_FAILED/);
});


test("confirmation includes the real dependency closure; missing or changed dependency resources reject dispatch", async () => {
  let dependencyChanged = false;
  const parent = preparation({ dependencies: ["prepare-dependency"] });
  const ui = harness(async method => {
    assert.equal(method, "device.preparations");
    return [parent, preparation({ preparationId: "prepare-dependency", updatedAt: dependencyChanged ? "changed-dependency" : "original-dependency", dependencies: [] })];
  });
  await reviewPreparation(ui); assert.equal(ui.view().confirmation.dependencies[0].preparationId, "prepare-dependency");
  dependencyChanged = true; await ui.controller.confirm(); assert.equal(mutations(ui).length, 0); assert.match(ui.view().error, /依赖或资源状态已变化/);
  const missing = harness(async () => [parent]); await reviewPreparation(missing); assert.equal(missing.view().confirmation, undefined); assert.match(missing.view().error, /缺少原依赖记录 prepare-dependency/); assert.equal(mutations(missing).length, 0);
});


test("offline readback preserves same-owner original facts without permitting any dispatch", async () => {
  const ui = harness(async method => method === "device.preparations" ? [preparation()] : method === "device.operation.get" ? projection() : plan());
  await ui.controller.readPreparations(); await ui.controller.readApp("app-original", ""); const before = ui.calls.length;
  ui.select({ online: false }); await ui.controller.readPreparations(); await ui.controller.confirm();
  assert.equal(ui.view().preparations[0].preparationId, "prepare-original"); assert.equal(ui.view().operation.operationId, "app-original"); assert.equal(ui.calls.length, before); assert.equal(mutations(ui).length, 0);
});

test("a completed failed close permits a newly reviewed changed unclosed scope with a fresh durable request ID", async () => {
  const storage = memoryStorage(); let current = preparation(), firstRequestId;
  const first = harness(async (method, _ws, _params, requestId) => {
    if (method === "device.preparations") return [current];
    if (method === "request.status") return { status: "complete", result: { error: { code: "ORIGINAL_CLOSE_UNRESOLVED", message: "source still unknown" } } };
    firstRequestId = requestId; throw Error("ORIGINAL_CLOSE_UNRESOLVED");
  }, storage);
  await reviewPreparation(first); await first.controller.confirm(); await first.controller.readRequest();
  const prior = first.view().locator; assert.equal(prior.settled, true);
  current = preparation({ state: "needs_attention", updatedAt: "2026-11-01T06:03:00Z", resources: [{ ...current.resources[0], reason: "owned process is now identifiable", proofRef: "native-original-process-proof", status: "failed" }] });
  const reopened = harness(async (method, _ws, params, requestId) => {
    if (method === "device.preparations") return [current];
    assert.equal(method, "device.closePreparationResources"); assert.deepEqual(params, { preparationId: "prepare-original" }); assert.notEqual(requestId, firstRequestId);
    const persisted = JSON.parse([...storage.values.values()][0]); assert.equal(persisted.request.requestId, requestId); assert.equal(persisted.settled, false);
    return preparation({ state: "resources_closed" });
  }, storage);
  await reviewPreparation(reopened); assert.equal(mutations(reopened).length, 0); await reopened.controller.confirm();
  assert.equal(mutations(reopened).length, 1); assert.equal(reopened.view().preparations[0].state, "resources_closed");
  assert.notEqual(reopened.view().locator.request.requestId, prior.request.requestId);
});

test("audit timestamp alone, an already closed preparation or no remaining resources cannot create a new close", async () => {
  for (const [patch, expected] of [
    [{ updatedAt: "2026-11-01T06:02:00Z" }, /确认范围未变化/],
    [{ state: "resources_closed" }, /原接入已关闭/],
    [{ resources: [{ ...preparation().resources[0], status: "closed", proofRef: "retired-original" }] }, /没有未闭合资源/],
  ]) {
    let current = preparation();
    const ui = harness(async method => method === "device.preparations" ? [current] : method === "request.status" ? { status: "complete", result: { error: { code: "CLOSE_FAILED", message: "original failure" } } } : Promise.reject(Error("CLOSE_FAILED")));
    await reviewPreparation(ui); await ui.controller.confirm(); await ui.controller.readRequest(); const requestId = ui.view().locator.request.requestId;
    current = preparation(patch); await reviewPreparation(ui);
    if (ui.view().confirmation) await ui.controller.confirm();
    assert.equal(mutations(ui).length, 1); assert.equal(ui.view().locator.request.requestId, requestId); assert.match(ui.view().error, expected);
  }
});

test("changed resources cannot bypass a pending original request, including after reopening", async () => {
  const storage = memoryStorage();
  const first = harness(async method => method === "device.preparations" ? [preparation()] : Promise.reject(Error("response lost")), storage);
  await reviewPreparation(first); await first.controller.confirm(); const requestId = first.view().locator.request.requestId;
  const reopened = harness(async method => method === "device.preparations" ? [preparation({ resources: [{ ...preparation().resources[0], proofRef: "new-source-proof" }] })] : { status: "pending", result: null }, storage);
  await reopened.controller.readRequest(); await reviewPreparation(reopened); await reopened.controller.confirm();
  assert.equal(reopened.view().locator.settled, false); assert.equal(reopened.view().locator.request.requestId, requestId); assert.equal(mutations(reopened).length, 0); assert.equal(mutations(first).length, 1);
});

test("device/project switching during a newly confirmed changed range cannot dispatch a second close", async () => {
  for (const switchTo of [{ workspace: "workspace-b" }, { deviceId: "device-b" }]) {
    const late = deferred(); let blockFinal = false, current = preparation();
    const ui = harness(async method => {
      if (method === "device.preparations") return blockFinal ? late.promise : [current];
      if (method === "request.status") return { status: "complete", result: { error: { code: "CLOSE_FAILED", message: "original failure" } } };
      throw Error("CLOSE_FAILED");
    });
    await reviewPreparation(ui); await ui.controller.confirm(); await ui.controller.readRequest(); const original = ui.view().locator;
    current = preparation({ resources: [{ ...current.resources[0], reason: "original source now observable" }] }); await reviewPreparation(ui);
    blockFinal = true; const pending = ui.controller.confirm(); ui.select(switchTo); late.resolve([current]); await pending;
    assert.equal(mutations(ui).length, 1); assert.equal(ui.view().locator, undefined);
    ui.select({ workspace: "workspace-a", deviceId: "device-a" }); assert.equal(ui.view().locator.request.requestId, original.request.requestId); assert.equal(ui.view().locator.settled, true);
  }
});

test("the current locator requires v2 and a real SHA256, preserving unsupported records without fallback", async () => {
  const storage = memoryStorage(), scopeKey = 'vilox:device-recovery:["workspace-a","device-a"]';
  const first = harness(async method => method === "device.preparations" ? [preparation()] : Promise.reject(Error("lost")), storage);
  await reviewPreparation(first); await first.controller.confirm(); const current = JSON.parse(storage.getItem(scopeKey));
  assert.equal(current.version, 2); assert.match(current.target.confirmedSnapshotSHA256, /^[a-f0-9]{64}$/);
  for (const invalid of [{ ...current, version: 1 }, { ...current, target: { kind: "preparation", preparationId: "prepare-original" } }]) {
    const raw = JSON.stringify(invalid); storage.setItem(scopeKey, raw);
    const reopened = harness(async () => assert.fail("no requests"), storage); await reopened.controller.confirm();
    assert.ok(reopened.view().storageError); assert.equal(storage.getItem(scopeKey), raw); assert.equal(reopened.calls.length, 0);
  }
});
