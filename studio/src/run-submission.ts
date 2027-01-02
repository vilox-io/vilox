import { useLayoutEffect, useRef, useState } from "react";
import { call, outcomeUnknown, type EngineEvent } from "./bridge";
import { useStudio, type RunNotice } from "./StudioContext";
import type {
  MethodParams,
  RunInput,
  Run as GeneratedRun,
  RunAttachment as GeneratedRunAttachment,
  RunCell as GeneratedRunCell,
  RunCommit as GeneratedRunCommit,
  RunDetails as GeneratedRunDetails,
  RunPreflight,
  CaseEntry,
  CaseDeviceScope,
  ReproExportResult,
  ReproImportResult,
  RunResult as GeneratedRunResult,
  RunSummary as GeneratedRunSummary,
  DeviceSummary,
  RunDeviceSnapshot,
  NetworkFlowSummary,
  NetworkTrace,
  NativeActTiming,
  NativeActResult,
  VisualReviewDetails,
} from "./generated/protocol";
import { deviceName as deviceDisplayName, deviceSummaryLine } from "./device-display";

type StudioRunInput = Omit<RunInput, "referenceDeviceId">;

export type RunCommit = GeneratedRunCommit & { source?: string; repo?: string };
export type RunAttachment = GeneratedRunAttachment;
export type RunCell = GeneratedRunCell;
export type RunResult = GeneratedRunResult;
export type RunSummary = GeneratedRunSummary;
export type RunPlan = GeneratedRun;

export interface RunAssertion {
  afterUnknownInput?: boolean;
  matcher?: string;
  negated?: boolean;
  id?: string;
  kind?: string;
  rejectedStep?: number;
  observationSteps?: number[];
  expected?: unknown;
  actual?: unknown;
  modelJudged?: boolean;
}

export interface ObservationTransfer {
  stage: "headers" | "headersStalled" | "body" | "bodyStalled" | "decode" | "complete" | "waitExpired";
  waitMs: number;
  readMs: number;
  receivedBytes: number;
  expectedBytes: number;
  decodeMs?: number;
  transferId?: string;
  deviceMs?: { observe?: number; serialize?: number; compress?: number };
}

export interface RunStep {
  facts?: {
    capability?: {
      id: string;
      width: number;
      height: number;
      observationId?: string;
      boxes?: Array<{ bounds: number[]; confidence: number }>;
      matches?: import("./generated/protocol").VisionMatch[];
    };
  };
  network?: NetworkTrace;
  nativeTiming?: NativeActTiming;
  nativeDiagnostics?: NativeActResult["diagnostics"];
  nativeEffect?: NativeActResult["effect"];
  inputCaptureSeq?: string;
  inputSent?: boolean;
  inputPartial?: boolean;
  nativeTarget?: NativeActResult["target"];
  nativeAction?: string;
  finishedAt?: string;
  transfers?: ObservationTransfer[];
  evidenceTiming?: {
    source: "operation" | "postOperation" | "checkedTree";
    durationMs: number;
    captureSeq?: string;
    transferId?: string;
    transfers?: ObservationTransfer[];
  };
  review?: {
    startedAt: string;
    durationMs: number;
    failed: boolean;
    httpStatus?: number;
    details?: VisualReviewDetails;
    modelCalls?: Array<{
      capability: string;
      model: string;
      durationMs: number;
      inputTokens?: number;
      outputTokens?: number;
      errorCode?: string;
    }>;
    referenceImage?: string;
    referenceKey?: string;
    referenceVersion?: string;
    referencePlatform?: string;
    referenceCreated?: boolean;
  };
  attempt?: number;
  index: number;
  action: string;
  target?: string;
  startedAt?: string;
  durationMs?: number;
  status: string;
  error?: string;
  evidenceError?: string;
  screenshot?: string;
  tree?: string;
  assertion?: RunAssertion;
}

export type RunFlow = Partial<Omit<NetworkFlowSummary, "status">> & {
  id?: string;
  status?: number | string;
  size?: number;
  host?: string;
  path?: string;
};

export type CaseSummary = CaseEntry;

export type DeviceLike = DeviceSummary;

export type RunGet = GeneratedRunDetails;
export type RunExport = ReproExportResult;
export type RunImport = ReproImportResult;
export type RunDeviceMap = Record<string, string>;

export function isNotApplicableCell(cell: Pick<RunCell, "status" | "reason">) {
  return cell.status === "skipped" && runErrorCode(cell.reason ?? "") === "PLATFORM_NOT_APPLICABLE";
}

export function isRunActive(status?: string) {
  return status === "queued" || status === "running";
}

export function needsRerun(status: string) {
  return ["failed", "unstable", "unverified", "blocked", "interrupted"].includes(status);
}

export function runNeedsAttention(run: RunSummary) {
  if (isRunActive(run.status) || run.rerunResolution?.status === "passed") return false;
  return needsRerun(run.rerunResolution?.status ?? run.status) || Boolean(run.evidenceIncomplete || run.cleanupErrors?.length);
}

export function runPhaseLabel(run: RunPlan | RunSummary | RunResult, result?: RunResult | null) {
  if (run.status !== "running") return;
  switch (run.phase ?? result?.phase) {
    case "preparing": return "准备中";
    case "running": return "运行中";
    case "finishing": return "收尾中";
    case "pausing": return "正在暂停";
    case "paused": return "已暂停";
  }
}

export function runErrorCode(error: string) {
  const value = error.trim();
  return value.match(/^([A-Z][A-Z0-9_]+)(?=\s*:|\s+|$)/)?.[1] ?? value;
}

export function assertionFailureLabel(error?: string) {
  if (error && runErrorCode(error) === "ASSERTION_UNVERIFIED") return "无法判定";
}

export function runCaseIds(run: RunPlan | RunSummary) {
  return (run.cases ?? []).map(value => typeof value === "string" ? value : value.caseId || value.path);
}

export function runDeviceIds(run: RunPlan | RunSummary) {
  return (run.devices ?? []).filter((value, index, all) => !!value && all.indexOf(value) === index);
}

export function rerunDeviceCompatible(
  source: RunDeviceSnapshot | undefined,
  device: DeviceLike | undefined,
) {
  return Boolean(
    source?.platform && source.kind
    && device?.platform === source.platform
    && device.kind === source.kind,
  );
}

export function cellKey(caseId: string, deviceId: string) {
  return caseId + "\u0000" + deviceId;
}

export function attemptPath(cell: Pick<RunCell, "caseId" | "deviceId" | "attempt">) {
  return `${cell.caseId}/${cell.deviceId}/attempts/${String(cell.attempt).padStart(3, "0")}`;
}

export function cellDirectory(runId: string, cell: Pick<RunCell, "caseId" | "deviceId" | "attempt">) {
  return `runs/${runId}/${attemptPath(cell)}`;
}

export function runFilePath(
  runId: string,
  cell: Pick<RunCell, "caseId" | "deviceId" | "attempt">,
  file?: string,
) {
  if (!file) return "";
  const clean = file.replace(/^\/+/, "");
  if (clean.startsWith("runs/")) return clean;
  if (clean.startsWith(`${cell.caseId}/${cell.deviceId}/`)) return `runs/${runId}/${clean}`;
  return cellDirectory(runId, cell).replace(/\/+$/, "") + "/" + clean;
}

export function caseFileName(path: string) {
  const name = path.replace(/[\\/]+$/, "").split(/[\\/]/).pop() ?? path;
  return name.replace(/\.vilox\.ts$/, "").replace(/\.(ts|tsx|js|jsx)$/, "");
}

export function caseRunSelector(item: Pick<CaseSummary, "path" | "testId">) {
  return item.testId ? `${item.path}#${item.testId}` : item.path;
}

export function caseAppliesToDevice(
  item: CaseDeviceScope,
  device: Pick<DeviceLike, "platform" | "kind">,
) {
  const platforms = item.platforms ?? [];
  const runtimeKinds = item.runtimeKinds ?? [];
  return (platforms.length === 0 || platforms.includes(device.platform))
    && (runtimeKinds.length === 0 || runtimeKinds.includes(device.kind));
}

export function deviceName(deviceId: string, devices: readonly (DeviceLike | RunDeviceSnapshot)[]) {
  const device = devices.find(item => item.deviceId === deviceId);
  const name = deviceDisplayName(device, deviceId);
  return device && !("name" in device) && !device.model?.trim()
    ? `${deviceSummaryLine(device)} · ${name}`
    : name;
}

export function formatSize(bytes?: number) {
  if (bytes === undefined) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(1)} GB`;
}

export function formatDuration(ms?: number) {
  if (ms === undefined || !Number.isFinite(ms) || ms < 0) return "—";
  const totalMilliseconds = Math.round(ms);
  if (totalMilliseconds < 1000) return `${totalMilliseconds} 毫秒`;
  const totalSeconds = Math.floor(totalMilliseconds / 1000);
  const milliseconds = totalMilliseconds % 1000;
  const seconds = totalSeconds % 60;
  const totalMinutes = Math.floor(totalSeconds / 60);
  const minutes = totalMinutes % 60;
  const hours = Math.floor(totalMinutes / 60);
  const secondsLabel = `${seconds}.${String(milliseconds).padStart(3, "0")} 秒`;
  if (hours) return `${hours} 时 ${minutes} 分 ${secondsLabel}`;
  if (minutes) return `${minutes} 分 ${secondsLabel}`;
  return secondsLabel;
}

export function runStartedAt(run: RunPlan | RunSummary) {
  return run.startedAt ?? run.createdAt ?? "";
}

function runFinishedAt(run: RunPlan | RunSummary) {
  return run.finishedAt ?? "";
}

function parseRFC3339(value?: string) {
  const match = value?.match(
    /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d+))?(Z|[+-]\d{2}:\d{2})$/,
  );
  if (!match) return undefined;
  const milliseconds = Date.parse(match[1] + match[3]);
  if (!Number.isFinite(milliseconds)) return undefined;
  const nanoseconds = Number((match[2] ?? "").slice(0, 9).padEnd(9, "0"));
  return { milliseconds, nanoseconds };
}

export function runDuration(run: RunPlan | RunSummary, result?: RunResult | null) {
  if (isRunActive(run.status)) {
    const start = Date.parse(runStartedAt(run));
    const end = Date.now();
    return Number.isFinite(start) && end >= start ? end - start : undefined;
  }
  const start = parseRFC3339(run.startedAt) ?? parseRFC3339(result?.startedAt);
  const end = parseRFC3339(runFinishedAt(run)) ?? parseRFC3339(result?.finishedAt);
  if (!start || !end) return undefined;
  const duration = end.milliseconds - start.milliseconds
    + (end.nanoseconds - start.nanoseconds) / 1_000_000;
  if (duration >= 0) return duration;
  return undefined;
}

export async function listCases(workspace: string, options?: { collect?: boolean }) {
  const value = await call("case.list", workspace, {
    ...(options?.collect ? { collect: true } : {}),
  });
  if (!Array.isArray(value)) throw new Error("用例列表格式无效");
  return value;
}

export async function getRun(workspace: string, runId: string, includeComparisons = false) {
  const value = await call("run.get", workspace, { runId, includeComparisons });
  if (!value?.run?.runId) throw new Error("运行详情格式无效");
  return value;
}

export async function startRun(workspace: string, params: StudioRunInput) {
  const value = await call("run.start", workspace, params);
  if (!value?.runId) throw new Error("运行未返回 runId");
  return value;
}

function preflightInput({ order: _order, seed: _seed, ...input }: StudioRunInput) {
  return input;
}

async function preflightRun(workspace: string, params: StudioRunInput) {
  const value = await call("run.preflight", workspace, preflightInput(params));
  if (!Array.isArray(value?.checks) || !Array.isArray(value?.readiness)
    || !Array.isArray(value?.ready?.cells)) {
    throw new Error("预检查返回格式无效");
  }
  return value;
}

export async function rerunRun(workspace: string, params: MethodParams<"run.rerun">) {
  const value = await call("run.rerun", workspace, params);
  if (!value?.runId) throw new Error("重跑未返回 runId");
  return value;
}

export async function cancelRun(workspace: string, runId: string) {
  return call("run.cancel", workspace, { runId });
}

export async function exportRun(
  workspace: string,
  params: MethodParams<"run.export">,
) {
  const value = await call("run.export", workspace, params);
  if (!value?.path) throw new Error("导出未返回文件路径");
  return value;
}

export async function importRun(workspace: string, file: string) {
  const value = await call("run.import", workspace, { file });
  if (!value?.runId) throw new Error("导入未返回本机 runId");
  return value;
}

export function runInputsChanged(event: EngineEvent, workspace: string) {
  if (event.workspaceId && event.workspaceId !== workspace) return false;
  return event.kind === "workspace.extensions.updated" || event.kind === "workspace.updated"
    || event.kind === "workspace.removed" || event.kind === "engine.events.gap";
}

// The same device set may be selected in a different order after reopening.
// Only the notice uses this representation. Preflight and submission stay ordered.
function runNoticeTarget(workspace: string, input: StudioRunInput, originAppId?: string) {
  // An app row opens the form. Whole-file qualification can include other
  // apps, so the reviewed cells identify the submitted work across rows.
  const reviewed = input.kind === "qualify" ? input.confirmation : undefined;
  const app = reviewed?.cells.length && reviewed.cells.every(cell => cell.appId)
    ? undefined : input.appId || originAppId;
  const cells = reviewed
    ? reviewed.cells.map(cell => JSON.stringify([cell.caseId, cell.deviceId, cell.appId, cell.packageId]))
    : input.cells?.map(cell => cellKey(cell.caseId, cell.deviceId));
  return JSON.stringify([
    workspace, input.kind ?? "run", app, input.cases, [...input.deviceIds].sort(),
    reviewed?.project ?? input.project, reviewed?.scene ?? input.scene,
    input.repeat ?? 1, input.order ?? "sequential", input.seed, reviewed?.app ?? input.app, cells?.sort(),
  ]);
}

// The Engine returns a complete, ordered selection for each trust choice.
// A fresh intent or recheck must not inherit either the report or its consent.
export function useRunSubmission(
  workspace: string,
  input: StudioRunInput | null,
  onStarted: (runId: string, qualification: boolean) => void,
  options: { onInputsChanged?: (startError?: string) => void; appId?: string } = {},
) {
  const { onInputsChanged, appId } = options;
  const { devices, subscribeEngineEvents, runNotices, showRunNotice, settleRunNotice } = useStudio();
  const key = input ? JSON.stringify([workspace, preflightInput(input)]) : "";
  const readiness = JSON.stringify(input?.deviceIds.map(id => {
    const device = devices.find(row => row.deviceId === id);
    return device && [device.platform, device.kind, device.connection, device.state, device.ready,
      device.occupiedBy, device.occupiedRun, device.ca?.status];
  }));
  const [build, setBuild] = useState<{ by: "commit" | "build"; value: string }>();
  const [inspection, setInspection] = useState<{ report: RunPreflight; includeCA: boolean } | "stale">();
  const [checking, setChecking] = useState(false);
  const [sent, setSent] = useState<RunNotice>();
  const [error, setError] = useState("");
  const current = useRef<{ submitted: boolean; invalidated: boolean } | null>(null);
  useLayoutEffect(() => () => { current.current = null; }, []);
  useLayoutEffect(() => {
    if (!key && !onInputsChanged) return;
    return subscribeEngineEvents(event => {
      if (!runInputsChanged(event, workspace)) return;
      if (current.current?.submitted) {
        // Defer plan refresh while the original submission is in flight.
        current.current.invalidated = true;
        return;
      }
      if (current.current) {
        current.current = null;
        setChecking(false);
        setInspection("stale");
      } else {
        setInspection(previous => previous && "stale");
      }
      onInputsChanged?.();
    });
  }, [key, onInputsChanged, subscribeEngineEvents, workspace]);

  // Impact analysis temporarily clears its input while refreshing the plan.
  // Keep the invalidation visible until the next explicit preflight.
  const refreshingPlan = Boolean(onInputsChanged);
  useLayoutEffect(() => setBuild(undefined), [key]);
  useLayoutEffect(() => {
    setInspection(previous => previous && (key || refreshingPlan) ? "stale" : undefined);
    setError("");
    // A lost device cancels a check, but cannot retract an already sent write.
    if (current.current?.submitted) {
      current.current.invalidated = true;
      return;
    }
    current.current = null;
    setChecking(false);
  }, [key, readiness, refreshingPlan]);

  const preflight = inspection === "stale" ? undefined : inspection?.report;
  const checked = inspection !== "stale" && Boolean(inspection?.includeCA);
  const extra = preflight?.includingUnconfirmedCa
    ? preflight.includingUnconfirmedCa.ready.cells.length - preflight.ready.cells.length
    : 0;
  const selection = checked ? preflight?.includingUnconfirmedCa?.ready : preflight?.ready;
  const readyCount = selection?.cells.length ?? 0;
  const unknown = preflight?.readiness.filter(row => row.status === "unknown").length ?? 0;
  const canDebugOriginal = unknown > extra && !preflight?.readiness.some(row => row.status === "blocked");
  const params = input && build?.value.trim()
    ? { ...input, app: { ...input.app, [build.by]: build.value.trim() } }
    : input;
  const target = params && runNoticeTarget(workspace, params, appId);
  const readyTarget = params && selection && runNotices.length
    ? runNoticeTarget(workspace, params.kind === "qualify"
      ? { ...params, confirmation: preflight?.confirmation }
      : { ...params, ...selection })
    : undefined;
  const submitted = sent && sent.target === target ? sent.submittedTarget : readyTarget;
  const notice = runNotices.find(item => item.target === sent?.target && item.state === "starting")
    ?? runNotices.find(item => item.target === (target ?? sent?.target)
      || (submitted && item.submittedTarget === submitted));
  const starting = notice?.state === "starting";
  const unconfirmed = notice?.state === "unknown" ? notice : undefined;
  const busy = checking || starting;

  useLayoutEffect(() => {
    if (notice?.state !== "rejected") return;
    setError(notice.message ?? "");
    settleRunNotice(notice);
  }, [notice, settleRunNotice]);

  async function submit(action: "check" | "ready" | "qualify" | "original" = "ready") {
    if (notice || current.current || !workspace || !target || !params?.cases.length || !params.deviceIds.length) return;
    if (action === "original" && !canDebugOriginal) return;
    const request = { submitted: false, invalidated: false };
    const pending: RunNotice = { workspace, target, state: "starting" };
    let issued: StudioRunInput | undefined;
    let outcome: RunNotice | undefined;
    let runId: string | undefined;
    current.current = request;
    setError("");
    try {
      let selected = selection;
      let confirmation = preflight?.confirmation;
      if (!preflight || action === "check") {
        setInspection(undefined);
        setChecking(true);
        const report = await preflightRun(workspace, params);
        if (current.current !== request) return;
        if (!build && report.checks.some(check => check.code === "BUILD_INPUT_UNCONFIRMED")) {
          setBuild({ by: "commit", value: "" });
        }
        setInspection({ report, includeCA: false });
        selected = report.ready;
        confirmation = report.confirmation;
        // One-click starts are safe only if the entire applicable plan is ready.
        if (action === "check" || selected.cells.length !== report.readiness.length) return;
      }
      if (action !== "original" && !selected?.cells.length) return;
      if (action === "qualify" && preflight && readyCount !== preflight.readiness.length) return;
      if (confirmation && action === "ready" && selected) {
        const chosen = new Set(selected.cells.map(cell => cellKey(cell.caseId, cell.deviceId)));
        confirmation = {
          ...confirmation,
          cells: confirmation.cells.filter(cell => chosen.has(cellKey(cell.caseId, cell.deviceId))),
        };
      }
      // The ready selection can cover fewer devices and cases than the form.
      // Reopening just that subset must still find its original receipt.
      issued = action === "qualify"
        ? { ...params, kind: "qualify", confirmation }
        : { ...params, ...(action === "original" ? {} : selected), confirmation };
      pending.submittedTarget = runNoticeTarget(workspace, issued);
      setSent(pending);
      if (runNotices.some(item => item.submittedTarget === pending.submittedTarget)) return;
      request.submitted = true;
      setChecking(false);
      showRunNotice(pending);
      const result = action === "qualify"
        ? await call("case.qualify", workspace, {
            confirmation, path: issued.cases[0], deviceIds: issued.deviceIds, appId: issued.appId, app: issued.app,
            project: issued.project, scene: issued.scene, requireDevicesIdle: issued.requireDevicesIdle,
          })
        : await startRun(workspace, issued);
      if (!result?.runId) throw new Error("运行未返回 runId");
      runId = result.runId;
    } catch (reason) {
      const message = reason instanceof Error ? reason.message : "检查或启动运行失败";
      if (issued && request.submitted && outcomeUnknown(reason)) {
        const names = issued.deviceIds.map(id => deviceName(id, devices)).join("、");
        const scope = issued.cases.length === 1 ? issued.cases[0] : `${issued.cases.length} 条用例`;
        const operation = issued.kind === "qualify" ? "整文件验证" : "运行";
        outcome = { ...pending, state: "unknown", message: `${operation} · ${scope} · ${names}。未收到明确回执，运行可能已经开始。请先核对运行记录。${message}` };
        if (current.current === request) setInspection(undefined);
      } else if (current.current === request) {
        const changed = message.includes("RUN_PREFLIGHT_CHANGED");
        const failure = changed ? "运行输入已变化，请重新检查。" + message : message;
        const refresh = request.invalidated && onInputsChanged;
        if (changed || request.invalidated) setInspection("stale");
        if (refresh) refresh(failure);
        else setError(failure);
      } else if (request.submitted) {
        outcome = { ...pending, state: "rejected", message };
      }
    } finally {
      if (request.submitted) settleRunNotice(pending, outcome);
      if (current.current === request) {
        current.current = null;
        setChecking(false);
        if (request.submitted && !outcome) setSent(undefined);
        if (runId) onStarted(runId, action === "qualify");
      }
    }
  }

  return {
    preflight, readyCount, error: unconfirmed?.message ?? error, busy, submit, build,
    unconfirmed,
    changeBuild(by: "commit" | "build", value: string) {
      setBuild({ by, value });
      setInspection("stale");
      setError("");
    },
    planChanged: inspection === "stale",
    checking, starting,
    qualificationBlocked: Boolean(preflight && (!readyCount || readyCount !== preflight.readiness.length)),
    choice: {
      extra, checked, disabled: busy,
      onChange: (includeCA: boolean) => {
        if (preflight && extra > 0) setInspection({ report: preflight, includeCA });
      },
    },
    debugOriginal: canDebugOriginal ? { unknown, start: () => submit("original") } : undefined,
  };
}
