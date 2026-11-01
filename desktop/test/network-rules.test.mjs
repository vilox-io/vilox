import test from "node:test";
import assert from "node:assert/strict";
import { parseNetworkRules } from "../src/network-rules.ts";
import { appendNetworkRuleDraft, flowJSONPatchRule, makeJSONPatchOperation } from "../src/network-rules.ts";
import { createRequire } from "node:module";
import { readFileSync } from "node:fs";
import { createHash } from "node:crypto";
import { flowMockRule } from "../src/network-flow-mock.ts";

const require = createRequire(new URL("../../worker/package.json", import.meta.url));
const Ajv2020 = require("ajv/dist/2020").default;
const YAML = require("yaml");
const schema = JSON.parse(readFileSync(new URL("../../contracts/generated/schema.json", import.meta.url), "utf8"));
const ajv = new Ajv2020({ strict: false, allErrors: true });
ajv.addSchema(schema);
const validateRule = ajv.compile({ $ref: schema.$id + "#/$defs/NetworkRule" });
const validateReview = ajv.compile({ $ref: schema.$id + "#/x-methods/network.review/params" });
const validateApply = ajv.compile({ $ref: schema.$id + "#/x-methods/network.apply/params" });

test("network rule editor preserves ProtoJSON large integer strings and rejects rounded Numbers", () => {
  const exact = '[{"id":"big","action":"patch","patches":[{"path":["id"],"op":"set","value":"9007199254740993"}]}]';
  assert.equal(parseNetworkRules(exact)[0].patches[0].value, "9007199254740993");
  assert.throws(() => parseNetworkRules(exact.replace('"9007199254740993"', '9007199254740993')), /十进制字符串/);
  assert.equal(parseNetworkRules('[{"id":"ok","action":"mock","status":200}]')[0].status, 200);
  assert.throws(() => parseNetworkRules('{}'), /数组/);
});

test("response headers require arrays and retain all repeated Set-Cookie values", () => {
  const values = ["a=one", "b=two; Expires=Wed, 21 Oct 2037 07:28:00 GMT"];
  const rule = { id: "cookies", action: "mock", status: 200, headers: { "Set-Cookie": values } };
  assert.deepEqual(parseNetworkRules(JSON.stringify([rule]))[0].headers["Set-Cookie"], values);
  assert.equal(validateRule(rule), true, JSON.stringify(validateRule.errors));
  assert.throws(() => parseNetworkRules('[{"headers":{"Set-Cookie":"a=one"}}]'), /字符串数组/);
  assert.equal(validateRule({ ...rule, headers: { "Set-Cookie": "a=one" } }), false);
});

test("JSON editor produces six RFC operations including escaped/root pointers without losing presence", () => {
  const operations = [
    makeJSONPatchOperation("add", "/items/-", "", '{"title":"new"}'),
    makeJSONPatchOperation("remove", "/obsolete"),
    makeJSONPatchOperation("replace", "/a~1b/~0value", "", "null"),
    makeJSONPatchOperation("test", "/enabled", "", "false"),
    makeJSONPatchOperation("move", "/moved", "/old"),
    makeJSONPatchOperation("copy", "/copied", ""),
  ];
  assert.deepEqual(operations[2], { op: "replace", path: "/a~1b/~0value", value: null });
  assert.deepEqual(operations[5], { op: "copy", path: "/copied", from: "" });
  const rule = { id: "json", action: "jsonPatch", direction: "response", jsonPatches: operations, onError: "failClosed" };
  assert.equal(validateRule(rule), true, JSON.stringify(validateRule.errors));
  assert.equal(validateReview({ rules: [rule], flowIds: [] }), true, JSON.stringify(validateReview.errors));
  for (const op of ["add", "replace", "test"])
    assert.throws(() => makeJSONPatchOperation(op, "/field", "", ""), /必须提供 JSON value/);
  for (const path of ["not-a-pointer", "/bad~2escape", "/trailing~"])
    assert.throws(() => makeJSONPatchOperation("remove", path), /JSON Pointer/);
  assert.throws(() => makeJSONPatchOperation("add", "/id", "", "9007199254740993"), /精确范围/);
});

test("JSON draft reads actual raw request matchers, preserves operation order and has no application side effect", async () => {
  const exchange = { version: 1, flowId: "flow", request: { method: "POST", url: "https://api.example/search?q=actual", headers: { "Content-Type": ["application/json"] } } };
  const bytes = Buffer.from(JSON.stringify(exchange));
  const payload = { item: { evidenceId: "raw", workspaceId: "project", kind: "network_exchange", availability: "available", size: String(bytes.length), hash: createHash("sha256").update(bytes).digest("hex") }, base64: bytes.toString("base64") };
  const calls = [];
  const read = async (id) => { calls.push(id); return payload; };
  const flow = { flowId: "flow", lifecycle: "closed", method: "POST", url: "summary-not-used", exchangeRef: "raw" };
  const operations = [makeJSONPatchOperation("test", "/version", "", "1"), makeJSONPatchOperation("replace", "/title", "", '"updated"')];
  const rule = await flowJSONPatchRule(flow, "project", read, "request", operations);
  assert.deepEqual(calls, ["raw"]);
  assert.equal(rule.action, "jsonPatch"); assert.equal(rule.direction, "request");
  assert.equal(rule.method, "POST"); assert.equal(rule.host, "api.example"); assert.equal(rule.path, "/search");
  assert.deepEqual({ ...rule.query }, { q: "actual" });
  assert.deepEqual(rule.jsonPatches, operations);
  assert.equal(validateRule(rule), true, JSON.stringify(validateRule.errors));
  const draft = appendNetworkRuleDraft("[]", rule);
  assert.deepEqual(parseNetworkRules(draft), [JSON.parse(JSON.stringify(rule))]);
  assert.throws(() => appendNetworkRuleDraft(draft, rule), /同名规则草稿/);
  await assert.rejects(flowJSONPatchRule({ ...flow, grpc: true }, "project", read, "response", operations), /gRPC/);
  await assert.rejects(flowJSONPatchRule(flow, "project", read, "response", []), /至少一个/);
  const websocket = { ...exchange, response: { status: 101, headers: {} } };
  await assert.rejects(flowJSONPatchRule(flow, "project", async () => {
    const raw = Buffer.from(JSON.stringify(websocket));
    return { item: { ...payload.item, size: String(raw.length), hash: createHash("sha256").update(raw).digest("hex") }, base64: raw.toString("base64") };
  }, "response", operations), /原始流量为 WebSocket/);
});

test("raw-exchange Mock draft uses canonical review while application accepts an immutable saved revision", async () => {
  const body = Buffer.from('{"ok":true}');
  const exchange = { version: 1, flowId: "mock-flow", request: { method: "GET", url: "https://api.example/items?kind=all", headers: {} },
    response: { status: 200, headers: { "Content-Type": ["application/json"], "Set-Cookie": ["a=1", "b=2"] } } };
  const data = { exchange: Buffer.from(JSON.stringify(exchange)), response: body };
  const flow = { flowId: exchange.flowId, lifecycle: "closed", method: "GET", url: "safe-summary", status: 200, exchangeRef: "exchange", responseBodyRef: "response", responseHash: createHash("sha256").update(body).digest("hex"), responseSize: String(body.length) };
  const rule = await flowMockRule(flow, "project", async (id) => ({ item: { evidenceId: id, workspaceId: "project", kind: id === "exchange" ? "network_exchange" : "response_body", availability: "available", size: String(data[id].length), hash: createHash("sha256").update(data[id]).digest("hex") }, base64: data[id].toString("base64") }));
  assert.equal(validateRule(rule), true, JSON.stringify(validateRule.errors));
  assert.equal(validateReview({ rules: [rule], flowIds: [flow.flowId] }), true, JSON.stringify(validateReview.errors));
  const targets = { sessionIds: ["session"], expectedGenerations: { session: "3" } };
  assert.equal(validateApply({ ...targets, revision: "review-frozen" }), true, JSON.stringify(validateApply.errors));
  assert.equal(validateApply({ ...targets, rules: [rule] }), false);
  assert.equal(validateApply({ ...targets, revision: "review-frozen", rules: [rule] }), false);
});

test("project home/search Mock assets use the same array-header NetworkRule contract", () => {
  for (const name of ["demo"]) {
    const asset = YAML.parse(readFileSync(new URL(`../../fixtures/cases/mocks/${name}.mockset.yaml`, import.meta.url), "utf8"));
    for (const rules of Object.values(asset.scopes)) for (const rule of rules)
      assert.equal(validateRule(rule), true, `${name}: ${JSON.stringify(validateRule.errors)}`);
  }
});

test("canonical gRPC terminal fields require explicit status and shape and share RPC review schema", () => {
  const rule = { id: "denied", method: "POST", action: "mock", status: 200, grpc: true, headers: { "content-type": ["application/grpc+proto"] }, trailers: { "grpc-status": ["7"], "x-repeat": ["one", "two"] }, grpcTrailersOnly: true, body: "" };
  assert.equal(validateRule(rule), true, JSON.stringify(validateRule.errors));
  assert.equal(validateReview({ rules: [rule] }), true, JSON.stringify(validateReview.errors));
  assert.deepEqual(parseNetworkRules(JSON.stringify([rule]))[0], rule);
  for (const field of ["trailers", "grpcTrailersOnly"]) {
    const missing = { ...rule }; delete missing[field];
    assert.equal(validateRule(missing), false, field);
  }
  assert.equal(validateRule({ ...rule, grpc: false }), false);
  assert.equal(validateRule({ ...rule, action: "pass" }), false);
  assert.equal(validateRule({ ...rule, trailers: { "grpc-status": ["00"] } }), false);
  assert.throws(() => parseNetworkRules(JSON.stringify([{ ...rule, trailers: { "grpc-status": "7" } }])), /trailers.*字符串数组/);
});

test("gRPC terminal editor preserves initial headers and message unless the explicit bodyless switch is selected", async () => {
  const { editGRPCMockTerminal } = await import("../src/network-rules.ts");
  const source = JSON.stringify([{ id: "rpc", method: "POST", action: "mock", status: 200, grpc: true, headers: { "x-initial": ["unchanged"] }, bodyBase64: "AAAAAAA=", trailers: { "grpc-status": ["0"] }, grpcTrailersOnly: false }, { id: "http", action: "pass" }]);
  const updated = parseNetworkRules(editGRPCMockTerminal(source, "rpc", "14", "try%20later%25", '{"x-repeat":["one","two"],"x-data-bin":["AQI=","AwQ"]}', false));
  assert.deepEqual(updated[0].headers, { "x-initial": ["unchanged"] });
  assert.equal(updated[0].bodyBase64, "AAAAAAA=");
  assert.deepEqual(updated[0].trailers, { "grpc-status": ["14"], "grpc-message": ["try%20later%25"], "x-repeat": ["one", "two"], "x-data-bin": ["AQI=", "AwQ"] });
  assert.deepEqual(updated[1], { id: "http", action: "pass" });
  const empty = parseNetworkRules(editGRPCMockTerminal(source, "rpc", "7", "denied", "{}", true));
  assert.equal(empty[0].grpcTrailersOnly, true); assert.equal(empty[0].body, ""); assert.equal(empty[0].bodyBase64, undefined);
  assert.throws(() => editGRPCMockTerminal(source, "rpc", "0", "", "{}", true), /非零错误/);
  assert.throws(() => editGRPCMockTerminal(source, "rpc", "7", "%zz", "{}", false), /百分号编码/);
  assert.throws(() => editGRPCMockTerminal(source, "rpc", "7", "", '{"grpc-status":["0"]}', false), /状态与消息/);
});


test("legal metadata names do not become JavaScript prototype setters", async () => {
  const { editGRPCMockTerminal } = await import("../src/network-rules.ts");
  const source = JSON.stringify([{id:"rpc",action:"mock",status:200,grpc:true,bodyBase64:"AAAAAAA=",trailers:{"grpc-status":["0"]},grpcTrailersOnly:false}]);
  const rule = parseNetworkRules(editGRPCMockTerminal(source,"rpc","7","",'{"__proto__":["metadata"],"constructor":["value"]}',false))[0];
  assert.equal(Object.hasOwn(rule.trailers,"__proto__"),true);
  assert.deepEqual(rule.trailers.__proto__,["metadata"]);
  assert.deepEqual(rule.trailers.constructor,["value"]);
});
