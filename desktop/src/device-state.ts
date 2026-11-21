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

export type DeviceBlockerCode =
  | "LOCAL_INPUT_RECEIPT_UNKNOWN"
  | "MANUAL_HOLD_RESULT_UNKNOWN"
  | "PREPARATION_RESULT_UNKNOWN"
  | "INPUT_RESULT_UNKNOWN"
  | "EXECUTION_SESSION_ENDED"
  | "DEVICE_FENCED"
  | "EXECUTOR_NEEDS_ATTENTION"
  | "EXECUTOR_DISCONNECTED";

export type DeviceRecoveryActionKind =
  | "reset_execution"
  | "reconcile_input"
  | "review_preparation"
  | "review_device";

export interface DeviceBlocker {
  code: DeviceBlockerCode;
  detail: string;
}

export interface DeviceRecoveryAction {
  kind: DeviceRecoveryActionKind;
  label: string;
  detail: string;
}

export interface DeviceRecoveryPlan {
  blockers: DeviceBlocker[];
  actions: DeviceRecoveryAction[];
  canResetExecution: boolean;
}

// Recovery decisions remain separate from the primary device badge. A capture
// fence, an unknown input and an ended execution session are different facts
// even though all three require the user's attention.
export function deviceRecoveryPlan(
  device: Device,
  preparation?: PreparationSummary,
  manualHold?: Hold | null,
  unknownInput = false,
): DeviceRecoveryPlan {
  const blockers: DeviceBlocker[] = [];
  const actions: DeviceRecoveryAction[] = [];
  const addBlocker = (code: DeviceBlockerCode, detail: string) => {
    if (!blockers.some(item => item.code === code)) blockers.push({ code, detail });
  };
  const addAction = (action: DeviceRecoveryAction) => {
    if (!actions.some(item => item.kind === action.kind)) actions.push(action);
  };
  if (unknownInput) {
    addBlocker("LOCAL_INPUT_RECEIPT_UNKNOWN", "本页面发出的操作未取得确定回执；只能核对原操作，不能重放。");
  }
  if (manualHold?.state === "needs_attention") {
    addBlocker("MANUAL_HOLD_RESULT_UNKNOWN", "当前手工控制占用仍有未确认结果，需要核对原记录。");
    addAction({
      kind: "review_device",
      label: "打开原手工会话记录",
      detail: "核对原控制占用和输入结算；不会自动重发操作。",
    });
  }
  if (preparation?.state === "needs_attention" || preparation?.state === "interrupted") {
    addBlocker("PREPARATION_RESULT_UNKNOWN", "设备接入记录仍有未确认结果，需要核对原接入步骤。");
    addAction({
      kind: "review_preparation",
      label: "打开设备接入记录",
      detail: "核对准备步骤和原资源关闭状态；不会自动重新准备。",
    });
  }
  if (device.fenced) {
    if (executionSessionEnded(device)) {
      addBlocker("EXECUTION_SESSION_ENDED", "手机上的原执行会话已结束；核对原操作后可替换为新会话。");
    } else if (device.activeInputId) {
      addBlocker("INPUT_RESULT_UNKNOWN", "原输入结果尚未确认；设备已阻断后续输入，未知操作不能重放。");
    } else {
      addBlocker("DEVICE_FENCED", "后续输入已被阻断；这可能是采集、执行器替换或原操作记录造成的，需要按原记录核对。");
    }
  }
  if (device.control?.status === "needs_attention") {
    addBlocker("EXECUTOR_NEEDS_ATTENTION", "执行器报告需要核对的连接状态；已派发操作不会自动重发。");
    addAction({
      kind: "review_device",
      label: "打开执行器连接记录",
      detail: "核对当前执行器身份和连接状态；不会在原因不明时重试。",
    });
  }
  if (device.control?.status === "disconnected") {
    addBlocker("EXECUTOR_DISCONNECTED", "执行器控制连接已断开；重连后仍需核对当前设备与原任务事实。");
    addAction({
      kind: "review_device",
      label: "打开设备连接记录",
      detail: "核对设备发现、载体和原执行连接；不会自动重放操作。",
    });
  }
  if (device.activeInputId && device.fenced) {
    addAction({
      kind: "reconcile_input",
      label: "核对原操作结果",
      detail: "只读取原输入及其回执，不重复派发。",
    });
  }
  if (device.fenced && !executionSessionEnded(device) && !device.activeInputId) {
    addAction({
      kind: "review_device",
      label: "打开设备原记录",
      detail: "核对原采集、执行器替换或接入记录；不会重置执行会话。",
    });
  }
  const resetAllowed = !unknownInput && canResetExecution(device, preparation, manualHold);
  if (resetAllowed) {
    addAction({
      kind: "reset_execution",
      label: "重置执行会话",
      detail: "只替换已结束的原执行会话，不重启手机，也不重放历史输入。",
    });
  }
  return { blockers, actions, canResetExecution: resetAllowed };
}

// This is the single displayed state for every device surface. It deliberately
// depends only on the authoritative Device snapshot. Preparation, ownership
// and local receipt facts are rendered separately instead of producing a
// different primary badge in each page.
export function deviceState(device: Device) {
  if (device.fenced) {
    return { status: "attention", badge: "undetermined", label: "后续输入待核对", detail: "后续输入已阻断；请按原操作、采集或接入记录核对，未知操作不会重放。" };
  }
  if (device.control?.status === "reconnecting") {
    return { status: "reconnecting", badge: "running", label: "执行器重连中", detail: "正在恢复此设备的执行器连接，已派发操作不会重发。" };
  }
  if (device.control?.status === "disconnected" && device.presence?.status === "present") {
    return { status: "disconnected", badge: "needs_setup", label: "执行器未连接", detail: "设备已发现，但执行器控制连接尚未建立。" };
  }
  if (device.control?.status === "disconnected" ||
    (device.presence?.status === "absent" && device.control?.status !== "connected")) {
    return { status: "offline", badge: "offline", label: "设备离线", detail: "设备或执行器连接已断开，重连后会重新核对。" };
  }
  if (device.control?.status === "needs_attention") {
    return { status: "unknown", badge: "unknown", label: "执行器连接待核对", detail: "执行器报告需要核对的连接状态；新增操作已暂停。" };
  }
  if (device.presence?.status === "unknown" && device.control?.status !== "connected") {
    return { status: "unknown", badge: "unknown", label: "设备状态待确认", detail: "暂时无法确认设备发现或执行器连接。" };
  }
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
