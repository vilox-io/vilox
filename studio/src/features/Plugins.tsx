import { useEffect, useMemo, useState } from "react";
import {
  Boxes,
  ChevronRight,
  ExternalLink,
  PackageCheck,
  Plug,
  RefreshCw,
  Search,
} from "lucide-react";
import { useStudio } from "../StudioContext";
import type {
  InstalledPlugin,
} from "../generated/protocol";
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
} from "./plugins/api";
import {
  entryForPackage,
  groupComponents,
  installedPackageView,
  marketPackageKey,
  packageMatches,
  type MarketData,
  type MarketPackageView,
  type MarketSource,
} from "./plugins/market";
import "./plugins/plugins-market.css";

type Section = "installed" | "market";

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function shortRevision(value: string) {
  return value ? value.slice(0, 8) : "";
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
        <code>{shortRevision(pkg.revision)}</code>
      </div>
      <div className="market-card-components">
        <span>{pkg.components.length} 个组件</span>
        <span>·</span>
        <span>{pkg.installedPlugin?.enabled === false ? "已停用" : "已启用"}</span>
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
        <code>{shortRevision(pkg.revision)}</code>
      </div>
      <div className="market-card-components">
        <span>{pkg.components.length} 个组件</span>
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
  const [checks, setChecks] = useState<MarketCheckResult[]>([]);
  const [section, setSection] = useState<Section>("installed");
  const [query, setQuery] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [detailKey, setDetailKey] = useState("");
  const [busyKey, setBusyKey] = useState("");

  async function load() {
    setLoading(true);
    setError("");
    try {
      const result = await loadMarket(workspace);
      setData(result.data);
      setPlugins(result.plugins);
      setChecks(result.checks);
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
      return;
    }
    void load();
  }, [online, workspace]);

  const packages = useMemo(
    () => data.packages.map((pkg) => installedPackageView(pkg, plugins)),
    [data.packages, plugins],
  );
  const installed = packages.filter((pkg) => pkg.installed);
  const market = packages.filter((pkg) => !pkg.installed);
  const visibleInstalled = installed.filter((pkg) =>
    packageMatches(pkg, query, data.sources),
  );
  const visibleMarket = market.filter((pkg) =>
    packageMatches(pkg, query, data.sources),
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
          kind: "testing",
          description: pkg.description,
          enabled: true,
          directory: pkg.directory,
        },
        ...current,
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
    <div className="market-center">
      <PageHeader
        title="插件与技能"
        description="管理已安装插件，浏览团队插件仓。"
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
              placeholder="搜索插件名、操作、命令或 CLI"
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

          {loading && !packages.length ? (
            <Skeleton lines={7} />
          ) : section === "installed" ? (
            <section className="plugin-section">
              <header className="plugin-section-head">
                <div>
                  <h2>已安装</h2>
                  <p>组件在详情中按操作、命令和 CLI 分组展示。</p>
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
                      : "到插件市场选择包，安装后会出现在这里。"
                  }
                />
              )}
            </section>
          ) : (
            <section className="plugin-section">
              <header className="plugin-section-head">
                <div>
                  <h2>团队插件仓</h2>
                  <p>vilox-plugins 仓中的可安装插件。</p>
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
                  description="搜索会命中包名、简介、操作、命令和 CLI。"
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
