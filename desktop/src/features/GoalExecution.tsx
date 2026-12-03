import { useEffect, useRef, useState } from "react";
import { useStudio } from "../StudioContext";
import { call } from "../bridge";
import { DeviceChoices } from "../components/ui";
import { parseEditorJSON } from "../editor-json";
import type { Device, ExplorationPreparation, MethodParams, Run } from "../generated/protocol";
import type { Perform } from "../types";
import { TaskErrorActions, taskErrorMessage } from "./TaskErrorActions";
import "../styles/runs.css";

export function goalExecutionParams(form: FormData): MethodParams<"explore.prepare"> {
  const goal = String(form.get("goal") ?? "").trim(), deviceIds = form.getAll("devices").map(String);
  if (!goal || !deviceIds.length || deviceIds.some(id => !id) || new Set(deviceIds).size !== deviceIds.length) throw new Error("请填写目标并选择设备。");
  const options = parseEditorJSON(String(form.get("options") ?? "{}").trim() || "{}", "输入数据包含无法精确表示的数值；请将需要输入的数字保留为字符串。");
  if (!options || typeof options !== "object" || Array.isArray(options) || Object.keys(options).some(key => !["inputs", "until", "web"].includes(key))) throw new Error("目标选项只接受 inputs、until、web。");
  return { ...options, goal, deviceIds, allowVision: form.get("vision") === "on" } as MethodParams<"explore.prepare">;
}

export function GoalExecution({ workspace, devices, online, perform, openRun, initialDevices = [], embedded = false }: {
  workspace: string; devices: Device[]; online: boolean; perform: Perform;
  openRun: (run: Run) => void; initialDevices?: string[]; embedded?: boolean;
}) {
  const { setDialog } = useStudio();
  const leaveEntry = () => setDialog(null);
  const [deviceIds, setDeviceIds] = useState(initialDevices);
  const [preparation, setPreparation] = useState<ExplorationPreparation>();
  const [armed, setArmed] = useState(false);
  const [busy, setBusy] = useState(false), [error, setError] = useState("");
  const inputRevision = useRef(0), inFlight = useRef(false), mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; inputRevision.current++; };
  }, [workspace]);
  function prepared(value: unknown) {
    const result = value as ExplorationPreparation;
    if (!result || result.workspaceId !== workspace || !result.definitionHash || !Array.isArray(result.deviceIds) || !result.deviceApps || !result.goalSpec)
      throw new Error("目标准备结果缺少当前工作区与版本身份。");
    return result;
  }
  function started(value: unknown) {
    const run = value as Run;
    if (!run || run.workspaceId !== workspace || run.kind !== "exploration" || !run.runId) throw new Error("运行结果缺少当前工作区身份。");
    return run;
  }
  async function dispatchStart() {
    if (!preparation || !online || inFlight.current) return;
    const visit = inputRevision.current;
    inFlight.current = true; setBusy(true); setArmed(false); setError("");
    const run = await perform(async () => {
      try {
        const value = started(await call("explore.start", workspace, {
          definitionHash: preparation.definitionHash,
        }));
        return value;
      } catch (cause) {
        if (mounted.current && visit === inputRevision.current) setError(taskErrorMessage(cause));
        throw cause;
      }
    });
    inFlight.current = false;
    if (mounted.current) { setBusy(false); if (run) openRun(run); }
  }
  useEffect(() => { if (armed && preparation && !busy) void dispatchStart(); }, [armed, preparation, busy, online]);
  async function submit(form: FormData) {
    if (busy || inFlight.current) return;
    let params: MethodParams<"explore.prepare">;
    try { params = goalExecutionParams(form); } catch (cause) { setError(cause instanceof Error ? cause.message : "目标输入无效。"); return; }
    const visit = inputRevision.current;
    inFlight.current = true; setBusy(true); setError(""); setArmed(false);
    const value = await perform(async () => {
      try {
        const result = prepared(await call("explore.prepare", workspace, params));
        return result;
      } catch (cause) {
        if (mounted.current && visit === inputRevision.current) setError(taskErrorMessage(cause));
        throw cause;
      }
    });
    inFlight.current = false;
    if (!mounted.current) return;
    setBusy(false);
    if (value && visit === inputRevision.current) {
      setPreparation(value);
      setArmed(true);
    } else if (value) setError("目标或设备已修改；原准备结果保留在引擎中，没有用旧目标启动运行。");
  }
  const form = <>
    <p className="muted">确认目标与设备后，让 AI 开始探索；探索结果不代表通过。</p>
    {!online && <p role="status">引擎未连接，不能发起新目标。<a href="#/settings?tab=engine" onClick={leaveEntry}>检查引擎设置</a>。</p>}
    {online && !devices.length && <p role="status">当前没有设备，需要先接入设备。<a href="#/devices" onClick={leaveEntry}>接入设备</a>。</p>}
    <p className="muted">AI 探索需要决策模型；按需看图还需视觉能力。<a href="#/settings?tab=models" onClick={leaveEntry}>检查模型设置</a>。固定用例可在<a href="#/overview" onClick={leaveEntry}>首页</a>运行。</p>
    <form onChange={event => {
      const name = (event.target as HTMLInputElement).name;
      if (!["goal", "devices", "vision", "options"].includes(name)) return;
      inputRevision.current++; setPreparation(undefined); setArmed(false);
      setDeviceIds(new FormData(event.currentTarget).getAll("devices").map(String));
    }} onSubmit={event => { event.preventDefault(); void submit(new FormData(event.currentTarget)); }}>
      <label>目标<textarea name="goal" required maxLength={4000} placeholder="例如：打开搜索，输入给定关键词并查看结果。" /></label>
      <DeviceChoices devices={devices} selected={deviceIds} allowUnready />
      <label className="check-label"><input name="vision" type="checkbox" />允许按需看图定位</label>
      <details><summary>输入数据与明确预期（可选）</summary><label>目标选项<textarea name="options" spellCheck={false} placeholder={'{"inputs":{"keyword":{"text":"摄影","replace":true}}}'} /></label>
        <p className="muted">inputs 提供具名原始输入；until 提供控件预期；web 指定 App 内页面及 DOM 预期。</p></details>
      {preparation && <p role="status">目标已就绪。{armed ? "准备启动…" : "尚未发起运行。"}</p>}
      <button type="submit" className="btn btn-primary" disabled={!online || busy || armed || !deviceIds.length}>{busy ? "正在处理目标…" : armed ? "准备启动…" : "让 AI 探索"}</button>
      {armed && <button type="button" className="btn btn-subtle" disabled={busy} onClick={() => setArmed(false)}>停止启动准备</button>}
    </form>
    {error && <p role="alert">{error}</p>}
    {error && <TaskErrorActions error={error} onNavigate={leaveEntry} />}
  </>;
  const card = <section className="card goal-card">
    <div className="section-header">
      <div>
        <span className="section-eyebrow">让 AI 探索</span>
        <h2>描述目标，让 AI 在设备上探索</h2>
        <p>明确预期才会形成检查；探索结果不代表通过。</p>
      </div>
    </div>
    {form}
  </section>;
  return embedded ? card : <div className="runs-page goal-page">
    <header className="page-header">
      <div className="page-header-copy">
        <span className="page-eyebrow">执行</span>
        <h1>让 AI 探索</h1>
        <p>用自然语言目标驱动设备探索，并保留原始操作路径。</p>
      </div>
    </header>
    {card}
  </div>;
}
