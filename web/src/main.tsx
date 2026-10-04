import React, {useEffect, useMemo, useState} from 'react';
import {createRoot} from 'react-dom/client';
import {call} from './api';
import './styles.css';

type Workspace = {
  product: {name: string; apiVersion: number; profile: string};
  projects: any[];
  plans: any[];
  scenarios: any[];
  attempts: any[];
  reports: any[];
};
type Device = {id: string; name: string; platform: string; kind: string; status: string};

const initialProject = {id: 'bilibili-android', name: '哔哩哔哩 Android', appId: 'tv.danmaku.bili', platform: 'android', businessProfile: 'bilibili', fixtureRoots: [], maxActions: 40, timeoutSeconds: 600};

function Json({value}: {value: unknown}) {
  return <pre className="json">{JSON.stringify(value, null, 2)}</pre>;
}

function Status({value}: {value: string}) {
  return <span className={`status status-${value}`}>{value}</span>;
}

function App() {
  const [workspace, setWorkspace] = useState<Workspace>();
  const [devices, setDevices] = useState<Device[]>([]);
  const [tab, setTab] = useState<'overview' | 'plan' | 'run' | 'reports'>('overview');
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [output, setOutput] = useState<unknown>();
  const [project, setProject] = useState<any>(initialProject);
  const [title, setTitle] = useState('广告验证');
  const [goal, setGoal] = useState('');
  const [sourcePaths, setSourcePaths] = useState<string[]>([]);
  const [planId, setPlanId] = useState('');
  const [deviceId, setDeviceId] = useState('');
  const [scenarioId, setScenarioId] = useState('');
  const [captureNetwork, setCaptureNetwork] = useState(false);
  const [captureVideo, setCaptureVideo] = useState(false);

  const refresh = async () => {
    const [state, currentDevices] = await Promise.all([call<Workspace>('workspace.state'), call<Device[]>('devices')]);
    setWorkspace(state);
    setDevices(currentDevices);
    setPlanId(value => value || state.plans[0]?.id || '');
    setDeviceId(value => value || currentDevices.find(item => item.status === 'device')?.id || '');
    if (state.projects[0]) setProject((value: any) => value.id === initialProject.id ? state.projects[0] : value);
  };

  useEffect(() => { refresh().catch(error => setError(error.message)); }, []);
  const run = async (label: string, task: () => Promise<unknown>) => {
    setBusy(label); setError('');
    try { const value = await task(); setOutput(value); await refresh(); return value; }
    catch (error) { setError(error instanceof Error ? error.message : String(error)); }
    finally { setBusy(''); }
  };
  const readyDevices = useMemo(() => devices.filter(device => device.status === 'device'), [devices]);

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
  });
  const execute = () => run('执行测试', () => call('run.execute', {planId, deviceId, scenarioId: scenarioId || undefined, captureNetwork, captureVideo, restartApp: true}));

  return <div className="shell">
    <aside>
      <div className="brand"><div className="mark">V</div><div><strong>Vela</strong><small>哔哩哔哩移动验证</small></div></div>
      <nav>{([
        ['overview', '总览'], ['plan', '测试方案'], ['run', '执行中心'], ['reports', '证据报告'],
      ] as const).map(([key, label]) => <button key={key} className={tab === key ? 'active' : ''} onClick={() => setTab(key)}>{label}</button>)}</nav>
      <div className="side-meta"><span>API {workspace?.product.apiVersion ?? '—'}</span><span>{workspace?.product.profile ?? 'bilibili'}</span></div>
    </aside>
    <main>
      <header><div><p className="eyebrow">LOCAL VERIFICATION WORKBENCH</p><h1>{tab === 'overview' ? '验证总览' : tab === 'plan' ? '设计可执行方案' : tab === 'run' ? '运行与证据' : '测试报告'}</h1></div><button className="ghost" onClick={() => run('刷新', refresh)}>刷新</button></header>
      {busy && <div className="notice">{busy}…</div>}
      {error && <div className="error">{error}</div>}

      {tab === 'overview' && <>
        <section className="metrics">
          <article><b>{workspace?.projects.length ?? 0}</b><span>项目</span></article>
          <article><b>{workspace?.plans.length ?? 0}</b><span>冻结方案</span></article>
          <article><b>{workspace?.attempts.length ?? 0}</b><span>运行</span></article>
          <article><b>{workspace?.reports.length ?? 0}</b><span>报告</span></article>
        </section>
        <section className="panel"><div className="panel-title"><h2>三端设备</h2><span>Driver 只接受 ready 设备</span></div>
          <div className="device-grid">{devices.map(device => <article key={device.id}><div><strong>{device.name}</strong><small>{device.id}</small></div><div><span>{device.platform} · {device.kind}</span><Status value={device.status}/></div></article>)}</div>
        </section>
        <section className="panel"><div className="panel-title"><h2>最近运行</h2><span>静态检查与设备证据分开记录</span></div>
          <div className="table"><div className="row head"><span>运行</span><span>平台</span><span>状态</span><span>判定</span></div>{workspace?.attempts.slice(0, 8).map((attempt: any) => <div className="row" key={attempt.id}><span>{attempt.id}</span><span>{attempt.device.platform}</span><span><Status value={attempt.status}/></span><span><Status value={attempt.verdict}/></span></div>)}</div>
        </section>
      </>}

      {tab === 'plan' && <div className="two-col">
        <section className="panel form"><div className="panel-title"><h2>项目</h2><span>项目、App 与平台组成执行边界</span></div>
          <label>项目 ID<input value={project.id} onChange={event => setProject({...project, id: event.target.value})}/></label>
          <label>名称<input value={project.name} onChange={event => setProject({...project, name: event.target.value})}/></label>
          <label>App ID<input value={project.appId} onChange={event => setProject({...project, appId: event.target.value})}/></label>
          <label>平台<select value={project.platform} onChange={event => setProject({...project, platform: event.target.value})}><option value="android">Android</option><option value="ios">iOS</option><option value="harmony">Harmony</option></select></label>
          <label>源码路径<input value={project.repositoryPath ?? ''} onChange={event => setProject({...project, repositoryPath: event.target.value || undefined})}/></label>
          <label>规划模型（可选）<input value={project.model?.model ?? ''} placeholder="OpenAI Responses 模型名" onChange={event => setProject({...project, model: event.target.value ? {...(project.model ?? {provider: 'openai', apiKeyEnv: 'OPENAI_API_KEY', reasoningEffort: 'high', maxOutputTokens: 8192}), model: event.target.value} : undefined})}/></label>
          {project.model && <>
            <label>Base URL<input value={project.model.baseUrl ?? ''} placeholder="使用默认 OpenAI 或填写兼容端点" onChange={event => setProject({...project, model: {...project.model, baseUrl: event.target.value || undefined}})}/></label>
            <label>凭据环境变量<input value={project.model.apiKeyEnv} onChange={event => setProject({...project, model: {...project.model, apiKeyEnv: event.target.value}})}/></label>
            <label>推理级别<select value={project.model.reasoningEffort ?? 'high'} onChange={event => setProject({...project, model: {...project.model, reasoningEffort: event.target.value}})}><option value="low">low</option><option value="medium">medium</option><option value="high">high</option><option value="xhigh">xhigh</option><option value="max">max</option></select></label>
          </>}
          <div className="actions"><button onClick={saveProject}>保存项目</button></div>
        </section>
        <section className="panel form"><div className="panel-title"><h2>测试诉求</h2><span>明确的用例可直接冻结；自然语言需配置模型</span></div>
          <label>方案标题<input value={title} onChange={event => setTitle(event.target.value)}/></label>
          <label>目标<textarea rows={7} value={goal} onChange={event => setGoal(event.target.value)} placeholder="说明广告位、触发条件、预期界面与上报要求"/></label>
          <div className="source-list">{sourcePaths.map(source => <span key={source}>{source}<button onClick={() => setSourcePaths(sourcePaths.filter(item => item !== source))}>×</button></span>)}</div>
          {window.velaDesktop && <div className="inline-actions"><button className="secondary" onClick={pickSource}>添加 XMind / Word / 表格</button><button className="secondary" onClick={importRequest}>导入明确用例 JSON</button></div>}
          <div className="actions"><button disabled={!goal.trim()} onClick={createPlan}>生成并冻结方案</button></div>
        </section>
      </div>}

      {tab === 'run' && <div className="two-col">
        <section className="panel form"><div className="panel-title"><h2>运行配置</h2><span>一个 RunSpec 对应一个平台和设备</span></div>
          <label>测试方案<select value={planId} onChange={event => setPlanId(event.target.value)}>{workspace?.plans.map((plan: any) => <option key={plan.id} value={plan.id}>{plan.title} · {plan.id}</option>)}</select></label>
          <label>设备<select value={deviceId} onChange={event => setDeviceId(event.target.value)}>{readyDevices.map(device => <option key={device.id} value={device.id}>{device.name} · {device.platform}</option>)}</select></label>
          <label>Fixture 场景<select value={scenarioId} onChange={event => {setScenarioId(event.target.value); if (event.target.value) setCaptureNetwork(true);}}><option value="">无</option>{workspace?.scenarios.map((scenario: any) => <option key={scenario.id} value={scenario.id}>{scenario.name}</option>)}</select></label>
          <label className="check"><input type="checkbox" checked={captureNetwork} onChange={event => setCaptureNetwork(event.target.checked)}/>采集网络（当前仅 Android）</label>
          <label className="check"><input type="checkbox" checked={captureVideo} onChange={event => setCaptureVideo(event.target.checked)}/>采集运行录像</label>
          <div className="actions"><button disabled={!planId || !deviceId} onClick={execute}>开始运行</button></div>
        </section>
        <section className="panel"><div className="panel-title"><h2>本次结果</h2><span>动作回执不等于业务通过</span></div>{output ? <Json value={output}/> : <div className="empty">运行后显示 TestReport 与证据身份。</div>}</section>
      </div>}

      {tab === 'reports' && <section className="panel"><div className="panel-title"><h2>报告</h2><span>失败、阻塞和不确定均保留</span></div>
        <div className="report-grid">{workspace?.reports.map((report: any) => <article key={report.id} onClick={() => setOutput(report)}><div><strong>{report.id}</strong><Status value={report.verdict}/></div><p>{report.summary.passed} 通过 · {report.summary.failed} 失败 · {report.summary.blocked} 阻塞 · {report.summary.inconclusive} 不确定</p><small>{new Date(report.createdAt).toLocaleString()}</small></article>)}</div>
        {output !== undefined && <Json value={output}/>}
      </section>}
    </main>
  </div>;
}

createRoot(document.getElementById('root')!).render(<React.StrictMode><App/></React.StrictMode>);
