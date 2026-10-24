import { before, after, test } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
let directory, createEngineSettings;
before(async () => {
  directory = await mkdtemp(join(tmpdir(), "vilox-engine-settings-"));
  const file = join(directory, "settings.mjs");
  await build({ entryPoints: [resolve("src/features/EngineSettings.tsx")], outfile: file, bundle: true, platform: "node", format: "esm" });
  ({ createEngineSettings } = await import(pathToFileURL(file).href));
});
after(async () => { if (directory) await rm(directory, { recursive: true }); });
const ready = { runtimeId: "runtime-a", phase: "ready", resources: [], inFlight: 0 };
test("stop fixes the selected runtime and follows the same shutdown", async () => {
  const requests = [];
  const controller = createEngineSettings(async (method, workspace, params) => {
    requests.push({ method, workspace, params });
    return method === "engine.status" ? ready : { ...ready, phase: "closing", shutdownId: "shutdown-a" };
  });
  await assert.rejects(controller.stop(false), /先查询/);
  await controller.read(); await controller.stop(true); await controller.read();
  assert.deepEqual(requests, [
    { method: "engine.status", workspace: "", params: {} },
    { method: "engine.stop", workspace: "", params: { expectedRuntimeId: "runtime-a", drain: true } },
    { method: "engine.shutdownStatus", workspace: "", params: { shutdownId: "shutdown-a" } },
  ]);
});
test("lost stop response is read back without repeating a mutation", async () => {
  const requests = [];
  const controller = createEngineSettings(async method => {
    requests.push(method);
    if (method === "engine.stop") throw new Error("response lost");
    return requests.length === 1 ? ready : { ...ready, phase: "closing", shutdownId: "shutdown-a" };
  });
  await controller.read(); await assert.rejects(controller.stop(false), /response lost/); await controller.read();
  assert.deepEqual(requests, ["engine.status", "engine.stop", "engine.status"]);
});
test("read cannot silently switch to a replacement runtime", async () => {
  let count = 0;
  const controller = createEngineSettings(async () => ({ ...ready, runtimeId: ++count === 1 ? "runtime-a" : "runtime-b" }));
  await controller.read(); await assert.rejects(controller.read(), /实例或状态无效/);
});

test("offline native status uses the read-only runtime client and follows the original shutdown", async () => {
  const calls = [];
  let offline = false;
  const controller = createEngineSettings(async (method, workspace, params) => {
    calls.push({ method, workspace, params }); return { ...ready, phase: "closing", shutdownId: "shutdown-a" };
  }, async () => offline ? { ...ready, phase: "stopped", shutdownId: "shutdown-a" } : ready);
  await controller.read(); await controller.stop(false); offline = true;
  assert.equal((await controller.read()).phase, "stopped");
  assert.deepEqual(calls, [{ method: "engine.stop", workspace: "", params: { expectedRuntimeId: "runtime-a", drain: false } }]);
});
test("offline read failure or another shutdown is not proof of exit", async () => {
  let step = 0;
  const controller = createEngineSettings(async () => ({ ...ready, phase: "closing", shutdownId: "shutdown-a" }), async () => {
    if (++step === 1) return ready;
    if (step === 2) throw new Error("exit unknown");
    return { ...ready, phase: "stopped", shutdownId: "shutdown-b" };
  });
  await controller.read(); await controller.stop(false);
  await assert.rejects(controller.read(), /exit unknown/);
  await assert.rejects(controller.read(), /原引擎关闭任务/);
});
