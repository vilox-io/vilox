import { StudioError } from "../../bridge";
import { iphoneDiagnostic } from "../../device-state";

export type PrepareAction =
  | "retry"
  | "refresh"
  | "wireless"
  | "harmony-signing";

export interface PrepareDiagnostic {
  platform: string;
  code: string;
  stage: string;
  summary: string;
  next: string;
  actions: PrepareAction[];
}

interface DiagnosticDevice {
  platform?: string;
  kind?: string;
  connection?: string;
}

function errorCode(error: unknown) {
  if (error instanceof StudioError) return error.code.trim().split(":", 1)[0];
  const message =
    error instanceof Error
      ? error.message
      : typeof error === "string"
        ? error
        : "";
  return message.trim().match(/^([A-Z][A-Z0-9_]+)(?::|$)/)?.[1] ?? "";
}

function errorMessage(error: unknown) {
  if (error instanceof Error) return error.message;
  return typeof error === "string" ? error : "";
}

function diagnostic(
  device: DiagnosticDevice | undefined,
  code: string,
  stage: string,
  summary: string,
  next: string,
  actions: PrepareAction[],
): PrepareDiagnostic {
  return {
    platform: device?.platform ?? "",
    code,
    stage,
    summary,
    next,
    actions,
  };
}

function androidDiagnostic(
  code: string,
  message: string,
): Omit<PrepareDiagnostic, "platform" | "code"> {
  const transport = message.toLowerCase();
  if (code === "ANDROID_INSTALL_AUTHORIZATION_REQUIRED") {
    return {
      stage: "安装授权",
      summary: "设备厂商要求先在手机上确认安装执行器。",
      next: "解锁设备并完成厂商安装确认。vivo/OriginOS 可能还要求验证 vivo 账号，处理后重试准备。",
      actions: ["retry"],
    };
  }
  if (
    transport.includes("unauthorized") ||
    code === "ANDROID_TARGET_UNAUTHORIZED"
  ) {
    return {
      stage: "调试授权",
      summary: "ADB 还没有获得这台设备的调试授权。",
      next: "重新连接 USB 数据线，在设备上允许此电脑调试并确认信任提示，然后刷新设备或重试准备。",
      actions: ["refresh", "retry", "wireless"],
    };
  }
  if (
    code === "ANDROID_PREPARATION_USER_BINDING_REQUIRED" ||
    code === "ANDROID_LIFECYCLE_HARDWARE_BINDING_REQUIRED"
  ) {
    return {
      stage: "Android 会话",
      summary: "执行器没有绑定到可验证的 Android 用户或当前硬件连接。",
      next: "重新刷新设备以绑定当前 ADB 连接，恢复后重试准备。设备切换用户或重新连接后不要复用旧会话。",
      actions: ["refresh", "retry"],
    };
  }
  if (
    code === "ANDROID_EXECUTOR_APK_REQUIRED" ||
    code.includes("EXECUTOR_APK") ||
    code === "PREPARATION_ARTIFACT_BUDGET" ||
    code === "APP_ARTIFACT_TYPE_OR_BUDGET"
  ) {
    return {
      stage: "执行器安装包",
      summary: "当前 Vilox 运行时没有可用于这台设备的 Android 执行器安装包。",
      next: "确认安装的是完整 Vilox 发布包，并检查执行器 APK 的大小、签名和版本后刷新设备。",
      actions: ["refresh", "retry"],
    };
  }
  if (
    code.startsWith("ANDROID_SIGNING_") ||
    code === "DEVICE_SIGNING_CONFIG_INVALID"
  ) {
    return {
      stage: "执行器签名",
      summary: "Android 执行器签名材料无效，或已安装执行器与当前签名不一致。",
      next: "检查本机设备签名配置中的 keystore、别名和证书信息。签名变化后按升级安装流程重新准备。",
      actions: ["refresh", "retry"],
    };
  }
  if (code === "ANDROID_EXECUTOR_NEWER") {
    return {
      stage: "执行器版本",
      summary: "设备上已安装的 Android 执行器比当前 Vilox 运行时携带的版本更新。",
      next: "更新本机 Vilox 到新版后重新准备。真机不要在多个不同版本的 Vilox 之间混用。",
      actions: ["refresh", "retry"],
    };
  }
  if (
    code === "ANDROID_AVD_INSTANCE_PATH_UNAVAILABLE" ||
    code === "ANDROID_RUNTIME_KIND_UNAVAILABLE" ||
    code === "ANDROID_EXPLICIT_DEBUG_TARGET_REQUIRED"
  ) {
    return {
      stage: "模拟器实例",
      summary: "无法确认所选 Android 模拟器的实例或运行类型。",
      next: "只保留一个正在运行的模拟器实例，确认 Android SDK/emulator 可被当前进程读取，然后刷新设备。",
      actions: ["refresh", "retry"],
    };
  }
  if (
    code.startsWith("ANDROID_ADB_") ||
    code.startsWith("ANDROID_DEBUG_") ||
    code === "DEVICE_DISCONNECTED" ||
    code === "DEVICE_NOT_FOUND"
  ) {
    return {
      stage: "ADB 连接",
      summary: "无法通过 ADB 建立稳定的调试连接。",
      next: "检查数据线、USB 调试和授权状态。无线设备可重新连接，处理后刷新设备并重试准备。",
      actions: ["refresh", "retry", "wireless"],
    };
  }
  if (code === "ANDROID_HOME_REQUIRED" || code === "ANDROID_AAPT_MISSING") {
    return {
      stage: "Android SDK",
      summary: "Engine 找不到可用的 Android SDK 工具。",
      next: "在启动 Engine 的环境中配置 ANDROID_HOME 或 ANDROID_SDK_ROOT，并确认 build-tools 与 platform-tools 完整。",
      actions: ["refresh"],
    };
  }
  return {
    stage: "设备准备",
    summary: "Android 调试连接或执行器准备未完成。",
    next: "先确认设备已授权、执行器安装包完整，再刷新设备后重试准备。",
    actions: ["refresh", "retry"],
  };
}

function iosDiagnostic(
  code: string,
  device: DiagnosticDevice | undefined,
): Omit<PrepareDiagnostic, "platform" | "code"> | undefined {
  const known = iphoneDiagnostic(code, device);
  if (known) {
    const wireless = [
      "IOS_WIRELESS_NOT_CONNECTED",
      "IOS_WIRELESS_PAIRING_REQUIRED",
      "IOS_WIRELESS_DISCOVERY_INVALID",
      "IOS_DISCOVERED_COREDEVICE_TARGET_REQUIRED",
      "IOS_EXPLICIT_COREDEVICE_TARGET_REQUIRED",
      "IOS_USBMUX_DEVICE_NOT_ATTACHED",
      "IOS_USBMUX_ADDRESS_INVALID",
    ].includes(code);
    return {
      stage: known.stage,
      summary: known.summary,
      next: known.action,
      actions: wireless
        ? ["wireless", "refresh", "retry"]
        : ["refresh", "retry"],
    };
  }
  if (code.includes("PAIRING") || code.startsWith("IOS_USBMUX_")) {
    return {
      stage: "设备配对",
      summary: "Apple 调试通道未能确认这台 iPhone 的配对身份。",
      next: "用数据线连接 Mac，在 iPhone 上确认信任并完成 Xcode 配对，或重新建立无线连接。",
      actions: ["wireless", "refresh", "retry"],
    };
  }
  if (
    code === "IOS_RUNNER_CERTIFICATE_NOT_TRUSTED" ||
    code.includes("AUTOMATION_MODE") ||
    code.includes("DEVELOPER_MODE")
  ) {
    return {
      stage: "开发者授权",
      summary: "iPhone 尚未允许执行器启动 UI 自动化。",
      next: "在「设置 → 通用 → VPN 与设备管理」信任开发者，并在「设置 → 开发者」确认 UI 自动化开关后重试。",
      actions: ["retry"],
    };
  }
  if (
    code.startsWith("IOS_SIGNING_") ||
    code.startsWith("IOS_SIGNED_PRODUCT") ||
    code === "IOS_PRODUCT_PATH_UNRESOLVED" ||
    code === "IOS_PRODUCT_PLAN_REQUIRED"
  ) {
    return {
      stage: "用户签名与执行器",
      summary: "iOS 执行器无法用当前用户证书、Bundle ID 或描述文件完成签名。",
      next: "更新本机设备签名配置中的执行器证书与描述文件，确认描述文件覆盖这台 iPhone 和对应 Bundle ID，然后刷新设备。",
      actions: ["refresh", "retry"],
    };
  }
  if (code === "IOS_INSTALL_INSUFFICIENT_STORAGE") {
    return {
      stage: "执行器安装",
      summary: "iPhone 没有足够空间安装执行器。",
      next: "释放设备存储空间后重试准备。",
      actions: ["retry"],
    };
  }
  if (
    code.startsWith("IOS_SIMULATOR_") ||
    code === "IOS_SIMULATOR_REQUIRED" ||
    code === "IOS_SIMULATOR_TARGET_IDENTITY_REQUIRED"
  ) {
    return {
      stage: "iOS 模拟器",
      summary: "无法确认所选 iOS 模拟器的实例或运行状态。",
      next: "在 Xcode 中启动目标模拟器，确认 simctl 能列出该实例，然后刷新设备并重试。",
      actions: ["refresh", "retry"],
    };
  }
  if (
    code.startsWith("IOS_") ||
    code === "DEVICE_DISCONNECTED" ||
    code === "DEVICE_NOT_FOUND"
  ) {
    return {
      stage: "iOS 调试连接",
      summary: "iOS 设备发现、调试通道或执行器启动未完成。",
      next: "确认设备解锁、开发者模式和信任状态，无线设备检查与 Mac 的网络发现，然后刷新设备后重试。",
      actions: ["refresh", "retry", "wireless"],
    };
  }
  return undefined;
}

export function shouldOpenHarmonySigning(code: string) {
  return /^HARMONY_SIGNING_(CONFIG_|KEYSTORE_|CERT_|PROFILE_|MATERIAL_|ALGORITHM_|KEY_|PASSWORD_|FAILED)/.test(
    code,
  );
}

function harmonyDiagnostic(
  code: string,
): Omit<PrepareDiagnostic, "platform" | "code"> {
  if (shouldOpenHarmonySigning(code)) {
    return {
      stage: "HAP 签名",
      summary: "DevEco 调试签名配置尚未满足这台设备或 Vilox 执行器的要求。",
      next: "打开「导入鸿蒙调试签名」，导入 DevEco 同一次生成的 p12、cer、p7b 与 material，再重试准备。",
      actions: ["harmony-signing", "retry"],
    };
  }
  if (
    code === "HARMONY_TARGET_UNAUTHORIZED" ||
    code === "HARMONY_WIRELESS_AUTHORIZATION_REQUIRED"
  ) {
    return {
      stage: "HDC 调试授权",
      summary: "HarmonyOS 设备还没有允许当前电脑调试。",
      next: "在设备开发者选项中开启 HDC 调试，并确认授权此电脑；无线设备重新建立连接后再试。",
      actions: ["refresh", "retry", "wireless"],
    };
  }
  if (code === "HARMONY_HDC_UNAVAILABLE") {
    return {
      stage: "HDC 工具",
      summary: "Engine 找不到可用的 OpenHarmony HDC 工具。",
      next: "安装 DevEco Studio/Command Line Tools，并确认启动 Engine 的环境中 HDC_HOME 或 PATH 能解析 hdc。",
      actions: ["refresh"],
    };
  }
  if (code === "HARMONY_SIGNING_TOOL_UNAVAILABLE") {
    return {
      stage: "签名工具",
      summary: "鸿蒙 SDK 中缺少 HAP 签名工具。",
      next: "确认 DevEco SDK 的 toolchains 与 signing 工具完整，然后刷新设备并重试。",
      actions: ["refresh", "retry"],
    };
  }
  if (code === "HARMONY_SIGNING_JAVA_UNAVAILABLE") {
    return {
      stage: "Java 运行时",
      summary: "Engine 找不到 HAP 签名所需的 Java。",
      next: "安装 DevEco 使用的 JDK，并让启动 Engine 的环境能够解析 java 后重试。",
      actions: ["retry"],
    };
  }
  if (code === "HARMONY_SIGNING_PHYSICAL_DEVICE_REQUIRED") {
    return {
      stage: "签名目标",
      summary: "DevEco 调试签名只能应用到当前连接的真机。",
      next: "连接并授权目标 HarmonyOS 真机，选择该设备后重新准备。",
      actions: ["refresh", "retry"],
    };
  }
  if (
    code.startsWith("HARMONY_SIMULATOR_") ||
    code === "HARMONY_TARGET_KIND_UNKNOWN"
  ) {
    return {
      stage: "HarmonyOS 模拟器",
      summary: "无法确认所选鸿蒙模拟器的实例、进程或端口。",
      next: "在 DevEco Studio 中启动目标模拟器，只保留目标实例，然后刷新设备并重试准备。",
      actions: ["refresh", "retry"],
    };
  }
  if (
    code.startsWith("HARMONY_UITEST_BRIDGE_") ||
    code === "NATIVE_SDK_CHANNEL_UNAVAILABLE"
  ) {
    return {
      stage: "测试桥",
      summary: "鸿蒙 UI 测试桥缺失、架构不匹配或无法启动。",
      next: "确认 Vilox 发布包包含与当前 Device API/ABI 匹配的 UITest bridge，然后刷新设备重试。",
      actions: ["refresh", "retry"],
    };
  }
  if (
    code === "HARMONY_EXECUTOR_HAP_PAIR_INVALID" ||
    code === "HARMONY_SIGNING_HAP_INVALID" ||
    code === "HARMONY_TEST_HAP_REQUIRED" ||
    code === "HARMONY_HAP_INSTALL_VERSION_MISMATCH" ||
    code === "HARMONY_HAP_INSTALL_MODULE_MISSING"
  ) {
    return {
      stage: "执行器 HAP",
      summary: "entry 与 entry_test HAP 不完整、版本不一致或安装结果无法读回。",
      next: "确认安装的是完整 Vilox 发布包，HAP 成对发布且 module versionCode 一致，然后刷新设备重试。",
      actions: ["refresh", "retry"],
    };
  }
  if (code === "HARMONY_EXECUTOR_NEWER") {
    return {
      stage: "执行器版本",
      summary: "设备上已安装的鸿蒙执行器比当前 Vilox 运行时携带的版本更新。",
      next: "更新本机 Vilox 到新版后重新准备。真机不要在多个不同版本的 Vilox 之间混用。",
      actions: ["refresh", "retry"],
    };
  }
  if (code === "HARMONY_SETTINGS_LAUNCH_FAILED") {
    return {
      stage: "系统设置",
      summary: "未能启动鸿蒙的「设置」应用。",
      next: "在鸿蒙设备上确认「设置」能正常打开，并处理遮挡设置页的系统提示，然后重试准备。",
      actions: ["retry"],
    };
  }
  if (code === "HARMONY_PROXY_INPUTS_NOT_FOUND") {
    return {
      stage: "WLAN 代理配置",
      summary: "未能在 WLAN 详情中找到代理的主机名和端口输入框。",
      next: "在「设置 → WLAN → 已连接网络 → 代理」确认输入框可见；首次使用的设备先在任一输入框唤起键盘、完成布局选择并切回基本模式（Celia Keyboard 可选「Use Basic mode」）后重试。",
      actions: ["retry"],
    };
  }
  if (code === "HARMONY_PROXY_NETWORK_UNVERIFIED") {
    return {
      stage: "WLAN 网络",
      summary: "无法确认设备当前连接的 WLAN 网络，代理状态不可核实。",
      next: "模拟器确认 WLAN 已连接 VirtWifi，真机连接原 Wi-Fi，恢复后重试准备并检查原代理设置。",
      actions: ["refresh", "retry"],
    };
  }
  if (
    code.startsWith("HARMONY_HDC_") ||
    code.startsWith("HARMONY_WIRELESS_") ||
    code === "HARMONY_TARGET_NOT_CONNECTED" ||
    code === "HARMONY_IDENTITY_INVALID" ||
    code === "HARMONY_DEBUG_IDENTITY_INVALID" ||
    code === "HARMONY_EXPLICIT_DEBUG_TARGET_REQUIRED" ||
    code === "DEVICE_DISCONNECTED" ||
    code === "DEVICE_NOT_FOUND"
  ) {
    return {
      stage: "HDC 连接",
      summary: "无法通过 HDC 确认稳定的鸿蒙调试连接。",
      next: "检查 USB/无线调试与授权状态，确认 hdc list targets 能看到这台设备，然后刷新设备重试。",
      actions: ["wireless", "refresh", "retry"],
    };
  }
  return {
    stage: "设备准备",
    summary: "HarmonyOS 调试连接、签名或执行器安装未完成。",
    next: "依次检查 HDC 授权、DevEco 签名材料和执行器 HAP，再刷新设备后重试。",
    actions: ["refresh", "retry"],
  };
}

export function diagnosePrepare(
  error: unknown,
  device?: DiagnosticDevice,
): PrepareDiagnostic {
  const code = errorCode(error);
  const message = errorMessage(error);
  let detail: Omit<PrepareDiagnostic, "platform" | "code">;
  if (device?.platform === "android") {
    detail = androidDiagnostic(code, message);
  } else if (device?.platform === "ios") {
    detail = iosDiagnostic(code, device) ?? {
      stage: "iOS 调试连接",
      summary: "iOS 设备准备没有完成。",
      next: "确认设备解锁、开发者模式和信任状态，再刷新设备并重试。",
      actions: ["refresh", "retry", "wireless"],
    };
  } else if (device?.platform === "harmony") {
    detail = harmonyDiagnostic(code);
  } else {
    detail = {
      stage: "设备准备",
      summary: "设备准备没有完成。",
      next: "检查设备连接和调试授权，然后刷新设备并重试。",
      actions: ["refresh", "retry"],
    };
  }
  return diagnostic(
    device,
    code,
    detail.stage,
    detail.summary,
    detail.next,
    detail.actions,
  );
}
