import {AuthorRuntimeError,DefinitionMismatchError} from "./author-error.js";
import { readFile, writeFile } from "node:fs/promises";
import { pathToFileURL } from "node:url";
import { finalizeRegistrations, installRuntime, executeRegistration, type Runtime } from "./index.js";
import {applyProjectDefaults} from "./project.js";
import { parseJSON } from "./json.js";
import type { Snapshot } from "./runner-types.js";
import {isDevicePlatform,isDeviceRuntimeKind} from "./runtime.js";
import "./author-loader.js";
async function readJSON(path: string) { return parseJSON(await readFile(path, "utf8")); }
function withAttemptApp(config: Record<string, unknown>, appId: string, platform: string, runtimeKind: string): Record<string, unknown> {
  const snapshot = config.workspaceSnapshot && typeof config.workspaceSnapshot === "object" && !Array.isArray(config.workspaceSnapshot)
    ? config.workspaceSnapshot as Record<string, unknown>
    : {};
  const apps = snapshot.apps && typeof snapshot.apps === "object" && !Array.isArray(snapshot.apps)
    ? snapshot.apps as Record<string, string>
    : {};
  return {
    ...config,
    workspaceSnapshot: {
      ...snapshot,
      apps: {...apps, [platform]: appId, [`${platform}:${runtimeKind}`]: appId},
    },
  };
}
export async function attempt(snapshotPath: string, workspaceRoot: string, testId: string, signal: AbortSignal) {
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
  const appId = process.env.VILOX_APP_ID;
  const config = appId?.trim() ? withAttemptApp(s.config, appId, platform, runtimeKind) : s.config;
  const r: Runtime = {
    mode: "attempt",
    root: workspaceRoot,
    tests: [],
    currentFile: "",
    socket: process.env.VILOX_SOCKET,
    workspaceId: process.env.VILOX_WORKSPACE,
    attemptId: process.env.VILOX_ATTEMPT_ID,
    deviceId,
    platform,
    runtimeKind,
    deadline,
    signal,
  };
  installRuntime(r);
  const bundlePath = snapshotPath + ".attempt.mjs";
  await writeFile(bundlePath, Buffer.from(s.bundle, "base64"), { mode: 0o600 });
  try {
    await import(pathToFileURL(bundlePath).href);
    applyProjectDefaults(config,r.tests);
    finalizeRegistrations(config);
  } catch (error) {
    if (error instanceof DefinitionMismatchError) throw error;
    throw new AuthorRuntimeError("registration", "AUTHOR_REGISTRATION_ERROR", error);
  }
  const reg = r.tests.find((t) => t.id === testId);
  if (!reg || !s.manifest.some((t) => t.testId === testId))
    throw new DefinitionMismatchError();
  const failures = await executeRegistration(reg);
  const error = failures[0]?.code ?? "";
  return {
      testId,
      status: error ? "error" : "completed",
      error: error.slice(0, 200),
      failures,
      operationCount: r.rpcCount ?? 0,
      inputRefs: [...(r.inputRefs ?? [])],
  };
}
