import { parseNetworkRules } from "../network-rules";
import { configureMockSequence, mockResponse, mockStateSelections, reusableRuleRevision, type MockStateChoice } from "../network-state";
import { useEffect, useMemo, useRef, useState } from "react";
import { Camera, Check, ChevronRight, Copy, Download, Eye, MousePointer2, Play, RadioTower, RefreshCw, Search, Square, X } from "lucide-react";
import { call } from "../bridge";
import { deviceLabel } from "../device-state";
import { appendNetworkRuleDraft, flowJSONPatchRule, flowProtoPatchRule } from "../network-rules";
import { networkReviewLoss, networkReviewMatches, reviewNetworkDraft, type NetworkReviewDraft, type ReviewedNetworkDraft } from "../network-review";
import { flowMockRule } from "../network-flow-mock";
import { flowLifecycleLabel, readSavedFlowMetadata, type SavedFlowMetadata } from "../network-inspection";
import { applyNetworkTargets, networkTargetChanged, networkTargetReason, selectNetworkTarget, type NetworkApplyResult, type NetworkTarget } from "../network-targets";
import { FlowEvidenceInspector, GRPCMockTerminalEditor, JSONPatchEditor, NetworkDecoderPanel, preferredFlowBody, ProtoInspector, SavedMetadataInspector } from "./NetworkInspection";
import "../styles/network.css";
import type { Perform, Session } from "../types";
import type {
  Device,
  Flow,
  EvidencePayload,
  JSONPatchOperation,
  ProtoDecodeParams,
  ProtoPatch,
  NetworkReview,
  NetworkFlowSummary,
  NetworkMockSnapshot,
  NetworkMockStatePin,
  NetworkMockStateView,
  NetworkRule,
  NetworkSession,
  NetworkSnapshotSummary,
} from "../generated/protocol";
import {
  date,
  json,
  names,
} from "../components/ui";
import {
  Badge,
  Button,
  Dialog,
  EmptyState,
  StatusDot,
  Tabs,
  type BadgeTone,
} from "../ui";
export type NetworkSnapshot = NetworkSnapshotSummary;
const snapshotState: Partial<Record<NetworkSnapshotSummary["state"], string>> = {
  captured: "已记录",
  sealing: "保存中",
  sealed: "已保存",
};
const rulesUnavailable = "当前连接不提供规则正文";
function flowLocation(url: string) {
  try {
    const parsed = new URL(url);
    return { host: parsed.host || "—", path: `${parsed.pathname}${parsed.search}` || "/" };
  } catch {
    const match = url.match(/^[a-z]+:\/\/([^/]+)(.*)$/i);
    return match ? { host: match[1], path: match[2] || "/" } : { host: "—", path: url };
  }
}
function statusTone(status?: number): BadgeTone {
  if (status === undefined) return "muted";
  if (status >= 500) return "err";
  if (status >= 400) return "warn";
  if (status >= 200 && status < 300) return "ok";
  return "muted";
}
function methodClass(method: string) {
  switch (method.toUpperCase()) {
    case "POST": return "is-post";
    case "PUT":
    case "PATCH": return "is-write";
    case "DELETE": return "is-delete";
    case "OPTIONS":
    case "HEAD": return "is-weak";
    default: return "is-get";
  }
}
function captureTargetLabel(devices: Device[], deviceId?: string) {
  return deviceId
    ? deviceLabel(devices.find((device) => device.deviceId === deviceId), deviceId)
    : "Mac 本机";
}
function flowTime(at: string) {
  const value = new Date(at);
  if (Number.isNaN(value.getTime())) return "—";
  return value.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
}
function bytesLabel(value?: string) {
  return value ? `${value} bytes` : "—";
}
function CaptureSummary({ flow, size }: { flow: Flow; size?: string }) {
  return <dl className="capture-summary">
    <dt>方法</dt><dd><span className={"capture-method " + methodClass(flow.method)}>{flow.method}</span></dd>
    <dt>状态</dt><dd><Badge tone={statusTone(flow.status)}>{flow.status ?? "—"}</Badge></dd>
    <dt>协议</dt><dd>{flow.protocol ?? "—"}</dd>
    <dt>大小</dt><dd>{bytesLabel(size)}</dd>
    <dt>耗时</dt><dd>—</dd>
  </dl>;
}
function CaptureHeaders({ title, headers, loading, empty }: { title: string; headers?: Record<string, string>; loading: boolean; empty: string }) {
  const entries = Object.entries(headers ?? {});
  return <details className="capture-headers-block" open>
    <summary>{title}<span>{loading ? "读取中…" : entries.length}</span></summary>
    {entries.length ? <table>
      <tbody>{entries.map(([name, value]) => <tr key={name}><th title={name}>{name}</th><td title={value}>{value}</td></tr>)}</tbody>
    </table> : <p className="capture-empty-body">{loading ? "正在读取…" : empty}</p>}
  </details>;
}
export function SessionRuleEditor({ session, online, source, notice, change, review, reviewing = false, apply, applyDisabled = true }: {
  session: Session | null; online: boolean; source: string; notice: string;
  change: (value: string) => void; review: () => void; apply: () => void;
  reviewing?: boolean; applyDisabled?: boolean;
}) {
  const omitted = session?.rulesOmitted === true;
  const disabled = !online || !session || omitted;
  return <div className="capture-rule-editor">
    <div className="capture-section-head">
      <div>
        <strong>规则草稿</strong>
        <span>{omitted ? rulesUnavailable : "只改本地草稿；未勾选会话保持不变"}</span>
      </div>
      {session && <Badge tone={omitted ? "muted" : "info"}>{omitted ? "只读" : `版本 ${session.generation}`}</Badge>}
    </div>
    {!omitted && notice && <p className="capture-inline-notice" role="status">{notice}</p>}
    <textarea className="code-editor capture-rule-source" aria-label="Mock 规则 JSON" value={omitted ? "" : source}
      placeholder={omitted ? "规则正文未提供" : undefined} disabled={disabled} onChange={(event) => change(event.target.value)} />
    {!omitted && <GRPCMockTerminalEditor source={source} disabled={disabled} change={change} />}
    {!omitted && <MockSequenceEditor source={source} disabled={disabled} change={change} />}
    <div className="capture-form-actions">
      <Button size="sm" disabled={disabled || reviewing} onClick={review}>{reviewing ? "正在预览…" : "预览草稿"}</Button>
      <Button variant="primary" size="sm" disabled={disabled || applyDisabled} onClick={apply}>应用到勾选会话</Button>
    </div>
  </div>;
}
export function NetworkReviewSamples({ flows, selected, disabled, toggle, clear }: {
  flows: NetworkFlowSummary[]; selected: readonly string[]; disabled: boolean;
  toggle: (flowId: string) => void; clear: () => void;
}) {
  return <details className="capture-advanced">
    <summary><ChevronRight size={16} strokeWidth={1.75} />匹配样本 <span>已选 {selected.length}/100</span></summary>
    <p className="capture-hint">最多使用 100 条已加载请求；不选也可只校验规则。</p>
    <fieldset className="capture-choice-list" disabled={disabled}>
      <legend className="capture-sr-only">选择预览样本</legend>
      {flows.map((flow) => <label className="check-label" key={flow.flowId}>
        <input type="checkbox" checked={selected.includes(flow.flowId)} disabled={disabled || selected.length >= 100 && !selected.includes(flow.flowId)} onChange={() => toggle(flow.flowId)} />
        <span>{flow.methodPreview}{flow.methodTruncated ? "…" : ""} {flow.urlPreview}{flow.urlTruncated ? "…（地址已截断）" : ""}<small>{flow.flowId} · {flowLifecycleLabel(flow)}</small></span>
      </label>)}
      {!flows.length && <p className="muted">当前没有已加载的流量样本。</p>}
      <Button type="button" size="sm" disabled={disabled || !selected.length} onClick={clear}>清除样本</Button>
    </fieldset>
  </details>;
}
export function NetworkReviewReceipt({ review, expired = false }: { review: NetworkReview; expired?: boolean }) {
  const states = { matched: "命中规则", passthrough: "未命中，正常透传", unavailable: "原文不可回放" };
  return <div className="capture-receipt" role="status">
    <div className="capture-section-head">
      <strong>草稿预览</strong>
      <Badge tone={expired ? "warn" : "ok"}>{expired ? "已过期" : "已校验"}</Badge>
    </div>
    <p className="capture-hint">只做规则校验和匹配回放，未发送请求。</p>
    <dl className="capture-facts"><dt>预览 ID</dt><dd><code>{review.reviewId}</code></dd><dt>规则 hash</dt><dd><code>{review.rulesHash}</code></dd>
      <dt>协议 hash</dt><dd><code>{review.schemaHash}</code></dd><dt>规则数</dt><dd>{review.ruleCount}</dd>
      <dt>有效期</dt><dd>{date(review.createdAt)} ～ {date(review.expiresAt)}</dd></dl>
    {review.losses.length ? <details className="capture-advanced">
      <summary><ChevronRight size={16} strokeWidth={1.75} />预览限制 <span>{review.losses.length}</span></summary>
      <ul>{review.losses.map((loss, index) => <li key={index}>{networkReviewLoss(loss.code)}
      <small><code>{loss.code}</code>{loss.ruleId && ` · 规则 ${loss.ruleId}`}{loss.flowId && ` · 样本 ${loss.flowId}`}</small></li>)}</ul>
    </details> : <p className="capture-hint">未报告额外限制。</p>}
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
  return <fieldset className="capture-targets" disabled={!online}>
    <legend>应用目标</legend>
    <p className="capture-hint">只修改勾选会话；其他会话保持原规则。</p>
    {targets.map((session) => {
      const target = selected.find((item) => item.sessionId === session.sessionId);
      const reason = networkTargetReason(session, workspace);
      const changed = target && networkTargetChanged(target, sessions, workspace);
      return <label className="check-label" key={session.sessionId}>
        <input type="checkbox" checked={!!target} disabled={!online || !!reason && !target} onChange={() => toggle(session)} />
        <span>{captureTargetLabel(devices, session.deviceId)}
          {session.sessionId === sourceId ? "（当前编辑来源）" : ""}
          <small>{session.sessionId} · 代次 {session.generation} · Mock {session.mockRevision ?? session.rulesHash ?? "未绑定"}</small>
          {target && <small>已选代次 {target.generation} · {target.mockRevision ?? target.rulesHash ?? "未绑定"}</small>}
          <small>{reason ? `${reason} · ${names[session.state] ?? session.state}` : "可用 · 可应用"}</small>
          {changed && <strong className="warning-text">所选目标已变化，请重新选择。</strong>}
        </span>
      </label>;
    })}
    {missing.map((target) => <div className="capture-inline-notice" role="status" key={target.sessionId}>
      <strong>已选目标当前不可用</strong>
      <p>{captureTargetLabel(devices, target.deviceId)} · {target.sessionId}</p>
      <p>已选代次 {target.generation} · {target.mockRevision ?? target.rulesHash ?? "未绑定"} · 选择时 {names[target.state] ?? target.state}</p>
      <Button type="button" size="sm" onClick={() => remove(target.sessionId)}>取消此目标</Button>
    </div>)}
    {!targets.length && !missing.length && <p className="capture-hint">没有可应用的目标。</p>}
    <Button type="button" size="sm" disabled={!selected.length} onClick={clear}>清除目标</Button>
  </fieldset>;
}
export function NetworkApplyReceipt({ result, devices, sessions }: { result: NetworkApplyResult; devices: Device[]; sessions: Session[] }) {
  const labels: Record<string, string> = { applied: "已应用", pending_unbound: "修订已保存，绑定未生效", committed_unconfirmed: "本次修订已提交", not_started: "取消前未开始处理此目标", failed: "应用失败" };
  return <div className="capture-receipt" role="status">
    <div className="capture-section-head"><strong>应用结果</strong><Badge tone={result.state === "applied" ? "ok" : "warn"}>{result.state}</Badge></div>
    <p>规则 <code>{result.ruleRevision}</code> · MockSet <code>{result.mockSetId}</code></p>
    <p>{result.state === "applied" && result.results.every((item) => item.state === "applied") ? "所有所选会话均返回已应用。" : "并非所有所选会话已生效；每台设备的结果如下。"}</p>
    <ul>{result.results.map((item) => {
      const session = sessions.find((candidate) => candidate.sessionId === item.sessionId);
      const device = devices.find((candidate) => candidate.deviceId === session?.deviceId);
      return <li key={item.sessionId}>{session?.deviceId ? deviceLabel(device, session.deviceId) : "Mac 本机"} · {item.sessionId}：{labels[item.state] ?? item.state}
        {item.generation && ` · generation ${item.generation}`}{item.error && ` · ${item.error}`}</li>;
    })}</ul>
  </div>;
}
export function FlowMockDraftAction({ flow, rulesOmitted, online, loading, create }: {
  flow: Flow; rulesOmitted: boolean; online: boolean; loading: boolean; create: () => void;
}) {
  return <div className="capture-flow-action">
    {rulesOmitted && <p className="capture-hint" role="status">{rulesUnavailable}</p>}
    <Button variant="primary" size="sm" disabled={!online || rulesOmitted || loading || flow.lifecycle !== "closed" || !!flow.incomplete || !!flow.truncated} onClick={create}>{loading ? "正在读取…" : "从响应生成 Mock"}</Button>
  </div>;
}
export function MockSequenceEditor({ source, disabled, change }: { source: string; disabled: boolean; change: (value: string) => void }) {
  const rules = useMemo(() => { try { return (parseNetworkRules(source) as NetworkRule[]).filter(rule => rule.action === "mock"); } catch { return []; } }, [source]);
  const [chosen, setChosen] = useState("");
  const id = rules.some(rule => rule.id === chosen) ? chosen : rules[0]?.id ?? "";
  const [shared, setShared] = useState(false), [stateId, setStateId] = useState("");
  const [exhaustion, setExhaustion] = useState(""), [sequence, setSequence] = useState("[]"), [error, setError] = useState("");
  useEffect(() => {
    const rule = rules.find(rule => rule.id === id);
    setShared(!!rule?.state?.stateId); setStateId(rule?.state?.stateId ?? ""); setExhaustion(rule?.state?.exhaustion ?? "");
    setSequence(JSON.stringify(rule?.state?.sequence ?? (rule ? [{ count: 1, response: mockResponse(rule) }] : []), null, 2)); setError("");
  }, [source, id, rules]);
  return <details className="capture-advanced"><summary><ChevronRight size={16} strokeWidth={1.75} />响应序列与状态</summary>
    <p className="capture-hint">不设置 state 时保持静态响应；同一修订内的 stateId 共享计数。</p>
    {!rules.length ? <p>先创建一条 Mock 响应规则。</p> : <form onSubmit={event => { event.preventDefault(); try { if (shared && !stateId) throw new Error("请输入共享 stateId。"); change(configureMockSequence(source, id, shared ? stateId : "", exhaustion, sequence)); setError(""); } catch (error) { setError(error instanceof Error ? error.message : "序列无效"); } }}>
      <fieldset disabled={disabled}><legend>写入规则草稿，不应用</legend>
        <label>Mock 规则<select value={id} onChange={event => setChosen(event.target.value)}>{rules.map(rule => <option key={rule.id}>{rule.id}</option>)}</select></label>
        <label>状态范围<select value={shared ? "shared" : "binding"} onChange={event => setShared(event.target.value === "shared")}><option value="binding">此绑定独立</option><option value="shared">同修订共享 stateId</option></select></label>
        {shared && <label>共享 stateId<input value={stateId} maxLength={120} required onChange={event => setStateId(event.target.value)} /></label>}
        <label>响应段（JSON，每段包含 count 和 response）<textarea className="code-editor" aria-label="Mock 响应序列" value={sequence} onChange={event => setSequence(event.target.value)} /></label>
        <label>耗尽后<select required value={exhaustion} onChange={event => setExhaustion(event.target.value)}><option value="" disabled>请选择明确行为</option><option value="failClosed">代理明确失败（503）</option><option value="passThrough">转发原请求到上游</option><option value="repeatLast">继续使用最后一个响应</option></select></label>
        <Button type="submit" size="sm">写入序列草稿</Button>
      </fieldset>{error && <p role="alert">{error}</p>}
    </form>}
  </details>;
}

function StateRow({ session, pin, online, select }: { session: NetworkSession; pin: NetworkMockStatePin; online: boolean; select: (choice: MockStateChoice) => void }) {
  const [view, setView] = useState<NetworkMockStateView | null>(null), [error, setError] = useState(""), [busy, setBusy] = useState(false);
  useEffect(() => { let active = true; setView(null); setError(""); if (online) void call("network.mockState.get", session.workspaceId, { stateRef: pin.stateRef, generation: pin.generation }).then(value => { if (active) setView(value); }).catch(error => { if (active) setError(String(error)); }); return () => { active = false; }; }, [session.workspaceId, session.bindingId, pin.stateRef, pin.generation, online]);
  async function reset() {
    if (!view || busy) return; setBusy(true); setError("");
    try { const next = await call("network.mockState.reset", session.workspaceId, { stateRef: pin.stateRef, expectedGeneration: view.state.headGeneration }); setView({ state: next.state, generation: view.generation }); }
    catch (error) { setError(String(error)); } finally { setBusy(false); }
  }
  async function refresh() { if (busy) return; setBusy(true); setError(""); try { setView(await call("network.mockState.get", session.workspaceId, { stateRef: pin.stateRef, generation: pin.generation })); } catch (error) { setError(String(error)); } finally { setBusy(false); } }
  return <div className="capture-state-row"><div className="capture-state-head"><strong>{pin.ruleId}</strong><span>代次 {pin.generation} · {!view ? "范围待确认" : view.state.scope === "shared" ? "共享" : "独立"}</span></div>
    <Button size="sm" disabled={!online || busy} onClick={() => void refresh()}>刷新状态</Button>
    {view && <><p className="capture-hint">此代次已分配 {view.generation.allocated} 次；最新代次 {view.state.headGeneration}。</p>
      <div className="capture-form-actions">
        <Button size="sm" disabled={!online || busy} onClick={() => void reset()}>新建代次</Button>
        <Button size="sm" disabled={!online || busy} onClick={() => select({ revision: session.ruleRevision!, sessionId: session.sessionId, scope: view.state.scope, pin: { ...pin, generation: view.state.headGeneration } })}>选择代次 {view.state.headGeneration}</Button>
      </div>
    </>}{error && <p role="alert">{error}</p>}
  </div>;
}

export function MockStatePanel({ session, online, select }: { session: NetworkSession; online: boolean; select: (choice: MockStateChoice) => void }) {
  if (!session.mockStates?.length || !session.ruleRevision || session.rulesOmitted) return null;
  return <section className="capture-subsection" aria-label="Mock 持久状态">
    <div className="capture-section-head"><strong>Mock 状态</strong><span>重置只建立新代次</span></div>
    {session.mockStates.map(pin => <StateRow key={`${session.bindingId}:${pin.ruleId}:${pin.generation}`} session={session} pin={pin} online={online} select={select} />)}
  </section>;
}

export function FrozenMockStates({ snapshot }: { snapshot?: NetworkMockSnapshot }) {
  if (!snapshot) return null;
  return <section className="capture-subsection" aria-label="已保存 Mock 状态">
    <div className="capture-section-head"><strong>快照 Mock 状态</strong><span>读取序号 {snapshot.asOf}</span></div>
    {snapshot.states.map(state => <p className="capture-kv" key={state.ruleId}>{state.ruleId} · 代次 {state.generation} · 分配 {state.bindingAllocated}/{state.globalAllocated}</p>)}
  </section>;
}
export function NetworkPage({
  workspace,
  devices,
  sessions,
  online,
  perform,
}: {
  workspace: string;
  devices: Device[];
  sessions: Session[];
  online: boolean;
  perform: Perform;
  deviceId?: string;
}) {
  const [selectedSessionId, setSelectedSessionId] = useState("");
  const [mainTab, setMainTab] = useState<"traffic" | "rules">("traffic");
  const [detailTab, setDetailTab] = useState<"request" | "response" | "decode" | "mock">("request");
  const [caOpen, setCAOpen] = useState(false);
  const [caBusy, setCABusy] = useState(false);
  const [copyNotice, setCopyNotice] = useState<{ message: string; tone: "ok" | "err" } | null>(null);
  const copyNoticeTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const [flowFilter, setFlowFilter] = useState("");
  const [flowResult, setFlowResult] = useState<{ key: string; flows: NetworkFlowSummary[]; nextCursor: string; highWatermark: string }>({ key: "", flows: [], nextCursor: "", highWatermark: "0" });
  const [selectedFlowId, setSelectedFlowId] = useState("");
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
  const [snapshots, setSnapshots] = useState<NetworkSnapshot[]>([]);
  const [historyCursor, setHistoryCursor] = useState("");
  const [pageBusy, setPageBusy] = useState(false);
  const [snapshotId, setSnapshotId] = useState("");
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
  function notifyToast(message: string, tone: "ok" | "err" = "ok") {
    if (copyNoticeTimer.current) clearTimeout(copyNoticeTimer.current);
    setCopyNotice({ message, tone });
    copyNoticeTimer.current = setTimeout(() => setCopyNotice(null), 2000);
  }
  async function copyText(value: string, message = "已复制") {
    try {
      await navigator.clipboard.writeText(value);
      notifyToast(message);
    } catch {
      notifyToast("复制失败");
    }
  }
  useEffect(() => () => {
    if (copyNoticeTimer.current) clearTimeout(copyNoticeTimer.current);
  }, []);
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
  const [ca, setCA] = useState("");
  const mounted = useRef(true);
  const scope = useRef({ key: "", version: 0 });
  const flowRequest = useRef(0);
  const historyRequest = useRef(0);
  const session = sessions.find((item) => item.workspaceId === workspace && item.sessionId === selectedSessionId) ?? null;
  const snapshot = snapshots.find((item) => item.snapshotId === snapshotId && item.workspaceId === workspace);
  const currentSession = sessions.find((item) => item.workspaceId === workspace && item.sessionId === (snapshot?.sessionId ?? session?.sessionId)) ?? null;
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
  const filter = flowFilter.trim().toLowerCase();
  const visibleFlows = filter ? flows.filter((flow) => {
    const location = flowLocation(flow.urlPreview);
    return [flow.methodPreview, flow.status === undefined ? "" : String(flow.status), location.host, location.path, flow.ruleIdPreview, flow.sourceLevel]
      .some((value) => value.toLowerCase().includes(filter));
  }) : flows;
  const selectedFlow = flows.find((flow) => flow.flowId === selectedFlowId) ?? null;
  const detail = selectedFlow && metadataResult?.key === viewKey && metadataResult.flow.flowId === selectedFlow.flowId ? metadataResult.flow : null;
  const detailId = useRef(selectedFlow?.flowId ?? "");
  detailId.current = selectedFlow?.flowId ?? "";
  const metadataBusy = metadataProgress?.key === viewKey && metadataProgress.flowId === selectedFlow?.flowId;
  const setDetail = (summary: NetworkFlowSummary | null) => {
    metadataAbort.current?.abort(); metadataAbort.current = null;
    metadataRequest.current++; detailGeneration.current++; evidenceRequest.current++; detailId.current = summary?.flowId ?? "";
    setSelectedFlowId(summary?.flowId ?? ""); setMetadataResult(null); setMetadataProgress(null); setMetadataError("");
    setEvidence({}); setEvidenceLoading(null); setEvidenceError(""); setMockLoading("");
    setDetailTab("request");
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
  useEffect(() => {
    if (!selectedFlow || !online || !rawAvailable.current) return;
    if (metadataResult?.key === viewKey && metadataResult.flow.flowId === selectedFlow.flowId) return;
    if (metadataProgress?.key === viewKey && metadataProgress.flowId === selectedFlow.flowId) return;
    void readMetadata();
  }, [selectedFlow?.flowId, viewKey, online]);
  async function readEvidence(reference: string) {
    if (!rawAvailable.current) { setEvidenceError(rulesUnavailable); return; }
    if (!reference || evidence[reference] || evidenceLoading === reference) return;
    const version = scope.current.version, generation = detailGeneration.current, request = ++evidenceRequest.current;
    const active = () => current(version) && generation === detailGeneration.current && request === evidenceRequest.current && rawAvailable.current;
    setEvidenceError("");
    setEvidenceLoading(reference);
    try {
      const value = await call("evidence.read", workspace, { evidenceId: reference });
      if (active()) setEvidence((previous) => ({ ...previous, [reference]: value }));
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
  function downloadRawData() {
    let bytes: Uint8Array | null = null;
    let name = "";
    if ((detailTab === "request" || detailTab === "response") && detail) {
      const body = preferredFlowBody(detail, detailTab);
      const payload = body ? evidence[body.reference] : undefined;
      if (body && payload) {
        bytes = Uint8Array.from(atob(payload.base64), (char) => char.charCodeAt(0));
        name = `${detail.flowId}-${body.kind}.bin`;
      }
    }
    if (!bytes && metadataResult) {
      bytes = metadataResult.bytes;
      name = `${metadataResult.flow.flowId}-metadata.json`;
    }
    if (!bytes) {
      notifyToast("暂无可下载数据", "err");
      return;
    }
    const url = URL.createObjectURL(new Blob([bytes as BlobPart], { type: "application/octet-stream" }));
    const anchor = document.createElement("a");
    anchor.href = url;
    anchor.download = name;
    anchor.click();
    setTimeout(() => URL.revokeObjectURL(url), 0);
    notifyToast("已开始下载");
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
    setMetadataResult(null); setMetadataProgress(null); setMetadataError(""); setSelectedFlowId("");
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
    if (!online || (!snapshotId && (!session || session.workspaceId !== workspace))) return;
    void readFlows(false, false);
  }, [viewKey, online]);
  useEffect(() => {
    if (!online) return;
    void readHistory(false, false);
  }, [workspace, online, historyRevision]);
  useEffect(() => {
    if (!snapshotId || !online) return;
    let active = true;
    const version = scope.current.version;
    void call("network.snapshotInfo", workspace, { snapshotId }).then(value => {
      if (active && current(version) && value.snapshotId === snapshotId && value.workspaceId === workspace)
        setSnapshots((previous) => [value, ...previous.filter((item) => item.snapshotId !== value.snapshotId)]);
    }).catch(error => { if (active && current(version)) setHistoryError(error instanceof Error ? error.message : "快照摘要读取失败"); });
    return () => { active = false; };
  }, [workspace, snapshotId, online, historyRevision]);
  async function readFlows(more: boolean, busy: boolean) {
    if ((!session && !snapshotId) || !online || (busy && pageBusy)) return;
    const version = scope.current.version;
    const request = ++flowRequest.current;
    const cursor = more && flowResult.key === viewKey ? flowResult.nextCursor : "";
    if (more && !cursor) return;
    if (busy) setPageBusy(true);
    setLoadError("");
    try {
      const value = await (snapshotId
        ? call("network.snapshotFlows", workspace, { snapshotId, cursor, limit: 50 })
        : call("network.flows", workspace, { sessionId: session!.sessionId, cursor, limit: 50 }));
      if (current(version) && request === flowRequest.current) {
        setFlowResult(previous => {
          if (more && previous.key === viewKey) {
            const known = new Set(previous.flows.map((flow) => flow.flowId));
            return { key: viewKey, ...value, flows: [...previous.flows, ...value.flows.filter((flow) => !known.has(flow.flowId))] };
          }
          const selected = previous.key === viewKey ? previous.flows.find((flow) => flow.flowId === selectedFlowId) : undefined;
          return { key: viewKey, ...value, flows: selected && !value.flows.some((flow) => flow.flowId === selected.flowId) ? [...value.flows, selected] : value.flows };
        });
      }
    } catch (error) {
      if (current(version) && request === flowRequest.current) setLoadError(error instanceof Error ? error.message : "流量读取失败");
    } finally { if (busy && mounted.current) setPageBusy(false); }
  }
  async function readHistory(more: boolean, busy: boolean) {
    const cursor = more ? historyCursor : "";
    if ((more && !cursor) || (busy && pageBusy) || !online) return;
    const version = scope.current.version;
    const request = ++historyRequest.current;
    if (busy) setPageBusy(true);
    if (!more) setHistoryCursor("");
    setHistoryError("");
    try {
      const value = await call("network.snapshots", workspace, { ...(cursor ? { cursor } : {}), limit: 50 });
      if (current(version) && request === historyRequest.current) {
        setSnapshots(previous => {
          if (more) return [...previous, ...value.snapshots];
          const listed = value.snapshots.filter((item) => item.workspaceId === workspace);
          const selected = previous.find((item) => item.snapshotId === snapshotId && item.workspaceId === workspace);
          return selected && !listed.some((item) => item.snapshotId === selected.snapshotId) ? [...listed, selected] : listed;
        });
        setHistoryCursor(value.nextCursor);
      }
    } catch (error) {
      if (current(version) && request === historyRequest.current) setHistoryError(error instanceof Error ? error.message : "历史快照读取失败");
    } finally { if (busy && mounted.current) setPageBusy(false); }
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
      if (mounted.current && applyScope.current === owner) {
        setSavedDraft({ workspace, sessionId: currentSession.sessionId, canonical, revision: saved.revision });
        notifyToast("规则已保存");
      }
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
  const onlineDevices = devices.filter((device) => device.presence?.status === "present");
  const macProxyAddress = "127.0.0.1:9100";
  const macSession = currentSessions.find((item) => item.address === macProxyAddress);
  async function openCapture(deviceId: string) {
    const value = await call("network.open", workspace, deviceId ? { deviceId } : {});
    setSelectedSessionId(value.sessionId);
    setSnapshotId("");
    setRuleDraft(value.rulesOmitted ? "" : json(value.rules));
    setDraftNotice("");
    setDetail(null);
    notifyToast("已开始抓包");
  }
  async function closeCapture(sessionId: string) {
    await call("network.close", workspace, { sessionId });
    notifyToast("已停止抓包");
  }
  async function openCA() {
    setCAOpen(true);
    if (ca || caBusy) return;
    setCABusy(true);
    try {
      const value = await call("network.ca", workspace);
      if (mounted.current) setCA(value.pem);
    } catch {
      if (mounted.current) {
        setCAOpen(false);
        notifyToast("证书读取失败", "err");
      }
    } finally {
      if (mounted.current) setCABusy(false);
    }
  }
  async function downloadCA() {
    if (caBusy) return;
    setCABusy(true);
    try {
      const pem = ca || (await call("network.ca", workspace)).pem;
      if (!ca) setCA(pem);
      const url = URL.createObjectURL(new Blob([pem], { type: "application/x-pem-file" }));
      const anchor = document.createElement("a");
      anchor.href = url;
      anchor.download = "vilox-ca.pem";
      anchor.click();
      setTimeout(() => URL.revokeObjectURL(url), 0);
      notifyToast("已开始下载");
    } catch {
      if (mounted.current) notifyToast("证书读取失败", "err");
    } finally {
      if (mounted.current) setCABusy(false);
    }
  }
  const sessionRow = (s: Session) => (
    <button
      className={
        "capture-session-row " +
        (!snapshotId && session?.sessionId === s.sessionId ? "selected" : "")
      }
      key={s.sessionId}
      onClick={() => {
        setSelectedSessionId(s.sessionId);
        setSnapshotId("");
        setRuleDraft(s.rulesOmitted ? "" : json(s.rules)); setDraftNotice("");
        setDetail(null);
      }}
    >
      <strong>
        {captureTargetLabel(devices, s.deviceId)}
      </strong>
      <small>
        {s.address} · {s.state === "ended" ? "已结束" : s.state === "paused" ? "已暂停" : "运行中"} · 代次 {s.generation}
      </small>
      {s.rulesOmitted && <span>规则未提供</span>}
    </button>
  );
  const detailURL = detail?.url ?? selectedFlow?.urlPreview ?? "";
  const detailMethod = detail?.method ?? selectedFlow?.methodPreview ?? "";
  let ruleCount = 0;
  try {
    ruleCount = (parseNetworkRules(rules) as NetworkRule[]).length;
  } catch {
    ruleCount = 0;
  }
  function openWorkspaceMenu() {
    const trigger = document.querySelector<HTMLButtonElement>(".workspace-menu .ui-menu-trigger");
    trigger?.click();
  }
  return <>
    <div className={"network-page" + (workspace ? "" : " is-empty")}>
      {!workspace ? (
        <EmptyState
          icon={<RadioTower size={32} strokeWidth={1.75} />}
          title="选择或创建工作区后开始抓包"
          description="从左上角选择已有工作区，或新建一个。"
          action={<Button variant="primary" onClick={openWorkspaceMenu}>新建工作区</Button>}
        />
      ) : (
        <div className="capture-workspace">
          <aside className="capture-rail" aria-label="开始抓包">
            <div className="capture-rail-head">
              <div className="capture-rail-title">
                <RadioTower size={16} strokeWidth={1.75} />
                <h1>开始抓包</h1>
              </div>
              <Badge tone={online ? "ok" : "muted"}>{online ? "在线" : "只读"}</Badge>
            </div>

            <div className="capture-rail-scroll">
              <section className="capture-device-group" aria-labelledby="capture-devices-label">
                <div className="capture-group-label" id="capture-devices-label">设备 <span>{onlineDevices.length}</span></div>
                <div className="capture-device-list">
                  {onlineDevices.map((device) => {
                    const sharedMac = device.platform === "ios" && device.kind === "simulator";
                    const active = currentSessions.find((item) => item.deviceId === device.deviceId ||
                      sharedMac && !item.deviceId && item.address === macProxyAddress);
                    return <div className={"capture-device" + (active ? " is-active" : "")} key={device.deviceId}>
                      <div className="capture-device-line">
                        <div className="capture-device-copy">
                          <div className="capture-device-name"><strong>{deviceLabel(device)}</strong></div>
                          <StatusDot tone={active ? "info" : "muted"} label={active ? (active.state === "paused" ? "已暂停" : "抓包中") : "空闲"} />
                        </div>
                        <Button size="sm" variant="secondary"
                          disabled={!online}
                          icon={active ? <Square size={16} strokeWidth={1.75} /> : <Play size={16} strokeWidth={1.75} />}
                          onClick={() => void perform(active ? () => closeCapture(active.sessionId) : () => openCapture(device.deviceId))}>
                          {active ? "停止" : "开始"}
                        </Button>
                      </div>
                      <div className="capture-device-proxy"
                        onClick={() => device.proxy ? void copyText(device.proxy.address, "已复制代理地址") : undefined}>
                        {device.proxy?.mode === "manual"
                          ? <span className="capture-manual-proxy">在 WLAN 设置里把代理设为 <code>{device.proxy.address}</code></span>
                          : device.proxy ? <span className="capture-manual-proxy">
                            {device.proxy.mode === "mac_system" ? "Mac 系统代理" : "自动代理"} · <code>{device.proxy.address}</code>
                          </span> : <span>代理地址待准备</span>}
                      </div>
                    </div>;
                  })}
                  {!onlineDevices.length && <p className="capture-rail-empty">暂无在线设备</p>}
                </div>
              </section>

              <section className="capture-device-group" aria-labelledby="capture-mac-label">
                <div className="capture-group-label" id="capture-mac-label">本机</div>
                <div className={"capture-device" + (macSession ? " is-active" : "")}>
                  <div className="capture-device-line">
                    <div className="capture-device-copy">
                      <div className="capture-device-name"><strong>Mac 本机</strong></div>
                      <StatusDot tone={macSession ? "info" : "muted"} label={macSession ? "抓包中" : "空闲"} />
                    </div>
                    <Button size="sm" variant="secondary" disabled={!online}
                      icon={macSession ? <Square size={16} strokeWidth={1.75} /> : <Play size={16} strokeWidth={1.75} />}
                      onClick={() => void perform(macSession ? () => closeCapture(macSession.sessionId) : () => openCapture(""))}>
                      {macSession ? "停止" : "开始"}
                    </Button>
                  </div>
                  <button type="button" className="capture-address" onClick={() => void copyText(macProxyAddress, "已复制代理地址")} title="点击复制代理地址">
                    {macProxyAddress}
                  </button>
                </div>
              </section>

              <section className="capture-device-group" aria-labelledby="capture-ca-label">
                <div className="capture-group-label" id="capture-ca-label">证书</div>
                <div className="capture-device capture-device--compact">
                  <div className="capture-device-line">
                    <div className="capture-device-copy">
                      <div className="capture-device-name"><strong>CA 证书</strong></div>
                      <StatusDot tone={ca ? "ok" : "muted"} label={ca ? "已获取" : "未获取"} />
                    </div>
                    <div className="capture-inline-actions">
                      <Button size="sm" variant="ghost" disabled={!online || caBusy} icon={<Eye size={16} strokeWidth={1.75} />} onClick={() => void openCA()}>查看</Button>
                      <Button size="sm" variant="ghost" disabled={!online || caBusy} icon={<Download size={16} strokeWidth={1.75} />} onClick={() => void downloadCA()}>下载</Button>
                    </div>
                  </div>
                </div>
              </section>
            </div>

            <div className="capture-history">
              <details className="capture-history-block">
                <summary>
                  <ChevronRight size={16} strokeWidth={1.75} />
                  <span>会话历史</span>
                  <small>{currentSessions.length + endedSessions.length}</small>
                </summary>
                <div className="capture-history-list">
                  {currentSessions.length > 0 && <div className="capture-history-label">运行中</div>}
                  {currentSessions.map(sessionRow)}
                  {endedSessions.length > 0 && <div className="capture-history-label">已结束</div>}
                  {endedSessions.map(sessionRow)}
                  {!currentSessions.length && !endedSessions.length && <p className="capture-rail-empty">还没有会话记录</p>}
                </div>
              </details>
              <details className="capture-history-block">
                <summary>
                  <ChevronRight size={16} strokeWidth={1.75} />
                  <span>快照</span>
                  <small>{workspaceSnapshots.length}</small>
                </summary>
                <div className="capture-history-list">
                  <div className="capture-history-actions">
                    <Button size="sm" variant="ghost" icon={<RefreshCw size={16} strokeWidth={1.75} />} disabled={!online} onClick={() => setHistoryRevision((value) => value + 1)}>刷新</Button>
                  </div>
                  {historyError && <p className="warning-text" role="status">{historyError}</p>}
                  {workspaceSnapshots.map((item) => (
                    <button type="button"
                      className={"capture-session-row" + (snapshotId === item.snapshotId ? " selected" : "")}
                      key={item.snapshotId}
                      onClick={() => { setSnapshotId(item.snapshotId); setDetail(null); }}
                    >
                      <strong>{captureTargetLabel(devices, item.deviceId)}</strong>
                      <small>{date(item.createdAt)} · 代次 {item.generation}</small>
                      <span>
                        <Badge tone={item.state === "sealed" ? "ok" : item.state === "sealing" ? "warn" : "muted"}>{snapshotState[item.state] ?? "保存失败"}</Badge>
                        {" "}{item.reason === "borrow" ? "运行前快照" : "手动快照"}
                      </span>
                    </button>
                  ))}
                  {historyCursor && <Button size="sm" variant="ghost" disabled={!online || pageBusy} onClick={() => void perform(() => readHistory(true, true))}>{pageBusy ? "正在加载…" : "加载更多"}</Button>}
                  {!workspaceSnapshots.length && !historyError && <p className="capture-rail-empty">还没有快照</p>}
                </div>
              </details>
            </div>
          </aside>

          <section className="capture-main" aria-label="流量与 Mock 规则">
            <div className="capture-main-bar">
              <Tabs
                items={[{ id: "traffic", label: "流量", count: flows.length }, { id: "rules", label: "Mock 规则" }]}
                value={mainTab}
                onChange={(id) => setMainTab(id as "traffic" | "rules")}
              />
              <label className={"capture-filter" + (mainTab === "rules" ? " is-disabled" : "")}>
                <Search size={16} strokeWidth={1.75} />
                <input
                  type="search"
                  value={flowFilter}
                  disabled={mainTab === "rules"}
                  aria-label="筛选请求"
                  placeholder="筛选方法、状态、Host 或 Path"
                  onChange={(event) => setFlowFilter(event.target.value)}
                />
                {flowFilter && <button type="button" aria-label="清除筛选" onClick={() => setFlowFilter("")}><X size={16} strokeWidth={1.75} /></button>}
              </label>
            </div>

            <div className="capture-context-bar">
              <div className="capture-context">
                {snapshotId ? <>
                  <Badge tone="muted">快照</Badge>
                  <span>{snapshot ? date(snapshot.createdAt) : "不可用"}</span>
                </> : session ? <>
                  <StatusDot tone={session.state === "paused" ? "warn" : "info"} label={session.state === "paused" ? "已暂停" : "正在抓包"} />
                  <span aria-hidden="true">·</span>
                  <button type="button" className="capture-context-address" title="复制代理地址"
                    onClick={() => void copyText(session.address, "已复制代理地址")}>{session.address}</button>
                </> : <span className="capture-context-muted">未开始抓包</span>}
              </div>
              <div className="capture-context-actions">
                {snapshotId ? (
                  <Button size="sm" variant="ghost" disabled={!online || pageBusy}
                    icon={<RefreshCw size={16} strokeWidth={1.75} />}
                    onClick={() => void perform(async () => { setHistoryRevision((value) => value + 1); await readFlows(false, true); })}>
                    刷新
                  </Button>
                ) : <>
                  <Button size="sm" variant="ghost" disabled={!online || !session || capturing}
                    icon={<RefreshCw size={16} strokeWidth={1.75} />}
                    onClick={() => void perform(() => readFlows(false, true))}>
                    刷新
                  </Button>
                  <Button size="sm" variant="ghost" disabled={!online || !session || capturing || session.owner.kind === "run"}
                    icon={<Camera size={16} strokeWidth={1.75} />}
                    onClick={() => void perform(captureSnapshot, "已保存当前抓包快照。")}>
                    {capturing ? "保存中…" : "快照"}
                  </Button>
                </>}
              </div>
            </div>

            {snapshotId && snapshot && <details className="capture-snapshot-strip">
              <summary><ChevronRight size={16} strokeWidth={1.75} />快照信息 <span>{snapshotState[snapshot.state] ?? "保存失败"} · 在途 {snapshot.inFlight}</span></summary>
              <div className="capture-snapshot-body">
                {snapshot.state === "sealing" && <p className="warning-text">仍在等待数据写入结束。</p>}
                <FrozenMockStates snapshot={snapshot.mockState} />
              </div>
            </details>}

            {mainTab === "traffic" ? (
              <div className="capture-traffic">
                {loadError && <div className="capture-alert" role="status">{loadError}</div>}
                {snapshotId && !snapshot && <div className="capture-alert" role="status">所选快照不可用</div>}
                <div className="capture-table-scroll">
                  <table className="capture-table">
                    <colgroup>
                      <col className="capture-col-method" />
                      <col className="capture-col-status" />
                      <col className="capture-col-host" />
                      <col />
                      <col className="capture-col-time" />
                    </colgroup>
                    <thead>
                      <tr>
                        <th>方法</th>
                        <th>状态</th>
                        <th>Host</th>
                        <th>Path</th>
                        <th>时间</th>
                      </tr>
                    </thead>
                    <tbody>
                      {visibleFlows.map((flow) => {
                        const location = flowLocation(flow.urlPreview);
                        return <tr
                          key={flow.flowId}
                          className={selectedFlowId === flow.flowId ? "is-selected" : ""}
                          tabIndex={0}
                          aria-selected={selectedFlowId === flow.flowId}
                          title={`${flowLifecycleLabel(flow)}${flow.incomplete ? " · 未完成" : ""}${flow.truncated ? " · 截断" : ""}`}
                          onClick={() => setDetail(flow)}
                          onKeyDown={(event) => {
                            if (event.key === "Enter" || event.key === " ") {
                              event.preventDefault();
                              setDetail(flow);
                            }
                          }}
                        >
                          <td><span className={"capture-method " + methodClass(flow.methodPreview)}>{flow.methodPreview}{flow.methodTruncated ? "…" : ""}</span></td>
                          <td><Badge tone={statusTone(flow.status)}>{flow.status ?? "—"}</Badge></td>
                          <td className="capture-host" title={location.host}>{location.host}</td>
                          <td className="capture-path" title={`${location.path}${flow.urlPreview}\n${flow.sourceLevel}`}>
                            <span>{location.path}{flow.urlTruncated ? "…" : ""}</span>
                          </td>
                          <td className="capture-time">{flowTime(flow.at)}</td>
                        </tr>;
                      })}
                    </tbody>
                  </table>
                  {!visibleFlows.length && <div className="capture-table-empty">
                    <EmptyState
                      icon={<RadioTower size={32} strokeWidth={1.75} />}
                      title={flows.length ? "没有匹配的请求" : snapshotId ? "此快照没有请求" : "开始抓包后，请求会出现在这里"}
                      description={flows.length ? "调整筛选后重试。" : snapshotId ? "只显示快照实际保存的请求。" : "在左侧选择设备或 Mac 本机。"}
                      action={flows.length ? <Button size="sm" onClick={() => setFlowFilter("")}>清除筛选</Button> : undefined}
                    />
                  </div>}
                </div>
                <div className="capture-table-foot">
                  <span>{flows.length ? `显示 ${visibleFlows.length} / ${flows.length}` : "0 条请求"}</span>
                  {flowResult.key === viewKey && flowResult.nextCursor && <Button size="sm" variant="ghost" disabled={!online || pageBusy} onClick={() => void perform(() => readFlows(true, true))}>{pageBusy ? "正在读取…" : "加载更多"}</Button>}
                </div>
              </div>
            ) : (
              <div className="capture-rules-scroll">
                {snapshotId ? (
                  <EmptyState icon={<Camera size={32} strokeWidth={1.75} />} title="快照只读" description="返回当前抓包后可修改规则。"
                    action={session ? <Button size="sm" onClick={() => { setSnapshotId(""); setRuleDraft(session.rulesOmitted ? "" : json(session.rules)); setDetail(null); }}>返回当前抓包</Button> : undefined} />
                ) : currentSession ? (
                  <div className="capture-rules">
                    <div className="capture-rule-summary">
                      <div className="capture-section-head"><strong>Mock 规则</strong><span>{ruleCount} 条规则</span></div>
                      <Button size="sm" disabled={!online || !currentSession || rulesOmitted || applying || savingRules}
                        onClick={() => void perform(async () => { await saveRuleRevision(); }, "规则已保存，当前抓包未切换。")}>
                        {savingRules ? "正在保存…" : "保存为新版本"}
                      </Button>
                    </div>
                    <SessionRuleEditor session={currentSession.workspaceId === workspace ? currentSession : null} online={online}
                      source={currentSession.workspaceId === workspace ? rules : ""} notice={draftNotice} change={setRuleDraft}
                      review={() => void reviewRules()} reviewing={reviewing || applying}
                      apply={() => void perform(applyRulesToSelectedSessions)}
                      applyDisabled={!selectedTargets.length || staleTargets || applying || reviewing || savingRules} />
                    {draftRevision && <p className="capture-hint">当前草稿复用已保存版本 <code>{draftRevision}</code>。</p>}
                    <MockStatePanel session={currentSession} online={online} select={(choice) => setStateChoices((previous) => [...previous.filter((item) => item.pin.ruleId !== choice.pin.ruleId), choice])} />
                    {stateChoices.length > 0 && <p className="capture-inline-notice" role="status">
                      下次应用：{stateChoices.map((choice) => `${choice.pin.ruleId} / 代次 ${choice.pin.generation}`).join("；")}
                      <Button size="sm" variant="ghost" onClick={() => setStateChoices([])}>清除</Button>
                    </p>}
                    <NetworkApplyTargets workspace={workspace} sessions={sessions} devices={devices} sourceId={session?.sessionId ?? ""}
                      selected={selectedTargets} online={online && !rulesOmitted && !applying}
                      toggle={(candidate) => { setSelectionNotice(""); setTargetSelection({ key: selectionKey, targets: selectedTargets.some((target) => target.sessionId === candidate.sessionId)
                        ? selectedTargets.filter((target) => target.sessionId !== candidate.sessionId) : [...selectedTargets, selectNetworkTarget(candidate, workspace)] }); }}
                      remove={(sessionId) => { setSelectionNotice(""); setTargetSelection({ key: selectionKey, targets: selectedTargets.filter((target) => target.sessionId !== sessionId) }); }}
                      clear={() => { setSelectionNotice(""); setTargetSelection({ key: selectionKey, targets: [] }); }} />
                    <NetworkReviewSamples flows={flows} selected={sampleIds} disabled={!online || !currentSession || rulesOmitted || applying}
                      toggle={(flowId) => { invalidateReview(); setSampleSelection({ key: reviewKey, ids: sampleIds.includes(flowId) ? sampleIds.filter((id) => id !== flowId) : [...sampleIds, flowId] }); }}
                      clear={() => { invalidateReview(); setSampleSelection({ key: reviewKey, ids: [] }); }} />
                    {reviewError?.version === reviewDraft.version && <p className="warning-text" role="alert">{reviewError.message}</p>}
                    {reviewed && reviewed.draft.version === reviewDraft.version && reviewed.draft.sourceKey === reviewKey && <NetworkReviewReceipt review={reviewed.review} expired={!validReview} />}
                    {selectionNotice && <p className="warning-text" role="status">{selectionNotice}</p>}
                    {staleTargets && <p className="warning-text" role="status">所选目标已变化，请重新选择。</p>}
                    {bulkResult?.workspace === workspace && bulkResult.sourceId === session?.sessionId && <NetworkApplyReceipt result={bulkResult.result} devices={devices} sessions={sessions} />}
                  </div>
                ) : (
                  <EmptyState icon={<RadioTower size={32} strokeWidth={1.75} />} title="开始抓包后可编辑 Mock 规则" description="先选择设备或 Mac 本机。" />
                )}
              </div>
            )}
          </section>

          <aside className="capture-detail" aria-label="请求详情">
            {selectedFlow ? <>
              <div className="capture-detail-head">
                <div className="capture-detail-title">
                  <div className="capture-detail-badges">
                    <Badge tone={statusTone(selectedFlow.status)}>{selectedFlow.status ?? "—"}</Badge>
                    <Badge tone="muted">{selectedFlow.protocol ?? "HTTP"}</Badge>
                    {selectedFlow.ruleIdPreview && <Badge tone="info">Mock</Badge>}
                  </div>
                  <div className="capture-request-line">
                    <span className={"capture-method " + methodClass(detailMethod)}>{detailMethod}{selectedFlow.methodTruncated ? "…" : ""}</span>
                    <code title={detailURL}>{detailURL}{selectedFlow.urlTruncated ? "…" : ""}</code>
                    <Button size="sm" variant="ghost" className="capture-icon-button" aria-label="复制请求地址"
                      title="复制请求地址" icon={<Copy size={16} strokeWidth={1.75} />}
                      onClick={() => void copyText(detailURL, "已复制请求地址")} />
                  </div>
                </div>
                <div className="capture-detail-actions">
                  <Button size="sm" variant="ghost" className="capture-icon-button" aria-label="下载原始数据"
                    title="下载原始数据" icon={<Download size={16} strokeWidth={1.75} />} onClick={downloadRawData} />
                  <Button size="sm" variant="ghost" className="capture-icon-button" aria-label="关闭请求详情"
                    icon={<X size={16} strokeWidth={1.75} />} onClick={() => setDetail(null)} />
                </div>
              </div>
              <Tabs
                items={[{ id: "request", label: "请求" }, { id: "response", label: "响应" }, { id: "decode", label: "解码" }, { id: "mock", label: "Mock" }]}
                value={detailTab}
                onChange={(id) => setDetailTab(id as "request" | "response" | "decode" | "mock")}
              />
              <div className="capture-detail-body">
                {evidenceError && <div className="capture-alert" role="status">{evidenceError}</div>}

                {detailTab === "request" && <section className="capture-detail-pane">
                  {!detail ? <div className="capture-detail-loading">
                    <p>{metadataError || (metadataBusy ? "正在读取请求…" : "请求内容不可用。")}</p>
                  </div> : <>
                    <CaptureSummary flow={detail} size={detail.requestSize} />
                    <CaptureHeaders title="请求头" headers={detail.requestHeaders} loading={metadataBusy} empty="没有已保存的请求头。" />
                    <FlowEvidenceInspector direction="request" key={"evidence-request:" + workspace + ":" + snapshotId + ":" + detail.flowId}
                      flow={detail} snapshotId={snapshotId} workspace={workspace} online={online && !rulesOmitted}
                      payloads={rulesOmitted ? {} : evidence} loading={evidenceLoading} read={readEvidence} />
                    <details className="capture-advanced capture-metadata-block">
                      <summary><ChevronRight size={16} strokeWidth={1.75} />完整元数据</summary>
                      {metadataResult && <SavedMetadataInspector key={"metadata:" + workspace + ":" + snapshotId + ":" + detail.flowId} metadata={metadataResult} />}
                    </details>
                  </>}
                </section>}

                {detailTab === "response" && <section className="capture-detail-pane">
                  {!detail ? <div className="capture-detail-loading">
                    <p>{metadataError || (metadataBusy ? "正在读取响应…" : "响应内容不可用。")}</p>
                  </div> : <>
                    <CaptureSummary flow={detail} size={detail.responseSize} />
                    <CaptureHeaders title="响应头" headers={detail.responseHeaders} loading={metadataBusy} empty="没有已保存的响应头。" />
                    <FlowEvidenceInspector direction="response" key={"evidence-response:" + workspace + ":" + snapshotId + ":" + detail.flowId}
                      flow={detail} snapshotId={snapshotId} workspace={workspace} online={online && !rulesOmitted}
                      payloads={rulesOmitted ? {} : evidence} loading={evidenceLoading} read={readEvidence} />
                    <details className="capture-advanced capture-metadata-block">
                      <summary><ChevronRight size={16} strokeWidth={1.75} />完整元数据</summary>
                      {metadataResult && <SavedMetadataInspector key={"metadata-response:" + workspace + ":" + snapshotId + ":" + detail.flowId} metadata={metadataResult} />}
                    </details>
                  </>}
                </section>}

                {detailTab === "decode" && <section className="capture-detail-pane">
                  {!detail ? <div className="capture-detail-loading">
                    <p>{metadataError || (metadataBusy ? "正在读取请求…" : "请求内容不可用。")}</p>
                  </div> : snapshotId ? <EmptyState icon={<Camera size={32} strokeWidth={1.75} />} title="快照只读" description="快照不能运行解码器。" />
                    : rulesOmitted ? <p className="capture-hint">{rulesUnavailable}</p>
                      : <NetworkDecoderPanel key={workspace + ":" + detail.flowId} workspace={workspace} flowId={detail.flowId} online={online} />}
                </section>}

                {detailTab === "mock" && <section className="capture-detail-pane">
                  {snapshotId ? <EmptyState icon={<Camera size={32} strokeWidth={1.75} />} title="快照只读" description="历史快照不能生成或应用 Mock。" />
                    : !detail ? <div className="capture-detail-loading">
                      <p>{metadataError || (metadataBusy ? "正在读取请求…" : "请求内容不可用。")}</p>
                    </div>
                    : rulesOmitted ? <p className="capture-hint">{rulesUnavailable}</p>
                      : <div className="capture-mock">
                        <FlowMockDraftAction flow={detail} rulesOmitted={rulesOmitted} online={online} loading={mockLoading === detail.flowId} create={() => void copyFlowAsRule(detail)} />
                        <ProtoInspector key={"proto:" + selectionKey + ":" + detail.flowId} flow={detail} workspace={workspace} online={online}
                          add={currentSession?.workspaceId === workspace ? (params, patches) => addProtoPatchDraft(detail, params, patches) : undefined} />
                        <JSONPatchEditor key={detail.flowId + ":json"} flow={detail} online={online} add={(direction, patches) => addJSONPatchDraft(detail, direction, patches)} />
                      </div>}
                </section>}
              </div>
            </> : snapshotId ? (
              <div className="capture-detail-empty">
                <EmptyState icon={<Camera size={32} strokeWidth={1.75} />} title="快照信息"
                  description={snapshot ? `${date(snapshot.createdAt)} · 代次 ${snapshot.generation}` : "所选快照不可用"}
                  action={session ? <Button size="sm" onClick={() => { setSnapshotId(""); setRuleDraft(session.rulesOmitted ? "" : json(session.rules)); setDetail(null); }}>返回当前抓包</Button> : undefined} />
                {snapshot && <details className="capture-advanced capture-snapshot-detail">
                  <summary><ChevronRight size={16} strokeWidth={1.75} />快照详情</summary>
                  <pre>{json({ snapshotId: snapshot.snapshotId, sessionId: snapshot.sessionId, deviceId: snapshot.deviceId, bindingId: snapshot.bindingId, generation: snapshot.generation, reason: snapshot.reason, state: snapshot.state, borrowedBy: snapshot.borrowedBy, expiresAt: snapshot.expiresAt })}</pre>
                </details>}
              </div>
            ) : (
              <div className="capture-detail-empty">
                <EmptyState icon={<MousePointer2 size={32} strokeWidth={1.75} />} title="选择一条请求" description="请求、响应、解码与 Mock 会显示在这里。" />
              </div>
            )}
          </aside>
        </div>
      )}
    </div>
    <Dialog open={caOpen} onClose={() => setCAOpen(false)} title="CA 证书"
      footer={<>
        {ca && <Button size="sm" icon={<Copy size={16} strokeWidth={1.75} />} onClick={() => void copyText(ca, "已复制 CA 证书")}>复制</Button>}
        <Button size="sm" disabled={!online || caBusy} icon={<Download size={16} strokeWidth={1.75} />} onClick={() => void downloadCA()}>{caBusy ? "正在读取…" : "下载"}</Button>
        <Button size="sm" variant="primary" onClick={() => setCAOpen(false)}>完成</Button>
      </>}>
      <div className="capture-ca-dialog">
        {caBusy && !ca ? <p className="capture-hint">正在读取证书…</p> : ca ? <pre>{ca}</pre> : <p className="capture-hint">当前连接未提供证书。</p>}
      </div>
    </Dialog>
    {copyNotice && <div className={"capture-toast" + (copyNotice.tone === "err" ? " is-error" : "")} role="status">
      {copyNotice.tone === "err" ? <X size={16} strokeWidth={1.75} /> : <Check size={16} strokeWidth={1.75} />}
      {copyNotice.message}
    </div>}
  </>;
}
