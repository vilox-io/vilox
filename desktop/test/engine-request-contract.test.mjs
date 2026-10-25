import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import ts from "typescript";

const methods = JSON.parse(readFileSync("../contracts/generated/schema.json", "utf8"))["x-methods"];

// Inspect the actual bridge calls, including generic calls and shorthand keys.
// Dynamic objects are left to Engine validation; this check never invents their values.
function inspectRequests(path, text) {
  const source = ts.createSourceFile(path, text, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  const issues = [];
  let checked = 0;
  function visit(node) {
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === "call" &&
        node.arguments[0] && ts.isStringLiteral(node.arguments[0])) {
      const method = node.arguments[0].text;
      const schema = methods[method]?.params;
      const params = node.arguments[2];
      if (schema && params && ts.isObjectLiteralExpression(params)) {
        checked++;
        const keys = [];
        let dynamic = false;
        for (const property of params.properties) {
          if ((ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
              (ts.isIdentifier(property.name) || ts.isStringLiteral(property.name))) keys.push(property.name.text);
          else dynamic = true;
        }
        const { line } = source.getLineAndCharacterOfPosition(node.getStart(source));
        const at = `${path}:${line + 1} ${method}`;
        if (schema.additionalProperties === false) {
          for (const key of keys) if (!Object.hasOwn(schema.properties, key)) issues.push(`${at}: unsupported ${key}`);
        }
        if (!dynamic) {
          for (const key of schema.required ?? []) if (!keys.includes(key)) issues.push(`${at}: missing ${key}`);
        }
      }
    }
    ts.forEachChild(node, visit);
  }
  visit(source);
  return { checked, issues };
}

function sourceFiles(path) {
  return readdirSync(path, { withFileTypes: true }).flatMap(entry => {
    const file = join(path, entry.name);
    if (entry.isDirectory()) return entry.name === "generated" ? [] : sourceFiles(file);
    return /\.tsx?$/.test(entry.name) ? [file] : [];
  });
}

test("literal Engine request objects conform to the current parameter contract", () => {
  const results = sourceFiles("src").map(path => inspectRequests(path, readFileSync(path, "utf8")));
  assert.ok(results.reduce((count, result) => count + result.checked, 0) >= 20, "actual production calls were inspected");
  assert.deepEqual(results.flatMap(result => result.issues), []);
});

test("the contract check detects retired and missing evidence parameters", () => {
  const result = inspectRequests("regression.ts", `
    call<Value>("evidence.read", workspace, { evidenceId, raw: false });
    call("evidence.read", workspace, {});
  `);
  assert.equal(result.checked, 2);
  assert.match(result.issues[0], /unsupported raw$/);
  assert.match(result.issues[1], /missing evidenceId$/);
});
