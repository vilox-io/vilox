import { useEffect, useRef, useState } from "react";
import { useStudio } from "../StudioContext";
import { Preview } from "../Preview";
import { androidDebugIssue, canObserve, deviceCarriers, deviceLabel, deviceState, deviceOccupancyLabel } from "../device-state";
import { Badge, Empty, date } from "../components/ui";
import { DeviceCard } from "./Devices";
import { AppManagement } from "./AppManagement";
import { DeviceRecovery } from "./DeviceRecovery";
import { WirelessConnection } from "./WirelessConnection";
import type { WirelessConnectResult } from "../generated/protocol";

const platformNames = { android: "Android", ios: "iOS", harmony: "HarmonyOS" };
const deviceKinds = { simulator: "模拟器", physical: "真机", unknown: "环境待确认" };

export function DeviceWorkspace({ deviceId = "", initialView = "control" }: { deviceId?: string; initialView?: "control" | "inspector" | "recording" }) {
  const { workspace, workspaces, devices, deviceOccupancies, candidates, preparations, manualHolds, online, perform, setAttention, openDraft, selectedDeviceId, setSelectedDeviceId: setSelectedId, setPage } = useStudio();
  const [wirelessHandoff, setWirelessHandoff] = useState<WirelessConnectResult>();
  const selectedId = wirelessHandoff?.device.deviceId || deviceId || selectedDeviceId;
  useEffect(() => { if (deviceId) setSelectedId(deviceId); }, [deviceId]);
  const [view, setView] = useState<"apps" | "control" | "inspector" | "recording">(workspace ? initialView : "apps");
  const [streams, setStreams] = useState(false);
  const [recoveryId, setRecoveryId] = useState("");
  const recordsSection = useRef<HTMLElement>(null);
  function focusRecords() {
    recordsSection.current?.scrollIntoView({ block: "start" });
    recordsSection.current?.focus({ preventScroll: true });
  }
  const selected = devices.find(device => device.deviceId === selectedId);
  const recoveryDevice = devices.find(device => device.deviceId === recoveryId);
  const inventory = devices.map(device => {
    const preparation = preparations.find(item => item.preparationId === device.preparationId);
    const state = deviceState(device);
    // Only confirmed absence without an outstanding owner, input or recovery
    // belongs in folded history. Discovery never overrides execution facts.
    const history = device.presence?.status === "absent" && state.status === "offline" &&
      !device.holdId && !device.activeInputId && !device.fenced &&
      device.control?.status !== "connected" && device.control?.status !== "reconnecting" &&
      !(device.control?.status === "needs_attention" && device.readiness.program?.status === "ready");
    return { device, preparation, state, history, debugIssue: androidDebugIssue(device) };
  });
  const present = inventory.filter(item => item.device.presence?.status === "present");
  const unresolved = inventory.filter(item => item.device.presence?.status !== "present" && !item.history);
  const history = inventory.filter(item => item.history);
  function tiles(items: typeof inventory) {
    return <div className="device-wall">{items.map(({ device, preparation, state, debugIssue }) =>
      <article className="device-tile panel" key={device.deviceId} data-device-id={device.deviceId} style={{ overflowWrap: "anywhere" }}>
        <div className="panel-heading"><h2>{platformNames[device.platform]} · {deviceKinds[device.kind]}</h2><Badge state={state.badge}>{state.label}</Badge></div>
        <p>{deviceLabel(device)} · {device.osVersion || "版本待确认"}</p>
        <p className="device-carriers">{deviceCarriers(device)}</p>
        {debugIssue && <p className="warning-text">{debugIssue}</p>}
        {!!device.presence?.carriers.length && <ul className="muted" aria-label="当前发现的连接载体">{device.presence.carriers.map(carrier =>
          <li key={carrier.debugTarget}><code>{carrier.debugTarget}</code>{carrier.state === "needs_setup" ? " · 需要系统设置" : " · 已发现"}</li>)}</ul>}
        <div className="phone-frame wall-frame">{streams && online && workspace && canObserve(device) && !device.fenced
          ? <Preview workspace={workspace} deviceId={device.deviceId}
              mode={device.capabilities["preview.h264"]?.status === "available" ? "h264" : "screenshots"} close={() => setStreams(false)} />
          : <div className="canvas-empty"><span>▣</span><p>{platformNames[device.platform]} · {deviceKinds[device.kind]}</p><small>{state.detail}</small></div>}</div>
        <p className="muted" role="status" aria-label="设备占用归属">{deviceOccupancyLabel(device, deviceOccupancies, workspaces, workspace)}{device.holdId && <> · <code>{device.holdId}</code></>}</p>
        {device.activeInputId && <p className={device.fenced ? "warning-text" : "muted"}>
          {device.fenced ? "结果待确认的输入：" : "正在执行的输入："}<code>{device.activeInputId}</code>
          {device.fenced ? "；请核对原操作。" : "；等待原操作回执。"}</p>}
        {device.fenced && <p className={preparation?.state === "preparing" || state.status === "unprepared" ? "muted" : "warning-text"}>
          {preparation?.state === "preparing" ? "正在准备执行连接，暂不接受新输入。" : state.status === "unprepared"
            ? "执行器尚未连接；完成准备后才能输入。" : "后续输入已阻断，请核对原操作与接入记录。"}</p>}
        <div className="actions"><button type="button" disabled={!online} onClick={() => {
          setStreams(false); setSelectedId(device.deviceId); setView("apps");
        }}>管理 App</button>{(["control", "inspector", "recording"] as const).map(mode =>
          <button key={mode} type="button" disabled={!workspace} onClick={() => { setStreams(false); setSelectedId(device.deviceId); setView(mode); }}>
            {{control: "控制设备", inspector: "检查元素", recording: "录制用例"}[mode]}
          </button>)}<button type="button" disabled={!workspace} onClick={() => { setRecoveryId(device.deviceId); focusRecords(); }}>原操作与接入记录</button></div>
        <details className="device-diagnostics"><summary>设备身份与连接诊断</summary>
          <p className="muted">设备 ID：<code>{device.deviceId}</code></p>
          {device.debugTarget && <p className="muted">已登记执行目标：<code>{device.debugTarget}</code></p>}
          <p className="muted">设备发现：{device.presence?.status === "present" ? "当前已发现" : device.presence?.status === "absent" ? "本次未发现" : "状态待确认"} · {date(device.presence?.checkedAt)}</p>
        </details>
      </article>)}</div>;
  }
  return <>
    <WirelessConnection key={workspace} onOpenDevice={connection => {
      setWirelessHandoff(connection);
      setSelectedId(connection.device.deviceId);
      setStreams(false);
      setView("control");
    }} />
    {selectedId && !selected && <p role="alert" className="warning-text">当前设备清单没有请求的设备 {selectedId}；未打开其他设备或控制会话。</p>}
    {!selected && <>
      <div className="actions"><p className="page-description">选定设备可安装或启动 App。选择项目后可检查界面和录制用例。</p>
        <button type="button" disabled={!online || !workspace} aria-pressed={streams} onClick={() => setStreams(value => !value)}>
          {streams ? "停止设备墙预览" : "开启设备墙实时预览"}
        </button></div>
      {candidates.length > 0 && <details open className="warning-text"><summary>{candidates.length} 个连接来源尚未确认</summary><ul>{candidates.map(candidate =>
        <li key={candidate.candidateId}>{candidate.platform} · {candidate.debugTarget || "平台清单"} · {candidate.code}</li>)}</ul></details>}
      <div data-testid="device-wall">
        <section aria-label="当前发现的设备"><h2>当前发现的设备（{present.length}）</h2>
          <p className="muted">来自最近一次平台发现。未接入或需要系统设置的设备也保留在这里，执行连接是否可用请查看各设备状态。</p>
          {tiles(present)}
          {!!devices.length && !present.length && <p className="muted">当前清单尚无已确认发现的设备；请查看下方待核对记录和离线历史。</p>}
        </section>
        {!!unresolved.length && <section aria-label="待核对的设备与占用"><h2>待核对的设备与占用（{unresolved.length}）</h2>
          <p className="muted">保留状态待确认、已有占用、未结算输入或尚需处理的原记录。请按设备 ID 核对。</p>{tiles(unresolved)}
        </section>}
        {!!history.length && <section aria-label="离线设备历史">
          <div className="actions"><p className="muted">离线历史 {history.length} 台</p>
            <button type="button" onClick={focusRecords}>按设备查询原记录与恢复入口</button></div>
          <details><summary>展开离线设备历史（{history.length}）</summary>
            <p className="muted">最近一次平台清单未发现这些设备。原硬件身份和记录完整保留，连接地址相同也不代表同一设备。</p>{tiles(history)}
          </details>
        </section>}
      </div>
      {!devices.length && <Empty title={online ? "还没有接入设备" : "设备状态不可用"}
        detail={online ? "接入系统调试并准备设备后，设备会出现在这里。" : "重新连接执行引擎后读取当前设备状态。"} />}
    </>}
    {selected && <>
      <div className="actions"><button onClick={() => { setWirelessHandoff(undefined); setSelectedId(""); setPage("devices"); }}>← 设备墙</button>
        <button type="button" onClick={() => { setRecoveryId(selected.deviceId); focusRecords(); }}>原操作与接入记录</button>
        <div className="view-tabs" role="tablist" aria-label="设备工作区">{(["apps", "control", "inspector", "recording"] as const).map(mode =>
          <button key={mode} role="tab" disabled={mode !== "apps" && !workspace} aria-selected={view === mode} onClick={() => setView(mode)}>
            {{apps: "App 管理", control: "手工控制", inspector: "检查器", recording: "录制到 TypeScript"}[mode]}</button>)}</div></div>
      {view === "apps" ? <AppManagement key={selected.deviceId} device={selected} online={online} /> :
      <div className={"device-workspace view-" + view}><DeviceCard key={workspace + ":" + selected.deviceId}
        device={selected} preparation={preparations.find(item => item.preparationId === selected.preparationId)}
        manualHold={manualHolds.find(item => item.workspaceId === workspace && item.deviceId === selected.deviceId && item.holdId === selected.holdId)}
        workspace={workspace} online={online} perform={perform}
        attention={unknownInput => setAttention({ device: selected, unknownInput: unknownInput ?? false })} onDraft={openDraft} workspaceView={view}
        wirelessConnection={wirelessHandoff?.device.deviceId === selected.deviceId ? wirelessHandoff : undefined} /></div>}
    </>}
    <section className="panel" ref={recordsSection} tabIndex={-1} aria-label="设备原记录入口"><h2>原操作与接入记录</h2>
      <label>核对原记录的设备<select aria-label="核对原记录的设备" value={recoveryId} onChange={event => setRecoveryId(event.target.value)}>
        <option value="">选择设备，只查询原记录</option>{devices.map(device => <option key={device.deviceId} value={device.deviceId}>{platformNames[device.platform]} · {deviceKinds[device.kind]} · {deviceLabel(device)} · {device.deviceId}</option>)}
      </select></label>
      {recoveryId && !recoveryDevice && <p role="alert">原设备 {recoveryId} 不在当前清单中，没有替换为其他设备。</p>}
      {recoveryDevice && <DeviceRecovery key={workspace + ":" + recoveryDevice.deviceId} workspace={workspace} device={recoveryDevice} online={online} />}
    </section>
  </>;
}
