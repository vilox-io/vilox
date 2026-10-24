import { useEffect, useMemo, useRef, useState } from "react";
import { call } from "../bridge";
import { EngineSettings } from "./EngineSettings";
import { APP_PLATFORMS, workspaceApps } from "../workspace-apps";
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
  ModelBudget,
  ModelConfiguration,
  ModelConfigurationResult,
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

type ModelRole = ModelConfiguration["role"];
type ModelContext = { workspace: string; role: ModelRole; online: boolean };
type ModelInvoke = <T>(method: string, workspace: string, params: Record<string, unknown>) => Promise<T>;
export type ModelSettingsView = ModelContext & {
  loading: boolean; saving: boolean; revision: number;
  result?: ModelConfigurationResult; error: string;
};
const defaultModelBudget: ModelBudget = {
  maxSteps: 30, maxTokens: 100000, maxWallMs: 180000, maxOutputTokens: 1024,
  maxCostMicros: 0, inputMicrosPerMillion: 0, outputMicrosPerMillion: 0,
};
const modelBudgetFields = Object.keys(defaultModelBudget) as Array<keyof ModelBudget>;

function configurationResult(value: ModelConfigurationResult, context: ModelContext) {
  if (!value || value.workspaceId !== context.workspace || value.role !== context.role || typeof value.configured !== "boolean" ||
      (!value.configured && value.config !== undefined)) throw new Error("模型配置身份无效；没有启用保存。");
  if (value.configured) {
    const config = value.config;
    if (!config || config.workspaceId !== context.workspace || config.role !== context.role ||
        !["openai", "anthropic", "local"].includes(config.provider) || typeof config.endpoint !== "string" ||
        typeof config.model !== "string" || typeof config.apiKey !== "string" || !config.budget ||
        modelBudgetFields.some((name) => !Number.isSafeInteger(config.budget[name]) || config.budget[name] < 0) ||
        config.budget.maxSteps < 1 || config.budget.maxSteps > 200 || config.budget.maxTokens < 100 ||
        config.budget.maxWallMs < 1000 || config.budget.maxOutputTokens < 1 || config.budget.maxOutputTokens > 4096)
      throw new Error("模型配置不完整或预算无法精确显示；没有启用保存。");
  }
  return value;
}

export function modelConfigurationParams(form: FormData, result: ModelConfigurationResult) {
  const budget = { ...(result.configured ? result.config!.budget : defaultModelBudget) };
  for (const name of modelBudgetFields) {
    const text = String(form.get(name) ?? "").trim();
    const value = Number(text);
    if (!text || !Number.isSafeInteger(value) || value < 0) throw new Error("模型预算必须是可精确保存的非负整数。");
    budget[name] = value;
  }
  return { role: result.role, provider: String(form.get("provider") ?? ""),
    endpoint: String(form.get("endpoint") ?? ""), model: String(form.get("model") ?? ""),
    apiKey: String(form.get("apiKey") ?? ""), budget };
}

// The Engine is the configuration owner. A stale role/workspace read cannot
// populate another form, and an unresolved read never creates editable defaults.
export function createModelSettings(context: () => ModelContext, notify: (view: ModelSettingsView) => void, invoke: ModelInvoke = call) {
  let revision = 0;
  let view: ModelSettingsView = { ...context(), loading: false, saving: false, revision, error: "" };
  const current = (at: number, owner: ModelContext) => at === revision && context().online &&
    context().workspace === owner.workspace && context().role === owner.role;
  const publish = (next: ModelSettingsView) => { view = next; notify(next); };
  async function read(owner: ModelContext, at: number) {
    const value = await invoke<ModelConfigurationResult>("model.get", owner.workspace, { role: owner.role });
    if (!current(at, owner)) return;
    const result = configurationResult(value, owner);
    publish({ ...owner, loading: false, saving: false, revision: at, result, error: "" });
    return result;
  }
  function failed(owner: ModelContext, at: number, error: unknown) {
    if (current(at, owner)) publish({ ...owner, loading: false, saving: false, revision: at,
      error: `模型配置未确认，保存已停用：${error instanceof Error ? error.message : "读取失败"}` });
  }
  async function load() {
    const owner = { ...context() }, at = ++revision;
    publish({ ...owner, loading: owner.online, saving: false, revision: at, error: "" });
    if (!owner.online) return;
    try { return await read(owner, at); }
    catch (error) { failed(owner, at, error); }
  }
  async function save(form: FormData) {
    const owner = { ...context() };
    if (!owner.online || view.loading || view.saving || !view.result || view.workspace !== owner.workspace || view.role !== owner.role)
      throw new Error("请先成功读取当前角色的模型配置，再保存。");
    const params = modelConfigurationParams(form, view.result), at = ++revision;
    publish({ ...owner, loading: false, saving: true, revision: at, error: "" });
    try {
      await invoke("model.configure", owner.workspace, params);
      if (current(at, owner)) {
        const result = await read(owner, at);
        if (result) return result;
      }
      throw new Error("配置保存后的读取已失效；请重新读取原角色配置以确认结果。");
    } catch (error) { failed(owner, at, error); throw error; }
  }
  function invalidate() { revision++; }
  return { load, save, invalidate };
}

export function ModelSettingsFields({ result }: { result: ModelConfigurationResult }) {
  const config = result.config, budget = config?.budget ?? defaultModelBudget;
  return <>
    <p>{result.configured ? "已读取此角色的当前配置；保存后将从执行引擎重新读取。" : "此角色尚未配置。以下默认预算仅用于新建配置。"}</p>
    <label>接口<select name="provider" defaultValue={config?.provider ?? "openai"}>
      <option value="openai">OpenAI 兼容</option><option value="anthropic">Anthropic</option><option value="local">仅本地端点</option>
    </select></label>
    <label>完整请求端点<input type="url" name="endpoint" required defaultValue={config?.endpoint ?? ""} placeholder="https://…/v1/chat/completions" /></label>
    <label>模型标识<input name="model" required defaultValue={config?.model ?? ""} /></label>
    <label>模型服务 API Key<input name="apiKey" defaultValue={config?.apiKey ?? ""} autoComplete="off" /></label>
    <div className="form-grid">
      <label>最多调用<input type="number" name="maxSteps" defaultValue={budget.maxSteps} min={1} max={200} required /></label>
      <label>保守 token 预算<input type="number" name="maxTokens" defaultValue={budget.maxTokens} min={100} required /></label>
      <label>时间预算（毫秒）<input type="number" name="maxWallMs" defaultValue={budget.maxWallMs} min={1000} required /></label>
      <label>单次输出 token 上限<input type="number" name="maxOutputTokens" defaultValue={budget.maxOutputTokens} min={1} max={4096} required /></label>
    </div>
    <details><summary>费用预算与计价</summary>
      <p className="muted">单位为百万分之一货币单位。费用上限为 0 时不启用费用限制；已有设置会原样载入。</p>
      <label>费用上限<input type="number" name="maxCostMicros" defaultValue={budget.maxCostMicros} min={0} required /></label>
      <label>每百万输入 token 价格<input type="number" name="inputMicrosPerMillion" defaultValue={budget.inputMicrosPerMillion} min={0} required /></label>
      <label>每百万输出 token 价格<input type="number" name="outputMicrosPerMillion" defaultValue={budget.outputMicrosPerMillion} min={0} required /></label>
    </details>
    <p className="muted">API Key 用于模型服务认证。模型输出不直接决定测试通过。</p>
  </>;
}

function ModelSettings({ workspace, online, perform }: { workspace: string; online: boolean; perform: Perform }) {
  const [role, setRole] = useState<ModelRole>("planner");
  const context = useRef<ModelContext>({ workspace, role, online });
  context.current = { workspace, role, online };
  const [view, setView] = useState<ModelSettingsView>({ workspace, role, online, loading: true, saving: false, revision: 0, error: "" });
  const controller = useMemo(() => createModelSettings(() => context.current, setView), []);
  useEffect(() => {
    void controller.load();
    return () => controller.invalidate();
  }, [controller, workspace, role, online]);
  const ownsView = view.workspace === workspace && view.role === role;
  const ready = online && ownsView && !view.loading && !view.saving && !!view.result;
  return <>
    <p>规划、只读复核与诊断分别配置。</p>
    <label>角色<select value={role} disabled={!online || ownsView && view.saving} onChange={(event) => setRole(event.target.value as ModelRole)}>
      <option value="planner">探索规划</option><option value="reviewer">只读复核</option><option value="diagnostic">诊断</option>
    </select></label>
    <button type="button" disabled={!online || ownsView && view.saving} onClick={() => void controller.load()}>读取当前角色配置</button>
    {!online ? <p role="status">执行引擎离线，模型配置不可读取或保存。</p>
      : !ownsView || view.loading ? <p role="status">正在读取当前角色的模型配置…</p>
      : view.saving ? <p role="status">正在保存并读回当前角色配置…</p> : null}
    {ownsView && view.error && <p className="warning-text" role="alert">{view.error}</p>}
    {ready && <form key={view.revision} onSubmit={(event) => {
      event.preventDefault();
      const form = new FormData(event.currentTarget);
      void perform(() => controller.save(form), "模型角色配置已保存并读回。");
    }}>
      <ModelSettingsFields result={view.result!} />
      <button className="primary">保存此角色</button>
    </form>}
  </>;
}

export function Settings({
  workspace,
  current,
  online,
  perform,
}: {
  workspace: string;
  current?: Workspace;
  online: boolean;
  perform: Perform;
}) {
  const [tab, setTab] = useState(workspace ? "项目" : "引擎");
  const [policy, setPolicy] = useState("{}");
  const [evidence, setEvidence] = useState("{}");
  useEffect(() => {
    if (current) {
      setPolicy(json(current.policy));
      setEvidence(json(current.evidence));
    }
  }, [current]);
  return (
    <div className="settings-layout">
      <nav className="panel" aria-label="设置分类">
        {["引擎", "项目", "模型", "权限与存储"].map((t) => (
          <button
            className={t === tab ? "selected" : ""}
            key={t}
            disabled={!workspace && t !== "引擎"}
            onClick={() => setTab(t)}
          >
            {t}
          </button>
        ))}
      </nav>
      <section className="panel settings-content">
        <h2>{tab}</h2>
        {tab === "引擎" && <EngineSettings online={online} />}
        {tab === "项目" && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              const f = new FormData(e.currentTarget);
              void perform(
                () =>
                  call("workspace.update", workspace, {
                    name: f.get("name"),
                    apps: workspaceApps(f),
                    backendOrigins: String(f.get("backend") ?? "")
                      .split("\n")
                      .filter(Boolean),
                  }),
                "项目设置已保存。",
              );
            }}
          >
            <label>
              工作区名称
              <input name="name" defaultValue={current?.name} required />
            </label>
            {APP_PLATFORMS.map((p) => (
              <label key={p}>
                {p} App 身份
                <input name={p} defaultValue={current?.apps[p] ?? ""} />
              </label>
            ))}
            <label>
              允许的测试后端源地址（每行一个）
              <textarea
                name="backend"
                defaultValue={current?.backendOrigins?.join("\n") ?? ""}
              />
            </label>
            <p className="muted">
              后端请求仅使用当前项目明确允许的测试源地址。
            </p>
            <button className="primary" disabled={!online}>
              保存项目
            </button>
          </form>
        )}
        {tab === "模型" && <ModelSettings workspace={workspace} online={online} perform={perform} />}
        {tab === "权限与存储" && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              void perform(
                () =>
                  call("policy.update", workspace, {
                    policy: JSON.parse(policy),
                    evidence: JSON.parse(evidence),
                  }),
                "项目权限与存储策略已保存。",
              );
            }}
          >
            <label>
              项目权限策略
              <textarea
                className="code-editor"
                value={policy}
                onChange={(e) => setPolicy(e.target.value)}
              />
            </label>
            <label>
              证据保留期与容量
              <textarea
                className="code-editor"
                value={evidence}
                onChange={(e) => setEvidence(e.target.value)}
              />
            </label>
            <p className="muted">
              MCP 的设备控制、网络调试、测试运行和版本接受分别使用
              mcp.device、mcp.network、mcp.run、mcp.freeze，默认关闭。
              本地程序使用独立的 program.device、program.network、program.run，默认只读。
              人工核对不提供解除输入隔离的策略开关。
            </p>
            <button className="primary" disabled={!online}>
              保存项目策略
            </button>
          </form>
        )}

      </section>
    </div>
  );
}
