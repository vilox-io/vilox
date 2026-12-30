import { useSyncExternalStore } from "react";
import { call, type EngineEvent } from "./bridge";
import type { MethodParams, MethodResult } from "./generated/protocol";

export type CaseRecordingState = "preparing" | "recording" | "failed";

export interface CaseRecordingSession {
  recordingId: string;
  workspaceId: string;
  deviceId: string;
  path: string;
  fromStep?: number;
  appId?: string;
  state: CaseRecordingState;
  stopping: boolean;
  error?: string;
}

export type CaseRecordingStop = MethodResult<"case.record.stop">;

const EMPTY_RECORDINGS: readonly CaseRecordingSession[] = [];
let recordings: readonly CaseRecordingSession[] = EMPTY_RECORDINGS;
const listeners = new Set<() => void>();
const pendingStops = new Map<string, Promise<CaseRecordingStop>>();
const pendingUpdates = new Map<string, {
  state: CaseRecordingState;
  error?: string;
  seq?: bigint;
}>();
const latestEventSeq = new Map<string, bigint>();

function eventSequence(event: EngineEvent) {
  if (event.seq === undefined || event.seq === "") return undefined;
  try {
    return BigInt(event.seq);
  } catch {
    return undefined;
  }
}

function forgetRecording(recordingId: string) {
  pendingUpdates.delete(recordingId);
  latestEventSeq.delete(recordingId);
}

function removeSession(recordingId: string) {
  const next = recordings.filter(session => session.recordingId !== recordingId);
  if (next.length === recordings.length) return;
  forgetRecording(recordingId);
  publish(next);
}

function publish(next: readonly CaseRecordingSession[]) {
  recordings = next;
  for (const listener of [...listeners]) listener();
}

function subscribeRecordings(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function snapshotRecordings() {
  return recordings;
}

export function useCaseRecordings() {
  return useSyncExternalStore(subscribeRecordings, snapshotRecordings, snapshotRecordings);
}

function updateSession(
  recordingId: string,
  update: (session: CaseRecordingSession) => CaseRecordingSession,
) {
  let changed = false;
  const next = recordings.map(session => {
    if (session.recordingId !== recordingId) return session;
    const updated = update(session);
    if (updated === session) return session;
    changed = true;
    return updated;
  });
  if (changed) publish(next);
}

// A prefix may have finished while the live stream was unavailable. Read
// only preparations still owned by this tab. A concurrent stop or completed
// event wins over the status request.
export function refreshPreparingRecordings() {
  for (const { workspaceId, recordingId, state, stopping } of recordings) {
    if (state !== "preparing" || stopping) continue;
    void call("case.record.get", workspaceId, { recordingId }).then(result => {
      updateSession(recordingId, current => current.stopping || current.state !== "preparing"
        ? current
        : { ...current, state: result.state, error: result.error });
    }).catch(cause => {
      if (cause?.code === "RECORDING_NOT_FOUND") {
        removeSession(recordingId);
        return;
      }
      updateSession(recordingId, current => current.stopping || current.state !== "preparing"
        ? current
        : { ...current, error: cause instanceof Error ? cause.message : "补录状态读取失败" });
    });
  }
}

export function applyCaseRecordingEvent(event: EngineEvent) {
  const data = event.data as { type?: unknown; recordingId?: unknown; state?: unknown; error?: unknown } | undefined;
  if (event.kind !== "case.record" || data?.type !== "case.record") return;
  if (typeof data.recordingId !== "string" || !data.recordingId) return;
  if (data.state !== "preparing" && data.state !== "recording" && data.state !== "failed") return;
  const recordingId = data.recordingId;
  const state: CaseRecordingState = data.state;
  const error = typeof data.error === "string" && data.error ? data.error : "";
  const seq = eventSequence(event);
  if (!recordings.some(session => session.recordingId === recordingId)) {
    const previous = pendingUpdates.get(recordingId);
    if (seq !== undefined && previous?.seq !== undefined && seq <= previous.seq) return;
    if (!previous && pendingUpdates.size >= 64) {
      const oldest = pendingUpdates.keys().next().value;
      if (oldest !== undefined) pendingUpdates.delete(oldest);
    }
    pendingUpdates.set(recordingId, {
      state,
      ...(error ? { error } : {}),
      ...(seq === undefined ? {} : { seq }),
    });
    return;
  }
  const previousSeq = latestEventSeq.get(recordingId);
  if (seq !== undefined && previousSeq !== undefined && seq <= previousSeq) return;
  if (seq !== undefined) latestEventSeq.set(recordingId, seq);
  updateSession(recordingId, session => {
    if (session.state === state && (session.error ?? "") === error) return session;
    const next = { ...session, state };
    if (error) next.error = error;
    else delete next.error;
    return next;
  });
}

export async function startCaseRecording(
  workspace: string,
  params: MethodParams<"case.record.start">,
): Promise<MethodResult<"case.record.start">> {
  const appId = params.appId?.trim();
  const result = await call("case.record.start", workspace, {
    ...params,
    appId: appId || undefined,
  });
  const pending = pendingUpdates.get(result.recordingId);
  const session: CaseRecordingSession = {
    recordingId: result.recordingId,
    workspaceId: workspace,
    deviceId: params.deviceId,
    path: params.path ?? "",
    ...(params.fromStep === undefined ? {} : { fromStep: params.fromStep }),
    ...(appId ? { appId } : {}),
    state: pending?.state ?? result.state,
    stopping: false,
  };
  if (pending?.error) session.error = pending.error;
  if (pending?.seq !== undefined) latestEventSeq.set(result.recordingId, pending.seq);
  pendingUpdates.delete(result.recordingId);
  const retained = recordings.filter(item => item.workspaceId !== workspace || item.deviceId !== params.deviceId);
  for (const removed of recordings) {
    if (!retained.some(item => item.recordingId === removed.recordingId)) {
      forgetRecording(removed.recordingId);
    }
  }
  publish([
    ...retained,
    session,
  ]);
  return result;
}

// A late unmount can follow a successful stop or a failed file commit. Only
// discard a session the client still owns and has not already stopped.
export function discardCaseRecording(workspace: string, recordingId: string) {
  if (!recordings.some(item => item.workspaceId === workspace && item.recordingId === recordingId && !item.stopping)) return;
  void stopCaseRecording(workspace, recordingId, "discard").catch(() => {});
}

export function stopCaseRecording(
  workspace: string,
  recordingId: string,
  action: "save" | "discard",
): Promise<CaseRecordingStop> {
  const pending = pendingStops.get(recordingId);
  if (pending) return pending;
  updateSession(recordingId, session =>
    session.stopping ? session : { ...session, stopping: true, error: undefined },
  );
  const stop = call("case.record.stop", workspace, { recordingId, discard: action === "discard" }).then(
    result => {
      removeSession(recordingId);
      return result;
    },
    cause => {
      const code = (cause as { code?: unknown } | null)?.code;
      if (code === "RECORDING_NOT_FOUND" || cause?.data?.recordingStopped === true) {
        removeSession(recordingId);
        throw cause;
      }
      const error = cause instanceof Error && cause.message ? cause.message : "结束录制失败";
      updateSession(recordingId, session => ({ ...session, stopping: false, error }));
      throw cause;
    },
  ).finally(() => {
    pendingStops.delete(recordingId);
  });
  pendingStops.set(recordingId, stop);
  return stop;
}
