import { useEffect, useMemo, useState } from "react";
import {
  type RunCell,
  type RunGet,
  type RunSummary,
  caseFileName,
  cellKey,
  deviceName,
  formatDuration,
  getRun,
  runDuration,
} from "../run-submission";
import { Badge, Button, Dialog, EmptyState, Field, Select, Skeleton } from "../ui";
import { RunStatusBadge, countCells } from "./LiveRun";

type ComparisonCell = {
  caseId: string;
  deviceId: string;
  left?: RunCell;
  right?: RunCell;
};

function cellsOf(value: RunGet | null) {
  return value?.matrix ?? [];
}

function attemptsLabel(cell: RunCell) {
  if (!cell.attempts || cell.attempts <= 1) return "";
  return `${cell.passedAttempts ?? 0}/${cell.attempts} 通过`;
}

function evidenceLabel(cell: RunCell) {
  return cell.evidenceIncomplete ? "证据不完整" : "";
}

function changedResult({ left, right }: ComparisonCell) {
  return left?.status !== right?.status || left?.reason !== right?.reason ||
    left?.attempts !== right?.attempts || left?.passedAttempts !== right?.passedAttempts ||
    Boolean(left?.evidenceIncomplete) !== Boolean(right?.evidenceIncomplete);
}

function ComparisonSummary({ label, value }: { label: string; value: RunGet }) {
  const counts = countCells(value.matrix);
  const cleanup = value.run.cleanupErrors?.length ?? 0;
  const facts = [
    `${counts.passed} 通过`, `${counts.failed} 失败`,
    counts.unstable && `${counts.unstable} 不稳定`,
    counts.blocked && `${counts.blocked} 环境阻塞`,
    counts.interrupted && `${counts.interrupted} 已中断`,
    counts.evidenceIncomplete && `${counts.evidenceIncomplete} 格证据不完整`,
    cleanup && `${cleanup} 项清理异常`,
    formatDuration(runDuration(value.run, value.result)),
  ];
  return (
    <div>
      <span>{label}</span>
      <RunStatusBadge status={value.run.status} />
      <small>{facts.filter(Boolean).join(" · ")}</small>
    </div>
  );
}

function ComparisonSide({ cell }: { cell?: RunCell }) {
  if (!cell) return <span>—</span>;
  const attempts = attemptsLabel(cell);
  const evidence = evidenceLabel(cell);
  return (
    <div className="s4-compare-cell">
      <RunStatusBadge status={cell.status} reason={cell.reason} />
      {attempts && <small>{attempts}</small>}
      {evidence && <Badge tone="warn">{evidence}</Badge>}
    </div>
  );
}

export function RunComparison({
  open,
  onClose,
  workspace,
  runs,
  currentRunId,
}: {
  open: boolean;
  onClose: () => void;
  workspace: string;
  runs: RunSummary[];
  currentRunId: string;
}) {
  const [leftId, setLeftId] = useState(currentRunId);
  const [rightId, setRightId] = useState("");
  const [left, setLeft] = useState<RunGet | null>(null);
  const [right, setRight] = useState<RunGet | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open) return;
    const first = currentRunId || runs[0]?.runId || "";
    const second = runs.find(run => run.runId !== first)?.runId ?? first;
    setLeftId(first);
    setRightId(second);
  }, [open, currentRunId, runs]);

  useEffect(() => {
    if (!open || !workspace || !leftId || !rightId) return;
    let active = true;
    setLoading(true);
    setError("");
    void Promise.all([getRun(workspace, leftId), getRun(workspace, rightId)])
      .then(([leftValue, rightValue]) => {
        if (!active) return;
        setLeft(leftValue);
        setRight(rightValue);
      })
      .catch(reason => active && setError(reason instanceof Error ? reason.message : "运行详情读取失败"))
      .finally(() => active && setLoading(false));
    return () => {
      active = false;
    };
  }, [open, workspace, leftId, rightId]);

  const rows = useMemo(() => {
    const map = new Map<string, ComparisonCell>();
    const add = (cell: RunCell, side: "left" | "right") => {
      const key = cellKey(cell.caseId, cell.deviceId);
      const current = map.get(key) ?? { caseId: cell.caseId, deviceId: cell.deviceId };
      current[side] = cell;
      map.set(key, current);
    };
    for (const cell of cellsOf(left)) add(cell, "left");
    for (const cell of cellsOf(right)) add(cell, "right");
    return [...map.values()].sort((a, b) => {
      return Number(changedResult(b)) - Number(changedResult(a)) ||
        a.caseId.localeCompare(b.caseId, "zh-CN") ||
        a.deviceId.localeCompare(b.deviceId, "zh-CN");
    });
  }, [left, right]);

  const devices = [...(left?.run.snapshot?.devices ?? []), ...(right?.run.snapshot?.devices ?? [])];

  return (
    <Dialog
      open={open}
      onClose={onClose}
      title="比较运行"
      footer={<Button variant="secondary" onClick={onClose}>关闭</Button>}
    >
      <div className="s4-compare">
        <div className="s4-compare-controls">
          <Field label="运行 A">
            <Select value={leftId} onChange={event => setLeftId(event.target.value)}>
              {runs.map(run => (
                <option value={run.runId} key={run.runId}>
                  {run.runId.slice(0, 12)} · {run.cases?.length ?? 0} 个用例
                </option>
              ))}
            </Select>
          </Field>
          <Field label="运行 B">
            <Select value={rightId} onChange={event => setRightId(event.target.value)}>
              {runs.map(run => (
                <option value={run.runId} key={run.runId}>
                  {run.runId.slice(0, 12)}
                </option>
              ))}
            </Select>
          </Field>
        </div>

        {loading ? (
          <Skeleton lines={7} />
        ) : error ? (
          <p className="s4-inline-error" role="alert">{error}</p>
        ) : !left || !right ? (
          <EmptyState title="没有可比较的运行" description="至少需要两次运行记录。" />
        ) : (
          <>
            <div className="s4-compare-summary">
              <ComparisonSummary label="运行 A" value={left} />
              <ComparisonSummary label="运行 B" value={right} />
            </div>
            <div className="s4-table-scroll">
              <table className="ui-table s4-compare-table">
                <thead>
                  <tr>
                    <th scope="col">用例</th>
                    <th scope="col">设备</th>
                    <th scope="col">A</th>
                    <th scope="col">B</th>
                    <th scope="col">变化</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map(row => {
                    const changed = changedResult(row);
                    return (
                      <tr key={cellKey(row.caseId, row.deviceId)}>
                        <td>{row.left?.title || row.right?.title || caseFileName(row.caseId)}</td>
                        <td>{deviceName(row.deviceId, devices)}</td>
                        <td><ComparisonSide cell={row.left} /></td>
                        <td><ComparisonSide cell={row.right} /></td>
                        <td>{changed ? <Badge tone="warn">变化</Badge> : <span className="s4-muted">相同</span>}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </>
        )}
      </div>
    </Dialog>
  );
}
