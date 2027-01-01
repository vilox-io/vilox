import { readFileSync, realpathSync } from "node:fs";
import { dirname, resolve, relative, sep } from "node:path";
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
  usesVision?: boolean;
  editable: boolean;
  steps: OutlineStep[];
  bodyStart: number;
  bodyEnd: number;
  statements: { start: number; end: number }[];
  bindings: ContextBindings;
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

type ContextBindings = Partial<Record<"ui" | "app" | "agent", string>>;

function contextBindings(parameter?: ts.ParameterDeclaration): ContextBindings {
  if (!parameter || parameter.dotDotDotToken) return {};
  const { name } = parameter;
  if (ts.isIdentifier(name)) {
    const id = name.getText();
    return { ui: id + ".ui", app: id + ".app", agent: id + ".agent" };
  }
  const bindings: ContextBindings = {};
  if (ts.isObjectBindingPattern(name)) {
    for (const field of name.elements) {
      if (field.dotDotDotToken || !ts.isIdentifier(field.name)) continue;
      const key = propertyName(field.propertyName ?? field.name);
      if (key === "ui" || key === "app" || key === "agent") bindings[key] = field.name.getText();
    }
  }
  return bindings;
}

function selector(node: ts.Expression | undefined, bindings: ContextBindings): Record<string, unknown> | undefined {
  if (!node) return undefined;
  if (ts.isObjectLiteralExpression(node)) return objectLiteral(node);
  if (!ts.isCallExpression(node)) return undefined;
  const method = ts.isPropertyAccessExpression(node.expression)
    ? node.expression.name.text
    : "";
  const receiver = ts.isPropertyAccessExpression(node.expression)
    ? node.expression.expression
    : undefined;
  const base = receiver && (receiver.getText() === bindings.ui || receiver.getText() === bindings.app);
  const chained = (own: Record<string, unknown>) => {
    if (base) return own;
    const ancestor = selector(receiver, bindings);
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

// Only SDK bindings describe executable Vilox steps. A same-named local
// helper can have a compatible signature while performing no assertion.
function authorImport(node: ts.Expression, name: string, checker: ts.TypeChecker): boolean {
  if (!ts.isIdentifier(node) || node.text !== name) return false;
  const declaration = checker.getSymbolAtLocation(node)?.declarations?.[0];
  if (!declaration || !ts.isImportSpecifier(declaration)) return false;
  const source = declaration.parent.parent.parent.moduleSpecifier;
  return (declaration.propertyName ?? declaration.name).text === name &&
    ts.isStringLiteral(source) && source.text === "@vilox/test";
}

function assertion(call: ts.CallExpression, bindings: ContextBindings, checker: ts.TypeChecker): CallShape | undefined {
  let outer: ts.CallExpression;
  let matcher = "";
  let negated = false;
  if (ts.isPropertyAccessExpression(call.expression)) {
    matcher = call.expression.name.text;
    let expectCall = call.expression.expression;
    if (ts.isPropertyAccessExpression(expectCall) && expectCall.name.text === "not") {
      negated = true;
      expectCall = expectCall.expression;
    }
    if (!ts.isCallExpression(expectCall)) return undefined;
    outer = expectCall;
  } else if (ts.isCallExpression(call.expression)) {
    outer = call.expression;
    matcher = "toBeVisible";
  } else {
    return undefined;
  }
  if (!authorImport(outer.expression, "expect", checker)) return undefined;
  const subject = outer.arguments[0];
  const read = subject && ts.isAwaitExpression(subject) ? subject.expression : undefined;
  const input = read && ts.isCallExpression(read) && ts.isPropertyAccessExpression(read.expression)
    && read.expression.name.text === "inputValue" && read.arguments.length === 0
    ? read.expression.expression : undefined;
  const selected = selector(input ?? subject, bindings);
  const obligation = literal(outer.arguments[1]);
  if (!selected || typeof obligation !== "string") return undefined;
  if (input && matcher !== "toEqual") return undefined;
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
      // The optional second argument overrides expect's obligation at run time.
      if (call.arguments.length !== 1 || literal(call.arguments[0]) === undefined) return undefined;
      params.condition = input ? "inputValue" : "value";
      params.expected = literal(call.arguments[0]);
      break;
    default:
      return undefined;
  }
  return { operation: "assert", target: targetOf(selected), params };
}

function targetOf(selected: Record<string, unknown> | undefined): string {
  if (!selected) return "";
  for (const key of ["id", "label", "text", "placeholder", "role", "nodeId"]) {
    const value = selected[key];
    if (typeof value === "string" && value) return value;
  }
  return JSON.stringify(selected);
}

function stepOf(node: ts.ExpressionStatement, sourceFile: ts.SourceFile, bindings: ContextBindings, checker: ts.TypeChecker): OutlineStep {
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
  const check = assertion(call, bindings, checker);
  if (check)
    return { index: 0, ...check, source };
  if (!ts.isPropertyAccessExpression(call.expression)) return raw();
  const last = call.expression.name.text;
  const receiver = call.expression.expression;
  const direct = receiver.getText() === bindings.ui;
  if (last === "check" && receiver.getText() === bindings.agent && call.arguments.length === 2) {
    const expectation = literal(call.arguments[0]);
    const obligationId = literal(call.arguments[1]);
    if (typeof expectation !== "string" || typeof obligationId !== "string") return raw();
    return { index: 0, operation: "agent.check", target: "", params: { expectation, obligationId }, source };
  }
  if (last === "click" || last === "tap") {
    const found = selector(direct ? call.arguments[0] : receiver, bindings);
    if (!found) return raw();
    const options = objectLiteral(call.arguments[direct ? 1 : 0]);
    const params = { ...options, selector: found };
    return { index: 0, operation: "tap", target: targetOf(found), params, source };
  }
  if (last === "longPress") {
    const found = selector(receiver, bindings);
    if (!found) return raw();
    const options = objectLiteral(call.arguments[0]);
    const params = { ...options, selector: found };
    return { index: 0, operation: "longPress", target: targetOf(found), params, source };
  }
  if (last === "type" || last === "fill") {
    const found = selector(direct ? call.arguments[0] : receiver, bindings);
    const text = literal(call.arguments[direct ? 1 : 0]);
    const options = objectLiteral(call.arguments[direct ? 2 : 1]);
    if (!found || typeof text !== "string") return raw();
    const params = {
      ...options,
      selector: found,
      text,
      replace: options?.replace ?? last === "fill",
    };
    return { index: 0, operation: "type", target: targetOf(found), params, source };
  }
  if (last === "key" && direct) {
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
    const found = selector(receiver, bindings);
    const direction = literal(call.arguments[0]);
    const options = objectLiteral(call.arguments[1]);
    if (!found || typeof direction !== "string" || (call.arguments.length > 1 && !options)) return raw();
    const params = { ...options, selector: found, direction };
    return { index: 0, operation: "scroll", target: targetOf(found), params, source };
  }
  if (last === "swipe" && direct) {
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
  if ((last === "launch" || last === "terminate") && receiver.getText() === bindings.app) {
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

function registeredTests(sourceFile: ts.SourceFile, checker: ts.TypeChecker): ts.CallExpression[] {
  const found: ts.CallExpression[] = [];
  for (const statement of sourceFile.statements) {
    if (!ts.isExpressionStatement(statement)) continue;
    const expression = statement.expression;
    if (ts.isCallExpression(expression) && authorImport(expression.expression, "test", checker))
      found.push(expression);
  }
  return found;
}

function caseProgram(files: string[], override?: {fileName: string; source: string}, structureOnly = false) {
  const options: ts.CompilerOptions = {
    target: ts.ScriptTarget.ES2023,
    module: ts.ModuleKind.ESNext,
    moduleResolution: ts.ModuleResolutionKind.Bundler,
    noEmit: true,
    skipLibCheck: true,
    strict: true,
    baseUrl: dirname(fileURLToPath(import.meta.url)),
    paths: { "@vilox/test": ["./index.d.ts"] },
    // The editor only needs local bindings to distinguish SDK imports from
    // shadowed helpers. Checking and recording still resolve all dependencies.
    ...(structureOnly && { noLib: true, noResolve: true, types: [] }),
  };
  const host = ts.createCompilerHost(options, true);
  // Type-check the same snapshot as the AST, including edits not yet on disk.
  const read = host.readFile;
  if (override) host.readFile = name => resolve(name) === override.fileName ? override.source : read(name);
  const roots = structureOnly ? files : [...files, fileURLToPath(import.meta.resolve("@types/node/index.d.ts"))];
  return ts.createProgram(roots, options, host);
}

function diagnostics(program: ts.Program, sourceFile: ts.SourceFile): OutlineDiagnostic[] {
  const values = [
    ...program.getSyntacticDiagnostics(sourceFile),
    ...program.getSemanticDiagnostics(sourceFile),
  ];
  return values.map((diagnostic) => {
    const line = diagnostic.file && diagnostic.start !== undefined
      ? diagnostic.file.getLineAndCharacterOfPosition(diagnostic.start).line + 1
      : 1;
    return { line, message: ts.flattenDiagnosticMessageText(diagnostic.messageText, "\n") };
  });
}

export function outlineSource(source: string, fileName = "case.vilox.ts"): OutlineDocument {
  return describeSource(source, fileName, false);
}

function describeSource(source: string, file: string, structureOnly: boolean): OutlineDocument {
  const fileName = resolve(file);
  const program = caseProgram([fileName], {fileName, source}, structureOnly);
  const sourceFile = program.getSourceFile(fileName);
  if (!sourceFile) throw new Error("CASE_SOURCE_UNAVAILABLE");
  const errors = structureOnly ? [] : diagnostics(program, sourceFile);
  const checker = program.getTypeChecker();
  const tests = registeredTests(sourceFile, checker);
  const test = tests[0];
  const title = test ? String(literal(test.arguments[0]) ?? "") : "";
  const options = objectLiteral(test?.arguments[1]);
  const arg = test?.arguments.at(-1);
  const callback = arg && (ts.isArrowFunction(arg) || ts.isFunctionExpression(arg)) ? arg : undefined;
  const body = callback && ts.isBlock(callback.body) ? callback.body : undefined;
  // TypeScript's explicit `this` parameter is erased before the callback runs.
  const parameter = callback?.parameters.find(item => !ts.isIdentifier(item.name) || item.name.text !== "this");
  const bindings = contextBindings(parameter);
  let editable = tests.length === 1 && !!body;
  const steps: OutlineStep[] = [];
  if (body) {
    for (const statement of body.statements) {
      if (!ts.isExpressionStatement(statement) || !ts.isAwaitExpression(statement.expression) || !ts.isCallExpression(statement.expression.expression)) {
        editable = false;
        steps.length = 0;
        break;
      }
      steps.push(stepOf(statement, sourceFile, bindings, checker));
    }
  }
  const usesVision = body?.statements.some(statement => {
    if (!ts.isExpressionStatement(statement) || !ts.isAwaitExpression(statement.expression)) return false;
    const call = statement.expression.expression;
    if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return false;
    const receiver = call.expression.expression.getText(sourceFile);
    return (receiver === bindings.agent && call.expression.name.text === "check") ||
      (receiver === bindings.ui && call.expression.name.text === "ground");
  });
  // Only a fully understood linear test can rule out model calls. Helpers,
  // hooks and dynamic steps may use the model outside this outline.
  const knownSteps = editable && steps.every(step => step.operation !== "raw") &&
    sourceFile.statements.every(statement => statement === test.parent ||
      (ts.isImportDeclaration(statement) && propertyName(statement.moduleSpecifier) === "@vilox/test"));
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
  // TypeScript offsets count UTF-16 units. Go slices the original UTF-8 bytes.
  // Keep an inline comment with its statement when inserting the next line.
  let position = 0;
  let bytes = 0;
  function byteOffset(next: number) {
    bytes += Buffer.byteLength(source.slice(position, next));
    position = next;
    return bytes;
  }
  const statements = editable && body ? body.statements.map(statement => ({
    start: byteOffset(statement.getStart(sourceFile)),
    end: byteOffset(ts.getTrailingCommentRanges(source, statement.end)?.at(-1)?.end ?? statement.end),
  })) : [];
  return {
    title,
    usesVision: usesVision || knownSteps ? Boolean(usesVision) : undefined,
    platforms: stringOptions(options?.platforms),
    editable,
    steps,
    statements,
    bindings,
    bodyStart: body
      ? Buffer.byteLength(source.slice(0, body.getStart(sourceFile) + 1), "utf8")
      : -1,
    bodyEnd: body ? Buffer.byteLength(source.slice(0, body.end - 1), "utf8") : -1,
    indent,
    errors,
  };
}

export function outlineFile(file: string): OutlineDocument {
  const absolute = resolve(file);
  return outlineSource(readFileSync(absolute, "utf8"), absolute);
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  const file = process.argv[2];
  if (file === "--check-entries") {
    const input: {root: string; files: string[]} = JSON.parse(readFileSync(0, "utf8"));
    const root = realpathSync(input.root);
    const files = input.files.map(file => {
      const full = realpathSync(resolve(root, file));
      const rel = relative(root, full);
      if (rel === ".." || rel.startsWith(".." + sep)) throw new Error("Source escapes author workspace");
      return full;
    });
    const program = caseProgram(files);
    const checker = program.getTypeChecker();
    const examined = new Map<string, OutlineDiagnostic | null>();
    const issues = files.map(file => {
      const sources = new Set([program.getSourceFile(file)!]);
      for (const source of sources) {
        if (!examined.has(source.fileName)) {
          examined.set(source.fileName, diagnostics(program, source)[0] ?? null);
        }
        const error = examined.get(source.fileName);
        if (error) {
          if (source.fileName === file) return error;
          return { line: 1, message: `${relative(root, source.fileName)}:${error.line} · ${error.message}` };
        }
        for (const statement of source.statements) {
          if (!ts.isImportDeclaration(statement) && !ts.isExportDeclaration(statement)) continue;
          const spec = statement.moduleSpecifier;
          if (!spec || !ts.isStringLiteralLike(spec) || !spec.text.startsWith(".")) continue;
          const imported = checker.getSymbolAtLocation(spec)?.declarations?.find(ts.isSourceFile);
          if (imported && !imported.isDeclarationFile && !imported.fileName.endsWith(".json")) sources.add(imported);
        }
      }
      return null;
    });
    console.log(JSON.stringify(issues));
  } else if (file === "lab-config") {
    const { runLabConfigCommand } = await import("./lab-config.js");
    runLabConfigCommand();
  } else if (!file) {
    console.log(JSON.stringify({ error: "OUTLINE_FILE_REQUIRED" }));
    process.exitCode = 2;
  } else {
    try {
      const outline = process.argv[3] === "--stdin"
        ? describeSource(readFileSync(0, "utf8"), file, process.argv[4] === "--structure")
        : outlineFile(file);
      console.log(JSON.stringify(outline));
    } catch (error) {
      console.log(JSON.stringify({ error: "OUTLINE_FAILED", detail: error instanceof Error ? error.message : String(error) }));
      process.exitCode = 65;
    }
  }
}
