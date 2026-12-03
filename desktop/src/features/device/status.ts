import type { DeviceView } from "../../studio-state";
import type { StatusTone } from "../../ui";

export type ConsoleState = {
  word: "空闲" | "运行中" | "需要准备" | "出错";
  tone: StatusTone;
  detail: string;
};

export function consoleState(device: DeviceView): ConsoleState {
  if (device.state === "running")
    return { word: "运行中", tone: "info", detail: "设备正被任务占用。" };
  if (device.state === "needsPrepare")
    return { word: "需要准备", tone: "warn", detail: "完成系统调试并准备执行器。" };
  if (device.state === "error")
    return { word: "出错", tone: "err", detail: "执行器需要处理，请查看诊断。" };
  return { word: "空闲", tone: "ok", detail: "执行器已连接，可以直接操作。" };
}
