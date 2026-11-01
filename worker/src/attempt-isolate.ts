import {AuthorRuntimeError,authorErrorEnvelope} from "./author-error.js";
import childProcess from "node:child_process";
import { syncBuiltinESMExports } from "node:module";
import workerThreads, { parentPort, workerData } from "node:worker_threads";
import { publicWorkerError } from "./worker-ipc.js";
import { attempt } from "./runner-attempt.js";

// Ordinary Node subprocess APIs retain the existing process-group boundary.
// Such a test retires the whole lane before its context can be sealed/reused.
// This is resource accounting for trusted author code, not an OS sandbox.
for (const name of ["spawn", "exec", "execFile", "fork", "spawnSync", "execSync", "execFileSync"] as const) {
  const original = childProcess[name];
  (childProcess as unknown as Record<string, unknown>)[name] = function (this: unknown, ...args: unknown[]) {
    parentPort!.postMessage({ type: "subprocess" });
    return Reflect.apply(original, this, args);
  };
}
// Nested Workers have their own builtin modules. A child process created there
// can survive its parent isolate, so their whole lane needs the same retirement.
const AuthorWorker = workerThreads.Worker;
workerThreads.Worker = class extends AuthorWorker {
  constructor(...args: ConstructorParameters<typeof AuthorWorker>) {
    parentPort!.postMessage({ type: "subprocess" });
    super(...args);
  }
};
syncBuiltinESMExports();

const abort = new AbortController();
parentPort!.on("message", message => { if (message === "cancel") abort.abort(); });
try {
  const result = await attempt(workerData.snapshotPath, workerData.testId, abort.signal);
  parentPort!.postMessage({ type: "result", result });
} catch (error) {
  parentPort!.postMessage({ type: "result", ...(error instanceof AuthorRuntimeError ? authorErrorEnvelope(error) : {error: publicWorkerError(error)}) });
}
// Exit this isolate after SDK cleanup, including arbitrary author timers and
// listeners. The lane publishes its receipt only after the actual exit event.
process.exit(0);
