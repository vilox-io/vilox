import { StudioError, call } from "../../bridge";
import type { Device, MediaTicket } from "../../generated/protocol";

export type LiveMode = MediaTicket["mode"] | "mjpeg";

export type LiveMediaTicket = Omit<MediaTicket, "mode"> & { mode: LiveMode };

export type DeviceLogRow = {
  ts: string;
  level: string;
  tag: string;
  message: string;
};

type FeatureCall = (
  method: string,
  workspace: string,
  params: Record<string, unknown>,
) => Promise<unknown>;

// W5 lands these methods in the generated protocol after the UI branch. Keep
// the untyped boundary here so the rest of Studio still uses contract names.
const featureCall = call as unknown as FeatureCall;

export async function openLiveMedia(
  workspace: string,
  deviceId: string,
  mode: LiveMode,
  options?: { fps?: number; maxSide?: number },
): Promise<LiveMediaTicket> {
  const value = await featureCall("media.open", workspace, {
    deviceId,
    mode,
    ...(mode === "mjpeg" && options ? options : {}),
  });
  if (!value || typeof value !== "object" || typeof (value as { url?: unknown }).url !== "string")
    throw new StudioError("MEDIA_TICKET_INVALID", "Engine 没有返回有效画面地址。");
  return value as LiveMediaTicket;
}

export async function openDeviceLogs(
  workspace: string,
  deviceId: string,
): Promise<{ url: string; expiresAt?: string }> {
  const value = await featureCall("device.logs.open", workspace, { deviceId });
  if (!value || typeof value !== "object" || typeof (value as { url?: unknown }).url !== "string")
    throw new StudioError("DEVICE_LOGS_UNAVAILABLE", "当前引擎尚未提供设备日志流。");
  return value as { url: string; expiresAt?: string };
}

export function liveModeFor(device: Device): LiveMode {
  if (device.platform === "android")
    return device.capabilities["preview.h264"]?.status === "available" ? "h264" : "screenshots";
  return "mjpeg";
}

export function thumbnailModeFor(device: Device): LiveMode {
  return device.platform === "android" ? "screenshots" : "mjpeg";
}

export function readLogRow(value: unknown): DeviceLogRow | null {
  if (!value || typeof value !== "object") return null;
  const row = value as Record<string, unknown>;
  if (typeof row.ts !== "string" || typeof row.level !== "string" ||
      typeof row.tag !== "string" || typeof row.message !== "string") return null;
  return { ts: row.ts, level: row.level, tag: row.tag, message: row.message };
}
