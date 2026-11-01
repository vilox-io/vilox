// Actual React and production bridge over isolated HTTP; no devices or Engine.
import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { EventEmitter, once } from "node:events";
import { mkdtemp, readFile, rm, mkdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
const DROP = Symbol("lost reply"),
  wire = new EventEmitter();
const at = "2026-10-31T12:00:00Z";
let browser,
  server,
  directory,
  origin,
  requests,
  sessions,
  receipts,
  reads,
  custom,
  serial;
const catalog = [
  {
    pluginId: "private.decoder",
    pluginName: "Moss fixture",
    pluginVersion: "1.0.0",
    decoderId: "moss",
    title: "Live Moss",
    enabled: true,
    streaming: true,
  },
  {
    pluginId: "private.decoder",
    pluginName: "Moss fixture",
    pluginVersion: "2.0.0",
    decoderId: "moss",
    title: "Live Moss v2",
    enabled: true,
    streaming: true,
  },
  {
    pluginId: "private.decoder",
    pluginName: "Snapshot",
    pluginVersion: "1.0.0",
    decoderId: "snapshot",
    title: "Snapshot only",
    enabled: true,
    streaming: false,
  },
];
function contexts(workspace) {
  return [
    {
      contextId: "context-A",
      workspaceId: workspace,
      pluginId: "private.decoder",
      pluginVersion: "1.0.0",
      decoderId: "moss",
      hash: "a".repeat(64),
      evidenceId: "context-evidence-A",
    },
    {
      contextId: "context-B",
      workspaceId: workspace,
      pluginId: "private.decoder",
      pluginVersion: "1.0.0",
      decoderId: "moss",
      hash: "b".repeat(64),
      evidenceId: "context-evidence-B",
    },
    {
      contextId: "context-v2",
      workspaceId: workspace,
      pluginId: "private.decoder",
      pluginVersion: "2.0.0",
      decoderId: "moss",
      hash: "c".repeat(64),
      evidenceId: "context-evidence-v2",
    },
    {
      contextId: "foreign-context",
      workspaceId: "foreign-workspace",
      pluginId: "private.decoder",
      pluginVersion: "1.0.0",
      decoderId: "moss",
      hash: "d".repeat(64),
      evidenceId: "foreign-evidence",
    },
  ];
}
function defer() {
  let resolve;
  const promise = new Promise((done) => (resolve = done));
  return { promise, resolve };
}
function record(session, sequence, marker, options = {}) {
  return {
    sequence: String(sequence),
    evidenceId: "output-evidence-" + sequence,
    type: options.terminal ? "result" : "update",
    sourceSequence: "source-" + sequence,
    sourceEvidenceIds: ["raw-source-evidence-" + sequence],
    pending: !options.terminal,
    terminal: !!options.terminal,
    complete: !!options.complete,
    output: {
      schemaVersion: 1,
      flowId: session.flowId,
      status: options.status ?? "partial",
      sections: [
        {
          id: "frame",
          kind: "protobuf",
          title: "Moss frame",
          status: options.status ?? "partial",
          data: { marker, literal: "<script>never execute</script>" },
        },
      ],
    },
  };
}
function page(session, records = [], options = {}) {
  return {
    session: {
      ...session,
      ...(records.length
        ? {
            sourceSequence: records.at(-1).sourceSequence,
            outputCount: Number(options.high ?? records.at(-1).sequence),
            pending: records.at(-1).pending,
            complete: records.at(-1).complete,
            status: records.at(-1).output.status,
          }
        : {}),
      ...options.session,
    },
    records,
    highWatermark: String(options.high ?? records.at(-1)?.sequence ?? 0),
    nextCursor: options.next ?? "",
    resumeCursor:
      options.resume ??
      "resume:" + session.sessionId + ":" + (records.at(-1)?.sequence ?? 0),
  };
}
function openSession(request) {
  const context = contexts(request.workspaceId).find(
    (item) => item.contextId === request.params.contextId,
  );
  const session = {
    sessionId: "decode-session-" + ++serial,
    workspaceId: request.workspaceId,
    principalId: "original-principal",
    ...request.params,
    contextHash: context?.hash ?? "no-config-hash",
    ...(context ? { contextEvidenceId: context.evidenceId } : {}),
    manifestHash: "manifest-" + request.params.pluginVersion,
    initEvidenceId: "init-evidence-" + serial,
    resourceId: "resource-" + serial,
    sourceSequence: "0",
    createdAt: at,
    state: "open",
    status: "partial",
    outputCount: 0,
    pending: true,
    complete: false,
  };
  sessions.set(session.sessionId, session);
  return session;
}
function complete(request, result) {
  receipts.set(request.requestId, {
    status: "complete",
    result: { result },
    createdAt: at,
    resubmissionExpired: false,
  });
  return result;
}
async function standard(request) {
  if (request.method === "network.decoders") return catalog;
  if (request.method === "network.decoder.context.list")
    return contexts(request.workspaceId);
  if (request.method === "network.decodeStream.open")
    return complete(request, openSession(request));
  if (request.method === "network.decodeStream.read") {
    const session = sessions.get(request.params.sessionId);
    assert.ok(session, "known original session");
    assert.equal(session.workspaceId, request.workspaceId);
    if (session.state !== "open") return page(session);
    const held = defer();
    reads.push({ request, held });
    return held.promise;
  }
  if (request.method === "network.decodeStream.close") {
    const session = sessions.get(request.params.sessionId);
    assert.ok(session, "known close session");
    assert.equal(session.workspaceId, request.workspaceId);
    session.state = "closed";
    session.pending = false;
    return complete(request, { sessionId: session.sessionId, closed: true });
  }
  if (request.method === "request.status")
    return (
      receipts.get(request.params.requestId) ?? {
        status: "running",
        result: null,
        createdAt: at,
        resubmissionExpired: false,
      }
    );
  throw Error("UNEXPECTED_RPC:" + request.method);
}
async function received(predicate, afterIndex = 0) {
  for (;;) {
    const found = requests.slice(afterIndex).find(predicate);
    if (found) return found;
    await once(wire, "request", { signal: AbortSignal.timeout(10000) });
  }
}
async function readCall(sessionId, afterIndex = 0) {
  const request = await received(
    (item) =>
      item.method === "network.decodeStream.read" &&
      item.params.sessionId === sessionId,
    afterIndex,
  );
  while (!reads.some((item) => item.request === request))
    await new Promise((done) => setImmediate(done));
  return reads.find((item) => item.request === request);
}
before(async () => {
  if (!process.env.VILOX_PLAYWRIGHT_MODULE)
    throw Error("VILOX_PLAYWRIGHT_MODULE is required");
  const { chromium } = await import(
    pathToFileURL(process.env.VILOX_PLAYWRIGHT_MODULE).href
  );
  directory = await mkdtemp(join(tmpdir(), "vilox-stream-decoder-http-"));
  await build({
    stdin: {
      contents: `import React,{useState} from 'react';import{createRoot}from'react-dom/client';import{NetworkDecoderPanel}from'./src/features/NetworkDecoder';import{inspectStreamOwners}from'./src/features/StreamDecoder';import'./src/style.css';window.inspectStreamOwners=inspectStreamOwners;
    function App(){const[workspace,setWorkspace]=useState('workspace-A'),[flow,setFlow]=useState('flow-A'),[online,setOnline]=useState(true),[mounted,setMounted]=useState(true);return <main><h1>Stream decoder HTTP fixture</h1>
      <label>工作区<select aria-label="测试工作区" value={workspace} onChange={e=>setWorkspace(e.target.value)}><option>workspace-A</option><option>workspace-B</option></select></label>
      <label>流量<select aria-label="测试流量" value={flow} onChange={e=>setFlow(e.target.value)}><option>flow-A</option><option>flow-B</option><option>flow-C</option><option>flow-D</option></select></label>
      <label><input aria-label="在线" type="checkbox" checked={online} onChange={e=>setOnline(e.target.checked)}/>在线</label><button onClick={()=>setMounted(v=>!v)}>{mounted?'卸载解码面板':'挂载解码面板'}</button>
      {mounted&&<NetworkDecoderPanel workspace={workspace} flowId={flow} online={online}/>}</main>;}createRoot(document.getElementById('root')).render(<App/>);`,
      resolveDir: resolve("."),
      loader: "tsx",
    },
    outfile: join(directory, "app.js"),
    bundle: true,
    format: "esm",
    platform: "browser",
    define: { "import.meta.env.DEV": "false" },
    // Read-only test inspection of the production module's private owner cache.
    // No lifecycle behavior or exported production interface is replaced.
    plugins: [
      {
        name: "inspect-stream-owners",
        setup(builder) {
          builder.onLoad(
            { filter: /\/StreamDecoder\.tsx$/ },
            async ({ path }) => ({
              contents:
                (await readFile(path, "utf8")) +
                "\nexport const inspectStreamOwners = () => owners;\n",
              loader: "tsx",
              resolveDir: resolve("src/features"),
            }),
          );
        },
      },
    ],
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
        if (value === DROP) {
          // Deliver a truncated response body after mutation, so Chromium cannot
          // transparently retry a reused connection before receiving headers.
          res.setHeader("content-type", "application/json");
          res.end("{");
          return;
        }
        res.setHeader("content-type", "application/json");
        res.end(JSON.stringify({ result: value }));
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
async function view(handler) {
  requests = [];
  sessions = new Map();
  receipts = new Map();
  reads = [];
  serial = 0;
  custom = handler;
  const errors = [],
    context = await browser.newContext({
      viewport: { width: 1320, height: 1050 },
    }),
    page = await context.newPage();
  page.on("pageerror", (cause) => errors.push(cause.message));
  await page.goto(origin);
  await page
    .getByRole("option", { name: /Live Moss v2/ })
    .waitFor({ state: "attached" });
  const panel = page.getByRole("region", { name: "插件业务详情" }),
    stream = panel.getByRole("region", { name: "流式解码 Workbench" });
  return {
    page,
    panel,
    stream,
    errors,
    async close() {
      for (const item of reads) item.held.resolve(pageForClosed(item.request));
      await context.close();
    },
  };
}
function pageForClosed(request) {
  const session = sessions.get(request.params.sessionId);
  return page({ ...session, state: "closed", pending: false });
}
async function select(ui, version = "1.0.0", contextId) {
  await ui.page
    .getByRole("combobox", { name: "选择业务解码器" })
    .selectOption("private.decoder:" + version + ":moss");
  if (contextId) {
    const details = ui.page.locator("details").filter({
      has: ui.page.locator('select[aria-label="选择解码上下文"]'),
    });
    if (!(await details.evaluate((element) => element.open)))
      await details.locator("summary").click();
    await ui.page
      .getByRole("combobox", { name: "选择解码上下文" })
      .selectOption(contextId);
  }
}
async function start(ui) {
  await ui.stream
    .getByRole("button", { name: "开始流式解码", exact: true })
    .click();
  const request = await received(
    (item) => item.method === "network.decodeStream.open",
  );
  const session = sessions.get(
    receipts.get(request.requestId)?.result?.result?.sessionId ??
      [...sessions.keys()].at(-1),
  );
  await ui.stream.getByText(session.sessionId, { exact: true }).waitFor();
  return session;
}
async function delivered(ui, held, value) {
  const response = ui.page.waitForResponse(
    (item) =>
      item.request().postDataJSON()?.requestId === held.request.requestId,
  );
  held.held.resolve(value);
  await (await response).finished();
  await ui.page.evaluate(
    () =>
      new Promise((done) =>
        requestAnimationFrame(() => requestAnimationFrame(done)),
      ),
  );
}

test("HTTP catalog streaming=false cannot open and contexts remain one explicit installed-version selection", async () => {
  const ui = await view();
  try {
    await ui.page
      .getByRole("combobox", { name: "选择业务解码器" })
      .selectOption("private.decoder:1.0.0:snapshot");
    await ui.stream.getByText(/未声明流式能力/).waitFor();
    assert.equal(
      await ui.stream.getByRole("button", { name: "开始流式解码" }).count(),
      0,
    );
    assert.equal(
      requests.some((item) => item.method === "network.decodeStream.open"),
      false,
    );
    await select(ui, "1.0.0", "context-A");
    assert.equal(
      await ui.page
        .getByRole("combobox", { name: "选择解码上下文" })
        .locator('option[value="foreign-context"]')
        .count(),
      0,
    );
    const session = await start(ui);
    assert.equal(session.contextHash, "a".repeat(64));
    const sent = requests.find(
      (item) => item.method === "network.decodeStream.open",
    );
    assert.deepEqual(sent.params, {
      flowId: "flow-A",
      pluginId: "private.decoder",
      pluginVersion: "1.0.0",
      decoderId: "moss",
      contextId: "context-A",
    });
    assert.equal(
      requests.some((item) => item.method === "network.decoder.context.create"),
      false,
    );
  } finally {
    await ui.close();
  }
});
test("HTTP first frame arrives before EOF, next prefix resumes and terminal partial stays incomplete after process retirement", async () => {
  const ui = await view();
  try {
    await select(ui);
    const session = await start(ui),
      first = await readCall(session.sessionId);
    assert.equal(first.request.params.wait, true);
    assert.equal(Object.hasOwn(first.request.params, "cursor"), false);
    await delivered(
      ui,
      first,
      page(session, [record(session, 1, "first-before-EOF")], {
        resume: "live-prefix-1",
      }),
    );
    await ui.stream.getByText(/first-before-EOF/).waitFor();
    assert.match(await ui.stream.innerText(), /进程状态：open/);
    assert.match(await ui.stream.innerText(), /complete：false/);
    const next = await readCall(
      session.sessionId,
      requests.indexOf(first.request) + 1,
    );
    assert.equal(next.request.params.cursor, "live-prefix-1");
    assert.equal(next.request.params.wait, true);
    await delivered(
      ui,
      next,
      page(session, [record(session, 2, "next-prefix")], {
        high: 3,
        next: "fixed-high-3-after-2",
        resume: "live-prefix-2",
      }),
    );
    await ui.stream.getByText(/next-prefix/).waitFor();
    const fixed = await readCall(
      session.sessionId,
      requests.indexOf(next.request) + 1,
    );
    assert.equal(fixed.request.params.cursor, "fixed-high-3-after-2");
    session.state = "closed";
    session.pending = false;
    await delivered(
      ui,
      fixed,
      page(
        session,
        [record(session, 3, "truncated-terminal", { terminal: true })],
        { high: 3, resume: "live-prefix-3" },
      ),
    );
    await ui.stream.locator('[data-stream-record="3"]').waitFor();
    assert.match(await ui.stream.innerText(), /closed（关闭已确认）/);
    assert.match(await ui.stream.innerText(), /解码状态：partial/);
    assert.match(await ui.stream.innerText(), /complete：false/);
    assert.match(
      await ui.stream.innerText(),
      /source-2|raw-source-evidence-2|output-evidence-2/,
    );
    assert.equal(await ui.stream.locator("script").count(), 0);
    assert.equal(
      requests.filter((item) => item.method === "network.decodeStream.open")
        .length,
      1,
    );
    await mkdir(resolve("../.checks/studio"), { recursive: true });
    await ui.page.screenshot({
      path: resolve("../.checks/studio/studio-stream-decoder-partial.png"),
      fullPage: true,
    });
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});
test("HTTP lost close retains original request, never closes twice or treats unknown as complete", async () => {
  let lost;
  const ui = await view(async (request) => {
    if (request.method === "network.decodeStream.close") {
      lost = request;
      return DROP;
    }
    return standard(request);
  });
  try {
    await select(ui);
    const session = await start(ui),
      first = await readCall(session.sessionId);
    await delivered(
      ui,
      first,
      page(session, [record(session, 1, "prefix-before-stop")], {
        resume: "after-1",
      }),
    );
    await ui.stream.getByRole("button", { name: "停止原流式会话" }).click();
    await ui.stream
      .getByRole("alert")
      .filter({ hasText: /不重发关闭/ })
      .waitFor();
    assert.match(await ui.stream.innerText(), /进程状态：open/);
    assert.match(await ui.stream.innerText(), /complete：false/);
    assert.equal(
      await ui.stream
        .getByRole("button", { name: "开始流式解码" })
        .isDisabled(),
      true,
    );
    await ui.stream.getByRole("button", { name: "只读核查原流式请求" }).click();
    await ui.stream
      .getByRole("alert")
      .filter({ hasText: /仍未确认/ })
      .waitFor();
    assert.equal(
      requests.filter((item) => item.method === "network.decodeStream.close")
        .length,
      1,
    );
    assert.deepEqual(
      requests.find((item) => item.method === "request.status").params,
      { method: "network.decodeStream.close", requestId: lost.requestId },
    );
    session.state = "closed";
    session.pending = false;
    complete(lost, { sessionId: session.sessionId, closed: true });
    await ui.stream.getByRole("button", { name: "只读核查原流式请求" }).click();
    await ui.stream.getByText(/closed（关闭已确认）/).waitFor();
    assert.match(await ui.stream.innerText(), /解码状态：partial/);
    assert.match(await ui.stream.innerText(), /complete：false/);
    assert.equal(
      requests.filter((item) => item.method === "network.decodeStream.close")
        .length,
      1,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});
test("HTTP lost open survives reload and only queries the original open identity", async () => {
  let lost;
  const ui = await view(async (request) => {
    if (request.method === "network.decodeStream.open") {
      lost = request;
      complete(request, openSession(request));
      return DROP;
    }
    return standard(request);
  });
  try {
    await select(ui);
    await ui.stream.getByRole("button", { name: "开始流式解码" }).click();
    await ui.stream
      .getByRole("alert")
      .filter({ hasText: /不会重新打开/ })
      .waitFor();
    const originalId = lost.requestId;
    await ui.page.reload();
    await ui.page
      .getByRole("option", { name: /Live Moss v2/ })
      .waitFor({ state: "attached" });
    await select(ui);
    await ui.stream.getByText(originalId, { exact: true }).waitFor();
    await ui.stream.getByRole("button", { name: "只读核查原流式请求" }).click();
    await ui.stream
      .getByText(receipts.get(originalId).result.result.sessionId, {
        exact: true,
      })
      .waitFor();
    assert.equal(
      requests.filter((item) => item.method === "network.decodeStream.open")
        .length,
      1,
    );
    assert.deepEqual(
      requests.find((item) => item.method === "request.status").params,
      { method: "network.decodeStream.open", requestId: originalId },
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});
test("HTTP flow A→B→A discards old read replies and closes only the original flow session", async () => {
  const ui = await view();
  try {
    await select(ui);
    const original = await start(ui),
      held = await readCall(original.sessionId);
    await ui.page
      .getByRole("combobox", { name: "测试流量" })
      .selectOption("flow-B");
    await ui.page
      .getByRole("combobox", { name: "选择业务解码器" })
      .selectOption("private.decoder:1.0.0:moss");
    await ui.stream.getByRole("button", { name: "开始流式解码" }).click();
    await received(
      (item) =>
        item.method === "network.decodeStream.open" &&
        item.params.flowId === "flow-B",
    );
    await ui.stream.getByText(/decode-session-2/).waitFor();
    await delivered(
      ui,
      held,
      page(original, [record(original, 1, "STALE_OLD_FLOW")]),
    );
    assert.doesNotMatch(
      await ui.stream.innerText(),
      /STALE_OLD_FLOW|decode-session-1/,
    );
    const closed = requests.find(
      (item) => item.method === "network.decodeStream.close",
    );
    assert.deepEqual(closed.params, { sessionId: original.sessionId });
    assert.equal(closed.workspaceId, "workspace-A");
    await ui.page
      .getByRole("combobox", { name: "测试流量" })
      .selectOption("flow-A");
    await select(ui);
    await ui.stream.getByText(/decode-session-1/).waitFor();
    assert.doesNotMatch(
      await ui.stream.innerText(),
      /STALE_OLD_FLOW|decode-session-2/,
    );
    assert.equal(
      requests.filter(
        (item) =>
          item.method === "network.decodeStream.open" &&
          item.params.flowId === "flow-A",
      ).length,
      1,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});
test("HTTP open received after unmount cleans the original workspace session without rebinding to another flow", async () => {
  const opening = defer();
  let old;
  const ui = await view(async (request) => {
    if (request.method === "network.decodeStream.open") {
      old = request;
      return opening.promise;
    }
    return standard(request);
  });
  try {
    await select(ui);
    await ui.stream.getByRole("button", { name: "开始流式解码" }).click();
    await received((item) => item.method === "network.decodeStream.open");
    await ui.page.getByRole("button", { name: "卸载解码面板" }).click();
    const session = complete(old, openSession(old));
    opening.resolve(session);
    const closed = await received(
      (item) => item.method === "network.decodeStream.close",
    );
    assert.equal(closed.workspaceId, old.workspaceId);
    assert.deepEqual(closed.params, { sessionId: session.sessionId });
    assert.equal(
      requests.filter((item) => item.method === "network.decodeStream.open")
        .length,
      1,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    opening.resolve({});
    await ui.close();
  }
});
test("HTTP exact plugin version and context isolate reads, while foreign receipts never publish output", async () => {
  const ui = await view();
  try {
    await select(ui, "1.0.0", "context-A");
    const a = await start(ui),
      heldA = await readCall(a.sessionId);
    await ui.page
      .getByRole("combobox", { name: "选择解码上下文" })
      .selectOption("context-B");
    await ui.stream.getByRole("button", { name: "开始流式解码" }).click();
    await received(
      (item) =>
        item.method === "network.decodeStream.open" &&
        item.params.contextId === "context-B",
    );
    await ui.stream.getByText(/decode-session-2/).waitFor();
    const b = sessions.get("decode-session-2"),
      heldB = await readCall(b.sessionId);
    await delivered(ui, heldA, page(a, [record(a, 1, "OLD_CONTEXT_A")]));
    assert.doesNotMatch(await ui.stream.innerText(), /OLD_CONTEXT_A/);
    await delivered(
      ui,
      heldB,
      page({ ...b, contextId: "context-A", contextHash: "a".repeat(64) }, [
        record(b, 1, "FOREIGN_CONTEXT"),
      ]),
    );
    await ui.stream
      .getByRole("alert")
      .filter({ hasText: /回执不属于/ })
      .waitFor();
    assert.equal(await ui.stream.locator("[data-stream-record]").count(), 0);
    await select(ui, "2.0.0", "context-v2");
    await ui.stream.getByRole("button", { name: "开始流式解码" }).click();
    const v2 = await received(
      (item) =>
        item.method === "network.decodeStream.open" &&
        item.params.pluginVersion === "2.0.0",
    );
    assert.equal(v2.params.contextId, "context-v2");
    await ui.stream.getByText(/decode-session-3/).waitFor();
    assert.equal(
      await ui.page
        .getByRole("combobox", { name: "选择解码上下文" })
        .locator('option[value="context-A"]')
        .count(),
      0,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});
test("HTTP workspace switch and offline invalidation never import old source output or mutate its close scope", async () => {
  const ui = await view();
  try {
    await select(ui);
    const original = await start(ui),
      oldRead = await readCall(original.sessionId);
    await ui.page.getByRole("checkbox", { name: "在线" }).uncheck();
    await ui.page
      .getByRole("combobox", { name: "测试工作区" })
      .selectOption("workspace-B");
    await delivered(
      ui,
      oldRead,
      page(original, [record(original, 1, "OLD_WORKSPACE_OUTPUT")]),
    );
    assert.doesNotMatch(
      await ui.panel.innerText(),
      /OLD_WORKSPACE_OUTPUT|decode-session-1/,
    );
    await ui.page.getByRole("checkbox", { name: "在线" }).check();
    await ui.page
      .getByRole("option", { name: /Live Moss v2/ })
      .waitFor({ state: "attached" });
    await select(ui);
    await ui.stream.getByRole("button", { name: "开始流式解码" }).click();
    const opened = await received(
      (item) =>
        item.method === "network.decodeStream.open" &&
        item.workspaceId === "workspace-B",
    );
    assert.equal(opened.params.flowId, "flow-A");
    assert.equal(
      requests.filter(
        (item) =>
          item.method === "network.decodeStream.close" &&
          item.workspaceId === "workspace-B" &&
          item.params.sessionId === original.sessionId,
      ).length,
      0,
    );
    assert.doesNotMatch(await ui.stream.innerText(), /OLD_WORKSPACE_OUTPUT/);
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});
test("HTTP unmount close-unknown is preserved on return and queried without another close", async () => {
  let lost;
  const ui = await view(async (request) => {
    if (request.method === "network.decodeStream.close") {
      lost = request;
      return DROP;
    }
    return standard(request);
  });
  try {
    await select(ui);
    await start(ui);
    await ui.page.getByRole("button", { name: "卸载解码面板" }).click();
    await received((item) => item.method === "network.decodeStream.close");
    await ui.page.getByRole("button", { name: "挂载解码面板" }).click();
    await ui.page
      .getByRole("option", { name: /Live Moss v2/ })
      .waitFor({ state: "attached" });
    await select(ui);
    await ui.stream.getByText(lost.requestId, { exact: true }).waitFor();
    await ui.stream.getByRole("button", { name: "只读核查原流式请求" }).click();
    await ui.stream
      .getByRole("alert")
      .filter({ hasText: /仍未确认/ })
      .waitFor();
    assert.equal(
      requests.filter((item) => item.method === "network.decodeStream.close")
        .length,
      1,
    );
    assert.equal(
      requests.filter((item) => item.method === "network.decodeStream.open")
        .length,
      1,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP failure to retain the original open locator prevents dispatch", async () => {
  const ui = await view();
  try {
    await select(ui);
    await ui.page.evaluate(() => {
      Storage.prototype.setItem = function () {
        throw Error("disk full");
      };
    });
    await ui.stream.getByRole("button", { name: "开始流式解码" }).click();
    await ui.stream
      .getByRole("alert")
      .filter({ hasText: "尚未派发" })
      .waitFor();
    assert.equal(
      requests.filter((item) => item.method === "network.decodeStream.open")
        .length,
      0,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});
test("HTTP failed accepted-session persistence retains the original request for readonly recovery", async () => {
  const ui = await view();
  try {
    await select(ui);
    await ui.page.evaluate(() => {
      window.originalSet = Storage.prototype.setItem;
      let count = 0;
      Storage.prototype.setItem = function (key, value) {
        if (key.startsWith("vilox:decoder-stream:") && ++count === 2)
          throw Error("metadata write failed");
        return window.originalSet.call(this, key, value);
      };
    });
    await ui.stream.getByRole("button", { name: "开始流式解码" }).click();
    await ui.stream
      .getByRole("alert")
      .filter({ hasText: "metadata write failed" })
      .waitFor();
    const original = requests.find(
      (item) => item.method === "network.decodeStream.open",
    );
    await ui.stream.getByText(original.requestId, { exact: true }).waitFor();
    await ui.stream.getByRole("button", { name: "只读核查原流式请求" }).click();
    await ui.stream.getByText("decode-session-1", { exact: true }).waitFor();
    assert.equal(
      requests.filter((item) => item.method === "network.decodeStream.open")
        .length,
      1,
    );
    assert.deepEqual(
      requests.find((item) => item.method === "request.status").params,
      { method: "network.decodeStream.open", requestId: original.requestId },
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});
test("HTTP a new explicitly opened session ignores late drain output from the confirmed closed predecessor", async () => {
  const finalDrain = defer();
  let draining;
  const ui = await view(async (request) => {
    if (
      request.method === "network.decodeStream.read" &&
      sessions.get(request.params.sessionId)?.state === "closed"
    ) {
      draining = request;
      return finalDrain.promise;
    }
    return standard(request);
  });
  try {
    await select(ui);
    const old = await start(ui);
    await readCall(old.sessionId);
    await ui.stream.getByRole("button", { name: "停止原流式会话" }).click();
    await ui.stream.getByText(/closed（关闭已确认）/).waitFor();
    await received((item) => item === draining);
    await ui.stream.getByRole("button", { name: "开始流式解码" }).click();
    await received(
      (item) =>
        item.method === "network.decodeStream.open" &&
        item.requestId !==
          requests.find((first) => first.method === "network.decodeStream.open")
            .requestId,
    );
    await ui.stream.getByText("decode-session-2", { exact: true }).waitFor();
    const deliveredFinal = ui.page.waitForResponse(
      (response) =>
        response.request().postDataJSON()?.requestId === draining.requestId,
    );
    finalDrain.resolve(
      page(old, [record(old, 99, "OLD_CLOSED_DRAIN", { terminal: true })]),
    );
    await (await deliveredFinal).finished();
    await ui.page.evaluate(
      () =>
        new Promise((done) =>
          requestAnimationFrame(() => requestAnimationFrame(done)),
        ),
    );
    assert.doesNotMatch(
      await ui.stream.innerText(),
      /OLD_CLOSED_DRAIN|decode-session-1/,
    );
    assert.equal(await ui.stream.getByRole("alert").count(), 0);
    assert.deepEqual(ui.errors, []);
  } finally {
    finalDrain.resolve({});
    await ui.close();
  }
});

test("HTTP closed flows release cached output after the last inflight read and remount readonly history without another open", async () => {
  const ui = await view(async (request) => {
    if (
      request.method === "network.decodeStream.read" &&
      !request.params.cursor
    ) {
      const session = sessions.get(request.params.sessionId);
      return page(session, [
        record(
          session,
          1,
          session.flowId + "_RELOADED_HISTORY_" + "x".repeat(32768),
          {
            terminal: session.state === "closed",
          },
        ),
      ]);
    }
    return standard(request);
  });
  try {
    await ui.page.evaluate(() => {
      window.retiredOwners = [];
    });
    for (const flow of ["flow-A", "flow-B", "flow-C", "flow-D"]) {
      if (flow !== "flow-A") {
        await ui.page
          .getByRole("combobox", { name: "测试流量" })
          .selectOption(flow);
        await ui.page
          .getByRole("button", { name: "挂载解码面板", exact: true })
          .click();
      }
      await select(ui);
      const from = requests.length;
      await ui.stream
        .getByRole("button", { name: "开始流式解码", exact: true })
        .click();
      const opening = await received(
        (item) =>
          item.method === "network.decodeStream.open" &&
          item.params.flowId === flow,
        from,
      );
      const session = receipts.get(opening.requestId).result.result;
      await ui.stream
        .getByText(new RegExp(flow + "_RELOADED_HISTORY_"))
        .waitFor();
      const initial = await received(
        (item) =>
          item.method === "network.decodeStream.read" &&
          item.params.sessionId === session.sessionId &&
          !item.params.cursor,
        from,
      );
      const held = await readCall(
        session.sessionId,
        requests.indexOf(initial) + 1,
      );
      assert.ok(held.request.params.cursor);
      await ui.page.evaluate((sessionId) => {
        window.retiredOwners.push(
          [...window.inspectStreamOwners().values()].find(
            (owner) => owner.current().session?.sessionId === sessionId,
          ),
        );
      }, session.sessionId);
      await ui.page
        .getByRole("button", { name: "卸载解码面板", exact: true })
        .click();
      await received(
        (item) =>
          item.method === "network.decodeStream.close" &&
          item.params.sessionId === session.sessionId,
      );
      await ui.page.waitForFunction(
        (sessionId) =>
          [...window.inspectStreamOwners().values()].some(
            (owner) =>
              owner.current().session?.sessionId === sessionId &&
              owner.current().processClosed,
          ),
        session.sessionId,
      );
      assert.equal(
        await ui.page.evaluate(
          () => window.retiredOwners.at(-1).current().records.length,
        ),
        1,
        "closed output retained while the actual original wait remains inflight",
      );
      await delivered(ui, held, pageForClosed(held.request));
      await ui.page.waitForFunction(
        (sessionId) =>
          ![...window.inspectStreamOwners().values()].some(
            (owner) => owner.current().session?.sessionId === sessionId,
          ),
        session.sessionId,
      );
      // Retained test references prove the old owner itself no longer holds output.
      assert.equal(
        await ui.page.evaluate(() =>
          window.retiredOwners.every(
            (owner) =>
              owner.current().records.length === 0 &&
              owner.current().highWatermark === "",
          ),
        ),
        true,
      );
      assert.equal(
        await ui.page.evaluate(() => window.inspectStreamOwners().size),
        0,
      );
      const reloadFrom = requests.length;
      await ui.page
        .getByRole("button", { name: "挂载解码面板", exact: true })
        .click();
      await select(ui);
      await ui.stream
        .getByText(new RegExp(flow + "_RELOADED_HISTORY_"))
        .waitFor();
      const reloaded = await received(
        (item) =>
          item.method === "network.decodeStream.read" &&
          item.params.sessionId === session.sessionId,
        reloadFrom,
      );
      assert.equal(
        reloaded.params.cursor,
        undefined,
        "reclaimed owner reads the original history from its beginning",
      );
      assert.equal(reloaded.params.wait, false);
      assert.equal(
        requests.filter(
          (item) =>
            item.method === "network.decodeStream.open" &&
            item.params.flowId === flow,
        ).length,
        1,
      );
      await ui.page
        .getByRole("button", { name: "卸载解码面板", exact: true })
        .click();
      await ui.page.waitForFunction(
        () => window.inspectStreamOwners().size === 0,
      );
    }
    assert.doesNotMatch(
      await ui.page.evaluate(() => JSON.stringify({ ...localStorage })),
      /RELOADED_HISTORY/,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});

test("HTTP A→B→A keeps the original owner while close is late, then reclaims only that closed owner", async () => {
  const closing = defer();
  let originalClose;
  const ui = await view(async (request) => {
    if (
      request.method === "network.decodeStream.close" &&
      sessions.get(request.params.sessionId)?.flowId === "flow-A"
    ) {
      originalClose = request;
      return closing.promise;
    }
    if (
      request.method === "network.decodeStream.read" &&
      sessions.get(request.params.sessionId)?.state === "closed"
    ) {
      const session = sessions.get(request.params.sessionId);
      return page(
        session,
        request.params.cursor
          ? []
          : [record(session, 1, "ORIGINAL_A_HISTORY", { terminal: true })],
      );
    }
    return standard(request);
  });
  try {
    await select(ui);
    const a = await start(ui),
      first = await readCall(a.sessionId);
    await delivered(ui, first, page(a, [record(a, 1, "ORIGINAL_A_HISTORY")]));
    const waiting = await readCall(
      a.sessionId,
      requests.indexOf(first.request) + 1,
    );
    await ui.page.evaluate((sessionId) => {
      window.oldOwner = [...window.inspectStreamOwners().values()].find(
        (owner) => owner.current().session?.sessionId === sessionId,
      );
    }, a.sessionId);
    await ui.page
      .getByRole("combobox", { name: "测试流量" })
      .selectOption("flow-B");
    await received((item) => item === originalClose);
    await select(ui);
    const from = requests.length;
    await ui.stream
      .getByRole("button", { name: "开始流式解码", exact: true })
      .click();
    const bOpen = await received(
      (item) =>
        item.method === "network.decodeStream.open" &&
        item.params.flowId === "flow-B",
      from,
    );
    const b = receipts.get(bOpen.requestId).result.result;
    await ui.stream.getByText(b.sessionId, { exact: true }).waitFor();
    await delivered(ui, waiting, pageForClosed(waiting.request));
    assert.equal(
      await ui.page.evaluate(() =>
        [...window.inspectStreamOwners().values()].includes(window.oldOwner),
      ),
      true,
      "unconfirmed close retains its original locator and cache owner",
    );
    await ui.page
      .getByRole("combobox", { name: "测试流量" })
      .selectOption("flow-A");
    await select(ui);
    await ui.stream
      .getByText(originalClose.requestId, { exact: true })
      .waitFor();
    assert.equal(
      await ui.page.evaluate(() =>
        [...window.inspectStreamOwners().values()].includes(window.oldOwner),
      ),
      true,
    );
    sessions.get(a.sessionId).state = "closed";
    sessions.get(a.sessionId).pending = false;
    closing.resolve(
      complete(originalClose, { sessionId: a.sessionId, closed: true }),
    );
    await ui.stream.getByText(/closed（关闭已确认）/).waitFor();
    await ui.stream.getByText(/ORIGINAL_A_HISTORY/).waitFor();
    assert.equal(await ui.stream.getByRole("alert").count(), 0);
    await ui.page
      .getByRole("combobox", { name: "测试流量" })
      .selectOption("flow-B");
    await select(ui);
    await ui.page.waitForFunction(
      () =>
        ![...window.inspectStreamOwners().values()].includes(window.oldOwner),
    );
    assert.equal(
      await ui.page.evaluate(() => window.oldOwner.current().records.length),
      0,
    );
    await ui.page
      .getByRole("combobox", { name: "测试流量" })
      .selectOption("flow-A");
    await select(ui);
    await ui.stream.getByText(/ORIGINAL_A_HISTORY/).waitFor();
    assert.equal(
      await ui.page.evaluate(
        (sessionId) =>
          [...window.inspectStreamOwners().values()].find(
            (owner) => owner.current().session?.sessionId === sessionId,
          ) !== window.oldOwner,
        a.sessionId,
      ),
      true,
    );
    assert.equal(
      requests.filter(
        (item) =>
          item.method === "network.decodeStream.open" &&
          item.params.flowId === "flow-A",
      ).length,
      1,
    );
    assert.equal(
      requests.filter(
        (item) =>
          item.method === "network.decodeStream.close" &&
          item.params.sessionId === a.sessionId,
      ).length,
      1,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    closing.resolve({});
    await ui.close();
  }
});

test("HTTP failed close metadata persistence retains output and original request until readonly recovery commits it", async () => {
  const ui = await view();
  try {
    await select(ui);
    const session = await start(ui),
      first = await readCall(session.sessionId);
    await delivered(
      ui,
      first,
      page(session, [record(session, 1, "RETAIN_WHEN_METADATA_FAILS")]),
    );
    const waiting = await readCall(
      session.sessionId,
      requests.indexOf(first.request) + 1,
    );
    await ui.page.evaluate((sessionId) => {
      window.oldOwner = [...window.inspectStreamOwners().values()].find(
        (owner) => owner.current().session?.sessionId === sessionId,
      );
      window.originalSet = Storage.prototype.setItem;
      Storage.prototype.setItem = function (key, value) {
        if (
          key.startsWith("vilox:decoder-stream:") &&
          JSON.parse(value).processClosed
        )
          throw Error("close metadata failed");
        return window.originalSet.call(this, key, value);
      };
    }, session.sessionId);
    await ui.stream
      .getByRole("button", { name: "停止原流式会话", exact: true })
      .click();
    await ui.stream
      .getByRole("alert")
      .filter({ hasText: "close metadata failed" })
      .waitFor();
    const closing = requests.find(
      (item) => item.method === "network.decodeStream.close",
    );
    await ui.stream.getByText(closing.requestId, { exact: true }).waitFor();
    await ui.page
      .getByRole("button", { name: "卸载解码面板", exact: true })
      .click();
    await delivered(ui, waiting, pageForClosed(waiting.request));
    assert.equal(
      await ui.page.evaluate(() =>
        [...window.inspectStreamOwners().values()].includes(window.oldOwner),
      ),
      true,
    );
    assert.equal(
      await ui.page.evaluate(() => window.oldOwner.current().records.length),
      1,
    );
    await ui.page.evaluate(() => {
      Storage.prototype.setItem = window.originalSet;
    });
    await ui.page
      .getByRole("button", { name: "挂载解码面板", exact: true })
      .click();
    await select(ui);
    await ui.stream.getByText(closing.requestId, { exact: true }).waitFor();
    await ui.stream
      .getByRole("button", { name: "只读核查原流式请求", exact: true })
      .click();
    await received(
      (item) =>
        item.method === "request.status" &&
        item.params.requestId === closing.requestId,
    );
    await ui.stream
      .getByRole("button", { name: "只读核查原流式请求", exact: true })
      .waitFor({ state: "detached" });
    await ui.stream.getByText(/closed（关闭已确认）/).waitFor();
    assert.equal(
      await ui.stream
        .getByRole("button", { name: "只读核查原流式请求", exact: true })
        .count(),
      0,
    );
    await ui.page
      .getByRole("button", { name: "卸载解码面板", exact: true })
      .click();
    await ui.page.waitForFunction(
      () =>
        ![...window.inspectStreamOwners().values()].includes(window.oldOwner),
    );
    assert.equal(
      await ui.page.evaluate(() => window.oldOwner.current().records.length),
      0,
    );
    assert.equal(
      requests.filter((item) => item.method === "network.decodeStream.open")
        .length,
      1,
    );
    assert.equal(
      requests.filter((item) => item.method === "network.decodeStream.close")
        .length,
      1,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});
