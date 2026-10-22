import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";

let temporary, bridge;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-browser-bridge-"));
  const output = join(temporary, "bridge.mjs");
  await build({ entryPoints: [resolve("src/bridge.ts")], outfile: output,
    bundle: true, format: "esm", platform: "node", define: { "import.meta.env.DEV": "false" },
  });
  bridge = await import(pathToFileURL(output).href);
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });
function setGlobal(t, name, value) {
  const previous = Object.getOwnPropertyDescriptor(globalThis, name);
  Object.defineProperty(globalThis, name, { configurable: true, writable: true, value });
  t.after(() => {
    if (previous) Object.defineProperty(globalThis, name, previous);
    else delete globalThis[name];
  });
}

test("production browser uses Engine RPC and snapshot cursor without native APIs or a control token", async (t) => {
  setGlobal(t, "window", {});
  const requests = [];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    requests.push([path, options]);
    return new Response(JSON.stringify({ result: { workspaceId: "project" }, asOf: "73" }), {
      headers: { "Content-Type": "application/json" },
    });
  });
  const streams = [];
  class LocalEvents {
    constructor(path) { this.path = path; streams.push(this); }
    close() { this.closed = true; }
  }
  setGlobal(t, "EventSource", LocalEvents);
  const result = await bridge.call("studio.snapshot", "project", { include: "runs" });
  assert.deepEqual(result, { workspaceId: "project" });
  const [path, options] = requests[0];
  assert.equal(path, "/__vilox/rpc");
  assert.deepEqual(options.headers, { "Content-Type": "application/json" });
  const request = JSON.parse(options.body);
  assert.deepEqual({ method: request.method, workspaceId: request.workspaceId, params: request.params }, {
    method: "studio.snapshot", workspaceId: "project", params: { include: "runs" },
  });
  assert.ok(request.requestId);
  const received = [];
  const stop = await bridge.subscribe("project", (event) => received.push(event), () => received.push("offline"));
  assert.equal(streams[0].path, "/__vilox/events?workspace=project&after=73");
  streams[0].onmessage({ data: '{"kind":"run.updated"}' });
  assert.deepEqual(received, [{ kind: "run.updated" }]);
  stop();
  assert.equal(streams[0].closed, true);
});

test("production browser preserves Engine errors and reports unavailable Engine without another execution owner", async (t) => {
  setGlobal(t, "window", {});
  t.mock.method(globalThis, "fetch", async () => new Response(JSON.stringify({
    error: { code: "INPUT_EFFECTS_UNKNOWN", message: "Device remains fenced" },
  })));
  await assert.rejects(bridge.call("device.observe", "project"), {
    code: "INPUT_EFFECTS_UNKNOWN", message: "Device remains fenced",
  });
  globalThis.fetch = async () => new Response("Engine unavailable", { status: 503 });
  await assert.rejects(bridge.call("studio.status"), { code: "STUDIO_UNREACHABLE" });
  await assert.rejects(bridge.startEngine(), { code: "STUDIO_MANAGED_EXTERNALLY" });
});
