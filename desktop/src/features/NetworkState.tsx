import { useEffect, useMemo, useState } from "react";
import { call } from "../bridge";
import { configureMockSequence, mockResponse, type MockStateChoice } from "../network-state";
import { parseNetworkRules } from "../network-rules";
import type { NetworkMockSnapshot, NetworkMockStatePin, NetworkMockStateView, NetworkRule, NetworkSession } from "../generated/protocol";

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
  return <details><summary>响应序列、有限命中与共享状态</summary>
    <p className="muted">不设置 state 时保持静态响应。序列次数按已持久分配计数，交付未知不返还；同一已保存修订内的相同 stateId 共享，新的修订独立计数。</p>
    {!rules.length ? <p>先创建一条 Mock 响应规则。</p> : <form onSubmit={event => { event.preventDefault(); try { if (shared && !stateId) throw new Error("请输入共享 stateId。"); change(configureMockSequence(source, id, shared ? stateId : "", exhaustion, sequence)); setError(""); } catch (error) { setError(error instanceof Error ? error.message : "序列无效"); } }}>
      <fieldset disabled={disabled}><legend>写入规则草稿，不应用</legend>
        <label>Mock 规则<select value={id} onChange={event => setChosen(event.target.value)}>{rules.map(rule => <option key={rule.id}>{rule.id}</option>)}</select></label>
        <label>状态范围<select value={shared ? "shared" : "binding"} onChange={event => setShared(event.target.value === "shared")}><option value="binding">此绑定独立</option><option value="shared">同修订共享 stateId</option></select></label>
        {shared && <label>共享 stateId<input value={stateId} maxLength={120} required onChange={event => setStateId(event.target.value)} /></label>}
        <label>响应段（JSON，每段包含 count 和 response）<textarea className="code-editor" aria-label="Mock 响应序列" value={sequence} onChange={event => setSequence(event.target.value)} /></label>
        <label>耗尽后<select required value={exhaustion} onChange={event => setExhaustion(event.target.value)}><option value="" disabled>请选择明确行为</option><option value="failClosed">代理明确失败（503）</option><option value="passThrough">转发原请求到上游</option><option value="repeatLast">继续使用最后一个响应</option></select></label>
        <button>写入序列草稿</button>
      </fieldset>{error && <p role="alert">{error}</p>}
    </form>}
  </details>;
}

function StateRow({ session, pin, online, select }: { session: NetworkSession; pin: NetworkMockStatePin; online: boolean; select: (choice: MockStateChoice) => void }) {
  const [view, setView] = useState<NetworkMockStateView | null>(null), [error, setError] = useState(""), [busy, setBusy] = useState(false);
  useEffect(() => { let active = true; setView(null); setError(""); if (online) void call<NetworkMockStateView>("network.mockState.get", session.workspaceId, { stateRef: pin.stateRef, generation: pin.generation }).then(value => { if (active) setView(value); }).catch(error => { if (active) setError(String(error)); }); return () => { active = false; }; }, [session.workspaceId, session.bindingId, pin.stateRef, pin.generation, online]);
  async function reset() {
    if (!view || busy) return; setBusy(true); setError("");
    try { const next = await call<NetworkMockStateView>("network.mockState.reset", session.workspaceId, { stateRef: pin.stateRef, expectedGeneration: view.state.headGeneration }); setView({ state: next.state, generation: view.generation }); }
    catch (error) { setError(String(error)); } finally { setBusy(false); }
  }
  async function refresh() { if (busy) return; setBusy(true); setError(""); try { setView(await call<NetworkMockStateView>("network.mockState.get", session.workspaceId, { stateRef: pin.stateRef, generation: pin.generation })); } catch (error) { setError(String(error)); } finally { setBusy(false); } }
  return <div className="details-card"><strong>{pin.ruleId}</strong><p>当前绑定代次 {pin.generation} · {!view ? "范围待确认" : view.state.scope === "shared" ? "共享" : "绑定独立"}</p>
    <button disabled={!online || busy} onClick={() => void refresh()}>刷新状态</button>
    {view && <><p>此代次全域已分配 {view.generation.allocated} 次；最新代次 {view.state.headGeneration}。共享计数包含其他绑定。</p>
      <button disabled={!online || busy} onClick={() => void reset()}>创建新代次（现有绑定不切换）</button>
      <button disabled={!online || busy} onClick={() => select({ revision: session.ruleRevision!, sessionId: session.sessionId, scope: view.state.scope, pin: { ...pin, generation: view.state.headGeneration } })}>选择代次 {view.state.headGeneration} 用于下一次应用</button>
    </>}{error && <p role="alert">{error}</p>}
  </div>;
}

export function MockStatePanel({ session, online, select }: { session: NetworkSession; online: boolean; select: (choice: MockStateChoice) => void }) {
  if (!session.mockStates?.length || !session.ruleRevision || session.rulesOmitted) return null;
  return <section aria-label="Mock 持久状态"><h3>Mock 状态</h3><p>重置只建立新代次。明确选择代次并应用到勾选会话后才切换；当前绑定与历史分配保持原样。</p>{session.mockStates.map(pin => <StateRow key={`${session.bindingId}:${pin.ruleId}:${pin.generation}`} session={session} pin={pin} online={online} select={select} />)}</section>;
}

export function FrozenMockStates({ snapshot }: { snapshot?: NetworkMockSnapshot }) {
  if (!snapshot) return null;
  return <section aria-label="已保存 Mock 状态"><h3>此时点的 Mock 状态</h3><p>读取序号 {snapshot.asOf}；不查询当前状态。</p>{snapshot.states.map(state => <p key={state.ruleId}>{state.ruleId} · 代次 {state.generation} · 此绑定分配 {state.bindingAllocated} · 此代次全域分配 {state.globalAllocated}</p>)}</section>;
}
