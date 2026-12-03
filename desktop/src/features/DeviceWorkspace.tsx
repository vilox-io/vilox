import { useEffect, useRef, useState } from "react";
import {
  Apple,
  ChevronLeft,
  ChevronRight,
  MoreHorizontal,
  Plus,
  RefreshCw,
  ShieldCheck,
  Smartphone,
  Usb,
  Wifi,
} from "lucide-react";
import { useStudio } from "../StudioContext";
import { call } from "../bridge";
import { Preview } from "../Preview";
import {
  canObserve,
  deviceCarriers,
  deviceLabel,
  deviceOccupancyLabel,
} from "../device-state";
import { DeviceCard, DeviceProxyLine, deviceToast } from "./Devices";
import { AppManagement } from "./AppManagement";
import { WirelessConnection } from "./WirelessConnection";
import { DevicePreparation } from "./DevicePreparation";
import {
  Badge,
  Button,
  Drawer,
  Dialog,
  EmptyState,
  Field,
  Menu,
  PageHeader,
  StatusDot,
  Tabs,
  type BadgeTone,
  type StatusTone,
} from "../ui";
import type { Device, PreparationSummary, WirelessConnectResult } from "../generated/protocol";
import "../styles/devices.css";

const platformNames = { android: "Android", ios: "iOS", harmony: "HarmonyOS" };
const deviceKinds = { simulator: "模拟器", physical: "真机", unknown: "环境待确认" };
const nativeOperations = ["observe", "tap", "type", "key", "swipe", "gesture"];

type View = "apps" | "control" | "inspector" | "recording";
type DetailSection = "info" | "apps" | "diagnostics";
type DeviceDisplay = {
  word: "空闲" | "运行中" | "需要准备" | "出错";
  tone: StatusTone;
  detail: string;
  action: "inspect" | "prepare" | "run" | "detail";
};

function moment(value?: string) {
  return value ? new Date(value).toLocaleString("zh-CN", { hour12: false }) : "—";
}

function deviceDisplay(device: Device, preparation?: PreparationSummary): DeviceDisplay {
  if (preparation && ["needs_attention", "interrupted"].includes(preparation.state) || device.control?.status === "needs_attention")
    return { word: "出错", tone: "err", detail: "执行器需要处理，查看诊断。", action: "detail" };
  if (device.control?.status !== "connected" || device.readiness.program?.status !== "ready")
    return { word: "需要准备", tone: "warn", detail: "完成系统调试并准备执行器。", action: "prepare" };
  if (device.holdId || device.activeInputId)
    return { word: "运行中", tone: "info", detail: "设备正在被任务或控制占用。", action: "run" };
  if (nativeOperations.some(operation => device.capabilities[operation]?.status !== "available"))
    return { word: "需要准备", tone: "warn", detail: "部分原生操作不可用，重新准备执行器。", action: "prepare" };
  return { word: "空闲", tone: "ok", detail: "执行器已连接，可以检查界面。", action: "inspect" };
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

function isVisibleDevice(device: Device) {
  return device.presence?.status !== "absent" && device.readiness.program?.status !== "offline";
}

function PlatformGlyph({ platform }: { platform: Device["platform"] }) {
  return <span className="devices-phone-glyph" aria-hidden="true">
    <span className="devices-phone-notch" />
    <span className="devices-phone-icon">
      {platform === "ios"
        ? <Apple size={20} strokeWidth={1.75} />
        : <Smartphone size={20} strokeWidth={1.75} />}
    </span>
  </span>;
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
    online,
    perform,
    openDraft,
    setSelectedRun,
    setPage,
    selectedDeviceId,
    setSelectedDeviceId,
  } = useStudio();
  const initialSelected = deviceId || (initialView === "control" ? "" : selectedDeviceId);
  const [viewId, setViewId] = useState(initialSelected);
  const [workspaceView, setWorkspaceView] = useState<View>(initialView);
  const [setupRequest, setSetupRequest] = useState(0);
  const [tab, setTab] = useState<"list" | "wall">("list");
  const [addOpen, setAddOpen] = useState(false);
  const [addTab, setAddTab] = useState<"usb" | "wireless">("usb");
  const [detailId, setDetailId] = useState("");
  const [detailSection, setDetailSection] = useState<DetailSection>("info");
  const [renameTarget, setRenameTarget] = useState<Device | null>(null);
  const [renameValue, setRenameValue] = useState("");
  const [handoff, setHandoff] = useState<WirelessConnectResult>();
  const [previewing, setPreviewing] = useState<Set<string>>(() => new Set());
  const appsRef = useRef<HTMLDivElement>(null);
  const diagnosticsRef = useRef<HTMLDetailsElement>(null);
  const visibleDevices = devices.filter(isVisibleDevice);

  useEffect(() => {
    if (!deviceId) return;
    setViewId(deviceId);
    setWorkspaceView(initialView);
    setSelectedDeviceId(deviceId);
  }, [deviceId, initialView, setSelectedDeviceId]);

  const selected = viewId
    ? visibleDevices.find(device => device.deviceId === viewId) ??
      (handoff?.device.deviceId === viewId && isVisibleDevice(handoff.device) ? handoff.device : undefined)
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

  function openWorkspace(device: Device, view: View = "control", prepare = false) {
    setSelectedDeviceId(device.deviceId);
    setViewId(device.deviceId);
    setWorkspaceView(view);
    if (prepare) setSetupRequest(value => value + 1);
    setDetailId("");
  }

  function openDetail(device: Device, section: DetailSection = "info") {
    setDetailSection(section);
    setDetailId(device.deviceId);
  }

  function openRename(device: Device) {
    setRenameTarget(device);
    setRenameValue(device.alias || device.model || "");
  }

  function openAdd(tab: "usb" | "wireless") {
    setAddTab(tab);
    setAddOpen(true);
  }

  function primary(device: Device, display: DeviceDisplay) {
    if (display.action === "prepare") openWorkspace(device, "control", true);
    else if (display.action === "inspect") openWorkspace(device, "inspector");
    else if (display.action === "run") {
      const running = runs.find(run => run.lifecycle === "running" && run.deviceIds.includes(device.deviceId));
      if (running) setSelectedRun(running);
      setPage("runs");
    }
    else openDetail(device, "diagnostics");
  }

  function manualHoldFor(device: Device) {
    if (!device.holdId) return undefined;
    return manualHolds.find(hold =>
      hold.deviceId === device.deviceId &&
      hold.holdId === device.holdId &&
      hold.ownerKind === "manual" &&
      hold.state === "active");
  }

  async function disconnect(device: Device) {
    const hold = manualHoldFor(device);
    if (!hold) return;
    await perform(
      () => call("manual.close", workspace, { holdId: hold.holdId }),
      "已断开设备控制。",
    );
  }

  async function saveAlias() {
    if (!renameTarget) return;
    const alias = renameValue.trim();
    if (!alias) return;
    const saved = await perform(() => call("device.alias", workspace, { deviceId: renameTarget.deviceId, alias }));
    if (saved) {
      deviceToast("设备名称已保存");
      setRenameTarget(null);
    }
  }

  function togglePreview(device: Device, value?: boolean) {
    setPreviewing(current => {
      const next = new Set(current);
      const active = value ?? !next.has(device.deviceId);
      if (active) next.add(device.deviceId);
      else next.delete(device.deviceId);
      return next;
    });
  }

  if (selected) {
    const display = deviceDisplay(selected, selectedPreparation);
    return <div className="devices-page" data-testid="device-workspace">
      <PageHeader
        title={deviceLabel(selected)}
        description={`${platformNames[selected.platform]} · ${deviceKinds[selected.kind]}${selected.osVersion ? ` · ${selected.osVersion}` : ""} · ${display.word}`}
        actions={<Button variant="secondary" size="sm" icon={<ChevronLeft size={16} strokeWidth={1.75} />}
          onClick={() => { setViewId(""); setSelectedDeviceId(""); setHandoff(undefined); setPage("devices"); }}>
          返回设备
        </Button>}
      />
      <div className="devices-workspace-nav">
        <Tabs
          items={[
            { id: "apps", label: "App 管理" },
            { id: "control", label: "手工控制" },
            { id: "inspector", label: "检查器" },
            { id: "recording", label: "录制" },
          ]}
          value={workspaceView}
          onChange={id => setWorkspaceView(id as View)}
        />
      </div>
      <div className="devices-workspace">
        {workspaceView === "apps"
          ? <AppManagement key={selected.deviceId} device={selected} online={online} />
          : <DeviceCard
              key={workspace + ":" + selected.deviceId}
              device={selected}
              preparation={selectedPreparation}
              manualHold={manualHolds.find(item =>
                item.workspaceId === workspace &&
                item.deviceId === selected.deviceId &&
                item.holdId === selected.holdId)}
              workspace={workspace}
              online={online}
              perform={perform}
              onDraft={openDraft}
              workspaceView={workspaceView}
              setupRequest={setupRequest}
              wirelessConnection={handoff?.device.deviceId === selected.deviceId ? handoff : undefined}
            />}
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
          setWorkspaceView("control");
          setSetupRequest(value => value + 1);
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
          <StatusDot tone={deviceDisplay(detailDevice, detailPreparation).tone} label={deviceDisplay(detailDevice, detailPreparation).word} />
        </div>
        <p className="devices-note">{deviceDisplay(detailDevice, detailPreparation).detail}</p>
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
          <Button variant="ghost" size="sm" onClick={() => { setDetailId(""); setPage("network"); }}>打开抓包</Button>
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
    <PageHeader title="设备" description="接入、准备和管理设备。"
      actions={<>
        <Menu
          ariaLabel="更多设备操作"
          trigger={<><MoreHorizontal size={16} strokeWidth={1.75} /><span>更多</span></>}
          items={[
            { label: "刷新设备", disabledReason: online ? undefined : "引擎未连接", onSelect: () => void perform(() => call("device.list", workspace, { refresh: true }), "设备列表已刷新。") },
            { label: tab === "list" ? "设备墙" : "列表", onSelect: () => setTab(tab === "list" ? "wall" : "list") },
          ]}
        />
        <Button variant="primary" icon={<Plus size={16} strokeWidth={1.75} />} onClick={() => openAdd("usb")}>添加设备</Button>
      </>}
    />

    <Tabs items={[{ id: "list", label: "列表", count: visibleDevices.length }, { id: "wall", label: "设备墙" }]}
      value={tab} onChange={id => setTab(id as "list" | "wall")} />

    {!online || !visibleDevices.length
      ? <EmptyState
          icon={<Smartphone size={32} strokeWidth={1.75} />}
          title="还没有设备"
          description="用 USB 连上手机或启动模拟器，会自动出现在这里。"
          action={<Button onClick={() => openAdd("wireless")}>无线连接</Button>}
        />
      : tab === "list"
        ? <div className="devices-grid">
            {visibleDevices.map(device => {
              const preparation = preparations.find(item => item.preparationId === device.preparationId);
              const display = deviceDisplay(device, preparation);
              const hold = manualHoldFor(device);
              return <article className="devices-card" key={device.deviceId} data-device-id={device.deviceId}
                onClick={() => openDetail(device)}>
                <div className="devices-card-thumb"><PlatformGlyph platform={device.platform} /></div>
                <div className="devices-card-main">
                  <div className="devices-card-top">
                    <div className="devices-card-heading">
                      <h3>{deviceLabel(device)}</h3>
                      <p>{platformNames[device.platform]} · {deviceKinds[device.kind]}{device.osVersion ? ` · ${device.osVersion}` : ""}</p>
                    </div>
                    <div className="devices-card-menu" onClick={event => event.stopPropagation()}>
                      <Menu
                        ariaLabel={`${deviceLabel(device)} 的更多操作`}
                        trigger={<MoreHorizontal size={16} strokeWidth={1.75} />}
                        items={[
                          { label: "安装 App", disabledReason: online ? undefined : "引擎未连接", onSelect: () => openDetail(device, "apps") },
                          { label: "录制", disabledReason: online ? undefined : "引擎未连接", onSelect: () => openWorkspace(device, "recording") },
                          { label: "改名…", disabledReason: workspace ? undefined : "先选择工作区", onSelect: () => openRename(device) },
                          {
                            label: "断开",
                            danger: true,
                            disabledReason: hold ? undefined : device.holdId ? "设备正在被占用" : "设备未被控制",
                            onSelect: () => void disconnect(device),
                          },
                          { label: "诊断", onSelect: () => openDetail(device, "diagnostics") },
                        ]}
                      />
                    </div>
                  </div>
                  <StatusDot tone={display.tone} label={display.word} />
                  <DeviceProxyLine device={device} compact />
                  <div className="devices-card-actions">
                    <Button size="sm" variant="secondary" onClick={event => {
                      event.stopPropagation();
                      primary(device, display);
                    }}>{display.action === "prepare" ? "准备" : display.action === "inspect" ? "检查界面" : display.action === "run" ? "查看运行" : "诊断"}</Button>
                  </div>
                </div>
              </article>;
            })}
          </div>
        : <div className="devices-wall">
            <div className="devices-wall-bar">
              <span className="devices-note">{previewing.size ? `正在预览 ${previewing.size} 台设备` : "按需打开设备画面；预览不是操作结果。"}</span>
              <Button variant="ghost" size="sm" icon={<RefreshCw size={16} strokeWidth={1.75} />}
                disabled={!online || !workspace}
                onClick={() => setPreviewing(previewing.size ? new Set() : new Set(visibleDevices.filter(canObserve).map(device => device.deviceId)))}>
                {previewing.size ? "停止全部预览" : "全部预览"}
              </Button>
            </div>
            <div className="devices-wall-grid">
              {visibleDevices.map(device => {
                const preparation = preparations.find(item => item.preparationId === device.preparationId);
                const display = deviceDisplay(device, preparation);
                const preview = previewing.has(device.deviceId);
                return <article className="devices-wall-card" key={device.deviceId}>
                  <div className="devices-wall-head">
                    <div>
                      <h3>{deviceLabel(device)}</h3>
                      <p>{platformNames[device.platform]} · {deviceKinds[device.kind]}</p>
                    </div>
                    <StatusDot tone={display.tone} label={display.word} />
                  </div>
                  <div className="devices-wall-frame">
                    <div className="phone-frame devices-wall-device">
                      {preview && online && workspace && canObserve(device)
                        ? <Preview workspace={workspace} deviceId={device.deviceId}
                            mode={device.capabilities["preview.h264"]?.status === "available" ? "h264" : "screenshots"}
                            close={() => togglePreview(device, false)} />
                        : <div className="devices-wall-placeholder">
                            <small>{canObserve(device) ? "预览未开启" : "此设备暂不支持预览"}</small>
                          </div>}
                    </div>
                  </div>
                  <p className="devices-device-caption">
                    {deviceLabel(device)} · {preview ? "实时画面" : canObserve(device) ? "等待预览" : "暂不支持预览"}
                  </p>
                  <div className="devices-wall-actions">
                    <Button size="sm" variant="secondary" disabled={!online || !workspace || !canObserve(device)}
                      onClick={() => togglePreview(device)}>{preview ? "停止预览" : "开始预览"}</Button>
                    <Button size="sm" variant="ghost" onClick={() => openDetail(device)}>详情</Button>
                  </div>
                </article>;
              })}
            </div>
          </div>}

    {addDrawer}
    {detailDrawer}

    <Dialog open={!!renameTarget} onClose={() => setRenameTarget(null)} title="重命名设备"
      footer={<>
        <Button size="sm" onClick={() => setRenameTarget(null)}>取消</Button>
        <Button size="sm" disabled={!renameValue.trim()} onClick={() => void saveAlias()}>保存</Button>
      </>}>
      <Field label="名称" hint="显示在设备卡片和设备选择中。">
        <input className="devices-control" autoFocus value={renameValue}
          onChange={event => setRenameValue(event.target.value)} />
      </Field>
    </Dialog>
  </div>;
}
