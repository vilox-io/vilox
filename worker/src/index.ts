import { createHash, randomUUID } from "node:crypto";
import { readFileSync, realpathSync } from "node:fs";
import { resolve, relative, sep } from "node:path";
import http from "node:http";
import YAML from "yaml";
import { Agent } from "./agent.js";
export { Agent } from "./agent.js";
export * from "./engine-port.js";
export * from "./planning.js";
export * from "./replay.js";
export * from "./reporting.js";
export const VERSION = "1.0.0";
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
  hash: string;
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
}
export const test: TestFn = Object.assign(
  (
    title: string,
    options: TestOptions,
    fn: (ctx: TestContext) => Promise<void>,
  ) => register(title, options, fn),
  {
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
export function defineProject<T>(config: T): T {
  return config;
}

/** Public Wright spelling; the project object is still frozen by collection. */
export const defineConfig = defineProject;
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
  }
}
export async function op<T = unknown>(
  operation: string,
  params: Record<string, unknown> = {},
): Promise<T> {
  const r = runtime();
  if (r.mode !== "attempt" || !r.token || !r.socket || !r.attemptId)
    throw new Error("Collection has no device/network authority");
  if (
    ["launch", "terminate", "tap", "type", "swipe", "key", "gesture"].includes(
      operation,
    )
  ) {
    if (r.fenced) throw new OpError("INPUT_FENCED", { notAdmitted: true });
    if (r.signal.aborted) throw new OpError("CANCELLED", { notAdmitted: true });
  }
  const payload = JSON.stringify({
    method: "attempt.op",
    workspaceId: r.workspaceId,
    params: { attemptId: r.attemptId, operation, params },
  });
  return await new Promise<T>((res, rej) => {
    const req = http.request(
      {
        socketPath: r.socket,
        path: "/rpc",
        method: "POST",
        headers: {
          authorization: `Bearer ${r.token}`,
          "content-type": "application/json",
          "content-length": Buffer.byteLength(payload),
        },
      },
      (response) => {
        const chunks: Buffer[] = [];
        let n = 0;
        response.on("data", (b: Buffer) => {
          n += b.length;
          if (n > 16 * 1024 * 1024) {
            req.destroy(new Error("host response exceeds budget"));
            return;
          }
          chunks.push(b);
        });
        response.on("end", () => {
          try {
            const result = JSON.parse(Buffer.concat(chunks).toString());
            if (result.error) {
              if (
                ["INPUT_UNCERTAIN", "INPUT_FENCED"].includes(result.error.code)
              )
                r.fenced = true;
              rej(new OpError(result.error.code, result.error.data));
            } else res(result.result as T);
          } catch (e) {
            rej(e);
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
    req.on("error", rej);
    req.end(payload);
  });
}
export interface Selector {
  id?: string;
  text?: string;
  nodeId?: string;
}

export function locatorId(selector: Selector): string {
  return `locator-${hash(JSON.stringify(selector)).slice(0, 16)}`;
}

export class Locator {
  constructor(
    private readonly context: TestContext,
    readonly selector: Selector,
    readonly obligationId = locatorId(selector),
  ) {}

  async count(): Promise<number> {
    const observation = (await this.context.ui.observe()) as { tree?: unknown };
    return countNodes(observation?.tree, this.selector);
  }

  async textContent(): Promise<string | undefined> {
    const observation = (await this.context.ui.observe()) as { tree?: unknown };
    return firstText(observation?.tree, this.selector);
  }

  async click(): Promise<unknown> {
    return this.context.ui.tap(this.selector);
  }

  async fill(text: string | SecretRef): Promise<unknown> {
    return this.context.ui.type(this.selector, text);
  }

  async waitFor(timeoutMs = 10000): Promise<unknown> {
    return this.context.ui.wait(this.selector, timeoutMs);
  }
}

function selectorMatches(node: Record<string, unknown>, selector: Selector): boolean {
  return Object.entries(selector).every(([key, value]) => node[key] === value);
}

function countNodes(value: unknown, selector: Selector): number {
  if (!Array.isArray(value)) return 0;
  return value.reduce((total, raw) => {
    if (!raw || typeof raw !== "object") return total;
    const node = raw as Record<string, unknown>;
    return total + (selectorMatches(node, selector) ? 1 : 0) + countNodes(node.children, selector);
  }, 0);
}

function firstText(value: unknown, selector: Selector): string | undefined {
  if (!Array.isArray(value)) return undefined;
  for (const raw of value) {
    if (!raw || typeof raw !== "object") continue;
    const node = raw as Record<string, unknown>;
    if (selectorMatches(node, selector) && typeof node.text === "string") return node.text;
    const nested = firstText(node.children, selector);
    if (nested !== undefined) return nested;
  }
  return undefined;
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
  agent: Agent;
  app: { launch: () => Promise<unknown>; terminate: () => Promise<unknown> };
  ui: {
    tap: (s: Selector) => Promise<unknown>;
    type: (s: Selector, text: string | SecretRef) => Promise<unknown>;
    swipe: (p: Record<string, unknown>) => Promise<unknown>;
    key: (key: string) => Promise<unknown>;
    observe: () => Promise<unknown>;
    wait: (s: Selector, timeoutMs?: number) => Promise<unknown>;
    locator: (s: Selector, obligationId?: string) => Locator;
  };
  net: {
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
  signal: AbortSignal;
  use: <T>(f: Fixture<T>) => Promise<T>;
}
let current: TestContext | undefined;
export function expect(value: unknown, obligationId?: string) {
  const result: {
    toEqual: (expected: unknown, id?: string) => Promise<unknown>;
    toBeVisible?: () => Promise<unknown>;
    toHaveText?: (text: string) => Promise<unknown>;
  } = {
    toEqual: (expected: unknown, id = "author-value") =>
      op("check.value", { obligationId: id, actual: value, expected }),
  };
  if (value instanceof Locator) {
    const id = obligationId ?? value.obligationId;
    result.toBeVisible = () => op("check.ui", { obligationId: id, selector: value.selector, matcher: "visible", timeoutMs: 10000 });
    result.toHaveText = (text: string) => op("check.ui", { obligationId: id, selector: value.selector, matcher: "text", expected: text, timeoutMs: 10000 });
  }
  return result;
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
  const fixtures = new Map<
    string,
    { ready: Promise<unknown>; release: () => void; finished: Promise<void> }
  >();
  const order: string[] = [];
  const input = async (operation: string, params: Record<string, unknown>) => {
    const result = await op<{ settlement: string }>(operation, {
      ...params,
      inputId: randomUUID(),
    });
    if (result.settlement !== "settled_ok")
      throw new OpError(
        result.settlement === "rejected_before_effect"
          ? "INPUT_REJECTED"
          : "NATIVE_INPUT_ERROR",
        result,
      );
    return result;
  };

  const context: TestContext = {
    agent: undefined as unknown as Agent,
    app: {
      launch: () => input("launch", {}),
      terminate: () => input("terminate", {}),
    },
    ui: {
      tap: async (selector) => { await op("wait", { selector, timeoutMs: 10000 }); return input("tap", { selector }); },
      type: async (selector, text) => { await op("wait", { selector, timeoutMs: 10000 }); return input("type", { selector, text }); },
      swipe: (p) => input("swipe", p),
      key: (key) => input("key", { key }),
      observe: () => op("observe"),
      wait: (selector, timeoutMs = 10000) =>
        op("wait", { selector, timeoutMs }),
      locator: (selector, obligationId) => new Locator(context, selector, obligationId),
    },
    net: {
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
    signal: r.signal,
    use: async <T>(f: Fixture<T>) => {
      let registered = fixtures.get(f.name);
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
        await op("fixture.open", { name: f.name });
        const finished = Promise.resolve()
          .then(() =>
            f.setup(context, async (value) => {
              if (used) throw new Error("Fixture use called twice");
              used = true;
              resolveReady(value);
              await hold;
            }),
          )
          .then(() => {
            if (!used) rejectReady(new Error("Fixture returned without use"));
          })
          .catch((e) => {
            rejectReady(e);
            throw e;
          });
        finished.catch(() => {});
        registered = { ready, release, finished };
        fixtures.set(f.name, registered);
        order.push(f.name);
      }
      return (await registered.ready) as T;
    },
  };
  context.agent = new Agent(context);
  current = context;
  r.context = context;
  return {
    context,
    cleanup: async () => {
      const failures: string[] = [];
      for (const name of order.reverse()) {
        const f = fixtures.get(name)!;
        f.release();
        try {
          await f.finished;
          await op("fixture.close", { name, status: "closed" });
        } catch {
          failures.push(name);
          await op("fixture.close", { name, status: "unresolved" });
        }
      }
      current = undefined;
      r.context = undefined;
      if (failures.length)
        throw new Error("Fixture cleanup unresolved: " + failures.join(", "));
    },
  };
}
interface FlowDoc {
  case: string;
  requires: TestOptions["requires"];
  inputs?: Record<string, string>;
  reset?: TestOptions["reset"];
  platforms?: string[];
  network?: TestOptions["network"];
  steps: Array<string | Record<string, unknown>>;
}
export function parseFlow(source: string): FlowDoc {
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
      if (typeof raw !== "string") throw new Error("Flow key must be a string");
      continue;
    }
    if (!raw || typeof raw !== "object" || Array.isArray(raw))
      throw new Error("Flow operation object required");
    const v = raw as Record<string, unknown>;
    switch (kind) {
      case "tap":
      case "wait":
        validateSelector(v);
        break;
      case "type": {
        const permitted = [
          "id",
          "selector",
          "value",
          "text",
          "valueFrom",
          "secret",
        ];
        if (Object.keys(v).some((key) => !permitted.includes(key)))
          throw new Error("Unknown Flow type field");
        validateSelector(v.selector ?? { id: v.id });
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
          validateSelector(ui.selector ?? { id: ui.id });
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
        if (
          !Array.isArray(v.from) ||
          !Array.isArray(v.to) ||
          v.from.length !== 2 ||
          v.to.length !== 2 ||
          [...v.from, ...v.to].some(
            (n) => typeof n !== "number" || !Number.isFinite(n) || n < 0,
          )
        )
          throw new Error("Flow gesture requires two finite points");
        break;
      default:
        throw new Error("Unknown Flow operation: " + kind);
    }
  }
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
        const { id, selector, value, text, valueFrom, secret, ...rest } = v;
        if (Object.keys(rest).length)
          throw new Error("Unknown type step field");
        const content = secret
          ? ctx.secrets[String(secret)]
          : valueFrom
            ? params[String(valueFrom)]
            : String(value ?? text ?? "");
        if (content === undefined)
          throw new Error("Missing frozen Flow input or secret");
        await ctx.ui.locator((selector ?? { id: String(id) }) as Selector).fill(content);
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
        await ctx.ui.key(String(raw));
        break;
      case "swipe":
      case "gesture":
        await ctx.ui.swipe(v);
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

function validateSelector(value: unknown): asserts value is Selector {
  if (!value || typeof value !== "object" || Array.isArray(value))
    throw new Error("Flow selector required");
  const v = value as Record<string, unknown>;
  if (
    Object.keys(v).length === 0 ||
    Object.keys(v).some((key) => !["id", "text", "nodeId"].includes(key)) ||
    Object.values(v).some((item) => typeof item !== "string" || !item)
  )
    throw new Error("Flow selector must use explicit id/text/nodeId");
}
export function flowOptions(doc: FlowDoc): TestOptions {
  return {
    requires: doc.requires,
    ...(doc.reset ? { reset: doc.reset } : {}),
    ...(doc.platforms ? { platforms: doc.platforms } : {}),
    ...(doc.network ? { network: doc.network } : {}),
  };
}

export function finalizeRegistrations(config: Record<string, unknown>): void {
  // Effective budgets are frozen here for both TS and Flow. Execution never
  // invents a missing timeout after the definition has already been hashed.
  const raw = config.run;
  if (raw !== undefined && (!raw || typeof raw !== "object" || Array.isArray(raw)))
    throw new Error("INVALID_PROJECT_RUN_POLICY");
  const declared = (raw ?? {}) as { retry?: { max?: number }; timeouts?: { test?: string; inputSettle?: string; lifecycleSettle?: string } };
  for (const value of [declared.retry, declared.timeouts])
    if (value !== undefined && (!value || typeof value !== "object" || Array.isArray(value)))
      throw new Error("INVALID_PROJECT_RUN_POLICY");
  for (const key of ["test", "inputSettle", "lifecycleSettle"] as const) {
    const value = declared.timeouts?.[key];
    if (value !== undefined && (typeof value !== "string" || value.length === 0))
      throw new Error(key === "test" ? "INVALID_TEST_TIMEOUT" : key === "inputSettle" ? "INVALID_INPUT_SETTLEMENT_BUDGET" : "INVALID_LIFECYCLE_SETTLEMENT_BUDGET");
  }
  const projectRun = {
    ...declared,
    retry: { ...declared.retry, max: declared.retry?.max ?? 0 },
    timeouts: { ...declared.timeouts, test: declared.timeouts?.test ?? "3m", inputSettle: declared.timeouts?.inputSettle ?? "20s", lifecycleSettle: declared.timeouts?.lifecycleSettle ?? "3m" },
  };
  config.run = projectRun;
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
  for (const registration of runtime().tests) {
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
    registration.options = options;
    registration.hash = hash(
      JSON.stringify(
        stable({
          title: registration.title,
          options,
          row: registration.row ?? null,
          file: registration.file,
          fn: registration.fn.toString(),
        }),
      ),
    );
  }
}
