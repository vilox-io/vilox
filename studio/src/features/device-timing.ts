import type { DeviceTiming, DeviceRunStats as DeviceSummary } from "../generated/protocol";
import type { RunCell } from "../run-submission";
import { cellKey, isRunActive } from "../run-submission";

// Count each planned cell once, but include all its attempts in the device interval.
export function timingMatrix(matrix: RunCell[], attempts: RunCell[] = []) {
  const intervals = new Map<string, { startedAt?: string; finishedAt?: string }>();
  for (const row of attempts) {
    if (!row.startedAt || row.status === "queued") continue;
    const id = cellKey(row.caseId, row.deviceId);
    const interval = intervals.get(id) ?? {};
    if (!interval.startedAt || Date.parse(row.startedAt) < Date.parse(interval.startedAt)) interval.startedAt = row.startedAt;
    if (row.finishedAt && (!interval.finishedAt || Date.parse(row.finishedAt) > Date.parse(interval.finishedAt))) {
      interval.finishedAt = row.finishedAt;
    }
    intervals.set(id, interval);
  }
  return matrix.map(cell => ({ ...cell, ...intervals.get(cellKey(cell.caseId, cell.deviceId)) }));
}

export const TIMING_PHASES = ["prepare", "proxy", "launch", "screenshot", "tree", "observation", "cleanup"] as const;

export function phaseLabel(phase: string) {
  switch (phase) {
    case "prepare": return "准备";
    case "proxy": return "代理";
    case "launch": return "启动";
    case "screenshot": return "截图";
    case "tree": return "界面树";
    case "observation": return "图树联合采集";
    case "cleanup": return "清理";
    default: return phase;
  }
}

function parseTime(value?: string) {
  if (!value) return undefined;
  const time = Date.parse(value);
  if (!Number.isFinite(time)) return undefined;
  // The Engine writes sub-millisecond timestamps. Round the interval only once.
  const fraction = value.match(/\.\d{3}(\d+)/)?.[1];
  return fraction ? time + Number(`0.${fraction}`) : time;
}

/* 单格耗时（毫秒）：终态格用 startedAt 到 finishedAt 或 durationMs，
   运行中格用 startedAt 到 now 实时滚动，排队格返回 undefined 不计时。 */
export function cellElapsedMs(cell: RunCell, now: number) {
  if (cell.status === "queued") return undefined;
  const start = parseTime(cell.startedAt);
  if (isRunActive(cell.status)) {
    if (start !== undefined && now >= start) return Math.round(now - start);
    return undefined;
  }
  const end = parseTime(cell.finishedAt);
  if (start !== undefined && end !== undefined && end >= start) return Math.round(end - start);
  if (Number.isFinite(cell.durationMs) && cell.durationMs >= 0) return cell.durationMs;
  return undefined;
}

export type DeviceRunStats = DeviceSummary & {
  wallMs?: number;
  executionMs?: number;
  live: boolean;
  hasBatch: boolean;
};

function elapsed(start: number, now: number) {
  return Math.max(0, Math.round(now - start));
}

// Only live clocks advance locally. Completed intervals come from run.get.
export function deviceRunStats(summary: DeviceSummary, now: number): DeviceRunStats {
  const start = parseTime(summary.startedAt);
  const executionMs = summary.running && start !== undefined ? elapsed(start, now) : summary.durationMs;
  const batchStart = parseTime(summary.batchStartedAt);
  const batchMs = summary.batchPhase && batchStart !== undefined ? elapsed(batchStart, now) : summary.batchDurationMs;
  return {
    ...summary,
    live: Boolean(summary.batchPhase || summary.running),
    hasBatch: batchMs !== undefined,
    wallMs: batchMs ?? executionMs,
    executionMs,
  };
}

export function devicePhaseTimings(timings: readonly DeviceTiming[] | undefined, deviceId: string) {
  const rows = (timings ?? []).filter(row => row.deviceId === deviceId && Number.isFinite(row.durationMs));
  const byPhase = new Map<string, number>();
  for (const row of rows) {
    byPhase.set(row.phase, (byPhase.get(row.phase) ?? 0) + row.durationMs);
  }
  const known = TIMING_PHASES
    .filter(phase => byPhase.has(phase))
    .map(phase => ({ phase, durationMs: byPhase.get(phase)! }));
  const extra = [...byPhase.keys()]
    .filter(phase => !(TIMING_PHASES as readonly string[]).includes(phase))
    .map(phase => ({ phase, durationMs: byPhase.get(phase)! }));
  const all = [...known, ...extra];
  return all;
}

/* 设备排序：按墙钟降序（慢的在前），未计时设备排最后。 */
export function sortDevicesByWallTime(stats: DeviceRunStats[]) {
  return [...stats].sort((a, b) => {
    if (a.wallMs === undefined && b.wallMs === undefined) return a.deviceId.localeCompare(b.deviceId);
    if (a.wallMs === undefined) return 1;
    if (b.wallMs === undefined) return -1;
    return b.wallMs - a.wallMs;
  });
}

export type SlowCaseEntry = {
  caseId: string;
  deviceId: string;
  title: string;
  durationMs: number;
  status: string;
  cell: RunCell;
};

/* 慢用例 top N：按格耗时降序取最慢的用例执行，跨设备排列。 */
export function slowestCases(cells: RunCell[], now: number, limit = 10): SlowCaseEntry[] {
  const entries: SlowCaseEntry[] = [];
  for (const cell of cells) {
    const ms = cellElapsedMs(cell, now);
    if (ms === undefined) continue;
    entries.push({
      caseId: cell.caseId,
      deviceId: cell.deviceId,
      title: cell.title || cell.caseId.split("#").pop() || cell.caseId,
      durationMs: ms,
      status: cell.status,
      cell,
    });
  }
  return entries.sort((a, b) => b.durationMs - a.durationMs).slice(0, limit);
}
