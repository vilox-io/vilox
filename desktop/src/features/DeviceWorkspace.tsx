import { useEffect, useRef, useState } from "react";
import {
  ChevronLeft,
  ChevronRight,
  Plus,
  ShieldCheck,
  Smartphone,
  Usb,
  Wifi,
} from "lucide-react";
import { useStudio } from "../StudioContext";
import {
  deviceCarriers,
  deviceLabel,
  deviceOccupancyLabel,
} from "../device-state";
import { DeviceProxyLine } from "./Devices";
import { AppManagement } from "./AppManagement";
import { WirelessConnection } from "./WirelessConnection";
import { DevicePreparation } from "./DevicePreparation";
import {
  Badge,
  Button,
  Drawer,
  EmptyState,
  PageHeader,
  StatusDot,
  Tabs,
  type BadgeTone,
} from "../ui";
import type { Device, PreparationSummary, Run, WirelessConnectResult } from "../generated/protocol";
import { DeviceConsole } from "./device/DeviceConsole";
import { DeviceWall } from "./device/DeviceWall";
import { consoleState } from "./device/status";
import "../styles/devices.css";

const platformNames = { android: "Android", ios: "iOS", harmony: "HarmonyOS" };
const deviceKinds = { simulator: "模拟器", physical: "真机", unknown: "环境待确认" };
type DetailSection = "info" | "apps" | "diagnostics";

function moment(value?: string) {
  return value ? new Date(value).toLocaleString("zh-CN", { hour12: false }) : "—";
}

function readinessTone(status?: string): BadgeTone {
  if (status === "ready") return "ok";
  if (status === "needs_setup") return "warn";
  if (status === "offline" || status === "unavailable") return "err";
  return "muted";
}

function readinessLabel(status?: string) {
  return { ready: "就绪", needs_setup: "需要设置", unavailable: "不可用", offline: "不可用", unknown: "待确认" }[status ?? ""] ?? "待确认";
}

function controlLabel(status?: string) {
  return { connected: "已连接", reconnecting: "重新连接中", disconnected: "未连接", needs_attention: "需要处理" }[status ?? ""] ?? "待确认";
}

function isOnlineDevice(device: Device) {
  return device.presence?.status === "present";
}

export function DeviceWorkspace({ deviceId = "", initialView = "control" }: { deviceId?: string; initialView?: "control" | "inspector" | "recording" }) {
  const {
    workspace,
    workspaces,
    devices,
    deviceOccupancies,
    preparations,
    manualHolds,
    runs,
    versions,
    online,
    setPage,
    selectedDeviceId,
    setSelectedDeviceId,
    setSelectedRun,
  } = useStudio();
  const initialSelected = deviceId || (initialView === "control" ? "" : selectedDeviceId);
  const [viewId, setViewId] = useState(initialSelected);
  const [addOpen, setAddOpen] = useState(false);
  const [addTab, setAddTab] = useState<"usb" | "wireless">("usb");
  const [detailId, setDetailId] = useState("");
  const [detailSection, setDetailSection] = useState<DetailSection>("info");
  const [handoff, setHandoff] = useState<WirelessConnectResult>();
  const appsRef = useRef<HTMLDivElement>(null);
  const diagnosticsRef = useRef<HTMLDetailsElement>(null);
  const visibleDevices = devices.filter(isOnlineDevice);

  useEffect(() => {
    if (!deviceId) return;
    setViewId(deviceId);
    setSelectedDeviceId(deviceId);
  }, [deviceId, initialView, setSelectedDeviceId]);

  const selected = viewId
    ? visibleDevices.find(device => device.deviceId === viewId) ??
      (handoff?.device.deviceId === viewId && isOnlineDevice(handoff.device) ? handoff.device : undefined)
    : undefined;
  const detailDevice = detailId ? visibleDevices.find(device => device.deviceId === detailId) : undefined;
  const detailPreparation = detailDevice
    ? preparations.find(preparation => preparation.preparationId === detailDevice.preparationId)
    : undefined;
  const selectedPreparation = selected
    ? preparations.find(preparation => preparation.preparationId === selected.preparationId)
    : undefined;

  useEffect(() => {
    if (!viewId || selected) return;
    setViewId("");
  }, [viewId, selected]);

  useEffect(() => {
    if (!detailId || detailDevice) return;
    setDetailId("");
  }, [detailId, detailDevice]);

  useEffect(() => {
    if (!detailId) return;
    const frame = requestAnimationFrame(() => {
      if (detailSection === "apps") appsRef.current?.scrollIntoView({ block: "start" });
      if (detailSection === "diagnostics") diagnosticsRef.current?.scrollIntoView({ block: "start" });
    });
    return () => cancelAnimationFrame(frame);
  }, [detailId, detailSection]);

  function openWorkspace(device: Device) {
    setSelectedDeviceId(device.deviceId);
    setViewId(device.deviceId);
    setDetailId("");
  }

  function openRun(run: Run) {
    setSelectedRun(run);
    setPage("runs");
  }

  function openDetail(device: Device, section: DetailSection = "info") {
    setDetailSection(section);
    setDetailId(device.deviceId);
  }

  function openAdd(tab: "usb" | "wireless") {
    setAddTab(tab);
    setAddOpen(true);
  }

  if (selected) {
    const display = consoleState(selected, selectedPreparation);
    const selectedHold = manualHolds.find(item =>
      item.workspaceId === workspace &&
      item.deviceId === selected.deviceId &&
      item.holdId === selected.holdId);
    return <div className="devices-page" data-testid="device-workspace">
      <PageHeader
        title={deviceLabel(selected)}
        description={`${platformNames[selected.platform]} · ${deviceKinds[selected.kind]}${selected.osVersion ? ` · ${selected.osVersion}` : ""} · ${display.word}`}
        actions={<Button variant="secondary" size="sm" icon={<ChevronLeft size={16} strokeWidth={1.75} />}
          onClick={() => { setViewId(""); setSelectedDeviceId(""); setHandoff(undefined); setPage("devices"); }}>
          返回设备
        </Button>}
      />
      <div className="devices-workspace">
        <DeviceConsole
          key={workspace + ":" + selected.deviceId}
          device={selected}
          preparation={selectedPreparation}
          manualHold={selectedHold}
          workspace={workspace}
          online={online}
          initialPanel={initialView === "inspector" ? "inspector" : "logs"}
          onPrepare={() => openDetail(selected, "diagnostics")}
        />
      </div>
    </div>;
  }

  const addDrawer = <Drawer open={addOpen} onClose={() => setAddOpen(false)} title="添加设备" width={560}
    footer={<Button variant="ghost" size="sm"
      icon={addTab === "usb" ? <Wifi size={16} strokeWidth={1.75} /> : <Usb size={16} strokeWidth={1.75} />}
      onClick={() => setAddTab(addTab === "usb" ? "wireless" : "usb")}>
      {addTab === "usb" ? "无线连接" : "USB 连接"}
    </Button>}>
    <Tabs items={[{ id: "usb", label: "USB" }, { id: "wireless", label: "无线" }]}
      value={addTab} onChange={id => setAddTab(id as "usb" | "wireless")} />
    {addTab === "usb"
      ? <div className="devices-add-usb">
          <p className="devices-add-intro">用数据线连接手机或启动模拟器，设备会自动出现。</p>
          <div className="devices-usb-list" aria-label="各平台需要打开的开关">
            {[
              ["Android", "USB 调试 + 信任此电脑"],
              ["iOS", "开发者模式 + 信任此电脑"],
              ["HarmonyOS", "HDC 调试 + 授权此电脑"],
            ].map(([name, detail]) => <div className="devices-usb-row" key={name}>
              <strong>{name}</strong>
              <span>{detail}</span>
            </div>)}
          </div>
          <p className="devices-note">连接后会自动发现，不需要填写地址。</p>
        </div>
      : <WirelessConnection key={workspace} onOpenDevice={connection => {
          setAddOpen(false);
          setHandoff(connection);
          setSelectedDeviceId(connection.device.deviceId);
          setViewId(connection.device.deviceId);
        }} />}
  </Drawer>;

  const detailDrawer = detailDevice && <Drawer open={!!detailDevice} onClose={() => setDetailId("")}
    title={deviceLabel(detailDevice)} width={560}
    footer={<>
      <Button variant="secondary" size="sm" icon={<ChevronRight size={16} strokeWidth={1.75} />}
        onClick={() => openWorkspace(detailDevice)}>打开设备</Button>
    </>}>
    <div className="devices-detail">
      <section className="devices-section">
        <h3>基本信息</h3>
        <dl className="devices-kv">
          <div><dt>平台</dt><dd>{platformNames[detailDevice.platform]} · {deviceKinds[detailDevice.kind]}</dd></div>
          <div><dt>型号</dt><dd>{detailDevice.model || "—"}</dd></div>
          <div><dt>系统</dt><dd>{detailDevice.osVersion || "—"}</dd></div>
          <div><dt>连接</dt><dd>{deviceCarriers(detailDevice)}</dd></div>
          <div><dt>设备 ID</dt><dd><code>{detailDevice.deviceId}</code></dd></div>
        </dl>
      </section>

      <section className="devices-section">
        <div className="devices-section-head">
          <h3>执行器状态</h3>
          <StatusDot tone={consoleState(detailDevice, detailPreparation).tone} label={consoleState(detailDevice, detailPreparation).word} />
        </div>
        <p className="devices-note">{consoleState(detailDevice, detailPreparation).detail}</p>
        <div className="devices-readiness">
          {[
            ["debug", "系统调试"],
            ["program", "设备程序"],
            ["native", "原生能力"],
            ["proxy", "网络代理"],
          ].map(([key, label]) => {
            const readiness = detailDevice.readiness[key];
            return <div className="devices-readiness-row" key={key} title={readiness?.basis}>
              <span>{label}</span>
              <Badge tone={readinessTone(readiness?.status)}>{readinessLabel(readiness?.status)}</Badge>
            </div>;
          })}
        </div>
        <dl className="devices-kv devices-kv--compact">
          <div><dt>执行器</dt><dd>{controlLabel(detailDevice.control?.status)} · {moment(detailDevice.control?.checkedAt)}</dd></div>
          <div><dt>占用</dt><dd>{deviceOccupancyLabel(detailDevice, deviceOccupancies, workspaces, workspace)}</dd></div>
        </dl>
      </section>

      <section className="devices-section" ref={appsRef}>
        <AppManagement key={detailDevice.deviceId} device={detailDevice} online={online} />
      </section>

      <section className="devices-section">
        <h3>代理与证书</h3>
        {detailDevice.proxy
          ? <DeviceProxyLine device={detailDevice} />
          : <p className="devices-note">未配置代理。</p>}
        <div className="devices-inline">
          <ShieldCheck size={16} strokeWidth={1.75} />
          <span className="devices-note">抓包证书在抓包页按会话管理。</span>
          <Button variant="ghost" size="sm" onClick={() => { const deviceId = detailDevice.deviceId; setDetailId(""); setPage("network", { deviceId }); }}>打开抓包</Button>
        </div>
      </section>

      <details className="devices-diagnostics" ref={diagnosticsRef} open={detailSection === "diagnostics"}>
        <summary>诊断</summary>
        <div className="devices-diagnostics-body">
          <dl className="devices-kv devices-kv--compact">
            <div><dt>设备发现</dt><dd>{detailDevice.presence?.basis ?? "尚未确认"} · {moment(detailDevice.presence?.checkedAt)}</dd></div>
            <div><dt>执行器</dt><dd>{detailDevice.control?.basis ?? "尚未准备"} · {moment(detailDevice.control?.checkedAt)}</dd></div>
            <div><dt>调试目标</dt><dd>{detailDevice.debugTarget ? <code>{detailDevice.debugTarget}</code> : "—"}</dd></div>
            <div><dt>准备记录</dt><dd>{detailDevice.preparationId ? <code>{detailDevice.preparationId}</code> : "—"}</dd></div>
          </dl>
          <DevicePreparation device={detailDevice} preparation={detailPreparation} />
        </div>
      </details>
    </div>
  </Drawer>;

  return <div className="devices-page" data-testid="devices-page">
    <PageHeader title={<span className="devices-title-count">设备 <span>{visibleDevices.length}</span></span>}
      actions={<Button variant="primary" icon={<Plus size={16} strokeWidth={1.75} />} onClick={() => openAdd("usb")}>添加设备</Button>}
    />

    {!online || !visibleDevices.length
      ? <EmptyState
          icon={<Smartphone size={32} strokeWidth={1.75} />}
          title="还没有设备"
          description="用 USB 连上手机或启动模拟器，会自动出现在这里。"
          action={<Button onClick={() => openAdd("wireless")}>无线连接</Button>}
        />
      : <DeviceWall
          devices={visibleDevices}
          preparations={preparations}
          runs={runs}
          versions={versions}
          workspace={workspace}
          online={online}
          open={openWorkspace}
          prepare={device => openDetail(device, "diagnostics")}
          openRun={openRun}
        />}

    {addDrawer}
    {detailDrawer}

  </div>;
}
