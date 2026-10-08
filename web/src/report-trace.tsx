import {replayDiagnostic} from './replay-diagnostic';
import React,{useEffect,useMemo,useState,useRef} from 'react';
import {call,loadArtifact} from './api';

type Row={id:string;at:string;type:string;category:string;data:unknown;screenshot?:string;tree?:string;attachment?:string;observationId?:string;baseline?:string;diff?:string};
type Trace={spec:any;report:any;attempt:any;evidence:any;rows:Row[];checks:any[];artifacts:string[];networkFlowIds:string[]};
function Artifact({path,image=false}:{path:string;image?:boolean}){
 const [url,setUrl]=useState(''),[error,setError]=useState('');
 useEffect(()=>{let active=true,allocated='';setUrl('');setError('');loadArtifact(path).then(blob=>{if(active){allocated=URL.createObjectURL(blob);setUrl(allocated);}}).catch(error=>{if(active)setError(error.message);});return()=>{active=false;if(allocated)URL.revokeObjectURL(allocated);};},[path]);
 return <div className="trace-artifact">{error?<span role="alert">证据读取失败：{error}</span>:url?<>{image&&<img src={url} alt={`观察截图 ${path.split('/').at(-1)}`}/>}<a href={url} download={path.split('/').at(-1)}>{image?'下载截图':path.split('/').at(-1)}</a></>:<span>读取证据…</span>}</div>;
}
const labels:Record<string,string>={all:'全部',observation:'观察',action:'动作',assertion:'断言',protocol:'协议',model:'模型',attachment:'附件',cleanup:'清理',diagnostic:'原生诊断',lifecycle:'生命周期'};
export function ReportTrace({id}:{id:string}){
 const section=useRef<HTMLElement>(null);
 const [trace,setTrace]=useState<Trace>(),[error,setError]=useState(''),[category,setCategory]=useState('all'),[selected,setSelected]=useState(''),[search,setSearch]=useState('');
 useEffect(()=>{let active=true;setTrace(undefined);setError('');setSelected('');call<Trace>('report.trace',{id}).then(value=>{if(active){setTrace(value);setSelected(value.rows.find(row=>/failed|rejected/.test(row.type))?.id??value.rows.find(row=>replayDiagnostic(row)?.kind==='changed')?.id??value.rows[0]?.id??'');}}).catch(error=>{if(active)setError(error.message);});return()=>{active=false;};},[id]);
 useEffect(()=>{if(trace)section.current?.scrollIntoView({block:'start'});},[trace]);
 const rows=useMemo(()=>trace?.rows.filter(row=>(category==='all'||row.category===category)&&(!search||`${row.type} ${JSON.stringify(row.data)}`.toLowerCase().includes(search.toLowerCase())))??[],[trace,category,search]);
 const current=trace?.rows.find(row=>row.id===selected),replay=current?replayDiagnostic(current):undefined;
 if(error)return <p role="alert">报告读取失败：{error}</p>;if(!trace)return <p>正在串联证据…</p>;
 return <section ref={section} className="trace-view" aria-label="执行证据时间线">
  <div className="trace-heading"><div><h3>执行时间线</h3><p>{trace.attempt.device.platform} · {trace.attempt.device.name} · {trace.attempt.id}</p></div><span className={`status status-${trace.report.verdict}`}>{trace.report.verdict}</span></div>
  <div className="trace-health"><span>设备证据：{trace.evidence.completeness.device?'完整':'不完整'}</span><span>网络：{trace.evidence.completeness.network}</span><span>录像：{trace.evidence.completeness.video}</span><span>清理：{trace.attempt.cleanup?.status??'未知'}</span></div>
  <details><summary>本次实际运行配置</summary><p>冻结于方案创建；后续项目保存不会修改本次配置。</p><pre className="json">{JSON.stringify(trace.spec,null,2)}</pre></details>
  {trace.attempt.error&&<p role="alert">{trace.attempt.error}</p>}
  {trace.evidence.warnings.length>0&&<details><summary>证据限制（{trace.evidence.warnings.length}）</summary><ul>{trace.evidence.warnings.map((text:string,index:number)=><li key={index}>{text}</li>)}</ul></details>}
  <div className="trace-filters"><label>类别 <select value={category} onChange={event=>setCategory(event.target.value)}>{Object.entries(labels).map(([value,label])=><option key={value} value={value}>{label}</option>)}</select></label><label>搜索 <input value={search} onChange={event=>setSearch(event.target.value)} placeholder="动作、控件或错误"/></label><span>{rows.length} 个事件</span>{trace.rows.some(row=>replayDiagnostic(row))&&<button type="button" className="trace-drift-jump" onClick={()=>{const row=trace.rows.find(row=>replayDiagnostic(row)?.kind==='changed')??trace.rows.find(row=>replayDiagnostic(row));if(row){setSelected(row.id);setCategory('all');setSearch('');}}}>定位回放事件</button>}</div>
  <div className="trace-layout"><ol className="trace-events">{rows.map(row=><li key={row.id}><button className={`${row.id===selected?'selected ':''}${replayDiagnostic(row)?.kind==='changed'?'replay-drift':''}`} onClick={()=>setSelected(row.id)}><time>{new Date(row.at).toLocaleTimeString()}</time><b>{row.type}</b><small>{labels[row.category]}</small>{replayDiagnostic(row)&&<span className="trace-replay-tag">{replayDiagnostic(row)!.label}</span>}</button></li>)}</ol>
   <article className="trace-detail">{current?<><h4>{current.type}</h4><p>{current.observationId??current.id}</p>{replay&&<aside className="trace-replay-detail" role="note"><h5>{replay.title}</h5><p>{replay.summary}</p><dl>{replay.reason&&<><dt>原因</dt><dd>{replay.reason}</dd></>}{replay.error&&<><dt>错误</dt><dd>{replay.error}</dd></>}{replay.traceId&&<><dt>trace</dt><dd><code>{replay.traceId}</code></dd></>}{replay.environmentHash&&<><dt>environmentHash</dt><dd><code>{replay.environmentHash.slice(0,16)}…</code></dd></>}</dl></aside>}{current.baseline&&<><h5>基线</h5><Artifact path={current.baseline} image/></>}{current.screenshot&&<><h5>实际画面</h5><Artifact path={current.screenshot} image/></>}{current.diff&&<><h5>差异（红色为变化，蓝色为显式遮罩）</h5><Artifact path={current.diff} image/></>}{current.tree&&<Artifact path={current.tree}/>} {current.attachment&&<Artifact path={current.attachment}/>}<details open={!current.screenshot}><summary>事件详情</summary><pre className="json">{JSON.stringify(current.data,null,2)}</pre></details></>:<p>选择一个事件查看证据。</p>}</article></div>
  <h4>断言与证据</h4><div className="trace-checks">{trace.checks.map((check:any,index:number)=><article key={index}><span className={`status status-${check.verdict}`}>{check.verdict}</span><b>{check.description}</b><p>{check.reason}</p>{check.evidence.map((e:any)=><span key={e.id}>{e.eventId?<button onClick={()=>{setSelected(e.eventId);setCategory('all');setSearch('');}}>{e.id}</button>:<code>{e.network?'协议流：':''}{e.id}</code>}</span>)}</article>)}</div>
  <details><summary>协议流（{trace.networkFlowIds.length}）与全部附件（{trace.artifacts.length}）</summary>{trace.networkFlowIds.map(flow=><code key={flow}>{flow} </code>)}{trace.artifacts.map(file=><details key={file}><summary>{file.split('/').at(-1)}</summary><Artifact path={file}/></details>)}</details>
 </section>;
}
