import { call, StudioError } from "../../bridge";
import type { UINode } from "../../generated/protocol";

type FeatureCall = (
  method: string,
  workspace: string,
  params: Record<string, unknown>,
) => Promise<unknown>;

const featureCall = call as unknown as FeatureCall;

type DeviceScreenTicket = { url: string; mode?: string };
type DeviceLogsTicket = { url: string };
export type DeviceObservation = {
  screenshot: string;
  appId: string;
  tree?: UINode[];
};
export type DeviceConnectResult = {
  deviceId?: string;
  name?: string;
  platform?: "android" | "ios" | "harmony";
};
export type InstalledApp = {
  appId: string;
  name?: string;
  version?: string;
};

function ticket(value: unknown, code: string, message: string): { url: string } {
  if (!value || typeof value !== "object" || typeof (value as { url?: unknown }).url !== "string")
    throw new StudioError(code, message);
  return { url: (value as { url: string }).url };
}

export async function openDeviceScreen(
  workspace: string,
  deviceId: string,
  options?: { fps?: number; maxSide?: number },
): Promise<DeviceScreenTicket> {
  const value = await featureCall("device.screen", workspace, {
    deviceId,
    ...(options?.fps ? { fps: options.fps } : {}),
    ...(options?.maxSide ? { maxSide: options.maxSide } : {}),
  });
  const base = ticket(value, "DEVICE_SCREEN_UNAVAILABLE", "设备画面暂不可用。");
  const mode = (value as { mode?: unknown }).mode;
  return { url: base.url, mode: typeof mode === "string" ? mode : undefined };
}

export async function observeDevice(
  workspace: string,
  deviceId: string,
  tree = false,
): Promise<DeviceObservation> {
  const value = await featureCall("device.observe", workspace, { deviceId, tree });
  if (!value || typeof value !== "object" || typeof (value as { screenshot?: unknown }).screenshot !== "string")
    throw new StudioError("DEVICE_OBSERVE_INVALID", "设备没有返回有效画面。");
  const observation = value as { screenshot: string; appId?: unknown; tree?: unknown };
  return {
    screenshot: observation.screenshot,
    appId: typeof observation.appId === "string" ? observation.appId : "",
    tree: Array.isArray(observation.tree) ? observation.tree as UINode[] : undefined,
  };
}

export async function actOnDevice(
  workspace: string,
  deviceId: string,
  params: Record<string, unknown>,
) {
  return await featureCall("device.act", workspace, { deviceId, ...params });
}

export async function openDeviceLogs(
  workspace: string,
  deviceId: string,
  since?: string,
): Promise<DeviceLogsTicket> {
  return ticket(
    await featureCall("device.logs", workspace, { deviceId, ...(since ? { since } : {}) }),
    "DEVICE_LOGS_UNAVAILABLE",
    "当前设备日志流不可用。",
  );
}

export async function prepareDevice(workspace: string, deviceId: string) {
  return await featureCall("device.prepare", workspace, { deviceId });
}

export async function renameDevice(workspace: string, deviceId: string, name: string) {
  return await featureCall("device.rename", workspace, { deviceId, name });
}

export async function connectDevice(
  workspace: string,
  platform: "android" | "ios" | "harmony",
  address: string,
  pairingAddress?: string,
  pairingCode?: string,
): Promise<DeviceConnectResult> {
  const value = await featureCall("device.connect", workspace, {
    platform,
    ...(address.trim() ? { address: address.trim() } : {}),
    ...(pairingAddress?.trim() ? { pairingAddress: pairingAddress.trim() } : {}),
    ...(pairingCode?.trim() ? { pairingCode: pairingCode.trim() } : {}),
  });
  return value && typeof value === "object" ? value as DeviceConnectResult : {};
}

export async function listApps(workspace: string, deviceId: string): Promise<InstalledApp[]> {
  const value = await featureCall("app.list", workspace, { deviceId });
  const source = Array.isArray(value)
    ? value
    : value && typeof value === "object" && Array.isArray((value as { apps?: unknown }).apps)
      ? (value as { apps: unknown[] }).apps
      : [];
  return source.flatMap((item): InstalledApp[] => {
    if (!item || typeof item !== "object") return [];
    const app = item as Record<string, unknown>;
    const appId = typeof app.appId === "string" ? app.appId : typeof app.id === "string" ? app.id : "";
    if (!appId) return [];
    return [{
      appId,
      ...(typeof app.name === "string" ? { name: app.name } : {}),
      ...(typeof app.version === "string" ? { version: app.version } : {}),
    }];
  });
}

export async function installApp(workspace: string, deviceId: string, path: string) {
  return await featureCall("app.install", workspace, { deviceId, path });
}

export async function uninstallApp(workspace: string, deviceId: string, appId: string) {
  return await featureCall("app.uninstall", workspace, { deviceId, appId });
}

export async function launchApp(workspace: string, deviceId: string, appId: string) {
  return await featureCall("app.launch", workspace, { deviceId, appId });
}

export async function stopApp(workspace: string, deviceId: string, appId: string) {
  return await featureCall("app.stop", workspace, { deviceId, appId });
}

export async function startRecording(
  workspace: string,
  deviceId: string,
  path?: string,
): Promise<string> {
  const value = await featureCall("case.record.start", workspace, {
    deviceId,
    ...(path ? { path } : {}),
  });
  if (!value || typeof value !== "object" || typeof (value as { recordingId?: unknown }).recordingId !== "string")
    throw new StudioError("RECORDING_START_INVALID", "录制没有返回有效编号。");
  return (value as { recordingId: string }).recordingId;
}
