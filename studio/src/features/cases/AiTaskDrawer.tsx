import { useEffect, useRef, useState } from "react";
import { Sparkles } from "lucide-react";
import { Badge, Button, Drawer, Field, Input, Skeleton } from "../../ui";
import { call } from "../../bridge";
import { caseApi, taskPointNeedsConfirmation, taskPlanPoints } from "./api";
import { TaskExpectation } from "./TaskExpectations";
import { CodeView } from "./CodeView";

const statusLabels: Record<string, string> = {
  planned: "已计划",
  running: "运行中",
  done: "已完成",
};

interface ExplorationNode {
  ref: number;
  id: string;
  text?: string;
}

interface ExplorationObservation {
  observationId: string;
  nodes: ExplorationNode[];
}

interface ExplorationSession {
  id: string;
  title: string;
  observations: ExplorationObservation[];
}

interface CheckInput {
  selected: boolean;
  expected: string;
}

export interface ExplorationDraft {
  source: string;
  verified: false;
  checkCount: number;
}

function parseExplorationSessions(raw: unknown): ExplorationSession[] {
  if (!Array.isArray(raw)) return [];
  const sessions: ExplorationSession[] = [];
  for (const item of raw) {
    if (!item || typeof item !== "object") continue;
    const value = item as Record<string, unknown>;
    if (typeof value.id !== "string" || !value.id) continue;
    const calls = Array.isArray(value.calls) ? value.calls : [];
    const observations: ExplorationObservation[] = [];
    const observationIds = new Set<string>();
    for (const rawCall of calls) {
      if (!rawCall || typeof rawCall !== "object") continue;
      const call = rawCall as Record<string, unknown>;
      if (call.method !== "device.observe") continue;
      if (typeof call.id !== "string" || !call.id.trim() || observationIds.has(call.id)) continue;
      if (!Array.isArray(call.observed)) continue;
      const nodes: ExplorationNode[] = [];
      for (const rawNode of call.observed) {
        if (!rawNode || typeof rawNode !== "object") continue;
        const node = rawNode as Record<string, unknown>;
        if (!Number.isInteger(node.ref) || typeof node.id !== "string" || !node.id.trim()) continue;
        const ref = node.ref as number;
        if (ref < 1 || nodes.some(existing => existing.ref === ref)) continue;
        nodes.push({
          ref,
          id: node.id,
          ...(typeof node.text === "string" && node.text ? { text: node.text } : {}),
        });
      }
      observationIds.add(call.id);
      observations.push({ observationId: call.id, nodes });
    }
    const title = typeof value.title === "string" && value.title.trim()
      ? value.title.trim()
      : "未命名探索会话";
    sessions.push({ id: value.id, title, observations });
  }
  return sessions;
}

function taskIdOf(plan: Record<string, unknown> | undefined) {
  if (!plan) return "";
  for (const key of ["taskId", "id"]) {
    if (typeof plan[key] === "string" && plan[key]) return plan[key] as string;
  }
  if (typeof plan.path === "string") {
    const parts = plan.path.split("/").filter(Boolean);
    return parts.length >= 2 ? parts[parts.length - 2] : "";
  }
  return "";
}

export function AiTaskDrawer({
  open,
  onClose,
  workspace,
  path,
  source,
  online,
  onStarted,
  onImportDraft,
}: {
  open: boolean;
  onClose: () => void;
  workspace: string;
  path: string;
  source: string;
  online: boolean;
  onStarted: () => void;
  onImportDraft?: (draft: ExplorationDraft) => void | Promise<void>;
}) {
  const [instruction, setInstruction] = useState("");
  const [plan, setPlan] = useState<Record<string, unknown>>();
  const [expectations, setExpectations] = useState<Record<string, { value: string; confirmed: boolean }>>({});
  const taskVisit = useRef(0);
  const [loading, setLoading] = useState(false);
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState("");
  const [sessions, setSessions] = useState<ExplorationSession[]>([]);
  const [sessionsLoading, setSessionsLoading] = useState(false);
  const [sessionsLoaded, setSessionsLoaded] = useState(false);
  const [sessionsError, setSessionsError] = useState("");
  const [explorationSessionId, setExplorationSessionId] = useState("");
  const [selectedObservationId, setSelectedObservationId] = useState("");
  const [checkInputs, setCheckInputs] = useState<Record<string, Record<number, CheckInput>>>({});
  const [draftPreview, setDraftPreview] = useState<ExplorationDraft>();
  const [drafting, setDrafting] = useState(false);
  const [draftError, setDraftError] = useState("");
  const [importing, setImporting] = useState(false);
  const sessionVisit = useRef(0);
  const draftVisit = useRef(0);

  useEffect(() => {
    if (!open) return;
    sessionVisit.current++;
    draftVisit.current++;
    setInstruction("");
    setPlan(undefined);
    setError("");
    setLoading(false);
    setStarting(false);
    setSessions([]);
    setSessionsLoading(false);
    setSessionsLoaded(false);
    setSessionsError("");
    setExplorationSessionId("");
    setSelectedObservationId("");
    setCheckInputs({});
    setDraftPreview(undefined);
    setDrafting(false);
    setDraftError("");
    setImporting(false);
    return () => { taskVisit.current++; };
  }, [open, path, workspace]);

  useEffect(() => {
    if (!open) return;
    if (!online || !workspace) {
      sessionVisit.current++;
      draftVisit.current++;
      setSessionsLoading(false);
      setDrafting(false);
      return;
    }
    void loadExplorationSessions();
    return () => {
      sessionVisit.current++;
      draftVisit.current++;
    };
  }, [open, workspace, online]);

  useEffect(() => {
    const observations = sessions.find(session => session.id === explorationSessionId)?.observations ?? [];
    setSelectedObservationId(current =>
      current && observations.some(observation => observation.observationId === current)
        ? current
        : observations.at(-1)?.observationId ?? ""
    );
  }, [sessions, explorationSessionId]);

  async function loadExplorationSessions() {
    if (!workspace || !online) return;
    const visit = ++sessionVisit.current;
    draftVisit.current++;
    setSessionsLoading(true);
    setSessionsError("");
    setDraftPreview(undefined);
    setDraftError("");
    try {
      const value = await call("agent.list", workspace, {});
      if (visit !== sessionVisit.current) return;
      const next = parseExplorationSessions(value);
      setSessions(next);
      setExplorationSessionId(current =>
        current && next.some(session => session.id === current)
          ? current
          : next[0]?.id ?? ""
      );
      setCheckInputs({});
      setDraftPreview(undefined);
      setDraftError("");
      setSessionsLoaded(true);
    } catch (cause) {
      if (visit !== sessionVisit.current) return;
      setSessions([]);
      setExplorationSessionId("");
      setSessionsError(cause instanceof Error ? cause.message : "读取探索会话失败");
      setSessionsLoaded(true);
    } finally {
      if (visit === sessionVisit.current) setSessionsLoading(false);
    }
  }

  function chooseExplorationSession(id: string) {
    if (id === explorationSessionId) return;
    const session = sessions.find(item => item.id === id);
    draftVisit.current++;
    setExplorationSessionId(id);
    setSelectedObservationId(session?.observations.at(-1)?.observationId ?? "");
    setCheckInputs({});
    setDraftPreview(undefined);
    setDraftError("");
  }

  function chooseObservation(observationId: string) {
    if (observationId === selectedObservationId) return;
    draftVisit.current++;
    setSelectedObservationId(observationId);
    setDraftPreview(undefined);
    setDraftError("");
  }

  function setNodeSelected(observationId: string, nodeRef: number, selected: boolean) {
    draftVisit.current++;
    setDraftPreview(undefined);
    setDraftError("");
    setCheckInputs(current => {
      const observation = current[observationId] ?? {};
      return {
        ...current,
        [observationId]: {
          ...observation,
          [nodeRef]: {
            selected,
            expected: observation[nodeRef]?.expected ?? "",
          },
        },
      };
    });
  }

  function setNodeExpected(observationId: string, nodeRef: number, expected: string) {
    draftVisit.current++;
    setDraftPreview(undefined);
    setDraftError("");
    setCheckInputs(current => {
      const observation = current[observationId] ?? {};
      return {
        ...current,
        [observationId]: {
          ...observation,
          [nodeRef]: {
            selected: observation[nodeRef]?.selected ?? false,
            expected,
          },
        },
      };
    });
  }

  async function previewExplorationDraft() {
    if (!workspace || !online || !explorationSessionId || drafting || importing || hasUnfilledCheck) return;
    const visit = ++draftVisit.current;
    setDrafting(true);
    setDraftError("");
    setDraftPreview(undefined);
    try {
      const params = draftChecks.length
        ? { sessionId: explorationSessionId, checks: draftChecks }
        : { sessionId: explorationSessionId };
      const result = await call("agent.draft", workspace, params);
      if (visit !== draftVisit.current) return;
      if (typeof result.source !== "string" || !result.source.trim() ||
          result.verified !== false || !Number.isInteger(result.checkCount) || result.checkCount < 0) {
        throw new Error("动作草稿结果格式无效");
      }
      setDraftPreview({
        source: result.source,
        verified: false,
        checkCount: result.checkCount,
      });
    } catch (cause) {
      if (visit !== draftVisit.current) return;
      setDraftError(cause instanceof Error ? cause.message : "生成动作草稿失败");
    } finally {
      if (visit === draftVisit.current) setDrafting(false);
    }
  }

  async function importExplorationDraft() {
    if (!draftPreview || !onImportDraft || !online || importing) return;
    setImporting(true);
    setDraftError("");
    try {
      await onImportDraft(draftPreview);
    } catch (cause) {
      setDraftError(cause instanceof Error ? cause.message : "导入动作草稿失败");
    } finally {
      setImporting(false);
    }
  }

  async function planTask() {
    if (!instruction.trim() || loading || !online) return;
    const visit = ++taskVisit.current;
    setLoading(true);
    setError("");
    setPlan(undefined);
    setExpectations({});
    try {
      const result = await caseApi.taskPlan(
        workspace,
        `当前用例：${path}\n\n${source}\n\n修改要求：${instruction.trim()}`,
      );
      if (visit === taskVisit.current) setPlan(result);
    } catch (cause) {
      if (visit === taskVisit.current) setError(cause instanceof Error ? cause.message : "生成计划失败");
    } finally {
      if (visit === taskVisit.current) setLoading(false);
    }
  }

  const taskId = taskIdOf(plan);
  const points = taskPlanPoints(plan);
  const required = points.filter(taskPointNeedsConfirmation);
  const confirmations = required.flatMap(point => {
    const draft = point.id && expectations[point.id];
    return point.id && draft && draft.confirmed && draft.value.trim()
      ? [{ pointId: point.id, expected: draft.value.trim() }]
      : [];
  });
  const pending = required.length - confirmations.length;
  const needsConfirm = points.some(point =>
    Boolean(point.new) ||
    (Array.isArray(point.mocks) && point.mocks.length > 0)
  );
  const selectedSession = sessions.find(session => session.id === explorationSessionId);
  const observations = selectedSession?.observations ?? [];
  const selectedObservation = observations.find(observation =>
    observation.observationId === selectedObservationId
  ) ?? observations.at(-1);
  const selectedObservationIndex = selectedObservation
    ? observations.findIndex(observation => observation.observationId === selectedObservation.observationId)
    : -1;
  const currentObservationId = selectedObservation?.observationId ?? "";
  const observationNodes = selectedObservation?.nodes ?? [];
  const draftChecks = observations.flatMap(observation =>
    observation.nodes.flatMap(node => {
      const input = checkInputs[observation.observationId]?.[node.ref];
      return input?.selected
        ? [{ observationId: observation.observationId, nodeRef: node.ref, expected: input.expected }]
        : [];
    })
  );
  const hasUnfilledCheck = draftChecks.some(check => !check.expected.trim());
  const draftDisabledReason = !online
    ? "引擎未连接"
    : sessionsLoading
      ? "正在读取探索会话"
      : !explorationSessionId
        ? "先选择探索会话"
        : hasUnfilledCheck
          ? "已选检查需手填预期文本"
          : undefined;

  async function startTask() {
    if (!taskId || starting || pending || !online) return;
    const visit = ++taskVisit.current;
    setStarting(true);
    setError("");
    try {
      await caseApi.taskStart(workspace, taskId, needsConfirm, confirmations);
      if (visit !== taskVisit.current) return;
      onStarted();
      onClose();
    } catch (cause) {
      if (visit === taskVisit.current) setError(cause instanceof Error ? cause.message : "启动任务失败");
    } finally {
      if (visit === taskVisit.current) setStarting(false);
    }
  }

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title="AI 修改"
      width={560}
      footer={
        <>
          <span className="case-footer-hint">{path}</span>
          <Button variant="secondary" onClick={onClose}>关闭</Button>
          {plan ? (
            <Button
              variant="primary"
              disabled={!online || !taskId || starting || pending > 0}
              disabledReason={!online ? "引擎未连接" : !taskId ? "计划未返回任务 ID" : pending ? `还有 ${pending} 项预期结果待确认` : undefined}
              onClick={() => void startTask()}
            >{starting ? "启动中…" : needsConfirm ? "确认并运行" : "开始任务"}</Button>
          ) : (
            <Button
              variant="primary"
              icon={<Sparkles size={16} strokeWidth={1.75} />}
              disabled={!online || !instruction.trim() || loading}
              disabledReason={!online ? "引擎未连接" : !instruction.trim() ? "先写修改要求" : undefined}
              onClick={() => void planTask()}
            >{loading ? "生成中…" : "生成计划"}</Button>
          )}
        </>
      }
    >
      <div className="case-drawer-stack">
        <label className="case-field">
          <span>修改要求</span>
          <textarea
            value={instruction}
            rows={4}
            placeholder="例如：补一条验证暂停广告隐藏的断言"
            disabled={starting || loading}
            onChange={event => {
              setInstruction(event.target.value);
              setPlan(undefined);
            }}
          />
        </label>
        {error && <p className="case-error-text" role="alert">{error}</p>}
        {loading && <Skeleton lines={6} />}
        {plan && (
          <>
            <div className="case-plan-head">
              <strong>{typeof plan.title === "string" ? plan.title : "修改计划"}</strong>
              <Badge tone={plan.status === "done" ? "ok" : plan.status === "running" ? "info" : "muted"}>
                {typeof plan.status === "string" ? statusLabels[plan.status] ?? plan.status : "已计划"}
              </Badge>
            </div>
            {needsConfirm && <p className="case-warning-text">计划包含新用例或新 Mock，运行前需要确认。</p>}
            <ol className="case-plan-points">
              {points.map((point, index) => {
                const basis = point.basis;
                const id = point.id ?? "";
                const draft = expectations[id];
                const cases = Array.isArray(point.cases) ? point.cases.map(String) : [];
                return (
                  <li key={String(point.id ?? index)}>
                    <div className="case-plan-point-head">
                      <span>{typeof point.text === "string" ? point.text : `要点 ${index + 1}`}</span>
                      {point.new ? <Badge tone="info">新用例</Badge> : null}
                    </div>
                    <div className="case-plan-meta">
                      <span>{basis ? `依据：${String(basis.ref ?? basis.type ?? "已找到")}` : "依据：缺少"}</span>
                      {cases.length > 0 && <code>{cases.join(" · ")}</code>}
                    </div>
                    {taskPointNeedsConfirmation(point) && (
                      <TaskExpectation
                        value={draft?.value ?? point.expected ?? ""}
                        confirmed={draft?.confirmed ?? false}
                        onChange={(value, confirmed) => setExpectations(previous => ({
                          ...previous, [id]: { value, confirmed },
                        }))}
                      />
                    )}
                    {Array.isArray(point.mocks) && point.mocks.length > 0 && (
                      <small>Mock：{point.mocks.map(String).join(" · ")}</small>
                    )}
                  </li>
                );
              })}
            </ol>
            {!points.length && <p className="case-muted-line">计划没有返回要点。</p>}
            <details className="case-raw-plan">
              <summary>计划原文</summary>
              <pre>{JSON.stringify(plan, null, 2)}</pre>
            </details>
          </>
        )}
        <section style={{ display: "grid", gap: 12, paddingTop: 16, borderTop: "1px solid var(--border)" }}>
          <div className="case-plan-head">
            <strong>从探索会话导入动作草稿</strong>
            <Button
              size="sm"
              variant="ghost"
              disabled={!online || sessionsLoading || drafting || importing}
              disabledReason={!online ? "引擎未连接" : undefined}
              onClick={() => void loadExplorationSessions()}
            >{sessionsLoading ? "读取中…" : "刷新会话"}</Button>
          </div>
          <p className="case-muted-line">
            检查时点按会话动作顺序排列，默认最后一次观察。节点编号只属于所在时点，切换时会保留其他时点已选检查。预期文本由你手填。
          </p>
          {sessionsError && <p className="case-error-text" role="alert">{sessionsError}</p>}
          {!online && <p className="case-muted-line">引擎未连接，暂不能读取探索会话。</p>}
          {online && sessionsLoading && !sessionsLoaded && <Skeleton lines={3} />}
          {online && sessionsLoaded && !sessions.length && (
            <p className="case-muted-line">当前工作区还没有探索会话。</p>
          )}
          {online && sessions.length > 0 && (
            <>
              <Field label="探索会话">
                <select
                  value={explorationSessionId}
                  disabled={sessionsLoading || drafting || importing}
                  onChange={event => chooseExplorationSession(event.target.value)}
                >
                  {sessions.map(session => (
                    <option key={session.id} value={session.id}>
                      {session.title} · {session.id.slice(-6)}
                    </option>
                  ))}
                </select>
              </Field>
              {observations.length > 0 ? (
                <>
                  <Field label="检查时点">
                    <select
                      value={currentObservationId}
                      disabled={sessionsLoading || drafting || importing}
                      onChange={event => chooseObservation(event.target.value)}
                    >
                      {observations.map((observation, index) => (
                        <option key={observation.observationId} value={observation.observationId}>
                          第 {index + 1} 次观察 · {observation.nodes.length} 个可检查节点
                        </option>
                      ))}
                    </select>
                  </Field>
                  {observationNodes.length > 0 ? (
                    <div className="case-device-list" role="group" aria-label="可检查节点">
                      {observationNodes.map(node => {
                        const input = checkInputs[currentObservationId]?.[node.ref];
                        const selected = input?.selected ?? false;
                        const expected = input?.expected ?? "";
                        return (
                          <div
                            key={node.ref}
                            className="case-device-option"
                            style={{ flexDirection: "column", alignItems: "stretch", gap: 8, cursor: "default" }}
                          >
                            <label style={{ display: "flex", alignItems: "center", gap: 8 }}>
                              <input
                                type="checkbox"
                                checked={selected}
                                disabled={sessionsLoading || drafting || importing}
                                onChange={event => setNodeSelected(currentObservationId, node.ref, event.target.checked)}
                              />
                              <span>节点 #{node.ref}</span>
                              <code>{node.id}</code>
                            </label>
                            {node.text && (
                              <small className="case-muted-line" style={{ marginLeft: 24 }}>
                                页面文本 {node.text}
                              </small>
                            )}
                            <Input
                              size="sm"
                              value={expected}
                              disabled={!selected || sessionsLoading || drafting || importing}
                              placeholder="手填预期文本"
                              aria-label={`观察 ${selectedObservationIndex + 1} 节点 ${node.ref} 的检查预期`}
                              autoComplete="off"
                              onChange={event => setNodeExpected(currentObservationId, node.ref, event.target.value)}
                            />
                          </div>
                        );
                      })}
                    </div>
                  ) : (
                    <p className="case-muted-line">该观察点没有可检查的文本节点，可切换其他时点或直接预览已记录动作。</p>
                  )}
                  {draftChecks.length > 0 && (
                    <p className="case-muted-line">已选 {draftChecks.length} 项检查，切换时点会保留。</p>
                  )}
                </>
              ) : (
                <p className="case-muted-line">该会话没有可用的观察点，可直接预览已记录动作。</p>
              )}
              {hasUnfilledCheck && <p className="case-warning-text">已选检查需手填预期文本后才能生成预览。</p>}
              <div>
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={drafting || importing}
                  disabledReason={draftDisabledReason}
                  onClick={() => void previewExplorationDraft()}
                >{drafting ? "生成中…" : draftPreview ? "更新预览" : "预览动作草稿"}</Button>
              </div>
            </>
          )}
          {draftError && <p className="case-error-text" role="alert">{draftError}</p>}
          {draftPreview && (
            <>
              <div className="case-plan-head">
                <strong>动作草稿预览</strong>
                <Badge tone="muted">未验证</Badge>
                <span className="case-muted-line">{draftPreview.checkCount} 项显式检查</span>
              </div>
              <p className="case-warning-text">草稿尚未回放验证，检查预期仅来自上方手填内容。</p>
              <div style={{ height: 320 }}>
                <CodeView value={draftPreview.source} readOnly ariaLabel="动作草稿预览" />
              </div>
              <div style={{ display: "flex", justifyContent: "flex-end" }}>
                <Button
                  size="sm"
                  variant="primary"
                  disabled={importing}
                  disabledReason={!online ? "引擎未连接" : !onImportDraft ? "当前用例页暂不能导入动作草稿" : undefined}
                  onClick={() => void importExplorationDraft()}
                >{importing ? "导入中…" : "导入到新用例"}</Button>
              </div>
            </>
          )}
        </section>
      </div>
    </Drawer>
  );
}
