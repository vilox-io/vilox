import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";
import ts from "typescript";

export interface ReplayInputs {
  paths: string[];
  dynamicLines: number[];
  otherLiterals: string[];
}

// Bind identifiers within this source only. Publishing must never evaluate
// the project, resolve its modules or run author registration.
export function replayInputs(file: string, source: string): ReplayInputs {
  const options: ts.CompilerOptions = {
    target: ts.ScriptTarget.ES2023, allowJs: true, noLib: true, noResolve: true, types: [],
  };
  const tree = ts.createSourceFile(file, source, ts.ScriptTarget.ES2023, true);
  const host = ts.createCompilerHost(options);
  host.getSourceFile = name => name === file ? tree : undefined;
  const checker = ts.createProgram([file], options, host).getTypeChecker();
  const inputs: ReplayInputs = { paths: [], dynamicLines: [], otherLiterals: [] };

  function isNetwork(receiver: ts.Expression): boolean {
    if (ts.isPropertyAccessExpression(receiver) && receiver.name.text === "net") {
      const declaration = checker.getSymbolAtLocation(receiver.expression)?.valueDeclaration;
      return !!declaration && ts.isParameter(declaration);
    }
    if (!ts.isIdentifier(receiver)) return false;
    const binding = checker.getSymbolAtLocation(receiver)?.valueDeclaration;
    return !!binding && ts.isBindingElement(binding) && ts.isParameter(binding.parent.parent)
      && (binding.propertyName ?? binding.name).getText(tree) === "net";
  }

  function visit(node: ts.Node): void {
    if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)
        && node.expression.name.text === "replay") {
      if (isNetwork(node.expression.expression)) {
        const arg = node.arguments[0];
        if (arg && ts.isStringLiteralLike(arg)) inputs.paths.push(arg.text);
        else inputs.dynamicLines.push(tree.getLineAndCharacterOfPosition(node.getStart(tree)).line + 1);
      }
      // replay paths are workspace-relative, including "./...". Never let
      // the case-relative path heuristic pick a second file for this call.
      return;
    }
    if (ts.isStringLiteralLike(node) && (node.text.includes("/") || node.text.startsWith(".")))
      inputs.otherLiterals.push(node.text);
    ts.forEachChild(node, visit);
  }
  visit(tree);
  return inputs;
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  console.log(JSON.stringify(replayInputs(process.argv[2], readFileSync(0, "utf8"))));
}
