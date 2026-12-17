import { useEffect, useMemo, useState } from "react";
import {
  type RunCell, type RunGet, type RunSummary, caseFileName, deviceName,
  formatDuration, getRun, cellKey, needsRerun, runDuration, runErrorCode, runStartedAt,
} from "../run-submission";
import { runStatus } from "../studio-state";
import { deviceRunStats, type DeviceRunStats } from "./device-timing";
import {
  Badge, Button, Dialog, EmptyState, Field, Select, Skeleton, Switch, Table,
  type BadgeTone, type TableColumn,
} from "../ui";
import { RunStatusBadge, countCells } from "./LiveRun";
import "./RunComparison.css";

type Change = { label: string; tone: BadgeTone };
type CleanupError = NonNullable<RunGet["run"]["cleanupErrors"]>[number];
type Row = {
  id: string;
  deviceId: string;
  appScope: string;
  appName: string;
  left?: RunCell;
  right?: RunCell;
  changes: Change[];
};
type ComparisonAppOption = { key: string; appId: string; appName: string; packageIds?: string[] };
type ScopedCases = {
  byCase: Map<string, string>;
  nameByCase: Map<string, string>;
  fallback: string;
  fallbackName: string;
};

const EMPTY_APP_OPTIONS: readonly ComparisonAppOption[] = [];

function isNotApplicableCell(cell: Pick<RunCell, "status" | "reason">) {
  return cell.status === "skipped" && runErrorCode(cell.reason ?? "") === "PLATFORM_NOT_APPLICABLE";
}

function cellStatusLabel(cell: Pick<RunCell, "status" | "reason">) {
  return isNotApplicableCell(cell) ? "不适用" : runStatus(cell.status).label;
}

function canonicalAppScope(facts: { appId?: string; appName?: string }, apps: readonly ComparisonAppOption[]) {
  const ids = (facts.appId ?? "").split(",").map(value => value.trim()).filter(Boolean);
  if (ids.length) {
    const scopes = ids.map(id => {
      const byId = apps.find(app => app.appId === id);
      if (byId) return byId.key;
      const byPackage = apps.filter(app => app.packageIds?.includes(id));
      return byPackage.length === 1 ? byPackage[0].key : `id:${id}`;
    });
    const unique = [...new Set(scopes)].sort();
    return unique.length === 1 ? unique[0] : `ids:${unique.join(",")}`;
  }
  const name = (facts.appName ?? "").trim();
  if (!name) return "";
  const byName = apps.filter(app => app.appName === name);
  return byName.length === 1 ? byName[0].key : `name:${name}`;
}

function caseAppScopes(
  detail: RunGet | undefined,
  summary: RunSummary | undefined,
  apps: readonly ComparisonAppOption[],
): ScopedCases {
  const byCase = new Map<string, string>();
  const nameByCase = new Map<string, string>();
  for (const item of detail?.run.cases ?? []) {
    const scope = canonicalAppScope({ appId: item.appId, appName: item.appName }, apps);
    if (!scope) continue;
    byCase.set(item.caseId, scope);
    const name = item.appName?.trim() || apps.find(app => app.key === scope)?.appName || "";
    if (name) nameByCase.set(item.caseId, name);
  }
  const scopes = summary?.appIds?.length
    ? summary.appIds.map(appId => canonicalAppScope({ appId }, apps))
    : (summary?.appName || "").split(" · ").filter(Boolean).map(appName => canonicalAppScope({ appName }, apps));
  const unique = [...new Set(scopes.filter(Boolean))].sort();
  const fallback = unique.length === 1 ? unique[0] : unique.length > 1 ? `ids:${unique.join(",")}` : "";
  const fallbackName = unique.length === 1
    ? apps.find(app => app.key === unique[0])?.appName || summary?.appName?.trim() || ""
    : "";
  return { byCase, nameByCase, fallback, fallbackName };
}

function cellAppScope(scopes: ScopedCases, cell: RunCell) {
  return scopes.byCase.get(cell.caseId) || scopes.fallback;
}

function cellAppName(scopes: ScopedCases, cell: RunCell, apps: readonly ComparisonAppOption[]) {
  return scopes.nameByCase.get(cell.caseId)
    || apps.find(app => app.key === cellAppScope(scopes, cell))?.appName
    || scopes.fallbackName
    || "";
}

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
    if (isNotApplicableCell(right)) {
      add("新增不适用", "muted");
      if (right.evidenceIncomplete) add("新增缺证", "warn");
      return changes;
    }
    const attention = needsRerun(right.status);
    add(right.status === "failed" ? "新增失败" : attention
      ? `新增${runStatus(right.status).label}` : "新增结果格",
    right.status === "failed" ? "err" : attention ? "warn" : "info");
    if (right.evidenceIncomplete) add("新增缺证", "warn");
    return changes;
  }
  if (left && !right) return [{ label: "结果格移除", tone: "muted" }];
  if (!left || !right) return changes;
  const leftNotApplicable = isNotApplicableCell(left);
  const rightNotApplicable = isNotApplicableCell(right);
  if (left.status !== right.status) {
    if (rightNotApplicable) add("变为不适用", "info");
    else if (leftNotApplicable) {
      add("恢复适用", "info");
      if (right.status === "failed") add("新增失败", "err");
    } else if (right.status === "failed") add("新增失败", "err");
    else if (right.status === "passed" && needsRerun(left.status)) {
      add(left.status === "unverified" ? "已验证通过" : "业务恢复", "ok");
    }
    else if (right.status === "unverified") add("变为无法判定", "warn");
    else add("状态变化", "info");
  } else if (leftNotApplicable !== rightNotApplicable) {
    add(rightNotApplicable ? "变为不适用" : "恢复适用", "info");
  } else if (!leftNotApplicable && !rightNotApplicable
    && (left.reason !== right.reason || left.failedStep !== right.failedStep)) {
    add("原因或步骤变化", "warn");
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
  if (resource === "session") return "执行会话";
  if (resource === "capture") return "抓包";
  return "App";
}

function Summary({ side, detail }: { side: string; detail: RunGet }) {
  const counts = countCells(detail.matrix);
  const notApplicable = detail.matrix.filter(isNotApplicableCell).length;
  const applicable = detail.matrix.length - notApplicable;
  const skippedOnly = counts.skipped - notApplicable;
  const errors = detail.run.cleanupErrors?.length ?? 0;
  return <div>
    <Badge tone="muted">{side}</Badge>
    <RunStatusBadge status={detail.run.status} />
    {applicable > 0 && <span>{counts.passed}/{applicable} 通过</span>}
    {counts.unverified > 0 && <span>{counts.unverified} 无法判定</span>}
    {notApplicable > 0 && <span>{notApplicable} 不适用</span>}
    {skippedOnly > 0 && <span>{skippedOnly} 跳过</span>}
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
  const notApplicable = isNotApplicableCell(cell);
  return <button type="button" className="rc-cell"
    title={notApplicable ? "当前平台不适用此用例，不计入失败或通过" : cell.reason}
    aria-label={`查看 ${cellTitle(cell)} ${cellStatusLabel(cell)} 的证据`}
    onClick={() => onOpenCell(runId, cell)}>
    <RunStatusBadge
      status={cell.status}
      reason={cell.reason}
      label={notApplicable ? "不适用" : undefined}
    />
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

/* 设备执行耗时对比：对齐同设备同用例集合的两次运行墙钟。
   设备间隔和状态由 run.get 的 deviceStats 提供，前端只推进运行中的本地时钟。
   重复次数或用例集不一致都降级为明确的"不可比"，不影响逐格对比。 */

type DeviceTimingRow = {
  deviceId: string;
  left?: DeviceRunStats;
  right?: DeviceRunStats;
  comparable: boolean;
  reason: string;
};

function caseSetKey(
  detail: RunGet | undefined,
  summary: RunSummary | undefined,
  deviceId: string,
  apps: readonly ComparisonAppOption[],
) {
  const scopes = caseAppScopes(detail, summary, apps);
  const ids = (detail?.matrix ?? [])
    .filter(cell => cell.deviceId === deviceId)
    .map(cell => `${cellAppScope(scopes, cell)}\u0000${cell.testId || cell.caseId}`)
    .sort();
  return ids.join("\u0000");
}

function deviceWallStats(detail: RunGet | undefined) {
  if (!detail) return new Map<string, DeviceRunStats>();
  const map = new Map<string, DeviceRunStats>();
  for (const stats of (detail.deviceStats ?? []).map(row => deviceRunStats(row, Date.now()))) {
    map.set(stats.deviceId, stats);
  }
  return map;
}

function deviceTimingRows(
  left: RunGet | undefined,
  right: RunGet | undefined,
  runs: RunSummary[],
  apps: readonly ComparisonAppOption[],
): DeviceTimingRow[] {
  const leftStats = deviceWallStats(left);
  const rightStats = deviceWallStats(right);
  const leftSummary = left ? runs.find(run => run.runId === left.run.runId) : undefined;
  const rightSummary = right ? runs.find(run => run.runId === right.run.runId) : undefined;
  const deviceIds = [...new Set([...leftStats.keys(), ...rightStats.keys()])].sort();
  const leftRepeat = left?.run.repeat ?? 1;
  const rightRepeat = right?.run.repeat ?? 1;
  return deviceIds.map(deviceId => {
    const l = leftStats.get(deviceId);
    const r = rightStats.get(deviceId);
    let comparable = true;
    let reason = "";
    if (!l || !r) {
      comparable = false;
      reason = l ? "仅 A 有该设备" : "仅 B 有该设备";
    } else if (l.hasBatch !== r.hasBatch) {
      comparable = false;
      reason = "仅一侧记录了准备与收尾耗时";
    } else if (leftRepeat !== rightRepeat) {
      comparable = false;
      reason = `重复次数不同 · A ${leftRepeat} 次 / B ${rightRepeat} 次`;
    } else if (caseSetKey(left, leftSummary, deviceId, apps) !== caseSetKey(right, rightSummary, deviceId, apps)) {
      comparable = false;
      reason = "用例集不同";
    } else if (l.wallMs === undefined || r.wallMs === undefined) {
      comparable = false;
      reason = "缺少计时数据";
    }
    return { deviceId, left: l, right: r, comparable, reason };
  });
}

function timingDeltaTone(delta: number, base: number): BadgeTone {
  if (!base) return "muted";
  const ratio = delta / base;
  if (ratio <= -0.05) return "ok";
  if (ratio >= 0.05) return "warn";
  return "muted";
}

function timingDeltaLabel(delta: number, base: number) {
  const sign = delta > 0 ? "+" : delta < 0 ? "−" : "";
  const abs = Math.abs(delta);
  const magnitude = formatDuration(abs);
  const suffix = base ? ` (${sign}${Math.round((Math.abs(delta) / base) * 100)}%)` : "";
  if (delta === 0) return "持平";
  return `${sign}${magnitude}${suffix}`;
}

function DeviceTimingComparison({
  left, right, devices, runs, appOptions,
}: {
  left: RunGet;
  right: RunGet;
  devices: Parameters<typeof deviceName>[1];
  runs: RunSummary[];
  appOptions: readonly ComparisonAppOption[];
}) {
  const rows = deviceTimingRows(left, right, runs, appOptions);
  if (!rows.length) return null;
  const maxWall = Math.max(
    ...rows.flatMap(row => [row.left?.wallMs ?? 0, row.right?.wallMs ?? 0]),
    1,
  );
  return (
    <section className="rc-timing" aria-label="设备执行耗时对比">
      <h3 className="rc-timing-title">{rows.some(row => row.left?.hasBatch || row.right?.hasBatch) ? "设备总耗时（含准备与收尾）" : "用例执行耗时"}</h3>
      <div className="rc-timing-rows">
        {rows.map(row => {
          const delta = row.comparable && row.left?.wallMs !== undefined && row.right?.wallMs !== undefined
            ? row.right.wallMs - row.left.wallMs
            : undefined;
          const base = row.left?.wallMs ?? 0;
          const label = deviceName(row.deviceId, devices);
          const labelTitle = `${label} · ${row.deviceId}`;
          return (
            <div className={"rc-timing-row" + (row.comparable ? "" : " is-incomparable")} key={row.deviceId}>
              <span className="rc-timing-name" title={labelTitle}>{label}</span>
              {row.comparable && delta !== undefined ? (
                <>
                  <span className="rc-timing-bars">
                    <span className="rc-timing-bar-line">
                      <small>A</small>
                      <span className="rc-timing-track">
                        <span className="rc-timing-fill is-a" style={{ width: `${((row.left?.wallMs ?? 0) / maxWall) * 100}%` }} />
                      </span>
                      <span className="rc-timing-value">{formatDuration(row.left?.wallMs)}</span>
                    </span>
                    <span className="rc-timing-bar-line">
                      <small>B</small>
                      <span className="rc-timing-track">
                        <span className="rc-timing-fill is-b" style={{ width: `${((row.right?.wallMs ?? 0) / maxWall) * 100}%` }} />
                      </span>
                      <span className="rc-timing-value">{formatDuration(row.right?.wallMs)}</span>
                    </span>
                  </span>
                  <Badge tone={timingDeltaTone(delta, base)}>{timingDeltaLabel(delta, base)}</Badge>
                </>
              ) : (
                <span className="rc-timing-incomparable">
                  <Badge tone="muted">不可比</Badge>
                  <small>{row.reason}</small>
                  <span className="rc-timing-partial">
                    {row.left?.wallMs !== undefined && <span>A {formatDuration(row.left.wallMs)}</span>}
                    {row.right?.wallMs !== undefined && <span>B {formatDuration(row.right.wallMs)}</span>}
                  </span>
                </span>
              )}
            </div>
          );
        })}
      </div>
    </section>
  );
}

export function RunComparison({ onClose, workspace, runs, currentRunId, appOptions = EMPTY_APP_OPTIONS, onOpenCell }: {
  onClose: () => void;
  workspace: string;
  runs: RunSummary[];
  currentRunId: string;
  appOptions?: readonly ComparisonAppOption[];
  onOpenCell: (runId: string, cell: RunCell) => void;
}) {
  const uniqueRuns = useMemo(() => {
    const seen = new Set<string>();
    return runs.filter(run => {
      if (run.workspaceId && run.workspaceId !== workspace) return false;
      const key = `${run.workspaceId ?? workspace}\u0000${run.runId}`;
      if (seen.has(key)) return false;
      seen.add(key);
      return true;
    });
  }, [runs, workspace]);
  const [selection, setSelection] = useState(() => {
    const rightId = uniqueRuns.find(run => run.runId === currentRunId)?.runId ?? uniqueRuns[0]?.runId ?? "";
    return { leftId: preferredLeft(uniqueRuns, rightId), rightId };
  });
  const [pair, setPair] = useState<{ workspaceId: string; left: RunGet; right: RunGet }>();
  const [errorState, setErrorState] = useState<{ workspaceId: string; message: string }>();
  const error = errorState?.workspaceId === workspace ? errorState.message : "";
  const [onlyChanged, setOnlyChanged] = useState(false);
  const rightId = uniqueRuns.find(run => run.runId === selection.rightId)?.runId ?? uniqueRuns[0]?.runId ?? "";
  const leftId = uniqueRuns.find(run => run.runId === selection.leftId && run.runId !== rightId)?.runId
    ?? preferredLeft(uniqueRuns, rightId);
  const left = pair?.workspaceId === workspace ? pair.left : undefined;
  const right = pair?.workspaceId === workspace ? pair.right : undefined;

  useEffect(() => {
    if (!leftId || !rightId) return;
    let live = true;
    setErrorState(undefined);
    void Promise.all([getRun(workspace, leftId), getRun(workspace, rightId)])
      .then(values => {
        if (live) setPair({ workspaceId: workspace, left: values[0], right: values[1] });
      })
      .catch(reason => {
        if (live) {
          setErrorState({
            workspaceId: workspace,
            message: reason instanceof Error ? reason.message : "运行详情读取失败",
          });
        }
      });
    return () => { live = false; };
  }, [workspace, leftId, rightId]);

  const rows = useMemo(() => {
    const map = new Map<string, Row>();
    const leftScopes = caseAppScopes(left, uniqueRuns.find(run => run.runId === left?.run.runId), appOptions);
    const rightScopes = caseAppScopes(right, uniqueRuns.find(run => run.runId === right?.run.runId), appOptions);
    const add = (cell: RunCell, side: "left" | "right", scopes: ScopedCases) => {
      const scope = cellAppScope(scopes, cell);
      const id = `${scope}\u0000${cellKey(cell.testId || cell.caseId, cell.deviceId)}`;
      const row = map.get(id) ?? {
        id,
        deviceId: cell.deviceId,
        appScope: scope,
        appName: "",
        changes: [],
      };
      if (!row.appName) row.appName = cellAppName(scopes, cell, appOptions);
      row[side] = cell;
      map.set(id, row);
    };
    for (const cell of left?.matrix ?? []) add(cell, "left", leftScopes);
    for (const cell of right?.matrix ?? []) add(cell, "right", rightScopes);
    return [...map.values()].map(row => ({ ...row, changes: changesFor(row.left, row.right) }))
      .sort((leftRow, rightRow) => Number(rightRow.changes.length > 0) - Number(leftRow.changes.length > 0)
        || cellTitle(leftRow.right ?? leftRow.left!).localeCompare(
          cellTitle(rightRow.right ?? rightRow.left!), "zh-CN",
        )
        || leftRow.appName.localeCompare(rightRow.appName, "zh-CN")
        || leftRow.appScope.localeCompare(rightRow.appScope, "zh-CN")
        || leftRow.deviceId.localeCompare(rightRow.deviceId, "zh-CN"));
  }, [left, right, uniqueRuns, appOptions]);

  const devices = [...(right?.run.snapshot?.devices ?? []), ...(left?.run.snapshot?.devices ?? [])];
  const count = rows.filter(row => row.changes.length).length;
  const visible = onlyChanged ? rows.filter(row => row.changes.length) : rows;
  const multipleApps = new Set(rows.map(row => row.appScope)).size > 1;
  const columns: TableColumn<Row>[] = [
    { key: "case", label: "用例", width: "27%", render: row => {
      const current = row.right ?? row.left!;
      const title = cellTitle(current);
      const file = caseFileName(cellPath(current));
      const before = previousName(row.left, row.right);
      return <><strong title={cellPath(current)}>{title}</strong>
        {file !== title && <code>{file}</code>}
        {multipleApps && row.appName && (
          <small className="rc-previous-name" title={row.appName}>应用 · {row.appName}</small>
        )}
        {before && <small className="rc-previous-name" title={before}>{before}</small>}</>;
    } },
    { key: "device", label: "设备", width: "15%", render: row => deviceName(row.deviceId, devices) },
    { key: "left", label: "A", width: "20%", render: row =>
      <Side cell={row.left} runId={leftId} onOpenCell={onOpenCell} /> },
    { key: "right", label: "B", width: "20%", render: row =>
      <Side cell={row.right} runId={rightId} onOpenCell={onOpenCell} /> },
    { key: "change", label: "变化", width: "18%", render: row => <Changes changes={row.changes} /> },
  ];
  const hasTwo = uniqueRuns.length > 1;
  const loadedSelection = left?.run.runId === leftId && right?.run.runId === rightId;

  return <Dialog open onClose={onClose} title="比较运行"
    footer={<Button variant="secondary" onClick={onClose}>关闭</Button>}>
    <div className="rc-root">
      <div className="rc-controls">
        <RunPicker label="A · 基线" value={leftId} runs={uniqueRuns} disabled={!uniqueRuns.length}
          onChange={next => setSelection({ leftId: next, rightId: next === rightId ? leftId : rightId })} />
        <RunPicker label="B · 对照" value={rightId} runs={uniqueRuns} disabled={!hasTwo} excluded={leftId}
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
          <DeviceTimingComparison left={left} right={right} devices={devices} runs={uniqueRuns} appOptions={appOptions} />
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
