import type { RunCell, RunPlan, DeviceLike } from "../run-submission";
import { deviceKindLabel, deviceName, platformLabel, runDeviceIds } from "../run-submission";
import { Badge } from "../ui";

export function ReportDeviceSnapshots({
  run,
  devices,
  cells,
}: {
  run: RunPlan;
  devices: readonly DeviceLike[];
  cells: RunCell[];
}) {
  const ids = runDeviceIds(run);
  const allIds = [...ids, ...cells.map(cell => cell.deviceId)]
    .filter((value, index, all) => !!value && all.indexOf(value) === index);
  if (!allIds.length) return <p className="s4-muted">这次运行没有记录设备。</p>;
  return (
    <div className="s4-device-facts">
      {allIds.map(deviceId => {
        const device = devices.find(item => item.deviceId === deviceId);
        const deviceCells = cells.filter(cell => cell.deviceId === deviceId);
        const failed = deviceCells.filter(cell => cell.status === "failed").length;
        const passed = deviceCells.filter(cell => cell.status === "passed").length;
        return (
          <div className="s4-device-fact" key={deviceId}>
            <div className="s4-device-fact-head">
              <strong>{deviceName(deviceId, devices)}</strong>
              {failed ? <Badge tone="err">{failed} 失败</Badge> : <Badge tone="ok">{passed} 通过</Badge>}
            </div>
            <p>
              {platformLabel(device?.platform ?? deviceCells[0]?.platform)}
              {" · "}
              {deviceKindLabel(device?.kind ?? deviceCells[0]?.kind)}
              {(device?.osVersion ?? deviceCells[0]?.osVersion) && ` · ${device?.osVersion ?? deviceCells[0]?.osVersion}`}
            </p>
          </div>
        );
      })}
    </div>
  );
}
