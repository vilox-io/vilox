import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
  type PointerEvent as ReactPointerEvent,
  type WheelEvent,
} from "react";
import {
  ArrowLeft,
  CircleDot,
  ClipboardCopy,
  Home,
  Keyboard,
  Layers3,
  MousePointer2,
  RadioTower,
  RefreshCw,
  RotateCw,
  ScanSearch,
  ShieldAlert,
  Volume1,
  Volume2,
} from "lucide-react";
import { useStudio } from "../../StudioContext";
import { call } from "../../bridge";
import { canvasPoint } from "../../geometry";
import type {
  Device,
  Hold,
  NativeInput,
  Observation,
  PreparationSummary,
} from "../../generated/protocol";
import { canInput, canObserve, deviceLabel } from "../../device-state";
import {
  captureNativeSelection,
  nativeNodes,
  rebindNativeSelection,
  selectedNativeNode,
  type NativeSelection,
} from "../../native-selection";
import { Preview } from "../../Preview";
import { Banner, Button, EmptyState, StatusDot, Tabs, toast } from "../../ui";
import { InspectorOverlay, InspectorProperties, InspectorToolbar } from "../Inspector";
import { AppManagement } from "../AppManagement";
import { recordingClient, type RecordingView } from "../../recording-client";
import { liveModeFor } from "./contracts";
import { LogPanel } from "./LogPanel";
import { consoleState } from "./status";
import "./console.css";

type Panel = "inspect" | "logs" | "apps" | "recording";
type Gesture = {
  pointerId: number;
  startX: number;
  startY: number;
  startedAt: number;
  maxDistance: number;
};

const manualOpenRequests = new Map<string, Promise<Hold>>();
const autoOpenAttempts = new Set<string>();

function requestManualOpen(workspace: string, device: Device, fresh = false) {
  const key = `${workspace}:${device.deviceId}:${device.epoch}`;
  if (fresh) manualOpenRequests.delete(key);
  const existing = manualOpenRequests.get(key);
  if (existing) return existing;
  const request = call("manual.open", workspace, { deviceId: device.deviceId });
  manualOpenRequests.set(key, request);
  return request;
}

function physicalSize(observation: Observation | null) {
  const size = observation?.viewport.physicalSize;
  if (!Array.isArray(size) || size.length !== 2) return null;
  const [width, height] = size;
  if (!Number.isFinite(width) || !Number.isFinite(height) || width <= 0 || height <= 0) return null;
  return { width: Math.trunc(width), height: Math.trunc(height) };
}

function nativeResult(value: unknown): NativeInput {
  if (value && typeof value === "object" && "settlement" in value) return value as NativeInput;
  const operation = value as { kind?: string; result?: unknown };
  if (operation?.kind === "native" && operation.result && typeof operation.result === "object" && "settlement" in operation.result)
    return operation.result as NativeInput;
  throw new Error("输入结果缺少原生结算。");
}

function keyButtons(device: Device) {
  const supported = device.capabilities.key?.supportedKeys ?? [];
  return [
    { key: "Back", label: "返回", icon: ArrowLeft },
    { key: "Home", label: "主页", icon: Home },
    { key: "AppSwitch", label: "多任务", icon: Layers3 },
    { key: "VolumeDown", label: "音量减", icon: Volume1 },
    { key: "VolumeUp", label: "音量加", icon: Volume2 },
    { key: "Rotate", label: "旋转", icon: RotateCw },
  ].map(item => ({ ...item, supported: supported.includes(item.key) }));
}

export function DeviceConsole({
  device,
  preparation,
  manualHold,
  workspace,
  online,
  initialPanel,
  onPrepare,
}: {
  device: Device;
  preparation?: PreparationSummary;
  manualHold?: Hold;
  workspace: string;
  online: boolean;
  initialPanel: "inspector" | "logs";
  onPrepare: () => void;
}) {
  const { setPage } = useStudio();
  const [hold, setHold] = useState<Hold | null>(null);
  const [opening, setOpening] = useState(false);
  const [sessionError, setSessionError] = useState("");
  const [panel, setPanel] = useState<Panel>(initialPanel === "inspector" ? "inspect" : "logs");
  const [screenSize, setScreenSize] = useState({ width: 1080, height: 2400 });
  const [frameStatus, setFrameStatus] = useState("正在连接画面…");
  const [notice, setNotice] = useState("");
  const [treeObservation, setTreeObservation] = useState<Observation | null>(null);
  const [selection, setSelection] = useState<NativeSelection | null>(null);
  const [treeBusy, setTreeBusy] = useState(false);
  const [inputBusy, setInputBusy] = useState(false);
  const [recordingOpen, setRecordingOpen] = useState(false);
  const [recordingNotice, setRecordingNotice] = useState("");
  const [textDraft, setTextDraft] = useState("");
  const [typed, setTyped] = useState("");
  const [wheelNotice, setWheelNotice] = useState("");
  const screen = useRef<HTMLDivElement>(null);
  const gesture = useRef<Gesture | null>(null);
  const inputLock = useRef(false);
  const wheelTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const wheelDelta = useRef(0);
  const wheelPoint = useRef({ x: 0, y: 0 });
  const treeTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const treeRequest = useRef(0);
  const inspectorOpen = useRef(panel === "inspect");
  inspectorOpen.current = panel === "inspect";
  useEffect(() => {
    setPanel(initialPanel === "inspector" ? "inspect" : "logs");
  }, [initialPanel]);

  useEffect(() => {
    if (!manualHold || manualHold.deviceId !== device.deviceId || manualHold.state !== "active") return;
    if (!device.holdId || device.holdId === manualHold.holdId) setHold(manualHold);
  }, [manualHold?.holdId, manualHold?.state, device.deviceId, device.holdId]);

  const activeHold = hold && hold.deviceId === device.deviceId && hold.state === "active" &&
    (!device.holdId || device.holdId === hold.holdId) ? hold : null;
  const state = consoleState(device, preparation);
  const mode = liveModeFor(device);
  const ready = online && !!activeHold && canObserve(device) && !device.activeInputId;
  const controllable = ready && !inputBusy;
  const sessionKey = [workspace, device.deviceId, activeHold?.holdId ?? "", activeHold?.epoch ?? "", device.epoch].join(":");
  const selected = selectedNativeNode(selection, sessionKey, treeObservation);
  const keys = keyButtons(device);
  const [recordingView, setRecordingView] = useState<RecordingView>({ key: sessionKey, busy: false, message: "" });
  const recorder = useMemo(() => recordingClient({
    workspace,
    device: device.deviceId,
    hold: activeHold?.holdId ?? "",
    epoch: activeHold?.epoch ?? device.epoch,
    session: device.control?.sessionId ?? "",
    key: sessionKey,
  }, { invoke: call }, setRecordingView), [
    workspace,
    device.deviceId,
    device.control?.sessionId,
    activeHold?.holdId,
    activeHold?.epoch,
    sessionKey,
  ]);
  const recordingSession = recordingView.key === sessionKey ? recordingView.value : undefined;
  const recordingMessage = recordingView.key === sessionKey ? recordingView.message : "";
  const recordingActive = recordingOpen && recordingSession?.state === "recording";
  const panelItems = [
    { id: "inspect", label: "检查" },
    { id: "logs", label: "日志" },
    { id: "apps", label: "App" },
    ...(recordingOpen ? [{ id: "recording", label: "录制" }] : []),
  ];

  useEffect(() => {
    recorder.attach();
    return () => recorder.detach();
  }, [recorder]);

  useEffect(() => {
    setRecordingOpen(false);
    setRecordingNotice("");
    setPanel(current => current === "recording" ? "logs" : current);
  }, [sessionKey]);

  async function openControl() {
    if (!online || !canObserve(device) || device.holdId || opening) return;
    setOpening(true);
    setSessionError("");
    try {
      const opened = await requestManualOpen(workspace, device, true);
      setHold(opened);
      setNotice("控制会话已建立。");
    } catch (reason) {
      setSessionError(reason instanceof Error ? reason.message : "控制会话建立失败。");
    } finally {
      setOpening(false);
    }
  }

  useEffect(() => {
    if (!online || !canObserve(device) || device.holdId || activeHold) return;
    const key = `${workspace}:${device.deviceId}:${device.epoch}`;
    if (autoOpenAttempts.has(key) && !manualOpenRequests.has(key)) return;
    if (!manualOpenRequests.has(key)) autoOpenAttempts.add(key);
    let disposed = false;
    setOpening(true);
    void requestManualOpen(workspace, device).then(opened => {
      if (!disposed) {
        setHold(opened);
        setNotice("控制会话已建立。");
      }
    }).catch(reason => {
      if (!disposed) setSessionError(reason instanceof Error ? reason.message : "控制会话建立失败。");
    }).finally(() => {
      if (!disposed) setOpening(false);
    });
    return () => { disposed = true; };
  }, [online, device.deviceId, device.epoch, device.holdId, activeHold?.holdId]);

  useEffect(() => {
    if (!activeHold) return;
    const timer = setInterval(() => {
      void call("manual.renew", workspace, { holdId: activeHold.holdId }).catch(reason => {
        setSessionError(reason instanceof Error ? reason.message : "控制续期失败。");
      });
    }, 10_000);
    return () => clearInterval(timer);
  }, [workspace, activeHold?.holdId]);

  async function closeControl() {
    if (!activeHold) return;
    const closing = activeHold;
    setHold(null);
    setNotice("");
    await call("manual.close", workspace, { holdId: closing.holdId });
    manualOpenRequests.delete(`${workspace}:${device.deviceId}:${device.epoch}`);
    toast("已结束设备控制", "ok");
  }

  async function toggleRecording() {
    if (!activeHold || recordingView.busy) return;
    setRecordingNotice("");
    try {
      if (recordingOpen) {
        await recorder.stop();
        setRecordingOpen(false);
        setPanel(current => current === "recording" ? "logs" : current);
        toast("录制已保存", "ok");
      } else {
        await recorder.start();
        setRecordingOpen(true);
        setPanel("recording");
      }
    } catch (reason) {
      setRecordingNotice(reason instanceof Error ? reason.message : "录制操作失败。");
    }
  }

  async function readTree() {
    if (!activeHold || !inspectorOpen.current || !canObserve(device)) return;
    const request = ++treeRequest.current;
    setTreeBusy(true);
    try {
      const observation = await call("manual.observe", workspace, {
        holdId: activeHold.holdId,
        projection: "tree",
      });
      if (request !== treeRequest.current || !inspectorOpen.current) return;
      setTreeObservation(observation);
      setSelection(current => rebindNativeSelection(current, sessionKey, observation));
      const size = physicalSize(observation);
      if (size) setScreenSize(size);
      setNotice(observation.afterSettled ? "" : "界面树读取时设备仍在变化，可稍后刷新。");
    } catch (reason) {
      if (request === treeRequest.current) setNotice(reason instanceof Error ? reason.message : "界面树读取失败。");
    } finally {
      if (request === treeRequest.current) setTreeBusy(false);
    }
  }

  useEffect(() => {
    if (panel !== "inspect" || !activeHold) {
      treeRequest.current++;
      setTreeBusy(false);
      return;
    }
    void readTree();
    return () => {
      treeRequest.current++;
      if (treeTimer.current) clearTimeout(treeTimer.current);
    };
  }, [panel, activeHold?.holdId]);

  function scheduleTreeRead() {
    if (!inspectorOpen.current) return;
    if (treeTimer.current) clearTimeout(treeTimer.current);
    treeTimer.current = setTimeout(() => { void readTree(); }, 450);
  }

  async function dispatchInput(
    operation: string,
    parameters: (size: { width: number; height: number }) => Record<string, unknown>,
    success: string,
  ) {
    if (!activeHold || !ready || inputLock.current) return;
    const element = screen.current;
    if (!element) return;
    inputLock.current = true;
    setInputBusy(true);
    setNotice("正在读取画面…");
    try {
      const observation = await call("manual.observe", workspace, {
        holdId: activeHold.holdId,
        projection: "pixels",
      });
      if (!observation.afterSettled) throw new Error("画面仍在变化，本次输入未发送。");
      const size = physicalSize(observation);
      if (!size) throw new Error("画面没有提供可用分辨率。");
      const inputId = crypto.randomUUID();
      const params = parameters(size);
      const native = recordingActive && operation !== "type"
        ? await recorder.input(
            (operation === "longPress" ? "tap" : operation) as "tap" | "key" | "swipe" | "launch" | "terminate",
            params,
            observation.obsId,
          ).then(result => {
            if (!result.input) throw new Error("录制输入缺少原生结算。");
            return result.input;
          })
        : nativeResult(await call("manual.input", workspace, {
            holdId: activeHold.holdId,
            operationId: inputId,
            operation,
            params,
            observationId: observation.obsId,
          }));
      if (native.settlement !== "settled_ok")
        throw new Error(`输入${native.settlement === "not_sent" ? "未发送" : "执行失败"}${native.errorCode ? ` · ${native.errorCode}` : ""}`);
      setNotice(recordingActive && operation === "type" ? `${success}（文本未写入录制）` : success);
      scheduleTreeRead();
    } catch (reason) {
      setNotice(reason instanceof Error ? reason.message : "输入失败。");
    } finally {
      inputLock.current = false;
      setInputBusy(false);
    }
  }

  function screenPoint(clientX: number, clientY: number, size: { width: number; height: number }) {
    const rect = screen.current?.getBoundingClientRect();
    if (!rect) return null;
    return canvasPoint(clientX, clientY, rect, [size.width, size.height]);
  }

  async function sendTap(clientX: number, clientY: number, durationMs: number) {
    await dispatchInput(durationMs >= 600 ? "longPress" : "tap", size => {
      const point = screenPoint(clientX, clientY, size);
      if (!point) throw new Error("落点不在设备画面内。");
      return durationMs >= 600 ? { ...point, durationMs } : point;
    }, durationMs >= 600 ? "已长按" : "已点击");
  }

  async function sendSwipe(from: { x: number; y: number }, to: { x: number; y: number }, durationMs: number) {
    await dispatchInput("swipe", size => {
      const start = screenPoint(from.x, from.y, size);
      const end = screenPoint(to.x, to.y, size);
      if (!start || !end) throw new Error("滑动落点不在设备画面内。");
      return { from: [start.x, start.y], to: [end.x, end.y], durationMs: Math.max(100, Math.min(3000, Math.round(durationMs))) };
    }, "已滑动");
  }

  function beginGesture(event: ReactPointerEvent<HTMLDivElement>) {
    if (!controllable || event.button !== 0 || !event.isPrimary || gesture.current) return;
    event.preventDefault();
    event.currentTarget.focus({ preventScroll: true });
    event.currentTarget.setPointerCapture(event.pointerId);
    gesture.current = {
      pointerId: event.pointerId,
      startX: event.clientX,
      startY: event.clientY,
      startedAt: event.timeStamp,
      maxDistance: 0,
    };
  }

  function moveGesture(event: ReactPointerEvent<HTMLDivElement>) {
    const current = gesture.current;
    if (!current || current.pointerId !== event.pointerId) return;
    current.maxDistance = Math.max(current.maxDistance,
      Math.hypot(event.clientX - current.startX, event.clientY - current.startY));
  }

  function endGesture(event: ReactPointerEvent<HTMLDivElement>) {
    const current = gesture.current;
    if (!current || current.pointerId !== event.pointerId) return;
    gesture.current = null;
    if (event.currentTarget.hasPointerCapture(event.pointerId))
      event.currentTarget.releasePointerCapture(event.pointerId);
    const duration = event.timeStamp - current.startedAt;
    if (current.maxDistance < 7) {
      void sendTap(event.clientX, event.clientY, duration);
      return;
    }
    void sendSwipe(
      { x: current.startX, y: current.startY },
      { x: event.clientX, y: event.clientY },
      duration,
    );
  }

  function cancelGesture() {
    gesture.current = null;
  }

  function wheelGesture(event: WheelEvent<HTMLDivElement>) {
    if (!controllable) return;
    event.preventDefault();
    wheelDelta.current += event.deltaY;
    wheelPoint.current = { x: event.clientX, y: event.clientY };
    if (wheelTimer.current) clearTimeout(wheelTimer.current);
    wheelTimer.current = setTimeout(() => {
      const delta = wheelDelta.current;
      wheelDelta.current = 0;
      if (!delta) return;
      const point = wheelPoint.current;
      setWheelNotice(delta > 0 ? "向下滚动" : "向上滚动");
      void dispatchInput("swipe", size => {
        const anchor = screenPoint(point.x, point.y, size) ?? { x: size.width / 2, y: size.height / 2 };
        const distance = Math.min(size.height * 0.42, Math.max(80, Math.abs(delta) * 2.2));
        const half = distance / 2;
        return {
          from: [anchor.x, Math.max(0, anchor.y + (delta > 0 ? half : -half))],
          to: [anchor.x, Math.min(size.height - 1, anchor.y + (delta > 0 ? -half : half))],
          durationMs: 180,
        };
      }, "已按滚轮方向滑动");
    }, 80);
  }

  async function sendKey(key: string) {
    await dispatchInput("key", () => ({ key }), `已发送${keys.find(item => item.key === key)?.label ?? key}`);
  }

  async function sendText(value: string) {
    if (!value) return;
    await dispatchInput("type", () => ({ text: value, replace: true }), "已输入文本");
    setTextDraft("");
    setTyped("");
  }

  function submitText(event: FormEvent) {
    event.preventDefault();
    void sendText(textDraft);
  }

  function keyboardInput(event: KeyboardEvent<HTMLDivElement>) {
    if (event.target !== event.currentTarget || event.metaKey || event.ctrlKey || event.altKey) return;
    if (event.key === "Enter") {
      event.preventDefault();
      if (typed) void sendText(typed);
      else void sendKey("Enter");
      return;
    }
    if (event.key === "Backspace") {
      event.preventDefault();
      if (typed) setTyped(value => value.slice(0, -1));
      else void sendKey("Backspace");
      return;
    }
    if (event.key === "Escape") {
      event.preventDefault();
      if (typed) setTyped("");
      else void sendKey("Escape");
      return;
    }
    if (event.key.length === 1) {
      event.preventDefault();
      setTyped(value => value + event.key);
    }
  }

  useEffect(() => () => {
    if (wheelTimer.current) clearTimeout(wheelTimer.current);
    if (treeTimer.current) clearTimeout(treeTimer.current);
  }, []);

  const handleFrameStatus = useCallback((status: string) => { setFrameStatus(status); }, []);
  const handleGeometry = useCallback((width: number, height: number) => {
    setScreenSize({ width, height });
  }, []);
  const treeNodes = treeObservation ? nativeNodes(treeObservation.tree ?? []) : [];

  function openNetwork() {
    setPage("network", { deviceId: device.deviceId });
  }

  return <div className="device-console">
    <section className="device-console-main" aria-label={`${deviceLabel(device)} 控制台`}>
      <div className="device-console-bar">
        <div className="device-console-status">
          <StatusDot tone={state.tone} label={state.word} />
          <span>{activeHold ? "控制中" : device.holdId ? "其他会话占用" : opening ? "正在建立控制…" : "仅预览"}</span>
        </div>
        <div className="device-console-actions">
          {!online && <span className="console-hint">引擎未连接</span>}
          {state.word === "需要准备" && <Button size="sm" variant="secondary" icon={<ShieldAlert size={15} strokeWidth={1.75} />}
            onClick={onPrepare}>准备步骤</Button>}
          {activeHold
            ? <Button size="sm" variant="ghost" onClick={() => void closeControl()}>结束控制</Button>
            : canObserve(device) && !device.holdId
              ? <Button size="sm" variant="secondary" disabled={!online || opening}
                  onClick={() => void openControl()}>{opening ? "连接中…" : "开始控制"}</Button>
              : null}
        </div>
      </div>
      {sessionError && <Banner tone="err">{sessionError}</Banner>}
      {(recordingNotice || recordingMessage) && <Banner tone={recordingNotice ? "err" : "info"}>{recordingNotice || recordingMessage}</Banner>}
      {device.holdId && !activeHold && online && <Banner tone="warn">
        这台设备正被其他任务占用；当前为只读画面，结束原占用后才能输入。
      </Banner>}
      <div className="device-console-stage">
        <div className="device-console-device" style={{ aspectRatio: `${screenSize.width} / ${screenSize.height}` }}>
          <Preview workspace={workspace} deviceId={device.deviceId} mode={mode}
            controls={false} fps={mode === "mjpeg" ? 10 : undefined}
            maxSide={mode === "mjpeg" ? 1440 : undefined}
            onStatus={handleFrameStatus} onGeometry={handleGeometry} />
          <div ref={screen} className={"device-console-surface" + (panel === "inspect" ? " is-inspecting" : "")}
            tabIndex={0} role="application" aria-label="设备实时画面，可点击、长按、拖动和滚动"
            onPointerDown={beginGesture} onPointerMove={moveGesture} onPointerUp={endGesture}
            onPointerCancel={cancelGesture} onLostPointerCapture={cancelGesture}
            onWheel={wheelGesture} onKeyDown={keyboardInput}>
            {panel === "inspect" && treeObservation && <InspectorOverlay observation={treeObservation}
              selected={selected?.nodeId}
              choose={nodeId => setSelection(captureNativeSelection(sessionKey, treeObservation, nodeId))} />}
          </div>
          {inputBusy && <div className="device-console-busy"><span />读取画面并发送输入…</div>}
          {typed && <div className="device-console-keybuffer"><Keyboard size={14} strokeWidth={1.75} />{typed}<span>Enter 发送</span></div>}
        </div>
      </div>
      <div className="device-console-toolbar" role="toolbar" aria-label="设备操作">
        {keys.map(item => {
          const Icon = item.icon;
          return <Button key={item.key} type="button" variant="ghost" size="sm" className="console-icon-button"
            icon={<Icon size={17} strokeWidth={1.75} />} aria-label={item.label}
            title={item.supported ? item.label : `${item.label}：当前设备未公布此按键`}
            disabled={!controllable || !item.supported || !canInput(device, "key")}
            onClick={() => void sendKey(item.key)} />;
        })}
        <span className="console-toolbar-divider" />
        <Button type="button" variant={recordingOpen ? "secondary" : "ghost"} size="sm"
          className={"console-icon-button console-record-toggle" + (recordingOpen ? " is-recording" : "")}
          icon={<CircleDot size={17} strokeWidth={1.75} />}
          aria-label={recordingOpen ? "停止录制" : "开始录制"} aria-pressed={recordingOpen}
          title={recordingOpen ? "停止录制并保存草稿" : "开始录制"}
          disabled={!activeHold || recordingView.busy}
          onClick={() => void toggleRecording()} />
        <Button type="button" variant={panel === "inspect" ? "secondary" : "ghost"} size="sm" className="console-icon-button"
          icon={<ScanSearch size={17} strokeWidth={1.75} />} aria-label="检查界面" title="检查界面"
          disabled={!activeHold}
          onClick={() => setPanel(panel === "inspect" ? "logs" : "inspect")} />
        <Button type="button" variant="ghost" size="sm" className="console-icon-button"
          icon={<RefreshCw size={17} strokeWidth={1.75} />} aria-label="刷新界面树" title="刷新界面树"
          disabled={!activeHold || panel !== "inspect" || treeBusy}
          onClick={() => void readTree()} />
        <span className="console-toolbar-divider" />
        <Button type="button" variant="ghost" size="sm" className="console-icon-button"
          icon={<RadioTower size={17} strokeWidth={1.75} />} aria-label="查看这台设备的抓包" title="查看这台设备的抓包"
          onClick={openNetwork} />
      </div>
      <form className="device-console-text" onSubmit={submitText}>
        <label>
          <Keyboard size={15} strokeWidth={1.75} aria-hidden="true" />
          <input value={textDraft} onChange={event => setTextDraft(event.target.value)}
            placeholder="输入整段文本；点住画面后也可直接键入，按 Enter 发送"
            aria-label="发送整段文本" />
        </label>
        <Button type="submit" size="sm" disabled={!textDraft || !controllable || !canInput(device, "type")}>发送文本</Button>
      </form>
      <div className="device-console-caption">
        <span>{deviceLabel(device)} · {screenSize.width} × {screenSize.height}</span>
        <span>{wheelNotice ? `${wheelNotice} · ` : ""}{notice || frameStatus}</span>
      </div>
    </section>
    <aside className="device-console-side">
      <Tabs items={panelItems} value={panel} onChange={id => setPanel(id as Panel)} />
      <div className="device-console-panel">
        {panel === "inspect" && <section className="console-inspector" aria-label="界面检查层">
          <div className="console-inspector-head">
            <div>
              <strong>界面检查</strong>
              <span>{treeObservation ? `${treeNodes.length} 个元素 · #${treeObservation.captureSeq}` : "打开后读取一次界面树"}</span>
            </div>
            <InspectorToolbar>
              <Button type="button" variant="ghost" size="sm" className="console-icon-button"
                icon={<MousePointer2 size={16} strokeWidth={1.75} />} aria-label="选择元素" title="选择元素" disabled />
              <Button type="button" variant="ghost" size="sm" className="console-icon-button"
                icon={<RefreshCw size={16} strokeWidth={1.75} />} aria-label="重新读取界面树" title="重新读取"
                disabled={!activeHold || treeBusy} onClick={() => void readTree()} />
              <Button type="button" variant="ghost" size="sm" className="console-icon-button"
                icon={<ClipboardCopy size={16} strokeWidth={1.75} />} aria-label="复制元素 ID" title="复制元素 ID"
                disabled={!selected?.nodeId}
                onClick={() => { if (selected?.nodeId) void navigator.clipboard.writeText(selected.nodeId).then(() => toast("已复制元素 ID", "ok")); }} />
            </InspectorToolbar>
          </div>
          {treeBusy && !treeObservation
            ? <div className="console-panel-loading"><span />读取界面树…</div>
            : treeObservation
              ? <div className="console-inspector-scroll">
                  <InspectorProperties observation={treeObservation} selected={selected} />
                </div>
              : <EmptyState icon={<ScanSearch size={30} strokeWidth={1.75} />} title="检查层未打开"
                  description={activeHold ? "读取当前界面的元素框和选择器。" : "先建立控制会话。"} />}
        </section>}
        {panel === "logs" && <LogPanel workspace={workspace} deviceId={device.deviceId} active />}
        {panel === "apps" && <section className="console-apps" aria-label="App 管理">
          <div className="console-apps-scroll">
            <AppManagement key={device.deviceId} device={device} online={online} />
          </div>
        </section>}
        {panel === "recording" && <section className="console-recording" aria-label="用例录制">
          <div className="console-panel-toolbar">
            <div className="console-panel-title">
              <StatusDot tone={recordingActive ? "err" : "info"} label={recordingActive ? "正在录制" : "录制已停止"} />
            </div>
            <Button type="button" variant="ghost" size="sm" onClick={() => void toggleRecording()}
              disabled={!activeHold || recordingView.busy}>{recordingActive ? "停止并保存" : "录制已保存"}</Button>
          </div>
          <div className="console-recording-scroll">
            {recordingSession?.source
              ? <pre data-testid="recording-source">{recordingSession.source}</pre>
              : <EmptyState title={recordingActive ? "等待第一条操作" : "录制尚未开始"}
                  description={recordingActive ? "点击、滑动、按键和文本输入会写入用例代码。" : "点击工具栏的录制按钮开始。"} />}
          </div>
        </section>}
      </div>
    </aside>
  </div>;
}
