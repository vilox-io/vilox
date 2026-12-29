import { useState } from "react";
import { call } from "./bridge";
import type {
  RunCellRef,
  Run as GeneratedRun,
  RunAttachment as GeneratedRunAttachment,
  RunCell as GeneratedRunCell,
  RunCommit as GeneratedRunCommit,
  RunDetails as GeneratedRunDetails,
  RunPreflight,
  CaseEntry,
  RunApp as GeneratedRunApp,
  ReproExportResult,
  ReproImportResult,
  RunResult as GeneratedRunResult,
  RunSummary as GeneratedRunSummary,
  DeviceSummary,
  RunDeviceSnapshot,
  NetworkFlowSummary,
  NetworkTrace,
  NativeActTiming,
  NativeActResult,
  VisualReviewDetails,
} from "./generated/protocol";
import { deviceName as deviceDisplayName, deviceSummaryLine } from "./device-display";

export type RunKind = "run" | "qualify";

export type RunCommit = GeneratedRunCommit & { source?: string; repo?: string };
export type RunAttachment = GeneratedRunAttachment;
export type RunCell = GeneratedRunCell;
export type RunResult = GeneratedRunResult;
export type RunSummary = GeneratedRunSummary;
export type RunPlan = GeneratedRun;

export interface RunAssertion {
  afterUnknownInput?: boolean;
  matcher?: string;
  negated?: boolean;
  id?: string;
  kind?: string;
  rejectedStep?: number;
  observationSteps?: number[];
  expected?: unknown;
  actual?: unknown;
  modelJudged?: boolean;
}

export interface RunStep {
  network?: NetworkTrace;
  nativeTiming?: NativeActTiming;
  nativeDiagnostics?: NativeActResult["diagnostics"];
  nativeEffect?: NativeActResult["effect"];
  inputSent?: boolean;
  inputPartial?: boolean;
  nativeTarget?: NativeActResult["target"];
  nativeAction?: string;
  finishedAt?: string;
  transfers?: {
    stage: "headers" | "headersStalled" | "body" | "bodyStalled" | "decode" | "complete" | "waitExpired";
    waitMs: number;
    readMs: number;
    receivedBytes: number;
    expectedBytes: number;
  }[];
  evidenceTiming?: { source: "operation" | "postOperation" | "checkedTree"; durationMs: number };
  review?: {
    startedAt: string;
    durationMs: number;
    failed: boolean;
    httpStatus?: number;
    details?: VisualReviewDetails;
    modelCalls?: Array<{
      capability: string;
      model: string;
      durationMs: number;
      inputTokens?: number;
      outputTokens?: number;
      errorCode?: string;
    }>;
    referenceImage?: string;
    referenceKey?: string;
    referenceVersion?: string;
    referencePlatform?: string;
    referenceCreated?: boolean;
  };
  attempt?: number;
  index: number;
  action: string;
  target?: string;
  startedAt?: string;
  durationMs?: number;
  status: string;
  error?: string;
  evidenceError?: string;
  screenshot?: string;
  tree?: string;
  assertion?: RunAssertion;
}

export type RunFlow = Partial<Omit<NetworkFlowSummary, "status">> & {
  id?: string;
  status?: number | string;
  size?: number;
  host?: string;
  path?: string;
};

export type CaseSummary = CaseEntry;

export type DeviceLike = DeviceSummary;

export interface RunGet {
  timingSummary?: GeneratedRunDetails["timingSummary"];
  externalExecution?: GeneratedRunDetails["externalExecution"];
  bindings?: GeneratedRunDetails["bindings"];
  bindingsError?: GeneratedRunDetails["bindingsError"];
  rerunResolution?: GeneratedRunDetails["rerunResolution"];
  remainingCells?: GeneratedRunDetails["remainingCells"];
  deviceStats: GeneratedRunDetails["deviceStats"];
  timings?: GeneratedRunDetails["timings"];
  matrix: GeneratedRunDetails["matrix"];
  run: GeneratedRunDetails["run"];
  result: GeneratedRunDetails["result"] | null;
}

export type RunExport = ReproExportResult;
export type RunImport = ReproImportResult;
export type RunDeviceMap = Record<string, string>;

export const rpc = call as unknown as <T>(
  method: string,
  workspaceId: string,
  params?: Record<string, unknown>,
) => Promise<T>;

export function isRunActive(status?: string) {
  return status === "queued" || status === "running";
}

export function needsRerun(status: string) {
  return ["failed", "unstable", "unverified", "blocked", "interrupted"].includes(status);
}

export function runNeedsAttention(run: RunSummary) {
  if (isRunActive(run.status) || run.rerunResolution?.status === "passed") return false;
  return needsRerun(run.rerunResolution?.status ?? run.status) || Boolean(run.evidenceIncomplete || run.cleanupErrors?.length);
}

export function runPhaseLabel(run: RunPlan | RunSummary | RunResult, result?: RunResult | null) {
  if (run.status !== "running") return;
  switch (run.phase ?? result?.phase) {
    case "preparing": return "准备中";
    case "running": return "运行中";
    case "finishing": return "收尾中";
    case "pausing": return "正在暂停";
    case "paused": return "已暂停";
  }
}

export function runErrorCode(error: string) {
  const value = error.trim();
  return value.match(/^([A-Z][A-Z0-9_]+)(?=\s*:|\s+|$)/)?.[1] ?? value;
}

export function assertionFailureLabel(error?: string) {
  if (error && runErrorCode(error) === "ASSERTION_UNVERIFIED") return "无法判定";
}

export function runCaseIds(run: RunPlan | RunSummary) {
  return (run.cases ?? []).map(value => typeof value === "string" ? value : value.caseId || value.path);
}

export function runDeviceIds(run: RunPlan | RunSummary) {
  return (run.devices ?? []).filter((value, index, all) => !!value && all.indexOf(value) === index);
}

export function rerunDeviceCompatible(
  source: RunDeviceSnapshot | undefined,
  device: DeviceLike | undefined,
) {
  return Boolean(
    source?.platform && source.kind
    && device?.platform === source.platform
    && device.kind === source.kind,
  );
}

export function cellKey(caseId: string, deviceId: string) {
  return caseId + "\u0000" + deviceId;
}

export function attemptPath(cell: Pick<RunCell, "caseId" | "deviceId" | "attempt">) {
  return `${cell.caseId}/${cell.deviceId}/attempts/${String(cell.attempt).padStart(3, "0")}`;
}

export function cellDirectory(runId: string, cell: Pick<RunCell, "caseId" | "deviceId" | "attempt">) {
  return `runs/${runId}/${attemptPath(cell)}`;
}

export function runFilePath(
  runId: string,
  cell: Pick<RunCell, "caseId" | "deviceId" | "attempt">,
  file?: string,
) {
  if (!file) return "";
  const clean = file.replace(/^\/+/, "");
  if (clean.startsWith("runs/")) return clean;
  if (clean.startsWith(`${cell.caseId}/${cell.deviceId}/`)) return `runs/${runId}/${clean}`;
  return cellDirectory(runId, cell).replace(/\/+$/, "") + "/" + clean;
}

export function caseFileName(path: string) {
  const name = path.replace(/[\\/]+$/, "").split(/[\\/]/).pop() ?? path;
  return name.replace(/\.vilox\.ts$/, "").replace(/\.(ts|tsx|js|jsx)$/, "");
}

export function caseRunSelector(item: Pick<CaseSummary, "path" | "testId">) {
  return item.testId ? `${item.path}#${item.testId}` : item.path;
}

export function caseAppliesToDevice(
  item: Pick<CaseSummary, "platforms" | "runtimeKinds">,
  device: Pick<DeviceLike, "platform" | "kind">,
) {
  const platforms = item.platforms ?? [];
  const runtimeKinds = item.runtimeKinds ?? [];
  return (platforms.length === 0 || platforms.includes(device.platform))
    && (runtimeKinds.length === 0 || runtimeKinds.includes(device.kind));
}

export function deviceName(deviceId: string, devices: readonly (DeviceLike | RunDeviceSnapshot)[]) {
  const device = devices.find(item => item.deviceId === deviceId);
  const name = deviceDisplayName(device, deviceId);
  return device && !("name" in device) && !device.model?.trim()
    ? `${deviceSummaryLine(device)} · ${name}`
    : name;
}

export function formatSize(bytes?: number) {
  if (bytes === undefined) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(1)} GB`;
}

export function formatDuration(ms?: number) {
  if (ms === undefined || !Number.isFinite(ms) || ms < 0) return "—";
  const totalMilliseconds = Math.round(ms);
  if (totalMilliseconds < 1000) return `${totalMilliseconds} 毫秒`;
  const totalSeconds = Math.floor(totalMilliseconds / 1000);
  const milliseconds = totalMilliseconds % 1000;
  const seconds = totalSeconds % 60;
  const totalMinutes = Math.floor(totalSeconds / 60);
  const minutes = totalMinutes % 60;
  const hours = Math.floor(totalMinutes / 60);
  const secondsLabel = `${seconds}.${String(milliseconds).padStart(3, "0")} 秒`;
  if (hours) return `${hours} 时 ${minutes} 分 ${secondsLabel}`;
  if (minutes) return `${minutes} 分 ${secondsLabel}`;
  return secondsLabel;
}

export function runStartedAt(run: RunPlan | RunSummary) {
  return run.startedAt ?? run.createdAt ?? "";
}

function runFinishedAt(run: RunPlan | RunSummary) {
  return run.finishedAt ?? "";
}

function parseRFC3339(value?: string) {
  const match = value?.match(
    /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d+))?(Z|[+-]\d{2}:\d{2})$/,
  );
  if (!match) return undefined;
  const milliseconds = Date.parse(match[1] + match[3]);
  if (!Number.isFinite(milliseconds)) return undefined;
  const nanoseconds = Number((match[2] ?? "").slice(0, 9).padEnd(9, "0"));
  return { milliseconds, nanoseconds };
}

export function runDuration(run: RunPlan | RunSummary, result?: RunResult | null) {
  if (isRunActive(run.status)) {
    const start = Date.parse(runStartedAt(run));
    const end = Date.now();
    return Number.isFinite(start) && end >= start ? end - start : undefined;
  }
  const start = parseRFC3339(run.startedAt) ?? parseRFC3339(result?.startedAt);
  const end = parseRFC3339(runFinishedAt(run)) ?? parseRFC3339(result?.finishedAt);
  if (!start || !end) return undefined;
  const duration = end.milliseconds - start.milliseconds
    + (end.nanoseconds - start.nanoseconds) / 1_000_000;
  if (duration >= 0) return duration;
  return undefined;
}

export async function listRuns(workspace: string) {
  const value = await rpc<RunSummary[]>("run.list", workspace, {});
  if (!Array.isArray(value)) throw new Error("运行列表格式无效");
  return value;
}

export async function listCases(workspace: string, options?: { collect?: boolean }) {
  const value = await rpc<CaseSummary[]>("case.list", workspace, {
    ...(options?.collect ? { collect: true } : {}),
  });
  if (!Array.isArray(value)) throw new Error("用例列表格式无效");
  return value;
}

export async function getRun(workspace: string, runId: string) {
  const value = await rpc<RunGet>("run.get", workspace, { runId });
  if (!value?.run?.runId) throw new Error("运行详情格式无效");
  return value;
}

async function startRun(
  workspace: string,
  params: { cases: string[]; deviceIds: string[]; kind?: RunKind; repeat?: number; order?: "sequential" | "random"; seed?: number; scene?: string; cells?: RunCellRef[]; referenceDeviceId?: string; appId?: string; project?: string; app?: GeneratedRunApp; requireDevicesIdle?: boolean },
) {
  const value = await rpc<{ runId: string }>("run.start", workspace, params);
  if (!value?.runId) throw new Error("运行未返回 runId");
  return value;
}

export async function preflightRun(
  workspace: string,
  params: { cases: string[]; deviceIds: string[]; appId?: string; repeat?: number; project?: string; scene?: string; cells?: RunCellRef[]; referenceDeviceId?: string; app?: GeneratedRunApp },
) {
  const value = await rpc<RunPreflight>("run.preflight", workspace, params);
  if (!value || !Array.isArray(value.checks) || !Array.isArray(value.readiness)
    || !Array.isArray(value.ready?.cells) || !Array.isArray(value.authoring?.cells)) {
    throw new Error("预检查返回格式无效");
  }
  return value;
}

export async function rerunRun(
  workspace: string,
  params: {
    runId: string;
    mode?: "current" | "reproduce";
    cells?: Array<{ caseId: string; deviceId: string }>;
    deviceMap?: RunDeviceMap;
    remainingOnly?: boolean;
  },
) {
  const value = await rpc<{ runId: string }>("run.rerun", workspace, params);
  if (!value?.runId) throw new Error("重跑未返回 runId");
  return value;
}

export async function cancelRun(workspace: string, runId: string) {
  return rpc<unknown>("run.cancel", workspace, { runId });
}

export async function exportRun(
  workspace: string,
  params: { runId: string; cells?: Array<{ caseId: string; deviceId: string }> },
) {
  const value = await rpc<RunExport>("run.export", workspace, params);
  if (!value?.path) throw new Error("导出未返回文件路径");
  return value;
}

export async function importRun(workspace: string, file: string) {
  const value = await rpc<RunImport>("run.import", workspace, { file });
  if (!value?.runId) throw new Error("导入未返回本机 runId");
  return value;
}

export function useRunStarter(workspace: string, onStarted?: (runId: string) => void) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function start(params: Parameters<typeof startRun>[1]) {
    if (busy || !workspace) return;
    setBusy(true);
    setError("");
    try {
      const result = await startRun(workspace, params);
      onStarted?.(result.runId);
      return result.runId;
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "运行提交失败");
      return undefined;
    } finally {
      setBusy(false);
    }
  }
  return { start, busy, error, clearError: () => setError("") };
}
