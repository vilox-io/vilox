import { useEffect, useMemo, useRef, useState } from "react";
import {
  Boxes,
  ChevronRight,
  Database,
  FileCode,
  GitBranch,
  KeyRound,
  MoreHorizontal,
  Plug,
  RefreshCw,
  Search,
  Upload,
} from "lucide-react";
import { call } from "../bridge";
import { useStudio } from "../StudioContext";
import type {
  EnvVarStatus,
  InstalledPlugin,
  PluginCheckResult,
  PluginSource,
  PluginStoreEntry,
} from "../generated/protocol";
import {
  buildPluginCatalog,
  shortCommit,
  sourceTone,
  type PluginCatalogCard,
} from "./plugins/catalog";
import { PluginConfig } from "./settings/PluginConfig";
import {
  Badge,
  Button,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Input,
  Menu,
  PageHeader,
  Skeleton,
  Switch,
  Tabs,
  toast,
} from "../ui";
import "../styles/settings.css";
import "../styles/plugins.css";

type TabID = "installed" | "available" | "updates" | "credentials";
type CardMode = "installed" | "available" | "update" | "credential";

function cardMode(tab: TabID): CardMode {
  if (tab === "updates") return "update";
  if (tab === "credentials") return "credential";
  return tab;
}

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function storeProblem(message: string) {
  if (message.includes("PLUGIN_STORE_NOT_CONFIGURED")) {
    return "Engine 进程未设置 VILOX_PLUGIN_STORE。配置 GitLab 项目地址和 GITLAB_TOKEN 后，源插件会出现在这里。";
  }
  if (message.includes("PLUGIN_STORE_AUTH_FAILED")) {
    return "GitLab 拒绝了访问。检查 GITLAB_TOKEN 是否有读取项目与仓库的权限。";
  }
  if (message.includes("PLUGIN_STORE_INDEX_NOT_FOUND")) {
    return "源仓库缺少 vilox-plugin-index.json，或该文件不在 HEAD。";
  }
  return message;
}

function scanMeta(status?: PluginStoreEntry["scanStatus"]) {
  if (status === "passed") return { tone: "ok" as const, label: "扫描通过" };
  if (status === "warnings") return { tone: "warn" as const, label: "扫描存在警告" };
  if (status === "failed") return { tone: "err" as const, label: "扫描失败" };
  return undefined;
}

function sourceIcon(kind: string) {
  if (kind === "knowledge") return Database;
  if (kind === "code") return FileCode;
  return Boxes;
}

function SourceList({ sources }: { sources: PluginSource[] }) {
  return (
    <ul className="plugin-store-source-list">
      {sources.map(source => {
        const Icon = sourceIcon(source.kind);
        return (
          <li key={source.id}>
            <Icon size={14} strokeWidth={1.75} aria-hidden="true" />
            <span>{source.name || source.id}</span>
            <Badge tone="muted">{source.kind}</Badge>
            {source.repository && <code>{source.repository}</code>}
          </li>
        );
      })}
    </ul>
  );
}

function EnvRequirements({ card }: { card: PluginCatalogCard }) {
  if (!card.requirementsKnown) {
    return <span className="plugin-store-muted">安装后检测所需凭据</span>;
  }
  if (!card.requiredEnv.length) {
    return <span className="plugin-store-muted">未声明凭据</span>;
  }
  return (
    <>
      {card.requiredEnv.map(requirement => {
        const missing = card.missingEnv.includes(requirement.key);
        const state = !card.envKnown
          ? ""
          : missing
            ? " · 缺失"
            : " · 已设置";
        return (
          <Badge
            key={requirement.key}
            tone={!card.envKnown ? "muted" : missing ? "err" : "ok"}
            title={requirement.description}
          >
            {requirement.key}{requirement.required === false ? " · 可选" : state}
          </Badge>
        );
      })}
    </>
  );
}

function CatalogCard({
  card,
  mode,
  checking,
  busyId,
  onDetail,
  onToggle,
  onRemove,
  onUpdate,
  onInstall,
  onConfigure,
}: {
  card: PluginCatalogCard;
  mode: CardMode;
  checking: boolean;
  busyId: string;
  onDetail: () => void;
  onToggle: (enabled: boolean) => void;
  onRemove: () => void;
  onUpdate: () => void;
  onInstall: () => void;
  onConfigure: () => void;
}) {
  const anyBusy = busyId !== "";
  const thisBusy = busyId === "update:" + card.id;
  const storeInstallBusy = busyId === "install-store:" + card.id;
  const scanFailed = card.store?.scanStatus === "failed";
  const scan = scanMeta(card.store?.scanStatus);
  return (
    <article className={"plugin-store-card" + (card.problem ? " is-problem" : "")}>
      <button type="button" className="plugin-store-open" onClick={onDetail}>
        <span className="plugin-store-icon" aria-hidden="true">
          <Boxes size={16} strokeWidth={1.75} />
        </span>
        <span className="plugin-store-copy">
          <span className="plugin-store-title">
            <strong>{card.name}</strong>
            <Badge tone="muted">{card.version}</Badge>
            {card.platform && <Badge tone="muted">{card.platform}</Badge>}
          </span>
          <span className="plugin-store-description">
            {card.description || "未提供说明"}
          </span>
        </span>
        <ChevronRight size={15} strokeWidth={1.75} aria-hidden="true" />
      </button>

      {card.problem && <p className="plugin-store-problem" role="alert">{card.problem}</p>}

      <div className="plugin-store-source-row">
        {checking && card.upstream && !card.check ? (
          <Badge tone="info">检查中</Badge>
        ) : (
          <Badge tone={sourceTone(card.source.state)}>{card.source.label}</Badge>
        )}
        {card.source.detail && (
          <span className="plugin-store-source-detail" title={card.source.detail}>
            {card.source.detail}
          </span>
        )}
        {card.store?.commit && <code className="plugin-store-commit">{shortCommit(card.store.commit)}</code>}
        {card.check?.commit && <code className="plugin-store-commit">{shortCommit(card.check.commit)}</code>}
        {scan && <Badge tone={scan.tone}>{scan.label}</Badge>}
      </div>

      <div className="plugin-store-env">
        <KeyRound size={14} strokeWidth={1.75} aria-hidden="true" />
        <EnvRequirements card={card} />
      </div>

      {mode === "installed" && (
        <footer className="plugin-store-foot">
          <Switch
            checked={Boolean(card.enabled)}
            disabled={anyBusy}
            label="启用"
            onChange={onToggle}
          />
          <Menu
            ariaLabel={card.name + "更多操作"}
            trigger={<MoreHorizontal size={16} strokeWidth={1.75} />}
            items={[
              { label: "查看详情", onSelect: onDetail },
              {
                label: "卸载",
                danger: true,
                onSelect: onRemove,
                disabledReason: anyBusy ? "正在更新插件" : undefined,
              },
            ]}
          />
        </footer>
      )}

      {mode === "available" && (
        <footer className="plugin-store-foot">
          <span className="plugin-store-gap">
            {scanFailed ? "静态扫描未通过，不能安装" : "确认后从插件源安装"}
          </span>
          <span className="plugin-store-actions">
            <Button
              variant="primary"
              size="sm"
              disabled={anyBusy}
              disabledReason={scanFailed ? "静态扫描未通过" : undefined}
              onClick={onInstall}
            >
              {storeInstallBusy ? "安装中…" : "安装"}
            </Button>
            <Button variant="ghost" size="sm" onClick={onDetail}>详情</Button>
          </span>
        </footer>
      )}

      {mode === "update" && (
        <footer className="plugin-store-foot">
          <span className="plugin-store-gap">
            {card.upstream
              ? `${card.upstream.repo} · ${card.upstream.ref}`
              : card.source.detail ?? "没有上游跟踪信息"}
          </span>
          {card.source.state === "updateAvailable" ? (
            <Button variant="primary" size="sm" disabled={anyBusy} onClick={onUpdate}>
              {thisBusy ? "更新中…" : "更新"}
            </Button>
          ) : (
            <Button variant="ghost" size="sm" onClick={onDetail}>详情</Button>
          )}
        </footer>
      )}

      {mode === "credential" && (
        <footer className="plugin-store-foot">
          <span className="plugin-store-gap">{card.missingEnv.length} 个必需变量未设置</span>
          <Button variant="secondary" size="sm" onClick={onConfigure}>去设置</Button>
        </footer>
      )}
    </article>
  );
}

export function PluginCenter() {
  const { online, workspace, navigate, reconnect } = useStudio();
  const [plugins, setPlugins] = useState<InstalledPlugin[]>([]);
  const [store, setStore] = useState<PluginStoreEntry[]>([]);
  const [checks, setChecks] = useState<PluginCheckResult[]>([]);
  const [env, setEnv] = useState<Record<string, EnvVarStatus>>();
  const [storeError, setStoreError] = useState("");
  const [envError, setEnvError] = useState("");
  const [checkError, setCheckError] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [checking, setChecking] = useState(false);
  const [tab, setTab] = useState<TabID>("installed");
  const [query, setQuery] = useState("");
  const [busyId, setBusyId] = useState("");
  const [importing, setImporting] = useState(false);
  const [source, setSource] = useState("");
  const [removing, setRemoving] = useState<PluginCatalogCard>();
  const [installing, setInstalling] = useState<PluginCatalogCard>();
  const [detailId, setDetailId] = useState("");
  const epoch = useRef(0);

  async function loadBase() {
    if (!online) return;
    const visit = ++epoch.current;
    setLoading(true);
    setError("");
    try {
      const results = await Promise.allSettled([
        call("plugin.list", "", {}),
        call("plugin.store.list", "", {}),
        workspace ? call("env.vars.get", workspace, {}).then(value => value.values) : Promise.resolve(undefined),
      ] as const);
      if (visit !== epoch.current) return;
      const [pluginResult, storeResult, envResult] = results;
      if (pluginResult.status === "fulfilled") setPlugins(pluginResult.value);
      else setError(messageOf(pluginResult.reason));
      if (storeResult.status === "fulfilled") {
        setStore(storeResult.value);
        setStoreError("");
      } else {
        setStore([]);
        setStoreError(messageOf(storeResult.reason));
      }
      if (envResult.status === "fulfilled") {
        setEnv(envResult.value);
        setEnvError("");
      } else {
        setEnv(undefined);
        setEnvError(messageOf(envResult.reason));
      }
    } finally {
      if (visit === epoch.current) setLoading(false);
    }
  }

  async function refreshChecks() {
    if (!online) return;
    setChecking(true);
    setCheckError("");
    try {
      setChecks(await call("plugin.check", "", {}));
    } catch (reason) {
      setCheckError(messageOf(reason));
    } finally {
      setChecking(false);
    }
  }

  useEffect(() => {
    setPlugins([]);
    setStore([]);
    setChecks([]);
    setEnv(undefined);
    setStoreError("");
    setEnvError("");
    setCheckError("");
    setError("");
    if (!online) return;
    void loadBase().then(() => refreshChecks());
  }, [online, workspace]);

  const catalog = useMemo(
    () => buildPluginCatalog(plugins, store, checks, env),
    [plugins, store, checks, env],
  );
  const installed = catalog.filter(card => card.installed);
  const available = catalog.filter(card => !card.installed);
  const updates = installed
    .filter(card => card.upstream)
    .sort((left, right) => {
      const rank = (card: PluginCatalogCard) => card.source.state === "updateAvailable"
        ? 0
        : card.source.state === "sourceUnreachable"
          ? 1
          : card.source.state === "latest"
            ? 2
            : 3;
      return rank(left) - rank(right) || left.name.localeCompare(right.name);
    });
  const credentials = installed
    .filter(card => card.missingEnv.length > 0)
    .sort((left, right) => right.missingEnv.length - left.missingEnv.length || left.name.localeCompare(right.name));

  const filtered = (cards: PluginCatalogCard[]) => {
    const needle = query.trim().toLowerCase();
    if (!needle) return cards;
    return cards.filter(card => [
      card.id,
      card.name,
      card.description,
      card.platform,
      card.upstream?.repo,
      ...card.requiredEnv.map(item => item.key),
    ].some(value => value?.toLowerCase().includes(needle)));
  };

  const tabCards = tab === "installed"
    ? installed
    : tab === "available"
      ? available
      : tab === "updates"
        ? updates
        : credentials;
  const visible = filtered(tabCards);
  const detail = catalog.find(card => card.id === detailId);
  const installScan = installing ? scanMeta(installing.store?.scanStatus) : undefined;

  async function install() {
    if (!source.trim()) return;
    setBusyId("install");
    setError("");
    try {
      await call("plugin.install", "", { source: source.trim() });
      setImporting(false);
      setSource("");
      toast("插件已安装", "ok");
      await loadBase();
      await refreshChecks();
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setBusyId("");
    }
  }

  async function installFromStore(card: PluginCatalogCard) {
    setBusyId("install-store:" + card.id);
    setError("");
    try {
      await call("plugin.install", "", { storeId: card.id, confirm: true });
      setInstalling(undefined);
      toast("插件已安装", "ok");
      await loadBase();
      await refreshChecks();
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setBusyId("");
    }
  }

  async function toggle(card: PluginCatalogCard, enabled: boolean) {
    setBusyId("toggle:" + card.id);
    setError("");
    try {
      await call("plugin.enable", "", { pluginId: card.id, enabled });
      setPlugins(current => current.map(plugin =>
        plugin.id === card.id ? { ...plugin, enabled } : plugin));
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setBusyId("");
    }
  }

  async function remove(card: PluginCatalogCard) {
    setBusyId("remove:" + card.id);
    setError("");
    try {
      await call("plugin.remove", "", { pluginId: card.id });
      setPlugins(current => current.filter(plugin => plugin.id !== card.id));
      setChecks(current => current.filter(check => check.pluginId !== card.id));
      setRemoving(undefined);
      toast("插件已卸载", "ok");
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setBusyId("");
    }
  }

  async function update(card: PluginCatalogCard) {
    setBusyId("update:" + card.id);
    setError("");
    try {
      await call("plugin.update", "", { pluginId: card.id });
      toast("插件已更新", "ok");
      await loadBase();
      await refreshChecks();
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setBusyId("");
    }
  }

  function openCredentials() {
    navigate("settings", { settingsTab: "env" });
  }

  const tabs = [
    { id: "installed", label: "已安装", count: installed.length },
    { id: "available", label: "源插件", count: available.length },
    { id: "updates", label: "更新", count: updates.length },
    { id: "credentials", label: "凭据缺口", count: credentials.length },
  ];

  return (
    <div className="document-page plugin-center">
      <PageHeader title="插件" />
      <div className="document-page-body plugin-center-body">
        {!online ? (
          <EmptyState
            className="plugin-offline"
            icon={<Plug size={32} strokeWidth={1.75} />}
            title="引擎未连接"
            description="连接后可以查看已安装插件、检查更新和管理凭据。"
            action={<Button size="sm" onClick={reconnect}>重新连接</Button>}
          />
        ) : (
          <>
          {error && <p className="plugin-notice plugin-notice--error" role="alert">{error}</p>}

          <section className={"plugin-source-block" + (storeError ? " is-error" : "")} aria-label="插件源状态">
            <span className="plugin-source-mark" aria-hidden="true">
              <GitBranch size={16} strokeWidth={1.75} />
            </span>
            <div className="plugin-source-copy">
              <strong>{storeError ? "插件源不可用" : "插件源已连接"}</strong>
              <p>
                {storeError
                  ? storeProblem(storeError)
                  : `索引中有 ${store.length} 个插件；安装状态来自本机 registry，更新状态来自上游 commit。`}
              </p>
            </div>
            <Badge tone={storeError ? "err" : "ok"} title={storeError ? "sourceUnreachable" : "latest"}>
              {storeError ? "源不可达" : "源可用"}
            </Badge>
          </section>

          {(checkError || envError) && (
            <div className="plugin-notice-stack">
              {checkError && <p className="plugin-notice" role="status">更新检查失败：{checkError}</p>}
              {envError && <p className="plugin-notice" role="status">环境变量状态读取失败：{envError}</p>}
            </div>
          )}

          <div className="plugin-toolbar">
            <Input
              className="plugin-search"
              value={query}
              placeholder="搜索插件或凭据"
              icon={<Search size={15} strokeWidth={1.75} />}
              onChange={event => setQuery(event.target.value)}
            />
            <div className="plugin-toolbar-actions">
              <Button
                variant="ghost"
                size="sm"
                icon={<RefreshCw size={15} strokeWidth={1.75} />}
                disabled={loading || checking}
                onClick={() => void loadBase().then(() => refreshChecks())}
              >
                刷新
              </Button>
              <Button
                variant="secondary"
                size="sm"
                icon={<RefreshCw size={15} strokeWidth={1.75} />}
                disabled={checking}
                onClick={() => void refreshChecks()}
              >
                {checking ? "检查中…" : "检查更新"}
              </Button>
              <Button
                variant="secondary"
                size="sm"
                icon={<Upload size={15} strokeWidth={1.75} />}
                disabled={loading}
                onClick={() => setImporting(true)}
              >
                导入本地插件
              </Button>
            </div>
          </div>

          <Tabs
            items={tabs}
            value={tab}
            onChange={value => setTab(value as TabID)}
          />

          {loading && !catalog.length ? (
            <Skeleton lines={6} />
          ) : visible.length === 0 ? (
            <PluginEmpty
              tab={tab}
              query={query}
              storeError={storeError}
              envKnown={Boolean(env)}
              workspace={workspace}
              onImport={() => setImporting(true)}
              onClear={() => setQuery("")}
            />
          ) : (
            <div className="plugin-store-grid">
              {visible.map(card => (
                <CatalogCard
                  key={card.id}
                  card={card}
                  mode={cardMode(tab)}
                  checking={checking}
                  busyId={busyId}
                  onDetail={() => setDetailId(card.id)}
                  onToggle={enabled => void toggle(card, enabled)}
                  onRemove={() => setRemoving(card)}
                  onUpdate={() => void update(card)}
                  onInstall={() => {
                    setError("");
                    setInstalling(card);
                  }}
                  onConfigure={openCredentials}
                />
              ))}
            </div>
          )}
          </>
        )}
      </div>

      <Drawer
        open={importing}
        onClose={() => setImporting(false)}
        title="导入本地插件"
        width={480}
        footer={
          <>
            <Button variant="secondary" onClick={() => setImporting(false)}>取消</Button>
            <Button
              variant="primary"
              type="submit"
              form="plugin-import"
              disabledReason={!source.trim() ? "请选择插件包或目录" : undefined}
            >
              {busyId === "install" ? "..." : "导入"}
            </Button>
          </>
        }
      >
        <form
          id="plugin-import"
          className="form-stack"
          onSubmit={event => {
            event.preventDefault();
            void install();
          }}
        >
          <Field
            label="插件包或目录"
            hint="支持 .vilox-plugin 包或包含 vilox-plugin.json 的本地目录。这里不提供上传或公开商店。"
          >
            <Input
              value={source}
              onChange={event => setSource(event.target.value)}
              placeholder="/path/to/extension.vilox-plugin"
              autoFocus
            />
          </Field>
          {error && <p className="plugin-notice plugin-notice--error" role="alert">{error}</p>}
        </form>
      </Drawer>

      {detail && (
        <Drawer
          open
          onClose={() => setDetailId("")}
          title={detail.name}
          width={560}
        >
          <div className="plugin-detail">
            <p className="plugin-detail-description">{detail.description || "未提供说明"}</p>
            {detail.problem && <p className="plugin-notice plugin-notice--error" role="alert">{detail.problem}</p>}

            <dl className="plugin-detail-meta">
              <div><dt>版本</dt><dd>{detail.version}</dd></div>
              <div><dt>来源状态</dt><dd><Badge tone={sourceTone(detail.source.state)}>{detail.source.label}</Badge></dd></div>
              {detail.platform && <div><dt>平台</dt><dd>{detail.platform}</dd></div>}
              {detail.upstream && (
                <div>
                  <dt>上游</dt>
                  <dd><code>{detail.upstream.repo}/{detail.upstream.path}</code> · {detail.upstream.ref}</dd>
                </div>
              )}
              {detail.store?.commit && <div><dt>源 commit</dt><dd><code>{detail.store.commit}</code></dd></div>}
              {scanMeta(detail.store?.scanStatus) && (
                <div>
                  <dt>扫描</dt>
                  <dd><Badge tone={scanMeta(detail.store?.scanStatus)!.tone}>{scanMeta(detail.store?.scanStatus)!.label}</Badge></dd>
                </div>
              )}
            </dl>

            <section className="plugin-detail-section">
              <h3>凭据</h3>
              <p className="plugin-store-muted">在工作区设置里配置环境变量；同一变量会被所有声明它的插件共用。</p>
              <div className="plugin-store-env plugin-store-env--detail">
                <KeyRound size={14} strokeWidth={1.75} aria-hidden="true" />
                <EnvRequirements card={detail} />
              </div>
            </section>

            {detail.operations.length > 0 && (
              <section className="plugin-detail-section">
                <h3>操作</h3>
                <ul className="plugin-detail-list">
                  {detail.operations.map(operation => (
                    <li key={operation.id}>
                      <code>{operation.id}</code>
                      <span>{operation.name}</span>
                      <Badge tone="muted">{operation.effect}</Badge>
                    </li>
                  ))}
                </ul>
              </section>
            )}

            {detail.sources.length > 0 && (
              <section className="plugin-detail-section">
                <h3>数据来源</h3>
                <SourceList sources={detail.sources} />
              </section>
            )}

            {detail.plugin && detail.settings.length > 0 && (
              <section className="plugin-detail-section">
                <h3>插件私有设置</h3>
                <PluginConfig plugin={detail.plugin} />
              </section>
            )}

            {detail.storeOnly && (
              <p className="plugin-detail-note">
                未安装时可在源插件卡片上直接安装；安装后凭据声明会从清单读取，
                并在凭据缺口中提示需要配置的环境变量。
              </p>
            )}
          </div>
        </Drawer>
      )}

      <Dialog
        open={Boolean(installing)}
        onClose={() => {
          if (!busyId) setInstalling(undefined);
        }}
        title={installing ? `安装 ${installing.name}` : "安装插件"}
        footer={
          <>
            <Button
              variant="secondary"
              disabled={busyId !== ""}
              onClick={() => setInstalling(undefined)}
            >
              取消
            </Button>
            <Button
              variant="primary"
              disabled={busyId !== "" || installing?.store?.scanStatus === "failed"}
              onClick={() => installing && void installFromStore(installing)}
            >
              {busyId === "install-store:" + installing?.id ? "安装中…" : "安装"}
            </Button>
          </>
        }
      >
        {installing && (
          <div className="plugin-detail">
            <dl className="plugin-detail-meta">
              <div><dt>插件</dt><dd>{installing.name}</dd></div>
              <div><dt>版本</dt><dd>{installing.version}</dd></div>
              <div>
                <dt>扫描</dt>
                <dd>
                  {installScan
                    ? <Badge tone={installScan.tone}>{installScan.label}</Badge>
                    : <Badge tone="muted">未提供</Badge>}
                </dd>
              </div>
            </dl>
            {installing.store?.scanStatus === "warnings" && (
              <p className="plugin-detail-note">
                <Badge tone="warn">扫描存在警告</Badge>{" "}
                安装前请确认插件声明的操作和数据来源。
              </p>
            )}
            <p className="plugin-detail-note">
              安装后需要在凭据页配置所需环境变量；凭据声明会在安装后从清单读取。
            </p>
            {error && <p className="plugin-notice plugin-notice--error" role="alert">{error}</p>}
          </div>
        )}
      </Dialog>

      <Dialog
        open={Boolean(removing)}
        onClose={() => setRemoving(undefined)}
        title="卸载插件"
        footer={
          <>
            <Button variant="secondary" onClick={() => setRemoving(undefined)}>取消</Button>
            <Button
              variant="danger"
              disabled={busyId !== ""}
              onClick={() => removing && void remove(removing)}
            >
              {busyId === "remove:" + removing?.id ? "..." : "卸载"}
            </Button>
          </>
        }
      >
        <p>卸载“{removing?.name}”？工作区里的用例、Mock 和运行记录会保留。</p>
      </Dialog>
    </div>
  );
}

function PluginEmpty({
  tab,
  query,
  storeError,
  envKnown,
  workspace,
  onImport,
  onClear,
}: {
  tab: TabID;
  query: string;
  storeError: string;
  envKnown: boolean;
  workspace: string;
  onImport: () => void;
  onClear: () => void;
}) {
  if (query.trim()) {
    return (
      <EmptyState
        title="没有匹配的插件"
        description="换个关键词，或清空搜索。"
        action={<Button variant="secondary" onClick={onClear}>清空搜索</Button>}
      />
    );
  }
  if (tab === "installed") {
    return (
      <EmptyState
        icon={<Plug size={32} strokeWidth={1.75} />}
        title="还没有安装插件"
        description="从源里发布后安装，或先用本地包导入一个能力包。"
        action={<Button variant="secondary" onClick={onImport}>导入本地插件</Button>}
      />
    );
  }
  if (tab === "available") {
    return (
      <EmptyState
        icon={<GitBranch size={32} strokeWidth={1.75} />}
        title={storeError ? "插件源不可用" : "源里还没有可安装的插件"}
        description={storeError ? storeProblem(storeError) : "源索引为空，或这里的插件都已经安装。"}
      />
    );
  }
  if (tab === "updates") {
    return (
      <EmptyState
        title="没有上游跟踪的插件"
        description="从源安装或声明 upstream 后，才会在这里显示最新、可更新和源不可达状态。"
      />
    );
  }
  if (!workspace) {
    return <EmptyState title="先选择工作区" description="凭据来自工作区环境变量；选择工作区后才能检查缺口。" />;
  }
  if (!envKnown) {
    return <EmptyState title="环境变量状态未读取" description="刷新页面或检查 Engine 后重试；这里不会把未知状态当成已设置。" />;
  }
  return <EmptyState title="没有凭据缺口" description="已安装插件声明的必需环境变量都已设置。" />;
}
