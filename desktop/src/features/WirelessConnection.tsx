import { useEffect, useRef, useState } from "react";
import { call, openDeviceHub, StudioError } from "../bridge";
import type { WirelessDiscovery, WirelessPairResult, WirelessConnectResult } from "../generated/protocol";
import { useStudio } from "../StudioContext";
import { Badge, Banner, Button, Field, type BadgeTone } from "../ui";
import { deviceToast } from "./Devices";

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
    return "手机尚未授权此 HDC 连接。请解锁手机，在系统信任提示中确认后刷新发现。";
  return reason instanceof Error ? reason.message : "连接失败。";
}

function confirmedReceipt(value: unknown, original: Pending): Receipt {
  function unconfirmed(message: string): never {
    throw new StudioError("WIRELESS_RECEIPT_UNCONFIRMED", message);
  }
  if (!value || typeof value !== "object" || !("platform" in value) || value.platform !== original.platform ||
      !("target" in value) || value.target !== original.target || !("checkedAt" in value) || typeof value.checkedAt !== "string" ||
      !("stage" in value) || value.stage !== (original.action === "pair" ? "paired" : "debug_connected"))
    unconfirmed("连接结果的平台、目标或阶段不一致。");
  if (original.action === "pair" && original.platform === "harmony")
    unconfirmed("HarmonyOS 不使用单独配对请求。");
  if (original.action === "connect" && (!("transport" in value) || value.transport !== "network" ||
      !("device" in value) || !value.device || typeof value.device !== "object" ||
      !("platform" in value.device) || value.device.platform !== original.platform ||
      !("deviceId" in value.device) || typeof value.device.deviceId !== "string" || !value.device.deviceId))
    unconfirmed("无线连接与设备身份未确认；保留原请求，不能视为已连接。");
  return value as Receipt;
}

function pairingTone(candidate: Candidate): BadgeTone {
  return candidate.pairingState === "paired" ? "ok" : candidate.pairingState === "unpaired" ? "warn" : "muted";
}

function pairingLabel(platform: Platform, candidate: Candidate): string {
  if (!candidate.pairingState) return "";
  if (platform === "harmony") return candidate.pairingState === "paired" ? "已授权" : candidate.pairingState === "unpaired" ? "未授权" : "授权待确认";
  return candidate.pairingState === "paired" ? "已配对" : candidate.pairingState === "unpaired" ? "未配对" : "配对待确认";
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
  const pairedCandidate = currentDiscovery?.candidates.some(candidate => candidate.pairingState === "paired") ?? false;
  const hasConnectTarget = Boolean(connectTarget);
  const step1Done = Boolean(currentDiscovery);
  const step2Done = platform === "android"
    ? receipt?.stage === "paired" || pairedCandidate || hasConnectTarget
    : platform === "ios"
      ? hasConnectTarget
      : hasConnectTarget;
  const step3Done = receipt?.stage === "debug_connected";
  const currentStep = step3Done || hasConnectTarget ? 3 : !currentDiscovery ? 1 : step2Done || pairTarget ? 2 : 1;

  async function openAppleSetup() {
    if (busy || active.current) return;
    setBusy(true);
    setError("");
    try {
      await openDeviceHub();
      if (mounted.current) setHandoff("已提交打开 Device Hub；完成 Apple 提示后回到这里刷新。");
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
    deviceToast(confirmed.stage === "paired" ? "配对已确认" : "无线连接已确认");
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

  async function submit(action: Action, targetOverride?: string) {
    if (disabled || active.current || action === "pair" && platform === "harmony") return;
    const target = (targetOverride ?? (action === "pair" ? pairTarget : connectTarget)).trim();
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

  const systemSummary = platform === "android"
    ? "在设置里打开开发者选项和无线调试，电脑与手机连同一 Wi-Fi。"
    : platform === "ios"
      ? "在 Xcode Device Hub 完成配对、开发者模式与设备信任。"
      : "在设置里打开开发者选项和无线调试，电脑与手机连同一 Wi-Fi。";
  const iosSetup = <>
    <Field label="已登记设备的系统版本">
      <select className="devices-control" value={iosDevice?.deviceId ?? ""} disabled={busy} onChange={event => setIOSDeviceId(event.target.value)}>
        <option value="">设备或系统版本尚未确认</option>
        {devices.filter(device => device.platform === "ios" && device.kind === "physical").map(device =>
          <option key={device.deviceId} value={device.deviceId}>{device.alias || device.model || device.deviceId} · iOS {device.osVersion || "版本待确认"}</option>)}
      </select>
    </Field>
    <p>{(iosMajor && Number(iosMajor) < 27) ? "iOS 27 以下：先用 USB 连接并信任电脑，再在 Device Hub 完成配对。" : "iOS 27+：在 Device Hub 点 +，选择 Pair Nearby Device…"}</p>
    <Button size="sm" disabled={busy} onClick={() => void openAppleSetup()}>打开 Device Hub</Button>
    {handoff && <p className="devices-note" role="status">{handoff}</p>}
  </>;

  return <div className="devices-add-wireless">
    <div className="devices-add-platform">
      <Field label="平台">
        <select className="devices-control" value={platform} disabled={busy} onChange={event => {
          setPlatform(event.target.value as Platform);
          setCode("");
          setError("");
        }}>
          <option value="android">Android</option><option value="ios">iOS</option><option value="harmony">HarmonyOS</option>
        </select>
      </Field>
      <Button size="sm" disabled={discoveryDisabled} onClick={() => void discover()}>
        {busy ? "正在等待请求" : `刷新 ${names[platform]} 发现`}
      </Button>
    </div>

    <ol className="wireless-steps" aria-label="无线连接步骤">
      <li className={"wireless-step" + (currentStep === 1 ? " is-current" : "")}>
        <div className="wireless-step-head">
          <span className="wireless-step-number" aria-hidden="true">1</span>
          <strong>打开无线调试</strong>
          <span className="wireless-step-state">{step1Done || currentStep > 1 ? "✓ 已完成" : "待完成"}</span>
        </div>
        {currentStep === 1 && <div className="wireless-step-body">
          <p>{systemSummary}</p>
          {platform === "ios" && iosSetup}
          {platform !== "ios" && <Button size="sm" disabled={discoveryDisabled} onClick={() => void discover()}>刷新发现</Button>}
        </div>}
      </li>
      <li className={"wireless-step" + (currentStep === 2 ? " is-current" : "")}>
        <div className="wireless-step-head">
          <span className="wireless-step-number" aria-hidden="true">2</span>
          <strong>{platform === "harmony" ? "在手机上授权" : "配对设备"}</strong>
          <span className="wireless-step-state">{step2Done ? "✓ 已完成" : "待完成"}</span>
        </div>
        {currentStep === 2 && <div className="wireless-step-body">
          {platform === "android" && <>
            <p>配对目标：{pairTarget ? <code>{pairTarget}</code> : "在下方发现的设备里点“配对”。"}</p>
            <div className="wireless-inline-field">
              <Field label="六位配对码">
                <input className="devices-control" type="password" inputMode="numeric" autoComplete="off" maxLength={6}
                  value={code} disabled={disabled} onChange={event => setCode(event.target.value)} />
              </Field>
              <Button size="sm" disabled={disabled || !pairTarget || !/^[0-9]{6}$/.test(code)}
                onClick={() => void submit("pair")}>确认配对</Button>
            </div>
          </>}
          {platform === "ios" && <>
            <p>在 Device Hub 完成 Apple 配对和信任；目标：{pairTarget ? <code>{pairTarget}</code> : "等待 Apple 发现设备"}。</p>
            {iosSetup}
            <Button size="sm" disabled={disabled || !pairTarget} onClick={() => void submit("pair")}>发起 Apple 配对</Button>
          </>}
          {platform === "harmony" && <>
            <p>保持手机解锁，在系统提示中允许这台电脑调试。</p>
            <Button size="sm" disabled={discoveryDisabled} onClick={() => void discover()}>刷新 HDC 授权</Button>
          </>}
        </div>}
      </li>
      <li className={"wireless-step" + (currentStep === 3 ? " is-current" : "")}>
        <div className="wireless-step-head">
          <span className="wireless-step-number" aria-hidden="true">3</span>
          <strong>连接设备</strong>
          <span className="wireless-step-state">{step3Done ? "✓ 已完成" : "待完成"}</span>
        </div>
        {currentStep === 3 && <div className="wireless-step-body">
          <p>连接目标：{connectTarget ? <code>{connectTarget}</code> : "在下方发现的设备里点“连接”。"}</p>
          <Button size="sm" disabled={disabled || !connectTarget} onClick={() => void submit("connect")}>
            {platform === "ios" ? "核对 Apple 无线连接" : "连接并核对设备"}
          </Button>
          {receipt?.stage === "paired" && <p className="devices-note">系统配对已确认，连接阶段需另行核对。</p>}
        </div>}
      </li>
    </ol>

    <section className="wireless-discovery" aria-label="发现的设备">
      <div className="devices-section-head">
        <div>
          <h3>发现的设备</h3>
          <p>{currentDiscovery ? `最近发现 ${currentDiscovery.checkedAt}` : "联网后会自动发现；也可以手动刷新。"}</p>
        </div>
      </div>
      {!currentDiscovery && <p className="devices-note">尚未读取本平台的无线发现结果。</p>}
      {currentDiscovery && !currentDiscovery.candidates.length && <p className="devices-note">
        本次没有发现目标。{platform === "ios" ? "请在 Device Hub 完成 Apple 设置后刷新。" : "核对手机无线调试与 Wi-Fi 后刷新。"}
      </p>}
      {!!currentDiscovery?.candidates.length && <ul className="wireless-candidates">
        {currentDiscovery.candidates.map((candidate, index) => {
          const canConnect = compatibleCandidate(platform, "connect", candidate);
          const canPair = compatibleCandidate(platform, "pair", candidate);
          return <li key={candidate.kind + ":" + candidate.target + ":" + index} className="wireless-candidate">
            <div className="wireless-candidate-copy">
              <strong>{candidate.name || candidate.target}</strong>
              <span>{kindNames[candidate.kind]} · <code>{candidate.target}</code> · {transportNames[candidate.transport]}</span>
              <span className="wireless-candidate-badges">
                {candidate.pairingState && <Badge tone={pairingTone(candidate)}>{pairingLabel(platform, candidate)}</Badge>}
                {candidate.connectionState && <Badge tone={candidate.connectionState === "connected" ? "ok" : candidate.connectionState === "disconnected" ? "muted" : "muted"}>
                  {{ connected: "已连接", disconnected: "未连接", unknown: "连接待确认" }[candidate.connectionState]}
                </Badge>}
              </span>
            </div>
            <div className="wireless-candidate-actions">
              {canPair && <Button size="sm" variant="secondary" disabled={disabled}
                aria-pressed={pairTarget === candidate.target}
                onClick={() => selectTarget("pair", candidate.target)}>配对</Button>}
              {canConnect && <Button size="sm" variant="secondary" disabled={disabled}
                aria-pressed={connectTarget === candidate.target}
                onClick={() => {
                  selectTarget("connect", candidate.target);
                  void submit("connect", candidate.target);
                }}>连接</Button>}
            </div>
          </li>;
        })}
      </ul>}
    </section>

    {receipt && <div className="wireless-receipt" role="status">
      <Badge tone={receipt.stage === "paired" ? "info" : "ok"}>{receipt.stage === "paired" ? "已配对" : "无线已连接"}</Badge>
      <span>{names[receipt.platform]} · <code>{receipt.target}</code> · {receipt.checkedAt}</span>
      {receipt.stage === "debug_connected" && <Button size="sm" variant="secondary" disabled={disabled}
        onClick={() => onOpenDevice(receipt)}>打开设备</Button>}
    </div>}
    {error && <Banner tone="err">{error}</Banner>}
  </div>;
}
