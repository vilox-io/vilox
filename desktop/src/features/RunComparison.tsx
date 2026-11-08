import { useEffect, useState } from "react";
import { call } from "../bridge";
import { verify } from "../cache";
import { date, json } from "../components/ui";
import { ReportDeviceSnapshots } from "./ReportDeviceSnapshots";
import { ReportAppReceipts } from "./ReportAppReceipts";
import { coverageTargetLabel } from "./LiveRun";
import type { Attempt, CaseResult, CheckResult, NativeInput, Run, RunCellAssignment, RunPlan, RunReport } from "../generated/protocol";

// The run ledger's final fact wins when the same input also appears in an attempt.
export function reportNativeInputs(report: RunReport) {
  const inputs = new Map<string, NativeInput>();
  for (const attempt of report.attempts)
    for (const input of attempt.inputs) inputs.set(input.inputId, input);
  for (const input of report.nativeInputs) inputs.set(input.inputId, input);
  return [...inputs.values()].sort((a, b) =>
    a.createdAt === b.createdAt ? a.inputId.localeCompare(b.inputId) : a.createdAt.localeCompare(b.createdAt));
}

// Object property order is not a report difference. Array order is retained
// except where the owning identity explicitly aligns checks or attempts below.
function factKey(value: unknown): string {
  if (Array.isArray(value)) return "[" + value.map(factKey).join(",") + "]";
  if (value && typeof value === "object") return "{" + Object.entries(value).filter(([, item]) => item !== undefined)
    .sort(([a], [b]) => a.localeCompare(b)).map(([key, item]) => JSON.stringify(key) + ":" + factKey(item)).join(",") + "}";
  return JSON.stringify(value) ?? "null";
}
function orderedFacts(values: unknown[]) { return values.sort((a, b) => factKey(a).localeCompare(factKey(b))); }
function checkFacts(check: CheckResult) {
  const assertion = check.assertion;
  return {
    obligationId: check.obligationId, required: check.required, source: check.source, method: check.method,
    sourceStrength: check.sourceStrength, status: check.status, notRunReason: check.notRunReason,
    afterUnknownInput: check.afterUnknownInput, message: check.message,
    assertion: assertion && {
      state: assertion.state, reason: assertion.reason,
      ui: assertion.ui && { selector: assertion.ui.selector, matcher: assertion.ui.matcher, expected: assertion.ui.expected, timeoutMs: assertion.ui.timeoutMs },
      network: assertion.network, backend: assertion.backend, value: assertion.value, agent: assertion.agent, networkRequest: assertion.networkRequest,
      visual: assertion.visual && { baseline: assertion.visual.baseline, hash: assertion.visual.hash },
      web: assertion.web && { selector: assertion.web.selector, matcher: assertion.web.matcher, expected: assertion.web.expected, timeoutMs: assertion.web.timeoutMs, negated: assertion.web.negated },
    },
  };
}
function inputFacts(input: NativeInput) {
  return {
    operation: input.operation, studioState: input.studioState, settlement: input.settlement,
    certaintyMode: input.certaintyMode, partial: input.partial, errorCode: input.errorCode, diagnostic: input.diagnostic,
    receipt: input.receipt && { outcome: input.receipt.outcome, source: input.receipt.source, terminalBasis: input.receipt.terminalBasis,
      partial: input.receipt.partial, activeContact: input.receipt.activeContact },
    execution: input.execution && { status: input.execution.status, code: input.execution.code, partial: input.execution.partial,
      act: input.execution.act && { effect: input.execution.act.effect, failure: input.execution.act.failure } },
  };
}
function inputAttempt(report: RunReport, input: NativeInput) {
  return report.nativeInputOrigins.find(origin => origin.inputId === input.inputId)?.attemptId ?? input.attemptId;
}
function attemptFacts(report: RunReport, attempt: Attempt, inputs: NativeInput[]) {
  return {
    index: attempt.index, lifecycle: attempt.lifecycle, verdict: attempt.verdict, evidenceComplete: attempt.evidenceComplete,
    checks: orderedFacts(attempt.checks.map(checkFacts)),
    authorFailures: attempt.authorFailures?.map(failure => ({ stage: failure.stage, index: failure.index,
      code: failure.code, causeCode: failure.causeCode, diagnosticsTruncated: failure.diagnosticsTruncated })),
    inputs: orderedFacts(inputs.filter(input => inputAttempt(report, input) === attempt.attemptId).map(inputFacts)),
  };
}
type ReportCell = {
  cellId: string;
  identity?: RunPlan["cells"][number];
  assignment?: RunCellAssignment;
  matrix: CaseResult[];
  attempts: Attempt[];
};
function reportCells(report: RunReport) {
  const cells = new Map<string, ReportCell>();
  function cell(cellId: string) {
    let value = cells.get(cellId);
    if (!value) { value = { cellId, matrix: [], attempts: [] }; cells.set(cellId, value); }
    return value;
  }
  for (const planned of report.executionPlan?.cells ?? []) cell(planned.cellId).identity = planned;
  for (const row of report.matrix ?? []) {
    const value = cell(row.cellId);
    // The frozen plan keeps the target identity when its result is attached.
    value.identity ??= row;
    value.matrix.push(row);
  }
  for (const assignment of report.run.assignments) cell(assignment.cellId).assignment = assignment;
  for (const attempt of report.attempts) cell(attempt.cellId).attempts.push(attempt);
  return new Map([...cells.values()].map(value => [
    JSON.stringify([value.cellId, value.identity?.platform, value.identity?.runtimeKind, value.identity?.requiredDeviceId]), value,
  ]));
}
function cellFacts(report: RunReport, cell: ReportCell, inputs: NativeInput[]) {
  return {
    definition: { definitionHash: report.run.definitionHash,
      manifest: report.definition?.manifest.filter(test => test.testId === cell.identity?.testId) },
    assignment: cell.assignment && { deviceId: cell.assignment.deviceId, state: cell.assignment.state,
      assignmentRevision: cell.assignment.assignmentRevision, reason: cell.assignment.reason },
    matrix: orderedFacts(cell.matrix.map(row => ({ cellId: row.cellId, testId: row.testId,
      platform: row.platform, runtimeKind: row.runtimeKind, requiredDeviceId: row.requiredDeviceId, deviceId: row.deviceId,
      title: row.title, status: row.status, applicable: row.applicable, verdict: row.verdict,
      preparationFailure: row.preparationFailure && { stage: row.preparationFailure.stage, code: row.preparationFailure.code, causes: row.preparationFailure.causes } }))),
    attempts: cell.attempts.slice().sort((a, b) => a.index - b.index).map(attempt => attemptFacts(report, attempt, inputs)),
  };
}
function matchesReport(report: RunReport, workspace: string, runId: string) {
  return report.workspaceId === workspace && report.run.workspaceId === workspace && report.run.runId === runId &&
    !!report.sealedAt && !!report.run.sealedAt && report.nativeScope.workspaceId === workspace && report.nativeScope.runId === runId;
}
function ReportIdentity({ report, label }: { report: RunReport; label: string }) {
  return <section aria-label={label + "原始身份"}>
    <h3>{label} · 原报告</h3>
    <dl>
      <dt>运行 / 种类</dt><dd><code>{report.run.runId}</code> · {report.run.kind}</dd>
      <dt>工作区</dt><dd><code>{report.workspaceId}</code></dd>
      <dt>显式复跑来源</dt><dd><code>{report.run.sourceRunId ?? "未记录来源"}</code>；此关联不证明修复成功、因果或定义等价。</dd>
      <dt>定义</dt><dd><code>{report.run.definitionHash}</code></dd>
      <dt>固定覆盖目标 / 单元</dt><dd>{report.run.coverageTargets.map(coverageTargetLabel).join(" / ")} · {report.run.assignments.length} 个单元，分配版本 {report.run.assignmentRevision}。候选设备数量不改变覆盖分母。</dd>
      <dt>封存 / 清单</dt><dd>{date(report.sealedAt)} · <code>{report.manifestHash}</code></dd>
      <dt>原运行结论</dt><dd><pre>{json(report.run.verdict ?? { result: "原报告未提供结论" })}</pre></dd>
      <dt>设备包字节 / App 版本</dt><dd>仍未验证。开始时已有的 Engine 安装历史见下方面板，缺项保持未记录。</dd>
    </dl>
    <ReportDeviceSnapshots report={report} />
    <details><summary>开始时已有的 Engine 安装历史（包字节未验证）</summary><ReportAppReceipts report={report} /></details>
    <details><summary>原定义项目、App 声明与环境快照</summary>
      {report.definition ? <><p>App 声明不证明实际安装包版本。</p><pre>{json(report.definition)}</pre></>
        : <p>此报告未提供定义快照；项目、App 声明与环境未知。</p>}
    </details>
  </section>;
}
function MatrixConclusion({ cell }: { cell?: ReportCell }) {
  if (!cell) return <p>未匹配：此报告没有该 cellId 与平台类别的记录。</p>;
  return <>
    {cell.assignment ? <>
      <p>原分配状态：{cell.assignment.state} · 设备：{cell.assignment.deviceId ? <code>{cell.assignment.deviceId}</code> : "未分配设备"} · 分配版本 {cell.assignment.assignmentRevision}。</p>
      {cell.assignment.reason && <p>原分配原因：{cell.assignment.reason}</p>}
    </> : <p>原分配记录缺失，设备归属未知；此单元仍保留。</p>}
    {!cell.matrix.length && <p>原矩阵记录缺失，结论未知；下方尝试记录不替代矩阵结论。</p>}
    {cell.matrix.map((row, index) => <div key={index}>
      <p>{row.title} · 原状态：{row.status} · 原结论：{row.verdict.headline}</p>
      <p>适用性：{row.applicable ? "适用" : "不适用"} · 原矩阵设备：{row.deviceId ? <code>{row.deviceId}</code> : "未分配设备"}</p>
      <details><summary>原矩阵记录</summary><pre>{json(row)}</pre></details>
    </div>)}
    <p>原尝试记录：{cell.attempts.length} 次。</p>
  </>;
}
function OriginalAttempts({ report, cell, inputs }: { report: RunReport; cell?: ReportCell; inputs: NativeInput[] }) {
  if (!cell?.attempts.length) return <p>未提供该覆盖单元的尝试记录；检查、错误及输入结算未知。</p>;
  return <>{cell.attempts.slice().sort((a, b) => a.index - b.index).map(attempt => <details key={attempt.attemptId}>
    <summary>原第 {attempt.index + 1} 次尝试 · {attempt.attemptId}</summary>
    <p>原尝试设备：<code>{attempt.deviceId}</code> · 分配版本 {attempt.assignmentRevision} · 单元 <code>{attempt.cellId}</code></p>
    <p>原尝试开始会话：<code>{attempt.sessionIdAtStart ?? "未记录"}</code> · 原 epoch：<code>{attempt.epochAtStart ?? "未记录"}</code>。只并列原记录，不据此推断修复或因果。</p>
    <p>原检查/错误/输入结算（保留原结论，不据此重算结果）：</p>
    {!attempt.checks.length && <p>原检查列表为空；没有可对照的检查结论。</p>}
    {attempt.authorFailures === undefined && <p>原报告未提供作者错误列表，不据此推断没有错误。</p>}
    {!inputs.some(input => inputAttempt(report, input) === attempt.attemptId) && <p>原报告未提供该次尝试的输入记录，输入结算未知。</p>}
    <pre>{json(attemptFacts(report, attempt, inputs))}</pre>
    <details><summary>原检查断言与证据引用</summary><pre>{json(attempt.checks)}</pre></details>
    <details><summary>原输入身份与回执</summary><pre>{json(inputs.filter(input => inputAttempt(report, input) === attempt.attemptId).map(input => ({
      inputId: input.inputId, attemptId: inputAttempt(report, input), deviceId: input.deviceId,
      createdAt: input.createdAt, finishedAt: input.finishedAt, ...inputFacts(input),
    })))}</pre></details>
  </details>)}</>;
}
function ComparedReports({ left, right }: { left: RunReport; right: RunReport }) {
  const leftCells = reportCells(left), rightCells = reportCells(right);
  const keys = [...new Set([...leftCells.keys(), ...rightCells.keys()])].sort();
  const leftInputs = reportNativeInputs(left), rightInputs = reportNativeInputs(right);
  const testIds = (report: RunReport, cells: Map<string, ReportCell>) => new Set([
    ...(report.definition?.manifest.map(test => test.testId) ?? []),
    ...[...cells.values()].flatMap(cell => cell.identity ? [cell.identity.testId] : []),
    ...report.attempts.map(attempt => attempt.testId),
  ]);
  const leftTests = testIds(left, leftCells), rightTests = testIds(right, rightCells);
  const onlyLeftTests = [...leftTests].filter(testId => !rightTests.has(testId));
  const onlyRightTests = [...rightTests].filter(testId => !leftTests.has(testId));
  const unassigned = (report: RunReport, inputs: NativeInput[]) => inputs.filter(input => !inputAttempt(report, input));
  const leftRunInputs = unassigned(left, leftInputs), rightRunInputs = unassigned(right, rightInputs);
  return <>
    <div className="table-scroll"><table><thead><tr><th>报告 A（当前报告）</th><th>报告 B（所选报告）</th></tr></thead><tbody><tr>
      <td><ReportIdentity report={left} label="报告 A" /></td><td><ReportIdentity report={right} label="报告 B" /></td>
    </tr></tbody></table></div>
    <p>按原 cellId + 平台 + 运行类别 + 固定指定设备对齐；固定指定设备与实际分配设备分别保留，设备分配变化不改变覆盖单元。相同 cellId 只用于连接原记录，不证明定义或业务语义等价；定义与源修订差异另列。</p>
    <p>仅报告 A 出现的测试：{onlyLeftTests.length ? onlyLeftTests.join("、") : "当前已提供记录中没有"}。仅报告 B 出现的测试：{onlyRightTests.length ? onlyRightTests.join("、") : "当前已提供记录中没有"}。</p>
    {(!left.definition || !right.definition) && <p className="warning-text">至少一份报告未提供定义清单；测试集合只能据现有矩阵/尝试记录核对，缺失不证明没有其他测试。</p>}
    <p className="muted">差异字段包含定义与源修订、原分配、原矩阵、按原尝试序号对齐的检查/结构化错误，以及按操作与结算字段对照的输入。各次生成的请求与证据 ID、时间不作为结果差异；原检查证据、输入身份与时序仍可展开查看。</p>
    {(!left.matrix || !right.matrix) && <p className="warning-text">至少一份报告缺少原矩阵；固定计划、分配和尝试中出现的单元仍列出，缺失结论保持未知。</p>}
    <div className="table-scroll"><table><thead><tr><th>测试 × 固定覆盖目标</th><th>报告 A 原结论</th><th>报告 B 原结论</th><th>所比较原事实</th></tr></thead><tbody>
      {keys.map(key => {
        const a = leftCells.get(key), b = rightCells.get(key), cell = a ?? b!;
        const aFacts = a && cellFacts(left, a, leftInputs), bFacts = b && cellFacts(right, b, rightInputs);
        const differences: string[] = [];
        if (aFacts && bFacts) {
          const fields = [
            ["定义 / 源修订", aFacts.definition, bFacts.definition],
            ["原设备分配", aFacts.assignment, bFacts.assignment],
            ["原矩阵结论 / 适用性", aFacts.matrix, bFacts.matrix],
            ["原尝试阶段 / 结论 / 证据完整性", aFacts.attempts.map(item => ({ index: item.index, lifecycle: item.lifecycle, verdict: item.verdict, evidenceComplete: item.evidenceComplete })), bFacts.attempts.map(item => ({ index: item.index, lifecycle: item.lifecycle, verdict: item.verdict, evidenceComplete: item.evidenceComplete }))],
            ["原检查", aFacts.attempts.map(item => ({ index: item.index, checks: item.checks })), bFacts.attempts.map(item => ({ index: item.index, checks: item.checks }))],
            ["原结构化错误", aFacts.attempts.map(item => ({ index: item.index, authorFailures: item.authorFailures })), bFacts.attempts.map(item => ({ index: item.index, authorFailures: item.authorFailures }))],
            ["原输入结算", aFacts.attempts.map(item => ({ index: item.index, inputs: item.inputs })), bFacts.attempts.map(item => ({ index: item.index, inputs: item.inputs }))],
          ] as const;
          for (const [label, aValue, bValue] of fields) if (factKey(aValue) !== factKey(bValue)) differences.push(label);
        }
        return <tr key={key}>
          <th><code>{cell.cellId}</code>{cell.identity ? <><p>{cell.identity.title} · <code>{cell.identity.testId}</code></p><p>{coverageTargetLabel(cell.identity)}</p></> : <p>原计划与矩阵身份缺失；测试及平台类别未知，单元仍保留。</p>}</th>
          <td><MatrixConclusion cell={a} /><OriginalAttempts report={left} cell={a} inputs={leftInputs} /></td>
          <td><MatrixConclusion cell={b} /><OriginalAttempts report={right} cell={b} inputs={rightInputs} /></td>
          <td>{!a || !b ? "未匹配：仅在报告 " + (a ? "A" : "B") + " 中出现" : !differences.length ? "所比较原事实相同；缺失项仍未知" : <>
            <p>存在原事实差异：</p><ul>{differences.map(label => <li key={label}>{label}</li>)}</ul>
          </>}</td>
        </tr>;
      })}
    </tbody></table></div>
    {!keys.length && <p>两份报告均未提供覆盖单元记录；没有可对齐的测试结论。</p>}
    <details><summary>运行层准备失败与输入结算（不归入单个测试）</summary>
      <p>只比较相同设备的原记录；其他设备明确未匹配。</p>
      <div className="table-scroll"><table><thead><tr><th>设备</th><th>报告 A</th><th>报告 B</th><th>所比较原事实</th></tr></thead><tbody>
        {[...new Set([...left.run.deviceIds, ...right.run.deviceIds,
          ...(left.run.deviceFailures ?? []).map(item => item.deviceId), ...(right.run.deviceFailures ?? []).map(item => item.deviceId),
          ...leftRunInputs.map(input => input.deviceId), ...rightRunInputs.map(input => input.deviceId),
        ])].sort().map(deviceId => {
          const a = { failures: (left.run.deviceFailures ?? []).filter(item => item.deviceId === deviceId).map(item => ({ stage: item.stage, code: item.code, causes: item.causes })), inputs: orderedFacts(leftRunInputs.filter(input => input.deviceId === deviceId).map(inputFacts)) };
          const b = { failures: (right.run.deviceFailures ?? []).filter(item => item.deviceId === deviceId).map(item => ({ stage: item.stage, code: item.code, causes: item.causes })), inputs: orderedFacts(rightRunInputs.filter(input => input.deviceId === deviceId).map(inputFacts)) };
          const matched = left.run.deviceIds.includes(deviceId) && right.run.deviceIds.includes(deviceId);
          return <tr key={deviceId}><th><code>{deviceId}</code></th><td><pre>{json(a)}</pre></td><td><pre>{json(b)}</pre></td><td>{!matched ? "设备未匹配" : factKey(a) === factKey(b) ? "所比较原事实相同" : "所比较原事实有差异"}</td></tr>;
        })}
      </tbody></table></div>
      <p className="muted">没有记录只表示报告未提供相应事实，不证明准备、输入或业务已通过。</p>
    </details>
  </>;
}

export function RunComparison({ workspace, report, runs, online }: { workspace: string; report: RunReport; runs: Run[]; online: boolean }) {
  const [selected, setSelected] = useState("");
  const [comparison, setComparison] = useState<RunReport>();
  const [busy, setBusy] = useState(false), [error, setError] = useState("");
  const eligible = runs.filter(run => run.workspaceId === workspace && !!run.sealedAt && run.runId !== report.run.runId);
  const sourceValid = matchesReport(report, workspace, report.run.runId);
  const selectedEligible = eligible.some(run => run.runId === selected);
  useEffect(() => {
    let active = true;
    setComparison(undefined); setError(""); setBusy(false);
    if (!online || !sourceValid || !selectedEligible) return;
    setBusy(true);
    void call("report.get", workspace, { runId: selected }).then(verify).then(value => {
      if (!active) return;
      if (!matchesReport(value, workspace, selected)) throw new Error("所选报告未封存或身份与当前工作区不一致，未纳入对照。");
      setComparison(value);
    }).catch(cause => { if (active) setError(cause instanceof Error ? cause.message : "所选封存报告无法读取。"); })
      .finally(() => { if (active) setBusy(false); });
    return () => { active = false; };
  }, [workspace, report.run.runId, report.manifestHash, selected, online, sourceValid, selectedEligible]);
  return <section className="panel" aria-label="封存报告对照">
    <h2>封存报告对照</h2>
    <p>选择同工作区另一份已封存报告并列核对。A、B 都保留各自原始结论；选择旧报告不会将它批准为正确基线。</p>
    {!sourceValid ? <p role="alert">当前报告未封存或不属于当前工作区，不能参与对照。</p> : <>
      <label>报告 B<select aria-label="选择另一份已封存报告" value={selected} disabled={!online || !eligible.length} onChange={event => { setSelected(event.target.value); setComparison(undefined); setError(""); }}>
        <option value="">选择已封存报告</option>
        {eligible.map(run => <option key={run.runId} value={run.runId}>{run.runId} · {run.kind} · {date(run.sealedAt)}</option>)}
      </select></label>
      {!eligible.length && <p>当前清单没有同工作区的另一份已封存报告。</p>}
      {!online && <p>执行引擎连接尚未就绪，暂不能读取另一份封存报告；当前报告仍可正常阅读。</p>}
      {busy && <p role="status">正在读取并校验所选封存报告…</p>}
      {error && <p role="alert">{error}</p>}
      {comparison && comparison.run.runId === selected && selectedEligible && <ComparedReports left={report} right={comparison} />}
    </>}
  </section>;
}
