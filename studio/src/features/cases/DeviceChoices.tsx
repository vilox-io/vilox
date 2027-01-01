import { Smartphone } from "lucide-react";
import { Badge, Button } from "../../ui";
import { deviceKindLabel, deviceName, deviceStatus, deviceSummaryLine, platformLabel } from "../../device-display";
import { caseAppliesToDevice } from "../../run-submission";
import type { CaseDeviceScope } from "../../generated/protocol";
import type { CasePlatform, DeviceLite } from "./api";

export type DeviceScope = CaseDeviceScope;

function normalized(values?: string[]) {
  return [...new Set((values ?? []).map(value => value.trim()).filter(Boolean))];
}

function restrictionText(platforms: string[], runtimeKinds: string[]) {
  const parts: string[] = [];
  if (platforms.length) parts.push(platforms.map(platformLabel).join(" / "));
  if (runtimeKinds.length) parts.push(runtimeKinds.map(deviceKindLabel).join(" / "));
  return parts.join(" · ");
}

function selectableDeviceReason(device: DeviceLite) {
  const state = deviceStatus(device);
  if (!state.selectable) return state.reason || state.detail || state.label;
  if (!device.kind || device.kind === "unknown") {
    return "设备类型待确认，请重新发现设备";
  }
  return "";
}

export function deviceScopeAllows(
  device: Pick<DeviceLite, "platform" | "kind">,
  scope: DeviceScope,
) {
  return caseAppliesToDevice({
    platforms: normalized(scope.platforms), runtimeKinds: normalized(scope.runtimeKinds),
  }, device);
}

export function deviceScopesAllow(
  device: Pick<DeviceLite, "platform" | "kind">,
  scopes?: DeviceScope[],
  requireAll = false,
) {
  if (!scopes?.length) return true;
  return requireAll
    ? scopes.every(scope => deviceScopeAllows(device, scope))
    : scopes.some(scope => deviceScopeAllows(device, scope));
}

export function deviceChoiceReason(
  device: DeviceLite,
  platforms?: CasePlatform[],
  runtimeKinds?: string[],
) {
  const availability = selectableDeviceReason(device);
  if (availability) return availability;
  const allowedPlatforms = normalized(platforms);
  const allowedKinds = normalized(runtimeKinds);
  const restrictions: string[] = [];
  if (allowedPlatforms.length && !allowedPlatforms.includes(device.platform)) {
    restrictions.push(allowedPlatforms.map(platformLabel).join(" / "));
  }
  if (allowedKinds.length && !allowedKinds.includes(device.kind)) {
    restrictions.push(allowedKinds.map(deviceKindLabel).join(" / "));
  }
  return restrictions.length ? `这个用例只跑 ${restrictions.join(" · ")}` : "";
}

export function deviceScopeChoiceReason(
  device: DeviceLite,
  scopes?: DeviceScope[],
  requireAll = false,
) {
  const availability = selectableDeviceReason(device);
  if (availability) return availability;
  if (deviceScopesAllow(device, scopes, requireAll)) return "";
  const labels = [...new Set(
    (scopes ?? [])
      .map(scope => restrictionText(normalized(scope.platforms), normalized(scope.runtimeKinds)))
      .filter(Boolean),
  )];
  if (!labels.length) return "";
  if (requireAll) {
    return labels.length === 1
      ? `这个文件只适配 ${labels[0]}`
      : `文件中的测试需同时适配 ${labels.join(" 且 ")}`;
  }
  return labels.length === 1
    ? `这个用例只跑 ${labels[0]}`
    : `文件中的用例只适配 ${labels.join(" 或 ")}`;
}

export function deviceChoices(devices: DeviceLite[], selected: string[], scopes?: DeviceScope[], requireAll = false) {
  const options = devices.map(device => ({ device, reason: deviceScopeChoiceReason(device, scopes, requireAll) }));
  const available = new Set(options.filter(item => !item.reason).map(item => item.device.deviceId));
  const missing = selected.filter(id => !available.has(id));
  return { options, available, missing, selected };
}

export function DeviceChoices({ choices, onChange }: {
  choices: ReturnType<typeof deviceChoices>;
  onChange: (deviceIds: string[]) => void;
}) {
  const { options, available, missing, selected } = choices;
  return (
    <div className="case-device-list" role="group" aria-label="选择设备">
      {missing.length > 0 && (
        <p className="case-error-text" role="alert">
          {missing.map(id => deviceName(options.find(item => item.device.deviceId === id)?.device, id)).join("、")} 暂不可用。
          <Button size="sm" onClick={() => onChange(selected.filter(id => available.has(id)))}>移除不可用设备</Button>
        </p>
      )}
      {!options.length && <p className="case-muted-line">没有可用设备。请先在设备页连接或准备设备。</p>}
      {options.map(({ device, reason }) => {
        const state = deviceStatus(device);
        const checked = selected.includes(device.deviceId);
        return (
          <label
            key={device.deviceId}
            className={"case-device-option" + (checked ? " is-selected" : reason ? " is-disabled" : "")}
          >
            <input
              type="checkbox"
              name="case-device"
              checked={checked}
              disabled={Boolean(reason) && !checked}
              onChange={() => onChange(checked
                ? selected.filter(deviceId => deviceId !== device.deviceId)
                : [...selected, device.deviceId])}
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
