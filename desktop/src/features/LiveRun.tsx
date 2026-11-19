import { useEffect, useRef, useState } from "react";
import { call, readOriginalRequest, requestReference, requestResultUnconfirmed, StudioError, type StudioRequestReference } from "../bridge";
import type { Attempt, Device, MethodParams, Run, RunDetails, RunAssignmentChange, RunCoverageTarget, NetworkSession } from "../generated/protocol";
import type { Perform } from "../types";
import { Badge, names } from "../components/ui";
import { RunTrace } from "./RunTrace";
import { GoalTrace } from "./GoalTrace";
import { NetworkCaptureStatus } from "./NetworkCapture";
import { deviceLabel, deviceState } from "../device-state";
import { captureReady } from "../network-capture";

export function coverageTargetLabel(target: RunCoverageTarget) {
  return { android: "Android", ios: "iOS", harmony: "HarmonyOS" }[target.platform] + " · " +
    (target.runtimeKind === "physical" ? "真机" : "模拟器") + (target.requiredDeviceId ? " · 指定设备 " + target.requiredDeviceId : "");
}

function coverageTargetKey(target: RunCoverageTarget) {
  return JSON.stringify([target.platform, target.runtimeKind, target.requiredDeviceId ?? null]);
}

function matchesCoverage(device: Device, target: RunCoverageTarget) {
  return device.platform === target.platform && device.kind === target.runtimeKind &&
    (!target.requiredDeviceId || target.requiredDeviceId === device.deviceId);
}

function waitingForRecovery(cell: Run["assignments"][number]) {
  return cell.state === "pending" && cell.reason === "device_stopped_for_recovery";
}

export function RunQueueSummary({ run, devices, compact = false }: { run: Run; devices: Device[]; compact?: boolean }) {
  const counts = {
    waiting: run.assignments.filter(cell => cell.state === "pending" && !cell.deviceId).length,
    recovering: run.assignments.filter(waitingForRecovery).length,
    queued: run.assignments.filter(cell => cell.state === "pending" && !!cell.deviceId && !waitingForRecovery(cell)).length,
    started: run.assignments.filter(cell => cell.state === "started").length,
    finished: run.assignments.filter(cell => cell.state === "finished").length,
    notRun: run.assignments.filter(cell => cell.state === "not_run").length,
  };
  if (compact) return <div className="run-queue">
    <span>{run.assignments.length} 个覆盖单元</span>
    <small>待分配 {counts.waiting} · 排队 {counts.queued}{counts.recovering > 0 && ` · 待原机继续 ${counts.recovering}`} · 执行中 {counts.started} · 已结束 {counts.finished} · 未运行 {counts.notRun}</small>
  </div>;
  return <section className="run-queue" aria-label="运行队列与设备分片">
    <h3>队列与设备分片</h3>
    <p>{run.coverageTargets.map(coverageTargetLabel).join(" / ")}</p>
    {run.lifecycle === "waiting_for_devices" && <p role="status"><Badge state="waiting_device">等待继续</Badge> 已结束的用例已保留。接回原设备后可以继续剩余用例。</p>}
    <dl className="run-queue-stats">
      {[["待分配", counts.waiting], ["已排队", counts.queued], ...(counts.recovering ? [["待原机继续", counts.recovering]] : []), ["执行中", counts.started], ["已结束", counts.finished], ["未运行", counts.notRun]].map(([label, count]) => <div key={label}><dt>{label}</dt><dd>{count}</dd></div>)}
    </dl>
    <details>
      <summary>候选池 {run.deviceIds.length} 台 · 查看各设备分片</summary>
      <ul>{run.deviceIds.map(id => {
        const cells = run.assignments.filter(cell => cell.deviceId === id);
        return <li key={id}>{deviceLabel(devices.find(device => device.deviceId === id), id)}：
          {cells.length} 个单元，待执行 {cells.filter(cell => cell.state === "pending").length}，
          执行中 {cells.filter(cell => cell.state === "started").length}，已结束 {cells.filter(cell => cell.state === "finished").length}
        </li>;
      })}</ul>
      <p className="muted">同一覆盖目标内的用例分配到候选设备；候选设备数量不会扩大覆盖分母。</p>
      <small>分配版本 {run.assignmentRevision}</small>
    </details>
  </section>;
}

export function RunCoverageMatrix({ run, matrix, attempts, devices, selectAttempt }: {
  run: Run; matrix: RunDetails["matrix"]; attempts: Attempt[]; devices: Device[]; selectAttempt?: (attempt: Attempt) => void;
}) {
  const applicable = matrix.filter(cell => cell.applicable).length;
  return <section className="run-coverage" aria-label="固定覆盖矩阵">
    <h3>用例 × 覆盖目标</h3>
    <p className="muted">{applicable} 个必测单元 · {matrix.length - applicable} 个不适用单元。设备变化不会减少原覆盖要求。</p>
    <div className="table-scroll"><table>
      <thead><tr><th scope="col">用例</th>{run.coverageTargets.map(target => <th scope="col" key={coverageTargetKey(target)}>{coverageTargetLabel(target)}</th>)}</tr></thead>
      <tbody>{[...new Set(matrix.map(cell => cell.testId))].map(testId => <tr key={testId}>
        <th scope="row">{matrix.find(cell => cell.testId === testId)?.title}</th>
        {run.coverageTargets.map(target => {
          const cell = matrix.find(row => row.testId === testId && row.platform === target.platform && row.runtimeKind === target.runtimeKind && row.requiredDeviceId === target.requiredDeviceId);
          if (!cell) return <td key={coverageTargetKey(target)}><Badge state="incomplete">单元尚未读取</Badge></td>;
          const assignment = run.assignments.find(row => row.cellId === cell.cellId);
          const cellAttempts = attempts.filter(attempt => attempt.cellId === cell.cellId).sort((a, b) => a.index - b.index);
          const attempt = cellAttempts.at(-1);
          const deviceId = assignment ? assignment.deviceId : cell.deviceId;
          const pending = !run.sealedAt && assignment?.state === "pending";
          const recovering = !!assignment && waitingForRecovery(assignment);
          const state = !cell.applicable ? "skip" : pending ? deviceId && !recovering ? "queued" : "waiting_device" :
            attempt && !attempt.sealedAt ? attempt.lifecycle : assignment?.state === "started" ? "running" : assignment?.state === "not_run" ? "not_run" : cell.verdict.headline;
          return <td key={cell.cellId} data-cell-id={cell.cellId}>
            <Badge state={state}>{!cell.applicable ? "平台不适用" : state === "waiting_device" ? recovering ? "待原机继续" : "等待分配设备" : undefined}</Badge>
            <small>{deviceId ? deviceLabel(devices.find(device => device.deviceId === deviceId), deviceId) : "尚未分配设备"}</small>
            {attempt && selectAttempt && <button type="button" className="subtle" onClick={() => selectAttempt(attempt)}>查看尝试 {attempt.index + 1}</button>}
            <details><summary>单元与尝试</summary><small className="mono">{cell.cellId}</small>
              <small>分配版本 {assignment?.assignmentRevision ?? "—"} · {cellAttempts.length} 次尝试</small>
              {assignment?.reason && <small>{assignment.reason}</small>}
              {cellAttempts.map(item => <small key={item.attemptId}>{item.attemptId} · {names[item.lifecycle] ?? item.lifecycle}</small>)}
            </details>
          </td>;
        })}
      </tr>)}</tbody>
    </table></div>
  </section>;
}

interface PendingAssignment {
  runId: string;
  definitionHash: string;
  params: MethodParams<"run.assign">;
  reference: StudioRequestReference;
}

const assignmentRequestPrefix = "vilox:run-assignment-request:";
const assignmentRequestChanged = "vilox:run-assignment-request-changed";
function readAssignmentRequest(workspace: string, runId: string) {
  const raw = localStorage.getItem(assignmentRequestPrefix + workspace + ":" + runId);
  if (!raw) return undefined;
  const value = JSON.parse(raw) as PendingAssignment;
  if (!value || value.runId !== runId || !value.reference || value.reference.method !== "run.assign" ||
      value.reference.workspaceId !== workspace || typeof value.reference.requestId !== "string" || !value.reference.requestId ||
      typeof value.definitionHash !== "string" || !value.definitionHash || value.params?.runId !== runId || !Array.isArray(value.params.assignments))
    throw new Error("原分配请求定位符或参数无效，请保留本机记录并核查原请求。");
  return value;
}

function useAssignmentSubmission(workspace: string, run: Pick<Run, "runId" | "definitionHash">, perform: Perform, updated: (run: Run) => void, refresh: () => void) {
  const storageKey = assignmentRequestPrefix + workspace + ":" + run.runId;
  const [pending, setPending] = useState<PendingAssignment>();
  const [loaded, setLoaded] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const inFlight = useRef(false), visit = useRef(0);
  function original() {
    const value = readAssignmentRequest(workspace, run.runId);
    if (value && value.definitionHash !== run.definitionHash)
      throw new Error("原分配请求与当前冻结目标不一致，请保留本机记录并核查原请求。");
    return value;
  }
  useEffect(() => {
    visit.current++;
    const read = () => {
      try { setPending(original()); setLoaded(true); }
      catch (cause) { setLoaded(false); setError(cause instanceof Error ? cause.message : "原分配请求无法读取。"); }
    };
    read();
    window.addEventListener("storage", read);
    window.addEventListener(assignmentRequestChanged, read);
    return () => {
      visit.current++;
      window.removeEventListener("storage", read);
      window.removeEventListener(assignmentRequestChanged, read);
    };
  }, [storageKey]);
  function changed() { window.dispatchEvent(new Event(assignmentRequestChanged)); }
  function clear(request: PendingAssignment) {
    if (original()?.reference.requestId === request.reference.requestId) localStorage.removeItem(storageKey);
    changed();
  }
  function confirmed(value: unknown, request: PendingAssignment): Run {
    const result = value as Run;
    const expected = request.params;
    if (!result || result.workspaceId !== workspace || result.runId !== request.runId || result.definitionHash !== request.definitionHash ||
        result.assignmentRevision !== expected.expectedAssignmentRevision + 1 || !Array.isArray(result.assignments) ||
        expected.assignments.some(change => !result.assignments.some(cell => cell.cellId === change.cellId &&
          cell.deviceId === change.deviceId && cell.assignmentRevision === result.assignmentRevision)) ||
        Object.entries(expected.networkSessions ?? {}).some(([deviceId, sessionId]) => result.networkSessions?.[deviceId] !== sessionId))
      throw new Error("分配回执与当前运行身份不一致；请读回原请求核查。");
    return result;
  }
  async function execute(action: () => Promise<Run>, message?: string) {
    if (!loaded || inFlight.current) return;
    const currentVisit = visit.current;
    inFlight.current = true; setBusy(true); setError("");
    try {
      const result = await perform(async () => {
        try { return await action(); }
        catch (cause) {
          if (currentVisit === visit.current) {
            const message = cause instanceof StudioError && cause.code === "REQUIRED_NETWORK_BINDING_NOT_CONFIGURED"
              ? "这批用例需要抓包或 Mock。先为这台设备准备此运行的网络会话，再继续。"
              : cause instanceof StudioError && cause.code === "RUN_ASSIGNMENT_NETWORK_IN_USE"
                ? "这台设备的原网络会话还在使用或收尾。收尾确认后可以换会话继续。"
                : cause instanceof Error ? cause.message : "分配回执未确认。";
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
    await execute(async () => {
      const previous = original();
      if (previous) { setPending(previous); throw new Error("原分配请求仍待确认，请先读回原结果。"); }
      const request: PendingAssignment = { runId: run.runId, definitionHash: run.definitionHash, params, reference: requestReference("run.assign", workspace) };
      localStorage.setItem(storageKey, JSON.stringify(request)); changed();
      let result: Run;
      try { result = await call("run.assign", workspace, request.params, request.reference.requestId); }
      catch (cause) { if (!requestResultUnconfirmed(cause)) clear(request); throw cause; }
      const received = confirmed(result, request);
      clear(request);
      return received;
    }, "分配已保存；执行进度以运行快照为准。");
  }
  async function readback() {
    await execute(async () => {
      const request = original();
      if (!request) throw new Error("没有待确认的原分配请求。");
      const response = await readOriginalRequest(request.reference);
      if (response.error?.code) { clear(request); throw new Error(response.error.message); }
      const result = confirmed(response.result, request);
      clear(request);
      return result;
    }, "原分配请求回执已核对；当前运行进度仍以实际快照和报告为准。");
  }
  return { submit, readback, pending, busy, error, blocked: !loaded || busy || !!pending };
}

function AssignmentRequestRecovery({ request, workspace, online, perform }: {
  request: PendingAssignment; workspace: string; online: boolean; perform: Perform;
}) {
  const submission = useAssignmentSubmission(workspace, request, perform, () => {}, () => {});
  return <div className="check-card" data-run-id={request.runId}>
    <strong>原运行：<code>{request.runId}</code></strong>
    <p>原分配请求：<code>{request.reference.requestId}</code></p>
    <p>运行已封存或已结束也不能代替这次分配的原请求回执。</p>
    <details><summary>查看原分配参数</summary><pre>{JSON.stringify({ definitionHash: request.definitionHash, ...request.params }, null, 2)}</pre></details>
    {submission.error && <p role="alert">{submission.error}</p>}
    <button disabled={!online || submission.busy || !submission.pending} onClick={() => void submission.readback()}>读回原分配结果</button>
  </div>;
}

// Request recovery belongs to the workspace, including Runs that have sealed
// or are outside the currently loaded history page.
export function PendingRunAssignments({ workspace, online, perform }: { workspace: string; online: boolean; perform: Perform }) {
  const [requests, setRequests] = useState<PendingAssignment[]>([]);
  const [errors, setErrors] = useState<string[]>([]);
  useEffect(() => {
    const prefix = assignmentRequestPrefix + workspace + ":";
    const read = () => {
      const found: PendingAssignment[] = [], invalid: string[] = [];
      try {
        for (let index = 0; index < localStorage.length; index++) {
          const key = localStorage.key(index);
          if (!key?.startsWith(prefix)) continue;
          const runId = key.slice(prefix.length);
          try {
            const request = readAssignmentRequest(workspace, runId);
            if (request) found.push(request);
          } catch (cause) { invalid.push(runId + "：" + (cause instanceof Error ? cause.message : "原分配请求无法读取。")); }
        }
      } catch (cause) { invalid.push(cause instanceof Error ? cause.message : "原分配请求无法读取。"); }
      setRequests(found); setErrors(invalid);
    };
    read();
    window.addEventListener("storage", read);
    window.addEventListener(assignmentRequestChanged, read);
    return () => {
      window.removeEventListener("storage", read);
      window.removeEventListener(assignmentRequestChanged, read);
    };
  }, [workspace]);
  if (!requests.length && !errors.length) return null;
  return <section className="run-assignments" aria-label="未确认分配请求恢复">
    <h2>待核对的设备分配</h2>
    <p>以下原分配请求尚未核对完整回执。读回只查询原请求，不会再次提交分配。</p>
    {!online && <p role="status">连接恢复后可读回原分配结果；本机原参数和请求记录保持保留。</p>}
    {errors.map((error, index) => <p role="alert" key={index}>{error}</p>)}
    {requests.map(request => <AssignmentRequestRecovery key={request.runId + ":" + request.reference.requestId}
      request={request} workspace={workspace} online={online} perform={perform} />)}
  </section>;
}

function RunAssignmentEditor({ run, matrix, attempts, devices, sessions, workspace, online, perform, updated, refresh }: {
  run: Run; matrix: RunDetails["matrix"]; attempts: Attempt[]; devices: Device[]; sessions: NetworkSession[]; workspace: string;
  online: boolean; perform: Perform; updated: (run: Run) => void; refresh: () => void;
}) {
  const [draft, setDraft] = useState<{ revision: number; changes: Record<string, string> }>();
  const [selected, setSelected] = useState<string[]>([]);
  const [target, setTarget] = useState("");
  const [batchDevice, setBatchDevice] = useState("");
  const [networks, setNetworks] = useState<Record<string, string>>({});
  const [resumeDeviceId, setResumeDeviceId] = useState("");
  const submission = useAssignmentSubmission(workspace, run, perform, value => {
    setDraft(undefined); setSelected([]); setNetworks({}); updated(value);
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
  const deviceOption = (device: Device) => `${deviceLabel(device)} · ${deviceState(device).label}${run.deviceIds.includes(device.deviceId) ? " · 候选池" : " · 加入候选池"}`;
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
  const destinationIds = [...new Set(changes.flatMap(change => change.deviceId ? [change.deviceId] : []))];
  const networkEditable = (deviceId: string) => !devices.find(device => device.deviceId === deviceId)?.holdId &&
    !attempts.some(attempt => attempt.deviceId === deviceId && !attempt.sealedAt);
  const availableNetworks = (deviceId: string) => sessions.filter(session => session.workspaceId === workspace && session.deviceId === deviceId &&
    captureReady(session, { kind: "definition", definitionHash: run.definitionHash }, devices.find(device => device.deviceId === deviceId)));
  const selectedNetworks = Object.fromEntries(destinationIds.flatMap(deviceId => networks[deviceId] ? [[deviceId, networks[deviceId]]] : []));
  const invalidNetwork = Object.entries(selectedNetworks).some(([deviceId, sessionId]) => !networkEditable(deviceId) ||
    !availableNetworks(deviceId).some(session => session.sessionId === sessionId));
  const waiting = matrix.filter(cell => {
    const assignment = run.assignments.find(item => item.cellId === cell.cellId);
    return cell.applicable && editable(cell.cellId) && assignment &&
      (run.lifecycle === "waiting_for_devices" || !assignment.deviceId || waitingForRecovery(assignment));
  });
  const assignedDevice = new Map(run.assignments.map(cell => [cell.cellId, cell.deviceId]));
  const originalIds = new Set(waiting.map(cell => assignedDevice.get(cell.cellId)).filter(Boolean));
  const resumeCandidates = devices.filter(device => !device.fenced && !device.holdId && !device.activeInputId &&
    device.control?.status === "connected" && device.readiness.program?.status === "ready" &&
    waiting.some(cell => matchesCoverage(device, cell)));
  const originalCandidates = resumeCandidates.filter(device => originalIds.size ? originalIds.has(device.deviceId) : run.deviceIds.includes(device.deviceId));
  const resumeDevice = resumeCandidates.find(device => device.deviceId === resumeDeviceId) ??
    (!resumeDeviceId && originalCandidates.length === 1 ? originalCandidates[0] : undefined);
  const resumeCells = resumeDevice ? waiting.filter(cell => {
    const original = assignedDevice.get(cell.cellId);
    return matchesCoverage(resumeDevice, cell) && (!!resumeDeviceId || !original || original === resumeDevice.deviceId);
  }) : [];
  const resumeNetwork = resumeDevice ? networks[resumeDevice.deviceId] : undefined;
  return <section className="run-assignments" aria-label="显式设备分配">
    <h3>继续运行</h3>
    {submission.error && <p role="alert">{submission.error}</p>}
    {submission.pending && <div role="status"><p>分配请求结果尚未确认。原请求 {submission.pending.reference.requestId}</p>
      <button disabled={!online || submission.busy} onClick={() => void submission.readback()}>读回原分配结果</button>
    </div>}
    {stale && <p role="alert">分配版本已变化。请核对最新快照，清除草稿后重新选择；不会自动重提。</p>}
    {invalid && <p role="alert">单元状态或设备目标已变化，请核对最新快照后重新选择。</p>}
    {invalidNetwork && <p role="alert">所选网络会话的批准、冻结目标、设备身份或借用状态已变化。请重新选择或明确取消本次网络选择。</p>}
    {!run.sealedAt && !run.cancelRequested && run.kind !== "exploration" && waiting.length > 0 && <div className="run-assignments-toolbar">
      <p>{waiting.length} 项尚未开始。优先在原设备继续，换设备时只交接符合原覆盖要求的用例。</p>
      <label>继续使用<select value={resumeDevice?.deviceId ?? ""} disabled={locked || !!draft} onChange={event => setResumeDeviceId(event.target.value)}>
        <option value="">{resumeCandidates.length ? "选择设备" : "等待设备接入"}</option>
        {resumeCandidates.map(device => <option key={device.deviceId} value={device.deviceId}>
          {deviceLabel(device)}{run.deviceIds.includes(device.deviceId) ? " · 原候选设备" : " · 换设备"}
        </option>)}
      </select></label>
      {resumeDevice && availableNetworks(resumeDevice.deviceId).length > 0 && <label>网络会话<select
        disabled={locked || !!draft || !networkEditable(resumeDevice.deviceId)} value={resumeNetwork ?? ""}
        onChange={event => setNetworks(previous => ({ ...previous, [resumeDevice.deviceId]: event.target.value }))}>
        <option value="">{run.networkSessions?.[resumeDevice.deviceId] ? "沿用原会话" : "不选抓包会话"}</option>
        {availableNetworks(resumeDevice.deviceId).map(session => <option key={session.sessionId} value={session.sessionId}>{session.address}</option>)}
      </select></label>}
      <button disabled={locked || !!draft || !resumeDevice || !resumeCells.length ||
        (!!resumeNetwork && (!networkEditable(resumeDevice.deviceId) || !availableNetworks(resumeDevice.deviceId).some(session => session.sessionId === resumeNetwork)))}
        onClick={() => resumeDevice && void submission.submit({
          runId: run.runId, expectedAssignmentRevision: run.assignmentRevision,
          assignments: resumeCells.map(cell => ({ cellId: cell.cellId, deviceId: resumeDevice.deviceId })),
          ...(resumeNetwork ? { networkSessions: { [resumeDevice.deviceId]: resumeNetwork } } : {}),
        })}>{resumeCells.length ? `继续 ${resumeCells.length} 项` : "继续剩余用例"}</button>
    </div>}
    <details>
    <summary>查看和调整逐项分配</summary>
    <p className="muted">按平台和设备类型匹配设备。已开始的用例保留原归属和结果。</p>
    <div className="run-assignments-toolbar">
      <label>覆盖目标<select value={target} onChange={event => { setTarget(event.target.value); setSelected([]); setBatchDevice(""); }}>
        <option value="">全部覆盖目标</option>{run.coverageTargets.map(item => <option key={coverageTargetKey(item)} value={coverageTargetKey(item)}>{coverageTargetLabel(item)}</option>)}
      </select></label>
      <label>批量分配设备<select value={batchDevice} disabled={locked || selectedCells.length === 0} onChange={event => setBatchDevice(event.target.value)}>
        <option value="">请选择</option><option value="unassign">解除分配，等待设备</option>
        {compatible.map(device => <option value={"device:" + device.deviceId} key={device.deviceId}>{deviceOption(device)}</option>)}
      </select></label>
      <button disabled={locked || !batchDevice || selectedCells.length === 0 || selectedCells.some(cell => !editable(cell.cellId)) ||
        (batchDevice !== "unassign" && !compatible.some(device => "device:" + device.deviceId === batchDevice))} onClick={() => {
        for (const cell of selectedCells) change(cell.cellId, batchDevice === "unassign" ? "" : batchDevice.slice("device:".length));
      }}>应用到选中 {selectedCells.length} 个单元</button>
    </div>
    <div className="table-scroll"><table><thead><tr>
      <th><input type="checkbox" aria-label="选择当前目标全部可分配单元" disabled={locked || !cells.some(cell => editable(cell.cellId))}
        checked={cells.some(cell => editable(cell.cellId)) && cells.filter(cell => editable(cell.cellId)).every(cell => selected.includes(cell.cellId))}
        onChange={event => setSelected(event.target.checked ? cells.filter(cell => editable(cell.cellId)).map(cell => cell.cellId) : [])} /></th>
      <th>用例 / 覆盖目标</th><th>设备分配草稿</th><th>当前状态</th>
    </tr></thead><tbody>{cells.map(cell => {
      const assignment = run.assignments.find(item => item.cellId === cell.cellId);
      const canEdit = editable(cell.cellId);
      const value = draft?.changes[cell.cellId] ?? assignment?.deviceId ?? "";
      const candidates = devices.filter(device => matchesCoverage(device, cell));
      return <tr key={cell.cellId}>
        <td><input type="checkbox" aria-label={"选择 " + cell.title + " " + coverageTargetLabel(cell)} disabled={locked || !canEdit} checked={selected.includes(cell.cellId)}
          onChange={event => setSelected(previous => event.target.checked ? [...previous, cell.cellId] : previous.filter(id => id !== cell.cellId))} /></td>
        <td>{cell.title}<small>{coverageTargetLabel(cell)}</small><details><summary>单元身份</summary><small className="mono">{cell.cellId}</small></details></td>
        <td>{canEdit ? <select aria-label={cell.title + " " + coverageTargetLabel(cell) + " 分配设备"} value={value} disabled={locked} onChange={event => change(cell.cellId, event.target.value)}>
          <option value="">未分配，等待设备</option>
          {value && !candidates.some(device => device.deviceId === value) && <option value={value}>{value} · 当前设备未读取</option>}
          {candidates.map(device => <option key={device.deviceId} value={device.deviceId}>{deviceOption(device)}</option>)}
        </select> : assignment?.deviceId ? deviceLabel(devices.find(device => device.deviceId === assignment.deviceId), assignment.deviceId) : "未分配"}</td>
        <td>{assignment?.state === "pending" ? waitingForRecovery(assignment) ? "待原机继续" : assignment.deviceId ? "已排队" : "等待设备" : assignment?.state === "started" ? "执行中，归属已固定" : assignment?.state === "finished" ? "已结束，归属已固定" : "未运行"}
          {!!assignment?.attemptIds.length && <small>{assignment.attemptIds.length} 次原尝试</small>}{assignment?.reason && <small>{assignment.reason}</small>}</td>
      </tr>;
    })}</tbody></table></div>
    {destinationIds.length > 0 && <section aria-label="分配目的设备的网络会话">
      <h4>本批目的设备的网络会话</h4>
      <p className="muted">仅列出当前项目、冻结目标和设备身份匹配且已批准就绪的现有会话。不选择时保留原映射；纯 UI 用例可直接分配。</p>
      <p>冻结目标：<code>{run.definitionHash}</code> · <a href="#/network">打开网络会话与审批</a>。新增批准请沿用运行前网络准备中的该冻结目标审批入口，完成后回来明确选择。</p>
      {destinationIds.map(deviceId => {
        const available = availableNetworks(deviceId);
        const canChange = networkEditable(deviceId);
        const selectedSession = networks[deviceId] ?? "";
        return <div key={deviceId}>
          <label>{deviceLabel(devices.find(device => device.deviceId === deviceId), deviceId)} 的网络
            <select aria-label={deviceLabel(devices.find(device => device.deviceId === deviceId), deviceId) + " 分配时网络会话"}
              value={selectedSession} disabled={locked || !canChange} onChange={event => setNetworks(previous => ({ ...previous, [deviceId]: event.target.value }))}>
              <option value="">{run.networkSessions?.[deviceId] ? "保留原映射 " + run.networkSessions[deviceId] : "不新增网络会话"}</option>
              {available.map(session => <option key={session.sessionId} value={session.sessionId}>{session.address} · {session.sessionId}</option>)}
              {selectedSession && !available.some(session => session.sessionId === selectedSession) && <option value={selectedSession}>原选择当前不可用 · {selectedSession}</option>}
            </select>
          </label>
          {selectedSession && !canChange && <button disabled={locked} onClick={() => setNetworks(previous => ({ ...previous, [deviceId]: "" }))}>取消本次网络选择，保留原映射</button>}
          {!canChange ? <p role="status">此设备正在执行或等待上一轮收尾，暂不能换网络会话。</p> : !available.length && <p role="status">没有匹配当前冻结目标且已批准就绪的可用会话。可先完成现有审批，或保持不新增网络会话。</p>}
        </div>;
      })}
    </section>}
    <div className="actions">
      <button disabled={locked || invalid || invalidNetwork || !changes.length} onClick={() => void submission.submit({
        runId: run.runId, expectedAssignmentRevision: draft!.revision, assignments: changes,
        ...(Object.keys(selectedNetworks).length ? { networkSessions: selectedNetworks } : {}),
      })}>{submission.busy ? "正在确认…" : `提交 ${changes.length} 项分配`}</button>
      <button disabled={submission.busy || !draft} onClick={() => { setDraft(undefined); setSelected([]); setNetworks({}); }}>清除分配草稿</button>
      <button disabled={!online || submission.busy} onClick={refresh}>刷新运行快照</button>
    </div>
    </details>
  </section>;
}

function RecoverRunDevice({ target, device, workspace, perform, refresh }: {
  target: RunDetails["deviceRecoveryTargets"][number]; device?: Device; workspace: string;
  perform: Perform; refresh: () => void;
}) {
  const key = `vilox:device-recovery:${workspace}:${target.holdId}`;
  const [pending, setPending] = useState(() => sessionStorage.getItem(key) ?? "");
  const [busy, setBusy] = useState(false);
  const inFlight = useRef(false);
  async function recover() {
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    try {
      await perform(async () => {
        const original = sessionStorage.getItem(key);
        const reference = original
          ? { method: "device.resetExecution", workspaceId: workspace, requestId: original }
          : requestReference("device.resetExecution", workspace);
        if (!original) {
          sessionStorage.setItem(key, reference.requestId);
          setPending(reference.requestId);
        }
        try {
          if (original) {
            const response = await readOriginalRequest(reference);
            if (response.error) throw new StudioError(response.error.code, response.error.message);
          } else {
            await call("device.resetExecution", workspace, { deviceId: target.deviceId, holdId: target.holdId }, reference.requestId);
          }
        } catch (error) {
          if (requestResultUnconfirmed(error)) throw error;
          sessionStorage.removeItem(key);
          setPending("");
          throw error;
        }
        sessionStorage.removeItem(key);
        setPending("");
      }, "原执行任务已收尾。设备就绪后可继续本轮尚未开始的用例。");
      refresh();
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }
  return <div className="run-assignments-toolbar">
    <p>{deviceLabel(device, target.deviceId)}：先完成原执行会话的收尾，再继续本轮。</p>
    <button type="button" disabled={busy} onClick={() => void recover()}>{pending ? "核对原恢复结果" : "恢复原设备"}</button>
  </div>;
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
  return (
    <section className="panel run-live">
      <div className="panel-heading">
        <h2>当前运行 · {current.runId.slice(-12)}</h2>
        <Badge state={current.sealedAt ? current.verdict?.headline ?? current.lifecycle : current.lifecycle}>{current.lifecycle === "waiting_for_devices" ? "等待设备" : undefined}</Badge>
      </div>
      {error && <p role="alert">{error}</p>}
      {!online && <p>执行引擎连接尚未就绪，执行详情暂不可用。已封存报告仍可从本机读取。</p>}
      {online && (
        <>
          <div className="actions">
            {current.deviceIds.map((id) => (
              <div key={id}>
                <span>
                  {deviceLabel(devices.find((device) => device.deviceId === id), id)}
                </span>{" "}
                <button
                  className="danger"
                  disabled={
                    !!current.sealedAt ||
                    current.cancelRequested ||
                    current.cancelledDeviceIds?.includes(id)
                  }
                  onClick={() =>
                    void perform(
                      () =>
                        call("run.cancelDevice", workspace, {
                          runId: current.runId,
                          deviceId: id,
                        }),
                      "已请求停止此设备。已完成的用例保留，尚未开始的用例可以继续。",
                    )
                  }
                >
                  停止此设备
                </button>
              </div>
            ))}
            <button
              className="danger"
              disabled={!!current.sealedAt || current.cancelRequested}
              onClick={() =>
                void perform(
                  () => call("run.cancel", workspace, { runId: current.runId }),
                  "全部设备停止请求已登记；原生结算须分别核对。",
                )
              }
            >
              ■ 停止运行 ⌘.
            </button>
            <button
              disabled={!current.sealedAt}
              onClick={() => openReport(current.runId)}
            >
              打开已封存报告
            </button>
          </div>
          {Object.keys(current.networkSessions ?? {}).length > 0 && <section aria-label="运行网络与归还">
            <h3>本次网络会话</h3>
            {Object.entries(current.networkSessions ?? {}).map(([deviceId, sessionId]) => {
              const session = sessions.find(item => item.workspaceId === workspace && item.sessionId === sessionId);
              return session ? <div key={sessionId}><h4>{deviceLabel(devices.find(device => device.deviceId === deviceId), deviceId)}</h4><NetworkCaptureStatus session={session} /></div> : <p key={sessionId}>{deviceLabel(devices.find(device => device.deviceId === deviceId), deviceId)}：当前快照未提供原网络会话，归还状态尚未确认。</p>;
            })}
            <p><a href="#/network">查看请求、Mock 和接入归还事实</a></p>
          </section>}
          {current.debug && <p><a href={"#/debug?" + new URLSearchParams({ workspaceId: workspace, runId: current.runId })}>打开此运行的逐步调试</a></p>}
          <RunTrace key={workspace+":"+current.runId} workspace={workspace} runId={current.runId} online={online} />
          {details?.goals && <GoalTrace goals={details.goals} devices={devices} />}
          <RunQueueSummary run={current} devices={devices} />
          {details ? <>
            {details.deviceRecoveryTargets.map(target => <RecoverRunDevice key={workspace + ":" + target.holdId}
              target={target} device={devices.find(item => item.deviceId === target.deviceId)}
              workspace={workspace} perform={perform} refresh={refresh} />)}
            <RunAssignmentEditor key={workspace + ":" + current.runId} run={current} matrix={details.matrix} attempts={details.attempts}
              devices={devices} sessions={sessions} workspace={workspace} online={online} perform={perform} refresh={refresh}
              updated={value => { setDetails(previous => previous ? { ...previous, run: value } : previous); refresh(); }} />
            <RunCoverageMatrix run={current} matrix={details.matrix} attempts={details.attempts} devices={devices} />
          </> : <p role="status">正在读取固定覆盖单元与原尝试…</p>}
          {details?.attempts
            .filter((attempt) => !attempt.sealedAt)
            .map((attempt) => (
              <div className="check-card" key={attempt.attemptId}>
                <strong>
                  {deviceLabel(devices.find((device) => device.deviceId === attempt.deviceId), attempt.deviceId)}{" "}
                  · 第 {attempt.index + 1} 次尝试
                </strong>
                <span>
                  生命周期：{names[attempt.lifecycle] ?? attempt.lifecycle}
                </span>
                <span>
                  检查{" "}
                  {
                    attempt.checks.filter((check) => check.status === "pass")
                      .length
                  }
                  /{attempt.checks.length}
                </span>
                <span>
                  未确认输入{" "}
                  {
                    attempt.inputs.filter((input) =>
                      input.settlement === "interrupted" || input.settlement === "running",
                    ).length
                  }
                </span>
                <span>
                  待结算资源{" "}
                  {
                    attempt.cleanup.filter(
                      (resource) => resource.status !== "closed",
                    ).length
                  }
                </span>
                <small>
                  执行中的结果尚未封存；停止请求的完成情况以各设备的执行和资源收尾结果为准。
                </small>
              </div>
            ))}
        </>
      )}
    </section>
  );
}
