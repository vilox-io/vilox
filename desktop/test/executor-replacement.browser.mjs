import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
let browser, server, dir, origin, handler, requests;
const DROP = Symbol("drop");
const rpcError = (code) => Object.assign(new Error(code), { code });
const failedRequest = () => ({
  status: "complete",
  result: {
    error: {
      code: "PLATFORM_COMMAND_DEADLINE_EXCEEDED",
      message: "PLATFORM_COMMAND_DEADLINE_EXCEEDED",
    },
  },
});
const device = (id) => ({
  deviceId: id,
  platform: "android",
  kind: "simulator",
  preparationId: "prepare-" + id,
  platformIdentityRef: "android:" + id,
  epoch: "1",
  sessionId: "old-session",
  fenced: true,
  readiness: {},
  capabilities: {},
});
const plan = (r) => ({
  replacementId: r.params.replacementId,
  workspaceId: r.workspaceId,
  deviceId: r.params.deviceId ?? "device-a",
  preparationId: "prepare-" + (r.params.deviceId ?? "device-a"),
  preparationRevision: "7",
  principalId: "official-desktop",
  platformIdentityRef: "android:fixture",
  userId: "0",
  artifactHash: "a".repeat(64),
  newPreparationId: "prepare-new",
  packageIds: ["dev.vilox.mobile"],
  state: "planned",
  stage: "plan",
  createdAt: "2026-11-01",
  updatedAt: "2026-11-01",
});
const standard = (r) =>
  r.method.endsWith(".plan")
    ? plan(r)
    : r.method.endsWith(".execute")
      ? { ...plan(r), state: "completed", stage: "prepare" }
      : { ...plan(r), state: "unknown", stage: "uninstall" };
const deferred = () => {
  let resolve;
  const promise = new Promise((r) => (resolve = r));
  return { promise, resolve };
};
before(async () => {
  const { chromium } = await import(
    pathToFileURL(process.env.VILOX_PLAYWRIGHT_MODULE).href
  );
  dir = await mkdtemp(join(tmpdir(), "vilox-replacement-"));
  await build({
    stdin: {
      contents: `import React,{useState}from'react';import{createRoot}from'react-dom/client';import{ExecutorReplacement}from'./src/features/ExecutorReplacement';const device=${device.toString()};function App(){const[ws,S]=useState('workspace-a'),[id,D]=useState('device-a'),[online,O]=useState(true),[mounted,M]=useState(true);return <main><select aria-label="项目" value={ws} onChange={e=>S(e.target.value)}><option>workspace-a</option><option>workspace-b</option></select><select aria-label="设备" value={id} onChange={e=>D(e.target.value)}><option>device-a</option><option>device-b</option></select><input type="checkbox" aria-label="在线" checked={online} onChange={e=>O(e.target.checked)}/><button onClick={()=>M(v=>!v)}>挂载切换</button>{mounted&&<ExecutorReplacement workspace={ws} device={device(id)} online={online}/>}</main>}createRoot(document.getElementById('root')).render(<React.StrictMode><App/></React.StrictMode>);`,
      loader: "tsx",
      resolveDir: resolve("."),
    },
    outfile: join(dir, "app.js"),
    bundle: true,
    format: "esm",
    platform: "browser",
  });
  server = createServer(async (req, res) => {
    try {
      if (req.url === "/__vilox/rpc") {
        const chunks = [];
        for await (const c of req) chunks.push(c);
        const r = JSON.parse(Buffer.concat(chunks));
        requests.push(r);
        assert.equal("humanOrigin" in r, false);
        const result = await handler(r);
        res.setHeader("content-type", "application/json");
        res.end(result === DROP ? "{" : JSON.stringify({ result }));
        return;
      }
      res.setHeader(
        "content-type",
        req.url === "/app.js" ? "application/javascript" : "text/html",
      );
      res.end(
        req.url === "/app.js"
          ? await readFile(join(dir, "app.js"))
          : '<div id="root"></div><script type="module" src="/app.js"></script>',
      );
    } catch (e) {
      res.end(
        JSON.stringify({
          error: { code: e.code ?? "FIXTURE_FAILURE", message: e.message },
        }),
      );
    }
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  origin = "http://127.0.0.1:" + server.address().port;
  browser = await chromium.launch({ channel: "chrome", headless: true });
});
after(async () => {
  await browser?.close();
  await new Promise((r) => server?.close(r));
  if (dir) await rm(dir, { recursive: true, force: true });
});
async function view(h = standard) {
  requests = [];
  handler = h;
  const context = await browser.newContext(),
    page = await context.newPage(),
    errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  await page.goto(origin);
  const panel = page.getByRole("region", { name: "显式替换执行器" });
  await panel.waitFor();
  return {
    page,
    panel,
    close: async () => {
      assert.deepEqual(errors, []);
      await context.close();
    },
  };
}
async function freeze(ui, lost = false) {
  await ui.panel
    .getByRole("textbox", { name: "替换 APK 绝对路径" })
    .fill("/frozen/mobile.apk");
  await ui.panel.getByRole("button", { name: "读取并冻结替换计划" }).click();
  await ui.panel
    .getByText(lost ? /STUDIO_UNREACHABLE/ : "唯一卸载范围：dev.vilox.mobile", {
      exact: !lost,
    })
    .waitFor();
}
async function execute(ui) {
  await ui.panel
    .getByRole("checkbox", { name: "我已核对原设备、用户、接入和卸载范围" })
    .check();
  await ui.panel
    .getByRole("button", { name: "确认替换此执行器", exact: true })
    .click();
}
async function failPreflight(ui) {
  await ui.panel
    .getByRole("textbox", { name: "替换 APK 绝对路径" })
    .fill("/frozen/mobile.apk");
  await ui.panel.getByRole("button", { name: "读取并冻结替换计划" }).click();
  await ui.panel
    .getByRole("alert")
    .filter({ hasText: "PLATFORM_COMMAND_DEADLINE_EXCEEDED" })
    .waitFor();
}
const absentPlanExit = (ui) =>
  ui.panel.getByRole("button", {
    name: "核对未生成计划并清除本机定位符",
  });
async function queryAbsentPlan(ui) {
  await ui.panel.getByRole("button", { name: "查询原替换请求与记录" }).click();
  await absentPlanExit(ui).waitFor();
}
test("React bridge freezes exact scope, explicit execution completes and only verified completion clears locator", async () => {
  const ui = await view((r) =>
    r.method.endsWith(".get")
      ? { ...plan(r), state: "completed", stage: "prepare" }
      : standard(r),
  );
  try {
    await freeze(ui);
    assert.equal(
      requests.filter((r) => r.method.endsWith(".execute")).length,
      0,
    );
    assert.equal(
      await ui.panel
        .getByRole("button", { name: "确认替换此执行器", exact: true })
        .isDisabled(),
      true,
    );
    await execute(ui);
    await ui.panel
      .getByRole("button", { name: "核对已结束并清除本机定位符" })
      .waitFor();
    const p = requests.find((r) => r.method.endsWith(".plan"));
    assert.deepEqual(p.params, {
      replacementId: p.params.replacementId,
      deviceId: "device-a",
      preparationId: "prepare-device-a",
      artifact: "/frozen/mobile.apk",
    });
    const e = requests.find((r) => r.method.endsWith(".execute"));
    assert.deepEqual(e.params, { replacementId: p.params.replacementId });
    await ui.panel
      .getByRole("button", { name: "核对已结束并清除本机定位符" })
      .click();
    await ui.panel
      .getByRole("textbox", { name: "替换 APK 绝对路径" })
      .waitFor();
    assert.equal(await ui.page.evaluate(() => localStorage.length), 0);
  } finally {
    await ui.close();
  }
});
test("lost execute survives remount; pending original request is never resent", async () => {
  let original;
  const ui = await view((r) => {
    if (r.method.endsWith(".execute")) {
      original = r;
      return DROP;
    }
    if (r.method === "request.status") {
      assert.equal(r.params.requestId, original.requestId);
      return { status: "running" };
    }
    return standard(r);
  });
  try {
    await freeze(ui);
    await execute(ui);
    await ui.panel.getByText(/STUDIO_UNREACHABLE/).waitFor();
    await ui.page.getByRole("button", { name: "挂载切换" }).click();
    await ui.page.getByRole("button", { name: "挂载切换" }).click();
    await ui.panel
      .getByRole("button", { name: "查询原替换请求与记录" })
      .click();
    await ui.panel.getByText(/原请求 running/).waitFor();
    assert.equal(
      requests.filter((r) => r.method.endsWith(".execute")).length,
      1,
    );
    assert.equal(
      await ui.panel
        .getByRole("button", { name: "确认替换此执行器", exact: true })
        .count(),
      0,
    );
    const stored = await ui.page.evaluate(() =>
      Object.values(localStorage).join(""),
    );
    assert.ok(stored.includes(original.requestId));
    assert.ok(!stored.includes("/frozen/mobile.apk"));
  } finally {
    await ui.close();
  }
});
test("lost plan recovered by original request status and typed get, without replanning", async () => {
  let original;
  const ui = await view((r) => {
    if (r.method.endsWith(".plan")) {
      original = r;
      return DROP;
    }
    if (r.method === "request.status") {
      assert.equal(r.params.requestId, original.requestId);
      return { status: "complete", result: { result: plan(original) } };
    }
    return r.method.endsWith(".get") ? plan(original) : standard(r);
  });
  try {
    await freeze(ui, true);
    await ui.panel
      .getByRole("button", { name: "查询原替换请求与记录" })
      .click();
    await ui.panel
      .getByText("唯一卸载范围：dev.vilox.mobile", { exact: true })
      .waitFor();
    assert.equal(requests.filter((r) => r.method.endsWith(".plan")).length, 1);
  } finally {
    await ui.close();
  }
});
test("A B A late reply cannot publish into replacement scope, original locator remains", async () => {
  const receipt = deferred(),
    admitted = deferred();
  const ui = await view(async (r) => {
    if (r.method.endsWith(".plan")) {
      admitted.resolve(r);
      await receipt.promise;
    }
    return standard(r);
  });
  try {
    await ui.panel
      .getByRole("textbox", { name: "替换 APK 绝对路径" })
      .fill("/frozen/mobile.apk");
    await ui.panel.getByRole("button", { name: "读取并冻结替换计划" }).click();
    await admitted.promise;
    await ui.page
      .getByRole("combobox", { name: "设备", exact: true })
      .selectOption("device-b");
    await ui.page
      .getByRole("combobox", { name: "设备", exact: true })
      .selectOption("device-a");
    receipt.resolve();
    await ui.panel.getByText(/先核对原计划/).waitFor();
    assert.equal(
      await ui.panel
        .getByText("唯一卸载范围：dev.vilox.mobile", { exact: true })
        .count(),
      0,
    );
    assert.equal(requests.filter((r) => r.method.endsWith(".plan")).length, 1);
  } finally {
    receipt.resolve();
    await ui.close();
  }
});
test("offline and storage failure dispatch nothing; workspaces cannot borrow locator", async () => {
  const ui = await view();
  try {
    await ui.page
      .getByRole("checkbox", { name: "在线", exact: true })
      .uncheck();
    assert.equal(
      await ui.panel
        .getByRole("button", { name: "读取并冻结替换计划" })
        .isDisabled(),
      true,
    );
    await ui.page.getByRole("checkbox", { name: "在线", exact: true }).check();
    await ui.page.evaluate(() => {
      Storage.prototype.setItem = function () {
        throw Error("fixture quota failure");
      };
    });
    await ui.panel
      .getByRole("textbox", { name: "替换 APK 绝对路径" })
      .fill("/frozen/mobile.apk");
    await ui.panel.getByRole("button", { name: "读取并冻结替换计划" }).click();
    await ui.panel.getByText(/fixture quota failure/).waitFor();
    assert.equal(requests.length, 0);
  } finally {
    await ui.close();
  }
});

test("a crashed host phase resumes exact plan while preserving the unresolved original HTTP reference", async () => {
  let first,
    count = 0;
  const ui = await view((r) => {
    if (r.method.endsWith(".execute")) {
      count++;
      if (count === 1) {
        first = r;
        return DROP;
      }
      return {
        ...plan(r),
        state: "completed",
        stage: "prepare",
        releasedAt: "2026-11-01T12:00:00Z",
      };
    }
    if (r.method === "request.status") return { status: "pending" };
    if (r.method.endsWith(".get"))
      return {
        ...plan(r),
        state: "failed",
        stage: "host",
        errorCode: "EXECUTOR_REPLACEMENT_HOST_UNCONFIRMED",
      };
    return standard(r);
  });
  try {
    await freeze(ui);
    await execute(ui);
    await ui.panel.getByText(/STUDIO_UNREACHABLE/).waitFor();
    await ui.panel
      .getByRole("button", { name: "查询原替换请求与记录" })
      .click();
    await ui.panel
      .getByRole("button", { name: "继续此原计划的已准入阶段" })
      .waitFor();
    await ui.panel
      .getByRole("checkbox", { name: "我已核对原设备、用户、接入和卸载范围" })
      .check();
    await ui.panel
      .getByRole("button", { name: "继续此原计划的已准入阶段" })
      .click();
    await ui.panel
      .getByRole("button", { name: "核对已结束并清除本机定位符" })
      .waitFor();
    const calls = requests.filter((r) => r.method.endsWith(".execute"));
    assert.equal(calls.length, 2);
    assert.deepEqual(calls[1].params, first.params);
    assert.notEqual(calls[1].requestId, first.requestId);
    assert.ok(
      (
        await ui.page.evaluate(() => Object.values(localStorage).join(""))
      ).includes(first.requestId),
    );
  } finally {
    await ui.close();
  }
});
test("switching workspace never borrows another workspace replacement locator", async () => {
  const ui = await view();
  try {
    await freeze(ui);
    const id = requests[0].params.replacementId;
    await ui.page
      .getByRole("combobox", { name: "项目", exact: true })
      .selectOption("workspace-b");
    assert.equal(
      await ui.panel
        .getByRole("button", { name: "查询原替换请求与记录" })
        .count(),
      0,
    );
    await ui.panel
      .getByRole("textbox", { name: "替换 APK 绝对路径" })
      .waitFor();
    await ui.page
      .getByRole("combobox", { name: "项目", exact: true })
      .selectOption("workspace-a");
    await ui.panel
      .getByRole("button", { name: "查询原替换请求与记录" })
      .waitFor();
    assert.ok((await ui.panel.innerText()).includes(id));
    assert.equal(requests.length, 1);
  } finally {
    await ui.close();
  }
});

test("terminal plan preflight failure plus exact authoritative absence permits explicit local exit and a new plan after remount", async () => {
  let original,
    count = 0,
    statusCount = 0,
    getCount = 0;
  const ui = await view((r) => {
    if (r.method.endsWith(".plan")) {
      if (++count === 1) {
        original = r;
        throw rpcError("PLATFORM_COMMAND_DEADLINE_EXCEEDED");
      }
      return plan(r);
    }
    assert.equal(r.workspaceId, original.workspaceId);
    if (r.method === "request.status") {
      statusCount++;
      assert.deepEqual(r.params, {
        method: original.method,
        requestId: original.requestId,
      });
      return failedRequest();
    }
    assert.equal(r.method, "device.executorReplacement.get");
    assert.deepEqual(r.params, {
      replacementId: original.params.replacementId,
    });
    getCount++;
    throw rpcError("NOT_FOUND");
  });
  try {
    await failPreflight(ui);
    assert.equal(await absentPlanExit(ui).count(), 0);
    await queryAbsentPlan(ui);
    const stored = await ui.page.evaluate(() =>
      JSON.parse(Object.values(localStorage)[0]),
    );
    assert.equal(stored.settled, true);
    assert.equal(stored.request.requestId, original.requestId);
    await ui.page.getByRole("button", { name: "挂载切换" }).click();
    await ui.page.getByRole("button", { name: "挂载切换" }).click();
    assert.equal(await absentPlanExit(ui).count(), 0);
    await queryAbsentPlan(ui);
    await absentPlanExit(ui).click();
    await ui.panel
      .getByRole("textbox", { name: "替换 APK 绝对路径" })
      .waitFor();
    assert.equal(await ui.page.evaluate(() => localStorage.length), 0);
    assert.equal(statusCount, 3);
    assert.equal(getCount, 3);
    await freeze(ui);
    const plans = requests.filter((r) => r.method.endsWith(".plan"));
    assert.equal(plans.length, 2);
    assert.notEqual(
      plans[1].params.replacementId,
      original.params.replacementId,
    );
    assert.notEqual(plans[1].requestId, original.requestId);
    assert.equal(
      requests.filter((r) => r.method.endsWith(".execute")).length,
      0,
    );
  } finally {
    await ui.close();
  }
});

test("NOT_FOUND alone never exits a pending, running, successful or unconfirmed original plan", async () => {
  let original,
    status = { status: "pending", result: null };
  const ui = await view((r) => {
    if (r.method.endsWith(".plan")) {
      original = r;
      return DROP;
    }
    if (r.method === "request.status") {
      assert.equal(r.params.method, original.method);
      assert.equal(r.params.requestId, original.requestId);
      return status;
    }
    throw rpcError("NOT_FOUND");
  });
  try {
    await freeze(ui, true);
    for (const next of [
      { status: "pending", result: null },
      { status: "running", result: null },
      { status: "unknown", result: null },
      { status: "complete", result: null },
      { status: "complete", result: { result: plan(original) } },
    ]) {
      status = next;
      await ui.panel
        .getByRole("button", { name: "查询原替换请求与记录" })
        .click();
      await ui.panel
        .getByRole("alert")
        .filter({ hasText: "NOT_FOUND" })
        .waitFor();
      assert.equal(await absentPlanExit(ui).count(), 0);
      assert.ok(
        (
          await ui.page.evaluate(() => Object.values(localStorage).join(""))
        ).includes(original.requestId),
      );
    }
    assert.equal(requests.filter((r) => r.method.endsWith(".plan")).length, 1);
  } finally {
    await ui.close();
  }
});

test("an unknown execute cannot use a terminal error and missing plan to discard its locator", async () => {
  let original;
  const ui = await view((r) => {
    if (r.method.endsWith(".execute")) {
      original = r;
      return DROP;
    }
    if (r.method === "request.status") {
      assert.equal(r.params.method, "device.executorReplacement.execute");
      assert.equal(r.params.requestId, original.requestId);
      return failedRequest();
    }
    if (r.method.endsWith(".get")) throw rpcError("NOT_FOUND");
    return standard(r);
  });
  try {
    await freeze(ui);
    await execute(ui);
    await ui.panel.getByText(/STUDIO_UNREACHABLE/).waitFor();
    await ui.panel
      .getByRole("button", { name: "查询原替换请求与记录" })
      .click();
    await ui.panel
      .getByRole("alert")
      .filter({ hasText: "NOT_FOUND" })
      .waitFor();
    assert.equal(await absentPlanExit(ui).count(), 0);
    assert.equal(
      requests.filter((r) => r.method.endsWith(".execute")).length,
      1,
    );
    assert.ok(
      (
        await ui.page.evaluate(() => Object.values(localStorage).join(""))
      ).includes(original.requestId),
    );
  } finally {
    await ui.close();
  }
});

test("plan failure cannot discard an existing plan, foreign principal response or mismatched exact ID", async () => {
  let original,
    mode = "exists";
  const ui = await view((r) => {
    if (r.method.endsWith(".plan")) {
      original = r;
      throw rpcError("PLATFORM_COMMAND_DEADLINE_EXCEEDED");
    }
    if (r.method === "request.status") {
      if (mode === "foreign") throw rpcError("NOT_FOUND");
      return failedRequest();
    }
    if (mode === "owner") throw rpcError("EXECUTOR_REPLACEMENT_OWNER_MISMATCH");
    return {
      ...plan(original),
      replacementId:
        mode === "identity" ? "another-plan" : original.params.replacementId,
      state: "unknown",
      stage: "uninstall",
    };
  });
  try {
    await failPreflight(ui);
    for (const [next, text] of [
      ["exists", "状态：unknown"],
      ["foreign", "NOT_FOUND"],
      ["owner", "EXECUTOR_REPLACEMENT_OWNER_MISMATCH"],
      ["identity", "原替换记录身份不一致"],
    ]) {
      mode = next;
      await ui.panel
        .getByRole("button", { name: "查询原替换请求与记录" })
        .click();
      await ui.panel.getByText(text, { exact: false }).waitFor();
      assert.equal(await absentPlanExit(ui).count(), 0);
      assert.ok(
        (
          await ui.page.evaluate(() => Object.values(localStorage).join(""))
        ).includes(original.requestId),
      );
    }
    assert.equal(requests.filter((r) => r.method.endsWith(".plan")).length, 1);
  } finally {
    await ui.close();
  }
});

test("discard rechecks authoritative absence and preserves a plan that appeared since inspection", async () => {
  let original,
    exists = false;
  const ui = await view((r) => {
    if (r.method.endsWith(".plan")) {
      original = r;
      throw rpcError("PLATFORM_COMMAND_DEADLINE_EXCEEDED");
    }
    if (r.method === "request.status") return failedRequest();
    if (exists)
      return { ...plan(original), state: "unknown", stage: "uninstall" };
    throw rpcError("NOT_FOUND");
  });
  try {
    await failPreflight(ui);
    await queryAbsentPlan(ui);
    exists = true;
    await absentPlanExit(ui).click();
    await ui.panel
      .getByText("未确认原计划请求已失败且未生成计划，保留定位符。")
      .waitFor();
    assert.equal(await absentPlanExit(ui).count(), 0);
    assert.ok(
      (
        await ui.page.evaluate(() => Object.values(localStorage).join(""))
      ).includes(original.requestId),
    );
    assert.equal(requests.filter((r) => r.method.endsWith(".plan")).length, 1);
  } finally {
    await ui.close();
  }
});

test("late discard proof after device A B A cannot delete the remounted original locator", async () => {
  let original,
    waitForProof = false;
  const admitted = deferred(),
    receipt = deferred();
  const ui = await view(async (r) => {
    if (r.method.endsWith(".plan")) {
      original = r;
      throw rpcError("PLATFORM_COMMAND_DEADLINE_EXCEEDED");
    }
    if (r.method === "request.status") {
      if (waitForProof) {
        admitted.resolve();
        await receipt.promise;
      }
      return failedRequest();
    }
    throw rpcError("NOT_FOUND");
  });
  try {
    await failPreflight(ui);
    await queryAbsentPlan(ui);
    const before = await ui.page.evaluate(() => Object.values(localStorage)[0]);
    waitForProof = true;
    await absentPlanExit(ui).click();
    await admitted.promise;
    await ui.page
      .getByRole("combobox", { name: "设备", exact: true })
      .selectOption("device-b");
    await ui.page
      .getByRole("combobox", { name: "设备", exact: true })
      .selectOption("device-a");
    const replied = ui.page.waitForResponse(async (response) => {
      if (!response.url().endsWith("/__vilox/rpc")) return false;
      const body = response.request().postDataJSON();
      return body.method.endsWith(".get");
    });
    receipt.resolve();
    await replied;
    assert.equal(
      await ui.page.evaluate(() => Object.values(localStorage)[0]),
      before,
    );
    assert.equal(await absentPlanExit(ui).count(), 0);
    assert.ok(
      (await ui.panel.innerText()).includes(original.params.replacementId),
    );
  } finally {
    receipt.resolve();
    await ui.close();
  }
});

test("discard uses exact localStorage CAS and cannot remove a newer original request locator", async () => {
  let original,
    waitForProof = false;
  const admitted = deferred(),
    receipt = deferred();
  const ui = await view(async (r) => {
    if (r.method.endsWith(".plan")) {
      original = r;
      throw rpcError("PLATFORM_COMMAND_DEADLINE_EXCEEDED");
    }
    if (r.method === "request.status") {
      if (waitForProof) {
        admitted.resolve();
        await receipt.promise;
      }
      return failedRequest();
    }
    throw rpcError("NOT_FOUND");
  });
  try {
    await failPreflight(ui);
    await queryAbsentPlan(ui);
    waitForProof = true;
    await absentPlanExit(ui).click();
    await admitted.promise;
    const newer = await ui.page.evaluate(() => {
      const key = Object.keys(localStorage)[0],
        locator = JSON.parse(localStorage.getItem(key));
      locator.request.requestId = Date.now() + ":" + crypto.randomUUID();
      const raw = JSON.stringify(locator);
      localStorage.setItem(key, raw);
      return raw;
    });
    receipt.resolve();
    await ui.panel.getByText("定位符已变化，未清除。").waitFor();
    assert.equal(
      await ui.page.evaluate(() => Object.values(localStorage)[0]),
      newer,
    );
    assert.equal(requests.filter((r) => r.method.endsWith(".plan")).length, 1);
    assert.equal(
      requests.filter((r) => r.method.endsWith(".execute")).length,
      0,
    );
  } finally {
    receipt.resolve();
    await ui.close();
  }
});
