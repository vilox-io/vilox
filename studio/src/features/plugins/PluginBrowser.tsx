import { useMemo, useState, type ReactNode } from "react";
import { Boxes, PackageCheck, RefreshCw, Search } from "lucide-react";
import {
  Badge,
  Button,
  Input,
  SegmentedControl,
  Select,
  Skeleton,
  Tabs,
} from "../../ui";
import type { MarketAction, MarketCheckResult } from "./api";
import {
  MARKET_COMPONENT_KINDS,
  componentLabel,
  groupPackagesBySource,
  marketPackageKey,
  packageMatches,
  sourceKindLabel,
  type MarketComponentKind,
  type MarketPackageView,
  type MarketSource,
  type PluginConfigStatus,
} from "./market";
import {
  PluginEmptyPanel,
  PluginRow,
  PluginSourceSection,
} from "./PluginList";
import {
  hasMissingConfig,
  isEnabledInWorkspace,
  pluginCheck,
  type CapabilityFilter,
  type InstalledFilter,
  type PluginSection,
} from "./pluginView";

interface PluginBrowserProps {
  packages: MarketPackageView[];
  installed: MarketPackageView[];
  sources: MarketSource[];
  checksByPlugin: ReadonlyMap<string, MarketCheckResult>;
  configByPlugin: ReadonlyMap<string, PluginConfigStatus>;
  workspace: string;
  workspaceName?: string;
  loading: boolean;
  notices?: ReactNode;
  onDetail: (pkg: MarketPackageView) => void;
  onAction: (pkg: MarketPackageView, action: MarketAction) => void;
  onUninstall: (pkg: MarketPackageView) => void;
  onOpenSources: () => void;
  onRefresh: () => void;
}

export function PluginBrowser({
  packages,
  installed,
  sources,
  checksByPlugin,
  configByPlugin,
  workspace,
  workspaceName,
  loading,
  notices,
  onDetail,
  onAction,
  onUninstall,
  onOpenSources,
  onRefresh,
}: PluginBrowserProps) {
  const [section, setSection] = useState<PluginSection>("installed");
  const [installedFilter, setInstalledFilter] = useState<InstalledFilter>("all");
  const [sourceFilter, setSourceFilter] = useState("all");
  const [capabilityFilter, setCapabilityFilter] = useState<CapabilityFilter>("all");
  const [query, setQuery] = useState("");
  const hasWorkspace = Boolean(workspace);

  const market = useMemo(
    () => packages.filter((pkg) => !pkg.installed),
    [packages],
  );
  const sourceOptions = sources.filter((source) => {
    const used = packages.some((pkg) => pkg.sourceId === source.id);
    return used || Boolean(source.error) || source.problemCount > 0;
  });
  const effectiveSourceFilter =
    sourceFilter === "all"
    || sourceOptions.some((source) => source.id === sourceFilter)
      ? sourceFilter
      : "all";
  const capabilityOptions = useMemo(
    () =>
      MARKET_COMPONENT_KINDS
        .map((kind) => ({
          kind,
          count: market.filter((pkg) =>
            pkg.components.some((component) => component.kind === kind),
          ).length,
        }))
        .filter((option) => option.count > 0),
    [market],
  );
  const effectiveCapabilityFilter =
    capabilityFilter === "all"
    || capabilityOptions.some((option) => option.kind === capabilityFilter)
      ? capabilityFilter
      : "all";

  const updatableCount = installed.filter(
    (pkg) => pluginCheck(pkg.installedPlugin, checksByPlugin)?.status === "update",
  ).length;
  const enabledCount = installed.filter(isEnabledInWorkspace).length;
  const missingCount = installed.filter((pkg) =>
    hasMissingConfig(
      pkg.installedPlugin ? configByPlugin.get(pkg.installedPlugin.id) : undefined,
    ),
  ).length;

  const visibleInstalled = installed.filter((pkg) => {
    if (!packageMatches(pkg, query, sources)) return false;
    if (installedFilter === "enabled" && !isEnabledInWorkspace(pkg)) return false;
    const config = pkg.installedPlugin
      ? configByPlugin.get(pkg.installedPlugin.id)
      : undefined;
    if (installedFilter === "unconfigured" && !hasMissingConfig(config)) return false;
    if (
      installedFilter === "updatable"
      && pluginCheck(pkg.installedPlugin, checksByPlugin)?.status !== "update"
    ) {
      return false;
    }
    return true;
  });
  const visibleMarket = market.filter((pkg) => {
    if (effectiveSourceFilter !== "all" && pkg.sourceId !== effectiveSourceFilter) {
      return false;
    }
    if (
      effectiveCapabilityFilter !== "all"
      && !pkg.components.some((item) =>
        item.kind === (effectiveCapabilityFilter as MarketComponentKind),
      )
    ) {
      return false;
    }
    return packageMatches(pkg, query, sources);
  });
  const marketGroups = groupPackagesBySource(visibleMarket, sources);
  const installedFiltersActive =
    installedFilter !== "all" || query.trim() !== "";
  const marketFiltersActive =
    effectiveSourceFilter !== "all"
    || effectiveCapabilityFilter !== "all"
    || query.trim() !== "";

  function clearInstalledFilters() {
    setQuery("");
    setInstalledFilter("all");
  }

  function clearMarketFilters() {
    setQuery("");
    setSourceFilter("all");
    setCapabilityFilter("all");
  }

  const showFilters =
    section === "installed" ? installed.length > 0 : market.length > 0;
  const filterBar = !showFilters ? null : section === "installed" ? (
    <div className="plugin-filters">
      <SegmentedControl
        ariaLabel="筛选已安装插件"
        items={[
          { id: "all", label: "全部", count: installed.length },
          { id: "enabled", label: "当前工作区已启用", count: enabledCount },
          { id: "unconfigured", label: "缺配置", count: missingCount },
          { id: "updatable", label: "可更新", count: updatableCount },
        ]}
        value={installedFilter}
        onChange={(value) => setInstalledFilter(value as InstalledFilter)}
      />
      {installedFiltersActive && (
        <Button variant="ghost" size="sm" onClick={clearInstalledFilters}>
          清除筛选
        </Button>
      )}
      <span className="plugin-filter-meta">
        {workspaceName ? `工作区：${workspaceName}` : "未选择工作区"}
      </span>
    </div>
  ) : (
    <div className="plugin-filters">
      {sourceOptions.length > 0 && (
        <div className="plugin-filter-select">
          <Select
            aria-label="按来源筛选"
            value={effectiveSourceFilter}
            onChange={(event) => setSourceFilter(event.target.value)}
          >
            <option value="all">
              全部来源{sourceOptions.length ? `（${sourceOptions.length}）` : ""}
            </option>
            {sourceOptions.map((source) => (
              <option key={source.id} value={source.id}>
                {source.name} · {sourceKindLabel(source.kind)}
              </option>
            ))}
          </Select>
        </div>
      )}
      {capabilityOptions.length > 0 && (
        <div className="plugin-filter-select">
          <Select
            aria-label="按能力筛选"
            value={effectiveCapabilityFilter}
            onChange={(event) =>
              setCapabilityFilter(event.target.value as CapabilityFilter)
            }
          >
            <option value="all">全部能力</option>
            {capabilityOptions.map((option) => (
              <option key={option.kind} value={option.kind}>
                {componentLabel(option.kind)}（{option.count}）
              </option>
            ))}
          </Select>
        </div>
      )}
      {marketFiltersActive && (
        <Button variant="ghost" size="sm" onClick={clearMarketFilters}>
          清除筛选
        </Button>
      )}
      <span className="plugin-filter-meta">
        显示 {visibleMarket.length} / {market.length}
      </span>
    </div>
  );

  let content: ReactNode;
  if (loading && (section === "installed" ? !installed.length : !packages.length)) {
    content = <Skeleton lines={6} />;
  } else if (section === "installed") {
    content = (
      <div className="catalog-group">
        <div className="catalog-group-label">
          已安装
          <span>
            {visibleInstalled.length === installed.length
              ? installed.length
              : `${visibleInstalled.length} / ${installed.length}`}
          </span>
        </div>
        {visibleInstalled.length ? (
          <div className="catalog-list">
            {visibleInstalled.map((pkg) => (
              <PluginRow
                key={marketPackageKey(pkg.sourceId, pkg.id)}
                pkg={pkg}
                sources={sources}
                check={pluginCheck(pkg.installedPlugin, checksByPlugin)}
                config={
                  pkg.installedPlugin
                    ? configByPlugin.get(pkg.installedPlugin.id)
                    : undefined
                }
                hasWorkspace={hasWorkspace}
                onDetail={() => onDetail(pkg)}
                onAction={(action) => onAction(pkg, action)}
                onUninstall={() => onUninstall(pkg)}
              />
            ))}
          </div>
        ) : installed.length ? (
          <PluginEmptyPanel
            icon={<PackageCheck size={32} strokeWidth={1.75} />}
            title="没有符合条件的已安装插件"
            description="调整搜索或筛选条件，或清除筛选后重试。"
            action={
              <Button size="sm" onClick={clearInstalledFilters}>
                清除筛选
              </Button>
            }
          />
        ) : (
          <PluginEmptyPanel
            icon={<PackageCheck size={32} strokeWidth={1.75} />}
            title="还没有安装插件"
            description="从插件市场安装后，插件会出现在这里。"
            action={
              <Button size="sm" onClick={() => setSection("market")}>
                浏览插件市场
              </Button>
            }
          />
        )}
      </div>
    );
  } else if (!packages.length) {
    content = (
      <PluginEmptyPanel
        icon={<Boxes size={32} strokeWidth={1.75} />}
        title="插件市场为空"
        description="在扩展 → 来源添加包含插件的仓库。"
        action={
          <div className="catalog-empty-actions">
            <Button size="sm" onClick={onOpenSources}>配置目录源</Button>
            <Button
              variant="ghost"
              size="sm"
              disabled={loading}
              onClick={onRefresh}
            >
              {loading ? "刷新中…" : "刷新目录"}
            </Button>
          </div>
        }
      />
    );
  } else if (!market.length) {
    content = (
      <PluginEmptyPanel
        icon={<Boxes size={32} strokeWidth={1.75} />}
        title="全部插件都已安装"
        description="已安装插件可在「已安装」中查看更新、配置状态和详情。"
        action={
          <Button size="sm" onClick={() => setSection("installed")}>
            查看已安装
          </Button>
        }
      />
    );
  } else if (visibleMarket.length) {
    content = (
      <div className="catalog-stack">
        {marketGroups.map((group) => (
          <PluginSourceSection
            key={group.source.id}
            group={group}
            sources={sources}
            hasWorkspace={hasWorkspace}
            onDetail={onDetail}
            onAction={onAction}
          />
        ))}
      </div>
    );
  } else {
    content = (
      <PluginEmptyPanel
        icon={<Boxes size={32} strokeWidth={1.75} />}
        title="没有匹配的插件"
        description="搜索会命中说明、能力、动作、命令、依赖和配置项；也可以调整来源或能力筛选。"
        action={
          <Button size="sm" onClick={clearMarketFilters}>
            清除筛选
          </Button>
        }
      />
    );
  }

  const sectionTabs = [
    { id: "installed", label: "已安装", count: installed.length },
    { id: "market", label: "插件市场", count: market.length },
  ];

  return (
    <>
      <div className="catalog-toolbar">
        <Tabs
          items={sectionTabs}
          value={section}
          onChange={(value) => setSection(value as PluginSection)}
        />
        <div className="catalog-toolbar-end">
          {section === "installed" && updatableCount > 0 && (
            <Badge tone="warn">{updatableCount} 个可更新</Badge>
          )}
          <div className="catalog-search">
            <Input
              value={query}
              icon={<Search size={15} strokeWidth={1.75} />}
              placeholder="搜索插件、能力、动作或来源"
              aria-label="搜索插件"
              onChange={(event) => setQuery(event.target.value)}
            />
          </div>
          <Button variant="ghost" size="sm" icon={<RefreshCw size={15} />}
            disabled={loading} onClick={onRefresh}>
            {loading ? "刷新中…" : "刷新"}
          </Button>
        </div>
      </div>
      {notices}
      <div className="catalog-scroll">
        <div className="catalog-stack">
          {filterBar}
          {content}
        </div>
      </div>
    </>
  );
}
