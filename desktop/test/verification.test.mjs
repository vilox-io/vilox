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

const require = createRequire(import.meta.url);
let temporary, createVerification, verificationParams, verificationLocator, VerificationDetails, Verification, StudioError;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-verification-"));
  const output = join(temporary, "verification.mjs");
  await build({ stdin: { contents: 'export * from "./src/features/Verification.tsx"; export { StudioError } from "./src/bridge.ts";', resolveDir: resolve(".") },
    outfile: output, bundle: true, format: "esm", platform: "node", plugins: [{ name: "shared-react", setup(builder) {
      builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true }));
    } }] });
  ({ createVerification, verificationParams, verificationLocator, VerificationDetails, Verification, StudioError } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });

const id = `verification_${"a".repeat(32)}`;
const draft = { caseId: "search", title: "Search empty state", source: "case: Search", sourceKind: "flow", draft: true, mockScopes: { search: [{ id: "empty", action: "respond", status: 200, body: "[]" }] } };
function run(overrides = {}) { return { runId: "run-search", workspaceId: "project", lifecycle: "queued", kind: "draft", ...overrides }; }
function task(overrides = {}) { return { verificationId: id, workspaceId: "project", state: "queued", draft, run: run(), ...overrides }; }
function harness(invoke, initial) {
  let context = { workspace: "project", online: true };
  const views = [], requests = [], saved = [], order = [];
  const controller = createVerification(() => context, (view) => views.push(view), (locator) => { saved.push(locator); order.push("persist"); }, initial,
    async (...args) => { requests.push(args); order.push(args[0]); return invoke(...args); });
  return { controller, views, requests, saved, order, view: () => views.at(-1), select: (patch) => { context = { ...context, ...patch }; } };
}
function deferred() { let resolve; const promise = new Promise((done) => { resolve = done; }); return { promise, resolve }; }
function form(extra = {}) {
  const value = new FormData(); value.append("goal", "Verify search"); value.append("devices", "android");
  for (const [key, item] of Object.entries(extra)) value.append(key, item);
  return value;
}

test("optional structured context is omitted unless explicitly supplied, including knowledge directories", () => {
  assert.deepEqual(verificationParams(form()), { goal: "Verify search", deviceIds: ["android"], execute: true });
  const value = form({ userPath: "Open Search → Submit", expected: '{"emptyText":"No results"}', mock: JSON.stringify(draft.mockScopes),
    sourceRefs: "docs/search.md\n src/search.ts \ndocs/search.md", knowledgeRoots: ".knowledge/search\n", execute: "draft" });
  value.append("devices", "ios");
  assert.deepEqual(verificationParams(value), { goal: "Verify search", deviceIds: ["android", "ios"], execute: false, userPath: "Open Search → Submit",
    expected: { emptyText: "No results" }, mock: draft.mockScopes, sourceRefs: ["docs/search.md", "src/search.ts"], knowledgeRoots: [".knowledge/search"] });
  assert.deepEqual(verificationParams(form({ mock: "{}" })).mock, {});
});

test("invalid context cannot silently become a rounded Mock or an empty selection", () => {
  for (const extra of [{ expected: "[]" }, { mock: "[]" }, { mock: '{"search":[]}' }, { expected: '{"id":9007199254740993}' }])
    assert.throws(() => verificationParams(form(extra)));
  const empty = form(); empty.delete("devices"); assert.throws(() => verificationParams(empty), /请选择验证设备/);
});

test("a goal-only draft needs no device while execution and invalid explicit selections remain rejected", () => {
  const value = form({ execute: "draft", userPath: "Open Search → Submit", expected: '{"emptyText":"No results"}',
    mock: JSON.stringify(draft.mockScopes), sourceRefs: "docs/search.md", knowledgeRoots: ".knowledge/search" });
  value.delete("devices");
  assert.deepEqual(verificationParams(value), { goal: "Verify search", deviceIds: [], execute: false,
    userPath: "Open Search → Submit", expected: { emptyText: "No results" }, mock: draft.mockScopes,
    sourceRefs: ["docs/search.md"], knowledgeRoots: [".knowledge/search"] });
  value.set("execute", "run");
  assert.throws(() => verificationParams(value), /请选择验证设备/);
  value.set("execute", "draft");
  for (const selection of [[""], ["android", "android"]]) {
    value.delete("devices"); selection.forEach((id) => value.append("devices", id));
    assert.throws(() => verificationParams(value), /验证设备选择无效/);
  }
  value.delete("devices"); value.set("goal", "   ");
  assert.throws(() => verificationParams(value), /请填写测试目标/);
});

test("a no-device draft uses the same Engine task without creating a run or report", async () => {
  const value = form({ execute: "draft", userPath: "Search → Submit", mock: JSON.stringify(draft.mockScopes) });
  value.delete("devices");
  const params = verificationParams(value);
  const ui = harness(async (method) => method === "verification.submit" ? { verificationId: id, state: "draft", draft } :
    task({ state: "draft", run: undefined }));
  assert.deepEqual(await ui.controller.submit(params), draft);
  assert.deepEqual(ui.requests.map((request) => request[0]), ["verification.submit", "verification.status"]);
  assert.deepEqual(ui.requests[0][2], params);
  assert.deepEqual(ui.requests[0][2].deviceIds, []);
  assert.equal(ui.view().status.state, "draft");
  assert.equal(ui.view().status.run, undefined);
  assert.equal(ui.view().report, undefined);
});

test("submitting preserves context, persists its locator before dispatch and reads only the same Engine task", async () => {
  const params = verificationParams(form({ userPath: "Search → Submit", mock: JSON.stringify(draft.mockScopes) }));
  const ui = harness(async (method) => method === "verification.submit" ? { verificationId: id, state: "running", draft, run: run() } : task());
  assert.deepEqual(await ui.controller.submit(params), draft);
  assert.deepEqual(ui.order.slice(0, 2), ["persist", "verification.submit"]);
  assert.deepEqual(ui.requests.map((request) => request[0]), ["verification.submit", "verification.status"]);
  assert.deepEqual(ui.requests[0][2], params);
  assert.equal(ui.requests[0][3], ui.saved[0].request.requestId);
  assert.deepEqual(ui.saved.at(-1), { verificationId: id });
  assert.equal(ui.view().status.state, "queued");
  assert.equal(ui.view().busy, false);
  assert.equal(ui.view().report, undefined);
});

test("API errors retain verification identity and continue reading the durable failed task", async () => {
  const ui = harness(async (method) => {
    if (method === "verification.submit") throw new StudioError("MODEL_GATEWAY_UNAVAILABLE", "Planner is unavailable", { verificationId: id, state: "failed" });
    return task({ state: "failed", run: undefined, error: "Planner is unavailable" });
  });
  await ui.controller.submit({ goal: "Search", deviceIds: ["android"] });
  assert.deepEqual(ui.saved.at(-1), { verificationId: id });
  assert.equal(ui.view().status.state, "failed");
  assert.match(ui.view().error, /MODEL_GATEWAY_UNAVAILABLE/);
  const html = renderToStaticMarkup(createElement(VerificationDetails, { view: ui.view(), online: true, loadDraft() {}, openRun() {}, openReport() {} }));
  assert.ok(html.includes(id)); assert.match(html, /任务错误：Planner is unavailable/);
  assert.doesNotMatch(html, /打开封存报告/);
});

test("lost response keeps the exact pending request and never automatically repeats submission", async () => {
  const ui = harness(async (method) => {
    if (method === "verification.submit") throw new Error("response lost");
    return { status: "pending" };
  });
  await ui.controller.submit({ goal: "Search", deviceIds: ["android"] });
  await ui.controller.submit({ goal: "Search again", deviceIds: ["android"] });
  await ui.controller.refresh();
  assert.equal(ui.requests.filter((request) => request[0] === "verification.submit").length, 1);
  const reference = ui.saved[0].request;
  for (const request of ui.requests.filter((request) => request[0] === "request.status"))
    assert.deepEqual(request.slice(1), ["project", { method: "verification.submit", requestId: reference.requestId }]);
  assert.equal(ui.view().requestState, "pending");
  assert.match(ui.view().error, /不会自动重新提交/);
  assert.deepEqual(Object.keys(ui.saved[0]), ["request"]);
});

test("reopening a pending locator recovers a completed response with read-only methods", async () => {
  const initial = { request: { method: "verification.submit", workspaceId: "project", requestId: "123:previous" } };
  const ui = harness(async (method) => method === "request.status" ? { status: "complete", result: { result: { verificationId: id, state: "running", run: run() } } } : task(), initial);
  await ui.controller.refresh();
  assert.deepEqual(ui.requests.map((request) => request[0]), ["request.status", "verification.status"]);
  assert.deepEqual(ui.requests[0][2], { method: "verification.submit", requestId: "123:previous" });
  assert.deepEqual(ui.saved, [{ verificationId: id }]);
  assert.equal(ui.view().status.run.runId, "run-search");
});

test("a recovered error response associates the original task instead of manufacturing a new task", async () => {
  const initial = { request: { method: "verification.submit", workspaceId: "project", requestId: "123:previous" } };
  const ui = harness(async (method) => method === "request.status" ? { status: "complete", result: { error: {
    code: "RESULT_WRITE_FAILED", message: "Started run could not be linked", data: { verificationId: id, state: "running" },
  } } } : task(), initial);
  await ui.controller.refresh();
  assert.equal(ui.view().status.verificationId, id);
  assert.match(ui.view().error, /RESULT_WRITE_FAILED/);
  assert.equal(ui.requests.some((request) => request[0] === "verification.submit"), false);
});

test("expired, absent or pending original results stay unresolved instead of creating a duplicate", async () => {
  const initial = { request: { method: "verification.submit", workspaceId: "project", requestId: "123:previous" } };
  for (const outcome of [{ status: "tombstone" }, { status: "pending" }, new StudioError("NOT_FOUND", "not found")]) {
    const ui = harness(async () => { if (outcome instanceof Error) throw outcome; return outcome; }, initial);
    await ui.controller.refresh();
    await ui.controller.submit({ goal: "Search", deviceIds: ["android"] });
    assert.equal(ui.requests.length, 1);
    assert.deepEqual(ui.view().locator, initial);
    assert.ok(ui.view().error);
  }
});

test("snapshot-driven readback progresses the same task to its exact sealed report", async () => {
  let sealed = false;
  const ui = harness(async (method) => {
    const actualRun = run(sealed ? { lifecycle: "finished", sealedAt: "123", verdict: { headline: "fail" } } : {});
    if (method === "verification.report") return { verificationId: id, reportAvailable: true, report: { run: actualRun } };
    return task({ state: actualRun.lifecycle, run: actualRun });
  }, { verificationId: id });
  await ui.controller.refresh();
  assert.equal(ui.view().status.state, "queued");
  sealed = true;
  await ui.controller.refresh();
  assert.equal(ui.view().status.state, "finished");
  assert.equal(ui.view().report.reportAvailable, true);
  const html = renderToStaticMarkup(createElement(VerificationDetails, { view: ui.view(), online: true, loadDraft() {}, openRun() {}, openReport() {} }));
  assert.match(html, /未通过/); assert.match(html, /打开封存报告/); assert.ok(html.includes("run-search"));
  assert.equal(ui.requests.some((request) => request[0] === "verification.submit"), false);
});

test("cross-workspace status and mismatched reports cannot become the selected task's facts", async () => {
  const wrongScope = harness(async () => task({ workspaceId: "other" }), { verificationId: id });
  await wrongScope.controller.refresh(); assert.equal(wrongScope.view().status, undefined); assert.match(wrongScope.view().error, /不匹配/);
  const wrongReport = harness(async (method) => method === "verification.report" ? { verificationId: id, reportAvailable: true, report: { run: run({ runId: "another-run" }) } } : task({ run: run({ sealedAt: "123" }) }), { verificationId: id });
  await wrongReport.controller.refresh(); assert.equal(wrongReport.view().report, undefined); assert.match(wrongReport.view().error, /报告.*不匹配/);
});

test("a foreign submission response is never exposed as a navigable run", async () => {
  const ui = harness(async (method) => method === "verification.submit" ? { verificationId: id, state: "running", run: run({ workspaceId: "other" }) } : { status: "pending" });
  await ui.controller.submit({ goal: "Search", deviceIds: ["android"] });
  assert.equal(ui.view().status, undefined);
  assert.ok(ui.view().locator.request);
  assert.equal(ui.requests.some((request) => request[0] === "verification.status"), false);
});

test("offline or workspace changes invalidate late mutation responses without deleting the original locator", async () => {
  for (const change of [{ online: false }, { workspace: "other" }]) {
    const pending = deferred();
    const ui = harness(async () => pending.promise);
    const submission = ui.controller.submit({ goal: "Search", deviceIds: ["android"] });
    ui.select(change); ui.controller.invalidate();
    pending.resolve({ verificationId: id, state: "running", draft, run: run() });
    assert.equal(await submission, undefined);
    assert.equal(ui.requests.length, 1);
    assert.equal(ui.saved.length, 1);
    assert.ok(ui.saved[0].request);
    assert.equal(ui.view().status, undefined);
  }
});

test("locator persistence failure prevents dispatch and simultaneous clicks share one request", async () => {
  let requests = 0;
  const blocked = createVerification(() => ({ workspace: "project", online: true }), () => {}, () => { throw new Error("storage denied"); }, undefined, async () => { requests++; });
  await assert.rejects(blocked.submit({}), /storage denied/); assert.equal(requests, 0);
  const pending = deferred();
  const ui = harness(async (method) => method === "verification.submit" ? pending.promise : task());
  const first = ui.controller.submit({ goal: "Search" });
  await ui.controller.submit({ goal: "Another" });
  assert.equal(ui.requests.length, 1);
  pending.resolve({ verificationId: id, state: "draft", draft });
  await first;
  assert.equal(ui.requests.filter((request) => request[0] === "verification.submit").length, 1);
});

test("stored locators cannot import parameters or a different workspace's pending request", () => {
  assert.equal(verificationLocator({ request: { method: "verification.submit", workspaceId: "other", requestId: "123:old" } }, "project"), undefined);
  assert.deepEqual(verificationLocator({ verificationId: id, mock: { token: "must-not-store" } }, "project"), { verificationId: id });
  assert.deepEqual(verificationLocator({ request: { method: "verification.submit", workspaceId: "project", requestId: "123:previous", params: { token: "must-not-store" } } }, "project"),
    { request: { method: "verification.submit", workspaceId: "project", requestId: "123:previous" } });
  assert.equal(verificationLocator({ verificationId: "not-a-task" }, "project"), undefined);
});

test("the UI exposes optional context and incomplete verification never advertises a sealed report", () => {
  const html = renderToStaticMarkup(createElement(Verification, { workspace: "project", devices: [], online: true, asOf: "10", mockSource: "{}", perform() {}, loadDraft() {}, openRun() {}, openReport() {} }));
  for (const field of ["userPath", "mock", "expected", "sourceRefs", "knowledgeRoots"]) assert.match(html, new RegExp(`name="${field}"`));
  assert.match(html, /上下文均可不填/);
  assert.match(html, /只生成待复核草稿时无需选择设备/);
  assert.match(html, /CSV、XLSX、DOCX、XMind/);
  assert.match(html, /512 KiB/);
  assert.match(html, /只引用路径，不上传附件/);
  assert.doesNotMatch(html, /type="file"|fakepath/);
  const pending = renderToStaticMarkup(createElement(VerificationDetails, { view: { busy: false, locator: { verificationId: id }, status: task(), error: "" }, online: false, loadDraft() {}, openRun() {}, openReport() {} }));
  assert.match(pending, /服务离线/); assert.match(pending, /尚无可读取的封存报告/); assert.doesNotMatch(pending, /打开封存报告/);
});

test("same-case requirement changes send baseCase through the unique verification request without replay selectors", async () => {
  const baseCase = { caseId: "search", revision: 4 };
  const value = form({ execute: "draft" }); value.set("goal", "Add search hint"); value.delete("devices");
  const params = verificationParams(value, baseCase);
  assert.deepEqual(params, { goal: "Add search hint", deviceIds: [], execute: false, baseCase });
  const ui = harness(async method => method === "verification.submit" ? { verificationId: id, state: "draft", draft: { ...draft, revision: 5 } }
    : task({ state: "draft", draft: { ...draft, revision: 5 }, run: undefined }));
  await ui.controller.submit(params);
  assert.deepEqual(ui.requests[0][2], params);
  assert.equal("caseId" in ui.requests[0][2], false);
  assert.equal("definitionHash" in ui.requests[0][2], false);
  assert.deepEqual(ui.requests.map(request => request[0]), ["verification.submit", "verification.status"]);
});

test("omitted continuation declarations inherit while explicit clear controls send empty arrays", () => {
  const baseCase = { caseId: "search", revision: 4 }, value = form({ execute: "draft" });
  value.delete("devices");
  assert.equal("sourceRefs" in verificationParams(value, baseCase), false);
  assert.equal("knowledgeRoots" in verificationParams(value, baseCase), false);
  value.set("clearSourceRefs", "on"); value.set("clearKnowledgeRoots", "on");
  assert.deepEqual(verificationParams(value, baseCase).sourceRefs, []);
  assert.deepEqual(verificationParams(value, baseCase).knowledgeRoots, []);
  value.set("sourceRefs", "src/new.ts"); value.set("knowledgeRoots", "knowledge/new");
  assert.deepEqual(verificationParams(value, baseCase).sourceRefs, ["src/new.ts"]);
  assert.deepEqual(verificationParams(value, baseCase).knowledgeRoots, ["knowledge/new"]);
  for (const revision of [0, 1.5, Number.MAX_SAFE_INTEGER + 1]) assert.throws(() => verificationParams(value, { caseId: "search", revision }), /精确草稿版本/);
});
