import type { Device, DeviceOccupancy, Workspace } from "./generated/protocol";

const nativeOperations = ["observe", "tap", "type", "key", "swipe", "gesture"];

type DeviceSummary = Device & {
  name?: string;
  connection?: string;
  state?: "idle" | "running" | "needsPrepare" | "error";
  occupiedBy?: string;
};

const kindNames: Record<string, string> = {
  physical: "真机",
  simulator: "模拟器",
  unknown: "环境待确认",
};

export function deviceKindLabel(device: Device) {
  return kindNames[device.kind] ?? "环境待确认";
}

export function deviceOnline(device: Device) {
  const summary = device as DeviceSummary;
  if (summary.connection) return summary.connection !== "offline";
  return device.presence?.status === "present";
}

export function deviceConnectionText(device: Device) {
  const connection = (device as DeviceSummary).connection;
  if (!connection) return deviceCarriers(device);
  return {
    usb: "USB",
    wireless: "无线",
    wifi: "无线",
    network: "网络",
    local: "本机",
    simulator: "模拟器",
    offline: "离线",
  }[connection] ?? connection;
}

export function deviceOccupiedText(
  device: Device,
  occupancies: DeviceOccupancy[],
  workspaces: Workspace[],
  workspace: string,
) {
  const summary = device as DeviceSummary;
  if (summary.occupiedBy) return summary.occupiedBy;
  return deviceOccupancyLabel(device, occupancies, workspaces, workspace);
}

const deviceReasons: Record<string, string> = {
  "official platform inventory observed this hardware": "系统已发现这台设备",
  "native executor has not been prepared": "执行器尚未准备",
  "selected CoreSimulator is booted; native XCTest preparation is separate": "模拟器已启动，执行器仍需单独准备",
  "connected HDC carrier observed; native preparation and runtime kind remain separate": "已检测到 HDC 连接，执行器仍需准备",
  "not yet probed": "尚未检测",
  "independent traffic configuration": "网络抓包独立配置",
  "the preparation step failed; prepare a new execution connection": "准备步骤失败，请重新准备",
  "native preparation resources are closing; prepare a new execution connection": "执行器正在关闭，请稍后重新准备",
  "native preparation resources are closed; prepare a new execution connection": "执行器已关闭，请重新准备",
  "the previous preparation was superseded; prepare a new execution connection": "上次准备已被替换，请重新准备",
  "preparation interrupted": "准备已中断，请重新准备",
  "PREPARATION_INTERRUPTED": "准备已中断，请重新准备",
  "PREPARATION_NEEDS_ATTENTION": "准备需要处理，请查看诊断",
  "PREPARATION_IN_PROGRESS": "设备正在准备，请等待当前准备结束",
  "PREPARATION_MUST_BE_RESOLVED": "上次准备尚未结束，请稍后重试",
  "PREPARATION_SUPERSEDED": "上次准备已被替换，请重新准备",
  "PREPARATION_ARTIFACT_BUDGET": "执行器安装文件超过大小限制",
  "PREPARATION_RESOURCE_CARRIER_UNSUPPORTED": "当前连接方式不支持准备执行器",
  "PREPARATION_NATIVE_SESSION_REQUIRED": "缺少可用的执行器会话",
  "PREPARATION_CLOSURE_IN_PROGRESS": "执行器正在关闭，请稍后重试",
  "CURRENT_PREPARATION_REQUIRED": "当前没有可用的准备记录，请重新准备",
  "WORKSPACE_REQUIRED": "请先选择工作区",
  "DEVICE_BUSY": "设备正在执行其他操作",
  "CONTROL_NEEDS_ATTENTION": "执行器需要处理，请查看诊断",
  "NATIVE_SESSION_NOT_IDLE": "原执行器仍在工作，请稍后重试",
  "IOS_AGENT_DELIVERY_REQUIRED": "请选择 iOS 执行器安装清单",
  "IOS_TARGET_REQUIRED": "无法识别 iOS 设备目标",
  "IOS_TARGET_KIND_REQUIRED": "无法确定 iOS 设备类型",
  "IOS_SIMULATOR_TARGET_REQUIRED": "无法识别 iOS 模拟器",
  "IOS_SIMULATOR_TARGET_IDENTITY_REQUIRED": "无法确认 iOS 模拟器身份",
  "IOS_DEBUG_IDENTITY_INVALID": "iOS 调试身份无效",
  "IOS_DELIVERY_COMPONENT_CHANGED": "iOS 执行器组件已变化，请重新准备",
  "IOS_DELIVERY_COMPONENT_INVALID": "iOS 执行器组件无效",
  "IOS_DELIVERY_DESCRIPTOR_INVALID": "iOS 执行器测试清单无效",
  "IOS_DELIVERY_EMBED_GRAPH_INVALID": "iOS 执行器内嵌组件不完整",
  "IOS_DELIVERY_EXECUTABLE_CHANGED": "iOS 执行器程序已变化，请重新准备",
  "IOS_DELIVERY_PATH_OUT_OF_SCOPE": "iOS 执行器文件路径超出允许范围",
  "IOS_DELIVERY_SOURCE_IDENTITY_INVALID": "iOS 执行器来源身份无效",
  "HARMONY_TEST_HAP_REQUIRED": "请选择鸿蒙测试 HAP",
  "HARMONY_EXECUTOR_BUNDLE_MISMATCH": "所选 HAP 不是 Vilox 鸿蒙执行器",
  "HARMONY_TEST_MODULE_MISMATCH": "所选 HAP 不是对应的鸿蒙测试模块",
  "HARMONY_RUNNER_SOURCE_MISMATCH": "鸿蒙执行器版本与当前 Engine 不匹配",
  "HARMONY_RUNNER_ARTIFACT_INVALID": "鸿蒙执行器文件无效",
  "HARMONY_HARDWARE_IDENTITY_REQUIRED": "无法识别鸿蒙设备的硬件身份",
  "HARMONY_EXPLICIT_DEBUG_TARGET_REQUIRED": "缺少鸿蒙调试目标",
  "HARMONY_DEBUG_IDENTITY_INVALID": "鸿蒙调试身份无效",
  "HARMONY_TARGET_API_INVALID": "无法读取鸿蒙设备系统版本",
  "HARMONY_TARGET_NOT_CONNECTED": "鸿蒙设备未连接",
  "HARMONY_TARGET_UNAUTHORIZED": "鸿蒙设备尚未授权调试",
  "HARMONY_UITEST_BRIDGE_ARCHITECTURE_INVALID": "无法确定鸿蒙测试桥架构",
  "HARMONY_UITEST_BRIDGE_ARTIFACT_INVALID": "鸿蒙测试桥文件无效",
  "HARMONY_UITEST_BRIDGE_ARTIFACT_REQUIRED": "缺少鸿蒙测试桥文件",
  "HARMONY_UITEST_BRIDGE_ELF_ARCHITECTURE_MISMATCH": "鸿蒙测试桥与设备架构不匹配",
  "HARMONY_UITEST_BRIDGE_SOURCE_MISMATCH": "鸿蒙测试桥版本与当前 Engine 不匹配",
  "ANDROID_EXECUTOR_APK_REQUIRED": "请选择 Android 执行器 APK",
  "ANDROID_EXECUTOR_PACKAGE_MISMATCH": "所选 APK 不是 Vilox Android 执行器",
  "TARGET_APP_REQUIRED": "请先为这个平台配置目标 App",
  "WORKSPACE_APP_SCOPE_REQUIRED": "请先选择工作区",
  "NATIVE_ARTIFACT_FILE_REQUIRED": "执行器安装文件不存在",
  "IOS_DEVICE_TUNNEL_ADDRESS_REQUIRED": "无法建立 iOS 设备连接",
  "IOS_EXPLICIT_NATIVE_PORT_REQUIRED": "无法分配 iOS 执行器端口",
  "IOS_PRODUCT_PATH_UNRESOLVED": "找不到 iOS 执行器安装文件",
  "IOS_PRODUCT_CHANGED": "iOS 执行器文件已变化，请重新准备",
  "IOS_SIMULATOR_MACHO_INVALID": "iOS 执行器与当前模拟器架构不匹配",
  "IOS_MACHO_ABI_UNSUPPORTED": "iOS 执行器架构不受支持",
  "ANDROID_DEBUG_COMMAND_TIMEOUT": "ADB 调试探测超时",
  "ANDROID_DEBUG_TARGET_NOT_READY": "ADB 调试连接未就绪",
  "DEVICE_DISCONNECTED": "设备已断开",
  "DEVICE_NOT_FOUND": "找不到这台设备",
  "DEVICE_ADDRESS_REQUIRED": "请填写设备地址",
  "DEVICE_BOOT_CHANGED": "设备已重新启动，请重新准备",
  "PLATFORM_UNSUPPORTED": "当前平台不支持无线连接",
  "IOS_WIRELESS_NOT_CONNECTED": "iOS 无线设备未连接或未配对",
  "STUDIO_UNREACHABLE": "无法连接 Vilox Engine",
  "STUDIO_DURABILITY_UNAVAILABLE": "本地存储暂不可用，请稍后重试",
  "PROVIDER_UNAVAILABLE": "当前平台执行器不可用",
  "NATIVE_SESSION_NOT_REPLACED": "原执行器仍未退出，请稍后重试",
  "NATIVE_INPUT_FAILED": "设备操作失败",
  "APP_ARTIFACT_TYPE_OR_BUDGET": "安装包类型不受支持或文件过大",
  "IPA_BUNDLE_ID_MISMATCH": "安装包与目标 App 不匹配",
  "HARMONY_INSTALL_INSUFFICIENT_DISK_SPACE": "鸿蒙设备存储空间不足",
  "adb device target not found": "找不到 ADB 设备",
  "HDC target is not connected": "鸿蒙设备未连接",
};

export function localizeDeviceReason(value?: string) {
  const reason = value?.trim();
  if (!reason) return "";
  return deviceReasons[reason] ?? deviceReasons[reason.toUpperCase()] ?? reason;
}

export function deviceLabel(device?: Device, deviceId = device?.deviceId ?? "") {
  const name = (device as DeviceSummary | undefined)?.name?.trim() ||
    device?.alias?.trim() || device?.model?.trim();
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
  const state = (device as DeviceSummary).state;
  if (state === "idle")
    return { status: "ready", badge: "ready", label: "空闲", detail: "执行器已连接,可以直接操作。" };
  if (state === "running")
    return { status: "busy", badge: "running", label: "运行中", detail: "设备正被任务占用。" };
  if (state === "needsPrepare")
    return { status: "unprepared", badge: "needs_setup", label: "需要准备", detail: "完成系统调试并准备执行器。" };
  if (state === "error")
    return { status: "error", badge: "needs_setup", label: "出错", detail: "执行器需要处理,请查看诊断。" };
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
