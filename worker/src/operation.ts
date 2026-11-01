import {AILockError} from "./ai-lock.js";
import {DefinitionMismatchError} from "./author-error.js";
import {UnsafeJSONInteger} from "./json.js";
import http from "node:http";
import type {DebugCheckpointReply} from "./generated/protocol.js";
import {INPUT_OPERATIONS} from "./generated/protocol.js";
import type {OperationArgs} from "./operation-contract.js";
import {runtime} from "./runtime.js";
import {parseJSON} from "./json.js";
import {SelectorError} from "./selector.js";
import {CollectError} from "./collect.js";
import {AgentWaitError} from "./agent.js";
import {WebWaitError,WebOperationError} from "./webview.js";
export class OpError extends Error {
  constructor(
    public code: string,
    public details: unknown,
    message = code,
  ) {
    super(message === code ? code : `${code}: ${message}`);
    this.name = "OpError";
  }
}
const failureCodes = new Set([
  "DEFINITION_MISMATCH", "OBSERVATION_CONNECTION_INTERRUPTED", "NATIVE_TRANSPORT_FAILED", "OPERATION_FAILED", "NATIVE_EXECUTION_INTERRUPTED", "INPUT_FENCED",
  "CANCELLED", "FIXTURE_CLEANUP_UNRESOLVED", "UNSAFE_JSON_INTEGER", "ATTEMPT_LIFECYCLE_CLOSED",
]);
export function authorFailureCode(error: unknown, operation = false): string {
  if (error instanceof Error) {
    if (error.name === "AbortError") return "CANCELLED";
    if (error instanceof AILockError || error instanceof SelectorError || error instanceof CollectError) return error.code;
    if (error instanceof AgentWaitError || error instanceof WebWaitError || error instanceof WebOperationError) return error.code;
    if (error instanceof UnsafeJSONInteger) return "UNSAFE_JSON_INTEGER";
    if (error instanceof DefinitionMismatchError) return "DEFINITION_MISMATCH";
    if (error instanceof OpError) {
      const code = (error as OpError).code;
      return failureCodes.has(code) || /^[A-Z][A-Z0-9_]{1,79}$/.test(code) ? code : "OPERATION_FAILED";
    }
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
export function ownOperation<T>(action: () => Promise<T>): Promise<T> {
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
export async function sendOperation<T>(
  operation: string,
  params: object,
  readSignal?: AbortSignal,
): Promise<T> {
  const r = runtime();
  if (r.mode !== "attempt" || !r.token || !r.socket || !r.attemptId)
    throw new Error("Collection has no device/network authority");
  const nativeInput = (INPUT_OPERATIONS as readonly string[]).includes(operation) ||
    operation === "agent.act" || operation === "agent.targetInput" ||
    operation === "native.action" || operation === "native.scroll" || operation === "native.collect" || operation === "app.sdk.call";
  // Cancelling a read closes only this HTTP request. Dispatched native input
  // must still await its actual settlement, regardless of a caller's budget.
  if (readSignal && operation !== "observe" && operation !== "native.read" && operation !== "net.request" && operation !== "net.capture" && operation !== "net.decode" && operation !== "net.record.stop" && operation !== "net.observe" && operation !== "debug.checkpoint") throw new Error("READ_CANCELLATION_REQUIRES_READ_OPERATION");
  if (readSignal?.aborted) throw readSignal.reason;
  if (nativeInput) {
    if (r.fenced) throw new OpError("INPUT_FENCED", { notAdmitted: true });
    if (r.signal.aborted) throw new OpError("CANCELLED", { notAdmitted: true });
  }
  // The checkpoint and actual dispatch must describe the same JSON value even
  // if author code mutates an options/body object while paused for a human.
  const wireParams: object = JSON.parse(JSON.stringify(params));
  if (r.debug && operation !== "debug.checkpoint" && ["beforeEach","body"].includes(r.execution?.phase ?? "")) {
    const checkpoint = await sendOperation<DebugCheckpointReply>("debug.checkpoint", {operation,params:wireParams}, readSignal ?? r.signal).catch(error => {
      if (r.signal.aborted) throw new OpError("CANCELLED",{notAdmitted:true});
      if (readSignal?.aborted) throw readSignal.reason;
      throw error;
    });
    if (!checkpoint?.checkpointId || checkpoint.allowed !== true || !["step","continue"].includes(checkpoint.mode))
      throw new OpError("DEBUG_CHECKPOINT_RESULT_INVALID",checkpoint);
    if (r.signal.aborted) throw new OpError("CANCELLED",{notAdmitted:true});
    if (readSignal?.aborted) throw readSignal.reason;
    if (nativeInput && r.fenced) throw new OpError("INPUT_FENCED",{notAdmitted:true});
  }
  const payload = JSON.stringify({
    method: "attempt.op",
    workspaceId: r.workspaceId,
    params: { attemptId: r.attemptId, operation, params:wireParams },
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
            const result = parseJSON(Buffer.concat(chunks).toString()) as { error?: { code: string; data: unknown; message?: string }; result?: unknown };
            if (!response.complete || response.statusCode !== 200 || !result || typeof result !== "object" || Array.isArray(result) ||
                (Object.hasOwn(result, "error") === Object.hasOwn(result, "result")))
              throw new Error("ENGINE_RESPONSE_INVALID");
            if (result.error) {
              if (typeof result.error.code !== "string" || !result.error.code) throw new Error("ENGINE_RESPONSE_INVALID");
              if (
                ["NATIVE_EXECUTION_INTERRUPTED", "INPUT_FENCED", "APP_SDK_UNCONFIRMED"].includes(result.error.code)
              )
                r.fenced = true;
              complete = true;
              rej(new OpError(result.error.code, result.error.data, result.error.message));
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
