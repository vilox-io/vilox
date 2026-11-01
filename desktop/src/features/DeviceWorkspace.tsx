import { useState } from "react";
import { useStudio } from "../StudioContext";
import { Preview } from "../Preview";
import { canObserve, deviceLabel, deviceState } from "../device-state";
import { Badge, Empty } from "../components/ui";
import { DeviceCard } from "./Devices";
import { AppManagement } from "./AppManagement";
import { DeviceRecovery } from "./DeviceRecovery";

export function DeviceWorkspace({ deviceId = "", initialView = "control" }: { deviceId?: string; initialView?: "control" | "inspector" | "recording" }) {
  const { workspace, devices, candidates, preparations, manualHolds, online, perform, setAttention, openDraft } = useStudio();
  const [selectedId, setSelectedId] = useState(deviceId);
  const [view, setView] = useState<"control" | "inspector" | "recording">(initialView);
  const [streams, setStreams] = useState(false);
  const [recoveryId, setRecoveryId] = useState("");
  const selected = devices.find(device => device.deviceId === selectedId);
  const recoveryDevice = devices.find(device => device.deviceId === recoveryId);
  return <>
    {selectedId && !selected && <p role="alert" className="warning-text">当前设备清单没有请求的设备 {selectedId}；未打开其他设备或控制会话。</p>}
    {!selected && <>
      <div className="actions"><p className="page-description">选择设备进入控制、检查器和录制。实时预览不授予控制权。</p>
        <button type="button" disabled={!online || !workspace} aria-pressed={streams} onClick={() => setStreams(value => !value)}>
          {streams ? "停止设备墙预览" : "开启设备墙实时预览"}
        </button></div>
      {candidates.length > 0 && <details className="warning-text"><summary>{candidates.length} 个连接来源尚未确认</summary><ul>{candidates.map(candidate =>
        <li key={candidate.candidateId}>{candidate.platform} · {candidate.debugTarget || "平台清单"} · {candidate.code}</li>)}</ul></details>}
      <div className="device-wall" data-testid="device-wall">{devices.map(device => {
        const state = deviceState(device, preparations.find(item => item.preparationId === device.preparationId), manualHolds.find(item => item.holdId === device.holdId));
        return <article className="device-tile panel" key={device.deviceId}>
          <div className="panel-heading"><h2>{deviceLabel(device)}</h2><Badge state={state.badge}>{state.label}</Badge></div>
          <div className="phone-frame wall-frame">{streams && online && workspace && canObserve(device) && !device.fenced
            ? <Preview workspace={workspace} deviceId={device.deviceId}
                mode={device.capabilities["preview.h264"]?.status === "available" ? "h264" : "screenshots"} close={() => setStreams(false)} />
            : <div className="canvas-empty"><span>▣</span><p>{device.platform} · {device.osVersion || "版本待确认"}</p><small>{state.detail}</small></div>}</div>
          <p className="muted">{device.holdId ? `占用：${device.holdId}` : "未占用"}</p>
          <div className="actions">{(["control", "inspector", "recording"] as const).map(mode =>
            <button key={mode} type="button" disabled={!workspace} onClick={() => { setStreams(false); setSelectedId(device.deviceId); setView(mode); }}>
              {{control: "控制设备", inspector: "检查元素", recording: "录制用例"}[mode]}
            </button>)}<button type="button" disabled={!workspace} onClick={() => setRecoveryId(device.deviceId)}>原操作与接入记录</button></div>
        </article>;
      })}</div>
      {!devices.length && <Empty title={online ? "还没有接入设备" : "设备状态不可用"}
        detail={online ? "接入系统调试并准备设备后，设备会出现在这里。" : "重新连接执行引擎后读取当前设备状态。"} />}
    </>}
    {selected && <>
      <div className="actions"><button onClick={() => setSelectedId("")}>← 设备墙</button>
        <button type="button" onClick={() => setRecoveryId(selected.deviceId)}>原操作与接入记录</button>
        <div className="view-tabs" role="tablist" aria-label="设备工作区">{(["control", "inspector", "recording"] as const).map(mode =>
          <button key={mode} role="tab" aria-selected={view === mode} onClick={() => setView(mode)}>
            {{control: "手工控制", inspector: "检查器", recording: "录制到 TypeScript"}[mode]}</button>)}</div></div>
      <div className={"device-workspace view-" + view}><DeviceCard key={workspace + ":" + selected.deviceId}
        device={selected} preparation={preparations.find(item => item.preparationId === selected.preparationId)}
        manualHold={manualHolds.find(item => item.workspaceId === workspace && item.deviceId === selected.deviceId && item.holdId === selected.holdId)}
        workspace={workspace} online={online} perform={perform} attention={() => setAttention(selected)} onDraft={openDraft} workspaceView={view} /></div>
    </>}
    <section className="panel" aria-label="设备原记录入口"><h2>原操作与接入记录</h2>
      <label>核对原记录的设备<select aria-label="核对原记录的设备" value={recoveryId} onChange={event => setRecoveryId(event.target.value)}>
        <option value="">选择设备，只查询原记录</option>{devices.map(device => <option key={device.deviceId} value={device.deviceId}>{deviceLabel(device)} · {device.deviceId}</option>)}
      </select></label>
      {recoveryId && !recoveryDevice && <p role="alert">原设备 {recoveryId} 不在当前清单中，没有替换为其他设备。</p>}
      {recoveryDevice && <DeviceRecovery key={workspace + ":" + recoveryDevice.deviceId} workspace={workspace} device={recoveryDevice} online={online} />}
    </section>
    <details className="panel"><summary>App 管理 · 安装、启动与恢复</summary><AppManagement devices={selected ? [selected] : devices} online={online} /></details>
  </>;
}
