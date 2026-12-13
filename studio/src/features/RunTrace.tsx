import { useEffect, useState } from "react";
import { CircleAlert, CircleCheck, CircleDashed, CircleSlash, CircleX } from "lucide-react";
import { localizeDeviceReason } from "../device-state";
import type { RunAssertion, RunAttachment, RunStep } from "../run-submission";
import { assertionFailureLabel, formatDuration, runErrorCode } from "../run-submission";
import { Badge, EmptyState, Skeleton } from "../ui";
import { readEngineBlob, readEngineText } from "../report-download";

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
  const [state, setState] = useState<FileState>({ url: "", text: "", loading: false, error: "" });
  useEffect(() => {
    if (!workspace || !path) {
      setState({ url: "", text: "", loading: false, error: "" });
      return;
    }
    let active = true;
    let objectUrl = "";
    setState({ url: "", text: "", loading: true, error: "" });
    void (async () => {
      try {
        if (kind === "blob") {
          const blob = await readEngineBlob(workspace, path);
          if (!active) return;
          objectUrl = URL.createObjectURL(blobType ? blob.slice(0, blob.size, blobType) : blob);
          setState({ url: objectUrl, text: "", loading: false, error: "" });
        } else {
          const text = await readEngineText(workspace, path);
          if (!active) return;
          setState({ url: "", text, loading: false, error: "" });
        }
      } catch (reason) {
        if (!active) return;
        setState({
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
  }, [workspace, path, kind, blobType]);
  return state;
}

function stepTone(status: string) {
  const value = status.toLowerCase();
  if (["passed", "pass", "ok", "settled_ok"].includes(value)) return "ok" as const;
  if (["failed", "fail", "error"].includes(value)) return "err" as const;
  if (["running", "started"].includes(value)) return "info" as const;
  if (["skipped", "skip"].includes(value)) return "muted" as const;
  return "muted" as const;
}

type StepDisplayTone = ReturnType<typeof stepTone> | "notice" | "expected";

function stepKey(attempt: number, index: number) {
  return `${attempt}:${index}`;
}

function confirmedRejections(steps: RunStep[]) {
  const failedSteps = new Set(
    steps.flatMap(step => (
      typeof step.attempt === "number"
        && Number.isInteger(step.attempt)
        && stepTone(step.status) === "err"
        ? [stepKey(step.attempt, step.index)]
        : []
    )),
  );
  const confirmed = new Set<string>();
  for (const step of steps) {
    const attempt = step.attempt;
    const rejectedStep = step.assertion?.rejectedStep;
    if (
      typeof attempt !== "number"
      || !Number.isInteger(attempt)
      || stepTone(step.status) !== "ok"
      || step.assertion?.kind !== "rejection"
      || typeof rejectedStep !== "number"
      || !Number.isInteger(rejectedStep)
    ) continue;
    const key = stepKey(attempt, rejectedStep);
    if (failedSteps.has(key)) confirmed.add(key);
  }
  return confirmed;
}

function stepDisplayTone(step: RunStep, cellStatus: string, confirmed: Set<string>) {
  const tone = stepTone(step.status);
  if (tone !== "err") return tone;
  if (
    typeof step.attempt === "number"
    && Number.isInteger(step.attempt)
    && confirmed.has(stepKey(step.attempt, step.index))
  ) {
    return "expected" as const;
  }
  const code = runErrorCode(step.error ?? "");
  if (step.assertion || code === "ASSERTION_FAILED" || code === "ASSERTION_UNVERIFIED") return "err" as const;
  if (cellStatus === "running" || cellStatus === "passed") return "notice" as const;
  return "err" as const;
}

const evidenceReasons: Record<string, string> = {
  NATIVE_OBSERVATION_BUSY: "设备正忙",
  NATIVE_OBSERVATION_TRANSPORT_FAILED: "设备通信失败",
  RUNNER_RECOVERY_UNSUPPORTED: "执行器不支持恢复",
};

function evidenceSummary(step: RunStep) {
  const error = step.evidenceError?.trim();
  if (!error) return "";
  const missing = [];
  if (!step.screenshot) missing.push("截图");
  if (!step.tree) missing.push("界面树");
  const label = missing.length ? `未采集到${missing.join("和")}` : "证据采集异常";
  const message = error.replace(/^(?:screenshot|step evidence) unavailable:\s*/i, "").split(/\r?\n/, 1)[0];
  const code = runErrorCode(message);
  const reason = evidenceReasons[code] ?? localizeDeviceReason(code);
  return reason ? `${label} · ${reason}` : label;
}

function StepIcon({ tone }: { tone: StepDisplayTone }) {
  if (tone === "ok") return <CircleCheck size={16} strokeWidth={1.75} />;
  if (tone === "expected") return <CircleCheck size={16} strokeWidth={1.75} />;
  if (tone === "err") return <CircleX size={16} strokeWidth={1.75} />;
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

export function AssertionSummary({ assertion }: { assertion: RunAssertion }) {
  return (
    <div className="s4-assertion">
      <span><em>期望</em><code>{assertionValue(assertion.expected)}</code></span>
      <span><em>实际</em><code>{assertionValue(assertion.actual)}</code></span>
      {assertion.modelJudged && <Badge tone="info">模型判断</Badge>}
    </div>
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
}: {
  steps: RunStep[];
  loading: boolean;
  error: string;
  cellStatus: string;
  selectedIndex: number;
  onSelect: (index: number) => void;
  attachmentsByStep?: Map<number, RunAttachment[]>;
}) {
  if (loading && !steps.length) {
    return <div className="s4-step-skeleton"><Skeleton lines={6} /></div>;
  }
  if (error) return <p className="s4-inline-error" role="alert">{error}</p>;
  if (!steps.length) {
    if (cellStatus === "blocked") return <EmptyState title="准备阶段受阻" description="此格尚未执行用例步骤。" />;
    if (cellStatus === "interrupted") return <EmptyState title="运行已中断" description="中断前未记录完整步骤。" />;
    if (cellStatus === "queued") return <EmptyState title="等待这一格开始执行" />;
    if (cellStatus === "running") return <EmptyState title="正在等待首个步骤完成" />;
    return <EmptyState title="这一格没有步骤记录" />;
  }
  const rejectedSteps = confirmedRejections(steps);
  const stepRows = steps.map((step, rowIndex) => ({
    step,
    rowKey: `${step.attempt ?? "legacy"}:${step.index}:${rowIndex}`,
    tone: stepDisplayTone(step, cellStatus, rejectedSteps),
  }));
  const returnedErrorCount = stepRows.filter(row => row.tone === "notice").length;
  return (
    <>
      {returnedErrorCount > 0 && (
        <p className="s4-step-notice-summary" role="status">
          {returnedErrorCount} 个操作返回错误
        </p>
      )}
      <ol className="s4-steps">
        {stepRows.map(({ step, rowKey, tone }) => {
          const rawError = step.error?.trim() ?? "";
          const failureLabel = tone === "err" ? assertionFailureLabel(rawError) : undefined;
          const evidence = evidenceSummary(step);
          const returnedError = tone === "notice" || tone === "expected"
            ? runErrorCode(rawError || step.status.toUpperCase())
            : "";
          const returnedErrorDetail = (tone === "notice" || tone === "expected")
            && rawError
            && rawError !== returnedError
            ? rawError
            : "";
          return (
            <li key={rowKey}>
              <button
                type="button"
                className={"s4-step" + (step.index === selectedIndex ? " is-selected" : "")}
                onClick={() => onSelect(step.index)}
              >
                <span className={"s4-step-icon is-" + tone} aria-hidden="true">
                  <StepIcon tone={tone} />
                </span>
                <span className="s4-step-copy">
                  <span className="s4-step-title">
                    <span className="s4-step-index">{step.index}</span>
                    <strong>{step.action}</strong>
                    {step.target && <span className="s4-step-target">{step.target}</span>}
                  </span>
                  {tone === "notice" && (
                    <span className="s4-step-notice">返回错误 · {returnedError}</span>
                  )}
                  {tone === "expected" && (
                    <span className="s4-step-expected">
                      符合预期 · <code>{returnedError}</code>
                    </span>
                  )}
                  {(tone === "notice" || tone === "expected") && returnedErrorDetail && (
                    <span className={"s4-step-error is-" + tone}>{returnedErrorDetail}</span>
                  )}
                  {tone !== "notice" && tone !== "expected" && step.error && (
                    <span className="s4-step-error">
                      {failureLabel && <strong>{failureLabel} · </strong>}
                      {step.error}
                    </span>
                  )}
                  {evidence && (
                    <span className="s4-step-evidence" title={step.evidenceError}>{evidence}</span>
                  )}
                  {step.assertion && <AssertionSummary assertion={step.assertion} />}
                  {(attachmentsByStep?.get(step.index)?.length ?? 0) > 0 && (
                    <span className="s4-step-attachments">
                      {attachmentsByStep!.get(step.index)!.map(attachment => (
                        <span key={attachment.name} className="s4-step-attachment">{attachment.name}</span>
                      ))}
                    </span>
                  )}
                </span>
                <span className="s4-step-time">{formatDuration(step.durationMs)}</span>
              </button>
            </li>
          );
        })}
      </ol>
    </>
  );
}
