import { readAILock } from "./ai-lock.js";
import { analyzeAuthorModules } from "./author-analysis.js";
import {
  AuthorRuntimeError,
  WorkerInfrastructureError,
  workerIO,
  CollectionValidationError,
} from "./author-error.js";
import { build, transform, type Loader } from "esbuild";
import { parse } from "acorn";
import { mkdir, readFile, writeFile, realpath, stat } from "node:fs/promises";
import { resolve, relative, sep, dirname } from "node:path";
import { pathToFileURL, fileURLToPath } from "node:url";
import {
  finalizeRegistrations,
  asset,
  installRuntime,
  hash,
  VERSION,
  type Registration,
  type Runtime,
} from "./index.js";
import { PROTOCOL_VERSION } from "./generated/protocol.js";
import { checkedJSONValue, parseJSON } from "./json.js";
import { snapshotHash } from "./snapshot.js";
import {
  frozenAssetReferences,
  type SourceModule,
  type SyntaxNode,
} from "./asset-closure.js";
import type { ManifestTest, Snapshot } from "./runner-types.js";
import { authorRuntimeSpecifier } from "./author-loader.js";
import { selectProject, applyProjectDefaults } from "./project.js";
import { normalizeRunConfig } from "./run-config.js";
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
function mockScopesFrom(
  source: unknown,
  field: "mockScopes" | "scopes",
): Record<string, unknown> | undefined {
  if (!source || typeof source !== "object" || Array.isArray(source))
    throw new CollectionValidationError(
      field === "scopes" ? "INVALID_MOCKSET" : "INVALID_MOCK_CONFIG",
    );
  if (Object.hasOwn(source, "rules"))
    throw new CollectionValidationError("UNSCOPED_MOCK_RULES_UNSUPPORTED");
  if (!Object.hasOwn(source, field)) return;
  const scopes = (source as Record<string, unknown>)[field];
  if (!scopes || typeof scopes !== "object" || Array.isArray(scopes))
    throw new CollectionValidationError("INVALID_MOCK_SCOPES");
  // Validate each source before merging so a later override cannot hide an
  // invalid container. Engine validates complete rules after substituting vars.
  for (const [scope, rules] of Object.entries(scopes)) {
    if (
      !scope.trim() ||
      !Array.isArray(rules) ||
      rules.some(
        (rule) => !rule || typeof rule !== "object" || Array.isArray(rule),
      )
    )
      throw new CollectionValidationError("INVALID_MOCK_SCOPES");
  }
  // Check each source before precedence merging can hide a lossy value.
  JSON.stringify(scopes, checkedJSONValue);
  return scopes as Record<string, unknown>;
}
function checkedConfigurationValue(key: string, value: unknown): unknown {
  if (typeof value === "function")
    throw new Error(
      "Project config functions must be evaluated during collection",
    );
  return checkedJSONValue(key, value);
}
interface AuthorInput {
  root: string;
  entryPoints: string[];
  config?: Record<string, unknown>;
  source?: string;
}
type CollectionInputs = Pick<Snapshot, "sourceGraph" | "assets"> & {
  sourceFiles: Record<string, string>;
};
function retainCollectionBytes(
  inputs: Map<string, Buffer>,
  path: string,
  bytes: Buffer,
) {
  const previous = inputs.get(path);
  if (previous && !previous.equals(bytes))
    throw new CollectionValidationError("AUTHOR_SOURCE_BYTES_CONFLICT");
  inputs.set(path, bytes);
}
async function captureCollectionAsset(
  r: Runtime,
  path: string,
  inputs: Map<string, Buffer>,
) {
  const full = await rootPath(r.root, path);
  const previous = inputs.get(full) ?? inputs.get(resolve(r.root, path));
  if (!Object.hasOwn(r.assets, path) && previous)
    r.assets[path] = {
      path,
      hash: hash(previous),
      base64: previous.toString("base64"),
    };
  const bytes = asset(path);
  retainCollectionBytes(inputs, full, bytes);
  retainCollectionBytes(inputs, resolve(r.root, path), bytes);
  return bytes;
}
async function loadAuthorModules(
  input: AuthorInput,
  outputPath: string,
  signal: AbortSignal,
  configurationOnly = false,
  configuration?: CollectionInputs,
) {
  const root = await realpath(input.root);
  const entries = await Promise.all(
    input.entryPoints.map((p) => rootPath(root, p)),
  );
  if (entries.length === 0 && input.source === undefined && !configurationOnly)
    throw new Error("No test entries");
  const out = resolve(outputPath);
  await workerIO(() => mkdir(dirname(out), { recursive: true }));
  const modulePath = out + ".collect.mjs";
  const r: Runtime = {
    mode: "collect",
    root,
    tests: [],
    assets: Object.fromEntries(
      Object.entries(configuration?.assets ?? {}).map(([path, value]) => [
        path,
        { ...value },
      ]),
    ),
    currentFile: "",
    signal,
    fenced: false,
    frozen: false,
    registrationsClosed: configurationOnly,
  };
  installRuntime(r);
  const sourceModules = new Map<string, SourceModule>();
  const authoredBytes = new Map<string, Buffer>();
  const inputBytes = new Map<string, Buffer>();
  for (const [path, base64] of Object.entries(
    configuration?.sourceFiles ?? {},
  )) {
    const bytes = Buffer.from(base64, "base64");
    if (hash(bytes) !== configuration!.sourceGraph[path])
      throw new CollectionValidationError("AUTHOR_SOURCE_BYTES_CONFLICT");
    retainCollectionBytes(inputBytes, await rootPath(root, path), bytes);
  }
  for (const path of Object.keys(r.assets))
    await captureCollectionAsset(r, path, inputBytes);
  const proofSources = new Map<string, string>();
  const jsonModules = new Map<string, unknown>();
  const sdkDirectory = dirname(
    fileURLToPath(new URL("index.js", import.meta.url)),
  );
  let imports = entries.map((p) => `import ${JSON.stringify(p)};`).join("\n");
  const inlineFile = "__vilox_draft__.vilox.ts";
  if (input.source !== undefined) {
    if (entries.length > 0) throw new Error("COLLECTION_SOURCE_AMBIGUOUS");
    imports = `globalThis[Symbol.for('dev.vilox.author.runtime')].currentFile=${JSON.stringify(inlineFile)};\n${input.source}`;
    const full = resolve(root, inlineFile),
      bytes = Buffer.from(input.source);
    retainCollectionBytes(inputBytes, full, bytes);
    authoredBytes.set(full, bytes);
  }
  if (configurationOnly) {
    const configPath = resolve(root, "vilox.config.ts");
    try {
      await stat(configPath);
      await rootPath(root, "vilox.config.ts");
      imports += `\nimport __viloxConfig from ${JSON.stringify(configPath)};globalThis[Symbol.for('dev.vilox.author.runtime')].projectConfig=__viloxConfig;`;
    } catch (e) {
      if ((e as NodeJS.ErrnoException).code !== "ENOENT") throw e;
    }
  }
  let result;
  try {
    result = await build({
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
            const recordModule = async (
              path: string,
              text: string,
              loader: Loader,
            ) => {
              const javascript = await transform(text, {
                loader,
                target: "esnext",
                sourcefile: path,
              });
              proofSources.set(path, text);
              const tree = parse(javascript.code, {
                ecmaVersion: "latest",
                sourceType: "module",
              }) as unknown as SyntaxNode;
              const imports = new Map<string, string>();
              for (const node of tree.body) {
                if (!node.source || typeof node.source.value !== "string")
                  continue;
                if (node.source.value === "@vilox/test")
                  imports.set(node.source.value, "@vilox/test");
                else {
                  const dependency = await b.resolve(node.source.value, {
                    resolveDir: dirname(path),
                    kind: "import-statement",
                  });
                  if (!dependency.errors.length && !dependency.external)
                    imports.set(node.source.value, dependency.path);
                }
              }
              sourceModules.set(path, {
                tree,
                imports,
                scope: { bindings: new Map() },
              });
            };
            b.onStart(async () => {
              if (input.source !== undefined)
                await recordModule(
                  resolve(root, inlineFile),
                  input.source,
                  "ts",
                );
            });
            b.onResolve({ filter: /^vilox:author-runtime$/ }, () => ({
              path: authorRuntimeSpecifier,
              external: true,
            }));
            // This module belongs to the installed Vilox runtime. Never resolve
            // a project copy or execute its dependencies as a second author API.
            b.onResolve({ filter: /^@vilox\/test$/ }, () => ({
              path: authorRuntimeSpecifier,
              external: true,
            }));
            b.onLoad({ filter: /\.[cm]?[jt]sx?$/ }, async (args) => {
              if (args.path.startsWith(sdkDirectory + sep)) return;
              if (configurationOnly) {
                await rootPath(root, relative(root, args.path));
                if (/\.vilox\.[cm]?[jt]s$/.test(args.path))
                  throw new CollectionValidationError(
                    "PROJECT_CONFIG_TEST_IMPORT_FORBIDDEN",
                  );
              }
              const bytes =
                inputBytes.get(args.path) ?? (await readFile(args.path));
              retainCollectionBytes(inputBytes, args.path, bytes);
              authoredBytes.set(args.path, bytes);
              const text = bytes.toString("utf8");
              const loader: Loader = /\.tsx$/.test(args.path)
                ? "tsx"
                : /\.jsx$/.test(args.path)
                  ? "jsx"
                  : /\.[cm]?ts$/.test(args.path)
                    ? "ts"
                    : "js";
              await recordModule(args.path, text, loader);
              return {
                contents:
                  `globalThis[Symbol.for('dev.vilox.author.runtime')].currentFile=${JSON.stringify(relative(root, args.path))};\n` +
                  text,
                loader,
              };
            });
            b.onLoad({ filter: /\.json$/ }, async (args) => {
              if (configurationOnly)
                await rootPath(root, relative(root, args.path));
              const bytes =
                inputBytes.get(args.path) ?? (await readFile(args.path));
              retainCollectionBytes(inputBytes, args.path, bytes);
              jsonModules.set(args.path, parseJSON(bytes.toString("utf8")));
              authoredBytes.set(args.path, bytes);
              return { contents: bytes, loader: "json" };
            });
          },
        },
      ],
    });
  } catch (error) {
    if (
      error &&
      typeof error === "object" &&
      "errors" in error &&
      Array.isArray(error.errors)
    )
      throw error;
    throw new WorkerInfrastructureError(error);
  }
  const analyses = analyzeAuthorModules(
    sourceModules,
    proofSources,
    jsonModules,
  );
  const references = configurationOnly
    ? { literals: new Set<string>(), dynamic: [] as string[] }
    : frozenAssetReferences(sourceModules);
  if (
    references.dynamic.length &&
    (!Array.isArray(input.config?.assets) || input.config.assets.length === 0)
  )
    throw new CollectionValidationError(
      "DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS",
    );
  for (const path of references.literals)
    await captureCollectionAsset(r, path, inputBytes);
  const bytes = result.outputFiles.find((f) => f.path === modulePath)?.contents;
  if (!bytes) throw new WorkerInfrastructureError(new Error("Bundle missing"));
  await workerIO(() => writeFile(modulePath, bytes, { mode: 0o600 }));
  if (!configurationOnly) r.frozen = true;
  await import(pathToFileURL(modulePath).href);
  for (const path of Object.keys(r.assets))
    await captureCollectionAsset(r, path, inputBytes);
  const sourceGraph: Record<string, string> = { ...configuration?.sourceGraph };
  const sourceFiles: Record<string, string> = { ...configuration?.sourceFiles };
  if (input.source !== undefined) {
    sourceGraph[inlineFile] = hash(input.source);
    sourceFiles[inlineFile] = Buffer.from(input.source).toString("base64");
  }
  for (const p of Object.keys(result.metafile.inputs)) {
    const full = resolve(root, p);
    if (p === "vilox-collection-entry.ts") continue;
    // These are the bytes supplied to esbuild, before author registration ran.
    // Rereading here could bind a changed workspace file to an older bundle.
    const sourceBytes = authoredBytes.get(full);
    if (!sourceBytes)
      throw new CollectionValidationError("AUTHOR_SOURCE_BYTES_UNAVAILABLE");
    const digest = hash(sourceBytes);
    if (Object.hasOwn(sourceGraph, p) && sourceGraph[p] !== digest)
      throw new CollectionValidationError("AUTHOR_SOURCE_BYTES_CONFLICT");
    sourceGraph[p] = digest;
    sourceFiles[p] = sourceBytes.toString("base64");
  }
  return {
    root,
    out,
    r,
    bytes,
    sourceGraph,
    sourceFiles,
    analyses,
    references,
    inputBytes,
  };
}

async function collectAuthored(
  input: AuthorInput,
  outputPath: string,
  signal: AbortSignal,
) {
  // Configuration is collection input, not an implicit executable dependency.
  // Its distinct import URL also prevents the author import hitting its cache.
  const configuration = await loadAuthorModules(
    { root: input.root, entryPoints: [] },
    outputPath + ".config",
    signal,
    true,
  );
  const suppliedConfig = input.config === undefined ? {} : input.config;
  const projectConfig =
    configuration.r.projectConfig === undefined
      ? {}
      : configuration.r.projectConfig;
  if (
    (projectConfig &&
      typeof projectConfig === "object" &&
      (Object.hasOwn(projectConfig, "selectedProject") ||
        Object.hasOwn(projectConfig, "projectSelection"))) ||
    (suppliedConfig &&
      typeof suppliedConfig === "object" &&
      Object.hasOwn(suppliedConfig, "selectedProject"))
  )
    throw new CollectionValidationError("RESERVED_DEFINITION_CONFIG_KEY");
  const declaredProjectScopes = mockScopesFrom(projectConfig, "mockScopes");
  const suppliedMockScopes = mockScopesFrom(suppliedConfig, "mockScopes");
  let frozenConfig = { ...projectConfig, ...suppliedConfig };
  selectProject(frozenConfig);
  if (declaredProjectScopes || suppliedMockScopes) {
    frozenConfig.mockScopes = {
      ...(declaredProjectScopes ?? {}),
      ...(suppliedMockScopes ?? {}),
    };
  }
  JSON.stringify(frozenConfig, checkedConfigurationValue);
  const declaredAssets = frozenConfig.assets;
  if (
    declaredAssets !== undefined &&
    (!Array.isArray(declaredAssets) ||
      declaredAssets.some((path) => typeof path !== "string"))
  )
    throw new CollectionValidationError("INVALID_EXPLICIT_ASSET_CLOSURE");
  for (const path of (declaredAssets as string[] | undefined) ?? []) {
    await captureCollectionAsset(
      configuration.r,
      path,
      configuration.inputBytes,
    );
  }
  const ai = frozenConfig.ai;
  if (ai !== undefined) {
    if (
      !ai ||
      typeof ai !== "object" ||
      Array.isArray(ai) ||
      Object.keys(ai).some((key) => key !== "lock") ||
      !("lock" in ai) ||
      typeof ai.lock !== "string" ||
      !ai.lock
    )
      throw new CollectionValidationError("AI_LOCK_CONFIG_INVALID");
    await readAILock(
      await captureCollectionAsset(
        configuration.r,
        ai.lock,
        configuration.inputBytes,
      ),
    );
  }
  const network = frozenConfig.network as { mockset?: string } | undefined;
  if (network?.mockset) {
    const mockset = JSON.parse(
      JSON.stringify(
        (await import("yaml")).default.parse(
          (
            await captureCollectionAsset(
              configuration.r,
              network.mockset,
              configuration.inputBytes,
            )
          ).toString("utf8"),
        ),
        checkedJSONValue,
      ),
    ) as unknown;
    const projectScopes = mockScopesFrom(mockset, "scopes");
    if (projectScopes) {
      frozenConfig.mockScopes = {
        ...((frozenConfig.mockScopes as Record<string, unknown> | undefined) ??
          {}),
        ...projectScopes,
        ...(suppliedMockScopes ?? {}),
      };
    }
  }
  frozenConfig = JSON.parse(
    JSON.stringify(frozenConfig, checkedConfigurationValue),
  );
  const { root, out, r, bytes, sourceGraph, sourceFiles, analyses } =
    await loadAuthorModules(
      { ...input, config: frozenConfig },
      outputPath,
      signal,
      false,
      {
        sourceGraph: configuration.sourceGraph,
        sourceFiles: configuration.sourceFiles,
        assets: configuration.r.assets,
      },
    );
  applyProjectDefaults(frozenConfig, r.tests);
  finalizeRegistrations(frozenConfig);
  const scopes = frozenConfig.mockScopes as Record<string, unknown> | undefined;
  for (const test of r.tests) {
    const scope = test.options.network?.scope;
    if (scope && (!scopes || !Object.hasOwn(scopes, scope)))
      throw new CollectionValidationError(
        "FROZEN_MOCK_SCOPE_MISSING",
        `test ${JSON.stringify(test.title)}, scope ${JSON.stringify(scope)}`,
      );
  }
  const data: Omit<Snapshot, "hash"> = {
    version: VERSION,
    protocolVersion: PROTOCOL_VERSION,
    bundle: Buffer.from(bytes).toString("base64"),
    bundleHash: hash(bytes),
    manifest: r.tests.map(manifest),
    assets: r.assets,
    config: frozenConfig,
    sourceGraph,
    sourceFiles,
    authorAnalysis: {
      sourceGraphHash: snapshotHash({ sourceGraph }),
      dependencyProof: [...analyses.values()].every(
        (value) => value.dependencyProof === "sdk-only",
      )
        ? "sdk-only"
        : "unproven",
      tests: r.tests.map((reg) => {
        const module = analyses.get(resolve(root, reg.file));
        const matches =
          module?.tests.filter((test) => test.title === reg.title) ?? [];
        const test = matches.length === 1 ? matches[0] : undefined;
        return {
          testId: reg.id,
          hash: reg.hash,
          ...(test ?? {
            setup: false,
            cleanup: false,
            checks: 0,
            modelDependent: false,
            dependencyProof: "unproven",
          }),
        };
      }),
    },
  };
  if (data.manifest.length === 0) throw new Error("No registered tests");
  const frozen = JSON.parse(JSON.stringify(data, checkedJSONValue));
  const value = { ...frozen, hash: snapshotHash(frozen) };
  await workerIO(() => writeFile(out, JSON.stringify(value), { mode: 0o600 }));
  return {
    snapshotPath: out,
    definitionHash: value.hash,
    manifest: value.manifest,
  };
}

export async function collect(
  inputPath: string,
  outputPath: string,
  signal = new AbortController().signal,
) {
  const input = (await readJSON(inputPath)) as Parameters<
    typeof collectAuthored
  >[0];
  try {
    return await collectAuthored(input, outputPath, signal);
  } catch (error) {
    if (error instanceof WorkerInfrastructureError) throw error.original;
    throw new AuthorRuntimeError("collect", "AUTHOR_COLLECTION_ERROR", error);
  }
}

// Read the project's actual configuration without importing a test entry or
// fabricating a registration. The shared module loader still records precisely
// the bytes passed to esbuild, including imported configuration dependencies.
export async function projectRunConfiguration(
  inputPath: string,
  outputPath: string,
  signal = new AbortController().signal,
) {
  const input = (await readJSON(inputPath)) as { root: string };
  try {
    const { r, out, sourceGraph } = await loadAuthorModules(
      { root: input.root, entryPoints: [] },
      outputPath,
      signal,
      true,
    );
    const config = r.projectConfig === undefined ? {} : r.projectConfig;
    if (!config || typeof config !== "object" || Array.isArray(config))
      throw new CollectionValidationError("INVALID_MOCK_CONFIG");
    const run = normalizeRunConfig(config);
    // data/asset reads performed while evaluating configuration are inputs too;
    // the ordinary collector freezes them in its separate asset closure.
    for (const [path, value] of Object.entries(r.assets))
      sourceGraph[path] = value.hash;
    const frozen = JSON.parse(
      JSON.stringify({ run, sourceGraph }, checkedConfigurationValue),
    );
    const value = { ...frozen, hash: snapshotHash(frozen) };
    await workerIO(() =>
      writeFile(out, JSON.stringify(value), { mode: 0o600 }),
    );
    return value;
  } catch (error) {
    if (error instanceof WorkerInfrastructureError) throw error.original;
    throw new AuthorRuntimeError("collect", "AUTHOR_COLLECTION_ERROR", error);
  }
}
