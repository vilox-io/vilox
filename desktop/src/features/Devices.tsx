import { useEffect, useMemo, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import { call, requestReference, StudioError } from "../bridge";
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
import { deviceState, canObserve, canInput, deviceCarriers } from "../device-state";
import { Preview } from "../Preview";
import { createCanvasGesture, type CanvasPointer, type CanvasSurface } from "../canvas-gesture";
import { recordingClient, type RecordingView } from "../recording-client";

import { captureNativeSelection, nativeNodes, prepareNativeSelection, rebindNativeSelection, selectedNativeNode, type NativeSelection } from "../native-selection";
import { manualCanvasKey, type ManualTextRequest } from "../manual-text";
import { ManualTextInput } from "./ManualTextInput";
import { InspectorOverlay, InspectorSelection } from "./Inspector";
import { selectorSuggestions } from "../inspector";
import { AppSDKTools } from "./AppSDKTools";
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
}: {
  device: Device;
  preparation?: PreparationSummary;
  manualHold?: Hold;
  workspace: string;
  online: boolean;
  perform: Perform;
  attention: () => void;
  onDraft: (workspaceId: string, reference: CaseDraftBase) => void;
  workspaceView?: "control" | "inspector" | "recording";
}) {
  const [preview, setPreview] = useState<"h264" | "screenshots" | null>(null);
  // Permission comes only from the current authenticated Studio snapshot.
  const hold = manualHold && manualHold.workspaceId === workspace &&
    manualHold.deviceId === d.deviceId && manualHold.holdId === d.holdId &&
    manualHold.ownerKind === "manual" &&
    ["active", "offline_hold", "needs_attention"].includes(manualHold.state)
      ? manualHold : null;
  const nativeReady = canObserve(d);
  const ownerKey = [workspace, d.deviceId, hold?.holdId ?? "", hold?.epoch ?? "", d.epoch].join(":");
  const sessionKey = [ownerKey, d.connectionGeneration ?? "", d.control?.sessionId ?? "", d.control?.status ?? "unprepared", nativeReady].join(":");
  const [frame, setFrame] = useState<{ key: string; observation: Observation; image: string } | null>(null);
  const [readyKey, setReadyKey] = useState("");
  const [controlHold, setControlHold] = useState("");
  const [unknownKey, setUnknownKey] = useState("");
  const [pendingKey, setPendingKey] = useState("");
  const [recoveringKey, setRecoveringKey] = useState("");
  const [sessionError, setSessionError] = useState<{ key: string; message: string } | null>(null);
  const pending = useRef("");
  const capture = useRef(0);
  const latest = useRef({ key: sessionKey, owner: ownerKey, online, mounted: true, controllable: false, observationId: "" });
  const hasUnknown = unknownKey === ownerKey;
  const state = deviceState(d, preparation, hold, hasUnknown);
  const eligible = !!hold && nativeReady && !d.fenced && hold.state !== "needs_attention" && !d.activeInputId && !hasUnknown;
  const visibleFrame = frame?.key === sessionKey && eligible ? frame : null;
  const observation = visibleFrame?.observation ?? null;
  const image = visibleFrame?.image ?? "";
  latest.current = { ...latest.current, key: sessionKey, owner: ownerKey, online, controllable: eligible, observationId: observation?.obsId ?? "" };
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
  const preparationClosed=preparation?.state==="resources_closed";
  const [focused, setFocused] = useState(false);
  const acting = pendingKey === ownerKey || recoveringKey === sessionKey || recordingState?.busy === true || !!recordingState?.pending;
  const blocked = !online || !eligible || readyKey !== sessionKey || !observation || acting;
  const [canvasNotice, setCanvasNotice] = useState("");
  const gesture = useRef(createCanvasGesture());
  const canvasSequence = useRef<{ frame: HTMLDivElement; surface: HTMLImageElement; pointerId: number; cleanup: () => void } | null>(null);
  const viewportKey = JSON.stringify(observation?.viewport ?? null);
  const canvasPermissions = [canInput(d, "tap"), canInput(d, "swipe")].join(":");
  const canvasContext = useRef({ allowed: false, sessionKey, ownerKey, observationId: "", viewport: viewportKey,
    physicalSize: [] as number[], image: "", permissions: canvasPermissions });
  if (canvasContext.current.permissions !== canvasPermissions) gesture.current.cancel();
  canvasContext.current = { allowed: workspaceView !== "inspector" && !blocked && !preview && (canInput(d, "tap") || canInput(d, "swipe")), sessionKey, ownerKey, observationId: observation?.obsId ?? "",
    viewport: viewportKey, physicalSize: Array.isArray(observation?.viewport.physicalSize) ? observation.viewport.physicalSize : [], image, permissions: canvasPermissions };
  // Invalidate synchronously even when a blocked render is immediately followed
  // by an eligible one. A gesture never resumes across an upstream block.
  if (blocked || preview || workspaceView === "inspector") gesture.current.cancel();
  function cancelCanvasGesture() {
    gesture.current.cancel();
    const sequence = canvasSequence.current;
    canvasSequence.current = null;
    if (!sequence) return;
    sequence.cleanup();
    try { if (sequence.frame.hasPointerCapture(sequence.pointerId)) sequence.frame.releasePointerCapture(sequence.pointerId); }
    catch { /* Cancellation never submits an input. */ }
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
    if (canvasSequence.current) { cancelCanvasGesture(); return; }
    const frame = event.currentTarget;
    const surface = frame.querySelector<HTMLImageElement>("img[data-control-surface]");
    if (!surface || event.target !== surface) return;
    const snapshot = canvasSurface(frame, surface);
    if (!snapshot || !gesture.current.begin(snapshot, canvasPointer(event))) return;
    event.preventDefault();
    setCanvasNotice("");
    const interrupt = () => { if (canvasSequence.current === sequence) cancelCanvasGesture(); };
    const otherPointer = (next: PointerEvent) => {
      if (next.pointerId !== event.pointerId || !next.isPrimary || next.button !== 0) interrupt();
    };
    let resized: ResizeObserver | undefined;
    const cleanup = () => {
      window.removeEventListener("blur", interrupt);
      window.removeEventListener("resize", interrupt);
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
      window.addEventListener("blur", interrupt);
      window.addEventListener("resize", interrupt);
      window.addEventListener("pointerdown", otherPointer, true);
      if (typeof ResizeObserver === "function") {
        resized = new ResizeObserver(() => {
          const currentSurface = canvasSurface(frame, surface);
          if (!currentSurface || currentSurface.rect.left !== snapshot.rect.left || currentSurface.rect.top !== snapshot.rect.top ||
              currentSurface.rect.width !== snapshot.rect.width || currentSurface.rect.height !== snapshot.rect.height) interrupt();
        });
        resized.observe(surface);
      }
      frame.focus({ preventScroll: true });
    } catch {
      cancelCanvasGesture();
      setCanvasNotice("尚未执行：当前画布无法保持完整指针手势，请使用元素控件操作。");
    }
  }
  function moveCanvasGesture(event: ReactPointerEvent<HTMLDivElement>) {
    const sequence = canvasSequence.current;
    if (!sequence || !gesture.current.active()) { if (sequence) cancelCanvasGesture(); return; }
    event.preventDefault();
    try {
      const coalesced = event.nativeEvent.getCoalescedEvents?.() ?? [];
      for (const sample of [...coalesced, event.nativeEvent]) {
        if (gesture.current.move(canvasSurface(sequence.frame, sequence.surface), canvasPointer(sample))) {
          cancelCanvasGesture(); return;
        }
      }
    } catch {
      cancelCanvasGesture();
      setCanvasNotice("尚未执行：无法确认完整指针轨迹，请重新操作。");
    }
  }
  function finishCanvasGesture(event: ReactPointerEvent<HTMLDivElement>) {
    const sequence = canvasSequence.current;
    if (!sequence) return;
    event.preventDefault();
    const snapshot = canvasSurface(sequence.frame, sequence.surface);
    const result = gesture.current.finish(snapshot, canvasPointer(event));
    cancelCanvasGesture();
    if (!result) return;
    if ("cancelled" in result) {
      setCanvasNotice(result.cancelled === "duration" ? "尚未执行：滑动须持续 0.1–3 秒，未提交输入。"
        : result.cancelled === "returned" ? "尚未执行：拖动回到起点，未提交输入。" : "尚未执行：手势期间画面或指针已变化。");
      return;
    }
    if (!snapshot || snapshot.sessionKey !== sessionKey || snapshot.observationId !== observation?.obsId) return;
    void input(result.operation, result.params);
  }
  useEffect(() => {
    cancelCanvasGesture();
    setCanvasNotice("");
    return cancelCanvasGesture;
  }, [sessionKey, observation?.obsId, viewportKey, image, blocked, preview, canvasPermissions]);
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
  useEffect(() => {
    latest.current.mounted = true;
    return () => { latest.current.mounted = false; capture.current++; };
  }, []);
  useEffect(() => {
    capture.current++;
    setFrame(null); setReadyKey(""); setRecoveringKey(""); setPreview(null); setSelection(null);
    setRecordNotice(""); setFocused(false);
    setSessionError(null);
  }, [sessionKey]);
  useEffect(() => {
    recorder.attach(); setRecordingView(recorder.snapshot());
    if (online && hold) void recorder.read().catch(error => { if (current(sessionKey)) setRecordNotice(error instanceof Error ? error.message : "录制状态不可用"); });
    return () => recorder.detach();
  }, [recorder, online]);
  async function observe(h: Hold, key: string, alive = () => current(key), captured?: Observation) {
    const version = ++capture.current;
    const obs = captured ?? await call("manual.observe", workspace, { holdId: h.holdId });
    if (!alive() || !latest.current.controllable || version !== capture.current) return false;
    let nextImage = "";
    if (obs.screenshotRef) {
      const ev = await call("evidence.read", workspace, { evidenceId: obs.screenshotRef });
      if (!alive() || !latest.current.controllable || version !== capture.current) return false;
      nextImage = "data:image/png;base64," + ev.base64;
    }
    setSelection((previous) => alive() && latest.current.controllable && version === capture.current
      ? rebindNativeSelection(previous, key, obs) : previous);
    setFrame({ key, observation: obs, image: nextImage });
    setReadyKey(key); setSessionError(null);
    return true;
  }
  function unavailable(key: string, error: unknown) {
    if (!current(key)) return;
    capture.current++;
    setReadyKey(""); setFrame(null); setSelection(null);
    setSessionError({ key, message: error instanceof Error ? error.message : "会话不可用，请核对执行引擎状态" });
  }
  // Merely viewing devices must not join or renew a CLI-owned session. Only
  // an explicit control/update action in this view enables its native reads.
  useEffect(() => {
    if (!online || !hold || controlHold !== hold.holdId || !eligible || pending.current === ownerKey || (readyKey === sessionKey && frame?.key === sessionKey)) return;
    const h = hold; const key = sessionKey; let disposed = false;
    const alive = () => !disposed && current(key);
    setRecoveringKey(key);
    void (async () => {
      await call("manual.renew", workspace, { holdId: h.holdId });
      if (!alive() || !latest.current.controllable) return;
      await observe(h, key, alive);
    })().catch((error) => { if (alive()) unavailable(key, error); })
      .finally(() => { if (alive()) setRecoveringKey(""); });
    return () => { disposed = true; if (current(key)) setRecoveringKey(""); };
  }, [sessionKey, online, d.fenced, d.activeInputId, hold?.state, unknownKey, pendingKey, controlHold]);
  useEffect(() => {
    if (!online || !nativeReady || !hold || controlHold !== hold.holdId || d.fenced || hasUnknown || !["active", "offline_hold"].includes(hold.state)) return;
    const key = sessionKey; const h = hold; let disposed = false;
    const timer = setInterval(() => {
      if (disposed || !current(key)) return;
      void call("manual.renew", workspace, { holdId: h.holdId }).catch((error) => {
        clearInterval(timer);
        if (!disposed) unavailable(key, error);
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
        await call("manual.renew", workspace, { holdId: h.holdId });
        if (current(key) && latest.current.controllable) await observe(h, key);
      } catch (error) { unavailable(key, error); throw error; }
    });
  }
  async function input(operation: string, params: Record<string, unknown>) {
    if (!hold || blocked || !observation || !canInput(d, operation) || recorded && !["recording","stopped"].includes(recorded.state)) return;
    const h = hold; const observed = observation;
    let dispatchParams = params;
    const selector = dispatchParams.selector as { nodeId?: string } | undefined;
    const intent = ["tap", "type"].includes(operation) && typeof selector?.nodeId === "string"
      ? selection?.nodeId === selector.nodeId && selectedNativeNode(selection, sessionKey, observed)
        ? selection : captureNativeSelection(sessionKey, observed, selector.nodeId)
      : null;
    await action(async (key) => {
      if (!latest.current.controllable || latest.current.observationId !== observed.obsId) return;
      const version = ++capture.current;
      setReadyKey(""); setFrame(null);
      let prepared = observed;
      if (intent?.selector) {
        // Keep the new capture local and dispatch without waiting for its PNG.
        // Re-read only; no input is retried and no old coordinates are moved.
        try { prepared = await call("manual.observe", workspace, { holdId: h.holdId }); }
        catch (error) { unavailable(key, error); throw error; }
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
      const inputId = crypto.randomUUID();
      let receipt: { settlement: string };
      try {
        const response = recording
          ? await recorder.input(operation as "tap" | "type" | "key" | "swipe" | "launch" | "terminate", dispatchParams, prepared.obsId)
          : await call("manual.input", workspace, { holdId: h.holdId, operationId: inputId, operation, params: dispatchParams, observationId: prepared.obsId });
        const native = "recording" in response ? response.input : response.result;
        if (!native && "recording" in response && response.recording.state === "incomplete" && !response.recording.pendingOperationId)
          throw new StudioError(response.recording.errorCode || "RECORDING_OPERATION_FAILED", "录制原操作未完成，Engine 未登记待结算输入；未生成成功步骤。");
        if (!native) throw new StudioError("NATIVE_EXECUTION_INTERRUPTED", "原生操作回执未确认。");
        if (!("settlement" in native) || typeof native.settlement !== "string") throw new StudioError("NATIVE_EXECUTION_INTERRUPTED", "原生操作回执缺少有效结算结果。");
        receipt = native;
      } catch (error) {
        const facts = error instanceof StudioError && error.data && typeof error.data === "object" && !Array.isArray(error.data)
          ? error.data as Record<string, unknown> : undefined;
        const notAdmitted = error instanceof StudioError && !["NATIVE_EXECUTION_INTERRUPTED", "STUDIO_UNREACHABLE", "INPUT_ID_CONFLICT"].includes(error.code) &&
          facts?.notAdmitted === true && (facts.operationId === undefined || facts.operationId === "" || facts.operationId === inputId) &&
          (facts.settlement === undefined || facts.settlement === "" || facts.settlement === "not_sent");
        if (sameOwner(ownerKey)) {
          unavailable(key, error);
          if (notAdmitted) setRecordNotice("本次输入未准入，未写入录制；请核对新画面后操作，原操作不会自动重发。");
          else if (!(error instanceof StudioError) || ["NATIVE_EXECUTION_INTERRUPTED", "INPUT_FENCED", "STUDIO_UNREACHABLE"].includes(error.code)) setUnknownKey(ownerKey);
        }
        throw error;
      }
      // The actual native receipt is independent of this view's lifetime and
      // of whether the artifact save succeeds. Never replay an input to save it.
      if (!sameOwner(ownerKey)) return;
      if (receipt.settlement !== "settled_ok") {
        const uncertain = receipt.settlement.startsWith("unknown") || ["running","interrupted"].includes(receipt.settlement);
        const error = new StudioError(uncertain ? "NATIVE_EXECUTION_INTERRUPTED" : "NATIVE_OPERATION_FAILED", "原生操作未成功完成：" + receipt.settlement);
        unavailable(key, error);
        if (uncertain) setUnknownKey(ownerKey);
        throw error;
      }
      if (current(key) && latest.current.controllable) {
        try { await observe(h, key); }
        catch (error) { unavailable(key, error); throw error; }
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
      <p className="device-state-detail" role="status">{state.detail}{d.holdId ? " · 已占用" : ""}</p>
      <p className="device-carriers">{deviceCarriers(d)}</p>
      <div
        className={"phone-frame " + (focused ? "focused" : "")}
        tabIndex={!blocked ? 0 : -1}
        aria-label={
          (d.alias ?? d.model ?? d.platform) +
          "设备画布；按 Control Option Escape 退出焦点"
        }
        onFocus={() => setFocused(true)}
        onBlur={() => { cancelCanvasGesture(); setFocused(false); }}
        onPointerDown={beginCanvasGesture}
        onPointerMove={moveCanvasGesture}
        onPointerUp={finishCanvasGesture}
        onPointerCancel={cancelCanvasGesture}
        onLostPointerCapture={cancelCanvasGesture}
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
          if (blocked || !focused || workspaceView === "inspector") return;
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
      <div className={"focus-hint" + (focused ? " visible" : "")} aria-hidden={!focused}>
        画布仅接收回车／退格／Esc · 文本请在本地草稿编辑 · ⌃⌥Esc 退出 · ⌘. 请求停止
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
            onClick={() => void action(async () => {
              const opened = await call("manual.open", workspace, { deviceId: d.deviceId });
              if (latest.current.mounted) setControlHold(opened.holdId);
            })}
          >
            手工控制
          </button>
        )}
        {state.status === "attention" && (
          <button className="attention-button" onClick={attention}>
            处理未确认操作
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
          : recoveringKey === sessionKey ? "正在恢复现有手工会话…"
          : readyKey === sessionKey ? "手工会话已连接 · 续约正常" : "原手工会话已保留，请更新画面后继续"}
        {sessionError?.key === sessionKey && <p className="warning-text">{sessionError.message}</p>}
      </div>}
      {(recordingState?.message || recordNotice) && <p className="warning-text" role="status">{recordNotice || recordingState?.message}</p>}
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
            {[["Enter", "回车"], ["Backspace", "退格"], ["Escape", "返回（Esc）"]].map(([key, label]) =>
              <button type="button" key={key} disabled={blocked || !canInput(d, "key")}
                onClick={() => void input("key", { key })}>{label}</button>)}
          </div>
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
        <div className="preparation">
          <h3>接入 {d.platform}</h3>
          <DevicePreparation device={d} preparation={preparation} workspace={workspace} online={online} perform={perform} />
          <ol>
            {(d.kind === "simulator"
              ? ["启动选定模拟器", "选择与模拟器 SDK 和 CPU 匹配的当前产物", "准备执行连接，使用 Vilox Demo 验证操作"]
              : d.platform === "ios"
              ? [
                  "开启开发者模式并信任这台电脑",
                  "选择自己的 Apple Team，构建并安装 Runner",
                  "验证设备程序和原生操作",
                  "需要无线使用时启用 Xcode 网络连接",
                ]
              : d.platform === "harmony"
                ? [
                    "完成 hdc 调试授权",
                    "使用自己的证书与 profile 签名 HAP",
                    "安装测试程序并验证 UiTest",
                    "需要无线使用时连接 hdc 网络调试",
                  ]
                : [
                    "完成 USB 调试授权",
                    "安装 Vilox Mobile，并启动设备程序",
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
                    transport: "usb",
                  }),
                "准备结果已登记。",
              );
            }}
          >
            <label>
              设备程序产物
              <input name="artifact" required placeholder="选择已构建的本机产物路径" />
            </label>
            {d.platform === "harmony" && <label>签名测试 HAP 产物<input name="testArtifact" required placeholder="entry-ohosTest-signed.hap" /></label>}
            {d.platform === "ios" && (
              <label>
                Apple Team ID
                <input name="teamId" />
              </label>
            )}
            <button disabled={!online || !!d.holdId || (!!d.preparationId && !preparationClosed) || (d.fenced && !preparationClosed)}>
              准备此设备
            </button>
          </form>

          <details>
            <summary>切换到无线调试通道</summary>
            {d.platform === "ios" ? (
              <p className="muted">
                在 Xcode 中启用此设备的网络连接，再拔线验证 Runner
                和原生通道。
              </p>
            ) : (
              <form
                onSubmit={(event) => {
                  event.preventDefault();
                  const form = new FormData(event.currentTarget);
                  void perform(
                    () =>
                      call("device.connectWireless", workspace, {
                        deviceId: d.deviceId,
                        address: String(form.get("address") ?? ""),
                        ...(d.platform === "android" && form.get("pairAddress")
                          ? {
                              pairAddress: String(form.get("pairAddress") ?? ""),
                              pairCode: String(form.get("pairCode") ?? ""),
                            }
                          : {}),
                      }),
                    "已核对网络调试与原生身份；拔线验证仍须另行完成。",
                  );
                }}
              >
                <label>
                  设备无线调试地址
                  <input
                    name="address"
                    required
                    placeholder="手机 IP:调试端口"
                  />
                </label>
                {d.platform === "android" && (
                  <>
                    <label>
                      Android 无线配对地址（需要配对时）
                      <input
                        name="pairAddress"
                        placeholder="手机 IP:配对端口"
                      />
                    </label>
                    <label>
                      临时配对码
                      <input
                        name="pairCode"
                        type="password"
                        autoComplete="off"
                      />
                    </label>
                  </>
                )}
                <button disabled={!online || !!d.holdId || d.fenced}>
                  连接并核对身份
                </button>
              </form>
            )}
          </details>
          <p className="muted">
            连接后即可观察与运行任务；抓包和 Mock 按需启用。
            重启和账号变更不会隐式执行。
          </p>
        </div>
      )}
    </article>
  );
}
