import React from 'react';

type Role='planner'|'actor'|'reviewer'|'insight';
const roles:Record<Role,string>={planner:'规划',actor:'动作',reviewer:'复核',insight:'视觉定位'};
export function ModelProviders(){return <><option value="openai">GPT · OpenAI Responses</option><option value="anthropic">Claude · Anthropic Messages</option><option value="openai-chat">OpenAI 兼容 Chat</option></>;}

/** Role overrides are optional; one multimodal default serves the full workflow. */
export function RoleModels({project,onChange}:{project:any;onChange:(value:any)=>void}){
  const update=(role:Role,value:any)=>{const next={...project.modelRoles};if(value)next[role]=value;else delete next[role];onChange({...project,modelRoles:Object.keys(next).length?next:undefined});};
  const initial=()=>structuredClone(project.model??{provider:'openai',model:'',apiKeyEnv:'OPENAI_API_KEY',maxOutputTokens:8192});
  return <details><summary>高级：按角色覆盖模型（可选）</summary>
    <p>通常只需上面的一份 GPT 或 Claude 多模态配置。规划、动作、复核与视觉定位默认共用它；仅在需要更换某个角色的模型时单独设置。</p>
    {(Object.entries(roles) as [Role,string][]).map(([role,label])=>{
      const model=project.modelRoles?.[role],set=(key:string,value:any)=>update(role,{...model,[key]:value});
      return <details key={role}><summary>{label}模型 · {model?model.model||'待填写':'沿用默认'}</summary>
        <label className="check"><input type="checkbox" checked={Boolean(model)} onChange={event=>update(role,event.target.checked?initial():undefined)}/>单独配置{label}模型</label>
        {model&&<>
          <label>{label}模型名称<input value={model.model} onChange={event=>set('model',event.target.value)} placeholder="服务商提供的模型名称"/></label>
          <label>{label}API 格式<select value={model.provider} onChange={event=>{const next={...model,provider:event.target.value};if(next.provider!=='openai')delete next.reasoningEffort;if(next.provider!=='anthropic')delete next.authentication;update(role,next);}}><ModelProviders/></select></label>
          <label>{label}模型 Base URL<input value={model.baseUrl??''} onChange={event=>set('baseUrl',event.target.value||undefined)} placeholder="服务商默认地址或自定义端点"/></label>
          <label>{label}模型凭据环境变量<input value={model.apiKeyEnv} onChange={event=>set('apiKeyEnv',event.target.value)}/></label>
          {model.provider==='anthropic'&&<label>{label}模型认证方式<select value={model.authentication??'api-key'} onChange={event=>set('authentication',event.target.value)}><option value="api-key">API key（标准 Anthropic）</option><option value="bearer">Bearer token（兼容服务）</option></select></label>}
          {role==='actor'&&<details><summary>其他动作协议（可选）</summary>
            <p>GPT / Claude 保持通用协议即可。仅在以后接入专用 GUI 模型时配置以下选项。</p>
            <label>动作协议<select value={model.agentAdapter?.family??'generic'} onChange={event=>{const next={...model};if(event.target.value==='generic')delete next.agentAdapter;else next.agentAdapter={family:event.target.value,coordinates:'normalized-1000'};update(role,next);}}><option value="generic">通用多模态（GPT / Claude）</option><option value="ui-tars">UI-TARS</option><option value="auto-glm">AutoGLM</option></select></label>
            {model.agentAdapter&&<><label>模型声明的坐标尺度<select value={model.agentAdapter.coordinates} disabled={model.agentAdapter.family==='auto-glm'} onChange={event=>set('agentAdapter',{...model.agentAdapter,coordinates:event.target.value})}><option value="normalized-1000">0–1000 归一化坐标</option><option value="normalized-1">0–1 归一化坐标</option><option value="pixels">输入图像像素坐标</option></select></label><small>按该模型版本的接口说明配置。规划与复核继续使用通用模型。</small></>}
          </details>}
        </>}
      </details>;
    })}
  </details>;
}
