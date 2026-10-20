import http from "node:http";
import { randomUUID } from "node:crypto";
import { runtime } from "./index.js";
import { PROTOCOL_VERSION, SCHEMA_HASH } from "./generated/protocol.js";

export interface EngineRequest {
  readonly method: string;
  readonly workspaceId?: string;
  readonly params?: Record<string, unknown>;
  readonly requestId?: string;
}

export interface EngineResponse<T = unknown> {
  readonly result?: T;
  readonly error?: { code: string; message?: string; data?: unknown };
  readonly asOf?: string;
}

export interface EnginePort {
  call<T = unknown>(request: EngineRequest): Promise<T>;
  submitVerification<T = unknown>(params: Record<string, unknown>): Promise<T>;
  startExploration<T = unknown>(params: Record<string, unknown>): Promise<T>;
  report<T = unknown>(runId: string): Promise<T>;
}

function request<T>(client: RuntimeClient, input: EngineRequest): Promise<T> {
  const mutates = new Set(["verification.submit", "explore.start", "case.freeze", "run.start", "run.cancel", "run.cancelDevice", "network.open", "network.edit", "network.apply", "network.close", "network.resume"]);
  const requestId = input.requestId ?? (mutates.has(input.method) ? `wright_${randomUUID().replaceAll("-", "")}` : undefined);
  const body = JSON.stringify({
    method: input.method,
    workspaceId: input.workspaceId ?? client.workspaceId,
    requestId,
    params: input.params ?? {},
  });
  return new Promise<T>((resolve, reject) => {
    const req = http.request(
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
        const chunks: Buffer[] = [];
        response.on("data", (chunk: Buffer) => chunks.push(chunk));
        response.on("end", () => {
          try {
            const payload = JSON.parse(Buffer.concat(chunks).toString()) as EngineResponse<T>;
            if (payload.error) {
              const error = new Error(payload.error.message ?? payload.error.code) as Error & {
                code?: string;
                data?: unknown;
              };
              error.code = payload.error.code;
              error.data = payload.error.data;
              reject(error);
              return;
            }
            resolve(payload.result as T);
          } catch (error) {
            reject(error);
          }
        });
      },
    );
    req.setTimeout(120000, () => req.destroy(new Error("ENGINE_REQUEST_TIMEOUT")));
    req.on("error", reject);
    req.end(body);
  });
}

interface RuntimeClient {
  readonly socket: string;
  readonly token: string;
  readonly workspaceId?: string;
}

export function createEnginePort(client?: RuntimeClient): EnginePort {
  const selected = client ?? (() => {
    const current = runtime();
    if (!current.socket || !current.token) throw new Error("ENGINE_PORT_REQUIRES_ATTEMPT_AUTHORITY");
    return { socket: current.socket, token: current.token, workspaceId: current.workspaceId };
  })();
  let handshake: Promise<void> | undefined;
  const ensureHandshake = () => handshake ??= request<{protocolVersion:string;schemaHash:string}>(selected, {method:"studio.status"}).then(status => {
    if (status.protocolVersion !== PROTOCOL_VERSION || status.schemaHash !== SCHEMA_HASH)
      throw new Error("ENGINE_SCHEMA_MISMATCH");
  });
  return {
    call: <T>(input: EngineRequest) => ensureHandshake().then(() => request<T>(selected, input)),
    submitVerification: <T>(params: Record<string, unknown>) => request<T>(selected, { method: "verification.submit", params }),
    startExploration: <T>(params: Record<string, unknown>) => request<T>(selected, { method: "explore.start", params }),
    report: <T>(runId: string) => request<T>(selected, { method: "report.get", params: { runId } }),
  };
}
