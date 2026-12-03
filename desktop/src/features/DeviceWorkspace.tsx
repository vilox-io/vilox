import { useEffect, useState } from "react";
import { useStudio } from "../StudioContext";
import { Preview } from "../Preview";
import { androidDebugIssue, canObserve, deviceCarriers, deviceLabel, deviceState, deviceOccupancyLabel } from "../device-state";
import { Badge, Empty, date } from "../components/ui";
import { DeviceCard, DeviceProxyLine } from "./Devices";
import { AppManagement } from "./AppManagement";
import { WirelessConnection } from "./WirelessConnection";
import type { Device, WirelessConnectResult } from "../generated/protocol";

const platformNames = { android: "Android", ios: "iOS", harmony: "HarmonyOS" };
const deviceKinds = { simulator: "模拟器", physical: "真机", unknown: "环境待确认" };

export function DeviceWorkspace({ deviceId = "", initialView = "control" }: { deviceId?: string; initialView?: "control" | "inspector" | "recording" }) {
  const { workspace, workspaces, devices, deviceOccupancies, preparations, manualHolds, online, perform, openDraft, selectedDeviceId, setSelectedDeviceId: setSelectedId, setPage } = useStudio();
  const [wirelessHandoff, setWirelessHandoff] = useState<WirelessConnectResult>();
  const selectedId = wirelessHandoff?.device.deviceId || deviceId || selectedDeviceId;
  useEffect(() => { if (deviceId) setSelectedId(deviceId); }, [deviceId]);
  const [view, setView] = useState<"apps" | "control" | "inspector" | "recording">(workspace ? initialView : "apps");
  const [streams, setStreams] = useState(false);
  const selected = devices.find(device => device.deviceId === selectedId);
  function tiles(items: Device[]) {
    return <div className="device-wall">{items.map(device => {
      const state = deviceState(device);
      const debugIssue = androidDebugIssue(device);
      return (
      <article className="device-tile panel" key={device.deviceId} data-device-id={device.deviceId} style={{ overflowWrap: "anywhere" }}>
        <div className="panel-heading"><h2>{platformNames[device.platform]} · {deviceKinds[device.kind]}</h2><Badge state={state.badge}>{state.label}</Badge></div>
        <p>{deviceLabel(device)} · {device.osVersion || "版本待确认"}</p>
        <p className="device-carriers">{deviceCarriers(device)}</p>
        <DeviceProxyLine device={device} />
        {debugIssue && <p className="warning-text">{debugIssue}</p>}
        {!!device.presence?.carriers.length && <ul className="muted" aria-label="当前发现的连接载体">{device.presence.carriers.map(carrier =>
          <li key={carrier.debugTarget}><code>{carrier.debugTarget}</code>{carrier.state === "needs_setup" ? " · 需要系统设置" : " · 已发现"}</li>)}</ul>}
        <div className="phone-frame wall-frame">{streams && online && workspace && canObserve(device)
          ? <Preview workspace={workspace} deviceId={device.deviceId}
              mode={device.capabilities["preview.h264"]?.status === "available" ? "h264" : "screenshots"} close={() => setStreams(false)} />
          : <div className="canvas-empty"><span>▣</span><p>{platformNames[device.platform]} · {deviceKinds[device.kind]}</p><small>{state.detail}</small></div>}</div>
        <p className="muted" role="status" aria-label="设备占用归属">{deviceOccupancyLabel(device, deviceOccupancies, workspaces, workspace)}{device.holdId && <> · <code>{device.holdId}</code></>}</p>
        {device.activeInputId && <p className="muted">正在执行的输入：<code>{device.activeInputId}</code>；等待原操作回执。</p>}
        <div className="actions"><button type="button" disabled={!online} onClick={() => {
          setStreams(false); setSelectedId(device.deviceId); setView("apps");
        }}>管理 App</button>{(["control", "inspector", "recording"] as const).map(mode =>
          <button key={mode} type="button" disabled={!workspace} onClick={() => { setStreams(false); setSelectedId(device.deviceId); setView(mode); }}>
            {{control: "控制设备", inspector: "检查元素", recording: "录制用例"}[mode]}
          </button>)}</div>
        <details className="device-diagnostics"><summary>设备身份与连接诊断</summary>
          <p className="muted">设备 ID：<code>{device.deviceId}</code></p>
          {device.debugTarget && <p className="muted">已登记执行目标：<code>{device.debugTarget}</code></p>}
          <p className="muted">设备发现：当前已连接 · {date(device.presence?.checkedAt)}</p>
        </details>
      </article>
      );
    })}</div>;
  }
  return <>
    <WirelessConnection key={workspace} onOpenDevice={connection => {
      setWirelessHandoff(connection);
      setSelectedId(connection.device.deviceId);
      setStreams(false);
      setView("control");
    }} />
    {!selected && <>
      <div className="actions"><p className="page-description">选定设备可安装或启动 App。选择项目后可检查界面和录制用例。</p>
        <button type="button" disabled={!online || !workspace} aria-pressed={streams} onClick={() => setStreams(value => !value)}>
          {streams ? "停止设备墙预览" : "开启设备墙实时预览"}
        </button></div>
      <div data-testid="device-wall">
        <section aria-label="当前设备"><h2>当前设备（{devices.length}）</h2>
          <p className="muted">只显示当前已连接的设备。断开后设备会从列表移除；再次连接时沿用原设备 ID 与别名。</p>
          {tiles(devices)}
        </section>
      </div>
      {!devices.length && <Empty title={online ? "还没有接入设备" : "设备状态不可用"}
        detail={online ? "接入系统调试并准备设备后，设备会出现在这里。" : "重新连接执行引擎后读取当前设备状态。"} />}
    </>}
    {selected && <>
      <div className="actions"><button onClick={() => { setWirelessHandoff(undefined); setSelectedId(""); setPage("devices"); }}>← 设备墙</button>
        <div className="view-tabs" role="tablist" aria-label="设备工作区">{(["apps", "control", "inspector", "recording"] as const).map(mode =>
          <button key={mode} role="tab" disabled={mode !== "apps" && !workspace} aria-selected={view === mode} onClick={() => setView(mode)}>
            {{apps: "App 管理", control: "手工控制", inspector: "检查器", recording: "录制到 TypeScript"}[mode]}</button>)}</div></div>
      {view === "apps" ? <AppManagement key={selected.deviceId} device={selected} online={online} /> :
      <div className={"device-workspace view-" + view}><DeviceCard key={workspace + ":" + selected.deviceId}
        device={selected} preparation={preparations.find(item => item.preparationId === selected.preparationId)}
        manualHold={manualHolds.find(item => item.workspaceId === workspace && item.deviceId === selected.deviceId && item.holdId === selected.holdId)}
        workspace={workspace} online={online} perform={perform}
        onDraft={openDraft} workspaceView={view}
        wirelessConnection={wirelessHandoff?.device.deviceId === selected.deviceId ? wirelessHandoff : undefined} /></div>}
    </>}
  </>;
}
