import { Badge } from "../../ui";
import type { MarketCheckResult } from "./api";
import type { MarketPackageView, PluginConfigStatus } from "./market";
import { hasMissingConfig, packageTargetVersion } from "./pluginView";

export function CheckBadge({
  check,
  targetVersion,
}: {
  check?: MarketCheckResult;
  targetVersion?: string;
}) {
  if (!check || check.status === "current") return null;
  if (check.status === "update") {
    return (
      <Badge tone="warn" title={check.reason}>
        {targetVersion ? `可更新至 ${targetVersion}` : "可更新"}
      </Badge>
    );
  }
  return (
    <Badge tone="err" title={check.reason}>
      {check.status === "removed" ? "来源已移除" : "来源不可读"}
    </Badge>
  );
}

export function PluginHealthBadges({
  pkg,
  check,
  config,
}: {
  pkg: MarketPackageView;
  check?: MarketCheckResult;
  config?: PluginConfigStatus;
}) {
  return (
    <>
      {hasMissingConfig(config) && <Badge tone="warn">缺配置</Badge>}
      {pkg.installedPlugin?.problem?.trim() && <Badge tone="err">异常</Badge>}
      <CheckBadge check={check} targetVersion={packageTargetVersion(pkg)} />
    </>
  );
}

export function ConfigStatusBadge({
  set,
  required,
}: {
  set?: boolean;
  required: boolean;
}) {
  if (set === true) return <Badge tone="ok">已设置</Badge>;
  if (set === false) {
    return (
      <Badge tone={required ? "err" : "warn"}>
        {required ? "未设置" : "可选未设置"}
      </Badge>
    );
  }
  return <Badge tone="muted">状态未知</Badge>;
}
