import { useState } from "react";
import { call, requestReference, StudioError, type StudioRequestReference } from "../bridge";
import { DeviceChoices } from "../components/ui";
import { parseEditorJSON } from "../editor-json";
import type { APIResponse, Device, Run } from "../generated/protocol";
import type { Perform } from "../types";

export function goalExecutionParams(form: FormData) {
  const goal = String(form.get("goal") ?? "").trim(), deviceIds = form.getAll("devices").map(String);
  if (!goal || !deviceIds.length || deviceIds.some(id => !id) || new Set(deviceIds).size !== deviceIds.length) throw new Error("请填写目标并选择设备。");
  const options = parseEditorJSON(String(form.get("options") ?? "{}").trim() || "{}", "输入数据包含无法精确表示的数值；请将需要输入的数字保留为字符串。");
  if (!options || typeof options !== "object" || Array.isArray(options) || Object.keys(options).some(key => !["inputs", "until", "web"].includes(key))) throw new Error("目标选项只接受 inputs、until、web。");
  return { ...options, goal, deviceIds, allowVision: form.get("vision") === "on" };
}

export function GoalExecution({ workspace, devices, online, perform, openRun }: {
  workspace: string; devices: Device[]; online: boolean; perform: Perform; openRun: (run: Run) => void;
}) {
  const key = "vilox:goal-request:" + workspace;
  const [pending, setPending] = useState<StudioRequestReference | undefined>(() => {
    try {
      const value = JSON.parse(localStorage.getItem(key) ?? "null") as StudioRequestReference | null;
      if (value?.method === "explore.start" && value.workspaceId === workspace && typeof value.requestId === "string" && value.requestId) return value;
    } catch { /* Invalid local UI state cannot authorize another submission. */ }
  });
  const [busy, setBusy] = useState(false), [error, setError] = useState("");
  function remember(reference?: StudioRequestReference) {
    if (reference) localStorage.setItem(key, JSON.stringify(reference)); else localStorage.removeItem(key);
    setPending(reference);
  }
  function adopt(value: unknown): Run {
    const run = value as Run;
    if (!run || run.workspaceId !== workspace || run.kind !== "exploration" || typeof run.runId !== "string" || !run.runId) throw new Error("运行回执缺少当前工作区身份；请读回原提交。");
    remember();
    return run;
  }
  async function submit(form: FormData) {
    if (busy || pending) return;
    let params: ReturnType<typeof goalExecutionParams>;
    try { params = goalExecutionParams(form); } catch (error) { setError(String(error)); return; }
    setBusy(true); setError("");
    const run = await perform(async () => {
      const reference = requestReference("explore.start", workspace);
      remember(reference);
      try { return adopt(await call("explore.start", workspace, params, reference.requestId)); }
      catch (error) {
        if (error instanceof StudioError && error.code !== "STUDIO_UNREACHABLE") remember();
        throw error;
      }
    });
    setBusy(false);
    if (run) openRun(run);
  }
  async function readback() {
    if (busy || !pending) return;
    setBusy(true); setError("");
    const run = await perform(async () => {
      const record = await call<{ status: string; result?: APIResponse }>("request.status", workspace, { method: pending.method, requestId: pending.requestId });
      if (record.status !== "complete" || !record.result) { setError("原提交尚无完整回执；保留该提交并等待服务恢复，不会重复发起。"); return; }
      if (record.result.error) { remember(); throw new Error(`${record.result.error.code}: ${record.result.error.message}`); }
      return adopt(record.result.result);
    });
    setBusy(false);
    if (run) openRun(run);
  }
  return <details>
    <summary>直接执行当前 App 的目标</summary>
    <p className="muted">选择设备，在当前页面推进目标并生成可编辑用例。无需先生成测试代码；明确预期才会成为检查，探索结束不等于测试通过。</p>
    <form onSubmit={event => { event.preventDefault(); void submit(new FormData(event.currentTarget)); }}>
      <label>操作目标<textarea name="goal" required maxLength={4000} placeholder="例如：打开搜索，输入给定关键词并查看结果。" /></label>
      <DeviceChoices devices={devices} />
      <label className="check-label"><input name="vision" type="checkbox" />允许按需看图定位</label>
      <details><summary>输入数据与明确预期（可选）</summary>
        <label>目标选项<textarea name="options" spellCheck={false} placeholder={'{"inputs":{"keyword":{"text":"摄影","replace":true}}}'} /></label>
        <p className="muted">inputs 提供具名原始输入；until 提供控件预期；web 指定 App 内页面及 DOM 预期。留空可探索，但不会生成凭空的业务标准。</p>
      </details>
      <button className="primary" disabled={!online || busy || !!pending}>执行目标</button>
    </form>
    {pending && <p role="status">原提交回执待确认 <button disabled={!online || busy} onClick={() => void readback()}>读回原提交</button></p>}
    {error && <p role="alert">{error}</p>}
  </details>;
}
