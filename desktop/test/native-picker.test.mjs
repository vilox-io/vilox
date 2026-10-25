import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
import { build } from "esbuild";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

const require = createRequire(import.meta.url);
let temporary, createPathPicker, appendPickedPaths, PathPicker, nativePickerAvailable;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-native-picker-"));
  const output = join(temporary, "picker.mjs");
  await build({ entryPoints: [resolve("src/native-picker.tsx")], outfile: output, bundle: true, format: "esm", platform: "node",
    plugins: [{ name: "shared-react", setup(builder) {
      builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true }));
    } }] });
  ({ createPathPicker, appendPickedPaths, PathPicker, nativePickerAvailable } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });

function harness(invoke, available = () => true) {
  let context = { scope: "workspace-a\n/project-a", enabled: true };
  const views = [], accepted = [], requests = [];
  const controller = createPathPicker(() => context, (view) => views.push(view), async (request) => {
    requests.push(request); return invoke(request);
  }, available);
  return { controller, views, accepted, requests, pick: () => controller.pick({ mode: "document", root: "/project-a" }, (paths) => accepted.push(paths)),
    select: (patch) => { context = { ...context, ...patch }; } };
}
function deferred() { let resolve; const promise = new Promise((done) => { resolve = done; }); return { promise, resolve }; }

test("picker fills the form with Rust's returned paths and does not submit an Engine request", async () => {
  const ui = harness(async () => ["docs/搜索 requirement.docx", "src/search.ts"]);
  await ui.pick();
  assert.deepEqual(ui.requests, [{ mode: "document", root: "/project-a" }]);
  assert.deepEqual(ui.accepted, [["docs/搜索 requirement.docx", "src/search.ts"]]);
  assert.deepEqual(ui.views.at(-1), { busy: false, error: "" });
  assert.equal(appendPickedPaths(" docs/search.md\nsrc/search.ts\n", ["src/search.ts", "docs/搜索 requirement.docx"]),
    "docs/search.md\nsrc/search.ts\ndocs/搜索 requirement.docx");
});

test("cancellation and a visible selection failure preserve existing form content without retrying", async () => {
  const cancelled = harness(async () => null);
  await cancelled.pick();
  assert.deepEqual(cancelled.accepted, []);
  assert.deepEqual(cancelled.views.at(-1), { busy: false, error: "" });
  const rejected = harness(async () => { throw "PICKER_OUTSIDE_WORKSPACE"; });
  await rejected.pick();
  assert.deepEqual(rejected.accepted, []);
  assert.match(rejected.views.at(-1).error, /当前作者工作区内/);
  assert.equal(rejected.views.at(-1).busy, false);
  assert.equal(rejected.requests.length, 1);
});

test("offline, workspace and root changes discard late native selections", async () => {
  for (const change of [{ enabled: false }, { scope: "workspace-b\n/project-a" }, { scope: "workspace-a\n/new-root" }]) {
    const pending = deferred();
    const ui = harness(async () => pending.promise);
    const action = ui.pick();
    ui.select(change); ui.controller.invalidate();
    pending.resolve(["docs/old-workspace.md"]);
    await action;
    assert.deepEqual(ui.accepted, []);
    assert.deepEqual(ui.views.at(-1), { busy: false, error: "" });
    assert.equal(ui.requests.length, 1);
  }
});

test("a repeated click cannot open a second picker and malformed responses do not replace the form", async () => {
  const pending = deferred();
  const ui = harness(async () => pending.promise);
  const first = ui.pick();
  await ui.pick();
  assert.equal(ui.requests.length, 1);
  pending.resolve(null); await first;
  for (const result of [undefined, {}, [], [""], ["path\nwith-newline"], new Array(257).fill("a")]) {
    const invalid = harness(async () => result);
    await invalid.pick();
    assert.deepEqual(invalid.accepted, []);
    assert.ok(invalid.views.at(-1).error);
  }
});

test("the browser and disabled controls never invoke native APIs or invent a file path", async (t) => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "window");
  Object.defineProperty(globalThis, "window", { configurable: true, value: {}, writable: true });
  t.after(() => { if (previous) Object.defineProperty(globalThis, "window", previous); else delete globalThis.window; });
  assert.equal(nativePickerAvailable(), false);
  assert.equal(renderToStaticMarkup(createElement(PathPicker, { mode: "document", root: "/workspace", scope: "w", enabled: true, onPick() {} }, "添加附件")), "");
  const web = harness(async () => assert.fail("browser invoked native picker"), () => false);
  await web.pick(); assert.equal(web.requests.length, 0);
  const disabled = harness(async () => assert.fail("disabled picker invoked"));
  disabled.select({ enabled: false }); await disabled.pick(); assert.equal(disabled.requests.length, 0);
  globalThis.window = { __TAURI_INTERNALS__: {} };
  assert.equal(nativePickerAvailable(), true);
  const html = renderToStaticMarkup(createElement(PathPicker, { mode: "document", root: "/workspace", scope: "w", enabled: true, onPick() {} }, "添加附件"));
  assert.match(html, /button type="button"/);
  assert.match(html, /添加附件/);
  assert.doesNotMatch(html, /type="file"|fakepath/);
});

test("only the restricted picker command is allowed; the plugin's generic filesystem/dialog permissions stay closed", async () => {
  const capabilities = JSON.parse(await readFile(resolve("src-tauri/capabilities/main.json"), "utf8"));
  assert.ok(capabilities.permissions.includes("allow-studio-pick"));
  assert.equal(capabilities.permissions.some((permission) => /^(?:dialog|fs):/.test(permission)), false);
  assert.deepEqual(capabilities.windows, ["main"]);
  const app = await readFile(resolve("src/App.tsx"), "utf8");
  const cases = await readFile(resolve("src/features/Cases.tsx"), "utf8");
  assert.match(app, /workspaceRoot=\{activeWorkspace\?\.root \?\? ""\}/);
  assert.match(cases, /<Verification workspace=\{workspace\} workspaceRoot=\{workspaceRoot\}/);
  assert.match(cases, /<PathPicker mode="author" root=\{workspaceRoot\}/);
});
