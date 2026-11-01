import {errorDiagnostics,DefinitionMismatchError} from "./author-error.js";
import {readFileSync,realpathSync} from "node:fs";
import {resolve,relative,sep} from "node:path";
import {runtime,hash,type TestOptions,type Registration,type AuthorHook,type AuthorFailure,type AuthorExecution} from "./runtime.js";
import {makeContext,type TestContext} from "./context.js";
import {duration} from "./duration.js";
import {authorFailureCode} from "./operation.js";
function stable(value: unknown): unknown {
  if (typeof value === "function")
    throw new Error("unfrozen function in options");
  if (Array.isArray(value)) return value.map(stable);
  if (value && typeof value === "object")
    return Object.fromEntries(
      Object.keys(value)
        .sort()
        .map((k) => [k, stable((value as Record<string, unknown>)[k])]),
    );
  return value;
}
function register(
  title: string,
  options: TestOptions,
  fn: (ctx: TestContext) => Promise<void>,
  row?: Record<string, string>,
) {
  const r = runtime();
  if (r.registrationsClosed) throw new Error("AUTHOR_REGISTRATION_CLOSED");
  if (!options.requires || typeof options.requires !== "object")
    throw new Error(
      "Declare requires, including an explicit empty map for exploration",
    );
  let evaluated = { ...options };
  if (typeof options.network?.vars === "function") {
    if (!row) throw new Error("network.vars function needs test.each row");
    evaluated = {
      ...options,
      network: { ...options.network, vars: options.network.vars(row) },
    };
  }
  const body = JSON.stringify(
    stable({
      title,
      options: evaluated,
      row: row ?? null,
      file: r.currentFile,
      fn: fn.toString(),
    }),
  );
  const digest = hash(body);
  if (
    r.tests.some(
      (t) => t.title === title && JSON.stringify(t.row) === JSON.stringify(row),
    )
  )
    throw new Error("Duplicate test title/row");
  r.tests.push({
    id: hash(
      r.currentFile + ":" + title + ":" + JSON.stringify(row ?? null),
    ).slice(0, 32),
    title,
    file: r.currentFile,
    lineHash: hash(fn.toString()),
    options: evaluated,
    row,
    fn,
    hash: digest,
  });
}
interface TestFn {
  (
    title: string,
    options: TestOptions,
    fn: (ctx: TestContext) => Promise<void>,
  ): void;
  each(
    rows: Record<string, string>[],
  ): (
    title: string,
    options: TestOptions,
    fn: (ctx: TestContext) => Promise<void>,
  ) => void;
  beforeEach(fn: AuthorHook["fn"]): void;
  afterEach(fn: AuthorHook["fn"]): void;
}
function registerHook(stage: AuthorHook["stage"], fn: AuthorHook["fn"]): void {
  const r = runtime();
  if (r.registrationsClosed) throw new Error("AUTHOR_REGISTRATION_CLOSED");
  if (!r.currentFile || typeof fn !== "function") throw new Error("AUTHOR_HOOK_REQUIRES_FILE_AND_FUNCTION");
  if (!/\.vilox\.[cm]?[jt]s$/.test(r.currentFile)) throw new Error("AUTHOR_HOOK_REQUIRES_TEST_FILE");
  (r.hooks ??= []).push({ stage, file: r.currentFile, fn });
}
export const beforeEach = (fn: AuthorHook["fn"]): void => registerHook("beforeEach", fn);
export const afterEach = (fn: AuthorHook["fn"]): void => registerHook("afterEach", fn);
export const test: TestFn = Object.assign(
  (
    title: string,
    options: TestOptions,
    fn: (ctx: TestContext) => Promise<void>,
  ) => register(title, options, fn),
  {
    beforeEach,
    afterEach,
    each:
      (rows: Record<string, string>[]) =>
      (
        title: string,
        options: TestOptions,
        fn: (ctx: TestContext) => Promise<void>,
      ) => {
        for (const row of rows) {
          register(
            title.replace(/\$(\w+)/g, (_, k: string) => row[k] ?? ""),
            options,
            fn,
            row,
          );
        }
      },
  },
);
export function defineConfig<T>(config: T): T {
  return config;
}

export function asset(path: string): Buffer {
  const r = runtime();
  if (!path || path.startsWith("/") || path.split(/[\\/]/).includes(".."))
    throw new Error("Asset must be inside workspace");
  let a = r.assets[path];
  if (r.frozen) {
    if (!a) throw new DefinitionMismatchError("DEFINITION_MISMATCH: missing frozen asset");
    const b = Buffer.from(a.base64, "base64");
    if (hash(b) !== a.hash) throw new DefinitionMismatchError("DEFINITION_MISMATCH: asset hash");
    return b;
  }
  const full = realpathSync(resolve(r.root, path));
  const rel = relative(realpathSync(r.root), full);
  if (rel === ".." || rel.startsWith(".." + sep))
    throw new Error("Asset escapes workspace");
  const b = readFileSync(full);
  if (b.length > 32 * 1024 * 1024)
    throw new Error("Asset exceeds 32MB freeze budget");
  a = { path, hash: hash(b), base64: b.toString("base64") };
  r.assets[path] = a;
  return b;
}
function csv(text: string): Record<string, string>[] {
  const rows: string[][] = [];
  let row: string[] = [],
    field = "",
    quoted = false;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (c === '"') {
      if (quoted && text[i + 1] === '"') {
        field += '"';
        i++;
      } else if (field === "" || quoted) quoted = !quoted;
      else throw new Error("Invalid CSV quote");
    } else if (c === "," && !quoted) {
      row.push(field);
      field = "";
    } else if ((c === "\n" || c === "\r") && !quoted) {
      if (c === "\r" && text[i + 1] === "\n") i++;
      row.push(field);
      if (row.some((x) => x !== "")) rows.push(row);
      row = [];
      field = "";
    } else field += c;
  }
  if (quoted) throw new Error("Unterminated CSV quote");
  if (field !== "" || row.length) {
    row.push(field);
    rows.push(row);
  }
  const header = rows.shift() ?? [];
  if (new Set(header).size !== header.length || header.some((h) => !h))
    throw new Error("CSV headers must be unique");
  return rows.map((values) => {
    if (values.length !== header.length)
      throw new Error("CSV row width mismatch");
    return Object.fromEntries(header.map((h, i) => [h, values[i]]));
  });
}
export const data = {
  csv: (path: string) => csv(asset(path).toString("utf8")),
  json: <T>(path: string) => JSON.parse(asset(path).toString("utf8")) as T,
};
// One selected registration owns one context and one fixture pool. Hooks never
// become suite/worker resources and cannot survive into another attempt.
export async function executeRegistration(reg: Registration): Promise<AuthorFailure[]> {
  const r = runtime();
  if (r.mode !== "attempt" || (r.execution && r.execution.phase !== "closed"))
    throw new Error("ATTEMPT_EXECUTION_ALREADY_ACTIVE");
  const execution: AuthorExecution = { phase: "beforeEach", index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: [] };
  r.execution = execution;
  const { context, cleanup } = await makeContext(reg);
  // A pending JS Promise alone does not keep Node alive. The Engine owns the
  // attempt timeout/cancellation; wait for its signal instead of exiting before
  // afterEach and fixture cleanup can run.
  const lifetime = setTimeout(() => {}, 2147483647);
  const unhandled = (error: unknown) => execution.failures.push({
    stage: execution.phase === "closed" ? "operation" : execution.phase,
    index: execution.index, code: authorFailureCode(error), ...errorDiagnostics(error),
  });
  process.on("unhandledRejection", unhandled);
  const hooks = reg.hooks ?? [];
  const drain = async () => {
    // A resolved wait can schedule its subsequent input. Drain until both have
    // settled before a teardown callback can touch the same resource.
    do {
      while (execution.pending.size) await Promise.allSettled([...execution.pending]);
      // A facade's continuation can register another RPC after its own inner
      // promise resolves. Recheck after that turn before entering teardown.
      await new Promise<void>(resolve => setImmediate(resolve));
    } while (execution.pending.size);
    for (const { job, index, error } of execution.rejectedOperations.splice(0)) {
      if (!job.observed)
        execution.failures.push({ stage: "operation", index, code: authorFailureCode(error, true), ...errorDiagnostics(error) });
    }
  };
  const invoke = async (stage: "beforeEach" | "body" | "afterEach", index: number, fn: AuthorHook["fn"]) => {
    execution.phase = stage;
    execution.index = index;
    if (stage !== "afterEach" && r.signal.aborted) {
      execution.failures.push({ stage, index, code: "CANCELLED" });
      return false;
    }
    const previous = execution.failures.length;
    try { await fn(context); }
    catch (error) { execution.failures.push({ stage, index, code: authorFailureCode(error), ...errorDiagnostics(error) }); }
    await drain();
    return previous === execution.failures.length;
  };
  try {
    let ready = true;
    for (const [index, hook] of hooks.filter(hook => hook.stage === "beforeEach").entries()) {
      if (!await invoke("beforeEach", index, hook.fn)) { ready = false; break; }
    }
    if (ready) await invoke("body", 0, reg.fn);
  } finally {
    await drain();
    for (const [index, hook] of hooks.filter(hook => hook.stage === "afterEach").entries())
      await invoke("afterEach", index, hook.fn);
    execution.phase = "fixture";
    execution.index = 0;
    try { await cleanup(); }
    catch (error) {
      if (!execution.failures.some(failure => failure.stage === "fixture"))
        execution.failures.push({ stage: "fixture", index: 0, code: authorFailureCode(error), ...errorDiagnostics(error) });
    }
    await drain();
    if (r.signal.aborted && !execution.failures.some(failure => failure.code === "CANCELLED"))
      execution.failures.push({ stage: "body", index: 0, code: "CANCELLED" });
    execution.phase = "closed";
    process.removeListener("unhandledRejection", unhandled);
    clearTimeout(lifetime);
  }
  return execution.failures;
}
export function finalizeRegistrations(config: Record<string, unknown>): void {
  // Effective budgets are frozen here for authored TypeScript. Execution never
  // invents a missing timeout after the definition has already been hashed.
  const raw = config.run;
  if (raw !== undefined && (!raw || typeof raw !== "object" || Array.isArray(raw)))
    throw new Error("INVALID_PROJECT_RUN_POLICY");
  const declared = (raw ?? {}) as { recovery?: TestOptions["recovery"]; retry?: { max?: number }; timeouts?: { test?: string; inputSettle?: string; lifecycleSettle?: string; actionability?: string } };
  for (const value of [declared.retry, declared.timeouts, declared.recovery])
    if (value !== undefined && (!value || typeof value !== "object" || Array.isArray(value)))
      throw new Error("INVALID_PROJECT_RUN_POLICY");
  for (const key of ["test", "inputSettle", "lifecycleSettle", "actionability"] as const) {
    const value = declared.timeouts?.[key];
    if (value !== undefined && (typeof value !== "string" || value.length === 0))
      throw new Error(key === "test" ? "INVALID_TEST_TIMEOUT" : key === "inputSettle" ? "INVALID_INPUT_SETTLEMENT_BUDGET" : key === "actionability" ? "INVALID_ACTIONABILITY_BUDGET" : "INVALID_LIFECYCLE_SETTLEMENT_BUDGET");
  }
  const projectRun = {
    ...declared,
    retry: { ...declared.retry, max: declared.retry?.max ?? 0 },
    timeouts: { ...declared.timeouts, test: declared.timeouts?.test ?? "3m", inputSettle: declared.timeouts?.inputSettle ?? "20s", lifecycleSettle: declared.timeouts?.lifecycleSettle ?? "3m", actionability: declared.timeouts?.actionability ?? "30s" },
  };
  config.run = projectRun;
  runtime().projectConfig = config;
  if (
    projectRun?.retry?.max !== undefined &&
    (!Number.isInteger(projectRun.retry.max) ||
      projectRun.retry.max < 0 ||
      projectRun.retry.max > 3)
  )
    throw new Error("INVALID_PROJECT_RETRY_BUDGET");
  for (const key of ["inputSettle", "lifecycleSettle"] as const) {
    const budget = duration(projectRun.timeouts[key]);
    if (!Number.isSafeInteger(budget) || budget < 1 || budget > 300000)
      throw new Error(key === "inputSettle" ? "INVALID_INPUT_SETTLEMENT_BUDGET" : "INVALID_LIFECYCLE_SETTLEMENT_BUDGET");
  }
  const readyBudget = duration(projectRun.timeouts.actionability);
  // Match Go time.Duration representation; long workflows have no business ceiling.
  if (!Number.isSafeInteger(readyBudget) || readyBudget < 1 || readyBudget > Math.floor(Number(2n ** 63n - 1n) / 1000000))
    throw new Error("INVALID_ACTIONABILITY_BUDGET");
  for (const registration of runtime().tests) {
    registration.hooks = (runtime().hooks ?? []).filter(hook => hook.file === registration.file);
    const options = { ...registration.options };
    if (options.retry === undefined && projectRun?.retry?.max !== undefined)
      options.retry = projectRun.retry.max;
    if (options.timeoutMs === undefined && projectRun?.timeouts?.test)
      options.timeoutMs = duration(projectRun.timeouts.test);
    if (
      options.timeoutMs !== undefined &&
      (!Number.isSafeInteger(options.timeoutMs) ||
        options.timeoutMs < 1 ||
        options.timeoutMs > 86400000)
    )
      throw new Error("INVALID_TEST_TIMEOUT");
    for (const [field, allowed] of [["platforms", ["android", "ios", "harmony"]], ["runtimeKinds", ["physical", "simulator"]]] as const) {
      const values = options[field];
      if (values !== undefined && (!Array.isArray(values) || values.length === 0 || new Set(values).size !== values.length || values.some(value => !(allowed as readonly string[]).includes(value))))
        throw new Error("INVALID_TEST_TARGET_SELECTOR");
    }
    const recovery = options.recovery ?? projectRun.recovery;
    if (recovery !== undefined) {
      if (!recovery || typeof recovery !== "object" || Array.isArray(recovery) ||
          !Number.isInteger(recovery.max) || recovery.max < 0 || recovery.max > 3 ||
          !["beforeEach", "reset"].includes(recovery.baseline) ||
          recovery.timeoutMs !== undefined && (!Number.isSafeInteger(recovery.timeoutMs) || recovery.timeoutMs < 1 || recovery.timeoutMs > 300000))
        throw new Error("INVALID_CASE_RECOVERY_POLICY");
      if (recovery.max > 0 && recovery.baseline === "beforeEach" && !registration.hooks.some(hook => hook.stage === "beforeEach"))
        throw new Error("CASE_RECOVERY_BASELINE_REQUIRED");
      if (recovery.max > 0 && recovery.baseline === "reset" && (!options.reset || Object.keys(options.reset).length === 0))
        throw new Error("CASE_RECOVERY_BASELINE_REQUIRED");
      options.recovery = { ...recovery, timeoutMs: recovery.timeoutMs ?? 30000 };
    }
    registration.options = options;
    registration.hash = hash(
      JSON.stringify(
        stable({
          title: registration.title,
          options,
          row: registration.row ?? null,
          file: registration.file,
          fn: registration.fn.toString(),
          hooks: registration.hooks.map(hook => ({ stage: hook.stage, file: hook.file, fn: hook.fn.toString() })),
        }),
      ),
    );
  }
  runtime().registrationsClosed = true;
}
