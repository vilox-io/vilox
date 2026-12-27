import {errorDiagnostics} from "./author-error.js";
import {AsyncLocalStorage} from "node:async_hooks";
import {runtime,type Registration} from "./runtime.js";
import {op,opInput,opWithSignal,ownOperation,OpError} from "./operation.js";
import {Locator,captureScreenshot,screenshotEvidence,type ScreenshotEvidence,type TextLocatorOptions,type RoleLocatorOptions} from "./locator.js";
import {textMatch,SelectorError,type Selector} from "./selector.js";
import {buildLayoutSnapshot,type LayoutSnapshotDocument,type LayoutSnapshotOptions} from "./layout-snapshot.js";
import {createWebViews,type WebViews} from "./webview.js";
import {Agent} from "./agent.js";
import {duration} from "./duration.js";
import {appIdFor} from "./app-id.js";
import {autoDismissOperation,handleInterruption,type InterruptionRequest,type InterruptionResult} from "./interruption.js";
import type {NativeInputArgs,NativeInputParams,OperationParams} from "./operation-contract.js";
import type {AttemptBackendParams,AttemptResolveParams,AttemptResolveResult,NetworkProxyEndpoint,AttemptNetFlowsParams,AttemptNetFieldsParams,NetworkFlowsReadResult,NetworkFieldsReadResult,NativeInput,NativeReadRequest,NativeReadResult,Observation,NetworkRequestMatch,NetworkCapturedRequest,AttemptNetCaptureParams,AttemptNetRecordStartParams} from "./generated/protocol.js";
import {createNetworkScope,type NetworkMockHandle,type NetworkRecordingHandle,type NetworkRequestExpectation} from "./network.js";
import {createResourceData,type ResourceData} from "./resource.js";
import {matchTemplate,type TemplateMatchOptions,type TemplateMatchResult} from "./template.js";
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
export interface ImageLocateOptions extends Omit<TemplateMatchOptions, "region"> {
  screenshot?: Uint8Array;
  region?: { x: number; y: number; width: number; height: number };
}
export interface ImageLocateResult extends TemplateMatchResult {
  evidenceId?: string;
  /** The original full-screen capture, when its pixels match the input viewport. */
  observationId?: string;
  screenshotSize: { width: number; height: number };
}
export interface ScreenshotFrame {
  observationId: string;
  evidenceId: string;
  width: number;
  height: number;
}
export interface GroundingBox { x1: number; y1: number; x2: number; y2: number }
export interface GroundingRequest {
  query: string;
  region?: GroundingBox;
  maxResults?: number;
  signal?: AbortSignal;
}
export interface GroundingMatch {
  label: string;
  normalized: GroundingBox;
  pixels: GroundingBox;
  point: { x: number; y: number };
}
export interface GroundingResult {
  evidenceRef: string;
  image: { width: number; height: number };
  matches: GroundingMatch[];
}
export interface TestContext {
  readonly deviceId: string;
  readonly timeouts: Readonly<{ assertionMs: number; remainingMs: () => number }>;
  web: WebViews;
  agent: Agent;
  plugin: {
    call: (pluginId: string, action: string, input?: Record<string, unknown>) => Promise<unknown>;
  };
  app: {
    readonly id: string;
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
    observe: (options?: { projection?: Observation["projection"]; signal?: AbortSignal }) => Promise<Observation>;
    layoutSnapshot: (options?: LayoutSnapshotOptions) => Promise<LayoutSnapshotDocument>;
    screenshot: () => Promise<Buffer>;
    /** Resolve the device frame of an unmodified full-screen capture, without taking another screenshot. */
    screenshotFrame: (image: Buffer) => ScreenshotFrame;
    locateImage: (
      template: Uint8Array,
      options?: ImageLocateOptions,
    ) => Promise<ImageLocateResult>;
    ground: (screenshot: Buffer, request: GroundingRequest) => Promise<GroundingResult>;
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
    mock: ReturnType<typeof createNetworkScope>["mock"];
    request: (match: NetworkRequestMatch, obligationId?: string) => NetworkRequestExpectation;
    expectHit: ReturnType<typeof createNetworkScope>["expectHit"];
    observe: ReturnType<typeof createNetworkScope>["observe"];
    capture: (match: NetworkRequestMatch, options?: Omit<AttemptNetCaptureParams, "match"> & { signal?: AbortSignal }) => Promise<NetworkCapturedRequest>;
    decode: ReturnType<typeof createNetworkScope>["decode"];
    record: (options?: AttemptNetRecordStartParams) => Promise<NetworkRecordingHandle>;
    replay: (assetPath: string) => Promise<NetworkMockHandle>;
    proxy: () => Promise<NetworkProxyEndpoint>;
    flows: (query?: AttemptNetFlowsParams) => Promise<NetworkFlowsReadResult>;
    fields: (query: AttemptNetFieldsParams) => Promise<NetworkFieldsReadResult>;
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
  data: ResourceData;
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
  if (typeof assertion !== "string") throw new Error("ASSERTION_BUDGET_REQUIRED");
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
  const input = async (...args: NativeInputArgs): Promise<SettledNativeInput> => {
    const result = await opInput(...args);
    if (result.settlement !== "settled_ok") {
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
    plugin: {
      call: (pluginId, action, input) => op("plugin.call", { pluginId, action, ...(input === undefined ? {} : { input }) }),
    },
    app: {
      id: appIdFor((r.projectConfig?.workspaceSnapshot as {apps?:Record<string,string>} | undefined)?.apps, r.platform, r.runtimeKind),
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
      observe: (options = {}) => opWithSignal("observe", { projection: options.projection ?? "combined" }, options.signal),
      layoutSnapshot: async (options?: LayoutSnapshotOptions) => {
        const observation = await opWithSignal<Observation>("observe", { projection: "tree" });
        return buildLayoutSnapshot(observation, options);
      },
      screenshot: () => captureScreenshot(),
      screenshotFrame: image => {
        const evidence = screenshotEvidence(image);
        if (!evidence) throw new SelectorError("SCREENSHOT_FRAME_REQUIRED");
        const frame = deviceFrame(evidence, readPngSize(image));
        if (!frame) throw new SelectorError("SCREENSHOT_FRAME_REQUIRED");
        return frame;
      },
      locateImage: async (template, options = {}) => {
        const source = options.screenshot ?? await context.ui.screenshot();
        const screenshot = Buffer.isBuffer(source) ? source : Buffer.from(source);
        const matchOptions: TemplateMatchOptions = {
          ...(options.threshold === undefined ? {} : { threshold: options.threshold }),
          ...(options.region === undefined ? {} : { region: options.region }),
          ...(options.scale === undefined ? {} : { scale: options.scale }),
          ...(options.scales === undefined ? {} : { scales: options.scales }),
          ...(options.nmsThreshold === undefined ? {} : { nmsThreshold: options.nmsThreshold }),
          ...(options.maxMatches === undefined ? {} : { maxMatches: options.maxMatches }),
        };
        const matched = matchTemplate(screenshot, Buffer.from(template), matchOptions);
        const frame = screenshotEvidence(source);
        const size = readPngSize(screenshot);
        const result: ImageLocateResult = { ...matched, screenshotSize: size };
        if (frame) {
          result.evidenceId = frame.evidenceId;
          const capture = deviceFrame(frame, size);
          if (capture) result.observationId = capture.observationId;
        }
        return result;
      },
      ground: async (screenshot, request) => {
        const evidence = screenshotEvidence(screenshot);
        if (!evidence) throw new SelectorError("GROUNDING_SCREENSHOT_REQUIRED");
        const query = request.query.trim();
        if (!query || query.length > 2000) throw new SelectorError("GROUNDING_PARAMETERS_INVALID");
        if (request.maxResults !== undefined
          && (!Number.isSafeInteger(request.maxResults) || request.maxResults < 1 || request.maxResults > 8)) {
          throw new SelectorError("GROUNDING_PARAMETERS_INVALID");
        }
        const result = await opWithSignal<GroundingResult>("vision.ground", {
          evidenceId: evidence.evidenceId,
          query,
          ...(request.region === undefined ? {} : { region: request.region }),
          ...(request.maxResults === undefined ? {} : { maxResults: request.maxResults }),
        }, request.signal);
        if (!result || result.evidenceRef !== evidence.evidenceId || !Array.isArray(result.matches)
          || !result.image || !Number.isFinite(result.image.width) || !Number.isFinite(result.image.height)) {
          throw new SelectorError("GROUNDING_RESULT_INVALID");
        }
        return result;
      },
      read: (request, options = {}) => ownOperation(async () => {
        const result = await opWithSignal<NativeReadResult>("native.read", request, options.signal ?? r.signal);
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
      mock: network.mock, request: network.request, capture: network.capture, observe: network.observe,
      expectHit: network.expectHit,
      decode: network.decode, record: network.record, replay: network.replay,
      proxy: () => op<NetworkProxyEndpoint>("net.proxy", {}),
      flows: (query = {}) => op<NetworkFlowsReadResult>("net.flows", query),
      fields: (query) => op<NetworkFieldsReadResult>("net.fields", query),
    },
    backend: {
      post: (path, body, options = {}) => op("backend", { method: "POST", path, body, ...options }),
      get: (path, options = {}) => op("backend", { method: "GET", path, ...options }),
      delete: (path, options = {}) => op("backend", { method: "DELETE", path, ...options }),
    },
    data: createResourceData(),
    row: reg.row,
    testInfo: {
      attach: (name, attachment) => {
        if (!name || !attachment.contentType) throw new Error("ATTACHMENT_IDENTITY_REQUIRED");
        if (typeof attachment.body === "string")
          return op("artifact.attach", { name, contentType: attachment.contentType, text: attachment.body });
        const evidence = screenshotEvidence(attachment.body);
        if (!evidence || attachment.contentType !== "image/png")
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
  r.dialogRecovery = (operation, send) => autoDismissOperation(context,operation,send);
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

function deviceFrame(
  frame: ScreenshotEvidence,
  size: { width: number; height: number },
): ScreenshotFrame | undefined {
  if (typeof frame.observationId !== "string" || !frame.observationId ||
      !Array.isArray(frame.physicalSize) || frame.physicalSize.length !== 2 ||
      frame.physicalSize[0] !== size.width || frame.physicalSize[1] !== size.height ||
      frame.bounds[0] !== 0 || frame.bounds[1] !== 0 ||
      frame.bounds[2] !== size.width || frame.bounds[3] !== size.height) return undefined;
  return { observationId: frame.observationId, evidenceId: frame.evidenceId, ...size };
}

function readPngSize(bytes: Buffer): { width: number; height: number } {
  if (bytes.length < 24) throw new Error("PNG_SIGNATURE_INVALID");
  return { width: bytes.readUInt32BE(16), height: bytes.readUInt32BE(20) };
}
