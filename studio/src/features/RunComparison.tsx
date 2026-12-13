import { useEffect, useMemo, useState } from "react";
import {
  type RunCell, type RunGet, type RunSummary, caseFileName, deviceName,
  formatDuration, getRun, cellKey, needsRerun, runDuration, runStartedAt,
} from "../run-submission";
import { runStatus } from "../studio-state";
import {
  Badge, Button, Dialog, EmptyState, Field, Select, Skeleton, Switch, Table,
  type BadgeTone, type TableColumn,
} from "../ui";
import { RunStatusBadge, countCells } from "./LiveRun";
import "./RunComparison.css";

type Change = { label: string; tone: BadgeTone };
type CleanupError = NonNullable<RunGet["run"]["cleanupErrors"]>[number];
type Row = { id: string; deviceId: string; left?: RunCell; right?: RunCell; changes: Change[] };
// History arrives in descending order. A rerun compares with its parent by default.
function preferredLeft(runs: RunSummary[], rightId: string) {
  const index = runs.findIndex(run => run.runId === rightId);
  const parent = runs[index]?.rerunOf;
  if (parent && runs.some(run => run.runId === parent)) return parent;
  return runs[index + 1]?.runId ?? runs[index - 1]?.runId ?? "";
}

function tail(runId: string) {
  return runId.split("-").filter(Boolean).at(-1) ?? runId.slice(-8);
}

function timeLabel(value?: string) {
  if (!value) return "—";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? "—" : date.toLocaleString("zh-CN", { hour12: false });
}

function optionLabel(run: RunSummary) {
  return `${timeLabel(runStartedAt(run))} · ${runStatus(run.status).label} · #${tail(run.runId)}`;
}

function cellPath(cell: RunCell) {
  return cell.casePath || cell.caseId.split("#", 1)[0];
}

function cellTitle(cell: RunCell) {
  return cell.title || caseFileName(cellPath(cell));
}

function cellNameFacts(cell: RunCell) {
  return `${cellTitle(cell)}\u0000${cellPath(cell)}`;
}

function previousName(left?: RunCell, right?: RunCell) {
  if (!left || !right || cellNameFacts(left) === cellNameFacts(right)) return "";
  const previousFile = caseFileName(cellPath(left));
  const currentFile = caseFileName(cellPath(right));
  if (cellTitle(left) === cellTitle(right)) return `原 ${previousFile}`;
  if (previousFile === currentFile) return `原 ${cellTitle(left)}`;
  return `原 ${cellTitle(left)} · ${previousFile}`;
}

function changesFor(left?: RunCell, right?: RunCell): Change[] {
  const changes: Change[] = [];
  const add = (label: string, tone: BadgeTone) => changes.push({ label, tone });
  if (!left && right) {
    const attention = needsRerun(right.status);
    add(right.status === "failed" ? "新增失败" : attention
      ? `新增${runStatus(right.status).label}` : "新增结果格",
    right.status === "failed" ? "err" : attention ? "warn" : "info");
    if (right.evidenceIncomplete) add("新增缺证", "warn");
    return changes;
  }
  if (left && !right) return [{ label: "结果格移除", tone: "muted" }];
  if (!left || !right) return changes;
  if (left.status !== right.status) {
    if (right.status === "failed") add("新增失败", "err");
    else if (right.status === "passed" && needsRerun(left.status)) add("业务恢复", "ok");
    else add("状态变化", "info");
  } else if (left.reason !== right.reason || left.failedStep !== right.failedStep) {
    add("失败原因或步骤变化", "warn");
  } else if (left.attempts !== right.attempts || left.passedAttempts !== right.passedAttempts) {
    add("尝试变化", "info");
  }
  if (Boolean(left.evidenceIncomplete) !== Boolean(right.evidenceIncomplete)) {
    add(right.evidenceIncomplete ? "新增缺证" : "证据恢复", right.evidenceIncomplete ? "warn" : "ok");
  }
  if (cellNameFacts(left) !== cellNameFacts(right)) add("改名", "muted");
  return changes;
}

function cleanupKey(error: CleanupError) {
  return `${error.deviceId}\u0000${error.resource}\u0000${error.code}`;
}

function cleanupDelta(left: RunGet | null, right: RunGet | null) {
  const previous = new Map((left?.run.cleanupErrors ?? []).map(error => [cleanupKey(error), error]));
  const current = new Map((right?.run.cleanupErrors ?? []).map(error => [cleanupKey(error), error]));
  const ordered = (values: IterableIterator<CleanupError>) =>
    [...values].sort((a, b) => cleanupKey(a).localeCompare(cleanupKey(b)));
  return {
    added: ordered(current.values()).filter(error => !previous.has(cleanupKey(error))),
    removed: ordered(previous.values()).filter(error => !current.has(cleanupKey(error))),
  };
}

function cleanupResourceLabel(resource: CleanupError["resource"]) {
  if (resource === "webview") return "WebView";
  if (resource === "capture") return "抓包";
  return "App";
}

function Summary({ side, detail }: { side: string; detail: RunGet }) {
  const counts = countCells(detail.matrix);
  const errors = detail.run.cleanupErrors?.length ?? 0;
  return <div>
    <Badge tone="muted">{side}</Badge>
    <RunStatusBadge status={detail.run.status} />
    <span>{counts.passed}/{detail.matrix.length} 通过</span>
    {counts.evidenceIncomplete > 0 && <span>{counts.evidenceIncomplete} 格缺证</span>}
    {errors > 0 && <span>{errors} 项清理异常</span>}
    <span>{formatDuration(runDuration(detail.run, detail.result))}</span>
  </div>;
}

function RunPicker(props: {
  label: string;
  value: string;
  runs: RunSummary[];
  disabled: boolean;
  excluded?: string;
  onChange: (value: string) => void;
}) {
  const { label, value, runs, disabled, excluded, onChange } = props;
  return <Field label={label}>
    <Select className="rc-select" value={value} disabled={disabled}
      title={runs.find(run => run.runId === value)?.runId}
      onChange={event => onChange(event.target.value)}>
      {!runs.some(run => run.runId !== excluded) && <option value="">没有已结束运行</option>}
      {runs.filter(run => run.runId !== excluded).map(run =>
        <option value={run.runId} key={run.runId} title={run.runId}>{optionLabel(run)}</option>)}
    </Select>
  </Field>;
}

function Side({
  cell, runId, onOpenCell,
}: {
  cell?: RunCell;
  runId: string;
  onOpenCell: (runId: string, cell: RunCell) => void;
}) {
  if (!cell) return <span className="rc-muted">—</span>;
  return <button type="button" className="rc-cell" title={cell.reason}
    aria-label={`查看 ${cellTitle(cell)} ${runStatus(cell.status).label} 的证据`}
    onClick={() => onOpenCell(runId, cell)}>
    <RunStatusBadge status={cell.status} reason={cell.reason} />
    {cell.evidenceIncomplete && <Badge tone="warn">缺证</Badge>}
    {Number(cell.attempts) > 1 && <small>{cell.passedAttempts ?? 0}/{cell.attempts} 通过</small>}
  </button>;
}

function Changes({ changes }: { changes: Change[] }) {
  return changes.length
    ? <div className="rc-changes">{changes.map((item, index) =>
      <Badge tone={item.tone} key={`${item.label}:${index}`}>{item.label}</Badge>)}</div>
    : <span className="rc-muted">无变化</span>;
}

function CleanupChanges({
  left, right, devices,
}: {
  left: RunGet;
  right: RunGet;
  devices: Parameters<typeof deviceName>[1];
}) {
  const { added, removed } = cleanupDelta(left, right);
  if (!added.length && !removed.length) return null;
  return <div className="rc-cleanup-changes" aria-label="清理异常变化">
    {added.map(error => <Badge tone="warn" key={`added:${cleanupKey(error)}`} title={`B ${error.code}`}>
      B 新增 · {deviceName(error.deviceId, devices)} · {cleanupResourceLabel(error.resource)} ·
      <code>{error.code}</code>
    </Badge>)}
    {removed.map(error => <Badge tone="ok" key={`removed:${cleanupKey(error)}`} title={`A ${error.code}`}>
      B 已恢复 · {deviceName(error.deviceId, devices)} · {cleanupResourceLabel(error.resource)} ·
      <code>{error.code}</code>
    </Badge>)}
  </div>;
}

export function RunComparison({ onClose, workspace, runs, currentRunId, onOpenCell }: {
  onClose: () => void;
  workspace: string;
  runs: RunSummary[];
  currentRunId: string;
  onOpenCell: (runId: string, cell: RunCell) => void;
}) {
  const [selection, setSelection] = useState(() => {
    const rightId = runs.find(run => run.runId === currentRunId)?.runId ?? runs[0]?.runId ?? "";
    return { leftId: preferredLeft(runs, rightId), rightId };
  });
  const [pair, setPair] = useState<[RunGet, RunGet]>();
  const [error, setError] = useState("");
  const [onlyChanged, setOnlyChanged] = useState(false);
  const rightId = runs.find(run => run.runId === selection.rightId)?.runId ?? runs[0]?.runId ?? "";
  const leftId = runs.find(run => run.runId === selection.leftId && run.runId !== rightId)?.runId
    ?? preferredLeft(runs, rightId);
  const [left, right] = pair ?? [];

  useEffect(() => {
    if (!leftId || !rightId) return;
    let live = true;
    setError("");
    void Promise.all([getRun(workspace, leftId), getRun(workspace, rightId)])
      .then(values => { if (live) setPair(values); })
      .catch(reason => live && setError(reason instanceof Error ? reason.message : "运行详情读取失败"));
    return () => { live = false; };
  }, [workspace, leftId, rightId]);

  const rows = useMemo(() => {
    const map = new Map<string, Row>();
    const add = (cell: RunCell, side: "left" | "right") => {
      const id = cellKey(cell.testId || cell.caseId, cell.deviceId);
      const row = map.get(id) ?? { id, deviceId: cell.deviceId, changes: [] };
      row[side] = cell;
      map.set(id, row);
    };
    for (const cell of left?.matrix ?? []) add(cell, "left");
    for (const cell of right?.matrix ?? []) add(cell, "right");
    return [...map.values()].map(row => ({ ...row, changes: changesFor(row.left, row.right) }))
      .sort((leftRow, rightRow) => Number(rightRow.changes.length > 0) - Number(leftRow.changes.length > 0)
        || cellTitle(leftRow.right ?? leftRow.left!).localeCompare(
          cellTitle(rightRow.right ?? rightRow.left!), "zh-CN",
        )
        || leftRow.deviceId.localeCompare(rightRow.deviceId, "zh-CN"));
  }, [left, right]);

  const devices = [...(right?.run.snapshot?.devices ?? []), ...(left?.run.snapshot?.devices ?? [])];
  const count = rows.filter(row => row.changes.length).length;
  const visible = onlyChanged ? rows.filter(row => row.changes.length) : rows;
  const columns: TableColumn<Row>[] = [
    { key: "case", label: "用例", width: "27%", render: row => {
      const current = row.right ?? row.left!;
      const title = cellTitle(current);
      const file = caseFileName(cellPath(current));
      const before = previousName(row.left, row.right);
      return <><strong title={cellPath(current)}>{title}</strong>
        {file !== title && <code>{file}</code>}
        {before && <small className="rc-previous-name" title={before}>{before}</small>}</>;
    } },
    { key: "device", label: "设备", width: "15%", render: row => deviceName(row.deviceId, devices) },
    { key: "left", label: "A", width: "20%", render: row =>
      <Side cell={row.left} runId={leftId} onOpenCell={onOpenCell} /> },
    { key: "right", label: "B", width: "20%", render: row =>
      <Side cell={row.right} runId={rightId} onOpenCell={onOpenCell} /> },
    { key: "change", label: "变化", width: "18%", render: row => <Changes changes={row.changes} /> },
  ];
  const hasTwo = runs.length > 1;
  const loadedSelection = left?.run.runId === leftId && right?.run.runId === rightId;

  return <Dialog open onClose={onClose} title="比较运行"
    footer={<Button variant="secondary" onClick={onClose}>关闭</Button>}>
    <div className="rc-root">
      <div className="rc-controls">
        <RunPicker label="A · 基线" value={leftId} runs={runs} disabled={!runs.length}
          onChange={next => setSelection({ leftId: next, rightId: next === rightId ? leftId : rightId })} />
        <RunPicker label="B · 对照" value={rightId} runs={runs} disabled={!hasTwo} excluded={leftId}
          onChange={next => setSelection({ leftId, rightId: next })} />
      </div>
      {!hasTwo ? <EmptyState className="rc-empty" title="需要两次已结束的运行" /> :
        error ? <p className="rc-error" role="alert">{error}</p> :
        !left || !right || !loadedSelection ? <Skeleton lines={4} /> : <>
          <div className="rc-summary">
            <Summary side="A" detail={left} />
            <Summary side="B" detail={right} />
          </div>
          <CleanupChanges left={left} right={right} devices={devices} />
          <div className="rc-toolbar">
            <span>{rows.length} 格 · {count} 格变化</span>
            <Switch checked={onlyChanged} onChange={setOnlyChanged} label="仅看变化" />
          </div>
          <div className="rc-table">
            <Table columns={columns} rows={visible}
              empty={onlyChanged && rows.length ? "没有变化" : "没有结果格"} />
          </div>
        </>}
    </div>
  </Dialog>;
}
