import { useEffect, useRef, useState } from "react";
import { call } from "../bridge";

export interface EngineStatus {
  runtimeId: string;
  phase: string;
  shutdownId?: string;
  reason?: string;
  resources: Array<{ kind: string; id: string; workspaceId?: string }>;
  inFlight: number;
  pendingResources?: Array<{ kind: string; id: string; workspaceId?: string }>;
  pendingResourcesTruncated?: boolean;
}
type Invoke = <T>(method: string, workspace: string, params: Record<string, unknown>) => Promise<T>;

function status(value: EngineStatus, expected?: string) {
  const validResources = (resources: EngineStatus["resources"]) => Array.isArray(resources) && resources.every(resource =>
    resource && typeof resource.kind === "string" && !!resource.kind && typeof resource.id === "string" && !!resource.id &&
    (resource.workspaceId === undefined || typeof resource.workspaceId === "string"));
  if (!value || !value.runtimeId || expected && value.runtimeId !== expected ||
      !["ready", "closing", "needs_attention", "stopped"].includes(value.phase) ||
      !validResources(value.resources) || value.pendingResources !== undefined && !validResources(value.pendingResources) ||
      !Number.isSafeInteger(value.inFlight) || value.inFlight < 0)
    throw new Error("引擎实例或状态无效，请重新查询。");
  return value;
}

// The selected runtime is fixed before stop; losing its response is not proof
// of exit. A subsequent read follows the same shutdown, never starts an engine.
export function createEngineSettings(invoke: Invoke = call, readExisting?: () => Promise<EngineStatus>) {
  let selected: EngineStatus | undefined;
  return {
    async read() {
      const method = selected?.shutdownId ? "engine.shutdownStatus" : "engine.status";
      const params = selected?.shutdownId ? { shutdownId: selected.shutdownId } : {};
      const value = status(readExisting ? await readExisting() : await invoke<EngineStatus>(method, "", params), selected?.runtimeId);
      if (selected?.shutdownId && value.shutdownId !== selected.shutdownId) throw new Error("关闭状态不属于原引擎关闭任务。");
      selected = value;
      return value;
    },
    async stop(drain: boolean) {
      if (!selected) throw new Error("请先查询要停止的引擎。");
      const value = status(await invoke<EngineStatus>("engine.stop", "", {
        expectedRuntimeId: selected.runtimeId, drain,
      }), selected.runtimeId);
      selected = value;
      return value;
    },
  };
}

export function EngineSettings({ online }: { online: boolean }) {
  const native = typeof window !== "undefined" && "__TAURI_INTERNALS__" in window;
  const controller = useRef(createEngineSettings(call, native ? async () => {
    const { invoke } = await import("@tauri-apps/api/core");
    try { return await invoke<EngineStatus>("engine_status"); }
    catch { throw new Error("原引擎最终状态未确认；没有启动或重新执行停止操作。"); }
  } : undefined));
  const generation = useRef(0);
  const [value, setValue] = useState<EngineStatus>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => () => { generation.current++; }, []);
  async function perform(action: () => Promise<EngineStatus>) {
    const own = ++generation.current;
    setBusy(true); setError("");
    try { const result = await action(); if (own === generation.current) setValue(result); }
    catch (failure) {
      if (own === generation.current) setError(failure instanceof Error ? failure.message : "引擎响应未确认，请查询原关闭状态。");
    } finally { if (own === generation.current) setBusy(false); }
  }
  return <section aria-label="引擎生命周期">
    <p>引擎在后台运行，关闭窗口后仍可继续测试和抓包。</p>
    <button disabled={busy || !online && !native} onClick={() => void perform(() => controller.current.read())}>
      {value?.shutdownId ? "查询关闭进度" : "查询引擎状态"}
    </button>
    {value && <>
      <p>实例：{value.runtimeId} · {value.phase} · 在途请求：{value.inFlight}</p>
      {value.shutdownId && <p>关闭任务：{value.shutdownId}</p>}
      {value.reason && <p>{value.reason}</p>}
      <ul>{value.resources.map(resource => <li key={resource.kind + ":" + resource.id}>{resource.kind} · {resource.id}</li>)}</ul>
      {!!value.pendingResources?.length && <><p>原操作仍保留以下恢复义务；进程退出不代表这些结果已确认。</p><ul>{value.pendingResources.map(resource => <li key={resource.kind + ":" + resource.id}>{resource.kind} · {resource.id}</li>)}</ul></>}
      {value.pendingResourcesTruncated && <p>恢复义务列表尚未完整显示，请使用原运行和设备记录核查。</p>}
      <button disabled={busy || !online || value.phase === "closing" || value.phase === "stopped"}
        onClick={() => void perform(() => controller.current.stop(false))}>停止空闲引擎</button>
      <details><summary>结束引擎中的工作</summary>
        <p>将取消当前测试并关闭受管会话，包括独立抓包。未确认的结果会保留。</p>
        <button disabled={busy || !online || value.phase === "closing" || value.phase === "stopped"}
          onClick={() => void perform(() => controller.current.stop(true))}>结束工作并停止引擎</button>
      </details>
    </>}
    {!online && value?.phase !== "stopped" && <p role="status">引擎连接已断开；尚未确认最终退出状态。{native ? "可查询原引擎的最终状态。" : "请在本机使用 vilox engine status 核查。"}此页面不会自动启动引擎。</p>}
    {error && <p role="alert">{error}</p>}
  </section>;
}
