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
import { flowLifecycleLabel } from "../src/network-inspection.ts";

const require = createRequire(import.meta.url);
let temporary, SessionRuleEditor, FlowMockDraftAction;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-network-access-"));
  const output = join(temporary, "network.mjs");
  await build({ entryPoints: [resolve("src/features/Network.tsx")], outfile: output,
    bundle: true, format: "esm", platform: "node", define: { "import.meta.env.DEV": "false" },
    plugins: [{ name: "shared-react", setup(builder) {
      builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true }));
    } }],
  });
  ({ SessionRuleEditor, FlowMockDraftAction } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });
const session = { sessionId: "session", workspaceId: "project", deviceId: "device", generation: "2", state: "active", address: "127.0.0.1:1234", sourceAddress: "127.0.0.1", proxyAuth: false, rules: [] };

test("omitted rule bodies are status-only, not an empty rule set or an editable old draft", () => {
  const raw = "cookie-original-value-must-not-render";
  const html = renderToStaticMarkup(createElement(SessionRuleEditor, { session: { ...session, rulesOmitted: true }, online: true,
    source: JSON.stringify([{ headers: { "Set-Cookie": [raw] } }]), notice: raw, change() {}, review() {}, apply() {} }));
  assert.match(html, /当前连接仅能查看会话状态，规则正文未提供/);
  assert.ok(!html.includes(raw));
  assert.match(html, /<textarea[^>]+disabled=""[^>]*><\/textarea>/);
  assert.doesNotMatch(html, /保存规则修订/);
  assert.match(html, /<button[^>]+disabled=""[^>]*>预览草稿（可选）<\/button>/);
  assert.match(html, /<button[^>]+disabled=""[^>]*>应用到勾选会话<\/button>/);
  assert.doesNotMatch(html, /没有规则|无规则|>\[\]<\/textarea>/);
});

test("a normal authorized Desktop connection can edit an actual empty rule set without another approval", () => {
  const html = renderToStaticMarkup(createElement(SessionRuleEditor, { session, online: true, source: "[]", notice: "", change() {}, review() {}, apply() {} }));
  assert.match(html, />\[\]<\/textarea>/);
  assert.doesNotMatch(html, /<textarea[^>]+disabled|规则正文未提供|审批/);
  assert.match(html, /<button>预览草稿（可选）<\/button>/);
  assert.match(html, /<button[^>]+disabled=""[^>]*>应用到勾选会话<\/button>/);
});

test("raw Flow drafting requires both a provided-rule connection and an explicitly closed flow", () => {
  const flow = { flowId: "flow", lifecycle: "closed" };
  const omitted = renderToStaticMarkup(createElement(FlowMockDraftAction, { flow, rulesOmitted: true, online: true, loading: false, create() {} }));
  assert.match(omitted, /规则正文未提供/);
  assert.match(omitted, /disabled=""/);
  for (const lifecycle of ["open", "interrupted", undefined]) {
    const html = renderToStaticMarkup(createElement(FlowMockDraftAction, { flow: { ...flow, lifecycle }, rulesOmitted: false, online: true, loading: false, create() {} }));
    assert.match(html, /disabled=""/);
    assert.notEqual(flowLifecycleLabel({ lifecycle }), "已结束");
  }
  assert.equal(flowLifecycleLabel({ lifecycle: "open" }), "进行中");
  assert.equal(flowLifecycleLabel({ lifecycle: "closed" }), "已结束");
  assert.equal(flowLifecycleLabel({ lifecycle: "interrupted" }), "已中断");
});
