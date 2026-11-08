import {AuthorRuntimeError,authorErrorEnvelope} from "./author-error.js";
import childProcess from "node:child_process";
import { syncBuiltinESMExports } from "node:module";
import workerThreads, { parentPort, workerData } from "node:worker_threads";
import { publicWorkerError } from "./worker-ipc.js";
import { attempt } from "./runner-attempt.js";

// Ordinary Node subprocess APIs retain the existing process-group boundary.
// Such a test retires the whole lane before its context can be sealed/reused.
// This is resource accounting for trusted author code, not an OS sandbox.
const subprocessCall: ProxyHandler<Function> = {
  apply(target, receiver, args) {
    parentPort!.postMessage({ type: "subprocess" });
    return Reflect.apply(target, receiver, args);
  },
};
// Async spawn/exec/execFile/fork, including Node's custom promisifiers, all
// create their child through this boundary. Keep the helper functions intact
// so their Promise.child and {stdout, stderr} contracts remain Node's own.
const childPrototype = childProcess.ChildProcess.prototype as unknown as { spawn: Function };
childPrototype.spawn = new Proxy(childPrototype.spawn, subprocessCall);
// The synchronous helpers use Node's separate native spawn path.
for (const name of ["spawnSync", "execSync", "execFileSync"] as const) {
  (childProcess as unknown as Record<string, unknown>)[name] = new Proxy(childProcess[name], subprocessCall);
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
