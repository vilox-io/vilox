import assert from "node:assert/strict";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import {createNetworkScope} from "../dist/network.js";
import {installRuntime} from "../dist/runtime.js";

test("net.mock accepts a rule and response named in the file library", async () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "vilox-mock-sdk-"));
  const socket = path.join(root, "engine.sock");
  let request;
  const server = http.createServer((req, res) => {
    const chunks = [];
    req.on("data", chunk => chunks.push(chunk));
    req.on("end", () => {
      request = JSON.parse(Buffer.concat(chunks).toString());
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify({result: {mockId: "mock-1", bindingId: "binding-1", version: "v1", rulesHash: "hash", ruleRevision: "rules-1"}}));
    });
  });
  await new Promise(resolve => server.listen(socket, resolve));
  try {
    installRuntime({
      mode: "attempt",
      root,
      tests: [],
      assets: {},
      currentFile: "",
      deviceId: "device-1",
      platform: "android",
      runtimeKind: "simulator",
      deadline: Date.now() + 60_000,
      signal: new AbortController().signal,
      frozen: true,
      socket,
      workspaceId: "workspace-1",
      attemptId: "attempt-1",
      execution: {phase: "body", index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: []},
    });
    const handle = await createNetworkScope().mock("播放页暂停广告", "暂停1");
    assert.equal(handle.mockId, "mock-1");
    assert.deepEqual(request.params, {
      attemptId: "attempt-1",
      operation: "net.mock",
      params: {selections: [{ruleName: "播放页暂停广告", responseName: "暂停1"}]},
    });
  } finally {
    await new Promise(resolve => server.close(resolve));
    fs.rmSync(root, {recursive: true, force: true});
  }
});
