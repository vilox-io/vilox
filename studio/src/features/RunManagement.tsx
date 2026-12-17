import { useEffect, useMemo, useRef, useState } from "react";
import { RefreshCw, Search, Star, Trash2 } from "lucide-react";
import { call } from "../bridge";
import type { RunStorageUsage } from "../generated/protocol";
import {
  formatDuration,
  listRuns,
  runDuration,
  type RunSummary,
} from "../run-submission";
import { runStatus, type WorkspaceView } from "../studio-state";
import { Badge, Button, Dialog, Drawer, EmptyState, Input, SegmentedControl, Skeleton, toast } from "../ui";
import { listWorkspaceApplications } from "./workspace-management/app-management";
import "../styles/run-management.css";

export type RunUsage = RunStorageUsage;

interface RunManageResult {
  pinned: string[];
  removed: string[];
  usage: RunUsage[];
}

type ManagedRun = RunSummary & { workspaceId: string; appName: string };
type ManagedUsage = RunUsage & { workspaceId: string; appName: string };
type ManagedRow = {
  key: string;
  workspaceId: string;
  appName: string;
  usage: RunUsage;
  run?: ManagedRun;
  missing: boolean;
};

type ManagedAppOption = { key: string; appId: string; appName: string; packageIds?: string[] };

type RunManageAction = "list" | "pin" | "unpin" | "delete";

type StatusFilter = "all" | "attention" | "passed" | "failed" | "unverified" | "active" | "pinned";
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
  return ["failed", "unstable", "unverified", "blocked", "interrupted"].includes(run.status) || Boolean(run.evidenceIncomplete);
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

function scopeKey(workspaceId: string, runId: string) {
  return `${workspaceId}\u0000${runId}`;
}

function splitScopeKey(key: string) {
  const separator = key.indexOf("\u0000");
  return separator < 0
    ? { workspaceId: "", runId: key }
    : { workspaceId: key.slice(0, separator), runId: key.slice(separator + 1) };
}

function canonicalAppScope(facts: { appId?: string; appName?: string }, apps: readonly ManagedAppOption[]) {
  const ids = (facts.appId ?? "").split(",").map(value => value.trim()).filter(Boolean);
  if (ids.length) {
    const scopes = ids.map(id => {
      const byId = apps.find(app => app.appId === id);
      if (byId) return byId.key;
      const byPackage = apps.filter(app => app.packageIds?.includes(id));
      return byPackage.length === 1 ? byPackage[0].key : `id:${id}`;
    });
    const unique = [...new Set(scopes)].sort();
    return unique.length === 1 ? unique[0] : `ids:${unique.join(",")}`;
  }
  const name = (facts.appName ?? "").trim();
  if (!name) return "";
  const byName = apps.filter(app => app.appName === name);
  return byName.length === 1 ? byName[0].key : `name:${name}`;
}

function runMatchesApp(run: RunSummary, app: ManagedAppOption, apps: readonly ManagedAppOption[]) {
  const scopes = run.appIds?.length
    ? run.appIds.map(appId => canonicalAppScope({ appId }, apps))
    : (run.appName || "").split(" · ").filter(Boolean).map(appName => canonicalAppScope({ appName }, apps));
  return scopes.includes(app.key);
}

function workspaceAppOptions(workspace?: WorkspaceView): ManagedAppOption[] {
  if (!workspace) return [];
  const apps = new Map<string, ManagedAppOption>();
  for (const application of listWorkspaceApplications(workspace)) {
    const appId = application.id.trim();
    const appName = application.name.trim() || "未命名应用";
    const key = appId ? `id:${appId}` : `name:${appName}`;
    if (apps.has(key)) continue;
    apps.set(key, {
      key,
      appId,
      appName,
      packageIds: [...new Set(Object.values(application.targets).map(value => value.trim()).filter(Boolean))],
    });
  }
  return [...apps.values()];
}

function storageUsage(item: ManagedUsage): RunUsage {
  return {
    runId: item.runId,
    bytes: item.bytes,
    screenshots: item.screenshots,
    trees: item.trees,
    flows: item.flows,
    logs: item.logs,
    attachments: item.attachments,
    other: item.other,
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
  appFilters?: ManagedAppOption[];
  open: boolean;
  onClose: () => void;
  online?: boolean;
  onChanged?: (result: RunManageResult) => void;
}

export function RunManagement({
  workspaceId,
  workspaceName,
  appFilters,
  open,
  onClose,
  online = true,
  onChanged,
}: RunManagementProps) {
  const targets = useMemo(() => {
    return workspaceId ? [{ workspaceId, appName: workspaceName ?? "" }] : [];
  }, [workspaceId, workspaceName]);
  const targetsKey = targets.map(item => scopeKey(item.workspaceId, item.appName)).join("\n");
  const [runs, setRuns] = useState<ManagedRun[]>([]);
  const [pinned, setPinned] = useState<string[]>([]);
  const [usage, setUsage] = useState<ManagedUsage[]>([]);
  const [workspaceApps, setWorkspaceApps] = useState<ManagedAppOption[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [query, setQuery] = useState("");
  const [appFilter, setAppFilter] = useState("all");
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [sortMode, setSortMode] = useState<SortMode>("recent");
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [pendingRunIds, setPendingRunIds] = useState<Set<string>>(new Set());
  const [deleting, setDeleting] = useState(false);
  const [deletePreview, setDeletePreview] = useState<string[]>([]);
  const readVersion = useRef(0);

  const filterOptions = useMemo(() => {
    if (appFilters?.length) return appFilters;
    const apps = new Map<string, ManagedAppOption>();
    for (const app of workspaceApps) apps.set(app.key, app);
    const add = (appId: string, appName: string) => {
      const key = appId ? `id:${appId}` : `name:${appName}`;
      if (!apps.has(key)) {
        apps.set(key, { key, appId, appName: appName || "未命名应用" });
      }
    };
    for (const run of runs) {
      const ids = (run.appIds ?? []).map(id => id.trim()).filter(Boolean);
      const names = (run.appName || "").split(" · ").filter(Boolean);
      if (ids.length) {
        ids.forEach((id, index) => {
          const existing = canonicalAppScope({ appId: id }, [...apps.values()]);
          if (apps.has(existing)) return;
          add(id, names.length === ids.length ? names[index] : names[0] || "未命名应用");
        });
      } else {
        const fallbackNames = names.length ? names : [workspaceName || "未命名应用"];
        for (const appName of fallbackNames) {
          const existing = canonicalAppScope({ appName }, [...apps.values()]);
          if (!apps.has(existing)) add("", appName);
        }
      }
    }
    return [...apps.values()].sort((left, right) => left.appName.localeCompare(right.appName, "zh-Hans-CN"));
  }, [appFilters, runs, workspaceApps, workspaceName]);

  const pinnedSet = useMemo(() => new Set(pinned), [pinned]);
  const usageById = useMemo(() => {
    const map = new Map<string, ManagedUsage>();
    for (const item of usage) map.set(scopeKey(item.workspaceId, item.runId), item);
    return map;
  }, [usage]);
  const runById = useMemo(
    () => new Map(runs.map(run => [scopeKey(run.workspaceId, run.runId), run])),
    [runs],
  );
  async function read(showLoading = true) {
    if (!open || !online || !targets.length) return;
    const version = ++readVersion.current;
    if (showLoading) setLoading(true);
    setError("");
    try {
      const workspaceAppsRequest = appFilters?.length
        ? Promise.resolve<ManagedAppOption[]>([])
        : call("workspace.list", "", {})
          .then(values => workspaceAppOptions(values.find(item => item.workspaceId === workspaceId)))
          .catch(() => []);
      const [results, discoveredApps] = await Promise.all([
        Promise.all(targets.map(async target => {
          const [runRows, managed] = await Promise.all([
            listRuns(target.workspaceId),
            manage(target.workspaceId, "list"),
          ]);
          return { target, runRows, managed };
        })),
        workspaceAppsRequest,
      ]);
      if (version !== readVersion.current) return;
      if (!appFilters?.length) setWorkspaceApps(discoveredApps);
      const nextRuns = [...new Map(results.flatMap(({ target, runRows }) => runRows.map(run => {
        const row: ManagedRun = {
          ...run,
          workspaceId: target.workspaceId,
          appName: run.appName || target.appName || "未命名应用",
        };
        return [scopeKey(row.workspaceId, row.runId), row] as const;
      }))).values()];
      const nextUsage = [...new Map(results.flatMap(({ target, managed }) =>
        (managed.usage ?? []).map(item => {
          const row: ManagedUsage = {
            ...item,
            workspaceId: target.workspaceId,
            appName: target.appName || "未命名应用",
          };
          return [scopeKey(row.workspaceId, row.runId), row] as const;
        }))).values()];
      const nextPinned = results.flatMap(({ target, managed }) =>
        (managed.pinned ?? []).map(runId => scopeKey(target.workspaceId, runId)));
      setRuns(nextRuns);
      setPinned(nextPinned);
      setUsage(nextUsage);
      const usageKeys = new Set(nextUsage.map(item => scopeKey(item.workspaceId, item.runId)));
      setSelected(current => new Set([...current].filter(key => usageKeys.has(key))));
    } catch (reason) {
      if (version === readVersion.current) setError(messageOf(reason));
    } finally {
      if (version === readVersion.current && showLoading) setLoading(false);
    }
  }

  useEffect(() => {
    readVersion.current++;
    if (!open) return;
    setRuns([]);
    setPinned([]);
    setUsage([]);
    setWorkspaceApps([]);
    setError("");
    setSelected(new Set());
    setDeletePreview([]);
    setAppFilter("all");
    void read();
    return () => {
      readVersion.current++;
    };
  }, [open, targetsKey, online]);

  useEffect(() => {
    if (appFilter !== "all" && !filterOptions.some(item => item.key === appFilter)) {
      setAppFilter("all");
    }
  }, [appFilter, filterOptions]);

  useEffect(() => {
    setSelected(new Set());
  }, [appFilter]);

  const mergedRows = useMemo(() => {
    const knownKeys = new Set(runs.map(run => scopeKey(run.workspaceId, run.runId)));
    const merged: ManagedRow[] = [...usageById.values()].map(item => {
      const key = scopeKey(item.workspaceId, item.runId);
      const run = runById.get(key);
      return {
        key,
        workspaceId: item.workspaceId,
        appName: run?.appName || item.appName || "未命名应用",
        usage: item,
        run,
        missing: !knownKeys.has(key),
      };
    });
    for (const run of runs) {
      const key = scopeKey(run.workspaceId, run.runId);
      if (!usageById.has(key)) {
        merged.push({
          key,
          workspaceId: run.workspaceId,
          appName: run.appName || "未命名应用",
          usage: emptyUsage(run.runId),
          run,
          missing: false,
        });
      }
    }
    return merged;
  }, [runs, usage, runById, usageById]);

  const appRows = useMemo(() => {
    if (appFilter === "all") return mergedRows;
    const selected = filterOptions.find(item => item.key === appFilter);
    if (!selected) return [];
    return mergedRows.filter(item => {
      if (item.run) return runMatchesApp(item.run, selected, filterOptions);
      return canonicalAppScope({ appName: item.appName }, filterOptions) === selected.key;
    });
  }, [mergedRows, appFilter, filterOptions]);
  const scopedUsage = useMemo(
    () => appRows.map(item => usageById.get(item.key)).filter((item): item is ManagedUsage => Boolean(item)),
    [appRows, usageById],
  );

  const rows = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return appRows.filter(item => {
      const run = item.run;
      if (statusFilter === "pinned" && !pinnedSet.has(item.key)) return false;
      if (statusFilter === "attention" && (!run || !isAttention(run))) return false;
      if (statusFilter === "passed" && run?.status !== "passed") return false;
      if (statusFilter === "failed" && !(run && ["failed", "unstable"].includes(run.status))) return false;
      if (statusFilter === "unverified" && run?.status !== "unverified") return false;
      if (statusFilter === "active" && !(run && ["queued", "running"].includes(run.status))) return false;
      if (!needle) return true;
      const haystack = [
        item.usage.runId,
        item.appName,
        ...(run?.appIds ?? []),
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
  }, [appRows, query, statusFilter, sortMode, pinnedSet]);

  const allFilteredSelected = rows.length > 0 && rows.every(item => selected.has(item.key));
  const selectedRows = rows.filter(item => selected.has(item.key));
  const totalBytes = totalUsage(scopedUsage);
  const aggregate = useMemo(() => {
    const result = emptyUsage("aggregate");
    for (const item of scopedUsage) {
      result.bytes += item.bytes;
      for (const type of USAGE_TYPES) result[type.key] += item[type.key];
    }
    return result;
  }, [scopedUsage]);
  const counts = useMemo(() => ({
    all: appRows.length,
    attention: appRows.filter(item => item.run && isAttention(item.run)).length,
    passed: appRows.filter(item => item.run?.status === "passed").length,
    failed: appRows.filter(item => item.run && ["failed", "unstable"].includes(item.run.status)).length,
    unverified: appRows.filter(item => item.run?.status === "unverified").length,
    active: appRows.filter(item => item.run && ["queued", "running"].includes(item.run.status)).length,
    pinned: appRows.filter(item => pinnedSet.has(item.key)).length,
  }), [appRows, pinnedSet]);

  function toggle(key: string, checked: boolean) {
    setSelected(current => {
      const next = new Set(current);
      if (checked) next.add(key);
      else next.delete(key);
      return next;
    });
  }

  function toggleAll(checked: boolean) {
    setSelected(checked ? new Set(rows.map(item => item.key)) : new Set());
  }

  async function togglePinned(row: ManagedRow) {
    const { workspaceId: rowWorkspaceId, key } = row;
    const runId = row.usage.runId;
    if (pendingRunIds.has(key) || deleting) return;
    const nextPinned = !pinnedSet.has(key);
    setPendingRunIds(current => new Set(current).add(key));
    setPinned(current => nextPinned ? [...current, key] : current.filter(item => item !== key));
    try {
      const result = await manage(rowWorkspaceId, nextPinned ? "pin" : "unpin", [runId]);
      const prefix = rowWorkspaceId + "\u0000";
      setPinned(current => [
        ...current.filter(item => !item.startsWith(prefix)),
        ...(result.pinned ?? []).map(id => scopeKey(rowWorkspaceId, id)),
      ]);
      onChanged?.(result);
      toast(nextPinned ? "已收藏，自动清理会保留该运行" : "已取消收藏", "ok");
    } catch (reason) {
      setPinned(current => nextPinned ? current.filter(item => item !== key) : [...current, key]);
      toast((nextPinned ? "收藏失败 · " : "取消收藏失败 · ") + messageOf(reason), "err");
    } finally {
      setPendingRunIds(current => {
        const next = new Set(current);
        next.delete(key);
        return next;
      });
    }
  }

  function requestDelete(keys: string[]) {
    if (!keys.length || deleting) return;
    setDeletePreview(keys);
  }

  async function confirmDelete() {
    if (!deletePreview.length || deleting) return;
    setDeleting(true);
    try {
      const grouped = new Map<string, string[]>();
      for (const key of deletePreview) {
        const { workspaceId: owner, runId } = splitScopeKey(key);
        if (!owner) continue;
        const runIds = grouped.get(owner) ?? [];
        runIds.push(runId);
        grouped.set(owner, runIds);
      }
      const results = await Promise.all([...grouped.entries()].map(async ([owner, runIds]) => ({
        workspaceId: owner,
        runIds,
        result: await manage(owner, "delete", runIds),
      })));
      const removedKeys = new Set<string>();
      const removedRunIds: string[] = [];
      let nextPinned = pinned;
      for (const { workspaceId: owner, runIds, result } of results) {
        const removedHere = result.removed ?? runIds;
        for (const runId of removedHere) {
          removedKeys.add(scopeKey(owner, runId));
          removedRunIds.push(runId);
        }
        const prefix = owner + "\u0000";
        nextPinned = [
          ...nextPinned.filter(key => !key.startsWith(prefix)),
          ...(result.pinned ?? []).map(id => scopeKey(owner, id)),
        ];
      }
      const remainingUsage = usage.filter(item => !removedKeys.has(scopeKey(item.workspaceId, item.runId)));
      setUsage(remainingUsage);
      setRuns(current => current.filter(item => !removedKeys.has(scopeKey(item.workspaceId, item.runId))));
      setPinned(nextPinned);
      setSelected(current => new Set([...current].filter(key => !removedKeys.has(key))));
      setDeletePreview([]);
      onChanged?.({
        pinned: nextPinned.flatMap(key => {
          const split = splitScopeKey(key);
          return split.workspaceId === workspaceId ? [split.runId] : [];
        }),
        removed: removedRunIds,
        usage: remainingUsage.map(storageUsage),
      });
      toast(`已删除 ${removedKeys.size} 个运行`, "ok");
    } catch (reason) {
      toast("删除运行失败 · " + messageOf(reason), "err");
    } finally {
      setDeleting(false);
    }
  }

  const previewRows = deletePreview.map(key => {
    const { workspaceId: owner, runId } = splitScopeKey(key);
    const matchedUsage = usageById.get(key);
    const usage = matchedUsage ?? emptyUsage(runId);
    const run = runById.get(key);
    return {
      key,
      workspaceId: owner,
      appName: run?.appName || matchedUsage?.appName || "未命名应用",
      usage,
      run,
    };
  });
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
              <span className="run-mgmt-summary-label">{scopedUsage.length} 个运行产物</span>
            </div>
            <UsageBreakdown usage={aggregate} />
          </section>

          <div className="run-mgmt-toolbar">
            <label className="run-mgmt-search">
              <Search size={14} strokeWidth={1.75} aria-hidden="true" />
              <Input
                value={query}
                onChange={event => setQuery(event.target.value)}
                placeholder="搜索用例、应用或运行 ID"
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
                { id: "unverified", label: "无法判定", count: counts.unverified },
                { id: "active", label: "进行中", count: counts.active },
                { id: "pinned", label: "已收藏", count: counts.pinned },
              ]}
            />
            <div style={{ display: "flex", alignItems: "center", gap: "var(--s2)", minWidth: 0 }}>
              <select value={sortMode} aria-label="排序方式" onChange={event => setSortMode(event.target.value as SortMode)}>
                <option value="recent">最近优先</option>
                <option value="largest">空间最大</option>
                <option value="oldest">最早优先</option>
              </select>
              {filterOptions.length > 0 && (
                <select
                  value={appFilter}
                  aria-label="按应用筛选"
                  onChange={event => setAppFilter(event.target.value)}
                >
                  <option value="all">全部应用</option>
                  {filterOptions.map(item => (
                    <option key={item.key} value={item.key}>{item.appName}</option>
                  ))}
                </select>
              )}
            </div>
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
              title={query || statusFilter !== "all" || appFilter !== "all" ? "没有匹配的运行" : "没有运行产物"}
              description={query || statusFilter !== "all" || appFilter !== "all"
                ? "调整搜索或筛选条件。"
                : "运行结束后产生的截图、日志和流量会在这里统计。"}
            />
          ) : (
            <div className="run-mgmt-list" role="list" aria-label="运行产物列表">
              {rows.map(item => {
                const runId = item.usage.runId;
                const run = item.run;
                const isPinned = pinnedSet.has(item.key);
                const busyRow = pendingRunIds.has(item.key) || deleting;
                const statusMeta = run ? runStatus(run.status) : undefined;
                return (
                  <article className={"run-mgmt-row" + (selected.has(item.key) ? " is-selected" : "")} key={item.key}>
                    <label className="run-mgmt-select" aria-label={`选择运行 ${runId}`}>
                      <input
                        type="checkbox"
                        checked={selected.has(item.key)}
                        disabled={busyRow}
                        onChange={event => toggle(item.key, event.target.checked)}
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
                        <Badge tone="muted">{item.appName}</Badge>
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
                        onClick={() => requestDelete([item.key])}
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
              <div className="run-mgmt-delete-row" key={item.key}>
                <div>
                  <strong>{runTitle(item.run)}</strong>
                  <small>{item.appName} · #{item.usage.runId.slice(-6)} · {timeLabel(item.run?.startedAt ?? item.run?.createdAt)}</small>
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
