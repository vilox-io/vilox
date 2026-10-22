import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
import { createHash } from "node:crypto";
import { IDBFactory, IDBObjectStore } from "fake-indexeddb";
import { build } from "esbuild";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

const require = createRequire(import.meta.url);
let temporary, openCurrentReport, protectReport, ReportProtectionNotice, cacheReport, cachedReport, ReportCacheWriteError;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-report-state-"));
  const plugins = [{ name: "shared-react", setup(builder) {
    builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true }));
  } }];
  await build({ stdin: { contents: 'export { openCurrentReport } from "./App"; export { cacheReport, cachedReport, ReportCacheWriteError } from "./cache";',
    resolveDir: resolve("src"), loader: "ts" }, outfile: join(temporary, "app.mjs"), bundle: true, format: "esm", platform: "node", plugins });
  await build({ entryPoints: [resolve("src/features/Runs.tsx")], outfile: join(temporary, "runs.mjs"), bundle: true,
    format: "esm", platform: "node", plugins });
  ({ openCurrentReport, cacheReport, cachedReport, ReportCacheWriteError } = await import(pathToFileURL(join(temporary, "app.mjs")).href));
  ({ protectReport, ReportProtectionNotice } = await import(pathToFileURL(join(temporary, "runs.mjs")).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });
const deferred = () => {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
};
const flush = () => new Promise((resolve) => setImmediate(resolve));
const report = (extra = {}) => ({ workspaceId: "project", run: { workspaceId: "project", runId: "run" }, ...extra });
function opener(io, current = () => true, online = true) {
  const opened = [], errors = [], warnings = [];
  const pending = openCurrentReport({ workspace: "project", runId: "run", online, current,
    opened: (value) => opened.push(value), unavailable: (value) => errors.push(value), cacheUnavailable: (value) => warnings.push(value) }, io);
  return { pending, opened, errors, warnings };
}

test("current online and offline report reads verify workspace and run identity", async () => {
  for (const online of [true, false]) {
    const calls = [], expected = report();
    const ui = opener({ read: async (...args) => { calls.push(["read", ...args]); return expected; },
      cached: async (...args) => { calls.push(["cached", ...args]); return expected; },
      remember: async (value) => { calls.push(["remember", value]); return value; } }, undefined, online);
    await ui.pending;
    assert.deepEqual(ui.opened, [expected]); assert.deepEqual(ui.errors, []);
    assert.deepEqual(calls, online ? [["read", "project", "run"], ["remember", expected]] : [["cached", "run"]]);
    for (const wrong of [report({ workspaceId: "other" }), report({ run: { workspaceId: "other", runId: "run" } }), report({ run: { workspaceId: "project", runId: "other" } })]) {
      let remembered = false;
      const invalid = opener({ read: async () => wrong, cached: async () => wrong, remember: async (value) => { remembered = true; return value; } }, undefined, online);
      await invalid.pending;
      assert.equal(invalid.opened.length, 0); assert.match(invalid.errors[0], /身份/); assert.equal(remembered, false);
    }
  }
});

test("switching workspace, returning to an old workspace visit, or selecting another report discards late success and errors", async () => {
  for (const online of [true, false]) for (const rejected of [true, false]) {
    let workspace = "project", visit = 1, request = 1, remembered = false;
    const waiting = deferred();
    const ui = opener({ read: () => waiting.promise, cached: () => waiting.promise,
      remember: async (value) => { remembered = true; return value; } },
    () => workspace === "project" && visit === 1 && request === 1, online);
    workspace = "other"; visit++; workspace = "project"; visit++; request++;
    if (rejected) waiting.reject(new Error("old project failed")); else waiting.resolve(report());
    await ui.pending;
    assert.deepEqual(ui.opened, []); assert.deepEqual(ui.errors, []); assert.deepEqual(ui.warnings, []); assert.equal(remembered, false);
  }
});

test("a workspace change during cache persistence cannot open a stale report or display a stale cache error", async () => {
  for (const reject of [true, false]) {
    let current = true;
    const waiting = deferred();
    const ui = opener({ read: async () => report(), cached: async () => report(), remember: () => waiting.promise }, () => current);
    await flush(); current = false;
    if (reject) waiting.reject(new Error("cache failed")); else waiting.resolve(report());
    await ui.pending;
    assert.deepEqual(ui.opened, []); assert.deepEqual(ui.errors, []); assert.deepEqual(ui.warnings, []);
  }
});

function sealedReport() {
  const body = { version: "1.0.0", workspaceId: "project", run: { workspaceId: "project", runId: "run", sealedAt: "2026-10-20T00:00:00Z" },
    attempts: [], nativeScope: { workspaceId: "project", runId: "run", holds: [] }, nativeInputs: [], nativeInputOrigins: [], retryLinks: [],
    sealedAt: "2026-10-20T00:00:00Z", notice: "verified sealed content" };
  return reseal(body, body);
}
function reseal(outer, body) {
  const bytes = Buffer.from(JSON.stringify(body));
  return { ...outer, manifestHash: createHash("sha256").update(bytes).digest("hex"), sealedPayloadBase64: bytes.toString("base64") };
}
async function usingIndexedDB(factory, run) {
  const descriptor = Object.getOwnPropertyDescriptor(globalThis, "indexedDB");
  Object.defineProperty(globalThis, "indexedDB", { configurable: true, writable: true, value: factory });
  try { return await run(); }
  finally {
    if (descriptor) Object.defineProperty(globalThis, "indexedDB", descriptor);
    else delete globalThis.indexedDB;
  }
}
async function failingCache(mode, run) {
  const failure = new DOMException(mode, mode === "quota" ? "QuotaExceededError" : "SecurityError");
  const original = IDBObjectStore.prototype.put;
  if (mode === "quota" || mode === "abort") IDBObjectStore.prototype.put = function (...args) {
    if (this.name === "reports") {
      if (mode === "quota") throw failure;
      const result = original.apply(this, args);
      this.transaction.abort();
      return result;
    }
    return original.apply(this, args);
  };
  try {
    return await usingIndexedDB(mode === "unavailable" ? { open() { throw failure; } } : new IDBFactory(), () => run(failure));
  } finally { IDBObjectStore.prototype.put = original; }
}

test("real sealed-byte verification precedes quota, unavailable and aborted cache writes, without blocking the online report", async () => {
  for (const mode of ["quota", "unavailable", "abort"]) await failingCache(mode, async () => {
    const value = { ...sealedReport(), notice: "untrusted outer text" };
    let reads = 0, writes = 0;
    const ui = opener({ read: async () => { reads++; return value; }, cached: cachedReport,
      remember: async (report) => { writes++; return cacheReport(report); } });
    await ui.pending;
    assert.equal(reads, 1); assert.equal(writes, 1);
    assert.deepEqual(ui.errors, []);
    assert.equal(ui.opened.length, 1);
    assert.equal(ui.opened[0].notice, "verified sealed content");
    assert.equal(ui.opened[0].run.workspaceId, "project");
    assert.equal(ui.warnings.length, 1);
    assert.match(ui.warnings[0], /本机离线缓存未保存/);
    assert.match(ui.warnings[0], /仍可查看和导出/);
    await assert.rejects(cacheReport({ ...value, manifestHash: "broken" }), (error) => !(error instanceof ReportCacheWriteError) && /校验失败/.test(error.message));
  });
});

test("damaged seal bytes, invalid provenance and wrong sealed identity remain unavailable even when local storage is also unavailable", async () => {
  const valid = sealedReport();
  const body = JSON.parse(Buffer.from(valid.sealedPayloadBase64, "base64").toString());
  const values = [
    { ...valid, manifestHash: "broken" },
    { ...valid, sealedPayloadBase64: Buffer.from("damaged bytes").toString("base64") },
    reseal(valid, { ...body, workspaceId: "other" }),
    reseal(valid, { ...body, run: { ...body.run, runId: "other" } }),
    reseal(valid, { ...body, run: { ...body.run, workspaceId: "other" } }),
    reseal(valid, { ...body, nativeScope: undefined }),
  ];
  for (const value of values) await failingCache("unavailable", async () => {
    const ui = opener({ read: async () => value, cached: cachedReport, remember: cacheReport });
    await ui.pending;
    assert.deepEqual(ui.opened, []); assert.deepEqual(ui.warnings, []);
    assert.equal(ui.errors.length, 1); assert.match(ui.errors[0], /校验失败|身份|当前协议/);
  });
});

test("late genuine cache-write failures after a workspace visit change never open a report or display any warning", async () => {
  await failingCache("quota", async () => {
    let workspace = "project", visit = 1;
    const captured = deferred(), release = deferred();
    const ui = opener({ read: async () => sealedReport(), cached: cachedReport,
      remember: async (value) => {
        try { return await cacheReport(value); }
        catch (error) { captured.resolve(error); await release.promise; throw error; }
      } }, () => workspace === "project" && visit === 1);
    assert.ok(await captured.promise instanceof ReportCacheWriteError);
    workspace = "other"; visit++; workspace = "project"; visit++;
    release.resolve(); await ui.pending;
    assert.deepEqual(ui.opened, []); assert.deepEqual(ui.errors, []); assert.deepEqual(ui.warnings, []);
  });
});

test("offline storage failures remain unavailable and arbitrary remember errors are never downgraded into cache warnings", async () => {
  await failingCache("unavailable", async () => {
    const offline = opener({ read: async () => sealedReport(), cached: cachedReport, remember: cacheReport }, undefined, false);
    await offline.pending;
    assert.deepEqual(offline.opened, []); assert.deepEqual(offline.warnings, []); assert.equal(offline.errors.length, 1);
  });
  const error = new Error("invalid returned report");
  const online = opener({ read: async () => sealedReport(), cached: cachedReport, remember: async () => { throw error; } });
  await online.pending;
  assert.deepEqual(online.opened, []); assert.deepEqual(online.warnings, []); assert.deepEqual(online.errors, [error.message]);
});

function protection(invoke) {
  let now = Date.parse("2026-10-20T00:00:00Z"), sequence = 0;
  const timers = new Map(), calls = [], views = [];
  const lease = (extra = {}) => ({ leaseId: "view-owned", workspaceId: "project", runId: "run", expiresAt: new Date(now + 90000).toISOString(), ...extra });
  const stop = protectReport("project", "run", (value) => views.push(value), {
    invoke: async (...args) => { calls.push(args); return invoke(args[0], args[1], lease); },
    schedule: (callback, delay) => { const id = ++sequence; timers.set(id, { callback, at: now + delay }); return id; },
    clear: (id) => timers.delete(id), now: () => now,
  });
  async function advance(ms) {
    const target = now + ms;
    while (true) {
      const next = [...timers].filter(([, timer]) => timer.at <= target).sort((a, b) => a[1].at - b[1].at)[0];
      if (!next) break;
      timers.delete(next[0]); now = next[1].at; next[1].callback(); await flush();
    }
    now = target; await flush();
  }
  return { stop, advance, calls, views, view: () => views.at(-1), lease, timers };
}

test("report protection remains pending until a scoped lease, renews from actual receipts, and closes only its own lease", async () => {
  const waiting = deferred();
  const ui = protection(async (method, _params, lease) => method === "report.open" ? waiting.promise : lease());
  assert.equal(ui.view().state, "pending");
  waiting.resolve(ui.lease()); await flush();
  assert.equal(ui.view().state, "protected");
  const firstExpiry = ui.view().expiresAt;
  await ui.advance(30000);
  assert.equal(ui.view().state, "protected"); assert.ok(ui.view().expiresAt > firstExpiry);
  assert.deepEqual(ui.calls.slice(0, 2), [["report.open", { runId: "run" }], ["report.renew", { leaseId: "view-owned" }]]);
  ui.stop(); ui.stop(); await ui.advance(180000);
  assert.deepEqual(ui.calls.at(-1), ["report.close", { leaseId: "view-owned" }]);
  assert.equal(ui.calls.filter(([method]) => method === "report.close").length, 1);
  assert.equal(ui.timers.size, 0);
});

test("open and renewal failures produce persistent unprotected warnings and never retry", async () => {
  for (const failing of ["report.open", "report.renew"]) {
    const ui = protection(async (method, _params, lease) => {
      if (method === failing) throw new Error(failing === "report.open" ? "REPORT_VIEW_LEASE_BUDGET" : "VIEW_LEASE_EXPIRED");
      return lease();
    });
    await flush(); if (failing === "report.renew") await ui.advance(30000);
    assert.equal(ui.view().state, "unprotected");
    const count = ui.calls.length; await ui.advance(180000);
    assert.equal(ui.calls.length, count); assert.equal(ui.timers.size, 0);
    const html = renderToStaticMarkup(createElement(ReportProtectionNotice, { protection: ui.view() }));
    assert.match(html, /warning-text/); assert.match(html, /没有证据保留保护/); assert.match(html, /未自动重试/);
    assert.match(html, /REPORT_VIEW_LEASE_BUDGET|VIEW_LEASE_EXPIRED/);
    ui.stop();
  }
});

test("a hung renewal expires locally and a late success cannot reinstate protection", async () => {
  const waiting = deferred();
  const ui = protection(async (method, _params, lease) => method === "report.renew" ? waiting.promise : lease());
  await flush(); await ui.advance(90000);
  assert.equal(ui.view().state, "unprotected"); assert.match(ui.view().error, /到期/);
  waiting.resolve(ui.lease()); await flush();
  assert.equal(ui.view().state, "unprotected"); assert.equal(ui.timers.size, 0);
  assert.equal(ui.calls.filter(([method]) => method === "report.renew").length, 1);
  ui.stop();
});

test("a late open after leaving closes its exact lease without changing UI, while mismatched receipts fail closed", async () => {
  const waiting = deferred();
  const ui = protection(async (method) => method === "report.open" ? waiting.promise : {});
  ui.stop(); waiting.resolve(ui.lease()); await flush();
  assert.deepEqual(ui.views, [{ state: "pending" }]);
  assert.deepEqual(ui.calls.at(-1), ["report.close", { leaseId: "view-owned" }]);
  for (const patch of [{ workspaceId: "other" }, { runId: "other" }, { expiresAt: "invalid" }, { leaseId: "" }]) {
    const invalid = protection(async (_method, _params, lease) => lease(patch));
    await flush(); assert.equal(invalid.view().state, "unprotected"); assert.equal(invalid.timers.size, 0); invalid.stop();
    assert.equal(invalid.calls.length, 1);
  }
});
