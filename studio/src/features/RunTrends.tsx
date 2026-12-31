import { useEffect, useMemo, useState } from "react";
import { TriangleAlert } from "lucide-react";
import {
  type RunCell,
  type RunGet,
  needsRerun,
  caseFileName,
  cellKey,
  deviceName,
  formatDuration,
  getRun,
  runErrorCode,
  runStartedAt,
} from "../run-submission";
import { relativeTime } from "../studio-state";
import type { ApplicationRun } from "../StudioContext";
import type { RunCellComparison } from "../generated/protocol";
import { deviceSummaryLine } from "../device-display";
import { Badge, Button, Dialog, EmptyState, SegmentedControl, Skeleton } from "../ui";
import { RunStatusBadge } from "./LiveRun";
import { RunQuality, type QualityWorkspace } from "./RunQuality";
import { type RunAppOption, appOptionLabel, caseAppScopes, runMatchesApp } from "./run-applications";
import "./RunTrends.css";

const batchSize = 5;

type Detail = { value: RunGet } | { error: string };

type TrendAttempt = {
  attempt: number;
  status: RunCell["status"];
  durationMs: number;
};

type TrendCell = {
  run: ApplicationRun;
  cell: RunCell;
  appScope: string;
  appName: string;
  cleanup: string[];
  attempts: TrendAttempt[];
  environmentLabel: string;
  comparison?: RunCellComparison;
  serverSegment: string;
  comparisonKey: string;
  stable: boolean;
};

type TrendSegment = {
  key: string;
  comparisonKey: string;
  serverSegment: string;
  cells: TrendCell[];
};

type TrendRow = {
  key: string;
  appScope: string;
  appName: string;
  casePath: string;
  deviceId: string;
  title: string;
  segments: TrendSegment[];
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

function runScopeKey(workspaceId: string, runId: string) {
  return `${workspaceId}\u0000${runId}`;
}

function runKeyOf(run: ApplicationRun) {
  return runScopeKey(run.workspaceId, run.runId);
}

function isNotApplicableCell(cell: Pick<RunCell, "status" | "reason">) {
  return cell.status === "skipped" && runErrorCode(cell.reason ?? "") === "PLATFORM_NOT_APPLICABLE";
}

function trendRowMatchesApp(row: Pick<TrendRow, "appScope">, app: RunAppOption) {
  return row.appScope === app.key
    || (row.appScope.startsWith("ids:") && row.appScope.slice(4).split(",").includes(app.key));
}

function isCompletedExecution(status: string) {
  return status === "passed" || status === "failed" || status === "unverified" || status === "unstable";
}

function isFailureStatus(status: string) {
  return status !== "unverified" && needsRerun(status);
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
  for (const item of items.filter(item => isFailureStatus(item.cell.status))) {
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

function stablePass(item: TrendCell) {
  return Boolean(item.serverSegment) && item.stable && item.cell.status === "passed";
}

function durationRegression(segment: TrendCell[]): DurationRegression | undefined {
  const latest = segment[0];
  if (!latest || !stablePass(latest)) return undefined;
  const baselineCell = segment.slice(1).find(stablePass);
  if (!baselineCell) return undefined;
  const baseline = latestDuration(baselineCell);
  const current = latestDuration(latest);
  if (!Number.isFinite(current) || !Number.isFinite(baseline) || baseline <= 0 || current <= baseline) return undefined;
  const increase = current - baseline;
  if (increase < 1000 || increase / baseline < 0.2) return undefined;
  return { cell: latest, baselineCell, increase, ratio: current / baseline };
}

function recoveredReruns(items: TrendCell[]) {
  return items.flatMap(original => {
    const recovery = original.run.rerunResolution?.recoveredCells?.find(ref =>
      ref.caseId === original.cell.caseId && ref.deviceId === original.cell.deviceId);
    if (!recovery) return [];
    const rerun = items.find(item => item.run.runId === recovery.runId
      && item.cell.caseId === recovery.caseId && item.cell.deviceId === recovery.deviceId
      && item.cell.attempt === recovery.attempt);
    return rerun ? [{ original, rerun }] : [];
  });
}

function verdictMix(items: TrendCell[]) {
  const statuses = new Set(items.filter(item => isCompletedExecution(item.cell.status)).map(item => item.cell.status));
  return {
    mixed: statuses.size > 1,
    labels: [...statuses].map(status => status === "passed" ? "通过"
      : status === "failed" ? "失败"
        : status === "unverified" ? "无法判定" : "不稳定"),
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
    unverified: outcomes.filter(attempt => attempt.status === "unverified").length,
    unstable: outcomes.filter(attempt => attempt.status === "unstable").length,
  };
}

function compactDuration(ms?: number) {
  return ms === undefined ? "—" : formatDuration(ms);
}

function representativeRunId(segment: TrendCell[]) {
  return segment.map(item => item.run.runId).join("\u0000");
}

function segmentReasons(segment: TrendSegment) {
  const reasons = new Set<string>();
  for (const item of segment.cells) {
    const reason = item.comparison?.reason?.trim();
    if (reason) reasons.add(reason);
  }
  return [...reasons];
}

function segmentProviders(segment: TrendSegment) {
  const providers = new Set<string>();
  for (const item of segment.cells) {
    for (const provider of item.comparison?.providers ?? []) {
      if (provider.trim()) providers.add(provider);
    }
  }
  return [...providers];
}

function comparisonMap(detail: RunGet) {
  const comparisons = new Map<string, RunCellComparison>();
  for (const comparison of detail.comparisons ?? []) {
    comparisons.set(cellKey(comparison.caseId, comparison.deviceId), comparison);
  }
  return comparisons;
}

function appEnvironment(detail: RunGet, cell: RunCell) {
  const device = detail.run.snapshot?.devices.find(item => item.deviceId === cell.deviceId);
  return {
    platform: device?.platform ?? "",
    kind: device?.kind ?? "",
    osVersion: device?.osVersion ?? "",
    connection: device?.connection ?? "",
    packageId: cell.app?.packageId ?? "",
    artifact: cell.app?.declaredArtifact ?? "",
    app: detail.run.app ?? {},
    environment: detail.run.environment ?? {},
    scene: detail.run.scene ?? {},
    runtime: detail.run.snapshot?.runtime,
  };
}

function environmentLabel(facts: ReturnType<typeof appEnvironment>) {
  const parts = [
    facts.platform && deviceSummaryLine({ platform: facts.platform, kind: facts.kind, osVersion: facts.osVersion }, true),
    facts.packageId,
    facts.artifact,
    facts.app.build && `构建 ${facts.app.build}`,
    facts.app.commit && `提交 ${facts.app.commit.slice(0, 8)}`,
    facts.runtime?.buildId && `Engine ${facts.runtime.buildId.slice(0, 8)}`,
  ].filter(Boolean);
  return parts.join(" · ") || "未记录环境";
}

function rowFacts(row: TrendRow) {
  const cells = row.segments[0]?.cells ?? [];
  const current = cells[0];
  const rounds = cells.length;
  const failures = cells.filter(item => item.cell.status === "failed").length;
  const unverified = cells.filter(item => item.cell.status === "unverified").length;
  const unstable = cells.filter(item => item.cell.status === "unstable").length;
  const blocked = cells.filter(item => item.cell.status === "blocked").length;
  const interrupted = cells.filter(item => item.cell.status === "interrupted").length;
  const notApplicable = cells.filter(item => isNotApplicableCell(item.cell)).length;
  const evidence = cells.filter(item => item.cell.evidenceIncomplete).length;
  const cleanup = cells.filter(item => item.cleanup.length).length;
  const statuses = new Set(cells.map(item => item.cell.status));
  const durations = cells.flatMap(item => item.attempts.map(attempt => attempt.durationMs));
  const average = durations.length
    ? durations.reduce((total, value) => total + value, 0) / durations.length
    : undefined;
  return {
    current, rounds, executions: durations.length, failures, unverified, unstable, blocked, interrupted, notApplicable, evidence, cleanup,
    changed: statuses.size > 1,
    average,
  };
}

function isAttentionRow(row: TrendRow) {
  return Boolean(durationRegression(row.segments[0]?.cells ?? [])) || row.segments.some(segment => segment.cells.some(item =>
    needsRerun(item.cell.status) || item.cell.evidenceIncomplete || item.cleanup.length));
}

function trendIdentity(workspaceId: string, appScope: string, cell: RunCell) {
  return runScopeKey(workspaceId, appScope + "\u0000" + cellKey(cell.testId || cell.caseId, cell.deviceId));
}

function trendRows(details: Record<string, Detail>, runs: ApplicationRun[], appOptions: readonly RunAppOption[]) {
  const grouped = new Map<string, TrendCell[]>();
  for (const run of runs) {
    const detail = details[runKeyOf(run)];
    if (!detail || !("value" in detail)) continue;
    const { value } = detail;
    const comparisons = comparisonMap(value);
    const appForCell = caseAppScopes(value, run, appOptions);
    const attemptsByCell = new Map<string, RunCell[]>();
    for (const attempt of value.result?.cells ?? []) {
      const key = cellKey(attempt.caseId, attempt.deviceId);
      const list = attemptsByCell.get(key) ?? [];
      list.push(attempt);
      attemptsByCell.set(key, list);
    }
    for (const cell of value.matrix) {
      const { scope: appScope, name: appName } = appForCell(cell);
      const facts = appEnvironment(value, cell);
      const comparison = comparisons.get(cellKey(cell.caseId, cell.deviceId));
      const rawSegment = comparison?.segment ?? "";
      const serverSegment = rawSegment.trim() ? rawSegment : "";
      const key = trendIdentity(run.workspaceId, appScope, cell);
      const items = grouped.get(key) ?? [];
      items.push({
        run,
        cell,
        appScope,
        appName,
        attempts: executionAttempts(attemptsByCell.get(cellKey(cell.caseId, cell.deviceId)) ?? []),
        environmentLabel: environmentLabel(facts),
        comparison,
        serverSegment,
        comparisonKey: serverSegment
          ? `segment:${serverSegment}`
          : `unknown:${runKeyOf(run)}\u0000${cellKey(cell.caseId, cell.deviceId)}`,
        stable: comparison?.stable === true,
        cleanup: value.run.cleanupErrors?.filter(issue => issue.deviceId === cell.deviceId).map(issue => issue.code) ?? [],
      });
      grouped.set(key, items);
    }
  }
  return [...grouped.entries()].map(([key, items]) => {
    // Group consecutive runs with the same server-provided segment. A missing
    // segment is unique to its cell, so unknown runs stay independent.
    const segments: TrendSegment[] = [];
    for (const item of items) {
      const current = segments[segments.length - 1];
      if (current && current.comparisonKey === item.comparisonKey) {
        current.cells.push(item);
      } else {
        segments.push({
          key: "",
          comparisonKey: item.comparisonKey,
          serverSegment: item.serverSegment,
          cells: [item],
        });
      }
    }
    for (const segment of segments) {
      segment.cells.sort((left, right) =>
        Date.parse(runStartedAt(right.run) || right.run.createdAt) - Date.parse(runStartedAt(left.run) || left.run.createdAt));
      segment.key = `${segment.comparisonKey}\u0001${representativeRunId(segment.cells)}`;
    }
    const first = items[0];
    return {
      key,
      appScope: first.appScope,
      appName: first.appName || first.run.appName || "未命名应用",
      casePath: first.cell.casePath || first.cell.caseId.split("#", 1)[0],
      deviceId: first.cell.deviceId,
      title: first.cell.title || caseFileName(first.cell.caseId),
      segments,
    };
  }).sort((left, right) => Number(isAttentionRow(right)) - Number(isAttentionRow(left)));
}

type OpenTrendCell = (workspaceId: string, runId: string, cell: RunCell) => void;

function TrendMarker({ item, onOpen }: { item: TrendCell; onOpen: OpenTrendCell }) {
  const origin = item.run.rerunOf ? "复跑" : "首跑";
  const comparisonReason = item.comparison?.reason?.trim();
  const providers = (item.comparison?.providers ?? []).filter(provider => provider.trim());
  const title = [
    item.appName,
    item.run.runId,
    origin,
    item.environmentLabel,
    !item.serverSegment && "输入未知",
    comparisonReason,
    providers.length > 0 && `提供者 ${providers.join("；")}`,
  ].filter(Boolean).join(" · ");
  return (
    <button
      type="button"
      className={"rt-marker is-" + item.cell.status}
      title={title}
      aria-label={`打开运行 ${item.run.runId}，${origin}`}
      onClick={() => onOpen(item.run.workspaceId, item.run.runId, item.cell)}
    >
      <RunStatusBadge
        status={item.cell.status}
        reason={item.cell.reason}
        label={isNotApplicableCell(item.cell) ? "不适用" : undefined}
        dot
      />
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
  onOpen: OpenTrendCell;
}) {
  const groups = failureGroups(row.segments.flatMap(segment => segment.cells));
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
                title={`${item.appName} · ${item.run.runId} · ${item.cell.reason ?? "未记录失败原因"}`}
                onClick={() => onOpen(item.run.workspaceId, item.run.runId, item.cell)}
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
  onOpen: OpenTrendCell;
}) {
  const items = row.segments.flatMap(segment => segment.cells);
  const regression = durationRegression(row.segments[0]?.cells ?? []);
  const recovered = recoveredReruns(items);
  const facts: string[] = [];
  const segment = row.segments[0]?.cells ?? [];
  const mix = verdictMix(segment);
  const attempts = segment.map(item => attemptMix([item])).find(result => result.mixed);
  if (mix.mixed) facts.push(`同格结果在 ${mix.labels.join("、")} 间波动`);
  if (attempts) {
    const parts: string[] = [];
    if (attempts.passed) parts.push(`${attempts.passed} 次通过`);
    if (attempts.failed) parts.push(`${attempts.failed} 次失败`);
    if (attempts.unstable) parts.push(`${attempts.unstable} 次不稳定`);
    if (attempts.unverified) parts.push(`${attempts.unverified} 次无法判定`);
    facts.push(`同轮 ${attempts.count} 次执行中 ${parts.join("、")}`);
  }
  if (!facts.length && !regression && !recovered.length) return null;
  return (
    <section className="rt-diagnostics" aria-label={`${row.title} 趋势诊断`}>
      {facts.map(fact => <Badge tone="warn" key={fact}>{fact}</Badge>)}
      {regression && (
        <button
          type="button"
          className="rt-diagnostic-link"
          title={`最新 ${compactDuration(latestDuration(regression.cell))}，上次稳定通过 ${compactDuration(latestDuration(regression.baselineCell))}`}
          onClick={() => onOpen(regression.cell.run.workspaceId, regression.cell.run.runId, regression.cell.cell)}
        >
          耗时回退 +{formatDuration(Math.round(regression.increase))} · {regression.ratio.toFixed(1)}×
        </button>
      )}
      {recovered.slice(0, 2).map(({ original, rerun: item }) => (
        <button
          type="button"
          className="rt-diagnostic-link is-recovered"
          key={item.run.runId}
          title={`${item.run.runId} · 同格复跑通过，原始结论保留在 ${original.run.runId}`}
          onClick={() => onOpen(item.run.workspaceId, item.run.runId, item.cell)}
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
  onOpen: OpenTrendCell;
}) {
  const [expanded, setExpanded] = useState(false);
  const facts = rowFacts(row);
  const latest = facts.current;
  const regression = durationRegression(row.segments[0]?.cells ?? []);
  if (!latest) return null;
  const visibleSegments = expanded ? row.segments : row.segments.slice(0, 1);
  return (
    <article className={"rt-row" + (isAttentionRow(row) ? " needs-attention" : "")}>
      <div className="rt-row-head">
        <span className="rt-row-title">
          <strong title={row.casePath}>{row.title}</strong>
          <small>{row.appName} · {deviceName(row.deviceId, devices)}</small>
        </span>
        <span className="rt-row-summary">
          <RunStatusBadge
            status={latest.cell.status}
            reason={latest.cell.reason}
            label={isNotApplicableCell(latest.cell) ? "不适用" : undefined}
            dot
          />
          <span>{facts.rounds} 轮</span>
          {facts.notApplicable > 0 && <Badge tone="muted">{facts.notApplicable} 轮不适用</Badge>}
          {facts.failures > 0 && <Badge tone="err">{facts.failures} 轮失败</Badge>}
          {facts.unverified > 0 && <Badge tone="warn">{facts.unverified} 轮无法判定</Badge>}
          {facts.unstable > 0 && <Badge tone="warn">{facts.unstable} 轮不稳定</Badge>}
          {facts.blocked > 0 && <Badge tone="warn">{facts.blocked} 轮阻塞</Badge>}
          {facts.interrupted > 0 && <Badge tone="warn">{facts.interrupted} 轮中断</Badge>}
          {facts.evidence > 0 && <Badge tone="warn">{facts.evidence} 轮缺证</Badge>}
          {facts.cleanup > 0 && <Badge tone="warn">{facts.cleanup} 轮清理异常</Badge>}
          {facts.changed && !facts.failures && !facts.unverified && !facts.unstable && !facts.blocked && !facts.interrupted && (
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
        const environments = [...new Set(segment.cells.map(item => item.environmentLabel))];
        const reasons = segmentReasons(segment);
        const providers = segmentProviders(segment);
        const unknown = !segment.serverSegment;
        return (
          <section className="rt-segment" key={segment.key}>
            <div className="rt-segment-head">
              <span title={environments.join("\n")}>{environments.join(" / ")}</span>
              {unknown && (
                <Badge tone="warn" title={reasons.join("；") || "服务端未给出对照分段，该次运行独立显示"}>
                  输入未知
                </Badge>
              )}
              {!unknown && index > 0 && <Badge tone="muted">历史分段</Badge>}
              {index === 0 && regression && (
                <Badge tone="warn" title="同分段相比上次稳定通过增加至少 1 秒且增幅达到 20%">耗时回退</Badge>
              )}
            </div>
            {(reasons.length > 0 || providers.length > 0) && (
              <div className="rq-note" style={{ alignItems: "flex-start" }}>
                {reasons.length > 0 && (
                  <span
                    className="s4-preflight-context"
                    title={reasons.join("\n")}
                    style={{ minWidth: 0, overflowWrap: "anywhere" }}
                  >
                    原因：{reasons.join("；")}
                  </span>
                )}
                {providers.length > 0 && (
                  <span
                    className="s4-preflight-context"
                    title={providers.join("\n")}
                    style={{ minWidth: 0, overflowWrap: "anywhere" }}
                  >
                    提供者：{providers.join("；")}
                  </span>
                )}
              </div>
            )}
            <div className="rt-timeline" aria-label={`${row.title} 最近趋势`}>
              {segment.cells.map(item => (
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
          {expanded ? "收起历史分段" : `展开 ${row.segments.length - 1} 段历史分段`}
        </button>
      )}
    </article>
  );
}

export function RunTrends({ onClose, runs, appOptions, onOpenCell, onOpenRun, workspaces = [] }: {
  onClose: () => void;
  runs: ApplicationRun[];
  appOptions: RunAppOption[];
  onOpenCell: OpenTrendCell;
  onOpenRun?: (workspaceId: string, runId: string) => void;
  workspaces?: readonly QualityWorkspace[];
}) {
  const [view, setView] = useState<"cases" | "quality">(runs.length ? "cases" : "quality");
  const [details, setDetails] = useState<Record<string, Detail>>({});
  const [limit, setLimit] = useState(batchSize);
  const [visibleRows, setVisibleRows] = useState(24);
  const [mode, setMode] = useState("all");
  const [appFilter, setAppFilter] = useState("all");
  const [reason, setReason] = useState("");
  useEffect(() => {
    if (appFilter !== "all" && !appOptions.some(item => item.key === appFilter)) {
      setAppFilter("all");
    }
  }, [appFilter, appOptions]);
  useEffect(() => {
    setLimit(batchSize);
    setVisibleRows(24);
    setReason("");
  }, [appFilter]);
  const selectedApp = useMemo(
    () => appFilter === "all" ? undefined : appOptions.find(item => item.key === appFilter),
    [appFilter, appOptions],
  );
  const filteredRuns = useMemo(() => {
    const seen = new Set<string>();
    return runs.filter(run => {
      const key = runKeyOf(run);
      if (seen.has(key)) return false;
      seen.add(key);
      return !selectedApp || runMatchesApp(run, selectedApp, appOptions);
    });
  }, [runs, selectedApp, appOptions]);
  // Completed runs are immutable, so a finished run's cached detail never
  // needs refetching when the list refreshes.
  const page = useMemo(() => filteredRuns.slice(0, limit), [filteredRuns, limit]);
  const pendingIds = page
    .filter(run => !details[runKeyOf(run)])
    .slice(0, batchSize)
    .map(runKeyOf)
    .join("\n");
  useEffect(() => {
    if (!pendingIds) return;
    let active = true;
    const load = async (id: string): Promise<[string, Detail]> => {
      const separator = id.indexOf("\u0000");
      const workspaceId = id.slice(0, separator);
      const runId = id.slice(separator + 1);
      try {
        return [id, { value: await getRun(workspaceId, runId, true) }];
      } catch (reason) {
        return [id, { error: reason instanceof Error ? reason.message : "运行详情读取失败" }];
      }
    };
    void Promise.all(pendingIds.split("\n").map(load)).then(results => {
      if (active) setDetails(previous => ({ ...previous, ...Object.fromEntries(results) }));
    });
    return () => { active = false; };
  }, [pendingIds]);

  const scoped = useMemo(
    () => page.map(run => details[runKeyOf(run)]).filter((entry): entry is Detail => Boolean(entry)),
    [page, details],
  );
  const rows = useMemo(() => {
    const values = trendRows(details, page, appOptions);
    return selectedApp ? values.filter(row => trendRowMatchesApp(row, selectedApp)) : values;
  }, [details, page, selectedApp, appOptions]);
  const attention = rows.filter(isAttentionRow);
  const groups = useMemo(() => failureGroups(rows.flatMap(row => row.segments.flatMap(segment => segment.cells))), [rows]);
  const filtered = (mode === "attention" ? attention : rows).filter(row => !reason ||
    row.segments.some(segment => segment.cells.some(item => isFailureStatus(item.cell.status) && reasonLabel(item.cell.reason) === reason)));
  const devices = scoped.flatMap(entry => "value" in entry ? entry.value.run.snapshot?.devices ?? [] : []);
  const workspaceOptions = useMemo(() => {
    const seen = new Set(workspaces.map(item => item.workspaceId));
    const options: QualityWorkspace[] = [...workspaces];
    for (const run of runs) {
      if (!seen.has(run.workspaceId)) {
        seen.add(run.workspaceId);
        options.push({ workspaceId: run.workspaceId });
      }
    }
    return options;
  }, [workspaces, runs]);

  return (
    <Dialog open onClose={onClose} title="历史质量趋势">
      <div className="rt-panel">
        <SegmentedControl
          ariaLabel="趋势视图"
          value={view}
          onChange={id => setView(id as "cases" | "quality")}
          items={[
            { id: "cases", label: "用例趋势" },
            { id: "quality", label: "版本与资产" },
          ]}
        />
        {view === "quality" ? (
          <RunQuality
            workspaces={workspaceOptions}
            defaultWorkspaceId={runs[0]?.workspaceId}
            onOpenRun={onOpenRun}
          />
        ) : (
          <>
        <div className="rt-toolbar">
          <div style={{ display: "flex", alignItems: "center", flexWrap: "wrap", gap: "var(--s2)", minWidth: 0 }}>
            <SegmentedControl ariaLabel="趋势范围" value={mode} onChange={setMode} items={[
              { id: "all", label: `全部 ${rows.length}` },
              { id: "attention", label: `有异常 ${attention.length}` },
            ]} />
            {appOptions.length > 1 && (
              <select
                value={appFilter}
                aria-label="按应用筛选"
                onChange={event => setAppFilter(event.target.value)}
              >
                <option value="all">全部应用</option>
                {appOptions.map(item => (
                  <option key={item.key} value={item.key}>{appOptionLabel(item, appOptions)}</option>
                ))}
              </select>
            )}
          </div>
          <small>最近 {page.length} 次已结束运行 · 按输入对照分段</small>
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
          const key = runKeyOf(run);
          const entry = details[key];
          return entry && "error" in entry
            ? <p role="alert" key={key}>{run.appName} · {run.runId} · {entry.error}</p>
            : null;
        })}
        {filtered.length > 0 ? (
          <div className="rt-list">
            {filtered.slice(0, visibleRows).map(row => (
              <TrendRowView key={row.key} row={row} devices={devices} onOpen={onOpenCell} />
            ))}
          </div>
        ) : pendingIds ? <Skeleton lines={6} /> : (
          <EmptyState
            title={rows.length
              ? "已读记录中没有异常格"
              : appFilter !== "all"
                ? "这个应用暂无已结束的运行结果"
                : "暂无已结束的运行结果"}
          />
        )}
        {filtered.length > visibleRows && (
          <Button variant="secondary" onClick={() => setVisibleRows(count => count + 24)}>显示更多结果格</Button>
        )}
        {limit < filteredRuns.length && (
          <Button variant="secondary" disabled={!!pendingIds} onClick={() => setLimit(count => count + batchSize)}>
            读取更早的运行
          </Button>
        )}
          </>
        )}
      </div>
    </Dialog>
  );
}
