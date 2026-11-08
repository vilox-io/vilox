import { useEffect, useRef, useState } from "react";
import { call } from "../bridge";
import type {
  CaseDraftBase,
  InstalledPlugin as Plugin,
  TestingPluginTemplate as Template,
  TestingPluginAsset as Asset,
  MethodParams,
} from "../generated/protocol";
import { PathPicker } from "../native-picker";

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
  const [plugins, setPlugins] = useState<Plugin[]>([]);
  const [loading, setLoading] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [source, setSource] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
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
      if (refreshed && visit === operation.current)
        setNotice("扩展包状态已更新；项目中的用例、Mock 和报告保留。");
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
        setNotice("已创建项目资产：" + result.path + "。插件原件保留。");
    } catch (e) {
      if (visit === operation.current && owner.current.workspace === selected)
        setError(e instanceof Error ? e.message : String(e));
    } finally {
      if (visit === operation.current) setBusy(false);
    }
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
  return (
    <section className="panel">
      <h2>扩展中心</h2>
      <p>
        在这里管理本机的平台 CLI、业务解码、App SDK 桥和测试资产。
        同一入口下的能力包可独立安装、更新、启停和移除；各包保留自己的版本。
        本地或私有渠道的扩展包可直接导入，无需连接商店服务或选择测试项目。
      </p>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void manage("plugin.install", { source: source.trim() });
        }}
      >
        <label>
          本机扩展包或目录
          <input
            value={source}
            onChange={(e) => setSource(e.target.value)}
            required
            disabled={unavailable}
            placeholder="/path/to/extension.vilox-plugin"
          />
        </label>
        <PathPicker
          mode="plugin"
          scope="installed-plugins"
          enabled={!unavailable}
          onPick={(paths) => setSource(paths[0])}
        >
          选择扩展包
        </PathPicker>
        <button className="primary" disabled={unavailable || !source.trim()}>
          导入 / 更新扩展包
        </button>
        <button
          type="button"
          disabled={unavailable}
          onClick={() => void refresh()}
        >
          刷新目录
        </button>
      </form>
      <p>更新某项能力时，导入与该包 ID 相同的新版包；其他包独立管理。</p>
      {!online && <p role="status">连接 Vilox Engine 后管理本机扩展。</p>}
      {online && loading && <p role="status">正在读取已安装扩展…</p>}
      {online && busy && <p role="status">正在处理扩展操作…</p>}
      {error && (
        <p className="warning-text" role="alert">
          {error}
        </p>
      )}
      {notice && (
        <p className="notice" role="status">
          {notice}
        </p>
      )}
      {online && loaded && !plugins.length && (
        <p>尚未安装扩展包。可按需要独立导入平台工具或测试能力。</p>
      )}
      {Array.from(groups, ([key, group]) => (
        <section className="panel" key={key} aria-label={group.name}>
          <h3>{group.name}</h3>
          {group.familyId && (
            <p>
              扩展入口 <code>{group.familyId}</code> · 已安装{" "}
              {group.packages.length} 个独立能力包
            </p>
          )}
          {group.packages.map((p) => (
            <article className="panel" key={p.id + ":" + p.version}>
              <h4>
                {p.name} <small>{p.version}</small>
              </h4>
              <p>{p.description}</p>
              <p>
                包 ID <code>{p.id}</code> ·{" "}
                {p.kind === "cli" ? "CLI 能力包" : "测试资产包"}
                {" · "}
                {p.enabled ? "已启用" : "已停用"}
              </p>
              <p>
                本机安装目录：<code>{p.directory}</code>
              </p>
              {p.problem && (
                <p className="warning-text" role="alert">
                  扩展包不可用：{p.problem}
                </p>
              )}
              <button
                disabled={unavailable || !!p.problem}
                onClick={() =>
                  void manage("plugin.enable", {
                    id: p.id,
                    enabled: !p.enabled,
                  })
                }
              >
                {p.enabled ? "停用此包" : "启用此包"}
              </button>
              <button
                disabled={unavailable}
                onClick={() => void manage("plugin.remove", { id: p.id })}
              >
                移除此包
              </button>
              {p.kind === "cli" && (
                <>
                  <p>
                    CLI 入口：<code>vilox {p.command}</code>
                  </p>
                  <details>
                    <summary>包配置</summary>
                    <p>
                      可执行入口：<code>{p.entrypoint}</code>
                    </p>
                    {p.runtime && (
                      <p>
                        运行环境：<code>{p.runtime}</code>
                      </p>
                    )}
                  </details>
                  {!!p.commands?.length && (
                    <details>
                      <summary>CLI 命令 · {p.commands.length}</summary>
                      <ul>
                        {p.commands.map((command) => (
                          <li key={command.name}>
                            <code>
                              vilox {p.command} {command.name}
                            </code>{" "}
                            · {command.description}
                          </li>
                        ))}
                      </ul>
                    </details>
                  )}
                  {!!p.decoders?.length && (
                    <details>
                      <summary>业务解码器 · {p.decoders.length}</summary>
                      <p>在网络请求详情中显式选择已启用的解码器。</p>
                      {p.decoders.map((decoder) => (
                        <article key={decoder.id}>
                          <h5>{decoder.id}</h5>
                          <p>
                            命令：<code>{decoder.command}</code>
                          </p>
                          <p>
                            协议：<code>{decoder.schemaPath}</code>
                          </p>
                          {decoder.contextSchema && (
                            <p>
                              上下文配置协议：
                              <code>{decoder.contextSchema}</code>
                            </p>
                          )}
                          {decoder.streamCommand && (
                            <p>
                              流式解码命令：<code>{decoder.streamCommand}</code>
                            </p>
                          )}
                        </article>
                      ))}
                    </details>
                  )}
                  {!!p.deviceBridges?.length && (
                    <details>
                      <summary>App SDK 桥 · {p.deviceBridges.length}</summary>
                      <p>供已接入对应 SDK 的 App 显式连接使用。</p>
                      {p.deviceBridges.map((bridge) => (
                        <article key={bridge.id}>
                          <h5>{bridge.id}</h5>
                          <p>
                            命令：<code>{bridge.command}</code>
                          </p>
                          <p>
                            工具协议：<code>{bridge.schemaPath}</code>
                          </p>
                          {bridge.devicePort !== undefined && (
                            <p>设备端口：{bridge.devicePort}</p>
                          )}
                        </article>
                      ))}
                    </details>
                  )}
                </>
              )}
              {p.kind === "testing" && (
                <>
                  <p>
                    用例模板 · {p.templates?.length ?? 0}；业务资产 ·{" "}
                    {p.assets?.length ?? 0}
                  </p>
                  {!p.enabled && <p>启用此包后可使用测试模板和业务资产。</p>}
                  {(p.templates ?? []).map((t) => (
                    <details key={t.id}>
                      <summary>{t.title}</summary>
                      <p>{t.description}</p>
                      <form
                        onSubmit={(e) => {
                          e.preventDefault();
                          void create(p, t);
                        }}
                      >
                        <p>
                          创建可编辑的 TypeScript
                          用例副本，模板常量可在用例编辑器修改。
                        </p>
                        <button
                          className="primary"
                          disabled={
                            unavailable ||
                            !workspace ||
                            !p.enabled ||
                            !!p.problem
                          }
                        >
                          在当前项目创建用例
                        </button>
                        {!workspace && <p>选择测试项目后使用模板。</p>}
                      </form>
                    </details>
                  ))}
                  {!!p.assets?.length && (
                    <details>
                      <summary>业务资产 · {p.assets.length}</summary>
                      <p>
                        查看原始 Mock
                        数据、协议和配方；编辑后保存为项目副本，不自动应用到抓包会话。
                      </p>
                      <select
                        aria-label={p.name + "业务资产"}
                        defaultValue=""
                        disabled={unavailable || !p.enabled || !!p.problem}
                        onChange={(e) => {
                          const item = p.assets?.find(
                            (a) => a.id === e.target.value,
                          );
                          if (item) void preview(p, item);
                        }}
                      >
                        <option value="">选择资源</option>
                        {p.assets.map((a) => (
                          <option key={a.id} value={a.id}>
                            {a.name} · {a.kind}
                          </option>
                        ))}
                      </select>
                      {!workspace && (
                        <p>
                          可先预览业务资产；选择测试项目后保存原始资源或编辑后的副本。
                        </p>
                      )}
                    </details>
                  )}
                </>
              )}
            </article>
          ))}
        </section>
      ))}
      {asset && (
        <section className="panel">
          <h3>{asset.item.name}</h3>
          <p>
            来源包 <code>{asset.plugin}</code> · {asset.version}
          </p>
          {asset.error && (
            <p className="warning-text">{asset.error} 可复制原始文件到项目。</p>
          )}
          {asset.content !== undefined && (
            <label>
              资源内容
              <textarea
                className="code-editor"
                spellCheck={false}
                value={asset.content}
                disabled={unavailable}
                onChange={(e) =>
                  setAsset({ ...asset, content: e.target.value })
                }
              />
            </label>
          )}
          <label>
            项目内新文件路径
            <input
              value={target}
              disabled={unavailable}
              onChange={(e) => setTarget(e.target.value)}
            />
          </label>
          <button
            disabled={unavailable || !workspace || !target.trim()}
            onClick={() => void copyAsset(false)}
          >
            复制原始资源
          </button>
          <button
            disabled={
              unavailable ||
              !workspace ||
              !target.trim() ||
              asset.content === undefined
            }
            onClick={() => void copyAsset(true)}
          >
            保存编辑后的副本
          </button>
          <button
            disabled={busy}
            onClick={() => {
              operation.current++;
              setBusy(false);
              setAsset(undefined);
            }}
          >
            关闭资源
          </button>
        </section>
      )}
    </section>
  );
}
