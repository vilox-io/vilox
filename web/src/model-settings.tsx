import type {ModelConfig, ProjectInput} from '@vilox/wright/project';
type Role = 'planner' | 'actor' | 'reviewer' | 'insight';
const roles: Record<Role, string> = {planner: '规划', actor: '动作', reviewer: '复核', insight: '视觉定位'};
export function ModelProviders() {
  return (
    <>
      <option value="openai">OpenAI Responses</option>
      <option value="anthropic">Anthropic Messages</option>
      <option value="openai-chat">OpenAI 兼容 Chat</option>
    </>
  );
}
export const emptyModel = (): ModelConfig => ({
  provider: 'openai',
  model: '',
  apiKeyEnv: 'OPENAI_API_KEY',
  maxOutputTokens: 8192
});
export function ModelEditor({
  model,
  onChange,
  actor = false
}: {
  model: ModelConfig;
  onChange: (value: ModelConfig) => void;
  actor?: boolean;
}) {
  const set = <K extends keyof ModelConfig>(key: K, value: ModelConfig[K]) =>
    onChange({...model, [key]: value});
  return (
    <div className="form">
      <div className="form-grid">
        <label>
          模型名称
          <input
            value={model.model}
            onChange={(event) => set('model', event.target.value)}
            placeholder="服务商提供的模型名称"
          />
        </label>
        <label>
          API 格式
          <select
            value={model.provider}
            onChange={(event) => {
              const next = {...model, provider: event.target.value};
              if (next.provider !== 'openai') delete next.reasoningEffort;
              if (next.provider !== 'anthropic') delete next.authentication;
              onChange(next);
            }}
          >
            <ModelProviders />
            {!['openai', 'anthropic', 'openai-chat'].includes(model.provider) && (
              <option value={model.provider}>{model.provider}</option>
            )}
          </select>
        </label>
        <label>
          Base URL
          <input
            value={model.baseUrl ?? ''}
            onChange={(event) => set('baseUrl', event.target.value || undefined)}
            placeholder="服务商默认地址"
          />
        </label>
        <label>
          凭据环境变量
          <input
            value={model.apiKeyEnv}
            onChange={(event) => set('apiKeyEnv', event.target.value)}
            autoComplete="off"
          />
        </label>
        {model.provider === 'anthropic' && (
          <label>
            认证方式
            <select
              value={model.authentication ?? 'api-key'}
              onChange={(event) => set('authentication', event.target.value as 'api-key' | 'bearer')}
            >
              <option value="api-key">API key</option>
              <option value="bearer">Bearer token</option>
            </select>
          </label>
        )}
        {model.provider === 'openai' && (
          <label>
            推理级别
            <select
              value={model.reasoningEffort ?? ''}
              onChange={(event) =>
                set('reasoningEffort', (event.target.value || undefined) as ModelConfig['reasoningEffort'])
              }
            >
              <option value="">服务商默认</option>
              {['low', 'medium', 'high', 'xhigh', 'max'].map((value) => (
                <option key={value} value={value}>
                  {value}
                </option>
              ))}
            </select>
          </label>
        )}
        <label>
          最大输出 Token
          <input
            type="number"
            min={512}
            max={32768}
            value={model.maxOutputTokens}
            onChange={(event) => set('maxOutputTokens', Number(event.target.value))}
          />
        </label>
      </div>
      {actor && (
        <details className="technical-details">
          <summary>专用 GUI 动作协议</summary>
          <label>
            动作协议
            <select
              value={model.agentAdapter?.family ?? 'generic'}
              onChange={(event) => {
                const next = {...model};
                if (event.target.value === 'generic') delete next.agentAdapter;
                else
                  next.agentAdapter = {
                    ...model.agentAdapter,
                    family: event.target.value as 'ui-tars' | 'auto-glm',
                    coordinates: 'normalized-1000'
                  };
                onChange(next);
              }}
            >
              <option value="generic">通用多模态</option>
              <option value="ui-tars">UI-TARS</option>
              <option value="auto-glm">AutoGLM</option>
            </select>
          </label>
          {model.agentAdapter && (
            <label>
              坐标尺度
              <select
                value={model.agentAdapter.coordinates}
                disabled={model.agentAdapter.family === 'auto-glm'}
                onChange={(event) =>
                  set('agentAdapter', {
                    ...model.agentAdapter!,
                    coordinates: event.target.value as NonNullable<ModelConfig['agentAdapter']>['coordinates']
                  })
                }
              >
                <option value="normalized-1000">0–1000</option>
                <option value="normalized-1">0–1</option>
                <option value="pixels">输入图像像素</option>
              </select>
            </label>
          )}
        </details>
      )}
    </div>
  );
}
export function RoleModels({
  project,
  onChange
}: {
  project: ProjectInput;
  onChange: (value: ProjectInput) => void;
}) {
  const update = (role: Role, model: ModelConfig | undefined) => {
    const next = {...project.modelRoles};
    if (model) next[role] = model;
    else delete next[role];
    onChange({...project, modelRoles: Object.keys(next).length ? next : undefined});
  };
  return (
    <div className="role-models">
      {(Object.entries(roles) as [Role, string][]).map(([role, label]) => (
        <details className="technical-details" key={role}>
          <summary>
            {label} · {project.modelRoles?.[role]?.model || '沿用默认模型'}
          </summary>
          <label className="check">
            <input
              type="checkbox"
              checked={Boolean(project.modelRoles?.[role])}
              onChange={(event) =>
                update(
                  role,
                  event.target.checked ? structuredClone(project.model ?? emptyModel()) : undefined
                )
              }
            />
            单独配置{label}模型
          </label>
          {project.modelRoles?.[role] && (
            <ModelEditor
              actor={role === 'actor'}
              model={project.modelRoles[role]}
              onChange={(value) => update(role, value)}
            />
          )}
        </details>
      ))}
    </div>
  );
}
