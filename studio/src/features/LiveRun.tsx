import { CircleStop, Pause, Play, Radio } from "lucide-react";
import type { RunCell, RunGet, RunPlan, RunResult } from "../run-submission";
import { assertionFailureLabel, formatDuration, isNotApplicableCell, isRunActive, runDuration, runPhaseLabel } from "../run-submission";
import { runStatus } from "../studio-state";
import { Badge, Button, StatStrip, StatusDot } from "../ui";

/* 高密度重复场景（历史列表、结果矩阵）用色点+文字降噪；
   详情头部等单一焦点处用徽章强调。同一状态两种重量，避免满屏色块。 */
export function RunStatusBadge({
  status,
  dot = false,
  label,
  reason,
}: {
  status?: string;
  dot?: boolean;
  label?: string;
  reason?: string;
}) {
  const value = runStatus(status ?? "");
  const failureLabel = status === "failed" ? assertionFailureLabel(reason) : undefined;
  const displayLabel = label ?? failureLabel ?? value.label;
  if (dot) return <StatusDot tone={value.tone} label={displayLabel} />;
  return <Badge tone={value.tone}>{displayLabel}</Badge>;
}

export function countCells(cells: RunCell[]) {
  const counts = {
    passed: 0, failed: 0, unverified: 0, unstable: 0, blocked: 0,
    interrupted: 0, skipped: 0, cancelled: 0, running: 0, queued: 0,
  };
  let notApplicable = 0;
  let evidenceIncomplete = 0;
  for (const cell of cells) {
    if (cell.evidenceIncomplete) evidenceIncomplete++;
    switch (cell.status) {
      case "passed": counts.passed++; break;
      case "failed": counts.failed++; break;
      case "running": counts.running++; break;
      case "queued": counts.queued++; break;
      case "skipped":
        counts.skipped++;
        if (isNotApplicableCell(cell)) notApplicable++;
        break;
      case "unverified": counts.unverified++; break;
      case "unstable": counts.unstable++; break;
      case "interrupted": counts.interrupted++; break;
      case "blocked": counts.blocked++; break;
      case "cancelled": counts.cancelled++; break;
    }
  }
  return { ...counts, notApplicable, evidenceIncomplete, total: cells.length - notApplicable };
}

export function RunStats({ run, result, counts, timing }: {
  run: RunPlan;
  result?: RunResult | null;
  counts: ReturnType<typeof countCells>;
  timing?: RunGet["timingSummary"];
}) {
  const pending = counts.unstable + counts.blocked + counts.interrupted;
  const skipped = counts.skipped - counts.notApplicable;
  const measured = timing && !isRunActive(run.status);
  return (
    <StatStrip
      className={measured ? "s4-run-stats has-timing" : "s4-run-stats"}
      ariaLabel="运行统计"
      items={[
        { label: "通过", value: counts.passed, tone: "ok" },
        { label: "失败", value: counts.failed, tone: counts.failed ? "err" : "muted" },
        { label: "无法判定", value: counts.unverified, tone: counts.unverified ? "warn" : "muted" },
        ...(pending ? [{ label: "需复核", value: pending, tone: "warn" as const }] : []),
        ...(counts.notApplicable ? [{ label: "不适用", value: counts.notApplicable, tone: "muted" as const }] : []),
        ...(skipped || (!pending && !counts.notApplicable) ? [{ label: "跳过", value: skipped, tone: "muted" as const }] : []),
        { label: "实际总耗时", value: formatDuration(runDuration(run, result)) },
        ...(measured ? [
          { label: "自动化 · 设备累计", value: formatDuration(timing.automationMs) },
          { label: "AI 并发占用", value: formatDuration(timing.aiTiming.durationMs) },
          { label: "AI 审查累计", value: formatDuration(timing.aiTiming.cumulativeMs) },
        ] : []),
      ]}
    />
  );
}

export function LiveRun({
  run,
  result,
  counts,
  onCancel,
  cancelBusy,
  onPause,
  onResume,
  pauseBusy,
}: {
  run: RunPlan;
  result?: RunResult | null;
  counts: ReturnType<typeof countCells>;
  onCancel?: () => void;
  cancelBusy: boolean;
  onPause?: () => void;
  onResume?: () => void;
  pauseBusy?: boolean;
}) {
  const { total } = counts;
  const completed = total - counts.running - counts.queued;
  const progress = total ? Math.round((completed / total) * 100) : 0;
  const active = isRunActive(run.status);
  const status = runStatus(run.status);
  const phase = run.phase ?? result?.phase;
  const paused = phase === "paused";
  const pausing = phase === "pausing";
  return (
    <section className="s4-live" aria-label="运行进度">
      <div className="s4-live-head">
        <StatusDot
          tone={status.tone}
          label={runPhaseLabel(run, result) ?? status.label}
          title={active ? "自动刷新运行进度" : undefined}
        />
        {active && (
          <span className="s4-live-pulse" title={onCancel ? undefined : "请在发起运行的 Engine 中取消"}>
            <Radio size={13} strokeWidth={1.75} />{onCancel ? "实时" : "其他 Engine 执行中"}
          </span>
        )}
        <span className="s4-live-progress-copy">
          {completed} / {total || "—"} 格 · {progress}%
          {active && (paused ? ` · ${counts.queued} 待继续` : ` · ${counts.running} 运行中 · ${counts.queued} 排队中`)}
        </span>
        {active && (onPause || onResume || onCancel) && (
          <div className="s4-live-actions">
            {onPause && !paused && (
              <Button
                size="sm"
                variant="ghost"
                icon={<Pause size={16} strokeWidth={1.75} />}
                disabled={pausing || pauseBusy}
                disabledReason={pausing ? "正在等待当前格完成" : undefined}
                title="在格边界停止派发，已开始的格会执行完"
                onClick={onPause}
              >
                {pausing || pauseBusy ? "暂停中…" : "暂停派发"}
              </Button>
            )}
            {paused && onResume && (
              <Button
                size="sm"
                variant="ghost"
                icon={<Play size={16} strokeWidth={1.75} />}
                disabled={pauseBusy}
                title="继续派发剩余格，沿用原输入与原设备"
                onClick={onResume}
              >
                {pauseBusy ? "继续中…" : "继续运行"}
              </Button>
            )}
            {onCancel && (
              <Button
                size="sm"
                variant="ghost"
                icon={<CircleStop size={16} strokeWidth={1.75} />}
                disabled={cancelBusy}
                aria-label="取消"
                aria-busy={cancelBusy}
                onClick={onCancel}
              >
                {cancelBusy ? "取消中…" : "取消"}
              </Button>
            )}
          </div>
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
        <p className="s4-muted">结果文件状态：{runPhaseLabel(result) ?? runStatus(result.status).label}</p>
      )}
    </section>
  );
}
