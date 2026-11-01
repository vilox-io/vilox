import test from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";
import Ajv2020 from "ajv/dist/2020.js";
import schema from "../dist/generated/schema.json" with { type: "json" };
import { installRuntime, makeContext } from "../dist/index.js";

test("SDK network hit assertions emit the canonical millisecond contract", async () => {
  const ajv = new Ajv2020({ strict: false });
  ajv.addSchema(schema);
  const validate = ajv.compile({ $ref: schema.$id + "#/$defs/AttemptOperationRequest" });
  const root = await mkdtemp(join(tmpdir(), "vilox-attempt-contract-"));
  const socket = join(root, "engine.sock"), calls = [];
  const server = http.createServer((request, response) => {
    let body = "";
    request.on("data", chunk => body += chunk);
    request.on("end", () => {
      const call = JSON.parse(body).params;
      calls.push(call);
      response.setHeader("content-type", "application/json");
      response.end(JSON.stringify({ result: { status: "pass" } }));
    });
  });
  await new Promise(resolve => server.listen(socket, resolve));
  installRuntime({ mode: "attempt", deviceId: "fixture-device", execution: { phase: "body", index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: [] }, root, tests: [], assets: {}, currentFile: "network.vilox.ts", projectConfig: { run: { timeouts: { actionability: "1s" } } }, signal: new AbortController().signal, fenced: false, token: "isolated-contract", socket, attemptId: "attempt", workspaceId: "workspace" });
  const { context, cleanup } = await makeContext({ options: { requires: { hit: "network" } } });
  try {
    await context.net.expectHit("hit", { rule: "search", within: "1500ms" });
    await context.net.expectHit("hit", { rule: "home" });
    assert.equal(calls.length, 2);
    assert.deepEqual(calls.map(call => call.params.timeoutMs), [1500, 10000]);
    for (const call of calls) {
      assert.equal(validate(call), true, JSON.stringify(validate.errors));
      assert.equal(Object.hasOwn(call.params, "within"), false);
      assert.equal(validate({ ...call, params: { ...call.params, within: "1s" } }), false);
    }
  } finally {
    await cleanup();
    await new Promise(resolve => server.close(resolve));
    await rm(root, { recursive: true, force: true });
  }
});

test("operation names, native input fields and public helpers are checked against generated types", () => {
  const file = resolve(dirname(fileURLToPath(import.meta.url)), "../src/__attempt_contract_typecheck.mts");
  const source = `import { op, type TestContext } from './index.js';
declare const ctx: TestContext;
// @ts-expect-error built-in OCR is not an author capability
ctx.screen.text('Search');
// @ts-expect-error removed OCR operation has no compatibility route
op('screen.read', {});
op('observe', { projection: 'tree' });
// @ts-expect-error an observation must explicitly name its requested content
op('observe');
op('check.network', { obligationId: 'hit', rule: 'search', timeoutMs: 1500 });
ctx.ui.swipe({ from: [0, 0], to: [1, 1] });
ctx.ui.key('Enter');
op('agent.act', { operationId: 'goal', goal: 'fill account', inputs: { account: { text: '', replace: true } }, until: [{ selector: { id: 'account' }, condition: 'text', expected: '' }] });
// @ts-expect-error a logical goal does not own a caller-supplied native input ID
op('agent.act', { inputId: 'old', goal: 'fill account' });
// @ts-expect-error generated single-step hints are not the goal contract
ctx.agent.act('fill', { hints: { operation: 'type' } });
// @ts-expect-error precise input mode is mandatory
ctx.agent.act('fill', { inputs: { account: { text: 'x' } } });
ctx.ui.locator({id:'pane'}).scroll('up');

ctx.net.flows({path:'/search',limit:100});
ctx.net.fields({flowId:'f',part:'request',paths:['/id']});
// @ts-expect-error the binding comes from the attempt, never a caller-selected session
ctx.net.flows({bindingId:'another-attempt'});
const rows = ctx.ui.getByRole('list').getByTestId('row').filter({hasText:/ready/im}).and(ctx.ui.getByLabel('name')).or(ctx.ui.getByText('fallback')).last();
rows.collect({container:ctx.ui.getByRole('list'),start:ctx.ui.getByText('start'),end:ctx.ui.getByText('end'),stableKey:'key',fields:{key:{attribute:'id'},title:{selector:{id:'title'},attribute:'text'}}});
// @ts-expect-error canonical AST field types are not arbitrary
ctx.ui.locator({role:42});
// @ts-expect-error collection requires explicit boundaries and container
rows.collect({stableKey:'key',fields:{key:{attribute:'id'}}});
ctx.testInfo.attach('note', { body: 'hello', contentType: 'text/plain' });
// @ts-expect-error obsolete duration field must not silently reach the Engine
op('check.network', { obligationId: 'hit', rule: 'search', within: '1s' });
// @ts-expect-error required operation parameters
op('check.network');
// @ts-expect-error no arbitrary operation names
op('legacy.input', {});
// @ts-expect-error canonical requests have no extra parameters
op('observe', { projection: 'tree', stale: true });
// @ts-expect-error input identity belongs to the lifecycle owner
ctx.ui.swipe({ from: [0, 0], to: [1, 1], inputId: 'caller' });
// @ts-expect-error native swipe requires both points
ctx.ui.swipe({ durationMs: 300 });
// @ts-expect-error unsupported native key
ctx.ui.key('Whatever');
// @ts-expect-error attachment types are canonical
ctx.testInfo.attach('binary', { body: 'x', contentType: 'arbitrary/type' });
`;
  const options = { noEmit: true, strict: true, target: ts.ScriptTarget.ES2023, module: ts.ModuleKind.NodeNext, moduleResolution: ts.ModuleResolutionKind.NodeNext, skipLibCheck: true, esModuleInterop: true, resolveJsonModule: true };
  const host = ts.createCompilerHost(options), original = host.getSourceFile.bind(host);
  host.getSourceFile = (path, ...args) => path === file ? ts.createSourceFile(path, source, options.target, true) : original(path, ...args);
  const program = ts.createProgram([file], options, host);
  const diagnostics = ts.getPreEmitDiagnostics(program);
  assert.deepEqual(diagnostics.map(d => ts.flattenDiagnosticMessageText(d.messageText, "\n")), []);
});

test("network fact reads use the canonical attempt protocol and keep opaque exact JSON", async () => {
  const ajv = new Ajv2020({ strict: false });
  ajv.addSchema(schema);
  const validate = ajv.compile({ $ref: schema.$id + "#/$defs/AttemptOperationRequest" });
  const root = await mkdtemp(join(tmpdir(), "vilox-network-facts-"));
  const socket = join(root, "engine.sock"), calls = [];
  const server = http.createServer((request, response) => {
    let body = "";
    request.on("data", chunk => body += chunk);
    request.on("end", () => {
      const call = JSON.parse(body).params;
      calls.push(call);
      const result = call.operation === "net.flows"
        ? { evidenceId: "list", facts: { bindingId: "actual", readAt: "now", complete: true, hasMore: false, flows: [] } }
        : { evidenceId: "fields", facts: { flowId: "f", bindingId: "actual", part: "request", readAt: "now", evidenceRefs: ["raw"], values: { "/id": { present: true, json: "9007199254740993" } } } };
      response.setHeader("content-type", "application/json");
      response.end(JSON.stringify({ result }));
    });
  });
  await new Promise(resolve => server.listen(socket, resolve));
  installRuntime({ mode: "attempt", deviceId: "fixture-device", execution: { phase: "body", index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: [] }, root, tests: [], assets: {}, currentFile: "network.vilox.ts", projectConfig: { run: { timeouts: { actionability: "1s" } } }, signal: new AbortController().signal, fenced: false, token: "isolated-contract", socket, attemptId: "attempt", workspaceId: "workspace" });
  const { context, cleanup } = await makeContext({ options: { requires: {} } });
  try {
    await context.net.flows({path: "/search"});
    const result = await context.net.fields({flowId: "f", part: "request", paths: ["/id"]});
    assert.equal(result.facts.values["/id"].json, "9007199254740993");
    assert.equal(calls.length, 2);
    for (const call of calls) assert.equal(validate(call), true, JSON.stringify(validate.errors));
    assert.equal(validate({...calls[0],params:{bindingId:"foreign"}}), false);
  } finally {
    await cleanup();
    await new Promise(resolve => server.close(resolve));
    await rm(root, { recursive: true, force: true });
  }
});
