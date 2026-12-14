import { call } from "../../bridge";
import type { MethodParamsByName } from "../../generated/protocol";
export type { DeviceGroup } from "../../generated/protocol";

async function request(params: MethodParamsByName["device.groups"]) {
  return (await call("device.groups", "", params)).groups;
}

export function listDeviceGroups() {
  return request({ action: "list" });
}

export function saveDeviceGroup(name: string, deviceIds: string[]) {
  return request({
    action: "save",
    name: name.trim(),
    deviceIds: [
      ...new Set(deviceIds.map((deviceId) => deviceId.trim()).filter(Boolean)),
    ],
  });
}

export function removeDeviceGroup(name: string) {
  return request({ action: "remove", name });
}
