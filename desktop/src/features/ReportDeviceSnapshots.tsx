import type { Report } from "../cache";
import { json } from "../components/ui";
import { deviceLabel } from "../device-state";
import type { ReportDeviceSnapshot } from "../generated/protocol";

const phases: Record<ReportDeviceSnapshot["phase"], string> = {
  selection: "选择阶段（selection）",
  attempt_start: "尝试开始阶段（原生操作前，attempt_start）",
};

// Read only the sealed, phase-labelled records. An unlabelled device list is
// retained as source data, never promoted into selection or attempt-time proof.
export function ReportDeviceSnapshots({ report, attemptId }: { report: Report; attemptId?: string }) {
  const snapshots = report.deviceSnapshots ?? [];
  const attempt = attemptId ? report.attempts.find(item => item.attemptId === attemptId) : undefined;
  const deviceIds = attemptId ? attempt ? [attempt.deviceId] : []
    : [...new Set([...report.run.deviceIds, ...snapshots.map(item => item.device.deviceId)])];
  return <section aria-label={attemptId ? "本次尝试的原设备阶段记录" : "报告原设备阶段记录"}>
    <p className="muted">选择阶段保留选择时已有的设备事实；尝试开始阶段保留该次尝试进行原生操作前已有的事实。冻结时间是 Engine 保存记录的时间，各项事实保留自己的观察时间；冻结不代表重新查询了设备。</p>
    {attemptId && !attempt && <p>原报告未提供该尝试，设备阶段与执行会话未知。</p>}
    {attempt && <dl>
      <dt>原尝试 ID</dt><dd><code>{attempt.attemptId}</code></dd>
      <dt>原尝试开始会话</dt><dd><code>{attempt.sessionIdAtStart ?? "未记录"}</code></dd>
      <dt>原尝试开始 epoch</dt><dd><code>{attempt.epochAtStart ?? "未记录"}</code></dd>
    </dl>}
    {!deviceIds.length && !attemptId && <p>原报告未提供设备身份或阶段快照，设备状态未知。</p>}
    {deviceIds.map(deviceId => {
      const records = snapshots.filter(item => item.device.deviceId === deviceId &&
        (!attemptId || item.phase === "selection" || item.attemptId === attemptId));
      const selectionRecorded = records.some(item => item.phase === "selection");
      const attempts = attempt ? [attempt] : report.attempts.filter(item => item.deviceId === deviceId);
      return <section key={deviceId}>
        <h4>原设备 <code>{deviceId}</code></h4>
        {!selectionRecorded && <p>选择阶段快照未记录，选择时设备状态未知。</p>}
        {attempts.map(item => !records.some(record => record.phase === "attempt_start" && record.attemptId === item.attemptId)
          ? <p key={item.attemptId}>原尝试 <code>{item.attemptId}</code> 的开始阶段快照未记录，原生操作前设备状态未知；不能用选择记录或封存设备列表替代。</p>
          : null)}
        {!attempts.length && <p>此设备没有已提供的尝试记录，不能据选择快照推断已经执行。</p>}
        {records.map((record, index) => <details key={JSON.stringify([record.phase, record.attemptId, record.capturedAt, index])}>
          <summary>{phases[record.phase]} · {deviceLabel(record.device, deviceId)} · {record.capturedAt}</summary>
          <dl>
            <dt>原记录阶段</dt><dd>{phases[record.phase]}</dd>
            <dt>事实冻结时间</dt><dd><time dateTime={record.capturedAt}>{record.capturedAt}</time></dd>
            <dt>原关联尝试</dt><dd><code>{record.attemptId ?? (record.phase === "selection" ? "选择阶段不绑定单次尝试" : "未记录尝试 ID")}</code></dd>
            <dt>原平台 / 环境 / 系统</dt><dd>{record.device.platform} · {record.device.kind} · {record.device.osVersion ?? "未记录"}</dd>
            <dt>该快照中的会话 / epoch</dt><dd><code>{record.device.sessionId ?? "未记录"}</code> / <code>{record.device.epoch}</code></dd>
            <dt>该快照中的控制连接</dt><dd>{record.device.control?.status ?? "未记录"}</dd>
            <dt>该快照中的执行程序就绪状态</dt><dd>{record.device.readiness.program?.status ?? "未记录"}</dd>
          </dl>
          <pre>{json(record)}</pre>
        </details>)}
      </section>;
    })}
    {!attemptId && <details><summary>封存原设备列表（没有阶段标记时不作为时态证明）</summary>
      {report.devices ? <pre>{json(report.devices)}</pre> : <p>原报告未提供设备列表。</p>}
    </details>}
  </section>;
}
