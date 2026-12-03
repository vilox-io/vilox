import { useState } from "react";
import { Apple, Smartphone } from "lucide-react";
import type { Device } from "../../generated/protocol";
import { canObserve } from "../../device-state";
import { Preview } from "../../Preview";
import { thumbnailModeFor } from "./contracts";

export function DeviceThumbnail({
  device,
  workspace,
}: {
  device: Device;
  workspace: string;
}) {
  const [status, setStatus] = useState("正在连接");
  const observable = canObserve(device);
  const mode = thumbnailModeFor(device);
  const ready = /实时|MJPEG|截图/.test(status);
  const failed = /失败|不可用|断开|拒绝|尚未/.test(status);
  return <div className={"device-thumbnail" + (ready ? " is-ready" : "")} data-platform={device.platform}>
    {observable && !failed
      ? <Preview workspace={workspace} deviceId={device.deviceId} mode={mode}
          controls={false} singleFrame={mode === "screenshots"} fps={mode === "mjpeg" ? 1 : undefined}
          maxSide={mode === "mjpeg" ? 480 : undefined} onStatus={setStatus} />
      : <div className="device-thumbnail-placeholder">
          {device.platform === "ios" ? <Apple size={24} strokeWidth={1.75} /> : <Smartphone size={24} strokeWidth={1.75} />}
          <span>{failed ? "画面不可用" : "等待执行器"}</span>
        </div>}
    {!ready && observable && !failed && <span className="device-thumbnail-loading" aria-hidden="true" />}
    <span className="device-thumbnail-live">
      <span aria-hidden="true" />
      {observable ? (mode === "mjpeg" ? "LIVE" : "最近一屏") : "无画面"}
    </span>
  </div>;
}
