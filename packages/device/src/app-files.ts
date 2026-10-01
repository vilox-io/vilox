import {spawn,type ChildProcess} from 'node:child_process';
import {createHash} from 'node:crypto';
import {lstat,readFile} from 'node:fs/promises';
import path from 'node:path';
import type {Readable,Writable} from 'node:stream';
import {finished} from 'node:stream/promises';
import {nativeAsset} from './native-assets.js';
import {AppFileResult,NativeAppFileResult,type AppFileOptions,type AppFileCapture} from './app-files-contract.js';
import {ActionRejectedError} from './errors.js';
export {AppFileRequest,AppFileResult} from './app-files-contract.js';
export type {AppFileOptions,AppFileCapture} from './app-files-contract.js';

export class AppFileCancelledError extends ActionRejectedError {}
export class AppFileOwnershipError extends Error {}
export async function verifiedAppFileAsset(key:'darwin-arm64'|'linux-arm64'|'linux-amd64',budget:AppFileBudget,requireGate=false,mutation?:'mutation'|'protected-mutation',transfer=false,push=false,streamPush=false){
 const base=nativeAsset('app-files'),manifest=JSON.parse(await budget.read(()=>readFile(path.join(base,'manifest.json'),'utf8'))),target=manifest.targets?.[key];
 if(manifest.protocol!==1||requireGate&&manifest.gateProtocol!==1||manifest.kind!=='vela-app-files'||target?.file!==key+'/vela-app-files'||!Number.isSafeInteger(target.bytes)||target.bytes<=0||!/^[a-f0-9]{64}$/.test(target.sha256))throw new ActionRejectedError('App 文件工具 manifest 或 gate 协议无效');
 if(mutation&&(manifest.mutationProtocol!==1||mutation==='protected-mutation'&&manifest.protectionProtocol!==1))throw new ActionRejectedError('App file mutation/protection protocol is unavailable');
 if(transfer&&manifest.transferProtocol!==1)throw new ActionRejectedError('Complete App file transfer protocol is unavailable');
 if(push&&(manifest.pushProtocol!==1||manifest.pushProtectionProtocol!==1))throw new ActionRejectedError('Protected App file push protocol is unavailable');
 if(streamPush&&(!push||manifest.pushStreamProtocol!==1||manifest.pushCleanupProtocol!==1))throw new ActionRejectedError('Streamed App file upload protocol is unavailable');
 const file=path.join(base,target.file),info=await budget.read(()=>lstat(file));if(!info.isFile()||info.isSymbolicLink())throw new ActionRejectedError('App 文件工具不是普通文件');
 const bytes=await budget.read(()=>readFile(file));if(bytes.length!==target.bytes||createHash('sha256').update(bytes).digest('hex')!==target.sha256)throw new ActionRejectedError('App 文件工具完整性校验失败');
 return{file,sha256:target.sha256 as string,bytes:target.bytes as number};
}
/** A deadline stops new reads; the current read must settle before its caller releases ownership. */
export class AppFileBudget {
 readonly controller=new AbortController();
 private deadline:number;private timer:ReturnType<typeof setTimeout>;private timedOut=false;
 private abort=()=>{clearTimeout(this.timer);this.controller.abort();};
 constructor(timeoutMs:number,private external?:AbortSignal){
  this.deadline=performance.now()+timeoutMs;
  this.timer=setTimeout(()=>{if(!this.controller.signal.aborted){this.timedOut=true;this.controller.abort();}},timeoutMs);
  external?.addEventListener('abort',this.abort,{once:true});if(external?.aborted)this.abort();
 }
 check(){
  if(this.controller.signal.aborted&&!this.timedOut)throw new AppFileCancelledError('App 文件读取已取消');
  if(this.timedOut||performance.now()>=this.deadline){this.timedOut=true;this.controller.abort();throw new ActionRejectedError('App 文件整次读取超过预算，未返回部分成功结果');}
 }
 async read<T>(fn:(timeout:number,signal:AbortSignal)=>Promise<T>,cap=Infinity){
  this.check();const timeout=Math.min(cap,Math.max(1,Math.ceil(this.deadline-performance.now())));
  try{const result=await fn(timeout,this.controller.signal);this.check();return result;}catch(error){if(error instanceof AppFileOwnershipError)throw error;this.check();throw error;}
 }
 close(){clearTimeout(this.timer);this.external?.removeEventListener('abort',this.abort);}
}

function validateNative(value:unknown,options:AppFileOptions){
 const result=NativeAppFileResult.parse(value);
 if(result.operation!==options.operation||result.path!==options.path)throw new ActionRejectedError('App 文件结果与请求不一致');
 if(result.operation==='list'&&options.operation==='list'){
  if(result.entries.length>options.maxEntries||Buffer.byteLength(JSON.stringify(result))>options.maxBytes||result.truncated===result.listingComplete||
   new Set(result.entries.map(entry=>entry.name)).size!==result.entries.length||
   result.entries.some(entry=>entry.path!==(options.path==='.'?'':options.path+'/')+entry.name))throw new ActionRejectedError('App 目录结果超过边界或路径归属不一致');
 }else if(result.operation==='read'&&options.operation==='read'){
  const bytes=Buffer.from(result.data,'base64');
  if(bytes.toString('base64')!==result.data||bytes.length!==result.bytes||bytes.length>options.maxBytes||
   result.sha256!==createHash('sha256').update(bytes).digest('hex'))throw new ActionRejectedError('App 文件结果的字节或 SHA256 不一致');
 }
 return result;
}
export function parseAppFileFrames(raw:Buffer,owner:string,uid:number,options:AppFileOptions){
 let text:string;try{text=new TextDecoder('utf-8',{fatal:true}).decode(raw);}catch{throw new ActionRejectedError('App 文件协议不是有效 UTF-8');}
 const lines=text.split('\n');if(lines.length!==3||lines[2]!=='')throw new ActionRejectedError('App 文件协议必须只有两帧');
 let first:any,second:any;try{first=JSON.parse(lines[0]!);second=JSON.parse(lines[1]!);}catch{throw new ActionRejectedError('App 文件协议 JSON 无效');}
 if(!first||Object.keys(first).sort().join(',')!=='owner,pid,protocol,uid'||first.protocol!==1||first.owner!==owner||first.uid!==uid||
  !Number.isSafeInteger(first.pid)||first.pid<=0)throw new ActionRejectedError('App 文件工具归属不一致');
 if(second&&Object.hasOwn(second,'error')){
  if(Object.keys(second).sort().join(',')!=='error,protocol'||second.protocol!==1||
   !['INVALID_INVOCATION','INVALID_REQUEST','CONTAINER_UNAVAILABLE','CONTAINER_CHANGED','PATH_OR_FILE_UNAVAILABLE','GATE_UNAVAILABLE','GATE_REVOKED'].includes(second.error))throw new ActionRejectedError('App 文件错误协议无效');
  throw new ActionRejectedError('App 文件读取拒绝：'+second.error);
 }
 if(options.operation==='list'&&Buffer.byteLength(lines[1]!)>options.maxBytes)throw new ActionRejectedError('App 目录原始结果超过字节边界');
 return{pid:first.pid as number,result:validateNative(second,options)};
}
export function parseAppFileGateFrames(raw:Buffer,owner:string,uid:number,gateIdentity:string,gateToken:string,state:'drained'|'revoked'){
 let text:string;try{text=new TextDecoder('utf-8',{fatal:true}).decode(raw);}catch{throw new AppFileOwnershipError('App file gate receipt is not UTF-8; ownership retained');}
 const lines=text.split('\n');if(lines.length!==3||lines[2]!=='')throw new AppFileOwnershipError('App file gate receipt is incomplete; ownership retained');
 let first:any,second:any;try{first=JSON.parse(lines[0]!);second=JSON.parse(lines[1]!);}catch{throw new AppFileOwnershipError('App file gate receipt is invalid; ownership retained');}
 if(!first||Object.keys(first).sort().join(',')!=='owner,pid,protocol,uid'||first.protocol!==1||first.owner!==owner||first.uid!==uid||!Number.isSafeInteger(first.pid)||first.pid<=0||
  !second||Object.keys(second).sort().join(',')!=='gateIdentity,gateToken,protocol,state'||second.protocol!==1||second.gateIdentity!==gateIdentity||second.gateToken!==gateToken||second.state!==state)
  throw new AppFileOwnershipError('App file gate receipt does not confirm the admitted owner/inode/state; ownership retained');
 return first.pid as number;
}
export function validateAppFileCapture(value:unknown,appId:string,deviceId:string,platform:string,options:AppFileOptions):AppFileCapture{
 const result=AppFileResult.parse(value),{appId:_,deviceId:__,source,scope,containerIdentity,helperSha256,startedAt,endedAt,warnings,...native}=result;
 if(result.appId!==appId||result.deviceId!==deviceId||source!==({android:'android-run-as',ios:'ios-simctl-container',harmony:'harmony-debug-bundle'} as Record<string,string>)[platform]||
  scope!==(platform==='harmony'?'el2-base':'app-data')||Date.parse(endedAt)<Date.parse(startedAt))throw new ActionRejectedError('App 文件结果不属于当前会话');
 validateNative(native,options);return result;
}

const sleep=(ms:number)=>new Promise(resolve=>setTimeout(resolve,ms));
export type AppFileInputProducer=(stdin:Writable,pid:number|undefined,signal:AbortSignal)=>Promise<void>;
function alive(child:ChildProcess){if(!child.pid)return false;try{process.kill(-child.pid,0);return true;}catch(error:any){if(error.code==='ESRCH')return false;if(error.code==='EPERM')return true;throw error;}}
function kill(child:ChildProcess,signal:'SIGTERM'|'SIGKILL'){if(child.pid)try{process.kill(-child.pid,signal);}catch(error:any){if(error.code!=='ESRCH')throw error;}}
/** Kept by the driver. An unconfirmed cleanup blocks its close and lease release, including after read rejection. */
export class AppFileProcessOwner {
 private processes=new Set<ChildProcess>();
 private consuming=new Set<ChildProcess>();
 assertClosed(){if(this.consuming.size)throw new AppFileOwnershipError('App file stream consumer is still pending; device ownership must be retained');for(const child of this.processes){if(alive(child))throw new AppFileOwnershipError('App file process cleanup is unconfirmed; device ownership must be retained');this.processes.delete(child);}}
 async capture(file:string,args:string[],timeoutMs:number,maxBytes:number,signal?:AbortSignal){
  const captured=await this.stream(file,args,timeoutMs,async stdout=>{
   let bytes=0;const parts:Buffer[]=[];
   for await(const part of stdout){const buffer=Buffer.from(part);if(bytes+buffer.length>maxBytes)throw new ActionRejectedError('App 文件协议输出超过边界，未返回部分成功结果');bytes+=buffer.length;parts.push(buffer);}
   return Buffer.concat(parts);
  },signal);
  return{raw:captured.value,pid:captured.pid,code:captured.code,signal:captured.signal};
 }
 /** A streaming consumer owns each pending sink write. Close/lease handoff
  * waits for both consumer completion and process-group drainage. */
 async duplex<T>(file:string,args:string[],timeoutMs:number,produce:AppFileInputProducer,consume:(stdout:Readable,pid:number|undefined)=>Promise<T>,signal?:AbortSignal){
  return this.stream(file,args,timeoutMs,consume,signal,produce);
 }
 async stream<T>(file:string,args:string[],timeoutMs:number,consume:(stdout:Readable,pid:number|undefined)=>Promise<T>,signal?:AbortSignal,produce?:AppFileInputProducer){
  this.assertClosed();if(process.platform==='win32')throw new ActionRejectedError('App 文件工具需要 Unix 进程组');
  if(signal?.aborted)throw new AppFileCancelledError('App 文件读取已取消，未启动进程');
  const child=spawn(file,args,{detached:true,stdio:[produce?'pipe':'ignore','pipe','pipe']});this.processes.add(child);this.consuming.add(child);
  const inputController=new AbortController();
  let reason:'cancelled'|'timeout'|'consumer'|'producer'|undefined,startError:Error|undefined,terminationError:Error|undefined;
  let producerError:unknown,producerFailed=false;
  let killTimer:ReturnType<typeof setTimeout>|undefined;
  // Signal failures must never escape EventTarget/timer callbacks and crash
  // the host. Keep ownership until exit and process-group drain are confirmed.
  const terminate=(signal:'SIGTERM'|'SIGKILL')=>{try{if(alive(child))kill(child,signal);}catch(error:any){terminationError=new AppFileOwnershipError('App file process-group termination failed: '+String(error.code??error));}};
  const stop=(why:typeof reason)=>{if(reason)return;reason=why;clearTimeout(timer);inputController.abort();child.stdin?.destroy();terminate('SIGTERM');killTimer=setTimeout(()=>terminate('SIGKILL'),300);};
  const timer=setTimeout(()=>stop('timeout'),timeoutMs),abort=()=>stop('cancelled');
  signal?.addEventListener('abort',abort,{once:true});if(signal?.aborted)abort();
  child.once('error',error=>{startError=error;if(produce)stop('producer');});
  child.stdin?.on('error',error=>{producerFailed=true;producerError=error;stop('producer');});
  // Neither native private paths nor transport diagnostics are returned to users.
  child.stderr!.on('data',()=>{});
  const closed=new Promise<{code:number|null;signal:NodeJS.Signals|null}>(resolve=>child.once('close',(code,signal)=>resolve({code,signal})));
  let value:T|undefined,consumerError:unknown,consumerFailed=false;
  const consumeOutput=async()=>{try{value=await consume(child.stdout!,child.pid);}catch(error){consumerFailed=true;consumerError=error;stop('consumer');}};
  const supplyInput=async()=>{
   if(!produce)return;
   try{
    await produce(child.stdin!,child.pid,inputController.signal);
    if(!child.stdin!.writableEnded)child.stdin!.end();
    await finished(child.stdin!,{cleanup:true,readable:false});
   }catch(error){producerFailed=true;producerError=error;stop('producer');}
  };
  // Native exit alone is insufficient: a producer may still own a pending
  // source read/write after the child has stopped accepting input.
  await Promise.all([consumeOutput(),supplyInput()]);
  const exit=await closed;
  clearTimeout(timer);if(killTimer)clearTimeout(killTimer);signal?.removeEventListener('abort',abort);
  if(alive(child)){terminate('SIGKILL');const until=performance.now()+1000;while(alive(child)&&performance.now()<until)await sleep(10);}
  this.consuming.delete(child);this.assertClosed();
  if(terminationError)throw terminationError;
  if(reason==='cancelled')throw new AppFileCancelledError('App 文件读取已取消，所属主机进程已结束');
  if(reason==='timeout')throw new ActionRejectedError('App 文件读取超过预算，所属主机进程已结束');
  if(startError)throw new ActionRejectedError('无法启动 App 文件工具');
  if(consumerFailed)throw consumerError;
  if(producerFailed)throw producerError;
  return{value:value as T,pid:child.pid,...exit};
 }
}
