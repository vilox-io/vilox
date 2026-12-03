import { useEffect, useMemo, useRef, useState } from "react";
import { Plus, RefreshCw, Sparkles, Trash2, X } from "lucide-react";
import { call, StudioError } from "../bridge";
import { TaskErrorActions } from "./TaskErrorActions";
import type {
  ModelBindings,
  ModelConnection,
  ModelSettings as Settings,
} from "../generated/protocol";
import type { Perform } from "../types";
import {
  Badge,
  Banner,
  Button,
  EmptyState,
  Field,
  Skeleton,
  toast,
} from "../ui";

export const MODEL_CAPABILITIES = [
  "generate",
  "decide",
  "vision",
  "readText",
] as const;
type Capability = (typeof MODEL_CAPABILITIES)[number];
type Context = { workspace: string; online: boolean };
type Invoke = typeof call;
export type SettingsUpdate = {
  expectedRevision: number;
  connections: ModelConnection[];
  bindings: ModelBindings;
};
export type ModelSettingsView = Context & {
  loading: boolean;
  saving: boolean;
  revision: number;
  result?: Settings;
  error: string;
  errorCode?: string;
};
const protocols = [
  "openai-responses",
  "chat-completions",
  "anthropic-messages",
  "openai-decisions",
  "typesafe-systemone",
  "rapidocr-api",
] as const;
const reasoningEfforts = [
  "none",
  "minimal",
  "low",
  "medium",
  "high",
  "xhigh",
  "max",
] as const;
function reasoningOptions(protocol: string): readonly string[] {
  return protocol === "openai-responses" || protocol === "chat-completions"
    ? reasoningEfforts
    : protocol === "anthropic-messages"
      ? reasoningEfforts.slice(2)
      : [];
}
const capabilityLabels: Record<Capability, string> = {
  generate: "生成：需求、Mock、用例",
  decide: "决策：候选选择与条件问题",
  vision: "视觉：截图定位与判断",
  readText: "文字提取：OCR或视觉模型",
};
const capabilityHints: Record<Capability, string> = {
  generate: "用于生成需求、Mock 和用例。",
  decide: "用于候选选择与条件问题。",
  vision: "用于截图定位与判断。",
  readText: "用于 OCR 或视觉文字提取。",
};

function connectionHeaders(
  entries: [string, string][],
): Record<string, string> {
  const headers: Record<string, string> = Object.create(null);
  const names = new Set<string>();
  for (const [name, value] of entries) {
    if (
      !/^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/.test(name) ||
      /[\u0000-\u0008\u000a-\u001f\u007f]/.test(value)
    )
      throw new Error("自定义请求头的名称或值无效。");
    const lower = name.toLowerCase();
    if (names.has(lower))
      throw new Error("自定义请求头名称不能重复（不区分大小写）。");
    if (
      [
        "authorization",
        "content-type",
        "host",
        "content-length",
        "connection",
        "transfer-encoding",
        "trailer",
        "te",
        "upgrade",
        "proxy-connection",
        "keep-alive",
      ].includes(lower)
    )
      throw new Error(
        "此请求头由连接认证或 HTTP 请求管理，请使用 API Key 配置认证。",
      );
    names.add(lower);
    headers[name] = value;
  }
  return headers;
}

export function supportsCapability(protocol: string, capability: Capability) {
  return protocol === "openai-responses"
    ? true
    : protocol === "chat-completions" || protocol === "anthropic-messages"
      ? capability === "generate" ||
        capability === "vision" ||
        capability === "readText"
      : protocol === "rapidocr-api"
        ? capability === "readText"
        : (protocol === "openai-decisions" ||
            protocol === "typesafe-systemone") &&
          capability === "decide";
}

function configurationResult(value: Settings, workspace: string): Settings {
  if (
    !value ||
    value.workspaceId !== workspace ||
    !Number.isSafeInteger(value.revision) ||
    value.revision < 0 ||
    !Array.isArray(value.connections) ||
    !value.bindings ||
    typeof value.bindings !== "object"
  )
    throw new Error("模型设置身份无效。");
  const ids = new Set<string>();
  for (const connection of value.connections) {
    if (
      connection.workspaceId !== workspace ||
      !connection.connectionId ||
      ids.has(connection.connectionId) ||
      !protocols.includes(connection.protocol) ||
      !["openai", "anthropic", "typesafe", "rapidocr", "local"].includes(
        connection.provider,
      ) ||
      typeof connection.endpoint !== "string" ||
      typeof connection.model !== "string" ||
      typeof connection.apiKey !== "string"
    )
      throw new Error("模型连接无法完整读取和编辑。");
    if (
      connection.reasoningEffort !== undefined &&
      !reasoningOptions(connection.protocol).includes(
        connection.reasoningEffort,
      )
    )
      throw new Error("模型连接的推理程度与接口协议不匹配。");
    if (connection.headers !== undefined) {
      if (
        !connection.headers ||
        typeof connection.headers !== "object" ||
        Array.isArray(connection.headers) ||
        Object.values(connection.headers).some(
          (value) => typeof value !== "string",
        )
      )
        throw new Error("模型连接的自定义请求头无法完整读取和编辑。");
      connectionHeaders(Object.entries(connection.headers));
    }
    ids.add(connection.connectionId);
  }
  for (const [name, id] of Object.entries(value.bindings)) {
    const connection = value.connections.find(
      (item) => item.connectionId === id,
    );
    if (
      !MODEL_CAPABILITIES.includes(name as Capability) ||
      !connection ||
      !supportsCapability(connection.protocol, name as Capability)
    )
      throw new Error("模型用途引用了不可用的连接。");
  }
  return value;
}

export function modelConnectionUpdate(
  form: FormData,
  settings: Settings,
  editingId = "",
): SettingsUpdate {
  const connectionId =
    editingId || String(form.get("connectionId") ?? "").trim();
  if (!/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/.test(connectionId))
    throw new Error("连接名称需使用字母、数字、点、横线或下划线。");
  if (
    !editingId &&
    settings.connections.some((item) => item.connectionId === connectionId)
  )
    throw new Error("此连接名称已存在，请选择该连接进行编辑。");
  const protocol = String(form.get("protocol")) as ModelConnection["protocol"];
  if (!protocols.includes(protocol)) throw new Error("请选择明确的接口协议。");
  const provider =
    form.get("localOnly") === "on"
      ? "local"
      : protocol === "anthropic-messages"
        ? "anthropic"
        : protocol === "typesafe-systemone"
          ? "typesafe"
          : protocol === "rapidocr-api"
            ? "rapidocr"
            : "openai";
  const connection: ModelConnection = {
    workspaceId: settings.workspaceId,
    connectionId,
    protocol,
    provider,
    endpoint: String(form.get("endpoint") ?? "").trim(),
    model: String(form.get("model") ?? "").trim(),
    apiKey: String(form.get("apiKey") ?? ""),
    experimentalImages:
      protocol === "typesafe-systemone" &&
      form.get("experimentalImages") === "on",
  };
  const names = form.getAll("headerName"),
    values = form.getAll("headerValue");
  if (names.length !== values.length)
    throw new Error("自定义请求头字段不完整。");
  const headers = connectionHeaders(
    names.map((name, index) => [String(name).trim(), String(values[index])]),
  );
  if (names.length) connection.headers = headers;
  const effort = String(form.get("reasoningEffort") ?? "");
  if (effort) {
    if (!reasoningOptions(protocol).includes(effort))
      throw new Error("此接口协议不支持所选推理程度。");
    connection.reasoningEffort = effort as NonNullable<
      ModelConnection["reasoningEffort"]
    >;
  }
  if (protocol === "anthropic-messages") {
    const limit = String(form.get("outputTokenLimit") ?? "").trim();
    if (limit) {
      const value = Number(limit);
      if (!Number.isSafeInteger(value) || value <= 0)
        throw new Error("最大输出需填写服务支持的正整数。");
      connection.outputTokenLimit = value;
    }
  }
  const connections = settings.connections
    .filter((item) => item.connectionId !== editingId)
    .concat(connection);
  const bindings = { ...settings.bindings };
  for (const capability of MODEL_CAPABILITIES) {
    if (
      bindings[capability] === connectionId &&
      !supportsCapability(protocol, capability)
    )
      delete bindings[capability];
  }
  return { expectedRevision: settings.revision, connections, bindings };
}

export function modelBindingUpdate(
  form: FormData,
  settings: Settings,
): SettingsUpdate {
  const bindings: ModelBindings = {};
  for (const capability of MODEL_CAPABILITIES) {
    const id = String(form.get(capability) ?? "");
    if (!id) continue;
    const connection = settings.connections.find(
      (item) => item.connectionId === id,
    );
    if (!connection || !supportsCapability(connection.protocol, capability))
      throw new Error("连接不支持所选用途。");
    bindings[capability] = id;
  }
  return {
    expectedRevision: settings.revision,
    connections: settings.connections,
    bindings,
  };
}

export function createModelSettings(
  context: () => Context,
  notify: (view: ModelSettingsView) => void,
  invoke: Invoke = call,
) {
  let revision = 0;
  let view: ModelSettingsView = {
    ...context(),
    loading: false,
    saving: false,
    revision,
    error: "",
  };
  const current = (at: number, owner: Context) =>
    at === revision &&
    context().online &&
    context().workspace === owner.workspace;
  const publish = (next: ModelSettingsView) => {
    view = next;
    notify(next);
  };
  async function read(owner: Context, at: number) {
    const value = await invoke("model.get", owner.workspace, {});
    if (!current(at, owner)) return;
    const result = configurationResult(value, owner.workspace);
    publish({
      ...owner,
      loading: false,
      saving: false,
      revision: at,
      result,
      error: "",
    });
    return result;
  }
  function failed(owner: Context, at: number, error: unknown) {
    if (current(at, owner))
      publish({
        ...owner,
        loading: false,
        saving: false,
        revision: at,
        error: `模型设置未确认，保存已停用：${error instanceof Error ? error.message : "读取失败"}`,
        errorCode: error instanceof StudioError ? error.code : undefined,
      });
  }
  async function load() {
    const owner = { ...context() },
      at = ++revision;
    publish({
      ...owner,
      loading: owner.online,
      saving: false,
      revision: at,
      error: "",
    });
    if (!owner.online) return;
    try {
      return await read(owner, at);
    } catch (error) {
      failed(owner, at, error);
    }
  }
  async function save(update: SettingsUpdate) {
    const owner = { ...context() };
    if (
      !owner.online ||
      view.loading ||
      view.saving ||
      !view.result ||
      view.workspace !== owner.workspace
    )
      throw new Error("请先成功读取当前项目的模型设置，再保存。");
    if (update.expectedRevision !== view.result.revision)
      throw new Error("模型设置已变化，请重新读取。");
    const at = ++revision;
    publish({
      ...owner,
      loading: false,
      saving: true,
      revision: at,
      error: "",
    });
    try {
      await invoke("model.configure", owner.workspace, update);
      if (current(at, owner)) {
        const result = await read(owner, at);
        if (result) return result;
      }
      throw new Error("保存后的读取已失效；请重新读取原项目确认结果。");
    } catch (error) {
      failed(owner, at, error);
      throw error;
    }
  }
  return {
    load,
    save,
    invalidate() {
      revision++;
    },
  };
}

export function ModelConnectionFields({
  connection,
}: {
  connection?: ModelConnection;
}) {
  const [protocol, setProtocol] = useState<ModelConnection["protocol"]>(
    connection?.protocol ?? "chat-completions",
  );
  const [effort, setEffort] = useState(connection?.reasoningEffort ?? "");
  const [headers, setHeaders] = useState(() =>
    Object.entries(connection?.headers ?? {}).map(([name, value], id) => ({
      id,
      name,
      value,
    })),
  );
  const nextHeader = useRef(headers.length);
  return (
    <div className="settings-form">
      <Field label="连接名称" hint="字母、数字、点、横线或下划线。">
        <input
          name="connectionId"
          required
          pattern="[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}"
          defaultValue={connection?.connectionId ?? ""}
          readOnly={!!connection}
          placeholder="primary"
        />
      </Field>
      <Field label="接口协议" hint="选项描述接口形态，实际能力需验证。">
        <select
          name="protocol"
          value={protocol}
          onChange={(event) => {
            const next = event.target.value as ModelConnection["protocol"];
            setProtocol(next);
            setEffort((current) =>
              reasoningOptions(next).includes(current) ? current : "",
            );
          }}
        >
          <option value="openai-responses">
            OpenAI Responses：生成 / 动作决策 / 视觉 / 文字提取
          </option>
          <option value="chat-completions">
            Chat Completions：生成 / 视觉
          </option>
          <option value="anthropic-messages">
            Anthropic Messages：生成 / 视觉
          </option>
          <option value="openai-decisions">OpenAI Decisions：决策</option>
          <option value="typesafe-systemone">
            TypeSafe Jev System One：决策
          </option>
          <option value="rapidocr-api">RapidOCR API：文字提取</option>
        </select>
      </Field>
      {connection && (
        <p className="settings-note">
          更换接口协议时，不支持的用途会解除分配。
        </p>
      )}
      <Field label="请求端点" hint="完整的模型服务请求地址。">
        <input
          type="url"
          name="endpoint"
          required
          defaultValue={connection?.endpoint ?? ""}
          placeholder="https://…"
        />
      </Field>
      <Field
        label={protocol === "rapidocr-api" ? "OCR 名称" : "模型标识"}
        hint={
          protocol === "rapidocr-api"
            ? "已部署的 OCR 配置标识。"
            : "服务端要求的模型标识。"
        }
      >
        <input name="model" required defaultValue={connection?.model ?? ""} />
      </Field>
      {reasoningOptions(protocol).length > 0 && (
        <>
          <Field
            label="推理程度"
            hint={`按连接保存；不支持时显示错误，不自动降档。${protocol === "anthropic-messages" ? "指定程度时启用自适应思考。" : ""}`}
          >
            <select
              name="reasoningEffort"
              value={effort}
              onChange={(event) =>
                setEffort(event.target.value as typeof effort)
              }
            >
              <option value="">服务端默认</option>
              {reasoningOptions(protocol).map((value) => (
                <option key={value} value={value}>
                  {value}
                </option>
              ))}
            </select>
          </Field>
        </>
      )}
      {protocol === "anthropic-messages" && (
        <>
          <Field
            label="单次最大输出"
            hint="留空时读取模型元数据；不限制任务次数或累计用量。"
          >
            <input
              type="number"
              name="outputTokenLimit"
              min="1"
              step="1"
              max={Number.MAX_SAFE_INTEGER}
              defaultValue={connection?.outputTokenLimit ?? ""}
            />
          </Field>
        </>
      )}
      <Field label="API Key" hint="Bearer 认证请填写 API Key。">
        <input
          type="password"
          name="apiKey"
          defaultValue={connection?.apiKey ?? ""}
          autoComplete="off"
        />
      </Field>
      <section className="settings-header-list">
        <div className="settings-section-head">
          <div>
            <h4>自定义请求头</h4>
            <p className="settings-note">仅用于服务要求的额外请求头。</p>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            icon={<Plus size={16} strokeWidth={1.75} />}
            onClick={() => {
              const id = nextHeader.current++;
              setHeaders((current) => [
                ...current,
                { id, name: "", value: "" },
              ]);
            }}
          >
            添加
          </Button>
        </div>
        {headers.map((header) => (
          <div className="settings-header-row" key={header.id}>
            <Field label="名称">
              <input
                name="headerName"
                required
                defaultValue={header.name}
                autoComplete="off"
              />
            </Field>
            <Field label="值">
              <input
                type="password"
                name="headerValue"
                defaultValue={header.value}
                autoComplete="off"
              />
            </Field>
            <Button
              type="button"
              variant="ghost"
              className="icon-button"
              aria-label="删除请求头"
              title="删除请求头"
              icon={<X size={16} strokeWidth={1.75} />}
              onClick={() =>
                setHeaders((current) =>
                  current.filter((item) => item.id !== header.id),
                )
              }
            />
          </div>
        ))}
        {!headers.length && <p className="settings-note">没有自定义请求头。</p>}
      </section>
      <label className="settings-check">
        <input
          type="checkbox"
          name="localOnly"
          defaultChecked={connection?.provider === "local"}
        />
        <span>仅连接本机服务</span>
      </label>
      {protocol === "typesafe-systemone" && (
        <label className="settings-check">
          <input
            type="checkbox"
            name="experimentalImages"
            defaultChecked={connection?.experimentalImages ?? false}
          />
          <span>启用 Jev 实验图像输入</span>
        </label>
      )}
    </div>
  );
}

export function ModelSettings({
  workspace,
  online,
  perform,
}: Context & { perform: Perform }) {
  const context = useRef({ workspace, online });
  context.current = { workspace, online };
  const [view, setView] = useState<ModelSettingsView>({
    workspace,
    online,
    loading: true,
    saving: false,
    revision: 0,
    error: "",
  });
  const [selected, setSelected] = useState("");
  const controller = useMemo(
    () => createModelSettings(() => context.current, setView),
    [],
  );
  useEffect(() => {
    setSelected("");
    void controller.load();
    return () => controller.invalidate();
  }, [controller, workspace, online]);
  const ready =
    online &&
    view.workspace === workspace &&
    !view.loading &&
    !view.saving &&
    !!view.result;
  const settings = ready ? view.result : undefined;
  const connection = settings?.connections.find(
    (item) => item.connectionId === selected,
  );
  const missing = settings
    ? MODEL_CAPABILITIES.filter(
        (capability) => !settings.bindings[capability],
      ).map((capability) => capabilityLabels[capability])
    : [];
  return (
    <div className="settings-models">
      {!online && <Banner tone="warn">引擎未连接，模型设置暂不可用。</Banner>}
      {view.error && (
        <Banner tone="err">
          <div className="settings-error-actions">
            <span role="alert">{view.error}</span>
            <TaskErrorActions error={view.error} code={view.errorCode} />
          </div>
        </Banner>
      )}
      {online && view.loading && <Skeleton lines={6} />}
      {online && view.saving && (
        <Banner tone="info">正在保存并读回模型设置。</Banner>
      )}
      {settings && (
        <>
          <section className="settings-section">
            <div className="settings-section-head">
              <div>
                <h3>用途分配</h3>
                <p className="settings-note">
                  每个用途选择一个支持它的连接；可复用同一连接。
                </p>
              </div>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                icon={<RefreshCw size={16} strokeWidth={1.75} />}
                disabled={!online || view.saving}
                onClick={() => void controller.load()}
              >
                刷新
              </Button>
            </div>
            {missing.length > 0 && (
              <p className="settings-note">尚未分配：{missing.join("；")}。</p>
            )}
            <form
              key={`bindings:${view.revision}`}
              className="settings-form"
              onSubmit={(event) => {
                event.preventDefault();
                const form = new FormData(event.currentTarget);
                void perform(() =>
                  controller.save(modelBindingUpdate(form, settings)),
                ).then((saved) => {
                  if (saved) toast("模型用途已保存并读回", "ok");
                });
              }}
            >
              <div className="settings-section-body">
                {MODEL_CAPABILITIES.map((capability) => (
                  <Field
                    key={capability}
                    label={capabilityLabels[capability]}
                    hint={capabilityHints[capability]}
                  >
                    <select
                      name={capability}
                      defaultValue={settings.bindings[capability] ?? ""}
                    >
                      <option value="">未分配</option>
                      {settings.connections
                        .filter((item) =>
                          supportsCapability(item.protocol, capability),
                        )
                        .map((item) => (
                          <option
                            key={item.connectionId}
                            value={item.connectionId}
                          >
                            {item.connectionId} · {item.model}
                          </option>
                        ))}
                    </select>
                  </Field>
                ))}
              </div>
              <div className="settings-actions">
                <Button type="submit" variant="secondary">
                  保存用途
                </Button>
                <span className="settings-note">
                  保存并读回只确认配置，不调用模型服务。
                </span>
              </div>
            </form>
          </section>
          <section className="settings-section">
            <div className="settings-section-head">
              <div>
                <h3>连接</h3>
                <p className="settings-note">
                  {settings.connections.length} 个连接；固定用例无需模型。
                </p>
              </div>
            </div>
            {!settings.connections.length ? (
              <EmptyState
                icon={<Sparkles size={32} strokeWidth={1.75} />}
                title="还没有模型连接"
                description="在下方新建连接，保存后再分配用途。"
              />
            ) : (
              <div className="settings-connection-list">
                {settings.connections.map((item) => (
                  <button
                    type="button"
                    key={item.connectionId}
                    className={
                      "settings-connection" +
                      (selected === item.connectionId ? " is-selected" : "")
                    }
                    onClick={() => setSelected(item.connectionId)}
                  >
                    <span>
                      <strong>{item.connectionId}</strong>
                      <small>{item.model}</small>
                    </span>
                    <Badge tone="muted">{item.protocol}</Badge>
                  </button>
                ))}
              </div>
            )}
            <Field label="编辑连接" hint="选择已有连接，或新建一个连接。">
              <select
                value={selected}
                onChange={(event) => setSelected(event.target.value)}
              >
                <option value="">新建连接</option>
                {settings.connections.map((item) => (
                  <option key={item.connectionId} value={item.connectionId}>
                    {item.connectionId}
                  </option>
                ))}
              </select>
            </Field>
            <form
              key={`connection:${selected}:${view.revision}`}
              className="settings-connection-form"
              onSubmit={(event) => {
                event.preventDefault();
                const form = new FormData(event.currentTarget);
                void perform(() =>
                  controller.save(
                    modelConnectionUpdate(
                      form,
                      settings,
                      connection?.connectionId,
                    ),
                  ),
                ).then((saved) => {
                  if (saved) toast("模型连接已保存并读回", "ok");
                });
              }}
            >
              <div className="settings-subsection">
                <h4>{connection ? "编辑连接" : "新建连接"}</h4>
                <ModelConnectionFields connection={connection} />
              </div>
              <div className="settings-actions">
                <Button type="submit" variant="primary">
                  保存连接
                </Button>
                {connection && (
                  <Button
                    type="button"
                    variant="danger"
                    icon={<Trash2 size={16} strokeWidth={1.75} />}
                    onClick={() => {
                      const bindings = { ...settings.bindings };
                      for (const capability of MODEL_CAPABILITIES)
                        if (bindings[capability] === connection.connectionId)
                          delete bindings[capability];
                      void perform(() =>
                        controller.save({
                          expectedRevision: settings.revision,
                          connections: settings.connections.filter(
                            (item) =>
                              item.connectionId !== connection.connectionId,
                          ),
                          bindings,
                        }),
                      ).then((saved) => {
                        if (saved) toast("连接及其用途分配已删除", "ok");
                      });
                    }}
                  >
                    删除当前连接
                  </Button>
                )}
              </div>
            </form>
          </section>
        </>
      )}
    </div>
  );
}
