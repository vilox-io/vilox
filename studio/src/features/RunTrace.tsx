import { useEffect, useState } from "react";
import { CircleCheck, CircleDashed, CircleSlash, CircleX } from "lucide-react";
import type { RunAssertion, RunAttachment, RunStep } from "../run-submission";
import { formatDuration } from "../run-submission";
import { Badge, Banner, EmptyState, Skeleton } from "../ui";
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

function StepIcon({ status }: { status: string }) {
  const tone = stepTone(status);
  if (tone === "ok") return <CircleCheck size={16} strokeWidth={1.75} />;
  if (tone === "err") return <CircleX size={16} strokeWidth={1.75} />;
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
  cellPassed,
  selectedIndex,
  onSelect,
  attachmentsByStep,
}: {
  steps: RunStep[];
  loading: boolean;
  error: string;
  cellPassed: boolean;
  selectedIndex: number;
  onSelect: (index: number) => void;
  attachmentsByStep?: Map<number, RunAttachment[]>;
}) {
  if (loading && !steps.length) {
    return <div className="s4-step-skeleton"><Skeleton lines={6} /></div>;
  }
  if (error) return <p className="s4-inline-error" role="alert">{error}</p>;
  if (!steps.length) {
    return (
      <EmptyState
        title="还没有步骤"
        description="运行开始后，每一步会显示在这里。"
      />
    );
  }
  const failedStepCount = steps.filter(step => stepTone(step.status) === "err").length;
  return (
    <>
      {cellPassed && failedStepCount > 0 && (
        <div className="s4-pane-pad">
          <Banner tone="warn">{failedStepCount} 个步骤返回错误</Banner>
        </div>
      )}
      <ol className="s4-steps">
        {steps.map(step => (
          <li key={step.index}>
            <button
              type="button"
              className={"s4-step" + (step.index === selectedIndex ? " is-selected" : "")}
              onClick={() => onSelect(step.index)}
            >
              <span className={"s4-step-icon is-" + stepTone(step.status)} aria-hidden="true">
                <StepIcon status={step.status} />
              </span>
              <span className="s4-step-copy">
                <span className="s4-step-title">
                  <span className="s4-step-index">{step.index}</span>
                  <strong>{step.action}</strong>
                  {step.target && <span className="s4-step-target">{step.target}</span>}
                </span>
                {step.error && <span className="s4-step-error">{step.error}</span>}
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
        ))}
      </ol>
    </>
  );
}
