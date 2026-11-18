// Real React + Chromium regression. Supply the existing Playwright runtime via
// VILOX_PLAYWRIGHT_MODULE; this adds no product or test dependency to the project.
import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { mkdtemp, readFile, rm, mkdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
let browser, server, temporary, origin;
before(async () => {
  if (!process.env.VILOX_PLAYWRIGHT_MODULE)
    throw new Error(
      "VILOX_PLAYWRIGHT_MODULE must point to the installed Playwright index.mjs",
    );
  const { chromium } = await import(
    pathToFileURL(process.env.VILOX_PLAYWRIGHT_MODULE).href
  );
  temporary = await mkdtemp(join(tmpdir(), "vilox-studio-react-"));
  await build({
    stdin: {
      contents: `import React from 'react'; import {createRoot} from 'react-dom/client';
    import {App} from './src/App'; import {SCHEMA_HASH} from './src/generated/protocol'; import './src/style.css';
    window.__schema=SCHEMA_HASH; createRoot(document.getElementById('root')).render(React.createElement(App));`,
      resolveDir: process.cwd(),
      loader: "tsx",
    },
    outfile: join(temporary, "app.js"),
    bundle: true,
    format: "esm",
    platform: "browser",
    define: { "import.meta.env.DEV": "false" },
    plugins: [
      {
        name: "studio-fixture-transport",
        setup(builder) {
          builder.onResolve({ filter: /(?:^|\/)bridge$/ }, () => ({
            path: "transport",
            namespace: "studio-fixture",
          }));
          builder.onLoad({ filter: /.*/, namespace: "studio-fixture" }, () => ({
            contents: `
        export const call=(...args)=>window.fixture.call(...args);
        export const subscribe=(...args)=>window.fixture.subscribe(...args);
        export const startEngine=async()=>{throw new Error('Engine start is not part of this test');};
        export {StudioError,requestResultUnconfirmed,readOriginalRequest} from ${JSON.stringify(resolve("src/bridge.ts"))};
        export const requestReference=(method,workspaceId)=>({method,workspaceId,requestId:crypto.randomUUID()});
        `,
          }));
        },
      },
    ],
  });
  server = createServer(async (req, res) => {
    if (req.url === "/vilox-icon.png") {
      res.setHeader("Content-Type", "image/png");
      res.end(await readFile(resolve("public/vilox-icon.png")));
      return;
    }
    const path =
      req.url === "/app.js"
        ? "app.js"
        : req.url === "/app.css"
          ? "app.css"
          : "";
    res.setHeader(
      "Content-Type",
      path.endsWith("js")
        ? "application/javascript"
        : path.endsWith("css")
          ? "text/css"
          : "text/html",
    );
    res.end(
      path
        ? await readFile(join(temporary, path))
        : '<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><link rel="stylesheet" href="/app.css"><div id="root"></div><script type="module" src="/app.js"></script></html>',
    );
  });
  await new Promise((done) => server.listen(0, "127.0.0.1", done));
  origin = `http://127.0.0.1:${server.address().port}`;
  browser = await chromium.launch({ channel: "chrome", headless: true });
});
after(async () => {
  await browser?.close();
  await new Promise((done) => server?.close(done) ?? done());
  if (temporary) await rm(temporary, { recursive: true });
});

function fixture() {
  localStorage.setItem("vilox:selected-workspace", "A");
  const now = "2026-10-31T12:00:00Z";
  const runtime = {
    calls: [],
    pending: [],
    holds: [],
    subscriptions: [],
    aliases: { A: "A · 测试手机", B: "B · 测试手机" },
    revisions: { A: "1", B: "1" },
    runs: { A: [], B: [] },
  };
  const device = (workspace) => ({
    deviceId: workspace + "-phone",
    platformIdentityRef: workspace + "-platform",
    alias: runtime.aliases[workspace],
    platform: "android",
    epoch: "1",
    fenced: false,
    kind: "simulator",
    readiness: { program: { status: "ready" } },
    capabilities: Object.fromEntries(
      ["observe", "tap", "type", "key", "swipe", "gesture", "act"].map((op) => [
        op,
        { status: "available" },
      ]),
    ),
    control: { status: "connected", sessionId: workspace + "-session" },
    sessionId: workspace + "-session",
    ...(runtime.manual ? { holdId: workspace + "-hold" } : {}),
    ...(runtime.devicePatch ?? {}),
  });
  runtime.run = (workspace, runId, sealed = true) => ({
    workspaceId: workspace,
    runId,
    definitionHash: workspace + "-definition",
    kind: "regression",
    deviceIds: [workspace + "-phone"],
    attemptIds: [],
    lifecycle: sealed ? "finished" : "running",
    createdAt: now,
    ...(sealed
      ? {
          sealedAt: now,
          verdict: { headline: "pass", reasons: [], flags: [], exitCode: 0 },
          cleanup: [
            {
              resourceId: "control",
              kind: "device",
              ownerScope: "run",
              ownerId: runId,
              critical: true,
              requiredForVerdict: true,
              status: "closed",
            },
          ],
        }
      : {}),
  });
  runtime.runs.A = [runtime.run("A", "A-current"), runtime.run("A", "A-older")];
  runtime.runs.B = [runtime.run("B", "B-current")];
  async function report(workspace, runId) {
    const run = runtime.run(workspace, runId),
      value = {
        version: "1.0.0",
        workspaceId: workspace,
        run,
        attempts: [],
        devices: [device(workspace)],
        matrix: [
          {
            title: "报告 " + runId,
            testId: runId,
            deviceId: workspace + "-phone",
            status: "finished",
            applicable: true,
            verdict: run.verdict,
          },
        ],
        nativeScope: { workspaceId: workspace, runId, holds: [] },
        nativeInputs: [],
        nativeInputOrigins: [],
        retryLinks: [],
        sealedAt: now,
      };
    const bytes = new TextEncoder().encode(JSON.stringify(value)),
      hash = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes));
    return {
      ...value,
      manifestHash: Array.from(hash, (byte) =>
        byte.toString(16).padStart(2, "0"),
      ).join(""),
      sealedPayloadBase64: btoa(String.fromCharCode(...bytes)),
    };
  }
  function snapshot(workspace, params) {
    const revision = runtime.revisions[workspace],
      collections = {
        runs: runtime.runs[workspace],
        drafts: [],
        versions: [
          {
            workspaceId: workspace,
            caseId: workspace + "-case",
            version: 1,
            title: workspace === "A" ? "登录后的首页" : "设置页检查",
            draft: false,
            sourceKind: "typescript",
            definitionHash: workspace + "-definition",
            frozenAt: now,
          },
        ],
        sessions: [],
      };
    const revisions = Object.fromEntries(
      Object.keys(collections).map((name) => [name, revision]),
    );
    return {
      schemaHash: window.__schema,
      asOf: revision,
      workspaces: ["A", "B"].map((workspaceId) => ({
        workspaceId,
        name: workspaceId + " 工作区",
        root: "/project/" + workspaceId,
        apps: {},
      })),
      devices: [device(workspace)],
      preparations: [],
      manualHolds: runtime.manual
        ? [
            {
              holdId: workspace + "-hold",
              workspaceId: workspace,
              deviceId: workspace + "-phone",
              ownerKind: "manual",
              ownerId: "current-principal",
              epoch: "1",
              state: "active",
            },
          ]
        : [],
      candidates: [],
      revisions,
      pages: Object.fromEntries(
        (params.collections ?? Object.keys(collections)).map((collection) => [
          collection,
          {
            collection,
            revision,
            asOf: revision,
            unchanged: params.knownRevisions?.[collection] === revision,
            ...(params.knownRevisions?.[collection] === revision
              ? {}
              : {
                  items:
                    runtime.paginate && collection === "runs"
                      ? collections.runs.slice(0, 1)
                      : collections[collection],
                  ...(runtime.paginate && collection === "runs"
                    ? { nextCursor: revision + "-next" }
                    : {}),
                }),
          },
        ]),
      ),
    };
  }
  runtime.defer = (method, workspace) =>
    runtime.holds.push({ method, workspace });
  runtime.release = (index, error = "") => {
    const item = runtime.pending[index];
    if (!item) throw new Error("missing deferred request");
    error ? item.reject(new Error(error)) : item.resolve(item.value);
  };
  runtime.emit = (kind) => {
    for (const subscription of runtime.subscriptions)
      if (!subscription.closed)
        subscription.changed({ kind, seq: String(Date.now()), data: {} });
  };
  runtime.disconnect = () => {
    for (const subscription of runtime.subscriptions)
      if (!subscription.closed) subscription.offline();
  };
  runtime.subscribe = async (workspace, changed, offline) => {
    const item = { workspace, changed, offline, closed: false };
    runtime.subscriptions.push(item);
    return () => {
      item.closed = true;
    };
  };
  runtime.call = async (method, workspace, params = {}) => {
    runtime.calls.push({ method, workspace, params });
    let value;
    if (method === "studio.snapshot") value = snapshot(workspace, params);
    else if (method === "studio.page")
      value = {
        collection: params.collection,
        revision: runtime.revisions[workspace],
        asOf: runtime.revisions[workspace],
        unchanged: false,
        items: runtime.runs[workspace].slice(1),
      };
    else if (method === "run.start") {
      value = runtime.run(workspace, workspace + "-started", false);
      runtime.runs[workspace] = [value, ...runtime.runs[workspace]];
      runtime.revisions[workspace] = String(
        Number(runtime.revisions[workspace]) + 1,
      );
    } else if (method === "run.details")
      value = {
        run: runtime.runs[workspace].find((run) => run.runId === params.runId),
        attempts: [],
        goals: [],
        matrix: [],
        deviceRecoveryTargets: [],
      };
    else if (method === "run.cancel") value = { requested: true };
    else if (method === "report.get")
      value = await report(workspace, params.runId);
    else if (method === "report.open")
      value = {
        leaseId: "lease-" + params.runId,
        runId: params.runId,
        workspaceId: workspace,
        expiresAt: new Date(Date.now() + 600000).toISOString(),
      };
    else if (method === "report.close") value = { closed: true };
    else if (method === "workspace.files")
      value = {
        path: params.path ?? "",
        entries:
          params.path === "tests"
            ? [{ path: "tests/home.vilox.ts", kind: "file", size: "160" }]
            : [
                { path: "tests", kind: "directory", size: "0" },
                { path: "vilox.config.json", kind: "file", size: "2" },
              ],
      };
    else if (method === "workspace.fileRead")
      value = {
        path: params.path,
        hash: "a".repeat(64),
        source: `import {test} from '@vilox/test';\ntest('${workspace} home', {requires:{}}, async context=>{await context.app.launch();});\n`,
      };
    else if (method === "case.collect")
      value = {
        definitionHash: workspace + "-collected",
        manifest: [{ testId: "home", title: workspace + " home" }],
      };
    else if (method === "case.freeze")
      value = {
        caseId: "collected",
        version: 1,
        definitionHash: params.collectionId,
      };
    else if (method === "debug.status") {
      if (!runtime.checkpoints)
        runtime.checkpoints = ["first", "other"].map((id) => ({
          runId: params.runId,
          attemptId: workspace + "-attempt-" + id,
          checkpointId: id,
          operation: "action.native",
          params: { action: "tap", selector: { id: "save" } },
          status: "paused",
          mode: "step",
          createdAt: now,
        }));
      value = {
        runId: params.runId,
        enabled: true,
        checkpoints: structuredClone(runtime.checkpoints),
      };
    } else if (method === "debug.resume") {
      runtime.checkpoints.find(
        (item) => item.checkpointId === params.checkpointId,
      ).status = "released";
      if (runtime.resumeLost) throw new Error("放行响应丢失");
      value = { ...params, resumed: true };
    } else if (method === "request.status")
      value = {
        status: "complete",
        result: {
          result:
            params.method === "device.app.sdk.call"
              ? runtime.sdkResult
              : { resumed: true },
        },
        createdAt: now,
        resubmissionExpired: false,
      };
    else if (method === "plugin.deviceBridges")
      value = [
        {
          pluginId: "fixture.sdk",
          pluginVersion: "2.0.1",
          bridgeId: "actual",
          title: "Installed fixture SDK",
          devicePort: 19820,
          enabled: true,
        },
      ];
    else if (method === "device.app.sdk.connect")
      value = {
        sdkSessionId: "actual-sdk",
        streamId: "actual-stream",
        ...params.request,
        app: params.app,
        manifestHash: "pinned-manifest",
        deviceId: workspace + "-phone",
        holdId: params.holdId,
        nativeSessionId: workspace + "-session",
        epoch: "1",
        state: "ready",
        identity: { deviceId: "opaque-sdk-identity" },
        tools: [
          {
            id: "set",
            title: "Set actual value",
            description: "Actual discovered tool",
            parameters: { type: "object", required: ["value"] },
            effect: "write",
          },
        ],
      };
    else if (method === "device.app.sdk.call") {
      value = runtime.sdkResult = {
        sdkSessionId: "actual-sdk",
        effect: "write",
        dispatched: true,
        settlement: runtime.sdkLost ? "unknown" : "completed",
        input: {
          inputId: params.request.inputId,
          settlement: runtime.sdkLost ? "interrupted" : "settled_ok",
          certaintyMode: "app_sdk",
        },
      };
      if (runtime.sdkLost) throw Error("SDK reply lost");
    } else if (method === "device.app.sdk.close") value = { closed: true };
    else if (method === "manual.renew") value = { renewed: true };
    else if (method === "manual.observe" || method === "manual.wait") {
      const seq = String(
        runtime.calls.filter(
          (item) =>
            item.method === "manual.observe" || item.method === "manual.wait",
        ).length,
      );
      const observation = {
        obsId: "capture:" + seq,
        captureSeq: seq,
        deviceId: workspace + "-phone",
        epoch: "1",
        appContext: "lab.app",
        viewport: { physicalSize: [400, 800] },
        studioStart: now,
        studioEnd: now,
        afterSettled: true,
        studioInstanceId: "studio",
        inputStateHash: "same-state",
        sessionId: workspace + "-session",
        origin: { holdId: workspace + "-hold", connectionHash: "connection" },
        treeComplete: !runtime.partialTree,
        projection: "combined",
        screenshotRef: "screen",
        tree: [
          {
            nodeId: "button:" + seq,
            id: "save",
            text: "保存",
            class: "Button",
            role: "button",
            enabled: true,
            clickable: true,
            visible: true,
            bounds: [20, 100, 380, 200],
            children: [],
          },
          ...(runtime.ambiguous
            ? [
                {
                  nodeId: "other:" + seq,
                  id: "save",
                  text: "保存",
                  class: "Button",
                  role: "button",
                  enabled: true,
                  clickable: true,
                  visible: true,
                  bounds: [20, 300, 380, 400],
                  children: [],
                },
              ]
            : []),
        ],
      };
      value =
        method === "manual.wait"
          ? {
              status: runtime.waitStatus ?? "matched",
              observation,
              observationRefs: [],
              evidenceRefs: [],
            }
          : observation;
    } else if (method === "evidence.read")
      value =
        params.evidenceId === "trace-tree"
          ? {
              item: {
                evidenceId: "trace-tree",
                workspaceId: workspace,
                kind: "act_tree_diff",
                hash: runtime.badTraceHash ? "foreign-hash" : "hash",
                size: "20",
                truncated: false,
                captureSeq: "actual-42",
                afterInput: "trace-input",
                createdAt: now,
                availability: "available",
                appContext: "lab.app",
              },
              base64: btoa(
                String.fromCharCode(
                  ...new TextEncoder().encode(
                    JSON.stringify({
                      changed: [{ id: "save", text: "已保存" }],
                    }),
                  ),
                ),
              ),
            }
          : {
              base64:
                "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=",
            };
    else if (method === "run.trace") {
      const input = {
        inputId: "trace-input",
        holdId: "trace-hold",
        ownerId: params.runId,
        deviceId: workspace + "-phone",
        epoch: "1",
        sessionId: workspace + "-session",
        operation: "act",
        settlement: "settled_ok",
        payloadHash: "payload",
        requestedAt: now,
        attemptId: params.attemptId,
      };
      value = {
        runId: params.runId,
        ...(params.attemptId ? { attemptId: params.attemptId } : {}),
        events: [{ seq: "41", workspaceId: workspace, kind: "input.planned", subjectId: "trace-input", data: { settlement: "planned" }, at: now }],
        entries: [
          {
            input,
            evidence: [
              {
                evidenceId: "trace-tree",
                workspaceId: workspace,
                kind: "act_tree_diff",
                hash: "hash",
                size: "20",
                truncated: false,
                captureSeq: "actual-42",
                afterInput: "trace-input",
                createdAt: now,
                availability: "available",
              },
            ],
          },
        ],
        asOf: "42",
      };
    } else if (method === "recording.start")
      value = runtime.recording = {
        recordingId: "recording-original",
        workspaceId: workspace,
        deviceId: workspace + "-phone",
        holdId: workspace + "-hold",
        epoch: "1",
        sessionId: workspace + "-session",
        state: "recording",
        source: "Engine recording",
        steps: [],
      };
    else if (method === "recording.input") {
      const step = {
        operationId: params.operationId,
        operation: params.operation,
        params: params.params,
      };
      const requires = JSON.stringify({ [params.operationId]: "ui" });
      runtime.recording = {
        ...runtime.recording,
        steps: [...runtime.recording.steps, step],
        source: `import {test,expect} from '@vilox/test';\ntest('Recorded',{requires:${requires}},async context=>{await expect(context.ui.locator({"id":"save"}),${JSON.stringify(params.operationId)}).toHaveText("保存");});`,
      };
      value = {
        recording: runtime.recording,
        ...(params.operation === "assert"
          ? {
              assertion: {
                status: "matched",
                observationRefs: [],
                evidenceRefs: [],
              },
            }
          : { input: { settlement: "settled_ok" } }),
      };
    } else if (method === "recording.status") value = runtime.recording;
    else if (method === "recording.stop")
      value = runtime.recording = {
        ...runtime.recording,
        state: "stopped",
        draft: { caseId: "recorded-case", revision: 1 },
      };
    else if (method === "case.save")
      value = {
        caseId: params.caseId ?? "recorded-case",
        workspaceId: workspace,
        title: params.title,
        sourceKind: "typescript",
        source: params.source,
        draft: true,
        revision: (params.expectedRevision ?? 0) + 1,
        updatedAt: now,
      };
    else if (method === "input.reconcile")
      value = {
        inputId: params.inputId,
        actionId: params.inputId,
        deviceId: workspace + "-phone",
        sessionId: workspace + "-session",
        status: "unknown",
        checkedAt: now,
        ...(runtime.reconciliationPatch ?? {}),
      };
    else throw new Error("Unexpected test RPC: " + method);
    const at = runtime.holds.findIndex(
      (hold) => hold.method === method && hold.workspace === workspace,
    );
    if (at >= 0) {
      runtime.holds.splice(at, 1);
      return new Promise((resolve, reject) =>
        runtime.pending.push({ value, resolve, reject, method, workspace }),
      );
    }
    return value;
  };
  window.fixture = runtime;
}
async function view(options = {}) {
  const context = await browser.newContext({
    viewport: { width: 1440, height: 1000 },
    colorScheme: options.dark ? "dark" : "light",
  });
  await context.addInitScript(fixture);
  const page = await context.newPage(),
    errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.goto(origin);
  await page.getByRole("combobox", { name: "工作台用例" }).waitFor();
  await page.waitForFunction(() => window.fixture.subscriptions.length > 0);
  return { page, errors, close: () => context.close() };
}
async function waitFor(page, predicate, argument) {
  await page.waitForFunction(predicate, argument);
}

test("real React Workbench selects the exact frozen version and available device, starts once and shows LiveRun", async () => {
  const ui = await view(),
    { page } = ui;
  try {
    const start = page.getByRole("button", { name: "03 · 开始运行" });
    assert.equal(await start.isDisabled(), true);
    await page
      .getByRole("combobox", { name: "工作台用例" })
      .selectOption("A-definition");
    await page.getByRole("checkbox").check();
    assert.equal(await start.isEnabled(), true);
    await start.click();
    await page.getByText("当前运行 · A-started").waitFor();
    const starts = await page.evaluate(() =>
      window.fixture.calls.filter((call) => call.method === "run.start"),
    );
    assert.equal(starts.length, 1);
    assert.deepEqual(starts[0].params, {
      definitionHash: "A-definition",
      deviceIds: ["A-phone"],
      kind: "regression",
      allowFlaky: false,
      networkSessions: {},
    });
    assert.ok((await page.getByRole("definition").count()) >= 3);
    assert.match(
      await page.locator(".workbench-task-summary").innerText(),
      /尚无结论/,
    );
    assert.match(
      await page.locator(".workbench-task-summary").innerText(),
      /尚无资源关闭结果/,
    );
    await page.keyboard.press("Meta+.");
    await waitFor(page, () =>
      window.fixture.calls.some((call) => call.method === "run.cancel"),
    );
    assert.deepEqual(
      await page.evaluate(() =>
        window.fixture.calls
          .filter((call) => call.method === "run.cancel")
          .map((call) => call.params),
      ),
      [{ runId: "A-started" }],
    );
    await page.evaluate(() => {
      window.fixture.runs.A = [window.fixture.run("A", "A-started")];
      window.fixture.revisions.A = "3";
      window.fixture.emit("run.updated");
    });
    await page
      .locator(".workbench-task-summary")
      .getByRole("button", { name: "打开证据报告" })
      .waitFor();
    await page.keyboard.press("Meta+.");
    assert.equal(
      await page.evaluate(
        () =>
          window.fixture.calls.filter((call) => call.method === "run.cancel")
            .length,
      ),
      1,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("native Trace reads only exact afterInput evidence and refuses a changed proof hash", async () => {
  const ui = await view(),
    { page } = ui;
  try {
    await page
      .getByRole("combobox", { name: "工作台用例" })
      .selectOption("A-definition");
    await page.getByRole("checkbox").check();
    await page.getByRole("button", { name: "03 · 开始运行" }).click();
    const trace = page.getByRole("region", { name: "运行 Trace", exact: true });
    await trace.locator('[data-trace-input="trace-input"]').waitFor();
    await trace.getByRole("button", { name: /act_tree_diff/ }).click();
    await trace
      .getByRole("complementary", { name: "Trace 关联证据" })
      .waitFor();
    assert.match(await trace.innerText(), /已保存/);
    assert.match(await trace.innerText(), /设备日志流尚无正式读取接口/);
    await page.evaluate(() => {
      window.fixture.badTraceHash = true;
    });
    await trace.getByRole("button", { name: /act_tree_diff/ }).click();
    await trace.getByRole("alert").filter({ hasText: "来源不一致" }).waitFor();
    assert.equal(
      await trace
        .getByRole("complementary", { name: "Trace 关联证据" })
        .count(),
      0,
    );
    assert.deepEqual(
      await page.evaluate(() =>
        window.fixture.calls
          .filter((item) => item.method === "evidence.read")
          .map((item) => item.params),
      ),
      [{ evidenceId: "trace-tree" }, { evidenceId: "trace-tree" }],
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("real React A→B→A keeps new live facts and ignores old snapshot success and failure", async () => {
  for (const error of ["", "old A read failed"]) {
    const ui = await view(),
      { page } = ui;
    try {
      await page
        .getByRole("combobox", { name: "工作台用例" })
        .selectOption("A-definition");
      await page.getByRole("checkbox").check();
      await page.evaluate(() => {
        window.fixture.aliases.A = "OLD-A";
        window.fixture.defer("studio.snapshot", "A");
        window.fixture.emit("run.updated");
      });
      await waitFor(page, () => window.fixture.pending.length === 1);
      await page.evaluate(() => {
        window.fixture.aliases.A = "NEW-A";
      });
      await page
        .getByRole("combobox", { name: "选择工作区" })
        .selectOption("B");
      await page.getByText("B · 测试手机", { exact: true }).waitFor();
      await page
        .getByRole("combobox", { name: "选择工作区" })
        .selectOption("A");
      await page.getByText("NEW-A", { exact: true }).waitFor();
      await page.evaluate((error) => window.fixture.release(0, error), error);
      await page.evaluate(
        () =>
          new Promise((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(resolve)),
          ),
      );
      assert.equal(await page.getByText("OLD-A", { exact: true }).count(), 0);
      assert.equal(await page.getByText("NEW-A", { exact: true }).count(), 1);
      assert.equal(
        await page.getByRole("combobox", { name: "工作台用例" }).inputValue(),
        "",
      );
      assert.equal(await page.getByRole("checkbox").isChecked(), false);
      assert.equal(await page.getByRole("alert").count(), 0);
      assert.deepEqual(ui.errors, []);
    } finally {
      await ui.close();
    }
  }
});

test("real React A→B→A ignores an earlier run-start reply and releases only that visit's busy state", async () => {
  for (const error of ["", "old run submission failed"]) {
    const ui = await view(),
      { page } = ui;
    try {
      await page
        .getByRole("combobox", { name: "工作台用例" })
        .selectOption("A-definition");
      await page.getByRole("checkbox").check();
      await page.evaluate(() => window.fixture.defer("run.start", "A"));
      await page.getByRole("button", { name: "03 · 开始运行" }).click();
      await waitFor(page, () => window.fixture.pending.length === 1);
      await page
        .getByRole("combobox", { name: "选择工作区" })
        .selectOption("B");
      await page.getByText("B · 测试手机", { exact: true }).waitFor();
      await page.evaluate(() => {
        window.fixture.runs.A = [window.fixture.run("A", "A-new-visit")];
        window.fixture.revisions.A = "3";
      });
      await page
        .getByRole("combobox", { name: "选择工作区" })
        .selectOption("A");
      await page
        .locator(".workbench-task-summary")
        .getByText(/A-new-visit/)
        .waitFor();
      await page.evaluate((error) => window.fixture.release(0, error), error);
      await page.evaluate(
        () =>
          new Promise((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(resolve)),
          ),
      );
      assert.match(
        await page.locator(".workbench-task-summary").innerText(),
        /A-new-visit/,
      );
      assert.equal(await page.getByText("当前运行 · A-started").count(), 0);
      assert.equal(await page.getByRole("alert").count(), 0);
      await page
        .getByRole("combobox", { name: "工作台用例" })
        .selectOption("A-definition");
      await page.getByRole("checkbox").check();
      assert.equal(
        await page.getByRole("button", { name: "03 · 开始运行" }).isEnabled(),
        true,
      );
      assert.deepEqual(ui.errors, []);
    } finally {
      await ui.close();
    }
  }
});

test("real React report replies from an earlier A visit cannot replace a new A report or publish stale errors", async () => {
  for (const error of ["", "old report failed"]) {
    const ui = await view(),
      { page } = ui;
    try {
      await page.getByRole("button", { name: "运行", exact: true }).click();
      await page.evaluate(() => window.fixture.defer("report.get", "A"));
      await page
        .locator('tr[data-search^="A-older "]')
        .getByRole("button")
        .click();
      await waitFor(page, () => window.fixture.pending.length === 1);
      await page
        .getByRole("combobox", { name: "选择工作区" })
        .selectOption("B");
      await page.locator('tr[data-search^="B-current "]').waitFor();
      await page
        .getByRole("combobox", { name: "选择工作区" })
        .selectOption("A");
      await page
        .locator('tr[data-search^="A-current "]')
        .getByRole("button")
        .click();
      await page.getByText("报告 A-current", { exact: true }).waitFor();
      await page.evaluate((error) => window.fixture.release(0, error), error);
      await page.evaluate(
        () =>
          new Promise((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(resolve)),
          ),
      );
      assert.equal(
        await page.getByText("报告 A-current", { exact: true }).count(),
        1,
      );
      assert.equal(
        await page.getByText("报告 A-older", { exact: true }).count(),
        0,
      );
      assert.equal(await page.getByRole("alert").count(), 0);
      assert.deepEqual(ui.errors, []);
    } finally {
      await ui.close();
    }
  }
});

test("real React newer report wins late old reply, survives history refresh and opens the verified offline cache", async () => {
  const ui = await view(),
    { page } = ui;
  try {
    await page.getByRole("button", { name: "运行", exact: true }).click();
    await page.evaluate(() => window.fixture.defer("report.get", "A"));
    await page
      .locator('tr[data-search^="A-older "]')
      .getByRole("button")
      .click();
    await waitFor(page, () => window.fixture.pending.length === 1);
    await page
      .locator('tr[data-search^="A-current "]')
      .getByRole("button")
      .click();
    await page.getByText("报告 A-current", { exact: true }).waitFor();
    await page.evaluate(() => window.fixture.release(0));
    await page.evaluate(() => {
      window.fixture.revisions.A = "2";
      window.fixture.runs.A = [window.fixture.run("A", "new-history")];
      window.fixture.emit("run.updated");
    });
    await waitFor(
      page,
      () =>
        window.fixture.calls.filter((call) => call.method === "studio.snapshot")
          .length >= 2,
    );
    assert.equal(
      await page.getByText("报告 A-current", { exact: true }).count(),
      1,
    );
    assert.equal(
      await page.getByText("报告 A-older", { exact: true }).count(),
      0,
    );
    await page.evaluate(() => window.fixture.disconnect());
    await page
      .getByText("本机保存的封存版本，仅只读", { exact: false })
      .waitFor();
    await page.getByRole("button", { name: "← 返回运行" }).click();
    await page
      .locator('tr[data-search^="A-current "]')
      .getByRole("button")
      .click();
    await page.getByText("报告 A-current", { exact: true }).waitFor();
    assert.equal(
      await page.evaluate(
        () =>
          window.fixture.calls.filter((call) => call.method === "report.get")
            .length,
      ),
      2,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("real React page appends only the current revision and replaces the changed history chain", async () => {
  const ui = await view(),
    { page } = ui;
  try {
    await page.evaluate(() => {
      window.fixture.paginate = true;
      window.fixture.revisions.A = "2";
      window.fixture.emit("run.updated");
    });
    await page.getByRole("button", { name: "运行", exact: true }).click();
    const more = page.getByRole("button", { name: "加载更多运行" });
    await more.waitFor();
    await more.click();
    await page.locator('tr[data-search^="A-older "]').waitFor();
    assert.match(await page.getByLabel("运行分页").innerText(), /已加载 2 条/);
    await page.evaluate(() => {
      window.fixture.paginate = false;
      window.fixture.revisions.A = "3";
      window.fixture.runs.A = [window.fixture.run("A", "replacement")];
      window.fixture.emit("run.updated");
    });
    await page.locator('tr[data-search^="replacement "]').waitFor();
    assert.equal(await page.locator('tr[data-search^="A-older "]').count(), 0);
    assert.match(await page.getByLabel("运行分页").innerText(), /已加载 1 条/);
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("real React known-input recovery queries the original identity once and never submits a new action", async () => {
  const ui = await view(),
    { page } = ui;
  try {
    await page.evaluate(() => {
      window.fixture.devicePatch = {
        fenced: true,
        activeInputId: "original-input",
      };
      window.fixture.emit("device.control_changed");
    });
    await page
      .getByRole("button", { name: "A · 测试手机 · 查看处理要求" })
      .click();
    await page.getByRole("button", { name: "读取原操作状态" }).click();
    await page
      .getByText("原操作结果仍未确认，未重放输入。", { exact: true })
      .first()
      .waitFor();
    const calls = await page.evaluate(() => window.fixture.calls);
    assert.deepEqual(
      calls
        .filter((call) => call.method === "input.reconcile")
        .map((call) => call.params),
      [{ inputId: "original-input", waitMs: 0 }],
    );
    assert.equal(
      calls.some((call) =>
        ["manual.input", "run.start", "device.resetExecution"].includes(
          call.method,
        ),
      ),
      false,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("real React recovery separates a confirmed effect from missing captured evidence", async () => {
  const ui = await view(),
    { page } = ui;
  try {
    await page.evaluate(() => {
      window.fixture.devicePatch = {
        fenced: true,
        activeInputId: "original-input",
      };
      window.fixture.reconciliationPatch = {
        status: "resolved",
        evidenceFailure: "ACT_EVIDENCE_FAILED",
        result: {
          actionId: "original-input",
          sessionId: "A-session",
          effect: "applied",
          timing: { resolveMs: 1, waitMs: 1, actMs: 1, verifyMs: 0 },
        },
      };
      window.fixture.emit("device.control_changed");
    });
    await page
      .getByRole("button", { name: "A · 测试手机 · 查看处理要求" })
      .click();
    await page.getByRole("button", { name: "读取原操作状态" }).click();
    await page
      .getByText(
        "原操作效果已确认，但截图或差异证据未保存；请核对更新后的设备状态。",
        { exact: true },
      )
      .first()
      .waitFor();
    assert.equal(
      await page
        .getByText("已取得原操作的确定结果；请核对更新后的设备状态。", {
          exact: true,
        })
        .count(),
      0,
    );
    const calls = await page.evaluate(() => window.fixture.calls);
    assert.equal(
      calls.filter((call) => call.method === "input.reconcile").length,
      1,
    );
    assert.equal(
      calls.some((call) =>
        ["manual.input", "run.start", "device.resetExecution"].includes(
          call.method,
        ),
      ),
      false,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("device wall opens a readonly inspector, copies only proven selectors and records a verified assertion as TypeScript", async () => {
  const ui = await view(),
    { page } = ui;
  try {
    await page.evaluate(() => {
      window.fixture.manual = true;
      window.fixture.emit("device.changed");
    });
    await page.getByRole("button", { name: "设备", exact: true }).click();
    await page.getByTestId("device-wall").waitFor();
    await page.getByRole("button", { name: "检查元素", exact: true }).click();
    assert.equal(
      await page.evaluate(
        () =>
          window.fixture.calls.filter((item) =>
            item.method.startsWith("manual."),
          ).length,
      ),
      0,
      "opening inspector cannot adopt or renew the CLI's hold",
    );
    await page.getByRole("button", { name: "更新画面", exact: true }).click();
    await page.locator("[data-testid=inspector-overlay] rect").click();
    await page.getByTestId("inspector-selection").waitFor();
    assert.ok(
      await page.getByText("当前完整树内唯一", { exact: true }).count(),
    );
    await page
      .context()
      .grantPermissions(["clipboard-read", "clipboard-write"]);
    await page
      .getByRole("button", { name: "复制 TypeScript", exact: true })
      .first()
      .click();
    assert.equal(
      await page.evaluate(() => navigator.clipboard.readText()),
      'context.ui.locator({"id":"save"})',
    );
    assert.equal(
      await page.evaluate(
        () =>
          window.fixture.calls.filter((item) =>
            ["manual.input", "manual.action"].includes(item.method),
          ).length,
      ),
      0,
      "element selection cannot input the device",
    );
    await page
      .getByRole("tab", { name: "录制到 TypeScript", exact: true })
      .click();
    await page.getByRole("button", { name: "● 录制操作", exact: true }).click();
    await page
      .getByRole("button", { name: "添加文本断言", exact: true })
      .click();
    await page.waitForFunction(
      () =>
        window.fixture.calls.filter((item) => item.method === "recording.input")
          .length === 1,
    );
    assert.match(
      await page.getByTestId("recording-source").innerText(),
      /expect\(context.ui.locator\(\{"id":"save"\}\),.*\)\.toHaveText\("保存"\)/,
    );
    assert.equal(
      await page.evaluate(
        () =>
          window.fixture.calls.filter(
            (item) =>
              item.method === "recording.input" &&
              item.params.operation === "assert",
          ).length,
      ),
      1,
    );
    await page
      .getByRole("button", { name: "■ 停止并保存录制", exact: true })
      .click();
    await page
      .getByRole("button", { name: "录制已保存", exact: true })
      .waitFor();
    assert.equal(
      await page.evaluate(
        () =>
          window.fixture.calls.filter((item) => item.method === "case.save")
            .length,
      ),
      0,
    );
    await page.evaluate(() => {
      window.fixture.ambiguous = true;
    });
    await page.getByRole("button", { name: "更新画面", exact: true }).click();
    await page.getByRole("tab", { name: "检查器", exact: true }).click();
    await page.locator("[data-testid=inspector-overlay] rect").first().click();
    await page.waitForFunction(() =>
      document
        .querySelector("[data-testid=inspector-selection]")
        ?.textContent.includes("2 个已知匹配"),
    );
    for (const button of await page
      .getByRole("button", { name: "复制 TypeScript", exact: true })
      .all())
      assert.equal(await button.isDisabled(), true);
    assert.equal(
      await page.evaluate(
        () =>
          window.fixture.calls.filter((item) =>
            [
              "manual.input",
              "manual.action",
              "manual.stop",
              "manual.open",
            ].includes(item.method),
          ).length,
      ),
      0,
    );
    await mkdir(resolve("../.checks/studio"), { recursive: true });
    await page.screenshot({
      path: resolve("../.checks/studio/studio-inspector-ambiguity.png"),
      fullPage: true,
    });
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("App SDK discovers actual tools and retains a lost write identity through readonly readback and close", async () => {
  const ui = await view(),
    { page } = ui;
  try {
    await page.evaluate(() => {
      window.fixture.manual = true;
      window.fixture.sdkLost = true;
      window.fixture.emit("device.changed");
    });
    await page.getByRole("button", { name: "设备", exact: true }).click();
    await page.getByRole("button", { name: "控制设备", exact: true }).click();
    await page.getByRole("button", { name: "更新画面", exact: true }).click();
    await page
      .locator("summary")
      .filter({ hasText: /^App SDK 工具$/ })
      .click();
    await page
      .getByRole("combobox", { name: "选择 App SDK bridge" })
      .selectOption(JSON.stringify(["fixture.sdk", "2.0.1", "actual"]));
    await page
      .getByRole("button", { name: "连接并发现工具", exact: true })
      .click();
    await page
      .getByRole("combobox", { name: "选择 App SDK 工具" })
      .selectOption("set");
    await page
      .getByRole("textbox", { name: "App SDK 工具参数 JSON" })
      .fill('{"value":"fixture write"}');
    await page.getByRole("button", { name: /调用选定工具/ }).click();
    await page
      .getByRole("button", { name: "只读核查原 SDK 请求", exact: true })
      .click();
    const tools = page.locator(".app-sdk-tools");
    await tools.getByText(/回执 unknown/).waitFor();
    assert.equal(
      await page.getByRole("button", { name: /调用选定工具/ }).isDisabled(),
      true,
    );
    await page
      .getByRole("button", { name: "关闭本 hold 的 SDK 通道", exact: true })
      .click();
    await tools.getByText(/SDK 会话.*closed/).waitFor();
    assert.equal(
      await page
        .getByRole("button", { name: "连接并发现工具", exact: true })
        .isDisabled(),
      true,
    );
    const calls = await page.evaluate(() =>
      window.fixture.calls.filter((item) =>
        item.method.startsWith("device.app.sdk."),
      ),
    );
    assert.deepEqual(
      calls.map((item) => item.method),
      ["device.app.sdk.connect", "device.app.sdk.call", "device.app.sdk.close"],
    );
    assert.ok(calls[1].params.request.inputId);
    assert.deepEqual(calls[1].params.request.params, {
      value: "fixture write",
    });
    await page.screenshot({
      path: resolve("../.checks/studio/studio-sdk-unknown.png"),
      fullPage: true,
    });
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("test directory reads scoped files, previews the hash and collects/freezes only explicitly chosen entrypoints", async () => {
  const ui = await view(),
    { page } = ui;
  try {
    await page.getByRole("button", { name: "用例", exact: true }).click();
    await page.getByRole("button", { name: "项目文件", exact: true }).click();
    await page.getByRole("button", { name: "▸ tests/", exact: true }).click();
    await page
      .getByRole("button", { name: "home.vilox.ts 160 B", exact: true })
      .click();
    await page.getByTestId("workspace-file-source").waitFor();
    assert.match(
      await page.getByTestId("workspace-file-source").innerText(),
      /A home/,
    );
    await page
      .getByRole("button", { name: "加入收集入口", exact: true })
      .click();
    assert.equal(
      await page.locator('textarea[name="entries"]').inputValue(),
      "tests/home.vilox.ts",
    );
    await page
      .getByRole("button", { name: "收集 TypeScript 用例", exact: true })
      .click();
    await page
      .getByRole("button", { name: "冻结此项目收集", exact: true })
      .click();
    await page.waitForFunction(() =>
      window.fixture.calls.some((item) => item.method === "case.freeze"),
    );
    const calls = await page.evaluate(() => window.fixture.calls);
    assert.deepEqual(
      calls.find((item) => item.method === "case.collect").params.entryPoints,
      ["tests/home.vilox.ts"],
    );
    assert.equal(
      calls.find((item) => item.method === "case.freeze").params.collectionId,
      "A-collected",
    );
    assert.equal(
      calls.filter((item) => item.method === "case.save").length,
      0,
      "browsing/collecting never overwrites a project file or saves a separate draft",
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("debug deeplink selects its workspace, exact checkpoint release never resumes another attempt or replays lost response", async () => {
  const ui = await view(),
    { page } = ui;
  try {
    await page.evaluate(() => {
      window.fixture.resumeLost = true;
      window.location.hash = "#/debug?workspaceId=B&runId=B-debug";
    });
    await page.locator('[data-checkpoint="first"]').waitFor();
    assert.equal(
      await page.evaluate(
        () =>
          window.fixture.calls.filter(
            (item) => item.method === "debug.status" && item.workspace === "A",
          ).length,
      ),
      0,
    );
    await page
      .locator('[data-checkpoint="first"]')
      .getByRole("button", { name: "单步放行此操作", exact: true })
      .click();
    await page
      .getByRole("button", { name: "核查原放行请求", exact: true })
      .waitFor();
    await page
      .getByRole("button", { name: "核查原放行请求", exact: true })
      .click();
    assert.equal(
      await page
        .locator('[data-checkpoint="first"]')
        .getByRole("button", { name: "单步放行此操作", exact: true })
        .isDisabled(),
      true,
    );
    assert.equal(
      await page
        .locator('[data-checkpoint="other"]')
        .getByRole("button", { name: "单步放行此操作", exact: true })
        .isEnabled(),
      true,
    );
    const calls = await page.evaluate(() => window.fixture.calls);
    assert.equal(
      calls.filter((item) => item.method === "debug.resume").length,
      1,
    );
    assert.deepEqual(
      calls.find((item) => item.method === "debug.resume").params,
      {
        runId: "B-debug",
        attemptId: "B-attempt-first",
        checkpointId: "first",
        mode: "step",
      },
    );
    assert.equal(
      calls.filter((item) =>
        ["manual.input", "manual.action", "run.start"].includes(item.method),
      ).length,
      0,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("workbench renders real empty, offline and dark narrow layouts without horizontal overflow", async () => {
  const ui = await view({ dark: true }),
    { page } = ui;
  try {
    await page.setViewportSize({ width: 760, height: 1100 });
    await page.evaluate(() => {
      window.fixture.runs.A = [];
      window.fixture.revisions.A = "2";
      window.fixture.emit("run.updated");
    });
    await page.getByText("还没有运行任务", { exact: true }).waitFor();
    assert.equal(
      await page.evaluate(
        () => document.documentElement.scrollWidth > innerWidth,
      ),
      false,
    );
    await mkdir(resolve("../.checks/studio"), { recursive: true });
    await page.screenshot({
      path: resolve("../.checks/studio/studio-workbench-dark.png"),
      fullPage: true,
    });
    await page.setViewportSize({ width: 1440, height: 1000 });
    await page.emulateMedia({ colorScheme: "light" });
    await page.evaluate(() => {
      scrollTo(0, 0);
      return new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      );
    });
    await page.screenshot({
      path: resolve("../.checks/studio/studio-workbench-light.png"),
      fullPage: true,
    });
    await page.evaluate(() => window.fixture.disconnect());
    await page
      .getByText("连接恢复后重新读取设备状态。", { exact: true })
      .waitFor();
    assert.equal(
      await page.getByRole("button", { name: "03 · 开始运行" }).isDisabled(),
      true,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});
