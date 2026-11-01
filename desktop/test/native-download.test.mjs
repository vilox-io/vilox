import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";

let temporary, downloadFeedback, retainDownloadFeedback, downloadMessage, subscribeNativeDownloads;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-native-download-"));
  const output = join(temporary, "download.mjs");
  await build({ entryPoints: [resolve("src/native-download.ts")], outfile: output, bundle: true, format: "esm", platform: "node" });
  ({ downloadFeedback, retainDownloadFeedback, downloadMessage, subscribeNativeDownloads } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });

const started = { downloadId: "download-123-1", status: "started", fileName: "search.zip" };
const completed = { ...started, status: "completed", path: "/Users/example/Downloads/search.zip" };
const tick = () => new Promise((resolve) => setImmediate(resolve));

test("only actual completion has a saved-file message; malformed event fields are rejected", () => {
  assert.deepEqual(downloadFeedback(started), started);
  assert.deepEqual(downloadFeedback(completed), completed);
  assert.match(downloadMessage(started), /正在下载/);
  assert.doesNotMatch(downloadMessage(started), /已保存/);
  assert.equal(downloadMessage(completed), "导出包已保存：/Users/example/Downloads/search.zip");
  for (const payload of [null, {}, { ...completed, path: undefined }, { ...completed, path: "blob:secret-url" },
    { ...completed, code: "DOWNLOAD_FAILED" }, { ...started, downloadId: "blob:secret" }, { ...started, fileName: "../escape.zip" },
    { ...started, status: "failed" }, { ...started, status: "ok" }]) assert.equal(downloadFeedback(payload), null);
  const failure = downloadFeedback({ downloadId: started.downloadId, status: "failed", code: "DOWNLOAD_SAVE_FAILED", rawURL: "blob:private-value" });
  assert.ok(failure);
  assert.doesNotMatch(JSON.stringify(failure), /private-value/);
  assert.match(downloadMessage(failure), /失败/);
  assert.doesNotMatch(downloadMessage(failure), /已保存/);
});

test("parallel downloads retain separate outcomes and a late start cannot undo completion", () => {
  const other = { ...started, downloadId: "download-123-2", fileName: "search (1).zip" };
  let state = retainDownloadFeedback([], started);
  state = retainDownloadFeedback(state, other);
  state = retainDownloadFeedback(state, completed);
  assert.deepEqual(state, [completed, other]);
  assert.equal(retainDownloadFeedback(state, started), state);
  const failure = { downloadId: other.downloadId, status: "rejected", code: "DOWNLOAD_SOURCE_REJECTED" };
  assert.deepEqual(retainDownloadFeedback(state, failure), [completed, failure]);
});

test("browser entry does not load native event APIs", async () => {
  let registered = 0;
  const stop = subscribeNativeDownloads(false, () => assert.fail("unexpected feedback"), async () => { registered++; return () => {}; });
  stop();
  await tick();
  assert.equal(registered, 0);
});

test("native listener delivers actual events and stops exactly once on repeated cleanup", async () => {
  const events = [];
  let receiver, stopped = 0;
  const stop = subscribeNativeDownloads(true, (event) => events.push(event), async (callback) => { receiver = callback; return () => stopped++; });
  await tick();
  receiver(started); receiver(completed); receiver({ status: "nonsense" });
  assert.deepEqual(events, [started, completed]);
  stop(); stop(); receiver({ ...completed, downloadId: "download-123-3" });
  assert.equal(stopped, 1);
  assert.equal(events.length, 2);
});

test("late listener registration is released after unmount without delivering stale feedback", async () => {
  let resolveRegistration, receiver, stopped = 0;
  const received = [];
  const stop = subscribeNativeDownloads(true, (feedback) => received.push(feedback), (callback) => {
    receiver = callback;
    return new Promise((resolve) => { resolveRegistration = resolve; });
  });
  await tick();
  stop(); receiver(completed);
  resolveRegistration(() => stopped++);
  await tick();
  assert.equal(stopped, 1);
  assert.deepEqual(received, []);
});

test("registration failures are visible only while the App listener is active", async () => {
  const received = [];
  subscribeNativeDownloads(true, (feedback) => received.push(feedback), async () => { throw new Error("private underlying details"); });
  await tick();
  assert.deepEqual(received, [{ downloadId: "download-listener", status: "failed", code: "DOWNLOAD_LISTENER_UNAVAILABLE" }]);
  assert.doesNotMatch(downloadMessage(received[0]), /private/);
  const stop = subscribeNativeDownloads(true, () => assert.fail("unmounted error"), async () => { throw new Error("late failure"); });
  stop();
  await tick();
});

test("App owns native download feedback independently of generic operation success messages", async () => {
  const source = await readFile(resolve("src/App.tsx"), "utf8");
  const controller = await readFile(resolve("src/StudioContext.tsx"), "utf8");
  assert.match(source, /useStudioController\(\)/);
  assert.match(controller, /useEffect\(\s*\(\) =>\s*subscribeNativeDownloads\(\s*"__TAURI_INTERNALS__" in window/);
  assert.match(source, /downloads\.map\(\(download\) =>/);
  assert.match(source, /downloadMessage\(download\)/);
  assert.match(source, /download\.status === "failed" \|\| download\.status === "rejected" \? "alert" : "status"/);
});
