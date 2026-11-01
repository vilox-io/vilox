import {CollectionValidationError} from "./author-error.js";
// esbuild removes TypeScript syntax; Acorn then supplies an ESTree for binding
// analysis. Only references to this SDK's imports (including local reexports)
// are asset declarations. Ordinary functions named asset/data are ignored.
export type SyntaxNode = { type: string; [key: string]: any };
type Binding =
  | { kind: "asset" | "data" | "dataRead" }
  | { kind: "namespace"; module: string }
  | { kind: "import"; module: string; name: string }
  | { kind: "alias"; expression: SyntaxNode; scope: Scope };
interface Scope {
  parent?: Scope;
  bindings: Map<string, Binding | undefined>;
}
export interface SourceModule {
  tree: SyntaxNode;
  imports: Map<string, string>;
  scope: Scope;
}
function children(node: SyntaxNode): SyntaxNode[] {
  return Object.values(node).flatMap((value) =>
    Array.isArray(value)
      ? value.filter((child) => child && typeof child.type === "string")
      : value && typeof value === "object" && typeof value.type === "string"
        ? [value]
        : [],
  );
}
function lookup(scope: Scope, name: string): Binding | undefined {
  for (let current: Scope | undefined = scope; current; current = current.parent)
    if (current.bindings.has(name)) return current.bindings.get(name);
}
function declarePattern(pattern: SyntaxNode | null, scope: Scope, binding?: Binding) {
  if (!pattern) return;
  if (pattern.type === "Identifier") scope.bindings.set(pattern.name, binding);
  else if (pattern.type === "RestElement") declarePattern(pattern.argument, scope);
  else if (pattern.type === "AssignmentPattern") declarePattern(pattern.left, scope, binding);
  else if (pattern.type === "ObjectPattern")
    for (const property of pattern.properties) {
      const member: Binding | undefined = binding?.kind === "alias" && property.type !== "RestElement"
        ? { kind: "alias", expression: { type: "MemberExpression", object: binding.expression, property: property.key, computed: property.computed || property.key.type === "Literal" }, scope: binding.scope }
        : undefined;
      declarePattern(property.type === "RestElement" ? property.argument : property.value, scope, member);
    }
  else if (pattern.type === "ArrayPattern")
    for (const element of pattern.elements) declarePattern(element, scope);
}
function declareStatements(nodes: SyntaxNode[], scope: Scope, functionScope: Scope) {
  for (const raw of nodes) {
    const node = raw.type === "ExportNamedDeclaration" ? raw.declaration : raw;
    if (!node) continue;
    if (node.type === "VariableDeclaration") {
      for (const declaration of node.declarations)
        declarePattern(declaration.id, node.kind === "var" ? functionScope : scope,
          node.kind === "const" && declaration.init
            ? { kind: "alias", expression: declaration.init, scope }
            : undefined);
    } else if (node.type === "FunctionDeclaration" || node.type === "ClassDeclaration") {
      if (node.id) scope.bindings.set(node.id.name, undefined);
    }
  }
}
function hoistVars(node: SyntaxNode, scope: Scope) {
  if (["FunctionDeclaration", "FunctionExpression", "ArrowFunctionExpression", "ClassDeclaration", "ClassExpression", "StaticBlock"].includes(node.type)) return;
  if (node.type === "VariableDeclaration" && node.kind === "var")
    for (const declaration of node.declarations) declarePattern(declaration.id, scope);
  for (const child of children(node)) hoistVars(child, scope);
}
function staticString(node: SyntaxNode | undefined, scope: Scope, seen = new Set<Binding>()): string | undefined {
  if (!node) return;
  if (node.type === "Literal" && typeof node.value === "string") return node.value;
  if (node.type === "Identifier") {
    const binding = lookup(scope, node.name);
    if (binding?.kind === "alias" && !seen.has(binding))
      return staticString(binding.expression, binding.scope, new Set([...seen, binding]));
  }
  if (node.type === "BinaryExpression" && node.operator === "+") {
    const left = staticString(node.left, scope, seen), right = staticString(node.right, scope, seen);
    if (left !== undefined && right !== undefined) return left + right;
  }
  if (node.type === "TemplateLiteral") {
    let text = node.quasis[0].value.cooked;
    for (let i = 0; i < node.expressions.length; i++) {
      const value = staticString(node.expressions[i], scope, seen);
      if (value === undefined) return;
      text += value + node.quasis[i + 1].value.cooked;
    }
    return text;
  }
}
export function frozenAssetReferences(modules: Map<string, SourceModule>) {
  for (const module of modules.values()) {
    hoistVars(module.tree, module.scope);
    declareStatements(module.tree.body, module.scope, module.scope);
    for (const node of module.tree.body) {
      if (node.type !== "ImportDeclaration") continue;
      const target = module.imports.get(node.source.value);
      for (const specifier of node.specifiers) {
        const binding: Binding | undefined = target
          ? specifier.type === "ImportNamespaceSpecifier"
            ? { kind: "namespace", module: target }
            : { kind: "import", module: target, name: specifier.type === "ImportDefaultSpecifier" ? "default" : specifier.imported.name ?? specifier.imported.value }
          : undefined;
        module.scope.bindings.set(specifier.local.name, binding);
      }
    }
  }
  function exported(file: string, name: string, seen: Set<Binding | string>): Binding | undefined {
    const key = file + "\0" + name;
    if (seen.has(key)) return;
    seen = new Set([...seen, key]);
    if (file === "@vilox/test") {
      if (name === "asset" || name === "data") return { kind: name };
      return;
    }
    const module = modules.get(file);
    if (!module) return;
    for (const node of module.tree.body) {
      if (node.type === "ExportNamedDeclaration") {
        for (const specifier of node.specifiers ?? []) {
          if ((specifier.exported.name ?? specifier.exported.value) !== name) continue;
          if (node.source) {
            const target = module.imports.get(node.source.value);
            return target ? exported(target, specifier.local.name ?? specifier.local.value, seen) : undefined;
          }
          return resolveBinding(lookup(module.scope, specifier.local.name), seen);
        }
        if (node.declaration?.type === "VariableDeclaration")
          for (const declaration of node.declaration.declarations)
            if (declaration.id.type === "Identifier" && declaration.id.name === name)
              return resolveBinding(lookup(module.scope, name), seen);
      } else if (node.type === "ExportDefaultDeclaration" && name === "default") {
        return expressionBinding(node.declaration, module.scope, seen);
      } else if (node.type === "ExportAllDeclaration") {
        const target = module.imports.get(node.source.value);
        if (!target) continue;
        if (node.exported && (node.exported.name ?? node.exported.value) === name) return { kind: "namespace", module: target };
        if (!node.exported) {
          const value = exported(target, name, seen);
          if (value) return value;
        }
      }
    }
  }
  function resolveBinding(binding: Binding | undefined, seen: Set<Binding | string>): Binding | undefined {
    if (!binding || seen.has(binding)) return;
    seen = new Set([...seen, binding]);
    if (binding.kind === "import") return exported(binding.module, binding.name, seen);
    if (binding.kind === "alias") return expressionBinding(binding.expression, binding.scope, seen);
    return binding;
  }
  function expressionBinding(node: SyntaxNode, scope: Scope, seen = new Set<Binding | string>()): Binding | undefined {
    if (node.type === "ChainExpression") return expressionBinding(node.expression, scope, seen);
    if (node.type === "Identifier") return resolveBinding(lookup(scope, node.name), seen);
    if (node.type === "MemberExpression") {
      const object = expressionBinding(node.object, scope, seen);
      const name = node.computed ? staticString(node.property, scope) : node.property.name;
      if (object?.kind === "namespace" && name) return exported(object.module, name, seen);
      if (object?.kind === "data" && (name === "csv" || name === "json")) return { kind: "dataRead" };
    }
  }
  const literals = new Set<string>(), dynamic: string[] = [];
  function assetValue(value: Binding | undefined, seen = new Set<string>()): boolean {
    if (!value) return false;
    if (["asset", "dataRead", "data"].includes(value.kind)) return true;
    if (value.kind !== "namespace" || seen.has(value.module)) return false;
    if (value.module === "@vilox/test") return true;
    const module = modules.get(value.module);
    if (!module) return false;
    seen = new Set([...seen, value.module]);
    const names = new Set(["asset", "data", "default", ...module.scope.bindings.keys()]);
    for (const node of module.tree.body)
      for (const specifier of node.specifiers ?? [])
        if (specifier.exported) names.add(specifier.exported.name ?? specifier.exported.value);
    return [...names].some((name) => assetValue(exported(value.module, name, new Set()), seen));
  }
  function walk(node: SyntaxNode, scope: Scope, functionScope: Scope, file: string) {
    if (node.type === "ImportDeclaration") return;
    if (["FunctionDeclaration", "FunctionExpression", "ArrowFunctionExpression"].includes(node.type)) {
      const local: Scope = { parent: scope, bindings: new Map() };
      for (const parameter of node.params) declarePattern(parameter, local);
      if (node.id) local.bindings.set(node.id.name, undefined);
      hoistVars(node.body, local);
      for (const parameter of node.params) walk(parameter, local, local, file);
      walk(node.body, local, local, file);
      return;
    }
    if (node.type === "BlockStatement") {
      const local: Scope = { parent: scope, bindings: new Map() };
      declareStatements(node.body, local, functionScope);
      for (const child of node.body) walk(child, local, functionScope, file);
      return;
    }
    if (node.type === "ClassDeclaration" || node.type === "ClassExpression") {
      const local: Scope = { parent: scope, bindings: new Map() };
      if (node.id) local.bindings.set(node.id.name, undefined);
      if (node.superClass) walk(node.superClass, local, functionScope, file);
      walk(node.body, local, functionScope, file);
      return;
    }
    if (node.type === "StaticBlock") {
      const local: Scope = { parent: scope, bindings: new Map() };
      for (const child of node.body) hoistVars(child, local);
      declareStatements(node.body, local, local);
      for (const child of node.body) walk(child, local, local, file);
      return;
    }
    if (["ForStatement", "ForInStatement", "ForOfStatement", "CatchClause", "SwitchStatement"].includes(node.type)) {
      const local: Scope = { parent: scope, bindings: new Map() };
      if (node.param) declarePattern(node.param, local);
      declareStatements([node.init, node.left].filter(Boolean), local, functionScope);
      if (node.type === "SwitchStatement")
        declareStatements(node.cases.flatMap((branch: SyntaxNode) => branch.consequent), local, functionScope);
      if (node.type === "SwitchStatement") {
        walk(node.discriminant, scope, functionScope, file);
        for (const branch of node.cases) walk(branch, local, functionScope, file);
      } else for (const child of children(node)) walk(child, local, functionScope, file);
      return;
    }
    if (node.type === "CallExpression") {
      const callee = expressionBinding(node.callee, scope);
      if (callee && ["asset", "dataRead"].includes(callee.kind)) {
        const path = staticString(node.arguments[0], scope);
        if (path === undefined) dynamic.push(file);
        else literals.add(path);
      }
      // Passing an SDK reader to user code escapes static call analysis. The
      // author must declare the complete data closure instead of discovering
      // missing files only after a device has already been reserved.
      if (node.arguments.some((argument: SyntaxNode) => assetValue(expressionBinding(argument, scope)))) dynamic.push(file);
      if (node.callee.type === "MemberExpression" && node.callee.computed && staticString(node.callee.property, scope) === undefined && assetValue(expressionBinding(node.callee.object, scope))) dynamic.push(file);
    }
    if (node.type === "VariableDeclaration" && node.kind !== "const" && node.declarations.some((declaration: SyntaxNode) => declaration.init && assetValue(expressionBinding(declaration.init, scope)))) dynamic.push(file);
    if ((node.type === "AssignmentExpression" || node.type === "AssignmentPattern") && assetValue(expressionBinding(node.right, scope))) dynamic.push(file);
    if (node.type === "ReturnStatement" && node.argument && assetValue(expressionBinding(node.argument, scope))) dynamic.push(file);
    if (node.type === "ObjectExpression" && node.properties.some((property: SyntaxNode) => property.value && assetValue(expressionBinding(property.value, scope)))) dynamic.push(file);
    if (node.type === "ArrayExpression" && node.elements.some((element: SyntaxNode) => element && assetValue(expressionBinding(element, scope)))) dynamic.push(file);
    if (node.type === "SpreadElement" && assetValue(expressionBinding(node.argument, scope))) dynamic.push(file);
    for (const child of children(node)) walk(child, scope, functionScope, file);
  }
  for (const [file, module] of modules) walk(module.tree, module.scope, module.scope, file);
  return { literals, dynamic };
}
