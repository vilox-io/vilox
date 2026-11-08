import { useState } from "react";
import { DeviceChoices } from "../components/ui";
import { deviceLabel } from "../device-state";
import type { CollectedDefinition, Device, NetworkSession } from "../generated/protocol";
import type { Perform } from "../types";
import { TaskNetworkPreparation } from "./NetworkCapture";

// Read App identity only from the prepared definition, including an explicitly
// empty map. Current project suggestions cannot authorize another draft's App.
export function preparedDraftApps(definition: CollectedDefinition): Record<string, string> {
  const snapshot = definition.config?.workspaceSnapshot;
  if (!snapshot || typeof snapshot !== "object" || Array.isArray(snapshot) || !("apps" in snapshot) ||
      !snapshot.apps || typeof snapshot.apps !== "object" || Array.isArray(snapshot.apps) ||
      Object.values(snapshot.apps).some(value => typeof value !== "string"))
    throw new Error("草稿执行定义缺少明确的 App 快照，请重新准备；不会沿用其他目标的 App。");
  return { ...snapshot.apps } as Record<string, string>;
}

export function DraftRunPreparation({ workspace, definition, apps, devices, sessions, online, perform, blocked, action, revision, submit }: {
  workspace: string; definition: CollectedDefinition; apps: Record<string, string>; devices: Device[]; sessions: NetworkSession[];
  online: boolean; perform: Perform; blocked: boolean; action: "trial" | "qualify"; revision: number;
  submit: (deviceIds: string[], networkSessions: Record<string, string>) => void;
}) {
  const [deviceIds, setDeviceIds] = useState<string[]>([]);
  const [networkSessions, setNetworkSessions] = useState<Record<string, string>>({});
  const [networkReady, setNetworkReady] = useState(false);
  const [partialReady, setPartialReady] = useState(false);
  const [error, setError] = useState("");
  const deviceApps = Object.fromEntries(devices.flatMap(device => apps[device.platform] ? [[device.deviceId, apps[device.platform]]] : []));
  return <form onChange={event => {
    const selected = new FormData(event.currentTarget).getAll("devices").map(String);
    if (selected.join("\n") !== deviceIds.join("\n")) { setDeviceIds(selected); setNetworkReady(false); }
  }} onSubmit={event => {
    event.preventDefault();
    const selected = new FormData(event.currentTarget).getAll("devices").map(String);
    if (!selected.length) { setError("请选择至少一台设备。"); return; }
    if (!online || blocked || !networkReady || selected.join("\n") !== deviceIds.join("\n")) return;
    submit(selected, Object.fromEntries(selected.flatMap(deviceId => networkSessions[deviceId] ? [[deviceId, networkSessions[deviceId]]] : [])));
  }}>
    <p>本次执行种类：<strong>{action === "qualify" ? "无需模型资格验证（qualification）" : "草稿试跑（draft）"}</strong></p>
    <p>不可变执行定义：<code>{definition.definitionHash}</code> · {definition.manifest.length} 个用例/数据行。</p>
    <DeviceChoices devices={devices} selected={deviceIds} allowUnready />
    {deviceIds.map(deviceId => <p className="muted" key={deviceId}>{deviceLabel(devices.find(device => device.deviceId === deviceId), deviceId)} 的定义 App：<code>{deviceApps[deviceId] || "此定义未声明该平台 App"}</code></p>)}
    <p className="muted">逐台明确选择本次网络会话，并批准绑定此定义的真实捕获范围。纯 UI 用例可保留“不接入已有会话”；不会自动选择或代为批准。</p>
    <TaskNetworkPreparation key={workspace + ":" + definition.definitionHash} workspace={workspace} definitionHash={definition.definitionHash}
      devices={devices} deviceIds={deviceIds} sessions={sessions} selected={networkSessions} deviceApps={deviceApps} frozenApps
      online={online} perform={perform} onReady={(ready, partial) => { setNetworkReady(ready); setPartialReady(partial); }}
      onSelect={(deviceId, sessionId) => { setNetworkSessions(before => ({ ...before, [deviceId]: sessionId })); setNetworkReady(false); }} />
    {error && <p role="alert">{error}</p>}
    <button className="primary" disabled={!online || blocked || !deviceIds.length || !networkReady}>
      {action === "qualify" ? `验证 r${revision}` : `试跑 r${revision}`}{partialReady ? "（记录未就绪设备）" : "（所选设备）"}
    </button>
  </form>;
}
