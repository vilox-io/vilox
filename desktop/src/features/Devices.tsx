import { useEffect, useMemo, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import { useStudio } from "../StudioContext";
import { call, readOriginalRequest, requestReference, requestResultUnconfirmed, StudioError, type StudioRequestReference } from "../bridge";
import type { Perform, Draft, Session } from "../types";
import type {
  Device,
  PreparationSummary,
  Workspace,
  Run,
  Hold,
  Observation,
  Attempt,
  CaseVersion,
  Flow,
  EvidenceItem,
  CaseDraftBase,
  NativeInput,
  WirelessConnectResult,
} from "../generated/protocol";
import {
  Badge,
  Empty,
  Modal,
  DeviceChoices,
  date,
  json,
  names,
} from "../components/ui";
import { DevicePreparation } from "./DevicePreparation";
import { androidDebugIssue, deviceState, deviceRecoveryPlan, canObserve, canInput, deviceCarriers, deviceOccupancyLabel } from "../device-state";
import { Preview } from "../Preview";
import { createCanvasGesture, type CanvasCancellation, type CanvasPointer, type CanvasSurface } from "../canvas-gesture";
import { recordingClient, type RecordingView } from "../recording-client";

import { captureNativeSelection, nativeNodes, prepareNativeSelection, rebindNativeSelection, selectedNativeNode, type NativeSelection } from "../native-selection";
import { manualCanvasKey, type ManualTextRequest } from "../manual-text";
import { ManualTextInput } from "./ManualTextInput";
import { InspectorOverlay, InspectorSelection } from "./Inspector";
import { selectorSuggestions } from "../inspector";
import { AppSDKTools } from "./AppSDKTools";
import { ManualInputReceipt, publicInputReceipt, type ManualInputReceiptFacts } from "./ManualInputReceipt";
const canvasCancellationNotice: Record<CanvasCancellation, string> = {
  pointer: "主指针或按键状态已变化",
  surface: "采集画面、布局或操作资格已变化",
  outside: "指针已离开设备画面范围",
  clock: "指针事件时序无效",
  duration: "滑动须持续 0.1–3 秒",
  returned: "拖动回到起点",
};
export function DeviceCard({
  device: d,
  preparation,
  manualHold,
  workspace,
  online,
  perform,
  attention,
  onDraft,
  workspaceView = "control",
  wirelessConnection,
}: {
  device: Device;
  preparation?: PreparationSummary;
  manualHold?: Hold;
  workspace: string;
  online: boolean;
  perform: Perform;
  attention: (unknownInput?: boolean) => void;
  onDraft: (workspaceId: string, reference: CaseDraftBase) => void;
  workspaceView?: "control" | "inspector" | "recording";
  wirelessConnection?: WirelessConnectResult;
}) {
  const { deviceOccupancies, workspaces } = useStudio();
  const [preview, setPreview] = useState<"h264" | "screenshots" | null>(null);
  // Permission comes only from the current authenticated Studio snapshot.
  const hold = manualHold && manualHold.workspaceId === workspace &&
    manualHold.deviceId === d.deviceId && manualHold.holdId === d.holdId &&
    manualHold.ownerKind === "manual" &&
    ["active", "offline_hold", "needs_attention"].includes(manualHold.state)
      ? manualHold : null;
  const nativeReady = canObserve(d);
  const ownerKey = [workspace, d.deviceId, hold?.holdId ?? "", hold?.epoch ?? "", d.epoch].join(":");
  const receiptScope = JSON.stringify([workspace, d.deviceId]);
  const sessionKey = [ownerKey, d.connectionGeneration ?? "", d.control?.sessionId ?? "", d.control?.status ?? "unprepared", nativeReady].join(":");
  const [frame, setFrame] = useState<{ key: string; observation: Observation; image: string } | null>(null);
  const [readyKey, setReadyKey] = useState("");
  const [controlHold, setControlHold] = useState("");
  const [unknownKey, setUnknownKey] = useState("");
  const [pendingKey, setPendingKey] = useState("");
  const [readingOwner, setReadingOwner] = useState("");
  const [sessionError, setSessionError] = useState<{ owner: string; message: string } | null>(null);
  const initialRead = useRef<{ owner: string; holdId: string } | null>(null);
  const [inputReceipt, setInputReceipt] = useState<{ scope: string; value: ManualInputReceiptFacts } | null>(null);
  const pending = useRef("");
  const capture = useRef(0);
  const latest = useRef({ key: sessionKey, owner: ownerKey, receiptScope, online, mounted: true, controllable: false, readable: false, activeInputId: d.activeInputId ?? "", observationId: "" });
  const hasUnknown = unknownKey === ownerKey;
  const state = deviceState(d);
  const recovery = deviceRecoveryPlan(d, preparation, hold, hasUnknown);
  const debugIssue = androidDebugIssue(d);
  const readable = !!hold && nativeReady && !d.fenced && hold.state !== "needs_attention" && !hasUnknown;
  const eligible = readable && !d.activeInputId;
  const visibleFrame = frame?.key === sessionKey && eligible ? frame : null;
  const observation = visibleFrame?.observation ?? null;
  const image = visibleFrame?.image ?? "";
  latest.current = { ...latest.current, key: sessionKey, owner: ownerKey, receiptScope, online, controllable: eligible, readable, activeInputId: d.activeInputId ?? "", observationId: observation?.obsId ?? "" };
  const [recordNotice, setRecordNotice] = useState("");
  const [recordingView, setRecordingView] = useState<RecordingView>({ key: sessionKey, busy: false, message: "" });
  const recorder = useMemo(() => recordingClient({ workspace, device: d.deviceId, hold: hold?.holdId ?? "", epoch: hold?.epoch ?? d.epoch,
    session: d.control?.sessionId ?? "", key: sessionKey }, { invoke: call, reference: requestReference,
    storage: { getItem: key => window.localStorage.getItem(key), setItem: (key,value) => window.localStorage.setItem(key,value) } },
    value => { if (latest.current.mounted && latest.current.key === sessionKey) setRecordingView(value); }), [workspace,d.deviceId,sessionKey]);
  const recordingState = recordingView.key === sessionKey ? recordingView : undefined;
  const recorded = recordingState?.value;
  const recording = recorded?.state === "recording" && !recordingState?.pending;
  const [selection, setSelection] = useState<NativeSelection | null>(null);
  const selected = selectedNativeNode(selection, sessionKey, observation);
  // Portable identity survives a normal fresh capture, but a different App,
  // selected node or control session starts a new local text draft.
  const textScope = selection ? JSON.stringify([sessionKey, selection.appContext, selection.selector ?? { nodeId: selection.nodeId }]) : "";
  const [setup, setSetup] = useState(false);
  const setupSection = useRef<HTMLDivElement>(null);
  const [wirelessAddress, setWirelessAddress] = useState("");
  const switchStorageKey = `vilox:wireless-switch:${workspace}:${d.deviceId}`;
  type SwitchRequest = { reference: StudioRequestReference; address: string; preparationId: string; sessionId: string };
  const [switchRequest, setSwitchRequest] = useState<SwitchRequest | null>(() => {
    try {
      const value = JSON.parse(window.localStorage.getItem(switchStorageKey) ?? "null") as SwitchRequest | null;
      return value?.reference?.method === "device.connection.switchWireless" && value.reference.workspaceId === workspace &&
        typeof value.reference.requestId === "string" && typeof value.address === "string" && typeof value.preparationId === "string" && typeof value.sessionId === "string" ? value : null;
    } catch { return null; }
  });
  const [switchBusy, setSwitchBusy] = useState(false);
  const switchActive = useRef(false);
  const [switchNotice, setSwitchNotice] = useState("");
  const wirelessTargets = [
    ...(d.presence?.carriers ?? [])
      .filter(carrier => ["wifi", "network"].includes(carrier.kind) && carrier.state === "available")
      .map(carrier => ({
        target: carrier.debugTarget,
        label: carrier.kind === "wifi" ? "Wi-Fi 调试载体" : "网络调试载体",
      })),
    ...(wirelessConnection && wirelessConnection.platform !== "ios"
      ? [{ target: wirelessConnection.target, label: "无线入口已确认" }]
      : []),
  ].filter((item, index, all) => all.findIndex(candidate => candidate.target === item.target) === index);
  const wirelessTargetKey = wirelessTargets.map(item => item.target).join("\n");
  useEffect(() => { if (switchRequest) setSetup(true); }, [switchRequest]);
  useEffect(() => {
    if (!wirelessConnection) return;
    setSetup(true);
  }, [wirelessConnection]);
  useEffect(() => {
    if (!wirelessTargets.length || switchRequest) return;
    const preferred = wirelessConnection && wirelessConnection.platform !== "ios" &&
      wirelessTargets.some(item => item.target === wirelessConnection.target)
      ? wirelessConnection.target
      : wirelessTargets[0].target;
    setWirelessAddress(current => wirelessTargets.some(item => item.target === current) ? current : preferred);
  }, [wirelessTargetKey, wirelessConnection, switchRequest]);
  useEffect(() => {
    if (setup && wirelessConnection) {
      setupSection.current?.scrollIntoView({ block: "start" });
      setupSection.current?.focus({ preventScroll: true });
    }
  }, [setup, wirelessConnection]);
  async function switchWireless(readOriginal = false) {
    if (switchActive.current || !online || !readOriginal && (switchRequest || d.holdId || d.fenced || d.activeInputId || preparation?.state !== "completed" || !d.control?.sessionId || !wirelessAddress.trim())) return;
    const original = readOriginal ? switchRequest : { reference: requestReference("device.connection.switchWireless", workspace),
      address: wirelessAddress.trim(), preparationId: d.preparationId ?? "", sessionId: d.control?.sessionId ?? "" };
    if (!original) return;
    try {
      window.localStorage.setItem(switchStorageKey, JSON.stringify(original));
    } catch { setSwitchNotice("无法保存原切换请求定位符，尚未发起操作。"); return; }
    setSwitchRequest(original);
    switchActive.current = true;
    setSwitchBusy(true);
    setSwitchNotice("");
    await perform(async () => {
      try {
        const response = readOriginal ? await readOriginalRequest(original.reference) : null;
        if (response?.error?.code) throw new StudioError(response.error.code, response.error.message, response.error.data, original.reference);
        const result = response ? response.result as Device : await call("device.connection.switchWireless", workspace,
          { deviceId: d.deviceId, address: original.address }, original.reference.requestId);
        if (!result || result.deviceId !== d.deviceId || result.platform !== d.platform || result.control?.sessionId !== original.sessionId)
          throw new StudioError("WIRELESS_SWITCH_RECEIPT_UNCONFIRMED", "原切换回执尚未核对到同一设备与原生会话。", { settlement: "effects_unknown" }, original.reference);
        window.localStorage.removeItem(switchStorageKey);
        setSwitchRequest(null);
        setSwitchNotice("原切换请求已确认。请核对下方接入进度与当前原生控制状态；拔线后的实际操作仍须另行验证。");
        return result;
      } catch (reason) {
        const effectUnknown = reason instanceof StudioError && reason.data && typeof reason.data === "object" && "settlement" in reason.data && reason.data.settlement === "effects_unknown";
        if (!requestResultUnconfirmed(reason) && !effectUnknown && !(reason instanceof StudioError && reason.code === "WIRELESS_SWITCH_RECEIPT_UNCONFIRMED")) {
          window.localStorage.removeItem(switchStorageKey);
          setSwitchRequest(null);
        }
        setSwitchNotice(reason instanceof Error ? reason.message : "切换结果未确认；请读取原请求。");
        throw reason;
      }
    });
    switchActive.current = false;
    setSwitchBusy(false);
  }
  const preparationClosed=preparation?.state==="resources_closed";
  const canvasFrame = useRef<HTMLDivElement>(null);
  const acting = pendingKey === ownerKey || readingOwner === ownerKey || recordingState?.busy === true || !!recordingState?.pending;
  const blocked = !online || !eligible || readyKey !== sessionKey || !observation || acting;
  const supportedKeys = d.capabilities.key?.supportedKeys ?? [];
  const [canvasNotice, setCanvasNotice] = useState("");
  const gesture = useRef(createCanvasGesture());
  const canvasSequence = useRef<{ frame: HTMLDivElement; surface: HTMLImageElement; pointerId: number; cleanup: () => void; cancelled?: string } | null>(null);
  const viewportKey = JSON.stringify(observation?.viewport ?? null);
  const canvasPermissions = [canInput(d, "tap"), canInput(d, "swipe")].join(":");
  const canvasContext = useRef({ allowed: false, sessionKey, ownerKey, observationId: "", viewport: viewportKey,
    physicalSize: [] as number[], image: "", permissions: canvasPermissions });
  if (canvasContext.current.permissions !== canvasPermissions) {
    if (canvasSequence.current) canvasSequence.current.cancelled ??= "操作权限已变化";
    gesture.current.cancel();
  }
  canvasContext.current = { allowed: workspaceView !== "inspector" && !blocked && !preview && (canInput(d, "tap") || canInput(d, "swipe")), sessionKey, ownerKey, observationId: observation?.obsId ?? "",
    viewport: viewportKey, physicalSize: Array.isArray(observation?.viewport.physicalSize) ? observation.viewport.physicalSize : [], image, permissions: canvasPermissions };
  // Invalidate synchronously even when a blocked render is immediately followed
  // by an eligible one. A gesture never resumes across an upstream block.
  if (blocked || preview || workspaceView === "inspector") {
    if (canvasSequence.current) canvasSequence.current.cancelled ??= "当前画面或操作资格已变化";
    gesture.current.cancel();
  }
  function cancelCanvasGesture(reason?: string) {
    gesture.current.cancel();
    const sequence = canvasSequence.current;
    canvasSequence.current = null;
    if (!sequence) return;
    sequence.cleanup();
    try { if (sequence.frame.hasPointerCapture(sequence.pointerId)) sequence.frame.releasePointerCapture(sequence.pointerId); }
    catch { /* Cancellation never submits an input. */ }
    if (reason && latest.current.mounted) setCanvasNotice(`尚未派发：${sequence.cancelled ?? reason}，未提交输入。`);
  }
  function canvasSurface(frame: HTMLDivElement, surface: HTMLImageElement): CanvasSurface | null {
    const context = canvasContext.current;
    if (!context.allowed || !latest.current.mounted || !latest.current.online || pending.current === context.ownerKey ||
        context.sessionKey !== latest.current.key || context.observationId !== latest.current.observationId ||
        frame.querySelector("img[data-control-surface]") !== surface || !frame.contains(surface) ||
        surface.getAttribute("src") !== context.image || !surface.complete || surface.naturalWidth <= 0 || surface.naturalHeight <= 0) return null;
    const sequence = canvasSequence.current;
    if (sequence?.frame === frame) {
      try { if (!frame.hasPointerCapture(sequence.pointerId)) return null; }
      catch { return null; }
    }
    const { left, top, width, height } = surface.getBoundingClientRect();
    return { sessionKey: context.sessionKey, observationId: context.observationId, viewport: context.viewport,
      physicalSize: context.physicalSize, image: context.image, element: surface, rect: { left, top, width, height } };
  }
  function canvasPointer(event: ReactPointerEvent<HTMLDivElement> | PointerEvent): CanvasPointer {
    return { pointerId: event.pointerId, pointerType: event.pointerType, isPrimary: event.isPrimary,
      button: event.button, buttons: event.buttons, clientX: event.clientX, clientY: event.clientY, timeStamp: event.timeStamp };
  }
  function beginCanvasGesture(event: ReactPointerEvent<HTMLDivElement>) {
    if (canvasSequence.current) { cancelCanvasGesture("出现了另一段指针手势"); return; }
    const frame = event.currentTarget;
    const surface = frame.querySelector<HTMLImageElement>("img[data-control-surface]");
    if (!surface || event.target !== surface) return;
    const snapshot = canvasSurface(frame, surface);
    if (!snapshot) { setCanvasNotice("尚未派发：当前画面或操作资格不可用，未提交输入。"); return; }
    if (!gesture.current.begin(snapshot, canvasPointer(event))) {
      setCanvasNotice("尚未派发：未形成有效画布起点，请使用画面范围内的单个主指针。");
      return;
    }
    event.preventDefault();
    // Keep focus and feedback changes from scheduling a React layout update
    // between this geometry snapshot and pointerup.
    const interrupt = (reason: string) => { if (canvasSequence.current === sequence) cancelCanvasGesture(reason); };
    const blur = () => interrupt("窗口失去焦点");
    const resize = () => interrupt("窗口尺寸已变化");
    const otherPointer = (next: PointerEvent) => {
      if (next.pointerId !== event.pointerId || !next.isPrimary || next.button !== 0) interrupt("出现了其他指针或按键");
    };
    let resized: ResizeObserver | undefined;
    const cleanup = () => {
      window.removeEventListener("blur", blur);
      window.removeEventListener("resize", resize);
      window.removeEventListener("pointerdown", otherPointer, true);
      resized?.disconnect();
    };
    const sequence = { frame, surface, pointerId: event.pointerId, cleanup };
    canvasSequence.current = sequence;
    try {
      if (typeof frame.setPointerCapture !== "function" || typeof frame.hasPointerCapture !== "function" ||
          typeof frame.releasePointerCapture !== "function") throw new Error("POINTER_CAPTURE_UNAVAILABLE");
      frame.setPointerCapture(event.pointerId);
      if (!frame.hasPointerCapture(event.pointerId)) throw new Error("POINTER_CAPTURE_UNAVAILABLE");
      window.addEventListener("blur", blur);
      window.addEventListener("resize", resize);
      window.addEventListener("pointerdown", otherPointer, true);
      if (typeof ResizeObserver === "function") {
        resized = new ResizeObserver(() => {
          const currentSurface = canvasSurface(frame, surface);
          if (!currentSurface) interrupt("画面、操作资格或指针捕获已变化");
          else if (currentSurface.rect.left !== snapshot.rect.left || currentSurface.rect.top !== snapshot.rect.top ||
              currentSurface.rect.width !== snapshot.rect.width || currentSurface.rect.height !== snapshot.rect.height) interrupt("画布布局已变化");
        });
        resized.observe(surface);
      }
      frame.focus({ preventScroll: true });
    } catch {
      cancelCanvasGesture("当前画布无法保持指针捕获或焦点，请使用元素控件操作");
    }
  }
  function moveCanvasGesture(event: ReactPointerEvent<HTMLDivElement>) {
    const sequence = canvasSequence.current;
    if (!sequence || !gesture.current.active()) {
      if (sequence) cancelCanvasGesture(sequence.cancelled ?? "手势已中断");
      return;
    }
    event.preventDefault();
    try {
      const coalesced = event.nativeEvent.getCoalescedEvents?.() ?? [];
      for (const sample of [...coalesced, event.nativeEvent]) {
        const rejected = gesture.current.move(canvasSurface(sequence.frame, sequence.surface), canvasPointer(sample));
        if (rejected) { cancelCanvasGesture(canvasCancellationNotice[rejected]); return; }
      }
    } catch {
      cancelCanvasGesture("无法确认完整指针轨迹");
    }
  }
  function finishCanvasGesture(event: ReactPointerEvent<HTMLDivElement>) {
    const sequence = canvasSequence.current;
    if (!sequence) return;
    event.preventDefault();
    const snapshot = canvasSurface(sequence.frame, sequence.surface);
    const result = gesture.current.finish(snapshot, canvasPointer(event));
    cancelCanvasGesture();
    if (!result) { setCanvasNotice(`尚未派发：${sequence.cancelled ?? "手势已中断"}，未提交输入。`); return; }
    if ("cancelled" in result) {
      setCanvasNotice(`尚未派发：${canvasCancellationNotice[result.cancelled]}，未提交输入。`);
      return;
    }
    if (!snapshot || snapshot.sessionKey !== sessionKey || snapshot.observationId !== observation?.obsId) {
      setCanvasNotice("尚未派发：控制来源或采集画面已变化，未提交输入。"); return;
    }
    if (!canInput(d, result.operation) || recorded && !["recording", "stopped"].includes(recorded.state)) {
      setCanvasNotice("尚未派发：当前操作权限或录制状态不允许此手势，未提交输入。"); return;
    }
    setCanvasNotice("");
    void input(result.operation, result.params);
  }
  useEffect(() => {
    cancelCanvasGesture(canvasSequence.current?.cancelled ?? "采集画面、视口或控制状态已变化");
  }, [sessionKey, observation?.obsId, viewportKey, image, blocked, preview, canvasPermissions, workspaceView]);
  useEffect(() => () => cancelCanvasGesture(), []);
  function current(key: string) {
    return latest.current.mounted && latest.current.online && latest.current.key === key;
  }
  function openRecordedDraft(reference: Partial<CaseDraftBase>) {
    if (!current(sessionKey) || typeof reference.caseId !== "string" || !reference.caseId ||
        typeof reference.revision !== "number" || !Number.isSafeInteger(reference.revision) || reference.revision < 1) return;
    onDraft(workspace, { caseId: reference.caseId, revision: reference.revision });
  }
  function sameOwner(owner: string) {
    return latest.current.mounted && latest.current.owner === owner;
  }
  function retainInputReceipt(value: ManualInputReceiptFacts) {
    if (latest.current.mounted && latest.current.receiptScope === receiptScope)
      setInputReceipt({ scope: receiptScope, value });
  }
  useEffect(() => {
    latest.current.mounted = true;
    return () => { latest.current.mounted = false; capture.current++; initialRead.current = null; };
  }, []);
  useEffect(() => {
    capture.current++;
    setFrame(null); setReadyKey(""); setPreview(null); setSelection(null);
    setRecordNotice(""); canvasFrame.current?.blur();
  }, [sessionKey]);
  useEffect(() => {
    setReadingOwner(""); setSessionError(null);
  }, [ownerKey]);
  useEffect(() => {
    recorder.attach(); setRecordingView(recorder.snapshot());
    if (online && hold) void recorder.read().catch(error => { if (current(sessionKey)) setRecordNotice(error instanceof Error ? error.message : "录制状态不可用"); });
    return () => recorder.detach();
  }, [recorder, online]);
  async function observe(h: Hold, key: string, alive = () => current(key), captured?: Observation, settledInputId?: string) {
    const version = ++capture.current;
    // The settled RPC may arrive before the snapshot clears that exact input.
    // Only this confirmed input can bridge that display lag; input admission
    // and frame visibility still require the full idle/eligible predicate.
    const usable = () => alive() && version === capture.current && (settledInputId
      ? latest.current.readable && (!latest.current.activeInputId || latest.current.activeInputId === settledInputId)
      : latest.current.controllable);
    const obs = captured ?? await call("manual.observe", workspace, { holdId: h.holdId });
    if (!usable() || settledInputId && (!obs.afterSettled || obs.afterInput !== settledInputId)) return false;
    let nextImage = "";
    if (obs.screenshotRef) {
      const ev = await call("evidence.read", workspace, { evidenceId: obs.screenshotRef });
      if (!usable()) return false;
      nextImage = "data:image/png;base64," + ev.base64;
    }
    setSelection((previous) => usable() ? rebindNativeSelection(previous, key, obs) : previous);
    setFrame({ key, observation: obs, image: nextImage });
    setReadyKey(key); setSessionError(null);
    return true;
  }
  function unavailable(error: unknown) {
    if (!sameOwner(ownerKey)) return;
    capture.current++;
    setReadyKey(""); setFrame(null); setSelection(null);
    setSessionError({ owner: ownerKey, message: error instanceof StudioError ? `${error.code}：${error.message}`
      : error instanceof Error ? error.message : "会话不可用，请核对执行引擎状态" });
  }
  async function readFrame(h: Hold, key: string) {
    setReadingOwner(ownerKey); setSessionError(null);
    try {
      await call("manual.renew", workspace, { holdId: h.holdId });
      if (!sameOwner(ownerKey)) return;
      const captured = current(key) && latest.current.controllable && await observe(h, key);
      if (!captured && sameOwner(ownerKey)) throw new StudioError("MANUAL_READ_CONTEXT_CHANGED",
        "执行连接或控制资格已变化，本次画面读取已结束；请核对状态后更新画面。");
    } finally {
      if (sameOwner(ownerKey)) setReadingOwner("");
    }
  }
  // Merely viewing devices must not join or renew a CLI-owned session. Only
  // an explicit open creates one initial read. Consume it before dispatch so
  // session replacement cannot retry a failed read or hide its owner-scoped error.
  useEffect(() => {
    const request = initialRead.current;
    if (!request || request.owner !== ownerKey || !online || !hold || request.holdId !== hold.holdId ||
        controlHold !== hold.holdId || !eligible || pending.current === ownerKey) return;
    initialRead.current = null;
    void readFrame(hold, sessionKey).catch(unavailable);
  }, [sessionKey, online, d.fenced, d.activeInputId, hold?.state, unknownKey, pendingKey, controlHold]);
  useEffect(() => {
    if (!online || !nativeReady || !hold || controlHold !== hold.holdId || d.fenced || hasUnknown || !["active", "offline_hold"].includes(hold.state)) return;
    const key = sessionKey; const h = hold; let disposed = false;
    const timer = setInterval(() => {
      if (disposed || !current(key)) return;
      void call("manual.renew", workspace, { holdId: h.holdId }).catch((error) => {
        clearInterval(timer);
        if (!disposed) unavailable(error);
      });
    }, 10000);
    return () => { disposed = true; clearInterval(timer); };
  }, [sessionKey, online, nativeReady, d.fenced, hasUnknown, hold?.state, controlHold]);
  async function action(fn: (key: string) => Promise<unknown>) {
    const key = sessionKey;
    if (!current(key) || pending.current === ownerKey) return;
    pending.current = ownerKey; setPendingKey(ownerKey);
    try { await perform(async () => { if (current(key)) return await fn(key); }); }
    finally { if (pending.current === ownerKey) pending.current = ""; if (sameOwner(ownerKey)) setPendingKey(""); }
  }
  async function updateFrame() {
    if (!hold || !eligible || acting) return;
    const h = hold;
    await action(async (key) => {
      setControlHold(h.holdId);
      capture.current++;
      setReadyKey(""); setFrame(null);
      try {
        await readFrame(h, key);
      } catch (error) { unavailable(error); throw error; }
    });
  }
  async function input(operation: string, params: Record<string, unknown>) {
    if (!hold || blocked || !observation || !canInput(d, operation) || recorded && !["recording","stopped"].includes(recorded.state)) return;
    if (operation === "key" && (typeof params.key !== "string" || !supportedKeys.includes(params.key))) {
      setCanvasNotice("尚未派发：当前设备未公布此按键支持，未提交输入。"); return;
    }
    const h = hold; const observed = observation;
    let dispatchParams = params;
    const selector = dispatchParams.selector as { nodeId?: string } | undefined;
    const intent = ["tap", "type"].includes(operation) && typeof selector?.nodeId === "string"
      ? selection?.nodeId === selector.nodeId && selectedNativeNode(selection, sessionKey, observed)
        ? selection : captureNativeSelection(sessionKey, observed, selector.nodeId)
      : null;
    await action(async (key) => {
      if (!latest.current.controllable || latest.current.observationId !== observed.obsId) return;
      setRecordNotice(""); setCanvasNotice("");
      setControlHold(h.holdId);
      const version = ++capture.current;
      setReadyKey(""); setFrame(null);
      let prepared = observed;
      if (intent?.selector) {
        // Keep the new capture local and dispatch without waiting for its PNG.
        // Re-read only; no input is retried and no old coordinates are moved.
        try { prepared = await call("manual.observe", workspace, { holdId: h.holdId }); }
        catch (error) { unavailable(error); throw error; }
        if (!current(key) || !latest.current.controllable || version !== capture.current) return;
        const target = prepareNativeSelection(intent, key, observed, prepared);
        const node = selectedNativeNode(target, key, prepared);
        if (!target || (d.platform === "ios" && node?.clickable === false && !node.unavailableFields?.includes("clickable"))) {
          await observe(h, key, () => current(key), prepared);
          if (current(key)) setRecordNotice("尚未提交：目标、控制来源或操作历史已变化，请核对新画面并重新选择；录制草稿保留。");
          return;
        }
        dispatchParams = { ...dispatchParams, selector: target.selector };
      }
      if (!current(key) || !latest.current.controllable || version !== capture.current) return;
      const inputId = recording ? "" : crypto.randomUUID();
      const reference = recording ? undefined : requestReference("manual.input", workspace);
      let facts: ManualInputReceiptFacts = { workspaceId: workspace, deviceId: d.deviceId, holdId: h.holdId,
        method: recording ? "recording.input" : "manual.input", operation, observationId: prepared.obsId,
        screenshotRef: prepared.screenshotRef, submittedOperationId: inputId || undefined, request: reference };
      let receipt: NativeInput;
      try {
        const response = recording
          ? await recorder.input(operation as "tap" | "type" | "key" | "swipe" | "launch" | "terminate", dispatchParams, prepared.obsId)
          : await call("manual.input", workspace, { holdId: h.holdId, operationId: inputId, operation, params: dispatchParams, observationId: prepared.obsId }, reference!.requestId);
        let native: NativeInput | undefined;
        if ("recording" in response) {
          if (response.recording.workspaceId !== workspace || response.recording.deviceId !== d.deviceId || response.recording.holdId !== h.holdId)
            throw new StudioError("NATIVE_EXECUTION_INTERRUPTED", "录制回执作用域与原控制不一致；保留原请求，未确认完成。");
          facts.recordingId = response.recording.recordingId;
          native = response.input;
        } else {
          if (response.workspaceId !== workspace || response.deviceId !== d.deviceId || response.operationId !== inputId || response.kind !== "native")
            throw new StudioError("NATIVE_EXECUTION_INTERRUPTED", "操作回执作用域与原请求不一致；保留原定位符，未确认完成。");
          facts.operationReceipt = { operationId: response.operationId, state: response.state, code: response.code,
            startedAt: response.startedAt, updatedAt: response.updatedAt };
          native = "inputId" in response.result ? response.result : undefined;
        }
        if (!native && "recording" in response && response.recording.state === "incomplete" && !response.recording.pendingOperationId)
          throw new StudioError(response.recording.errorCode || "RECORDING_OPERATION_FAILED", "录制原操作未完成，Engine 未登记待结算输入；未生成成功步骤。");
        if (!native) throw new StudioError("NATIVE_EXECUTION_INTERRUPTED", "原生操作回执未确认。");
        if (!("settlement" in native) || typeof native.settlement !== "string") throw new StudioError("NATIVE_EXECUTION_INTERRUPTED", "原生操作回执缺少有效结算结果。");
        if (native.deviceId !== d.deviceId || native.holdId !== h.holdId || !recording && native.inputId !== inputId)
          throw new StudioError("NATIVE_EXECUTION_INTERRUPTED", "原生输入回执不属于原设备与控制；未确认完成。");
        facts.input = publicInputReceipt(native);
        retainInputReceipt(facts);
        receipt = native;
      } catch (error) {
        const data = error instanceof StudioError && error.data && typeof error.data === "object" && !Array.isArray(error.data)
          ? error.data as Record<string, unknown> : undefined;
        if (error instanceof StudioError && error.request?.workspaceId === workspace && error.request.method === facts.method)
          facts.request = error.request;
        facts.rpcError = { code: error instanceof StudioError ? error.code : undefined,
          settlement: typeof data?.settlement === "string" ? data.settlement : undefined,
          notAdmitted: typeof data?.notAdmitted === "boolean" ? data.notAdmitted : undefined,
          responseUnconfirmed: requestResultUnconfirmed(error) };
        retainInputReceipt(facts);
        const notAdmitted = error instanceof StudioError && !requestResultUnconfirmed(error) && !["NATIVE_EXECUTION_INTERRUPTED", "INPUT_ID_CONFLICT"].includes(error.code) &&
          data?.notAdmitted === true && (data.operationId === undefined || data.operationId === "" || data.operationId === inputId) &&
          (data.settlement === undefined || data.settlement === "" || data.settlement === "not_sent");
        if (sameOwner(ownerKey)) {
          unavailable(error);
          if (notAdmitted && current(key)) setRecordNotice(`本次输入未准入${recording ? "，未写入录制" : ""}；请核对新画面后操作，原操作不会自动重发。`);
          else if (requestResultUnconfirmed(error) || error instanceof StudioError && ["NATIVE_EXECUTION_INTERRUPTED", "INPUT_FENCED"].includes(error.code)) setUnknownKey(ownerKey);
        }
        throw error;
      }
      // The actual native receipt is independent of this view's lifetime and
      // of whether the artifact save succeeds. Never replay an input to save it.
      if (!sameOwner(ownerKey)) return;
      if (receipt.settlement !== "settled_ok") {
        const uncertain = receipt.settlement === "running" || receipt.settlement === "interrupted";
        const code = receipt.errorCode || receipt.execution?.code || facts.operationReceipt?.code || (uncertain ? "NATIVE_EXECUTION_INTERRUPTED" : "NATIVE_OPERATION_FAILED");
        const result = {
          not_sent: "未发送",
          rejected_before_effect: "生效前拒绝",
          settled_error: "执行失败（结果已确定）",
          running: "执行中（结果未确认）",
          interrupted: "执行中断（结果未确认）",
        }[receipt.settlement];
        const error = new StudioError(code, "原生操作" + result + " · " + code, facts, facts.request);
        unavailable(error);
        if (uncertain) setUnknownKey(ownerKey);
        throw error;
      }
      if (current(key)) setRecordNotice("");
      if (current(key) && latest.current.readable && (!latest.current.activeInputId || latest.current.activeInputId === receipt.inputId)) {
        try { await observe(h, key, () => current(key), undefined, receipt.inputId); }
        catch (error) { unavailable(error); throw error; }
      }
    });
  }
  async function submitText(request: ManualTextRequest) {
    if (request.target.scope !== textScope || !observation || !selected || blocked ||
        request.target.observationId !== observation.obsId || request.target.nodeId !== selected.nodeId) return;
    await input("type", { selector: { nodeId: selected.nodeId }, text: request.text, replace: request.replace });
  }
  async function recordAssertion(condition: "visible" | "text" | "checked") {
    if (!hold || !observation || !selected || !recording || blocked) return;
    const target = selected;
    const selector = selectorSuggestions(observation, target).find(item => item.unique)?.selector;
    if (!selector || target.unavailableFields?.includes(condition) ||
        condition === "text" && (target.inputProtection === "protected" || typeof target.text !== "string") ||
        condition === "checked" && typeof target.checked !== "boolean") return;
    const expected = condition === "text" ? target.text : condition === "checked" ? target.checked : undefined;
    const observed = observation;
    await action(async key => {
      const result = await recorder.input("assert", { selector, condition, ...(expected !== undefined ? {expected} : {}) }, observed.obsId);
      if (current(key) && result.assertion?.status !== "matched") throw new Error("断言未获匹配证据，未写入成功步骤。");
    });
  }

  function stop() {
    const key = sessionKey;
    if (!hold || !current(key)) return;
    initialRead.current = null;
    capture.current++;
    setReadyKey(""); setFrame(null); setSelection(null);
    void perform(async () => {
      if (current(key)) return await call("manual.stop", workspace, { deviceId: d.deviceId, holdId: hold.holdId });
    }, "停止请求已登记，等待原生结算。");
  }
  return (
    <article
      className={"device-card " + (state.status === "attention" ? "fenced" : "")}
      data-device-id={d.deviceId}
      data-device-state={state.status}
      data-search={(d.alias ?? "") + " " + d.model + " " + d.platform}
    >
      <div className="device-card-title">
        <div>
          <h2>{d.alias || d.model || d.deviceId.slice(-8)}</h2>
          <span className="muted">
            {d.platform} · {d.kind === "simulator" ? "模拟器" : d.kind === "physical" ? "真机" : "环境待确认"} · {d.osVersion || "版本待检查"}
          </span>
        </div>
        <Badge state={state.badge}>{state.label}</Badge>
      </div>
      <p className="device-state-detail" role="status">{state.detail}</p>
      {d.holdId && <p role="status" aria-label="设备占用归属">{deviceOccupancyLabel(d, deviceOccupancies, workspaces, workspace)} · <code>{d.holdId}</code></p>}
      <p className="device-carriers">{deviceCarriers(d)}</p>
      {debugIssue && <p className="warning-text">{debugIssue}</p>}
      <div
        ref={canvasFrame}
        className="phone-frame"
        tabIndex={!blocked ? 0 : -1}
        aria-label={
          (d.alias ?? d.model ?? d.platform) +
          "设备画布；按 Control Option Escape 退出焦点"
        }
        onBlur={() => cancelCanvasGesture("画布失去焦点")}
        onPointerDown={beginCanvasGesture}
        onPointerMove={moveCanvasGesture}
        onPointerUp={finishCanvasGesture}
        onPointerCancel={() => cancelCanvasGesture("系统取消了指针手势")}
        onLostPointerCapture={() => cancelCanvasGesture("指针捕获已丢失")}
        onKeyDown={(e) => {
          if (e.target !== e.currentTarget) return;
          if (e.ctrlKey && e.altKey && e.key === "Escape") {
            e.preventDefault();
            e.currentTarget.blur();
            return;
          }
          if (e.metaKey && e.key === ".") {
            e.preventDefault();
            stop();
            return;
          }
          if (blocked || document.activeElement !== e.currentTarget || workspaceView === "inspector") return;
          const key = manualCanvasKey({ key: e.key, metaKey: e.metaKey, ctrlKey: e.ctrlKey,
            altKey: e.altKey, isComposing: e.nativeEvent.isComposing });
          if (key) {
            e.preventDefault();
            void input("key", { key });
          }
        }}
        onClick={(event) => {
          if (event.target === event.currentTarget.querySelector("img[data-control-surface]")) event.preventDefault();
        }}
      >
        {preview && nativeReady ? (
          <Preview
            workspace={workspace}
            deviceId={d.deviceId}
            mode={preview}
            close={() => setPreview(null)}
          />
        ) : image ? (
          <img
            src={image}
            data-control-surface="true"
            draggable={false}
            onDragStart={(event) => event.preventDefault()}
            alt={`${d.alias ?? d.model}，采集于 ${date(observation?.studioEnd)}`}
          />
        ) : (
          <div className="canvas-empty">
            <span>▣</span>
            <p>
              {d.fenced
                ? "设备已隔离"
                : hold
                  ? "取一张新画面开始观察"
                  : "打开手工控制后观察"}
            </p>
            <small>按需截图 · 预览不代表回执</small>
          </div>
        )}
        {workspaceView === "inspector" && observation && !preview && <InspectorOverlay observation={observation}
          selected={selected?.nodeId} choose={nodeId => { if (!blocked && current(sessionKey)) setSelection(captureNativeSelection(sessionKey, observation, nodeId)); }} />}
        {d.fenced && <div className="canvas-fence">! 后续输入已阻断</div>}
      </div>
      <p className="muted" role="status">{preview ? "预览中；停止预览后操作采集画面。" : workspaceView === "inspector" ? "检查模式：画面选择只读取元素事实。需要操作时请明确点击下方操作按钮。" : "采集画面：单击点击，拖动滑动（0.1–3 秒）。"}{canvasNotice && ` ${canvasNotice}`}</p>
      {/* Keep the hint's space when focus leaves, so buttons do not move between pointerdown and pointerup. */}
      <div className="focus-hint">
        画布可发送设备支持的回车／退格／Esc · 文本请在本地草稿编辑 · ⌃⌥Esc 退出 · ⌘. 请求停止
      </div>
      <div className="capture-caption">
        {observation
          ? `新采集 #${observation.captureSeq} · ${date(observation.studioEnd)}`
          : "尚无画面"}
        <span>预览 ≠ 操作回执</span>
      </div>
      <div className="actions preview-actions">
        <button
          disabled={!online || !nativeReady || d.fenced}
          onClick={() => setPreview("screenshots")}
        >
          实时截图
        </button>
        <button
          disabled={
            !online || !nativeReady || d.fenced || d.capabilities["preview.h264"]?.status !== "available"
          }
          title="视频路径须完成设备与引擎验证；不会静默切换控制通道"
          onClick={() => setPreview("h264")}
        >
          H.264 视频
        </button>
      </div>
      <details className="device-diagnostics">
        <summary>连接诊断</summary>
        <ul className="readiness">
          {[
            ["debug", "系统调试"],
            ["program", "设备程序"],
            ["native", "原生能力"],
            ["proxy", "可选网络代理"],
          ].map(([key, title]) => (
            <li key={key}>
              <span>{title}</span>
              <span title={d.readiness[key]?.basis}>
                <Badge state={d.readiness[key]?.status ?? "unknown"} />
              </span>
            </li>
          ))}
        </ul>
        <p className="muted">设备发现：{d.presence?.basis ?? "尚未确认"} · {date(d.presence?.checkedAt)}</p>
        <p className="muted">执行连接：{d.control?.basis ?? "尚未接入"} · {date(d.control?.checkedAt)}</p>
        <p className="muted">代理与证书仅用于抓包和 Mock，不影响纯界面测试。</p>
      </details>
      <div className="actions device-actions">
        {hold ? (
          <>
            <button
              disabled={!online || !eligible || acting}
              onClick={() => void updateFrame()}
            >
              更新画面
            </button>
            <button
              disabled={!online || acting}
              onClick={() => void action(async (key) => {
                initialRead.current = null;
                capture.current++;
                setReadyKey(""); setFrame(null); setSelection(null);
                await call("manual.close", workspace, { holdId: hold.holdId });
                if (current(key)) { setFrame(null); setReadyKey(""); }
              })}
            >
              结束控制
            </button>
            <button
              className="danger"
              disabled={!online}
              onClick={stop}
            >
              ■ 停止
            </button>
          </>
        ) : (
          <button
            className="primary"
            disabled={!online || !nativeReady || d.fenced || !!d.holdId || acting}
            onClick={() => void action(async (key) => {
              try {
                const opened = await call("manual.open", workspace, { deviceId: d.deviceId });
                const openedOwner = [workspace, d.deviceId, opened.holdId, opened.epoch, d.epoch].join(":");
                if (sameOwner(ownerKey) || sameOwner(openedOwner)) {
                  initialRead.current = { owner: openedOwner, holdId: opened.holdId };
                  setControlHold(opened.holdId);
                }
              } catch (error) {
                if (error instanceof StudioError && error.code === "NATIVE_APP_SCOPE_PREPARATION_REQUIRED") {
                  if (current(key)) setSetup(true);
                  throw new StudioError(error.code, "当前执行器尚未包含本项目的 App，请先完成下方准备步骤。", error.data, error.request);
                }
                throw error;
              }
            })}
          >
            手工控制
          </button>
        )}
        {!!recovery.blockers.length && (
          <button className="attention-button" onClick={() => attention(hasUnknown)}>
            处理未确认操作
          </button>
        )}
        {recovery.canResetExecution && !hasUnknown && !acting && (
          <button
            disabled={!online}
            onClick={() => void perform(
              () => call("device.resetExecution", workspace, { deviceId: d.deviceId, holdId: d.holdId }),
              "执行会话重置请求已完成，请核对更新后的连接状态。",
            )}
          >
            重置执行会话
          </button>
        )}
        <button disabled={!online} onClick={() => setSetup(!setup)}>
          准备步骤
        </button>
      </div>
      {hold && <div className="manual-session" role="status" data-hold-id={hold.holdId}>
        {d.fenced || hold.state === "needs_attention" || hasUnknown
          ? "原手工会话已保留，后续输入已阻断"
          : !nativeReady ? "控制连接当前不可用；原手工会话已保留"
          : d.activeInputId ? "原生操作尚未结算，暂不接收新输入"
          : readingOwner === ownerKey ? "正在读取本次手工会话画面…"
          : readyKey === sessionKey ? "手工会话已连接 · 续约正常" : "原手工会话已保留，请更新画面后继续"}
        {sessionError?.owner === ownerKey && <p className="warning-text">{sessionError.message}</p>}
      </div>}
      {(recordingState?.message || recordNotice) && <p className="warning-text" role="status">{recordNotice || recordingState?.message}</p>}
      {inputReceipt?.scope === receiptScope && <ManualInputReceipt
        key={inputReceipt.value.request?.requestId ?? inputReceipt.value.input?.inputId ?? inputReceipt.value.submittedOperationId}
        value={inputReceipt.value} />}
      {(recorded || recordingState?.pending) && <button disabled={!online || recordingState?.busy} onClick={() => void perform(() => recorder.read())}>只读核查原录制请求</button>}
      <AppSDKTools key={sessionKey} workspace={workspace} device={d} hold={hold} online={online}
        ready={eligible && readyKey === sessionKey && !acting} observedApp={observation?.appContext ?? ""} perform={perform}
        recording={recordingState ? {view:recordingState,call:recorder.sdkCall} : undefined}/>
      {hold && (
        <details open={workspaceView !== "control" ? true : undefined}>
          <summary>元素树与录制</summary>
          {observation && <InspectorSelection observation={observation} selected={selected} />}
          {recording && <p className="muted">录制中：画布点击会选择可识别的控件。重叠或自定义控件请从元素树明确选择后点击。</p>}
          <ul className="tree-list">
            {nativeNodes(observation?.tree ?? []).map((n) => (
              <li key={n.nodeId}>
                <button
                  className={selected?.nodeId === n.nodeId ? "selected" : ""}
                  disabled={blocked}
                  onClick={() => {
                    if (observation && current(sessionKey) && !blocked)
                      setSelection(captureNativeSelection(sessionKey, observation, n.nodeId));
                  }}
                >
                  {n.id || n.class || n.nodeId}{" "}
                  {n.text}
                </button>
              </li>
            ))}
          </ul>
          <button type="button"
            disabled={blocked || !canInput(d, "tap") || !selected?.clickable || !selected.enabled ||
              selected.visible !== true || (recording && !selection?.selector)}
            onClick={() => { if (selected) void input("tap", { selector: { nodeId: selected.nodeId } }); }}
          >点击选中控件</button>
          <ManualTextInput scope={textScope}
            target={selected && observation ? { scope: textScope, observationId: observation.obsId, nodeId: selected.nodeId } : null}
            enabled={!blocked && canInput(d, "type")} submit={submitText} />
          <div className="actions" aria-label="设备离散按键">
            {[["Enter", "回车"], ["Backspace", "退格"], ["Escape", "Esc（Escape）"], ["Back", "返回（Back）"]].map(([key, label]) =>
              <button type="button" key={key} disabled={blocked || !canInput(d, "key") || !supportedKeys.includes(key)}
                title={!supportedKeys.includes(key) ? "当前设备未公布此按键支持" : undefined}
                onClick={() => void input("key", { key })}>{label}</button>)}
          </div>
          <p className="muted">Esc 发送 Escape 按键，返回发送 Back 按键。
            {d.capabilities.key?.status !== "available" ? "当前设备未提供可用的独立按键能力。"
              : !supportedKeys.includes("Back") ? "当前设备未公布 Back 按键支持，返回不可用。" : ""}
          </p>
          <button aria-pressed={recording} disabled={!online || recordingState?.busy || !!recordingState?.pending || (!recorded && blocked) || (!!recorded && recorded.state === "stopped")}
            onClick={() => { setRecordNotice(""); void perform(() => recorded ? recorder.stop() : recorder.start()); }}>
            {recorded && recorded.state !== "stopped" ? recorded.pendingOperationId ? "■ 停止并结算原录制" : "■ 停止并保存录制" : recorded?.state === "stopped" ? "录制已保存" : "● 录制操作"}
          </button>
          <button disabled={!recorded?.draft || recordingState?.busy || !online} onClick={() => { if (recorded?.draft) openRecordedDraft(recorded.draft); }}>
            查看已保存草稿（{recorded?.steps.length ?? 0}）
          </button>
          {recording && <div className="actions" aria-label="录制只读断言">{(["visible", "text", "checked"] as const).map(condition =>
            <button key={condition} disabled={blocked || !selected || !observation || !selectorSuggestions(observation, selected).some(item => item.unique) ||
              selected.unavailableFields?.includes(condition) || condition === "text" && (selected.inputProtection === "protected" || !selected.text) ||
              condition === "checked" && typeof selected.checked !== "boolean"}
              onClick={() => void recordAssertion(condition)}>{{visible: "添加可见断言", text: "添加文本断言", checked: "添加勾选断言"}[condition]}</button>)}</div>}
          {recorded && <details open={workspaceView === "recording" ? true : undefined}><summary>Engine TypeScript · {recorded.state} · {recorded.steps.length} 步</summary>
            {recorded.pendingOperationId && <p>尚无完整可保存源码；预览只包含已确认步骤，未确认的 SDK 调用不会成为成功操作或断言。</p>}
            <pre data-testid="recording-source">{recorded.source}</pre>
            {recorded.pendingOperationId && <p>未结算原操作：<code>{recorded.pendingOperationId}</code>；未生成成功步骤。</p>}</details>}

        </details>
      )}
      {setup && (
        <div className="preparation" ref={setupSection} tabIndex={-1}>
          <h3>接入 {d.platform}</h3>
          {wirelessConnection && <p role="status">来自无线入口：<code>{wirelessConnection.target}</code> · {wirelessConnection.checkedAt} 已确认调试网络载体，设备 <code>{d.deviceId}</code>。当前原生控制：{d.control?.status ?? "未准备"}；仍需核对下面的准备或切换结果。</p>}
          <DevicePreparation device={d} preparation={preparation} workspace={workspace} online={online} perform={perform} />
          {d.platform === "ios" && <p className="muted">iOS Agent 由本机 Vilox 准备执行连接时启动。请选择匹配的 .xctestrun 产物，从这里接入；设备桌面图标不提供独立启动入口。</p>}
          <ol>
            {(d.kind === "simulator"
              ? ["启动选定模拟器", "选择与模拟器 SDK 和 CPU 匹配的当前产物", "准备执行连接，使用 Vilox Lab 验证操作"]
              : d.platform === "ios"
              ? [
                  "开启开发者模式并信任这台电脑",
                  "选择自己的 Apple Team，构建并安装 Vilox Agent",
                  "验证设备程序和原生操作",
                  "需要无线使用时在 Device Hub 完成 Apple 设置，再核对 CoreDevice 网络载体和原生通道",
                ]
              : d.platform === "harmony"
                ? [
                    "完成 hdc 调试授权",
                    "使用自己的证书与 profile 签名 HAP",
                    "安装 Vilox Agent 并验证 UiTest",
                    "需要无线使用时连接 hdc 网络调试",
                  ]
                : [
                    "完成 USB 调试授权",
                    "安装 Vilox Agent，并启动设备程序",
                    "验证原生能力后配对无线调试",
                    "需要无线使用时验证拔线运行",
                  ]
            ).map((step) => (
              <li key={step}>{step}</li>
            ))}
          </ol>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              const f = new FormData(e.currentTarget);
              const teamId = String(f.get("teamId") ?? "").trim();
              void perform(
                () =>
                  call("device.prepare", workspace, {
                    deviceId: d.deviceId,
                    artifact: String(f.get("artifact") ?? "").trim(),
                    ...(d.platform === "harmony" ? {testArtifact: String(f.get("testArtifact") ?? "")} : {}),
                    ...(teamId ? {teamId} : {}),
                    ...(d.platform === "ios"
                      ? d.kind === "physical" ? { transport: String(f.get("transport") ?? "") } : {}
                      : { transport: "usb" }),
                  }),
                "准备结果已登记。",
              );
            }}
          >
            <label>
              {d.platform === "ios" ? "Vilox Agent 安装清单" : "设备程序产物"}
              <input name="artifact" required placeholder={d.platform === "ios" ? "选择匹配当前设备的 vilox-ios-agent-delivery.json" : "选择已构建的本机产物路径"} />
            </label>
            {d.platform === "harmony" && <label>签名测试 HAP 产物<input name="testArtifact" required placeholder="entry-ohosTest-signed.hap" /></label>}
            {d.platform === "ios" && (
              <label>
                Apple Team ID
                <input name="teamId" />
              </label>
            )}
            {d.platform === "ios" && d.kind === "physical" && <>
              <label>
                准备时要求的 Apple 连接
                <select name="transport" required defaultValue="">
                  <option value="" disabled>选择 USB 或无线</option>
                  <option value="usb">USB</option>
                  <option value="network">无线</option>
                </select>
              </label>
              <p className="muted">当前 Apple 连接：{deviceCarriers(d)}。{d.presence?.basis}
                准备前会核对所选连接；实际载体由 Apple 管理，Vilox 不会自动切换。</p>
            </>}
            <button disabled={!online || !!d.holdId || (!!d.preparationId && !preparationClosed) || (d.fenced && !preparationClosed)}>
              准备此设备
            </button>
          </form>

          <details open={!!wirelessConnection || !!switchRequest}>
            <summary>切换已准备的执行连接到无线载体</summary>
            <p className="muted">先通过无线接入入口完成系统配对与调试连接；这里核对并切换已有 Agent 执行连接。首次接入成功不代表当前执行连接已切换。</p>
            {d.platform === "ios" ? (
              <p className="muted">
                Apple 管理此设备的 CoreDevice 网络连接，无需 Android/Harmony 的载体切换。请完成 Device Hub 设置，核对当前接入与原生控制；经明确授权拔线后，再验证 Runner 和实际原生操作。
              </p>
            ) : (
              <form
                onSubmit={(event) => {
                  event.preventDefault();
                  void switchWireless();
                }}
              >
                {wirelessTargets.length ? <>
                  <label>
                    当前已发现的无线调试载体
                    <select
                      name="address"
                      value={wirelessAddress}
                      disabled={switchBusy || !!switchRequest}
                      onChange={event => setWirelessAddress(event.target.value)}
                    >
                      <option value="" disabled>选择当前载体</option>
                      {wirelessTargets.map(target => <option key={target.target} value={target.target}>
                        {target.target} · {target.label}
                      </option>)}
                    </select>
                  </label>
                  <p className="muted">候选来自当前设备发现结果；无需手动记忆或填写 IP:端口。</p>
                </> : <div role="status">
                  <p>当前设备清单没有可用的无线 carrier endpoint。请先在无线接入入口完成发现、系统配对与调试连接。</p>
                  <details>
                    <summary>手工输入调试地址（诊断回退）</summary>
                    <label>
                      设备无线调试地址
                      <input
                        name="address"
                        placeholder="手机 IP:调试端口"
                        value={wirelessAddress}
                        disabled={switchBusy || !!switchRequest}
                        onChange={event => setWirelessAddress(event.target.value)}
                      />
                    </label>
                    <p className="muted">仅在平台没有自动发现结果时使用。此地址只用于切换原执行身份，不证明系统配对、无线控制或抓包已经可用。</p>
                  </details>
                </div>}
                <p className="muted">原接入：<code>{d.preparationId || "尚未准备"}</code> · 原生会话：<code>{d.control?.sessionId || "待确认"}</code>。先完成准备并归还占用，再明确切换。</p>
                <button disabled={!online || !!d.holdId || d.fenced || !!d.activeInputId || preparation?.state !== "completed" || !d.control?.sessionId || switchBusy || !!switchRequest || !wirelessAddress.trim()}>
                  切换并核对原执行身份
                </button>
              </form>
            )}
          </details>
          {switchRequest && <div role="status"><p>原无线切换请求：<code>{switchRequest.reference.requestId}</code> · <code>{switchRequest.address}</code> · 原接入 <code>{switchRequest.preparationId}</code>。当前结果待核对；不会再次派发。</p>
            <button type="button" disabled={!online || switchBusy} onClick={() => void switchWireless(true)}>读取原切换请求回执</button></div>}
          {switchNotice && <p role="status">{switchNotice}</p>}
          <p className="muted">
            连接后即可观察与运行任务；抓包和 Mock 按需启用。
            重启和账号变更不会隐式执行。
          </p>
        </div>
      )}
    </article>
  );
}
