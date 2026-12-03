import { useEffect, useRef, useState } from "react";
import { ChevronRight, Play, SlidersHorizontal, Square } from "lucide-react";
import { call, StudioError } from "../bridge";
import type { Attempt, CaseResult, Device, MethodParams, Run, RunDetails, RunAssignmentChange, RunCoverageTarget, NetworkSession } from "../generated/protocol";
import type { Perform } from "../types";
import { Badge, Button, Drawer, Menu, Skeleton, StatusDot } from "../ui";
import { RunTrace } from "./RunTrace";
import { GoalTrace } from "./GoalTrace";
import { deviceLabel, deviceState } from "../device-state";
import "../styles/runs.css";
import { AttemptReproActions } from "./settings/AttemptReproActions";

export function coverageTargetLabel(target: RunCoverageTarget) {
  return { android: "Android", ios: "iOS", harmony: "HarmonyOS" }[target.platform] + " · " +
    (target.runtimeKind === "physical" ? "真机" : "模拟器") + (target.requiredDeviceId ? " · 指定设备 " + target.requiredDeviceId : "");
}

export function runWaitingForDevices(run: Run) {
  return !run.sealedAt && run.assignments.some(cell => cell.state === "pending" && !cell.deviceId);
}

export function runNeedsPreparation(run: Run) {
  return runWaitingForDevices(run) && !run.assignments.some(cell => cell.state === "started");
}

function coverageTargetKey(target: RunCoverageTarget) {
  return JSON.stringify([target.platform, target.runtimeKind, target.requiredDeviceId ?? null]);
}

function matchesCoverage(device: Device, target: RunCoverageTarget) {
  return device.platform === target.platform && device.kind === target.runtimeKind &&
    (!target.requiredDeviceId || target.requiredDeviceId === device.deviceId);
}

export function runState(run: Run) {
  return run.sealedAt ? run.verdict?.headline ?? run.lifecycle : run.lifecycle;
}

const runStates: Record<string, { label: string; tone: "ok" | "warn" | "err" | "info" | "muted" }> = {
  pass: { label: "通过", tone: "ok" },
  passed: { label: "通过", tone: "ok" },
  settled_ok: { label: "通过", tone: "ok" },
  fail: { label: "失败", tone: "err" },
  failed: { label: "失败", tone: "err" },
  author_error: { label: "失败", tone: "err" },
  flaky: { label: "失败", tone: "err" },
  cancelled: { label: "已取消", tone: "muted" },
  running: { label: "运行中", tone: "info" },
  stopping: { label: "运行中", tone: "info" },
  queued: { label: "排队中", tone: "muted" },
  pending: { label: "排队中", tone: "muted" },
  waiting_device: { label: "需要准备", tone: "warn" },
  not_run: { label: "跳过", tone: "muted" },
  skip: { label: "跳过", tone: "muted" },
  unverified: { label: "需要准备", tone: "warn" },
  completed: { label: "已结束", tone: "muted" },
  finished: { label: "已结束", tone: "muted" },
};

export function runStateLabel(state: string) {
  return runStates[state.toLowerCase()]?.label ?? "需要准备";
}

export function runStateTone(state: string) {
  return runStates[state.toLowerCase()]?.tone ?? "muted";
}

export function RunStatusBadge({ state, children }: { state: string; children?: React.ReactNode }) {
  return <StatusDot tone={runStateTone(state)} label={typeof children === "string" ? children : runStateLabel(state)} />;
}

export function runCounts(matrix: CaseResult[] | undefined, attempts: Attempt[]) {
  const cells = new Map<string, { applicable: boolean; state: string }>();
  for (const row of matrix ?? []) {
    if (!cells.has(row.cellId))
      cells.set(row.cellId, { applicable: row.applicable, state: row.verdict.headline });
  }
  for (const attempt of attempts) {
    if (!cells.has(attempt.cellId))
      cells.set(attempt.cellId, { applicable: true, state: attempt.verdict?.headline ?? attempt.lifecycle });
  }
  const values = [...cells.values()];
  return {
    passed: values.filter(cell => cell.applicable && ["pass", "passed"].includes(cell.state)).length,
    failed: values.filter(cell => cell.applicable && ["fail", "failed", "cancelled"].includes(cell.state)).length,
    skipped: values.filter(cell => !cell.applicable || cell.state === "skip").length,
  };
}

export function runKindLabel(kind: Run["kind"]) {
  return kind === "regression"
    ? "回归运行"
    : kind === "exploration"
      ? "自然语言探索"
      : kind === "draft"
        ? "草稿试跑"
        : "复跑验证";
}

export function runDurationLabel(run: Run) {
  const started = Date.parse(run.createdAt);
  const ended = run.sealedAt ? Date.parse(run.sealedAt) : Date.now();
  if (!Number.isFinite(started) || !Number.isFinite(ended)) return "—";
  const seconds = Math.max(0, Math.round((ended - started) / 1000));
  if (seconds < 60) return `${seconds} 秒`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes} 分 ${seconds % 60} 秒`;
  const hours = Math.floor(minutes / 60);
  return `${hours} 时 ${minutes % 60} 分`;
}

export function RunSummaryCard({
  run,
  devices,
  matrix,
  attempts,
  actions,
  children,
}: {
  run: Run;
  devices?: Device[];
  matrix?: CaseResult[];
  attempts: Attempt[];
  actions?: React.ReactNode;
  children?: React.ReactNode;
}) {
  const state = runState(run);
  const counts = runCounts(matrix, attempts);
  return <section className="run-summary" aria-label="运行摘要">
    <div className="run-summary-main">
      <div className="run-summary-heading">
        <RunStatusBadge state={state}>{runNeedsPreparation(run) ? "排队中" : undefined}</RunStatusBadge>
        <div>
          <h2>{runKindLabel(run.kind)}</h2>
          <p>{runNeedsPreparation(run) ? "排队中" : runDurationLabel(run)}</p>
        </div>
      </div>
      <dl className="run-metrics">
        <div className="run-metric is-ok"><dt>通过</dt><dd>{counts.passed}</dd></div>
        <div className="run-metric is-err"><dt>失败</dt><dd>{counts.failed}</dd></div>
        <div className="run-metric"><dt>跳过</dt><dd>{counts.skipped}</dd></div>
      </dl>
      <div className="run-devices">
        <span>设备</span>
        <div className="run-device-list">
          {run.deviceIds.length
            ? run.deviceIds.map(id => <span className="run-device-name" key={id}>{deviceLabel(devices?.find(device => device.deviceId === id), id)}</span>)
            : <span>未分配设备</span>}
        </div>
      </div>
    </div>
    {(actions || children) && <div className="run-summary-aside">
      {actions && <div className="runs-toolbar">{actions}</div>}
      {children}
    </div>}
  </section>;
}

export function RunQueueSummary({ run, devices, compact = false }: { run: Run; devices: Device[]; compact?: boolean }) {
  const counts = {
    waiting: run.assignments.filter(cell => cell.state === "pending" && !cell.deviceId).length,
    queued: run.assignments.filter(cell => cell.state === "pending" && !!cell.deviceId).length,
    started: run.assignments.filter(cell => cell.state === "started").length,
    finished: run.assignments.filter(cell => cell.state === "finished").length,
    notRun: run.assignments.filter(cell => cell.state === "not_run").length,
  };
  if (compact) return <div className="run-queue">
    <span>{run.assignments.length} 个单元</span>
    <small>待分配 {counts.waiting} · 排队 {counts.queued} · 执行中 {counts.started} · 已结束 {counts.finished} · 未运行 {counts.notRun}</small>
  </div>;
  return <section className="run-queue" aria-label="运行队列与设备分配">
    <h3>运行队列</h3>
    <p>{run.coverageTargets.map(coverageTargetLabel).join(" / ")}</p>
    {runWaitingForDevices(run) && <p role="status"><Badge tone="warn">需要准备</Badge> 已结束的用例保持原结果。</p>}
    <dl className="run-queue-stats">
      {[["待分配", counts.waiting], ["已排队", counts.queued], ["执行中", counts.started], ["已结束", counts.finished], ["未运行", counts.notRun]].map(([label, count]) => <div key={label}><dt>{label}</dt><dd>{count}</dd></div>)}
    </dl>
    <details>
      <summary>{run.deviceIds.length} 台设备 · 查看分配明细</summary>
      <ul>{run.deviceIds.map(id => {
        const cells = run.assignments.filter(cell => cell.deviceId === id);
        return <li key={id}>{deviceLabel(devices.find(device => device.deviceId === id), id)}：
          {cells.length} 个单元，待执行 {cells.filter(cell => cell.state === "pending").length}，
          执行中 {cells.filter(cell => cell.state === "started").length}，已结束 {cells.filter(cell => cell.state === "finished").length}
        </li>;
      })}</ul>
      <small>设备分配版本 {run.assignmentRevision}</small>
    </details>
  </section>;
}

export function RunCoverageMatrix({ run, matrix, attempts, devices, selectAttempt }: {
  run: Run; matrix: RunDetails["matrix"]; attempts: Attempt[]; devices: Device[]; selectAttempt?: (attempt: Attempt) => void;
}) {
  const applicable = matrix.filter(cell => cell.applicable).length;
  return <section className="run-coverage" aria-label="平台覆盖矩阵">
    <h3>用例 × 平台</h3>
    <p className="muted">{applicable} 个必测单元 · {matrix.length - applicable} 个不适用单元</p>
    <div className="run-table-scroll"><table className="run-data-table">
      <thead><tr><th scope="col">用例</th>{run.coverageTargets.map(target => <th scope="col" key={coverageTargetKey(target)}>{coverageTargetLabel(target)}</th>)}</tr></thead>
      <tbody>{[...new Set(matrix.map(cell => cell.testId))].map(testId => <tr key={testId}>
        <th scope="row">{matrix.find(cell => cell.testId === testId)?.title}</th>
        {run.coverageTargets.map(target => {
          const cell = matrix.find(row => row.testId === testId && row.platform === target.platform && row.runtimeKind === target.runtimeKind && row.requiredDeviceId === target.requiredDeviceId);
          if (!cell) return <td key={coverageTargetKey(target)}><Badge tone="warn">未读取</Badge></td>;
          const assignment = run.assignments.find(row => row.cellId === cell.cellId);
          const cellAttempts = attempts.filter(attempt => attempt.cellId === cell.cellId).sort((a, b) => a.index - b.index);
          const attempt = cellAttempts.at(-1);
          const deviceId = assignment ? assignment.deviceId : cell.deviceId;
          const pending = !run.sealedAt && assignment?.state === "pending";
          const state = !cell.applicable ? "skip" : pending ? deviceId ? "queued" : "waiting_device" :
            attempt && !attempt.sealedAt ? attempt.lifecycle : assignment?.state === "started" ? "running" : assignment?.state === "not_run" ? "not_run" : cell.verdict.headline;
          return <td key={cell.cellId} data-cell-id={cell.cellId}>
            <Badge tone={runStateTone(state)}>{!cell.applicable ? "不适用" : runStateLabel(state)}</Badge>
            <small>{deviceId ? deviceLabel(devices.find(device => device.deviceId === deviceId), deviceId) : "尚未分配设备"}</small>
            {attempt && selectAttempt && <button type="button" className="run-text-button" onClick={() => selectAttempt(attempt)}>查看尝试 {attempt.index + 1}</button>}
            <details><summary>单元与尝试</summary><small className="mono">{cell.cellId}</small>
              <small>分配版本 {assignment?.assignmentRevision ?? "—"} · {cellAttempts.length} 次尝试</small>
              {assignment?.reason && <small>{assignment.reason}</small>}
              {cellAttempts.map(item => <small key={item.attemptId}>{item.attemptId} · {runStateLabel(item.lifecycle)}</small>)}
            </details>
          </td>;
        })}
      </tr>)}</tbody>
    </table></div>
  </section>;
}

function useAssignmentSubmission(workspace: string, perform: Perform, updated: (run: Run) => void, refresh: () => void) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const inFlight = useRef(false), visit = useRef(0);
  useEffect(() => () => { visit.current++; }, []);
  async function execute(action: () => Promise<Run>, message?: string) {
    if (inFlight.current) return;
    const currentVisit = visit.current;
    inFlight.current = true; setBusy(true); setError("");
    try {
      const result = await perform(async () => {
        try { return await action(); }
        catch (cause) {
          if (currentVisit === visit.current) {
            const message = cause instanceof StudioError && cause.code === "NETWORK_TEST_SESSION_REQUIRED"
              ? "这批用例需要抓包或 Mock。先为这台设备准备本次运行的抓包，再继续。"
              : cause instanceof StudioError && cause.code === "RUN_ASSIGNMENT_NETWORK_IN_USE"
                ? "这台设备的抓包还在使用或收尾。完成后可以继续。"
                : cause instanceof Error ? cause.message : "分配结果未确认。";
            setError(message);
          }
          if (currentVisit === visit.current) refresh();
          throw cause;
        }
      }, message);
      if (currentVisit === visit.current && result) updated(result);
    } finally {
      inFlight.current = false;
      if (currentVisit === visit.current) setBusy(false);
    }
  }
  async function submit(params: MethodParams<"run.assign">) {
    await execute(() => call("run.assign", workspace, params), "分配已保存；执行进度以运行快照为准。");
  }
  return { submit, busy, error, blocked: busy };
}

function RunResumeControl({ run, matrix, attempts, devices, workspace, online, perform, updated, refresh }: {
  run: Run; matrix: RunDetails["matrix"]; attempts: Attempt[]; devices: Device[]; workspace: string;
  online: boolean; perform: Perform; updated: (run: Run) => void; refresh: () => void;
}) {
  const [resumeDeviceId, setResumeDeviceId] = useState("");
  const submission = useAssignmentSubmission(workspace, perform, updated, refresh);
  const editable = (cellId: string) => {
    const assignment = run.assignments.find(item => item.cellId === cellId);
    return assignment?.state === "pending" && assignment.attemptIds.length === 0 && !attempts.some(item => item.cellId === cellId);
  };
  const locked = !online || !!run.sealedAt || run.cancelRequested || run.kind === "exploration" || submission.blocked;
  const waiting = matrix.filter(cell => {
    const assignment = run.assignments.find(item => item.cellId === cell.cellId);
    return cell.applicable && editable(cell.cellId) && assignment && !assignment.deviceId;
  });
  const assignedDevice = new Map(run.assignments.map(cell => [cell.cellId, cell.deviceId]));
  const originalIds = new Set(waiting.map(cell => assignedDevice.get(cell.cellId)).filter(Boolean));
  const resumeCandidates = devices.filter(device => !device.holdId && !device.activeInputId &&
    device.control?.status === "connected" && device.readiness.program?.status === "ready" &&
    waiting.some(cell => matchesCoverage(device, cell)));
  const originalCandidates = resumeCandidates.filter(device => originalIds.size ? originalIds.has(device.deviceId) : run.deviceIds.includes(device.deviceId));
  const resumeDevice = resumeCandidates.find(device => device.deviceId === resumeDeviceId) ??
    (!resumeDeviceId && originalCandidates.length === 1 ? originalCandidates[0] : undefined);
  const resumeCells = resumeDevice ? waiting.filter(cell => {
    const original = assignedDevice.get(cell.cellId);
    return matchesCoverage(resumeDevice, cell) && (!!resumeDeviceId || !original || original === resumeDevice.deviceId);
  }) : [];
  if (!waiting.length) return <span className="run-resume-note">当前没有待继续的单元。</span>;
  return <>
    <div className="run-resume">
      <label>继续使用<select value={resumeDevice?.deviceId ?? ""} disabled={locked} onChange={event => setResumeDeviceId(event.target.value)}>
        <option value="">{resumeCandidates.length ? "选择设备" : "等待设备接入"}</option>
        {resumeCandidates.map(device => <option key={device.deviceId} value={device.deviceId}>
          {deviceLabel(device)}{run.deviceIds.includes(device.deviceId) ? " · 原设备" : " · 换设备"}
        </option>)}
      </select></label>
      <Button variant="secondary" disabled={locked || !resumeDevice || !resumeCells.length}
        onClick={() => resumeDevice && void submission.submit({
          runId: run.runId, expectedAssignmentRevision: run.assignmentRevision,
          assignments: resumeCells.map(cell => ({ cellId: cell.cellId, deviceId: resumeDevice.deviceId })),
        })}>{resumeCells.length ? `继续 ${resumeCells.length} 项` : "继续剩余用例"}</Button>
    </div>
    <p className="run-resume-note">{waiting.length} 项尚未开始；优先使用原设备。</p>
    {submission.error && <p role="alert">{submission.error}</p>}
  </>;
}

function RunAssignmentEditor({ run, matrix, attempts, devices, workspace, online, perform, updated, refresh }: {
  run: Run; matrix: RunDetails["matrix"]; attempts: Attempt[]; devices: Device[]; workspace: string;
  online: boolean; perform: Perform; updated: (run: Run) => void; refresh: () => void;
}) {
  const [draft, setDraft] = useState<{ revision: number; changes: Record<string, string> }>();
  const [selected, setSelected] = useState<string[]>([]);
  const [target, setTarget] = useState("");
  const [batchDevice, setBatchDevice] = useState("");
  const submission = useAssignmentSubmission(workspace, perform, value => {
    setDraft(undefined); setSelected([]); updated(value);
  }, refresh);
  const cells = matrix.filter(cell => cell.applicable && (!target || coverageTargetKey(cell) === target));
  const editable = (cellId: string) => {
    const assignment = run.assignments.find(item => item.cellId === cellId);
    return assignment?.state === "pending" && assignment.attemptIds.length === 0 && !attempts.some(item => item.cellId === cellId);
  };
  const stale = !!draft && draft.revision !== run.assignmentRevision;
  const locked = !online || !!run.sealedAt || run.cancelRequested || run.kind === "exploration" || submission.blocked || stale;
  const selectedCells = cells.filter(cell => selected.includes(cell.cellId));
  const compatible = devices.filter(device => selectedCells.length > 0 && selectedCells.every(cell => matchesCoverage(device, cell)));
  const deviceOption = (device: Device) => `${deviceLabel(device)} · ${deviceState(device).label}${run.deviceIds.includes(device.deviceId) ? " · 已分配" : " · 分配"}`;
  function change(cellId: string, deviceId: string) {
    setDraft(previous => ({ revision: previous?.revision ?? run.assignmentRevision, changes: { ...previous?.changes, [cellId]: deviceId } }));
  }
  const changes: RunAssignmentChange[] = Object.entries(draft?.changes ?? {}).flatMap(([cellId, deviceId]) => {
    const current = run.assignments.find(cell => cell.cellId === cellId);
    return (current?.deviceId ?? "") === deviceId ? [] : [{ cellId, ...(deviceId ? { deviceId } : {}) }];
  });
  const invalid = changes.some(change => {
    const cell = matrix.find(item => item.cellId === change.cellId);
    const device = devices.find(item => item.deviceId === change.deviceId);
    return !editable(change.cellId) || !cell || (!!change.deviceId && (!device || !matchesCoverage(device, cell)));
  });
  return <section className="run-assignments" aria-label="分配设备">
    <h3>逐项分配</h3>
    {submission.error && <p role="alert">{submission.error}</p>}
    {stale && <p role="alert">分配已变化。请重新选择当前单元。</p>}
    {invalid && <p role="alert">单元状态或设备已变化，请重新选择。</p>}
    <p className="muted">按平台和设备类型匹配设备；已开始的用例保持原结果。</p>
    <div className="run-assignments-toolbar">
      <label>平台<select value={target} onChange={event => { setTarget(event.target.value); setSelected([]); setBatchDevice(""); }}>
        <option value="">全部平台</option>{run.coverageTargets.map(item => <option key={coverageTargetKey(item)} value={coverageTargetKey(item)}>{coverageTargetLabel(item)}</option>)}
      </select></label>
      <label>批量分配设备<select value={batchDevice} disabled={locked || selectedCells.length === 0} onChange={event => setBatchDevice(event.target.value)}>
        <option value="">请选择</option><option value="unassign">解除分配，等待设备</option>
        {compatible.map(device => <option value={"device:" + device.deviceId} key={device.deviceId}>{deviceOption(device)}</option>)}
      </select></label>
      <Button size="sm" disabled={locked || !batchDevice || selectedCells.length === 0 || selectedCells.some(cell => !editable(cell.cellId)) ||
        (batchDevice !== "unassign" && !compatible.some(device => "device:" + device.deviceId === batchDevice))} onClick={() => {
        for (const cell of selectedCells) change(cell.cellId, batchDevice === "unassign" ? "" : batchDevice.slice("device:".length));
      }}>应用到选中 {selectedCells.length} 个单元</Button>
    </div>
    <div className="run-table-scroll"><table className="run-data-table"><thead><tr>
      <th><input type="checkbox" aria-label="选择当前目标全部可分配单元" disabled={locked || !cells.some(cell => editable(cell.cellId))}
        checked={cells.some(cell => editable(cell.cellId)) && cells.filter(cell => editable(cell.cellId)).every(cell => selected.includes(cell.cellId))}
        onChange={event => setSelected(event.target.checked ? cells.filter(cell => editable(cell.cellId)).map(cell => cell.cellId) : [])} /></th>
      <th>用例 / 平台</th><th>设备</th><th>状态</th>
    </tr></thead><tbody>{cells.map(cell => {
      const assignment = run.assignments.find(item => item.cellId === cell.cellId);
      const canEdit = editable(cell.cellId);
      const value = draft?.changes[cell.cellId] ?? assignment?.deviceId ?? "";
      const candidates = devices.filter(device => matchesCoverage(device, cell));
      return <tr key={cell.cellId}>
        <td><input type="checkbox" aria-label={"选择 " + cell.title + " " + coverageTargetLabel(cell)} disabled={locked || !canEdit} checked={selected.includes(cell.cellId)}
          onChange={event => setSelected(previous => event.target.checked ? [...previous, cell.cellId] : previous.filter(id => id !== cell.cellId))} /></td>
        <td>{cell.title}<small>{coverageTargetLabel(cell)}</small><details><summary>单元 ID</summary><small className="mono">{cell.cellId}</small></details></td>
        <td>{canEdit ? <select aria-label={cell.title + " " + coverageTargetLabel(cell) + " 分配设备"} value={value} disabled={locked} onChange={event => change(cell.cellId, event.target.value)}>
          <option value="">未分配，等待设备</option>
          {value && !candidates.some(device => device.deviceId === value) && <option value={value}>{value} · 当前设备未读取</option>}
          {candidates.map(device => <option key={device.deviceId} value={device.deviceId}>{deviceOption(device)}</option>)}
        </select> : assignment?.deviceId ? deviceLabel(devices.find(device => device.deviceId === assignment.deviceId), assignment.deviceId) : "未分配"}</td>
        <td>{assignment?.state === "pending" ? assignment.deviceId ? "已排队" : "等待设备" : assignment?.state === "started" ? "执行中" : assignment?.state === "finished" ? "已结束" : "未运行"}
          {!!assignment?.attemptIds.length && <small>{assignment.attemptIds.length} 次原尝试</small>}{assignment?.reason && <small>{assignment.reason}</small>}</td>
      </tr>;
    })}</tbody></table></div>
    <div className="actions">
      <Button variant="primary" disabled={locked || invalid || !changes.length} onClick={() => void submission.submit({
        runId: run.runId, expectedAssignmentRevision: draft!.revision, assignments: changes,
      })}>{submission.busy ? "提交中…" : `提交 ${changes.length} 项分配`}</Button>
      <Button variant="ghost" disabled={submission.busy || !draft} onClick={() => { setDraft(undefined); setSelected([]); }}>清除草稿</Button>
      <Button variant="ghost" disabled={!online || submission.busy} onClick={refresh}>刷新</Button>
    </div>
  </section>;
}

export function LiveRun({
  run,
  activityRevision,
  devices,
  sessions,
  workspace,
  online,
  perform,
  openReport,
}: {
  run: Run;
  activityRevision?: string;
  devices: Device[];
  sessions: NetworkSession[];
  workspace: string;
  online: boolean;
  perform: Perform;
  openReport: (id: string) => void;
}) {
  const [loadedDetails, setDetails] = useState<RunDetails | null>(null);
  const details = loadedDetails?.run.runId === run.runId && loadedDetails.run.workspaceId === workspace ? loadedDetails : null;
  const [error, setError] = useState("");
  const [selectedAttemptId, setSelectedAttemptId] = useState("");
  const [refreshRevision, setRefreshRevision] = useState(0);
  const refresh = () => setRefreshRevision(value => value + 1);
  useEffect(() => {
    if (!online) {
      setDetails(null);
      return;
    }
    let active = true;
    void call("run.details", workspace, { runId: run.runId })
      .then((value) => {
        if (active) {
          setDetails(value);
          setError("");
        }
      })
      .catch((error: unknown) => {
        if (active)
          setError(error instanceof Error ? error.message : "执行详情不可用");
      });
    return () => {
      active = false;
    };
  }, [run, activityRevision, workspace, online, refreshRevision]);
  const current = details && details.run.assignmentRevision >= run.assignmentRevision ? details.run : run;
  const activeAttempt = details?.attempts.find(attempt => attempt.attemptId === selectedAttemptId) ?? details?.attempts[0];
  const firstFailure = details?.attempts.find(attempt =>
    attempt.verdict?.headline === "fail" || attempt.checks.some(check => check.status === "fail") || attempt.authorFailures?.length);
  const [assignmentOpen, setAssignmentOpen] = useState(false);
  const total = current.assignments.length;
  const completed = current.assignments.filter(cell => cell.state === "finished" || cell.state === "not_run").length;
  const started = current.assignments.filter(cell => cell.state === "started").length;
  const progress = current.sealedAt ? 100 : total ? Math.round((completed / total) * 100) : 0;
  const cancelReason = !online ? "引擎未连接" : current.sealedAt ? "已结束" : current.cancelRequested ? "已请求取消" : "";
  const networkEntries = Object.entries(current.networkSessions ?? {});
  const openAssignment = () => setAssignmentOpen(true);
  const scrollToDebug = () => document.getElementById("run-debug")?.scrollIntoView({ block: "start", behavior: "smooth" });
  const moreItems = [
    {
      label: "分配设备",
      onSelect: openAssignment,
      disabledReason: !online ? "引擎未连接" : undefined,
    },
    ...current.deviceIds.map(id => ({
      label: `停止 ${deviceLabel(devices.find(device => device.deviceId === id), id)}`,
      onSelect: () => void perform(() => call("run.cancelDevice", workspace, { runId: current.runId, deviceId: id }),
        "已请求停止此设备。已完成的结果保留。"),
      disabledReason: !online ? "引擎未连接" : current.sealedAt ? "已结束" : current.cancelRequested || current.cancelledDeviceIds?.includes(id) ? "已请求停止" : undefined,
    })),
    ...(current.sealedAt ? [{ label: "打开报告", onSelect: () => openReport(current.runId) }] : []),
    ...(networkEntries.length ? [{ label: "查看抓包", onSelect: () => { window.location.hash = "#/network"; } }] : []),
  ];
  return (
    <div className="run-live-page" aria-label="运行中的任务">
      <RunSummaryCard
        run={current}
        devices={devices}
        matrix={details?.matrix}
        attempts={details?.attempts ?? []}
        actions={<>
          {current.debug && <Button variant="secondary" size="sm" icon={<Play size={16} strokeWidth={1.75} />} onClick={scrollToDebug}>断点继续</Button>}
          <Button
            variant="secondary"
            size="sm"
            icon={<Square size={16} strokeWidth={1.75} />}
            disabledReason={cancelReason}
            onClick={() => void perform(
              () => call("run.cancel", workspace, { runId: current.runId }),
              "已请求取消；已结束的结果保留。",
            )}
          >取消</Button>
          <Menu
            ariaLabel="运行操作"
            trigger={<><SlidersHorizontal size={16} strokeWidth={1.75} /><span>操作</span></>}
            items={moreItems}
          />
        </>}
      />

      <section className="run-progress" aria-label="运行进度">
        <div className="run-progress-copy">
          <span>进度</span>
          <strong>{completed} / {current.assignments.length || "—"}</strong>
          <span className="run-progress-meta">{started ? `${started} 个执行中 · ` : ""}{progress}%</span>
        </div>
        <div className="run-progress-track" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={progress}>
          <span style={{ width: `${progress}%` }} />
        </div>
      </section>

      {error && <p role="alert" className="run-inline-error">{error}</p>}
      {!online && <p className="run-muted">引擎未连接，执行详情暂不可用。</p>}

      {online && details && (
        <div className="run-live-content">
          {firstFailure && <button
            type="button"
            className="run-live-failure"
            onClick={() => setSelectedAttemptId(firstFailure.attemptId)}
          >
            <StatusDot tone="err" label="失败" />
            <span>
              <strong>{details.matrix.find(cell => cell.cellId === firstFailure.cellId)?.title ?? firstFailure.testId}</strong>
              <small>{deviceLabel(devices.find(device => device.deviceId === firstFailure.deviceId), firstFailure.deviceId)} · {firstFailure.checks.find(check => check.status === "fail")?.message ?? firstFailure.authorFailures?.[0]?.message ?? "查看失败详情"}</small>
            </span>
            <ChevronRight size={16} strokeWidth={1.75} />
          </button>}

          <section className="run-live-section" aria-label="尝试与证据">
            <div className="run-section-heading">
              <h2>尝试与证据</h2>
              <Badge tone="muted">{details.attempts.length} 次尝试</Badge>
            </div>
            {details.attempts.length ? (
              <>
                <div className="run-attempt-switcher" aria-label="尝试列表">
                  {details.attempts.map(attempt => (
                    <button
                      type="button"
                      key={attempt.attemptId}
                      className={activeAttempt?.attemptId === attempt.attemptId ? "is-selected" : ""}
                      onClick={() => setSelectedAttemptId(attempt.attemptId)}
                    >
                      <RunStatusBadge state={attempt.verdict?.headline ?? attempt.lifecycle} />
                      <span>{deviceLabel(devices.find(device => device.deviceId === attempt.deviceId), attempt.deviceId)}</span>
                      <small>第 {attempt.index + 1} 次</small>
                    </button>
                  ))}
                </div>
                {activeAttempt && <div className="run-live-attempt">
                  <strong>{deviceLabel(devices.find(device => device.deviceId === activeAttempt.deviceId), activeAttempt.deviceId)} · 第 {activeAttempt.index + 1} 次尝试</strong>
                  <span>检查 {activeAttempt.checks.filter(check => check.status === "pass").length}/{activeAttempt.checks.length} · {runStateLabel(activeAttempt.lifecycle)}</span>
                  {activeAttempt.sealedAt && (
                    activeAttempt.verdict?.headline === "fail" ||
                    activeAttempt.lifecycle === "failed" ||
                    activeAttempt.checks.some(check => check.status === "fail") ||
                    !!activeAttempt.authorFailures?.length
                  ) && <AttemptReproActions
                    workspace={workspace}
                    runId={current.runId}
                    attemptId={activeAttempt.attemptId}
                    online={online}
                    compact
                  />}
                </div>}
                <RunTrace
                  key={workspace + ":" + current.runId + ":" + (activeAttempt?.attemptId ?? "run")}
                  workspace={workspace}
                  runId={current.runId}
                  attemptId={activeAttempt?.attemptId}
                  online={online}
                />
              </>
            ) : <p className="run-empty-line">还没有登记的尝试。</p>}
          </section>

          <section className="run-live-section" aria-label="平台覆盖">
            <RunCoverageMatrix run={current} matrix={details.matrix} attempts={details.attempts} devices={devices} selectAttempt={attempt => setSelectedAttemptId(attempt.attemptId)} />
          </section>

          {details.goals && <section className="run-live-section"><GoalTrace goals={details.goals} devices={devices} /></section>}
        </div>
      )}
      {online && !details && !error && <Skeleton lines={5} />}

      <Drawer
        open={assignmentOpen}
        onClose={() => setAssignmentOpen(false)}
        title="分配设备"
        width={760}
        footer={<Button variant="secondary" onClick={() => setAssignmentOpen(false)}>关闭</Button>}
      >
        <div className="run-assignment-drawer">
          <RunQueueSummary run={current} devices={devices} />
          {details ? <>
            <RunResumeControl
              key={workspace + ":" + current.runId + ":" + current.assignmentRevision}
              run={current}
              matrix={details.matrix}
              attempts={details.attempts}
              devices={devices}
              workspace={workspace}
              online={online}
              perform={perform}
              refresh={refresh}
              updated={value => { setDetails(previous => previous ? { ...previous, run: value } : previous); refresh(); }}
            />
            <RunAssignmentEditor
              key={workspace + ":" + current.runId}
              run={current}
              matrix={details.matrix}
              attempts={details.attempts}
              devices={devices}
              workspace={workspace}
              online={online}
              perform={perform}
              refresh={refresh}
              updated={value => { setDetails(previous => previous ? { ...previous, run: value } : previous); refresh(); }}
            />
          </> : <p className="run-muted">执行详情读取中。</p>}
          {networkEntries.length > 0 && <section className="run-network-sessions">
            <h3>抓包</h3>
            <p className="run-muted">运行关联的抓包会话。</p>
            {networkEntries.map(([deviceId, sessionId]) => {
              const session = sessions.find(item => item.workspaceId === workspace && item.sessionId === sessionId);
              return <div className="run-network-row" key={sessionId}>
                <strong>{deviceLabel(devices.find(device => device.deviceId === deviceId), deviceId)}</strong>
                <code>{session?.address ?? sessionId}</code>
              </div>;
            })}
          </section>}
        </div>
      </Drawer>
    </div>
  );
}
