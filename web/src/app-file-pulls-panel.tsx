import React,{useEffect,useRef,useState} from 'react';
import {AppFilePullRequest,AppFilePullOutcome,type AppFilePullOptions,type AppFilePullOutcome as PullOutcome} from '@vela/device/protocol';
import {api,ApiError} from './api';

export default function AppFilePullsPanel({runId,path,platform,requiresTool,prepared,blocked,onBusy,onToolsRemoved,onRecovered}:{runId:string;path:string;platform?:string;requiresTool:boolean;prepared:boolean;blocked:boolean;onBusy:(busy:boolean)=>void;onToolsRemoved:()=>void;onRecovered:()=>void}){
 const key='vela-file-pull:'+runId,mounted=useRef(true),inFlight=useRef(false);
 const [request,setRequest]=useState<AppFilePullOptions>(),[outcome,setOutcome]=useState<PullOutcome>(),[pending,setPending]=useState<PullOutcome[]>([]);
 const [budget,setBudget]=useState(''),[busy,setBusy]=useState(false),[working,setWorking]=useState<'pull'|'save'|'inspect'>(),[error,setError]=useState(''),[message,setMessage]=useState('');
 const [recovery,setRecovery]=useState(false),[inspected,setInspected]=useState(false),[accepted,setAccepted]=useState<string[]>([]);
 useEffect(()=>{mounted.current=true;try{const saved=sessionStorage.getItem(key);if(saved){const original=AppFilePullRequest.parse(JSON.parse(saved));setRequest(original);setBudget(String(original.timeoutMs));setRecovery(true);}}catch{setRecovery(true);setError('保存的下载请求不可读取，请检查原结果并核对现场。');}return()=>{mounted.current=false;};},[key]);
 const disabled=blocked||busy;
 function admit(raw:unknown,expected?:AppFilePullOptions){const value=AppFilePullOutcome.parse(raw);if(value.binding.platform!==platform)throw Error('下载回执与当前平台不符');if(expected&&JSON.stringify(value.request)!==JSON.stringify(expected))throw Error('下载回执与原请求不符');return value;}
 function show(value:PullOutcome){if(!mounted.current)return;setOutcome(value);setInspected(true);if(value.state!=='completed'&&!value.acknowledgedAt)setRecovery(true);}
 async function own(kind:'pull'|'save'|'inspect',run:()=>Promise<void>){
  if(disabled||inFlight.current)return;inFlight.current=true;setBusy(true);setWorking(kind);onBusy(true);setError('');setMessage('');
  try{await run();}catch(error){if(mounted.current)setError((error as Error).message);}finally{inFlight.current=false;if(mounted.current){setBusy(false);setWorking(undefined);onBusy(false);}}
 }
 async function pull(){if(request||recovery||requiresTool&&!prepared)return;await own('pull',async()=>{
  if(!budget)throw Error('请选择完整下载的时间预算');const parsed=AppFilePullRequest.safeParse({transferId:'transfer_'+crypto.randomUUID().replaceAll('-',''),operation:'pull',path,timeoutMs:Number(budget)});if(!parsed.success)throw Error('请输入文件的规范相对路径，并选择有效的时间预算。');const original=parsed.data;
  sessionStorage.setItem(key,JSON.stringify(original));setRequest(original);setOutcome(undefined);setInspected(false);
  try{const value=admit(await api('session.files.pull',{runId,request:original}),original);show(value);if(mounted.current&&value.state!=='completed')onToolsRemoved();}
  catch(error){if(mounted.current){setRecovery(true);if(!(error instanceof ApiError&&error.rejectedBeforeDispatch))onToolsRemoved();}throw error;}
 });}
 async function inspect(){await own('inspect',async()=>{
  const raw=await api('session.files.pull.pending',{runId});if(!Array.isArray(raw.outcomes)||raw.outcomes.length>5000)throw Error('待确认下载列表不合法');
  const values=raw.outcomes.map((value:unknown)=>admit(value)),ids=new Set(values.map((value:PullOutcome)=>value.request.transferId));
  if(ids.size!==values.length||values.some((value:PullOutcome)=>value.state==='completed'||value.acknowledgedAt))throw Error('待确认下载列表与结果状态不符');
  if(mounted.current){setPending(values);setAccepted([]);if(values.length)setRecovery(true);}
  if(request){const result=await api('session.files.pull.outcome',{runId,transferId:request.transferId});if(result.outcome)show(admit(result.outcome,request));else if(mounted.current){setOutcome(undefined);setInspected(true);setRecovery(true);setMessage('尚无持久回执，不表示未执行。核对原路径和现场后再恢复，不重发原请求。');}}
 });}
 async function acknowledge(value:PullOutcome){await own('inspect',async()=>{
  if(!accepted.includes(value.request.transferId))throw Error('请明确接受结果仍未知');const result=admit(await api('session.files.pull.ack',{runId,transferId:value.request.transferId,acceptUnknown:true}),value.request);
  if(!result.acknowledgedAt)throw Error('原文件工具撤销尚未确认');if(mounted.current){setPending(previous=>previous.filter(item=>item.request.transferId!==value.request.transferId));setAccepted([]);if(request?.transferId===value.request.transferId)show(result);onToolsRemoved();}
 });}
 async function recover(){await own('inspect',async()=>{await api('session.recover',{runId});if(mounted.current){setRecovery(false);onRecovered();setMessage('已获取新现场，Android 和 Harmony 请重新准备文件工具。');}});}
 async function remove(){if(!outcome)return;await own('inspect',async()=>{const result=admit(await api('session.files.pull.remove',{runId,transferId:outcome.request.transferId}),outcome.request);if(!result.artifactRemovedAt)throw Error('主机产物清理未确认');show(result);});}
 async function save(){if(!outcome||outcome.state!=='completed'||outcome.artifactRemovedAt)return;await own('save',async()=>{
  const desktop=(window as any).mtestDesktop;if(!desktop?.saveFilePull)throw Error('请在最新 Vela Mac App 中选择保存位置。');
  const value=await desktop.saveFilePull({runId,transferId:outcome.request.transferId});
  if(value.state==='saved'){if(value.transferId!==outcome.request.transferId||value.bytes!==outcome.artifact.bytes||value.sha256!==outcome.artifact.sha256)throw Error('保存结果与原产物不符');if(mounted.current)setMessage('完整文件已保存并核验：'+value.path);}else if(value.state==='cancelled'){if(mounted.current)setMessage('已取消保存，原下载产物仍保留。');}else throw Error('保存结果不可确认');
 });}
 async function cancel(){if(!request||!working)return;try{if(working==='save')await (window as any).mtestDesktop.cancelFilePullSave({runId,transferId:request.transferId});else if(working==='pull')await api('session.files.pull.cancel',{runId,transferId:request.transferId});if(mounted.current)setMessage('已请求取消，等待原操作结束并核对结果。');}catch(error){if(mounted.current)setError((error as Error).message);}}
 const unresolved=pending.length?pending:outcome&&outcome.state!=='completed'&&!outcome.acknowledgedAt?[outcome]:[];
 function fresh(){if(disabled||recovery||unresolved.length||!inspected)return;sessionStorage.removeItem(key);setRequest(undefined);setOutcome(undefined);setInspected(false);setMessage('');setError('');}
 return <fieldset aria-label="完整下载 App 文件"><legend>完整下载 App 文件</legend>
  <p>下载整个文件，校验完整大小和 SHA256。文件读取不是原子快照；下载结果保留在本机，保存后可单独清理。</p>
  <label>完整下载时间预算<select aria-label="完整下载时间预算" value={budget} disabled={disabled||!!request} onChange={event=>setBudget(event.target.value)}><option value="">请选择</option><option value="1000">1 秒</option><option value="30000">30 秒</option><option value="120000">2 分钟</option><option value="600000">10 分钟</option></select></label>
  <button disabled={disabled||!!request||recovery||!budget||requiresTool&&!prepared} onClick={()=>void pull()}>完整下载当前文件</button>
  <button disabled={disabled} onClick={()=>void inspect()}>检查完整下载结果</button>
  {busy&&(working==='pull'||working==='save')&&<button onClick={()=>void cancel()}>{working==='save'?'取消保存':'取消本次完整下载'}</button>}
  {request&&<p>原下载：{request.path} · {request.timeoutMs/1000} 秒 · {request.transferId}</p>}
  {error&&<p role="alert">{error}</p>}{message&&<p role="status">{message}</p>}
  {outcome&&<div aria-label="完整下载结果"><p>{outcome.state==='completed'?'完整下载已完成':'结果仍未知'} · {outcome.request.path}{outcome.acknowledgedAt?' · 原工具已撤销':''}</p>
   {outcome.state==='completed'&&<><p>{outcome.artifact.bytes} 字节 · SHA256 {outcome.artifact.sha256}</p>{outcome.result.changedDuringRead&&<p>源文件在读取期间发生变化。</p>}{outcome.artifactRemovedAt?<p>本机产物已清理，回执仍保留。</p>:<button disabled={disabled} onClick={()=>void save()}>选择位置保存完整文件</button>}</>}
   {!outcome.artifactRemovedAt&&(outcome.state==='completed'||outcome.acknowledgedAt)&&<button disabled={disabled} onClick={()=>void remove()}>清理本机下载产物</button>}
  </div>}
  {unresolved.map(value=><div key={value.request.transferId}><p>{value.request.path} · 下载结果未知</p><label><input type="checkbox" disabled={disabled} checked={accepted.includes(value.request.transferId)} onChange={event=>setAccepted(previous=>event.target.checked?[...previous,value.request.transferId]:previous.filter(id=>id!==value.request.transferId))}/>接受结果仍未知，仅确认撤销原工具</label><button disabled={disabled||!accepted.includes(value.request.transferId)} onClick={()=>void acknowledge(value)}>确认撤销下载工具</button></div>)}
  {recovery&&<button disabled={disabled||unresolved.length>0} onClick={()=>void recover()}>恢复下载现场</button>}
  {request&&<button disabled={disabled||recovery||unresolved.length>0||!inspected} onClick={fresh}>开始新的完整下载</button>}
 </fieldset>;
}
