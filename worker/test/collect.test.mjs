import test from "node:test";
import assert from "node:assert/strict";
import { Locator, installRuntime } from "../dist/index.js";
import { collectPages } from "../dist/collect.js";

function setup(pages, { unknown = false, fieldCount = 2 } = {}) {
  let sequence = 0, current;
  const reads = [], batches = [], gestures = [], attachments = [];
  const controller = new AbortController();
  installRuntime({ mode: "attempt", execution: { phase: "body", index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: [] }, root: "/isolated", tests: [], assets: {}, currentFile: "collect.vilox.ts", signal: controller.signal, fenced: false, frozen: true });
  const context = { timeouts: { actionabilityMs: 1000 }, signal: controller.signal, ui: {
    observe: async () => {
      const page = pages[Math.min(gestures.length, pages.length - 1)], seq = ++sequence;
      const n = (id, bounds, children = [], extra = {}) => ({ nodeId: `${id}-${seq}`, id, bounds, children, sensitive: false, enabled: true, visible: true, ...extra });
      const rows = page.rows.map((row, i) => n(`row-${i}`, [10, 100 + i * 200, 380, 280 + i * 200], Array.from({ length: fieldCount }, (_, field) => n(`field-${field}-${i}`, [20, 110 + i * 200 + field, 300, 130 + i * 200 + field], [], { text: field === 0 ? row.key : field === 1 ? row.title : `${row.key}-${field}` })), { id: "row" }));
      const start = page.start ? n("start", [10, 0, 380, 20]) : undefined, end = page.end ? n("end", [10, 650, 380, 670]) : undefined;
      const pane = n("pane", [0, 0, 400, 700], [...(start ? [start] : []), ...rows, ...(end ? [end] : [])]);
      current = { obsId: `obs-${seq}`, treeStructure: "hierarchical", captureSeq: String(seq), deviceId: "device", appContext: page.app ?? "app", epoch: "1", providerInstance: "provider", studioInstanceId: "studio", origin: { holdId: "hold", connectionHash: "a".repeat(64) }, privacyFingerprint: "b".repeat(64), inputStateHash: `after-${gestures.length}`, afterSettled: true, keyboardVisible: false, viewport: { physicalSize: [400, 800] }, tree: [pane] };
      current.answers = new Map([
        [JSON.stringify({ id: "pane" }), [pane.nodeId]],
        [JSON.stringify({ kind: "descendant", ancestor: { id: "pane" }, locator: { id: "row" } }), rows.map(row => row.nodeId)],
        [JSON.stringify({ kind: "descendant", ancestor: { id: "pane" }, locator: { id: "start" } }), start ? [start.nodeId] : []],
        [JSON.stringify({ kind: "descendant", ancestor: { id: "pane" }, locator: { id: "end" } }), end ? [end.nodeId] : []],
      ]);
      for (const row of rows) row.children.forEach((field, i) => current.answers.set(JSON.stringify({ kind: "descendant", ancestor: { nodeId: row.nodeId }, locator: { id: `field-${i}` } }), [field.nodeId]));
      reads.push(current.obsId); return current;
    },
    resolve: async params => {
      assert.equal(params.observationId, current.obsId); assert.ok(params.queries.length <= 8); batches.push(params);
      return { observationId: params.observationId, results: params.queries.map(query => {
        const key = JSON.stringify(query.selector); assert.ok(current.answers.has(key), `unscripted selector ${key}`);
        return { queryId: query.queryId, nodeIds: current.answers.get(key), complete: true, unavailableReasons: [] };
      }) };
    },
    swipe: async params => {
      assert.equal(params.observationId, current.obsId); gestures.push(params);
      if (unknown) throw Object.assign(new Error("NATIVE_INPUT_ERROR"), { code: "NATIVE_INPUT_ERROR", details: { settlement: "unknown_in_flight" } });
    },
  }, testInfo: { attach: async (name, body) => attachments.push({ name, ...body }) } };
  const fields = Object.fromEntries(Array.from({ length: fieldCount }, (_, i) => [i === 0 ? "key" : i === 1 ? "title" : `extra${i}`, { selector: { id: `field-${i}` }, attribute: "text" }]));
  const options = { container: new Locator(context, { id: "pane" }), start: new Locator(context, { id: "start" }), end: new Locator(context, { id: "end" }), fields, stableKey: "key", timeoutMs: 3000 };
  return { items: new Locator(context, { id: "row" }), options, reads, batches, gestures, attachments, controller };
}
const row = key => ({ key, title: `Title ${key}` });

test("structured collect uses Engine descendants from one capture, batches fields and attaches data with explicit coverage", async () => {
  const f = setup([{ start: true, rows: [row("a"), row("b")] }, { end: true, rows: [row("b"), row("c")] }], { fieldCount: 10 });
  const result = await f.items.collect({ ...f.options, artifactName: "list.json" });
  assert.equal(result.coverage, "complete"); assert.deepEqual(result.range, { startObserved: true, endObserved: true, direction: "up" });
  assert.deepEqual(result.rows.map(item => item.key), ["a", "b", "c"]); assert.equal(result.rows[1].values.title, "Title b");
  assert.deepEqual(result.rows[1].observationIds, ["obs-2", "obs-4"]);
  assert.equal(f.reads.length, 4, "field batches observed a different capture"); assert.equal(f.gestures.length, 1);
  assert.deepEqual(f.batches.filter(batch => batch.observationId === "obs-2").map(batch => batch.queries.length), [4, 8, 8, 4]);
  assert.equal(f.attachments[0].contentType, "application/json"); assert.deepEqual(JSON.parse(f.attachments[0].body), result);
  assert.ok(result.rows.every(item => !(item instanceof Locator)));
});

test("collect never calls a limit, stall, missing boundary, duplicate key, conflict or missing overlap complete", async () => {
  for (const [pages, extra, expected] of [
    [[{ rows: [row("a")] }], {}, "start_unconfirmed"],
    [[{ start: true, rows: [row("a")] }], { maxPages: 1 }, "max_pages"],
    [[{ start: true, rows: [row("a"), row("a")] }], {}, "stable_key_not_unique"],
    [[{ start: true, rows: [row("a"), row("b")] }, { end: true, rows: [row("b"), { key: "a", title: "changed" }] }], {}, "stable_key_conflict"],
    [[{ start: true, rows: [row("a")] }, { end: true, rows: [row("b")] }], {}, "ordered_overlap_unconfirmed"],
    [[{ start: true, rows: [row("a")] }, { rows: [row("a")] }], {}, "no_progress"],
    [[{ start: true, rows: [row("a"), row("b")] }], { maxItems: 1 }, "max_items"],
  ]) {
    const f = setup(pages), result = await f.items.collect({ ...f.options, ...extra });
    assert.equal(result.coverage, "partial"); assert.equal(result.reason, expected);
  }
});

test("unknown native input throws its original code and cause with partial data and no subsequent capture or replay", async () => {
  const f = setup([{ start: true, rows: [row("a")] }], { unknown: true });
  await assert.rejects(f.items.collect(f.options), error => {
    assert.equal(error.code, "NATIVE_INPUT_ERROR"); assert.equal(error.cause.code, "NATIVE_INPUT_ERROR");
    assert.equal(error.cause.details.settlement, "unknown_in_flight"); assert.equal(error.partial.coverage, "partial"); assert.deepEqual(error.partial.rows.map(item => item.key), ["a"]); return true;
  });
  assert.equal(f.reads.length, 2); assert.equal(f.gestures.length, 1);
});

test("backward collection preserves proved order; context changes and non-advancing captures stop with partial coverage", async () => {
  const f = setup([{ start: true, rows: [row("c"), row("d")] }, { end: true, rows: [row("b"), row("c")] }]);
  const result = await f.items.collect({ ...f.options, direction: "down" });
  assert.equal(result.coverage, "complete"); assert.deepEqual(result.rows.map(item => item.key), ["b", "c", "d"]);
  const changed = setup([{ start: true, rows: [row("a")] }, { app: "other", end: true, rows: [row("a"), row("b")] }]);
  assert.equal((await changed.items.collect(changed.options)).reason, "context_changed");
  const options = { container: {}, start: {}, end: {}, fields: { key: { attribute: "id" } }, stableKey: "key" };
  let page = 0;
  const stalled = await collectPages(options, { signal: new AbortController().signal, readPage: async () => ({ observationId: "same", sequence: 1n, context: "same", box: [0,0,100,100], start: true, end: false, rows: [row("a")] }), swipe: async () => { page++; }, attach: async () => {} });
  assert.equal(stalled.reason, "capture_not_advanced"); assert.equal(page, 1);
});

test("collection abort owns its whole read and issues no future input", async () => {
  const f = setup([{ start: true, rows: [row("a")] }]); f.controller.abort();
  await assert.rejects(f.items.collect(f.options), error => error.code === "COLLECT_ABORTED" && error.partial.coverage === "partial");
  assert.equal(f.reads.length, 0); assert.equal(f.gestures.length, 0);
});

test("a collection deadline includes pending field reads without dispatching a gesture", async () => {
  const f = setup([{ start: true, rows: [row("a")] }]);
  const context = f.items.context;
  const resolve = context.ui.resolve; let fieldReads = 0, release;
  const field = new Promise(done => release = done);
  context.ui.resolve = async params => {
    if (params.queries.some(query => query.selector.ancestor?.nodeId)) { fieldReads++; await field; }
    return resolve(params);
  };
  const result = await f.items.collect({ ...f.options, timeoutMs: 160 });
  assert.equal(result.coverage, "partial"); assert.equal(result.reason, "timeout"); assert.equal(fieldReads, 1); assert.equal(f.gestures.length, 0);
  release(); await new Promise(done => setImmediate(done)); assert.equal(f.gestures.length, 0);
});
