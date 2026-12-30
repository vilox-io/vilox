import { call, StudioError } from "../../bridge";
import type {
  AppInventory,
  AppResult,
  DeviceLogsTicket,
  DeviceObservation,
  InstalledApp,
  ScreenTicket,
} from "../../generated/protocol";

type FeatureCall = (
  method: string,
  workspace: string,
  params: Record<string, unknown>,
) => Promise<unknown>;

const featureCall = call as unknown as FeatureCall;

export type { DeviceObservation, InstalledApp };
export type DeviceConnectResult = { deviceId?: string; platform?: "android" | "ios" | "harmony" };

function ticket(value: unknown, code: string, message: string): { url: string } {
  if (!value || typeof value !== "object" || typeof (value as { url?: unknown }).url !== "string")
    throw new StudioError(code, message);
  return { url: (value as { url: string }).url };
}

export async function openDeviceScreen(
  workspace: string,
  deviceId: string,
  options?: { fps?: number; maxSide?: number; mode?: "h264" | "screenshots" },
): Promise<ScreenTicket> {
  const value = await featureCall("device.screen", workspace, {
    deviceId,
    ...(options?.fps ? { fps: options.fps } : {}),
    ...(options?.maxSide ? { maxSide: options.maxSide } : {}),
    ...(options?.mode ? { mode: options.mode } : {}),
  });
  ticket(value, "DEVICE_SCREEN_UNAVAILABLE", "设备画面暂不可用。");
  return value as ScreenTicket;
}

export async function observeDevice(workspace: string, deviceId: string): Promise<DeviceObservation> {
  const frame = await call("device.observe", workspace, { deviceId, projection: "combined" });
  if (!frame.screenshot && !Array.isArray(frame.tree)) {
    throw new StudioError("DEVICE_OBSERVE_INVALID", "当前观察没有可用的画面或界面树。");
  }
  return frame;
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
  return value as DeviceConnectResult;
}

export async function listApps(workspace: string, deviceId: string): Promise<InstalledApp[]> {
  const value = await featureCall("app.list", workspace, { deviceId }) as AppInventory;
  return value.apps;
}

export async function installApp(workspace: string, deviceId: string, path: string): Promise<AppResult> {
  return await featureCall("app.install", workspace, { deviceId, path }) as AppResult;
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
