import {AuthorRuntimeError,DefinitionMismatchError} from "./author-error.js";
import { readFile, writeFile } from "node:fs/promises";
import { dirname } from "node:path";
import { pathToFileURL } from "node:url";
import { finalizeRegistrations, installRuntime, hash, executeRegistration, type Runtime } from "./index.js";
import {applyProjectDefaults} from "./project.js";
import { PROTOCOL_VERSION } from "./generated/protocol.js";
import { snapshotHash } from "./snapshot.js";
import { parseJSON } from "./json.js";
import type { Snapshot } from "./runner-types.js";
import {isDevicePlatform,isDeviceRuntimeKind} from "./runtime.js";
import "./author-loader.js";
async function readJSON(path: string) { return parseJSON(await readFile(path, "utf8")); }
export async function attempt(snapshotPath: string, testId: string, signal: AbortSignal) {
  const deviceId = process.env.VILOX_DEVICE_ID;
  if (!deviceId?.trim()) throw new Error("ATTEMPT_DEVICE_ID_REQUIRED");
  const platform = process.env.VILOX_DEVICE_PLATFORM;
  if (!isDevicePlatform(platform)) throw new Error("ATTEMPT_DEVICE_PLATFORM_REQUIRED");
  const runtimeKind = process.env.VILOX_DEVICE_RUNTIME_KIND;
  if (!isDeviceRuntimeKind(runtimeKind)) throw new Error("ATTEMPT_DEVICE_RUNTIME_KIND_REQUIRED");
  const deadlineEpochMs = Number(process.env.VILOX_ATTEMPT_DEADLINE_MS);
  if (!Number.isSafeInteger(deadlineEpochMs) || deadlineEpochMs < 1) throw new Error("ATTEMPT_DEADLINE_REQUIRED");
  // Convert the Engine deadline once; local elapsed time uses a monotonic clock.
  const deadline = performance.now() + (deadlineEpochMs - Date.now());
  const s = (await readJSON(snapshotPath)) as Snapshot;
  const { hash: claimed, ...rest } = s;
  if (
    snapshotHash(rest) !== claimed ||
    hash(Buffer.from(s.bundle, "base64")) !== s.bundleHash ||
    s.protocolVersion !== PROTOCOL_VERSION
  )
    throw new DefinitionMismatchError();
  if (s.sourceFiles !== undefined && (Object.keys(s.sourceFiles).length !== Object.keys(s.sourceGraph).length ||
      Object.entries(s.sourceFiles).some(([path,base64]) => typeof base64 !== "string" || hash(Buffer.from(base64,"base64")) !== s.sourceGraph[path])))
    throw new DefinitionMismatchError("DEFINITION_MISMATCH: author source bytes");
  const r: Runtime = {
    mode: "attempt",
    root: dirname(snapshotPath),
    tests: [],
    assets: s.assets,
    currentFile: "",
    socket: process.env.VILOX_SOCKET,
    workspaceId: process.env.VILOX_WORKSPACE,
    attemptId: process.env.VILOX_ATTEMPT_ID,
    deviceId,
    platform,
    runtimeKind,
    deadline,
    debug: process.env.VILOX_DEBUG === "1",
    signal,
    fenced: false,
    frozen: true,
    rpcTimings: process.env.VILOX_EXECUTION_TIMINGS === "1"
      ? { origin: process.hrtime.bigint(), started: 0, finished: 0, dropped: 0, records: [] }
      : undefined,
  };
  installRuntime(r);
  const bundlePath = snapshotPath + ".attempt.mjs";
  await writeFile(bundlePath, Buffer.from(s.bundle, "base64"), { mode: 0o600 });
  try {
    await import(pathToFileURL(bundlePath).href);
    applyProjectDefaults(s.config,r.tests);
    finalizeRegistrations(s.config);
  } catch (error) {
    if (error instanceof DefinitionMismatchError) throw error;
    throw new AuthorRuntimeError("registration", "AUTHOR_REGISTRATION_ERROR", error);
  }
  const reg = r.tests.find((t) => t.id === testId);
  const expected = s.manifest.find((t) => t.testId === testId);
  if (!reg || !expected || reg.hash !== expected.hash)
    throw new DefinitionMismatchError();
  const failures = await executeRegistration(reg);
  const error = failures[0]?.code ?? "";
  return {
      testId,
      hash: reg.hash,
      status: error ? "error" : "completed",
      error: error.slice(0, 200),
      fenced: r.fenced,
      failures,
      operationCount: r.rpcCount ?? 0,
      inputRefs: [...(r.inputRefs ?? [])],
      ...(r.rpcTimings ? { rpcTimings: {
        version: 1, clock: "worker_monotonic", started: r.rpcTimings.started,
        finished: r.rpcTimings.finished, dropped: r.rpcTimings.dropped,
        records: r.rpcTimings.records,
      } } : {}),
  };
}
