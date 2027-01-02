import type { BadgeTone } from "./ui";
import type {
  DeviceSummary,
  DiscoveryFailure,
  InstalledPlugin,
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

export type PluginView = InstalledPlugin;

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
