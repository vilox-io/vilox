import { useEffect, useRef, useState } from "react";
import { call } from "../bridge";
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
  EvidenceItem,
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
export interface NetworkSnapshot {
  snapshotId: string;
  workspaceId: string;
  sessionId: string;
  deviceId: string;
  bindingId: string;
  generation: string;
  reason: "manual" | "borrow";
  state: "captured" | "sealing" | "sealed" | "unresolved";
  flows: Flow[];
  createdAt: string;
  expiresAt: string;
  inFlight: number;
  borrowedBy?: string;
}
interface EvidencePayload {
  item: EvidenceItem;
  base64: string;
}
const snapshotState = {
  captured: "时点记录",
  sealing: "正在封存",
  sealed: "已封存",
  unresolved: "封存未决",
};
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
}) {
  const [session, setSession] = useState<Session | null>(null);
  const [flowResult, setFlowResult] = useState<{ key: string; flows: Flow[] }>({ key: "", flows: [] });
  const [detailResult, setDetailResult] = useState<{ key: string; flow: Flow } | null>(null);
  const [rules, setRules] = useState("[]");
  const [ca, setCA] = useState("");
  const [snapshots, setSnapshots] = useState<NetworkSnapshot[]>([]);
  const [snapshotId, setSnapshotId] = useState("");
  const [historyRevision, setHistoryRevision] = useState(0);
  const [loadError, setLoadError] = useState("");
  const [historyError, setHistoryError] = useState("");
  const [evidence, setEvidence] = useState<Record<string, EvidencePayload>>({});
  const [evidenceLoading, setEvidenceLoading] = useState<string | null>(null);
  const [evidenceError, setEvidenceError] = useState("");
  const [bulkResult, setBulkResult] = useState("");
  const [capturing, setCapturing] = useState(false);
  const mounted = useRef(true);
  const scope = useRef({ key: "", version: 0 });
  const flowRequest = useRef(0);
  const viewKey = [workspace, snapshotId ? "snapshot:" + snapshotId : "current", session?.sessionId ?? "", session?.bindingId ?? "", session?.generation ?? ""].join("\n");
  if (scope.current.key !== viewKey)
    scope.current = { key: viewKey, version: scope.current.version + 1 };
  const current = (version: number) => mounted.current && scope.current.version === version;
  const snapshot = snapshots.find((item) => item.snapshotId === snapshotId && item.workspaceId === workspace);
  const flows = snapshotId ? snapshot?.flows ?? [] : flowResult.key === viewKey ? flowResult.flows : [];
  const detail = detailResult?.key === viewKey ? detailResult.flow : null;
  const setDetail = (flow: Flow | null) => setDetailResult(flow ? { key: viewKey, flow } : null);
  async function readEvidence(reference: string) {
    if (!reference || evidence[reference] || evidenceLoading === reference) return;
    setEvidenceError("");
    setEvidenceLoading(reference);
    try {
      const value = await call<EvidencePayload>("evidence.read", workspace, { evidenceId: reference, raw: true });
      if (mounted.current) setEvidence((previous) => ({ ...previous, [reference]: value }));
    } catch (error) {
      if (mounted.current) setEvidenceError(error instanceof Error ? error.message : "证据读取失败");
    } finally {
      if (mounted.current) setEvidenceLoading(null);
    }
  }
  function evidenceText(reference?: string) {
    if (!reference) return "";
    const value = evidence[reference];
    if (!value) return "尚未读取完整内容。";
    try {
      const bytes = Uint8Array.from(atob(value.base64), (char) => char.charCodeAt(0));
      const text = new TextDecoder().decode(bytes);
      return text.includes("\uFFFD") ? `二进制内容（${bytes.byteLength} bytes）\n${Array.from(bytes.slice(0, 256), (b) => b.toString(16).padStart(2, "0")).join(" ")}` : text;
    } catch {
      return "证据内容无法按 UTF-8 展示。";
    }
  }
  function copyFlowAsRule(flow: Flow) {
    try {
      const parsed = new URL(flow.url, "http://vilox.invalid");
      const rulesValue = JSON.parse(rules);
      if (!Array.isArray(rulesValue)) throw new Error("当前规则不是数组");
      const response = flow.responseBodyRef ? evidence[flow.responseBodyRef] : undefined;
      const rule: Record<string, unknown> = {
        id: `flow-${flow.flowId.slice(-8)}`,
        method: flow.method,
        host: parsed.hostname,
        path: parsed.pathname + parsed.search,
        action: "mock",
        status: flow.status || 200,
        headers: flow.responseHeaders ?? {},
        ...(flow.grpc ? { grpc: true } : {}),
        ...(response?.base64 ? { bodyBase64: response.base64 } : {}),
      };
      setRules(JSON.stringify([...rulesValue, rule], null, 2));
      setDetail(null);
      setEvidenceError("");
    } catch (error) {
      setEvidenceError(error instanceof Error ? error.message : "无法生成 Mock 规则");
    }
  }
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; scope.current.version += 1; };
  }, []);
  useEffect(() => {
    if (!session || session.workspaceId !== workspace) return;
    const latest = sessions.find((s) => s.sessionId === session.sessionId && s.workspaceId === workspace);
    if (latest) setSession(latest);
  }, [session?.sessionId, sessions, workspace]);
  useEffect(() => {
    if (!session || session.workspaceId !== workspace || !online || snapshotId || !session.bindingId) return;
    let active = true;
    const version = scope.current.version;
    const request = ++flowRequest.current;
    setLoadError("");
    void call<Flow[]>("network.flows", workspace, {
      bindingId: session.bindingId,
    }).then((value) => {
      if (active && current(version) && request === flowRequest.current) setFlowResult({ key: viewKey, flows: value });
    }).catch((error) => {
      if (active && current(version) && request === flowRequest.current) setLoadError(error instanceof Error ? error.message : "流量读取失败");
    });
    return () => { active = false; };
  }, [viewKey, sessions, online]);
  useEffect(() => {
    if (!online) return;
    let active = true;
    setHistoryError("");
    void call<NetworkSnapshot[]>("network.snapshots", workspace).then((value) => {
      if (active && mounted.current) setSnapshots(value.filter((item) => item.workspaceId === workspace));
    }).catch((error) => {
      if (active && mounted.current) setHistoryError(error instanceof Error ? error.message : "历史快照读取失败");
    });
    return () => { active = false; };
  }, [workspace, online, sessions, historyRevision]);
  async function refreshFlows() {
    if (!session || snapshotId || !session.bindingId) return;
    const version = scope.current.version;
    const request = ++flowRequest.current;
    const value = await call<Flow[]>("network.flows", workspace, { bindingId: session.bindingId });
    if (current(version) && request === flowRequest.current) {
      setFlowResult({ key: viewKey, flows: value });
      setLoadError("");
    }
  }
  async function applyRulesToOtherSessions() {
    if (!session) return;
    const next = JSON.parse(rules);
    const targets = sessions.filter((candidate) => candidate.workspaceId === workspace && candidate.sessionId !== session.sessionId && !candidate.borrowedBy);
    if (!targets.length) {
      setBulkResult("当前项目没有可应用的其他网络会话。");
      return;
    }
    const result = await call<{mockSetId: string; revision: string; state: string; results: Array<{sessionId: string; state: string; error?: string}>}>("network.apply", workspace, {
      sessionIds: targets.map((target) => target.sessionId),
      expectedGenerations: Object.fromEntries(targets.map((target) => [target.sessionId, target.generation])),
      rules: next,
    });
    const failed = result.results.filter((item) => item.state !== "applied");
    setBulkResult(failed.length ? `MockSet ${result.mockSetId}（revision ${result.revision}）部分应用：${targets.length - failed.length} 台成功，${failed.length} 台失败：${failed.map((item) => item.error ?? "未知错误").join("；")}` : `同一 MockSet ${result.mockSetId}（revision ${result.revision}）已应用到 ${targets.length} 台设备；每台设备仍保留独立生效回执。`);
  }
  async function captureSnapshot() {
    if (!session || snapshotId || capturing) return;
    const version = scope.current.version;
    setCapturing(true);
    try {
      const value = await call<NetworkSnapshot>("network.snapshot", workspace, { sessionId: session.sessionId });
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
  return (
    <div className="network-layout">
      <aside className="panel">
        <h2>手工网络会话</h2>
        {sessions.filter((s) => s.workspaceId === workspace).map((s) => (
          <button
            className={
              "session-row " +
              (!snapshotId && session?.sessionId === s.sessionId ? "selected" : "")
            }
            key={s.sessionId}
            onClick={() => {
              setSession(s);
              setSnapshotId("");
              setRules(json(s.rules));
              setDetail(null);
            }}
          >
            <strong>
              {devices.find((d) => d.deviceId === s.deviceId)?.alias ??
                s.deviceId.slice(-8)}
            </strong>
            <small>
              {names[s.state] ?? s.state} · 修订 {s.generation}
            </small>
            <span>
              {s.borrowedBy
                ? "已借给运行 · 等待关键资源闭合后恢复"
                : "操作者持有 · 保持开启"}
            </span>
          </button>
        ))}
        <details>
          <summary>＋ 新建会话</summary>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              const f = new FormData(e.currentTarget);
              void perform(async () => {
                const version = scope.current.version;
                const value = await call<Session>("network.open", workspace, {
                  deviceId: f.get("device"),
                  listenAddress: f.get("listen"),
                  sourceAddress: f.get("source"),
                  rules: [],
                  proxyAuth: f.get("auth") === "on",
                });
                if (current(version)) {
                  setSession(value);
                  setSnapshotId("");
                  setRules(json(value.rules));
                }
              }, "监听已建立；这不证明设备流量或 CA 信任。");
            }}
          >
            <label>
              设备
              <select name="device" required>
                {devices.map((d) => (
                  <option value={d.deviceId} key={d.deviceId}>
                    {d.alias ?? d.model}
                  </option>
                ))}
              </select>
            </label>
            <label>
              这台 Mac 的监听地址
              <input name="listen" required placeholder="192.168.1.2:端口" />
            </label>
            <label>
              设备源 IP
              <input name="source" required placeholder="192.168.1.3" />
            </label>
            <label className="check-label">
              <input name="auth" type="checkbox" />
              平台支持时开启代理鉴权
            </label>
            <button disabled={!online}>建立独立监听</button>
          </form>
        </details>
        <button
          disabled={!online}
          onClick={() =>
            void perform(async () => {
              const result = await call<{ pem: string }>(
                "network.ca",
                workspace,
              );
              if (mounted.current) setCA(result.pem);
            })
          }
        >
          查看工作区 CA
        </button>
        {ca && <textarea readOnly aria-label="工作区 CA 公共证书" value={ca} />}
        <div className="panel-heading">
          <h3>历史快照</h3>
          <button className="subtle" disabled={!online} onClick={() => setHistoryRevision((value) => value + 1)}>刷新历史</button>
        </div>
        {historyError && <p className="warning-text" role="status">{historyError}</p>}
        {snapshots.filter((item) => item.workspaceId === workspace).map((item) => (
          <button
            className={"session-row " + (snapshotId === item.snapshotId ? "selected" : "")}
            key={item.snapshotId}
            onClick={() => { setSnapshotId(item.snapshotId); setDetail(null); }}
          >
            <strong>{devices.find((device) => device.deviceId === item.deviceId)?.alias ?? item.deviceId}</strong>
            <small>{date(item.createdAt)} · 修订 {item.generation}</small>
            <span>{item.reason === "borrow" ? "运行借用前" : "手工保存"} · {snapshotState[item.state]}</span>
          </button>
        ))}
        {!snapshots.length && !historyError && <p className="muted">还没有保存的快照。</p>}
      </aside>
      <section className="panel">
        <div className="panel-heading">
          <h2>{snapshotId ? "历史快照 · 只读" : "当前会话流量"}</h2>
          {!snapshotId && <div className="actions">
            <button disabled={!online || !session || capturing} onClick={() => void perform(refreshFlows)}>刷新流量</button>
            <button disabled={!online || !session || capturing || !!session.borrowedBy} onClick={() => void perform(captureSnapshot, "已保存当前时点的脱敏流量快照。")}>{capturing ? "正在保存…" : "保存快照"}</button>
          </div>}
        </div>
        <p className="muted">
          经设备的代理端口，仅表示路由归属。L3 TLS、规则命中与业务检查分别证明。
        </p>
        {snapshotId ? snapshot ? (
          <div className="network-status">
            <Badge state={snapshot.state === "unresolved" ? "undetermined" : "skip"}>{snapshotState[snapshot.state]}</Badge>
            <span>保存于 {date(snapshot.createdAt)} · 修订 {snapshot.generation} · 在途 {snapshot.inFlight}</span>
            <p className="muted">{snapshot.reason === "borrow" ? "运行借用前的原手工绑定" : "手工保存的单个时点"}；仅此记录的流量，不跟随当前会话变化。</p>
            {snapshot.state === "captured" && <p className="muted">这是单个时点记录；之后的流量不会追加到此记录。</p>}
            {snapshot.state === "sealing" && <p className="warning-text">仍在等待原绑定的流量生产者关闭，尚未封存。</p>}
            {snapshot.state === "unresolved" && <p className="warning-text">原绑定的流量收尾未决；此记录不能作为完整封存结果。</p>}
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
        {!snapshotId && loadError && <p className="warning-text" role="status">{loadError}</p>}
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
                    <strong>{f.method}</strong>
                    <small>{f.url}</small>
                  </td>
                  <td>
                    {f.status ?? "—"}
                    {f.incomplete ? " · 未完成" : ""}
                    {f.truncated ? " · 截断" : ""}
                  </td>
                  <td>{f.sourceLevel}</td>
                  <td>{f.ruleId ?? "—"}</td>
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
        <h2>{detail ? "请求详情" : snapshotId ? "快照信息" : "Mock 规则"}</h2>
        {detail ? (
          <>
            <button className="subtle" onClick={() => setDetail(null)}>
              {snapshotId ? "← 返回快照信息" : "← 编辑规则"}
            </button>
            <div className="flow-actions">
              {detail.requestBodyRef && <button onClick={() => void readEvidence(detail.requestBodyRef!)} disabled={evidenceLoading === detail.requestBodyRef}>读取完整请求体</button>}
              {detail.responseBodyRef && <button onClick={() => void readEvidence(detail.responseBodyRef!)} disabled={evidenceLoading === detail.responseBodyRef}>读取完整响应体</button>}
              {!snapshotId && <button className="primary" onClick={() => copyFlowAsRule(detail)}>从此请求生成 Mock 规则</button>}
            </div>
            {evidenceError && <p className="warning-text" role="status">{evidenceError}</p>}
            <dl className="flow-facts">
              <dt>协议</dt><dd>{detail.protocol ?? "—"}{detail.grpc ? ` · gRPC ${detail.grpcFrameCount ?? 0} frame` : ""}</dd>
              <dt>请求体</dt><dd>{detail.requestSize ?? "0"} bytes · {detail.requestContentType ?? "未知"}{detail.requestContentEncoding ? ` · ${detail.requestContentEncoding}` : ""}</dd>
              <dt>响应体</dt><dd>{detail.responseSize ?? "0"} bytes · {detail.responseContentType ?? "未知"}{detail.responseContentEncoding ? ` · ${detail.responseContentEncoding}` : ""}</dd>
              {detail.grpc && <><dt>gRPC 结束</dt><dd>{detail.grpcStatus ?? "未收到 grpc-status"}{detail.grpcStatusMessage ? ` · ${detail.grpcStatusMessage}` : ""}</dd></>}
              {!!detail.websocketFrameCount && <><dt>WebSocket</dt><dd>{detail.websocketFrameCount} frames{detail.websocketFramesRef ? " · 完整帧已保存" : ""}</dd></>}
            </dl>
            <details open><summary>请求头</summary><pre>{json(detail.requestHeaders ?? {})}</pre></details>
            <details open><summary>响应头</summary><pre>{json(detail.responseHeaders ?? {})}</pre></details>
            {detail.requestTrailers && <details open><summary>请求 trailers</summary><pre>{json(detail.requestTrailers)}</pre></details>}
            {detail.responseTrailers && <details open><summary>响应 trailers</summary><pre>{json(detail.responseTrailers)}</pre></details>}
            {detail.requestBodyRef && evidence[detail.requestBodyRef] && <details open><summary>完整请求体</summary><pre>{evidenceText(detail.requestBodyRef)}</pre></details>}
            {detail.responseBodyRef && evidence[detail.responseBodyRef] && <details open><summary>完整响应体</summary><pre>{evidenceText(detail.responseBodyRef)}</pre></details>}
            <details><summary>流量元数据</summary><pre>{json(detail)}</pre></details>
          </>
        ) : snapshotId ? (
          <>
            <p className="muted">历史快照只读；查看它不会恢复监听、修改规则或证明设备 CA 信任。</p>
            {snapshot && <details><summary>快照诊断详情</summary><pre>{json({ snapshotId: snapshot.snapshotId, sessionId: snapshot.sessionId, deviceId: snapshot.deviceId, bindingId: snapshot.bindingId, generation: snapshot.generation, reason: snapshot.reason, state: snapshot.state, borrowedBy: snapshot.borrowedBy, expiresAt: snapshot.expiresAt })}</pre></details>}
            {session && <button onClick={() => { setSnapshotId(""); setRules(json(session.rules)); setDetail(null); }}>返回当前会话</button>}
          </>
        ) : (
          <>
            <p className="muted">
              规则按修订保存，运行期间修改进入待恢复修订。
            </p>
            <textarea
              className="code-editor rules"
              aria-label="Mock 规则 JSON"
              value={rules}
              onChange={(e) => setRules(e.target.value)}
              disabled={!online}
            />
            <button
              className="primary"
              disabled={!online || !session}
              onClick={() =>
                void perform(async () => {
                  const version = scope.current.version;
                  const next = JSON.parse(rules);
                  const updated = await call<Session>(
                    "network.edit",
                    workspace,
                    {
                      sessionId: session?.sessionId,
                      expectedGeneration: session?.generation,
                      rules: next,
                    },
                  );
                  if (current(version)) setSession(updated);
                }, "规则新修订已保存。")
              }
            >
              保存规则修订
            </button>
            <button
              disabled={!online || !session}
              onClick={() => void perform(applyRulesToOtherSessions)}
            >
              应用到其他设备会话
            </button>
            {bulkResult && <p className="muted" role="status">{bulkResult}</p>}
            {session?.state === "paused" && (
              <button
                disabled={!online}
                onClick={() =>
                  void perform(
                    () =>
                      call("network.resume", workspace, {
                        sessionId: session.sessionId,
                        expectedGeneration: session.generation,
                      }),
                    "恢复回执已登记。",
                  )
                }
              >
                恢复最新修订
              </button>
            )}
            <button
              className="danger"
              disabled={!online || !session || !!session.borrowedBy}
              onClick={() =>
                void perform(
                  () =>
                    call("network.close", workspace, {
                      sessionId: session?.sessionId,
                    }),
                  "手工网络会话已显式结束。",
                )
              }
            >
              结束此会话
            </button>
          </>
        )}
      </aside>
    </div>
  );
}
