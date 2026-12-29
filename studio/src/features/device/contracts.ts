import { call, StudioError } from "../../bridge";
import type {
  AppInventory,
  AppResult,
  DeviceLogsTicket,
  DeviceObservation,
  InstalledApp,
  ScreenTicket,
  UINode,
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

export async function observeDevice(
  workspace: string,
  deviceId: string,
  tree = false,
): Promise<DeviceObservation> {
  const value = await featureCall("device.observe", workspace, { deviceId, tree });
  if (!value || typeof value !== "object" || typeof (value as { screenshot?: unknown }).screenshot !== "string")
    throw new StudioError("DEVICE_OBSERVE_INVALID", "设备没有返回有效画面。");
  const observation = value as {
    screenshot: string;
    appId?: unknown;
    tree?: unknown;
    treeComplete?: unknown;
    physicalSize?: unknown;
    source?: unknown;
    stale?: unknown;
    capturedAt?: unknown;
    observationId?: unknown;
    runId?: unknown;
    casePath?: unknown;
    caseId?: unknown;
  };
  return {
    screenshot: observation.screenshot,
    appId: typeof observation.appId === "string" ? observation.appId : "",
    tree: Array.isArray(observation.tree) ? observation.tree as UINode[] : undefined,
    treeComplete: Array.isArray(observation.tree) && typeof observation.treeComplete === "boolean"
      ? observation.treeComplete : undefined,
    physicalSize: Array.isArray(observation.physicalSize) && observation.physicalSize.length === 2 &&
      observation.physicalSize.every(value => Number.isSafeInteger(value) && value > 0)
      ? observation.physicalSize : undefined,
    source: observation.source === "run-evidence" ? "run-evidence" : "live",
    stale: observation.stale === true,
    capturedAt: typeof observation.capturedAt === "string" ? observation.capturedAt : "",
    observationId: typeof observation.observationId === "string" ? observation.observationId : undefined,
    runId: typeof observation.runId === "string" ? observation.runId : undefined,
    casePath: typeof observation.casePath === "string" ? observation.casePath : undefined,
    caseId: typeof observation.caseId === "string" ? observation.caseId : undefined,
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
