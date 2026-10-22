import { INPUT_OPERATIONS } from "./generated/protocol.js";
import { createHash, randomUUID } from "node:crypto";
import { AsyncLocalStorage } from "node:async_hooks";
import { readFileSync, realpathSync } from "node:fs";
import { resolve, relative, sep } from "node:path";
import http from "node:http";
import YAML from "yaml";
import { parseJSON } from "./json.js";
import { Agent, AgentWaitError } from "./agent.js";
import { Screen, ScreenTextError } from "./screen.js";
import { waitForActionability, waitForStableObservation, ActionabilityError, type ActionabilityObservation, type ActionabilityTarget } from "./actionability.js";
import { collectPages, CollectError, type CollectOptions, type CollectResult, type CollectPage, type CollectValue } from "./collect.js";
export { CollectError } from "./collect.js";
export type { CollectOptions, CollectResult, CollectField, CollectAttribute, CollectedRow } from "./collect.js";
import { immutableSelector, textMatch, descendant, resolveNodes, capturePaths, validateSelectorShape, recordFlowSelectors, SelectorError, type Selector } from "./selector.js";
export { SelectorError } from "./selector.js";
export type { Selector, TextMatch } from "./selector.js";
import type { AttemptResolveParams, AttemptResolveResult, NetworkProxyEndpoint } from "./generated/protocol.js";
import type { OperationArgs, OperationParams, NativeInputArgs, NativeInputParams } from "./operation-contract.js";
import { createWebViews, WebLocator, WebWaitError, WebOperationError, webAssertion, type WebViews, type WebLocatorAssertion } from "./webview.js";
export { WebPage, WebLocator } from "./webview.js";
export type { WebViews, WebLocatorAssertion } from "./webview.js";
export { Agent, VisualTarget, VisualTargetError } from "./agent.js";
export type { AgentActOptions, AgentObservation, VisualLocateOptions, VisualTargetResult } from "./agent.js";
export { Screen, ScreenTextLocator, ScreenTextError } from "./screen.js";
export type { ScreenTextConfig, ScreenTextLine, ScreenTextReadResult, ScreenTextOptions, ScreenTextMatchOptions, ScreenTextMatch } from "./screen.js";
export type { NetworkRule } from "./generated/protocol.js";
export * from "./engine-port.js";
export * from "./planning.js";
export * from "./replay.js";
export * from "./reporting.js";
export const VERSION = "0.0.1";
export type Source = "ui" | "network" | "visual" | "backend" | "value";
export interface SecretRef {
  readonly $secret: string;
}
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
  "DEFINITION_MISMATCH", "OPERATION_FAILED", "INPUT_UNCERTAIN", "INPUT_FENCED",
  "CANCELLED", "FIXTURE_CLEANUP_UNRESOLVED", "UNSAFE_JSON_INTEGER", "ATTEMPT_LIFECYCLE_CLOSED",
]);
function authorFailureCode(error: unknown, operation = false): string {
  if (error instanceof Error) {
    if (error.name === "AbortError") return "CANCELLED";
    if (error instanceof ActionabilityError) return error.code;
    if (error instanceof ScreenTextError || error instanceof SelectorError || error instanceof CollectError) return error.code;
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
    operation === "agent.act" || operation === "agent.targetInput";
  // Cancelling a read closes only this HTTP request. Dispatched native input
  // must still await its actual settlement, regardless of a caller's budget.
  if (readSignal && operation !== "observe") throw new Error("READ_CANCELLATION_REQUIRES_OBSERVE");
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
      if (nativeInput) r.fenced = true;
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
                ["INPUT_UNCERTAIN", "INPUT_FENCED"].includes(result.error.code)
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
    req.setTimeout(120000, () =>
      req.destroy(
        new Error(
          "Host op response timed out; native input MUST NOT be retried",
        ),
      ),
    );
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
    const results = await resolveNodes(context.ui.resolve, observation, missing, signal);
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
    return ownOperation(async () => { const observation = await this.context.ui.observe() as LocatorObservation; return (await resolveCapture(this.context, observation, [this.selector]))[0].length; });
  }
  private async readNode(): Promise<UITreeNode | undefined> {
    const observation = await this.context.ui.observe() as LocatorObservation;
    const nodes = (await resolveCapture(this.context, observation, [this.selector]))[0];
    if (nodes.length > 1) throw new SelectorError("LOCATOR_AMBIGUOUS");
    return nodes[0];
  }
  async textContent(): Promise<string | undefined> { return ownOperation(async () => { const node = await this.readNode(); return !unavailable(node, "text") && typeof node?.text === "string" ? node.text : undefined; }); }
  async isEnabled(): Promise<boolean | undefined> { return ownOperation(async () => { const node = await this.readNode(); return !unavailable(node, "enabled") && typeof node?.enabled === "boolean" ? node.enabled : undefined; }); }
  async isFocused(): Promise<boolean | undefined> { return ownOperation(async () => { const node = await this.readNode(); return !unavailable(node, "focused") && typeof node?.focused === "boolean" ? node.focused : undefined; }); }
  async isChecked(): Promise<boolean | undefined> { return ownOperation(async () => { const node = await this.readNode(); return !unavailable(node, "checked") && typeof node?.checked === "boolean" ? node.checked : undefined; }); }
  async inputValue(): Promise<string> {
    return ownOperation(async () => {
      const node = await this.readNode();
      if (node?.sensitive === true) throw new SelectorError("INPUT_VALUE_PROTECTED");
      if (!node || unavailable(node, "text") || node.sensitive !== false || typeof node.text !== "string") throw new SelectorError("INPUT_VALUE_UNAVAILABLE");
      return node.text;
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
    return ownOperation(async () => { const node = await this.readNode(); if (!node || !validBounds(node.bounds)) return;
      return { x: node.bounds[0], y: node.bounds[1], width: node.bounds[2] - node.bounds[0], height: node.bounds[3] - node.bounds[1] }; });
  }
  async click(): Promise<unknown> {
    return ownOperation(async () => { const observation = await this.actionable(); const node = await this.resolveOne(observation);
      return this.context.ui.tap({ nodeId: node.nodeId }, { observationId: observation.obsId }); });
  }
  async fill(text: string | SecretRef): Promise<unknown> { return this.type(text, { replace: true }); }
  async type(text: string | SecretRef, options: { replace?: boolean } = {}): Promise<unknown> {
    return ownOperation(async () => { const observation = await this.actionable(); const node = await this.resolveOne(observation);
      return this.context.ui.type({ nodeId: node.nodeId }, text, { replace: options.replace ?? false, observationId: observation.obsId }); });
  }
  private async resolveOne(observation: LocatorObservation): Promise<UITreeNode & { nodeId: string }> {
    const nodes = (await resolveCapture(this.context, observation, [this.selector]))[0];
    if (nodes.length !== 1) throw new SelectorError(nodes.length ? "LOCATOR_AMBIGUOUS" : "LOCATOR_UNAVAILABLE");
    return nodes[0] as UITreeNode & { nodeId: string };
  }
  private actionable(timeoutMs = this.context.timeouts.actionabilityMs, targets: readonly Locator[] = [this]): Promise<LocatorObservation> {
    return waitForActionability({ observe: async signal => await this.context.ui.observe({ signal }) as LocatorObservation,
      isCaptureChanged: error => error instanceof OpError && error.code === "OBSERVATION_CAPTURE_CHANGED",
      resolve: async observation => (await resolveCapture(this.context, observation, targets.map(target => target.selector))).map(nodes => {
        if (nodes.length > 1) throw new SelectorError("LOCATOR_AMBIGUOUS");
        return nodes[0] as ActionabilityTarget | undefined;
      }), targetCount: targets.length, signal: this.context.signal, timeoutMs });
  }
  async clear(): Promise<unknown> { return this.fill(""); }
  private async setChecked(checked: boolean): Promise<void> {
    const observation = await this.actionable(), node = await this.resolveOne(observation);
    if (unavailable(node, "checked") || typeof node.checked !== "boolean") throw new SelectorError("CHECKED_STATE_UNAVAILABLE");
    if (node.checked === checked) return;
    await this.context.ui.tap({ nodeId: node.nodeId }, { observationId: observation.obsId });
    const after = await this.isChecked();
    if (after === undefined) throw new SelectorError("CHECKED_STATE_UNAVAILABLE");
    if (after !== checked) throw new SelectorError("CHECKED_STATE_MISMATCH");
  }
  async check(): Promise<void> { return ownOperation(() => this.setChecked(true)); }
  async uncheck(): Promise<void> { return ownOperation(() => this.setChecked(false)); }
  private async center(observation: LocatorObservation): Promise<number[]> {
    const node = await this.resolveOne(observation), size = observation.viewport?.physicalSize;
    const path = capturePaths(observation).get(node.nodeId)!;
    if (!size || size.length !== 2 || !nodeVisible(path, [0, 0, size[0], size[1]])) throw new SelectorError("LOCATOR_CAPTURE_GEOMETRY_REQUIRED");
    let box = [0, 0, size[0], size[1]];
    for (const parent of path) if (validBounds(parent.bounds)) box = intersectBounds(box, parent.bounds);
    return [(box[0] + box[2]) / 2, (box[1] + box[3]) / 2];
  }
  async dragTo(target: Locator, options: { timeoutMs?: number; durationMs?: number } = {}): Promise<unknown> {
    return ownOperation(async () => {
      if (target.context !== this.context) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
      const durationMs = options.durationMs ?? 800;
      if (!Number.isInteger(durationMs) || durationMs < 100 || durationMs > 3000) throw new SelectorError("DRAG_DURATION_INVALID");
      const observation = await this.actionable(options.timeoutMs ?? this.context.timeouts.actionabilityMs, [this, target]);
      return this.context.ui.drag({ from: await this.center(observation), to: await target.center(observation), durationMs, observationId: observation.obsId });
    });
  }
  async pinch(scale: number, options: { timeoutMs?: number; durationMs?: number } = {}): Promise<unknown> {
    return ownOperation(async () => {
      const durationMs = options.durationMs ?? 800;
      if (!Number.isFinite(scale) || scale < 0.2 || scale > 5) throw new SelectorError("PINCH_SCALE_INVALID");
      if (!Number.isInteger(durationMs) || durationMs < 100 || durationMs > 2000) throw new SelectorError("PINCH_DURATION_INVALID");
      const observation = await this.actionable(options.timeoutMs ?? this.context.timeouts.actionabilityMs), target = await this.resolveOne(observation);
      return this.context.ui.pinch({ selector: { nodeId: target.nodeId }, scale, durationMs, observationId: observation.obsId });
    });
  }
  async waitFor(timeoutMs = 10000): Promise<unknown> { return this.context.ui.wait(this.selector, timeoutMs); }
  async scrollIntoViewIfNeeded(options: { direction?: "up" | "down" | "left" | "right"; container?: Locator; maxSwipes?: number; timeoutMs?: number } = {}): Promise<void> {
    return ownOperation(async () => {
      const maxSwipes = options.maxSwipes ?? 12, timeoutMs = options.timeoutMs ?? 30000;
      if (!Number.isInteger(maxSwipes) || maxSwipes < 0 || maxSwipes > 30 || !Number.isFinite(timeoutMs) || timeoutMs < 1 || timeoutMs > 120000) throw new SelectorError("LOCATOR_SCROLL_BUDGET_INVALID");
      const direction = options.direction ?? "up";
      if (!["up", "down", "left", "right"].includes(direction)) throw new SelectorError("LOCATOR_SCROLL_DIRECTION_INVALID");
      if (options.container !== undefined && (!(options.container instanceof Locator) || options.container.context !== this.context)) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
      const scope = scrollScope(this.selector), deadline = performance.now() + timeoutMs;
      for (let swipes = 0; ; swipes++) {
        const remaining = Math.floor(deadline - performance.now());
        if (remaining < 1) throw new ActionabilityError("LOCATOR_SCROLL_TIMEOUT");
        let observation: LocatorObservation;
        try {
          observation = await waitForStableObservation({ observe: async signal => await this.context.ui.observe({ signal }) as LocatorObservation,
            isCaptureChanged: error => error instanceof OpError && error.code === "OBSERVATION_CAPTURE_CHANGED",
            signature: async capture => (await this.scrollCapture(capture, options.container, scope)).signature, signal: this.context.signal, timeoutMs: remaining });
        } catch (error) {
          if (error instanceof ActionabilityError && error.code === "ACTIONABILITY_TIMEOUT") throw new ActionabilityError("LOCATOR_SCROLL_TIMEOUT");
          throw error;
        }
        const state = await this.scrollCapture(observation, options.container, scope);
        if (this.context.signal.aborted) throw new ActionabilityError("ACTIONABILITY_ABORTED");
        if (performance.now() >= deadline || (!state.visible && swipes >= maxSwipes)) throw new ActionabilityError("LOCATOR_SCROLL_TIMEOUT");
        if (state.visible) return;
        await this.context.ui.swipe({ ...swipePoints(state.box, direction), observationId: observation.obsId });
      }
    });
  }
  async collect(request: CollectOptions<Locator>): Promise<CollectResult> {
    const options: CollectOptions<Locator> = { ...request, fields: Object.fromEntries(Object.entries(request.fields ?? {}).map(([name, field]) => [name, { ...field, ...(field.selector ? { selector: immutableSelector(field.selector) } : {}) }])) };
    return ownOperation(async () => {
      for (const locator of [options.container, options.start, options.end]) if (!(locator instanceof Locator) || locator.context !== this.context) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
      const fields = Object.entries(options.fields ?? {});
      const pageFacts = new WeakMap<LocatorObservation, { box: number[]; rows: UITreeNode[]; start: boolean; end: boolean; signature: string | undefined; containerFacts: unknown[] }>();
      const facts = async (observation: LocatorObservation) => {
        const cached = pageFacts.get(observation); if (cached) return cached;
        const [containers, rows, starts, ends] = await resolveCapture(this.context, observation, [options.container.selector,
          descendant(options.container.selector, this.selector), descendant(options.container.selector, options.start.selector), descendant(options.container.selector, options.end.selector)]);
        if (containers.length !== 1) throw new SelectorError("COLLECT_CONTAINER_UNAVAILABLE");
        if (starts.length > 1 || ends.length > 1) throw new SelectorError("COLLECT_BOUNDARY_AMBIGUOUS");
        const paths = capturePaths(observation), surface = containerSurface(observation, containers[0]);
        const visible = (node: UITreeNode) => nodeVisible(paths.get(node.nodeId as string)!, surface.box);
        const value = { ...surface, containerFacts: [containers[0].id, containers[0].class, containers[0].package, containers[0].role, containers[0].label], rows: rows.filter(visible), start: starts.length === 1 && visible(starts[0]), end: ends.length === 1 && visible(ends[0]) };
        pageFacts.set(observation, value); return value;
      };
      return collectPages(options, {
        signal: this.context.signal,
        readPage: async (signal, remainingMs) => {
          const capture = await waitForStableObservation({ observe: async readSignal => await this.context.ui.observe({ signal: readSignal }) as LocatorObservation,
            isCaptureChanged: error => error instanceof OpError && error.code === "OBSERVATION_CAPTURE_CHANGED",
            signature: async observation => (await facts(observation)).signature, signal, timeoutMs: remainingMs });
          const page = await facts(capture);
          const queries: Selector[] = [];
          for (const row of page.rows) for (const [, field] of fields) if (field.selector) queries.push(descendant({ nodeId: row.nodeId as string }, field.selector));
          const fieldMatches = await resolveCapture(this.context, capture, queries, signal);
          let cursor = 0, previousCoordinate: number | undefined;
          const rows = page.rows.map(row => {
            if (!validBounds(row.bounds)) throw new SelectorError("COLLECT_ROW_GEOMETRY_UNAVAILABLE");
            const horizontal = options.direction === "left" || options.direction === "right";
            const coordinate = horizontal ? row.bounds[0] : row.bounds[1];
            if (previousCoordinate !== undefined && coordinate <= previousCoordinate) throw new SelectorError("COLLECT_ROW_ORDER_UNPROVEN");
            previousCoordinate = coordinate;
            const values: Record<string, CollectValue> = {};
            for (const [name, field] of fields) {
              const matching = field.selector ? fieldMatches[cursor++] : [row];
              if (matching.length !== 1) throw new SelectorError("COLLECT_FIELD_UNAVAILABLE");
              const node = matching[0], value = node[field.attribute];
              if ((Array.isArray(node.unavailableFields) && node.unavailableFields.includes(field.attribute)) ||
                  (["text", "label", "placeholder", "hint"].includes(field.attribute) && node.sensitive !== false) ||
                  !["string", "boolean", "number"].includes(typeof value) || (typeof value === "number" && !Number.isFinite(value))) throw new SelectorError("COLLECT_FIELD_UNAVAILABLE");
              values[name] = value as CollectValue;
            }
            const key = values[options.stableKey];
            if (typeof key !== "string" || !key) throw new SelectorError("COLLECT_STABLE_KEY_UNAVAILABLE");
            return { key, values };
          });
          return { observationId: capture.obsId, sequence: BigInt(capture.captureSeq), box: page.box,
            context: JSON.stringify([capture.deviceId, capture.appContext, capture.epoch, capture.providerInstance, capture.studioInstanceId, capture.treeStructure, capture.viewport, page.box, page.containerFacts]),
            start: page.start, end: page.end, rows };
        },
        swipe: (page, direction) => {
          if (this.context.signal.aborted) throw new ActionabilityError("ACTIONABILITY_ABORTED");
          return this.context.ui.swipe({ ...swipePoints(page.box, direction), observationId: page.observationId });
        },
        attach: (name, result) => this.context.testInfo.attach(name, { contentType: "application/json", body: JSON.stringify(result) }),
      });
    });
  }
  private async scrollCapture(observation: LocatorObservation, container: Locator | undefined, inferred: ReturnType<typeof scrollScope>): Promise<{ box: number[]; visible: boolean; signature: string | undefined }> {
    const size = observation.viewport?.physicalSize;
    if (!observation.obsId || !Array.isArray(size) || size.length !== 2 || size.some(n => !Number.isFinite(n) || n < 1)) throw new SelectorError("LOCATOR_CAPTURE_GEOMETRY_REQUIRED");
    const viewport = [0, 0, size[0], size[1]], paths = capturePaths(observation);
    let box = viewport, roots = observation.tree ?? [], ancestors: UITreeNode[] = [];
    const query = container ? descendant(container.selector, this.selector) : this.selector;
    const scopes = container ? [] : scrollScopeLeaves(inferred.scope);
    const [matching, ...explicit] = await resolveCapture(this.context, observation, container ? [query, container.selector] : [query]);
    if (matching.length > 1) throw new SelectorError("LOCATOR_AMBIGUOUS");
    if (!container && matching.length === 1 && nodeVisible(paths.get(matching[0].nodeId as string)!, viewport))
      return { box, visible: true, signature: scrollSurfaceSignature(observation, roots, ancestors) };
    const resolved = container ? explicit : await resolveCapture(this.context, observation, scopes.map(scope => scope.selector));
    const containers = container ? resolved[0] : [];
    if (container) {
      if (containers.length > 1) throw new SelectorError("LOCATOR_SCOPE_AMBIGUOUS");
      if (!containers.length) return { box, visible: false, signature: undefined };
      const path = paths.get(containers[0].nodeId as string)!;
      ancestors = path.slice(0, -1); roots = [containers[0]];
      for (const parent of path) {
        if (!validBounds(parent.bounds)) return { box, visible: false, signature: undefined };
        box = intersectBounds(box, parent.bounds);
      }
      if (!validBounds(box)) return { box, visible: false, signature: undefined };
    }
    const visible = matching.length === 1 && nodeVisible(paths.get(matching[0].nodeId as string)!, box);
    if (!container && !visible) {
      if (inferred.constrained && !inferred.scope) throw new SelectorError("LOCATOR_SCROLL_CONTAINER_AMBIGUOUS");
      const scopeRoots = new Map(scopes.map((scope, index) => [scope, new Set(resolved[index].map(node => node.nodeId))]));
      const inScope = (path: UITreeNode[]): boolean => {
        const within = (scope: ScrollScope): boolean => scope.kind === "ancestor" ? path.some(node => scopeRoots.get(scope)!.has(node.nodeId)) :
          scope.kind === "all" ? scope.scopes.every(within) : scope.scopes.some(within);
        return !inferred.scope || within(inferred.scope);
      };
      // A visible decoration root does not prove a usable scroll surface. An
      // offscreen target must use its actual scrollable ancestor; a virtualized
      // target can use only one unambiguous native scroll surface. Never guess
      // a full-screen swipe through siblings or a launching window.
      const scrollable = (node: UITreeNode) => node.scrollable === true && !unavailable(node, "scrollable");
      let candidates: UITreeNode[];
      if (matching.length && observation.treeStructure === "hierarchical") {
        const path = paths.get(matching[0].nodeId as string)!;
        candidates = path.slice(0, -1).reverse().filter(node => scrollable(node) && inScope(paths.get(node.nodeId as string)!));
      } else candidates = [...paths.values()].filter(inScope)
        .map(path => path.at(-1)!).filter(scrollable);
      const surfaces: { box: number[]; signature: string; path: UITreeNode[] }[] = [];
      for (const node of candidates) {
        const path = paths.get(node.nodeId as string)!;
        let clipped = viewport;
        if (path.some(parent => !validBounds(parent.bounds))) continue;
        for (const parent of path) clipped = intersectBounds(clipped, parent.bounds as number[]);
        if (!validBounds(clipped)) continue;
        const parents = path.slice(0, -1), signature = scrollSurfaceSignature(observation, [node], parents);
        if (signature !== undefined) {
          surfaces.push({ box: clipped, signature, path });
          if (matching.length && observation.treeStructure === "hierarchical") break;
        }
      }
      // A nested scrollable (including a text field) is not an independent pane.
      // Missing targets start at the unique ready outer surface. Only a real
      // hierarchy can prove nesting; flat captures remain ambiguous.
      const ready = new Set(surfaces.map(surface => surface.path.at(-1)!.nodeId));
      const outer = observation.treeStructure === "hierarchical" ? surfaces.filter(surface =>
        !surface.path.slice(0, -1).some(node => ready.has(node.nodeId))) : surfaces;
      if (outer.length > 1) throw new SelectorError("LOCATOR_SCROLL_CONTAINER_AMBIGUOUS");
      const surface = outer[0];
      return { box: surface?.box ?? box, visible: false, signature: surface?.signature };
    }
    return { box, visible, signature: scrollSurfaceSignature(observation, roots, ancestors) };
  }
}
type ScrollScope = { kind: "ancestor"; selector: Selector } | { kind: "all" | "any"; scopes: ScrollScope[] };
function scrollScope(selector: Selector): { scope?: ScrollScope; constrained: boolean } {
  if (!("kind" in selector)) return { constrained: false };
  if (selector.kind === "filter" || selector.kind === "nth") return scrollScope(selector.locator);
  if (selector.kind === "descendant") {
    const inner = scrollScope(selector.locator).scope, ancestor: ScrollScope = { kind: "ancestor", selector: selector.ancestor };
    return { scope: inner ? { kind: "all", scopes: [ancestor, inner] } : ancestor, constrained: true };
  }
  const branches = selector.locators.map(scrollScope), scopes = branches.flatMap(branch => branch.scope ? [branch.scope] : []);
  const constrained = branches.some(branch => branch.constrained);
  // Every conjunction retains its necessary scopes. A union is bounded only
  // when every branch is bounded; otherwise an absent target needs an explicit
  // container. Matching each ancestor remains the Engine's responsibility.
  return { constrained, ...(scopes.length && (selector.kind === "and" || scopes.length === branches.length) ?
    { scope: { kind: selector.kind === "and" ? "all" : "any", scopes } as ScrollScope } : {}) };
}
function scrollScopeLeaves(scope?: ScrollScope): Extract<ScrollScope, { kind: "ancestor" }>[] {
  return !scope ? [] : scope.kind === "ancestor" ? [scope] : scope.scopes.flatMap(scrollScopeLeaves);
}
function swipePoints(box: number[], direction: "up" | "down" | "left" | "right"): { from: number[]; to: number[] } {
  const x = (box[0] + box[2]) / 2, y = (box[1] + box[3]) / 2;
  const left = box[0] + (box[2] - box[0]) * 0.2, right = box[2] - (box[2] - box[0]) * 0.2;
  const top = box[1] + (box[3] - box[1]) * 0.2, bottom = box[3] - (box[3] - box[1]) * 0.2;
  const points = { up: [[x, bottom], [x, top]], down: [[x, top], [x, bottom]], left: [[right, y], [left, y]], right: [[left, y], [right, y]] }[direction];
  return { from: points[0], to: points[1] };
}

type UITreeNode = Record<string, unknown> & { children?: UITreeNode[] };
interface LocatorObservation extends Omit<ActionabilityObservation, "viewport"> {
  tree?: UITreeNode[];
  viewport: ActionabilityObservation["viewport"] & { physicalSize: number[] };
  keyboardVisible?: boolean;
}
function unavailable(node: UITreeNode | undefined, field: string): boolean { return Array.isArray(node?.unavailableFields) && node.unavailableFields.includes(field); }
const screenshotEvidence = new WeakMap<Uint8Array, { evidenceId: string; bounds: number[]; hash: string }>();
function validBounds(value: unknown): value is number[] {
  return Array.isArray(value) && value.length === 4 && value.every(n => typeof n === "number" && Number.isFinite(n)) && value[2] > value[0] && value[3] > value[1];
}
function intersectBounds(a: number[], b: number[]): number[] {
  return [Math.max(a[0], b[0]), Math.max(a[1], b[1]), Math.min(a[2], b[2]), Math.min(a[3], b[3])];
}

function containerSurface(observation: LocatorObservation, container: UITreeNode): { box: number[]; signature: string | undefined } {
  const size = observation.viewport?.physicalSize, path = capturePaths(observation).get(container.nodeId as string);
  if (!size || !path) throw new SelectorError("COLLECT_CONTAINER_UNAVAILABLE");
  let box = [0, 0, size[0], size[1]];
  for (const parent of path) { if (!validBounds(parent.bounds)) throw new SelectorError("COLLECT_CONTAINER_UNAVAILABLE"); box = intersectBounds(box, parent.bounds); }
  if (!validBounds(box)) throw new SelectorError("COLLECT_CONTAINER_UNAVAILABLE");
  return { box, signature: scrollSurfaceSignature(observation, [container], path.slice(0, -1)) };
}
function scrollSurfaceSignature(observation: LocatorObservation, roots: UITreeNode[], ancestors: UITreeNode[]): string | undefined {
  let count = 0;
  const geometry = (node: UITreeNode): unknown[] => {
    const bounds = node.bounds;
    if (++count > 10000 || typeof node.nodeId !== "string" || !node.nodeId || typeof node.enabled !== "boolean" ||
        !Array.isArray(bounds) || bounds.length !== 4 || bounds.some(value => typeof value !== "number" || !Number.isFinite(value)) ||
        bounds[2] < bounds[0] || bounds[3] < bounds[1] || (node.visible !== undefined && typeof node.visible !== "boolean"))
      throw new ActionabilityError("SCROLL_SURFACE_INVALID");
    // Capture-local nodeId and text/value are deliberately excluded. Native
    // visibility, geometry, hierarchy and real structural identifiers remain.
    return [node.id, node.class, node.package, node.enabled, node.visible, [...bounds]];
  };
  const subtree = (node: UITreeNode, depth: number): unknown[] => {
    if (depth > 128 || (node.children !== undefined && !Array.isArray(node.children))) throw new ActionabilityError("SCROLL_SURFACE_INVALID");
    return [geometry(node), (node.children ?? []).map(child => subtree(child, depth + 1))];
  };
  const parents = ancestors.map(geometry), trees = roots.map(node => subtree(node, 0));
  const visibleSurface = (node: UITreeNode, clip: number[]): boolean => {
    if (!node.enabled || !validBounds(node.bounds)) return false;
    clip = intersectBounds(clip, node.bounds);
    return validBounds(clip) && (node.visible === true || (node.children ?? []).some(child => visibleSurface(child, clip)));
  };
  if (typeof observation.keyboardVisible !== "boolean" ||
      ancestors.some(node => !node.enabled || !validBounds(node.bounds))) return;
  let clip = [0, 0, ...observation.viewport.physicalSize];
  for (const parent of ancestors) clip = intersectBounds(clip, parent.bounds as number[]);
  if (!roots.some(node => visibleSurface(node, clip))) return;
  return JSON.stringify([observation.treeStructure, observation.keyboardVisible, parents, trees]);
}
function nodeVisible(path: UITreeNode[], clip: number[]): boolean {
  if (path.at(-1)?.visible !== true) return false;
  for (const node of path) {
    // Native hit visibility belongs to each element. Structural XCTest nodes
    // can be non-hittable while their children are visible; geometry still clips.
    if (!node.enabled || !validBounds(node.bounds)) return false;
    clip = intersectBounds(clip, node.bounds);
  }
  return validBounds(clip);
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
  screen: Screen;
  app: {
    launch: (options?: { arguments?: Record<string, string> }) => Promise<unknown>;
    terminate: () => Promise<unknown>;
    background: (durationMs?: number) => Promise<unknown>;
  };
  ui: {
    tap: (s: Selector, options?: { observationId?: string }) => Promise<unknown>;
    type: (s: Selector, text: string | SecretRef, options?: { replace?: boolean; observationId?: string }) => Promise<unknown>;
    swipe: (p: NativeInputParams<"swipe">) => Promise<unknown>;
    drag: (p: NativeInputParams<"drag">) => Promise<unknown>;
    pinch: (p: NativeInputParams<"pinch">) => Promise<unknown>;
    key: (key: NativeInputParams<"key">["key"]) => Promise<unknown>;
    observe: (options?: { signal?: AbortSignal }) => Promise<unknown>;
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
  secrets: Record<string, SecretRef>;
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
  secrets: Record<string, string>,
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
    screen: new Screen(op, input, ownOperation, r.signal),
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
      observe: (options = {}) => ownOperation(() => sendOperation("observe", {}, options.signal)),
      keyboardVisible: async () => {
        const observation = await op<LocatorObservation>("observe");
        if (typeof observation.keyboardVisible !== "boolean") throw new Error("KEYBOARD_STATE_UNAVAILABLE");
        return observation.keyboardVisible;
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
    secrets: Object.fromEntries(
      Object.entries(secrets).map(([k, v]) => [
        k,
        Object.freeze({ $secret: v }),
      ]),
    ),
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
export async function executeRegistration(reg: Registration, secrets: Record<string, string>): Promise<AuthorFailure[]> {
  const r = runtime();
  if (r.mode !== "attempt" || (r.execution && r.execution.phase !== "closed"))
    throw new Error("ATTEMPT_EXECUTION_ALREADY_ACTIVE");
  const execution: AuthorExecution = { phase: "beforeEach", index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: [] };
  r.execution = execution;
  const { context, cleanup } = await makeContext(reg, secrets);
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
  platforms?: string[];
  runtimeKinds?: Array<"physical" | "simulator">;
  network?: TestOptions["network"];
  steps: Array<string | Record<string, unknown>>;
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
        "reset",
        "platforms",
        "runtimeKinds",
        "network",
      ].includes(k)
    )
      throw new Error("Unknown Flow field: " + k);
  for (const step of value.steps) {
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
      case "type": {
        const permitted = [
          "id",
          "selector",
          "value",
          "text",
          "valueFrom",
          "secret",
          "replace",
        ];
        if (Object.keys(v).some((key) => !permitted.includes(key)))
          throw new Error("Unknown Flow type field");
        acceptSelector(v.selector ?? { id: v.id });
        if (v.replace !== undefined && typeof v.replace !== "boolean")
          throw new Error("Flow type replace must be a boolean");
        if (
          ["value", "text", "valueFrom", "secret"].filter(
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
        const network = v.network as Record<string, unknown> | undefined;
        if (ui) {
          if (source !== "ui") throw new Error("Flow UI matcher requires a frozen UI obligation");
          acceptSelector(ui.selector ?? { id: ui.id });
          if (ui.text !== undefined) {
            const text = ui.text as Record<string, unknown>;
            if (!text || Object.keys(text).length !== 1 || !Object.keys(text).every((key) => key === "equals" || key === "equalsFrom"))
              throw new Error("Flow text matcher invalid");
          }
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
  for (const step of doc.steps) {
    if (ctx.signal.aborted) throw new Error("CANCELLED");
    if (step === "launch") {
      await ctx.app.launch();
      continue;
    }
    if (step === "terminate") {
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
      case "type": {
        const { id, selector, value, text, valueFrom, secret, replace, ...rest } = v;
        if (Object.keys(rest).length)
          throw new Error("Unknown type step field");
        const content = secret
          ? ctx.secrets[String(secret)]
          : valueFrom
            ? params[String(valueFrom)]
            : String(value ?? text ?? "");
        if (content === undefined)
          throw new Error("Missing frozen Flow input or secret");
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
          } else await expect.ui(String(v.id), target).toBeVisible();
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
  return `import { test, inlineFlow, parseFlow } from '@vilox/wright';\n\nconst source = ${JSON.stringify(source)};\nconst values = JSON.parse(${JSON.stringify(JSON.stringify(params))}) as Record<string, string>;\n// Collection validates the same embedded Flow that the attempt executes.\nparseFlow(source);\n\ntest(${JSON.stringify(d.case)}, ${JSON.stringify(flowOptions(d), null, 2)}, async () => {\n  await inlineFlow(source, values);\n});\n`;
}

export function flowOptions(doc: FlowDoc): TestOptions {
  return {
    requires: doc.requires,
    ...(doc.reset ? { reset: doc.reset } : {}),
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
  const declared = (raw ?? {}) as { retry?: { max?: number }; timeouts?: { test?: string; inputSettle?: string; lifecycleSettle?: string; actionability?: string } };
  for (const value of [declared.retry, declared.timeouts])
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
