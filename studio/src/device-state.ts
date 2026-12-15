import { StudioError } from "./bridge";

const runHints: Record<string, string> = {
  HARMONY_WLAN_CONNECTED_ROW_NOT_FOUND: "请在鸿蒙的 WLAN 设置中连接网络，再开始抓包。",
  MODEL_CAPABILITY_NOT_CONFIGURED: "请在当前工作区的模型设置中选择视觉模型。",
  DEVICE_NOT_PREPARED: "请在设备页重新准备执行器。",
};

export function runReasonLabel(reason: string) {
  const code = reason.split(":", 1)[0].trim().toUpperCase();
  const hint = runHints[code];
  return hint ? `${reason} · ${hint}` : reason;
}

const deviceReasons: Record<string, string> = {
  ...runHints,
  "selected CoreSimulator is booted; native XCTest preparation is separate": "模拟器已启动，执行器仍需单独准备",
  "connected HDC carrier observed; native preparation and runtime kind remain separate": "已检测到 HDC 连接，执行器仍需准备",
  "not yet probed": "尚未检测",
  "independent traffic configuration": "网络抓包独立配置",
  "PREPARATION_ARTIFACT_BUDGET": "执行器安装文件超过大小限制",
  "WORKSPACE_REQUIRED": "请先选择工作区",
  "DEVICE_BUSY": "设备正在执行其他操作",
  "DEVICE_OBSERVATION_EXECUTING": "设备正在执行用例，暂时没有可展示的执行证据快照；执行产生校验证据后即可查看。",
  "NATIVE_SESSION_NOT_IDLE": "原执行器仍在工作，请稍后重试",
  "IOS_TARGET_REQUIRED": "无法识别 iOS 设备目标",
  "IOS_TARGET_KIND_REQUIRED": "无法确定 iOS 设备类型",
  "IOS_SIMULATOR_TARGET_REQUIRED": "无法识别 iOS 模拟器",
  "IOS_SIMULATOR_TARGET_IDENTITY_REQUIRED": "无法确认 iOS 模拟器身份",
  "IOS_DEBUG_IDENTITY_INVALID": "iOS 调试身份无效",
  "HARMONY_TEST_HAP_REQUIRED": "请选择鸿蒙测试 HAP",
  "HARMONY_HARDWARE_IDENTITY_REQUIRED": "无法识别鸿蒙设备的硬件身份",
  "HARMONY_EXPLICIT_DEBUG_TARGET_REQUIRED": "缺少鸿蒙调试目标",
  "HARMONY_DEBUG_IDENTITY_INVALID": "鸿蒙调试身份无效",
  "HARMONY_TARGET_API_INVALID": "无法读取鸿蒙设备系统版本",
  "HARMONY_TARGET_NOT_CONNECTED": "鸿蒙设备未连接",
  "HARMONY_TARGET_UNAUTHORIZED": "鸿蒙设备尚未授权调试",
  "HARMONY_SIGNING_PHYSICAL_DEVICE_REQUIRED": "请连接要准备的鸿蒙真机。",
  "HARMONY_SIGNING_CONFIG_REQUIRED": "请导入 DevEco 为 Vilox 生成的完整调试签名配置。",
  "HARMONY_SIGNING_CONFIG_INVALID": "签名配置无效，请重新选择 DevEco 项目配置。",
  "HARMONY_SIGNING_CONFIG_WRITE_FAILED": "无法保存签名配置，请检查 ~/.vilox 的写入权限。",
  "HARMONY_SIGNING_IMPORT_FAILED": "无法导入签名，请检查设备连接后重试。",
  "HARMONY_SIGNING_KEYSTORE_INVALID": "找不到 DevEco 配置中的 .p12 密钥库。",
  "HARMONY_SIGNING_CERT_INVALID": "无法读取 DevEco 配置中的 .cer 证书。",
  "HARMONY_SIGNING_PROFILE_INVALID": "无法验证 .p7b 描述文件，请检查文件或在 DevEco 中更新调试签名。",
  "HARMONY_SIGNING_PROFILE_TYPE_INVALID": "请选择 DevEco 生成的调试签名配置。",
  "HARMONY_SIGNING_PROFILE_BUNDLE_MISMATCH": "描述文件的包名必须是 dev.vilox.mobile。",
  "HARMONY_SIGNING_PROFILE_DEVICE_NOT_COVERED": "描述文件未包含这台设备，请连接该设备并在 DevEco 中更新调试签名。",
  "HARMONY_SIGNING_PROFILE_EXPIRED": "描述文件已过期或尚未生效，请在 DevEco 中更新调试签名。",
  "HARMONY_SIGNING_CERT_PROFILE_MISMATCH": "证书与描述文件不匹配，请导入 DevEco 同一次生成的签名配置。",
  "HARMONY_SIGNING_MATERIAL_INVALID": "无法读取 DevEco 签名加密材料，请检查 .p12 同级的 material 目录。",
  "HARMONY_SIGNING_TOOL_UNAVAILABLE": "当前 HDC 工具目录缺少 HAP 签名工具，请检查鸿蒙 SDK。",
  "HARMONY_SIGNING_JAVA_UNAVAILABLE": "缺少 Java，请安装 JDK 后再准备设备。",
  "HARMONY_SIGNING_KEYSTORE_PASSWORD_INVALID": "密钥库密码验证失败，请检查 DevEco 签名配置。",
  "HARMONY_SIGNING_KEY_PASSWORD_INVALID": "签名密钥密码验证失败，请检查 DevEco 签名配置。",
  "HARMONY_SIGNING_HAP_INVALID": "当前 Vilox 运行时缺少有效的鸿蒙执行器，请检查安装包。",
  "HARMONY_EXECUTOR_HAP_PAIR_INVALID": "鸿蒙执行器的主模块和测试模块不匹配，请检查 Vilox 安装包。",
  "HARMONY_SIGNING_FAILED": "HAP 签名失败，请检查 DevEco 的签名材料。",
  "HARMONY_UITEST_BRIDGE_ARCHITECTURE_INVALID": "无法确定鸿蒙测试桥架构",
  "HARMONY_UITEST_BRIDGE_ARTIFACT_INVALID": "鸿蒙测试桥文件无效",
  "HARMONY_UITEST_BRIDGE_ARTIFACT_REQUIRED": "缺少鸿蒙测试桥文件",
  "HARMONY_UITEST_BRIDGE_ELF_ARCHITECTURE_MISMATCH": "鸿蒙测试桥与设备架构不匹配",
  "ANDROID_EXECUTOR_APK_REQUIRED": "请选择 Android 执行器 APK",
  "ANDROID_INSTALL_AUTHORIZATION_REQUIRED": "设备厂商要求人工确认安装授权；请在设备上完成安装授权（vivo/OriginOS 可能需要验证 vivo 账号）后重试",
  "TARGET_APP_REQUIRED": "请先为这个平台配置目标 App",
  "WORKSPACE_APP_SCOPE_REQUIRED": "请先选择工作区",
  "IOS_DEVICE_TUNNEL_ADDRESS_REQUIRED": "无法建立 iOS 设备连接",
  "IOS_EXPLICIT_NATIVE_PORT_REQUIRED": "无法分配 iOS 执行器端口",
  "IOS_PRODUCT_PATH_UNRESOLVED": "找不到 iOS 执行器安装文件",
  "ANDROID_DEBUG_COMMAND_TIMEOUT": "ADB 调试探测超时",
  "ANDROID_DEBUG_TARGET_NOT_READY": "ADB 调试连接未就绪",
  "ANDROID_AVD_INSTANCE_PATH_UNAVAILABLE": "无法确认 Android 模拟器实例",
  "ANDROID_RUNTIME_KIND_UNAVAILABLE": "无法确认 Android 设备运行类型",
  "ANDROID_DEBUG_COMMAND_FAILED": "ADB 调试命令执行失败",
  "ANDROID_SELECTED_IDENTITY_UNAVAILABLE": "无法确认所选 Android 设备身份",
  "IOS_PLATFORM_INVENTORY_UNAVAILABLE": "无法读取 iOS 设备清单",
  "IOS_USB_INVENTORY_UNAVAILABLE": "无法读取 iOS USB 连接状态",
  "IOS_SIMULATOR_INVENTORY_UNAVAILABLE": "无法读取 iOS 模拟器清单",
  "HARMONY_HDC_INVENTORY_INVALID": "鸿蒙设备清单格式无效",
  "HARMONY_SIMULATOR_INVENTORY_UNAVAILABLE": "无法读取鸿蒙模拟器清单",
  "HARMONY_SIMULATOR_INSTANCE_INVALID": "鸿蒙模拟器实例信息无效",
  "HARMONY_SIMULATOR_PROCESS_UNAVAILABLE": "无法确认鸿蒙模拟器进程",
  "HARMONY_SIMULATOR_PORT_UNAVAILABLE": "无法确认鸿蒙模拟器端口",
  "HARMONY_SIMULATOR_PORT_AMBIGUOUS": "鸿蒙模拟器端口归属不明确",
  "HARMONY_IDENTITY_INVALID": "无法确认鸿蒙设备身份",
  "PLATFORM_COMMAND_DEADLINE_EXCEEDED": "平台设备命令超时",
  "PLATFORM_COMMAND_CANCELLED": "平台设备命令已取消",
  "PLATFORM_COMMAND_FAILED": "平台设备命令执行失败",
  "PLATFORM_DISCOVERY_UNAVAILABLE": "平台设备发现失败",
  "invalid iOS device inventory": "iOS 设备清单格式无效",
  "invalid iOS simulator inventory": "iOS 模拟器清单格式无效",
  "invalid iOS simulator identity": "iOS 模拟器身份无效",
  "OpenHarmony hdc tool unavailable": "找不到 OpenHarmony HDC 工具",
  "DEVICE_DISCONNECTED": "设备已断开",
  "DEVICE_NOT_FOUND": "找不到这台设备",
  "DEVICE_ADDRESS_REQUIRED": "请填写设备地址",
  "PLATFORM_UNSUPPORTED": "当前平台不支持无线连接",
  "STUDIO_UNREACHABLE": "无法连接 Vilox Engine",
  "PROVIDER_UNAVAILABLE": "当前平台执行器不可用",
  "APP_ARTIFACT_TYPE_OR_BUDGET": "安装包类型不受支持或文件过大",
  "IPA_BUNDLE_ID_MISMATCH": "安装包与目标 App 不匹配",
  "adb device target not found": "找不到 ADB 设备",
  "HDC target is not connected": "鸿蒙设备未连接",
  "CAPTURE_STUDIO_SESSION_DISCONNECTED": "抓包会话已断开，请重新进入抓包页",
  "CAPTURE_DEVICE_CONFLICT": "抓包地址已变化，请先恢复原代理",
  "CAPTURE_IOS_SIMULATOR_EXCLUSIVE": "iOS 模拟器共用 Mac 系统代理，同一时间只能抓包一台",
  "CAPTURE_OWNER_CONFLICT": "这台设备的代理由其他会话或运行占用",
  "CAPTURE_PROXY_PROVIDER_UNAVAILABLE": "当前平台不支持配置代理",
  "CAPTURE_PROXY_VERIFIER_UNAVAILABLE": "无法验证代理连通性",
  "CAPTURE_WORKSPACE_CONFLICT": "这台设备的代理由其他工作区占用",
  "CAPTURE_WORKSPACE_REQUIRED": "请先选择工作区",
};

type DiagnosticDevice = { platform?: string; kind?: string; connection?: string };

// A run only has the device facts frozen at start. Never use today's proxy
// plan, network or pairing state to explain an archived failure.
export function iphoneDiagnostic(reason?: string, device?: DiagnosticDevice) {
  if (device && (device.platform !== "ios" || device.kind !== "physical")) return;
  const code = reason?.trim().split(":", 1)[0].trim();
  if (!code) return;
  const diagnosis = (stage: string, summary: string, action: string) => ({ stage, summary, action, code });
  const prepare = "在设备页选择这台 iPhone，点击「准备设备」。";
  const discover = "解锁 iPhone，确认 Mac 和手机所在的网络允许设备互相发现，再刷新无线设备。";
  const wifi = "在 iPhone 的「设置 → 无线局域网」中确认当前网络，再打开该网络的详情。";
  switch (code) {
    case "IOS_WIRELESS_NOT_CONNECTED":
      return diagnosis("无线发现", "Apple 未返回可用的无线调试连接。", discover);
    case "IOS_WIRELESS_DISCOVERY_INVALID":
    case "IOS_PLATFORM_INVENTORY_UNAVAILABLE":
      return diagnosis("无线发现", "无法读取 Apple 的设备清单。", "在 Mac 上运行 xcrun devicectl list devices，检查 Xcode 能否列出设备。");
    case "IOS_DISCOVERED_COREDEVICE_TARGET_REQUIRED":
    case "IOS_EXPLICIT_COREDEVICE_TARGET_REQUIRED":
      return diagnosis("无线发现", "无法确定要连接的 Apple 设备。", "刷新无线设备并选择目标 iPhone。");
    case "IOS_WIRELESS_PAIRING_REQUIRED":
      return diagnosis("设备配对", "Apple 未确认这台设备的配对身份。", "用数据线连接 Mac，在 iPhone 上确认信任，并在 Xcode 中完成配对。");
    case "IOS_DEVICE_TUNNEL_ADDRESS_REQUIRED":
    case "IOS_DEVICE_TUNNEL_ADDRESS_INVALID":
      return diagnosis("调试连接", "Apple 调试通道缺少可用地址。", discover);
    case "IOS_RUNNER_CERTIFICATE_NOT_TRUSTED":
      return diagnosis("XCTest 启动", "iOS 拒绝启动执行器，开发者证书尚未受信任。", "在「设置 → 通用 → VPN 与设备管理」中核对并信任执行器的开发者，再准备设备。");
    case "IOS_RUNNER_AUTOMATION_MODE_TIMEOUT":
      return diagnosis("XCTest 启动", "XCTest 等待启用自动化模式超时。", "在 iPhone 的「设置 → 开发者」中检查 UI 自动化开关，并处理系统提示。");
    case "IOS_PROXY_DEVICE_NOT_PREPARED":
      return diagnosis("执行器会话", "设置或撤销 Wi-Fi 代理需要已准备的执行器。", prepare);
    case "IOS_WIFI_ROW_UNAVAILABLE":
    case "IOS_WIFI_PAGE_UNAVAILABLE":
    case "IOS_WIFI_DETAIL_ENTRY_UNAVAILABLE":
    case "IOS_WIFI_NETWORK_DETAIL_UNAVAILABLE":
    case "IOS_PROXY_PAGE_UNAVAILABLE":
      return diagnosis("Wi-Fi 代理配置", "执行器未能打开所需的 Wi-Fi 设置页面。", wifi);
    case "IOS_PROXY_NETWORK_CHANGED":
    case "IOS_WIFI_NETWORK_IDENTITY_UNVERIFIED":
    case "IOS_PROXY_SAVED_NETWORK_UNKNOWN":
      return diagnosis("Wi-Fi 代理配置", "无法确认当前网络与操作目标一致。", wifi);
    case "IOS_PROXY_USER_CONFIGURATION_PRESENT":
      return diagnosis("Wi-Fi 代理配置", "当前网络已有其他代理配置。", "在 Wi-Fi 详情中核对「配置代理」，确认原代理的用途后再决定是否切换。");
    case "IOS_PROXY_SAVE_UNCONFIRMED":
    case "IOS_PROXY_WRITE_UNVERIFIED":
    case "IOS_PROXY_ROLLBACK_FAILED":
      return diagnosis("Wi-Fi 代理配置", "保存后的代理状态未能确认。", "先在 Wi-Fi 详情中核对代理模式、服务器和端口。若仍指向 Vilox，准备设备后在原工作区停止抓包。");
    case "IOS_PROXY_MODE_STATE_UNAVAILABLE":
    case "IOS_PROXY_VALUE_UNVERIFIED":
    case "IOS_PROXY_DRAFT_MISMATCH":
    case "IOS_PROXY_NOT_APPLIED":
    case "IOS_PROXY_STEP_FAILED":
      return diagnosis("Wi-Fi 代理配置", "执行器未能完成代理设置或核对。", "检查 Wi-Fi 详情中的代理模式、服务器和端口，并处理遮挡设置页的系统提示。");
    case "IOS_PROXY_UNREACHABLE":
      return diagnosis("代理连通性", "iPhone 的代理探测未收到 Vilox 的有效响应。", "核对 Wi-Fi 代理的服务器和端口。在 Mac 上用 route -n get <手机 IP> 检查回程接口，确认局域网允许互访。");
    default:
      if (!device) return;
      switch (code) {
        case "DEVICE_NOT_FOUND":
        case "DEVICE_DISCONNECTED":
          return diagnosis("设备连接", "设备清单中找不到这台 iPhone。", device.connection === "usb" ? "解锁手机并检查 USB 连接和信任提示。" : discover);
        case "NATIVE_LAUNCHER_EXITED_BEFORE_HELLO":
          return diagnosis("XCTest 启动", "XCTest 启动进程在执行器握手前已退出。", "检查手机上的开发者提示和 Xcode 启动日志，再准备设备。");
        case "DEVICE_NOT_PREPARED":
        case "NATIVE_BINDING_UNAVAILABLE":
          return diagnosis("执行器会话", "当前没有可用的执行器会话。", prepare);
        case "NATIVE_SESSION_CHANGED":
          return diagnosis("执行器会话", "操作使用的会话与执行器当前会话不一致。", "先核对手机上的操作结果，再刷新设备状态。");
        case "NATIVE_OBSERVATION_TRANSPORT_FAILED":
        case "NATIVE_TRANSPORT_FAILED":
          return diagnosis("执行器通信", "与 iPhone 执行器的通信失败。", "先确认手机上的实际操作结果，再检查调试连接和执行器状态。");
      }
  }
}

export function localizeDeviceReason(value?: string, device?: DiagnosticDevice) {
  const reason = value?.trim();
  if (!reason) return "";
  const detail = iphoneDiagnostic(reason, device);
  if (detail) return `${detail.stage} · ${detail.summary}${detail.action}（${detail.code}）`;
  const harmony = harmonyDiagnostic(reason, device);
  if (harmony) return `${harmony.stage} · ${harmony.summary}${harmony.action}（${harmony.code}）`;
  return deviceReasons[reason] ?? deviceReasons[reason.toUpperCase()] ?? reason;
}

export function deviceErrorMessage(error: unknown, device: DiagnosticDevice | undefined, fallback: string) {
  if (error instanceof StudioError) {
    const localized = localizeDeviceReason(error.code, device);
    if (localized && localized !== error.code) return localized;
  }
  return error instanceof Error ? localizeDeviceReason(error.message, device) || fallback : fallback;
}

// Harmony proxy capture drives the device through its own Settings UI. The
// stage tells the user which surface the executor failed on, the action what
// they can verify by hand on the same WLAN.
function harmonyDiagnostic(reason?: string, device?: DiagnosticDevice) {
  if (device && device.platform !== "harmony") return;
  const code = reason?.trim().split(":", 1)[0].trim();
  if (!code) return;
  const diagnosis = (stage: string, summary: string, action: string) => ({ stage, summary, action, code });
  const settings = "在鸿蒙设备的「设置」中确认能正常打开，并处理遮挡设置页的系统提示。";
  const wlan = "在鸿蒙设备的「设置 → WLAN」中确认已连接网络，再打开该网络的详情。";
  const proxy = "在 WLAN 网络详情中核对「代理」的模式、主机名和端口。";
  const reconnect = "连接原 Wi-Fi 并检查原代理设置。";
  switch (code) {
    case "HARMONY_SETTINGS_LAUNCH_FAILED":
      return diagnosis("系统设置", "未能启动鸿蒙的「设置」应用。", settings);
    case "HARMONY_SETTINGS_NAVIGATION_FAILED":
      return diagnosis("系统设置", "执行器未能在「设置」中进入目标页面。", settings);
    case "HARMONY_SETTINGS_TREE_INVALID":
    case "HARMONY_SETTINGS_TREE_NOT_READY":
      return diagnosis("系统设置", "未能读取「设置」页面的界面结构。", settings);
    case "HARMONY_WLAN_ENTRY_NOT_FOUND":
      return diagnosis("WLAN 页面", "未能在「设置」中找到 WLAN 入口。", wlan);
    case "HARMONY_WLAN_CONNECTED_ROW_NOT_FOUND":
      return diagnosis("WLAN 页面", "未找到已连接的 WLAN 网络行。", wlan);
    case "HARMONY_WLAN_DETAIL_NOT_REACHED":
      return diagnosis("WLAN 页面", "未能进入 WLAN 网络的详情页。", wlan);
    case "HARMONY_WLAN_NETWORK_IDENTITY_UNVERIFIED":
      return diagnosis("WLAN 页面", "无法确认当前网络与操作目标一致。", wlan);
    case "HARMONY_OFFLINE_WARNING_NO_CONFIRM":
    case "HARMONY_OFFLINE_WARNING_PERSISTENT":
      return diagnosis("离线提醒", "设备提示网络不可用，且提醒未能确认或持续存在。", "确认设备所连 Wi-Fi 可用；若设备通过代理上网，请检查 Mac 上的抓包代理仍在运行。");
    case "HARMONY_PROXY_ROW_NOT_FOUND":
    case "HARMONY_PROXY_MODE_NOT_FOUND":
    case "HARMONY_PROXY_MODE_UNVERIFIED":
      return diagnosis("WLAN 代理配置", "未能找到或确认代理的模式。", proxy);
    case "HARMONY_PROXY_INPUTS_NOT_FOUND":
      return diagnosis("WLAN 代理配置", "未能找到代理的主机名和端口输入框。", proxy);
    case "HARMONY_PROXY_SAVE_NOT_FOUND":
    case "HARMONY_PROXY_SAVE_NOT_DISPATCHED":
    case "HARMONY_PROXY_SAVE_UNCONFIRMED":
      return diagnosis("WLAN 代理配置", "无法确认代理设置已保存。", proxy);
    case "HARMONY_PROXY_VALUE_INVALID":
    case "HARMONY_PROXY_VALUE_MISMATCH":
    case "HARMONY_PROXY_VALUE_UNVERIFIED":
    case "HARMONY_PROXY_SAVED_VALUE_MISMATCH":
      return diagnosis("WLAN 代理配置", "代理的主机名或端口未能写入或核对一致。", proxy);
    case "HARMONY_PROXY_NETWORK_UNVERIFIED":
      return diagnosis("恢复代理", "未能核实当前网络，代理状态无法确认。", reconnect);
    case "HARMONY_PROXY_RESTORE_NETWORK_CHANGED":
      return diagnosis("恢复代理", "原 WLAN 已断开，无法读取并恢复其代理。", reconnect);
    case "HARMONY_PROXY_RESTORE_VALUE_CHANGED":
      return diagnosis("恢复代理", "恢复原代理时读到的值与预期不一致。", reconnect);
    case "HARMONY_PROXY_RESTORE_NOT_APPLIED":
    case "HARMONY_PROXY_RESTORE_FAILED":
      return diagnosis("恢复代理", "未能撤销设备上的代理设置。", reconnect);
    case "HARMONY_PROXY_RESTORE_PENDING":
      return diagnosis("恢复代理", "设备上仍配置着上一次抓包的代理。", reconnect);
  }
}
