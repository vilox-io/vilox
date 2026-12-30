import assert from "node:assert/strict";
import http from "node:http";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import test from "node:test";
import { createNetworkScope } from "../dist/network.js";
import { installRuntime } from "../dist/runtime.js";

function rule(id) {
  return {
    id,
    action: "mock",
    method: "GET",
    host: "api.example.com",
    path: "/items",
    status: 200,
    headers: { "content-type": ["application/json"] },
    body: JSON.stringify({ id }),
  };
}

async function withEngine(run) {
  const directory = await mkdtemp(path.join(tmpdir(), "vilox-network-"));
  const socket = path.join(directory, "engine.sock");
  const engine = {
    active: new Map(),
    events: [],
    unmocks: [],
    nextMockId: 0,
  };
  const server = http.createServer(async (request, response) => {
    const chunks = [];
    for await (const chunk of request) chunks.push(chunk);
    const envelope = JSON.parse(Buffer.concat(chunks).toString("utf8"));
    const operation = envelope.params.operation;
    const params = envelope.params.params;
    let result;
    if (operation === "net.mock") {
      const rules = params.rules ?? [];
      if (params.replace) {
        engine.active.clear();
        engine.events.push("replace");
      }
      if (params.replace && params.rules?.length === 0) {
        response.end(JSON.stringify({result:{version:"1"}}));
        return;
      }
      if (rules.length === 0 && (params.selections ?? []).length === 0) {
        response.writeHead(200, { "content-type": "application/json" });
        response.end(JSON.stringify({ error: { code: "MOCK_RULES_REQUIRED", data: {}, message: "MOCK_RULES_REQUIRED" } }));
        return;
      }
      const mockId = `mock-${++engine.nextMockId}`;
      engine.active.set(mockId, params);
      engine.events.push(`mock:${mockId}`);
      result = { mockId, version: "1" };
    } else if (operation === "net.unmock") {
      if (!engine.active.delete(params.mockId)) {
        response.writeHead(200, { "content-type": "application/json" });
        response.end(JSON.stringify({ error: { code: "MOCK_NOT_FOUND", data: {}, message: "MOCK_NOT_FOUND" } }));
        return;
      }
      engine.unmocks.push(params.mockId);
      engine.events.push(`unmock:${params.mockId}`);
      result = { version: "1" };
    } else {
      throw new Error(`unexpected operation: ${operation}`);
    }
    response.writeHead(200, { "content-type": "application/json" });
    response.end(JSON.stringify({ result }));
  });
  await new Promise((resolve) => server.listen(socket, resolve));
  installRuntime({
    mode: "attempt",
    root: directory,
    tests: [],
    currentFile: "",
    socket,
    workspaceId: "workspace-1",
    attemptId: "attempt-1",
    deviceId: "device-1",
    platform: "android",
    runtimeKind: "simulator",
    deadline: performance.now() + 60_000,
    signal: new AbortController().signal,
    execution: {
      phase: "body",
      index: 0,
      operation: 0,
      pending: new Set(),
      rejectedOperations: [],
      failures: [],
    },
  });
  try {
    await run(engine);
  } finally {
    await new Promise((resolve, reject) => server.close((error) => error ? reject(error) : resolve()));
    await rm(directory, { recursive: true, force: true });
  }
}

test("mock remains additive without replace", async () => {
  await withEngine(async (engine) => {
    const scope = createNetworkScope();
    const first = await scope.mock([rule("first")]);
    const second = await scope.mock([rule("second")]);
    assert.deepEqual([...engine.active.keys()], [first.mockId, second.mockId]);
    await scope.cleanup();
    assert.equal(engine.active.size, 0);
  });
});

test("replace installs the new rules in one call and retires earlier handles", async () => {
  await withEngine(async (engine) => {
    const scope = createNetworkScope();
    const first = await scope.mock([rule("first")]);
    const second = await scope.mock([rule("second")]);
    const replacement = await scope.mock([rule("replacement")], { replace: true });
    assert.ok(replacement);
    assert.deepEqual(engine.events, [
      "mock:mock-1",
      "mock:mock-2",
      "replace",
      "mock:mock-3",
    ]);
    assert.deepEqual([...engine.active.keys()], [replacement.mockId]);
    assert.equal(engine.active.get(replacement.mockId).rules[0].id, "replacement");

    assert.deepEqual(await first.stop(), { version: "1" });
    assert.deepEqual(await second.stop(), { version: "1" });
    assert.deepEqual(engine.unmocks, []);
    assert.deepEqual([...engine.active.keys()], [replacement.mockId]);

    await scope.cleanup();
    assert.equal(engine.active.size, 0);
  });
});

test("replace with an empty rule list clears all temporary mocks", async () => {
  await withEngine(async (engine) => {
    const scope = createNetworkScope();
    const first = await scope.mock([rule("first")]);
    assert.equal(await scope.mock([], { replace: true }), undefined);
    assert.equal(engine.active.size, 0);
    assert.deepEqual(engine.events, ["mock:mock-1", "replace"]);
    await first.stop();
    await scope.cleanup();
    assert.deepEqual(engine.unmocks, []);
  });
});

test("named rules support replacement through the same options", async () => {
  await withEngine(async (engine) => {
    const scope = createNetworkScope();
    const first = await scope.mock("first-rule", "first-response");
    const replacement = await scope.mock("next-rule", "next-response", { replace: true });
    assert.deepEqual([...engine.active.keys()], [replacement.mockId]);
    assert.deepEqual(engine.active.get(replacement.mockId).selections, [
      { ruleName: "next-rule", responseName: "next-response" },
    ]);
    assert.deepEqual(engine.unmocks, []);
    await scope.cleanup();
  });
});
