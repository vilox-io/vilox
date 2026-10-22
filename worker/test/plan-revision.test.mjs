import test from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import { mkdtemp, rm, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { build } from "esbuild";
import ts from "typescript";
import Ajv2020 from "ajv/dist/2020.js";

const root = fileURLToPath(new URL("..", import.meta.url));
const bundled = await build({ entryPoints: [join(root, "src/planning.ts")], bundle: true, write: false, platform: "node", format: "esm" });
const { plan } = await import(`data:text/javascript;base64,${Buffer.from(bundled.outputFiles[0].text).toString("base64")}`);
const schema = JSON.parse(await readFile(join(root, "../contracts/schema.json"), "utf8"));
const ajv = new Ajv2020({ strict: false }); ajv.addSchema(schema);
const valid = ajv.compile({ ...schema["x-methods"]["verification.submit"].params, $defs: schema.$defs });

test("plan sends the exact same-case revision and preserves explicit empty context declarations", async () => {
 const folder = await mkdtemp(join(tmpdir(), "vilox-plan-"));
 const socket = join(folder, "rpc.sock"), calls = [];
 const protocol = await import("../src/generated/protocol.ts");
 const server = http.createServer((request, response) => {
  let raw = ""; request.on("data", chunk => raw += chunk); request.on("end", () => {
   const call = JSON.parse(raw); calls.push(call);
   response.setHeader("content-type", "application/json");
   response.end(JSON.stringify({ result: call.method === "studio.status" ? { protocolVersion: protocol.PROTOCOL_VERSION, schemaHash: protocol.SCHEMA_HASH } : { state: "draft" } }));
  });
 });
 await new Promise(resolve => server.listen(socket, resolve));
 const engineBundle = await build({ entryPoints: [join(root, "src/engine-port.ts")], bundle: true, write: false, platform: "node", format: "esm" });
 const { createEnginePort } = await import(`data:text/javascript;base64,${Buffer.from(engineBundle.outputFiles[0].text).toString("base64")}`);
 try {
  const port = createEnginePort({ socket, token: "isolated-host", workspaceId: "workspace" });
  const request = { goal: "Add empty-search hint", baseCase: { caseId: "search", revision: 3 }, sourceRefs: [], knowledgeRoots: [] };
  assert.deepEqual(await plan(request, port), { state: "draft" });
  assert.deepEqual(calls.map(call => call.method), ["studio.status", "verification.submit"]);
  assert.deepEqual(calls[1].params, { ...request, execute: false });
  assert.equal(valid(calls[1].params), true, JSON.stringify(valid.errors));
  assert.equal(calls[1].workspaceId, "workspace");
 } finally { await new Promise(resolve => server.close(resolve)); await rm(folder, { recursive: true, force: true }); }
});

test("plan rejects missing, unsafe or ambiguous baseline identity before dispatch", async () => {
 let calls = 0; const port = { submitVerification: async () => { calls++; } };
 for (const baseCase of [null, {}, { caseId: "", revision: 1 }, { caseId: "search", revision: 0 }, { caseId: "search", revision: 1.5 }, { caseId: "search", revision: Number.MAX_SAFE_INTEGER + 1 }, { caseId: "search", revision: 1, legacy: true }])
  await assert.rejects(plan({ goal: "Continue", baseCase }, port), /PLAN_BASE_CASE_INVALID/);
 assert.equal(calls, 0);
});

test("public PlanRequest exposes canonical same-case identity with a required numeric revision", () => {
 const virtual = join(root, "src/__plan_revision_typecheck.mts");
 const source = `import { plan, type PlanRequest, type EnginePort } from './index.js';
declare const port: EnginePort;
const request: PlanRequest = { goal: 'Continue search', baseCase: { caseId: 'search', revision: 3 } };
void plan(request, port);
// @ts-expect-error revision is mandatory
void plan({ goal: 'Continue', baseCase: { caseId: 'search' } }, port);
// @ts-expect-error frozen replay is not a planning request
void plan({ goal: 'Continue', caseId: 'search' }, port);
`;
 const options = { target: ts.ScriptTarget.ES2023, module: ts.ModuleKind.NodeNext, moduleResolution: ts.ModuleResolutionKind.NodeNext, strict: true, esModuleInterop: true, resolveJsonModule: true, skipLibCheck: true, noEmit: true };
 const host = ts.createCompilerHost(options), fileExists = host.fileExists.bind(host), read = host.readFile.bind(host);
 host.fileExists = file => resolve(file) === virtual || fileExists(file);
 host.readFile = file => resolve(file) === virtual ? source : read(file);
 const program = ts.createProgram([virtual], options, host);
 assert.deepEqual(ts.getPreEmitDiagnostics(program).map(diagnostic => ts.flattenDiagnosticMessageText(diagnostic.messageText, "\n")), []);
});
