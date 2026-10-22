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
let temporary, WorkspaceForm;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-workspace-picker-"));
  const output = join(temporary, "workspace.mjs");
  await build({ entryPoints: [resolve("src/features/Forms.tsx")], outfile: output, bundle: true, format: "esm", platform: "node",
    plugins: [{ name: "shared-react", setup(builder) {
      builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true }));
    } }] });
  ({ WorkspaceForm } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });

test("Mac offers a non-submitting project directory button; the browser keeps an explicit Engine path", (t) => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "window");
  Object.defineProperty(globalThis, "window", { configurable: true, value: {}, writable: true });
  t.after(() => { if (previous) Object.defineProperty(globalThis, "window", previous); else delete globalThis.window; });
  const render = () => renderToStaticMarkup(createElement(WorkspaceForm, { submit() { assert.fail("render must not create a workspace"); } }));
  const browser = render();
  assert.match(browser, /name="root"/);
  assert.match(browser, /Engine 所在电脑项目的绝对路径/);
  assert.match(browser, /不会上传或复制文件/);
  assert.doesNotMatch(browser, /选择项目目录|type="file"|fakepath/);
  globalThis.window = { __TAURI_INTERNALS__: {} };
  const native = render();
  assert.match(native, /<button type="button">选择项目目录<\/button>/);
});
