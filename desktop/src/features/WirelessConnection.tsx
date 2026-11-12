import { useEffect, useRef, useState } from "react";
import { call, readOriginalRequest, requestReference, requestResultUnconfirmed, StudioError } from "../bridge";
import type { StudioRequestReference } from "../bridge";
import type { WirelessDiscovery, WirelessPairResult, WirelessConnectResult } from "../generated/protocol";
import { useStudio } from "../StudioContext";

type Platform = WirelessDiscovery["platform"];
type Action = "pair" | "connect";
type Pending = { platform: Platform; action: Action; target: string; reference: StudioRequestReference };
type Receipt = WirelessPairResult | WirelessConnectResult;
const names = { android: "Android", ios: "iOS", harmony: "HarmonyOS" };
const transportNames = { usb: "USB", network: "网络", local: "本机", unknown: "待确认" };
const kindNames = { pairing_service: "配对服务", connect_service: "连接服务", legacy_service: "旧式调试广播", device: "设备" };

function uncertain(error: unknown): boolean {
  if (requestResultUnconfirmed(error)) return true;
  return error instanceof StudioError && !!error.data && typeof error.data === "object" &&
    "settlement" in error.data && error.data.settlement === "effects_unknown";
}

function confirmedReceipt(value: unknown, original: Pending): Receipt {
  function unconfirmed(message: string): never {
    throw new StudioError("WIRELESS_RECEIPT_UNCONFIRMED", message, { settlement: "effects_unknown" }, original.reference);
  }
  if (!value || typeof value !== "object" || !("platform" in value) || value.platform !== original.platform ||
      !("target" in value) || value.target !== original.target || !("checkedAt" in value) || typeof value.checkedAt !== "string" ||
      !("stage" in value) || value.stage !== (original.action === "pair" ? "paired" : "debug_connected"))
    unconfirmed("原请求回执的平台、目标或阶段未确认；保留原请求。");
  if (original.action === "pair" && original.platform === "harmony")
    unconfirmed("HarmonyOS 不使用单独配对请求；保留原请求。");
  if (original.action === "connect" && (!("transport" in value) || value.transport !== "network" ||
      !("device" in value) || !value.device || typeof value.device !== "object" ||
      !("platform" in value.device) || value.device.platform !== original.platform ||
      !("deviceId" in value.device) || typeof value.device.deviceId !== "string" || !value.device.deviceId))
    unconfirmed("无线载体与设备身份未确认；保留原请求，不能视为无线已连接。");
  return value as Receipt;
}

export function WirelessConnection() {
  const { workspace, online, busy: studioBusy, perform } = useStudio();
  const [platform, setPlatform] = useState<Platform>("android");
  const [discovery, setDiscovery] = useState<WirelessDiscovery | null>(null);
  const [targets, setTargets] = useState<Record<Platform, { pair: string; connect: string }>>({
    android: { pair: "", connect: "" }, ios: { pair: "", connect: "" }, harmony: { pair: "", connect: "" },
  });
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [pending, setPending] = useState<Pending | null>(null);
  const [receipt, setReceipt] = useState<Receipt | null>(null);
  const [error, setError] = useState("");
  const active = useRef(false);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  const disabled = !workspace || !online || studioBusy || busy;
  const pairTarget = targets[platform].pair;
  const connectTarget = targets[platform].connect;
  const currentDiscovery = discovery?.platform === platform ? discovery : null;

  function selectTarget(action: Action, target: string) {
    setTargets(previous => ({ ...previous, [platform]: { ...previous[platform], [action]: target } }));
  }

  async function discover() {
    if (disabled || active.current) return;
    const selected = platform;
    active.current = true;
    setBusy(true);
    setError("");
    try {
      const result = await call("device.wireless.discover", workspace, { platform: selected });
      if (result.platform !== selected) throw new Error("发现结果不属于所选平台");
      if (mounted.current) setDiscovery(result);
    } catch (reason) {
      if (mounted.current) setError(reason instanceof Error ? reason.message : "无线发现失败");
    } finally {
      active.current = false;
      if (mounted.current) setBusy(false);
    }
  }

  function accept(value: unknown, original: Pending) {
    const confirmed = confirmedReceipt(value, original);
    setReceipt(confirmed);
    setPending(null);
  }

  async function submit(action: Action) {
    if (disabled || pending || active.current || action === "pair" && platform === "harmony") return;
    const target = (action === "pair" ? pairTarget : connectTarget).trim();
    if (!target || action === "pair" && platform === "android" && !/^[0-9]{6}$/.test(code)) return;
    const reference = requestReference(`device.wireless.${action}`, workspace);
    const original: Pending = { platform, action, target, reference };
    const pairCode = code;
    // The code belongs only to this invocation; original-request reads never resend it.
    setCode("");
    setPending(original);
    setBusy(true);
    setError("");
    setReceipt(null);
    active.current = true;
    try {
      await perform(async () => {
        try {
          const result = action === "connect"
            ? await call("device.wireless.connect", workspace, { platform: original.platform, target }, reference.requestId)
            : original.platform === "android"
              ? await call("device.wireless.pair", workspace, { platform: "android", target, pairCode }, reference.requestId)
              : await call("device.wireless.pair", workspace, { platform: "ios", target }, reference.requestId);
          if (mounted.current) accept(result, original);
        } catch (reason) {
          if (mounted.current) {
            if (!uncertain(reason)) setPending(null);
            setError(reason instanceof Error ? reason.message : "原请求结果未确认");
          }
          throw reason;
        }
      });
    } finally {
      active.current = false;
      if (mounted.current) setBusy(false);
    }
  }

  async function readReceipt() {
    if (disabled || !pending || active.current) return;
    const original = pending;
    active.current = true;
    setBusy(true);
    setError("");
    try {
      await perform(async () => {
        try {
          const response = await readOriginalRequest(original.reference);
          if (response.error?.code) throw new StudioError(response.error.code, response.error.message, response.error.data, original.reference);
          if (mounted.current) accept(response.result, original);
        } catch (reason) {
          if (mounted.current) {
            if (!uncertain(reason)) setPending(null);
            setError(reason instanceof Error ? reason.message : "原请求结果未确认");
          }
          throw reason;
        }
      });
    } finally {
      active.current = false;
      if (mounted.current) setBusy(false);
    }
  }

  return <details className="panel">
    <summary>接入无线调试设备</summary>
    <p>先完成系统调试配对，再核对无线载体。Vilox Agent 的准备与控制会话在设备工作区单独进行。</p>
    <label>设备平台<select value={platform} disabled={busy} onChange={event => {
      setPlatform(event.target.value as Platform);
      setCode("");
      setError("");
    }}>
      <option value="android">Android</option><option value="ios">iOS</option><option value="harmony">HarmonyOS</option>
    </select></label>
    {platform === "android" && <>
      <p>Android 11+：电脑与手机连接同一网络，在手机「开发者选项 → 无线调试」开启服务。首次系统配对无需 USB 或 Agent。</p>
      <p className="muted">配对端口与连接端口不同；六位配对码来自手机「使用配对码配对设备」。</p>
    </>}
    {platform === "ios" && <>
      <p>iPhone/iPad：先解锁设备并完成 Apple 信任配对，按系统提示确认；无线使用还需开启 Apple 的网络连接并连接同一网络，首次设置可能需要 USB。</p>
      <p className="muted">USB 可见或已配对只证明对应阶段，不能证明无线已通。无线连接仅在系统确认网络载体后成功。</p>
    </>}
    {platform === "harmony" && <>
      <p>HarmonyOS：手机必须已经提供 HDC 无线调试端点，电脑与手机网络可达。填写或选择该端点后连接。</p>
      <p className="muted">这里不提供单独配对按钮，也不会切换 HDC 模式或重启手机调试服务。</p>
    </>}
    <button type="button" disabled={disabled} onClick={() => void discover()}>发现 {names[platform]} 调试目标</button>
    {currentDiscovery && <>
      <p className="muted">最近发现：{currentDiscovery.checkedAt}。候选和广播本身不证明无线连接或 Agent 控制已就绪。</p>
      {!currentDiscovery.candidates.length && <p>本次未发现目标；可填写系统提供的{platform === "ios" ? "设备标识" : "IP:端口"}。</p>}
      <ul>{currentDiscovery.candidates.map((candidate, index) => <li key={candidate.kind + ":" + candidate.target + ":" + index}>
        {kindNames[candidate.kind]} · <code>{candidate.target}</code>{candidate.name && ` · ${candidate.name}`} · {transportNames[candidate.transport]}
        {candidate.pairingState && ` · 系统配对：${{ paired: "已配对", unpaired: "未配对", unknown: "待确认" }[candidate.pairingState]}`}
        {candidate.connectionState && ` · 调试载体：${{ connected: "已连接", disconnected: "未连接", unknown: "待确认" }[candidate.connectionState]}`}
        {candidate.kind !== "legacy_service" && <span className="actions">
          {platform !== "harmony" && candidate.kind !== "connect_service" && <button type="button" disabled={disabled || !!pending}
            onClick={() => selectTarget("pair", candidate.target)}>选择配对目标</button>}
          {candidate.kind !== "pairing_service" && (platform !== "harmony" || candidate.transport === "network") && <button type="button" disabled={disabled || !!pending}
            onClick={() => selectTarget("connect", candidate.target)}>选择连接目标</button>}
        </span>}
        {platform === "harmony" && candidate.transport !== "network" && <span className="muted"> · 请在手机开启 HDC 无线端点，再填写 IP:端口。</span>}
      </li>)}</ul>
    </>}
    {platform !== "harmony" && <>
      <div className="form-grid">
        <label>{platform === "android" ? "配对地址" : "Apple 配对目标"}<input value={pairTarget}
          placeholder={platform === "android" ? "手机配对页中的 IP:端口" : "发现列表中的精确设备标识"}
          disabled={disabled || !!pending} onChange={event => selectTarget("pair", event.target.value)} /></label>
        {platform === "android" && <label>六位配对码<input type="password" inputMode="numeric" autoComplete="off" maxLength={6}
          value={code} disabled={disabled || !!pending} onChange={event => setCode(event.target.value)} /></label>}
      </div>
      <button type="button" disabled={disabled || !!pending || !pairTarget.trim() || platform === "android" && !/^[0-9]{6}$/.test(code)}
        onClick={() => void submit("pair")}>{platform === "android" ? "确认 ADB 配对" : "发起 Apple 配对并在设备上确认"}</button>
    </>}
    <label>{platform === "ios" ? "无线设备目标" : "无线连接地址"}<input value={connectTarget}
      placeholder={platform === "ios" ? "发现列表中的精确设备标识" : platform === "android" ? "手机无线调试主页中的 IP:端口" : "手机已启用的 HDC 无线 IP:端口"}
      disabled={disabled || !!pending} onChange={event => selectTarget("connect", event.target.value)} /></label>
    <button type="button" disabled={disabled || !!pending || !connectTarget.trim()} onClick={() => void submit("connect")}>连接并核对无线载体</button>
    {pending && <div role="status" className="warning-text">
      <p>{names[pending.platform]} 原{pending.action === "pair" ? "系统配对" : "无线连接"}请求：<code>{pending.reference.requestId}</code> · <code>{pending.target}</code>。</p>
      <p>{busy ? "正在等待原请求与系统确认。" : "结果尚未确认；请核对系统提示并查询原回执。"}切换平台保留此请求，不重新派发。</p>
      <button type="button" disabled={disabled} onClick={() => void readReceipt()}>查询原请求回执</button>
    </div>}
    {receipt && <div role="status">
      <p>{names[receipt.platform]} · {receipt.stage === "paired" ? "系统配对已确认" : "无线调试载体已确认"} · <code>{receipt.target}</code> · {receipt.checkedAt}</p>
      {receipt.stage === "paired" ? <p>连接阶段需另行核对。{receipt.pairingIdentity && <>配对身份：<code>{receipt.pairingIdentity}</code>。</>}</p>
        : <p>网络载体 · 设备 <code>{receipt.device.deviceId}</code> 已合并到清单；Agent 控制仍需单独准备。</p>}
    </div>}
    {error && <p role="alert" className="warning-text">{error}</p>}
  </details>;
}
