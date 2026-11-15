import type { APIResponse, Event, MethodName, MethodParams, MethodResult } from "./generated/protocol";
import { createNativeEventSubscriptions } from "./event-subscriptions";
const snapshotCursors = new Map<string, string>();
const subscribeNative = createNativeEventSubscriptions(async () => {
  const [{ listen }, { invoke }] = await Promise.all([
    import("@tauri-apps/api/event"), import("@tauri-apps/api/core"),
  ]);
  return { listen, invoke };
});
export class StudioError extends Error {
  constructor(
    public code: string,
    message: string,
    public data?: unknown,
    public request?: StudioRequestReference,
  ) {
    super(message);
  }
}
// Engine RPC can dispatch a mutation before its encoded/durable response fails.
// These codes come from api/rpc.go, store.BeginRequest, and this transport.
export function requestResultUnconfirmed(error: unknown): boolean {
  return !(error instanceof StudioError) || [
    "STUDIO_UNREACHABLE", "MUTATION_RESULT_ENCODING_FAILED",
    "MUTATION_RESULT_NOT_DURABLE", "REQUEST_PENDING_RECONCILIATION",
  ].includes(error.code);
}
export async function readOriginalRequest(reference: StudioRequestReference): Promise<APIResponse> {
  const record = await call("request.status", reference.workspaceId, {
    method: reference.method, requestId: reference.requestId,
  });
  if (record.status !== "complete" || !record.result)
    throw new StudioError("REQUEST_PENDING_RECONCILIATION", "原请求尚无完整回执；保留原定位符，没有重新派发。", undefined, reference);
  if (record.result.error?.code && requestResultUnconfirmed(new StudioError(record.result.error.code, record.result.error.message)))
    throw new StudioError(record.result.error.code, record.result.error.message, record.result.error.data, reference);
  return record.result;
}
export interface StudioRequestReference {
  method: string;
  workspaceId: string;
  requestId: string;
}
export function requestReference(method: string, workspaceId: string): StudioRequestReference {
  return { method, workspaceId, requestId: Date.now() + ":" + crypto.randomUUID() };
}
function native() {
  return "__TAURI_INTERNALS__" in window;
}
export async function openDeviceHub(): Promise<void> {
  if (!native()) throw new StudioError("DEVICE_HUB_DESKTOP_REQUIRED", "请在本机 Vilox Studio 中打开 Device Hub，或从 Xcode 的 Open Developer Tool 菜单手动打开。");
  try {
    const { invoke } = await import("@tauri-apps/api/core");
    await invoke("wireless_open_device_hub");
  } catch (reason) {
    const messages: Record<string, string> = {
      DEVICE_HUB_XCODE_UNAVAILABLE: "当前选定的 Xcode 无法提供 devicectl，请先选择完整的 Xcode 安装。",
      DEVICE_HUB_UNAVAILABLE: "当前选定的 Xcode 未提供 Device Hub，请在该版本 Xcode 中打开设备管理窗口完成 Apple 设置。",
      DEVICE_HUB_OPEN_FAILED: "系统未确认打开 Device Hub，请从 Xcode 的 Open Developer Tool 菜单手动打开。",
    };
    const code = typeof reason === "string" && Object.hasOwn(messages, reason) ? reason : "DEVICE_HUB_OPEN_FAILED";
    throw new StudioError(code, messages[code]);
  }
}
// Keep each method paired with its own params, including when a caller has a
// union of methods. The generic describes the method, never a claimed result.
export type MethodCall<M extends MethodName = MethodName> = {
  [K in M]: {} extends MethodParams<K>
    ? [method: K, workspaceId?: string, params?: MethodParams<K>, requestId?: string]
    : [method: K, workspaceId: string, params: MethodParams<K>, requestId?: string]
}[M];
export async function call<M extends MethodName>(
  ...args: [method: M, ...args: unknown[]] & MethodCall<M>
): Promise<MethodResult<M>> {
  const [method, workspaceId = "", params = {}, requestId = requestReference(method, workspaceId).requestId] = args;
  const request = {
    method,
    workspaceId,
    requestId,
    params,
  };
  const reference = { method, workspaceId, requestId };
  let response: APIResponse;
  try {
    if (native()) {
      const { invoke } = await import("@tauri-apps/api/core");
      response = await invoke<APIResponse>("engine_call", { request });
    } else {
      const r = await fetch("/__vilox/rpc", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(request),
      });
      response = (await r.json()) as APIResponse;
      if (!r.ok && !response.error?.code)
        throw new Error("Engine response unavailable");
    }
    if (!response || typeof response !== "object" ||
        (!response.error?.code && !Object.hasOwn(response, "result") && typeof response.asOf !== "string"))
      throw new Error("Engine response invalid");
  } catch {
    // A missing response does not prove a mutation was never dispatched.
    // Consumers can reconcile this exact request with request.status.
    throw new StudioError("STUDIO_UNREACHABLE", "Vilox 响应未确认，请读回原请求状态。", undefined, reference);
  }
  if (response.error?.code)
    throw new StudioError(response.error.code, response.error.message, response.error.data, reference);
  if (method === "studio.snapshot" && response.asOf)
    snapshotCursors.set(workspaceId, response.asOf);
  return response.result as MethodResult<M>;
}
export async function subscribe(
  workspaceId: string,
  onChange: (event: Event) => void,
  onOffline: () => void,
  after = snapshotCursors.get(workspaceId) ?? "0",
): Promise<() => void> {
  const asOf = after;
  if (native()) return subscribeNative(workspaceId, asOf, onChange, onOffline);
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

export async function startEngine(explicit: boolean): Promise<void> {
  if (!native())
    throw new StudioError(
      "STUDIO_MANAGED_EXTERNALLY",
      "请启动本机 Vilox Engine 后刷新页面",
    );
  try {
    const { invoke } = await import("@tauri-apps/api/core");
    await invoke("engine_start", { explicit });
  } catch (error) {
    const messages: Record<string, string> = {
      STUDIO_RUNTIME_UNAVAILABLE: "Vilox 安装包缺少可用的配套运行组件，请检查应用是否完整。",
      STUDIO_ENGINE_START_FAILED: "无法启动本机 Vilox Engine，请检查应用是否完整及本机执行权限。",
      STUDIO_ENGINE_STOPPED: "执行引擎已由你停止。需要继续执行时，请点击“启动本机服务”。",
      STUDIO_ENGINE_START_TIMEOUT: "本机 Vilox Engine 未在启动时限内确认就绪，请重新连接检查服务状态。",
      STUDIO_ENGINE_EXITED: "本机 Vilox Engine 在就绪前已退出。",
      STUDIO_UNSUPPORTED_STATE_FORMAT: "当前本机数据库格式不受此版本支持，执行引擎已退出；原数据库未更改。请保留原数据库并确认后续处理方式。",
      STUDIO_ENGINE_READY_INVALID: "本机 Vilox Engine 的启动回执与当前应用未能核对，尚未确认就绪。",
      STUDIO_ENGINE_MONITOR_FAILED: "无法确认本机 Vilox Engine 的进程状态，请检查服务运行状态后重新连接。",
    };
    // This private native command returns only fixed codes and numeric process
    // facts. Never copy arbitrary child output, OS errors or rejection text.
    if (error && typeof error === "object" && !Array.isArray(error)) {
      const value = error as Record<string, unknown>;
      const descriptors = Object.getOwnPropertyDescriptors(value);
      const fields = ["code", "exitCode", "signal", "diagnosticTruncated"];
      const prototype = Object.getPrototypeOf(value);
      const plain = (prototype === Object.prototype || prototype === null) &&
        Object.hasOwn(value, "code") && Object.hasOwn(value, "diagnosticTruncated") &&
        Object.keys(descriptors).every((key) => fields.includes(key) && "value" in descriptors[key]);
      if (plain && typeof value.code === "string" && Object.hasOwn(messages, value.code) &&
          typeof value.diagnosticTruncated === "boolean") {
        const exit = value.exitCode, signal = value.signal;
        const exitValid = exit === undefined || typeof exit === "number" && Number.isInteger(exit) && exit >= 0 && exit <= 255;
        const signalValid = signal === undefined || typeof signal === "number" && Number.isInteger(signal) && signal >= 1 && signal <= 127;
        const terminal = value.code === "STUDIO_ENGINE_EXITED" || value.code === "STUDIO_UNSUPPORTED_STATE_FORMAT";
        if (exitValid && signalValid && !(exit !== undefined && signal !== undefined) &&
            (terminal ? exit !== undefined || signal !== undefined : exit === undefined && signal === undefined)) {
          const status = exit !== undefined ? `（退出码 ${exit}）` : signal !== undefined ? `（信号 ${signal}）` : "";
          throw new StudioError(value.code, messages[value.code] + status, {
            ...(exit !== undefined ? { exitCode: exit } : {}),
            ...(signal !== undefined ? { signal } : {}),
            diagnosticTruncated: value.diagnosticTruncated,
          });
        }
      }
    }
    throw new StudioError("STUDIO_ENGINE_START_FAILED",
      "本机 Vilox Engine 的启动结果未确认，请检查服务运行状态后重新连接。");
  }
}
