import React,{useEffect,useRef,useState} from 'react';
import {AppLogRequest,type AppLogCapture} from '@vela/device/protocol';
import {api} from './api';

export default function AppLogsPanel({runId,manual,disabled}:{runId?:string;manual:boolean;disabled:boolean}){
 const [seconds,setSeconds]=useState('10'),[mode,setMode]=useState<'recent'|'follow'>('recent'),[value,setValue]=useState<AppLogCapture>(),[error,setError]=useState(''),[busy,setBusy]=useState(false);
 const mounted=useRef(true),inFlight=useRef(false),capture=useRef<string|undefined>(undefined);
 useEffect(()=>{mounted.current=true;return()=>{mounted.current=false;const captureId=capture.current;if(captureId&&runId)void api('session.logs.cancel',{runId,captureId}).catch(()=>{});};},[runId]);
 const blocked=!runId||!manual||disabled||busy;
 async function read(){
  if(blocked||inFlight.current)return;
  let options;try{options=AppLogRequest.parse(mode==='follow'?{mode,captureId:'logs_'+crypto.randomUUID().replaceAll('-',''),durationMs:Number(seconds)*1000,timeoutMs:Number(seconds)*1000+10000}:{seconds:Number(seconds)});}catch{setValue(undefined);setError('请选择 1–120 秒的日志范围或跟随时长。');return;}
  inFlight.current=true;capture.current=options.captureId;setBusy(true);setValue(undefined);setError('');
  try{const result=await api('session.logs',{runId,options});if(mounted.current)setValue(result);}
  catch(error){if(mounted.current){setValue(undefined);setError((error as Error).message);}}
  finally{inFlight.current=false;capture.current=undefined;if(mounted.current)setBusy(false);}
 }
 async function cancel(){const captureId=capture.current;if(!captureId)return;try{await api('session.logs.cancel',{runId,captureId});}catch(error){if(mounted.current)setError((error as Error).message);}}
 return <details className="lab-app-logs" aria-label="App 日志"><summary>App 日志</summary>
  {!runId||!manual?<p>在手动现场中读取当前被测 App 的日志。</p>:<>
   <label>日志方式<select aria-label="日志方式" value={mode} disabled={blocked} onChange={event=>setMode(event.target.value as 'recent'|'follow')}><option value="recent">近期日志</option><option value="follow">持续跟随</option></select></label>
   <label>{mode==='follow'?'跟随时长（秒）':'日志范围（秒）'}<input aria-label={mode==='follow'?'跟随时长（秒）':'日志范围（秒）'} type="number" min="1" max="120" value={seconds} disabled={blocked} onChange={event=>setSeconds(event.target.value)}/></label>
   <button disabled={blocked} onClick={()=>void read()}>{busy?mode==='follow'?'正在跟随 App 日志…':'正在读取 App 日志…':mode==='follow'?'跟随 App 日志':'读取 App 日志'}</button>
   {busy&&capture.current&&<button onClick={()=>void cancel()}>停止本次日志跟随</button>}
   {error&&<p role="alert">{error}</p>}
   {value&&<><p>本次读取 {value.entries.length} 条 · 主进程 {value.pid}{value.endReason==='duration'?' · 跟随时长已结束':''}{value.truncated?' · 已达输出限制':''}</p><p>日志可能未完整记录事件，空结果不能证明事件未发生。</p><pre aria-label="App 日志内容">{value.entries.map(entry=>entry.text).join('\n')||'本次范围内没有可归属的日志记录。'}</pre></>}
  </>}
 </details>;
}
