import test from "node:test";
import assert from "node:assert/strict";
import { createRecordingDraft, readRecordingSave, recordingSaveCache, recordingSource } from "../src/recording-draft.ts";

const node = (nodeId = "capture:field", extra = {}) => ({ nodeId, id: "username", text: "", sensitive: false,
  enabled: true, visible: true, clickable: true, bounds: [0, 0, 100, 100], children: [], ...extra });
const owner = { workspaceId: "original-project", deviceId: "phone", sessionKey: "original-session" };
function deferred() { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no; }); return { promise, resolve, reject }; }
function memoryStorage() {
  const values = new Map();
  return { values, getItem: (key) => values.get(key) ?? null, setItem: (key, value) => values.set(key, value) };
}
function receipt(workspace, params) {
  return { caseId: params.caseId ?? "original-case", workspaceId: workspace, revision: (params.expectedRevision ?? 0) + 1,
    title: params.title, source: params.source, sourceKind: "flow", draft: true, updatedAt: "2026-10-20T00:00:00Z", inputs: {}, mockScopes: {}, sourceRefs: [], knowledgeRoots: [] };
}
function harness({ invoke, storage = memoryStorage(), selected = owner } = {}) {
  const cache = recordingSaveCache(storage), requests = [], views = [];
  let sequence = 0;
  const io = { invoke: async (...args) => {
    requests.push(args);
    return invoke ? invoke(...args) : receipt(args[1], args[2]);
  }, reference: (method, workspaceId) => ({ method, workspaceId, requestId: `request-${++sequence}` }),
  retain: (locator) => cache.retain(locator), forget: (locator) => cache.forget(locator) };
  const controller = createRecordingDraft(selected, io, (view) => views.push(view));
  return { controller, cache, storage, requests, views, io };
}
function type(controller, inputId, text = "a", capture = node(), extra = {}) {
  return controller.admit(inputId, "type", { selector: { nodeId: capture.nodeId }, text, ...extra }, [capture]);
}
const tick = () => new Promise((resolve) => setImmediate(resolve));

test("recording starts only after its valid empty Engine draft has been confirmed", async () => {
  const pending = deferred();
  const h = harness({ invoke: () => pending.promise });
  const start = h.controller.start();
  assert.equal(h.controller.snapshot().state, "starting");
  assert.equal(type(h.controller, "too-soon"), null);
  assert.equal(h.requests.length, 1);
  assert.equal(h.requests[0][2].source, "case: 录制草稿\nrequires: {}\nsteps: []\n");
  assert.equal(h.requests[0][2].caseId, undefined);
  pending.resolve(receipt(owner.workspaceId, h.requests[0][2]));
  await start;
  assert.equal(h.controller.snapshot().state, "recording");
  assert.equal(h.controller.snapshot().caseId, "original-case");
  assert.equal(h.controller.snapshot().savedSteps, 0);
  assert.deepEqual(h.cache.list(owner.workspaceId, owner.deviceId), []);
});

test("creation response loss keeps its canonical request and never admits an input or creates another case", async () => {
  const h = harness({ invoke: async () => { throw Object.assign(new Error("response lost"), { code: "STUDIO_UNREACHABLE" }); } });
  await h.controller.start();
  assert.equal(h.controller.snapshot().state, "failed");
  assert.equal(type(h.controller, "not-admitted"), null);
  await h.controller.start();
  assert.equal(h.requests.length, 1);
  const [locator] = h.cache.list(owner.workspaceId, owner.deviceId);
  assert.equal(locator.request.requestId, h.requests[0][3]);
  assert.equal(locator.request.method, "case.save");
  assert.equal(locator.stepCount, 0);
  assert.equal(locator.caseId, undefined);
});

test("confirmed inputs append serially to one draft with exact CAS revisions and retain all append/fill steps", async () => {
  const gate = deferred();
  const h = harness({ invoke: async (method, workspace, params) => {
    if (params.expectedRevision === 1) await gate.promise;
    return receipt(workspace, params);
  } });
  await h.controller.start();
  const first = type(h.controller, "first", "a");
  const second = type(h.controller, "second", "b", node("next:field", { text: "a" }), { replace: false });
  const third = type(h.controller, "third", "", node("last:field", { text: "ab" }), { replace: true });
  const completeSecond = h.controller.complete(second, "settled_ok");
  await tick();
  assert.equal(h.requests.length, 1, "later receipts cannot overtake earlier admitted inputs");
  const completeFirst = h.controller.complete(first, "settled_ok");
  await tick();
  assert.equal(h.requests.length, 2);
  assert.equal(h.controller.snapshot().savedSteps, 0, "in-flight save is not presented as saved");
  gate.resolve();
  await Promise.all([completeFirst, completeSecond, h.controller.complete(third, "settled_ok")]);
  assert.deepEqual(h.requests.slice(1).map((request) => [request[2].caseId, request[2].expectedRevision]),
    [["original-case", 1], ["original-case", 2], ["original-case", 3]]);
  assert.equal(h.requests.at(-1)[2].source, recordingSource([
    { type: { selector: { id: "username" }, value: "a", replace: false } },
    { type: { selector: { id: "username" }, value: "b", replace: false } },
    { type: { selector: { id: "username" }, value: "", replace: true } },
  ]));
  assert.equal(h.controller.snapshot().savedSteps, 3);
  assert.equal(h.controller.snapshot().revision, 4);
});

test("Engine non-admission skips only its reserved step and cannot revive failed or detached recording", async () => {
  const h = harness();
  await h.controller.start();
  const refused = type(h.controller, "refused", "not sent");
  const accepted = type(h.controller, "accepted", "saved");
  const completion = h.controller.complete(accepted, "settled_ok");
  await tick();
  assert.equal(h.requests.length, 1, "the later receipt stays ordered behind the refusal");
  await h.controller.notAdmitted(refused);
  await completion;
  await h.controller.notAdmitted(refused);
  await h.controller.complete(refused, "settled_ok");
  await h.controller.notAdmitted(accepted);
  assert.equal(h.requests.length, 2);
  assert.equal(h.controller.snapshot().savedSteps, 1);
  assert.equal(h.controller.snapshot().state, "recording");
  assert.ok(!h.requests.at(-1)[2].source.includes("not sent"));
  const pending = type(h.controller, "pending", "not admitted after detach");
  h.controller.detach();
  await h.controller.notAdmitted(pending);
  assert.equal(h.controller.snapshot().state, "stopped");
  assert.equal(type(h.controller, "after-detach"), null);
  const broken = harness();
  await broken.controller.start();
  const failed = type(broken.controller, "unknown");
  await broken.controller.complete(failed, "unconfirmed");
  await broken.controller.notAdmitted(failed);
  assert.equal(broken.controller.snapshot().state, "failed");
  assert.equal(type(broken.controller, "after-unknown"), null);
});

test("a coordinate counter tap resolved through true ancestry saves only after its exact settled_ok receipt", async () => {
  const counter = node("counter", { id: "vilox-counter", text: "Tap count: 0" });
  const tree = [node("app", { id: "", children: [node("window", { id: "", children: [
    node("middle", { id: "", clickable: false, children: [counter] }),
  ] })] })];
  for (const outcome of ["settled_ok", "unknown_maybe_dispatched", "unknown_effects", "settled_error", "rejected_before_effect", "native_settled_ok"]) {
    const h = harness();
    await h.controller.start();
    const admission = h.controller.admit("counter-input", "tap", { x: 50, y: 50 }, tree);
    assert.ok(admission);
    assert.deepEqual(admission.step, { tap: { id: "vilox-counter" } });
    await tick();
    assert.equal(h.requests.length, 1, "admission alone never saves a device action");
    assert.equal(h.controller.snapshot().savedSteps, 0);
    await h.controller.complete(admission, outcome);
    if (outcome === "settled_ok") {
      assert.equal(h.requests.length, 2);
      assert.equal(h.requests[1][2].caseId, "original-case");
      assert.equal(h.requests[1][2].expectedRevision, 1);
      assert.equal(h.requests[1][2].source, recordingSource([{ tap: { id: "vilox-counter" } }]));
      assert.equal(h.controller.snapshot().savedSteps, 1);
      assert.equal(h.controller.snapshot().revision, 2);
    } else {
      assert.equal(h.requests.length, 1);
      assert.equal(h.controller.snapshot().state, "failed");
      assert.equal(h.controller.snapshot().savedSteps, 0);
      assert.equal(h.controller.snapshot().revision, 1);
    }
  }
});

test("navigation detaches the old view but its admitted successful receipt saves to the original workspace and case", async () => {
  const old = harness();
  await old.controller.start();
  const admission = type(old.controller, "in-flight");
  old.controller.detach();
  const views = old.views.length;
  const next = harness({ selected: { workspaceId: "new-project", deviceId: "phone", sessionKey: "new-session" } });
  await next.controller.start();
  await old.controller.complete(admission, "settled_ok");
  assert.equal(old.views.length, views, "the old callback cannot update the new page");
  assert.equal(old.requests.at(-1)[1], "original-project");
  assert.equal(old.requests.at(-1)[2].caseId, "original-case");
  assert.equal(old.controller.snapshot().savedSteps, 1);
  assert.equal(next.controller.snapshot().savedSteps, 0);
  assert.equal(type(old.controller, "after-navigation"), null);
});

test("disconnect or stop prevents future recording but retains an already admitted successful operation", async () => {
  const h = harness();
  await h.controller.start();
  const admission = type(h.controller, "in-flight");
  h.controller.stop("connection closed");
  assert.equal(type(h.controller, "after-disconnect"), null);
  await h.controller.complete(admission, "settled_ok");
  assert.equal(h.controller.snapshot().state, "stopped");
  assert.equal(h.controller.snapshot().savedSteps, 1);
  assert.equal(h.requests.at(-1)[2].expectedRevision, 1);
});

test("duplicate input identity or completion cannot append twice", async () => {
  const h = harness();
  await h.controller.start();
  const admission = type(h.controller, "same-input", "first");
  assert.equal(type(h.controller, "same-input", "different"), admission);
  await Promise.all([h.controller.complete(admission, "settled_ok"), h.controller.complete(admission, "settled_ok")]);
  await h.controller.complete(admission, "settled_ok");
  assert.equal(h.requests.length, 2);
  assert.equal(h.controller.snapshot().savedSteps, 1);
  assert.ok(h.requests.at(-1)[2].source.includes('"value":"first"'));
  assert.ok(!h.requests.at(-1)[2].source.includes("different"));
});

test("sensitive, ambiguous and uncertain operations stop recording without persisting that operation or later queued steps", async () => {
  for (const [capture, outcome] of [[node("field", { sensitive: true }), "settled_ok"],
    [node("field", { id: "", text: "", sensitive: true }), "settled_ok"], [node(), "unknown_effects"], [node(), "settled_error"]]) {
    const h = harness();
    await h.controller.start();
    const admission = type(h.controller, "blocked", "private-input", capture);
    const later = type(h.controller, "later");
    await h.controller.complete(admission, outcome);
    await h.controller.complete(later, "settled_ok");
    assert.equal(h.controller.snapshot().state, "failed");
    assert.equal(h.controller.snapshot().caseId, "original-case");
    assert.equal(h.controller.snapshot().revision, 1);
    assert.equal(h.controller.snapshot().savedSteps, 0);
    assert.equal(h.requests.length, 1);
    assert.ok(!JSON.stringify(h.storage.values.values().toArray()).includes("private-input"));
    h.controller.stop();
    await h.controller.start();
    assert.equal(h.controller.snapshot().state, "failed");
    assert.equal(h.requests.length, 1, "an unrecoverable recording cannot silently resume or create another case");
  }
});

test("the Flow step budget fails only recording and keeps the last confirmed draft intact", async () => {
  let saves = 0;
  const controller = createRecordingDraft(owner, {
    invoke: async (method, workspace, params) => { saves++; return receipt(workspace, params); },
    reference: (method, workspaceId) => ({ method, workspaceId, requestId: `request-${saves + 1}` }),
    retain() {}, forget() {},
  }, () => {});
  await controller.start();
  for (let index = 0; index < 1000; index++) {
    const admission = controller.admit(`input-${index}`, "key", { key: "Enter" }, []);
    await controller.complete(admission, "settled_ok");
  }
  const admission = controller.admit("over-budget", "key", { key: "Enter" }, []);
  await controller.complete(admission, "settled_ok");
  assert.equal(controller.snapshot().state, "failed");
  assert.equal(controller.snapshot().caseId, "original-case");
  assert.equal(controller.snapshot().revision, 1001);
  assert.equal(controller.snapshot().savedSteps, 1000);
  assert.equal(saves, 1001);
  assert.equal(type(controller, "after-budget"), null);
  await controller.start();
  assert.equal(saves, 1001);
});

test("CAS conflicts and lost save responses stop artifact writes without retrying the save or reissuing an input", async () => {
  for (const code of ["REVISION_CONFLICT", "STUDIO_UNREACHABLE"]) {
    const h = harness({ invoke: async (method, workspace, params) => {
      if (params.caseId) throw Object.assign(new Error("save failure"), { code });
      return receipt(workspace, params);
    } });
    await h.controller.start();
    const admission = type(h.controller, "settled-input");
    await h.controller.complete(admission, "settled_ok");
    assert.equal(h.controller.snapshot().state, "failed");
    assert.equal(h.controller.snapshot().savedSteps, 0);
    assert.equal(h.controller.snapshot().revision, 1);
    assert.ok(h.controller.snapshot().message.includes(code));
    assert.equal(h.cache.list(owner.workspaceId, owner.deviceId)[0].expectedRevision, 1);
    await h.controller.complete(admission, "settled_ok");
    await h.controller.start();
    assert.equal(h.requests.length, 2);
    assert.deepEqual(h.requests.map((request) => request[0]), ["case.save", "case.save"]);
  }
});

test("stop and resume reuse the same draft; no save button creates a duplicate", async () => {
  const h = harness();
  await h.controller.start();
  h.controller.stop();
  await h.controller.start();
  assert.equal(h.requests.length, 1);
  assert.equal(h.controller.snapshot().caseId, "original-case");
  assert.equal(h.controller.snapshot().state, "recording");
});

test("unavailable locator storage refuses new recording before dispatch; cleanup failure cannot erase a confirmed save", async () => {
  const unavailable = harness({ storage: { getItem() { throw new Error("blocked storage"); }, setItem() { throw new Error("blocked storage"); } } });
  await unavailable.controller.start();
  assert.equal(unavailable.requests.length, 0);
  assert.equal(unavailable.controller.snapshot().state, "failed");
  assert.equal(type(unavailable.controller, "blocked"), null);

  const h = harness();
  h.io.forget = () => { throw new Error("storage cleanup failed"); };
  await h.controller.start();
  const admission = type(h.controller, "input");
  await h.controller.complete(admission, "settled_ok");
  assert.equal(h.controller.snapshot().savedSteps, 1);
  assert.equal(h.controller.snapshot().state, "recording");
  assert.equal(h.controller.snapshot().revision, 2);
  assert.equal(h.requests.length, 2);
  assert.ok(h.controller.snapshot().message.includes("已保存 1 步"));
  assert.equal(h.cache.list(owner.workspaceId, owner.deviceId).length, 2);
});

test("locator cache is bounded, contains no artifact content, and isolates both workspace and device", () => {
  const storage = memoryStorage(), cache = recordingSaveCache(storage);
  const locator = (index, workspaceId = owner.workspaceId, deviceId = owner.deviceId) => ({ request: { method: "case.save", workspaceId, requestId: `id-${index}` }, deviceId, stepCount: 1, caseId: "case", expectedRevision: 3 });
  cache.retain(locator(1));
  cache.retain(locator(1));
  cache.retain(locator(2, "other-project"));
  cache.retain(locator(3, owner.workspaceId, "other-phone"));
  assert.equal(cache.list(owner.workspaceId, owner.deviceId).length, 1);
  for (let index = 4; index <= 32; index++) cache.retain(locator(index));
  assert.throws(() => cache.retain(locator(33)), /上限/);
  assert.equal(JSON.parse([...storage.values.values()][0]).length, 32);
  assert.throws(() => cache.retain({ ...locator(34), source: "do-not-cache" }), /无效/);
  assert.throws(() => cache.retain({ ...locator(34), request: { ...locator(34).request, token: "do-not-cache" } }), /无效/);
  assert.throws(() => cache.retain({ ...locator(34), deviceId: "x".repeat(513) }), /无效/);
  assert.throws(() => cache.retain({ ...locator(34), request: { ...locator(34).request, requestId: "x".repeat(513) } }), /无效/);
  const original = [...storage.values.values()][0];
  for (const key of ["source", "steps", "text", "token"]) assert.ok(!original.includes(`"${key}"`));
  cache.forget(locator(1));
  assert.equal(cache.list(owner.workspaceId, owner.deviceId).length, 29);
});

test("old save readback uses the canonical request only, leaves running or unknown unconfirmed, and never changes a new recording", async () => {
  const current = harness();
  await current.controller.start();
  const before = current.controller.snapshot();
  const locator = { request: { method: "case.save", workspaceId: "old-project", requestId: "old-request" }, deviceId: "old-phone", caseId: "old-case", expectedRevision: 4, stepCount: 2 };
  const calls = [];
  for (const status of ["running", "unknown", "not_found"]) {
    const result = await readRecordingSave(locator, async (...args) => { calls.push(args); return { status }; });
    assert.equal(result.state, "unconfirmed");
  }
  const old = receipt("old-project", { title: "录制草稿", source: recordingSource([]), caseId: "old-case", expectedRevision: 4 });
  const result = await readRecordingSave(locator, async (...args) => { calls.push(args); return { status: "complete", result: { result: old } }; });
  assert.equal(result.state, "saved");
  assert.equal(result.draft.caseId, "old-case");
  assert.deepEqual(current.controller.snapshot(), before);
  assert.ok(calls.every(([method, workspace, params]) => method === "request.status" && workspace === "old-project" &&
    params.method === "case.save" && params.requestId === "old-request"));
  for (const patch of [{ workspaceId: "new-project" }, { caseId: "new-case" }, { revision: 6 }])
    await assert.rejects(readRecordingSave(locator, async () => ({ status: "complete", result: { result: { ...old, ...patch } } })), /不匹配/);
  const failed = await readRecordingSave(locator, async () => ({ status: "complete", result: { error: { code: "REVISION_CONFLICT", message: "conflict" } } }));
  assert.equal(failed.state, "failed");
  assert.ok(failed.message.includes("REVISION_CONFLICT"));
});

test("a response belonging to another workspace, case or source never establishes a recording", async () => {
  for (const patch of [{ workspaceId: "other-project" }, { revision: 2 }, { caseId: 42 }, { source: "case: other\nrequires: {}\nsteps: []\n" }]) {
    const h = harness({ invoke: async (method, workspace, params) => ({ ...receipt(workspace, params), ...patch }) });
    await h.controller.start();
    assert.equal(h.controller.snapshot().state, "failed");
    assert.equal(h.controller.snapshot().caseId, undefined);
    assert.equal(type(h.controller, "not-admitted"), null);
    assert.equal(h.cache.list(owner.workspaceId, owner.deviceId).length, 1);
  }
});
