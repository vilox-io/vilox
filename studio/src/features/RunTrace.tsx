import { Fragment, useEffect, useRef, useState, type KeyboardEvent } from "react";
import { ArrowDown, ArrowUp, ChevronDown, ChevronRight, CircleAlert, CircleCheck, CircleDashed, CircleSlash, CircleX, FileText, Image as ImageIcon } from "lucide-react";
import { localizeDeviceReason } from "../device-state";
import type { ObservationTransfer, RunAttachment, RunStep } from "../run-submission";
import { assertionFailureLabel, formatDuration, formatSize, runErrorCode } from "../run-submission";
import type { NetworkTrace, NetworkTraceCandidate } from "../generated/protocol";
import { Badge, EmptyState, Skeleton } from "../ui";
import { readEngineBlob, readEngineText } from "../report-download";
import "./run-evidence.css";
import "./RunTrace.css";

type FileState = {
  url: string;
  text: string;
  loading: boolean;
  error: string;
};

export function useEngineFile(
  workspace: string,
  path: string,
  kind: "blob" | "text",
  blobType = "",
) {
  const key = JSON.stringify([workspace, path, kind, blobType]);
  const [state, setState] = useState<(FileState & { key: string }) | null>(null);
  useEffect(() => {
    setState(null);
    if (!workspace || !path) {
      return;
    }
    const controller = new AbortController();
    const { signal } = controller;
    let objectUrl = "";
    void (async () => {
      try {
        if (kind === "blob") {
          const blob = await readEngineBlob(workspace, path, signal);
          if (signal.aborted) return;
          objectUrl = URL.createObjectURL(blobType ? blob.slice(0, blob.size, blobType) : blob);
          setState({ key, url: objectUrl, text: "", loading: false, error: "" });
        } else {
          const text = await readEngineText(workspace, path, signal);
          if (signal.aborted) return;
          setState({ key, url: "", text, loading: false, error: "" });
        }
      } catch (reason) {
        if (signal.aborted) return;
        setState({
          key,
          url: "",
          text: "",
          loading: false,
          error: reason instanceof Error ? reason.message : "读取文件失败",
        });
      }
    })();
    return () => {
      controller.abort();
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [workspace, path, kind, blobType, key]);
  // A different step can render before the previous effect is cleaned up.
  return state?.key === key ? state : { url: "", text: "", loading: Boolean(workspace && path), error: "" };
}

function TransferSummary({ transfers, evidenceId, postOperation }: {
  transfers: ObservationTransfer[];
  evidenceId?: string;
  postOperation?: boolean;
}) {
  const last = transfers[transfers.length - 1];
  const device = last.deviceMs;
  const multiple = transfers.length > 1;
  const wait = transfers.reduce((total, item) => total + item.waitMs, 0);
  const read = transfers.reduce((total, item) => total + item.readMs, 0);
  const bytes = transfers.reduce((total, item) => total + item.receivedBytes, 0);
  const reason = {
    headers: "响应头未到达",
    headersStalled: "等待响应头超时",
    body: "响应体未收完",
    bodyStalled: "响应体接收停滞",
    decode: "响应解析失败",
    waitExpired: "条件等待期限已到",
    complete: "",
  }[last.stage];
  return (
    <span className="s4-step-review s4-step-transfer" aria-label={postOperation ? "操作后取证传输" : "操作内观察传输"}>
      {postOperation && <span>操作后取证</span>}
      {multiple && <span>{transfers.length} 次观察合计</span>}
      <span>等待响应 {formatDuration(wait)}</span>
      <span>接收 {formatDuration(read)}</span>
      <span>{formatSize(bytes)}</span>
      {multiple && (last.transferId || reason || last.decodeMs !== undefined) && (
        <span>末次等待 {formatDuration(last.waitMs)} · 接收 {formatDuration(last.readMs)}</span>
      )}
      {last.decodeMs !== undefined && <span>解析 {formatDuration(last.decodeMs)}</span>}
      {device && <span>等待期间设备耗时</span>}
      {device?.observe !== undefined && <span>观察 {formatDuration(device.observe)}</span>}
      {device?.serialize !== undefined && <span>序列化 {formatDuration(device.serialize)}</span>}
      {device?.compress !== undefined && <span>压缩 {formatDuration(device.compress)}</span>}
      {reason && <span className={last.stage === "waitExpired" ? undefined : "s4-step-error"}>
        {reason}
        {last.expectedBytes > 0 && ` · 已收 ${formatSize(last.receivedBytes)} / ${formatSize(last.expectedBytes)}`}
      </span>}
      {last.transferId && <code>传输 {last.transferId}</code>}
      {evidenceId && evidenceId !== last.transferId && <code>归档帧 {evidenceId}</code>}
    </span>
  );
}

function stepTone(status: string) {
  const value = status.toLowerCase();
  if (["passed", "pass", "ok", "settled_ok"].includes(value)) return "ok" as const;
  if (["failed", "fail", "error"].includes(value)) return "err" as const;
  if (["unverified", "unknown"].includes(value)) return "unverified" as const;
  if (["running", "started"].includes(value)) return "info" as const;
  return "muted" as const;
}

type StepDisplayTone = ReturnType<typeof stepTone> | "notice" | "expected";

function stepKey(step: RunStep, index = step.index) {
  return `${step.attempt ?? "legacy"}:${index}`;
}

function confirmedRejections(steps: RunStep[]) {
  const byStep = new Map(steps.map(step => [stepKey(step), step]));
  const related = new Map<RunStep, RunStep>();
  for (const step of steps) {
    const rejectedStep = step.assertion?.rejectedStep;
    if (
      step.assertion?.kind !== "rejection"
      || stepTone(step.status) !== "ok"
      || !Number.isInteger(step.attempt)
      || typeof rejectedStep !== "number"
      || !Number.isInteger(rejectedStep)
      || rejectedStep < 1
      || rejectedStep >= step.index
    ) continue;
    const rejected = byStep.get(stepKey(step, rejectedStep));
    if (!rejected || stepTone(rejected.status) !== "err") continue;
    related.set(step, rejected);
    related.set(rejected, step);
  }
  return related;
}

function stepDisplayTone(step: RunStep, cellStatus: string, related?: RunStep) {
  const tone = stepTone(step.status);
  if (tone !== "err") return tone;
  if (related) return "expected" as const;
  const code = runErrorCode(step.error ?? "");
  if (step.assertion || code === "ASSERTION_FAILED" || code === "ASSERTION_UNVERIFIED") return "err" as const;
  if (cellStatus === "running" || cellStatus === "passed") return "notice" as const;
  return "err" as const;
}

const evidenceReasons: Record<string, string> = {
  OBSERVATION_TREE_UNAVAILABLE: "采集帧已标记为不完整",
  NATIVE_OBSERVATION_BUSY: "设备正忙",
  NATIVE_OBSERVATION_CAPTURE_FAILED: "设备画面采集失败",
  NATIVE_OBSERVATION_TRANSPORT_FAILED: "设备通信失败",
  RUNNER_RECOVERY_UNSUPPORTED: "执行器不支持恢复",
};

function evidenceSummary(step: RunStep, error: string) {
  let label = "证据采集异常";
  if (!step.screenshot && !step.tree) label = "缺少截图和界面树";
  else if (!step.screenshot) label = "缺少截图，已保留界面树";
  else if (!step.tree) label = "缺少界面树，已保留截图";
  const code = runErrorCode(error.replace(/^(?:screenshot|step evidence) unavailable:\s*/i, ""));
  const reason = evidenceReasons[code] ?? localizeDeviceReason(code);
  return reason && reason !== code ? `${label} · ${reason}` : label;
}

// Runs of net.observe steps that all succeeded cleanly collapse into one row
// once there are at least this many in a row.
const OBSERVE_GROUP_MIN = 3;

function isQuietObserveStep(step: RunStep, related?: RunStep) {
  return (
    step.action === "net.observe" &&
    stepTone(step.status) === "ok" &&
    !step.error?.trim() &&
    !step.evidenceError?.trim() &&
    !step.assertion &&
    !related &&
    // An incomplete scan or uncertain candidates are signal worth seeing —
    // keep those steps visible instead of folding them into a group.
    (!step.network || (step.network.complete && step.network.uncertain === 0))
  );
}

interface ObserveGroup {
  key: string;
  start: number;
  end: number;
  spanMs?: number;
}

// Engine timestamps are UTC RFC3339Nano; keep full millisecond precision so
// short observe runs don't collapse to a 0 ms span.
function stepInstantMs(value?: string) {
  const match = value?.match(/^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d+))?(Z|[+-]\d{2}:\d{2})$/);
  if (!match) return undefined;
  const milliseconds = Date.parse(match[1] + match[3]);
  if (!Number.isFinite(milliseconds)) return undefined;
  return milliseconds + Number((match[2] ?? "").slice(0, 9).padEnd(9, "0")) / 1_000_000;
}

// Wall-clock span of the group, from the first step's start to the last step's
// finish — the real elapsed time, not the sum of durations.
function observeGroupSpan(steps: RunStep[]): number | undefined {
  const first = steps[0];
  const last = steps[steps.length - 1];
  const start = stepInstantMs(first?.startedAt);
  const end = stepInstantMs(last?.finishedAt);
  if (start === undefined || end === undefined || end < start) return undefined;
  return end - start;
}

const networkConditionLabels: Record<NetworkTrace["conditions"][number], string> = {
  host: "域名",
  hosts: "域名列表",
  method: "方法",
  path: "路径",
  pathRegex: "路径正则",
  query: "查询参数",
  headers: "请求头",
  body: "请求体",
};

const networkDimensionLabels: Record<NonNullable<NetworkTraceCandidate["dimension"]>, string> = {
  ...networkConditionLabels,
  detail: "详情",
  capture: "抓包",
  url: "URL",
};

const networkOutcomeLabels: Record<NetworkTraceCandidate["outcome"], string> = {
  matched: "匹配",
  uncertain: "不确定",
  rejected: "已排除",
};

function StepIcon({ tone }: { tone: StepDisplayTone }) {
  if (tone === "ok" || tone === "expected") return <CircleCheck size={16} strokeWidth={1.75} />;
  if (tone === "err") return <CircleX size={16} strokeWidth={1.75} />;
  if (tone === "unverified") return <CircleAlert size={16} strokeWidth={1.75} />;
  if (tone === "notice") return <CircleAlert size={16} strokeWidth={1.75} />;
  if (tone === "muted") return <CircleSlash size={16} strokeWidth={1.75} />;
  return <CircleDashed size={16} strokeWidth={1.75} />;
}

function assertionValue(value: unknown) {
  if (value === undefined) return "—";
  if (value === null) return "null";
  if (typeof value === "string") return value;
  return JSON.stringify(value);
}

function ReviewBadge({ step }: { step: RunStep }) {
  if (!step.review) {
    if (step.status === "skipped") return <Badge tone="muted">模型审查已跳过</Badge>;
    return <Badge tone="muted">未调用模型</Badge>;
  }
  if (step.review.failed) return <Badge tone="warn">模型请求失败</Badge>;
  if (step.status === "unverified") return <Badge tone="warn">模型未能判定</Badge>;
  if (step.status === "failed") return <Badge tone="err">模型判定不符</Badge>;
  if (step.status === "passed") return <Badge tone="info">模型判定通过</Badge>;
  return <Badge tone="info">模型判断</Badge>;
}

function AssertionSummary({ step }: { step: RunStep }) {
  const { assertion } = step;
  if (!assertion) return null;
  const observations = assertion.observationSteps ?? [];
  return (
    <span className="s4-assertion">
      {assertion.matcher && <span><em>条件</em><code>{assertion.negated ? "不满足 " : ""}{assertion.matcher}</code></span>}
      <span><em>预期</em><code>{assertionValue(assertion.expected)}</code></span>
      <span><em>实际</em><code>{assertionValue(assertion.actual)}</code></span>
      {observations.length > 0 && (
        <span><em>观察</em><code>步骤 {observations[0]}{observations.length > 1 ? `–${observations[observations.length - 1]} · 共 ${observations.length} 次` : ""}</code></span>
      )}
      {assertion.modelJudged && (
        <span className="s4-assertion-model">
          <ReviewBadge step={step} />
          {step.error?.trim() && <code>{step.error.trim()}</code>}
        </span>
      )}
    </span>
  );
}

function NetworkTraceSummary({ trace, onFlow }: { trace: NetworkTrace; onFlow?: (flowId: string) => void }) {
  const candidates = trace.candidates ?? [];
  return (
    <div className="s4-nettrace">
      <div className="s4-nettrace-line">
        <em>条件</em>
        <code>{trace.conditions.length ? trace.conditions.map(c => networkConditionLabels[c] ?? c).join(" · ") : "全部流量"}</code>
        <em>序列</em>
        <code>{trace.afterSeq}–{trace.throughSeq}</code>
      </div>
      <div className="s4-nettrace-line">
        <em>检查</em><code>{trace.examined}</code>
        <em>匹配</em><code>{trace.matched}</code>
        <em>不确定</em><code>{trace.uncertain}</code>
        <em>完整性</em><code className={trace.complete ? "" : "s4-nettrace-warn"}>{trace.complete ? "完整" : "不完整"}</code>
      </div>
      {candidates.length > 0 && (
        <div className="s4-nettrace-candidates">
          {candidates.map(candidate => {
            const dimension = candidate.dimension ? networkDimensionLabels[candidate.dimension] ?? candidate.dimension : "";
            const label = [candidate.flowId, networkOutcomeLabels[candidate.outcome],
              dimension && `${candidate.outcome === "uncertain" ? "待核实" : "排除于"}${dimension}`,
              candidate.error].filter(Boolean).join(" · ");
            return onFlow ? (
              <button
                key={candidate.flowId}
                type="button"
                className={`s4-flow is-${candidate.outcome}`}
                title={`打开流量 ${candidate.flowId}`}
                onClick={() => onFlow(candidate.flowId)}
              >
                {label}
              </button>
            ) : (
              <code key={candidate.flowId} className={`s4-flow is-${candidate.outcome}`}>{label}</code>
            );
          })}
        </div>
      )}
    </div>
  );
}

type RunEvidenceKind = "screenshot" | "tree";

function automationMs(step: RunStep) {
  return (step.durationMs ?? 0) - (step.review?.durationMs ?? 0);
}

const nativePhase = { resolve: "定位", wait: "等待", act: "执行", verify: "验证", capture: "采集" };
const nativeEffect = { applied: "输入已发出", not_applied: "输入未生效", unknown: "操作结果未知" };

function actionLabel(step: RunStep) {
  return step.nativeAction ? step.action + " · " + step.nativeAction : step.action;
}

// Engine timestamps are UTC RFC3339Nano. Preserve sub-millisecond ordering.
function instant(value: string) {
  return value.slice(0, 19) + value.slice(20, -1).padEnd(9, "0");
}

function overlappingSteps(steps: RunStep[], selected?: RunStep) {
  if (!selected?.startedAt || !selected.finishedAt) return [];
  const start = instant(selected.startedAt);
  const end = instant(selected.finishedAt);
  return steps.filter(other => other !== selected && other.attempt === selected.attempt &&
    other.startedAt && other.finishedAt && instant(other.startedAt) < end && instant(other.finishedAt) > start);
}

function StepJump({ label, steps, onJump }: {
  label: string;
  steps: RunStep[];
  onJump: (index: number) => void;
}) {
  if (!steps.length) return null;
  if (steps.length === 1) {
    return (
      <button type="button" onClick={() => onJump(steps[0].index)}>
        {label} · 步骤 {steps[0].index}
      </button>
    );
  }
  return (
    <select aria-label={`定位${label}步骤`} value="" onChange={event => onJump(Number(event.target.value))}>
      <option value="" disabled>{label} {steps.length} 处</option>
      {steps.map(step => (
        <option key={stepKey(step)} value={step.index}>步骤 {step.index} · {actionLabel(step)} · {formatDuration(automationMs(step))}</option>
      ))}
    </select>
  );
}

export function RunTrace({
  steps,
  loading,
  error,
  cellStatus,
  selectedIndex,
  onSelect,
  attachmentsByStep,
  laterOutcome,
  onOpenEvidence,
  onFlow,
}: {
  steps: RunStep[];
  loading: boolean;
  error: string;
  cellStatus: string;
  selectedIndex: number;
  onSelect: (index: number) => void;
  attachmentsByStep?: Map<number, RunAttachment[]>;
  laterOutcome?: "same-cell-passed" | "same-cell-failed" | "same-cell-unverified";
  onOpenEvidence?: (step: RunStep, kind: RunEvidenceKind) => void;
  onFlow?: (flowId: string) => void;
}) {
  const list = useRef<HTMLOListElement>(null);
  const [expandedGroups, setExpandedGroups] = useState<ReadonlySet<string>>(new Set());
  const [collapsedGroups, setCollapsedGroups] = useState<ReadonlySet<string>>(new Set());
  const [selectionSeen, setSelectionSeen] = useState(selectedIndex);
  if (loading && !steps.length) {
    return <div className="s4-step-skeleton"><Skeleton lines={6} /></div>;
  }
  if (error) return <p className="s4-inline-error" role="alert">{error}</p>;
  if (!steps.length) {
    if (cellStatus === "blocked") return <EmptyState title="准备阶段受阻" description="此格尚未执行用例步骤。" />;
    if (cellStatus === "interrupted") return <EmptyState title="运行已中断" description="中断前未记录完整步骤。" />;
    if (cellStatus === "unverified") return <EmptyState title="无法判定这一格" description="没有记录足以判定通过或失败的步骤。" />;
    if (cellStatus === "queued") return <EmptyState title="等待这一格开始执行" />;
    if (cellStatus === "running") return <EmptyState title="正在等待首个步骤完成" />;
    return <EmptyState title="这一格没有步骤记录" />;
  }
  const rejections = confirmedRejections(steps);
  const failures: RunStep[] = [];
  const notices: RunStep[] = [];
  const gaps: RunStep[] = [];
  const expected: RunStep[] = [];
  const slow: RunStep[] = [];
  const parallel = overlappingSteps(steps, steps.find(step => step.index === selectedIndex));
  const stepRows = steps.map(step => {
    const related = rejections.get(step);
    const tone = stepDisplayTone(step, cellStatus, related);
    const evidence = step.evidenceError?.trim();
    if (tone === "err") failures.push(step);
    if (tone === "notice") notices.push(step);
    if (tone === "expected") expected.push(step);
    if (tone !== "expected" && automationMs(step) > 5000) slow.push(step);
    if (evidence) gaps.push(step);
    return { step, tone, related, evidence };
  });

  slow.sort((a, b) => automationMs(b) - automationMs(a));

  // Collapse runs of >= OBSERVE_GROUP_MIN consecutive clean net.observe steps:
  // same attempt AND contiguous step indices. Each group records its span of
  // positions in stepRows.
  const observeGroups: ObserveGroup[] = [];
  const groupByStart = new Map<number, ObserveGroup>();
  const groupedPositions = new Set<number>();
  {
    let runStart = -1;
    const flush = (runEnd: number) => {
      if (runStart >= 0 && runEnd - runStart + 1 >= OBSERVE_GROUP_MIN) {
        const group: ObserveGroup = {
          key: `${steps[runStart].attempt ?? "legacy"}:${steps[runStart].index}-${steps[runEnd].index}`,
          start: runStart,
          end: runEnd,
          spanMs: observeGroupSpan(steps.slice(runStart, runEnd + 1)),
        };
        observeGroups.push(group);
        groupByStart.set(runStart, group);
        for (let p = runStart; p <= runEnd; p++) groupedPositions.add(p);
      }
      runStart = -1;
    };
    for (let position = 0; position < stepRows.length; position++) {
      const { step, related } = stepRows[position];
      // A quiet observe step always starts or extends a run; when attempt or
      // index continuity breaks, the open run closes first so this step opens
      // a fresh run instead of being swallowed by the boundary.
      const contiguous =
        runStart >= 0 &&
        step.attempt === steps[runStart].attempt &&
        step.index === steps[position - 1].index + 1;
      const quiet = isQuietObserveStep(step, related);
      if (!quiet || !contiguous) flush(position - 1);
      if (quiet && runStart < 0) runStart = position;
    }
    flush(stepRows.length - 1);
  }

  const groupContainingSelected = observeGroups.find(group =>
    steps.slice(group.start, group.end + 1).some(step => step.index === selectedIndex));

  // Selection changed: drop the manual collapse of whichever group holds the
  // newly selected step, so jumping or selecting into a group always reveals
  // it — while collapsing with a member still selected stays collapsed.
  if (selectionSeen !== selectedIndex) {
    setSelectionSeen(selectedIndex);
    if (groupContainingSelected && collapsedGroups.has(groupContainingSelected.key)) {
      const key = groupContainingSelected.key;
      setCollapsedGroups(current => {
        const next = new Set(current);
        next.delete(key);
        return next;
      });
    }
  }

  function toggleGroup(group: ObserveGroup) {
    const open = groupIsOpen(group);
    const key = group.key;
    setExpandedGroups(current => {
      const next = new Set(current);
      if (open) next.delete(key);
      else next.add(key);
      return next;
    });
    setCollapsedGroups(current => {
      const next = new Set(current);
      if (open) next.add(key);
      else next.delete(key);
      return next;
    });
  }

  function groupIsOpen(group: ObserveGroup) {
    if (collapsedGroups.has(group.key)) return false;
    return group === groupContainingSelected || expandedGroups.has(group.key);
  }

  // Archived screenshot/tree neighbours of the selected step, for prev/next navigation.
  const selectedStep = steps.find(step => step.index === selectedIndex);
  const hasEvidence = (step: RunStep, kind: RunEvidenceKind) =>
    kind === "screenshot" ? Boolean(step.screenshot) : Boolean(step.tree);
  const evidenceAround = (kind: RunEvidenceKind) => {
    if (!selectedStep) return {};
    const sameAttempt = steps.filter(step => step.attempt === selectedStep.attempt);
    return {
      prev: sameAttempt.filter(step => step.index < selectedStep.index && hasEvidence(step, kind)).pop(),
      next: sameAttempt.find(step => step.index > selectedStep.index && hasEvidence(step, kind)),
    };
  };
  const screenshotAround = evidenceAround("screenshot");
  const treeAround = evidenceAround("tree");

  function jump(index: number) {
    // Expand the collapsed observe group first so the target row exists in the DOM.
    const position = steps.findIndex(step => step.index === index);
    const group = position >= 0
      ? observeGroups.find(item => position >= item.start && position <= item.end)
      : undefined;
    if (group) {
      const key = group.key;
      setExpandedGroups(current => new Set(current).add(key));
      setCollapsedGroups(current => {
        if (!current.has(key)) return current;
        const next = new Set(current);
        next.delete(key);
        return next;
      });
    }
    onSelect(index);
    requestAnimationFrame(() => {
      const button = list.current?.querySelector<HTMLButtonElement>(`[data-step="${index}"]`);
      if (!button) return;
      button.focus({ preventScroll: true });
      button.scrollIntoView({ block: "nearest" });
    });
  }

  function navigate(event: KeyboardEvent<HTMLButtonElement>, position: number) {
    if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return;
    let next: number;
    switch (event.key) {
      case "ArrowUp": next = position - 1; break;
      case "ArrowDown": next = position + 1; break;
      case "Home": next = 0; break;
      case "End": next = steps.length - 1; break;
      default: return;
    }
    event.preventDefault();
    if (steps[next]) jump(steps[next].index);
  }

  // A collapsed group counts as one row: arrows skip past it, Enter/Space
  // expand it via the native button click.
  function navigateGroup(event: KeyboardEvent<HTMLButtonElement>, group: ObserveGroup) {
    if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return;
    const open = groupIsOpen(group);
    let next: number;
    switch (event.key) {
      case "ArrowUp": next = group.start - 1; break;
      case "ArrowDown": next = open ? group.start : group.end + 1; break;
      case "Home": next = 0; break;
      case "End": next = steps.length - 1; break;
      default: return;
    }
    event.preventDefault();
    if (steps[next]) jump(steps[next].index);
  }

  return (
    <div className="s4-trace">
      {(failures.length > 0 || expected.length > 0 || laterOutcome) && (
        <section className="s4-step-diagnosis" aria-label="失败诊断">
          {expected.length > 0 && (
            <div className="s4-step-diagnosis-kind is-expected">
              <strong>预期拒绝</strong>
              <span>{expected.length} 个错误均有后续断言确认。</span>
            </div>
          )}
          {failures.length > 0 && (
            <div className="s4-step-diagnosis-kind is-unexpected">
              <strong>意外失败</strong>
              <span>{failures.length} 个步骤未被预期拒绝断言确认，原始错误保留在步骤内。</span>
            </div>
          )}
          {laterOutcome === "same-cell-passed" && (
            <div className="s4-step-diagnosis-kind is-recovered">
              <strong>本轮后续尝试通过</strong>
              <span>该用例在同一设备上随后通过，请对照两次执行的步骤与证据。</span>
            </div>
          )}
          {laterOutcome === "same-cell-failed" && (
            <div className="s4-step-diagnosis-kind is-unexpected">
              <strong>本轮后续尝试仍失败</strong>
              <span>对照两次尝试的错误和现场证据。</span>
            </div>
          )}
          {laterOutcome === "same-cell-unverified" && (
            <div className="s4-step-diagnosis-kind is-unverified">
              <strong>本轮后续尝试仍无法判定</strong>
              <span>对比两次尝试，原始证据不足以确认通过或失败。</span>
            </div>
          )}
        </section>
      )}
      {(failures.length > 0 || expected.length > 0 || notices.length > 0 || gaps.length > 0 || slow.length > 0) && (
        <nav className="s4-trace-jumps" aria-label="定位步骤">
          <StepJump label="意外失败" steps={failures} onJump={jump} />
          <StepJump label="预期拒绝" steps={expected} onJump={jump} />
          <StepJump label="返回错误" steps={notices} onJump={jump} />
          <StepJump label="缺证" steps={gaps} onJump={jump} />
          <StepJump label="自动化超 5 秒" steps={slow} onJump={jump} />
        </nav>
      )}
      <ol className="s4-steps" ref={list} aria-label="执行步骤">
        {stepRows.map(({ step, tone, related, evidence }, position) => {
          const group = groupByStart.get(position);
          if (group) {
            const open = groupIsOpen(group);
            const members = stepRows.slice(group.start, group.end + 1);
            const first = members[0].step;
            const last = members[members.length - 1].step;
            return (
              <Fragment key={group.key}>
                <li>
                  <button
                    type="button"
                    className="s4-step s4-observe-group"
                    tabIndex={open ? -1 : 0}
                    onKeyDown={event => navigateGroup(event, group)}
                    onClick={() => toggleGroup(group)}
                    aria-expanded={open}
                  >
                    <span className="s4-step-icon is-ok" aria-hidden="true">
                      <CircleCheck size={16} strokeWidth={1.75} />
                    </span>
                    <span className="s4-step-copy">
                      <span className="s4-step-title">
                        <span className="s4-step-index">{first.index}–{last.index}</span>
                        <strong>{members.length} 次连续网络观察</strong>
                        <span className="s4-step-target">net.observe · 全部成功</span>
                      </span>
                      <span className="s4-step-review">
                        {open ? "点击收起" : "点击展开查看全部步骤"}
                        {group.spanMs !== undefined && ` · 实际跨度 ${formatDuration(group.spanMs)}`}
                      </span>
                    </span>
                    <span className="s4-step-time">
                      {open ? <ChevronDown size={14} strokeWidth={1.75} /> : <ChevronRight size={14} strokeWidth={1.75} />}
                    </span>
                  </button>
                </li>
                {open && members.map((member, offset) => renderStepRow(member, group.start + offset))}
              </Fragment>
            );
          }
          if (groupedPositions.has(position)) return null;
          return renderStepRow({ step, tone, related, evidence }, position);
        })}
      </ol>
    </div>
  );

  function renderStepRow(
    { step, tone, related, evidence }: { step: RunStep; tone: StepDisplayTone; related?: RunStep; evidence?: string },
    position: number,
  ) {
    const selected = step.index === selectedIndex;
    const rawError = step.error?.trim() ?? "";
    const failureLabel = tone === "err" ? assertionFailureLabel(rawError) : undefined;
    const attachments = attachmentsByStep?.get(step.index);
    const modelJudged = Boolean(step.assertion?.modelJudged);
    const network = step.network;
    const showNetwork = network && (step.action === "net.request" || step.action === "net.observe") && (selected || step.status === "failed");
    return (
      <li key={stepKey(step)}>
        <button
          type="button"
          className={"s4-step" + (selected ? " is-selected" : "")}
          data-step={step.index}
          aria-current={selected ? "step" : undefined}
          tabIndex={selected || (selectedIndex < 0 && position === 0) ? 0 : -1}
          onKeyDown={event => navigate(event, position)}
          onClick={() => onSelect(step.index)}
        >
          <span className={"s4-step-icon is-" + tone} aria-hidden="true">
            <StepIcon tone={tone} />
          </span>
          <span className="s4-step-copy">
            <span className="s4-step-title">
              <span className="s4-step-index">{step.index}</span>
              <strong>{actionLabel(step)}</strong>
              {step.target && !attachments?.some(item => item.name === step.target) && (
                <span className="s4-step-target">{step.target}</span>
              )}
            </span>
            {selected && parallel.length > 0 && (
              <span className="s4-step-review">与步骤 {parallel.map(item => item.index).join("、")} 并发，重叠时间只计一次</span>
            )}
            {step.status === "cancelled" ? (
              <span className="s4-step-review">运行已取消</span>
            ) : tone === "unverified" && !modelJudged ? (
              <span className="s4-step-unverified">
                无法判定 · <code>{rawError || step.status}</code>
              </span>
            ) : tone === "notice" || tone === "expected" ? (
              <span className={`s4-step-${tone}`}>
                {tone === "expected" ? "预期拒绝" : "返回错误"} · <code>{rawError || step.status}</code>
              </span>
            ) : !modelJudged && (tone === "err" || rawError) && (
              <span className="s4-step-error">
                {tone === "err" && <strong>{failureLabel ?? "意外失败"}{rawError && " · "}</strong>}
                {rawError && <code>{rawError}</code>}
              </span>
            )}
            {evidence && (
              <span className="s4-step-evidence">
                {evidenceSummary(step, evidence)}
                <code>{evidence}</code>
              </span>
            )}
            {(tone === "err" || selected) && (step.nativeDiagnostics || step.nativeEffect || step.inputCaptureSeq) && (
              <span className="s4-step-review s4-step-transfer" aria-label="设备端诊断">
                {step.nativeDiagnostics && <span>{nativePhase[step.nativeDiagnostics.phase]}阶段</span>}
                {step.nativeEffect && <span>{nativeEffect[step.nativeEffect]}</span>}
                {step.inputCaptureSeq && <code>输入依据帧 {step.inputCaptureSeq}</code>}
                {step.nativeTarget && <span>定位区域 [{step.nativeTarget.bounds.join(", ")}]</span>}
                {step.nativeTarget?.point && <span>输入点 ({step.nativeTarget.point.join(", ")})</span>}
                {step.nativeDiagnostics?.exceptionType && <code>{step.nativeDiagnostics.exceptionType}</code>}
              </span>
            )}
            {step.nativeTiming && (selected || step.status === "failed") && (
              <span className="s4-step-review s4-step-transfer" aria-label="设备端耗时">
                <span>定位 {formatDuration(step.nativeTiming.resolve)}</span>
                <span>等待 {formatDuration(step.nativeTiming.wait)}</span>
                <span>执行 {formatDuration(step.nativeTiming.act)}</span>
                <span>验证 {formatDuration(step.nativeTiming.verify)}</span>
              </span>
            )}
            {step.transfers?.length && (selected || step.status === "failed") ? (
              <TransferSummary transfers={step.transfers} evidenceId={step.evidenceTiming?.transferId} />
            ) : null}
            {step.review && (
              <span className="s4-step-review">
                AI 等待 {formatDuration(step.review.durationMs)}
                {step.review.httpStatus && `（HTTP ${step.review.httpStatus}）`}
                {" · "}本地处理 {formatDuration((step.durationMs ?? 0) - step.review.durationMs - (step.evidenceTiming?.durationMs ?? 0))}
              </span>
            )}
            {step.evidenceTiming && (selected || step.status === "failed") && (
              <span className="s4-step-review">
                操作 {formatDuration((step.durationMs ?? 0) - step.evidenceTiming.durationMs)}
                {" · "}{step.evidenceTiming.source === "operation" ? "原始证据归档"
                  : step.evidenceTiming.source === "checkedTree" ? "补采失败，保留断言树" : "操作后采集与归档"}
                {" "}{formatDuration(step.evidenceTiming.durationMs)}
                {step.evidenceTiming.captureSeq && <>{" · "}取证帧 {step.evidenceTiming.captureSeq}</>}
              </span>
            )}
            {step.evidenceTiming?.transfers?.length && (selected || step.status === "failed") ? (
              <TransferSummary transfers={step.evidenceTiming.transfers} postOperation />
            ) : null}
            <AssertionSummary step={step} />
            {attachments && attachments.length > 0 && (
              <span className="s4-step-attachments">
                {attachments.map(attachment => (
                  <span key={attachment.name} className="s4-step-attachment">{attachment.name}</span>
                ))}
              </span>
            )}
          </span>
          <span className="s4-step-time">{formatDuration(step.durationMs)}</span>
        </button>
        {onOpenEvidence && (step.screenshot || step.tree) && (
          <span className="s4-step-evidence-links">
            {step.screenshot && (
              <button type="button" aria-label={`查看截图 · 步骤 ${step.index}`} onClick={() => onOpenEvidence(step, "screenshot")}>
                <ImageIcon size={13} />查看截图
              </button>
            )}
            {step.tree && (
              <button type="button" aria-label={`查看界面树 · 步骤 ${step.index}`} onClick={() => onOpenEvidence(step, "tree")}>
                <FileText size={13} />查看界面树
              </button>
            )}
          </span>
        )}
        {related && (
          <button type="button" className="s4-step-link" onClick={() => jump(related.index)}>
            {tone === "expected" ? <ArrowDown size={13} /> : <ArrowUp size={13} />}
            {tone === "expected" ? `由步骤 ${related.index} 确认` : `确认步骤 ${related.index} 的预期拒绝`}
          </button>
        )}
        {showNetwork && <NetworkTraceSummary trace={network} onFlow={onFlow} />}
        {selected && onOpenEvidence && (screenshotAround.prev || screenshotAround.next || treeAround.prev || treeAround.next) && (
          <span className="s4-step-evidence-links s4-step-evidence-nav">
            {screenshotAround.prev && (
              <button type="button" onClick={() => onOpenEvidence(screenshotAround.prev!, "screenshot")}>
                <ImageIcon size={13} />上一张截图 · 步骤 {screenshotAround.prev.index}
              </button>
            )}
            {screenshotAround.next && (
              <button type="button" onClick={() => onOpenEvidence(screenshotAround.next!, "screenshot")}>
                <ImageIcon size={13} />下一张截图 · 步骤 {screenshotAround.next.index}
              </button>
            )}
            {treeAround.prev && (
              <button type="button" onClick={() => onOpenEvidence(treeAround.prev!, "tree")}>
                <FileText size={13} />上一棵界面树 · 步骤 {treeAround.prev.index}
              </button>
            )}
            {treeAround.next && (
              <button type="button" onClick={() => onOpenEvidence(treeAround.next!, "tree")}>
                <FileText size={13} />下一棵界面树 · 步骤 {treeAround.next.index}
              </button>
            )}
          </span>
        )}
      </li>
    );
  }
}
