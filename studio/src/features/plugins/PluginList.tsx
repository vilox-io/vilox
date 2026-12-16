import { PluginActions } from "./PluginActions";
import type { ReactNode } from "react";
import { Boxes, PackageCheck } from "lucide-react";
import { Badge, Button, EmptyState } from "../../ui";
import type { MarketAction, MarketCheckResult } from "./api";
import { PluginHealthBadges } from "./PluginBadges";
import {
  capabilitySummary,
  displayRevision,
  marketPackageKey,
  shortRepository,
  sourceFor,
  sourceKindLabel,
  type MarketPackageView,
  type MarketSource,
  type MarketSourceGroup,
  type PluginConfigStatus,
} from "./market";
import { checkIssueReason, isEnabledInWorkspace, primaryPluginAction } from "./pluginView";

export function PluginEmptyPanel({
  icon,
  title,
  description,
  action,
}: {
  icon: ReactNode;
  title: string;
  description: string;
  action: ReactNode;
}) {
  return (
    <div className="catalog-empty">
      <EmptyState
        icon={icon}
        title={title}
        description={description}
        action={action}
      />
    </div>
  );
}

export function PluginRow({
  pkg,
  sources,
  check,
  config,
  hasWorkspace,
  onDetail,
  onAction,
  onUninstall,
}: {
  pkg: MarketPackageView;
  sources: MarketSource[];
  check?: MarketCheckResult;
  config?: PluginConfigStatus;
  hasWorkspace: boolean;
  onDetail: () => void;
  onAction: (action: MarketAction) => void;
  onUninstall?: () => void;
}) {
  const plugin = pkg.installedPlugin;
  const source = sourceFor(pkg.sourceId, sources);
  const sourceKnown = sources.some((candidate) => candidate.id === source.id);
  const problem = plugin?.problem?.trim() || checkIssueReason(check);
  const enabled = isEnabledInWorkspace(pkg);
  const primaryAction = primaryPluginAction(pkg, check);
  return (
    <article
      className={[
        "catalog-row",
        pkg.installed ? "is-installed" : "",
        problem ? "is-problem" : "",
      ].filter(Boolean).join(" ")}
    >
      <span className="catalog-row-icon" aria-hidden="true">
        {plugin
          ? <PackageCheck size={17} strokeWidth={1.75} />
          : <Boxes size={17} strokeWidth={1.75} />}
      </span>
      <div className="catalog-row-main">
        <div className="catalog-row-title">
          <strong>{pkg.name}</strong>
          {pkg.installed ? (
            <Badge tone="muted">{plugin?.version || "未声明版本"}</Badge>
          ) : pkg.version ? (
            <Badge tone="muted">{pkg.version}</Badge>
          ) : null}
          {pkg.installed && <Badge tone="ok">已安装</Badge>}
          <PluginHealthBadges pkg={pkg} check={check} config={config} />
        </div>
        <p className="catalog-row-description">
          {pkg.description || "发布方未提供说明"}
        </p>
        {problem && (
          <p className="catalog-row-problem" role="alert" title={problem}>
            {problem}
          </p>
        )}
        <div className="catalog-row-meta">
          <span className="catalog-row-source">{source.name}</span>
          {sourceKnown && source.kind !== "local" && (
            <>
              <span className="catalog-dot" aria-hidden="true" />
              <span>{sourceKindLabel(source.kind)}</span>
            </>
          )}
          {hasWorkspace && (pkg.installed || pkg.workspaceSelection) && (
            <>
              <span className="catalog-dot" aria-hidden="true" />
              <span>
                {pkg.workspaceSelection
                  ? pkg.workspaceSelection.enabled
                    ? "当前工作区已启用"
                    : "当前工作区未启用"
                  : enabled
                    ? "当前工作区已启用"
                    : "当前工作区未选择"}
                {pkg.workspaceSelection?.entry.version
                  ? ` · 工作区 ${pkg.workspaceSelection.entry.version}`
                  : ""}
              </span>
            </>
          )}
          {!pkg.installed && pkg.revision && (
            <>
              <span className="catalog-dot" aria-hidden="true" />
              <code title={pkg.revision}>{displayRevision(pkg.revision)}</code>
            </>
          )}
          <span className="catalog-dot" aria-hidden="true" />
          <span>{capabilitySummary(pkg)}</span>
        </div>
      </div>
      <div className="catalog-row-side">
        {plugin && <PluginActions placement="page" pluginId={plugin.id} />}
        <Button variant="ghost" size="sm" onClick={onDetail}>详情</Button>
        {pkg.installed && pkg.workspaceSelection && hasWorkspace && (
          <Button
            variant="ghost"
            size="sm"
            onClick={() => onAction("remove")}
          >
            从工作区移除
          </Button>
        )}
        {pkg.installed && plugin && onUninstall && (
          <Button variant="ghost" size="sm" onClick={onUninstall}>
            本机卸载
          </Button>
        )}
        {primaryAction && (
          <Button
            variant="primary"
            size="sm"
            disabled={!hasWorkspace}
            disabledReason={!hasWorkspace ? "先选择工作区" : undefined}
            onClick={() => onAction(primaryAction)}
          >
            {primaryAction === "upgrade" ? "更新" : pkg.installed ? "添加到工作区" : "安装"}
          </Button>
        )}
      </div>
    </article>
  );
}

export function PluginSourceSection({
  group,
  sources,
  hasWorkspace,
  onDetail,
  onAction,
}: {
  group: MarketSourceGroup;
  sources: MarketSource[];
  hasWorkspace: boolean;
  onDetail: (pkg: MarketPackageView) => void;
  onAction: (pkg: MarketPackageView, action: MarketAction) => void;
}) {
  const source = group.source;
  return (
    <div className="plugin-source-group">
      <div className="plugin-source-head">
        <div className="plugin-source-title">
          <strong>{source.name}</strong>
          <Badge tone={source.kind === "repository" ? "info" : "muted"}>
            {sourceKindLabel(source.kind)}
          </Badge>
          <span className="plugin-source-count">
            {group.packages.length} 个插件
          </span>
          {source.problemCount > 0 && (
            <Badge tone="warn">{source.problemCount} 个条目问题</Badge>
          )}
        </div>
        {(source.repository || source.ref || source.revision) && (
          <div className="plugin-source-meta">
            {source.repository && (
              <code title={source.repository}>
                {shortRepository(source.repository)}
              </code>
            )}
            {source.ref && <span>{source.ref}</span>}
            {source.revision && (
              <code title={source.revision}>
                {displayRevision(source.revision)}
              </code>
            )}
          </div>
        )}
      </div>
      <div className="catalog-list">
        {group.packages.map((pkg) => (
          <PluginRow
            key={marketPackageKey(pkg.sourceId, pkg.id)}
            pkg={pkg}
            sources={sources}
            hasWorkspace={hasWorkspace}
            onDetail={() => onDetail(pkg)}
            onAction={(action) => onAction(pkg, action)}
          />
        ))}
      </div>
    </div>
  );
}
