// Real React and the production HTTP bridge. This fixture owns no Engine or devices.
import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { mkdtemp, readFile, rm, mkdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { EventEmitter, once } from "node:events";
import { build } from "esbuild";

const firstSeq = "9007199254740993",
  secondSeq = "9007199254740994";
const at = "2026-10-31T12:34:56.123456Z";
const wire = new EventEmitter();
let browser,
  server,
  directory,
  origin,
  requests = [],
  handler;
function event(
  request,
  seq = firstSeq,
  marker = "original-event",
  settlement = "planned",
) {
  return {
    seq,
    workspaceId: request.workspaceId,
    kind: `input.${settlement}`,
    subjectId: "input-1",
    at,
    data: {
      runId: request.params.runId,
      attemptId: request.params.attemptId,
      settlement,
      marker,
      literal: "<script>never-execute</script>",
    },
  };
}
function evidence(request, kind = "act_tree_diff", afterInput = "input-1") {
  return {
    evidenceId: kind,
    workspaceId: request.workspaceId,
    kind,
    hash: "immutable-hash",
    size: "12",
    truncated: false,
    captureSeq: "live-frame-42",
    afterInput,
    createdAt: at,
    availability: "available",
    appContext: "lab.app",
  };
}
function entry(request, inputId = "input-1", marker = "current-result") {
  return {
    input: {
      inputId,
      holdId: "hold",
      ownerId: request.params.runId,
      deviceId: "device",
      epoch: "1",
      sessionId: "session",
      operation: "act",
      studioState: "dispatching",
      settlement: "settled_ok",
      payloadHash: "payload-hash",
      createdAt: at,
      attemptId: request.params.attemptId,
      errorCode: marker,
    },
    evidence:
      inputId === "input-1"
        ? [
            evidence(request),
            evidence(request, "screenshot"),
            evidence(request, "foreign-capture", "another-input"),
          ]
        : [],
  };
}
function pageFor(request, marker) {
  return {
    runId: request.params.runId,
    ...(request.params.attemptId
      ? { attemptId: request.params.attemptId }
      : {}),
    events: [event(request, firstSeq, marker)],
    entries: [entry(request, "input-1", marker)],
    next: firstSeq,
    inputNext: "input-1",
    asOf: secondSeq,
  };
}
function resultFor(request) {
  if (request.method === "evidence.read")
    return {
      item: evidence(request, request.params.evidenceId),
      base64:
        request.params.evidenceId === "screenshot"
          ? "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII="
          : Buffer.from('{"change":"actual-after-diff"}').toString("base64"),
    };
  assert.equal(request.method, "run.trace");
  const page = pageFor(request, "original-event");
  if (request.params.after)
    return {
      ...page,
      events: [event(request, secondSeq, "second-event", "dispatched")],
      entries: [entry(request, "ignored-current-from-history")],
      next: undefined,
      inputNext: "ignored-input-cursor",
    };
  if (request.params.inputAfter)
    return {
      ...page,
      entries: [entry(request, "input-2")],
      events: [event(request, "999", "ignored-event-from-inputs")],
      inputNext: undefined,
      next: "999",
    };
  return page;
}
function deferred() {
  let resolve, reject;
  const promise = new Promise((done, fail) => {
    resolve = done;
    reject = fail;
  });
  return { promise, resolve, reject };
}
async function renderedReplies(page, delivered) {
  await Promise.all((await delivered).map((response) => response.finished()));
  await page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      ),
  );
}
async function received(predicate, afterIndex = 0) {
  for (;;) {
    const match = requests.slice(afterIndex).find(predicate);
    if (match) return match;
    await once(wire, "request", { signal: AbortSignal.timeout(10000) });
  }
}
before(async () => {
  if (!process.env.VILOX_PLAYWRIGHT_MODULE)
    throw Error("VILOX_PLAYWRIGHT_MODULE is required");
  const { chromium } = await import(
    pathToFileURL(process.env.VILOX_PLAYWRIGHT_MODULE).href
  );
  directory = await mkdtemp(join(tmpdir(), "vilox-trace-http-"));
  await build({
    stdin: {
      contents: `import React,{useState} from 'react';import {createRoot} from 'react-dom/client';
    import {RunTrace} from './src/features/RunTrace';import './src/style.css';
    function App(){const [workspace,setWorkspace]=useState('workspace-A'),[runId,setRun]=useState('run-A'),[attempt,setAttempt]=useState('attempt-A'),[online,setOnline]=useState(true);
      return <main><h1>Trace HTTP fixture</h1><label>工作区<select aria-label="工作区" value={workspace} onChange={e=>setWorkspace(e.target.value)}><option>workspace-A</option><option>workspace-B</option></select></label>
        <label>运行<select aria-label="运行" value={runId} onChange={e=>setRun(e.target.value)}><option>run-A</option><option>run-B</option></select></label>
        <label>尝试<select aria-label="尝试" value={attempt} onChange={e=>setAttempt(e.target.value)}><option>attempt-A</option><option>attempt-B</option><option value="">全部</option></select></label>
        <label><input aria-label="在线" type="checkbox" checked={online} onChange={e=>setOnline(e.target.checked)}/>在线</label>
        <RunTrace workspace={workspace} runId={runId} attemptId={attempt||undefined} online={online}/></main>;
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
        wire.emit("request");
        const result = await handler(request);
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
async function view(custom = resultFor) {
  requests = [];
  handler = custom;
  const errors = [],
    context = await browser.newContext({
      viewport: { width: 1280, height: 1100 },
    }),
    page = await context.newPage();
  page.on("pageerror", (error) => errors.push(error.message));
  await page.goto(origin);
  const trace = page.getByRole("region", { name: "运行 Trace", exact: true }),
    history = trace.getByRole("region", { name: "持久事件历史" }),
    inputs = trace.getByRole("region", { name: "当前输入事实" });
  await inputs.locator('[data-trace-input="input-1"]').waitFor();
  return { page, trace, history, inputs, errors, close: () => context.close() };
}
async function clickNext(ui, part) {
  await ui[part]
    .getByRole("button", {
      name: part === "history" ? "继续读取事件历史" : "继续读取当前输入",
    })
    .click();
}
async function finished(page) {
  await page.waitForFunction(() =>
    [...document.querySelectorAll("[aria-busy]")].every(
      (element) => element.getAttribute("aria-busy") === "false",
    ),
  );
}

test("HTTP trace preserves original event fields and payload separately from current settlement, with keyboard afterInput evidence", async () => {
  const ui = await view();
  try {
    const row = ui.history.locator(`[data-trace-event="${firstSeq}"]`);
    assert.match(await row.innerText(), new RegExp(firstSeq));
    assert.match(await row.innerText(), new RegExp(at));
    assert.match(await row.innerText(), /input\.planned|subject：input-1/);
    await row.locator("summary").focus();
    await ui.page.keyboard.press("Enter");
    assert.match(
      await row.locator("pre").innerText(),
      /"settlement": "planned"/,
    );
    assert.match(await ui.inputs.innerText(), /settled_ok/);
    assert.equal(await ui.trace.locator("script").count(), 0);
    assert.equal(
      await ui.inputs.getByRole("button", { name: /foreign-capture/ }).count(),
      0,
    );
    const diff = ui.inputs.getByRole("button", { name: /act_tree_diff/ });
    await diff.focus();
    await ui.page.keyboard.press("Enter");
    await ui.trace
      .getByRole("complementary", { name: "Trace 关联证据" })
      .getByText(/actual-after-diff/)
      .waitFor();
    await mkdir(resolve("../.checks/studio"), { recursive: true });
    await ui.page.screenshot({
      path: resolve("../.checks/studio/studio-run-trace-history.png"),
      fullPage: true,
    });
    await ui.inputs.getByRole("button", { name: /screenshot/ }).click();
    await ui.trace
      .getByRole("img", { name: "输入 input-1 后真实截图" })
      .waitFor();
    assert.match(await ui.trace.innerText(), /设备日志流尚无正式读取接口/);
    assert.deepEqual(ui.errors, []);
  } finally {
    await ui.close();
  }
});
test("HTTP event and current-input cursors advance independently under interleaved replies", async () => {
  const events = deferred(),
    inputs = deferred();
  const ui = await view((request) =>
    request.params.after
      ? events.promise
      : request.params.inputAfter
        ? inputs.promise
        : resultFor(request),
  );
  try {
    await clickNext(ui, "history");
    await clickNext(ui, "inputs");
    const eventWire = await received((request) => request.params.after),
      inputWire = await received((request) => request.params.inputAfter);
    assert.equal(eventWire.params.after, firstSeq);
    assert.equal(Object.hasOwn(eventWire.params, "inputAfter"), false);
    assert.equal(inputWire.params.inputAfter, "input-1");
    assert.equal(Object.hasOwn(inputWire.params, "after"), false);
    inputs.resolve(resultFor(inputWire));
    await ui.inputs.locator('[data-trace-input="input-2"]').waitFor();
    assert.equal(await ui.history.locator("[data-trace-event]").count(), 1);
    events.resolve(resultFor(eventWire));
    await ui.history.locator(`[data-trace-event="${secondSeq}"]`).waitFor();
    assert.equal(await ui.inputs.locator("[data-trace-input]").count(), 2);
    assert.doesNotMatch(
      await ui.trace.innerText(),
      /ignored-current-from-history|ignored-event-from-inputs|ignored-input-cursor/,
    );
    assert.equal(
      await ui.trace.getByRole("button", { name: /^继续读取/ }).count(),
      0,
    );
    assert.deepEqual(ui.errors, []);
  } finally {
    events.resolve({});
    inputs.resolve({});
    await ui.close();
  }
});
test("HTTP refreshing one lane preserves the other lane's page and exact linked evidence", async () => {
  const ui = await view();
  try {
    await clickNext(ui, "history");
    await ui.history.locator(`[data-trace-event="${secondSeq}"]`).waitFor();
    await clickNext(ui, "inputs");
    await ui.inputs.locator('[data-trace-input="input-2"]').waitFor();
    await ui.inputs.getByRole("button", { name: /act_tree_diff/ }).click();
    await ui.trace
      .getByRole("complementary", { name: "Trace 关联证据" })
      .waitFor();
    await ui.history.getByRole("button", { name: "刷新事件历史" }).click();
    await finished(ui.page);
    assert.equal(await ui.history.locator("[data-trace-event]").count(), 1);
    assert.equal(await ui.inputs.locator("[data-trace-input]").count(), 2);
    assert.equal(await ui.trace.getByRole("complementary").count(), 1);
    await clickNext(ui, "history");
    await ui.history.locator(`[data-trace-event="${secondSeq}"]`).waitFor();
    await ui.inputs.getByRole("button", { name: "刷新当前输入" }).click();
    await finished(ui.page);
    assert.equal(await ui.history.locator("[data-trace-event]").count(), 2);
    assert.equal(await ui.inputs.locator("[data-trace-input]").count(), 1);
    assert.equal(await ui.trace.getByRole("complementary").count(), 0);
  } finally {
    await ui.close();
  }
});
for (const [dimension, a, b] of [
  ["运行", "run-A", "run-B"],
  ["尝试", "attempt-A", "attempt-B"],
  ["工作区", "workspace-A", "workspace-B"],
]) {
  test(`HTTP ${dimension} A→B→A ignores old matching-identity event/input/evidence replies`, async () => {
    const eventWait = deferred(),
      inputWait = deferred(),
      evidenceWait = deferred();
    let initial = 0;
    const ui = await view((request) =>
      request.method === "evidence.read"
        ? evidenceWait.promise
        : request.params.after
          ? eventWait.promise
          : request.params.inputAfter
            ? inputWait.promise
            : pageFor(request, "visit-" + ++initial),
    );
    try {
      await ui.inputs.getByRole("button", { name: /act_tree_diff/ }).click();
      await received((request) => request.method === "evidence.read");
      await clickNext(ui, "history");
      await clickNext(ui, "inputs");
      const oldEvent = await received((request) => request.params.after),
        oldInput = await received((request) => request.params.inputAfter),
        oldEvidence = await received(
          (request) => request.method === "evidence.read",
        );
      await ui.page
        .getByRole("combobox", { name: dimension, exact: true })
        .selectOption(b);
      await ui.inputs.getByText("visit-2", { exact: true }).waitFor();
      await ui.page
        .getByRole("combobox", { name: dimension, exact: true })
        .selectOption(a);
      await ui.inputs.getByText("visit-3", { exact: true }).waitFor();
      const delivered = Promise.all([
        ui.page.waitForResponse(
          (response) =>
            response.request().postDataJSON()?.params.after === firstSeq,
        ),
        ui.page.waitForResponse(
          (response) =>
            response.request().postDataJSON()?.params.inputAfter === "input-1",
        ),
        ui.page.waitForResponse(
          (response) =>
            response.request().postDataJSON()?.method === "evidence.read",
        ),
      ]);
      if (dimension === "工作区")
        eventWait.reject(Error("STALE_EVENT_FAILURE"));
      else
        eventWait.resolve({
          ...resultFor(oldEvent),
          events: [event(oldEvent, secondSeq, "stale-old-visit")],
        });
      if (dimension === "尝试") inputWait.reject(Error("STALE_INPUT_FAILURE"));
      else
        inputWait.resolve({
          ...resultFor(oldInput),
          entries: [entry(oldInput, "stale-old-input")],
        });
      if (dimension === "运行")
        evidenceWait.reject(Error("STALE_EVIDENCE_FAILURE"));
      else evidenceWait.resolve(resultFor(oldEvidence));
      await renderedReplies(ui.page, delivered);
      await finished(ui.page);
      assert.doesNotMatch(
        await ui.trace.innerText(),
        /stale-old-visit|stale-old-input/,
      );
      assert.equal(await ui.history.locator("[data-trace-event]").count(), 1);
      assert.equal(await ui.inputs.locator("[data-trace-input]").count(), 1);
      assert.equal(await ui.trace.getByRole("complementary").count(), 0);
      assert.equal(await ui.trace.getByRole("alert").count(), 0);
      assert.deepEqual(ui.errors, []);
    } finally {
      eventWait.resolve({});
      inputWait.resolve({});
      evidenceWait.resolve({});
      await ui.close();
    }
  });
}
test("HTTP going offline invalidates all pending pages and capture reads, then reconnects from fresh initial cursors", async () => {
  const waits = {
    events: deferred(),
    inputs: deferred(),
    evidence: deferred(),
  };
  const ui = await view((request) =>
    request.method === "evidence.read"
      ? waits.evidence.promise
      : request.params.after
        ? waits.events.promise
        : request.params.inputAfter
          ? waits.inputs.promise
          : resultFor(request),
  );
  try {
    await ui.inputs.getByRole("button", { name: /act_tree_diff/ }).click();
    await clickNext(ui, "history");
    await clickNext(ui, "inputs");
    const eventWire = await received((request) => request.params.after),
      inputWire = await received((request) => request.params.inputAfter),
      evidenceWire = await received(
        (request) => request.method === "evidence.read",
      );
    await ui.page.getByRole("checkbox", { name: "在线" }).uncheck();
    await ui.trace.getByText(/引擎离线/).waitFor();
    const delivered = Promise.all([
      ui.page.waitForResponse(
        (response) => response.request().postDataJSON()?.params.after,
      ),
      ui.page.waitForResponse(
        (response) => response.request().postDataJSON()?.params.inputAfter,
      ),
      ui.page.waitForResponse(
        (response) =>
          response.request().postDataJSON()?.method === "evidence.read",
      ),
    ]);
    waits.events.resolve(resultFor(eventWire));
    waits.inputs.resolve(resultFor(inputWire));
    waits.evidence.resolve(resultFor(evidenceWire));
    await renderedReplies(ui.page, delivered);
    assert.equal(
      await ui.trace.locator("[data-trace-event], [data-trace-input]").count(),
      0,
    );
    assert.equal(await ui.trace.getByRole("complementary").count(), 0);
    await ui.page.getByRole("checkbox", { name: "在线" }).check();
    await ui.inputs.locator('[data-trace-input="input-1"]').waitFor();
    assert.equal(await ui.history.locator("[data-trace-event]").count(), 1);
    const last = requests.at(-1);
    assert.equal(last.method, "run.trace");
    assert.equal(Object.hasOwn(last.params, "after"), false);
    assert.equal(Object.hasOwn(last.params, "inputAfter"), false);
    assert.deepEqual(ui.errors, []);
  } finally {
    for (const wait of Object.values(waits)) wait.resolve({});
    await ui.close();
  }
});
test("HTTP failed or foreign event pages do not advance cursors or overwrite successful current-input pages", async () => {
  let fail = true;
  const ui = await view((request) => {
    if (request.params.after) {
      if (fail) throw Error("EVENT_PAGE_UNAVAILABLE");
      return { ...resultFor(request), attemptId: "foreign-attempt" };
    }
    return resultFor(request);
  });
  try {
    await clickNext(ui, "history");
    await ui.history
      .getByRole("alert")
      .filter({ hasText: "EVENT_PAGE_UNAVAILABLE" })
      .waitFor();
    await clickNext(ui, "inputs");
    await ui.inputs.locator('[data-trace-input="input-2"]').waitFor();
    fail = false;
    await clickNext(ui, "history");
    await ui.history.getByRole("alert").filter({ hasText: "归属" }).waitFor();
    assert.equal(await ui.history.locator("[data-trace-event]").count(), 1);
    assert.equal(await ui.inputs.locator("[data-trace-input]").count(), 2);
    assert.deepEqual(
      requests
        .filter((request) => request.params.after)
        .map((request) => request.params.after),
      [firstSeq, firstSeq],
    );
  } finally {
    await ui.close();
  }
});
test("HTTP mismatched afterInput proof never opens a capture", async () => {
  const ui = await view((request) =>
    request.method === "evidence.read"
      ? {
          ...resultFor(request),
          item: { ...evidence(request), afterInput: "foreign-input" },
        }
      : resultFor(request),
  );
  try {
    await ui.inputs.getByRole("button", { name: /act_tree_diff/ }).click();
    await ui.inputs
      .getByRole("alert")
      .filter({ hasText: "来源不一致" })
      .waitFor();
    assert.equal(await ui.trace.getByRole("complementary").count(), 0);
    assert.equal(await ui.history.locator("[data-trace-event]").count(), 1);
  } finally {
    await ui.close();
  }
});
