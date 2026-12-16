import { useEffect, useState } from "react";
import { ArrowUpCircle, GitCompare, RefreshCw, ShieldAlert, Undo2 } from "lucide-react";
import type { CatalogEntryRef, CatalogPlan } from "../../generated/protocol";
import { Badge, Button, Drawer, EmptyState, PageHeader, Skeleton, toast } from "../../ui";
import {
  applyMarketPlan,
  checkMarketUpdates,
  entryDetail,
  planUpgrade,
  sourceLabel,
  type MarketCheckResult,
} from "../cases/market-data";

function formatTime() {
  return new Date().toLocaleTimeString("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function UpdateDrawer({
  entry,
  reason,
  workspace,
  onClose,
  onUpgraded,
}: {
  entry?: CatalogEntryRef;
  reason: string;
  workspace: string;
  onClose: () => void;
  onUpgraded: () => void;
}) {
  const [plan, setPlan] = useState<CatalogPlan>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const detail = entry ? entryDetail(entry, workspace) : undefined;

  useEffect(() => {
    if (!entry) {
      setPlan(undefined);
      return;
    }
    setBusy(true);
    setError("");
    void planUpgrade(workspace, entry)
      .then(setPlan)
      .catch(cause => setError(cause instanceof Error ? cause.message : "生成升级计划失败"))
      .finally(() => setBusy(false));
  }, [entry, workspace]);

  async function upgrade() {
    if (!plan) return;
    setBusy(true);
    setError("");
    try {
      await applyMarketPlan(workspace, plan);
      toast("条目已升级", "ok");
      onUpgraded();
      onClose();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "升级失败");
    } finally {
      setBusy(false);
    }
  }

  const blockers = plan?.items.reduce((total, item) =>
    total + item.conflicts.length + item.missingPermissions.length, 0
  ) ?? 0;

  return (
    <Drawer
      open={Boolean(entry)}
      onClose={onClose}
      title="查看差异与升级"
      width={560}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>保留当前版本</Button>
          <Button
            variant="primary"
            icon={<ArrowUpCircle size={15} strokeWidth={1.75} />}
            disabled={busy || !plan || blockers > 0}
            disabledReason={blockers ? "升级计划存在阻断项" : undefined}
            onClick={() => void upgrade()}
          >
            {busy ? "处理中…" : "升级到最新修订"}
          </Button>
        </>
      }
    >
      {entry && (
        <div className="market-update-drawer">
          <section>
            <h3>{entry.displayName ?? entry.entryId}</h3>
            <p>{reason}</p>
            <div className="market-update-revisions">
              <div>
                <span>当前</span>
                <code>{entry.revision.slice(0, 12)}</code>
              </div>
              <ArrowUpCircle size={16} strokeWidth={1.75} />
              <div>
                <span>目标</span>
                <code>{(detail?.latestRevision ?? plan?.items[0]?.toRevision ?? "待解析").slice(0, 12)}</code>
              </div>
            </div>
          </section>
          <section>
            <h3>改动摘要</h3>
            <p>{detail?.updateSummary ?? "上游内容摘要尚未提供，以目录修订差异为准。"}</p>
          </section>
          <section>
            <h3>文件差异</h3>
            <ul className="market-diff-list">
              {detail?.files.map((path, index) => (
                <li key={path}>
                  <Badge tone={index === 0 ? "warn" : "ok"}>{index === 0 ? "修改" : "新增"}</Badge>
                  <code>{path}</code>
                </li>
              ))}
            </ul>
          </section>
          {busy && !plan && <Skeleton lines={4} />}
          {plan?.items.flatMap(item => item.conflicts.map(conflict => (
            <p className="market-error-text" key={conflict.code}>{conflict.message}</p>
          )))}
          {error && <p className="market-error-text" role="alert">{error}</p>}
        </div>
      )}
    </Drawer>
  );
}

export function UpdatesPanel({ workspace }: { workspace: string }) {
  const [checks, setChecks] = useState<MarketCheckResult[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [checkedAt, setCheckedAt] = useState("");
  const [selected, setSelected] = useState<MarketCheckResult>();
  const [retained, setRetained] = useState<Set<string>>(() => new Set());

  function load() {
    setLoading(true);
    setError("");
    void checkMarketUpdates(workspace)
      .then(value => {
        setChecks(value);
        setCheckedAt(formatTime());
      })
      .catch(cause => setError(cause instanceof Error ? cause.message : "检查更新失败"))
      .finally(() => setLoading(false));
  }

  useEffect(load, [workspace]);

  const updates = checks.filter(item => item.status === "update" && !retained.has(item.entry.sourceId + item.entry.entryId));

  return (
    <section className="market-section">
      <PageHeader
        title="可更新"
        description="对照已安装修订与目录源当前修订，决定升级或保留。"
        actions={
          <Button
            size="sm"
            variant="secondary"
            icon={<RefreshCw size={15} strokeWidth={1.75} />}
            disabled={loading}
            onClick={load}
          >
            {loading ? "检查中…" : "重新检查"}
          </Button>
        }
      />
      {checkedAt && <p className="market-checked-at">最近检查 {checkedAt}</p>}
      {loading && <Skeleton lines={5} />}
      {error && <p className="market-error-text" role="alert">{error}</p>}
      {!loading && !error && !updates.length && (
        <EmptyState
          icon={<ArrowUpCircle size={32} strokeWidth={1.75} />}
          title="当前条目都是最新版本"
          description="检查结果中没有待升级条目。"
        />
      )}
      <div className="market-update-list">
        {updates.map(item => (
          <article className="market-update-row" key={item.entry.sourceId + item.entry.kind + item.entry.entryId}>
            <span className="market-update-row-icon" aria-hidden="true">
              <ArrowUpCircle size={18} strokeWidth={1.75} />
            </span>
            <div className="market-update-row-copy">
              <div>
                <strong>{item.entry.displayName ?? item.entry.entryId}</strong>
                <Badge tone="muted">{item.entry.kind}</Badge>
                <Badge tone="muted">{sourceLabel(item.entry.sourceId)}</Badge>
              </div>
              <p>{item.reason}</p>
            </div>
            <div className="market-update-row-actions">
              <Button
                size="sm"
                variant="ghost"
                icon={<GitCompare size={15} strokeWidth={1.75} />}
                onClick={() => setSelected(item)}
              >
                查看差异
              </Button>
              <Button
                size="sm"
                variant="primary"
                icon={<ArrowUpCircle size={15} strokeWidth={1.75} />}
                onClick={() => setSelected(item)}
              >
                升级
              </Button>
              <Button
                size="sm"
                variant="ghost"
                icon={<Undo2 size={15} strokeWidth={1.75} />}
                onClick={() => {
                  setRetained(current => new Set(current).add(item.entry.sourceId + item.entry.entryId));
                  toast("已保留当前版本", "ok");
                }}
              >
                保留
              </Button>
            </div>
          </article>
        ))}
      </div>
      {checks.some(item => item.status === "unreadable" || item.status === "removed") && (
        <section className="market-update-attention">
          <ShieldAlert size={18} strokeWidth={1.75} />
          <div>
            <strong>还有不可读取或已移除的条目</strong>
            <p>这些结果不进入“可更新”操作列表，需要检查来源权限或重新发布。</p>
          </div>
        </section>
      )}
      <UpdateDrawer
        entry={selected?.entry}
        reason={selected?.reason ?? ""}
        workspace={workspace}
        onClose={() => setSelected(undefined)}
        onUpgraded={() => {
          setSelected(undefined);
          load();
        }}
      />
    </section>
  );
}
