import { useEffect, useRef, useState } from "react";
import { useStudio } from "../StudioContext";
import { call, StudioError, readOriginalRequest, requestReference, requestResultUnconfirmed, type StudioRequestReference } from "../bridge";
import { DeviceChoices } from "../components/ui";
import { parseEditorJSON } from "../editor-json";
import type { Device, ExplorationPreparation, MethodParams, Run, NetworkSession } from "../generated/protocol";
import type { Perform } from "../types";
import { TaskNetworkPreparation } from "./NetworkCapture";
import { TaskErrorActions, taskErrorMessage } from "./TaskErrorActions";

export function goalExecutionParams(form: FormData): MethodParams<"explore.prepare"> {
  const goal = String(form.get("goal") ?? "").trim(), deviceIds = form.getAll("devices").map(String);
  if (!goal || !deviceIds.length || deviceIds.some(id => !id) || new Set(deviceIds).size !== deviceIds.length) throw new Error("请填写目标并选择设备。");
  const options = parseEditorJSON(String(form.get("options") ?? "{}").trim() || "{}", "输入数据包含无法精确表示的数值；请将需要输入的数字保留为字符串。");
  if (!options || typeof options !== "object" || Array.isArray(options) || Object.keys(options).some(key => !["inputs", "until", "web"].includes(key))) throw new Error("目标选项只接受 inputs、until、web。");
  return { ...options, goal, deviceIds, allowVision: form.get("vision") === "on" } as MethodParams<"explore.prepare">;
}

export function GoalExecution({ workspace, devices, sessions, online, perform, openRun, initialDevices = [], embedded = false }: {
  workspace: string; devices: Device[]; sessions: NetworkSession[]; online: boolean; perform: Perform;
  openRun: (run: Run) => void; initialDevices?: string[]; embedded?: boolean;
}) {
  const { setDialog } = useStudio();
  const leaveEntry = () => setDialog(null);
  const storageKey = "vilox:goal-request:" + workspace;
  const [pending, setPending] = useState<StudioRequestReference>();
  const [storageError, setStorageError] = useState("");
  const [deviceIds, setDeviceIds] = useState(initialDevices);
  const [networkSessions, setNetworkSessions] = useState<Record<string, string>>({});
  const [networkReady, setNetworkReady] = useState(false);
  const [partialReady, setPartialReady] = useState(false);
  const [preparation, setPreparation] = useState<ExplorationPreparation>();
  const [armed, setArmed] = useState(false);
  const [busy, setBusy] = useState(false), [error, setError] = useState("");
  const preparationRequest = useRef<{ requestId: string; revision: number } | undefined>(undefined);
  const inputRevision = useRef(0), inFlight = useRef(false), mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    try {
      const raw = localStorage.getItem(storageKey);
      if (raw) {
        const value = JSON.parse(raw) as StudioRequestReference;
        if (!value || !["explore.prepare", "explore.start"].includes(value.method) || value.workspaceId !== workspace || (typeof value.requestId !== "string" || !value.requestId)) throw new Error("原目标请求定位信息无效，请保留并核查记录。");
        setPending(value);
      }
    } catch (cause) { setStorageError(cause instanceof Error ? cause.message : "原请求定位信息无法读取。"); }
    return () => { mounted.current = false; inputRevision.current++; };
  }, [workspace, storageKey]);
  function remember(reference?: StudioRequestReference) {
    if (reference) localStorage.setItem(storageKey, JSON.stringify(reference)); else localStorage.removeItem(storageKey);
    if (mounted.current) setPending(reference);
  }
  function prepared(value: unknown) {
    const result = value as ExplorationPreparation;
    if (!result || result.workspaceId !== workspace || !result.definitionHash || !Array.isArray(result.deviceIds) || !result.deviceApps || !result.goalSpec)
      throw new Error("目标准备回执缺少当前工作区与冻结身份；请读回原请求。");
    return result;
  }
  function started(value: unknown) {
    const run = value as Run;
    if (!run || run.workspaceId !== workspace || run.kind !== "exploration" || !run.runId) throw new Error("运行回执缺少当前工作区身份；请读回原提交。");
    return run;
  }
  async function dispatchStart(allowPartial = false) {
    if (!preparation || !online || pending || inFlight.current || !(networkReady || allowPartial && partialReady)) return;
    const visit = inputRevision.current;
    inFlight.current = true; setBusy(true); setArmed(false); setError("");
    const run = await perform(async () => {
      const reference = requestReference("explore.start", workspace);
      remember(reference);
      try {
        const value = started(await call("explore.start", workspace, {
          definitionHash: preparation.definitionHash,
          networkSessions: Object.fromEntries(preparation.deviceIds.flatMap(deviceId => networkSessions[deviceId] ? [[deviceId, networkSessions[deviceId]]] : [])),
        }, reference.requestId));
        remember();
        return value;
      } catch (cause) {
        if (mounted.current && visit === inputRevision.current) setError(taskErrorMessage(cause));
        if (!requestResultUnconfirmed(cause)) remember();
        throw cause;
      }
    });
    inFlight.current = false;
    if (mounted.current) { setBusy(false); if (run) openRun(run); }
  }
  useEffect(() => { if (armed && preparation && networkReady && !pending && !busy) void dispatchStart(); }, [armed, preparation, networkReady, pending, busy, online]);
  async function submit(form: FormData) {
    if (busy || pending || storageError || inFlight.current) return;
    let params: MethodParams<"explore.prepare">;
    try { params = goalExecutionParams(form); } catch (cause) { setError(cause instanceof Error ? cause.message : "目标输入无效。"); return; }
    const visit = inputRevision.current;
    inFlight.current = true; setBusy(true); setError(""); setArmed(false);
    const value = await perform(async () => {
      const reference = requestReference("explore.prepare", workspace);
      preparationRequest.current = { requestId: reference.requestId, revision: visit };
      remember(reference);
      try {
        const result = prepared(await call("explore.prepare", workspace, params, reference.requestId));
        remember();
        return result;
      } catch (cause) {
        if (mounted.current && visit === inputRevision.current) setError(taskErrorMessage(cause));
        if (!requestResultUnconfirmed(cause)) remember();
        throw cause;
      }
    });
    inFlight.current = false;
    if (!mounted.current) return;
    setBusy(false);
    if (value && visit === inputRevision.current) {
      setPreparation(value);
      setNetworkReady(false);
      setArmed(true);
    } else if (value) setError("目标或设备已修改；原准备结果保留在引擎中，没有用旧目标启动运行。");
  }
  async function readback() {
    if (busy || !pending) return;
    const original = pending, visit = inputRevision.current;
    setBusy(true); setError("");
    const value = await perform(async () => {
      try {
        const response = await readOriginalRequest(original);
        if (response.error?.code) {
          remember();
          throw new StudioError(response.error.code, response.error.message, response.error.data, original);
        }
        const result = original.method === "explore.start" ? started(response.result) : prepared(response.result);
        remember();
        return result;
      } catch (cause) {
        if (mounted.current && visit === inputRevision.current) setError(taskErrorMessage(cause));
        throw cause;
      }
    });
    if (!mounted.current) return;
    setBusy(false);
    if (!value) return;
    if ("runId" in value) openRun(value);
    else if (visit === inputRevision.current && preparationRequest.current?.requestId === original.requestId && preparationRequest.current.revision === inputRevision.current) {
      setPreparation(value); setNetworkReady(false); setArmed(false);
    } else {
      setPreparation(undefined); setArmed(false); setNetworkReady(false); setPartialReady(false);
      setError("原准备回执已确认；当前输入未使用该旧目标。请执行当前目标以重新核对冻结内容。");
    }
  }
  const form = <>
    <p className="muted">目标先冻结，再准备所选网络并完成必要系统授权，随后开始探索。明确预期才会成为检查，探索结束不等于业务通过。</p>
    {!online && <p role="status">执行引擎连接尚未就绪，不能发起新目标。<a href="#/settings?tab=engine" onClick={leaveEntry}>检查引擎设置</a>；原请求保留，连接恢复后可读回。</p>}
    {online && !devices.length && <p role="status">当前没有已发现的设备，探索需要明确目标设备。<a href="#/devices" onClick={leaveEntry}>接入与准备设备</a>。</p>}
    <p className="muted">目标探索需要分配决策模型；按需看图还需对应视觉能力。<a href="#/settings?tab=models" onClick={leaveEntry}>打开设置，检查模型用途</a>。固定用例可在<a href="#/overview" onClick={leaveEntry}>任务工作台</a>运行。</p>
    <form onChange={event => {
      const name = (event.target as HTMLInputElement).name;
      if (!["goal", "devices", "vision", "options"].includes(name)) return;
      inputRevision.current++; setPreparation(undefined); setArmed(false); setNetworkReady(false);
      setDeviceIds(new FormData(event.currentTarget).getAll("devices").map(String));
    }} onSubmit={event => { event.preventDefault(); void submit(new FormData(event.currentTarget)); }}>
      <label>探索目标<textarea name="goal" required maxLength={4000} placeholder="例如：打开搜索，输入给定关键词并查看结果。" /></label>
      <DeviceChoices devices={devices} selected={deviceIds} allowUnready />
      <label className="check-label"><input name="vision" type="checkbox" />允许按需看图定位</label>
      <details><summary>输入数据与明确预期（可选）</summary><label>目标选项<textarea name="options" spellCheck={false} placeholder={'{"inputs":{"keyword":{"text":"摄影","replace":true}}}'} /></label>
        <p className="muted">inputs 提供具名原始输入；until 提供控件预期；web 指定 App 内页面及 DOM 预期。</p></details>
      <TaskNetworkPreparation key={workspace + ":" + (preparation?.definitionHash ?? "unprepared")} workspace={workspace}
        definitionHash={preparation?.definitionHash ?? ""} devices={devices} deviceIds={deviceIds} sessions={sessions}
        selected={networkSessions} onSelect={(deviceId, sessionId) => { setNetworkSessions(before => ({ ...before, [deviceId]: sessionId })); setNetworkReady(false); }}
        online={online} perform={perform} deviceApps={preparation?.deviceApps ?? {}} frozenApps onReady={(ready, partial) => { setNetworkReady(ready && !partial); setPartialReady(ready && partial); }} />
      {preparation && <p role="status">目标已冻结。{armed ? networkReady ? "准备启动…" : "等待所选网络权限；完成后自动启动本次目标。" : "尚未发起运行。"}</p>}
      <button type="submit" className="primary" disabled={!online || busy || !!pending || !!storageError || armed || !deviceIds.length}>{busy ? "正在处理目标…" : armed ? "等待网络准备" : "执行目标"}</button>
      {armed && partialReady && <button type="button" className="primary" disabled={busy || !!pending} onClick={() => void dispatchStart(true)}>运行并记录未就绪设备</button>}
      {armed && <button type="button" disabled={busy} onClick={() => setArmed(false)}>停止启动准备</button>}
    </form>
    {pending && <p role="status">原提交回执待确认 <button type="button" disabled={!online || busy} onClick={() => void readback()}>读回原提交</button></p>}
    {(error || storageError) && <p role="alert">{error || storageError}</p>}
    {error && <TaskErrorActions error={error} onNavigate={leaveEntry} />}
  </>;
  return embedded ? form : <details><summary>直接执行当前 App 的目标</summary>{form}</details>;
}
