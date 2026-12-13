import { useEffect, useState } from "react";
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

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function codeOf(reason: unknown) {
  return reason instanceof StudioError ? reason.code : "";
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

export function ModelSettings() {
  const { online, workspace, setError } = useStudio();
  const [settings, setSettings] = useState<ModelSettingsResult | undefined>(undefined);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState("");
  const [selectedId, setSelectedId] = useState("");
  const [creating, setCreating] = useState(false);
  const [draft, setDraft] = useState<Draft>(draftOf());
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [removing, setRemoving] = useState<ModelConnection | undefined>(undefined);

  const connections = settings?.connections ?? [];
  const bindings = settings?.bindings ?? {};
  const selected = creating ? undefined : connections.find(item => item.connectionId === selectedId);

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

  function applyResult(result: ModelSettingsResult, preferId?: string) {
    setSettings(result);
    const prefer = preferId ? result.connections.find(item => item.connectionId === preferId) : undefined;
    const current = selectedId ? result.connections.find(item => item.connectionId === selectedId) : undefined;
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

  async function read() {
    if (!online || !workspace) return;
    setLoading(true);
    setError("");
    try {
      applyResult(await call("model.get", workspace, {}) as ModelSettingsResult);
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    setSettings(undefined);
    setSelectedId("");
    setCreating(false);
    setDraft(draftOf());
    if (online && workspace) void read();
  }, [online, workspace]);

  async function save() {
    if (!workspace) return;
    if (!creating && !selected) return;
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
      const result = await call("model.set", workspace, params) as ModelSettingsResult;
      if (creating) {
        const previous = new Set(connections.map(item => item.connectionId));
        const created = result.connections.find(item => !previous.has(item.connectionId));
        applyResult(result, created?.connectionId);
        toast("连接已添加", "ok");
      } else {
        applyResult(result, selected?.connectionId);
        toast("模型设置已保存", "ok");
      }
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setBusy("");
    }
  }

  async function bind(capability: "bindGenerate" | "bindVision", connection: ModelConnection) {
    if (!workspace) return;
    setBusy(capability + ":" + connection.connectionId);
    setError("");
    try {
      const result = await call("model.set", workspace, { [capability]: connection.connectionId }) as ModelSettingsResult;
      setSettings(result);
      toast(capability === "bindGenerate" ? "已设为生成模型" : "已设为视觉模型", "ok");
    } catch (reason) {
      setError(codeOf(reason) === "MODEL_CAPABILITY_BINDING_INVALID"
        ? "该连接不支持这个能力：" + messageOf(reason)
        : messageOf(reason));
    } finally {
      setBusy("");
    }
  }

  async function removeConnection(connection: ModelConnection) {
    if (!workspace) return;
    setBusy("remove:" + connection.connectionId);
    setError("");
    try {
      const result = await call("model.set", workspace, {
        connectionId: connection.connectionId,
        removeConnection: true,
      }) as ModelSettingsResult;
      setRemoving(undefined);
      applyResult(result);
      toast("连接已删除", "ok");
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setBusy("");
    }
  }

  const editing = creating || Boolean(selected);
  const anyBusy = loading || busy !== "";
  const removeBusy = removing ? busy === "remove:" + removing.connectionId : false;

  return (
    <section className="settings-section" aria-label="模型">
      <div className="settings-section-head">
        <div>
          <h3>模型</h3>
          <p className="settings-note">生成模型用于编写用例和首页会话。运行用例时，视觉断言会调用视觉模型。</p>
        </div>
        <div className="settings-actions">
          <Button variant="ghost" size="sm" icon={<RefreshCw size={16} strokeWidth={1.75} />} disabled={!online || loading} onClick={() => void read()}>
            刷新
          </Button>
          <Button variant="secondary" size="sm" icon={<Plus size={16} strokeWidth={1.75} />} disabled={!online || !workspace} onClick={startCreate}>
            添加连接
          </Button>
        </div>
      </div>
      {!online ? (
        <p className="settings-offline-note">连接引擎后显示模型设置。</p>
      ) : connections.length === 0 && !creating && !loading ? (
        <EmptyState
          title="还没有模型连接"
          description="添加一个 OpenAI 兼容或 Claude 服务连接后，Vilox 才能用它写用例、做视觉断言和驱动首页会话。"
          action={<Button variant="primary" size="sm" icon={<Plus size={16} strokeWidth={1.75} />} onClick={startCreate}>添加连接</Button>}
        />
      ) : (
        <>
          {connections.length > 0 && (
            <div className="model-connection-list">
              {connections.map(connection => {
                const isGenerate = bindings.generate === connection.connectionId;
                const isVision = bindings.vision === connection.connectionId;
                const isSelected = !creating && selectedId === connection.connectionId;
                const thisBindBusy = busy.endsWith(":" + connection.connectionId) && busy.startsWith("bind");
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
                        <span className="model-connection-model">{connection.model || connection.connectionId}</span>
                        {isGenerate && <Badge tone="ok">生成中</Badge>}
                        {isVision && <Badge tone="info">视觉</Badge>}
                      </div>
                      <div className="model-connection-card-meta">
                        <span>{connection.provider}</span>
                        <span className="model-connection-endpoint">{connection.endpoint}</span>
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
                          onClick={() => void bind("bindGenerate", connection)}
                        >
                          {thisBindBusy ? "..." : "设为生成模型"}
                        </Button>
                      )}
                      <Menu
                        ariaLabel={(connection.model || connection.connectionId) + " 更多操作"}
                        trigger={<MoreHorizontal size={16} strokeWidth={1.75} />}
                        items={[
                          {
                            label: "设为视觉模型",
                            onSelect: () => void bind("bindVision", connection),
                            disabledReason: isVision ? "已是视觉模型" : anyBusy ? "正在更新" : undefined,
                          },
                          {
                            label: "删除连接",
                            danger: true,
                            onSelect: () => setRemoving(connection),
                            disabledReason: isGenerate || isVision
                              ? "绑定中的连接不能删除"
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
                  <Field label="API Key 环境变量" hint="改从 Engine 进程可见的环境变量读取密钥；与上方 API Key 二选一，同时填写时密钥优先。">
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
