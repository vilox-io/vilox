#!/usr/bin/env node
import { build, transform, type Loader } from "esbuild";
import { parse } from "acorn";
import { mkdir, readFile, writeFile, realpath, stat } from "node:fs/promises";
import { resolve, relative, sep, dirname } from "node:path";
import { pathToFileURL, fileURLToPath } from "node:url";
import { createHash } from "node:crypto";
import { registerHooks } from "node:module";
import {
  flowToTS,
  flowOptions,
  finalizeRegistrations,
  asset,
  installRuntime,
  hash,
  executeRegistration,
  parseFlow,
  executeFlow,
  test,
  VERSION,
  type Asset,
  type Registration,
  type Runtime,
  type TestOptions,
} from "./index.js";
import { flowSelectorSources, bindFlowAsset } from "./selector.js";
import type { Selector } from "./generated/protocol.js";
import { PROTOCOL_VERSION } from "./generated/protocol.js";
import { verifyRuntimeManifest } from "./runtime-identity.js";
import { checkedJSONValue, parseJSON } from "./json.js";
// Frozen author modules reference the SDK supplied by this verified Worker.
// Bundling a second SDK creates different Locator/Agent class identities and
// runtime-local state. The opaque specifier keeps snapshots relocatable while
// the bootstrap/runtime hashes bind the one actual implementation.
const authorRuntimeSpecifier = "vilox:author-runtime";
registerHooks({ resolve(specifier, context, nextResolve) {
  if (specifier === authorRuntimeSpecifier)
    return { url: new URL("index.js", import.meta.url).href, shortCircuit: true };
  return nextResolve(specifier, context);
} });
interface ManifestTest {
  testId: string;
  title: string;
  file: string;
  lineHash: string;
  hash: string;
  options: TestOptions;
  row?: Record<string, string>;
}
interface FlowSelectorDeclaration {
  kind: "asset" | "inline";
  sourceHash: string;
  path?: string;
  source?: string;
  selectors: Selector[];
}
interface Snapshot {
  version: string;
  protocolVersion: string;
  runtimeHash: string;
  bundle: string;
  bundleHash: string;
  manifest: ManifestTest[];
  assets: Record<string, Asset>;
  config: Record<string, unknown>;
  sourceGraph: Record<string, string>;
  flowSelectors: FlowSelectorDeclaration[];
  hash: string;
}

// esbuild removes TypeScript syntax; Acorn then supplies an ESTree for binding
// analysis. Only references to this SDK's imports (including local reexports)
// are asset declarations. Ordinary functions named asset/flow/data are ignored.
type SyntaxNode = { type: string; [key: string]: any };
type Binding =
  | { kind: "asset" | "flow" | "data" | "dataRead" }
  | { kind: "namespace"; module: string }
  | { kind: "import"; module: string; name: string }
  | { kind: "alias"; expression: SyntaxNode; scope: Scope };
interface Scope {
  parent?: Scope;
  bindings: Map<string, Binding | undefined>;
}
interface SourceModule {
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
function frozenAssetReferences(modules: Map<string, SourceModule>) {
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
    if (file === "@vilox/wright") {
      if (name === "asset" || name === "flow" || name === "data") return { kind: name };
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
  const literals = new Map<string, boolean>(), dynamic: string[] = [];
  function assetValue(value: Binding | undefined, seen = new Set<string>()): boolean {
    if (!value) return false;
    if (["asset", "flow", "dataRead", "data"].includes(value.kind)) return true;
    if (value.kind !== "namespace" || seen.has(value.module)) return false;
    if (value.module === "@vilox/wright") return true;
    const module = modules.get(value.module);
    if (!module) return false;
    seen = new Set([...seen, value.module]);
    const names = new Set(["asset", "flow", "data", "default", ...module.scope.bindings.keys()]);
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
      if (callee && ["asset", "flow", "dataRead"].includes(callee.kind)) {
        const path = staticString(node.arguments[0], scope);
        if (path === undefined) dynamic.push(file);
        else literals.set(path, literals.get(path) === true || callee.kind === "flow");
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
const abort = new AbortController();
process.on("SIGTERM", () => abort.abort());
process.on("SIGINT", () => abort.abort());
async function readJSON(path: string) {
  return parseJSON(await readFile(path, "utf8"));
}
async function rootPath(root: string, path: string) {
  const full = await realpath(resolve(root, path));
  const rel = relative(root, full);
  if (rel === ".." || rel.startsWith(".." + sep))
    throw new Error("Source escapes author workspace");
  return full;
}
async function runtimeHash() {
  const meta = await verifyRuntimeManifest(fileURLToPath(new URL("..", import.meta.url)));
  if (meta.protocolVersion !== PROTOCOL_VERSION) throw new Error("RUNTIME_MANIFEST_INVALID");
  return meta.sdkHash;
}
function manifest(t: Registration): ManifestTest {
  return {
    testId: t.id,
    title: t.title,
    file: t.file,
    lineHash: t.lineHash,
    hash: t.hash,
    options: t.options,
    row: t.row,
  };
}
function mockScopesFrom(source: unknown, field: "mockScopes" | "scopes"): Record<string, unknown> | undefined {
  if (!source || typeof source !== "object" || Array.isArray(source))
    throw new Error(field === "scopes" ? "INVALID_MOCKSET" : "INVALID_MOCK_CONFIG");
  if (Object.hasOwn(source, "rules")) throw new Error("UNSCOPED_MOCK_RULES_UNSUPPORTED");
  if (!Object.hasOwn(source, field)) return;
  const scopes = (source as Record<string, unknown>)[field];
  if (!scopes || typeof scopes !== "object" || Array.isArray(scopes))
    throw new Error("INVALID_MOCK_SCOPES");
  // Validate each source before merging so a later override cannot hide an
  // invalid container. Engine validates complete rules after substituting vars.
  for (const [scope, rules] of Object.entries(scopes)) {
    if (!scope.trim() || !Array.isArray(rules) || rules.some(rule =>
      !rule || typeof rule !== "object" || Array.isArray(rule)))
      throw new Error("INVALID_MOCK_SCOPES");
  }
  // Check each source before precedence merging can hide a lossy value.
  JSON.stringify(scopes, checkedJSONValue);
  return scopes as Record<string, unknown>;
}
export async function collect(inputPath: string, outputPath: string) {
  const sdkHash = await runtimeHash();
  const verifiedSDKs = new Set<string>();
  const input = (await readJSON(inputPath)) as {
    root: string;
    entryPoints: string[];
    config?: Record<string, unknown>;
    flowSource?: string;
    flowInputs?: Record<string, string>;
  };
  const root = await realpath(input.root);
  const entries = await Promise.all(
    input.entryPoints.map((p) => rootPath(root, p)),
  );
  if (entries.length === 0 && !input.flowSource)
    throw new Error("No test entries");
  const out = resolve(outputPath);
  await mkdir(dirname(out), { recursive: true });
  const modulePath = out + ".collect.mjs";
  const r: Runtime = {
    mode: "collect",
    root,
    tests: [],
    assets: {},
    currentFile: "",
    signal: abort.signal,
    fenced: false,
    frozen: false,
  };
  installRuntime(r);
  const sourceModules = new Map<string, SourceModule>();
  const sdkDirectory = dirname(fileURLToPath(new URL("index.js", import.meta.url)));
  let imports = entries.map((p) => `import ${JSON.stringify(p)};`).join("\n");
  if (input.flowSource) {
    if(entries.length>0) throw new Error("COLLECTION_SOURCE_KIND_AMBIGUOUS");
    const d = parseFlow(input.flowSource);
    r.assets["case.flow.yaml"] = {
      path: "case.flow.yaml",
      hash: hash(input.flowSource),
      base64: Buffer.from(input.flowSource).toString("base64"),
    };
    bindFlowAsset(r, "case.flow.yaml", input.flowSource);
    imports = `import {test,flow} from ${JSON.stringify(authorRuntimeSpecifier)};test(${JSON.stringify(d.case)},${JSON.stringify(flowOptions(d))},async()=>{await flow('case.flow.yaml',${JSON.stringify(input.flowInputs ?? {})})});`;
  }
  const configPath = resolve(root, "vilox.config.ts");
  try {
    await stat(configPath);
    await rootPath(root, "vilox.config.ts");
    imports += `\nimport __viloxConfig from ${JSON.stringify(configPath)};globalThis[Symbol.for('dev.vilox.author.runtime')].projectConfig=__viloxConfig;`;
  } catch (e) {
    if ((e as NodeJS.ErrnoException).code !== "ENOENT") throw e;
  }
  const result = await build({
    absWorkingDir: root,
    stdin: {
      contents: imports,
      resolveDir: root,
      sourcefile: "vilox-collection-entry.ts",
      loader: "ts",
    },
    outfile: modulePath,
    bundle: true,
    platform: "node",
    format: "esm",
    write: false,
    metafile: true,
    sourcemap: false,
    banner: {
      js: "import { createRequire as __viloxCreateRequire } from 'node:module'; const require = __viloxCreateRequire(import.meta.url);",
    },
    plugins: [
      {
        name: "vilox-register-source",
        setup(b) {
          b.onResolve({ filter: /^vilox:author-runtime$/ }, () => ({ path: authorRuntimeSpecifier, external: true }));
          b.onResolve({ filter: /^@vilox\/wright$/ }, async (args) => {
            if (args.pluginData?.viloxSDKResolving) return;
            const resolved = await b.resolve(args.path, {
              resolveDir: args.resolveDir,
              kind: args.kind,
              pluginData: { viloxSDKResolving: true },
            });
            if (resolved.errors.length) return { errors: resolved.errors };
            const sdkEntry = await realpath(resolved.path);
            const packageRoot = dirname(dirname(sdkEntry));
            if (sdkEntry !== resolve(packageRoot, "dist/index.js")) throw new Error("AUTHOR_SDK_RUNTIME_MISMATCH");
            if (!verifiedSDKs.has(packageRoot)) {
              const sdk = await verifyRuntimeManifest(packageRoot, false);
              if (sdk.sdkHash !== sdkHash || sdk.protocolVersion !== PROTOCOL_VERSION)
                throw new Error("AUTHOR_SDK_RUNTIME_MISMATCH");
              verifiedSDKs.add(packageRoot);
            }
            return { path: authorRuntimeSpecifier, external: true };
          });
          b.onLoad({ filter: /\.[cm]?[jt]sx?$/ }, async (args) => {
            if (args.path.startsWith(sdkDirectory + sep)) return;
            const text = await readFile(args.path, "utf8");
            const loader: Loader = /\.tsx$/.test(args.path) ? "tsx" : /\.jsx$/.test(args.path) ? "jsx" : /\.[cm]?ts$/.test(args.path) ? "ts" : "js";
            const javascript = await transform(text, { loader, format: "esm", target: "esnext", sourcefile: args.path });
            const tree = parse(javascript.code, { ecmaVersion: "latest", sourceType: "module" }) as unknown as SyntaxNode;
            const imports = new Map<string, string>();
            for (const node of tree.body) {
              if (!node.source || typeof node.source.value !== "string") continue;
              if (node.source.value === "@vilox/wright") imports.set(node.source.value, "@vilox/wright");
              else {
                const dependency = await b.resolve(node.source.value, { resolveDir: dirname(args.path), kind: "import-statement" });
                if (!dependency.errors.length && !dependency.external) imports.set(node.source.value, dependency.path);
              }
            }
            sourceModules.set(args.path, { tree, imports, scope: { bindings: new Map() } });
            return {
              contents:
                `globalThis[Symbol.for('dev.vilox.author.runtime')].currentFile=${JSON.stringify(relative(root, args.path))};\n` +
                text,
              loader,
            };
          });
        },
      },
    ],
  });
  const references = frozenAssetReferences(sourceModules);
  for (const [path, isFlow] of references.literals) {
    const bytes = asset(path);
    if (isFlow) {
      const source = bytes.toString("utf8");
      parseFlow(source);
      bindFlowAsset(r, path, source);
    }
  }
  const bytes = result.outputFiles.find((f) => f.path === modulePath)?.contents;
  if (!bytes) throw new Error("Bundle missing");
  await writeFile(modulePath, bytes, { mode: 0o600 });
  await import(pathToFileURL(modulePath).href);
  const sourceGraph: Record<string, string> = {};
  for (const p of Object.keys(result.metafile.inputs)) {
    const full = resolve(root, p);
    if (p === "vilox-collection-entry.ts") continue;
    sourceGraph[p] = hash(await readFile(full));
  }
  const suppliedConfig = input.config === undefined ? {} : input.config;
  const projectConfig = r.projectConfig === undefined ? {} : r.projectConfig;
  const declaredProjectScopes = mockScopesFrom(projectConfig, "mockScopes");
  const suppliedMockScopes = mockScopesFrom(suppliedConfig, "mockScopes");
  const frozenConfig = { ...projectConfig, ...suppliedConfig };
  if (declaredProjectScopes || suppliedMockScopes) {
    frozenConfig.mockScopes = { ...(declaredProjectScopes ?? {}), ...(suppliedMockScopes ?? {}) };
  }
  JSON.stringify(frozenConfig, (_, value) => {
    if (typeof value === "function")
      throw new Error(
        "Project config functions must be evaluated during collection",
      );
    return checkedJSONValue("", value);
  });
  const declaredAssets = frozenConfig.assets;
  if (declaredAssets !== undefined && (!Array.isArray(declaredAssets) || declaredAssets.some((path) => typeof path !== "string")))
    throw new Error("INVALID_EXPLICIT_ASSET_CLOSURE");
  if (references.dynamic.length && (!Array.isArray(declaredAssets) || declaredAssets.length === 0))
    throw new Error("DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS");
  for (const path of (declaredAssets as string[] | undefined) ?? []) {
    asset(path);
  }
  const network = frozenConfig.network as { mockset?: string } | undefined;
  if (network?.mockset) {
    const mockset = JSON.parse(
      JSON.stringify(
        (await import("yaml")).default.parse(
          asset(network.mockset).toString("utf8"),
        ), checkedJSONValue,
      ),
    ) as unknown;
    const projectScopes = mockScopesFrom(mockset, "scopes");
    if (projectScopes) {
      frozenConfig.mockScopes = { ...(frozenConfig.mockScopes as Record<string, unknown> | undefined ?? {}), ...projectScopes, ...(suppliedMockScopes ?? {}) };
    }
  }
  finalizeRegistrations(frozenConfig);
  // Static flow(asset) calls and parseFlow during module evaluation use the
  // same compiler ledger. Runtime-only inlineFlow bodies are not claimed here.
  const flowSelectors = flowSelectorSources(r).flatMap<FlowSelectorDeclaration>(value => value.assetPaths.length
    ? value.assetPaths.map(path => ({ kind: "asset" as const, path, sourceHash: value.sourceHash, selectors: value.selectors }))
    : [{ kind: "inline" as const, source: value.source, sourceHash: value.sourceHash, selectors: value.selectors }]);
  const data: Omit<Snapshot, "hash"> = {
    version: VERSION,
    protocolVersion: PROTOCOL_VERSION,
    runtimeHash: sdkHash,
    bundle: Buffer.from(bytes).toString("base64"),
    bundleHash: hash(bytes),
    manifest: r.tests.map(manifest),
    assets: r.assets,
    config: frozenConfig,
    sourceGraph,
    flowSelectors,
  };
  if (data.manifest.length === 0) throw new Error("No registered tests");
  const value = { ...data, hash: hash(JSON.stringify(data, checkedJSONValue)) };
  await writeFile(out, JSON.stringify(value), { mode: 0o600 });
  console.log(
    JSON.stringify({
      snapshotPath: out,
      definitionHash: value.hash,
      manifest: value.manifest,
      runtimeHash: value.runtimeHash,
    }),
  );
}
async function attempt(snapshotPath: string, testId: string) {
  const s = (await readJSON(snapshotPath)) as Snapshot;
  const { hash: claimed, ...rest } = s;
  if (
    hash(JSON.stringify(rest)) !== claimed ||
    hash(Buffer.from(s.bundle, "base64")) !== s.bundleHash ||
    s.runtimeHash !== (await runtimeHash())
  )
    throw new Error("DEFINITION_MISMATCH");
  const r: Runtime = {
    mode: "attempt",
    root: dirname(snapshotPath),
    tests: [],
    assets: s.assets,
    currentFile: "",
    token: process.env.VILOX_ATTEMPT_TOKEN,
    socket: process.env.VILOX_SOCKET,
    workspaceId: process.env.VILOX_WORKSPACE,
    attemptId: process.env.VILOX_ATTEMPT_ID,
    signal: abort.signal,
    fenced: false,
    frozen: true,
  };
  installRuntime(r);
  const bundlePath = snapshotPath + ".attempt.mjs";
  await writeFile(bundlePath, Buffer.from(s.bundle, "base64"), { mode: 0o600 });
  await import(pathToFileURL(bundlePath).href);
  finalizeRegistrations(s.config);
  const reg = r.tests.find((t) => t.id === testId);
  const expected = s.manifest.find((t) => t.testId === testId);
  if (!reg || !expected || reg.hash !== expected.hash)
    throw new Error("DEFINITION_MISMATCH");
  const secretConfig = s.config.secrets as
    | Record<string, { ref: string }>
    | undefined;
  const failures = await executeRegistration(
    reg,
    Object.fromEntries(
      Object.entries(secretConfig ?? {}).map(([k, v]) => [k, v.ref]),
    ),
  );
  const error = failures[0]?.code ?? "";
  console.log(
    JSON.stringify({
      testId,
      hash: reg.hash,
      status: error ? "error" : "completed",
      error: error.slice(0, 200),
      fenced: r.fenced,
      failures,
    }),
  );
  if (error) process.exitCode = 1;
}
async function main() {
  const [mode, input, output] = process.argv.slice(2);
  if (mode === "export-flow" && input) {
    const definition = await readJSON(input) as { source: string; inputs: Record<string, string> };
    if (!definition || typeof definition.source !== "string" || !definition.inputs ||
        typeof definition.inputs !== "object" || Array.isArray(definition.inputs) ||
        Object.keys(definition).some((key) => key !== "source" && key !== "inputs"))
      throw new Error("FLOW_EXPORT_INPUT_INVALID");
    console.log(
      JSON.stringify({ source: flowToTS(definition.source, definition.inputs) }),
    );
    return;
  }
  if (mode === "collect" && input && output)
    return await collect(input, output);
  if (mode === "attempt" && input && output)
    return await attempt(input, output);
  throw new Error(
    "Usage: vilox-worker collect INPUT_JSON SNAPSHOT_JSON | attempt SNAPSHOT_JSON TEST_ID",
  );
}
if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  main().catch((e) => {
    const collectionCode = process.argv[2] === "collect" && e instanceof Error &&
      ["DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS", "INVALID_EXPLICIT_ASSET_CLOSURE", "UNSCOPED_MOCK_RULES_UNSUPPORTED", "INVALID_MOCK_SCOPES", "INVALID_MOCK_CONFIG", "INVALID_MOCKSET", "UNSAFE_JSON_INTEGER"].includes(e.message)
      ? e.message : "WORKER_FAILED";
    console.log(
      JSON.stringify({
        error:
          e instanceof Error && e.message.startsWith("DEFINITION_")
            ? "DEFINITION_MISMATCH"
            : collectionCode,
      }),
    );
    process.exitCode = 65;
  });
}
