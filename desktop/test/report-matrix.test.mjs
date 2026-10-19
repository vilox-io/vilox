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
let temporary;
let ReportView;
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
  ({ ReportView } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });
function render(cell, extra = {}) {
  const report = {
    version: "1.0.0", workspaceId: "w", sealedAt: "2026-10-18T00:00:00Z",
    run: { runId: "run", deviceIds: ["device"], verdict: { headline: "incomplete", exitCode: 3, reasons: [], flags: [] }, cleanup: [] },
    attempts: [], devices: [{ deviceId: "device", alias: "测试设备" }],
    matrix: [{ testId: "test", title: "指定平台用例", deviceId: "device", ...cell }],
    notice: "masked", manifestHash: "sealed", sealedPayloadBase64: "",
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
test("explicit inapplicability needs no verdict and never crashes report rendering", () => {
  const html = render({ applicable: false });
  assert.match(html, /平台不适用/);
  assert.doesNotMatch(html, /badge pass/);
});
test("applicable incomplete cell keeps its incomplete verdict", () => {
  const html = render({ applicable: true, status: "not_run", verdict: { headline: "incomplete" } });
  assert.doesNotMatch(html, /平台不适用/);
  assert.match(html, /badge incomplete/);
});
function input(inputId, operation, extra = {}) {
  return {
    inputId, operation, deviceId: "device", ownerId: "run", epoch: "epoch",
    providerInstance: "fake-provider", payloadHash: "hash", studioState: "dispatching",
    settlement: "settled_ok", createdAt: "2026-10-18T00:00:00Z", ...extra,
  };
}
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
    nativeInputs: [input("shared-input", "tap", { attemptId: "attempt-1", settlement: "unknown_maybe_dispatched" })],
  });
  assert.equal((html.match(/data-input-id="shared-input"/g) ?? []).length, 1);
  assert.match(html, /\? 操作未确认/);
  assert.match(html, /未记录终止依据/);
  assert.match(html, /timeline-dot undetermined/);
  assert.doesNotMatch(html, /原生终止回执/);
});
test("retry shows the frozen previous attempt, reset input and next attempt relation", () => {
  const reset = input("reset-before-retry", "reset", {
    attemptId: "attempt-first",
    receipt: { outcome: "native_settled_ok", source: "native_journal", terminalBasis: "application_reset_completed" },
  });
  const html = render({}, {
    attempts: [attempt("attempt-first", 0), attempt("attempt-retry", 1)],
    nativeInputs: [reset],
    nativeInputOrigins: [{ inputId: reset.inputId, runId: "run", deviceId: "device", holdId: "run-hold", attemptId: "attempt-first", purpose: "reset" }],
    retryLinks: [{ attemptId: "attempt-retry", previousAttemptId: "attempt-first", resetInputId: reset.inputId, testId: "test", deviceId: "device" }],
  });
  assert.match(html, /重试因果/);
  assert.match(html, /data-retry-attempt="attempt-retry"/);
  assert.match(html, /第 1 次尝试 · test → 重置/);
  assert.match(html, /→ 第 2 次尝试 · test/);
  assert.match(html, /application_reset_completed/);
});
test("failed native settlement is red and missing retry input is stated without a fabricated receipt", () => {
  const html = render({}, {
    nativeInputs: [input("failed-install", "install", { settlement: "settled_error" })],
    retryLinks: [{ attemptId: "retry", previousAttemptId: "previous", resetInputId: "missing-reset", testId: "test", deviceId: "device" }],
  });
  assert.match(html, /timeline-dot fail/);
  assert.match(html, /已结算失败/);
  assert.match(html, /关联的重置记录不可用/);
  assert.doesNotMatch(html, /timeline-dot pass/);
});
