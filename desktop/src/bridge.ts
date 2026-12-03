import type { APIResponse, MethodName, MethodParams, MethodResult } from "./generated/protocol";
import { createNativeEventSubscriptions } from "./event-subscriptions";

export interface EngineEvent {
  seq?: string;
  workspaceId?: string;
  kind?: string;
  subjectId?: string;
  data?: unknown;
  at?: string;
}

const subscribeNative = createNativeEventSubscriptions(async () => {
  const [{ listen }, { invoke }] = await Promise.all([
    import("@tauri-apps/api/event"),
    import("@tauri-apps/api/core"),
  ]);
  return { listen, invoke };
});

export class StudioError extends Error {
  constructor(
    public code: string,
    message: string,
    public data?: unknown,
  ) {
    super(message);
  }
}

function native() {
  return "__TAURI_INTERNALS__" in window;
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
  let response: APIResponse;
  if (native()) {
    const { invoke } = await import("@tauri-apps/api/core");
    response = await invoke<APIResponse>("engine_call", { request });
  } else {
    const result = await fetch("/__vilox/rpc", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(request),
    });
    response = (await result.json()) as APIResponse;
  }
  if (response.error?.code) {
    throw new StudioError(response.error.code, response.error.message, response.error.data);
  }
  return response.result as MethodResult<M>;
}

export async function subscribe(
  workspaceId: string,
  onChange: (event: EngineEvent) => void,
  onOffline: () => void,
  after = "0",
): Promise<() => void> {
  if (native()) return subscribeNative(workspaceId, after, onChange, onOffline);
  const events = new EventSource(
    "/__vilox/events?workspace=" + encodeURIComponent(workspaceId) + "&after=" + encodeURIComponent(after),
  );
  events.onmessage = event => {
    try {
      onChange(JSON.parse(event.data) as EngineEvent);
    } catch {
      onOffline();
    }
  };
  events.onerror = () => {
    events.close();
    onOffline();
  };
  return () => events.close();
}

export async function startEngine(explicit: boolean): Promise<void> {
  if (!native()) {
    throw new StudioError("STUDIO_MANAGED_EXTERNALLY", "请启动本机 Vilox Engine 后刷新页面");
  }
  try {
    const { invoke } = await import("@tauri-apps/api/core");
    await invoke("engine_start", { explicit });
  } catch {
    throw new StudioError("STUDIO_ENGINE_START_FAILED", "无法启动本机 Vilox Engine，请检查应用是否完整。");
  }
}

export async function openDeviceHub(): Promise<void> {
  if (!native()) {
    throw new StudioError("DEVICE_HUB_DESKTOP_REQUIRED", "请在 Vilox Studio 中打开 Device Hub。");
  }
  try {
    const { invoke } = await import("@tauri-apps/api/core");
    await invoke("wireless_open_device_hub");
  } catch {
    throw new StudioError("DEVICE_HUB_OPEN_FAILED", "系统未能打开 Device Hub，请从 Xcode 的 Open Developer Tool 菜单打开。");
  }
}
