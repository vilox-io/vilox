import { useEffect, useRef, useState } from "react";
import { call } from "../bridge";
import { useStudio } from "../StudioContext";
import type { DebugCheckpoint, DebugStatus } from "../generated/protocol";
import { Badge, date, json } from "../components/ui";

export function Debug({ runId: requested = "" }: {runId?: string}) {
  const {workspace, runs, online, runActivity, perform} = useStudio();
  const [chosen, setChosen] = useState(requested);
  const runId = chosen || requested;
  const [status, setStatus] = useState<DebugStatus>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [revision, setRevision] = useState(0);
  const scope = useRef(0), mutation = useRef(false);
  useEffect(() => {
    const visit = ++scope.current;
    setStatus(undefined); setError(""); setBusy(false); mutation.current=false;
    return () => { if (scope.current === visit) scope.current++; };
  }, [workspace, runId, online]);
  useEffect(() => {
    if (!online || !runId) return;
    let active = true;
    void call("debug.status",workspace,{runId}).then(value => {
      if (active) {setStatus(value);setError("");}
    }).catch(cause => {if (active) setError(cause instanceof Error ? cause.message : "调试状态读取失败");});
    return () => {active=false;};
  }, [workspace,runId,online,runActivity[runId],revision]);
  async function resume(checkpoint: DebugCheckpoint, mode: "step" | "continue") {
    if (!online || mutation.current || checkpoint.runId !== runId || checkpoint.status !== "paused") return;
    const visit = scope.current;
    mutation.current=true;setBusy(true);setError("");
    try {
      const value = await call("debug.resume",workspace,{runId,attemptId:checkpoint.attemptId,checkpointId:checkpoint.checkpointId,mode});
      if (value.runId !== runId || value.attemptId !== checkpoint.attemptId || value.checkpointId !== checkpoint.checkpointId || value.mode !== mode || !value.resumed)
        throw new Error("放行回执与原 checkpoint 不一致");
    } catch(cause) {
      if (visit === scope.current) setError(cause instanceof Error ? cause.message : "放行请求失败");
    } finally {
      if (visit === scope.current) {mutation.current=false;setBusy(false);setRevision(value => value+1);}
    }
  }
  return <section className="panel" aria-label="SDK 调试门禁">
    <h2>SDK 操作断点</h2>
    <p className="muted">运行创建时开启调试，Engine 会在每个真实 SDK 操作前暂停。这里不能暂停任意 JavaScript；单步仅放行当前尝试的一项操作。</p>
    <label>调试运行<select aria-label="调试运行" value={runId} disabled={!online || busy} onChange={event => setChosen(event.target.value)}>
      <option value="">选择运行</option>{runId && !runs.some(run => run.runId === runId) && <option value={runId}>{runId}（链接指定）</option>}
      {runs.map(run => <option key={run.runId} value={run.runId}>{run.runId} · {run.lifecycle}</option>)}</select></label>
    <div className="actions"><button disabled={!online || !runId || busy} onClick={() => setRevision(value => value+1)}>只读刷新断点</button>
      <button disabled={!online || !runId || busy} className="danger" onClick={() => void perform(() => call("run.cancel",workspace,{runId}),"已请求停止运行。")}>请求停止此运行</button></div>
    {!online && <p role="status">执行引擎连接尚未就绪，暂时无法读取或放行操作。</p>}
    {error && <p role="alert">{error}</p>}
    {status?.runId === runId && <>
      <p role="status">{status.enabled ? "此运行已开启 SDK 调试" : "此运行未开启调试，不能事后插入断点"}</p>
      {status.checkpoints.map(checkpoint => <article className="check-card" key={checkpoint.checkpointId} data-checkpoint={checkpoint.checkpointId}>
        <div className="panel-heading"><strong>{checkpoint.operation}</strong><Badge state={checkpoint.status}>{checkpoint.status}</Badge></div>
        <p><code>{checkpoint.attemptId}</code> · {date(checkpoint.createdAt)} · {checkpoint.mode}</p>
        <pre>{json(checkpoint.params)}</pre>
        <div className="actions"><button disabled={!online || busy || checkpoint.status!=="paused"} onClick={() => void resume(checkpoint,"step")}>单步放行此操作</button>
          <button disabled={!online || busy || checkpoint.status!=="paused"} onClick={() => void resume(checkpoint,"continue")}>继续此尝试</button></div>
        <p className="muted">继续仅影响此 attempt，其他设备和尝试的断点保持原状态。</p>
      </article>)}
      {!status.checkpoints.length && <p>尚无 SDK checkpoint；这不表示设备输入已经完成。</p>}
    </>}
  </section>;
}
