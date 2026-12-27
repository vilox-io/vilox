import { publicWorkerError, readFrames, writeFrame } from "./worker-ipc.js";
import { attempt } from "./runner-attempt.js";
import { AuthorRuntimeError, authorErrorEnvelope } from "./author-error.js";
import {isDevicePlatform,isDeviceRuntimeKind} from "./runtime.js";

// One process accepts a single attempt and its cancellation frames. The
// supervisor closes the control pipe and joins us before releasing the device.
export async function runLane(): Promise<void> {
  const abort = new AbortController();
  let attemptId: string | undefined;
  let running: Promise<void> | undefined;
  const stop = () => {
    if (!running) return process.exit(0);
    abort.abort();
    void running.then(() => process.exit(0));
  };
  process.on("SIGTERM", stop);
  process.on("SIGINT", stop);
  for await (const frame of readFrames()) {
    if (frame.type === "cancel") {
      if (!running || frame.attemptId !== attemptId) throw new Error("WORKER_INVALID_REQUEST");
      abort.abort();
      continue;
    }
    if (frame.type !== "attempt" || attemptId !== undefined || typeof frame.attemptId !== "string" ||
        typeof frame.snapshotPath !== "string" || typeof frame.workspaceRoot !== "string" ||
        typeof frame.testId !== "string" ||
        typeof frame.deviceId !== "string" || !isDevicePlatform(frame.platform) ||
        !isDeviceRuntimeKind(frame.runtimeKind) ||
        typeof frame.workspaceId !== "string" || typeof frame.appId !== "string" || !frame.appId.trim() ||
        typeof frame.socket !== "string" ||
        !Number.isSafeInteger(frame.deadlineEpochMs) || (frame.deadlineEpochMs as number) < 1)
      throw new Error("WORKER_INVALID_REQUEST");
    attemptId = frame.attemptId;
    Object.assign(process.env, {
      VILOX_SOCKET: frame.socket,
      VILOX_ATTEMPT_ID: frame.attemptId,
      VILOX_DEVICE_ID: frame.deviceId,
      VILOX_DEVICE_PLATFORM: frame.platform,
      VILOX_DEVICE_RUNTIME_KIND: frame.runtimeKind,
      VILOX_WORKSPACE: frame.workspaceId,
      VILOX_APP_ID: frame.appId,
      VILOX_ATTEMPT_DEADLINE_MS: String(frame.deadlineEpochMs),
    });
    running = (async () => {
      try {
        const result = await attempt(frame.snapshotPath as string, frame.workspaceRoot as string, frame.testId as string, abort.signal);
        writeFrame({type: "attemptResult", attemptId: frame.attemptId, result});
      } catch (error) {
        writeFrame({type: "attemptResult", attemptId: frame.attemptId,
          ...(error instanceof AuthorRuntimeError
            ? authorErrorEnvelope(error)
            : {error: publicWorkerError(error)})});
      } finally {
        running = undefined;
      }
    })();
  }
  if (running) {
    abort.abort();
    await running;
  }
}
