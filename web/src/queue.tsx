import React,{useMemo,useState} from 'react';
import {api} from './api';

const labels:Record<string,string>={queued:'排队等待',running:'执行中',blocked:'已阻塞',needs_review:'需要复核',completed:'执行结束',failed:'执行失败',cancelled:'已取消'};
const verdictLabels:Record<string,string>={passed:'通过',failed:'失败',blocked:'受阻',inconclusive:'未得出结论'};
function State({value}:{value:string}){return <span className={'s-status '+value}><i/>{labels[value]??value}</span>}

export default function QueueWorkspace({data,devices,refresh,action}:{data:any;devices:any[];refresh:()=>Promise<any>;action:(label:string,fn:()=>Promise<any>)=>Promise<any>}){
 const jobs=data.queue??[],attempts=data.queueAttempts??[],[selected,setSelected]=useState<Record<string,string>>({});
 const groups=useMemo(()=>{const map=new Map<string,any[]>();for(const job of jobs)map.set(job.submissionId,[...(map.get(job.submissionId)??[]),job]);return [...map.entries()].sort((a,b)=>String(b[1][0]?.createdAt??'').localeCompare(String(a[1][0]?.createdAt??'')))},[jobs]);
 const attemptMap=useMemo(()=>new Map(attempts.map((attempt:any)=>[attempt.id,attempt])),[attempts]);
 async function cancel(job:any){await api('queue.cancel',{jobId:job.id});await refresh()}
 async function assign(job:any){const device=devices.find((d:any)=>d.id===selected[job.id]&&d.platform===job.platform);if(!device)throw Error('请选择与冻结项目平台一致的已连接设备');await api('queue.continue',{jobId:job.id,device});await refresh()}
 async function continueJob(job:any,choice:'retry'|'skip'){
  if(choice==='retry'&&!window.confirm('重试可能重复已发生的操作。确认你已检查设备、账号和业务状态，且该用例可安全重复？'))return;
  await api('queue.continue',{jobId:job.id,action:choice,confirmedNoUnknownEffect:choice==='retry'});await refresh();
 }
 const active=jobs.filter((job:any)=>['queued','running'].includes(job.status)).length;
 return <>
  <div className="s-page-heading"><div className="s-kicker">PERSISTENT EXECUTION QUEUE</div><h1>任务队列</h1><p>提交会冻结项目、需求、用例、Mock 与执行包。队列按用例安全边界派发，共享设备或资源会等待释放；离线设备不会被自动替换。</p></div>
  <section className="s-asset-stats"><div className="s-card"><span>等待或执行中</span><strong>{active}</strong></div><div className="s-card"><span>已执行用例</span><strong>{jobs.filter((j:any)=>j.completedCaseIds?.length).length}</strong></div><div className="s-card"><span>其中通过 / 失败</span><strong>{jobs.filter((j:any)=>j.completedCaseIds?.length&&j.verdict==='passed').length} / {jobs.filter((j:any)=>j.verdict==='failed').length}</strong></div><div className="s-card"><span>需要人工复核</span><strong>{jobs.filter((j:any)=>j.status==='needs_review').length}</strong></div></section>
  {data.queueError&&<div role="alert" className="s-alert">队列调度异常：{data.queueError}。检查设备连接或工作区状态后刷新；未确认任务不会被静默通过。</div>}
  <div className="s-campaign-actions"><span>队列不会重放重启时正在执行的用例。可跳过并保留未执行状态，或在确认副作用可安全重复后明确重试。</span></div>
  {groups.map(([submissionId,items])=>{
   const executed=items.filter((job:any)=>job.completedCaseIds?.length).length,passed=items.filter((job:any)=>job.completedCaseIds?.length&&job.verdict==='passed').length,failed=items.filter((job:any)=>job.verdict==='failed').length,finished=items.filter((job:any)=>['completed','blocked','failed','cancelled','needs_review'].includes(job.status)).length;
   return <section className="s-card s-campaign-history" key={submissionId}>
    <header><strong>队列提交 · {new Date(items[0]?.createdAt??Date.now()).toLocaleString()}</strong><span>{executed}/{items.length} 项已执行 · 通过 {passed} · 失败 {failed} · {items.some((j:any)=>j.status==='needs_review')?'有中断用例需要复核':items.some((j:any)=>j.status==='running')?'有任务执行中':items.some((j:any)=>j.status==='queued')?'仍有任务等待':finished===items.length?'本次提交已停止':'等待派发'}</span></header>
    <div style={{display:'grid',gap:12}}>{items.map((job:any)=>{
     const history=job.attemptIds.map((id:string)=>attemptMap.get(id)).filter(Boolean),latest=history.at(-1),pool=devices.filter((device:any)=>device.platform===job.platform),needAssignment=job.status==='queued';
     const wait=job.waitReason|| (job.status==='running'?'正在使用已选设备':job.status==='queued'?'等待安全边界或设备':'');
     return <article key={job.id} className="s-card" style={{padding:16}}>
      <div style={{display:'flex',justifyContent:'space-between',gap:12,alignItems:'center',flexWrap:'wrap'}}><strong>{job.caseTitle}</strong><State value={job.status}/></div>
      <p style={{margin:'8px 0'}}>用例：{job.completedCaseIds?.length?'已执行':'尚未执行'}{job.verdict?` · 结论：${verdictLabels[job.verdict]??job.verdict}`:''} · 设备：{job.device?.name??(job.devicePool.map((d:any)=>d.name).join('、')||'尚未指定')}{latest?` · 尝试 ${latest.number}`:''}</p>
      {wait&&<p>{wait}</p>}
      {latest?.summary&&<p>最近尝试：{latest.summary}</p>}
      {latest?.workflowId&&<small>执行记录：{latest.workflowId}</small>}
      {needAssignment&&<div style={{display:'flex',gap:8,marginTop:10,alignItems:'center',flexWrap:'wrap'}}><label>明确分配设备 <select aria-label={'为 '+job.caseTitle+' 分配设备'} value={selected[job.id]??''} onChange={e=>setSelected(old=>({...old,[job.id]:e.target.value}))}><option value="">选择 {job.platform} 设备</option>{pool.map((device:any)=><option key={device.id} value={device.id} disabled={device.status!=='device'}>{device.name} · {device.status==='device'?'已连接':'不可用'}</option>)}</select></label><button className="s-secondary" disabled={!selected[job.id]} onClick={()=>action('分配任务设备',()=>assign(job))}>分配并继续</button></div>}
      {job.status==='needs_review'&&<div style={{display:'grid',gap:8,marginTop:10}}><p>重试前请核对中断前后的设备、账号和业务副作用。点击重试时会再次明确确认。</p><div style={{display:'flex',gap:8,flexWrap:'wrap'}}><button className="s-secondary" onClick={()=>action('确认安全后重试',()=>continueJob(job,'retry'))}>确认后重新排队</button><button className="s-secondary" onClick={()=>action('跳过中断用例',()=>continueJob(job,'skip'))}>跳过并保留未执行标记</button></div></div>}
      {['queued','running'].includes(job.status)&&<button className="s-secondary" style={{marginTop:10}} onClick={()=>action('取消队列任务',()=>cancel(job))}>取消此用例</button>}
     </article>
    })}</div>
   </section>;
  })}
  {!groups.length&&<div className="s-empty"><h2>队列为空</h2><p>并发回归和日常 Mock 提交后会在这里展示冻结范围、用例进度、设备等待原因与执行尝试。</p></div>}
 </>;
}
