import test from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createEnginePort } from "../dist/engine-port.js";
import { SCHEMA_HASH, PROTOCOL_VERSION } from "../dist/generated/protocol.js";

test("public Wright APIs use an explicit host Engine credential outside an attempt", async () => {
  const root = await mkdtemp(join(tmpdir(), "vilox-host-port-"));
  const socket = join(root, "engine.sock");
  const seen = [];
  const server = http.createServer((req, res) => {
    let body = "";
    req.on("data", (chunk) => (body += chunk));
    req.on("end", () => {
      const request = JSON.parse(body);
      seen.push({ method: request.method, authorization: req.headers.authorization });
      const result = request.method === "studio.status"
        ? { protocolVersion: PROTOCOL_VERSION, schemaHash: SCHEMA_HASH }
        : { runId: request.params.runId };
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify({ result }));
    });
  });
  await new Promise((resolve) => server.listen(socket, resolve));
  const old = {
    socket: process.env.VILOX_ENGINE_SOCKET,
    token: process.env.VILOX_ENGINE_TOKEN,
    workspace: process.env.VILOX_WORKSPACE_ID,
  };
  process.env.VILOX_ENGINE_SOCKET = socket;
  process.env.VILOX_ENGINE_TOKEN = "host-token";
  process.env.VILOX_WORKSPACE_ID = "workspace";
  try {
    const port = createEnginePort();
    assert.deepEqual(await port.report("run-1"), { runId: "run-1" });
    assert.deepEqual(seen.map((item) => item.method), ["studio.status", "report.get"]);
    assert.equal(seen[1].authorization, "Bearer host-token");
  } finally {
    if (old.socket === undefined) delete process.env.VILOX_ENGINE_SOCKET; else process.env.VILOX_ENGINE_SOCKET = old.socket;
    if (old.token === undefined) delete process.env.VILOX_ENGINE_TOKEN; else process.env.VILOX_ENGINE_TOKEN = old.token;
    if (old.workspace === undefined) delete process.env.VILOX_WORKSPACE_ID; else process.env.VILOX_WORKSPACE_ID = old.workspace;
    await new Promise((resolve) => server.close(resolve));
    await rm(root, { recursive: true, force: true });
  }
});

test("host credential configuration is all-or-nothing", () => {
  const oldSocket = process.env.VILOX_ENGINE_SOCKET;
  const oldToken = process.env.VILOX_ENGINE_TOKEN;
  process.env.VILOX_ENGINE_SOCKET = "/tmp/vilox-missing.sock";
  delete process.env.VILOX_ENGINE_TOKEN;
  try {
    assert.throws(() => createEnginePort(), /ENGINE_HOST_CREDENTIAL_INCOMPLETE/);
  } finally {
    if (oldSocket === undefined) delete process.env.VILOX_ENGINE_SOCKET; else process.env.VILOX_ENGINE_SOCKET = oldSocket;
    if (oldToken === undefined) delete process.env.VILOX_ENGINE_TOKEN; else process.env.VILOX_ENGINE_TOKEN = oldToken;
  }
});
