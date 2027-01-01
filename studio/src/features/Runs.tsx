import { useEffect, useMemo, useRef, useState } from "react";
import pkg from "../../package.json";
import {
  ChevronDown,
  ChevronRight,
  Download,
  GitCompare,
  ChartLine,
  Timer,
  Link2,
  MessageCircleQuestion,
  MoreHorizontal,
  Play,
  Plus,
  RefreshCw,
  RotateCcw,
  Search,
  SquareCode,
  Target,
  TriangleAlert,
  X,
} from "lucide-react";
import type { RunCleanupError, RunDeviceSnapshot, UINode } from "../generated/protocol";
import { call, runUpdatedCell, type RunUpdatedCell } from "../bridge";
import { routeHash, routeTarget } from "../navigation";
import { runStatus } from "../studio-state";
import { groupsOf, runIdentity, runScopeKey, activityTime, type RunGroup } from "./run-history";
import { useStudio, type ApplicationRun } from "../StudioContext";
import { uploadEngineFile } from "../engine-upload";
import { caseApi } from "./cases/api";
import {
  type CaseSummary,
  type DeviceLike,
  type RunCell,
  type RunAttachment,
  type RunDeviceMap,
  type RunFlow,
  type RunGet,
  type RunPlan,
  type RunStep,
  type RunSummary,
  attemptPath,
  needsRerun,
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
  rerunDeviceCompatible,
  rerunRun,
  runDeviceIds,
  runDuration,
  runErrorCode,
  runFilePath,
  runPhaseLabel,
  runStartedAt,
} from "../run-submission";
import { deviceKindLabel, deviceStatus, deviceSummaryLine, platformLabel } from "../device-display";
import { iphoneDiagnostic, runReasonLabel } from "../device-state";
import { downloadEngineFile, fetchEngineFile, fileName, readEngineText } from "../report-download";
import {
  Badge,
  Banner,
  Button,
  Dialog,
  Drawer,
  EmptyState,
  Menu,
  PageHeader,
  SegmentedControl,
  Select,
  Skeleton,
  StatStrip,
  Tabs,
  toast,
} from "../ui";
import { LiveRun, RunStats, RunStatusBadge, countCells } from "./LiveRun";
import { DeviceMatrixHeadCell, DeviceTimingDrawer } from "./RunDeviceStats";
import { RunIssues, FailureSummary } from "./RunIssues";
import { RunStepReview } from "./RunStepReview";
import { RunTrace, useEngineFile } from "./RunTrace";
import { loadView } from "../ui/loadView";
import { RunBindingsDrawer } from "./cases/RunBindingsDrawer";
import { RunAttachments } from "./RunAttachments";
import { RunReplayView } from "./RunReplayView";
import { ReportAppReceipts } from "./ReportAppReceipts";
import { ReportDeviceSnapshots } from "./ReportDeviceSnapshots";
import { RunManagement } from "./RunManagement";
import { RunTrends } from "./RunTrends";
import { RunComparison } from "./RunComparison";
import { RunLauncher } from "./RunLauncher";
import { RunImpactDialog } from "./RunImpact";
import { PluginActions } from "./plugins/PluginActions";
import type { CaptureFlowSummary } from "./mock/rpc";
import { type RunAppOption, appOptionLabel, runAppOptions, runMatchesApp, workspaceAppOptions } from "./run-applications";
import "../styles/runs.css";

const CodeView = loadView(() => import("./cases/CodeView").then(m => m.CodeView));
const FlowInspector = loadView(() => import("./mock/FlowInspector").then(m => m.FlowInspector));

type DetailTab = "steps" | "screenshot" | "replay" | "tree" | "logs" | "flows";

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
  unverified: number;
  notApplicable: number;
  total: number;
};

const EMPTY_CASE_INDEX = new Map<string, CaseSummary>();

function isNotApplicableCell(cell: Pick<RunCell, "status" | "reason">) {
  return cell.status === "skipped" && runErrorCode(cell.reason ?? "") === "PLATFORM_NOT_APPLICABLE";
}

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

const archiveErrorMessage: Record<NonNullable<RunSummary["archiveError"]>, string> = {
  RUN_DISK_FULL: "归档磁盘已满，已停止派发。请检查宿主机空间与证据完整性。",
  RUN_DISK_QUOTA_EXCEEDED: "归档磁盘配额已用尽，已停止派发。请检查宿主机空间与证据完整性。",
  RUN_RESULT_WRITE_FAILED: "运行结果写入失败，部分尝试可能未完成。请核对尝试记录和归档文件。",
};

function recoveredRerunLabel(run: RunSummary) {
  const resolution = run.rerunResolution;
  if (!resolution || resolution.recoveredFailures === 0
    || resolution.recoveredFailures === resolution.originalFailures) return "";
  return `补过 ${resolution.recoveredFailures}/${resolution.originalFailures}`;
}

function originalFailureLabel(run: RunSummary) {
  const resolution = run.rerunResolution;
  if (!resolution?.originalFailures) return "";
  return `首跑异常 ${resolution.originalFailures}`;
}

function originalUnverifiedLabel(run: RunSummary) {
  const resolution = run.rerunResolution;
  if (!resolution || !resolution.originalUnverified) return "";
  return `原始无法判定 ${resolution.originalUnverified}`;
}

function recoveredUnverifiedLabel(run: RunSummary) {
  const resolution = run.rerunResolution;
  if (!resolution || !resolution.recoveredUnverified) return "";
  return `复跑后已验证 ${resolution.recoveredUnverified}/${resolution.originalUnverified}`;
}

function unresolvedUnverifiedLabel(run: RunSummary) {
  const resolution = run.rerunResolution;
  if (!resolution || !resolution.unresolvedUnverified) return "";
  return `复跑仍无法判定 ${resolution.unresolvedUnverified}/${resolution.originalUnverified}`;
}

function remainingUnverifiedLabel(run: RunSummary) {
  const resolution = run.rerunResolution;
  if (!resolution || !resolution.remainingUnverified) return "";
  return `仍无法判定 ${resolution.remainingUnverified}`;
}

function resolutionStatusLabel(resolution: NonNullable<RunSummary["rerunResolution"]>) {
  if (resolution.status === "passed") return "复跑后已验证";
  if (resolution.status === "unverified") return "复跑仍无法判定";
  return "复跑后仍有失败";
}

function resolutionSummaryLabel(resolution?: RunSummary["rerunResolution"]) {
  if (!resolution) return "";
  const parts = [resolutionStatusLabel(resolution)];
  if (resolution.originalUndispatched > 0) {
    parts.push(`未派发格已补跑通过 ${resolution.recoveredUndispatched}/${resolution.originalUndispatched}`);
  }
  if (resolution.originalFailures > 0) {
    parts.push(`真实失败已验证 ${resolution.recoveredFailures}/${resolution.originalFailures}`);
  }
  if (resolution.originalUnverified > 0) {
    parts.push(`原始无法判定 ${resolution.originalUnverified}`);
    if (resolution.recoveredUnverified > 0) {
      parts.push(`复跑后已验证 ${resolution.recoveredUnverified}/${resolution.originalUnverified}`);
    }
    if (resolution.unresolvedUnverified > 0) {
      parts.push(`复跑仍无法判定 ${resolution.unresolvedUnverified}/${resolution.originalUnverified}`);
    }
  }
  if (resolution.remainingUnverified > 0) {
    parts.push(`仍无法判定 ${resolution.remainingUnverified}`);
  }
  return parts.join(" · ");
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

function cleanupResourceLabel(resource: RunCleanupError["resource"]) {
  switch (resource) {
    case "app": return "App";
    case "webview": return "WebView";
    case "session": return "执行会话";
    case "capture": return "抓包";
  }
}

function cleanupGuidance(error: RunCleanupError, iosSimulator: boolean) {
  if (error.resource === "capture") {
    if (iosSimulator) return "iOS 模拟器抓包代理解除异常，请检查 Mac 系统代理。";
    if (error.code === "DEVICE_NOT_FOUND") return "设备已掉线，未能解除抓包代理。请重连设备并确认代理已恢复。";
    if (error.code === "HARMONY_PROXY_NETWORK_UNVERIFIED"
      || error.code === "HARMONY_PROXY_RESTORE_NETWORK_CHANGED"
      || error.code === "IOS_PROXY_NETWORK_CHANGED"
      || error.code === "IOS_WIFI_NETWORK_IDENTITY_UNVERIFIED") {
      return "未能解除抓包代理。请连接原 Wi-Fi 并检查原代理设置。";
    }
    return "抓包代理解除异常，请检查该设备的代理设置。";
  }
  if (error.resource === "session") return "执行器会话未能恢复，请在设备页重新准备这台设备。";
  if (error.resource === "webview") return "WebView 清理异常，请检查对应页面或执行器状态。";
  if (error.code === "DEVICE_NOT_FOUND") return "设备已掉线，未能完成清理。请重连设备后核对设备状态。";
  return "App 清理异常，请检查应用是否仍被占用。";
}

function CleanupMarker({ errors }: { errors?: RunCleanupError[] }) {
  if (!errors?.length) return null;
  return (
    <span
      className="s4-history-cleanup-warning"
      role="img"
      aria-label="运行清理异常"
      title="运行清理异常"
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

function groupRootId(runKey: string, groups: RunGroup[]) {
  const group = groups.find(item =>
    runIdentity(item.root) === runKey || item.children.some(run => runIdentity(run) === runKey));
  return group ? runIdentity(group.root) : "";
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

function askViloxPrompt(workspace: string, appName: string, runId: string, cell: RunCell, step: RunStep) {
  return [
    "请先调用 run.triage，结合归档证据解释所选步骤。列出已核实事实、尚未确定的原因和下一项检查。为结论引用运行、尝试、步骤和相关请求 ID，区分用例明确引用的观察与仅在时间上相邻的观察。",
    `cellId=${cell.caseId}/${cell.deviceId}`,
    `工作区 ID：${workspace}`,
    `应用：${appName || "当前应用"}`,
    `运行 ID：${runId}`,
    `用例 ID：${cell.caseId}`,
    `设备 ID：${cell.deviceId}`,
    `尝试：${cell.attempt ?? 1}`,
    `步骤：${step.index}`,
  ].join("\n");
}

function runTitles(run: RunPlan | RunSummary, caseIndex: Map<string, CaseSummary>) {
  if ("caseTitles" in run && run.caseTitles?.length) return run.caseTitles;
  return (run.cases ?? []).map(item => typeof item === "string"
    ? caseTitle(item, caseIndex)
    : item.title || caseTitle(item.path, caseIndex));
}

function cellDurationLabel(cell: Pick<RunCell, "status" | "durationMs">) {
  if (cell.status === "queued" || cell.status === "running") return "—";
  return cell.durationMs > 0 ? formatDuration(cell.durationMs) : "—";
}

function buildMatrix(
  run: RunPlan | undefined,
  matrixCells: RunCell[] | undefined,
  caseIndex: Map<string, CaseSummary>,
) {
  if (!run) return { rows: [] as MatrixRow[], deviceIds: [] as string[], cells: [] as RunCell[] };
  const cells = matrixCells ?? [];
  const deviceIds = runDeviceIds(run);
  const byCase = new Map<string, MatrixRow>();
  for (const cell of cells) {
    let row = byCase.get(cell.caseId);
    if (!row) {
      row = {
        caseId: cell.caseId,
        path: cell.casePath || cell.caseId.split("#")[0],
        title: cell.title || runCaseTitle(run, cell.caseId, caseIndex),
        cells: {},
      };
      byCase.set(cell.caseId, row);
    }
    row.cells[cell.deviceId] = cell;
  }
  return { rows: [...byCase.values()], deviceIds, cells };
}

function parseJsonLines<T>(text: string, running: boolean) {
  const values: T[] = [];
  const lines = text.split(/\r?\n/);
  for (const [index, line] of lines.entries()) {
    if (!line.trim()) continue;
    try {
      values.push(JSON.parse(line) as T);
    } catch {
      if (running && index === lines.length - 1) break;
      throw new Error(`第 ${index + 1} 行记录格式无效`);
    }
  }
  return values;
}

function useCellTrace<T>(
  workspace: string,
  runId: string,
  cell: RunCell,
  trace: NonNullable<RunUpdatedCell["trace"]>,
) {
  const { subscribeEngineEvents } = useStudio();
  const { caseId, deviceId, status } = cell;
  const bytes = trace === "steps" ? cell.stepsBytes : cell.flowsBytes;
  const [rows, setRows] = useState<T[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const loadedBytes = useRef(0);
  const readSnapshot = useRef<((size?: number) => void) | undefined>(undefined);

  useEffect(() => {
    setLoading(false);
    if (!cell.attempt || status === "blocked" || status === "skipped" || status === "queued") return;
    const running = status === "running";
    const path = `${cellDirectory(runId, cell)}/${trace}.jsonl`;
    const controller = new AbortController();
    const { signal } = controller;
    let timer: number | undefined;
    let reading = false;
    let changed = false;
    let snapshotBytes: number | undefined;

    async function load() {
      if (reading) return;
      reading = true;
      const requestedBytes = snapshotBytes;
      const announced = changed;
      changed = false;
      setLoading(true);
      try {
        const response = await fetchEngineFile(workspace, path, signal);
        const data = await response.arrayBuffer();
        if (signal.aborted) return;
        const text = new TextDecoder().decode(data);
        setRows(parseJsonLines<T>(text, running));
        loadedBytes.current = data.byteLength;
        setError("");
      } catch (reason) {
        if (signal.aborted) return;
        const optional = requestedBytes === undefined && !announced && !loadedBytes.current;
        if (optional && reason instanceof Error && reason.message === "文件不存在") {
          setError("");
        } else {
          setError(reason instanceof Error ? reason.message : "读取文件失败");
        }
      } finally {
        reading = false;
        if (!signal.aborted) {
          const grew = snapshotBytes !== requestedBytes && (snapshotBytes ?? 0) > loadedBytes.current;
          if ((changed || grew) && timer === undefined) void load();
          else setLoading(false);
        }
      }
    }

    readSnapshot.current = size => {
      snapshotBytes = size;
      if (size !== undefined && size <= loadedBytes.current) return;
      if (reading || timer !== undefined) return;
      void load();
    };
    const unsubscribe = running ? subscribeEngineEvents(event => {
      if (event.workspaceId && event.workspaceId !== workspace) return;
      const update = runUpdatedCell(event);
      if (update?.trace !== trace || update.runId !== runId
        || update.caseId !== caseId || update.deviceId !== deviceId) return;
      changed = true;
      if (timer !== undefined) return;
      timer = window.setTimeout(() => {
        timer = undefined;
        void load();
      }, 200);
    }) : undefined;
    return () => {
      readSnapshot.current = undefined;
      unsubscribe?.();
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [workspace, runId, caseId, deviceId, cell.attempt, status, trace, subscribeEngineEvents]);

  useEffect(() => {
    readSnapshot.current?.(bytes);
  }, [bytes, status, subscribeEngineEvents]);

  return { rows, loading, error };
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
  onManage,
  groups,
  selectedRunId,
  selectedWorkspaceId,
  onSelect,
  caseIndex,
  loading,
  error,
  query,
  setQuery,
  appFilter,
  setAppFilter,
  appOptions,
  onNew,
  canCreate,
  emptyDescription,
}: {
  onManage: () => void;
  groups: RunGroup[];
  selectedRunId: string;
  selectedWorkspaceId: string;
  onSelect: (run: ApplicationRun) => void;
  caseIndex: Map<string, CaseSummary>;
  loading: boolean;
  error: string;
  query: string;
  setQuery: (value: string) => void;
  appFilter: string;
  setAppFilter: (value: string) => void;
  appOptions: RunAppOption[];
  onNew: () => void;
  canCreate: boolean;
  emptyDescription: string;
}) {
  const selectedKey = selectedRunId ? runScopeKey(selectedWorkspaceId, selectedRunId) : "";
  const selectedRoot = groupRootId(selectedKey, groups);
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set(selectedRoot ? [selectedRoot] : []));
  useEffect(() => {
    if (!selectedRoot) return;
    setExpanded(current => current.has(selectedRoot) ? current : new Set(current).add(selectedRoot));
  }, [selectedRoot]);
  return (
    <aside className="s4-runs-history s4-runs-pane" aria-label="运行历史">
      <div className="s4-pane-head">
        <span className="s4-pane-title">运行历史</span>
        <Button size="sm" variant="ghost" onClick={onManage} aria-label="管理运行记录">管理</Button>
        <span className="s4-pane-count">{groups.reduce((total, group) => total + group.children.length + 1, 0)}</span>
      </div>
      <div className="s4-history-search" style={{ display: "grid", gap: "var(--s2)" }}>
        <label className="s4-search">
          <Search size={14} strokeWidth={1.75} aria-hidden="true" />
          <input
            value={query}
            onChange={event => setQuery(event.target.value)}
            placeholder="搜索用例、应用或运行"
            aria-label="搜索所有应用的运行"
          />
        </label>
        {appOptions.length > 0 && (
          <select
            value={appFilter}
            aria-label="按应用筛选运行"
            onChange={event => setAppFilter(event.target.value)}
          >
            <option value="all">全部应用</option>
            {appOptions.map(item => (
              <option key={item.key} value={item.key}>{appOptionLabel(item, appOptions)}</option>
            ))}
          </select>
        )}
      </div>
      <div className="s4-runs-scroll s4-history-scroll">
        {loading && !groups.length ? (
          <div className="s4-pane-pad"><Skeleton lines={7} /></div>
        ) : error ? (
          <p className="s4-inline-error s4-pane-pad" role="alert">{error}</p>
        ) : !groups.length ? (
          <EmptyState
            title={query
              ? "没有匹配的运行"
              : appFilter !== "all"
                ? "这个应用还没有运行"
                : canCreate ? "还没有运行" : "运行记录暂不可用"}
            description={query
              ? "换一个应用名、用例名或运行 ID 试试。"
              : appFilter !== "all"
                ? "切换到全部应用，或为这个应用开始第一次运行。"
                : emptyDescription}
            action={query || !canCreate ? undefined : <Button variant="secondary" size="sm" icon={<Plus size={16} strokeWidth={1.75} />} onClick={onNew}>新建运行</Button>}
          />
        ) : groups.map(group => {
          const rootKey = runIdentity(group.root);
          const open = expanded.has(rootKey);
          const titles = runTitles(group.root, caseIndex);
          const children = group.children;
          const resolution = group.root.rerunResolution;
          const resolvedStatus = resolution?.status;
          const recoveredLabel = recoveredRerunLabel(group.root);
          const originalLabel = originalFailureLabel(group.root);
          const originalUnverified = originalUnverifiedLabel(group.root);
          const recoveredUnverified = recoveredUnverifiedLabel(group.root);
          const unresolvedUnverified = unresolvedUnverifiedLabel(group.root);
          const remainingUnverified = remainingUnverifiedLabel(group.root);
          return (
            <div className="s4-history-group" key={rootKey}>
              <div className="s4-history-row-wrap">
                <button
                  type="button"
                  className={"s4-history-row" + (selectedKey === rootKey ? " is-selected" : "")}
                  onClick={() => onSelect(group.root)}
                >
                  <div className="s4-history-row-top">
                    <span className="s4-history-statuses">
                      <RunStatusBadge
                        status={resolvedStatus ?? group.root.status}
                        label={resolvedStatus && resolution
                          ? resolutionStatusLabel(resolution)
                          : runPhaseLabel(group.root)}
                        dot
                      />
                      {originalLabel && <Badge tone="err">{originalLabel}</Badge>}
                      {resolution && resolution.originalUndispatched > 0 && (
                        <Badge tone="info">补跑通过 {resolution.recoveredUndispatched}/{resolution.originalUndispatched}</Badge>
                      )}
                      {originalUnverified && <Badge tone="warn">{originalUnverified}</Badge>}
                      {recoveredLabel && <Badge tone="warn">{recoveredLabel}</Badge>}
                      {recoveredUnverified && <Badge tone="info">{recoveredUnverified}</Badge>}
                      {unresolvedUnverified && <Badge tone="warn">{unresolvedUnverified}</Badge>}
                      {remainingUnverified && <Badge tone="warn">{remainingUnverified}</Badge>}
                    </span>
                    <span className="s4-history-time">{relativeWhen(runStartedAt(group.root))}</span>
                  </div>
                  <span className="s4-history-title">
                    <strong title={summaryTitle(titles)}>{summaryTitle(titles)}</strong>
                    {group.root.evidenceIncomplete && <Badge tone="warn">缺证</Badge>}
                    <CleanupMarker errors={group.root.cleanupErrors} />
                  </span>
                  <span className="s4-history-meta" title={`${runKindLabel(group.root.kind)} · ${formatDuration(runDuration(group.root))}`}>
                    {group.root.appName || "未命名应用"}
                    {" · "}
                    {runKindLabel(group.root.kind)}
                    {" · "}
                    {formatDuration(runDuration(group.root))}
                    {runDeviceIds(group.root).length ? ` · ${runDeviceIds(group.root).length} 台设备` : ""}
                    {children.length ? ` · ${children.length} 次复跑` : ""}
                  </span>
                </button>
                {!!children.length && (
                  <button
                    type="button"
                    className="s4-history-toggle"
                    aria-label={open ? "收起复跑记录" : "展开复跑记录"}
                    aria-expanded={open}
                    onClick={() => setExpanded(current => {
                      const next = new Set(current);
                      if (next.has(rootKey)) next.delete(rootKey);
                      else next.add(rootKey);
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
                  className={"s4-history-row s4-history-child" + (selectedKey === runIdentity(child) ? " is-selected" : "")}
                  key={runIdentity(child)}
                  onClick={() => onSelect(child)}
                >
                  <div className="s4-history-row-top">
                    <RunStatusBadge status={child.status} label={runPhaseLabel(child)} dot />
                    <span className="s4-history-time">{relativeWhen(runStartedAt(child))}</span>
                  </div>
                  <span className="s4-history-title">
                    <strong>复跑 {child.runId.slice(0, 8)}</strong>
                    {child.evidenceIncomplete && <Badge tone="warn">缺证</Badge>}
                    <CleanupMarker errors={child.cleanupErrors} />
                  </span>
                  <span className="s4-history-meta">
                    {child.appName || "未命名应用"}
                    {" · "}
                    {formatDuration(runDuration(child))}
                  </span>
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
  deviceStats,
  selectedCell,
  selectedRef,
  detailOpen,
  onSelect,
  onShowSource,
  onOpenDevice,
}: {
  rows: MatrixRow[];
  deviceIds: string[];
  devices: readonly RunDeviceSnapshot[];
  deviceStats: RunGet["deviceStats"];
  selectedCell?: RunCell;
  selectedRef: React.RefObject<HTMLButtonElement | null>;
  detailOpen: boolean;
  onSelect: (cell: RunCell) => void;
  onShowSource: (path: string) => void;
  onOpenDevice: (deviceId: string) => void;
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
      let unverified = 0;
      let notApplicable = 0;
      let total = 0;
      for (const row of groupRows) {
        for (const deviceId of deviceIds) {
          const cell = row.cells[deviceId];
          if (!cell) continue;
          if (isNotApplicableCell(cell)) {
            notApplicable += 1;
            continue;
          }
          total += 1;
          if (cell.status === "passed") passed += 1;
          if (cell.status === "failed") failed += 1;
          if (cell.status === "unverified") unverified += 1;
        }
      }
      return { path, rows: groupRows, passed, failed, unverified, notApplicable, total };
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
            <DeviceMatrixHeadCell deviceId={deviceId} devices={devices} summary={deviceStats?.find(row => row.deviceId === deviceId)} onOpen={onOpenDevice} />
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
                ref={isCollapsed && group.rows.some(row => row.caseId === selectedCell?.caseId) ? selectedRef : undefined}
                aria-expanded={!isCollapsed}
                onClick={() => toggleGroup(group.path)}
              >
                {isCollapsed
                  ? <ChevronRight size={14} strokeWidth={1.75} />
                  : <ChevronDown size={14} strokeWidth={1.75} />}
                <strong title={group.path}>{group.path}</strong>
                <span className="s4-matrix-group-stats">
                  {[
                    group.total > 0 ? `${group.passed}/${group.total} 通过` : "",
                    group.failed ? `${group.failed} 失败` : "",
                    group.unverified ? `${group.unverified} 无法判定` : "",
                    group.notApplicable ? `${group.notApplicable} 不适用` : "",
                  ].filter(Boolean).join(" · ")}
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
                  const selected = cell === selectedCell;
                  return (
                    <div className="s4-matrix-unit" role="cell" key={deviceId}>
                      <button
                        type="button"
                        ref={selected ? selectedRef : undefined}
                        aria-expanded={selected && detailOpen}
                        className={"s4-matrix-cell is-" + cell.status + (selected ? " is-selected" : "")}
                        onClick={() => onSelect(cell)}
                      >
                        <RunStatusBadge
                          status={cell.status}
                          reason={cell.reason}
                          label={isNotApplicableCell(cell) ? "不适用" : undefined}
                          dot
                        />
                        {(cell.attempts ?? 0) > 1
                          ? <span>{cell.passedAttempts ?? 0}/{cell.attempts} 通过</span>
                          : <span>{cell.aiTiming?.inFlight ? "等待 AI" : cellDurationLabel(cell)}</span>}
                        {cell.evidenceIncomplete && <TriangleAlert aria-label="证据不完整" size={14} />}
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

function CapabilityBoxes({ step }: { step: RunStep }) {
  const fact = step.facts?.capability;
  if (!fact?.width || !fact.height) return null;
  const boxes = fact.matches?.map(({ bounds, score }) => ({
    bounds: [bounds.x, bounds.y, bounds.x + bounds.width, bounds.y + bounds.height],
    confidence: score,
  })) ?? fact.boxes ?? [];
  return boxes.map(({ bounds: [x, y, right, bottom], confidence }, index) => (
    <span className="s4-vision-box" key={index} style={{
      left: x / fact.width * 100 + "%", top: y / fact.height * 100 + "%",
      width: (right - x) / fact.width * 100 + "%", height: (bottom - y) / fact.height * 100 + "%",
    }}>
      <span>{(confidence * 100).toFixed(1)}%</span>
    </span>
  ));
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
      <div className="s4-vision-frame">
        <img src={file.url} alt={`步骤 ${step.index} 截图`} />
        <CapabilityBoxes step={step} />
      </div>
      <figcaption>步骤 {step.index} · {step.facts?.capability?.id ?? step.action}
        {step.facts?.capability && <> · {step.facts.capability.matches?.length ?? step.facts.capability.boxes?.length ?? 0} 个结果</>}
      </figcaption>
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
  const directory = cellDirectory(runId, cell);
  const file = useEngineFile(workspace, directory + "/device.log", "text");
  const metadata = useEngineFile(workspace, directory + "/device-log-status.json", "text");
  if (file.loading || metadata.loading) return <Skeleton lines={8} />;
  let recording: { status?: string; reason?: string } = {};
  if (metadata.text) {
    try {
      recording = JSON.parse(metadata.text);
    } catch {
      return <p className="s4-inline-error" role="alert">无法解析设备日志采集状态</p>;
    }
  }
  if (recording.status === "unsupported") return <EmptyState title="此设备不支持日志采集" />;
  if (file.error && file.error !== "文件不存在") return <p className="s4-inline-error" role="alert">{file.error}</p>;
  if (!file.text && recording.status !== "failed") {
    if (cell.status === "running") return <EmptyState title="等待设备输出日志" />;
    if (recording.status === "recorded") return <EmptyState title="当前归档中没有日志文件" />;
    if (recording.status === "empty") {
      const reasons: Record<string, string> = {
        DEVICE_LOG_STREAM_NO_OUTPUT: "整批运行期间，设备日志流没有输出。",
        DEVICE_LOG_TIMESTAMP_MISSING: "日志缺少可识别的时间戳，无法归属到具体用例。",
        DEVICE_LOG_NO_RECORDS_IN_WINDOW: "设备有日志输出，这次执行的时间范围内没有匹配记录。",
      };
      return <EmptyState title="此格没有设备日志" description={reasons[recording.reason ?? ""]} />;
    }
    return <EmptyState title="此格没有采集到设备日志" />;
  }
  return <>
    {cell.evidenceIncomplete && !recording.status && file.text && (
      <p className="s4-inline-error" role="alert">缺少采集状态，无法确认以下日志是否完整。</p>
    )}
    {recording.status === "failed" && <p className="s4-inline-error" role="alert">
      {file.text ? "日志采集中断，以下为已保存的部分" : "设备日志采集失败"}
      {recording.reason && <code> {recording.reason}</code>}
    </p>}
    {file.text && <pre className="s4-code-block s4-log">{file.text}</pre>}
  </>;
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

function systemAlertLabel(text: string) {
  if (!text) return;
  try {
    const evidence = JSON.parse(text);
    if (evidence.appContext !== "com.apple.springboard") return;
    const nodes: UINode[] = [...evidence.tree];
    for (const node of nodes) {
      if (node.visible && node.role === "alert" && node.package === evidence.appContext) {
        return node.label || node.text || "系统提示";
      }
      if (node.children) nodes.push(...node.children);
    }
  } catch {
    // Only an identifiable alert in the archived tree can support this hint.
    return;
  }
}

function SystemAlertEvidence({ workspace, path }: { workspace: string; path: string }) {
  const file = useEngineFile(workspace, path, "text");
  const label = useMemo(() => systemAlertLabel(file.text), [file.text]);
  if (!label) return null;
  return <Banner tone="warn">失败时屏幕上有系统弹窗「{label}」</Banner>;
}

function RunReason({
  cell,
  workspace,
  devices,
  onOpenDevice,
}: {
  cell: RunCell;
  workspace: string;
  devices: readonly RunDeviceSnapshot[];
  onOpenDevice?: (deviceId: string) => void;
}) {
  const reason = cell.reason;
  if (!reason) return null;
  const code = runErrorCode(reason);
  if (isNotApplicableCell(cell)) {
    return <p className="s4-detail-reason is-muted">当前平台不适用此用例，不计入失败或通过。</p>;
  }
  if (cell.status === "unverified") {
    if (code === "MODEL_CAPABILITY_NOT_CONFIGURED") {
      return (
        <p className="s4-detail-reason is-unverified">
          运行时未配置视觉模型。{" "}
          <a href={routeHash("settings", { workspaceId: workspace, settingsTab: "model" })}>配置视觉模型</a>
        </p>
      );
    }
    return <p className="s4-detail-reason is-unverified">无法判定：{runReasonLabel(reason)}</p>;
  }
  const snapshotDevice = devices.find(device => device.deviceId === cell.deviceId);
  const signing = snapshotDevice?.platform === "harmony" && snapshotDevice.kind === "physical"
    && (code === "HARMONY_SIGNING_CERT_PROFILE_MISMATCH" || code === "HARMONY_SIGNING_PROFILE_NOT_CONFIGURED");
  const title = signing ? "HarmonyOS 签名诊断" : "iPhone 故障诊断";
  const diagnostic = signing ? {
    code,
    stage: "本机加签",
    summary: code === "HARMONY_SIGNING_CERT_PROFILE_MISMATCH"
      ? "开发证书与描述文件授权的证书不匹配。"
      : "该包名缺少调试描述文件。",
    action: "在设备菜单中导入对应项目的 build-profile.json5。准备设备时选「导入执行器签名」，安装被测应用时选「导入应用签名」。",
  } : iphoneDiagnostic(reason, snapshotDevice);
  if (!diagnostic) {
    return <p className="s4-detail-reason">{runReasonLabel(reason)}</p>;
  }
  return (
    <section className="s4-iphone-diagnostic" aria-label={title}>
      <div className="s4-iphone-diagnostic-head">
        <TriangleAlert size={15} strokeWidth={1.75} aria-hidden="true" />
        <strong>{title}</strong>
        <span className="s4-iphone-diagnostic-stage">{diagnostic.stage}</span>
      </div>
      <dl className="s4-iphone-diagnostic-facts">
        <div>
          <dt>依据</dt>
          <dd>{diagnostic.summary}</dd>
        </div>
        <div>
          <dt>操作</dt>
          <dd>{diagnostic.action}</dd>
        </div>
      </dl>
      {onOpenDevice && (
        <Button size="sm" variant="secondary" onClick={() => onOpenDevice(cell.deviceId)}>打开这台设备</Button>
      )}
      <div className="s4-iphone-diagnostic-code">
        <span>错误码</span>
        <code>{diagnostic.code}</code>
      </div>
      {reason.trim() !== diagnostic.code && (
        <details className="s4-iphone-diagnostic-raw">
          <summary>原始错误详情</summary>
          <div>{reason}</div>
        </details>
      )}
    </section>
  );
}

function RunDetail({
  workspace,
  appName,
  run,
  cell,
  bindings,
  bindingsError,
  devices,
  cells,
  attachments,
  attempts,
  requestedStep,
  onAttempt,
  onShowSource,
  onExportCell,
  exportDisabledReason,
  onClose,
  onOpenDevice,
  open = true,
}: {
  workspace: string;
  appName: string;
  run: RunPlan;
  cell: RunCell;
  bindings?: RunGet["bindings"];
  bindingsError?: RunGet["bindingsError"];
  devices: readonly RunDeviceSnapshot[];
  cells: RunCell[];
  attachments: RunAttachment[];
  attempts: RunCell[];
  requestedStep?: number;
  onAttempt: (attempt: number) => void;
  onShowSource: (path: string) => void;
  onExportCell: () => void;
  exportDisabledReason?: string;
  onClose?: () => void;
  onOpenDevice: (deviceId: string) => void;
  open?: boolean;
}) {
  const { online, navigate, workspaces } = useStudio();
  const agentDisabled = workspaces.find(item => item.workspaceId === workspace)?.agentDisabled;
  const [tab, setTab] = useState<DetailTab>("steps");
  const [bindingsOpen, setBindingsOpen] = useState(false);
  const [selectedStepIndex, setSelectedStepIndex] = useState(-1);
  const [selectedFlowId, setSelectedFlowId] = useState("");
  const requestedStepApplied = useRef<number | undefined>(undefined);
  const { rows: rawSteps, loading: stepsLoading, error: stepsError } = useCellTrace<RunStep>(workspace, run.runId, cell, "steps");
  const steps = useMemo(() => [...rawSteps].sort((left, right) => left.index - right.index), [rawSteps]);
  const { rows: flows, loading: flowsLoading, error: flowsError } = useCellTrace<RunFlow>(workspace, run.runId, cell, "flows");
  const selectedFlow = flows.find(flow => flowId(flow) === selectedFlowId);
  const selectedStep = steps.find(step => step.index === selectedStepIndex);
  const failedStep = cell.status === "unverified"
    ? steps.find(step => step.status === "unverified")
    : steps.find(step => step.index === cell.failedStep);
  const deviceSnapshot = devices.find(device => device.deviceId === cell.deviceId);
  const pluginPlacement = cell.status === "failed" || cell.status === "blocked"
    ? "run.failure"
    : "run.detail";
  const reasonCode = cell.reason ? runErrorCode(cell.reason) : "";
  const errorCode = /^[A-Z][A-Z0-9_]+$/.test(reasonCode) ? reasonCode : undefined;
  const pluginStep = pluginPlacement === "run.failure" && cell.failedStep > 0
    ? cell.failedStep
    : selectedStep?.index;
  const laterAttempt = attempts.filter(row => (row.attempt ?? 1) > (cell.attempt ?? 1)
    && (row.status === "passed" || row.status === "failed" || row.status === "unverified"))
    .sort((a, b) => (b.attempt ?? 1) - (a.attempt ?? 1))[0];
  const laterOutcome = needsRerun(cell.status) && laterAttempt
    ? laterAttempt.status === "passed"
      ? "same-cell-passed"
      : laterAttempt.status === "unverified" ? "same-cell-unverified" : "same-cell-failed"
    : undefined;
  const attachmentsByStep = useMemo(() => {
    const map = new Map<number, RunAttachment[]>();
    for (const attachment of attachments) {
      const step = attachment.step ?? 0;
      if (!map.has(step)) map.set(step, []);
      map.get(step)!.push(attachment);
    }
    return map;
  }, [attachments]);
  const detailScroll = useRef<HTMLDivElement>(null);
  const tracePanel = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (requestedStep === undefined) {
      requestedStepApplied.current = undefined;
    } else if (steps.some(step => step.index === requestedStep)) {
      if (requestedStepApplied.current !== requestedStep) {
        requestedStepApplied.current = requestedStep;
        setSelectedStepIndex(requestedStep);
        const saved = window.history.state?.runView;
        if (saved?.hash === window.location.hash && saved.step === requestedStep) {
          setTab(saved.tab);
          const frame = requestAnimationFrame(() => {
            if (detailScroll.current) detailScroll.current.scrollTop = saved.top;
          });
          return () => cancelAnimationFrame(frame);
        }
        revealStep(requestedStep);
        return;
      }
    }
    setSelectedStepIndex(current => {
      if (steps.some(step => step.index === current)) return current;
      const failed = failedStep ?? steps.find(step => ["failed", "fail", "error", "unverified"].includes(step.status.toLowerCase()));
      return failed?.index ?? steps.at(-1)?.index ?? -1;
    });
  }, [steps, failedStep, requestedStep]);
  function stepLocation(step: number) {
    return {
      workspaceId: workspace, runId: run.runId,
      deviceId: cell.deviceId, caseId: cell.caseId, attempt: cell.attempt ?? 1, step,
    };
  }
  // The URL identifies archive facts. Panel state belongs only to this
  // history entry so a shared link always opens the requested step.
  function rememberView(index: number, tab: DetailTab) {
    const hash = window.location.hash;
    const target = routeTarget(hash);
    if (!detailScroll.current || target.page !== "runs" || target.workspaceId !== workspace ||
      target.runId !== run.runId || target.caseId !== cell.caseId || target.deviceId !== cell.deviceId ||
      target.attempt !== cell.attempt || target.step !== index) return;
    const runView = { hash, step: index, tab, top: detailScroll.current.scrollTop };
    window.history.replaceState({ ...window.history.state, runView }, "");
  }
  function chooseStep(index: number, view: DetailTab = "steps") {
    requestedStepApplied.current = index;
    setSelectedStepIndex(index);
    setTab(view);
    navigate("runs", stepLocation(index), "replace");
    rememberView(index, view);
  }
  function chooseTab(view: DetailTab) {
    if (selectedStep) chooseStep(selectedStep.index, view);
    else setTab(view);
  }
  function revealStep(index: number) {
    setTab("steps");
    requestAnimationFrame(() => {
      const row = tracePanel.current?.querySelector<HTMLButtonElement>(`[data-step="${index}"]`);
      row?.focus({ preventScroll: true });
      row?.scrollIntoView({ block: "nearest" });
    });
  }
  function openFlow(id: string) {
    setSelectedFlowId(id);
    chooseTab("flows");
  }
  function askVilox() {
    if (agentDisabled || !selectedStep) return;
    const payload = {
      text: askViloxPrompt(workspace, appName, run.runId, cell, selectedStep),
      returnHash: routeHash("runs", stepLocation(selectedStep.index)),
    };
    try {
      window.sessionStorage.setItem(`vilox:ask:${workspace}`, JSON.stringify(payload));
    } catch {
      toast("无法保存问 Vilox 的步骤引用", "err");
      return;
    }
    navigate("overview", { workspaceId: workspace });
  }
  return (
    <>
      <aside
        className={"s4-runs-detail s4-runs-pane" + (open ? " is-open" : "")}
        aria-label="结果详情"
        inert={!open}
      >
      <div className="s4-pane-head">
        <span className="s4-pane-title">详情</span>
        <RunStatusBadge
          status={cell.status}
          reason={cell.reason}
          label={isNotApplicableCell(cell) ? "不适用" : undefined}
        />
        <button
          type="button"
          className="s4-detail-close"
          aria-label="关闭详情"
          onClick={onClose}
        >
          <X size={16} strokeWidth={1.75} />
        </button>
      </div>
      <div
        className="s4-detail-scroll"
        ref={detailScroll}
        onScrollEnd={() => { if (selectedStep) rememberView(selectedStep.index, tab); }}
      >
        <div className="s4-detail-head">
          <div className="s4-detail-title">
            <strong title={cell.title || caseFileName(cell.caseId)}>{cell.title || caseFileName(cell.caseId)}</strong>
            <div style={{ display: "flex", alignItems: "center", flex: "0 0 auto", flexWrap: "nowrap", justifyContent: "flex-end", gap: "var(--s1)" }}>
              <Button
                size="sm"
                variant="ghost"
                icon={<Download size={16} strokeWidth={1.75} />}
                disabledReason={exportDisabledReason}
                onClick={onExportCell}
              >
                导出此格
              </Button>
              {!agentDisabled && (
                <Button
                  size="sm"
                  variant="secondary"
                  icon={<MessageCircleQuestion size={16} strokeWidth={1.75} />}
                  disabled={!selectedStep}
                  disabledReason={!selectedStep ? "先选择一个步骤" : undefined}
                  onClick={askVilox}
                >
                  问 Vilox
                </Button>
              )}
              <PluginActions
                placement={pluginPlacement}
                context={{
                  version: pkg.version,
                  platform: deviceSnapshot?.platform || undefined,
                  deviceKind: deviceSnapshot?.kind || undefined,
                  runId: run.runId,
                  caseTitle: cell.title || caseFileName(cell.caseId),
                  step: pluginStep,
                  errorCode,
                }}
              />
            </div>
          </div>
          <p>
            {appName ? `${appName} · ` : ""}
            {cell.app?.packageId && `${cell.app.packageId} · `}
            {deviceName(cell.deviceId, devices)}
            {" · "}
            {cellDurationLabel(cell)}
            {cell.status === "failed" && (cell.failedStep ?? 0) > 0
              ? ` · 失败在步骤 ${cell.failedStep}`
              : cell.status === "unverified" ? " · 无法确认断言结果" : ""}
          </p>
          {cell.aiTiming && cell.aiTiming.requests > 0 && !isRunActive(cell.status) && (
            <div className="s4-detail-timing">
              <span>自动化 {formatDuration(cell.automationMs)}</span>
              <span>AI 并发占用 {formatDuration(cell.aiTiming.durationMs)}</span>
              {cell.aiTiming.cumulativeMs !== cell.aiTiming.durationMs && (
                <span>AI 审查累计 {formatDuration(cell.aiTiming.cumulativeMs)}</span>
              )}
              <span>{cell.aiTiming.requests} 次审查{cell.aiTiming.failures ? ` · ${cell.aiTiming.failures} 次审查失败` : ""}</span>
            </div>
          )}
          {attempts.length > 1 && (
            <label className="s4-attempt-picker">
              执行记录
              <select value={cell.attempt} onChange={event => onAttempt(Number(event.target.value))}>
                {attempts.map(row => (
                  <option key={row.attempt} value={row.attempt}>
                    第 {row.attempt} 次 · {runStatus(row.status).label} · {cellDurationLabel(row)}{row.evidenceIncomplete ? " · 缺证" : ""}
                  </option>
                ))}
              </select>
            </label>
          )}
          {cell.evidenceIncomplete && (
            <p className="s4-evidence-gap">本次证据不完整，请查看步骤和设备日志。</p>
          )}
          <RunReason cell={cell} workspace={workspace} devices={devices} onOpenDevice={onOpenDevice} />
          {open && (needsRerun(cell.status) || cell.evidenceIncomplete) && (
            <FailureSummary
              workspace={workspace}
              runId={run.runId}
              cell={cell}
              onStep={index => {
                chooseStep(index);
                revealStep(index);
              }}
              onFlow={openFlow}
              onSource={onShowSource}
            />
          )}
          {cell.status === "failed" && failedStep?.tree && devices.some(d => d.deviceId === cell.deviceId && d.platform === "ios") && (
            <SystemAlertEvidence
              key={failedStep.tree}
              workspace={workspace}
              path={runFilePath(run.runId, cell, failedStep.tree)}
            />
          )}
          {(cell.status === "failed" || cell.status === "unverified") && (
            <div className="s4-detail-failure-actions">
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
          <ReportDeviceSnapshots run={run} cells={cells} />
        </details>

        <div className="s4-detail-tabs">
          <Tabs
            items={[
              { id: "steps", label: "步骤", count: !stepsError && steps.length ? steps.length : undefined },
              { id: "screenshot", label: "截图" },
              { id: "replay", label: "回溯" },
              { id: "tree", label: "界面树" },
              { id: "logs", label: "日志" },
              { id: "flows", label: "流量", count: flowsError ? undefined : flows.length },
            ]}
            value={tab}
            onChange={id => chooseTab(id as DetailTab)}
          />
        </div>

        <div className="s4-detail-body" ref={tracePanel}>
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
              <>
                <RunTrace
                  steps={steps}
                  loading={stepsLoading}
                  error=""
                  cellStatus={cell.status}
                  laterOutcome={laterOutcome}
                  selectedIndex={selectedStepIndex}
                  onSelect={chooseStep}
                  onFlow={openFlow}
                  attachmentsByStep={attachmentsByStep}
                  onOpenEvidence={(step, kind) => chooseStep(step.index, kind)}
                />
                {selectedStep && (selectedStep.screenshot || selectedStep.tree) && !isRunActive(cell.status) && (
                  <RunStepReview
                    key={cellDirectory(run.runId, cell) + ":" + selectedStep.index}
                    workspace={workspace}
                    runId={run.runId}
                    cell={cell}
                    step={selectedStep}
                    steps={steps}
                  />
                )}
              </>
            )
          )}
          {tab === "screenshot" && (
            <ScreenshotView workspace={workspace} runId={run.runId} cell={cell} step={selectedStep} />
          )}
          {tab === "replay" && (
            <RunReplayView
              key={cellDirectory(run.runId, cell) + cell.status}
              workspace={workspace}
              runId={run.runId}
              cell={cell}
              selectedStep={selectedStep}
            />
          )}
          {tab === "tree" && (
            <TreeView workspace={workspace} runId={run.runId} cell={cell} step={selectedStep} />
          )}
          {tab === "logs" && <LogsView key={cellDirectory(run.runId, cell) + cell.status + run.status} workspace={workspace} runId={run.runId} cell={cell} />}
          {tab === "flows" && (
            <FlowsView
              flows={flows}
              loading={flowsLoading}
              error={flowsError}
              selectedFlowId={selectedFlowId}
              onSelectFlow={setSelectedFlowId}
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
        bindings={bindings}
        bindingsError={bindingsError}
        onClose={() => setBindingsOpen(false)}
      />
      <Drawer
        open={Boolean(selectedFlow)}
        onClose={() => setSelectedFlowId("")}
        title="流量详情"
        width={720}
        className="s4-flow-drawer"
      >
        {selectedFlow && (
          <FlowInspector
            key={selectedFlowId}
            readOnly
            workspace={workspace}
            online={online}
            runCell={{ runId: run.runId, caseId: cell.caseId, deviceId: cell.deviceId, attempt: cell.attempt ?? 1 }}
            summary={runFlowSummary(selectedFlow)}
          />
        )}
      </Drawer>
    </>
  );
}

export default function RunsPage() {
  const {
    workspace,
    workspaceInfo,
    online,
    route,
    reconnect,
    subscribeEngineEvents,
    navigate,
    devices,
    devicesStatus,
    refreshDevices,
    workspaces,
    refreshRuns,
  } = useStudio();
  const [runs, setRuns] = useState<ApplicationRun[]>([]);
  const sortedRuns = useMemo(
    () => {
      const unique = new Map<string, ApplicationRun>();
      for (const run of runs) {
        if (workspace && run.workspaceId !== workspace) continue;
        const key = runIdentity(run);
        if (!unique.has(key)) unique.set(key, run);
      }
      return [...unique.values()].sort((left, right) => activityTime(right) - activityTime(left));
    },
    [runs, workspace],
  );
  const finishedRuns = useMemo(
    () => sortedRuns.filter(run => !isRunActive(run.status)),
    [sortedRuns],
  );
  const appOptions = useMemo(
    () => runAppOptions(workspaceAppOptions(workspaceInfo), sortedRuns),
    [workspaceInfo, sortedRuns],
  );
  const [caseIndexState, setCaseIndexState] = useState<{
    workspaceId: string;
    index: Map<string, CaseSummary>;
  }>(() => ({ workspaceId: "", index: EMPTY_CASE_INDEX }));
  const [selectedRunId, setSelectedRunId] = useState(() =>
    route.runId && workspace && (!route.workspaceId || route.workspaceId === workspace) ? route.runId : "");
  const [selectedWorkspaceId, setSelectedWorkspaceId] = useState(route.workspaceId || workspace);
  const selectedSummary = useMemo(() => {
    if (!selectedRunId) return undefined;
    return sortedRuns.find(run =>
      run.runId === selectedRunId && (!selectedWorkspaceId || run.workspaceId === selectedWorkspaceId));
  }, [sortedRuns, selectedRunId, selectedWorkspaceId]);
  const routeWorkspaceId = route.runId && (!route.workspaceId || route.workspaceId === workspace)
    ? route.workspaceId || workspace
    : "";
  const detailWorkspace = selectedSummary?.workspaceId
    || routeWorkspaceId
    || (selectedWorkspaceId === workspace ? selectedWorkspaceId : workspace)
    || workspace;
  const caseWorkspaceId = detailWorkspace || workspace;
  const caseIndex = caseIndexState.workspaceId === caseWorkspaceId
    ? caseIndexState.index
    : EMPTY_CASE_INDEX;
  const detailWorkspaceInfo = workspaces.find(item => item.workspaceId === detailWorkspace)
    ?? (detailWorkspace === workspace ? workspaceInfo : undefined);
  const detailAppName = selectedSummary?.appName || "未命名应用";
  const [defaultCell, setDefaultCell] = useState<string>();
  const [detailHidden, setDetailHidden] = useState(false);
  const selectedCellRef = useRef<HTMLButtonElement>(null);
  const loadedKey = detailWorkspace && selectedRunId ? runScopeKey(detailWorkspace, selectedRunId) : "";
  const [loadedState, setLoadedState] = useState<{ key: string; value: RunGet } | null>(null);
  const loaded = loadedState?.key === loadedKey ? loadedState.value : null;
  const [listReady, setListReady] = useState(false);
  const [listLoading, setListLoading] = useState(false);
  const [listError, setListError] = useState("");
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailErrorState, setDetailErrorState] = useState<{ key: string; message: string } | null>(null);
  const detailError = detailErrorState?.key === loadedKey ? detailErrorState.message : "";
  const [refreshKey, setRefreshKey] = useState(0);
  const [detailRefreshKey, setDetailRefreshKey] = useState(0);
  const [query, setQuery] = useState("");
  const [appFilter, setAppFilter] = useState("all");
  const [managementOpen, setManagementOpen] = useState(false);
  const [launcherOpen, setLauncherOpen] = useState(false);
  const [compareOpen, setCompareOpen] = useState(false);
  const [trendsOpen, setTrendsOpen] = useState(false);
  const [timingOpen, setTimingOpen] = useState(false);
  const [timingDeviceId, setTimingDeviceId] = useState("");
  const [cancelOpen, setCancelOpen] = useState(false);
  const [cancelBusy, setCancelBusy] = useState(false);
  const [pauseBusy, setPauseBusy] = useState(false);
  const [rerunBusy, setRerunBusy] = useState(false);
  const [exportBusy, setExportBusy] = useState(false);
  const [importBusy, setImportBusy] = useState(false);
  const [mappingCells, setMappingCells] = useState<RunCell[]>();
  const deviceMapOpen = Boolean(mappingCells);
  const [deviceMapMode, setDeviceMapMode] = useState<"current" | "reproduce">("reproduce");
  const [deviceMapDraft, setDeviceMapDraft] = useState<Record<string, string>>({});
  const [impactOpen, setImpactOpen] = useState(false);
  const bundleInput = useRef<HTMLInputElement>(null);
  const [sourcePath, setSourcePath] = useState("");
  const [sourceRunId, setSourceRunId] = useState("");
  const [sourceMode, setSourceMode] = useState<"execution" | "workspace">("execution");
  const [sourceText, setSourceText] = useState("");
  const [sourceLoading, setSourceLoading] = useState(false);
  const [sourceError, setSourceError] = useState("");
  const appliedInvalidRoute = useRef("");
  const historyEventTimer = useRef<number | undefined>(undefined);
  const detailEventTimer = useRef<number | undefined>(undefined);
  const selectedRunIdRef = useRef("");
  const selectedWorkspaceIdRef = useRef("");
  const previousWorkspace = useRef(workspace);
  const defaultSelectionDone = useRef(Boolean(
    route.runId && (!route.workspaceId || route.workspaceId === workspace),
  ));

  selectedRunIdRef.current = selectedRunId;
  selectedWorkspaceIdRef.current = detailWorkspace;

  useEffect(() => {
    if (previousWorkspace.current === workspace) return;
    previousWorkspace.current = workspace;
    defaultSelectionDone.current = false;
    setSelectedRunId("");
    setSelectedWorkspaceId(workspace);
    setDefaultCell(undefined);
    setDetailHidden(false);
    setAppFilter("all");
    setManagementOpen(false);
    setCompareOpen(false);
    setTrendsOpen(false);
    setTimingOpen(false);
    setCancelOpen(false);
    setMappingCells(undefined);
    setDeviceMapDraft({});
    setImpactOpen(false);
  }, [workspace]);

  useEffect(() => {
    if (appFilter !== "all" && !appOptions.some(item => item.key === appFilter)) {
      setAppFilter("all");
    }
  }, [appFilter, appOptions]);

  useEffect(() => {
    if (!route.runId) {
      appliedInvalidRoute.current = "";
      return;
    }
    if (!workspace || (route.workspaceId && route.workspaceId !== workspace)) return;
    const match = sortedRuns.find(run => run.runId === route.runId && run.workspaceId === workspace);
    if (match) appliedInvalidRoute.current = "";
    const routeKey = runScopeKey(workspace, route.runId);
    if (!match && !listReady) {
      if (appliedInvalidRoute.current === routeKey) return;
      if (selectedRunId === route.runId && selectedWorkspaceId === workspace) return;
      setSelectedRunId(route.runId);
      setSelectedWorkspaceId(workspace);
      setDefaultCell(undefined);
      setDetailHidden(false);
      return;
    }
    const target = match ?? (listReady ? sortedRuns[0] : undefined);
    if (!target) {
      if (listReady && selectedRunId) {
        setSelectedRunId("");
        setSelectedWorkspaceId(workspace);
        setDefaultCell(undefined);
      }
      return;
    }
    if (!match && appliedInvalidRoute.current === routeKey
      && selectedRunId === target.runId && selectedWorkspaceId === target.workspaceId) return;
    if (!match) appliedInvalidRoute.current = routeKey;
    if (selectedRunId === target.runId && selectedWorkspaceId === target.workspaceId) return;
    setSelectedRunId(target.runId);
    setSelectedWorkspaceId(target.workspaceId);
    setDefaultCell(undefined);
    setDetailHidden(false);
  }, [route.runId, route.workspaceId, workspace, selectedRunId, selectedWorkspaceId, sortedRuns, listReady]);

  useEffect(() => {
    if (defaultSelectionDone.current || !online || selectedRunId || !sortedRuns.length) return;
    defaultSelectionDone.current = true;
    const newest = sortedRuns[0];
    setSelectedRunId(newest.runId);
    setSelectedWorkspaceId(newest.workspaceId);
    setDefaultCell(undefined);
    setDetailHidden(false);
  }, [online, selectedRunId, sortedRuns]);

  useEffect(() => {
    if (!online || !workspace) {
      setRuns([]);
      setListReady(false);
      setListLoading(false);
      setListError("");
      return;
    }
    let active = true;
    setListLoading(true);
    setListError("");
    setListReady(false);
    void listRuns(workspace)
      .then(values => {
        if (!active) return;
        setRuns(values.map(run => ({
          ...run,
          workspaceId: workspace,
          appName: run.appName || "",
        })));
        setListReady(true);
      })
      .catch(reason => {
        if (active) setListError(reason instanceof Error ? reason.message : "运行列表读取失败");
      })
      .finally(() => {
        if (active) setListLoading(false);
      });
    return () => {
      active = false;
    };
  }, [online, workspace, refreshKey]);

  useEffect(() => {
    if (!sourcePath || !detailWorkspace || !online) return;
    let active = true;
    setSourceLoading(true);
    setSourceError("");
    setSourceText("");
    const readSource = sourceMode === "execution"
      ? readEngineText(detailWorkspace, `runs/${sourceRunId}/inputs/files/${sourcePath}`)
          .catch(reason => {
            if (reason instanceof Error && reason.message === "文件不存在") {
              throw new Error("这次运行没有归档该源码文件，无法展示执行时的版本");
            }
            throw reason;
          })
      : caseApi.read(detailWorkspace, sourcePath).then(value => value.source);
    void readSource
      .then(value => {
        if (!active) return;
        setSourceText(value);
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
  }, [sourcePath, sourceRunId, sourceMode, detailWorkspace, online]);

  function showSource(path: string) {
    if (!selectedRunId) return;
    setSourceRunId(selectedRunId);
    setSourcePath(path);
    setSourceMode("execution");
  }

  useEffect(() => {
    if (!online) return;
    const unsubscribe = subscribeEngineEvents(event => {
      // Only run events invalidate the runs cache: a dense capture.flow stream
      // must not keep resetting this timer, and unrelated events carry no run
      // change. The disk record stays the source of truth; the event is only
      // the invalidation notice.
      if (event.kind !== "run.updated" && event.kind !== "engine.events.gap") return;
      if (event.workspaceId && selectedWorkspaceIdRef.current
        && event.workspaceId !== selectedWorkspaceIdRef.current) return;
      const cell = runUpdatedCell(event);
      if (cell) {
        if (cell.trace || cell.runId !== selectedRunIdRef.current) return;
        if (detailEventTimer.current === undefined) {
          detailEventTimer.current = window.setTimeout(() => {
            detailEventTimer.current = undefined;
            setDetailRefreshKey(value => value + 1);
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
      historyEventTimer.current = undefined;
      detailEventTimer.current = undefined;
      unsubscribe();
    };
  }, [online, subscribeEngineEvents]);

  useEffect(() => {
    if (!caseWorkspaceId || !online) {
      setCaseIndexState({ workspaceId: caseWorkspaceId, index: EMPTY_CASE_INDEX });
      return;
    }
    let active = true;
    setCaseIndexState({ workspaceId: caseWorkspaceId, index: EMPTY_CASE_INDEX });
    void listCases(caseWorkspaceId)
      .then(values => {
        if (!active) return;
        const index = new Map<string, CaseSummary>();
        for (const value of values) {
          index.set(value.path, value);
          index.set(caseFileName(value.path), value);
        }
        setCaseIndexState({ workspaceId: caseWorkspaceId, index });
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [caseWorkspaceId, online]);

  useEffect(() => {
    setLoadedState(null);
    setDetailErrorState(null);
    setMappingCells(undefined);
    setDeviceMapDraft({});
    setSourcePath("");
    setSourceRunId("");
    setSourceMode("execution");
    setSourceText("");
    setSourceError("");
    setCompareOpen(false);
    setTrendsOpen(false);
    setCancelOpen(false);
  }, [selectedRunId, selectedWorkspaceId]);

  useEffect(() => {
    if (!detailWorkspace || !online || !selectedRunId) {
      setLoadedState(null);
      setDetailLoading(false);
      setDetailErrorState(null);
      return;
    }
    const targetKey = runScopeKey(detailWorkspace, selectedRunId);
    let active = true;
    setDetailLoading(true);
    setDetailErrorState(null);
    let timer: number | undefined;
    // Only the Engine executing the run receives its run.updated events.
    async function readDetail() {
      try {
        const value = await getRun(detailWorkspace, selectedRunId);
        if (!active) return;
        setLoadedState({ key: targetKey, value });
        if (value.externalExecution) {
          timer = window.setTimeout(readDetail, 800);
        } else if (timer !== undefined) {
          setRefreshKey(key => key + 1);
        }
      } catch (reason) {
        if (active) {
          setDetailErrorState({
            key: targetKey,
            message: reason instanceof Error ? reason.message : "运行详情读取失败",
          });
        }
      } finally {
        if (active) setDetailLoading(false);
      }
    }
    void readDetail();
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, [detailWorkspace, online, selectedRunId, refreshKey, detailRefreshKey]);

  const runTimings = loaded?.timings;
  const selectedRun = loaded?.run.runId === selectedRunId ? loaded.run : undefined;
  const deviceList = selectedRun?.snapshot?.devices ?? [];
  const selectedResult = selectedRun ? loaded?.result ?? null : null;
  const matrix = useMemo(
    () => buildMatrix(selectedRun, loaded?.matrix, caseIndex),
    [selectedRun, loaded?.matrix, caseIndex],
  );
  const applicableCells = useMemo(
    () => matrix.cells.filter(cell => !isNotApplicableCell(cell)),
    [matrix.cells],
  );
  // Rank individual attempts so that a slow attempt opens its own trace.
  const timingCells = useMemo(
    () => (selectedResult?.cells ?? applicableCells).filter(cell => !isNotApplicableCell(cell)),
    [selectedResult?.cells, applicableCells],
  );
  const routeMatchesSelectedRun = Boolean(selectedRun && selectedRun.runId === route.runId
    && (!route.workspaceId || route.workspaceId === detailWorkspace));
  const previousCell = defaultCell
    ? matrix.cells.find(cell => cellKey(cell.caseId, cell.deviceId) === defaultCell)
    : undefined;
  function matchesRoute(cell: RunCell) {
    return (!route.caseId || cell.caseId === route.caseId) &&
      (!route.deviceId || cell.deviceId === route.deviceId);
  }
  const routeCell = routeMatchesSelectedRun && (route.caseId || route.deviceId)
    ? (previousCell && matchesRoute(previousCell) ? previousCell : matrix.cells.find(matchesRoute))
    : undefined;
  // A live matrix can change order. Keep the first automatic choice until
  // that cell disappears. Explicit choices belong to the history entry.
  const selectedCell = routeCell
    ?? previousCell
    ?? matrix.cells.find(cell => needsRerun(cell.status))
    ?? matrix.cells.find(cell => cell.evidenceIncomplete)
    ?? matrix.cells.find(cell => selectedRun?.cleanupErrors?.some(error => error.deviceId === cell.deviceId))
    ?? matrix.cells.find(cell => !isNotApplicableCell(cell))
    ?? matrix.cells[0];
  const selectedCellKey = selectedCell && cellKey(selectedCell.caseId, selectedCell.deviceId);
  useEffect(() => {
    if (selectedCellKey) setDefaultCell(selectedCellKey);
  }, [selectedCellKey]);
  useEffect(() => {
    if (route.caseId || route.deviceId || route.step) setDetailHidden(false);
  }, [route.runId, route.caseId, route.deviceId, route.attempt, route.step]);

  function selectCell(cell: RunCell, attempt = cell.attempt) {
    setDetailHidden(false);
    if (cell.caseId === selectedCell?.caseId && cell.deviceId === selectedCell.deviceId
      && attempt === selectedCellWithTitle?.attempt) return;
    navigate("runs", {
      workspaceId: detailWorkspace,
      runId: selectedRunId,
      caseId: cell.caseId,
      deviceId: cell.deviceId,
      attempt,
    }, "replace");
  }

  function openDeviceTiming(deviceId: string) {
    setTimingDeviceId(deviceId);
    setTimingOpen(true);
  }

  function focusRun(workspaceId: string, runId: string, options?: {
    cell?: Pick<RunCell, "caseId" | "deviceId" | "attempt">;
    clearQuery?: boolean;
  }) {
    if (options?.clearQuery) setQuery("");
    setTrendsOpen(false);
    setCompareOpen(false);
    setSelectedWorkspaceId(workspaceId);
    setSelectedRunId(runId);
    setDefaultCell(undefined);
    setDetailHidden(false);
    const cell = options?.cell;
    navigate("runs", { workspaceId, runId, caseId: cell?.caseId, deviceId: cell?.deviceId, attempt: cell?.attempt });
  }

  function openCell(workspaceId: string, runId: string, cell: RunCell) {
    setAppFilter("all");
    focusRun(workspaceId, runId, { cell, clearQuery: true });
  }

  const appScopedRuns = useMemo(() => {
    if (appFilter === "all") return sortedRuns;
    const selectedApp = appOptions.find(item => item.key === appFilter);
    return selectedApp ? sortedRuns.filter(run => runMatchesApp(run, selectedApp, appOptions)) : [];
  }, [sortedRuns, appFilter, appOptions]);

  const allGroups = useMemo(() => groupsOf(appScopedRuns), [appScopedRuns]);
  const groups = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return allGroups;
    return allGroups.filter(group => {
      return [group.root, ...group.children].some(run => {
        const titles = runTitles(run, caseIndex).join(" ");
        const haystack = `${titles} ${run.appName ?? ""} ${run.appIds?.join(" ") ?? ""} ${run.runId} ${runKindLabel(run.kind)}`;
        return haystack.toLowerCase().includes(needle);
      });
    });
  }, [allGroups, query, caseIndex]);

  const selectedResolution = selectedRun ? loaded?.rerunResolution : selectedSummary?.rerunResolution;
  const attempts = selectedResult?.cells.filter(row =>
    row.caseId === selectedCell?.caseId && row.deviceId === selectedCell.deviceId,
  ) ?? [];
  const selectedCellAttempt = routeCell ? route.attempt : undefined;
  const selectedAttempt = attempts.find(row =>
    row.attempt === (selectedCellAttempt ?? selectedCell?.attempt),
  ) ?? selectedCell;
  const selectedCellWithTitle = selectedAttempt
    ? { ...selectedAttempt, title: selectedAttempt.title || runCaseTitle(selectedRun, selectedAttempt.caseId, caseIndex) }
    : undefined;
  const selectedCellAppName = selectedRun && selectedCellWithTitle
    ? plannedCase(selectedRun, selectedCellWithTitle.caseId)?.appName || ""
    : "";
  const requestedStep = selectedCellWithTitle && routeMatchesSelectedRun
    && (!route.caseId || selectedCellWithTitle.caseId === route.caseId)
    && (!route.deviceId || selectedCellWithTitle.deviceId === route.deviceId)
    && (route.attempt === undefined || selectedCellWithTitle.attempt === route.attempt)
    ? route.step
    : undefined;
  const active = isRunActive(selectedRun?.status);
  const exportDisabledReason = active ? "整次运行结束后可导出" : exportBusy ? "正在导出" : undefined;
  const counts = countCells(matrix.cells);
  const notApplicableCount = matrix.cells.filter(isNotApplicableCell).length;
  const skippedOnlyCount = counts.skipped - notApplicableCount;
  const applicableDeviceStats = useMemo(() => {
    const stats = loaded?.deviceStats ?? [];
    if (!stats.length || notApplicableCount === 0) return stats;
    const excludedByDevice = new Map<string, number>();
    for (const cell of matrix.cells) {
      if (!isNotApplicableCell(cell)) continue;
      excludedByDevice.set(cell.deviceId, (excludedByDevice.get(cell.deviceId) ?? 0) + 1);
    }
    return stats.flatMap(stat => {
      const excluded = excludedByDevice.get(stat.deviceId) ?? 0;
      if (!excluded) return [stat];
      const total = Math.max(0, stat.total - excluded);
      if (total === 0) return [];
      return [{
        ...stat,
        total,
        finished: Math.max(0, stat.finished - excluded),
        skipped: Math.max(0, stat.skipped - excluded),
      }];
    });
  }, [loaded?.deviceStats, matrix.cells, notApplicableCount]);
  const failedCells = matrix.cells.filter(cell => needsRerun(cell.status));
  const replayImported = Boolean(selectedRun?.sourceRunId) && failedCells.length === 0;
  const remainingCount = loaded?.remainingCells?.length ?? 0;
  const rerunCells = replayImported
    ? matrix.cells.filter(cell => cell.status === "passed")
    : failedCells;
  const rerunDeviceIds = new Set(mappingCells?.map(cell => cell.deviceId));
  const orderedRerunDeviceIds = (selectedRun?.devices ?? []).filter(
    (id, index, all) => rerunDeviceIds.has(id) && all.indexOf(id) === index,
  );
  const rerunSourceDeviceIds = [
    ...orderedRerunDeviceIds,
    ...[...rerunDeviceIds].filter(id => !orderedRerunDeviceIds.includes(id)),
  ];
  const deviceMapAssignments = rerunSourceDeviceIds.map(sourceId => {
    const snapshot = deviceList.find(device => device.deviceId === sourceId);
    const originalLocal = devices.find(device => device.deviceId === sourceId);
    const originalSelectable = Boolean(originalLocal && deviceStatus(originalLocal).selectable);
    const targetId = Object.hasOwn(deviceMapDraft, sourceId)
      ? deviceMapDraft[sourceId]
      : originalSelectable ? sourceId : "";
    const optionsById = new Map<string, DeviceLike>();
    if (originalLocal) optionsById.set(originalLocal.deviceId, originalLocal);
    for (const device of devices) {
      if (rerunDeviceCompatible(snapshot, device)) {
        optionsById.set(device.deviceId, device);
      }
    }
    return {
      sourceId,
      snapshot,
      originalSelectable,
      targetId,
      target: devices.find(device => device.deviceId === targetId),
      options: [...optionsById.values()],
    };
  });
  const unavailableRerunDevices = [...new Set(rerunCells.map(cell => cell.deviceId))].flatMap(sourceId => {
    const local = devices.find(device => device.deviceId === sourceId);
    if (local && deviceStatus(local).selectable) return [];
    const status = local ? deviceStatus(local) : undefined;
    const reason = status ? status.reason || status.label : "本机未连接";
    return [`${deviceName(sourceId, deviceList)}（${reason}）`];
  });
  let deviceMapProblem = "";
  if (deviceMapOpen) {
    if (devicesStatus === "loading") {
      deviceMapProblem = "正在读取本机设备，请稍候。";
    } else if (devicesStatus === "error") {
      deviceMapProblem = "读取本机设备失败，请刷新后重试。";
    } else if (!deviceMapAssignments.length) {
      deviceMapProblem = "这次运行没有待复跑的格。";
    } else {
      const usedTargets = new Map<string, string>();
      for (const item of deviceMapAssignments) {
        const sourceName = deviceName(item.sourceId, deviceList);
        if (!item.targetId) {
          deviceMapProblem = `请为「${sourceName}」选择一台可用的本机设备。`;
          break;
        }
        if (!item.target) {
          deviceMapProblem = `「${sourceName}」选中的本机设备已断开，请重新选择。`;
          break;
        }
        if (item.targetId !== item.sourceId && !rerunDeviceCompatible(item.snapshot, item.target)) {
          deviceMapProblem = item.snapshot?.platform && item.snapshot.kind
            ? "只能映射到同平台、同类型的本机设备。"
            : "原运行未记录设备平台和类型，不能映射到其他设备。";
          break;
        }
        const status = deviceStatus(item.target);
        if (!status.selectable) {
          deviceMapProblem = `「${deviceName(item.target.deviceId, devices)}」当前不可用：${status.reason || status.label}。`;
          break;
        }
        const occupiedBy = usedTargets.get(item.targetId);
        if (occupiedBy) {
          deviceMapProblem = `「${deviceName(occupiedBy, deviceList)}」和「${sourceName}」不能映射到同一台本机设备。`;
          break;
        }
        usedTargets.set(item.targetId, item.sourceId);
      }
    }
  }
  const explicitDeviceMap: RunDeviceMap = {};
  for (const item of deviceMapAssignments) {
    if (item.targetId && item.targetId !== item.sourceId) {
      explicitDeviceMap[item.sourceId] = item.targetId;
    }
  }
  const explicitDeviceMapCount = Object.keys(explicitDeviceMap).length;
  const cleanupErrors = selectedRun?.cleanupErrors ?? [];
  const firstEvidenceGap = selectedResult?.cells.find(cell => cell.evidenceIncomplete);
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
    setListReady(false);
    setRefreshKey(value => value + 1);
    void refreshRuns();
  }

  async function handleRerun(mode: "current" | "reproduce", cells: RunCell[], deviceMap?: RunDeviceMap) {
    const targetWorkspace = detailWorkspace || workspace;
    if (!targetWorkspace || !selectedRunId || !cells.length || rerunBusy) return;
    const mapping = deviceMap && Object.keys(deviceMap).length ? deviceMap : undefined;
    setRerunBusy(true);
    try {
      const result = await rerunRun(targetWorkspace, {
        runId: selectedRunId,
        mode,
        cells: cells.map(({ caseId, deviceId }) => ({ caseId, deviceId })),
        ...(mapping ? { deviceMap: mapping } : {}),
      });
      setMappingCells(undefined);
      setDeviceMapDraft({});
      focusRun(targetWorkspace, result.runId);
      if (targetWorkspace === workspace) bump();
      const mapped = mapping ? Object.keys(mapping).length : 0;
      toast(
        (mode === "current" ? "已使用当前工作区复跑" : "已使用执行时归档复跑")
          + (mapped ? `，已显式映射 ${mapped} 台设备` : ""),
        "ok",
      );
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "复跑失败", "err");
    } finally {
      setRerunBusy(false);
    }
  }

  async function handleCancel() {
    const targetWorkspace = detailWorkspace || workspace;
    if (!targetWorkspace || !selectedRunId || cancelBusy) return;
    setCancelBusy(true);
    try {
      await cancelRun(targetWorkspace, selectedRunId);
      setCancelOpen(false);
      if (targetWorkspace === workspace) bump();
      else setRefreshKey(value => value + 1);
      toast("已取消运行", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "取消失败", "err");
    } finally {
      setCancelBusy(false);
    }
  }

  async function handlePauseToggle(paused: boolean) {
    const targetWorkspace = detailWorkspace || workspace;
    if (!targetWorkspace || !selectedRunId || pauseBusy) return;
    setPauseBusy(true);
    try {
      if (paused) {
        await call("run.resume", targetWorkspace, { runId: selectedRunId });
      } else {
        await call("run.pause", targetWorkspace, { runId: selectedRunId });
      }
      if (targetWorkspace === workspace) bump();
      else setRefreshKey(value => value + 1);
      toast(paused ? "已继续派发" : "已请求在格边界暂停派发", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : (paused ? "继续失败" : "暂停失败"), "err");
    } finally {
      setPauseBusy(false);
    }
  }

  async function handleResumeRemaining() {
    const targetWorkspace = detailWorkspace || workspace;
    if (!targetWorkspace || !selectedRunId || rerunBusy || !remainingCount) return;
    setRerunBusy(true);
    try {
      const result = await rerunRun(targetWorkspace, { runId: selectedRunId, remainingOnly: true });
      focusRun(targetWorkspace, result.runId);
      if (targetWorkspace === workspace) bump();
      toast("已按原输入提交剩余格", "ok");
    } catch (reason) {
      setDetailRefreshKey(value => value + 1);
      toast(reason instanceof Error ? reason.message : "补跑未派发格失败", "err");
    } finally {
      setRerunBusy(false);
    }
  }

  async function handleExport(cell?: RunCell) {
    const targetWorkspace = detailWorkspace || workspace;
    if (!targetWorkspace || !selectedRunId || exportDisabledReason) return;
    setExportBusy(true);
    try {
      const result = await exportRun(targetWorkspace, {
        runId: selectedRunId,
        ...(cell ? { cells: [{ caseId: cell.caseId, deviceId: cell.deviceId }] } : {}),
      });
      const root = detailWorkspaceInfo?.root?.replace(/\/+$/, "");
      const path = root && result.path.startsWith(root + "/")
        ? result.path.slice(root.length + 1)
        : result.path;
      await downloadEngineFile(targetWorkspace, path, fileName(result.path));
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
      setQuery("");
      setAppFilter("all");
      focusRun(workspace, result.runId);
      bump();
      const source = result.sourceRunId && result.sourceRunId !== result.runId
        ? `，来源运行 ${result.sourceRunId}`
        : "";
      toast(
        `已导入 ${result.cases.length} 个用例、${result.mocks.length} 条 Mock`
          + `，已打开本机运行 ${result.runId}${source}`,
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
        ? "运行结束后可复跑"
        : !rerunCells.length
          ? "这次运行没有待复跑的结果格"
          : "";
  const newRunReason = !workspace ? "先选择工作区" : !online ? "引擎未连接" : "";

  function openDeviceMap(mode: "current" | "reproduce", cells = rerunCells) {
    if (rerunReason || rerunBusy || !cells.length) return;
    setDeviceMapMode(mode);
    setDeviceMapDraft({});
    setMappingCells(cells);
  }

  function requestRerun(mode: "current" | "reproduce", cells = rerunCells) {
    if (rerunReason || rerunBusy || !cells.length) return;
    const local = new Set(devices.filter(device => deviceStatus(device).selectable).map(device => device.deviceId));
    if (devicesStatus !== "ready" || cells.some(cell => !local.has(cell.deviceId))) {
      openDeviceMap(mode, cells);
      return;
    }
    void handleRerun(mode, cells);
  }

  function openDevicesForRerun() {
    const localTarget = rerunSourceDeviceIds.find(id => devices.some(device => device.deviceId === id));
    setMappingCells(undefined);
    navigate("devices", {
      workspaceId: detailWorkspace || workspace,
      ...(localTarget ? { deviceId: localTarget } : {}),
    });
  }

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
                  label: replayImported ? "用当前工作区复跑导入的用例" : "用当前工作区复跑异常格",
                  onSelect: () => requestRerun("current"),
                  disabledReason: rerunBusy ? "正在提交" : rerunReason,
                },
                {
                  label: "选择复跑设备…",
                  onSelect: () => openDeviceMap("reproduce"),
                  disabledReason: rerunBusy ? "正在提交" : rerunReason,
                },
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
                disabledReason={exportDisabledReason}
                onClick={() => void handleExport()}
              >
                {exportBusy ? "导出中…" : "导出"}
              </Button>
            )}
            {selectedRun && (
              <Button
                variant="secondary"
                size="sm"
                icon={<Timer size={15} strokeWidth={1.75} />}
                onClick={() => {
                  setTimingDeviceId("");
                  setTimingOpen(true);
                }}
              >
                耗时
              </Button>
            )}
            {(finishedRuns.length > 0 || workspaces.length > 0) && (
              <Button variant="secondary" size="sm" icon={<ChartLine size={15} strokeWidth={1.75} />}
                onClick={() => setTrendsOpen(true)}>
                趋势
              </Button>
            )}
            {finishedRuns.length > 1 && (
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
                disabledReason={rerunBusy ? "正在提交" : rerunReason || undefined}
                onClick={() => requestRerun("reproduce")}
              >
                {rerunBusy ? "提交中…" : "按原输入复跑"}
              </Button>
            )}
            {selectedRun && !active && remainingCount > 0 && (
              <Button
                variant="secondary"
                size="sm"
                icon={<Play size={15} strokeWidth={1.75} />}
                disabled={!online}
                disabledReason={rerunBusy ? "正在提交" : !online ? "引擎未连接" : undefined}
                title="只补跑从未派发的格，沿用原输入与原设备"
                onClick={() => void handleResumeRemaining()}
              >
                {rerunBusy ? "提交中…" : `继续剩余 ${remainingCount} 格`}
              </Button>
            )}
            {selectedRun && !active && (
              <Button
                variant="secondary"
                size="sm"
                icon={<Target size={15} strokeWidth={1.75} />}
                onClick={() => setImpactOpen(true)}
              >
                精准回归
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
          notApplicableCount > 0 ? (
            <StatStrip
              className={loaded?.timingSummary && !isRunActive(statsRun.status) ? "s4-run-stats has-timing" : "s4-run-stats"}
              ariaLabel="运行统计"
              items={[
                { label: "通过", value: counts.passed, tone: "ok" },
                { label: "失败", value: counts.failed, tone: counts.failed ? "err" : "muted" },
                { label: "无法判定", value: counts.unverified, tone: counts.unverified ? "warn" : "muted" },
                ...(counts.unstable + counts.blocked + counts.interrupted > 0
                  ? [{
                    label: "需复核",
                    value: counts.unstable + counts.blocked + counts.interrupted,
                    tone: "warn" as const,
                  }]
                  : []),
                { label: "不适用", value: notApplicableCount, tone: "muted" },
                ...(skippedOnlyCount > 0
                  ? [{ label: "跳过", value: skippedOnlyCount, tone: "muted" as const }]
                  : []),
                { label: "实际总耗时", value: formatDuration(runDuration(statsRun, selectedResult)) },
                ...(loaded?.timingSummary && !isRunActive(statsRun.status) ? [
                  { label: "自动化 · 设备累计", value: formatDuration(loaded.timingSummary.automationMs) },
                  { label: "AI 并发占用", value: formatDuration(loaded.timingSummary.aiTiming.durationMs) },
                  { label: "AI 审查累计", value: formatDuration(loaded.timingSummary.aiTiming.cumulativeMs) },
                ] : []),
              ]}
            />
          ) : (
            <RunStats run={statsRun} result={selectedResult} cells={matrix.cells} timing={selectedRun && loaded?.timingSummary} />
          )
        ) : (
          <StatStrip
            ariaLabel="运行统计"
            items={[
              { label: "通过", value: "—" },
              { label: "失败", value: "—" },
              { label: "无法判定", value: "—" },
              { label: "跳过", value: "—" },
              { label: "耗时", value: "—" },
            ]}
          />
        )}
      </div>

      <div className={"s4-runs-body" + (online ? "" : " is-offline") + (detailHidden ? " detail-hidden" : "")}>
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
          onManage={() => setManagementOpen(true)}
          groups={groups}
          selectedRunId={selectedRunId}
          selectedWorkspaceId={detailWorkspace}
          onSelect={run => focusRun(run.workspaceId, run.runId)}
          caseIndex={caseIndex}
          loading={listLoading}
          error={listError}
          query={query}
          setQuery={setQuery}
          appFilter={appFilter}
          setAppFilter={setAppFilter}
          appOptions={appOptions}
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
            {(detailLoading || (selectedRunId && !detailError)) && !selectedRun ? (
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
                      <Badge tone="muted">{detailAppName}</Badge>
                      <RunStatusBadge
                        status={selectedRun.status}
                        label={selectedResolution
                          ? `首跑${runStatus(selectedRun.status).label}`
                          : runPhaseLabel(selectedRun, selectedResult)}
                      />
                      {selectedResolution && (
                        <Badge tone={selectedResolution.status === "passed" ? "ok"
                          : selectedResolution.status === "failed" ? "err" : "warn"}>
                          {resolutionSummaryLabel(selectedResolution)}
                        </Badge>
                      )}
                      <Badge tone="muted">{runOrderLabel(selectedRun.order)}</Badge>
                      {selectedRun.order === "random" && selectedRun.seed !== undefined && (
                        <Badge tone="muted">seed {selectedRun.seed}</Badge>
                      )}
                      {selectedRun.rerunOf && <Badge tone="muted">复跑自 {selectedRun.rerunOf.slice(0, 8)}</Badge>}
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
                {devicesStatus === "ready" && !active && unavailableRerunDevices.length > 0 && (
                  <Banner
                    tone="warn"
                    className="s4-run-cleanup-warning"
                    action={
                      <Button size="sm" variant="secondary" onClick={() => openDeviceMap("reproduce")}>
                        选择复跑设备
                      </Button>
                    }
                  >
                    <span className="s4-run-cleanup-copy">
                      <strong>原运行设备不在本机或当前不可用</strong>
                      <span>
                        {unavailableRerunDevices.join("、")}。请显式选择同平台、同类型的本机设备后复跑。
                      </span>
                    </span>
                  </Banner>
                )}
                {cleanupErrors.length > 0 && (
                  <Banner tone="warn" className="s4-run-cleanup-warning">
                    <span className="s4-run-cleanup-copy">
                      <strong>运行清理异常</strong>
                      <span className="s4-run-cleanup-list">
                        {cleanupErrors.map((error, index) => {
                          const snapshotDevice = deviceList.find(item => item.deviceId === error.deviceId);
                          const iosSimulator = snapshotDevice?.platform === "ios" && snapshotDevice.kind === "simulator";
                          return (
                            <span className="s4-run-cleanup-item" key={`${error.deviceId}:${error.resource}:${index}`}>
                              <button
                                type="button"
                                className="s4-run-cleanup-device"
                                aria-label={`${deviceName(error.deviceId, deviceList)} 本次运行耗时`}
                                onClick={() => openDeviceTiming(error.deviceId)}
                              >
                                <strong>{deviceName(error.deviceId, deviceList)}</strong>
                                <Badge tone="muted">{cleanupResourceLabel(error.resource)}</Badge>
                                <code>{error.code}</code>
                              </button>
                              <small>{cleanupGuidance(error, iosSimulator)}</small>
                              <Button
                                size="sm"
                                variant="ghost"
                                onClick={() => navigate("devices", { workspaceId: detailWorkspace, deviceId: error.deviceId })}
                              >
                                设备
                              </Button>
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
                  cells={applicableCells}
                  cancelBusy={cancelBusy}
                  onCancel={loaded?.externalExecution ? undefined : () => setCancelOpen(true)}
                  pauseBusy={pauseBusy}
                  onPause={loaded?.externalExecution ? undefined : () => void handlePauseToggle(false)}
                  onResume={loaded?.externalExecution ? undefined : () => void handlePauseToggle(true)}
                />
                <div className="s4-run-summary-line">
                  <span>{counts.passed} 通过</span>
                  <span>{counts.failed} 失败</span>
                  {counts.unverified > 0 && <span>{counts.unverified} 无法判定</span>}
                  {counts.unstable > 0 && <span>{counts.unstable} 不稳定</span>}
                  {counts.blocked > 0 && <span>{counts.blocked} 环境阻塞</span>}
                  {counts.interrupted > 0 && <span>{counts.interrupted} 已中断</span>}
                  {counts.cancelled > 0 && <span>{counts.cancelled} 已取消</span>}
                  {remainingCount > 0 && (
                    <span>{remainingCount} 格未派发</span>
                  )}
                  {cleanupErrors.length > 0 && (
                    <button type="button" className="s4-summary-action" onClick={() => openDeviceTiming(cleanupErrors[0].deviceId)}>
                      {cleanupErrors.length} 项清理异常
                    </button>
                  )}
                  {firstEvidenceGap && (
                    <button type="button" className="s4-summary-action"
                      onClick={() => openCell(detailWorkspace, selectedRunId, firstEvidenceGap)}>
                      {counts.evidenceIncomplete} 格证据不完整
                    </button>
                  )}
                  {notApplicableCount > 0 && <span>{notApplicableCount} 不适用</span>}
                  {skippedOnlyCount > 0 && <span>{skippedOnlyCount} 跳过</span>}
                  <span>{counts.running} 运行中</span>
                  <span>{counts.queued} 排队中</span>
                </div>
                {selectedRun.archiveError && (
                  <Banner tone="warn">{archiveErrorMessage[selectedRun.archiveError]}</Banner>
                )}
                <RunIssues
                  key={detailWorkspace + "\n" + selectedRunId}
                  workspace={detailWorkspace}
                  runId={selectedRunId}
                  active={isRunActive(selectedRun.status)}
                  cells={applicableCells}
                  devices={deviceList}
                  rerun={{ request: requestRerun, disabledReason: rerunBusy ? "正在提交" : rerunReason || undefined }}
                  onSelect={cell => openCell(detailWorkspace, selectedRunId, cell)}
                />
                <div className="s4-matrix-wrap">
                  <ResultMatrix
                    rows={matrix.rows}
                    deviceIds={matrix.deviceIds}
                    devices={deviceList}
                    deviceStats={applicableDeviceStats}
                    selectedCell={selectedCell}
                    selectedRef={selectedCellRef}
                    detailOpen={!detailHidden}
                    onSelect={cell => {
                      const key = cellKey(cell.caseId, cell.deviceId);
                      if (cell.status === "running" && key !== selectedCellKey) {
                        setDetailRefreshKey(value => value + 1);
                      }
                      selectCell(cell);
                    }}
                    onShowSource={showSource}
                    onOpenDevice={openDeviceTiming}
                  />
                </div>
              </>
            )}
          </div>
        </main>

        {selectedRun && selectedCellWithTitle ? (
          <RunDetail
            key={detailWorkspace + "\n" + cellDirectory(selectedRun.runId, selectedCellWithTitle)}
            workspace={detailWorkspace}
            appName={selectedCellAppName || detailAppName}
            run={selectedRun}
            cell={selectedCellWithTitle}
            bindings={loaded?.bindings}
            bindingsError={loaded?.bindingsError}
            devices={deviceList}
            cells={matrix.cells}
            attempts={attempts}
            requestedStep={requestedStep}
            onAttempt={attempt => selectCell(selectedCellWithTitle, attempt)}
            attachments={selectedResult?.attachments?.[attemptPath(selectedCellWithTitle)] ?? []}
            onShowSource={showSource}
            onExportCell={() => void handleExport(selectedCellWithTitle)}
            exportDisabledReason={exportDisabledReason}
            onClose={() => {
              setDetailHidden(true);
              selectedCellRef.current?.focus();
            }}
            onOpenDevice={deviceId => navigate("devices", { workspaceId: detailWorkspace, deviceId })}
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

      {managementOpen && (
        <RunManagement
          open
          workspaceId={workspace}
          workspaceName={workspaceInfo?.name}
          appFilters={appOptions}
          online={online}
          onClose={() => setManagementOpen(false)}
          onChanged={({ removed }) => {
            if (detailWorkspace === workspace && selectedRunId && removed.includes(selectedRunId)) {
              const removedIds = new Set(removed);
              const next = sortedRuns.find(run =>
                run.workspaceId === workspace && !removedIds.has(run.runId));
              if (next) {
                setAppFilter("all");
                focusRun(next.workspaceId, next.runId);
              } else {
                setLoadedState(null);
                setSelectedRunId("");
                setDefaultCell(undefined);
                navigate("runs", { workspaceId: workspace });
              }
            }
            bump();
          }}
        />
      )}
      <RunLauncher
        open={launcherOpen}
        onClose={() => setLauncherOpen(false)}
        onStarted={runId => {
          defaultSelectionDone.current = true;
          setAppFilter("all");
          focusRun(workspace, runId);
          bump();
        }}
      />
      {selectedRun && (
        <DeviceTimingDrawer
          open={timingOpen}
          deviceId={timingDeviceId}
          cells={timingCells}
          deviceStats={applicableDeviceStats}
          devices={deviceList}
          timings={runTimings}
          onClose={() => setTimingOpen(false)}
          onOpenCell={cell => {
            setTimingOpen(false);
            selectCell(cell);
          }}
        />
      )}
      {trendsOpen && (
        <RunTrends key={workspace} onClose={() => setTrendsOpen(false)}
          runs={finishedRuns} appOptions={appOptions} onOpenCell={openCell} workspaces={workspaces}
          onOpenRun={(workspaceId, runId) => {
            setAppFilter("all");
            focusRun(workspaceId, runId, { clearQuery: true });
          }} />
      )}
      {compareOpen && (
        <RunComparison key={workspace} onClose={() => setCompareOpen(false)} workspace={workspace}
          runs={finishedRuns} currentRunId={selectedRunId}
          appOptions={appOptions}
          onOpenCell={(runId, cell) => openCell(workspace, runId, cell)} />
      )}
      <Drawer
        open={Boolean(sourcePath)}
        onClose={() => setSourcePath("")}
        title={sourcePath || "用例源码"}
        width={720}
        footer={
          <>
            <span className="s4-pane-count">
              {sourceMode === "execution" ? "执行时归档 · 只读" : "当前工作区 · 只读"}
            </span>
            <Button
              variant="secondary"
              onClick={() => {
                setSourcePath("");
                navigate("cases", {
                  workspaceId: detailWorkspace || workspace,
                  casesTab: "mine",
                  casePath: sourcePath,
                  caseTestId: selectedCell?.casePath === sourcePath ? selectedCell.testId : undefined,
                });
              }}
            >
              在编辑器中打开
            </Button>
          </>
        }
      >
        <div className="s4-source-toolbar">
          <SegmentedControl
            ariaLabel="选择源码版本"
            items={[
              { id: "execution", label: "执行时" },
              { id: "workspace", label: "当前工作区" },
            ]}
            value={sourceMode}
            onChange={id => setSourceMode(id === "workspace" ? "workspace" : "execution")}
          />
          <p className="s4-source-note">
            {sourceMode === "execution"
              ? `runs/${sourceRunId}/inputs/files/${sourcePath}`
              : "当前工作区文件，可能已在这次运行后变化"}
          </p>
        </div>
        {sourceLoading ? (
          <Skeleton lines={10} />
        ) : sourceError ? (
          <EmptyState
            title={sourceMode === "execution" ? "执行时源码缺失" : "源码读取失败"}
            description={sourceError}
          />
        ) : sourceText ? (
          <div className="s4-source-editor" aria-label={`${sourcePath} 源码`}>
            <CodeView key={`${sourceMode}:${sourceRunId}:${sourcePath}`} value={sourceText} readOnly ariaLabel={`${sourcePath} 源码`} />
          </div>
        ) : (
          <EmptyState title="没有源码" description="这个用例文件没有可显示的源码。" />
        )}
      </Drawer>
      {selectedRun && impactOpen && (
        <RunImpactDialog
          key={runScopeKey(detailWorkspace || workspace, selectedRun.runId)}
          workspaceId={detailWorkspace || workspace}
          runId={selectedRun.runId}
          devices={deviceList}
          onClose={() => setImpactOpen(false)}
          onStarted={(workspaceId, runId) => {
            focusRun(workspaceId, runId);
            if (workspaceId === workspace) bump();
          }}
        />
      )}
      <Dialog
        open={deviceMapOpen}
        onClose={() => {
          if (!rerunBusy) setMappingCells(undefined);
        }}
        title="选择复跑设备"
        footer={
          <>
            <Button variant="ghost" disabled={rerunBusy} onClick={() => setMappingCells(undefined)}>取消</Button>
            <Button
              variant="primary"
              disabled={rerunBusy}
              disabledReason={rerunBusy ? "正在提交" : deviceMapProblem || undefined}
              onClick={() => {
                if (deviceMapProblem || !mappingCells) return;
                void handleRerun(deviceMapMode, mappingCells, explicitDeviceMap);
              }}
            >
              {rerunBusy
                ? "提交中…"
                : `${deviceMapMode === "current" ? "用当前工作区复跑" : "按原输入复跑"}`
                  + (explicitDeviceMapCount
                    ? `（映射 ${explicitDeviceMapCount} 台）`
                    : "")}
            </Button>
          </>
        }
      >
        <div className="s4-launcher">
          <section className="s4-launcher-section">
            <div className="s4-launcher-heading">
              <h3>复跑方式</h3>
              <span>{mappingCells?.length} 格待复跑</span>
            </div>
            <SegmentedControl
              ariaLabel="复跑输入来源"
              items={[
                { id: "reproduce", label: "按原输入复跑" },
                { id: "current", label: "用当前工作区复跑" },
              ]}
              value={deviceMapMode}
              onChange={id => setDeviceMapMode(id === "current" ? "current" : "reproduce")}
            />
            <p className="s4-muted">
              {deviceMapMode === "current"
                ? "重新读取当前用例和绑定。本机记录沿用原项目、指定的场景和构建条件，导入记录使用本机配置。"
                : "使用原运行归档的源码、Mock、环境与绑定。"}
            </p>
          </section>
          <section className="s4-launcher-section">
            <div className="s4-launcher-heading">
              <h3>原设备 → 本机设备</h3>
              <Button
                size="sm"
                variant="ghost"
                icon={<RefreshCw size={13} strokeWidth={1.75} />}
                disabled={!online || devicesStatus === "loading"}
                onClick={() => void refreshDevices()}
              >
                {devicesStatus === "loading" ? "刷新中…" : "刷新设备"}
              </Button>
            </div>
            <p className="s4-muted">
              可改选同平台、同类型的本机设备。原设备在线可用时默认选中。
            </p>
            {devicesStatus === "loading" && !devices.length ? (
              <Skeleton lines={3} />
            ) : (
              <div className="s4-pick-list">
                {deviceMapAssignments.map(item => {
                  const sourceName = deviceName(item.sourceId, deviceList);
                  const usableOptions = item.options.filter(device => deviceStatus(device).selectable);
                  const hasVisibleTarget = item.options.some(device => device.deviceId === item.targetId);
                  return (
                    <div className="s4-pick-row" key={item.sourceId}>
                      <span className="s4-pick-copy">
                        <strong title={item.sourceId}>{sourceName}</strong>
                        <small>
                          {item.snapshot?.platform && item.snapshot.kind
                            ? `${platformLabel(item.snapshot.platform)} · ${deviceKindLabel(item.snapshot.kind)}`
                            : "原运行未记录平台和类型"}
                        </small>
                        {!usableOptions.length && (
                          <small className="s4-pick-reason">
                            {item.snapshot?.platform && item.snapshot.kind
                              ? "没有可用的同平台、同类型本机设备"
                              : "缺少设备类型，不能安全映射到其他设备"}
                          </small>
                        )}
                      </span>
                      <Select
                        aria-label={`${sourceName} 的复跑设备`}
                        disabled={rerunBusy}
                        value={hasVisibleTarget ? item.targetId : ""}
                        onChange={event => setDeviceMapDraft(current => ({
                          ...current,
                          [item.sourceId]: event.target.value,
                        }))}
                      >
                        {(!item.originalSelectable || (item.targetId && !hasVisibleTarget)) && (
                          <option value="" disabled>请选择本机设备</option>
                        )}
                        {item.options.map(device => {
                          const status = deviceStatus(device);
                          const disabled = !status.selectable;
                          const qualifier = !status.selectable ? status.reason || status.label : "";
                          return (
                            <option key={device.deviceId} value={device.deviceId} disabled={disabled}>
                              {[
                                device.deviceId === item.sourceId ? "沿用原设备" : "",
                                deviceName(device.deviceId, devices),
                                deviceSummaryLine(device),
                                qualifier,
                              ].filter(Boolean).join(" · ")}
                            </option>
                          );
                        })}
                      </Select>
                    </div>
                  );
                })}
              </div>
            )}
            {devicesStatus === "error" && (
              <p className="s4-inline-error" role="alert">读取本机设备失败，请刷新后重试。</p>
            )}
          </section>
          {deviceMapProblem && (
            <p className="s4-muted" role="status">
              <strong>暂不能提交：</strong>{deviceMapProblem}
            </p>
          )}
          <div>
            <Button size="sm" variant="secondary" disabled={rerunBusy} onClick={openDevicesForRerun}>
              打开设备页
            </Button>
          </div>
        </div>
      </Dialog>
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
