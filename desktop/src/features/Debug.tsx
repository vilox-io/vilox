import { useEffect, useRef, useState } from "react";
import { RefreshCw } from "lucide-react";
import { call } from "../bridge";
import { useStudio } from "../StudioContext";
import type { DebugCheckpoint, DebugStatus } from "../generated/protocol";
import { Badge, Button } from "../ui";
import { date, json } from "../components/ui";

function checkpointTone(status: DebugCheckpoint["status"]): "ok" | "warn" | "err" | "info" | "muted" {
  return status === "paused" ? "warn" : status === "released" ? "ok" : status === "cancelled" ? "muted" : "err";
}
const checkpointLabels: Record<DebugCheckpoint["status"], string> = {
  paused: "等待放行",
  released: "已放行",
  cancelled: "已取消",
  unavailable: "不可用",
};

export function Debug({ runId: requested = "" }: { runId?: string }) {
  const { workspace, online, runActivity } = useStudio();
  const runId = requested;
  const [status, setStatus] = useState<DebugStatus>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [revision, setRevision] = useState(0);
  const scope = useRef(0), mutation = useRef(false);
  useEffect(() => {
    const visit = ++scope.current;
    setStatus(undefined); setError(""); setBusy(false); mutation.current = false;
    return () => { if (scope.current === visit) scope.current++; };
  }, [workspace, runId, online]);
  useEffect(() => {
    if (!online || !runId) return;
    let active = true;
    void call("debug.status", workspace, { runId }).then(value => {
      if (active) { setStatus(value); setError(""); }
    }).catch(cause => { if (active) setError(cause instanceof Error ? cause.message : "调试状态读取失败"); });
    return () => { active = false; };
  }, [workspace, runId, online, runActivity[runId], revision]);
  async function resume(checkpoint: DebugCheckpoint, mode: "step" | "continue") {
    if (!online || mutation.current || checkpoint.runId !== runId || checkpoint.status !== "paused") return;
    const visit = scope.current;
    mutation.current = true; setBusy(true); setError("");
    try {
      const value = await call("debug.resume", workspace, { runId, attemptId: checkpoint.attemptId, checkpointId: checkpoint.checkpointId, mode });
      if (value.runId !== runId || value.attemptId !== checkpoint.attemptId || value.checkpointId !== checkpoint.checkpointId || value.mode !== mode || !value.resumed)
        throw new Error("断点放行结果不一致");
    } catch (cause) {
      if (visit === scope.current) setError(cause instanceof Error ? cause.message : "放行请求失败");
    } finally {
      if (visit === scope.current) { mutation.current = false; setBusy(false); setRevision(value => value + 1); }
    }
  }
  if (status?.enabled === false) return null;
  return <section className="run-debug" id="run-debug" aria-label="调试断点">
    <div className="run-section-heading">
      <h2>断点</h2>
      <Button
        size="sm"
        variant="ghost"
        icon={<RefreshCw size={16} strokeWidth={1.75} />}
        disabled={!online || !runId || busy}
        onClick={() => setRevision(value => value + 1)}
      >刷新</Button>
    </div>
    {!online && <p className="run-muted">引擎未连接，暂不能读取断点。</p>}
    {error && <p className="run-warning-text" role="alert">{error}</p>}
    {status?.runId === runId && <>
      <p className="run-muted">{status.enabled ? "此运行已开启调试。" : "此运行未开启调试，不能事后插入断点。"}</p>
      {status.checkpoints.map(checkpoint => <article className="run-checkpoint" key={checkpoint.checkpointId} data-checkpoint={checkpoint.checkpointId}>
        <div className="run-checkpoint-head">
          <strong>{checkpoint.operation}</strong>
          <Badge tone={checkpointTone(checkpoint.status)}>{checkpointLabels[checkpoint.status]}</Badge>
        </div>
        <small><code>{checkpoint.attemptId}</code> · {date(checkpoint.createdAt)} · {checkpoint.mode}</small>
        <details><summary>参数</summary><pre>{json(checkpoint.params)}</pre></details>
        <div className="run-inline-actions">
          <Button size="sm" variant="secondary" disabled={!online || busy || checkpoint.status !== "paused"} onClick={() => void resume(checkpoint, "step")}>单步</Button>
          <Button size="sm" variant="secondary" disabled={!online || busy || checkpoint.status !== "paused"} onClick={() => void resume(checkpoint, "continue")}>继续</Button>
        </div>
      </article>)}
      {!status.checkpoints.length && <p className="run-empty-line">还没有断点。</p>}
    </>}
  </section>;
}
