import type { MethodParams } from "../generated/protocol";
import { useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowLeft,
  Camera,
  ChevronDown,
  ChevronRight,
  FileText,
  MoreHorizontal,
  Plus,
  RotateCcw,
} from "lucide-react";
import { call } from "../bridge";
import type { Perform } from "../types";
import type {
  Device,
  Run,
  RunDeviceFailure,
  Attempt,
  EvidenceItem,
  NativeInput,
  AttemptAttachment,
  AuthorFailure,
  CheckResult,
  CaseDraftBase,
} from "../generated/protocol";
import { date, json } from "../components/ui";
import {
  Badge,
  Button,
  Drawer,
  EmptyState,
  Menu,
  PageHeader,
  SegmentedControl,
  StatStrip,
  StatusDot,
  Table,
  Tabs,
  toast,
  type TableColumn,
} from "../ui";
import { cacheEvidence, cachedEvidence, EvidenceCacheWriteError, type EvidenceValue, type Report } from "../cache";
import { downloadReport, type ReportDownloadProgress } from "../report-download";
import { RunTrace } from "./RunTrace";
import {
  coverageTargetLabel,
  RunQueueSummary,
  runCounts,
  runDurationLabel,
  runKindLabel,
  runState,
  runStateLabel,
  runStateTone,
} from "./LiveRun";
import { GoalTrace } from "./GoalTrace";
import { RunComparison, reportNativeInputs } from "./RunComparison";
import { ReportDeviceSnapshots } from "./ReportDeviceSnapshots";
import { ReportAppReceipts } from "./ReportAppReceipts";
import { CoverageAssets } from "./CoverageAssets";
import { RunLauncher } from "./RunLauncher";
import { deviceLabel } from "../device-state";
import type { ReportArchiveSource } from "../report-archive";
import { useStudio } from "../StudioContext";
import "../styles/runs.css";

export async function reviewRecordedCheck(workspace: string, attemptId: string, check: CheckResult, invoke: typeof call = call): Promise<string> {
  if (check.status === "not_run" || check.status === "skip" || check.assertion?.state !== "available")
    throw new Error("此检查没有可复核的已执行断言。");
  if (check.assertion.value || check.assertion.web)
    throw new Error("此检查的证据类型尚不支持模型复核。");
  const result = await invoke("model.review", workspace, { attemptId, obligationId: check.obligationId });
  if (!["pass", "fail", "unverified"].includes(result.status) || typeof result.publicExplanation !== "string")
    throw new Error("模型复核返回了无效结果。");
  return `${result.status} · ${result.publicExplanation}`;
}

const authorStages: Record<AuthorFailure["stage"], string> = {
  beforeEach: "前置步骤 beforeEach",
  body: "用例正文 body",
  afterEach: "后置步骤 afterEach",
  fixture: "fixture 收尾",
  operation: "作者操作 operation",
};

type RunListState = {
  value: "pass" | "failed" | "skipped" | "running" | "cancelled" | "queued";
  label: "通过" | "失败" | "跳过" | "运行中" | "已取消" | "排队中";
  tone: "ok" | "err" | "muted" | "info";
};

function runListState(run: Run): RunListState {
  if (!run.sealedAt) {
    const started = run.assignments.some(cell =>
      cell.state === "started" || cell.state === "finished" || cell.attemptIds.length > 0);
    return started
      ? { value: "running", label: "运行中", tone: "info" }
      : { value: "queued", label: "排队中", tone: "muted" };
  }
  if (run.lifecycle === "cancelled") return { value: "cancelled", label: "已取消", tone: "muted" };
  if (run.lifecycle === "passed") return { value: "pass", label: "通过", tone: "ok" };
  if (run.lifecycle === "failed") return { value: "failed", label: "失败", tone: "err" };
  const verdict = (run.verdict?.headline ?? "").toLowerCase();
  if (["skip", "skipped", "not_run", "not-run"].includes(verdict))
    return { value: "skipped", label: "跳过", tone: "muted" };
  if (["pass", "passed", "settled_ok"].includes(verdict))
    return { value: "pass", label: "通过", tone: "ok" };
  if (["fail", "failed", "flaky", "author_error"].includes(verdict))
    return { value: "failed", label: "失败", tone: "err" };
  if (verdict === "cancelled") return { value: "cancelled", label: "已取消", tone: "muted" };
  return { value: "skipped", label: "跳过", tone: "muted" };
}

function runKindShort(kind: Run["kind"]) {
  return kind === "regression" ? "回归"
    : kind === "exploration" ? "探索"
      : kind === "draft" ? "草稿"
        : "复跑";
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

function relativeWhen(value: string, now = Date.now()) {
  const parsed = new Date(value).getTime();
  if (Number.isNaN(parsed)) return "—";
  const seconds = Math.max(0, Math.floor((now - parsed) / 1000));
  if (seconds < 60) return "刚刚";
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分钟前`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} 小时前`;
  if (seconds < 604800) return `${Math.floor(seconds / 86400)} 天前`;
  return formatWhen(value);
}

function caseSummary(titles: string[] | undefined) {
  if (!titles?.length) return "—";
  if (titles.length <= 2) return titles.join("、");
  return `${titles[0]} 等 ${titles.length} 个用例`;
}

function validRegion(bounds?: readonly number[]): bounds is readonly number[] {
  return !!bounds && bounds.length === 4 && bounds.every((value) => Number.isSafeInteger(value) && value >= 0) &&
    bounds[2] > bounds[0] && bounds[3] > bounds[1];
}
function regionDescription(bounds: readonly number[]) {
  return `左 ${bounds[0]}、上 ${bounds[1]}、右 ${bounds[2]}、下 ${bounds[3]}（${bounds[2] - bounds[0]} × ${bounds[3] - bounds[1]} 像素）`;
}

// Bounds refer to the original screenshot. A viewBox clips that same
// evidence without inventing another screenshot or changing its content hash.
export function ScreenshotRegion({ source, bounds, width, height, name }: {
  source: string; bounds: readonly number[]; width: number; height: number; name: string;
}) {
  if (!validRegion(bounds) || !Number.isSafeInteger(width) || !Number.isSafeInteger(height) || width <= 0 || height <= 0 || bounds[2] > width || bounds[3] > height)
    return <p className="warning-text">附件范围超出原截图，裁剪预览不可用。</p>;
  return <svg className="report-screenshot-region" role="img" aria-label={`${name} · 原截图的附件区域`}
    viewBox={`${bounds[0]} ${bounds[1]} ${bounds[2] - bounds[0]} ${bounds[3] - bounds[1]}`}
    width={bounds[2] - bounds[0]} height={bounds[3] - bounds[1]} overflow="hidden">
    <title>{`${name} · 附件区域 ${regionDescription(bounds)}`}</title>
    <image href={source} width={width} height={height} />
  </svg>;
}
function ScreenshotEvidence({ base64, attachment }: { base64: string; attachment?: AttemptAttachment }) {
  const [size, setSize] = useState<{ width: number; height: number } | null>(null);
  const [imageError, setImageError] = useState(false);
  const source = "data:image/png;base64," + base64;
  const bounds = attachment?.bounds;
  const region = validRegion(bounds) ? bounds : null;
  const canCrop = !!(region && size && region[2] <= size.width && region[3] <= size.height && !imageError);
  return <figure className="report-screenshot">
    {bounds && <figcaption>
      {region ? `附件区域 · ${regionDescription(region)}` : "附件区域不可用"}
    </figcaption>}
    {canCrop && size && region && <ScreenshotRegion source={source} bounds={region} width={size.width} height={size.height} name={attachment?.name ?? "附件"} />}
    {region && size && !canCrop && !imageError && <p className="warning-text">附件范围超出原截图，未生成裁剪预览。</p>}
    {imageError && <p className="warning-text">原截图无法显示，附件区域预览不可用。</p>}
    <img hidden={canCrop} src={source} alt="运行截图"
      onLoad={(event) => setSize({ width: event.currentTarget.naturalWidth, height: event.currentTarget.naturalHeight })}
      onError={() => setImageError(true)} />
    {canCrop && <details><summary>查看原截图</summary><img src={source} alt="附件所引用的完整原截图" /></details>}
  </figure>;
}

const nativeInputStates: Record<NativeInput["settlement"], { state: string; label: string }> = {
  not_sent: { state: "unverified", label: "未发送" },
  rejected_before_effect: { state: "fail", label: "生效前拒绝" },
  settled_ok: { state: "pass", label: "执行完成" },
  settled_error: { state: "fail", label: "执行失败（结果已确定）" },
  running: { state: "running", label: "执行中" },
  interrupted: { state: "fail", label: "执行中断" },
};
function inputState(input: NativeInput) {
  return nativeInputStates[input.settlement].state;
}
function inputResult(input: NativeInput) {
  return nativeInputStates[input.settlement].label;
}
function attemptInputSummary(inputs: NativeInput[]) {
  if (inputs.length === 0) return { state: "unverified", label: "无输入记录" };
  const states = inputs.map(inputState);
  const state = ["fail", "running", "unverified"].find((value) => states.includes(value)) ?? "pass";
  const counts = new Map<NativeInput["settlement"], number>();
  for (const input of inputs) counts.set(input.settlement, (counts.get(input.settlement) ?? 0) + 1);
  return { state, label: [...counts].map(([settlement, count]) => `${nativeInputStates[settlement].label} ${count}`).join(" · ") };
}
const nativeDiagnosticStages: Record<NonNullable<NativeInput["diagnostic"]>["stage"], string> = {
  dispatch: "请求派发", reply: "记录校验", state: "执行关联", persist: "记录持久化",
};
const deviceFailureStages: Record<RunDeviceFailure["stage"], string> = {
  admission: "设备接入", control: "设备连接", network: "网络准备", install: "App 安装", target: "运行目标",
};
function ReportNativeTimeline({ report, inputs }: { report: Report; inputs: NativeInput[] }) {
  const deviceName = (id: string) =>
    deviceLabel(report.devices?.find((device) => device.deviceId === id), id);
  const attemptName = (id: string) => {
    const attempt = report.attempts.find((item) => item.attemptId === id);
    return attempt ? `第 ${attempt.index + 1} 次尝试 · ${attempt.testId}` : id;
  };
  return (
    <details className="panel">
      <summary>运行原生时间线 · {inputs.length} 条</summary>
      <p className="muted">包括运行准备、各次尝试与重试前重置；相同输入只记录一次。</p>
      <ol className="timeline">
        {inputs.map((input) => {
          const origin = report.nativeInputOrigins.find((item) => item.inputId === input.inputId);
          const attemptId = origin?.attemptId ?? input.attemptId;
          return (
            <li key={input.inputId} data-input-id={input.inputId}>
              <span className={"timeline-dot " + inputState(input)} />
              <time>{date(input.createdAt)}</time>
              <strong>{input.operation}</strong>
              <p>{deviceName(input.deviceId)} · {attemptId ? attemptName(attemptId) : "运行层"}{origin?.purpose ? ` · ${origin.purpose}` : ""}</p>
              <p>{inputResult(input)} · <span className="mono">{input.inputId}</span></p>
              <p className="muted">{input.execution ? `原生调用：${input.execution.status} · ${input.execution.code ?? ""}` : input.receipt ? `平台工具：${input.receipt.terminalBasis ?? input.receipt.outcome}` : `执行记录：未返回${input.errorCode ? ` · ${input.errorCode}` : ""}`}</p>
              {input.diagnostic && <p className="warning-text">失败阶段：{nativeDiagnosticStages[input.diagnostic.stage]}，原始原因见详情。</p>}
              <details>
                <summary>记录与关联详情</summary>
                <pre>{json({
                  inputId: input.inputId,
                  ownerId: input.ownerId,
                  deviceId: input.deviceId,
                  attemptId: input.attemptId,
                  epoch: input.epoch,
                  origin,
                  studioState: input.studioState,
                  settlement: input.settlement,
                  certaintyMode: input.certaintyMode,
                  receipt: input.receipt,
                  execution: input.execution,
                  sessionId: input.sessionId,
                  errorCode: input.errorCode,
                  diagnostic: input.diagnostic,
                })}</pre>
              </details>
            </li>
          );
        })}
      </ol>
      {!inputs.length && <p className="muted">此运行没有已记录的原生输入。</p>}
      {!!report.retryLinks.length && (
        <>
          <h3>重试因果</h3>
          {report.retryLinks.map((link) => {
            const reset = inputs.find((input) => input.inputId === link.baselineInputId);
            return (
              <div className="check-card" key={link.attemptId} data-retry-attempt={link.attemptId}>
                <strong>{deviceName(link.deviceId)} · {link.testId}</strong>
                <p>{attemptName(link.previousAttemptId)} → {link.reason === "connection" ? "连接恢复后从头执行" : "断言失败后重试"} → {attemptName(link.attemptId)}</p>
                <p className={!link.baselineInputId || reset?.settlement === "settled_ok" ? "muted" : "warning-text"}>
                  {link.baselineInputId
                    ? reset ? `${inputResult(reset)} · ${reset.execution?.code ?? reset.receipt?.terminalBasis ?? "平台调用已返回"}` : "关联的重置记录不可用"
                    : "新尝试重新运行 fixtures 和 beforeEach；原尝试保留。"}
                </p>
                <details><summary>重试关联详情</summary><pre>{json(link)}</pre></details>
              </div>
            );
          })}
        </>
      )}
    </details>
  );
}

export function RunTable({
  runs,
  devices,
  open,
}: {
  runs: Run[];
  devices: Device[];
  open: (r: Run) => void;
}) {
  const studio = useStudio();
  const [launcherOpen, setLauncherOpen] = useState(false);
  const [statusFilter, setStatusFilter] = useState("all");
  const [deviceFilter, setDeviceFilter] = useState("all");
  const [caseTitles, setCaseTitles] = useState<Record<string, string[]>>({});
  const caseTitlesRef = useRef(caseTitles);
  caseTitlesRef.current = caseTitles;
  const detailMode = !!studio.selectedRun && !studio.selectedRun.sealedAt;
  useEffect(() => {
    if (!studio.online || !studio.workspace) return;
    let active = true;
    for (const run of runs) {
      if (caseTitlesRef.current[run.runId]) continue;
      void call("run.details", studio.workspace, { runId: run.runId }).then(details => {
        if (!active) return;
        const titles = [...new Map(details.matrix
          .filter(cell => cell.title?.trim())
          .map(cell => [cell.testId, cell.title.trim()] as const)).values()];
        if (titles.length) setCaseTitles(current =>
          current[run.runId] ? current : { ...current, [run.runId]: titles });
      }).catch(() => {});
    }
    return () => { active = false; };
  }, [runs, studio.online, studio.workspace]);
  const deviceChoices = [...new Map(runs.flatMap(run => run.deviceIds.map(id => [id, deviceLabel(devices.find(device => device.deviceId === id), id)]))).entries()];
  const visibleRuns = runs.filter(run =>
    (statusFilter === "all" || runListState(run).value === statusFilter) &&
    (deviceFilter === "all" || run.deviceIds.includes(deviceFilter)));
  const statusCounts = runs.reduce((counts, run) => {
    const state = runListState(run).value;
    if (state === "running" || state === "failed" || state === "pass") counts[state]++;
    return counts;
  }, { running: 0, failed: 0, pass: 0 });
  const statusItems = [
    { id: "all", label: "全部", count: runs.length },
    { id: "running", label: "运行中", count: statusCounts.running },
    { id: "failed", label: "失败", count: statusCounts.failed },
    { id: "pass", label: "通过", count: statusCounts.pass },
  ];
  const newRunReason = !studio.online ? "引擎未连接" : !studio.workspace ? "先选择工作区" : "";
  const filters = <>
    <SegmentedControl
      items={statusItems}
      value={statusFilter}
      onChange={setStatusFilter}
      ariaLabel="筛选运行状态"
    />
    <Menu
      ariaLabel="筛选运行设备"
      trigger={<><span>设备：{deviceFilter === "all" ? "全部" : deviceChoices.find(([id]) => id === deviceFilter)?.[1] ?? "全部"}</span><ChevronDown size={16} strokeWidth={1.75} /></>}
      items={[
        { label: "全部设备", onSelect: () => setDeviceFilter("all") },
        ...deviceChoices.map(([id, label]) => ({ label, onSelect: () => setDeviceFilter(id) })),
      ]}
    />
  </>;
  const resetFilters = () => { setStatusFilter("all"); setDeviceFilter("all"); };
  const columns: Array<TableColumn<Run>> = [
    {
      key: "status",
      label: "状态",
      width: 110,
      render: run => {
        const state = runListState(run);
        return <StatusDot tone={state.tone} label={state.label} />;
      },
    },
    {
      key: "name",
      label: "用例 / 名称",
      width: "38%",
      render: run => {
        const titles = caseTitles[run.runId];
        return <div className="run-name-cell">
          <strong
            data-search={`${run.runId} ${run.kind} ${titles?.join(" ") ?? ""}`}
            title={titles?.join("、") ?? "正在读取用例"}
          >{caseSummary(titles)}</strong>
          <small>{runKindShort(run.kind)} · {run.deviceIds.length ? `${run.deviceIds.length} 台设备` : "未分配设备"}</small>
        </div>;
      },
    },
    {
      key: "device",
      label: "设备",
      render: run => <span className="run-device-cell">{run.deviceIds.length
        ? run.deviceIds.map(id => deviceLabel(devices.find(device => device.deviceId === id), id)).join("、")
        : "未分配"}</span>,
    },
    {
      key: "createdAt",
      label: "开始时间",
      width: 124,
      render: run => <time
        className="run-time"
        dateTime={run.createdAt}
        title={formatWhen(run.createdAt)}
      >{relativeWhen(run.createdAt)}</time>,
    },
    {
      key: "duration",
      label: "耗时",
      width: 140,
      render: run => {
        const state = runListState(run).value;
        const label = state === "queued" ? "—"
          : state === "running" ? `已运行 ${runDurationLabel(run)}`
            : runDurationLabel(run);
        return <span className="run-duration">{label}</span>;
      },
    },
  ];
  return (
    <div className="runs-page">
      <PageHeader
        title={detailMode ? "其他运行" : "运行"}
        description={detailMode ? undefined : "查看运行进度与结果。"}
        actions={<>
          <div className="run-list-filters">{filters}</div>
          <Button
            variant="primary"
            icon={<Plus size={16} strokeWidth={1.75} />}
            disabledReason={newRunReason}
            onClick={() => setLauncherOpen(true)}
          >新建运行</Button>
        </>}
      />
      {!runs.length
        ? <EmptyState
          icon={<FileText size={32} strokeWidth={1.75} />}
          title="还没有运行"
          description="选用例和设备后开始。"
          action={<Button onClick={() => setLauncherOpen(true)} disabledReason={newRunReason}>新建运行</Button>}
        />
        : !visibleRuns.length
          ? <EmptyState
            icon={<FileText size={32} strokeWidth={1.75} />}
            title="没有匹配的运行"
            description="调整状态或设备筛选。"
            action={<Button variant="secondary" onClick={resetFilters}>清除筛选</Button>}
          />
          : <Table columns={columns} rows={visibleRuns} onRowClick={open} />}
      <RunLauncher open={launcherOpen} onClose={() => setLauncherOpen(false)} />
    </div>
  );
}
export type ReportProtection = { state: "pending" | "protected" | "unprotected"; expiresAt?: string; error?: string };
type ReportLease = { leaseId: string; workspaceId: string; runId: string; expiresAt: string };
type ReportLeaseArgs = [method: "report.open", params: MethodParams<"report.open">] |
  [method: "report.renew", params: MethodParams<"report.renew">] |
  [method: "report.close", params: MethodParams<"report.close">];
export function protectReport(workspace: string, runId: string, changed: (value: ReportProtection) => void, io = {
  invoke: (...[method, params]: ReportLeaseArgs) => method === "report.open" ? call(method, workspace, params)
    : method === "report.renew" ? call(method, workspace, params) : call(method, workspace, params),
  schedule: (callback: () => void, ms: number) => setTimeout(callback, ms),
  clear: (timer: ReturnType<typeof setTimeout>) => clearTimeout(timer),
  now: () => Date.now(),
}) {
  let disposed = false, failed = false, leaseId = "";
  let renewal: ReturnType<typeof setTimeout> | undefined, expiry: ReturnType<typeof setTimeout> | undefined;
  const closed = new Set<string>();
  function clearTimers() {
    if (renewal !== undefined) io.clear(renewal);
    if (expiry !== undefined) io.clear(expiry);
    renewal = expiry = undefined;
  }
  function close(id: string) {
    if (closed.has(id)) return;
    closed.add(id);
    void io.invoke("report.close", { leaseId: id }).catch(() => {});
  }
  function fail(error: unknown) {
    if (disposed || failed) return;
    failed = true;
    clearTimers();
    changed({ state: "unprotected", error: error instanceof Error ? error.message : "证据保留保护不可用" });
  }
  function validate(value: ReportLease, expected?: string) {
    if (!value || typeof value.leaseId !== "string" || !value.leaseId || value.workspaceId !== workspace || value.runId !== runId ||
        expected !== undefined && value.leaseId !== expected || !Number.isFinite(Date.parse(value.expiresAt)) || Date.parse(value.expiresAt) <= io.now())
      throw new Error("证据保留保护身份或到期时间无效");
    return value;
  }
  function protectedUntil(value: ReportLease) {
    clearTimers();
    changed({ state: "protected", expiresAt: value.expiresAt });
    expiry = io.schedule(() => fail(new Error("证据保留保护已到期；未确认续约")), Date.parse(value.expiresAt) - io.now());
    renewal = io.schedule(() => {
      renewal = undefined;
      void io.invoke("report.renew", { leaseId }).then((renewed) => {
        if (!disposed && !failed) protectedUntil(validate(renewed, leaseId));
      }).catch(fail);
    }, Math.min(30000, Math.max(1, (Date.parse(value.expiresAt) - io.now()) / 2)));
  }
  changed({ state: "pending" });
  void io.invoke("report.open", { runId }).then((value) => {
    const valid = validate(value);
    leaseId = valid.leaseId;
    if (disposed) close(leaseId);
    else protectedUntil(valid);
  }).catch(fail);
  return () => { disposed = true; clearTimers(); if (leaseId) close(leaseId); };
}
export function ReportProtectionNotice({ protection }: { protection: ReportProtection }) {
  return <p className={protection.state === "unprotected" ? "run-warning-text" : "run-muted"} role="status" data-report-protection={protection.state}>
    {protection.state === "pending" ? "正在检查证据保留状态…" : protection.state === "protected"
      ? `证据保留至 ${date(protection.expiresAt)}`
      : `证据保留不可用${protection.error ? `：${protection.error}` : ""}`}
  </p>;
}
export async function openCurrentEvidence({ workspace, evidenceId, online, current, opened, unavailable, cacheUnavailable }: {
  workspace: string; evidenceId: string; online: boolean; current: () => boolean;
  opened: (value: EvidenceValue) => void; unavailable: (message: string) => void; cacheUnavailable: (message: string) => void;
}, io = {
  read: (workspace: string, evidenceId: string) => call("evidence.read", workspace, { evidenceId }),
  remember: cacheEvidence,
  cached: cachedEvidence,
}) {
  if (!current()) return;
  try {
    let cacheWarning = "";
    let value = online ? await io.read(workspace, evidenceId) : await io.cached(evidenceId);
    if (!current()) return;
    if (value.item.evidenceId !== evidenceId || value.item.workspaceId !== workspace)
      throw new Error("证据身份与当前报告工作区不一致");
    if (online) {
      try {
        value = await io.remember(value);
      } catch (error) {
        if (!(error instanceof EvidenceCacheWriteError)) throw error;
        value = error.evidence;
        cacheWarning = error.message;
      }
      if (!current()) return;
      if (value.item.evidenceId !== evidenceId || value.item.workspaceId !== workspace)
        throw new Error("已校验证据身份与当前报告工作区不一致");
    }
    if (current()) opened(value);
    if (cacheWarning && current()) cacheUnavailable(cacheWarning);
  } catch (error) {
    if (current()) unavailable(error instanceof Error ? error.message : "证据未保存");
  }
}
export function GeneratedDraftLink({ attempt, workspace, reportWorkspace, online, openDraft }: {
  attempt: Attempt; workspace: string; reportWorkspace: string; online: boolean;
  openDraft?: (workspaceId: string, reference: CaseDraftBase) => void;
}) {
  const reference = attempt.generatedDraft;
  if (!reference) return null;
  const valid = reportWorkspace === workspace && !!reference.caseId && Number.isSafeInteger(reference.revision) && reference.revision > 0;
  return <section className="run-draft-link" aria-label="探索生成草稿">
    <div>
      <strong>探索生成的草稿</strong>
      <small>{reference.caseId} · r{reference.revision}</small>
    </div>
    <Button
      size="sm"
      variant="secondary"
      disabledReason={!online ? "引擎未连接" : !valid ? "草稿来源与当前工作区不一致" : !openDraft ? "当前不可打开" : ""}
      onClick={() => openDraft?.(reportWorkspace, { caseId: reference.caseId, revision: reference.revision })}
    >打开草稿</Button>
  </section>;
}

export function firstReportFailure(report: Report) {
  return report.attempts.find(attempt => attempt.verdict?.headline === "fail" || attempt.checks.some(check => check.status === "fail"))
    ?? report.attempts.find(attempt => attempt.lifecycle === "failed" || attempt.authorFailures?.length);
}

function ReportEvidenceReferences({ evidenceRefs, label, openEvidence }: {
  evidenceRefs?: string[]; label: string; openEvidence: (id: string) => Promise<void>;
}) {
  const ids = Array.from(new Set(evidenceRefs));
  if (!ids.length) return null;
  return <div className="run-evidence-links" aria-label={label}>
    {ids.map(id => <Button size="sm" variant="ghost" key={id} title={id} onClick={() => void openEvidence(id)}>
      查看{label} {id.slice(-8)}
    </Button>)}
  </div>;
}

type EvidenceEntry = {
  id: string;
  item?: EvidenceItem;
  attachment?: AttemptAttachment;
};

type AttemptEvidenceTab = "overview" | "screenshots" | "ui" | "network" | "logs";

function attemptResultState(attempt: Attempt) {
  return attempt.verdict?.headline ?? attempt.lifecycle;
}

function attemptSucceeded(attempt: Attempt) {
  return ["pass", "passed"].includes(attemptResultState(attempt).toLowerCase());
}

function attemptFailed(attempt: Attempt) {
  return ["fail", "failed", "cancelled"].includes(attemptResultState(attempt).toLowerCase()) ||
    attempt.checks.some(check => check.status === "fail") || !!attempt.authorFailures?.length;
}

function attemptFailureMessage(attempt: Attempt) {
  return attempt.checks.find(check => check.status === "fail")?.message ??
    attempt.authorFailures?.find(failure => failure.message)?.message ??
    "没有形成通过结论，查看证据。";
}

function attemptDuration(attempt: Attempt) {
  if (!attempt.startedAt) return "—";
  const start = Date.parse(attempt.startedAt);
  const end = attempt.finishedAt ? Date.parse(attempt.finishedAt) : Date.now();
  if (!Number.isFinite(start) || !Number.isFinite(end)) return "—";
  const seconds = Math.max(0, Math.round((end - start) / 1000));
  if (seconds < 60) return `${seconds} 秒`;
  const minutes = Math.floor(seconds / 60);
  return `${minutes} 分 ${seconds % 60} 秒`;
}

function attemptEvidence(report: Report, attempt: Attempt): EvidenceEntry[] {
  const attachments = new Map((attempt.attachments ?? []).map(attachment => [attachment.evidenceId, attachment]));
  const ids = new Set([
    ...(attempt.evidenceRefs ?? []),
    ...(attempt.attachments ?? []).map(attachment => attachment.evidenceId),
  ]);
  return [...ids].map(id => ({
    id,
    item: report.evidenceManifest?.find(item => item.evidenceId === id),
    attachment: attachments.get(id),
  }));
}

function evidenceKind(entry: EvidenceEntry) {
  return (entry.item?.kind ?? entry.attachment?.contentType ?? "").toLowerCase();
}

function screenshotEvidence(entries: EvidenceEntry[]) {
  return entries.filter(entry => evidenceKind(entry).includes("screenshot") || evidenceKind(entry).startsWith("image/"));
}

function uiEvidence(entries: EvidenceEntry[]) {
  return entries.filter(entry => /(^|\/)(tree|ui|element|node)|\bview\b/.test(evidenceKind(entry)));
}

function networkEvidence(entries: EvidenceEntry[]) {
  return entries.filter(entry => /network|http|grpc|flow|request|response/.test(evidenceKind(entry)));
}

function attemptTitle(report: Report, attempt: Attempt) {
  return report.matrix?.find(cell => cell.cellId === attempt.cellId)?.title ??
    report.executionPlan?.cells.find(cell => cell.cellId === attempt.cellId)?.title ??
    attempt.testId;
}

function evidenceText(base64: string) {
  try {
    return new TextDecoder("utf-8", { fatal: true }).decode(Uint8Array.from(atob(base64), char => char.charCodeAt(0)));
  } catch {
    return "此证据不是可显示的文本。";
  }
}

function evidenceLabel(kind: string) {
  const value = kind.toLowerCase();
  if (value.includes("screenshot") || value.startsWith("image/")) return "截图";
  if (value.includes("network") || value.includes("http") || value.includes("request") || value.includes("response")) return "网络";
  if (value.includes("tree") || value.includes("view") || value.includes("ui")) return "界面树";
  if (value.includes("log") || value.includes("trace")) return "日志";
  return "证据";
}

function ReportFailureCard({
  report,
  attempt,
  devices,
  workspace,
  online,
  archive,
  open,
}: {
  report: Report;
  attempt: Attempt;
  devices?: Device[];
  workspace: string;
  online: boolean;
  archive?: ReportArchiveSource;
  open: () => void;
}) {
  const entries = attemptEvidence(report, attempt);
  const screenshot = screenshotEvidence(entries)[0]?.id ??
    (attempt.attachments ?? []).find(attachment => attachment.contentType === "image/png")?.evidenceId ??
    "";
  const [thumbnail, setThumbnail] = useState("");
  useEffect(() => {
    setThumbnail("");
    if (!screenshot) return;
    let active = true;
    if (archive) {
      void archive.evidence(screenshot).then(value => {
        if (active) setThumbnail("data:image/png;base64," + value.base64);
      }).catch(() => {});
      return () => { active = false; };
    }
    void openCurrentEvidence({
      workspace,
      evidenceId: screenshot,
      online,
      current: () => active,
      opened: value => { if (active) setThumbnail("data:image/png;base64," + value.base64); },
      unavailable: () => {},
      cacheUnavailable: () => {},
    });
    return () => { active = false; };
  }, [screenshot, workspace, online, archive]);
  return <button type="button" className="run-failure-card" onClick={open}>
    <span className="run-failure-thumb" aria-hidden="true">
      {thumbnail ? <img src={thumbnail} alt="" /> : <Camera size={16} strokeWidth={1.75} />}
    </span>
    <span className="run-failure-copy">
      <span className="run-failure-heading">
        <StatusDot tone="err" label="失败" />
        <strong>{attemptTitle(report, attempt)}</strong>
        <small>{deviceLabel(devices?.find(device => device.deviceId === attempt.deviceId), attempt.deviceId)}</small>
      </span>
      <span className="run-failure-message">{attemptFailureMessage(attempt)}</span>
    </span>
    <ChevronRight size={16} strokeWidth={1.75} />
  </button>;
}

function ReportDeviceFailureCard({ report, failure }: { report: Report; failure: RunDeviceFailure }) {
  return <div className="run-failure-card is-static">
    <span className="run-failure-thumb" aria-hidden="true"><Camera size={16} strokeWidth={1.75} /></span>
    <span className="run-failure-copy">
      <span className="run-failure-heading">
        <StatusDot tone="warn" label="需要准备" />
        <strong>{deviceLabel(report.devices?.find(device => device.deviceId === failure.deviceId), failure.deviceId)}</strong>
        <small>{deviceFailureStages[failure.stage]}</small>
      </span>
      <span className="run-failure-message">{failure.causes[0] ?? failure.code}</span>
    </span>
  </div>;
}

type ResultCell = {
  key: string;
  testId: string;
  title: string;
  deviceId: string;
  caseResult?: NonNullable<Report["matrix"]>[number];
  attempt?: Attempt;
};

function reportResultCells(report: Report): ResultCell[] {
  const deviceIds = [...new Set([
    ...report.run.deviceIds,
    ...(report.matrix ?? []).flatMap(row => row.deviceId ? [row.deviceId] : []),
    ...report.attempts.map(attempt => attempt.deviceId),
  ])];
  const tests = new Map<string, string>();
  for (const row of report.matrix ?? []) tests.set(row.testId, row.title);
  for (const cell of report.executionPlan?.cells ?? []) {
    if (!tests.has(cell.testId)) tests.set(cell.testId, cell.title);
  }
  for (const attempt of report.attempts) {
    if (!tests.has(attempt.testId)) tests.set(attempt.testId, attemptTitle(report, attempt));
  }
  return [...tests].flatMap(([testId, title]) => deviceIds.map(deviceId => {
    const caseResult = report.matrix?.find(row => row.testId === testId && row.deviceId === deviceId);
    const attempt = report.attempts
      .filter(item => item.testId === testId && item.deviceId === deviceId)
      .sort((left, right) => left.index - right.index)
      .at(-1);
    return { key: `${testId}:${deviceId}`, testId, title, deviceId, caseResult, attempt };
  }));
}

function ReportResultMatrix({ report, devices, open }: {
  report: Report;
  devices?: Device[];
  open: (attempt: Attempt) => void;
}) {
  const deviceIds = [...new Set([
    ...report.run.deviceIds,
    ...(report.matrix ?? []).flatMap(row => row.deviceId ? [row.deviceId] : []),
    ...report.attempts.map(attempt => attempt.deviceId),
  ])];
  const cells = reportResultCells(report);
  const tests = [...new Set(cells.map(cell => cell.testId))];
  if (!tests.length) return <p className="run-empty-line">没有结果记录。</p>;
  return <div className="run-table-scroll">
    <table className="run-data-table run-result-matrix">
      <thead>
        <tr>
          <th scope="col">用例</th>
          {deviceIds.map(deviceId => <th scope="col" key={deviceId}>{deviceLabel(devices?.find(device => device.deviceId === deviceId), deviceId)}</th>)}
        </tr>
      </thead>
      <tbody>
        {tests.map(testId => {
          const title = cells.find(cell => cell.testId === testId)?.title ?? testId;
          return <tr key={testId}>
            <th scope="row"><strong>{title}</strong><small>{testId}</small></th>
            {deviceIds.map(deviceId => {
              const cell = cells.find(item => item.testId === testId && item.deviceId === deviceId);
              if (!cell?.attempt && !cell?.caseResult) return <td key={deviceId}><span className="run-muted">—</span></td>;
              const state = cell.attempt ? attemptResultState(cell.attempt) : cell.caseResult?.verdict.headline ?? cell.caseResult?.status ?? "not_run";
              const content = <span className="run-result-state">
                <StatusDot tone={cell.caseResult?.applicable === false ? "muted" : runStateTone(state)} label={cell.caseResult?.applicable === false ? "跳过" : runStateLabel(state)} />
                {cell.attempt && <small>第 {cell.attempt.index + 1} 次</small>}
              </span>;
              return <td key={deviceId}>{cell.attempt
                ? <button type="button" className="run-result-cell" onClick={() => open(cell.attempt!)}>{content}</button>
                : content}</td>;
            })}
          </tr>;
        })}
      </tbody>
    </table>
  </div>;
}

function ReportResultList({ report, devices, open }: {
  report: Report;
  devices?: Device[];
  open: (attempt: Attempt) => void;
}) {
  const rows = reportResultCells(report);
  const columns: Array<TableColumn<ResultCell>> = [
    {
      key: "status",
      label: "状态",
      width: 104,
      render: row => {
        const state = row.attempt ? attemptResultState(row.attempt) : row.caseResult?.verdict.headline ?? row.caseResult?.status ?? "not_run";
        return <StatusDot tone={row.caseResult?.applicable === false ? "muted" : runStateTone(state)} label={row.caseResult?.applicable === false ? "跳过" : runStateLabel(state)} />;
      },
    },
    {
      key: "title",
      label: "用例",
      render: row => <div className="run-name-cell"><strong>{row.title}</strong><small>{row.testId}</small></div>,
    },
    {
      key: "device",
      label: "设备",
      render: row => deviceLabel(devices?.find(device => device.deviceId === row.deviceId), row.deviceId),
    },
    {
      key: "checks",
      label: "检查",
      width: 90,
      render: row => row.attempt
        ? `${row.attempt.checks.filter(check => check.status === "pass").length}/${row.attempt.checks.length}`
        : "—",
    },
    {
      key: "duration",
      label: "耗时",
      width: 96,
      render: row => <span className="run-duration">{row.attempt ? attemptDuration(row.attempt) : "—"}</span>,
    },
    {
      key: "action",
      label: "",
      width: 64,
      render: row => row.attempt ? <ChevronRight size={16} strokeWidth={1.75} /> : null,
    },
  ];
  if (!rows.length) return <p className="run-empty-line">没有结果记录。</p>;
  return <Table
    columns={columns}
    rows={rows}
    onRowClick={row => { if (row.attempt) open(row.attempt); }}
  />;
}

function ReportAttemptDrawer({
  open,
  onClose,
  report,
  attempt,
  devices,
  workspace,
  online,
  archive,
  initialTab,
  perform,
  openDraft,
}: {
  open: boolean;
  onClose: () => void;
  report: Report;
  attempt?: Attempt;
  devices?: Device[];
  workspace: string;
  online: boolean;
  archive?: ReportArchiveSource;
  initialTab: AttemptEvidenceTab;
  perform: Perform;
  openDraft?: (workspaceId: string, reference: CaseDraftBase) => void;
}) {
  const [tab, setTab] = useState<AttemptEvidenceTab>(initialTab);
  const [payload, setPayload] = useState<EvidenceValue | null>(null);
  const [unavailable, setUnavailable] = useState("");
  const [cacheWarning, setCacheWarning] = useState("");
  const [review, setReview] = useState("");
  const request = useRef(0);
  const autoRead = useRef("");
  const attemptId = attempt?.attemptId ?? "";
  useEffect(() => {
    setTab(initialTab);
    setPayload(null);
    setUnavailable("");
    setCacheWarning("");
    setReview("");
    autoRead.current = "";
    request.current++;
  }, [attemptId, initialTab]);
  useEffect(() => () => { request.current++; }, []);
  const entries = attempt ? attemptEvidence(report, attempt) : [];
  const screenshots = screenshotEvidence(entries);
  const trees = uiEvidence(entries);
  const network = networkEvidence(entries);
  const nativeInputs = reportNativeInputs(report);
  const inputOrigins = new Map(report.nativeInputOrigins.map(origin => [origin.inputId, origin]));
  const selectedInputs = attempt ? nativeInputs.filter(input => {
    const origin = inputOrigins.get(input.inputId);
    return origin?.runId === report.run.runId && origin.deviceId === attempt.deviceId &&
      origin.attemptId === attempt.attemptId && input.attemptId === attempt.attemptId;
  }) : [];
  const selectedInputSummary = attemptInputSummary(selectedInputs);
  useEffect(() => {
    setPayload(null);
    setUnavailable("");
    setCacheWarning("");
    autoRead.current = "";
    request.current++;
  }, [tab]);
  useEffect(() => {
    if (!open || tab !== "screenshots" || !screenshots.length) return;
    const key = attemptId + ":screenshots";
    if (autoRead.current === key) return;
    autoRead.current = key;
    void readEvidence(screenshots[0]);
  }, [open, tab, attemptId, screenshots.length]);
  async function readEvidence(entry: EvidenceEntry) {
    const visit = ++request.current;
    setPayload(null);
    setUnavailable("");
    setCacheWarning("");
    if (archive) {
      try {
        const value = await archive.evidence(entry.id);
        if (visit === request.current) setPayload({ ...value, item: { ...value.item, evidenceId: entry.id } } as EvidenceValue);
      } catch (error) {
        if (visit === request.current) setUnavailable(error instanceof Error ? error.message : "证据不可读");
      }
      return;
    }
    await openCurrentEvidence({
      workspace,
      evidenceId: entry.id,
      online,
      current: () => visit === request.current,
      opened: setPayload,
      unavailable: setUnavailable,
      cacheUnavailable: setCacheWarning,
    });
  }
  function evidencePreview() {
    if (!payload) return null;
    const screenshot = payload.item.kind.includes("screenshot") || payload.item.kind.startsWith("image/") ||
      entries.find(entry => entry.id === payload.item.evidenceId)?.attachment?.contentType === "image/png";
    const attachment = entries.find(entry => entry.id === payload.item.evidenceId)?.attachment;
    return <div className="run-evidence-preview">
      <div className="run-evidence-preview-head">
        <strong>{evidenceLabel(payload.item.kind)}</strong>
        {attachment?.name && <small>{attachment.name}</small>}
      </div>
      {screenshot
        ? <ScreenshotEvidence base64={payload.base64} attachment={attachment} />
        : <pre>{evidenceText(payload.base64)}</pre>}
    </div>;
  }
  function evidenceButtons(items: EvidenceEntry[], empty: string) {
    if (!items.length) return <p className="run-empty-line">{empty}</p>;
    if (items.length === 1 && payload?.item.evidenceId === items[0].id) return null;
    return <div className="run-evidence-list">
      {items.map((entry, index) => <button type="button" key={entry.id} className="run-evidence-item" onClick={() => void readEvidence(entry)}>
        <span>
          <strong>{entry.item?.kind ? evidenceLabel(entry.item.kind) : "证据"}{items.length > 1 ? ` ${index + 1}` : ""}</strong>
          {entry.attachment?.name && <small>{entry.attachment.name}</small>}
        </span>
        <ChevronRight size={16} strokeWidth={1.75} />
      </button>)}
    </div>;
  }
  return <Drawer
    open={open && !!attempt}
    onClose={onClose}
    title={attempt ? `${attemptTitle(report, attempt)} · ${deviceLabel(devices?.find(device => device.deviceId === attempt.deviceId), attempt.deviceId)}` : "运行证据"}
    width={760}
    footer={<Button variant="secondary" onClick={onClose}>关闭</Button>}
  >
    {attempt && <div className="run-evidence-drawer">
      <Tabs
        items={[
          { id: "overview", label: "概览" },
          { id: "screenshots", label: "截图", count: screenshots.length },
          { id: "ui", label: "界面树", count: trees.length },
          { id: "network", label: "网络", count: network.length },
          { id: "logs", label: "日志" },
        ]}
        value={tab}
        onChange={value => setTab(value as AttemptEvidenceTab)}
      />
      {cacheWarning && <p className="run-muted" role="status">{cacheWarning}</p>}
      {unavailable && <p className="run-warning-text" role="alert">{unavailable}</p>}
      {evidencePreview()}

      {tab === "overview" && <div className="run-evidence-overview">
        {attempt.lifecycle === "failed" && attempt.checks.length === 0 && !attempt.authorFailures?.length &&
          <p className="run-warning-text">本次尝试没有业务检查，通常在准备阶段失败。</p>}
        {!archive && <GeneratedDraftLink attempt={attempt} workspace={workspace} reportWorkspace={report.workspaceId} online={online} openDraft={openDraft} />}
        <div className="run-badge-row">
          <Badge tone={runStateTone(attemptResultState(attempt))}>{runStateLabel(attemptResultState(attempt))}</Badge>
          <Badge tone={attempt.checks.length && attempt.checks.every(check => check.status === "pass") ? "ok" : "warn"}>
            检查 {attempt.checks.filter(check => check.status === "pass").length}/{attempt.checks.length}
          </Badge>
          <Badge tone={runStateTone(selectedInputSummary.state)}>输入 {selectedInputSummary.label}</Badge>
          <Badge tone={attempt.evidenceComplete ? "ok" : "err"}>证据{attempt.evidenceComplete ? "完整" : "不完整"}</Badge>
          <Badge tone={attempt.cleanup.every(item => item.status === "closed") ? "ok" : "err"}>清理</Badge>
        </div>
        <section className="run-check-list">
          <h3>检查项</h3>
          {attempt.checks.map(check => <article className="run-check" key={check.obligationId}>
            <div className="run-check-head">
              <Badge tone={check.status === "pass" ? "ok" : check.status === "fail" ? "err" : "warn"}>
                {check.status === "pass" ? "通过" : check.status === "fail" ? "失败" : check.status === "skip" ? "跳过" : "需要准备"}
              </Badge>
              <strong>{check.obligationId}</strong>
              <small>{check.required ? "必选" : "可选"} · {check.source} · {check.method}</small>
            </div>
            {check.afterUnknownInput && <p className="run-warning-text">发生在未知输入之后，不作为干净结论。</p>}
            {check.message && <p>{check.message}</p>}
            <ReportEvidenceReferences key={attempt.attemptId + check.obligationId} evidenceRefs={check.evidenceRefs} label="检查证据" openEvidence={async id => {
              const entry = entries.find(item => item.id === id) ?? { id };
              await readEvidence(entry);
            }} />
            {!archive && <div className="run-inline-actions">
              <Button
                size="sm"
                variant="ghost"
                disabledReason={!online ? "引擎未连接"
                  : !check.evidenceRefs?.length ? "没有证据"
                    : check.status === "not_run" || check.status === "skip" || check.assertion?.state !== "available" ? "没有可复核的断言"
                      : check.assertion.value || check.assertion.web ? "此证据类型不支持复核" : ""}
                onClick={() => void perform(async () => {
                  setReview(await reviewRecordedCheck(workspace, attempt.attemptId, check));
                }, "只读复核已记录，不改变原结论。")}
              >只读复核</Button>
            </div>}
          </article>)}
          {!attempt.checks.length && <p className="run-muted">没有业务检查。</p>}
          {review && <p className="run-review-note">复核：{review}</p>}
        </section>
        {!!attempt.authorFailures?.length && <section className="run-check-list">
          <h3>执行错误</h3>
          {attempt.authorFailures.map((failure, index) => <article className="run-check" key={index}>
            <strong>{authorStages[failure.stage]}</strong>
            <small>第 {failure.index + 1} 项 · <code>{failure.code}</code></small>
            {failure.message && <p>{failure.message}</p>}
          </article>)}
        </section>}
        {!!attempt.attachments?.length && <section className="run-check-list">
          <h3>附件</h3>
          {attempt.attachments.map(attachment => <button type="button" className="run-evidence-item" key={attachment.evidenceId} onClick={() => void readEvidence({ id: attachment.evidenceId, attachment })}>
            <span><strong>{attachment.name}</strong><small>{attachment.contentType}</small></span>
            <ChevronRight size={16} strokeWidth={1.75} />
          </button>)}
        </section>}
        <section className="run-check-list">
          <h3>清理</h3>
          {attempt.cleanup.length
            ? attempt.cleanup.map(item => <div className="run-cleanup-row" key={item.resourceId}>
              <StatusDot tone={item.status === "closed" ? "ok" : "err"} label={item.status === "closed" ? "已结束" : "需要准备"} />
              <span>{item.kind}</span>
              <small>{item.reason ?? item.status}</small>
            </div>)
            : <p className="run-muted">没有未结算的清理记录。</p>}
        </section>
        <GoalTrace goals={report.goals ?? []} devices={devices} attemptId={attempt.attemptId} />
      </div>}

      {tab === "screenshots" && evidenceButtons(screenshots, "没有截图证据。")}
      {tab === "ui" && evidenceButtons(trees, "没有界面树证据。")}
      {tab === "network" && evidenceButtons(network, "没有网络证据。")}
      {tab === "logs" && <div className="run-evidence-logs">
        {!archive && <RunTrace
          key={workspace + ":" + report.run.runId + ":" + attempt.attemptId}
          workspace={workspace}
          runId={report.run.runId}
          attemptId={attempt.attemptId}
          online={online}
        />}
        <section className="run-info-section">
          <h3>设备记录</h3>
          <ReportDeviceSnapshots report={report} attemptId={attempt.attemptId} />
        </section>
        <section className="run-info-section">
          <h3>App 安装记录</h3>
          <ReportAppReceipts report={report} attemptId={attempt.attemptId} />
        </section>
      </div>}
    </div>}
  </Drawer>;
}

function ReportInfoDrawer({
  open,
  onClose,
  report,
  devices,
  archive,
  online,
  protection,
}: {
  open: boolean;
  onClose: () => void;
  report: Report;
  devices?: Device[];
  archive?: ReportArchiveSource;
  online: boolean;
  protection: ReportProtection;
}) {
  return <Drawer open={open} onClose={onClose} title="报告信息" width={680} footer={<Button variant="secondary" onClick={onClose}>关闭</Button>}>
    <div className="run-report-info">
      {archive
        ? <section className="run-info-section">
          <h3>报告归档</h3>
          <p><strong>{archive.fileName}</strong></p>
          <p className="run-muted">只读 · {archive.objectCount} 个对象</p>
          <details><summary>归档证据 {archive.evidenceItems.length} 项</summary>
            {archive.evidenceItems.map(item => <p key={item.evidenceId}><code>{item.kind}</code> · {item.evidenceId}</p>)}
          </details>
        </section>
        : <section className="run-info-section"><h3>证据保留</h3><ReportProtectionNotice protection={protection} /></section>}
      {!!report.evidenceIssues?.length && <section className="run-info-section">
        <h3>证据问题</h3>
        <p className="run-warning-text">{report.evidenceIssues.length} 项证据不可用或未通过校验。</p>
      </section>}
      <section className="run-info-section">
        <h3>时间与来源</h3>
        <dl className="run-facts-list">
          <div><dt>开始</dt><dd>{date(report.run.createdAt)}</dd></div>
          <div><dt>结束</dt><dd>{date(report.sealedAt)}</dd></div>
          <div><dt>耗时</dt><dd>{runDurationLabel(report.run)}</dd></div>
          <div><dt>平台</dt><dd>{report.run.coverageTargets.map(coverageTargetLabel).join(" · ")}</dd></div>
          {report.run.sourceRunId && <div><dt>复跑来源</dt><dd><code>{report.run.sourceRunId}</code></dd></div>}
        </dl>
      </section>
      {report.definition?.selectedProject && <section className="run-info-section">
        <h3>项目</h3>
        <p><strong>{report.definition.selectedProject.name}</strong> · {report.definition.selectedProject.platform}</p>
        {!!report.definition.selectedProject.deviceIds?.length && <p className="run-muted">设备：{report.definition.selectedProject.deviceIds.join("、")}</p>}
      </section>}
      {!!report.run.deviceFailures?.length && <section className="run-info-section">
        <h3>设备准备</h3>
        {report.run.deviceFailures.map(failure => <div className="run-cleanup-row" key={failure.deviceId + failure.stage + failure.at}>
          <StatusDot tone="warn" label={deviceFailureStages[failure.stage]} />
          <span>{deviceLabel(devices?.find(device => device.deviceId === failure.deviceId), failure.deviceId)}</span>
          <small>{failure.code}</small>
        </div>)}
      </section>}
      {report.qualification && <section className="run-info-section">
        <h3>{report.qualification.status === "qualified" ? "测试驱动复跑已验证" : "测试驱动复跑未通过"}</h3>
        <p className="run-muted">用例 {report.qualification.caseId} · r{report.qualification.revision}</p>
        <ul className="run-plain-list">{report.qualification.coverage.map(row => <li key={`${row.testId}:${row.deviceId}`}>
          {deviceLabel(devices?.find(device => device.deviceId === row.deviceId), row.deviceId)} · {runStateLabel(row.state)} · {row.attempts} 次尝试
        </li>)}</ul>
      </section>}
      <section className="run-info-section">
        <RunQueueSummary run={report.run} devices={devices ?? []} />
      </section>
      <section className="run-info-section">
        <ReportNativeTimeline report={report} inputs={reportNativeInputs(report)} />
      </section>
      <section className="run-info-section">
        <h3>设备记录</h3>
        <ReportDeviceSnapshots report={report} />
      </section>
      <section className="run-info-section">
        <h3>App 安装记录</h3>
        <ReportAppReceipts report={report} />
      </section>
      {archive?.supplement && <section className="run-info-section">
        <h3>补充材料</h3>
        <p className="run-muted">另有校验，不改变原报告结论。</p>
        <pre>{json({ ...archive.supplement, supplementPayloadBase64: undefined })}</pre>
      </section>}
      <section className="run-info-section">
        <details><summary>报告与运行清单</summary>
          <pre>{json({ manifestHash: report.manifestHash, nativeScope: report.nativeScope, verdict: report.run.verdict, cleanup: report.run.cleanup })}</pre>
        </details>
      </section>
      {!online && <p className="run-muted">离线只读。</p>}
    </div>
  </Drawer>;
}

export function ReportView({
  report,
  online,
  workspace,
  perform,
  back,
  openDraft,
  prepareRerun,
  runs = [],
  archive,
}: {
  report: Report;
  online: boolean;
  workspace: string;
  perform: Perform;
  back: () => void;
  openDraft?: (workspaceId: string, reference: CaseDraftBase) => void;
  prepareRerun?: (run: Run) => void;
  runs?: Run[];
  archive?: ReportArchiveSource;
}) {
  const engineOnline = online && !archive;
  const firstFailure = firstReportFailure(report);
  const offlineProtection: ReportProtection = { state: "unprotected", error: "执行引擎连接尚未就绪，当前仅可读取本机已保存内容" };
  const [protection, setProtection] = useState<ReportProtection>(engineOnline ? { state: "pending" } : offlineProtection);
  useEffect(() => {
    if (!engineOnline) { setProtection(offlineProtection); return; }
    return protectReport(workspace, report.run.runId, setProtection);
  }, [engineOnline, workspace, report.run.runId]);
  const [selected, setSelected] = useState<Attempt | undefined>(firstFailure ?? report.attempts[0]);
  const [download, setDownload] = useState<ReportDownloadProgress | null>(null);
  const [downloading, setDownloading] = useState(false);
  const downloadBusy = useRef(false);
  const downloadAbort = useRef<AbortController | null>(null);
  const downloadScope = useRef({ key: "", revision: 0, mounted: true });
  const downloadKey = [archive?.readerId ?? workspace, report.run.runId, engineOnline].join("\n");
  if (downloadScope.current.key !== downloadKey) downloadScope.current = {
    key: downloadKey, revision: downloadScope.current.revision + 1, mounted: true,
  };
  useEffect(() => {
    downloadScope.current.mounted = true;
    return () => { downloadScope.current.mounted = false; downloadScope.current.revision++; downloadAbort.current?.abort(); };
  }, []);
  useEffect(() => {
    downloadAbort.current?.abort(); downloadAbort.current = null;
    downloadBusy.current = false;
    setDownloading(false);
    setDownload(null);
  }, [downloadKey]);
  function exportReport() {
    if (!engineOnline || downloadBusy.current) return;
    const revision = downloadScope.current.revision;
    const current = () => downloadScope.current.mounted && downloadScope.current.revision === revision;
    downloadBusy.current = true;
    const abort = new AbortController(); downloadAbort.current = abort;
    setDownloading(true);
    setDownload(null);
    void perform(async () => {
      try { return await downloadReport(workspace, report.run.runId, current, (progress) => {
        if (!current()) return;
        setDownload(progress);
        if (progress.phase === "completed") toast("报告已保存", "ok");
      }, undefined, abort.signal); }
      catch (error) { if (current()) { setDownload(null); throw error; } }
    }).finally(() => {
      if (downloadAbort.current === abort) downloadAbort.current = null;
      if (current()) { downloadBusy.current = false; setDownloading(false); }
    });
  }
  const studio = useStudio();
  const [reportTab, setReportTab] = useState<"results" | "compare">("results");
  const [resultView, setResultView] = useState<"matrix" | "list">("matrix");
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [drawerTab, setDrawerTab] = useState<AttemptEvidenceTab>("overview");
  const [infoOpen, setInfoOpen] = useState(false);
  const [coverageOpen, setCoverageOpen] = useState(false);
  const counts = runCounts(report.matrix, report.attempts);
  const failures = report.attempts.filter(attemptFailed);
  const state = runState(report.run);
  const rerunReason = !engineOnline ? "引擎未连接" : !report.definition ? "缺少版本信息" : "当前报告不可重跑";
  const openAttempt = (attempt: Attempt, tab: AttemptEvidenceTab = "overview") => {
    setSelected(attempt);
    setDrawerTab(tab);
    setDrawerOpen(true);
  };
  const moreItems = [
    ...(!archive ? [{
      label: downloading ? "正在导出…" : "导出报告",
      onSelect: exportReport,
      disabledReason: !engineOnline ? "引擎未连接" : downloading ? "正在导出" : undefined,
    }, {
      label: "生成修复提案",
      onSelect: () => { void perform(() => call("report.brief", workspace, {
        runId: report.run.runId,
        ...(selected ? { attemptId: selected.attemptId } : {}),
      }), "修复提案已写入工作区 .vilox/briefs。"); },
      disabledReason: !engineOnline ? "引擎未连接" : undefined,
    }] : []),
    { label: "报告信息", onSelect: () => setInfoOpen(true) },
    { label: "需求覆盖", onSelect: () => setCoverageOpen(true) },
  ];
  return (
    <div className="runs-page report-page">
      <div className="report-topbar">
        <Button variant="ghost" size="sm" icon={<ArrowLeft size={16} strokeWidth={1.75} />} onClick={back}>
          {archive ? "关闭归档" : "返回运行"}
        </Button>
        <Menu
          ariaLabel="更多报告操作"
          trigger={<><MoreHorizontal size={16} strokeWidth={1.75} /><span>更多</span></>}
          items={moreItems}
        />
      </div>

      <section className="report-summary" aria-label="报告摘要">
        <div className="report-summary-main">
          <div className="report-summary-status">
            <div>
              <StatusDot tone={runStateTone(state)} label={runStateLabel(state)} />
              <span>{runKindLabel(report.run.kind)}{archive ? " · 只读归档" : ""}</span>
            </div>
          </div>
          <StatStrip
            ariaLabel="运行结果"
            items={[
              { label: "通过", value: counts.passed, tone: "ok" },
              { label: "失败", value: counts.failed, tone: counts.failed ? "err" : "muted" },
              { label: "跳过", value: counts.skipped, tone: "muted" },
              { label: "耗时", value: runDurationLabel(report.run), tone: "muted" },
            ]}
          />
          <div className="report-facts">
            <span><strong>设备</strong>{report.run.deviceIds.length
              ? report.run.deviceIds.map(id => deviceLabel(report.devices?.find(device => device.deviceId === id), id)).join("、")
              : "未分配"}</span>
            <span><strong>开始</strong>{date(report.run.createdAt)}</span>
          </div>
        </div>
        <div className="report-summary-actions">
          {archive
            ? <Badge tone="muted">只读</Badge>
            : <Button
              variant="primary"
              icon={<RotateCcw size={16} strokeWidth={1.75} />}
              disabledReason={!prepareRerun ? "当前报告不可重跑" : !engineOnline ? "引擎未连接" : ""}
              onClick={() => prepareRerun?.(report.run)}
            >{failures.length ? "重跑失败的" : "重跑"}</Button>}
          {downloading && <Button size="sm" variant="ghost" onClick={() => downloadAbort.current?.abort()}>取消导出</Button>}
        </div>
      </section>

      <div className="report-meta">
        <span>{date(report.sealedAt)}</span>
        <span>·</span>
        <span>{archive ? "已校验归档" : engineOnline ? "已校验" : "本机只读"}</span>
        {!archive && <ReportProtectionNotice protection={engineOnline ? protection : offlineProtection} />}
      </div>
      {!!report.evidenceIssues?.length && <p className="run-warning-text" role="status">
        {report.evidenceIssues.length} 项证据不可用或未通过校验；原结果保持不变。
      </p>}
      {download && <p className="run-download-status" role="status" data-report-download={download.phase}>
        {download.phase === "preparing" ? "正在生成报告归档…" : download.phase === "reading"
          ? `正在校验 ${download.received} / ${download.byteLength} bytes`
          : download.phase === "completed" ? `已保存：${download.path}`
          : download.phase === "cancelled" ? "已取消导出"
          : `下载已开始：${download.fileName}`}
        {download.sha256 && <> · <code>{download.sha256}</code></>}
      </p>}

      {(failures.length > 0 || !!report.run.deviceFailures?.length) && <section className="report-failures" aria-label="失败">
        <div className="run-section-heading">
          <h2>失败</h2>
          <Badge tone="err">{failures.length + (report.run.deviceFailures?.length ?? 0)}</Badge>
        </div>
        <div className="run-failure-grid">
          {failures.map(attempt => <ReportFailureCard
            key={attempt.attemptId}
            report={report}
            attempt={attempt}
            devices={report.devices}
            workspace={workspace}
            online={engineOnline}
            archive={archive}
            open={() => openAttempt(attempt, "screenshots")}
          />)}
          {(report.run.deviceFailures ?? []).map(failure => <ReportDeviceFailureCard
            key={failure.deviceId + failure.stage + failure.at}
            report={report}
            failure={failure}
          />)}
        </div>
      </section>}

      <div className="report-content-tabs">
        <Tabs
          items={[
            { id: "results", label: "全部结果", count: reportResultCells(report).length },
            ...(!archive ? [{ id: "compare", label: "对比" }] : []),
          ]}
          value={reportTab}
          onChange={value => setReportTab(value as "results" | "compare")}
        />
      </div>

      {reportTab === "results" ? <section className="report-results" aria-label="全部结果">
        <div className="run-section-heading">
          <h2>结果</h2>
          <Tabs
            items={[
              { id: "matrix", label: "设备矩阵" },
              { id: "list", label: "列表" },
            ]}
            value={resultView}
            onChange={value => setResultView(value as "matrix" | "list")}
          />
        </div>
        {resultView === "matrix"
          ? <ReportResultMatrix report={report} devices={report.devices} open={attempt => openAttempt(attempt)} />
          : <ReportResultList report={report} devices={report.devices} open={attempt => openAttempt(attempt)} />}
      </section> : !archive && <RunComparison
        key={workspace + ":" + report.run.runId}
        workspace={workspace}
        report={report}
        runs={runs}
        online={engineOnline}
      />}

      <ReportAttemptDrawer
        open={drawerOpen}
        onClose={() => setDrawerOpen(false)}
        report={report}
        attempt={selected}
        devices={report.devices}
        workspace={workspace}
        online={engineOnline}
        archive={archive}
        initialTab={drawerTab}
        perform={perform}
        openDraft={openDraft}
      />
      <ReportInfoDrawer
        open={infoOpen}
        onClose={() => setInfoOpen(false)}
        report={report}
        devices={report.devices}
        archive={archive}
        online={engineOnline}
        protection={engineOnline ? protection : offlineProtection}
      />
      <CoverageAssets
        workspace={workspace}
        workspaceRoot={studio.workspaces.find(item => item.workspaceId === workspace)?.root ?? ""}
        online={engineOnline}
        openReport={id => { setCoverageOpen(false); void studio.openReport(id); }}
        open={coverageOpen}
        onOpenChange={setCoverageOpen}
      />
    </div>
  );
}
