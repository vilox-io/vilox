import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { NETWORK_RULE_STRUCTURE } from "../src/generated/network-rule-schema.ts";
import { matchesSchemaStructure } from "../src/schema-structure.ts";
import { parseNetworkRules } from "../src/network-rules.ts";
const require = createRequire(new URL("../../worker/package.json", import.meta.url));
const Ajv2020 = require("ajv/dist/2020").default;
const schema = JSON.parse(readFileSync(new URL("../../contracts/generated/schema.json", import.meta.url), "utf8"));
const ajv = new Ajv2020({ strict: false, allErrors: true }); ajv.addSchema(schema);
const authority = ajv.compile({ $ref: schema.$id + "#/$defs/NetworkRule" });
const rule = { id: "mock", action: "mock", status: 200, body: "[]" };
const grpc = { id: "grpc", action: "mock", grpc: true, status: 200, trailers: { "grpc-status": ["7"] }, grpcTrailersOnly: true };

test("editor checks authoritative required/types/additional/nested/conditional structure before typed RPC", () => {
  const invalid = [null, 7, [], {}, { ...rule, id: 7 }, { ...rule, status: "200" }, { ...rule, action: "invented" },
    { ...rule, invented: true }, JSON.parse('{"id":"mock","action":"pass","constructor":7}'),
    { ...rule, headers: { repeat: ["first", 7] } }, { ...rule, patches: [{ path: [1], op: "set" }] },
    { ...rule, state: { invented: true } }, { ...rule, path: "/exact", pathRegex: ".*" },
    { id: "json", action: "jsonPatch" }, { ...grpc, grpcTrailersOnly: undefined }, { ...grpc, status: 201 },
    { ...grpc, trailers: { "grpc-status": ["7", "0"] } }, { ...grpc, grpc: false }];
  for (const value of invalid) {
    const json = JSON.stringify([value]);
    assert.equal(authority(JSON.parse(json)[0]), false, json);
    assert.throws(() => parseNetworkRules(json), Error, json);
  }
  for (const value of [rule, grpc, { id: "pass", action: "pass" },
    { id: "json", action: "jsonPatch", jsonPatches: [{ op: "replace", path: "/x", value: null }] },
    JSON.parse('{"id":"headers","action":"mock","headers":{"__proto__":["one"],"constructor":["two"]}}')]) {
    assert.equal(authority(value), true, JSON.stringify(authority.errors));
    assert.deepEqual(parseNetworkRules(JSON.stringify([value])), [value]);
  }
});

test("allOf/oneOf and extra-property checks do not silently turn a partial structure into a valid value", () => {
  const defs = {};
  const union = { oneOf: [{ type: "number" }, { type: "integer" }] };
  assert.equal(matchesSchemaStructure(1, union, defs), false);
  assert.equal(matchesSchemaStructure(1.5, union, defs), true);
  const composed = { allOf: [{ type: "object", required: ["x"] }, { properties: { x: { type: "string" } }, additionalProperties: false }] };
  assert.equal(matchesSchemaStructure({ x: "ok" }, composed, defs), true);
  assert.equal(matchesSchemaStructure({ x: 7 }, composed, defs), false);
  assert.equal(matchesSchemaStructure({ x: "ok", extra: 1 }, composed, defs), false);
  assert.equal(matchesSchemaStructure({ x: "ok" }, { $ref: "#/$defs/missing" }, defs), false);
  // This resource is generated from the same references, not an editor schema copy.
  assert.deepEqual(Object.keys(NETWORK_RULE_STRUCTURE).sort(), ["JSONPatchOperation", "NetworkMockResponse", "NetworkMockStateSpec", "NetworkMockStep", "NetworkRule", "ProtoPatch", "RequestBodyMatch"].sort());
});
