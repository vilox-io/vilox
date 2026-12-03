import type { Device, PreparationSummary } from "../generated/protocol";
import { localizeDeviceReason } from "../device-state";
import { Badge, type BadgeTone } from "../ui";

const phases: Record<string, string> = {
  preparing: "正在准备",
  completed: "准备完成",
  closing: "正在清理",
  resources_closed: "资源已关闭",
  needs_attention: "需要处理",
  interrupted: "准备中断",
  superseded: "已被替代",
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
};

function phaseTone(state: PreparationSummary["state"]): BadgeTone {
  if (state === "completed") return "ok";
  if (state === "preparing" || state === "closing") return "info";
  if (state === "resources_closed" || state === "superseded") return "muted";
  return "err";
}

function stepTone(state: string): string {
  return state === "completed" ? "is-complete" : state === "failed" ? "is-failed" : state === "dispatching" ? "is-running" : "";
}

export function preparationStepLabel(device: Device, kind: string) {
  return device.platform === "ios" && kind === "launch"
    ? "启动 iOS 执行器"
    : steps[kind] ?? "设备准备步骤";
}

export function currentPreparationStep(preparation?: PreparationSummary) {
  if (!preparation) return undefined;
  const dispatching = preparation.steps.find(step => step.state === "dispatching");
  if (dispatching) return dispatching;
  for (let index = preparation.steps.length - 1; index >= 0; index--) {
    if (preparation.steps[index].state === "completed") return preparation.steps[index];
  }
  return undefined;
}

export function preparationFailure(preparation?: PreparationSummary) {
  const failed = preparation?.steps.find(step => step.state === "failed" && step.errorCode);
  if (failed?.errorCode) return localizeDeviceReason(failed.errorCode);
  if (preparation?.state === "interrupted") return "准备已中断，请重新准备";
  if (preparation?.state === "needs_attention") return "准备需要处理，请查看诊断";
  return "";
}

// Device state and setup progress come from the same Studio snapshot/asOf.
export function DevicePreparation({
  device,
  preparation,
}: {
  device: Device;
  preparation?: PreparationSummary;
}) {
  if (!preparation)
    return (
      <p className="devices-note">
        {device.preparationId
          ? "当前项目无法读取这次准备记录。"
          : "尚未准备执行器。"}
      </p>
    );
  return (
    <section className="devices-preparation" aria-label="执行器准备进度">
      <div className="devices-section-head">
        <div>
          <h3>执行器准备</h3>
          <p>步骤来自当前快照，失败项保留供排查。</p>
        </div>
        <Badge tone={phaseTone(preparation.state)}>{phases[preparation.state] ?? "准备失败"}</Badge>
      </div>
      <ol className="devices-step-list">
        {preparation.steps.map(step => (
          <li key={step.stepId} className={stepTone(step.state)}>
            <span className="devices-step-dot" aria-hidden="true" />
            <span>{preparationStepLabel(device, step.kind)}</span>
            <span className="devices-step-state">{outcomes[step.state] ?? "已失败"}{step.errorCode ? ` · ${localizeDeviceReason(step.errorCode)}` : ""}</span>
          </li>
        ))}
      </ol>
    </section>
  );
}
