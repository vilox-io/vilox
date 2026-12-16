import { StudioError } from "../../bridge";
import type { InstalledPlugin } from "../../generated/protocol";
import type { MarketAction, MarketCheckResult, MarketLoadResult } from "./api";
import type {
  MarketComponentKind,
  MarketData,
  MarketPackageView,
  PluginConfigStatus,
} from "./market";

export type PluginSection = "installed" | "market";
export type InstalledFilter = "all" | "enabled" | "unconfigured" | "updatable";
export type CapabilityFilter = "all" | MarketComponentKind;

export function emptyMarketData(): MarketData {
  return { generatedFrom: "", sourceRevision: {}, sources: [], packages: [] };
}

export function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

export function pluginCheck(
  plugin: InstalledPlugin | undefined,
  checks: ReadonlyMap<string, MarketCheckResult>,
) {
  return plugin ? checks.get(plugin.id) : undefined;
}

export function isEnabledInWorkspace(pkg: MarketPackageView) {
  if (!pkg.installed) return false;
  const selected = pkg.workspaceSelection
    ? pkg.workspaceSelection.enabled
    : pkg.workspaceEnabled;
  return Boolean(selected && pkg.installedPlugin?.enabled !== false);
}

export function primaryPluginAction(pkg: MarketPackageView, check?: MarketCheckResult): MarketAction | undefined {
  if (!pkg.installed) return "install";
  if (check?.status === "update") return "upgrade";
  if (!isEnabledInWorkspace(pkg) && pkg.revision && pkg.variants.length > 0) return "install";
}

export function hasMissingConfig(config?: PluginConfigStatus) {
  return Boolean(config && config.missingRequired.length > 0);
}

export function packageTargetVersion(pkg: MarketPackageView) {
  return pkg.installed && pkg.version === pkg.installedPlugin?.version
    ? ""
    : pkg.version;
}

export function checkIssueReason(check?: MarketCheckResult) {
  return check && (check.status === "removed" || check.status === "unreadable")
    ? check.reason.trim()
    : "";
}

export function workspacePluginNotice(
  error: NonNullable<MarketLoadResult["workspacePluginError"]>,
) {
  if (error.code === "PLUGIN_NOT_INSTALLED") {
    return "当前工作区选择的插件版本尚未安装或已不可用（PLUGIN_NOT_INSTALLED）；已显示全局安装版本，可在插件市场重新安装或更新对应插件。";
  }
  const detail = error.message.trim() || error.code || "未知错误";
  return `无法读取当前工作区插件精确版本：${detail}。已显示全局安装版本。`;
}

export function localUninstallError(reason: unknown) {
  if (!(reason instanceof StudioError)) {
    return messageOf(reason).trim() || "本机卸载失败";
  }
  const detail = reason.message.trim();
  if (reason.code === "PLUGIN_IN_USE") {
    const cause = detail ? `：${detail}` : "";
    return `插件仍被工作区选择（PLUGIN_IN_USE）${cause}。请先从相关工作区移除该插件后重试。`;
  }
  if (reason.code === "PLUGIN_BUSY") {
    return "插件正在被运行中的任务使用（PLUGIN_BUSY），请等待任务结束后重试。";
  }
  if (detail && detail !== reason.code) return `${detail}（${reason.code}）`;
  return detail || reason.code || "本机卸载失败";
}
