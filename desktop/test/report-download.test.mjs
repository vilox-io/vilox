import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createHash } from "node:crypto";
import { build } from "esbuild";

let temporary, downloadReport, saveReportBlob;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-report-download-"));
  const output = join(temporary, "download.mjs");
  await build({ entryPoints: [resolve("src/report-download.ts")], outfile: output, bundle: true, format: "esm", platform: "node" });
  ({ downloadReport, saveReportBlob } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });
const digest = (data) => createHash("sha256").update(data).digest("hex");
const chunkBytes = 524288;
function fixture(change = {}) {
  const bytes = Buffer.alloc(chunkBytes + 257);
  for (let index = 0; index < bytes.length; index++) bytes[index] = index % 256;
  bytes.set([0x50, 0x4b, 3, 4]);
  const archive = { archiveId: "archive_owned", runId: "run", fileName: "vilox-report-owned.zip", byteLength: bytes.length,
    chunkBytes, sha256: digest(bytes), expiresAt: new Date(Date.now() + 3600000).toISOString(), ...change };
  const calls = [], saved = [], progress = [];
  let current = true, transform = (value) => value;
  const io = {
    invoke: async (method, workspace, params) => {
      calls.push([method, workspace, params]);
      if (method === "report.export") return archive;
      if (method === "report.exportClose") return { closed: true };
      assert.equal(method, "report.exportRead");
      const chunk = bytes.subarray(params.offset, params.offset + chunkBytes);
      return transform({ archiveId: archive.archiveId, offset: params.offset, byteLength: bytes.length,
        base64: chunk.toString("base64"), sha256: digest(chunk), eof: params.offset + chunk.length === bytes.length });
    },
    save: async (blob, fileName) => { saved.push({ blob, fileName }); calls.push(["save"]); },
  };
  const run = () => downloadReport("project", "run", () => current, (value) => progress.push(value), io);
  return { bytes, archive, calls, saved, progress, io, run, invalidate: () => { current = false; }, transform: (fn) => { transform = fn; } };
}
const deferred = () => {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
};
const flush = () => new Promise((resolve) => setImmediate(resolve));

test("opaque export reads fixed chunks, verifies and saves exact ZIP bytes after cleanup confirmation", async () => {
  const ui = fixture();
  const result = await ui.run();
  assert.equal(result, ui.archive);
  assert.deepEqual(ui.calls, [["report.export", "project", { runId: "run", profile: "share" }],
    ["report.exportRead", "project", { archiveId: "archive_owned", offset: 0 }],
    ["report.exportRead", "project", { archiveId: "archive_owned", offset: chunkBytes }],
    ["report.exportClose", "project", { archiveId: "archive_owned" }], ["save"]]);
  assert.equal(ui.saved.length, 1);
  assert.equal(ui.saved[0].fileName, ui.archive.fileName);
  assert.equal(ui.saved[0].blob.type, "application/zip");
  assert.deepEqual(Buffer.from(await ui.saved[0].blob.arrayBuffer()), ui.bytes);
  assert.deepEqual(ui.progress.map((item) => item.phase), ["preparing", "reading", "reading", "started"]);
  assert.deepEqual(ui.progress.filter((item) => item.phase === "reading").map((item) => item.received), [chunkBytes, ui.bytes.length]);
  assert.equal(ui.progress.at(-1).sha256, digest(ui.bytes));
});

test("invalid archive scope, filename, size, chunk budget, hash or expiry never becomes a download", async () => {
  for (const patch of [{ archiveId: "" }, { archiveId: "../escape" }, { runId: "other" }, { fileName: "../report.zip" },
    { fileName: "vilox-report-wrong.bin" }, { byteLength: 0 }, { byteLength: 1073741825 }, { byteLength: 5.5 },
    { chunkBytes: 1 }, { sha256: "invalid" }, { expiresAt: "bad" }, { expiresAt: new Date(0).toISOString() }]) {
    const ui = fixture(patch);
    await assert.rejects(ui.run(), /归档身份/);
    assert.equal(ui.saved.length, 0); assert.equal(ui.calls.filter(([method]) => method === "report.exportRead").length, 0);
    assert.equal(ui.progress.some((item) => item.phase === "started"), false);
    const close = ui.calls.filter(([method]) => method === "report.exportClose");
    assert.equal(close.length, patch.archiveId !== undefined || patch.runId ? 0 : 1);
  }
});

test("wrong chunk owner, offset, length, eof, encoding and SHA256 fail closed and release only the owned archive", async () => {
  for (const change of [
    (value) => ({ ...value, archiveId: "other" }),
    (value) => ({ ...value, offset: value.offset + 1 }),
    (value) => ({ ...value, byteLength: value.byteLength + 1 }),
    (value) => ({ ...value, eof: !value.eof }),
    (value) => ({ ...value, base64: value.base64.slice(4) }),
    (value) => ({ ...value, base64: "!".repeat(value.base64.length) }),
    (value) => ({ ...value, sha256: "a".repeat(64) }),
  ]) {
    const ui = fixture(); ui.transform(change);
    await assert.rejects(ui.run(), /分块/);
    assert.equal(ui.saved.length, 0); assert.equal(ui.progress.some((item) => item.phase === "started"), false);
    assert.deepEqual(ui.calls.at(-1), ["report.exportClose", "project", { archiveId: "archive_owned" }]);
    assert.equal(ui.calls.filter(([method]) => method === "report.exportRead").length, 1);
  }
});

test("read errors and cleanup failures are visible, never retried, and never show a successful download", async () => {
  for (const readFails of [false, true]) {
    const ui = fixture(), invoke = ui.io.invoke;
    ui.io.invoke = async (...args) => {
      if (args[0] === "report.exportClose" || readFails && args[0] === "report.exportRead") {
        ui.calls.push(args); throw new Error(args[0] === "report.exportRead" ? "READ_FAILED" : "CLOSE_FAILED");
      }
      return invoke(...args);
    };
    await assert.rejects(ui.run(), readFails ? /READ_FAILED.*暂存归档清理未确认/ : /暂存归档清理未确认/);
    assert.equal(ui.saved.length, 0); assert.equal(ui.progress.some((item) => item.phase === "started"), false);
    assert.equal(ui.calls.filter(([method]) => method === "report.exportClose").length, 1);
  }
});

test("workspace, report, offline or unmount invalidation cannot dispatch a late download at any request boundary", async () => {
  for (const at of ["report.export", "report.exportRead", "report.exportClose"]) {
    const ui = fixture(), invoke = ui.io.invoke, waiting = deferred();
    let intercepted = false;
    ui.io.invoke = async (...args) => {
      const value = await invoke(...args);
      if (args[0] === at && !intercepted) { intercepted = true; await waiting.promise; }
      return value;
    };
    const result = ui.run();
    while (!intercepted) await flush();
    ui.invalidate(); waiting.resolve(); await result;
    assert.equal(ui.saved.length, 0);
    assert.equal(ui.progress.some((item) => item.phase === "started"), false);
    assert.equal(ui.calls.filter(([method]) => method === "report.exportClose").length, 1);
  }
});

test("a browser dispatch error is not a saved-file success and its owned Blob URL is always revoked", async () => {
  const originalDocument = globalThis.document, create = URL.createObjectURL, revoke = URL.revokeObjectURL;
  const actions = [];
  URL.createObjectURL = (blob) => { assert.equal(blob.type, "application/zip"); actions.push("url"); return "blob:owned"; };
  URL.revokeObjectURL = (url) => actions.push(["revoke", url]);
  let fail = false;
  globalThis.document = { createElement: () => ({ remove: () => actions.push("remove"), click() {
    actions.push(["click", this.href, this.download]); if (fail) throw new Error("WEBVIEW_DISPATCH_FAILED");
  } }), body: { appendChild: () => actions.push("append") } };
  try {
    await saveReportBlob(new Blob(["PK\x03\x04"], { type: "application/zip" }), "vilox-report-owned.zip");
    assert.deepEqual(actions, ["url", "append", ["click", "blob:owned", "vilox-report-owned.zip"], "remove", ["revoke", "blob:owned"]]);
    actions.length = 0; fail = true;
    await assert.rejects(saveReportBlob(new Blob([], { type: "application/zip" }), "vilox-report-owned.zip"), /WEBVIEW_DISPATCH_FAILED/);
    assert.deepEqual(actions.at(-1), ["revoke", "blob:owned"]);
    const ui = fixture(); ui.io.save = async () => { throw new Error("DOWNLOAD_REJECTED"); };
    await assert.rejects(ui.run(), /DOWNLOAD_REJECTED/);
    assert.equal(ui.progress.some((item) => item.phase === "started"), false);
  } finally { globalThis.document = originalDocument; URL.createObjectURL = create; URL.revokeObjectURL = revoke; }
});
