import { useEffect, useState } from "react";
import {
  Boxes,
  CheckCircle2,
  ChevronRight,
  Download,
  FileCode2,
  Layers3,
  Search,
  ShieldAlert,
} from "lucide-react";
import { platformLabel } from "../../device-display";
import type { CatalogEntryRef, CatalogPlan } from "../../generated/protocol";
import { Badge, Button, Drawer, EmptyState, Input, Skeleton, toast } from "../../ui";
import {
  applyMarketPlan,
  getCaseSource,
  listMarketEntries,
  planInstall,
  sourceLabel,
  type MarketEntryDetail,
} from "./market-data";
import "./market.css";

function dependencyLabel(entry: CatalogEntryRef) {
  return entry.displayName ?? entry.entryId;
}

function CaseDetailDrawer({
  detail,
  workspace,
  onClose,
  onInstalled,
}: {
  detail?: MarketEntryDetail;
  workspace: string;
  onClose: () => void;
  onInstalled: (packageId: string) => void;
}) {
  const [plan, setPlan] = useState<CatalogPlan>();
  const [planning, setPlanning] = useState(false);
  const [installing, setInstalling] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    setPlan(undefined);
    setError("");
    if (!detail) return;
    let active = true;
    setPlanning(true);
    void planInstall(workspace, detail.entry)
      .then(value => { if (active) setPlan(value); })
      .catch(cause => {
        if (active) setError(cause instanceof Error ? cause.message : "生成安装计划失败");
      })
      .finally(() => { if (active) setPlanning(false); });
    return () => { active = false; };
  }, [detail, workspace]);

  const missing = plan?.items.filter(item => item.missingPermissions.length || item.conflicts.length) ?? [];
  const blockers = plan?.items.reduce((total, item) =>
    total + item.conflicts.length + item.missingPermissions.length, 0
  ) ?? 0;

  async function install() {
    if (!detail || !plan) return;
    setInstalling(true);
    setError("");
    try {
      await applyMarketPlan(workspace, plan);
      toast("用例已安装到工作区", "ok");
      onInstalled(detail.entry.entryId);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "安装失败");
    } finally {
      setInstalling(false);
    }
  }

  return (
    <Drawer
      open={Boolean(detail)}
      onClose={onClose}
      title={detail?.entry.displayName ?? "用例详情"}
      width={620}
      footer={
        detail ? (
          <>
            <Button variant="ghost" onClick={onClose}>关闭</Button>
            <Button
              variant="primary"
              icon={<Download size={15} strokeWidth={1.75} />}
              disabled={!plan || planning || installing || blockers > 0}
              disabledReason={blockers ? "依赖计划存在阻断项" : undefined}
              onClick={() => void install()}
            >
              {installing ? "安装中…" : "安装到工作区"}
            </Button>
          </>
        ) : undefined
      }
    >
      {detail && (
        <div className="market-case-detail">
          <section className="market-case-detail-head">
            <span className="market-case-icon" aria-hidden="true">
              <FileCode2 size={20} strokeWidth={1.65} />
            </span>
            <div>
              <p>{detail.description}</p>
              <div className="market-inline-badges">
                {detail.platforms.map(platform => <Badge tone="muted" key={platform}>{platformLabel(platform)}</Badge>)}
                {detail.apps.map(app => <Badge tone="info" key={app}>{app}</Badge>)}
                {!detail.platforms.length && <span className="market-muted">平台未声明</span>}
                {!detail.apps.length && <span className="market-muted">适用 App 未声明</span>}
              </div>
            </div>
          </section>

          <dl className="market-definition-list market-case-facts">
            {detail.author && <div><dt>作者</dt><dd>{detail.author}</dd></div>}
            {detail.entry.version && <div><dt>版本</dt><dd>{detail.entry.version}</dd></div>}
            <div><dt>来源</dt><dd>{sourceLabel(detail.entry.sourceId)}</dd></div>
            <div><dt>修订</dt><dd><code>{detail.entry.revision.slice(0, 12)}</code></dd></div>
          </dl>

          <section>
            <h3>适用环境</h3>
            {!detail.environments.length && <p className="market-muted">目录尚未提供适用环境。</p>}
            <ul className="market-chip-list">
              {detail.environments.map(environment => <li key={environment}>{environment}</li>)}
            </ul>
          </section>

          <section>
            <h3>文件清单</h3>
            {!detail.files.length && <p className="market-muted">目录尚未提供文件清单。</p>}
            <ul className="market-file-list">
              {detail.files.map(path => (
                <li key={path}>
                  <FileCode2 size={14} strokeWidth={1.75} />
                  <code>{path}</code>
                </li>
              ))}
            </ul>
          </section>

          <section>
            <h3>依赖</h3>
            {!detail.dependencies.length && (
              <p className="market-muted">
                {detail.metadataAvailable ? "没有额外插件或资源依赖。" : "目录尚未提供依赖声明。"}
              </p>
            )}
            <ul className="market-dependency-list">
              {detail.dependencies.map(dependency => {
                const resolved = plan?.items.find(item =>
                  item.entry.sourceId === dependency.sourceId &&
                  item.entry.kind === dependency.kind &&
                  item.entry.entryId === dependency.entryId
                );
                return (
                  <li key={dependency.sourceId + dependency.entryId}>
                    <span className={"market-dependency-icon is-" + dependency.kind} aria-hidden="true">
                      {dependency.kind === "resource"
                        ? <Layers3 size={15} strokeWidth={1.75} />
                        : <Boxes size={15} strokeWidth={1.75} />}
                    </span>
                    <span>
                      <strong>{dependencyLabel(dependency)}</strong>
                      <small>{dependency.kind} · {dependency.version || `修订 ${dependency.revision.slice(0, 8)}`}</small>
                    </span>
                    <Badge tone={resolved ? "info" : planning ? "muted" : "warn"}>
                      {planning ? "检查中" : resolved ? resolved.action : "计划未返回"}
                    </Badge>
                  </li>
                );
              })}
            </ul>
          </section>

          <section>
            <h3>安装依赖预览</h3>
            {planning && <Skeleton lines={4} />}
            {!planning && plan && (
              <>
                <div className="market-plan-counts">
                  <Badge tone="info">{plan.items.length} 个动作</Badge>
                  <Badge tone={blockers ? "err" : "ok"}>{blockers ? `${blockers} 个阻断项` : "可安装"}</Badge>
                </div>
                <ul className="market-plan-items">
                  {plan.items.map(item => (
                    <li key={item.entry.sourceId + item.entry.entryId}>
                      <span className={"market-plan-state is-" + item.action}>
                        {item.action === "install"
                          ? <Download size={14} strokeWidth={1.75} />
                          : <CheckCircle2 size={14} strokeWidth={1.75} />}
                      </span>
                      <span>
                        <strong>{dependencyLabel(item.entry)}</strong>
                        <small>{item.action} · {item.toRevision?.slice(0, 10) ?? item.entry.revision.slice(0, 10)}</small>
                      </span>
                    </li>
                  ))}
                </ul>
                {missing.flatMap(item => [
                  ...item.conflicts.map(conflict => (
                    <p className="market-error-text" key={item.entry.entryId + conflict.code}>
                      <ShieldAlert size={14} strokeWidth={1.75} /> {conflict.message}
                    </p>
                  )),
                  ...item.missingPermissions.map(permission => (
                    <p className="market-error-text" key={item.entry.entryId + permission}>
                      <ShieldAlert size={14} strokeWidth={1.75} /> 缺少权限 {permission}
                    </p>
                  )),
                ])}
              </>
            )}
          </section>
          {error && <p className="market-error-text" role="alert">{error}</p>}
        </div>
      )}
    </Drawer>
  );
}

export function CaseCenter({
  workspace,
  online,
  onConfigure,
  onInstalled,
}: {
  workspace: string;
  online: boolean;
  onConfigure: () => void;
  onInstalled: (packageId: string) => void;
}) {
  const [source, setSource] = useState<Awaited<ReturnType<typeof getCaseSource>>>();
  const [entries, setEntries] = useState<MarketEntryDetail[]>([]);
  const [query, setQuery] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [selected, setSelected] = useState<MarketEntryDetail>();
  const search = query.trim();

  useEffect(() => {
    setSource(undefined);
    setError("");
    if (!workspace || !online) return;
    let active = true;
    void getCaseSource(workspace)
      .then(value => { if (active) setSource(value); })
      .catch(cause => {
        if (active) setError(cause instanceof Error ? cause.message : "读取用例源失败");
      });
    return () => { active = false; };
  }, [online, workspace]);

  useEffect(() => {
    setSelected(undefined);
    setEntries([]);
    if (!source?.bound || source.bound.error) return;
    let active = true;
    setLoading(true);
    setError("");
    void listMarketEntries("case", search, workspace)
      .then(result => {
        if (active) setEntries(result);
      })
      .catch(cause => {
        if (active) setError(cause instanceof Error ? cause.message : "读取用例中心失败");
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => { active = false; };
  }, [source, search, workspace]);

  if (!online) return <EmptyState title="引擎未连接" description="连接后可浏览用例目录。" />;
  if (!workspace) return <EmptyState title="还没有工作区" description="在左上角工作区菜单里新建一个工作区。" />;

  const configure = <Button size="sm" onClick={onConfigure}>配置目录源</Button>;
  const sourceError = source ? source.bound?.error : error;
  if (sourceError) {
    return <EmptyState title="读取用例源失败" description={<span role="alert">{sourceError}</span>} action={configure} />;
  }
  if (!source) return <Skeleton lines={8} />;
  if (!source.bound) {
    return (
      <EmptyState
        icon={<FileCode2 size={32} strokeWidth={1.75} />}
        title={source.hasSources ? "当前工作区未绑定用例源" : "还没有用例目录源"}
        description={source.hasSources
          ? "在目录源设置中选择当前工作区的用例源。"
          : "添加一个用例目录源，再将它绑定到当前工作区。"}
        action={configure}
      />
    );
  }

  return (
    <section className="market-section">
      <div className="market-toolbar">
        <Input
          icon={<Search size={15} strokeWidth={1.75} />}
          placeholder="搜索用例、作者或适用 App"
          value={query}
          onChange={event => setQuery(event.target.value)}
        />
        <span className="market-toolbar-count">{entries.length} 个用例</span>
      </div>
      {loading && <Skeleton lines={8} />}
      {error && <p className="market-error-text" role="alert">{error}</p>}
      {!loading && !error && !entries.length && (
        <EmptyState
          icon={<FileCode2 size={32} strokeWidth={1.75} />}
          title={search ? "没有匹配的用例" : "当前用例源暂无用例"}
          description={search ? "换一个关键词，或清空搜索。" : "可在目录源设置中查看或切换当前工作区的用例源。"}
          action={search ? <Button size="sm" onClick={() => setQuery("")}>清空搜索</Button> : configure}
        />
      )}
      <div className="market-list">
        {entries.map(detail => (
          <article className="market-row" key={detail.entry.sourceId + detail.entry.entryId}>
            <button type="button" className="market-row-head" onClick={() => setSelected(detail)}>
              <span className="market-row-icon" aria-hidden="true">
                <FileCode2 size={17} strokeWidth={1.75} />
              </span>
              <span className="market-row-copy">
                <span className="market-row-title">
                  <strong>{detail.entry.displayName ?? detail.entry.entryId}</strong>
                  {detail.entry.version && <Badge tone="muted">{detail.entry.version}</Badge>}
                </span>
                <span className="market-row-description">{detail.description}</span>
              </span>
              <ChevronRight className="market-row-chevron" size={15} strokeWidth={1.75} aria-hidden="true" />
            </button>
            <div className="market-row-meta">
              {detail.author && <span>{detail.author}</span>}
              <span>{detail.apps.join(" · ") || "适用 App 未声明"}</span>
              <span>{detail.platforms.map(platformLabel).join(" · ") || "平台未声明"}</span>
              <span>{detail.dependencies.length} 个依赖 · {detail.files.length} 个文件</span>
            </div>
          </article>
        ))}
      </div>
      <CaseDetailDrawer
        detail={selected}
        workspace={workspace}
        onClose={() => setSelected(undefined)}
        onInstalled={packageId => {
          setSelected(undefined);
          onInstalled(packageId);
        }}
      />
    </section>
  );
}
