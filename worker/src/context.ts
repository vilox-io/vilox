import {errorDiagnostics} from "./author-error.js";
import {randomUUID} from "node:crypto";
import {AsyncLocalStorage} from "node:async_hooks";
import {runtime,hash,type Registration} from "./runtime.js";
import {op,ownOperation,sendOperation,OpError} from "./operation.js";
import {Locator,screenshotEvidence,type TextLocatorOptions,type RoleLocatorOptions} from "./locator.js";
import {textMatch,SelectorError,type Selector} from "./selector.js";
import {createWebViews,type WebViews} from "./webview.js";
import {Agent} from "./agent.js";
import {createLockedAI,type LockedAI} from "./ai-lock.js";
import {createAppSDK,type AppSDK} from "./app-sdk.js";
import {duration} from "./duration.js";
import {appIdFor} from "./app-id.js";
import {handleInterruption,type InterruptionRequest,type InterruptionResult} from "./interruption.js";
import type {NativeInputArgs,NativeInputParams,OperationParams} from "./operation-contract.js";
import type {AttemptBackendParams,AttemptResolveParams,AttemptResolveResult,NetworkProxyEndpoint,AttemptNetFlowsParams,AttemptNetFieldsParams,NetworkFlowsReadResult,NetworkFieldsReadResult,NativeInput,NativeReadRequest,NativeReadResult,Observation} from "./generated/protocol.js";
import {createNetworkScope,type NetworkMockHandle,type NetworkRecordingHandle,type NetworkRequestExpectation,type NetworkDecodedFlowResult} from "./network.js";
import type {NetworkRequestMatch,NetworkRule,NetworkCapturedRequest,AttemptNetCaptureParams,AttemptNetRecordStartParams,AttemptNetDecodeParams} from "./generated/protocol.js";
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
export type BackendOptions = Pick<AttemptBackendParams, "origin">;
export interface TestContext {
  readonly deviceId: string;
  readonly timeouts: Readonly<{ assertionMs: number; remainingMs: () => number }>;
  web: WebViews;
  agent: Agent;
  app: {
    readonly id: string;
    ai: LockedAI;
    sdk: AppSDK;
    launch: (options?: NativeInputParams<"launch">) => Promise<SettledNativeInput>;
    terminate: (options?: NativeInputParams<"terminate">) => Promise<SettledNativeInput>;
    background: (durationMs?: number) => Promise<SettledNativeInput>;
  } & Pick<TestContext["ui"], "locator" | "getByRole" | "getByLabel" | "getByTestId" | "getByPlaceholder" | "getByText">;
  ui: {
    tap: (s: Selector, options?: { observationId?: string }) => Promise<unknown>;
    tapPoint: (p: { x: number; y: number; observationId: string }) => Promise<SettledNativeInput>;
    type: (s: Selector, text: string, options?: { replace?: boolean; observationId?: string }) => Promise<unknown>;
    swipe: (p: NativeInputParams<"swipe">) => Promise<unknown>;
    drag: (p: NativeInputParams<"drag">) => Promise<unknown>;
    pinch: (p: NativeInputParams<"pinch">) => Promise<unknown>;
    key: (key: NativeInputParams<"key">["key"]) => Promise<unknown>;
    observe: (options?: { projection?: Observation["projection"]; signal?: AbortSignal }) => Promise<unknown>;
    read: (request: NativeReadRequest, options?: { signal?: AbortSignal }) => Promise<NativeReadResult>;
    keyboardVisible: () => Promise<boolean>;
    wait: (s: Selector, timeoutMs?: number) => Promise<unknown>;
    handleInterruption: (request: InterruptionRequest) => Promise<InterruptionResult>;
    resolve: (params: AttemptResolveParams) => Promise<AttemptResolveResult>;
    getByRole: (role: string, options?: RoleLocatorOptions) => Locator;
    getByLabel: (value: string | RegExp, options?: TextLocatorOptions) => Locator;
    getByTestId: (id: string) => Locator;
    getByPlaceholder: (value: string | RegExp, options?: TextLocatorOptions) => Locator;
    getByText: (value: string | RegExp, options?: TextLocatorOptions) => Locator;
    locator: (s: Selector, obligationId?: string) => Locator;
  };
  net: {
    uniqueId: () => string;
    mock: (rules: NetworkRule[]) => Promise<NetworkMockHandle>;
    request: (match: NetworkRequestMatch, obligationId?: string) => NetworkRequestExpectation;
    observe: ReturnType<typeof createNetworkScope>["observe"];
    capture: (match: NetworkRequestMatch, options?: Omit<AttemptNetCaptureParams, "match"> & { signal?: AbortSignal }) => Promise<NetworkCapturedRequest>;
    decode: (flowId: string, decoder: Omit<AttemptNetDecodeParams,"flowId">, options?: {signal?: AbortSignal}) => Promise<NetworkDecodedFlowResult>;
    record: (options?: AttemptNetRecordStartParams) => Promise<NetworkRecordingHandle>;
    replay: (assetPath: string) => Promise<NetworkMockHandle>;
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
      options?: BackendOptions,
    ) => Promise<T>;
    get: <T = Record<string, unknown>>(path: string, options?: BackendOptions) => Promise<T>;
    delete: (path: string, options?: BackendOptions) => Promise<unknown>;
  };
  row?: Record<string, string>;
  testInfo: { attach: (name: string, attachment: { body: string | Uint8Array; contentType: OperationParams<"artifact.attach">["contentType"] }) => Promise<unknown> };
  signal: AbortSignal;
  use: <T>(f: Fixture<T>) => Promise<T>;
}
export type SettledNativeInput = NativeInput & { settlement: "settled_ok" };

export async function makeContext(
  reg: Registration,
): Promise<{ context: TestContext; cleanup: () => Promise<void> }> {
  const r = runtime();
  if (r.mode !== "attempt" || typeof r.deviceId !== "string" || !r.deviceId.trim())
    throw new Error("ATTEMPT_DEVICE_ID_REQUIRED");
  const deviceId = r.deviceId;
  const assertion = ((r.projectConfig?.run as { timeouts?: { assertion?: string } } | undefined)?.timeouts?.assertion);
  if (typeof assertion !== "string") throw new Error("FROZEN_ASSERTION_BUDGET_REQUIRED");
  const assertionMs = duration(assertion);
  const remainingMs = () => {
    const remaining = Math.floor(r.deadline - performance.now());
    if (remaining < 1) throw new OpError("TEST_TIMEOUT", { notAdmitted: true });
    return remaining;
  };
  const fixtures = new Map<
    string,
    { identity: Fixture<unknown>; ready: Promise<unknown>; release: () => void; finished: Promise<void>; opened: boolean; dependencies: Set<string> }
  >();
  const order: string[] = [];
  const setupPath = new AsyncLocalStorage<readonly string[]>();
  let cleaning = false;
  const network = createNetworkScope();
  const input = async (...[operation, params]: NativeInputArgs): Promise<SettledNativeInput> => {
    const result = await ownOperation(() => sendOperation<NativeInput>(operation, {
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
    return result as SettledNativeInput;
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
  const locators: Pick<TestContext["ui"], "locator" | "getByRole" | "getByLabel" | "getByTestId" | "getByPlaceholder" | "getByText"> = {
    getByRole: (role, options = {}) => new Locator(context, { role, ...(options.name === undefined ? {} : { label: textMatch(options.name, options) }) }),
    getByLabel: (value, options) => new Locator(context, { label: textMatch(value, options) }),
    getByTestId: id => new Locator(context, { id }),
    getByPlaceholder: (value, options) => new Locator(context, { placeholder: textMatch(value, options) }),
    getByText: (value, options) => new Locator(context, { text: textMatch(value, options) }),
    locator: (selector, obligationId) => new Locator(context, selector, obligationId),
  };
  const context: TestContext = {
    deviceId,
    timeouts: Object.freeze({ assertionMs, remainingMs }),
    agent: undefined as unknown as Agent,
    web: createWebViews(op, input, { run: ownOperation, signal: r.signal, deadline: r.deadline }, assertionMs),
    app: {
      id: appIdFor((r.projectConfig?.workspaceSnapshot as {apps?:Record<string,string>} | undefined)?.apps, r.platform, r.runtimeKind),
      ai: undefined as unknown as LockedAI,
      sdk:createAppSDK(),
      ...locators,
      launch: (options = {}) => input("launch", options),
      terminate: (options = {}) => input("terminate", options),
      background: (durationMs = 1000) => input("background", { durationMs }),
    },
    ui: {
      tap: (selector, options = {}) => ownOperation(async () => { if (!options.observationId) return new Locator(context, selector).click(); return input("tap", { selector: await nativeTarget(selector, options.observationId), ...options }); }),
      tapPoint: ({ x, y, observationId }) => {
        if (!Number.isFinite(x) || !Number.isFinite(y) || !observationId)
          throw new SelectorError("OBSERVED_POINT_REQUIRED");
        return input("tap", { x, y, observationId });
      },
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
      wait: (selector, timeoutMs = assertionMs) => op("wait", { selector, timeoutMs }),
      handleInterruption: request => handleInterruption(context,request),
      resolve: params => op<AttemptResolveResult>("resolve", params),
      ...locators,
    },
    net: {
      uniqueId: () => randomUUID(),
      mock: network.mock, request: network.request, capture: network.capture, observe: network.observe,
      decode: network.decode, record: network.record, replay: network.replay,
      proxy: () => op<NetworkProxyEndpoint>("net.proxy", {}),
      flows: (query = {}) => op<NetworkFlowsReadResult>("net.flows", query),
      fields: (query) => op<NetworkFieldsReadResult>("net.fields", query),
      expectHit: (id, opts) =>
        op("check.network", {
          obligationId: id,
          rule: opts.rule,
          timeoutMs: duration(opts.within ?? `${assertionMs}ms`),
          sourceStrength: opts.sourceStrength ?? "route-only",
        }),
    },
    backend: {
      post: (path, body, options = {}) => op("backend", { method: "POST", path, body, ...options }),
      get: (path, options = {}) => op("backend", { method: "GET", path, ...options }),
      delete: (path, options = {}) => op("backend", { method: "DELETE", path, ...options }),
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
  Object.defineProperty(context, "deviceId", { value: deviceId, writable: false, configurable: false });
  context.agent = new Agent(context, ownOperation);
  context.app.ai = createLockedAI(context);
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
        let status: OperationParams<"fixture.close">["status"] = "ok";
        let cause: unknown;
        try {
          await f.finished;
        } catch (error) {
          cause = error;
          status = "failed";
        }
        if (f.opened) {
          try { await op("fixture.close", { name, status }); }
          catch (error) { cause ??= error; status = "failed"; }
        }
        if (status !== "ok") {
          failures.push(name);
          r.execution?.failures.push({ stage: "fixture", index, code: "FIXTURE_CLEANUP_UNRESOLVED", ...errorDiagnostics(cause) });
        }
      }
      try { await network.cleanup(); }
      catch (error) {
        r.execution?.failures.push({stage: "fixture", index: dependenciesFirst.length, code: "NETWORK_CLEANUP_UNRESOLVED", ...errorDiagnostics(error)});
        failures.push("network");
      }
      r.context = undefined;
      if (failures.length)
        throw new OpError("FIXTURE_CLEANUP_UNRESOLVED",{});
    },
  };
}
