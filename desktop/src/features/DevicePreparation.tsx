import { call } from "../bridge";
import type { Device, PreparationSummary } from "../generated/protocol";
import type { Perform } from "../types";
import { Badge } from "../components/ui";
import { ExecutorReplacement } from "./ExecutorReplacement";

const phases: Record<string, string> = {
  preparing: "正在接入",
  needs_attention: "接入未完成",
  interrupted: "已中断",
  completed: "接入已完成",
  closing: "正在清理",
  resources_closed: "资源已关闭",
  superseded: "已替换",
};
const steps: Record<string, string> = {
  snapshot: "冻结选定的设备程序",
  snapshot_test: "冻结对应的测试 HAP",
  install_test: "安装对应的测试 HAP",
  configure: "配置设备调试连接",
  install: "安装设备程序",
  install_create: "登记设备安装会话",
  install_write: "写入已冻结的设备程序",
  install_commit: "提交并核对安装结果",
  bootstrap: "提交设备配置",
  forward: "建立调试连接",
  launch: "启动设备程序",
  native_connect: "核对原生通道",
  native_fence: "确认设备已停止旧操作",
  wireless_pair: "配对无线调试",
  wireless_port: "分配连接",
  wireless_connect: "连接无线调试",
  wireless_forward: "建立无线通道",
  wireless_native: "核对无线设备身份",
};
const outcomes: Record<string, string> = {
  planned: "等待",
  dispatching: "执行中",
  completed: "已完成",
  failed: "已失败",
  unknown: "结果未确认",
};

// Device state and setup progress come from the same Studio snapshot/asOf.
export function DevicePreparation({
  device,
  preparation,
  workspace,
  online,
  perform,
}: {
  device: Device;
  preparation?: PreparationSummary;
  workspace: string;
  online: boolean;
  perform: Perform;
}) {
  if (!preparation)
    return (
      <p className="muted">
        {device.preparationId
          ? "此项目无法读取当前接入记录，请切换到接入设备的项目处理。"
          : "尚无接入记录。"}
      </p>
    );
  return (
    <section aria-label="设备接入进度">
      <strong>本次接入</strong>{" "}
      <Badge state={preparation.state === "completed" ? "pass" : preparation.state === "preparing" ? "running" : "undetermined"}>
        {phases[preparation.state]}
      </Badge>
      <ol>
        {preparation.steps.map((step) => (
          <li key={step.stepId}>
            {device.platform === "ios" && step.kind === "launch" ? "启动 iOS 执行连接" : steps[step.kind] ?? "设备接入步骤"} · {outcomes[step.state]}
          </li>
        ))}
      </ol>
      {preparation.state !== "resources_closed" && (
        <button
          disabled={!online || !!device.holdId || !!device.activeInputId}
          onClick={() => void perform(
            () => call("device.closePreparationResources", workspace, { preparationId: preparation.preparationId }),
            "执行连接已关闭，历史操作记录已保留。",
          )}
        >
          断开执行连接
        </button>
      )}
      {preparation.state !== "completed" && preparation.state !== "resources_closed" && (
        <p className="muted">未确认的步骤不会自动重试。先关闭本次接入的资源，再重新准备设备。</p>
      )}
      {preparation.state === "completed" && (
        <p className="muted">执行器已连接。完成原生验证并核对项目 App 范围与权限后，再判断本次界面任务是否可以开始。</p>
      )}
      <ExecutorReplacement workspace={workspace} device={device} online={online} />
    </section>
  );
}
