import { useEffect, useState } from "react";
import { Boxes, ChevronRight, Database, FileCode, MoreHorizontal, Plug, Upload } from "lucide-react";
import { call } from "../bridge";
import { useStudio } from "../StudioContext";
import { contextKindLabel, type PluginSource, type PluginView } from "../studio-state";
import { PathPicker } from "../native-picker";
import { PluginConfig } from "./settings/PluginConfig";
import {
  Badge,
  Banner,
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
  toast,
} from "../ui";
import "../styles/settings.css";

function sourceIcon(kind: string) {
  if (kind === "knowledge") return Database;
  if (kind === "code") return FileCode;
  return Boxes;
}

function SourceList({ sources }: { sources: PluginSource[] }) {
  return (
    <ul className="plugin-capabilities">
      {sources.map(source => {
        const Icon = sourceIcon(source.kind);
        return (
          <li key={source.id}>
            <Icon size={14} strokeWidth={1.75} aria-hidden="true" />
            <span>{source.name || source.id}</span>
            <Badge tone="muted">{contextKindLabel(source.kind)}</Badge>
            {source.repository && <code>{source.repository}</code>}
          </li>
        );
      })}
    </ul>
  );
}

export function PluginCenter() {
  const { online } = useStudio();
  const [plugins, setPlugins] = useState<PluginView[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [importing, setImporting] = useState(false);
  const [source, setSource] = useState("");
  const [busy, setBusy] = useState(false);
  const [removing, setRemoving] = useState<PluginView>();
  const [pluginDetailId, setPluginDetailId] = useState("");
  const detailPlugin = plugins.find(plugin => plugin.id === pluginDetailId);

  async function refresh() {
    if (!online) return;
    setLoading(true);
    setError("");
    try {
      setPlugins(await call("plugin.list", "", {}) as unknown as PluginView[]);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    setPlugins([]);
    setError("");
    if (online) void refresh();
  }, [online]);

  async function install() {
    if (!source.trim()) return;
    setBusy(true);
    setError("");
    try {
      await call("plugin.install", "", { source: source.trim() });
      await refresh();
      setImporting(false);
      setSource("");
      toast("插件已安装", "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setBusy(false);
    }
  }

  async function setEnabled(plugin: PluginView, enabled: boolean) {
    setBusy(true);
    setError("");
    try {
      await call("plugin.enable", "", { pluginId: plugin.id, enabled });
      setPlugins(current => current.map(item => item.id === plugin.id ? { ...item, enabled } : item));
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setBusy(false);
    }
  }

  async function remove(plugin: PluginView) {
    setBusy(true);
    setError("");
    try {
      await call("plugin.remove", "", { pluginId: plugin.id });
      setPlugins(current => current.filter(item => item.id !== plugin.id));
      setRemoving(undefined);
      toast("插件已卸载", "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="plugin-page">
      <PageHeader
        title="插件"
        description="安装平台工具、数据来源和业务动作。"
        actions={
          <Button
            variant="primary"
            icon={<Upload size={16} strokeWidth={1.75} />}
            disabled={!online || busy}
            onClick={() => setImporting(true)}
          >
            导入插件
          </Button>
        }
      />

      {!online ? (
        <p className="plugins-offline">连接引擎后可以查看和管理插件。</p>
      ) : (
        <>
          {error && <Banner tone="err">{error}</Banner>}
          {loading && !plugins.length && <Skeleton lines={5} />}
          {!loading && !plugins.length && (
            <EmptyState
              icon={<Plug size={32} strokeWidth={1.75} />}
              title="尚未安装插件"
              description="导入插件后，数据来源和业务动作会出现在这里。"
              action={<Button variant="secondary" onClick={() => setImporting(true)}>导入插件</Button>}
            />
          )}
          <div className="plugin-cards">
            {plugins.map(plugin => (
              <article className="plugin-card" key={plugin.id}>
                <button
                  type="button"
                  className="ui-list-row plugin-card-head plugin-card-open"
                  aria-label={`查看 ${plugin.name} 详情`}
                  style={{
                    width: "100%",
                    padding: 0,
                    border: 0,
                    background: "transparent",
                    color: "var(--text)",
                    textAlign: "left",
                    cursor: "pointer",
                  }}
                  onClick={() => setPluginDetailId(plugin.id)}
                >
                  <span className="plugin-card-name">
                    <span className="plugin-card-icon"><Boxes size={16} strokeWidth={1.75} /></span>
                    <span
                      className="plugin-card-copy"
                      style={{ display: "grid", flex: 1, gap: "var(--s1)", minWidth: 0 }}
                    >
                      <span
                        className="plugin-card-title"
                        style={{ display: "flex", alignItems: "center", flexWrap: "wrap", gap: "var(--s2)", minWidth: 0 }}
                      >
                        <h2>{plugin.name}</h2>
                        <Badge tone="muted">{plugin.version}</Badge>
                        {plugin.problem && <Badge tone="err">不可用</Badge>}
                      </span>
                      {plugin.description && (
                        <span
                          className="plugin-card-description"
                          style={{
                            display: "-webkit-box",
                            overflow: "hidden",
                            WebkitBoxOrient: "vertical",
                            WebkitLineClamp: 2,
                          }}
                        >
                          {plugin.description}
                        </span>
                      )}
                    </span>
                  </span>
                  <ChevronRight size={16} strokeWidth={1.75} color="var(--text-weak)" aria-hidden="true" />
                </button>
                {plugin.problem && <Banner tone="err">{plugin.problem}</Banner>}
                <PluginConfig plugin={plugin} />
                <footer
                  className="plugin-card-actions"
                  style={{
                    justifyContent: "flex-end",
                    paddingTop: "var(--s2)",
                    borderTop: "var(--border-width) solid var(--border)",
                  }}
                >
                  <Switch
                    checked={plugin.enabled}
                    disabled={busy}
                    ariaLabel={(plugin.enabled ? "停用 " : "启用 ") + plugin.name}
                    onChange={checked => void setEnabled(plugin, checked)}
                  />
                  <Menu
                    ariaLabel={plugin.name + "更多操作"}
                    trigger={<MoreHorizontal size={16} strokeWidth={1.75} />}
                    items={[
                      {
                        label: "查看详情",
                        onSelect: () => setPluginDetailId(plugin.id),
                      },
                      {
                        label: plugin.enabled ? "停用" : "启用",
                        onSelect: () => void setEnabled(plugin, !plugin.enabled),
                        disabledReason: busy ? "正在更新插件" : undefined,
                      },
                      {
                        label: "卸载",
                        danger: true,
                        onSelect: () => setRemoving(plugin),
                        disabledReason: busy ? "正在更新插件" : undefined,
                      },
                    ]}
                  />
                </footer>
              </article>
            ))}
          </div>
        </>
      )}

      <Drawer
        open={importing}
        onClose={() => setImporting(false)}
        title="导入插件"
        width={480}
        footer={
          <>
            <Button variant="secondary" onClick={() => setImporting(false)}>取消</Button>
            <Button
              variant="primary"
              type="submit"
              form="plugin-import"
              disabledReason={!source.trim() ? "请选择插件包" : undefined}
            >
              {busy ? "..." : "导入"}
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
          <Field label="插件包或目录" hint="支持 .vilox-plugin 文件或包含 vilox-plugin.json 的目录。">
            <Input
              value={source}
              onChange={event => setSource(event.target.value)}
              placeholder="/path/to/extension.vilox-plugin"
              autoFocus
            />
          </Field>
          <PathPicker
            mode="plugin"
            scope="plugin-import"
            enabled={!busy}
            onPick={paths => setSource(paths[0] ?? "")}
          >
            <Button variant="secondary" type="button">选择文件</Button>
          </PathPicker>
          {error && <Banner tone="err">{error}</Banner>}
        </form>
      </Drawer>

      {detailPlugin && (
        <Drawer
          open
          onClose={() => setPluginDetailId("")}
          title={detailPlugin.name}
          width={560}
        >
          {detailPlugin.problem && <Banner tone="err">{detailPlugin.problem}</Banner>}
          {detailPlugin.description && <p className="plugin-card-description">{detailPlugin.description}</p>}
          <dl className="plugin-capability-groups">
            <div>
              <dt>来源</dt>
              <dd>
                {detailPlugin.sources?.length
                  ? <SourceList sources={detailPlugin.sources} />
                  : <span className="plugin-none">未声明</span>}
              </dd>
            </div>
            <div>
              <dt>环境</dt>
              <dd>
                {detailPlugin.environment ? (
                  <span className="plugin-options">
                    {detailPlugin.environment.options.map(option => <Badge tone="muted" key={option}>{option}</Badge>)}
                  </span>
                ) : <span className="plugin-none">未声明</span>}
              </dd>
            </div>
            <div>
              <dt>迁移</dt>
              <dd>
                {detailPlugin.migrations?.length
                  ? <span className="plugin-options">{detailPlugin.migrations.map(item => <Badge tone="muted" key={item.id}>{item.name}</Badge>)}</span>
                  : <span className="plugin-none">无</span>}
              </dd>
            </div>
            <div>
              <dt>动作</dt>
              <dd>
                {detailPlugin.actions?.length
                  ? <span className="plugin-options">{detailPlugin.actions.map(item => <Badge tone="muted" key={item.id}>{item.name}</Badge>)}</span>
                  : <span className="plugin-none">无</span>}
              </dd>
            </div>
          </dl>
        </Drawer>
      )}

      <Dialog
        open={Boolean(removing)}
        onClose={() => setRemoving(undefined)}
        title="卸载插件"
        footer={
          <>
            <Button variant="secondary" onClick={() => setRemoving(undefined)}>取消</Button>
            <Button
              variant="danger"
              disabled={busy}
              onClick={() => removing && void remove(removing)}
            >
              {busy ? "..." : "卸载"}
            </Button>
          </>
        }
      >
        <p>卸载“{removing?.name}”？工作区里的用例、Mock 和运行记录会保留。</p>
      </Dialog>
    </div>
  );
}
