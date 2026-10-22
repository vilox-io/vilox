import test from "node:test";
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { exchangeIsGRPC, flowMockRule, flowRequestMatcher } from "../src/network-flow-mock.ts";
import { flowJSONPatchRule } from "../src/network-rules.ts";

const digest = (value) => createHash("sha256").update(value).digest("hex");
function evidence(id, kind, bytes, changes = {}) {
  const data = Buffer.isBuffer(bytes) ? bytes : Buffer.from(bytes);
  return { item: { evidenceId: id, workspaceId: "project", kind, availability: "available", encrypted: true,
    sensitive: true, size: String(data.length + 28), hash: digest("stored authenticated ciphertext"), ...changes }, base64: data.toString("base64") };
}
function captured(bytes = Buffer.from('{"results":["Vilox"]}')) {
  const exchange = { version: 1, flowId: "flow-search", request: { method: "GET", url: "https://api.example/search?q=real%20value&limit=20", headers: { Authorization: ["Bearer actual-token"] } },
    response: { status: 200, headers: { "Content-Type": ["application/json"], "Content-Length": [String(bytes.length)],
      Connection: ["keep-alive, X-Internal", "X-Second"], "X-Internal": ["connection-only"], "X-Second": ["connection-only"],
      "Proxy-Connection": ["keep-alive"], "Set-Cookie": ["a=one; Path=/", "b=two; Expires=Wed, 21 Oct 2037 07:28:00 GMT"] } } };
  const flow = { flowId: exchange.flowId, lifecycle: "closed", method: "GET", url: "not an original URL", status: 200,
    exchangeRef: "exchange", responseBodyRef: "response", responseSize: String(bytes.length), responseHash: digest(bytes),
    responseHeaders: { "Set-Cookie": "[redacted]", "Content-Type": "wrong-summary" } };
  const reads = [];
  const payloads = { exchange: evidence("exchange", "network_exchange", JSON.stringify(exchange)), response: evidence("response", "response_body", bytes) };
  return { flow, exchange, payloads, bytes, reads, read: async (id) => { reads.push(id); if (!payloads[id]) throw new Error("missing raw object: " + id); return payloads[id]; },
    updateExchange() { payloads.exchange = evidence("exchange", "network_exchange", JSON.stringify(exchange)); } };
}

test("gRPC classification uses the media type token in each original or delivered header", () => {
  for (const [contentType, expected] of [
    ["application/grpc", true], ["application/grpc+proto", true], ["application/grpc+foo{bar}", true], ["Application/GRPC+json; charset=utf-8", true],
    ["application/grpc; charset=utf-8", true], ["application/grpc-web", false], ["application/grpc-web+proto", false],
    [" \tapplication/grpc+proto \t; charset=utf-8", true], ["\u0085application/grpc", false],
    ["\ufeffapplication/grpc", false], ["application/grpc+\u212a", false], ["application/grpc\r\n", false],
    ["application/grpc-web-text+proto", false], ["application/grpcfoo+json", false], ["application/grpc/invalid", false],
    ["application/json; name=application/grpc", false],
  ]) for (const side of ["request", "response", "deliveredResponse"]) {
    const exchange = { request: { headers: {} }, response: { headers: {} }, deliveredResponse: { headers: {} } };
    exchange[side].headers["Content-Type"] = [contentType];
    assert.equal(exchangeIsGRPC(exchange), expected, `${side}: ${contentType}`);
  }
});

test("gRPC-like HTTP types retain opaque Mock bytes and JSON media types remain editable", async () => {
  for (const contentType of ["application/grpcfoo+json", "application/grpc-web+proto", "application/grpc-web-text+proto"]) {
    const bytes = contentType.endsWith("+json") ? Buffer.from('{"value":1}') : Buffer.from([0x80, 0, 0, 0, 0]);
    const capture = captured(bytes);
    capture.exchange.request.headers["Content-Type"] = [contentType];
    capture.exchange.response.headers["Content-Type"] = [contentType];
    capture.updateExchange();
    const rule = await flowMockRule(capture.flow, "project", capture.read);
    assert.equal(rule.grpc, undefined);
    assert.equal(rule.grpcTrailersOnly, undefined);
    assert.equal(rule.trailers, undefined);
    assert.deepEqual(rule.headers["Content-Type"], [contentType]);
    assert.deepEqual(Buffer.from(rule.bodyBase64, "base64"), bytes);
    if (contentType.endsWith("+json")) {
      const patch = await flowJSONPatchRule(capture.flow, "project", capture.read, "response", [{ op: "replace", path: "/value", value: 2 }]);
      assert.equal(patch.action, "jsonPatch");
      assert.equal(patch.grpc, undefined);
    }
  }
});

test("Flow to Mock uses raw exchange URL/headers, preserving repeated Set-Cookie without summary fallback", async () => {
  const capture = captured();
  const rule = await flowMockRule(capture.flow, "project", capture.read);
  assert.deepEqual(capture.reads, ["exchange", "response"]);
  assert.equal(rule.path, "/search");
  assert.deepEqual({ ...rule.query }, { q: "real value", limit: "20" });
  assert.deepEqual(Buffer.from(rule.bodyBase64, "base64"), capture.bytes);
  assert.deepEqual(rule.headers, { "Content-Type": ["application/json"], "Set-Cookie": capture.exchange.response.headers["Set-Cookie"] });
  assert.notEqual(rule.headers["Set-Cookie"], capture.exchange.response.headers["Set-Cookie"], "draft must own its value array");
});

test("Flow to Mock prioritizes actual delivered metadata and body after rewriting", async () => {
  const capture = captured(Buffer.from('{"title":"old"}'));
  const delivered = Buffer.from('{"title":"new"}');
  Object.assign(capture.flow, { deliveredResponseBodyRef: "delivered", deliveredResponseHash: digest(delivered), deliveredResponseSize: String(delivered.length) });
  capture.exchange.deliveredResponse = { status: 200, headers: { "Content-Type": ["application/json"], "Content-Length": [String(delivered.length)], "Set-Cookie": ["updated=1", "second=2"] } };
  capture.updateExchange();
  capture.payloads.delivered = evidence("delivered", "delivered_response_body", delivered);
  const rule = await flowMockRule(capture.flow, "project", capture.read);
  assert.deepEqual(capture.reads, ["exchange", "delivered"]);
  assert.deepEqual(Buffer.from(rule.bodyBase64, "base64"), delivered);
  assert.deepEqual(rule.headers["Set-Cookie"], ["updated=1", "second=2"]);
  assert.equal(rule.headers["Content-Length"], undefined);
  assert.ok(!JSON.stringify(rule).includes("old"));
});

test("changed response gaps never fall back to the original response", async () => {
  for (const fields of [{ deliveredResponseBodyRef: "delivered" }, { deliveredResponseHash: digest("new") }, { deliveredResponseSize: "3" },
    { deliveredResponseHash: digest(""), deliveredResponseSize: "0" }]) {
    const capture = captured();
    Object.assign(capture.flow, fields);
    capture.exchange.deliveredResponse = { status: 200, headers: {} }; capture.updateExchange();
    await assert.rejects(flowMockRule(capture.flow, "project", capture.read), /不完整|缺少完整/);
    assert.deepEqual(capture.reads, ["exchange"]);
  }
  const capture = captured();
  Object.assign(capture.flow, { deliveredResponseBodyRef: "delivered", deliveredResponseHash: digest("new"), deliveredResponseSize: "3" });
  await assert.rejects(flowMockRule(capture.flow, "project", capture.read), /原文状态缺失/);
});

test("missing, expired, truncated, cross-project or mismatched raw metadata is rejected", async () => {
  const base = captured();
  await assert.rejects(flowMockRule({ ...base.flow, exchangeRef: undefined }, "project", base.read), /缺少原始/);
  assert.deepEqual(base.reads, []);
  for (const change of [{ workspaceId: "other" }, { evidenceId: "different" }, { kind: "network_flow" }, { availability: "expired" }, { truncated: true }, { expiresAt: "2000-01-01T00:00:00Z" }]) {
    const capture = captured(); Object.assign(capture.payloads.exchange.item, change);
    await assert.rejects(flowMockRule(capture.flow, "project", capture.read), /原文证据/);
  }
  for (const mutate of [(value) => { value.version = 2; }, (value) => { value.flowId = "other-flow"; },
    (value) => { value.request.method = "POST"; }, (value) => { value.response.status = 500; },
    (value) => { value.response.headers["Set-Cookie"] = "scalar-is-invalid"; }]) {
    const capture = captured(); mutate(capture.exchange); capture.updateExchange();
    await assert.rejects(flowMockRule(capture.flow, "project", capture.read), /不一致|不符合/);
  }
});

test("open, interrupted or absent lifecycle cannot become a complete Mock even with complete-looking bytes", async () => {
  const capture = captured();
  for (const lifecycle of ["open", "interrupted", undefined])
    await assert.rejects(flowMockRule({ ...capture.flow, lifecycle, incomplete: false, truncated: false }, "project", capture.read), /只有已结束/);
  assert.deepEqual(capture.reads, []);
});

test("complete body identity is checked for both original and delivered evidence", async () => {
  for (const changed of [false, true]) {
    const capture = captured();
    const reference = changed ? "delivered" : "response";
    if (changed) {
      Object.assign(capture.flow, { deliveredResponseBodyRef: reference, deliveredResponseHash: capture.flow.responseHash, deliveredResponseSize: capture.flow.responseSize });
      capture.exchange.deliveredResponse = capture.exchange.response; capture.updateExchange();
      capture.payloads.delivered = evidence(reference, "delivered_response_body", capture.bytes);
    }
    capture.payloads[reference].base64 = Buffer.from("tampered body").toString("base64");
    await assert.rejects(flowMockRule(capture.flow, "project", capture.read), /完整实际交付响应/);
  }
  const capture = captured();
  capture.payloads.response.item.kind = "decoded_response_body";
  await assert.rejects(flowMockRule(capture.flow, "project", capture.read), /原文证据/);
  const unencrypted = captured();
  Object.assign(unencrypted.payloads.exchange.item, { encrypted: false, size: "incorrect", hash: digest("wrong") });
  await assert.rejects(flowMockRule(unencrypted.flow, "project", unencrypted.read), /哈希校验失败/);
});

test("exact matcher preserves escaped paths, dot segments and IPv6 while refusing lossy queries", async () => {
  const capture = captured();
  for (const query of ["q=one&q=two", "q=", "=value"]) {
    capture.exchange.request.url = "https://api.example/search?" + query;
    assert.throws(() => flowRequestMatcher(capture.flow, capture.exchange), /重复或空查询参数/);
  }
  capture.exchange.request.url = "https://[2001:0db8::1]:8443/a%20b/../c?q=real";
  const matcher = flowRequestMatcher(capture.flow, capture.exchange);
  assert.equal(matcher.host, "2001:0db8::1");
  assert.equal(matcher.path, "/a b/../c");
  assert.equal(matcher.query.q, "real");
});

test("proven empty response and raw compression survive; gaps and unsupported protocols are explicit", async () => {
  const empty = captured(Buffer.alloc(0)); delete empty.flow.responseBodyRef;
  const rule = await flowMockRule(empty.flow, "project", empty.read);
  assert.equal(rule.body, ""); assert.deepEqual(empty.reads, ["exchange"]);
  const gzip = captured(Buffer.from([31, 139, 8, 0]));
  gzip.exchange.response.headers = { "Content-Encoding": ["gzip"] }; gzip.updateExchange();
  const raw = await flowMockRule(gzip.flow, "project", gzip.read);
  assert.deepEqual(raw.headers["Content-Encoding"], ["gzip"]);
  assert.deepEqual(Buffer.from(raw.bodyBase64, "base64"), gzip.bytes);
  for (const field of ["incomplete", "truncated"])
    await assert.rejects(flowMockRule({ ...gzip.flow, [field]: true }, "project", gzip.read), /未完成或已截断/);
  await assert.rejects(flowMockRule({ ...gzip.flow, grpc: true, grpcFrameCount: 2, grpcStatus: "0" }, "project", gzip.read), /协议不一致/);
  await assert.rejects(flowMockRule({ ...gzip.flow, websocketFrameCount: 2 }, "project", gzip.read), /WebSocket/);
});

test("gRPC Mock validates actual delivered unary framing and raw trailers rather than stale summaries", async () => {
  const unary = Buffer.from([0, 0, 0, 0, 1, 8]);
  const capture = captured(Buffer.from([0, 0, 0, 0, 0]));
  capture.exchange.response.headers = { "Content-Type": ["application/grpc+proto"] };
  capture.exchange.request.method = "POST"; capture.flow.method = "POST";
  capture.exchange.deliveredResponse = { status: 200, grpcTrailersOnly: false, headers: { "Content-Type": ["application/grpc+proto"] }, trailers: { "Grpc-Status": ["0"] } };
  Object.assign(capture.flow, { grpc: true, grpcFrameCount: 0, deliveredResponseBodyRef: "delivered", deliveredResponseHash: digest(unary), deliveredResponseSize: String(unary.length) });
  capture.payloads.delivered = evidence("delivered", "delivered_response_body", unary);
  capture.updateExchange();
  const rule = await flowMockRule(capture.flow, "project", capture.read);
  assert.equal(rule.grpc, true);
  assert.deepEqual(Buffer.from(rule.bodyBase64, "base64"), unary);
  capture.exchange.deliveredResponse.trailers["Grpc-Status"] = ["7"]; capture.updateExchange();
  assert.deepEqual((await flowMockRule(capture.flow, "project", capture.read)).trailers["grpc-status"], ["7"]);
  capture.exchange.deliveredResponse.trailers["Grpc-Status"] = ["0"]; capture.updateExchange();
  const stream = Buffer.concat([unary, unary]);
  Object.assign(capture.flow, { deliveredResponseHash: digest(stream), deliveredResponseSize: String(stream.length) });
  capture.payloads.delivered = evidence("delivered", "delivered_response_body", stream);
  await assert.rejects(flowMockRule(capture.flow, "project", capture.read), /gRPC unary/);
});

test("gRPC errors preserve proven terminal shape and repeated/binary metadata with no invented message", async () => {
  for (const only of [false, true]) {
    const capture = captured(Buffer.alloc(0));
    capture.exchange.request.method = "POST"; capture.flow.method = "POST"; capture.flow.grpc = true;
    delete capture.flow.responseBodyRef;
    const metadata = { "Grpc-Status": ["14"], "Grpc-Message": ["try%20later%25"], "X-Repeat": ["one", "two"], "X-Text": ["first", "second"], "X-Data-Bin": ["AQI=", "AwQ"], "Grpc-Status-Details-Bin": ["CA4="] };
    capture.exchange.response = { status: 200, protocol: "HTTP/2.0", grpcTrailersOnly: only,
      headers: { "Content-Type": ["application/grpc+proto"], ...(only ? metadata : { "X-Initial": ["kept"] }) }, trailers: only ? {} : metadata };
    capture.updateExchange();
    const rule = await flowMockRule(capture.flow, "project", capture.read);
    assert.equal(rule.grpcTrailersOnly, only);
    assert.equal(rule.body, ""); assert.equal(rule.bodyBase64, undefined);
    assert.deepEqual(rule.trailers, Object.fromEntries(Object.entries(metadata).map(([key, values]) => [key.toLowerCase(), values])));
    assert.deepEqual(capture.reads, ["exchange"]);
    assert.equal(rule.headers["Grpc-Status"], undefined);
    assert.deepEqual(rule.headers["X-Initial"], only ? undefined : ["kept"]);
    assert.notEqual(rule.trailers["x-repeat"], metadata["X-Repeat"]);
  }
});

test("gRPC Flow to Mock refuses absent shape, mixed terminal blocks and missing status without guessing", async () => {
  for (const mutate of [
    (r) => { delete r.grpcTrailersOnly; },
    (r) => { r.grpcTrailersOnly = true; },
    (r) => { r.headers["Grpc-Status"] = ["7"]; },
    (r) => { delete r.trailers["Grpc-Status"]; },
    (r) => { r.trailers["grpc-status"] = ["14"]; },
  ]) {
    const capture = captured(Buffer.alloc(0)); capture.exchange.request.method = "POST"; capture.flow.method = "POST"; delete capture.flow.responseBodyRef;
    capture.exchange.response = { status: 200, grpcTrailersOnly: false, headers: { "Content-Type": ["application/grpc+proto"] }, trailers: { "Grpc-Status": ["7"] } };
    mutate(capture.exchange.response); capture.updateExchange();
    await assert.rejects(flowMockRule(capture.flow, "project", capture.read), /形状证据|block 冲突|初始头|终端状态|重复字段/);
  }
});
