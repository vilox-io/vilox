import { useEffect, useMemo, useState } from "react";
import { RefreshCw, Search, Star, Trash2 } from "lucide-react";
import { call } from "../bridge";
import type { RunStorageUsage } from "../generated/protocol";
import {
  formatDuration,
  listRuns,
  runDuration,
  type RunSummary,
} from "../run-submission";
import { runStatus } from "../studio-state";
import { Badge, Button, Dialog, Drawer, EmptyState, Input, SegmentedControl, Skeleton, toast } from "../ui";
import "../styles/run-management.css";

export type RunUsage = RunStorageUsage;

interface RunManageResult {
  pinned: string[];
  removed: string[];
  usage: RunUsage[];
}

type RunManageAction = "list" | "pin" | "unpin" | "delete";

type StatusFilter = "all" | "attention" | "passed" | "failed" | "active" | "pinned";
type SortMode = "recent" | "largest" | "oldest";

const USAGE_TYPES = [
  { key: "screenshots", label: "截图" },
  { key: "trees", label: "界面树" },
  { key: "flows", label: "流量" },
  { key: "logs", label: "日志" },
  { key: "attachments", label: "附件" },
  { key: "other", label: "其他" },
] as const;

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function formatBytes(value?: number) {
  if (!Number.isFinite(value)) return "—";
  const bytes = value ?? 0;
  if (bytes >= 1024 ** 3) return (bytes / 1024 ** 3).toFixed(bytes >= 10 * 1024 ** 3 ? 1 : 2) + " GB";
  if (bytes >= 1024 ** 2) return (bytes / 1024 ** 2).toFixed(1) + " MB";
  if (bytes >= 1024) return (bytes / 1024).toFixed(1) + " KB";
  return bytes + " B";
}

function timeLabel(value?: string) {
  if (!value) return "—";
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return "—";
  return parsed.toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function isAttention(run: RunSummary) {
  return ["failed", "unstable", "blocked", "interrupted"].includes(run.status) || Boolean(run.evidenceIncomplete);
}

function runTitle(run?: RunSummary) {
  if (!run) return "未在运行历史中的记录";
  if (run.caseTitles?.length) {
    if (run.caseTitles.length <= 2) return run.caseTitles.join("、");
    return `${run.caseTitles[0]} 等 ${run.caseTitles.length} 个用例`;
  }
  if (run.cases.length) {
    const names = run.cases.map(path => path.split("/").pop()?.replace(/\.vilox\.ts$/, "") || path);
    if (names.length <= 2) return names.join("、");
    return `${names[0]} 等 ${names.length} 个用例`;
  }
  return `运行 ${run.runId.slice(-6)}`;
}

function runTime(run?: RunSummary) {
  return Date.parse(run?.startedAt ?? run?.createdAt ?? "") || 0;
}

function emptyUsage(runId: string): RunUsage {
  return {
    runId,
    bytes: 0,
    screenshots: 0,
    trees: 0,
    flows: 0,
    logs: 0,
    attachments: 0,
    other: 0,
  };
}

async function manage(workspaceId: string, action: RunManageAction, runIds?: string[]) {
  return await call("run.manage", workspaceId, { action, ...(runIds?.length ? { runIds } : {}) });
}

function totalUsage(usages: RunUsage[]) {
  return usages.reduce((sum, item) => sum + item.bytes, 0);
}

function usageParts(usage: RunUsage) {
  return USAGE_TYPES.map(type => ({
    ...type,
    bytes: usage[type.key],
    ratio: usage.bytes ? usage[type.key] / usage.bytes : 0,
  })).filter(item => item.bytes > 0);
}

function UsageBreakdown({ usage, compact = false }: { usage: RunUsage; compact?: boolean }) {
  const parts = usageParts(usage);
  if (!usage.bytes) return <span className="run-mgmt-usage-empty">未统计到产物</span>;
  return (
    <div className={"run-mgmt-usage" + (compact ? " is-compact" : "")}>
      <div className="run-mgmt-usage-bar" aria-hidden="true">
        {parts.map(part => (
          <span
            key={part.key}
            className={"run-mgmt-usage-segment is-" + part.key}
            style={{ width: `${Math.max(part.ratio * 100, 1.5)}%` }}
          />
        ))}
      </div>
      {!compact && (
        <div className="run-mgmt-usage-list">
          {parts.map(part => (
            <span key={part.key}>
              <i className={"run-mgmt-usage-dot is-" + part.key} aria-hidden="true" />
              {part.label} {formatBytes(part.bytes)}
            </span>
          ))}
        </div>
      )}
    </div>
  );
}

export interface RunManagementProps {
  workspaceId: string;
  workspaceName?: string;
  open: boolean;
  onClose: () => void;
  online?: boolean;
  onChanged?: (result: RunManageResult) => void;
}

export function RunManagement({
  workspaceId,
  workspaceName,
  open,
  onClose,
  online = true,
  onChanged,
}: RunManagementProps) {
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const [pinned, setPinned] = useState<string[]>([]);
  const [usage, setUsage] = useState<RunUsage[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [query, setQuery] = useState("");
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [sortMode, setSortMode] = useState<SortMode>("recent");
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [pendingRunIds, setPendingRunIds] = useState<Set<string>>(new Set());
  const [deleting, setDeleting] = useState(false);
  const [deletePreview, setDeletePreview] = useState<string[]>([]);

  const pinnedSet = useMemo(() => new Set(pinned), [pinned]);
  const usageById = useMemo(() => {
    const map = new Map<string, RunUsage>();
    for (const item of usage) map.set(item.runId, item);
    return map;
  }, [usage]);
  const runById = useMemo(() => new Map(runs.map(run => [run.runId, run])), [runs]);

  async function read(showLoading = true) {
    if (!open || !online || !workspaceId) return;
    if (showLoading) setLoading(true);
    setError("");
    try {
      const [runRows, managed] = await Promise.all([
        listRuns(workspaceId),
        manage(workspaceId, "list"),
      ]);
      setRuns(runRows);
      setPinned(managed.pinned ?? []);
      setUsage(managed.usage ?? []);
      setSelected(current => new Set([...current].filter(runId => managed.usage?.some(item => item.runId === runId))));
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      if (showLoading) setLoading(false);
    }
  }

  useEffect(() => {
    if (!open) return;
    setSelected(new Set());
    setDeletePreview([]);
    void read();
  }, [open, workspaceId, online]);

  const mergedRows = useMemo(() => {
    const knownIds = new Set(runs.map(run => run.runId));
    const merged = usage.map(item => ({
      usage: item,
      run: runById.get(item.runId),
      missing: !knownIds.has(item.runId),
    }));
    for (const run of runs) {
      if (!usageById.has(run.runId)) {
        merged.push({ usage: emptyUsage(run.runId), run, missing: false });
      }
    }
    return merged;
  }, [runs, usage, runById, usageById]);

  const rows = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return mergedRows.filter(item => {
      const run = item.run;
      if (statusFilter === "pinned" && !pinnedSet.has(item.usage.runId)) return false;
      if (statusFilter === "attention" && (!run || !isAttention(run))) return false;
      if (statusFilter === "passed" && run?.status !== "passed") return false;
      if (statusFilter === "failed" && !(run && ["failed", "unstable"].includes(run.status))) return false;
      if (statusFilter === "active" && !(run && ["queued", "running"].includes(run.status))) return false;
      if (!needle) return true;
      const haystack = [
        item.usage.runId,
        runTitle(run),
        run?.kind ?? "",
        run?.status ?? "",
        ...(run?.caseTitles ?? []),
        ...(run?.cases ?? []),
      ].join(" ").toLowerCase();
      return haystack.includes(needle);
    }).sort((left, right) => {
      if (sortMode === "largest") return right.usage.bytes - left.usage.bytes;
      const leftTime = runTime(left.run);
      const rightTime = runTime(right.run);
      return sortMode === "oldest" ? leftTime - rightTime : rightTime - leftTime;
    });
  }, [mergedRows, query, statusFilter, sortMode, pinnedSet]);

  const allFilteredSelected = rows.length > 0 && rows.every(item => selected.has(item.usage.runId));
  const selectedRows = rows.filter(item => selected.has(item.usage.runId));
  const totalBytes = totalUsage(usage);
  const aggregate = useMemo(() => {
    const result = emptyUsage("aggregate");
    for (const item of usage) {
      result.bytes += item.bytes;
      for (const type of USAGE_TYPES) result[type.key] += item[type.key];
    }
    return result;
  }, [usage]);
  const counts = useMemo(() => ({
    all: mergedRows.length,
    attention: mergedRows.filter(item => item.run && isAttention(item.run)).length,
    passed: mergedRows.filter(item => item.run?.status === "passed").length,
    failed: mergedRows.filter(item => item.run && ["failed", "unstable"].includes(item.run.status)).length,
    active: mergedRows.filter(item => item.run && ["queued", "running"].includes(item.run.status)).length,
    pinned: mergedRows.filter(item => pinnedSet.has(item.usage.runId)).length,
  }), [mergedRows, pinnedSet]);

  function toggle(runId: string, checked: boolean) {
    setSelected(current => {
      const next = new Set(current);
      if (checked) next.add(runId);
      else next.delete(runId);
      return next;
    });
  }

  function toggleAll(checked: boolean) {
    setSelected(checked ? new Set(rows.map(item => item.usage.runId)) : new Set());
  }

  async function togglePinned(row: { usage: RunUsage; run?: RunSummary }) {
    const runId = row.usage.runId;
    if (pendingRunIds.has(runId) || deleting) return;
    const nextPinned = !pinnedSet.has(runId);
    setPendingRunIds(current => new Set(current).add(runId));
    setPinned(current => nextPinned ? [...current, runId] : current.filter(item => item !== runId));
    try {
      const result = await manage(workspaceId, nextPinned ? "pin" : "unpin", [runId]);
      setPinned(result.pinned ?? []);
      onChanged?.(result);
      toast(nextPinned ? "已收藏，自动清理会保留该运行" : "已取消收藏", "ok");
    } catch (reason) {
      setPinned(current => nextPinned ? current.filter(item => item !== runId) : [...current, runId]);
      toast((nextPinned ? "收藏失败 · " : "取消收藏失败 · ") + messageOf(reason), "err");
    } finally {
      setPendingRunIds(current => {
        const next = new Set(current);
        next.delete(runId);
        return next;
      });
    }
  }

  function requestDelete(runIds: string[]) {
    if (!runIds.length || deleting) return;
    setDeletePreview(runIds);
  }

  async function confirmDelete() {
    if (!deletePreview.length || deleting) return;
    setDeleting(true);
    try {
      const result = await manage(workspaceId, "delete", deletePreview);
      const removed = new Set(result.removed ?? deletePreview);
      setUsage(current => current.filter(item => !removed.has(item.runId)));
      setRuns(current => current.filter(item => !removed.has(item.runId)));
      setPinned(result.pinned ?? []);
      setSelected(current => new Set([...current].filter(runId => !removed.has(runId))));
      setDeletePreview([]);
      onChanged?.(result);
      toast(`已删除 ${removed.size} 个运行`, "ok");
    } catch (reason) {
      toast("删除运行失败 · " + messageOf(reason), "err");
    } finally {
      setDeleting(false);
    }
  }

  const previewRows = deletePreview.map(runId => ({
    usage: usageById.get(runId) ?? emptyUsage(runId),
    run: runById.get(runId),
  }));
  const previewBytes = totalUsage(previewRows.map(item => item.usage));

  return (
    <Drawer
      open={open}
      onClose={() => { if (!deleting) onClose(); }}
      title={workspaceName ? `运行管理 · ${workspaceName}` : "运行管理"}
      width="min(920px, 100vw)"
      className="run-mgmt-drawer"
    >
      {!online ? (
        <EmptyState title="引擎未连接" description="连接引擎后可以筛选、收藏和删除运行产物。" />
      ) : loading && !usage.length ? (
        <Skeleton lines={10} />
      ) : error ? (
        <div className="run-mgmt-error" role="alert">
          <p>{error}</p>
          <Button size="sm" onClick={() => void read()}>重新读取</Button>
        </div>
      ) : (
        <div className="run-mgmt">
          <section className="run-mgmt-summary" aria-label="空间统计">
            <div>
              <span className="run-mgmt-summary-value">{formatBytes(totalBytes)}</span>
              <span className="run-mgmt-summary-label">{usage.length} 个运行产物</span>
            </div>
            <UsageBreakdown usage={aggregate} />
          </section>

          <div className="run-mgmt-toolbar">
            <label className="run-mgmt-search">
              <Search size={14} strokeWidth={1.75} aria-hidden="true" />
              <Input
                value={query}
                onChange={event => setQuery(event.target.value)}
                placeholder="搜索用例、运行 ID 或状态"
                aria-label="搜索运行产物"
              />
            </label>
            <SegmentedControl
              ariaLabel="运行筛选"
              value={statusFilter}
              onChange={value => setStatusFilter(value as StatusFilter)}
              items={[
                { id: "all", label: "全部" },
                { id: "attention", label: "需关注", count: counts.attention },
                { id: "failed", label: "失败", count: counts.failed },
                { id: "passed", label: "通过", count: counts.passed },
                { id: "active", label: "进行中", count: counts.active },
                { id: "pinned", label: "已收藏", count: counts.pinned },
              ]}
            />
            <select value={sortMode} aria-label="排序方式" onChange={event => setSortMode(event.target.value as SortMode)}>
              <option value="recent">最近优先</option>
              <option value="largest">空间最大</option>
              <option value="oldest">最早优先</option>
            </select>
            <Button variant="ghost" size="sm" icon={<RefreshCw size={15} strokeWidth={1.75} />} disabled={loading || deleting} onClick={() => void read()}>
              刷新
            </Button>
          </div>

          <div className="run-mgmt-batchbar">
            <label className="run-mgmt-checkall">
              <input
                type="checkbox"
                checked={allFilteredSelected}
                disabled={!rows.length || deleting}
                onChange={event => toggleAll(event.target.checked)}
              />
              <span>选择当前筛选</span>
            </label>
            <span className="run-mgmt-selection">
              已选 {selected.size} 个 · {formatBytes(totalUsage(selectedRows.map(item => item.usage)))}
            </span>
            <Button
              variant="danger"
              size="sm"
              icon={<Trash2 size={15} strokeWidth={1.75} />}
              disabled={!selected.size || deleting}
              onClick={() => requestDelete([...selected])}
            >
              删除所选
            </Button>
          </div>

          {!rows.length ? (
            <EmptyState
              title={query || statusFilter !== "all" ? "没有匹配的运行" : "没有运行产物"}
              description={query || statusFilter !== "all" ? "调整搜索或筛选条件。" : "运行结束后产生的截图、日志和流量会在这里统计。"}
            />
          ) : (
            <div className="run-mgmt-list" role="list" aria-label="运行产物列表">
              {rows.map(item => {
                const runId = item.usage.runId;
                const run = item.run;
                const isPinned = pinnedSet.has(runId);
                const busyRow = pendingRunIds.has(runId) || deleting;
                const statusMeta = run ? runStatus(run.status) : undefined;
                return (
                  <article className={"run-mgmt-row" + (selected.has(runId) ? " is-selected" : "")} key={runId}>
                    <label className="run-mgmt-select" aria-label={`选择运行 ${runId}`}>
                      <input
                        type="checkbox"
                        checked={selected.has(runId)}
                        disabled={busyRow}
                        onChange={event => toggle(runId, event.target.checked)}
                      />
                    </label>
                    <div className="run-mgmt-row-main">
                      <div className="run-mgmt-row-title">
                        <strong title={runTitle(run)}>{runTitle(run)}</strong>
                        {isPinned && <Badge tone="info">已收藏</Badge>}
                        {run?.evidenceIncomplete && <Badge tone="warn">缺证</Badge>}
                        {item.missing && <Badge tone="muted">历史外</Badge>}
                      </div>
                      <div className="run-mgmt-row-meta">
                        {statusMeta && <Badge tone={statusMeta.tone}>{statusMeta.label}</Badge>}
                        <span title={runId}>#{runId.slice(-6)}</span>
                        <span>{timeLabel(run?.startedAt ?? run?.createdAt)}</span>
                        <span>{formatDuration(run ? runDuration(run) : undefined)}</span>
                        {run?.devices.length ? <span>{run.devices.length} 台设备</span> : null}
                      </div>
                      <UsageBreakdown usage={item.usage} compact />
                    </div>
                    <strong className="run-mgmt-row-bytes">{formatBytes(item.usage.bytes)}</strong>
                    <div className="run-mgmt-row-actions">
                      <Button
                        variant="ghost"
                        size="sm"
                        aria-label={isPinned ? "取消收藏" : "收藏"}
                        title={isPinned ? "取消收藏" : "收藏后防自动清理"}
                        disabled={busyRow}
                        onClick={() => void togglePinned(item)}
                      >
                        <Star size={15} strokeWidth={1.75} fill={isPinned ? "currentColor" : "none"} />
                      </Button>
                      <Button
                        variant="ghost"
                        size="sm"
                        aria-label="删除运行"
                        title="删除运行"
                        disabled={busyRow}
                        onClick={() => requestDelete([runId])}
                      >
                        <Trash2 size={15} strokeWidth={1.75} />
                      </Button>
                    </div>
                  </article>
                );
              })}
            </div>
          )}
        </div>
      )}

      <Dialog
        open={deletePreview.length > 0}
        onClose={() => { if (!deleting) setDeletePreview([]); }}
        title="删除运行"
        footer={
          <>
            <Button variant="secondary" disabled={deleting} onClick={() => setDeletePreview([])}>取消</Button>
            <Button variant="danger" disabled={deleting} onClick={() => void confirmDelete()}>
              {deleting ? "删除中…" : `删除 ${deletePreview.length} 个运行`}
            </Button>
          </>
        }
      >
        <div className="run-mgmt-delete-preview">
          <p>
            将删除这些运行的截图、界面树、流量、日志和附件，预计释放 {formatBytes(previewBytes)}。该操作不会影响项目源码和用例文件。
          </p>
          <div className="run-mgmt-delete-list">
            {previewRows.map(item => (
              <div className="run-mgmt-delete-row" key={item.usage.runId}>
                <div>
                  <strong>{runTitle(item.run)}</strong>
                  <small>#{item.usage.runId.slice(-6)} · {timeLabel(item.run?.startedAt ?? item.run?.createdAt)}</small>
                </div>
                <span>{formatBytes(item.usage.bytes)}</span>
              </div>
            ))}
          </div>
        </div>
      </Dialog>
    </Drawer>
  );
}
