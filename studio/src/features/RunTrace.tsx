import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import { ArrowDown, ArrowUp, CircleAlert, CircleCheck, CircleDashed, CircleSlash, CircleX, FileText, Image as ImageIcon } from "lucide-react";
import { localizeDeviceReason } from "../device-state";
import type { RunAttachment, RunStep } from "../run-submission";
import { assertionFailureLabel, formatDuration, formatSize, runErrorCode } from "../run-submission";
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
    let active = true;
    let objectUrl = "";
    void (async () => {
      try {
        if (kind === "blob") {
          const blob = await readEngineBlob(workspace, path);
          if (!active) return;
          objectUrl = URL.createObjectURL(blobType ? blob.slice(0, blob.size, blobType) : blob);
          setState({ key, url: objectUrl, text: "", loading: false, error: "" });
        } else {
          const text = await readEngineText(workspace, path);
          if (!active) return;
          setState({ key, url: "", text, loading: false, error: "" });
        }
      } catch (reason) {
        if (!active) return;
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
      active = false;
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [workspace, path, kind, blobType, key]);
  // A different step can render before the previous effect is cleaned up.
  return state?.key === key ? state : { url: "", text: "", loading: Boolean(workspace && path), error: "" };
}

function TransferSummary({ transfers }: { transfers: NonNullable<RunStep["transfers"]> }) {
  const last = transfers[transfers.length - 1];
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
    <span className="s4-step-review s4-step-transfer">
      {transfers.length > 1 && <span>{transfers.length} 次观察合计</span>}
      <span>等待响应 {formatDuration(wait)}</span>
      <span>接收 {formatDuration(read)}</span>
      <span>{formatSize(bytes)}</span>
      {reason && <span className={last.stage === "waitExpired" ? undefined : "s4-step-error"}>
        {reason}
        {last.expectedBytes > 0 && ` · 已收 ${formatSize(last.receivedBytes)} / ${formatSize(last.expectedBytes)}`}
      </span>}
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
  return (
    <span className="s4-assertion">
      {assertion.matcher && <span><em>条件</em><code>{assertion.negated ? "不满足 " : ""}{assertion.matcher}</code></span>}
      <span><em>预期</em><code>{assertionValue(assertion.expected)}</code></span>
      <span><em>实际</em><code>{assertionValue(assertion.actual)}</code></span>
      {assertion.modelJudged && (
        <span className="s4-assertion-model">
          <ReviewBadge step={step} />
          {step.error?.trim() && <code>{step.error.trim()}</code>}
        </span>
      )}
    </span>
  );
}

type RunEvidenceKind = "screenshot" | "tree";

function automationMs(step: RunStep) {
  return (step.durationMs ?? 0) - (step.review?.durationMs ?? 0);
}

const nativePhase = { resolve: "定位", wait: "等待", act: "执行", verify: "验证", capture: "采集" };
const nativeEffect = { applied: "已产生操作效果", not_applied: "操作未生效", unknown: "操作结果未知" };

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
}) {
  const list = useRef<HTMLOListElement>(null);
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

  function jump(index: number) {
    const button = list.current?.querySelector<HTMLButtonElement>(`[data-step="${index}"]`);
    if (!button) return;
    onSelect(index);
    button.focus({ preventScroll: true });
    requestAnimationFrame(() => {
      if (button === document.activeElement) button.scrollIntoView({ block: "nearest" });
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
          const selected = step.index === selectedIndex;
          const rawError = step.error?.trim() ?? "";
          const failureLabel = tone === "err" ? assertionFailureLabel(rawError) : undefined;
          const attachments = attachmentsByStep?.get(step.index);
          const modelJudged = Boolean(step.assertion?.modelJudged);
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
                  {tone === "err" && (step.nativeDiagnostics || step.nativeEffect) && (
                    <span className="s4-step-review s4-step-transfer" aria-label="设备端诊断">
                      {step.nativeDiagnostics && <span>{nativePhase[step.nativeDiagnostics.phase]}阶段</span>}
                      {step.nativeEffect && <span>{nativeEffect[step.nativeEffect]}</span>}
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
                    <TransferSummary transfers={step.transfers} />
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
                    </span>
                  )}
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
            </li>
          );
        })}
      </ol>
    </div>
  );
}
