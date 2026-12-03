import { Worker } from "node:worker_threads";
import { readFrames, writeFrame } from "./worker-ipc.js";
import {isDevicePlatform,isDeviceRuntimeKind} from "./runtime.js";

export async function runLane(): Promise<void> {
  let active: { attemptId: string; worker: Worker; done: Promise<void> } | undefined;
  const stop = () => {
    if (active) { active.worker.postMessage("cancel"); void active.done.then(() => process.exit(0)); }
    else process.exit(0);
  };
  process.on("SIGTERM", stop);
  process.on("SIGINT", stop);
  for await (const frame of readFrames()) {
    if (frame.type === "cancel") {
      if (!active || frame.attemptId !== active.attemptId) throw new Error("WORKER_INVALID_REQUEST");
      active.worker.postMessage("cancel");
      continue;
    }
    if (frame.type !== "attempt" || active || typeof frame.attemptId !== "string" ||
        typeof frame.snapshotPath !== "string" || typeof frame.testId !== "string" ||
        typeof frame.deviceId !== "string" || !isDevicePlatform(frame.platform) ||
        !isDeviceRuntimeKind(frame.runtimeKind) ||
        typeof frame.workspaceId !== "string" || typeof frame.socket !== "string" ||
        !Number.isSafeInteger(frame.deadlineEpochMs) || (frame.deadlineEpochMs as number) < 1)
      throw new Error("WORKER_INVALID_REQUEST");
    const worker = new Worker(new URL("attempt-isolate.js", import.meta.url), {
      workerData: { snapshotPath: frame.snapshotPath, testId: frame.testId },
      env: { ...process.env, VILOX_SOCKET: frame.socket,
        VILOX_ATTEMPT_ID: frame.attemptId, VILOX_DEVICE_ID: frame.deviceId, VILOX_DEVICE_PLATFORM: frame.platform, VILOX_DEVICE_RUNTIME_KIND: frame.runtimeKind, VILOX_DEBUG: frame.debug === true ? "1" : "0", VILOX_WORKSPACE: frame.workspaceId,
        VILOX_ATTEMPT_DEADLINE_MS: String(frame.deadlineEpochMs),
        VILOX_EXECUTION_TIMINGS: frame.executionTimings === true ? "1" : "0" },
    });
    const threadId = worker.threadId;
    let response: { result?: unknown; error?: string; authorError?: unknown } | undefined;
    let retireLane = false;
    const done = new Promise<void>(resolve => {
      worker.on("message", message => {
        if (message.type === "subprocess") retireLane = true;
        else if (message.type === "result") response = { result: message.result, error: message.error, authorError: message.authorError };
      });
      worker.on("error", () => { retireLane = true; });
      worker.once("exit", code => {
        active = undefined;
        writeFrame({ type: "attemptResult", attemptId: frame.attemptId, pid: process.pid, threadId,
          retireLane: retireLane || code !== 0 || !response,
          ...(code === 0 && response ? response : { error: "WORKER_CONTEXT_CRASHED" }) });
        resolve();
      });
    });
    active = { attemptId: frame.attemptId, worker, done };
  }
  // Engine closed its control fd: no author may outlive its owning Engine.
  if (active) await active.worker.terminate();
}
