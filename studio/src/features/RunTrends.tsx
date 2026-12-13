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

type TrendCell = {
  run: RunSummary;
  cell: RunCell;
  cleanup: boolean;
  durations: number[];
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
  const statuses = new Set(cells.map(item => item.cell.status));
  const durations = cells.flatMap(item => item.durations);
  const average = durations.length
    ? durations.reduce((total, value) => total + value, 0) / durations.length
    : undefined;
  return {
    current, rounds, executions: durations.length, failures, unstable, blocked, interrupted, evidence,
    changed: statuses.size > 1,
    average,
  };
}

function isAttentionRow(row: TrendRow) {
  return row.segments[0]?.some(item =>
    needsRerun(item.cell.status) || item.cell.evidenceIncomplete || item.cleanup) ?? false;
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
    const durations = new Map<string, number[]>();
    for (const attempt of value.result?.cells ?? []) {
      if (attempt.status !== "passed" && attempt.status !== "failed") continue;
      const key = trendIdentity(attempt);
      const values = durations.get(key) ?? [];
      values.push(attempt.durationMs);
      durations.set(key, values);
    }
    const environments = new Map<string, { environmentKey: string; environmentLabel: string; cleanup: boolean }>();
    for (const id of value.run.devices) {
      const facts = appEnvironment(value, id);
      environments.set(id, {
        environmentKey: facts.platform ? JSON.stringify(facts) : run.runId,
        environmentLabel: environmentLabel(facts),
        cleanup: value.run.cleanupErrors?.some(issue => issue.deviceId === id) ?? false,
      });
    }
    for (const cell of value.matrix) {
      const environment = environments.get(cell.deviceId);
      if (!environment) continue;
      const key = trendIdentity(cell);
      const items = grouped.get(key) ?? [];
      items.push({ run, cell, durations: durations.get(key) ?? [], ...environment });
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
        : item.durations.length ? formatDuration(item.cell.durationMs) : ""}</span>
      {item.cell.evidenceIncomplete && <TriangleAlert size={12} strokeWidth={1.75} aria-label="证据不完整" />}
      {item.cleanup && <span>清理异常</span>}
    </button>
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
          {facts.changed && !facts.failures && !facts.unstable && !facts.blocked && !facts.interrupted && (
            <Badge tone="info">有变动</Badge>
          )}
          {facts.average !== undefined && (
            <small>{facts.executions} 次执行平均 {formatDuration(Math.round(facts.average))}</small>
          )}
        </span>
      </div>
      {visibleSegments.map((segment, index) => {
        const representative = segment[0];
        return (
          <section className="rt-segment" key={representative.run.runId}>
            <div className="rt-segment-head">
              <span title={representative.environmentLabel}>{representative.environmentLabel}</span>
              {index > 0 && <Badge tone="muted">环境已变化</Badge>}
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
  const filtered = mode === "attention" ? attention : rows;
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
