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

const require = createRequire(import.meta.url);
let temporary, openCurrentEvidence, cacheEvidence, cachedEvidence, EvidenceCacheWriteError;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-evidence-state-"));
  await build({ stdin: { contents: 'export { openCurrentEvidence } from "./features/Runs"; export { cacheEvidence, cachedEvidence, EvidenceCacheWriteError } from "./cache";',
    resolveDir: resolve("src"), loader: "ts" }, outfile: join(temporary, "evidence.mjs"), bundle: true, format: "esm", platform: "node",
    plugins: [{ name: "shared-react", setup(builder) {
      builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true }));
    } }] });
  ({ openCurrentEvidence, cacheEvidence, cachedEvidence, EvidenceCacheWriteError } = await import(pathToFileURL(join(temporary, "evidence.mjs")).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });
const deferred = () => {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
};
function evidence() {
  const body = Buffer.from("verified masked evidence");
  return { item: { evidenceId: "evidence", workspaceId: "project", kind: "ui_tree", size: String(body.length),
    hash: createHash("sha256").update(body).digest("hex"), sensitive: false, encrypted: false, mask: "masked",
    truncated: false, availability: "available", createdAt: "2026-10-20T00:00:00Z" }, base64: body.toString("base64") };
}
function opener(io, current = () => true, online = true) {
  const opened = [], errors = [], warnings = [];
  const pending = openCurrentEvidence({ workspace: "project", evidenceId: "evidence", online, current,
    opened: (value) => opened.push(value), unavailable: (message) => errors.push(message), cacheUnavailable: (message) => warnings.push(message) }, io);
  return { pending, opened, errors, warnings };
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
    if (this.name === "evidence") {
      if (mode === "quota") throw failure;
      const result = original.apply(this, args);
      this.transaction.abort();
      return result;
    }
    return original.apply(this, args);
  };
  try { return await usingIndexedDB(mode === "unavailable" ? { open() { throw failure; } } : new IDBFactory(), run); }
  finally { IDBObjectStore.prototype.put = original; }
}

test("online evidence is digest-verified, cached and available for a verified offline read", async () => {
  await usingIndexedDB(new IDBFactory(), async () => {
    const value = evidence(), calls = [];
    const io = { read: async (...args) => { calls.push(args); return value; }, remember: cacheEvidence, cached: cachedEvidence };
    const online = opener(io); await online.pending;
    assert.deepEqual(calls, [["project", "evidence"]]);
    assert.deepEqual(online.opened, [value]); assert.deepEqual(online.errors, []); assert.deepEqual(online.warnings, []);
    const offline = opener(io, undefined, false); await offline.pending;
    assert.deepEqual(offline.opened, [{ id: "evidence", ...value }]); assert.deepEqual(offline.errors, []); assert.deepEqual(offline.warnings, []);
    assert.equal(calls.length, 1);
  });
});

test("quota, unavailable IDB and aborted transactions retain verified online bytes with a separate cache warning", async () => {
  for (const mode of ["quota", "unavailable", "abort"]) await failingCache(mode, async () => {
    const value = evidence();
    let writes = 0;
    const ui = opener({ read: async () => value, cached: cachedEvidence, remember: async (value) => { writes++; return cacheEvidence(value); } });
    await ui.pending;
    assert.equal(writes, 1); assert.deepEqual(ui.opened, [value]); assert.deepEqual(ui.errors, []);
    assert.equal(ui.warnings.length, 1); assert.match(ui.warnings[0], /离线证据缓存未保存/); assert.match(ui.warnings[0], /已校验，仍可查看/);
    await assert.rejects(cacheEvidence(value), (error) => error instanceof EvidenceCacheWriteError && error.evidence.base64 === value.base64);
    const offline = opener({ read: async () => value, remember: cacheEvidence, cached: cachedEvidence }, undefined, false);
    await offline.pending;
    assert.deepEqual(offline.opened, []); assert.deepEqual(offline.warnings, []); assert.equal(offline.errors.length, 1);
  });
});

test("corrupt bytes, unsafe metadata and identity errors are never downgraded to storage warnings", async () => {
  const valid = evidence();
  const invalid = [
    { ...valid, base64: Buffer.from("tampered").toString("base64") },
    ...[{ hash: "broken" }, { sensitive: true }, { encrypted: true }, { mask: "mask_unreliable" }, { availability: "expired" },
      { evidenceId: "other" }, { workspaceId: "other" }].map((patch) => ({ ...valid, item: { ...valid.item, ...patch } })),
  ];
  for (const value of invalid) await failingCache("unavailable", async () => {
    let storageReads = 0;
    const io = { read: async () => value, remember: cacheEvidence, cached: async () => { storageReads++; return value; } };
    const ui = opener(io); await ui.pending;
    assert.deepEqual(ui.opened, []); assert.deepEqual(ui.warnings, []); assert.equal(ui.errors.length, 1);
    assert.match(ui.errors[0], /校验失败|仅保存已脱敏|身份/); assert.equal(storageReads, 0);
    if (value.item.evidenceId === "other" || value.item.workspaceId === "other") {
      const offline = opener(io, undefined, false); await offline.pending;
      assert.deepEqual(offline.opened, []); assert.deepEqual(offline.warnings, []); assert.match(offline.errors[0], /身份/);
    } else {
      await assert.rejects(cacheEvidence(value), (error) => !(error instanceof EvidenceCacheWriteError));
    }
  });
  const arbitrary = opener({ read: async () => valid, cached: cachedEvidence, remember: async () => { throw new Error("validation rejected"); } });
  await arbitrary.pending;
  assert.deepEqual(arbitrary.opened, []); assert.deepEqual(arbitrary.warnings, []); assert.deepEqual(arbitrary.errors, ["validation rejected"]);
});

test("a different report visit or evidence selection discards late read success and failure", async () => {
  for (const online of [true, false]) for (const reject of [true, false]) {
    let workspace = "project", run = "run", visit = 1, request = 1, remembered = false;
    const waiting = deferred();
    const ui = opener({ read: () => waiting.promise, cached: () => waiting.promise, remember: async (value) => { remembered = true; return cacheEvidence(value); } },
      () => workspace === "project" && run === "run" && visit === 1 && request === 1, online);
    workspace = "other"; run = "different"; visit++; request++;
    workspace = "project"; run = "run"; visit++;
    if (reject) waiting.reject(new Error("old read failed")); else waiting.resolve(evidence());
    await ui.pending;
    assert.deepEqual(ui.opened, []); assert.deepEqual(ui.errors, []); assert.deepEqual(ui.warnings, []); assert.equal(remembered, false);
  }
});

test("late genuine cache failures cannot show bytes or warnings after leaving or selecting another evidence", async () => {
  for (const change of ["workspace", "run", "evidence", "unmount"]) await failingCache("quota", async () => {
    const value = evidence(), captured = deferred(), release = deferred();
    let workspace = "project", run = "run", request = 1, mounted = true;
    const ui = opener({ read: async () => value, cached: cachedEvidence, remember: async (value) => {
      try { return await cacheEvidence(value); }
      catch (error) { captured.resolve(error); await release.promise; throw error; }
    } }, () => workspace === "project" && run === "run" && request === 1 && mounted);
    assert.ok(await captured.promise instanceof EvidenceCacheWriteError);
    if (change === "workspace") workspace = "other";
    if (change === "run") run = "different";
    if (change === "evidence") request++;
    if (change === "unmount") mounted = false;
    release.resolve(); await ui.pending;
    assert.deepEqual(ui.opened, []); assert.deepEqual(ui.errors, []); assert.deepEqual(ui.warnings, []);
  });
});

test("a successful cache write completed after evidence selection changes cannot reopen old evidence", async () => {
  await usingIndexedDB(new IDBFactory(), async () => {
    const value = evidence(), captured = deferred(), release = deferred();
    let request = 1;
    const ui = opener({ read: async () => value, cached: cachedEvidence, remember: async (value) => {
      const verified = await cacheEvidence(value);
      captured.resolve(); await release.promise; return verified;
    } }, () => request === 1);
    await captured.promise; request++;
    release.resolve(); await ui.pending;
    assert.deepEqual(ui.opened, []); assert.deepEqual(ui.errors, []); assert.deepEqual(ui.warnings, []);
  });
});
