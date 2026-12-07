import { useMemo, useState } from "react";
import { ExternalLink, GitCommitHorizontal, GitMerge, XCircle } from "lucide-react";
import { Badge, EmptyState, PageHeader, Tabs } from "../../ui";
import { loadPublishRecords, sourceLabel, type PublishStatus } from "../cases/market-data";

const statusLabel: Record<PublishStatus, string> = {
  draft: "草稿",
  merged: "已合并",
  closed: "已关闭",
};

const statusTone: Record<PublishStatus, "warn" | "ok" | "muted"> = {
  draft: "warn",
  merged: "ok",
  closed: "muted",
};

function formatTime(value: string) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

export function MyPublishes({ onPublish }: { onPublish: () => void }) {
  const [status, setStatus] = useState<"all" | PublishStatus>("all");
  const records = useMemo(() => loadPublishRecords(), []);
  const visible = status === "all" ? records : records.filter(record => record.status === status);

  return (
    <section className="market-section">
      <PageHeader
        title="我的发布"
        description="跟踪插件、资源和用例的 Draft MR 与合并状态。"
        actions={<button type="button" className="market-text-action" onClick={onPublish}>发布新内容</button>}
      />
      <Tabs
        items={[
          { id: "all", label: "全部", count: records.length },
          { id: "draft", label: "草稿", count: records.filter(item => item.status === "draft").length },
          { id: "merged", label: "已合并", count: records.filter(item => item.status === "merged").length },
          { id: "closed", label: "已关闭", count: records.filter(item => item.status === "closed").length },
        ]}
        value={status}
        onChange={value => setStatus(value as "all" | PublishStatus)}
      />
      {!visible.length && (
        <EmptyState
          title="这里还没有发布记录"
          description="从市场顶部发布插件、资源或用例后，会在这里跟踪状态。"
        />
      )}
      <div className="market-publish-list">
        {visible.map(record => (
          <article className="market-publish-record" key={record.id}>
            <div className="market-publish-record-main">
              <span className={"market-publish-record-icon is-" + record.status} aria-hidden="true">
                {record.status === "merged"
                  ? <GitMerge size={17} strokeWidth={1.75} />
                  : record.status === "closed"
                    ? <XCircle size={17} strokeWidth={1.75} />
                    : <GitCommitHorizontal size={17} strokeWidth={1.75} />}
              </span>
              <div>
                <h3>{record.title}</h3>
                <p>
                  {sourceLabel(record.entry.sourceId)} · {record.kind} · {formatTime(record.createdAt)}
                </p>
              </div>
            </div>
            <div className="market-publish-record-meta">
              {record.commit && <code>{record.commit.slice(0, 10)}</code>}
              {record.mergeRequest && <span>{record.mergeRequest}</span>}
              <Badge tone={statusTone[record.status]}>{statusLabel[record.status]}</Badge>
              <a
                className="market-icon-action"
                href={record.targetSource.repository}
                target="_blank"
                rel="noreferrer"
                aria-label="查看发布源"
              >
                <ExternalLink size={15} strokeWidth={1.75} />
              </a>
            </div>
          </article>
        ))}
      </div>
    </section>
  );
}
