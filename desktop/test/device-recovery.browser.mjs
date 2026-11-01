// Production React + controller + bridge over isolated local HTTP. No Engine,
// device, original recovery, human-origin spoof or system operation is invoked.
import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { EventEmitter, once } from "node:events";
import { mkdtemp, readFile, rm, mkdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
import { device, preparation, operation, projection, plan, deferred } from "./device-recovery.fixtures.mjs";
let browser, server, directory, origin, requests, handler;
const wire = new EventEmitter(), DROP = Symbol("drop response");
const mutation = request => ["device.closePreparationResources", "device.app.reconcile", "device.app.recovery.execute"].includes(request.method);
function standard(request) {
  switch (request.method) {
    case "device.preparations": return [preparation({ workspaceId: request.workspaceId, deviceId: request.params.deviceId })];
    case "device.closePreparationResources": return preparation({ state: "resources_closed" });
    case "device.operation.get": return projection({ workspaceId: request.workspaceId });
    case "device.app.recovery.plan": return plan({ workspaceId: request.workspaceId });
    case "device.app.reconcile": case "device.app.recovery.execute": return operation({ workspaceId: request.workspaceId, state: "rejected_before_effect", resolution: "not_dispatched" });
    default: throw Error("unexpected method " + request.method);
  }
}
before(async () => {
  assert.ok(process.env.VILOX_PLAYWRIGHT_MODULE, "VILOX_PLAYWRIGHT_MODULE required");
  const { chromium } = await import(pathToFileURL(process.env.VILOX_PLAYWRIGHT_MODULE).href);
  directory = await mkdtemp(join(tmpdir(), "vilox-device-recovery-http-"));
  await build({ stdin: { contents: `import React,{useState}from'react';import{createRoot}from'react-dom/client';import{DeviceRecovery}from'./src/features/DeviceRecovery';import{DeviceWorkspace}from'./src/features/DeviceWorkspace';import{StudioContext}from'./src/StudioContext';import'./src/style.css';
    const device=${device.toString()};
    function App(){const[workspace,setWorkspace]=useState('workspace-a'),[id,setId]=useState('device-a'),[online,setOnline]=useState(true),[mounted,setMounted]=useState(true),[wall,setWall]=useState(false);
      const value={workspace,devices:[device(id)],candidates:[],preparations:[],manualHolds:[],online,perform:async fn=>fn(),setAttention:()=>{},openDraft:()=>{}};
      return <main><h1>Original recovery HTTP fixture</h1><label>测试项目<select aria-label="测试项目" value={workspace} onChange={e=>setWorkspace(e.target.value)}><option>workspace-a</option><option>workspace-b</option></select></label><label>测试设备<select aria-label="测试设备" value={id} onChange={e=>setId(e.target.value)}><option>device-a</option><option>device-b</option></select></label><label><input aria-label="测试在线" type="checkbox" checked={online} onChange={e=>setOnline(e.target.checked)}/>在线</label><button onClick={()=>setMounted(v=>!v)}>{mounted?'关闭测试面板':'重开测试面板'}</button><button onClick={()=>setWall(v=>!v)}>测试设备墙入口</button>
      {mounted&&(wall?<StudioContext.Provider value={value}><DeviceWorkspace/></StudioContext.Provider>:<DeviceRecovery workspace={workspace} device={device(id)} online={online}/>)}</main>};
    createRoot(document.getElementById('root')).render(<React.StrictMode><App/></React.StrictMode>);`, resolveDir: resolve("."), loader: "tsx" }, outfile: join(directory, "app.js"), bundle: true, format: "esm", platform: "browser", define: { "import.meta.env.DEV": "false" } });
  server = createServer(async (req, res) => {
    try {
      if (req.url === "/__vilox/rpc") {
        const chunks = []; for await (const chunk of req) chunks.push(chunk);
        const request = JSON.parse(Buffer.concat(chunks)); requests.push(request); wire.emit("request");
        assert.equal(Object.hasOwn(request, "humanOrigin"), false);
        const result = await (handler ? handler(request) : standard(request));
        res.setHeader("content-type", "application/json");
        if (result === DROP) { res.end("{"); return; }
        res.end(JSON.stringify(result?.failure ? { error: { code: result.failure, message: result.message ?? result.failure } } : { result })); return;
      }
      const asset = req.url === "/app.js" ? "app.js" : req.url === "/app.css" ? "app.css" : undefined;
      res.setHeader("content-type", asset?.endsWith("js") ? "application/javascript" : asset ? "text/css" : "text/html");
      res.end(asset ? await readFile(join(directory, asset)) : '<!doctype html><html lang="zh"><meta charset="utf-8"><link rel="stylesheet" href="/app.css"><div id="root"></div><script type="module" src="/app.js"></script></html>');
    } catch (error) { res.setHeader("content-type", "application/json"); res.end(JSON.stringify({ error: { code: "FIXTURE_FAILURE", message: error.message } })); }
  });
  await new Promise(done => server.listen(0, "127.0.0.1", done)); origin = "http://127.0.0.1:" + server.address().port;
  browser = await chromium.launch({ channel: "chrome", headless: true });
});
after(async () => { await browser?.close(); await new Promise(done => server?.close(done) ?? done()); if (directory) await rm(directory, { recursive: true }); });
async function received(predicate, start = 0) { for (;;) { const value = requests.slice(start).find(predicate); if (value) return value; await once(wire, "request", { signal: AbortSignal.timeout(10000) }); } }
async function view(custom) {
  requests = []; handler = custom;
  const context = await browser.newContext({ viewport: { width: 1440, height: 1200 } }), page = await context.newPage(), errors = [];
  page.on("pageerror", error => errors.push(error.message)); await page.goto(origin);
  const panel = page.getByRole("region", { name: "原操作与接入记录", exact: true }); await panel.waitFor();
  return { page, panel, errors, close: async () => { assert.deepEqual(errors, []); await context.close(); } };
}
async function prepReview(ui) { await ui.panel.getByRole("button", { name: "读取原接入记录", exact: true }).click(); await ui.panel.getByRole("button", { name: "查看关闭范围 · prepare-original", exact: true }).click(); return ui.page.getByRole("dialog", { name: "最终确认原资源恢复" }); }
async function appReview(ui) { await ui.panel.getByRole("textbox", { name: "已有 operationId" }).fill("app-original"); await ui.panel.getByRole("button", { name: "读取原 App 操作与计划" }).click(); await ui.panel.getByRole("button", { name: "查看原操作恢复范围" }).click(); return ui.page.getByRole("dialog", { name: "最终确认原资源恢复" }); }
async function screenshot(ui, name) {
  if (process.env.VILOX_RECOVERY_PROOF_DIR) { await mkdir(process.env.VILOX_RECOVERY_PROOF_DIR, { recursive: true }); await ui.page.screenshot({ path: join(process.env.VILOX_RECOVERY_PROOF_DIR, name + ".png"), fullPage: true }); }
}
async function finalConfirm(dialog) { await dialog.getByRole("checkbox", { name: "我已核对以上原 ID、设备、项目和恢复范围" }).check(); await dialog.getByRole("button", { name: "确认处理此原记录" }).click(); }

test("device wall exposes original records without opening a control hold, then confirms exact owned closure", async () => {
  const admitted = deferred(), release = deferred();
  const ui = await view(async request => { if (mutation(request)) { admitted.resolve(request); await release.promise; } return standard(request); });
  try {
    await ui.page.getByRole("button", { name: "测试设备墙入口", exact: true }).click();
    await ui.page.getByRole("button", { name: "原操作与接入记录", exact: true }).click(); await ui.panel.waitFor();
    const dialog = await prepReview(ui);
    assert.match(await dialog.innerText(), /owned-agent/); assert.match(await dialog.innerText(), /unknown/); assert.match(await dialog.innerText(), /不证明未知输入/);
    assert.equal(await dialog.getByRole("button", { name: "确认处理此原记录" }).isDisabled(), true);
    assert.equal(requests.filter(mutation).length, 0); await screenshot(ui, "preparation-confirmation"); await finalConfirm(dialog);
    const request = await admitted.promise;
    assert.equal(request.workspaceId, "workspace-a"); assert.deepEqual(request.params, { preparationId: "prepare-original" }); assert.match(request.requestId, /^\d+:[A-Za-z0-9_-]{16,}$/);
    const stored = await ui.page.evaluate(() => JSON.parse(localStorage.getItem('vilox:device-recovery:["workspace-a","device-a"]')));
    assert.equal(stored.request.requestId, request.requestId); assert.equal(stored.settled, false); release.resolve();
    await ui.panel.getByText("已收到原请求回执；资源是否闭合仍以原记录状态为准。", { exact: true }).waitFor();
    assert.equal(requests.some(request => request.method === "manual.open" || request.method === "device.prepare"), false); await screenshot(ui, "preparation-receipt");
  } finally { release.resolve(); await ui.close(); }
});

for (const status of ["reconcilable", "closable_before_dispatch", "retirable_transaction"]) test(`real React ${status} confirms only its exact original ID`, async () => {
  const ui = await view(request => request.method === "device.app.recovery.plan" ? plan({ status }) : standard(request));
  try {
    const dialog = await appReview(ui); assert.match(await dialog.innerText(), /app_recovery_original/); assert.match(await dialog.innerText(), /独立 App 管理/);
    assert.equal(requests.filter(mutation).length, 0); await finalConfirm(dialog);
    const request = await received(mutation); assert.equal(request.workspaceId, "");
    assert.equal(request.method, status === "reconcilable" ? "device.app.reconcile" : "device.app.recovery.execute");
    assert.deepEqual(request.params, status === "reconcilable" ? { operationId: "app-original" } : { planId: "app_recovery_original" });
    await ui.panel.getByText("已收到原请求回执；资源是否闭合仍以原记录状态为准。", { exact: true }).waitFor();
  } finally { await ui.close(); }
});

test("lost recovery response survives unmount and full reload; original request only is queried", async () => {
  let lostId;
  const ui = await view(request => {
    if (mutation(request)) { lostId = request.requestId; return DROP; }
    if (request.method === "request.status") { assert.deepEqual(request.params, { method: "device.app.recovery.execute", requestId: lostId }); return { status: "complete", result: { result: operation({ state: "rejected_before_effect", resolution: "not_dispatched" }) } }; }
    return standard(request);
  });
  try {
    await finalConfirm(await appReview(ui)); await ui.panel.getByText(/STUDIO_UNREACHABLE:/).waitFor();
    await ui.page.getByRole("button", { name: "关闭测试面板" }).click(); await ui.page.getByRole("button", { name: "重开测试面板" }).click();
    await ui.panel.getByText(lostId, { exact: true }).waitFor(); await ui.page.reload(); await ui.panel.getByText(lostId, { exact: true }).waitFor();
    await ui.panel.getByRole("button", { name: "查询原恢复请求" }).click();
    await ui.panel.getByText("已收到原请求回执；资源是否闭合仍以原记录状态为准。", { exact: true }).waitFor();
    assert.equal(requests.filter(mutation).length, 1); assert.equal(requests.filter(request => request.method === "request.status").length, 1);
    assert.equal(requests.some(request => ["device.app.install", "device.prepare", "device.app.releaseUnknown"].includes(request.method)), false);
  } finally { await ui.close(); }
});

test("read errors preserve original records and HTTP 200 business errors never pretend closure", async () => {
  let reads = 0;
  const ui = await view(request => {
    if (request.method === "device.preparations" && ++reads === 2) return { failure: "READ_FAILED", message: "original database unavailable" };
    if (mutation(request)) return { failure: "PREPARATION_RESOURCE_UNRESOLVED", message: "owned source remains unknown" };
    return standard(request);
  });
  try {
    await ui.panel.getByRole("button", { name: "读取原接入记录", exact: true }).click(); await ui.panel.getByText("owned-agent", { exact: true }).waitFor();
    await ui.panel.getByRole("button", { name: "读取原接入记录", exact: true }).click(); await ui.panel.getByText(/READ_FAILED:/).waitFor(); assert.equal(await ui.panel.getByText("owned-agent", { exact: true }).count(), 1);
    await ui.panel.getByRole("button", { name: "查看关闭范围 · prepare-original", exact: true }).click(); await finalConfirm(ui.page.getByRole("dialog", { name: "最终确认原资源恢复" }));
    await ui.panel.getByText(/PREPARATION_RESOURCE_UNRESOLVED:/).waitFor(); assert.equal(await ui.panel.getByRole("button", { name: "查看关闭范围 · prepare-original", exact: true }).isDisabled(), true);
    assert.match(await ui.panel.innerText(), /interrupted/); assert.doesNotMatch(await ui.panel.innerText(), /已收到原请求回执/);
  } finally { await ui.close(); }
});

test("foreign operation cannot obtain a plan and unresolved plan has no force-release control", async () => {
  let foreign = true;
  const ui = await view(request => request.method === "device.operation.get" && foreign ? projection({ deviceId: "device-b" }) : request.method === "device.app.recovery.plan" ? plan({ status: "unresolved", reason: "SOURCE_ALIVE_UNKNOWN" }) : standard(request));
  try {
    await ui.panel.getByRole("textbox", { name: "已有 operationId" }).fill("app-original"); await ui.panel.getByRole("button", { name: "读取原 App 操作与计划" }).click(); await ui.panel.getByText(/查询结果不是所选设备/).waitFor();
    assert.equal(requests.filter(request => request.method === "device.app.recovery.plan").length, 0); foreign = false;
    await ui.panel.getByRole("button", { name: "读取原 App 操作与计划" }).click(); await ui.panel.getByText("计划原因：SOURCE_ALIVE_UNKNOWN", { exact: true }).waitFor();
    assert.equal(await ui.panel.getByRole("button", { name: "查看原操作恢复范围" }).count(), 0); assert.equal(await ui.panel.getByRole("button", { name: /强制|释放/ }).count(), 0); assert.equal(requests.filter(mutation).length, 0);
  } finally { await ui.close(); }
});

test("device/workspace switch fences a delayed read and confirmation identity changes reject dispatch", async () => {
  const late = deferred(), entered = deferred(); let reads = 0, changed = false;
  const ui = await view(async request => {
    if (request.method === "device.preparations" && ++reads === 1) { entered.resolve(); return late.promise; }
    if (request.method === "device.preparations" && changed) return [preparation({ resources: [], updatedAt: "changed-after-confirmation" })];
    return standard(request);
  });
  try {
    await ui.panel.getByRole("button", { name: "读取原接入记录", exact: true }).click(); await entered.promise;
    await ui.page.getByRole("combobox", { name: "测试设备", exact: true }).selectOption("device-b"); await ui.page.getByRole("combobox", { name: "测试项目", exact: true }).selectOption("workspace-b"); late.resolve([preparation()]);
    await ui.panel.getByText("device-b", { exact: true }).waitFor(); assert.equal(await ui.panel.getByText("prepare-original", { exact: true }).count(), 0);
    await ui.page.getByRole("combobox", { name: "测试设备", exact: true }).selectOption("device-a"); await ui.page.getByRole("combobox", { name: "测试项目", exact: true }).selectOption("workspace-a");
    const dialog = await prepReview(ui); changed = true; await finalConfirm(dialog); await ui.panel.getByText(/原接入记录身份、依赖或资源状态已变化/).waitFor(); assert.equal(requests.filter(mutation).length, 0);
  } finally { late.resolve([preparation()]); await ui.close(); }
});


test("current-project App scope is explicit and never falls back to standalone", async () => {
  const ui = await view();
  try {
    await ui.panel.getByRole("combobox", { name: "原操作作用域" }).selectOption("workspace");
    await finalConfirm(await appReview(ui)); await received(mutation);
    assert.equal(requests.filter(request => request.method.startsWith("device.app.") || request.method === "device.operation.get").every(request => request.workspaceId === "workspace-a"), true);
  } finally { await ui.close(); }
});

test("React confirmation enumerates dependency resources and refuses a changed dependency", async () => {
  let changed = false;
  const ui = await view(request => request.method === "device.preparations" ? [preparation({ dependencies: ["prepare-dependency"] }), preparation({ preparationId: "prepare-dependency", updatedAt: changed ? "dependency-changed" : "dependency-original", resources: [{ ...preparation().resources[0], resourceId: "original-dependent-process", ownerId: "prepare-dependency" }] })] : standard(request));
  try {
    const dialog = await prepReview(ui); assert.match(await dialog.innerText(), /同时关闭的原依赖范围/); assert.match(await dialog.innerText(), /original-dependent-process/);
    await screenshot(ui, "dependency-confirmation"); changed = true; await finalConfirm(dialog); await ui.panel.getByText(/依赖或资源状态已变化/).waitFor(); assert.equal(requests.filter(mutation).length, 0);
  } finally { await ui.close(); }
});

test("completed failed close plus newly reviewed changed resources advances with a new request; unchanged and closed ranges do not", async () => {
  let current = preparation(); const ids = [];
  const ui = await view(request => {
    if (request.method === "device.preparations") return [current];
    if (request.method === "request.status") {
      assert.deepEqual(request.params, { method: "device.closePreparationResources", requestId: ids[0] });
      return { status: "complete", result: { error: { code: "ORIGINAL_CLOSE_UNRESOLVED", message: "source was not yet observable" } } };
    }
    if (request.method === "device.closePreparationResources") {
      ids.push(request.requestId);
      if (ids.length === 1) return { failure: "ORIGINAL_CLOSE_UNRESOLVED", message: "source was not yet observable" };
      current = { ...current, state: "resources_closed", resources: current.resources.map(resource => ({ ...resource, status: "closed", proofRef: "owned-original-source-retired", reason: "" })) };
      return current;
    }
    return standard(request);
  });
  try {
    await finalConfirm(await prepReview(ui)); await ui.panel.getByText(/ORIGINAL_CLOSE_UNRESOLVED:/).first().waitFor();
    const original = await ui.page.evaluate(() => JSON.parse(localStorage.getItem('vilox:device-recovery:["workspace-a","device-a"]')));
    assert.equal(original.settled, false); await ui.panel.getByRole("button", { name: "查询原恢复请求" }).click();
    await ui.panel.getByText("已收到原请求回执；资源是否闭合仍以原记录状态为准。", { exact: true }).waitFor();
    current = { ...current, updatedAt: "2026-11-01T06:02:00Z" };
    await finalConfirm(await prepReview(ui)); await ui.panel.getByText(/确认范围未变化/).waitFor(); assert.equal(ids.length, 1);
    current = { ...current, state: "needs_attention", updatedAt: "2026-11-01T06:03:00Z", resources: [{ ...current.resources[0], status: "failed", proofRef: "original-process-birth-observed", reason: "original owned process is now observable" }] };
    await ui.page.reload(); await ui.panel.getByText(ids[0], { exact: true }).waitFor();
    const dialog = await prepReview(ui); assert.match(await dialog.innerText(), /original-process-birth-observed/);
    assert.equal(ids.length, 1); await finalConfirm(dialog);
    const nextRequest = await received(request => mutation(request) && request.requestId !== ids[0]);
    await ui.panel.getByText(nextRequest.requestId, { exact: true }).waitFor();
    await ui.panel.getByText("已收到原请求回执；资源是否闭合仍以原记录状态为准。", { exact: true }).waitFor();
    assert.equal(ids.length, 2); assert.notEqual(ids[1], ids[0]);
    const next = await ui.page.evaluate(() => JSON.parse(localStorage.getItem('vilox:device-recovery:["workspace-a","device-a"]')));
    assert.equal(next.version, 2); assert.equal(next.request.requestId, ids[1]); assert.notEqual(next.target.confirmedSnapshotSHA256, original.target.confirmedSnapshotSHA256);
    assert.equal(await ui.panel.getByRole("button", { name: "查看关闭范围 · prepare-original", exact: true }).isDisabled(), true);
    assert.equal(requests.filter(request => ["device.prepare", "manual.open", "device.app.releaseUnknown"].includes(request.method)).length, 0);
    await screenshot(ui, "changed-scope-new-close-receipt");
  } finally { await ui.close(); }
});

test("a changed range still cannot bypass a pending close while its late receipt is detached", async () => {
  const admitted = deferred(), late = deferred(); let current = preparation();
  const ui = await view(async request => {
    if (request.method === "device.preparations") return [current];
    if (request.method === "device.closePreparationResources") { admitted.resolve(request); return late.promise; }
    if (request.method === "request.status") return { status: "pending", result: null };
    return standard(request);
  });
  try {
    await finalConfirm(await prepReview(ui)); const original = await admitted.promise;
    await ui.page.getByRole("button", { name: "关闭测试面板" }).click(); await ui.page.getByRole("button", { name: "重开测试面板" }).click();
    current = { ...current, resources: [{ ...current.resources[0], reason: "new proof is available", proofRef: "owned-new-proof" }] };
    await ui.panel.getByRole("button", { name: "读取原接入记录", exact: true }).click(); await ui.panel.getByText("owned-new-proof", { exact: true }).waitFor();
    assert.equal(await ui.panel.getByRole("button", { name: "查看关闭范围 · prepare-original", exact: true }).isDisabled(), true);
    await ui.panel.getByRole("button", { name: "查询原恢复请求" }).click(); await ui.panel.getByText(/状态：pending/).waitFor();
    late.resolve(preparation({ state: "resources_closed" }));
    await ui.page.getByRole("combobox", { name: "测试设备", exact: true }).selectOption("device-b");
    await ui.page.getByRole("combobox", { name: "测试项目", exact: true }).selectOption("workspace-b");
    assert.equal(await ui.panel.getByText(original.requestId, { exact: true }).count(), 0);
    await ui.page.getByRole("combobox", { name: "测试设备", exact: true }).selectOption("device-a");
    await ui.page.getByRole("combobox", { name: "测试项目", exact: true }).selectOption("workspace-a");
    await ui.panel.getByText(original.requestId, { exact: true }).waitFor();
    assert.equal(requests.filter(mutation).length, 1);
    const stored = await ui.page.evaluate(() => JSON.parse(localStorage.getItem('vilox:device-recovery:["workspace-a","device-a"]')));
    assert.equal(stored.settled, false); assert.equal(stored.request.requestId, original.requestId);
  } finally { late.resolve(preparation({ state: "resources_closed" })); await ui.close(); }
});
