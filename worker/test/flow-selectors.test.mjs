import test from "node:test";
import assert from "node:assert/strict";
import { createHash, randomUUID } from "node:crypto";
import { mkdtemp, mkdir, readFile, writeFile, symlink, rm } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { spawn } from "node:child_process";
import http from "node:http";
import { parseFlow, flowToTS, installRuntime, makeContext, executeFlow } from "../dist/index.js";
import { collect } from "../dist/runner.js";

const sdk = fileURLToPath(new URL("../", import.meta.url));
const hash = value => createHash("sha256").update(value).digest("hex");
const selector = { kind: "nth", index: 0, locator: { kind: "filter", locator: { kind: "descendant", ancestor: { id: "pane" }, locator: { role: "button", label: { mode: "regex", pattern: "^Submit", flags: "im" } } }, hasNot: { text: "blocked" } } };
const flow = (target = selector) => JSON.stringify({ case: "canonical Flow", requires: { shown: "ui" }, steps: [{ tap: target }, { wait: target }, { type: { selector: target, value: "whole input", replace: false } }, { check: { id: "shown", ui: { selector: target } } }] });
async function project(run) {
  const root = await mkdtemp("/tmp/vilox-flow-selectors-");
  await mkdir(join(root, "node_modules/@vilox"), { recursive: true });
  await symlink(sdk, join(root, "node_modules/@vilox/wright"));
  try { return await run(root); } finally { await rm(root, { recursive: true, force: true }); }
}
async function freeze(root, parameters) {
  const input = join(root, randomUUID() + ".json"), output = join(root, randomUUID() + ".snapshot.json");
  await writeFile(input, JSON.stringify({ root, config: {}, ...parameters }));
  await collect(input, output);
  return { path: output, value: JSON.parse(await readFile(output, "utf8")) };
}

test("Flow accepts the canonical AST in tap, wait, type and UI checks without a second native matcher", () => {
  const parsed = parseFlow(flow());
  assert.deepEqual(parsed.steps, [{ tap: selector }, { wait: selector }, { type: { selector, value: "whole input", replace: false } }, { check: { id: "shown", ui: { selector } } }]);
  for (const invalid of [{ kind: "unknown" }, { id: "field", extra: true }, { kind: "nth", locator: { id: "field" }, index: "0" }, { text: { mode: "regex", pattern: ".*", flags: "g" } }])
    for (const step of [{ tap: invalid }, { wait: invalid }, { type: { selector: invalid, value: "x" } }, { check: { id: "shown", ui: { selector: invalid } } }])
      assert.throws(() => parseFlow(JSON.stringify({ case: "invalid", requires: { shown: "ui" }, steps: [step] })), /FLOW_SELECTOR_SHAPE_INVALID/);
  // This is schema-shaped but not RE2. Only Engine compiles author regexes.
  assert.doesNotThrow(() => parseFlow(flow({ text: { mode: "regex", pattern: "(?<=private)text" } })));
});

test("direct Flow, frozen Flow assets and exported TS declare exact static sources and all selectors", async () => {
  await project(async root => {
    const source = flow();
    const direct = await freeze(root, { entryPoints: [], flowSource: source });
    assert.deepEqual(direct.value.flowSelectors, [{ kind: "asset", path: "case.flow.yaml", sourceHash: hash(source), selectors: [selector, selector, selector, selector] }]);
    await writeFile(join(root, "saved.flow.yaml"), source);
    await writeFile(join(root, "asset.vilox.ts"), "import {test,flow} from '@vilox/wright';test('asset',{requires:{shown:'ui'}},async()=>{await flow('saved.flow.yaml')});");
    const asset = await freeze(root, { entryPoints: ["asset.vilox.ts"] });
    assert.deepEqual(asset.value.flowSelectors, [{ ...direct.value.flowSelectors[0], path: "saved.flow.yaml" }]);
    assert.equal(Buffer.from(asset.value.assets["saved.flow.yaml"].base64, "base64").toString(), source);
    await writeFile(join(root, "same-bytes.txt"), source);
    await writeFile(join(root, "second.flow.yaml"), source);
    await writeFile(join(root, "two-assets.vilox.ts"), "import {test,asset,flow} from '@vilox/wright';asset('same-bytes.txt');test('two assets',{requires:{shown:'ui'}},async()=>{await flow('saved.flow.yaml');await flow('second.flow.yaml')});");
    const distinctPaths = await freeze(root, { entryPoints: ["two-assets.vilox.ts"] });
    assert.deepEqual(distinctPaths.value.flowSelectors.map(value => value.path), ["saved.flow.yaml", "second.flow.yaml"], "equal content was guessed to come from an unrelated asset");
    await writeFile(join(root, "spelled-path.vilox.ts"), "import {test,flow} from '@vilox/wright';test('spelled path',{requires:{shown:'ui'}},async()=>{await flow('./saved.flow.yaml')});");
    const spelled = await freeze(root, { entryPoints: ["spelled-path.vilox.ts"] });
    assert.equal(spelled.value.flowSelectors[0].path, "./saved.flow.yaml");
    await writeFile(join(root, "export.vilox.ts"), flowToTS(source));
    const exported = await freeze(root, { entryPoints: ["export.vilox.ts"] });
    assert.deepEqual(exported.value.flowSelectors, [{ kind: "inline", source, sourceHash: hash(source), selectors: [selector, selector, selector, selector] }]);
    assert.deepEqual(exported.value.assets, {});
    assert.ok(Object.hasOwn(exported.value.sourceGraph, "export.vilox.ts"));
    await writeFile(join(root, "none.vilox.ts"), "import {test} from '@vilox/wright';test('plain',{requires:{}},async()=>{});");
    const none = await freeze(root, { entryPoints: ["none.vilox.ts"] });
    assert.deepEqual(none.value.flowSelectors, [], "a previous collection leaked into this snapshot");
  });
});

test("a Flow parsed at module evaluation is frozen by content rather than a guessed module path", async () => {
  await project(async root => {
    const source = flow();
    await writeFile(join(root, "parsed.vilox.ts"), `import {test,parseFlow} from '@vilox/wright';const source=${JSON.stringify(source)};const doc=parseFlow(source);doc.steps.length=0;test('parsed',{requires:{}},async()=>{});`);
    const collected = await freeze(root, { entryPoints: ["parsed.vilox.ts"] });
    assert.deepEqual(collected.value.flowSelectors, [{ kind: "inline", source, sourceHash: hash(source), selectors: [selector, selector, selector, selector] }], "later document edits changed compiler declarations");
  });
});

test("Flow execution sends the same compound AST to every Engine selector consumer", async () => {
  await project(async root => {
    const socket = join(root, "compound.sock"), calls = [];
    let sequence = 0;
    const server = http.createServer((request, response) => {
      let raw = ""; request.on("data", bytes => raw += bytes); request.on("end", () => {
        const call = JSON.parse(raw).params; calls.push(call);
        const result = call.operation === "observe" ? { obsId: `obs-${++sequence}`, treeStructure: "hierarchical", treeComplete: true, captureSeq: String(sequence), deviceId: "device", appContext: "app", epoch: "1", providerInstance: "provider", studioInstanceId: "studio", origin: { holdId: "hold", connectionHash: "a".repeat(64) }, privacyFingerprint: "b".repeat(64), inputStateHash: "state", afterSettled: true, keyboardVisible: false, viewport: { physicalSize: [400, 800] }, tree: [{ nodeId: "current", id: "Engine chooses this node", text: "", enabled: true, visible: true, sensitive: false, bounds: [0, 0, 300, 50] }] }
          : call.operation === "resolve" ? { observationId: call.params.observationId, results: call.params.queries.map(query => ({ queryId: query.queryId, nodeIds: ["current"], complete: true, unavailableReasons: [] })) }
          : { settlement: "settled_ok", status: "pass" };
        response.end(JSON.stringify({ result }));
      });
    });
    await new Promise(resolve => server.listen(socket, resolve));
    installRuntime({ mode: "attempt", execution: { phase: "body", index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: [] }, root, tests: [], assets: {}, currentFile: "compound.flow.yaml", projectConfig: { run: { timeouts: { actionability: "1s" } } }, signal: new AbortController().signal, fenced: false, frozen: true, token: "isolated", socket, workspaceId: "workspace", attemptId: "attempt" });
    const { context, cleanup } = await makeContext({ options: { requires: { shown: "ui" } } }, {});
    try {
      await executeFlow(parseFlow(flow()), context, {});
      const resolutions = calls.filter(call => call.operation === "resolve");
      assert.equal(resolutions.length, 4);
      assert.ok(resolutions.every(call => JSON.stringify(call.params.queries[0].selector) === JSON.stringify(selector)));
      for (const operation of ["wait", "check.ui"]) assert.deepEqual(calls.find(call => call.operation === operation).params.selector, selector);
      for (const operation of ["tap", "type"]) assert.deepEqual(calls.find(call => call.operation === operation).params.selector, { nodeId: "current" });
      assert.equal(calls.find(call => call.operation === "type").params.replace, false);
    } finally { await cleanup(); await new Promise(resolve => server.close(resolve)); }
  });
});

test("runtime-only inline Flow is not promised static validation and Engine rejection stops before native input", async () => {
  await project(async root => {
    const source = flow({ text: { mode: "regex", pattern: "(?<=a)b" } });
    await writeFile(join(root, "dynamic.vilox.ts"), `import {test,inlineFlow} from '@vilox/wright';test('dynamic',{requires:{shown:'ui'}},async()=>{await inlineFlow(${JSON.stringify(source)})});`);
    const frozen = await freeze(root, { entryPoints: ["dynamic.vilox.ts"] });
    assert.deepEqual(frozen.value.flowSelectors, []);
    const calls = [], socket = join(root, "engine.sock");
    const server = http.createServer((request, response) => {
      let raw = ""; request.on("data", bytes => raw += bytes); request.on("end", () => {
        const call = JSON.parse(raw).params; calls.push(call);
        response.setHeader("content-type", "application/json");
        if (call.operation === "resolve") return response.end(JSON.stringify({ error: { code: "SELECTOR_REGEX_INVALID", message: "SELECTOR_REGEX_INVALID" } }));
        response.end(JSON.stringify({ result: { obsId: "obs", treeStructure: "hierarchical", treeComplete: true, captureSeq: "1", deviceId: "device", appContext: "app", epoch: "1", providerInstance: "provider", studioInstanceId: "studio", origin: { holdId: "hold", connectionHash: "a".repeat(64) }, privacyFingerprint: "b".repeat(64), inputStateHash: "state", afterSettled: true, keyboardVisible: false, viewport: { physicalSize: [400, 800] }, tree: [] } }));
      });
    });
    await new Promise(resolve => server.listen(socket, resolve));
    try {
      const child = spawn(process.execPath, [join(sdk, "dist/runner.js"), "attempt", frozen.path, frozen.value.manifest[0].testId], { env: { ...process.env, VILOX_SOCKET: socket, VILOX_ATTEMPT_TOKEN: "isolated", VILOX_WORKSPACE: "workspace", VILOX_ATTEMPT_ID: "attempt" }, stdio: ["ignore", "pipe", "pipe"] });
      let stdout = "", stderr = ""; child.stdout.on("data", data => stdout += data); child.stderr.on("data", data => stderr += data);
      const exit = await new Promise((resolve, reject) => { child.on("error", reject); child.on("close", resolve); });
      assert.equal(exit, 1, stdout + stderr);
      const outcome = JSON.parse(stdout.trim());
      assert.equal(outcome.status, "error"); assert.equal(outcome.error, "SELECTOR_REGEX_INVALID");
      assert.deepEqual(calls.map(call => call.operation), ["observe", "resolve"]);
      assert.deepEqual(calls[1].params.queries[0].selector, { text: { mode: "regex", pattern: "(?<=a)b" } });
    } finally { await new Promise(resolve => server.close(resolve)); }
  });
});
