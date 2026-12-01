import { useEffect, useRef, useState } from "react";
import { call, openDeviceHub, StudioError } from "../bridge";
import type { WirelessDiscovery, WirelessPairResult, WirelessConnectResult } from "../generated/protocol";
import { useStudio } from "../StudioContext";

type Platform = WirelessDiscovery["platform"];
type Action = "pair" | "connect";
type Pending = { platform: Platform; action: Action; target: string };
type Receipt = WirelessPairResult | WirelessConnectResult;
type Candidate = WirelessDiscovery["candidates"][number];
type Selection = { target: string; source: "automatic" | "candidate" };
type View = { workspace: string; platform: Platform; visit: number };
const names = { android: "Android", ios: "iOS", harmony: "HarmonyOS" };
const transportNames = { usb: "USB", network: "网络", local: "本机", unknown: "待确认" };
const kindNames = { pairing_service: "配对服务", connect_service: "连接服务", legacy_service: "旧式调试广播", device: "设备" };

function compatibleCandidate(platform: Platform, action: Action, candidate: Candidate): boolean {
  if (platform === "android")
    return candidate.transport === "network" && candidate.kind === (action === "pair" ? "pairing_service" : "connect_service");
  if (platform === "ios")
    return candidate.kind === "device" && (action === "pair" ? candidate.pairingState !== "paired"
      : candidate.transport === "network" && candidate.connectionState === "connected" && candidate.pairingState === "paired");
  return action === "connect" && candidate.transport === "network" &&
    (candidate.kind === "device" || candidate.kind === "connect_service");
}

function availableTargets(discovery: WirelessDiscovery, action: Action): string[] {
  return [...new Set(discovery.candidates.filter(candidate => compatibleCandidate(discovery.platform, action, candidate))
    .map(candidate => candidate.target))];
}

function refreshSelection(selection: Selection, targets: string[]): Selection {
  if (selection.source === "candidate" && targets.includes(selection.target)) return selection;
  return { target: targets.length === 1 ? targets[0] : "", source: "automatic" };
}

function requestErrorMessage(reason: unknown): string {
  if (reason instanceof StudioError && reason.code === "HARMONY_WIRELESS_AUTHORIZATION_REQUIRED")
    return "手机尚未授权此 HDC 连接。请解锁手机，在系统信任提示中确认后，点击“刷新 HarmonyOS 发现”核对当前状态。";
  return reason instanceof Error ? reason.message : "连接失败。";
}

function confirmedReceipt(value: unknown, original: Pending): Receipt {
  function unconfirmed(message: string): never {
    throw new StudioError("WIRELESS_RECEIPT_UNCONFIRMED", message);
  }
  if (!value || typeof value !== "object" || !("platform" in value) || value.platform !== original.platform ||
      !("target" in value) || value.target !== original.target || !("checkedAt" in value) || typeof value.checkedAt !== "string" ||
      !("stage" in value) || value.stage !== (original.action === "pair" ? "paired" : "debug_connected"))
    unconfirmed("连接回执的平台、目标或阶段不一致。");
  if (original.action === "pair" && original.platform === "harmony")
    unconfirmed("HarmonyOS 不使用单独配对请求。");
  if (original.action === "connect" && (!("transport" in value) || value.transport !== "network" ||
      !("device" in value) || !value.device || typeof value.device !== "object" ||
      !("platform" in value.device) || value.device.platform !== original.platform ||
      !("deviceId" in value.device) || typeof value.device.deviceId !== "string" || !value.device.deviceId))
    unconfirmed("无线载体与设备身份未确认；保留原请求，不能视为无线已连接。");
  return value as Receipt;
}

export function WirelessConnection({ onOpenDevice }: { onOpenDevice: (connection: WirelessConnectResult) => void }) {
  const { workspace, devices, selectedDeviceId, online, busy: studioBusy, perform } = useStudio();
  const [platform, setPlatform] = useState<Platform>("android");
  const [discovery, setDiscovery] = useState<{ view: View; result: WirelessDiscovery } | null>(null);
  const [targets, setTargets] = useState<Record<Platform, Record<Action, Selection>>>({
    android: { pair: { target: "", source: "automatic" }, connect: { target: "", source: "automatic" } },
    ios: { pair: { target: "", source: "automatic" }, connect: { target: "", source: "automatic" } },
    harmony: { pair: { target: "", source: "automatic" }, connect: { target: "", source: "automatic" } },
  });
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [receipt, setReceipt] = useState<Receipt | null>(null);
  const [error, setError] = useState("");
  const [handoff, setHandoff] = useState("");
  const [iosDeviceId, setIOSDeviceId] = useState(selectedDeviceId);
  const active = useRef(false);
  const mounted = useRef(true);
  const currentView = useRef<View>({ workspace, platform, visit: 0 });
  if (currentView.current.workspace !== workspace || currentView.current.platform !== platform)
    currentView.current = { workspace, platform, visit: currentView.current.visit + 1 };
  const visit = currentView.current.visit;
  const automaticDiscoveryVisit = useRef<number | null>(null);
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  const discoveryDisabled = !online || studioBusy || busy;
  const disabled = discoveryDisabled || !workspace;
  const currentDiscovery = discovery?.view.workspace === workspace && discovery.view.platform === platform &&
    discovery.view.visit === visit ? discovery.result : null;
  function selectedTarget(action: Action): string {
    const selection = targets[platform][action];
    return currentDiscovery && availableTargets(currentDiscovery, action).includes(selection.target) ? selection.target : "";
  }
  const pairTarget = selectedTarget("pair");
  const connectTarget = selectedTarget("connect");
  const iosDevice = devices.find(device => device.deviceId === iosDeviceId && device.platform === "ios" && device.kind === "physical");
  const iosMajor = iosDevice?.osVersion?.match(/^(\d+)(?:\.|$)/)?.[1];

  async function openAppleSetup() {
    if (busy || active.current) return;
    setBusy(true);
    setError("");
    try {
      await openDeviceHub();
      if (mounted.current) setHandoff("已向系统提交打开当前 Xcode 的 Device Hub。请完成 Apple 提示，再回到这里刷新；尚未确认无线连接。");
    } catch (reason) {
      if (mounted.current) setError(reason instanceof Error ? reason.message : "Device Hub 打开结果未确认");
    } finally {
      if (mounted.current) setBusy(false);
    }
  }

  function isCurrent(view: View): boolean {
    return mounted.current && currentView.current.workspace === view.workspace && currentView.current.platform === view.platform &&
      currentView.current.visit === view.visit;
  }

  function selectTarget(action: Action, target: string, source: Selection["source"] = "candidate") {
    setTargets(previous => ({ ...previous, [platform]: { ...previous[platform], [action]: { target, source } } }));
  }

  async function readDiscovery(view: View) {
    const result = await call("device.wireless.discover", view.workspace, { platform: view.platform });
    if (result.platform !== view.platform) throw new Error("发现结果不属于所选平台");
    if (!isCurrent(view)) return;
    setDiscovery({ view, result });
    setTargets(previous => ({ ...previous, [view.platform]: {
      pair: refreshSelection(previous[view.platform].pair, availableTargets(result, "pair")),
      connect: refreshSelection(previous[view.platform].connect, availableTargets(result, "connect")),
    } }));
  }

  async function discover() {
    if (discoveryDisabled || active.current) return;
    const view = currentView.current;
    automaticDiscoveryVisit.current = view.visit;
    active.current = true;
    setBusy(true);
    setError("");
    try {
      await readDiscovery(view);
    } catch (reason) {
      if (isCurrent(view)) setError(reason instanceof Error ? reason.message : "无线发现失败");
    } finally {
      active.current = false;
      if (mounted.current) setBusy(false);
    }
  }

  useEffect(() => {
    if (!discoveryDisabled && !active.current && automaticDiscoveryVisit.current !== visit) void discover();
  }, [workspace, platform, online, studioBusy, busy, visit]);

  async function accept(value: unknown, original: Pending, view: View) {
    const confirmed = confirmedReceipt(value, original);
    setReceipt(confirmed);
    if (confirmed.stage === "paired" && confirmed.platform === "android" && view.platform === "android" && isCurrent(view)) {
      try {
        // A confirmed pair may advertise a different connect endpoint. Read it
        // once; never derive it from the pairing address or dispatch a connect.
        await readDiscovery(view);
      } catch (reason) {
        if (isCurrent(view)) setError(`ADB 配对已确认，但刷新连接服务失败：${reason instanceof Error ? reason.message : "请稍后刷新发现"}`);
      }
    }
  }

  async function submit(action: Action) {
    if (disabled || active.current || action === "pair" && platform === "harmony") return;
    const target = (action === "pair" ? pairTarget : connectTarget).trim();
    if (!target || action === "pair" && platform === "android" && !/^[0-9]{6}$/.test(code)) return;
    const original: Pending = { platform, action, target };
    const view = currentView.current;
    const pairCode = code;
    setCode("");
    setBusy(true);
    setError("");
    setReceipt(null);
    active.current = true;
    try {
      await perform(async () => {
        try {
          const result = action === "connect"
            ? await call("device.wireless.connect", workspace, { platform: original.platform, target })
            : original.platform === "android"
              ? await call("device.wireless.pair", workspace, { platform: "android", target, pairCode })
              : await call("device.wireless.pair", workspace, { platform: "ios", target });
          if (isCurrent(view)) await accept(result, original, view);
        } catch (reason) {
          if (isCurrent(view)) {
            setError(requestErrorMessage(reason));
          }
          throw reason;
        }
      });
    } finally {
      active.current = false;
      if (mounted.current) setBusy(false);
    }
  }


  return <details className="panel" open>
    <summary>接入无线调试设备</summary>
    <p>开启系统无线调试 → 发现并选择设备 → 必要配对与无线连接核对 → 准备或切换 Vilox 执行连接。</p>
    <label>设备平台<select value={platform} disabled={busy} onChange={event => {
      setPlatform(event.target.value as Platform);
      setCode("");
      setError("");
    }}>
      <option value="android">Android</option><option value="ios">iOS</option><option value="harmony">HarmonyOS</option>
    </select></label>
    <h3>1. 完成系统设置</h3>
    {platform === "android" && <>
      <ol><li>确认手机为 Android 11 或更高版本，电脑与手机连接同一 Wi-Fi。</li>
        <li>在手机「设置 → 开发者选项 → 无线调试」开启服务，在下方发现并选择连接目标。</li>
        <li>首次配对时，在手机打开「使用配对码配对设备」，选择发现的配对服务并输入六位码；已配对则直接选择连接服务。</li></ol>
      <p className="muted">通常无需抄写地址。配对服务与连接服务分别发现，不能混用端口；配对确认后会再读取一次连接服务。首次 ADB 配对无需 USB 或 Agent。</p>
    </>}
    {platform === "ios" && <>
      <label>查看已登记设备的系统版本<select value={iosDevice?.deviceId ?? ""} disabled={busy} onChange={event => setIOSDeviceId(event.target.value)}>
        <option value="">设备或系统版本尚未确认</option>{devices.filter(device => device.platform === "ios" && device.kind === "physical").map(device =>
          <option key={device.deviceId} value={device.deviceId}>{device.alias || device.model || device.deviceId} · iOS {device.osVersion || "版本待确认"}</option>)}
      </select></label>
      {iosDevice && <p className="muted">清单所报系统：{iosDevice.osVersion || "待确认"} · 设备 <code>{iosDevice.deviceId}</code>。此选择仅用于设置说明，连接目标仍须从 Apple 发现结果选择。</p>}
      {(!iosMajor || Number(iosMajor) >= 27) && <p>iOS/iPadOS 27+：与 Mac 连接同一 Wi-Fi，在 Xcode 27 的 Device Hub 点击「+ → Pair Nearby Device…」，选择设备类型，按 Apple 提示完成开发者模式、配对和设备上的信任确认。</p>}
      {(!iosMajor || Number(iosMajor) < 27) && <p>早于 iOS/iPadOS 27：先用 USB 连接并解锁，在设备上信任电脑；在 Device Hub 选中设备，完成画面中的配对与开发者模式步骤。</p>}
      <p>完成 Apple 设置后，电脑与设备保持同一支持 IPv6 的 Wi-Fi；回到这里刷新发现，再核对 Apple 报告的实际无线连接。</p>
      <button type="button" disabled={busy} onClick={() => void openAppleSetup()}>打开当前 Xcode 的 Device Hub</button>
      {handoff && <p role="status">{handoff}</p>}
      <p className="muted">也可在 Xcode 选择「Open Developer Tool → Device Hub」。系统配对在 Apple 窗口完成；这里不会生成通用 Apple 配对码。USB 可见或已配对仍需继续核对无线载体。</p>
      <a href="https://developer.apple.com/documentation/xcode/managing-your-simulated-and-physical-devices-in-device-hub" target="_blank" rel="noreferrer">Apple Device Hub 设置说明</a>
    </>}
    {platform === "harmony" && <>
      <ol><li>电脑与手机连接同一 Wi-Fi，在手机「设置 → 系统 → 开发者选项」开启「无线调试」。</li>
        <li>先在下方发现并选择手机网络端点，再点击「连接并核对无线载体」。</li>
        <li>保持手机解锁；若系统弹出「是否信任此设备？」，在手机确认允许这台电脑调试。</li>
        <li>完成手机授权后刷新，核对本次发现的端点与调试状态；没有网络端点时只调整手机无线调试与网络。</li></ol>
      <p className="muted">系统设置由手机确认。此入口不派发可能重启或中断连接的 HDC 模式切换，也没有单独的通用配对码。</p>
      <a href="https://developer.huawei.com/consumer/en/doc/harmonyos-guides/hdc/" target="_blank" rel="noreferrer">HarmonyOS 官方无线调试设置说明</a>
    </>}
    <h3>2. 发现并选择设备</h3>
    <button type="button" disabled={discoveryDisabled} onClick={() => void discover()}>{busy ? "正在等待当前请求" : `刷新 ${names[platform]} 发现`}</button>
    {!currentDiscovery && <p role="status">联网就绪后会自动读取一次本平台发现结果，也可手动刷新；无需先填写地址。</p>}
    {currentDiscovery && <>
      <p className="muted">最近发现：{currentDiscovery.checkedAt}。候选和广播本身不证明无线连接或 Agent 控制已就绪。</p>
      <p className="muted">唯一兼容端点可预选，多个端点请点选。发现和选择均不会自动配对或连接。</p>
      {!currentDiscovery.candidates.length && <p>本次未发现目标。{platform === "ios" ? "请在 Device Hub 完成 Apple 设置后刷新；只能选择 Apple 实际发现的设备。" : "请核对手机无线调试设置与网络后刷新；这里只使用平台实际发现的端点。"}</p>}
      <ul>{currentDiscovery.candidates.map((candidate, index) => <li key={candidate.kind + ":" + candidate.target + ":" + index}>
        {kindNames[candidate.kind]} · <code>{candidate.target}</code>{candidate.name && ` · ${candidate.name}`} · {transportNames[candidate.transport]}
        {candidate.pairingState && ` · ${platform === "harmony" ? "HDC授权" : "系统配对"}：${(platform === "harmony"
          ? { paired: "已授权", unpaired: "未授权", unknown: "待确认" }
          : { paired: "已配对", unpaired: "未配对", unknown: "待确认" })[candidate.pairingState]}`}
        {candidate.connectionState && ` · 调试载体：${{ connected: "已连接", disconnected: "未连接", unknown: "待确认" }[candidate.connectionState]}`}
        <span className="actions">
          {compatibleCandidate(platform, "pair", candidate) && <button type="button" disabled={disabled}
            aria-pressed={pairTarget === candidate.target}
            onClick={() => selectTarget("pair", candidate.target)}>选择配对目标</button>}
          {compatibleCandidate(platform, "connect", candidate) && <button type="button" disabled={disabled}
            aria-pressed={connectTarget === candidate.target}
            onClick={() => selectTarget("connect", candidate.target)}>选择连接目标</button>}
        </span>
        {platform === "ios" && !compatibleCandidate(platform, "connect", candidate) && <span className="muted">
          {candidate.transport === "usb" ? " · 当前为 USB；在 Device Hub 完成网络设置后刷新。" : " · 请完成 Apple 配对与网络设置后刷新，尚未确认无线载体。"}</span>}
        {platform === "harmony" && candidate.transport !== "network" && <span className="muted">{candidate.pairingState === "unpaired"
          ? " · 该目标尚未完成手机授权，未确认无线连接。" : " · 请在手机开启无线调试后刷新，当前候选尚非已确认的手机网络端点。"}</span>}
      </li>)}</ul>
    </>}
    <h3>3. 确认系统配对与无线载体</h3>
    {platform !== "harmony" && <>
      <p>配对目标：{pairTarget ? <code>{pairTarget}</code> : "请从发现列表选择"}。</p>
      {platform === "android" && <label>六位配对码<input type="password" inputMode="numeric" autoComplete="off" maxLength={6}
        value={code} disabled={disabled} onChange={event => setCode(event.target.value)} /></label>}
      <button type="button" disabled={disabled || !pairTarget.trim() || platform === "android" && !/^[0-9]{6}$/.test(code)}
        onClick={() => void submit("pair")}>{platform === "android" ? "确认 ADB 配对" : "发起 Apple 配对并在设备上确认"}</button>
    </>}
    <p>连接目标：{connectTarget ? <code>{connectTarget}</code> : "请从发现列表选择"}。</p>
    <button type="button" disabled={disabled || !connectTarget.trim()} onClick={() => void submit("connect")}>
      {platform === "ios" ? "核对 Apple 当前无线载体" : "连接并核对无线载体"}
    </button>
    {platform === "ios" && <p className="muted">此按钮读取 Apple 当前连接并核对同一硬件；网络连接需先在 Device Hub 完成。</p>}
    {receipt && <div role="status">
      <p>{names[receipt.platform]} · {receipt.stage === "paired" ? "系统配对已确认" : "无线调试载体已确认"} · <code>{receipt.target}</code> · {receipt.checkedAt}</p>
      {receipt.stage === "paired" ? <p>连接阶段需另行核对。{receipt.pairingIdentity && <>配对身份：<code>{receipt.pairingIdentity}</code>。</>}</p>
        : <><p>网络载体 · 设备 <code>{receipt.device.deviceId}</code> 已合并到清单；Agent 控制仍需单独准备或切换。</p>
          <h3>4. 准备或切换此设备的执行连接</h3>
          <button type="button" disabled={disabled} onClick={() => onOpenDevice(receipt)}>打开此设备的接入与原生验证</button>
          <p className="muted">进入后核对当前占用、接入记录及原生控制状态；已有 Android/Harmony 执行连接使用独立的无线切换操作。拔线后的实际操作仍需另行验证。</p></>}
    </div>}
    {error && <p role="alert" className="warning-text">{error}</p>}
  </details>;
}
