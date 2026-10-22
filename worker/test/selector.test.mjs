import test from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import { mkdtemp, rm } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { installRuntime, makeContext, expect, Locator } from "../dist/index.js";
import { resolveNodes } from "../dist/selector.js";
import { waitForActionability } from "../dist/actionability.js";

const node = { nodeId: "chosen", id: "not-the-query", text: "not matched in JS", sensitive: false, enabled: true, visible: true, bounds: [10, 10, 100, 50] };
const frame = seq => ({ obsId: `obs-${seq}`, treeStructure: "hierarchical", captureSeq: String(seq), deviceId: "device", appContext: "app", epoch: "1", providerInstance: "provider", studioInstanceId: "studio", origin: { holdId: "hold", connectionHash: "a".repeat(64) }, privacyFingerprint: "b".repeat(64), inputStateHash: "state", afterSettled: true, keyboardVisible: false, viewport: { physicalSize: [400, 800] }, tree: [{ ...node }] });
async function host(run, answers = () => ({ nodeIds: ["chosen"], complete: true, unavailableReasons: [] })) {
  const root = await mkdtemp(join(tmpdir(), "vilox-selectors-")), socket = join(root, "engine.sock"), calls = [];
  let sequence = 0;
  const server = http.createServer((request, response) => {
    let raw = ""; request.on("data", chunk => raw += chunk); request.on("end", () => {
      const call = JSON.parse(raw).params; calls.push(call);
      const result = call.operation === "observe" ? frame(++sequence) : call.operation === "resolve" ? {
        observationId: call.params.observationId, results: call.params.queries.map(query => ({ queryId: query.queryId, ...answers(query, call) })),
      } : { settlement: "settled_ok", status: "pass" };
      response.end(JSON.stringify({ result }));
    });
  });
  await new Promise(resolve => server.listen(socket, resolve));
  installRuntime({ mode: "attempt", execution: { phase: "body", index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: [] }, root, tests: [], assets: {}, currentFile: "selectors.vilox.ts", signal: new AbortController().signal, projectConfig: { run: { timeouts: { actionability: "1s" } } }, fenced: false, frozen: false, token: "test", socket, workspaceId: "workspace", attemptId: "attempt" });
  const { context, cleanup } = await makeContext({ options: { requires: {} } }, {});
  try { await run(context, calls); } finally { await cleanup(); await new Promise(resolve => server.close(resolve)); await rm(root, { recursive: true, force: true }); }
}

test("immutable public compound locators serialize canonical AST and let Engine alone decide matches", async () => {
  await host(async (context, calls) => {
    const identity = { id: "pane" }, parent = context.ui.locator(identity); identity.id = "mutated";
    const selected = parent.getByRole("button", { name: /submit/im }).filter({ hasText: "ready", hasNot: context.ui.getByText(/blocked/s) })
      .and(context.ui.getByLabel("Accessible", { exact: false })).or(context.ui.getByTestId("fallback")).last();
    assert.ok(Object.isFrozen(selected.selector));
    assert.throws(() => selected.selector.index = 0, TypeError);
    assert.equal(await selected.count(), 1);
    assert.equal(await selected.textContent(), "not matched in JS", "native properties were re-matched in the SDK");
    await selected.click();
    await expect(selected, "visible").toBeVisible(); await selected.waitFor();
    const query = calls.find(call => call.operation === "resolve").params.queries[0].selector;
    assert.equal(query.kind, "nth"); assert.equal(query.index, -1);
    assert.deepEqual(query.locator.locators[0].locators[0].locator.ancestor, { id: "pane" });
    assert.deepEqual(query.locator.locators[0].locators[0].locator.locator.label, { mode: "regex", pattern: "submit", flags: "im" });
    assert.deepEqual(calls.find(call => call.operation === "tap").params.selector, { nodeId: "chosen" });
    assert.equal(calls.find(call => call.operation === "tap").params.observationId, "obs-4");
    for (const call of calls.filter(call => ["check.ui", "wait"].includes(call.operation))) { assert.deepEqual(call.params.selector, query); assert.equal(Object.hasOwn(call.params, "scope"), false); }
    assert.deepEqual(context.ui.getByPlaceholder("Search", { exact: false }).selector, { placeholder: { mode: "contains", value: "Search" } });
    assert.deepEqual(context.ui.getByText(/a.s/s).first().selector, { kind: "nth", locator: { text: { mode: "regex", pattern: "a.s", flags: "s" } }, index: 0 });
    const foreign = new Locator({ ...context }, { id: "other" });
    assert.throws(() => selected.and(foreign), /CONTEXT_MISMATCH/); assert.throws(() => selected.or(foreign), /CONTEXT_MISMATCH/); assert.throws(() => selected.filter({ has: foreign }), /CONTEXT_MISMATCH/);
    assert.throws(() => context.ui.getByText(/global/g), /REGEX_FLAGS_UNSUPPORTED/);
  });
});

test("incomplete or capture-mismatched Engine results are not absence, false reads or native permission", async () => {
  await host(async (context, calls) => {
    const target = context.ui.getByText(/.*?/);
    await assert.rejects(target.count(), error => error.code === "SELECTOR_RESOLUTION_UNVERIFIED");
    await assert.rejects(target.textContent(), /UNVERIFIED/); await assert.rejects(target.click(), /UNVERIFIED/);
    assert.equal(calls.filter(call => call.operation === "tap").length, 0);
  }, () => ({ nodeIds: [], complete: false, unavailableReasons: ["UI_TEXT_UNAVAILABLE"] }));
  await host(async context => { await assert.rejects(context.ui.getByTestId("id").count(), /CAPTURE_MISMATCH/); }, () => ({ nodeIds: ["not-in-capture"], complete: true, unavailableReasons: [] }));
});

test("batched field queries use the one supplied capture and reject duplicate, missing or foreign answers", async () => {
  const capture = frame(1), batches = [];
  const answer = async params => { batches.push(params); return { observationId: params.observationId, results: params.queries.map(query => ({ queryId: query.queryId, nodeIds: ["chosen"], complete: true, unavailableReasons: [] })) }; };
  const result = await resolveNodes(answer, capture, Array.from({ length: 17 }, (_, index) => ({ id: `field-${index}` })));
  assert.equal(result.length, 17); assert.deepEqual(batches.map(batch => batch.queries.length), [8, 8, 1]); assert.ok(batches.every(batch => batch.observationId === "obs-1"));
  for (const malformed of [
    { observationId: "foreign", results: [{ queryId: "q0", nodeIds: ["chosen"], complete: true, unavailableReasons: [] }] },
    { observationId: "obs-1", results: [{ queryId: "foreign", nodeIds: ["chosen"], complete: true, unavailableReasons: [] }] },
    { observationId: "obs-1", results: [{ queryId: "q0", nodeIds: ["chosen", "chosen"], complete: true, unavailableReasons: [] }] },
  ]) await assert.rejects(resolveNodes(async () => malformed, capture, [{ id: "field" }]), /RESOLUTION_INVALID/);
});

test("async Engine resolution consumes the same actionability timeout and cancellation budget", async () => {
  let reads = 0, resolves = 0, release;
  const delayed = new Promise(resolve => release = resolve), controller = new AbortController();
  const waiting = waitForActionability({ observe: async () => frame(++reads), resolve: async () => { resolves++; return delayed; }, targetCount: 1, signal: controller.signal, timeoutMs: 30, intervalMs: 16 });
  await assert.rejects(waiting, error => error.code === "ACTIONABILITY_TIMEOUT");
  release([node]); await new Promise(resolve => setImmediate(resolve));
  assert.equal(reads, 1); assert.equal(resolves, 1);
  const stop = new AbortController(); let resolveStarted;
  const ready = new Promise(resolve => resolveStarted = resolve);
  const cancelled = waitForActionability({ observe: async () => frame(1), resolve: async () => { resolveStarted(); return new Promise(() => {}); }, targetCount: 1, signal: stop.signal, timeoutMs: 1000 });
  await ready; stop.abort(); await assert.rejects(cancelled, error => error.code === "ACTIONABILITY_ABORTED");
});

test("a cancelled multi-batch resolution never starts another batch", async () => {
  const controller = new AbortController(), calls = [];
  await assert.rejects(resolveNodes(async params => {
    calls.push(params); controller.abort(Object.assign(new Error("CANCELLED"), { code: "CANCELLED" }));
    return { observationId: params.observationId, results: params.queries.map(query => ({ queryId: query.queryId, nodeIds: ["chosen"], complete: true, unavailableReasons: [] })) };
  }, frame(1), Array.from({ length: 17 }, (_, i) => ({ id: String(i) })), controller.signal), /CANCELLED/);
  assert.equal(calls.length, 1);
});

test("unavailable capture fields never turn into known sanitized readback values", async () => {
  const capture = frame(1); Object.assign(capture.tree[0], { text: "", checked: false, unavailableFields: ["text", "checked"] });
  const context = { ui: { observe: async () => capture, resolve: async ({ observationId, queries }) => ({ observationId, results: queries.map(query => ({ queryId: query.queryId, nodeIds: ["chosen"], complete: true, unavailableReasons: [] })) }) } };
  installRuntime({ mode: "attempt", execution: { phase: "body", index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: [] }, root: "/isolated", tests: [], assets: {}, currentFile: "read.vilox.ts", signal: new AbortController().signal, fenced: false, frozen: true });
  const target = new Locator(context, { id: "anything" });
  assert.equal(await target.textContent(), undefined); assert.equal(await target.isChecked(), undefined);
  await assert.rejects(target.inputValue(), /INPUT_VALUE_UNAVAILABLE/);
});
