import {DeviceConnectionSchema,type DeviceConnection} from './connection-contract.js';
import {HarmonyHelperRemovalReceiptSchema,harmonyCaptureBindingHash} from './harmony-recovery.js';
import {createConnection,createServer,type Socket} from 'node:net';
import {randomBytes,createHash} from 'node:crypto';
import {readFile} from 'node:fs/promises';
import path from 'node:path';
import {z} from 'zod';
import {hdc,hdcPath,harmonyShell} from './harmony-transport.js';
import {processExited} from './lease.js';
import {OwnedNativeProcess,type DeviceOwnership} from './native-process.js';
import {FrameWaitTimeoutError,type DeviceFrame,type DeviceFrameSource,type FrameRequest} from './frames.js';
import {ActionRejectedError} from './errors.js';

const greeting=Buffer.from('VILOX_SCREEN_1\n'),signature=Buffer.from('89504e470d0a1a0a','hex');
/** Length framing is bounded before publishing a native PNG. */
export class HarmonyScreenDecoder {
 private pending=Buffer.alloc(0);private greeted=false;
 push(chunk:Uint8Array){
  if(chunk.byteLength>32*1024*1024)throw Error('Native Harmony chunk exceeds its byte budget');
  const frames:{bytes:Buffer;requestTicket:number}[]=[];this.pending=Buffer.concat([this.pending,chunk]);
  if(!this.greeted){if(this.pending.length<greeting.length)return frames;if(!this.pending.subarray(0,greeting.length).equals(greeting))throw Error('Harmony capture protocol differs');this.pending=this.pending.subarray(greeting.length);this.greeted=true;}
  while(this.pending.length>=4){
   const length=this.pending.readUInt32BE(0);if(length<49||length>16*1024*1024+4)throw Error('Native Harmony frame exceeds its byte budget');
   if(this.pending.length<length+4)break;
   const requestTicket=this.pending.readUInt32BE(4),bytes=this.pending.subarray(8,length+4),width=bytes.readUInt32BE(16),height=bytes.readUInt32BE(20);
   if(!bytes.subarray(0,8).equals(signature)||bytes.toString('ascii',12,16)!=='IHDR'||bytes.subarray(-12).toString('hex')!=='0000000049454e44ae426082'||!width||!height||width*height>64*1024*1024)throw Error('Native Harmony frame is not a bounded complete PNG');
   frames.push({bytes:Buffer.from(bytes),requestTicket});this.pending=this.pending.subarray(length+4);
  }
  return frames;
 }
}
const Manifest=z.object({schema:z.literal(1),protocol:z.literal(1),backend:z.literal('official-testkit-screen'),bundleId:z.string().regex(/^[A-Za-z0-9_.-]+$/),moduleName:z.literal('entry_test'),runner:z.literal('ViloxScreenRunner'),buildId:z.string().regex(/^[a-f0-9]{64}$/),signed:z.literal(true),hap:z.string().regex(/^[A-Za-z0-9_.-]+\.hap$/),bytes:z.number().int().positive(),sha256:z.string().regex(/^[a-f0-9]{64}$/),entryHap:z.object({file:z.string().regex(/^[A-Za-z0-9_.-]+\.hap$/),bytes:z.number().int().positive(),sha256:z.string().regex(/^[a-f0-9]{64}$/)}).strict(),sourceFiles:z.record(z.string(),z.string())}).strict();
const Proof=z.object({reference:z.string().regex(/^[a-f0-9]{32}$/),frames:z.number().int().nonnegative(),filesRemoved:z.literal(true)}).strict();
const Failure=z.object({reference:z.string().regex(/^[a-f0-9]{32}$/),stage:z.enum(['listen','capture','read','send']),code:z.number().int(),message:z.string().max(512)}).strict();
export const HarmonyScreenRecord=z.object({id:z.string().regex(/^[a-f0-9]{32}$/),kind:z.literal('harmony-screen'),deviceId:z.string(),sessionId:z.string().optional(),ownerPid:z.number().int().positive(),bundleId:z.string(),buildId:z.string(),routeRequested:z.boolean(),connection:DeviceConnectionSchema.optional(),state:z.enum(['starting','running','unresolved','closed']),processRef:z.string().optional(),proof:Proof.optional(),packageRemoval:HarmonyHelperRemovalReceiptSchema.optional(),failure:Failure.optional(),hostPort:z.number().int().min(1024).max(65535).optional(),devicePort:z.number().int().min(1024).max(65535).optional()}).strict();
const ScreenRecord=HarmonyScreenRecord;
type ScreenRecord=z.infer<typeof ScreenRecord>;
type Foreground={appId:string;ability:string;module:string};
export function harmonyScreenConfigured(){return Boolean(process.env.VILOX_HARMONY_SCREEN_RUNNER);}
function routes(text:string){
 if(!text.trim()||text.trim()==='[Empty]')return[];
 return text.trim().split(/\r?\n/).flatMap(line=>{const m=/^(\S+)\s+tcp:(\d+)\s+tcp:(\d+)\s+\[(Forward|Reverse)\]\s*$/.exec(line);if(!m)throw Error('Harmony port inventory is incomplete');return m[4]==='Forward'?[{deviceId:m[1],hostPort:Number(m[2]),devicePort:Number(m[3])}]:[];});
}
async function hostPort(){const server=createServer();try{await new Promise<void>((resolve,reject)=>{server.once('error',reject);server.listen(0,'127.0.0.1',resolve);});const address=server.address();if(!address||typeof address==='string')throw Error('Host capture port unavailable');return address.port;}finally{if(server.listening)await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));}}
const quote=(value:string)=>"'"+value.replaceAll("'","'\\''")+"'";

/** A signed, explicitly installed first-party TestKit runner; never replaces agent.so. */
export class HarmonyScreenSource implements DeviceFrameSource {
 readonly mode='continuous' as const;readonly source='harmony-testkit-screen';
 private socket?:Socket;private process?:OwnedNativeProcess;private current?:DeviceFrame;private sequence=0;private requestTicket=0;private publishedTicket=0;private failure?:Error;private closing=false;private closingPromise?:Promise<void>;
 private waiters=new Set<{after:number;requestTicket:number;finish:(error?:Error,frame?:DeviceFrame)=>void}>();
 private constructor(readonly deviceId:string,private record:ScreenRecord,private ownership?:DeviceOwnership){}
 private save(state:ScreenRecord['state']){this.record.state=state;return this.ownership?.store.put('native-captures',this.record.id,this.record)??Promise.resolve();}
 static async open(deviceId:string,ownership?:DeviceOwnership,foreground?:Foreground,maxFrames=10000,connection?:DeviceConnection){
  const file=process.env.VILOX_HARMONY_SCREEN_RUNNER;if(!file)throw new ActionRejectedError('Configure an explicitly signed and installed Vilox TestKit runner');
  const manifest=Manifest.parse(JSON.parse(await readFile(file,'utf8'))),bytes=await readFile(path.join(path.dirname(file),manifest.hap));
  if(bytes.length!==manifest.bytes||createHash('sha256').update(bytes).digest('hex')!==manifest.sha256)throw new ActionRejectedError('Signed Harmony runner bytes differ from the selected manifest');
  if(!Number.isInteger(maxFrames)||maxFrames<1||maxFrames>10000)throw new ActionRejectedError('Invalid native frame budget');
  const raw=await harmonyShell(deviceId,['bm','dump','-n',manifest.bundleId],10000,connection),bundle=JSON.parse(raw.slice(raw.indexOf('{')));
  if(bundle.name!==manifest.bundleId||bundle.applicationInfo?.debug!==true||!bundle.hapModuleInfos?.some((module:any)=>module.moduleName===manifest.moduleName))throw new ActionRejectedError('The selected signed debug TestKit module is not installed; no installation performed');
  const id=randomBytes(16).toString('hex'),source=new HarmonyScreenSource(deviceId,{id,kind:'harmony-screen',deviceId,sessionId:ownership?.sessionId,ownerPid:process.pid,bundleId:manifest.bundleId,buildId:manifest.buildId,connection,routeRequested:false,state:'starting'},ownership);
  try{
   await source.save('starting');await ownership?.retainResource?.('harmony-screen:'+id,()=>source.close(),id);
   const token=randomBytes(32).toString('hex'),args=['aa','test','-b',manifest.bundleId,'-m',manifest.moduleName,'-s','unittest',manifest.runner,'-s','timeout','1800000','-s','viloxRef',id,'-s','token',token,'-s','maxFrames',String(maxFrames)];
   if(foreground)args.push('-s','targetBundle',foreground.appId,'-s','targetAbility',foreground.ability,'-s','targetModule',foreground.module);
   const command=['-t',connection?.target??deviceId,'shell',args.map(quote).join(' ')],recordArgs=['-t',connection?.target??deviceId,'shell',args.map(value=>quote(value===token?'[redacted]':value)).join(' ')];
   let partial='',readyResolve!:(port:number)=>void,readyReject!:(error:Error)=>void;
   const ready=new Promise<number>((resolve,reject)=>{readyResolve=resolve;readyReject=reject;});void ready.catch(()=>{});
   const observe=(child:import('node:child_process').ChildProcess)=>{
    const read=(chunk:Buffer)=>{
     partial+=chunk.toString('utf8').replaceAll(token,'[redacted]');if(partial.length>65536){readyReject(Error('Harmony runner output exceeded its budget'));source.fail(Error('Harmony runner output exceeded its budget'));partial='';return;}
     let end:number;while((end=partial.indexOf('\n'))>=0){const line=partial.slice(0,end);partial=partial.slice(end+1);
      if(line.startsWith('VILOX_SCREEN_READY '))try{const value=JSON.parse(line.slice('VILOX_SCREEN_READY '.length));if(value.reference!==id||value.protocol!==1||value.buildId!==manifest.buildId||value.bundleId!==manifest.bundleId||!Number.isInteger(value.port)||value.port<1024||value.port>65535)throw Error('Signed TestKit startup identity differs');readyResolve(value.port);}catch(error){readyReject(error instanceof Error?error:Error(String(error)));}
      if(line.startsWith('VILOX_SCREEN_CLOSED '))try{const proof=Proof.parse(JSON.parse(line.slice('VILOX_SCREEN_CLOSED '.length)));if(proof.reference!==id)throw Error('Capture close receipt differs');source.record.proof=proof;}catch(error){source.fail(error);}
      if(line.startsWith('VILOX_SCREEN_FAILED '))try{const failure=Failure.parse(JSON.parse(line.slice('VILOX_SCREEN_FAILED '.length)));if(failure.reference!==id)throw Error('Capture failure receipt differs');source.record.failure=failure;source.fail(Error(`Signed TestKit ${failure.stage} failed (${failure.code}): ${failure.message}`));}catch(error){source.fail(error);}
     }
    };
    child.stdout?.on('data',read);child.stderr?.on('data',read);child.once('close',()=>{readyReject(Error('Signed TestKit exited before ready'));if(!source.closing)source.fail(Error('Signed TestKit capture ended'));});child.once('error',error=>readyReject(error));
   };
   const name='harmony-screen-'+id;source.record.processRef=ownership?ownership.sessionId+'_'+name:name;await source.save('starting');
   source.process=await OwnedNativeProcess.start(await hdcPath(),command,{stdio:['ignore','pipe','pipe'],detached:process.platform!=='win32'},ownership,name,observe,recordArgs);
   let timer:ReturnType<typeof setTimeout>|undefined;
   try{source.record.devicePort=await Promise.race([ready,new Promise<never>((_,reject)=>{timer=setTimeout(()=>reject(Error('Signed TestKit did not become ready within 15000 ms')),15000);})]);}finally{clearTimeout(timer);}
   source.record.hostPort=await hostPort();await source.save('starting');
   if(routes(await hdc(deviceId,['fport','ls'],10000,connection)).some(route=>route.hostPort===source.record.hostPort))throw Error('Capture host port already has an owner');
   source.record.routeRequested=true;await source.save('starting');const acknowledged=await hdc(deviceId,['fport',`tcp:${source.record.hostPort}`,`tcp:${source.record.devicePort}`],10000,connection);
   if(!/Forwardport result:OK/.test(acknowledged)||!routes(await hdc(deviceId,['fport','ls'],10000,connection)).some(route=>route.deviceId===(connection?.target??deviceId)&&route.hostPort===source.record.hostPort&&route.devicePort===source.record.devicePort))throw Error('Harmony native forward was not confirmed');
   const socket=source.socket=createConnection({host:'127.0.0.1',port:source.record.hostPort}),decoder=new HarmonyScreenDecoder();
   socket.on('data',(chunk:Buffer)=>{try{for(const frame of decoder.push(chunk))source.publish(frame.bytes,frame.requestTicket);}catch(error){source.fail(error);socket.destroy();}});
   socket.on('error',error=>source.fail(error));socket.on('close',()=>{if(!source.closing)source.fail(Error('Signed Harmony capture ended'));});socket.once('connect',()=>socket.write(token));
   await source.next({timeoutMs:15000});await source.save('running');return source;
  }catch(error){try{await source.close();}catch(cleanup){throw new AggregateError([error,cleanup],'Harmony signed capture startup and cleanup failed');}throw error;}
 }
 private publish(bytes:Buffer,requestTicket:number){if(this.closing||this.failure)return;if(requestTicket<this.publishedTicket||requestTicket>this.requestTicket)throw Error('Native Harmony capture request identity differs');this.publishedTicket=requestTicket;this.current={sequence:++this.sequence,receivedAt:new Date().toISOString(),mimeType:'image/png',bytes};for(const waiter of [...this.waiters])if(this.sequence>waiter.after&&requestTicket>=waiter.requestTicket)waiter.finish(undefined,this.current);}
 private fail(error:unknown){this.current=undefined;this.failure??=error instanceof Error?error:Error(String(error));for(const waiter of [...this.waiters])waiter.finish(this.failure);}
 latest(){return this.closing||this.failure?undefined:this.current;}
 next(request:FrameRequest={}):Promise<DeviceFrame>{return this.wait(request,0);}
 captureFresh(request:Pick<FrameRequest,'timeoutMs'|'signal'>={}):Promise<DeviceFrame>{
  if(this.closing||this.failure)return Promise.reject(this.failure??Error('Harmony frame source closed'));
  if(!this.socket?.writable||this.socket.destroyed)return Promise.reject(Error('Native Harmony capture channel is unavailable'));
  if(this.requestTicket>=0xffffffff)return Promise.reject(Error('Native Harmony capture request budget exhausted'));
  const ticket=this.requestTicket+1;
  return this.wait(request,ticket,()=>{this.requestTicket=ticket;this.socket!.write('FRESH '+ticket+'\n',error=>{if(error)this.fail(error);});});
 }
 private wait(request:FrameRequest,requestTicket:number,send?:()=>void):Promise<DeviceFrame>{
  if(this.closing||this.failure)return Promise.reject(this.failure??Error('Harmony frame source closed'));if(request.signal?.aborted)return Promise.reject(request.signal.reason??Error('Frame request aborted'));
  const after=request.afterSequence??this.sequence,timeout=request.timeoutMs??3000;
  if(!Number.isSafeInteger(after)||after<0||after>this.sequence||!Number.isSafeInteger(timeout)||timeout<1||timeout>30000)return Promise.reject(Error('Invalid native frame sequence or timeout'));
  if(this.current&&this.current.sequence>after&&this.publishedTicket>=requestTicket)return Promise.resolve(this.current);if(this.waiters.size>=8)return Promise.reject(Error('Too many native frame consumers'));
  return new Promise((resolve,reject)=>{let timer:ReturnType<typeof setTimeout>;const abort=()=>waiter.finish(request.signal?.reason instanceof Error?request.signal.reason:Error('Frame request aborted'));const waiter={after,requestTicket,finish:(error?:Error,frame?:DeviceFrame)=>{if(!this.waiters.delete(waiter))return;clearTimeout(timer);request.signal?.removeEventListener('abort',abort);if(error)reject(error);else resolve(frame!);}};this.waiters.add(waiter);timer=setTimeout(()=>waiter.finish(requestTicket===0?new FrameWaitTimeoutError(this.deviceId,this.source,after,timeout):Error('Native Harmony fresh capture deadline reached')),timeout);request.signal?.addEventListener('abort',abort,{once:true});if(request.signal?.aborted)abort();else if(send)try{send();}catch(error){this.fail(error);}});
 }
 close(){if(this.closingPromise)return this.closingPromise;const pending=this.finishClose();this.closingPromise=pending;void pending.catch(()=>{if(this.closingPromise===pending)this.closingPromise=undefined;});return pending;}
 private async finishClose(){
  this.closing=true;this.current=undefined;this.fail(Error('Harmony frame source closed'));this.socket?.destroy();
  try{
   if(this.process){
    if(!await this.process.wait(20000)||!this.record.proof)throw Object.assign(Error('Signed TestKit did not confirm capture exit and cache cleanup; ownership retained'),{code:'HARMONY_CAPTURE_STOP_UNCONFIRMED',diagnostic:{kind:'harmony-capture',deviceId:this.record.deviceId,sessionId:this.record.sessionId,ownerPid:this.record.ownerPid,reference:this.record.id,recordHash:harmonyCaptureBindingHash(this.record),bundleId:this.record.bundleId,buildId:this.record.buildId,closureConfirmed:false}});
    await this.process.stop();
   }else if(this.record.processRef)throw Error('Signed TestKit startup process ownership is incomplete');
   await this.removeRoute();await this.save('closed');
  }catch(error){await this.save('unresolved');throw error;}
 }
 private async removeRoute(){
  if(!this.record.routeRequested||!this.record.hostPort||!this.record.devicePort)return;
  const route=routes(await hdc(this.deviceId,['fport','ls'],10000,this.record.connection)).find(route=>route.hostPort===this.record.hostPort);
  if(route&&(route.deviceId!==(this.record.connection?.target??this.deviceId)||route.devicePort!==this.record.devicePort))throw Error('Native forward was replaced; replacement preserved');
  if(route)await hdc(this.deviceId,['fport','rm',`tcp:${this.record.hostPort}`,`tcp:${this.record.devicePort}`],10000,this.record.connection);
  if(routes(await hdc(this.deviceId,['fport','ls'],10000,this.record.connection)).some(route=>route.hostPort===this.record.hostPort))throw Error('Native forward cleanup unconfirmed');
 }
 static async restoreAbandoned(deviceId:string,reference:string,ownership:Pick<DeviceOwnership,'store'|'sessionId'|'deviceId'>,ownerPid:number){
  if(!processExited(ownerPid))throw Error('Capture recovery requires a departed owner');const record=ScreenRecord.parse(await ownership.store.get('native-captures',reference));
  if(record.id!==reference||record.deviceId!==deviceId||record.sessionId!==ownership.sessionId||record.ownerPid!==ownerPid)throw Error('Signed Harmony recovery ownership differs');
  if(record.state==='closed')return true;
  if(!record.proof){
   let removal;try{removal=HarmonyHelperRemovalReceiptSchema.parse(await ownership.store.get('harmony-helper-removals',reference));}catch(error:any){if(error.code==='ENOENT')return false;throw error;}
   if(removal.reference!==record.id||removal.recordHash!==harmonyCaptureBindingHash(record)||removal.deviceId!==record.deviceId||removal.nativeSessionId!==record.sessionId||removal.ownerPid!==record.ownerPid||removal.bundleId!==record.bundleId||removal.buildId!==record.buildId)return false;
   record.packageRemoval=removal;
  }
  if(!record.processRef)return false;
  const nativeProcess=await ownership.store.get('native-processes',record.processRef) as {state?:string;ownerPid?:number;pid?:number;processGroup?:boolean};
  if(nativeProcess?.ownerPid!==ownerPid)return false;
  // The sibling native-process resource is reaped on a later recovery-loop
  // iteration; blocking on `state==='closed'` here would leave the harmony
  // screen resource unresolved for the whole run and prevent release. With
  // OwnedNativeProcess now capturing child.pid synchronously, probe it
  // directly: when the host-side hdc child is gone (and its process group,
  // if detached, is also gone), the capture is effectively finished.
  if(nativeProcess.state!=='closed'){
   if(!nativeProcess.pid||!processExited(nativeProcess.pid))return false;
   if(nativeProcess.processGroup){try{process.kill(-nativeProcess.pid,0);return false;}catch(error:any){if(error.code!=='ESRCH')throw error;}}
  }
  const source=new HarmonyScreenSource(deviceId,record,ownership);await source.removeRoute();await source.save('closed');return true;
 }
}
