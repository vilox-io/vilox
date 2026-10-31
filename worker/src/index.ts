import { INPUT_OPERATIONS } from "./generated/protocol.js";
import { createHash, randomUUID } from "node:crypto";
import { AsyncLocalStorage } from "node:async_hooks";
import { readFileSync, realpathSync } from "node:fs";
import { resolve, relative, sep } from "node:path";
import http from "node:http";
import YAML from "yaml";
import { parseJSON } from "./json.js";
import { Agent, AgentWaitError } from "./agent.js";
import { CollectError, type CollectOptions, type CollectResult } from "./collect.js";
export { CollectError } from "./collect.js";
export type { CollectOptions, CollectResult, CollectField, CollectAttribute, CollectedRow } from "./collect.js";
import { immutableSelector, textMatch, descendant, resolveNodes, validateSelectorShape, recordFlowSelectors, SelectorError, type Selector } from "./selector.js";
export { SelectorError } from "./selector.js";
export type { Selector, TextMatch } from "./selector.js";
import type { AttemptResolveParams, AttemptResolveResult, NetworkProxyEndpoint, NativeOperationOutcome, NativeReadRequest, NativeReadResult, Observation, AttemptNetFlowsParams, AttemptNetFieldsParams, NetworkFlowsReadResult, NetworkFieldsReadResult, GoalSpec, NativeWaitRequest, GoalWebScope, WebSelector } from "./generated/protocol.js";
import type { OperationArgs, OperationParams, NativeInputArgs, NativeInputParams, NativeOperationArgs } from "./operation-contract.js";
import { createWebViews, WebLocator, WebWaitError, WebOperationError, webAssertion, type WebViews, type WebLocatorAssertion, type WebPage } from "./webview.js";
export { WebPage, WebLocator } from "./webview.js";
export type { WebViews, WebLocatorAssertion } from "./webview.js";
export { Agent, VisualTarget, VisualTargetError } from "./agent.js";
export type { AgentActOptions, AgentQueryOptions, AgentWaitOptions, AgentObservation, GoalSpec, GoalResult, VisualLocateOptions, VisualTargetResult } from "./agent.js";
export type { TextReading, RecognizedTextLine, TextReaderIdentity } from "./generated/protocol.js";
export type { NetworkRule } from "./generated/protocol.js";
export * from "./engine-port.js";
export * from "./planning.js";
export * from "./replay.js";
export * from "./reporting.js";
export const VERSION = "1.1.1";
export type Source = "ui" | "network" | "visual" | "backend" | "value";
export interface TestOptions {
  requires: Record<
    string,
    Source | { source: Source; required?: boolean; sourceStrength?: string }
  >;
  reset?: Record<string, string>;
  platforms?: string[];
  runtimeKinds?: Array<"physical" | "simulator">;
  network?: {
    scope?: string;
    vars?:
      | Record<string, unknown>
      | ((row: Record<string, string>) => Record<string, unknown>);
  };
  retry?: number;
  recovery?: { max: number; baseline: "beforeEach" | "reset"; timeoutMs?: number };
  timeoutMs?: number;
}
export interface Registration {
  id: string;
  title: string;
  file: string;
  lineHash: string;
  options: TestOptions;
  row?: Record<string, string>;
  fn: (ctx: TestContext) => Promise<void>;
  hooks?: AuthorHook[];
  hash: string;
}
export interface AuthorHook {
  stage: "beforeEach" | "afterEach";
  file: string;
  fn: (ctx: TestContext) => void | Promise<void>;
}
export interface AuthorFailure {
  stage: "beforeEach" | "body" | "afterEach" | "fixture" | "operation";
  index: number;
  code: string;
}
interface AuthorExecution {
  phase: AuthorFailure["stage"] | "closed";
  index: number;
  operation: number;
  pending: Set<Promise<unknown>>;
  rejectedOperations: Array<{ job: { readonly observed: boolean }; index: number; error: unknown }>;
  failures: AuthorFailure[];
}
export interface Asset {
  path: string;
  hash: string;
  base64: string;
}
export interface Runtime {
  mode: "collect" | "attempt";
  root: string;
  tests: Registration[];
  assets: Record<string, Asset>;
  currentFile: string;
  token?: string;
  socket?: string;
  workspaceId?: string;
  attemptId?: string;
  signal: AbortSignal;
  fenced: boolean;
  frozen: boolean;
  context?: TestContext;
  projectConfig?: Record<string, unknown>;
  hooks?: AuthorHook[];
  registrationsClosed?: boolean;
  execution?: AuthorExecution;
}
const key = Symbol.for("dev.vilox.author.runtime");
export function runtime(): Runtime {
  const r = (globalThis as Record<symbol, Runtime>)[key];
  if (!r)
    throw new Error(
      "Use vilox collect/run; author modules do not execute tests standalone",
    );
  return r;
}
export function installRuntime(r: Runtime) {
  (globalThis as Record<symbol, Runtime>)[key] = r;
}
export function hash(value: string | Uint8Array) {
  return createHash("sha256").update(value).digest("hex");
}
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
    if (!a) throw new Error("DEFINITION_MISMATCH: missing frozen asset");
    const b = Buffer.from(a.base64, "base64");
    if (hash(b) !== a.hash) throw new Error("DEFINITION_MISMATCH: asset hash");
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
export class OpError extends Error {
  constructor(
    public code: string,
    public details: unknown,
  ) {
    super(code);
    this.name = "OpError";
  }
}
const failureCodes = new Set([
  "DEFINITION_MISMATCH", "OBSERVATION_CONNECTION_INTERRUPTED", "NATIVE_TRANSPORT_FAILED", "OPERATION_FAILED", "NATIVE_EXECUTION_INTERRUPTED", "INPUT_FENCED",
  "CANCELLED", "FIXTURE_CLEANUP_UNRESOLVED", "UNSAFE_JSON_INTEGER", "ATTEMPT_LIFECYCLE_CLOSED",
]);
function authorFailureCode(error: unknown, operation = false): string {
  if (error instanceof Error) {
    if (error.name === "AbortError") return "CANCELLED";
    if (error instanceof SelectorError || error instanceof CollectError) return error.code;
    if (error instanceof AgentWaitError || error instanceof WebWaitError || error instanceof WebOperationError) return error.code;
    if (error.name === "UnsafeJSONInteger") return "UNSAFE_JSON_INTEGER";
    if (error.message.startsWith("DEFINITION_")) return "DEFINITION_MISMATCH";
    if (error.name === "OpError") {
      const code = (error as OpError).code;
      return failureCodes.has(code) || /^[A-Z][A-Z0-9_]{1,79}$/.test(code) ? code : "OPERATION_FAILED";
    }
    if (error.message === "FIXTURE_CLEANUP_UNRESOLVED") return "FIXTURE_CLEANUP_UNRESOLVED";
  }
  return operation ? "OPERATION_FAILED" : "AUTHOR_EXECUTION_ERROR";
}
// Awaiting or chaining a public operation transfers its rejection to ordinary
// JavaScript control flow. The lifecycle separately drains the internal monitor,
// so waiting for cleanup cannot make a floated rejection look handled.
class OwnedOperation<T> extends Promise<T> {
  observed = false;
  static get [Symbol.species](): PromiseConstructor { return Promise; }
  override then<A = T, B = never>(
    fulfilled?: ((value: T) => A | PromiseLike<A>) | null,
    rejected?: ((reason: unknown) => B | PromiseLike<B>) | null,
  ): Promise<A | B> {
    this.observed = true;
    return super.then(fulfilled, rejected);
  }
}
function ownOperation<T>(action: () => Promise<T>): Promise<T> {
  const r = runtime(), execution = r.execution;
  if (r.mode === "attempt" && !execution)
    throw new OpError("ATTEMPT_LIFECYCLE_NOT_ACTIVE", { notAdmitted: true });
  if (execution?.phase === "closed")
    return Promise.reject(new OpError("ATTEMPT_LIFECYCLE_CLOSED", { notAdmitted: true }));
  const job = new OwnedOperation<T>((resolve) => resolve(action()));
  if (execution) {
    const index = execution.operation++;
    const monitor = Promise.prototype.then.call(job,
      () => { execution.pending.delete(monitor); },
      (error: unknown) => {
        execution.pending.delete(monitor);
        execution.rejectedOperations.push({ job, index, error });
      }) as Promise<unknown>;
    execution.pending.add(monitor);
  }
  return job;
}
export function op<T = unknown>(...args: OperationArgs): Promise<T> {
  const [operation, params = {}] = args;
  return ownOperation(() => sendOperation<T>(operation, params));
}
async function sendOperation<T>(
  operation: string,
  params: object,
  readSignal?: AbortSignal,
): Promise<T> {
  const r = runtime();
  if (r.mode !== "attempt" || !r.token || !r.socket || !r.attemptId)
    throw new Error("Collection has no device/network authority");
  const nativeInput = (INPUT_OPERATIONS as readonly string[]).includes(operation) ||
    operation === "agent.act" || operation === "agent.targetInput" ||
    operation === "native.action" || operation === "native.scroll" || operation === "native.collect";
  // Cancelling a read closes only this HTTP request. Dispatched native input
  // must still await its actual settlement, regardless of a caller's budget.
  if (readSignal && operation !== "observe" && operation !== "native.read") throw new Error("READ_CANCELLATION_REQUIRES_READ_OPERATION");
  if (readSignal?.aborted) throw readSignal.reason;
  if (nativeInput) {
    if (r.fenced) throw new OpError("INPUT_FENCED", { notAdmitted: true });
    if (r.signal.aborted) throw new OpError("CANCELLED", { notAdmitted: true });
  }
  const payload = JSON.stringify({
    method: "attempt.op",
    workspaceId: r.workspaceId,
    params: { attemptId: r.attemptId, operation, params },
  });
  return await new Promise<T>((res, rej) => {
    let complete = false;
    const fail = (error: unknown) => {
      if (complete) return;
      complete = true;
      // Only an actual connect failure proves that this socket delivered no
      // request. The peer can receive bytes before the local finish event;
      // write/read failures and missing replies therefore remain uncertain.
      const connectFailed = error instanceof Error && "syscall" in error && error.syscall === "connect";
      if (nativeInput && !connectFailed) r.fenced = true;
      rej(readSignal?.aborted ? readSignal.reason : error);
    };
    const req = http.request(
      {
        socketPath: r.socket,
        path: "/rpc",
        method: "POST",
        signal: readSignal,
        headers: {
          authorization: `Bearer ${r.token}`,
          "content-type": "application/json",
          "content-length": Buffer.byteLength(payload),
        },
      },
      (response) => {
        const chunks: Buffer[] = [];
        let n = 0;
        const incomplete = () => fail(new Error("ENGINE_RESPONSE_INCOMPLETE"));
        response.on("aborted", incomplete);
        response.on("error", incomplete);
        response.on("close", () => { if (!response.complete) incomplete(); });
        response.on("data", (b: Buffer) => {
          if (complete) return;
          n += b.length;
          if (n > 16 * 1024 * 1024) {
            req.destroy(new Error("host response exceeds budget"));
            return;
          }
          chunks.push(b);
        });
        response.on("end", () => {
          if (complete) return;
          try {
            const result = parseJSON(Buffer.concat(chunks).toString()) as { error?: { code: string; data: unknown }; result?: unknown };
            if (!response.complete || response.statusCode !== 200 || !result || typeof result !== "object" || Array.isArray(result) ||
                (Object.hasOwn(result, "error") === Object.hasOwn(result, "result")))
              throw new Error("ENGINE_RESPONSE_INVALID");
            if (result.error) {
              if (typeof result.error.code !== "string" || !result.error.code) throw new Error("ENGINE_RESPONSE_INVALID");
              if (
                ["NATIVE_EXECUTION_INTERRUPTED", "INPUT_FENCED"].includes(result.error.code)
              )
                r.fenced = true;
              complete = true;
              rej(new OpError(result.error.code, result.error.data));
            } else { complete = true; res(result.result as T); }
          } catch (e) {
            fail(e);
          }
        });
      },
    );
    // The attempt and native operation own their deadlines. Adding an HTTP
    // timer here would also impose a hidden deadline on model operations.
    req.on("error", fail);
    req.end(payload);
  });
}
export function locatorId(selector: Selector): string {
  return `locator-${hash(JSON.stringify(selector)).slice(0, 16)}`;
}
export interface TextLocatorOptions { exact?: boolean }
export interface RoleLocatorOptions { name?: string | RegExp; exact?: boolean }
export interface LocatorFilter { hasText?: string | RegExp; hasNotText?: string | RegExp; has?: Locator; hasNot?: Locator }

const resolutions = new WeakMap<TestContext, WeakMap<object, Map<string, UITreeNode[]>>>();
async function resolveCapture(context: TestContext, observation: LocatorObservation, selectors: readonly Selector[], signal?: AbortSignal): Promise<UITreeNode[][]> {
  let captures = resolutions.get(context);
  if (!captures) { captures = new WeakMap(); resolutions.set(context, captures); }
  let cached = captures.get(observation);
  if (!cached) { cached = new Map(); captures.set(observation, cached); }
  const missing = selectors.filter(selector => !cached.has(JSON.stringify(selector)));
  if (missing.length) {
    const treeStructure = observation.treeStructure;
    if (treeStructure !== "hierarchical" && treeStructure !== "flat") throw new SelectorError("NATIVE_TREE_STRUCTURE_INVALID");
    const results = await resolveNodes(context.ui.resolve, { obsId: observation.obsId, treeStructure, tree: observation.tree }, missing, signal);
    missing.forEach((selector, index) => cached!.set(JSON.stringify(selector), results[index]));
  }
  return selectors.map(selector => cached!.get(JSON.stringify(selector))!);
}
export class Locator {
  readonly obligationId: string;
  readonly selector: Selector;
  constructor(private readonly context: TestContext, selector: Selector, obligationId?: string) {
    this.selector = immutableSelector(selector);
    this.obligationId = obligationId ?? locatorId(this.selector);
  }
  locator(selector: Selector, obligationId?: string): Locator { return new Locator(this.context, descendant(this.selector, selector), obligationId); }
  getByRole(role: string, options: RoleLocatorOptions = {}): Locator { return this.locator({ role, ...(options.name === undefined ? {} : { label: textMatch(options.name, options) }) }); }
  getByLabel(value: string | RegExp, options: TextLocatorOptions = {}): Locator { return this.locator({ label: textMatch(value, options) }); }
  getByTestId(id: string): Locator { return this.locator({ id }); }
  getByPlaceholder(value: string | RegExp, options: TextLocatorOptions = {}): Locator { return this.locator({ placeholder: textMatch(value, options) }); }
  getByText(value: string | RegExp, options: TextLocatorOptions = {}): Locator { return this.locator({ text: textMatch(value, options) }); }
  filter(options: LocatorFilter): Locator {
    for (const child of [options.has, options.hasNot]) if (child && child.context !== this.context) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
    return new Locator(this.context, { kind: "filter", locator: this.selector,
      ...(options.hasText === undefined ? {} : { hasText: textMatch(options.hasText, { exact: false }) }),
      ...(options.hasNotText === undefined ? {} : { hasNotText: textMatch(options.hasNotText, { exact: false }) }),
      ...(options.has ? { has: options.has.selector } : {}), ...(options.hasNot ? { hasNot: options.hasNot.selector } : {}) });
  }
  and(other: Locator): Locator { return this.combine("and", other); }
  or(other: Locator): Locator { return this.combine("or", other); }
  private combine(kind: "and" | "or", other: Locator): Locator {
    if (other.context !== this.context) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
    return new Locator(this.context, { kind, locators: [this.selector, other.selector] });
  }
  /** Index is this capture's enumeration order, not a stable business identity. */
  nth(index: number): Locator {
    if (!Number.isSafeInteger(index) || index < -10000 || index > 10000) throw new SelectorError("SELECTOR_INDEX_INVALID");
    return new Locator(this.context, { kind: "nth", locator: this.selector, index });
  }
  first(): Locator { return this.nth(0); }
  last(): Locator { return this.nth(-1); }
  async count(): Promise<number> {
    return ownOperation(async () => {
      const value = await this.readProperty("count");
      if (typeof value !== "number" || !Number.isSafeInteger(value) || value < 0) throw new SelectorError("SELECTOR_RESOLUTION_UNVERIFIED");
      return value;
    });
  }
  private async readProperty(property: NativeReadRequest["property"]): Promise<unknown> {
    const result = await this.context.ui.read({ property, selector: this.selector });
    if (!result.readId || result.property !== property) throw new SelectorError("NATIVE_READ_RESULT_INVALID");
    if (!result.available && result.code === "SELECTOR_RESOLUTION_UNVERIFIED") throw new SelectorError(result.code);
    return result.available ? result.value : undefined;
  }
  async textContent(): Promise<string | undefined> { return ownOperation(async () => { const value = await this.readProperty("text"); return typeof value === "string" ? value : undefined; }); }
  async isEnabled(): Promise<boolean | undefined> { return ownOperation(async () => { const value = await this.readProperty("enabled"); return typeof value === "boolean" ? value : undefined; }); }
  async isFocused(): Promise<boolean | undefined> { return ownOperation(async () => { const value = await this.readProperty("focused"); return typeof value === "boolean" ? value : undefined; }); }
  async isChecked(): Promise<boolean | undefined> { return ownOperation(async () => { const value = await this.readProperty("checked"); return typeof value === "boolean" ? value : undefined; }); }
  async inputValue(): Promise<string> {
    return ownOperation(async () => {
      const value = await this.readProperty("text");
      if (typeof value !== "string") throw new SelectorError("INPUT_VALUE_UNAVAILABLE");
      return value;
    });
  }
  async screenshot(): Promise<Buffer> {
    const result = await op<{ base64: string; evidenceId: string; bounds: number[] }>("artifact.screenshot", { selector: this.selector });
    if (typeof result.base64 !== "string" || !result.evidenceId || !validBounds(result.bounds)) throw new SelectorError("SCREENSHOT_EVIDENCE_REQUIRED");
    const bytes = Buffer.from(result.base64, "base64");
    screenshotEvidence.set(bytes, { evidenceId: result.evidenceId, bounds: result.bounds, hash: hash(bytes) });
    return bytes;
  }
  async boundingBox(): Promise<{ x: number; y: number; width: number; height: number } | undefined> {
    return ownOperation(async () => { const bounds = await this.readProperty("bounds"); if (!validBounds(bounds)) return;
      return { x: bounds[0], y: bounds[1], width: bounds[2] - bounds[0], height: bounds[3] - bounds[1] }; });
  }
  private async native(...args: NativeOperationArgs): Promise<NativeOperationOutcome> {
    const outcome = await op<NativeOperationOutcome>(...args);
    if (outcome.status === "interrupted") runtime().fenced = true;
    if (outcome.status !== "succeeded" && outcome.status !== "noop")
      throw new OpError(outcome.code || (outcome.status === "running" ? "NATIVE_OPERATION_IN_PROGRESS" : "NATIVE_OPERATION_INCOMPLETE"), outcome);
    return outcome;
  }
  async click(): Promise<unknown> {
    return this.native("native.action", { operationId: randomUUID(), action: "tap", selector: this.selector, timeoutMs: this.context.timeouts.actionabilityMs });
  }
  async fill(text: string): Promise<unknown> { return this.type(text, { replace: true }); }
  async type(text: string, options: { replace?: boolean } = {}): Promise<unknown> {
    return this.native("native.action", { operationId: randomUUID(), action: "type", selector: this.selector, text, replace: options.replace ?? false, timeoutMs: this.context.timeouts.actionabilityMs });
  }
  async clear(): Promise<unknown> { return this.fill(""); }
  async check(): Promise<void> {
    await this.native("native.action", { operationId: randomUUID(), action: "setChecked", selector: this.selector, checked: true, timeoutMs: this.context.timeouts.actionabilityMs });
  }
  async uncheck(): Promise<void> {
    await this.native("native.action", { operationId: randomUUID(), action: "setChecked", selector: this.selector, checked: false, timeoutMs: this.context.timeouts.actionabilityMs });
  }
  async dragTo(target: Locator, options: { timeoutMs?: number; durationMs?: number } = {}): Promise<unknown> {
    if (target.context !== this.context) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
    return this.native("native.action", { operationId: randomUUID(), action: "drag", selector: this.selector, targetSelector: target.selector,
      durationMs: options.durationMs ?? 800, timeoutMs: options.timeoutMs ?? this.context.timeouts.actionabilityMs });
  }
  async pinch(scale: number, options: { timeoutMs?: number; durationMs?: number } = {}): Promise<unknown> {
    return this.native("native.action", { operationId: randomUUID(), action: "pinch", selector: this.selector, scale,
      durationMs: options.durationMs ?? 800, timeoutMs: options.timeoutMs ?? this.context.timeouts.actionabilityMs });
  }
  async waitFor(timeoutMs = 10000): Promise<unknown> { return this.context.ui.wait(this.selector, timeoutMs); }
  async scroll(direction: "up" | "down" | "left" | "right", options: { durationMs?: number; timeoutMs?: number } = {}): Promise<unknown> {
    return this.native("native.action", { operationId: randomUUID(), action: "scroll", selector: this.selector, direction,
      ...(options.durationMs === undefined ? {} : { durationMs: options.durationMs }), timeoutMs: options.timeoutMs ?? this.context.timeouts.actionabilityMs });
  }
  async scrollIntoViewIfNeeded(options: { direction?: "up" | "down" | "left" | "right"; container?: Locator; maxSwipes?: number; timeoutMs?: number } = {}): Promise<void> {
    if (options.container !== undefined && (!(options.container instanceof Locator) || options.container.context !== this.context)) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
    await this.native("native.scroll", { operationId: randomUUID(), selector: this.selector,
      ...(options.container ? { container: options.container.selector } : {}), direction: options.direction ?? "up",
      maxSwipes: options.maxSwipes ?? 12, timeoutMs: options.timeoutMs ?? 30000 });
  }
  async collect(options: CollectOptions<Locator>): Promise<CollectResult> {
    return ownOperation(async () => {
      for (const locator of [options.container, options.start, options.end]) if (!(locator instanceof Locator) || locator.context !== this.context) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
      const outcome = await op<NativeOperationOutcome>("native.collect", { operationId: randomUUID(), rowSelector: this.selector,
        container: options.container.selector, start: options.start.selector, end: options.end.selector,
        fields: Object.fromEntries(Object.entries(options.fields).map(([name, field]) => [name, { ...field, ...(field.selector ? { selector: immutableSelector(field.selector) } : {}) }])),
        stableKey: options.stableKey, direction: options.direction ?? "up", maxPages: options.maxPages ?? 20, maxItems: options.maxItems ?? 1000, timeoutMs: options.timeoutMs ?? 30000 });
      if (outcome.status === "interrupted") runtime().fenced = true;
      if (!outcome.collect) throw new OpError(outcome.code || "COLLECT_RESULT_UNAVAILABLE", outcome);
      const collection = outcome.collect as CollectResult; // scalar fields are enforced by NativeCollectResult schema
      if (outcome.code || !["succeeded", "partial"].includes(outcome.status)) {
        const error = new OpError(outcome.code || "NATIVE_OPERATION_INCOMPLETE", outcome);
        throw new CollectError(error.code, collection, error);
      }
      if (options.artifactName) await this.context.testInfo.attach(options.artifactName, { contentType: "application/json", body: JSON.stringify(collection) });
      return collection;
    });
  }
}

type UITreeNode = Record<string, unknown> & { children?: UITreeNode[] };
interface LocatorObservation extends Omit<Observation, "tree"> {
  tree?: UITreeNode[];
}
const screenshotEvidence = new WeakMap<Uint8Array, { evidenceId: string; bounds: number[]; hash: string }>();
function validBounds(value: unknown): value is number[] {
  return Array.isArray(value) && value.length === 4 && value.every(n => typeof n === "number" && Number.isFinite(n)) && value[2] > value[0] && value[3] > value[1];
}

export interface Fixture<T> {
  name: string;
  setup: (
    context: TestContext,
    use: (value: T) => Promise<void>,
  ) => Promise<void>;
}
export function fixture<T>(
  name: string,
  setup: Fixture<T>["setup"],
): Fixture<T> {
  if (!name) throw new Error("Fixture name required");
  return { name, setup };
}
export interface TestContext {
  readonly timeouts: Readonly<{ actionabilityMs: number }>;
  web: WebViews;
  agent: Agent;
  app: {
    launch: (options?: { arguments?: Record<string, string> }) => Promise<unknown>;
    terminate: () => Promise<unknown>;
    background: (durationMs?: number) => Promise<unknown>;
  };
  ui: {
    tap: (s: Selector, options?: { observationId?: string }) => Promise<unknown>;
    type: (s: Selector, text: string, options?: { replace?: boolean; observationId?: string }) => Promise<unknown>;
    swipe: (p: NativeInputParams<"swipe">) => Promise<unknown>;
    drag: (p: NativeInputParams<"drag">) => Promise<unknown>;
    pinch: (p: NativeInputParams<"pinch">) => Promise<unknown>;
    key: (key: NativeInputParams<"key">["key"]) => Promise<unknown>;
    observe: (options?: { projection?: Observation["projection"]; signal?: AbortSignal }) => Promise<unknown>;
    read: (request: NativeReadRequest, options?: { signal?: AbortSignal }) => Promise<NativeReadResult>;
    keyboardVisible: () => Promise<boolean>;
    wait: (s: Selector, timeoutMs?: number) => Promise<unknown>;
    resolve: (params: AttemptResolveParams) => Promise<AttemptResolveResult>;
    getByRole: (role: string, options?: RoleLocatorOptions) => Locator;
    getByLabel: (value: string | RegExp, options?: TextLocatorOptions) => Locator;
    getByTestId: (id: string) => Locator;
    getByPlaceholder: (value: string | RegExp, options?: TextLocatorOptions) => Locator;
    getByText: (value: string | RegExp, options?: TextLocatorOptions) => Locator;
    locator: (s: Selector, obligationId?: string) => Locator;
  };
  net: {
    proxy: () => Promise<NetworkProxyEndpoint>;
    flows: (query?: AttemptNetFlowsParams) => Promise<NetworkFlowsReadResult>;
    fields: (query: AttemptNetFieldsParams) => Promise<NetworkFieldsReadResult>;
    expectHit: (
      id: string,
      opts: { rule: string; within?: string; sourceStrength?: string },
    ) => Promise<unknown>;
  };
  backend: {
    post: <T = Record<string, unknown>>(
      path: string,
      body: unknown,
    ) => Promise<T>;
    get: <T = Record<string, unknown>>(path: string) => Promise<T>;
    delete: (path: string) => Promise<unknown>;
  };
  row?: Record<string, string>;
  testInfo: { attach: (name: string, attachment: { body: string | Uint8Array; contentType: OperationParams<"artifact.attach">["contentType"] }) => Promise<unknown> };
  signal: AbortSignal;
  use: <T>(f: Fixture<T>) => Promise<T>;
}
let current: TestContext | undefined;
export interface ValueAssertion {
  toEqual: (expected: unknown, obligationId?: string) => Promise<unknown>;
}
export interface LocatorAssertion extends ValueAssertion {
  toBeVisible: () => Promise<unknown>;
  toHaveText: (text: string) => Promise<unknown>;
  toBeChecked: () => Promise<unknown>;
  not: { toBeChecked: () => Promise<unknown> };
}
export function expect(value: WebLocator, obligationId?: string): WebLocatorAssertion;
export function expect(value: Locator, obligationId?: string): LocatorAssertion;
export function expect(value: unknown, obligationId?: string): ValueAssertion;
export function expect(value: unknown, obligationId?: string): ValueAssertion | LocatorAssertion | WebLocatorAssertion {
  if (value instanceof WebLocator) return webAssertion(value, obligationId ?? "author-ui");
  const result: ValueAssertion = {
    toEqual: (expected: unknown, id = obligationId ?? "author-value") =>
      op("check.value", { obligationId: id, actual: value, expected }),
  };
  if (!(value instanceof Locator)) return result;
  const id = obligationId ?? value.obligationId;
  const params = { obligationId: id, selector: value.selector, timeoutMs: 10000 };
  const checked = (expected: boolean) => op("check.ui", { ...params, matcher: "checked", expected });
  return {
    ...result,
    toBeVisible: () => op("check.ui", { ...params, matcher: "visible" }),
    toHaveText: (text: string) => op("check.ui", { ...params, matcher: "text", expected: text }),
    toBeChecked: () => checked(true),
    not: { toBeChecked: () => checked(false) },
  };
}
expect.ui = (id: string, selector: Selector) => ({
  toHaveText: (text: string) =>
    op("check.ui", {
      obligationId: id,
      selector,
      matcher: "text",
      expected: text,
      timeoutMs: 10000,
    }),
  toBeVisible: () =>
    op("check.ui", { obligationId: id, selector, matcher: "visible", timeoutMs: 10000 }),
});
expect.visual = (id: string, baseline: string) => ({
  toMatch: () => op("check.visual", { obligationId: id, baseline }),
});
expect.backend = (id: string, path: string) => ({
  toEqual: (expected: unknown) =>
    op("check.backend", { obligationId: id, path, expected }),
});
export function duration(text: string): number {
  const m = /^(\d+)(ms|s|m)$/.exec(text);
  if (!m) throw new Error("Invalid duration");
  return Number(m[1]) * ({ ms: 1, s: 1000, m: 60000 }[m[2]] ?? 0);
}
export async function makeContext(
  reg: Registration,
): Promise<{ context: TestContext; cleanup: () => Promise<void> }> {
  const r = runtime();
  const actionability = ((r.projectConfig?.run as { timeouts?: { actionability?: string } } | undefined)?.timeouts?.actionability);
  if (typeof actionability !== "string") throw new Error("FROZEN_ACTIONABILITY_BUDGET_REQUIRED");
  const actionabilityMs = duration(actionability);
  const fixtures = new Map<
    string,
    { identity: Fixture<unknown>; ready: Promise<unknown>; release: () => void; finished: Promise<void>; opened: boolean; dependencies: Set<string> }
  >();
  const order: string[] = [];
  const setupPath = new AsyncLocalStorage<readonly string[]>();
  let cleaning = false;
  const input = async (...[operation, params]: NativeInputArgs) => {
    const result = await ownOperation(() => sendOperation<{ settlement: string }>(operation, {
      ...params,
      inputId: randomUUID(),
    }));
    if (result.settlement !== "settled_ok") {
      if (!["rejected_before_effect", "settled_error"].includes(result.settlement)) r.fenced = true;
      throw new OpError(
        result.settlement === "rejected_before_effect"
          ? "INPUT_REJECTED"
          : "NATIVE_INPUT_ERROR",
        result,
      );
    }
    return result;
  };

  const nativeTarget = async (selector: Selector, observationId: string): Promise<{ nodeId: string }> => {
    if (Object.keys(selector).length === 1 && "nodeId" in selector && typeof selector.nodeId === "string" && selector.nodeId) return { nodeId: selector.nodeId };
    const result = await op<AttemptResolveResult>("resolve", { observationId, queries: [{ queryId: "target", selector }] });
    const answer = result?.results?.[0];
    if (result?.observationId !== observationId || result.results.length !== 1 || answer?.queryId !== "target" || !Array.isArray(answer.nodeIds) || !Array.isArray(answer.unavailableReasons)) throw new SelectorError("SELECTOR_RESOLUTION_INVALID");
    if (answer.complete !== true) throw new SelectorError("SELECTOR_RESOLUTION_UNVERIFIED", answer.unavailableReasons);
    if (answer.nodeIds.length !== 1 || typeof answer.nodeIds[0] !== "string" || !answer.nodeIds[0]) throw new SelectorError(answer.nodeIds.length > 1 ? "LOCATOR_AMBIGUOUS" : "LOCATOR_UNAVAILABLE");
    return { nodeId: answer.nodeIds[0] };
  };
  const context: TestContext = {
    timeouts: Object.freeze({ actionabilityMs }),
    agent: undefined as unknown as Agent,
    web: createWebViews(op, input, { run: ownOperation, signal: r.signal }),
    app: {
      launch: (options = {}) => input("launch", options),
      terminate: () => input("terminate", {}),
      background: (durationMs = 1000) => input("background", { durationMs }),
    },
    ui: {
      tap: (selector, options = {}) => ownOperation(async () => { if (!options.observationId) return new Locator(context, selector).click(); return input("tap", { selector: await nativeTarget(selector, options.observationId), ...options }); }),
      type: (selector, text, options = {}) => ownOperation(async () => { if (!options.observationId) return new Locator(context, selector).type(text, options); return input("type", { selector: await nativeTarget(selector, options.observationId), text, ...options, replace: options.replace ?? false }); }),
      swipe: (p) => input("swipe", p),
      drag: (p) => input("drag", p),
      pinch: p => ownOperation(async () => {
        if (p.selector && !p.observationId) return new Locator(context, p.selector).pinch(p.scale, { durationMs: p.durationMs });
        return input("pinch", { ...p, ...(p.selector && p.observationId ? { selector: await nativeTarget(p.selector, p.observationId) } : {}) });
      }),
      key: (key) => input("key", { key }),
      observe: (options = {}) => ownOperation(() => sendOperation("observe", { projection: options.projection ?? "combined" }, options.signal)),
      read: (request, options = {}) => ownOperation(async () => {
        const result = await sendOperation<NativeReadResult>("native.read", request, options.signal ?? r.signal);
        if (typeof result.readId !== "string" || !result.readId || result.property !== request.property || typeof result.available !== "boolean")
          throw new SelectorError("NATIVE_READ_RESULT_INVALID");
        return result;
      }),
      keyboardVisible: async () => {
        const result = await context.ui.read({ property: "keyboardVisible" });
        if (!result.available || typeof result.value !== "boolean") throw new Error("KEYBOARD_STATE_UNAVAILABLE");
        return result.value;
      },
      wait: (selector, timeoutMs = 10000) => op("wait", { selector, timeoutMs }),
      resolve: params => op<AttemptResolveResult>("resolve", params),
      getByRole: (role, options = {}) => new Locator(context, { role, ...(options.name === undefined ? {} : { label: textMatch(options.name, options) }) }),
      getByLabel: (value, options) => new Locator(context, { label: textMatch(value, options) }),
      getByTestId: id => new Locator(context, { id }),
      getByPlaceholder: (value, options) => new Locator(context, { placeholder: textMatch(value, options) }),
      getByText: (value, options) => new Locator(context, { text: textMatch(value, options) }),
      locator: (selector, obligationId) => new Locator(context, selector, obligationId),
    },
    net: {
      proxy: () => op<NetworkProxyEndpoint>("net.proxy", {}),
      flows: (query = {}) => op<NetworkFlowsReadResult>("net.flows", query),
      fields: (query) => op<NetworkFieldsReadResult>("net.fields", query),
      expectHit: (id, opts) =>
        op("check.network", {
          obligationId: id,
          rule: opts.rule,
          timeoutMs: duration(opts.within ?? "10s"),
          sourceStrength: opts.sourceStrength ?? "route-only",
        }),
    },
    backend: {
      post: (path, body) => op("backend", { method: "POST", path, body }),
      get: (path) => op("backend", { method: "GET", path }),
      delete: (path) => op("backend", { method: "DELETE", path }),
    },
    row: reg.row,
    testInfo: {
      attach: (name, attachment) => {
        if (!name || !attachment.contentType) throw new Error("ATTACHMENT_IDENTITY_REQUIRED");
        if (typeof attachment.body === "string")
          return op("artifact.attach", { name, contentType: attachment.contentType, text: attachment.body });
        const evidence = screenshotEvidence.get(attachment.body);
        if (!evidence || evidence.hash !== hash(attachment.body) || attachment.contentType !== "image/png")
          throw new Error("ATTACHMENT_REQUIRES_ORIGINAL_SCREENSHOT_EVIDENCE");
        return op("artifact.attach", { name, contentType: attachment.contentType, evidenceId: evidence.evidenceId, bounds: evidence.bounds });
      },
    },
    signal: r.signal,
    use: <T>(f: Fixture<T>) => ownOperation(async () => {
      if (cleaning) throw new Error("FIXTURE_USE_DURING_CLEANUP");
      const path = setupPath.getStore() ?? [];
      if (path.includes(f.name)) throw new Error("FIXTURE_DEPENDENCY_CYCLE");
      const parent = path.at(-1);
      if (parent) {
        const seen = new Set<string>();
        const reachesParent = (name: string): boolean => {
          if (name === parent) return true;
          if (seen.has(name)) return false;
          seen.add(name);
          return [...(fixtures.get(name)?.dependencies ?? [])].some(reachesParent);
        };
        if (reachesParent(f.name)) throw new Error("FIXTURE_DEPENDENCY_CYCLE");
        fixtures.get(parent)!.dependencies.add(f.name);
      }
      let registered = fixtures.get(f.name);
      if (registered && registered.identity !== f) throw new Error("FIXTURE_IDENTITY_CONFLICT");
      if (!registered) {
        let resolveReady!: (v: T) => void,
          rejectReady!: (e: unknown) => void,
          release!: () => void,
          used = false;
        const ready = new Promise<T>((resolve, reject) => {
          resolveReady = resolve;
          rejectReady = reject;
        });
        const hold = new Promise<void>((resolve) => (release = resolve));
        const entry = {
          identity: f as Fixture<unknown>, ready, release,
          opened: false, finished: Promise.resolve(), dependencies: new Set<string>(),
        };
        fixtures.set(f.name, entry);
        order.push(f.name);
        entry.finished = Promise.resolve()
          .then(async () => {
            await op("fixture.open", { name: f.name });
            entry.opened = true;
            await setupPath.run([...path, f.name], () => f.setup(context, async (value) => {
              if (used) throw new Error("Fixture use called twice");
              used = true;
              resolveReady(value);
              await hold;
            }));
          })
          .then(() => {
            if (!used) rejectReady(new Error("Fixture returned without use"));
          })
          .catch((e) => {
            rejectReady(e);
            throw e;
          });
        entry.finished.catch(() => {});
        registered = entry;
      }
      return (await registered.ready) as T;
    }),
  };
  context.agent = new Agent(context, ownOperation);
  current = context;
  r.context = context;
  return {
    context,
    cleanup: async () => {
      cleaning = true;
      const failures: string[] = [];
      const dependenciesFirst: string[] = [];
      const visited = new Set<string>();
      const visit = (name: string) => {
        if (visited.has(name)) return;
        visited.add(name);
        for (const dependency of fixtures.get(name)!.dependencies) {
          if (fixtures.has(dependency)) visit(dependency);
        }
        dependenciesFirst.push(name);
      };
      for (const name of order) visit(name);
      for (const [index, name] of dependenciesFirst.reverse().entries()) {
        const f = fixtures.get(name)!;
        f.release();
        let status: OperationParams<"fixture.close">["status"] = "closed";
        try {
          await f.finished;
        } catch {
          status = "unresolved";
        }
        if (f.opened) {
          try { await op("fixture.close", { name, status }); }
          catch { status = "unresolved"; }
        }
        if (status !== "closed") {
          failures.push(name);
          r.execution?.failures.push({ stage: "fixture", index, code: "FIXTURE_CLEANUP_UNRESOLVED" });
        }
      }
      current = undefined;
      r.context = undefined;
      if (failures.length)
        throw new Error("FIXTURE_CLEANUP_UNRESOLVED");
    },
  };
}

// One selected registration owns one process and one fixture pool. Hooks never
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
    index: execution.index, code: authorFailureCode(error),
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
        execution.failures.push({ stage: "operation", index, code: authorFailureCode(error, true) });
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
    catch (error) { execution.failures.push({ stage, index, code: authorFailureCode(error) }); }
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
        execution.failures.push({ stage: "fixture", index: 0, code: authorFailureCode(error) });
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
interface FlowDoc {
  case: string;
  requires: TestOptions["requires"];
  inputs?: Record<string, string>;
  reset?: TestOptions["reset"];
  recovery?: TestOptions["recovery"];
  platforms?: string[];
  runtimeKinds?: Array<"physical" | "simulator">;
  network?: TestOptions["network"];
  steps: Array<string | Record<string, unknown>>;
  setup?: Array<string | Record<string, unknown>>;
  cleanup?: Array<string | Record<string, unknown>>;
}
function flowKey(value: unknown): NativeInputParams<"key">["key"] {
  switch (value) {
    case "Enter": case "Backspace": case "Escape": case "Back": case "Home": return value;
    default: throw new Error("Unsupported Flow key");
  }
}
function flowSwipe(value: Record<string, unknown>): NativeInputParams<"swipe"> {
  if (Object.keys(value).some(key => !["from", "to", "durationMs"].includes(key)) ||
      !Array.isArray(value.from) || !Array.isArray(value.to) || value.from.length !== 2 || value.to.length !== 2 ||
      [...value.from, ...value.to].some(n => typeof n !== "number" || !Number.isFinite(n) || n < 0 || n > 8191))
    throw new Error("Flow gesture requires two finite points");
  const durationMs = value.durationMs;
  if (durationMs !== undefined && (typeof durationMs !== "number" || !Number.isInteger(durationMs) || durationMs < 100 || durationMs > 3000))
    throw new Error("Flow gesture duration invalid");
  return { from: value.from, to: value.to, ...(typeof durationMs === "number" ? { durationMs } : {}) };
}
function validateFlowCondition(value: unknown, acceptSelector: (selector: unknown) => void): void {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("Invalid Flow condition");
  const condition = value as Record<string, unknown>;
  if (Object.keys(condition).some(key => !["selector", "condition", "expected"].includes(key)) ||
      !["visible", "text", "checked"].includes(String(condition.condition)) ||
      (condition.condition === "text" ? typeof condition.expected !== "string" : typeof condition.expected !== "boolean")) throw new Error("Invalid Flow condition");
  acceptSelector(condition.selector);
}
function validateFlowWebSelector(value: unknown): asserts value is WebSelector {
  if (!value || typeof value !== "object" || Array.isArray(value) || Object.keys(value).some(key => key !== "steps")) throw new Error("Invalid Flow DOM selector");
  const steps = (value as WebSelector).steps;
  if (!Array.isArray(steps) || !steps.length || steps.length > 16) throw new Error("Invalid Flow DOM selector");
  for (const step of steps) {
    if (!step || typeof step !== "object" || Object.keys(step).some(key => !["kind", "value", "name", "exact", "includeHidden", "index"].includes(key)) ||
        !["css", "testId", "text", "role", "label", "nth"].includes(step.kind) ||
        (step.kind === "nth" ? !Number.isInteger(step.index) || step.index! < 0 || step.index! > 999 : typeof step.value !== "string" || !step.value || step.value.length > 4096) ||
        (step.exact !== undefined && typeof step.exact !== "boolean") || (step.includeHidden !== undefined && typeof step.includeHidden !== "boolean") ||
        (step.name !== undefined && (typeof step.name !== "string" || step.name.length > 4096))) throw new Error("Invalid Flow DOM selector");
  }
}
function validateFlowWebCondition(value: unknown): void {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("Invalid Flow DOM condition");
  const condition = value as Record<string, unknown>;
  if (Object.keys(condition).some(key => !["selector", "matcher", "expected"].includes(key)) ||
      !["visible", "text", "value", "enabled", "editable", "checked"].includes(String(condition.matcher)) ||
      (["text", "value"].includes(String(condition.matcher)) ? typeof condition.expected !== "string" : typeof condition.expected !== "boolean")) throw new Error("Invalid Flow DOM condition");
  validateFlowWebSelector(condition.selector);
}
function validateFlowWebScope(value: unknown): asserts value is GoalWebScope {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("Invalid Flow DOM scope");
  const scope = value as GoalWebScope;
  if (Object.keys(scope).some(key => !["url", "rootPath", "until", "debugPort"].includes(key)) || typeof scope.url !== "string" || !scope.url || scope.url.length > 16384 ||
      (scope.debugPort !== undefined && (!Number.isInteger(scope.debugPort) || scope.debugPort < 1025 || scope.debugPort > 65535)) ||
      (scope.rootPath !== undefined && (!Array.isArray(scope.rootPath) || scope.rootPath.length > 16 || scope.rootPath.some(root => !root || typeof root !== "object" ||
        Object.keys(root).some(key => !["kind", "selector", "expectedUrl"].includes(key)) || !["frame", "shadow"].includes(root.kind) ||
        typeof root.selector !== "string" || !root.selector || root.selector.length > 4096 || root.kind === "frame" && (typeof root.expectedUrl !== "string" || !root.expectedUrl))))) throw new Error("Invalid Flow DOM scope");
  if (scope.until !== undefined) { if (!Array.isArray(scope.until)) throw new Error("Invalid Flow DOM conditions"); for (const condition of scope.until) validateFlowWebCondition(condition); }
}

export function parseFlow(source: string): FlowDoc {
  const selectors: Selector[] = [];
  const acceptSelector = (value: unknown): void => {
    validateSelectorShape(value);
    selectors.push(value);
  };
  const doc = YAML.parseDocument(source, { uniqueKeys: true });
  if (doc.errors.length) throw new Error(doc.errors[0].message);
  const value = doc.toJS({ maxAliasCount: 0 }) as FlowDoc;
  if (
    !value ||
    typeof value.case !== "string" ||
    !Array.isArray(value.steps) ||
    value.steps.length > 1000 ||
    !value.requires
  )
    throw new Error("Invalid Flow definition");
  for (const k of Object.keys(value))
    if (
      ![
        "case",
        "requires",
        "inputs",
        "steps",
        "setup",
        "cleanup",
        "reset",
        "recovery",
        "platforms",
        "runtimeKinds",
        "network",
      ].includes(k)
    )
      throw new Error("Unknown Flow field: " + k);
  if (value.setup !== undefined && !Array.isArray(value.setup) || value.cleanup !== undefined && !Array.isArray(value.cleanup))
    throw new Error("Flow setup and cleanup must be step arrays");
  for (const step of [...(value.setup ?? []), ...value.steps, ...(value.cleanup ?? [])]) {
    if (typeof step === "string") {
      if (step !== "launch" && step !== "terminate")
        throw new Error("Unknown Flow operation: " + step);
      continue;
    }
    if (!step || Object.keys(step).length !== 1)
      throw new Error("Invalid Flow step");
    const [kind, raw] = Object.entries(step)[0];
    if (kind === "key") {
      flowKey(raw);
      continue;
    }
    if (!raw || typeof raw !== "object" || Array.isArray(raw))
      throw new Error("Flow operation object required");
    const v = raw as Record<string, unknown>;
    switch (kind) {
      case "tap":
      case "wait":
        acceptSelector(v);
        break;
      case "act": {
        if (Object.keys(v).some(key => !["goal", "inputs", "until", "allowVision", "decisionSource", "web"].includes(key)) || typeof v.goal !== "string" || !v.goal.trim() ||
            (v.allowVision !== undefined && typeof v.allowVision !== "boolean") ||
            (v.decisionSource !== undefined && !["model", "host"].includes(String(v.decisionSource)))) throw new Error("Invalid Flow goal");
        if (v.inputs !== undefined && (!v.inputs || typeof v.inputs !== "object" || Array.isArray(v.inputs) ||
            Object.values(v.inputs).some(input => !input || typeof input !== "object" || Object.keys(input).some(key => !["text", "valueFrom", "replace"].includes(key)) ||
              (typeof input.text === "string" ? input.valueFrom !== undefined : typeof input.valueFrom !== "string" || !input.valueFrom || input.text !== undefined) || typeof input.replace !== "boolean"))) throw new Error("Invalid Flow goal input");
        if (v.until !== undefined) {
          if (!Array.isArray(v.until)) throw new Error("Invalid Flow goal conditions");
          for (const condition of v.until) { validateFlowCondition(condition, acceptSelector); }
        }
        if (v.web !== undefined) validateFlowWebScope(v.web);
        break;
      }
      case "web": {
        if (Object.keys(v).some(key => !["scope", "selector", "action", "valueFrom"].includes(key)) || !["click", "fill", "scroll"].includes(String(v.action)) ||
            (v.action === "fill" ? typeof v.valueFrom !== "string" || !v.valueFrom : v.valueFrom !== undefined)) throw new Error("Invalid Flow DOM action");
        validateFlowWebScope(v.scope); validateFlowWebSelector(v.selector);
        if (v.scope.until !== undefined) throw new Error("Flow DOM action scope cannot contain checks");
        break;
      }
      case "until":
        validateFlowCondition(v, acceptSelector);
        break;
      case "scroll":
        if (Object.keys(v).some(key => !["selector", "direction"].includes(key)) || !["up", "down", "left", "right"].includes(String(v.direction))) throw new Error("Invalid Flow container scroll");
        acceptSelector(v.selector);
        break;
      case "scrollIntoView":
        if (Object.keys(v).some(key => !["selector", "direction"].includes(key)) ||
            (v.direction !== undefined && !["up", "down", "left", "right"].includes(String(v.direction)))) throw new Error("Invalid Flow target scroll");
        acceptSelector(v.selector);
        break;
      case "type": {
        const permitted = [
          "id",
          "selector",
          "value",
          "text",
          "valueFrom",
          "replace",
        ];
        if (Object.keys(v).some((key) => !permitted.includes(key)))
          throw new Error("Unknown Flow type field");
        acceptSelector(v.selector ?? { id: v.id });
        if (v.replace !== undefined && typeof v.replace !== "boolean")
          throw new Error("Flow type replace must be a boolean");
        if (
          ["value", "text", "valueFrom"].filter(
            (key) => v[key] !== undefined,
          ).length !== 1
        )
          throw new Error("Declare exactly one Flow type value source");
        break;
      }
      case "check": {
        if (typeof v.id !== "string" || !(v.id in value.requires))
          throw new Error("Flow check must reference a declared obligation");
        const obligation = value.requires[v.id];
        const source = typeof obligation === "string" ? obligation : obligation.source;
        const ui = v.ui as Record<string, unknown> | undefined;
        const web = v.web as Record<string, unknown> | undefined;
        const network = v.network as Record<string, unknown> | undefined;
        if ([ui, web, network].filter(Boolean).length !== 1) throw new Error("Flow check requires exactly one matcher");
        if (ui) {
          if (source !== "ui") throw new Error("Flow UI matcher requires a frozen UI obligation");
          acceptSelector(ui.selector ?? { id: ui.id });
          if (Object.keys(ui).some(key => !["id", "selector", "text", "visible", "checked"].includes(key)) ||
              ["text", "visible", "checked"].filter(key => ui[key] !== undefined).length > 1 ||
              (ui.visible !== undefined && typeof ui.visible !== "boolean") || (ui.checked !== undefined && typeof ui.checked !== "boolean")) throw new Error("Flow UI matcher invalid");
          if (ui.text !== undefined) {
            const text = ui.text as Record<string, unknown>;
            if (!text || Object.keys(text).length !== 1 || !Object.keys(text).every((key) => key === "equals" || key === "equalsFrom"))
              throw new Error("Flow text matcher invalid");
          }
        } else if (web) {
          if (source !== "ui" || Object.keys(web).some(key => !["scope", "selector", "matcher", "expected"].includes(key))) throw new Error("Invalid Flow DOM check");
          validateFlowWebScope(web.scope);
          if (web.scope.until !== undefined) throw new Error("Flow DOM check scope cannot contain checks");
          const { scope, ...condition } = web; validateFlowWebCondition(condition);
        } else if (network) {
          if (source !== "network" || typeof network.rule !== "string" || !network.rule)
            throw new Error("Flow network matcher requires a frozen network obligation and rule");
          if (network.within !== undefined && typeof network.within !== "string")
            throw new Error("Flow network matcher within must be a duration");
          if (network.sourceStrength !== undefined && typeof network.sourceStrength !== "string")
            throw new Error("Flow network matcher sourceStrength must be a string");
        } else {
          throw new Error("Flow check requires UI or network matcher");
        }
        break;
      }
      case "swipe":
      case "gesture":
        flowSwipe(v);
        break;
      default:
        throw new Error("Unknown Flow operation: " + kind);
    }
  }
  const collecting = (globalThis as Record<symbol, Runtime | undefined>)[key];
  if (collecting?.mode === "collect") recordFlowSelectors(collecting, source, selectors);
  return value;
}
export async function flow(
  path: string,
  params: Record<string, string> = {},
): Promise<void> {
  await inlineFlow(asset(path).toString(), params);
}
export async function inlineFlow(
  source: string,
  params: Record<string, string> = {},
): Promise<void> {
  const ctx = runtime().context;
  if (!ctx) throw new Error("flow must run inside a test");
  const doc = parseFlow(source);
  await executeFlow(doc, ctx, params);
}
export async function executeFlow(
  doc: FlowDoc,
  ctx: TestContext,
  params: Record<string, string>,
) {
  validateFlowInputs(doc, params);
  const webPages = new Map<string, Promise<WebPage>>();
  let bodyFailure: unknown, bodyFailed = false;
  try {
    await executeFlowSteps(doc.setup ?? [], ctx, params, webPages);
    await executeFlowSteps(doc.steps, ctx, params, webPages);
  } catch (error) { bodyFailure = error; bodyFailed = true; }
  try { await executeFlowSteps(doc.cleanup ?? [], ctx, params, webPages); }
  catch (error) {
    if (bodyFailed) throw new AggregateError([bodyFailure, error], `Flow body: ${String(bodyFailure)}; cleanup: ${String(error)}`);
    throw error;
  }
  if (bodyFailed) throw bodyFailure;
}
async function flowWebPage(scope: GoalWebScope, ctx: TestContext, pages: Map<string, Promise<WebPage>>): Promise<WebPage> {
  const key = JSON.stringify([scope.url, scope.rootPath ?? [], scope.debugPort]);
  let page = pages.get(key);
  if (!page) {
    page = (async () => {
      let current = await ctx.web.page({ url: scope.url, ...(scope.debugPort === undefined ? {} : { debugPort: scope.debugPort }) });
      for (const root of scope.rootPath ?? []) current = root.kind === "frame" ? await current.frame(root.selector, root.expectedUrl!) : await current.shadow(root.selector);
      return current;
    })();
    pages.set(key, page);
  }
  return page;
}
async function executeFlowSteps(steps: FlowDoc["steps"], ctx: TestContext, params: Record<string,string>, webPages: Map<string, Promise<WebPage>>) {
  for (const step of steps) {
    if (ctx.signal.aborted) throw new Error("CANCELLED");
    if (step === "launch") {
      webPages.clear();
      await ctx.app.launch();
      continue;
    }
    if (step === "terminate") {
      webPages.clear();
      await ctx.app.terminate();
      continue;
    }
    if (!step || typeof step !== "object" || Object.keys(step).length !== 1)
      throw new Error("Invalid Flow step");
    const [kind, raw] = Object.entries(step)[0];
    const v = raw as Record<string, unknown>;
    switch (kind) {
      case "tap":
        await ctx.ui.locator(v as Selector).click();
        break;
      case "act": {
        const goal = v.goal as string;
        const inputs: NonNullable<GoalSpec["inputs"]> = {};
        for (const [name, raw] of Object.entries((v.inputs ?? {}) as Record<string, { text?: string; valueFrom?: string; replace: boolean }>)) {
          const text = raw.valueFrom === undefined ? raw.text : params[raw.valueFrom];
          if (typeof text !== "string") throw new Error("Missing frozen Flow goal input");
          inputs[name] = { text, replace: raw.replace };
        }
        await ctx.agent.act(goal, { inputs, ...(v.until === undefined ? {} : { until: v.until as GoalSpec["until"] }),
          ...(v.allowVision === undefined ? {} : { allowVision: v.allowVision as boolean }),
          ...(v.decisionSource === undefined ? {} : { decisionSource: v.decisionSource as GoalSpec["decisionSource"] }),
          ...(v.web === undefined ? {} : { web: v.web as GoalWebScope }) });
        break;
      }
      case "web": {
        const page = await flowWebPage(v.scope as GoalWebScope, ctx, webPages);
        const text = v.action === "fill" ? params[String(v.valueFrom)] : undefined;
        if (v.action === "fill" && typeof text !== "string") throw new Error("Missing frozen Flow DOM input");
        await page.mutate(`web.${v.action}` as "web.click" | "web.fill" | "web.scroll", v.selector as WebSelector, text);
        break;
      }
      case "until":
        await op("wait", v as unknown as NativeWaitRequest);
        break;
      case "scroll": {
        await ctx.ui.locator(v.selector as Selector).scroll(v.direction as "up" | "down" | "left" | "right");
        break;
      }
      case "scrollIntoView": {
        await ctx.ui.locator(v.selector as Selector).scrollIntoViewIfNeeded(v.direction === undefined ? {} : { direction: v.direction as "up" | "down" | "left" | "right" });
        break;
      }
      case "type": {
        const { id, selector, value, text, valueFrom, replace, ...rest } = v;
        if (Object.keys(rest).length)
          throw new Error("Unknown type step field");
        const content = valueFrom
          ? params[String(valueFrom)]
          : String(value ?? text ?? "");
        if (content === undefined)
          throw new Error("Missing frozen Flow input");
        await ctx.ui.locator((selector ?? { id: String(id) }) as Selector).type(content, { replace: replace === undefined ? true : replace as boolean });
        break;
      }
      case "wait":
        await ctx.ui.wait(v as Selector);
        break;
      case "check": {
        const ui = v.ui as Record<string, unknown> | undefined;
        if (ui) {
          const text = ui.text as Record<string, string> | undefined;
          const target = (ui.selector ?? { id: String(ui.id) }) as Selector;
          if (text) {
            const expected = text.equalsFrom ? params[text.equalsFrom] : text.equals;
            if (expected === undefined) throw new Error("Missing Flow expected value");
            await expect.ui(String(v.id), target).toHaveText(expected);
          } else if (typeof ui.checked === "boolean") {
            await op("check.ui", { obligationId: String(v.id), selector: target, matcher: "checked", expected: ui.checked, timeoutMs: 10000 });
          } else if (ui.visible === false) {
            await op("check.ui", { obligationId: String(v.id), selector: target, matcher: "visible", expected: false, timeoutMs: 10000 });
          } else await expect.ui(String(v.id), target).toBeVisible();
        } else if (v.web) {
          const web = v.web as Record<string, unknown>;
          const page = await flowWebPage(web.scope as GoalWebScope, ctx, webPages);
          await page.assertion(web.selector as WebSelector, String(v.id), web.matcher as OperationParams<"check.web">["matcher"], web.expected, false);
        } else {
          const network = v.network as Record<string, string>;
          await ctx.net.expectHit(String(v.id), { rule: network.rule, within: network.within, sourceStrength: network.sourceStrength });
        }
        break;
      }
      case "key":
        await ctx.ui.key(flowKey(raw));
        break;
      case "swipe":
      case "gesture":
        await ctx.ui.swipe(flowSwipe(v));
        break;
      default:
        throw new Error("Unknown Flow operation: " + kind);
    }
  }
}
function validateFlowInputs(doc: FlowDoc, params: Record<string, string>) {
  if (!params || typeof params !== "object" || Array.isArray(params) ||
      Object.values(params).some((value) => typeof value !== "string"))
    throw new Error("Flow inputs must be string values");
  for (const [key, type] of Object.entries(doc.inputs ?? {})) {
    if (type !== "string" || typeof params[key] !== "string")
      throw new Error("Missing or invalid Flow input: " + key);
  }
}
export function flowToTS(source: string, params: Record<string, string> = {}): string {
  const d = parseFlow(source);
  validateFlowInputs(d, params);
  return `import { test, inlineFlow, parseFlow } from '@vilox/test';\n\nconst source = ${JSON.stringify(source)};\nconst values = JSON.parse(${JSON.stringify(JSON.stringify(params))}) as Record<string, string>;\n// Collection validates the same embedded Flow that the attempt executes.\nparseFlow(source);\n\ntest(${JSON.stringify(d.case)}, ${JSON.stringify(flowOptions(d), null, 2)}, async () => {\n  await inlineFlow(source, values);\n});\n`;
}

export function flowOptions(doc: FlowDoc): TestOptions {
  return {
    requires: doc.requires,
    ...(doc.reset ? { reset: doc.reset } : {}),
    ...(doc.recovery ? { recovery: doc.recovery } : {}),
    ...(doc.platforms ? { platforms: doc.platforms } : {}),
    ...(doc.runtimeKinds ? { runtimeKinds: doc.runtimeKinds } : {}),
    ...(doc.network ? { network: doc.network } : {}),
  };
}

export function finalizeRegistrations(config: Record<string, unknown>): void {
  // Effective budgets are frozen here for both TS and Flow. Execution never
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
  if (!Number.isSafeInteger(readyBudget) || readyBudget < 1 || readyBudget > 120000)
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
