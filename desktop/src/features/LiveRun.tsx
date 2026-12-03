import { CircleStop, Radio } from "lucide-react";
import type { RunCell, RunPlan, RunResult, RunStatus } from "../run-submission";
import { formatDuration, isRunActive, runDuration } from "../run-submission";
import { Badge, Button, StatStrip, StatusDot } from "../ui";

const runStates: Record<RunStatus, { label: string; tone: "ok" | "warn" | "err" | "info" | "muted" }> = {
  queued: { label: "运行中", tone: "muted" },
  running: { label: "运行中", tone: "info" },
  passed: { label: "通过", tone: "ok" },
  failed: { label: "失败", tone: "err" },
  skipped: { label: "跳过", tone: "muted" },
  cancelled: { label: "已取消", tone: "muted" },
};

export function runStatusLabel(status?: string) {
  return runStates[status as RunStatus]?.label ?? "运行中";
}

export function runStatusTone(status?: string) {
  return runStates[status as RunStatus]?.tone ?? "muted";
}

export function RunStatusBadge({ status }: { status?: string }) {
  return <Badge tone={runStatusTone(status)}>{runStatusLabel(status)}</Badge>;
}

export function countCells(cells: RunCell[]) {
  return {
    passed: cells.filter(cell => cell.status === "passed").length,
    failed: cells.filter(cell => cell.status === "failed").length,
    skipped: cells.filter(cell => cell.status === "skipped").length,
    cancelled: cells.filter(cell => cell.status === "cancelled").length,
    running: cells.filter(cell => cell.status === "running").length,
    queued: cells.filter(cell => cell.status === "queued").length,
  };
}

export function RunStats({ run, result, cells }: { run: RunPlan; result?: RunResult | null; cells: RunCell[] }) {
  const counts = countCells(cells);
  return (
    <StatStrip
      className="s4-run-stats"
      ariaLabel="运行统计"
      items={[
        { label: "通过", value: counts.passed, tone: "ok" },
        { label: "失败", value: counts.failed, tone: counts.failed ? "err" : "muted" },
        { label: "跳过", value: counts.skipped, tone: "muted" },
        { label: "耗时", value: formatDuration(runDuration(run, result, cells)) },
      ]}
    />
  );
}

export function LiveRun({
  run,
  result,
  cells,
  onCancel,
  cancelBusy,
}: {
  run: RunPlan;
  result?: RunResult | null;
  cells: RunCell[];
  onCancel: () => void;
  cancelBusy: boolean;
}) {
  const total = cells.length;
  const completed = cells.filter(cell => !isRunActive(cell.status)).length;
  const progress = total ? Math.round((completed / total) * 100) : 0;
  const active = isRunActive(run.status);
  return (
    <section className="s4-live" aria-label="运行进度">
      <div className="s4-live-head">
        <StatusDot
          tone={runStatusTone(run.status)}
          label={runStatusLabel(run.status)}
          title={active ? "运行事件到达时自动刷新" : undefined}
        />
        {active && <span className="s4-live-pulse"><Radio size={13} strokeWidth={1.75} />实时</span>}
        <span className="s4-live-progress-copy">{completed} / {total || "—"} 格 · {progress}%</span>
        {active && (
          <Button
            size="sm"
            variant="ghost"
            icon={<CircleStop size={16} strokeWidth={1.75} />}
            disabled={cancelBusy}
            onClick={onCancel}
          >
            {cancelBusy ? "取消中…" : "取消"}
          </Button>
        )}
      </div>
      <div
        className="s4-progress-track"
        role="progressbar"
        aria-label="运行进度"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={progress}
      >
        <span style={{ width: `${progress}%` }} />
      </div>
      {result?.status && result.status !== run.status && (
        <p className="s4-muted">结果文件状态：{runStatusLabel(result.status)}</p>
      )}
    </section>
  );
}
