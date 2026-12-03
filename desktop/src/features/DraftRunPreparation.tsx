import { useState } from "react";
import { DeviceChoices } from "../components/ui";
import { deviceLabel } from "../device-state";
import type { CollectedDefinition, Device } from "../generated/protocol";
import "../styles/runs.css";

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

export function DraftRunPreparation({ definition, apps, devices, online, blocked, action, revision, submit }: {
  definition: CollectedDefinition; apps: Record<string, string>; devices: Device[];
  online: boolean; blocked: boolean; action: "trial" | "qualify"; revision: number;
  submit: (deviceIds: string[]) => void;
}) {
  const [deviceIds, setDeviceIds] = useState<string[]>([]);
  const [error, setError] = useState("");
  const deviceApps = Object.fromEntries(devices.flatMap(device => apps[device.platform] ? [[device.deviceId, apps[device.platform]]] : []));
  return <form className="draft-prep" onChange={event => {
    const selected = new FormData(event.currentTarget).getAll("devices").map(String);
    if (selected.join("\n") !== deviceIds.join("\n")) setDeviceIds(selected);
  }} onSubmit={event => {
    event.preventDefault();
    const selected = new FormData(event.currentTarget).getAll("devices").map(String);
    if (!selected.length) { setError("请选择至少一台设备。"); return; }
    if (!online || blocked || selected.join("\n") !== deviceIds.join("\n")) return;
    submit(selected);
  }}>
    <div className="section-header">
      <div>
        <span className="section-eyebrow">执行准备</span>
        <h2>{action === "qualify" ? "选择资格验证设备" : "选择草稿试跑设备"}</h2>
        <p>只使用本次版本中的 App 快照；设备选择不会改写用例。</p>
      </div>
    </div>
    <p>本次执行种类：<strong>{action === "qualify" ? "无需模型资格验证（qualification）" : "草稿试跑（draft）"}</strong></p>
    <p>本次版本：r{revision} · {definition.manifest.length} 个用例/数据行。</p>
    <DeviceChoices devices={devices} selected={deviceIds} allowUnready />
    {deviceIds.map(deviceId => <p className="muted" key={deviceId}>{deviceLabel(devices.find(device => device.deviceId === deviceId), deviceId)} 的定义 App：<code>{deviceApps[deviceId] || "此定义未声明该平台 App"}</code></p>)}
    {error && <p role="alert">{error}</p>}
    <button className="btn btn-primary" disabled={!online || blocked || !deviceIds.length}>
      {action === "qualify" ? `验证 r${revision}` : `试跑 r${revision}`}
    </button>
  </form>;
}
