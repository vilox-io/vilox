import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";

let temporary, call, StudioError;
const originalFetch = globalThis.fetch, originalWindow = globalThis.window;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-bridge-response-"));
  const output = join(temporary, "bridge.mjs");
  await build({ entryPoints: [resolve("src/bridge.ts")], outfile: output, bundle: true, format: "esm", platform: "node" });
  ({ call, StudioError } = await import(pathToFileURL(output).href));
  globalThis.window = {};
});
after(async () => {
  globalThis.fetch = originalFetch;
  if (originalWindow === undefined) delete globalThis.window; else globalThis.window = originalWindow;
  if (temporary) await rm(temporary, { recursive: true });
});

test("an Engine error keeps its data and exact request identity even on a 503 response", async () => {
  const requests = [], data = { verificationId: `verification_${"a".repeat(32)}`, state: "running" };
  globalThis.fetch = async (_url, options) => {
    requests.push(JSON.parse(options.body));
    return { ok: false, status: 503, json: async () => ({ error: { code: "MUTATION_RESULT_NOT_DURABLE", message: "result persistence failed", data } }) };
  };
  await assert.rejects(call("verification.submit", "project", { goal: "search" }, "123:request"), (error) => {
    assert.ok(error instanceof StudioError);
    assert.equal(error.code, "MUTATION_RESULT_NOT_DURABLE");
    assert.deepEqual(error.data, data);
    assert.deepEqual(error.request, { method: "verification.submit", workspaceId: "project", requestId: "123:request" });
    return true;
  });
  assert.equal(requests.length, 1);
  assert.deepEqual(requests[0].params, { goal: "search" });
});

test("response loss records a locator without copying request parameters or resubmitting", async () => {
  let calls = 0;
  globalThis.fetch = async () => { calls++; throw new Error("network interrupted"); };
  await assert.rejects(call("verification.submit", "project", { password: "must-not-enter-error" }, "123:lost"), (error) => {
    assert.equal(error.code, "STUDIO_UNREACHABLE");
    assert.equal(error.request.requestId, "123:lost");
    assert.equal(error.data, undefined);
    assert.ok(!JSON.stringify(error).includes("must-not-enter-error"));
    return true;
  });
  assert.equal(calls, 1);
});

test("truncated or malformed responses stay uncertain while canonical void responses are accepted", async () => {
  for (const value of [null, {}, "not-an-envelope"]) {
    globalThis.fetch = async () => ({ ok: true, json: async () => value });
    await assert.rejects(call("verification.submit", "project", {}, "123:invalid"), (error) => error.code === "STUDIO_UNREACHABLE" && error.request.requestId === "123:invalid");
  }
  globalThis.fetch = async () => ({ ok: true, json: async () => { throw new SyntaxError("truncated"); } });
  await assert.rejects(call("verification.submit", "project", {}, "123:truncated"), (error) => error.code === "STUDIO_UNREACHABLE");
  globalThis.fetch = async () => ({ ok: true, json: async () => ({ asOf: "42" }) });
  assert.equal(await call("example.void", "project", {}, "123:void"), undefined);
});
