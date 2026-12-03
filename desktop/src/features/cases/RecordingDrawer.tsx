import { useEffect, useRef, useState } from "react";
import { ArrowLeft, CircleDot, Home, Keyboard, Play, Square } from "lucide-react";
import { Button, Drawer, Field, toast } from "../../ui";
import {
  startCaseRecording,
  stopCaseRecording,
  watchCaseRecording,
  type CaseRecordingState,
} from "../../recording-client";
import { caseApi, deviceName, type DeviceLite, type DeviceObservation } from "./api";
import { DeviceShot } from "./DeviceShot";

export function RecordingDrawer({
  open,
  onClose,
  workspace,
  online,
  devices,
  path,
  fromStep,
  onFinished,
}: {
  open: boolean;
  onClose: () => void;
  workspace: string;
  online: boolean;
  devices: DeviceLite[];
  path: string;
  fromStep?: number;
  onFinished: (path: string, source: string) => void;
}) {
  const [deviceId, setDeviceId] = useState(devices[0]?.deviceId ?? "");
  const [recordingId, setRecordingId] = useState("");
  const [state, setState] = useState<CaseRecordingState>("recording");
  const [observation, setObservation] = useState<DeviceObservation>();
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const polling = useRef(false);

  function close() {
    if (recordingId) void stop();
    else onClose();
  }

  useEffect(() => {
    if (!open) return;
    setRecordingId("");
    setState("recording");
    setObservation(undefined);
    setText("");
    setError("");
    setDeviceId(current => devices.some(device => device.deviceId === current)
      ? current
      : devices[0]?.deviceId ?? "");
  }, [open, devices]);

  useEffect(() => {
    if (!open || !recordingId) return;
    let active = true;
    let dispose: (() => void) | undefined;
    void watchCaseRecording(workspace, recordingId, update => {
      if (!active) return;
      setState(update.state);
      if (update.state === "failed") setError(update.error ?? "前缀步骤执行失败");
    }).then(value => {
      if (active) dispose = value;
      else value();
    }).catch(cause => {
      if (active) setError(cause instanceof Error ? cause.message : "无法读取录制状态");
    });
    return () => {
      active = false;
      dispose?.();
    };
  }, [open, recordingId, workspace]);

  useEffect(() => {
    if (!open || !recordingId) return;
    let active = true;
    async function refresh() {
      if (!active || polling.current) return;
      polling.current = true;
      try {
        const next = await caseApi.observe(workspace, deviceId);
        if (active) setObservation(next);
      } catch (cause) {
        if (active) setError(cause instanceof Error ? cause.message : "读取设备画面失败");
      } finally {
        polling.current = false;
      }
    }
    void refresh();
    const timer = window.setInterval(() => void refresh(), 1200);
    return () => {
      active = false;
      window.clearInterval(timer);
    };
  }, [open, recordingId, workspace, deviceId]);

  async function start() {
    if (!deviceId || busy || !online) return;
    setBusy(true);
    setError("");
    try {
      const result = await startCaseRecording(workspace, {
        deviceId,
        path,
        ...(fromStep === undefined ? {} : { fromStep }),
      });
      setRecordingId(result.recordingId);
      setState(result.state);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "开始录制失败");
    } finally {
      setBusy(false);
    }
  }

  async function stop() {
    if (!recordingId || busy) return;
    setBusy(true);
    setError("");
    try {
      const result = await stopCaseRecording(workspace, recordingId);
      setRecordingId("");
      onFinished(result.path, result.source);
      onClose();
      if (result.skipped.length) {
        toast(`${result.skipped.length} 个操作未录成代码：${result.skipped.map(item => `${item.action}（${item.reason}）`).join("、")}`, "info");
      }
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "结束录制失败");
    } finally {
      setBusy(false);
    }
  }

  async function act(action: Record<string, unknown>) {
    if (!recordingId || busy || state !== "recording") return;
    setBusy(true);
    setError("");
    try {
      await caseApi.act(workspace, deviceId, action);
      window.setTimeout(() => {
        void caseApi.observe(workspace, deviceId).then(setObservation).catch(() => undefined);
      }, 350);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "设备操作失败");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Drawer
      open={open}
      onClose={close}
      title={fromStep === undefined ? "录制用例" : "从这一步后补录"}
      width={620}
      footer={
        <>
          <span className="case-footer-hint">{path}</span>
          <Button variant="secondary" onClick={close} disabled={busy}>关闭</Button>
          {recordingId
            ? <Button variant="primary" icon={<Square size={16} strokeWidth={1.75} />} disabled={busy || state === "preparing"} disabledReason={state === "preparing" ? "前缀步骤执行中" : undefined} onClick={() => void stop()}>{busy ? "保存中…" : state === "preparing" ? "准备中…" : "结束并保存"}</Button>
            : <Button variant="primary" icon={<CircleDot size={16} strokeWidth={1.75} />} disabled={!online || !deviceId || busy} disabledReason={!online ? "引擎未连接" : !deviceId ? "先选择设备" : undefined} onClick={() => void start()}>{busy ? "开始中…" : "开始录制"}</Button>}
        </>
      }
    >
      <div className="case-drawer-stack">
        {devices.length ? (
          <Field label="设备">
            <select value={deviceId} disabled={Boolean(recordingId)} onChange={event => setDeviceId(event.target.value)}>
              {devices.map(device => <option key={device.deviceId} value={device.deviceId}>{deviceName(device)}</option>)}
            </select>
          </Field>
        ) : <p className="case-muted-line">没有可用设备。请先在设备页连接或准备设备。</p>}
        {!recordingId && (
          <div className="case-record-note">
            <CircleDot size={16} strokeWidth={1.75} />
            <span>
              {fromStep === undefined
                ? "开始后在这台设备上操作，结束时写入当前用例。"
                : "先执行到所选步骤，再开始记录新的操作。"}
            </span>
          </div>
        )}
        {error && <p className="case-error-text" role="alert">{error}</p>}
        {recordingId && state === "preparing" && (
          <p className="case-muted-line">正在执行前缀步骤，完成后自动开始录制。</p>
        )}
        {recordingId && observation && (
          <>
            <DeviceShot
              screenshot={observation.screenshot}
              appId={observation.appId}
              onTap={point => void act({ action: "tap", x: point.x, y: point.y })}
            />
            <div className="case-record-controls">
              <Button size="sm" variant="secondary" icon={<ArrowLeft size={16} strokeWidth={1.75} />} disabled={busy || state !== "recording"} onClick={() => void act({ action: "back" })}>返回</Button>
              <Button size="sm" variant="secondary" icon={<Home size={16} strokeWidth={1.75} />} disabled={busy || state !== "recording"} onClick={() => void act({ action: "home" })}>主屏</Button>
            </div>
            <div className="case-record-text">
              <input
                value={text}
                placeholder="输入文本"
                onChange={event => setText(event.target.value)}
                onKeyDown={event => {
                  if (event.key !== "Enter" || !text.trim()) return;
                  event.preventDefault();
                  void act({ action: "type", text });
                  setText("");
                }}
              />
              <Button
                size="sm"
                variant="secondary"
                icon={<Keyboard size={16} strokeWidth={1.75} />}
                disabled={busy || state !== "recording" || !text.trim()}
                onClick={() => {
                  void act({ action: "type", text });
                  setText("");
                }}
              >输入</Button>
            </div>
          </>
        )}
        {recordingId && !observation && !error && (
          <div className="case-picker-placeholder">
            <Play size={24} strokeWidth={1.75} />
            <strong>正在等待设备画面</strong>
            <p>录制已经开始的步骤会原样写回用例。</p>
          </div>
        )}
      </div>
    </Drawer>
  );
}
