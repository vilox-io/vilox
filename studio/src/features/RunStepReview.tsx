import { useEffect, useRef, useState } from "react";
import { RefreshCw, ScanEye, Sparkles } from "lucide-react";
import { call } from "../bridge";
import type {
  MethodParams,
  RunReviewFrame,
  RunReviewResult,
  VisualReviewDetails,
} from "../generated/protocol";
import type { RunCell, RunStep } from "../run-submission";
import { formatDuration, runFilePath } from "../run-submission";
import { useStudio } from "../StudioContext";
import { Badge, Button, Dialog, SegmentedControl, Select, Skeleton } from "../ui";
import { useEngineFile } from "./RunTrace";
import "./RunStepReview.css";

type ReviewStatus = RunReviewResult["status"];
type ReferenceMode = "self" | "step" | "archived";

function reviewTone(status?: ReviewStatus) {
  if (status === "pass") return "ok" as const;
  if (status === "fail") return "err" as const;
  if (status === "unverified") return "warn" as const;
  return "muted" as const;
}

function reviewStatusLabel(status?: ReviewStatus) {
  if (status === "pass") return "复核通过";
  if (status === "fail") return "复核不符";
  if (status === "unverified") return "无法判定";
  return "未复核";
}

function checkTone(status: string) {
  if (status === "pass") return "ok" as const;
  if (status === "fail") return "err" as const;
  return "warn" as const;
}

function defaultExpectation(step: RunStep) {
  if (!step.assertion?.modelJudged || typeof step.assertion.expected !== "string") return "";
  return step.assertion.expected;
}

function persistedStatus(step: RunStep): ReviewStatus | undefined {
  if (!step.review) return undefined;
  if (step.status === "passed") return "pass";
  if (step.status === "failed") return "fail";
  if (step.status === "unverified") return "unverified";
  return undefined;
}

function ReviewImage({
  workspace,
  path,
  caption,
  empty,
}: {
  workspace: string;
  path: string;
  caption: string;
  empty: string;
}) {
  const file = useEngineFile(workspace, path, "blob");
  return (
    <figure className="s4-step-review-figure">
      {path && file.loading && <Skeleton lines={4} />}
      {path && !file.loading && (file.error || !file.url) && (
        <p className="s4-inline-error" role="alert">{file.error || "图片读取失败"}</p>
      )}
      {!path && <p className="s4-step-review-empty">{empty}</p>}
      {path && file.url && <img src={file.url} alt={caption} />}
      <figcaption>{caption}</figcaption>
    </figure>
  );
}

function ReviewResultView({
  status,
  explanation,
  meta,
  details,
}: {
  status: ReviewStatus;
  explanation?: string;
  meta: string[];
  details?: VisualReviewDetails;
}) {
  const checks = details?.checks ?? [];
  return (
    <div className="s4-step-review-result">
      <div className="s4-step-review-verdict">
        <Badge tone={reviewTone(status)}>{reviewStatusLabel(status)}</Badge>
        {meta.length > 0 && <span className="s4-step-review-meta">{meta.join(" · ")}</span>}
      </div>
      {explanation && <p className="s4-step-review-text">{explanation}</p>}
      {checks.length > 0 && (
        <ul className="s4-step-review-checks">
          {checks.map((check, index) => (
            <li key={index}>
              <Badge tone={checkTone(check.status)}>{check.status === "pass" ? "通过" : check.status === "fail" ? "不符" : "未验证"}</Badge>
              <strong>{check.name}</strong>
              {check.reason && <span>{check.reason}</span>}
            </li>
          ))}
        </ul>
      )}
      {details?.current && (
        <details className="s4-step-review-history">
          <summary>查看画面描述</summary>
          <div className="s4-step-review-desc">
            <em>实际</em>
            <p>{details.current}</p>
            {details.reference && (
              <>
                <em>参考</em>
                <p>{details.reference}</p>
              </>
            )}
          </div>
        </details>
      )}
    </div>
  );
}

export function RunStepReview({
  workspace,
  runId,
  cell,
  step,
  steps,
}: {
  workspace: string;
  runId: string;
  cell: RunCell;
  step: RunStep;
  steps: RunStep[];
}) {
  const { online } = useStudio();
  const attempt = cell.attempt ?? 1;
  const cellId = cell.caseId + "/" + cell.deviceId;
  const frame: RunReviewFrame = { runId, cellId, attempt, step: step.index };
  const review = step.review;
  const originalStatus = persistedStatus(step);
  const [open, setOpen] = useState(false);
  const [expectation, setExpectation] = useState(() => defaultExpectation(step));
  const [refMode, setRefMode] = useState<ReferenceMode>(review?.referenceImage ? "archived" : "self");
  const [refStepIndex, setRefStepIndex] = useState("");
  const [direct, setDirect] = useState(false);
  const [result, setResult] = useState<RunReviewResult | undefined>(undefined);
  const [history, setHistory] = useState<RunReviewResult[]>([]);
  const [historyError, setHistoryError] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [updateOpen, setUpdateOpen] = useState(false);
  const [updating, setUpdating] = useState(false);
  const [updateError, setUpdateError] = useState("");
  const [updatedPath, setUpdatedPath] = useState("");
  const reviewSeq = useRef(0);
  const updateSeq = useRef(0);

  useEffect(() => () => {
    reviewSeq.current += 1;
    updateSeq.current += 1;
  }, []);

  useEffect(() => {
    if (!open || !online) return;
    let active = true;
    const at = { runId, cellId, attempt, step: step.index };
    setHistoryError("");
    call("run.reviews", workspace, { frame: at }).then(rows => {
      if (active) setHistory(rows);
    }).catch(cause => {
      if (active) setHistoryError(cause instanceof Error ? cause.message : "读取复核记录失败");
    });
    return () => { active = false; };
  }, [open, online, workspace, runId, cellId, attempt, step.index, result?.reviewId]);

  const referenceSteps = steps.filter(item =>
    item.index !== step.index
    && item.attempt === attempt
    && Boolean(item.screenshot && item.tree),
  );
  const referenceStep = referenceSteps.find(item => String(item.index) === refStepIndex);
  const hasArchivedReference = Boolean(review?.referenceImage);
  const referenceItems = [
    { id: "self", label: "单图" },
    ...(referenceSteps.length > 0 ? [{ id: "step", label: "另一步骤" }] : []),
    ...(hasArchivedReference ? [{ id: "archived", label: "归档参考" }] : []),
  ];

  const trimmedExpectation = expectation.trim();
  const modeReason = refMode === "step" && !referenceStep
    ? "先选择同次尝试的参考步骤"
    : refMode === "archived" && !hasArchivedReference
      ? "此步骤没有归档参考图"
      : !step.screenshot || !step.tree
        ? "当前步骤缺少截图或界面树"
        : !trimmedExpectation
          ? "请填写复核预期"
          : undefined;
  const submitReason = !online
    ? "Engine 离线"
    : busy
      ? "复核进行中"
      : updating
        ? "正在更新参考图"
        : modeReason;
  const canSubmit = !submitReason;

  async function submitReview() {
    const trimmed = expectation.trim();
    if (!online || busy || updating || !trimmed || modeReason) return;
    const requestSeq = ++reviewSeq.current;
    setBusy(true);
    setError("");
    const common = {
      current: frame,
      expectation: trimmed,
      ...(direct ? { direct: true } : {}),
    };
    let params: MethodParams<"run.review"> = common;
    if (refMode === "step" && referenceStep) {
      params = { ...common, reference: { ...frame, step: referenceStep.index } };
    } else if (refMode === "archived" && review?.referenceImage) {
      params = { ...common, useArchivedReference: true };
    }
    try {
      const value = await call("run.review", workspace, params);
      if (reviewSeq.current !== requestSeq) return;
      setResult(value);
    } catch (reason) {
      if (reviewSeq.current !== requestSeq) return;
      setError(reason instanceof Error ? reason.message : "复核请求失败");
    } finally {
      if (reviewSeq.current === requestSeq) setBusy(false);
    }
  }

  async function confirmUpdateReference() {
    if (updating || busy || updatedPath || !review?.referenceKey || !review.referenceVersion) return;
    const requestSeq = ++updateSeq.current;
    setUpdating(true);
    setUpdateError("");
    try {
      const value = await call("case.reference", workspace, {
        frame,
        expectedVersion: review.referenceVersion,
      });
      if (updateSeq.current !== requestSeq) return;
      setUpdatedPath(value.path);
      setUpdateOpen(false);

    } catch (reason) {
      if (updateSeq.current !== requestSeq) return;
      setUpdateError(reason instanceof Error ? reason.message : "更新参考图失败");
    } finally {
      if (updateSeq.current === requestSeq) setUpdating(false);
    }
  }

  const shownStatus = result?.status ?? originalStatus;
  const shownDetails = result ? result.details : review?.details;
  const shownExplanation = result
    ? result.explanation
    : typeof step.assertion?.actual === "string"
      ? step.assertion.actual.replace(/^(pass|fail|unverified):\s*/, "")
      : undefined;
  const shownMeta = result
    ? [
        result.model ?? "",
        result.durationMs !== undefined ? `耗时 ${formatDuration(result.durationMs)}` : "",
        result.inputTokens !== undefined ? `输入 ${result.inputTokens} tokens` : "",
        result.outputTokens !== undefined ? `输出 ${result.outputTokens} tokens` : "",
      ].filter(Boolean)
    : [review?.durationMs !== undefined ? `耗时 ${formatDuration(review.durationMs)}` : ""].filter(Boolean);
  const refStepPath = runFilePath(runId, cell, referenceStep?.screenshot);
  const archivedPath = runFilePath(runId, cell, review?.referenceImage);
  const archivedInfo = [review?.referencePlatform, review?.referenceVersion?.slice(0, 8)].filter(Boolean).join(" · ");
  const referenceCaption = refMode === "step"
    ? `参考步骤${referenceStep ? ` ${referenceStep.index}` : ""}`
    : `归档参考${archivedInfo ? ` · ${archivedInfo}` : ""}`;
  const updateButtonReason = updatedPath
    ? "本次归档已更新过参考图，请重新运行后再更新"
    : !online
      ? "Engine 离线"
      : busy
        ? "复核进行中"
        : updating
          ? "正在更新参考图"
          : undefined;

  return (
    <details
      className="s4-step-review-panel"
      open={open}
      onToggle={event => setOpen(event.currentTarget.open)}
    >
      <summary>
        <ScanEye size={15} strokeWidth={1.75} aria-hidden="true" />
        <span className="s4-step-review-title">AI 复核 · 步骤 {step.index}</span>
        <Badge tone={reviewTone(shownStatus)}>{reviewStatusLabel(shownStatus)}</Badge>
      </summary>
      {open && (
        <div className="s4-step-review-body">
          <div className="s4-step-review-figures">
            <ReviewImage
              workspace={workspace}
              path={runFilePath(runId, cell, step.screenshot)}
              caption={`实际 · 步骤 ${step.index}`}
              empty="此步骤没有截图"
            />
            {refMode !== "self" && (
              <ReviewImage
                key={`${refMode}:${refStepIndex}:${archivedPath}`}
                workspace={workspace}
                path={refMode === "step" ? refStepPath : archivedPath}
                caption={referenceCaption}
                empty={refMode === "step" ? "请选择参考步骤" : "归档尚无参考图"}
              />
            )}
          </div>

          <div className="s4-step-review-form">
            <textarea
              className="s4-step-review-expectation"
              aria-label="明确预期"
              rows={3}
              maxLength={4000}
              placeholder="填写明确的复核预期"
              value={expectation}
              disabled={busy || updating}
              onChange={event => setExpectation(event.target.value)}
            />
            <SegmentedControl
              ariaLabel="参考来源"
              items={referenceItems}
              value={refMode}
              onChange={id => setRefMode(id as ReferenceMode)}
            />
            {refMode === "step" && (
              <Select
                aria-label="参考步骤"
                value={refStepIndex}
                disabled={busy || updating}
                onChange={event => setRefStepIndex(event.target.value)}
              >
                <option value="">选择同次尝试的参考步骤</option>
                {referenceSteps.map(item => (
                  <option key={item.index} value={item.index}>
                    步骤 {item.index} · {item.action}
                  </option>
                ))}
              </Select>
            )}
            <div className="s4-step-review-options">
              <label className="s4-step-review-direct">
                <input
                  type="checkbox"
                  checked={direct}
                  disabled={busy || updating}
                  onChange={event => setDirect(event.target.checked)}
                />
                <span>原图联合复核</span>
              </label>
              {refMode === "archived" && !review?.referenceKey && (
                <span className="s4-muted">原运行未绑定用例包参考</span>
              )}
            </div>
            <div className="s4-step-review-actions">
              <Button
                size="sm"
                variant="primary"
                icon={<Sparkles size={15} strokeWidth={1.75} />}
                disabled={!canSubmit}
                disabledReason={submitReason}
                onClick={() => void submitReview()}
              >
                {busy ? "复核中…" : "开始复核"}
              </Button>
              {review?.referenceKey && review.referenceVersion && (
                <Button
                  size="sm"
                  variant="secondary"
                  icon={<RefreshCw size={14} strokeWidth={1.75} />}
                  disabled={Boolean(updateButtonReason)}
                  disabledReason={updateButtonReason}
                  onClick={() => {
                    setUpdateError("");
                    setUpdateOpen(true);
                  }}
                >
                  更新参考图
                </Button>
              )}
            </div>
            {updatedPath && (
              <p className="s4-step-review-updated">
                已写入本地用例包 <code>{updatedPath}</code>，下次运行生效。
              </p>
            )}
            {error && <p className="s4-inline-error" role="alert">{error}</p>}
            {shownStatus && (
              <ReviewResultView
                status={shownStatus}
                explanation={shownExplanation}
                meta={shownMeta}
                details={shownDetails}
              />
            )}
            {review?.modelCalls?.length ? (
              <details className="s4-step-review-history">
                <summary>原运行 · {review.modelCalls.length} 次模型调用</summary>
                {review.modelCalls.map((call, index) => (
                  <p key={index} className="s4-step-review-meta">
                    {[
                      call.capability === "vision" ? "视觉" : call.capability === "decide" ? "裁决" : call.capability,
                      call.model,
                      formatDuration(call.durationMs),
                      call.inputTokens !== undefined && `输入 ${call.inputTokens} tokens`,
                      call.outputTokens !== undefined && `输出 ${call.outputTokens} tokens`,
                      call.errorCode,
                    ].filter(Boolean).join(" · ")}
                  </p>
                ))}
              </details>
            ) : null}
            {review?.referenceCreated && <p className="s4-muted">已建立参考图，下一次运行将进行比对。</p>}
            {historyError && <p className="s4-inline-error" role="alert">{historyError}</p>}
            {history.filter(item => item.reviewId !== result?.reviewId).map(item => (
              <details key={item.reviewId} className="s4-step-review-history">
                <summary>{new Date(item.reviewedAt).toLocaleString()} · {reviewStatusLabel(item.status)}</summary>
                <p>{item.expectation}</p>
                <ReviewResultView
                  status={item.status}
                  explanation={item.explanation}
                  meta={[
                    item.direct ? "原图联合复核" : "结构化复核",
                    item.useArchivedReference ? "归档参考图" : item.reference ? "参考步骤 " + item.reference.step : "单图",
                    item.model ?? "",
                    item.durationMs !== undefined ? formatDuration(item.durationMs) : "",
                  ].filter(Boolean)}
                  details={item.details}
                />
              </details>
            ))}
          </div>
        </div>
      )}

      <Dialog
        open={updateOpen}
        onClose={() => !updating && setUpdateOpen(false)}
        closeDisabledReason={updating ? "正在更新用例包" : undefined}
        title="更新本地用例包参考图"
        footer={
          <>
            <Button size="sm" variant="ghost" disabled={updating} onClick={() => setUpdateOpen(false)}>
              取消
            </Button>
            <Button
              size="sm"
              variant="primary"
              disabled={updating}
              disabledReason={updating ? "正在写入用例包" : undefined}
              onClick={() => void confirmUpdateReference()}
            >
              {updating ? "更新中…" : "确认更新"}
            </Button>
          </>
        }
      >
        <p className="s4-step-review-text">
          将把步骤 {step.index} 的当前截图保存到本地用例包
          {review?.referenceKey ? <code> {review.referenceKey}</code> : ""}
          ，从下次运行起生效。当前复核继续使用归档图片。
        </p>
        {updateError && <p className="s4-inline-error" role="alert">{updateError}</p>}
      </Dialog>
    </details>
  );
}
