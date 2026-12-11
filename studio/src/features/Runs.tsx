import { useEffect, useMemo, useRef, useState } from "react";
import {
  ChevronDown,
  ChevronRight,
  Download,
  GitCompare,
  Link2,
  MoreHorizontal,
  Plus,
  RotateCcw,
  Search,
  SquareCode,
  TriangleAlert,
  X,
} from "lucide-react";
import { runUpdatedCell } from "../bridge";
import { useStudio } from "../StudioContext";
import { uploadEngineFile } from "../engine-upload";
import { caseApi } from "./cases/api";
import {
  type CaseSummary,
  type DeviceLike,
  type RunCell,
  type RunAttachment,
  type RunFlow,
  type RunGet,
  type RunPlan,
  type RunResult,
  type RunStep,
  type RunSummary,
  cancelRun,
  caseFileName,
  cellDirectory,
  cellKey,
  deviceName,
  exportRun,
  formatDuration,
  getRun,
  importRun,
  isRunActive,
  listCases,
  listRuns,
  rerunRun,
  runCaseIds,
  runDeviceIds,
  runDuration,
  runFilePath,
  runStartedAt,
} from "../run-submission";
import { deviceSummaryLine, platformLabel } from "../device-display";
import { downloadEngineFile, fileName, readEngineText } from "../report-download";
import {
  Badge,
  Banner,
  Button,
  Dialog,
  Drawer,
  EmptyState,
  Menu,
  PageHeader,
  Skeleton,
  StatStrip,
  Tabs,
  toast,
} from "../ui";
import { LiveRun, RunStats, RunStatusBadge, countCells } from "./LiveRun";
import { AssertionSummary, RunTrace, useEngineFile } from "./RunTrace";
import { CodeView } from "./cases/CodeView";
import { RunBindingsDrawer } from "./cases/RunBindingsDrawer";
import { RunAttachments } from "./RunAttachments";
import { ReportAppReceipts } from "./ReportAppReceipts";
import { ReportDeviceSnapshots } from "./ReportDeviceSnapshots";
import { RunComparison } from "./RunComparison";
import { RunLauncher } from "./RunLauncher";
import { FlowInspector } from "./mock/FlowInspector";
import type { CaptureFlowSummary } from "./mock/rpc";
import "../styles/runs.css";

type DetailTab = "steps" | "screenshot" | "tree" | "logs" | "flows";

type RunGroup = {
  root: RunSummary;
  children: RunSummary[];
};

type MatrixRow = {
  caseId: string;
  path?: string;
  title: string;
  cells: Record<string, RunCell | undefined>;
};

type MatrixGroup = {
  path: string;
  rows: MatrixRow[];
  passed: number;
  failed: number;
  total: number;
};

function formatWhen(value?: string) {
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

function relativeWhen(value?: string) {
  if (!value) return "—";
  const parsed = Date.parse(value);
  if (!Number.isFinite(parsed)) return "—";
  const seconds = Math.max(0, Math.floor((Date.now() - parsed) / 1000));
  if (seconds < 60) return "刚刚";
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分钟前`;
  if (seconds < 86_400) return `${Math.floor(seconds / 3600)} 小时前`;
  if (seconds < 604_800) return `${Math.floor(seconds / 86_400)} 天前`;
  return formatWhen(value);
}

function activityTime(run: RunSummary) {
  return Date.parse(run.finishedAt ?? run.startedAt ?? run.createdAt ?? "") || 0;
}

function rerunResolution(run: RunSummary) {
  return run.rerunResolution;
}

function recoveredRerunLabel(run: RunSummary) {
  const resolution = rerunResolution(run);
  if (!resolution || run.status !== "failed"
    || resolution.recoveredFailures === 0
    || resolution.recoveredFailures === resolution.originalFailures) return "";
  return `补过 ${resolution.recoveredFailures}/${resolution.originalFailures}`;
}

function originalFailureLabel(run: RunSummary) {
  const resolution = rerunResolution(run);
  if (!resolution || run.status !== "failed") return "";
  return `首跑失败 ${resolution.originalFailures}`;
}

function resolutionSummaryLabel(resolution?: RunSummary["rerunResolution"]) {
  if (!resolution) return "";
  if (resolution.status === "passed") {
    return `复跑通过 ${resolution.recoveredFailures}/${resolution.originalFailures}`;
  }
  if (resolution.recoveredFailures === 0) {
    return `复跑未恢复 0/${resolution.originalFailures}`;
  }
  return `复跑补过 ${resolution.recoveredFailures}/${resolution.originalFailures}`;
}

function runKindLabel(kind?: string) {
  if (kind === "qualify" || kind === "qualification") return "资格验证";
  if (kind === "regression") return "回归运行";
  return "运行";
}

function runOrderLabel(order?: string) {
  if (order && order !== "random" && order !== "sequential") return order;
  return order === "random" ? "设备内随机" : "设备内顺序";
}

function CaptureCleanupMarker({ errors }: { errors?: RunSummary["captureCleanupErrors"] }) {
  if (!errors || !Object.keys(errors).length) return null;
  return (
    <span
      className="s4-history-cleanup-warning"
      role="img"
      aria-label="抓包清理异常"
      title="抓包清理异常"
    >
      <TriangleAlert size={13} strokeWidth={1.75} />
    </span>
  );
}

function summaryTitle(titles: string[]) {
  if (!titles.length) return "未记录用例";
  if (titles.length <= 2) return titles.join("、");
  return `${titles[0]} 等 ${titles.length} 个用例`;
}

function groupsOf(runs: RunSummary[]) {
  const byId = new Map(runs.map(run => [run.runId, run]));
  const groups = new Map<string, RunGroup>();
  for (const run of runs) {
    let root = run;
    const seen = new Set<string>();
    while (root.rerunOf && byId.has(root.rerunOf) && !seen.has(root.runId)) {
      seen.add(root.runId);
      root = byId.get(root.rerunOf)!;
    }
    const group = groups.get(root.runId) ?? { root, children: [] };
    if (run.runId !== root.runId) group.children.push(run);
    groups.set(root.runId, group);
  }
  return [...groups.values()]
    .map(group => ({
      ...group,
      children: group.children.sort((a, b) => activityTime(b) - activityTime(a)),
    }))
    .sort((a, b) => Math.max(activityTime(b.root), ...b.children.map(activityTime)) -
      Math.max(activityTime(a.root), ...a.children.map(activityTime)));
}

function groupRootId(runId: string, groups: RunGroup[]) {
  return groups.find(group => group.root.runId === runId || group.children.some(run => run.runId === runId))
    ?.root.runId ?? "";
}

function caseTitle(caseId: string, caseIndex: Map<string, CaseSummary>) {
  return caseIndex.get(caseId)?.title || caseFileName(caseId);
}

function plannedCase(run: RunPlan | undefined, caseId: string) {
  return run?.cases?.find(item => typeof item !== "string" &&
    (item.caseId === caseId || item.path === caseId));
}

function runCaseTitle(run: RunPlan | undefined, caseId: string, caseIndex: Map<string, CaseSummary>) {
  const planned = plannedCase(run, caseId);
  return planned && typeof planned !== "string" && planned.title
    ? planned.title
    : caseTitle(caseId, caseIndex);
}

function runTitles(run: RunPlan | RunSummary, caseIndex: Map<string, CaseSummary>) {
  if ("caseTitles" in run && run.caseTitles?.length) return run.caseTitles;
  return (run.cases ?? []).map(item => typeof item === "string"
    ? caseTitle(item, caseIndex)
    : item.title || caseTitle(item.path, caseIndex));
}

function cellDurationLabel(cell: Pick<RunCell, "status" | "durationMs">) {
  if (cell.status === "queued" || cell.status === "running") return "—";
  return formatDuration(cell.durationMs);
}

function buildMatrix(
  run: RunPlan | undefined,
  result: RunResult | null | undefined,
  caseIndex: Map<string, CaseSummary>,
) {
  if (!run) return { rows: [] as MatrixRow[], deviceIds: [] as string[], cells: [] as RunCell[] };
  const resultCells = result?.cells ?? [];
  const plannedCells = run.cells?.filter(cell => cell.caseId && cell.deviceId) ?? [];
  const plannedKeys = plannedCells.length
    ? new Set(plannedCells.map(cell => cellKey(cell.caseId, cell.deviceId)))
    : null;
  const latestResults = new Map<string, RunCell>();
  for (const cell of resultCells) latestResults.set(cellKey(cell.caseId, cell.deviceId), cell);
  const planOrder = new Map<string, number>();
  runCaseIds(run).forEach((caseId, index) => {
    if (!planOrder.has(caseId)) planOrder.set(caseId, index);
  });
  const caseIds = [...new Set([
    ...(plannedCells.length ? plannedCells.map(cell => cell.caseId) : runCaseIds(run)),
    ...resultCells.map(cell => cell.caseId),
  ])].sort((left, right) => {
    const leftIndex = planOrder.get(left);
    const rightIndex = planOrder.get(right);
    if (leftIndex !== undefined && rightIndex !== undefined) return leftIndex - rightIndex;
    if (leftIndex !== undefined) return -1;
    if (rightIndex !== undefined) return 1;
    return 0;
  });
  const deviceIds = [...new Set([
    ...(plannedCells.length ? plannedCells.map(cell => cell.deviceId) : runDeviceIds(run)),
    ...resultCells.map(cell => cell.deviceId),
  ])];
  const missingStatus = isRunActive(run.status) ? "queued" : run.status === "cancelled" ? "cancelled" : "skipped";
  const rows = caseIds.map(caseId => {
    const cells: Record<string, RunCell | undefined> = {};
    for (const deviceId of deviceIds) {
      const key = cellKey(caseId, deviceId);
      if (plannedKeys && !plannedKeys.has(key) && !latestResults.has(key)) continue;
      cells[deviceId] = latestResults.get(key) ?? { caseId, deviceId, status: missingStatus, durationMs: 0, failedStep: 0 };
    }
    const result = resultCells.find(cell => cell.caseId === caseId);
    const planned = plannedCase(run, caseId);
    const title = result?.title || runCaseTitle(run, caseId, caseIndex);
    const casePath = result?.casePath
      || (planned && typeof planned !== "string" ? planned.path : caseId.split("#")[0]);
    return { caseId, path: casePath, title, cells };
  });
  return {
    rows,
    deviceIds,
    cells: rows.flatMap(row => deviceIds.map(deviceId => row.cells[deviceId]))
      .filter((cell): cell is RunCell => Boolean(cell)),
  };
}

function parseJsonLines<T>(text: string) {
  const values: T[] = [];
  for (const line of text.split(/\r?\n/)) {
    if (!line.trim()) continue;
    try {
      values.push(JSON.parse(line) as T);
    } catch {
      // A live file can end in a partially written line.
    }
  }
  return values;
}

function flowId(flow: RunFlow) {
  return flow.id ?? flow.flowId ?? "";
}

function runFlowSummary(flow: RunFlow): CaptureFlowSummary {
  return {
    ...flow,
    flowId: flowId(flow),
    method: flow.method ?? flow.methodPreview ?? "REQ",
    url: flow.url ?? flow.urlPreview ?? [flow.host, flow.path].filter(Boolean).join(""),
    status: flow.status === undefined || !Number.isFinite(Number(flow.status)) ? undefined : Number(flow.status),
    at: flow.at ?? "",
    sourceLevel: flow.sourceLevel ?? "",
    sizeBytes: flow.sizeBytes ?? flow.size,
    urlTruncated: flow.urlTruncated ?? false,
    methodTruncated: flow.methodTruncated ?? false,
    ruleIdTruncated: flow.ruleIdTruncated ?? false,
  };
}

function flowHost(flow: RunFlow) {
  if (flow.host) return flow.host;
  try {
    return new URL(flow.url ?? "").host;
  } catch {
    return flow.url ?? "请求";
  }
}

function flowPath(flow: RunFlow) {
  if (flow.path) return flow.path;
  try {
    const url = new URL(flow.url ?? "");
    return url.pathname + url.search;
  } catch {
    return "";
  }
}

function flowTone(status?: number | string) {
  const code = Number(status);
  if (Number.isFinite(code)) {
    if (code >= 200 && code < 300) return "ok" as const;
    if (code >= 400) return "err" as const;
  }
  return "muted" as const;
}

function RunHistory({
  groups,
  selectedRunId,
  onSelect,
  caseIndex,
  loading,
  error,
  query,
  setQuery,
  onNew,
  canCreate,
  emptyDescription,
}: {
  groups: RunGroup[];
  selectedRunId: string;
  onSelect: (runId: string) => void;
  caseIndex: Map<string, CaseSummary>;
  loading: boolean;
  error: string;
  query: string;
  setQuery: (value: string) => void;
  onNew: () => void;
  canCreate: boolean;
  emptyDescription: string;
}) {
  const selectedRoot = groupRootId(selectedRunId, groups);
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set(selectedRoot ? [selectedRoot] : []));
  useEffect(() => {
    if (!selectedRoot) return;
    setExpanded(current => current.has(selectedRoot) ? current : new Set(current).add(selectedRoot));
  }, [selectedRoot]);
  return (
    <aside className="s4-runs-history s4-runs-pane" aria-label="运行历史">
      <div className="s4-pane-head">
        <span className="s4-pane-title">运行历史</span>
        <span className="s4-pane-count">{groups.reduce((total, group) => total + group.children.length + 1, 0)}</span>
      </div>
      <div className="s4-history-search">
        <label className="s4-search">
          <Search size={14} strokeWidth={1.75} aria-hidden="true" />
          <input
            value={query}
            onChange={event => setQuery(event.target.value)}
            placeholder="搜索用例或运行"
            aria-label="搜索运行"
          />
        </label>
      </div>
      <div className="s4-runs-scroll s4-history-scroll">
        {loading && !groups.length ? (
          <div className="s4-pane-pad"><Skeleton lines={7} /></div>
        ) : error ? (
          <p className="s4-inline-error s4-pane-pad" role="alert">{error}</p>
        ) : !groups.length ? (
          <EmptyState
            title={query ? "没有匹配的运行" : canCreate ? "还没有运行" : "运行记录暂不可用"}
            description={query ? "换一个用例名或运行 ID 试试。" : emptyDescription}
            action={query || !canCreate ? undefined : <Button variant="secondary" size="sm" icon={<Plus size={16} strokeWidth={1.75} />} onClick={onNew}>新建运行</Button>}
          />
        ) : groups.map(group => {
          const open = expanded.has(group.root.runId);
          const titles = runTitles(group.root, caseIndex);
          const children = group.children;
          const resolution = rerunResolution(group.root);
          const recovered = group.root.status === "failed" && resolution?.status === "passed";
          const recoveredLabel = recoveredRerunLabel(group.root);
          const originalLabel = originalFailureLabel(group.root);
          return (
            <div className="s4-history-group" key={group.root.runId}>
              <div className="s4-history-row-wrap">
                <button
                  type="button"
                  className={"s4-history-row" + (selectedRunId === group.root.runId ? " is-selected" : "")}
                  onClick={() => onSelect(group.root.runId)}
                >
                  <div className="s4-history-row-top">
                    <span style={{ display: "inline-flex", alignItems: "center", gap: "var(--s1)", minWidth: 0 }}>
                      <RunStatusBadge
                        status={recovered ? "passed" : group.root.status}
                        label={recovered ? "复跑通过" : undefined}
                        dot
                      />
                      {originalLabel && <Badge tone="err">{originalLabel}</Badge>}
                      {recoveredLabel && <Badge tone="warn">{recoveredLabel}</Badge>}
                    </span>
                    <span className="s4-history-time">{relativeWhen(runStartedAt(group.root))}</span>
                  </div>
                  <span className="s4-history-title">
                    <strong title={summaryTitle(titles)}>{summaryTitle(titles)}</strong>
                    <CaptureCleanupMarker errors={group.root.captureCleanupErrors} />
                  </span>
                  <span className="s4-history-meta" title={`${runKindLabel(group.root.kind)} · ${formatDuration(runDuration(group.root))}`}>
                    {runKindLabel(group.root.kind)}
                    {" · "}
                    {formatDuration(runDuration(group.root))}
                    {runDeviceIds(group.root).length ? ` · ${runDeviceIds(group.root).length} 台设备` : ""}
                    {children.length ? ` · ${children.length} 次复现` : ""}
                  </span>
                </button>
                {!!children.length && (
                  <button
                    type="button"
                    className="s4-history-toggle"
                    aria-label={open ? "收起复现记录" : "展开复现记录"}
                    aria-expanded={open}
                    onClick={() => setExpanded(current => {
                      const next = new Set(current);
                      if (next.has(group.root.runId)) next.delete(group.root.runId);
                      else next.add(group.root.runId);
                      return next;
                    })}
                  >
                    {open ? <ChevronDown size={14} strokeWidth={1.75} /> : <ChevronRight size={14} strokeWidth={1.75} />}
                  </button>
                )}
              </div>
              {open && children.map(child => (
                <button
                  type="button"
                  className={"s4-history-row s4-history-child" + (selectedRunId === child.runId ? " is-selected" : "")}
                  key={child.runId}
                  onClick={() => onSelect(child.runId)}
                >
                  <div className="s4-history-row-top">
                    <RunStatusBadge status={child.status} dot />
                    <span className="s4-history-time">{relativeWhen(runStartedAt(child))}</span>
                  </div>
                  <span className="s4-history-title">
                    <strong>复现 {child.runId.slice(0, 8)}</strong>
                    <CaptureCleanupMarker errors={child.captureCleanupErrors} />
                  </span>
                  <span className="s4-history-meta">{formatDuration(runDuration(child))}</span>
                </button>
              ))}
            </div>
          );
        })}
      </div>
    </aside>
  );
}

function ResultMatrix({
  rows,
  deviceIds,
  devices,
  selectedKey,
  onSelect,
  onShowSource,
}: {
  rows: MatrixRow[];
  deviceIds: string[];
  devices: readonly DeviceLike[];
  selectedKey: string;
  onSelect: (cell: RunCell) => void;
  onShowSource: (path: string) => void;
}) {
  /* 矩阵按测试文件分组：一个文件一段，段头可折叠。
     宽表格不用 table 布局（首列会被压扁），改用 CSS grid +  sticky
     首列，横向滚动时用例标题始终钉在左边。 */
  const groups = useMemo<MatrixGroup[]>(() => {
    const order: string[] = [];
    const byPath = new Map<string, MatrixRow[]>();
    for (const row of rows) {
      const path = row.path || row.caseId.split("#")[0];
      if (!byPath.has(path)) {
        byPath.set(path, []);
        order.push(path);
      }
      byPath.get(path)!.push(row);
    }
    return order.map(path => {
      const groupRows = byPath.get(path)!;
      let passed = 0;
      let failed = 0;
      let total = 0;
      for (const row of groupRows) {
        for (const deviceId of deviceIds) {
          const cell = row.cells[deviceId];
          if (!cell) continue;
          total += 1;
          if (cell.status === "passed") passed += 1;
          if (cell.status === "failed") failed += 1;
        }
      }
      return { path, rows: groupRows, passed, failed, total };
    });
  }, [rows, deviceIds]);

  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(new Set());
  const toggleGroup = (path: string) => {
    setCollapsed(current => {
      const next = new Set(current);
      if (next.has(path)) next.delete(path);
      else next.add(path);
      return next;
    });
  };

  if (!rows.length) {
    return <EmptyState title="还没有结果格" description="这次运行还没有结果格。" />;
  }

  const template = `240px repeat(${deviceIds.length}, 168px)`;

  return (
    <div className="s4-matrix" role="table" aria-label="用例结果矩阵" style={{ ["--s4-matrix-cols" as string]: template }}>
      <div className="s4-matrix-head" role="row">
        <div className="s4-matrix-head-cell s4-matrix-sticky" role="columnheader">用例</div>
        {deviceIds.map(deviceId => (
          <div className="s4-matrix-head-cell" role="columnheader" key={deviceId} title={deviceId}>
            <span className="s4-device-column">
              <strong>{deviceName(deviceId, devices)}</strong>
              <small>{deviceSummaryLine(devices.find(device => device.deviceId === deviceId))}</small>
            </span>
          </div>
        ))}
      </div>
      {groups.map(group => {
        const isCollapsed = collapsed.has(group.path);
        return (
          <section className="s4-matrix-group" key={group.path}>
            <div className="s4-matrix-group-head">
              <button
                type="button"
                className="s4-matrix-group-toggle"
                aria-expanded={!isCollapsed}
                onClick={() => toggleGroup(group.path)}
              >
                {isCollapsed
                  ? <ChevronRight size={14} strokeWidth={1.75} />
                  : <ChevronDown size={14} strokeWidth={1.75} />}
                <strong title={group.path}>{group.path}</strong>
                <span className="s4-matrix-group-stats">
                  {group.passed}/{group.total} 通过{group.failed ? ` · ${group.failed} 失败` : ""}
                </span>
              </button>
              <button
                type="button"
                className="s4-matrix-source-link"
                onClick={() => onShowSource(group.path)}
              >
                <SquareCode size={14} strokeWidth={1.75} />
                源码
              </button>
            </div>
            {!isCollapsed && group.rows.map(row => (
              <div className="s4-matrix-row" role="row" key={row.caseId}>
                <div className="s4-matrix-case s4-matrix-sticky" role="rowheader">
                  <strong title={row.title}>{row.title}</strong>
                </div>
                {deviceIds.map(deviceId => {
                  const cell = row.cells[deviceId];
                  if (!cell) {
                    return (
                      <div className="s4-matrix-unit" role="cell" key={deviceId}>
                        <span className="s4-matrix-cell is-empty" aria-label="未包含此格">—</span>
                      </div>
                    );
                  }
                  return (
                    <div className="s4-matrix-unit" role="cell" key={deviceId}>
                      <button
                        type="button"
                        className={"s4-matrix-cell is-" + cell.status + (selectedKey === cellKey(cell.caseId, cell.deviceId) ? " is-selected" : "")}
                        onClick={() => onSelect(cell)}
                      >
                        <RunStatusBadge status={cell.status} dot />
                        <span>{cellDurationLabel(cell)}</span>
                        {cell.status === "failed" && (cell.failedStep ?? 0) > 0 && (
                          <small>步骤 {cell.failedStep}</small>
                        )}
                      </button>
                    </div>
                  );
                })}
              </div>
            ))}
          </section>
        );
      })}
    </div>
  );
}

function ScreenshotView({
  workspace,
  runId,
  cell,
  step,
}: {
  workspace: string;
  runId: string;
  cell: RunCell;
  step?: RunStep;
}) {
  const path = runFilePath(runId, cell, step?.screenshot);
  const file = useEngineFile(workspace, path, "blob");
  if (!step) return <EmptyState title="先选择一个步骤" description="步骤列表里会标出失败和断言步骤。" />;
  const missing = !step.screenshot || file.error === "文件不存在";
  if (missing && step.evidenceError) {
    return <EmptyState title="截图采集失败" description={step.evidenceError} />;
  }
  if (missing) return <EmptyState title="这一步没有截图" description="失败步骤和断言步骤会保存截图。" />;
  if (file.loading) return <Skeleton lines={6} />;
  if (file.error) return <p className="s4-inline-error" role="alert">{file.error}</p>;
  if (!file.url) return <Skeleton lines={6} />;
  return (
    <figure className="s4-screenshot">
      <img src={file.url} alt={`步骤 ${step.index} 截图`} />
      <figcaption>步骤 {step.index} · {step.action}</figcaption>
    </figure>
  );
}

function TreeView({
  workspace,
  runId,
  cell,
  step,
}: {
  workspace: string;
  runId: string;
  cell: RunCell;
  step?: RunStep;
}) {
  const path = runFilePath(runId, cell, step?.tree);
  const file = useEngineFile(workspace, path, "text");
  if (!step) return <EmptyState title="先选择一个步骤" description="界面树来自失败步骤和断言步骤。" />;
  const missing = !step.tree || file.error === "文件不存在";
  if (missing && step.evidenceError) {
    return <EmptyState title="界面树未取得" description={step.evidenceError} />;
  }
  if (missing) return <EmptyState title="这一步没有界面树" description="失败步骤和断言步骤会保存界面树。" />;
  if (file.loading) return <Skeleton lines={8} />;
  if (file.error) return <p className="s4-inline-error" role="alert">{file.error}</p>;
  let content = file.text;
  try {
    content = JSON.stringify(JSON.parse(content), null, 2);
  } catch {
    // Keep the original tree text when it is not JSON.
  }
  return <pre className="s4-code-block s4-tree">{content}</pre>;
}

function LogsView({ workspace, runId, cell }: { workspace: string; runId: string; cell: RunCell }) {
  const path = cellDirectory(runId, cell) + "/device.log";
  const file = useEngineFile(workspace, path, "text");
  if (file.loading) return <Skeleton lines={8} />;
  if (file.error === "文件不存在") return <EmptyState title="没有设备日志" description="运行结束或写入日志后会显示在这里。" />;
  if (file.error) return <p className="s4-inline-error" role="alert">{file.error}</p>;
  return <pre className="s4-code-block s4-log">{file.text}</pre>;
}

function FlowsView({
  flows,
  loading,
  error,
  selectedFlowId,
  onSelectFlow,
}: {
  flows: RunFlow[];
  loading: boolean;
  error: string;
  selectedFlowId: string;
  onSelectFlow: (flowId: string) => void;
}) {
  if (loading && !flows.length) return <Skeleton lines={7} />;
  if (error) return <p className="s4-inline-error" role="alert">{error}</p>;
  if (!flows.length) return <EmptyState title="没有流量" description="这一格期间的网络请求会显示在这里。" />;
  return (
    <div className="s4-flows">
      <div className="s4-flow-list">
        {flows.map((flow, index) => {
          const id = flowId(flow);
          const selected = id === selectedFlowId;
          return (
            <button
              type="button"
              key={id || index}
              className={"s4-flow-row" + (selected ? " is-selected" : "")}
              onClick={() => id && onSelectFlow(id)}
            >
              <Badge tone={flowTone(flow.status)}>{flow.method ?? "REQ"}</Badge>
              <span className="s4-flow-copy">
                <strong>{flowHost(flow)}</strong>
                <small>{flowPath(flow)}</small>
              </span>
              <span className="s4-flow-status">{flow.status ?? "—"}</span>
            </button>
          );
        })}
      </div>
      <p className="s4-pane-note">点击一条流量，在右侧查看本次运行的只读详情。</p>
    </div>
  );
}

function RunDetail({
  workspace,
  run,
  cell,
  devices,
  cells,
  steps,
  attachments,
  stepsLoading,
  stepsError,
  selectedStepIndex,
  onSelectStep,
  flows,
  flowsLoading,
  flowsError,
  selectedFlowId,
  onSelectFlow,
  onExportCell,
  exportBusy,
  onClose,
  open = true,
}: {
  workspace: string;
  run: RunPlan;
  cell: RunCell;
  devices: readonly DeviceLike[];
  cells: RunCell[];
  steps: RunStep[];
  attachments: RunAttachment[];
  stepsLoading: boolean;
  stepsError: string;
  selectedStepIndex: number;
  onSelectStep: (index: number) => void;
  flows: RunFlow[];
  flowsLoading: boolean;
  flowsError: string;
  selectedFlowId: string;
  onSelectFlow: (id: string) => void;
  onExportCell: () => void;
  exportBusy: boolean;
  onClose?: () => void;
  open?: boolean;
}) {
  const [tab, setTab] = useState<DetailTab>("steps");
  const [bindingsOpen, setBindingsOpen] = useState(false);
  const selectedStep = steps.find(step => step.index === selectedStepIndex);
  const failedStep = steps.find(step => step.index === cell.failedStep);
  const failedAssertion = failedStep?.assertion;
  const attachmentsByStep = useMemo(() => {
    const map = new Map<number, RunAttachment[]>();
    for (const attachment of attachments) {
      const step = attachment.step ?? 0;
      if (!map.has(step)) map.set(step, []);
      map.get(step)!.push(attachment);
    }
    return map;
  }, [attachments]);
  useEffect(() => {
    setTab("steps");
    setBindingsOpen(false);
  }, [cell.caseId, cell.deviceId, run.runId]);
  return (
    <>
      <aside
        className={"s4-runs-detail s4-runs-pane" + (open ? " is-open" : "")}
        aria-label="结果详情"
      >
      <div className="s4-pane-head">
        <span className="s4-pane-title">详情</span>
        <RunStatusBadge status={cell.status} />
        <button
          type="button"
          className="s4-detail-close"
          aria-label="关闭详情"
          onClick={onClose}
        >
          <X size={16} strokeWidth={1.75} />
        </button>
      </div>
      <div className="s4-detail-scroll">
        <div className="s4-detail-head">
          <div className="s4-detail-title">
            <strong title={cell.title || caseFileName(cell.caseId)}>{cell.title || caseFileName(cell.caseId)}</strong>
            <Button
              size="sm"
              variant="ghost"
              icon={<Download size={16} strokeWidth={1.75} />}
              disabled={exportBusy}
              onClick={onExportCell}
            >
              导出此格
            </Button>
          </div>
          <p>
            {deviceName(cell.deviceId, devices)}
            {" · "}
            {cellDurationLabel(cell)}
            {cell.status === "failed" && (cell.failedStep ?? 0) > 0
              ? ` · 失败在步骤 ${cell.failedStep}`
              : ""}
          </p>
          {cell.reason && <p className="s4-detail-reason">{cell.reason}</p>}
          {cell.status === "failed" && (cell.failedStep ?? 0) > 0 && (
            <div className="s4-detail-failure-actions">
              {failedAssertion && <AssertionSummary assertion={failedAssertion} />}
              <Button
                size="sm"
                variant="secondary"
                icon={<Link2 size={15} strokeWidth={1.75} />}
                onClick={() => setBindingsOpen(true)}
              >
                查看当时绑定
              </Button>
            </div>
          )}
        </div>

        <details className="s4-run-facts-block">
          <summary>App 与环境</summary>
          <ReportAppReceipts run={run} />
          <ReportDeviceSnapshots run={run} devices={devices} cells={cells} />
        </details>

        <div className="s4-detail-tabs">
          <Tabs
            items={[
              { id: "steps", label: "步骤", count: !stepsLoading && !stepsError && steps.length ? steps.length : undefined },
              { id: "screenshot", label: "截图" },
              { id: "tree", label: "界面树" },
              { id: "logs", label: "日志" },
              { id: "flows", label: "流量", count: flows.length },
            ]}
            value={tab}
            onChange={id => setTab(id as DetailTab)}
          />
        </div>

        <div className="s4-detail-body">
          {tab === "steps" && (
            stepsError ? (
              <EmptyState
                title="步骤读取失败"
                description={
                  <>
                    <span>{stepsError}</span>
                    <code
                      title={cellDirectory(run.runId, cell) + "/steps.jsonl"}
                      style={{
                        display: "block",
                        marginTop: "var(--s2)",
                        fontFamily: "var(--font-mono)",
                        overflowWrap: "anywhere",
                      }}
                    >
                      {cellDirectory(run.runId, cell) + "/steps.jsonl"}
                    </code>
                  </>
                }
              />
            ) : (
              <RunTrace
                steps={steps}
                loading={stepsLoading}
                error=""
                cellPassed={cell.status === "passed"}
                selectedIndex={selectedStepIndex}
                onSelect={onSelectStep}
                attachmentsByStep={attachmentsByStep}
              />
            )
          )}
          {tab === "screenshot" && (
            <ScreenshotView workspace={workspace} runId={run.runId} cell={cell} step={selectedStep} />
          )}
          {tab === "tree" && (
            <TreeView workspace={workspace} runId={run.runId} cell={cell} step={selectedStep} />
          )}
          {tab === "logs" && <LogsView workspace={workspace} runId={run.runId} cell={cell} />}
          {tab === "flows" && (
            <FlowsView
              flows={flows}
              loading={flowsLoading}
              error={flowsError}
              selectedFlowId={selectedFlowId}
              onSelectFlow={onSelectFlow}
            />
          )}
        </div>

        <RunAttachments
          workspace={workspace}
          runId={run.runId}
          cell={cell}
          attachments={attachments}
        />
      </div>
      </aside>
      <RunBindingsDrawer
        open={bindingsOpen}
        runId={run.runId}
        workspace={workspace}
        onClose={() => setBindingsOpen(false)}
      />
    </>
  );
}

export default function RunsPage() {
  const { workspace, workspaceInfo, devices, online, route, reconnect, subscribeEngineEvents, setPage } = useStudio();
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const [caseIndex, setCaseIndex] = useState<Map<string, CaseSummary>>(new Map());
  const [selectedRunId, setSelectedRunId] = useState("");
  const [selectedCellKey, setSelectedCellKey] = useState("");
  const [detailHidden, setDetailHidden] = useState(false);
  const [loaded, setLoaded] = useState<RunGet | null>(null);
  const [listLoading, setListLoading] = useState(false);
  const [listError, setListError] = useState("");
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState("");
  const [refreshKey, setRefreshKey] = useState(0);
  const [detailRefreshKey, setDetailRefreshKey] = useState(0);
  const [cellRefreshKey, setCellRefreshKey] = useState(0);
  const [query, setQuery] = useState("");
  const [launcherOpen, setLauncherOpen] = useState(false);
  const [compareOpen, setCompareOpen] = useState(false);
  const [cancelOpen, setCancelOpen] = useState(false);
  const [cancelBusy, setCancelBusy] = useState(false);
  const [rerunBusy, setRerunBusy] = useState(false);
  const [exportBusy, setExportBusy] = useState(false);
  const [importBusy, setImportBusy] = useState(false);
  const bundleInput = useRef<HTMLInputElement>(null);
  const [steps, setSteps] = useState<RunStep[]>([]);
  const [stepsLoading, setStepsLoading] = useState(false);
  const [stepsError, setStepsError] = useState("");
  const [selectedStepIndex, setSelectedStepIndex] = useState(-1);
  const [flowArchive, setFlowArchive] = useState<{ key: string; flows: RunFlow[] } | null>(null);
  const [flowsLoading, setFlowsLoading] = useState(false);
  const [flowsError, setFlowsError] = useState("");
  const [selectedFlowId, setSelectedFlowId] = useState("");
  const [sourcePath, setSourcePath] = useState("");
  const [sourceText, setSourceText] = useState("");
  const [sourceLoading, setSourceLoading] = useState(false);
  const [sourceError, setSourceError] = useState("");
  const appliedRouteRun = useRef("");
  const historyEventTimer = useRef<number | undefined>(undefined);
  const detailEventTimer = useRef<number | undefined>(undefined);
  const cellEventTimer = useRef<number | undefined>(undefined);
  const selectedRunIdRef = useRef("");
  const selectedCellRef = useRef("");

  const deviceList = devices as unknown as DeviceLike[];
  selectedRunIdRef.current = selectedRunId;

  useEffect(() => {
    setRuns([]);
    setSelectedRunId("");
    setSelectedCellKey("");
    setDetailHidden(false);
    setLoaded(null);
    setListError("");
    setDetailError("");
    setSourcePath("");
    setSourceText("");
    setSourceError("");
  }, [workspace]);

  useEffect(() => {
    if (!sourcePath || !workspace || !online) return;
    let active = true;
    setSourceLoading(true);
    setSourceError("");
    setSourceText("");
    void caseApi.read(workspace, sourcePath)
      .then(value => {
        if (!active) return;
        setSourceText(value.source);
      })
      .catch(reason => {
        if (active) setSourceError(reason instanceof Error ? reason.message : "源码读取失败");
      })
      .finally(() => {
        if (active) setSourceLoading(false);
      });
    return () => {
      active = false;
    };
  }, [sourcePath, workspace, online]);

  useEffect(() => {
    if (!workspace || !online) return;
    const unsubscribe = subscribeEngineEvents(event => {
      // Only run events invalidate the runs cache: a dense capture.flow stream
      // must not keep resetting this timer, and unrelated events carry no run
      // change. The disk record stays the source of truth; the event is only
      // the invalidation notice.
      if (event.kind !== "run.updated") return;
      const cell = runUpdatedCell(event);
      if (cell) {
        if (cell.runId !== selectedRunIdRef.current) return;
        if (detailEventTimer.current === undefined) {
          detailEventTimer.current = window.setTimeout(() => {
            detailEventTimer.current = undefined;
            setDetailRefreshKey(value => value + 1);
          }, 200);
        }
        if (cellKey(cell.caseId, cell.deviceId) === selectedCellRef.current
          && cellEventTimer.current === undefined) {
          cellEventTimer.current = window.setTimeout(() => {
            cellEventTimer.current = undefined;
            setCellRefreshKey(value => value + 1);
          }, 200);
        }
        return;
      }
      if (historyEventTimer.current === undefined) {
        historyEventTimer.current = window.setTimeout(() => {
          historyEventTimer.current = undefined;
          setRefreshKey(value => value + 1);
        }, 300);
      }
    });
    return () => {
      window.clearTimeout(historyEventTimer.current);
      window.clearTimeout(detailEventTimer.current);
      window.clearTimeout(cellEventTimer.current);
      historyEventTimer.current = undefined;
      detailEventTimer.current = undefined;
      cellEventTimer.current = undefined;
      unsubscribe();
    };
  }, [workspace, online, subscribeEngineEvents]);

  useEffect(() => {
    if (!workspace || !online) return;
    let active = true;
    setListLoading(true);
    setListError("");
    void listRuns(workspace)
      .then(value => {
        if (!active) return;
        const sorted = [...value].sort((a, b) => activityTime(b) - activityTime(a));
        setRuns(sorted);
        setSelectedRunId(current => sorted.some(run => run.runId === current) ? current : sorted[0]?.runId ?? "");
      })
      .catch(reason => active && setListError(reason instanceof Error ? reason.message : "运行列表读取失败"))
      .finally(() => active && setListLoading(false));
    return () => {
      active = false;
    };
  }, [workspace, online, refreshKey]);

  useEffect(() => {
    if (!route.runId || appliedRouteRun.current === route.runId) return;
    if (!runs.some(run => run.runId === route.runId)) return;
    appliedRouteRun.current = route.runId;
    setSelectedRunId(route.runId);
  }, [route.runId, runs]);

  useEffect(() => {
    if (!workspace || !online) return;
    let active = true;
    void listCases(workspace)
      .then(values => {
        if (!active) return;
        const index = new Map<string, CaseSummary>();
        for (const value of values) {
          index.set(value.path, value);
          index.set(caseFileName(value.path), value);
        }
        setCaseIndex(index);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [workspace, online]);

  useEffect(() => {
    setLoaded(null);
  }, [selectedRunId]);

  useEffect(() => {
    if (!workspace || !online || !selectedRunId) {
      setLoaded(null);
      return;
    }
    let active = true;
    setDetailLoading(true);
    setDetailError("");
    void getRun(workspace, selectedRunId)
      .then(value => active && setLoaded(value))
      .catch(reason => active && setDetailError(reason instanceof Error ? reason.message : "运行详情读取失败"))
      .finally(() => active && setDetailLoading(false));
    return () => {
      active = false;
    };
  }, [workspace, online, selectedRunId, refreshKey, detailRefreshKey]);

  const selectedRun = loaded?.run.runId === selectedRunId ? loaded.run : undefined;
  const selectedResult = selectedRun ? loaded?.result ?? null : null;
  const matrix = useMemo(
    () => buildMatrix(selectedRun, selectedResult, caseIndex),
    [selectedRun, selectedResult, caseIndex],
  );
  const selectedCell = useMemo(() => {
    for (const row of matrix.rows) {
      for (const deviceId of matrix.deviceIds) {
        const cell = row.cells[deviceId];
        if (!cell) continue;
        if (cellKey(cell.caseId, cell.deviceId) === selectedCellKey) return cell;
      }
    }
    return undefined;
  }, [matrix, selectedCellKey]);
  selectedCellRef.current = selectedCell ? cellKey(selectedCell.caseId, selectedCell.deviceId) : "";
  const flowDirectory = selectedRunId && selectedCell ? cellDirectory(selectedRunId, selectedCell) : "";
  const flowKey = workspace + "\n" + flowDirectory;
  const flows = flowArchive?.key === flowKey ? flowArchive.flows : [];

  useEffect(() => {
    if (!matrix.cells.length) {
      if (selectedCellKey) setSelectedCellKey("");
      return;
    }
    if (matrix.cells.some(cell => cellKey(cell.caseId, cell.deviceId) === selectedCellKey)) return;
    const first = matrix.cells.find(cell => cell.status === "failed") ?? matrix.cells[0];
    setSelectedCellKey(cellKey(first.caseId, first.deviceId));
  }, [matrix, selectedCellKey]);

  useEffect(() => {
    setSelectedStepIndex(-1);
    setSelectedFlowId("");
  }, [selectedCell?.caseId, selectedCell?.deviceId, selectedRunId]);

  useEffect(() => {
    if (!workspace || !selectedRunId || !selectedCell) {
      setSteps([]);
      setStepsError("");
      setStepsLoading(false);
      return;
    }
    const directory = cellDirectory(selectedRunId, selectedCell);
    const poll = selectedCell.status === "running" && isRunActive(selectedRun?.status);
    const controller = new AbortController();
    let active = true;
    let first = true;
    let pending = false;
    let interval: number | undefined;
    const load = async () => {
      if (!active || pending) return;
      pending = true;
      if (first) {
        setSteps([]);
        setStepsLoading(true);
        setStepsError("");
      }
      try {
        const text = await readEngineText(workspace, directory + "/steps.jsonl", controller.signal);
        if (!active) return;
        const value = parseJsonLines<RunStep>(text);
        setSteps(value);
        setStepsError("");
        setSelectedStepIndex(current => {
          if (value.some(step => step.index === current)) return current;
          const failed = value.find(step => ["failed", "fail", "error"].includes(step.status.toLowerCase()));
          return failed?.index ?? value.at(-1)?.index ?? -1;
        });
      } catch (reason) {
        if (!active) return;
        if (reason instanceof Error && reason.message === "文件不存在") {
          setSteps([]);
          setStepsError("");
        } else {
          setStepsError(reason instanceof Error ? reason.message : "步骤读取失败");
        }
      } finally {
        pending = false;
        if (active && first) setStepsLoading(false);
        first = false;
      }
    };
    void load();
    if (poll) interval = window.setInterval(() => void load(), 1_000);
    return () => {
      active = false;
      controller.abort();
      if (interval !== undefined) window.clearInterval(interval);
    };
  }, [
    workspace,
    selectedRunId,
    selectedCell?.caseId,
    selectedCell?.deviceId,
    selectedCell?.status,
    selectedRun?.status,
    refreshKey,
    cellRefreshKey,
  ]);

  useEffect(() => {
    if (!workspace || !flowDirectory) {
      setFlowArchive(null);
      setFlowsError("");
      setFlowsLoading(false);
      return;
    }
    let active = true;
    setFlowsLoading(true);
    setFlowsError("");
    void readEngineText(workspace, flowDirectory + "/flows.jsonl")
      .then(text => {
        if (active) setFlowArchive({ key: flowKey, flows: parseJsonLines<RunFlow>(text) });
      })
      .catch(reason => {
        if (!active) return;
        if (reason instanceof Error && reason.message === "文件不存在") setFlowArchive(null);
        else setFlowsError(reason instanceof Error ? reason.message : "流量读取失败");
      })
      .finally(() => active && setFlowsLoading(false));
    return () => {
      active = false;
    };
  }, [workspace, flowDirectory, flowKey, refreshKey]);

  const groups = useMemo(() => {
    const needle = query.trim().toLowerCase();
    const allGroups = groupsOf(runs);
    if (!needle) return allGroups;
    return allGroups.filter(group => {
      return [group.root, ...group.children].some(run => {
        const titles = runTitles(run, caseIndex).join(" ");
        return (titles + " " + run.runId + " " + runKindLabel(run.kind)).toLowerCase().includes(needle);
      });
    });
  }, [runs, query, caseIndex]);

  const selectedSummary = runs.find(run => run.runId === selectedRunId);
  const selectedResolution = selectedSummary ? rerunResolution(selectedSummary) : undefined;
  const selectedCellWithTitle = selectedCell
    ? { ...selectedCell, title: selectedCell.title || runCaseTitle(selectedRun, selectedCell.caseId, caseIndex) }
    : undefined;
  const selectedFlow = flows.find(flow => flowId(flow) === selectedFlowId);
  const selectedFlowRunCell = selectedRun && selectedCellWithTitle
    ? {
        runId: selectedRun.runId,
        caseId: selectedCellWithTitle.caseId,
        deviceId: selectedCellWithTitle.deviceId,
      }
    : undefined;
  const active = isRunActive(selectedRun?.status);
  const counts = countCells(matrix.cells);
  const failedCells = matrix.cells.filter(cell => cell.status === "failed");
  const captureCleanupEntries = Object.entries(selectedRun?.captureCleanupErrors ?? {});
  const statsRun: RunPlan = selectedRun ?? {
    runId: selectedRunId,
    kind: selectedSummary?.kind ?? "run",
    status: selectedSummary?.status ?? "queued",
    cases: (selectedSummary?.cases ?? []).map(path => ({ caseId: path, path })),
    devices: selectedSummary?.devices ?? [],
    startedAt: selectedSummary?.startedAt,
    finishedAt: selectedSummary?.finishedAt,
    createdAt: selectedSummary?.createdAt ?? "",
    rerunOf: selectedSummary?.rerunOf,
  };

  function bump() {
    setRefreshKey(value => value + 1);
  }

  async function handleRerun() {
    if (!workspace || !selectedRunId || rerunBusy) return;
    setRerunBusy(true);
    try {
      const result = await rerunRun(workspace, { runId: selectedRunId });
      setSelectedRunId(result.runId);
      bump();
      toast("已开始按当时输入复现失败的格", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "复现失败", "err");
    } finally {
      setRerunBusy(false);
    }
  }

  async function handleCancel() {
    if (!workspace || !selectedRunId || cancelBusy) return;
    setCancelBusy(true);
    try {
      await cancelRun(workspace, selectedRunId);
      setCancelOpen(false);
      bump();
      toast("已取消运行", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "取消失败", "err");
    } finally {
      setCancelBusy(false);
    }
  }

  async function handleExport(cell?: RunCell) {
    if (!workspace || !selectedRunId || exportBusy) return;
    setExportBusy(true);
    try {
      const result = await exportRun(workspace, {
        runId: selectedRunId,
        ...(cell ? { cells: [{ caseId: cell.caseId, deviceId: cell.deviceId }] } : {}),
      });
      const root = workspaceInfo?.root?.replace(/\/+$/, "");
      const path = root && result.path.startsWith(root + "/")
        ? result.path.slice(root.length + 1)
        : result.path;
      await downloadEngineFile(workspace, path, fileName(result.path));
      toast(cell ? "这一格的复现包已导出" : "复现包已导出", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "导出失败", "err");
    } finally {
      setExportBusy(false);
    }
  }

  async function handleImport(file: File) {
    if (!workspace || importBusy) return;
    setImportBusy(true);
    try {
      const path = await uploadEngineFile(workspace, file);
      const result = await importRun(workspace, path);
      bump();
      toast(
        `已导入 ${result.cases.length} 个用例、${result.mocks.length} 条 Mock`
          + (result.runId ? `，来源运行 ${result.runId.slice(0, 8)}` : ""),
        "ok",
      );
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "导入失败", "err");
    } finally {
      setImportBusy(false);
    }
  }

  const rerunReason = !online
    ? "引擎未连接"
    : !selectedRunId
      ? "先选择一次运行"
      : active
        ? "运行结束后可复现"
        : !failedCells.length
          ? "这次运行没有失败格"
          : "";
  const newRunReason = !workspace ? "先选择工作区" : !online ? "引擎未连接" : "";

  return (
    <div className="s4-runs-page">
      <input
        ref={bundleInput}
        type="file"
        accept=".vilox.zip,.zip"
        hidden
        onChange={event => {
          const file = event.target.files?.[0];
          event.target.value = "";
          if (file) void handleImport(file);
        }}
      />
      <div className="s4-runs-workbench">
      <div className="s4-runs-head">
        <span className="s4-runs-title">运行</span>
        {online && (
          <div className="s4-runs-actions">
            <Menu
              ariaLabel="更多运行操作"
              trigger={<MoreHorizontal size={16} strokeWidth={1.75} />}
              items={[
                {
                  label: importBusy ? "导入中…" : "导入复现包…",
                  onSelect: () => bundleInput.current?.click(),
                  disabledReason: !workspace ? "先选择工作区" : !online ? "引擎未连接" : importBusy ? "正在导入" : undefined,
                },
              ]}
            />
            {selectedRun && (
              <Button
                variant="secondary"
                size="sm"
                icon={<Download size={15} strokeWidth={1.75} />}
                disabled={exportBusy}
                onClick={() => void handleExport()}
              >
                {exportBusy ? "导出中…" : "导出"}
              </Button>
            )}
            {runs.length > 1 && (
              <Button
                variant="secondary"
                size="sm"
                icon={<GitCompare size={15} strokeWidth={1.75} />}
                onClick={() => setCompareOpen(true)}
              >
                对比
              </Button>
            )}
            {selectedRun && (
              <Button
                variant="secondary"
                size="sm"
                icon={<RotateCcw size={15} strokeWidth={1.75} />}
                disabledReason={rerunReason || undefined}
                onClick={() => void handleRerun()}
              >
                {rerunBusy ? "提交中…" : "按原输入复现"}
              </Button>
            )}
            <Button
              variant="primary"
              size="sm"
              icon={<Plus size={15} strokeWidth={1.75} />}
              disabledReason={newRunReason || undefined}
              onClick={() => setLauncherOpen(true)}
            >
              新建运行
            </Button>
          </div>
        )}
      </div>

      <div className="s4-runs-stats">
        {selectedRunId ? (
          <RunStats run={statsRun} result={selectedResult} cells={matrix.cells} />
        ) : (
          <StatStrip
            ariaLabel="运行统计"
            items={[
              { label: "通过", value: "—" },
              { label: "失败", value: "—" },
              { label: "跳过", value: "—" },
              { label: "耗时", value: "—" },
            ]}
          />
        )}
      </div>

      <div className={"s4-runs-body" + (online ? "" : " is-offline")}>
        {!online ? (
          <EmptyState
            className="s4-runs-offline"
            title="引擎未连接"
            description="连接后可以查看运行历史、结果格和完整证据。"
            action={<Button size="sm" onClick={reconnect}>重新连接</Button>}
          />
        ) : (
          <>
        <RunHistory
          groups={groups}
          selectedRunId={selectedRunId}
          onSelect={setSelectedRunId}
          caseIndex={caseIndex}
          loading={listLoading}
          error={listError}
          query={query}
          setQuery={setQuery}
          onNew={() => setLauncherOpen(true)}
          canCreate={online && Boolean(workspace)}
          emptyDescription={!online
            ? "连接引擎后显示历史。"
            : !workspace
              ? "先选择工作区，再开始第一次运行。"
              : "选择用例和设备开始第一次运行。"}
        />

        <main className="s4-runs-main s4-runs-pane" aria-label="运行结果">
          <div className="s4-pane-head">
            <span className="s4-pane-title">结果</span>
            {selectedRun && (
              <span className="s4-pane-count">
                {matrix.rows.length} 个用例 · {matrix.deviceIds.length} 台设备
              </span>
            )}
          </div>
          <div className="s4-runs-scroll">
            {detailLoading && !selectedRun ? (
              <div className="s4-pane-pad"><Skeleton lines={8} /></div>
            ) : detailError ? (
              <p className="s4-inline-error s4-pane-pad" role="alert">{detailError}</p>
            ) : !selectedRun ? (
              <EmptyState
                title="还没有运行记录"
                description={!workspace ? "先选择工作区，再开始第一次运行。" : "选择用例和设备，开始第一次运行。"}
                action={workspace
                  ? <Button variant="secondary" size="sm" icon={<Plus size={16} strokeWidth={1.75} />} onClick={() => setLauncherOpen(true)}>新建运行</Button>
                  : undefined}
              />
            ) : (
              <>
                <div className="s4-run-head">
                  <div className="s4-run-head-main">
                    <div className="s4-run-head-title">
                      <h2>{runKindLabel(selectedRun.kind)}</h2>
                      <RunStatusBadge
                        status={selectedRun.status}
                        label={selectedResolution ? "首跑失败" : undefined}
                      />
                      {selectedResolution && (
                        <Badge tone={selectedResolution.status === "passed" ? "ok" : "warn"}>
                          {resolutionSummaryLabel(selectedResolution)}
                        </Badge>
                      )}
                      <Badge tone="muted">{runOrderLabel(selectedRun.order)}</Badge>
                      {selectedRun.order === "random" && selectedRun.seed !== undefined && (
                        <Badge tone="muted">seed {selectedRun.seed}</Badge>
                      )}
                      {selectedRun.rerunOf && <Badge tone="muted">复现自 {selectedRun.rerunOf.slice(0, 8)}</Badge>}
                    </div>
                    <p>
                      {summaryTitle(runTitles(selectedRun, caseIndex))}
                      {" · "}
                      {formatWhen(runStartedAt(selectedRun))}
                      {" · "}
                      {formatDuration(runDuration(selectedRun, selectedResult))}
                    </p>
                  </div>
                  <code className="s4-run-id">{selectedRun.runId.slice(0, 12)}</code>
                </div>
                {captureCleanupEntries.length > 0 && (
                  <Banner tone="warn" className="s4-run-cleanup-warning">
                    <span className="s4-run-cleanup-copy">
                      <strong>抓包清理异常</strong>
                      <span className="s4-run-cleanup-list">
                        {captureCleanupEntries.map(([deviceId, error]) => {
                          const device = deviceList.find(item => item.deviceId === deviceId);
                          const iosSimulator = device?.platform === "ios" && device.kind === "simulator";
                          return (
                            <span className="s4-run-cleanup-item" key={deviceId}>
                              <span className="s4-run-cleanup-device">
                                <strong>{deviceName(deviceId, deviceList)}</strong>
                                <code>{error}</code>
                              </span>
                              <small>{iosSimulator ? "iOS 模拟器，请检查 Mac 系统代理。" : "请检查该设备的代理设置。"}</small>
                            </span>
                          );
                        })}
                      </span>
                    </span>
                  </Banner>
                )}
                <LiveRun
                  run={selectedRun}
                  result={selectedResult}
                  cells={matrix.cells}
                  cancelBusy={cancelBusy}
                  onCancel={() => setCancelOpen(true)}
                />
                <div className="s4-run-summary-line">
                  <span>{counts.passed} 通过</span>
                  <span>{counts.failed} 失败</span>
                  <span>{counts.skipped} 跳过</span>
                  <span>{counts.running} 运行中</span>
                  <span>{counts.queued} 排队中</span>
                </div>
                <div className="s4-matrix-wrap">
                  <ResultMatrix
                    rows={matrix.rows}
                    deviceIds={matrix.deviceIds}
                    devices={deviceList}
                    selectedKey={selectedCellKey}
                    onSelect={cell => {
                      setSelectedCellKey(cellKey(cell.caseId, cell.deviceId));
                      setDetailHidden(false);
                    }}
                    onShowSource={setSourcePath}
                  />
                </div>
              </>
            )}
          </div>
        </main>

        {selectedRun && selectedCellWithTitle ? (
          <RunDetail
            workspace={workspace}
            run={selectedRun}
            cell={selectedCellWithTitle}
            devices={deviceList}
            cells={matrix.cells}
            steps={steps}
            attachments={selectedResult?.attachments?.[selectedCellWithTitle.caseId + "/" + selectedCellWithTitle.deviceId] ?? []}
            stepsLoading={stepsLoading}
            stepsError={stepsError}
            selectedStepIndex={selectedStepIndex}
            onSelectStep={setSelectedStepIndex}
            flows={flows}
            flowsLoading={flowsLoading}
            flowsError={flowsError}
            selectedFlowId={selectedFlowId}
            onSelectFlow={setSelectedFlowId}
            onExportCell={() => void handleExport(selectedCellWithTitle)}
            exportBusy={exportBusy}
            onClose={() => setDetailHidden(true)}
            open={!detailHidden}
          />
        ) : (
          <aside className="s4-runs-detail s4-runs-pane" aria-label="结果详情">
            <div className="s4-pane-head"><span className="s4-pane-title">详情</span></div>
            <EmptyState
              title="选择一个结果格"
              description="查看步骤、截图、界面树、日志和流量。"
            />
          </aside>
        )}
          </>
        )}
      </div>
      </div>

      <RunLauncher
        open={launcherOpen}
        onClose={() => setLauncherOpen(false)}
        onStarted={runId => {
          setSelectedRunId(runId);
          bump();
        }}
      />
      <RunComparison
        open={compareOpen}
        onClose={() => setCompareOpen(false)}
        workspace={workspace}
        runs={runs}
        currentRunId={selectedRunId}
        devices={deviceList}
      />
      <Drawer
        open={Boolean(selectedFlow && selectedFlowRunCell)}
        onClose={() => setSelectedFlowId("")}
        title="流量详情"
        width={720}
        className="s4-flow-drawer"
      >
        {selectedFlow && selectedFlowRunCell && (
          <FlowInspector
            key={selectedFlowId}
            readOnly
            workspace={workspace}
            online={online}
            runCell={selectedFlowRunCell}
            summary={runFlowSummary(selectedFlow)}
          />
        )}
      </Drawer>
      <Drawer
        open={Boolean(sourcePath)}
        onClose={() => setSourcePath("")}
        title={sourcePath || "用例源码"}
        width={720}
        footer={
          <>
            <span className="s4-pane-count">只读源码</span>
            <Button
              variant="secondary"
              onClick={() => {
                setSourcePath("");
                setPage("cases");
              }}
            >
              在编辑器中打开
            </Button>
          </>
        }
      >
        {sourceLoading ? (
          <Skeleton lines={10} />
        ) : sourceError ? (
          <p className="s4-inline-error" role="alert">{sourceError}</p>
        ) : sourceText ? (
          <div className="s4-source-editor" aria-label={`${sourcePath} 源码`}>
            <CodeView key={sourcePath} value={sourceText} readOnly ariaLabel={`${sourcePath} 源码`} />
          </div>
        ) : (
          <EmptyState title="没有源码" description="这个用例文件没有可显示的源码。" />
        )}
      </Drawer>
      <Dialog
        open={cancelOpen}
        onClose={() => setCancelOpen(false)}
        title="取消这次运行？"
        footer={
          <>
            <Button variant="ghost" onClick={() => setCancelOpen(false)}>保留运行</Button>
            <Button variant="danger" disabled={cancelBusy} onClick={() => void handleCancel()}>
              {cancelBusy ? "取消中…" : "取消运行"}
            </Button>
          </>
        }
      >
        <p>已结束的格保留结果；正在执行的格会标记为已取消。</p>
      </Dialog>
    </div>
  );
}

export const Runs = RunsPage;
