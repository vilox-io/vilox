import { useEffect, useState } from "react";
import { Boxes, FileText, Layers3, PackageCheck } from "lucide-react";
import type { RunBindings } from "../../generated/protocol";
import { Drawer, Skeleton } from "../../ui";
import { loadRunBindings } from "./market-data";

function Revision({ value }: { value: string }) {
  return <code title={value}>{value.slice(0, 12)}</code>;
}

export function RunBindingsDrawer({
  open,
  runId,
  workspace,
  onClose,
}: {
  open: boolean;
  runId: string;
  workspace: string;
  onClose: () => void;
}) {
  const [bindings, setBindings] = useState<RunBindings>();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open || !runId || !workspace) return;
    setLoading(true);
    setError("");
    setBindings(undefined);
    void loadRunBindings(workspace, runId)
      .then(setBindings)
      .catch(cause => setError(cause instanceof Error ? cause.message : "读取运行绑定失败"))
      .finally(() => setLoading(false));
  }, [open, runId, workspace]);

  return (
    <Drawer open={open} onClose={onClose} title="当时使用的协议与资源" width={560}>
      <div className="market-run-bindings">
        <p className="market-run-bindings-lead">
          运行 <code>{runId}</code> 使用的插件、资源与用例修订快照。
        </p>
        {loading && <Skeleton lines={8} />}
        {error && <p className="market-error-text" role="alert">{error}</p>}
        {bindings && (
          <>
            <section>
              <h3><Boxes size={16} strokeWidth={1.75} />插件</h3>
              {!bindings.plugins.length && <p className="market-muted">这次运行没有记录插件绑定。</p>}
              <ul className="market-binding-list">
                {bindings.plugins.map(plugin => (
                  <li key={plugin.sourceId + plugin.entryId}>
                    <span>
                      <strong>{plugin.displayName ?? plugin.entryId}</strong>
                      <small>{plugin.version ?? "版本未声明"} · {plugin.sourceId}</small>
                    </span>
                    <Revision value={plugin.revision} />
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
                    <Revision value={resource.resolvedRevision ?? resource.entryRef.revision} />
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
                    <Revision value={item.revision} />
                  </li>
                ))}
              </ul>
            </section>
          </>
        )}
        <div className="market-run-bindings-source">
          <PackageCheck size={15} strokeWidth={1.75} />
          <span>绑定数据来自 <code>runs/{runId || "<runId>"}/bindings.json</code></span>
        </div>
      </div>
    </Drawer>
  );
}
