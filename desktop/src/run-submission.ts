import { useRef, useState } from "react";
import { call, StudioError } from "./bridge";
import type { MethodParams, Run } from "./generated/protocol";
import type { Perform } from "./types";

type CaseRunMethod = "case.tryDraft" | "case.qualify";
type CaseRunParams = MethodParams<"case.tryDraft"> & { definitionHash: string };
type RunSubmission = { method: "run.start"; params: MethodParams<"run.start"> } | { method: CaseRunMethod; params: CaseRunParams };
const runKinds = { "run.start": "regression", "case.tryDraft": "draft", "case.qualify": "qualification" } as const;

function coverageIdentity(targets: MethodParams<"run.start">["coverageTargets"]): string {
  if (!Array.isArray(targets) || !targets.length || targets.some(target => !target ||
      !["android", "ios", "harmony"].includes(target.platform) || !["physical", "simulator"].includes(target.runtimeKind) ||
      target.requiredDeviceId !== undefined && (typeof target.requiredDeviceId !== "string" || !target.requiredDeviceId)))
    throw new Error("运行覆盖目标缺失或无效。");
  const identities = targets.map(target => JSON.stringify([target.platform, target.runtimeKind, target.requiredDeviceId])).sort();
  if (new Set(identities).size !== identities.length)
    throw new Error("运行覆盖目标重复。");
  return JSON.stringify(identities);
}

function useRunRequestSubmission(workspace: string, perform: Perform, onStarted: (run: Run) => void) {
  const [failure, setFailure] = useState<Error>();
  const errorCode = failure instanceof StudioError ? failure.code : undefined;
  const error = failure instanceof StudioError ? `${failure.code}: ${failure.message}` : failure?.message ?? "";
  const [busy, setBusy] = useState(false);
  const inFlight = useRef(false);
  function confirmed(value: unknown, submission: RunSubmission): Run {
    const expected = submission.params;
    const run = value as Run;
    const sourceRunId = "sourceRunId" in expected ? expected.sourceRunId : undefined;
    // Assignment can append regression candidates; the frozen coverage targets
    // still identify this original submission exactly.
    if (!run || run.workspaceId !== workspace || !run.runId || !run.definitionHash || !Array.isArray(run.deviceIds) ||
        run.kind !== runKinds[submission.method] ||
        (run.definitionHash !== expected.definitionHash || submission.method !== "run.start" && run.deviceIds.length !== expected.deviceIds.length ||
          expected.deviceIds.some(id => !run.deviceIds.includes(id))) ||
        submission.method === "run.start" && (run.sourceRunId !== sourceRunId ||
          coverageIdentity(run.coverageTargets) !== coverageIdentity(submission.params.coverageTargets)))
      throw new Error("运行回执与提交内容不一致。");
    return run;
  }
  async function submit(submission: RunSubmission) {
    if (inFlight.current) return;
    inFlight.current = true; setBusy(true); setFailure(undefined);
    try {
      const run = await perform(async () => {
        try {
          const result = submission.method === "run.start" ? await call("run.start", workspace, submission.params)
            : submission.method === "case.tryDraft" ? await call("case.tryDraft", workspace, submission.params)
            : await call("case.qualify", workspace, submission.params);
          return confirmed(result, submission);
        }
        catch (cause) {
          setFailure(cause instanceof Error ? cause : new Error("运行请求失败。"));
          throw cause;
        }
      }, submission.method === "case.qualify" ? "已提交无需模型资格验证；资格以报告结果为准，尚未冻结。"
        : submission.method === "case.tryDraft" ? "已提交该版本的草稿试跑。" : undefined);
      if (run) onStarted(run);
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }
  return { submit, busy, error, errorCode, blocked: busy };
}

export function useRunSubmission(workspace: string, perform: Perform, onStarted: (run: Run) => void) {
  const submission = useRunRequestSubmission(workspace, perform, onStarted);
  return { ...submission, submit: (params: MethodParams<"run.start">) => submission.submit({ method: "run.start", params }) };
}

export function useCaseRunSubmission(workspace: string, perform: Perform, onStarted: (run: Run) => void) {
  const submission = useRunRequestSubmission(workspace, perform, onStarted);
  return { ...submission, submit: (method: CaseRunMethod, params: CaseRunParams) => submission.submit({ method, params }) };
}
