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
import { SCHEMA_HASH } from "../src/generated/protocol.ts";
import { NETWORK_REVIEW_LOSSES, networkReviewLoss, networkReviewMatches, reviewNetworkDraft } from "../src/network-review.ts";

const require = createRequire(import.meta.url);
let temporary, NetworkReviewSamples, NetworkReviewReceipt;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-network-review-"));
  const output = join(temporary, "network.mjs");
  await build({ entryPoints: [resolve("src/features/Network.tsx")], outfile: output, bundle: true, format: "esm", platform: "node",
    plugins: [{ name: "shared-react", setup(builder) { builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true })); } }] });
  ({ NetworkReviewSamples, NetworkReviewReceipt } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });

const rules = [{ id: "search-empty", action: "mock", status: 200, body: "[]" }];
function draft(patch = {}) { return { workspace: "project", sourceKey: "session-A/binding-A/2", version: 1, source: JSON.stringify(rules), flowIds: ["flow-A"], ...patch }; }
function receipt(flowIds = ["flow-A"], patch = {}) {
  return { reviewId: "review-immutable", rulesHash: "a".repeat(64), schemaHash: SCHEMA_HASH,
    createdAt: new Date(Date.now() - 1000).toISOString(), expiresAt: new Date(Date.now() + 60_000).toISOString(), ruleCount: 1,
    losses: [{ code: "STATIC_RESPONSE_NOT_TIMING_REPLAY", ruleId: "search-empty" }],
    samples: flowIds.map((flowId) => ({ flowId, state: "matched", ruleId: "search-empty", action: "mock" })), ...patch };
}
function deferred() { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no; }); return { promise, resolve, reject }; }
function elements(node) { return Array.isArray(node) ? node.flatMap(elements) : !node || typeof node !== "object" ? [] : [node, ...[].concat(node.props?.children ?? []).flatMap(elements)]; }

test("review sends only the exact draft and explicit loaded sample IDs; it never applies, opens a listener or reads other raw flows", async () => {
  const value = draft(), calls = [];
  const result = await reviewNetworkDraft(value, () => value, async (...args) => { calls.push(args); return receipt(); });
  assert.deepEqual(calls, [["network.review", "project", { rules, flowIds: ["flow-A"] }]]);
  assert.equal(result.review.reviewId, "review-immutable");
  assert.equal(networkReviewMatches(result, value), true);
  value.flowIds.push("flow-C");
  assert.deepEqual(result.draft.flowIds, ["flow-A"]);
  assert.equal(networkReviewMatches(result, value), false);
});

test("zero samples is a valid semantic review and exposes that no request was replayed", async () => {
  const value = draft({ flowIds: [] }), calls = [];
  const result = await reviewNetworkDraft(value, () => value, async (...args) => {
    calls.push(args); return receipt([], { losses: [{ code: "NO_TRAFFIC_SAMPLES" }] });
  });
  assert.deepEqual(calls[0][2], { rules, flowIds: [] });
  const html = renderToStaticMarkup(createElement(NetworkReviewReceipt, { review: result.review }));
  assert.match(html, /没有请求匹配回放结果/);
  assert.match(html, /仅完成规则语义校验/);
  assert.match(html, /不能视为实战通过/);
});

test("invalid JSON and an excessive or duplicate sample selection fail before any RPC", async () => {
  let calls = 0;
  const invoke = async () => { calls++; return receipt(); };
  for (const patch of [{ source: "{" }, { source: "{}" }, { flowIds: ["same", "same"] }, { flowIds: [""] },
    { flowIds: Array.from({ length: 101 }, (_, i) => `flow-${i}`) }]) {
    const value = draft(patch);
    await assert.rejects(reviewNetworkDraft(value, () => value, invoke));
  }
  assert.equal(calls, 0);
});

test("edits, sample changes, workspace/source switches and their ABA returns cannot accept a late review", async () => {
  for (const changed of [
    { source: "[]", version: 2 }, { source: JSON.stringify(rules), version: 3 },
    { flowIds: ["flow-B"], version: 2 }, { workspace: "other", version: 2 },
    { sourceKey: "session-B/binding-B/2", version: 2 }, { sourceKey: "session-A/binding-A/2", version: 3 },
  ]) {
    const value = draft(), pending = deferred(); let latest = value;
    const operation = reviewNetworkDraft(value, () => latest, async () => pending.promise);
    latest = { ...value, ...changed };
    pending.resolve(receipt());
    assert.equal(await operation, null, JSON.stringify(changed));
  }
  const value = draft(), pending = deferred(); let online = true;
  const operation = reviewNetworkDraft(value, () => online ? value : null, async () => pending.promise);
  online = false; pending.resolve(receipt());
  assert.equal(await operation, null);
});

test("a review is usable only with the current exact local version and before its expiry", async () => {
  const value = draft(), result = await reviewNetworkDraft(value, () => value, async () => receipt());
  for (const changed of [{ version: 2 }, { source: "[]" }, { workspace: "other" }, { sourceKey: "other" }, { flowIds: [] }])
    assert.equal(networkReviewMatches(result, { ...value, ...changed }), false);
  assert.equal(networkReviewMatches(result, value, Date.parse(result.review.expiresAt) - 1), true);
  assert.equal(networkReviewMatches(result, value, Date.parse(result.review.expiresAt)), false);
});

test("malformed or differently scoped Engine review receipts cannot unlock application", async () => {
  for (const patch of [{ reviewId: "" }, { rulesHash: "not-a-hash" }, { schemaHash: "b".repeat(64) }, { ruleCount: 2 },
    { createdAt: "invalid" }, { expiresAt: new Date(0).toISOString() }, { samples: [] },
    { samples: [{ flowId: "flow-C", state: "passthrough" }] },
    { samples: [{ flowId: "flow-A", state: "unrecognized" }] },
    { samples: [{ flowId: "flow-A", state: "matched" }] }, { losses: [{ code: null }] }]) {
    const value = draft();
    await assert.rejects(reviewNetworkDraft(value, () => value, async () => receipt(["flow-A"], patch)), /审查回执与当前草稿/);
  }
  const value = draft({ flowIds: ["flow-A", "flow-B"] });
  await assert.rejects(reviewNetworkDraft(value, () => value, async () => receipt(["flow-A", "flow-A"])), /审查回执/);
  for (const sample of [{ flowId: "flow-A", state: "matched", ruleId: "unknown", action: "mock" },
    { flowId: "flow-A", state: "matched", ruleId: "search-empty", action: "patch" },
    { flowId: "flow-A", state: "passthrough", ruleId: "search-empty" }]) {
    const single = draft();
    await assert.rejects(reviewNetworkDraft(single, () => single, async () => receipt(["flow-A"], { samples: [sample] })), /审查回执/);
  }
});

test("Engine rejection propagates without automatic review retry or application", async () => {
  const value = draft(); let calls = 0;
  await assert.rejects(reviewNetworkDraft(value, () => value, async () => { calls++; throw new Error("NETWORK_REVIEW_POLICY_CHANGED"); }), /POLICY_CHANGED/);
  assert.equal(calls, 1);
});

test("the chooser starts with no samples, toggles only the chosen ID and caps additions at 100", () => {
  const flows = Array.from({ length: 101 }, (_, i) => ({ flowId: `flow-${i}`, method: "GET", url: `https://test/${i}`, lifecycle: "closed" }));
  const toggles = [], view = (selected) => elements(NetworkReviewSamples({ flows, selected, disabled: false, toggle(id) { toggles.push(id); }, clear() {} }));
  const initial = view([]).filter((node) => node.type === "input");
  assert.equal(initial.every((input) => !input.props.checked && !input.props.disabled), true);
  initial[5].props.onChange(); assert.deepEqual(toggles, ["flow-5"]);
  const selected = flows.slice(0, 100).map((flow) => flow.flowId), full = view(selected).filter((node) => node.type === "input");
  assert.equal(full[0].props.disabled, false);
  assert.equal(full[100].props.disabled, true);
  const html = renderToStaticMarkup(createElement(NetworkReviewSamples, { flows: flows.slice(0, 1), selected: [], disabled: false, toggle() {}, clear() {} }));
  assert.match(html, /审查时 Engine 才读取所选原文/);
  assert.doesNotMatch(html, /checked=""/);
});

test("every canonical loss has a fixed explanation and sample results distinguish unavailable, pass-through and matched", () => {
  assert.equal(Object.keys(NETWORK_REVIEW_LOSSES).length, 9);
  for (const code of Object.keys(NETWORK_REVIEW_LOSSES)) assert.equal(typeof networkReviewLoss(code), "string");
  for (const code of ["NEW_CODE", "constructor", "__proto__"]) assert.match(networkReviewLoss(code), /审查局限/);
  const html = renderToStaticMarkup(createElement(NetworkReviewReceipt, { expired: true, review: receipt([], {
    losses: Object.keys(NETWORK_REVIEW_LOSSES).map((code) => ({ code, flowId: "flow-A", ruleId: "search-empty" })),
    samples: [{ flowId: "flow-A", state: "matched", ruleId: "search-empty", action: "mock" },
      { flowId: "flow-B", state: "passthrough" }, { flowId: "flow-C", state: "unavailable" }],
  }) }));
  for (const text of ["已过期", "规则 hash", "协议 hash", "命中规则", "未命中，正常透传", "原文不可回放", "没有执行或验证 body 变换", "a".repeat(64)])
    assert.ok(html.includes(text), text);
});
