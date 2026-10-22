import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";

let temporary, bridge;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-engine-start-"));
  const output = join(temporary, "bridge.mjs");
  await build({ entryPoints: [resolve("src/bridge.ts")], outfile: output, bundle: true, format: "esm", platform: "node" });
  bridge = await import(pathToFileURL(output).href);
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });
function native(t, invoke) {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "window");
  Object.defineProperty(globalThis, "window", { configurable: true, writable: true, value: { __TAURI_INTERNALS__: { invoke } } });
  t.after(() => {
    if (previous) Object.defineProperty(globalThis, "window", previous);
    else delete globalThis.window;
  });
}

test("native startup translates structured process facts without retrying", async (t) => {
  let failure, calls = 0;
  native(t, async (command) => { assert.equal(command, "engine_start"); calls++; throw failure; });
  const reasons = [
    [{ code: "STUDIO_RUNTIME_UNAVAILABLE", diagnosticTruncated: false }, /配套运行组件/],
    [{ code: "STUDIO_ENGINE_START_FAILED", diagnosticTruncated: false }, /无法启动本机/],
    [{ code: "STUDIO_ENGINE_START_TIMEOUT", diagnosticTruncated: false }, /未在启动时限/],
    [{ code: "STUDIO_ENGINE_READY_INVALID", diagnosticTruncated: false }, /回执.*未能核对/],
    [{ code: "STUDIO_ENGINE_MONITOR_FAILED", diagnosticTruncated: false }, /无法确认.*进程状态/],
    [{ code: "STUDIO_ENGINE_EXITED", exitCode: 0, diagnosticTruncated: false }, /退出码 0/],
    [{ code: "STUDIO_ENGINE_EXITED", exitCode: 70, diagnosticTruncated: true }, /退出码 70/],
    [{ code: "STUDIO_ENGINE_EXITED", signal: 15, diagnosticTruncated: false }, /信号 15/],
    [{ code: "STUDIO_UNSUPPORTED_STATE_FORMAT", exitCode: 70, diagnosticTruncated: false }, /数据库格式不受.*原数据库未更改/],
  ];
  for (const [reason, message] of reasons) {
    failure = Object.freeze(reason);
    const before = calls;
    await assert.rejects(bridge.startEngine(), (error) => {
      assert.ok(error instanceof bridge.StudioError);
      assert.equal(error.code, reason.code);
      assert.match(error.message, message);
      const { code, ...facts } = reason;
      assert.deepEqual(error.data, facts);
      assert.equal(error.request, undefined);
      return true;
    });
    assert.equal(calls, before + 1);
  }
});

test("unknown or malformed startup rejections do not expose child text or invent causes", async (t) => {
  let failure, calls = 0;
  native(t, async () => { calls++; throw failure; });
  const sensitive = "Bearer secret-token /Users/private/customer.key";
  const malformed = [sensitive, new Error(sensitive), { message: sensitive }, null,
    "Engine did not become ready within startup budget",
    { code: "STUDIO_ENGINE_EXITED", exitCode: sensitive, diagnosticTruncated: false },
    { code: "STUDIO_ENGINE_EXITED", diagnosticTruncated: false },
    { code: "STUDIO_ENGINE_EXITED", exitCode: 70, signal: 9, diagnosticTruncated: false },
    { code: "STUDIO_ENGINE_EXITED", exitCode: -1, diagnosticTruncated: false },
    { code: "STUDIO_ENGINE_EXITED", exitCode: 256, diagnosticTruncated: false },
    { code: "STUDIO_ENGINE_EXITED", signal: 0, diagnosticTruncated: false },
    { code: "STUDIO_ENGINE_EXITED", exitCode: 70, diagnosticTruncated: false, stderr: sensitive },
    { code: "STUDIO_ENGINE_START_TIMEOUT", exitCode: 70, diagnosticTruncated: false },
    { code: "STUDIO_ENGINE_START_TIMEOUT", diagnosticTruncated: sensitive },
    Object.defineProperty({}, "code", { get() { throw new Error(sensitive); }, enumerable: true }),
    Object.create({ get code() { throw new Error(sensitive); } }),
  ];
  for (failure of malformed) {
    const before = calls;
    await assert.rejects(bridge.startEngine(), (error) => {
      assert.equal(error.code, "STUDIO_ENGINE_START_FAILED");
      assert.match(error.message, /启动结果未确认/);
      assert.ok(!`${error.message}${JSON.stringify(error)}`.includes(sensitive));
      assert.equal(error.data, undefined);
      assert.equal(error.request, undefined);
      return true;
    });
    assert.equal(calls, before + 1);
  }
});

test("successful native startup invokes exactly one command", async (t) => {
  const requests = [];
  native(t, async (...request) => { requests.push(request); });
  assert.equal(await bridge.startEngine(), undefined);
  assert.equal(requests.length, 1);
  assert.equal(requests[0][0], "engine_start");
});

test("native RPC response loss preserves the original uncertain mutation reference", async (t) => {
  const requests = [];
  native(t, async (...request) => { requests.push(request); throw "Engine response unavailable"; });
  await assert.rejects(bridge.call("verification.submit", "project", { password: "must-not-leak" }, "123:lost"), (error) => {
    assert.equal(error.code, "STUDIO_UNREACHABLE");
    assert.deepEqual(error.request, { method: "verification.submit", workspaceId: "project", requestId: "123:lost" });
    assert.equal(error.data, undefined);
    assert.ok(!JSON.stringify(error).includes("must-not-leak"));
    return true;
  });
  assert.equal(requests.length, 1);
  assert.equal(requests[0][0], "engine_call");
  assert.equal(requests[0][1].request.requestId, "123:lost");
});
