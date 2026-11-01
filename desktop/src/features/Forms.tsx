import { deviceLabel } from "../device-state";
import { useEffect, useState } from "react";
import { call } from "../bridge";
import { APP_PLATFORMS, workspaceApps } from "../workspace-apps";
import { PathPicker } from "../native-picker";
import type { Perform, Draft, Session } from "../types";
import type {
  Device,
  Workspace,
  Run,
  Hold,
  Observation,
  UINode,
  Attempt,
  CaseVersion,
  Flow,
  EvidenceItem,
  MethodParams,
} from "../generated/protocol";
import {
  Badge,
  Empty,
  Modal,
  DeviceChoices,
  date,
  json,
  names,
} from "../components/ui";
export function WorkspaceForm({
  submit,
}: {
  submit: (v: MethodParams<"workspace.create">) => Promise<void>;
}) {
  const [root, setRoot] = useState("");
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        const f = new FormData(e.currentTarget);
        void submit({
          name: String(f.get("name") ?? ""),
          root: String(f.get("root") ?? ""),
          apps: workspaceApps(f),
          backendOrigins: [],
        });
      }}
    >
      <label>
        工作区名称
        <input name="name" required placeholder="例如：商城三端回归" />
      </label>
      <label>
        作者项目目录
        <input name="root" required placeholder="Engine 所在电脑项目的绝对路径" value={root} onChange={(event) => setRoot(event.target.value)} />
      </label>
      <PathPicker mode="workspace" scope="new-workspace" enabled onPick={(paths) => setRoot(paths[0])}>选择项目目录</PathPicker>
      <p className="muted">这是 Engine 所在电脑已有的项目目录；填写路径不会上传或复制文件。</p>
      <div className="form-grid">
        {APP_PLATFORMS.map((p) => (
          <label key={p}>
            {p === "android"
              ? "Android 包名"
              : p === "ios"
                ? "iOS Bundle ID"
                : "Harmony Bundle Name"}
            <input name={p} />
          </label>
        ))}
      </div>
      <button className="primary">创建工作区</button>
    </form>
  );
}
export function RunForm({
  devices,
  versions,
  sessions,
  submit,
}: {
  devices: Device[];
  versions: CaseVersion[];
  sessions: Session[];
  submit: (v: MethodParams<"run.start">) => Promise<void>;
}) {
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        const f = new FormData(e.currentTarget);
        const deviceIds = f.getAll("devices").map(String);
        const networkSessions = Object.fromEntries(deviceIds.flatMap((deviceId) => {
          const sessionId = String(f.get(`network:${deviceId}`) ?? "");
          return sessionId ? [[deviceId, sessionId]] : [];
        }));
        if (Object.keys(networkSessions).length && !window.confirm(
          "借用明确选定的手工网络会话；结束后只在相关关键资源闭合时恢复。未选择的会话保持开启。",
        )) return;
        void submit({
          definitionHash: String(f.get("definition") ?? ""),
          deviceIds,
          kind: "regression",
          allowFlaky: f.get("flaky") === "on",
          debug: f.get("debug") === "on",
          networkSessions,
        });
      }}
    >
      <label>
        已冻结版本
        <select name="definition" required>
          {versions.map((v) => (
            <option key={v.caseId + v.version} value={v.definitionHash}>
              {v.title} · v{v.version}
            </option>
          ))}
        </select>
      </label>
      {versions.length === 0 && (
        <p className="muted">先在用例页保存、校验并冻结一个版本。</p>
      )}
      <p className="muted">运行使用已冻结 definition 的项目身份；不会读取当前编辑器的项目输入。Engine 会校验所选设备是否属于该冻结项目。</p>
      <DeviceChoices devices={devices} />
      {devices.map((device) => {
        const available = sessions.filter((session) => session.deviceId === device.deviceId && session.state === "active" && !session.borrowedBy);
        return available.length > 0 && <label key={device.deviceId}>
          {deviceLabel(device)} 的网络会话（仅对勾选的设备生效）
          <select name={`network:${device.deviceId}`} defaultValue="">
            <option value="">不借用手工会话</option>
            {available.map((session) => <option key={session.sessionId} value={session.sessionId}>
              {session.address} · {session.sessionId}
            </option>)}
          </select>
        </label>;
      })}
      <label className="check-label">
        <input name="debug" type="checkbox" />
        在每项 SDK 操作前暂停，使用调试页逐步放行
      </label>
      <label className="check-label">
        <input name="flaky" type="checkbox" />
        允许不稳定结果使用退出码 0（仍标为不稳定）
      </label>
      <button className="primary" disabled={!versions.length}>
        发起回归
      </button>
    </form>
  );
}
