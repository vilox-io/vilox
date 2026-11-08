import { StudioError } from "../bridge";
import type { Page, SettingsTab } from "../navigation";

export function taskErrorMessage(error: unknown) {
  return error instanceof StudioError ? `${error.code}: ${error.message}`
    : error instanceof Error ? error.message : "操作结果未确认，请核对原请求。";
}

// Callers retain the original error. Only a structured code or their existing
// leading-code format selects an entry; diagnostic prose does not grant scope.
export function TaskErrorActions({ error, code, onNavigate }: { error: string; code?: string; onNavigate?: () => void }) {
  const selected = code ?? /^([A-Z][A-Z0-9_]{1,79})(?=[:：\s]|$)/.exec(error)?.[1];
  let page: Page, label: string, explanation: string;
  let settingsTab: SettingsTab | undefined;
  if (["MODEL_CAPABILITY_NOT_CONFIGURED", "MODEL_CAPABILITY_BINDING_INVALID"].includes(selected ?? "")) {
    page = "settings"; settingsTab = "models"; label = "配置模型连接与用途";
    explanation = "当前所需模型用途尚未配置或绑定无效。请在设置中选择“模型”，核对生成、决策或视觉用途；固定用例无需模型。";
  } else if (["MODEL_REQUEST_FAILED", "MODEL_PROVIDER_REJECTED", "MODEL_ENDPOINT_INVALID"].includes(selected ?? "")) {
    page = "settings"; settingsTab = "models"; label = "查看模型连接设置";
    explanation = "模型请求失败或被服务拒绝。请核对模型端点、凭据和服务可用性；保存配置不代表服务已可用。";
  } else if (["MODEL_GATEWAY_UNAVAILABLE", "VERIFICATION_PLANNER_UNAVAILABLE"].includes(selected ?? "")) {
    page = "settings"; settingsTab = "engine"; label = "检查引擎与模型设置";
    explanation = "当前引擎未提供所需模型服务，请核对本机组件及模型设置；此状态不代表目标已经执行。";
  } else if (["PLUGIN_NOT_INSTALLED", "PLUGIN_DISABLED", "PLUGIN_PACKAGE_UNAVAILABLE", "PLUGIN_VERSION_CHANGED"].includes(selected ?? "")) {
    page = "plugins"; label = "检查所需扩展";
    explanation = "本次操作引用的扩展未安装、未启用或不可用，请核对对应能力包。普通 App 测试不要求业务扩展。";
  } else if (selected === "FORBIDDEN") {
    page = "settings"; settingsTab = "permissions"; label = "查看项目权限与存储设置";
    explanation = "当前操作未获授权。请核对当前项目与实际调用入口的权限，不会自动扩大范围或重发请求。";
  } else if (["NATIVE_APP_SCOPE_PREPARATION_REQUIRED", "CURRENT_PREPARATION_REQUIRED"].includes(selected ?? "")) {
    page = "devices"; label = "核对设备与 App 准备";
    explanation = "当前设备或 App 范围尚未准备，请在设备页查看原准备状态与授权要求。";
  } else if (["NETWORK_CAPTURE_SCOPE_APPROVAL_REQUIRED", "NETWORK_CAPTURE_PREPARATION_REQUIRED"].includes(selected ?? "")) {
    page = "network"; label = "核对网络会话授权";
    explanation = "所选网络会话尚未完成所需准备或范围批准，请核对原会话；不会自动授权。";
  } else if (selected === "STUDIO_UNREACHABLE") {
    page = "settings"; settingsTab = "engine"; label = "检查执行引擎连接";
    explanation = "响应尚未确认。请保留原请求定位符，连接恢复后使用原任务的读回入口；不要再次提交相同操作。";
  } else return selected === "MODEL_CALLS_FORBIDDEN"
    ? <p className="muted">该执行流程明确禁止调用模型；修改模型连接不会解除此限制，请按原任务约束使用固定检查。</p>
    : null;
  return <p className="muted">{explanation} <a href={"#/" + page + (settingsTab ? "?tab=" + settingsTab : "")} onClick={onNavigate}>{label}</a></p>;
}
