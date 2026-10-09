import {ReportTrace} from './report-trace';
import React, {useEffect, useMemo, useRef, useState} from 'react';
import {createRoot} from 'react-dom/client';
import {call} from './api';
import './styles.css';
import {ProjectInputSchema,toProjectInput} from '@vela/wright/project';
import {Operations,type OperationState} from './operations';
import {SuiteResults} from './suite-results';
import {RoleModels,ModelProviders} from './model-settings';
import {ScreenPreview,withoutInspectorPixels} from './screen-preview';

type Workspace = OperationState & {
  product: {name: string; apiVersion: number; profiles: {id: string; name: string}[]};
  projects: any[];
  plans: any[];
  scenarios: any[];
  explorations: any[];
  attempts: any[];
  reports: any[];
  recordings:any[];
  suites:any[];
  debugSessions:{id:string;mode:string;appId:string;outcomeUnknown?:boolean;pendingBatch?:{dispatchedSteps:number;settledSteps:number;recordedSteps:number}}[];
};
type Device = {id: string; name: string; model?:string;osVersion?:string;platform: string; kind: string; status: string};

const initialProject = {id: 'vela-demo-android', name: 'Vela Demo Android', appId: 'dev.vela.demo', platform: 'android', fixtureRoots: [], secretEnv: {}, caseMaxActions:40,caseTimeoutMs:600000};

function Json({value}: {value: unknown}) {
  return <pre className="json">{JSON.stringify(value, null, 2)}</pre>;
}

function Status({value}: {value: string}) {
  return <span className={`status status-${value}`}>{value}</span>;
}

function App() {
  const loadedProject=useRef(false);
  const [workspace, setWorkspace] = useState<Workspace>();
  const [devices, setDevices] = useState<Device[]>([]);
  const [tab, setTab] = useState<'overview' | 'plan' | 'explore' | 'inspect' | 'run' | 'reports'>('overview');
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [notice,setNotice]=useState('');
  const [output, setOutput] = useState<{kind:'plan'|'explore'|'run'|'report';value:unknown}>();
  const [project, setProject] = useState<any>(initialProject);
  const [title, setTitle] = useState('智能移动回归');
  const [goal, setGoal] = useState('');
  const [explicitCases,setExplicitCases]=useState('');
  const [sourcePaths, setSourcePaths] = useState<string[]>([]);
  const [planId, setPlanId] = useState('');
  const [deviceId, setDeviceId] = useState('');
  const [scenarioId, setScenarioId] = useState('');
  const [captureNetwork, setCaptureNetwork] = useState(false);
  const [agentCache,setAgentCache]=useState('');
  const [captureVideo, setCaptureVideo] = useState(false);
  const [explorationGoal, setExplorationGoal] = useState('');
  const [explorationId, setExplorationId] = useState('');
  const [freezeTitle, setFreezeTitle] = useState('智能探索回归');
  const [freezeChecks, setFreezeChecks] = useState('[\n  {"id":"foreground","kind":"foreground","description":"目标 App 保持前台","target":"dev.vela.demo","expected":"dev.vela.demo"}\n]');
  const [inspector, setInspector] = useState<any>();
  const [recording,setRecording]=useState<any>();
  const [readiness,setReadiness]=useState<any>();
  const [suiteConfig,setSuiteConfig]=useState('');
  const [exportDirectory,setExportDirectory]=useState('');
  const [inspectorTitle, setInspectorTitle] = useState('录制的移动测试');
  const [inspectorElementId, setInspectorElementId] = useState('');
  const [inspectorText, setInspectorText] = useState('');
  const [liveScreen,setLiveScreen]=useState(true);
  const [screenFrame,setScreenFrame]=useState<any>();
  const [screenError,setScreenError]=useState('');
  const [inspectorClosePendingId,setInspectorClosePendingId]=useState<string>();
  const [inspectorCloseFailureId,setInspectorCloseFailureId]=useState<string>();
  const inspectorClosePending=Boolean(inspector&&inspectorClosePendingId===inspector.sessionId);
  const inspectorCloseFailed=Boolean(inspector&&inspectorCloseFailureId===inspector.sessionId);
  const preview=useRef<ScreenPreview>(undefined);
  preview.current??=new ScreenPreview({request:input=>call('debug.screen',input),pixels:setScreenFrame,error:setScreenError,halted:()=>setLiveScreen(false)});
  const acceptInspector=(value:any)=>setInspector(withoutInspectorPixels(value));

  const refresh = async () => {
    const [state, currentDevices] = await Promise.all([call<Workspace>('workspace.state'), call<Device[]>('devices')]);
    setWorkspace(state);
    setDevices(currentDevices);
    const plans=state.plans.filter(plan=>plan.cases.every((testCase:any)=>testCase.mode!=='code'));
    setPlanId(value => plans.some(plan=>plan.id===value)?value:plans[0]?.id??'');
    setDeviceId(value => value || currentDevices.find(item => item.status === 'device')?.id || '');
    if(!loadedProject.current){loadedProject.current=true;if(state.projects[0])setProject(toProjectInput(state.projects[0]));}
  };

  useEffect(() => { refresh().catch(error => setError(error.message)); }, []);
  useEffect(()=>{
    if(!inspector||!workspace)return;
    const saved=workspace.recordings.find(item=>item.id===inspector.sessionId&&item.closed);
    if(saved&&!workspace.debugSessions.some(session=>session.id===inspector.sessionId)){
      preview.current!.retireSession(inspector.sessionId);
      setRecording(saved);setInspector(undefined);setInspectorElementId('');
    }
  },[workspace,inspector?.sessionId]);
  useEffect(()=>{if(!busy&&!workspace?.activeOperations.length&&!workspace?.pendingCleanup.some(item=>!item.canRetry)&&!workspace?.debugSessions.some(session=>session.pendingBatch))return;let stopped=false;let timer:ReturnType<typeof setTimeout>;const update=async()=>{try{await refresh();}catch(error){if(!stopped)setError(error instanceof Error?error.message:String(error));}if(!stopped)timer=setTimeout(update,1000);};timer=setTimeout(update,300);return()=>{stopped=true;clearTimeout(timer);};},[busy,Boolean(workspace?.activeOperations.length),Boolean(workspace?.pendingCleanup.some(item=>!item.canRetry)),Boolean(workspace?.debugSessions.some(session=>session.pendingBatch))]);
  useEffect(()=>{
    void preview.current!.configure(inspector?.sessionId,liveScreen&&tab==='inspect');
  },[inspector?.sessionId,liveScreen,tab]);
  useEffect(()=>()=>{void preview.current!.configure(undefined,false);},[]);
  const run = async (label: string, task: () => Promise<unknown>,outputKind?:'plan'|'explore'|'run') => {
    setBusy(label); setError('');setNotice('');
    try { const value = await task(); if(outputKind)setOutput({kind:outputKind,value});else setNotice(label+'完成'+(value&&typeof value==='object'&&'directory'in value?'：'+String(value.directory):'')); await refresh(); return value; }
    catch (error) { setError(error instanceof Error ? error.message : String(error)); }
    finally { setBusy(''); }
  };
  const readyDevices = useMemo(() => devices.filter(device => device.status === 'device'), [devices]);
  const projectDevices = readyDevices.filter(device => device.platform === project.platform);
  const projectDeviceId = projectDevices.some(device => device.id === deviceId) ? deviceId : '';
  const plannedRuns=workspace?.plans.filter(plan=>plan.cases.every((testCase:any)=>testCase.mode!=='code'))??[];
  const selectedPlan = plannedRuns.find((candidate: any) => candidate.id === planId);
  const runDevices = readyDevices.filter(device => !selectedPlan || device.platform === selectedPlan.project.platform);
  const runScenarios = workspace?.scenarios.filter((scenario: any) => !selectedPlan || scenario.projectId === selectedPlan.projectId) ?? [];

  const pickSource = async () => {
    const selected = await window.velaDesktop?.chooseFile('source');
    if (selected && !sourcePaths.includes(selected)) setSourcePaths([...sourcePaths, selected]);
  };
  const importRequest = async () => {
    const selected = await window.velaDesktop?.chooseFile('request');
    if (selected) await run('导入方案', () => call('plan.file', {path: selected}));
  };
  const saveProject = () => run('保存项目', () => call('project.save', ProjectInputSchema.parse(project)));
  const createPlan = () => run('生成方案', async () => {
    const sourceIds: string[] = [];
    for (const path of sourcePaths) sourceIds.push((await call<{sourceId: string}>('source.import', {path})).sourceId);
    const plan=await call<any>('plan.create', {project:ProjectInputSchema.parse(project), request: {projectId: project.id, title, goal, constraints: [], sourceIds,...(explicitCases.trim()?{cases:JSON.parse(explicitCases)}:{})}});setPlanId(plan.id);return plan;
  },'plan');
  const execute = () => run('执行测试', () => call('run.execute', {planId, deviceId, scenarioId: runScenarios.some(scenario => scenario.id === scenarioId) ? scenarioId : undefined, captureNetwork, captureVideo, restartApp: true,agentCache:agentCache||undefined}),'run');
  const explore = () => run('智能探索', async () => {
    await call('project.save', ProjectInputSchema.parse(project));
    const value = await call<any>('exploration.execute', {projectId: project.id, deviceId: projectDeviceId, goal: explorationGoal, constraints: [], maxDecisions: 12, maxActions: 20, timeoutMs: 120000, restartApp: true});
    setExplorationId(value.id);
    return value;
  },'explore');
  const freeze = () => run('冻结探索', () => call('exploration.freeze', {explorationId, title: freezeTitle, checks: JSON.parse(freezeChecks), sourceIds: []}),'explore');
  const startInspector = () => run('启动检查器', async () => {
    const value = await call<any>('inspector.start', {deviceId: projectDeviceId, appId: project.appId, restartApp: false, title: inspectorTitle});
    setRecording(undefined);acceptInspector(value);setLiveScreen(true);setScreenFrame(undefined);setInspectorCloseFailureId(undefined);setInspectorElementId(value.candidates[0]?.elementId ?? ''); return value;
  });
  const inspectAct = (command: any) => run('执行并录制', async () => {
    const value = await call<any>('inspector.act', {sessionId: inspector.sessionId, command});
    acceptInspector(value);
    setInspectorElementId(current => value.candidates.some((candidate: any) => candidate.elementId === current) ? current : (value.candidates[0]?.elementId ?? ''));
    return value;
  });
  const observeInspector = () => run('刷新观察', async () => {
    const value = await call<any>('inspector.observe', {sessionId: inspector.sessionId, screenshot: false, tree: true}); acceptInspector(value); return value;
  });
  const closeInspector = () => run('关闭检查器', async () => {
    const sessionId=inspector.sessionId;setInspectorClosePendingId(sessionId);setInspectorCloseFailureId(current=>current===sessionId?undefined:current);setLiveScreen(false);
    try{
      const value=await preview.current!.closeSession(sessionId,()=>call<any>('inspector.close',{sessionId}));
      setRecording(value.recording);setInspector(undefined);setScreenFrame(undefined);setInspectorElementId('');return value;
    }catch(error){setInspectorCloseFailureId(sessionId);throw error;}
    finally{setInspectorClosePendingId(current=>current===sessionId?undefined:current);}
  });
  const setScreenPaused=(paused:boolean)=>{if(!inspector)return;setLiveScreen(!paused);void preview.current!.configure(inspector.sessionId,!paused&&tab==='inspect');};
  const currentRecording=inspector??recording;
  const downloadRecording=()=>{if(!currentRecording)return;const blob=new Blob([currentRecording.generatedCode],{type:'text/plain'}),url=URL.createObjectURL(blob),link=document.createElement('a');link.href=url;link.download=`${currentRecording.recordingId??currentRecording.id}.vela.ts`;link.click();setTimeout(()=>URL.revokeObjectURL(url),0);};
  const runRecording=()=>run('运行录制用例',()=>call('recording.run',{id:recording.id,deviceId:projectDeviceId,project:ProjectInputSchema.parse(project)}),'run');
  const runSuite=()=>run('运行代码测试',()=>call('suite.execute',{config:suiteConfig,selection:{agentCache:agentCache||undefined}}),'run');
  const exportSelectedReport=()=>run('导出报告',()=>call('report.export',{id:(output?.value as any)?.id,directory:exportDirectory}));
  const showReport=async(id:string)=>{await run('读取报告',async()=>{const report=await call('report.get',{id});setOutput({kind:'report',value:report});setTab('reports');return report;});};
  const selectedCandidate = inspector?.candidates.find((candidate: any) => candidate.elementId === inspectorElementId);
  const inspectorOwner=workspace?.debugSessions.find(session=>session.id===inspector?.sessionId);
  const pendingInspectorBatch=inspectorOwner?.pendingBatch;
  const inspectorActionsBlocked=Boolean(busy||inspectorClosePending||inspectorCloseFailed||inspector?.requiresObservation||inspectorOwner?.outcomeUnknown||pendingInspectorBatch);
  const tabTitle = {overview:'测试总览',plan:'设计可执行方案',explore:'VelaWright 智能探索',inspect:'检查器与代码生成',run:'运行与证据',reports:'测试报告'}[tab];

  return <div className="shell">
    <aside>
      <div className="brand"><div className="mark">V</div><div><strong>Vela</strong><small>智能移动测试</small></div></div>
      <nav>{([
        ['overview', '总览'], ['plan', '测试方案'], ['explore', '智能探索'], ['inspect', '检查器'], ['run', '执行中心'], ['reports', '证据报告'],
      ] as const).map(([key, label]) => <button key={key} className={tab === key ? 'active' : ''} onClick={() => setTab(key)}>{label}</button>)}</nav>
      <div className="side-meta"><span>API {workspace?.product.apiVersion ?? '—'}</span><span>{project.profileId ?? 'Wright Core'}</span></div>
    </aside>
    <main>
      <header><div><p className="eyebrow">INTELLIGENT MOBILE TESTING</p><h1>{tabTitle}</h1></div><button className="ghost" onClick={() => run('刷新', refresh)}>刷新</button></header>
      <div className="project-switch"><label>当前项目<select value={workspace?.projects.some(p=>p.id===project.id)?project.id:''} onChange={event=>{const selected=workspace?.projects.find(p=>p.id===event.target.value);if(selected)setProject(toProjectInput(selected));else setProject({...initialProject,id:'',name:'',appId:''});}}><option value="">新建项目</option>{workspace?.projects.map(item=><option key={item.id} value={item.id}>{item.name} · {item.platform}</option>)}</select></label><span>{project.appId||'请在测试方案页填写 App 与平台'}</span></div>
      {workspace&&<Operations state={workspace} onChanged={refresh}/>}
      {busy && <div className="notice">{busy}…</div>}
      {notice&&<div className="notice" role="status">{notice}</div>}
      {error && <div className="error">{error}</div>}

      {tab === 'overview' && <>
        <section className="metrics">
          <article><b>{workspace?.projects.length ?? 0}</b><span>项目</span></article>
          <article><b>{plannedRuns.length}</b><span>冻结方案</span></article>
          <article><b>{workspace?.explorations.length ?? 0}</b><span>智能探索</span></article>
          <article><b>{workspace?.attempts.length ?? 0}</b><span>运行</span></article>
          <article><b>{workspace?.reports.length ?? 0}</b><span>报告</span></article>
        </section>
        <section className="panel"><div className="panel-title"><h2>三端设备</h2><span>实时展示 Driver 可用状态</span></div>
          <div className="device-grid">{devices.map(device => <article key={device.id}><div><strong>{device.name}</strong><small>{device.id}</small></div><div><span>{device.platform} · {device.kind}{device.osVersion?` · ${device.osVersion}`:''}</span><Status value={device.status}/></div></article>)}</div>
        </section>
        <section className="panel"><div className="panel-title"><h2>使用准备 · {project.platform}</h2><button className="secondary" disabled={Boolean(busy)||Boolean(workspace?.activeOperations.length)} onClick={()=>run('检查使用准备',async()=>{const value=await call('doctor');setReadiness(value);return value;})}>检查环境</button></div><p>只需准备当前平台。协议拦截、录像等能力按需设置。</p>{readiness&&<>{readiness.tools.filter((tool:any)=>tool.name===({android:'adb',ios:'xcode',harmony:'hdc'} as Record<string,string>)[project.platform]).map((tool:any)=><article key={tool.name}><strong>{tool.name} · {tool.status}</strong><pre className="json">{tool.detail}</pre></article>)}{readiness.devices.filter((entry:any)=>entry.device.platform===project.platform).map((entry:any)=><details key={entry.device.id}><summary>{entry.device.name} · 能力与准备状态</summary>{entry.checks.map((check:any)=><p key={check.name}>{check.name} · {check.status}：{check.detail}</p>)}<Json value={entry.capabilities}/></details>)}</>}</section>
        <section className="panel"><div className="panel-title"><h2>最近运行</h2><span>静态检查与设备证据分开记录</span></div>
          <div className="table"><div className="row head"><span>运行</span><span>平台</span><span>状态</span><span>判定</span></div>{workspace?.attempts.slice(0, 8).map((attempt: any) => <div className="row" key={attempt.id}><span>{attempt.id}</span><span>{attempt.device.platform}</span><span><Status value={attempt.status}/></span><span><Status value={attempt.verdict}/></span></div>)}</div>
        </section>
      </>}

      {tab === 'plan' && <><div className="two-col">
        <section className="panel form"><div className="panel-title"><h2>项目</h2><span>保存用于新方案；已有方案保留冻结配置</span></div>
          <label>项目 ID<input value={project.id} onChange={event => setProject({...project, id: event.target.value})}/></label>
          <label>名称<input value={project.name} onChange={event => setProject({...project, name: event.target.value})}/></label>
          <label>App ID<input value={project.appId} onChange={event => setProject({...project, appId: event.target.value})}/></label>
          <label>平台<select value={project.platform} onChange={event => setProject({...project, platform: event.target.value})}><option value="android">Android</option><option value="ios">iOS</option><option value="harmony">Harmony</option></select></label>
          <label>业务 Profile<select value={project.profileId ?? ''} onChange={event => {const next={...project};if(event.target.value)next.profileId=event.target.value;else delete next.profileId;setProject(next);}}><option value="">无（VelaWright 通用测试）</option>{(workspace?.product.profiles ?? []).map(profile => <option key={profile.id} value={profile.id}>{profile.name}</option>)}</select></label>
          <label>源码路径<input value={project.repositoryPath ?? ''} onChange={event => setProject({...project, repositoryPath: event.target.value || undefined})}/></label>
          <label>默认多模态模型（GPT / Claude，可选）<input value={project.model?.model ?? ''} placeholder="服务商提供的 GPT 或 Claude 模型名称" onChange={event => setProject({...project, model: event.target.value ? {...(project.model ?? {provider: 'openai', apiKeyEnv: 'OPENAI_API_KEY', maxOutputTokens: 8192}), model: event.target.value} : undefined})}/></label>
          {project.model && <>
            <label>API 格式<select value={project.model.provider} onChange={event => {const next={...project.model,provider:event.target.value};if(next.provider!=='openai')delete next.reasoningEffort;if(next.provider!=='anthropic')delete next.authentication;setProject({...project,model:next});}}><ModelProviders/></select></label>
            <label>Base URL<input value={project.model.baseUrl ?? ''} placeholder="服务商默认地址或自定义端点" onChange={event => setProject({...project, model: {...project.model, baseUrl: event.target.value || undefined}})}/></label>
            <label>凭据环境变量<input value={project.model.apiKeyEnv} onChange={event => setProject({...project, model: {...project.model, apiKeyEnv: event.target.value}})}/></label>
            {project.model.provider==='anthropic'&&<label>认证方式<select value={project.model.authentication??'api-key'} onChange={event=>setProject({...project,model:{...project.model,authentication:event.target.value}})}><option value="api-key">API key（标准 Anthropic）</option><option value="bearer">Bearer token（兼容服务）</option></select></label>}
            {project.model.provider==='openai'&&<label>推理级别<select value={project.model.reasoningEffort ?? ''} onChange={event => setProject({...project, model: {...project.model, reasoningEffort: event.target.value || undefined}})}><option value="">服务商默认</option><option value="low">low</option><option value="medium">medium</option><option value="high">high</option><option value="xhigh">xhigh</option><option value="max">max</option></select></label>}
          </>}
          <small>配置一份支持图像的默认模型即可使用智能规划、操作与复核；明确代码用例仍可不配置模型。</small>
          <RoleModels project={project} onChange={setProject}/>
          <div className="actions"><button onClick={saveProject}>保存项目</button></div>
        </section>
        <section className="panel form"><div className="panel-title"><h2>测试诉求</h2><span>明确的用例可直接冻结；自然语言需配置模型</span></div>
          <label>方案标题<input value={title} onChange={event => setTitle(event.target.value)}/></label>
          <label>目标<textarea rows={7} value={goal} onChange={event => setGoal(event.target.value)} placeholder="说明用户流程、触发条件、预期界面或业务结果"/></label>
          <details><summary>明确用例 JSON（可选，无需模型）</summary><label>用例数组<textarea rows={8} value={explicitCases} onChange={event=>setExplicitCases(event.target.value)} placeholder='[{"id":"foreground","title":"App 前台","goal":"验证目标 App","steps":[{"id":"observe","title":"观察","action":{"type":"observe"}}],"checks":[{"id":"app","kind":"foreground","description":"App 保持前台","target":"dev.vela.demo","expected":"dev.vela.demo"}]}]'/></label></details>
          <div className="source-list">{sourcePaths.map(source => <span key={source}>{source}<button onClick={() => setSourcePaths(sourcePaths.filter(item => item !== source))}>×</button></span>)}</div>
          {window.velaDesktop && <div className="inline-actions"><button className="secondary" onClick={pickSource}>添加 XMind / Word / 表格</button><button className="secondary" onClick={importRequest}>导入明确用例 JSON</button></div>}
          <div className="actions"><button disabled={!goal.trim()||(!(project.modelRoles?.planner??project.model)&&!explicitCases.trim())} onClick={createPlan}>生成并冻结方案</button></div>
        </section>
      </div><section className="panel form"><label>已保存方案<select value={planId} onChange={event=>{setPlanId(event.target.value);const plan=plannedRuns.find(item=>item.id===event.target.value);if(plan)setOutput({kind:'plan',value:plan});}}><option value="">选择方案</option>{plannedRuns.map(plan=><option key={plan.id} value={plan.id}>{plan.title} · {plan.project.platform}</option>)}</select></label><p>项目更新后若要采用新配置，请生成新方案。当前方案的目标、检查和项目配置保持冻结。</p></section>{output?.kind === 'plan' && <section className="panel"><div className="panel-title"><h2>已冻结方案</h2><span>运行前可复核步骤、检查、来源和未解决项</span></div><Json value={output.value}/></section>}</>}

      {tab === 'explore' && <div className="two-col">
        <section className="panel form"><div className="panel-title"><h2>模型受控探索</h2><span>模型只能选择语义动作，不能写测试 verdict</span></div>
          <label>设备<select value={projectDeviceId} onChange={event => setDeviceId(event.target.value)}><option value="">请选择同平台设备</option>{projectDevices.map(device => <option key={device.id} value={device.id}>{device.name} · {device.platform}</option>)}</select></label>
          <label>探索目标<textarea rows={8} value={explorationGoal} onChange={event => setExplorationGoal(event.target.value)} placeholder="例如：进入搜索页，搜索关键词并找到结果列表；不要执行账号或外部副作用操作"/></label>
          <div className="actions"><button disabled={!(project.modelRoles?.actor??project.model) || !projectDeviceId || !explorationGoal.trim()} onClick={explore}>开始智能探索</button></div>
        </section>
        <section className="panel form"><div className="panel-title"><h2>冻结为回归方案</h2><span>必须提供明确人工复核过的检查，探索完成不等于通过</span></div>
          <label>Exploration ID<input value={explorationId} onChange={event => setExplorationId(event.target.value)}/></label>
          <label>方案标题<input value={freezeTitle} onChange={event => setFreezeTitle(event.target.value)}/></label>
          <label>冻结检查 JSON<textarea rows={10} value={freezeChecks} onChange={event => setFreezeChecks(event.target.value)}/></label>
          <div className="actions"><button disabled={!explorationId || !freezeTitle.trim()} onClick={freeze}>冻结 TestPlan</button></div>
          {output?.kind === 'explore' && <Json value={output.value}/>}
        </section>
      </div>}

      {tab === 'inspect' && <div className="two-col inspector-layout">
        <section className="panel form"><div className="panel-title"><h2>实时检查器</h2><span>元素 ID 只绑定当前观察，生成代码使用稳定 Locator</span></div>
          {!inspector && <>
            {workspace?.debugSessions.filter(session=>session.mode==='inspector').map(session=><button className="secondary" key={session.id} onClick={()=>run('恢复检查器',async()=>{const state=await call('inspector.observe',{sessionId:session.id});acceptInspector(state);return state;})}>继续 {session.appId} 的录制</button>)}
            <label>设备<select value={projectDeviceId} onChange={event => setDeviceId(event.target.value)}><option value="">请选择同平台设备</option>{projectDevices.map(device => <option key={device.id} value={device.id}>{device.name} · {device.platform}</option>)}</select></label>
            <label>App ID<input value={project.appId} onChange={event => setProject({...project, appId: event.target.value})}/></label>
            <label>测试标题<input value={inspectorTitle} onChange={event => setInspectorTitle(event.target.value)}/></label>
            <div className="actions"><button disabled={!projectDeviceId || !project.appId || !inspectorTitle.trim()} onClick={startInspector}>启动检查器</button></div>
          </>}
          {inspector && <>
            {inspector.requiresObservation && <div className="notice">动作已经完成，但后续观察失败。刷新观察后才能继续操作。</div>}
            {pendingInspectorBatch&&<div className="notice">批次仍持有设备，等待在途操作结束。已发出 {pendingInspectorBatch.dispatchedSteps}，已结束 {pendingInspectorBatch.settledSteps}，已录制 {pendingInspectorBatch.recordedSteps}。请等待后核对已完成步骤。</div>}
            {inspectorOwner?.outcomeUnknown&&<div className="notice">上次动作结果未知，请核对设备并关闭此会话，避免重复执行。</div>}
            {inspectorCloseFailed&&<div className="notice">关闭未完成，预览保持暂停。请重试关闭以完成资源清理。</div>}
            <div className="screen-toolbar"><strong>设备实时屏幕</strong><span>{screenFrame?.source??'按当前平台能力连接'}{screenFrame?.droppedFrames?` · 跳帧 ${screenFrame.droppedFrames}`:''}</span><button className="secondary" disabled={inspectorClosePending||inspectorCloseFailed} onClick={()=>setScreenPaused(liveScreen)}>{liveScreen?'暂停':'恢复'}</button></div>
            {screenError&&<div className="notice">实时画面暂不可用：{screenError}。语义检查器仍可继续。</div>}
            {!liveScreen&&<div className="empty">实时屏幕已暂停，画面已清除。</div>}
            {liveScreen&&screenFrame?.frame&&<div className="live-screen"><img className="inspector-shot" src={`data:${screenFrame.frame.mimeType};base64,${screenFrame.frame.screenshot}`} alt="当前设备屏幕"/>{screenFrame?.frame&&<svg className="screen-gestures" viewBox={`0 0 ${screenFrame.frame.viewport.width} ${screenFrame.frame.viewport.height}`} preserveAspectRatio="none" aria-hidden="true">{screenFrame.events?.filter((event:any)=>Date.now()-Date.parse(event.at)<1800).map((event:any)=>event.kind==='tap'?<circle key={event.id} className="screen-tap" cx={event.point.x} cy={event.point.y} r="12"/>:<g key={event.id} className="screen-drag"><line x1={event.from.x} y1={event.from.y} x2={event.to.x} y2={event.to.y}/><circle cx={event.to.x} cy={event.to.y} r="9"/></g>)}</svg>}</div>}
            <label>语义元素<select value={inspectorElementId} onChange={event => setInspectorElementId(event.target.value)}>{inspector.candidates.map((candidate: any) => <option key={candidate.elementId} value={candidate.elementId}>{candidate.role ?? candidate.className} · {candidate.text || candidate.description || candidate.resourceId || candidate.elementId}</option>)}</select></label>
            {selectedCandidate && <div className="candidate-meta"><b>{selectedCandidate.locatorCode}</b><span>{selectedCandidate.elementId} · [{selectedCandidate.bounds.join(', ')}]</span></div>}
            <label>输入或明确预期文本<input value={inspectorText} onChange={event => setInspectorText(event.target.value)}/></label>
            <div className="inline-actions">
              <button className="secondary" disabled={inspectorActionsBlocked || !selectedCandidate} onClick={() => inspectAct({type:'tap', elementId:inspectorElementId})}>点击</button>
              <button className="secondary" disabled={inspectorActionsBlocked || !selectedCandidate} onClick={() => inspectAct({type:'fill', elementId:inspectorElementId, text:inspectorText})}>输入</button>
              <button className="secondary" disabled={inspectorActionsBlocked || !selectedCandidate} onClick={() => inspectAct({type:'expect_visible', elementId:inspectorElementId, visible:true})}>断言可见</button>
              <button className="secondary" disabled={inspectorActionsBlocked || !selectedCandidate || !inspectorText} onClick={() => inspectAct({type:'expect_text', elementId:inspectorElementId, text:inspectorText})}>断言文本</button>
              <button className="secondary" disabled={inspectorActionsBlocked} onClick={() => inspectAct({type:'back'})}>返回</button>
              <button className="secondary" disabled={inspectorActionsBlocked} onClick={() => inspectAct({type:'swipe', direction:'up'})}>上滑</button>
              <button className="secondary" disabled={Boolean(busy)||inspectorClosePending||inspectorCloseFailed} onClick={observeInspector}>刷新观察</button>
            </div>
            <div className="actions"><button disabled={Boolean(busy)||inspectorClosePending} onClick={closeInspector}>{inspectorCloseFailed?'重试关闭':'完成并关闭'}</button></div>
          </>}
        </section>
        <section className="panel form"><div className="panel-title"><h2>录制成果</h2><span>{currentRecording?.recordedSteps ?? 0} 个已确认步骤 · 自动保存</span></div>
          <label>重新打开录制<select disabled={Boolean(inspector)} value={recording?.id??''} onChange={event=>setRecording(workspace?.recordings.find(item=>item.id===event.target.value))}><option value="">选择已保存录制</option>{workspace?.recordings.map(item=><option key={item.id} value={item.id}>{item.title} · {item.platform}</option>)}</select></label>
          {currentRecording?<><pre className="json codegen">{currentRecording.generatedCode}</pre><div className="inline-actions"><button className="secondary" onClick={()=>run('复制代码',()=>navigator.clipboard.writeText(currentRecording.generatedCode))}>复制代码</button><button className="secondary" onClick={downloadRecording}>下载 .vela.ts</button><button disabled={Boolean(inspector)||!projectDeviceId||!recording} onClick={runRecording}>运行已保存用例</button></div><small>关闭设备会话后，录制仍保存在工作区。运行前需添加明确断言，App 与平台须与当前项目相同。</small></>:<div className="empty">启动检查器，或打开已有录制。确认的步骤会保存为 VelaWright 测试。</div>}
        </section>
      </div>}

      {tab === 'run' && <><div className="two-col">
        <section className="panel form"><div className="panel-title"><h2>运行配置</h2><span>方案使用创建时的冻结项目配置</span></div>
          <label>测试方案<select value={planId} onChange={event => setPlanId(event.target.value)}>{plannedRuns.map((plan: any) => <option key={plan.id} value={plan.id}>{plan.title} · {plan.id}</option>)}</select></label>
          <label>设备<select value={runDevices.some(device => device.id === deviceId) ? deviceId : ''} onChange={event => setDeviceId(event.target.value)}><option value="">请选择同平台设备</option>{runDevices.map(device => <option key={device.id} value={device.id}>{device.name} · {device.platform}</option>)}</select></label>
          <label>Fixture 场景<select value={runScenarios.some(scenario => scenario.id === scenarioId) ? scenarioId : ''} onChange={event => {setScenarioId(event.target.value); if (event.target.value) setCaptureNetwork(true);}}><option value="">无</option>{runScenarios.map((scenario: any) => <option key={scenario.id} value={scenario.id}>{scenario.name}</option>)}</select></label>
          <label>智能回放策略<select value={agentCache} onChange={event=>setAgentCache(event.target.value)}><option value="">按用例设置</option><option value="strict">严格复用</option><option value="fallback">变化时重新探索</option><option value="semantic">语义重新定位</option><option value="off">不使用缓存</option></select></label>
          <label className="check"><input type="checkbox" checked={captureNetwork} onChange={event => setCaptureNetwork(event.target.checked)}/>采集网络（Android 自动代理；三端支持显式网络路由）</label>
          <label className="check"><input type="checkbox" checked={captureVideo} onChange={event => setCaptureVideo(event.target.checked)}/>采集运行录像</label>
          <div className="actions"><button disabled={!planId || !runDevices.some(device => device.id === deviceId)} onClick={execute}>开始运行</button></div>
        </section>
        <section className="panel"><div className="panel-title"><h2>本次结果</h2><span>动作回执不等于业务通过</span></div>{output?.kind === 'run' ? <Json value={output.value}/> : <div className="empty">运行后显示 TestReport 与证据身份。</div>}</section>
      </div><section className="panel form"><div className="panel-title"><h2>代码测试</h2><span>支持多目标、重试和统一聚合报告</span></div><label>配置文件路径<input value={suiteConfig} onChange={event=>setSuiteConfig(event.target.value)} placeholder="/path/to/vela.config.ts"/></label><div className="inline-actions">{window.velaDesktop&&<button className="secondary" onClick={async()=>{const file=await window.velaDesktop?.chooseFile('config');if(file)setSuiteConfig(file);}}>选择配置</button>}<button disabled={!suiteConfig.trim()} onClick={runSuite}>运行代码测试</button></div></section><SuiteResults suites={workspace?.suites??[]} onReport={showReport}/></>}

      {tab === 'reports' && <section className="panel"><div className="panel-title"><h2>报告</h2><span>失败、阻塞和不确定均保留</span></div>
        <div className="report-grid">{workspace?.reports.map((report: any) => <article key={report.id}><button onClick={() => setOutput({kind:'report',value:report})}><div><strong>{report.id}</strong><Status value={report.verdict}/></div><p>{report.summary.passed} 通过 · {report.summary.failed} 失败 · {report.summary.blocked} 阻塞 · {report.summary.inconclusive} 不确定</p><small>{new Date(report.createdAt).toLocaleString()}</small></button></article>)}</div>
        {output?.kind === 'report' && <><div className="export-form"><label>导出到新目录<input value={exportDirectory} onChange={event=>setExportDirectory(event.target.value)} placeholder="/path/to/new-report"/></label>{window.velaDesktop&&<button className="secondary" onClick={async()=>{const dir=await window.velaDesktop?.chooseDirectory();if(dir)setExportDirectory(dir+'/vela-'+(output.value as any).id);}}>选择父目录</button>}<button disabled={!exportDirectory.trim()} onClick={exportSelectedReport}>导出证据包</button></div><ReportTrace id={(output.value as any).id}/></>}
        <h2>代码测试聚合</h2><SuiteResults suites={workspace?.suites??[]} onReport={showReport}/>
      </section>}
    </main>
  </div>;
}

createRoot(document.getElementById('root')!).render(<React.StrictMode><App/></React.StrictMode>);
