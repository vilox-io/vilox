import { useEffect, useRef, useState } from "react";
import { call } from "../bridge";

export interface EngineStatus {
  runtimeId: string;
  phase: string;
  shutdownId?: string;
  reason?: string;
  resources: Array<{ kind: string; id: string; workspaceId?: string }>;
  inFlight: number;
}
type Invoke = typeof call;

function status(value: EngineStatus, expected?: string) {
  const validResources = (resources: EngineStatus["resources"]) => Array.isArray(resources) && resources.every(resource =>
    resource && typeof resource.kind === "string" && !!resource.kind && typeof resource.id === "string" && !!resource.id &&
    (resource.workspaceId === undefined || typeof resource.workspaceId === "string"));
  if (!value || !value.runtimeId || expected && value.runtimeId !== expected ||
      !["ready", "closing", "stopped"].includes(value.phase) ||
      !validResources(value.resources) ||
      !Number.isSafeInteger(value.inFlight) || value.inFlight < 0)
    throw new Error("引擎实例或状态无效，请重新查询。");
  return value;
}

export function createEngineSettings(invoke: Invoke = call) {
  let selected: EngineStatus | undefined;
  return {
    async read() {
      const value = status(await invoke("engine.status", "", {}));
      selected = value;
      return value;
    },
    async stop(drain: boolean) {
      if (!selected) throw new Error("请先查询要停止的引擎。");
      const value = status(await invoke("engine.stop", "", {
        expectedRuntimeId: selected.runtimeId, drain,
      }), selected.runtimeId);
      selected = value;
      return value;
    },
  };
}

export function EngineSettings({ online }: { online: boolean }) {
  const native = typeof window !== "undefined" && "__TAURI_INTERNALS__" in window;
  const controller = useRef(createEngineSettings(call));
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
      if (own === generation.current) setError(failure instanceof Error ? failure.message : "引擎请求失败。");
    } finally { if (own === generation.current) setBusy(false); }
  }
  return <section aria-label="引擎生命周期">
    <p>引擎在后台运行，关闭窗口后仍可继续测试和抓包。</p>
    <button disabled={busy || !online && !native} onClick={() => void perform(() => controller.current.read())}>
      查询引擎状态
    </button>
    {value && <>
      <p>实例：{value.runtimeId} · {value.phase} · 在途请求：{value.inFlight}</p>
      {value.shutdownId && <p>关闭任务：{value.shutdownId}</p>}
      {value.reason && <p>{value.reason}</p>}
      <ul>{value.resources.map(resource => <li key={resource.kind + ":" + resource.id}>{resource.kind} · {resource.id}</li>)}</ul>
      <button disabled={busy || !online || value.phase === "closing" || value.phase === "stopped"}
        onClick={() => void perform(() => controller.current.stop(false))}>停止空闲引擎</button>
      <details><summary>结束引擎中的工作</summary>
        <p>将取消当前测试并关闭受管会话，包括独立抓包。</p>
        <button disabled={busy || !online || value.phase === "closing" || value.phase === "stopped"}
          onClick={() => void perform(() => controller.current.stop(true))}>结束工作并停止引擎</button>
      </details>
    </>}
    {!online && <p role="status">执行引擎未连接。此页面不会自动启动引擎。</p>}
    {error && <p role="alert">{error}</p>}
  </section>;
}
