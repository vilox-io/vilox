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
import { createHash } from "node:crypto";
import sharp from "sharp";
import { verify } from "../src/cache.ts";

const require = createRequire(import.meta.url);
let temporary;
let ReportView;
let ScreenshotRegion;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-report-ui-"));
  const output = join(temporary, "report.mjs");
  await build({
    entryPoints: [resolve("src/features/Runs.tsx")],
    outfile: output, bundle: true, format: "esm", platform: "node",
    define: { "import.meta.env.DEV": "false" },
    plugins: [{ name: "shared-react", setup(builder) {
      builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true }));
    } }],
  });
  ({ ReportView, ScreenshotRegion } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });
function render(cell, extra = {}) {
  const report = {
    version: "1.0.0", workspaceId: "w", sealedAt: "2026-10-18T00:00:00Z",
    run: { runId: "run", deviceIds: ["device"], verdict: { headline: "incomplete", exitCode: 3, reasons: [], flags: [] }, cleanup: [] },
    attempts: [], devices: [{ deviceId: "device", alias: "测试设备" }],
    matrix: [{ testId: "test", title: "指定平台用例", deviceId: "device", ...cell }],
    notice: "original report", manifestHash: "sealed", sealedPayloadBase64: "",
    nativeScope: { runId: "run", workspaceId: "w", holds: [] },
    nativeInputs: [], nativeInputOrigins: [], retryLinks: [],
    ...extra,
  };
  return renderToStaticMarkup(createElement(ReportView, { report, online: false, workspace: "w", perform: async () => {}, back() {} }));
}
test("skipped platform cell remains neutral even if a verdict field says pass", () => {
  const html = render({ status: "skip", applicable: false, verdict: { headline: "pass" } });
  assert.match(html, /平台不适用/);
  assert.match(html, /badge skip/);
  assert.match(html, /不计入这台设备的必测项/);
  assert.doesNotMatch(html, /badge pass/);
});
test("report project identity comes only from its sealed selectedProject",()=>{
  const html=render({status:"skip",applicable:false},{definition:{definitionHash:"fixed",manifest:[],workspaceSnapshot:{project:"live-other-project"},selectedProject:{name:"android-frozen",platform:"android",deviceIds:["fixed-device"]}}});
  assert.match(html,/封存项目：android-frozen/);assert.match(html,/fixed-device/);
  const projectSection=html.match(/<section[^>]*aria-label="封存项目身份"[^>]*>[\s\S]*?<\/section>/)?.[0];
  assert.ok(projectSection);assert.doesNotMatch(projectSection,/live-other-project/);
});
test("explicit inapplicability needs no verdict and never crashes report rendering", () => {
  const html = render({ applicable: false });
  assert.match(html, /平台不适用/);
  assert.doesNotMatch(html, /badge pass/);
});
test("applicable incomplete cell keeps its incomplete verdict", () => {
  const html = render({ applicable: true, status: "not_run", verdict: { headline: "incomplete", exitCode: 3, reasons: [], flags: [] } });
  assert.doesNotMatch(html, /平台不适用/);
  assert.match(html, /badge incomplete/);
});
test("preparation failure is distinct from queued work and exposes attempt-only evidence", () => {
  const verdict = { headline: "incomplete", exitCode: 3, reasons: ["prepare_failed"], flags: [] };
  const failed = { ...attempt("prepare-failed", 0), lifecycle: "prepare_failed", verdict,
    evidenceRefs: ["ev_original_prepare_cause", "ev_original_prepare_cause"] };
  const html = render({ applicable: true, status: "finished", verdict }, { attempts: [failed] });
  assert.match(html, /准备失败/);
  assert.match(html, /准备阶段失败，本次用例步骤和断言未执行/);
  assert.match(html, /aria-label="本次尝试证据"/);
  assert.equal((html.match(/查看尝试证据/g) ?? []).length, 1);
  assert.equal(verdict.headline, "incomplete");
  assert.deepEqual(verdict.reasons, ["prepare_failed"]);
  for (const [status, label] of [["queued", "排队"], ["running", "执行中"]]) {
    const queued = render({ applicable: true, status });
    assert.match(queued, new RegExp(`badge ${status}`));
    assert.match(queued, new RegExp(label));
    assert.doesNotMatch(queued, /准备失败/);
  }
});
function input(inputId, operation, extra = {}) {
  return {
    inputId, operation, deviceId: "device", ownerId: "run", epoch: "epoch",
    sessionId: "native-session", payloadHash: "hash", studioState: "dispatching",
    settlement: "settled_ok", createdAt: "2026-10-18T00:00:00Z", ...extra,
  };
}
test("device admission failure stays visible without an attempt and does not erase another device result", () => {
  const html = render({ applicable: true, status: "not_started", verdict: { headline: "incomplete", reasons: ["prepare_failed"] } }, {
    run: { runId: "run", deviceIds: ["device", "ready"], cleanup: [], verdict: { headline: "incomplete", reasons: [], flags: [] },
      deviceFailures: [{ deviceId: "device", stage: "admission", code: "DEVICE_BUSY", causes: ["owned by another task"], at: "2026-10-31T00:00:00Z" }] },
    devices: [{ deviceId: "device", alias: "占用中的手机" }, { deviceId: "ready", alias: "已完成的手机" }],
    matrix: [
      { testId: "test", title: "原始用例", deviceId: "device", applicable: true, status: "not_started", verdict: { headline: "incomplete", reasons: ["prepare_failed"] } },
      { testId: "test", title: "原始用例", deviceId: "ready", applicable: true, status: "finished", verdict: { headline: "pass", reasons: [] } },
    ],
  });
  assert.match(html, /设备与网络准备失败/);
  assert.match(html, /占用中的手机 · 设备接入/);
  assert.match(html, /DEVICE_BUSY/);
  assert.match(html, /owned by another task/);
  assert.match(html, /准备失败/);
  assert.match(html, /badge pass/);
});
function attempt(attemptId, index, inputs = []) {
  return {
    attemptId, runId: "run", testId: "test", deviceId: "device", index, inputs,
    lifecycle: "completed", checks: [], obligations: [], cleanup: [], evidenceComplete: true,
  };
}
test("run-level install remains visible without any attempt and exposes actual terminal basis", () => {
  const html = render({ applicable: false }, {
    nativeInputs: [input("install-1", "install", {
      receipt: { outcome: "native_settled_ok", source: "verified_tool", terminalBasis: "tool_exit_and_package_identity" },
    })],
    nativeInputOrigins: [{ inputId: "install-1", runId: "run", deviceId: "device", holdId: "run-hold", purpose: "install" }],
  });
  assert.match(html, /运行原生时间线/);
  assert.match(html, /运行层 · install/);
  assert.match(html, /tool_exit_and_package_identity/);
  assert.match(html, /run-hold/);
  assert.match(html, /没有已封存的尝试/);
});
test("native ledger and attempt inputs merge once and preserve the final unknown fact", () => {
  const html = render({}, {
    attempts: [attempt("attempt-1", 0, [input("shared-input", "tap", { attemptId: "attempt-1" })])],
    nativeInputs: [input("shared-input", "tap", { attemptId: "attempt-1", settlement: "interrupted" })],
  });
  assert.equal((html.match(/data-input-id="shared-input"/g) ?? []).length, 1);
  assert.match(html, /本次执行中断/);
  assert.match(html, /执行回执：未返回/);
  assert.match(html, /timeline-dot undetermined/);
  assert.doesNotMatch(html, /原生终止回执/);
});
test("an interrupted native input exposes its diagnostic without inventing a terminal receipt", () => {
  const diagnostic = { stage: "dispatch", causes: ["NATIVE_TRANSPORT_FAILED", "connection reset by peer"] };
  const html = render({}, {
    nativeInputs: [input("lost-reply", "tap", {
      certaintyMode: "native_rpc", settlement: "interrupted", errorCode: "NATIVE_EXECUTION_INTERRUPTED", diagnostic,
    })],
  });
  assert.match(html, /本次执行中断/);
  assert.match(html, /失败阶段：请求派发/);
  assert.match(html, /connection reset by peer/);
  assert.doesNotMatch(html, /原生调用：completed|timeline-dot pass|平台工具：/);
});
test("retry shows the frozen previous attempt, reset input and next attempt relation", () => {
  const reset = input("reset-before-retry", "reset", {
    attemptId: "attempt-first",
    receipt: { outcome: "native_settled_ok", source: "verified_tool", terminalBasis: "application_reset_completed" },
  });
  const html = render({}, {
    attempts: [attempt("attempt-first", 0), attempt("attempt-retry", 1)],
    nativeInputs: [reset],
    nativeInputOrigins: [{ inputId: reset.inputId, runId: "run", deviceId: "device", holdId: "run-hold", attemptId: "attempt-first", purpose: "reset" }],
    retryLinks: [{ attemptId: "attempt-retry", previousAttemptId: "attempt-first", baselineInputId: reset.inputId, testId: "test", deviceId: "device" }],
  });
  assert.match(html, /重试因果/);
  assert.match(html, /data-retry-attempt="attempt-retry"/);
  assert.match(html, /第 1 次尝试 · test → 断言失败后重试/);
  assert.match(html, /→ 第 2 次尝试 · test/);
  assert.match(html, /application_reset_completed/);
});
test("failed native settlement is red and missing retry input is stated without a fabricated receipt", () => {
  const html = render({}, {
    nativeInputs: [input("failed-install", "install", { settlement: "settled_error" })],
    retryLinks: [{ attemptId: "retry", previousAttemptId: "previous", baselineInputId: "missing-reset", testId: "test", deviceId: "device" }],
  });
  assert.match(html, /timeline-dot fail/);
  assert.match(html, /执行失败/);
  assert.match(html, /关联的重置记录不可用/);
  assert.doesNotMatch(html, /timeline-dot pass/);
});

test("sealed report renders attachment identity, original-image region and structured author failures", async () => {
  const stages = ["beforeEach", "body", "afterEach", "fixture", "operation"];
  const selected = { ...attempt("sealed-attempt", 0), sealedAt: "2026-10-20T00:00:00Z",
    attachments: [
      { name: "保存按钮", contentType: "image/png", evidenceId: "original-screen", bounds: [10, 20, 110, 70] },
      { name: "执行摘要", contentType: "text/plain", evidenceId: "original-summary" },
      { name: "结构化结果", contentType: "application/json", evidenceId: "original-json" },
    ],
    authorFailures: stages.map((stage, index) => ({ stage, index, code: "OPERATION_FAILED" })),
  };
  const body = { version: "1.0.0", workspaceId: "w", run: { runId: "sealed-report", sealedAt: selected.sealedAt, deviceIds: ["device"], cleanup: [], verdict: { headline: "fail" } },
    attempts: [selected], nativeScope: { runId: "sealed-report", workspaceId: "w", holds: [] }, nativeInputs: [], nativeInputOrigins: [], retryLinks: [], sealedAt: selected.sealedAt, notice: "sealed fixture" };
  const bytes = Buffer.from(JSON.stringify(body));
  const report = await verify({ ...body, manifestHash: createHash("sha256").update(bytes).digest("hex"), sealedPayloadBase64: bytes.toString("base64") });
  const html = renderToStaticMarkup(createElement(ReportView, { report, online: false, workspace: "w", perform: async () => {}, back() {} }));
  for (const value of ["本次尝试附件", "保存按钮", "image/png", "original-screen", "执行摘要", "text/plain", "application/json", "原截图附件区域：左 10、上 20、右 110、下 70（100 × 50 像素）", "查看附件：保存按钮", "作者执行失败", "OPERATION_FAILED"])
    assert.ok(html.includes(value), value);
  for (const stage of stages) assert.match(html, new RegExp(`data-author-failure-stage="${stage}"`));
  assert.match(html, /第 5 项/);
  assert.match(html, /离线可查看本机已保存且校验通过的证据/);
  const unsafeText = "private-exception-text-must-not-appear";
  const unexpectedExtras = { ...report, attempts: report.attempts.map((a) => ({ ...a, authorFailures: a.authorFailures.map((failure) => ({ ...failure, message: unsafeText, exception: unsafeText })) })) };
  const protectedHTML = renderToStaticMarkup(createElement(ReportView, { report: unexpectedExtras, online: false, workspace: "w", perform: async () => {}, back() {} }));
  assert.ok(!protectedHTML.includes(unsafeText));
});

test("screenshot attachment clips the verified original coordinate region rather than relabeling a full image", async () => {
  const bytes = await sharp({ create: { width: 160, height: 100, channels: 4, background: "#ffffff" } }).png().toBuffer();
  const metadata = await sharp(bytes).metadata();
  const html = renderToStaticMarkup(createElement(ScreenshotRegion, {
    source: "data:image/png;base64," + bytes.toString("base64"), bounds: [10, 20, 110, 70], width: metadata.width, height: metadata.height, name: "按钮区域",
  }));
  assert.match(html, /viewBox="10 20 100 50"/);
  assert.match(html, /<image[^>]+width="160" height="100"/);
  assert.match(html, /原截图的附件区域/);
  const invalid = renderToStaticMarkup(createElement(ScreenshotRegion, { source: "unused", bounds: [10, 20, 200, 70], width: metadata.width, height: metadata.height, name: "越界" }));
  assert.match(invalid, /范围超出原截图/);
  assert.doesNotMatch(invalid, /<svg/);
});
