import { useState } from "react";
import { Pause, Play, StepForward } from "lucide-react";
import { Button, toast } from "../ui";
import { useStudio } from "../StudioContext";
import { caseApi, type CasePlatform, type DeviceLite } from "./cases/api";
import { DeviceChoices } from "./cases/DeviceChoices";

export function Debug({ runId: initialRunId = "", path = "", platforms }: { runId?: string; path?: string; platforms?: CasePlatform[] }) {
  const { workspace, online, devices, openRun } = useStudio();
  const [runId, setRunId] = useState(initialRunId);
  const [deviceIds, setDeviceIds] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [action, setAction] = useState("");

  async function step(next: "pause" | "continue" | "next") {
    if (!runId || busy) return;
    setBusy(true);
    setError("");
    setAction(next);
    try {
      await caseApi.runStep(workspace, runId, next);
      toast(next === "next" ? "已执行下一步" : next === "pause" ? "已暂停" : "已继续", "ok");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "单步操作失败");
    } finally {
      setBusy(false);
      setAction("");
    }
  }

  async function start() {
    if (!path || !deviceIds.length || busy) return;
    setBusy(true);
    setError("");
    try {
      const result = await caseApi.runStart(workspace, path, deviceIds);
      setRunId(result.runId);
      await caseApi.runStep(workspace, result.runId, "pause");
      toast("单步调试已开始", "ok");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "开始单步调试失败");
    } finally {
      setBusy(false);
    }
  }

  const list = devices as unknown as DeviceLite[];
  return (
    <div className="case-debug">
      {path && !runId && (
        <>
          <p className="case-drawer-copy">选择一台设备，启动运行后立即暂停，再用下一步推进。</p>
          <DeviceChoices
            devices={list}
            selected={deviceIds}
            multiple={false}
            platforms={platforms}
            onChange={setDeviceIds}
          />
          <div className="case-inline-actions">
            <Button
              variant="primary"
              size="sm"
              icon={<Play size={16} strokeWidth={1.75} />}
              disabled={!online || !deviceIds.length || busy}
              disabledReason={!online ? "引擎未连接" : !deviceIds.length ? "先选择设备" : undefined}
              onClick={() => void start()}
            >
              {busy && !runId ? "启动中…" : "开始并暂停"}
            </Button>
          </div>
        </>
      )}
      {runId ? (
        <>
          <div className="case-debug-run">
            <span>运行</span>
            <code>{runId}</code>
            <button type="button" className="case-link" onClick={() => openRun(runId)}>查看运行</button>
          </div>
          <div className="case-inline-actions">
            <Button size="sm" icon={<Pause size={16} strokeWidth={1.75} />} disabled={!online || busy} onClick={() => void step("pause")}>{busy && action === "pause" ? "暂停中…" : "暂停"}</Button>
            <Button size="sm" icon={<Play size={16} strokeWidth={1.75} />} disabled={!online || busy} onClick={() => void step("continue")}>{busy && action === "continue" ? "继续中…" : "继续"}</Button>
            <Button size="sm" variant="primary" icon={<StepForward size={16} strokeWidth={1.75} />} disabled={!online || busy} onClick={() => void step("next")}>{busy && action === "next" ? "执行中…" : "下一步"}</Button>
          </div>
        </>
      ) : !path ? (
        <p className="case-muted-line">此运行没有可用的单步调试记录。</p>
      ) : null}
      {error && <p className="case-error-text" role="alert">{error}</p>}
    </div>
  );
}
