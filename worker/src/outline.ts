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

const labPlatformOrder = ["android", "ios", "harmony"];

interface LabConfigPlatformAnalysis {
  found: boolean;
  block?: string;
  appId?: string;
  artifact?: string;
  error?: string;
}

interface LabConfigAnalysis {
  idConstant?: string;
  platforms: Record<string, LabConfigPlatformAnalysis>;
}

interface LabMergeInput {
  mode: "analyze" | "merge";
  config?: string;
  entries?: Record<string, { appId: string; artifact: string }>;
  prepared?: { platform: string; appId: string; artifact: string; block?: string }[];
}

interface LabProp {
  key: string;
  keyStart: number;
  keyEnd: number;
  valueStart: number;
  valueEnd: number;
  object?: ts.ObjectLiteralExpression;
  shorthand: boolean;
  initializer?: ts.Expression;
}

function configError(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function parseConfigSource(config: string): ts.SourceFile {
  const sourceFile = ts.createSourceFile("vilox.config.ts", config, ts.ScriptTarget.Latest, true, ts.ScriptKind.TS);
  const parseDiagnostics = (sourceFile as ts.SourceFile & { parseDiagnostics?: ts.Diagnostic[] }).parseDiagnostics ?? [];
  if (parseDiagnostics.length > 0) {
    const diagnostic = parseDiagnostics[0];
    throw new Error(ts.flattenDiagnosticMessageText(diagnostic.messageText, "\n"));
  }
  return sourceFile;
}

function parseConfigSourceSoft(config: string): ts.SourceFile | undefined {
  try {
    return parseConfigSource(config);
  } catch {
    return undefined;
  }
}

function objectProperties(object: ts.ObjectLiteralExpression, sourceFile: ts.SourceFile): LabProp[] {
  const properties: LabProp[] = [];
  for (const member of object.properties) {
    if (ts.isSpreadAssignment(member)) throw new Error("spread properties are not supported");
    if (!ts.isPropertyAssignment(member) && !ts.isShorthandPropertyAssignment(member)) {
      throw new Error("invalid property syntax");
    }
    const name = member.name;
    if (!ts.isIdentifier(name) && !ts.isStringLiteral(name)) throw new Error("invalid property key");
    const keyStart = name.getStart(sourceFile);
    const keyEnd = name.end;
    if (ts.isShorthandPropertyAssignment(member)) {
      properties.push({
        key: name.text,
        keyStart,
        keyEnd,
        valueStart: keyStart,
        valueEnd: keyEnd,
        shorthand: true,
      });
      continue;
    }
    const initializer = member.initializer;
    properties.push({
      key: name.text,
      keyStart,
      keyEnd,
      valueStart: initializer.getStart(sourceFile),
      valueEnd: initializer.end,
      object: ts.isObjectLiteralExpression(initializer) ? initializer : undefined,
      shorthand: false,
      initializer,
    });
  }
  return properties;
}

function lastProp(properties: LabProp[], key: string): LabProp | undefined {
  for (let index = properties.length - 1; index >= 0; index--) {
    if (properties[index].key === key) return properties[index];
  }
  return undefined;
}

function defineConfigObjectArg(call: ts.CallExpression): ts.ObjectLiteralExpression | undefined {
  if (!ts.isIdentifier(call.expression) || call.expression.text !== "defineConfig") return undefined;
  const first = call.arguments[0];
  return first && ts.isObjectLiteralExpression(first) ? first : undefined;
}

function findConfigObject(sourceFile: ts.SourceFile): ts.ObjectLiteralExpression | undefined {
  for (const statement of sourceFile.statements) {
    if (!ts.isExportAssignment(statement) || statement.isExportEquals) continue;
    const expression = statement.expression;
    if (ts.isObjectLiteralExpression(expression)) return expression;
    if (ts.isCallExpression(expression)) {
      const object = defineConfigObjectArg(expression);
      if (object) return object;
    }
  }
  let found: ts.ObjectLiteralExpression | undefined;
  const visit = (node: ts.Node): void => {
    if (found) return;
    if (ts.isCallExpression(node)) {
      const object = defineConfigObjectArg(node);
      if (object) {
        found = object;
        return;
      }
    }
    node.forEachChild(visit);
  };
  visit(sourceFile);
  return found;
}

function moduleScopeIdConstant(sourceFile: ts.SourceFile): string | undefined {
  for (const statement of sourceFile.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (!ts.isIdentifier(declaration.name) || declaration.name.text !== "id") continue;
      const initializer = declaration.initializer;
      if (initializer && ts.isStringLiteral(initializer)) return initializer.text;
    }
  }
  return undefined;
}

function analyzePlatform(
  sourceFile: ts.SourceFile,
  config: string,
  configObject: ts.ObjectLiteralExpression | undefined,
  platform: string,
  idConstant: string | undefined,
): LabConfigPlatformAnalysis {
  try {
    if (!configObject) return { found: false };
    const outerProps = objectProperties(configObject, sourceFile);
    const appProp = lastProp(outerProps, "app");
    if (!appProp) return { found: false };
    if (appProp.shorthand || !appProp.object) throw new Error("app must be an object literal");
    const appProps = objectProperties(appProp.object, sourceFile);
    const prop = lastProp(appProps, platform);
    if (!prop) return { found: false };
    if (prop.shorthand || !prop.object) throw new Error("platform must be an object literal");
    const platformProps = objectProperties(prop.object, sourceFile);
    if (!lastProp(platformProps, "id")) throw new Error("platform declaration has no id");
    let blockStart = prop.keyStart;
    const lineStart = config.lastIndexOf("\n", prop.keyStart - 1) + 1;
    if (lineStart < prop.keyStart && /^[ \t]*$/.test(config.slice(lineStart, prop.keyStart))) {
      blockStart = lineStart;
    }
    const result: LabConfigPlatformAnalysis = { found: true, block: config.slice(blockStart, prop.valueEnd) };
    const idProp = lastProp(platformProps, "id");
    let appId: string | undefined;
    if (idProp) {
      if (idProp.shorthand) {
        appId = idConstant;
      } else if (idProp.initializer) {
        if (ts.isStringLiteral(idProp.initializer)) appId = idProp.initializer.text;
        else if (ts.isIdentifier(idProp.initializer) && idProp.initializer.text === "id") appId = idConstant;
      }
    }
    if (appId !== undefined) result.appId = appId;
    const artifactProp = lastProp(platformProps, "artifact");
    if (artifactProp && !artifactProp.shorthand && artifactProp.initializer) {
      if (ts.isStringLiteral(artifactProp.initializer)) {
        result.artifact = artifactProp.initializer.text;
      } else if (artifactProp.object) {
        const artifactProps = objectProperties(artifactProp.object, sourceFile);
        const simulator = lastProp(artifactProps, "simulator");
        if (simulator && !simulator.shorthand && simulator.initializer && ts.isStringLiteral(simulator.initializer)) {
          result.artifact = simulator.initializer.text;
        }
      }
    }
    return result;
  } catch (error) {
    return { found: false, error: configError(error) };
  }
}

export function analyzeLabConfig(config: string): LabConfigAnalysis {
  const sourceFile = parseConfigSource(config);
  const idConstant = moduleScopeIdConstant(sourceFile);
  const configObject = findConfigObject(sourceFile);
  const platforms: Record<string, LabConfigPlatformAnalysis> = {};
  for (const platform of labPlatformOrder) {
    platforms[platform] = analyzePlatform(sourceFile, config, configObject, platform, idConstant);
  }
  const analysis: LabConfigAnalysis = { platforms };
  if (idConstant !== undefined) analysis.idConstant = idConstant;
  return analysis;
}

function dedentLabBlock(raw: string): string {
  let text = raw.replace(/\r\n/g, "\n").replace(/^\n+/, "").replace(/[ \t\n]+$/, "");
  if (text === "") return "";
  const lines = text.split("\n");
  let firstNonSpace = 0;
  while (firstNonSpace < lines[0].length && (lines[0][firstNonSpace] === " " || lines[0][firstNonSpace] === "\t")) {
    firstNonSpace++;
  }
  const base = lines[0].slice(0, firstNonSpace);
  lines[0] = lines[0].slice(firstNonSpace);
  for (let index = 1; index < lines.length; index++) {
    if (base !== "" && lines[index].startsWith(base)) lines[index] = lines[index].slice(base.length);
    else if (lines[index].trim() === "") lines[index] = "";
  }
  return lines.join("\n");
}

function jsSingleQuoted(value: string): string {
  return value.replace(/\\/g, "\\\\").replace(/'/g, "\\'");
}

function parseFragment(block: string): { properties: LabProp[]; sourceFile: ts.SourceFile } {
  const wrapperPrefix = "const __vilox_fragment = {";
  const wrapped = wrapperPrefix + block + "\n};\n";
  const sourceFile = ts.createSourceFile("fragment.ts", wrapped, ts.ScriptTarget.Latest, true, ts.ScriptKind.TS);
  const parseDiagnostics = (sourceFile as ts.SourceFile & { parseDiagnostics?: ts.Diagnostic[] }).parseDiagnostics ?? [];
  if (parseDiagnostics.length > 0) {
    const diagnostic = parseDiagnostics[0];
    throw new Error(ts.flattenDiagnosticMessageText(diagnostic.messageText, "\n"));
  }
  const statement = sourceFile.statements[0];
  if (!statement || !ts.isVariableStatement(statement)) throw new Error("LAB_CONFIG_INVALID");
  const declaration = statement.declarationList.declarations[0];
  if (!declaration.initializer || !ts.isObjectLiteralExpression(declaration.initializer)) {
    throw new Error("LAB_CONFIG_INVALID");
  }
  const shift = (position: number) => position - wrapperPrefix.length;
  const shiftProp = (prop: LabProp): LabProp => ({
    ...prop,
    keyStart: shift(prop.keyStart),
    keyEnd: shift(prop.keyEnd),
    valueStart: shift(prop.valueStart),
    valueEnd: shift(prop.valueEnd),
  });
  const root = objectProperties(declaration.initializer, sourceFile).map(shiftProp);
  const statement0 = root[0];
  if (!statement0 || statement0.shorthand || !statement0.object) throw new Error("LAB_CONFIG_INVALID");
  const inner = objectProperties(statement0.object, sourceFile).map(shiftProp);
  return { properties: inner, sourceFile };
}

function normalizeLabPlatformBlock(raw: string, appId: string, useShorthand: boolean): string {
  const block = dedentLabBlock(raw);
  const { properties } = parseFragment(block);
  const idProp = lastProp(properties, "id");
  if (!idProp) throw new Error("LAB_CONFIG_INVALID");
  const replacement = `id: '${jsSingleQuoted(appId)}'`;
  let start = -1;
  let end = -1;
  if (idProp.shorthand) {
    if (useShorthand) return block;
    start = idProp.keyStart;
    end = idProp.keyEnd;
  } else {
    const value = block.slice(idProp.valueStart, idProp.valueEnd).trim();
    if (useShorthand && value === "id") return block;
    if (value === `'${jsSingleQuoted(appId)}'` || value === `"${jsSingleQuoted(appId)}"`) return block;
    start = idProp.keyStart;
    end = idProp.valueEnd;
  }
  return block.slice(0, start) + replacement + block.slice(end);
}

function fallbackLabPlatformBlock(platform: string, entry: { appId: string; artifact: string }, useShorthand: boolean): string {
  const idField = useShorthand ? "id" : `id: '${jsSingleQuoted(entry.appId)}'`;
  const artifact = jsSingleQuoted(entry.artifact);
  switch (platform) {
    case "android":
      return `android: { ${idField}, artifact: { simulator: '${artifact}' } }`;
    case "ios":
      return `ios: { ${idField}, artifact: { simulator: '${artifact}' } }`;
    case "harmony":
      return `harmony: {\n  ${idField},\n  abilityName: 'EntryAbility',\n  launchType: 'singleton',\n  artifact: { simulator: '${artifact}' },\n}`;
    default:
      return "";
  }
}

function canonicalLabPlatforms(entries: Record<string, { appId: string; artifact: string }>): string[] {
  return labPlatformOrder.filter((platform) => entries[platform] !== undefined);
}

function firstTokenKind(text: string): ts.SyntaxKind {
  const scanner = ts.createScanner(ts.ScriptTarget.Latest, true, ts.LanguageVariant.Standard, text);
  return scanner.scan();
}

function appendObjectProperties(
  src: string,
  objectCloseInclusive: number,
  properties: LabProp[],
  blocks: string[],
): string {
  if (blocks.length === 0) return src;
  let text = src;
  let objectClose = objectCloseInclusive;
  const lineStart = text.lastIndexOf("\n", objectClose - 1) + 1;
  const closingLine = text.slice(lineStart, objectClose);
  let closingIndent = "";
  if (/^[ \t]*$/.test(closingLine)) {
    closingIndent = closingLine;
  } else {
    let indentEnd = lineStart;
    while (indentEnd < text.length && (text[indentEnd] === " " || text[indentEnd] === "\t")) indentEnd++;
    closingIndent = text.slice(lineStart, indentEnd);
  }
  let propertyIndent = closingIndent + "  ";
  if (properties.length > 0) {
    const first = properties[0];
    const firstLineStart = text.lastIndexOf("\n", first.keyStart - 1) + 1;
    const candidate = text.slice(firstLineStart, first.keyStart);
    if (/^[ \t]*$/.test(candidate)) propertyIndent = candidate;
  }
  if (properties.length > 0) {
    const last = properties[properties.length - 1];
    const between = text.slice(last.valueEnd, objectClose);
    const token = firstTokenKind(between);
    if (token === ts.SyntaxKind.EndOfFileToken) {
      text = text.slice(0, last.valueEnd) + "," + text.slice(last.valueEnd);
      objectClose++;
    } else if (token !== ts.SyntaxKind.CommaToken) {
      throw new Error("LAB_CONFIG_INVALID");
    }
  }
  const rendered: string[] = [];
  for (const block of blocks) {
    const lines = dedentLabBlock(block).split("\n");
    lines.forEach((line, index) => {
      let renderedLine = propertyIndent + line;
      if (index === lines.length - 1) renderedLine += ",";
      rendered.push(renderedLine);
    });
  }
  const lastNewline = text.lastIndexOf("\n", objectClose - 1);
  if (lastNewline >= 0 && /^[ \t]*$/.test(text.slice(lastNewline + 1, objectClose))) {
    const insertPos = lastNewline + 1;
    const insertion = rendered.join("\n") + "\n";
    return text.slice(0, insertPos) + insertion + text.slice(insertPos);
  }
  const insertion = "\n" + rendered.join("\n") + "\n" + closingIndent;
  return text.slice(0, objectClose) + insertion + text.slice(objectClose);
}

function objectCloseIndex(object: ts.ObjectLiteralExpression): number {
  return object.end - 1;
}

function updateLabPlatformBlock(
  src: string,
  platform: string,
  entry: { appId: string; artifact: string },
  useShorthand: boolean,
): { text: string; changed: boolean } {
  const sourceFile = parseConfigSource(src);
  const configObject = findConfigObject(sourceFile);
  if (!configObject) return { text: src, changed: false };
  const appProp = lastProp(objectProperties(configObject, sourceFile), "app");
  if (!appProp) return { text: src, changed: false };
  if (appProp.shorthand || !appProp.object) throw new Error("app must be an object literal");
  const platformProp = lastProp(objectProperties(appProp.object, sourceFile), platform);
  if (!platformProp) return { text: src, changed: false };
  if (platformProp.shorthand || !platformProp.object) throw new Error("platform must be an object literal");

  let updated = src;
  let changed = false;
  const rawBlock = src.slice(platformProp.keyStart, platformProp.valueEnd);
  const normalized = normalizeLabPlatformBlock(rawBlock, entry.appId, useShorthand);
  if (normalized !== rawBlock) {
    updated = src.slice(0, platformProp.keyStart) + normalized + src.slice(platformProp.valueEnd);
    changed = true;
  }

  const reparsed = parseConfigSource(updated);
  const configObject2 = findConfigObject(reparsed);
  if (!configObject2) throw new Error("LAB_CONFIG_INVALID");
  const appProp2 = lastProp(objectProperties(configObject2, reparsed), "app");
  if (!appProp2 || appProp2.shorthand || !appProp2.object) throw new Error("platform must be an object literal");
  const platformProp2 = lastProp(objectProperties(appProp2.object, reparsed), platform);
  if (!platformProp2 || !platformProp2.object) throw new Error("platform must be an object literal");
  const platformProps = objectProperties(platformProp2.object, reparsed);
  const quotedArtifact = `'${jsSingleQuoted(entry.artifact)}'`;
  const artifactProp = lastProp(platformProps, "artifact");
  if (!artifactProp) {
    const next = appendObjectProperties(
      updated,
      objectCloseIndex(platformProp2.object),
      platformProps,
      [`artifact: { simulator: ${quotedArtifact} }`],
    );
    return { text: next, changed: true };
  }
  if (artifactProp.shorthand || !artifactProp.object) {
    let start = artifactProp.valueStart;
    let end = artifactProp.valueEnd;
    let replacement = `{ simulator: ${quotedArtifact} }`;
    if (artifactProp.shorthand) {
      start = artifactProp.keyStart;
      end = artifactProp.keyEnd;
      replacement = `artifact: { simulator: ${quotedArtifact} }`;
    }
    return { text: updated.slice(0, start) + replacement + updated.slice(end), changed: true };
  }
  const artifactProps = objectProperties(artifactProp.object, reparsed);
  const simulatorProp = lastProp(artifactProps, "simulator");
  if (!simulatorProp) {
    const next = appendObjectProperties(
      updated,
      objectCloseIndex(artifactProp.object),
      artifactProps,
      [`simulator: ${quotedArtifact}`],
    );
    return { text: next, changed: true };
  }
  if (!simulatorProp.shorthand && simulatorProp.initializer && ts.isStringLiteral(simulatorProp.initializer) &&
    simulatorProp.initializer.text === entry.artifact) {
    return { text: updated, changed };
  }
  const replacement = simulatorProp.shorthand ? `simulator: ${quotedArtifact}` : quotedArtifact;
  const start = simulatorProp.shorthand ? simulatorProp.keyStart : simulatorProp.valueStart;
  const end = simulatorProp.shorthand ? simulatorProp.keyEnd : simulatorProp.valueEnd;
  return { text: updated.slice(0, start) + replacement + updated.slice(end), changed: true };
}

function renderLabConfig(
  entries: Record<string, { appId: string; artifact: string }>,
  blocks: Record<string, string | undefined>,
): string {
  const platforms = canonicalLabPlatforms(entries);
  const sharedId = entries[platforms[0]].appId;
  let output = "import { defineConfig } from '@vilox/test';\n\n";
  output += `const id = '${jsSingleQuoted(sharedId)}';\n\n`;
  output += "export default defineConfig({\n  app: {\n";
  for (const platform of platforms) {
    const entry = entries[platform];
    let raw = blocks[platform] ?? "";
    if (raw.trim() === "") raw = fallbackLabPlatformBlock(platform, entry, entry.appId === sharedId);
    const block = normalizeLabPlatformBlock(raw, entry.appId, entry.appId === sharedId);
    const lines = block.split("\n");
    lines.forEach((line, index) => {
      if (line !== "") output += "    " + line;
      if (index === lines.length - 1) output += ",";
      output += "\n";
    });
  }
  output += "  },\n});\n";
  return output;
}

function mergeLabConfigInput(input: LabMergeInput): { config: string; changed: boolean } {
  const existing = input.config ?? "";
  const entries = input.entries ?? {};
  const prepared = input.prepared ?? [];
  if (prepared.length === 0) return { config: existing, changed: false };
  const blocks: Record<string, string | undefined> = {};
  for (const item of prepared) blocks[item.platform] = item.block;
  if (existing.trim() === "") {
    return { config: renderLabConfig(entries, blocks), changed: true };
  }
  let updated = existing;
  let changed = false;
  for (const item of prepared) {
    const soft = parseConfigSourceSoft(updated);
    const useShorthand = soft !== undefined && moduleScopeIdConstant(soft) === item.appId;
    const result = updateLabPlatformBlock(updated, item.platform, item, useShorthand);
    updated = result.text;
    changed = changed || result.changed;
  }
  const sourceFile = parseConfigSource(updated);
  const configObject = findConfigObject(sourceFile);
  if (!configObject) throw new Error("LAB_CONFIG_INVALID");
  const outerProps = objectProperties(configObject, sourceFile);
  const appProp = lastProp(outerProps, "app");
  if (!appProp) {
    let appText = "app: {\n";
    for (const platform of canonicalLabPlatforms(entries)) {
      const entry = entries[platform];
      let raw = blocks[platform] ?? "";
      if (raw.trim() === "") raw = fallbackLabPlatformBlock(platform, entry, false);
      const normalized = normalizeLabPlatformBlock(raw, entry.appId, false);
      const lines = normalized.split("\n");
      lines.forEach((line, index) => {
        appText += "  " + line;
        if (index === lines.length - 1) appText += ",";
        appText += "\n";
      });
    }
    appText += "}";
    return {
      config: appendObjectProperties(updated, objectCloseIndex(configObject), outerProps, [appText]),
      changed: true,
    };
  }
  if (appProp.shorthand || !appProp.object) throw new Error("app must be an object literal");
  const appProps = objectProperties(appProp.object, sourceFile);
  const present = new Set(appProps.map((prop) => prop.key));
  const missing = prepared.filter((item) => !present.has(item.platform));
  if (missing.length === 0) return { config: updated, changed };
  const blocksToInsert = missing.map((item) => {
    let raw = item.block ?? "";
    if (raw.trim() === "") raw = fallbackLabPlatformBlock(item.platform, item, false);
    const soft = parseConfigSourceSoft(updated);
    const useShorthand = soft !== undefined && moduleScopeIdConstant(soft) === item.appId;
    return normalizeLabPlatformBlock(raw, item.appId, useShorthand);
  });
  return {
    config: appendObjectProperties(updated, objectCloseIndex(appProp.object), appProps, blocksToInsert),
    changed: true,
  };
}

export function runLabConfigCommand(): void {
  const input = JSON.parse(readFileSync(0, "utf8")) as LabMergeInput;
  let output: unknown;
  try {
    if (input.mode === "analyze") {
      output = { result: analyzeLabConfig(input.config ?? "") };
    } else if (input.mode === "merge") {
      output = { result: mergeLabConfigInput(input) };
    } else {
      output = { error: "LAB_CONFIG_MODE_INVALID" };
    }
  } catch (error) {
    output = { error: configError(error) };
  }
  console.log(JSON.stringify(output));
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  const file = process.argv[2];
  if (file === "lab-config") {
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
