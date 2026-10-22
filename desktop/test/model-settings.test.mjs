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
let temporary, createModelSettings, modelConfigurationParams, ModelSettingsFields;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-model-settings-"));
  const output = join(temporary, "model-settings.mjs");
  await build({ stdin: { contents: 'export * from "./src/features/Settings.tsx";', resolveDir: resolve(".") },
    outfile: output, bundle: true, format: "esm", platform: "node", plugins: [{ name: "shared-react", setup(builder) {
      builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true }));
    } }] });
  ({ createModelSettings, modelConfigurationParams, ModelSettingsFields } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });

const budget = { maxSteps: 17, maxTokens: 456789, maxWallMs: 180001, maxOutputTokens: 2047,
  maxCostMicros: 76543, inputMicrosPerMillion: 123, outputMicrosPerMillion: 456 };
function configured(workspace = "one", role = "planner", patch = {}) {
  return { workspaceId: workspace, role, configured: true, config: { workspaceId: workspace, role,
    provider: "anthropic", endpoint: "https://example.invalid/v1/messages", model: "saved-model",
    credentialRef: "keychain:vilox/model-key", budget: { ...budget }, ...patch } };
}
function harness(invoke) {
  let context = { workspace: "one", role: "planner", online: true };
  const views = [], requests = [];
  const controller = createModelSettings(() => context, (view) => views.push(view), async (...args) => {
    requests.push(args); return invoke(...args);
  });
  return { controller, views, requests, view: () => views.at(-1), select: (patch) => { context = { ...context, ...patch }; } };
}
function deferred() {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
}
function form(config = configured().config) {
  const value = new FormData();
  for (const [name, item] of Object.entries({ provider: config.provider, endpoint: config.endpoint, model: config.model,
    credential: config.credentialRef, ...config.budget })) value.set(name, String(item));
  return value;
}

test("model settings load the selected Engine configuration and preserve every budget field", async () => {
  const result = configured();
  const ui = harness(async () => result);
  await ui.controller.load();
  assert.deepEqual(ui.requests, [["model.get", "one", { role: "planner" }]]);
  assert.deepEqual(ui.view().result, result);
  assert.equal(ui.view().loading, false); assert.equal(ui.view().saving, false); assert.equal(ui.view().error, "");
  assert.deepEqual(modelConfigurationParams(form(), result), { role: "planner", provider: "anthropic",
    endpoint: "https://example.invalid/v1/messages", model: "saved-model", credentialRef: "keychain:vilox/model-key", budget });
});

test("current persisted facts appear in all seven actual form inputs with millisecond precision", () => {
  const html = renderToStaticMarkup(createElement(ModelSettingsFields, { result: configured() }));
  for (const [name, value] of Object.entries(budget)) {
    const input = html.match(new RegExp(`<input[^>]*name="${name}"[^>]*>`))?.[0];
    assert.ok(input, `missing saved field ${name}`); assert.ok(input.includes(`value="${value}"`), input);
  }
  assert.match(html, /时间预算（毫秒）/);
  assert.match(html, /value="anthropic" selected=""/);
  assert.match(html, /value="keychain:vilox\/model-key"/);
  assert.doesNotMatch(html, /name="seconds"|name="steps"|name="tokens"/);
});

test("an explicit unconfigured response is the only source of editable new configuration defaults", async () => {
  const missing = { workspaceId: "one", role: "planner", configured: false };
  const ui = harness(async () => missing);
  await assert.rejects(ui.controller.save(form()), /先成功读取/);
  assert.equal(ui.requests.length, 0);
  await ui.controller.load();
  assert.deepEqual(ui.view().result, missing);
  const html = renderToStaticMarkup(createElement(ModelSettingsFields, { result: missing }));
  assert.match(html, /尚未配置/); assert.match(html, /name="maxOutputTokens"[^>]*value="1024"/);
});

test("read errors remain visible and cannot be saved as empty defaults", async () => {
  const ui = harness(async () => { throw new Error("storage unavailable"); });
  await ui.controller.load();
  assert.match(ui.view().error, /storage unavailable/); assert.match(ui.view().error, /保存已停用/);
  assert.equal(ui.view().result, undefined);
  await assert.rejects(ui.controller.save(form()), /先成功读取/);
  assert.deepEqual(ui.requests.map(([method]) => method), ["model.get"]);
});

test("identity corruption, invalid budgets and unsafe integer values never enable saving", async () => {
  const invalid = [configured("other"), configured("one", "reviewer"), { ...configured(), configured: false },
    { ...configured(), config: undefined }, configured("one", "planner", { budget: { ...budget, maxOutputTokens: 0 } }),
    configured("one", "planner", { budget: { ...budget, maxCostMicros: 9007199254740992 } }),
    configured("one", "planner", { budget: { ...budget, maxWallMs: 1000.1 } }),
    configured("one", "planner", { budget: { ...budget, inputMicrosPerMillion: undefined } })];
  for (const response of invalid) {
    const ui = harness(async () => response);
    await ui.controller.load();
    assert.equal(ui.view().result, undefined); assert.match(ui.view().error, /保存已停用/);
    await assert.rejects(ui.controller.save(form()), /先成功读取/);
    assert.equal(ui.requests.length, 1);
  }
});

test("late role and workspace responses cannot overwrite the current selected configuration", async () => {
  const oldRole = deferred(), oldWorkspace = deferred();
  const ui = harness(async (_method, workspace, params) => workspace === "two" ? configured("two", params.role)
    : params.role === "planner" ? oldRole.promise : oldWorkspace.promise);
  const first = ui.controller.load();
  ui.select({ role: "reviewer" }); const second = ui.controller.load();
  ui.select({ workspace: "two" }); await ui.controller.load();
  oldRole.resolve(configured()); oldWorkspace.resolve(configured("one", "reviewer"));
  await Promise.all([first, second]);
  assert.equal(ui.view().workspace, "two"); assert.equal(ui.view().role, "reviewer");
  assert.deepEqual(ui.view().result, configured("two", "reviewer"));
});

test("a late read failure cannot clear a newer successful role load", async () => {
  const old = deferred();
  const ui = harness(async (_method, workspace, params) => params.role === "planner" ? old.promise : configured(workspace, params.role));
  const first = ui.controller.load(); ui.select({ role: "diagnostic" }); await ui.controller.load();
  old.reject(new Error("old role storage failure")); await first;
  assert.equal(ui.view().error, ""); assert.equal(ui.view().result.role, "diagnostic");
});

test("offline and invalidated reads cannot publish or dispatch a save", async () => {
  const response = deferred(); const ui = harness(async () => response.promise);
  const pending = ui.controller.load(); const viewsBefore = ui.views.length;
  ui.controller.invalidate(); response.resolve(configured()); await pending;
  assert.equal(ui.views.length, viewsBefore);
  ui.select({ online: false }); await ui.controller.load();
  assert.equal(ui.view().loading, false); assert.equal(ui.view().result, undefined);
  await assert.rejects(ui.controller.save(form()), /先成功读取/);
  assert.equal(ui.requests.length, 1);
});

test("save dispatches once with all loaded budgets and then reads the same Engine owner", async () => {
  let reads = 0;
  const refreshed = configured("one", "planner", { model: "canonical-readback" });
  const ui = harness(async (method) => method === "model.configure" ? { ignored: "mutation echo" } : ++reads === 1 ? configured() : refreshed);
  await ui.controller.load();
  const value = form(); value.set("model", "edited-model");
  await ui.controller.save(value);
  assert.deepEqual(ui.requests.map(([method]) => method), ["model.get", "model.configure", "model.get"]);
  assert.deepEqual(ui.requests[1], ["model.configure", "one", { role: "planner", provider: "anthropic",
    endpoint: "https://example.invalid/v1/messages", model: "edited-model", credentialRef: "keychain:vilox/model-key", budget }]);
  assert.deepEqual(ui.requests[2], ["model.get", "one", { role: "planner" }]);
  assert.deepEqual(ui.view().result, refreshed); assert.equal(ui.view().saving, false);
});

test("parallel saves are rejected and stale mutation completions cannot populate another workspace", async () => {
  const mutation = deferred();
  const ui = harness(async (method, workspace, params) => method === "model.configure" ? mutation.promise : configured(workspace, params.role));
  await ui.controller.load();
  const pending = ui.controller.save(form());
  await assert.rejects(ui.controller.save(form()), /先成功读取/);
  ui.select({ workspace: "two" }); ui.controller.invalidate(); await ui.controller.load();
  mutation.resolve({}); await assert.rejects(pending, /读取已失效/);
  assert.equal(ui.view().result.workspaceId, "two");
  assert.deepEqual(ui.requests.map(([method, workspace]) => [method, workspace]), [["model.get", "one"], ["model.configure", "one"], ["model.get", "two"]]);
});

test("invalidating a pending save readback cannot produce a saved confirmation", async () => {
  const readback = deferred(); let reads = 0;
  const ui = harness(async (method) => method === "model.configure" ? {} : ++reads === 1 ? configured() : readback.promise);
  await ui.controller.load();
  const pending = ui.controller.save(form());
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(reads, 2);
  const viewsBefore = ui.views.length;
  ui.controller.invalidate(); readback.resolve(configured());
  await assert.rejects(pending, /读取已失效/);
  assert.equal(ui.views.length, viewsBefore);
  assert.deepEqual(ui.requests.map(([method]) => method), ["model.get", "model.configure", "model.get"]);
});

test("a failed or unconfirmed save is never repeated and requires a fresh read", async () => {
  const ui = harness(async (method) => {
    if (method === "model.configure") throw new Error("mutation response lost");
    return configured();
  });
  await ui.controller.load();
  await assert.rejects(ui.controller.save(form()), /mutation response lost/);
  assert.equal(ui.view().result, undefined); assert.match(ui.view().error, /mutation response lost/);
  await assert.rejects(ui.controller.save(form()), /先成功读取/);
  assert.deepEqual(ui.requests.map(([method]) => method), ["model.get", "model.configure"]);
});

test("failed readback after a successful mutation cannot be reported as a confirmed saved form", async () => {
  let reads = 0;
  const ui = harness(async (method) => {
    if (method === "model.configure") return configured();
    if (++reads === 1) return configured();
    throw new Error("readback unavailable");
  });
  await ui.controller.load(); await assert.rejects(ui.controller.save(form()), /readback unavailable/);
  assert.equal(ui.view().result, undefined); assert.equal(ui.view().saving, false); assert.match(ui.view().error, /readback unavailable/);
  await assert.rejects(ui.controller.save(form()), /先成功读取/);
  assert.equal(ui.requests.filter(([method]) => method === "model.configure").length, 1);
});

test("missing, fractional or unrepresentable form budgets are rejected before mutation", async () => {
  const ui = harness(async () => configured()); await ui.controller.load();
  for (const [name, value] of [["maxOutputTokens", ""], ["maxWallMs", "1000.1"], ["maxCostMicros", "9007199254740993"], ["maxTokens", "-1"]]) {
    const input = form(); input.set(name, value);
    await assert.rejects(ui.controller.save(input), /预算必须是可精确保存/);
  }
  assert.equal(ui.requests.length, 1); assert.deepEqual(ui.view().result, configured());
});
