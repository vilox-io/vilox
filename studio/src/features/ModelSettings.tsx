import { useEffect, useRef, useState } from "react";
import { ChevronDown, KeyRound, MoreHorizontal, Plus, RefreshCw } from "lucide-react";
import { call, StudioError } from "../bridge";
import { useStudio } from "../StudioContext";
import type {
  ModelConnection,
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
} from "../ui";

const REASONING = ["none", "minimal", "low", "medium", "high", "xhigh", "max"];
const PROVIDERS = [
  { value: "openai", label: "openai" },
  { value: "anthropic", label: "anthropic" },
];
type ModelCapability = "generate" | "decide" | "vision";
type ModelBindingField = "bindGenerate" | "bindDecide" | "bindVision";

const CAPABILITY_ORDER: ModelCapability[] = ["generate", "decide", "vision"];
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
  provider: string;
  baseUrl: string;
  model: string;
  reasoning: string;
  apiKey: string;
  apiKeyEnv: string;
}

function draftOf(connection?: ModelConnection): Draft {
  return {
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

export function ModelSettings() {
  const { online, workspace, workspaceInfo, setError, subscribeEngineEvents } = useStudio();
  const [settings, setSettings] = useState<ModelSettingsResult | undefined>(undefined);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState("");
  const [selectedId, setSelectedId] = useState("");
  const [creating, setCreating] = useState(false);
  const [draft, setDraft] = useState<Draft>(draftOf());
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [assignmentsOpen, setAssignmentsOpen] = useState(false);
  const [removing, setRemoving] = useState<ModelConnection | undefined>(undefined);
  const onlineRef = useRef(online);
  const workspaceRef = useRef(workspace);
  const requestSequence = useRef(0);
  const loadingRef = useRef(false);
  const busyRef = useRef(false);
  const editorRef = useRef({
    creating: false,
    selectedId: "",
    draft: draftOf(),
    connections: [] as ModelConnection[],
  });
  onlineRef.current = online;
  workspaceRef.current = workspace;

  const connections = settings?.connections ?? [];
  const bindings = settings?.bindings ?? {};
  const selected = creating ? undefined : connections.find(item => item.connectionId === selectedId);
  busyRef.current = busy !== "";
  editorRef.current = { creating, selectedId, draft, connections };

  function selectConnection(connection: ModelConnection) {
    setCreating(false);
    setSelectedId(connection.connectionId);
    setDraft(draftOf(connection));
  }

  function startCreate() {
    setCreating(true);
    setSelectedId("");
    setDraft(draftOf());
  }

  function applyResult(
    result: ModelSettingsResult,
    preferId?: string,
    preserveSelection = true,
    preserveDraft = false,
  ) {
    const editor = editorRef.current;
    const editorConnection = editor.selectedId
      ? editor.connections.find(item => item.connectionId === editor.selectedId)
      : undefined;
    const keepDraft = preserveSelection
      && preserveDraft
      && (
        editor.creating
        || (Boolean(editorConnection) && !sameDraft(editor.draft, draftOf(editorConnection)))
      );
    setSettings(result);
    if (keepDraft) return;
    const prefer = preferId ? result.connections.find(item => item.connectionId === preferId) : undefined;
    const current = preserveSelection && editor.selectedId
      ? result.connections.find(item => item.connectionId === editor.selectedId)
      : undefined;
    const bound = result.connections.find(item => item.connectionId === result.bindings.generate);
    const next = prefer ?? current ?? bound ?? result.connections[0];
    if (next) {
      setCreating(false);
      setSelectedId(next.connectionId);
      setDraft(draftOf(next));
    } else {
      setCreating(false);
      setSelectedId("");
      setDraft(draftOf());
    }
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
      applyResult(result, undefined, preserveSelection, true);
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
    editorRef.current = { creating: false, selectedId: "", draft: draftOf(), connections: [] };
    setSettings(undefined);
    setLoading(false);
    setBusy("");
    setSelectedId("");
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
      if (event.kind !== "model.settings_changed") return;
      if (event.workspaceId !== workspace || workspaceRef.current !== workspace) return;
      if (busyRef.current) return;
      void read(true, true);
    });
    return unsubscribe;
  }, [online, workspace, subscribeEngineEvents]);

  async function save() {
    if (!workspace) return;
    if (!creating && !selected) return;
    const requestedWorkspace = workspace;
    const requestId = ++requestSequence.current;
    const wasCreating = creating;
    const selectedConnectionId = selected?.connectionId;
    const previousConnectionIds = new Set(connections.map(item => item.connectionId));
    setBusy("save");
    setError("");
    try {
      const params: Record<string, unknown> = {
        provider: draft.provider.trim(),
        baseUrl: draft.baseUrl.trim(),
        model: draft.model.trim(),
        reasoning: draft.reasoning,
      };
      if (creating) {
        params.newConnection = true;
      } else if (selected) {
        params.connectionId = selected.connectionId;
      }
      if (draft.apiKey.trim()) {
        params.apiKey = draft.apiKey.trim();
      } else if (draft.apiKeyEnv.trim()) {
        params.apiKeyEnv = draft.apiKeyEnv.trim();
      }
      const result = await call("model.set", requestedWorkspace, params) as ModelSettingsResult;
      if (
        requestId !== requestSequence.current
        || !onlineRef.current
        || workspaceRef.current !== requestedWorkspace
      ) return;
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
      if (onlineRef.current && workspaceRef.current === requestedWorkspace) setBusy("");
    }
  }

  async function bind(capability: ModelCapability, connectionId: string) {
    if (!workspace) return;
    if (capability === "generate" && !connectionId) return;
    const requestedWorkspace = workspace;
    const requestId = ++requestSequence.current;
    const meta = CAPABILITIES[capability];
    setBusy("bind:" + capability + ":" + connectionId);
    setError("");
    try {
      const result = await call("model.set", requestedWorkspace, {
        [meta.field]: connectionId,
      }) as ModelSettingsResult;
      if (
        requestId !== requestSequence.current
        || !onlineRef.current
        || workspaceRef.current !== requestedWorkspace
      ) return;
      setSettings(result);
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
      if (onlineRef.current && workspaceRef.current === requestedWorkspace) setBusy("");
    }
  }

  async function removeConnection(connection: ModelConnection) {
    if (!workspace) return;
    const requestedWorkspace = workspace;
    const requestId = ++requestSequence.current;
    setBusy("remove:" + connection.connectionId);
    setError("");
    try {
      const result = await call("model.set", requestedWorkspace, {
        connectionId: connection.connectionId,
        removeConnection: true,
      }) as ModelSettingsResult;
      if (
        requestId !== requestSequence.current
        || !onlineRef.current
        || workspaceRef.current !== requestedWorkspace
      ) return;
      setRemoving(undefined);
      applyResult(result);
      toast("连接已删除", "ok");
    } catch (reason) {
      if (
        requestId !== requestSequence.current
        || !onlineRef.current
        || workspaceRef.current !== requestedWorkspace
      ) return;
      setError(messageOf(reason));
    } finally {
      if (onlineRef.current && workspaceRef.current === requestedWorkspace) setBusy("");
    }
  }

  const editing = creating || Boolean(selected);
  const anyBusy = loading || busy !== "";
  const removeBusy = removing ? busy === "remove:" + removing.connectionId : false;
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
            主模型负责对话、任务规划、编写与总结。决策模型根据当前页面决定下一步行动。视觉模型负责页面观察与显式视觉检查，需选择支持图像输入的模型。决策模型和视觉模型均可跟随主模型。
          </p>
        </div>
        <div className="settings-actions">
          <Button variant="ghost" size="sm" icon={<RefreshCw size={16} strokeWidth={1.75} />} disabled={!online || !workspace || anyBusy} onClick={() => void read()}>
            刷新
          </Button>
          <Button variant="secondary" size="sm" icon={<Plus size={16} strokeWidth={1.75} />} disabled={!online || !workspace || anyBusy} onClick={startCreate}>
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
                return (
                  <div
                    key={connection.connectionId}
                    className={"model-connection-card" + (isSelected ? " is-selected" : "")}
                    role="button"
                    tabIndex={0}
                    onClick={() => selectConnection(connection)}
                    onKeyDown={event => {
                      if (event.key === "Enter" || event.key === " ") {
                        event.preventDefault();
                        selectConnection(connection);
                      }
                    }}
                  >
                    <div className="model-connection-card-main">
                      <div className="model-connection-card-title">
                        <span className="model-connection-model" title={modelName(connection)}>{modelName(connection)}</span>
                        <div className="model-connection-card-badges">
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
                        </div>
                      </div>
                      <div className="model-connection-card-meta">
                        <span>{connection.provider}</span>
                        <span className="model-connection-endpoint" title={connection.endpoint}>{connection.endpoint}</span>
                      </div>
                      <div className="model-connection-card-state">
                        {connection.reasoningEffort && <Badge tone="muted">{connection.reasoningEffort}</Badge>}
                        {connection.apiKeySet
                          ? <Badge tone="ok">密钥已配置</Badge>
                          : <Badge tone="warn">密钥未配置</Badge>}
                      </div>
                    </div>
                    <div className="model-connection-card-actions" onClick={event => event.stopPropagation()}>
                      {!isGenerate && (
                        <Button
                          variant="ghost"
                          size="sm"
                          disabled={anyBusy}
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
                            disabledReason: explicitDecide ? "已是决策模型" : anyBusy ? "正在更新" : undefined,
                          },
                          {
                            label: "设为视觉模型",
                            onSelect: () => void bind("vision", connection.connectionId),
                            disabledReason: explicitVision ? "已是视觉模型" : anyBusy ? "正在更新" : undefined,
                          },
                          {
                            label: "删除连接",
                            danger: true,
                            onSelect: () => setRemoving(connection),
                            disabledReason: inUse
                              ? `仍用于${usedFor.join("、")}，请先调整用途`
                              : anyBusy ? "正在更新" : undefined,
                          },
                        ]}
                      />
                    </div>
                  </div>
                );
              })}
            </div>
          )}

          {editing && (
            <div className="settings-form model-connection-editor">
              <div className="model-connection-editor-head">
                <h4>{creating ? "新增连接" : "编辑连接"}</h4>
                {!creating && selected && <code className="model-connection-id">{selected.connectionId}</code>}
              </div>
              <Field label="Provider" hint="OpenAI 兼容服务填 openai，Claude 填 anthropic。">
                <Select value={draft.provider} disabled={anyBusy} onChange={event => setDraft({ ...draft, provider: event.target.value })}>
                  {PROVIDERS.map(item => <option key={item.value} value={item.value}>{item.label}</option>)}
                  {!PROVIDERS.some(item => item.value === draft.provider) && draft.provider && (
                    <option value={draft.provider}>{draft.provider}</option>
                  )}
                </Select>
              </Field>
              <Field label="服务地址" hint="例如 https://api.openai.com/v1 或本机网关地址。">
                <Input value={draft.baseUrl} disabled={anyBusy} placeholder="https://..." onChange={event => setDraft({ ...draft, baseUrl: event.target.value })} />
              </Field>
              <Field label="Model" hint="直接填写模型名，例如 gpt-6.2-sol。">
                <Input value={draft.model} disabled={anyBusy} placeholder="模型名" onChange={event => setDraft({ ...draft, model: event.target.value })} />
              </Field>
              <Field label="API Key" hint={selected?.apiKeySet ? "已保存。留空表示不修改。" : "保存在本机 Engine，不会回显。"}>
                <Input type="password" autoComplete="off" value={draft.apiKey} disabled={anyBusy} placeholder={selected?.apiKeySet ? "••••••••" : "sk-..."} onChange={event => setDraft({ ...draft, apiKey: event.target.value })} />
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
                    <Input value={draft.apiKeyEnv} disabled={anyBusy} placeholder="例如 OPENAI_API_KEY" autoComplete="off" onChange={event => setDraft({ ...draft, apiKeyEnv: event.target.value })} />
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
                    setCreating(false);
                    if (fallback) {
                      setSelectedId(fallback.connectionId);
                      setDraft(draftOf(fallback));
                    }
                  }}>
                    取消
                  </Button>
                )}
                {!creating && selected && !selected.apiKeySet && (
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
        footer={
          <>
            <Button variant="secondary" disabled={removeBusy} onClick={() => setRemoving(undefined)}>取消</Button>
            <Button
              variant="danger"
              disabled={removeBusy}
              onClick={() => removing && void removeConnection(removing)}
            >
              {removeBusy ? "..." : "删除"}
            </Button>
          </>
        }
      >
        <p>删除连接“{removing?.model || removing?.connectionId}”？已保存的用例和运行记录不受影响。</p>
      </Dialog>
    </section>
  );
}
