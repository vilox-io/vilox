import type { APIResponse, MethodName, MethodParams, MethodResult } from "./generated/protocol";

export interface EngineEvent {
  seq?: string;
  workspaceId?: string;
  kind?: string;
  subjectId?: string;
  data?: unknown;
  at?: string;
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

export type MethodCall<M extends MethodName = MethodName> = {
  [K in M]: {} extends MethodParams<K>
    ? [method: K, workspaceId?: string, params?: MethodParams<K>, requestId?: string]
    : [method: K, workspaceId: string, params: MethodParams<K>, requestId?: string]
}[M];

export async function call<M extends MethodName>(
  ...args: [method: M, ...args: unknown[]] & MethodCall<M>
): Promise<MethodResult<M>> {
  const [method, workspaceId = "", params = {}, requestId = Date.now() + ":" + crypto.randomUUID()] = args;
  const request = { method, workspaceId, requestId, params };
  const result = await fetch("/__vilox/rpc", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(request),
  });
  const response = (await result.json()) as APIResponse;
  if (response.error?.code) {
    throw new StudioError(response.error.code, response.error.message, response.error.data);
  }
  return response.result as MethodResult<M>;
}

export async function subscribe(
  workspaceId: string,
  onChange: (event: EngineEvent) => void,
  onOffline: (lastEventId: string) => void,
  after = "0",
): Promise<() => void> {
  const events = new EventSource(
    "/__vilox/events?workspace=" + encodeURIComponent(workspaceId) + "&after=" + encodeURIComponent(after),
  );
  // The browser keeps lastEventId in step with the server's `id:` field, which
  // is the same monotonically increasing store seq the `after` query parameter
  // filters on. Tracking it here lets a caller resume where the stream stopped
  // instead of replaying the workspace's whole event history after a drop.
  let cursor = after;
  events.onmessage = event => {
    try {
      if (event.lastEventId) cursor = event.lastEventId;
      onChange(JSON.parse(event.data) as EngineEvent);
    } catch {
      events.close();
      onOffline(cursor);
    }
  };
  events.onerror = () => {
    events.close();
    onOffline(cursor);
  };
  return () => events.close();
}

