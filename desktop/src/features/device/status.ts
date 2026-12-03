import type { Device, PreparationSummary } from "../../generated/protocol";
import type { StatusTone } from "../../ui";

export type ConsoleState = {
  word: "空闲" | "运行中" | "需要准备" | "出错";
  tone: StatusTone;
  detail: string;
};

export function consoleState(device: Device, preparation?: PreparationSummary): ConsoleState {
  if ((preparation && ["needs_attention", "interrupted"].includes(preparation.state)) ||
      device.control?.status === "needs_attention")
    return { word: "出错", tone: "err", detail: "执行器需要处理，请查看诊断。" };
  if (device.control?.status !== "connected" || device.readiness.program?.status !== "ready")
    return { word: "需要准备", tone: "warn", detail: "完成系统调试并准备执行器。" };
  if (device.holdId || device.activeInputId)
    return { word: "运行中", tone: "info", detail: "设备正在被任务或控制占用。" };
  for (const operation of ["observe", "tap", "type", "key", "swipe", "gesture"]) {
    if (device.capabilities[operation]?.status !== "available")
      return { word: "需要准备", tone: "warn", detail: "部分原生操作不可用，请重新准备执行器。" };
  }
  return { word: "空闲", tone: "ok", detail: "执行器已连接，可以直接操作。" };
}

export function deviceErrorReason(device: Device, preparation?: PreparationSummary) {
  const failed = preparation?.steps.find(step => step.state === "failed" && step.errorCode);
  if (failed?.errorCode) return failed.errorCode;
  if (preparation?.state === "interrupted") return "PREPARATION_INTERRUPTED";
  if (preparation?.state === "needs_attention") return "PREPARATION_NEEDS_ATTENTION";
  if (device.control?.status === "needs_attention") return device.control.basis || "CONTROL_NEEDS_ATTENTION";
  return "";
}
