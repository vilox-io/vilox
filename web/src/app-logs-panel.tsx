import React,{useEffect,useRef,useState} from 'react';
import {AppLogRequest,type AppLogCapture} from '@vela/device/protocol';
import {api} from './api';

export default function AppLogsPanel({runId,manual,disabled}:{runId?:string;manual:boolean;disabled:boolean}){
 const [seconds,setSeconds]=useState('10'),[value,setValue]=useState<AppLogCapture>(),[error,setError]=useState(''),[busy,setBusy]=useState(false);
 const mounted=useRef(true),inFlight=useRef(false);
 useEffect(()=>{mounted.current=true;return()=>{mounted.current=false;};},[]);
 const blocked=!runId||!manual||disabled||busy;
 async function read(){
  if(blocked||inFlight.current)return;
  let options;try{options=AppLogRequest.parse({seconds:Number(seconds)});}catch{setValue(undefined);setError('请选择 1–120 秒的日志范围。');return;}
  inFlight.current=true;setBusy(true);setValue(undefined);setError('');
  try{const result=await api('session.logs',{runId,options});if(mounted.current)setValue(result);}
  catch(error){if(mounted.current){setValue(undefined);setError((error as Error).message);}}
  finally{inFlight.current=false;if(mounted.current)setBusy(false);}
 }
 return <details className="lab-app-logs" aria-label="App 日志"><summary>App 日志</summary>
  {!runId||!manual?<p>在手动现场中读取当前被测 App 的日志。</p>:<>
   <label>日志范围（秒）<input aria-label="日志范围（秒）" type="number" min="1" max="120" value={seconds} disabled={blocked} onChange={event=>setSeconds(event.target.value)}/></label>
   <button disabled={blocked} onClick={()=>void read()}>{busy?'正在读取 App 日志…':'读取 App 日志'}</button>
   {error&&<p role="alert">{error}</p>}
   {value&&<><p>本次读取 {value.entries.length} 条 · 主进程 {value.pid}{value.truncated?' · 已达输出限制':''}</p><p>日志可能未完整记录事件，空结果不能证明事件未发生。</p><pre aria-label="App 日志内容">{value.entries.map(entry=>entry.text).join('\n')||'本次范围内没有可归属的日志记录。'}</pre></>}
  </>}
 </details>;
}
