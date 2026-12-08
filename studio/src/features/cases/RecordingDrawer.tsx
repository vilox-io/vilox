import { useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import { ArrowLeft, CircleDot, Home, Keyboard, Square } from "lucide-react";
import { Button, Drawer, Field, toast } from "../../ui";
import {
  startCaseRecording,
  stopCaseRecording,
  watchCaseRecording,
  type CaseRecordingState,
} from "../../recording-client";
import { actOnDevice } from "../device/contracts";
import { deviceName } from "../../device-display";
import type { CaseStep, DeviceLite } from "./api";
import { Preview } from "../../Preview";
import { canvasPoint } from "../../geometry";

export function RecordingDrawer({
  open,
  onClose,
  workspace,
  online,
  devices,
  path,
  steps,
  onFinished,
  subscribeEngineEvents,
}: {
  open: boolean;
  onClose: () => void;
  workspace: string;
  online: boolean;
  devices: DeviceLite[];
  path: string;
  steps: CaseStep[];
  onFinished: (path: string) => void;
  subscribeEngineEvents: (listener: (event: { kind?: string; data?: unknown }) => void) => () => void;
}) {
  const [deviceId, setDeviceId] = useState(devices[0]?.deviceId ?? "");
  const [selectedStep, setSelectedStep] = useState<number>();
  const [recordingId, setRecordingId] = useState("");
  const [state, setState] = useState<CaseRecordingState>("recording");
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [screenSize, setScreenSize] = useState<[number, number]>([0, 0]);
  const fromStep = selectedStep ?? steps.at(-1)?.index;
  const startDisabledReason = !online
    ? "引擎未连接"
    : !deviceId
      ? "先选择设备"
      : fromStep === undefined
        ? "用例没有可补录的线性操作"
        : undefined;
  const stage = useRef<HTMLDivElement>(null);
  const gesture = useRef<{
    pointerId: number;
    startX: number;
    startY: number;
    startedAt: number;
    point: { x: number; y: number };
  } | undefined>(undefined);

  function close() {
    if (recordingId) void stop();
    else onClose();
  }

  useEffect(() => {
    if (!open) return;
    setSelectedStep(undefined);
    setRecordingId("");
    setState("recording");
    setText("");
    setError("");
    setScreenSize([0, 0]);
  }, [open]);

  useEffect(() => {
    if (!open || recordingId || busy) return;
    setDeviceId(current => devices.some(device => device.deviceId === current)
      ? current
      : devices[0]?.deviceId ?? "");
  }, [open, devices, recordingId, busy]);

  useEffect(() => {
    if (!open || !recordingId) return;
    let active = true;
    const dispose = watchCaseRecording(recordingId, update => {
      if (!active) return;
      setState(update.state);
      if (update.state === "failed") setError(update.error ?? "前缀步骤执行失败");
    }, subscribeEngineEvents);
    return () => {
      active = false;
      dispose();
    };
  }, [open, recordingId, subscribeEngineEvents]);

  async function start() {
    if (!deviceId || busy || !online || fromStep === undefined) return;
    setBusy(true);
    setError("");
    try {
      const result = await startCaseRecording(workspace, {
        deviceId,
        path,
        fromStep,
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
      onFinished(result.path);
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
      await actOnDevice(workspace, deviceId, action);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "设备操作失败");
    } finally {
      setBusy(false);
    }
  }

  function pointFromEvent(clientX: number, clientY: number) {
    const canvas = stage.current?.querySelector<HTMLCanvasElement>("canvas.preview-media");
    if (!canvas || !screenSize[0] || !screenSize[1]) return null;
    const rect = canvas.getBoundingClientRect();
    return canvasPoint(clientX, clientY, rect, screenSize);
  }

  function pointerDown(event: ReactPointerEvent<HTMLDivElement>) {
    if (event.button !== 0) return;
    const point = pointFromEvent(event.clientX, event.clientY);
    if (!point) return;
    event.preventDefault();
    event.currentTarget.setPointerCapture(event.pointerId);
    gesture.current = {
      pointerId: event.pointerId,
      startX: event.clientX,
      startY: event.clientY,
      startedAt: performance.now(),
      point,
    };
  }

  function pointerUp(event: ReactPointerEvent<HTMLDivElement>) {
    const active = gesture.current;
    if (!active || active.pointerId !== event.pointerId) return;
    gesture.current = undefined;
    event.preventDefault();
    try {
      if (event.currentTarget.hasPointerCapture(event.pointerId))
        event.currentTarget.releasePointerCapture(event.pointerId);
    } catch {
      // Capture may already be released when the pointer leaves mid-gesture.
    }
    const end = pointFromEvent(event.clientX, event.clientY);
    if (!end) return;
    const distance = Math.hypot(event.clientX - active.startX, event.clientY - active.startY);
    const elapsed = performance.now() - active.startedAt;
    if (distance < 8) {
      void act(elapsed >= 550
        ? { action: "longPress", x: active.point.x, y: active.point.y }
        : { action: "tap", x: active.point.x, y: active.point.y });
    } else {
      void act({
        action: "swipe",
        x: active.point.x,
        y: active.point.y,
        to: `${end.x},${end.y}`,
      });
    }
  }

  return (
    <Drawer
      open={open}
      onClose={close}
      title="补录操作"
      width={620}
      footer={
        <>
          <span className="case-footer-hint">{path}</span>
          <Button variant="secondary" onClick={close} disabled={busy}>关闭</Button>
          {recordingId
            ? <Button variant="primary" icon={<Square size={16} strokeWidth={1.75} />} disabled={busy || state === "preparing"} disabledReason={state === "preparing" ? "前缀步骤执行中" : undefined} onClick={() => void stop()}>{busy ? "保存中…" : state === "preparing" ? "准备中…" : "结束并保存"}</Button>
            : <Button variant="primary" icon={<CircleDot size={16} strokeWidth={1.75} />} disabled={busy} disabledReason={startDisabledReason} onClick={() => void start()}>{busy ? "开始中…" : "开始录制"}</Button>}
        </>
      }
    >
      <div className="case-drawer-stack">
        {devices.length ? (
          <Field label="设备">
            <select value={deviceId} disabled={Boolean(recordingId) || busy} onChange={event => setDeviceId(event.target.value)}>
              {devices.map(device => <option key={device.deviceId} value={device.deviceId}>{deviceName(device)}</option>)}
            </select>
          </Field>
        ) : <p className="case-muted-line">没有可用设备。请先在设备页连接或准备设备。</p>}
        {!recordingId && (steps.length > 0 ? (
          <Field label="在所选操作之后补录" hint="设备先回放到所选操作，然后开始录制。">
            <select value={fromStep} disabled={busy} onChange={event => setSelectedStep(Number(event.target.value))}>
              {steps.map(step => (
                <option key={step.index} value={step.index}>
                  {step.index + 1}. {step.operation}{step.target ? ` ${step.target}` : ""}
                </option>
              ))}
            </select>
          </Field>
        ) : (
          <p className="case-muted-line">用例没有可补录的线性操作。</p>
        ))}
        {error && <p className="case-error-text" role="alert">{error}</p>}
        {recordingId && state === "preparing" && (
          <p className="case-muted-line">正在执行前缀步骤，完成后自动开始录制。</p>
        )}
        {recordingId && (
          <>
            <div className="case-record-live" ref={stage}>
              <div
                className="case-device-frame is-tappable"
                style={{
                  aspectRatio: screenSize[0] ? `${screenSize[0]} / ${screenSize[1]}` : "9 / 19.5",
                  width: screenSize[0] ? `min(100%, calc(54vh * ${screenSize[0] / screenSize[1]}))` : "min(100%, 240px)",
                }}
                onPointerDown={pointerDown}
                onPointerUp={pointerUp}
                onPointerCancel={() => { gesture.current = undefined; }}
              >
                <Preview
                  key={`${workspace}:${deviceId}:${recordingId}`}
                  workspace={workspace}
                  deviceId={deviceId}
                  onGeometry={(width, height) => setScreenSize([width, height])}
                />
              </div>
            </div>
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
      </div>
    </Drawer>
  );
}
