import { useEffect, useMemo, useState } from "react";
import {
  Boxes,
  CircleX,
  ExternalLink,
  PackageCheck,
  Plug,
  RefreshCw,
  Search,
  TriangleAlert,
} from "lucide-react";
import { useStudio } from "../StudioContext";
import type { InstalledPlugin } from "../generated/protocol";
import {
  Badge,
  Button,
  Drawer,
  EmptyState,
  Input,
  PageHeader,
  Skeleton,
  Tabs,
  toast,
} from "../ui";
import {
  installMarketPackage,
  loadMarket,
  type MarketCheckResult,
  type MarketSourceProblem,
} from "./plugins/api";
import {
  entryForPackage,
  groupComponents,
  installedPackageView,
  installedPluginPackage,
  marketPackageKey,
  packageMatches,
  type MarketData,
  type MarketPackageView,
  type MarketSource,
} from "./plugins/market";
import "../styles/catalog.css";
import "./plugins/plugins-market.css";

type Section = "installed" | "market";

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function shortRevision(value: string) {
  return value ? value.slice(0, 8) : "";
}

function packageSourceLabel(pkg: MarketPackageView, source?: MarketSource) {
  if (pkg.sourceId === "local") return "本机安装";
  return source?.name ?? pkg.sourceId;
}

function sourceLabel(pkg: MarketPackageView, sources: MarketSource[]) {
  return packageSourceLabel(
    pkg,
    sources.find((source) => source.id === pkg.sourceId),
  );
}

function checkFor(
  plugin: InstalledPlugin | undefined,
  checks: MarketCheckResult[],
) {
  if (!plugin) return undefined;
  return checks.find((check) => check.pluginId === plugin.id);
}

function CheckBadge({ check }: { check?: MarketCheckResult }) {
  if (!check) return null;
  if (check.status === "update") return <Badge tone="warn">有更新</Badge>;
  if (check.status === "removed") return <Badge tone="err">来源已移除</Badge>;
  if (check.status === "unreadable") return <Badge tone="err">来源不可读</Badge>;
  return null;
}

function capabilitySummary(pkg: MarketPackageView) {
  const groups = groupComponents(pkg);
  if (!groups.length) {
    return pkg.installedPlugin?.kind === "cli" ? "CLI" : "未声明能力";
  }
  return groups
    .map((group) =>
      group.kind === "cli"
        ? "CLI"
        : `${group.components.length} 个${group.label}`,
    )
    .join(" · ");
}

function pluginMatches(plugin: InstalledPlugin | undefined, query: string) {
  if (!plugin) return false;
  const needle = query.trim().toLowerCase();
  if (!needle) return true;
  return [
    plugin.id,
    plugin.name,
    plugin.description,
    plugin.command,
    plugin.family?.name,
    ...(plugin.actions ?? []).flatMap((action) => [
      action.id,
      action.name,
      action.description,
    ]),
    ...(plugin.commands ?? []).flatMap((command) => [
      command.name,
      command.description,
    ]),
  ].some((value) => typeof value === "string" && value.toLowerCase().includes(needle));
}

function PluginRow({
  pkg,
  sources,
  check,
  busy,
  workspace,
  onDetail,
  onInstall,
}: {
  pkg: MarketPackageView;
  sources: MarketSource[];
  check?: MarketCheckResult;
  busy: boolean;
  workspace: string;
  onDetail: () => void;
  onInstall: () => void;
}) {
  const plugin = pkg.installedPlugin;
  const problem = plugin?.problem?.trim();
  return (
    <article
      className={[
        "catalog-row",
        pkg.installed ? "is-installed" : "",
        problem ? "is-problem" : "",
      ].filter(Boolean).join(" ")}
    >
      <span className="catalog-row-icon" aria-hidden="true">
        {pkg.installed
          ? <PackageCheck size={17} strokeWidth={1.75} />
          : <Boxes size={17} strokeWidth={1.75} />}
      </span>
      <div className="catalog-row-main">
        <div className="catalog-row-title">
          <strong>{pkg.name}</strong>
          {pkg.version && <Badge tone="muted">{pkg.version}</Badge>}
          {pkg.installed && <Badge tone="ok">已安装</Badge>}
          {plugin?.enabled === false && <Badge tone="muted">已停用</Badge>}
          {problem && <Badge tone="err">异常</Badge>}
          <CheckBadge check={check} />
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
          <span className="catalog-row-source">
            {sourceLabel(pkg, sources)}
          </span>
          {pkg.revision && (
            <>
              <span className="catalog-dot" aria-hidden="true" />
              <code>{shortRevision(pkg.revision)}</code>
            </>
          )}
          <span className="catalog-dot" aria-hidden="true" />
          <span>{capabilitySummary(pkg)}</span>
        </div>
      </div>
      <div className="catalog-row-side">
        <Button variant="ghost" size="sm" onClick={onDetail}>
          详情
        </Button>
        {!pkg.installed && (
          <Button
            variant="primary"
            size="sm"
            disabled={busy || !workspace}
            disabledReason={!workspace ? "先选择工作区" : undefined}
            onClick={onInstall}
          >
            {busy ? "安装中…" : "安装"}
          </Button>
        )}
      </div>
    </article>
  );
}

function DetailDrawer({
  pkg,
  source,
  check,
  busy,
  workspace,
  onClose,
  onInstall,
}: {
  pkg?: MarketPackageView;
  source?: MarketSource;
  check?: MarketCheckResult;
  busy: boolean;
  workspace: string;
  onClose: () => void;
  onInstall: () => void;
}) {
  if (!pkg) return null;
  const groups = groupComponents(pkg);
  const plugin = pkg.installedPlugin;
  const problem = plugin?.problem?.trim();
  return (
    <Drawer
      open
      onClose={onClose}
      title={pkg.name}
      width={600}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            关闭
          </Button>
          {!pkg.installed && (
            <Button
              variant="primary"
              disabled={busy || !workspace}
              disabledReason={!workspace ? "先选择工作区" : undefined}
              onClick={onInstall}
            >
              {busy ? "安装中…" : "安装到工作区"}
            </Button>
          )}
        </>
      }
    >
      <div className="catalog-detail">
        {problem && (
          <div className="catalog-problem" role="alert">
            <TriangleAlert size={15} strokeWidth={1.75} aria-hidden="true" />
            <span>{problem}</span>
          </div>
        )}
        <p className="catalog-detail-description">
          {pkg.description || "发布方未提供说明"}
        </p>
        <dl className="catalog-meta">
          <dt>来源</dt>
          <dd>{packageSourceLabel(pkg, source)}</dd>
          <dt>版本</dt>
          <dd>{pkg.version || "发布方未声明版本"}</dd>
          {pkg.revision && (
            <>
              <dt>目录修订</dt>
              <dd><code>{pkg.revision}</code></dd>
            </>
          )}
          {pkg.directory && (
            <>
              <dt>{plugin ? "安装目录" : "包目录"}</dt>
              <dd><code>{pkg.directory}</code></dd>
            </>
          )}
          <dt>状态</dt>
          <dd>
            {pkg.installed ? <Badge tone="ok">已安装</Badge> : <Badge tone="muted">未安装</Badge>}
            {plugin?.enabled === false && <Badge tone="muted">已停用</Badge>}
            <CheckBadge check={check} />
          </dd>
        </dl>

        <section className="catalog-detail-section">
          <h3>插件能力</h3>
          {groups.length ? (
            <div className="catalog-capability-grid">
              {groups.map((group) => (
                <div className="catalog-capability-group" key={group.kind}>
                  <div className="catalog-capability-head">
                    <span>{group.label}</span>
                    <Badge tone="muted">{group.components.length}</Badge>
                  </div>
                  <ul className="catalog-capability-list">
                    {group.components.map((component, index) => (
                      <li key={component.kind + ":" + component.path + ":" + index}>
                        <span>{component.name}</span>
                        {component.path && component.path !== component.name && (
                          <code>{component.path}</code>
                        )}
                      </li>
                    ))}
                  </ul>
                </div>
              ))}
            </div>
          ) : (
            <p className="catalog-muted">发布方未声明动作、命令或 CLI。</p>
          )}
        </section>

        {(source?.repository || pkg.sourceUrl || plugin?.directory) && (
          <section className="catalog-detail-section">
            <h3>来源信息</h3>
            <p className="catalog-detail-path">
              <code>{source?.repository || plugin?.directory || "本机安装"}</code>
            </p>
            {pkg.sourceUrl && (
              <div className="catalog-detail-actions">
                <Button
                  variant="ghost"
                  size="sm"
                  icon={<ExternalLink size={14} strokeWidth={1.75} />}
                  onClick={() =>
                    window.open(pkg.sourceUrl, "_blank", "noopener,noreferrer")
                  }
                >
                  打开来源
                </Button>
              </div>
            )}
          </section>
        )}
      </div>
    </Drawer>
  );
}

export function PluginCenter() {
  const { online, workspace, reconnect, navigate } = useStudio();
  const [data, setData] = useState<MarketData>({
    generatedFrom: "",
    sourceRevision: {},
    sources: [],
    packages: [],
  });
  const [plugins, setPlugins] = useState<InstalledPlugin[]>([]);
  const [checks, setChecks] = useState<MarketCheckResult[]>([]);
  const [sourceProblems, setSourceProblems] = useState<MarketSourceProblem[]>([]);
  const [section, setSection] = useState<Section>("installed");
  const [query, setQuery] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [detailKey, setDetailKey] = useState("");
  const [busyKey, setBusyKey] = useState("");

  async function load() {
    setLoading(true);
    setError("");
    setSourceProblems([]);
    try {
      const result = await loadMarket(workspace);
      setData(result.data);
      setPlugins(result.plugins);
      setChecks(result.checks);
      setSourceProblems(result.problems);
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    if (!online) {
      setData({
        generatedFrom: "",
        sourceRevision: {},
        sources: [],
        packages: [],
      });
      setPlugins([]);
      setChecks([]);
      setSourceProblems([]);
      return;
    }
    void load();
  }, [online, workspace]);

  const packages = useMemo(
    () => data.packages.map((pkg) => installedPackageView(pkg, plugins)),
    [data.packages, plugins],
  );
  const localInstalled = useMemo(() => {
    const covered = new Set<string>();
    for (const pkg of packages) {
      if (!pkg.installedPlugin) continue;
      covered.add(pkg.installedPlugin.id);
      covered.add(pkg.installedPlugin.name);
    }
    return plugins
      .filter((plugin) => !covered.has(plugin.id) && !covered.has(plugin.name))
      .map(installedPluginPackage);
  }, [packages, plugins]);
  const installed = useMemo(
    () => [...packages.filter((pkg) => pkg.installed), ...localInstalled],
    [packages, localInstalled],
  );
  const market = packages.filter((pkg) => !pkg.installed);
  const visibleInstalled = installed.filter(
    (pkg) =>
      packageMatches(pkg, query, data.sources)
      || pluginMatches(pkg.installedPlugin, query),
  );
  const visibleMarket = market.filter((pkg) =>
    packageMatches(pkg, query, data.sources),
  );
  const detailViews = [...packages, ...localInstalled];
  const detail = detailViews.find(
    (pkg) => marketPackageKey(pkg.sourceId, pkg.id) === detailKey,
  );
  const checkCount = checks.filter((check) => check.status === "update").length;

  async function install(pkg: MarketPackageView) {
    const key = marketPackageKey(pkg.sourceId, pkg.id);
    setBusyKey(key);
    setError("");
    try {
      await installMarketPackage(entryForPackage(pkg), workspace);
      setPlugins((current) => [
        {
          schemaVersion: 2,
          id: pkg.id,
          name: pkg.name,
          version: pkg.version,
          kind: "cli",
          description: pkg.description,
          enabled: true,
          directory: pkg.directory,
        },
        ...current.filter((plugin) => plugin.id !== pkg.id),
      ]);
      toast("插件已安装", "ok");
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setBusyKey("");
    }
  }

  const sectionTabs = [
    { id: "installed", label: "已安装", count: installed.length },
    { id: "market", label: "插件市场", count: market.length },
  ];

  return (
    <div className="document-page plugin-page">
      <PageHeader
        title="插件"
        actions={
          <Button
            variant="ghost"
            size="sm"
            icon={<RefreshCw size={15} strokeWidth={1.75} />}
            disabled={!online || loading}
            onClick={() => void load()}
          >
            {loading ? "刷新中…" : "刷新目录"}
          </Button>
        }
      />
      <div className="document-page-body catalog-page-body">
        {!online ? (
          <div className="catalog-empty">
            <EmptyState
              icon={<Plug size={32} strokeWidth={1.75} />}
              title="引擎未连接"
              description="连接后查看已安装插件和插件市场。"
              action={
                <Button size="sm" onClick={reconnect}>
                  重新连接
                </Button>
              }
            />
          </div>
        ) : (
          <>
            <div className="catalog-toolbar">
              <Tabs
                items={sectionTabs}
                value={section}
                onChange={(value) => setSection(value as Section)}
              />
              <div className="catalog-toolbar-end">
                {section === "installed" && checkCount > 0 && (
                  <Badge tone="warn">{checkCount} 个有更新</Badge>
                )}
                <div className="catalog-search">
                  <Input
                    value={query}
                    icon={<Search size={15} strokeWidth={1.75} />}
                    placeholder="搜索插件、动作或命令"
                    aria-label="搜索插件"
                    onChange={(event) => setQuery(event.target.value)}
                  />
                </div>
              </div>
            </div>

            {error && (
              <div className="catalog-notice" role="alert">
                <CircleX size={15} strokeWidth={1.75} aria-hidden="true" />
                <span>{error}</span>
              </div>
            )}
            {sourceProblems.length > 0 && (
              <div className="catalog-notice" role="alert">
                <CircleX size={15} strokeWidth={1.75} aria-hidden="true" />
                <span>
                  {sourceProblems.length} 个插件条目无法读取：
                  {sourceProblems
                    .slice(0, 3)
                    .map(problem =>
                      `${problem.sourceId}/${problem.path ?? ""} ${problem.problem}`,
                    )
                    .join("；")}
                  {sourceProblems.length > 3 ? "；更多见设置 → 目录源" : ""}
                </span>
              </div>
            )}

            <div className="catalog-scroll">
              <div className="catalog-stack">
                {loading && !packages.length && !plugins.length ? (
                  <Skeleton lines={6} />
                ) : section === "installed" ? (
                  <div className="catalog-group">
                    <div className="catalog-group-label">
                      已安装
                      <span>{installed.length}</span>
                    </div>
                    {visibleInstalled.length ? (
                      <div className="catalog-list">
                        {visibleInstalled.map((pkg) => {
                          const key = marketPackageKey(pkg.sourceId, pkg.id);
                          return (
                            <PluginRow
                              key={key}
                              pkg={pkg}
                              sources={data.sources}
                              check={checkFor(pkg.installedPlugin, checks)}
                              busy={busyKey === key}
                              workspace={workspace}
                              onDetail={() => setDetailKey(key)}
                              onInstall={() => void install(pkg)}
                            />
                          );
                        })}
                      </div>
                    ) : (
                      <div className="catalog-empty">
                        <EmptyState
                          icon={<PackageCheck size={32} strokeWidth={1.75} />}
                          title={query ? "没有匹配的已安装插件" : "还没有安装插件"}
                          description={
                            query
                              ? "换个关键词，或清空搜索。"
                              : "从插件市场安装后，插件会出现在这里。"
                          }
                          action={
                            query ? (
                              <Button size="sm" onClick={() => setQuery("")}>
                                清空搜索
                              </Button>
                            ) : (
                              <Button size="sm" onClick={() => setSection("market")}>
                                浏览插件市场
                              </Button>
                            )
                          }
                        />
                      </div>
                    )}
                  </div>
                ) : (
                  <div className="catalog-group">
                    <div className="catalog-group-label">
                      可安装
                      <span>{market.length}</span>
                    </div>
                    {visibleMarket.length ? (
                      <div className="catalog-list">
                        {visibleMarket.map((pkg) => {
                          const key = marketPackageKey(pkg.sourceId, pkg.id);
                          return (
                            <PluginRow
                              key={key}
                              pkg={pkg}
                              sources={data.sources}
                              busy={busyKey === key}
                              workspace={workspace}
                              onDetail={() => setDetailKey(key)}
                              onInstall={() => void install(pkg)}
                            />
                          );
                        })}
                      </div>
                    ) : (
                      <div className="catalog-empty">
                        <EmptyState
                          icon={<Boxes size={32} strokeWidth={1.75} />}
                          title={
                            query
                              ? "没有匹配的插件"
                              : packages.length
                                ? "全部插件都已安装"
                                : "插件市场为空"
                          }
                          description={
                            query
                              ? "搜索会命中包名、简介、动作、命令和 CLI。"
                              : packages.length
                                ? "已安装的插件在「已安装」里查看。"
                                : "先在设置 → 目录源配置插件仓，再刷新目录。"
                          }
                          action={
                            query ? (
                              <Button size="sm" onClick={() => setQuery("")}>
                                清空搜索
                              </Button>
                            ) : packages.length ? (
                              <Button size="sm" onClick={() => setSection("installed")}>
                                查看已安装
                              </Button>
                            ) : (
                              <div className="catalog-empty-actions">
                                <Button
                                  size="sm"
                                  onClick={() =>
                                    navigate("settings", { settingsTab: "catalog" })
                                  }
                                >
                                  配置目录源
                                </Button>
                                <Button
                                  variant="ghost"
                                  size="sm"
                                  disabled={loading}
                                  onClick={() => void load()}
                                >
                                  {loading ? "刷新中…" : "刷新目录"}
                                </Button>
                              </div>
                            )
                          }
                        />
                      </div>
                    )}
                  </div>
                )}
              </div>
            </div>
          </>
        )}
      </div>

      <DetailDrawer
        pkg={detail}
        source={
          detail
            ? data.sources.find((source) => source.id === detail.sourceId)
            : undefined
        }
        check={checkFor(detail?.installedPlugin, checks)}
        busy={Boolean(
          detail && busyKey === marketPackageKey(detail.sourceId, detail.id),
        )}
        workspace={workspace}
        onClose={() => setDetailKey("")}
        onInstall={() => {
          if (detail) void install(detail);
        }}
      />
    </div>
  );
}
