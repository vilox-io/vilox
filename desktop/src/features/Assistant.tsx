import { useEffect, useMemo, useRef, useState } from "react";
import { ChevronRight, Sparkles, X } from "lucide-react";
import { call } from "../bridge";
import {
  PAGES,
  type Page,
} from "../navigation";
import { deviceLabel } from "../device-state";
import type {
  AssistAlternative,
  AssistPlan,
  AssistResolvedCase,
  AssistResolvedDevice,
  FailureTriage,
  MethodParams,
  NetworkRule,
  Run,
  RunDetails,
} from "../generated/protocol";
import { useRunSubmission } from "../run-submission";
import { useStudio } from "../StudioContext";
import {
  Badge,
  Button,
  Dialog,
  Kbd,
  Skeleton,
  toast,
} from "../ui";
import { runCounts, runState } from "./LiveRun";
import { RunLauncher } from "./RunLauncher";
import "../styles/assistant.css";

type SegmentPhase = "planning" | "plan" | "running" | "result" | "triage" | "mock" | "search";

interface Segment {
  id: string;
  query: string;
  phase: SegmentPhase;
  plan?: AssistPlan;
  contextRunId?: string;
  removedCaseIds: string[];
  removedDeviceIds: string[];
  runId?: string;
  run?: Run;
  details?: RunDetails;
  triage?: FailureTriage;
  mockRule?: NetworkRule;
  savedRevision?: string;
  error?: string;
}

const actionLabels: Record<AssistPlan["action"], string> = {
  run: "运行",
  rerun: "重跑",
  capture: "抓包",
  mock: "Mock",
  triage: "分析",
  explore: "探索",
  search: "搜索",
};

const primaryLabels: Record<AssistPlan["action"], string> = {
  run: "运行",
  rerun: "运行",
  capture: "开始抓包",
  mock: "保存规则",
  triage: "查看原因",
  explore: "让 AI 探索",
  search: "",
};

const triageCategoryLabels: Record<FailureTriage["assessment"]["category"], string> = {
  app_defect: "应用问题",
  test_outdated: "用例过期",
  environment: "环境问题",
  infrastructure: "基础设施",
  unverified: "待确认",
};

function unique<T>(items: T[]) {
  return [...new Set(items)];
}

function coverageForDevices(devices: AssistResolvedDevice[]) {
  const targets = new Map<string, MethodParams<"run.start">["coverageTargets"][number]>();
  for (const device of devices) {
    const key = device.platform + ":" + device.kind;
    targets.set(key, { platform: device.platform, runtimeKind: device.kind });
  }
  return [...targets.values()];
}

function failedReason(details: RunDetails | undefined, attemptId: string) {
  const attempt = details?.attempts.find(item => item.attemptId === attemptId);
  if (!attempt) return "查看报告";
  return attempt.checks.find(check => check.status === "fail")?.message
    ?? attempt.authorFailures?.[0]?.message
    ?? attempt.verdict?.reasons[0]
    ?? "查看报告";
}

function failedAttempts(details: RunDetails | undefined) {
  if (!details) return [];
  const latest = new Map<string, RunDetails["attempts"][number]>();
  for (const attempt of details.attempts) {
    const previous = latest.get(attempt.cellId);
    if (!previous || attempt.index >= previous.index) latest.set(attempt.cellId, attempt);
  }
  return [...latest.values()].filter(attempt =>
    attempt.verdict?.headline === "fail" ||
    attempt.checks.some(check => check.status === "fail") ||
    Boolean(attempt.authorFailures?.length),
  );
}

function phaseTone(segment: Segment, latest?: Run): "ok" | "err" | "info" | "muted" {
  const state = latest?.sealedAt ? runState(latest).toLowerCase() : "";
  if (state === "pass" || state === "passed") return "ok";
  if (state === "fail" || state === "failed" || state === "flaky") return "err";
  if (segment.phase === "result") {
    const state = segment.details ? runState(segment.details.run).toLowerCase() : "";
    if (state === "pass" || state === "passed") return "ok";
    if (state === "fail" || state === "failed" || state === "flaky") return "err";
  }
  if (segment.phase === "running") return "info";
  if (segment.phase === "planning") return "info";
  return "muted";
}

function phaseLabel(segment: Segment, latest?: Run) {
  if (latest?.sealedAt) {
    const state = runState(latest).toLowerCase();
    if (state === "pass" || state === "passed") return "通过";
    if (state === "fail" || state === "failed" || state === "flaky") return "失败";
    if (state === "cancelled" || state === "canceled") return "已取消";
  }
  if (segment.phase === "planning") return "正在理解";
  if (segment.phase === "running") return "运行中";
  if (segment.phase === "result") {
    const state = segment.details ? runState(segment.details.run).toLowerCase() : "";
    if (state === "pass" || state === "passed") return "通过";
    if (state === "fail" || state === "failed" || state === "flaky") return "失败";
    return segment.details?.run.sealedAt ? "已结束" : "读取结果";
  }
  if (segment.phase === "triage") return "已分析";
  if (segment.phase === "mock") return segment.savedRevision ? "规则已保存" : "规则预览";
  if (segment.phase === "search") return "搜索结果";
  if (segment.phase === "plan") {
    if (segment.plan?.action === "capture") return "抓包计划";
    if (segment.plan?.action === "explore") return "探索计划";
    if (segment.plan?.action === "mock") return "Mock 规则";
    if (segment.plan?.action === "triage") return "失败分析";
    return "待运行";
  }
  return "待运行";
}

export function Assistant({
  overlay = false,
  onClose,
}: {
  overlay?: boolean;
  onClose?: () => void;
}) {
  const studio = useStudio();
  const {
    workspace,
    devices,
    versions,
    runs,
    online,
    runActivity,
    perform,
    openReport,
    setPage,
    setDialog,
    setExploreDevices,
    setSelectedDeviceId,
    setWorkbenchDefinition,
    setWorkbenchDevices,
  } = studio;
  const [input, setInput] = useState("");
  const [segments, setSegments] = useState<Segment[]>([]);
  const [activeId, setActiveId] = useState("");
  const [launcher, setLauncher] = useState<{ caseIds: string[]; deviceIds: string[] } | null>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const planCardRef = useRef<HTMLDivElement>(null);
  const pendingSegment = useRef("");
  const active = segments.find(segment => segment.id === activeId) ?? segments[0];

  function patchSegment(id: string, patch: Partial<Segment> | ((segment: Segment) => Partial<Segment>)) {
    setSegments(current => current.map(segment => segment.id === id
      ? { ...segment, ...(typeof patch === "function" ? patch(segment) : patch) }
      : segment));
  }

  const submission = useRunSubmission(workspace, perform, run => {
    const id = pendingSegment.current;
    pendingSegment.current = "";
    if (!id) return;
    patchSegment(id, {
      phase: "running",
      runId: run.runId,
      run,
      details: undefined,
      error: undefined,
    });
    setWorkbenchDefinition(run.definitionHash);
    setWorkbenchDevices(run.deviceIds);
  });

  const versionHashes = useMemo(() => {
    const latest = new Map<string, string>();
    for (const version of versions) {
      if (!version.draft) latest.set(version.caseId, version.definitionHash);
    }
    return latest;
  }, [versions]);

  const examples = useMemo(() => {
    const onlineDevices = devices.filter(device => device.presence?.status !== "absent");
    const latestFailed = runs
      .filter(run => run.workspaceId === workspace && run.sealedAt)
      .sort((left, right) => Date.parse(right.createdAt) - Date.parse(left.createdAt))
      .find(run => run.verdict?.headline === "fail");
    const android = onlineDevices.find(device => device.platform === "android");
    const harmonySimulator = onlineDevices.find(device =>
      device.platform === "harmony" && device.kind === "simulator");
    const iPhone = onlineDevices.find(device =>
      device.platform === "ios" && device.kind === "physical");
    const candidates = [
      harmonySimulator ? "在模拟器上跑鸿蒙" : "",
      android ? `在 ${deviceLabel(android)} 上探索一下登录流程` : "",
      iPhone ? "抓一下 iPhone 的包" : "",
      versions.length ? "跑一下搜索相关的用例，安卓和 iOS 都要" : "",
      latestFailed ? "重跑昨天失败的" : "",
      latestFailed ? "刚才那个为什么失败" : "",
      onlineDevices.length ? "跑一下最近改动的用例" : "",
    ].filter(Boolean);
    for (const fallback of [
      "在模拟器上跑鸿蒙",
      "抓一下 iPhone 的包",
      "跑一下搜索相关的用例",
      "刚才那个为什么失败",
    ]) {
      if (candidates.length >= 4) break;
      if (!candidates.includes(fallback)) candidates.push(fallback);
    }
    return unique(candidates).slice(0, 4);
  }, [devices, runs, versions.length, workspace]);

  useEffect(() => {
    if (!active || active.phase !== "plan") return;
    if (!active.plan || !["run", "rerun"].includes(active.plan.action)) return;
    planCardRef.current?.querySelector<HTMLButtonElement>("[data-assistant-primary]")?.focus();
  }, [active?.id, active?.phase, active?.plan?.action]);

  useEffect(() => {
    if (!active?.runId || !online) return;
    let mounted = true;
    void call("run.details", workspace, { runId: active.runId })
      .then(details => {
        if (!mounted) return;
        patchSegment(active.id, {
          details,
          run: details.run,
          phase: details.run.sealedAt ? "result" : "running",
        });
      })
      .catch(() => {
        if (!mounted) return;
        patchSegment(active.id, segment => segment.details ? {} : {
          error: "运行进度暂时无法读取；结果以运行快照为准。",
        });
      });
    return () => { mounted = false; };
  }, [
    active?.id,
    active?.runId,
    active?.run?.sealedAt,
    active?.run?.assignmentRevision,
    active?.runId ? runActivity[active.runId] : undefined,
    online,
    workspace,
  ]);

  function filteredCases(segment: Segment) {
    return (segment.plan?.resolved.cases ?? [])
      .filter(item => !segment.removedCaseIds.includes(item.caseId));
  }

  function filteredDevices(segment: Segment) {
    return (segment.plan?.resolved.devices ?? [])
      .filter(item => !segment.removedDeviceIds.includes(item.deviceId));
  }

  function definitionForCases(cases: AssistResolvedCase[]) {
    const hashes = unique(cases
      .map(item => item.definitionHash ?? versionHashes.get(item.caseId) ?? "")
      .filter(Boolean));
    return hashes.length === 1 ? hashes[0] : "";
  }

  function startRun(
    segment: Segment,
    options?: {
      cases?: AssistResolvedCase[];
      devices?: AssistResolvedDevice[];
      definitionHash?: string;
      coverageTargets?: MethodParams<"run.start">["coverageTargets"];
      deviceIds?: string[];
      sourceRunId?: string;
    },
  ) {
    if (submission.busy) return;
    const cases = options?.cases ?? filteredCases(segment);
    const selectedDevices = options?.devices ?? filteredDevices(segment);
    const definitionHash = options?.definitionHash ?? definitionForCases(cases);
    const deviceIds = options?.deviceIds ?? selectedDevices.map(device => device.deviceId);
    const coverageTargets = options?.coverageTargets ?? coverageForDevices(selectedDevices);
    if (!cases.length) {
      patchSegment(segment.id, { error: "先保留至少一个用例。" });
      return;
    }
    if (!deviceIds.length) {
      patchSegment(segment.id, { error: "先保留至少一台设备。" });
      return;
    }
    if (!definitionHash) {
      patchSegment(segment.id, { error: "所选用例来自不同版本，请分批运行。" });
      return;
    }
    if (!coverageTargets.length) {
      patchSegment(segment.id, { error: "所选设备缺少平台信息。" });
      return;
    }
    pendingSegment.current = segment.id;
    void submission.submit({
      definitionHash,
      coverageTargets,
      deviceIds,
      kind: "regression",
      ...(options?.sourceRunId ? { sourceRunId: options.sourceRunId } : {}),
    });
  }

  async function planRequest(text: string) {
    if (!online || !workspace) {
      toast("引擎连接后可用", "info");
      return;
    }
    const query = text.trim();
    if (!query) return;
    const contextRunId = active?.runId ?? active?.run?.runId;
    const segment: Segment = {
      id: crypto.randomUUID(),
      query,
      phase: "planning",
      contextRunId,
      removedCaseIds: [],
      removedDeviceIds: [],
    };
    setInput("");
    setSegments(current => [segment, ...current].slice(0, 5));
    setActiveId(segment.id);
    const params: MethodParams<"assist.plan"> = { text: query };
    if (contextRunId) params.context = { runId: contextRunId };
    try {
      const plan = await call("assist.plan", workspace, params);
      const mockRule = plan.action === "mock" ? networkRuleForPlan(plan) : undefined;
      patchSegment(segment.id, {
        plan,
        mockRule,
        phase: plan.action === "search" ? "search" : "plan",
        error: undefined,
      });
    } catch (error) {
      patchSegment(segment.id, {
        phase: "plan",
        error: error instanceof Error ? error.message : "没有理解这条指令。",
      });
    }
  }

  function networkRuleForPlan(plan: AssistPlan): NetworkRule {
    const mock = plan.intent.mock;
    const body = mock?.body ?? "";
    let contentType = "text/plain";
    try {
      if (body) JSON.parse(body);
      if (body) contentType = "application/json";
    } catch {
      contentType = "text/plain";
    }
    return {
      id: "assist-" + crypto.randomUUID(),
      ...(mock?.host ? { host: mock.host } : {}),
      ...(mock?.path ? { path: mock.path } : {}),
      action: "mock",
      status: 200,
      headers: { "content-type": [contentType] },
      body,
    };
  }

  async function executePlan(segment: Segment) {
    const plan = segment.plan;
    if (!plan) return;
    if (!online || !workspace) {
      toast("引擎连接后可用", "info");
      return;
    }
    if (plan.action === "run" || plan.action === "rerun") {
      startRun(segment, plan.action === "rerun" && plan.runId ? { sourceRunId: plan.runId } : undefined);
      return;
    }
    if (plan.action === "capture") {
      const selectedDevices = filteredDevices(segment);
      const opened = await perform(async () => {
        if (!selectedDevices.length) {
          await call("network.open", workspace, {});
        } else {
          for (const device of selectedDevices) {
            await call("network.open", workspace, { deviceId: device.deviceId });
          }
        }
        return true;
      }, "已开始抓包");
      if (opened) {
        setPage("network");
        closeOverlay();
      }
      return;
    }
    if (plan.action === "triage") {
      const runId = plan.runId ?? segment.contextRunId;
      if (!runId) {
        patchSegment(segment.id, { error: "没有可分析的运行。" });
        return;
      }
      const reading = await perform(async () => {
        const details = segment.details?.run.runId === runId
          ? segment.details
          : await call("run.details", workspace, { runId });
        const failed = failedAttempts(details)[0];
        if (!failed) throw new Error("这次运行没有失败的用例。");
        const triage = await call("run.triage", workspace, {
          runId,
          attemptId: failed.attemptId,
        });
        return { details, triage };
      });
      if (reading) {
        patchSegment(segment.id, {
          phase: "triage",
          details: reading.details,
          triage: reading.triage,
          error: undefined,
        });
      }
      return;
    }
    if (plan.action === "mock") {
      const rule = segment.mockRule ?? networkRuleForPlan(plan);
      const saved = await perform(
        () => call("network.rules.save", workspace, { rules: [rule] }),
        "规则已保存，尚未应用到抓包。",
      );
      if (saved) {
        patchSegment(segment.id, {
          phase: "mock",
          mockRule: rule,
          savedRevision: saved.revision,
          error: undefined,
        });
      }
      return;
    }
    if (plan.action === "explore") {
      const selectedDevices = filteredDevices(segment);
      setExploreDevices(selectedDevices.map(device => device.deviceId));
      setDialog("explore");
      closeOverlay();
      return;
    }
  }

  function closeOverlay() {
    if (overlay) onClose?.();
  }

  function openAlternative(alternative: AssistAlternative) {
    if (alternative.kind === "case") {
      setPage("cases");
    } else if (alternative.kind === "device") {
      setSelectedDeviceId(alternative.id);
      setPage("devices");
    } else {
      const page = PAGES.find(item => item.id === alternative.id)?.id;
      if (!page) {
        toast("这个结果暂时不能打开。", "info");
        return;
      }
      setPage(page as Page);
    }
    closeOverlay();
  }

  function rerunFailed(segment: Segment) {
    const details = segment.details;
    if (!details) return;
    const failed = failedAttempts(details);
    const deviceIds = unique(failed.map(attempt => attempt.deviceId));
    startRun(segment, {
      deviceIds: deviceIds.length ? deviceIds : details.run.deviceIds,
      coverageTargets: details.run.coverageTargets,
      definitionHash: details.run.definitionHash,
      sourceRunId: details.run.runId,
    });
  }

  function renderPlan(segment: Segment) {
    const plan = segment.plan!;
    const cases = filteredCases(segment);
    const selectedDevices = filteredDevices(segment);
    const isRun = plan.action === "run" || plan.action === "rerun";
    const showCases = isRun || plan.action === "explore";
    const showDevices = plan.action !== "search" && plan.action !== "triage" && plan.action !== "mock";
    return (
      <section className="assistant-plan" aria-label="执行计划" ref={isRun ? planCardRef : undefined}>
        <div className="assistant-plan-head">
          <div className="assistant-plan-summary">
            <strong>{plan.summary}</strong>
            <small>{plan.action === "rerun" ? "沿用上次运行的失败项" : "确认后执行；可以在上方继续输入。"}</small>
          </div>
          <Badge tone="muted">{actionLabels[plan.action]}</Badge>
        </div>

        {(showCases || showDevices) && (
          <div className="assistant-tags">
            {showCases && cases.length > 0 && (
              <div className="assistant-tag-row">
                <span className="assistant-tag-label">用例</span>
                <div className="assistant-tag-list">
                  {cases.map(item => (
                    <span className="assistant-tag" key={item.caseId}>
                      <span title={item.title}>{item.title}</span>
                      <button
                        type="button"
                        aria-label={`移除用例 ${item.title}`}
                        onClick={() => patchSegment(segment.id, current => ({
                          removedCaseIds: [...current.removedCaseIds, item.caseId],
                        }))}
                      >
                        <X size={12} strokeWidth={1.75} />
                      </button>
                    </span>
                  ))}
                </div>
              </div>
            )}
            {showDevices && selectedDevices.length > 0 && (
              <div className="assistant-tag-row">
                <span className="assistant-tag-label">设备</span>
                <div className="assistant-tag-list">
                  {selectedDevices.map(item => (
                    <span className="assistant-tag" key={item.deviceId}>
                      <span title={item.label}>{item.label}</span>
                      <button
                        type="button"
                        aria-label={`移除设备 ${item.label}`}
                        onClick={() => patchSegment(segment.id, current => ({
                          removedDeviceIds: [...current.removedDeviceIds, item.deviceId],
                        }))}
                      >
                        <X size={12} strokeWidth={1.75} />
                      </button>
                    </span>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}

        {plan.action === "mock" && (
          <div className="assistant-rules" aria-label="Mock 规则预览">
            {[segment.mockRule ?? networkRuleForPlan(plan)].map(rule => (
              <div className="assistant-rule" key={rule.id}>
                <Badge tone="info">{rule.action}</Badge>
                <code title={rule.host ?? rule.url ?? "*"}>{rule.host ?? rule.url ?? "*"}</code>
                <code title={rule.path ?? "/"}>{rule.path ?? "/"}</code>
                <span>{rule.status ?? "—"}</span>
              </div>
            ))}
            <div className="assistant-rule">
              <span />
              <code title={segment.mockRule?.body}>{segment.mockRule?.body || "空响应"}</code>
              <span />
              <span />
            </div>
          </div>
        )}

        {segment.error && <p className="assistant-error" role="alert">{segment.error}</p>}
        {submission.error && isRun && <p className="assistant-error" role="alert">{submission.error}</p>}

        <div className="assistant-actions">
          {plan.action !== "search" && (
            <Button
              variant="primary"
              data-assistant-primary
              disabled={submission.busy || segment.phase === "planning"}
              onClick={() => void executePlan(segment)}
            >
              {submission.busy ? "…" : primaryLabels[plan.action]}
            </Button>
          )}
          {isRun && (
            <Button
              variant="secondary"
              onClick={() => setLauncher({
                caseIds: cases.map(item => item.caseId),
                deviceIds: selectedDevices.map(item => item.deviceId),
              })}
            >
              修改
            </Button>
          )}
          {plan.action === "capture" && (
            <span className="assistant-actions-note">打开抓包后跳到抓包页。</span>
          )}
          {plan.action === "mock" && (
            <span className="assistant-actions-note">先预览规则；保存后需在抓包页应用。</span>
          )}
        </div>
      </section>
    );
  }

  function renderSearch(segment: Segment) {
    const plan = segment.plan!;
    return (
      <section className="assistant-plan" aria-label="搜索结果">
        <div className="assistant-plan-head">
          <div className="assistant-plan-summary">
            <strong>{plan.summary}</strong>
            <small>没有执行动作；选择一个结果继续。</small>
          </div>
          <Badge tone="muted">搜索</Badge>
        </div>
        {plan.alternatives?.length ? (
          <div className="assistant-alternatives">
            {plan.alternatives.map(item => (
              <button
                type="button"
                className="assistant-alternative"
                key={item.kind + ":" + item.id}
                onClick={() => openAlternative(item)}
              >
                <span className="assistant-alternative-kind">
                  {item.kind === "case" ? "用例" : item.kind === "device" ? "设备" : "页面"}
                </span>
                <span className="assistant-alternative-title">{item.label}</span>
                <ChevronRight size={16} strokeWidth={1.75} />
              </button>
            ))}
          </div>
        ) : (
          <p className="assistant-actions-note">没有找到匹配的用例、设备或页面。</p>
        )}
      </section>
    );
  }

  function renderRunning(segment: Segment) {
    const current = segment.details?.run
      ?? studio.runs.find(run => run.runId === segment.runId)
      ?? segment.run;
    const details = segment.details;
    const counts = runCounts(details?.matrix, details?.attempts ?? []);
    const total = current?.assignments.length || details?.matrix.filter(cell => cell.applicable).length || 0;
    const completed = current?.assignments.filter(cell =>
      cell.state === "finished" || cell.state === "not_run").length ?? 0;
    const progress = total ? Math.round((completed / total) * 100) : 0;
    const runningAttempt = details?.attempts.find(attempt =>
      attempt.lifecycle === "running" && !attempt.sealedAt);
    const runningCell = runningAttempt
      ? details?.matrix.find(cell => cell.cellId === runningAttempt.cellId)
      : undefined;
    const startedCell = current?.assignments.find(cell => cell.state === "started");
    const startedCase = startedCell
      ? details?.matrix.find(cell => cell.cellId === startedCell.cellId)
      : undefined;
    const currentTitle = runningCell?.title ?? startedCase?.title ?? "正在准备设备";
    return (
      <section className="assistant-plan" aria-label="运行进度">
        <div className="assistant-progress">
          <div className="assistant-progress-head">
            <strong>{segment.plan?.summary ?? segment.query}</strong>
            <div className="assistant-progress-meta">
              <span className="is-ok">通过 {counts.passed}</span>
              <span className="is-err">失败 {counts.failed}</span>
              <span>{total ? `${completed} / ${total} · ` : ""}{progress}%</span>
            </div>
          </div>
          <div
            className="assistant-progress-track"
            role="progressbar"
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={progress}
          >
            <span style={{ width: `${progress}%` }} />
          </div>
          <div className="assistant-current">
            <span className="assistant-status-dot" aria-hidden="true" />
            <span className="assistant-current-label">当前用例</span>
            <span>{currentTitle}</span>
          </div>
        </div>
        {segment.error && <p className="assistant-error" role="alert">{segment.error}</p>}
      </section>
    );
  }

  function renderResult(segment: Segment) {
    const details = segment.details;
    const current = details?.run ?? segment.run;
    const failures = failedAttempts(details);
    const counts = runCounts(details?.matrix, details?.attempts ?? []);
    return (
      <section className="assistant-plan" aria-label="运行结果">
        <div className="assistant-plan-head">
          <div className="assistant-plan-summary">
            <strong>{segment.plan?.summary ?? segment.query}</strong>
            <small>
              {counts.passed} 个通过 · {counts.failed} 个失败
              {failures.length ? "" : " · 没有失败项"}
            </small>
          </div>
          <Badge tone={failures.length ? "err" : "ok"}>
            {failures.length ? "失败" : "通过"}
          </Badge>
        </div>
        {failures.length > 0 && (
          <div className="assistant-failures">
            {failures.map(attempt => (
              <div className="assistant-failure" key={attempt.attemptId}>
                <div className="assistant-failure-copy">
                  <strong>
                    {details?.matrix.find(cell => cell.cellId === attempt.cellId)?.title ?? attempt.testId}
                  </strong>
                  <small title={failedReason(details, attempt.attemptId)}>
                    {failedReason(details, attempt.attemptId)}
                  </small>
                </div>
                <span className="assistant-failure-device">
                  {deviceLabel(devices.find(device => device.deviceId === attempt.deviceId), attempt.deviceId)}
                </span>
              </div>
            ))}
          </div>
        )}
        {segment.error && <p className="assistant-error" role="alert">{segment.error}</p>}
        {submission.error && <p className="assistant-error" role="alert">{submission.error}</p>}
        <div className="assistant-actions">
          {current && failures.length > 0 ? (
            <>
              <Button
                variant="primary"
                disabled={submission.busy}
                onClick={() => rerunFailed(segment)}
              >
                {submission.busy ? "…" : "重跑失败的"}
              </Button>
              <Button variant="secondary" onClick={() => {
                void openReport(current.runId);
                closeOverlay();
              }}>
                查看报告
              </Button>
            </>
          ) : current ? (
            <Button variant="primary" onClick={() => {
              void openReport(current.runId);
              closeOverlay();
            }}>
              查看报告
            </Button>
          ) : null}
        </div>
      </section>
    );
  }

  function renderTriage(segment: Segment) {
    const triage = segment.triage;
    if (!triage) return null;
    return (
      <section className="assistant-plan" aria-label="失败分析">
        <div className="assistant-plan-head">
          <div className="assistant-plan-summary">
            <strong>{triage.assessment.summary}</strong>
            <small>{triageCategoryLabels[triage.assessment.category]} · 查看报告获取证据</small>
          </div>
          <Badge tone="warn">分析</Badge>
        </div>
        <div className="assistant-triage">
          <p>{triage.assessment.evidenceRefs.length} 条证据引用</p>
          <small>分析不会修改用例或运行结论。</small>
        </div>
        <div className="assistant-actions">
          <Button variant="secondary" onClick={() => {
            void openReport(triage.runId);
            closeOverlay();
          }}>
            查看报告
          </Button>
        </div>
      </section>
    );
  }

  function renderCard(segment: Segment) {
    if (segment.phase === "planning") {
      return (
        <section className="assistant-plan" aria-label="正在理解指令">
          <Skeleton lines={2} />
        </section>
      );
    }
    if (segment.phase === "running") return renderRunning(segment);
    if (segment.phase === "result") return renderResult(segment);
    if (segment.phase === "triage") return renderTriage(segment);
    if (segment.phase === "search") return renderSearch(segment);
    if (segment.phase === "mock" && segment.plan) {
      return (
        <section className="assistant-plan" aria-label="Mock 规则已保存">
          <div className="assistant-plan-head">
            <div className="assistant-plan-summary">
              <strong>{segment.plan.summary}</strong>
              <small>{segment.savedRevision ? `规则版本 ${segment.savedRevision} 已保存` : "规则已保存"}</small>
            </div>
            <Badge tone="ok">已保存</Badge>
          </div>
          {segment.mockRule && (
            <div className="assistant-rules">
              <div className="assistant-rule">
                <Badge tone="info">{segment.mockRule.action}</Badge>
                <code>{segment.mockRule.host ?? "*"}</code>
                <code>{segment.mockRule.path ?? "/"}</code>
                <span>{segment.mockRule.status ?? "—"}</span>
              </div>
            </div>
          )}
          <div className="assistant-actions">
            <Button variant="secondary" onClick={() => {
              setPage("network");
              closeOverlay();
            }}>
              打开抓包
            </Button>
          </div>
        </section>
      );
    }
    if (!segment.plan) {
      return segment.error ? (
        <section className="assistant-plan" aria-label="指令失败">
          <p className="assistant-error" role="alert">{segment.error}</p>
        </section>
      ) : null;
    }
    if (segment.plan.action === "search") return renderSearch(segment);
    return renderPlan(segment);
  }

  const content = (
    <div className={overlay ? "assistant assistant-overlay-body" : "assistant"}>
      <label className="assistant-input">
        <Sparkles size={16} strokeWidth={1.75} aria-hidden="true" />
        <input
          ref={inputRef}
          autoFocus={overlay}
          value={input}
          placeholder="想做什么？例如：在模拟器上跑鸿蒙"
          aria-label="指令"
          onChange={event => setInput(event.target.value)}
          onKeyDown={event => {
            if (event.key !== "Enter" || event.nativeEvent.isComposing) return;
            event.preventDefault();
            void planRequest(input);
          }}
        />
        {active?.phase === "planning" ? (
          <span className="assistant-input-status">正在理解…</span>
        ) : overlay ? (
          <Kbd>Esc</Kbd>
        ) : null}
      </label>

      <div className="assistant-examples" aria-label="示例指令">
        {examples.map(example => (
          <button
            type="button"
            className="assistant-example"
            key={example}
            onClick={() => {
              setInput(example);
              inputRef.current?.focus();
            }}
          >
            {example}
          </button>
        ))}
      </div>

      {active && renderCard(active)}

      {segments.length > 1 && (
        <div className="assistant-history" aria-label="最近的指令">
          <div className="assistant-history-head">
            <span>最近</span>
            <span>保留 5 段</span>
          </div>
          {segments.filter(segment => segment.id !== active?.id).slice(0, 4).map(segment => {
            const latest = runs.find(run => run.runId === segment.runId);
            return (
              <button
                type="button"
                className="assistant-history-row"
                key={segment.id}
                onClick={() => setActiveId(segment.id)}
              >
                <span className={"assistant-history-dot is-" + phaseTone(segment, latest)} />
                <span title={segment.query}>{segment.query}</span>
                <span>{phaseLabel(segment, latest)}</span>
              </button>
            );
          })}
        </div>
      )}
    </div>
  );

  return (
    <>
      {overlay ? (
        <Dialog open onClose={() => onClose?.()} title="指令">
          {content}
        </Dialog>
      ) : content}
      <RunLauncher
        open={Boolean(launcher)}
        onClose={() => setLauncher(null)}
        caseIds={launcher?.caseIds}
        deviceIds={launcher?.deviceIds}
      />
    </>
  );
}
