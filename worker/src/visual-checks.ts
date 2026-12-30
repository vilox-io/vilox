import ts from "typescript";
import { contextChannel, importedName, type AuthoredSource } from "./replay-inputs.js";
import type { CaseVisualCheck, CapabilityRequirement } from "./generated/protocol.js";

export type VisualSite = CaseVisualCheck | CapabilityRequirement;

interface HelperCall {
  module?: string;
  name: string;
  line: number;
  platform?: CapabilityRequirement["platform"];
  dynamic: boolean;
}

export interface VisualSites {
  checks: VisualSite[];
  calls: HelperCall[];
}

interface VisualCheckTestNode extends VisualSites {
  title?: string;
  id?: string;
}

export interface VisualCheckScan {
  tests: VisualCheckTestNode[];
  hooks: VisualSites;
  helpers: Map<string, VisualSites>;
  exports: Map<string, { module?: string; name: string }>;
  exportStars: string[];
  file: VisualSite[];
}

function exits(statement: ts.Statement): boolean {
  if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) return true;
  return ts.isBlock(statement) && statement.statements.some(exits);
}

function sites(): VisualSites {
  return { checks: [], calls: [] };
}

const PLATFORM_KEYS = ["android", "ios", "harmony"] as const;
function isPlatform(value: string): value is typeof PLATFORM_KEYS[number] {
  return PLATFORM_KEYS.some(key => key === value);
}

function propertyName(node: ts.PropertyName | ts.Expression): string {
  if (ts.isIdentifier(node)) return node.text;
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) return node.text;
  return "";
}

function isFunctionLike(node: ts.Node): node is ts.ArrowFunction | ts.FunctionExpression {
  return ts.isArrowFunction(node) || ts.isFunctionExpression(node);
}

function literalString(node: ts.Expression | undefined): string | undefined {
  if (!node) return undefined;
  if (ts.isStringLiteralLike(node)) return node.text;
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    const left = literalString(node.left);
    const right = literalString(node.right);
    if (left !== undefined && right !== undefined) return left + right;
  }
  return undefined;
}

function literalBoolean(node: ts.Expression | undefined): boolean | undefined {
  if (!node) return undefined;
  if (node.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (node.kind === ts.SyntaxKind.FalseKeyword) return false;
  return undefined;
}

function literalProperty(object: ts.ObjectLiteralExpression, key: string): ts.Expression | undefined {
  for (const property of object.properties) {
    if (ts.isPropertyAssignment(property) && propertyName(property.name) === key) return property.initializer;
  }
  return undefined;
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
function agentCheckDraft(call: ts.CallExpression, line: number): CheckDraft {
  const draft: CheckDraft = { dynamic: false, line };
  draft.obligationId = literalString(call.arguments[1]);
  if (literalString(call.arguments[0]) === undefined || draft.obligationId === undefined) draft.dynamic = true;
  const options = call.arguments[2];
  if (options !== undefined) {
    if (!ts.isObjectLiteralExpression(options)) {
      draft.dynamic = true;
    } else {
      for (const property of options.properties) {
        if (!ts.isPropertyAssignment(property)) {
          draft.dynamic = true;
          continue;
        }
        const key = propertyName(property.name);
        if (key === "reference") {
          const value = literalString(property.initializer);
          if (value === undefined) draft.dynamic = true;
          else draft.reference = value;
        } else if (key === "referenceScope") {
          const value = literalString(property.initializer);
          if (value === "platform") draft.platformOnly = true;
          else if (value === undefined) draft.dynamic = true;
        } else if (key === "requireExisting") {
          const value = literalBoolean(property.initializer);
          if (value === undefined) draft.dynamic = true;
          else draft.requireExisting = value;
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
function rawCheckDraft(call: ts.CallExpression, line: number): CheckDraft {
  const draft: CheckDraft = { dynamic: true, line };
  const params = call.arguments[1];
  if (params && ts.isObjectLiteralExpression(params)) {
    draft.obligationId = literalString(literalProperty(params, "obligationId"));
    const reference = literalString(literalProperty(params, "reference"));
    if (reference !== undefined) draft.reference = reference;
    if (literalString(literalProperty(params, "referenceScope")) === "platform") draft.platformOnly = true;
    const existing = literalBoolean(literalProperty(params, "requireExisting"));
    if (existing !== undefined) draft.requireExisting = existing;
  }
  return draft;
}

// A named callback can be used by several registrations. Keep call-site
// identity until the final pass so checks sharing a line remain independent.
export function scanVisualChecks({ tree, checker }: AuthoredSource): VisualCheckScan {
  const scan: VisualCheckScan = { tests: [], hooks: sites(), helpers: new Map(), exports: new Map(), exportStars: [], file: [] };
  const bound = new Set<ts.CallExpression>();

  function readCheck(node: ts.CallExpression): VisualSite | undefined {
    const callee = node.expression;
    if (ts.isPropertyAccessExpression(callee)) {
      const method = callee.name.text;
      const template = method === "locateImage";
      const ocr = method === "ocr";
      if ((template || ocr || method === "getByImageText")
          && contextChannel(callee.expression, ocr ? "vision" : "ui", checker)) {
        const options = node.arguments[ocr ? 0 : 1];
        const range = options && ts.isObjectLiteralExpression(options) && literalProperty(options, "matchRange");
        return {
          id: template ? "vision.template" : "vision.ocr", version: 1,
          matchRange: !!range && literalBoolean(range) === true || undefined,
          line: tree.getLineAndCharacterOfPosition(node.getStart(tree)).line + 1,
        };
      }
    }
    const direct = ts.isPropertyAccessExpression(callee) && callee.name.text === "check"
      && contextChannel(callee.expression, "agent", checker);
    const op = importedName(callee, checker) === "op" ? literalString(node.arguments[0]) : undefined;
    const ground = op === "vision.ground" || (ts.isPropertyAccessExpression(callee) && callee.name.text === "ground"
      && contextChannel(callee.expression, "ui", checker));
    if (!direct && op !== "agent.check" && !ground) return;
    const line = tree.getLineAndCharacterOfPosition(node.getStart(tree)).line + 1;
    if (ground) return { obligationId: "", grounding: true, line };
    const draft = direct ? agentCheckDraft(node, line) : rawCheckDraft(node, line);
    return {
      obligationId: draft.obligationId ?? "",
      reference: draft.reference,
      platformOnly: draft.platformOnly || undefined,
      requireExisting: draft.requireExisting || undefined,
      dynamic: draft.dynamic || undefined,
      line,
    };
  }

  function callbackBody(value: ts.Expression | undefined) {
    if (!value) return;
    if (isFunctionLike(value)) return value.body;
    if (!ts.isIdentifier(value)) return;
    const target = checker.getSymbolAtLocation(value)?.valueDeclaration;
    if (!target) return;
    if (ts.isFunctionDeclaration(target)) return target.body;
    if (ts.isVariableDeclaration(target) && target.initializer && isFunctionLike(target.initializer)) {
      return target.initializer.body;
    }
  }

  function titleOf(value: ts.Expression | undefined) {
    if (!value || !ts.isTemplateExpression(value)) return literalString(value);
    let title = value.head.text;
    for (const span of value.templateSpans) {
      const variable = checker.getSymbolAtLocation(span.expression)?.valueDeclaration;
      if (!variable || !ts.isVariableDeclaration(variable)
        || !(variable.parent.flags & ts.NodeFlags.Const)) return;
      const text = literalString(variable.initializer);
      if (text === undefined) return;
      title += text + span.literal.text;
    }
    return title;
  }

  function helperCall(callee: ts.Expression, platform: CapabilityRequirement["platform"], dynamic: boolean): HelperCall | undefined {
    if (!ts.isIdentifier(callee) && !ts.isPropertyAccessExpression(callee)) return;
    const symbol = ts.isIdentifier(callee) ? callee : callee.expression;
    if (!ts.isIdentifier(symbol)) return;
    const decl = checker.getSymbolAtLocation(symbol)?.declarations?.[0];
    if (!decl) return;
    let module: string | undefined;
    let name: string;
    if (ts.isImportSpecifier(decl) && ts.isIdentifier(callee)) {
      module = literalString(decl.parent.parent.parent.moduleSpecifier);
      name = (decl.propertyName ?? decl.name).text;
    } else if (ts.isImportClause(decl) && ts.isIdentifier(callee)) {
      module = literalString(decl.parent.moduleSpecifier);
      name = "default";
    } else if (ts.isNamespaceImport(decl) && ts.isPropertyAccessExpression(callee)) {
      module = literalString(decl.parent.parent.moduleSpecifier);
      name = callee.name.text;
    } else if (ts.isIdentifier(callee) && (ts.isFunctionDeclaration(decl) || ts.isVariableDeclaration(decl))
               && callbackBody(callee)) {
      name = callee.text;
    } else {
      return;
    }
    if (module && !module.startsWith(".")) return;
    return { module, name, platform, dynamic, line: tree.getLineAndCharacterOfPosition(callee.getStart(tree)).line + 1 };
  }

  type Platform = typeof PLATFORM_KEYS[number];

  function unwrap(expr: ts.Expression): ts.Expression {
    while (ts.isParenthesizedExpression(expr) || ts.isAsExpression(expr) || ts.isNonNullExpression(expr)) {
      expr = expr.expression;
    }
    return expr;
  }

  function constValue(expr: ts.Expression) {
    const decl = ts.isIdentifier(expr) && checker.getSymbolAtLocation(expr)?.valueDeclaration;
    if (decl && ts.isVariableDeclaration(decl) && decl.parent.flags & ts.NodeFlags.Const && decl.initializer) {
      return unwrap(decl.initializer);
    }
    return expr;
  }

  function runtimePlatform(expr: ts.Expression) {
    const value = unwrap(expr);
    if (!ts.isPropertyAccessExpression(value) || value.name.text !== "platform") return false;
    const state = constValue(value.expression);
    return ts.isCallExpression(state) && importedName(state.expression, checker) === "runtime";
  }

  // Accept local accessors only when every value returned comes from the
  // author runtime. A business object's own platform field is unrelated.
  function isPlatformValue(expr: ts.Expression) {
    const value = constValue(unwrap(expr));
    if (contextChannel(unwrap(expr), "platform", checker) || runtimePlatform(value)) return true;
    if (!ts.isCallExpression(value) || !ts.isIdentifier(value.expression)) return false;
    const decl = checker.getSymbolAtLocation(value.expression)?.valueDeclaration;
    if (!decl || !ts.isFunctionDeclaration(decl) || !decl.body) return false;
    const returns: ts.ReturnStatement[] = [];
    function visit(node: ts.Node) {
      if (ts.isFunctionLike(node)) return;
      if (ts.isReturnStatement(node)) returns.push(node);
      else ts.forEachChild(node, visit);
    }
    visit(decl.body);
    return exits(decl.body) && returns.length > 0 && returns.every(item => item.expression && runtimePlatform(item.expression));
  }

  // Undefined means a runtime condition can still decide the outcome.
  type Guard = (platform: Platform) => boolean | undefined;
  function platformGuard(expression: ts.Expression): Guard | undefined {
    const node = unwrap(expression);
    if (ts.isPrefixUnaryExpression(node) && node.operator === ts.SyntaxKind.ExclamationToken) {
      const test = platformGuard(node.operand);
      if (test) return target => {
        const value = test(target);
        return value === undefined ? undefined : !value;
      };
    }
    if (!ts.isBinaryExpression(node)) return;
    const kind = node.operatorToken.kind;
    if (kind === ts.SyntaxKind.AmpersandAmpersandToken || kind === ts.SyntaxKind.BarBarToken) {
      const left = platformGuard(node.left);
      const right = platformGuard(node.right);
      if (!left && !right) return;
      const decisive = kind === ts.SyntaxKind.BarBarToken;
      return target => {
        const a = left?.(target), b = right?.(target);
        if (a === decisive || b === decisive) return decisive;
        return a === undefined || b === undefined ? undefined : !decisive;
      };
    }
    if (kind !== ts.SyntaxKind.EqualsEqualsEqualsToken && kind !== ts.SyntaxKind.ExclamationEqualsEqualsToken) return;
    const value = isPlatformValue(node.left) ? literalString(node.right)
      : isPlatformValue(node.right) ? literalString(node.left) : undefined;
    if (!value || !isPlatform(value)) return;
    return target => (target === value) === (kind === ts.SyntaxKind.EqualsEqualsEqualsToken);
  }

  type Path = { platform?: Platform; dynamic: boolean };
  function branches(path: Path, test: Guard | undefined, desired: boolean): Path[] {
    if (!test) return [{ ...path, dynamic: true }];
    const result: Path[] = [];
    for (const platform of path.platform ? [path.platform] : PLATFORM_KEYS) {
      const outcome = test(platform);
      if (outcome === desired || outcome === undefined) {
        result.push({ platform, dynamic: path.dynamic || outcome === undefined });
      }
    }
    return result;
  }

  function collectBlock(node: ts.Block, result: VisualSites, platform: Platform | undefined, dynamic: boolean) {
    let paths: Path[] = [{ platform, dynamic }];
    for (const statement of node.statements) {
      for (const path of paths) collectBody(statement, result, path.platform, path.dynamic);
      if (exits(statement)) return;
      if (!ts.isIfStatement(statement)) continue;
      const yes = exits(statement.thenStatement);
      const no = !!statement.elseStatement && exits(statement.elseStatement);
      if (!yes && !no) continue;
      if (yes && no) return;
      const guard = platformGuard(statement.expression);
      paths = paths.flatMap(path => branches(path, guard, !yes));
      if (!paths.length) return;
    }
  }

  function collectBody(node: ts.Node, result: VisualSites, platform?: Platform, dynamic = false) {
    const key = ts.isPropertyAssignment(node) ? propertyName(node.name) : "";
    if (ts.isPropertyAssignment(node) && isPlatform(key)
        && isFunctionLike(node.initializer)) {
      if (!platform || platform === key) collectBody(node.initializer.body, result, key, dynamic);
      return;
    }
    if (ts.isBlock(node)) {
      collectBlock(node, result, platform, dynamic);
      return;
    }
    // A conditional check can require a reference that never gets used.
    // Preserve its identity, but do not block the whole test as missing it.
    if (ts.isIfStatement(node) || ts.isConditionalExpression(node)) {
      const guard = ts.isIfStatement(node) ? node.expression : node.condition;
      const yes = ts.isIfStatement(node) ? node.thenStatement : node.whenTrue;
      const no = ts.isIfStatement(node) ? node.elseStatement : node.whenFalse;
      collectBody(guard, result, platform, dynamic);
      const test = platformGuard(guard);
      for (const path of branches({ platform, dynamic }, test, true)) {
        collectBody(yes, result, path.platform, path.dynamic);
      }
      if (no) for (const path of branches({ platform, dynamic }, test, false)) {
        collectBody(no, result, path.platform, path.dynamic);
      }
      return;
    }
    if (ts.isCaseOrDefaultClause(node) || ts.isIterationStatement(node, false)
        || (ts.isFunctionLike(node) && !ts.isCallExpression(node.parent))) dynamic = true;
    if (ts.isBinaryExpression(node) && (node.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken
        || node.operatorToken.kind === ts.SyntaxKind.BarBarToken || node.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken)) {
      collectBody(node.left, result, platform, dynamic);
      const kind = node.operatorToken.kind;
      const test = kind === ts.SyntaxKind.QuestionQuestionToken ? undefined : platformGuard(node.left);
      for (const path of branches({ platform, dynamic }, test, kind === ts.SyntaxKind.AmpersandAmpersandToken)) {
        collectBody(node.right, result, path.platform, path.dynamic);
      }
      return;
    }
    if (ts.isCallExpression(node)) {
      const check = readCheck(node);
      if (check) {
        bound.add(node);
        if (platform) check.platform = platform;
        if (dynamic) check.dynamic = true;
        result.checks.push(check);
      } else {
        const call = helperCall(node.expression, platform, dynamic);
        if (call) result.calls.push(call);
      }
    }
    ts.forEachChild(node, child => collectBody(child, result, platform, dynamic));
  }

  function collectCallback(value: ts.Expression | undefined, target: VisualSites, platform?: CapabilityRequirement["platform"], dynamic = false) {
    if (!value) return;
    const body = callbackBody(value);
    if (body) {
      collectBody(body, target, platform, dynamic);
      return;
    }
    const call = helperCall(value, platform, dynamic);
    if (call) target.calls.push(call);
  }

  function registration(call: ts.CallExpression) {
    const callee = call.expression;
    const name = importedName(callee, checker);
    const each = ts.isCallExpression(callee) && ts.isPropertyAccessExpression(callee.expression)
      && callee.expression.name.text === "each" && importedName(callee.expression.expression, checker) === "test";
    const method = ts.isPropertyAccessExpression(callee) && importedName(callee.expression, checker) === "test"
      ? callee.name.text : name;
    if (method === "beforeEach" || method === "afterEach") {
      collectCallback(call.arguments[0], scan.hooks, undefined, true);
      return;
    }
    const direct = name === "test" || each;
    const config = direct ? call.arguments[1] : call.arguments.find(ts.isObjectLiteralExpression);
    const object = config && ts.isObjectLiteralExpression(config) ? config : undefined;
    const title = titleOf(direct ? call.arguments[0] : object && literalProperty(object, "title"));
    const id = object && literalString(literalProperty(object, "id"));
    if (!direct && !id && !title) return;
    const bodySites = sites();
    if (direct) {
      collectCallback(call.arguments[2], bodySites);
    } else if (object) {
      // Local wrappers pass registration literals through to test().
      for (const property of object.properties) {
        if (!ts.isPropertyAssignment(property)) continue;
        const key = propertyName(property.name);
        if (key !== "run" && !isPlatform(key)) continue;
        collectCallback(property.initializer, bodySites, key === "run" ? undefined : key);
      }
    }
    if (bodySites.checks.length || bodySites.calls.length) scan.tests.push({ title, id, ...bodySites });
  }

  function visitRegistration(node: ts.Node) {
    if (ts.isFunctionLike(node)) return;
    if (ts.isCallExpression(node)) registration(node);
    ts.forEachChild(node, visitRegistration);
  }
  visitRegistration(tree);
  // Imports can expose dozens of helpers. Only walk those reached through
  // calls from a registered body. Keep the entry call line for source jumps.
  function inspectHelper(name: string, body: ts.Node | undefined) {
    if (!body) return;
    const helper = sites();
    collectBody(body, helper);
    if (helper.checks.length || helper.calls.length) scan.helpers.set(name, helper);
  }
  function exportBinding(name: string, local: ts.ModuleExportName, module?: string) {
    if (!module && ts.isIdentifier(local)) {
      const call = helperCall(local, undefined, false);
      if (call) {
        scan.exports.set(name, { module: call.module, name: call.name });
        return;
      }
    }
    scan.exports.set(name, { module, name: local.text });
  }

  for (const statement of tree.statements) {
    if (ts.isExportDeclaration(statement) && !statement.isTypeOnly) {
      const module = literalString(statement.moduleSpecifier);
      if (!statement.exportClause && module) scan.exportStars.push(module);
      if (statement.exportClause && ts.isNamedExports(statement.exportClause)) {
        for (const item of statement.exportClause.elements) {
          if (!item.isTypeOnly) exportBinding(item.name.text, item.propertyName ?? item.name, module);
        }
      }
    } else if (ts.isFunctionDeclaration(statement)) {
      const name = statement.name?.text ?? "default";
      inspectHelper(name, statement.body);
      if (statement.modifiers?.some(modifier => modifier.kind === ts.SyntaxKind.ExportKeyword)) {
        const isDefault = statement.modifiers.some(modifier => modifier.kind === ts.SyntaxKind.DefaultKeyword);
        scan.exports.set(isDefault ? "default" : name, { name });
      }
    } else if (ts.isExportAssignment(statement)) {
      if (ts.isIdentifier(statement.expression)) exportBinding("default", statement.expression);
      else {
        inspectHelper("default", callbackBody(statement.expression));
        scan.exports.set("default", { name: "default" });
      }
    } else if (ts.isVariableStatement(statement)) {
      for (const decl of statement.declarationList.declarations) {
        if (!ts.isIdentifier(decl.name)) continue;
        inspectHelper(decl.name.text, callbackBody(decl.name));
        if (statement.modifiers?.some(modifier => modifier.kind === ts.SyntaxKind.ExportKeyword)) {
          scan.exports.set(decl.name.text, { name: decl.name.text });
        }
      }
    }
  }

  // Unresolved helpers stay unknown for importers. Never guess a passing
  // check from a computed title or a function registered at runtime.
  function visitRemaining(node: ts.Node) {
    if (ts.isCallExpression(node) && !bound.has(node)) {
      const check = readCheck(node);
      if (check) scan.file.push({ ...check, dynamic: true });
    }
    ts.forEachChild(node, visitRemaining);
  }
  visitRemaining(tree);
  return scan;
}
