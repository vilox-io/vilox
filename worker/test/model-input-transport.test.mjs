import test from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { installRuntime, finalizeRegistrations, test as authorTest, executeRegistration, op } from "../dist/index.js";

for (const operation of ["agent.act", "agent.targetInput"]) {
  for (const mode of ["malformed", "truncated"]) {
    test(`${operation} ${mode} response fences subsequent input without retry`, async () => {
      const root = await mkdtemp(join(tmpdir(), "vilox-model-input-")), calls = [];
      const socket = join(root, "engine.sock");
      const server = http.createServer((request, response) => {
        let body = "";
        request.on("data", part => body += part);
        request.on("end", () => {
          calls.push(JSON.parse(body));
          response.setHeader("content-type", "application/json");
          if (mode === "truncated") response.setHeader("content-length", "4096");
          response.end(mode === "malformed" ? "{}" : '{"result":');
        });
      });
      try {
        await new Promise(resolve => server.listen(socket, resolve));
        const runtime = { mode: "attempt", deviceId: "fixture-device", root, tests: [], assets: {}, currentFile: "case.vilox.ts", token: "test-token", socket,
          attemptId: "a", workspaceId: "w", signal: new AbortController().signal, fenced: false, frozen: true };
        installRuntime(runtime);
        authorTest("model input", { requires: {} }, async () => {
          const params = operation === "agent.act" ? { operationId: "once", goal: "open" }
            : { inputId: "once", targetId: "target", operation: "tap" };
          await assert.rejects(op(operation, params), /ENGINE_RESPONSE_(INVALID|INCOMPLETE)/);
          await assert.rejects(op("key", { inputId: "later", key: "Enter" }), error => error.code === "INPUT_FENCED");
        });
        finalizeRegistrations({});
        await executeRegistration(runtime.tests[0]);
        assert.equal(runtime.fenced, true);
        assert.equal(calls.length, 1);
        assert.equal(calls[0].params.operation, operation);
        assert.equal(calls[0].params.params[operation === "agent.act" ? "operationId" : "inputId"], "once");
      } finally {
        await new Promise(resolve => server.close(resolve));
        await rm(root, { recursive: true, force: true });
      }
    });
  }
}
