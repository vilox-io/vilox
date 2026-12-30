import {
  AuthorRuntimeError,
  WorkerInfrastructureError,
  workerIO,
  CollectionValidationError,
} from "./author-error.js";
import { build, type Loader, type Metafile } from "esbuild";
import { mkdir, readFile, writeFile, realpath, stat } from "node:fs/promises";
import { resolve, relative, sep, dirname } from "node:path";
import { pathToFileURL, fileURLToPath } from "node:url";
import {
  finalizeRegistrations,
  installRuntime,
  type Registration,
  type Runtime,
} from "./index.js";
import { checkedJSONValue, parseJSON } from "./json.js";
import type { ManifestTest, Snapshot } from "./runner-types.js";
import type { VisualCheckScan, VisualSite, VisualTest } from "./visual-checks.js";
import { authorRuntimeSpecifier } from "./author-loader.js";
import { selectProject, applyProjectDefaults } from "./project.js";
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

function manifest(t: Registration, sites: VisualSite[] = []): ManifestTest {
  const visualChecks = sites.filter(site => "obligationId" in site);
  const capabilities = [...(t.options.capabilities ?? []), ...sites.filter(site => "id" in site)];
  return {
    testId: t.id,
    title: t.title,
    file: t.file,
    options: t.options,
    row: t.row,
    ...(capabilities.length ? { capabilities } : {}),
    ...(visualChecks.length ? { visualChecks } : {}),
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

// Reuse esbuild's edges and the actual registrations. Resolve each callback
// with its own row before deciding which platform requirements can be shared.
async function assignVisualChecks(
  tests: Registration[],
  scans: Record<string, VisualCheckScan>,
  inputs: Metafile["inputs"],
  eachSources: Map<Registration, VisualTest>,
): Promise<Map<Registration, VisualSite[]>> {
  const { collectVisualSites } = await import("./visual-checks.js");
  const assigned = new Map<Registration, VisualSite[]>();
  const files = new Map<string, Registration[]>();
  for (const test of tests) {
    if (!files.has(test.file)) files.set(test.file, []);
    files.get(test.file)!.push(test);
  }
  const parents = new Map<string, Set<string>>();
  const imports = new Map<string, Map<string, VisualCheckScan>>();
  for (const [file, input] of Object.entries(inputs)) {
    const edges = new Map<string, VisualCheckScan>();
    imports.set(file, edges);
    for (const dependency of input.imports) {
      if (dependency.external) continue;
      if (dependency.original && scans[dependency.path]) edges.set(dependency.original, scans[dependency.path]);
      if (!parents.has(dependency.path)) parents.set(dependency.path, new Set());
      parents.get(dependency.path)!.add(file);
    }
  }
  function dependency(file: string, specifier: string) {
    return imports.get(file)?.get(specifier);
  }
  function attach(test: Registration, checks: VisualSite[]) {
    if (!checks.length) return;
    if (!assigned.has(test)) assigned.set(test, []);
    assigned.get(test)!.push(...checks);
  }

  for (const [file, scan] of Object.entries(scans)) {
    const registered = files.get(file) ?? [];
    const matched = new Set<VisualTest>();
    const byId = new Map<string, VisualTest>();
    const byTitle = new Map<string, VisualTest>();
    const wrappers = scan.tests.filter(node => !node.direct);
    for (const node of scan.tests) {
      if (!node.direct || node.each) continue;
      if (node.title) byTitle.set(node.title, node);
      if (node.id) byId.set(node.id, node);
    }
    for (const test of registered) {
      const { row, title, options } = test;
      const source = row ? eachSources.get(test) : byId.get(options.id ?? "") ?? byTitle.get(title);
      const candidates = source ? [source] : wrappers.filter(node =>
        node.id && options.id ? node.id === options.id : node.title === title);
      if (test.hooks?.length) attach(test, collectVisualSites(scan.hooks, row, scans, dependency, true));
      for (const node of candidates) {
        matched.add(node);
        attach(test, collectVisualSites(node.callbacks, row, scans, dependency, candidates.length > 1));
      }
    }

    // A registration with a computed title cannot be tied to one test. Keep
    // its conditional checks local to this module and its importers.
    const shared: VisualSite[] = [];
    for (const node of scan.tests) {
      if (matched.has(node) || !node.direct || node.each) continue;
      if (registered.length && (node.title || node.id)) continue;
      shared.push(...collectVisualSites(node.callbacks, undefined, scans, dependency, true));
    }
    if (!shared.length) continue;
    const users = new Set([file]);
    for (const name of users) {
      for (const test of files.get(name) ?? []) attach(test, shared);
      for (const importer of parents.get(name) ?? []) users.add(importer);
    }
  }
  return assigned;
}

interface AuthorInput {
  root: string;
  entryPoints: string[];
  config?: Record<string, unknown>;
  source?: string;
}
type AuthorModulesInput = Omit<AuthorInput, "config">;
async function loadAuthorModules(
  input: AuthorModulesInput,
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
  const replays: NonNullable<Snapshot["replayInputs"]> = {};
  const visualScans: Record<string, VisualCheckScan> = {};
  const eachSources = new Map<Registration, VisualTest>();
  const authorRuntime = "globalThis[Symbol.for('dev.vilox.author.runtime')]";
  async function inspectSource(file: string, text: string) {
    const { parseAuthoredSource, replayInputs } = await import("./replay-inputs.js");
    const parsed = parseAuthoredSource(file, text);
    replays[file] = replayInputs(parsed);
    const { scanVisualChecks } = await import("./visual-checks.js");
    const scan = scanVisualChecks(parsed);
    visualScans[file] = scan;

    // each() returns void and registers its rows synchronously. Evaluate the
    // original call once, in its lexical scope, between reading the count and
    // recording the new registrations. The attempt has no collection hook.
    const parts: string[] = [];
    let cursor = 0;
    for (const [index, { each }] of scan.tests.entries()) {
      if (!each) continue;
      const start = each.getStart(scan.tree);
      parts.push(text.slice(cursor, start),
        `void ((start) => ${authorRuntime}.collectEach?.(${JSON.stringify(file)}, ${index}, start))(`,
        `${authorRuntime}.tests.length, `, text.slice(start, each.end), ")");
      cursor = each.end;
    }
    return parts.join("") + text.slice(cursor);
  }
  const r: Runtime & { collectEach?: (file: string, index: number, start: number) => void } = {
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
    const source = await inspectSource(inlineFile, input.source);
    imports = `${authorRuntime}.currentFile=${JSON.stringify(inlineFile)};\n${source}`;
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
        sourcefile: input.source === undefined ? "vilox-collection-entry.ts" : inlineFile,
        loader: "ts",
      },
      outfile: modulePath,
      bundle: true,
      metafile: true,
      platform: "node",
      format: "esm",
      write: false,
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
              const file = relative(root, args.path);
              const text = await readFile(args.path, "utf8");
              const source = configurationOnly ? text : await inspectSource(file, text);
              const loader: Loader = /\.tsx$/.test(args.path)
                ? "tsx"
                : /\.jsx$/.test(args.path)
                  ? "jsx"
                  : /\.[cm]?ts$/.test(args.path)
                    ? "ts"
                    : "js";
              return {
                contents: `${authorRuntime}.currentFile=${JSON.stringify(file)};\n${source}`,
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
  if (!configurationOnly) {
    r.collectEach = (file, index, start) => {
      const source = visualScans[file].tests[index];
      for (let i = start; i < r.tests.length; i++) eachSources.set(r.tests[i], source);
    };
  }
  try {
    await import(pathToFileURL(modulePath).href);
  } finally {
    delete r.collectEach;
  }
  return {
    out,
    r,
    bytes,
    replays,
    visualScans,
    eachSources,
    inputs: result.metafile.inputs,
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
  const { out, r, bytes, replays, visualScans, inputs, eachSources } = await loadAuthorModules(
    input,
    outputPath,
    signal,
    false,
  );
  applyProjectDefaults(frozenConfig, r.tests);
  finalizeRegistrations(frozenConfig);
  const visualAssignments = await assignVisualChecks(r.tests, visualScans, inputs, eachSources);
  const scopes = frozenConfig.mockScopes as Record<string, unknown> | undefined;
  for (const test of r.tests) {
    const scope = test.options.network?.scope;
    if (scope && (!scopes || !Object.hasOwn(scopes, scope)))
      throw new CollectionValidationError(
        "MOCK_SCOPE_MISSING",
        `test ${JSON.stringify(test.title)}, scope ${JSON.stringify(scope)}`,
      );
  }
  // The configuration bundle is not imported during attempt registration, so
  // only assets read from the authored bundle need to be present there.
  const inputRefs = [...(r.inputRefs ?? [])].sort();
  const snapshotInputRefs = inputRefs.length > 0 ? { inputRefs } : {};
  const data: Snapshot = {
    bundle: Buffer.from(bytes).toString("base64"),
    manifest: r.tests.map(test => manifest(test, visualAssignments.get(test))),
    config: frozenConfig,
    ...(Object.keys(replays).length ? { replayInputs: replays } : {}),
    ...snapshotInputRefs,
  };
  if (data.manifest.length === 0) throw new Error("No registered tests");
  const value = JSON.parse(JSON.stringify(data, checkedJSONValue));
  await workerIO(() => writeFile(out, JSON.stringify(value), { mode: 0o600 }));
  return {
    snapshotPath: out,
    manifest: value.manifest,
    ...snapshotInputRefs,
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

interface ProjectWebviewPortInput {
  root: string;
  app: string;
  workspaceSnapshot?: Record<string, unknown>;
}

// Read only the Harmony debug port from vilox.config.ts. The configuration
// bundle is built with registrations closed and without any test entry point.
export async function projectWebviewPort(
  inputPath: string,
  outputPath: string,
  signal = new AbortController().signal,
) {
  const input = (await readJSON(inputPath)) as ProjectWebviewPortInput;
  try {
    if (
      !input ||
      typeof input.root !== "string" ||
      !input.root.trim() ||
      typeof input.app !== "string" ||
      !/^[A-Za-z0-9_]+(?:\.[A-Za-z0-9_]+)+$/.test(input.app)
    )
      throw new CollectionValidationError("INVALID_PROJECT_CONFIG");
    const { r } = await loadAuthorModules(
      { root: input.root, entryPoints: [] },
      outputPath,
      signal,
      true,
    );
    const rawConfig = r.projectConfig === undefined ? {} : r.projectConfig;
    if (!rawConfig || typeof rawConfig !== "object" || Array.isArray(rawConfig))
      throw new CollectionValidationError("INVALID_PROJECT_CONFIG");
    if (
      Object.hasOwn(rawConfig, "selectedProject") ||
      Object.hasOwn(rawConfig, "projectSelection")
    )
      throw new CollectionValidationError("RESERVED_DEFINITION_CONFIG_KEY");
    const config: Record<string, unknown> = { ...rawConfig };
    if (input.workspaceSnapshot !== undefined)
      config.workspaceSnapshot = input.workspaceSnapshot;
    selectProject(config);
    const apps = config.app;
    const harmony =
      apps && typeof apps === "object" && !Array.isArray(apps)
        ? (apps as Record<string, unknown>).harmony
        : undefined;
    if (
      !harmony ||
      typeof harmony !== "object" ||
      Array.isArray(harmony) ||
      (harmony as Record<string, unknown>).id !== input.app
    )
      throw new CollectionValidationError("INVALID_PROJECT_CONFIG");
    const declaration = harmony as Record<string, unknown>;
    if (!Object.hasOwn(declaration, "webviewPort")) return { webviewPort: 0 };
    const port = declaration.webviewPort;
    if (
      typeof port !== "number" ||
      !Number.isSafeInteger(port) ||
      port < 1025 ||
      port > 65535
    )
      throw new CollectionValidationError("WEBVIEW_PORT_INVALID");
    return { webviewPort: port };
  } catch (error) {
    if (error instanceof WorkerInfrastructureError) throw error.original;
    throw new AuthorRuntimeError("collect", "AUTHOR_COLLECTION_ERROR", error);
  }
}
