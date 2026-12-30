import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";
import ts from "typescript";

export interface ReplayInputs {
  imports: string[];
  dynamicImports: number[];
  mocks: { name: string; response?: string }[];
  dynamicMocks: number[];
  snapshots: string[];
  paths: string[];
  dynamicLines: number[];
  otherLiterals: string[];
}

// Bind each authored file once. Static publication must never import a user's
// modules or run registration code.
export function parseAuthoredSource(file: string, source: string) {
  const options: ts.CompilerOptions = {
    target: ts.ScriptTarget.ES2023, allowJs: true, noLib: true, noResolve: true, types: [],
  };
  const tree = ts.createSourceFile(file, source, ts.ScriptTarget.ES2023, true);
  const host = ts.createCompilerHost(options);
  host.getSourceFile = name => name === file ? tree : undefined;
  const checker = ts.createProgram([file], options, host).getTypeChecker();
  return { tree, checker };
}

export type AuthoredSource = ReturnType<typeof parseAuthoredSource>;

export function importedName(node: ts.Expression, checker: ts.TypeChecker): string {
  if (ts.isPropertyAccessExpression(node)) {
    const namespace = checker.getSymbolAtLocation(node.expression)?.declarations?.[0];
    if (!namespace || !ts.isNamespaceImport(namespace)) return "";
    const source = namespace.parent.parent.moduleSpecifier;
    return ts.isStringLiteral(source) && source.text === "@vilox/test" ? node.name.text : "";
  }
  if (!ts.isIdentifier(node)) return "";
  const declaration = checker.getSymbolAtLocation(node)?.declarations?.[0];
  if (!declaration || !ts.isImportSpecifier(declaration)) return "";
  const source = declaration.parent.parent.parent.moduleSpecifier;
  if (!ts.isStringLiteral(source) || source.text !== "@vilox/test") return "";
  return (declaration.propertyName ?? declaration.name).text;
}

export function contextChannel(receiver: ts.Expression, channel: string, checker: ts.TypeChecker): boolean {
  function isParameter(node: ts.Expression | undefined) {
    const decl = node && checker.getSymbolAtLocation(node)?.valueDeclaration;
    return !!decl && ts.isParameter(decl);
  }
  function channelAccess(node: ts.Expression | undefined) {
    return !!node && ts.isPropertyAccessExpression(node) && node.name.text === channel && isParameter(node.expression);
  }
  if (!ts.isIdentifier(receiver)) return channelAccess(receiver);
  const binding = checker.getSymbolAtLocation(receiver)?.valueDeclaration;
  if (!binding) return false;
  if (ts.isVariableDeclaration(binding)) {
    return !!(binding.parent.flags & ts.NodeFlags.Const) && channelAccess(binding.initializer);
  }
  if (!ts.isBindingElement(binding) || (binding.propertyName ?? binding.name).getText() !== channel) return false;
  const owner = binding.parent.parent;
  return ts.isParameter(owner) || (ts.isVariableDeclaration(owner)
    && !!(owner.parent.flags & ts.NodeFlags.Const) && isParameter(owner.initializer));
}

export function replayInputs({ tree, checker }: AuthoredSource): ReplayInputs {
  const inputs: ReplayInputs = {
    imports: [], dynamicImports: [], mocks: [], dynamicMocks: [], snapshots: [],
    paths: [], dynamicLines: [], otherLiterals: [],
  };
  const lineOf = (node: ts.Node) => tree.getLineAndCharacterOfPosition(node.getStart(tree)).line + 1;

  function literalArgument(value?: ts.Expression) {
    if (!value || !ts.isIdentifier(value)) return value;
    const decl = checker.getSymbolAtLocation(value)?.valueDeclaration;
    if (decl && ts.isVariableDeclaration(decl) && (decl.parent.flags & ts.NodeFlags.Const)) return decl.initializer;
    return value;
  }

  function visit(node: ts.Node): void {
    if (ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) {
      const spec = node.moduleSpecifier;
      if (spec && ts.isStringLiteralLike(spec) && spec.text.startsWith(".")) inputs.imports.push(spec.text);
      return;
    }
    if (ts.isPropertyAssignment(node) && (ts.isIdentifier(node.name) || ts.isStringLiteralLike(node.name))
      && node.name.text === "expectedSnapshotPath" && ts.isStringLiteralLike(node.initializer)) {
      inputs.snapshots.push(node.initializer.text);
    }
    if (ts.isCallExpression(node)) {
      const callee = node.expression;
      const arg = literalArgument(node.arguments[0]);
      if (callee.kind === ts.SyntaxKind.ImportKeyword || (ts.isIdentifier(callee) && callee.text === "require")) {
        if (!arg || !ts.isStringLiteralLike(arg)) inputs.dynamicImports.push(lineOf(node));
        else if (arg.text.startsWith(".")) inputs.imports.push(arg.text);
        return;
      }
      const method = ts.isPropertyAccessExpression(callee) ? callee.name.text : "";
      const network = ts.isPropertyAccessExpression(callee) && (method === "mock" || method === "replay")
        && contextChannel(callee.expression, "net", checker);
      if (network && method === "mock") {
        if (arg && ts.isStringLiteralLike(arg)) {
          const response = literalArgument(node.arguments[1]);
          inputs.mocks.push({ name: arg.text, response: response && ts.isStringLiteralLike(response) ? response.text : undefined });
        } else if (!arg || !ts.isArrayLiteralExpression(arg)) {
          inputs.dynamicMocks.push(lineOf(node));
        }
      }
      const dataFile = ts.isPropertyAccessExpression(callee) && (method === "json" || method === "csv")
        && importedName(callee.expression, checker) === "data";
      if ((network && method === "replay") || dataFile || importedName(callee, checker) === "asset") {
        if (arg && ts.isStringLiteralLike(arg)) inputs.paths.push(arg.text);
        else inputs.dynamicLines.push(lineOf(node));
        // SDK asset and replay paths are workspace-relative, including "./".
        return;
      }
    }
    if (ts.isStringLiteralLike(node) && !node.text.includes("://")
        && (node.text.includes("/") || node.text.startsWith("."))) {
      inputs.otherLiterals.push(node.text);
    }
    ts.forEachChild(node, visit);
  }
  visit(tree);
  inputs.otherLiterals = [...new Set(inputs.otherLiterals)];
  return inputs;
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  const source = parseAuthoredSource(process.argv[2], readFileSync(0, "utf8"));
  console.log(JSON.stringify(replayInputs(source)));
}
