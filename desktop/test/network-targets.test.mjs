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
let temporary, NetworkApplyTargets, NetworkApplyReceipt, SessionRuleEditor, StudioError;
let applyNetworkTargets, networkApplyParams, networkTargetChanged, networkTargetReason, selectNetworkTarget;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-network-targets-"));
  const output = join(temporary, "network.mjs");
  await build({ stdin: { contents: 'export * from "./features/Network"; export * from "./network-targets"; export { StudioError } from "./bridge";',
    resolveDir: resolve("src"), loader: "ts" }, outfile: output, bundle: true, format: "esm", platform: "node",
    plugins: [{ name: "shared-react", setup(builder) { builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true })); } }] });
  ({ NetworkApplyTargets, NetworkApplyReceipt, SessionRuleEditor, StudioError, applyNetworkTargets, networkApplyParams,
    networkTargetChanged, networkTargetReason, selectNetworkTarget } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });

function session(name, extra = {}) {
  return { sessionId: `session-${name}`, workspaceId: "project", deviceId: `device-${name}`, generation: "2", bindingId: `binding-${name}`,
    state: "active", owner: { kind: "manual", principalId: "human" }, address: "127.0.0.1:1234", sourceAddress: name, proxyAuth: false, rules: [], ...extra };
}
const sessions = [session("A", { mockRevision: "old-revision" }), session("B"), session("C")];
const devices = ["A", "B", "C"].map((name) => ({ deviceId: `device-${name}`, alias: `Phone ${name}` }));
const selected = () => sessions.slice(0, 2).map((item) => selectNetworkTarget(item, "project"));
const rules = [{ id: "search-empty", action: "mock", status: 200, body: "[]" }];
const revision = "review-current-draft";
const receipt = (results) => ({ mockSetId: "mockset-shared", ruleRevision: revision, revision: "same-revision", rulesHash: "same-revision", state: "partial", results });

test("A and B receive one explicit shared revision while capture-only C is absent from the request", async () => {
  const calls = [];
  const result = await applyNetworkTargets("project", selected(), sessions, revision, async (...args) => {
    calls.push(args);
    return receipt([{ sessionId: "session-A", state: "applied", generation: "3" }, { sessionId: "session-B", state: "applied", generation: "3" }]);
  });
  assert.deepEqual(calls, [["network.apply", "project", { sessionIds: ["session-A", "session-B"], expectedGenerations: { "session-A": "2", "session-B": "2" }, revision }]]);
  assert.equal(result.results.length, 2);
  assert.equal(calls[0][2].sessionIds.includes("session-C"), false);
});

test("editing source A is local and applying only selected B never edits A or capture-only C", async () => {
  let source = "[]";
  let reviewed = false;
  const calls = [];
  const onlyB = [selectNetworkTarget(sessions[1], "project")];
  function elements(node) {
    if (!node || typeof node !== "object") return [];
    return [node, ...[].concat(node.props?.children ?? []).flatMap(elements)];
  }
  function editor() {
    return elements(SessionRuleEditor({ session: sessions[0], online: true, source, notice: "",
      change(value) { source = value; reviewed = false; }, review() { reviewed = true; }, applyDisabled: !reviewed,
      apply: () => applyNetworkTargets("project", onlyB, sessions, revision, async (...args) => {
        calls.push(args); return receipt([{ sessionId: "session-B", state: "applied", generation: "3" }]);
      }) }));
  }
  editor().find((node) => node.type === "textarea").props.onChange({ target: { value: JSON.stringify(rules) } });
  assert.deepEqual(calls, []);
  const buttons = editor().filter((node) => node.type === "button");
  assert.equal(buttons.length, 2);
  assert.equal(buttons[1].props.disabled, true);
  await buttons[0].props.onClick();
  assert.deepEqual(calls, []);
  const apply = editor().filter((node) => node.type === "button")[1];
  assert.equal(apply.props.disabled, false);
  await apply.props.onClick();
  assert.deepEqual(calls, [["network.apply", "project", { sessionIds: ["session-B"], expectedGenerations: { "session-B": "2" }, revision }]]);
  assert.equal(sessions[0].generation, "2"); assert.deepEqual(sessions[0].rules, []); assert.deepEqual(sessions[2].rules, []);
});

test("there is no default apply-all and no call is made for empty or duplicate targets", async () => {
  let calls = 0;
  const invoke = async () => { calls++; };
  await assert.rejects(applyNetworkTargets("project", [], sessions, revision, invoke), /明确选择/);
  await assert.rejects(applyNetworkTargets("project", [selected()[0], selected()[0]], sessions, revision, invoke), /重复/);
  await assert.rejects(applyNetworkTargets("project", selected(), sessions, "", invoke), /先保存/);
  assert.equal(calls, 0);
  const html = renderToStaticMarkup(createElement(NetworkApplyTargets, { workspace: "project", sessions, devices, sourceId: "session-A", selected: [], online: true, toggle() {}, clear() {} }));
  assert.doesNotMatch(html, /checked=""/);
  assert.match(html, /未选择|不勾选/);
  assert.match(html, /Phone A（当前编辑来源）/);
});

test("the selected generation remains frozen and all ownership or binding changes require a fresh selection", () => {
  const changes = [{ generation: "3" }, { bindingId: "other-binding" }, { owner: { kind: "run", runId: "attempt" } }, { state: "paused" },
    { rulesOmitted: true }, { deviceId: "different-device" }, { mockRevision: "new-revision" }];
  for (const patch of changes) {
    const latest = [{ ...sessions[0], ...patch }, ...sessions.slice(1)];
    assert.equal(networkTargetChanged(selected()[0], latest, "project"), true, JSON.stringify(patch));
    assert.throws(() => networkApplyParams("project", selected(), latest, revision), /已变化/);
    assert.equal(selected()[0].generation, "2");
  }
  assert.throws(() => networkApplyParams("project", selected(), sessions.slice(1), revision), /已变化/);
  assert.throws(() => networkApplyParams("other", selected(), sessions, revision), /不属于当前项目/);
});

test("borrowed, inaccessible and inactive targets are visibly unavailable instead of being silently included", () => {
  for (const patch of [{ owner: { kind: "run", runId: "test-run" } }, { rulesOmitted: true }, { state: "paused" }, { bindingId: undefined }, { workspaceId: "other" }]) {
    assert.ok(networkTargetReason({ ...sessions[0], ...patch }, "project"));
    assert.throws(() => selectNetworkTarget({ ...sessions[0], ...patch }, "project"));
  }
  const borrowed = [session("A", { owner: { kind: "run", runId: "test-run" } })];
  const html = renderToStaticMarkup(createElement(NetworkApplyTargets, { workspace: "project", sessions: borrowed, devices, sourceId: "session-A", selected: [], online: true, toggle() {}, clear() {} }));
  assert.match(html, /type="checkbox" disabled=""/); assert.match(html, /已借给运行/);
});

test("a stale selected target can be unchecked but cannot be treated as an updated CAS target", () => {
  const latest = [{ ...sessions[0], owner: { kind: "run", runId: "test-run" }, generation: "3" }, ...sessions.slice(1)];
  const html = renderToStaticMarkup(createElement(NetworkApplyTargets, { workspace: "project", sessions: latest, devices, sourceId: "session-A", selected: selected(), online: true, toggle() {}, clear() {} }));
  assert.match(html, /已选 generation 2/); assert.match(html, /所选事实已变化/);
  assert.equal((html.match(/checked=""/g) ?? []).length, 2);
  assert.doesNotMatch(html, /type="checkbox" disabled="" checked=""/);
  assert.throws(() => networkApplyParams("project", selected(), latest, revision), /已变化/);
});

test("partial and pending outcomes retain per-device receipts and never advertise full application", async () => {
  const expected = receipt([{ sessionId: "session-A", state: "applied", generation: "3" },
    { sessionId: "session-B", state: "pending_unbound", generation: "3", error: "resume_failed" }]);
  const result = await applyNetworkTargets("project", selected(), sessions, revision, async () => expected);
  assert.equal(result, expected);
  const html = renderToStaticMarkup(createElement(NetworkApplyReceipt, { result, devices, sessions }));
  for (const text of ["mockset-shared", revision, "Phone A", "Phone B", "修订已保存，绑定未生效", "resume_failed", "不会自动重试"])
    assert.ok(html.includes(text), text);
  assert.doesNotMatch(html, /所有所选会话均返回已应用回执/);
});

test("a result for C or missing/duplicate target receipts stays unconfirmed instead of reporting success", async () => {
  for (const results of [[], [{ sessionId: "session-A", state: "applied" }],
    [{ sessionId: "session-A", state: "applied" }, { sessionId: "session-C", state: "applied" }],
    [{ sessionId: "session-A", state: "applied" }, { sessionId: "session-A", state: "applied" }]])
    await assert.rejects(applyNetworkTargets("project", selected(), sessions, revision, async () => receipt(results)), /响应与所选目标不一致/);
});

const request = { method: "network.apply", workspaceId: "project", requestId: "original-apply-request" };
function unpersistedError(value, outerCode) {
  const operationError = { code: "NETWORK_APPLY_RECEIPT_NOT_DURABLE", message: "receipt write failed",
    data: { receipt: value, receiptPersisted: false } };
  return outerCode ? new StudioError(outerCode, "request result unavailable", { operationError }, request)
    : new StudioError(operationError.code, operationError.message, operationError.data, request);
}

test("exact direct and outer receipt errors retain known outcomes and the original request without retrying", async () => {
  for (const outerCode of [undefined, "MUTATION_RESULT_NOT_DURABLE", "MUTATION_RESULT_ENCODING_FAILED"]) {
    const value = receipt([{ sessionId: "session-A", state: "committed_unconfirmed", generation: "3",
      bindingId: "binding-original", mockSetId: "mockset-shared", revision: "same-revision", error: "binding_read_failed" },
    { sessionId: "session-B", state: "not_started", error: "request_cancelled" }]);
    const error = unpersistedError(value, outerCode);
    let calls = 0;
    const result = await applyNetworkTargets("project", selected(), sessions, revision, async (method) => {
      assert.equal(method, "network.apply"); calls++; throw error;
    });
    assert.equal(calls, 1);
    assert.equal(result.receiptPersisted, false);
    assert.equal(result.request, error.request);
    assert.equal(value.receiptPersisted, undefined);
    assert.deepEqual(result.results, value.results);
    const html = renderToStaticMarkup(createElement(NetworkApplyReceipt, { result, devices, sessions }));
    for (const text of ["role=\"alert\"", "回执存储未确认", "原请求读回", "禁止自动重试", "原请求 ID", "original-apply-request", "request.status",
      "network.apply", "project", "本次修订已提交，当前绑定或归属未确认", "取消前未开始处理此目标", "binding_read_failed"])
      assert.ok(html.includes(text), text);
    assert.doesNotMatch(html, /所有所选会话均返回已应用回执/);
  }
});

test("even all-applied receipts cannot advertise overall success when receipt persistence is unconfirmed", async () => {
  const value = { ...receipt([{ sessionId: "session-A", state: "applied", generation: "3" },
    { sessionId: "session-B", state: "applied", generation: "3" }]), state: "applied" };
  const result = await applyNetworkTargets("project", selected(), sessions, revision, async () => { throw unpersistedError(value); });
  const html = renderToStaticMarkup(createElement(NetworkApplyReceipt, { result, devices, sessions }));
  assert.match(html, /回执存储未确认/);
  assert.match(html, /不能视为整体成功/);
  assert.doesNotMatch(html, /所有所选会话均返回已应用回执/);
});

test("receipt errors cannot adopt foreign, missing, duplicate or inconsistent target receipts", async () => {
  const valid = receipt([{ sessionId: "session-A", state: "applied" }, { sessionId: "session-B", state: "not_started" }]);
  for (const value of [
    { ...valid, results: [{ sessionId: "session-A", state: "applied" }, { sessionId: "session-C", state: "applied" }] },
    { ...valid, results: valid.results.slice(0, 1) },
    { ...valid, results: [valid.results[0], valid.results[0]] },
    { ...valid, rulesHash: "other-revision" },
    { ...valid, results: [{ ...valid.results[0], mockSetId: "foreign-mockset" }, valid.results[1]] },
    { ...valid, results: [{ ...valid.results[0], revision: "other-revision" }, valid.results[1]] },
    { ...valid, results: [{ ...valid.results[0], generation: 3 }, valid.results[1]] },
    { ...valid, results: [{ ...valid.results[0], state: "applied_unbound" }, valid.results[1]] },
    { ...valid, state: "applied" },
  ]) {
    let calls = 0;
    await assert.rejects(applyNetworkTargets("project", selected(), sessions, revision, async () => {
      calls++; throw unpersistedError(value, "MUTATION_RESULT_NOT_DURABLE");
    }), /响应与所选目标不一致/);
    assert.equal(calls, 1);
  }
});

test("ordinary errors, unrelated codes and malformed nesting cannot supply a trusted recovery receipt", async () => {
  const value = receipt([{ sessionId: "session-A", state: "applied" }, { sessionId: "session-B", state: "not_started" }]);
  const data = { receipt: value, receiptPersisted: false };
  const operationError = { code: "NETWORK_APPLY_RECEIPT_NOT_DURABLE", message: "failure", data };
  for (const error of [
    Object.assign(new Error("ordinary failure"), { code: operationError.code, data, request }),
    new StudioError("OTHER_ERROR", "other failure", data, request),
    new StudioError(operationError.code, "missing explicit uncertainty", { receipt: value }, request),
    new StudioError(operationError.code, "wrong flag", { receipt: value, receiptPersisted: true }, request),
    new StudioError("MUTATION_RESULT_NOT_DURABLE", "direct receipt is not the wrapper contract", data, request),
    new StudioError("MUTATION_RESULT_NOT_DURABLE", "wrong nested error", { operationError: { ...operationError, code: "OTHER_ERROR" } }, request),
    new StudioError("MUTATION_RESULT_ENCODING_FAILED", "recursive nesting is not supported", { operationError: {
      code: "MUTATION_RESULT_NOT_DURABLE", data: { operationError } } }, request),
    new StudioError(operationError.code, "wrong workspace", data, { ...request, workspaceId: "other" }),
    new StudioError(operationError.code, "wrong method", data, { ...request, method: "network.open" }),
  ]) {
    let calls = 0;
    await assert.rejects(applyNetworkTargets("project", selected(), sessions, revision, async () => { calls++; throw error; }), (actual) => actual === error);
    assert.equal(calls, 1);
  }
});
