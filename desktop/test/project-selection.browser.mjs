// Real React + production bridge over HTTP; the isolated RPC fixture owns no devices.
import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
let browser,
  server,
  directory,
  origin,
  requests = [],
  requireProject = false,
  revision = 1;
before(async () => {
  if (!process.env.VILOX_PLAYWRIGHT_MODULE)
    throw Error("VILOX_PLAYWRIGHT_MODULE is required");
  const { chromium } = await import(
    pathToFileURL(process.env.VILOX_PLAYWRIGHT_MODULE).href
  );
  directory = await mkdtemp(join(tmpdir(), "vilox-project-http-"));
  await build({
    stdin: {
      contents: `import React,{useState} from 'react';import {createRoot} from 'react-dom/client';
    import {CaseEditor} from './src/features/Cases';import {RunForm} from './src/features/Forms';import {call} from './src/bridge';import './src/style.css';
    const device={deviceId:'device',platform:'android',kind:'simulator',model:'Fixture phone',connected:true,readiness:{program:{status:'ready'}},control:{status:'connected'},capabilities:{},epoch:'1'};
    function App(){const [workspace,setWorkspace]=useState('A'),[error,setError]=useState('');
      const perform=async fn=>{setError('');try{return await fn();}catch(e){setError(e.message);}};
      const draft={caseId:'shared',workspaceId:workspace,revision:1,title:'Shared source',sourceKind:'typescript',source:"import {test} from '@vilox/test';test('source',{requires:{}},async()=>{});",mockScopes:{},draft:true};
      return <main><label>工作区<select aria-label="测试工作区" value={workspace} onChange={e=>setWorkspace(e.target.value)}><option>A</option><option>B</option></select></label>
        {error&&<p role="alert">{error}</p>}<CaseEditor key={workspace} workspace={workspace} workspaceRoot="/fixture" devices={[device]} drafts={[draft]} versions={[]} sessions={[]} online perform={perform} asOf="1" openRun={()=>{}} openReport={()=>{}}/>
        <details><summary>冻结 definition 运行</summary><RunForm key={workspace} workspace={workspace} online perform={perform} deviceApps={{}} initialDefinition='frozen-A' devices={[device]} versions={[{caseId:'fixed',version:1,title:'Fixed project',definitionHash:'frozen-A'}]} sessions={[]} onStarted={()=>{}}/></details></main>;
    }createRoot(document.getElementById('root')).render(<App/>);`,
      resolveDir: resolve("."),
      loader: "tsx",
    },
    outfile: join(directory, "app.js"),
    bundle: true,
    format: "esm",
    platform: "browser",
    define: { "import.meta.env.DEV": "false" },
  });
  server = createServer(async (req, res) => {
    try {
      if (req.url === "/__vilox/rpc") {
        const chunks = [];
        for await (const chunk of req) chunks.push(chunk);
        const request = JSON.parse(Buffer.concat(chunks).toString());
        requests.push(request);
        const { method, workspaceId, params } = request;
        let result;
        if (method === "workspace.files") result = { path: "", entries: [] };
        else if (method === "case.collect") {
          if (requireProject && !params.project)
            throw Error("PROJECT_SELECTION_REQUIRED");
          result = {
            definitionHash: "collected-" + (params.project ?? "default"),
            manifest: [],
            config: {
              selectedProject: params.project
                ? { name: params.project, platform: "android" }
                : undefined,
            },
          };
        } else if (method === "case.save")
          result = {
            ...params,
            caseId: "shared",
            workspaceId,
            revision: ++revision,
            draft: true,
          };
        else if (method === "case.freeze") {
          if (params.collectionId && Object.hasOwn(params, "project"))
            throw Error("FROZEN_PROJECT_CANNOT_BE_OVERRIDDEN");
          result = {
            caseId: "shared",
            version: 1,
            definitionHash: params.collectionId ?? "frozen-draft",
          };
        } else if (
          method === "case.tryDraft" ||
          method === "case.qualify" ||
          method === "run.start"
        )
          result = { ...params, runId: "fixture-run", workspaceId };
        else if (
          method === "verification.submit" ||
          method === "verification.status"
        )
          result = {
            verificationId: "verification_" + "a".repeat(32),
            workspaceId,
            state: "draft",
          };
        else throw Error("UNEXPECTED_RPC:" + method);
        res.setHeader("content-type", "application/json");
        res.end(JSON.stringify({ result }));
        return;
      }
      const asset =
        req.url === "/app.js"
          ? "app.js"
          : req.url === "/app.css"
            ? "app.css"
            : undefined;
      res.setHeader(
        "content-type",
        asset?.endsWith("js")
          ? "application/javascript"
          : asset
            ? "text/css"
            : "text/html",
      );
      res.end(
        asset
          ? await readFile(join(directory, asset))
          : '<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="/app.css"><div id="root"></div><script type="module" src="/app.js"></script>',
      );
    } catch (error) {
      res.setHeader("content-type", "application/json");
      res.end(
        JSON.stringify({
          error: { code: error.message, message: error.message },
        }),
      );
    }
  });
  await new Promise((done) => server.listen(0, "127.0.0.1", done));
  origin = "http://127.0.0.1:" + server.address().port;
  browser = await chromium.launch({ channel: "chrome", headless: true });
});
after(async () => {
  await browser?.close();
  await new Promise((done) => server?.close(done) ?? done());
  if (directory) await rm(directory, { recursive: true });
});
async function view() {
  requests = [];
  revision = 1;
  requireProject = false;
  const context = await browser.newContext({
    viewport: { width: 1440, height: 1000 },
  });
  const page = await context.newPage();
  await page.goto(origin);
  await page.getByRole("textbox", { name: "Vilox 项目名" }).waitFor();
  return { page, close: () => context.close() };
}
async function confirm(page, label) {
  const dialog = page.getByRole("dialog");
  if (label !== "冻结") await dialog.getByRole("checkbox").check();
  await dialog
    .getByRole("button", { name: new RegExp("^" + label + " r") })
    .click();
  await dialog.waitFor({ state: "detached" });
}
test("HTTP source project reaches draft trial, qualification, freeze and goal generation without persisting on the draft", async () => {
  const ui = await view(),
    { page } = ui;
  try {
    await page
      .getByRole("button", { name: "Shared source", exact: false })
      .click();
    await page
      .getByRole("textbox", { name: "Vilox 项目名" })
      .fill("android-debug");
    await page
      .getByRole("button", { name: "在设备上试跑草稿", exact: true })
      .click();
    await confirm(page, "试跑");
    await page
      .getByRole("button", { name: "验证无需模型复跑", exact: true })
      .click();
    await confirm(page, "验证");
    await page
      .getByRole("button", { name: "冻结为新版本", exact: true })
      .click();
    await confirm(page, "冻结");
    await page
      .locator("summary")
      .filter({ hasText: /^智能验证/ })
      .click();
    const form = page
      .locator("form")
      .filter({
        has: page.getByRole("button", { name: "提交智能验证", exact: true }),
      });
    await form
      .locator('textarea[name="goal"]')
      .fill("create project-specific draft");
    await form.locator('select[name="execute"]').selectOption("draft");
    await form
      .getByRole("button", { name: "提交智能验证", exact: true })
      .click();
    await page
      .getByRole("status")
      .filter({ hasText: "verification_" + "a".repeat(32) })
      .waitFor();
    for (const method of [
      "case.tryDraft",
      "case.qualify",
      "case.freeze",
      "verification.submit",
    ]) {
      const wire = requests.find((item) => item.method === method);
      assert.ok(wire, method);
      assert.equal(wire.params.project, "android-debug");
    }
    for (const wire of requests.filter((item) => item.method === "case.save"))
      assert.equal(Object.hasOwn(wire.params, "project"), false);
    assert.equal(
      requests.some((item) => item.method.startsWith("recording.")),
      false,
    );
  } finally {
    await ui.close();
  }
});
test("HTTP collection keeps its selected identity while live project and workspace selections change", async () => {
  const ui = await view(),
    { page } = ui;
  try {
    await page
      .getByRole("textbox", { name: "Vilox 项目名" })
      .fill("android-debug");
    await page.getByRole("button", { name: "项目文件", exact: true }).click();
    await page.locator('textarea[name="entries"]').fill("tests/home.vilox.ts");
    await page
      .getByRole("button", { name: "收集 TypeScript 用例", exact: true })
      .click();
    await page.getByText("collected-android-debug", { exact: true }).waitFor();
    await page
      .getByRole("textbox", { name: "Vilox 项目名" })
      .fill("ios-release");
    await page.screenshot({
      path: resolve("../.checks/studio/studio-project-selection.png"),
      fullPage: true,
    });
    await Promise.all([
      page.waitForResponse(
        (response) =>
          response.url().endsWith("/__vilox/rpc") &&
          response.request().postDataJSON().method === "case.freeze",
      ),
      page.getByRole("button", { name: "冻结此项目收集", exact: true }).click(),
    ]);
    assert.equal(
      requests.find((item) => item.method === "case.collect").params.project,
      "android-debug",
    );
    assert.deepEqual(
      requests.find((item) => item.method === "case.freeze").params,
      { collectionId: "collected-android-debug" },
    );
    await page.getByRole("combobox", { name: "测试工作区" }).selectOption("B");
    assert.equal(
      await page.getByRole("textbox", { name: "Vilox 项目名" }).inputValue(),
      "",
    );
    await page.getByRole("combobox", { name: "测试工作区" }).selectOption("A");
    assert.equal(
      await page.getByRole("textbox", { name: "Vilox 项目名" }).inputValue(),
      "",
    );
    await page
      .locator("summary")
      .filter({ hasText: /^冻结 definition 运行$/ })
      .click();
    const form = page
      .locator("form")
      .filter({ has: page.locator('select[name="definition"]') });
    await form.getByRole("checkbox").first().check();
    await Promise.all([
      page.waitForResponse(
        (response) =>
          response.url().endsWith("/__vilox/rpc") &&
          response.request().postDataJSON().method === "run.start",
      ),
      form.getByRole("button", { name: "发起回归", exact: true }).click(),
    ]);
    assert.equal(
      Object.hasOwn(
        requests.find((item) => item.method === "run.start").params,
        "project",
      ),
      false,
    );
  } finally {
    await ui.close();
  }
});
test("HTTP missing project errors stay visible and ordinary workspaces may omit project", async () => {
  const ui = await view(),
    { page } = ui;
  try {
    await page.getByRole("button", { name: "项目文件", exact: true }).click();
    await page.locator('textarea[name="entries"]').fill("tests/home.vilox.ts");
    requireProject = true;
    await page
      .getByRole("button", { name: "收集 TypeScript 用例", exact: true })
      .click();
    await page
      .getByRole("alert")
      .filter({ hasText: "PROJECT_SELECTION_REQUIRED" })
      .waitFor();
    assert.equal(
      Object.hasOwn(
        requests.find((item) => item.method === "case.collect").params,
        "project",
      ),
      false,
    );
    requireProject = false;
    await page
      .getByRole("button", { name: "收集 TypeScript 用例", exact: true })
      .click();
    await page.getByText("collected-default", { exact: true }).waitFor();
  } finally {
    await ui.close();
  }
});
