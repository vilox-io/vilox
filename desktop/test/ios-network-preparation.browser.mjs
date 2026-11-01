// Real React components and production bridge over isolated HTTP fixtures.
// No SystemConfiguration writes, shared Engine, devices, or TLS claims.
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
  DROP = Symbol("lost response"),
  now = "2026-10-31T16:00:00Z";
const primary = [
  "11111111-1111-1111-1111-111111111111",
  "22222222-2222-2222-2222-222222222222",
];
const snapshot = {
  hostId: "real-fixture-mac",
  uid: 501,
  setId: "active-set",
  services: [
    {
      id: primary[0],
      name: "Primary Wi-Fi",
      interface: "en0",
      enabled: true,
      proxiesEnabled: false,
      proxies: { ProxyAutoConfigEnable: 1 },
      appliedProxies: {},
    },
    {
      id: primary[1],
      name: "Primary Ethernet",
      interface: "en5",
      enabled: true,
      proxiesEnabled: true,
      proxies: { SOCKSEnable: 1 },
      appliedProxies: { SOCKSEnable: 1 },
    },
    {
      id: "not-a-primary-service",
      name: "Inactive VPN",
      interface: "utun8",
      enabled: true,
      proxiesEnabled: false,
      proxies: {},
      appliedProxies: {},
    },
  ],
  primaryServices: primary,
  primaryRoutes: [
    { family: "IPv4", serviceId: primary[0], interface: "en0" },
    { family: "IPv6", serviceId: primary[1], interface: "en5" },
  ],
  effectiveProxies: {},
};
const owners = {};
for (const ws of ["workspace-A", "workspace-B"])
  for (const id of ["A", "B"])
    for (const kind of ["simulator", "physical"]) {
      const key = [ws, id, kind].join("/"),
        suffix = [ws, id, kind].join("-");
      const device = {
        deviceId: id,
        platform: "ios",
        platformIdentityRef: "platform-" + suffix,
        debugTarget: "debug-" + suffix,
        bootIdentity: "boot-" + suffix,
        connectionGeneration: "connection-" + suffix,
        kind,
        epoch: "1",
        fenced: false,
        readiness: {},
        capabilities: {},
        alias: "Fixture iOS " + id,
      };
      const session = {
        sessionId: "session-" + suffix,
        workspaceId: ws,
        deviceId: id,
        generation: "7",
        bindingId: "binding-" + suffix,
        routeId: "route-" + suffix,
        state: "active",
        address: kind === "physical" ? "192.0.2.30:8100" : "127.0.0.1:8100",
        sourceAddress: "127.0.0.1",
        rules: [],
      };
      const route = {
        routeId: session.routeId,
        workspaceId: ws,
        sessionId: session.sessionId,
        deviceId: id,
        platform: "ios",
        platformIdentityRef: device.platformIdentityRef,
        debugTarget: device.debugTarget,
        bootIdentity: device.bootIdentity,
        connectionGeneration: device.connectionGeneration,
        resourceId: "route-resource-" + suffix,
        studioInstance: "engine-fixture",
        runtimeKind: kind,
        kind: "direct",
        state: "ready",
        hostAddress: session.address,
        proxyAddress: session.address,
        metadata: {},
        proofRef: "real-route-proof",
        createdAt: now,
        updatedAt: now,
      };
      owners[key] = { device, session, route };
    }
let browser,
  server,
  directory,
  origin,
  requests,
  plans,
  receipts,
  custom,
  serial,
  activeGeneration;
function generationOf(original, next) {
  const value = structuredClone(original);
  if (next) {
    value.session.generation = "8";
    value.session.bindingId += "-next";
    value.session.routeId += "-next";
    value.route.routeId = value.session.routeId;
    value.device.bootIdentity += "-next";
    value.device.connectionGeneration += "-next";
    value.route.bootIdentity = value.device.bootIdentity;
    value.route.connectionGeneration = value.device.connectionGeneration;
  }
  return value;
}
const defer = () => {
  let resolve;
  const promise = new Promise((done) => (resolve = done));
  return { promise, resolve };
};
const error = (code) => ({ failure: code });
function complete(request, result) {
  receipts.set(request.requestId, {
    status: "complete",
    result: { result: structuredClone(result) },
    createdAt: now,
    resubmissionExpired: false,
  });
  return result;
}
function planOf(request) {
  const owner = Object.values(owners).find(
    (value) => value.session.sessionId === request.params.sessionId,
  );
  assert.ok(owner, "real selected session");
  assert.equal(owner.session.workspaceId, request.workspaceId);
  const { session, device, route } = generationOf(owner, activeGeneration);
  const physical = device.kind === "physical";
  assert.deepEqual(request.params.serviceIds, physical ? [] : primary);
  const value = {
    plan: {
      id: "plan-" + ++serial,
      hash: "plan-hash-" + serial,
      bindingHash: "binding-hash-" + serial,
      createdAt: now,
      scope: physical ? "physical-manual" : "shared-mac-host",
      original: snapshot,
      binding: {
        engineInstance: route.studioInstance,
        workspaceId: request.workspaceId,
        sessionId: session.sessionId,
        listenerId: "listener-" + serial,
        hostAddress: session.address,
        sessionGeneration: session.generation,
        networkBindingId: session.bindingId,
        routeId: route.routeId,
        deviceId: device.deviceId,
        platformIdentity: device.platformIdentityRef,
        debugTarget: device.debugTarget,
        bootIdentity: device.bootIdentity,
        connectionGeneration: device.connectionGeneration,
        appId: request.params.appId,
        runtimeKind: device.kind,
        proxyAddress: route.proxyAddress,
        caSha256: "ca-fingerprint-" + serial,
      },
      caDer: Buffer.from("PUBLIC_CA_BYTES_" + serial).toString("base64"),
      deliveryUrl: request.params.deliveryUrl,
      changes: physical
        ? []
        : primary.map((id) => ({
            serviceId: id,
            beforeEnabled: false,
            before: { ProxyAutoConfigEnable: 1 },
            afterEnabled: true,
            after: { HTTPEnable: 1, HTTPSEnable: 1 },
          })),
      limitations: [
        "Shared host traffic is not per-App attribution.",
        "Certificate pinning is not bypassed; CA trust and App TLS require independent proof.",
      ],
    },
    state: "planned",
    updatedAt: now,
    proxyVerified: false,
    trustVerified: false,
    appTlsVerified: false,
    restoreVerified: false,
  };
  plans.set(value.plan.id, value);
  return value;
}
async function standard(request) {
  if (request.method === "workspace.list")
    return ["workspace-A", "workspace-B"].map((workspaceId) => ({
      workspaceId,
      name: workspaceId,
      root: "/fixture",
      apps: { ios: "ordinary.app" },
      allowedApps: { ios: ["second.app"] },
      policy: {},
      createdAt: now,
      evidence: {},
    }));
  if (request.method === "network.iosPreparation.snapshot") return snapshot;
  if (request.method === "network.iosPreparation.plan")
    return complete(request, planOf(request));
  if (request.method === "request.status")
    return (
      receipts.get(request.params.requestId) || {
        status: "running",
        result: null,
        createdAt: now,
        resubmissionExpired: false,
      }
    );
  if (request.method.startsWith("network.iosPreparation.")) {
    const value = plans.get(request.params.planId);
    assert.ok(value, "known original plan");
    assert.equal(value.plan.binding.workspaceId, request.workspaceId);
    if (request.method.endsWith(".get")) return value;
    if (request.method.endsWith(".materials"))
      return {
        caDer: value.plan.caDer,
        profile: Buffer.from("PUBLIC_PROFILE_BYTES_" + value.plan.id).toString(
          "base64",
        ),
        guideHtml: "<!doctype html><h1>Manual CA guide</h1>",
        qrPng: tinyPNG,
        qrUrl: value.plan.deliveryUrl,
        sha256: {
          "ca.cer": "ca-hash",
          "capture.mobileconfig": "profile-hash",
          "guide.html": "guide-hash",
        },
        profileSigned: false,
        installed: false,
        trustVerified: false,
      };
    if (request.method.endsWith(".apply")) {
      assert.equal(request.params.planHash, value.plan.hash);
      assert.equal(request.params.bindingHash, value.plan.bindingHash);
      assert.deepEqual(
        request.params.serviceIds,
        value.plan.changes.map((change) => change.serviceId),
      );
      if (value.plan.scope === "shared-mac-host") {
        assert.equal(request.params.sharedHostApproved, true);
        receipts.set(request.requestId, {
          status: "complete",
          result: {
            error: {
              code: "IOS_MAC_PROXY_WRITER_NOT_DEPLOYED",
              message: "IOS_MAC_PROXY_WRITER_NOT_DEPLOYED",
            },
          },
          createdAt: now,
          resubmissionExpired: false,
        });
        return error("IOS_MAC_PROXY_WRITER_NOT_DEPLOYED");
      }
      value.state = "manual_pending";
      value.operation = "apply";
      return complete(request, value);
    }
    if (request.method.endsWith(".verify")) return complete(request, value);
    if (request.method.endsWith(".close")) {
      value.state =
        value.plan.scope === "physical-manual" && value.operation === "apply"
          ? "restore_pending"
          : "closed";
      value.operation = "restore";
      return complete(request, value);
    }
  }
  if (request.method === "network.route")
    return Object.values(owners)
      .map((value) => generationOf(value, activeGeneration))
      .find((value) => value.route.routeId === request.params.routeId).route;
  const scope = Object.values(owners).find(
    (value) =>
      value.session.workspaceId === request.workspaceId &&
      value.device.deviceId === "A" &&
      value.device.kind === "simulator",
  );
  const saved = {
    snapshotId: "history-1",
    workspaceId: request.workspaceId,
    sessionId: scope.session.sessionId,
    deviceId: "A",
    bindingId: scope.session.bindingId,
    generation: "7",
    reason: "manual",
    state: "sealed",
    createdAt: now,
    expiresAt: now,
    revision: "1",
    inFlight: 0,
    flowCount: 0,
  };
  if (request.method === "network.snapshots")
    return { snapshots: [saved], nextCursor: "", highWatermark: "1" };
  if (request.method === "network.snapshotInfo") return saved;
  if (["network.flows", "network.snapshotFlows"].includes(request.method))
    return { flows: [], nextCursor: "", highWatermark: "0" };
  throw Error("UNEXPECTED_RPC:" + request.method);
}
const tinyPNG =
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=";
before(async () => {
  if (!process.env.VILOX_PLAYWRIGHT_MODULE)
    throw Error("VILOX_PLAYWRIGHT_MODULE required");
  const { chromium } = await import(
    pathToFileURL(process.env.VILOX_PLAYWRIGHT_MODULE).href
  );
  directory = await mkdtemp(join(tmpdir(), "vilox-ios-preparation-http-"));
  await build({
    stdin: {
      contents: `import React,{useMemo,useState}from'react';import{createRoot}from'react-dom/client';import{IOSNetworkPreparation,IOSPreparationHistory}from'./src/features/IOSNetworkPreparation';import{NetworkPage}from'./src/features/Network';import'./src/style.css';
  const owners=${JSON.stringify(owners)};${generationOf.toString()}
  function App(){const[ws,setWS]=useState('workspace-A'),[id,setID]=useState('A'),[kind,setKind]=useState('simulator'),[online,setOnline]=useState(true),[mounted,setMounted]=useState(true),[full,setFull]=useState(false),[status,setStatus]=useState('active'),[next,setNext]=useState(false);
    const data=useMemo(()=>{const value=generationOf(owners[[ws,id,kind].join('/')],next);if(status==='borrowed')value.session.borrowedBy='run-owner';if(status==='ended')value.session.state='ended';if(status==='foreign-route')value.route.sessionId='foreign-session';return value;},[ws,id,kind,status,next]);
    return <main><h1>iOS preparation HTTP fixture</h1><label>工作区<select aria-label="测试工作区" value={ws} onChange={e=>setWS(e.target.value)}><option>workspace-A</option><option>workspace-B</option></select></label><label>设备<select aria-label="测试设备" value={id} onChange={e=>setID(e.target.value)}><option>A</option><option>B</option></select></label><label>运行环境<select aria-label="测试运行环境" value={kind} onChange={e=>setKind(e.target.value)}><option>simulator</option><option>physical</option></select></label><label>会话状态<select aria-label="测试会话状态" value={status} onChange={e=>setStatus(e.target.value)}><option>active</option><option>borrowed</option><option>ended</option><option>foreign-route</option></select></label>
    <label><input aria-label="在线" type="checkbox" checked={online} onChange={e=>setOnline(e.target.checked)}/>在线</label><label><input aria-label="新代际" type="checkbox" checked={next} onChange={e=>setNext(e.target.checked)}/>新代际</label><label><input aria-label="完整Network页面" type="checkbox" checked={full} onChange={e=>setFull(e.target.checked)}/>完整Network页面</label><button onClick={()=>setMounted(value=>!value)}>{mounted?'卸载准备面板':'挂载准备面板'}</button>
    {mounted&&(full?<NetworkPage workspace={ws} devices={[data.device]} sessions={[data.session]} online={online} perform={async fn=>{try{return await fn();}catch{return undefined;}}}/>:<><IOSNetworkPreparation workspace={ws} session={data.session} device={data.device} route={data.route} online={online}/><IOSPreparationHistory workspace={ws} online={online}/></>)}</main>;}
    createRoot(document.getElementById('root')).render(<React.StrictMode><App/></React.StrictMode>);`,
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
        const value = await (custom ? custom(request) : standard(request));
        res.setHeader("content-type", "application/json");
        if (value === DROP) {
          res.end("{");
          return;
        }
        res.end(
          JSON.stringify(
            value?.failure
              ? { error: { code: value.failure, message: value.failure } }
              : { result: value },
          ),
        );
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
    } catch (cause) {
      res.setHeader("content-type", "application/json");
      res.end(
        JSON.stringify({
          error: { code: cause.message, message: cause.message },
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
async function received(predicate, from = 0) {
  for (;;) {
    const value = requests.slice(from).find(predicate);
    if (value) return value;
    await once(wire, "request", { signal: AbortSignal.timeout(10000) });
  }
}
async function view(handler) {
  requests = [];
  plans = new Map();
  receipts = new Map();
  custom = handler;
  serial = 0;
  activeGeneration = false;
  const errors = [],
    context = await browser.newContext({
      viewport: { width: 1400, height: 1100 },
    }),
    page = await context.newPage();
  page.on("pageerror", (cause) => errors.push(cause.message));
  await page.goto(origin);
  const panel = page.getByRole("region", { name: "iOS 网络准备", exact: true });
  await panel
    .getByRole("option", { name: "second.app", exact: true })
    .waitFor({ state: "attached" });
  return { page, panel, errors, close: () => context.close() };
}
async function choose(ui, { physical = false } = {}) {
  if (physical) {
    await ui.page
      .getByRole("combobox", { name: "测试运行环境" })
      .selectOption("physical");
    await ui.panel
      .getByRole("option", { name: "second.app", exact: true })
      .waitFor({ state: "attached" });
  }
  await ui.panel
    .getByRole("combobox", { name: "准备目标 App" })
    .selectOption("second.app");
  if (physical)
    await ui.panel
      .getByRole("textbox", { name: "准备材料 HTTPS 地址" })
      .fill("https://approved.example/preparation");
  else {
    await ui.panel
      .getByRole("button", { name: "读取 Mac primary services", exact: true })
      .click();
    await ui.panel.getByRole("checkbox", { name: /Primary Wi-Fi/ }).check();
    await ui.panel.getByRole("checkbox", { name: /Primary Ethernet/ }).check();
  }
}
async function create(ui) {
  const from = requests.length;
  await ui.panel
    .getByRole("button", { name: "创建准备计划", exact: true })
    .click();
  const request = await received(
    (item) => item.method === "network.iosPreparation.plan",
    from,
  );
  const value = plans.get(
    receipts.get(request.requestId)?.result?.result?.plan?.id ||
      [...plans.keys()].at(-1),
  );
  if (value) await ui.panel.getByText(value.plan.id, { exact: true }).waitFor();
  return { request, value };
}
async function query(ui) {
  await ui.panel
    .getByRole("button", { name: "只读核查原准备请求／计划", exact: true })
    .click();
}
async function originalPanel(ui, planId) {
  const history = ui.page.getByRole("region", {
    name: "待核对的原代理计划",
    exact: true,
  });
  const row = history.locator("details").filter({
    has: ui.page
      .locator("summary")
      .filter({ hasText: new RegExp("^" + planId + " ·") }),
  });
  await row.locator("summary").click();
  return row.getByRole("region", { name: "原 iOS 代理计划", exact: true });
}
async function originalQuery(panel) {
  await panel
    .getByRole("button", { name: "只读核查原准备请求／计划", exact: true })
    .click();
}
test("HTTP simulator requires explicit exact primary services from snapshot and shows separate preparation facts/materials", async () => {
  const ui = await view();
  try {
    await ui.panel
      .getByRole("combobox", { name: "准备目标 App" })
      .selectOption("second.app");
    assert.equal(
      await ui.panel
        .getByRole("button", { name: "创建准备计划", exact: true })
        .isDisabled(),
      true,
    );
    await ui.panel
      .getByRole("button", { name: "读取 Mac primary services", exact: true })
      .click();
    await ui.panel.getByRole("checkbox", { name: /Primary Wi-Fi/ }).waitFor();
    assert.equal(await ui.panel.getByRole("checkbox").count(), 2);
    assert.equal(
      await ui.panel
        .getByRole("checkbox", { name: /Primary Wi-Fi/ })
        .isChecked(),
      false,
    );
    assert.equal(
      await ui.panel
        .getByRole("checkbox", { name: /Primary Ethernet/ })
        .isChecked(),
      false,
    );
    assert.equal(await ui.panel.getByText(/Inactive VPN/).count(), 0);
    await ui.panel.getByRole("checkbox", { name: /Primary Wi-Fi/ }).check();
    assert.equal(
      await ui.panel
        .getByRole("button", { name: "创建准备计划", exact: true })
        .isDisabled(),
      true,
    );
    await ui.panel.getByRole("checkbox", { name: /Primary Ethernet/ }).check();
    const { request, value } = await create(ui);
    assert.equal(request.params.appId, "second.app");
    assert.deepEqual(request.params.serviceIds, primary);
    assert.deepEqual(
      requests.find((item) => item.method === "network.iosPreparation.snapshot")
        .params,
      {},
    );
    await query(ui);
    await received((item) => item.method === "network.iosPreparation.get");
    await ui.panel
      .getByRole("button", { name: "读取原计划材料", exact: true })
      .click();
    await ui.panel
      .getByRole("link", { name: "capture.mobileconfig", exact: true })
      .waitFor();
    const download = await Promise.all([
      ui.page.waitForEvent("download"),
      ui.panel.getByRole("link", { name: "ca.cer", exact: true }).click(),
    ]);
    assert.equal(
      await readFile(await download[0].path(), "utf8"),
      "PUBLIC_CA_BYTES_1",
    );
    assert.match(await ui.panel.innerText(), /目标 App TLS\s+未证明/);
    assert.match(await ui.panel.innerText(), /未签名，请审阅/);
    await ui.panel
      .getByRole("button", { name: "验证原计划读回事实", exact: true })
      .click();
    await received((item) => item.method === "network.iosPreparation.verify");
    await ui.panel
      .getByRole("button", { name: "关闭／恢复原计划", exact: true })
      .click();
    await ui.panel.getByText(/closed/).waitFor();
    const stored = await ui.page.evaluate(() =>
      JSON.stringify({ ...localStorage }),
    );
    assert.ok(stored.includes(value.plan.id));
    assert.doesNotMatch(
      stored,
      /PUBLIC_CA|PUBLIC_PROFILE|caDer|guideHtml|mobileconfig|ProxyAutoConfig/,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP physical manual preparation uses empty serviceIds and never claims Mac writes, CA trust or App TLS", async () => {
  const ui = await view();
  try {
    await choose(ui, { physical: true });
    assert.equal(
      await ui.panel
        .getByRole("button", { name: "读取 Mac primary services", exact: true })
        .count(),
      0,
    );
    const { request } = await create(ui);
    assert.deepEqual(request.params.serviceIds, []);
    assert.equal(
      request.params.deliveryUrl,
      "https://approved.example/preparation",
    );
    await ui.panel
      .getByRole("button", {
        name: "登记手动配置计划（不写 Mac）",
        exact: true,
      })
      .click();
    await ui.panel.getByText(/manual_pending/).waitFor();
    assert.equal(
      requests.filter(
        (item) => item.method === "network.iosPreparation.snapshot",
      ).length,
      0,
    );
    await ui.panel
      .getByRole("button", { name: "读取原计划材料", exact: true })
      .click();
    await ui.panel
      .getByRole("img", { name: "原计划批准的材料页面二维码" })
      .waitFor();
    await ui.panel
      .getByRole("button", { name: "验证原计划读回事实", exact: true })
      .click();
    await received((item) => item.method === "network.iosPreparation.verify");
    await ui.panel
      .getByRole("button", { name: "关闭／恢复原计划", exact: true })
      .click();
    await ui.panel.getByText(/restore_pending/).waitFor();
    assert.match(await ui.panel.innerText(), /代理配置\s+未证明/);
    assert.match(await ui.panel.innerText(), /证书信任\s+未证明/);
    assert.match(await ui.panel.innerText(), /目标 App TLS\s+未证明/);
    assert.match(await ui.panel.innerText(), /恢复原配置\s+未证明/);
    await mkdir(resolve("../.checks/studio"), { recursive: true });
    await ui.page.screenshot({
      path: resolve("../.checks/studio/studio-ios-network-preparation.png"),
      fullPage: true,
    });
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP nil writer apply reports exact failure, keeps original request and never displays system-write success", async () => {
  const ui = await view();
  try {
    await choose(ui);
    await create(ui);
    const apply = ui.panel.getByRole("button", {
      name: "按明确授权申请应用计划",
      exact: true,
    });
    assert.equal(await apply.isDisabled(), true);
    await ui.panel.getByRole("checkbox", { name: /我授权此 plan/ }).check();
    await apply.click();
    await ui.panel
      .getByRole("alert")
      .filter({ hasText: "IOS_MAC_PROXY_WRITER_NOT_DEPLOYED" })
      .waitFor();
    const original = requests.find(
      (item) => item.method === "network.iosPreparation.apply",
    );
    await ui.panel.getByText(original.requestId, { exact: true }).waitFor();
    assert.equal(await apply.isDisabled(), true);
    assert.match(await ui.panel.innerText(), /代理配置\s+未证明/);
    await query(ui);
    await received(
      (item) =>
        item.method === "request.status" &&
        item.params.requestId === original.requestId,
    );
    await ui.panel
      .getByText(original.requestId, { exact: true })
      .waitFor({ state: "detached" });
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.apply")
        .length,
      1,
    );
    assert.match(
      await ui.panel.innerText(),
      /IOS_MAC_PROXY_WRITER_NOT_DEPLOYED/,
    );
    assert.doesNotMatch(await ui.panel.innerText(), /已读回验证/);
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP lost plan reply recovers only original request.status and original plan.get", async () => {
  let original;
  const ui = await view(async (request) => {
    if (request.method === "network.iosPreparation.plan") {
      original = request;
      await standard(request);
      return DROP;
    }
    return standard(request);
  });
  try {
    await choose(ui);
    await ui.panel
      .getByRole("button", { name: "创建准备计划", exact: true })
      .click();
    await ui.panel
      .getByRole("alert")
      .filter({ hasText: /原请求已保留/ })
      .waitFor();
    await ui.panel.getByText(original.requestId, { exact: true }).waitFor();
    await query(ui);
    const planned = receipts.get(original.requestId).result.result;
    await ui.panel.getByText(planned.plan.id, { exact: true }).waitFor();
    assert.deepEqual(
      requests.find((item) => item.method === "request.status").params,
      { method: "network.iosPreparation.plan", requestId: original.requestId },
    );
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.plan")
        .length,
      1,
    );
    assert.deepEqual(
      requests.find((item) => item.method === "network.iosPreparation.get")
        .params,
      { planId: planned.plan.id },
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP unknown apply survives unmount, status/get remain readonly and incomplete never becomes configured", async () => {
  let original;
  const ui = await view(async (request) => {
    if (request.method === "network.iosPreparation.apply") {
      original = request;
      const value = plans.get(request.params.planId);
      value.state = "unresolved";
      value.operation = "apply";
      return DROP;
    }
    return standard(request);
  });
  try {
    await choose(ui);
    await create(ui);
    await ui.panel.getByRole("checkbox", { name: /我授权此 plan/ }).check();
    await ui.panel
      .getByRole("button", { name: "按明确授权申请应用计划", exact: true })
      .click();
    await ui.panel
      .getByRole("alert")
      .filter({ hasText: /原请求已保留/ })
      .waitFor();
    await query(ui);
    await ui.panel.getByText(/unresolved/).waitFor();
    await ui.panel.getByText(original.requestId, { exact: true }).waitFor();
    await ui.page
      .getByRole("button", { name: "卸载准备面板", exact: true })
      .click();
    const stored = await ui.page.evaluate(() =>
      JSON.stringify({ ...localStorage }),
    );
    assert.ok(stored.includes(original.requestId));
    assert.doesNotMatch(stored, /caDer|PUBLIC_CA|guideHtml/);
    await ui.page
      .getByRole("button", { name: "挂载准备面板", exact: true })
      .click();
    await ui.panel.getByText(original.requestId, { exact: true }).waitFor();
    complete(original, plans.get(original.params.planId));
    await query(ui);
    await ui.panel.getByText(/unresolved/).waitFor();
    await ui.panel
      .getByText(original.requestId, { exact: true })
      .waitFor({ state: "detached" });
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.apply")
        .length,
      1,
    );
    assert.equal(
      await ui.panel
        .getByRole("button", { name: "按明确授权申请应用计划", exact: true })
        .isDisabled(),
      true,
    );
    assert.match(await ui.panel.innerText(), /目标 App TLS\s+未证明/);
    assert.match(await ui.panel.innerText(), /代理配置\s+未证明/);
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP lost close is retained across leave/return, never reclosed or marked restored before original proof", async () => {
  let original;
  const ui = await view(async (request) => {
    if (request.method === "network.iosPreparation.close") {
      original = request;
      const value = plans.get(request.params.planId);
      value.state = "unresolved";
      value.operation = "restore";
      return DROP;
    }
    return standard(request);
  });
  try {
    await choose(ui);
    const { value } = await create(ui);
    await ui.panel
      .getByRole("button", { name: "关闭／恢复原计划", exact: true })
      .click();
    await ui.panel
      .getByRole("alert")
      .filter({ hasText: /原请求已保留/ })
      .waitFor();
    await ui.page.getByRole("combobox", { name: "测试设备" }).selectOption("B");
    await ui.panel
      .getByRole("option", { name: "second.app", exact: true })
      .waitFor({ state: "attached" });
    assert.doesNotMatch(await ui.panel.innerText(), new RegExp(value.plan.id));
    await ui.page.getByRole("combobox", { name: "测试设备" }).selectOption("A");
    await ui.panel.getByText(original.requestId, { exact: true }).waitFor();
    await query(ui);
    await ui.panel.getByText(/unresolved/).waitFor();
    assert.match(await ui.panel.innerText(), /恢复原配置\s+未证明/);
    value.state = "closed";
    value.restoreVerified = true;
    complete(original, value);
    await query(ui);
    await ui.panel
      .getByText(original.requestId, { exact: true })
      .waitFor({ state: "detached" });
    assert.match(await ui.panel.innerText(), /恢复原配置\s+已验证/);
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.close")
        .length,
      1,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP A→B→A late plan callback cannot overwrite a locator already reconciled by the returning visit", async () => {
  const opening = defer();
  let original, first;
  const ui = await view(async (request) => {
    if (
      request.method === "network.iosPreparation.plan" &&
      request.params.sessionId.includes("-A-simulator")
    ) {
      original = request;
      first = complete(request, planOf(request));
      return opening.promise;
    }
    return standard(request);
  });
  try {
    await choose(ui);
    await ui.panel
      .getByRole("button", { name: "创建准备计划", exact: true })
      .click();
    await received((item) => item === original);
    await ui.page.getByRole("combobox", { name: "测试设备" }).selectOption("B");
    await choose(ui);
    const b = await create(ui);
    assert.equal(b.value.plan.binding.deviceId, "B");
    await ui.page.getByRole("combobox", { name: "测试设备" }).selectOption("A");
    await ui.panel.getByText(original.requestId, { exact: true }).waitFor();
    await query(ui);
    await ui.panel.getByText(first.plan.id, { exact: true }).waitFor();
    const before = await ui.page.evaluate(() =>
      JSON.stringify({ ...localStorage }),
    );
    const response = ui.page.waitForResponse(
      (item) => item.request().postDataJSON()?.requestId === original.requestId,
    );
    opening.resolve(first);
    await (await response).finished();
    await ui.page.evaluate(
      () =>
        new Promise((done) =>
          requestAnimationFrame(() => requestAnimationFrame(done)),
        ),
    );
    assert.equal(
      await ui.page.evaluate(() => JSON.stringify({ ...localStorage })),
      before,
    );
    assert.doesNotMatch(
      await ui.panel.innerText(),
      new RegExp(b.value.plan.id),
    );
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.plan")
        .length,
      2,
    );
    assert.equal(await ui.panel.getByRole("alert").count(), 0);
    assert.deepEqual(ui.errors, []);
  } finally {
    opening.resolve({});
    await ui.close();
  }
});

test("HTTP foreign binding receipt is rejected and never authorizes apply/materials", async () => {
  const ui = await view(async (request) => {
    if (request.method === "network.iosPreparation.plan") {
      const value = planOf(request);
      value.plan.binding.appId = "foreign.app";
      return complete(request, value);
    }
    return standard(request);
  });
  try {
    await choose(ui);
    await ui.panel
      .getByRole("button", { name: "创建准备计划", exact: true })
      .click();
    await ui.panel
      .getByRole("alert")
      .filter({ hasText: /回执不属于原会话/ })
      .waitFor();
    assert.equal(
      await ui.panel
        .getByRole("button", { name: "读取原计划材料", exact: true })
        .count(),
      0,
    );
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.apply")
        .length,
      0,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP failure to retain mutation locator prevents plan dispatch", async () => {
  const ui = await view();
  try {
    await choose(ui);
    await ui.page.evaluate(() => {
      Storage.prototype.setItem = function () {
        throw Error("metadata unavailable");
      };
    });
    await ui.panel
      .getByRole("button", { name: "创建准备计划", exact: true })
      .click();
    await ui.panel
      .getByRole("alert")
      .filter({ hasText: "metadata unavailable" })
      .waitFor();
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.plan")
        .length,
      0,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP accepted-plan metadata failure retains the original request for readonly recovery", async () => {
  const ui = await view();
  try {
    await choose(ui);
    await ui.page.evaluate(() => {
      window.originalSet = Storage.prototype.setItem;
      let failed = false;
      Storage.prototype.setItem = function (key, value) {
        if (
          key.startsWith("vilox:ios-network-preparation:") &&
          JSON.parse(value).planId &&
          !failed
        ) {
          failed = true;
          throw Error("plan metadata write failed");
        }
        return window.originalSet.call(this, key, value);
      };
    });
    await ui.panel
      .getByRole("button", { name: "创建准备计划", exact: true })
      .click();
    await ui.panel
      .getByRole("alert")
      .filter({ hasText: "plan metadata write failed" })
      .waitFor();
    const original = requests.find(
      (item) => item.method === "network.iosPreparation.plan",
    );
    await ui.panel.getByText(original.requestId, { exact: true }).waitFor();
    await query(ui);
    await ui.panel.getByText("plan-1", { exact: true }).waitFor();
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.plan")
        .length,
      1,
    );
    assert.deepEqual(
      requests.find((item) => item.method === "request.status").params,
      { method: "network.iosPreparation.plan", requestId: original.requestId },
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP workspace switch rejects late materials, retains each exact plan and never imports certificates from another scope", async () => {
  const late = defer();
  let original;
  const ui = await view(async (request) => {
    if (
      request.method === "network.iosPreparation.materials" &&
      request.workspaceId === "workspace-A"
    ) {
      original = request;
      return late.promise;
    }
    return standard(request);
  });
  try {
    await choose(ui);
    const a = await create(ui);
    await ui.panel
      .getByRole("button", { name: "读取原计划材料", exact: true })
      .click();
    await received((item) => item === original);
    await ui.page
      .getByRole("combobox", { name: "测试工作区" })
      .selectOption("workspace-B");
    await choose(ui);
    const b = await create(ui);
    const response = ui.page.waitForResponse(
      (item) => item.request().postDataJSON()?.requestId === original.requestId,
    );
    late.resolve(await standard(original));
    await (await response).finished();
    await ui.page.evaluate(
      () =>
        new Promise((done) =>
          requestAnimationFrame(() => requestAnimationFrame(done)),
        ),
    );
    assert.equal(
      await ui.panel
        .getByRole("link", { name: "capture.mobileconfig", exact: true })
        .count(),
      0,
    );
    assert.doesNotMatch(
      await ui.panel.innerText(),
      new RegExp(a.value.plan.id),
    );
    assert.ok((await ui.panel.innerText()).includes(b.value.plan.id));
    await ui.page
      .getByRole("combobox", { name: "测试工作区" })
      .selectOption("workspace-A");
    await ui.panel.getByText(a.value.plan.id, { exact: true }).waitFor();
    assert.equal(
      await ui.panel
        .getByRole("link", { name: "capture.mobileconfig", exact: true })
        .count(),
      0,
    );
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.plan")
        .length,
      2,
    );
    assert.doesNotMatch(
      await ui.page.evaluate(() => JSON.stringify({ ...localStorage })),
      /caDer|PUBLIC_CA|PUBLIC_PROFILE|guideHtml/,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    late.resolve({});
    await ui.close();
  }
});

test("HTTP offline ABA discards an old Mac snapshot and requires a new explicit primary service review", async () => {
  const late = defer();
  let original;
  const ui = await view(async (request) => {
    if (request.method === "network.iosPreparation.snapshot" && !original) {
      original = request;
      return late.promise;
    }
    return standard(request);
  });
  try {
    await ui.panel
      .getByRole("combobox", { name: "准备目标 App" })
      .selectOption("second.app");
    await ui.panel
      .getByRole("button", { name: "读取 Mac primary services", exact: true })
      .click();
    await received((item) => item === original);
    await ui.page
      .getByRole("checkbox", { name: "在线", exact: true })
      .uncheck();
    await ui.page.getByRole("checkbox", { name: "在线", exact: true }).check();
    const response = ui.page.waitForResponse(
      (item) => item.request().postDataJSON()?.requestId === original.requestId,
    );
    late.resolve(snapshot);
    await (await response).finished();
    await ui.page.evaluate(
      () =>
        new Promise((done) =>
          requestAnimationFrame(() => requestAnimationFrame(done)),
        ),
    );
    assert.equal(
      await ui.panel.getByRole("checkbox", { name: /Primary/ }).count(),
      0,
    );
    assert.equal(
      await ui.panel
        .getByRole("button", { name: "创建准备计划", exact: true })
        .isDisabled(),
      true,
    );
    await ui.panel
      .getByRole("button", { name: "读取 Mac primary services", exact: true })
      .click();
    await ui.panel.getByRole("checkbox", { name: /Primary Wi-Fi/ }).waitFor();
    assert.equal(
      await ui.panel
        .getByRole("checkbox", { name: /Primary Wi-Fi/ })
        .isChecked(),
      false,
    );
    assert.equal(
      requests.filter(
        (item) => item.method === "network.iosPreparation.snapshot",
      ).length,
      2,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    late.resolve({});
    await ui.close();
  }
});

test("HTTP NetworkPage mounts preparation only for selected live exact iOS manual route, never historical or borrowed", async () => {
  const ui = await view();
  try {
    await ui.page
      .getByRole("checkbox", { name: "完整Network页面", exact: true })
      .check();
    assert.equal(await ui.panel.count(), 0);
    await ui.page
      .getByRole("button")
      .filter({ hasText: /Fixture iOS A.*127\.0\.0\.1:8100/s })
      .first()
      .click();
    await ui.panel
      .getByRole("heading", { name: "iOS 网络准备", exact: true })
      .waitFor();
    await ui.page
      .getByRole("button")
      .filter({ hasText: /手工保存 · 已封存/ })
      .click();
    await ui.panel.waitFor({ state: "detached" });
    await ui.page
      .getByRole("combobox", { name: "测试会话状态" })
      .selectOption("borrowed");
    await ui.page
      .getByRole("button")
      .filter({ hasText: /Fixture iOS A.*127\.0\.0\.1:8100/s })
      .first()
      .click();
    assert.equal(await ui.panel.count(), 0);
    await ui.page
      .getByRole("combobox", { name: "测试会话状态" })
      .selectOption("ended");
    assert.equal(await ui.panel.count(), 0);
    assert.equal(
      requests.filter((item) =>
        item.method.startsWith("network.iosPreparation."),
      ).length,
      0,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP original plan survives route/boot/generation replacement, closes only its bound ID and leaves the new plan intact", async () => {
  const ui = await view();
  try {
    await choose(ui);
    const old = await create(ui);
    activeGeneration = true;
    await ui.page
      .getByRole("checkbox", { name: "新代际", exact: true })
      .check();
    await choose(ui);
    const fresh = await create(ui);
    assert.equal(fresh.value.plan.binding.sessionGeneration, "8");
    assert.ok(fresh.value.plan.binding.bootIdentity.endsWith("-next"));
    await ui.page
      .getByRole("checkbox", { name: "完整Network页面", exact: true })
      .check();
    const original = await originalPanel(ui, old.value.plan.id);
    const from = requests.length;
    assert.equal(
      await original
        .getByRole("button", { name: "创建准备计划", exact: true })
        .count(),
      0,
    );
    assert.equal(
      await original
        .getByRole("button", { name: "按明确授权申请应用计划", exact: true })
        .count(),
      0,
    );
    assert.equal(
      await original
        .getByRole("button", { name: "验证原计划读回事实", exact: true })
        .count(),
      0,
    );
    await originalQuery(original);
    await original.getByText(old.value.plan.id, { exact: true }).waitFor();
    assert.match(await original.innerText(), /原代次 7/);
    assert.doesNotMatch(await original.innerText(), /-next/);
    assert.equal(
      await original
        .getByRole("button", { name: "清除已关闭计划的本机定位", exact: true })
        .isDisabled(),
      true,
    );
    await original
      .getByRole("button", { name: "读取原计划材料", exact: true })
      .click();
    await original
      .getByRole("link", { name: "capture.mobileconfig", exact: true })
      .waitFor();
    await original
      .getByRole("button", { name: "关闭／恢复原计划", exact: true })
      .click();
    await original.getByText(/closed/).waitFor();
    assert.deepEqual(
      requests.find((item) => item.method === "network.iosPreparation.close")
        .params,
      { planId: old.value.plan.id },
    );
    assert.ok(
      requests
        .slice(from)
        .every((item) =>
          [
            "network.iosPreparation.get",
            "network.iosPreparation.materials",
            "network.iosPreparation.close",
          ].includes(item.method),
        ),
    );
    assert.equal(plans.get(fresh.value.plan.id).state, "planned");
    await ui.page.screenshot({
      path: resolve("../.checks/studio/studio-ios-original-plan-cleanup.png"),
      fullPage: true,
    });
    await ui.page.evaluate(() => {
      window.originalRemove = Storage.prototype.removeItem;
      Storage.prototype.removeItem = function (key) {
        if (key.startsWith("vilox:ios-network-preparation:"))
          throw Error("locator delete failed");
        return window.originalRemove.call(this, key);
      };
    });
    await original
      .getByRole("button", { name: "清除已关闭计划的本机定位", exact: true })
      .click();
    await original
      .getByRole("alert")
      .filter({ hasText: "locator delete failed" })
      .waitFor();
    assert.ok(
      (
        await ui.page.evaluate(() => JSON.stringify({ ...localStorage }))
      ).includes(old.value.plan.id),
    );
    await ui.page.evaluate(() => {
      Storage.prototype.removeItem = window.originalRemove;
    });
    await original
      .getByRole("button", { name: "清除已关闭计划的本机定位", exact: true })
      .click();
    await original.waitFor({ state: "detached" });
    const stored = await ui.page.evaluate(() =>
      JSON.stringify({ ...localStorage }),
    );
    assert.ok(stored.includes(fresh.value.plan.id));
    assert.ok(!stored.includes(old.value.plan.id));
    await ui.page
      .getByRole("checkbox", { name: "完整Network页面", exact: true })
      .uncheck();
    await ui.panel.getByText(fresh.value.plan.id, { exact: true }).waitFor();
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.close")
        .length,
      1,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP old-scope unknown apply retains original ID through workspace/offline changes and cannot close until complete", async () => {
  let originalRequest;
  const ui = await view(async (request) => {
    if (request.method === "network.iosPreparation.apply") {
      originalRequest = request;
      const value = plans.get(request.params.planId);
      value.state = "unresolved";
      value.operation = "apply";
      return DROP;
    }
    return standard(request);
  });
  try {
    await choose(ui);
    const old = await create(ui);
    await ui.panel.getByRole("checkbox", { name: /我授权此 plan/ }).check();
    await ui.panel
      .getByRole("button", { name: "按明确授权申请应用计划", exact: true })
      .click();
    await ui.panel
      .getByRole("alert")
      .filter({ hasText: /原请求已保留/ })
      .waitFor();
    activeGeneration = true;
    await ui.page
      .getByRole("checkbox", { name: "新代际", exact: true })
      .check();
    let original = await originalPanel(ui, old.value.plan.id);
    await original
      .getByText(originalRequest.requestId, { exact: true })
      .waitFor();
    await originalQuery(original);
    await original.getByText(/unresolved/).waitFor();
    assert.equal(
      await original
        .getByRole("button", { name: "关闭／恢复原计划", exact: true })
        .isDisabled(),
      true,
    );
    const beforeOffline = requests.length;
    await ui.page
      .getByRole("checkbox", { name: "在线", exact: true })
      .uncheck();
    assert.equal(
      await original
        .getByRole("button", { name: "只读核查原准备请求／计划", exact: true })
        .isDisabled(),
      true,
    );
    assert.equal(requests.length, beforeOffline);
    await ui.page.getByRole("checkbox", { name: "在线", exact: true }).check();
    await ui.page
      .getByRole("combobox", { name: "测试工作区" })
      .selectOption("workspace-B");
    assert.equal(
      await ui.page
        .getByRole("region", { name: "原 iOS 代理计划", exact: true })
        .count(),
      0,
    );
    assert.ok(
      (
        await ui.page.evaluate(() => JSON.stringify({ ...localStorage }))
      ).includes(originalRequest.requestId),
    );
    await ui.page
      .getByRole("combobox", { name: "测试工作区" })
      .selectOption("workspace-A");
    original = await originalPanel(ui, old.value.plan.id);
    await original
      .getByText(originalRequest.requestId, { exact: true })
      .waitFor();
    complete(originalRequest, plans.get(old.value.plan.id));
    await originalQuery(original);
    await original
      .getByText(originalRequest.requestId, { exact: true })
      .waitFor({ state: "detached" });
    await original
      .getByRole("button", { name: "关闭／恢复原计划", exact: true })
      .click();
    await original.getByText(/closed/).waitFor();
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.apply")
        .length,
      1,
    );
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.close")
        .length,
      1,
    );
    assert.ok(
      requests
        .filter((item) => item.method === "request.status")
        .every((item) => item.params.requestId === originalRequest.requestId),
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP original pending plan request can only query its original receipt after a generation change", async () => {
  let originalRequest, value;
  const ui = await view(async (request) => {
    if (request.method === "network.iosPreparation.plan") {
      originalRequest = request;
      value = planOf(request);
      return DROP;
    }
    return standard(request);
  });
  try {
    await choose(ui);
    await ui.panel
      .getByRole("button", { name: "创建准备计划", exact: true })
      .click();
    await ui.panel
      .getByRole("alert")
      .filter({ hasText: /原请求已保留/ })
      .waitFor();
    activeGeneration = true;
    await ui.page
      .getByRole("checkbox", { name: "新代际", exact: true })
      .check();
    const history = ui.page.getByRole("region", {
      name: "待核对的原代理计划",
      exact: true,
    });
    await history
      .locator("summary")
      .filter({ hasText: /原计划请求待核查/ })
      .click();
    const original = history.getByRole("region", {
      name: "原 iOS 代理计划",
      exact: true,
    });
    await originalQuery(original);
    await original
      .getByRole("status")
      .filter({ hasText: originalRequest.requestId })
      .waitFor();
    assert.equal(
      await original
        .getByRole("button", { name: "关闭／恢复原计划", exact: true })
        .count(),
      0,
    );
    complete(originalRequest, value);
    await originalQuery(original);
    await original.getByText(value.plan.id, { exact: true }).waitFor();
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.plan")
        .length,
      1,
    );
    assert.ok(
      requests
        .filter((item) => item.method === "request.status")
        .every((item) => item.params.requestId === originalRequest.requestId),
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP original get/list/storage errors leave the locator visible and storage failure prevents close dispatch", async () => {
  let denyRead = false;
  const ui = await view(async (request) => {
    if (denyRead && request.method === "network.iosPreparation.get")
      return error("ORIGINAL_PLAN_READ_FAILED");
    return standard(request);
  });
  try {
    await choose(ui);
    const old = await create(ui);
    activeGeneration = true;
    await ui.page
      .getByRole("checkbox", { name: "新代际", exact: true })
      .check();
    const original = await originalPanel(ui, old.value.plan.id);
    denyRead = true;
    await originalQuery(original);
    await original
      .getByRole("alert")
      .filter({ hasText: "ORIGINAL_PLAN_READ_FAILED" })
      .waitFor();
    assert.equal(
      await original
        .getByRole("button", { name: "清除已关闭计划的本机定位", exact: true })
        .count(),
      0,
    );
    denyRead = false;
    await originalQuery(original);
    await original.getByText(old.value.plan.id, { exact: true }).waitFor();
    await ui.page.evaluate(() => {
      window.originalSet = Storage.prototype.setItem;
      Storage.prototype.setItem = function (key, value) {
        if (
          key.startsWith("vilox:ios-network-preparation:") &&
          JSON.parse(value).pending?.kind === "close"
        )
          throw Error("close locator storage failed");
        return window.originalSet.call(this, key, value);
      };
    });
    await original
      .getByRole("button", { name: "关闭／恢复原计划", exact: true })
      .click();
    await original
      .getByRole("alert")
      .filter({ hasText: "close locator storage failed" })
      .waitFor();
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.close")
        .length,
      0,
    );
    await ui.page.evaluate(() => {
      Storage.prototype.setItem = window.originalSet;
      window.originalKey = Storage.prototype.key;
      Storage.prototype.key = function () {
        throw Error("listing unavailable");
      };
    });
    const history = ui.page.getByRole("region", {
      name: "待核对的原代理计划",
      exact: true,
    });
    await history
      .getByRole("button", { name: "刷新本机原计划定位", exact: true })
      .click();
    await history
      .getByRole("alert")
      .filter({ hasText: /列表不可读取/ })
      .waitFor();
    assert.equal(await original.count(), 1);
    await ui.page.evaluate(() => {
      Storage.prototype.key = window.originalKey;
    });
    await history
      .getByRole("button", { name: "刷新本机原计划定位", exact: true })
      .click();
    assert.ok(
      (
        await ui.page.evaluate(() => JSON.stringify({ ...localStorage }))
      ).includes(old.value.plan.id),
    );
    assert.equal(await original.count(), 1);
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP old-scope unknown close never dispatches another close and local cleanup waits for original closed proof", async () => {
  let originalRequest;
  const ui = await view(async (request) => {
    if (request.method === "network.iosPreparation.close") {
      originalRequest = request;
      const value = plans.get(request.params.planId);
      value.state = "unresolved";
      value.operation = "restore";
      return DROP;
    }
    return standard(request);
  });
  try {
    await choose(ui);
    const old = await create(ui);
    await ui.panel
      .getByRole("button", { name: "关闭／恢复原计划", exact: true })
      .click();
    await ui.panel
      .getByRole("alert")
      .filter({ hasText: /原请求已保留/ })
      .waitFor();
    activeGeneration = true;
    await ui.page
      .getByRole("checkbox", { name: "新代际", exact: true })
      .check();
    const original = await originalPanel(ui, old.value.plan.id);
    await originalQuery(original);
    await original.getByText(/unresolved/).waitFor();
    assert.equal(
      await original
        .getByRole("button", { name: "关闭／恢复原计划", exact: true })
        .isDisabled(),
      true,
    );
    assert.equal(
      await original
        .getByRole("button", { name: "清除已关闭计划的本机定位", exact: true })
        .isDisabled(),
      true,
    );
    assert.ok(
      (
        await ui.page.evaluate(() => JSON.stringify({ ...localStorage }))
      ).includes(originalRequest.requestId),
    );
    const value = plans.get(old.value.plan.id);
    value.state = "closed";
    value.restoreVerified = true;
    complete(originalRequest, value);
    await originalQuery(original);
    await original
      .getByText(originalRequest.requestId, { exact: true })
      .waitFor({ state: "detached" });
    assert.match(await original.innerText(), /恢复原配置\s+已验证/);
    assert.equal(
      requests.filter((item) => item.method === "network.iosPreparation.close")
        .length,
      1,
    );
    await original
      .getByRole("button", { name: "清除已关闭计划的本机定位", exact: true })
      .click();
    await original.waitFor({ state: "detached" });
    assert.ok(
      !(
        await ui.page.evaluate(() => JSON.stringify({ ...localStorage }))
      ).includes(old.value.plan.id),
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});
