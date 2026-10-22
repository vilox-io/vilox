import test from "node:test";
import { fixtureResolve } from "./engine-resolve-fixture.mjs";
import assert from "node:assert/strict";
import { mkdtemp, mkdir, writeFile, readFile, symlink, rm } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { randomUUID } from "node:crypto";
import { spawn } from "node:child_process";
import http from "node:http";
import { flowToTS } from "../dist/index.js";
import { collect } from "../dist/runner.js";

const sdk = fileURLToPath(new URL("../", import.meta.url));
const source = `case: exported UI
requires: {greeting: ui}
inputs: {username: string, expected: string}
network: {scope: original-scope}
steps:
  - launch
  - type: {id: username, valueFrom: username}
  - type: {id: password, secret: password}
  - check: {id: greeting, ui: {id: greeting, text: {equalsFrom: expected}}}
`;
const values = { username: 'a quoted "name"\nsecond line', expected: "你好，林同学" };

async function author() {
  const root = await mkdtemp("/tmp/vilox-flow-export-");
  await mkdir(join(root, "node_modules/@vilox"), { recursive: true });
  await symlink(sdk, join(root, "node_modules/@vilox/wright"));
  return root;
}
async function freeze(root, parameters) {
  const input = join(root, "input-" + randomUUID() + ".json");
  const output = join(root, "snapshot-" + randomUUID() + ".json");
  await writeFile(input, JSON.stringify({ root, config: { secrets: { password: { ref: "keychain:vilox/flow-test" } } }, ...parameters }));
  await collect(input, output);
  return { path: output, value: JSON.parse(await readFile(output, "utf8")) };
}
async function execute(root, snapshot) {
  const socket = join(root, "op.sock");
  const calls = [];
  let captureSeq = 0, latestCapture;
  const server = http.createServer((request, response) => {
    let body = "";
    request.on("data", (b) => body += b);
    request.on("end", async () => {
      const call = JSON.parse(body);
      calls.push(call.params);
      response.setHeader("content-type", "application/json");
      const result = call.params.operation === "resolve" ? await fixtureResolve(latestCapture)(call.params.params) : ["wait", "observe"].includes(call.params.operation) ? {
        obsId: `flow-observation-${++captureSeq}`, treeStructure: "hierarchical", captureSeq: String(captureSeq), deviceId:"device", appContext:"example.app", epoch:"epoch", providerInstance:"provider", studioInstanceId:"studio", origin: { holdId: "hold", connectionHash: "a".repeat(64) }, privacyFingerprint: "b".repeat(64), inputStateHash:"state", afterSettled:true, viewport: { physicalSize: [400, 800] },
        tree: ["username", "password"].map(id => ({ nodeId: `node-${id}`, id, text: "", sensitive: id === "password", visible: true, enabled: true, bounds: [0, 100, 300, 150] })),
      } : { settlement: "settled_ok", status: "pass" };
      if (result.obsId) latestCapture = result;
      response.end(JSON.stringify({ result }));
    });
  });
  await new Promise((resolve) => server.listen(socket, resolve));
  try {
    const child = spawn(process.execPath, [join(sdk, "dist/runner.js"), "attempt", snapshot.path, snapshot.value.manifest[0].testId], {
      env: { ...process.env, VILOX_SOCKET: socket, VILOX_ATTEMPT_TOKEN: "isolated-flow-test", VILOX_ATTEMPT_ID: "attempt", VILOX_WORKSPACE: "workspace" },
      stdio: ["ignore", "pipe", "pipe"],
    });
    let output = "", errors = "";
    child.stdout.on("data", (b) => output += b);
    child.stderr.on("data", (b) => errors += b);
    const status = await new Promise((resolve, reject) => { child.on("error", reject); child.on("close", resolve); });
    assert.equal(status, 0, output + errors);
    assert.equal(JSON.parse(output.trim()).status, "completed");
    return calls.map(({ operation, params }) => {
      const { inputId, ...value } = params;
      return { operation, params: value };
    });
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
}

test("UI Flow export is self-contained in a clean project and executes the same frozen ops and values", async () => {
  const root = await author();
  try {
    const original = await freeze(root, { flowSource: source, flowInputs: values, entryPoints: [] });
    const exported = flowToTS(source, values);
    assert.match(exported, /inlineFlow/);
    assert.doesNotMatch(exported, /case\.flow\.yaml/);
    await writeFile(join(root, "exported.vilox.ts"), exported);
    const generated = await freeze(root, { entryPoints: ["exported.vilox.ts"] });
    assert.deepEqual(generated.value.assets, {});
    assert.ok(Object.hasOwn(generated.value.sourceGraph, "exported.vilox.ts"));
    assert.deepEqual(generated.value.manifest[0].options, original.value.manifest[0].options);
    // A later working-tree edit cannot change the exported Flow or its values.
    await writeFile(join(root, "exported.vilox.ts"), "throw new Error('changed author cwd must not execute');");
    const expected = await execute(root, original);
    assert.deepEqual(await execute(root, generated), expected);
    assert.deepEqual(expected.map((call) => call.operation), ["launch", "observe", "resolve", "observe", "resolve", "type", "observe", "resolve", "observe", "resolve", "type", "check.ui"]);
    assert.equal(expected[5].params.text, values.username);
    assert.equal(expected[5].params.replace, true);
    assert.equal(expected[5].params.observationId, "flow-observation-2");
    assert.deepEqual(expected[10].params.text, { $secret: "keychain:vilox/flow-test" });
    assert.equal(expected[11].params.expected, values.expected);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("export validates declared values and rejects unsupported Flow rather than inventing conditions or loops", () => {
  assert.throws(() => flowToTS(source), /Missing or invalid Flow input/);
  assert.throws(() => flowToTS(source, { ...values, username: 1 }), /string values/);
  for (const kind of ["if", "repeat", "backend"]) {
    assert.throws(() => flowToTS(`case: invalid\nrequires: {}\nsteps:\n  - ${kind}: {value: true}\n`), /Unknown Flow operation/);
  }
});

test("editing embedded Flow to an invalid operation fails collection before any attempt", async () => {
  const root = await author();
  try {
    const exported = flowToTS(source, values).replace("  - launch", "  - unknown");
    await writeFile(join(root, "exported.vilox.ts"), exported);
    await assert.rejects(freeze(root, { entryPoints: ["exported.vilox.ts"] }), /Unknown Flow operation/);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("worker export accepts only the new explicit source and inputs request", async () => {
  const root = await author();
  async function run(payload) {
    const path = join(root, "export-input.json");
    await writeFile(path, payload);
    const child = spawn(process.execPath, [join(sdk, "dist/runner.js"), "export-flow", path], { stdio: ["ignore", "pipe", "pipe"] });
    let output = "";
    child.stdout.on("data", (bytes) => output += bytes);
    const status = await new Promise((resolve, reject) => { child.on("error", reject); child.on("close", resolve); });
    return { status, result: JSON.parse(output.trim()) };
  }
  try {
    for (const payload of [source, JSON.stringify({ source }), JSON.stringify({ source, inputs: values, path: "old.yaml" }), JSON.stringify({ flowSource: source, flowInputs: values })]) {
      const rejected = await run(payload);
      assert.equal(rejected.status, 65);
      assert.equal(rejected.result.error, "WORKER_FAILED");
    }
    const accepted = await run(JSON.stringify({ source, inputs: values }));
    assert.equal(accepted.status, 0);
    assert.match(accepted.result.source, /inlineFlow/);
    assert.doesNotMatch(accepted.result.source, /case\.flow\.yaml/);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});
