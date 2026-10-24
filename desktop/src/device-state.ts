import type { Device, Hold, PreparationSummary } from "./generated/protocol";

const nativeOperations = ["observe", "tap", "type", "key", "swipe", "gesture"];

export function deviceLabel(device?: Device, deviceId = device?.deviceId ?? "") {
  const name = device?.alias?.trim() || device?.model?.trim();
  if (name) return name;
  if (!device) return deviceId.slice(-8);
  const platform = { android: "Android", ios: "iOS", harmony: "HarmonyOS" }[device.platform];
  const kind = device.kind === "simulator" ? "模拟器" : device.kind === "physical" ? "真机" : "环境待确认";
  return `${platform} · ${kind} · ${deviceId.slice(-8)}`;
}

export function canObserve(device: Device) {
  return device.control?.status === "connected" &&
    device.readiness.program?.status === "ready" &&
    device.capabilities.observe?.status === "available";
}

export function canInput(device: Device, operation: string) {
  return !device.fenced && !device.activeInputId && canObserve(device) && device.capabilities[operation]?.status === "available";
}

export function deviceState(
  device: Device,
  preparation?: PreparationSummary,
  manualHold?: Hold | null,
  unknownInput = false,
) {
  if (manualHold?.state === "needs_attention" || unknownInput ||
    preparation?.state === "needs_attention" || preparation?.state === "interrupted") {
    return { status: "attention", badge: "undetermined", label: "需处理", detail: "已有操作或接入结果未确认，请先核对原记录。" };
  }
  if (preparation?.state === "preparing" || preparation?.state === "closing") {
    return { status: "preparing", badge: "running", label: "准备中", detail: "正在准备此设备的执行连接。" };
  }
  if (preparation?.state === "resources_closed" && !device.holdId && !device.activeInputId) {
    return { status: "unprepared", badge: "needs_setup", label: "未接入", detail: "执行连接已关闭，重新准备后即可使用。" };
  }
  if (device.fenced) {
    return { status: "attention", badge: "undetermined", label: "需处理", detail: "后续输入已阻断，请先核对原记录。" };
  }
  if (device.control?.status === "reconnecting") {
    return { status: "reconnecting", badge: "running", label: "重连中", detail: "正在恢复此设备的连接，已派发操作不会重发。" };
  }
  if (device.control?.status === "disconnected" ||
    (device.presence?.status === "absent" && device.control?.status !== "connected")) {
    return { status: "offline", badge: "offline", label: "离线", detail: "设备或控制连接已断开，重连后会重新核对。" };
  }
  if ((device.control?.status === "needs_attention" && device.readiness.program?.status === "ready") ||
    (device.presence?.status === "unknown" && device.control?.status !== "connected")) {
    return { status: "unknown", badge: "unknown", label: "状态待确认", detail: "暂时无法确认连接；已暂停新增控制操作。" };
  }
  if (device.control?.status !== "connected" || device.readiness.program?.status !== "ready") {
    return { status: "unprepared", badge: "needs_setup", label: "未接入", detail: "完成系统调试和设备准备后即可使用。" };
  }
  if (!nativeOperations.every((operation) => device.capabilities[operation]?.status === "available")) {
    return { status: "unverified", badge: "needs_setup", label: "部分操作可用", detail: "执行连接已建立；可用操作请查看能力清单，运行结果以各次回执与检查为准。" };
  }
  return { status: "ready", badge: "ready", label: "可测试", detail: "执行连接可用；运行结果以各次回执与检查为准。" };
}

export function deviceCarriers(device: Device) {
  const carriers = device.presence?.carriers ?? [];
  if (!carriers.length) return "连接方式尚未确认";
  return [...new Set(carriers.map((carrier) => {
    const name = carrier.kind === "usb" ? "USB" : carrier.kind === "wifi" ? "Wi-Fi" : carrier.kind === "local" ? "本机模拟器连接" : carrier.kind === "network" ? "网络调试连接" : carrier.kind === "unknown" ? "连接待确认" : "系统连接";
    return name + (carrier.state === "needs_setup" ? " · 需要系统设置" : "");
  }))].join(" / ");
}
