import { StudioError } from "../bridge";
import type { Page, SettingsTab } from "../navigation";

export function taskErrorMessage(error: unknown) {
  return error instanceof StudioError ? `${error.code}: ${error.message}`
    : error instanceof Error ? error.message : "操作失败。";
}

// Callers retain the original error. Only a structured code or their existing
// leading-code format selects an entry; diagnostic prose does not grant scope.
export function TaskErrorActions({ error, code, onNavigate }: { error: string; code?: string; onNavigate?: () => void }) {
  const selected = code ?? /^([A-Z][A-Z0-9_]{1,79})(?=[:：\s]|$)/.exec(error)?.[1];
  let page: Page, label: string, explanation: string;
  let settingsTab: SettingsTab | undefined;
  if (["MODEL_CAPABILITY_NOT_CONFIGURED", "MODEL_CAPABILITY_BINDING_INVALID"].includes(selected ?? "")) {
    page = "settings"; settingsTab = "models"; label = "配置模型连接与用途";
    explanation = "所需模型用途尚未配置或绑定无效。";
  } else if (["MODEL_REQUEST_FAILED", "MODEL_PROVIDER_REJECTED", "MODEL_ENDPOINT_INVALID"].includes(selected ?? "")) {
    page = "settings"; settingsTab = "models"; label = "查看模型连接设置";
    explanation = "模型请求失败或被服务拒绝。";
  } else if (["MODEL_GATEWAY_UNAVAILABLE", "VERIFICATION_PLANNER_UNAVAILABLE"].includes(selected ?? "")) {
    page = "settings"; settingsTab = "engine"; label = "检查引擎与模型设置";
    explanation = "引擎没有提供所需的模型服务。";
  } else if (["PLUGIN_NOT_INSTALLED", "PLUGIN_DISABLED", "PLUGIN_PACKAGE_UNAVAILABLE", "PLUGIN_VERSION_CHANGED"].includes(selected ?? "")) {
    page = "plugins"; label = "检查所需扩展";
    explanation = "本次操作引用的扩展未安装、未启用或不可用。";
  } else if (selected === "FORBIDDEN") {
    page = "settings"; settingsTab = "permissions"; label = "查看项目权限与存储设置";
    explanation = "当前操作未获授权。";
  } else if (["NATIVE_APP_SCOPE_PREPARATION_REQUIRED", "CURRENT_PREPARATION_REQUIRED"].includes(selected ?? "")) {
    page = "devices"; label = "核对设备与 App 准备";
    explanation = "当前设备或 App 范围尚未准备。";
  } else if (["NETWORK_CAPTURE_SCOPE_APPROVAL_REQUIRED", "NETWORK_CAPTURE_PREPARATION_REQUIRED"].includes(selected ?? "")) {
    page = "network"; label = "核对抓包授权";
    explanation = "所选抓包尚未准备或授权。";
  } else if (selected === "STUDIO_UNREACHABLE") {
    page = "settings"; settingsTab = "engine"; label = "检查执行引擎连接";
    explanation = "执行引擎连接中断。";
  } else return selected === "MODEL_CALLS_FORBIDDEN"
    ? <p className="run-muted">此流程禁止调用模型。</p>
    : null;
  return <p className="run-muted">{explanation} <a href={"#/" + page + (settingsTab ? "?tab=" + settingsTab : "")} onClick={onNavigate}>{label}</a></p>;
}
