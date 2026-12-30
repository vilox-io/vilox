import { types } from "node:util";
import ts from "typescript";
import type { Registration } from "./runtime.js";
import type { AuthoredSource } from "./replay-inputs.js";
import type { CaseVisualCheck, CapabilityRequirement } from "./generated/protocol.js";

export type VisualSite = CaseVisualCheck | CapabilityRequirement;

type Platform = NonNullable<CapabilityRequirement["platform"]>;
type CallbackSite = {
  expression: ts.Expression | ts.FunctionDeclaration | ts.MethodDeclaration;
  definition: boolean;
  property?: string;
  bindings: ts.Declaration[];
};
type Callback = { site: CallbackSite; args: unknown[] };
export type CallbackSources = WeakMap<object, Callback>;
type ExportBinding =
  | { local: ts.Expression | ts.FunctionDeclaration }
  | { module: string; name?: string };

export interface VisualCheckScan extends AuthoredSource {
  source: string;
  callbacks: CallbackSite[];
  exports: Map<string, ExportBinding>;
  exportStars: string[];
}

const PLATFORM_KEYS = ["android", "ios", "harmony"] as const;
function isPlatform(value: string): value is typeof PLATFORM_KEYS[number] {
  return PLATFORM_KEYS.some(key => key === value);
}

function propertyName(node: ts.PropertyName | ts.Expression): string {
  if (ts.isIdentifier(node)) return node.text;
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) return node.text;
  if (ts.isComputedPropertyName(node) && ts.isStringLiteralLike(node.expression)) return node.expression.text;
  return "";
}

function accessedProperty(node: ts.PropertyAccessExpression | ts.ElementAccessExpression): string {
  if (ts.isPropertyAccessExpression(node)) return propertyName(node.name);
  return ts.isStringLiteralLike(node.argumentExpression) ? node.argumentExpression.text : "";
}

function isFunctionLike(node: ts.Node): node is ts.ArrowFunction | ts.FunctionExpression {
  return ts.isArrowFunction(node) || ts.isFunctionExpression(node);
}

function unwrap(expr: ts.Expression): ts.Expression {
  while (
    ts.isParenthesizedExpression(expr) ||
    ts.isAsExpression(expr) ||
    ts.isNonNullExpression(expr) ||
    ts.isSatisfiesExpression(expr) ||
    ts.isTypeAssertionExpression(expr)
  ) {
    expr = expr.expression;
  }
  return expr;
}

function isConstVariable(decl: ts.VariableDeclaration): boolean {
  return !!(decl.parent.flags & ts.NodeFlags.Const);
}

function declarationOf(node: ts.Node, checker: ts.TypeChecker): ts.Declaration | undefined {
  const parent = node.parent;
  if (ts.isExportSpecifier(parent) && !parent.parent.parent.moduleSpecifier) {
    const target = checker.getExportSpecifierLocalTargetSymbol(parent);
    return target?.valueDeclaration ?? target?.declarations?.[0];
  }
  const symbol = ts.isShorthandPropertyAssignment(parent) && parent.name === node
    ? checker.getShorthandAssignmentValueSymbol(parent)
    : checker.getSymbolAtLocation(node);
  return symbol?.valueDeclaration ?? symbol?.declarations?.[0];
}

function literalString(
  node: ts.Expression | undefined,
  checker?: ts.TypeChecker,
  seen = new Set<ts.Node>(),
): string | undefined {
  if (!node) return undefined;
  node = unwrap(node);
  if (ts.isStringLiteralLike(node)) return node.text;
  if (ts.isTemplateExpression(node)) {
    let value = node.head.text;
    for (const span of node.templateSpans) {
      const part = literalString(span.expression, checker, new Set(seen));
      if (part === undefined) return undefined;
      value += part + span.literal.text;
    }
    return value;
  }
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    const left = literalString(node.left, checker, new Set(seen));
    const right = literalString(node.right, checker, new Set(seen));
    if (left !== undefined && right !== undefined) return left + right;
  }
  if (checker && ts.isIdentifier(node)) {
    const decl = declarationOf(node, checker);
    if (decl && ts.isVariableDeclaration(decl) && isConstVariable(decl) && decl.initializer && !seen.has(decl)) {
      seen.add(decl);
      return literalString(decl.initializer, checker, seen);
    }
  }
  return undefined;
}

function literalBoolean(
  node: ts.Expression | undefined,
  checker?: ts.TypeChecker,
  seen = new Set<ts.Node>(),
): boolean | undefined {
  if (!node) return undefined;
  node = unwrap(node);
  if (node.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (node.kind === ts.SyntaxKind.FalseKeyword) return false;
  if (checker && ts.isIdentifier(node)) {
    const decl = declarationOf(node, checker);
    if (decl && ts.isVariableDeclaration(decl) && isConstVariable(decl) && decl.initializer && !seen.has(decl)) {
      seen.add(decl);
      return literalBoolean(decl.initializer, checker, seen);
    }
  }
  return undefined;
}

function resolveObject(
  node: ts.Expression | undefined,
  checker?: ts.TypeChecker,
  seen = new Set<ts.Node>(),
): ts.ObjectLiteralExpression | undefined {
  if (!node) return undefined;
  node = unwrap(node);
  if (ts.isObjectLiteralExpression(node)) return node;
  if (checker && ts.isIdentifier(node)) {
    const decl = declarationOf(node, checker);
    if (decl && ts.isVariableDeclaration(decl) && isConstVariable(decl) && decl.initializer && !seen.has(decl)) {
      seen.add(decl);
      return resolveObject(decl.initializer, checker, seen);
    }
  }
  return undefined;
}

function propertyValue(property: ts.ObjectLiteralElementLike): ts.Expression | undefined {
  if (ts.isPropertyAssignment(property)) return property.initializer;
  if (ts.isShorthandPropertyAssignment(property)) return property.name;
  return undefined;
}

function literalEntries(
  object: ts.ObjectLiteralExpression,
  checker?: ts.TypeChecker,
  seen = new Set<ts.Node>(),
): { key: string; value: ts.Expression }[] | undefined {
  const entries: { key: string; value: ts.Expression }[] = [];
  for (const property of object.properties) {
    if (ts.isSpreadAssignment(property)) {
      const nestedSeen = new Set(seen);
      const spread = checker ? resolveObject(property.expression, checker, nestedSeen) : undefined;
      if (!spread) return undefined;
      const nested = literalEntries(spread, checker, nestedSeen);
      if (!nested) return undefined;
      entries.push(...nested);
      continue;
    }
    const value = propertyValue(property);
    if (!value) return undefined;
    entries.push({ key: propertyName(property.name), value });
  }
  return entries;
}

function literalProperty(
  object: ts.ObjectLiteralExpression,
  key: string,
  checker?: ts.TypeChecker,
  seen = new Set<ts.Node>(),
): ts.Expression | undefined {
  let result: ts.Expression | undefined;
  for (const property of object.properties) {
    if (ts.isSpreadAssignment(property)) {
      const nestedSeen = new Set(seen);
      const spread = checker ? resolveObject(property.expression, checker, nestedSeen) : undefined;
      if (!spread) result = undefined;
      else {
        const value = literalProperty(spread, key, checker, nestedSeen);
        if (value !== undefined) result = value;
      }
      continue;
    }
    if (propertyName(property.name) !== key) continue;
    result = propertyValue(property);
  }
  return result;
}

type SdkReference =
  | { kind: "namespace" }
  | { kind: "export"; name: string }
  | { kind: "test"; method: "each" | "beforeEach" | "afterEach" };

function selectSdkProperty(base: SdkReference | undefined, property: string): SdkReference | undefined {
  if (!property) return;
  if (base?.kind === "namespace") return { kind: "export", name: property };
  if (base?.kind === "export" && base.name === "test"
      && (property === "each" || property === "beforeEach" || property === "afterEach")) {
    return { kind: "test", method: property };
  }
  return;
}

function sdkReference(
  expr: ts.Expression,
  checker: ts.TypeChecker,
  seen = new Set<ts.Node>(),
): SdkReference | undefined {
  const node = unwrap(expr);
  if (ts.isIdentifier(node)) {
    const decl = declarationOf(node, checker);
    if (!decl || seen.has(decl)) return;
    seen.add(decl);
    if (ts.isImportSpecifier(decl)) {
      const module = decl.parent.parent.parent.moduleSpecifier;
      return ts.isStringLiteralLike(module) && module.text === "@vilox/test"
        ? { kind: "export", name: (decl.propertyName ?? decl.name).text }
        : undefined;
    }
    if (ts.isNamespaceImport(decl)) {
      const module = decl.parent.parent.moduleSpecifier;
      return ts.isStringLiteralLike(module) && module.text === "@vilox/test"
        ? { kind: "namespace" }
        : undefined;
    }
    if (ts.isVariableDeclaration(decl) && isConstVariable(decl) && decl.initializer) {
      return sdkReference(decl.initializer, checker, seen);
    }
    if (ts.isBindingElement(decl)) {
      const property = decl.propertyName
        ? propertyName(decl.propertyName)
        : ts.isIdentifier(decl.name) ? decl.name.text : "";
      const owner = decl.parent.parent;
      if (!property || !ts.isVariableDeclaration(owner) || !isConstVariable(owner) || !owner.initializer) return;
      const base = sdkReference(owner.initializer, checker, seen);
      return selectSdkProperty(base, property);
    }
    return;
  }
  if (ts.isPropertyAccessExpression(node)) {
    const base = sdkReference(node.expression, checker, seen);
    const property = propertyName(node.name);
    return selectSdkProperty(base, property);
  }
  if (ts.isElementAccessExpression(node) && node.argumentExpression) {
    const base = sdkReference(node.expression, checker, seen);
    const property = accessedProperty(node);
    return selectSdkProperty(base, property);
  }
  return;
}

interface CheckDraft {
  obligationId?: string;
  reference?: string;
  platformOnly?: boolean;
  requireExisting?: boolean;
  dynamic: boolean;
  line: number;
}

// Read agent.check arguments. Any computed expectation, id or option keeps the
// entry dynamic; only literal fields are recorded.
function agentCheckDraft(call: ts.CallExpression, line: number, checker: ts.TypeChecker): CheckDraft {
  const draft: CheckDraft = { dynamic: false, line };
  draft.obligationId = literalString(call.arguments[1], checker);
  if (literalString(call.arguments[0], checker) === undefined || draft.obligationId === undefined) draft.dynamic = true;
  const options = call.arguments[2];
  if (options !== undefined) {
    const object = resolveObject(options, checker);
    const entries = object && literalEntries(object, checker);
    if (!entries) {
      draft.dynamic = true;
    } else {
      for (const { key, value } of entries) {
        if (key === "reference") {
          const reference = literalString(value, checker);
          if (reference === undefined) draft.dynamic = true;
          else draft.reference = reference;
        } else if (key === "referenceScope") {
          const scope = literalString(value, checker);
          if (scope === "platform") draft.platformOnly = true;
          else if (scope === undefined) draft.dynamic = true;
        } else if (key === "requireExisting") {
          const existing = literalBoolean(value, checker);
          if (existing === undefined) draft.dynamic = true;
          else draft.requireExisting = existing;
        } else if (key !== "observations" && key !== "observationId") {
          draft.dynamic = true;
        }
      }
    }
  }
  if (call.arguments.length > 3) draft.dynamic = true;
  return draft;
}

// op("agent.check", params) bypasses the Agent wrapper; obligationId sits
// inside the params object.
function rawCheckDraft(call: ts.CallExpression, line: number, checker: ts.TypeChecker): CheckDraft {
  const draft: CheckDraft = { dynamic: true, line };
  const params = resolveObject(call.arguments[1], checker);
  if (params) {
    draft.obligationId = literalString(literalProperty(params, "obligationId", checker), checker);
    const reference = literalString(literalProperty(params, "reference", checker), checker);
    if (reference !== undefined) draft.reference = reference;
    if (literalString(literalProperty(params, "referenceScope", checker), checker) === "platform") draft.platformOnly = true;
    const existing = literalBoolean(literalProperty(params, "requireExisting", checker), checker);
    if (existing !== undefined) draft.requireExisting = existing;
  }
  return draft;
}

// The same registration expression may run repeatedly under different
// forEach parameters. Keep the lexical inputs of each closure in memory only.
function enclosingBindings(node: ts.Node, checker: ts.TypeChecker) {
  const bindings: ts.Declaration[] = [];
  const names: string[] = [];
  function add(name: ts.BindingName) {
    if (!ts.isIdentifier(name)) {
      for (const element of name.elements) if (ts.isBindingElement(element)) add(element.name);
      return;
    }
    const decl = checker.resolveName(name.text, node.parent, ts.SymbolFlags.Value, false)?.valueDeclaration;
    if (decl === name.parent) {
      bindings.push(decl);
      names.push(name.text);
    }
  }
  for (let child = node, parent = child.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isFunctionLike(parent) && "body" in parent && child === parent.body) {
      for (const parameter of parent.parameters) add(parameter.name);
    } else if ((ts.isForOfStatement(parent) || ts.isForInStatement(parent)) &&
        child === parent.statement && ts.isVariableDeclarationList(parent.initializer)) {
      for (const decl of parent.initializer.declarations) add(decl.name);
    }
  }
  return { bindings, names };
}

// Bind source to the function object passed to the author API. This covers
// registration helpers and test.each without executing a callback or matching
// titles. During an attempt the registration hook is absent.
export function scanVisualChecks(source: AuthoredSource, runtime: string): VisualCheckScan {
  const { tree, checker } = source;
  const scan: VisualCheckScan = { ...source, source: "", callbacks: [], exports: new Map(), exportStars: [] };
  const edits: { at: number; text: string }[] = [];
  function marker(expression: CallbackSite["expression"], property?: string) {
    const { bindings, names } = enclosingBindings(expression, checker);
    const index = scan.callbacks.push({ expression, bindings, property, definition: ts.isFunctionLike(expression) }) - 1;
    return runtime + ".collectCallback?.(" + [JSON.stringify(tree.fileName), index, ...names].join(",") + ")";
  }

  function visit(node: ts.Node) {
    // A method or anonymous default export can have no local identifier.
    // Direct registrations expose the callback expression itself. Nothing
    // inside a registered body needs instrumentation during an attempt.
    if (ts.isCallExpression(node)) {
      const callee = unwrap(node.expression);
      const ref = sdkReference(ts.isCallExpression(callee) ? callee.expression : callee, checker);
      const method = ref?.kind === "test" ? ref.method : ref?.kind === "export" ? ref.name : "";
      const callback = method === "test" || (method === "each" && ts.isCallExpression(callee))
        ? node.arguments[2]
        : method === "beforeEach" || method === "afterEach" ? node.arguments[0] : undefined;
      if (callback && !ts.isSpreadElement(callback)) {
        wrap(callback);
        if (!isFunctionLike(unwrap(callback))) ts.forEachChild(callback, visit);
        return;
      }
    }
    if (ts.isFunctionDeclaration(node) && node.name && node.body && (ts.isBlock(node.parent) || ts.isSourceFile(node.parent))) {
      edits.push({ at: node.end, text: ";" + marker(node) + "(" + node.name.text + ");" });
    }
    if (isFunctionLike(node) || ts.isMethodDeclaration(node)) {
      const decl = node.parent;
      const property = ts.isMethodDeclaration(node) ? node : ts.isPropertyAssignment(decl) ? decl : undefined;
      const key = property && (ts.isComputedPropertyName(property.name)
        ? literalString(property.name.expression, checker) : propertyName(property.name));
      const prototypeSetter = key === "__proto__" && ts.isPropertyAssignment(decl) && !ts.isComputedPropertyName(decl.name);
      if (property && key && !prototypeSetter && ts.isObjectLiteralExpression(property.parent)) {
        const owner = property.parent;
        const canReplace = owner.properties.some(next => next.pos >= property.end &&
          (ts.isSpreadAssignment(next) || ts.isComputedPropertyName(next.name) || propertyName(next.name) === key));
        if (!canReplace) {
          wrap(owner, marker(node, key));
        } else if (ts.isMethodDeclaration(node) && usesSuper(node)) {
          // Keep the method's home object. Only record a reference to its
          // final member, without claiming the definition of an override.
          wrap(owner, marker(owner, key));
        } else {
          // Observe this definition before later properties can overwrite it.
          // A single-member literal keeps the function's inferred name.
          edits.push({ at: property.getStart(tree), text: "...(" + marker(node, key) + " ?? (fn => fn))({" });
          ts.forEachChild(node, visit);
          edits.push({ at: property.end, text: "})" });
          return;
        }
      } else if (ts.isVariableDeclaration(decl) && ts.isIdentifier(decl.name) && ts.isVariableStatement(decl.parent.parent)
          && (ts.isBlock(decl.parent.parent.parent) || ts.isSourceFile(decl.parent.parent.parent))) {
        // Preserve inferred names and close nested arrows before the marker.
        ts.forEachChild(node, visit);
        edits.push({ at: decl.parent.parent.end, text: ";" + marker(node) + "(" + decl.name.text + ");" });
        return;
      } else if (isFunctionLike(node)) {
        wrap(node);
      }
    }
    ts.forEachChild(node, visit);
  }

  function usesSuper(node: ts.Node): boolean {
    return node.kind === ts.SyntaxKind.SuperKeyword || !!ts.forEachChild(node, usesSuper);
  }

  function wrap(expression: ts.Expression, hook = marker(expression)) {
    edits.push({ at: expression.getStart(tree), text: "(" + hook + " ?? (fn => fn))(" });
    edits.push({ at: expression.end, text: ")" });
  }
  visit(tree);
  let cursor = 0;
  const parts: string[] = [];
  for (const edit of edits.sort((a, b) => a.at - b.at)) {
    parts.push(tree.text.slice(cursor, edit.at), edit.text);
    cursor = edit.at;
  }
  scan.source = parts.join("") + tree.text.slice(cursor);

  for (const statement of tree.statements) {
    if (ts.isExportDeclaration(statement) && !statement.isTypeOnly) {
      const module = literalString(statement.moduleSpecifier, checker);
      if (!statement.exportClause && module) scan.exportStars.push(module);
      if (module && statement.exportClause && ts.isNamespaceExport(statement.exportClause)) {
        scan.exports.set(statement.exportClause.name.text, { module });
      }
      if (statement.exportClause && ts.isNamedExports(statement.exportClause)) {
        for (const item of statement.exportClause.elements) {
          if (item.isTypeOnly) continue;
          const local = item.propertyName ?? item.name;
          if (module) scan.exports.set(item.name.text, { module, name: local.text });
          else if (ts.isIdentifier(local)) scan.exports.set(item.name.text, { local });
        }
      }
    } else if (ts.isExportAssignment(statement)) {
      scan.exports.set("default", { local: statement.expression });
    } else if (ts.isFunctionDeclaration(statement) && statement.modifiers?.some(m => m.kind === ts.SyntaxKind.ExportKeyword)) {
      const name = statement.modifiers.some(m => m.kind === ts.SyntaxKind.DefaultKeyword) ? "default" : statement.name?.text;
      if (name) scan.exports.set(name, { local: statement });
    } else if (ts.isVariableStatement(statement) && statement.modifiers?.some(m => m.kind === ts.SyntaxKind.ExportKeyword)) {
      for (const decl of statement.declarationList.declarations) {
        if (ts.isIdentifier(decl.name)) scan.exports.set(decl.name.text, { local: decl.name });
      }
    }
  }
  return scan;
}

type Body = ts.FunctionDeclaration | ts.ArrowFunction | ts.FunctionExpression | ts.MethodDeclaration;
interface Callable {
  kind: "function";
  node: Body;
  closure: Scope;
}
interface Scope {
  params: Map<ts.Node, Value>;
  values: Map<ts.Node, Value>;
}

// Unknown input is distinct from an omitted argument, which can take a default.
const unknownValue = Symbol("unknown");
type Method = { kind: "method"; name: string; options?: Value };
type Value = typeof unknownValue | string | boolean | number | null | undefined
  | { kind: "record"; fields: Map<string, Value>; partial: boolean }
  | Callable
  | { kind: "namespace"; source: VisualCheckScan }
  | { kind: "array"; items?: Value[] }
  | { kind: "captured"; object: object }
  | { kind: "choice"; yes: Value; no: Value }
  | Method;

interface Result {
  checks: VisualSite[];
  returned: Value;
}
type Dependency = (file: string, module: string) => VisualCheckScan | undefined;

function record(fields: Record<string, Value>, partial = true): Value {
  return { kind: "record", fields: new Map(Object.entries(fields)), partial };
}
function method(name: string): Method {
  return { kind: "method", name };
}
function choice(yes: Value, no: Value): Value {
  if (yes === no) return yes;
  if (typeof yes !== "object" && typeof no !== "object") return unknownValue;
  return { kind: "choice", yes, no };
}
function isChoice(value: Value): value is Extract<Value, { kind: "choice" }> {
  return !!value && typeof value === "object" && value.kind === "choice";
}
function truth(value: Value) {
  return value === unknownValue || isChoice(value) ? undefined : Boolean(value);
}
function isMethod(value: Value): value is Method {
  return !!value && typeof value === "object" && value.kind === "method";
}
function isCallable(value: Value): value is Callable {
  return !!value && typeof value === "object" && value.kind === "function";
}

enum Flow {
  Next = 1,
  Return = 2,
  Throw = 4,
  Break = 8,
  Continue = 16,
}

// Each pass has a concrete platform and row. Only registered bodies, hooks
// and fixture setup get the SDK context. Helpers receive their caller's values.
function platformSites(
  test: Registration, sources: CallbackSources, platform: Platform,
  scans: Record<string, VisualCheckScan>, dependency: Dependency,
): VisualSite[] {
  const context = record({
    platform,
    row: test.row && record(test.row, false),
    use: method("use"),
    vision: record({ ocr: method("vision.ocr") }),
    ui: record({
      locateImage: method("ui.locateImage"),
      getByImageText: method("ui.getByImageText"),
      ground: method("ui.ground"),
    }),
    agent: record({ check: method("agent.check") }),
  });
  const root: Scope = { params: new Map(), values: new Map() };
  const callbacks = new Map<Callback, Value>();
  // Parameters of registration helpers are real JS values. Read data properties
  // lazily and never evaluate application getters or invoke user functions.
  function captured(input: unknown): Value {
    if (input == null || typeof input === "string" || typeof input === "boolean" || typeof input === "number") return input;
    if (typeof input === "function") {
      const callback = sources.get(input);
      if (!callback) return unknownValue;
      if (callbacks.has(callback)) return callbacks.get(callback);
      const scope: Scope = { params: new Map(), values: new Map() };
      callbacks.set(callback, unknownValue);
      callback.site.bindings.forEach((decl, i) => scope.params.set(decl, captured(callback.args[i])));
      const { expression, property } = callback.site;
      const source = value(expression, scope);
      const fn = property && ts.isObjectLiteralExpression(expression) ? member(source, property) : source;
      callbacks.set(callback, fn);
      return fn;
    }
    return typeof input === "object" && !types.isProxy(input) ? { kind: "captured", object: input } : unknownValue;
  }
  const exports = new Map<ExportBinding, Value>();
  const active = new Set<Body>();
  const completed = new Map<Callable, Map<string, Result>>();
  const identities = new Map<Value, number>();
  const records = new Map<string, number>();

  // Repeated branches often forward fresh spreads of the same options. Key
  // those by their known fields while retaining actual callback identities.
  function argumentId(arg: Value): number {
    const known = identities.get(arg);
    if (known !== undefined) return known;
    let id = identities.size;
    if (arg && typeof arg === "object" && arg.kind === "record") {
      const fields = Array.from(arg.fields, ([key, field]) => [key, argumentId(field)]);
      const key = JSON.stringify([arg.partial, fields]);
      id = records.get(key) ?? identities.size;
      records.set(key, id);
    }
    identities.set(arg, id);
    return id;
  }

  // Resolve a binding before selecting its members. Namespace reads consume
  // one property at a time. An alias pointing back to itself cannot grow an
  // unbounded member path, and a star cycle can still expose a sibling export.
  function exported(source: VisualCheckScan | undefined, name: string, seen = new Set<VisualCheckScan>()): Value {
    if (!source || seen.has(source)) return unknownValue;
    seen.add(source);
    const binding = source.exports.get(name);
    if (!binding) {
      if (name !== "default") {
        for (const module of source.exportStars) {
          const result = exported(dependency(source.tree.fileName, module), name, seen);
          if (result !== unknownValue) return result;
        }
      }
      return unknownValue;
    }
    if (exports.has(binding)) return exports.get(binding);
    exports.set(binding, unknownValue);
    const result = "local" in binding
      ? value(binding.local, root)
      : imported(source.tree.fileName, binding.module, binding.name);
    exports.set(binding, result);
    return result;
  }

  function imported(file: string, module: string, name?: string): Value {
    if (module === "@vilox/test") {
      const sdk = record({ fixture: method("fixture"), runtime: method("runtime"), op: method("op") });
      return name === undefined ? sdk : member(sdk, name);
    }
    const target = dependency(file, module);
    if (!target) return unknownValue;
    return name === undefined ? { kind: "namespace", source: target } : exported(target, name);
  }

  function member(base: Value, key: string): Value {
    if (!key) return unknownValue;
    if (base && typeof base === "object") {
      if (base.kind === "record") {
        if (base.partial && !base.fields.has(key)) return unknownValue;
        return base.fields.get(key);
      }
      if (base.kind === "namespace") return exported(base.source, key);
      if (base.kind === "array" && key === "length") return base.items?.length ?? unknownValue;
      if (base.kind === "captured") {
        const field = Object.getOwnPropertyDescriptor(base.object, key);
        return field && "value" in field ? captured(field.value) : unknownValue;
      }
      if (isChoice(base)) return choice(member(base.yes, key), member(base.no, key));
    }
    return unknownValue;
  }

  function value(node: ts.Node | undefined, scope: Scope): Value {
    if (!node) return undefined;
    if (scope.values.has(node)) return scope.values.get(node);
    // Seed the cache before following const aliases or a recursive guard.
    scope.values.set(node, unknownValue);
    const result = evaluate(node, scope);
    scope.values.set(node, result);
    return result;
  }

  function evaluate(node: ts.Node, scope: Scope): Value {
    if (ts.isExpression(node)) node = unwrap(node);
    if (ts.isStringLiteralLike(node)) return node.text;
    if (ts.isNumericLiteral(node)) return Number(node.text);
    if (node.kind === ts.SyntaxKind.TrueKeyword) return true;
    if (node.kind === ts.SyntaxKind.FalseKeyword) return false;
    if (node.kind === ts.SyntaxKind.NullKeyword) return null;
    if (scope.params.has(node)) return scope.params.get(node);
    if (ts.isParameter(node)) return unknownValue;
    if (ts.isIdentifier(node)) {
      const source = scans[node.getSourceFile().fileName];
      const decl = declarationOf(node, source.checker);
      if (!decl) return node.text === "undefined" ? undefined : unknownValue;
      const topLevel = decl.parent === source.tree
        || (ts.isVariableDeclaration(decl) && decl.parent.parent.parent === source.tree);
      return value(decl, topLevel && !scope.params.has(decl) ? root : scope);
    }
    if (ts.isVariableDeclaration(node)) {
      return isConstVariable(node) ? value(node.initializer, scope) : unknownValue;
    }
    if (ts.isBindingElement(node) && ts.isObjectBindingPattern(node.parent) && !node.dotDotDotToken) {
      const key = node.propertyName ? propertyName(node.propertyName) : ts.isIdentifier(node.name) ? node.name.text : "";
      const field = member(value(node.parent.parent, scope), key);
      return field === undefined ? value(node.initializer, scope) : field;
    }
    if (ts.isImportClause(node) || ts.isNamespaceImport(node) || ts.isImportSpecifier(node)) {
      const clause = ts.isImportSpecifier(node) ? node.parent.parent : ts.isImportClause(node) ? node : node.parent;
      const module = clause.parent.moduleSpecifier;
      const name = ts.isImportSpecifier(node) ? (node.propertyName ?? node.name).text
        : ts.isImportClause(node) ? "default" : undefined;
      return ts.isStringLiteralLike(module) ? imported(node.getSourceFile().fileName, module.text, name) : unknownValue;
    }
    if (isFunctionLike(node) || ts.isFunctionDeclaration(node) || ts.isMethodDeclaration(node)) {
      return { kind: "function", node, closure: scope };
    }
    if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) {
      const base = value(node.expression, scope);
      if (node.questionDotToken && base == null) return undefined;
      if (ts.isElementAccessExpression(node) && !ts.isStringLiteralLike(node.argumentExpression)) {
        const key = value(node.argumentExpression, scope);
        if (typeof key === "string" && isPlatform(key)) return member(base, key);
      }
      return member(base, accessedProperty(node));
    }
    if (ts.isObjectLiteralExpression(node)) {
      const fields = new Map<string, Value>();
      let partial = false;
      for (const property of node.properties) {
        if (ts.isSpreadAssignment(property)) {
          const spread = value(property.expression, scope);
          const source = spread && typeof spread === "object" && spread.kind === "record" ? spread : undefined;
          if (source?.partial || spread === unknownValue) {
            fields.clear();
            partial = true;
          }
          if (source) for (const [key, field] of source.fields) fields.set(key, field);
        } else {
          const key = propertyName(property.name);
          if (!key) {
            fields.clear();
            partial = true;
          } else {
            const field = ts.isMethodDeclaration(property) ? property : propertyValue(property);
            fields.set(key, field ? value(field, scope) : unknownValue);
          }
        }
      }
      return { kind: "record", fields, partial };
    }
    if (ts.isArrayLiteralExpression(node)) {
      const uncertain = node.elements.some(e => ts.isSpreadElement(e) || ts.isOmittedExpression(e));
      return { kind: "array", items: uncertain ? undefined : node.elements.map(e => value(e, scope)) };
    }
    if (ts.isAwaitExpression(node)) return value(node.expression, scope);
    if (ts.isCallExpression(node)) {
      const target = value(node.expression, scope);
      if (isMethod(target)) {
        if (target.name === "runtime") return record({ platform, mode: "attempt" });
        if (target.name === "fixture") return record({ setup: value(node.arguments[1], scope) }, false);
        if (target.name === "ui.getByImageText") {
          const resolve = { kind: "method", name: "vision.ocr", options: value(node.arguments[1], scope) } as const;
          return record({ click: resolve, isVisible: resolve });
        }
      }
      if (isCallable(target)) return invoke(target, node.arguments.map(arg => value(arg, scope))).returned;
    }
    if (ts.isPrefixUnaryExpression(node) && node.operator === ts.SyntaxKind.ExclamationToken) {
      const operand = truth(value(node.operand, scope));
      return operand === undefined ? unknownValue : !operand;
    }
    if (ts.isConditionalExpression(node)) {
      const condition = truth(value(node.condition, scope));
      if (condition !== undefined) return value(condition ? node.whenTrue : node.whenFalse, scope);
      return choice(value(node.whenTrue, scope), value(node.whenFalse, scope));
    }
    if (ts.isBinaryExpression(node)) {
      const kind = node.operatorToken.kind;
      const left = value(node.left, scope);
      if (kind === ts.SyntaxKind.QuestionQuestionToken) {
        if (left === unknownValue) return choice(left, value(node.right, scope));
        return left == null ? value(node.right, scope) : left;
      }
      if (kind === ts.SyntaxKind.AmpersandAmpersandToken || kind === ts.SyntaxKind.BarBarToken) {
        const decisive = kind === ts.SyntaxKind.BarBarToken;
        if (truth(left) === decisive) return left;
        const right = value(node.right, scope);
        if (truth(left) !== undefined) return right;
        return truth(right) === decisive && typeof right === "boolean" ? right : choice(left, right);
      }
      const right = value(node.right, scope);
      if (left === unknownValue || right === unknownValue) return unknownValue;
      if (left !== null && typeof left === "object" || right !== null && typeof right === "object") return unknownValue;
      if (kind === ts.SyntaxKind.EqualsEqualsEqualsToken) return left === right;
      if (kind === ts.SyntaxKind.ExclamationEqualsEqualsToken) return left !== right;
      if (kind === ts.SyntaxKind.EqualsEqualsToken) return left == right;
      if (kind === ts.SyntaxKind.ExclamationEqualsToken) return left != right;
      if (kind === ts.SyntaxKind.PlusToken && typeof left === "string" && typeof right === "string") return left + right;
    }
    return unknownValue;
  }

  function matchRange(options: Value): Value {
    if (isChoice(options)) return choice(matchRange(options.yes), matchRange(options.no));
    if (!options || typeof options !== "object") return false;
    if (options.kind === "record") return options.fields.get("matchRange") ?? false;
    if (options.kind === "captured") return member(options, "matchRange") === true;
    return false;
  }

  function readCheck(node: ts.CallExpression, method: string, line: number): VisualSite | undefined {
    const checker = scans[node.getSourceFile().fileName].checker;
    if (method === "ui.locateImage") return { id: "vision.template", version: 1, line };
    const op = method === "op" ? literalString(node.arguments[0], checker) : undefined;
    if (method === "ui.ground" || op === "vision.ground") return { obligationId: "", grounding: true, line };
    if (method === "agent.check" || op === "agent.check") {
      const draft = method === "agent.check" ? agentCheckDraft(node, line, checker) : rawCheckDraft(node, line, checker);
      return {
        obligationId: draft.obligationId ?? "",
        reference: draft.reference,
        platformOnly: draft.platformOnly || undefined,
        requireExisting: draft.requireExisting || undefined,
        dynamic: draft.dynamic || undefined,
        line,
      };
    }
  }

  function lineOf(node: ts.Node) {
    const tree = node.getSourceFile();
    return tree.getLineAndCharacterOfPosition(node.getStart(tree)).line + 1;
  }

  function invoke(target: Callable, args: Value[]): Result {
    const fn = target.node;
    if (!fn.body || active.has(fn)) return { checks: [], returned: unknownValue };
    const calls = completed.get(target) ?? new Map<string, Result>();
    const signature = args.map(argumentId).join(",");
    const previous = calls.get(signature);
    if (previous) return previous;
    active.add(fn);
    const scope: Scope = { params: new Map(target.closure.params), values: new Map() };
    let sites = new Map<string, VisualSite>();
    const returns: Value[] = [];
    let visitedCalls = 0;

    function emit(check: VisualSite, dynamic: boolean, line = check.line) {
      const item = { ...check, line, dynamic: dynamic || check.dynamic || undefined };
      const key = "id" in item ? item.id + (item.matchRange ? ":range" : "") : JSON.stringify({ ...item, dynamic: undefined });
      const previous = sites.get(key);
      if (!previous || previous.dynamic && !item.dynamic) sites.set(key, item);
    }

    // An unknown branch makes its own calls conditional. A capability
    // required on both paths remains required after joining them.
    function alternatives(yes: () => Flow, no: () => Flow, dynamic: boolean): Flow {
      const parent = sites;
      const left = new Map<string, VisualSite>();
      sites = left;
      const yesFlow = yes();
      const right = new Map<string, VisualSite>();
      sites = right;
      const noFlow = no();
      sites = parent;
      function merge(branch: Map<string, VisualSite>, other: Map<string, VisualSite>) {
        for (const [key, check] of branch) {
          const peer = other.get(key) ?? (key === "vision.ocr" ? other.get("vision.ocr:range") : undefined);
          emit(check, dynamic || !peer || !!peer.dynamic);
        }
      }
      merge(left, right);
      merge(right, left);
      return yesFlow | noFlow;
    }

    function visitCall(call: ts.CallExpression, dynamic: boolean) {
      visitedCalls++;
      visit(call.expression, dynamic);
      const callee = unwrap(call.expression);
      const line = lineOf(call);
      for (const arg of call.arguments) visit(arg, dynamic);
      const args = call.arguments.map(arg => value(arg, scope));

      function apply(target: Value, params: Value[], conditional: boolean): Flow {
        if (isChoice(target)) {
          return alternatives(() => apply(target.yes, params, false), () => apply(target.no, params, false), conditional);
        }
        if (isCallable(target)) {
          for (const site of invoke(target, params).checks) emit(site, conditional, line);
        } else if (isMethod(target)) {
          if (target.name === "use") {
            // Only the SDK context runs setup. The second argument publishes a
            // value, it does not execute a callback passed as the fixture value.
            apply(member(params[0], "setup"), [context, method("provide")], conditional);
          } else if (target.name === "vision.ocr" || target.name === "ui.getByImageText") {
            const locator = target.name === "ui.getByImageText";
            // A stored locator is lazy. Its click/isVisible call owns the guard.
            if (locator && ts.isVariableDeclaration(call.parent) && isConstVariable(call.parent)) return Flow.Next;
            const range = matchRange("options" in target ? target.options : params[locator ? 1 : 0]);
            emit({ id: "vision.ocr", version: 1, matchRange: range === true || undefined, line }, conditional);
            if (range === unknownValue || isChoice(range)) {
              emit({ id: "vision.ocr", version: 1, matchRange: true, line }, true);
            }
          } else {
            const check = readCheck(call, target.name, line);
            if (check) emit(check, conditional);
          }
        }
        return Flow.Next;
      }

      const target = value(callee, scope);
      if (isMethod(target) || isCallable(target) || isChoice(target)) {
        apply(target, args, dynamic);
        return;
      }
      // An external callback can close over a known context, but its own
      // parameters are unknown. A named callback follows the same rule.
      function external(callback: Value) {
        const params: Value[] = isCallable(callback) ? callback.node.parameters.map(() => unknownValue) : [];
        apply(callback, params, true);
      }

      if (ts.isPropertyAccessExpression(callee) && ["map", "forEach", "filter", "some", "every", "find"].includes(callee.name.text)) {
        const mayStop = ["some", "every", "find"].includes(callee.name.text);
        function iterate(receiver: Value, conditional: boolean): Flow {
          if (isChoice(receiver)) {
            return alternatives(() => iterate(receiver.yes, false), () => iterate(receiver.no, false), conditional);
          }
          if (receiver && typeof receiver === "object" && receiver.kind === "array" && receiver.items) {
            for (const [i, item] of receiver.items.entries()) {
              apply(args[0], [item, i, receiver], conditional || (mayStop && i > 0));
            }
          } else {
            external(args[0]);
          }
          return Flow.Next;
        }
        iterate(value(callee.expression, scope), dynamic);
        return;
      }
      for (const callback of args) external(callback);
    }

    function visit(node: ts.Node, dynamic: boolean) {
      if (ts.isFunctionLike(node)) return;
      if (ts.isCallExpression(node)) return visitCall(node, dynamic);
      if (ts.isConditionalExpression(node)) {
        visit(node.condition, dynamic);
        const test = truth(value(node.condition, scope));
        if (test !== undefined) return visit(test ? node.whenTrue : node.whenFalse, dynamic);
        alternatives(
          () => { visit(node.whenTrue, false); return Flow.Next; },
          () => { visit(node.whenFalse, false); return Flow.Next; },
          dynamic,
        );
        return;
      }
      if (ts.isBinaryExpression(node)) {
        const kind = node.operatorToken.kind;
        if (kind === ts.SyntaxKind.EqualsToken && (ts.isPropertyAccessExpression(node.left) || ts.isElementAccessExpression(node.left))) {
          // A const binding does not make its object immutable. After a
          // reachable write the initializer is no longer proof of a guard.
          const object = value(node.left.expression, scope);
          if (object && typeof object === "object" && object.kind === "record") {
            object.fields.set(accessedProperty(node.left), unknownValue);
          }
        }
        if (kind === ts.SyntaxKind.AmpersandAmpersandToken || kind === ts.SyntaxKind.BarBarToken
            || kind === ts.SyntaxKind.QuestionQuestionToken) {
          visit(node.left, dynamic);
          const left = value(node.left, scope);
          const takeRight = kind === ts.SyntaxKind.QuestionQuestionToken ? left == null
            : truth(left) === (kind === ts.SyntaxKind.AmpersandAmpersandToken);
          if (left === unknownValue || takeRight) visit(node.right, dynamic || left === unknownValue);
          return;
        }
      }
      ts.forEachChild(node, child => visit(child, dynamic));
    }

    function statements(nodes: readonly ts.Statement[], dynamic: boolean): Flow {
      let flow = Flow.Next;
      for (const node of nodes) {
        if (!(flow & Flow.Next)) break;
        flow = (flow & ~Flow.Next) | statement(node, dynamic || flow !== Flow.Next);
      }
      return flow;
    }

    function switchFlow(node: ts.SwitchStatement, dynamic: boolean): Flow {
      visit(node.expression, dynamic);
      const key = value(node.expression, scope);
      const clauses = node.caseBlock.clauses;
      let first = -1;
      let fallback = -1;
      let known = key !== unknownValue;
      for (const [i, clause] of clauses.entries()) {
        if (ts.isDefaultClause(clause)) {
          fallback = i;
          continue;
        }
        visit(clause.expression, dynamic || !known);
        const candidate = value(clause.expression, scope);
        if (candidate === unknownValue) known = false;
        if (known && key === candidate) {
          first = i;
          break;
        }
      }
      if (first < 0) first = fallback;
      if (known && first < 0) return Flow.Next;
      let flow = !known && fallback < 0 ? Flow.Break : Flow.Next;
      for (let i = known ? first : 0; i < clauses.length; i++) {
        if (known && !(flow & Flow.Next)) break;
        const branch = statements(clauses[i].statements, dynamic || !known || flow !== Flow.Next);
        flow = (flow & ~Flow.Next) | branch;
      }
      return (flow & Flow.Break) ? (flow & ~Flow.Break) | Flow.Next : flow;
    }

    function statement(node: ts.Statement, dynamic: boolean): Flow {
      if (ts.isBlock(node)) return statements(node.statements, dynamic);
      if (ts.isIfStatement(node)) {
        visit(node.expression, dynamic);
        const test = truth(value(node.expression, scope));
        const otherwise = node.elseStatement;
        if (test === true) return statement(node.thenStatement, dynamic);
        if (test === false) return otherwise ? statement(otherwise, dynamic) : Flow.Next;
        if (!otherwise) return statement(node.thenStatement, true) | Flow.Next;
        return alternatives(() => statement(node.thenStatement, false), () => statement(otherwise, false), dynamic);
      }
      if (ts.isReturnStatement(node) || ts.isThrowStatement(node)) {
        if (node.expression) visit(node.expression, dynamic);
        if (ts.isThrowStatement(node)) return Flow.Throw;
        returns.push(value(node.expression, scope));
        return Flow.Return;
      }
      if (ts.isBreakStatement(node)) return Flow.Break;
      if (ts.isContinueStatement(node)) return Flow.Continue;
      if (ts.isSwitchStatement(node)) return switchFlow(node, dynamic);
      if (ts.isTryStatement(node)) {
        const before = visitedCalls;
        let flow = statement(node.tryBlock, dynamic);
        if (node.catchClause && (flow & Flow.Throw || before !== visitedCalls)) {
          const caught = statement(node.catchClause.block, dynamic || flow !== Flow.Throw);
          flow = (flow & ~Flow.Throw) | caught;
        }
        if (node.finallyBlock) {
          const final = statement(node.finallyBlock, dynamic);
          flow = (final & ~Flow.Next) | (final & Flow.Next ? flow : 0);
        }
        return flow;
      }
      if (ts.isIterationStatement(node, false)) {
        let enters: boolean | undefined;
        if (ts.isDoStatement(node)) enters = true;
        else if (ts.isForStatement(node) || ts.isWhileStatement(node)) {
          if (ts.isForStatement(node) && node.initializer) visit(node.initializer, dynamic);
          const condition = ts.isWhileStatement(node) ? node.expression : node.condition;
          if (condition) visit(condition, dynamic);
          enters = condition ? truth(value(condition, scope)) : true;
        } else if (ts.isForOfStatement(node) || ts.isForInStatement(node)) {
          visit(node.expression, dynamic);
          const list = value(node.expression, scope);
          if (list && typeof list === "object" && list.kind === "array" && list.items) {
            enters = list.items.length > 0;
          }
        }
        if (enters === false) return Flow.Next;
        const body = statement(node.statement, dynamic || !enters);
        if (body & (Flow.Next | Flow.Continue)) {
          const update = ts.isDoStatement(node) ? node.expression : ts.isForStatement(node) ? node.incrementor : undefined;
          if (update) visit(update, dynamic || !enters || !!(body & (Flow.Return | Flow.Throw | Flow.Break)));
        }
        const exits = body & (Flow.Return | Flow.Throw);
        return enters && body === exits ? exits : exits | Flow.Next;
      }
      visit(node, dynamic);
      return Flow.Next;
    }

    for (const [index, param] of fn.parameters.entries()) {
      const arg = args[index];
      if (arg === undefined && param.initializer) visit(param.initializer, false);
      scope.params.set(param, arg === undefined ? value(param.initializer, scope) : arg);
    }
    if (ts.isBlock(fn.body)) {
      if (statement(fn.body, false) & Flow.Next) returns.push(undefined);
    } else {
      visit(fn.body, false);
      returns.push(value(fn.body, scope));
    }
    const returned = returns.length && returns.every(item => item === returns[0]) ? returns[0] : unknownValue;
    const result: Result = { checks: [...sites.values()], returned };
    active.delete(fn);
    calls.set(signature, result);
    completed.set(target, calls);
    return result;
  }

  const checks: VisualSite[] = [];
  for (const hook of test.hooks ?? []) {
    const callback = captured(hook.fn);
    if (isCallable(callback)) {
      for (const site of invoke(callback, [context]).checks) checks.push({ ...site, dynamic: true });
    }
  }
  const callback = captured(test.fn);
  if (isCallable(callback)) checks.push(...invoke(callback, [context]).checks);
  return checks;
}

export function collectVisualSites(
  test: Registration, sources: CallbackSources, scans: Record<string, VisualCheckScan>, dependency: Dependency,
): VisualSite[] {
  const merged = new Map<string, { site: VisualSite; platforms: Platform[] }>();
  for (const platform of PLATFORM_KEYS) {
    for (const site of platformSites(test, sources, platform, scans, dependency)) {
      const key = JSON.stringify(site);
      const entry = merged.get(key) ?? { site, platforms: [] };
      if (!entry.platforms.includes(platform)) entry.platforms.push(platform);
      merged.set(key, entry);
    }
  }
  const result: VisualSite[] = [];
  for (const { site, platforms } of merged.values()) {
    if (platforms.length === PLATFORM_KEYS.length) result.push(site);
    else for (const platform of platforms) result.push({ ...site, platform });
  }
  return result;
}
