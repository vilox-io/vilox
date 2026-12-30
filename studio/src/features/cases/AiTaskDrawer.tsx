import { useEffect, useId, useRef, useState } from "react";
import { Sparkles } from "lucide-react";
import { Badge, Button, Drawer, Field, Input, Skeleton } from "../../ui";
import { call } from "../../bridge";
import { buildTaskConfirmations, caseApi, taskPointChecks, taskPointNeedsConfirmation, taskPlanPoints, type TaskCheckDecision } from "./api";
import { TaskExpectation, TaskPlanChecksReview } from "./TaskExpectations";
import { CodeView } from "./CodeView";
import {
  buildExplorationDraftRequest,
  explorationNodeCondition,
  parseExplorationDraft,
  type ExplorationCheck,
  type ExplorationCheckCondition,
  type ExplorationCheckInput,
  type ExplorationDraft,
  type ExplorationObservationSource,
  type ExplorationVisualCheckInput,
} from "../home/exploration-draft";

export type {
  ExplorationCheck,
  ExplorationCheckCondition,
  ExplorationDraft,
  ExplorationObservationSource,
} from "../home/exploration-draft";

const statusLabels: Record<string, string> = {
  planned: "已计划",
  running: "运行中",
  done: "已完成",
};

export interface ExplorationNode {
  ref: number;
  id: string;
  text?: string;
  editable?: boolean;
  checked?: boolean;
}

export interface ExplorationObservation {
  observationId: string;
  source: ExplorationObservationSource;
  nodes: ExplorationNode[];
  localInput?: boolean;
}

export interface ExplorationSession {
  id: string;
  appId?: string;
  title: string;
  observations: ExplorationObservation[];
  hasLaunch: boolean;
}

export interface ExplorationLocalStep {
  observationId: string;
  module: string;
}

export function parseExplorationSession(raw: unknown): ExplorationSession | undefined {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return undefined;
  const value = raw as Record<string, unknown>;
  if (typeof value.id !== "string" || !value.id) return undefined;
  const calls = Array.isArray(value.calls) ? value.calls : [];
  const localInputObservations = new Set<string>();
  for (const rawCall of calls) {
    if (!rawCall || typeof rawCall !== "object") continue;
    const call = rawCall as Record<string, unknown>;
    if (call.method !== "agent.localInput" || call.status !== "done") continue;
    const params = call.params;
    if (!params || typeof params !== "object" || Array.isArray(params)) continue;
    const observationId = (params as Record<string, unknown>).observationId;
    if (typeof observationId === "string" && observationId.trim()) {
      localInputObservations.add(observationId);
    }
  }
  const observations: ExplorationObservation[] = [];
  const observationIds = new Set<string>();
  let hasLaunch = false;
  for (const rawCall of calls) {
    if (!rawCall || typeof rawCall !== "object") continue;
    const call = rawCall as Record<string, unknown>;
    if (call.method === "app.launch") {
      hasLaunch = true;
    } else if (call.method === "device.act") {
      const params = call.params;
      if (params && typeof params === "object" && !Array.isArray(params) &&
          (params as Record<string, unknown>).action === "launch") {
        hasLaunch = true;
      }
    }
    if (call.method === "device.observe" || call.method === "web.observe") {
      if (typeof call.id !== "string" || !call.id.trim() || observationIds.has(call.id)) continue;
      if (!Array.isArray(call.observed) && !localInputObservations.has(call.id)) continue;
      const native = call.method === "device.observe";
      const nodes: ExplorationNode[] = [];
      const observed = Array.isArray(call.observed) ? call.observed : [];
      for (const rawNode of observed) {
        if (!rawNode || typeof rawNode !== "object") continue;
        const node = rawNode as Record<string, unknown>;
        if (!Number.isInteger(node.ref) || typeof node.id !== "string" || !node.id.trim()) continue;
        const ref = node.ref as number;
        if (ref < 1 || nodes.some(existing => existing.ref === ref)) continue;
        const editable = native && node.editable === true;
        const rawChecked = native ? node.checked : undefined;
        const checked = typeof rawChecked === "boolean" ? rawChecked : undefined;
        nodes.push({
          ref,
          id: node.id,
          ...(typeof node.text === "string" && node.text ? { text: node.text } : {}),
          ...(editable ? { editable: true } : {}),
          ...(checked !== undefined ? { checked } : {}),
        });
      }
      observationIds.add(call.id);
      observations.push({
        observationId: call.id,
        source: call.method === "web.observe" ? "web" : "native",
        nodes,
        ...(localInputObservations.has(call.id) ? { localInput: true } : {}),
      });
      continue;
    }
    if (call.method !== "agent.localInput" || call.status !== "done") continue;
    const params = call.params;
    if (!params || typeof params !== "object" || Array.isArray(params)) continue;
    const observationId = (params as Record<string, unknown>).observationId;
    if (typeof observationId !== "string" || !observationId.trim() || observationIds.has(observationId)) continue;
    observationIds.add(observationId);
    observations.push({
      observationId,
      source: "native",
      nodes: [],
      localInput: true,
    });
  }
  const title = typeof value.title === "string" && value.title.trim()
    ? value.title.trim()
    : "未命名探索会话";
  const target = value.target as { appId?: unknown } | undefined;
  const appId = typeof target?.appId === "string" ? target.appId : undefined;
  return { id: value.id, title, observations, hasLaunch, appId };
}

export function parseExplorationSessions(raw: unknown): ExplorationSession[] {
  if (!Array.isArray(raw)) return [];
  const sessions: ExplorationSession[] = [];
  for (const item of raw) {
    if (item?.draftAvailability?.available !== true) continue;
    const session = parseExplorationSession(item);
    if (session) sessions.push(session);
  }
  return sessions;
}

export interface ExplorationChecksController {
  observations: ExplorationObservation[];
  selectedObservationId: string;
  selectedObservationIndex: number;
  nodes: ExplorationNode[];
  checkInputs: Record<string, Record<number, ExplorationCheckInput>>;
  visualChecks: Record<string, ExplorationVisualCheckInput[]>;
  localStepInputs: Record<string, string>;
  draftChecks: ExplorationCheck[];
  draftLocalSteps: ExplorationLocalStep[];
  hasUnfilledCheck: boolean;
  localStepIssue: string;
  selectObservation: (observationId: string) => void;
  setNodeSelected: (observationId: string, nodeRef: number, selected: boolean) => void;
  setNodeExpected: (observationId: string, nodeRef: number, expected?: string) => void;
  setNodeCheckedExpected: (observationId: string, nodeRef: number, expected: boolean) => void;
  addVisualCheck: (observationId: string) => void;
  setVisualCheckExpected: (observationId: string, id: string, expected: string) => void;
  removeVisualCheck: (observationId: string, id: string) => void;
  setLocalStepModule: (observationId: string, module: string) => void;
  clear: () => void;
}

export function useExplorationChecks(
  session?: ExplorationSession,
  onChange?: () => void,
): ExplorationChecksController {
  const observations = session?.observations ?? [];
  const sessionId = session?.id ?? "";
  const [selectedObservationId, setSelectedObservationId] = useState("");
  const [checkInputs, setCheckInputs] = useState<Record<string, Record<number, ExplorationCheckInput>>>({});
  const [visualChecks, setVisualChecks] = useState<Record<string, ExplorationVisualCheckInput[]>>({});
  const [localStepInputs, setLocalStepInputs] = useState<Record<string, string>>({});
  const visualCheckSequence = useRef(0);
  const previousSessionId = useRef(sessionId);
  const onChangeRef = useRef(onChange);
  onChangeRef.current = onChange;

  useEffect(() => {
    const currentObservations = session?.observations ?? [];
    const switched = previousSessionId.current !== sessionId;
    previousSessionId.current = sessionId;
    setSelectedObservationId(current => {
      if (!switched && current &&
          currentObservations.some(observation => observation.observationId === current)) {
        return current;
      }
      return currentObservations.at(-1)?.observationId ?? "";
    });
  }, [sessionId, session]);

  const selectedObservation = observations.find(observation =>
    observation.observationId === selectedObservationId
  ) ?? observations.at(-1);
  const selectedObservationIndex = selectedObservation
    ? observations.findIndex(observation => observation.observationId === selectedObservation.observationId)
    : -1;
  const currentObservationId = selectedObservation?.observationId ?? "";
  const nodes = selectedObservation?.nodes ?? [];
  const selectedVisualChecks = visualChecks[currentObservationId] ?? [];
  const { checks: draftChecks, localSteps: draftLocalSteps, hasUnfilledCheck } = buildExplorationDraftRequest(
    observations,
    checkInputs,
    visualChecks,
    localStepInputs,
  );
  let localStepIssue = "";
  for (const step of draftLocalSteps) localStepIssue ||= localStepPathError(step.module);

  function selectObservation(observationId: string) {
    if (observationId === currentObservationId) return;
    setSelectedObservationId(observationId);
    onChangeRef.current?.();
  }

  function setNodeSelected(observationId: string, nodeRef: number, selected: boolean) {
    onChangeRef.current?.();
    setCheckInputs(current => {
      const observation = current[observationId] ?? {};
      const existing = observation[nodeRef];
      return {
        ...current,
        [observationId]: {
          ...observation,
          [nodeRef]: existing ? { ...existing, selected } : { selected },
        },
      };
    });
  }

  function setNodeExpected(observationId: string, nodeRef: number, expected?: string) {
    onChangeRef.current?.();
    setCheckInputs(current => {
      const observation = current[observationId] ?? {};
      const existing = observation[nodeRef] ?? { selected: false };
      return {
        ...current,
        [observationId]: {
          ...observation,
          [nodeRef]: {
            ...existing,
            expected,
          },
        },
      };
    });
  }

  function setNodeCheckedExpected(observationId: string, nodeRef: number, expectedChecked: boolean) {
    onChangeRef.current?.();
    setCheckInputs(current => {
      const observation = current[observationId] ?? {};
      const existing = observation[nodeRef] ?? { selected: false };
      return {
        ...current,
        [observationId]: {
          ...observation,
          [nodeRef]: {
            ...existing,
            expectedChecked,
          },
        },
      };
    });
  }

  function addVisualCheck(observationId: string) {
    if (!observationId) return;
    onChangeRef.current?.();
    const id = `visual-${++visualCheckSequence.current}`;
    setVisualChecks(current => ({
      ...current,
      [observationId]: [...(current[observationId] ?? []), { id, expectation: "" }],
    }));
  }

  function setVisualCheckExpected(observationId: string, id: string, expectation: string) {
    onChangeRef.current?.();
    setVisualChecks(current => ({
      ...current,
      [observationId]: (current[observationId] ?? []).map(item => item.id === id ? { ...item, expectation } : item),
    }));
  }

  function removeVisualCheck(observationId: string, id: string) {
    onChangeRef.current?.();
    setVisualChecks(current => ({
      ...current,
      [observationId]: (current[observationId] ?? []).filter(item => item.id !== id),
    }));
  }

  function setLocalStepModule(observationId: string, module: string) {
    onChangeRef.current?.();
    setLocalStepInputs(current => ({
      ...current,
      [observationId]: module,
    }));
  }

  function clear() {
    setCheckInputs({});
    setVisualChecks({});
    setLocalStepInputs({});
    visualCheckSequence.current = 0;
  }

  return {
    observations,
    selectedObservationId: currentObservationId,
    selectedObservationIndex,
    nodes,
    checkInputs,
    visualChecks,
    localStepInputs,
    draftChecks,
    draftLocalSteps,
    hasUnfilledCheck,
    localStepIssue,
    selectObservation,
    setNodeSelected,
    setNodeExpected,
    setNodeCheckedExpected,
    addVisualCheck,
    setVisualCheckExpected,
    removeVisualCheck,
    setLocalStepModule,
    clear,
  };
}

export function ExplorationCheckEditor({
  checks,
  disabled = false,
}: {
  checks: ExplorationChecksController;
  disabled?: boolean;
}) {
  const radioGroupPrefix = useId();
  if (!checks.observations.length) {
    return <p className="case-muted-line">该会话没有可用的观察点，可直接预览已记录动作。</p>;
  }
  const selectedObservation = checks.observations.find(
    observation => observation.observationId === checks.selectedObservationId,
  );
  const localInputRequired = selectedObservation?.localInput === true;
  const localStepModule = checks.localStepInputs[checks.selectedObservationId] ?? "";
  const localStepIssue = localStepPathError(localStepModule);
  const selectedVisualChecks = checks.visualChecks[checks.selectedObservationId] ?? [];
  return (
    <>
      <Field label="检查时点">
        <select
          value={checks.selectedObservationId}
          disabled={disabled}
          onChange={event => checks.selectObservation(event.target.value)}
        >
          {checks.observations.map((observation, index) => (
            <option key={observation.observationId} value={observation.observationId}>
              第 {index + 1} 次观察 · {observation.source === "web" ? "网页" : "原生"} · {observation.nodes.length} 个可检查节点
              {observation.localInput ? " · 本机输入" : ""}
              {checks.localStepInputs[observation.observationId]?.trim() && (
                localStepPathError(checks.localStepInputs[observation.observationId]) ? " · 路径无效" : " · 含本机步骤"
              )}
            </option>
          ))}
        </select>
      </Field>
      {checks.nodes.length > 0 ? (
        <div className="case-device-list" role="group" aria-label="可检查节点">
          {checks.nodes.map(node => {
            const input = checks.checkInputs[checks.selectedObservationId]?.[node.ref];
            const selected = input?.selected ?? false;
            const condition = selectedObservation
              ? explorationNodeCondition(selectedObservation, node)
              : "text";
            const expected = input?.expected;
            const expectedChecked = input?.expectedChecked;
            const radioName = `${radioGroupPrefix}-${node.ref}`;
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
                    disabled={disabled}
                    onChange={event => checks.setNodeSelected(checks.selectedObservationId, node.ref, event.target.checked)}
                  />
                  <span>节点 #{node.ref}</span>
                  <code>{node.id}</code>
                </label>
                {condition !== "inputValue" && node.text && (
                  <small className="case-muted-line" style={{ marginLeft: 24 }}>
                    页面文本 {node.text}
                  </small>
                )}
                {condition !== "checked" && (
                  <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
                    <Input
                      size="sm"
                      value={expected ?? ""}
                      disabled={!selected || disabled || expected === ""}
                      placeholder={condition === "inputValue" ? "预期输入值" : "预期文本"}
                      aria-label={`观察 ${checks.selectedObservationIndex + 1} 节点 ${node.ref} 的预期`}
                      autoComplete="off"
                      style={{ flex: 1, minWidth: 0 }}
                      onChange={event => {
                        const value = event.target.value;
                        checks.setNodeExpected(
                          checks.selectedObservationId,
                          node.ref,
                          value === "" ? undefined : value,
                        );
                      }}
                    />
                    <label style={{ display: "flex", alignItems: "center", gap: 6, whiteSpace: "nowrap" }}>
                      <input
                        type="checkbox"
                        checked={expected === ""}
                        disabled={!selected || disabled}
                        aria-label={`观察 ${checks.selectedObservationIndex + 1} 节点 ${node.ref} 的预期为空`}
                        onChange={event => checks.setNodeExpected(
                          checks.selectedObservationId,
                          node.ref,
                          event.target.checked ? "" : undefined,
                        )}
                      />
                      <span>应为空</span>
                    </label>
                  </div>
                )}
                {condition === "checked" && (
                  <div
                    role="radiogroup"
                    aria-label={`观察 ${checks.selectedObservationIndex + 1} 节点 ${node.ref} 的勾选预期`}
                    style={{ display: "flex", alignItems: "center", gap: 16, marginLeft: 24 }}
                  >
                    <label style={{ display: "flex", alignItems: "center", gap: 6 }}>
                      <input
                        type="radio"
                        name={radioName}
                        checked={expectedChecked === true}
                        disabled={!selected || disabled}
                        onChange={() => checks.setNodeCheckedExpected(checks.selectedObservationId, node.ref, true)}
                      />
                      <span>选中</span>
                    </label>
                    <label style={{ display: "flex", alignItems: "center", gap: 6 }}>
                      <input
                        type="radio"
                        name={radioName}
                        checked={expectedChecked === false}
                        disabled={!selected || disabled}
                        onChange={() => checks.setNodeCheckedExpected(checks.selectedObservationId, node.ref, false)}
                      />
                      <span>未选中</span>
                    </label>
                  </div>
                )}
              </div>
            );
          })}
        </div>
      ) : (
        <p className="case-muted-line">
          {localInputRequired
            ? "该观察点对应成功的本机输入，没有可展示的可检查节点；请在下方填写本机步骤模块。"
            : "该观察点没有可检查的节点，可切换其他时点或直接预览已记录动作。"}
        </p>
      )}
      <div className="case-visual-checks">
        <div className="case-plan-head">
          <strong>显式视觉检查</strong>
          <Button
            size="sm"
            variant="ghost"
            disabled={disabled || !checks.selectedObservationId}
            onClick={() => checks.addVisualCheck(checks.selectedObservationId)}
          >＋ 添加视觉检查</Button>
        </div>
        <p className="case-muted-line">
          写下希望模型针对该时点画面判断的事实，例如“视频正在播放且进度在推进”。视觉检查由模型审阅，模型不可用时保持未验证。
        </p>
        {selectedVisualChecks.map((check, index) => (
          <div key={check.id} style={{ display: "flex", alignItems: "center", gap: 8 }}>
            <Input
              size="sm"
              value={check.expectation}
              disabled={disabled}
              placeholder={index === 0 ? "例如：视频正在播放且进度在推进" : "视觉检查预期"}
              aria-label={`观察 ${checks.selectedObservationIndex + 1} 的第 ${index + 1} 项视觉预期`}
              autoComplete="off"
              style={{ flex: 1, minWidth: 0 }}
              onChange={event => checks.setVisualCheckExpected(checks.selectedObservationId, check.id, event.target.value)}
            />
            <Button
              size="sm"
              variant="ghost"
              disabled={disabled}
              aria-label={`移除第 ${index + 1} 项视觉检查`}
              onClick={() => checks.removeVisualCheck(checks.selectedObservationId, check.id)}
            >移除</Button>
          </div>
        ))}
      </div>
      <details className="case-raw-plan" key={checks.selectedObservationId}>
        <summary>
          本机步骤{localInputRequired ? "（本机输入必需）" : "（可选）"}{localStepIssue ? " · 路径无效" : localStepModule.trim() ? " · 已填写" : ""}
        </summary>
        <div style={{ paddingTop: 8 }}>
          <Field
            label="本机步骤"
            hint="只填相对当前用例文件的模块路径；该时点检查后调用模块导出的 async function apply(context)。不要在这里填写密码，需要本机凭据时由模块自行读取。"
            error={localStepIssue || undefined}
          >
            <Input
              size="sm"
              value={localStepModule}
              disabled={disabled}
              placeholder="./steps/local"
              autoComplete="off"
              onChange={event => checks.setLocalStepModule(checks.selectedObservationId, event.target.value)}
            />
          </Field>
        </div>
      </details>
      {checks.draftChecks.length > 0 && (
        <p className="case-muted-line">已选 {checks.draftChecks.length} 项检查。</p>
      )}
      {checks.hasUnfilledCheck && (
        <p className="case-warning-text">请为选中的检查项指定预期。</p>
      )}
    </>
  );
}

const draftConditionLabels: Record<ExplorationCheckCondition, string> = {
  text: "文本",
  inputValue: "输入值",
  checked: "选中状态",
  visual: "视觉审查",
};

export function shortExplorationRef(value: string) {
  return value.length > 14 ? `${value.slice(0, 6)}…${value.slice(-5)}` : value;
}

export function ExplorationDraftProvenance({
  draft,
}: {
  draft: ExplorationDraft;
}) {
  const provenance = draft.provenance;
  return (
    <details className="case-raw-plan">
      <summary>预期来源 · {provenance.checks.length} 项检查 · {provenance.actions.length} 个动作</summary>
      <div className="case-drawer-stack">
        <p className="case-muted-line">
          预期由作者在探索会话 <code>{shortExplorationRef(provenance.sessionId)}</code> 中显式设置。动作和观察只提供来源，不会自动形成断言。
        </p>
        {provenance.checks.length > 0 && (
          <ul className="case-plan-points">
            {provenance.checks.map(check => (
              <li key={`${check.step}-${check.obligationId}`}>
                <div className="case-plan-point-head">
                  <span>步骤 {check.step + 1} · {draftConditionLabels[check.condition]}</span>
                  <code>{check.obligationId}</code>
                </div>
                <div className="case-plan-meta" style={{ overflowWrap: "anywhere" }}>
                  <span>作者预期 · 观察 {shortExplorationRef(check.observationId)}</span>
                  <span>证据 {check.evidenceRefs.length > 0 ? check.evidenceRefs.map(shortExplorationRef).join(" · ") : "无"}</span>
                </div>
              </li>
            ))}
          </ul>
        )}
        {provenance.actions.length > 0 && (
          <details className="case-raw-plan">
            <summary>动作与调用来源 · {provenance.actions.length} 步</summary>
            <ul className="case-plan-points">
              {provenance.actions.map(action => (
                <li key={`${action.step}-${action.callId}`}>
                  <div className="case-plan-point-head">
                    <span>步骤 {action.step + 1} · {action.operation}</span>
                    <code>{shortExplorationRef(action.callId)}</code>
                  </div>
                  {(action.observationId || action.nodeRef !== undefined) && (
                    <div className="case-plan-meta">
                      {action.observationId && <span>观察 {shortExplorationRef(action.observationId)}</span>}
                      {action.nodeRef !== undefined && <span>节点 #{action.nodeRef}</span>}
                    </div>
                  )}
                </li>
              ))}
            </ul>
          </details>
        )}
      </div>
    </details>
  );
}

export function ExplorationDraftPreview({
  draft,
  source = draft.source,
  editable = false,
  onChange,
  ariaLabel = "动作草稿预览",
  height = 320,
}: {
  draft: ExplorationDraft;
  source?: string;
  editable?: boolean;
  onChange?: (source: string) => void;
  ariaLabel?: string;
  height?: number;
}) {
  const edited = source !== draft.source;
  const includesVision = draft.provenance.checks.some(check => check.condition === "visual");
  return (
    <>
      <div className="case-plan-head">
        <strong>动作草稿预览</strong>
        <Badge tone="muted">未验证</Badge>
        {includesVision && <Badge tone="info">{edited ? "原稿含视觉审查" : "含视觉审查"}</Badge>}
        <span className="case-muted-line">{edited && "原稿 "}{draft.checkCount} 项显式检查</span>
      </div>
      <p className={edited || includesVision ? "case-muted-line" : "case-warning-text"}>
        {edited ? "源码已编辑。下方来源对应生成时的动作和检查。" : includesVision
          ? "草稿尚未验证。视觉检查由模型审阅当前画面，结果可能通过、失败或未验证；其余检查仍按各自断言判定。"
          : "草稿尚未回放验证，检查预期仅来自上方设置。"}
      </p>
      <ExplorationDraftProvenance draft={draft} />
      <div style={{ height }}>
        <CodeView value={source} readOnly={!editable} onChange={onChange} ariaLabel={ariaLabel} />
      </div>
    </>
  );
}

export function launchFixtureError(value: string, example = "./fixtures/launch") {
  const fixture = value.trim();
  if (!fixture) return "";
  if (!/^\.\/[A-Za-z0-9_-]+(?:\/[A-Za-z0-9_-]+)*$/.test(fixture)) {
    return `需为相对生成文件的模块路径，例如 ${example}`;
  }
  return "";
}

function localStepPathError(value: string) {
  return launchFixtureError(value, "./steps/local");
}

export function ExplorationLaunchFixtureField({
  value,
  onChange,
  disabled = false,
}: {
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
}) {
  return (
    <details className="case-raw-plan">
      <summary>高级选项</summary>
      <div style={{ paddingTop: 8 }}>
        <Field
          label="启动 fixture"
          hint="相对即将生成的用例文件解析，例如 ./fixtures/launch；该模块需导出名为 launch 的 fixture，由它编排启动。留空时保持默认启动。"
          error={launchFixtureError(value) || undefined}
        >
          <Input
            size="sm"
            value={value}
            disabled={disabled}
            placeholder="./fixtures/launch"
            autoComplete="off"
            onChange={event => onChange(event.target.value)}
          />
        </Field>
      </div>
    </details>
  );
}

export function ExplorationProxyOptionalField({
  checked,
  onChange,
  disabled = false,
}: {
  checked: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
}) {
  return (
    <div>
      <label style={{ display: "flex", alignItems: "center", gap: 8 }}>
        <input
          type="checkbox"
          checked={checked}
          disabled={disabled}
          onChange={event => onChange(event.target.checked)}
        />
        <span>仅操作本地界面</span>
      </label>
      <p className="case-muted-line" style={{ marginTop: 4, marginLeft: 24 }}>
        允许跳过工作区代理。需要抓取启动请求时请留空。
      </p>
    </div>
  );
}

export interface ExplorationDraftController {
  preview?: ExplorationDraft;
  drafting: boolean;
  error: string;
  generate: (
    workspace: string,
    online: boolean,
    sessionId: string,
    checks: ExplorationCheck[],
    launchFixture?: string,
    localSteps?: ExplorationLocalStep[],
    proxyOptional?: boolean,
  ) => Promise<ExplorationDraft | undefined>;
  invalidate: () => void;
  reset: () => void;
}

export function useExplorationDraft(): ExplorationDraftController {
  const [preview, setPreview] = useState<ExplorationDraft>();
  const [drafting, setDrafting] = useState(false);
  const [error, setError] = useState("");
  const visit = useRef(0);
  const active = useRef(0);

  useEffect(() => () => {
    visit.current++;
    active.current = 0;
  }, []);

  function reset() {
    visit.current++;
    active.current = 0;
    setPreview(undefined);
    setDrafting(false);
    setError("");
  }

  function invalidate() {
    reset();
  }

  async function generate(
    workspace: string,
    online: boolean,
    sessionId: string,
    checks: ExplorationCheck[],
    launchFixture?: string,
    localSteps?: ExplorationLocalStep[],
    proxyOptional?: boolean,
  ) {
    if (!workspace || !online || !sessionId || active.current) return undefined;
    if (checks.some(check => {
      if (check.condition === "checked") return typeof check.expected !== "boolean";
      return typeof check.expected !== "string";
    })) {
      setError("请为选中的检查项指定预期");
      return undefined;
    }
    const current = ++visit.current;
    active.current = current;
    setDrafting(true);
    setError("");
    setPreview(undefined);
    try {
      const fixture = launchFixture?.trim();
      const request = {
        sessionId,
        ...(fixture ? { launchFixture: fixture } : {}),
        ...(checks.length ? { checks } : {}),
        ...(localSteps?.length ? { localSteps } : {}),
        ...(proxyOptional ? { network: { proxyOptional: true } } : {}),
      };
      const result = await call("agent.draft", workspace, request);
      if (current !== visit.current) return undefined;
      const next = {
        ...parseExplorationDraft(result),
        draftRequest: { ...request, sessionRevision: result.sessionRevision },
      };
      setPreview(next);
      return next;
    } catch (cause) {
      if (current !== visit.current) return undefined;
      setError(cause instanceof Error ? cause.message : "生成动作草稿失败");
      return undefined;
    } finally {
      if (current === visit.current) {
        active.current = 0;
        setDrafting(false);
      }
    }
  }

  return { preview, drafting, error, generate, invalidate, reset };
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
  const [checkDecisions, setCheckDecisions] = useState<Record<string, TaskCheckDecision>>({});
  const taskVisit = useRef(0);
  const [loading, setLoading] = useState(false);
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState("");
  const [sessions, setSessions] = useState<ExplorationSession[]>([]);
  const [sessionsLoading, setSessionsLoading] = useState(false);
  const [sessionsLoaded, setSessionsLoaded] = useState(false);
  const [sessionsError, setSessionsError] = useState("");
  const [explorationSessionId, setExplorationSessionId] = useState("");
  const [launchFixture, setLaunchFixture] = useState("");
  const [proxyOptional, setProxyOptional] = useState(false);
  const [importError, setImportError] = useState("");
  const [importing, setImporting] = useState(false);
  const sessionVisit = useRef(0);
  const explorationDraft = useExplorationDraft();
  const selectedSession = sessions.find(session => session.id === explorationSessionId);
  const explorationChecks = useExplorationChecks(selectedSession, () => {
    explorationDraft.invalidate();
    setImportError("");
  });
  const draftPreview = explorationDraft.preview;
  const drafting = explorationDraft.drafting;
  const draftError = explorationDraft.error;

  useEffect(() => {
    if (!open) return;
    sessionVisit.current++;
    explorationDraft.reset();
    explorationChecks.clear();
    setInstruction("");
    setPlan(undefined);
    setExpectations({});
    setCheckDecisions({});
    setError("");
    setLoading(false);
    setStarting(false);
    setSessions([]);
    setSessionsLoading(false);
    setSessionsLoaded(false);
    setSessionsError("");
    setExplorationSessionId("");
    setLaunchFixture("");
    setProxyOptional(false);
    setImportError("");
    setImporting(false);
    return () => { taskVisit.current++; };
  }, [open, path, workspace]);

  useEffect(() => {
    if (!open) return;
    if (!online || !workspace) {
      sessionVisit.current++;
      explorationDraft.reset();
      setSessionsLoading(false);
      return;
    }
    void loadExplorationSessions();
    return () => {
      sessionVisit.current++;
      explorationDraft.reset();
    };
  }, [open, workspace, online]);

  async function loadExplorationSessions() {
    if (!workspace || !online) return;
    const visit = ++sessionVisit.current;
    explorationDraft.reset();
    setLaunchFixture("");
    setProxyOptional(false);
    setImportError("");
    setSessionsLoading(true);
    setSessionsError("");
    try {
      const value = await call("agent.list", workspace, {});
      if (visit !== sessionVisit.current) return;
      const next = parseExplorationSessions(value);
      setSessions(next);
      setExplorationSessionId(current => next.some(session => session.id === current) ? current : "");
      explorationChecks.clear();
      explorationDraft.reset();
      setImportError("");
      setSessionsLoaded(true);
    } catch (cause) {
      if (visit !== sessionVisit.current) return;
      setSessions([]);
      setExplorationSessionId("");
      explorationChecks.clear();
      setSessionsError(cause instanceof Error ? cause.message : "读取探索会话失败");
      setSessionsLoaded(true);
    } finally {
      if (visit === sessionVisit.current) setSessionsLoading(false);
    }
  }

  function chooseExplorationSession(id: string) {
    if (id === explorationSessionId) return;
    taskVisit.current++;
    setPlan(undefined);
    setExpectations({});
    setCheckDecisions({});
    setError("");
    explorationDraft.invalidate();
    explorationChecks.clear();
    setLaunchFixture("");
    setProxyOptional(false);
    setImportError("");
    setExplorationSessionId(id);
  }

  function changeLaunchFixture(value: string) {
    setLaunchFixture(value);
    explorationDraft.invalidate();
    setImportError("");
  }

  function changeProxyOptional(checked: boolean) {
    setProxyOptional(checked);
    explorationDraft.invalidate();
    setImportError("");
  }

  async function previewExplorationDraft() {
    if (!workspace || !online || !explorationSessionId || drafting || importing ||
        explorationChecks.hasUnfilledCheck || explorationChecks.localStepIssue) return;
    setImportError("");
    const fixture = selectedSession?.hasLaunch ? launchFixture.trim() : "";
    await explorationDraft.generate(
      workspace,
      online,
      explorationSessionId,
      explorationChecks.draftChecks,
      fixture,
      explorationChecks.draftLocalSteps,
      proxyOptional,
    );
  }

  async function importExplorationDraft() {
    if (!draftPreview || !onImportDraft || !online || importing) return;
    setImporting(true);
    setImportError("");
    try {
      await onImportDraft(draftPreview);
    } catch (cause) {
      setImportError(cause instanceof Error ? cause.message : "导入动作草稿失败");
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
    setCheckDecisions({});
    try {
      const result = await caseApi.taskPlan(workspace, {
        text: instruction.trim(),
        casePath: path,
        caseSource: source,
        sessionId: selectedSession?.id,
      });
      if (visit === taskVisit.current) setPlan(result);
    } catch (cause) {
      if (visit === taskVisit.current) setError(cause instanceof Error ? cause.message : "生成计划失败");
    } finally {
      if (visit === taskVisit.current) setLoading(false);
    }
  }

  const taskId = taskIdOf(plan);
  const alreadyStarted = plan?.status === "running" || plan?.status === "done";
  const points = taskPlanPoints(plan);
  const confirmationBuild = buildTaskConfirmations(points, expectations, checkDecisions);
  const confirmations = confirmationBuild.confirmations;
  const pendingExpectations = confirmationBuild.missingExpectations;
  const undecidedChecks = confirmationBuild.undecidedChecks;
  const unfilledChecks = confirmationBuild.unfilledChecks;
  const pending = pendingExpectations + undecidedChecks + unfilledChecks;
  const candidateCheckCount = points.reduce(
    (total, point) => total + taskPointChecks(point).length,
    0,
  );
  const needsConfirm = points.some(point =>
    Boolean(point.new) ||
    (Array.isArray(point.mocks) && point.mocks.length > 0)
  );
  const launchFixtureIssue = selectedSession?.hasLaunch ? launchFixtureError(launchFixture) : "";
  const localStepIssue = explorationChecks.localStepIssue;
  const draftDisabledReason = !online
    ? "引擎未连接"
    : sessionsLoading
      ? "正在读取探索会话"
      : !explorationSessionId
        ? "先选择探索会话"
        : localStepIssue
          ? localStepIssue
          : launchFixtureIssue
            ? launchFixtureIssue
            : explorationChecks.hasUnfilledCheck
              ? "请为选中的检查项指定预期"
              : undefined;

  async function startTask() {
    if (!taskId || alreadyStarted || starting || pending || !online) return;
    const visit = ++taskVisit.current;
    setStarting(true);
    setError("");
    try {
      await caseApi.taskStart(workspace, taskId, needsConfirm, confirmations);
      if (visit !== taskVisit.current) return;
      onStarted();
      onClose();
    } catch (cause) {
      if (visit !== taskVisit.current) return;
      const message = cause instanceof Error ? cause.message : "启动任务失败";
      try {
        const current = await caseApi.taskGet(workspace, taskId);
        if (visit !== taskVisit.current) return;
        setPlan(current);
        setError(message);
      } catch (readError) {
        if (visit !== taskVisit.current) return;
        setPlan(undefined);
        setError(`${message}。回读任务失败，请重新生成计划。${readError instanceof Error ? readError.message : ""}`);
      }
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
              disabled={!online || !taskId || alreadyStarted || starting || pending > 0}
              disabledReason={!online
                ? "引擎未连接"
                : !taskId
                  ? "计划未返回任务 ID"
                  : pendingExpectations
                    ? `还有 ${pendingExpectations} 项预期结果待确认`
                    : undecidedChecks
                      ? `还有 ${undecidedChecks} 项候选检查待接受或拒绝`
                      : unfilledChecks
                        ? `还有 ${unfilledChecks} 项已接受的检查缺少预期`
                      : undefined}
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
            placeholder="例如，检查提交后是否出现成功提示"
            disabled={starting || loading}
            onChange={event => {
              setInstruction(event.target.value);
              setPlan(undefined);
              setExpectations({});
              setCheckDecisions({});
            }}
          />
        </label>
        {online && sessions.length > 0 && (
          <Field label="参考探索会话（可选）">
            <select
              value={explorationSessionId}
              disabled={loading || starting || sessionsLoading || drafting || importing}
              onChange={event => chooseExplorationSession(event.target.value)}
            >
              <option value="">仅使用当前用例和修改要求</option>
              {sessions.map(session => (
                <option key={session.id} value={session.id}>
                  {session.title} · {session.id.slice(-6)}
                </option>
              ))}
            </select>
          </Field>
        )}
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
            {Array.isArray(plan.warnings) && plan.warnings.length > 0 && (
              <div className="case-task-expectation">
                {plan.warnings.map((warning, index) => (
                  <p key={index} className="case-warning-text">{String(warning)}</p>
                ))}
              </div>
            )}
            {candidateCheckCount > 0 && (
              <p className="case-muted-line">
                计划包含 {candidateCheckCount} 项模型建议的候选检查。候选检查只是建议：逐项接受或拒绝后任务才能启动，仅接受的检查会进入生成的断言。
              </p>
            )}
            <ol className="case-plan-points">
              {points.map((point, index) => {
                const basis = point.basis;
                const id = point.id ?? "";
                const draft = expectations[id];
                const cases = Array.isArray(point.cases) ? point.cases.map(String) : [];
                const checks = taskPointChecks(point);
                const missingBasis = !basis || !basis.type;
                const needsExpectation = taskPointNeedsConfirmation(point);
                return (
                  <li key={String(point.id ?? index)}>
                    <div className="case-plan-point-head">
                      <span>{typeof point.text === "string" ? point.text : `要点 ${index + 1}`}</span>
                      {point.new ? <Badge tone="info">新用例</Badge> : null}
                      {missingBasis ? (
                        <Badge tone="warn">{point.new ? "缺少依据" : "缺少依据 · 不执行"}</Badge>
                      ) : null}
                    </div>
                    <div className="case-plan-meta">
                      <span>{missingBasis ? "依据：缺少" : `依据：${String(basis?.ref ?? basis?.type ?? "已找到")}`}</span>
                      {typeof basis?.commit === "string" && basis.commit.trim() && (
                        <span>提交 <code style={{ overflowWrap: "anywhere" }}>{basis.commit}</code></span>
                      )}
                      {cases.length > 0 && <code>{cases.join(" · ")}</code>}
                    </div>
                    {!missingBasis && typeof basis?.excerpt === "string" && basis.excerpt.trim() && (
                      <details className="case-raw-plan">
                        <summary>依据原文摘录</summary>
                        <pre>{basis.excerpt}</pre>
                      </details>
                    )}
                    {missingBasis && (
                      <small className="case-muted-line">
                        {point.new
                          ? "该要点没有断言依据，确认预期结果后才执行。"
                          : "该要点没有断言依据，不会执行。"}
                      </small>
                    )}
                    {!missingBasis && point.new && basis?.type === "user" && (
                      <small className="case-muted-line">
                        依据是你的输入原文；新用例运行前仍需你核对并确认预期结果。
                      </small>
                    )}
                    {needsExpectation && (basis?.type === "knowledge" || basis?.type === "requirement") && (
                      <small className="case-warning-text">该计划缺少依据原文摘录，请重新确认预期结果。</small>
                    )}
                    {basis?.type === "author" && <small className="case-muted-line">已确认预期：{point.expected}</small>}
                    {needsExpectation && (
                      <TaskExpectation
                        disabled={starting || alreadyStarted}
                        value={draft?.value ?? point.expected ?? ""}
                        confirmed={draft?.confirmed ?? false}
                        onChange={(value, confirmed) => setExpectations(previous => ({
                          ...previous, [id]: { value, confirmed },
                        }))}
                      />
                    )}
                    {checks.length > 0 && (
                      <TaskPlanChecksReview
                        checks={checks}
                        decisions={checkDecisions}
                        disabled={starting || alreadyStarted}
                        onDecision={(checkId, accepted) => setCheckDecisions(previous => ({
                          ...previous,
                          [checkId]: { ...previous[checkId], accepted },
                        }))}
                        onEditExpected={(checkId, expected) => setCheckDecisions(previous => ({
                          ...previous,
                          [checkId]: { ...previous[checkId], expected },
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
              disabled={!online || loading || starting || sessionsLoading || drafting || importing}
              disabledReason={!online ? "引擎未连接" : undefined}
              onClick={() => void loadExplorationSessions()}
            >{sessionsLoading ? "读取中…" : "刷新会话"}</Button>
          </div>
          <p className="case-muted-line">
            选择参考会话后，可从操作轨迹生成独立用例。
          </p>
          {sessionsError && <p className="case-error-text" role="alert">{sessionsError}</p>}
          {!online && <p className="case-muted-line">引擎未连接，暂不能读取探索会话。</p>}
          {online && sessionsLoading && !sessionsLoaded && <Skeleton lines={3} />}
          {online && sessionsLoaded && !sessions.length && (
            <p className="case-muted-line">当前工作区还没有探索会话。</p>
          )}
          {online && selectedSession && (
            <>
              <ExplorationCheckEditor
                checks={explorationChecks}
                disabled={sessionsLoading || drafting || importing}
              />
              {selectedSession?.hasLaunch && (
                <ExplorationLaunchFixtureField
                  value={launchFixture}
                  disabled={sessionsLoading || drafting || importing}
                  onChange={changeLaunchFixture}
                />
              )}
              <ExplorationProxyOptionalField
                checked={proxyOptional}
                disabled={sessionsLoading || drafting || importing}
                onChange={changeProxyOptional}
              />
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
              <ExplorationDraftPreview draft={draftPreview} />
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
          {importError && <p className="case-error-text" role="alert">{importError}</p>}
        </section>
      </div>
    </Drawer>
  );
}
