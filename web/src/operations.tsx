import React,{useState} from 'react';
import {call} from './api';

export interface OperationState {
  activeOperations:{id:string;kind:string;label:string;startedAt:string;cancellationRequested:boolean}[];
  pendingCleanup:{id:string;deviceId?:string;canRetry:boolean;phase:string}[];
  pendingRecovery:{devices:{id:string;deviceId?:string;canRecover:boolean;reason:string}[];proxies:unknown[];networks:{id:string;deviceId?:string;state:string;canRecover:boolean}[]};
}
export function Operations({state,onChanged}:{state:OperationState;onChanged:()=>Promise<void>}){
  const [pending,setPending]=useState<string>(),[error,setError]=useState('');
  const act=async(method:string,id:string)=>{setPending(id);setError('');try{const result=await call<{released?:boolean;unresolved?:string[]}>(method,{id});await onChanged();if(result.released===false)setError('仍有资源等待确认：'+(result.unresolved?.join('；')??id));}catch(error){setError(error instanceof Error?error.message:String(error));}finally{setPending(undefined);}};
  const rows=[...state.pendingCleanup.map(row=>({...row,canRecover:row.canRetry,reason:row.phase==='waiting_for_acquisition'?'正在等待设备获取结束，随后自动清理':row.phase==='network_cleanup'?'网络采集资源仍待清理':'设备资源仍待清理'})),...state.pendingRecovery.networks.filter(row=>row.canRecover).map(row=>({...row,reason:'网络采集资源待恢复：'+row.state})),...state.pendingRecovery.devices.filter(row=>!state.pendingCleanup.some(live=>live.id===row.id))];
  if(!state.activeOperations.length&&!rows.length)return null;
  return <section className="panel operations" aria-label="活动操作与恢复">
    <div className="panel-title"><h2>活动与恢复</h2><span>取消后会等待在途动作结束并清理设备</span></div>
    {error&&<div className="error" role="alert">{error}</div>}
    {state.activeOperations.map(operation=><article key={operation.id}><div><strong>{operation.label}</strong><small>{operation.kind} · {operation.id}</small><span>{operation.cancellationRequested?'正在取消与清理':'正在执行'} · {new Date(operation.startedAt).toLocaleTimeString()}</span></div><button className="secondary" disabled={operation.cancellationRequested||pending===operation.id} onClick={()=>act('operation.cancel',operation.id)}>取消</button></article>)}
    {rows.map((row,index)=><article key={row.id??index}><div><strong>需要恢复 · {row.deviceId??row.id}</strong><small>{row.reason}</small></div>{row.canRecover&&row.id&&<button className="secondary" disabled={pending===row.id} onClick={()=>act('cleanup.retry',row.id!)}>重试清理</button>}</article>)}
  </section>;
}
