import test from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, mkdir, symlink, writeFile, readFile, rm } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { fileURLToPath } from "node:url";
import ts from "typescript";
import { collect } from "../dist/runner.js";

test("public NetworkRule preserves typed terminal metadata through immutable collected Mock scopes", async () => {
  const root = await mkdtemp(join(tmpdir(), "vilox-grpc-mock-contract-"));
  try {
    await mkdir(join(root, "node_modules/@vilox"), { recursive: true });
    await symlink(fileURLToPath(new URL("..", import.meta.url)), join(root, "node_modules/@vilox/wright"), "dir");
    const rule = { id: "rpc", action: "mock", method: "POST", host: "grpc-fixture.invalid", path: "/fixture.Profile/Get", status: 200,
      grpc: true, grpcTrailersOnly: false, bodyBase64: "AAAAAAA=", headers: { "content-type": ["application/grpc+proto"] },
      trailers: { "grpc-status": ["14"], "grpc-message": ["try%20later%25"], "x-repeat": ["one", "two"], "x-bin": ["AQI=", "AwQ"] } };
    const typesPath = join(root, "public-types.mts");
    await writeFile(typesPath, `import type { NetworkRule } from '@vilox/wright';\nconst rule: NetworkRule = ${JSON.stringify(rule)};\nconst values: string[] | undefined = rule.trailers?.['x-repeat'];\n// @ts-expect-error metadata values must preserve arrays\nconst invalid: NetworkRule = {id:'invalid',action:'mock',trailers:{'grpc-status':'0'}};\nvoid values; void invalid;`);
    const program = ts.createProgram([typesPath], { module: ts.ModuleKind.NodeNext, moduleResolution: ts.ModuleResolutionKind.NodeNext, target: ts.ScriptTarget.ES2023,
      strict: true, noEmit: true, skipLibCheck: true, types: [] });
    assert.deepEqual(ts.getPreEmitDiagnostics(program).map((item) => ts.flattenDiagnosticMessageText(item.messageText, "\n")), []);
    await writeFile(join(root, "rpc.vilox.ts"), `import {test} from '@vilox/wright';test('gRPC error',{requires:{rpc:'network'},network:{scope:'rpc'}},async context=>{await context.net.expectHit('rpc',{rule:'rpc'});});`);
    const hashes = [];
    for (const status of ["14", "7"]) {
      const exact = structuredClone(rule); exact.trailers["grpc-status"] = [status];
      const input = join(root, `input-${status}.json`), output = join(root, `snapshot-${status}.json`);
      await writeFile(input, JSON.stringify({ root, entryPoints: ["rpc.vilox.ts"], config: { mockScopes: { rpc: [exact] } } }));
      await collect(input, output);
      const snapshot = JSON.parse(await readFile(output, "utf8"));
      assert.deepEqual(snapshot.config.mockScopes.rpc, [exact]);
      assert.equal(snapshot.manifest[0].options.network.scope, "rpc");
      assert.equal(snapshot.config.mockScopes.rpc[0].grpcTrailersOnly, false);
      hashes.push(snapshot.hash);
    }
    assert.notEqual(hashes[0], hashes[1], "terminal status changes must change the frozen snapshot identity");
  } finally { await rm(root, { recursive: true, force: true }); }
});
