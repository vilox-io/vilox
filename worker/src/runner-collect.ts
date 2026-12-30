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
import type { VisualCheckScan, VisualSites, VisualSite } from "./visual-checks.js";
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

// Reuse the bundler's resolved graph. An imported helper may be conditional,
// so report its unbound sites as unknown only to its own importers.
function assignVisualChecks(
  tests: Registration[],
  scans: Record<string, VisualCheckScan>,
  inputs: Metafile["inputs"],
): Map<Registration, VisualSite[]> {
  const assigned = new Map<Registration, VisualSite[]>();
  const files = new Map<string, Registration[]>();
  for (const test of tests) {
    if (!files.has(test.file)) files.set(test.file, []);
    files.get(test.file)!.push(test);
  }
  const parents = new Map<string, Set<string>>();
  for (const [file, input] of Object.entries(inputs)) {
    for (const dependency of input.imports) {
      if (dependency.external) continue;
      if (!parents.has(dependency.path)) parents.set(dependency.path, new Set());
      parents.get(dependency.path)!.add(file);
    }
  }
  function dependency(file: string, specifier: string) {
    return inputs[file]?.imports.find(edge => !edge.external && edge.original === specifier)?.path;
  }

  function exportedHelper(file: string | undefined, name: string, seen = new Set<string>()):
    { file: string; body: VisualSites } | undefined {
    if (!file || !scans[file]) return;
    const key = file + "\0" + name;
    if (seen.has(key)) return;
    seen.add(key);
    const scan = scans[file];
    const binding = scan.exports.get(name);
    if (binding?.module) return exportedHelper(dependency(file, binding.module), binding.name, seen);
    const body = binding && scan.helpers.get(binding.name);
    if (body) return { file, body };
    if (binding || name === "default") return;
    for (const module of scan.exportStars) {
      const helper = exportedHelper(dependency(file, module), name, seen);
      if (helper) return helper;
    }
  }

  function resolveCalls(file: string, body: VisualSites, visiting = new Set<VisualSites>()): VisualSite[] {
    if (!body.calls.length || visiting.has(body)) return body.checks;
    visiting.add(body);
    const result = [...body.checks];
    for (const call of body.calls) {
      const helper = call.module
        ? exportedHelper(dependency(file, call.module), call.name)
        : { file, body: scans[file].helpers.get(call.name) };
      if (!helper?.body || visiting.has(helper.body)) continue;
      for (const check of resolveCalls(helper.file, helper.body, visiting)) {
        if (call.platform && check.platform && check.platform !== call.platform) continue;
        const forwarded = { ...check, line: call.line, dynamic: call.dynamic || check.dynamic || undefined };
        if (call.platform) forwarded.platform = call.platform;
        result.push(forwarded);
      }
    }
    visiting.delete(body);
    return result;
  }
  function attach(test: Registration, checks: VisualSite[]) {
    if (!checks.length) return;
    if (!assigned.has(test)) assigned.set(test, []);
    assigned.get(test)!.push(...checks);
  }
  for (const [file, scan] of Object.entries(scans)) {
    const registered = files.get(file) ?? [];
    const shared = [...scan.file];
    const hooks = resolveCalls(file, scan.hooks);
    for (const test of registered) attach(test, hooks);
    for (const node of scan.tests) {
      const checks = resolveCalls(file, node);
      if (!checks.length) continue;
      let matched = false;
      for (const test of registered) {
        const title = test.row
          ? node.title?.replace(/\$(\w+)/g, (_, key: string) => test.row![key] ?? "")
          : node.title;
        const matches = node.id && test.options.id ? node.id === test.options.id : title === test.title;
        if (matches) {
          matched = true;
          attach(test, checks);
        }
      }
      if (!matched) shared.push(...checks.map(check => ({ ...check, dynamic: true })));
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
  async function inspectSource(file: string, text: string) {
    const { parseAuthoredSource, replayInputs } = await import("./replay-inputs.js");
    const parsed = parseAuthoredSource(file, text);
    replays[file] = replayInputs(parsed);
    const { scanVisualChecks } = await import("./visual-checks.js");
    visualScans[file] = scanVisualChecks(parsed);
  }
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
    await inspectSource(inlineFile, input.source);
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
              const text = await readFile(args.path, "utf8");
              const file = relative(root, args.path);
              if (!configurationOnly) await inspectSource(file, text);
              const loader: Loader = /\.tsx$/.test(args.path)
                ? "tsx"
                : /\.jsx$/.test(args.path)
                  ? "jsx"
                  : /\.[cm]?ts$/.test(args.path)
                    ? "ts"
                    : "js";
              return {
                contents:
                  `globalThis[Symbol.for('dev.vilox.author.runtime')].currentFile=${JSON.stringify(file)};\n` +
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
  return {
    out,
    r,
    bytes,
    replays,
    visualScans,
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
  const { out, r, bytes, replays, visualScans, inputs } = await loadAuthorModules(
    input,
    outputPath,
    signal,
    false,
  );
  applyProjectDefaults(frozenConfig, r.tests);
  finalizeRegistrations(frozenConfig);
  const visualAssignments = assignVisualChecks(r.tests, visualScans, inputs);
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
