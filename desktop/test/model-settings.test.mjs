import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
import { build } from "esbuild";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

const require = createRequire(import.meta.url);
let temporary, createModelSettings, modelConnectionUpdate, modelBindingUpdate, ModelConnectionFields, supportsCapability;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-model-settings-"));
  const output = join(temporary, "model-settings.mjs");
  await build({ stdin: { contents: 'export * from "./src/features/ModelSettings.tsx";', resolveDir: resolve(".") },
    outfile: output, bundle: true, format: "esm", platform: "node", plugins: [{ name: "shared-react", setup(builder) {
      builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true }));
    } }] });
  ({ createModelSettings, modelConnectionUpdate, modelBindingUpdate, ModelConnectionFields, supportsCapability } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });

function configured(workspace = "one", patch = {}) {
  return { workspaceId: workspace, revision: 1, connections: [{ workspaceId: workspace, connectionId: "primary",
    provider: "anthropic", protocol: "anthropic-messages", endpoint: "https://example.invalid/v1/messages", model: "saved-model",
    apiKey: "external-model-key", ...patch }], bindings: { generate: "primary", vision: "primary" } };
}
function harness(invoke) {
  let context = { workspace: "one", online: true };
  const views = [], requests = [];
  const controller = createModelSettings(() => context, (view) => views.push(view), async (...args) => { requests.push(args); return invoke(...args); });
  return { controller, views, requests, view: () => views.at(-1), select: (patch) => { context = { ...context, ...patch }; } };
}
function deferred() { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no; }); return { promise, resolve, reject }; }
function form(config = configured().connections[0]) {
  const value = new FormData();
  for (const [name, item] of Object.entries({ connectionId: config.connectionId, protocol: config.protocol, endpoint: config.endpoint,
    model: config.model, apiKey: config.apiKey })) value.set(name, String(item));
  if (config.reasoningEffort !== undefined) value.set("reasoningEffort", config.reasoningEffort);
  if (config.provider === "local") value.set("localOnly", "on");
  return value;
}
function update(settings = configured()) { return modelConnectionUpdate(form(settings.connections[0]), settings, "primary"); }

test("one read supplies connection definitions and capability bindings with an exact revision", async () => {
  const settings = configured(), ui = harness(async () => settings);
  await ui.controller.load();
  assert.deepEqual(ui.requests, [["model.get", "one", {}]]); assert.deepEqual(ui.view().result, settings);
  const params = update(settings);
  assert.equal(params.expectedRevision, 1); assert.deepEqual(params.bindings, settings.bindings);
  assert.deepEqual(params.connections[0], { ...settings.connections[0], experimentalImages: false });
});
test("connection form exposes protocol settings without application budgets or pricing", () => {
  const html = renderToStaticMarkup(createElement(ModelConnectionFields, { connection: configured().connections[0] }));
  assert.doesNotMatch(html, /maxCalls|maxSteps|maxTokens|maxWallMs|maxOutputTokens|maxCostMicros|inputMicrosPerMillion|outputMicrosPerMillion|预算|计价/);
  assert.match(html, /value="anthropic-messages" selected=""/);
  assert.match(html, /type="password"[^>]*name="apiKey"/); assert.doesNotMatch(html, /name="role"/);
  assert.equal("budget" in update().connections[0], false);
});
test("empty settings are explicit and a read failure cannot create editable defaults", async () => {
  const empty = { workspaceId: "one", revision: 0, connections: [], bindings: {} };
  const ui = harness(async () => empty);
  await assert.rejects(ui.controller.save(update()), /先成功读取/);
  await ui.controller.load(); assert.deepEqual(ui.view().result, empty);
  const html = renderToStaticMarkup(createElement(ModelConnectionFields, {}));
  assert.doesNotMatch(html, /type="number"|预算|计价/);
  const failed = harness(async () => { throw new Error("storage unavailable"); });
  await failed.controller.load(); assert.match(failed.view().error, /storage unavailable/);
  await assert.rejects(failed.controller.save(update()), /先成功读取/); assert.equal(failed.requests.length, 1);
});
test("reasoning effort is editable per connection and default omits the request setting", async () => {
  for (const protocol of ["openai-responses", "chat-completions", "anthropic-messages"]) {
    const settings = configured("one", { protocol, reasoningEffort: "high" });
    const ui = harness(async () => settings); await ui.controller.load();
    assert.equal(ui.view().result.connections[0].reasoningEffort, "high");
    assert.equal(update(settings).connections[0].reasoningEffort, "high");
    const input = form(settings.connections[0]); input.set("reasoningEffort", "");
    assert.equal("reasoningEffort" in modelConnectionUpdate(input, settings, "primary").connections[0], false);
    const html = renderToStaticMarkup(createElement(ModelConnectionFields, { connection: settings.connections[0] }));
    assert.match(html, /name="reasoningEffort"/); assert.match(html, /value="high" selected=""/);
    assert.match(html, /服务端默认（不发送参数）/);
    if (protocol === "anthropic-messages") assert.doesNotMatch(html, /value="none"|value="minimal"/);
    else assert.match(html, /value="none"/);
  }
});
test("reasoning options cannot leak into decision or OCR protocols", () => {
  for (const protocol of ["openai-decisions", "typesafe-systemone", "rapidocr-api"]) {
    const settings = configured("one", { protocol });
    const html = renderToStaticMarkup(createElement(ModelConnectionFields, { connection: settings.connections[0] }));
    assert.doesNotMatch(html, /name="reasoningEffort"/);
    const input = form(settings.connections[0]); input.set("reasoningEffort", "high");
    assert.throws(() => modelConnectionUpdate(input, settings, "primary"), /不支持/);
  }
  for (const effort of ["none", "minimal", "invented"]) {
    const input = form(); input.set("reasoningEffort", effort);
    assert.throws(() => modelConnectionUpdate(input, configured(), "primary"), /不支持/);
  }
});
test("shared connection can serve generation and vision, and unsupported decision binding is rejected", () => {
  const value = new FormData(); value.set("generate", "primary"); value.set("vision", "primary");
  assert.deepEqual(modelBindingUpdate(value, configured()).bindings, { generate: "primary", vision: "primary" });
  value.set("decide", "primary"); assert.throws(() => modelBindingUpdate(value, configured()), /不支持/);
});

test("Responses connection can be read, edited and explicitly assigned to all four purposes", async () => {
  const settings = configured("one", { protocol: "openai-responses", provider: "openai", endpoint: "https://example.invalid/v1/responses" });
  const ui = harness(async () => settings);
  await ui.controller.load();
  assert.deepEqual(ui.view().result, settings);
  assert.equal(update(settings).connections[0].protocol, "openai-responses");
  const bindings = new FormData();
  for (const name of ["generate", "decide", "vision", "readText"]) bindings.set(name, "primary");
  const allPurposes = modelBindingUpdate(bindings, settings).bindings;
  assert.deepEqual(allPurposes, { generate: "primary", decide: "primary", vision: "primary", readText: "primary" });
  const bound = { ...settings, bindings: allPurposes };
  const reloaded = harness(async () => bound); await reloaded.controller.load();
  assert.deepEqual(reloaded.view().result, bound);
  const html = renderToStaticMarkup(createElement(ModelConnectionFields, { connection: settings.connections[0] }));
  assert.match(html, /value="openai-responses" selected=""/);
});
test("decision protocols, image purposes and OCR keep distinct binding contracts", () => {
  for (const protocol of ["openai-decisions", "typesafe-systemone"]) {
    assert.equal(supportsCapability(protocol, "decide"), true);
    for (const capability of ["vision", "readText", "generate"]) assert.equal(supportsCapability(protocol, capability), false);
  }
  for (const capability of ["decide", "vision", "generate"]) assert.equal(supportsCapability("rapidocr-api", capability), false);
  assert.equal(supportsCapability("rapidocr-api", "readText"), true);
  const settings = configured();
  const value = new FormData(); value.set("vision", "primary"); value.set("readText", "primary");
  assert.deepEqual(modelBindingUpdate(value, settings).bindings, { vision: "primary", readText: "primary" });
  const ocrForm = form(); ocrForm.set("protocol", "rapidocr-api");
  const result = modelConnectionUpdate(ocrForm, settings, "primary");
  assert.deepEqual(result.bindings, {});
  assert.equal(result.connections[0].protocol, "rapidocr-api");
});
test("connection edit preserves neighbors and switching protocol removes incompatible assignments atomically", () => {
  const settings = configured(); settings.connections.push({ ...settings.connections[0], connectionId: "neighbor", model: "untouched" });
  const value = form(); value.set("protocol", "openai-decisions"); value.set("model", "chosen-decision-model");
  const params = modelConnectionUpdate(value, settings, "primary");
  assert.deepEqual(params.bindings, {}); assert.deepEqual(params.connections[0], settings.connections[1]);
  assert.equal(params.connections[1].provider, "openai"); assert.deepEqual(settings.bindings, { generate: "primary", vision: "primary" });
  assert.throws(() => modelConnectionUpdate(form(), settings), /已存在/);
});
test("wrong ownership and malformed connection settings cannot enable saving", async () => {
  const bad = [configured("other"), { ...configured(), revision: -1 }, { ...configured(), connections: null },
    { ...configured(), bindings: { decide: "primary" } }, configured("one", { workspaceId: "other" }),
    configured("one", { protocol: "unknown" })];
  for (const response of bad) {
    const ui = harness(async () => response); await ui.controller.load(); assert.equal(ui.view().result, undefined);
    assert.match(ui.view().error, /保存已停用/); await assert.rejects(ui.controller.save(update()), /先成功读取/);
  }
});
test("late workspace responses and failures cannot replace current settings", async () => {
  for (const fail of [false, true]) {
    const old = deferred(), ui = harness(async (_method, workspace) => workspace === "one" ? old.promise : configured(workspace));
    const pending = ui.controller.load(); ui.select({ workspace: "two" }); await ui.controller.load();
    if (fail) old.reject(new Error("late read")); else old.resolve(configured());
    await pending; assert.equal(ui.view().result.workspaceId, "two"); assert.equal(ui.view().error, "");
  }
});
test("save dispatches the reviewed revision once, then reads back the actual settings", async () => {
  let reads = 0; const refreshed = { ...configured("one", { model: "readback-model" }), revision: 2 };
  const ui = harness(async method => method === "model.configure" ? {} : ++reads === 1 ? configured() : refreshed);
  await ui.controller.load(); const params = update(); await ui.controller.save(params);
  assert.deepEqual(ui.requests.map(([method]) => method), ["model.get", "model.configure", "model.get"]);
  assert.deepEqual(ui.requests[1], ["model.configure", "one", params]); assert.deepEqual(ui.view().result, refreshed);
  await assert.rejects(ui.controller.save(params), /已变化/); assert.equal(ui.requests.length, 3);
});
test("concurrent save or workspace switch does not publish a false saved confirmation", async () => {
  const mutation = deferred(), ui = harness(async (method, workspace) => method === "model.configure" ? mutation.promise : configured(workspace));
  await ui.controller.load(); const pending = ui.controller.save(update()); await assert.rejects(ui.controller.save(update()), /先成功读取/);
  ui.select({ workspace: "two" }); ui.controller.invalidate(); await ui.controller.load();
  mutation.resolve({}); await assert.rejects(pending, /读取已失效/); assert.equal(ui.view().result.workspaceId, "two");
});
test("lost mutation response is not retried and a fresh read is required", async () => {
  const ui = harness(async method => { if (method === "model.configure") throw new Error("response lost"); return configured(); });
  await ui.controller.load(); await assert.rejects(ui.controller.save(update()), /response lost/);
  await assert.rejects(ui.controller.save(update()), /先成功读取/);
  assert.deepEqual(ui.requests.map(([method]) => method), ["model.get", "model.configure"]);
});
test("offline or disposed controllers cannot publish or submit settings", async () => {
  const old = deferred(), ui = harness(async () => old.promise); const pending = ui.controller.load(); const count = ui.views.length;
  ui.controller.invalidate(); old.resolve(configured()); await pending; assert.equal(ui.views.length, count);
  ui.select({ online: false }); await ui.controller.load(); await assert.rejects(ui.controller.save(update()), /先成功读取/);
  assert.equal(ui.requests.length, 1);
});
