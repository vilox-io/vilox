import { StudioError } from "../../bridge";
import type { InstalledPlugin } from "../../generated/protocol";
import type { MarketAction, MarketCheckResult } from "./api";
import { marketPackageKey } from "./market";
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
  return plugin
    ? checks.get(marketPackageKey(plugin.entryRef.sourceId, plugin.entryRef.entryId))
    : undefined;
}

export function isEnabledInWorkspace(pkg: MarketPackageView) {
  return pkg.installedPlugin?.enabled === true;
}

export function pluginHasUpdate(
  _pkg: MarketPackageView,
  check?: MarketCheckResult,
) {
  return check?.status === "update";
}

export function primaryPluginAction(
  pkg: MarketPackageView,
  check?: MarketCheckResult,
): MarketAction | undefined {
  if (!pkg.installed) return "install";
  if (pluginHasUpdate(pkg, check)) return "upgrade";
  return undefined;
}

export function hasMissingConfig(config?: PluginConfigStatus) {
  return Boolean(config && config.missingRequired.length > 0);
}

export function pluginMissingConfig(pkg: MarketPackageView) {
  const workspace = hasMissingConfig(pkg.config);
  return { workspace, any: workspace };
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

export function pluginRemoveError(reason: unknown) {
  if (!(reason instanceof StudioError)) {
    return messageOf(reason).trim() || "移除插件失败";
  }
  const detail = reason.message.trim();
  if (reason.code === "CATALOG_DEPENDENT_CASE_REQUIRES_UPDATE") {
    return "当前工作区仍有启用用例依赖此插件，请在目录计划中更新或移除相关用例后再移除插件。";
  }
  if (detail && detail !== reason.code) return `${detail}（${reason.code}）`;
  return detail || reason.code || "移除插件失败";
}
