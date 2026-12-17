import type { BadgeTone } from "./ui";
import type {
  ContextSource,
  DeviceSummary,
  DiscoveryFailure,
  EngineStatus,
  InstalledPlugin,
  PluginSource as GeneratedPluginSource,
  RunSummary as GeneratedRunSummary,
  Workspace,
} from "./generated/protocol";

export type ConnectionState = "connecting" | "online" | "offline";
export type Platform = "android" | "ios" | "harmony";
export type RunStatus = GeneratedRunSummary["status"];

export type WorkspaceView = Workspace;
export type DeviceView = DeviceSummary;
export type DeviceDiscoveryFailure = DiscoveryFailure;
export type RunSummary = GeneratedRunSummary;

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
  input: { text?: string; issue?: string; mr?: string };
  app?: { platform?: string; source?: string; build?: string; commit?: string };
  points: TaskPoint[];
  devices: string[];
  runs: string[];
  status: "planned" | "running" | "done";
  warnings?: string[];
  plannedMocks?: PlannedMock[];
}

export type PluginSource = GeneratedPluginSource;
export type PluginView = InstalledPlugin;
export type ContextSourceView = ContextSource;
export type EngineStatusView = EngineStatus;

const RUN_STATUS: Record<RunStatus, { label: string; tone: BadgeTone }> = {
  queued: { label: "排队中", tone: "muted" },
  running: { label: "运行中", tone: "info" },
  passed: { label: "通过", tone: "ok" },
  failed: { label: "失败", tone: "err" },
  unverified: { label: "无法判定", tone: "warn" },
  unstable: { label: "不稳定", tone: "warn" },
  interrupted: { label: "已中断", tone: "warn" },
  blocked: { label: "环境阻塞", tone: "warn" },
  skipped: { label: "跳过", tone: "muted" },
  cancelled: { label: "已取消", tone: "muted" },
};

export function runStatus(status: string) {
  return RUN_STATUS[status as RunStatus] ?? { label: status, tone: "muted" as BadgeTone };
}

export function caseNameFromPath(path: string) {
  const name = path.split("/").pop() ?? path;
  return name.replace(/\.vilox\.ts$/, "");
}

const CONTEXT_KIND_LABELS: Record<string, string> = {
  protocol: "协议",
  code: "代码",
  knowledge: "知识",
};

export function contextKindLabel(kind: string) {
  return CONTEXT_KIND_LABELS[kind] ?? kind;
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
  const finished = runs.filter(run => ["passed", "failed", "unstable"].includes(run.status));
  if (!finished.length) return "—";
  return Math.round(finished.filter(run => run.status === "passed").length / finished.length * 100) + "%";
}

export function taskNeedsConfirm(task: TaskView) {
  return task.points.some(point => point.new) || (task.plannedMocks?.length ?? 0) > 0;
}

export function taskMissingBasis(task: TaskView) {
  return task.points.filter(point => !point.basis).length;
}
