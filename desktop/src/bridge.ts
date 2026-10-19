import type { APIResponse, Event } from "./generated/protocol";
const snapshotCursors = new Map<string, string>();
export class StudioError extends Error {
  constructor(
    public code: string,
    message: string,
  ) {
    super(message);
  }
}
function native() {
  return "__TAURI_INTERNALS__" in window;
}
export async function call<T>(
  method: string,
  workspaceId = "",
  params: Record<string, unknown> = {},
): Promise<T> {
  const request = {
    method,
    workspaceId,
    requestId: Date.now() + ":" + crypto.randomUUID(),
    params,
  };
  let response: APIResponse;
  if (native()) {
    const { invoke } = await import("@tauri-apps/api/core");
    response = await invoke<APIResponse>("engine_call", { request });
  } else if (import.meta.env.DEV) {
    const r = await fetch("/__vilox/rpc", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(request),
    });
    if (!r.ok && r.status >= 500)
      throw new StudioError("STUDIO_UNREACHABLE", "Vilox 服务未运行");
    response = (await r.json()) as APIResponse;
  } else
    throw new StudioError(
      "STUDIO_UNREACHABLE",
      "请通过 Vilox Studio 连接执行引擎。",
    );
  if (response.error?.code)
    throw new StudioError(response.error.code, response.error.message);
  if (method === "studio.snapshot" && response.asOf)
    snapshotCursors.set(workspaceId, response.asOf);
  return response.result as T;
}
export async function subscribe(
  workspaceId: string,
  onChange: (event: Event) => void,
  onOffline: () => void,
): Promise<() => void> {
  const asOf = snapshotCursors.get(workspaceId) ?? "0";
  if (native()) {
    const { listen } = await import("@tauri-apps/api/event");
    const { invoke } = await import("@tauri-apps/api/core");
    const offline = await listen("vilox:offline", onOffline);
    const unlisten = await listen<Event>("vilox:change", (e) =>
      onChange(e.payload),
    );
    await invoke("events_start", { workspaceId, after: asOf });
    return () => {
      unlisten();
      offline();
      void invoke("events_stop");
    };
  }
  const events = new EventSource(
    "/__vilox/events?workspace=" +
      encodeURIComponent(workspaceId) +
      "&after=" +
      encodeURIComponent(asOf),
  );
  events.onmessage = (e) => {
    try {
      onChange(JSON.parse(e.data));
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

export async function startEngine(): Promise<void> {
  if (!native())
    throw new StudioError(
      "DEVELOPMENT_STUDIO_MANAGED_EXTERNALLY",
      "开发测试环境请使用模拟引擎启动脚本",
    );
  const { invoke } = await import("@tauri-apps/api/core");
  await invoke("engine_start");
}
