import ts from "typescript";
import type { AuthoredSource } from "./replay-inputs.js";
import type { CaseVisualCheck, CapabilityRequirement } from "./generated/protocol.js";

export type VisualSite = CaseVisualCheck | CapabilityRequirement;

type Platform = NonNullable<CapabilityRequirement["platform"]>;
type Row = Record<string, string>;
type Callback = { expression: ts.Expression; platform?: Platform };
type ExportBinding =
  | { local: ts.Expression | ts.FunctionDeclaration }
  | { module: string; name?: string };

export interface VisualTest {
  title?: string;
  id?: string;
  each?: ts.CallExpression;
  callbacks: Callback[];
  direct: boolean;
}

export interface VisualCheckScan extends AuthoredSource {
  tests: VisualTest[];
  hooks: Callback[];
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

function sdkExportName(expr: ts.Expression, checker: ts.TypeChecker): string {
  const reference = sdkReference(expr, checker);
  return reference?.kind === "export" ? reference.name : "";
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

function constExpression(node: ts.Expression, checker: ts.TypeChecker): ts.Expression {
  const seen = new Set<ts.Declaration>();
  node = unwrap(node);
  while (ts.isIdentifier(node)) {
    const decl = declarationOf(node, checker);
    if (!decl || seen.has(decl) || !ts.isVariableDeclaration(decl) || !isConstVariable(decl) || !decl.initializer) break;
    seen.add(decl);
    node = unwrap(decl.initializer);
  }
  return node;
}

// Index registration and export bindings once. Analyze callback bodies only
// after esbuild has resolved imports and test.each has produced actual rows.
export function scanVisualChecks(source: AuthoredSource): VisualCheckScan {
  const { tree, checker } = source;
  const scan: VisualCheckScan = { ...source, tests: [], hooks: [], exports: new Map(), exportStars: [] };

  function registration(call: ts.CallExpression) {
    const callee = constExpression(call.expression, checker);
    const reference = sdkReference(callee, checker);
    const eachReference = ts.isCallExpression(callee) ? sdkReference(callee.expression, checker) : undefined;
    const each = eachReference?.kind === "test" && eachReference.method === "each";
    const method = reference?.kind === "test" ? reference.method
      : reference?.kind === "export" ? reference.name : "";
    if (method === "beforeEach" || method === "afterEach") {
      if (call.arguments[0]) scan.hooks.push({ expression: call.arguments[0] });
      return;
    }
    const direct = method === "test" || each;
    const object = direct ? resolveObject(call.arguments[1], checker) : call.arguments.find(ts.isObjectLiteralExpression);
    const title = literalString(direct ? call.arguments[0] : object && literalProperty(object, "title", checker), checker);
    const id = object && literalString(literalProperty(object, "id", checker), checker);
    const callbacks: Callback[] = [];
    if (direct && call.arguments[2]) {
      callbacks.push({ expression: call.arguments[2] });
    } else if (object && (id || title)) {
      // Local wrappers pass registration literals through to test().
      for (const property of object.properties) {
        if (!ts.isPropertyAssignment(property)) continue;
        const key = propertyName(property.name);
        if (key === "run") callbacks.push({ expression: property.initializer });
        if (isPlatform(key)) callbacks.push({ expression: property.initializer, platform: key });
      }
    }
    if (callbacks.length) {
      scan.tests.push({ title, id, direct, each: each ? call : undefined, callbacks });
      return direct;
    }
  }

  function visitRegistration(node: ts.Node) {
    if (ts.isFunctionLike(node)) return;
    if (ts.isCallExpression(node) && registration(node)) return;
    ts.forEachChild(node, visitRegistration);
  }
  visitRegistration(tree);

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
  params: Map<ts.ParameterDeclaration, Value>;
  values: Map<ts.Node, Value>;
}

// Unknown input is distinct from an omitted argument, which can take a default.
const unknownValue = Symbol("unknown");
type Value = typeof unknownValue | string | boolean | number | null | undefined
  | { kind: "record"; fields: Map<string, Value>; partial: boolean }
  | Callable
  | { kind: "namespace"; source: VisualCheckScan }
  | { kind: "array"; length?: number }
  | { kind: "method"; name: string };

interface Result {
  checks: VisualSite[];
  returned: Value;
}
type Dependency = (file: string, module: string) => VisualCheckScan | undefined;

function record(fields: Record<string, Value>, partial = true): Value {
  return { kind: "record", fields: new Map(Object.entries(fields)), partial };
}
function method(name: string): Value {
  return { kind: "method", name };
}
function truth(value: Value) {
  return value === unknownValue ? undefined : Boolean(value);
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

// Each pass has a concrete platform and row. Only registration and hook
// callbacks get the SDK context. Other parameters take their caller's values.
function platformSites(
  callbacks: Callback[], row: Row | undefined, platform: Platform,
  scans: Record<string, VisualCheckScan>, dependency: Dependency,
): VisualSite[] {
  const context = record({
    platform,
    row: row && record(row, false),
    vision: record({ ocr: method("vision.ocr") }),
    ui: record({
      locateImage: method("ui.locateImage"),
      getByImageText: method("ui.getByImageText"),
      ground: method("ui.ground"),
    }),
    agent: record({ check: method("agent.check") }),
  });
  const root: Scope = { params: new Map(), values: new Map() };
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
      if (base.kind === "array" && key === "length") return base.length ?? unknownValue;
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
    if (ts.isParameter(node)) return scope.params.has(node) ? scope.params.get(node) : unknownValue;
    if (ts.isIdentifier(node)) {
      const source = scans[node.getSourceFile().fileName];
      const decl = declarationOf(node, source.checker);
      if (!decl) return node.text === "undefined" ? undefined : unknownValue;
      const topLevel = decl.parent === source.tree
        || (ts.isVariableDeclaration(decl) && decl.parent.parent.parent === source.tree);
      return value(decl, topLevel ? root : scope);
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
      return { kind: "array", length: node.elements.some(ts.isSpreadElement) ? undefined : node.elements.length };
    }
    if (ts.isAwaitExpression(node)) return value(node.expression, scope);
    if (ts.isCallExpression(node)) {
      if (sdkExportName(node.expression, scans[node.getSourceFile().fileName].checker) === "runtime") {
        return record({ platform, mode: "attempt" });
      }
      const target = value(node.expression, scope);
      if (isCallable(target)) return invoke(target, node.arguments.map(arg => value(arg, scope))).returned;
    }
    if (ts.isPrefixUnaryExpression(node) && node.operator === ts.SyntaxKind.ExclamationToken) {
      const operand = truth(value(node.operand, scope));
      return operand === undefined ? unknownValue : !operand;
    }
    if (ts.isConditionalExpression(node)) {
      const condition = truth(value(node.condition, scope));
      if (condition !== undefined) return value(condition ? node.whenTrue : node.whenFalse, scope);
    }
    if (ts.isBinaryExpression(node)) {
      const kind = node.operatorToken.kind;
      const left = value(node.left, scope);
      if (kind === ts.SyntaxKind.QuestionQuestionToken) {
        return left == null ? value(node.right, scope) : left;
      }
      if (kind === ts.SyntaxKind.AmpersandAmpersandToken || kind === ts.SyntaxKind.BarBarToken) {
        const decisive = kind === ts.SyntaxKind.BarBarToken;
        if (truth(left) === decisive) return left;
        const right = value(node.right, scope);
        if (left !== unknownValue) return right;
        return truth(right) === decisive && typeof right === "boolean" ? right : unknownValue;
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

  function readCheck(node: ts.CallExpression, target: Value, scope: Scope, line: number): VisualSite | undefined {
    const checker = scans[node.getSourceFile().fileName].checker;
    const method = target && typeof target === "object" && target.kind === "method"
      ? target.name : undefined;
    if (method === "vision.ocr" || method === "ui.getByImageText") {
      const options = value(node.arguments[method === "vision.ocr" ? 0 : 1], scope);
      return { id: "vision.ocr", version: 1, matchRange: member(options, "matchRange") === true || undefined, line };
    }
    if (method === "ui.locateImage") return { id: "vision.template", version: 1, line };
    const op = sdkExportName(node.expression, checker) === "op" ? literalString(node.arguments[0], checker) : undefined;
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
    for (const [index, param] of fn.parameters.entries()) {
      const arg = args[index];
      scope.params.set(param, arg === undefined ? value(param.initializer, scope) : arg);
    }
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
      const target = value(callee, scope);
      const line = lineOf(call);
      const check = readCheck(call, target, scope, line);
      if (check) emit(check, dynamic);
      for (const arg of call.arguments) visit(arg, dynamic);
      if (isCallable(target)) {
        const result = invoke(target, call.arguments.map(arg => value(arg, scope)));
        for (const site of result.checks) emit(site, dynamic, line);
        return;
      }
      // Passing a closure does not guarantee it runs. A known empty array
      // cannot enter an iteration callback at all.
      if (ts.isPropertyAccessExpression(callee) && ["map", "forEach", "filter", "some", "every", "find"].includes(callee.name.text)) {
        const receiver = value(callee.expression, scope);
        if (receiver && typeof receiver === "object"
            && receiver.kind === "array" && receiver.length === 0) return;
      }
      for (const arg of call.arguments) {
        if (!isFunctionLike(unwrap(arg))) continue;
        const callback = value(arg, scope);
        if (isCallable(callback)) {
          const result = invoke(callback, callback.node.parameters.map(() => unknownValue));
          for (const site of result.checks) emit(site, true);
        }
      }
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
          if (list && typeof list === "object" && list.kind === "array" && list.length !== undefined) {
            enters = list.length > 0;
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
  for (const { expression, platform: only } of callbacks) {
    if (only && only !== platform) continue;
    const callback = value(expression, root);
    if (!isCallable(callback)) continue;
    const result = invoke(callback, [context]);
    const local = expression.getSourceFile() === callback.node.getSourceFile();
    for (const site of result.checks) checks.push(local ? site : { ...site, line: lineOf(expression) });
  }
  return checks;
}

export function collectVisualSites(
  callbacks: Callback[], row: Row | undefined,
  scans: Record<string, VisualCheckScan>, dependency: Dependency, dynamic = false,
): VisualSite[] {
  if (!callbacks.length) return [];
  const merged = new Map<string, { site: VisualSite; platforms: Platform[] }>();
  for (const platform of PLATFORM_KEYS) {
    for (const check of platformSites(callbacks, row, platform, scans, dependency)) {
      const site = dynamic ? { ...check, dynamic: true } : check;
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
