import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
import ts from "typescript";

let temporary, createEnginePort, EnginePortError, exportReport, plan, explore, replay, PROTOCOL_VERSION, SCHEMA_HASH, RUNTIME_LIMITS;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-rpc-source-"));
  // Compile current source into an isolated directory; the live Worker dist is
  // deliberately neither built nor imported by these transport tests.
  await build({ stdin: { contents: 'export * from "./engine-port.js"; export * from "./reporting.js"; export * from "./planning.js"; export * from "./replay.js"; export { PROTOCOL_VERSION, SCHEMA_HASH, RUNTIME_LIMITS } from "./generated/protocol.js";',
    resolveDir: resolve("src"), loader: "ts" }, outfile: join(temporary, "sdk.mjs"), bundle: true, format: "esm", platform: "node" });
  ({ createEnginePort, EnginePortError, exportReport, plan, explore, replay, PROTOCOL_VERSION, SCHEMA_HASH, RUNTIME_LIMITS } = await import(pathToFileURL(join(temporary, "sdk.mjs")).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });
const secretToken = "private-sdk-credential-do-not-publish", secretBody = "private-sdk-body-do-not-publish";
const deferred = () => {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
};
async function withEngine(responder, run, handshake) {
  const folder = await mkdtemp(join(tmpdir(), "vx-rpc-")), socket = join(folder, "e.sock"), seen = [];
  const server = http.createServer((request, response) => {
    let body = "";
    request.on("error", () => {});
    request.on("data", (chunk) => { body += chunk; });
    request.on("end", () => {
      const input = JSON.parse(body); seen.push(input);
      response.on("error", () => {});
      response.setHeader("content-type", "application/json");
      if (input.method === "studio.status") {
        response.end(JSON.stringify({ result: handshake ?? { protocolVersion: PROTOCOL_VERSION, schemaHash: SCHEMA_HASH } }));
      } else responder(input, response, request);
    });
  });
  await new Promise((resolve) => server.listen(socket, resolve));
  const port = createEnginePort({ socket, token: secretToken, workspaceId: "workspace" });
  try { return await run({ port, seen }); }
  finally {
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
    await rm(folder, { recursive: true });
  }
}
function safeError(error, method, dispatch, requestId) {
  assert.ok(error instanceof EnginePortError);
  assert.equal(error.request.method, method);
  assert.equal(error.request.workspaceId, "workspace");
  assert.equal(error.request.dispatch, dispatch);
  assert.equal(error.request.mutates, method !== "report.get");
  if (requestId !== undefined) assert.equal(error.request.requestId, requestId);
  else if (error.request.mutates) assert.match(error.request.requestId, /^\d+:[0-9a-f]{32}$/);
  assert.ok(Object.isFrozen(error.request));
  const printed = [String(error), error.stack, JSON.stringify(error)].join("\n");
  for (const secret of [secretToken, secretBody]) assert.equal(printed.includes(secret), false);
  assert.equal(Object.hasOwn(error, "cause"), false);
  return true;
}

test("lost responses preserve the original mutation identity for exact request.status readback, without retrying", async () => {
  const starts = [
    { method: "run.start", call: (port) => replay({ definitionHash: "definition", deviceIds: ["device"] }, port) },
    { method: "verification.submit", call: (port) => plan({ goal: secretBody }, port) },
    { method: "explore.start", call: (port) => explore({ goal: secretBody, deviceIds: ["device"] }, port) },
  ];
  for (const start of starts) await withEngine((input, response, request) => {
    if (input.method === "request.status") response.end(JSON.stringify({ result: { state: "completed", runId: "recorded-run" } }));
    else request.socket.destroy(new Error(secretToken));
  }, async ({ port, seen }) => {
    let failed;
    await assert.rejects(start.call(port), (error) => {
      failed = error;
      assert.equal(error.code, "ENGINE_UNREACHABLE");
      return safeError(error, start.method, "unknown", seen[1].requestId);
    });
    assert.deepEqual(seen.map((input) => input.method), ["studio.status", start.method]);
    const { method, workspaceId, requestId } = failed.request;
    assert.deepEqual(await port.call({ method: "request.status", workspaceId, params: { method, requestId } }), { state: "completed", runId: "recorded-run" });
    assert.deepEqual(seen[2].params, { method: start.method, requestId: seen[1].requestId });
    assert.equal(seen.filter((input) => input.method === start.method).length, 1);
  });
});

test("a complete canonical API error retains code, data, status and the exact submitted request", async () => {
  const data = { receipt: { state: "partial", results: [{ sessionId: "session", state: "committed_unconfirmed" }] }, receiptPersisted: false };
  await withEngine((_input, response) => {
    response.statusCode = 409;
    response.end(JSON.stringify({ error: { code: "REVISION_CONFLICT", message: "Revision changed", data }, asOf: "19" }));
  }, async ({ port, seen }) => {
    const requestId = "123:explicit";
    await assert.rejects(port.call({ method: "run.start", requestId, params: { value: secretBody } }), (error) => {
      assert.equal(error.code, "REVISION_CONFLICT"); assert.equal(error.message, "Revision changed");
      assert.equal(error.httpStatus, 409); assert.deepEqual(error.data, data);
      return safeError(error, "run.start", "response_received", requestId);
    });
    assert.equal(seen.length, 2); assert.equal(seen[1].requestId, requestId);
  });
});

test("request encoding failure is not dispatched, retains a locator, and never publishes raw serializer errors", async () => {
  await withEngine(() => assert.fail("invalid input must not be dispatched"), async ({ port, seen }) => {
    const cycle = { value: secretBody }; cycle.self = cycle;
    for (const params of [cycle, { value: 1n }, { toJSON() { throw new Error(secretToken); } }]) {
      await assert.rejects(port.call({ method: "run.start", params }), (error) => {
        assert.equal(error.code, "ENGINE_REQUEST_INVALID");
        return safeError(error, "run.start", "not_dispatched");
      });
    }
    assert.equal(seen.length, 0);
  });
});

test("handshake failure proves the requested mutation was not dispatched", async () => {
  await withEngine(() => assert.fail("mutation must not pass a failed handshake"), async ({ port, seen }) => {
    await assert.rejects(replay({ definitionHash: "definition", deviceIds: ["device"] }, port), (error) => {
      assert.equal(error.code, "ENGINE_SCHEMA_MISMATCH");
      return safeError(error, "run.start", "not_dispatched");
    });
    assert.deepEqual(seen.map((input) => input.method), ["studio.status"]);
  }, { protocolVersion: PROTOCOL_VERSION, schemaHash: "different" });
});

test("oversized request bodies are rejected before handshake or mutation dispatch", async () => {
  await withEngine(() => assert.fail("oversized request must not dispatch"), async ({ port, seen }) => {
    await assert.rejects(port.call({ method: "run.start", params: { data: "x".repeat(RUNTIME_LIMITS.rpcRequestBytes) } }), (error) => {
      assert.equal(error.code, "ENGINE_REQUEST_TOO_LARGE");
      return safeError(error, "run.start", "not_dispatched");
    });
    assert.equal(seen.length, 0);
  });
});

test("unexpected HTTP status and malformed envelopes remain unknown instead of returning success", async () => {
  const replies = [
    { status: 503, body: JSON.stringify({ result: { message: secretBody } }), code: "ENGINE_HTTP_ERROR" },
    { status: 201, body: JSON.stringify({ result: {} }), code: "ENGINE_HTTP_ERROR" },
    ...["broken-json-" + secretToken, "null", "[]", "{}", '{"error":null}', '{"error":{"code":"BROKEN"}}',
      '{"result":{},"error":{"code":"BROKEN","message":"broken"}}', '{"result":{},"extra":"' + secretBody + '"}',
      '{"result":{},"asOf":5}'].map((body) => ({ status: 200, body, code: "ENGINE_RESPONSE_INVALID" })),
    { status: 200, body: '{"result":{"value":9007199254740993}}', code: "UNSAFE_JSON_INTEGER" },
  ];
  for (const reply of replies) await withEngine((_input, response) => { response.statusCode = reply.status; response.end(reply.body); }, async ({ port, seen }) => {
    await assert.rejects(port.call({ method: "run.start", params: {} }), (error) => {
      assert.equal(error.code, reply.code); assert.equal(error.httpStatus, reply.status);
      return safeError(error, "run.start", "unknown", seen[1].requestId);
    });
    assert.equal(seen.length, 2);
  });
});

test("response abortion, stream errors and truncated content settle once with the original mutation locator", async () => {
  for (const length of [undefined, 1000]) await withEngine((_input, response) => {
    if (length) response.setHeader("content-length", length);
    response.flushHeaders(); response.write('{"result":');
    setImmediate(() => response.destroy(new Error(secretBody)));
  }, async ({ port, seen }) => {
    await assert.rejects(port.call({ method: "run.start", params: {} }), (error) => {
      assert.equal(error.code, "ENGINE_RESPONSE_INVALID");
      return safeError(error, "run.start", "unknown", seen[1].requestId);
    });
    assert.equal(seen.length, 2);
  });
});

test("both declared and streamed responses are bounded by the canonical response byte limit", async () => {
  for (const declared of [true, false]) await withEngine((_input, response) => {
    if (declared) { response.setHeader("content-length", RUNTIME_LIMITS.rpcResponseBytes + 1); response.flushHeaders(); return; }
    const chunk = Buffer.alloc(65536, 0x20); let sent = 0;
    const pump = () => {
      while (!response.destroyed && sent <= RUNTIME_LIMITS.rpcResponseBytes) {
        sent += chunk.length;
        if (!response.write(chunk)) return;
      }
      if (!response.destroyed) response.end();
    };
    response.on("drain", pump); pump();
  }, async ({ port, seen }) => {
    await assert.rejects(port.call({ method: "run.start", params: {} }), (error) => {
      assert.equal(error.code, "ENGINE_RESPONSE_TOO_LARGE");
      return safeError(error, "run.start", "unknown", seen[1].requestId);
    });
    assert.equal(seen.length, 2);
  });
});

test("an absolute request timeout remains unknown and does not retry", async (t) => {
  const received = deferred();
  await withEngine(() => received.resolve(), async ({ port, seen }) => {
    t.mock.timers.enable({ apis: ["setTimeout"] });
    try {
      const waiting = port.call({ method: "run.start", params: {} });
      const rejected = assert.rejects(waiting, (error) => {
        assert.equal(error.code, "ENGINE_REQUEST_TIMEOUT");
        return safeError(error, "run.start", "unknown", seen[1].requestId);
      });
      await received.promise;
      t.mock.timers.tick(120000);
      await rejected;
      assert.equal(seen.length, 2);
    } finally { t.mock.timers.reset(); }
  });
});

test("model planning and review do not inherit the generic RPC deadline", async (t) => {
  for (const method of ["case.planDraft", "verification.submit", "model.review", "attempt.op"]) {
    const received = deferred();
    let finish;
    await withEngine((_input, response) => {
      finish = () => response.end(JSON.stringify({ result: { completed: true } }));
      received.resolve();
    }, async ({ port, seen }) => {
      t.mock.timers.enable({ apis: ["setTimeout"] });
      try {
        let settled = false;
        const waiting = port.call({ method, params: {} }).finally(() => { settled = true; });
        await received.promise;
        t.mock.timers.tick(600000);
        await Promise.resolve();
        assert.equal(settled, false, method);
        finish();
        assert.deepEqual(await waiting, { completed: true });
        assert.equal(seen.length, 2);
      } finally { t.mock.timers.reset(); }
    });
  }
});

test("ordinary share reports preserve result bytes while nonmutating errors remain marked nonmutating", async () => {
  await withEngine((input, response) => {
    if (input.method === "report.export") response.end(JSON.stringify({ result: { archiveId: "archive", fileName: "report.zip" } }));
    else response.end(JSON.stringify({ error: { code: "NOT_FOUND", message: "No sealed report" } }));
  }, async ({ port, seen }) => {
    assert.deepEqual(await exportReport("run", "share", port), { archiveId: "archive", fileName: "report.zip" });
    assert.deepEqual(seen[1].params, { runId: "run", profile: "share" });
    await assert.rejects(port.report("missing"), (error) => {
      assert.equal(error.code, "NOT_FOUND"); assert.equal(error.request.requestId, undefined);
      return safeError(error, "report.get", "response_received");
    });
  });
});

test("full report export is rejected at runtime and excluded from the public TypeScript signature", async () => {
  let calls = 0;
  const port = { call() { calls++; assert.fail("unsupported profile must not dispatch"); } };
  for (const profile of ["full", "other", null, {}]) await assert.rejects(exportReport("run", profile, port), /REPORT_EXPORT_PROFILE_UNSUPPORTED/);
  assert.equal(calls, 0);
  const file = resolve("src/__report_contract_typecheck.mts");
  const source = `import { exportReport, EnginePortError, type EnginePort, type EngineRequestReference } from './index.js';
declare const port: EnginePort;
void exportReport('run', 'share', port);
void exportReport('run');
// @ts-expect-error raw export requires a separate human CLI workflow
void exportReport('run', 'full', port);
declare const failure: EnginePortError;
const reference: EngineRequestReference = failure.request;
const dispatch: 'not_dispatched' | 'unknown' | 'response_received' = reference.dispatch;
// @ts-expect-error original request locators are immutable
reference.requestId = 'different';
`;
  const options = { target: ts.ScriptTarget.ES2023, module: ts.ModuleKind.NodeNext, moduleResolution: ts.ModuleResolutionKind.NodeNext,
    strict: true, esModuleInterop: true, resolveJsonModule: true, skipLibCheck: true, noEmit: true };
  const host = ts.createCompilerHost(options), exists = host.fileExists.bind(host), read = host.readFile.bind(host);
  host.fileExists = (path) => resolve(path) === file || exists(path);
  host.readFile = (path) => resolve(path) === file ? source : read(path);
  const program = ts.createProgram([file], options, host);
  assert.deepEqual(ts.getPreEmitDiagnostics(program).map((item) => ts.flattenDiagnosticMessageText(item.messageText, "\n")), []);
});
