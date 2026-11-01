import test from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, mkdir, symlink, writeFile, readFile, access, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { createHash } from "node:crypto";
import { spawn } from "node:child_process";
import { collect } from "../dist/runner.js";

const sdk = fileURLToPath(new URL("../", import.meta.url));
const rule = id => [{ id, action: "pass" }];
const source = `import {test} from '@vilox/test';
test('network scope', {requires:{}, network:{scope:'shared',vars:{action:'mock',path:'profile'}}}, async()=>{});`;

async function collectProject({ project = {}, supplied = {}, suppliedJSON, mockset, mocksetSource, projectSource, testSource = source, cli = false } = {}) {
  const root = await mkdtemp(join(tmpdir(), "vilox-mock-scopes-"));
  try {
    await mkdir(join(root, "node_modules/@vilox"), { recursive: true });
    await symlink(sdk, join(root, "node_modules/@vilox/test"));
    if (mockset !== undefined || mocksetSource !== undefined) {
      await writeFile(join(root, "set.yaml"), mocksetSource ?? JSON.stringify(mockset));
      project = { ...project, network: { mockset: "set.yaml" } };
    }
    await writeFile(join(root, "vilox.config.ts"), projectSource ?? `export default ${JSON.stringify(project)};`);
    await writeFile(join(root, "case.vilox.ts"), testSource);
    const input = join(root, "input.json"), output = join(root, "snapshot.json");
    await writeFile(input, suppliedJSON === undefined ? JSON.stringify({ root, entryPoints: ["case.vilox.ts"], config: supplied }) :
      `{"root":${JSON.stringify(root)},"entryPoints":["case.vilox.ts"],"config":${suppliedJSON}}`);
    if (cli) {
      const child = spawn(process.execPath, [join(sdk, "dist/runner.js"), "collect", input, output], { stdio: ["ignore", "pipe", "pipe"] });
      let stdout = "", stderr = "";
      child.stdout.on("data", bytes => stdout += bytes);
      child.stderr.on("data", bytes => stderr += bytes);
      const status = await new Promise((resolve, reject) => { child.once("error", reject); child.once("close", resolve); });
      await assert.rejects(access(output));
      return { status, stdout, stderr };
    }
    try { await collect(input, output); }
    catch (error) {
      await assert.rejects(access(output));
      throw error;
    }
    return JSON.parse(await readFile(output, "utf8"));
  } finally {
    await rm(root, { recursive: true, force: true });
  }
}

test("each collection source rejects unscoped rules even when null, empty or overridden", async () => {
  const valid = { mockScopes: { shared: rule("selected") } };
  for (const value of [null, [], rule("unrelated")]) {
    await assert.rejects(collectProject({ project: { rules: value }, supplied: valid }), /UNSCOPED_MOCK_RULES_UNSUPPORTED/);
    await assert.rejects(collectProject({ project: valid, supplied: { rules: value } }), /UNSCOPED_MOCK_RULES_UNSUPPORTED/);
    await assert.rejects(collectProject({ project: valid, mockset: { rules: value, scopes: { shared: rule("set") } }, supplied: valid }), /UNSCOPED_MOCK_RULES_UNSUPPORTED/);
  }
  await assert.rejects(collectProject({ projectSource: "export default {rules:undefined};", supplied: valid }), /UNSCOPED_MOCK_RULES_UNSUPPORTED/);
});

test("all Mock collection inputs refuse unrepresentable numbers before producing a frozen snapshot", async () => {
  for (const value of ["9007199254740993", "-9007199254740993", "1e309"]) {
    const scopes = `{"shared":[{"id":"exact","action":"jsonPatch","direction":"response","jsonPatches":[{"op":"replace","path":"/id","value":${value}}],"onError":"failClosed"}]}`;
    const valid = { mockScopes: { shared: rule("override") } };
    await assert.rejects(collectProject({ suppliedJSON: `{"mockScopes":${scopes}}` }), /UNSAFE_JSON_INTEGER/);
    await assert.rejects(collectProject({ projectSource: `export default {mockScopes:${scopes}};`, supplied: valid }), /UNSAFE_JSON_INTEGER/);
    await assert.rejects(collectProject({ mocksetSource: `{"scopes":${scopes}}`, supplied: valid }), /UNSAFE_JSON_INTEGER/);
    const cli = await collectProject({ suppliedJSON: `{"mockScopes":${scopes}}`, cli: true });
    assert.equal(cli.status, 65);
    assert.deepEqual(JSON.parse(cli.stdout.trim()), { error: "UNSAFE_JSON_INTEGER" });
  }
});

test("finite fractions, safe integers, exact integer strings and null retain their Mock types", async () => {
  const value = { boundary: 9007199254740991, ratio: 0.125, id: "9007199254740993", empty: null, flag: false };
  const scopes = { shared: [{ id: "exact", action: "jsonPatch", direction: "response", jsonPatches: [{ op: "replace", path: "/data", value }], onError: "failClosed" }] };
  const snapshot = await collectProject({ supplied: { mockScopes: scopes } });
  assert.deepEqual(snapshot.config.mockScopes, scopes);
});

test("every declared scope container is validated before any same-name override", async () => {
  const valid = { mockScopes: { shared: rule("valid") } };
  for (const scopes of [null, false, "scope", [], { " ": [] }, { shared: null }, { shared: [null] }, { shared: [[]] }, { shared: [42] }]) {
    await assert.rejects(collectProject({ project: { mockScopes: scopes }, supplied: valid }), /INVALID_MOCK_SCOPES/);
    await assert.rejects(collectProject({ project: valid, supplied: { mockScopes: scopes } }), /INVALID_MOCK_SCOPES/);
    await assert.rejects(collectProject({ project: valid, mockset: { version: 1, scopes }, supplied: valid }), /INVALID_MOCK_SCOPES/);
  }
  for (const mockset of [null, [], false, "set"]) {
    await assert.rejects(collectProject({ mockset }), /INVALID_MOCKSET/);
  }
  for (const supplied of [null, [], false, "config"])
    await assert.rejects(collectProject({ supplied }), /INVALID_MOCK_CONFIG/);
  await assert.rejects(collectProject({ projectSource: "export default null;" }), /INVALID_MOCK_CONFIG/);
});

test("named scopes keep project to MockSet to request precedence and exact frozen template bytes", async () => {
  const template = [{ id: "template", action: "{{action}}", method: "GET", path: "/{{path}}", status: 200, body: "unchanged" }];
  const mockset = { version: 1, scopes: { shared: rule("set"), setOnly: rule("set-only"), template } };
  const snapshot = await collectProject({
    project: { mockScopes: { shared: rule("project"), projectOnly: rule("project-only") } },
    mockset,
    supplied: { mockScopes: { shared: rule("request"), requestOnly: rule("request-only") } },
  });
  assert.deepEqual(snapshot.config.mockScopes, {
    shared: rule("request"), projectOnly: rule("project-only"), setOnly: rule("set-only"), template, requestOnly: rule("request-only"),
  });
  assert.ok(!Object.hasOwn(snapshot.config, "rules"));
  assert.deepEqual(snapshot.manifest[0].options.network, { scope: "shared", vars: { action: "mock", path: "profile" } });
  const bytes = JSON.stringify(mockset);
  assert.equal(snapshot.assets["set.yaml"].base64, Buffer.from(bytes).toString("base64"));
  assert.equal(snapshot.assets["set.yaml"].hash, createHash("sha256").update(bytes).digest("hex"));
});

test("capture-only config has no implicit global rule and explicit empty named scopes stay empty", async () => {
  const testSource = "import {test} from '@vilox/test'; test('capture-only',{requires:{traffic:'network'}},async()=>{});";
  const without = await collectProject({ testSource });
  assert.ok(!Object.hasOwn(without.config, "mockScopes"));
  assert.ok(!Object.hasOwn(without.config, "rules"));
  assert.equal(without.manifest[0].options.network, undefined);
  const empty = await collectProject({ project: { mockScopes: {} }, mockset: { scopes: {} }, supplied: { mockScopes: {} }, testSource });
  assert.deepEqual(empty.config.mockScopes, {});
});

test("Worker CLI returns only a fixed Mock collection rejection without publishing a snapshot", async () => {
  for (const [options, code] of [
    [{ project: { rules: [{ id: "private-mock-body", action: "mock", body: "secret-content" }] } }, "UNSCOPED_MOCK_RULES_UNSUPPORTED"],
    [{ project: { mockScopes: { shared: "secret-content" } } }, "INVALID_MOCK_SCOPES"],
    [{ supplied: null }, "INVALID_MOCK_CONFIG"],
    [{ mockset: [] }, "INVALID_MOCKSET"],
  ]) {
    const result = await collectProject({ ...options, cli: true });
    assert.equal(result.status, 65);
    const envelope=JSON.parse(result.stdout.trim());
    assert.equal(envelope.error,code);
    assert.equal(envelope.authorError.phase,"collect");
    assert.equal(envelope.authorError.code,"AUTHOR_COLLECTION_ERROR");
    assert.equal(envelope.authorError.message,code);
    assert.ok(!result.stdout.includes("private-mock-body") && !result.stdout.includes("secret-content"));
  }
});
