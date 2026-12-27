import type { RunCell, RunPlan } from "../run-submission";
import { platformLabel } from "../device-display";
import { Badge } from "../ui";
import { countCells } from "./LiveRun";
import { deviceApplications } from "./run-applications";

const connectionLabels: Record<string, string> = { network: "无线", usb: "USB", local: "本机" };

export function ReportDeviceSnapshots({ run, cells }: { run: RunPlan; cells: RunCell[] }) {
  if (!run.snapshot) return <p className="s4-muted">本次运行没有保存设备快照。</p>;
  const { runtime, devices } = run.snapshot;
  return (
    <div className="s4-device-facts">
      <dl className="s4-runtime-facts">
        <dt>Engine</dt><dd>{runtime.version} <code>{runtime.buildId}</code></dd>
        <dt>契约</dt><dd><code>{runtime.schemaHash}</code></dd>
      </dl>
      {devices.map(device => {
        const counts = countCells(cells.filter(cell => cell.deviceId === device.deviceId));
        const issues = counts.unstable + counts.blocked + counts.interrupted;
        const facts = [platformLabel(device.platform), device.osVersion,
          device.kind === "physical" ? "真机" : "模拟器",
          device.connection && connectionLabels[device.connection]].filter(Boolean);
        return (
          <div className="s4-device-fact" key={device.deviceId}>
            <div className="s4-device-fact-head">
              <strong>{device.model || device.deviceId}</strong>
              {counts.passed > 0 && <Badge tone="ok">{counts.passed} 通过</Badge>}
              {counts.failed > 0 && <Badge tone="err">{counts.failed} 失败</Badge>}
              {counts.unverified > 0 && <Badge tone="warn">{counts.unverified} 无法判定</Badge>}
              {issues > 0 && <Badge tone="warn">{issues} 需复核</Badge>}
            </div>
            <p>{facts.join(" · ")}</p>
            {deviceApplications(cells, device.deviceId).map(label => <p key={label}>{label}</p>)}
          </div>
        );
      })}
    </div>
  );
}
