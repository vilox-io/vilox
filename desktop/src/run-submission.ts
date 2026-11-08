import { useEffect, useRef, useState } from "react";
import { call, StudioError, readOriginalRequest, requestReference, requestResultUnconfirmed, type StudioRequestReference } from "./bridge";
import type { MethodParams, Run } from "./generated/protocol";
import type { Perform } from "./types";

type CaseRunMethod = "case.tryDraft" | "case.qualify";
type CaseRunParams = MethodParams<"case.tryDraft"> & { definitionHash: string };
type RunSubmission = { method: "run.start"; params: MethodParams<"run.start"> } | { method: CaseRunMethod; params: CaseRunParams };
type PendingRunRequest = StudioRequestReference & { submission?: RunSubmission };
const runKinds = { "run.start": "regression", "case.tryDraft": "draft", "case.qualify": "qualification" } as const;

function coverageIdentity(targets: MethodParams<"run.start">["coverageTargets"]): string {
  if (!Array.isArray(targets) || !targets.length || targets.some(target => !target ||
      !["android", "ios", "harmony"].includes(target.platform) || !["physical", "simulator"].includes(target.runtimeKind) ||
      target.requiredDeviceId !== undefined && (typeof target.requiredDeviceId !== "string" || !target.requiredDeviceId)))
    throw new Error("运行覆盖目标缺失或无效，请保留原请求并核查回执。");
  const identities = targets.map(target => JSON.stringify([target.platform, target.runtimeKind, target.requiredDeviceId])).sort();
  if (new Set(identities).size !== identities.length)
    throw new Error("运行覆盖目标重复，请保留原请求并核查回执。");
  return JSON.stringify(identities);
}

// All Run entry points share one original RPC locator per workspace. Engine
// owns Run lifecycle; changing forms never authorizes another dispatch.
function useRunRequestSubmission(workspace: string, perform: Perform, onStarted: (run: Run) => void) {
  const key = "vilox:run-request:" + workspace;
  const [pending, setPending] = useState<PendingRunRequest>();
  const [failure, setFailure] = useState<Error>();
  const errorCode = failure instanceof StudioError ? failure.code : undefined;
  const error = failure instanceof StudioError ? `${failure.code}: ${failure.message}` : failure?.message ?? "";
  const [loaded, setLoaded] = useState(false);
  const [busy, setBusy] = useState(false);
  const inFlight = useRef(false), visit = useRef(0);
  function original() {
    const raw = localStorage.getItem(key);
    if (!raw) return undefined;
    const value = JSON.parse(raw) as PendingRunRequest;
    if (!value || !Object.hasOwn(runKinds, value.method) || value.workspaceId !== workspace ||
        typeof value.requestId !== "string" || !value.requestId)
      throw new Error("原运行请求定位符无效，请保留本机记录并核查原请求。");
    if (value.submission && (value.submission.method !== value.method || !value.submission.params ||
        typeof value.submission.params.definitionHash !== "string" || !Array.isArray(value.submission.params.deviceIds)))
      throw new Error("原运行提交身份无效，请保留本机记录并核查原请求。");
    return value;
  }
  useEffect(() => {
    visit.current++;
    const read = () => {
      try {
        const request = original();
        setPending(request);
        setFailure(request && !request.submission ? new Error("原请求缺少真实提交身份，待人工核查；本机记录已保留，不能再次启动。") : undefined);
        setLoaded(true);
      }
      catch (cause) { setPending(undefined); setFailure(cause instanceof Error ? cause : new Error("原运行请求定位符无法读取。")); setLoaded(false); }
    };
    read();
    window.addEventListener("vilox:run-request-changed", read);
    window.addEventListener("storage", read);
    return () => {
      visit.current++;
      window.removeEventListener("vilox:run-request-changed", read);
      window.removeEventListener("storage", read);
    };
  }, [key]);
  function changed() { window.dispatchEvent(new Event("vilox:run-request-changed")); }
  function clear() { localStorage.removeItem(key); changed(); }
  function confirmed(value: unknown, request: PendingRunRequest): Run {
    const submission = request.submission;
    if (!submission) throw new Error("本机记录缺少原提交参数，无法核对运行身份；请保留原请求并核查回执。");
    const expected = submission.params;
    const run = value as Run;
    const sourceRunId = "sourceRunId" in expected ? expected.sourceRunId : undefined;
    // Assignment can append regression candidates; the frozen coverage targets
    // still identify this original submission exactly.
    if (!run || run.workspaceId !== workspace || !run.runId || !run.definitionHash || !Array.isArray(run.deviceIds) ||
        run.kind !== runKinds[request.method as keyof typeof runKinds] ||
        (run.definitionHash !== expected.definitionHash || submission.method !== "run.start" && run.deviceIds.length !== expected.deviceIds.length ||
          expected.deviceIds.some(id => !run.deviceIds.includes(id))) ||
        submission.method === "run.start" && (run.sourceRunId !== sourceRunId ||
          coverageIdentity(run.coverageTargets) !== coverageIdentity(submission.params.coverageTargets)))
      throw new Error("运行回执与原请求身份不一致，请保留原请求并核查回执。");
    return run;
  }
  async function execute(action: () => Promise<Run>, message?: string) {
    if (inFlight.current || !loaded) return;
    const currentVisit = visit.current;
    inFlight.current = true; setBusy(true); setFailure(undefined);
    try {
      const run = await perform(async () => {
        try { return await action(); }
        catch (cause) {
          if (visit.current === currentVisit) setFailure(cause instanceof Error ? cause : new Error("运行响应未确认。"));
          throw cause;
        }
      }, message);
      if (visit.current === currentVisit && run) onStarted(run);
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }
  async function submit(submission: RunSubmission) {
    await execute(async () => {
      const previous = original();
      if (previous) { setPending(previous); throw new Error("原运行请求仍待确认，请先读回，不能再次启动。"); }
      const request = { ...requestReference(submission.method, workspace), submission };
      localStorage.setItem(key, JSON.stringify(request)); changed();
      let result: Run;
      try {
        switch (submission.method) {
          case "run.start": result = await call("run.start", workspace, submission.params, request.requestId); break;
          case "case.tryDraft": result = await call("case.tryDraft", workspace, submission.params, request.requestId); break;
          case "case.qualify": result = await call("case.qualify", workspace, submission.params, request.requestId); break;
        }
      } catch (cause) {
        if (!requestResultUnconfirmed(cause)) clear();
        throw cause;
      }
      // A received Run can already be executing. Local validation failure keeps
      // its original locator so callers read that request instead of replaying.
      const run = confirmed(result, request);
      clear();
      return run;
    }, submission.method === "case.qualify" ? "已提交无需模型资格验证；资格以报告结果为准，尚未冻结。"
      : submission.method === "case.tryDraft" ? "已提交该版本的草稿试跑。" : undefined);
  }
  async function readback() {
    await execute(async () => {
      const request = original();
      if (!request) throw new Error("没有可读取的原运行请求。");
      if (!request.submission) throw new Error("原请求缺少真实提交身份，请人工核查原请求；本机记录保持不变。");
      const response = await readOriginalRequest(request);
      if (response.error?.code) { clear(); throw new StudioError(response.error.code, response.error.message, response.error.data, request); }
      const run = confirmed(response.result, request);
      clear();
      return run;
    });
  }
  return { submit, readback, pending, busy, error, errorCode, blocked: !loaded || busy || !!pending };
}

export function useRunSubmission(workspace: string, perform: Perform, onStarted: (run: Run) => void) {
  const submission = useRunRequestSubmission(workspace, perform, onStarted);
  return { ...submission, submit: (params: MethodParams<"run.start">) => submission.submit({ method: "run.start", params }) };
}

export function useCaseRunSubmission(workspace: string, perform: Perform, onStarted: (run: Run) => void) {
  const submission = useRunRequestSubmission(workspace, perform, onStarted);
  return { ...submission, submit: (method: CaseRunMethod, params: CaseRunParams) => submission.submit({ method, params }) };
}
