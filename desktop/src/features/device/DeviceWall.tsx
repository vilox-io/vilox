import type { CaseVersion, Device, PreparationSummary, Run } from "../../generated/protocol";
import { deviceCarriers, deviceLabel } from "../../device-state";
import { Button, StatusDot } from "../../ui";
import { DeviceThumbnail } from "./DeviceThumbnail";
import { consoleState, deviceErrorReason } from "./status";

const platformNames = { android: "Android", ios: "iOS", harmony: "HarmonyOS" };
const deviceKinds = { simulator: "模拟器", physical: "真机", unknown: "环境待确认" };

function runTitle(run: Run, versions: CaseVersion[]) {
  const version = versions.find(item => item.definitionHash === run.definitionHash);
  if (version) return version.title;
  if (run.kind === "exploration") return "探索运行";
  if (run.kind === "draft") return "草稿试验";
  if (run.kind === "qualification") return "复跑验证";
  return "版本回归";
}

export function DeviceWall({
  devices,
  preparations,
  runs,
  versions,
  workspace,
  online,
  open,
  prepare,
  openRun,
}: {
  devices: Device[];
  preparations: PreparationSummary[];
  runs: Run[];
  versions: CaseVersion[];
  workspace: string;
  online: boolean;
  open: (device: Device) => void;
  prepare: (device: Device) => void;
  openRun: (run: Run) => void;
}) {
  return <div className="device-wall" data-testid="device-wall">
    <div className="device-wall-grid">
      {devices.map(device => {
        const preparation = preparations.find(item => item.preparationId === device.preparationId);
        const state = consoleState(device, preparation);
        const reason = state.word === "出错" ? deviceErrorReason(device, preparation) : "";
        const running = state.word === "运行中"
          ? runs.find(run => run.lifecycle === "running" && run.deviceIds.includes(device.deviceId))
          : undefined;
        const action = state.word === "需要准备" || state.word === "出错" ? "准备" : "打开控制台";
        return <article className="device-wall-card" key={device.deviceId} data-device-id={device.deviceId}
          data-device-state={state.word}>
          <button type="button" className="device-wall-open" aria-label={`打开 ${deviceLabel(device)} 控制台`}
            disabled={!online}
            onClick={() => open(device)}>
            <DeviceThumbnail device={device} workspace={workspace} />
          </button>
          <div className="device-wall-card-head">
            <div className="device-wall-card-title">
              <h3>{deviceLabel(device)}</h3>
              <p>{platformNames[device.platform]} · {deviceKinds[device.kind]} · {device.osVersion || "系统待确认"}</p>
            </div>
          </div>
          <div className="device-wall-card-state">
            <StatusDot tone={state.tone} label={state.word} />
            <span title={state.detail}>{deviceCarriers(device)}</span>
          </div>
          {reason && <p className="device-wall-card-error" title={reason}>{reason}</p>}
          {state.word === "运行中" && (running
            ? <button type="button" className="device-wall-run" onClick={() => openRun(running)}>
                正在运行：{runTitle(running, versions)}
              </button>
            : <span className="device-wall-run">设备正在运行</span>)}
          <div className="device-wall-card-foot">
            <Button size="sm" variant="secondary" onClick={() => action === "准备" ? prepare(device) : open(device)}
              disabledReason={online ? undefined : "引擎未连接"}>
              {action}
            </Button>
          </div>
        </article>;
      })}
    </div>
  </div>;
}
