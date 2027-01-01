import type { APIResponse, MethodName, MethodParams, MethodResult } from "./generated/protocol";

export interface EngineEvent {
  seq?: string;
  workspaceId?: string;
  kind?: string;
  subjectId?: string;
  data?: unknown;
  at?: string;
}

export interface RunUpdatedCell {
  runId: string;
  caseId: string;
  deviceId: string;
  trace?: "steps" | "flows";
}

export function removesRunArchives(kind: EngineEvent["kind"]) {
  return kind === "run.archives.removed" || kind === "storage_cleanup_state.updated";
}

export function runUpdatedCell(event: EngineEvent): RunUpdatedCell | undefined {
  if (event.kind !== "run.updated") return undefined;
  const data = event.data && typeof event.data === "object"
    ? event.data as { runId?: unknown; cell?: { caseId?: unknown; deviceId?: unknown }; trace?: unknown }
    : undefined;
  const cell = data?.cell;
  const runId = typeof data?.runId === "string" ? data.runId : event.subjectId;
  if (!runId
    || typeof cell?.caseId !== "string" || !cell.caseId
    || typeof cell.deviceId !== "string" || !cell.deviceId) return undefined;
  const trace = data?.trace;
  return {
    runId,
    caseId: cell.caseId,
    deviceId: cell.deviceId,
    trace: trace === "steps" || trace === "flows" ? trace : undefined,
  };
}

export class StudioError extends Error {
  constructor(
    public code: string,
    message: string,
    public data?: unknown,
  ) {
    super(message);
  }
}

// Only an explicit rejection can rule out a completed write after dispatch.
export function outcomeUnknown(reason: unknown) {
  return !(reason instanceof StudioError) || reason.code === "OUTCOME_UNKNOWN";
}

export type MethodCall<M extends MethodName = MethodName> = {
  [K in M]: {} extends MethodParams<K>
    ? [method: K, workspaceId?: string, params?: MethodParams<K>, requestId?: string]
    : [method: K, workspaceId: string, params: MethodParams<K>, requestId?: string]
}[M];

export async function call<M extends MethodName>(
  ...args: [method: M, ...args: unknown[]] & MethodCall<M>
): Promise<MethodResult<M>> {
  return (await callWithCursor<M>(args)).result;
}

export async function callWithCursor<M extends MethodName>(
  args: [method: M, ...args: unknown[]] & MethodCall<M>,
  signal?: AbortSignal,
  reviewedSelection?: string,
): Promise<{ result: MethodResult<M>; asOf?: string }> {
  const [method, workspaceId = "", params = {}, requestId = Date.now() + ":" + crypto.randomUUID()] = args;
  const request = { method, workspaceId, requestId, params };
  const result = await fetch("/__vilox/rpc", {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      ...(reviewedSelection && { "X-Vilox-Mock-Selection": reviewedSelection }),
    },
    body: JSON.stringify(request),
    signal,
  });
  const response = (await result.json()) as APIResponse;
  if (response.error?.code) {
    throw new StudioError(response.error.code, response.error.message, response.error.data);
  }
  return { result: response.result as MethodResult<M>, asOf: response.asOf };
}

export async function subscribe(
  workspaceId: string,
  onChange: (event: EngineEvent, lastEventId: string) => void,
  onOffline: () => void,
  after = "0",
): Promise<() => void> {
  const events = new EventSource(
    "/__vilox/events?workspace=" + encodeURIComponent(workspaceId) + "&after=" + encodeURIComponent(after),
  );
  const close = () => {
    events.onmessage = null;
    events.onerror = null;
    events.close();
  };
  const offline = () => {
    close();
    onOffline();
  };
  events.onmessage = event => {
    try {
      onChange(JSON.parse(event.data) as EngineEvent, event.lastEventId);
    } catch {
      offline();
    }
  };
  events.onerror = offline;
  return close;
}

