// Real DeviceCard/AppSDKTools/recordingClient and production HTTP bridge.
// All device and SDK responses are isolated fixtures; no shared Engine is used.
import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { EventEmitter, once } from "node:events";
import { mkdtemp, readFile, rm, mkdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
const wire = new EventEmitter(),
  DROP = Symbol("truncated reply"),
  now = "2026-10-31T15:00:00Z";
const bridge = {
  pluginId: "fixture.sdk",
  pluginVersion: "2.0.1",
  bridgeId: "app",
  title: "Installed Fixture SDK",
  devicePort: 9876,
  enabled: true,
};
let browser,
  server,
  directory,
  origin,
  requests,
  recordings,
  receipts,
  mode,
  custom,
  calls;
const deviceOf = (hold) => (hold.endsWith("B") ? "B" : "A");
function sdkSession(device) {
  return {
    sdkSessionId: "sdk-" + device,
    streamId: "stream-" + device,
    ...bridge,
    manifestHash: "fixed-manifest",
    app: "lab.app." + device,
    deviceId: device,
    holdId: "hold-" + device,
    nativeSessionId: "native-" + device,
    epoch: "1",
    state: "ready",
    identity: { deviceId: "app-sdk-device-" + device },
    tools: [
      {
        id: "write",
        title: "Set fixture value",
        description: "Actual catalog write",
        effect: "write",
        parameters: { type: "object" },
      },
      {
        id: "read",
        title: "Read fixture value",
        description: "Actual catalog read",
        effect: "read",
        parameters: { type: "object" },
      },
    ],
  };
}
function recording(device) {
  return {
    recordingId: "recording-" + device,
    workspaceId: "workspace",
    deviceId: device,
    holdId: "hold-" + device,
    epoch: "1",
    sessionId: "native-" + device,
    state: "recording",
    steps: [],
    source:
      "import { test } from '@vilox/test';\ntest('recorded', { requires: {} }, async context => {\n});",
  };
}
function complete(request, result) {
  receipts.set(request.requestId, {
    status: "complete",
    result: { result },
    createdAt: now,
    resubmissionExpired: false,
  });
  return result;
}
function sdkRecorded(request, chosen = mode) {
  const value = recordings.get(request.params.recordingId),
    device = value.deviceId,
    operationId = request.params.operationId;
  calls++;
  assert.equal(request.params.operation, "app.sdk.call");
  assert.equal(Object.hasOwn(request.params.params, "inputId"), false);
  assert.equal(Object.hasOwn(request.params, "observationId"), false);
  const read = request.params.params.tool === "read",
    unknown = chosen.includes("unknown"),
    input = read
      ? undefined
      : {
          inputId: operationId,
          ownerId: "hold-" + device,
          deviceId: device,
          epoch: "1",
          sessionId: "native-" + device,
          payloadHash: "hash",
          operation: "app.sdk.call",
          studioState: "dispatching",
          createdAt: now,
          settlement: unknown ? "interrupted" : "settled_ok",
          certaintyMode: "app_sdk",
        };
  const sdk = {
    sdkSessionId: "sdk-" + device,
    effect: read ? "read" : "write",
    settlement: unknown ? "unknown" : "completed",
    dispatched: true,
    ...(input ? { input } : {}),
    ...(unknown ? {} : { result: { display: "SDK_RESULT_" + device } }),
  };
  if (unknown) {
    value.state = "incomplete";
    value.pendingOperationId = operationId;
    value.errorCode = "RECORDING_OPERATION_UNCONFIRMED";
  } else {
    value.steps.push({
      operationId,
      operation: "app.sdk.call",
      params: request.params.params,
      ...(input ? { inputId: operationId } : {}),
    });
    value.source =
      "import { test } from '@vilox/test';\ntest('recorded', { requires: {} }, async context => {\n  await context.appSDK.call(" +
      JSON.stringify(request.params.params) +
      ");\n});";
  }
  return complete(request, {
    recording: structuredClone(value),
    sdk,
    ...(input ? { input } : {}),
  });
}
async function standard(request) {
  const { method, params } = request;
  if (method === "manual.renew") return { renewed: true };
  if (method === "manual.observe") {
    const device = deviceOf(params.holdId);
    return {
      obsId: "observation-" + device,
      captureSeq: "1",
      deviceId: device,
      epoch: "1",
      appContext: "lab.app." + device,
      viewport: { physicalSize: [100, 200] },
      tree: [],
      treeStructure: "hierarchical",
      treeComplete: true,
      screenshotRef: "image-" + device,
      afterSettled: true,
      contentHash: "hash",
      inputStateHash: "hash",
      studioInstanceId: "studio",
      createdAt: now,
    };
  }
  if (method === "evidence.read")
    return {
      base64:
        "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=",
    };
  if (method === "plugin.deviceBridges") return [bridge];
  if (method === "device.app.sdk.connect")
    return complete(request, sdkSession(deviceOf(params.holdId)));
  if (method === "device.app.sdk.close")
    return complete(request, { closed: true });
  if (method === "recording.start") {
    const value = recording(deviceOf(params.holdId));
    recordings.set(value.recordingId, value);
    return complete(request, structuredClone(value));
  }
  if (method === "recording.input") return sdkRecorded(request);
  if (method === "recording.status")
    return structuredClone(recordings.get(params.recordingId));
  if (method === "recording.stop") {
    const value = recordings.get(params.recordingId);
    if (!value.pendingOperationId) {
      value.state = "stopped";
      value.draft = { caseId: "draft-" + value.deviceId, revision: 1 };
    }
    return complete(request, structuredClone(value));
  }
  if (method === "request.status")
    return (
      receipts.get(params.requestId) ?? {
        status: "running",
        result: null,
        createdAt: now,
        resubmissionExpired: false,
      }
    );
  throw Error("UNEXPECTED_RPC:" + method);
}
function defer() {
  let resolve;
  const promise = new Promise((done) => (resolve = done));
  return { promise, resolve };
}
async function received(predicate, after = 0) {
  for (;;) {
    const value = requests.slice(after).find(predicate);
    if (value) return value;
    await once(wire, "request", { signal: AbortSignal.timeout(10000) });
  }
}
before(async () => {
  if (!process.env.VILOX_PLAYWRIGHT_MODULE)
    throw Error("VILOX_PLAYWRIGHT_MODULE is required");
  const { chromium } = await import(
    pathToFileURL(process.env.VILOX_PLAYWRIGHT_MODULE).href
  );
  directory = await mkdtemp(join(tmpdir(), "vilox-sdk-recording-http-"));
  await build({
    stdin: {
      contents: `import React,{useState}from'react';import{createRoot}from'react-dom/client';import{DeviceCard}from'./src/features/Devices';import'./src/style.css';
 function App(){const[id,setId]=useState('A'),[error,setError]=useState('');const device={deviceId:id,model:'Fixture '+id,platform:'android',kind:'simulator',epoch:'1',holdId:'hold-'+id,connectionGeneration:'1',fenced:false,readiness:{program:{status:'ready'}},capabilities:Object.fromEntries(['observe','tap','type','key','swipe','gesture','act'].map(op=>[op,{status:'available'}])),control:{status:'connected',sessionId:'native-'+id}};const hold={holdId:'hold-'+id,workspaceId:'workspace',deviceId:id,epoch:'1',ownerKind:'manual',ownerId:'fixture-principal',state:'active'};
 return <main><h1>SDK recording HTTP fixture</h1><label>设备<select aria-label="测试设备" value={id} onChange={e=>setId(e.target.value)}><option>A</option><option>B</option></select></label>{error&&<p role="alert">{error}</p>}<DeviceCard device={device} manualHold={hold} workspace="workspace" online workspaceView="recording" perform={async fn=>{setError('');try{return await fn();}catch(e){setError(e.message);}}} attention={()=>{}} onDraft={()=>{}}/></main>;}createRoot(document.getElementById('root')).render(<App/>);`,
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
        wire.emit("request");
        const result = await (custom ? custom(request) : standard(request));
        res.setHeader("content-type", "application/json");
        res.end(result === DROP ? "{" : JSON.stringify({ result }));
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
          : '<!doctype html><html lang="zh"><meta charset="utf-8"><link rel="stylesheet" href="/app.css"><div id="root"></div><script type="module" src="/app.js"></script></html>',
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
async function view(chosen = "success", handler) {
  mode = chosen;
  custom = handler;
  requests = [];
  recordings = new Map();
  receipts = new Map();
  calls = 0;
  const errors = [],
    context = await browser.newContext({
      viewport: { width: 1400, height: 1050 },
    }),
    page = await context.newPage();
  page.on("pageerror", (cause) => errors.push(cause.message));
  await page.goto(origin);
  const card = page.locator("article.device-card"),
    sdk = card.locator("details.app-sdk-tools");
  return { page, card, sdk, errors, close: () => context.close() };
}
async function ready(ui) {
  await ui.card.getByRole("button", { name: "更新画面", exact: true }).click();
  await ui.card.getByText(/手工会话已连接/).waitFor();
}
async function start(ui, tool = "write") {
  await ready(ui);
  await ui.card
    .getByRole("button", { name: "● 录制操作", exact: true })
    .click();
  await ui.card
    .getByRole("button", { name: "■ 停止并保存录制", exact: true })
    .waitFor();
  await connect(ui, tool);
}
async function connect(ui, tool) {
  if (!(await ui.sdk.evaluate((element) => element.open)))
    await ui.sdk.locator("summary").click();
  await ui.sdk
    .getByRole("combobox", { name: "选择 App SDK bridge" })
    .selectOption(
      JSON.stringify([bridge.pluginId, bridge.pluginVersion, bridge.bridgeId]),
    );
  await ui.sdk.getByRole("button", { name: "连接并发现工具" }).click();
  await ui.sdk
    .getByRole("combobox", { name: "选择 App SDK 工具" })
    .selectOption(tool);
  await ui.sdk
    .getByRole("textbox", { name: "App SDK 工具参数 JSON" })
    .fill('{"value":"recorded-fixture-parameter"}');
}
async function callTool(ui) {
  await ui.sdk.getByRole("button", { name: /^调用选定工具/ }).click();
}
async function localText(ui) {
  return ui.page.evaluate(() => Object.values(localStorage).join("\n"));
}

for (const tool of ["write", "read"])
  test(
    "HTTP " +
      tool +
      " SDK recording appends an Engine-confirmed operation, stops to a draft and never creates an assertion",
    async () => {
      const ui = await view();
      try {
        await start(ui, tool);
        await callTool(ui);
        await ui.card
          .getByTestId("recording-source")
          .getByText(/context.appSDK.call/)
          .waitFor();
        assert.match(await ui.sdk.innerText(), /SDK_RESULT_A/);
        const request = requests.find(
          (item) => item.method === "recording.input",
        );
        assert.equal(request.params.operation, "app.sdk.call");
        assert.equal(request.params.params.app, "lab.app.A");
        assert.equal(request.params.params.pluginVersion, "2.0.1");
        assert.equal(Object.hasOwn(request.params.params, "inputId"), false);
        assert.equal(Object.hasOwn(request.params, "observationId"), false);
        assert.equal(calls, 1);
        const saved = recordings.get("recording-A");
        assert.equal(saved.steps[0].operationId, request.params.operationId);
        assert.equal(
          saved.steps[0].inputId,
          tool === "write" ? request.params.operationId : undefined,
        );
        assert.match(saved.source, /requires: \{\}/);
        assert.doesNotMatch(saved.source, /expect\(|toEqual/);
        assert.equal(
          requests.some((item) => item.method === "device.app.sdk.call"),
          false,
        );
        assert.doesNotMatch(
          await localText(ui),
          /recorded-fixture-parameter|SDK_RESULT_A|context\.appSDK/,
        );
        if (tool === "read") assert.match(await ui.sdk.innerText(), /不是断言/);
        await ui.card
          .getByRole("button", { name: "■ 停止并保存录制", exact: true })
          .click();
        await ui.card
          .getByRole("button", { name: "录制已保存", exact: true })
          .waitFor();
        assert.equal(
          await ui.card
            .getByRole("button", { name: /查看已保存草稿/ })
            .isDisabled(),
          false,
        );
        assert.deepEqual(ui.errors, []);
        if (tool === "write") {
          await mkdir(resolve("../.checks/studio"), { recursive: true });
          await ui.page.screenshot({
            path: resolve("../.checks/studio/studio-sdk-recording-success.png"),
            fullPage: true,
          });
        }
      } finally {
        await ui.close();
      }
    },
  );
for (const tool of ["write", "read"])
  test(
    "HTTP " +
      tool +
      " unknown retains original operationId through readonly status and Stop, with no successful source or second Call",
    async () => {
      const ui = await view("unknown");
      try {
        await start(ui, tool);
        await callTool(ui);
        await ui.card.getByText(/未结算原操作/).waitFor();
        const original = requests.find(
          (item) => item.method === "recording.input",
        ).params.operationId;
        assert.equal(
          await ui.sdk
            .getByRole("button", { name: /^调用选定工具/ })
            .isDisabled(),
          true,
        );
        await ui.card
          .getByRole("button", { name: "只读核查原录制请求", exact: true })
          .click();
        await received((item) => item.method === "recording.status");
        await ui.card
          .getByRole("button", { name: "■ 停止并结算原录制", exact: true })
          .click();
        await received((item) => item.method === "recording.stop");
        assert.equal(
          recordings.get("recording-A").pendingOperationId,
          original,
        );
        assert.equal(recordings.get("recording-A").draft, undefined);
        assert.equal(recordings.get("recording-A").steps.length, 0);
        assert.equal(
          await ui.card
            .getByRole("button", { name: /查看已保存草稿/ })
            .isDisabled(),
          true,
        );
        assert.doesNotMatch(
          await ui.card.getByTestId("recording-source").innerText(),
          /appSDK.call|expect\(/,
        );
        assert.equal(calls, 1);
        assert.equal(
          requests.filter((item) => item.method === "recording.input").length,
          1,
        );
        assert.match(await ui.sdk.innerText(), /pending\/incomplete/);
        assert.deepEqual(ui.errors, []);
      } finally {
        await ui.close();
      }
    },
  );
for (const chosen of ["success", "unknown"])
  test(
    "HTTP lost " +
      chosen +
      " SDK recording reply uses only original request.status and recording.status",
    async () => {
      let lost;
      const ui = await view(chosen, async (request) => {
        if (request.method === "recording.input") {
          lost = request;
          sdkRecorded(request, chosen);
          return DROP;
        }
        return standard(request);
      });
      try {
        await start(ui, chosen === "unknown" ? "read" : "write");
        await callTool(ui);
        await ui.card
          .getByRole("button", { name: "只读核查原录制请求", exact: true })
          .waitFor();
        await ui.sdk
          .getByRole("alert")
          .filter({ hasText: /原录制操作不重发/ })
          .waitFor();
        const stored = await localText(ui);
        assert.ok(stored.includes(lost.requestId));
        assert.ok(stored.includes(lost.params.operationId));
        assert.doesNotMatch(stored, /recorded-fixture-parameter|SDK_RESULT/);
        assert.equal(
          await ui.sdk
            .getByRole("button", { name: /^调用选定工具/ })
            .isDisabled(),
          true,
        );
        await ui.card
          .getByRole("button", { name: "只读核查原录制请求", exact: true })
          .click();
        await received((item) => item.method === "recording.status");
        assert.deepEqual(
          requests.find((item) => item.method === "request.status").params,
          { method: "recording.input", requestId: lost.requestId },
        );
        assert.equal(calls, 1);
        assert.equal(
          requests.filter((item) => item.method === "recording.input").length,
          1,
        );
        if (chosen === "success")
          await ui.sdk.getByText(/SDK_RESULT_A/).waitFor();
        else {
          await ui.sdk
            .getByRole("alert")
            .filter({ hasText: /pending\/incomplete/ })
            .waitFor();
          assert.equal(
            await ui.sdk
              .getByRole("button", { name: /^调用选定工具/ })
              .isDisabled(),
            true,
          );
        }
        assert.deepEqual(ui.errors, []);
      } finally {
        await ui.close();
      }
    },
  );
test("HTTP device A→B→A ignores late SDK result, keeps original scope locator, and queries without another Call", async () => {
  const held = defer();
  let old;
  const ui = await view("success", async (request) => {
    if (
      request.method === "recording.input" &&
      request.params.recordingId === "recording-A"
    ) {
      old = request;
      return held.promise;
    }
    return standard(request);
  });
  try {
    await start(ui);
    await callTool(ui);
    await received((item) => item === old);
    await ui.page.getByRole("combobox", { name: "测试设备" }).selectOption("B");
    await start(ui);
    await callTool(ui);
    await ui.sdk.getByText(/SDK_RESULT_B/).waitFor();
    const response = ui.page.waitForResponse(
      (item) => item.request().postDataJSON()?.requestId === old.requestId,
    );
    held.resolve(sdkRecorded(old));
    await (await response).finished();
    await ui.page.evaluate(
      () =>
        new Promise((done) =>
          requestAnimationFrame(() => requestAnimationFrame(done)),
        ),
    );
    assert.doesNotMatch(
      await ui.card.innerText(),
      /SDK_RESULT_A|recording-A|lab.app.A/,
    );
    assert.match(
      await ui.card.getByTestId("recording-source").innerText(),
      /lab.app.B/,
    );
    await ui.page.getByRole("combobox", { name: "测试设备" }).selectOption("A");
    await ui.card
      .getByTestId("recording-source")
      .getByText(/lab.app.A/)
      .waitFor();
    assert.equal(
      requests.filter(
        (item) =>
          item.method === "recording.input" &&
          item.params.recordingId === "recording-A",
      ).length,
      1,
    );
    assert.doesNotMatch(await ui.card.innerText(), /SDK_RESULT_B|lab.app.B/);
    assert.equal(
      requests.filter((item) => item.method === "device.app.sdk.call").length,
      0,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    held.resolve({});
    await ui.close();
  }
});
