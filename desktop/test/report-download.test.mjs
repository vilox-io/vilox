import { before, after, test } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
let directory, downloadReport, startReportDownload;
before(async () => {
  directory = await mkdtemp(join(tmpdir(), "vilox-report-stream-"));
  const output = join(directory, "report.mjs");
  await build({ entryPoints: [resolve("src/report-download.ts")], outfile: output, bundle: true, platform: "node", format: "esm" });
  ({ downloadReport, startReportDownload } = await import(pathToFileURL(output).href));
});
after(async () => { if (directory) await rm(directory, { recursive: true }); });
function fixture(native = false, patch = {}) {
  const archiveId = "archive_" + "a".repeat(32);
  const archive = { archiveId, runId: "run", fileName: `vilox-report-${archiveId}.zip`, byteLength: 1073741824,
    chunkBytes: 524288, sha256: "b".repeat(64), expiresAt: new Date(Date.now() + 60000).toISOString(), ...patch };
  let current = true;
  const calls = [], progress = [], saved = [];
  const io = {
    native: () => native,
    invoke: async (method, workspace, params) => { calls.push([method, workspace, params]); if (method === "report.export") return archive; assert.equal(method, "report.exportClose"); return { closed: true }; },
    start: (workspace, result, ownership) => { ownership(true); calls.push(["browser-stream", workspace, result.archiveId]); },
    save: async (request, changed, signal, ownership) => {
      ownership(true); saved.push(request); calls.push(["native-stream", request.downloadId]);
      changed({ downloadId: request.downloadId, received: 524288, byteLength: archive.byteLength, fileName: archive.fileName });
      return { downloadId: request.downloadId, path: "/Users/test/report.zip", fileName: "report.zip", byteLength: archive.byteLength };
    },
  };
  return { archive, calls, progress, saved, io, run: signal => downloadReport("project", "run", () => current, value => progress.push(value), io, signal), invalidate: () => { current = false; } };
}
function deferred() { let resolve; const promise = new Promise(done => { resolve = done; }); return { promise, resolve }; }

test("browser transfers a 1 GiB descriptor to the attachment stream without reading bytes or building a Blob", async () => {
  const ui = fixture(); assert.equal(await ui.run(), ui.archive);
  assert.deepEqual(ui.calls, [["report.export", "project", { runId: "run" }], ["browser-stream", "project", ui.archive.archiveId]]);
  assert.deepEqual(ui.progress.map(value => value.phase), ["preparing", "started"]);
  assert.equal(ui.progress.at(-1).received, 0); assert.equal(ui.saved.length, 0);
});

test("native streaming reports complete only after its exact saved-file receipt, with no archive bytes in React", async () => {
  const ui = fixture(true); await ui.run();
  assert.equal(ui.calls.filter(call => call[0] === "report.exportRead").length, 0);
  assert.equal(ui.calls.filter(call => call[0] === "report.exportClose").length, 0);
  assert.equal(ui.saved[0].archive, ui.archive);
  assert.deepEqual(ui.progress.map(value => value.phase), ["preparing", "reading", "completed"]);
  assert.equal(ui.progress.at(-1).path, "/Users/test/report.zip");
});

test("invalid descriptors close only an actually owned archive and never hand off a download", async () => {
  for (const patch of [{ archiveId: "../other" }, { runId: "other" }, { fileName: "../report.zip" }, { byteLength: 0 },
    { byteLength: 1073741825 }, { chunkBytes: 1 }, { sha256: "bad" }, { expiresAt: "bad" }, { expiresAt: new Date(0).toISOString() }]) {
    const ui = fixture(false, patch);
    await assert.rejects(ui.run(), /归档身份/);
    assert.equal(ui.calls.some(call => call[0] === "browser-stream"), false);
    assert.equal(ui.calls.filter(call => call[0] === "report.exportClose").length, patch.archiveId || patch.runId ? 0 : 1);
  }
});

test("owner change or cancellation before handoff closes the original archive without starting a download", async () => {
  for (const cancel of [false, true]) {
    const ui = fixture(), waiting = deferred(), abort = new AbortController(), invoke = ui.io.invoke;
    ui.io.invoke = async (...args) => { const value = await invoke(...args); if (args[0] === "report.export") await waiting.promise; return value; };
    const result = ui.run(abort.signal); await Promise.resolve();
    if (cancel) abort.abort(); else ui.invalidate(); waiting.resolve(); await result;
    assert.deepEqual(ui.calls.map(call => call[0]), ["report.export", "report.exportClose"]);
  }
});

test("native pre-accept failure leaves cleanup with React; accepted failure never races the Rust close owner", async () => {
  for (const accepted of [false, true]) {
    const ui = fixture(true);
    ui.io.save = async (request, changed, signal, ownership) => { ownership(accepted); throw new Error("SAVE_FAILED"); };
    await assert.rejects(ui.run(), /SAVE_FAILED/);
    assert.equal(ui.calls.filter(call => call[0] === "report.exportClose").length, accepted ? 0 : 1);
    assert.equal(ui.progress.some(value => value.phase === "completed"), false);
  }
});

test("native cancellation has the same exact signal and never claims saved bytes", async () => {
  const ui = fixture(true), abort = new AbortController(), entered = deferred();
  ui.io.save = async (request, changed, signal, ownership) => {
    ownership(true); assert.equal(signal, abort.signal); entered.resolve();
    await new Promise(resolve => signal.addEventListener("abort", resolve, { once: true }));
    throw new Error("REPORT_SAVE_CANCELLED");
  };
  const result = ui.run(abort.signal); await entered.promise; abort.abort(); await result;
  assert.equal(ui.progress.at(-1).phase, "cancelled");
  assert.equal(ui.calls.filter(call => call[0] === "report.exportClose").length, 0);
});

test("a native picker cancellation or malformed saved receipt cannot become completed", async () => {
  for (const malformed of [false, true]) {
    const ui = fixture(true);
    ui.io.save = async (request, progress, signal, ownership) => { ownership(true); return malformed ? { downloadId: "other", path: "/other", fileName: "report.zip", byteLength: 1 } : null; };
    if (malformed) await assert.rejects(ui.run(), /保存结果身份/); else await ui.run();
    assert.equal(ui.progress.some(value => value.phase === "completed"), false);
  }
});

test("a same-origin anchor starts the real attachment URL and has no Blob URL lifecycle", async t => {
  const actions = [], previous = globalThis.document;
  t.after(() => { if (previous) globalThis.document = previous; else delete globalThis.document; });
  globalThis.document = { createElement: () => ({ remove: () => actions.push("remove"), click() { actions.push(["click", this.href, this.download]); } }), body: { appendChild: () => actions.push("append") } };
  const ui = fixture();
  startReportDownload("project one", ui.archive, () => actions.push("transfer"));
  assert.deepEqual(actions, ["append", "transfer", ["click", `/__vilox/report-download?workspace=project+one&archive=${ui.archive.archiveId}`, ui.archive.fileName], "remove"]);
});

test("cancellation racing a verified final native publication is displayed as a saved file", async () => {
  const ui = fixture(true), abort = new AbortController();
  ui.io.save = async (request, progress, signal, ownership) => {
    ownership(true); abort.abort();
    return { downloadId: request.downloadId, path: "/Users/test/completed.zip", fileName: "completed.zip", byteLength: request.archive.byteLength };
  };
  await ui.run(abort.signal);
  assert.equal(ui.progress.at(-1).phase, "completed");
  assert.equal(ui.progress.at(-1).path, "/Users/test/completed.zip");
});

test("a synchronous browser click failure returns archive cleanup to the UI", async t => {
  const previous = globalThis.document, ownership = [];
  t.after(() => { if (previous) globalThis.document = previous; else delete globalThis.document; });
  globalThis.document = { createElement: () => ({ remove() {}, click() { throw new Error("CLICK_FAILED"); } }), body: { appendChild() {} } };
  const ui = fixture();
  ui.io.start = (workspace, archive, transfer) => startReportDownload(workspace, archive, value => { ownership.push(value); transfer(value); });
  await assert.rejects(ui.run(), /CLICK_FAILED/);
  assert.deepEqual(ownership, [true, false]);
  assert.deepEqual(ui.calls.at(-1), ["report.exportClose", "project", { archiveId: ui.archive.archiveId }]);
  assert.equal(ui.progress.some(value => value.phase === "started"), false);
});
