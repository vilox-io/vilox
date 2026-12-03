import { useEffect, useState } from "react";
import { RefreshCw } from "lucide-react";
import { call } from "../../bridge";
import { useStudio } from "../../StudioContext";
import type { ContextSourceView } from "../../studio-state";
import { Badge, Button, EmptyState, Table } from "../../ui";

const KIND_LABELS: Record<string, string> = {
  protocol: "协议",
  code: "代码",
  knowledge: "知识",
};

export function DataSources() {
  const { online, workspace, setError, navigate } = useStudio();
  const [sources, setSources] = useState<ContextSourceView[]>([]);
  const [loading, setLoading] = useState(false);

  async function read() {
    if (!online || !workspace) return;
    setLoading(true);
    setError("");
    try {
      setSources(await call("context.sources", workspace, {}) as unknown as ContextSourceView[]);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    setSources([]);
    if (online && workspace) void read();
  }, [online, workspace]);

  return (
    <section className="settings-section" aria-label="数据来源">
      <div className="settings-section-head">
        <div>
          <p className="settings-note">按被测包 commit 读取；缺失的来源回退 master。</p>
        </div>
        <Button
          variant="ghost"
          size="sm"
          icon={<RefreshCw size={16} strokeWidth={1.75} />}
          disabled={!online || loading}
          onClick={() => void read()}
        >
          刷新
        </Button>
      </div>
      {!online ? (
        <p className="settings-offline-note">连接引擎后显示数据来源。</p>
      ) : sources.length ? (
        <Table
          columns={[
            {
              key: "name",
              label: "来源",
              render: source => source.name || source.id || source.sourceId || "—",
            },
            {
              key: "kind",
              label: "类型",
              width: 72,
              render: source => <Badge tone="muted">{KIND_LABELS[source.kind] ?? source.kind}</Badge>,
            },
            { key: "plugin", label: "插件", width: 160 },
            {
              key: "commit",
              label: "Commit",
              width: 220,
              render: source => (
                <span className="settings-commit">
                  <code>{source.commit ? source.commit.slice(0, 10) : "master"}</code>
                  {source.fallback && <Badge tone="warn">回退 master</Badge>}
                </span>
              ),
            },
          ]}
          rows={sources}
        />
      ) : (
        <EmptyState
          title="没有声明数据来源"
          description="安装并启用插件后，这里会显示它能读取的协议、代码和知识。"
          action={<Button variant="secondary" onClick={() => navigate("plugins")}>前往插件</Button>}
        />
      )}
    </section>
  );
}
