import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
let temporary, bridge, server, origin;
const requests = [], streams = [];
const originalFetch = globalThis.fetch, originalWindow = globalThis.window, originalEvents = globalThis.EventSource;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-typed-transport-"));
  const output = join(temporary, "bridge.mjs");
  await build({ entryPoints: [resolve("src/bridge.ts")], outfile: output, bundle: true, format: "esm", platform: "node" });
  bridge = await import(pathToFileURL(output).href);
  server = createServer(async (request, response) => {
    const chunks = []; for await (const chunk of request) chunks.push(chunk);
    const rpc = JSON.parse(Buffer.concat(chunks).toString("utf8")); requests.push(rpc);
    response.setHeader("Content-Type", "application/json");
    if (rpc.requestId === "lost-after-admission") { request.socket.destroy(); return; }
    if (rpc.requestId === "truncated-response") { response.end('{"result":'); return; }
    if (rpc.requestId === "engine-error") {
      response.statusCode = 503;
      response.end(JSON.stringify({ error: { code: "INPUT_EFFECTS_UNKNOWN", message: "retained", data: { inputId: "original-input" } } })); return;
    }
    response.end(JSON.stringify({ result: { schemaHash: "schema", asOf: "101", workspaces: [], devices: [], candidates: [], manualHolds: [], preparations: [], revisions: {}, pages: {} }, asOf: "101" }));
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  origin = `http://127.0.0.1:${server.address().port}`;
  globalThis.window = {};
  globalThis.fetch = (url, options) => originalFetch(new URL(url, origin), options);
  globalThis.EventSource = class {
    constructor(url) { this.url = url; streams.push(this); }
    close() { this.closed = true; }
  };
});
after(async () => {
  globalThis.fetch = originalFetch;
  if (originalWindow === undefined) delete globalThis.window; else globalThis.window = originalWindow;
  if (originalEvents === undefined) delete globalThis.EventSource; else globalThis.EventSource = originalEvents;
  if (server) await new Promise(resolve => server.close(resolve));
  if (temporary) await rm(temporary, { recursive: true });
});
test("real HTTP sends exact request and retains the snapshot event cursor", async () => {
  assert.equal((await bridge.call("studio.snapshot", "project", {}, "snapshot-request")).asOf, "101");
  assert.deepEqual(requests.at(-1), { method: "studio.snapshot", workspaceId: "project", params: {}, requestId: "snapshot-request" });
  const stop = await bridge.subscribe("project", () => {}, () => {});
  assert.equal(streams.at(-1).url, "/__vilox/events?workspace=project&after=101");
  stop(); assert.equal(streams.at(-1).closed, true);
});
test("real HTTP Engine error retains unknown data and exact identity without resubmission", async () => {
  const before = requests.length;
  await assert.rejects(bridge.call("run.start", "project", { definitionHash: "definition", deviceIds: ["ios"] }, "engine-error"), error => {
    assert.ok(error instanceof bridge.StudioError);
    assert.equal(error.code, "INPUT_EFFECTS_UNKNOWN");
    assert.deepEqual(error.data, { inputId: "original-input" });
    assert.deepEqual(error.request, { method: "run.start", workspaceId: "project", requestId: "engine-error" }); return true;
  });
  assert.equal(requests.length - before, 1);
});
test("real socket loss/truncated JSON stay uncertain without retry or copying payload to error", async () => {
  for (const requestId of ["lost-after-admission", "truncated-response"]) {
    const before = requests.length;
    await assert.rejects(bridge.call("verification.submit", "project", { goal: "sensitive-goal", execute: false }, requestId), error => {
      assert.equal(error.code, "STUDIO_UNREACHABLE");
      assert.deepEqual(error.request, { method: "verification.submit", workspaceId: "project", requestId });
      assert.equal(error.data, undefined); assert.ok(!JSON.stringify(error).includes("sensitive-goal")); return true;
    });
    assert.equal(requests.length - before, 1);
  }
});
