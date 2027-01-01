import { useEffect, useId, useRef, useState } from "react";
import {
  Activity,
  ChevronDown,
  CircleCheck,
  CircleMinus,
  CircleX,
  KeyRound,
  LoaderCircle,
  MoreHorizontal,
  Plus,
  RefreshCw,
} from "lucide-react";
import { call, StudioError } from "../bridge";
import { useStudio } from "../StudioContext";
import type {
  MethodParams,
  ModelCapabilityStatus,
  ModelConnection,
  ModelProbeCheck,
  ModelProbeResult,
  ModelSettings as ModelSettingsResult,
} from "../generated/protocol";
import {
  Badge,
  Button,
  Dialog,
  EmptyState,
  Field,
  Input,
  Menu,
  Select,
  toast,
  type BadgeTone,
} from "../ui";

const REASONING = ["none", "minimal", "low", "medium", "high", "xhigh", "max"];
const PROVIDERS = [
  { value: "openai", label: "openai" },
  { value: "anthropic", label: "anthropic" },
];
type ModelCapability = "generate" | "decide" | "vision";
type ModelBindingField = "bindGenerate" | "bindDecide" | "bindVision";

const CAPABILITY_ORDER: ModelCapability[] = ["generate", "decide", "vision"];
const PROBE_STATUS: Record<
  ModelCapabilityStatus,
  { label: string; tone: BadgeTone; icon: typeof CircleCheck }
> = {
  verified: { label: "已验证", tone: "ok", icon: CircleCheck },
  unverified: { label: "未验证", tone: "warn", icon: CircleX },
  unavailable: { label: "不可用", tone: "muted", icon: CircleMinus },
};
const PROBE_CAPABILITY_LABELS: Record<ModelProbeCheck["capability"], string> = {
  structured_json: "结构化 JSON",
  image_input: "图片输入",
  image_text: "图中文字",
  region_grounding: "区域定位",
};
type ProbeState =
  | { status: "running" }
  | { status: "error"; message: string; code: string }
  | { status: "done"; result: ModelProbeResult };

function ProbeStatusBadge({ status }: { status: ModelCapabilityStatus }) {
  const { label, tone, icon: Icon } = PROBE_STATUS[status];
  return (
    <Badge tone={tone} className="model-probe-status">
      <Icon size={13} strokeWidth={1.9} aria-hidden="true" />
      <span>{label}</span>
      <code>{status}</code>
    </Badge>
  );
}

function probeRoleMessage(status: ModelCapabilityStatus) {
  if (status === "verified") return "该用途的样例检查全部通过。";
  if (status === "unavailable") return "当前连接不提供该用途，请查看下方检查明细。";
  return "该用途的能力未获验证，请查看下方原因与明细。";
}

function probeCheckMessage(check: ModelProbeCheck) {
  if (check.message) return check.message;
  if (check.status === "verified") return "该项样例检查通过。";
  if (check.status === "unavailable") return "当前协议不提供该项能力。";
  return "该项样例检查未获验证。";
}

function formatDuration(milliseconds: number) {
  if (milliseconds < 1000) return `${milliseconds} ms`;
  return `${(milliseconds / 1000).toFixed(milliseconds < 10000 ? 2 : 1)} s`;
}

function probeAnnouncement(state: ProbeState | undefined, connectionName: string) {
  if (!state) return "";
  if (state.status === "running") return `正在验证 ${connectionName} 的能力，请稍候。`;
  if (state.status !== "done") return "";
  const summary = CAPABILITY_ORDER.map(role =>
    `${CAPABILITIES[role].label}${PROBE_STATUS[state.result[role].status].label}`,
  ).join("，");
  return `${state.result.model || connectionName} 能力验证完成：${summary}。`;
}

function restoreProbeFocus(trigger: HTMLButtonElement | undefined, restore: boolean) {
  if (!restore || !trigger) return;
  window.requestAnimationFrame(() => {
    const active = document.activeElement;
    const focusWasNotMoved = !active || active === document.body || active === document.documentElement;
    if (trigger.isConnected && focusWasNotMoved) trigger.focus({ preventScroll: true });
  });
}

function ProbeResultView({ result }: { result: ModelProbeResult }) {
  const headingId = useId();
  return (
    <div className="model-probe-result" aria-labelledby={headingId}>
      <div className="model-probe-heading">
        <div className="model-probe-heading-title">
          <Activity size={15} strokeWidth={1.9} aria-hidden="true" />
          <strong id={headingId}>能力验证结果</strong>
        </div>
        <span className="model-probe-caption">公开合成样例 · 已保存连接实测</span>
      </div>
      <div className="model-probe-roles">
        {CAPABILITY_ORDER.map(role => {
          const summary = result[role];
          const label = CAPABILITIES[role].label;
          return (
            <div
              key={role}
              className={`model-probe-role is-${summary.status}`}
            >
              <div className="model-probe-role-head">
                <span className="model-probe-role-label">{label}</span>
                <ProbeStatusBadge status={summary.status} />
              </div>
              <p>{summary.message || probeRoleMessage(summary.status)}</p>
            </div>
          );
        })}
      </div>
      <div className="model-probe-checks">
        <div className="model-probe-checks-head">
          <strong>检查明细</strong>
          <span>{result.checks.length} 项 · {result.provider} / {result.protocol}</span>
        </div>
        {result.checks.length === 0 ? (
          <p className="model-probe-empty">本次结果没有返回细项检查。</p>
        ) : (
          <ul className="model-probe-check-list">
            {result.checks.map((check, index) => {
              const metrics: Array<[string, string]> = [];
              if (check.durationMs > 0) metrics.push(["耗时", formatDuration(check.durationMs)]);
              if (check.httpStatus !== undefined && check.httpStatus > 0) {
                metrics.push(["HTTP", String(check.httpStatus)]);
              }
              if (check.inputTokens !== undefined) {
                metrics.push(["输入", `${check.inputTokens.toLocaleString("zh-CN")} tokens`]);
              }
              if (check.outputTokens !== undefined) {
                metrics.push(["输出", `${check.outputTokens.toLocaleString("zh-CN")} tokens`]);
              }
              return (
                <li
                  key={`${check.role}:${check.capability}:${index}`}
                  className={`model-probe-check is-${check.status}`}
                >
                  <div className="model-probe-check-head">
                    <div className="model-probe-check-name">
                      <span>{CAPABILITIES[check.role].label}</span>
                      <strong>{PROBE_CAPABILITY_LABELS[check.capability]}</strong>
                      <code>{check.capability}</code>
                    </div>
                    <ProbeStatusBadge status={check.status} />
                  </div>
                  <p className="model-probe-check-message">{probeCheckMessage(check)}</p>
                  {(check.errorCode || metrics.length > 0) && (
                    <div className="model-probe-check-meta">
                      {check.errorCode && <code className="model-probe-error-code">{check.errorCode}</code>}
                      {metrics.length > 0 && (
                        <dl>
                          {metrics.map(([label, value]) => (
                            <div key={label}>
                              <dt>{label}</dt>
                              <dd>{value}</dd>
                            </div>
                          ))}
                        </dl>
                      )}
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </div>
      <p className="model-probe-footnote">
        以上是本次合成样例的实测结果，仅对应验证时的已保存连接配置。保存修改后需重新验证。
      </p>
    </div>
  );
}

const CAPABILITIES: Record<
  ModelCapability,
  {
    field: ModelBindingField;
    label: string;
    badge: string;
    tone: "ok" | "info" | "muted";
    description: string;
    toast: string;
    followToast?: string;
  }
> = {
  generate: {
    field: "bindGenerate",
    label: "主模型",
    badge: "主模型",
    tone: "ok",
    description: "负责对话、任务规划、编写与总结。",
    toast: "已设为主模型",
  },
  decide: {
    field: "bindDecide",
    label: "决策模型",
    badge: "决策模型",
    tone: "info",
    description: "根据当前页面决定下一步行动。",
    toast: "已设为决策模型",
    followToast: "决策模型已跟随主模型",
  },
  vision: {
    field: "bindVision",
    label: "视觉模型",
    badge: "视觉模型",
    tone: "muted",
    description: "负责页面观察与显式视觉检查，需选择支持图像输入的模型。",
    toast: "已设为视觉模型",
    followToast: "视觉模型已跟随主模型",
  },
};

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function codeOf(reason: unknown) {
  return reason instanceof StudioError ? reason.code : "";
}

function modelName(connection: ModelConnection) {
  return connection.model || connection.connectionId;
}

interface Draft {
  original?: ModelConnection;
  revision: number;
  provider: string;
  baseUrl: string;
  model: string;
  reasoning: string;
  apiKey: string;
  apiKeyEnv: string;
}

function draftOf(connection?: ModelConnection, revision = 0): Draft {
  return {
    original: connection,
    revision,
    provider: connection?.provider ?? "openai",
    baseUrl: connection?.endpoint ?? "",
    model: connection?.model ?? "",
    reasoning: connection?.reasoningEffort ?? "",
    apiKey: "",
    apiKeyEnv: connection?.apiKeyEnv ?? "",
  };
}

function sameDraft(left: Draft, right: Draft) {
  return left.provider === right.provider
    && left.baseUrl === right.baseUrl
    && left.model === right.model
    && left.reasoning === right.reasoning
    && left.apiKey === right.apiKey
    && left.apiKeyEnv === right.apiKeyEnv;
}

function destinationChanged(draft: Draft) {
  return draft.original && (
    draft.provider !== draft.original.provider
    || draft.baseUrl.trim() !== draft.original.endpoint
  );
}

function changeDestination(draft: Draft, field: "provider" | "baseUrl", value: string): Draft {
  const next = { ...draft, [field]: value };
  if (draft[field].trim() === value.trim()) return next;
  return { ...next, apiKey: "", apiKeyEnv: "" };
}

function connectionPatch(draft: Draft): MethodParams<"model.set"> {
  const { original, revision } = draft;
  const params: MethodParams<"model.set"> = { expectedRevision: revision };
  if (original) params.connectionId = original.connectionId;
  else params.newConnection = true;
  if (draft.provider !== original?.provider) params.provider = draft.provider;
  if (draft.baseUrl.trim() !== original?.endpoint) params.baseUrl = draft.baseUrl.trim();
  if (draft.model.trim() !== original?.model) params.model = draft.model.trim();
  if (draft.reasoning !== (original?.reasoningEffort ?? "")) params.reasoning = draft.reasoning;
  const env = draft.apiKeyEnv.trim();
  if (draft.apiKey.trim()) {
    params.apiKey = draft.apiKey.trim();
  } else if (env && (destinationChanged(draft) || env !== original?.apiKeyEnv)) {
    params.apiKeyEnv = env;
  }
  return params;
}

export function ModelSettings() {
  const { online, workspace, workspaceInfo, setError, subscribeEngineEvents } = useStudio();
  const [settings, setSettings] = useState<ModelSettingsResult | undefined>(undefined);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState("");
  const [creating, setCreating] = useState(false);
  const [draft, setDraft] = useState<Draft>(draftOf());
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [assignmentsOpen, setAssignmentsOpen] = useState(false);
  const [removing, setRemoving] = useState<{ connection: ModelConnection; revision: number; error?: string }>();
  const [probes, setProbes] = useState<Record<string, ProbeState>>({});
  const onlineRef = useRef(online);
  const workspaceRef = useRef(workspace);
  const settingsRef = useRef<ModelSettingsResult | undefined>(undefined);
  const probesRef = useRef<Record<string, ProbeState>>({});
  const probeGeneration = useRef(0);
  const requestSequence = useRef(0);
  const loadingRef = useRef(false);
  const busyRef = useRef(false);
  const editorRef = useRef({ creating, draft });
  onlineRef.current = online;
  workspaceRef.current = workspace;

  const currentSettings = settings?.workspaceId === workspace ? settings : undefined;
  const connections = currentSettings?.connections ?? [];
  const bindings = currentSettings?.bindings ?? {};
  const selected = draft.original;
  const selectedId = selected?.connectionId;
  const changedDestination = destinationChanged(draft);
  const savedKey = selected?.apiKeySet && !changedDestination;
  const stale = (creating || selected) && currentSettings && draft.revision !== currentSettings.revision;
  busyRef.current = busy !== "";
  editorRef.current = { creating, draft };

  function invalidateProbes() {
    probeGeneration.current++;
    probesRef.current = {};
    setProbes({});
  }

  function applyProbeState(connectionId: string, state: ProbeState) {
    const next = { ...probesRef.current, [connectionId]: state };
    probesRef.current = next;
    setProbes(next);
  }

  function selectConnection(connection: ModelConnection | undefined, revision: number) {
    setCreating(false);
    setDraft(draftOf(connection, revision));
  }

  function startCreate() {
    if (!currentSettings) return;
    setCreating(true);
    setDraft(draftOf(undefined, currentSettings.revision));
  }

  function applyResult(
    result: ModelSettingsResult,
    preferId?: string,
    preserveSelection = true,
    preserveDraft = false,
  ) {
    const editor = editorRef.current;
    const original = editor.draft.original;
    setSettings(result);
    if (preserveSelection && preserveDraft && (
      editor.creating || (original && !sameDraft(editor.draft, draftOf(original)))
    )) return;
    const prefer = preferId ? result.connections.find(item => item.connectionId === preferId) : undefined;
    const current = preserveSelection && original
      ? result.connections.find(item => item.connectionId === original.connectionId)
      : undefined;
    const bound = result.connections.find(item => item.connectionId === result.bindings.generate);
    selectConnection(prefer ?? current ?? bound ?? result.connections[0], result.revision);
  }

  async function read(preserveSelection = true, background = false) {
    const requestedWorkspace = workspace;
    const requestedOnline = online;
    if (
      !requestedOnline
      || !requestedWorkspace
      || !onlineRef.current
      || workspaceRef.current !== requestedWorkspace
    ) return;
    const requestId = ++requestSequence.current;
    const showsLoading = !background || loadingRef.current;
    if (!background) {
      loadingRef.current = true;
      setLoading(true);
      setError("");
    }
    try {
      const result = await call("model.get", requestedWorkspace, {}) as ModelSettingsResult;
      if (
        requestId !== requestSequence.current
        || !onlineRef.current
        || workspaceRef.current !== requestedWorkspace
      ) return;
      if (settingsRef.current && settingsRef.current.revision !== result.revision) {
        invalidateProbes();
      }
      settingsRef.current = result;
      applyResult(result, undefined, preserveSelection, background || !stale);
    } catch (reason) {
      if (
        requestId !== requestSequence.current
        || !onlineRef.current
        || workspaceRef.current !== requestedWorkspace
      ) return;
      setError(messageOf(reason));
    } finally {
      if (
        showsLoading
        && requestId === requestSequence.current
        && onlineRef.current
        && workspaceRef.current === requestedWorkspace
      ) {
        loadingRef.current = false;
        setLoading(false);
      }
    }
  }

  useEffect(() => {
    requestSequence.current++;
    onlineRef.current = online;
    workspaceRef.current = workspace;
    loadingRef.current = false;
    busyRef.current = false;
    settingsRef.current = undefined;
    probeGeneration.current++;
    probesRef.current = {};
    setProbes({});
    editorRef.current = { creating: false, draft: draftOf() };
    setSettings(undefined);
    setLoading(false);
    setBusy("");
    setCreating(false);
    setDraft(draftOf());
    setAdvancedOpen(false);
    setAssignmentsOpen(false);
    setRemoving(undefined);
    setError("");
    if (online && workspace) void read(false);
  }, [online, workspace]);

  useEffect(() => {
    if (!online || !workspace) return;
    const unsubscribe = subscribeEngineEvents(event => {
      if (workspaceRef.current !== workspace) return;
      if (event.kind !== "engine.events.gap" && (event.kind !== "model.settings_changed" || event.workspaceId !== workspace)) return;
      if (busyRef.current) return;
      void read(true, true);
    });
    return unsubscribe;
  }, [online, workspace, subscribeEngineEvents]);

  async function save() {
    if (
      !workspace
      || !onlineRef.current
      || workspaceRef.current !== workspace
      || loadingRef.current
      || busyRef.current
      || Object.values(probesRef.current).some(item => item.status === "running")
    ) return;
    if (!creating && !selected) return;
    const requestedWorkspace = workspace;
    const requestId = ++requestSequence.current;
    const wasCreating = creating;
    const selectedConnectionId = selected?.connectionId;
    const previousConnectionIds = new Set(connections.map(item => item.connectionId));
    busyRef.current = true;
    setBusy("save");
    setError("");
    try {
      const result = await call("model.set", requestedWorkspace, connectionPatch(draft));
      if (
        requestId !== requestSequence.current
        || !onlineRef.current
        || workspaceRef.current !== requestedWorkspace
      ) return;
      invalidateProbes();
      settingsRef.current = result;
      if (wasCreating) {
        const created = result.connections.find(item => !previousConnectionIds.has(item.connectionId));
        applyResult(result, created?.connectionId);
        toast("连接已添加", "ok");
      } else {
        applyResult(result, selectedConnectionId);
        toast("模型设置已保存", "ok");
      }
    } catch (reason) {
      if (
        requestId !== requestSequence.current
        || !onlineRef.current
        || workspaceRef.current !== requestedWorkspace
      ) return;
      setError(messageOf(reason));
    } finally {
      if (
        requestId === requestSequence.current
        && onlineRef.current
        && workspaceRef.current === requestedWorkspace
      ) {
        busyRef.current = false;
        setBusy("");
      }
    }
  }

  async function bind(capability: ModelCapability, connectionId: string) {
    if (
      !workspace
      || !onlineRef.current
      || workspaceRef.current !== workspace
      || loadingRef.current
      || busyRef.current
      || Object.values(probesRef.current).some(item => item.status === "running")
    ) return;
    if (!currentSettings || (capability === "generate" && !connectionId)) return;
    const requestedWorkspace = workspace;
    const requestId = ++requestSequence.current;
    const meta = CAPABILITIES[capability];
    busyRef.current = true;
    setBusy("bind:" + capability + ":" + connectionId);
    setError("");
    try {
      const result = await call("model.set", requestedWorkspace, {
        expectedRevision: currentSettings.revision,
        [meta.field]: connectionId,
      }) as ModelSettingsResult;
      if (
        requestId !== requestSequence.current
        || !onlineRef.current
        || workspaceRef.current !== requestedWorkspace
      ) return;
      settingsRef.current = result;
      setSettings(result);
      // The binding write leaves connection fields intact only for this exact edit base.
      if (result.revision === currentSettings.revision + 1) {
        setDraft(previous => previous.revision === currentSettings.revision
          ? { ...previous, revision: result.revision }
          : previous);
      }
      toast(connectionId ? meta.toast : (meta.followToast ?? meta.toast), "ok");
    } catch (reason) {
      if (
        requestId !== requestSequence.current
        || !onlineRef.current
        || workspaceRef.current !== requestedWorkspace
      ) return;
      setError(codeOf(reason) === "MODEL_CAPABILITY_BINDING_INVALID"
        ? "该连接不支持这个模型用途：" + messageOf(reason)
        : messageOf(reason));
    } finally {
      if (
        requestId === requestSequence.current
        && onlineRef.current
        && workspaceRef.current === requestedWorkspace
      ) {
        busyRef.current = false;
        setBusy("");
      }
    }
  }

  async function removeConnection(connection: ModelConnection, revision: number) {
    if (
      !workspace
      || !onlineRef.current
      || workspaceRef.current !== workspace
      || loadingRef.current
      || busyRef.current
      || Object.values(probesRef.current).some(item => item.status === "running")
    ) return;
    const requestedWorkspace = workspace;
    const requestId = ++requestSequence.current;
    busyRef.current = true;
    setBusy("remove:" + connection.connectionId);
    setRemoving({ connection, revision });
    setError("");
    try {
      const result = await call("model.set", requestedWorkspace, {
        connectionId: connection.connectionId,
        expectedRevision: revision,
        removeConnection: true,
      }) as ModelSettingsResult;
      if (
        requestId !== requestSequence.current
        || !onlineRef.current
        || workspaceRef.current !== requestedWorkspace
      ) return;
      invalidateProbes();
      settingsRef.current = result;
      setRemoving(undefined);
      applyResult(result);
      toast("连接已删除", "ok");
    } catch (reason) {
      if (
        requestId !== requestSequence.current
        || !onlineRef.current
        || workspaceRef.current !== requestedWorkspace
      ) return;
      setRemoving({ connection, revision, error: messageOf(reason) });
    } finally {
      if (
        requestId === requestSequence.current
        && onlineRef.current
        && workspaceRef.current === requestedWorkspace
      ) {
        busyRef.current = false;
        setBusy("");
      }
    }
  }

  async function probe(connection: ModelConnection, trigger?: HTMLButtonElement) {
    const requestedWorkspace = workspace;
    const savedSettings = settingsRef.current;
    if (
      !requestedWorkspace
      || !onlineRef.current
      || workspaceRef.current !== requestedWorkspace
      || !savedSettings
      || savedSettings.workspaceId !== requestedWorkspace
      || !savedSettings.connections.some(item => item.connectionId === connection.connectionId)
      || loadingRef.current
      || busyRef.current
    ) return;
    if (Object.values(probesRef.current).some(item => item.status === "running")) return;
    const restoreFocus = document.activeElement === trigger;
    const requestGeneration = probeGeneration.current;
    setError("");
    applyProbeState(connection.connectionId, { status: "running" });
    try {
      const result = await call("model.probe", requestedWorkspace, {
        connectionId: connection.connectionId,
      }) as ModelProbeResult;
      if (
        requestGeneration !== probeGeneration.current
        || !onlineRef.current
        || workspaceRef.current !== requestedWorkspace
      ) return;
      applyProbeState(connection.connectionId, { status: "done", result });
      restoreProbeFocus(trigger, restoreFocus);
    } catch (reason) {
      if (
        requestGeneration !== probeGeneration.current
        || !onlineRef.current
        || workspaceRef.current !== requestedWorkspace
      ) return;
      applyProbeState(connection.connectionId, {
        status: "error",
        message: messageOf(reason),
        code: codeOf(reason),
      });
      restoreProbeFocus(trigger, restoreFocus);
    }
  }

  const editing = creating || Boolean(selected);
  const anyProbeRunning = Object.values(probes).some(item => item.status === "running");
  const anyBusy = loading || busy !== "" || anyProbeRunning;
  const operationReason = !online
    ? "连接引擎后才能操作模型设置"
    : loading
      ? "正在加载模型设置，请稍候"
      : busy
        ? "请等待当前模型操作完成"
        : anyProbeRunning
          ? "正在验证模型能力，请等待完成"
          : undefined;
  const removeBusy = removing ? busy === "remove:" + removing.connection.connectionId : false;
  const mainConnectionId = bindings.generate || "";
  const effectiveBindings = {
    generate: mainConnectionId,
    decide: bindings.decide || mainConnectionId,
    vision: bindings.vision || mainConnectionId,
  };
  const followsMain: Record<ModelCapability, boolean> = {
    generate: false,
    decide: !bindings.decide,
    vision: !bindings.vision,
  };
  const mainConnection = connections.find(item => item.connectionId === mainConnectionId);
  const followedLabels = CAPABILITY_ORDER
    .filter(capability => followsMain[capability])
    .map(capability => CAPABILITIES[capability].label);
  const assignmentSummary = !mainConnectionId
    ? "尚未设置主模型"
    : followedLabels.length === 2
      ? "决策模型、视觉模型跟随主模型"
      : followedLabels.length === 1
        ? followedLabels[0] + "跟随主模型"
        : "三项均已指定";

  return (
    <section className="settings-section model-settings-section" aria-label="模型">
      <div className="settings-section-head model-settings-head">
        <div>
          <h3>模型 · {workspaceInfo?.name}</h3>
          <p className="settings-note">
            主模型负责对话、任务规划、编写与总结。决策模型根据当前页面决定下一步行动。视觉模型负责页面观察与显式视觉检查，需选择支持图像输入的模型。决策模型和视觉模型均可跟随主模型。点击连接的“验证能力”可按需用公开合成样例实测当前可用性。
          </p>
        </div>
        <div className="settings-actions">
          <Button
            variant="ghost"
            size="sm"
            icon={<RefreshCw size={16} strokeWidth={1.75} />}
            disabled={!online || !workspace || anyBusy}
            disabledReason={!workspace ? "尚未选择工作区" : operationReason}
            onClick={() => void read()}
          >
            {stale ? "放弃草稿并刷新" : "刷新"}
          </Button>
          <Button
            variant="secondary"
            size="sm"
            icon={<Plus size={16} strokeWidth={1.75} />}
            disabled={!online || !workspace || anyBusy}
            disabledReason={!workspace ? "尚未选择工作区" : operationReason}
            onClick={startCreate}
          >
            添加连接
          </Button>
        </div>
      </div>
      {!online ? (
        <p className="settings-offline-note">连接引擎后显示模型设置。</p>
      ) : connections.length === 0 && !creating && !loading ? (
        <EmptyState
          title="还没有模型连接"
          description="添加一个 OpenAI 兼容或 Claude 服务连接后，即可用于主模型、决策模型和视觉模型。"
          action={<Button variant="primary" size="sm" icon={<Plus size={16} strokeWidth={1.75} />} onClick={startCreate}>添加连接</Button>}
        />
      ) : (
        <>
          {connections.length > 0 && (
            <div className="model-purpose-panel">
              <button
                type="button"
                className="model-purpose-toggle"
                aria-expanded={assignmentsOpen}
                onClick={() => setAssignmentsOpen(!assignmentsOpen)}
              >
                <ChevronDown
                  size={14}
                  strokeWidth={1.75}
                  className={assignmentsOpen ? "is-open" : ""}
                  aria-hidden="true"
                />
                <span className="model-purpose-toggle-label">按用途分配</span>
                <span className="model-purpose-summary">{assignmentSummary}</span>
              </button>
              {assignmentsOpen && (
                <div className="model-purpose-list">
                  {CAPABILITY_ORDER.map(capability => {
                    const meta = CAPABILITIES[capability];
                    const explicitId = bindings[capability] || "";
                    const following = followsMain[capability];
                    const explicitSameAsMain =
                      capability !== "generate"
                      && !following
                      && Boolean(mainConnectionId)
                      && explicitId === mainConnectionId;
                    const updating = busy.startsWith("bind:" + capability + ":");
                    return (
                      <div className="model-purpose-row" key={capability}>
                        <div className="model-purpose-copy">
                          <div className="model-purpose-title">
                            <strong>{meta.label}</strong>
                            {following && <Badge tone="muted">跟随主模型</Badge>}
                            {explicitSameAsMain && <Badge tone="muted">已单独指定</Badge>}
                            {updating && <Badge tone="info">更新中</Badge>}
                          </div>
                          <p>{meta.description}</p>
                        </div>
                        <div className="model-purpose-select">
                          <Select
                            aria-label={meta.label + "连接"}
                            value={explicitId}
                            disabled={anyBusy}
                            onChange={event => {
                              const nextId = event.target.value;
                              if (nextId === explicitId) return;
                              if (capability === "generate" && !nextId) return;
                              void bind(capability, nextId);
                            }}
                          >
                            {capability === "generate" && !explicitId && <option value="">未设置</option>}
                            {capability !== "generate" && (
                              <option value="">
                                跟随主模型{mainConnection ? ` · ${modelName(mainConnection)}` : ""}
                              </option>
                            )}
                            {connections.map(connection => (
                              <option key={connection.connectionId} value={connection.connectionId}>
                                {modelName(connection)} · {connection.provider}
                              </option>
                            ))}
                          </Select>
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          )}

          {connections.length > 0 && (
            <div className="model-connection-list">
              {connections.map(connection => {
                const isGenerate = effectiveBindings.generate === connection.connectionId;
                const explicitDecide = Boolean(bindings.decide) && bindings.decide === connection.connectionId;
                const explicitVision = Boolean(bindings.vision) && bindings.vision === connection.connectionId;
                const assignedCapabilities = CAPABILITY_ORDER
                  .filter(capability => effectiveBindings[capability] === connection.connectionId);
                const usedFor = assignedCapabilities
                  .map(capability => CAPABILITIES[capability].label);
                const inUse = usedFor.length > 0;
                const isSelected = !creating && selectedId === connection.connectionId;
                const thisBindBusy = busy === "bind:generate:" + connection.connectionId;
                const probeState = probes[connection.connectionId];
                const probeRunning = probeState?.status === "running";
                const probeDraftDirty = isSelected && !sameDraft(draft, draftOf(connection));
                const probeDisabledReason = !online
                  ? "连接引擎后可验证能力"
                  : loading
                    ? "正在加载模型设置，请稍候"
                    : busy
                      ? "请等待当前模型操作完成"
                      : probeRunning
                        ? "正在验证此连接，完成前不能重复验证"
                        : anyProbeRunning
                          ? "请等待当前能力验证完成"
                          : probeDraftDirty
                            ? "请先保存当前编辑，再验证已保存的连接配置"
                            : undefined;
                return (
                  <div
                    key={connection.connectionId}
                    className={"model-connection-card" + (isSelected ? " is-selected" : "")}
                  >
                    <button
                      type="button"
                      className="model-connection-card-main"
                      aria-label={`编辑连接 ${modelName(connection)}`}
                      aria-current={isSelected ? "true" : undefined}
                      aria-controls={isSelected ? "model-connection-editor" : undefined}
                      onClick={() => currentSettings && selectConnection(connection, currentSettings.revision)}
                    >
                      <span className="model-connection-card-title">
                        <span className="model-connection-model" title={modelName(connection)}>{modelName(connection)}</span>
                        <span className="model-connection-card-badges">
                          {assignedCapabilities.map(capability => (
                            <Badge
                              key={capability}
                              tone={CAPABILITIES[capability].tone}
                              title={followsMain[capability] ? "跟随主模型" : CAPABILITIES[capability].label}
                            >
                              {CAPABILITIES[capability].badge}
                            </Badge>
                          ))}
                          {!inUse && <Badge tone="muted">未分配用途</Badge>}
                        </span>
                      </span>
                      <span className="model-connection-card-meta">
                        <span>{connection.provider}</span>
                        <span className="model-connection-endpoint" title={connection.endpoint}>{connection.endpoint}</span>
                      </span>
                      <span className="model-connection-card-state">
                        {connection.reasoningEffort && <Badge tone="muted">{connection.reasoningEffort}</Badge>}
                        {connection.apiKeySet
                          ? <Badge tone="ok">密钥已配置</Badge>
                          : <Badge tone="warn">密钥未配置</Badge>}
                      </span>
                    </button>
                    <div className="model-connection-card-actions">
                      <Button
                        variant="secondary"
                        size="sm"
                        className={"model-probe-trigger" + (probeRunning ? " is-running" : "")}
                        icon={probeRunning
                          ? <LoaderCircle className="model-probe-spinner" size={15} strokeWidth={1.9} aria-hidden="true" />
                          : <Activity size={15} strokeWidth={1.9} aria-hidden="true" />}
                        disabledReason={probeDisabledReason}
                        aria-label={`${modelName(connection)} ${probeRunning ? "验证中…" : probeState ? "重新验证" : "验证能力"}`}
                        aria-busy={probeRunning || undefined}
                        onClick={event => void probe(connection, event.currentTarget)}
                      >
                        {probeRunning ? "验证中…" : probeState ? "重新验证" : "验证能力"}
                      </Button>
                      {!isGenerate && (
                        <Button
                          variant="ghost"
                          size="sm"
                          disabled={anyBusy}
                          disabledReason={anyBusy ? operationReason : undefined}
                          onClick={() => void bind("generate", connection.connectionId)}
                        >
                          {thisBindBusy ? "..." : "设为主模型"}
                        </Button>
                      )}
                      <Menu
                        ariaLabel={modelName(connection) + " 更多操作"}
                        trigger={<MoreHorizontal size={16} strokeWidth={1.75} />}
                        items={[
                          {
                            label: "设为决策模型",
                            onSelect: () => void bind("decide", connection.connectionId),
                            disabledReason: explicitDecide ? "已是决策模型" : operationReason,
                          },
                          {
                            label: "设为视觉模型",
                            onSelect: () => void bind("vision", connection.connectionId),
                            disabledReason: explicitVision ? "已是视觉模型" : operationReason,
                          },
                          {
                            label: "删除连接",
                            danger: true,
                            onSelect: () => currentSettings && setRemoving({ connection, revision: currentSettings.revision }),
                            disabledReason: inUse
                              ? `仍用于${usedFor.join("、")}，请先调整用途`
                              : operationReason,
                          },
                        ]}
                      />
                    </div>
                    <p
                      className="model-probe-announcement"
                      role="status"
                      aria-live="polite"
                      aria-atomic="true"
                    >
                      {probeAnnouncement(probeState, modelName(connection))}
                    </p>
                    {probeDraftDirty && probeState && (
                      <p className="model-probe-stale-note">
                        当前表单有未保存修改。以下状态仅对应已保存的连接配置，保存后会清除。
                      </p>
                    )}
                    {probeState && (
                      <div className={`model-probe-panel is-${probeState.status}`}>
                        {probeState.status === "running" && (
                          <div className="model-probe-notice is-running">
                            <LoaderCircle className="model-probe-spinner" size={18} strokeWidth={1.9} aria-hidden="true" />
                            <div>
                              <strong>正在验证能力…</strong>
                              <p>正在用公开合成样例依次检查主模型、决策模型与视觉模型，请稍候。</p>
                            </div>
                          </div>
                        )}
                        {probeState.status === "error" && (
                          <div className="model-probe-notice is-error" role="alert">
                            <CircleX size={18} strokeWidth={1.9} aria-hidden="true" />
                            <div>
                              <strong>能力验证请求失败</strong>
                              <p>{probeState.message}</p>
                              {probeState.code && <code className="model-probe-error-code">{probeState.code}</code>}
                            </div>
                          </div>
                        )}
                        {probeState.status === "done" && <ProbeResultView result={probeState.result} />}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}

          {editing && (
            <div id="model-connection-editor" className="settings-form model-connection-editor">
              <div className="model-connection-editor-head">
                <h4>{creating ? "新增连接" : "编辑连接"}</h4>
                {!creating && selected && <code className="model-connection-id">{selected.connectionId}</code>}
              </div>
              {stale && <p className="settings-note" role="alert">模型设置已更新。请核对草稿，刷新后重新编辑。</p>}
              <Field label="Provider" hint="OpenAI 兼容服务填 openai，Claude 填 anthropic。">
                <Select value={draft.provider} disabled={anyBusy} onChange={event => setDraft(changeDestination(draft, "provider", event.target.value))}>
                  {PROVIDERS.map(item => <option key={item.value} value={item.value}>{item.label}</option>)}
                  {!PROVIDERS.some(item => item.value === draft.provider) && draft.provider && (
                    <option value={draft.provider}>{draft.provider}</option>
                  )}
                </Select>
              </Field>
              <Field label="服务地址" hint="例如 https://api.openai.com/v1 或本机网关地址。">
                <Input value={draft.baseUrl} disabled={anyBusy} placeholder="https://..." onChange={event => setDraft(changeDestination(draft, "baseUrl", event.target.value))} />
              </Field>
              <Field label="Model" hint="直接填写模型名，例如 gpt-6.2-sol。">
                <Input value={draft.model} disabled={anyBusy} placeholder="模型名" onChange={event => setDraft({ ...draft, model: event.target.value })} />
              </Field>
              <Field label="API Key" hint={changedDestination
                ? "服务地址或供应方已变更。请重新填写密钥或在高级中指定环境变量，留空将清除原凭据。"
                : savedKey ? "已保存。留空表示不修改。" : "保存在本机 Engine，不会回显。"}>
                <Input type="password" autoComplete="off" value={draft.apiKey} disabled={anyBusy} placeholder={savedKey ? "••••••••" : "sk-..."} onChange={event => setDraft({ ...draft, apiKey: event.target.value, apiKeyEnv: "" })} />
              </Field>
              <Field label="推理强度" hint="服务不支持时留空。">
                <Select value={draft.reasoning} disabled={anyBusy} onChange={event => setDraft({ ...draft, reasoning: event.target.value })}>
                  <option value="">默认</option>
                  {REASONING.map(value => <option key={value} value={value}>{value}</option>)}
                </Select>
              </Field>
              <div className="model-advanced">
                <button
                  type="button"
                  className="model-advanced-toggle"
                  aria-expanded={advancedOpen}
                  onClick={() => setAdvancedOpen(!advancedOpen)}
                >
                  <ChevronDown size={14} strokeWidth={1.75} className={advancedOpen ? "is-open" : ""} aria-hidden="true" />
                  高级
                </button>
                {advancedOpen && (
                  <Field label="API Key 环境变量" hint="从当前工作区的环境变量读取。与上方 API Key 二选一。">
                    <Input value={draft.apiKeyEnv} disabled={anyBusy} placeholder="例如 OPENAI_API_KEY" autoComplete="off" onChange={event => setDraft({ ...draft, apiKeyEnv: event.target.value, apiKey: "" })} />
                  </Field>
                )}
              </div>
              <div className="settings-actions">
                <Button variant="primary" disabled={anyBusy || !draft.model.trim() || !draft.baseUrl.trim()} onClick={() => void save()}>
                  {busy === "save" ? "..." : creating ? "添加" : "保存"}
                </Button>
                {creating && connections.length > 0 && (
                  <Button variant="secondary" disabled={anyBusy} onClick={() => {
                    const fallback = connections.find(item => item.connectionId === bindings.generate) ?? connections[0];
                    if (currentSettings) selectConnection(fallback, currentSettings.revision);
                  }}>
                    取消
                  </Button>
                )}
                {!creating && selected && !changedDestination && !selected.apiKeySet && (
                  <span className="settings-note model-key-note">
                    <KeyRound size={13} strokeWidth={1.75} aria-hidden="true" />
                    这个连接还没配密钥，保存前在上方填入。
                  </span>
                )}
              </div>
            </div>
          )}
        </>
      )}

      <Dialog
        open={Boolean(removing)}
        onClose={() => { if (!removeBusy) setRemoving(undefined); }}
        title="删除连接"
        closeDisabledReason={removeBusy ? "正在删除连接" : undefined}
        footer={
          <>
            <Button variant="secondary" disabled={removeBusy} onClick={() => setRemoving(undefined)}>取消</Button>
            <Button
              variant="danger"
              disabled={removeBusy}
              onClick={() => removing && void removeConnection(removing.connection, removing.revision)}
            >
              {removeBusy ? "..." : "删除"}
            </Button>
          </>
        }
      >
        <p>删除连接“{removing?.connection.model || removing?.connection.connectionId}”？已保存的用例和运行记录不受影响。</p>
        {removing?.error && <p className="ui-field-error" role="alert">{removing.error}</p>}
      </Dialog>
    </section>
  );
}
