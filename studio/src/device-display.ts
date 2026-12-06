import type { DeviceSummary } from "./generated/protocol";
import type { StatusTone } from "./ui";

const PLATFORM_LABELS: Record<string, string> = {
  android: "Android",
  ios: "iOS",
  harmony: "HarmonyOS",
};

const KIND_LABELS: Record<string, string> = {
  physical: "真机",
  simulator: "模拟器",
  unknown: "环境待确认",
};

const CONNECTION_LABELS: Record<string, string> = {
  usb: "USB",
  wireless: "无线",
  wifi: "无线",
  network: "网络",
  local: "本机",
  simulator: "模拟器",
};

export function platformLabel(platform?: string) {
  return PLATFORM_LABELS[platform ?? ""] ?? platform ?? "未知平台";
}

export function deviceKindLabel(kind?: string) {
  if (!kind) return "设备";
  return KIND_LABELS[kind] ?? kind;
}

export function connectionLabel(connection?: string) {
  return CONNECTION_LABELS[connection ?? ""] || connection || "连接方式未提供";
}

export function deviceName(
  device?: Pick<DeviceSummary, "deviceId" | "name"> & { alias?: string; model?: string },
  fallbackId = "",
) {
  const name = device?.name?.trim() || device?.alias?.trim() || device?.model?.trim();
  return name || (device?.deviceId || fallbackId).slice(-8);
}

export function deviceSummaryLine(
  device?: Pick<DeviceSummary, "platform" | "kind"> & { osVersion?: string },
  withVersion = false,
) {
  return `${platformLabel(device?.platform)} · ${deviceKindLabel(device?.kind)}`
    + (withVersion && device?.osVersion ? ` · ${device.osVersion}` : "");
}

export function captureCALabel(ca?: DeviceSummary["ca"]) {
  switch (ca?.status) {
    case "ready":
      return "已安装";
    case "needs_setup":
      return "未安装";
    case "unknown":
      return "无法检测";
    default:
      return "待确认";
  }
}

type DeviceStatusView = {
  state: string;
  connection: DeviceSummary["connection"];
  occupiedBy?: string;
  occupiedRun?: string;
  occupiedCase?: string;
  ready?: boolean;
};

function occupiedDetail(device: DeviceStatusView) {
  const caseId = device.occupiedCase?.trim();
  const runId = device.occupiedRun?.trim();
  if (caseId && runId) return `正在运行 ${caseId}（${runId.slice(0, 8)}）。`;
  if (caseId) return `正在运行 ${caseId}。`;
  if (runId) return `正在运行 ${runId.slice(0, 8)}。`;
  if (device.occupiedBy?.trim()) return `由 ${device.occupiedBy} 占用。`;
  return "设备正被任务占用。";
}

export function deviceStatus(device: DeviceStatusView) {
  if (device.connection === "offline")
    return { tone: "muted" as StatusTone, label: "离线", selectable: false, reason: "设备离线", detail: "设备已离线。" };
  if (device.state === "occupied" || device.occupiedRun || device.occupiedCase)
    return { tone: "info" as StatusTone, label: "占用中", selectable: false, reason: "设备正在使用", detail: occupiedDetail(device) };
  if (device.state === "running" || device.occupiedBy)
    return { tone: "info" as StatusTone, label: "运行中", selectable: false, reason: "设备正在使用", detail: occupiedDetail(device) };
  if (device.state === "ready" || device.ready === true)
    return { tone: "ok" as StatusTone, label: "就绪", selectable: true, reason: "", detail: "执行器已准备，可以开始运行或手动操作。" };
  if (device.state === "needsPrepare")
    return { tone: "warn" as StatusTone, label: "需要准备", selectable: false, reason: "先在设备页准备这台设备", detail: "完成系统调试并准备执行器。" };
  if (device.state === "error")
    return { tone: "err" as StatusTone, label: "出错", selectable: false, reason: "设备当前出错", detail: "执行器需要处理，请查看诊断。" };
  return { tone: "ok" as StatusTone, label: "空闲", selectable: true, reason: "", detail: "执行器已连接，可以直接操作。" };
}
