import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import ts from "typescript";

export interface OutlineDiagnostic {
  line: number;
  message: string;
}

export interface OutlineStep {
  index: number;
  operation: string;
  target: string;
  params: Record<string, unknown>;
  source: string;
}

export interface OutlineDocument {
  title: string;
  platforms: string[];
  editable: boolean;
  steps: OutlineStep[];
  bodyStart: number;
  bodyEnd: number;
  indent: string;
  errors: OutlineDiagnostic[];
}

const locatorMethods: Record<string, string> = {
  getByLabel: "label",
  getByPlaceholder: "placeholder",
  getByTestId: "id",
  getByText: "text",
};

function propertyName(node: ts.PropertyName | ts.Expression): string {
  if (ts.isIdentifier(node)) return node.text;
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node))
    return node.text;
  return "";
}

function literal(node: ts.Expression | undefined): unknown {
  if (!node) return undefined;
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node))
    return node.text;
  if (ts.isNumericLiteral(node)) return Number(node.text);
  if (node.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (node.kind === ts.SyntaxKind.FalseKeyword) return false;
  if (node.kind === ts.SyntaxKind.NullKeyword) return null;
  if (ts.isPrefixUnaryExpression(node) && node.operator === ts.SyntaxKind.MinusToken) {
    const value = literal(node.operand);
    return typeof value === "number" ? -value : undefined;
  }
  if (ts.isArrayLiteralExpression(node)) {
    const values = node.elements.map((item) => literal(item));
    return values.some((item) => item === undefined) ? undefined : values;
  }
  if (ts.isObjectLiteralExpression(node)) {
    const value: Record<string, unknown> = {};
    for (const property of node.properties) {
      if (!ts.isPropertyAssignment(property)) return undefined;
      const key = propertyName(property.name);
      const item = literal(property.initializer);
      if (!key || item === undefined) return undefined;
      Object.defineProperty(value, key, {
        value: item,
        enumerable: true,
        writable: true,
        configurable: true,
      });
    }
    return value;
  }
  return undefined;
}

function objectLiteral(node: ts.Expression | undefined): Record<string, unknown> | undefined {
  const value = literal(node);
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : undefined;
}

function numberProperty(node: ts.ObjectLiteralExpression, key: string): number | undefined {
  for (const property of node.properties) {
    if (!ts.isPropertyAssignment(property) || propertyName(property.name) !== key)
      continue;
    const value = literal(property.initializer);
    return typeof value === "number" ? value : undefined;
  }
  return undefined;
}

function selector(node: ts.Expression | undefined): Record<string, unknown> | undefined {
  if (!node) return undefined;
  if (ts.isObjectLiteralExpression(node)) return objectLiteral(node);
  if (!ts.isCallExpression(node)) return undefined;
  const method = ts.isPropertyAccessExpression(node.expression)
    ? node.expression.name.text
    : "";
  const receiver = ts.isPropertyAccessExpression(node.expression)
    ? node.expression.expression
    : undefined;
  const base =
    receiver !== undefined &&
    (ts.isIdentifier(receiver)
      ? receiver.text === "ui" || receiver.text === "app"
      : ts.isPropertyAccessExpression(receiver) &&
        ts.isIdentifier(receiver.expression) &&
        receiver.expression.text === "context" &&
        (receiver.name.text === "ui" || receiver.name.text === "app"));
  const chained = (own: Record<string, unknown>) => {
    if (base) return own;
    const ancestor = selector(receiver);
    return ancestor ? { kind: "descendant", ancestor, locator: own } : undefined;
  };
  if (method === "locator") {
    const own = objectLiteral(node.arguments[0]);
    return own ? chained(own) : undefined;
  }
  if (method === "getByRole") {
    const role = literal(node.arguments[0]);
    const options = objectLiteral(node.arguments[1]);
    if (typeof role !== "string" || (node.arguments.length > 1 && !options)) return undefined;
    if (options && Object.keys(options).some(key => key !== "name" && (key !== "exact" || options[key] !== true)))
      return undefined;
    return chained(options?.name !== undefined && typeof options.name === "string"
      ? { role, label: options.name }
      : { role });
  }
  const key = locatorMethods[method];
  if (!key) return undefined;
  if (node.arguments.length > 1) return undefined;
  const value = literal(node.arguments[0]);
  return typeof value === "string" ? chained({ [key]: value }) : undefined;
}

interface CallShape {
  operation: string;
  target: string;
  params: Record<string, unknown>;
}

function assertion(call: ts.CallExpression): CallShape | undefined {
  let outer = call;
  let matcher = "";
  let negated = false;
  if (ts.isPropertyAccessExpression(call.expression)) {
    matcher = call.expression.name.text;
    let expectCall = call.expression.expression;
    if (ts.isPropertyAccessExpression(expectCall) && expectCall.name.text === "not") {
      negated = true;
      expectCall = expectCall.expression;
    }
    if (!ts.isCallExpression(expectCall) || !ts.isIdentifier(expectCall.expression) || expectCall.expression.text !== "expect")
      return undefined;
    outer = expectCall;
  } else if (ts.isCallExpression(call.expression) && ts.isIdentifier(call.expression.expression) && call.expression.expression.text === "expect") {
    outer = call.expression;
    matcher = "toBeVisible";
  } else {
    return undefined;
  }
  const selected = selector(outer.arguments[0]);
  const obligation = literal(outer.arguments[1]);
  if (!selected || typeof obligation !== "string") return undefined;
  const params: Record<string, unknown> = { selector: selected, obligationId: obligation };
  if (negated && matcher !== "toBeChecked") return undefined;
  switch (matcher) {
    case "toBeVisible":
      params.condition = "visible";
      break;
    case "toHaveText":
      if (typeof literal(call.arguments[0]) !== "string") return undefined;
      params.condition = "text";
      params.expected = literal(call.arguments[0]);
      break;
    case "toBeChecked":
      params.condition = "checked";
      params.expected = !negated;
      break;
    case "toEqual":
      if (literal(call.arguments[0]) === undefined) return undefined;
      params.condition = "value";
      params.expected = literal(call.arguments[0]);
      break;
    default:
      return undefined;
  }
  return { operation: "assert", target: targetOf(selected), params };
}

function chain(call: ts.CallExpression): string[] {
  const names: string[] = [];
  let current: ts.Expression = call;
  while (ts.isCallExpression(current) || ts.isPropertyAccessExpression(current)) {
    if (ts.isPropertyAccessExpression(current)) {
      names.unshift(propertyName(current.name));
      current = current.expression;
    } else {
      if (!ts.isPropertyAccessExpression(current.expression)) break;
      names.unshift(propertyName(current.expression.name));
      current = current.expression.expression;
    }
  }
  return names;
}

function targetOf(selected: Record<string, unknown> | undefined): string {
  if (!selected) return "";
  for (const key of ["id", "label", "text", "placeholder", "role", "nodeId"]) {
    const value = selected[key];
    if (typeof value === "string" && value) return value;
  }
  return JSON.stringify(selected);
}

function stepOf(node: ts.ExpressionStatement, sourceFile: ts.SourceFile): OutlineStep {
  const source = node.getText(sourceFile);
  const raw = (): OutlineStep => ({
    index: 0,
    operation: "raw",
    target: "",
    params: { source },
    source,
  });
  const expression = node.expression;
  if (!ts.isAwaitExpression(expression)) {
    return raw();
  }
  const call = expression.expression;
  if (!ts.isCallExpression(call)) {
    return raw();
  }
  const check = assertion(call);
  if (check)
    return { index: 0, ...check, source };
  const names = chain(call);
  const last = names.at(-1) ?? "";
  const receiver = ts.isPropertyAccessExpression(call.expression)
    ? call.expression.expression
    : undefined;
  if (last === "click" || last === "tap") {
    const found = selector(receiver) ?? selector(call.arguments[0]);
    if (!found) return raw();
    const options = objectLiteral(call.arguments[0]);
    const params = { selector: found, ...(options?.app === undefined ? {} : { app: options.app }) };
    return { index: 0, operation: "tap", target: targetOf(found), params, source };
  }
  if (last === "longPress") {
    const found = selector(receiver) ?? selector(call.arguments[0]);
    if (!found) return raw();
    const options = objectLiteral(call.arguments[0]);
    const params: Record<string, unknown> = { selector: found };
    if (options?.app !== undefined) params.app = options.app;
    if (options?.durationMs !== undefined) params.durationMs = options.durationMs;
    return { index: 0, operation: "longPress", target: targetOf(found), params, source };
  }
  if (last === "type" || last === "fill") {
    const direct = !selector(receiver) && (names.includes("ui") || names.includes("app"));
    const found = selector(receiver) ?? (direct ? selector(call.arguments[0]) : undefined);
    const text = literal(call.arguments[direct ? 1 : 0]);
    const options = objectLiteral(call.arguments[direct ? 2 : 1]);
    if (!found || typeof text !== "string") return raw();
    const params = {
      selector: found,
      text,
      replace: options?.replace ?? last === "fill",
      ...(options?.app === undefined ? {} : { app: options.app }),
    };
    return { index: 0, operation: "type", target: targetOf(found), params, source };
  }
  if (names.join(".") === "context.ui.key" || names.join(".") === "ui.key") {
    const key = literal(call.arguments[0]);
    if (typeof key !== "string") return raw();
    return {
      index: 0,
      operation: "key",
      target: key,
      params: { key },
      source,
    };
  }
  if (last === "scroll") {
    const found = selector(receiver);
    const direction = literal(call.arguments[0]);
    const options = objectLiteral(call.arguments[1]);
    if (!found || typeof direction !== "string" || (call.arguments.length > 1 && !options)) return raw();
    const params = { ...options, selector: found, direction };
    return { index: 0, operation: "scroll", target: targetOf(found), params, source };
  }
  if (last === "swipe" && (!names.length || names.includes("ui"))) {
    const params = objectLiteral(call.arguments[0]);
    if (!params) return raw();
    return {
      index: 0,
      operation: "swipe",
      target: "",
      params,
      source,
    };
  }
  if (last === "tapPoint") {
    const argument = call.arguments[0];
    if (!argument || !ts.isObjectLiteralExpression(argument)) return raw();
    const x = numberProperty(argument, "x");
    const y = numberProperty(argument, "y");
    if (x === undefined || y === undefined) return raw();
    return {
      index: 0,
      operation: "tapPoint",
      target: "",
      params: { x, y },
      source,
    };
  }
  if ((last === "launch" || last === "terminate") && names.includes("app")) {
    const params = objectLiteral(call.arguments[0]);
    if (call.arguments[0] && !params) return raw();
    return {
      index: 0,
      operation: last,
      target: "",
      params: params ?? {},
      source,
    };
  }
  return raw();
}

function stringOptions(value: unknown): string[] {
  return Array.isArray(value) && value.every((item) => typeof item === "string")
    ? value
    : [];
}

function registeredTests(sourceFile: ts.SourceFile): ts.CallExpression[] {
  const found: ts.CallExpression[] = [];
  for (const statement of sourceFile.statements) {
    if (!ts.isExpressionStatement(statement)) continue;
    const expression = statement.expression;
    if (
      ts.isCallExpression(expression) &&
      ts.isIdentifier(expression.expression) &&
      expression.expression.text === "test"
    )
      found.push(expression);
  }
  return found;
}

function functionBody(node: ts.Expression | undefined): ts.Block | undefined {
  if (!node) return undefined;
  if (ts.isArrowFunction(node) || ts.isFunctionExpression(node))
    return ts.isBlock(node.body) ? node.body : undefined;
  return undefined;
}

function diagnostics(fileName: string): OutlineDiagnostic[] {
  const options: ts.CompilerOptions = {
    target: ts.ScriptTarget.ES2023,
    module: ts.ModuleKind.ESNext,
    moduleResolution: ts.ModuleResolutionKind.Bundler,
    noEmit: true,
    skipLibCheck: true,
    strict: true,
    baseUrl: dirname(fileURLToPath(import.meta.url)),
    paths: { "@vilox/test": ["./index.d.ts"] },
  };
  const host = ts.createCompilerHost(options);
  const nodeTypes = fileURLToPath(import.meta.resolve("@types/node/index.d.ts"));
  const program = ts.createProgram([fileName, nodeTypes], options, host);
  const sourceFile = program.getSourceFile(fileName);
  const values = sourceFile
    ? [
        ...program.getSyntacticDiagnostics(sourceFile),
        ...program.getSemanticDiagnostics(sourceFile),
      ]
    : [];
  return values.map((diagnostic) => {
    const line = diagnostic.file && diagnostic.start !== undefined
      ? diagnostic.file.getLineAndCharacterOfPosition(diagnostic.start).line + 1
      : 1;
    return { line, message: ts.flattenDiagnosticMessageText(diagnostic.messageText, "\n") };
  });
}

export function outlineSource(source: string, fileName = "case.vilox.ts"): OutlineDocument {
  const sourceFile = ts.createSourceFile(
    fileName,
    source,
    ts.ScriptTarget.Latest,
    true,
    ts.ScriptKind.TS,
  );
  const tests = registeredTests(sourceFile);
  const test = tests[0];
  const title = test ? String(literal(test.arguments[0]) ?? "") : "";
  const optionIndex = test && test.arguments.length > 1 && ts.isObjectLiteralExpression(test.arguments[1]) ? 1 : -1;
  const options = optionIndex >= 0 && test ? objectLiteral(test.arguments[optionIndex]) : undefined;
  const callback = test?.arguments[optionIndex >= 0 ? optionIndex + 1 : 1];
  const body = functionBody(callback);
  let editable = tests.length === 1 && !!body;
  const steps: OutlineStep[] = [];
  if (body) {
    for (const statement of body.statements) {
      if (!ts.isExpressionStatement(statement) || !ts.isAwaitExpression(statement.expression) || !ts.isCallExpression(statement.expression.expression)) {
        editable = false;
        steps.length = 0;
        break;
      }
      steps.push(stepOf(statement, sourceFile));
    }
  }
  steps.forEach((step, index) => (step.index = index));
  const first = body?.statements[0];
  let indent = "  ";
  if (first) {
    const lineStart = source.lastIndexOf("\n", first.getStart(sourceFile)) + 1;
    const prefix = source.slice(lineStart, first.getStart(sourceFile));
    if (/^[ \t]*$/.test(prefix)) indent = prefix;
  } else if (body) {
    const bodyStart = body.getStart(sourceFile) + 1;
    const lineStart = source.lastIndexOf("\n", bodyStart) + 1;
    const prefix = source.slice(lineStart, bodyStart);
    indent = (/^[ \t]*$/.test(prefix) ? prefix : "") + "  ";
  }
  return {
    title,
    platforms: stringOptions(options?.platforms),
    editable,
    steps,
    bodyStart: body
      ? Buffer.byteLength(source.slice(0, body.getStart(sourceFile) + 1), "utf8")
      : -1,
    bodyEnd: body ? Buffer.byteLength(source.slice(0, body.end - 1), "utf8") : -1,
    indent,
    errors: diagnostics(fileName),
  };
}

export function outlineFile(file: string): OutlineDocument {
  const absolute = resolve(file);
  return outlineSource(readFileSync(absolute, "utf8"), absolute);
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  const file = process.argv[2];
  if (file === "lab-config") {
    const { runLabConfigCommand } = await import("./lab-config.js");
    runLabConfigCommand();
  } else if (!file) {
    console.log(JSON.stringify({ error: "OUTLINE_FILE_REQUIRED" }));
    process.exitCode = 2;
  } else {
    try {
      console.log(JSON.stringify(outlineFile(file)));
    } catch (error) {
      console.log(JSON.stringify({ error: "OUTLINE_FAILED", detail: error instanceof Error ? error.message : String(error) }));
      process.exitCode = 65;
    }
  }
}
