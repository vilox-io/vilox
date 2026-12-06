import { useEffect, useMemo, useState } from "react";
import {
  type DeviceLike,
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
  return value?.result?.cells ?? [];
}

export function RunComparison({
  open,
  onClose,
  workspace,
  runs,
  currentRunId,
  devices,
}: {
  open: boolean;
  onClose: () => void;
  workspace: string;
  runs: RunSummary[];
  currentRunId: string;
  devices: readonly DeviceLike[];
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
      const aChanged = a.left?.status !== a.right?.status ? 1 : 0;
      const bChanged = b.left?.status !== b.right?.status ? 1 : 0;
      return bChanged - aChanged ||
        a.caseId.localeCompare(b.caseId, "zh-CN") ||
        a.deviceId.localeCompare(b.deviceId, "zh-CN");
    });
  }, [left, right]);

  const leftCounts = countCells(cellsOf(left));
  const rightCounts = countCells(cellsOf(right));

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
              <div>
                <span>运行 A</span>
                <RunStatusBadge status={left.run.status} />
                <small>{leftCounts.passed} 通过 · {leftCounts.failed} 失败 · {formatDuration(runDuration(left.run, left.result ?? null))}</small>
              </div>
              <div>
                <span>运行 B</span>
                <RunStatusBadge status={right.run.status} />
                <small>{rightCounts.passed} 通过 · {rightCounts.failed} 失败 · {formatDuration(runDuration(right.run, right.result ?? null))}</small>
              </div>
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
                    const changed = row.left?.status !== row.right?.status;
                    return (
                      <tr key={cellKey(row.caseId, row.deviceId)}>
                        <td>{row.left?.title || row.right?.title || caseFileName(row.caseId)}</td>
                        <td>{deviceName(row.deviceId, devices)}</td>
                        <td>{row.left ? <RunStatusBadge status={row.left.status} /> : "—"}</td>
                        <td>{row.right ? <RunStatusBadge status={row.right.status} /> : "—"}</td>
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
