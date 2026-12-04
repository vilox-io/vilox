import { useState } from "react";
import { call } from "./bridge";

export type RunStatus = "queued" | "running" | "passed" | "failed" | "skipped" | "cancelled";
export type RunKind = "run" | "qualify";

export interface RunApp {
  platform?: string;
  appId?: string;
  name?: string;
  version?: string;
  build?: string;
  source?: string;
  path?: string;
  commit?: string;
}

export interface RunCommit {
  source: string;
  sha: string;
  repo?: string;
  fallback?: boolean;
}

export interface RunCaseRef {
  caseId?: string;
  path: string;
  title?: string;
  testId?: string;
}

export interface RunDeviceRef {
  deviceId: string;
  name?: string;
  platform?: string;
  kind?: string;
  connection?: string;
  osVersion?: string;
}

export interface RunPlan {
  runId: string;
  kind?: RunKind | string;
  status?: RunStatus;
  cases?: Array<string | RunCaseRef>;
  caseTitles?: string[];
  devices?: Array<string | RunDeviceRef>;
  deviceIds?: string[];
  cells?: Array<{ caseId: string; deviceId: string }>;
  app?: RunApp | null;
  environment?: unknown;
  mockScene?: string | null;
  scene?: unknown;
  commits?: RunCommit[] | Record<string, string | Omit<RunCommit, "source">>;
  startedAt?: string;
  finishedAt?: string;
  createdAt?: string;
  durationMs?: number;
  rerunOf?: string;
  repeat?: number;
}

export interface RunCell {
  caseId: string;
  casePath?: string;
  testId?: string;
  title?: string;
  attempt?: number;
  deviceId: string;
  deviceName?: string;
  platform?: string;
  kind?: string;
  osVersion?: string;
  status: RunStatus;
  durationMs?: number;
  failedStep?: number;
  reason?: string;
  app?: RunApp | null;
  dir?: string;
}

export interface RunResult {
  status?: RunStatus;
  startedAt?: string;
  finishedAt?: string;
  durationMs?: number;
  cells?: RunCell[];
}

export interface RunSummary {
  runId: string;
  status: RunStatus;
  kind?: RunKind | string;
  cases?: Array<string | RunCaseRef>;
  caseTitles?: string[];
  devices?: Array<string | RunDeviceRef>;
  deviceIds?: string[];
  startedAt?: string;
  finishedAt?: string;
  createdAt?: string;
  durationMs?: number;
  rerunOf?: string;
  passed?: number;
  failed?: number;
  skipped?: number;
  total?: number;
}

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

export interface DeviceLike {
  deviceId: string;
  name?: string;
  alias?: string;
  model?: string;
  platform?: string;
  kind?: string;
  connection?: string;
  osVersion?: string;
  state?: string;
  occupiedBy?: string;
  presence?: { status?: string };
}

export interface RunGet {
  run: RunPlan;
  result: RunResult | null;
}

export interface RunImport {
  cases: string[];
  mocks: string[];
  runId?: string;
}

export const rpc = call as unknown as <T>(
  method: string,
  workspaceId: string,
  params?: Record<string, unknown>,
) => Promise<T>;

export function isRunActive(status?: string) {
  return status === "queued" || status === "running";
}

export function casePath(value: string | RunCaseRef) {
  return typeof value === "string" ? value : value.path;
}

export function runCasePaths(run: RunPlan | RunSummary) {
  return (run.cases ?? []).map(casePath);
}

export function runCaseIds(run: RunPlan | RunSummary) {
  return (run.cases ?? []).map(value => typeof value === "string" ? value : value.caseId || value.path);
}

export function deviceRefId(value: string | RunDeviceRef) {
  return typeof value === "string" ? value : value.deviceId;
}

export function runDeviceIds(run: RunPlan | RunSummary) {
  return [
    ...(run.devices ?? []).map(deviceRefId),
    ...(run.deviceIds ?? []),
  ].filter((value, index, all) => !!value && all.indexOf(value) === index);
}

export function cellKey(caseId: string, deviceId: string) {
  return caseId + "\u0000" + deviceId;
}

export function cellDirectory(runId: string, cell: Pick<RunCell, "caseId" | "deviceId" | "dir">) {
  if (cell.dir) return cell.dir.replace(/^\/+/, "");
  return `runs/${runId}/${cell.caseId}/${cell.deviceId}`;
}

export function runFilePath(
  runId: string,
  cell: Pick<RunCell, "caseId" | "deviceId" | "dir">,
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
  const device = devices.find(item => item.deviceId === deviceId);
  const name = device?.name?.trim() || device?.alias?.trim() || device?.model?.trim();
  return name || deviceId.slice(-8);
}

export function platformLabel(platform?: string) {
  return { android: "Android", ios: "iOS", harmony: "HarmonyOS" }[platform ?? ""] ?? platform ?? "未知平台";
}

export function deviceKindLabel(kind?: string) {
  return { physical: "真机", simulator: "模拟器" }[kind ?? ""] ?? kind ?? "设备";
}

export function deviceRunState(device: DeviceLike) {
  if (device.connection === "offline" || device.presence?.status === "absent")
    return { tone: "muted" as const, label: "离线", selectable: false, reason: "设备离线" };
  if (device.state === "running" || device.occupiedBy)
    return { tone: "info" as const, label: "运行中", selectable: false, reason: "设备正在使用" };
  if (device.state === "idle") return { tone: "ok" as const, label: "空闲", selectable: true, reason: "" };
  if (device.state === "needsPrepare") return { tone: "warn" as const, label: "需要准备", selectable: false, reason: "先在设备页准备这台设备" };
  if (device.state === "error") return { tone: "err" as const, label: "出错", selectable: false, reason: "设备当前出错" };
  return { tone: "ok" as const, label: "空闲", selectable: true, reason: "" };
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

export function runFinishedAt(run: RunPlan | RunSummary) {
  return run.finishedAt ?? "";
}

export function runDuration(run: RunPlan | RunSummary, result?: RunResult | null, cells?: RunCell[]) {
  if (result?.durationMs !== undefined) return result.durationMs;
  if (run.durationMs !== undefined) return run.durationMs;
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

export async function startRun(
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
  const value = await rpc<{ file: string }>("run.export", workspace, params);
  if (!value?.file) throw new Error("导出未返回文件路径");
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
