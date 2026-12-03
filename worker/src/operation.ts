import {AILockError} from "./ai-lock.js";
import {DefinitionMismatchError} from "./author-error.js";
import {UnsafeJSONInteger} from "./json.js";
import http from "node:http";
import {randomUUID} from "node:crypto";
import {performance} from "node:perf_hooks";
import type {DebugCheckpointReply,NativeInput} from "./generated/protocol.js";
import {INPUT_OPERATIONS} from "./generated/protocol.js";
import type {NativeInputArgs,OperationArgs} from "./operation-contract.js";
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
  "DEFINITION_MISMATCH", "OBSERVATION_CONNECTION_INTERRUPTED", "NATIVE_TRANSPORT_FAILED", "OPERATION_FAILED", "NATIVE_EXECUTION_INTERRUPTED",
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
  return dispatchOperation<T>(operation, params);
}

export function opInput(...[operation, params]: NativeInputArgs): Promise<NativeInput> {
  return dispatchOperation<NativeInput>(operation, { ...params, inputId: randomUUID() });
}

/** Read operations keep their request cancellation boundary while sharing the
 * same single dialog-recovery hook as ordinary operations. */
export function opWithSignal<T = unknown>(operation: string, params: object, signal?: AbortSignal): Promise<T> {
  return dispatchOperation<T>(operation, params, signal);
}

function dispatchOperation<T>(operation: string, params: object, signal?: AbortSignal): Promise<T> {
  return ownOperation(() => {
    let effectiveParams: object = params;
    // Raw author operations share the frozen assertion budget with expect()
    // and context.ui.wait(). A bound observation remains a one-sample check;
    // explicit timeouts retain their exact contract and validation.
    const omittedTimeout = !("timeoutMs" in params) || params.timeoutMs === undefined;
    const boundObservation = "observationId" in params && params.observationId !== undefined;
    if (omittedTimeout && (operation === "wait" || (operation === "check.ui" && !boundObservation))) {
      const context = runtime().context;
      if (!context) throw new Error("FROZEN_ASSERTION_BUDGET_REQUIRED");
      effectiveParams = { ...params, timeoutMs: context.timeouts.assertionMs };
    }
    const started = performance.now();
    const explicitTimeout = "timeoutMs" in effectiveParams && typeof effectiveParams.timeoutMs === "number"
      ? effectiveParams.timeoutMs : undefined;
    const deadline = explicitTimeout === undefined ? undefined : started + explicitTimeout;
    let calls = 0;
    return withDialogRecovery<T>(operation,effectiveParams,() =>
      sendOperation<T>(operation,calls++ === 0 ? effectiveParams : retryParams(operation,effectiveParams,deadline),signal));
  });
}

function withDialogRecovery<T>(operation: string, params: object, send: () => Promise<T>): Promise<T> {
  const recover = runtime().dialogRecovery;
  return recover ? recover(operation, params, send) as Promise<T> : send();
}

// A recovery retry is a new pre-effect action identity. The original failed
// before dispatch with LOCATOR_UNAVAILABLE/OBSERVATION_WAIT_TIMEOUT, so neither
// its operationId nor inputId may be replayed.
function retryParams(operation: string, params: object, deadline?: number): object {
  const timed = ["native.action","native.scroll","native.collect","native.read","wait","check.ui"].includes(operation);
  if (!("operationId" in params) && !("inputId" in params) && !timed) return params;
  const copy: Record<string,unknown> = {...params};
  if (typeof copy.operationId === "string") copy.operationId = randomUUID();
  if (typeof copy.inputId === "string") copy.inputId = randomUUID();
  if (timed && deadline !== undefined) copy.timeoutMs = Math.max(1,Math.floor(deadline-performance.now()));
  return copy;
}
export async function sendOperation<T>(
  operation: string,
  params: object,
  readSignal?: AbortSignal,
): Promise<T> {
  const r = runtime();
  if (r.mode !== "attempt" || !r.socket || !r.attemptId)
    throw new Error("Collection has no device/network authority");
  const nativeInput = (INPUT_OPERATIONS as readonly string[]).includes(operation) ||
    operation === "agent.act" || operation === "agent.targetInput" ||
    operation === "native.action" || operation === "native.scroll" || operation === "native.collect" || operation === "app.sdk.call";
  // Cancelling a read closes only this HTTP request. Dispatched native input
  // must still await its actual settlement, regardless of a caller's budget.
  if (readSignal && operation !== "observe" && operation !== "native.read" && operation !== "net.request" && operation !== "net.capture" && operation !== "net.decode" && operation !== "net.record.stop" && operation !== "net.observe" && operation !== "debug.checkpoint") throw new Error("READ_CANCELLATION_REQUIRES_READ_OPERATION");
  if (readSignal?.aborted) throw readSignal.reason;
  if (nativeInput) {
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
  }
  const timings = operation === "debug.checkpoint" ? undefined : r.rpcTimings;
  // attempt.op is mutation-journal free. A fresh correlation ID never changes
  // input ownership, provides no replay key, and is absent when tracing is off.
  const requestId = timings ? `${Date.now()}:worker_${randomUUID().replaceAll("-", "")}` : undefined;
  const payload = JSON.stringify({
    requestId,
    method: "attempt.op",
    workspaceId: r.workspaceId,
    params: { attemptId: r.attemptId, operation, params:wireParams },
  });
  const sequence = timings ? ++timings.started : undefined;
  let responseReceived = false;
  const inputRefs: string[] = [];
  let omittedInputRefs = 0;
  // Serialization, author work and debug pauses precede this transport boundary.
  const started = timings ? process.hrtime.bigint() : undefined;
  const recordTiming = (outcome: "success" | "engine_error" | "transport_error" | "cancelled") => {
    if (!timings || started === undefined || sequence === undefined || !requestId) return;
    const finished = process.hrtime.bigint();
    const startNs = Number(started - timings.origin);
    const endNs = Number(finished - timings.origin);
    const durationNs = Number(finished - started);
    timings.finished++;
    // Keep the existing framed result bounded. Every omitted record/reference
    // remains explicit diagnostic missing data, never a zero-duration sample.
    if (timings.records.length >= 1024 || ![startNs, endNs, durationNs].every(Number.isSafeInteger)) {
      timings.dropped++;
      return;
    }
    timings.records.push({ sequence, operation, requestId, startNs, endNs, durationNs,
      roundTripNs: responseReceived ? durationNs : null, outcome, inputRefs, omittedInputRefs });
  };
  const result = new Promise<T>((res, rej) => {
    let complete = false;
    const fail = (error: unknown) => {
      if (complete) return;
      complete = true;
      rej(readSignal?.aborted ? readSignal.reason : error);
    };
    const req = http.request(
      {
        socketPath: r.socket,
        path: "/rpc",
        method: "POST",
        signal: readSignal,
        headers: {
          "x-vilox-client": "worker",
          "x-vilox-attempt": r.attemptId,
          "content-type": "application/json",
          "content-length": Buffer.byteLength(payload),
        },
      },
      (response) => {
        const chunks: Buffer[] = [];
        let n = 0;
        let envelope: unknown;
        const valueType = (value: unknown) => value === null ? "null" : Array.isArray(value) ? "array" : typeof value;
        // Author failures retain message/stack, not arbitrary error details.
        // Record framing and shape only: bodies, headers and Engine error
        // messages can contain delegated credentials or backend payloads.
        const responseFailure = (code: string, reason: string) => {
          const record = envelope && typeof envelope === "object" && !Array.isArray(envelope)
            ? envelope as Record<string, unknown> : undefined;
          const length = response.headers["content-length"];
          const declaredLength = typeof length === "string" && /^\d+$/.test(length) ? Number(length) : NaN;
          const details = {
            reason, operation, httpStatus: response.statusCode ?? null,
            complete: response.complete, readableEnded: response.readableEnded,
            requestFinished: req.writableFinished, reusedSocket: req.reusedSocket,
            bodyBytes: n, bodyChunks: chunks.length,
            contentLengthPresent: length !== undefined,
            contentLength: Number.isSafeInteger(declaredLength) ? declaredLength : null,
            chunked: response.headers["transfer-encoding"]?.split(",").some(value => value.trim().toLowerCase() === "chunked") ?? false,
            connectionClose: response.headers.connection?.split(",").some(value => value.trim().toLowerCase() === "close") ?? false,
            envelopeType: valueType(envelope),
            hasResult: record ? Object.hasOwn(record, "result") : false,
            hasError: record ? Object.hasOwn(record, "error") : false,
            resultType: valueType(record?.result), errorType: valueType(record?.error),
          };
          return new OpError(code, details, JSON.stringify(details));
        };
        response.on("aborted", () => fail(responseFailure("ENGINE_RESPONSE_INCOMPLETE", "response_aborted")));
        response.on("error", () => fail(responseFailure("ENGINE_RESPONSE_INCOMPLETE", "response_error")));
        response.on("close", () => {
          if (!response.complete) fail(responseFailure("ENGINE_RESPONSE_INCOMPLETE", "response_closed_before_complete"));
        });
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
            try { envelope = parseJSON(Buffer.concat(chunks).toString()); }
            catch (error) {
              if (error instanceof UnsafeJSONInteger) throw error;
              throw responseFailure("ENGINE_RESPONSE_INVALID", "invalid_json");
            }
            const result = envelope as { error?: { code: string; data: unknown; message?: string }; result?: unknown };
            if (!response.complete) throw responseFailure("ENGINE_RESPONSE_INVALID", "incomplete_at_end");
            if (!result || typeof result !== "object" || Array.isArray(result))
              throw responseFailure("ENGINE_RESPONSE_INVALID", "envelope_not_object");
            if (Object.hasOwn(result, "error") === Object.hasOwn(result, "result"))
              throw responseFailure("ENGINE_RESPONSE_INVALID", Object.hasOwn(result, "error") ? "result_and_error" : "result_and_error_missing");
            if (Object.hasOwn(result, "error")) {
              if (!result.error || typeof result.error !== "object" || Array.isArray(result.error) ||
                  typeof result.error.code !== "string" || !result.error.code || typeof result.error.message !== "string")
                throw responseFailure("ENGINE_RESPONSE_INVALID", "error_invalid");
              // Admission errors (invalid author parameters, denied scope,
              // lifecycle conflicts) use non-200 HTTP statuses with the same
              // canonical error envelope. Preserve that actual Engine error.
              responseReceived = true;
              complete = true;
              rej(new OpError(result.error.code, result.error.data, result.error.message));
            } else {
              if (response.statusCode !== 200) throw responseFailure("ENGINE_RESPONSE_INVALID", "http_status");
              // Only known Engine native results contribute input receipts.
              // A backend payload cannot claim similarly named references.
              const value = result.result as Record<string, unknown> | undefined;
              const refs = r.inputRefs ??= new Set<string>();
              const addInputRef = (id: string) => {
                refs.add(id);
                if (timings) {
                  if (inputRefs.length < 64 && id.length <= 128) inputRefs.push(id);
                  else omittedInputRefs++;
                }
              };
              if (value && typeof value === "object") {
                if ((INPUT_OPERATIONS as readonly string[]).includes(operation) || operation === "agent.targetInput") {
                  if (typeof value.inputId === "string") addInputRef(value.inputId);
                } else if (["native.action", "native.scroll", "native.collect"].includes(operation) && Array.isArray(value.inputRefs)) {
                  for (const id of value.inputRefs) if (typeof id === "string") addInputRef(id);
                } else if (operation === "agent.act" && Array.isArray(value.inputs)) {
                  for (const input of value.inputs) if (input && typeof input.inputId === "string") addInputRef(input.inputId);
                }
              }
              responseReceived = true;
              complete = true;
              res(result.result as T);
            }
          } catch (e) {
            fail(e);
          }
        });
      },
    );
    // The attempt and native operation own their deadlines. Adding an HTTP
    // timer here would also impose a hidden deadline on model operations.
    req.on("error", fail);
    if (operation !== "debug.checkpoint") r.rpcCount = (r.rpcCount ?? 0) + 1;
    req.end(payload);
  });
  if (!timings) return await result;
  return await result.then(value => {
    recordTiming("success");
    return value;
  }, error => {
    recordTiming(responseReceived ? "engine_error" : readSignal?.aborted ? "cancelled" : "transport_error");
    throw error;
  });
}
