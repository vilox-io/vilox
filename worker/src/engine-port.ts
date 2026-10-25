import http from "node:http";
import { randomUUID } from "node:crypto";
import { METHODS, PROTOCOL_VERSION, RUNTIME_LIMITS, SCHEMA_HASH } from "./generated/protocol.js";
import { parseJSON } from "./json.js";

export interface EngineRequest {
  readonly method: string;
  readonly workspaceId?: string;
  readonly params?: Record<string, unknown>;
  readonly requestId?: string;
}

export interface EngineResponse<T = unknown> {
  readonly result?: T;
  readonly error?: { code: string; message: string; data?: unknown };
  readonly asOf?: string;
}

// These states describe RPC transport, never native input settlement. An
// unknown mutation must be read back by its original request, not resubmitted.
export type EngineDispatchState = "not_dispatched" | "unknown" | "response_received";
export interface EngineRequestReference {
  readonly method: string;
  readonly workspaceId: string;
  readonly requestId?: string;
  readonly mutates: boolean;
  readonly dispatch: EngineDispatchState;
}
export class EnginePortError extends Error {
  readonly request: EngineRequestReference;
  constructor(
    readonly code: string,
    message: string,
    request: EngineRequestReference,
    readonly data?: unknown,
    readonly httpStatus?: number,
  ) {
    super(message);
    this.name = "EnginePortError";
    this.request = Object.freeze({ ...request });
  }
}

export interface EnginePort {
  call<T = unknown>(request: EngineRequest): Promise<T>;
  submitVerification<T = unknown>(params: Record<string, unknown>): Promise<T>;
  startExploration<T = unknown>(params: Record<string, unknown>): Promise<T>;
  report<T = unknown>(runId: string): Promise<T>;
}

function envelope(value: unknown): value is EngineResponse {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const record = value as Record<string, unknown>;
  if (Object.keys(record).some(key => !["result", "error", "asOf"].includes(key)) ||
      (Object.hasOwn(record, "asOf") && typeof record.asOf !== "string")) return false;
  if (Object.hasOwn(record, "error")) {
    const error = record.error;
    if (Object.hasOwn(record, "result") || !error || typeof error !== "object" || Array.isArray(error)) return false;
    const detail = error as Record<string, unknown>;
    return Object.keys(detail).every(key => ["code", "message", "data"].includes(key)) &&
      typeof detail.code === "string" && detail.code.length > 0 && typeof detail.message === "string";
  }
  return Object.hasOwn(record, "result") || (typeof record.asOf === "string" && record.asOf.length > 0);
}

async function request<T>(client: EngineClientConfig, input: EngineRequest, ready?: () => Promise<void>): Promise<T> {
  const mutates = (METHODS as Record<string, {mutates?: boolean}>)[input.method]?.mutates === true;
  const requestId = input.requestId ?? (mutates ? `${Date.now()}:${randomUUID().replaceAll("-", "")}` : undefined);
  const reference = Object.freeze({ method: input.method, workspaceId: input.workspaceId ?? client.workspaceId ?? "", requestId, mutates });
  let dispatch: EngineDispatchState = "not_dispatched";
  const failure = (code: string, message: string, httpStatus?: number, data?: unknown) =>
    new EnginePortError(code, message, { ...reference, dispatch }, data, httpStatus);
  let body: string;
  try {
    body = JSON.stringify({ method: reference.method, workspaceId: reference.workspaceId, requestId, params: input.params ?? {} });
  } catch {
    throw failure("ENGINE_REQUEST_INVALID", "The RPC request could not be encoded.");
  }
  if (Buffer.byteLength(body) > RUNTIME_LIMITS.rpcRequestBytes)
    throw failure("ENGINE_REQUEST_TOO_LARGE", "The RPC request exceeded its byte budget before dispatch.");
  if (ready) {
    try { await ready(); }
    catch (error) {
      if (error instanceof EnginePortError) throw failure(error.code, error.message, error.httpStatus, error.data);
      throw failure("ENGINE_SCHEMA_MISMATCH", "The Engine protocol or schema did not match; this request was not dispatched.");
    }
  }
  return new Promise<T>((resolve, reject) => {
    let settled = false;
    let req: http.ClientRequest | undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const chunks: Buffer[] = [];
    const fail = (code: string, message: string, httpStatus?: number) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      chunks.length = 0;
      reject(failure(code, message, httpStatus));
      req?.destroy();
    };
    try {
      req = http.request(
        {
          socketPath: client.socket,
          path: "/rpc",
          method: "POST",
          headers: {
            authorization: `Bearer ${client.token}`,
            "content-type": "application/json",
            "content-length": Buffer.byteLength(body),
          },
        },
        (response) => {
          let received = 0;
          const status = response.statusCode;
          const invalid = () => fail("ENGINE_RESPONSE_INVALID", "The RPC response was incomplete; the operation result is unknown.", status);
          response.on("aborted", invalid);
          response.on("error", invalid);
          response.on("close", () => { if (!response.complete) invalid(); });
          const length = response.headers["content-length"];
          if (length !== undefined && Number(length) > RUNTIME_LIMITS.rpcResponseBytes) {
            fail("ENGINE_RESPONSE_TOO_LARGE", "The RPC response exceeded its byte budget; the operation result is unknown.", status);
            response.destroy();
            return;
          }
          response.on("data", (chunk: Buffer) => {
            if (settled) return;
            received += chunk.length;
            if (received > RUNTIME_LIMITS.rpcResponseBytes) {
              fail("ENGINE_RESPONSE_TOO_LARGE", "The RPC response exceeded its byte budget; the operation result is unknown.", status);
              response.destroy();
            } else chunks.push(chunk);
          });
          response.on("end", () => {
            if (settled) return;
            if (!response.complete) { invalid(); return; }
            let payload: unknown;
            try {
              payload = parseJSON(Buffer.concat(chunks, received).toString());
            } catch (error) {
              if (error instanceof Error && error.name === "UnsafeJSONInteger")
                fail("UNSAFE_JSON_INTEGER", "UNSAFE_JSON_INTEGER", status);
              else fail("ENGINE_RESPONSE_INVALID", "The RPC response was not canonical JSON; the operation result is unknown.", status);
              return;
            }
            chunks.length = 0;
            if (!envelope(payload)) {
              fail("ENGINE_RESPONSE_INVALID", "The RPC response was not a canonical result; the operation result is unknown.", status);
              return;
            }
            if (payload.error) {
              dispatch = "response_received";
              settled = true;
              clearTimeout(timer);
              reject(failure(payload.error.code, payload.error.message ?? payload.error.code, status, payload.error.data));
              return;
            }
            if (status !== 200) {
              fail("ENGINE_HTTP_ERROR", "The RPC endpoint did not return a successful response; the operation result is unknown.", status);
              return;
            }
            dispatch = "response_received";
            settled = true;
            clearTimeout(timer);
            resolve(payload.result as T);
          });
        },
      );
      req.on("error", () => fail("ENGINE_UNREACHABLE", "The RPC transport did not return a confirmed response; the operation result is unknown."));
      if ((METHODS as Record<string, { lifetime: string }>)[input.method]?.lifetime !== "caller") {
        timer = setTimeout(() => fail("ENGINE_REQUEST_TIMEOUT", "The RPC request timed out; the operation result is unknown."), 120000);
        timer.unref();
      }
      dispatch = "unknown";
      req.end(body);
    } catch {
      fail("ENGINE_REQUEST_INVALID", "The RPC request could not be submitted.");
    }
  });
}

export interface EngineClientConfig {
  readonly socket: string;
  readonly token: string;
  readonly workspaceId?: string;
}

function configuredClient(): EngineClientConfig | undefined {
  const socket = process.env.VILOX_ENGINE_SOCKET;
  const token = process.env.VILOX_ENGINE_TOKEN;
  if (socket || token) {
    if (!socket || !token) throw new Error("ENGINE_HOST_CREDENTIAL_INCOMPLETE");
    return {
      socket,
      token,
      workspaceId: process.env.VILOX_WORKSPACE_ID ?? process.env.VILOX_WORKSPACE,
    };
  }
  return undefined;
}

export function createEnginePort(client?: EngineClientConfig): EnginePort {
  const selected = client ?? (() => {
    const configured = configuredClient();
    if (!configured) throw new Error("ENGINE_PORT_REQUIRES_HOST_CREDENTIAL");
    return configured;
  })();
  let handshake: Promise<void> | undefined;
  const ensureHandshake = () => handshake ??= request<{protocolVersion:string;schemaHash:string}>(selected, {method:"studio.status"}).then(status => {
    if (!status || status.protocolVersion !== PROTOCOL_VERSION || status.schemaHash !== SCHEMA_HASH)
      throw new Error("ENGINE_SCHEMA_MISMATCH");
  });
  const call = <T>(input: EngineRequest) => request<T>(selected, input, ensureHandshake);
  return {
    call,
    submitVerification: <T>(params: Record<string, unknown>) => call<T>({ method: "verification.submit", params }),
    startExploration: <T>(params: Record<string, unknown>) => call<T>({ method: "explore.start", params }),
    report: <T>(runId: string) => call<T>({ method: "report.get", params: { runId } }),
  };
}
