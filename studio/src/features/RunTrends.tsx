import { useEffect, useMemo, useState } from "react";
import { TriangleAlert } from "lucide-react";
import {
  type RunCell,
  type RunGet,
  type RunSummary,
  needsRerun,
  caseFileName,
  cellKey,
  deviceName,
  formatDuration,
  getRun,
  runStartedAt,
} from "../run-submission";
import { relativeTime } from "../studio-state";
import { deviceSummaryLine } from "../device-display";
import { Badge, Button, Dialog, EmptyState, SegmentedControl, Skeleton } from "../ui";
import { RunStatusBadge } from "./LiveRun";
import "./RunTrends.css";

const batchSize = 5;

type Detail = { value: RunGet } | { error: string };

type TrendAttempt = {
  attempt: number;
  status: RunCell["status"];
  durationMs: number;
};

type TrendCell = {
  run: RunSummary;
  cell: RunCell;
  cleanup: string[];
  attempts: TrendAttempt[];
  environmentKey: string;
  environmentLabel: string;
};

type TrendRow = {
  key: string;
  casePath: string;
  deviceId: string;
  title: string;
  segments: TrendCell[][];
};

type ReasonGroup = {
  key: string;
  label: string;
  count: number;
  cells: TrendCell[];
};

type DurationRegression = {
  cell: TrendCell;
  baselineCell: TrendCell;
  increase: number;
  ratio: number;
};

function isCompletedExecution(status: string) {
  return status === "passed" || status === "failed" || status === "unstable";
}

function executionAttempts(cells: RunCell[]) {
  return cells
    .filter(attempt => isCompletedExecution(attempt.status))
    .map(attempt => ({
      attempt: attempt.attempt ?? 1,
      status: attempt.status,
      durationMs: attempt.durationMs,
    }))
    .sort((left, right) => left.attempt - right.attempt);
}

function averageDuration(attempts: TrendAttempt[]) {
  const values = attempts.map(attempt => attempt.durationMs).filter(value => Number.isFinite(value) && value >= 0);
  return values.length ? values.reduce((total, value) => total + value, 0) / values.length : undefined;
}

function latestDuration(item: TrendCell) {
  return averageDuration(item.attempts) ?? item.cell.durationMs;
}

function reasonLabel(reason?: string) {
  const value = reason?.trim();
  if (!value) return "未记录失败原因";
  const firstLine = value.split(/\r?\n/, 1)[0].trim();
  const match = firstLine.match(/^([A-Z][A-Z0-9_]+)(?=\s*:|\s+|$)/);
  return match?.[1] ?? firstLine;
}

function failureGroups(items: TrendCell[]) {
  const groups = new Map<string, ReasonGroup>();
  for (const item of items.filter(item => needsRerun(item.cell.status))) {
    const label = reasonLabel(item.cell.reason);
    const key = label;
    const group = groups.get(key) ?? { key, label, count: 0, cells: [] };
    group.count += 1;
    group.cells.push(item);
    groups.set(key, group);
  }
  return [...groups.values()].sort((left, right) =>
    right.count - left.count || left.label.localeCompare(right.label, "zh-Hans-CN"));
}

function durationRegression(segment: TrendCell[]): DurationRegression | undefined {
  const [latest, baselineCell] = segment.filter(item => item.cell.status === "passed");
  if (!latest || !baselineCell || segment[0] !== latest) return undefined;
  const baseline = latestDuration(baselineCell);
  const current = latestDuration(latest);
  if (!Number.isFinite(current) || !Number.isFinite(baseline) || baseline <= 0 || current <= baseline) return undefined;
  const increase = current - baseline;
  if (increase < 1000 || increase / baseline < 0.2) return undefined;
  return { cell: latest, baselineCell, increase, ratio: current / baseline };
}

function rerunsRecovered(items: TrendCell[]) {
  const recovered: TrendCell[] = [];
  const originalRuns = new Set(items
    .filter(item => !item.run.rerunOf)
    .map(item => item.run.runId));
  for (const item of items) {
    if (!item.run.rerunOf || !originalRuns.has(item.run.rerunOf) || item.cell.status !== "passed") continue;
    const original = items.find(candidate => candidate.run.runId === item.run.rerunOf && needsRerun(candidate.cell.status));
    if (original) recovered.push(item);
  }
  return recovered;
}

function verdictMix(items: TrendCell[]) {
  const statuses = new Set(items.filter(item => isCompletedExecution(item.cell.status)).map(item => item.cell.status));
  return {
    mixed: statuses.size > 1,
    labels: [...statuses].map(status => status === "passed" ? "通过" : status === "failed" ? "失败" : "不稳定"),
  };
}

function attemptMix(items: TrendCell[]) {
  const outcomes = items.flatMap(item => item.attempts).filter(attempt => isCompletedExecution(attempt.status));
  const statuses = new Set(outcomes.map(attempt => attempt.status));
  return {
    mixed: statuses.size > 1,
    count: outcomes.length,
    passed: outcomes.filter(attempt => attempt.status === "passed").length,
    failed: outcomes.filter(attempt => attempt.status === "failed").length,
    unstable: outcomes.filter(attempt => attempt.status === "unstable").length,
  };
}

function compactDuration(ms?: number) {
  return ms === undefined ? "—" : formatDuration(ms);
}

function representativeRunId(segment: TrendCell[]) {
  return segment.map(item => item.run.runId).join("\u0000");
}

function appEnvironment(detail: RunGet, deviceId: string) {
  const device = detail.run.snapshot?.devices.find(item => item.deviceId === deviceId);
  return {
    platform: device?.platform ?? "",
    kind: device?.kind ?? "",
    osVersion: device?.osVersion ?? "",
    connection: device?.connection ?? "",
    appId: device?.app?.id ?? "",
    artifact: device?.app?.declaredArtifact ?? "",
    app: detail.run.app ?? {},
    environment: detail.run.environment ?? {},
    scene: detail.run.scene ?? {},
    runtime: detail.run.snapshot?.runtime,
  };
}

function environmentLabel(facts: ReturnType<typeof appEnvironment>) {
  const parts = [
    facts.platform && deviceSummaryLine({ platform: facts.platform, kind: facts.kind, osVersion: facts.osVersion }, true),
    facts.appId,
    facts.artifact,
    facts.app.build && `构建 ${facts.app.build}`,
    facts.app.commit && `提交 ${facts.app.commit.slice(0, 8)}`,
    facts.runtime?.buildId && `Engine ${facts.runtime.buildId.slice(0, 8)}`,
  ].filter(Boolean);
  return parts.join(" · ") || "未记录可比环境";
}

function rowFacts(row: TrendRow) {
  const current = row.segments[0]?.[0];
  const cells = row.segments[0] ?? [];
  const rounds = cells.length;
  const failures = cells.filter(item => item.cell.status === "failed").length;
  const unstable = cells.filter(item => item.cell.status === "unstable").length;
  const blocked = cells.filter(item => item.cell.status === "blocked").length;
  const interrupted = cells.filter(item => item.cell.status === "interrupted").length;
  const evidence = cells.filter(item => item.cell.evidenceIncomplete).length;
  const cleanup = cells.filter(item => item.cleanup.length).length;
  const statuses = new Set(cells.map(item => item.cell.status));
  const durations = cells.flatMap(item => item.attempts.map(attempt => attempt.durationMs));
  const average = durations.length
    ? durations.reduce((total, value) => total + value, 0) / durations.length
    : undefined;
  return {
    current, rounds, executions: durations.length, failures, unstable, blocked, interrupted, evidence, cleanup,
    changed: statuses.size > 1,
    average,
  };
}

function isAttentionRow(row: TrendRow) {
  return Boolean(durationRegression(row.segments[0] ?? [])) || row.segments.some(segment => segment.some(item =>
    needsRerun(item.cell.status) || item.cell.evidenceIncomplete || item.cleanup.length));
}

function trendIdentity(cell: RunCell) {
  return cellKey(cell.testId || cell.caseId, cell.deviceId);
}

function trendRows(details: Detail[], runs: RunSummary[]) {
  const byId = new Map(runs.map(run => [run.runId, run]));
  const grouped = new Map<string, TrendCell[]>();
  for (const detail of details) {
    if (!("value" in detail)) continue;
    const { value } = detail;
    const run = byId.get(value.run.runId);
    if (!run) continue;
    const environments = new Map<string, { environmentKey: string; environmentLabel: string; cleanup: string[] }>();
    for (const id of value.run.devices) {
      const facts = appEnvironment(value, id);
      environments.set(id, {
        environmentKey: facts.platform ? JSON.stringify(facts) : run.runId,
        environmentLabel: environmentLabel(facts),
        cleanup: value.run.cleanupErrors?.filter(issue => issue.deviceId === id).map(issue => issue.code) ?? [],
      });
    }
    const attemptsByCell = new Map<string, RunCell[]>();
    for (const attempt of value.result?.cells ?? []) {
      const key = trendIdentity(attempt);
      const list = attemptsByCell.get(key) ?? [];
      list.push(attempt);
      attemptsByCell.set(key, list);
    }
    for (const cell of value.matrix) {
      const environment = environments.get(cell.deviceId);
      if (!environment) continue;
      const key = trendIdentity(cell);
      const items = grouped.get(key) ?? [];
      items.push({ run, cell, attempts: executionAttempts(attemptsByCell.get(key) ?? []), ...environment });
      grouped.set(key, items);
    }
  }
  return [...grouped.values()].map(items => {
    // Preserve the order of the runs, including blocked cells without timestamps.
    const segments: TrendCell[][] = [];
    for (const item of items) {
      const current = segments[segments.length - 1];
      if (current && current[0].environmentKey === item.environmentKey) {
        current.push(item);
      } else {
        segments.push([item]);
      }
    }
    for (const segment of segments) {
      segment.sort((left, right) =>
        Date.parse(runStartedAt(right.run) || right.run.createdAt) - Date.parse(runStartedAt(left.run) || left.run.createdAt));
    }
    const first = items[0];
    return {
      key: trendIdentity(first.cell),
      casePath: first.cell.casePath || first.cell.caseId.split("#", 1)[0],
      deviceId: first.cell.deviceId,
      title: first.cell.title || caseFileName(first.cell.caseId),
      segments,
    };
  }).sort((left, right) => Number(isAttentionRow(right)) - Number(isAttentionRow(left)));
}

function TrendMarker({ item, onOpen }: { item: TrendCell; onOpen: (runId: string, cell: RunCell) => void }) {
  const origin = item.run.rerunOf ? "复跑" : "首跑";
  const title = `${item.run.runId} · ${origin} · ${item.environmentLabel}`;
  return (
    <button
      type="button"
      className={"rt-marker is-" + item.cell.status}
      title={title}
      aria-label={`打开运行 ${item.run.runId}，${origin}`}
      onClick={() => onOpen(item.run.runId, item.cell)}
    >
      <RunStatusBadge status={item.cell.status} reason={item.cell.reason} dot />
      <span>{item.cell.attempts && item.cell.attempts > 1
        ? `${item.cell.passedAttempts ?? 0}/${item.cell.attempts}`
        : item.attempts.length ? formatDuration(item.cell.durationMs) : ""}</span>
      {item.cell.evidenceIncomplete && <TriangleAlert size={12} strokeWidth={1.75} aria-label="证据不完整" />}
      {item.cleanup.length > 0 && (
        <span className="rt-cleanup" title={item.cleanup.join("\n")}>清理异常 · {item.cleanup[0]}</span>
      )}
    </button>
  );
}

function TrendReasonGroups({ row, onOpen }: {
  row: TrendRow;
  onOpen: (runId: string, cell: RunCell) => void;
}) {
  const groups = failureGroups(row.segments.flat());
  if (!groups.length) return null;
  return (
    <section className="rt-failure-groups" aria-label={`${row.title} 失败原因聚类`}>
      <strong>失败原因</strong>
      {groups.map(group => (
        <div className="rt-failure-group" key={group.key}>
          <span className="rt-failure-label">
            <Badge tone="err">{group.count} 次</Badge>
            <code title={group.label}>{group.label}</code>
          </span>
          <span className="rt-failure-items">
            {group.cells.slice(0, 4).map(item => (
              <button
                type="button"
                key={item.run.runId + ":" + item.cell.attempt}
                title={`${item.run.runId} · ${item.cell.reason ?? "未记录失败原因"}`}
                onClick={() => onOpen(item.run.runId, item.cell)}
              >
                {relativeTime(runStartedAt(item.run) || item.run.createdAt)}
                {item.cell.failedStep ? ` · 步骤 ${item.cell.failedStep}` : ""}
              </button>
            ))}
            {group.cells.length > 4 && <small>等 {group.count} 次</small>}
          </span>
        </div>
      ))}
    </section>
  );
}

function TrendDiagnostics({ row, onOpen }: {
  row: TrendRow;
  onOpen: (runId: string, cell: RunCell) => void;
}) {
  const items = row.segments.flat();
  const regression = durationRegression(row.segments[0] ?? []);
  const recovered = rerunsRecovered(items);
  const facts: string[] = [];
  const segment = row.segments[0] ?? [];
  const mix = verdictMix(segment);
  const attempts = segment.map(item => attemptMix([item])).find(result => result.mixed);
  if (mix.mixed) facts.push(`同格结果在 ${mix.labels.join("、")} 间波动`);
  if (attempts) facts.push(`同轮 ${attempts.count} 次执行中 ${attempts.passed} 次通过、${attempts.failed + attempts.unstable} 次未通过`);
  if (!facts.length && !regression && !recovered.length) return null;
  return (
    <section className="rt-diagnostics" aria-label={`${row.title} 趋势诊断`}>
      {facts.map(fact => <Badge tone="warn" key={fact}>{fact}</Badge>)}
      {regression && (
        <button
          type="button"
          className="rt-diagnostic-link"
          title={`最新 ${compactDuration(latestDuration(regression.cell))}，上次通过 ${compactDuration(latestDuration(regression.baselineCell))}`}
          onClick={() => onOpen(regression.cell.run.runId, regression.cell.cell)}
        >
          耗时回退 +{formatDuration(Math.round(regression.increase))} · {regression.ratio.toFixed(1)}×
        </button>
      )}
      {recovered.slice(0, 2).map(item => (
        <button
          type="button"
          className="rt-diagnostic-link is-recovered"
          key={item.run.runId}
          title={`${item.run.runId} · 同格复跑通过，原始失败保留在 ${item.run.rerunOf}`}
          onClick={() => onOpen(item.run.runId, item.cell)}
        >
          同格复跑通过 · {relativeTime(runStartedAt(item.run) || item.run.createdAt)}
        </button>
      ))}
    </section>
  );
}

function TrendRowView({
  row,
  devices,
  onOpen,
}: {
  row: TrendRow;
  devices: Parameters<typeof deviceName>[1];
  onOpen: (runId: string, cell: RunCell) => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const facts = rowFacts(row);
  const latest = facts.current;
  const regression = durationRegression(row.segments[0] ?? []);
  if (!latest) return null;
  const visibleSegments = expanded ? row.segments : row.segments.slice(0, 1);
  return (
    <article className={"rt-row" + (isAttentionRow(row) ? " needs-attention" : "")}>
      <div className="rt-row-head">
        <span className="rt-row-title">
          <strong title={row.casePath}>{row.title}</strong>
          <small>{deviceName(row.deviceId, devices)}</small>
        </span>
        <span className="rt-row-summary">
          <RunStatusBadge status={latest.cell.status} reason={latest.cell.reason} dot />
          <span>{facts.rounds} 轮</span>
          {facts.failures > 0 && <Badge tone="err">{facts.failures} 轮失败</Badge>}
          {facts.unstable > 0 && <Badge tone="warn">{facts.unstable} 轮不稳定</Badge>}
          {facts.blocked > 0 && <Badge tone="warn">{facts.blocked} 轮阻塞</Badge>}
          {facts.interrupted > 0 && <Badge tone="warn">{facts.interrupted} 轮中断</Badge>}
          {facts.evidence > 0 && <Badge tone="warn">{facts.evidence} 轮缺证</Badge>}
          {facts.cleanup > 0 && <Badge tone="warn">{facts.cleanup} 轮清理异常</Badge>}
          {facts.changed && !facts.failures && !facts.unstable && !facts.blocked && !facts.interrupted && (
            <Badge tone="info">有变动</Badge>
          )}
          {facts.average !== undefined && (
            <small>{facts.executions} 次执行平均 {formatDuration(Math.round(facts.average))}</small>
          )}
        </span>
      </div>
      <TrendDiagnostics row={row} onOpen={onOpen} />
      <TrendReasonGroups row={row} onOpen={onOpen} />
      {visibleSegments.map((segment, index) => {
        const representative = segment[0];
        return (
          <section className="rt-segment" key={representativeRunId(segment)}>
            <div className="rt-segment-head">
              <span title={representative.environmentLabel}>{representative.environmentLabel}</span>
              {index > 0 && <Badge tone="muted">环境已变化</Badge>}
              {index === 0 && regression && (
                <Badge tone="warn" title="同环境下相比上次通过增加至少 1 秒且增幅达到 20%">耗时回退</Badge>
              )}
            </div>
            <div className="rt-timeline" aria-label={`${row.title} 最近趋势`}>
              {segment.map(item => (
                <span className="rt-timeline-item" key={item.run.runId}>
                  <TrendMarker item={item} onOpen={onOpen} />
                  <small>{relativeTime(runStartedAt(item.run) || item.run.createdAt)}</small>
                  <small>{item.run.rerunOf ? "复跑" : "首跑"}</small>
                </span>
              ))}
            </div>
          </section>
        );
      })}
      {row.segments.length > 1 && (
        <button type="button" className="rt-segment-toggle" onClick={() => setExpanded(value => !value)}>
          {expanded ? "收起历史环境" : `展开 ${row.segments.length - 1} 段历史环境`}
        </button>
      )}
    </article>
  );
}

export function RunTrends({ onClose, workspace, runs, onOpenCell }: {
  onClose: () => void;
  workspace: string;
  runs: RunSummary[];
  onOpenCell: (runId: string, cell: RunCell) => void;
}) {
  const [details, setDetails] = useState<Record<string, Detail>>({});
  const [limit, setLimit] = useState(batchSize);
  const [visibleRows, setVisibleRows] = useState(24);
  const [mode, setMode] = useState("all");
  // Completed runs are immutable, so a finished run's cached detail never
  // needs refetching when the list refreshes.
  const page = useMemo(() => runs.slice(0, limit), [runs, limit]);
  const pendingIds = page.filter(run => !details[run.runId]).slice(0, batchSize).map(run => run.runId).join("\n");
  useEffect(() => {
    if (!pendingIds) return;
    let active = true;
    const load = async (id: string): Promise<[string, Detail]> => {
      try {
        return [id, { value: await getRun(workspace, id) }];
      } catch (reason) {
        return [id, { error: reason instanceof Error ? reason.message : "运行详情读取失败" }];
      }
    };
    void Promise.all(pendingIds.split("\n").map(load)).then(results => {
      if (active) setDetails(previous => ({ ...previous, ...Object.fromEntries(results) }));
    });
    return () => { active = false; };
  }, [workspace, pendingIds]);

  const scoped = useMemo(() => page.map(run => details[run.runId]).filter(Boolean), [page, details]);
  const rows = useMemo(() => trendRows(scoped, page), [scoped, page]);
  const attention = rows.filter(isAttentionRow);
  const [reason, setReason] = useState("");
  const groups = useMemo(() => failureGroups(rows.flatMap(row => row.segments.flat())), [rows]);
  const filtered = (mode === "attention" ? attention : rows).filter(row => !reason ||
    row.segments.some(segment => segment.some(item => needsRerun(item.cell.status) && reasonLabel(item.cell.reason) === reason)));
  const devices = scoped.flatMap(entry => "value" in entry ? entry.value.run.snapshot?.devices ?? [] : []);

  return (
    <Dialog open onClose={onClose} title="历史质量趋势">
      <div className="rt-panel">
        <div className="rt-toolbar">
          <SegmentedControl ariaLabel="趋势范围" value={mode} onChange={setMode} items={[
            { id: "all", label: `全部 ${rows.length}` },
            { id: "attention", label: `有异常 ${attention.length}` },
          ]} />
          <small>最近 {page.length} 次已结束运行 · 按环境分段</small>
        </div>
        {groups.length > 0 && (
          <label className="rt-reason-filter">按失败原因筛选
            <select value={reason} onChange={event => setReason(event.target.value)}>
              <option value="">全部原因</option>
              {groups.map(group => <option key={group.key} value={group.label}>{group.label} · {group.count} 次</option>)}
            </select>
          </label>
        )}
        {page.map(run => {
          const entry = details[run.runId];
          return entry && "error" in entry && <p role="alert" key={run.runId}>{run.runId} · {entry.error}</p>;
        })}
        {filtered.length > 0 ? (
          <div className="rt-list">
            {filtered.slice(0, visibleRows).map(row => (
              <TrendRowView key={row.key} row={row} devices={devices} onOpen={onOpenCell} />
            ))}
          </div>
        ) : pendingIds ? <Skeleton lines={6} /> : (
          <EmptyState title={rows.length ? "已读记录中没有异常格" : "暂无已结束的运行结果"} />
        )}
        {filtered.length > visibleRows && (
          <Button variant="secondary" onClick={() => setVisibleRows(count => count + 24)}>显示更多结果格</Button>
        )}
        {limit < runs.length && (
          <Button variant="secondary" disabled={!!pendingIds} onClick={() => setLimit(count => count + batchSize)}>
            读取更早的运行
          </Button>
        )}
      </div>
    </Dialog>
  );
}
