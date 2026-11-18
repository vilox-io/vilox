import type { Device, DeviceOccupancy, Hold, PreparationSummary, Workspace } from "./generated/protocol";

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
  return !device.fenced && !device.activeInputId && canObserve(device) && device.capabilities[operation]?.status === "available";
}

// The Engine publishes needs_attention with this device's own session id only
// when that execution session was stopped or must be replaced; capture and
// replacement fences carry no session id. An input still awaiting its result
// keeps its original recovery path.
function executionSessionEnded(device: Device) {
  return device.control?.status === "needs_attention" && !!device.control.sessionId &&
    device.control.sessionId === device.sessionId && !device.activeInputId;
}

export function canResetExecution(device: Device, preparation?: PreparationSummary, manualHold?: Hold | null) {
  return executionSessionEnded(device) && preparation?.state === "completed" &&
    preparation.preparationId === device.preparationId &&
    (!device.holdId || (manualHold?.holdId === device.holdId && manualHold.state === "active"));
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
  if (preparation?.state === "closing") {
    return { status: "preparing", badge: "running", label: "关闭中", detail: "正在关闭原执行连接；关闭确认前不能重新接入。" };
  }
  if (preparation?.state === "preparing") {
    return { status: "preparing", badge: "running", label: "准备中", detail: "正在准备此设备的执行连接。" };
  }
  if (preparation?.state === "resources_closed" && !device.holdId && !device.activeInputId) {
    return { status: "unprepared", badge: "needs_setup", label: "未接入", detail: "执行连接已关闭，重新准备后即可使用。" };
  }
  if (device.fenced) {
    if (executionSessionEnded(device)) {
      return { status: "attention", badge: "undetermined", label: "需重置执行会话", detail: "手机上的执行会话已结束，需要替换为新会话，无需重启手机。核对原记录后重置执行会话，原操作不会重放。" };
    }
    return { status: "attention", badge: "undetermined", label: "需处理", detail: "后续输入已阻断，请先核对原记录。" };
  }
  if (device.control?.status === "reconnecting") {
    return { status: "reconnecting", badge: "running", label: "重连中", detail: "正在恢复此设备的连接，已派发操作不会重发。" };
  }
  if (device.control?.status === "disconnected" && device.presence?.status === "present") {
    return { status: "disconnected", badge: "needs_setup", label: "控制未连接", detail: "设备已发现，执行器控制连接已断开，需要接回或恢复执行连接。" };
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
  if (device.holdId) {
    if (manualHold?.holdId === device.holdId && manualHold.deviceId === device.deviceId &&
        manualHold.ownerKind === "manual" && manualHold.state === "active") {
      return { status: "busy", badge: "running", label: "手工控制中", detail: device.activeInputId
        ? "当前项目的手工操作正在执行，等待原回执后继续控制。"
        : "当前项目的手工控制会话正在使用此设备，可继续操作或结束控制。" };
    }
    return { status: "busy", badge: "running", label: "占用中", detail: "已有任务或控制会话占用此设备，结束原占用后才能开始新的控制或任务。" };
  }
  if (device.activeInputId) {
    return { status: "busy", badge: "running", label: "执行中", detail: "原操作正在执行，等待其完成回执；暂不接受另一条输入。" };
  }
  if (!nativeOperations.every((operation) => device.capabilities[operation]?.status === "available")) {
    return { status: "unverified", badge: "needs_setup", label: "部分操作可用", detail: "执行连接已建立；可用操作请查看能力清单，运行结果以各次回执与检查为准。" };
  }
  return { status: "ready", badge: "ready", label: "已接入", detail: "执行连接已建立，当前无任务或控制占用；执行时仍须核对当前项目的 App 范围与权限。" };
}

export function deviceCarriers(device: Device) {
  const carriers = device.presence?.carriers ?? [];
  if (!carriers.length) return "连接方式尚未确认";
  return [...new Set(carriers.map((carrier) => {
    const name = carrier.kind === "usb" ? "USB" : carrier.kind === "wifi" ? "Wi-Fi" : carrier.kind === "local" ? "本机模拟器连接" : carrier.kind === "network" ? "网络调试连接" : carrier.kind === "unknown" ? "连接待确认" : "系统连接";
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
