import test from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import { mkdtemp, rm } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { Agent, installRuntime, op } from "../dist/index.js";
import { parseJSON } from "../dist/json.js";
import { createEnginePort } from "../dist/engine-port.js";
import { SCHEMA_HASH, PROTOCOL_VERSION } from "../dist/generated/protocol.js";
import { AgentWaitError } from "../dist/agent.js";

function operationOwner() {
  const pending = new Set();
  const run = action => {
    const job = action(); pending.add(job);
    void job.then(() => pending.delete(job), () => pending.delete(job));
    return job;
  };
  return { pending, run };
}

test("JSON numbers reject unsafe integer literals, exponents and infinities while exact strings remain strings", () => {
  for (const token of ["9007199254740993", "-9007199254740993", "9223372036854775807", "1e20", "1e309"])
    assert.throws(() => parseJSON(`{"nested":[${token}]}`), /UNSAFE_JSON_INTEGER/);
  assert.deepEqual(parseJSON('{"counter":9007199254740991,"decimal":1.25,"id":"9223372036854775807"}'), {
    counter: 9007199254740991, decimal: 1.25, id: "9223372036854775807",
  });
});

test("both host and attempt RPC readers reject rounded integer data and Agent.check uses the semantic obligation contract", async () => {
  const root = await mkdtemp(join(tmpdir(), "vilox-json-rpc-")), socket = join(root, "engine.sock");
  const calls = [];
  const server = http.createServer((request, response) => {
    let raw = "";
    request.on("data", chunk => raw += chunk);
    request.on("end", () => {
      const payload = JSON.parse(raw);
      calls.push(payload);
      response.setHeader("content-type", "application/json");
      if (payload.method === "studio.status")
        response.end(JSON.stringify({ result: { protocolVersion: PROTOCOL_VERSION, schemaHash: SCHEMA_HASH } }));
      else if (payload.params.operation === "agent.check")
        response.end('{"result":{"status":"unverified","method":"model_review"}}');
      else response.end('{"result":{"recordId":9223372036854775807}}');
    });
  });
  await new Promise(resolve => server.listen(socket, resolve));
  try {
    const port = createEnginePort({ socket, token: "host", workspaceId: "workspace" });
    await assert.rejects(port.report("run"), /UNSAFE_JSON_INTEGER/);
    installRuntime({ mode: "attempt", deviceId: "fixture-device", execution: { phase: "body", index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: [] }, root, tests: [], assets: {}, currentFile: "case.vilox.ts", token: "attempt", socket, attemptId: "attempt", workspaceId: "workspace", signal: new AbortController().signal, fenced: false, frozen: true });
    await assert.rejects(op("observe", { projection: "combined" }), /UNSAFE_JSON_INTEGER/);
    const agent = new Agent({ signal: new AbortController().signal }, operationOwner().run);
    assert.deepEqual(await agent.check("标题完整可见", "title-layout"), { status: "unverified", method: "model_review" });
    assert.deepEqual(calls.at(-1).params, { attemptId: "attempt", operation: "agent.check", params: { obligationId: "title-layout", expectation: "标题完整可见" } });
    const count = calls.length;
    await assert.rejects(agent.check("标题完整可见", ""), /AGENT_CHECK_REQUIRES_EXPECTATION_AND_OBLIGATION/);
    assert.equal(calls.length, count);
  } finally {
    await new Promise(resolve => server.close(resolve));
    await rm(root, { recursive: true, force: true });
  }
});

test("Agent wait owns its full interval and supports bounded asynchronous predicates", async () => {
  const owner = operationOwner(), controller = new AbortController();
  let reads = 0;
  const agent = new Agent({ signal: controller.signal, ui: { observe: async () => ++reads } }, owner.run);
  const waiting = agent.waitFor(async value => value >= 2 ? "ready" : false, { intervalMs: 25, timeoutMs: 1000 });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(reads, 1);
  assert.equal(owner.pending.size, 1, "the wait must stay owned between RPCs");
  assert.equal(await waiting, "ready");
  assert.equal(owner.pending.size, 0);
});

test("Agent cancellation interrupts its interval and never starts another observation", async () => {
  const owner = operationOwner(), controller = new AbortController(); let reads = 0;
  const agent = new Agent({ signal: controller.signal, ui: { observe: async () => { reads++; return false; } } }, owner.run);
  const waiting = agent.waitFor(() => false, { intervalMs: 500, timeoutMs: 1000 });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(owner.pending.size, 1);
  controller.abort("private caller reason must not appear in the SDK error");
  await assert.rejects(waiting, error => error instanceof AgentWaitError && error.code === "AGENT_WAIT_ABORTED" && error.message === "AGENT_WAIT_ABORTED");
  assert.equal(reads, 1);
  assert.equal(owner.pending.size, 0);
  await assert.rejects(agent.waitFor(() => true), error => error.code === "AGENT_WAIT_ABORTED");
  assert.equal(reads, 1);
});

test("Agent wait reads only the explicitly selected source and defaults to structure", async () => {
  for (const projection of [undefined, "tree", "pixels", "combined"]) {
    const owner = operationOwner(); const reads = [];
    const agent = new Agent({ signal: new AbortController().signal, ui: { observe: async options => { assert.equal(options.signal.aborted, false); reads.push(options); return "ready"; } } }, owner.run);
    assert.equal(await agent.waitFor(value => value, { ...(projection ? { projection } : {}) }), "ready");
    assert.equal(reads.length, 1);
    assert.equal(reads[0].projection, projection ?? "tree");
    assert.equal(reads[0].signal.aborted, true, "completed wait closes its scoped request lifetime");
    assert.equal(owner.pending.size, 0);
  }
});

test("Agent autonomous predicate waiting performs no implicit device capture", async () => {
  const owner = operationOwner(); let polls = 0;
  const agent = new Agent({ signal: new AbortController().signal, ui: { observe: async () => { assert.fail("autonomous predicate opened an unrelated capture"); } } }, owner.run);
  const result = await agent.waitFor(observation => {
    assert.equal(observation, undefined);
    return ++polls === 3 ? { targetId: "actual-web-target" } : false;
  }, { projection: "none", intervalMs: 25 });
  assert.deepEqual(result, { targetId: "actual-web-target" });
  assert.equal(polls, 3);
  assert.equal(owner.pending.size, 0);
});

test("Agent wait deadline cancels the actual observation request signal", async () => {
  const owner = operationOwner(); let received;
  const agent = new Agent({ signal: new AbortController().signal, ui: { observe: async ({ signal }) => {
    received = signal;
    await new Promise(resolve => signal.addEventListener("abort", resolve, { once: true }));
    return "late";
  } } }, owner.run);
  await assert.rejects(agent.waitFor(() => assert.fail("late observation reached predicate"), { timeoutMs: 25 }), error => error.code === "AGENT_WAIT_TIMEOUT");
  assert.equal(received.aborted, true);
  assert.equal(owner.pending.size, 0);
  await assert.rejects(agent.waitFor(() => true, { projection: "guess" }), error => error.code === "AGENT_WAIT_INVALID");
});

test("Agent deadline covers a stalled read and a stalled predicate without serializing the observation into errors", async () => {
  for (const stalled of ["read", "predicate"]) {
    const owner = operationOwner(); let reads = 0, finish;
    const pending = new Promise(resolve => { finish = resolve; });
    const agent = new Agent({ signal: new AbortController().signal, ui: { observe: async () => { reads++; return stalled === "read" ? pending : { private: "secret" }; } } }, owner.run);
    const waiting = agent.waitFor(() => stalled === "predicate" ? pending : false, { intervalMs: 5000, timeoutMs: 25 });
    await assert.rejects(waiting, error => error instanceof AgentWaitError && error.code === "AGENT_WAIT_TIMEOUT" && error.message === "AGENT_WAIT_TIMEOUT");
    assert.equal(reads, 1);
    assert.equal(owner.pending.size, 0);
    finish(false);
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(reads, 1, "a late read/predicate must not restart the loop");
  }
});

test("Agent total timeout bounds a long polling interval and lifecycle injection is mandatory", async () => {
  const owner = operationOwner(); let reads = 0;
  const context = { signal: new AbortController().signal, ui: { observe: async () => { reads++; return false; } } };
  assert.throws(() => new Agent(context), /AUTHOR_OPERATION_LIFECYCLE_REQUIRED/);
  const agent = new Agent(context, owner.run);
  await assert.rejects(agent.waitFor(() => false, { timeoutMs: 25, intervalMs: 5000 }), error => error.code === "AGENT_WAIT_TIMEOUT");
  const terminalReads = reads;
  await new Promise(resolve => setTimeout(resolve, 35));
  assert.equal(reads, terminalReads);
  for (const options of [{ timeoutMs: 0 }, { timeoutMs: 120001 }, { intervalMs: 0 }, { intervalMs: 5001 }, { timeoutMs: NaN }])
    await assert.rejects(agent.waitFor(() => true, options), error => error.code === "AGENT_WAIT_INVALID");
  assert.equal(reads, terminalReads);
});
