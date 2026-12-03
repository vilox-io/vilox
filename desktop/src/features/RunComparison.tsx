import { useEffect, useState } from "react";
import { ChevronDown } from "lucide-react";
import { call } from "../bridge";
import { verify } from "../cache";
import { date, json } from "../components/ui";
import { Badge, Menu } from "../ui";
import { ReportDeviceSnapshots } from "./ReportDeviceSnapshots";
import { ReportAppReceipts } from "./ReportAppReceipts";
import { coverageTargetLabel, runStateLabel, runStateTone } from "./LiveRun";
import type { Attempt, CaseResult, CheckResult, NativeInput, Run, RunCellAssignment, RunPlan, RunReport } from "../generated/protocol";
import "../styles/runs.css";

// The run's final input record wins when the same input also appears in an attempt.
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
    record: input.receipt && { outcome: input.receipt.outcome, source: input.receipt.source, terminalBasis: input.receipt.terminalBasis,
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
    // The saved plan keeps the target identity when its result is attached.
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
    version: { definitionHash: report.run.definitionHash,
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
  return <section className="run-compare-identity" aria-label={label + "基本信息"}>
    <details>
      <summary>
        <strong>{label}</strong>
        <span>{report.run.kind === "regression" ? "回归运行" : report.run.kind === "exploration" ? "AI 探索" : "运行"}</span>
        <small>{date(report.sealedAt)}</small>
      </summary>
      <dl className="run-facts-list">
        <div><dt>运行</dt><dd><code>{report.run.runId}</code></dd></div>
        <div><dt>工作区</dt><dd><code>{report.workspaceId}</code></dd></div>
        <div><dt>复跑来源</dt><dd><code>{report.run.sourceRunId ?? "未记录"}</code></dd></div>
        <div><dt>版本</dt><dd><code>{report.run.definitionHash}</code></dd></div>
        <div><dt>平台</dt><dd>{report.run.coverageTargets.map(coverageTargetLabel).join(" / ")}</dd></div>
        <div><dt>结果</dt><dd>{runStateLabel(report.run.verdict?.headline ?? report.run.lifecycle)}</dd></div>
        <div><dt>设备包</dt><dd>本报告未校验设备上的包字节</dd></div>
      </dl>
      <ReportDeviceSnapshots report={report} />
      <details><summary>App 安装记录</summary><ReportAppReceipts report={report} /></details>
      {report.definition && <details><summary>项目与 App 声明</summary><pre>{json(report.definition)}</pre></details>}
    </details>
  </section>;
}
function MatrixConclusion({ cell, report, inputs }: { cell?: ReportCell; report: RunReport; inputs: NativeInput[] }) {
  if (!cell) return <span className="run-muted">此报告没有该单元记录。</span>;
  const row = cell.matrix[0];
  return <div className="run-compare-conclusion">
    <span className="run-compare-state">
      <Badge tone={runStateTone(row?.verdict.headline ?? cell.attempts.at(-1)?.verdict?.headline ?? cell.attempts.at(-1)?.lifecycle ?? "unknown")}>
        {runStateLabel(row?.verdict.headline ?? cell.attempts.at(-1)?.verdict?.headline ?? cell.attempts.at(-1)?.lifecycle ?? "unknown")}
      </Badge>
      <small>{cell.assignment?.deviceId ? cell.assignment.deviceId : row?.deviceId ?? "未分配设备"}</small>
    </span>
    <small>{cell.attempts.length} 次尝试{row?.applicable === false ? " · 不适用" : ""}</small>
    <OriginalAttempts report={report} cell={cell} inputs={inputs} />
  </div>;
}
function OriginalAttempts({ report, cell, inputs }: { report?: RunReport; cell?: ReportCell; inputs: NativeInput[] }) {
  if (!cell?.attempts.length) return <span className="run-muted">没有尝试记录。</span>;
  return <details className="run-compare-attempts">
    <summary>尝试明细</summary>
    {cell.attempts.slice().sort((a, b) => a.index - b.index).map(attempt => <div key={attempt.attemptId}>
      <strong>第 {attempt.index + 1} 次 · {runStateLabel(attempt.verdict?.headline ?? attempt.lifecycle)}</strong>
      <small><code>{attempt.attemptId}</code> · 设备 <code>{attempt.deviceId}</code></small>
      <pre>{json(report ? attemptFacts(report, attempt, inputs) : {
        lifecycle: attempt.lifecycle, verdict: attempt.verdict, checks: attempt.checks, authorFailures: attempt.authorFailures,
      })}</pre>
    </div>)}
  </details>;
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
    <div className="run-compare-head">
      <ReportIdentity report={left} label="报告 A" />
      <ReportIdentity report={right} label="报告 B" />
    </div>
    <p className="run-muted">按单元、平台、运行类别和指定设备对齐；设备变化不改变覆盖单元。</p>
    <div className="run-compare-tests">
      <span>仅 A：{onlyLeftTests.join("、") || "没有"}</span>
      <span>仅 B：{onlyRightTests.join("、") || "没有"}</span>
    </div>
    {(!left.definition || !right.definition) && <p className="run-warning-text">至少一份报告缺少版本清单，测试集合只能按现有记录核对。</p>}
    {(!left.matrix || !right.matrix) && <p className="run-warning-text">至少一份报告缺少结果矩阵，缺失结论保持未知。</p>}
    <div className="run-table-scroll">
      <table className="run-data-table run-compare-table">
        <thead><tr><th>用例 × 平台</th><th>报告 A</th><th>报告 B</th><th>差异</th></tr></thead>
        <tbody>
          {keys.map(key => {
            const a = leftCells.get(key), b = rightCells.get(key), cell = a ?? b!;
            const aFacts = a && cellFacts(left, a, leftInputs), bFacts = b && cellFacts(right, b, rightInputs);
            const differences: string[] = [];
            if (aFacts && bFacts) {
              const fields = [
                ["版本 / 源修订", aFacts.version, bFacts.version],
                ["设备分配", aFacts.assignment, bFacts.assignment],
                ["结果 / 适用性", aFacts.matrix, bFacts.matrix],
                ["尝试", aFacts.attempts.map(item => ({ index: item.index, lifecycle: item.lifecycle, verdict: item.verdict, evidenceComplete: item.evidenceComplete })), bFacts.attempts.map(item => ({ index: item.index, lifecycle: item.lifecycle, verdict: item.verdict, evidenceComplete: item.evidenceComplete }))],
                ["检查", aFacts.attempts.map(item => ({ index: item.index, checks: item.checks })), bFacts.attempts.map(item => ({ index: item.index, checks: item.checks }))],
                ["执行错误", aFacts.attempts.map(item => ({ index: item.index, authorFailures: item.authorFailures })), bFacts.attempts.map(item => ({ index: item.index, authorFailures: item.authorFailures }))],
                ["输入", aFacts.attempts.map(item => ({ index: item.index, inputs: item.inputs })), bFacts.attempts.map(item => ({ index: item.index, inputs: item.inputs }))],
              ] as const;
              for (const [label, aValue, bValue] of fields) if (factKey(aValue) !== factKey(bValue)) differences.push(label);
            }
            return <tr key={key}>
              <th scope="row">
                <strong>{cell.identity?.title ?? cell.cellId}</strong>
                <small>{cell.identity ? coverageTargetLabel(cell.identity) : "平台未知"}</small>
              </th>
              <td><MatrixConclusion cell={a} report={left} inputs={leftInputs} /></td>
              <td><MatrixConclusion cell={b} report={right} inputs={rightInputs} /></td>
              <td>{!a || !b ? <Badge tone="muted">仅 {a ? "A" : "B"}</Badge>
                : !differences.length ? <Badge tone="ok">相同</Badge>
                  : <div className="run-compare-diff"><Badge tone="warn">{differences.length} 项差异</Badge><small>{differences.join("、")}</small></div>}</td>
            </tr>;
          })}
        </tbody>
      </table>
    </div>
    {!keys.length && <p className="run-empty-line">两份报告都没有结果单元。</p>}
    <details className="run-compare-runlevel">
      <summary>运行层准备失败与输入</summary>
      <div className="run-table-scroll"><table className="run-data-table">
        <thead><tr><th>设备</th><th>报告 A</th><th>报告 B</th><th>差异</th></tr></thead>
        <tbody>
          {[...new Set([...left.run.deviceIds, ...right.run.deviceIds,
            ...(left.run.deviceFailures ?? []).map(item => item.deviceId), ...(right.run.deviceFailures ?? []).map(item => item.deviceId),
            ...leftRunInputs.map(input => input.deviceId), ...rightRunInputs.map(input => input.deviceId),
          ])].sort().map(deviceId => {
            const a = { failures: (left.run.deviceFailures ?? []).filter(item => item.deviceId === deviceId).map(item => ({ stage: item.stage, code: item.code, causes: item.causes })), inputs: orderedFacts(leftRunInputs.filter(input => input.deviceId === deviceId).map(inputFacts)) };
            const b = { failures: (right.run.deviceFailures ?? []).filter(item => item.deviceId === deviceId).map(item => ({ stage: item.stage, code: item.code, causes: item.causes })), inputs: orderedFacts(rightRunInputs.filter(input => input.deviceId === deviceId).map(inputFacts)) };
            const matched = left.run.deviceIds.includes(deviceId) && right.run.deviceIds.includes(deviceId);
            return <tr key={deviceId}>
              <th scope="row"><code>{deviceId}</code></th>
              <td><pre>{json(a)}</pre></td>
              <td><pre>{json(b)}</pre></td>
              <td>{!matched ? <Badge tone="muted">未匹配</Badge> : factKey(a) === factKey(b) ? <Badge tone="ok">相同</Badge> : <Badge tone="warn">有差异</Badge>}</td>
            </tr>;
          })}
        </tbody>
      </table></div>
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
      if (!matchesReport(value, workspace, selected)) throw new Error("所选报告未保存或不属于当前工作区。");
      setComparison(value);
    }).catch(cause => { if (active) setError(cause instanceof Error ? cause.message : "所选报告无法读取。"); })
      .finally(() => { if (active) setBusy(false); });
    return () => { active = false; };
  }, [workspace, report.run.runId, report.manifestHash, selected, online, sourceValid, selectedEligible]);
  return <section className="run-comparison" aria-label="报告对照">
    <div className="run-comparison-head">
      <div>
        <h2>报告对照</h2>
        <small>并列查看同工作区的两份报告，不把旧报告当作正确基线。</small>
      </div>
      <Menu
        ariaLabel="选择对照报告"
        trigger={<><span>{selected ? selected : "选择报告 B"}</span><ChevronDown size={16} strokeWidth={1.75} /></>}
        items={eligible.length
          ? eligible.map(run => ({ label: `${run.runId} · ${runStateLabel(run.verdict?.headline ?? run.lifecycle)}`, onSelect: () => setSelected(run.runId) }))
          : [{ label: "没有另一份已结束报告", onSelect: () => {}, disabledReason: "没有可对照的报告" }]}
      />
    </div>
    {!sourceValid ? <p className="run-warning-text" role="alert">当前报告未结束或不属于当前工作区，不能参与对照。</p> : <>
      {!eligible.length && <p className="run-empty-line">当前没有另一份已结束报告。</p>}
      {!online && <p className="run-muted">引擎未连接，暂不能读取另一份报告。</p>}
      {busy && <p className="run-muted" role="status">正在读取并校验报告…</p>}
      {error && <p className="run-warning-text" role="alert">{error}</p>}
      {comparison && comparison.run.runId === selected && selectedEligible && <ComparedReports left={report} right={comparison} />}
    </>}
  </section>;
}
