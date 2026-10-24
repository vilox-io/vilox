import test from "node:test";
import { fixtureResolve } from "./engine-resolve-fixture.mjs";
import assert from "node:assert/strict";
import { mkdtemp, rm, readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import http from "node:http";
import { installRuntime, makeContext, executeFlow, parseFlow, flowToTS } from "../dist/index.js";
import { nativeOutcome } from "./native-host.mjs";
import { collect } from "../dist/runner.js";
import { recordStep } from "../../desktop/src/recording.ts";

function field(text = "", extra = {}) {
  return { nodeId: "current-field", id: "username", text, enabled: true, visible: true, bounds: [0, 0, 300, 50], ...extra };
}

async function withContext(run, { ambiguous = false, outcome = "settled_ok" } = {}) {
  const root = await mkdtemp("/tmp/vilox-flow-type-");
  const socket = join(root, "op.sock"), calls = [], controller = new AbortController();
  let value = "", captureSeq = 0, latest;
  const server = http.createServer((request, response) => {
    let body = "";
    request.on("data", (bytes) => body += bytes);
    request.on("end", async () => {
      const call = JSON.parse(body).params;
      calls.push(call);
      let result = { settlement: outcome };
      if (call.operation === "observe") {
        captureSeq++;
        const node = field(value, { nodeId: `capture-${captureSeq}` });
        result = { obsId: `observation-${captureSeq}`, treeStructure: "hierarchical", captureSeq: String(captureSeq), deviceId: "device", appContext: "example.app", epoch: "epoch", providerInstance: "provider", studioInstanceId: "studio", origin: { holdId: "hold", connectionHash: "a".repeat(64) }, inputStateHash: "state", afterSettled: true, viewport: { physicalSize: [400, 800] }, tree: ambiguous ? [node, { ...node, nodeId: "other-field" }] : [node] };
      } else if (call.operation === "resolve") {
        result = await fixtureResolve(latest)(call.params);
      } else if (call.operation === "native.action") {
        result = nativeOutcome(call, ambiguous ? {status:"failed",code:"LOCATOR_AMBIGUOUS"} : outcome !== "settled_ok" ? {status:"interrupted",code:"NATIVE_EXECUTION_INTERRUPTED"} : {});
        if (!ambiguous && outcome === "settled_ok") value = call.params.replace ? call.params.text : value + call.params.text;
      }
      if (result.obsId) latest = result;
      response.setHeader("content-type", "application/json");
      response.end(JSON.stringify({ result }));
    });
  });
  await new Promise((resolve) => server.listen(socket, resolve));
  const runtime = { mode: "attempt", execution: { phase: "body", index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: [] }, root, tests: [], assets: {}, currentFile: "recorded.flow.yaml", projectConfig: { run: { timeouts: { actionability: "1s" } } }, signal: controller.signal, fenced: false, frozen: true, token: "isolated-flow-type", socket, attemptId: "attempt", workspaceId: "workspace" };
  installRuntime(runtime);
  const { context, cleanup } = await makeContext({ options: { requires: {} } });
  try { await run({ context, calls, runtime, value: () => value }); }
  finally { await cleanup(); await new Promise((resolve) => server.close(resolve)); await rm(root, { recursive: true, force: true }); }
}

test("recorded a then b delegates append to Engine; fill still replaces", async () => {
  const steps = ["a", "b"].map((text) => recordStep("type", { selector: { nodeId: "current-field" }, text }, [field()]));
  const source = JSON.stringify({ case: "recorded input", requires: {}, steps });
  await withContext(async ({ context, calls, value }) => {
    await executeFlow(parseFlow(source), context, {});
    assert.equal(value(), "ab");
    const inputs = calls.filter((call) => call.operation === "native.action");
    assert.deepEqual(inputs.map((call) => call.params.replace), [false, false]);
    assert.deepEqual(inputs.map((call) => call.params.selector), [{ id: "username" }, { id: "username" }]);
    assert.equal(new Set(inputs.map((call) => call.params.operationId)).size, 2);
    assert.ok(calls.every(call => !["observe", "resolve", "type"].includes(call.operation)));
    await context.ui.locator({ id: "username" }).fill("replacement");
    assert.equal(value(), "replacement");
    assert.equal(calls.at(-1).params.replace, true);
    await executeFlow(parseFlow(JSON.stringify({ case: "default fill", requires: {}, steps: [{ type: { id: "username", value: "default" } }] })), context, {});
    assert.equal(value(), "default");
  });
});

test("Flow collection freezes explicit input mode and export embeds the same steps", async () => {
  const root = await mkdtemp("/tmp/vilox-flow-freeze-");
  try {
    const source = JSON.stringify({ case: "frozen input modes", requires: {}, steps: [{ type: { id: "username", value: "a", replace: false } }, { type: { id: "username", value: "b", replace: true } }] });
    const input = join(root, "input.json"), snapshot = join(root, "snapshot.json");
    await writeFile(input, JSON.stringify({ root, entryPoints: [], flowSource: source, config: {} }));
    await collect(input, snapshot);
    const frozen = JSON.parse(await readFile(snapshot, "utf8"));
    const frozenSource = Buffer.from(frozen.assets["case.flow.yaml"].base64, "base64").toString();
    assert.deepEqual(parseFlow(frozenSource).steps.map((step) => step.type.replace), [false, true]);
    await writeFile(input, JSON.stringify({ root, entryPoints: [], flowSource: "case: changed\nrequires: {}\nsteps: []", config: {} }));
    await withContext(async ({ context, calls, value }) => {
      await executeFlow(parseFlow(frozenSource), context, {});
      assert.equal(value(), "b");
      assert.deepEqual(calls.filter((call) => call.operation === "native.action").map((call) => call.params.replace), [false, true]);
    });
    const exported = flowToTS(source);
    assert.ok(exported.includes(JSON.stringify(source)));
    assert.throws(() => parseFlow(source.replace('"replace":false', '"replace":"false"')), /replace must be a boolean/);
  } finally { await rm(root, { recursive: true, force: true }); }
});

test("append rejects a nonunique locator before any native input", async () => {
  await withContext(async ({ context, calls, value }) => {
    await assert.rejects(executeFlow(parseFlow(JSON.stringify({ case: "ambiguous", requires: {}, steps: [{ type: { id: "username", value: "a", replace: false } }] })), context, {}), /LOCATOR_AMBIGUOUS/);
    assert.equal(calls.filter((call) => call.operation === "native.action").length, 1);
    assert.equal(value(), "");
  }, { ambiguous: true });
});

test("an uncertain appended input stops the Flow without dispatching or retrying the next step", async () => {
  await withContext(async ({ context, calls, runtime }) => {
    const source = JSON.stringify({ case: "unknown", requires: {}, steps: ["a", "b"].map((value) => ({ type: { id: "username", value, replace: false } })) });
    await assert.rejects(executeFlow(parseFlow(source), context, {}), /NATIVE_EXECUTION_INTERRUPTED/);
    assert.equal(calls.filter((call) => call.operation === "native.action").length, 1);
    assert.equal(runtime.fenced, true);
  }, { outcome: "interrupted" });
});
