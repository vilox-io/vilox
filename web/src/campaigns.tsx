import React,{useEffect,useMemo,useState} from 'react';
import {api} from './api';

type Kind='android_regression'|'ios_regression'|'harmony_regression'|'daily_mock';
type Selection={enabled:boolean;projectId:string;sourceId:string;suiteIds:string[];deviceIds:string[];scenarioId:string;request:string};
type Source={sourceId:string;name:string;hash:string;topics:number;topicIds?:string[];projectId?:string};
const labels:Record<Kind,string>={android_regression:'Android 全量回归',ios_regression:'iOS 全量回归',harmony_regression:'鸿蒙全量回归',daily_mock:'日常 Mock'};
const kinds:Kind[]=['android_regression','ios_regression','harmony_regression','daily_mock'];
const empty=(projectId=''):Selection=>({enabled:false,projectId,sourceId:'',suiteIds:[],deviceIds:[],scenarioId:'',request:''});
const status:Record<string,string>={queued:'排队中',running:'执行中',completed:'已执行',partial:'部分完成',blocked:'受阻',waiting_device:'等待设备',waiting_driver:'等待平台驱动',cancelled:'已停止'};

export default function CampaignWorkspace({data,devices,currentProjectId,refresh,action,onNewTest,onCreateProject}:{data:any;devices:any[];currentProjectId:string;refresh:()=>Promise<any>;action:(label:string,fn:()=>Promise<any>)=>Promise<any>;onNewTest:(source?:Source)=>void;onCreateProject:(platform:string)=>void}){
 const current=data.projects.find((p:any)=>p.id===currentProjectId);
 const [sources,setSources]=useState<Source[]>([]),[search,setSearch]=useState<Record<Kind,string>>({android_regression:'',ios_regression:'',harmony_regression:'',daily_mock:''});
 const [selection,setSelection]=useState<Record<Kind,Selection>>(()=>({android_regression:{...empty(current?.platform==='android'?current.id:''),enabled:!current||current.platform==='android'},ios_regression:{...empty(current?.platform==='ios'?current.id:''),enabled:current?.platform==='ios'},harmony_regression:{...empty(current?.platform==='harmony'?current.id:''),enabled:current?.platform==='harmony'},daily_mock:empty(currentProjectId)}));
 useEffect(()=>{api('campaign.sources').then(setSources).catch(()=>{})},[]);
 useEffect(()=>{if(!current)return;setSelection(old=>{const kind:Kind=current.platform==='android'?'android_regression':current.platform==='ios'?'ios_regression':'harmony_regression';const next={...old};if(next[kind].projectId!==current.id)next[kind]={...empty(current.id),enabled:true};if(next.daily_mock.projectId!==current.id)next.daily_mock=empty(current.id);if(kind!=='android_regression'&&!next.android_regression.projectId)next.android_regression={...next.android_regression,enabled:false};return next})},[currentProjectId,current?.platform]);
 const change=(kind:Kind,patch:Partial<Selection>)=>setSelection(old=>({...old,[kind]:{...old[kind],...patch}}));
 const chooseProject=(kind:Kind,projectId:string)=>change(kind,{projectId,sourceId:'',suiteIds:[],deviceIds:[],scenarioId:''});
 const suitesBySource=useMemo(()=>{const result=new Map<string,any[]>();for(const suite of data.suites){if(suite.campaignBatchOf)continue;const key=suite.projectId+'/'+suite.sourceHash;result.set(key,[...(result.get(key)??[]),suite]);}for(const suites of result.values())suites.sort((a,b)=>String(b.createdAt).localeCompare(String(a.createdAt)));return result},[data.suites]);
 const sourceSuites=(projectId:string,hash:string)=>suitesBySource.get(projectId+'/'+hash)??[];
 const chooseSource=(kind:Kind,source:Source)=>{const suites=sourceSuites(selection[kind].projectId,source.hash);const fingerprint=(suite:any)=>JSON.stringify({cases:suite.cases.map((c:any)=>c.id).sort(),coverage:suite.coverage.map((c:any)=>[c.sourceId,c.disposition]).sort()});const sameScope=suites.length>1&&suites.every((suite:any)=>fingerprint(suite)===fingerprint(suites[0]));change(kind,{sourceId:source.sourceId,suiteIds:suites.length===1||sameScope?[suites[0].id]:[],scenarioId:''});setSearch(old=>({...old,[kind]:''}));};
 const selectedSource=(kind:Kind)=>sources.find(s=>s.sourceId===selection[kind].sourceId);
 const selectedSuites=(kind:Kind)=>data.suites.filter((s:any)=>selection[kind].suiteIds.includes(s.id));
 const issue=(kind:Kind)=>{
  const v=selection[kind];if(!v.enabled)return'';
  if(!v.projectId)return'选择平台项目';
  if(!v.sourceId)return'选择已有测试来源';
  if(!v.suiteIds.length)return'选择冻结测试套件';
  const suites=selectedSuites(kind),ids=suites.flatMap((s:any)=>s.cases.map((c:any)=>c.id));
  if(new Set(ids).size!==ids.length)return'套件含重复用例，请只选一份有效版本';
  if(kind==='daily_mock'){
   if(v.suiteIds.length!==1)return'日常 Mock 只选一份套件';
   if(!v.scenarioId)return'选择与整份套件匹配的 Mock 场景';
   if(!data.scenarios.some((s:any)=>s.id===v.scenarioId&&s.ruleCount!==0))return'该场景没有有效 Mock 规则';
   if(v.deviceIds.length!==1)return'选择一台独立设备';
  }else{
   if(suites.some((s:any)=>s.cases.some((c:any)=>c.design?.dataStrategy==='generated')))return'含生成数据用例，当前回归入口缺逐用例 Mock 规则';
   const source=selectedSource(kind);
   if(source?.topicIds?.length){
    const covered=new Set(suites.flatMap((s:any)=>s.coverage.filter((c:any)=>c.disposition==='covered'&&c.caseIds.some((key:string)=>s.cases.some((test:any)=>test.id===key&&test.sourceIds.includes(c.sourceId)))).map((c:any)=>c.sourceId)));
    if(source.topicIds.some(id=>!covered.has(id)))return'原始来源仍有未覆盖节点，不能宣称全量';
   }
  }
  return'';
 };
 const enabled=kinds.filter(k=>selection[k].enabled),issues=enabled.map(k=>({kind:k,text:issue(k)})).filter(x=>x.text);
 const chosenDevices=enabled.flatMap(k=>selection[k].deviceIds),deviceConflict=new Set(chosenDevices).size!==chosenDevices.length;
 async function launch(){
  if(issues.length)throw Error(labels[issues[0].kind]+'：'+issues[0].text);
  if(deviceConflict)throw Error('同一台设备被多个测试槽选中');
  const lanes=enabled.map(kind=>{const value=selection[kind],suites=selectedSuites(kind);return{kind,projectId:value.projectId,sourceId:value.sourceId,request:value.request.trim()||labels[kind],suiteIds:value.suiteIds,expectedCaseIds:kind==='daily_mock'?undefined:suites.flatMap((s:any)=>s.cases.map((c:any)=>c.id)),devices:devices.filter((d:any)=>value.deviceIds.includes(d.id)),scenarioId:kind==='daily_mock'?value.scenarioId:undefined};});
  await api('campaign.start',{authorizeTaskTools:true,lanes});await refresh();
 }
 return <>
  <div className="s-page-heading"><div className="s-kicker">PARALLEL VERIFICATION</div><h1>并发回归</h1><p>按来源冻结范围，同平台多设备分片；日常 Mock 使用独立设备。没有可用套件时，先从自然语言目标或 XMind 设计用例。</p></div>
  <div className="s-campaign-grid">{kinds.map(kind=>{
   const v=selection[kind],platform=kind==='daily_mock'?undefined:kind==='android_regression'?'android':kind==='ios_regression'?'ios':'harmony';
   const projects=data.projects.filter((p:any)=>!platform||p.platform===platform),project=data.projects.find((p:any)=>p.id===v.projectId);
   const available=[...new Map(sources.filter(s=>sourceSuites(v.projectId,s.hash).length>0).map(s=>[s.hash,s])).values()].sort((a,b)=>String(sourceSuites(v.projectId,b.hash)[0]?.createdAt??'').localeCompare(String(sourceSuites(v.projectId,a.hash)[0]?.createdAt??'')));
   const query=search[kind].trim().toLowerCase();
   const matches=available.filter(s=>!query||s.name.toLowerCase().includes(query)||sourceSuites(v.projectId,s.hash).some((suite:any)=>suite.title.toLowerCase().includes(query)||suite.cases.some((c:any)=>c.title.toLowerCase().includes(query)))).slice(0,10);
   const source=selectedSource(kind),suites=source?sourceSuites(v.projectId,source.hash):[];
   const usableDevices=devices.filter(d=>d.platform===(platform??project?.platform));
   const caseIds=selectedSuites(kind).flatMap((s:any)=>s.cases.map((c:any)=>c.id));
   const scenarios=v.suiteIds.length===1?data.scenarios.filter((s:any)=>s.projectId===v.projectId&&s.ruleCount!==0&&s.caseIds?.length===caseIds.length&&s.caseIds.every((key:string)=>caseIds.includes(key))):[];
   const warning=issue(kind);
   return <section className={'s-card s-campaign-lane '+(v.enabled?'is-enabled':'is-off')} key={kind}>
    <label className="s-campaign-toggle"><input type="checkbox" checked={v.enabled} onChange={e=>change(kind,{enabled:e.target.checked})}/><strong>{labels[kind]}</strong><span className={'s-lane-state '+(v.enabled?(warning?'needs-work':'ready'):'off')}>{!v.enabled?'未启用':warning?'待配置':'可启动'}</span></label>
    <p>{kind==='daily_mock'?'用一份已保存的 Mock 场景，验证与它绑定的完整冻结套件。':'选一份来源及其冻结用例，多台独立设备共同完成该范围。'}</p>
    {v.enabled&&<fieldset>
     <label>平台项目<select value={v.projectId} onChange={e=>chooseProject(kind,e.target.value)}><option value="">选择项目</option>{projects.map((p:any)=><option value={p.id} key={p.id}>{p.name} · {p.platform}</option>)}</select></label>
     {!projects.length&&<button type="button" className="s-inline-action" onClick={()=>onCreateProject(platform??'android')}>接入{platform==='ios'?' iOS':platform==='harmony'?'鸿蒙':'新'} App →</button>}
     <div className="s-source-picker"><label>测试来源 <small>{available.length} 份已有冻结设计</small><input aria-label={labels[kind]+'搜索来源或用例'} value={search[kind]} onChange={e=>setSearch(old=>({...old,[kind]:e.target.value}))} placeholder="搜索来源文件、套件或用例" disabled={!v.projectId}/></label>
      {source&&<div className="s-source-selected"><strong>{source.name}</strong><span>{source.topics} 节点 · 版本 {source.hash.slice(0,8)} · {suites.length} 份套件</span><button type="button" onClick={()=>change(kind,{sourceId:'',suiteIds:[],scenarioId:''})}>更换</button></div>}
      {!source&&v.projectId&&<div className="s-source-results">{matches.map(s=><button type="button" key={s.hash} onClick={()=>chooseSource(kind,s)}><strong>{s.name}</strong><span>{s.topics} 节点 · {new Set(sourceSuites(v.projectId,s.hash).flatMap((suite:any)=>suite.cases.map((c:any)=>c.id))).size} 用例 · {s.hash.slice(0,8)}</span></button>)}{!matches.length&&<div className="s-campaign-empty">{available.length?'没有匹配的来源或用例':'该项目还没有来源绑定的冻结用例'}<button type="button" onClick={()=>onNewTest()}>从目标或 XMind 设计测试 →</button></div>}{available.length>10&&matches.length===10&&<small>只显示前 10 项，继续输入关键词缩小范围。</small>}</div>}</div>
     {source&&<div className="s-campaign-suites"><strong>冻结测试套件</strong>{suites.map((s:any)=><label key={s.id}><input type={kind==='daily_mock'?'radio':'checkbox'} name={kind==='daily_mock'?'daily-suite':undefined} checked={v.suiteIds.includes(s.id)} onChange={()=>kind==='daily_mock'?change(kind,{suiteIds:[s.id],scenarioId:''}):change(kind,{suiteIds:v.suiteIds.includes(s.id)?v.suiteIds.filter(x=>x!==s.id):[...v.suiteIds,s.id],scenarioId:''})}/>{s.title} · {s.cases.length} 项 · {new Date(s.createdAt).toLocaleString()} · {s.id.slice(-6)}</label>)}</div>}
     {kind==='daily_mock'&&source&&<label>Mock 场景<select value={v.scenarioId} onChange={e=>change(kind,{scenarioId:e.target.value})}><option value="">选择匹配整份套件的场景</option>{scenarios.map((s:any)=><option value={s.id} key={s.id}>{s.name}</option>)}</select>{v.suiteIds.length>0&&!scenarios.length&&<small>尚无与这份套件完整绑定的场景。</small>}</label>}
     <div className="s-campaign-suites"><strong>{kind==='daily_mock'?'独立设备':'参与分片的设备 · 可多选'}</strong>{usableDevices.map((d:any)=><label key={d.id}><input type="checkbox" checked={v.deviceIds.includes(d.id)} onChange={()=>kind==='daily_mock'?change(kind,{deviceIds:v.deviceIds.includes(d.id)?[]:[d.id]}):change(kind,{deviceIds:v.deviceIds.includes(d.id)?v.deviceIds.filter(x=>x!==d.id):[...v.deviceIds,d.id]})}/>{d.name} · {d.status}</label>)}{!usableDevices.length&&<small>暂无该平台设备。可先配置来源，启动后会明确等待。</small>}</div>
     <label>本轮重点<input value={v.request} onChange={e=>change(kind,{request:e.target.value})} placeholder="可选：本次变更或关注的广告位"/></label>
    </fieldset>}
    {v.enabled&&<div className={'s-lane-guidance '+(warning?'':'ready')}>{warning||caseIds.length+' 项用例已选 · '+v.deviceIds.length+' 台设备'+(v.deviceIds.length?'参与':'，等待设备')}{source&&(warning.includes('未覆盖')||warning.includes('生成数据'))&&<button type="button" onClick={()=>onNewTest({...source,projectId:v.projectId})}>携带此来源继续设计 →</button>}</div>}
   </section>})}</div>
  <div className="s-campaign-actions"><button className="s-primary" disabled={!enabled.length||!!issues.length||deviceConflict} onClick={()=>action('启动并发回归',launch)}>启动已配置回归</button><span>{deviceConflict?'同一设备被多个测试槽选中':issues.length?labels[issues[0].kind]+'：'+issues[0].text:'没有设备的槽会等待；iOS、鸿蒙驱动尚未接通，不计为通过。'}</span></div>
  <section className="s-campaign-history"><h2>回归记录</h2>{(data.campaigns??[]).map((c:any)=><article className="s-card" key={c.id}><header><strong>{new Date(c.createdAt).toLocaleString()}</strong><span>{status[c.status]??c.status} · {c.verdict}</span></header>{c.lanes.map((lane:any)=><div key={lane.kind}><b>{labels[lane.kind as Kind]}</b><span>{status[lane.status]??lane.status}</span><small>{lane.completedCaseIds.length}/{lane.expectedCaseIds?.length||lane.completedCaseIds.length} 项 · {lane.verdict}</small>{lane.summary&&<p>{lane.summary}</p>}{lane.workers?.map((worker:any)=><small key={worker.deviceId}>{worker.deviceId} · {worker.completedCaseIds.length} 项 · {worker.workflowIds.length} 批</small>)}</div>)}{c.status==='running'&&<button className="s-secondary" onClick={()=>action('停止并发回归',async()=>{await api('campaign.cancel',{campaignId:c.id});await refresh()})}>停止本轮</button>}</article>)}{!(data.campaigns??[]).length&&<p>还没有并发回归记录。</p>}</section>
 </>;
}
