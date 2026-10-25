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

// Load the delivered source without overwriting a running Worker's dist.
const root = fileURLToPath(new URL("..", import.meta.url));
const bundled = await build({ entryPoints: [join(root, "src/planning.ts")], bundle: true, write: false, platform: "node", format: "esm" });
const { explore } = await import(`data:text/javascript;base64,${Buffer.from(bundled.outputFiles[0].text).toString("base64")}`);
const schema = JSON.parse(await readFile(join(root, "../contracts/generated/schema.json"), "utf8"));
const ajv = new Ajv2020({ strict: false });
ajv.addSchema(schema);
const valid = ajv.compile({ ...schema["x-methods"]["explore.start"].params, $defs: schema.$defs });

test("explore sends exactly the canonical explicit-device request over its Engine port", async () => {
  const folder = await mkdtemp(join(tmpdir(), "vilox-explore-"));
  const socket = join(folder, "rpc.sock"), calls = [];
  // Handshake identity and actual exploration payload are checked separately.
  const protocol = await import("../src/generated/protocol.ts");
  const server = http.createServer((request, response) => {
    let raw = "";
    request.on("data", chunk => raw += chunk);
    request.on("end", () => {
      const call = JSON.parse(raw); calls.push(call);
      response.setHeader("content-type", "application/json");
      response.end(JSON.stringify({ result: call.method === "studio.status"
        ? { protocolVersion: protocol.PROTOCOL_VERSION, schemaHash: protocol.SCHEMA_HASH }
        : { runId: "exploration" } }));
    });
  });
  await new Promise(resolve => server.listen(socket, resolve));
  const engineBundle = await build({ entryPoints: [join(root, "src/engine-port.ts")], bundle: true, write: false, platform: "node", format: "esm" });
  const { createEnginePort } = await import(`data:text/javascript;base64,${Buffer.from(engineBundle.outputFiles[0].text).toString("base64")}`);
  try {
    const port = createEnginePort({ socket, token: "isolated-host", workspaceId: "workspace" });
    const request = { goal: "Find search", deviceIds: ["android", "ios"] };
    assert.deepEqual(await explore(request, port), { runId: "exploration" });
    assert.deepEqual(calls.map(call => call.method), ["studio.status", "explore.start"]);
    assert.deepEqual(calls[1].params, request);
    assert.equal(valid(calls[1].params), true, JSON.stringify(valid.errors));
    assert.match(calls[1].requestId, /^\d+:[0-9a-f]{32}$/);
    assert.equal(calls[1].workspaceId, "workspace");
  } finally {
    await new Promise(resolve => server.close(resolve));
    await rm(folder, { recursive: true, force: true });
  }
});

test("explore rejects missing devices and planning-only context before dispatch", async () => {
  let calls = 0;
  const port = { startExploration: async () => { calls++; } };
  for (const deviceIds of [undefined, [], [""], ["a", "a"], [4]])
    await assert.rejects(explore({ goal: "Explore", deviceIds }, port), /EXPLORE_DEVICES_REQUIRED/);
  for (const key of ["expected", "userPath", "mock", "documentRefs", "knowledgeRoots", "budget"])
    await assert.rejects(explore({ goal: "Explore", deviceIds: ["a"], [key]: {} }, port), /EXPLORE_REQUEST_INVALID/);
  assert.equal(calls, 0);
});

test("the public ExploreRequest requires nonempty devices and excludes planner context", () => {
  const virtual = join(root, "src/__explore_contract_typecheck.mts");
  const source = `import { explore, type ExploreRequest, type EnginePort } from './index.js';
declare const port: EnginePort;
const request: ExploreRequest = { goal: 'Find search', deviceIds: ['device'] };
void explore(request, port);
// @ts-expect-error devices are mandatory
void explore({ goal: 'Find search' }, port);
// @ts-expect-error a selected device tuple cannot be empty
void explore({ goal: 'Find search', deviceIds: [] }, port);
// @ts-expect-error planner context is not an exploration request
void explore({ goal: 'Find search', deviceIds: ['device'], documentRefs: ['src/search.ts'] }, port);
`;
  const options = { target: ts.ScriptTarget.ES2023, module: ts.ModuleKind.NodeNext, moduleResolution: ts.ModuleResolutionKind.NodeNext,
    strict: true, esModuleInterop: true, resolveJsonModule: true, skipLibCheck: true, noEmit: true };
  const host = ts.createCompilerHost(options);
  const fileExists = host.fileExists.bind(host), read = host.readFile.bind(host);
  host.fileExists = file => resolve(file) === virtual || fileExists(file);
  host.readFile = file => resolve(file) === virtual ? source : read(file);
  const program = ts.createProgram([virtual], options, host);
  assert.deepEqual(ts.getPreEmitDiagnostics(program).map(diagnostic => ts.flattenDiagnosticMessageText(diagnostic.messageText, "\n")), []);
});
