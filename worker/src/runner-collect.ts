import {
  AuthorRuntimeError,
  WorkerInfrastructureError,
  workerIO,
  CollectionValidationError,
} from "./author-error.js";
import { build, type Loader } from "esbuild";
import { mkdir, readFile, writeFile, realpath, stat } from "node:fs/promises";
import { resolve, relative, sep, dirname } from "node:path";
import { pathToFileURL, fileURLToPath } from "node:url";
import {
  finalizeRegistrations,
  installRuntime,
  VERSION,
  type Registration,
  type Runtime,
} from "./index.js";
import { PROTOCOL_VERSION } from "./generated/protocol.js";
import { checkedJSONValue, parseJSON } from "./json.js";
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
async function loadAuthorModules(
  input: AuthorInput,
  outputPath: string,
  signal: AbortSignal,
  configurationOnly = false,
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
    currentFile: "",
    signal,
    registrationsClosed: configurationOnly,
  };
  installRuntime(r);
  const sdkDirectory = dirname(
    fileURLToPath(new URL("index.js", import.meta.url)),
  );
  let imports = entries.map((p) => `import ${JSON.stringify(p)};`).join("\n");
  const inlineFile = "__vilox_draft__.vilox.ts";
  if (input.source !== undefined) {
    if (entries.length > 0) throw new Error("COLLECTION_SOURCE_AMBIGUOUS");
    imports = `globalThis[Symbol.for('dev.vilox.author.runtime')].currentFile=${JSON.stringify(inlineFile)};\n${input.source}`;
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
                await readFile(args.path);
              const text = bytes.toString("utf8");
              const loader: Loader = /\.tsx$/.test(args.path)
                ? "tsx"
                : /\.jsx$/.test(args.path)
                  ? "jsx"
                  : /\.[cm]?ts$/.test(args.path)
                    ? "ts"
                    : "js";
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
              const bytes = await readFile(args.path);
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
  const bytes = result.outputFiles.find((f) => f.path === modulePath)?.contents;
  if (!bytes) throw new WorkerInfrastructureError(new Error("Bundle missing"));
  await workerIO(() => writeFile(modulePath, bytes, { mode: 0o600 }));
  await import(pathToFileURL(modulePath).href);
  const sourceGraph: Record<string, string> = {};
  if (input.source !== undefined) {
    sourceGraph[inlineFile] = "";
  }
  for (const p of Object.keys(result.metafile.inputs)) {
    if (p === "vilox-collection-entry.ts") continue;
    sourceGraph[p] = "";
  }
  return {
    root,
    out,
    r,
    bytes,
    sourceGraph,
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
  const network = frozenConfig.network as { mockset?: string } | undefined;
  if (network?.mockset) {
    const mockset = JSON.parse(
      JSON.stringify(
        (await import("yaml")).default.parse(
          (
            await readFile(await rootPath(configuration.r.root, network.mockset))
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
  const { out, r, bytes, sourceGraph } = await loadAuthorModules(
    { ...input, config: frozenConfig },
    outputPath,
    signal,
    false,
  );
  applyProjectDefaults(frozenConfig, r.tests);
  finalizeRegistrations(frozenConfig);
  const scopes = frozenConfig.mockScopes as Record<string, unknown> | undefined;
  for (const test of r.tests) {
    const scope = test.options.network?.scope;
    if (scope && (!scopes || !Object.hasOwn(scopes, scope)))
      throw new CollectionValidationError(
        "MOCK_SCOPE_MISSING",
        `test ${JSON.stringify(test.title)}, scope ${JSON.stringify(scope)}`,
      );
  }
  const data: Snapshot = {
    version: VERSION,
    protocolVersion: PROTOCOL_VERSION,
    bundle: Buffer.from(bytes).toString("base64"),
    manifest: r.tests.map(manifest),
    config: frozenConfig,
    sourceGraph: { ...configuration.sourceGraph, ...sourceGraph },
  };
  if (data.manifest.length === 0) throw new Error("No registered tests");
  const value = JSON.parse(JSON.stringify(data, checkedJSONValue));
  await workerIO(() => writeFile(out, JSON.stringify(value), { mode: 0o600 }));
  return {
    snapshotPath: out,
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
    const value = JSON.parse(
      JSON.stringify({ run, sourceGraph }, checkedConfigurationValue),
    );
    await workerIO(() =>
      writeFile(out, JSON.stringify(value), { mode: 0o600 }),
    );
    return value;
  } catch (error) {
    if (error instanceof WorkerInfrastructureError) throw error.original;
    throw new AuthorRuntimeError("collect", "AUTHOR_COLLECTION_ERROR", error);
  }
}
