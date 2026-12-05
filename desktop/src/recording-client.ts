import { call, type EngineEvent } from "./bridge";

export type CaseRecordingState = "preparing" | "recording" | "failed";

export interface CaseRecordingSkip {
  action: string;
  reason: string;
}

export interface CaseRecordingUpdate {
  state: CaseRecordingState;
  error?: string;
}

export function startCaseRecording(
  workspace: string,
  params: { deviceId: string; path: string; fromStep?: number },
): Promise<{ recordingId: string; state: "preparing" | "recording" }> {
  return call("case.record.start", workspace, {
    deviceId: params.deviceId,
    path: params.path,
    ...(params.fromStep === undefined ? {} : { fromStep: params.fromStep }),
  });
}

export function stopCaseRecording(
  workspace: string,
  recordingId: string,
): Promise<{ path: string; source: string; skipped: CaseRecordingSkip[] }> {
  return call("case.record.stop", workspace, { recordingId });
}

function caseRecordingUpdate(event: EngineEvent, recordingId: string): CaseRecordingUpdate | undefined {
  const data = event.data as { type?: unknown; recordingId?: unknown; state?: unknown; error?: unknown } | undefined;
  if (event.kind !== "case.record" || data?.type !== "case.record" || data.recordingId !== recordingId) return;
  if (data.state !== "preparing" && data.state !== "recording" && data.state !== "failed") return;
  return {
    state: data.state,
    ...(typeof data.error === "string" && data.error ? { error: data.error } : {}),
  };
}

export function watchCaseRecording(
  recordingId: string,
  onChange: (update: CaseRecordingUpdate) => void,
  subscribeEngineEvents: (listener: (event: EngineEvent) => void) => () => void,
): () => void {
  const deliver = (event: EngineEvent) => {
    const update = caseRecordingUpdate(event, recordingId);
    if (update) onChange(update);
  };
  return subscribeEngineEvents(deliver);
}
