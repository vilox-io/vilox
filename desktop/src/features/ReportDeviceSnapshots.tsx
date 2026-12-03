import type { Report } from "../cache";
import { json } from "../components/ui";
import { deviceLabel } from "../device-state";
import type { ReportDeviceSnapshot } from "../generated/protocol";

const phases: Record<ReportDeviceSnapshot["phase"], string> = {
  selection: "选择设备时",
  attempt_start: "尝试开始前",
};

// Read only the saved, phase-labelled records. An unlabelled device list is
// retained as source data, never promoted into selection or attempt-time proof.
export function ReportDeviceSnapshots({ report, attemptId }: { report: Report; attemptId?: string }) {
  const snapshots = report.deviceSnapshots ?? [];
  const attempt = attemptId ? report.attempts.find(item => item.attemptId === attemptId) : undefined;
  const deviceIds = attemptId ? attempt ? [attempt.deviceId] : []
    : [...new Set([...report.run.deviceIds, ...snapshots.map(item => item.device.deviceId)])];
  return <section className="run-snapshot-list" aria-label={attemptId ? "本次尝试的设备记录" : "报告设备记录"}>
    {attemptId && !attempt && <p className="run-muted">未找到该次尝试，设备记录未知。</p>}
    {attempt && <dl className="run-facts-list">
      <div><dt>尝试</dt><dd><code>{attempt.attemptId}</code></dd></div>
      <div><dt>会话</dt><dd><code>{attempt.sessionIdAtStart ?? "未记录"}</code></dd></div>
      <div><dt>epoch</dt><dd><code>{attempt.epochAtStart ?? "未记录"}</code></dd></div>
    </dl>}
    {!deviceIds.length && !attemptId && <p className="run-empty-line">没有设备记录。</p>}
    {deviceIds.map(deviceId => {
      const records = snapshots.filter(item => item.device.deviceId === deviceId &&
        (!attemptId || item.phase === "selection" || item.attemptId === attemptId));
      const selectionRecorded = records.some(item => item.phase === "selection");
      const attempts = attempt ? [attempt] : report.attempts.filter(item => item.deviceId === deviceId);
      return <section key={deviceId}>
        <div className="run-record-head">
          <strong>{deviceLabel(records[0]?.device, deviceId)}</strong>
          <small>{deviceId}</small>
        </div>
        {!selectionRecorded && <p className="run-muted">没有选择设备时的记录。</p>}
        {attempts.map(item => !records.some(record => record.phase === "attempt_start" && record.attemptId === item.attemptId)
          ? <p className="run-muted" key={item.attemptId}>尝试 <code>{item.attemptId}</code> 开始前没有设备记录。</p>
          : null)}
        {!attempts.length && <p className="run-muted">此设备没有尝试记录。</p>}
        {records.map((record, index) => <details className="run-record" key={JSON.stringify([record.phase, record.attemptId, record.capturedAt, index])}>
          <summary>
            <span>{phases[record.phase]}</span>
            <small>{dateShort(record.capturedAt)}</small>
          </summary>
          <dl className="run-facts-list">
            <div><dt>阶段</dt><dd>{phases[record.phase]}</dd></div>
            <div><dt>记录时间</dt><dd><time dateTime={record.capturedAt}>{record.capturedAt}</time></dd></div>
            <div><dt>尝试</dt><dd><code>{record.attemptId ?? "选择阶段"}</code></dd></div>
            <div><dt>平台</dt><dd>{record.device.platform} · {record.device.kind} · {record.device.osVersion ?? "未记录"}</dd></div>
            <div><dt>会话</dt><dd><code>{record.device.sessionId ?? "未记录"}</code> / <code>{record.device.epoch}</code></dd></div>
            <div><dt>连接</dt><dd>{record.device.control?.status ?? "未记录"}</dd></div>
            <div><dt>执行器</dt><dd>{record.device.readiness.program?.status ?? "未记录"}</dd></div>
          </dl>
          <details><summary>原始记录</summary><pre>{json(record)}</pre></details>
        </details>)}
      </section>;
    })}
    {!attemptId && <details className="run-record">
      <summary>设备列表</summary>
      {report.devices ? <pre>{json(report.devices)}</pre> : <p className="run-muted">没有设备列表。</p>}
    </details>}
  </section>;
}

function dateShort(value: string) {
  const parsed = Date.parse(value);
  return Number.isFinite(parsed) ? new Date(parsed).toLocaleString("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit" }) : value;
}
