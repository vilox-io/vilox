import React,{useEffect,useState} from 'react';
import {api} from './api';

type Kind='android_regression'|'ios_regression'|'harmony_regression'|'daily_mock';
type Selection={enabled:boolean;projectId:string;sourceId:string;suiteIds:string[];deviceIds:string[];scenarioId:string;request:string};
const labels:Record<Kind,string>={android_regression:'Android 全量回归',ios_regression:'iOS 全量回归',harmony_regression:'鸿蒙全量回归',daily_mock:'日常 Mock'};
const kinds:Kind[]=['android_regression','ios_regression','harmony_regression','daily_mock'];
const empty=():Selection=>({enabled:false,projectId:'',sourceId:'',suiteIds:[],deviceIds:[],scenarioId:'',request:''});
const status:Record<string,string>={queued:'排队中',running:'执行中',completed:'已执行',partial:'部分完成',blocked:'受阻',waiting_device:'等待设备',waiting_driver:'等待平台驱动',cancelled:'已停止'};

export default function CampaignWorkspace({data,devices,refresh,action}:{data:any;devices:any[];refresh:()=>Promise<any>;action:(label:string,fn:()=>Promise<any>)=>Promise<any>}){
 const [sources,setSources]=useState<any[]>([]);
 const [selection,setSelection]=useState<Record<Kind,Selection>>({android_regression:{...empty(),enabled:true},ios_regression:{...empty(),enabled:true},harmony_regression:empty(),daily_mock:empty()});
 useEffect(()=>{api('campaign.sources').then(setSources).catch(()=>{})},[]);
 const change=(kind:Kind,patch:Partial<Selection>)=>setSelection(old=>({...old,[kind]:{...old[kind],...patch}}));
 const chooseProject=(kind:Kind,projectId:string)=>change(kind,{projectId,sourceId:'',suiteIds:[],deviceIds:[],scenarioId:''});
 const chooseSource=(kind:Kind,sourceId:string)=>change(kind,{sourceId,suiteIds:[],scenarioId:''});
 const toggleSuite=(kind:Kind,key:string)=>change(kind,{suiteIds:selection[kind].suiteIds.includes(key)?selection[kind].suiteIds.filter(x=>x!==key):[...selection[kind].suiteIds,key]});
 const toggleDevice=(kind:Kind,key:string)=>change(kind,{deviceIds:selection[kind].deviceIds.includes(key)?selection[kind].deviceIds.filter(x=>x!==key):[...selection[kind].deviceIds,key]});
 async function launch(){
  const lanes=kinds.filter(k=>selection[k].enabled).map(kind=>{
   const value=selection[kind],project=data.projects.find((p:any)=>p.id===value.projectId),selectedDevices=devices.filter((d:any)=>value.deviceIds.includes(d.id));
   if(!project||!value.sourceId)throw Error(`${labels[kind]}：请选择项目和原始测试来源`);
   if(!value.suiteIds.length)throw Error(`${labels[kind]}：请选择冻结测试套件`);
   if(kind==='daily_mock'&&(selectedDevices.length!==1||!value.scenarioId))throw Error('日常 Mock 需要一台独立设备和已保存的场景');
   const suites=data.suites.filter((s:any)=>value.suiteIds.includes(s.id));
   return{kind,projectId:project.id,sourceId:value.sourceId,request:value.request.trim()||labels[kind],suiteIds:value.suiteIds,expectedCaseIds:kind==='daily_mock'?undefined:suites.flatMap((s:any)=>s.cases.map((c:any)=>c.id)),devices:selectedDevices,scenarioId:kind==='daily_mock'?value.scenarioId:undefined};
  });
  if(!lanes.length)throw Error('至少选择一个工作槽');
  await api('campaign.start',{authorizeTaskTools:true,lanes});await refresh();
 }
 return <>
  <div className="s-page-heading"><div className="s-kicker">PARALLEL VERIFICATION</div><h1>并发回归</h1><p>每个平台的回归可拆给多台设备同时执行；Android、iOS、鸿蒙与日常 Mock 可以并行。设备数决定实际并发度，同一设备不能同时执行两份测试。</p></div>
  <div className="s-campaign-grid">{kinds.map(kind=>{
   const v=selection[kind],platform=kind==='daily_mock'?undefined:kind==='android_regression'?'android':kind==='ios_regression'?'ios':'harmony';
   const projects=data.projects.filter((p:any)=>!platform||p.platform===platform),project=data.projects.find((p:any)=>p.id===v.projectId);
   const candidateSources=sources.filter(s=>data.suites.some((suite:any)=>!suite.campaignBatchOf&&suite.projectId===v.projectId&&suite.sourceHash===s.hash));
   const suites=data.suites.filter((s:any)=>!s.campaignBatchOf&&s.projectId===v.projectId&&s.sourceHash===sources.find(x=>x.sourceId===v.sourceId)?.hash);
   const usableDevices=devices.filter(d=>d.platform===(platform??project?.platform));
   const selectedCaseIds=suites.filter((s:any)=>v.suiteIds.includes(s.id)).flatMap((s:any)=>s.cases.map((c:any)=>c.id));
   const scenarios=data.scenarios.filter((s:any)=>s.projectId===v.projectId&&s.caseIds?.length===selectedCaseIds.length&&s.caseIds.every((key:string)=>selectedCaseIds.includes(key)));
   return <section className="s-card s-campaign-lane" key={kind}>
    <label className="s-campaign-toggle"><input type="checkbox" checked={v.enabled} onChange={e=>change(kind,{enabled:e.target.checked})}/><strong>{labels[kind]}</strong></label>
    <p>{kind==='daily_mock'?'独立运行一份日常变体，复用冻结用例与已保存的 Mock 场景。':'以测试来源中的全部已覆盖用例为边界，分批执行；缺用例或缺字段规则时拒绝宣称全量。'}</p>
    <fieldset disabled={!v.enabled}>
     <label>平台项目<select value={v.projectId} onChange={e=>chooseProject(kind,e.target.value)}><option value="">选择项目</option>{projects.map((p:any)=><option value={p.id} key={p.id}>{p.name} · {p.platform}</option>)}</select></label>
     <label>测试来源<select value={v.sourceId} onChange={e=>chooseSource(kind,e.target.value)}><option value="">选择来源</option>{candidateSources.map((s:any)=><option value={s.sourceId} key={s.sourceId}>{s.name} · {s.topics} 节点</option>)}</select></label>
     <div className="s-campaign-suites"><strong>冻结测试套件</strong>{suites.map((s:any)=><label key={s.id}><input type={kind==='daily_mock'?'radio':'checkbox'} name={kind==='daily_mock'?'daily-suite':undefined} checked={v.suiteIds.includes(s.id)} onChange={()=>kind==='daily_mock'?change(kind,{suiteIds:[s.id]}):toggleSuite(kind,s.id)}/>{s.title} · {s.cases.length} 项</label>)}{!suites.length&&<small>先导入与该平台、来源绑定的测试设计。</small>}</div>
     {kind==='daily_mock'&&<label>Mock 场景<select value={v.scenarioId} onChange={e=>change(kind,{scenarioId:e.target.value})}><option value="">选择已保存场景</option>{scenarios.map((s:any)=><option value={s.id} key={s.id}>{s.name}</option>)}</select></label>}
     <div className="s-campaign-suites"><strong>{kind==='daily_mock'?'独立设备':'参与分片的设备 · 可多选'}</strong>{usableDevices.map((d:any)=><label key={d.id}><input type="checkbox" checked={v.deviceIds.includes(d.id)} onChange={()=>kind==='daily_mock'?change(kind,{deviceIds:v.deviceIds.includes(d.id)?[]:[d.id]}):toggleDevice(kind,d.id)}/>{d.name} · {d.status}</label>)}{!usableDevices.length&&<small>暂无该平台设备，仍可保存等待槽。</small>}</div>
     <label>本轮重点<input value={v.request} onChange={e=>change(kind,{request:e.target.value})} placeholder="可选：本次变更或关注的广告位"/></label>
    </fieldset>
   </section>})}</div>
  <div className="s-campaign-actions"><button className="s-primary" onClick={()=>action('启动并发回归',launch)}>启动已配置回归</button><span>同平台多设备分片并行；iOS、鸿蒙驱动尚未接通的槽会明确等待。</span></div>
  <section className="s-campaign-history"><h2>回归记录</h2>{(data.campaigns??[]).map((c:any)=><article className="s-card" key={c.id}><header><strong>{new Date(c.createdAt).toLocaleString()}</strong><span>{status[c.status]??c.status} · {c.verdict}</span></header>{c.lanes.map((lane:any)=><div key={lane.kind}><b>{labels[lane.kind as Kind]}</b><span>{status[lane.status]??lane.status}</span><small>{lane.completedCaseIds.length}/{lane.expectedCaseIds?.length||lane.completedCaseIds.length} 项 · {lane.verdict}</small>{lane.summary&&<p>{lane.summary}</p>}{lane.workers?.map((worker:any)=><small key={worker.deviceId}>{worker.deviceId} · {worker.completedCaseIds.length} 项 · {worker.workflowIds.length} 批</small>)}</div>)}{c.status==='running'&&<button className="s-secondary" onClick={()=>action('停止并发回归',async()=>{await api('campaign.cancel',{campaignId:c.id});await refresh()})}>停止本轮</button>}</article>)}{!(data.campaigns??[]).length&&<p>还没有并发回归记录。</p>}</section>
 </>;
}
