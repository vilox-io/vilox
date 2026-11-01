import test from "node:test";
import assert from "node:assert/strict";
import ts from "typescript";
import { resolve } from "node:path";
import { readFileSync } from "node:fs";
test("production bridge rejects invalid methods, params and result claims", () => {
  const config = ts.readConfigFile(resolve("tsconfig.json"), ts.sys.readFile);
  assert.equal(config.error, undefined);
  const parsed = ts.parseJsonConfigFileContent(config.config, ts.sys, resolve("."));
  const fixture = resolve("test/bridge-contract.typecheck.ts");
  const diagnostics = ts.getPreEmitDiagnostics(ts.createProgram([fixture], parsed.options));
  assert.equal(diagnostics.length, 0, ts.formatDiagnosticsWithColorAndContext(diagnostics, {
    getCanonicalFileName: value => value, getCurrentDirectory: () => resolve("."), getNewLine: () => "\n",
  }));
  assert.ok((readFileSync(fixture, "utf8").match(/@ts-expect-error/g) ?? []).length >= 16);
});
