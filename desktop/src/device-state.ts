import type { Device, DeviceOccupancy, Workspace } from "./generated/protocol";

const nativeOperations = ["observe", "tap", "type", "key", "swipe", "gesture"];

export function deviceLabel(device?: Device, deviceId = device?.deviceId ?? "") {
  const name = device?.alias?.trim() || device?.model?.trim();
  if (name) return name;
  if (!device) return deviceId.slice(-8);
  const platform = { android: "Android", ios: "iOS", harmony: "HarmonyOS" }[device.platform];
  const kind = device.kind === "simulator" ? "模拟器" : device.kind === "physical" ? "真机" : "环境待确认";
  return `${platform} · ${kind} · ${deviceId.slice(-8)}`;
}

// Only the current hold projection and authorized workspace list can name an
// owner. Preparation provenance and loaded run history do not establish it.
export function deviceOccupancyLabel(device: Device, occupancies: DeviceOccupancy[], workspaces: Workspace[], workspace: string) {
  if (!device.holdId) return "未占用";
  const occupancy = occupancies.find(item => item.deviceId === device.deviceId && item.holdId === device.holdId);
  const owner = occupancy && workspaces.find(item => item.workspaceId === occupancy.workspaceId);
  if (!owner) return "占用中";
  return owner.workspaceId === workspace ? "当前项目占用" : `由 ${owner.name} 占用`;
}

export function canObserve(device: Device) {
  return device.control?.status === "connected" &&
    device.readiness.program?.status === "ready" &&
    device.capabilities.observe?.status === "available";
}

export function canInput(device: Device, operation: string) {
  return !device.activeInputId && canObserve(device) && device.capabilities[operation]?.status === "available";
}

// This is the single displayed state for every device surface. It deliberately
// depends only on the authoritative Device snapshot.
export function deviceState(device: Device) {
  if (device.control?.status !== "connected" || device.readiness.program?.status !== "ready") {
    return { status: "unprepared", badge: "needs_setup", label: "执行器未连接", detail: "完成系统调试和设备准备后，执行器连接才会建立。" };
  }
  if (device.holdId) {
    return { status: "busy", badge: "running", label: "执行器已连接 · 设备占用中", detail: device.activeInputId
      ? "执行器已连接；原操作正在执行，等待回执后继续。"
      : "执行器已连接；当前控制或任务占用此设备，结束原占用后才能开始新的操作。" };
  }
  if (device.activeInputId) {
    return { status: "busy", badge: "running", label: "执行器已连接 · 操作执行中", detail: "执行器已连接；原操作正在执行，等待其完成回执。" };
  }
  if (!nativeOperations.every((operation) => device.capabilities[operation]?.status === "available")) {
    return { status: "unverified", badge: "needs_setup", label: "执行器已连接", detail: "执行器控制连接已建立；部分原生操作能力不可用，任务是否可开始仍需按项目范围和权限核对。" };
  }
  return { status: "ready", badge: "ready", label: "执行器已连接", detail: "执行器控制连接已建立，当前无任务或控制占用；这不代表任务已就绪，执行前仍须核对项目 App 范围、权限和本次任务前置。" };
}

export function deviceCarriers(device: Device) {
  const carriers = device.presence?.carriers ?? [];
  if (!carriers.length) return "连接方式未提供";
  return [...new Set(carriers.map((carrier) => {
    const name = carrier.kind === "usb" ? "USB" : carrier.kind === "wifi" ? "Wi-Fi" : carrier.kind === "local" ? "本机模拟器连接" : carrier.kind === "network" ? "网络调试连接" : "系统连接";
    return name + (carrier.state === "needs_setup" ? " · 需要系统设置" : "");
  }))].join(" / ");
}

export function androidDebugIssue(device: Device) {
  if (device.platform !== "android") return undefined;
  const debug = device.readiness.debug;
  if (debug?.status !== "unavailable") return undefined;
  if (debug.basis === "ANDROID_DEBUG_COMMAND_TIMEOUT") return "ADB 调试探测超时";
  if (debug.basis === "ANDROID_DEBUG_TARGET_NOT_READY") return "ADB 调试连接未就绪";
  return "ADB 调试命令失败";
}
