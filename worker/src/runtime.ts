import {createHash} from "node:crypto";
import type {TestContext} from "./context.js";
import type {Device,NetworkEnvironment} from "./generated/protocol.js";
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
    environment?: NetworkEnvironment;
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
export interface Asset {
  path: string;
  hash: string;
  base64: string;
}
export interface WorkerRPCSpan {
  sequence: number;
  operation: string;
  requestId: string;
  startNs: number;
  endNs: number;
  durationNs: number;
  roundTripNs: number | null;
  outcome: "success" | "engine_error" | "transport_error" | "cancelled";
  inputRefs: string[];
  omittedInputRefs: number;
}
export interface WorkerRPCTimings {
  origin: bigint;
  started: number;
  finished: number;
  dropped: number;
  records: WorkerRPCSpan[];
}
interface RuntimeState {
  root: string;
  debug?: boolean;
  tests: Registration[];
  assets: Record<string, Asset>;
  currentFile: string;
  socket?: string;
  workspaceId?: string;
  attemptId?: string;
  signal: AbortSignal;
  rpcCount?: number;
  rpcTimings?: WorkerRPCTimings;
  inputRefs?: Set<string>;
  frozen: boolean;
  context?: TestContext;
  projectConfig?: Record<string, unknown>;
  dialogRecovery?: (operation: string, params: object, send: () => Promise<unknown>) => Promise<unknown>;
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
export const runtimeKey = Symbol.for("dev.vilox.author.runtime");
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
export function hash(value: string | Uint8Array) {
  return createHash("sha256").update(value).digest("hex");
}
