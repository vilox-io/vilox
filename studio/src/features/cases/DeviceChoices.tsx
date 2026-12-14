import { Smartphone } from "lucide-react";
import { Badge } from "../../ui";
import { deviceName, deviceStatus, deviceSummaryLine, platformLabel } from "../../device-display";
import type { CasePlatform, DeviceLite } from "./api";

export function deviceChoiceReason(device: DeviceLite, platforms?: CasePlatform[]) {
  const state = deviceStatus(device);
  if (!state.selectable) return state.reason || state.detail || state.label;
  if (platforms?.length && !platforms.includes(device.platform)) {
    return `这个用例只跑 ${platforms.map(platformLabel).join(" · ")}`;
  }
  return "";
}

export function DeviceChoices({
  devices,
  selected,
  platforms,
  onChange,
  multiple = true,
}: {
  devices: DeviceLite[];
  selected: string[];
  platforms?: CasePlatform[];
  onChange: (deviceIds: string[]) => void;
  multiple?: boolean;
}) {
  if (!devices.length) {
    return <p className="case-muted-line">没有可用设备。请先在设备页连接或准备设备。</p>;
  }
  return (
    <div className="case-device-list" role="group" aria-label="选择设备">
      {devices.map(device => {
        const state = deviceStatus(device);
        const reason = deviceChoiceReason(device, platforms) || undefined;
        const checked = selected.includes(device.deviceId);
        return (
          <label
            key={device.deviceId}
            className={"case-device-option" + (checked ? " is-selected" : "") + (reason ? " is-disabled" : "")}
          >
            <input
              type={multiple ? "checkbox" : "radio"}
              name="case-device"
              checked={checked}
              disabled={Boolean(reason)}
              onChange={() => {
                if (reason) return;
                if (multiple) {
                  onChange(
                    checked
                      ? selected.filter(deviceId => deviceId !== device.deviceId)
                      : [...selected, device.deviceId],
                  );
                } else {
                  onChange([device.deviceId]);
                }
              }}
            />
            <span className="case-device-icon" aria-hidden="true">
              <Smartphone size={16} strokeWidth={1.75} />
            </span>
            <span className="case-device-copy">
              <strong>{deviceName(device)}</strong>
              <small>{deviceSummaryLine(device, true)}</small>
              {reason && <small className="case-device-reason">{reason}</small>}
            </span>
            <Badge tone={state.tone}>{state.label}</Badge>
          </label>
        );
      })}
    </div>
  );
}
