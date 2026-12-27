import { useEffect, useRef, useState } from "react";
import { ArrowLeft, CircleDot, Home, Keyboard, Square } from "lucide-react";
import { Button, Drawer, Field, toast } from "../../ui";
import {
  applyCaseRecordingEvent,
  discardCaseRecording,
  startCaseRecording,
  stopCaseRecording,
  useCaseRecordings,
  type CaseRecordingState,
} from "../../recording-client";
import { actOnDevice } from "../device/contracts";
import { deviceName } from "../../device-display";
import type { CaseStep, DeviceLite } from "./api";
import { Preview, type PreviewSize } from "../../Preview";

export function RecordingDrawer({
  onClose,
  workspace,
  online,
  devices,
  path,
  version,
  steps,
  onFinished,
  subscribeEngineEvents,
}: {
  onClose: () => void;
  workspace: string;
  online: boolean;
  devices: DeviceLite[];
  path: string;
  version: string;
  steps: CaseStep[];
  onFinished: () => void;
  subscribeEngineEvents: (listener: (event: { kind?: string; data?: unknown }) => void) => () => void;
}) {
  const [deviceId, setDeviceId] = useState(devices[0]?.deviceId ?? "");
  const [selectedStep, setSelectedStep] = useState<number>();
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [preview, setPreview] = useState<PreviewSize>();
  const recordings = useCaseRecordings();
  const pathRecordings = recordings.filter(item =>
    item.workspaceId === workspace
    && item.path === path
  );
  const recording = pathRecordings.find(item => item.deviceId === deviceId) ?? pathRecordings[0];
  const activeDeviceId = recording?.deviceId ?? deviceId;
  const recordingId = recording?.recordingId ?? "";
  const state: CaseRecordingState = recording?.state ?? "recording";
  const stopping = Boolean(recording?.stopping);
  const errorText = error || recording?.error || (state === "failed" ? "前缀步骤执行失败" : "");
  const fromStep = selectedStep ?? steps.at(-1)?.index;
  const startDisabledReason = !online
    ? "引擎未连接"
    : !deviceId
      ? "先选择设备"
      : fromStep === undefined
        ? "用例没有可补录的线性操作"
        : undefined;
  const mounted = useRef(true);
  const actionsEnabled = useRef(false);
  const ownedRecording = useRef("");
  const canAct = !!recordingId && online && !busy && !stopping && state === "recording" && preview?.ready === true;
  actionsEnabled.current = canAct;

  function close() {
    if (recording) void stop("discard");
    else onClose();
  }

  useEffect(() => {
    if (!recording || busy) return;
    setDeviceId(recording.deviceId);
  }, [recording?.recordingId, recording?.deviceId, busy]);

  useEffect(() => {
    if (recordingId || busy) return;
    setDeviceId(current => devices.some(device => device.deviceId === current)
      ? current
      : devices[0]?.deviceId ?? "");
  }, [devices, recordingId, busy]);

  useEffect(() => {
    return subscribeEngineEvents(applyCaseRecordingEvent);
  }, [subscribeEngineEvents]);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      discardCaseRecording(workspace, ownedRecording.current);
    };
  }, [workspace]);

  async function start() {
    if (!deviceId || busy || !online || fromStep === undefined) return;
    actionsEnabled.current = false;
    setBusy(true);
    setError("");
    try {
      const result = await startCaseRecording(workspace, {
        deviceId,
        path,
        expectedVersion: version,
        fromStep,
      });
      if (mounted.current) ownedRecording.current = result.recordingId;
      else discardCaseRecording(workspace, result.recordingId);
    } catch (cause) {
      if (mounted.current) setError(cause instanceof Error ? cause.message : "开始录制失败");
    } finally {
      if (mounted.current) setBusy(false);
    }
  }

  async function stop(action: "save" | "discard") {
    if (!recording || busy || recording.stopping) return;
    actionsEnabled.current = false;
    setBusy(true);
    setError("");
    try {
      const result = await stopCaseRecording(recording.workspaceId, recording.recordingId, action);
      if (!mounted.current) return;
      if (result.saved) onFinished();
      onClose();
      if (action === "save" && result.skipped.length) {
        toast(`${result.skipped.length} 个操作未录成代码：${result.skipped.map(item => `${item.action}（${item.reason}）`).join("、")}`, "info");
      }
    } catch (cause) {
      if (mounted.current) setError(cause instanceof Error ? cause.message : "结束录制失败");
    } finally {
      if (mounted.current) setBusy(false);
    }
  }

  async function act(action: Record<string, unknown>) {
    if (!actionsEnabled.current || !recordingId) return;
    setBusy(true);
    setError("");
    try {
      await actOnDevice(workspace, activeDeviceId, action);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "设备操作失败");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Drawer
      open
      onClose={close}
      title="补录操作"
      width={620}
      footer={
        <>
          <span className="case-footer-hint">{path}</span>
          <Button variant="secondary" onClick={close} disabled={busy || stopping}>关闭</Button>
          {recordingId
            ? <Button variant="primary" icon={<Square size={16} strokeWidth={1.75} />} disabled={busy || stopping} disabledReason={stopping ? "正在停止录制" : undefined} onClick={() => void stop(state === "recording" ? "save" : "discard")}>{stopping ? "正在停止…" : busy ? "处理中…" : state === "preparing" ? "停止回放" : state === "failed" ? "结束录制" : "结束并保存"}</Button>
            : <Button variant="primary" icon={<CircleDot size={16} strokeWidth={1.75} />} disabled={busy} disabledReason={startDisabledReason} onClick={() => void start()}>{busy ? "开始中…" : "开始录制"}</Button>}
        </>
      }
    >
      <div className="case-drawer-stack">
        {devices.length ? (
          <Field label="设备">
            <select value={activeDeviceId} disabled={Boolean(recordingId) || busy || stopping} onChange={event => setDeviceId(event.target.value)}>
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
        {errorText && <p className="case-error-text" role="alert">{errorText}</p>}
        {recordingId && state === "preparing" && (
          <p className="case-muted-line">正在回放到所选步骤，完成后自动开始录制。停止回放将取消补录。</p>
        )}
        {recordingId && (
          <>
            <div className="case-record-live">
              <div
                className="case-device-frame"
                style={{
                  aspectRatio: preview ? `${preview.width} / ${preview.height}` : "9 / 19.5",
                  width: preview ? `min(100%, calc(54vh * ${preview.width / preview.height}))` : "min(100%, 240px)",
                }}
              >
                <Preview
                  key={`${workspace}:${activeDeviceId}:${recordingId}`}
                  workspace={workspace}
                  deviceId={activeDeviceId}
                  onGeometry={setPreview}
                  onAction={canAct ? act : undefined}
                />
              </div>
            </div>
            <div className="case-record-controls">
              <Button size="sm" variant="secondary" icon={<ArrowLeft size={16} strokeWidth={1.75} />} disabled={!canAct} onClick={() => void act({ action: "back" })}>返回</Button>
              <Button size="sm" variant="secondary" icon={<Home size={16} strokeWidth={1.75} />} disabled={!canAct} onClick={() => void act({ action: "home" })}>主屏</Button>
            </div>
            <div className="case-record-text">
              <input
                value={text}
                placeholder="输入文本"
                disabled={!canAct}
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
                disabled={!canAct || !text.trim()}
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
