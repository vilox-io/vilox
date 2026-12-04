import { readFrames, writeFrame } from "./worker-ipc.js";
import { attempt } from "./runner-attempt.js";
import { AuthorRuntimeError, authorErrorEnvelope } from "./author-error.js";
import { publicWorkerError } from "./worker-ipc.js";
import {isDevicePlatform,isDeviceRuntimeKind} from "./runtime.js";

interface ActiveAttempt {
  attemptId: string;
  abort: AbortController;
  done: Promise<void>;
}

export async function runLane(): Promise<void> {
  let active: ActiveAttempt | undefined;
  const stop = () => {
    if (!active) return process.exit(0);
    active.abort.abort();
    void active.done.then(() => process.exit(0));
  };
  process.on("SIGTERM", stop);
  process.on("SIGINT", stop);
  for await (const frame of readFrames()) {
    if (frame.type === "cancel") {
      if (!active || frame.attemptId !== active.attemptId) throw new Error("WORKER_INVALID_REQUEST");
      active.abort.abort();
      continue;
    }
    if (frame.type !== "attempt" || active || typeof frame.attemptId !== "string" ||
        typeof frame.snapshotPath !== "string" || typeof frame.workspaceRoot !== "string" ||
        typeof frame.testId !== "string" ||
        typeof frame.deviceId !== "string" || !isDevicePlatform(frame.platform) ||
        !isDeviceRuntimeKind(frame.runtimeKind) ||
        typeof frame.workspaceId !== "string" || typeof frame.socket !== "string" ||
        !Number.isSafeInteger(frame.deadlineEpochMs) || (frame.deadlineEpochMs as number) < 1)
      throw new Error("WORKER_INVALID_REQUEST");
    const abort = new AbortController();
    const current: ActiveAttempt = {
      attemptId: frame.attemptId,
      abort,
      done: Promise.resolve(),
    };
    active = current;
    Object.assign(process.env, {
      VILOX_SOCKET: frame.socket,
      VILOX_ATTEMPT_ID: frame.attemptId,
      VILOX_DEVICE_ID: frame.deviceId,
      VILOX_DEVICE_PLATFORM: frame.platform,
      VILOX_DEVICE_RUNTIME_KIND: frame.runtimeKind,
      VILOX_DEBUG: frame.debug === true ? "1" : "0",
      VILOX_WORKSPACE: frame.workspaceId,
      VILOX_ATTEMPT_DEADLINE_MS: String(frame.deadlineEpochMs),
    });
    current.done = (async () => {
      try {
        const result = await attempt(frame.snapshotPath as string, frame.workspaceRoot as string, frame.testId as string, abort.signal);
        writeFrame({type: "attemptResult", attemptId: frame.attemptId, pid: process.pid,
          threadId: process.pid, retireLane: true, result});
      } catch (error) {
        writeFrame({type: "attemptResult", attemptId: frame.attemptId, pid: process.pid,
          threadId: process.pid, retireLane: true,
          ...(error instanceof AuthorRuntimeError
            ? authorErrorEnvelope(error)
            : {error: publicWorkerError(error)})});
      } finally {
        active = undefined;
      }
    })();
  }
  if (active) {
    active.abort.abort();
    await active.done;
  }
}
