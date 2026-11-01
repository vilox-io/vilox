import { useState } from "react";
import { call } from "../bridge";
import { useStudio } from "../StudioContext";
import { Badge, Empty, date } from "../components/ui";
import { deviceLabel } from "../device-state";

export function AgentSessions() {
  const { workspace, devices, runs, manualHolds, online, perform, setSelectedRun, setPage } = useStudio();
  const [pending, setPending] = useState("");
  const active = runs.filter(run => !run.sealedAt);
  const ownHolds = manualHolds.filter(hold => hold.workspaceId === workspace && hold.state !== "released");
  const occupied = devices.filter(device => device.holdId);
  return <section className="panel">
    <h2>当前工作区的执行与控制归属</h2>
    <p className="muted">这里只显示 Engine 已授权返回的运行和当前身份的手工会话。未返回代理客户端名称时不猜测 Codex 或 Claude。</p>
    {active.map(run => <article className="check-card" key={run.runId}>
      <div className="panel-heading"><strong>{run.kind === "exploration" ? "探索代理" : "测试执行"} · {run.runId}</strong><Badge state={run.lifecycle} /></div>
      <p>创建于 {date(run.createdAt)}{run.cancelRequested ? " · 已请求停止，等待结算及资源收尾" : ""}</p>
      <button onClick={() => { setSelectedRun(run); setPage("runs"); }}>查看操作与证据</button>
      {run.deviceIds.map(deviceId => <p key={deviceId}>{deviceLabel(devices.find(device => device.deviceId === deviceId), deviceId)}{" "}
        <button disabled={!online || !!pending || run.cancelRequested || run.cancelledDeviceIds?.includes(deviceId)} onClick={() => {
          setPending(run.runId + deviceId);
          void perform(() => call("run.cancelDevice", workspace, {runId: run.runId, deviceId}), "已请求停止该设备的执行；原操作仍须结算并完成收尾。")
            .finally(() => setPending(""));
        }}>请求停止此设备</button></p>)}
    </article>)}
    {ownHolds.map(hold => <article key={hold.holdId} className="check-card"><strong>当前身份的手工会话 · {hold.holdId}</strong>
      <p>{deviceLabel(devices.find(device => device.deviceId === hold.deviceId), hold.deviceId)} · {hold.state} · epoch {hold.epoch}</p>
      <button onClick={() => { window.location.hash = "#/inspect?" + new URLSearchParams({workspaceId: workspace, deviceId: hold.deviceId}); }}>打开此会话</button>
    </article>)}
    {!!occupied.length && <details><summary>设备占用与接管边界（{occupied.length}）</summary>{occupied.map(device => <p key={device.deviceId}>
      {deviceLabel(device)} · <code>{device.holdId}</code> · {device.fenced ? "已隔离，必须只读对账原操作" : "占用尚未释放"}
    </p>)}<p>请求停止后仍须等待 Engine 确认资源关闭并释放占用。手工控制只会在设备空闲、未隔离时开放；不会越过他人持有者或清除未知输入。</p></details>}
    {!active.length && !ownHolds.length && <Empty title="当前已加载范围内没有活动会话" detail="历史分页之外的运行未计入此列表；工作台可继续加载运行记录。" />}
  </section>;
}
