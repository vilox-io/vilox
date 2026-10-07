import {AppLogResult,type AppLogOptions,type AppLogCapture} from './app-logs-contract.js';
export {AppLogRequest,AppLogResult,AppLogCaptureId} from './app-logs-contract.js';
export type {AppLogOptions,AppLogCapture} from './app-logs-contract.js';
import {spawn,type ChildProcess} from 'node:child_process';
import {createHash,randomBytes} from 'node:crypto';
import {ActionRejectedError} from './errors.js';
import {OwnedNativeProcess,type DeviceOwnership} from './native-process.js';

export class AppLogCancelledError extends ActionRejectedError {}
/** Keep ownership until each underlying read settles, including timeout cleanup. */
export class AppLogBudget {
 readonly controller=new AbortController();
 private deadline:number;private timer:ReturnType<typeof setTimeout>;private timedOut=false;
 private abort=()=>{clearTimeout(this.timer);this.controller.abort();};
 constructor(timeoutMs:number,private external?:AbortSignal){
  this.deadline=performance.now()+timeoutMs;
  this.timer=setTimeout(()=>{if(!this.controller.signal.aborted){this.timedOut=true;this.controller.abort();}},timeoutMs);
  external?.addEventListener('abort',this.abort,{once:true});if(external?.aborted)this.abort();
 }
 remaining(){this.check();return Math.max(1,Math.ceil(this.deadline-performance.now()));}
 check(){
  if(this.controller.signal.aborted&&!this.timedOut)throw new AppLogCancelledError('App 日志读取已取消');
  if(this.timedOut||performance.now()>=this.deadline){this.timedOut=true;this.controller.abort();throw new ActionRejectedError('App 日志整次读取超过预算，未返回部分成功结果');}
 }
 async read<T>(fn:(timeout:number,signal:AbortSignal)=>Promise<T>,cap=Infinity){
  try{const result=await fn(Math.min(cap,this.remaining()),this.controller.signal);this.check();return result;}
  catch(error){this.check();throw error;}
 }
 close(){clearTimeout(this.timer);this.external?.removeEventListener('abort',this.abort);}
}

export function validateAppLogCapture(value:unknown,appId:string,platform:string,options:AppLogOptions,operation:'read'|'launch'='read'):AppLogCapture{
 const result=AppLogResult.parse(value),text=result.entries.map(entry=>entry.text).join('\n');
 if(result.appId!==appId||result.source!==(operation==='launch'&&platform==='ios'?'ios-coredevice-console':({android:'android-logcat',ios:options.mode==='follow'?'ios-log-stream':'ios-log-show',harmony:'harmony-hilog'} as Record<string,string>)[platform])||
  (options.mode==='follow'&&(result.mode!=='follow'||result.captureId!==options.captureId||result.durationMs!==options.durationMs||result.endReason==='source-exit'))||
  (options.mode!=='follow'&&result.endReason==='duration')||result.captureId!==options.captureId||
  result.entries.length>options.maxEntries||result.bytes>options.maxBytes||result.bytes!==Buffer.byteLength(text)||
  result.sha256!==createHash('sha256').update(text).digest('hex')||Date.parse(result.endedAt)<Date.parse(result.startedAt)||
  result.entries.some(entry=>entry.pid!==result.pid||!Number.isFinite(result.source.startsWith('ios-')?Date.parse(entry.timestamp):Number(entry.timestamp))))
  throw new ActionRejectedError('App 日志结果不符合当前会话的归属或有界完整性契约');
 return result;
}
export type LogShell=(args:string[],timeout?:number)=>Promise<string|Buffer>;
const sleep=(ms:number)=>new Promise(resolve=>setTimeout(resolve,ms));

/** Own one finite Unix process group. Return only after the child and group have exited. */
export async function captureLogProcess(file:string,args:string[],options:AppLogOptions,signal?:AbortSignal,ownership?:DeviceOwnership){
 if(process.platform==='win32')throw new ActionRejectedError('Bounded log capture requires a Unix process group');
 if(signal?.aborted)throw new AppLogCancelledError('日志采集已取消，未启动进程');
 if(options.mode==='follow'&&options.timeoutMs<=options.durationMs!+300)throw new ActionRejectedError('日志跟随剩余预算不足以完成时长和进程清理，未启动通道');
 let reason:'limit'|'source-exit'|'duration'='source-exit',cancelled=false,timedOut=false,stopping=false,error:Error|undefined,stderr='',bytes=0,truncated=false;
 const parts:Buffer[]=[],startedAt=new Date().toISOString();let child:ChildProcess,owned:OwnedNativeProcess|undefined;
 const groupAlive=()=>{if(!child?.pid)return false;try{process.kill(-child.pid,0);return true;}catch(e:any){if(e.code==='ESRCH')return false;throw e;}};
 const kill=(kind:'SIGTERM'|'SIGKILL')=>{if(child?.pid)try{process.kill(-child.pid,kind);}catch(e:any){if(e.code!=='ESRCH')throw e;}};
 let killTimer:ReturnType<typeof setTimeout>|undefined,durationTimer:ReturnType<typeof setTimeout>|undefined,followTimer:ReturnType<typeof setTimeout>|undefined;
 const stop=()=>{if(stopping)return;stopping=true;if(durationTimer)clearTimeout(durationTimer);if(followTimer)clearTimeout(followTimer);kill('SIGTERM');killTimer=setTimeout(()=>kill('SIGKILL'),300);};
 const abort=()=>{if(stopping)return;cancelled=true;stop();};signal?.addEventListener('abort',abort,{once:true});
 let resolveClosed!:(value:{code:number|null;signal:NodeJS.Signals|null})=>void;const closure=new Promise<{code:number|null;signal:NodeJS.Signals|null}>(resolve=>{resolveClosed=resolve;});
 const observe=(native:ChildProcess)=>{
  child=native;
  child.once('spawn',()=>{if(stopping){kill('SIGTERM');if(killTimer)clearTimeout(killTimer);killTimer=setTimeout(()=>kill('SIGKILL'),300);return;}durationTimer=setTimeout(()=>{timedOut=true;stop();},options.timeoutMs);if(options.mode==='follow')followTimer=setTimeout(()=>{reason='duration';stop();},options.durationMs!);if(signal?.aborted)abort();});
  child.once('error',e=>{error=e;});
  child.stdout!.on('data',(part:Buffer)=>{if(stopping)return;const room=options.maxBytes-bytes;if(part.length>room){truncated=true;reason='limit';if(room)parts.push(part.subarray(0,room));bytes+=room;stop();}else{parts.push(part);bytes+=part.length;}});
  child.stderr!.on('data',(part:Buffer)=>{stderr=(stderr+part.toString()).slice(-1000);});
  child.once('close',(code,signal)=>resolveClosed({code,signal}));
 };
 try{if(ownership)owned=await OwnedNativeProcess.start(file,args,{detached:true,stdio:['ignore','pipe','pipe']},ownership,'app_log_'+randomBytes(8).toString('hex'),observe);else observe(spawn(file,args,{detached:true,stdio:['ignore','pipe','pipe']}));}
 catch(error){if(durationTimer)clearTimeout(durationTimer);if(followTimer)clearTimeout(followTimer);if(killTimer)clearTimeout(killTimer);signal?.removeEventListener('abort',abort);throw error;}
 const closed=await closure;
 if(durationTimer)clearTimeout(durationTimer);if(followTimer)clearTimeout(followTimer);if(killTimer)clearTimeout(killTimer);signal?.removeEventListener('abort',abort);
 // A descendant can close its pipes but stay alive after its parent exits.
 if(groupAlive()){kill('SIGKILL');const until=Date.now()+1000;while(groupAlive()&&Date.now()<until)await sleep(10);if(groupAlive())throw Error('App log process group cleanup is unconfirmed');}
 await owned?.stop();
 if(cancelled)throw new AppLogCancelledError('日志采集已取消，所属进程已结束');
 if(timedOut)throw new ActionRejectedError('App 日志读取超过预算，所属主机进程已结束，未把部分读取当作完整结果');
 if(error)throw new ActionRejectedError('无法启动 App 日志通道：'+error.message);
 if(options.mode==='follow'&&reason==='source-exit')throw new ActionRejectedError('App 日志跟随通道提前结束，未把短读取当作持续采集完成');
 if(reason==='source-exit'&&closed.code!==0)throw new ActionRejectedError(`App 日志通道退出 code=${closed.code}, signal=${closed.signal}: ${stderr}`);
 return{raw:Buffer.concat(parts),startedAt,endedAt:new Date().toISOString(),endReason:reason,truncated};
}

/** Exact main process only; missing or multiple identities never select a global log stream. */
export async function linuxAppLogIdentity(shell:LogShell,appId:string,android:boolean){
 if(!/^[A-Za-z0-9_.-]+$/.test(appId))throw new ActionRejectedError('Invalid App identity');
 let output:string;try{output=String(await shell(['pidof',appId],3000)).trim();}catch(error){if(error instanceof AppLogCancelledError)throw error;throw new ActionRejectedError('App 主进程身份不可读取，未采集全局日志');}
 if(!/^\d+(?:\s+\d+)*$/.test(output))throw new ActionRejectedError('被测 App 主进程不可用，未采集全局日志');
 const ids=[...new Set(output.split(/\s+/).map(Number))],matches=[];
 const user=android?String(await shell(['am','get-current-user'],3000)).trim():undefined;
 if(android&&!/^\d+$/.test(user!))throw new ActionRejectedError('Android 当前用户不可用');
 for(const pid of ids){
  if(!Number.isSafeInteger(pid)||pid<=0)throw new ActionRejectedError('Invalid process identity');
  const cmdline=String(await shell(['cat',`/proc/${pid}/cmdline`],3000)).split('\0')[0];if(cmdline!==appId)continue;
  const stat=String(await shell(['cat',`/proc/${pid}/stat`],3000)),tail=stat.slice(stat.lastIndexOf(')')+1).trim().split(/\s+/),start=tail[19];
  const status=String(await shell(['cat',`/proc/${pid}/status`],3000)),uid=/^Uid:\s+(\d+)\s/m.exec(status)?.[1];
  if(!start||!/^\d+$/.test(start)||!uid)throw new ActionRejectedError('App 进程归属证据不完整');
  if(android&&Math.floor(Number(uid)/100000)!==Number(user))continue;
  matches.push({pid,start,uid});
 }
 if(matches.length!==1)throw new ActionRejectedError('被测 App 主进程缺失或不唯一');return matches[0]!;
}

/** Upper-bound the process start time so older records from a reused PID are excluded. */
export async function linuxAppLogWindow(shell:LogShell,start:string,seconds:number){
 const before=Number(String(await shell(['date','+%s.%N'],3000)).trim());
 const uptime=Number(String(await shell(['cat','/proc/uptime'],3000)).trim().split(/\s+/)[0]);
 const ticks=Number(String(await shell(['getconf','CLK_TCK'],3000)).trim());
 const after=Number(String(await shell(['date','+%s.%N'],3000)).trim());
 if(![before,uptime,ticks,after].every(Number.isFinite)||before<=0||uptime<=0||ticks<=0||after<before||after-before>2)throw new ActionRejectedError('设备时钟或进程启动时间证据不可用');
 return Math.max(before-seconds,after-uptime+(Number(start)+1)/ticks);
}

/** Toybox ELAPSED uses sysinfo uptime (rounded up) minus start ticks, then
 * truncates to seconds. Add one second to the resulting start bound, never
 * assume a kernel tick rate or fall back to unscoped PID history. */
export async function harmonyAppLogWindow(shell:LogShell,pid:number,seconds:number){
 const before=Number(String(await shell(['date','+%s.%N'],3000)).trim());
 const output=String(await shell(['ps','-p',String(pid),'-o','PID=,ETIME='],3000)).trim();
 const match=/^(\d+)\s+(?:(\d+)-)?(?:(\d+):)?(\d{2}):(\d{2})$/.exec(output);
 const after=Number(String(await shell(['date','+%s.%N'],3000)).trim());
 if(!match||Number(match[1])!==pid||Number(match[4])>=60||Number(match[5])>=60||match[2]!==undefined&&(match[3]===undefined||Number(match[3])>=24)||
  !Number.isFinite(before)||!Number.isFinite(after)||before<=0||after<before||after-before>2)
  throw new ActionRejectedError('Harmony 进程运行时长或设备时钟证据不可用');
 const elapsed=Number(match[2]??0)*86400+Number(match[3]??0)*3600+Number(match[4])*60+Number(match[5]);
 if(!Number.isSafeInteger(elapsed))throw new ActionRejectedError('Harmony 进程运行时长不符合有界时间契约');
 return Math.max(before-seconds,after-elapsed+1);
}

export function decodeAppLogText(capture:Pick<Awaited<ReturnType<typeof captureLogProcess>>,'raw'|'truncated'>){
 let raw=capture.raw,text:string|undefined;
 for(let trim=0;trim<=3;trim++){
  if(trim){
   const suffix=raw.subarray(raw.length-trim),lead=suffix[0]!,expected=lead>=0xc2&&lead<=0xdf?2:lead>=0xe0&&lead<=0xef?3:lead>=0xf0&&lead<=0xf4?4:0;
   if(!capture.truncated||expected<=trim||![...suffix.subarray(1)].every(byte=>byte>=0x80&&byte<=0xbf))continue;
   const next=suffix[1];if(next!==undefined&&(lead===0xe0&&next<0xa0||lead===0xed&&next>0x9f||lead===0xf0&&next<0x90||lead===0xf4&&next>0x8f))continue;
  }
  try{text=new TextDecoder('utf-8',{fatal:true}).decode(raw.subarray(0,raw.length-trim));break;}catch{}
 }
 if(text===undefined)throw new ActionRejectedError('App 日志不是有效 UTF-8');
 return text;
}

export function decodeAppLogs(capture:Awaited<ReturnType<typeof captureLogProcess>>,appId:string,pid:number,source:AppLogCapture['source'],sinceEpoch:number,options:AppLogOptions):AppLogCapture{
 const text=decodeAppLogText(capture);
 let unparsedLines=0,excludedLines=0,truncated=capture.truncated;const entries:AppLogCapture['entries']=[];
 const lines=(text??'').split('\n');if(lines.at(-1))truncated=true;lines.pop();
 for(const line of lines){if(!line.trim())continue;let timestamp:string|undefined,recordPid:number|undefined,epoch:number|undefined;
  if(source.startsWith('ios-log-'))try{const v=JSON.parse(line);recordPid=v.processID;timestamp=v.timestamp;epoch=Date.parse(timestamp!)/1000;}catch{}
  else{const match=/^\s*(\d+\.\d+)\s+(\d+)\s+/.exec(line);if(match){timestamp=match[1];recordPid=Number(match[2]);epoch=Number(timestamp);}}
  if(!timestamp||!Number.isInteger(recordPid)||!Number.isFinite(epoch)){unparsedLines++;continue;}
  if(recordPid!==pid||epoch!<sinceEpoch){excludedLines++;continue;}entries.push({timestamp,pid,text:line});
 }
 if(entries.length>options.maxEntries){entries.splice(0,entries.length-options.maxEntries);truncated=true;}
 const bytes=Buffer.from(entries.map(entry=>entry.text).join('\n'));
 return{appId,pid,source,mode:options.mode,...(options.captureId?{captureId:options.captureId}:{}),...(options.mode==='follow'?{durationMs:options.durationMs}:{}),startedAt:capture.startedAt,endedAt:capture.endedAt,endReason:capture.endReason,entries,bytes:bytes.length,sha256:createHash('sha256').update(bytes).digest('hex'),truncated,unparsedLines,excludedLines,complete:false,warnings:['日志只覆盖本次所选 App 主进程的有界采集，不能证明事件通道完整或事件不存在。',...(unparsedLines?['部分通道输出不是可归属的日志记录，未纳入结果。']:[])]};
}
