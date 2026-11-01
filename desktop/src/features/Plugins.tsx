import { useEffect, useRef, useState } from "react";
import { call } from "../bridge";
import type { CaseDraftBase, NetworkDecoder, TestingPlugin as Plugin, TestingPluginTemplate as Template, TestingPluginAsset as Asset, MethodParams } from "../generated/protocol";
import { PathPicker } from "../native-picker";

type ManageMethod = "plugin.install" | "plugin.enable" | "plugin.remove";
type ManageRequest = { [M in ManageMethod]: [method: M, params: MethodParams<M>] }[ManageMethod];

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
  const [decoders, setDecoders] = useState<NetworkDecoder[]>([]);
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
    try {
      const [testing, decoding] = await Promise.allSettled([
        call("plugin.list", "", {}),
        workspace ? call("network.decoders", workspace, {}) : Promise.resolve<NetworkDecoder[]>([]),
      ]);
      if (!owner.current.online || visit !== owner.current.visit) return;
      const failures: string[] = [];
      if (decoding.status === "fulfilled") setDecoders(decoding.value);
      else failures.push("解码器目录读取失败：" + String(decoding.reason));
      if (testing.status === "rejected") {
        failures.push("测试插件目录读取失败：" + String(testing.reason));
        setError(failures.join("；"));
        return;
      }
      const value = testing.value;
      if (
        !Array.isArray(value) ||
        value.some(
          (p) =>
            p.kind !== "testing" ||
            (p.templates !== undefined && !Array.isArray(p.templates)) ||
            (p.assets !== undefined && !Array.isArray(p.assets)),
        )
      )
        throw new Error("测试插件目录无效。");
      setPlugins(value);
      setError(failures.join("；"));
    } catch (e) {
      if (visit === owner.current.visit)
        setError(e instanceof Error ? e.message : "插件目录读取失败。");
    }
  }
  useEffect(() => {
    operation.current++;
    setBusy(false);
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
        case "plugin.install": await call(request[0], "", request[1]); break;
        case "plugin.enable": await call(request[0], "", request[1]); break;
        case "plugin.remove": await call(request[0], "", request[1]); break;
      }
      if (visit !== operation.current || !owner.current.online) return;
      await refresh();
      if (visit === operation.current)
        setNotice("插件状态已更新；项目中的用例、Mock 和报告保留。");
    } catch (e) {
      if (visit === operation.current)
        setError(e instanceof Error ? e.message : "插件操作失败。");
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
        setError(e instanceof Error ? e.message : "创建用例失败。");
    } finally {
      if (visit === operation.current) setBusy(false);
    }
  }
  async function preview(p: Plugin, item: Asset) {
    const visit = ++operation.current;
    setBusy(true);
    setError("");
    setAsset({ plugin: p.id, version: p.version, item });
    setTarget("fixtures/" + p.id + "/" + item.path.split("/").at(-1));
    try {
      const result = await call("plugin.readAsset", "", {
        id: p.id,
        version: p.version,
        asset: item.id,
      });
      if (visit !== operation.current || !owner.current.online) return;
      if (typeof result.content !== "string") throw new Error("资源内容无效。");
      setAsset({
        plugin: p.id,
        version: p.version,
        item,
        content: result.content,
      });
    } catch (e) {
      if (visit === operation.current && owner.current.online)
        setAsset({
          plugin: p.id,
          version: p.version,
          item,
          error: e instanceof Error ? e.message : "资源预览不可用。",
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
      const result = await call(
        "plugin.copyAsset",
        selected,
        {
          id: asset.plugin,
          version: asset.version,
          asset: asset.item.id,
          target,
          ...(edited ? { content: asset.content } : {}),
        },
      );
      if (visit === operation.current && owner.current.workspace === selected)
        setNotice("已创建项目资产：" + result.path + "。插件原件保留。");
    } catch (e) {
      if (visit === operation.current && owner.current.workspace === selected)
        setError(e instanceof Error ? e.message : "创建项目资产失败。");
    } finally {
      if (visit === operation.current) setBusy(false);
    }
  }
  return (
    <section className="panel">
      <h2>插件中心</h2>
      <p>
        安装 App 业务测试资产：Mock
        配方、协议、操作路径、断言和用例模板。插件可来自私有渠道，本地导入无需连接商店服务。
      </p>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void manage("plugin.install", { source: source.trim() });
        }}
      >
        <label>
          本机测试插件包或目录
          <input
            value={source}
            onChange={(e) => setSource(e.target.value)}
            required
            placeholder="/path/to/business-tests.vilox-plugin"
          />
        </label>
        <PathPicker
          mode="plugin"
          scope="testing-plugins"
          enabled={online && !busy}
          onPick={(paths) => setSource(paths[0])}
        >
          选择插件包
        </PathPicker>
        <button
          className="primary"
          disabled={!online || busy || !source.trim()}
        >
          导入测试插件
        </button>
        <button
          type="button"
          disabled={!online || busy}
          onClick={() => void refresh()}
        >
          刷新目录
        </button>
      </form>
      {!online && <p role="status">连接 Vilox Engine 后管理本机插件。</p>}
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
      {online && !plugins.length && (
        <p>
          尚未安装业务测试插件。通用测试和 Vilox Demo 可独立使用。
        </p>
      )}
      {plugins.map((p) => (
        <article className="panel" key={p.id}>
          <h3>
            {p.name} <small>{p.version}</small>
          </h3>
          <p>{p.description}</p>
          <p>{p.enabled ? "已启用" : "已停用"}</p>
          {p.problem && (
            <p className="warning-text" role="alert">
              插件不可用：{p.problem}。可卸载后重新安装；项目资产保留。
            </p>
          )}
          <button
            disabled={!online || busy || !!p.problem}
            onClick={() =>
              void manage("plugin.enable", { id: p.id, enabled: !p.enabled })
            }
          >
            {p.enabled ? "停用" : "启用"}
          </button>
          <button
            disabled={!online || busy}
            onClick={() => void manage("plugin.remove", { id: p.id })}
          >
            卸载插件
          </button>
          {p.enabled &&
            (p.templates ?? []).map((t) => (
              <details key={t.id}>
                <summary>{t.title}</summary>
                <p>{t.description}</p>
                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    void create(p, t);
                  }}
                >
                  <p>创建可编辑的 TypeScript 用例副本，模板常量可在用例编辑器修改。</p>
                  <button
                    className="primary"
                    disabled={!online || busy || !workspace}
                  >
                    在当前项目创建用例
                  </button>
                  {!workspace && <p>选择测试项目后使用模板。</p>}
                </form>
              </details>
            ))}
          {p.enabled && !!p.assets?.length && (
            <details>
              <summary>业务资产 · {p.assets.length}</summary>
              <p>
                查看原始 Mock
                数据、协议和配方；编辑后保存为项目副本，不自动应用到抓包会话。
              </p>
              <select
                aria-label={p.name + "业务资产"}
                defaultValue=""
                disabled={busy || !online}
                onChange={(e) => {
                  const item = p.assets?.find((a) => a.id === e.target.value);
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
            </details>
          )}
        </article>
      ))}
      <section className="panel">
        <h3>CLI 业务解码扩展</h3>
        <p>由本机 CLI 安装与管理，在网络请求详情中显式选择解码器。测试资产插件与 CLI 扩展各自独立。</p>
        <pre>vilox plugin install --source /path/to/decoder.vilox-plugin</pre>
        {online && !workspace && <p>选择项目后查看可用解码器。</p>}
        {online && workspace && !decoders.length && <p>尚无声明业务解码器的 CLI 扩展。</p>}
        {decoders.map((decoder) => <article key={`${decoder.pluginId}:${decoder.pluginVersion}:${decoder.decoderId}`}>
          <h4>{decoder.pluginName} <small>{decoder.pluginVersion}</small></h4>
          <p>{decoder.title}</p>
          <p><code>{decoder.pluginId}</code> · <code>{decoder.decoderId}</code> · {decoder.enabled ? "已启用" : "已停用"}</p>
          {decoder.problem && <p className="warning-text">{decoder.problem}</p>}
        </article>)}
      </section>
      {asset && (
        <section className="panel">
          <h3>{asset.item.name}</h3>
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
                disabled={busy}
                onChange={(e) =>
                  setAsset({ ...asset, content: e.target.value })
                }
              />
            </label>
          )}
          <label>
            项目内新文件路径
            <input value={target} onChange={(e) => setTarget(e.target.value)} />
          </label>
          <button
            disabled={!online || !workspace || busy || !target}
            onClick={() => void copyAsset(false)}
          >
            复制原始资源
          </button>
          <button
            disabled={
              !online ||
              !workspace ||
              busy ||
              !target ||
              asset.content === undefined
            }
            onClick={() => void copyAsset(true)}
          >
            保存编辑后的副本
          </button>
          <button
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
