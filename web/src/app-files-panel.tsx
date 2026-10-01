import React,{useEffect,useRef,useState} from 'react';
import {AppFileRequest,AppFileResult,AppFilePreparation,AppFileRelease,type AppFileCapture,type AppFilePrepared} from '@vela/device/protocol';
import {api,ApiError} from './api';
import AppFileMutationsPanel from './app-file-mutations-panel';
import AppFilePullsPanel from './app-file-pulls-panel';
import AppFilePushesPanel from './app-file-pushes-panel';

export default function AppFilesPanel({runId,platform,kind,manual,disabled}:{runId?:string;platform?:string;kind?:string;manual:boolean;disabled:boolean}){
 const [path,setPath]=useState('.'),[value,setValue]=useState<AppFileCapture>(),[error,setError]=useState(''),[busy,setBusy]=useState(false);
 const [mutationBusy,setMutationBusy]=useState(false);
 const [pullBusy,setPullBusy]=useState(false);
 const [pushBusy,setPushBusy]=useState(false);
 const [prepared,setPrepared]=useState<AppFilePrepared>(),[uncertain,setUncertain]=useState(false),[lifecycleMessage,setLifecycleMessage]=useState('');
 const mounted=useRef(true),inFlight=useRef(false),scopeRef=useRef('');
 const scope=JSON.stringify([runId,manual,platform,kind]);scopeRef.current=scope;
 useEffect(()=>{mounted.current=true;return()=>{mounted.current=false;};},[]);
 useEffect(()=>{setMutationBusy(false);setPullBusy(false);setPushBusy(false);setPath('.');setValue(undefined);setError('');setPrepared(undefined);setUncertain(false);setLifecycleMessage('');},[scope]);
 const supported=['android','ios','harmony'].includes(platform??'')&&kind==='simulator',requiresTool=platform==='android'||platform==='harmony',blocked=!supported||!runId||!manual||disabled||busy||mutationBusy||pullBusy||pushBusy,
  readBlocked=blocked||requiresTool&&(!prepared||uncertain);
 async function lifecycle(preparing:boolean){
  if(blocked||inFlight.current||preparing&&(!!prepared||uncertain))return;
  inFlight.current=true;setBusy(true);setValue(undefined);setError('');setLifecycleMessage('');
  try{
   const raw=await api(preparing?'session.files.prepare':'session.files.release',{runId});
   if(preparing){const result=AppFilePreparation.parse(raw);if(result.source!==(platform==='android'?'android-run-as':'harmony-debug-bundle'))throw Error('文件工具结果与当前平台不一致。');if(mounted.current&&scopeRef.current===scope){setPrepared(result);setUncertain(false);setLifecycleMessage('文件工具已准备，可读取当前 App。');}}
   else{AppFileRelease.parse(raw);if(mounted.current&&scopeRef.current===scope){setPrepared(undefined);setUncertain(false);setLifecycleMessage('文件工具已释放。其他未确认操作仍需恢复连接并核对现场。');}}
  }catch(error){if(mounted.current&&scopeRef.current===scope){setError((error as Error).message);if(!(error instanceof ApiError&&error.rejectedBeforeDispatch)){setPrepared(undefined);setUncertain(true);}}}
  finally{inFlight.current=false;if(mounted.current)setBusy(false);}
 }
 async function read(operation:'list'|'read',relative=path){
  if(readBlocked||inFlight.current)return;
  let request;try{request=AppFileRequest.parse({operation,path:relative});}catch{setValue(undefined);setError('请输入规范相对路径；根目录用 .，读取文件需指定文件路径。');return;}
  inFlight.current=true;setBusy(true);setValue(undefined);setError('');
  try{const result=AppFileResult.parse(await api('session.files',{runId,request}));if(result.operation!==request.operation||result.path!==request.path)throw Error('App 文件结果与本次请求不一致。');if(mounted.current&&scopeRef.current===scope)setValue(result);}
  catch(error){if(mounted.current&&scopeRef.current===scope){setValue(undefined);setError((error as Error).message);if(requiresTool){setPrepared(undefined);setUncertain(true);}}}
  finally{inFlight.current=false;if(mounted.current)setBusy(false);}
 }
 function download(){
  if(!value||value.operation!=='read')return;
  const decoded=atob(value.data),bytes=Uint8Array.from(decoded,char=>char.charCodeAt(0)),url=URL.createObjectURL(new Blob([bytes],{type:'application/octet-stream'}));
  const link=document.createElement('a');link.href=url;link.download=value.path.split('/').at(-1)||'app-file.bin';link.click();URL.revokeObjectURL(url);
 }
 return <details className="lab-app-files" aria-label="App 文件"><summary>App 文件</summary>
  {!supported?<p>App 文件当前支持 Android、iOS 和 Harmony 本机模拟器。平台与 App 的可用范围由准备或读取结果确认。</p>:!runId||!manual?<p>在手动现场中读取当前被测 App 的数据文件。</p>:<>
   {requiresTool&&<><p>{platform==='harmony'?'Harmony 仅覆盖所选可调试 App 的 EL2 base，工具暂存于设备临时目录。':'Android 仅覆盖所选当前用户的可调试 App 数据，工具暂存于 App 缓存。'}读取前需显式准备，结束时释放。</p>
    <button disabled={blocked||!!prepared||uncertain} onClick={()=>void lifecycle(true)}>准备文件工具</button><button disabled={blocked} onClick={()=>void lifecycle(false)}>释放文件工具</button>
    {uncertain&&<p role="status">文件工具状态未确认。先释放并核对结果；清理未确认时不能重新准备或交接设备。</p>}{lifecycleMessage&&<p role="status">{lifecycleMessage}</p>}
   </>}
   <label>App 相对路径<input aria-label="App 相对路径" value={path} disabled={blocked} onChange={event=>{setPath(event.target.value);setValue(undefined);setError('');}}/></label>
   <button disabled={readBlocked} onClick={()=>void read('list')}>{busy?'正在处理 App 文件…':'列出目录'}</button><button disabled={readBlocked} onClick={()=>void read('read')}>读取文件</button>
   <AppFileMutationsPanel key={scope} runId={runId} path={path} requiresTool={requiresTool} prepared={!!prepared&&!uncertain} blocked={blocked} onBusy={setMutationBusy} onMutation={()=>setValue(undefined)} onToolsRemoved={()=>{setPrepared(undefined);setValue(undefined);setLifecycleMessage('');if(requiresTool)setUncertain(true);}}/>
   <AppFilePullsPanel key={'pull:'+scope} runId={runId} path={path} platform={platform} requiresTool={requiresTool} prepared={!!prepared&&!uncertain} blocked={blocked} onBusy={setPullBusy} onToolsRemoved={()=>{setPrepared(undefined);setValue(undefined);setLifecycleMessage('');if(requiresTool)setUncertain(true);}} onRecovered={()=>{setPrepared(undefined);setValue(undefined);setLifecycleMessage('');if(requiresTool)setUncertain(false);}}/>
   <AppFilePushesPanel key={'push:'+scope} runId={runId} path={path} platform={platform} requiresTool={requiresTool} prepared={!!prepared&&!uncertain} blocked={blocked} onBusy={setPushBusy} onMutation={()=>setValue(undefined)} onToolsRemoved={()=>{setPrepared(undefined);setValue(undefined);setLifecycleMessage('');if(requiresTool)setUncertain(true);}} onRecovered={()=>{setPrepared(undefined);setValue(undefined);setLifecycleMessage('');if(requiresTool)setUncertain(false);}}/>
   {error&&<p role="alert">{error}</p>}
   {value&&<div aria-label="App 文件结果"><p>{value.path}{value.truncated?' · 已截断':''}</p><p>文件与目录不是原子快照，空列表不能证明文件不存在。</p>
    {value.operation==='list'?<><p>{value.entries.length} 个条目</p><ul>{value.entries.map(entry=><li key={entry.name}><span>{entry.name} · {entry.kind} · {entry.size} 字节</span>{['file','directory'].includes(entry.kind)&&<button disabled={readBlocked} onClick={()=>{setPath(entry.path);void read(entry.kind==='directory'?'list':'read',entry.path);}}>{entry.kind==='directory'?'打开目录':'读取此文件'}</button>}</li>)}</ul></>:
     <><p>{value.bytes} 字节 · SHA256 {value.sha256}</p>{value.changedDuringRead&&<p role="status">文件在读取期间发生变化。</p>}<button disabled={blocked} onClick={download}>{value.truncated?'下载已读取的部分':'下载已读取的内容'}</button><pre aria-label="App 文件二进制内容">{value.data||'空文件'}</pre></>}
   </div>}
  </>}
 </details>;
}
