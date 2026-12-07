import { useEffect, useMemo, useState } from "react";
import {
  Boxes,
  ChevronRight,
  ExternalLink,
  PackageCheck,
  Plug,
  RefreshCw,
  Search,
  TerminalSquare,
} from "lucide-react";
import { useStudio } from "../StudioContext";
import type {
  InstalledPlugin,
  PluginCheckResult,
  PluginStoreEntry,
} from "../generated/protocol";
import {
  Badge,
  Button,
  Drawer,
  EmptyState,
  Input,
  PageHeader,
  SegmentedControl,
  Skeleton,
  Tabs,
  toast,
} from "../ui";
import { installMarketPackage, loadMarket } from "./plugins/api";
import {
  MARKET_DATA_MODE,
  dependencyLabel,
  dependencyTone,
  entryForPackage,
  groupComponents,
  installedPackageView,
  marketPackageKey,
  packageHosts,
  packageMatches,
  type MarketData,
  type MarketPackageView,
  type MarketSource,
  type MarketSourceFilter,
} from "./plugins/market";
import "./plugins/plugins-market.css";

type Section = "installed" | "market";

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function shortRevision(value: string) {
  return value ? value.slice(0, 8) : "";
}

function sourceOptions(
  data: MarketData,
): Array<{ id: MarketSourceFilter; label: string; count?: number }> {
  return [
    { id: "all", label: "全部", count: data.packages.length },
    ...data.sources.map((source) => ({
      id: source.id,
      label: source.name,
      count: data.packages.filter((pkg) => pkg.sourceId === source.id).length,
    })),
  ];
}

function InstalledCard({
  pkg,
  source,
  onDetail,
}: {
  pkg: MarketPackageView;
  source?: MarketSource;
  onDetail: () => void;
}) {
  return (
    <article className="market-card is-installed">
      <button type="button" className="market-card-head" onClick={onDetail}>
        <span className="market-card-icon" aria-hidden="true">
          <PackageCheck size={17} strokeWidth={1.75} />
        </span>
        <span className="market-card-copy">
          <span className="market-card-title">
            <strong>{pkg.name}</strong>
            {pkg.version && <Badge tone="muted">{pkg.version}</Badge>}
          </span>
          <span className="market-card-description">
            {pkg.description || "发布方未提供说明"}
          </span>
        </span>
        <ChevronRight
          className="market-card-chevron"
          size={15}
          strokeWidth={1.75}
          aria-hidden="true"
        />
      </button>
      <div className="market-card-meta">
        <Badge tone="ok">已安装</Badge>
        <Badge tone="muted">{source?.name ?? pkg.sourceId}</Badge>
        {packageHosts(pkg).map((host) => (
          <Badge key={host} tone="info">
            {host}
          </Badge>
        ))}
        <code>{shortRevision(pkg.revision)}</code>
      </div>
      <div className="market-card-components">
        <span>{pkg.components.length} 个组件</span>
        <span>·</span>
        <span>{pkg.clis.length} 项外部依赖</span>
        <span>·</span>
        <span>
          {pkg.installedPlugin?.enabled === false ? "已停用" : "已启用"}
        </span>
      </div>
      <footer className="market-card-footer">
        <span className="market-card-state">
          {source?.repository || "本机插件"}
        </span>
        <div className="market-card-actions">
          <Button variant="ghost" size="sm" onClick={onDetail}>
            详情
          </Button>
        </div>
      </footer>
    </article>
  );
}

function MarketCard({
  pkg,
  source,
  busy,
  onDetail,
  onInstall,
}: {
  pkg: MarketPackageView;
  source?: MarketSource;
  busy: boolean;
  onDetail: () => void;
  onInstall: () => void;
}) {
  const pendingCLIs = pkg.clis.filter(
    (cli) => cli.state === "pending-install" || cli.state === "missing",
  );
  return (
    <article className="market-card">
      <button type="button" className="market-card-head" onClick={onDetail}>
        <span className="market-card-icon" aria-hidden="true">
          <Boxes size={17} strokeWidth={1.75} />
        </span>
        <span className="market-card-copy">
          <span className="market-card-title">
            <strong>{pkg.name}</strong>
            {pkg.version && <Badge tone="muted">{pkg.version}</Badge>}
          </span>
          <span className="market-card-description">
            {pkg.description || "发布方未提供说明"}
          </span>
        </span>
        <ChevronRight
          className="market-card-chevron"
          size={15}
          strokeWidth={1.75}
          aria-hidden="true"
        />
      </button>
      <div className="market-card-meta">
        <Badge tone="muted">{source?.name ?? pkg.sourceId}</Badge>
        {packageHosts(pkg).map((host) => (
          <Badge key={host} tone="info">
            {host}
          </Badge>
        ))}
        <code>{shortRevision(pkg.revision)}</code>
      </div>
      <div className="market-card-components">
        <span>{pkg.components.length} 个组件</span>
        {pendingCLIs.length > 0 && (
          <Badge tone="warn">
            {pendingCLIs.map((cli) => cli.name).join(" · ")} 待安装
          </Badge>
        )}
        {pkg.account.state === "pending-config" && (
          <Badge tone="warn">账号待配置</Badge>
        )}
      </div>
      <footer className="market-card-footer">
        <span className="market-card-state">
          {pkg.installed ? "已安装到当前环境" : "安装包与组件由发布方清单确定"}
        </span>
        <div className="market-card-actions">
          <Button variant="ghost" size="sm" onClick={onDetail}>
            详情
          </Button>
          <Button
            variant="primary"
            size="sm"
            disabled={busy || pkg.installed}
            onClick={onInstall}
          >
            {pkg.installed ? "已安装" : busy ? "安装中…" : "安装"}
          </Button>
        </div>
      </footer>
    </article>
  );
}

function SourceTip({
  source,
  onDetect,
  onCollapse,
}: {
  source: MarketSource;
  onDetect: () => void;
  onCollapse: () => void;
}) {
  if (!source.cli) return null;
  return (
    <section
      className="market-source-tip"
      aria-label={source.name + "配套工具"}
    >
      <span className="market-source-tip-mark" aria-hidden="true">
        <TerminalSquare size={15} strokeWidth={1.75} />
      </span>
      <span className="market-source-tip-copy">
        <strong>配套工具 · {source.cli.name}</strong>
        <span>
          {source.id === "personal-skills"
            ? "部分插件用它读取企微或 INFO 文档。"
            : "部分插件用它访问业务平台。"}{" "}
          <Badge tone={dependencyTone(source.cli.state)}>
            {dependencyLabel(source.cli.state)}
          </Badge>
        </span>
      </span>
      <span className="market-source-tip-actions">
        {source.cli.installUrl && (
          <a href={source.cli.installUrl} target="_blank" rel="noreferrer">
            查看安装方式
          </a>
        )}
        <Button variant="ghost" size="sm" onClick={onDetect}>
          重新检测
        </Button>
        <Button variant="ghost" size="sm" onClick={onCollapse}>
          收起
        </Button>
      </span>
    </section>
  );
}

function DependencySection({ pkg }: { pkg: MarketPackageView }) {
  return (
    <section className="market-detail-section">
      <h3>外部依赖</h3>
      <div className="market-dependency-list">
        {pkg.clis.map((cli, index) => (
          <div
            className="market-dependency"
            key={cli.kind + ":" + cli.name + ":" + index}
          >
            <strong>{cli.name}</strong>
            <Badge tone={dependencyTone(cli.state)}>
              {dependencyLabel(cli.state)}
            </Badge>
            <p>{cli.detail}</p>
          </div>
        ))}
        <div className="market-dependency">
          <strong>账号与平台访问</strong>
          <Badge tone={dependencyTone(pkg.account.state)}>
            {dependencyLabel(pkg.account.state)}
          </Badge>
          <p>{pkg.account.detail}</p>
        </div>
      </div>
    </section>
  );
}

function DetailDrawer({
  pkg,
  source,
  busy,
  workspace,
  onClose,
  onInstall,
}: {
  pkg?: MarketPackageView;
  source?: MarketSource;
  busy: boolean;
  workspace: string;
  onClose: () => void;
  onInstall: () => void;
}) {
  if (!pkg) return null;
  const groups = groupComponents(pkg);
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
          <Button
            variant="primary"
            disabled={busy || pkg.installed || !workspace}
            disabledReason={!workspace ? "先选择工作区" : undefined}
            onClick={onInstall}
          >
            {pkg.installed ? "已安装" : busy ? "安装中…" : "安装到工作区"}
          </Button>
        </>
      }
    >
      <div className="market-detail">
        <p className="market-detail-description">
          {pkg.description || "发布方未提供说明"}
        </p>
        <dl className="market-detail-meta">
          <dt>来源</dt>
          <dd>{source?.name ?? pkg.sourceId}</dd>
          <dt>版本</dt>
          <dd>{pkg.version || "发布方未声明版本"}</dd>
          <dt>目录修订</dt>
          <dd>
            <code>{pkg.revision}</code>
          </dd>
          <dt>可用宿主</dt>
          <dd>{packageHosts(pkg).join(" · ") || "发布方未声明宿主"}</dd>
          <dt>包目录</dt>
          <dd>
            <code>{pkg.directory}</code>
          </dd>
        </dl>

        <section className="market-detail-section">
          <h3>包内组件</h3>
          <div className="market-component-groups">
            {groups.map((group) => (
              <div className="market-component-group" key={group.kind}>
                <strong>{group.label}</strong>
                <div className="market-component-list">
                  {group.components.map((component, index) => (
                    <code
                      key={component.kind + ":" + component.path + ":" + index}
                    >
                      {component.name}
                    </code>
                  ))}
                </div>
              </div>
            ))}
          </div>
        </section>

        <DependencySection pkg={pkg} />

        {source && (
          <section className="market-detail-section">
            <h3>来源信息</h3>
            <p>{source.repository || "Vilox 内置包"}</p>
            {pkg.sourceUrl && (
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
            )}
          </section>
        )}
      </div>
    </Drawer>
  );
}

export function PluginCenter() {
  const { online, workspace, reconnect } = useStudio();
  const [data, setData] = useState<MarketData>({
    generatedFrom: "",
    sourceRevision: {},
    sources: [],
    packages: [],
  });
  const [plugins, setPlugins] = useState<InstalledPlugin[]>([]);
  const [store, setStore] = useState<PluginStoreEntry[]>([]);
  const [checks, setChecks] = useState<PluginCheckResult[]>([]);
  const [section, setSection] = useState<Section>("installed");
  const [sourceFilter, setSourceFilter] = useState<MarketSourceFilter>("all");
  const [query, setQuery] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [detailKey, setDetailKey] = useState("");
  const [busyKey, setBusyKey] = useState("");
  const [hiddenTips, setHiddenTips] = useState<Set<string>>(() => new Set());

  async function load() {
    setLoading(true);
    setError("");
    try {
      const result = await loadMarket();
      setData(result.data);
      setPlugins(result.plugins);
      setStore(result.store);
      setChecks(result.checks);
      setError(result.engineError ?? "");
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
      setStore([]);
      setChecks([]);
      return;
    }
    void load();
  }, [online, workspace]);

  const packages = useMemo(
    () => data.packages.map((pkg) => installedPackageView(pkg, plugins, store)),
    [data.packages, plugins, store],
  );
  const installed = packages.filter((pkg) => pkg.installed);
  const market = packages.filter((pkg) => !pkg.installed);
  const visibleInstalled = installed.filter((pkg) =>
    packageMatches(pkg, query, data.sources),
  );
  const sourceScoped =
    sourceFilter === "all"
      ? market
      : market.filter((pkg) => pkg.sourceId === sourceFilter);
  const visibleMarket = sourceScoped.filter((pkg) =>
    packageMatches(pkg, query, data.sources),
  );
  const selectedSource = data.sources.find(
    (source) => source.id === sourceFilter,
  );
  const detail = packages.find(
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
          schemaVersion: 1,
          id: pkg.id,
          name: pkg.name,
          version: pkg.version,
          kind: pkg.sourceId === "vilox-native" ? "testing" : "cli",
          description: pkg.description,
          enabled: true,
          directory: pkg.directory,
        },
        ...current,
      ]);
      toast(
        MARKET_DATA_MODE === "mock"
          ? "安装流程已验证，当前为 mock 目录"
          : "插件已安装",
        "ok",
      );
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setBusyKey("");
    }
  }

  function collapseTip(sourceId: string) {
    setHiddenTips((current) => new Set(current).add(sourceId));
  }

  const sectionTabs = [
    { id: "installed", label: "已安装", count: installed.length },
    { id: "market", label: "插件市场", count: market.length },
  ];

  return (
    <div className="market-center">
      <PageHeader
        title="插件与技能"
        description="管理已安装能力，浏览上游技能包与 Vilox 原生插件。"
      />

      {!online ? (
        <EmptyState
          icon={<Plug size={32} strokeWidth={1.75} />}
          title="连接 Engine 后查看插件"
          description="目录浏览使用 Engine 的工作区权限；当前页面不会启动 Engine。"
          action={<Button size="sm" onClick={reconnect}>重新连接</Button>}
        />
      ) : (
        <>
          {error && (
            <p className="plugin-notice is-error" role="alert">
              {error}
            </p>
          )}
          {MARKET_DATA_MODE === "mock" && (
            <p className="plugin-notice" role="status">
              当前使用 T03 目录快照：personal 86 个包、business-ad 40
              个包、Vilox 原生 3 个包。 安装动作在 mock
              模式只更新本页状态，Engine 目录接入点已保留。
            </p>
          )}

          <Tabs
            items={sectionTabs}
            value={section}
            onChange={(value) => setSection(value as Section)}
          />

          <div className="plugin-toolbar">
            <Input
              className="plugin-toolbar-search"
              value={query}
              icon={<Search size={15} strokeWidth={1.75} />}
              placeholder="搜索包名、Skill、命令、宿主或依赖"
              onChange={(event) => setQuery(event.target.value)}
            />
            <div className="plugin-toolbar-actions">
              <Button
                variant="ghost"
                size="sm"
                icon={<RefreshCw size={15} strokeWidth={1.75} />}
                disabled={loading}
                onClick={() => void load()}
              >
                {loading ? "刷新中…" : "刷新目录"}
              </Button>
              {section === "installed" && checkCount > 0 && (
                <Badge tone="warn">{checkCount} 个更新可用</Badge>
              )}
            </div>
          </div>

          {section === "market" && (
            <div className="market-source-nav">
              <SegmentedControl
                items={sourceOptions(data)}
                value={sourceFilter}
                onChange={(value) =>
                  setSourceFilter(value as MarketSourceFilter)
                }
                ariaLabel="插件来源"
              />
            </div>
          )}

          {section === "market" &&
            selectedSource?.cli &&
            !hiddenTips.has(selectedSource.id) && (
              <SourceTip
                source={selectedSource}
                onDetect={() => {
                  toast(
                    `${selectedSource.cli?.name} 检测入口已触发，等待 Engine 检测方法接入`,
                    "info",
                  );
                }}
                onCollapse={() => collapseTip(selectedSource.id)}
              />
            )}

          {loading && !packages.length ? (
            <Skeleton lines={7} />
          ) : section === "installed" ? (
            <section className="plugin-section">
              <header className="plugin-section-head">
                <div>
                  <h2>已安装</h2>
                  <p>同包多宿主归为一张卡；组件与依赖在详情中分别展示。</p>
                </div>
              </header>
              {visibleInstalled.length ? (
                <div className="plugin-card-grid">
                  {visibleInstalled.map((pkg) => (
                    <InstalledCard
                      key={marketPackageKey(pkg.sourceId, pkg.id)}
                      pkg={pkg}
                      source={data.sources.find(
                        (source) => source.id === pkg.sourceId,
                      )}
                      onDetail={() =>
                        setDetailKey(marketPackageKey(pkg.sourceId, pkg.id))
                      }
                    />
                  ))}
                </div>
              ) : (
                <EmptyState
                  icon={<PackageCheck size={32} strokeWidth={1.75} />}
                  title={query ? "没有匹配的已安装插件" : "还没有安装插件"}
                  description={
                    query
                      ? "清空搜索或换一个组件名。"
                      : "到插件市场选择来源和包，安装后会出现在这里。"
                  }
                />
              )}
            </section>
          ) : (
            <section className="plugin-section">
              <header className="plugin-section-head">
                <div>
                  <h2>
                    {sourceFilter === "all" ? "全部来源" : selectedSource?.name}
                  </h2>
                  <p>
                    {sourceFilter === "all"
                      ? "跨 personal、business-ad 与 Vilox 原生目录搜索。"
                      : selectedSource?.repository || "Vilox 内置目录"}
                  </p>
                </div>
              </header>
              {visibleMarket.length ? (
                <div className="plugin-card-grid">
                  {visibleMarket.map((pkg) => (
                    <MarketCard
                      key={marketPackageKey(pkg.sourceId, pkg.id)}
                      pkg={pkg}
                      source={data.sources.find(
                        (source) => source.id === pkg.sourceId,
                      )}
                      busy={busyKey === marketPackageKey(pkg.sourceId, pkg.id)}
                      onDetail={() =>
                        setDetailKey(marketPackageKey(pkg.sourceId, pkg.id))
                      }
                      onInstall={() => void install(pkg)}
                    />
                  ))}
                </div>
              ) : (
                <EmptyState
                  icon={<Boxes size={32} strokeWidth={1.75} />}
                  title="没有匹配的插件"
                  description="搜索会命中包名、简介、Skill、命令、CLI 和宿主名。"
                />
              )}
            </section>
          )}
        </>
      )}

      <DetailDrawer
        pkg={detail}
        source={
          detail
            ? data.sources.find((source) => source.id === detail.sourceId)
            : undefined
        }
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
