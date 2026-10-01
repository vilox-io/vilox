import React, {useEffect, useRef, useState} from 'react';
import {api} from './api';
import type {Device} from '../../src/contracts';
type Recovery = {id:string;runId:string;state:string;canRecover:boolean;reason:string};
export default function ProxyRecovery({device,active}:{device:Device;active:boolean}){
 const request=useRef(0);
 const [records,setRecords]=useState<Recovery[]>([]),[error,setError]=useState(''),[notice,setNotice]=useState(''),[busy,setBusy]=useState(false);
 async function refresh(){
  const sequence=++request.current;setError('');
  try{const result=await api('proxy.status',{deviceId:device.id});if(sequence===request.current)setRecords(result);}
  catch(e:any){if(sequence===request.current)setError(e.message);}
 }
 useEffect(()=>{
  setRecords([]);setNotice('');void refresh();
  return()=>{request.current++;};
 },[device.id,active]);
 async function recover(record:Recovery){
  request.current++;setBusy(true);setError('');setNotice('');
  try{await api('proxy.recover',{leaseId:record.id,device});setRecords(await api('proxy.status',{deviceId:device.id}));setNotice('代理已恢复，原测试不会自动重跑。');}
  catch(e:any){setError(e.message)}finally{setBusy(false)}
 }
 if(!records.length&&!error&&!notice)return null;
 return <section className="lab-proxy-recovery" aria-label="代理恢复"><strong>设备网络恢复</strong><button disabled={busy} onClick={()=>void refresh()}>重新检查</button>
 {records.map(record=><div key={record.id}><p>{record.reason}</p><small>关联运行：{record.runId}</small><button disabled={busy||active||device.status!=='device'||!record.canRecover} onClick={()=>void recover(record)}>{busy?'正在恢复…':'恢复原代理'}</button></div>)}
 {active&&records.length>0&&<p>请先结束当前设备任务。</p>}
 {error&&<p role="alert">{error}</p>}{notice&&<p role="status">{notice}</p>}
 </section>;
}
