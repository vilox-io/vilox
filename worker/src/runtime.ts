import type {TestContext} from "./context.js";
import type {Device,NetworkEnvironment} from "./generated/protocol.js";
/** Lifecycle registration supplied by the one author execution owner. */
export type AuthorOperationRunner = <T>(action: () => Promise<T>) => Promise<T>;
export interface AuthorOperationLifecycle {
  readonly run: AuthorOperationRunner;
  readonly signal: AbortSignal;
  readonly deadline: number;
}
export interface TestOptions {
  appId?: string;
  /** Stable across file moves and title changes. Unique within the workspace. */
  id?: string;
  /** Author-facing description only. It is never used to validate a run. */
  requires?: Record<string, unknown>;
  reset?: Record<string, string>;
  platforms?: string[];
  runtimeKinds?: Array<"physical" | "simulator">;
  network?: {
    /** Allow a batch of local UI tests to run without the workspace proxy. */
    proxyOptional?: boolean;
    scope?: string;
    environment?: NetworkEnvironment;
    vars?:
      | Record<string, unknown>
      | ((row: Record<string, string>) => Record<string, unknown>);
  };
  timeoutMs?: number;
}
export interface Registration {
  id: string;
  title: string;
  file: string;
  options: TestOptions;
  row?: Record<string, string>;
  fn: (ctx: TestContext) => Promise<void>;
  hooks?: AuthorHook[];
}
export interface AuthorHook {
  stage: "beforeEach" | "afterEach";
  file: string;
  fn: (ctx: TestContext) => void | Promise<void>;
}
export type {AuthorFailure} from "./generated/protocol.js";
import type {AuthorFailure} from "./generated/protocol.js";
export interface AuthorExecution {
  phase: AuthorFailure["stage"] | "closed";
  index: number;
  operation: number;
  pending: Set<Promise<unknown>>;
  rejectedOperations: Array<{ job: { readonly observed: boolean }; index: number; error: unknown }>;
  failures: AuthorFailure[];
}
interface RuntimeState {
  root: string;
  tests: Registration[];
  currentFile: string;
  socket?: string;
  workspaceId?: string;
  attemptId?: string;
  signal: AbortSignal;
  rpcCount?: number;
  inputRefs?: Set<string>;
  context?: TestContext;
  projectConfig?: Record<string, unknown>;
  dialogRecovery?: (operation: string, send: () => Promise<unknown>) => Promise<unknown>;
  hooks?: AuthorHook[];
  registrationsClosed?: boolean;
  execution?: AuthorExecution;
}
export type Runtime = RuntimeState & (
  { mode: "collect"; deviceId?: never; platform?: never } |
  { mode: "attempt"; deviceId: string; platform: Device["platform"]; runtimeKind: "physical" | "simulator"; deadline: number }
);
export function isDevicePlatform(value: unknown): value is Device["platform"] {
  return value === "android" || value === "ios" || value === "harmony";
}
export function isDeviceRuntimeKind(value: unknown): value is "physical" | "simulator" {
  return value === "physical" || value === "simulator";
}
const runtimeKey = Symbol.for("dev.vilox.author.runtime");
export function runtime(): Runtime {
  const r = (globalThis as Record<symbol, Runtime>)[runtimeKey];
  if (!r)
    throw new Error(
      "Use vilox collect/run; author modules do not execute tests standalone",
    );
  return r;
}
export function installRuntime(r: Runtime) {
  (globalThis as Record<symbol, Runtime>)[runtimeKey] = r;
}
