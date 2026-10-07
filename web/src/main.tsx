import {ReportTrace} from './report-trace';
import React, {useEffect, useMemo, useState} from 'react';
import {createRoot} from 'react-dom/client';
import {call} from './api';
import './styles.css';

type Workspace = {
  product: {name: string; apiVersion: number; profiles: {id: string; name: string}[]};
  projects: any[];
  plans: any[];
  scenarios: any[];
  explorations: any[];
  attempts: any[];
  reports: any[];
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
  const [workspace, setWorkspace] = useState<Workspace>();
  const [devices, setDevices] = useState<Device[]>([]);
  const [tab, setTab] = useState<'overview' | 'plan' | 'explore' | 'inspect' | 'run' | 'reports'>('overview');
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [output, setOutput] = useState<{kind:'plan'|'explore'|'run'|'report';value:unknown}>();
  const [project, setProject] = useState<any>(initialProject);
  const [title, setTitle] = useState('智能移动回归');
  const [goal, setGoal] = useState('');
  const [sourcePaths, setSourcePaths] = useState<string[]>([]);
  const [planId, setPlanId] = useState('');
  const [deviceId, setDeviceId] = useState('');
  const [scenarioId, setScenarioId] = useState('');
  const [captureNetwork, setCaptureNetwork] = useState(false);
  const [captureVideo, setCaptureVideo] = useState(false);
  const [explorationGoal, setExplorationGoal] = useState('');
  const [explorationId, setExplorationId] = useState('');
  const [freezeTitle, setFreezeTitle] = useState('智能探索回归');
  const [freezeChecks, setFreezeChecks] = useState('[\n  {"id":"foreground","kind":"foreground","description":"目标 App 保持前台","target":"dev.vela.demo","expected":"dev.vela.demo"}\n]');
  const [inspector, setInspector] = useState<any>();
  const [inspectorTitle, setInspectorTitle] = useState('录制的移动测试');
  const [inspectorElementId, setInspectorElementId] = useState('');
  const [inspectorText, setInspectorText] = useState('');

  const refresh = async () => {
    const [state, currentDevices] = await Promise.all([call<Workspace>('workspace.state'), call<Device[]>('devices')]);
    setWorkspace(state);
    setDevices(currentDevices);
    const plans=state.plans.filter(plan=>plan.cases.every((testCase:any)=>testCase.mode!=='code'));
    setPlanId(value => plans.some(plan=>plan.id===value)?value:plans[0]?.id??'');
    setDeviceId(value => value || currentDevices.find(item => item.status === 'device')?.id || '');
    if (state.projects[0]) setProject((value: any) => value.id === initialProject.id ? state.projects[0] : value);
  };

  useEffect(() => { refresh().catch(error => setError(error.message)); }, []);
  const run = async (label: string, task: () => Promise<unknown>,outputKind?:'plan'|'explore'|'run') => {
    setBusy(label); setError('');
    try { const value = await task(); if(outputKind)setOutput({kind:outputKind,value}); await refresh(); return value; }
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
  const saveProject = () => run('保存项目', () => call('project.save', project));
  const createPlan = () => run('生成方案', async () => {
    const sourceIds: string[] = [];
    for (const path of sourcePaths) sourceIds.push((await call<{sourceId: string}>('source.import', {path})).sourceId);
    return call('plan.create', {project, request: {projectId: project.id, title, goal, constraints: [], sourceIds}});
  },'plan');
  const execute = () => run('执行测试', () => call('run.execute', {planId, deviceId, scenarioId: runScenarios.some(scenario => scenario.id === scenarioId) ? scenarioId : undefined, captureNetwork, captureVideo, restartApp: true}),'run');
  const explore = () => run('智能探索', async () => {
    await call('project.save', project);
    const value = await call<any>('exploration.execute', {projectId: project.id, deviceId: projectDeviceId, goal: explorationGoal, constraints: [], maxDecisions: 12, maxActions: 20, timeoutMs: 120000, restartApp: true});
    setExplorationId(value.id);
    return value;
  },'explore');
  const freeze = () => run('冻结探索', () => call('exploration.freeze', {explorationId, title: freezeTitle, checks: JSON.parse(freezeChecks), sourceIds: []}),'explore');
  const startInspector = () => run('启动检查器', async () => {
    const value = await call<any>('inspector.start', {deviceId: projectDeviceId, appId: project.appId, restartApp: false, title: inspectorTitle});
    setInspector(value); setInspectorElementId(value.candidates[0]?.elementId ?? ''); return value;
  });
  const inspectAct = (command: any) => run('执行并录制', async () => {
    const value = await call<any>('inspector.act', {sessionId: inspector.sessionId, command});
    setInspector(value);
    setInspectorElementId(current => value.candidates.some((candidate: any) => candidate.elementId === current) ? current : (value.candidates[0]?.elementId ?? ''));
    return value;
  });
  const observeInspector = () => run('刷新观察', async () => {
    const value = await call<any>('inspector.observe', {sessionId: inspector.sessionId, screenshot: true, tree: true}); setInspector(value); return value;
  });
  const closeInspector = () => run('关闭检查器', async () => {
    const value = await call<any>('inspector.close', {sessionId: inspector.sessionId}); setInspector(undefined); setInspectorElementId(''); return value;
  });
  const selectedCandidate = inspector?.candidates.find((candidate: any) => candidate.elementId === inspectorElementId);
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
      {busy && <div className="notice">{busy}…</div>}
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
        <section className="panel"><div className="panel-title"><h2>最近运行</h2><span>静态检查与设备证据分开记录</span></div>
          <div className="table"><div className="row head"><span>运行</span><span>平台</span><span>状态</span><span>判定</span></div>{workspace?.attempts.slice(0, 8).map((attempt: any) => <div className="row" key={attempt.id}><span>{attempt.id}</span><span>{attempt.device.platform}</span><span><Status value={attempt.status}/></span><span><Status value={attempt.verdict}/></span></div>)}</div>
        </section>
      </>}

      {tab === 'plan' && <><div className="two-col">
        <section className="panel form"><div className="panel-title"><h2>项目</h2><span>项目、App 与平台组成执行边界</span></div>
          <label>项目 ID<input value={project.id} onChange={event => setProject({...project, id: event.target.value})}/></label>
          <label>名称<input value={project.name} onChange={event => setProject({...project, name: event.target.value})}/></label>
          <label>App ID<input value={project.appId} onChange={event => setProject({...project, appId: event.target.value})}/></label>
          <label>平台<select value={project.platform} onChange={event => setProject({...project, platform: event.target.value})}><option value="android">Android</option><option value="ios">iOS</option><option value="harmony">Harmony</option></select></label>
          <label>业务 Profile<select value={project.profileId ?? ''} onChange={event => {const next={...project};if(event.target.value)next.profileId=event.target.value;else delete next.profileId;setProject(next);}}><option value="">无（VelaWright 通用测试）</option>{(workspace?.product.profiles ?? []).map(profile => <option key={profile.id} value={profile.id}>{profile.name}</option>)}</select></label>
          <label>源码路径<input value={project.repositoryPath ?? ''} onChange={event => setProject({...project, repositoryPath: event.target.value || undefined})}/></label>
          <label>默认模型（可选）<input value={project.model?.model ?? ''} placeholder="模型名称" onChange={event => setProject({...project, model: event.target.value ? {...(project.model ?? {provider: 'openai', apiKeyEnv: 'OPENAI_API_KEY', maxOutputTokens: 8192}), model: event.target.value} : undefined})}/></label>
          {project.model && <>
            <label>模型接口<select value={project.model.provider} onChange={event => {const next={...project.model,provider:event.target.value};if(next.provider!=='openai')delete next.reasoningEffort;setProject({...project,model:next});}}><option value="openai">OpenAI Responses</option><option value="openai-chat">OpenAI 兼容 Chat</option><option value="anthropic">Anthropic Messages</option><option value="gemini">Gemini</option></select></label>
            <label>Base URL<input value={project.model.baseUrl ?? ''} placeholder="服务商默认地址或自定义端点" onChange={event => setProject({...project, model: {...project.model, baseUrl: event.target.value || undefined}})}/></label>
            <label>凭据环境变量<input value={project.model.apiKeyEnv} onChange={event => setProject({...project, model: {...project.model, apiKeyEnv: event.target.value}})}/></label>
            {project.model.provider==='openai'&&<label>推理级别<select value={project.model.reasoningEffort ?? ''} onChange={event => setProject({...project, model: {...project.model, reasoningEffort: event.target.value || undefined}})}><option value="">服务商默认</option><option value="low">low</option><option value="medium">medium</option><option value="high">high</option><option value="xhigh">xhigh</option><option value="max">max</option></select></label>}
          </>}
          <div className="actions"><button onClick={saveProject}>保存项目</button></div>
        </section>
        <section className="panel form"><div className="panel-title"><h2>测试诉求</h2><span>明确的用例可直接冻结；自然语言需配置模型</span></div>
          <label>方案标题<input value={title} onChange={event => setTitle(event.target.value)}/></label>
          <label>目标<textarea rows={7} value={goal} onChange={event => setGoal(event.target.value)} placeholder="说明用户流程、触发条件、预期界面或业务结果"/></label>
          <div className="source-list">{sourcePaths.map(source => <span key={source}>{source}<button onClick={() => setSourcePaths(sourcePaths.filter(item => item !== source))}>×</button></span>)}</div>
          {window.velaDesktop && <div className="inline-actions"><button className="secondary" onClick={pickSource}>添加 XMind / Word / 表格</button><button className="secondary" onClick={importRequest}>导入明确用例 JSON</button></div>}
          <div className="actions"><button disabled={!goal.trim()} onClick={createPlan}>生成并冻结方案</button></div>
        </section>
      </div>{output?.kind === 'plan' && <section className="panel"><div className="panel-title"><h2>已冻结方案</h2><span>运行前可复核步骤、检查、来源和未解决项</span></div><Json value={output.value}/></section>}</>}

      {tab === 'explore' && <div className="two-col">
        <section className="panel form"><div className="panel-title"><h2>模型受控探索</h2><span>模型只能选择语义动作，不能写测试 verdict</span></div>
          <label>设备<select value={projectDeviceId} onChange={event => setDeviceId(event.target.value)}><option value="">请选择同平台设备</option>{projectDevices.map(device => <option key={device.id} value={device.id}>{device.name} · {device.platform}</option>)}</select></label>
          <label>探索目标<textarea rows={8} value={explorationGoal} onChange={event => setExplorationGoal(event.target.value)} placeholder="例如：进入搜索页，搜索关键词并找到结果列表；不要执行账号或外部副作用操作"/></label>
          <div className="actions"><button disabled={!project.model || !projectDeviceId || !explorationGoal.trim()} onClick={explore}>开始智能探索</button></div>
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
            <label>设备<select value={projectDeviceId} onChange={event => setDeviceId(event.target.value)}><option value="">请选择同平台设备</option>{projectDevices.map(device => <option key={device.id} value={device.id}>{device.name} · {device.platform}</option>)}</select></label>
            <label>App ID<input value={project.appId} onChange={event => setProject({...project, appId: event.target.value})}/></label>
            <label>测试标题<input value={inspectorTitle} onChange={event => setInspectorTitle(event.target.value)}/></label>
            <div className="actions"><button disabled={!projectDeviceId || !project.appId || !inspectorTitle.trim()} onClick={startInspector}>启动检查器</button></div>
          </>}
          {inspector && <>
            {inspector.requiresObservation && <div className="notice">动作已经完成，但后续观察失败。刷新观察后才能继续操作。</div>}
            {inspector.observation.screenshot && <img className="inspector-shot" src={`data:image/png;base64,${inspector.observation.screenshot}`} alt="当前设备截图"/>}
            <label>语义元素<select value={inspectorElementId} onChange={event => setInspectorElementId(event.target.value)}>{inspector.candidates.map((candidate: any) => <option key={candidate.elementId} value={candidate.elementId}>{candidate.role ?? candidate.className} · {candidate.text || candidate.description || candidate.resourceId || candidate.elementId}</option>)}</select></label>
            {selectedCandidate && <div className="candidate-meta"><b>{selectedCandidate.locatorCode}</b><span>{selectedCandidate.elementId} · [{selectedCandidate.bounds.join(', ')}]</span></div>}
            <label>输入或明确预期文本<input value={inspectorText} onChange={event => setInspectorText(event.target.value)}/></label>
            <div className="inline-actions">
              <button className="secondary" disabled={inspector.requiresObservation || !selectedCandidate} onClick={() => inspectAct({type:'tap', elementId:inspectorElementId})}>点击</button>
              <button className="secondary" disabled={inspector.requiresObservation || !selectedCandidate} onClick={() => inspectAct({type:'fill', elementId:inspectorElementId, text:inspectorText})}>输入</button>
              <button className="secondary" disabled={inspector.requiresObservation || !selectedCandidate} onClick={() => inspectAct({type:'expect_visible', elementId:inspectorElementId, visible:true})}>断言可见</button>
              <button className="secondary" disabled={inspector.requiresObservation || !selectedCandidate || !inspectorText} onClick={() => inspectAct({type:'expect_text', elementId:inspectorElementId, text:inspectorText})}>断言文本</button>
              <button className="secondary" disabled={inspector.requiresObservation} onClick={() => inspectAct({type:'back'})}>返回</button>
              <button className="secondary" disabled={inspector.requiresObservation} onClick={() => inspectAct({type:'swipe', direction:'up'})}>上滑</button>
              <button className="secondary" onClick={observeInspector}>刷新观察</button>
            </div>
            <div className="actions"><button onClick={closeInspector}>完成并关闭</button></div>
          </>}
        </section>
        <section className="panel"><div className="panel-title"><h2>VelaWright 代码</h2><span>{inspector?.recordedSteps ?? 0} 个已确认步骤</span></div>{inspector ? <pre className="json codegen">{inspector.generatedCode}</pre> : <div className="empty">启动检查器后，动作与明确断言会生成可编辑的 .vela.ts。</div>}</section>
      </div>}

      {tab === 'run' && <div className="two-col">
        <section className="panel form"><div className="panel-title"><h2>运行配置</h2><span>一个 RunSpec 对应一个平台和设备</span></div>
          <label>测试方案<select value={planId} onChange={event => setPlanId(event.target.value)}>{plannedRuns.map((plan: any) => <option key={plan.id} value={plan.id}>{plan.title} · {plan.id}</option>)}</select></label>
          <label>设备<select value={runDevices.some(device => device.id === deviceId) ? deviceId : ''} onChange={event => setDeviceId(event.target.value)}><option value="">请选择同平台设备</option>{runDevices.map(device => <option key={device.id} value={device.id}>{device.name} · {device.platform}</option>)}</select></label>
          <label>Fixture 场景<select value={runScenarios.some(scenario => scenario.id === scenarioId) ? scenarioId : ''} onChange={event => {setScenarioId(event.target.value); if (event.target.value) setCaptureNetwork(true);}}><option value="">无</option>{runScenarios.map((scenario: any) => <option key={scenario.id} value={scenario.id}>{scenario.name}</option>)}</select></label>
          <label className="check"><input type="checkbox" checked={captureNetwork} onChange={event => setCaptureNetwork(event.target.checked)}/>采集网络（Android 自动代理；三端支持显式网络路由）</label>
          <label className="check"><input type="checkbox" checked={captureVideo} onChange={event => setCaptureVideo(event.target.checked)}/>采集运行录像</label>
          <div className="actions"><button disabled={!planId || !runDevices.some(device => device.id === deviceId)} onClick={execute}>开始运行</button></div>
        </section>
        <section className="panel"><div className="panel-title"><h2>本次结果</h2><span>动作回执不等于业务通过</span></div>{output?.kind === 'run' ? <Json value={output.value}/> : <div className="empty">运行后显示 TestReport 与证据身份。</div>}</section>
      </div>}

      {tab === 'reports' && <section className="panel"><div className="panel-title"><h2>报告</h2><span>失败、阻塞和不确定均保留</span></div>
        <div className="report-grid">{workspace?.reports.map((report: any) => <article key={report.id}><button onClick={() => setOutput({kind:'report',value:report})}><div><strong>{report.id}</strong><Status value={report.verdict}/></div><p>{report.summary.passed} 通过 · {report.summary.failed} 失败 · {report.summary.blocked} 阻塞 · {report.summary.inconclusive} 不确定</p><small>{new Date(report.createdAt).toLocaleString()}</small></button></article>)}</div>
        {output?.kind === 'report' && <ReportTrace id={(output.value as any).id}/>}
      </section>}
    </main>
  </div>;
}

createRoot(document.getElementById('root')!).render(<React.StrictMode><App/></React.StrictMode>);
