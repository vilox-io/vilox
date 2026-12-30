import { Boxes, FileText, Layers3, PackageCheck } from "lucide-react";
import type { RunDetails } from "../../generated/protocol";
import { Drawer, Skeleton } from "../../ui";
import { displayRevision } from "../plugins/market";

type RunBindings = NonNullable<RunDetails["bindings"]>;
type RunBindingsError = NonNullable<RunDetails["bindingsError"]>;

const bindingsErrorText: Record<RunBindingsError, string> = {
  RUN_BINDINGS_NOT_FOUND: "没有这次运行的绑定记录。旧版本产生的运行不包含绑定快照，刚启动的运行也可能尚未写入。",
  RUN_BINDINGS_INVALID: "这次运行的绑定记录已损坏，无法还原当时使用的插件、资源与用例。",
  RUN_BINDINGS_READ_FAILED: "这次运行的绑定记录读取失败。",
};

export function RunBindingsDrawer({
  open,
  runId,
  bindings,
  bindingsError,
  onClose,
}: {
  open: boolean;
  runId: string;
  bindings?: RunBindings;
  bindingsError?: RunBindingsError;
  onClose: () => void;
}) {
  return (
    <Drawer open={open} onClose={onClose} title="当时使用的协议与资源" width={560}>
      <div className="market-run-bindings">
        <p className="market-run-bindings-lead">
          运行 <code>{runId}</code> 使用的插件、能力提供者、资源与用例修订快照。
        </p>
        {bindings ? (
          <>
            <section>
              <h3><Boxes size={16} strokeWidth={1.75} />插件与提供者</h3>
              {!bindings.plugins.length && !bindings.providers?.length && <p className="market-muted">这次运行没有记录插件或提供者绑定。</p>}
              <ul className="market-binding-list">
                {bindings.providers?.map(provider => {
                  const details = [
                    provider.action && `动作 ${provider.action}`,
                    provider.entry?.version && `插件版本 ${provider.entry.version}`,
                  ].filter(Boolean).join(" · ");
                  const revision = provider.entry?.packageDigest ?? provider.entry?.revision;
                  return (
                    <li key={provider.id}>
                      <span>
                        <strong>
                          {provider.id} v{provider.version} · {provider.pluginId ?? "未选择"}
                          {provider.matchRange ? " · 词框" : ""}
                        </strong>
                        {details && <small>{details}</small>}
                        {provider.problem && <small>{provider.problem}</small>}
                        {provider.modelDigest && <small title={provider.modelDigest}>模型 {displayRevision(provider.modelDigest)}</small>}
                        {provider.parameters && <small>参数 {JSON.stringify(provider.parameters)}</small>}
                      </span>
                      {revision && <code title={revision}>{displayRevision(revision)}</code>}
                    </li>
                  );
                })}
                {bindings.plugins.map(plugin => (
                  <li key={plugin.sourceId + plugin.entryId}>
                    <span>
                      <strong>{plugin.displayName ?? plugin.entryId}</strong>
                      <small>{plugin.version ?? "版本未声明"} · {plugin.sourceId}</small>
                    </span>
                    <code title={plugin.revision}>{displayRevision(plugin.revision)}</code>
                  </li>
                ))}
              </ul>
            </section>
            <section>
              <h3><Layers3 size={16} strokeWidth={1.75} />资源</h3>
              {!bindings.resources.length && <p className="market-muted">这次运行没有记录资源绑定。</p>}
              <ul className="market-binding-list">
                {bindings.resources.map(resource => (
                  <li key={resource.input + resource.entryRef.entryId}>
                    <span>
                      <strong>{resource.entryRef.displayName ?? resource.entryRef.entryId}</strong>
                      <small>{resource.input} · {resource.versionPolicy}</small>
                    </span>
                    <code title={resource.resolvedRevision ?? resource.entryRef.revision}>
                      {displayRevision(resource.resolvedRevision ?? resource.entryRef.revision)}
                    </code>
                  </li>
                ))}
              </ul>
            </section>
            <section>
              <h3><FileText size={16} strokeWidth={1.75} />用例</h3>
              {!bindings.cases.length && <p className="market-muted">这次运行没有记录市场用例绑定。</p>}
              <ul className="market-binding-list">
                {bindings.cases.map(item => (
                  <li key={item.sourceId + item.entryId}>
                    <span>
                      <strong>{item.displayName ?? item.entryId}</strong>
                      <small>{item.version ?? "版本未声明"} · {item.sourceId}</small>
                    </span>
                    <code title={item.revision}>{displayRevision(item.revision)}</code>
                  </li>
                ))}
              </ul>
            </section>
          </>
        ) : bindingsError ? (
          <p className="market-muted">{bindingsErrorText[bindingsError]}</p>
        ) : (
          <Skeleton lines={8} />
        )}
        <div className="market-run-bindings-source">
          <PackageCheck size={15} strokeWidth={1.75} />
          <span>绑定数据来自 <code>runs/{runId || "<runId>"}/bindings.json</code></span>
        </div>
      </div>
    </Drawer>
  );
}
