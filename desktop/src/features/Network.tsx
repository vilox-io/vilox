import { parseNetworkRules } from "../network-rules";
import { mockStateSelections, reusableRuleRevision, type MockStateChoice } from "../network-state";
import { FrozenMockStates, MockSequenceEditor, MockStatePanel } from "./NetworkState";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { call, StudioError } from "../bridge";
import { deviceLabel } from "../device-state";
import { appendNetworkRuleDraft, flowJSONPatchRule, flowProtoPatchRule } from "../network-rules";
import { networkReviewLoss, networkReviewMatches, reviewNetworkDraft, type NetworkReviewDraft, type ReviewedNetworkDraft } from "../network-review";
import { flowMockRule } from "../network-flow-mock";
import { flowLifecycleLabel, readSavedFlowMetadata, savedStreamEncoding, type SavedFlowMetadata } from "../network-inspection";
import { applyNetworkTargets, networkTargetChanged, networkTargetReason, selectNetworkTarget, type NetworkApplyResult, type NetworkTarget } from "../network-targets";
import { FlowEvidenceInspector, GRPCMockTerminalEditor, JSONPatchEditor, ProtoInspector, SavedMetadataInspector } from "./NetworkInspection";
import { NetworkDecoderPanel } from "./NetworkDecoder";
import { NetworkCaptureControls, NetworkCaptureStatus } from "./NetworkCapture";
import type { Perform, Draft, Session } from "../types";
import type {
  Device,
  Workspace,
  Run,
  Hold,
  Observation,
  UINode,
  Attempt,
  CaseVersion,
  Flow,
  EvidencePayload,
  JSONPatchOperation,
  ProtoDecodeParams,
  ProtoPatch,
  ProxyRoute,
  ProxyRouteRequest,
  NetworkReview,
  NetworkFlowPage,
  NetworkFlowSummary,
  NetworkSnapshotSummary,
  NetworkTestSession,
} from "../generated/protocol";
import {
  Badge,
  Empty,
  Modal,
  DeviceChoices,
  date,
  json,
  names,
} from "../components/ui";
export type NetworkSnapshot = NetworkSnapshotSummary;
const snapshotState = {
  captured: "时点记录",
  sealing: "正在封存",
  sealed: "已封存",
  unresolved: "封存未决",
};
const rulesUnavailable = "当前连接仅能查看会话状态，规则正文未提供";
const automaticNetworkErrors: Record<string, string> = {
  NETWORK_ROUTE_NO_SHARED_NETWORK: "设备与 Mac 没有共同的已确认网络。请连接同一个 Wi-Fi 后重新建立会话。",
  NETWORK_ROUTE_MULTIPLE_LOCAL_NETWORKS: "设备与 Mac 存在多个匹配网络，尚未自动确定本次连接，也未设置代理。请确认测试所用网络后重试。",
  NETWORK_ROUTE_PREPARED_SOURCE_REQUIRED: "请先在设备页准备并连接 Vilox Agent，再建立网络会话。",
  NETWORK_ROUTE_INTERFACE_FACTS_UNAVAILABLE: "当前 Agent 未提供网络地址，请更新并重新准备 Agent。",
  NATIVE_NETWORK_INTERFACES_UNAVAILABLE: "Agent 当前无法读取设备网络地址，请检查设备网络状态。",
  NETWORK_ROUTE_DEVICE_CHANGED: "接入状态已变化，请重新选择当前设备连接。",
};
export function SessionRuleEditor({ session, online, source, notice, change, review, reviewing = false, apply, applyDisabled = true }: {
  session: Session | null; online: boolean; source: string; notice: string;
  change: (value: string) => void; review: () => void; apply: () => void;
  reviewing?: boolean; applyDisabled?: boolean;
}) {
  const omitted = session?.rulesOmitted === true;
  const disabled = !online || !session || omitted;
  return <>
    <p className="muted">{omitted ? rulesUnavailable : "编辑只修改本地草稿；保存的修订可明确应用到勾选会话。审查是只读预览，不消耗状态序号。未勾选的会话保持原规则；未改动草稿可复用同一已保存修订。"}</p>
    {!omitted && notice && <p className="notice" role="status">{notice}</p>}
    <textarea className="code-editor rules" aria-label="Mock 规则 JSON" value={omitted ? "" : source}
      placeholder={omitted ? "规则正文未提供" : undefined} disabled={disabled} onChange={(event) => change(event.target.value)} />
    {!omitted && <GRPCMockTerminalEditor source={source} disabled={disabled} change={change} />}
    {!omitted && <MockSequenceEditor source={source} disabled={disabled} change={change} />}
    <button disabled={disabled || reviewing} onClick={review}>{reviewing ? "正在预览草稿…" : "预览草稿（可选）"}</button>
    <button className="primary" disabled={disabled || applyDisabled} onClick={apply}>应用到勾选会话</button>
  </>;
}
export function NetworkReviewSamples({ flows, selected, disabled, toggle, clear }: {
  flows: NetworkFlowSummary[]; selected: readonly string[]; disabled: boolean;
  toggle: (flowId: string) => void; clear: () => void;
}) {
  return <details>
    <summary>请求匹配回放样本 · 已选 {selected.length}/100</summary>
    <p className="muted">仅使用此页已加载、由你明确选择的 0～100 条流量。审查时 Engine 才读取所选原文；不选择也可仅校验规则。</p>
    <fieldset disabled={disabled}>
      <legend>选择审查样本</legend>
      {flows.map((flow) => <label className="check-label" key={flow.flowId}>
        <input type="checkbox" checked={selected.includes(flow.flowId)} disabled={disabled || selected.length >= 100 && !selected.includes(flow.flowId)} onChange={() => toggle(flow.flowId)} />
        <span>{flow.methodPreview}{flow.methodTruncated ? "…" : ""} {flow.urlPreview}{flow.urlTruncated ? "…（地址已截断）" : ""}<small>{flow.flowId} · {flowLifecycleLabel(flow)}</small></span>
      </label>)}
      {!flows.length && <p className="muted">当前没有已加载的流量样本。</p>}
      <button type="button" disabled={disabled || !selected.length} onClick={clear}>清除样本选择</button>
    </fieldset>
  </details>;
}
export function NetworkReviewReceipt({ review, expired = false }: { review: NetworkReview; expired?: boolean }) {
  const states = { matched: "命中规则", passthrough: "未命中，正常透传", unavailable: "原文不可回放" };
  return <div className="notice notice-block" role="status">
    <h3>草稿离线审查{expired ? " · 已过期，请重新审查" : ""}</h3>
    <p>仅完成规则语义校验和所选原始请求的匹配回放；没有发送真实请求、执行 body 变换或验证设备与后端，不能视为实战通过。</p>
    <dl><dt>预览 ID</dt><dd><code>{review.reviewId}</code></dd><dt>规则 hash</dt><dd><code>{review.rulesHash}</code></dd>
      <dt>协议 hash</dt><dd><code>{review.schemaHash}</code></dd><dt>规则数</dt><dd>{review.ruleCount}</dd>
      <dt>有效期</dt><dd>{date(review.createdAt)} ～ {date(review.expiresAt)}</dd></dl>
    <h4>审查局限</h4>
    {review.losses.length ? <ul>{review.losses.map((loss, index) => <li key={index}>{networkReviewLoss(loss.code)}
      <small><code>{loss.code}</code>{loss.ruleId && ` · 规则 ${loss.ruleId}`}{loss.flowId && ` · 样本 ${loss.flowId}`}</small></li>)}</ul> : <p>Engine 未报告额外局限；以上离线审查边界仍然适用。</p>}
    <h4>逐样本结果</h4>
    {review.samples.length ? <ul>{review.samples.map((sample) => <li key={sample.flowId}><code>{sample.flowId}</code> · {states[sample.state]}
      {sample.ruleId && ` · 规则 ${sample.ruleId}`}{sample.action && ` · 动作 ${sample.action}`}</li>)}</ul> : <p>未选择样本，没有请求匹配回放结果。</p>}
  </div>;
}
export function NetworkApplyTargets({ workspace, sessions, devices, sourceId, selected, online, toggle, remove, clear }: {
  workspace: string; sessions: Session[]; devices: Device[]; sourceId: string; selected: readonly NetworkTarget[]; online: boolean;
  toggle: (session: Session) => void; remove: (sessionId: string) => void; clear: () => void;
}) {
  const targets = sessions.filter((session) => session.workspaceId === workspace &&
    (session.state !== "ended" || selected.some((target) => target.sessionId === session.sessionId)));
  const missing = selected.filter((target) => !sessions.some((session) => session.workspaceId === workspace && session.sessionId === target.sessionId));
  return <fieldset disabled={!online}>
    <legend>应用同一 Mock 修订的目标</legend>
    <p className="muted">仅修改明确勾选的会话。可同时选择来源设备与其他设备；不勾选的会话保持原规则。</p>
    {targets.map((session) => {
      const target = selected.find((item) => item.sessionId === session.sessionId);
      const reason = networkTargetReason(session, workspace);
      const changed = target && networkTargetChanged(target, sessions, workspace);
      return <label className="check-label" key={session.sessionId}>
        <input type="checkbox" checked={!!target} disabled={!online || !!reason && !target} onChange={() => toggle(session)} />
        <span>{session.deviceId ? deviceLabel(devices.find((device) => device.deviceId === session.deviceId), session.deviceId) : "独立网络会话"}
          {session.sessionId === sourceId ? "（当前编辑来源）" : ""}
          <small>{session.sessionId} · generation {session.generation} · Mock revision {session.mockRevision ?? session.rulesHash ?? "未绑定 MockSet"}</small>
          {target && <small>已选 generation {target.generation} · revision {target.mockRevision ?? target.rulesHash ?? "未绑定 MockSet"}</small>}
          <small>{reason ? `${reason} · ${names[session.state] ?? session.state}` : "操作者持有 · 可应用"}</small>
          {changed && <strong className="warning-text">所选事实已变化，请取消后重新选择。</strong>}
        </span>
      </label>;
    })}
    {missing.map((target) => <div className="notice notice-block" role="status" key={target.sessionId}>
      <strong>已选目标当前不可用</strong>
      <p>{target.deviceId ? deviceLabel(devices.find((device) => device.deviceId === target.deviceId), target.deviceId) : "独立网络会话"} · {target.sessionId}</p>
      <p>已选 generation {target.generation} · revision {target.mockRevision ?? target.rulesHash ?? "未绑定 MockSet"} · 选择时{names[target.state] ?? target.state}</p>
      <p className="warning-text">当前列表未提供此会话，原选择仍保留；取消此选择后才能重新选择并应用。</p>
      <button type="button" onClick={() => remove(target.sessionId)}>取消此目标选择</button>
    </div>)}
    {!targets.length && !missing.length && <p className="muted">没有当前可应用或待处理的会话。已结束且未勾选的会话不列为 Mock 目标。</p>}
    <button type="button" disabled={!selected.length} onClick={clear}>清除所选目标</button>
  </fieldset>;
}
export function NetworkApplyReceipt({ result, devices, sessions }: { result: NetworkApplyResult; devices: Device[]; sessions: Session[] }) {
  const labels: Record<string, string> = { applied: "已应用", pending_unbound: "修订已保存，绑定未生效", committed_unconfirmed: "本次修订已提交，当前绑定或归属未确认", not_started: "取消前未开始处理此目标", failed: "应用失败" };
  const unpersisted = result.receiptPersisted === false;
  return <div className="notice notice-block" role={unpersisted ? "alert" : "status"}>
    <p>已保存规则 <code>{result.ruleRevision}</code> · MockSet <code>{result.mockSetId}</code> · {result.state}</p>
    {unpersisted ? <>
      <p className="warning-text">回执存储未确认。以下仅为本次操作的已知结果，不能视为整体成功。请按原请求读回并核对各会话；禁止自动重试。</p>
      {result.request ? <details open><summary>原请求定位符 · request.status 只读查询</summary>
        <dl><dt>项目</dt><dd><code>{result.request.workspaceId}</code></dd><dt>原方法</dt><dd><code>{result.request.method}</code></dd>
          <dt>原请求 ID</dt><dd><code>{result.request.requestId}</code></dd></dl>
      </details> : <p className="warning-text">原请求定位符未提供，请保留以上 MockSet ID 并逐会话核对，不要重新应用。</p>}
    </> : <p>{result.state === "applied" && result.results.every((item) => item.state === "applied") ? "所有所选会话均返回已应用回执。" : "并非所有所选会话已生效；每台设备的结果如下，不会自动重试。"}</p>}
    <ul>{result.results.map((item) => {
      const session = sessions.find((candidate) => candidate.sessionId === item.sessionId);
      const device = devices.find((candidate) => candidate.deviceId === session?.deviceId);
      return <li key={item.sessionId}>{deviceLabel(device, session?.deviceId || item.sessionId)} · {item.sessionId}：{labels[item.state] ?? item.state}
        {item.generation && ` · generation ${item.generation}`}{item.error && ` · ${item.error}`}</li>;
    })}</ul>
  </div>;
}
export function FlowMockDraftAction({ flow, rulesOmitted, online, loading, create }: {
  flow: Flow; rulesOmitted: boolean; online: boolean; loading: boolean; create: () => void;
}) {
  return <div className="flow-actions">
    {rulesOmitted && <p className="muted" role="status">{rulesUnavailable}</p>}
    <button className="primary" disabled={!online || rulesOmitted || loading || flow.lifecycle !== "closed" || !!flow.incomplete || !!flow.truncated} onClick={create}>{loading ? "正在读取并校验原始交换…" : "从实际响应生成 Mock 草稿"}</button>
  </div>;
}
function NetworkSessionCreator({ initiallyOpen, children }: { initiallyOpen: boolean; children: ReactNode }) {
  const [open, setOpen] = useState(initiallyOpen);
  return <details open={open} onToggle={(event) => setOpen(event.currentTarget.open)}>
    <summary>＋ 新建会话</summary>
    {children}
  </details>;
}
const networkTestSessionMessages: Record<string, string> = {
  DEVICE_NOT_FOUND: "重新发现或连接设备后重试。",
  DEVICE_NOT_PRESENT: "请重新连接设备后刷新状态。",
  NETWORK_DEFINITION_CONTEXT_REQUIRED: "选择要运行的测试任务后刷新状态。",
  NETWORK_CAPTURE_SESSION_NOT_READY: "打开诊断区完成网络测试准备。",
  NETWORK_CAPTURE_RUN_AUTHORIZATION_REQUIRED: "打开诊断区允许本次网络测试。",
  HARMONY_EMULATOR_VPN_UNSUPPORTED: "当前鸿蒙模拟器不支持 Vilox Agent VPN。Lab 使用设备反向路由，业务 App 可使用已配置的客户端代理。",
  NETWORK_CAPTURE_DEFINITION_SCOPE_CHANGED: "重新选择当前测试任务后重试。",
  NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED: "重新连接设备后刷新状态。",
  NETWORK_CAPTURE_SOURCE_SELECTION_CHANGED: "重新连接设备后完成网络测试准备。",
  NETWORK_CAPTURE_PLATFORM_UNAVAILABLE: "当前设备不支持所需网络测试，请更换设备。",
  NETWORK_CAPTURE_RECONCILIATION_REQUIRED: "打开诊断区核对上一次网络操作后重试。",
  PROXY_ROUTE_NOT_READY: "打开诊断区重新准备设备网络连接。",
  PROXY_ROUTE_RESOURCE_CHANGED: "打开诊断区重新准备设备网络连接。",
  PROXY_ROUTE_LISTENER_UNAVAILABLE: "重新连接设备后刷新状态。",
  PROXY_ROUTE_CARRIER_UNCONFIRMED: "重新连接设备后刷新状态。",
  NETWORK_MOCK_PIN_INCOMPLETE: "打开诊断区重新应用 Mock。",
  NETWORK_MOCK_SET_NOT_FOUND: "打开诊断区重新应用 Mock。",
  NETWORK_MOCK_REVISION_MISMATCH: "打开诊断区重新应用当前 Mock。",
  NETWORK_MOCK_BINDING_NOT_FOUND: "打开诊断区重新应用 Mock。",
  NETWORK_MOCK_BINDING_MISMATCH: "打开诊断区重新应用当前 Mock。",
  NETWORK_CAPTURE_AUTHORIZATION_REQUIRED: "打开诊断区确认网络测试权限范围。",
  IOS_PACKET_EXACT_CONFIGURATION_PLAN_AUTHORIZATION_REQUIRED: "打开诊断区确认 iPhone 网络配置方案。",
  IOS_HOST_PROXY_EXACT_CONFIGURATION_PLAN_AUTHORIZATION_REQUIRED: "打开诊断区确认共享代理配置方案。",
  DEVICE_CONTROL_NOT_CONNECTED: "设备连接已中断，恢复后会自动重新接入。",
  DEVICE_IDENTITY_CHANGED: "检测到不同设备，原网络测试环境正在收尾。",
  DEVICE_BOOT_CHANGED: "设备已重启，原网络测试环境正在收尾，完成后请重新准备。",
  NETWORK_TRANSPORT_NOT_SERVING: "Engine 已重启或网络通道已中断，正在等待重新接入。",
  NETWORK_CAPTURE_SUSPENDED: "网络测试已暂停，等待设备重新接入。",
  NETWORK_SESSION_RUN_OWNER_SEALED: "所属测试已结束，网络测试环境正在收尾。",
  CUT_LOCAL_CLOSURE_RUNNING: "正在关闭本机网络通道。",
  CUT_DEVICE_SOURCE_EFFECT_UNRESOLVED: "无法确认设备上的旧网络通道已关闭，请在设备上断开 Vilox VPN 后刷新。",
  CA_TRUST_UNVERIFIED: "尚未验证设备是否信任当前 Vilox CA，请在诊断区查看证书状态。",
  CA_FINGERPRINT_MISMATCH: "设备上的 Vilox CA 与当前 Engine 不一致，请重新安装。",
  WIRELESS_CARRIER_LOST: "无线连接已断开，Engine 会自动重新发现并连接。",
  DEVICE_CARRIER_REBINDING: "同一设备已通过新连接重新出现，请点击“重新接入”恢复网络测试环境。",
  NETWORK_TEST_SESSION_REBIND_CHANGED: "重新接入期间连接再次变化，请刷新后重试。",
  NETWORK_TEST_SESSION_NOT_REBINDING: "当前状态无需重新接入，请刷新状态。",
};
function networkTestSessionMessage(code?: string) {
  return networkTestSessionMessages[code ?? ""] ?? "准备失败，请打开诊断区检查后重试。";
}
const networkTestLifecycleLabels: Record<NetworkTestSession["state"], string> = {
  preparing: "正在准备",
  authorization_required: "等待确认权限",
  ca_required: "CA 信任待确认",
  ready: "可用于测试",
  borrowed: "测试运行中",
  carrier_lost: "连接中断，等待重新接入",
  rebinding: "正在重新接入",
  cut_pending: "正在收尾",
  closed: "已结束",
};
function NetworkTestSessionsOverview({ workspace, devices, online }: {
  workspace: string;
  devices: Device[];
  online: boolean;
}) {
  const [result, setResult] = useState<{ workspace: string; sessions: NetworkTestSession[] } | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const request = useRef(0);
  const [rebinding, setRebinding] = useState("");
  async function rebind(session: NetworkTestSession) {
    if (!online || rebinding) return;
    setRebinding(session.sessionRef);
    try {
      await call("network.testSession.rebind", workspace, { sessionRef: session.sessionRef, expectedRevision: session.revision });
      setError("");
    } catch (cause) {
      const code = cause instanceof Error ? cause.message : "";
      setError(networkTestSessionMessage(code));
    } finally {
      setRebinding("");
      void refresh();
    }
  }
  async function refresh() {
    if (!online) {
      setError("当前连接已断开，恢复后请重试。");
      return;
    }
    const requestId = ++request.current;
    setLoading(true);
    try {
      const sessions = await call("network.testSessions", workspace, {});
      if (requestId !== request.current) return;
      setResult({ workspace, sessions });
      setError("");
    } catch {
      if (requestId !== request.current) return;
      setError("状态查询失败，已保留上次结果。请检查连接后重试。");
    } finally {
      if (requestId === request.current) setLoading(false);
    }
  }
  useEffect(() => {
    void refresh();
    return () => { request.current += 1; };
  }, [workspace, online]);
  const sessions = result?.workspace === workspace ? result.sessions : [];
  const byDevice = new Map<string, NetworkTestSession[]>();
  for (const session of sessions) {
    const deviceSessions = byDevice.get(session.deviceId) ?? [];
    deviceSessions.push(session);
    byDevice.set(session.deviceId, deviceSessions);
  }
  const rows: Array<{ device?: Device; sessions: NetworkTestSession[] }> = devices.map((device) => ({
    device,
    sessions: byDevice.get(device.deviceId) ?? [],
  }));
  for (const session of sessions) {
    if (!rows.some((row) => row.device?.deviceId === session.deviceId)) {
      rows.push({ sessions: byDevice.get(session.deviceId) ?? [] });
    }
  }
  return <section className="panel" aria-labelledby="network-test-session-heading">
    <div className="panel-heading">
      <div>
        <h2 id="network-test-session-heading">设备网络状态</h2>
        <p className="muted">只显示当前连接、网络测试环境和 Mock 的准备状态。</p>
      </div>
      <button disabled={!online || loading} onClick={() => void refresh()}>{loading ? "正在刷新…" : "刷新状态"}</button>
    </div>
    {error && <p className="warning-text" role="status">{error} <button disabled={!online || loading} onClick={() => void refresh()}>重试</button></p>}
    <div className="device-grid">
      {rows.map(({ device, sessions: deviceSessions }) => {
        const ambiguous = deviceSessions.length > 1;
        const session = ambiguous ? undefined : deviceSessions[0];
        const connected = !ambiguous && (session ? session.device.state === "ready" : device?.control?.status === "connected");
        const networkState = ambiguous ? "not_ready" : session?.network.state ?? "not_ready";
        const networkMessage = ambiguous
          ? "存在多个网络测试环境，请先停止不需要的环境。"
          : session
          ? networkTestSessionMessage(session.network.code)
          : "尚未建立网络测试会话，请打开诊断区完成准备。";
        const mockState = ambiguous ? "not_ready" : session?.mock.state ?? "not_ready";
        const mockMessage = ambiguous
          ? "存在多个网络测试环境，无法确定当前 Mock。"
          : session
          ? networkTestSessionMessage(session.mock.code)
          : "尚未确认 Mock 状态，请打开诊断区检查。";
        const deviceCode = session?.device.code;
        const key = device?.deviceId ?? session?.deviceId ?? "unknown-device";
        return <article className="device-card" key={key}>
          <div className="device-card-title">
            <h2>{device ? deviceLabel(device) : "其他设备"}</h2>
          </div>
          <dl className="flow-facts">
            <dt>设备</dt>
            <dd>
              <strong>{connected ? "设备已连接" : "设备需处理"}</strong>
              {!connected && <small>{ambiguous ? "存在多个网络测试环境，无法确定当前设备状态。" : session ? networkTestSessionMessage(deviceCode) : "请重新连接设备后刷新状态。"}</small>}
            </dd>
            <dt>网络</dt>
            <dd>
              <strong>{networkState === "ready" ? "网络测试环境已就绪" : "网络测试环境准备中"}</strong>
              {networkState !== "ready" && networkMessage && <small>{networkMessage}</small>}
            </dd>
            {session && <>
              <dt>状态</dt>
              <dd>
                <strong>{networkTestLifecycleLabels[session.state]}</strong>
                {session.state === "rebinding" && <button disabled={!online || loading || rebinding !== ""} onClick={() => void rebind(session)}>{rebinding === session.sessionRef ? "正在重新接入…" : "重新接入"}</button>}
              </dd>
              <dt>Vilox CA</dt>
              <dd>
                <strong>{session.ca.state === "ready" ? "证书校验正常" : session.ca.state === "not_required" ? "无需设备证书" : "证书需处理"}</strong>
                {session.ca.state === "not_ready" && <small>{networkTestSessionMessage(session.ca.code)}</small>}
              </dd>
              {session.wireless.state !== "not_required" && <>
                <dt>无线</dt>
                <dd>
                  <strong>{session.wireless.state === "ready" ? "无线连接正常" : "无线连接中断"}</strong>
                  {session.wireless.state === "not_ready" && <small>{networkTestSessionMessage(session.wireless.code)}</small>}
                </dd>
              </>}
              {(session.recovery.cut !== "clear" || session.recovery.evidence === "gap") && <>
                <dt>收尾</dt>
                <dd>
                  <strong>{session.recovery.cut === "clear" ? "设备可继续使用" : session.recovery.cut === "pending" ? "正在关闭旧通道" : "旧通道未确认关闭"}</strong>
                  {session.recovery.cut !== "clear" && <small>{networkTestSessionMessage(session.recovery.cutCode)}</small>}
                  {session.recovery.evidence === "gap" && <small>部分历史记录缺失，仅影响报告，不影响设备使用。</small>}
                </dd>
              </>}
            </>}
            <dt>Mock</dt>
            <dd>
              <strong>{mockState === "ready" ? "Mock 已就绪" : mockState === "not_required" ? "Mock 未要求" : "Mock 需处理"}</strong>
              {mockState === "not_ready" && mockMessage && <small>{mockMessage}</small>}
            </dd>
          </dl>
        </article>;
      })}
      {!rows.length && <p className="muted">当前没有可显示状态的设备。</p>}
    </div>
  </section>;
}
export function NetworkPage({
  workspace,
  devices,
  sessions,
  online,
  perform,
  deviceId = "",
  deviceApps,
}: {
  workspace: string;
  devices: Device[];
  sessions: Session[];
  online: boolean;
  perform: Perform;
  deviceId?: string;
  deviceApps: Record<string, string>;
}) {
  const [session, setSession] = useState<Session | null>(null);
  const [automaticNetwork, setAutomaticNetwork] = useState(true);
  const [flowResult, setFlowResult] = useState<{ key: string; flows: NetworkFlowSummary[]; nextCursor: string; highWatermark: string }>({ key: "", flows: [], nextCursor: "", highWatermark: "0" });
  const [detailResult, setDetailResult] = useState<{ key: string; summary: NetworkFlowSummary } | null>(null);
  const [metadataResult, setMetadataResult] = useState<(SavedFlowMetadata & { key: string }) | null>(null);
  const [metadataProgress, setMetadataProgress] = useState<{ key: string; flowId: string; loaded: number; total: number } | null>(null);
  const [metadataError, setMetadataError] = useState("");
  const metadataRequest = useRef(0);
  const metadataAbort = useRef<AbortController | null>(null);
  const detailGeneration = useRef(0);
  const evidenceRequest = useRef(0);
  const [rules, setRules] = useState("[]");
  const [savedDraft, setSavedDraft] = useState<{ workspace: string; sessionId: string; canonical: string; revision: string } | null>(null);
  const [stateChoices, setStateChoices] = useState<MockStateChoice[]>([]);
  const [savingRules, setSavingRules] = useState(false);
  const savingRulesRef = useRef(false);
  const ruleDraftVersion = useRef(0);
  const [ca, setCA] = useState("");
  const [snapshots, setSnapshots] = useState<NetworkSnapshot[]>([]);
  const [historyCursor, setHistoryCursor] = useState("");
  const [pageBusy, setPageBusy] = useState(false);
  const [snapshotId, setSnapshotId] = useState("");
  const [selectedSnapshot, setSelectedSnapshot] = useState<NetworkSnapshot | null>(null);
  const [historyRevision, setHistoryRevision] = useState(0);
  const [loadError, setLoadError] = useState("");
  const [historyError, setHistoryError] = useState("");
  const [evidence, setEvidence] = useState<Record<string, EvidencePayload>>({});
  const [evidenceLoading, setEvidenceLoading] = useState<string | null>(null);
  const [evidenceError, setEvidenceError] = useState("");
  const [mockLoading, setMockLoading] = useState("");
  const [draftNotice, setDraftNotice] = useState("");
  const [sampleSelection, setSampleSelection] = useState<{ key: string; ids: string[] }>({ key: "", ids: [] });
  const [reviewed, setReviewed] = useState<ReviewedNetworkDraft | null>(null);
  const [reviewError, setReviewError] = useState<{ version: number; message: string } | null>(null);
  const [reviewPending, setReviewPending] = useState<number | null>(null);
  const reviewPendingRef = useRef<number | null>(null);
  const [, updateReviewDeadline] = useState(0);
  const reviewScope = useRef({ key: "", version: 0 });
  const rulesRef = useRef(rules);
  rulesRef.current = rules;
  function invalidateReview() {
    reviewScope.current.version += 1;
    currentReviewDraft.current = null;
    reviewPendingRef.current = null;
    setReviewed(null); setReviewError(null); setReviewPending(null);
  }
  function setRuleDraft(value: string) { invalidateReview(); ruleDraftVersion.current++; setStateChoices([]); rulesRef.current = value; setRules(value); }
  const [bulkResult, setBulkResult] = useState<{ workspace: string; sourceId: string; result: NetworkApplyResult } | null>(null);
  const [targetSelection, setTargetSelection] = useState<{ key: string; targets: NetworkTarget[] }>({ key: "", targets: [] });
  const [selectionNotice, setSelectionNotice] = useState("");
  const [applying, setApplying] = useState(false);
  const applyingRef = useRef(false);
  const applyScope = useRef("");
  const [capturing, setCapturing] = useState(false);
  const [route, setRoute] = useState<ProxyRoute | null>(null);
  const [routeError, setRouteError] = useState("");
  const mounted = useRef(true);
  const scope = useRef({ key: "", version: 0 });
  const flowRequest = useRef(0);
  const historyRequest = useRef(0);
  const snapshot = selectedSnapshot?.snapshotId === snapshotId && selectedSnapshot.workspaceId === workspace ? selectedSnapshot : snapshots.find((item) => item.snapshotId === snapshotId && item.workspaceId === workspace);
  const currentSession = sessions.find((item) => item.workspaceId === workspace && item.sessionId === (snapshot?.sessionId ?? session?.sessionId)) ?? session;
  const rulesOmitted = currentSession?.rulesOmitted === true;
  applyScope.current = [workspace, snapshotId, currentSession?.sessionId, online, ruleDraftVersion.current].join("\n");
  const draftRevision = useMemo(() => { try { return reusableRuleRevision(workspace, rules, currentSession, savedDraft); } catch { return ""; } }, [workspace, rules, currentSession?.sessionId, currentSession?.ruleRevision, currentSession?.rulesHash, savedDraft]);
  const selectionKey = [workspace, snapshotId, currentSession?.sessionId, currentSession?.generation, currentSession?.bindingId, currentSession?.owner.kind + ":" + currentSession?.owner.runId, online].join("\n");
  const protoDraftScope = useRef(selectionKey);
  protoDraftScope.current = selectionKey;
  const selectedTargets = targetSelection.key === selectionKey ? targetSelection.targets : [];
  const staleTargets = selectedTargets.some((target) => networkTargetChanged(target, sessions, workspace));
  useEffect(() => {
    if (targetSelection.key !== selectionKey) {
      if (targetSelection.targets.length) setSelectionNotice("来源会话、项目或连接状态已变化，旧目标选择已失效；请重新选择。");
      setTargetSelection({ key: selectionKey, targets: [] });
    }
  }, [selectionKey]);
  const rawAvailable = useRef(!rulesOmitted);
  rawAvailable.current = !rulesOmitted;
  const lastRuleAccess = useRef(false);
  const viewKey = [workspace, snapshotId ? "snapshot:" + snapshotId : "current", session?.sessionId ?? "", session?.bindingId ?? "", session?.generation ?? "", rulesOmitted ? "rules-omitted" : "rules-provided", online].join("\n");
  const reviewKey = [viewKey, online, currentSession?.workspaceId, currentSession?.sessionId, currentSession?.bindingId, currentSession?.generation].join("\n");
  if (reviewScope.current.key !== reviewKey) reviewScope.current = { key: reviewKey, version: reviewScope.current.version + 1 };
  const sampleIds = sampleSelection.key === reviewKey ? sampleSelection.ids : [];
  const reviewDraft: NetworkReviewDraft = { workspace, sourceKey: reviewKey, version: reviewScope.current.version, source: rules, flowIds: sampleIds };
  const currentReviewDraft = useRef<NetworkReviewDraft | null>(reviewDraft);
  currentReviewDraft.current = online && !rulesOmitted && !snapshotId && currentSession?.workspaceId === workspace ? reviewDraft : null;
  const validReview = networkReviewMatches(reviewed, reviewDraft);
  const reviewing = reviewPending === reviewScope.current.version;
  useEffect(() => {
    if (!reviewed) return;
    const delay = Date.parse(reviewed.review.expiresAt) - Date.now();
    if (delay <= 0) return;
    const timer = setTimeout(() => updateReviewDeadline((value) => value + 1), Math.min(delay + 1, 2_147_483_647));
    return () => clearTimeout(timer);
  }, [reviewed]);
  if (scope.current.key !== viewKey)
    scope.current = { key: viewKey, version: scope.current.version + 1 };
  const current = (version: number) => mounted.current && scope.current.version === version;
  const flows = flowResult.key === viewKey ? flowResult.flows : [];
  const selectedFlow = detailResult?.key === viewKey ? detailResult.summary : null;
  const detail = selectedFlow && metadataResult?.key === viewKey && metadataResult.flow.flowId === selectedFlow.flowId ? metadataResult.flow : null;
  const detailId = useRef(selectedFlow?.flowId ?? "");
  detailId.current = selectedFlow?.flowId ?? "";
  const metadataBusy = metadataProgress?.key === viewKey && metadataProgress.flowId === selectedFlow?.flowId;
  const setDetail = (summary: NetworkFlowSummary | null) => {
    metadataAbort.current?.abort(); metadataAbort.current = null;
    metadataRequest.current++; detailGeneration.current++; evidenceRequest.current++; detailId.current = summary?.flowId ?? "";
    setDetailResult(summary ? { key: viewKey, summary } : null); setMetadataResult(null); setMetadataProgress(null); setMetadataError("");
    setEvidence({}); setEvidenceLoading(null); setEvidenceError(""); setMockLoading("");
  };
  async function readMetadata() {
    if (!selectedFlow || !online || !rawAvailable.current) return;
    metadataAbort.current?.abort();
    const abort = new AbortController(); metadataAbort.current = abort;
    const version = scope.current.version, request = ++metadataRequest.current;
    const active = () => current(version) && request === metadataRequest.current && detailId.current === selectedFlow.flowId && rawAvailable.current;
    setMetadataError(""); setMetadataResult(null); setMetadataProgress({ key: viewKey, flowId: selectedFlow.flowId, loaded: 0, total: 0 });
    try {
      const metadata = await readSavedFlowMetadata(selectedFlow, workspace, snapshotId, active, call, (loaded, total) => {
        if (active()) setMetadataProgress({ key: viewKey, flowId: selectedFlow.flowId, loaded, total });
      }, abort.signal);
      if (metadata && active()) setMetadataResult({ key: viewKey, ...metadata });
    } catch (error) { if (active()) setMetadataError(error instanceof Error ? error.message : "元数据原文读取失败"); }
    finally { if (active()) { metadataAbort.current = null; setMetadataProgress(null); } }
  }
  async function readEvidence(reference: string) {
    if (!rawAvailable.current) { setEvidenceError(rulesUnavailable); return; }
    if (!reference || evidence[reference] || evidenceLoading === reference) return;
    const version = scope.current.version, generation = detailGeneration.current, request = ++evidenceRequest.current;
    const active = () => current(version) && generation === detailGeneration.current && request === evidenceRequest.current && rawAvailable.current;
    setEvidenceError("");
    setEvidence({}); setEvidenceLoading(reference);
    try {
      const value = await call("evidence.read", workspace, { evidenceId: reference });
      if (active()) setEvidence({ [reference]: value });
    } catch (error) {
      if (active()) setEvidenceError(error instanceof Error ? error.message : "证据读取失败");
    } finally {
      if (active()) setEvidenceLoading(null);
    }
  }
  async function copyFlowAsRule(flow: Flow) {
    if (!rawAvailable.current) { setEvidenceError(rulesUnavailable); return; }
    const version = scope.current.version, generation = detailGeneration.current;
    const active = () => current(version) && generation === detailGeneration.current && detailId.current === flow.flowId && rawAvailable.current;
    setMockLoading(flow.flowId);
    setEvidenceError("");
    try {
      const rule = await flowMockRule(flow, workspace, async (reference) => {
        if (!active()) throw new Error("流量或读取权限已变化，已丢弃旧的 Mock 读取。");
        const value = await call("evidence.read", workspace, { evidenceId: reference });
        if (!active()) throw new Error("流量或读取权限已变化，已丢弃旧的 Mock 读取。");
        return value;
      });
      if (!active()) return;
      setRuleDraft(appendNetworkRuleDraft(rulesRef.current, rule));
      setDraftNotice("已根据原文元数据和完整实际响应写入 Mock 草稿；请审查草稿，再明确选择目标应用。");
      setDetail(null);
      setEvidenceError("");
    } catch (error) {
      if (active()) setEvidenceError(error instanceof Error ? error.message : "无法生成 Mock 规则");
    } finally {
      if (active()) setMockLoading("");
    }
  }
  async function addJSONPatchDraft(flow: Flow, direction: "request" | "response", patches: readonly JSONPatchOperation[]) {
    if (!rawAvailable.current) throw new Error(rulesUnavailable);
    const version = scope.current.version, generation = detailGeneration.current;
    const active = () => current(version) && generation === detailGeneration.current && detailId.current === flow.flowId && rawAvailable.current;
    const rule = await flowJSONPatchRule(flow, workspace, async (reference) => {
      if (!active()) throw new Error("流量或读取权限已变化，已丢弃旧的 JSON 编辑读取。");
      const value = await call("evidence.read", workspace, { evidenceId: reference });
      if (!active()) throw new Error("流量或读取权限已变化，已丢弃旧的 JSON 编辑读取。");
      return value;
    }, direction, patches);
    if (!active()) return;
    setRuleDraft(appendNetworkRuleDraft(rulesRef.current, rule));
    setDraftNotice("JSON patch 已写入规则草稿；请复核操作顺序和匹配条件，保存修订后明确应用到所选会话。");
    setDetail(null);
  }
  async function addProtoPatchDraft(flow: Flow, params: ProtoDecodeParams, patches: readonly ProtoPatch[]) {
    if (!online || snapshotId || currentSession?.workspaceId !== workspace)
      throw new Error("仅能在当前工作区在线会话中写入字段规则草稿；历史快照只读。");
    if (!rawAvailable.current) throw new Error(rulesUnavailable);
    const version = scope.current.version, generation = detailGeneration.current, owner = selectionKey;
    const active = () => current(version) && generation === detailGeneration.current && detailId.current === flow.flowId &&
      rawAvailable.current && protoDraftScope.current === owner;
    const rule = await flowProtoPatchRule(flow, workspace, async (reference) => {
      if (!active()) throw new Error("流量、会话或读取权限已变化，已丢弃旧的 Protobuf 编辑读取。");
      const value = await call("evidence.read", workspace, { evidenceId: reference });
      if (!active()) throw new Error("流量、会话或读取权限已变化，已丢弃旧的 Protobuf 编辑读取。");
      return value;
    }, params, patches);
    if (!active()) throw new Error("流量、会话或读取权限已变化，未写入旧的 Protobuf 字段操作。");
    setRuleDraft(appendNetworkRuleDraft(rulesRef.current, rule));
    setDraftNotice("Protobuf 字段操作已按顺序写入规则草稿；请复核消息类型、字段路径和匹配条件，保存、审查后明确应用到所选会话。尚未应用或发送流量。");
    setDetail(null);
  }
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; scope.current.version += 1; metadataRequest.current++; metadataAbort.current?.abort(); metadataAbort.current = null; evidenceRequest.current++; detailGeneration.current++; currentReviewDraft.current = null; };
  }, []);
  useEffect(() => {
    // Drop actual large objects when a scope changes, rather than merely hide
    // them behind a stale key. Child download URLs are revoked on unmount.
    metadataRequest.current++; evidenceRequest.current++; detailGeneration.current++;
    metadataAbort.current?.abort(); metadataAbort.current = null;
    setMetadataResult(null); setMetadataProgress(null); setMetadataError(""); setDetailResult(null);
    setEvidence({}); setEvidenceLoading(null); setEvidenceError(""); setMockLoading("");
  }, [viewKey]);
  useEffect(() => {
    if (rulesOmitted) {
      setRuleDraft(""); setEvidence({}); setDraftNotice(""); setBulkResult(null); setTargetSelection({ key: "", targets: [] }); setEvidenceError("");
    } else if (lastRuleAccess.current && currentSession) {
      setRuleDraft(json(currentSession.rules));
    }
    lastRuleAccess.current = rulesOmitted;
  }, [rulesOmitted, currentSession?.sessionId]);
  useEffect(() => {
    if (!session || session.workspaceId !== workspace) return;
    const latest = sessions.find((s) => s.sessionId === session.sessionId && s.workspaceId === workspace);
    if (latest) setSession(latest);
  }, [session?.sessionId, sessions, workspace]);
  useEffect(() => {
    let active = true;
    setRoute(null); setRouteError("");
    if (!online || !currentSession?.routeId || currentSession.workspaceId !== workspace) return;
    void call("network.route", workspace, { routeId: currentSession.routeId }).then(value => {
      if (active) setRoute(value);
    }).catch(error => {
      if (active) setRouteError(error instanceof Error ? error.message : "代理连接记录读取失败");
    });
    return () => { active = false; };
  }, [workspace, currentSession?.sessionId, currentSession?.routeId, online, sessions]);
  useEffect(() => {
    if (!online || (!snapshotId && (!session || session.workspaceId !== workspace))) return;
    let active = true;
    const version = scope.current.version;
    const request = ++flowRequest.current;
    setLoadError("");
    const page = snapshotId
      ? call("network.snapshotFlows", workspace, { snapshotId, limit: 50 })
      : call("network.flows", workspace, { sessionId: session!.sessionId, limit: 50 });
    void page.then((value) => {
      if (active && current(version) && request === flowRequest.current) setFlowResult({ key: viewKey, ...value });
    }).catch((error) => {
      if (active && current(version) && request === flowRequest.current) setLoadError(error instanceof Error ? error.message : "流量读取失败");
    });
    return () => { active = false; };
  }, [viewKey, online]);
  useEffect(() => {
    if (!online) return;
    let active = true;
    setHistoryError("");
    const request = ++historyRequest.current;
    setHistoryCursor("");
    void call("network.snapshots", workspace, { limit: 50 }).then((value) => {
      if (active && mounted.current && request === historyRequest.current) { setSnapshots(value.snapshots.filter((item) => item.workspaceId === workspace)); setHistoryCursor(value.nextCursor); }
    }).catch((error) => {
      if (active && mounted.current && request === historyRequest.current) setHistoryError(error instanceof Error ? error.message : "历史快照读取失败");
    });
    return () => { active = false; };
  }, [workspace, online, historyRevision]);
  useEffect(() => {
    if (!snapshotId || !online) return;
    let active = true;
    const version = scope.current.version;
    void call("network.snapshotInfo", workspace, { snapshotId }).then(value => {
      if (active && current(version) && value.snapshotId === snapshotId && value.workspaceId === workspace) setSelectedSnapshot(value);
    }).catch(error => { if (active && current(version)) setHistoryError(error instanceof Error ? error.message : "快照摘要读取失败"); });
    return () => { active = false; };
  }, [workspace, snapshotId, online, historyRevision]);
  async function refreshFlows(more = false) {
    if (!session && !snapshotId || !online || pageBusy) return;
    const version = scope.current.version;
    const request = ++flowRequest.current;
    const cursor = more && flowResult.key === viewKey ? flowResult.nextCursor : "";
    if (more && !cursor) return;
    setPageBusy(true);
    try {
      const value = await (snapshotId
        ? call("network.snapshotFlows", workspace, { snapshotId, cursor, limit: 50 })
        : call("network.flows", workspace, { sessionId: session!.sessionId, cursor, limit: 50 }));
      if (current(version) && request === flowRequest.current) {
        setFlowResult(previous => ({ key: viewKey, ...value, flows: more && previous.key === viewKey ? [...previous.flows, ...value.flows] : value.flows }));
        setLoadError("");
      }
    } finally { if (mounted.current) setPageBusy(false); }
  }
  async function moreHistory() {
    if (!historyCursor || pageBusy || !online) return;
    const version = scope.current.version;
    const request = ++historyRequest.current;
    setPageBusy(true);
    try {
      const value = await call("network.snapshots", workspace, { cursor: historyCursor, limit: 50 });
      if (current(version) && request === historyRequest.current) { setSnapshots(previous => [...previous, ...value.snapshots]); setHistoryCursor(value.nextCursor); }
    } finally { if (mounted.current) setPageBusy(false); }
  }
  async function saveRuleRevision() {
    if (!currentSession || !online || !rawAvailable.current) throw new Error(rulesUnavailable);
    if (savingRulesRef.current) throw new Error("规则正在保存，请等待此请求完成。");
    const owner = applyScope.current;
    const parsed = parseNetworkRules(rules);
    const canonical = JSON.stringify(parsed);
    savingRulesRef.current = true; setSavingRules(true);
    try {
      const saved = await call("network.rules.save", workspace, { rules: parsed });
      if (saved.workspaceId !== workspace || !saved.revision) throw new Error("规则版本身份不一致。");
      if (mounted.current && applyScope.current === owner) setSavedDraft({ workspace, sessionId: currentSession.sessionId, canonical, revision: saved.revision });
      return saved.revision;
    } finally { savingRulesRef.current = false; if (mounted.current) setSavingRules(false); }
  }
  async function applyRulesToSelectedSessions() {
    if (!session || applyingRef.current || !online) return;
    if (!rawAvailable.current) throw new Error(rulesUnavailable);
    parseNetworkRules(rules);
    const owner = applyScope.current;
    applyingRef.current = true;
    setApplying(true);
    try {
      const revision = reusableRuleRevision(workspace, rules, currentSession, savedDraft) || await saveRuleRevision();
      if (!mounted.current || applyScope.current !== owner) return;
      const selections = mockStateSelections(revision, selectedTargets, stateChoices);
      const result = await applyNetworkTargets(workspace, selectedTargets, sessions, revision, call, selections);
      if (mounted.current && applyScope.current === owner) {
        setBulkResult({ workspace, sourceId: session.sessionId, result });
        setTargetSelection({ key: "", targets: [] });
        setSelectionNotice("");
      }
    } finally {
      applyingRef.current = false;
      if (mounted.current) setApplying(false);
    }
  }
  async function reviewRules() {
    if (reviewing || applyingRef.current || !currentReviewDraft.current) return;
    const draft = currentReviewDraft.current;
    if (reviewPendingRef.current === draft.version) return;
    if (draft.flowIds.some((id) => !flows.some((flow) => flow.flowId === id))) {
      setReviewError({ version: draft.version, message: "所选样本已不在当前已加载流量中；请清除样本选择后重新选择。" }); return;
    }
    reviewPendingRef.current = draft.version;
    setReviewPending(draft.version); setReviewed(null); setReviewError(null);
    try {
      const result = await reviewNetworkDraft(draft, () => mounted.current && reviewScope.current.version === draft.version ? currentReviewDraft.current : null, call);
      if (result) setReviewed(result);
    } catch (error) {
      if (mounted.current && reviewScope.current.version === draft.version)
        setReviewError({ version: draft.version, message: error instanceof Error ? error.message : "草稿审查失败，请检查规则后重新审查。" });
    } finally {
      if (mounted.current && reviewScope.current.version === draft.version) { reviewPendingRef.current = null; setReviewPending(null); }
    }
  }
  async function captureSnapshot() {
    if (!session || snapshotId || capturing) return;
    const version = scope.current.version;
    setCapturing(true);
    try {
      const value = await call("network.snapshot", workspace, { sessionId: session.sessionId });
      if (current(version) && value.workspaceId === workspace) {
        setSnapshots((previous) => [value, ...previous.filter((item) => item.snapshotId !== value.snapshotId)]);
        setSelectedSnapshot(value);
        setSnapshotId(value.snapshotId);
        setDetail(null);
        setHistoryRevision((previous) => previous + 1);
      }
    } finally {
      if (mounted.current) setCapturing(false);
    }
  }
  const workspaceSessions = sessions.filter((item) => item.workspaceId === workspace);
  const currentSessions = workspaceSessions.filter((item) => item.state !== "ended");
  const endedSessions = workspaceSessions.filter((item) => item.state === "ended");
  const workspaceSnapshots = snapshots.filter((item) => item.workspaceId === workspace);
  const sessionRow = (s: Session) => (
    <button
      className={
        "session-row " +
        (!snapshotId && session?.sessionId === s.sessionId ? "selected" : "")
      }
      key={s.sessionId}
      onClick={() => {
        setSession(s);
        setSnapshotId("");
        setRuleDraft(s.rulesOmitted ? "" : json(s.rules)); setDraftNotice("");
        setDetail(null);
      }}
    >
      <strong>
        {s.deviceId ? deviceLabel(devices.find((d) => d.deviceId === s.deviceId), s.deviceId) : "独立网络会话"}
      </strong>
      <small>
        {s.address} · {names[s.state] ?? s.state} · 修订 {s.generation}
      </small>
      <span>
        {s.state === "ended" ? "会话已关闭" : s.state === "paused" ? "监听已暂停" : s.owner.kind === "run"
          ? "运行持有 · 正在执行或收尾"
          : "操作者持有 · 保持开启"}
      </span>
      {s.rulesOmitted && <small>规则正文未提供</small>}
    </button>
  );
  return (
    <>
      <NetworkTestSessionsOverview key={workspace} workspace={workspace} devices={devices} online={online} />
      <details key={workspace + ":diagnostics"}>
        <summary>进入诊断与 Mock 工具</summary>
        <p className="muted">以下内容包含会话地址、路由、网络采集、证书、修订和 Mock 技术信息，仅供诊断和高级操作使用。</p>
        <div className="network-layout">
      <aside className="panel">
        <h2>手工网络会话</h2>
        <NetworkSessionCreator key={workspace} initiallyOpen={!currentSessions.length}>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              const f = new FormData(e.currentTarget);
              void perform(async () => {
                const version = scope.current.version;
                const deviceId = String(f.get("device") ?? "");
                if (automaticNetwork) {
                  if (!deviceId) throw new Error("请选择要连接的设备。");
                  const value = await call("network.open", workspace, { automatic: true, deviceId, rules: [] }).catch((error: unknown) => {
                    if (error instanceof StudioError && automaticNetworkErrors[error.code])
                      throw new StudioError(error.code, automaticNetworkErrors[error.code], error.data, error.request);
                    throw error;
                  });
                  if (current(version)) {
                    setSession(value);
                    setSnapshotId("");
                    setRuleDraft(value.rulesOmitted ? "" : json(value.rules)); setDraftNotice("");
                  }
                  return;
                }
                const routeKind = f.get("routeKind");
                const routeRequest: ProxyRouteRequest | undefined = routeKind === "reverse"
                  ? { kind: "reverse", devicePort: Number(f.get("devicePort")) }
                  : routeKind === "direct" ? { kind: "direct", ...(f.get("advertiseHost") ? { advertiseHost: String(f.get("advertiseHost")) } : {}) } : undefined;
                if (routeRequest && !deviceId) throw new Error("设备连接方式需要明确选择关联设备；电脑客户端请选择只开启代理。");
                const params = {
                  listenAddress: String(f.get("listen") ?? ""),
                  sourceAddress: String(f.get("source") ?? ""),
                  rules: [],
                };
                const value = routeRequest
                  ? await call("network.open", workspace, { ...params, deviceId, route: routeRequest })
                  : await call("network.open", workspace, { ...params, ...(deviceId ? { deviceId } : {}) });
                if (current(version)) {
                  setSession(value);
                  setSnapshotId("");
                  setRuleDraft(value.rulesOmitted ? "" : json(value.rules)); setDraftNotice("");
                }
              }, "监听已建立；这不证明设备流量或 CA 信任。");
            }}
          >
            <label>
              目标设备
              <select key={deviceId} name="device" defaultValue={deviceId} required={automaticNetwork}>
                <option value="">无关联设备 / 电脑客户端</option>
                {devices.map((d) => (
                  <option value={d.deviceId} key={d.deviceId}>
                    {deviceLabel(d)} · {d.platform}
                  </option>
                ))}
              </select>
            </label>
            <label className="check-label">
              <input type="checkbox" checked={automaticNetwork} onChange={(event) => setAutomaticNetwork(event.target.checked)} />
              自动配置设备连接
            </label>
            {automaticNetwork && <p className="muted">自动读取当前地址并建立对应连接。iPhone 请先准备 Agent，并与 Mac 连接同一网络；无需手填 IP。后续系统授权与证书信任按实际状态继续。</p>}
            {!automaticNetwork && <fieldset>
              <legend>手动地址配置</legend>
            <label>
              这台 Mac 的监听地址
              <input name="listen" required placeholder="192.168.1.2:端口" />
            </label>
            <label>
              客户端源 IP
              <input name="source" required placeholder="192.168.1.3" />
            </label>
            <label>
              客户端连接方式
              <select name="routeKind" defaultValue="manual">
                <option value="manual">只开启代理，手动配置客户端</option>
                <option value="direct">直连 Mac（局域网 / iOS 模拟器）</option>
                <option value="reverse">ADB / HDC 反向端口映射</option>
              </select>
            </label>
            <label>
              直连时公布的 Mac IP
              <input name="advertiseHost" placeholder="监听具体 IP 时可留空" />
            </label>
            <label>
              反向映射的手机端口
              <input name="devicePort" type="number" min={1025} max={65535} placeholder="需显式填写，如 18899" />
            </label>
            <p className="muted">反向映射时监听地址和源 IP 都使用 127.0.0.1；直连真机时填写实际局域网 IP。</p>
            </fieldset>}
            <button disabled={!online}>建立网络会话</button>
          </form>
        </NetworkSessionCreator>
        <button
          disabled={!online}
          onClick={() =>
            void perform(async () => {
              const result = await call(
                "network.ca",
                workspace,
              );
              if (mounted.current) setCA(result.pem);
            })
          }
        >
          查看本机测试 CA
        </button>
        {ca && <>
          <p className="muted">同一台 Mac 的工作区与抓包窗口共用此测试 CA。读取证书不会安装或信任它，目标 App 是否接受 HTTPS 仍需实际验证。</p>
          <textarea readOnly aria-label="本机测试 CA 公共证书" value={ca} />
        </>}
        <h3>当前与待处理会话 · {currentSessions.length}</h3>
        {currentSessions.map(sessionRow)}
        {!currentSessions.length && <p className="muted">没有当前活动或待处理的会话。可在上方选择设备建立网络会话。</p>}
        <details key={workspace + ":ended"}>
          <summary>已结束会话 · {endedSessions.length}{!snapshotId && session?.state === "ended" && session.workspaceId === workspace ? " · 当前正在查看" : ""}</summary>
          <p className="muted">已关闭的会话记录；查看记录不会重新开启监听。更多会话沿用页面的“加载更多网络会话”入口。</p>
          {endedSessions.map(sessionRow)}
          {!endedSessions.length && <p className="muted">已加载的列表中没有已结束会话。</p>}
        </details>
        {currentSession && <div className="details-card">
          <h3>客户端代理连接</h3>
          {routeError && <p role="status" className="warning-text">{routeError}</p>}
          {route ? <>
            <p>{route.kind === "reverse" ? "反向映射" : "直连"} · {route.state}</p>
            <code>{route.proxyAddress}</code>
            {route.errorCode && <p className="warning-text">{route.errorCode}</p>}
            <p className="muted">连接记录不代表 App 已发送流量；以实际捕获的请求为准。</p>
          </> : !currentSession.routeId && <p className="muted">代理监听独立开启，在需要抓包的客户端中配置该代理地址。</p>}
          {!snapshotId && currentSession.workspaceId === workspace && <NetworkCaptureControls
            key={JSON.stringify([workspace, currentSession.sessionId])} workspace={workspace} session={currentSession}
            devices={devices} online={online} perform={perform} closable
            appIds={currentSession.capture?.scope.requested.appIds ?? (currentSession.deviceId && deviceApps[currentSession.deviceId] ? [deviceApps[currentSession.deviceId]] : [])}
            authority={currentSession.capture?.scope.authority ?? { kind: "manual", principalId: currentSession.owner.principalId }}
            manualPrincipalId={currentSession.owner.kind === "manual" ? currentSession.owner.principalId : undefined}
            onChange={setSession} />}
        </div>}
        <details key={workspace + ":snapshots"}>
          <summary>历史快照 · {workspaceSnapshots.length}{snapshotId ? " · 当前正在查看" : ""}</summary>
          <p className="muted">保存的单个时点记录，与已结束会话分开查看。</p>
          <div className="panel-heading">
            <h3>历史快照</h3>
            <button className="subtle" disabled={!online} onClick={() => setHistoryRevision((value) => value + 1)}>刷新历史</button>
          </div>
          {historyError && <p className="warning-text" role="status">{historyError}</p>}
          {workspaceSnapshots.map((item) => (
            <button
              className={"session-row " + (snapshotId === item.snapshotId ? "selected" : "")}
              key={item.snapshotId}
              onClick={() => { setSelectedSnapshot(item); setSnapshotId(item.snapshotId); setDetail(null); }}
            >
              <strong>{item.deviceId ? deviceLabel(devices.find((device) => device.deviceId === item.deviceId), item.deviceId) : "独立网络会话"}</strong>
              <small>{date(item.createdAt)} · 修订 {item.generation}</small>
              <span>{item.reason === "borrow" ? "运行借用前" : "手工保存"} · {snapshotState[item.state as keyof typeof snapshotState]}</span>
            </button>
          ))}
          {historyCursor && <button disabled={!online || pageBusy} onClick={() => void perform(moreHistory)}>加载更多快照</button>}
          {!workspaceSnapshots.length && !historyError && <p className="muted">还没有保存的快照。</p>}
        </details>
      </aside>
      <section className="panel">
        <div className="panel-heading">
          <h2>{snapshotId ? "历史快照 · 只读" : "当前会话流量"}</h2>
          {snapshotId && <button disabled={!online || pageBusy} onClick={() => void perform(async () => { setHistoryRevision(value => value + 1); await refreshFlows(); })}>刷新此快照</button>}
          {!snapshotId && <div className="actions">
            <button disabled={!online || !session || capturing} onClick={() => void perform(() => refreshFlows())}>刷新流量</button>
            <button disabled={!online || !session || capturing || session.owner.kind === "run"} onClick={() => void perform(captureSnapshot, "已保存当前时点的流量快照。")}>{capturing ? "正在保存…" : "保存快照"}</button>
          </div>}
        </div>
        <p className="muted">
          经设备的代理端口，仅表示路由归属。L3 TLS、规则命中与业务检查分别证明。
        </p>
        {snapshotId ? snapshot ? (
          <div className="network-status">
            <Badge state={snapshot.state === "unresolved" ? "undetermined" : "skip"}>{snapshotState[snapshot.state as keyof typeof snapshotState]}</Badge>
            <span>保存于 {date(snapshot.createdAt)} · 修订 {snapshot.generation} · 在途 {snapshot.inFlight}</span>
            <p className="muted">{snapshot.reason === "borrow" ? "运行借用前的原手工绑定" : "手工保存的单个时点"}；仅此记录的流量，不跟随当前会话变化。</p>
            {snapshot.state === "captured" && <p className="muted">这是单个时点记录；之后的流量不会追加到此记录。</p>}
            {snapshot.state === "sealing" && <p className="warning-text">仍在等待原绑定的流量生产者关闭，尚未封存。</p>}
            {snapshot.state === "unresolved" && <p className="warning-text">原绑定的流量收尾未决；此记录不能作为完整封存结果。</p>}
            <FrozenMockStates snapshot={snapshot.mockState} />
          </div>
        ) : <p className="warning-text" role="status">所选历史快照不可用；没有替换成当前会话。</p> : session && (
          <div className="network-status">
            <Badge state={session.state === "active" ? "ready" : "unknown"} />
            <span>
              {session.address} · 修订 {session.generation}
            </span>
            {session.state === "paused" && (
              <strong>配置保留，恢复等待相关关键资源闭合。</strong>
            )}
          </div>
        )}
        {loadError && <p className="warning-text" role="status">{loadError}</p>}
        {!snapshotId && currentSession && <MockStatePanel session={currentSession} online={online} select={choice => setStateChoices(previous => [...previous.filter(item => item.pin.ruleId !== choice.pin.ruleId), choice])} />}
        {!snapshotId && stateChoices.length > 0 && <p role="status">下次应用的明确状态选择：{stateChoices.map(choice => `${choice.pin.ruleId} / 代次 ${choice.pin.generation}`).join("；")}。当前绑定尚未切换。<button onClick={() => setStateChoices([])}>清除选择</button></p>}
        {!snapshotId && session && <p className="muted">显示此会话所有 Mock 修订的流量。分页固定本次列表范围；进行中的内容可继续更新，刷新会重新取得列表范围。</p>}
        {flowResult.key === viewKey && flowResult.nextCursor && <button disabled={!online || pageBusy} onClick={() => void perform(() => refreshFlows(true))}>{pageBusy ? "正在读取…" : "加载更多流量"}</button>}
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>方法 / 路径</th>
                <th>状态</th>
                <th>证据层级</th>
                <th>规则</th>
              </tr>
            </thead>
            <tbody>
              {flows.map((f) => (
                <tr
                  key={f.flowId}
                  onClick={() => setDetail(f)}
                  tabIndex={0}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") setDetail(f);
                  }}
                >
                  <td>
                    <strong>{f.methodPreview}{f.methodTruncated ? "…" : ""}</strong>
                    <small>{f.urlPreview}{f.urlTruncated ? "…（地址已截断）" : ""}</small>
                  </td>
                  <td>
                    {f.status ?? "—"}
                    <small data-flow-lifecycle={f.lifecycle}>{flowLifecycleLabel(f)}</small>
                    {f.incomplete ? " · 未完成" : ""}
                    {f.truncated ? " · 截断" : ""}
                  </td>
                  <td>{f.sourceLevel}</td>
                  <td>{f.ruleIdPreview || "—"}{f.ruleIdTruncated ? "…" : ""}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {!flows.length && (
          <Empty
            title={snapshotId ? "此快照没有流量记录" : "尚未观察到流量"}
            detail={snapshotId ? "只显示所选快照实际保存的对象。" : "端口监听就绪不代表 App 已经使用代理。"}
          />
        )}
      </section>
      <aside className="panel inspector">
        <h2>{selectedFlow ? "请求详情" : snapshotId ? "快照信息" : "Mock 规则"}</h2>
        {snapshotId && rulesOmitted && <p className="muted" role="status">{rulesUnavailable}</p>}
        {selectedFlow ? (
          <>
            <button className="subtle" onClick={() => setDetail(null)}>
              {snapshotId ? "← 返回快照信息" : "← 编辑规则"}
            </button>
            <p className="muted">列表展示请求摘要。下方可读取完整已存元数据，以及原始地址、请求／响应头和正文证据；不会用截断地址生成 Mock。</p>
            <button disabled={!online || rulesOmitted || metadataBusy} onClick={() => void readMetadata()}>{metadataBusy ? "正在读取完整已存元数据…" : "读取完整已存元数据"}</button>
            {metadataBusy && <><p role="status">已读取 {metadataProgress.loaded} / {metadataProgress.total || "待确认"} bytes（上限 128 MiB）</p><button onClick={() => { metadataRequest.current++; metadataAbort.current?.abort(); metadataAbort.current = null; setMetadataProgress(null); }}>取消后续读取</button></>}
            {metadataError && <p role="alert" className="warning-text">{metadataError}</p>}
            {!detail && <dl className="flow-facts"><dt>状态</dt><dd>{flowLifecycleLabel(selectedFlow)}</dd><dt>方法／地址摘要</dt><dd>{selectedFlow.methodPreview}{selectedFlow.methodTruncated ? "…" : ""} {selectedFlow.urlPreview}{selectedFlow.urlTruncated ? "…（地址已截断）" : ""}</dd><dt>内容编码</dt><dd>{savedStreamEncoding(null, "response")}</dd></dl>}
            {detail && <>
            {!snapshotId && !rulesOmitted && <NetworkDecoderPanel key={workspace + ":" + detail.flowId} workspace={workspace} flowId={detail.flowId} online={online} />}
            {!snapshotId && <FlowMockDraftAction flow={detail} rulesOmitted={rulesOmitted} online={online} loading={mockLoading === detail.flowId} create={() => void copyFlowAsRule(detail)} />}
            {evidenceError && <p className="warning-text" role="status">{evidenceError}</p>}
            {evidenceLoading && <button onClick={() => { evidenceRequest.current++; setEvidenceLoading(null); setEvidence({}); }}>取消证据读取并丢弃返回结果</button>}
            <p className="muted">下方状态字段为有界预览；较长字段仅显示前 200 字符，完整已存值请从元数据下载查看。</p>
            <dl className="flow-facts">
              <dt>流量状态</dt><dd>{flowLifecycleLabel(detail)}</dd>
              <dt>协议</dt><dd>{detail.protocol ?? "—"}{detail.grpc ? ` · gRPC ${detail.grpcFrameCount ?? 0} frame` : ""}</dd>
              <dt>原始请求体</dt><dd>{detail.requestSize ?? "未记录"} bytes · {detail.requestContentType?.slice(0, 200) ?? "未知"} · {savedStreamEncoding(detail, "request")}</dd>
              <dt>原始响应体</dt><dd>{detail.responseSize ?? "未记录"} bytes · {detail.responseContentType?.slice(0, 200) ?? "未知"} · {savedStreamEncoding(detail, "response")}</dd>
              {detail.forwardedRequestSize !== undefined && <><dt>修改后转发请求体</dt><dd>{detail.forwardedRequestSize} bytes</dd></>}
              {detail.deliveredResponseSize !== undefined && <><dt>修改后交付响应体</dt><dd>{detail.deliveredResponseSize} bytes</dd></>}
              {detail.grpc && <><dt>gRPC 结束</dt><dd>{detail.grpcStatus?.slice(0, 200) ?? "未收到 grpc-status"}{detail.grpcStatusMessage ? ` · ${detail.grpcStatusMessage.slice(0, 200)}` : ""}</dd></>}
              {!!detail.websocketFrameCount && <><dt>WebSocket</dt><dd>{detail.websocketFrameCount} frames{detail.streamChunkCount ? ` · 已提交 ${detail.streamChunkCount} 个数据批次` : ""}</dd></>}
            </dl>
            {metadataResult && <SavedMetadataInspector key={"metadata:" + workspace + ":" + snapshotId + ":" + detail.flowId} metadata={metadataResult} />}
            <FlowEvidenceInspector key={"evidence:" + workspace + ":" + snapshotId + ":" + detail.flowId} flow={detail} snapshotId={snapshotId} workspace={workspace} online={online && !rulesOmitted} payloads={rulesOmitted ? {} : evidence} loading={evidenceLoading} read={readEvidence} />
            {!rulesOmitted && <ProtoInspector key={"proto:" + selectionKey + ":" + detail.flowId} flow={detail} workspace={workspace} online={online}
              add={!snapshotId && currentSession?.workspaceId === workspace
                ? (params, patches) => addProtoPatchDraft(detail, params, patches) : undefined} />}
            {!snapshotId && !rulesOmitted && <JSONPatchEditor key={detail.flowId + ":json"} flow={detail} online={online} add={(direction, patches) => addJSONPatchDraft(detail, direction, patches)} />}
            </>}
          </>
        ) : snapshotId ? (
          <>
            <p className="muted">历史快照只读；查看它不会恢复监听、修改规则或证明设备 CA 信任。</p>
            {snapshot && <details><summary>快照诊断详情</summary><pre>{json({ snapshotId: snapshot.snapshotId, sessionId: snapshot.sessionId, deviceId: snapshot.deviceId, bindingId: snapshot.bindingId, generation: snapshot.generation, reason: snapshot.reason, state: snapshot.state, borrowedBy: snapshot.borrowedBy, expiresAt: snapshot.expiresAt })}</pre></details>}
            {currentSession && <NetworkCaptureStatus session={currentSession} device={devices.find(device => device.deviceId === currentSession.deviceId)} />}
            {session && <button onClick={() => { setSnapshotId(""); setRuleDraft(session.rulesOmitted ? "" : json(session.rules)); setDetail(null); }}>返回当前会话</button>}
          </>
        ) : (
          <>
            <SessionRuleEditor session={currentSession?.workspaceId === workspace ? currentSession : null} online={online} source={currentSession?.workspaceId === workspace ? rules : ""} notice={draftNotice} change={setRuleDraft}
              review={() => void reviewRules()} reviewing={reviewing || applying}
              apply={() => void perform(applyRulesToSelectedSessions)} applyDisabled={!selectedTargets.length || staleTargets || applying || reviewing || savingRules} />
            <button disabled={!online || !currentSession || rulesOmitted || applying || savingRules} onClick={() => void perform(async () => { await saveRuleRevision(); }, "规则修订已保存，当前会话未切换。")}>{savingRules ? "正在保存…" : "保存为新修订（不应用）"}</button>
            {draftRevision && <p>本草稿复用已保存修订 <code>{draftRevision}</code>。再次保存为新修订会得到独立的共享状态。</p>}
            <NetworkReviewSamples flows={flows} selected={sampleIds} disabled={!online || !currentSession || rulesOmitted || applying}
              toggle={(flowId) => { invalidateReview(); setSampleSelection({ key: reviewKey, ids: sampleIds.includes(flowId) ? sampleIds.filter((id) => id !== flowId) : [...sampleIds, flowId] }); }}
              clear={() => { invalidateReview(); setSampleSelection({ key: reviewKey, ids: [] }); }} />
            {reviewError?.version === reviewDraft.version && <p className="warning-text" role="alert">{reviewError.message}</p>}
            {reviewed && reviewed.draft.version === reviewDraft.version && reviewed.draft.sourceKey === reviewKey && <NetworkReviewReceipt review={reviewed.review} expired={!validReview} />}
            <NetworkApplyTargets workspace={workspace} sessions={sessions} devices={devices} sourceId={session?.sessionId ?? ""}
              selected={selectedTargets} online={online && !rulesOmitted && !applying}
              toggle={(candidate) => { setSelectionNotice(""); setTargetSelection({ key: selectionKey, targets: selectedTargets.some((target) => target.sessionId === candidate.sessionId)
                ? selectedTargets.filter((target) => target.sessionId !== candidate.sessionId) : [...selectedTargets, selectNetworkTarget(candidate, workspace)] }); }}
              remove={(sessionId) => { setSelectionNotice(""); setTargetSelection({ key: selectionKey, targets: selectedTargets.filter((target) => target.sessionId !== sessionId) }); }}
              clear={() => { setSelectionNotice(""); setTargetSelection({ key: selectionKey, targets: [] }); }} />
            {selectionNotice && <p className="warning-text" role="status">{selectionNotice}</p>}
            {staleTargets && <p className="warning-text" role="status">所选会话的修订、绑定或可用状态已变化；请清除旧目标并重新选择。</p>}
            {bulkResult?.workspace === workspace && bulkResult.sourceId === session?.sessionId && <NetworkApplyReceipt result={bulkResult.result} devices={devices} sessions={sessions} />}

          </>
        )}
      </aside>
        </div>
      </details>
    </>
  );
}
