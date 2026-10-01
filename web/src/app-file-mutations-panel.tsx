import React,{useEffect,useRef,useState} from 'react';
import {AppFileMutationRequest,AppFileMutationOutcome,type AppFileMutationOptions} from '@vela/device/protocol';
import {api,ApiError} from './api';

export default function AppFileMutationsPanel({runId,path,requiresTool,prepared,blocked,onToolsRemoved,onBusy,onMutation}:{runId:string;path:string;requiresTool:boolean;prepared:boolean;blocked:boolean;onToolsRemoved:()=>void;onBusy:(value:boolean)=>void;onMutation:()=>void}){
 const key='vela-file-mutation:'+runId,mounted=useRef(true),inFlight=useRef(false);
 const [operation,setOperation]=useState<'mkdir'|'remove'>('mkdir'),[mode,setMode]=useState(''),[timeout,setTimeout]=useState(''),[confirmRemove,setConfirmRemove]=useState(false);
 const [request,setRequest]=useState<AppFileMutationOptions>(),[outcome,setOutcome]=useState<AppFileMutationOutcome>(),[pending,setPending]=useState<AppFileMutationOutcome[]>([]);
 const [busy,setBusy]=useState(false),[error,setError]=useState(''),[recovery,setRecovery]=useState(false),[inspected,setInspected]=useState(false),[accepted,setAccepted]=useState<string[]>([]);
 useEffect(()=>{mounted.current=true;try{const saved=sessionStorage.getItem(key);if(saved){const original=AppFileMutationRequest.parse(JSON.parse(saved));setRequest(original);setOperation(original.operation);setMode(String(original.operation==='mkdir'?original.parents:original.recursive));setTimeout(String(original.timeoutMs));setConfirmRemove(original.operation==='remove');setRecovery(true);}}catch{setError('保存的修改请求不可读取，请检查待确认结果并核对现场。');setRecovery(true);}return()=>{mounted.current=false;};},[key]);
 const disabled=blocked||busy;
 const admit=(raw:unknown,id?:string)=>{const value=AppFileMutationOutcome.parse(raw);if(id&&value.request.mutationId!==id)throw Error('文件回执不属于本次修改');return value;};
 async function own(run:()=>Promise<void>){
  if(disabled||inFlight.current)return;inFlight.current=true;setBusy(true);onBusy(true);setError('');
  try{await run();}catch(error){if(mounted.current)setError((error as Error).message);}finally{inFlight.current=false;if(mounted.current){setBusy(false);onBusy(false);}}
 }
 function show(value:AppFileMutationOutcome){if(!mounted.current)return;setOutcome(value);setInspected(true);if(['intent','unknown'].includes(value.state)&&!value.acknowledgedAt)setRecovery(true);}
 async function mutate(){
  if(request||recovery||requiresTool&&!prepared)return;
  await own(async()=>{
   const value=AppFileMutationRequest.parse({mutationId:'mutation_'+crypto.randomUUID().replaceAll('-',''),operation,path,timeoutMs:Number(timeout),...(operation==='mkdir'?{parents:mode==='true'}:{recursive:mode==='true'})});
   if(!['true','false'].includes(mode)||!timeout||operation==='remove'&&!confirmRemove)throw Error('请选择修改方式和预算，删除需明确确认。');
   // Store before HTTP. A lost reply/remount retains the same inspection ID,
   // and no UI action silently sends this request again.
   sessionStorage.setItem(key,JSON.stringify(value));setRequest(value);setOutcome(undefined);setInspected(false);onMutation();
   try{const result=admit(await api('session.files.mutate',{runId,request:value}),value.mutationId);if(JSON.stringify(result.request)!==JSON.stringify(value))throw Error('修改回执与请求不匹配');show(result);if(mounted.current&&['intent','unknown'].includes(result.state))onToolsRemoved();}
   catch(error){if(mounted.current){setRecovery(true);if(!(error instanceof ApiError&&error.rejectedBeforeDispatch))onToolsRemoved();}throw error;}
  });
 }
 async function inspect(){await own(async()=>{
  const raw=await api('session.files.pending',{runId}),values=(raw.outcomes as unknown[]).map(value=>admit(value));if(mounted.current){setPending(values);setAccepted([]);if(values.length)setRecovery(true);}
  if(request){const raw=await api('session.files.outcome',{runId,mutationId:request.mutationId});if(raw.outcome)show(admit(raw.outcome,request.mutationId));else if(mounted.current){setOutcome(undefined);setInspected(true);setError('尚无持久结果，不表示未执行。请先核对路径与现场，不要重试上次修改。');}}
 });}
 async function acknowledge(value:AppFileMutationOutcome){await own(async()=>{
  if(!accepted.includes(value.request.mutationId))throw Error('请明确接受结果仍未知。');
  const result=admit(await api('session.files.ack',{runId,mutationId:value.request.mutationId,acceptUnknown:true}),value.request.mutationId);if(!result.acknowledgedAt)throw Error('撤销确认未完成');
  if(mounted.current){setPending(previous=>previous.filter(item=>item.request.mutationId!==value.request.mutationId));setAccepted([]);if(request?.mutationId===value.request.mutationId)show(result);onToolsRemoved();}
 });}
 async function recover(){await own(async()=>{await api('session.recover',{runId});if(mounted.current)setRecovery(false);});}
 function fresh(){if(disabled||recovery||pending.length||!inspected)return;sessionStorage.removeItem(key);setRequest(undefined);setOutcome(undefined);setInspected(false);setConfirmRemove(false);setError('');}
 const unresolved=pending.length?pending:outcome&&['intent','unknown'].includes(outcome.state)&&!outcome.acknowledgedAt?[outcome]:[];
 return <fieldset aria-label="修改 App 文件"><legend>修改 App 文件</legend>
  <p>修改当前 App 的数据。创建和删除不是原子事务；结果未知时不会重试。请先核对路径。</p>
  <label>文件修改操作<select aria-label="文件修改操作" disabled={disabled||!!request} value={operation} onChange={event=>{setOperation(event.target.value as 'mkdir'|'remove');setMode('');setConfirmRemove(false);}}><option value="mkdir">创建目录</option><option value="remove">删除路径</option></select></label>
  <label>{operation==='mkdir'?'创建父目录':'递归删除'}<select aria-label="文件修改方式" value={mode} disabled={disabled||!!request} onChange={event=>setMode(event.target.value)}><option value="">请选择</option><option value="false">否</option><option value="true">是</option></select></label>
  <label>修改时间预算<select aria-label="文件修改预算" disabled={disabled||!!request} value={timeout} onChange={event=>setTimeout(event.target.value)}><option value="">请选择</option><option value="1000">1 秒</option><option value="5000">5 秒</option><option value="10000">10 秒</option></select></label>
  {operation==='remove'&&<label><input type="checkbox" aria-label="确认删除当前路径" disabled={disabled||!!request} checked={confirmRemove} onChange={event=>setConfirmRemove(event.target.checked)}/>确认删除当前路径及已选择范围</label>}
  <button disabled={disabled||!!request||recovery||!mode||!timeout||requiresTool&&!prepared||operation==='remove'&&!confirmRemove} onClick={()=>void mutate()}>{operation==='mkdir'?'创建此目录':'删除此路径'}</button>
  <button disabled={disabled} onClick={()=>void inspect()}>检查文件修改结果</button>
  {error&&<p role="alert">{error}</p>}
  {request&&<p>本次修改：{request.operation==='mkdir'?'创建':'删除'} {request.path}</p>}
  {outcome&&<p aria-label="文件修改结果">{outcome.state==='completed'?'已完成':outcome.state==='rejected'?'派发前已拒绝':'结果仍未知'} · {outcome.request.path}{outcome.acknowledgedAt?' · 已确认工具撤销，原结果保持未知':''}</p>}
  {unresolved.map(value=><div key={value.request.mutationId} aria-label="待确认文件修改"><p>{value.request.operation==='mkdir'?'创建':'删除'} {value.request.path} · 结果未知</p><label><input type="checkbox" aria-label={'接受未知结果 '+value.request.path} disabled={disabled} checked={accepted.includes(value.request.mutationId)} onChange={event=>setAccepted(ids=>event.target.checked?[...ids,value.request.mutationId]:ids.filter(id=>id!==value.request.mutationId))}/>接受结果仍未知，仅确认撤销工具，不重放修改</label><button disabled={disabled||!accepted.includes(value.request.mutationId)} onClick={()=>void acknowledge(value)}>确认撤销并保留未知结果</button></div>)}
  {recovery&&<><p role="status">核对待确认结果并释放工具后，恢复连接获取新现场。恢复不会重放或把未知结果改成成功。</p><button disabled={disabled||unresolved.length>0} onClick={()=>void recover()}>恢复文件操作现场</button></>}
  {request&&<button disabled={disabled||recovery||unresolved.length>0||!inspected} onClick={fresh}>开始新的文件修改</button>}
 </fieldset>;
}
