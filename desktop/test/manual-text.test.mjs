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
import { createManualTextEditor, manualCanvasKey } from "../src/manual-text.ts";
import { recordStep } from "../src/recording.ts";

const require = createRequire(import.meta.url);
let temporary, ManualTextControls, DeviceCard, TextInput, CardError;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-manual-text-"));
  const output = join(temporary, "input.mjs");
  await build({ entryPoints: [resolve("src/features/ManualTextInput.tsx")], outfile: output,
    bundle: true, format: "esm", platform: "node", plugins: [{ name: "shared-react", setup(builder) {
      builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true }));
    } }],
  });
  ({ ManualTextControls } = await import(pathToFileURL(output).href));
  const cardOutput = join(temporary, "device.mjs");
  await build({ stdin: { contents: `export {DeviceCard} from ${JSON.stringify(resolve("src/features/Devices.tsx"))};
      export {ManualTextInput} from ${JSON.stringify(resolve("src/features/ManualTextInput.tsx"))};
      export {StudioError as CardError} from ${JSON.stringify(resolve("src/bridge"))};`,
    resolveDir: process.cwd(), loader: "ts" }, outfile: cardOutput, bundle: true, format: "esm", platform: "node",
    define: { "import.meta.env.DEV": "false" }, plugins: [{ name: "device-harness", setup(builder) {
      builder.onResolve({ filter: /^react$/ }, () => ({ path: "react-hooks", namespace: "device-harness" }));
      builder.onResolve({ filter: /^react\// }, (args) => ({ path: require.resolve(args.path), external: true }));
      builder.onResolve({ filter: /^\//, namespace: "device-harness" }, (args) => ({ path: args.path, external: true }));
      builder.onResolve({ filter: /(?:^|\/)bridge$/ }, () => ({ path: "bridge", namespace: "device-harness" }));
      builder.onLoad({ filter: /.*/, namespace: "device-harness" }, ({ path }) => ({ contents: path === "bridge"
        ? `export const call=(...args)=>globalThis.__manualCardBridge(...args);
           export const requestReference=(method,workspaceId)=>({method,workspaceId,requestId:crypto.randomUUID()});
           export class StudioError extends Error { constructor(code,message,data) { super(message); this.code=code; this.data=data; } }`
        : `export * from ${JSON.stringify(require.resolve("react"))};
           export {default} from ${JSON.stringify(require.resolve("react"))};
           export const useState=(value)=>globalThis.__manualCardHooks.state(value);
           export const useRef=(value)=>globalThis.__manualCardHooks.ref(value);
           export const useMemo=(factory,deps)=>globalThis.__manualCardHooks.memo(factory,deps);
           export const useEffect=(effect,deps)=>globalThis.__manualCardHooks.effect(effect,deps);`,
      }));
    } }],
  });
  ({ DeviceCard, ManualTextInput: TextInput, CardError } = await import(pathToFileURL(cardOutput).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });

const target = (scope = "workspace/device/hold/app/field", observationId = "capture-one", nodeId = "capture-one:field") =>
  ({ scope, observationId, nodeId });
function harness(dispatch = async () => {}) {
  let context = { scope: target().scope, target: target(), enabled: true };
  let view;
  const requests = [];
  const editor = createManualTextEditor(() => context, (next) => { view = next; }, async (request) => {
    requests.push(request); return dispatch(request);
  });
  editor.sync();
  return { editor, requests, get view() { return view; }, get context() { return context; },
    select(patch, sync = true) { context = { ...context, ...patch }; if (sync) editor.sync(); } };
}
function deferred() {
  let resolve, reject;
  const promise = new Promise((done, fail) => { resolve = done; reject = fail; });
  return { promise, resolve, reject };
}
function elements(element, type) {
  if (!element || typeof element !== "object") return [];
  const children = [element.props?.children].flat(Infinity);
  return [...(element.type === type ? [element] : []), ...children.flatMap((child) => elements(child, type))];
}
function controls(ui) {
  return ManualTextControls({ view: ui.view, hasTarget: !!ui.context.target, enabled: ui.context.enabled,
    edit: ui.editor.edit, compose: ui.editor.compose, submit: ui.editor.submit });
}

// Run DeviceCard's real event handlers and async manual.input/recording path.
// Hook storage is isolated; no browser, Engine or native device is started.
async function cardHarness(receipt = async () => ({ settlement: "settled_ok" }), options = {}) {
  const slots = [], effects = [], requests = [], errors = [], messages = [];
  let cursor = 0, dirty = false, tree, captures = 0, saveFailure;
  const hooks = {
    state(initial) {
      const index = cursor++;
      if (!slots[index]) slots[index] = { value: typeof initial === "function" ? initial() : initial };
      return [slots[index].value, (next) => {
        const value = typeof next === "function" ? next(slots[index].value) : next;
        if (!Object.is(value, slots[index].value)) { slots[index].value = value; dirty = true; }
      }];
    },
    ref(initial) { const index = cursor++; slots[index] ??= { value: { current: initial } }; return slots[index].value; },
    memo(factory, deps) {
      const index = cursor++, previous = slots[index];
      if (!previous || deps.some((value, at) => !Object.is(value, previous.deps[at]))) slots[index] = { deps, value: factory() };
      return slots[index].value;
    },
    effect(effect, deps) {
      const index = cursor++, previous = slots[index];
      if (!previous || deps.some((value, at) => !Object.is(value, previous.deps[at]))) {
        effects.push(() => { previous?.cleanup?.(); slots[index] = { deps, cleanup: effect() }; });
      }
    },
  };
  const device = { deviceId: "device", platform: options.platform ?? "android", model: "Demo", kind: "simulator", holdId: "hold", epoch: 1,
    capabilities: Object.fromEntries(["observe", "type", "key", "tap", "swipe", "gesture"].map((key) => [key, { status: "available" }])),
    readiness: { program: { status: "ready" } }, control: { status: "ready", providerInstance: "provider", journalInstanceId: "journal", controllerBinding: "binding" } };
  const props = { device, workspace: "workspace", online: true,
    manualHold: { holdId: "hold", deviceId: "device", workspaceId: "workspace", ownerKind: "manual", state: "active", epoch: 1 },
    perform: async (fn, message) => { try { const value = await fn(); if (message) messages.push(message); return value; }
      catch (error) { errors.push(error); } }, attention() {}, onDraft() {} };
  const originalWindow = globalThis.window, storage = new Map();
  globalThis.window = { localStorage: { getItem: (key) => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value) } };
  globalThis.__manualCardBridge = async (method, workspace, params, requestId) => {
    requests.push({ method, workspace, params, requestId });
    if (method === "manual.renew") return { renewed: true };
    if (method === "manual.observe") {
      const id = "capture-" + ++captures;
      const observed = { obsId: id, appContext: "dev.vilox.demo", captureSeq: String(captures), treeComplete: true,
        deviceId: "device", epoch: "1", providerInstance: "provider", studioInstanceId: "studio", inputStateHash: "inputs", privacyFingerprint: "privacy",
        origin: { holdId: "hold", connectionHash: "connection" }, mask: "masked", afterSettled: true,
        viewport: { physicalSize: [100, 100] }, tree: [{ nodeId: id + ":field", id: "username", text: "", sensitive: false,
          enabled: true, visible: true, clickable: true, bounds: [0, 0, 100, 100] }] };
      return options.observe ? options.observe(observed, captures) : observed;
    }
    if (method === "evidence.read" && options.readScreenshot) return options.readScreenshot(params);
    if (method === "manual.input") return receipt(params);
    if (method === "case.save") {
      if (saveFailure) throw saveFailure;
      return { caseId: params.caseId ?? "recorded", workspaceId: workspace,
        revision: (params.expectedRevision ?? 0) + 1, title: params.title, source: params.source, sourceKind: "flow", draft: true,
        inputs: {}, mockScopes: {}, sourceRefs: [], knowledgeRoots: [], updatedAt: "2026-10-20T00:00:00Z" };
    }
    assert.fail("unexpected RPC " + method);
  };
  function render() {
    globalThis.__manualCardHooks = hooks;
    cursor = 0; dirty = false; tree = DeviceCard(props);
    for (const effect of effects.splice(0)) effect();
  }
  async function settle() {
    for (let index = 0; index < 20; index++) {
      if (dirty) render();
      await new Promise((done) => setImmediate(done));
      if (!dirty) return;
    }
    assert.fail("DeviceCard failed to settle");
  }
  function button(label) { return elements(tree, "button").find((item) => [item.props.children].flat(Infinity).join("").includes(label)); }
  render(); await settle();
  button("username").props.onClick(); await settle();
  return { requests, errors, messages, settle, button,
    status: () => elements(tree, "p").flatMap((item) => [item.props.children].flat(Infinity)).join(" "),
    text: () => elements(tree, TextInput)[0], frame: () => elements(tree, "div").find((item) => item.props.className?.startsWith("phone-frame")),
    failSave(error) { saveFailure = error; },
    async setOnline(online) { props.online = online; render(); await settle(); },
    async setWorkspace(workspace) { props.workspace = workspace; render(); await settle(); },
    detach() { for (const slot of slots) slot?.cleanup?.(); },
    close() {
      for (const slot of slots) slot?.cleanup?.();
      delete globalThis.__manualCardHooks; delete globalThis.__manualCardBridge;
      if (originalWindow === undefined) delete globalThis.window; else globalThis.window = originalWindow;
    } };
}

test("Chinese composition and pasted text stay local until one explicit complete submission", async () => {
  const ui = harness();
  const field = () => elements(controls(ui), "textarea")[0];
  field().props.onCompositionStart();
  for (const value of ["s", "sou", "搜", "搜索"]) field().props.onChange({ currentTarget: { value } });
  assert.equal(ui.view.composing, true);
  await ui.editor.submit("replace");
  assert.equal(ui.requests.length, 0);
  assert.equal(elements(controls(ui), "button").every((button) => button.props.disabled), true);
  field().props.onCompositionEnd();
  // The browser's normal paste/change event delivers the full textarea value.
  field().props.onChange({ currentTarget: { value: "搜索\n粘贴的完整内容 🚀" } });
  assert.equal(ui.requests.length, 0);
  await elements(controls(ui), "button")[0].props.onClick();
  assert.deepEqual(ui.requests, [{ target: target(), text: "搜索\n粘贴的完整内容 🚀", replace: true }]);
  assert.equal(ui.view.text, "搜索\n粘贴的完整内容 🚀");
});

test("pending blocks duplicate submissions while local edits and composition remain available", async () => {
  const waiting = deferred(), ui = harness(() => waiting.promise);
  ui.editor.edit("first");
  const first = ui.editor.submit("append");
  ui.select({ enabled: false, target: null }); // DeviceCard waits for receipt and post-observe.
  const tree = controls(ui), textarea = elements(tree, "textarea")[0];
  assert.equal(textarea.props.disabled, false);
  assert.equal(elements(tree, "button").every((button) => button.props.disabled), true);
  textarea.props.onChange({ currentTarget: { value: "next edit while waiting" } });
  textarea.props.onCompositionStart();
  textarea.props.onCompositionEnd();
  await ui.editor.submit("replace");
  assert.equal(ui.requests.length, 1);
  waiting.resolve(); await first;
  assert.equal(ui.view.pending, false);
  assert.equal(ui.view.text, "next edit while waiting");
  ui.select({ enabled: true, target: target(target().scope, "capture-two", "capture-two:field") });
  await ui.editor.submit("replace");
  assert.deepEqual(ui.requests[1], { target: target(target().scope, "capture-two", "capture-two:field"), text: "next edit while waiting", replace: true });
});

test("replace, append and explicit empty clear retain exact text and native modes", async () => {
  const ui = harness();
  ui.editor.edit("  original\ntext  ");
  await ui.editor.submit("replace");
  await ui.editor.submit("append");
  await ui.editor.submit("clear");
  assert.deepEqual(ui.requests.map(({ text, replace }) => ({ text, replace })), [
    { text: "  original\ntext  ", replace: true },
    { text: "  original\ntext  ", replace: false },
    { text: "", replace: true },
  ]);
  ui.editor.edit("");
  await ui.editor.submit("append");
  assert.equal(ui.requests.length, 3);
  await ui.editor.submit("replace");
  assert.deepEqual(ui.requests.at(-1), { target: target(), text: "", replace: true });
});

test("changing workspace, device, App or selection clears draft and ignores a late previous result", async () => {
  for (const scope of ["workspace-b/device/hold/app/field", "workspace/device-b/hold/app/field",
    "workspace/device/hold/app-b/field", "workspace/device/hold/app/other-field", ""]) {
    const waiting = deferred(), ui = harness(() => waiting.promise);
    ui.editor.edit("old draft");
    const first = ui.editor.submit("replace");
    ui.select({ scope, target: scope ? target(scope, "new-capture", "new-node") : null });
    assert.equal(ui.view.text, "");
    assert.equal(ui.view.pending, false);
    ui.editor.edit("new scope draft");
    const current = ui.view;
    waiting.resolve(); await first;
    assert.equal(ui.view, current);
    assert.equal(ui.requests.length, 1);
    assert.equal(ui.view.text, scope ? "new scope draft" : "");
  }
});

test("stale bindings, missing captures, offline and input composition cannot dispatch", async () => {
  for (const patch of [{ enabled: false }, { target: null }, { target: target("other-scope") },
    { target: target(target().scope, "", "node") }, { target: target(target().scope, "capture", "") }]) {
    const ui = harness(); ui.editor.edit("preserve"); ui.select(patch);
    await ui.editor.submit("replace");
    assert.equal(ui.requests.length, 0);
    assert.equal(ui.view.text, "preserve");
  }
  for (const mode of ["append", "replace", "clear"]) {
    const ui = harness(); ui.editor.edit("old draft");
    ui.select({ scope: "new", target: target("new") }, false);
    // Event arrives before the component's scope effect: neither old text nor
    // an accidental empty replacement can reach the new selection.
    await ui.editor.submit(mode);
    assert.equal(ui.requests.length, 0);
    assert.equal(ui.view.text, "");
  }
});

test("a rejected dispatch preserves the local form and never retries; unmount invalidates pending callbacks", async () => {
  const rejected = harness(async () => { throw new Error("INPUT_UNCERTAIN"); });
  rejected.editor.edit("complete input");
  await assert.rejects(rejected.editor.submit("append"), /INPUT_UNCERTAIN/);
  assert.equal(rejected.requests.length, 1);
  assert.equal(rejected.view.pending, false);
  assert.equal(rejected.view.text, "complete input");
  const waiting = deferred(), ui = harness(() => waiting.promise);
  ui.editor.edit("unmounted"); const first = ui.editor.submit("replace");
  const previous = ui.view; ui.editor.invalidate(); waiting.resolve(); await first;
  assert.equal(ui.view, previous);
});

test("DeviceCard dispatches one exact capture-bound type and only successful receipts enter its existing recording", async () => {
  for (const [settlement, text, replace] of [
    ["settled_ok", "完整 中文\npasted 🚀", true], ["settled_ok", "append suffix", false], ["settled_ok", "", true],
    ["settled_error", "failed", true], ["unknown_effects", "unknown", true], ["rejected_before_effect", "rejected", true],
  ]) {
    const ui = await cardHarness(async () => ({ settlement }));
    try {
      ui.button("录制操作").props.onClick(); await ui.settle();
      const editor = ui.text(), request = { target: editor.props.target, text, replace };
      await editor.props.submit(request); await ui.settle();
      const inputs = ui.requests.filter(({ method }) => method === "manual.input");
      assert.equal(inputs.length, 1);
      assert.notEqual(inputs[0].params.observationId, request.target.observationId);
      assert.equal(inputs[0].params.observationId, "capture-2");
      assert.deepEqual(inputs[0].params.params, { selector: { id: "username" }, text, replace });
      assert.equal(inputs[0].params.operation, "type");
      const save = ui.button("查看已保存草稿");
      assert.equal(save.props.disabled, false, "the confirmed empty draft remains available after an unsuccessful input");
      assert.equal([save.props.children].flat(Infinity).join(""), `查看已保存草稿（${settlement === "settled_ok" ? 1 : 0}）`);
      const saves = ui.requests.filter(({ method }) => method === "case.save");
      assert.equal(saves.length, settlement === "settled_ok" ? 2 : 1);
      assert.ok(saves.every(({ requestId }) => typeof requestId === "string" && requestId.length > 0));
      assert.equal(saves[0].params.source, "case: 录制草稿\nrequires: {}\nsteps: []\n");
      if (settlement === "settled_ok") {
        const source = saves.at(-1).params.source;
        const recorded = recordStep("type", inputs[0].params.params, [{ nodeId: request.target.nodeId, id: "username", text: "", sensitive: false }]);
        assert.ok(source.includes(JSON.stringify(recorded)));
        assert.equal(saves[1].params.caseId, "recorded");
        assert.equal(saves[1].params.expectedRevision, 1);
        assert.equal(ui.errors.length, 0);
      } else assert.equal(ui.errors.length, 1);
      await save.props.onClick(); await ui.settle();
      assert.equal(ui.requests.filter(({ method }) => method === "case.save").length, saves.length, "opening the draft cannot create a duplicate");
    } finally { ui.close(); }
  }
});

test("DeviceCard never dispatches a second pending submission and an RPC uncertainty is not recorded", async () => {
  const waiting = deferred(), ui = await cardHarness(() => waiting.promise);
  try {
    ui.button("录制操作").props.onClick(); await ui.settle();
    const editor = ui.text(), request = { target: editor.props.target, text: "one pending input", replace: false };
    const first = editor.props.submit(request);
    await editor.props.submit(request);
    await ui.settle();
    assert.equal(ui.requests.filter(({ method }) => method === "manual.input").length, 1);
    assert.equal(ui.text().props.enabled, false);
    assert.equal(ui.text().props.scope, editor.props.scope);
    waiting.reject(new Error("INPUT_UNCERTAIN"));
    await first; await ui.settle();
    assert.equal(ui.button("查看已保存草稿").props.disabled, false);
    assert.equal(ui.requests.filter(({ method }) => method === "case.save").length, 1, "only the empty draft is saved");
    assert.equal(ui.text().props.enabled, false);
    assert.equal(ui.errors.length, 1);
    assert.equal(ui.requests.filter(({ method }) => method === "manual.input").length, 1);
  } finally { ui.close(); }
});

test("semantic preparation refuses changed sources and unavailable competitors before recording admission", async () => {
  for (const patch of [
    (obs) => ({ ...obs, treeComplete: false }),
    (obs) => ({ ...obs, appContext: "another.app" }),
    (obs) => ({ ...obs, inputStateHash: "another-input" }),
    (obs) => ({ ...obs, tree: [...obs.tree, { ...obs.tree[0], nodeId: "unknown", id: "", unavailableFields: ["id"] }] }),
  ]) {
    const ui = await cardHarness(undefined, { observe: (obs, count) => count === 2 ? patch(obs) : obs });
    try {
      ui.button("录制操作").props.onClick(); await ui.settle();
      const editor = ui.text();
      await editor.props.submit({ target: editor.props.target, text: "do not transfer", replace: true }); await ui.settle();
      assert.equal(ui.requests.filter(({ method }) => method === "manual.input").length, 0);
      assert.equal(ui.requests.filter(({ method }) => method === "case.save").length, 1);
      assert.ok(ui.button("停止录制"), "read-only preparation refusal cannot permanently fail recording");
      assert.equal(ui.errors.length, 0);
      assert.deepEqual(ui.messages, [], "a read-only refusal must never display an input-success notice");
      assert.match(ui.status(), /尚未提交/);
    } finally { ui.close(); }
  }
});

test("recording refuses unrepresentable typing before dispatch and retains the draft", async () => {
  for (const patch of [
    (obs) => ({ ...obs, treeComplete: false }),
    (obs) => ({ ...obs, tree: [{ ...obs.tree[0], id: "", class: "username" }] }),
    (obs) => ({ ...obs, tree: [{ ...obs.tree[0], sensitive: true }] }),
  ]) {
    for (const recording of [true, false]) {
      const ui = await cardHarness(undefined, { observe: (obs) => patch(obs) });
      try {
        if (recording) { ui.button("录制操作").props.onClick(); await ui.settle(); }
        const editor = ui.text();
        await editor.props.submit({ target: editor.props.target, text: "explicit text", replace: true }); await ui.settle();
        assert.equal(ui.requests.filter(({ method }) => method === "manual.input").length, recording ? 0 : 1);
        assert.equal(ui.errors.length, 0);
        if (recording) {
          assert.equal(ui.requests.filter(({ method }) => method === "case.save").length, 1);
          assert.ok(ui.button("停止录制"));
          assert.match(ui.status(), /尚未执行/);
        }
      } finally { ui.close(); }
    }
  }
});

test("fresh known actionability refusals keep recording alive without weakening platform input semantics", async () => {
  for (const [platform, patch, dispatch] of [
    ["android", { enabled: false }, false], ["android", { visible: false }, false],
    ["ios", { clickable: false }, false], ["android", { clickable: false }, true],
    ["android", { enabled: false, unavailableFields: ["enabled"] }, true],
  ]) {
    const ui = await cardHarness(undefined, { platform, observe: (obs, count) => count === 2
      ? { ...obs, tree: [{ ...obs.tree[0], ...patch }] } : obs });
    try {
      ui.button("录制操作").props.onClick(); await ui.settle();
      const editor = ui.text();
      await editor.props.submit({ target: editor.props.target, text: "only if admitted", replace: true }); await ui.settle();
      assert.equal(ui.requests.filter(({ method }) => method === "manual.input").length, dispatch ? 1 : 0);
      assert.equal(ui.requests.filter(({ method }) => method === "case.save").length, dispatch ? 2 : 1);
      assert.ok(ui.button("停止录制"));
      assert.equal(ui.errors.length, 0);
      if (!dispatch) assert.match(ui.status(), /尚未提交/);
      assert.deepEqual(ui.messages, []);
    } finally { ui.close(); }
  }
});

test("semantic preparation never waits for PNG download or dispatches after workspace change", async () => {
  const ui = await cardHarness(undefined, { observe: (obs, count) => count === 2 ? { ...obs, screenshotRef: "fresh-png" } : obs,
    readScreenshot() { assert.fail("the fresh PNG must not delay input admission"); } });
  try {
    const editor = ui.text();
    await editor.props.submit({ target: editor.props.target, text: "once", replace: true }); await ui.settle();
    assert.equal(ui.requests.filter(({ method }) => method === "manual.input").length, 1);
    assert.equal(ui.requests.filter(({ method }) => method === "evidence.read").length, 0);
  } finally { ui.close(); }
  const waiting = deferred();
  const detached = await cardHarness(undefined, { observe: async (obs, count) => {
    if (count === 2) await waiting.promise;
    return obs;
  } });
  try {
    const editor = detached.text();
    const pending = editor.props.submit({ target: editor.props.target, text: "old workspace", replace: false });
    await detached.settle();
    await detached.setWorkspace("new-workspace");
    waiting.resolve(); await pending; await detached.settle();
    assert.equal(detached.requests.filter(({ method }) => method === "manual.input").length, 0);
  } finally { detached.close(); }
});

test("only explicit consistent Engine non-admission keeps the recording alive, without automatic retry", async () => {
  for (const scenario of [
    { code: "STALE_OBSERVATION", facts: (id) => ({ notAdmitted: true, settlement: "not_sent", inputId: id }), keep: true },
    { code: "STALE_OBSERVATION", facts: () => ({}), keep: false },
    { code: "STALE_OBSERVATION", facts: () => ({ notAdmitted: true, settlement: "not_sent", inputId: "another-input" }), keep: false },
    { code: "STALE_OBSERVATION", facts: () => ({ notAdmitted: true, settlement: null, inputId: false }), keep: false },
    { code: "STALE_OBSERVATION", facts: () => ({ notAdmitted: true, settlement: "unknown_effects" }), keep: false },
    { code: "STUDIO_UNREACHABLE", facts: () => ({ notAdmitted: true, settlement: "not_sent" }), keep: false },
    { code: "INPUT_UNCERTAIN", facts: () => ({ notAdmitted: true, settlement: "not_sent" }), keep: false },
  ]) {
    let first = true;
    const ui = await cardHarness(async ({ inputId }) => {
      if (!first) return { settlement: "settled_ok" };
      first = false;
      throw new CardError(scenario.code, "controlled refusal", scenario.facts(inputId));
    });
    try {
      ui.button("录制操作").props.onClick(); await ui.settle();
      let editor = ui.text();
      await editor.props.submit({ target: editor.props.target, text: "first", replace: true }); await ui.settle();
      assert.equal(ui.requests.filter(({ method }) => method === "manual.input").length, 1);
      assert.equal(ui.requests.filter(({ method }) => method === "case.save").length, 1);
      assert.equal(!!ui.button("停止录制"), scenario.keep);
      if (scenario.keep) {
        // A new, explicit human submission is a new input, never a retry.
        await ui.button("更新画面").props.onClick(); await ui.settle();
        ui.button("username").props.onClick(); await ui.settle();
        editor = ui.text();
        await editor.props.submit({ target: editor.props.target, text: "second explicit intent", replace: true }); await ui.settle();
        const inputs = ui.requests.filter(({ method }) => method === "manual.input");
        assert.equal(inputs.length, 2);
        assert.notEqual(inputs[0].params.inputId, inputs[1].params.inputId);
        const saves = ui.requests.filter(({ method }) => method === "case.save");
        assert.equal(saves.length, 2);
        assert.ok(saves.at(-1).params.source.includes("second explicit intent"));
        assert.ok(!saves.at(-1).params.source.includes('"value":"first"'));
      }
    } finally { ui.close(); }
  }
});

test("a failed artifact save never turns a settled DeviceCard input into an uncertain native operation", async () => {
  const ui = await cardHarness();
  try {
    ui.button("录制操作").props.onClick(); await ui.settle();
    ui.failSave(Object.assign(new Error("save response lost"), { code: "STUDIO_UNREACHABLE" }));
    const editor = ui.text();
    await editor.props.submit({ target: editor.props.target, text: "settled input", replace: true }); await ui.settle();
    assert.equal(ui.requests.filter(({ method }) => method === "manual.input").length, 1);
    assert.equal(ui.requests.filter(({ method }) => method === "case.save").length, 2);
    assert.equal(ui.errors.length, 0);
    assert.equal(ui.text().props.enabled, true, "post-input observation can enable control without recording retry");
    assert.equal(ui.button("处理未确认操作"), undefined);
    assert.equal(ui.button("录制操作").props.disabled, true, "failed recording stays stopped");
    assert.ok(ui.button("只读核查原请求"));
    assert.equal(ui.button("查看已保存草稿").props.disabled, false);
  } finally { ui.close(); }
});

test("DeviceCard saves an admitted successful receipt after disconnect or unmount without another native dispatch", async () => {
  for (const closeView of [async (ui) => ui.setOnline(false), async (ui) => ui.detach()]) {
    const waiting = deferred(), ui = await cardHarness(() => waiting.promise);
    try {
      ui.button("录制操作").props.onClick(); await ui.settle();
      const editor = ui.text();
      const pending = editor.props.submit({ target: editor.props.target, text: "before leaving", replace: false });
      await ui.settle();
      const observationsBefore = ui.requests.filter(({ method }) => method === "manual.observe").length;
      await closeView(ui);
      waiting.resolve({ settlement: "settled_ok" });
      await pending;
      assert.equal(ui.requests.filter(({ method }) => method === "manual.input").length, 1);
      const saves = ui.requests.filter(({ method }) => method === "case.save");
      assert.equal(saves.length, 2);
      assert.equal(saves[1].workspace, "workspace");
      assert.equal(saves[1].params.caseId, "recorded");
      assert.equal(saves[1].params.expectedRevision, 1);
      assert.ok(saves[1].params.source.includes('"value":"before leaving","replace":false'));
      assert.equal(ui.requests.filter(({ method }) => method === "manual.observe").length, observationsBefore);
      assert.equal(ui.errors.length, 0);
    } finally { ui.close(); }
  }
});

test("DeviceCard rejects old or altered capture bindings and canvas character keys never dispatch", async () => {
  const ui = await cardHarness();
  try {
    const old = ui.text();
    for (const targetPatch of [{ nodeId: "other-node" }, { observationId: "other-capture" }, { scope: "other-session" }])
      await old.props.submit({ target: { ...old.props.target, ...targetPatch }, text: "do not send", replace: true });
    assert.equal(ui.requests.filter(({ method }) => method === "manual.input").length, 0);
    ui.frame().props.onFocus(); await ui.settle();
    for (const key of ["a", "搜", "Process"]) ui.frame().props.onKeyDown({ key, nativeEvent: { isComposing: key === "Process" }, preventDefault() {} });
    assert.equal(ui.requests.filter(({ method }) => method === "manual.input").length, 0);
    await ui.button("更新画面").props.onClick(); await ui.settle();
    assert.notEqual(ui.text().props.target.observationId, old.props.target.observationId);
    await old.props.submit({ target: old.props.target, text: "stale", replace: true }); await ui.settle();
    assert.equal(ui.requests.filter(({ method }) => method === "manual.input").length, 0);
  } finally { ui.close(); }
});

test("canvas characters, paste shortcuts and IME commit never become native typing", () => {
  for (const event of [{ key: "a" }, { key: "搜" }, { key: "Process", isComposing: true },
    { key: "Enter", isComposing: true }, { key: "v", metaKey: true }, { key: "v", ctrlKey: true }, { key: "Escape", altKey: true }])
    assert.equal(manualCanvasKey(event), null);
  for (const key of ["Enter", "Backspace", "Escape"]) assert.equal(manualCanvasKey({ key }), key);
});

test("text controls expose explicit actions and preserve editing while pending", () => {
  const ui = harness(); ui.editor.edit("local 中文");
  const html = renderToStaticMarkup(createElement(ManualTextControls, { view: { ...ui.view, pending: true }, hasTarget: false,
    enabled: false, edit() {}, compose() {}, submit() {} }));
  assert.match(html, /<textarea[^>]*>local 中文<\/textarea>/);
  assert.equal((html.match(/<button type="button" disabled=""/g) ?? []).length, 3);
  for (const label of ["替换文本", "追加文本", "清空设备字段", "可继续编辑本地草稿，不会自动发送"])
    assert.ok(html.includes(label), label);
});
