import React, { useEffect, useRef } from "react";
import type { Device } from "../generated/protocol";
import { deviceState, deviceLabel } from "../device-state";
const icons: Record<string, string> = {
  pass: "✓",
  fail: "✕",
  undetermined: "◐",
  incomplete: "○",
  flaky: "◐",
  explored: "◇",
  running: "▶",
  stopping: "■",
  queued: "○",
  finished: "✓",
  ready: "✓",
  unknown: "○",
  unavailable: "✕",
  needs_setup: "◐",
  offline: "○",
};
export const names: Record<string, string> = {
  completed: "已结束",
  cancelled: "已取消",
  author_error: "脚本异常",
  definition_mismatch: "定义不一致",
  prepare_failed: "准备失败",
  pass: "通过",
  fail: "未通过",
  undetermined: "未决",
  incomplete: "未完成",
  flaky: "通过（不稳定）",
  explored: "探索完成",
  running: "执行中",
  stopping: "停止中",
  queued: "排队",
  finished: "已结束",
  ready: "就绪",
  unknown: "未检查",
  unavailable: "不可用",
  needs_setup: "需要设置",
  offline: "离线",
  active: "活动",
  paused: "暂停",
  ended: "已结束",
  not_run: "未运行",
  unverified: "未验证",
};
export function Badge({
  state,
  children,
}: {
  state: string;
  children?: React.ReactNode;
}) {
  return (
    <span className={"badge " + state}>
      {icons[state] ?? "○"} {children ?? names[state] ?? state}
    </span>
  );
}
export function Empty({
  title,
  detail,
  children,
}: {
  title: string;
  detail: string;
  children?: React.ReactNode;
}) {
  return (
    <div className="empty">
      <div className="empty-mark">◇</div>
      <h2>{title}</h2>
      <p>{detail}</p>
      {children}
    </div>
  );
}
export function date(s?: string) {
  return s ? new Date(s).toLocaleString("zh-CN", { hour12: false }) : "—";
}
export function json(value: unknown) {
  return JSON.stringify(value, null, 2);
}
export function Modal({
  title,
  close,
  children,
}: {
  title: string;
  close: () => void;
  children: React.ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const prior = document.activeElement as HTMLElement | null;
    ref.current?.focus();
    return () => prior?.focus();
  }, []);
  return (
    <div className="modal-shade" onClick={close}>
      <div
        className="modal"
        role="dialog"
        aria-modal="true"
        aria-label={title}
        ref={ref}
        tabIndex={-1}
        onClick={(e) => e.stopPropagation()}
        onKeyDown={(e) => {
          if (e.key === "Tab") {
            const els = ref.current?.querySelectorAll<HTMLElement>(
              'button:not(:disabled),input,textarea,select,[tabindex="0"]',
            );
            if (!els?.length) return;
            const first = els[0],
              last = els[els.length - 1];
            if (e.shiftKey && document.activeElement === first) {
              e.preventDefault();
              last.focus();
            } else if (!e.shiftKey && document.activeElement === last) {
              e.preventDefault();
              first.focus();
            }
          }
        }}
      >
        <div className="modal-title">
          <h2>{title}</h2>
          <button aria-label="关闭对话框" onClick={close}>
            ×
          </button>
        </div>
        {children}
      </div>
    </div>
  );
}
export function DeviceChoices({ devices, selected = [], allowUnready = false }: { devices: Device[]; selected?: string[]; allowUnready?: boolean }) {
  return (
    <fieldset>
      <legend>选择设备</legend>
      {devices.map((d) => (
        <label className="check-label" key={d.deviceId}>
          <input
            name="devices"
            type="checkbox"
            value={d.deviceId}
            defaultChecked={selected.includes(d.deviceId)}
            disabled={!allowUnready && (d.fenced || !!d.holdId || !!d.activeInputId || d.control?.status !== "connected" || d.readiness.program?.status !== "ready")}
          />
          {deviceLabel(d)} · {d.platform}
          {" · " + deviceState(d).label}
          {(d.holdId || d.activeInputId) && " · 已占用，请先结束当前控制或任务"}
        </label>
      ))}
      {allowUnready && selected.filter(id => !devices.some(device => device.deviceId === id)).map(id => <label className="check-label" key={id}>
        <input name="devices" type="checkbox" value={id} defaultChecked />
        {deviceLabel(undefined, id)} · 原所选设备未出现在当前清单中；保留选择并记录准备结果，或明确取消。
      </label>)}
    </fieldset>
  );
}
