import { useEffect, useMemo, useRef, useState } from "react";
import { call, StudioError } from "../bridge";
import { TaskErrorActions } from "./TaskErrorActions";
import type { ModelBindings, ModelConnection, ModelSettings as Settings } from "../generated/protocol";
import type { Perform } from "../types";

export const MODEL_CAPABILITIES = ["generate", "decide", "vision", "readText"] as const;
type Capability = typeof MODEL_CAPABILITIES[number];
type Context = { workspace: string; online: boolean };
type Invoke = typeof call;
export type SettingsUpdate = { expectedRevision: number; connections: ModelConnection[]; bindings: ModelBindings };
export type ModelSettingsView = Context & { loading: boolean; saving: boolean; revision: number; result?: Settings; error: string; errorCode?: string };
const protocols = ["openai-responses", "chat-completions", "anthropic-messages", "openai-decisions", "typesafe-systemone", "rapidocr-api"] as const;
const reasoningEfforts = ["none", "minimal", "low", "medium", "high", "xhigh", "max"] as const;
function reasoningOptions(protocol: string): readonly string[] {
  return protocol === "openai-responses" || protocol === "chat-completions" ? reasoningEfforts
    : protocol === "anthropic-messages" ? reasoningEfforts.slice(2) : [];
}
const capabilityLabels: Record<Capability, string> = { generate: "生成：需求、Mock、用例", decide: "决策：候选选择与条件问题", vision: "视觉：截图定位与判断", readText: "文字提取：OCR或视觉模型" };

function connectionHeaders(entries: [string, string][]): Record<string, string> {
  const headers: Record<string, string> = Object.create(null);
  const names = new Set<string>();
  for (const [name, value] of entries) {
    if (!/^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/.test(name) || /[\u0000-\u0008\u000a-\u001f\u007f]/.test(value))
      throw new Error("自定义请求头的名称或值无效。");
    const lower = name.toLowerCase();
    if (names.has(lower)) throw new Error("自定义请求头名称不能重复（不区分大小写）。");
    if (["authorization", "content-type", "host", "content-length", "connection", "transfer-encoding", "trailer", "te", "upgrade", "proxy-connection", "keep-alive"].includes(lower))
      throw new Error("此请求头由连接认证或 HTTP 请求管理，请使用 API Key 配置认证。");
    names.add(lower); headers[name] = value;
  }
  return headers;
}

export function supportsCapability(protocol: string, capability: Capability) {
  return protocol === "openai-responses" ? true : protocol === "chat-completions" || protocol === "anthropic-messages"
    ? capability === "generate" || capability === "vision" || capability === "readText"
    : protocol === "rapidocr-api" ? capability === "readText"
    : (protocol === "openai-decisions" || protocol === "typesafe-systemone") && capability === "decide";
}

function configurationResult(value: Settings, workspace: string): Settings {
  if (!value || value.workspaceId !== workspace || !Number.isSafeInteger(value.revision) || value.revision < 0 ||
      !Array.isArray(value.connections) || !value.bindings || typeof value.bindings !== "object") throw new Error("模型设置身份无效。");
  const ids = new Set<string>();
  for (const connection of value.connections) {
    if (connection.workspaceId !== workspace || !connection.connectionId || ids.has(connection.connectionId) ||
        !protocols.includes(connection.protocol) || !["openai", "anthropic", "typesafe", "rapidocr", "local"].includes(connection.provider) ||
        typeof connection.endpoint !== "string" || typeof connection.model !== "string" || typeof connection.apiKey !== "string")
      throw new Error("模型连接无法完整读取和编辑。");
    if (connection.reasoningEffort !== undefined && !reasoningOptions(connection.protocol).includes(connection.reasoningEffort))
      throw new Error("模型连接的推理程度与接口协议不匹配。");
    if (connection.headers !== undefined) {
      if (!connection.headers || typeof connection.headers !== "object" || Array.isArray(connection.headers) ||
          Object.values(connection.headers).some(value => typeof value !== "string")) throw new Error("模型连接的自定义请求头无法完整读取和编辑。");
      connectionHeaders(Object.entries(connection.headers));
    }
    ids.add(connection.connectionId);
  }
  for (const [name, id] of Object.entries(value.bindings)) {
    const connection = value.connections.find((item) => item.connectionId === id);
    if (!MODEL_CAPABILITIES.includes(name as Capability) || !connection || !supportsCapability(connection.protocol, name as Capability))
      throw new Error("模型用途引用了不可用的连接。");
  }
  return value;
}

export function modelConnectionUpdate(form: FormData, settings: Settings, editingId = ""): SettingsUpdate {
  const connectionId = editingId || String(form.get("connectionId") ?? "").trim();
  if (!/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/.test(connectionId)) throw new Error("连接名称需使用字母、数字、点、横线或下划线。");
  if (!editingId && settings.connections.some((item) => item.connectionId === connectionId)) throw new Error("此连接名称已存在，请选择该连接进行编辑。");
  const protocol = String(form.get("protocol")) as ModelConnection["protocol"];
  if (!protocols.includes(protocol)) throw new Error("请选择明确的接口协议。");
  const provider = form.get("localOnly") === "on" ? "local" : protocol === "anthropic-messages" ? "anthropic" : protocol === "typesafe-systemone" ? "typesafe" : protocol === "rapidocr-api" ? "rapidocr" : "openai";
  const connection: ModelConnection = { workspaceId: settings.workspaceId, connectionId, protocol, provider,
    endpoint: String(form.get("endpoint") ?? "").trim(), model: String(form.get("model") ?? "").trim(),
    apiKey: String(form.get("apiKey") ?? ""),
    experimentalImages: protocol === "typesafe-systemone" && form.get("experimentalImages") === "on" };
  const names = form.getAll("headerName"), values = form.getAll("headerValue");
  if (names.length !== values.length) throw new Error("自定义请求头字段不完整。");
  const headers = connectionHeaders(names.map((name, index) => [String(name).trim(), String(values[index])]));
  if (names.length) connection.headers = headers;
  const effort = String(form.get("reasoningEffort") ?? "");
  if (effort) {
    if (!reasoningOptions(protocol).includes(effort)) throw new Error("此接口协议不支持所选推理程度。");
    connection.reasoningEffort = effort as NonNullable<ModelConnection["reasoningEffort"]>;
  }
  if (protocol === "anthropic-messages") {
    const limit = String(form.get("outputTokenLimit") ?? "").trim();
    if (limit) {
      const value = Number(limit);
      if (!Number.isSafeInteger(value) || value <= 0) throw new Error("最大输出需填写服务支持的正整数。");
      connection.outputTokenLimit = value;
    }
  }
  const connections = settings.connections.filter((item) => item.connectionId !== editingId).concat(connection);
  const bindings = { ...settings.bindings };
  for (const capability of MODEL_CAPABILITIES) {
    if (bindings[capability] === connectionId && !supportsCapability(protocol, capability)) delete bindings[capability];
  }
  return { expectedRevision: settings.revision, connections, bindings };
}

export function modelBindingUpdate(form: FormData, settings: Settings): SettingsUpdate {
  const bindings: ModelBindings = {};
  for (const capability of MODEL_CAPABILITIES) {
    const id = String(form.get(capability) ?? "");
    if (!id) continue;
    const connection = settings.connections.find((item) => item.connectionId === id);
    if (!connection || !supportsCapability(connection.protocol, capability)) throw new Error("连接不支持所选用途。");
    bindings[capability] = id;
  }
  return { expectedRevision: settings.revision, connections: settings.connections, bindings };
}

export function createModelSettings(context: () => Context, notify: (view: ModelSettingsView) => void, invoke: Invoke = call) {
  let revision = 0;
  let view: ModelSettingsView = { ...context(), loading: false, saving: false, revision, error: "" };
  const current = (at: number, owner: Context) => at === revision && context().online && context().workspace === owner.workspace;
  const publish = (next: ModelSettingsView) => { view = next; notify(next); };
  async function read(owner: Context, at: number) {
    const value = await invoke("model.get", owner.workspace, {});
    if (!current(at, owner)) return;
    const result = configurationResult(value, owner.workspace);
    publish({ ...owner, loading: false, saving: false, revision: at, result, error: "" });
    return result;
  }
  function failed(owner: Context, at: number, error: unknown) {
    if (current(at, owner)) publish({ ...owner, loading: false, saving: false, revision: at,
      error: `模型设置未确认，保存已停用：${error instanceof Error ? error.message : "读取失败"}`,
      errorCode: error instanceof StudioError ? error.code : undefined });
  }
  async function load() {
    const owner = { ...context() }, at = ++revision;
    publish({ ...owner, loading: owner.online, saving: false, revision: at, error: "" });
    if (!owner.online) return;
    try { return await read(owner, at); } catch (error) { failed(owner, at, error); }
  }
  async function save(update: SettingsUpdate) {
    const owner = { ...context() };
    if (!owner.online || view.loading || view.saving || !view.result || view.workspace !== owner.workspace)
      throw new Error("请先成功读取当前项目的模型设置，再保存。");
    if (update.expectedRevision !== view.result.revision) throw new Error("模型设置已变化，请重新读取。");
    const at = ++revision;
    publish({ ...owner, loading: false, saving: true, revision: at, error: "" });
    try {
      await invoke("model.configure", owner.workspace, update);
      if (current(at, owner)) { const result = await read(owner, at); if (result) return result; }
      throw new Error("保存后的读取已失效；请重新读取原项目确认结果。");
    } catch (error) { failed(owner, at, error); throw error; }
  }
  return { load, save, invalidate() { revision++; } };
}

export function ModelConnectionFields({ connection }: { connection?: ModelConnection }) {
  const [protocol, setProtocol] = useState<ModelConnection["protocol"]>(connection?.protocol ?? "chat-completions");
  const [effort, setEffort] = useState(connection?.reasoningEffort ?? "");
  const [headers, setHeaders] = useState(() => Object.entries(connection?.headers ?? {}).map(([name, value], id) => ({ id, name, value })));
  const nextHeader = useRef(headers.length);
  return <>
    <label>连接名称<input name="connectionId" required pattern="[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}" defaultValue={connection?.connectionId ?? ""} readOnly={!!connection} placeholder="primary" /></label>
    <label>接口协议<select name="protocol" value={protocol} onChange={(event) => {
      const next = event.target.value as ModelConnection["protocol"];
      setProtocol(next); setEffort(current => reasoningOptions(next).includes(current) ? current : "");
    }}>
      <option value="openai-responses">OpenAI Responses：生成 / 动作决策 / 视觉 / 文字提取</option>
      <option value="chat-completions">Chat Completions：生成 / 视觉</option><option value="anthropic-messages">Anthropic Messages：生成 / 视觉</option>
      <option value="openai-decisions">OpenAI Decisions：决策</option><option value="typesafe-systemone">TypeSafe Jev System One：决策</option>
      <option value="rapidocr-api">RapidOCR API：文字提取</option>
    </select></label>
    {protocol === "openai-responses" && <p className="muted">动作决策使用结构化候选选择，不提供原生 Decisions 的概率统计。</p>}
    {connection && <p className="muted">更换接口协议时，不支持的用途会解除分配；可在用途列表中重新选择。</p>}
    <label>完整请求端点<input type="url" name="endpoint" required defaultValue={connection?.endpoint ?? ""} placeholder="https://…" /></label>
    <label>{protocol === "rapidocr-api" ? "已部署的 OCR 名称（配置标识）" : "模型标识"}<input name="model" required defaultValue={connection?.model ?? ""} /></label>
    {reasoningOptions(protocol).length > 0 && <>
      <label>推理程度<select name="reasoningEffort" value={effort} onChange={event => setEffort(event.target.value as typeof effort)}>
        <option value="">服务端默认（不发送参数）</option>
        {reasoningOptions(protocol).map(value => <option key={value} value={value}>{value}</option>)}
      </select></label>
      <p className="muted">按连接保存，适用于分配给此连接的模型用途。模型或兼容服务需支持所选程度；不支持时显示错误，不自动降档。{protocol === "anthropic-messages" && "指定程度时启用自适应思考。"}</p>
    </>}
    {protocol === "anthropic-messages" && <>
      <label>单次最大输出（可选）<input type="number" name="outputTokenLimit" min="1" step="1" max={Number.MAX_SAFE_INTEGER} defaultValue={connection?.outputTokenLimit ?? ""} /></label>
      <p className="muted">填写服务支持的输出上限；留空时读取模型元数据。用于 Messages 请求的 max_tokens 参数，不限制任务次数或累计用量。</p>
    </>}
    <label>API Key<input type="password" name="apiKey" defaultValue={connection?.apiKey ?? ""} autoComplete="off" /></label>
    <fieldset><legend>自定义请求头（可选）</legend>
      <p className="muted">用于服务要求的额外请求头，值按凭据隐藏。Bearer 认证请填写 API Key；内容类型与传输请求头由引擎管理。</p>
      {headers.map(header => <div key={header.id}>
        <label>请求头名称<input name="headerName" required defaultValue={header.name} autoComplete="off" /></label>
        <label>请求头值<input type="password" name="headerValue" defaultValue={header.value} autoComplete="off" /></label>
        <button type="button" onClick={() => setHeaders(current => current.filter(item => item.id !== header.id))}>删除请求头</button>
      </div>)}
      <button type="button" onClick={() => { const id = nextHeader.current++; setHeaders(current => [...current, { id, name: "", value: "" }]); }}>添加请求头</button>
    </fieldset>
    <label><input type="checkbox" name="localOnly" defaultChecked={connection?.provider === "local"} />仅连接本机服务</label>
    {protocol === "typesafe-systemone" && <label><input type="checkbox" name="experimentalImages" defaultChecked={connection?.experimentalImages ?? false} />启用 Jev 实验图像输入</label>}
  </>;
}

export function ModelSettings({ workspace, online, perform }: Context & { perform: Perform }) {
  const context = useRef({ workspace, online }); context.current = { workspace, online };
  const [view, setView] = useState<ModelSettingsView>({ workspace, online, loading: true, saving: false, revision: 0, error: "" });
  const [selected, setSelected] = useState("");
  const controller = useMemo(() => createModelSettings(() => context.current, setView), []);
  useEffect(() => { setSelected(""); void controller.load(); return () => controller.invalidate(); }, [controller, workspace, online]);
  const ready = online && view.workspace === workspace && !view.loading && !view.saving && !!view.result;
  const settings = ready ? view.result : undefined;
  const connection = settings?.connections.find((item) => item.connectionId === selected);
  return <>
    <p>配置连接，再分配生成、决策、视觉与文字提取用途。同一个实际支持相应能力的连接可以复用；固定用例无需模型。</p>
    <p className="muted">Decision／Jev用于有限候选与条件决策，支持图像时可接收截图；不代表具备文字提取或坐标定位能力。协议选项描述接口形态，实际模型能力需验证。</p>
    <button type="button" disabled={!online || view.saving} onClick={() => void controller.load()}>重新读取模型设置</button>
    {!online ? <p role="status">执行引擎连接尚未就绪，模型设置尚未确认；不能保存。请在设置中选择“引擎”检查本机服务，连接恢复后重新读取。</p> : view.loading ? <p role="status">正在读取模型设置…</p> : view.saving ? <p role="status">正在保存并读回模型设置…</p> : null}
    {view.error && <><p className="warning-text" role="alert">{view.error}</p><TaskErrorActions error={view.error} code={view.errorCode} /></>}
    {settings && <>
      {!settings.connections.length && <p role="status">当前项目没有模型连接。请在下方新建连接，保存后为生成、决策等需要的用途明确分配；固定用例仍可在<a href="#/overview">任务工作台</a>运行。</p>}
      {settings.connections.length > 0 && MODEL_CAPABILITIES.some(capability => !settings.bindings[capability]) && <p role="status">尚未分配的用途：{MODEL_CAPABILITIES.filter(capability => !settings.bindings[capability]).map(capability => capabilityLabels[capability]).join("；")}。只影响实际需要这些用途的操作。</p>}
      <p className="muted">保存并读回只确认配置，未调用模型服务；服务拒绝或断网仍会如实报错，不代表模型已可用。</p>
      <form key={`bindings:${view.revision}`} onSubmit={(event) => { event.preventDefault(); const form = new FormData(event.currentTarget);
        void perform(() => controller.save(modelBindingUpdate(form, settings)), "模型用途已保存并读回。"); }}>
        {MODEL_CAPABILITIES.map((capability) => <label key={capability}>{capabilityLabels[capability]}
          <select name={capability} defaultValue={settings.bindings[capability] ?? ""}>
            <option value="">未分配</option>
            {settings.connections.filter((item) => supportsCapability(item.protocol, capability)).map((item) => <option key={item.connectionId} value={item.connectionId}>{item.connectionId} · {item.model}</option>)}
          </select>
        </label>)}
        <button type="submit">保存用途分配</button>
      </form>
      <label>编辑连接<select value={selected} onChange={(event) => setSelected(event.target.value)}>
        <option value="">新建连接</option>{settings.connections.map((item) => <option key={item.connectionId} value={item.connectionId}>{item.connectionId}</option>)}
      </select></label>
      <form key={`connection:${selected}:${view.revision}`} onSubmit={(event) => { event.preventDefault(); const form = new FormData(event.currentTarget);
        void perform(() => controller.save(modelConnectionUpdate(form, settings, connection?.connectionId)), "模型连接已保存并读回。"); }}>
        <ModelConnectionFields connection={connection} /><button className="primary">保存连接</button>
      </form>
      {connection && <button type="button" onClick={() => { const bindings = { ...settings.bindings };
        for (const capability of MODEL_CAPABILITIES) if (bindings[capability] === connection.connectionId) delete bindings[capability];
        void perform(() => controller.save({ expectedRevision: settings.revision, connections: settings.connections.filter((item) => item.connectionId !== connection.connectionId), bindings }), "连接及其用途分配已删除。");
      }}>删除当前连接</button>}
    </>}
  </>;
}
