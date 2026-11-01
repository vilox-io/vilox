import test from "node:test";
import { fixtureResolve } from "./engine-resolve-fixture.mjs";
import assert from "node:assert/strict";
import http from "node:http";
import { mkdtemp, rm } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import Ajv2020 from "ajv/dist/2020.js";
import schema from "../dist/generated/schema.json" with { type: "json" };
import { installRuntime, makeContext, Locator, expect, op } from "../dist/index.js";

const ajv = new Ajv2020({ strict: false });
ajv.addSchema(schema);
const validOperation = ajv.compile({ $ref: schema.$id + "#/$defs/AttemptOperationRequest" });

let captureSequence = 0;
const capture = (checked = false) => ({ obsId: `obs-${++captureSequence}`, treeStructure: "hierarchical", captureSeq: String(captureSequence), deviceId:"device", appContext:"example.app", epoch:"epoch", providerInstance:"provider", studioInstanceId:"studio", origin: { holdId: "hold", connectionHash: "a".repeat(64) }, inputStateHash:"state", afterSettled:true, viewport: { physicalSize: [400, 800] }, tree: [
  { nodeId: "left", id: "left", bounds: [0, 100, 190, 500], visible: true, enabled: true, children: [
    { nodeId: "l-value", id: "input", text: "Old", checked, enabled: true, visible: true, bounds: [0, 100, 180, 160] },
  ] },
  { nodeId: "right", id: "right", bounds: [210, 100, 400, 500], visible: true, enabled: true, children: [
    { nodeId: "r-value", id: "input", text: "Other", enabled: true, visible: true, bounds: [210, 100, 390, 160] },
  ] },
] });
async function host(fn, handler) {
  const root = await mkdtemp(join(tmpdir(), "vilox-locator-"));
  const socket = join(root, "rpc.sock");
  const calls = [];
  const invalid = [];
  const server = http.createServer((request, response) => {
    let raw = "";
    request.on("data", chunk => raw += chunk);
    request.on("end", () => {
      const operation = JSON.parse(raw).params;
      calls.push(operation);
      if (!validOperation(operation)) invalid.push({ operation, errors: structuredClone(validOperation.errors) });
      handler(operation, request, response);
    });
  });
  await new Promise(resolve => server.listen(socket, resolve));
  installRuntime({ mode: "attempt", deviceId: "fixture-device", execution: { phase: "body", index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: [] }, root, tests: [], assets: {}, currentFile: "test.vilox.ts", signal: new AbortController().signal, projectConfig: { run: { timeouts: { actionability: "1s" } } },
    fenced: false, frozen: false, token: "test", socket, workspaceId: "workspace", attemptId: "attempt" });
  const context = await makeContext({ options: { requires: {} } });
  try {
    await fn(context.context, calls);
    assert.deepEqual(invalid, [], "The author API emitted an operation rejected by the generated contract");
  }
  finally { await context.cleanup(); await new Promise(resolve => server.close(resolve)); await rm(root, { recursive: true, force: true }); }
}
let latestCapture;
const settle = async (request, _req, response) => {
  if (request.operation === "native.read") {
    const state = capture(), property = request.params.property;
    let value = state.keyboardVisible;
    if (property !== "keyboardVisible") {
      const answer = await fixtureResolve(state)({ observationId: state.obsId, queries: [{ queryId: "read", selector: request.params.selector }] });
      const ids = answer.results[0].nodeIds;
      const flat = state.tree.flatMap(node => [node, ...node.children]);
      value = property === "count" ? ids.length : flat.find(node => node.nodeId === ids[0])?.[property];
    }
    response.end(JSON.stringify({ result: { readId: `read-${captureSequence}`, property, available: value !== undefined,
      evidenceRefs: [], ...(value !== undefined ? { value } : { code: "ATTRIBUTE_UNAVAILABLE" }) } }));
    return;
  }
  const result = request.operation === "native.action" ? { operationId:request.params.operationId,status:"succeeded",observationRefs:[],inputRefs:[],evidenceRefs:[] } : request.operation === "resolve" ? await fixtureResolve(latestCapture)(request.params) : request.operation === "observe" || request.operation === "wait" ? capture() : { settlement: "settled_ok", status: "pass" };
  if (result.obsId) { request.capturedObservation = result; latestCapture = result; }
  response.end(JSON.stringify({ result }));
};
const inputObservation = (calls, call) => calls.slice(0, calls.indexOf(call)).findLast(item => item.capturedObservation)?.capturedObservation.obsId;

test("fill replaces, clear sends empty replacement, direct ui.type appends, all Locator edits bind exact capture", async () => {
  await host(async (uiContext, calls) => {
    const input = uiContext.ui.locator({ id: "left" }).locator({ id: "input" });
    assert.notEqual(input.obligationId, uiContext.ui.locator({ id: "right" }).locator({ id: "input" }).obligationId);
    assert.equal(await input.count(), 1);
    assert.equal(await input.textContent(), "Old");
    await input.fill("Replacement");
    await input.clear();
    await uiContext.ui.type(input.selector, " append");
    const edits = calls.filter(call => call.operation === "native.action").map(call => call.params);
    assert.deepEqual(edits.map(edit => [edit.text,edit.replace,edit.selector]), [["Replacement",true,input.selector],["",true,input.selector],[" append",false,input.selector]]);
    assert.equal(new Set(edits.map(edit => edit.operationId)).size,3);
    assert.equal(calls.filter(call => call.operation === "observe").length,0,"property reads do not request actionability observations");
  }, settle);
});

test("scoped UI assertions keep the scope and checked boolean in the Engine check", async () => {
  await host(async (context, calls) => {
    const toggle = context.ui.locator({ id: "left" }).locator({ id: "input" });
    await expect(toggle, "checked-on").toBeChecked();
    await expect(toggle, "checked-off").not.toBeChecked();
    await expect(toggle, "value").toHaveText("Old");
    const checks = calls.filter(call => call.operation === "check.ui");
    assert.deepEqual(checks.map(check => check.params.expected), [true, false, "Old"]);
    assert.ok(checks.every(check => JSON.stringify(check.params.selector) === JSON.stringify({kind:"descendant",ancestor:{id:"left"},locator:{id:"input"}}) && check.params.scope === undefined));
  }, settle);
});

test("drag and pinch use one observation; background preserves a single admitted operation", async () => {
  await host(async (context, calls) => {
    const left = context.ui.locator({ id: "left" }).locator({ id: "input" });
    const right = context.ui.locator({ id: "right" }).locator({ id: "input" });
    await left.dragTo(right);
    await left.pinch(1.8);
    await context.app.background(1000);
    const drag=calls.find(call=>call.operation==="native.action"&&call.params.action==="drag").params;
    assert.deepEqual(drag.selector,left.selector);assert.deepEqual(drag.targetSelector,right.selector);
    const pinch=calls.find(call=>call.operation==="native.action"&&call.params.action==="pinch").params;
    assert.deepEqual(pinch.selector,left.selector);assert.equal(pinch.center,undefined);
    assert.equal(calls.filter(call => call.operation === "background").length, 1);
  }, settle);
});

test("a native transport outcome gap fences subsequent local input without replay", async () => {
  await host(async (_context, calls) => {
    await assert.rejects(op("drag", { from: [1, 1], to: [2, 2], inputId: "one" }), /socket hang up|ECONNRESET/);
    await assert.rejects(op("pinch", { center: [1, 1], scale: 2, inputId: "two" }), /INPUT_FENCED/);
    assert.equal(calls.length, 1);
  }, (_operation, request) => request.socket.destroy());
});

test("input values remain original while unavailable native values and keyboard state remain explicit", async () => {
  const observation = capture(false);
  const ctx = { ui: { read: async ({ property, selector }) => {
    assert.deepEqual(selector, { kind: "descendant", ancestor: { id: "left" }, locator: { id: "input" } });
    const node = observation.tree[0].children[0], value = node[property];
    const available = value !== undefined && !node.unavailableFields?.includes(property);
    return { readId: "read-native-value", property, available, evidenceRefs: [], ...(available ? { value } : { code: "ATTRIBUTE_UNAVAILABLE" }) };
  } } };
  const input = new Locator(ctx, { id: "left" }).locator({ id: "input" });
  assert.equal(await input.inputValue(), "Old");
  await assert.rejects(input.isFocused(), /ATTRIBUTE_UNAVAILABLE/);
  observation.tree[0].children[0].focused = true;
  assert.equal(await input.isFocused(), true);
  observation.tree[0].children[0].text = "Token=original; password=unaltered";
  assert.equal(await input.inputValue(), "Token=original; password=unaltered");
  observation.tree[0].children[0].unavailableFields = ["text"];
  await assert.rejects(input.inputValue(), /ATTRIBUTE_UNAVAILABLE/);
  await host(async context => {
    await assert.rejects(context.ui.keyboardVisible(), /KEYBOARD_STATE_UNAVAILABLE/);
  }, settle);
});

test("binary attachments require the exact unmodified screenshot and its Engine evidence", async () => {
  const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aM9sAAAAASUVORK5CYII=";
  await host(async (context, calls) => {
    const image = await context.ui.locator({ id: "left" }).locator({ id: "input" }).screenshot();
    await context.testInfo.attach("input", { contentType: "image/png", body: image });
    const attachment = calls.find(call => call.operation === "artifact.attach").params;
    assert.equal(attachment.evidenceId, "screenshot-evidence");
    assert.deepEqual(attachment.bounds, [0, 100, 180, 160]);
    assert.equal(attachment.base64, undefined, "raw binary was sent as evidence");
    await assert.rejects(async () => context.testInfo.attach("copy", { contentType: "image/png", body: Buffer.from(image) }), /ORIGINAL_SCREENSHOT_EVIDENCE/);
    image[0] ^= 255;
    await assert.rejects(async () => context.testInfo.attach("modified", { contentType: "image/png", body: image }), /ORIGINAL_SCREENSHOT_EVIDENCE/);
  }, (operation, req, response) => operation.operation === "artifact.screenshot"
    ? response.end(JSON.stringify({ result: { base64: png, evidenceId: "screenshot-evidence", bounds: [0, 100, 180, 160] } }))
    : settle(operation, req, response));
});
