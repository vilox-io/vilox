import { useState } from "react";
import { call } from "./bridge";
import type {
  Run as GeneratedRun,
  RunAttachment as GeneratedRunAttachment,
  RunCell as GeneratedRunCell,
  RunCommit as GeneratedRunCommit,
  RunDetails as GeneratedRunDetails,
  ReproExportResult,
  ReproImportResult,
  RunResult as GeneratedRunResult,
  RunSummary as GeneratedRunSummary,
  DeviceSummary,
} from "./generated/protocol";
import { deviceName as deviceDisplayName } from "./device-display";

export type RunKind = "run" | "qualify";

export type RunCommit = GeneratedRunCommit & { source?: string; repo?: string };
export type RunAttachment = GeneratedRunAttachment;
export type RunCell = GeneratedRunCell;
export type RunResult = GeneratedRunResult;
export type RunSummary = GeneratedRunSummary;
export type RunPlan = GeneratedRun;

export interface RunAssertion {
  id?: string;
  kind?: string;
  expected?: unknown;
  actual?: unknown;
  modelJudged?: boolean;
}

export interface RunStep {
  index: number;
  action: string;
  target?: string;
  startedAt?: string;
  durationMs?: number;
  status: string;
  error?: string;
  screenshot?: string;
  tree?: string;
  assertion?: RunAssertion;
}

export interface RunFlow {
  id?: string;
  flowId?: string;
  method?: string;
  url?: string;
  status?: number | string;
  durationMs?: number;
  size?: number;
  sizeBytes?: number;
  host?: string;
  path?: string;
  mock?: boolean;
  patched?: boolean;
}

export interface CaseSummary {
  path: string;
  title: string;
  platforms: string[];
  verified: boolean;
  lastRunId?: string;
}

export type DeviceLike = DeviceSummary;

export interface RunGet {
  run: GeneratedRunDetails["run"];
  result: GeneratedRunDetails["result"] | null;
}

export type RunExport = ReproExportResult;
export type RunImport = ReproImportResult & { cases: string[]; mocks: string[]; runId?: string };

export const rpc = call as unknown as <T>(
  method: string,
  workspaceId: string,
  params?: Record<string, unknown>,
) => Promise<T>;

export function isRunActive(status?: string) {
  return status === "queued" || status === "running";
}

export function runCaseIds(run: RunPlan | RunSummary) {
  return (run.cases ?? []).map(value => typeof value === "string" ? value : value.caseId || value.path);
}

export function runDeviceIds(run: RunPlan | RunSummary) {
  return (run.devices ?? []).filter((value, index, all) => !!value && all.indexOf(value) === index);
}

export function cellKey(caseId: string, deviceId: string) {
  return caseId + "\u0000" + deviceId;
}

export function cellDirectory(runId: string, cell: Pick<RunCell, "caseId" | "deviceId">) {
  return `runs/${runId}/${cell.caseId}/${cell.deviceId}`;
}

export function runFilePath(
  runId: string,
  cell: Pick<RunCell, "caseId" | "deviceId">,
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

export function deviceName(deviceId: string, devices: readonly DeviceLike[]) {
  return deviceDisplayName(devices.find(item => item.deviceId === deviceId), deviceId);
}

export function formatDuration(ms?: number) {
  if (ms === undefined || !Number.isFinite(ms) || ms < 0) return "—";
  const seconds = Math.round(ms / 1000);
  if (seconds < 60) return `${seconds} 秒`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes} 分 ${seconds % 60} 秒`;
  const hours = Math.floor(minutes / 60);
  return `${hours} 时 ${minutes % 60} 分`;
}

export function runStartedAt(run: RunPlan | RunSummary) {
  return run.startedAt ?? run.createdAt ?? "";
}

function runFinishedAt(run: RunPlan | RunSummary) {
  return run.finishedAt ?? "";
}

export function runDuration(run: RunPlan | RunSummary, result?: RunResult | null, cells?: RunCell[]) {
  const start = Date.parse(runStartedAt(run));
  const end = isRunActive(run.status)
    ? Date.now()
    : Date.parse(runFinishedAt(run) || result?.finishedAt || "");
  if (Number.isFinite(start) && Number.isFinite(end) && end >= start) return end - start;
  if (cells?.length) return cells.reduce((total, cell) => total + (cell.durationMs ?? 0), 0);
  return undefined;
}

export async function listRuns(workspace: string) {
  const value = await rpc<RunSummary[]>("run.list", workspace, {});
  if (!Array.isArray(value)) throw new Error("运行列表格式无效");
  return value;
}

export async function listCases(workspace: string) {
  const value = await rpc<CaseSummary[]>("case.list", workspace, {});
  if (!Array.isArray(value)) throw new Error("用例列表格式无效");
  return value;
}

export async function getRun(workspace: string, runId: string) {
  const value = await rpc<RunGet>("run.get", workspace, { runId });
  if (!value?.run?.runId) throw new Error("运行详情格式无效");
  return { run: value.run, result: value.result ?? null };
}

async function startRun(
  workspace: string,
  params: { cases: string[]; deviceIds: string[]; kind?: RunKind; repeat?: number; scene?: string },
) {
  const value = await rpc<{ runId: string }>("run.start", workspace, params);
  if (!value?.runId) throw new Error("运行未返回 runId");
  return value;
}

export async function rerunRun(
  workspace: string,
  params: { runId: string; cells?: Array<{ caseId: string; deviceId: string }> },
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
  return rpc<RunImport>("run.import", workspace, { file });
}

export async function saveFlowAsMock(workspace: string, flowId: string) {
  return rpc<{ rule?: unknown }>("mock.fromFlow", workspace, { flowId });
}

export function useRunStarter(workspace: string, onStarted?: (runId: string) => void) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function start(params: Parameters<typeof startRun>[1]) {
    if (busy) return;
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
