import {ReportTrace} from './report-trace';
import React, {useEffect, useMemo, useRef, useState} from 'react';
import {createRoot} from 'react-dom/client';
import {call} from './api';
import './styles.css';
import {ProjectInputSchema,toProjectInput} from '@vilox/wright/project';
import {Operations,type OperationState} from './operations';
import {SuiteResults} from './suite-results';
import {RoleModels,ModelProviders} from './model-settings';
import {ScreenPreview,withoutInspectorPixels} from './screen-preview';
import {ProxyAddress} from './proxy-address';
import {DeviceCenter} from './device-center';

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
  batches:any[];
  debugSessions:{id:string;mode:string;appId:string;outcomeUnknown?:boolean;pendingBatch?:{dispatchedSteps:number;settledSteps:number;recordedSteps:number}}[];
};
type Device = {id: string; name: string; model?:string;osVersion?:string;platform: string; kind: string; status: string};

const initialProject = {id: 'vilox-demo-android', name: 'Vilox Demo Android', appId: 'dev.vilox.demo', platform: 'android', fixtureRoots: [], secretEnv: {}, caseMaxActions:40,caseTimeoutMs:600000};

function Json({value}: {value: unknown}) {
  return <pre className="json">{JSON.stringify(value, null, 2)}</pre>;
}

function Status({value}: {value: string}) {
  const labels:Record<string,string>={device:'在线',online:'在线',passed:'通过',completed:'已完成',failed:'失败',blocked:'阻塞',inconclusive:'不确定',offline:'离线',driver_unavailable:'待准备',needs_setup:'待准备'};
  return <span className={`status status-${value}`}><i aria-hidden="true"/>{labels[value]??value}</span>;
}

const platformLabel:Record<string,string>={android:'Android',ios:'iOS',harmony:'HarmonyOS'};
const platformGlyph:Record<string,string>={android:'A',ios:'i',harmony:'H'};

type IconName='workspace'|'plan'|'run'|'explore'|'inspect'|'reports'|'search'|'refresh'|'settings'|'chevron'|'play'|'spark';
function Icon({name,size=16}:{name:IconName;size?:number}) {
  const paths:Record<IconName,React.ReactNode>={
    workspace:<><rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/></>,
    plan:<><path d="M6 3.5h8l4 4V20.5H6z"/><path d="M14 3.5v4h4M9 12h6M9 16h6"/></>,
    run:<><path d="m8 5 11 7-11 7z"/></>,
    explore:<><path d="m12 3 1.7 5.3L19 10l-5.3 1.7L12 17l-1.7-5.3L5 10l5.3-1.7z"/><path d="m19 16 .6 1.4L21 18l-1.4.6L19 20l-.6-1.4L17 18l1.4-.6z"/></>,
    inspect:<><circle cx="10.5" cy="10.5" r="6.5"/><path d="m16 16 5 5"/></>,
    reports:<><path d="M5 20V11M12 20V5M19 20v-8"/></>,
    search:<><circle cx="10.5" cy="10.5" r="6.5"/><path d="m16 16 5 5"/></>,
    refresh:<><path d="M20 11a8 8 0 0 0-14.7-4.3L4 9"/><path d="M4 4v5h5"/><path d="M4 13a8 8 0 0 0 14.7 4.3L20 15"/><path d="M20 20v-5h-5"/></>,
    settings:<><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.7 1.7 0 0 0 .3 1.9l.1.1-1.8 1.8-.1-.1a1.7 1.7 0 0 0-1.9-.3 1.7 1.7 0 0 0-1 1.6v.2h-2.6V20a1.7 1.7 0 0 0-1-1.6 1.7 1.7 0 0 0-1.9.3l-.1.1-1.8-1.8.1-.1A1.7 1.7 0 0 0 8 15a1.7 1.7 0 0 0-1.6-1H6v-2.6h.3A1.7 1.7 0 0 0 8 10a1.7 1.7 0 0 0-.3-1.9l-.1-.1 1.8-1.8.1.1a1.7 1.7 0 0 0 1.9.3 1.7 1.7 0 0 0 1-1.6v-.2H15V5a1.7 1.7 0 0 0 1 1.6 1.7 1.7 0 0 0 1.9-.3l.1-.1 1.8 1.8-.1.1a1.7 1.7 0 0 0-.3 1.9 1.7 1.7 0 0 0 1.6 1h.2V13H21a1.7 1.7 0 0 0-1.6 1z"/></>,
    chevron:<path d="m8 10 4 4 4-4"/>,
    play:<path d="m9 6 9 6-9 6z"/>,
    spark:<><path d="m12 3 1.7 5.3L19 10l-5.3 1.7L12 17l-1.7-5.3L5 10l5.3-1.7z"/><path d="m19 17 .5 1.5L21 19l-1.5.5L19 21l-.5-1.5L17 19l1.5-.5z"/></>,
  };
  return <svg className="ui-icon" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">{paths[name]}</svg>;
}

function RunTimeline({stage,busy,hasPlan,hasDevice}:{stage:number;busy:string;hasPlan:boolean;hasDevice:boolean}) {
  const steps=[
    ['读取冻结方案',hasPlan?'已核对':'等待方案'],
    ['绑定目标设备',hasDevice?'已绑定':'等待设备'],
    ['准备证据范围',stage>=3?'已准备':'待确认'],
    ['执行与回看',stage>=4?'已生成报告':busy||'待运行'],
  ];
  return <section className="run-timeline" aria-label="执行时间线"><div className="run-timeline-heading"><div><span className="section-kicker">LIVE EXECUTION</span><h3>执行时间线</h3></div><span className={`timeline-state ${busy?'running':''}`}><i aria-hidden="true"/>{busy?'进行中':stage>=4?'已完成':'待运行'}</span></div><div className="timeline-list">{steps.map(([label,detail],index)=>{const complete=index+1<stage||stage>=4;const current=!complete&&(index+1===stage||busy&&index+1===Math.min(stage,4));return <div className={`timeline-item ${complete?'complete':''} ${current?'current':''}`} key={label}><span className="timeline-dot" aria-hidden="true"/><div><strong>{label}</strong><small>{detail}</small></div></div>})}</div><small className="timeline-note">时间线只反映当前客户端状态；业务 verdict 以最终报告为准。</small></section>;
}

function App() {
  const loadedProject=useRef(false);
  const [workspace, setWorkspace] = useState<Workspace>();
  const [devices, setDevices] = useState<Device[]>([]);
  const [tab, setTab] = useState<'overview' | 'plan' | 'explore' | 'inspect' | 'run' | 'traffic' | 'reports' | 'settings'>('overview');
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [errorActions,setErrorActions]=useState<Array<{id:string;description:string;automatic:false}>>([]);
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
  const [independentProxy,setIndependentProxy]=useState(false),[clientIp,setClientIp]=useState('');
  const [agentCache,setAgentCache]=useState('');
  const [captureVideo, setCaptureVideo] = useState(false);
  const [runRestartApp, setRunRestartApp] = useState(false);
  const [explorationRestartApp, setExplorationRestartApp] = useState(false);
  const [explorationGoal, setExplorationGoal] = useState('');
  const [explorationId, setExplorationId] = useState('');
  const [freezeTitle, setFreezeTitle] = useState('智能探索回归');
  const [freezeChecks, setFreezeChecks] = useState('[\n  {"id":"foreground","kind":"foreground","description":"目标 App 保持前台","target":"dev.vilox.demo","expected":"dev.vilox.demo"}\n]');
  const [inspector, setInspector] = useState<any>();
  const [recording,setRecording]=useState<any>();
  const [readiness,setReadiness]=useState<any>();
  const readinessEpoch=useRef(0);
  const [suiteConfig,setSuiteConfig]=useState('');
  const [exportDirectory,setExportDirectory]=useState('');
  const [reportQuery,setReportQuery]=useState('');
  const [reportVerdict,setReportVerdict]=useState('all');
  const [commandOpen,setCommandOpen]=useState(false);
  const [commandQuery,setCommandQuery]=useState('');
  const [inspectorTitle, setInspectorTitle] = useState('录制的移动测试');
  const [inspectorElementId, setInspectorElementId] = useState('');
  const [inspectorText, setInspectorText] = useState('');
  const [screenTextConfig,setScreenTextConfig]=useState('{"provider":"apple-vision","languages":["en-US"],"recognitionLevel":"accurate","revision":3,"languageCorrection":false,"minimumTextHeight":0}');
  const [screenTextTimeout,setScreenTextTimeout]=useState(15000);
  const [screenTextQueries,setScreenTextQueries]=useState('');
  const [screenTextMatch,setScreenTextMatch]=useState<'exact'|'contains'>('exact');
  const [screenTextConfidence,setScreenTextConfidence]=useState(0.8);
  const [screenTextWait,setScreenTextWait]=useState(false);
  const [screenTextInterval,setScreenTextInterval]=useState(200);
  const [screenText,setScreenText]=useState<any>();
  const screenTextEpoch=useRef(0);
  const [liveScreen,setLiveScreen]=useState(true);
  const [screenFrame,setScreenFrame]=useState<any>();
  const [screenStatus,setScreenStatus]=useState<import('./screen-preview').ScreenPreviewState>();
  const [screenError,setScreenError]=useState('');
  const [screenWaiting,setScreenWaiting]=useState(false);
  const [inspectorClosePendingId,setInspectorClosePendingId]=useState<string>();
  const [inspectorCloseFailureId,setInspectorCloseFailureId]=useState<string>();
  const inspectorClosePending=Boolean(inspector&&inspectorClosePendingId===inspector.sessionId);
  const inspectorCloseFailed=Boolean(inspector&&inspectorCloseFailureId===inspector.sessionId);
  const preview=useRef<ScreenPreview>(undefined);
  preview.current??=new ScreenPreview({request:input=>call('debug.screen',input),pixels:setScreenFrame,status:setScreenStatus,error:setScreenError,waiting:setScreenWaiting,halted:()=>setLiveScreen(false)});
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
  useEffect(()=>{screenTextEpoch.current++;setScreenText(undefined);},[inspector?.sessionId,liveScreen,tab,screenTextConfig,screenTextTimeout,screenTextQueries,screenTextMatch,screenTextConfidence,screenTextWait,screenTextInterval]);
  useEffect(()=>{
    const onKey=(event:KeyboardEvent)=>{
      if((event.metaKey||event.ctrlKey)&&event.key.toLowerCase()==='k'){event.preventDefault();setCommandOpen(true);}
      if(event.key==='Escape')setCommandOpen(false);
    };
    window.addEventListener('keydown',onKey);return()=>window.removeEventListener('keydown',onKey);
  },[]);
  const run = async (label: string, task: () => Promise<unknown>,outputKind?:'plan'|'explore'|'run') => {
    setBusy(label); setError('');setErrorActions([]);setNotice('');
    try { const value = await task(); if(outputKind)setOutput({kind:outputKind,value});else setNotice(label+'完成'+(value&&typeof value==='object'&&'directory'in value?'：'+String(value.directory):'')); await refresh(); return value; }
    catch (error) { setError(error instanceof Error ? error.message : String(error));const actions=(error as {nextActions?:unknown})?.nextActions;setErrorActions(Array.isArray(actions)?actions.filter(action=>action?.automatic===false&&typeof action.id==='string'&&typeof action.description==='string'):[]); }
    finally { setBusy(''); }
  };
  const readyDevices = useMemo(() => devices.filter(device => device.status === 'device'), [devices]);
  const projectDevices = readyDevices.filter(device => device.platform === project.platform);
  const projectDeviceId = projectDevices.some(device => device.id === deviceId) ? deviceId : '';
  useEffect(()=>{readinessEpoch.current++;setReadiness(undefined);},[project.platform,projectDeviceId]);
  const plannedRuns=workspace?.plans.filter(plan=>plan.cases.every((testCase:any)=>testCase.mode!=='code'))??[];
  const selectedPlan = plannedRuns.find((candidate: any) => candidate.id === planId);
  const runDevices = readyDevices.filter(device => !selectedPlan || device.platform === selectedPlan.project.platform);
  const runScenarios = workspace?.scenarios.filter((scenario: any) => !selectedPlan || scenario.projectId === selectedPlan.projectId) ?? [];

  const pickSource = async () => {
    const selected = await window.viloxDesktop?.chooseFile('source');
    if (selected && !sourcePaths.includes(selected)) setSourcePaths([...sourcePaths, selected]);
  };
  const importRequest = async () => {
    const selected = await window.viloxDesktop?.chooseFile('request');
    if (selected) await run('导入方案', () => call('plan.file', {path: selected}));
  };
  const saveProject = () => run('保存项目', () => call('project.save', ProjectInputSchema.parse(project)));
  const createPlan = () => run('生成方案', async () => {
    const sourceIds: string[] = [];
    for (const path of sourcePaths) sourceIds.push((await call<{sourceId: string}>('source.import', {path})).sourceId);
    const plan=await call<any>('plan.create', {project:ProjectInputSchema.parse(project), request: {projectId: project.id, title, goal, constraints: [], sourceIds,...(explicitCases.trim()?{cases:JSON.parse(explicitCases)}:{})}});setPlanId(plan.id);return plan;
  },'plan');
  const admitScenario = () => run('离线检查 Mock', () => call('scenario.admit',{planId,scenarioId}),'run');
  const execute = () => run('执行测试', async () => {let runtimeBindingId:string|undefined;if(captureNetwork&&independentProxy){const proxy:any=await call('proxy.status');if(proxy.state!=='ready'||!proxy.reachable)throw Error('独立代理尚未就绪，请在总览检查。');if(!clientIp)throw Error('填写这台手机当前的实际网络 IP，用于隔离本次流量。');const binding:any=await call('runtime.bind',{planId,deviceId,networkRoute:{mode:'app-proxy',host:'auto',port:Number(proxy.proxy.split(':').at(-1)),clientIp,service:{kind:'existing',workerId:proxy.workerId,storePath:proxy.root+'/store'}}});runtimeBindingId=binding.id;}return call('run.execute', {planId, deviceId,runtimeBindingId,scenarioId: runScenarios.some(scenario => scenario.id === scenarioId) ? scenarioId : undefined, captureNetwork, captureVideo, restartApp: runRestartApp,agentCache:agentCache||undefined});},'run');
  const explore = () => run('智能探索', async () => {
    await call('project.save', ProjectInputSchema.parse(project));
    const value = await call<any>('exploration.execute', {projectId: project.id, deviceId: projectDeviceId, goal: explorationGoal, constraints: [], maxDecisions: 12, maxActions: 20, timeoutMs: 120000, restartApp: explorationRestartApp});
    setExplorationId(value.id);
    return value;
  },'explore');
  const freeze = () => run('冻结探索', () => call('exploration.freeze', {explorationId, title: freezeTitle, checks: JSON.parse(freezeChecks), sourceIds: []}),'explore');
  const startInspector = () => run('启动检查器', async () => {
    const value = await call<any>('inspector.start', {deviceId: projectDeviceId, appId: project.appId, restartApp: false, title: inspectorTitle});
    setRecording(undefined);acceptInspector(value);setLiveScreen(true);setScreenFrame(undefined);setInspectorCloseFailureId(undefined);setInspectorElementId(value.candidates[0]?.elementId ?? ''); return value;
  });
  const inspectAct = (command: any) => run('执行并录制', async () => {
    setScreenText(undefined);
    const value = await call<any>('inspector.act', {sessionId: inspector.sessionId, command});
    acceptInspector(value);
    setInspectorElementId(current => value.candidates.some((candidate: any) => candidate.elementId === current) ? current : (value.candidates[0]?.elementId ?? ''));
    return value;
  });
  const observeInspector = () => run('刷新观察', async () => {
    setScreenText(undefined);
    const value = await call<any>('inspector.observe', {sessionId: inspector.sessionId, screenshot: false, tree: true}); acceptInspector(value); return value;
  });
  const readScreenText=()=>run('读取屏幕文字',async()=>{
    const epoch=++screenTextEpoch.current;setScreenText(undefined);
    const queries=screenTextQueries.split('\n').filter(text=>text.length>0).map(text=>({text,match:screenTextMatch,minConfidence:screenTextConfidence}));
    if(screenTextWait&&!queries.length)throw new Error('请先填写要等待的文字条件。');
    const value=await call<any>('debug.screen-text',{sessionId:inspector.sessionId,config:JSON.parse(screenTextConfig),timeoutMs:screenTextTimeout,...(queries.length?{queries,...(screenTextWait?{pollIntervalMs:screenTextInterval}:{})}: {})});
    if(epoch===screenTextEpoch.current)setScreenText(value);return value;
  });
  const closeInspector = () => run('关闭检查器', async () => {
    const sessionId=inspector.sessionId;setInspectorClosePendingId(sessionId);setInspectorCloseFailureId(current=>current===sessionId?undefined:current);setLiveScreen(false);
    try{
      const value=await preview.current!.closeSession(sessionId,()=>call<any>('inspector.close',{sessionId}));
      setRecording(value.recording);setInspector(undefined);setScreenFrame(undefined);setInspectorElementId('');return value;
    }catch(error){setInspectorCloseFailureId(sessionId);throw error;}
    finally{setInspectorClosePendingId(current=>current===sessionId?undefined:current);}
  });
  const setScreenPaused=(paused:boolean)=>{if(!inspector)return;screenTextEpoch.current++;setScreenText(undefined);setLiveScreen(!paused);void preview.current!.configure(inspector.sessionId,!paused&&tab==='inspect');};
  const currentRecording=inspector??recording;
  const downloadRecording=()=>{if(!currentRecording)return;const blob=new Blob([currentRecording.generatedCode],{type:'text/plain'}),url=URL.createObjectURL(blob),link=document.createElement('a');link.href=url;link.download=`${currentRecording.recordingId??currentRecording.id}.vilox.ts`;link.click();setTimeout(()=>URL.revokeObjectURL(url),0);};
  const runRecording=()=>run('运行录制用例',()=>call('recording.run',{id:recording.id,deviceId:projectDeviceId,project:ProjectInputSchema.parse(project)}),'run');
  const runSuite=()=>run('运行代码测试',()=>call('suite.execute',{config:suiteConfig,selection:{agentCache:agentCache||undefined}}),'run');
  const exportSelectedReport=()=>run('导出报告',()=>call('report.export',{id:(output?.value as any)?.id,directory:exportDirectory}));
  const showReport=async(id:string)=>{await run('读取报告',async()=>{const report=await call('report.get',{id});setOutput({kind:'report',value:report});setTab('reports');return report;});};
  const filteredReports=useMemo(()=> (workspace?.reports??[]).filter((report:any)=>{
    const matchesVerdict=reportVerdict==='all'||report.verdict===reportVerdict;
    const needle=reportQuery.trim().toLowerCase();
    return matchesVerdict&&(!needle||`${report.id} ${report.projectId??''} ${report.planId??''} ${report.acceptance?.status??''}`.toLowerCase().includes(needle));
  }),[workspace?.reports,reportQuery,reportVerdict]);
  const selectedCandidate = inspector?.candidates.find((candidate: any) => candidate.elementId === inspectorElementId);
  const inspectorOwner=workspace?.debugSessions.find(session=>session.id===inspector?.sessionId);
  const pendingInspectorBatch=inspectorOwner?.pendingBatch;
  const inspectorActionsBlocked=Boolean(busy||inspectorClosePending||inspectorCloseFailed||inspector?.requiresObservation||inspectorOwner?.outcomeUnknown||pendingInspectorBatch);
  const runStage = output?.kind === 'run' ? 4 : selectedPlan && deviceId ? 3 : selectedPlan ? 2 : 1;
  const runOutput = output?.kind === 'run' && output.value && typeof output.value === 'object' ? output.value as any : undefined;
  const tabMeta={
    overview:{eyebrow:'WORKSPACE',title:'工作台',description:'从准备到运行，再到证据回看。'},
    plan:{eyebrow:'PLAN',title:'测试方案',description:'冻结 App、来源、检查和运行义务。'},
    explore:{eyebrow:'EXPLORE',title:'智能探索',description:'探索是路径发现，人工复核后才会成为回归。'},
    inspect:{eyebrow:'INSPECT',title:'检查器',description:'观察当前 App，执行受保护动作并生成稳定代码。'},
    run:{eyebrow:'RUN',title:'运行中心',description:'选择冻结方案、设备和证据范围，开始一次有边界的运行。'},
    traffic:{eyebrow:'TRAFFIC',title:'抓包工作台',description:'独立管理代理、Flow、Draft Rule 和 Mock 激活。'},
    reports:{eyebrow:'REVIEW',title:'证据报告',description:'按 verdict、业务目的和清理证明回看结果。'},
    settings:{eyebrow:'SETTINGS',title:'系统设置',description:'管理工作区、服务连接和桌面交互偏好。'},
  }[tab];
  const commandItems:[string,string,IconName][]=[['工作台','overview','workspace'],['测试方案','plan','plan'],['运行中心','run','run'],['智能探索','explore','explore'],['检查器','inspect','inspect'],['抓包工作台','traffic','reports'],['证据报告','reports','reports'],['系统设置','settings','settings']];
  const visibleCommands=commandItems.filter(([label])=>label.toLowerCase().includes(commandQuery.trim().toLowerCase())||!commandQuery.trim());

  return <div className="studio-shell">
    <aside className="studio-sidebar">
      <div className="studio-brand"><img className="studio-mark" src="./vilox-icon.png" alt=""/><div><strong>Vilox</strong><small>移动测试工作台</small></div></div>
      <div className="studio-project"><span className="studio-project-label">PROJECT</span><div><strong>{project.name||'未选择项目'}</strong><small>{project.appId||'先配置 App'}</small></div><b aria-hidden="true">⌄</b></div>
      <nav className="studio-nav">
        <span className="studio-nav-label">工作台</span>
        {([['overview','工作台','workspace'],['plan','方案','plan'],['run','运行','run']] as const).map(([key,label,icon])=><button type="button" key={key} className={tab===key?'active':''} onClick={()=>setTab(key)}><b aria-hidden="true"><Icon name={icon}/></b><span>{label}</span>{key==='run'&&workspace?.activeOperations.length?<em>{workspace.activeOperations.length}</em>:null}</button>)}
        <span className="studio-nav-label">工具</span>
        {([['explore','探索','explore'],['inspect','检查器','inspect'],['traffic','抓包','reports'],['reports','报告','reports'],['settings','设置','settings']] as const).map(([key,label,icon])=><button type="button" key={key} className={tab===key?'active':''} onClick={()=>setTab(key)}><b aria-hidden="true"><Icon name={icon}/></b><span>{label}</span></button>)}
      </nav>
      <div className="studio-sidebar-footer"><div className="studio-service"><i aria-hidden="true"/><div><strong>Service 在线</strong><small>API {workspace?.product.apiVersion ?? '—'} · {project.profileId ?? 'Wright Core'}</small></div></div><button type="button" className="studio-settings" onClick={()=>setTab('settings')}><Icon name="settings" size={13}/><span>系统设置</span><kbd>⌘</kbd></button></div>
    </aside>
    <div className="studio-main">
      <header className="studio-topbar"><div className="studio-breadcrumb"><span>{tabMeta.eyebrow}</span><strong>{tabMeta.title}</strong><small>{tabMeta.description}</small></div><div className="studio-actions"><button type="button" className="command-trigger" onClick={()=>setCommandOpen(true)}><Icon name="search" size={14}/><kbd>⌘ K</kbd><span>查找页面、方案和设备</span></button><label className="project-picker"><span>项目</span><select value={workspace?.projects.some(p=>p.id===project.id)?project.id:''} onChange={event=>{const selected=workspace?.projects.find(p=>p.id===event.target.value);if(selected)setProject(toProjectInput(selected));else setProject({...initialProject,id:'',name:'',appId:''});}}><option value="">新建项目</option>{workspace?.projects.map(item=><option key={item.id} value={item.id}>{item.name} · {platformLabel[item.platform]??item.platform}</option>)}</select></label><button className="icon-button" type="button" aria-label="刷新工作区" onClick={() => run('刷新', refresh)}><Icon name="refresh" size={16}/></button><button className="topbar-run" type="button" onClick={()=>setTab('run')}><Icon name="play" size={14}/>运行 <span>⌘ ↵</span></button></div></header>
      <div className="studio-context"><span className="studio-context-app"><i className={`platform-dot ${project.platform}`} aria-hidden="true">{platformGlyph[project.platform]??'·'}</i><strong>{project.appId||'未配置 App'}</strong><small>{platformLabel[project.platform]??project.platform} · {project.profileId??'Wright Core'}</small></span><span className="studio-context-device"><b>目标设备</b>{projectDeviceId?devices.find(item=>item.id===projectDeviceId)?.name??projectDeviceId:'尚未选择'}</span><span className="studio-context-status"><i aria-hidden="true"/>{workspace?.activeOperations.length?`${workspace.activeOperations.length} 个任务进行中`:'工作区就绪'}</span></div>
      {commandOpen&&<div className="command-overlay" role="presentation" onMouseDown={event=>{if(event.target===event.currentTarget)setCommandOpen(false);}}><section className="command-dialog" role="dialog" aria-modal="true" aria-label="命令面板"><div className="command-search"><Icon name="search" size={16}/><input autoFocus value={commandQuery} onChange={event=>setCommandQuery(event.target.value)} placeholder="查找页面、方案和设备"/><kbd>ESC</kbd></div><div className="command-list">{visibleCommands.map(([label,key,icon])=><button type="button" key={key} onClick={()=>{setTab(key as typeof tab);setCommandOpen(false);setCommandQuery('');}}><Icon name={icon} size={16}/><span>{label}</span><small>{tabMeta && key===tab ? '当前页面' : '打开页面'}</small></button>)}{visibleCommands.length===0&&<div className="command-empty">没有匹配的页面</div>}</div></section></div>}
      <main className="studio-page">
      {workspace&&<Operations state={workspace} onChanged={refresh}/>}
      {busy && <div className="notice">{busy}…</div>}
      {notice&&<div className="notice" role="status">{notice}</div>}
      {error && <div className="error" role="alert">{error}{errorActions.length>0&&<ul>{errorActions.map(action=><li key={action.id}>{action.description}</li>)}</ul>}</div>}

      {tab === 'overview' && <>
        <section className="workspace-focus"><div className="focus-copy"><span className="section-kicker">CURRENT WORKSPACE</span><h2>{project.name||'选择一个项目'}</h2><p>{project.appId?`${project.appId} · ${platformLabel[project.platform]??project.platform} · ${plannedRuns.length} 个可运行方案`:'选择一个项目，或在方案页创建 App 和平台。'}</p></div><div className="focus-actions"><button type="button" className="primary-action" onClick={()=>setTab('run')}>开始运行 <span>⌘ ↵</span></button><button type="button" className="secondary-action" onClick={()=>setTab('explore')}>探索路径</button></div></section>
        <section className="summary-line"><div><span>方案</span><strong>{plannedRuns.length}</strong></div><div><span>运行</span><strong>{workspace?.attempts.length??0}</strong></div><div><span>报告</span><strong>{workspace?.reports.length??0}</strong></div><div className="summary-health"><i aria-hidden="true"/><span>{readyDevices.length} 台设备在线</span><button type="button" onClick={()=>document.getElementById('device-readiness')?.scrollIntoView({behavior:'smooth'})}>查看准备</button></div></section>
        <section className="section-heading"><div><span className="section-kicker">TARGETS</span><h2>目标设备</h2><p>只把已核验的设备交给 Run；离线、待准备和不确定状态会明确停在这里。</p></div><button type="button" className="text-action" onClick={()=>document.getElementById('device-readiness')?.scrollIntoView({behavior:'smooth'})}>管理设备 <span>→</span></button></section>
        <section className="device-grid workbench-devices">{devices.map(device => <article className={`device-card ${device.status}`} key={device.id}><div className="device-card-head"><span className={`platform-mark ${device.platform}`} aria-hidden="true">{platformGlyph[device.platform]??'·'}</span><Status value={device.status}/></div><strong>{device.name}</strong><small className="device-id">{device.id}</small><div className="device-meta"><span>{platformLabel[device.platform]??device.platform}</span><span>{device.kind}{device.osVersion?` · ${device.osVersion}`:''}</span></div><div className="device-card-footer"><button type="button" className="card-link" onClick={()=>{setDeviceId(device.id);setTab('run')}}>{device.status==='device'?'选择运行':'查看状态'} <span>→</span></button></div></article>)}</section>
        <section id="device-readiness" className="panel readiness-panel"><div className="panel-title"><div><span className="section-kicker">READINESS</span><h2>使用准备</h2></div><span>精确设备诊断，不自动创建通道</span></div><p>把“能看到手机”与“可以安全执行”分开。检查结果只针对你选择的设备和当前平台。</p><label>诊断设备<select value={projectDeviceId} onChange={event => setDeviceId(event.target.value)}><option value="">只看当前平台库存</option>{projectDevices.map(device=><option key={device.id} value={device.id}>{device.name} · {device.id}</option>)}</select></label><button type="button" className="secondary" disabled={Boolean(busy)||Boolean(workspace?.activeOperations.length)} onClick={()=>run('检查使用准备',async()=>{const epoch=++readinessEpoch.current;setReadiness(undefined);const value=await call('doctor',{deviceId:projectDeviceId||undefined,platform:project.platform});if(epoch===readinessEpoch.current)setReadiness(value);return value;})}>检查环境</button>{readiness&&<div className="readiness-result"><strong>{readiness.devices?.some((entry:any)=>entry.readiness==='blocked')?'需要处理':'准备事实已读回'}</strong><span>诊断耗时 {(readiness.timings.totalMs/1000).toFixed(2)} 秒</span></div>}{readiness?.devices?.filter((entry:any)=>entry.device.platform===project.platform).map((entry:any)=><details key={entry.device.id}><summary>{entry.device.name} · {entry.readiness==='blocked'?'存在阻塞':'原生运行待验证'}</summary>{entry.checks.map((check:any)=><p key={check.name}>{check.name} · {check.status}：{check.detail}</p>)}<ul>{entry.nextActions?.map((action:any)=><li key={action.id}>{action.description}</li>)}</ul></details>)}</section>
        <DeviceCenter deviceId={projectDeviceId} platform={project.platform}/>
        <section className="panel activity-panel"><div className="panel-title"><div><span className="section-kicker">ACTIVITY</span><h2>最近活动</h2></div><button type="button" className="text-action" onClick={()=>setTab('reports')}>查看全部 <span>→</span></button></div><div className="activity-list">{workspace?.attempts.slice(0,8).map((attempt:any)=><div className="activity-row" key={attempt.id}><span className={`activity-dot ${attempt.verdict}`} aria-hidden="true"/><div><strong>{attempt.id}</strong><small>{platformLabel[attempt.device.platform]??attempt.device.platform} · {attempt.device.name??attempt.device.id} · {new Date(attempt.startedAt).toLocaleString()}</small></div><Status value={attempt.verdict}/><span className="activity-cleanup">{attempt.cleanup==='complete'?'已清理':'需处理'}</span></div>)}</div></section>
        <section className="panel activity-panel local-matrix-panel"><div className="panel-title"><div><span className="section-kicker">LOCAL MATRIX</span><h2>本地设备矩阵</h2></div><span>同一 Service · 独立设备证据</span></div>{workspace?.batches?.length?<div className="matrix-list">{workspace.batches.slice(0,6).map((batch:any)=><article className="matrix-card" key={batch.id}><div><strong>{batch.id}</strong><small>{batch.phase??batch.status} · {batch.reports?.length??0} 个报告 · {batch.unexecuted?.length??0} 个未执行</small></div><Status value={batch.status==='running'?'inconclusive':batch.verdict??batch.status}/><span>{batch.cleanup?.status==='complete'?'已清理':batch.cleanup?.status??'清理待核对'}</span></article>)}</div>:<p className="empty-inline">运行批量方案后，这里会显示每台本地设备的执行和清理状态。</p>}</section>
      </>}

      {tab === 'traffic' && <div className="surface-page traffic-page"><section className="page-banner"><div><span className="section-kicker">CAPTURE CONTROL PLANE</span><h2>抓包工作台</h2><p>代理、证书、Flow、Draft Rule 和 Mock 激活在这里统一管理。</p></div><span className="banner-mark">05</span></section><ProxyAddress scenarios={workspace?.scenarios??[]}/></div>}

      {tab === 'plan' && <div className="surface-page plan-page"><section className="page-banner"><div><span className="section-kicker">PLAN BUILDER</span><h2>把诉求冻结成可执行方案</h2><p>项目身份、来源、模型和检查在这里一次确定；冻结以后，运行不会偷偷改变它。</p></div><span className="banner-mark">01</span></section><div className="two-col">
        <section className="panel form"><div className="panel-title"><h2>项目</h2><span>保存用于新方案；已有方案保留冻结配置</span></div>
          <label>项目 ID<input value={project.id} onChange={event => setProject({...project, id: event.target.value})}/></label>
          <label>名称<input value={project.name} onChange={event => setProject({...project, name: event.target.value})}/></label>
          <label>App ID<input value={project.appId} onChange={event => setProject({...project, appId: event.target.value})}/></label>
          <label>平台<select value={project.platform} onChange={event => setProject({...project, platform: event.target.value})}><option value="android">Android</option><option value="ios">iOS</option><option value="harmony">Harmony</option></select></label>
          <label>业务 Profile<select value={project.profileId ?? ''} onChange={event => {const next={...project};if(event.target.value)next.profileId=event.target.value;else delete next.profileId;setProject(next);}}><option value="">无（ViloxWright 通用测试）</option>{(workspace?.product.profiles ?? []).map(profile => <option key={profile.id} value={profile.id}>{profile.name}</option>)}</select></label>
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
          <label><input type="checkbox" checked={Boolean(project.perception)} onChange={event=>setProject({...project,perception:event.target.checked?{nativeTimeoutMs:1200,ocr:{config:{provider:'apple-vision',languages:['zh-Hans','en-US'],recognitionLevel:'accurate',revision:3,languageCorrection:false,minimumTextHeight:0},minConfidence:0.8}}:undefined})}/>原生文字定位不足时补 OCR（当前为 Android＋Mac）</label>
          <small>仅补充明确的完整文字目标；资源 ID、角色、范围与计数检查保持原语义。配置保存在新冻结方案中。</small>
          <div className="actions"><button onClick={saveProject}>保存项目</button></div>
        </section>
        <section className="panel form"><div className="panel-title"><h2>测试诉求</h2><span>明确的用例可直接冻结；自然语言需配置模型</span></div>
          <label>方案标题<input value={title} onChange={event => setTitle(event.target.value)}/></label>
          <label>目标<textarea rows={7} value={goal} onChange={event => setGoal(event.target.value)} placeholder="说明用户流程、触发条件、预期界面或业务结果"/></label>
          <details><summary>明确用例 JSON（可选，无需模型）</summary><label>用例数组<textarea rows={8} value={explicitCases} onChange={event=>setExplicitCases(event.target.value)} placeholder='[{"id":"foreground","title":"App 前台","goal":"验证目标 App","steps":[{"id":"observe","title":"观察","action":{"type":"observe"}}],"checks":[{"id":"app","kind":"foreground","description":"App 保持前台","target":"dev.vilox.demo","expected":"dev.vilox.demo"}]}]'/></label></details>
          <div className="source-list">{sourcePaths.map(source => <span key={source}>{source}<button onClick={() => setSourcePaths(sourcePaths.filter(item => item !== source))}>×</button></span>)}</div>
          {window.viloxDesktop && <div className="inline-actions"><button className="secondary" onClick={pickSource}>添加 XMind / Word / 表格</button><button className="secondary" onClick={importRequest}>导入明确用例 JSON</button></div>}
          <div className="actions"><button disabled={!goal.trim()||(!(project.modelRoles?.planner??project.model)&&!explicitCases.trim())} onClick={createPlan}>生成并冻结方案</button></div>
        </section>
      </div><section className="panel form"><label>已保存方案<select value={planId} onChange={event=>{setPlanId(event.target.value);const plan=plannedRuns.find(item=>item.id===event.target.value);if(plan)setOutput({kind:'plan',value:plan});}}><option value="">选择方案</option>{plannedRuns.map(plan=><option key={plan.id} value={plan.id}>{plan.title} · {plan.project.platform}</option>)}</select></label><p>项目更新后若要采用新配置，请生成新方案。当前方案的目标、检查和项目配置保持冻结。</p></section>{output?.kind === 'plan' && <section className="panel"><div className="panel-title"><h2>已冻结方案</h2><span>运行前可复核步骤、检查、来源和未解决项</span></div><Json value={output.value}/></section>}</div>}

      {tab === 'explore' && <div className="surface-page explore-page"><section className="page-banner"><div><span className="section-kicker">MODEL-GUIDED</span><h2>探索路径，不代替验收</h2><p>让模型寻找动作路径，再由你冻结明确检查。探索结果永远和业务 verdict 分开。</p></div><span className="banner-mark">02</span></section><div className="two-col">
        <section className="panel form"><div className="panel-title"><h2>模型受控探索</h2><span>模型只能选择语义动作，不能写测试 verdict</span></div>
          <label>设备<select value={projectDeviceId} onChange={event => setDeviceId(event.target.value)}><option value="">请选择同平台设备</option>{projectDevices.map(device => <option key={device.id} value={device.id}>{device.name} · {device.platform}</option>)}</select></label>
          <label>探索目标<textarea rows={8} value={explorationGoal} onChange={event => setExplorationGoal(event.target.value)} placeholder="例如：进入搜索页，搜索关键词并找到结果列表；不要执行账号或外部副作用操作"/></label>
          <label className="check"><input type="checkbox" checked={explorationRestartApp} onChange={event => setExplorationRestartApp(event.target.checked)}/>冷启动：重启 App（默认复用现有进程，未运行时启动）</label>
          <div className="actions"><button disabled={!(project.modelRoles?.actor??project.model) || !projectDeviceId || !explorationGoal.trim()} onClick={explore}>开始智能探索</button></div>
        </section>
        <section className="panel form"><div className="panel-title"><h2>冻结为回归方案</h2><span>必须提供明确人工复核过的检查，探索完成不等于通过</span></div>
          <label>Exploration ID<input value={explorationId} onChange={event => setExplorationId(event.target.value)}/></label>
          <label>方案标题<input value={freezeTitle} onChange={event => setFreezeTitle(event.target.value)}/></label>
          <label>冻结检查 JSON<textarea rows={10} value={freezeChecks} onChange={event => setFreezeChecks(event.target.value)}/></label>
          <div className="actions"><button disabled={!explorationId || !freezeTitle.trim()} onClick={freeze}>冻结 TestPlan</button></div>
          {output?.kind === 'explore' && <Json value={output.value}/>}
        </section>
      </div></div>}

      {tab === 'inspect' && <div className="surface-page inspector-page two-col inspector-layout">
        <section className="panel form"><div className="panel-title"><h2>实时检查器</h2><span>元素 ID 只绑定当前观察，生成代码使用稳定 Locator</span></div>
          {!inspector && <>
            {workspace?.debugSessions.filter(session=>session.mode==='inspector').map(session=><button className="secondary" key={session.id} onClick={()=>run('恢复检查器',async()=>{const state=await call('inspector.observe',{sessionId:session.id});acceptInspector(state);return state;})}>继续 {session.appId} 的录制</button>)}
            <label>设备<select value={projectDeviceId} onChange={event => setDeviceId(event.target.value)}><option value="">请选择同平台设备</option>{projectDevices.map(device => <option key={device.id} value={device.id}>{device.name} · {device.platform}</option>)}</select></label>
            <label>App ID<input value={project.appId} onChange={event => setProject({...project, appId: event.target.value})}/></label>
            <label>测试标题<input value={inspectorTitle} onChange={event => setInspectorTitle(event.target.value)}/></label>
            <div className="actions"><button disabled={!projectDeviceId || !project.appId || !inspectorTitle.trim()} onClick={startInspector}>启动检查器</button></div>
          </>}
          {inspector && <><div className="inspector-workspace"><section className="inspector-screen-pane">
            {inspector.requiresObservation && <div className="notice">动作已经完成，但后续观察失败。刷新观察后才能继续操作。</div>}
            {pendingInspectorBatch&&<div className="notice">批次仍持有设备，等待在途操作结束。已发出 {pendingInspectorBatch.dispatchedSteps}，已结束 {pendingInspectorBatch.settledSteps}，已录制 {pendingInspectorBatch.recordedSteps}。请等待后核对已完成步骤。</div>}
            {inspectorOwner?.outcomeUnknown&&<div className="notice">上次动作结果未知，请核对设备并关闭此会话，避免重复执行。</div>}
            {inspectorCloseFailed&&<div className="notice">关闭未完成，预览保持暂停。请重试关闭以完成资源清理。</div>}
            <div className="screen-toolbar"><strong>设备实时屏幕</strong><span>{screenStatus?.source??'按当前平台能力连接'}{screenStatus?.quality?.skippedFrames?` · 预览跳过 ${screenStatus.quality.skippedFrames} 帧`:''}</span><button className="secondary" disabled={inspectorClosePending||inspectorCloseFailed} onClick={()=>setScreenPaused(liveScreen)}>{liveScreen?'暂停':'恢复'}</button></div>
            {liveScreen&&screenStatus?.activity&&<div className="notice" role="status">{screenStatus.activity.cleanupPending?'屏幕清理待确认':screenStatus.activity.outcomeUnknown?'操作结果未知，后续输入已阻止':screenStatus.activity.pendingWork?`设备工作进行中${screenStatus.activity.batch?.inFlight?`：${({queued:'排队中',observation:'正在读取界面',action:'正在执行操作',post_action_observation:'正在核对操作结果',recording:'正在录制'} as Record<string,string>)[screenStatus.activity.batch.inFlight.stage]??'正在处理'}`:''}`:screenStatus.activity.requiresObservation?'等待新观察后才能操作':'设备会话空闲'}。画面接收与业务验收分别记录。</div>}
            {screenError&&<div className="notice">实时画面暂不可用：{screenError}。语义检查器仍可继续。</div>}
            {liveScreen&&screenWaiting&&<div className="notice" role="status">等待新帧{screenFrame?.frame?'；下方显示最近一次接收的画面':'。尚未收到画面'}。</div>}
            {!liveScreen&&<div className="empty">实时屏幕已暂停，画面已清除。</div>}
            {liveScreen&&screenFrame?.frame&&<div className="live-screen"><img className="inspector-shot" src={`data:${screenFrame.frame.mimeType};base64,${screenFrame.frame.screenshot}`} alt="当前设备屏幕"/>{screenFrame?.frame&&<svg className="screen-gestures" viewBox={`0 0 ${screenFrame.frame.viewport.width} ${screenFrame.frame.viewport.height}`} preserveAspectRatio="none" aria-hidden="true">{screenFrame.events?.filter((event:any)=>Date.now()-Date.parse(event.at)<1800).map((event:any)=>event.kind==='tap'?<circle key={event.id} className="screen-tap" cx={event.point.x} cy={event.point.y} r="12"/>:<g key={event.id} className="screen-drag"><line x1={event.from.x} y1={event.from.y} x2={event.to.x} y2={event.to.y}/><circle cx={event.to.x} cy={event.to.y} r="9"/></g>)}</svg>}</div>}
            </section><section className="inspector-elements-pane"><label>语义元素<select value={inspectorElementId} onChange={event => setInspectorElementId(event.target.value)}>{inspector.candidates.map((candidate: any) => <option key={candidate.elementId} value={candidate.elementId}>{candidate.role ?? candidate.className} · {candidate.text || candidate.description || candidate.resourceId || candidate.elementId}</option>)}</select></label>
            <details><summary>读取屏幕文字（OCR）</summary>
              <p>屏幕文字由当前 Mac 的 Apple Vision 识别，使用同一帧证据。其他平台和宿主能力按实际支持范围显示。</p>
              <label>识别语言<select value={JSON.parse(screenTextConfig).languages.join(',')} onChange={event=>setScreenTextConfig(JSON.stringify({...JSON.parse(screenTextConfig),languages:event.target.value.split(',')}))}><option value="en-US">英文</option><option value="zh-Hans,en-US">简体中文与英文</option><option value="zh-Hant,en-US">繁体中文与英文</option></select></label>
              <label>识别模式<select value={JSON.parse(screenTextConfig).recognitionLevel} onChange={event=>setScreenTextConfig(JSON.stringify({...JSON.parse(screenTextConfig),recognitionLevel:event.target.value}))}><option value="accurate">准确</option><option value="fast">快速</option></select></label>
              <label>最长耗时（毫秒）<input type="number" min={100} max={60000} value={screenTextTimeout} onChange={event=>setScreenTextTimeout(Number(event.target.value))}/></label>
              <label>文字条件（可选，每行一条，同一帧匹配）<textarea rows={3} value={screenTextQueries} onChange={event=>setScreenTextQueries(event.target.value)}/></label>
              <label>匹配方式<select value={screenTextMatch} onChange={event=>setScreenTextMatch(event.target.value as 'exact'|'contains')}><option value="exact">完整文字相同</option><option value="contains">包含文字</option></select></label>
              <label>最低置信度<input type="number" min={0} max={1} step={0.05} value={screenTextConfidence} onChange={event=>setScreenTextConfidence(Number(event.target.value))}/></label>
              <label><input type="checkbox" checked={screenTextWait} onChange={event=>setScreenTextWait(event.target.checked)}/>等待全部文字出现，命中立即返回</label>
              {screenTextWait&&<label>未命中后的检查间隔（毫秒）<input type="number" min={100} max={10000} value={screenTextInterval} onChange={event=>setScreenTextInterval(Number(event.target.value))}/></label>}
              <button className="secondary" disabled={Boolean(busy)||!liveScreen||inspectorClosePending||inspectorCloseFailed||Boolean(pendingInspectorBatch)} onClick={readScreenText}>{screenTextWait?'等待文字条件':'读取当前屏幕文字'}</button>
              {liveScreen&&screenText?.sessionId===inspector.sessionId&&<>
                <p>采集于 {screenText.result.capture.captureEndedAt} · {screenText.result.status} · {screenText.result.lines.length} 行</p>
                {screenText.conditions&&<><p>{screenText.conditions.status==='matched'?'全部文字在同一帧匹配':'尚未建立全部文字证据'} · {screenText.conditions.attempts} 次识别 · {(screenText.conditions.timings.totalMs/1000).toFixed(2)} 秒</p><p>采集 {(screenText.conditions.timings.captureMs/1000).toFixed(2)} 秒 · 识别 {(screenText.conditions.timings.recognitionMs/1000).toFixed(2)} 秒 · 清理 {(screenText.conditions.timings.cleanupMs/1000).toFixed(2)} 秒</p></>}
                {screenText.result.issue&&<div className="notice">{screenText.result.issue.code} · {screenText.result.issue.nextAction}</div>}
                <div className="live-screen"><img className="inspector-shot" src={`data:image/png;base64,${screenText.observation.screenshot}`} alt="文字识别的原始屏幕"/><svg className="screen-text-boxes" viewBox={`0 0 ${screenText.result.pixelWidth} ${screenText.result.pixelHeight}`} preserveAspectRatio="none" aria-hidden="true">{screenText.result.lines.map((line:any)=><rect key={line.id} x={line.bounds.x} y={line.bounds.y} width={line.bounds.width} height={line.bounds.height}/>)}</svg></div>
                <table><thead><tr><th>文字</th><th>置信度</th><th>范围</th></tr></thead><tbody>{screenText.result.lines.map((line:any)=><tr key={line.id}><td>{line.text}</td><td>{(line.confidence*100).toFixed(1)}%</td><td>{line.readonlyOnly?'边缘截断 · 只读':'完整文字框'}</td></tr>)}</tbody></table>
              </>}
              <small>OCR 是截图上的文字证据，不表示完整原生树；没有识别到文字也不能证明页面为空。</small>
            </details>
            {selectedCandidate && <div className="candidate-meta"><b>{selectedCandidate.locatorCode}</b><span>{selectedCandidate.elementId} · [{selectedCandidate.bounds.join(', ')}]</span></div>}</section><section className="inspector-action-pane">
            {currentRecording?.generatedCode&&<pre className="json inspector-code-preview">{currentRecording.generatedCode}</pre>}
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
            <div className="actions"><button disabled={Boolean(busy)||inspectorClosePending} onClick={closeInspector}>{inspectorCloseFailed?'重试关闭':'完成并关闭'}</button></div></section></div></>}
        </section>
        <section className="panel form"><div className="panel-title"><h2>录制成果</h2><span>{currentRecording?.recordedSteps ?? 0} 个已确认步骤 · 自动保存</span></div>
          <label>重新打开录制<select disabled={Boolean(inspector)} value={recording?.id??''} onChange={event=>setRecording(workspace?.recordings.find(item=>item.id===event.target.value))}><option value="">选择已保存录制</option>{workspace?.recordings.map(item=><option key={item.id} value={item.id}>{item.title} · {item.platform}</option>)}</select></label>
          {currentRecording?<><pre className="json codegen">{currentRecording.generatedCode}</pre><div className="inline-actions"><button className="secondary" onClick={()=>run('复制代码',()=>navigator.clipboard.writeText(currentRecording.generatedCode))}>复制代码</button><button className="secondary" onClick={downloadRecording}>下载 .vilox.ts</button><button disabled={Boolean(inspector)||!projectDeviceId||!recording} onClick={runRecording}>运行已保存用例</button></div><small>关闭设备会话后，录制仍保存在工作区。运行前需添加明确断言，App 与平台须与当前项目相同。</small></>:<div className="empty">启动检查器，或打开已有录制。确认的步骤会保存为 ViloxWright 测试。</div>}
        </section>
      </div>}

      {tab === 'run' && <div className="surface-page run-page"><section className="run-stepper" aria-label="运行进度">{['选择方案','绑定设备','准备证据','回看结果'].map((label,index)=>{const step=index+1;return <React.Fragment key={label}><div className={`step ${runStage===step?'active':''} ${runStage>step?'complete':''}`}><b>{runStage>step?'✓':step}</b><span>{label}</span></div>{step<4&&<div className={`step-line ${runStage>step?'complete':''}`}/>}</React.Fragment>})}</section><section className="run-context"><div><span>方案</span><strong>{selectedPlan?.title??'尚未选择'}</strong></div><div><span>平台</span><strong>{selectedPlan?platformLabel[selectedPlan.project.platform]??selectedPlan.project.platform:'—'}</strong></div><div><span>目标设备</span><strong>{devices.find(device=>device.id===deviceId)?.name??'尚未绑定'}</strong></div><div><span>证据范围</span><strong>{captureNetwork||captureVideo?'自定义':'按方案'}</strong></div></section><div className="two-col">
        <section className="panel form run-config-panel"><div className="panel-title"><h2>运行配置</h2><span>方案使用创建时的冻结项目配置</span></div>
          <label className="run-summary-field">测试方案<select value={planId} onChange={event => setPlanId(event.target.value)}><option value="">选择冻结方案</option>{plannedRuns.map((plan: any) => <option key={plan.id} value={plan.id}>{plan.title} · {plan.id}</option>)}</select></label>
          <label className="run-summary-field">设备<select value={runDevices.some(device => device.id === deviceId) ? deviceId : ''} onChange={event => setDeviceId(event.target.value)}><option value="">请选择同平台设备</option>{runDevices.map(device => <option key={device.id} value={device.id}>{device.name} · {device.platform}</option>)}</select></label>
          <details className="run-advanced"><summary>证据与运行选项</summary><label>Fixture 场景<select value={runScenarios.some(scenario => scenario.id === scenarioId) ? scenarioId : ''} onChange={event => {setScenarioId(event.target.value); if (event.target.value) setCaptureNetwork(true);}}><option value="">无</option>{runScenarios.map((scenario: any) => <option key={scenario.id} value={scenario.id}>{scenario.name}</option>)}</select></label>
          <label>智能回放策略<select value={agentCache} onChange={event=>setAgentCache(event.target.value)}><option value="">按用例设置</option><option value="strict">严格复用</option><option value="fallback">变化时重新探索</option><option value="semantic">语义重新定位</option><option value="off">不使用缓存</option></select></label>
          <label className="check evidence-toggle"><input type="checkbox" checked={captureNetwork} onChange={event => setCaptureNetwork(event.target.checked)}/><span><strong>采集网络</strong><small>Android 自动代理；三端支持显式网络路由</small></span></label>
          {captureNetwork&&<><label className="check"><input type="checkbox" checked={independentProxy} onChange={event=>setIndependentProxy(event.target.checked)}/>借用独立代理；本次临时场景结束后恢复常驻配置</label>{independentProxy&&<label>这台手机当前的网络 IP<input value={clientIp} onChange={event=>setClientIp(event.target.value)} placeholder="例如 192.168.1.20"/></label>}<small>手机需已使用该代理，目标 App 需信任测试 CA；实际请求和 Mock 命中将在报告中分别核验。</small></>}
          <label className="check evidence-toggle"><input type="checkbox" checked={captureVideo} onChange={event => setCaptureVideo(event.target.checked)}/><span><strong>采集运行录像</strong><small>只用于回放和证据，不改变业务 verdict</small></span></label>
          <label className="check evidence-toggle"><input type="checkbox" checked={runRestartApp} onChange={event => setRunRestartApp(event.target.checked)}/><span><strong>冷启动 App</strong><small>重启 App；默认复用现有进程，未运行时启动</small></span></label>
          </details><div className="actions"><button className="secondary" disabled={Boolean(busy)||!selectedPlan||!runScenarios.some(scenario=>scenario.id===scenarioId)} onClick={admitScenario}>离线检查 Mock</button><button disabled={!planId || !runDevices.some(device => device.id === deviceId)} onClick={execute}>开始运行</button></div>
        </section>
        <section className="panel run-result"><RunTimeline stage={runStage} busy={busy} hasPlan={Boolean(selectedPlan)} hasDevice={Boolean(deviceId)}/><div className="panel-title"><div><span className="section-kicker">RUN OUTPUT</span><h2>本次结果</h2></div><span>动作回执不等于业务通过</span></div>{runOutput ? <><div className="result-header"><div><span>最终 verdict</span>{runOutput.verdict?<Status value={runOutput.verdict}/>:<strong>已生成报告</strong>}</div><div><span>报告 ID</span><code>{runOutput.id??'—'}</code></div></div><div className="result-facts"><div><span>业务目的</span><strong>{runOutput.acceptance?.status??'未声明'}</strong></div><div><span>清理</span><strong>{runOutput.cleanup?.status??runOutput.cleanup??'待核对'}</strong></div><div><span>证据</span><strong>{runOutput.summary?`${runOutput.summary.passed??0} 通过 / ${runOutput.summary.failed??0} 失败`:'详情见报告'}</strong></div></div><details className="result-raw"><summary>查看原始 TestReport</summary><Json value={runOutput}/></details></> : <div className="empty run-empty"><div className="empty-glyph" aria-hidden="true"><span>1</span><i/><span>2</span><i/><span>3</span></div><strong>准备一次有边界的运行</strong><p>先选择冻结方案和目标设备；网络、录像和冷启动都在派发前明确。</p><div className="empty-checks"><span><b>01</b>选择方案</span><span><b>02</b>绑定设备</span><span><b>03</b>核对证据</span></div></div>}</section>
      </div><section className="panel form"><div className="panel-title"><h2>代码测试</h2><span>支持多目标、重试和统一聚合报告</span></div><label>配置文件路径<input value={suiteConfig} onChange={event=>setSuiteConfig(event.target.value)} placeholder="/path/to/vilox.config.ts"/></label><div className="inline-actions">{window.viloxDesktop&&<button className="secondary" onClick={async()=>{const file=await window.viloxDesktop?.chooseFile('config');if(file)setSuiteConfig(file);}}>选择配置</button>}<button disabled={!suiteConfig.trim()} onClick={runSuite}>运行代码测试</button></div></section><SuiteResults suites={workspace?.suites??[]} onReport={showReport}/></div>}

      {tab === 'settings' && <div className="surface-page settings-page"><section className="page-banner"><div><span className="section-kicker">SYSTEM SETTINGS</span><h2>把工作区调成你的工作台</h2><p>连接、交互和当前运行上下文都在这里查看；设置不会改变已经冻结的方案。</p></div><span className="banner-mark">04</span></section><div className="settings-grid"><section className="panel settings-card"><div className="panel-title"><div><span className="section-kicker">WORKSPACE</span><h2>当前工作区</h2></div><span>只读身份信息</span></div><div className="settings-facts"><div><span>项目</span><strong>{project.name||'未选择项目'}</strong><small>{project.id||'—'}</small></div><div><span>App ID</span><strong>{project.appId||'未配置'}</strong><small>{platformLabel[project.platform]??project.platform}</small></div><div><span>Profile</span><strong>{project.profileId??'Wright Core'}</strong><small>{workspace?.product.apiVersion?`API ${workspace.product.apiVersion}`:'API —'}</small></div></div><button type="button" className="secondary" onClick={()=>setTab('plan')}>编辑项目方案 <span>→</span></button></section><section className="panel settings-card"><div className="panel-title"><div><span className="section-kicker">SERVICE</span><h2>服务与连接</h2></div><span>当前主机事实</span></div><div className="settings-status"><i aria-hidden="true"/><div><strong>{workspace?'Service 在线':'正在连接 Service'}</strong><small>{workspace?.product.name??'Vilox'} · {workspace?.product.apiVersion?`API ${workspace.product.apiVersion}`:'等待读取'}</small></div></div><div className="settings-rows"><div><span>当前目标设备</span><strong>{projectDeviceId?devices.find(device=>device.id===projectDeviceId)?.name??projectDeviceId:'尚未选择'}</strong></div><div><span>在线设备</span><strong>{readyDevices.length} 台</strong></div><div><span>运行中的任务</span><strong>{workspace?.activeOperations.length??0} 个</strong></div></div><button type="button" className="secondary" onClick={()=>run('刷新',refresh)}>刷新连接状态</button></section><section className="panel settings-card"><div className="panel-title"><div><span className="section-kicker">INTERACTION</span><h2>交互偏好</h2></div><span>仅影响桌面界面</span></div><label className="settings-toggle"><input type="checkbox" defaultChecked/><span><strong>启动后打开工作台</strong><small>每次打开 Vilox 都回到当前项目的工作台。</small></span></label><label className="settings-toggle"><input type="checkbox" defaultChecked/><span><strong>保留命令面板快捷键</strong><small>使用 ⌘K 快速跳转页面、方案和设备。</small></span></label><label className="settings-toggle"><input type="checkbox"/><span><strong>减少动效</strong><small>降低界面过渡和实时预览动效。</small></span></label></section><section className="panel settings-card settings-about"><div className="panel-title"><div><span className="section-kicker">ABOUT VILOX</span><h2>关于</h2></div><span>本机安装信息</span></div><div className="about-mark"><img src="./vilox-icon.png" alt=""/><div><strong>Vilox</strong><small>智能移动测试工作台</small></div></div><div className="settings-rows"><div><span>版本</span><strong>1.5.4</strong></div><div><span>运行引擎</span><strong>Wright Core</strong></div><div><span>平台</span><strong>Android · iOS · HarmonyOS</strong></div></div></section></div></div>}

      {tab === 'reports' && <section className="surface-page panel reports-page"><div className="panel-title"><div><span className="section-kicker">EVIDENCE REVIEW</span><h2>报告</h2></div><span>{filteredReports.length} / {workspace?.reports.length??0} 份报告</span></div><div className="review-summary"><div><strong>{workspace?.reports.filter((report:any)=>report.verdict==='passed').length??0}</strong><span>通过</span></div><div><strong>{workspace?.reports.filter((report:any)=>report.verdict==='failed').length??0}</strong><span>失败</span></div><div><strong>{workspace?.reports.filter((report:any)=>report.verdict==='inconclusive').length??0}</strong><span>不确定</span></div><div><strong>{workspace?.reports.filter((report:any)=>report.acceptance?.status==='complete').length??0}</strong><span>业务完成</span></div></div><div className="reports-toolbar"><input aria-label="搜索报告" placeholder="搜索报告 ID、方案或业务状态" value={reportQuery} onChange={event=>setReportQuery(event.target.value)}/><select aria-label="筛选 verdict" value={reportVerdict} onChange={event=>setReportVerdict(event.target.value)}><option value="all">全部 verdict</option><option value="passed">通过</option><option value="failed">失败</option><option value="blocked">阻塞</option><option value="inconclusive">不确定</option></select></div><div className="reports-layout"><div className="report-list">{filteredReports.map((report: any) => <article className={output?.kind==='report'&&(output.value as any)?.id===report.id?'selected':''} key={report.id}><button onClick={() => setOutput({kind:'report',value:report})}><div><strong>{report.id}</strong><Status value={report.verdict}/></div><p>{report.summary.passed} 通过 · {report.summary.failed} 失败 · {report.summary.blocked} 阻塞 · {report.summary.inconclusive} 不确定</p><p>业务：{report.acceptance?.status??'未声明'}</p><small>{new Date(report.createdAt).toLocaleString()}</small></button></article>)}</div><div className="report-detail">{output?.kind === 'report' ? <><div className="export-form"><label>导出到新目录<input value={exportDirectory} onChange={event=>setExportDirectory(event.target.value)} placeholder="/path/to/new-report"/></label>{window.viloxDesktop&&<button className="secondary" onClick={async()=>{const dir=await window.viloxDesktop?.chooseDirectory();if(dir)setExportDirectory(dir+'/vilox-'+(output.value as any).id);}}>选择父目录</button>}<button disabled={!exportDirectory.trim()} onClick={exportSelectedReport}>导出证据包</button></div><ReportTrace id={(output.value as any).id}/></>:<div className="empty report-empty"><strong>从报告列表开始</strong><p>选择一份报告查看 verdict、动作、证据和清理证明。</p><span>历史报告会保留原始用途和限制。</span></div>}</div></div><div className="suite-heading"><h2>代码测试聚合</h2><span>统一查看多目标代码测试的最终尝试</span></div><SuiteResults suites={workspace?.suites??[]} onReport={showReport}/></section>}
      </main>
    </div>
  </div>;
}

createRoot(document.getElementById('root')!).render(<React.StrictMode><App/></React.StrictMode>);
