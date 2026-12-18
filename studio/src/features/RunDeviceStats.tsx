import { useEffect, useMemo, useState } from "react";
import { ArrowDownWideNarrow, ArrowUpNarrowWide, ChartColumn, Clock } from "lucide-react";
import type { RunCell } from "../run-submission";
import { deviceName, formatDuration } from "../run-submission";
import type { DeviceRunStats as DeviceSummary, DeviceTiming, RunDeviceSnapshot } from "../generated/protocol";
import { deviceSummaryLine } from "../device-display";
import { Badge, Button, Drawer, EmptyState, SegmentedControl } from "../ui";
import { runStatus } from "../studio-state";
import {
  type DeviceRunStats,
  type TimeMetric,
  devicePhaseTimings,
  deviceRunStats,
  phaseLabel,
  SLOW_CASE_THRESHOLD_MS,
  slowestCases,
  sortDevicesByWallTime,
} from "./device-timing";
import "./RunDeviceStats.css";

/* 设备耗时统计的视图层：矩阵列头里的实时进度徽章、
   点击列头打开的耗时分析抽屉、慢用例与分阶段拆解。
   只展示 run.get 返回的实际数据，timings 缺失时对应区块整体隐藏。 */

type Devices = readonly RunDeviceSnapshot[];

function useNow(live: boolean) {
  // 运行中的设备需要毫秒级滚动计时；全部终态后冻结。
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!live) return;
    const timer = window.setInterval(() => setNow(Date.now()), 200);
    return () => window.clearInterval(timer);
  }, [live]);
  return now;
}

/* 列头里的每设备统计：进度条与通过/失败文字 + 实时执行耗时。点击打开详情。 */
export function DeviceColumnStats({
  stats,
  devices,
  onOpen,
}: {
  stats: DeviceRunStats;
  devices: Devices;
  onOpen: (deviceId: string) => void;
}) {
  const attention = stats.failed + stats.unstable + stats.blocked + stats.interrupted;
  const passRatio = stats.total ? stats.passed / stats.total : 0;
  const unverifiedRatio = stats.total ? stats.unverified / stats.total : 0;
  const failRatio = stats.total ? Math.min(attention, stats.finished) / stats.total : 0;
  let outcome = `${stats.passed} 通过`;
  if (stats.batchPhase === "preparing") outcome = "准备中";
  else if (stats.batchPhase === "finishing") outcome = "收尾中";
  else if (stats.batchPhase === "running") outcome = `运行中 · ${stats.finished}/${stats.total}`;
  else if (stats.queued === stats.total) outcome = "排队中";
  else if (stats.live) outcome = `运行中 · ${stats.finished}/${stats.total}`;
  else if (attention || stats.unverified) {
    const parts = [`${stats.passed} 通过`];
    if (attention) parts.push(`${attention} ${stats.failed === attention ? "失败" : "异常"}`);
    if (stats.unverified) parts.push(`${stats.unverified} 无法判定`);
    outcome = parts.join(" · ");
  }
  else if (stats.passed === stats.total) outcome = `${stats.passed} 全部通过`;
  else if (stats.skipped || stats.cancelled) outcome = `${stats.finished}/${stats.total} 已结束`;
  return (
    <button
      type="button"
      className="rds-column"
      onClick={() => onOpen(stats.deviceId)}
      title={`${deviceName(stats.deviceId, devices)} ${stats.hasBatch ? "设备总耗时（含准备与收尾）" : "用例执行耗时"}与进度详情`}
    >
      <span className="rds-column-progress">
        <span
          className="rds-progress"
          role="progressbar"
          aria-label={`${deviceName(stats.deviceId, devices)} 进度`}
          aria-valuemin={0}
          aria-valuemax={stats.total}
          aria-valuenow={stats.finished}
          title={`${stats.finished}/${stats.total} 完成`}
        >
          <span className="rds-progress-pass" style={{ width: `${passRatio * 100}%` }} />
          {stats.unverified > 0 && (
            <span
              className="rds-progress-unverified"
              style={{ width: `${unverifiedRatio * 100}%`, left: `${passRatio * 100}%` }}
            />
          )}
          <span
            className="rds-progress-fail"
            style={{ width: `${failRatio * 100}%`, left: `${(passRatio + unverifiedRatio) * 100}%` }}
          />
        </span>
        <span className="rds-column-outcome">{outcome}</span>
      </span>
      <span className={"rds-column-clock" + (stats.live ? " is-live" : "")}>
        <Clock size={11} strokeWidth={1.75} aria-hidden="true" />
        {stats.wallMs !== undefined ? formatDuration(stats.wallMs) : "—"}
      </span>
    </button>
  );
}

function PhaseBars({ timings, deviceId }: { timings: readonly DeviceTiming[] | undefined; deviceId: string }) {
  const rows = devicePhaseTimings(timings, deviceId);
  if (!rows.length) return null;
  const max = Math.max(...rows.map(row => row.durationMs), 1);
  return (
    <section className="rds-block" aria-label="分阶段耗时">
      <h3 className="rds-block-title">
        阶段累计耗时（部分阶段重叠）
      </h3>
      <div className="rds-phases">
        {rows.map(row => (
          <div className="rds-phase-row" key={row.phase}>
            <span className="rds-phase-label">{phaseLabel(row.phase)}</span>
            <span className="rds-phase-track">
              <span
                className="rds-phase-fill"
                style={{ width: `${Math.max(2, (row.durationMs / max) * 100)}%` }}
              />
            </span>
            <span className="rds-phase-value">{formatDuration(row.durationMs)}</span>
            {row.distribution && row.distribution.count > 1 && (
              <small className="rds-phase-samples">
                {row.distribution.count} 次 · P50 {formatDuration(row.distribution.p50Ms)}
                {" · "}P95 {formatDuration(row.distribution.p95Ms)} · 最大 {formatDuration(row.distribution.maxMs)}
              </small>
            )}
          </div>
        ))}
      </div>
    </section>
  );
}

const COLLAPSED_SLOW_CASE_COUNT = 6;

function SlowestList({
  stats,
  cells,
  now,
  devices,
  onOpenCell,
}: {
  stats: DeviceRunStats | undefined;
  cells: RunCell[];
  now: number;
  devices: Devices;
  onOpenCell?: (cell: RunCell) => void;
}) {
  const [metric, setMetric] = useState<TimeMetric>("actual");
  const [expanded, setExpanded] = useState(false);
  const scope = stats ? cells.filter(cell => cell.deviceId === stats.deviceId) : cells;
  const limit = Math.max(scope.length, 1);
  const actualRows = slowestCases(scope, now, limit, "actual");
  const automationRows = slowestCases(scope, now, limit, "automation");
  const hasReviews = scope.some(cell => cell.aiTiming?.requests);
  const aiRows = hasReviews ? slowestCases(scope, now, limit, "ai") : [];
  if (!actualRows.length) return null;
  const measured = automationRows.length > 0;
  const sortBy = measured && (metric !== "ai" || hasReviews) ? metric : "actual";
  const rankedRows = { actual: actualRows, automation: automationRows, ai: aiRows }[sortBy];
  const actualSlowRows = actualRows.filter(row => row.durationMs > SLOW_CASE_THRESHOLD_MS);
  const automationSlowRows = automationRows.filter(row => (row.automationMs ?? 0) > SLOW_CASE_THRESHOLD_MS);
  const slowCells = new Set([...actualSlowRows, ...automationSlowRows].map(row => row.cell));
  const slowCellCount = slowCells.size;
  const actualPeak = actualRows[0]?.cell;
  const automationPeak = automationRows[0]?.cell;
  const rows = rankedRows;
  const visibleRows = expanded ? rows : rows.slice(0, COLLAPSED_SLOW_CASE_COUNT);
  const max = Math.max(...visibleRows.map(row => row.sortMs), 1);
  return (
    <section className="rds-block" aria-label="慢格与最长耗时">
      <div className="rds-slow-head">
        <h3 className="rds-block-title">
          慢用例排行
          <small className="rds-missing">
            {">"}30 秒 {slowCellCount} 格 · 实际 {actualSlowRows.length} · 自动化 {automationSlowRows.length}
          </small>
        </h3>
        {measured && <SegmentedControl
          ariaLabel="慢用例耗时口径"
          items={[
            { id: "actual", label: "实际" },
            { id: "automation", label: "自动化" },
            ...(hasReviews ? [{ id: "ai", label: "AI 等待" }] : []),
          ]}
          value={sortBy}
          onChange={id => setMetric(id as TimeMetric)}
        />}
      </div>
      {rows.length === 0 ? (
        <p className="rds-missing">当前耗时口径没有可排序的慢格。</p>
      ) : (
        <>
          <ol className="rds-slowest">
            {visibleRows.map((row, index) => {
              const attempt = row.cell.attempt ?? 1;
              const status = runStatus(row.status).label;
              const actualMarker = row.cell === actualPeak ? "实际峰" : "";
              const automationMarker = row.cell === automationPeak ? "自动化峰" : "";
              const secondaryTiming = [
                sortBy !== "actual" && `实际 ${formatDuration(row.durationMs)}`,
                sortBy !== "automation" && row.automationMs !== undefined && `自动化 ${formatDuration(row.automationMs)}`,
              ].filter(Boolean).join(" · ");
              return (
                <li key={`${row.caseId}:${row.deviceId}:${attempt}`}>
                  <button
                    type="button"
                    className="rds-slow-row"
                    onClick={() => onOpenCell?.(row.cell)}
                    disabled={!onOpenCell}
                    title={`${row.caseId}${onOpenCell ? " · 打开原尝试" : ""}`}
                    aria-label={`${row.title}，${deviceName(row.deviceId, devices)}，第 ${attempt} 次，${status}${onOpenCell ? "，打开原尝试" : ""}`}
                  >
                    <span className="rds-slow-rank">{index + 1}</span>
                    <span className="rds-slow-copy">
                      <strong>{row.title}</strong>
                      <small>
                        {deviceName(row.deviceId, devices)} · 第 {attempt} 次 · {status}
                        {actualMarker && <Badge tone="info">{actualMarker}{row.durationMs > SLOW_CASE_THRESHOLD_MS ? " >30 秒" : ""}</Badge>}
                        {automationMarker && <Badge tone="info">{automationMarker}{(row.automationMs ?? 0) > SLOW_CASE_THRESHOLD_MS ? " >30 秒" : ""}</Badge>}
                      </small>
                    </span>
                    <span className="rds-slow-track">
                      <span
                        className={"rds-slow-fill is-" + row.status}
                        style={{ width: `${Math.max(2, (row.sortMs / max) * 100)}%` }}
                      />
                    </span>
                    <span className="rds-slow-value">
                      {formatDuration(row.sortMs)}
                      {secondaryTiming && <small>{secondaryTiming}</small>}
                    </span>
                  </button>
                </li>
              );
            })}
          </ol>
          {rows.length > COLLAPSED_SLOW_CASE_COUNT && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              aria-expanded={expanded}
              onClick={() => setExpanded(value => !value)}
            >
              {expanded ? "收起排行" : `展开全部 ${rows.length} 格`}
            </Button>
          )}
        </>
      )}
    </section>
  );
}

/* 耗时分析抽屉：单设备视图（分阶段 + 该设备慢格）或
   跨设备总览（按设备执行耗时排序 + 实际与自动化慢格）。 */
export function DeviceTimingDrawer({
  open,
  deviceId,
  cells,
  deviceStats,
  devices,
  timings,
  onClose,
  onOpenCell,
}: {
  open: boolean;
  deviceId: string;
  cells: RunCell[];
  deviceStats: readonly DeviceSummary[];
  devices: Devices;
  timings: readonly DeviceTiming[] | undefined;
  onClose: () => void;
  onOpenCell?: (cell: RunCell) => void;
}) {
  const anyLive = deviceStats.some(row => row.batchPhase || row.running);
  const now = useNow(open && anyLive);
  const [orderDesc, setOrderDesc] = useState(true);
  const stats = useMemo(
    () => deviceStats.map(row => deviceRunStats(row, now)),
    [deviceStats, now],
  );
  const sorted = useMemo(() => {
    const list = sortDevicesByWallTime(stats);
    return orderDesc ? list : list.reverse();
  }, [stats, orderDesc]);
  const focused = deviceId ? stats.find(item => item.deviceId === deviceId) : undefined;
  const title = focused
    ? `${deviceName(focused.deviceId, devices)} · 耗时分析`
    : "设备耗时分析";

  return (
    <Drawer open={open} onClose={onClose} title={title} width={560} className="rds-drawer">
      {!cells.length ? (
        <EmptyState title="还没有计时数据" description="运行产生结果格后，这里会显示每台设备的耗时与进度。" />
      ) : (
        <>
          {!focused && (
            <div className="rds-toolbar">
              <SegmentedControl
                ariaLabel="设备耗时排序"
                items={[
                  { id: "desc", label: "慢在前" },
                  { id: "asc", label: "快在前" },
                ]}
                value={orderDesc ? "desc" : "asc"}
                onChange={id => setOrderDesc(id !== "asc")}
              />
              {orderDesc
                ? <ArrowDownWideNarrow size={15} strokeWidth={1.75} aria-hidden="true" />
                : <ArrowUpNarrowWide size={15} strokeWidth={1.75} aria-hidden="true" />}
            </div>
          )}
          {focused ? (
            <DeviceFocusSection stats={focused} timings={timings} cells={cells} />
          ) : (
            <section className="rds-block" aria-label="设备耗时对比">
              <h3 className="rds-block-title">
                <ChartColumn size={14} strokeWidth={1.75} aria-hidden="true" />
                {stats.some(row => row.hasBatch) ? "设备总耗时（含准备与收尾）" : "用例执行耗时"}
              </h3>
              <DeviceComparison rows={sorted} devices={devices} />
            </section>
          )}
          <SlowestList
            stats={focused}
            cells={cells}
            now={now}
            devices={devices}
            onOpenCell={onOpenCell}
          />
        </>
      )}
    </Drawer>
  );
}

function DeviceFocusSection({
  stats,
  timings,
  cells,
}: {
  stats: DeviceRunStats;
  timings: readonly DeviceTiming[] | undefined;
  cells: RunCell[];
}) {
  const slowestTitle = stats.automationStats?.slowestCaseId
    ? cells.find(cell => cell.deviceId === stats.deviceId && cell.caseId === stats.automationStats?.slowestCaseId)?.title
      || stats.automationStats.slowestCaseId.split("#").pop()
      || stats.automationStats.slowestCaseId
    : undefined;
  return (
    <>
      <section className="rds-block" aria-label="设备进度">
        <div className="rds-focus-stats">
          <span><strong>{stats.passed}</strong> 通过</span>
          <span><strong>{stats.failed}</strong> 失败</span>
          {stats.unverified > 0 && <span><strong>{stats.unverified}</strong> 无法判定</span>}
          {stats.unstable > 0 && <span><strong>{stats.unstable}</strong> 不稳定</span>}
          {stats.blocked > 0 && <span><strong>{stats.blocked}</strong> 阻塞</span>}
          {stats.interrupted > 0 && <span><strong>{stats.interrupted}</strong> 中断</span>}
          {stats.skipped > 0 && <span><strong>{stats.skipped}</strong> 跳过</span>}
          {stats.cancelled > 0 && <span><strong>{stats.cancelled}</strong> 取消</span>}
          {stats.running > 0 && <span className="rds-live"><strong>{stats.running}</strong> 运行中</span>}
          {stats.queued > 0 && <span><strong>{stats.queued}</strong> 排队</span>}
          {stats.startedAt && <span>首格开始 {new Date(stats.startedAt).toLocaleString("zh-CN", { hour12: false })}</span>}
          {stats.finishedAt && <span>末格结束 {new Date(stats.finishedAt).toLocaleString("zh-CN", { hour12: false })}</span>}
        </div>
        <dl className="rds-timing-grid">
          <div>
            <dt>设备总耗时</dt>
            <dd>{stats.wallMs !== undefined ? formatDuration(stats.wallMs) : "—"}</dd>
          </div>
          <div>
            <dt>自动化执行</dt>
            <dd>{stats.automationMs !== undefined ? formatDuration(stats.automationMs) : "—"}</dd>
          </div>
          <div>
            <dt>用例执行</dt>
            <dd>{stats.executionMs !== undefined ? formatDuration(stats.executionMs) : "—"}</dd>
          </div>
          <div>
            <dt>AI 并发占用</dt>
            <dd>{stats.aiTiming?.inFlight ? "等待响应" : stats.aiTiming ? formatDuration(stats.aiTiming.durationMs) : "—"}</dd>
          </div>
          <div>
            <dt>AI 调用累计</dt>
            <dd>{stats.aiTiming ? formatDuration(stats.aiTiming.cumulativeMs) : "—"}</dd>
          </div>
          <div>
            <dt>AI 请求</dt>
            <dd>{stats.aiTiming ? `${stats.aiTiming.requests} 次 · ${stats.aiTiming.failures} 失败` : "—"}</dd>
          </div>
        </dl>
        {!stats.aiTiming && <div className="rds-missing">AI 耗时未记录</div>}
        {(stats.aiTiming?.p50Ms !== undefined || stats.automationStats) && (
          <div className="rds-distributions">
            {stats.aiTiming?.p50Ms !== undefined && (
              <span>
                单次 AI 审查 P50 {formatDuration(stats.aiTiming.p50Ms)}
                {stats.aiTiming.p95Ms !== undefined && <> · P95 {formatDuration(stats.aiTiming.p95Ms)}</>}
                {stats.aiTiming.maxMs !== undefined && <> · 最大 {formatDuration(stats.aiTiming.maxMs)}</>}
              </span>
            )}
            {stats.automationStats && (
              <span>
                自动化执行 {stats.automationStats.count} 次 · P50 {formatDuration(stats.automationStats.p50Ms)}
                {" · "}P95 {formatDuration(stats.automationStats.p95Ms)}
                {" · "}最大 {formatDuration(stats.automationStats.maxMs)}
                {slowestTitle && <> · 最慢 {slowestTitle}</>}
              </span>
            )}
          </div>
        )}
      </section>
      <PhaseBars timings={timings} deviceId={stats.deviceId} />
    </>
  );
}

function DeviceComparison({ rows, devices }: { rows: DeviceRunStats[]; devices: Devices }) {
  const timed = rows.filter(row => row.wallMs !== undefined);
  if (!timed.length) {
    return <EmptyState title="设备尚未计时" description="首格开始后，这里按设备执行耗时排列各设备。" />;
  }
  const max = Math.max(...timed.map(row => row.wallMs!), 1);
  return (
    <div className="rds-compare">
      {rows.map(row => {
        const device = devices.find(item => item.deviceId === row.deviceId);
        const ratio = row.wallMs !== undefined ? row.wallMs / max : 0;
        return (
          <div className="rds-compare-row" key={row.deviceId}>
            <span className="rds-compare-name" title={row.deviceId}>
              {deviceName(row.deviceId, devices)}
              {device && <small>{deviceSummaryLine(device)}</small>}
            </span>
            <span className="rds-compare-track">
              <span
                className={"rds-compare-fill" + (row.live ? " is-live" : "") + (row.failed ? " has-failed" : "")}
                style={{ width: `${Math.max(row.wallMs !== undefined ? 2 : 0, ratio * 100)}%` }}
              />
            </span>
            <span className="rds-compare-value">
              {row.wallMs !== undefined ? formatDuration(row.wallMs) : "—"}
            </span>
            <span className="rds-compare-count">{row.finished}/{row.total}</span>
          </div>
        );
      })}
    </div>
  );
}

/* 矩阵列头单元：设备名 + 概要行 + 实时统计按钮。 */
export function DeviceMatrixHeadCell({
  deviceId,
  devices,
  summary,
  onOpen,
}: {
  deviceId: string;
  devices: Devices;
  summary?: DeviceSummary;
  onOpen: (deviceId: string) => void;
}) {
  const now = useNow(Boolean(summary?.batchPhase || summary?.running));
  const device = devices.find(item => item.deviceId === deviceId);
  return (
    <div className="rds-head-cell">
      <span className="rds-head-name">
        <strong>{deviceName(deviceId, devices)}</strong>
        {device && <small>{deviceSummaryLine(device)}</small>}
      </span>
      {summary && <DeviceColumnStats stats={deviceRunStats(summary, now)} devices={devices} onOpen={onOpen} />}
    </div>
  );
}
