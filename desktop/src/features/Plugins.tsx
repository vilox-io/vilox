import { useEffect, useRef, useState } from "react";
import {
  Boxes,
  MoreHorizontal,
  Plug,
  RefreshCw,
  Terminal,
  Upload,
} from "lucide-react";
import { call } from "../bridge";
import type {
  CaseDraftBase,
  InstalledPlugin as Plugin,
  TestingPluginTemplate as Template,
  TestingPluginAsset as Asset,
  MethodParams,
} from "../generated/protocol";
import { PathPicker } from "../native-picker";
import { useStudio } from "../StudioContext";
import { AppSDKTools } from "./AppSDKTools";
import {
  Badge,
  Banner,
  Button,
  Drawer,
  EmptyState,
  Field,
  Menu,
  PageHeader,
  Skeleton,
  Tabs,
  toast,
} from "../ui";
import "../styles/settings.css";

type ManageMethod = "plugin.install" | "plugin.enable" | "plugin.remove";
type ManageRequest = {
  [M in ManageMethod]: [method: M, params: MethodParams<M>];
}[ManageMethod];

export function PluginCenter({
  workspace,
  online,
  created,
}: {
  workspace: string;
  online: boolean;
  created: (reference: CaseDraftBase) => void;
}) {
  const studio = useStudio();
  const [plugins, setPlugins] = useState<Plugin[]>([]);
  const [loading, setLoading] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [source, setSource] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [tab, setTab] = useState("plugins");
  const [importing, setImporting] = useState(false);
  const [detail, setDetail] = useState<Plugin>();
  const [sdkDeviceId, setSdkDeviceId] = useState("");
  const [asset, setAsset] = useState<{
    plugin: string;
    version: string;
    item: Asset;
    content?: string;
    error?: string;
  }>();
  const operation = useRef(0);
  const [target, setTarget] = useState("");
  const owner = useRef({ workspace, online, visit: 0 });
  owner.current.workspace = workspace;
  owner.current.online = online;
  async function refresh() {
    const visit = ++owner.current.visit;
    setLoading(true);
    setLoaded(false);
    setError("");
    setNotice("");
    try {
      const value = await call("plugin.list", "", {});
      if (!owner.current.online || visit !== owner.current.visit) return false;
      setPlugins(value);
      setLoaded(true);
      return true;
    } catch (e) {
      if (visit === owner.current.visit && owner.current.online) {
        setPlugins([]);
        setError(e instanceof Error ? e.message : String(e));
      }
      return false;
    } finally {
      if (visit === owner.current.visit) setLoading(false);
    }
  }
  useEffect(() => {
    operation.current++;
    setBusy(false);
    setLoading(false);
    setLoaded(false);
    setAsset(undefined);
    setError("");
    setNotice("");
    if (online) void refresh();
    return () => {
      owner.current.visit++;
      operation.current++;
    };
  }, [online, workspace]);
  const sdkDevices = studio.devices.filter((device) => {
    const hold = studio.manualHolds.find(
      (item) =>
        item.workspaceId === workspace &&
        item.deviceId === device.deviceId &&
        item.holdId === device.holdId &&
        item.ownerKind === "manual" &&
        item.state === "active",
    );
    return !!hold && device.holdId === hold.holdId;
  });
  const sdkIds = sdkDevices.map((device) => device.deviceId).join(",");
  useEffect(() => {
    if (!sdkDevices.some((device) => device.deviceId === sdkDeviceId))
      setSdkDeviceId(sdkDevices[0]?.deviceId ?? "");
  }, [workspace, sdkIds]);
  async function manage(...request: ManageRequest) {
    const visit = ++operation.current;
    setAsset(undefined);
    setBusy(true);
    setError("");
    setNotice("");
    try {
      switch (request[0]) {
        case "plugin.install":
          await call(request[0], "", request[1]);
          break;
        case "plugin.enable":
          await call(request[0], "", request[1]);
          break;
        case "plugin.remove":
          await call(request[0], "", request[1]);
          break;
      }
      if (visit !== operation.current || !owner.current.online) return;
      const refreshed = await refresh();
      if (refreshed && visit === operation.current) {
        setNotice("扩展包状态已更新；项目中的用例、Mock 和报告保留。");
        toast("扩展包状态已更新", "ok");
      }
    } catch (e) {
      if (visit === operation.current)
        setError(e instanceof Error ? e.message : String(e));
    } finally {
      if (visit === operation.current) setBusy(false);
    }
  }
  async function create(p: Plugin, t: Template) {
    const visit = ++operation.current;
    const selected = workspace;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const result = await call("plugin.createCase", selected, {
        id: p.id,
        version: p.version,
        template: t.id,
      });
      if (
        visit !== operation.current ||
        owner.current.workspace !== selected ||
        !owner.current.online
      )
        return;
      if (!result.caseId || !Number.isSafeInteger(result.revision))
        throw new Error("创建结果缺少用例身份。");
      created(result);
    } catch (e) {
      if (visit === operation.current && owner.current.workspace === selected)
        setError(e instanceof Error ? e.message : String(e));
    } finally {
      if (visit === operation.current) setBusy(false);
    }
  }
  async function preview(p: Plugin, item: Asset) {
    const visit = ++operation.current;
    const selected = workspace;
    setBusy(true);
    setError("");
    setNotice("");
    setAsset({ plugin: p.id, version: p.version, item });
    setTarget("fixtures/" + p.id + "/" + item.path.split("/").at(-1));
    try {
      const result = await call("plugin.readAsset", "", {
        id: p.id,
        version: p.version,
        asset: item.id,
      });
      if (
        visit !== operation.current ||
        owner.current.workspace !== selected ||
        !owner.current.online
      )
        return;
      if (typeof result.content !== "string") throw new Error("资源内容无效。");
      setAsset({
        plugin: p.id,
        version: p.version,
        item,
        content: result.content,
      });
    } catch (e) {
      if (
        visit === operation.current &&
        owner.current.workspace === selected &&
        owner.current.online
      )
        setAsset({
          plugin: p.id,
          version: p.version,
          item,
          error: e instanceof Error ? e.message : String(e),
        });
    } finally {
      if (visit === operation.current) setBusy(false);
    }
  }
  async function copyAsset(edited: boolean) {
    if (!asset) return;
    const visit = ++operation.current;
    const selected = workspace;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const result = await call("plugin.copyAsset", selected, {
        id: asset.plugin,
        version: asset.version,
        asset: asset.item.id,
        target,
        ...(edited ? { content: asset.content } : {}),
      });
      if (
        visit === operation.current &&
        owner.current.workspace === selected &&
        owner.current.online
      )
        toast("已创建项目资产：" + result.path, "ok");
    } catch (e) {
      if (visit === operation.current && owner.current.workspace === selected)
        setError(e instanceof Error ? e.message : String(e));
    } finally {
      if (visit === operation.current) setBusy(false);
    }
  }
  function openDetail(plugin: Plugin) {
    setAsset(undefined);
    setDetail(plugin);
  }
  const groups = new Map<
    string,
    { name: string; familyId?: string; packages: Plugin[] }
  >();
  for (const plugin of plugins) {
    const key = plugin.family
      ? "family:" + plugin.family.id
      : "package:" + plugin.id;
    const group = groups.get(key);
    if (group) group.packages.push(plugin);
    else
      groups.set(key, {
        name: plugin.family ? plugin.family.name : plugin.name,
        familyId: plugin.family?.id,
        packages: [plugin],
      });
  }
  const unavailable = !online || busy || loading;
  const bridgeCount = plugins.reduce(
    (count, plugin) => count + (plugin.deviceBridges?.length ?? 0),
    0,
  );
  const sdkDevice = sdkDevices.find(
    (device) => device.deviceId === sdkDeviceId,
  );
  const sdkHold = sdkDevice
    ? (studio.manualHolds.find(
        (item) =>
          item.workspaceId === workspace &&
          item.deviceId === sdkDevice.deviceId &&
          item.holdId === sdkDevice.holdId &&
          item.ownerKind === "manual" &&
          item.state === "active",
      ) ?? null)
    : null;
  return (
    <div className="plugin-page">
      <PageHeader
        title="插件"
        description="管理平台工具、业务解码与 App SDK 桥。"
        actions={
          <>
            <Button
              variant="ghost"
              className="icon-button"
              aria-label="刷新插件"
              title="刷新插件"
              icon={<RefreshCw size={16} strokeWidth={1.75} />}
              disabled={!online || loading || busy}
              onClick={() => void refresh()}
            />
            <Button
              variant="primary"
              icon={<Upload size={16} strokeWidth={1.75} />}
              onClick={() => setImporting(true)}
            >
              导入插件
            </Button>
          </>
        }
      />
      <div className="plugin-tabs-row">
        <Tabs
          items={[
            { id: "plugins", label: "插件", count: plugins.length },
            { id: "sdk", label: "App SDK", count: bridgeCount },
          ]}
          value={tab}
          onChange={setTab}
        />
        <Badge tone={online ? "muted" : "warn"}>
          {online ? `${plugins.length} 个已安装` : "离线"}
        </Badge>
      </div>
      {tab === "plugins" && (
        <div className="plugin-tab-body">
          {!online && <Banner tone="warn">引擎未连接，插件暂不可用。</Banner>}
          {online && loading && <Skeleton lines={5} />}
          {online && busy && <Banner tone="info">正在更新插件。</Banner>}
          {error && <Banner tone="err">{error}</Banner>}
          {notice && <Banner tone="info">{notice}</Banner>}
          {online && loaded && !plugins.length && (
            <EmptyState
              icon={<Plug size={32} strokeWidth={1.75} />}
              title="尚未安装插件"
              description="导入平台工具、业务解码或测试资产包。"
              action={
                <Button variant="secondary" onClick={() => setImporting(true)}>
                  导入插件
                </Button>
              }
            />
          )}
          {Array.from(groups, ([key, group]) => (
            <section className="plugin-group" key={key} aria-label={group.name}>
              <div className="plugin-group-head">
                <div>
                  <h3>{group.name}</h3>
                  {group.familyId && (
                    <p>
                      扩展入口 <code>{group.familyId}</code>
                    </p>
                  )}
                </div>
                <span className="settings-note">
                  {group.packages.length} 个能力包
                </span>
              </div>
              <div className="plugin-list">
                {group.packages.map((p) => {
                  const switchReason =
                    busy || loading
                      ? "正在更新插件"
                      : !online
                        ? "引擎未连接"
                        : p.problem
                          ? "插件不可用"
                          : undefined;
                  const Icon = p.kind === "cli" ? Terminal : Boxes;
                  return (
                    <article
                      className="plugin-row"
                      key={p.id + ":" + p.version}
                    >
                      <span className="plugin-row-icon" aria-hidden="true">
                        <Icon size={16} strokeWidth={1.75} />
                      </span>
                      <div className="plugin-row-copy">
                        <div className="plugin-row-title">
                          <button
                            type="button"
                            className="plugin-row-name"
                            onClick={() => openDetail(p)}
                          >
                            {p.name}
                          </button>
                          <Badge tone="muted">{p.version}</Badge>
                          {p.problem && <Badge tone="err">不可用</Badge>}
                        </div>
                        <p title={p.description}>{p.description}</p>
                      </div>
                      <button
                        type="button"
                        role="switch"
                        aria-checked={p.enabled}
                        aria-label={(p.enabled ? "停用 " : "启用 ") + p.name}
                        title={
                          switchReason ?? (p.enabled ? "已启用" : "已停用")
                        }
                        className={
                          "plugin-switch" + (p.enabled ? " is-on" : "")
                        }
                        disabled={Boolean(switchReason)}
                        onClick={() =>
                          void manage("plugin.enable", {
                            id: p.id,
                            enabled: !p.enabled,
                          })
                        }
                      >
                        <span aria-hidden="true" />
                      </button>
                      <div className="plugin-menu">
                        <Menu
                          ariaLabel={p.name + "更多操作"}
                          trigger={
                            <MoreHorizontal size={16} strokeWidth={1.75} />
                          }
                          items={[
                            {
                              label: "查看详情",
                              onSelect: () => openDetail(p),
                            },
                            {
                              label: p.enabled ? "停用" : "启用",
                              onSelect: () =>
                                void manage("plugin.enable", {
                                  id: p.id,
                                  enabled: !p.enabled,
                                }),
                              disabledReason: switchReason,
                            },
                            {
                              label: "移除",
                              onSelect: () =>
                                void manage("plugin.remove", { id: p.id }),
                              danger: true,
                              disabledReason:
                                !online || busy || loading
                                  ? "正在更新插件"
                                  : undefined,
                            },
                          ]}
                        />
                      </div>
                    </article>
                  );
                })}
              </div>
            </section>
          ))}
        </div>
      )}
      {tab === "sdk" && (
        <div className="plugin-sdk-tab">
          {!online && (
            <Banner tone="warn">引擎未连接，App SDK 工具暂不可用。</Banner>
          )}
          {sdkDevices.length === 0 ? (
            <EmptyState
              icon={<Plug size={32} strokeWidth={1.75} />}
              title="没有正在手工控制的设备"
              description="先在设备页开启手工控制，再回到这里使用 App SDK 桥。"
              action={
                <Button
                  variant="secondary"
                  onClick={() => studio.setPage("devices")}
                >
                  前往设备
                </Button>
              }
            />
          ) : (
            <>
              {sdkDevices.length > 1 && (
                <Field label="设备" hint="只列出已开启手工控制的设备。">
                  <select
                    value={sdkDeviceId}
                    onChange={(event) => setSdkDeviceId(event.target.value)}
                  >
                    {sdkDevices.map((device) => (
                      <option key={device.deviceId} value={device.deviceId}>
                        {device.alias || device.model || device.deviceId}
                      </option>
                    ))}
                  </select>
                </Field>
              )}
              {sdkDevice && sdkHold && (
                <AppSDKTools
                  key={[workspace, sdkDevice.deviceId, sdkHold.holdId].join(
                    ":",
                  )}
                  embedded
                  workspace={workspace}
                  device={sdkDevice}
                  hold={sdkHold}
                  online={online}
                  ready={
                    !sdkDevice.activeInputId &&
                    sdkDevice.control?.status === "connected"
                  }
                  observedApp=""
                  perform={studio.perform}
                />
              )}
              <p className="settings-note">
                录制中的 SDK 调用仍在设备检查器内完成。
              </p>
            </>
          )}
        </div>
      )}
      <Drawer
        open={importing}
        onClose={() => setImporting(false)}
        title="导入插件"
        width={480}
        footer={
          <>
            <Button variant="secondary" onClick={() => setImporting(false)}>
              取消
            </Button>
            <Button
              variant="primary"
              type="submit"
              form="plugin-import"
              disabledReason={
                !online
                  ? "引擎未连接"
                  : !source.trim()
                    ? "请选择插件包"
                    : undefined
              }
            >
              导入
            </Button>
          </>
        }
      >
        <form
          id="plugin-import"
          className="plugin-import-drawer"
          onSubmit={(e) => {
            e.preventDefault();
            void manage("plugin.install", { source: source.trim() });
          }}
        >
          <Field label="插件包或目录" hint="同一 ID 的新版本会更新现有插件。">
            <input
              autoFocus
              value={source}
              onChange={(e) => setSource(e.target.value)}
              required
              disabled={unavailable}
              placeholder="/path/to/extension.vilox-plugin"
            />
          </Field>
          <div className="plugin-picker">
            <PathPicker
              mode="plugin"
              scope="installed-plugins"
              enabled={!unavailable}
              onPick={(paths) => setSource(paths[0])}
            >
              选择文件
            </PathPicker>
          </div>
          <p className="settings-note">支持 .vilox-plugin 文件或目录。</p>
        </form>
      </Drawer>
      {detail && (
        <Drawer
          open
          onClose={() => {
            setDetail(undefined);
            setAsset(undefined);
          }}
          title={detail.name}
          width={560}
          footer={
            <Button
              variant="secondary"
              onClick={() => {
                setDetail(undefined);
                setAsset(undefined);
              }}
            >
              关闭
            </Button>
          }
        >
          <div className="plugin-detail">
            <div className="plugin-detail-hero">
              <span className="plugin-row-icon" aria-hidden="true">
                {detail.kind === "cli" ? (
                  <Terminal size={16} strokeWidth={1.75} />
                ) : (
                  <Boxes size={16} strokeWidth={1.75} />
                )}
              </span>
              <div>
                <p>{detail.description}</p>
                <div className="plugin-detail-badges">
                  <Badge tone="muted">{detail.version}</Badge>
                  <Badge tone={detail.kind === "cli" ? "info" : "muted"}>
                    {detail.kind === "cli" ? "CLI" : "测试资产"}
                  </Badge>
                  <Badge
                    tone={
                      detail.problem ? "err" : detail.enabled ? "ok" : "muted"
                    }
                  >
                    {detail.problem
                      ? "不可用"
                      : detail.enabled
                        ? "已启用"
                        : "已停用"}
                  </Badge>
                </div>
              </div>
            </div>
            {detail.problem && <Banner tone="err">{detail.problem}</Banner>}
            <section className="settings-section">
              <h3>信息</h3>
              <dl className="settings-definition">
                <div>
                  <dt>包 ID</dt>
                  <dd>
                    <code>{detail.id}</code>
                  </dd>
                </div>
                <div>
                  <dt>安装目录</dt>
                  <dd>
                    <code>{detail.directory}</code>
                  </dd>
                </div>
                {detail.kind === "cli" && (
                  <>
                    <div>
                      <dt>CLI 入口</dt>
                      <dd>
                        <code>vilox {detail.command}</code>
                      </dd>
                    </div>
                    <div>
                      <dt>可执行文件</dt>
                      <dd>
                        <code>{detail.entrypoint}</code>
                      </dd>
                    </div>
                    {detail.runtime && (
                      <div>
                        <dt>运行环境</dt>
                        <dd>
                          <code>{detail.runtime}</code>
                        </dd>
                      </div>
                    )}
                  </>
                )}
                {detail.kind === "testing" && (
                  <>
                    <div>
                      <dt>用例模板</dt>
                      <dd>{detail.templates?.length ?? 0}</dd>
                    </div>
                    <div>
                      <dt>业务资产</dt>
                      <dd>{detail.assets?.length ?? 0}</dd>
                    </div>
                  </>
                )}
              </dl>
            </section>
            {detail.kind === "cli" && !!detail.commands?.length && (
              <section className="settings-section">
                <h3>CLI 命令</h3>
                <ul className="settings-detail-list">
                  {detail.commands.map((command) => (
                    <li key={command.name}>
                      <code>
                        vilox {detail.command} {command.name}
                      </code>
                      <span>{command.description}</span>
                    </li>
                  ))}
                </ul>
              </section>
            )}
            {detail.kind === "cli" && !!detail.decoders?.length && (
              <section className="settings-section">
                <h3>业务解码器</h3>
                {detail.decoders.map((decoder) => (
                  <article className="settings-detail-item" key={decoder.id}>
                    <h4>{decoder.id}</h4>
                    <dl className="settings-definition">
                      <div>
                        <dt>命令</dt>
                        <dd>
                          <code>{decoder.command}</code>
                        </dd>
                      </div>
                      <div>
                        <dt>协议</dt>
                        <dd>
                          <code>{decoder.schemaPath}</code>
                        </dd>
                      </div>
                      {decoder.contextSchema && (
                        <div>
                          <dt>上下文协议</dt>
                          <dd>
                            <code>{decoder.contextSchema}</code>
                          </dd>
                        </div>
                      )}
                      {decoder.streamCommand && (
                        <div>
                          <dt>流式命令</dt>
                          <dd>
                            <code>{decoder.streamCommand}</code>
                          </dd>
                        </div>
                      )}
                    </dl>
                  </article>
                ))}
              </section>
            )}
            {detail.kind === "cli" && !!detail.deviceBridges?.length && (
              <section className="settings-section">
                <div className="settings-section-head">
                  <div>
                    <h3>App SDK 桥</h3>
                    <p className="settings-note">
                      供已接入对应 SDK 的 App 显式连接。
                    </p>
                  </div>
                  <Button
                    variant="secondary"
                    size="sm"
                    onClick={() => {
                      studio.setPage("inspect");
                    }}
                  >
                    在检查器中打开
                  </Button>
                </div>
                {detail.deviceBridges.map((bridge) => (
                  <article className="settings-detail-item" key={bridge.id}>
                    <h4>{bridge.id}</h4>
                    <dl className="settings-definition">
                      <div>
                        <dt>命令</dt>
                        <dd>
                          <code>{bridge.command}</code>
                        </dd>
                      </div>
                      <div>
                        <dt>工具协议</dt>
                        <dd>
                          <code>{bridge.schemaPath}</code>
                        </dd>
                      </div>
                      {bridge.devicePort !== undefined && (
                        <div>
                          <dt>设备端口</dt>
                          <dd>{bridge.devicePort}</dd>
                        </div>
                      )}
                    </dl>
                  </article>
                ))}
              </section>
            )}
            {detail.kind === "testing" && (
              <section className="settings-section">
                <h3>用例模板</h3>
                {!detail.enabled && (
                  <Banner tone="warn">启用插件后可创建用例。</Banner>
                )}
                {!detail.templates?.length && (
                  <p className="settings-note">此插件没有用例模板。</p>
                )}
                {detail.templates?.map((template) => (
                  <article
                    className="settings-detail-item settings-template"
                    key={template.id}
                  >
                    <div>
                      <h4>{template.title}</h4>
                      <p>{template.description}</p>
                    </div>
                    <Button
                      variant="secondary"
                      size="sm"
                      disabledReason={
                        !workspace
                          ? "未选择项目"
                          : !detail.enabled
                            ? "插件已停用"
                            : detail.problem
                              ? "插件不可用"
                              : unavailable
                                ? "正在更新插件"
                                : undefined
                      }
                      onClick={() => void create(detail, template)}
                    >
                      创建用例
                    </Button>
                  </article>
                ))}
              </section>
            )}
            {detail.kind === "testing" && !!detail.assets?.length && (
              <section className="settings-section">
                <h3>业务资产</h3>
                <Field label="资源" hint="预览和编辑只作用于项目副本。">
                  <select
                    aria-label={detail.name + "业务资产"}
                    value={asset?.plugin === detail.id ? asset.item.id : ""}
                    disabled={
                      unavailable || !detail.enabled || !!detail.problem
                    }
                    onChange={(e) => {
                      const item = detail.assets?.find(
                        (a) => a.id === e.target.value,
                      );
                      if (item) void preview(detail, item);
                    }}
                  >
                    <option value="">选择资源</option>
                    {detail.assets.map((item) => (
                      <option key={item.id} value={item.id}>
                        {item.name} · {item.kind}
                      </option>
                    ))}
                  </select>
                </Field>
                {asset?.plugin === detail.id && (
                  <>
                    {asset.error && (
                      <Banner tone="err">
                        {asset.error} 可复制原始文件到项目。
                      </Banner>
                    )}
                    {asset.content !== undefined && (
                      <Field label="资源内容" hint="保存副本不会修改插件原件。">
                        <textarea
                          className="code-editor"
                          spellCheck={false}
                          value={asset.content}
                          disabled={unavailable}
                          onChange={(e) =>
                            setAsset({ ...asset, content: e.target.value })
                          }
                        />
                      </Field>
                    )}
                    <Field label="项目内路径" hint="保存为当前项目内的新文件。">
                      <input
                        value={target}
                        disabled={unavailable}
                        onChange={(e) => setTarget(e.target.value)}
                      />
                    </Field>
                    <div className="settings-actions">
                      <Button
                        variant="secondary"
                        disabled={unavailable || !workspace || !target.trim()}
                        onClick={() => void copyAsset(false)}
                      >
                        复制原始资源
                      </Button>
                      <Button
                        variant="secondary"
                        disabled={
                          unavailable ||
                          !workspace ||
                          !target.trim() ||
                          asset.content === undefined
                        }
                        onClick={() => void copyAsset(true)}
                      >
                        保存副本
                      </Button>
                      <Button
                        variant="ghost"
                        disabled={busy}
                        onClick={() => {
                          operation.current++;
                          setBusy(false);
                          setAsset(undefined);
                        }}
                      >
                        关闭资源
                      </Button>
                    </div>
                  </>
                )}
              </section>
            )}
          </div>
        </Drawer>
      )}
    </div>
  );
}
