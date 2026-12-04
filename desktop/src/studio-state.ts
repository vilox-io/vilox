import type { BadgeTone } from "./ui";

export type ConnectionState = "connecting" | "online" | "offline";
export type Platform = "android" | "ios" | "harmony";
export type DeviceState = "idle" | "running" | "needsPrepare" | "error";
export type RunStatus = "queued" | "running" | "passed" | "failed" | "skipped" | "cancelled";

export interface WorkspaceView {
  workspaceId: string;
  name: string;
  root: string;
  apps?: Record<string, string>;
  plugins?: Record<string, unknown>;
  environment?: Record<string, unknown>;
}

export interface DeviceView {
  deviceId: string;
  name: string;
  platform: Platform;
  kind: string;
  connection: string;
  osVersion: string;
  state: DeviceState;
  occupiedBy?: string;
  proxy?: { address: string; hint?: string; mode: "automatic" | "mac_system" | "manual" };
}

export interface RunSummary {
  runId: string;
  kind?: string;
  status: RunStatus;
  rerunOf?: string;
  createdAt?: string;
  startedAt?: string;
  finishedAt?: string;
  devices: string[];
  cases: string[];
}

export interface TaskBasis {
  type: string;
  ref: string;
}

export interface TaskPoint {
  id: string;
  text: string;
  basis: TaskBasis | null;
  cases: string[];
  new: boolean;
  mocks: string[];
}

export interface PlannedMock {
  name: string;
  point: string;
  rule: Record<string, unknown>;
}

export interface TaskView {
  id: string;
  title: string;
  input: { text?: string; tapd?: string; mr?: string };
  app?: { platform?: string; source?: string; build?: string; commit?: string };
  points: TaskPoint[];
  devices: string[];
  runs: string[];
  status: "planned" | "running" | "done";
  warnings?: string[];
  plannedMocks?: PlannedMock[];
}

export interface PluginSource {
  id: string;
  kind: "protocol" | "code" | "knowledge" | string;
  name?: string;
  repository?: string;
  directory?: string;
  description?: string;
}

export interface PluginAction {
  id: string;
  name: string;
  description?: string;
  command: string;
}

export interface PluginEnvironment {
  command: string;
  options: string[];
  captureHosts?: string[];
}

export interface PluginMigration {
  id: string;
  name: string;
  command: string;
}

export interface PluginView {
  id: string;
  name: string;
  version: string;
  kind: string;
  description?: string;
  family?: { id: string; name: string };
  enabled: boolean;
  directory?: string;
  problem?: string;
  sources?: PluginSource[];
  environment?: PluginEnvironment;
  migrations?: PluginMigration[];
  actions?: PluginAction[];
}

export interface ModelView {
  provider?: string;
  model?: string;
  reasoning?: string;
}

export interface ContextSourceView {
  id?: string;
  sourceId?: string;
  kind: "protocol" | "code" | "knowledge" | string;
  plugin: string;
  name?: string;
  repository?: string;
  commit?: string;
  fallback?: boolean;
}

export interface EngineStatusView {
  runtimeId?: string;
  pid?: number;
  phase?: string;
  protocolVersion?: string;
  stateRoot?: string;
  startedAt?: string;
  inFlight?: number;
}

const PLATFORM_LABELS: Record<string, string> = {
  android: "Android",
  ios: "iOS",
  harmony: "HarmonyOS",
};

const DEVICE_STATE_LABELS: Record<DeviceState, string> = {
  idle: "空闲",
  running: "运行中",
  needsPrepare: "需要准备",
  error: "出错",
};

const RUN_STATUS: Record<RunStatus, { label: string; tone: BadgeTone }> = {
  queued: { label: "排队中", tone: "muted" },
  running: { label: "运行中", tone: "info" },
  passed: { label: "通过", tone: "ok" },
  failed: { label: "失败", tone: "err" },
  skipped: { label: "跳过", tone: "muted" },
  cancelled: { label: "已取消", tone: "muted" },
};

export function platformLabel(platform: string) {
  return PLATFORM_LABELS[platform] ?? platform;
}

export function deviceKindLabel(kind: string) {
  if (kind === "physical") return "真机";
  if (kind === "simulator") return "模拟器";
  return "设备";
}

export function deviceStateLabel(state: string) {
  return DEVICE_STATE_LABELS[state as DeviceState] ?? state;
}

export function deviceStateTone(state: string): BadgeTone {
  if (state === "running") return "info";
  if (state === "needsPrepare") return "warn";
  if (state === "error") return "err";
  return "muted";
}

export function runStatus(status: string) {
  return RUN_STATUS[status as RunStatus] ?? { label: status, tone: "muted" as BadgeTone };
}

export function caseNameFromPath(path: string) {
  const name = path.split("/").pop() ?? path;
  return name.replace(/\.vilox\.ts$/, "");
}

export function relativeTime(value?: string) {
  if (!value) return "—";
  const time = new Date(value).getTime();
  if (!Number.isFinite(time)) return "—";
  const delta = Date.now() - time;
  if (delta < 60_000) return "刚刚";
  if (delta < 3_600_000) return Math.floor(delta / 60_000) + " 分钟前";
  if (delta < 86_400_000) return Math.floor(delta / 3_600_000) + " 小时前";
  if (delta < 7 * 86_400_000) return Math.floor(delta / 86_400_000) + " 天前";
  return new Date(time).toLocaleDateString("zh-CN", { month: "numeric", day: "numeric" });
}

export function isToday(value?: string) {
  if (!value) return false;
  const date = new Date(value);
  const now = new Date();
  return date.getFullYear() === now.getFullYear()
    && date.getMonth() === now.getMonth()
    && date.getDate() === now.getDate();
}

export function runPassRate(runs: RunSummary[]) {
  const finished = runs.filter(run => run.status === "passed" || run.status === "failed");
  if (!finished.length) return "—";
  return Math.round(finished.filter(run => run.status === "passed").length / finished.length * 100) + "%";
}

export function taskNeedsConfirm(task: TaskView) {
  return task.points.some(point => point.new) || (task.plannedMocks?.length ?? 0) > 0;
}

export function taskMissingBasis(task: TaskView) {
  return task.points.filter(point => !point.basis).length;
}
